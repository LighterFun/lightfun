package main

import (
	"bytes"
	"context"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestSecp256k1KeyDerivationAndEncryption(t *testing.T) {
	// Known Ethereum secp256k1 test vector: privkey = 1 -> 0x7E5F4552091A69125d5DfCb7b8C2659029395Bdf
	pk := strings.Repeat("0", 63) + "1"
	gotHex, addr, err := ImportEvmPrivateKey("0x" + pk)
	if err != nil {
		t.Fatalf("import vector key: %v", err)
	}
	if gotHex != pk {
		t.Fatalf("expected normalized hex %s, got %s", pk, gotHex)
	}
	wantAddr := "0x7E5F4552091A69125d5DfCb7b8C2659029395Bdf"
	if addr != wantAddr {
		t.Fatalf("expected EIP-55 address %s, got %s", wantAddr, addr)
	}

	genHex, genAddr, err := GenerateEvmKeypair()
	if err != nil || len(genHex) != 64 || !evmAddrRe.MatchString(genAddr) {
		t.Fatalf("generate keypair failed: err=%v addr=%s", err, genAddr)
	}

	enc, err := encryptSecret(genHex, "test-secret-key")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	dec, err := decryptSecret(enc, "test-secret-key")
	if err != nil || dec != genHex {
		t.Fatalf("decrypt mismatch: err=%v", err)
	}
}

func TestUnifiedBalancesBridgeWalletsAndCharts(t *testing.T) {
	eng := newTestEngine(t)
	eng.SeedInitialEcosystem()

	u, w, err := eng.EnsureTgUser(1001, "trader", "Alex")
	if err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	if u.ActiveWalletID != w.ID || !evmAddrRe.MatchString(w.Address) {
		t.Fatalf("invalid provisioned wallet: %+v", w)
	}

	// Create second wallet and delete it cleanly
	w2, err := eng.CreateTgWallet(1001, "Sniper")
	if err != nil || w2.Address == w.Address {
		t.Fatalf("create second wallet failed: %v", err)
	}
	if err := eng.DeleteTgWallet(1001, w2.ID); err != nil {
		t.Fatalf("delete second wallet failed: %v", err)
	}
	if err := eng.DeleteTgWallet(1001, w.ID); err == nil {
		t.Fatalf("expected error deleting last remaining wallet")
	}

	core0, evm0, err := eng.GetLedgerBalances(w.Address)
	if err != nil || core0 != eng.cfg.DefaultCoreUSDC || evm0 != eng.cfg.DefaultEvmUSDC {
		t.Fatalf("unexpected initial balances: core=%.2f evm=%.2f err=%v", core0, evm0, err)
	}

	// Bridge $1000 Core -> EVM
	bt, err := eng.BridgeUSDC(w.Address, "LIGHTER_CORE", "LIGHTER_EVM", 1000)
	if err != nil || bt.AmountUsdc != 1000 {
		t.Fatalf("bridge failed: %v", err)
	}
	core1, evm1, _ := eng.GetLedgerBalances(w.Address)
	if core1 != core0-1000 || evm1 != evm0+1000 {
		t.Fatalf("balances after bridge wrong: core=%.2f evm=%.2f", core1, evm1)
	}

	// Buy $500 of BTC5X (EVM launch) -> deducts from Lighter EVM balance
	detail, err := eng.ResolveLaunch("BTC5X")
	if err != nil || detail == nil {
		t.Fatalf("resolve BTC5X failed: %v", err)
	}
	tr, _, err := eng.ExecuteTrade(detail.ID, TradeRequestInput{
		TraderAddress:  w.Address,
		Side:           "BUY",
		Amount:         500,
		MaxSlippageBps: 300,
	})
	if err != nil || tr.TokenAmount <= 0 {
		t.Fatalf("buy failed: %v", err)
	}
	_, evm2, _ := eng.GetLedgerBalances(w.Address)
	if evm2 > evm1-499.9 || evm2 < evm1-500.1 {
		t.Fatalf("expected EVM balance %.2f, got %.2f", evm1-500, evm2)
	}

	// Render token PNG chart, OHLCV candle chart, and PnL card
	pos, err := eng.GetPositionForLaunch(w.Address, detail.ID)
	if err != nil || pos == nil || pos.Balance <= 0 {
		t.Fatalf("expected open position, got %+v err=%v", pos, err)
	}
	updated, _ := eng.GetLaunchDetail(detail.ID)
	chartBytes, err := RenderTokenChartPNG(updated, pos.AvgEntryPriceUsdc, "5m")
	if err != nil {
		t.Fatalf("render token chart png: %v", err)
	}
	if cfgImg, err := png.DecodeConfig(bytes.NewReader(chartBytes)); err != nil || cfgImg.Width != 1280 || cfgImg.Height != 720 {
		t.Fatalf("invalid token chart png: err=%v size=%dx%d", err, cfgImg.Width, cfgImg.Height)
	}

	candles := []LighterCandle{
		{T: 1, O: 60000, H: 60500, L: 59800, C: 60300, V: 120, Q: 7200000},
		{T: 2, O: 60300, H: 60900, L: 60100, C: 60800, V: 180, Q: 10900000},
		{T: 3, O: 60800, H: 61000, L: 60200, C: 60400, V: 95, Q: 5700000},
	}
	candleBytes, err := RenderCandlesChartPNG("BTC", "PERP 50X", "15m", candles)
	if err != nil {
		t.Fatalf("render candle chart png: %v", err)
	}
	if cfgImg, err := png.DecodeConfig(bytes.NewReader(candleBytes)); err != nil || cfgImg.Width != 1280 || cfgImg.Height != 720 {
		t.Fatalf("invalid candle chart png: err=%v size=%dx%d", err, cfgImg.Width, cfgImg.Height)
	}

	pnlBytes, err := RenderPnLCardPNG(pos, w.Address)
	if err != nil {
		t.Fatalf("render pnl png: %v", err)
	}
	if pnlCfg, err := png.DecodeConfig(bytes.NewReader(pnlBytes)); err != nil || pnlCfg.Width != 900 || pnlCfg.Height != 480 {
		t.Fatalf("invalid pnl png: err=%v size=%dx%d", err, pnlCfg.Width, pnlCfg.Height)
	}
}

func TestLimitOrderTakeProfitAutoExecution(t *testing.T) {
	eng := newTestEngine(t)
	eng.SeedInitialEcosystem()

	u, w, err := eng.EnsureTgUser(2002, "sniper", "Max")
	if err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	detail, _ := eng.ResolveLaunch("LGOLD")
	if detail == nil {
		t.Fatalf("LGOLD seed launch missing")
	}

	_, afterBuy, err := eng.ExecuteTrade(detail.ID, TradeRequestInput{
		TraderAddress:  w.Address,
		Side:           "BUY",
		Amount:         500,
		MaxSlippageBps: 500,
	})
	if err != nil {
		t.Fatalf("initial buy: %v", err)
	}

	ord, err := eng.CreateLimitOrder(CreateOrderInput{
		TelegramID:      u.TelegramID,
		TraderAddress:   w.Address,
		LaunchID:        detail.ID,
		OrderType:       "TAKE_PROFIT",
		TriggerMcapUsdc: afterBuy.MarketCapUsdc * 1.05,
		SellPct:         50,
	})
	if err != nil || ord.Status != "OPEN" {
		t.Fatalf("create TP order failed: %+v err=%v", ord, err)
	}

	whale := "0x8894E0a0c962CB723c1976a4421c95949bE2D4E3"
	if _, _, err = eng.ExecuteTrade(detail.ID, TradeRequestInput{
		TraderAddress:  whale,
		Side:           "BUY",
		Amount:         5000,
		MaxSlippageBps: 500,
	}); err != nil {
		t.Fatalf("whale buy: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := eng.ListLimitOrders(w.Address, detail.ID, "FILLED")
		if len(list) == 1 && list[0].ID == ord.ID && list[0].TxHash != "" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	all, _ := eng.ListLimitOrders(w.Address, detail.ID, "ALL")
	t.Fatalf("expected TP order to fill automatically, got %+v", all)
}

func TestRichMessageFormattingAndBotViews(t *testing.T) {
	eng := newTestEngine(t)
	eng.SeedInitialEcosystem()
	bot := NewBot(eng.cfg, eng, eng.lighter, eng.hub)

	u, w, err := eng.EnsureTgUser(3003, "tester", "Test")
	if err != nil {
		t.Fatalf("ensure user: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	homeTxt, homeKb := bot.renderHome(ctx, u, w, "")
	wantCopy := `<tg-button type="copy_text" text="` + w.Address + `">` + shortAddress(w.Address) + `</tg-button>`
	if !strings.Contains(homeTxt, wantCopy) {
		t.Fatalf("home view missing inline copy_text address button:\n%s", homeTxt)
	}
	if !strings.Contains(homeTxt, `data="lc:0">Lighter Core</tg-button>`) ||
		!strings.Contains(homeTxt, `data="m:E:A:m:0">Lighter EVM</tg-button>`) ||
		!strings.Contains(homeTxt, `data="m:L:A:m:0">LightFun</tg-button>`) {
		t.Fatalf("home view missing clickable Lighter Core / Lighter EVM / LightFun links:\n%s", homeTxt)
	}
	if strings.Contains(homeTxt, ">Positions<") || strings.Contains(homeTxt, ">Rewards<") {
		t.Fatalf("home view must not include Positions or Rewards lines:\n%s", homeTxt)
	}
	assertCallbacksWithinLimit(t, "home", homeKb)

	// Lighter Core overview: must NOT list closed perps, must include Spot Tokens
	lcTxt, lcKb := bot.renderLighterCoreView(ctx, w, 0)
	if !strings.Contains(lcTxt, "Open Perps") || !strings.Contains(lcTxt, "Spot Tokens") {
		t.Fatalf("lighter core view malformed:\n%s", lcTxt)
	}
	assertCallbacksWithinLimit(t, "lighter_core", lcKb)

	// LightFun Launchpad: must include BOTH EVM launches (BTC5X) and Core launches (LCORE)
	lfTxt, lfKb := bot.renderMarkets("L", "A", "m", 0)
	if !strings.Contains(lfTxt, "BTC5X") || !strings.Contains(lfTxt, "LCORE") {
		t.Fatalf("LightFun view must include both EVM and Core launchpad tokens:\n%s", lfTxt)
	}
	assertCallbacksWithinLimit(t, "lightfun", lfKb)

	// Lighter EVM: must include LightFun EVM launches (BTC5X) AND external non-launchpad EVM tokens (WETH / wUSDC)
	evmTxt, evmKb := bot.renderMarkets("E", "A", "m", 0)
	if !strings.Contains(evmTxt, "BTC5X") || !strings.Contains(evmTxt, "WETH") {
		t.Fatalf("Lighter EVM view must include both LightFun EVM and external EVM tokens:\n%s", evmTxt)
	}
	assertCallbacksWithinLimit(t, "lighter_evm", evmKb)

	rm := buildRichMessage(homeTxt, nil, homeKb, "")
	htmlStr, _ := rm["html"].(string)
	if !strings.Contains(htmlStr, "<p>") || !strings.Contains(htmlStr, "<tg-button-row>") {
		t.Fatalf("rich message html malformed: %s", htmlStr)
	}
	if strings.Contains(htmlStr, "Open LightFun") {
		t.Fatalf("home view must not include Open LightFun button while IP-only: %s", htmlStr)
	}
	for _, wantID := range []string{emojiWallet, emojiBridge, emojiRefresh, emojiClose} {
		if !strings.Contains(htmlStr, `emoji-id="`+wantID+`"`) {
			t.Fatalf("home rich html missing custom emoji id %s:\n%s", wantID, htmlStr)
		}
	}

	mkTxt, mkKb := bot.renderMarkets("E", "A", "m", 0)
	if !strings.Contains(mkTxt, "BTC5X") {
		t.Fatalf("markets view missing BTC5X: %s", mkTxt)
	}
	assertCallbacksWithinLimit(t, "markets", mkKb)

	if exactBTC, err := eng.ResolveLaunchExact("BTC"); err != nil || exactBTC != nil {
		t.Fatalf("ResolveLaunchExact(BTC) must not match BTC5X: got %+v err=%v", exactBTC, err)
	}
	d, err := eng.ResolveLaunchExact("BTC5X")
	if err != nil || d == nil {
		t.Fatalf("ResolveLaunchExact(BTC5X) failed: err=%v", err)
	}
	card, err := bot.renderTokenCard(ctx, u, w, d.ID, "5m", "")
	if err != nil || !strings.Contains(card.Text, "BTC5X / USDC") || len(card.ChartPNG) == 0 {
		t.Fatalf("token card failed: err=%v png=%d", err, len(card.ChartPNG))
	}
	cardRM := buildRichMessage(card.Text, card.TopRows, card.Rows, "attach://photo")
	cardHTML, _ := cardRM["html"].(string)
	for _, wantID := range []string{emojiUSDC, emojiBack, emojiRefresh, emojiClose} {
		if !strings.Contains(cardHTML, `emoji-id="`+wantID+`"`) {
			t.Fatalf("token card rich html missing custom emoji id %s", wantID)
		}
	}
	assertCallbacksWithinLimit(t, "token_top", card.TopRows)
	assertCallbacksWithinLimit(t, "token", card.Rows)

	brTxt, brKb := bot.renderBridge(ctx, w, "")
	if strings.Contains(brTxt, "+$7.5K") {
		t.Fatalf("bridge view must not contain fake faucet text: %s", brTxt)
	}
	for _, row := range brKb {
		for _, btn := range row {
			if btn.CallbackData == "fc" || strings.Contains(btn.Text, "+$7.5K") {
				t.Fatalf("bridge view must not include fake faucet button: %+v", btn)
			}
		}
	}
	assertCallbacksWithinLimit(t, "bridge", brKb)
	_, wlKb := bot.renderWallets(ctx, u, "")
	assertCallbacksWithinLimit(t, "wallets", wlKb)
	_, stKb := bot.renderSettings(u)
	assertCallbacksWithinLimit(t, "settings", stKb)

	if h := NewRouter(eng.cfg, eng, eng.lighter, eng.hub); h == nil {
		t.Fatalf("NewRouter returned nil")
	}
}

func assertCallbacksWithinLimit(t *testing.T, view string, kb [][]tgButton) {
	t.Helper()
	for rIdx, row := range kb {
		for cIdx, btn := range row {
			if len(btn.CallbackData) > 64 {
				t.Fatalf("%s button [%d][%d] callback_data exceeds 64 bytes (%d): %s",
					view, rIdx, cIdx, len(btn.CallbackData), btn.CallbackData)
			}
		}
	}
}
