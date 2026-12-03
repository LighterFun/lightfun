package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	lighterclient "github.com/elliottech/lighter-go/client"
)

func TestWebSessionHMACAndEIP191Signature(t *testing.T) {
	masterKey := "0123456789abcdef0123456789abcdef0123456789abcdef"
	privHex, addr, err := GenerateEvmKeypair()
	if err != nil {
		t.Fatalf("GenerateEvmKeypair: %v", err)
	}
	_, otherAddr, err := GenerateEvmKeypair()
	if err != nil {
		t.Fatalf("GenerateEvmKeypair 2: %v", err)
	}

	tok, expMs, err := IssueWebSessionToken(masterKey, addr)
	if err != nil || tok == "" || expMs <= time.Now().UnixMilli() {
		t.Fatalf("IssueWebSessionToken failed: tok=%q exp=%d err=%v", tok, expMs, err)
	}
	gotAddr, ok := VerifyWebSessionToken(masterKey, tok)
	if !ok || !strings.EqualFold(gotAddr, addr) {
		t.Fatalf("VerifyWebSessionToken mismatch: ok=%v got=%s want=%s", ok, gotAddr, addr)
	}
	// Tampering with token or master key must fail
	if _, ok := VerifyWebSessionToken(masterKey, tok+"a"); ok {
		t.Fatal("tampered token must be rejected")
	}
	if _, ok := VerifyWebSessionToken("ffffffffffffffffffffffffffffffffffffffffffffffff", tok); ok {
		t.Fatal("wrong master key must reject token")
	}

	// EIP-191 personal_sign recovery
	msg := "LightFun Trading Session\nAddress: " + addr
	sig, err := SignL1PersonalMessage(privHex, msg)
	if err != nil {
		t.Fatalf("SignL1PersonalMessage: %v", err)
	}
	if err := VerifyEIP191Signature(msg, sig, addr); err != nil {
		t.Fatalf("VerifyEIP191Signature expected valid, got %v", err)
	}
	if err := VerifyEIP191Signature(msg, sig, otherAddr); err == nil {
		t.Fatal("VerifyEIP191Signature must reject mismatched address")
	}
}

func TestNonCustodialWebFlowEndToEnd(t *testing.T) {
	l1PrivHex, userAddr, err := GenerateEvmKeypair()
	if err != nil {
		t.Fatalf("GenerateEvmKeypair user: %v", err)
	}
	vaultPrivHex, vaultAddr, err := GenerateEvmKeypair()
	if err != nil {
		t.Fatalf("GenerateEvmKeypair vault: %v", err)
	}
	vaultAPIPriv, vaultAPIPub, err := lighterclient.GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey vault: %v", err)
	}

	const (
		userAccountIdx  int64 = 77001
		vaultMasterIdx  int64 = 88001
		vaultSubIdx     int64 = 140737488355329 // valid Lighter Subaccount index (MinSubAccountIndex + 1)
	)

	var nextNonce atomic.Int64
	nextNonce.Store(1)
	var sendTxCount atomic.Int32
	var sawChangePubKey, sawCreateOrder, sawWithdraw, sawTransfer atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/account":
			by := r.URL.Query().Get("by")
			val := r.URL.Query().Get("value")
			idx := userAccountIdx
			addr := userAddr
			avail := "500.00"
			if by == "index" && val == "88001" {
				idx = vaultMasterIdx
				addr = vaultAddr
				avail = "500.00"
			} else if by == "l1_address" && strings.EqualFold(val, vaultAddr) {
				idx = vaultMasterIdx
				addr = vaultAddr
				avail = "500.00"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200,
				"accounts": []map[string]any{
					{
						"account_index":      idx,
						"l1_address":         addr,
						"available_balance":  avail,
						"collateral":         avail,
						"total_asset_value":  avail,
						"assets":             []map[string]any{{"symbol": "USDC", "balance": "100.00"}},
						"positions":          []any{},
						"account_trading_mode": 0,
					},
				},
			})
		case "/api/v1/nextNonce":
			n := nextNonce.Add(1) - 1
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "nonce": n})
		case "/api/v1/apikeys":
			// First check fails so ChangePubKey is exercised on first auth
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "api_keys": []any{}})
		case "/api/v1/transferFeeInfo":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "transfer_fee_usdc": 0})
		case "/api/v1/sendTx":
			_ = r.ParseForm()
			txType := r.FormValue("tx_type")
			txInfo := r.FormValue("tx_info")
			if txInfo == "" {
				http.Error(w, `{"code":400,"message":"empty tx_info"}`, http.StatusBadRequest)
				return
			}
			switch txType {
			case "8":
				sawChangePubKey.Store(true)
			case "12":
				sawTransfer.Store(true)
			case "13":
				sawWithdraw.Store(true)
			case "14":
				sawCreateOrder.Store(true)
			}
			n := sendTxCount.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    200,
				"tx_hash": DeriveTxHash(txType + ":" + r.FormValue("tx_info") + ":" + string(rune('0'+n))),
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200})
		}
	}))
	defer srv.Close()

	cfg := Config{
		DBPath:                filepath.Join(t.TempDir(), "web_live.db"),
		LighterAPIBase:        srv.URL,
		LighterChainID:        304,
		LighterExplorerBase:   "https://app.lighter.xyz/explorer",
		EvmChainID:            19529,
		WalletEncKey:          "0123456789abcdef0123456789abcdef0123456789abcdef",
		AllowPaperTrading:     false,
		SeedDemoLaunches:      false,
		SettlementMode:        "CORE_DIRECT",
		LaunchCreationFeeUSDC: 6.0,
		VaultPoolTarget:       5,
		SystemWallet:          vaultAddr,
	}

	db, err := OpenDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	lighter := NewLighterClient(cfg)
	lighter.mu.Lock()
	lighter.perps = []LighterPerpMarket{
		{
			MarketID: 1, Symbol: "BTC", Category: "CRYPTO", Status: "active",
			MarkPrice: 90000, IndexPrice: 90000, LastTradePrice: 90000, BestAskPrice: 90010, BestBidPrice: 89990,
			MaxLeverage: 50, SizeDecimals: 5, PriceDecimals: 1,
		},
	}
	lighter.mu.Unlock()

	hub := NewEventHub()
	eng := NewEngine(cfg, db, lighter, hub)
	ctx := context.Background()

	// Seed 1 pre-warmed READY Master+Subaccount vault in token_vault_pool
	vaultID := "vlt_test_ready_1"
	encMaster, err := encryptScopedSecret(vaultPrivHex, cfg.WalletEncKey, nil, tokenVaultScope(vaultID, "master"))
	if err != nil {
		t.Fatalf("encrypt master: %v", err)
	}
	encAPI, err := encryptScopedSecret(vaultAPIPriv, cfg.WalletEncKey, nil, tokenVaultScope(vaultID, "master_api"))
	if err != nil {
		t.Fatalf("encrypt api: %v", err)
	}
	now := time.Now().UnixMilli()
	_, err = db.Exec(`
		INSERT INTO token_vault_pool (
			id, master_address, enc_master_privkey, master_account_index, subaccount_index,
			master_api_key_index, enc_master_api_privkey, master_api_pubkey,
			sub_api_key_index, enc_sub_api_privkey, sub_api_pubkey,
			activation_chain_id, status, assigned_launch_id, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, 3, ?, ?, 3, ?, ?, 'manual', 'READY', '', ?, ?)
	`, vaultID, vaultAddr, encMaster, vaultMasterIdx, vaultSubIdx, encAPI, vaultAPIPub, encAPI, vaultAPIPub, now, now)
	if err != nil {
		t.Fatalf("insert test vault: %v", err)
	}

	// 1. First-time Web Session Enable Trading -> CHANGE_PUB_KEY
	prepAuth, err := eng.PrepareWebSessionAuth(ctx, userAddr)
	if err != nil {
		t.Fatalf("PrepareWebSessionAuth: %v", err)
	}
	if prepAuth.Mode != "CHANGE_PUB_KEY" || prepAuth.APIKeyIndex != webLighterAPIKeyIndex {
		t.Fatalf("expected CHANGE_PUB_KEY on key #%d, got %+v", webLighterAPIKeyIndex, prepAuth)
	}
	authSig, err := SignL1PersonalMessage(l1PrivHex, prepAuth.L1SignatureBody)
	if err != nil {
		t.Fatalf("sign auth: %v", err)
	}
	sess, err := eng.VerifyWebSessionAuth(ctx, prepAuth.IntentID, userAddr, authSig)
	if err != nil {
		t.Fatalf("VerifyWebSessionAuth: %v", err)
	}
	if !sess.Registered || sess.SessionToken == "" || !sawChangePubKey.Load() {
		t.Fatalf("expected registered session + ChangePubKey submission, got %+v", sess)
	}
	verifiedAddr, ok := VerifyWebSessionToken(cfg.WalletEncKey, sess.SessionToken)
	if !ok || !strings.EqualFold(verifiedAddr, userAddr) {
		t.Fatalf("issued web session token failed verify: ok=%v addr=%s", ok, verifiedAddr)
	}

	// 2. Returning user auth -> LOGIN_CHALLENGE (no redundant ChangePubKey)
	prepLogin, err := eng.PrepareWebSessionAuth(ctx, userAddr)
	if err != nil || prepLogin.Mode != "LOGIN_CHALLENGE" {
		t.Fatalf("expected LOGIN_CHALLENGE on second auth, got %+v err=%v", prepLogin, err)
	}
	loginSig, _ := SignL1PersonalMessage(l1PrivHex, prepLogin.L1SignatureBody)
	if _, err := eng.VerifyWebSessionAuth(ctx, prepLogin.IntentID, userAddr, loginSig); err != nil {
		t.Fatalf("VerifyWebSessionAuth login challenge: %v", err)
	}

	// 3. Live Web Perp Order (zero MetaMask popups, using ONLY VerifiedWebAddress + key #5)
	ord, err := eng.PlaceCoreOrder(ctx, CoreOrderInput{
		Address:            userAddr,
		MarketID:           1,
		MarketKind:         "PERP",
		Side:               "LONG",
		OrderType:          "MARKET",
		AmountUsd:          50,
		Leverage:           5,
		VerifiedWebAddress: verifiedAddr,
	})
	if err != nil {
		t.Fatalf("PlaceCoreOrder via web session: %v", err)
	}
	if ord.ExecutionMode != "LIVE_LIGHTER_CORE" || !sawCreateOrder.Load() {
		t.Fatalf("expected LIVE_LIGHTER_CORE order submission, got %+v", ord)
	}

	// 4. Live Web L1 Withdraw via verified web session (zero MetaMask popups)
	wHash, wMode, err := eng.WithdrawCoreToL1ForCaller(ctx, 0, verifiedAddr, userAddr, "PERPS", 25)
	if err != nil || wHash == "" || wMode != "LIVE_LIGHTER_CORE" || !sawWithdraw.Load() {
		t.Fatalf("WithdrawCoreToL1ForCaller via web session failed: hash=%q mode=%q err=%v", wHash, wMode, err)
	}

	// 5. Live Web Perps -> Spot route transfer (Prepare -> personal_sign -> Submit)
	prepRoute, err := eng.PrepareWebCoreRoute(ctx, verifiedAddr, userAddr, "PERPS", "SPOT", 20)
	if err != nil {
		t.Fatalf("PrepareWebCoreRoute: %v", err)
	}
	routeSig, _ := SignL1PersonalMessage(l1PrivHex, prepRoute.L1SignatureBody)
	routeRes, err := eng.SubmitSignedWebCoreRoute(ctx, verifiedAddr, prepRoute.IntentID, routeSig)
	if err != nil || routeRes.ExecutionMode != "LIVE_LIGHTER_CORE" || !sawTransfer.Load() {
		t.Fatalf("SubmitSignedWebCoreRoute failed: res=%+v err=%v", routeRes, err)
	}

	// 6. CORE_TICKER_LAUNCH must be rejected in live CORE_DIRECT mode
	if _, err := eng.CreateLaunch(CreateLaunchInput{
		Mode: "CORE_TICKER_LAUNCH", Name: "Fake Ticker", Symbol: "FAKE", CreatorAddress: userAddr,
	}); err == nil {
		t.Fatal("expected CORE_TICKER_LAUNCH to be rejected in live mode")
	}

	// 7. Live Web Token Launch (Prepare -> personal_sign -> Submit)
	perpID := 1
	prepLaunch, err := eng.PrepareWebLaunch(ctx, CreateLaunchInput{
		Mode:               "EVM_PERP_BACKED",
		Name:               "Real BTC Turbo",
		Symbol:             "RBTC",
		CreatorAddress:     userAddr,
		InitialBuyUsdc:     25,
		PerpMarketID:       &perpID,
		PerpDirection:      "LONG",
		PerpLeverage:       5,
		VerifiedWebAddress: verifiedAddr,
	})
	if err != nil {
		t.Fatalf("PrepareWebLaunch: %v", err)
	}
	if prepLaunch.VaultMasterIndex != vaultMasterIdx || prepLaunch.TotalUsdc != 31 {
		t.Fatalf("unexpected PreparedWebLaunch: %+v", prepLaunch)
	}
	launchSig, _ := SignL1PersonalMessage(l1PrivHex, prepLaunch.L1SignatureBody)
	created, err := eng.SubmitSignedWebLaunch(ctx, verifiedAddr, prepLaunch.IntentID, launchSig)
	if err != nil {
		t.Fatalf("SubmitSignedWebLaunch: %v", err)
	}
	if created.SettlementMode != "CORE_DIRECT" || created.MasterAccountIndex != vaultMasterIdx || created.SubaccountIndex != vaultSubIdx {
		t.Fatalf("unexpected created live launch: %+v", created)
	}

	// 8. Live Web Bonding-Curve BUY (Prepare -> personal_sign -> Submit)
	prepBuy, err := eng.PrepareWebBuy(ctx, verifiedAddr, created.ID, userAddr, 15)
	if err != nil {
		t.Fatalf("PrepareWebBuy: %v", err)
	}
	buySig, _ := SignL1PersonalMessage(l1PrivHex, prepBuy.L1SignatureBody)
	buyTrade, afterBuy, err := eng.SubmitSignedWebBuy(ctx, verifiedAddr, created.ID, prepBuy.IntentID, buySig, "")
	if err != nil {
		t.Fatalf("SubmitSignedWebBuy: %v", err)
	}
	if buyTrade.InteropStatus != "SETTLED_CORE" || afterBuy.TradesCount < 2 {
		t.Fatalf("unexpected live web buy result: trade=%+v tradesCount=%d", buyTrade, afterBuy.TradesCount)
	}

	// 9. Live Web SELL must reject unauthorized callers and succeed with VerifiedWebAddress
	if _, _, err := eng.ExecuteTrade(created.ID, TradeRequestInput{
		TraderAddress: userAddr,
		Side:          "SELL",
		Amount:        buyTrade.TokenAmount * 0.5,
	}); err == nil {
		t.Fatal("expected unauthorized live SELL to be rejected")
	}
	sellTrade, _, err := eng.ExecuteTrade(created.ID, TradeRequestInput{
		TraderAddress:      userAddr,
		Side:               "SELL",
		Amount:             buyTrade.TokenAmount * 0.5,
		VerifiedWebAddress: verifiedAddr,
	})
	if err != nil || sellTrade.InteropStatus != "SETTLED_CORE" {
		t.Fatalf("verified web SELL failed: trade=%+v err=%v", sellTrade, err)
	}
}

func TestQueryTransferFeeUsdcFieldAndSuggestedFeeRetry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("to_account_index") == "281474976388574" {
			_, _ = w.Write([]byte(`{"code":200,"transfer_fee_usdc":0}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":200,"transfer_fee_usdc":1000000}`))
	}))
	defer srv.Close()

	c := NewLighterClient(Config{LighterAPIBase: srv.URL})
	crossFee := c.QueryTransferFee(context.Background(), 774409, 774404, "")
	if crossFee.RawFee != 1000000 || crossFee.TransferFeeUSDC != 1.0 {
		t.Fatalf("expected cross-account fee 1000000 ($1.00), got %+v", crossFee)
	}
	subFee := c.QueryTransferFee(context.Background(), 774409, 281474976388574, "")
	if subFee.RawFee != 0 || subFee.TransferFeeUSDC != 0 {
		t.Fatalf("expected free master->subaccount fee 0, got %+v", subFee)
	}

	// Verify suggested-fee retry parser handles Lighter's live rejection message
	var seenFees []int64
	err := c.ExecuteCoreTransferWithRetry(context.Background(), 774409, 281474976388574, "", func(fee TransferFeeInfo) error {
		seenFees = append(seenFees, fee.RawFee)
		if fee.RawFee < 1000000 {
			return errors.New("invalid transfer fee: use the fee from the transfer fee endpoint: Suggested fee: 1000000, given fee: 0")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ExecuteCoreTransferWithRetry suggested fee failed: %v", err)
	}
	if len(seenFees) != 2 || seenFees[0] != 0 || seenFees[1] != 1000000 {
		t.Fatalf("unexpected retry fee sequence: %v", seenFees)
	}
}
