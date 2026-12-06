package main

import (
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	lighterclient "github.com/elliottech/lighter-go/client"
	lightertypes "github.com/elliottech/lighter-go/types"
	"github.com/elliottech/lighter-go/types/txtypes"
)

func TestTopicEventHubRouting(t *testing.T) {
	hub := NewEventHub()
	subM1 := hub.Subscribe("market:1")
	subM2 := hub.Subscribe("market:2")
	subAll := hub.Subscribe("*")
	defer hub.Unsubscribe(subM1)
	defer hub.Unsubscribe(subM2)
	defer hub.Unsubscribe(subAll)

	hub.PublishTopic("market:1", "ORDERBOOK_UPDATE", map[string]any{"marketId": 1})

	select {
	case msg := <-subM1:
		if !strings.Contains(string(msg), `"ORDERBOOK_UPDATE"`) {
			t.Fatalf("unexpected msg on market:1: %s", string(msg))
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("expected event on market:1 subscriber")
	}

	select {
	case msg := <-subM2:
		t.Fatalf("market:2 should not receive market:1 event: %s", string(msg))
	case <-time.After(40 * time.Millisecond):
	}

	select {
	case <-subAll:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("wildcard subscriber should receive market:1 event")
	}
}

func TestCandleStoreLiveRollupAndSQLite(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenDB(filepath.Join(tmpDir, "candles.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	cfg := Config{LighterAPIBase: "http://127.0.0.1:1"}
	lighter := NewLighterClient(cfg)
	hub := NewEventHub()
	cs := NewCandleStore(db, lighter, hub)
	lighter.AttachRealtime(cs, nil)

	// Seed 45 historical 1m candles directly to verify zero-upstream local serving
	nowMinMs := (time.Now().UnixMilli() / 60_000) * 60_000
	hist := make([]LighterCandle, 0, 45)
	for i := 45; i >= 1; i-- {
		px := 58000.0 + float64(45-i)*5
		hist = append(hist, LighterCandle{
			T: nowMinMs - int64(i)*60_000,
			O: px, H: px + 10, L: px - 10, C: px + 4, V: 1.5, Q: px * 1.5,
		})
	}
	if err := cs.persistBatch(1, "1m", hist, false); err != nil {
		t.Fatalf("persistBatch: %v", err)
	}

	// Apply live trade ticks into current minute bucket
	cs.ApplyLiveTick(1, 58300, 0.5, 29150, nowMinMs+5_000, false)
	cs.ApplyLiveTick(1, 58350, 0.2, 11670, nowMinMs+12_000, false)
	cs.ApplyLiveTick(1, 58280, 0.3, 17484, nowMinMs+25_000, false)
	cs.flushDirty()

	// Must read locally without hitting the dead upstream URL
	got, err := cs.GetCandles(context.Background(), 1, "1m", 50)
	if err != nil {
		t.Fatalf("GetCandles failed: %v", err)
	}
	if len(got) < 46 {
		t.Fatalf("expected >=46 candles (45 hist + 1 live), got %d", len(got))
	}
	last := got[len(got)-1]
	prevClose := hist[len(hist)-1].C
	if last.O != prevClose || last.H != 58350 || last.L != prevClose || last.C != 58280 {
		t.Fatalf("unexpected live candle OHLC: %+v (want O=%.0f H=58350 L=%.0f C=58280)", last, prevClose, prevClose)
	}
}

func TestCandleStoreGapAndZeroVolSelfHeal(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenDB(filepath.Join(tmpDir, "gap_heal.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	const bucketMs = int64(15 * 60 * 1000)
	nowBucket := (time.Now().UnixMilli() / bucketMs) * bucketMs

	// Mock Lighter REST /api/v1/candles returning 80 continuous full-volume 15m bars up to nowBucket
	restBars := make([]LighterCandle, 0, 80)
	for i := 79; i >= 0; i-- {
		px := 59000.0 + float64(79-i)*20
		restBars = append(restBars, LighterCandle{
			T: nowBucket - int64(i)*bucketMs,
			O: px, H: px + 35, L: px - 25, C: px + 18, V: 42.5, Q: px * 42.5,
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "r": "15m", "c": restBars})
	}))
	defer srv.Close()

	cfg := Config{LighterAPIBase: srv.URL}
	lighter := NewLighterClient(cfg)
	hub := NewEventHub()

	// Seed broken DB matching the exact bug: old bars 20..70 ago + 10 zero-vol stubs + a 10-bar downtime gap + 3 doji islands at now
	for i := 70; i >= 13; i-- {
		px := 58500.0 + float64(70-i)*10
		v, q := 30.0, px*30.0
		if i < 23 {
			v, q = 0, 0 // zero-volume stubs
		}
		_, _ = db.Exec(`INSERT INTO lighter_candles (market_id, tf, ts, o, h, l, c, v, q) VALUES (1, '15m', ?, ?, ?, ?, ?, ?, ?)`,
			nowBucket-int64(i)*bucketMs, px, px+10, px-10, px+5, v, q)
	}
	for i := 2; i >= 0; i-- {
		_, _ = db.Exec(`INSERT INTO lighter_candles (market_id, tf, ts, o, h, l, c, v, q) VALUES (1, '15m', ?, 60500, 60505, 60495, 60504, 0, 0)`,
			nowBucket-int64(i)*bucketMs)
	}
	_, _ = db.Exec(`INSERT INTO lighter_candle_sync (market_id, tf, earliest_ts, latest_ts, backfill_done, updated_at) VALUES (1, '15m', ?, ?, 0, ?)`,
		nowBucket-70*bucketMs, nowBucket, time.Now().UnixMilli())

	cs := NewCandleStore(db, lighter, hub)
	lighter.AttachRealtime(cs, nil)

	// Simulate market_stats/all price-only tick (must NOT flush a floating island to SQLite)
	cs.ApplyLiveTick(1, 60510, 0, 0, nowBucket+5_000, false)
	cs.flushDirty()

	got, err := cs.GetCandles(context.Background(), 1, "15m", 80)
	if err != nil {
		t.Fatalf("GetCandles heal failed: %v", err)
	}
	if len(got) < 80 {
		t.Fatalf("expected 80 healed candles, got %d", len(got))
	}
	for i := 1; i < len(got); i++ {
		if delta := got[i].T - got[i-1].T; delta != bucketMs {
			t.Fatalf("gap still present at index %d: delta=%dms (want %dms)", i, delta, bucketMs)
		}
	}
	for i := 0; i < len(got)-1; i++ {
		if got[i].V <= 0 || got[i].Q <= 0 {
			t.Fatalf("closed candle %d still missing volume: %+v", i, got[i])
		}
	}
	if got[len(got)-1].C != 60510 {
		t.Fatalf("expected live RAM overlay close 60510 on rightmost bar, got %.2f", got[len(got)-1].C)
	}
}

func TestOrderBookIncrementalDeltaAndSpread(t *testing.T) {
	lighter := NewLighterClient(Config{})
	hub := NewEventHub()
	stream := NewLighterStream("wss://unused", lighter, nil, hub)

	// Snapshot frame
	snapPayload := []byte(`{
		"type":"subscribed/order_book",
		"channel":"order_book:1",
		"offset":100,
		"order_book":{
			"asks":[{"price":"58231.0","size":"1.5"},{"price":"58232.0","size":"2.0"}],
			"bids":[{"price":"58230.0","size":"1.2"},{"price":"58229.0","size":"3.0"}]
		}
	}`)
	stream.handleFrame(snapPayload)

	// Delta update: remove 58231.0 ask, add tighter 58230.5 ask
	deltaPayload := []byte(`{
		"type":"update/order_book",
		"channel":"order_book:1",
		"offset":101,
		"order_book":{
			"asks":[{"price":"58231.0","size":"0"},{"price":"58230.5","size":"0.8"}],
			"bids":[]
		}
	}`)
	stream.handleFrame(deltaPayload)

	book := stream.GetOrderBook(context.Background(), 1)
	if book.BestAsk != 58230.5 || book.BestBid != 58230.0 {
		t.Fatalf("expected bestAsk=58230.5 bestBid=58230.0, got ask=%.2f bid=%.2f", book.BestAsk, book.BestBid)
	}
	if len(book.Asks) != 2 || book.Asks[0].Price != 58230.5 || book.Asks[1].Price != 58232.0 {
		t.Fatalf("unexpected asks after zero-size removal: %+v", book.Asks)
	}
	if book.SpreadBps <= 0 || book.SpreadBps > 5 {
		t.Fatalf("unexpected spreadBps: %.4f", book.SpreadBps)
	}
}

func TestLighterSignerL1PersonalSignAndTxConstruction(t *testing.T) {
	l1PrivHex, l1Addr, err := GenerateEvmKeypair()
	if err != nil {
		t.Fatalf("GenerateEvmKeypair: %v", err)
	}
	apiPrivHex, apiPubHex, err := lighterclient.GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}

	txClient, err := lighterclient.NewTxClient(nil, apiPrivHex, 12345, defaultLighterAPIKeyIndex, 304)
	if err != nil {
		t.Fatalf("NewTxClient: %v", err)
	}

	pubBytes, err := hex.DecodeString(strings.TrimPrefix(apiPubHex, "0x"))
	if err != nil || len(pubBytes) != 40 {
		t.Fatalf("unexpected apiPubHex length: %d", len(pubBytes))
	}
	var pub40 [40]byte
	copy(pub40[:], pubBytes)

	nonce := int64(7)
	opts := &lightertypes.TransactOpts{
		Nonce:     &nonce,
		ExpiredAt: time.Now().Add(5 * time.Minute).UnixMilli(),
	}

	// 1. ChangePubKey + L1 EIP-191 signature verification
	cpkTx, err := txClient.GetChangePubKeyTransaction(&lightertypes.ChangePubKeyReq{PubKey: pub40}, opts)
	if err != nil {
		t.Fatalf("GetChangePubKeyTransaction: %v", err)
	}
	l1Sig, err := SignL1PersonalMessage(l1PrivHex, cpkTx.GetL1SignatureBody())
	if err != nil {
		t.Fatalf("SignL1PersonalMessage: %v", err)
	}
	cpkTx.L1Sig = l1Sig
	if err := cpkTx.Validate(); err != nil {
		t.Fatalf("ChangePubKey Validate: %v", err)
	}
	recovered := cpkTx.GetL1AddressBySignature().Hex()
	if !strings.EqualFold(recovered, l1Addr) {
		t.Fatalf("ChangePubKey L1 signature recovery mismatch: want %s, got %s", l1Addr, recovered)
	}

	// 2. Transfer (Perps -> Spot) + L1 EIP-191 signature verification
	trTx, err := txClient.GetTransferTransaction(&lightertypes.TransferTxReq{
		ToAccountIndex: 12345,
		AssetIndex:     usdcAssetIndex,
		FromRouteType:  txtypes.AssetRouteType_Perps,
		ToRouteType:    txtypes.AssetRouteType_Spot,
		Amount:         100_000_000,
		USDCFee:        0,
	}, opts)
	if err != nil {
		t.Fatalf("GetTransferTransaction: %v", err)
	}
	trSig, err := SignL1PersonalMessage(l1PrivHex, trTx.GetL1SignatureBody(304))
	if err != nil {
		t.Fatalf("SignL1PersonalMessage transfer: %v", err)
	}
	trTx.L1Sig = trSig
	if err := trTx.Validate(); err != nil {
		t.Fatalf("Transfer Validate: %v", err)
	}
	if got := trTx.GetL1AddressBySignature(304).Hex(); !strings.EqualFold(got, l1Addr) {
		t.Fatalf("Transfer L1 signature recovery mismatch: want %s, got %s", l1Addr, got)
	}

	// 3. CreateOrder (Market)
	ordTx, err := txClient.GetCreateOrderTransaction(&lightertypes.CreateOrderTxReq{
		MarketIndex:      1,
		ClientOrderIndex: 999,
		BaseAmount:       100,
		Price:            600000,
		IsAsk:            0,
		Type:             txtypes.MarketOrder,
		TimeInForce:      txtypes.ImmediateOrCancel,
	}, opts)
	if err != nil {
		t.Fatalf("GetCreateOrderTransaction: %v", err)
	}
	if err := ordTx.Validate(); err != nil {
		t.Fatalf("CreateOrder Validate: %v", err)
	}
	if info, err := ordTx.GetTxInfo(); err != nil || info == "" {
		t.Fatalf("CreateOrder GetTxInfo failed: %v", err)
	}

	// 4. Withdraw L1
	wTx, err := txClient.GetWithdrawTransaction(&lightertypes.WithdrawTxReq{
		AssetIndex: usdcAssetIndex,
		RouteType:  txtypes.AssetRouteType_Perps,
		Amount:     50_000_000,
	}, opts)
	if err != nil {
		t.Fatalf("GetWithdrawTransaction: %v", err)
	}
	if err := wTx.Validate(); err != nil {
		t.Fatalf("Withdraw Validate: %v", err)
	}

	// 5. EvmInteropManager.sendToCore calldata
	cd, err := BuildSendToCoreCalldata("0x10846f5B52bf7962FaBAC54EbBf981A03acdBE1a", big.NewInt(50_000_000), l1Addr)
	if err != nil || len(cd) != 100 {
		t.Fatalf("BuildSendToCoreCalldata expected 100 bytes, got %d (err=%v)", len(cd), err)
	}
}

func TestCorePerpAndSpotExecutionAndClose(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenDB(filepath.Join(tmpDir, "core_trade.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	cfg := Config{
		LighterAPIBase:    "http://127.0.0.1:1",
		EvmChainID:        19529,
		WalletEncKey:      "test-enc-key",
		AllowPaperTrading: true,
		DefaultCoreUSDC:   5000,
		DefaultEvmUSDC:    20000,
		LighterChainID:    304,
	}
	hub := NewEventHub()
	lighter := NewLighterClient(cfg)
	eng := NewEngine(cfg, db, lighter, hub)
	_, addr, err := GenerateEvmKeypair()
	if err != nil {
		t.Fatalf("GenerateEvmKeypair: %v", err)
	}
	_ = eng.EnsureWalletBalanceRow(addr)

	// Open 10x LONG BTC Perp ($100 margin = $1000 notional)
	ord, err := eng.PlaceCoreOrder(context.Background(), CoreOrderInput{
		Address:    addr,
		MarketID:   1,
		MarketKind: "PERP",
		Side:       "LONG",
		OrderType:  "MARKET",
		AmountUsd:  100,
		Leverage:   10,
	})
	if err != nil {
		t.Fatalf("PlaceCoreOrder perp: %v", err)
	}
	if ord.Symbol != "BTC" || ord.NotionalUsd < 999 || ord.ExecutionMode != "UNIFIED_SIM" {
		t.Fatalf("unexpected perp order: %+v", ord)
	}

	port, err := eng.GetCorePortfolio(context.Background(), addr)
	if err != nil || len(port.PerpPositions) != 1 {
		t.Fatalf("expected 1 perp position, got %+v (err=%v)", port, err)
	}
	if port.CoreTradingUsdc != 4900 {
		t.Fatalf("expected core balance 4900 after $100 margin, got %.2f", port.CoreTradingUsdc)
	}

	// Close 100% of BTC Perp
	if _, err := eng.CloseCorePosition(context.Background(), addr, 1, "PERP", 100); err != nil {
		t.Fatalf("CloseCorePosition perp: %v", err)
	}
	port2, _ := eng.GetCorePortfolio(context.Background(), addr)
	if len(port2.PerpPositions) != 0 {
		t.Fatalf("expected 0 perp positions after close, got %d", len(port2.PerpPositions))
	}

	// Buy $200 of LIT/USDC Spot (marketId=2049)
	spotMarket := lighter.FindSpotByBase("LIT")
	if spotMarket == nil {
		t.Fatal("expected fallback LIT/USDC spot market")
	}
	spOrd, err := eng.PlaceCoreOrder(context.Background(), CoreOrderInput{
		Address:    addr,
		MarketID:   spotMarket.MarketID,
		MarketKind: "SPOT",
		Side:       "BUY",
		OrderType:  "MARKET",
		AmountUsd:  200,
	})
	if err != nil {
		t.Fatalf("PlaceCoreOrder spot: %v", err)
	}
	if spOrd.MarketKind != "SPOT" || spOrd.SizeBase <= 0 {
		t.Fatalf("unexpected spot order: %+v", spOrd)
	}
	port3, _ := eng.GetCorePortfolio(context.Background(), addr)
	if len(port3.SpotHoldings) != 1 {
		t.Fatalf("expected 1 spot holding, got %d", len(port3.SpotHoldings))
	}
	if _, err := eng.CloseCorePosition(context.Background(), addr, spotMarket.MarketID, "SPOT", 100); err != nil {
		t.Fatalf("CloseCorePosition spot: %v", err)
	}
}

func TestLiveModeZeroFakeBalancesAndPreservedSeedTokens(t *testing.T) {
	cfg := LoadConfig()
	if cfg.AllowPaperTrading || cfg.DefaultCoreUSDC != 0 || cfg.DefaultEvmUSDC != 0 {
		t.Fatalf("production defaults must disable paper trading & fake balances: paper=%v core=%.2f evm=%.2f",
			cfg.AllowPaperTrading, cfg.DefaultCoreUSDC, cfg.DefaultEvmUSDC)
	}
	cfg.DBPath = filepath.Join(t.TempDir(), "live.db")
	cfg.SeedDemoLaunches = true
	cfg.LighterAPIBase = "http://127.0.0.1:1"
	cfg.CoreDevnetAPIBase = "http://127.0.0.1:1"
	cfg.EvmRPCURL = "http://127.0.0.1:1"

	db, err := OpenDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	// Seed legacy fake rows before startup cleanup to verify ResetSimulatedBalances wipes them cleanly
	_, _ = db.Exec(`INSERT INTO wallet_balances (address, core_usdc, evm_usdc, faucet_last_at, updated_at) VALUES ('0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 5000, 20000, 0, 1)`)
	_, _ = db.Exec(`INSERT INTO core_positions (address, market_id, symbol, market_kind, side, size_base, entry_price, margin_usd, leverage, execution_mode, updated_at) VALUES ('0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 1, 'BTC', 'PERP', 'LONG', 0.1, 60000, 600, 10, 'UNIFIED_SIM', 1)`)

	ResetSimulatedBalances(db)

	hub := NewEventHub()
	lighter := NewLighterClient(cfg)
	eng := NewEngine(cfg, db, lighter, hub)
	eng.SeedInitialEcosystem()

	// Seeded demo launchpad tokens MUST still exist
	for _, sym := range []string{"BTC5X", "LGOLD"} {
		if d, err := eng.ResolveLaunch(sym); err != nil || d == nil {
			t.Fatalf("expected seeded launch %s to be preserved, got err=%v", sym, err)
		}
	}

	// Legacy wallet must have $0 and 0 simulated core positions
	cLeg, eLeg, _ := eng.GetLedgerBalances("0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if cLeg != 0 || eLeg != 0 {
		t.Fatalf("expected legacy fake balance wiped to 0, got core=%.2f evm=%.2f", cLeg, eLeg)
	}

	// Fresh user wallet must start strictly at $0
	_, w, err := eng.EnsureTgUser(9090, "liveuser", "Live")
	if err != nil {
		t.Fatalf("EnsureTgUser: %v", err)
	}
	ov, err := eng.GetWalletOverview(context.Background(), w.Address)
	if err != nil {
		t.Fatalf("GetWalletOverview: %v", err)
	}
	if ov.LighterCore.TradingUsdc != 0 || ov.LighterCore.TotalCoreUsdc != 0 ||
		ov.LighterEvm.TradingUsdc != 0 || ov.LighterEvm.TotalEvmUsdc != 0 || ov.TotalNetWorthUsdc != 0 {
		t.Fatalf("expected all zero balances for unfunded live wallet, got %+v", ov)
	}

	// Fake faucet must be rejected
	if _, _, err := eng.FaucetTopUp(w.Address); err == nil {
		t.Fatal("expected FaucetTopUp to be rejected in live mode")
	}

	// Unfunded Core Perp order must be rejected (no silent UNIFIED_SIM fallback)
	if rec, err := eng.PlaceCoreOrder(context.Background(), CoreOrderInput{
		Address: w.Address, MarketID: 1, MarketKind: "PERP", Side: "LONG", OrderType: "MARKET", AmountUsd: 50, Leverage: 5,
	}); err == nil {
		t.Fatalf("expected unfunded live Core order to fail, got %+v", rec)
	}

	// Unfunded Perps <-> Spot route transfer must be rejected
	if res, err := eng.TransferCoreRoute(context.Background(), w.Address, "PERPS", "SPOT", 50); err == nil {
		t.Fatalf("expected unfunded route transfer to fail, got %+v", res)
	}

	// PurgeDemoLaunches must delete all seeded demo tokens/trades while keeping real user launches & wallets
	_, err = db.Exec(`INSERT INTO launches (
		id, mode, name, symbol, description, creator_address, evm_token_address, curve_contract_address, chain_id,
		total_supply, circulating_supply, virtual_usdc_reserve, virtual_token_reserve, real_usdc_reserve,
		graduation_target_usdc, graduated, price_usdc, market_cap_usdc, volume_24h_usdc, trades_count, holders_count,
		fee_split_json, created_at, updated_at
	) VALUES (
		'lnch_real_user', 'EVM_PERP_BACKED', 'Real User Token', 'REAL', 'Real launch',
		?, '0x1111111111111111111111111111111111111111', '0x2222222222222222222222222222222222222222', 19529,
		1000000000, 0, 12000, 1000000000, 10, 50000, 0, 0.000012, 12000, 10, 1, 1, '{}', 1, 1
	)`, w.Address)
	if err != nil {
		t.Fatalf("insert real launch: %v", err)
	}
	PurgeDemoLaunches(db)

	for _, sym := range []string{"BTC5X", "LGOLD"} {
		if d, err := eng.ResolveLaunchExact(sym); err != nil || d != nil {
			t.Fatalf("demo token %s should be purged, got %+v err=%v", sym, d, err)
		}
	}
	if realLaunch, err := eng.ResolveLaunchExact("REAL"); err != nil || realLaunch == nil {
		t.Fatalf("real user launch must be preserved after PurgeDemoLaunches, got %+v err=%v", realLaunch, err)
	}
	if wallets, err := eng.ListTgWallets(9090); err != nil || len(wallets) != 1 {
		t.Fatalf("real user wallet must be preserved after PurgeDemoLaunches: len=%d err=%v", len(wallets), err)
	}
}

func TestSpotMarketStatsSubscriptionUpdate(t *testing.T) {
	lighter := NewLighterClient(Config{})
	hub := NewEventHub()
	sub := hub.Subscribe("markets")
	defer hub.Unsubscribe(sub)

	stream := NewLighterStream("wss://unused", lighter, nil, hub)

	spotFrame := []byte(`{
		"type":"update/spot_market_stats",
		"channel":"spot_market_stats:all",
		"spot_market_stats":{
			"2049":{
				"symbol":"LIT/USDC",
				"market_id":2049,
				"index_price":"2.9501",
				"mid_price":"2.9512",
				"best_ask_price":"2.9520",
				"best_bid_price":"2.9504",
				"last_trade_price":"2.9100",
				"daily_quote_token_volume":"2650123.5",
				"daily_price_change":"3.42"
			}
		}
	}`)
	stream.handleFrame(spotFrame)
	stream.flushDirtyStats()

	sp := lighter.FindSpotByID(2049)
	if sp == nil {
		t.Fatal("expected LIT/USDC spot market 2049")
	}
	if sp.MidPrice != 2.9512 || sp.LastTradePrice != 2.9512 || sp.BestBidPrice != 2.9504 || sp.BestAskPrice != 2.9520 {
		t.Fatalf("expected live spot mid/bid/ask applied, got %+v", sp)
	}

	select {
	case msg := <-sub:
		if !strings.Contains(string(msg), `"MARKET_STATS"`) || !strings.Contains(string(msg), `"midPrice":2.9512`) {
			t.Fatalf("unexpected MARKET_STATS payload: %s", string(msg))
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("expected MARKET_STATS event broadcast on markets topic")
	}
}

func TestCandleStoreHistoricalPaginationBefore(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenDB(filepath.Join(tmpDir, "hist.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	const bucketMs = int64(15 * 60 * 1000)
	nowBucket := (time.Now().UnixMilli() / bucketMs) * bucketMs

	olderBars := make([]LighterCandle, 0, 60)
	for i := 119; i >= 60; i-- {
		px := 55000.0 + float64(119-i)*15
		olderBars = append(olderBars, LighterCandle{
			T: nowBucket - int64(i)*bucketMs,
			O: px, H: px + 20, L: px - 20, C: px + 8, V: 12, Q: px * 12,
		})
	}
	var markHits atomic.Int32
	var tradeHits atomic.Int32
	var lastRequestedEnd atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "markPriceCandles") {
			markHits.Add(1)
		} else {
			tradeHits.Add(1)
		}
		lastRequestedEnd.Store(r.URL.Query().Get("end_timestamp"))
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "r": "15m", "c": olderBars})
	}))
	defer srv.Close()

	lighter := NewLighterClient(Config{LighterAPIBase: srv.URL})
	cs := NewCandleStore(db, lighter, NewEventHub())
	lighter.AttachRealtime(cs, nil)

	// Seed recent 60 bars directly
	recent := make([]LighterCandle, 0, 60)
	for i := 59; i >= 0; i-- {
		px := 57000.0 + float64(59-i)*10
		recent = append(recent, LighterCandle{
			T: nowBucket - int64(i)*bucketMs,
			O: px, H: px + 15, L: px - 15, C: px + 5, V: 20, Q: px * 20,
		})
	}
	if err := cs.persistBatch(1, "15m", recent, false); err != nil {
		t.Fatalf("persistBatch: %v", err)
	}

	got, err := cs.GetCandlesBefore(context.Background(), 1, "15m", 60, recent[0].T)
	if err != nil {
		t.Fatalf("GetCandlesBefore: %v", err)
	}
	if len(got) != 60 {
		t.Fatalf("expected 60 older bars, got %d", len(got))
	}
	if got[len(got)-1].T != recent[0].T-bucketMs {
		t.Fatalf("expected zero gap between pages: got last=%d, want %d", got[len(got)-1].T, recent[0].T-bucketMs)
	}
	expectedEndSec := fmt.Sprintf("%d", (recent[0].T/1000)-1)
	if gotEnd, _ := lastRequestedEnd.Load().(string); gotEnd != expectedEndSec {
		t.Fatalf("expected end_timestamp=%s (1s before boundary for zero-gap paging), got %s", expectedEndSec, gotEnd)
	}
	if markHits.Load() != 1 || tradeHits.Load() != 1 {
		t.Fatalf("expected 1 markPriceCandles + 1 candles hit on cold page, got mark=%d trade=%d", markHits.Load(), tradeHits.Load())
	}

	// Mark backfill done and verify second call serves straight from SQLite with zero upstream calls
	_, _ = db.Exec(`UPDATE lighter_candle_sync SET backfill_done=1 WHERE market_id=1 AND tf='15m'`)
	gotCached, err := cs.GetCandlesBefore(context.Background(), 1, "15m", 60, recent[0].T)
	if err != nil || len(gotCached) != 60 {
		t.Fatalf("expected 60 cached bars on second call, got %d (err=%v)", len(gotCached), err)
	}
	if markHits.Load() != 1 || tradeHits.Load() != 1 {
		t.Fatalf("expected cached read to avoid upstream calls, got mark=%d trade=%d", markHits.Load(), tradeHits.Load())
	}
}

func TestMarkPriceCandlesAndVolumeMerge(t *testing.T) {
	const bucketMs = int64(15 * 60 * 1000)
	nowBucket := (time.Now().UnixMilli() / bucketMs) * bucketMs

	// Mark price bars are smooth and continuous (e.g. ZK / Spot SKY)
	markBars := []LighterCandle{
		{T: nowBucket - 2*bucketMs, O: 0.00580, H: 0.00592, L: 0.00578, C: 0.00590},
		{T: nowBucket - 1*bucketMs, O: 0.00590, H: 0.00605, L: 0.00588, C: 0.00602},
		{T: nowBucket, O: 0.00602, H: 0.00624, L: 0.00600, C: 0.00621},
	}
	// Raw trade candles are flat dashes with sparse volume prints
	tradeBars := []LighterCandle{
		{T: nowBucket - 2*bucketMs, O: 0.00579, H: 0.00579, L: 0.00579, C: 0.00579, V: 0, Q: 0},
		{T: nowBucket - 1*bucketMs, O: 0.00579, H: 0.00579, L: 0.00579, C: 0.00579, V: 0, Q: 0},
		{T: nowBucket, O: 0.00618, H: 0.00618, L: 0.00618, C: 0.00618, V: 1500, Q: 9.27},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "markPriceCandles") {
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "r": "15m", "c": markBars})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "r": "15m", "c": tradeBars})
	}))
	defer srv.Close()

	lighter := NewLighterClient(Config{LighterAPIBase: srv.URL})
	got, err := lighter.fetchUpstreamCandles(context.Background(), 56, "15m", 30, 0)
	if err != nil {
		t.Fatalf("fetchUpstreamCandles: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 merged bars, got %d", len(got))
	}
	// Verify continuous Mark Price OHLC preserved (not flat trade dashes) + merged trade volume
	if got[1].O != got[0].C || got[2].O != got[1].C {
		t.Fatalf("expected seamless open == prev.close: %+v", got)
	}
	if got[1].H != 0.00605 || got[1].C != 0.00602 {
		t.Fatalf("expected Mark Price OHLC on quiet bar, got %+v", got[1])
	}
	if got[2].V != 1500 || got[2].Q != 9.27 {
		t.Fatalf("expected trade volume merged onto mark candle, got %+v", got[2])
	}
}

func TestCandleStoreStaleHeadAndTradeVolumeIsolation(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenDB(filepath.Join(tmpDir, "stale.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	const bucketMs = int64(15 * 60 * 1000)
	nowBucket := (time.Now().UnixMilli() / bucketMs) * bucketMs

	freshBars := make([]LighterCandle, 0, 50)
	for i := 49; i >= 0; i-- {
		o := 1.10 + float64(49-i)*0.001
		c := o + 0.001
		freshBars = append(freshBars, LighterCandle{
			T: nowBucket - int64(i)*bucketMs,
			O: o, H: c + 0.0005, L: o - 0.0005, C: c, V: 100, Q: 110,
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "r": "15m", "c": freshBars})
	}))
	defer srv.Close()

	lighter := NewLighterClient(Config{LighterAPIBase: srv.URL})
	cs := NewCandleStore(db, lighter, NewEventHub())
	lighter.AttachRealtime(cs, nil)

	// Seed SQLite 2 closed bars stale (30 minutes behind currentBucketMs)
	if err := cs.persistBatch(60, "15m", freshBars[:47], false); err != nil {
		t.Fatalf("persistBatch: %v", err)
	}

	// GetCandles must reconcile synchronously instead of returning a 30m-stale chart
	got, err := cs.GetCandles(context.Background(), 60, "15m", 50)
	if err != nil {
		t.Fatalf("GetCandles: %v", err)
	}
	if len(got) != 50 || got[len(got)-1].T != nowBucket {
		t.Fatalf("expected synchronous head reconcile up to %d, got len=%d last=%d", nowBucket, len(got), got[len(got)-1].T)
	}

	// ApplyTradeVolume must add volume without letting an outlier trade spike Mark Price OHLC
	before := got[len(got)-1]
	cs.ApplyTradeVolume(60, 0.50, 25, 28, nowBucket+5_000, false)
	gotAfter, err := cs.GetCandles(context.Background(), 60, "15m", 50)
	if err != nil {
		t.Fatalf("GetCandles after trade volume: %v", err)
	}
	after := gotAfter[len(gotAfter)-1]
	if after.L < 1.0 {
		t.Fatalf("outlier trade price spiked Mark Price low: %+v", after)
	}
	if after.V < before.V+25 {
		t.Fatalf("expected trade volume accumulated >= %.1f, got %.1f", before.V+25, after.V)
	}
}

func TestCandleStoreHotRAMCacheAndBundleAndGzip(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenDB(filepath.Join(tmpDir, "hot_cache.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	var upstreamHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		tf := r.URL.Query().Get("resolution")
		if tf == "" {
			tf = "15m"
		}
		normTF, sec := normalizeTF(tf)
		bucketMs := sec * 1000
		nowBucket := (time.Now().UnixMilli() / bucketMs) * bucketMs
		bars := make([]LighterCandle, 0, 120)
		for i := 119; i >= 0; i-- {
			px := 60000.0 + float64(119-i)*2.0
			bars = append(bars, LighterCandle{
				T: nowBucket - int64(i)*bucketMs,
				O: px, H: px + 5, L: px - 5, C: px + 2, V: 10, Q: px * 10,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "r": normTF, "c": bars})
	}))
	defer srv.Close()

	lighter := NewLighterClient(Config{LighterAPIBase: srv.URL})
	cs := NewCandleStore(db, lighter, NewEventHub())
	lighter.AttachRealtime(cs, nil)

	// 1. Seed 15m via persistBatch (which hydrates hot RAM cache immediately)
	const bucketMs = int64(15 * 60 * 1000)
	nowBucket := (time.Now().UnixMilli() / bucketMs) * bucketMs
	seeded := make([]LighterCandle, 0, 200)
	for i := 199; i >= 0; i-- {
		px := 59000.0 + float64(199-i)*3.0
		seeded = append(seeded, LighterCandle{
			T: nowBucket - int64(i)*bucketMs,
			O: px, H: px + 6, L: px - 6, C: px + 3, V: 15, Q: px * 15,
		})
	}
	if err := cs.persistBatch(1, "15m", seeded, true); err != nil {
		t.Fatalf("persistBatch: %v", err)
	}

	// Mark backfill done so GetCandlesBefore hits hot RAM without triggering upstream prefetch
	cs.mu.Lock()
	if s := cs.hot[candleKey{marketID: 1, tf: "15m"}]; s != nil {
		s.backfillDone = true
	}
	cs.mu.Unlock()

	hitsBefore := upstreamHits.Load()
	tail, err := cs.GetCandles(context.Background(), 1, "15m", 100)
	if err != nil || len(tail) != 100 {
		t.Fatalf("expected 100 hot RAM tail candles, got len=%d err=%v", len(tail), err)
	}
	older, err := cs.GetCandlesBefore(context.Background(), 1, "15m", 80, tail[0].T)
	if err != nil || len(older) != 80 {
		t.Fatalf("expected 80 hot RAM historical candles, got len=%d err=%v", len(older), err)
	}
	if older[len(older)-1].T != tail[0].T-bucketMs {
		t.Fatalf("expected contiguous hot RAM pagination: olderLast=%d tailFirst=%d", older[len(older)-1].T, tail[0].T)
	}
	if upstreamHits.Load() != hitsBefore {
		t.Fatalf("expected 0 upstream calls on hot RAM hits, got +%d", upstreamHits.Load()-hitsBefore)
	}

	// 2. Live tick must update hot RAM tail in O(1)
	cs.ApplyLiveTick(1, 61234.5, 0, 0, nowBucket+4000, false)
	afterLive, err := cs.GetCandles(context.Background(), 1, "15m", 20)
	if err != nil || len(afterLive) != 20 || afterLive[len(afterLive)-1].C != 61234.5 {
		t.Fatalf("expected O(1) live tick close=61234.5 in hot RAM, got len=%d last=%+v (err=%v)", len(afterLive), afterLive[len(afterLive)-1], err)
	}

	// 3. GetCandlesBundle must return all 6 timeframes in parallel
	bundle := cs.GetCandlesBundle(context.Background(), 1, 60)
	for _, tf := range supportedCandleTFs {
		if len(bundle[tf]) < 60 {
			t.Fatalf("expected >=60 bars for bundle tf=%s, got %d", tf, len(bundle[tf]))
		}
	}

	// 4. withGzip middleware: compresses JSON, skips /api/stream SSE, preserves 304 empty body
	mux := http.NewServeMux()
	mux.HandleFunc("/api/test", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":"` + strings.Repeat("lighter-hot-cache-", 64) + `"}`))
	})
	mux.HandleFunc("/api/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: ping\ndata: {}\n\n"))
	})
	mux.HandleFunc("/api/notmod", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	})
	handler := withGzip(mux)

	// 4a. JSON response with Accept-Encoding: gzip must be gzipped and smaller
	req := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding=gzip, got %q", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("expected Vary: Accept-Encoding, got %q", rec.Header().Get("Vary"))
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	decoded, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || !strings.Contains(string(decoded), "lighter-hot-cache-") {
		t.Fatalf("decoded gzip payload invalid: err=%v len=%d", err, len(decoded))
	}

	// 4b. SSE /api/stream must bypass gzip
	sseReq := httptest.NewRequest(http.MethodGet, "/api/stream", nil)
	sseReq.Header.Set("Accept-Encoding", "gzip")
	sseRec := httptest.NewRecorder()
	handler.ServeHTTP(sseRec, sseReq)
	if sseRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("SSE /api/stream must never be gzip-encoded, got %q", sseRec.Header().Get("Content-Encoding"))
	}

	// 4c. 304 Not Modified must have empty body and no Content-Encoding
	nmReq := httptest.NewRequest(http.MethodGet, "/api/notmod", nil)
	nmReq.Header.Set("Accept-Encoding", "gzip")
	nmRec := httptest.NewRecorder()
	handler.ServeHTTP(nmRec, nmReq)
	if nmRec.Code != http.StatusNotModified || nmRec.Body.Len() != 0 || nmRec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("304 response corrupted: code=%d len=%d enc=%q", nmRec.Code, nmRec.Body.Len(), nmRec.Header().Get("Content-Encoding"))
	}
}

func TestCandleStoreHistoricalBackfillNeverPoisonsHotCache(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenDB(filepath.Join(tmpDir, "no_poison.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	const bucketMs = int64(15 * 60 * 1000)
	nowBucket := (time.Now().UnixMilli() / bucketMs) * bucketMs

	// Seed continuous recent bars (last 600 bars = ~6 days) into SQLite only (cold RAM hot cache)
	recent := make([]LighterCandle, 0, 600)
	for i := 599; i >= 0; i-- {
		px := 4.50 + float64(599-i)*0.001
		recent = append(recent, LighterCandle{
			T: nowBucket - int64(i)*bucketMs,
			O: px, H: px + 0.01, L: px - 0.01, C: px + 0.001, V: 10, Q: px * 10,
		})
	}
	// Ancient bars from 3 months ago (~8,000 bars earlier, simulating Aug -> Nov cliff scenario!)
	ancient := make([]LighterCandle, 0, 500)
	for i := 8500; i > 8000; i-- {
		px := 3.80 + float64(8500-i)*0.001
		ancient = append(ancient, LighterCandle{
			T: nowBucket - int64(i)*bucketMs,
			O: px, H: px + 0.01, L: px - 0.01, C: px + 0.001, V: 5, Q: px * 5,
		})
	}

	// Upstream server always returns 500 error to prove SQLite + hot cache MUST NEVER fall back to ancient bars
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer srv.Close()

	lighter := NewLighterClient(Config{LighterAPIBase: srv.URL})
	cs := NewCandleStore(db, lighter, NewEventHub())
	lighter.AttachRealtime(cs, nil)

	// 1. Persist recent bars into SQLite, then evict s.hot (simulating boot where only top 300 series preload)
	if err := cs.persistBatch(2051, "15m", recent, false); err != nil {
		t.Fatalf("persist recent: %v", err)
	}
	cs.mu.Lock()
	delete(cs.hot, candleKey{marketID: 2051, tf: "15m"})
	cs.mu.Unlock()

	// 2. Simulate background runBackfillLoop persisting a 3-month-old historical chunk (isHistorical = true)
	if err := cs.persistBatchWithMode(2051, "15m", ancient, false, true); err != nil {
		t.Fatalf("persist ancient historical chunk: %v", err)
	}

	// s.hot must NOT have been created with ancient bars!
	cs.mu.RLock()
	_, hotExists := cs.hot[candleKey{marketID: 2051, tf: "15m"}]
	cs.mu.RUnlock()
	if hotExists {
		t.Fatalf("historical backfill chunk must NEVER create a cold s.hot entry")
	}

	// 3. GetCandles(countBack=500) must return strictly contiguous recent bars ending at nowBucket (ZERO 3-month gap!)
	got, err := cs.GetCandles(context.Background(), 2051, "15m", 500)
	if err != nil {
		t.Fatalf("GetCandles: %v", err)
	}
	if len(got) != 500 || got[len(got)-1].T != nowBucket {
		t.Fatalf("expected 500 live contiguous bars ending at %d, got len=%d last=%d", nowBucket, len(got), got[len(got)-1].T)
	}
	for i := 1; i < len(got); i++ {
		if got[i].T-got[i-1].T > bucketMs {
			t.Fatalf("gap leaked into GetCandles at idx %d: %d -> %d", i, got[i-1].T, got[i].T)
		}
	}

	// 4. Even when s.hot IS warm (600 recent bars), persisting another disconnected ancient chunk must NOT splice a gap into s.hot!
	if err := cs.persistBatchWithMode(2051, "15m", ancient, false, true); err != nil {
		t.Fatalf("persist second ancient chunk: %v", err)
	}
	got1000, err := cs.GetCandles(context.Background(), 2051, "15m", 1000)
	if err != nil {
		t.Fatalf("GetCandles 1000: %v", err)
	}
	if len(got1000) != 600 {
		t.Fatalf("expected strictly 600 contiguous bars (ancient disconnected bars excluded), got %d", len(got1000))
	}
	for i := 1; i < len(got1000); i++ {
		if got1000[i].T-got1000[i-1].T > bucketMs {
			t.Fatalf("gap spliced into s.hot at idx %d: %d -> %d", i, got1000[i-1].T, got1000[i].T)
		}
	}

	// 5. GetCandlesBefore right before recent[0] must NOT return ancient 3-month-old bars across the gap!
	older, err := cs.GetCandlesBefore(context.Background(), 2051, "15m", 200, recent[0].T)
	if err != nil {
		t.Fatalf("GetCandlesBefore err: %v", err)
	}
	if len(older) != 0 {
		t.Fatalf("expected 0 bars (refuse stitching 3-month gap when upstream fails), got %d bars ending at %d (want boundary %d)",
			len(older), older[len(older)-1].T, recent[0].T)
	}

	// 6. nextStaleOrMissingHead must prioritize stale 1m head over fresh 15m head!
	stale1m := []LighterCandle{{T: nowBucket - 10*60*1000, O: 4.5, H: 4.6, L: 4.4, C: 4.55}}
	if err := cs.persistBatch(2051, "1m", stale1m, false); err != nil {
		t.Fatalf("persist stale 1m: %v", err)
	}
	mid, tf, found := cs.nextStaleOrMissingHead([]int{2051}, []string{"15m", "1m"}, map[candleKey]time.Time{})
	if !found || mid != 2051 || tf != "1m" {
		t.Fatalf("expected stale 1m head to be picked first, got found=%v mid=%d tf=%s", found, mid, tf)
	}
}

func TestMinQuote1xSafeRoundingAndWSAccountSync(t *testing.T) {
	// 1. $10 margin @ 1x on LIT ($2.053 ask, $2.0526 mark, min_quote=$10, size_dec=2)
	// Old math.Round gave 4.87 LIT -> 4.87 * 2.0526 = $9.996 < $10.00 (rejected!).
	scaled := computeSafeScaledBase(10.0/2.053, 2.053, 2.0526, 10.0, 1.0, 1.0, 29.95, "PERP", false, 2)
	actualLit := float64(scaled) / 100.0
	if actualLit*2.0526 < 10.00 {
		t.Fatalf("expected $10 @ 1x on LIT to safely exceed $10.00 min_quote_amount, got %.2f LIT ($%.4f)", actualLit, actualLit*2.0526)
	}

	// 2. Real-time WS account_all + user_stats updates hot RAM cache immediately & triggers PORTFOLIO_UPDATE SSE
	var upstreamFail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if upstreamFail.Load() {
			http.Error(w, "upstream overloaded", http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 200,
			"accounts": []map[string]any{{
				"account_index":        774404,
				"account_trading_mode": 1,
				"available_balance":    "29.95",
				"collateral":           "29.95",
				"total_asset_value":    "29.95",
			}},
		})
	}))
	defer srv.Close()

	cfg := Config{LighterAPIBase: srv.URL}
	lighter := NewLighterClient(cfg)
	hub := NewEventHub()
	stream := NewLighterStream("wss://unused", lighter, nil, hub)
	lighter.AttachRealtime(nil, stream)

	addr := "0x3e737A0d3a59D15a104195877492043DfF6e19B5"
	snap := lighter.FetchCoreAccount(context.Background(), addr)
	if !snap.Found || snap.AccountIndex != 774404 || snap.AvailableUsdc != 29.95 {
		t.Fatalf("unexpected initial account snapshot: %+v", snap)
	}

	// Transient 429 must NEVER poison cache with NOT_REGISTERED ($0.00)
	upstreamFail.Store(true)
	snapRetry := lighter.FetchCoreAccountFresh(context.Background(), addr)
	if !snapRetry.Found || snapRetry.AvailableUsdc != 29.95 {
		t.Fatalf("expected last-known-good snapshot preserved on transient 429, got %+v", snapRetry)
	}

	// Live WS account_all + user_stats frames update positions and available balance in RAM in O(1)
	acctAllFrame := []byte(`{
		"type":"update/account_all",
		"channel":"account_all:774404",
		"positions":{
			"120":{"market_id":120,"symbol":"LIT","initial_margin_fraction":"20.00","sign":1,"position":"24.35","avg_entry_price":"2.0526","position_value":"49.88","unrealized_pnl":"-0.09","liquidation_price":"0.9347","margin_mode":0}
		},
		"assets":{
			"3":{"symbol":"USDC","asset_id":3,"balance":"0","locked_balance":"0","margin_balance":"29.95"}
		}
	}`)
	userStatsFrame := []byte(`{
		"type":"update/user_stats",
		"channel":"user_stats:774404",
		"stats":{"collateral":"29.95","portfolio_value":"29.86","available_balance":"19.87","account_trading_mode":1}
	}`)
	stream.handleFrame(acctAllFrame)
	stream.handleFrame(userStatsFrame)

	cached, ok := lighter.GetCachedCoreAccount(addr)
	if !ok || len(cached.Positions) != 1 || cached.Positions[0].Symbol != "LIT" || cached.Positions[0].SizeBase != 24.35 {
		t.Fatalf("expected WS account_all position in RAM, got ok=%v snap=%+v", ok, cached)
	}
	if cached.AvailableUsdc != 19.87 || cached.TotalAssetValue != 29.86 {
		t.Fatalf("expected WS user_stats balances in RAM, got avail=%.2f total=%.2f", cached.AvailableUsdc, cached.TotalAssetValue)
	}
}

func TestTelegramBotTpSlHelpers(t *testing.T) {
	longPos := &CorePositionView{
		MarketID:         120,
		Symbol:           "LIT",
		Side:             "LONG",
		SizeBase:         15.0,
		EntryPrice:       2.0,
		MarginUsd:        10.0,
		NotionalUsd:      30.0,
		Leverage:         3,
		UnrealizedPnlUsd: 0.75,
		RealizedPnlUsd:   0.25,
	}
	totUsd, totPct := calcCorePosTotalPnl(longPos)
	if math.Abs(totUsd-1.0) > 1e-6 || math.Abs(totPct-10.0) > 1e-6 {
		t.Fatalf("expected total PnL $1.00 (+10%%), got %.4f (%.2f%%)", totUsd, totPct)
	}

	tpLong := calcCoreTpSlTargetFromRoe(longPos, "TP", 30, 4) // 30% ROE / 3x = +10% move => $2.20
	slLong := calcCoreTpSlTargetFromRoe(longPos, "SL", 15, 4) // -15% ROE / 3x = -5% move => $1.90
	if math.Abs(tpLong-2.20) > 1e-4 || math.Abs(slLong-1.90) > 1e-4 {
		t.Fatalf("unexpected LONG TP/SL targets: tp=%.4f sl=%.4f", tpLong, slLong)
	}
	projUsd, projPct := calcCoreTpSlProjection(longPos, tpLong)
	if math.Abs(projUsd-3.0) > 1e-4 || math.Abs(projPct-30.0) > 1e-4 {
		t.Fatalf("unexpected LONG TP projection: usd=%.4f pct=%.2f", projUsd, projPct)
	}

	shortPos := &CorePositionView{
		MarketID:    120,
		Symbol:      "LIT",
		Side:        "SHORT",
		SizeBase:    15.0,
		EntryPrice:  2.0,
		MarginUsd:   10.0,
		NotionalUsd: 30.0,
		Leverage:    3,
	}
	tpShort := calcCoreTpSlTargetFromRoe(shortPos, "TP", 30, 4) // -10% move => $1.80
	slShort := calcCoreTpSlTargetFromRoe(shortPos, "SL", 15, 4) // +5% move => $2.10
	if math.Abs(tpShort-1.80) > 1e-4 || math.Abs(slShort-2.10) > 1e-4 {
		t.Fatalf("unexpected SHORT TP/SL targets: tp=%.4f sl=%.4f", tpShort, slShort)
	}

	orders := []CoreTpSlOrder{
		{ID: "ord_old", MarketID: 120, OrderKind: "TP", TriggerPrice: 2.15, Status: "CANCELLED"},
		{ID: "ord_tp", MarketID: 120, OrderKind: "TP", TriggerPrice: 2.35, Status: "ACTIVE"},
		{ID: "ord_sl", MarketID: 120, OrderKind: "SL", TriggerPrice: 1.85, Status: "ACTIVE"},
	}
	tp, sl := findActiveTpSlForMarket(orders, 120)
	if tp == nil || tp.ID != "ord_tp" || sl == nil || sl.ID != "ord_sl" {
		t.Fatalf("unexpected active TP/SL lookup: tp=%+v sl=%+v", tp, sl)
	}
}

func TestCandleStoreHotRAMTruncationFallsThroughToSQLite(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenDB(filepath.Join(tmpDir, "ram_trunc.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	cfg := Config{LighterAPIBase: "http://127.0.0.1:1"}
	lighter := NewLighterClient(cfg)
	cs := NewCandleStore(db, lighter, NewEventHub())
	lighter.AttachRealtime(cs, nil)

	// Persist 1600 contiguous 15m bars (> maxHotBarsPerSeries = 1200) and mark backfill_done = 1
	const totalBars = maxHotBarsPerSeries + 400
	const bucketMs int64 = 15 * 60 * 1000
	nowBucket := (time.Now().UnixMilli() / bucketMs) * bucketMs
	all := make([]LighterCandle, 0, totalBars)
	for i := 0; i < totalBars; i++ {
		ts := nowBucket - int64(totalBars-1-i)*bucketMs
		px := 2.0 + float64(i)*0.001
		all = append(all, LighterCandle{T: ts, O: px, H: px + 0.01, L: px - 0.01, C: px, V: 100, Q: 200})
	}
	if err := cs.persistBatch(120, "15m", all, true); err != nil {
		t.Fatalf("persistBatch: %v", err)
	}

	// Hydrate hot RAM from SQLite (holds only newest 1200 bars; ramTruncated must be true)
	hotBars, _, done := cs.hydrateHotFromSQLite(120, "15m", bucketMs)
	if !done || len(hotBars) != maxHotBarsPerSeries {
		t.Fatalf("expected %d hydrated hot bars with done=true, got len=%d done=%v", maxHotBarsPerSeries, len(hotBars), done)
	}

	// Scrolling past the 1200-bar hot RAM boundary MUST fall through to SQLite and return ALL 400 older bars!
	ramOldest := hotBars[0].T
	older, err := cs.GetCandlesBefore(context.Background(), 120, "15m", 500, ramOldest)
	if err != nil {
		t.Fatalf("GetCandlesBefore across RAM boundary: %v", err)
	}
	if len(older) != 400 {
		t.Fatalf("expected 400 older bars from SQLite beyond 1200-bar RAM window, got %d", len(older))
	}
	if older[0].T != all[0].T || older[len(older)-1].T != ramOldest-bucketMs {
		t.Fatalf("unexpected older range: got [%d..%d] want [%d..%d]", older[0].T, older[len(older)-1].T, all[0].T, ramOldest-bucketMs)
	}

	// Partial overlap across the RAM boundary (e.g. 20 bars inside RAM + 480 in SQLite) must also return full 500 bars
	nearBoundary := hotBars[20].T
	spanning, err := cs.GetCandlesBefore(context.Background(), 120, "15m", 500, nearBoundary)
	if err != nil {
		t.Fatalf("GetCandlesBefore spanning RAM boundary: %v", err)
	}
	if len(spanning) != 420 {
		t.Fatalf("expected 420 contiguous bars spanning RAM+SQLite boundary, got %d", len(spanning))
	}
}
