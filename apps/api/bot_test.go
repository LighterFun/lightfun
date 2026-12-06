package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
		MaxSlippageBps: 5000,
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

	setActiveUSDCEmojiID("999888777666555444")
	setActiveLightFunEmojiID("111222333444555666")
	setActiveLighterEmojiID("777666555444333222")
	setActivePrevEmojiID("444555666777888111")
	setActiveNextEmojiID("444555666777888222")
	defer func() {
		setActiveUSDCEmojiID("")
		setActiveLightFunEmojiID("")
		setActiveLighterEmojiID("")
		setActivePrevEmojiID("")
		setActiveNextEmojiID("")
	}()

	homeTxt, homeKb := bot.renderHome(ctx, u, w, "")
	wantCopy := `<tg-button type="copy_text" text="` + w.Address + `">` + shortAddress(w.Address) + `</tg-button>`
	if !strings.Contains(homeTxt, wantCopy) {
		t.Fatalf("home view missing inline copy_text address button:\n%s", homeTxt)
	}
	for _, wantHome := range []string{
		"<b>LightFun - the fastest Trading Bot for Lighter</b>",
		"\n\nTotal Value: $",
		"\n--------------\n",
	} {
		if !strings.Contains(homeTxt, wantHome) {
			t.Fatalf("home view missing %q:\n%s", wantHome, homeTxt)
		}
	}
	if !strings.Contains(homeTxt, `data="lcp:0">Perps</tg-button>`) ||
		!strings.Contains(homeTxt, `data="lcs:0">Spot</tg-button>`) ||
		!strings.Contains(homeTxt, `data="le:0">LighterEVM</tg-button>`) ||
		!strings.Contains(homeTxt, `data="lf:0">LightFun</tg-button>`) {
		t.Fatalf("home view missing clickable Perps / Spot / LighterEVM / LightFun position links:\n%s", homeTxt)
	}
	for _, row := range homeKb {
		for _, btn := range row {
			for _, forbidden := range []string{"Perps", "Spot", "LighterEVM", "Lighter EVM", "LightFun", "Orders", "Alerts", "Alert"} {
				if strings.EqualFold(btn.Text, forbidden) {
					t.Fatalf("home keyboard must not contain button %q: %+v", forbidden, homeKb)
				}
			}
		}
	}
	if strings.Contains(homeTxt, ">Positions<") || strings.Contains(homeTxt, ">Rewards<") || strings.Contains(homeTxt, ">Orders<") || strings.Contains(homeTxt, "alerts") {
		t.Fatalf("home view must not include Positions, Rewards, Orders or alerts lines:\n%s", homeTxt)
	}
	// Verify /start keyboard layout: Row 1 = Wallets | Positions (custom emoji 5258260149037965799), Row 2 = Bridge | Launch
	if len(homeKb) < 4 ||
		len(homeKb[0]) != 2 || homeKb[0][0].Text != "Wallets" || homeKb[0][1].Text != "Positions" || homeKb[0][1].CallbackData != "pf" || homeKb[0][1].IconID != emojiPositions ||
		len(homeKb[1]) != 2 || homeKb[1][0].Text != "Bridge" || homeKb[1][1].Text != "Launch" {
		t.Fatalf("home keyboard layout mismatch: %+v", homeKb)
	}
	assertCallbacksWithinLimit(t, "home", homeKb)

	// Perps & Spot views: strictly positions-only across user wallets (NO market explorer!)
	perpsTxt, perpsKb := bot.renderLighterCorePerpsView(ctx, u, w, 0)
	if !strings.Contains(perpsTxt, "No open Perps positions yet") || strings.Contains(perpsTxt, "PNL:") || strings.Contains(perpsTxt, "24h Vol") {
		t.Fatalf("perps view malformed:\n%s", perpsTxt)
	}
	assertCallbacksWithinLimit(t, "perps_positions", perpsKb)

	spotTxt, spotKb := bot.renderLighterCoreSpotView(ctx, u, w, 0)
	if !strings.Contains(spotTxt, "No open Spot positions yet") || !strings.Contains(spotTxt, `emoji-id="777666555444333222"`) || strings.Contains(spotTxt, "PNL:") || strings.Contains(spotTxt, "24h Vol") {
		t.Fatalf("spot view malformed:\n%s", spotTxt)
	}
	assertCallbacksWithinLimit(t, "spot_positions", spotKb)

	// Lighter Core view: strictly positions-only across user wallets (NO market explorer / unheld spot list!)
	lcTxt, lcKb := bot.renderLighterCoreView(ctx, u, w, 0)
	if !strings.Contains(lcTxt, "No open Lighter Core positions yet") {
		t.Fatalf("empty lighter core view should report no open positions:\n%s", lcTxt)
	}
	if strings.Contains(lcTxt, "LIT/USDC") || strings.Contains(lcTxt, "24h Vol") {
		t.Fatalf("lighter core view must NOT display unheld spot market explorer:\n%s", lcTxt)
	}
	for _, row := range lcKb {
		for _, btn := range row {
			if strings.EqualFold(btn.Text, "Perps") || strings.EqualFold(btn.Text, "Spot") {
				t.Fatalf("lighter core keyboard must not include Perps/Spot explorer buttons: %+v", lcKb)
			}
		}
	}
	assertCallbacksWithinLimit(t, "lighter_core", lcKb)

	// LighterEVM & LightFun views: strictly positions-only with brand emojis (NO explorer, NO plane on EVM, NO plus on LightFun!)
	leTxt, leKb := bot.renderLighterEvmView(ctx, u, w, 0)
	if !strings.Contains(leTxt, "No open LighterEVM positions yet") || !strings.Contains(leTxt, `emoji-id="777666555444333222"`) || strings.Contains(leTxt, emojiBridge) || strings.Contains(leTxt, "PNL:") || strings.Contains(leTxt, "BTC5X") {
		t.Fatalf("lighter evm view malformed:\n%s", leTxt)
	}
	assertCallbacksWithinLimit(t, "lighter_evm_positions", leKb)

	lfTxt, lfKb := bot.renderLightFunView(ctx, u, w, 0)
	if !strings.Contains(lfTxt, "No open LightFun positions yet") || !strings.Contains(lfTxt, `emoji-id="111222333444555666"`) || strings.Contains(lfTxt, emojiAction) || strings.Contains(lfTxt, "PNL:") || strings.Contains(lfTxt, "BTC5X") {
		t.Fatalf("lightfun view malformed:\n%s", lfTxt)
	}
	assertCallbacksWithinLimit(t, "lightfun_positions", lfKb)

	// /positions view: "Your total holdings <b>$0</b>", no Spot/USDC lines, active wallet toggle button at bottom
	pfTxt, pfKb := bot.renderPortfolio(ctx, u, w, 0)
	if !strings.Contains(pfTxt, "Your total holdings <b>$0</b>") || !strings.Contains(pfTxt, "No open positions yet") {
		t.Fatalf("empty positions view malformed:\n%s", pfTxt)
	}
	if strings.Contains(pfTxt, "Lighter Core:") || strings.Contains(pfTxt, "LighterEVM:") {
		t.Fatalf("positions view must not display cash balance headers:\n%s", pfTxt)
	}
	if len(pfKb) < 2 || len(pfKb[0]) != 1 || pfKb[0][0].Text != w.Label || pfKb[0][0].Style != "success" || pfKb[0][0].CallbackData != "pfw:"+w.ID+":0" {
		t.Fatalf("positions view should show active green wallet toggle button: %+v", pfKb)
	}
	assertCallbacksWithinLimit(t, "positions", pfKb)

	rm := buildRichMessage(homeTxt, nil, homeKb, "")
	htmlStr, _ := rm["html"].(string)
	if !strings.Contains(htmlStr, "<p>") || !strings.Contains(htmlStr, "<tg-button-row>") {
		t.Fatalf("rich message html malformed: %s", htmlStr)
	}
	if strings.Contains(htmlStr, "Open LightFun") {
		t.Fatalf("home view must not include Open LightFun button while IP-only: %s", htmlStr)
	}
	for _, wantID := range []string{emojiWallet, emojiPositions, emojiBridge, emojiRefresh, emojiClose, "111222333444555666"} {
		if !strings.Contains(htmlStr, `emoji-id="`+wantID+`"`) {
			t.Fatalf("home rich html missing custom emoji id %s:\n%s", wantID, htmlStr)
		}
	}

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
	for _, wantID := range []string{"999888777666555444", emojiBack, emojiRefresh, emojiClose} {
		if !strings.Contains(cardHTML, `emoji-id="`+wantID+`"`) {
			t.Fatalf("token card rich html missing custom emoji id %s", wantID)
		}
	}
	for _, row := range card.Rows {
		for _, btn := range row {
			if strings.Contains(btn.Text, "Limit") || strings.Contains(btn.Text, "Alert") || strings.EqualFold(btn.Text, "Orders") {
				t.Fatalf("token card must not include Limit/Alert/Orders buttons: %+v", btn)
			}
		}
	}
	assertCallbacksWithinLimit(t, "token_top", card.TopRows)
	assertCallbacksWithinLimit(t, "token", card.Rows)

	brTxt, brKb := bot.renderBridge(ctx, w, "")
	if strings.Contains(brTxt, "+$7.5K") {
		t.Fatalf("bridge view must not contain fake faucet text: %s", brTxt)
	}
	var hasBridgeIn, hasBridgeOut bool
	for _, row := range brKb {
		for _, btn := range row {
			if btn.CallbackData == "fc" || strings.Contains(btn.Text, "+$7.5K") {
				t.Fatalf("bridge view must not include fake faucet button: %+v", btn)
			}
			if btn.Text == "Bridge In" && btn.CallbackData == "bri:"+w.ID {
				hasBridgeIn = true
			}
			if btn.Text == "Bridge Out" && btn.CallbackData == "bro:"+w.ID {
				hasBridgeOut = true
			}
		}
	}
	if !hasBridgeIn || !hasBridgeOut {
		t.Fatalf("bridge menu must present Bridge In and Bridge Out buttons: %+v", brKb)
	}
	assertCallbacksWithinLimit(t, "bridge", brKb)

	// Bridge In & Bridge Out: Perps / Spot / EVM selector, clean chain names, no Devnet button
	if normalizeDepositNetworkName("42161", "Arbitrum One") != "Arbitrum" ||
		normalizeDepositNetworkName("43114", "Avalanche C-Chain") != "Avalanche" ||
		normalizeDepositNetworkName("1", "Ethereum L1 (Direct)") != "Ethereum" {
		t.Fatalf("deposit network name normalization mismatch")
	}
	briPerpsTxt, briPerpsKb := bot.renderBridgeIn(ctx, u, w, "P", "")
	if !strings.Contains(briPerpsTxt, "You are bridging in to <b>Lighter Perps</b>.") ||
		!strings.Contains(briPerpsTxt, "Select source chain") ||
		len(briPerpsKb) < 3 || len(briPerpsKb[0]) != 3 ||
		briPerpsKb[0][0].Text != "Perps" || briPerpsKb[0][0].Style != "success" ||
		briPerpsKb[0][1].Text != "Spot" || briPerpsKb[0][2].Text != "EVM" {
		t.Fatalf("bridge in Perps malformed: txt=%s kb=%+v", briPerpsTxt, briPerpsKb)
	}
	assertCallbacksWithinLimit(t, "bridge_in_perps", briPerpsKb)

	briSpotTxt, briSpotKb := bot.renderBridgeIn(ctx, u, w, "S", "")
	if !strings.Contains(briSpotTxt, "You are bridging in to <b>Lighter Spot</b>.") || briSpotKb[0][1].Style != "success" {
		t.Fatalf("bridge in Spot malformed: txt=%s kb=%+v", briSpotTxt, briSpotKb)
	}
	assertCallbacksWithinLimit(t, "bridge_in_spot", briSpotKb)

	briEvmTxt, briEvmKb := bot.renderBridgeIn(ctx, u, w, "E", "")
	if !strings.Contains(briEvmTxt, "You are bridging in to <b>LighterEVM</b>.") || briEvmKb[0][2].Style != "success" ||
		len(briEvmKb) < 3 || len(briEvmKb[1]) != 1 || briEvmKb[1][0].Text != "Core → EVM" {
		t.Fatalf("bridge in EVM malformed (must not contain Devnet Faucet button): txt=%s kb=%+v", briEvmTxt, briEvmKb)
	}
	assertCallbacksWithinLimit(t, "bridge_in_evm", briEvmKb)

	broPerpsTxt, broPerpsKb := bot.renderBridgeOut(ctx, u, w, "P", "")
	if !strings.Contains(broPerpsTxt, "You are bridging out from <b>Lighter Perps</b> to Ethereum") ||
		strings.Contains(broPerpsTxt, "Ethereum L1") ||
		broPerpsKb[0][0].Style != "success" || broPerpsKb[1][0].CallbackData != "wwo:P:"+w.ID {
		t.Fatalf("bridge out Perps malformed: txt=%s kb=%+v", broPerpsTxt, broPerpsKb)
	}
	assertCallbacksWithinLimit(t, "bridge_out_perps", broPerpsKb)

	broSpotTxt, broSpotKb := bot.renderBridgeOut(ctx, u, w, "S", "")
	if !strings.Contains(broSpotTxt, "You are bridging out from <b>Lighter Spot</b> to Ethereum") ||
		broSpotKb[0][1].Style != "success" || broSpotKb[1][0].CallbackData != "wwo:S:"+w.ID {
		t.Fatalf("bridge out Spot malformed: txt=%s kb=%+v", broSpotTxt, broSpotKb)
	}
	assertCallbacksWithinLimit(t, "bridge_out_spot", broSpotKb)

	broEvmTxt, broEvmKb := bot.renderBridgeOut(ctx, u, w, "E", "")
	if !strings.Contains(broEvmTxt, "You are bridging out from <b>LighterEVM</b> to Lighter Core") ||
		broEvmKb[0][2].Style != "success" || broEvmKb[1][0].CallbackData != "bg:EC:X:"+w.ID {
		t.Fatalf("bridge out EVM malformed: txt=%s kb=%+v", broEvmTxt, broEvmKb)
	}
	assertCallbacksWithinLimit(t, "bridge_out_evm", broEvmKb)

	if code, _ := resolveBridgeOutSource("auto", 0, 50, 0); code != "S" {
		t.Fatalf("expected auto Bridge Out to pick Spot when only Spot has funds, got %s", code)
	}
	if code, _ := resolveBridgeOutSource("auto", 0, 0, 25); code != "E" {
		t.Fatalf("expected auto Bridge Out to pick EVM when only EVM has funds, got %s", code)
	}

	_, sndKb := bot.renderWalletSend(ctx, u, w, "")
	assertCallbacksWithinLimit(t, "wallet_send", sndKb)

	// /wallet single-wallet management view
	wmTxt, wmKb := bot.renderWalletManage(ctx, u, w, "")
	for _, want := range []string{
		`<b>"` + w.Label + `" wallet</b> · `,
		"Total holdings $",
		"-------------",
		linkBtnHTML("Spot", "wb:S:"+w.ID+":0") + ": $",
		linkBtnHTML("Perps", "wb:P:"+w.ID+":0") + ": $",
		linkBtnHTML("EVM", "wb:E:"+w.ID+":0") + ": $",
		linkBtnHTML("LightFun", "wb:L:"+w.ID+":0") + ": $",
	} {
		if !strings.Contains(wmTxt, want) {
			t.Fatalf("/wallet view missing %q:\n%s", want, wmTxt)
		}
	}
	if len(wmKb) != 3 ||
		len(wmKb[0]) != 2 || wmKb[0][0].Text != "Bridge" || wmKb[0][1].Text != "Send" ||
		len(wmKb[1]) != 1 || wmKb[1][0].Text != "Export private key" ||
		len(wmKb[2]) != 3 || wmKb[2][0].Text != "Back" || wmKb[2][1].Text != "Refresh" || wmKb[2][2].Text != "Close" {
		t.Fatalf("/wallet keyboard layout mismatch: %+v", wmKb)
	}
	wmRM := buildRichMessage(wmTxt, nil, wmKb, "")
	if wmHTML, _ := wmRM["html"].(string); !strings.Contains(wmHTML, `emoji-id="5258073068852485953"`) {
		t.Fatalf("/wallet Send button missing custom emoji 5258073068852485953:\n%s", wmHTML)
	}
	assertCallbacksWithinLimit(t, "wallet_manage", wmKb)

	// /wallets list view with 2 wallets: creating W2 with empty label must auto-name "W2" and NOT switch active wallet away from Main!
	w2, err := eng.CreateTgWallet(u.TelegramID, "")
	if err != nil {
		t.Fatalf("create second wallet: %v", err)
	}
	if w2.Label != "W2" {
		t.Fatalf("expected auto-generated second wallet label W2, got %q", w2.Label)
	}
	uAfterCreate, err := eng.GetTgUser(u.TelegramID)
	if err != nil || uAfterCreate == nil || uAfterCreate.ActiveWalletID != w.ID {
		t.Fatalf("CreateTgWallet must NOT overwrite active wallet: want %s, got %+v", w.ID, uAfterCreate)
	}
	wlTxt, wlKb := bot.renderWallets(ctx, uAfterCreate, "")
	if !strings.Contains(wlTxt, "Manage your wallets") ||
		!strings.Contains(wlTxt, `data="wm:`+w.ID+`">&#34;W1&#34;</tg-button>`) ||
		!strings.Contains(wlTxt, `data="wm:`+w2.ID+`">&#34;W2&#34;</tg-button>`) ||
		!strings.Contains(wlTxt, `data="ws:`+w2.ID+`">Set active</tg-button>`) ||
		strings.Contains(wlTxt, "HKDF") {
		t.Fatalf("/wallets view malformed:\n%s", wlTxt)
	}
	if len(wlKb) != 2 ||
		len(wlKb[0]) != 2 || wlKb[0][0].Text != "Add wallet" || wlKb[0][1].Text != "Delete wallet" ||
		len(wlKb[1]) != 2 || wlKb[1][0].Text != "Refresh" || wlKb[1][1].Text != "Close" {
		t.Fatalf("/wallets keyboard layout mismatch: %+v", wlKb)
	}
	assertCallbacksWithinLimit(t, "wallets", wlKb)

	// Add wallet submenu: strictly Create wallet & Import key (NO Link web wallet!)
	_, waKb := bot.renderAddWalletMenu(u)
	var hasCreate, hasImport bool
	for _, row := range waKb {
		for _, btn := range row {
			if strings.Contains(strings.ToLower(btn.Text), "link") || btn.CallbackData == "wk" {
				t.Fatalf("add wallet menu must NOT include Link web wallet: %+v", waKb)
			}
			switch btn.Text {
			case "Create wallet":
				hasCreate = btn.CallbackData == "wn"
			case "Import key":
				hasImport = btn.CallbackData == "wi"
			}
		}
	}
	if !hasCreate || !hasImport {
		t.Fatalf("add wallet menu missing Create/Import options: %+v", waKb)
	}
	assertCallbacksWithinLimit(t, "add_wallet", waKb)

	_, delKb := bot.renderDeleteWalletMenu(u)
	assertCallbacksWithinLimit(t, "delete_wallet", delKb)

	// Chainzy-style Settings: Main (Trade Settings + General Settings) -> 3 separate Trade scopes (Lighter Core, LighterEVM, LightFun), NO Turbo Mode, default 10% slippage, 5/10/20/50% buttons, USDC emoji on buy buttons
	stMainTxt, stMainKb := bot.renderSettings(u, "")
	if !strings.Contains(stMainTxt, "<b>Settings</b>") || len(stMainKb) < 3 ||
		stMainKb[0][0].Text != "Trade Settings" || stMainKb[1][0].Text != "General Settings" {
		t.Fatalf("settings main view malformed: txt=%s kb=%+v", stMainTxt, stMainKb)
	}
	assertCallbacksWithinLimit(t, "settings_main", stMainKb)

	stGenTxt, stGenKb := bot.renderSettingsGeneral(u, "")
	if !strings.Contains(stGenTxt, "<b>General Settings</b>") {
		t.Fatalf("general settings view malformed:\n%s", stGenTxt)
	}
	assertCallbacksWithinLimit(t, "settings_general", stGenKb)

	// Verify 3 independent trade scopes persist separately
	u.ScopeSettings("core").BuyLeft = 100
	u.ScopeSettings("evm").SlippageBps = 2000
	u.ScopeSettings("lightfun").SellLeft = 25
	if err := eng.UpdateTgUserSettings(u); err != nil {
		t.Fatalf("UpdateTgUserSettings: %v", err)
	}
	reloaded, err := eng.GetTgUser(u.TelegramID)
	if err != nil || reloaded == nil {
		t.Fatalf("GetTgUser reload: %v", err)
	}
	if reloaded.ScopeSettings("core").BuyLeft != 100 || reloaded.ScopeSettings("core").SlippageBps != 1000 ||
		reloaded.ScopeSettings("evm").SlippageBps != 2000 || reloaded.ScopeSettings("evm").BuyLeft != 50 ||
		reloaded.ScopeSettings("lightfun").SellLeft != 25 || reloaded.ScopeSettings("lightfun").SlippageBps != 1000 ||
		!reloaded.TurboMode {
		t.Fatalf("independent per-scope trade settings mismatch: %+v", reloaded.TradeSettings)
	}

	stTradeTxt, stTradeKb := bot.renderSettingsTrade(ctx, reloaded, w, "lightfun", "")
	for _, want := range []string{"<b>Trade Settings</b>", "LightFun", "MAX SLIPPAGE: <b>10%</b>", `emoji-id="999888777666555444"`} {
		if !strings.Contains(stTradeTxt, want) {
			t.Fatalf("trade settings view missing %q:\n%s", want, stTradeTxt)
		}
	}
	for _, forbidden := range []string{"Turbo Mode", "Launch Alerts", "Reward Alerts", "3.0%", "UNIFIED LIGHTER BALANCE"} {
		if strings.Contains(stTradeTxt, forbidden) {
			t.Fatalf("trade settings view must not contain %q:\n%s", forbidden, stTradeTxt)
		}
	}

	// Core Trade Settings must show short scope tabs (Core | EVM | LightFun) + native Unified Lighter Balance toggle & clear activation hint
	coreTradeTxt, coreTradeKb := bot.renderSettingsTrade(ctx, reloaded, w, "core", "")
	if len(coreTradeKb) == 0 || len(coreTradeKb[0]) != 3 ||
		coreTradeKb[0][0].Text != "Core" || coreTradeKb[0][1].Text != "EVM" || coreTradeKb[0][2].Text != "LightFun" {
		t.Fatalf("trade settings scope tabs must be Core | EVM | LightFun, got: %+v", coreTradeKb[0])
	}
	if !strings.Contains(coreTradeTxt, "<b>UNIFIED LIGHTER BALANCE</b>") || !strings.Contains(coreTradeTxt, "Requires first USDC deposit") {
		t.Fatalf("core trade settings missing Unified Lighter Balance section or activation hint:\n%s", coreTradeTxt)
	}
	if _, _, uErr := eng.SetCoreUnifiedBalanceForUser(ctx, reloaded.TelegramID, w.Address, true); uErr == nil || !strings.Contains(uErr.Error(), "not activated until your first USDC deposit") {
		t.Fatalf("expected clear activation error when toggling UTA on unfunded wallet, got: %v", uErr)
	}
	hasUTABtn := false
	for _, row := range coreTradeKb {
		for _, btn := range row {
			if btn.CallbackData == "sg:core:uta" && strings.HasPrefix(btn.Text, "Unified Lighter Balance:") {
				hasUTABtn = true
			}
		}
	}
	if !hasUTABtn {
		t.Fatalf("core trade settings missing Unified Lighter Balance toggle button: %+v", coreTradeKb)
	}
	assertCallbacksWithinLimit(t, "settings_trade_core", coreTradeKb)
	stTradeRM := buildRichMessage(stTradeTxt, nil, stTradeKb, "")
	stTradeHTML, _ := stTradeRM["html"].(string)
	if !strings.Contains(stTradeHTML, `LEFT: 50 <tg-emoji emoji-id="999888777666555444">`) ||
		!strings.Contains(stTradeHTML, `emoji-id="777666555444333222"`) ||
		!strings.Contains(stTradeHTML, `emoji-id="111222333444555666"`) {
		t.Fatalf("trade settings buttons missing USDC/Lighter/LightFun custom emojis:\n%s", stTradeHTML)
	}
	var slipBtns []string
	for _, row := range stTradeKb {
		for _, btn := range row {
			if strings.Contains(btn.Text, "Turbo") || strings.Contains(btn.Text, "Alert") {
				t.Fatalf("trade settings must not include Turbo or Alert button: %+v", btn)
			}
			if strings.HasPrefix(btn.CallbackData, "sg:lightfun:sl:") {
				slipBtns = append(slipBtns, btn.Text)
			}
		}
	}
	if strings.Join(slipBtns, ",") != "5%,10%,20%,50%" {
		t.Fatalf("expected slippage buttons 5%%,10%%,20%%,50%%, got %v", slipBtns)
	}
	assertCallbacksWithinLimit(t, "settings_trade", stTradeKb)

	evmMktTxt, evmMktKb := bot.renderMarkets("E", "A", "m", 0)
	if !strings.Contains(evmMktTxt, `emoji-id="777666555444333222"`) || !strings.Contains(evmMktTxt, "<b>LighterEVM</b>") || !strings.Contains(evmMktTxt, "<code>Sorted by Market Cap</code>") || strings.Contains(evmMktTxt, emojiBridge) || strings.Contains(evmMktTxt, emojiLong) || strings.Contains(evmMktTxt, emojiAction) {
		t.Fatalf("evm markets view malformed:\n%s", evmMktTxt)
	}
	assertCallbacksWithinLimit(t, "evm_markets", evmMktKb)

	lfMktTxt, lfMktKb := bot.renderMarkets("L", "A", "v", 0)
	if !strings.Contains(lfMktTxt, `emoji-id="111222333444555666"`) || !strings.Contains(lfMktTxt, "<code>Sorted by 24h Volume</code>") || strings.Contains(lfMktTxt, "%") || strings.Contains(lfMktTxt, "Graduation") || strings.Contains(lfMktTxt, emojiLong) || strings.Contains(lfMktTxt, emojiAction) || strings.Contains(lfMktTxt, emojiBridge) {
		t.Fatalf("lightfun markets view malformed:\n%s", lfMktTxt)
	}
	// First row must be 3-button sort row (MCap / Vol / New — NO Grad!) with active sort highlighted green
	if len(lfMktKb) < 3 || len(lfMktKb[0]) != 3 || lfMktKb[0][0].Text != "MCap" || lfMktKb[0][1].Text != "Vol" || lfMktKb[0][2].Text != "New" || lfMktKb[0][1].Style != "success" || lfMktKb[0][0].Style != "" {
		t.Fatalf("lightfun markets sort row malformed: %+v", lfMktKb)
	}
	// Odd <10 tokens (3 seed tokens) -> 1 button per row; even or 10 -> 2 buttons per row
	if rows := appendTokenButtonRows(nil, make([]tgButton, 3)); len(rows) != 3 || len(rows[0]) != 1 {
		t.Fatalf("expected 3 single-button rows for 3 tokens, got %d rows", len(rows))
	}
	if rows := appendTokenButtonRows(nil, make([]tgButton, 4)); len(rows) != 2 || len(rows[0]) != 2 {
		t.Fatalf("expected 2 two-button rows for 4 tokens, got %d rows", len(rows))
	}
	if rows := appendTokenButtonRows(nil, make([]tgButton, 10)); len(rows) != 5 || len(rows[0]) != 2 {
		t.Fatalf("expected 5 two-button rows for 10 tokens, got %d rows", len(rows))
	}
	assertCallbacksWithinLimit(t, "lightfun_markets", lfMktKb)

	perpsMktTxt, perpsMktKb := bot.renderPerpsBoard("ALL", 0)
	if !strings.Contains(perpsMktTxt, "<code>Sorted by 24h Volume</code>") || !strings.Contains(perpsMktTxt, `emoji-id="777666555444333222"`) || strings.Contains(perpsMktTxt, emojiPNL) {
		t.Fatalf("perps board must use Lighter brand emoji and styled Sorted by line:\n%s", perpsMktTxt)
	}
	// Verify Prev Page & Next Page custom arrow rendering
	if prevHTML := renderRichButtonLabel(tgButton{Text: "Prev Page"}); !strings.Contains(prevHTML, `emoji-id="444555666777888111"`) {
		t.Fatalf("Prev Page missing custom prev chevron emoji: %s", prevHTML)
	}
	if nextHTML := renderRichButtonLabel(tgButton{Text: "Next Page"}); !strings.Contains(nextHTML, `Next Page <tg-emoji emoji-id="444555666777888222"`) {
		t.Fatalf("Next Page missing trailing custom next chevron emoji: %s", nextHTML)
	}
	for _, row := range perpsMktKb {
		for _, btn := range row {
			for _, forbidden := range []string{"All", "Crypto", "Stocks", "Gold/Oil", "Pre-IPO", "Spot", "Auctions"} {
				if btn.Text == forbidden {
					t.Fatalf("perps board must not contain category button %q: %+v", forbidden, perpsMktKb)
				}
			}
		}
	}
	assertCallbacksWithinLimit(t, "perps_markets", perpsMktKb)

	spotMktTxt, spotMktKb := bot.renderPerpsBoard("SPOT", 0)
	if !strings.Contains(spotMktTxt, "<code>Sorted by 24h Volume</code>") {
		t.Fatalf("spot board missing styled Sorted by line:\n%s", spotMktTxt)
	}
	for _, row := range spotMktKb {
		for _, btn := range row {
			for _, forbidden := range []string{"All", "Crypto", "Stocks", "Gold/Oil", "Pre-IPO", "Spot"} {
				if btn.Text == forbidden {
					t.Fatalf("spot board must not contain category button %q: %+v", forbidden, spotMktKb)
				}
			}
		}
	}
	assertCallbacksWithinLimit(t, "spot_markets", spotMktKb)

	// Launch Studio steps: no prices in market buttons, 2-button leverage row (max | Set custom), Chainzy panel with required Picture & min $10 Initial USDC
	_, launchPerpKb := bot.renderLaunchPerpStep(0)
	for _, row := range launchPerpKb {
		for _, btn := range row {
			if strings.HasPrefix(btn.CallbackData, "lp:") && (strings.Contains(btn.Text, "$") || strings.Contains(btn.Text, "(")) {
				t.Fatalf("launch perp button must not contain price: %+v", btn)
			}
		}
	}
	assertCallbacksWithinLimit(t, "launch_perp_step", launchPerpKb)

	draft := &launchDraft{Mode: "EVM_PERP_BACKED", PerpSymbol: "BTC", PerpMaxLeverage: 50, Direction: "LONG", Leverage: 50, InitialBuy: MinLaunchInitialBuyUSDC}
	levTxt, levKb := bot.renderLaunchLeverageStep(draft)
	if !strings.Contains(levTxt, "Step 2/4 ·") || !strings.Contains(levTxt, "(max 50x)") || strings.Contains(levTxt, "Mark") {
		t.Fatalf("launch leverage step text malformed:\n%s", levTxt)
	}
	if len(levKb) != 3 || len(levKb[0]) != 2 || levKb[0][0].Text != "LONG 50x" || levKb[0][1].Text != "LONG Set custom" ||
		len(levKb[1]) != 2 || levKb[1][0].Text != "SHORT 50x" || levKb[1][1].Text != "SHORT Set custom" {
		t.Fatalf("launch leverage step must have strictly 2 buttons per side (max | Set custom): %+v", levKb)
	}
	assertCallbacksWithinLimit(t, "launch_leverage_step", levKb)

	// Chainzy launch panel & ticker parsing ($ optional)
	if sym, name := parseTickerAndName("$BTC5X / BTC Turbo"); sym != "BTC5X" || name != "BTC Turbo" {
		t.Fatalf("parseTickerAndName with $ failed: sym=%q name=%q", sym, name)
	}
	if sym, name := parseTickerAndName("BTC5X / BTC Turbo"); sym != "BTC5X" || name != "BTC Turbo" {
		t.Fatalf("parseTickerAndName without $ failed: sym=%q name=%q", sym, name)
	}
	panelTxt, panelKb := bot.renderLaunchPanel(draft, "")
	for _, want := range []string{"Create a token on LightFun", "Symbol: <b>required</b>", "Name: <b>required</b>", "Picture: <b>required</b>", "$10 (+ $6 fee)"} {
		if !strings.Contains(panelTxt, want) {
			t.Fatalf("launch panel missing %q:\n%s", want, panelTxt)
		}
	}
	if missing := launchDraftMissingFields(draft); len(missing) != 3 {
		t.Fatalf("expected 3 missing required fields (symbol, name, picture), got %v", missing)
	}
	draft.AwaitingField = "initial"
	if ok, _ := bot.applyLaunchFieldInput(ctx, draft, nil, "5"); ok {
		t.Fatalf("expected initial buy < $10 to be rejected")
	}
	if ok, _ := bot.applyLaunchFieldInput(ctx, draft, nil, "15"); !ok || draft.InitialBuy != 15 {
		t.Fatalf("expected initial buy $15 to succeed, got ok=%v val=%.2f", ok, draft.InitialBuy)
	}
	assertCallbacksWithinLimit(t, "launch_panel", panelKb)

	_, launchRewardKb := bot.renderLaunchRewardStep(0)
	if len(launchRewardKb) == 0 || launchRewardKb[0][0].Text != "USDC" || launchRewardKb[0][0].IconID != emojiUSDC {
		t.Fatalf("launch reward step missing USDC button with custom emoji icon: %+v", launchRewardKb)
	}
	for _, row := range launchRewardKb {
		for _, btn := range row {
			if strings.HasPrefix(btn.CallbackData, "lp:") && (strings.Contains(btn.Text, "$") || strings.Contains(btn.Text, "(")) {
				t.Fatalf("launch reward button must not contain price: %+v", btn)
			}
		}
	}
	assertCallbacksWithinLimit(t, "launch_reward_step", launchRewardKb)

	if h := NewRouter(eng.cfg, eng, eng.lighter, eng.hub); h == nil {
		t.Fatalf("NewRouter returned nil")
	}
}

func TestCustomEmoji100SafeMarginNeverClipped(t *testing.T) {
	// Edge-to-edge solid opaque source (worst case for clipping on Telegram clients)
	src := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			src.SetRGBA(x, y, color.RGBA{39, 117, 202, 255})
		}
	}
	raw, err := buildCustomEmoji100PNG(src)
	if err != nil {
		t.Fatalf("buildCustomEmoji100PNG: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	b := decoded.Bounds()
	if b.Dx() != 100 || b.Dy() != 100 {
		t.Fatalf("expected 100x100 emoji png, got %dx%d", b.Dx(), b.Dy())
	}
	// Every pixel inside the 10px transparent safe margin must be completely transparent
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			if x < emojiCanvasInset || x >= 100-emojiCanvasInset || y < emojiCanvasInset || y >= 100-emojiCanvasInset {
				_, _, _, a := decoded.At(x, y).RGBA()
				if a != 0 {
					t.Fatalf("clipped emoji detected: non-transparent pixel at (%d,%d) alpha=%d (safe inset=%d)", x, y, a>>8, emojiCanvasInset)
				}
			}
		}
	}

	// Verify embedded brand & nav chevron SVGs decode cleanly on transparent backgrounds with safe margins
	for name, svg := range map[string]string{
		"lightfun": lightFunLogoSVG,
		"lighter":  lighterIconmarkSVG,
		"nav_prev": navPrevArrowSVG,
		"nav_next": navNextArrowSVG,
	} {
		img := renderBrandLogo256(svg)
		if img == nil {
			t.Fatalf("brand svg %s failed to render", name)
		}
		bRaw, err := buildCustomEmoji100PNG(img)
		if err != nil {
			t.Fatalf("brand %s 100px png: %v", name, err)
		}
		bDec, err := png.Decode(bytes.NewReader(bRaw))
		if err != nil {
			t.Fatalf("brand %s decode: %v", name, err)
		}
		// Corners must be transparent (no solid background)
		_, _, _, ca := bDec.At(0, 0).RGBA()
		if ca != 0 {
			t.Fatalf("brand %s must have transparent background, corner alpha=%d", name, ca>>8)
		}
	}
}

func TestCryptoSlippageProtectionCoreAndAMM(t *testing.T) {
	// 1. Lighter Core CLOB IOC limit price calculation across 5%, 10%, 20%, 50% slippage
	for _, tc := range []struct {
		bps      int
		wantBuy  float64
		wantSell float64
	}{
		{0, 110.0, 90.0},    // default 10%
		{500, 105.0, 95.0},  // 5%
		{1000, 110.0, 90.0}, // 10%
		{2000, 120.0, 80.0}, // 20%
		{5000, 150.0, 50.0}, // 50%
	} {
		gotBuy := computeCoreIOCLimitPrice(100.0, 0, tc.bps, 2)
		gotSell := computeCoreIOCLimitPrice(100.0, 1, tc.bps, 2)
		if gotBuy < tc.wantBuy-1e-6 || gotBuy > tc.wantBuy+1e-6 {
			t.Fatalf("core IOC buy limit for %d bps: got %.4f want %.4f", tc.bps, gotBuy, tc.wantBuy)
		}
		if gotSell < tc.wantSell-1e-6 || gotSell > tc.wantSell+1e-6 {
			t.Fatalf("core IOC sell limit for %d bps: got %.4f want %.4f", tc.bps, gotSell, tc.wantSell)
		}
	}

	// 2. LightFun AMM bonding curve real slippage protection
	eng := newTestEngine(t)
	eng.SeedInitialEcosystem()
	_, w, err := eng.EnsureTgUser(4004, "sliptester", "Slip")
	if err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	d, err := eng.ResolveLaunchExact("LGOLD")
	if err != nil || d == nil {
		t.Fatalf("resolve LGOLD: %v", err)
	}
	// Tight 1% slippage on a $2000 buy must be rejected
	if _, _, err := eng.ExecuteTrade(d.ID, TradeRequestInput{
		TraderAddress:  w.Address,
		Side:           "BUY",
		Amount:         2000,
		MaxSlippageBps: 100,
	}); err == nil || !strings.Contains(err.Error(), "slippage exceeded") {
		t.Fatalf("expected slippage exceeded error at 1%%, got: %v", err)
	}
	// Raising slippage to 20% allows the same trade cleanly
	if _, _, err := eng.ExecuteTrade(d.ID, TradeRequestInput{
		TraderAddress:  w.Address,
		Side:           "BUY",
		Amount:         2000,
		MaxSlippageBps: 2000,
	}); err != nil {
		t.Fatalf("expected buy to succeed at 20%% slippage, got: %v", err)
	}
}

func TestPositionsViewExcludesSpotUsesTrianglesAndWalletToggles(t *testing.T) {
	eng := newTestEngine(t)
	eng.SeedInitialEcosystem()
	bot := NewBot(eng.cfg, eng, eng.lighter, eng.hub)

	u, w1, err := eng.EnsureTgUser(7788, "postester", "Pos")
	if err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	w2, err := eng.CreateTgWallet(u.TelegramID, "W2")
	if err != nil {
		t.Fatalf("create W2: %v", err)
	}
	u.ActiveWalletID = w1.ID

	// 1. Open LightFun/EVM position on W1 (buy LGOLD then push price up so PnL% > 0)
	d, err := eng.ResolveLaunchExact("LGOLD")
	if err != nil || d == nil {
		t.Fatalf("resolve LGOLD: %v", err)
	}
	if _, _, err := eng.ExecuteTrade(d.ID, TradeRequestInput{
		TraderAddress: w1.Address, Side: "BUY", Amount: 2000, MaxSlippageBps: 5000,
	}); err != nil {
		t.Fatalf("W1 buy LGOLD: %v", err)
	}
	// Another buyer pushes price up so W1 has positive whole-number PnL%
	if _, _, err := eng.ExecuteTrade(d.ID, TradeRequestInput{
		TraderAddress: w2.Address, Side: "BUY", Amount: 3000, MaxSlippageBps: 5000,
	}); err != nil {
		t.Fatalf("W2 buy LGOLD: %v", err)
	}

	// 2. Open Perp position on W1 (BTC LONG with negative PnL) AND a Spot holding on W1 (LIT/USDC — MUST be excluded!)
	now := time.Now().UnixMilli()
	_, err = eng.db.Exec(`
		INSERT INTO core_positions (address, market_id, symbol, market_kind, side, size_base, entry_price, margin_usd, leverage, execution_mode, updated_at)
		VALUES (?, 1, 'BTC', 'PERP', 'LONG', 0.1, 70000, 1400, 5, 'UNIFIED_SIM', ?),
		       (?, 2048, 'LIT/USDC', 'SPOT', 'SPOT', 500, 3.0, 1500, 1, 'UNIFIED_SIM', ?)
	`, strings.ToLower(w1.Address), now, strings.ToLower(w1.Address), now)
	if err != nil {
		t.Fatalf("insert test core positions: %v", err)
	}
	// Ensure live mark price for BTC is lower than entry 70000 so BTC PnL is negative (red triangle ▼)
	eng.lighter.mu.Lock()
	for i := range eng.lighter.perps {
		if eng.lighter.perps[i].MarketID == 1 {
			eng.lighter.perps[i].MarkPrice = 68600 // -$140 on $1400 margin = -10%
		}
	}
	eng.lighter.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Default: BOTH wallets active -> shows LGOLD (W1 + W2) and BTC (W1), NEVER LIT/USDC spot!
	txtAll, kbAll := bot.renderPortfolio(ctx, u, w1, 0)
	if !strings.Contains(txtAll, "Your total holdings <b>$") {
		t.Fatalf("missing Your total holdings header:\n%s", txtAll)
	}
	if strings.Contains(txtAll, "LIT/USDC") || strings.Contains(txtAll, "Spot") {
		t.Fatalf("/positions must NOT include Spot holdings:\n%s", txtAll)
	}
	if !strings.Contains(txtAll, "LGOLD</tg-button></b> - $") || !strings.Contains(txtAll, "BTC</tg-button></b> - $") {
		t.Fatalf("/positions missing expected SYM - $VAL rows:\n%s", txtAll)
	}
	if !strings.Contains(txtAll, `emoji-id="5397737455333973774">⬆️</tg-emoji> +`) {
		t.Fatalf("/positions missing green up arrow + whole positive %%:\n%s", txtAll)
	}
	if !strings.Contains(txtAll, `emoji-id="5397712956840517510">⬇️</tg-emoji> -10%`) {
		t.Fatalf("/positions missing red down arrow + whole -10%%:\n%s", txtAll)
	}
	// Verify percentages have NO decimals (e.g. ".0%" or ".5%")
	if strings.Contains(txtAll, ".0%") || strings.Contains(txtAll, ".1%") || strings.Contains(txtAll, ".2%") {
		t.Fatalf("/positions percentages must be whole numbers only:\n%s", txtAll)
	}
	// Both wallet buttons must be active (green "success") by default
	if len(kbAll) < 2 || len(kbAll[0]) != 2 || kbAll[0][0].Style != "success" || kbAll[0][1].Style != "success" {
		t.Fatalf("both wallet buttons must be green/active by default: %+v", kbAll)
	}

	// Toggle W1 OFF -> BTC disappears, W1 button loses green style while W2 stays green!
	bot.togglePositionsWallet(u.TelegramID, w1.ID)
	txtW2, kbW2 := bot.renderPortfolio(ctx, u, w1, 0)
	if strings.Contains(txtW2, ">BTC<") {
		t.Fatalf("W1 BTC position must be hidden when W1 is toggled off:\n%s", txtW2)
	}
	if !strings.Contains(txtW2, ">LGOLD<") {
		t.Fatalf("W2 LGOLD position must remain visible:\n%s", txtW2)
	}
	if kbW2[0][0].Style != "" || kbW2[0][1].Style != "success" {
		t.Fatalf("expected W1 off and W2 green after toggle: %+v", kbW2[0])
	}
	assertCallbacksWithinLimit(t, "positions_toggle", kbW2)
}

func TestSmartSendFlowAndUnifiedBalanceTx(t *testing.T) {
	// 1. Smart auto-direction selection
	if got := resolveDefaultSendRoute("auto", 120, 0); got != "SPOT" {
		t.Fatalf("expected SPOT when only Spot has funds, got %s", got)
	}
	if got := resolveDefaultSendRoute("auto", 0, 250); got != "PERPS" {
		t.Fatalf("expected PERPS when only Perps has funds, got %s", got)
	}
	if got := resolveDefaultSendRoute("S", 0, 250); got != "SPOT" {
		t.Fatalf("expected explicit SPOT override, got %s", got)
	}
	if got := resolveDefaultSendRoute("P", 120, 0); got != "PERPS" {
		t.Fatalf("expected explicit PERPS override, got %s", got)
	}

	eng := newTestEngine(t)
	bot := NewBot(eng.cfg, eng, eng.lighter, eng.hub)
	u, w1, err := eng.EnsureTgUser(8899, "sendtester", "Send")
	if err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	w2, err := eng.CreateTgWallet(u.TelegramID, "W2")
	if err != nil {
		t.Fatalf("create W2: %v", err)
	}
	u.ActiveWalletID = w1.ID

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// 2. Send menu: Spot <-> Perps | To Another Wallet + wallet selector
	menuTxt, menuKb := bot.renderWalletSend(ctx, u, w1, "")
	if !strings.Contains(menuTxt, `Send USDC · "W1"`) || !strings.Contains(menuTxt, "Choose transfer type:") {
		t.Fatalf("send menu malformed:\n%s", menuTxt)
	}
	if len(menuKb) < 3 || menuKb[0][0].Text != "Spot ⇄ Perps" || menuKb[0][1].Text != "To Another Wallet" ||
		menuKb[1][0].Text != "W1" || menuKb[1][0].Style != "success" || menuKb[1][1].Text != "W2" || menuKb[1][1].Style != "" {
		t.Fatalf("send menu keyboard mismatch: %+v", menuKb)
	}
	assertCallbacksWithinLimit(t, "send_menu", menuKb)

	// 3. Spot <-> Perps screen: Spot selected vs Perps selected
	routeSpotTxt, routeSpotKb, codeS := bot.renderWalletSendRoute(ctx, u, w1, "S", "")
	if codeS != "S" || !strings.Contains(routeSpotTxt, "You are sending from <b>Spot</b> to <b>Perps</b>") {
		t.Fatalf("spot->perps view malformed (code=%s):\n%s", codeS, routeSpotTxt)
	}
	if routeSpotKb[0][0].Text != "Send From Spot" || routeSpotKb[0][0].Style != "success" || routeSpotKb[0][1].Style != "" {
		t.Fatalf("expected Send From Spot green: %+v", routeSpotKb[0])
	}
	assertCallbacksWithinLimit(t, "send_route_spot", routeSpotKb)

	routePerpsTxt, routePerpsKb, codeP := bot.renderWalletSendRoute(ctx, u, w1, "P", "")
	if codeP != "P" || !strings.Contains(routePerpsTxt, "You are sending from <b>Perps</b> to <b>Spot</b>") {
		t.Fatalf("perps->spot view malformed (code=%s):\n%s", codeP, routePerpsTxt)
	}
	if routePerpsKb[0][1].Text != "Send From Perps" || routePerpsKb[0][1].Style != "success" || routePerpsKb[0][0].Style != "" {
		t.Fatalf("expected Send From Perps green: %+v", routePerpsKb[0])
	}
	assertCallbacksWithinLimit(t, "send_route_perps", routePerpsKb)

	// 4. To Another Wallet screen: clickable "click here" -> Bridge Out + quick To "W2" button + wallet selector
	extTxt, extKb, extCode := bot.renderWalletSendExternal(ctx, u, w1, "S", "")
	if extCode != "S" ||
		!strings.Contains(extTxt, "You are sending from <b>Spot</b> to another Lighter account.") ||
		!strings.Contains(extTxt, `data="bro:`+w1.ID+`">click here</tg-button>`) {
		t.Fatalf("external send view malformed:\n%s", extTxt)
	}
	hasToW2 := false
	for _, row := range extKb {
		for _, btn := range row {
			if btn.CallbackData == "wsat:"+w1.ID+":S:"+w2.ID && btn.Text == `To "W2"` {
				hasToW2 = true
			}
		}
	}
	if !hasToW2 {
		t.Fatalf("external send keyboard missing quick To W2 button: %+v", extKb)
	}
	assertCallbacksWithinLimit(t, "send_ext", extKb)
}

func TestNewMarketAutoDiscoveryAndLaunchPagination(t *testing.T) {
	var mu sync.Mutex
	includeNewListings := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/orderBookDetails":
			mu.Lock()
			withNew := includeNewListings
			mu.Unlock()

			perps := make([]map[string]any, 0, 14)
			for i := 0; i < 11; i++ {
				perps = append(perps, map[string]any{
					"symbol":                      fmt.Sprintf("PERP%d", i+1),
					"market_id":                   i + 1,
					"status":                      "active",
					"min_initial_margin_fraction": 500,
					"mark_price":                  100.0 + float64(i),
					"daily_quote_token_volume":    1_000_000.0 - float64(i)*10_000,
					"size_decimals":               4,
					"price_decimals":              2,
				})
			}
			spots := make([]map[string]any, 0, 12)
			for i := 0; i < 11; i++ {
				spots = append(spots, map[string]any{
					"symbol":                   fmt.Sprintf("SPOT%d/USDC", i+1),
					"market_id":                2048 + i,
					"base_asset_id":            10 + i,
					"quote_asset_id":           3,
					"status":                   "active",
					"last_trade_price":         10.0 + float64(i),
					"daily_quote_token_volume": 500_000.0 - float64(i)*5_000,
					"size_decimals":            4,
					"price_decimals":           2,
				})
			}
			if withNew {
				perps = append(perps,
					map[string]any{
						"symbol":                      "INJ",
						"market_id":                   14072,
						"status":                      "active",
						"min_initial_margin_fraction": 2000, // 5x leverage
						"mark_price":                  2.65,
						"daily_quote_token_volume":    250.0,
						"size_decimals":               2,
						"price_decimals":              4,
					},
					map[string]any{
						"symbol":                      "SOXS",
						"market_id":                   14073,
						"status":                      "active",
						"min_initial_margin_fraction": 500, // 20x leverage
						"mark_price":                  18.4,
						"daily_quote_token_volume":    150.0,
						"size_decimals":               2,
						"price_decimals":              3,
					},
				)
				spots = append(spots, map[string]any{
					"symbol":                   "NEWREWARD/USDC",
					"market_id":                2099,
					"base_asset_id":            99,
					"quote_asset_id":           3,
					"status":                   "active",
					"last_trade_price":         4.2,
					"daily_quote_token_volume": 100.0,
					"size_decimals":            4,
					"price_decimals":           3,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"order_book_details":      perps,
				"spot_order_book_details": spots,
			})
		case "/api/v1/assetDetails":
			_ = json.NewEncoder(w).Encode(map[string]any{"asset_details": []any{}})
		case "/api/v1/funding-rates":
			_ = json.NewEncoder(w).Encode(map[string]any{"funding_rates": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	eng := newTestEngine(t)
	eng.lighter.cfg.LighterAPIBase = srv.URL

	discoveredCh := make(chan struct {
		perps []LighterPerpMarket
		spots []LighterSpotMarket
	}, 4)
	eng.lighter.AttachDiscoveryHooks(eng.hub, func(np []LighterPerpMarket, ns []LighterSpotMarket) {
		discoveredCh <- struct {
			perps []LighterPerpMarket
			spots []LighterSpotMarket
		}{perps: np, spots: ns}
	})

	marketSub := eng.hub.Subscribe("markets")
	defer eng.hub.Unsubscribe(marketSub)

	// 1. Initial boot sync populates baseline without triggering new-listing alerts.
	eng.lighter.SyncOnce(context.Background())
	if eng.lighter.FindPerpBySymbol("INJ") != nil || eng.lighter.FindSpotByBase("NEWREWARD") != nil {
		t.Fatalf("unexpected new listings before Lighter adds them")
	}
	select {
	case got := <-discoveredCh:
		t.Fatalf("initial sync must not fire onNewMarkets: %+v", got)
	default:
	}

	// 2. Lighter lists INJ (5x), SOXS (20x), and NEWREWARD/USDC -> SyncOnce discovers them live!
	mu.Lock()
	includeNewListings = true
	mu.Unlock()
	eng.lighter.SyncOnce(context.Background())

	inj := eng.lighter.FindPerpBySymbol("INJ")
	soxs := eng.lighter.FindPerpBySymbol("SOXS")
	newSpot := eng.lighter.FindSpotByBase("NEWREWARD")
	if inj == nil || inj.MarketID != 14072 || inj.MaxLeverage != 5 {
		t.Fatalf("expected INJ 5x discovered, got %+v", inj)
	}
	if soxs == nil || soxs.MarketID != 14073 || soxs.MaxLeverage != 20 || soxs.Category != "EQUITIES" {
		t.Fatalf("expected SOXS 20x EQUITIES discovered, got %+v", soxs)
	}
	if newSpot == nil || newSpot.MarketID != 2099 {
		t.Fatalf("expected NEWREWARD spot discovered, got %+v", newSpot)
	}

	// Callback fires with exact newly listed markets
	select {
	case got := <-discoveredCh:
		if len(got.perps) != 2 || len(got.spots) != 1 {
			t.Fatalf("expected 2 new perps and 1 new spot, got %d/%d", len(got.perps), len(got.spots))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for onNewMarkets callback")
	}

	// EventHub broadcasts MARKET_STATS on topic "markets" so Web Launch Studio / Trade update live
	select {
	case raw := <-marketSub:
		var ev struct {
			Type    string `json:"type"`
			Payload struct {
				Perps []LighterPerpMarket `json:"perps"`
				Spots []LighterSpotMarket `json:"spots"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil || ev.Type != "MARKET_STATS" || len(ev.Payload.Perps) != 2 || len(ev.Payload.Spots) != 1 {
			t.Fatalf("unexpected MARKET_STATS broadcast: %s", string(raw))
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for MARKET_STATS hub broadcast")
	}

	// 3. Subsequent unchanged sync must NOT re-fire discovery hook
	eng.lighter.SyncOnce(context.Background())
	select {
	case got := <-discoveredCh:
		t.Fatalf("unchanged sync must not re-fire onNewMarkets: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}

	// 4. Newly listed Perp (INJ 5x) & Spot (NEWREWARD) are immediately launchable via CreateLaunch!
	_, w, err := eng.EnsureTgUser(9191, "lister", "Lister")
	if err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	injID := inj.MarketID
	perpLaunch, err := eng.CreateLaunch(CreateLaunchInput{
		Mode:           "EVM_PERP_BACKED",
		Name:           "Injective Turbo",
		Symbol:         "INJ5X",
		CreatorAddress: w.Address,
		PerpMarketID:   &injID,
		PerpDirection:  "LONG",
		PerpLeverage:   20, // should clamp to INJ's live 5x cap!
	})
	if err != nil || perpLaunch.PerpBacking == nil || perpLaunch.PerpBacking.Symbol != "INJ" || perpLaunch.PerpBacking.Leverage != 5 {
		t.Fatalf("create INJ perp-backed launch failed: err=%v cfg=%+v", err, perpLaunch)
	}

	spotID := newSpot.MarketID
	spotLaunch, err := eng.CreateLaunch(CreateLaunchInput{
		Mode:               "EVM_CLASSIC_REWARDS",
		Name:               "New Reward Coin",
		Symbol:             "NREW",
		CreatorAddress:     w.Address,
		RewardSpotMarketID: &spotID,
		RewardSymbol:       newSpot.BaseSymbol,
		RewardVenue:        "LIGHTER_EVM",
	})
	if err != nil || spotLaunch.SpotRewards == nil || spotLaunch.SpotRewards.RewardSymbol != "NEWREWARD" || spotLaunch.SpotRewards.MarketID == nil || *spotLaunch.SpotRewards.MarketID != 2099 {
		t.Fatalf("create NEWREWARD spot rewards launch failed: err=%v cfg=%+v", err, spotLaunch)
	}

	// 5. Telegram /launch pickers paginate across >10 markets and expose INJ, SOXS, NEWREWARD + Search
	bot := NewBot(eng.cfg, eng, eng.lighter, eng.hub)
	p0Txt, p0Kb := bot.renderLaunchPerpStep(0)
	if !strings.Contains(p0Txt, "Page 1/2 · 13 live markets") {
		t.Fatalf("expected page 1/2 header on perp picker:\n%s", p0Txt)
	}
	p1Txt, p1Kb := bot.renderLaunchPerpStep(1)
	if !strings.Contains(p1Txt, "Page 2/2") {
		t.Fatalf("expected page 2/2 header on perp picker:\n%s", p1Txt)
	}
	var foundINJ, foundSOXS, foundPerpSearch bool
	for _, row := range p1Kb {
		for _, btn := range row {
			if btn.Text == "INJ" && btn.CallbackData == "lp:P:14072" {
				foundINJ = true
			}
			if btn.Text == "SOXS" && btn.CallbackData == "lp:P:14073" {
				foundSOXS = true
			}
			if btn.Text == "Search" && btn.CallbackData == "lps" {
				foundPerpSearch = true
			}
		}
	}
	if !foundINJ || !foundSOXS || !foundPerpSearch {
		t.Fatalf("perp picker page 2 missing INJ/SOXS/Search: inj=%v soxs=%v search=%v kb=%+v", foundINJ, foundSOXS, foundPerpSearch, p1Kb)
	}
	assertCallbacksWithinLimit(t, "launch_perp_p0", p0Kb)
	assertCallbacksWithinLimit(t, "launch_perp_p1", p1Kb)

	r1Txt, r1Kb := bot.renderLaunchRewardStep(1)
	if !strings.Contains(r1Txt, "Page 2/2 · USDC + 12 live spot markets") {
		t.Fatalf("expected page 2/2 header on spot reward picker:\n%s", r1Txt)
	}
	var foundNewSpot, foundSpotSearch bool
	for _, row := range r1Kb {
		for _, btn := range row {
			if btn.Text == "NEWREWARD" && btn.CallbackData == "lp:S:2099" {
				foundNewSpot = true
			}
			if btn.Text == "Search" && btn.CallbackData == "lprs" {
				foundSpotSearch = true
			}
		}
	}
	if !foundNewSpot || !foundSpotSearch {
		t.Fatalf("spot reward picker page 2 missing NEWREWARD/Search: spot=%v search=%v kb=%+v", foundNewSpot, foundSpotSearch, r1Kb)
	}
	assertCallbacksWithinLimit(t, "launch_reward_p1", r1Kb)
}

func TestGroupChartButtonsPerpSpotAndLaunch(t *testing.T) {
	eng := newTestEngine(t)
	cfg := eng.cfg
	cfg.TelegramBotUsername = "LightFun_Bot"
	cfg.TelegramWebAppURL = "http://146.0.74.171"
	bot := NewBot(cfg, eng, eng.lighter, eng.hub)

	// Seed cached custom emoji IDs for LIT perp & spot-only XAUT
	bot.emojis.mu.Lock()
	bot.emojis.emojiIDs[emojiCacheKey(emojiNamespacePerps, perpEmojiKey("LIT"))] = "555111222333444"
	bot.emojis.emojiIDs[emojiCacheKey(emojiNamespaceSpot, spotEmojiKey("LIT", "USDC"))] = "555999888777666"
	bot.emojis.mu.Unlock()

	prevLF := getActiveLightFunEmojiID()
	setActiveLightFunEmojiID("555000111222333")
	defer setActiveLightFunEmojiID(prevLF)

	// 1. Perps group card -> [ Open Long/Short ] [ Open Web ]
	litPerp := &LighterPerpMarket{MarketID: 24, Symbol: "LIT", MaxLeverage: 5}
	perpRows := bot.buildCorePerpGroupRows(litPerp)
	if len(perpRows) != 1 || len(perpRows[0]) != 2 {
		t.Fatalf("expected 1 row with 2 perp buttons, got: %+v", perpRows)
	}
	if perpRows[0][0].Text != "Open Long/Short" || perpRows[0][0].Style != "primary" ||
		perpRows[0][0].URL != "https://t.me/LightFun_Bot?start=perp_24" {
		t.Fatalf("perp button 1 mismatch: %+v", perpRows[0][0])
	}
	if perpRows[0][1].Text != "Open Web" || perpRows[0][1].IconID != emojiLightFun ||
		perpRows[0][1].URL != "http://146.0.74.171/trade/LIT" {
		t.Fatalf("perp button 2 mismatch: %+v", perpRows[0][1])
	}
	perpRM := buildRichMessage("<b>LIT</b>", nil, perpRows, "")
	perpHTML, _ := perpRM["html"].(string)
	if !strings.Contains(perpHTML, `url="https://t.me/LightFun_Bot?start=perp_24">Open Long/Short</tg-button>`) ||
		!strings.Contains(perpHTML, `url="http://146.0.74.171/trade/LIT"><tg-emoji emoji-id="555000111222333">🔥</tg-emoji> Open Web</tg-button>`) {
		t.Fatalf("perp rich html mismatch:\n%s", perpHTML)
	}

	// 2. Spot group card -> [ Buy <LIT logo> LIT ] [ Open Web ]
	litSpot := &LighterSpotMarket{MarketID: 2048, Symbol: "LIT/USDC", BaseSymbol: "LIT", QuoteSymbol: "USDC"}
	spotRows := bot.buildCoreSpotGroupRows(litSpot, "555999888777666")
	if len(spotRows) != 1 || len(spotRows[0]) != 2 {
		t.Fatalf("expected 1 row with 2 spot buttons, got: %+v", spotRows)
	}
	if spotRows[0][0].Text != "Buy LIT" || spotRows[0][0].Style != "primary" ||
		spotRows[0][0].IconID != "555111222333444" ||
		spotRows[0][0].URL != "https://t.me/LightFun_Bot?start=spot_2048" {
		t.Fatalf("spot button 1 mismatch: %+v", spotRows[0][0])
	}
	if spotRows[0][1].Text != "Open Web" || spotRows[0][1].URL != "http://146.0.74.171/trade/LIT/USDC" {
		t.Fatalf("spot button 2 mismatch: %+v", spotRows[0][1])
	}
	spotRM := buildRichMessage("<b>LIT/USDC</b>", nil, spotRows, "")
	spotHTML, _ := spotRM["html"].(string)
	wantSpotBtn := `url="https://t.me/LightFun_Bot?start=spot_2048">Buy <tg-emoji emoji-id="555111222333444">🪙</tg-emoji> LIT</tg-button>`
	if !strings.Contains(spotHTML, wantSpotBtn) {
		t.Fatalf("spot rich html missing inline token logo button:\nwant: %s\ngot:  %s", wantSpotBtn, spotHTML)
	}
	// Standard inline keyboard fallback preserves clean text + icon_custom_emoji_id
	fallback := standardInlineMarkup(spotRows)["inline_keyboard"].([][]map[string]any)
	if fallback[0][0]["text"] != "Buy LIT" || fallback[0][0]["icon_custom_emoji_id"] != "555111222333444" {
		t.Fatalf("spot standard fallback mismatch: %+v", fallback[0][0])
	}

	// 3. Spot-only token falls back to spotEmojiID when no perp emoji exists
	xautSpot := &LighterSpotMarket{MarketID: 2055, Symbol: "XAUT/USDC", BaseSymbol: "XAUT", QuoteSymbol: "USDC"}
	xautRows := bot.buildCoreSpotGroupRows(xautSpot, "777000111222333")
	if len(xautRows) != 1 || len(xautRows[0]) != 2 || !strings.Contains(xautRows[0][0].RichHTML, `emoji-id="777000111222333"`) {
		t.Fatalf("spot-only emoji fallback mismatch: %+v", xautRows)
	}

	// 4. Domain URL works identically (e.g. https://lightfun.trade)
	bot.cfg.TelegramWebAppURL = "https://lightfun.trade"
	if got := bot.coreMarketPageURL("perp", "LIT", 24); got != "https://lightfun.trade/trade/LIT" {
		t.Fatalf("expected domain perp URL, got %q", got)
	}
	if got := bot.coreMarketPageURL("spot", "LIT/USDC", 2048); got != "https://lightfun.trade/trade/LIT/USDC" {
		t.Fatalf("expected domain spot URL, got %q", got)
	}

	// 5. Launchpad group card -> [ Buy <logo> SYM ] [ Open Web ]
	launch := &LaunchDetail{
		LaunchToken: LaunchToken{
			ID:              "lnch_demo_1",
			Symbol:          "LFUN",
			Name:            "LightFun",
			EvmTokenAddress: "0x1111111111111111111111111111111111111111",
			PerpBacking:     &PerpBackingConfig{Symbol: "LIT", Direction: "LONG", Leverage: 5},
		},
	}
	_, launchKb := bot.renderQuickPriceCard(context.Background(), launch, true)
	if len(launchKb) != 1 || len(launchKb[0]) != 2 ||
		launchKb[0][0].Text != "Buy LFUN" || launchKb[0][0].URL != "https://t.me/LightFun_Bot?start=tok_lnch_demo_1" ||
		!strings.Contains(launchKb[0][0].RichHTML, `Buy <tg-emoji emoji-id="555111222333444">🪙</tg-emoji> LFUN`) ||
		launchKb[0][1].Text != "Open Web" || launchKb[0][1].URL != "https://lightfun.trade/0x1111111111111111111111111111111111111111" {
		t.Fatalf("launchpad group card buttons mismatch: %+v", launchKb)
	}

	// 6. Localhost / loopback web URL is suppressed cleanly
	bot.cfg.TelegramWebAppURL = "http://127.0.0.1:4010"
	localRows := bot.buildCorePerpGroupRows(litPerp)
	if len(localRows) != 1 || len(localRows[0]) != 1 {
		t.Fatalf("expected loopback Open Web button to be omitted, got: %+v", localRows)
	}
}

func TestNewUserOnboardingAndTopicNotification(t *testing.T) {
	type tgCall struct {
		Method     string
		Payload    map[string]any
		PhotoBytes int
		PhotoName  string
	}
	var mu sync.Mutex
	var calls []tgCall
	topicCh := make(chan tgCall, 4)

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload := make(map[string]any)
		photoBytes := 0
		photoName := ""
		ct := r.Header.Get("Content-Type")
		if strings.HasPrefix(ct, "multipart/form-data") {
			_ = r.ParseMultipartForm(4 << 20)
			if cidStr := r.FormValue("chat_id"); cidStr != "" {
				var cid float64
				_, _ = fmt.Sscanf(cidStr, "%f", &cid)
				payload["chat_id"] = cid
			}
			if rmStr := r.FormValue("rich_message"); rmStr != "" {
				var rm map[string]any
				_ = json.Unmarshal([]byte(rmStr), &rm)
				payload["rich_message"] = rm
			}
			if f, fh, err := r.FormFile("photo"); err == nil {
				var buf bytes.Buffer
				_, _ = buf.ReadFrom(f)
				_ = f.Close()
				photoBytes = buf.Len()
				photoName = fh.Filename
			}
		} else {
			_ = json.NewDecoder(r.Body).Decode(&payload)
		}
		method := strings.TrimPrefix(r.URL.Path, "/")
		rec := tgCall{Method: method, Payload: payload, PhotoBytes: photoBytes, PhotoName: photoName}
		mu.Lock()
		calls = append(calls, rec)
		mu.Unlock()
		if cid, ok := payload["chat_id"].(float64); ok && int64(cid) == -1003924523050 {
			topicCh <- rec
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":     true,
			"result": map[string]any{"message_id": 100 + len(calls)},
		})
	}))
	defer tgSrv.Close()

	eng := newTestEngine(t)
	cfg := eng.cfg
	cfg.TelegramBotToken = "test-token"
	cfg.TelegramBotUsername = "LightFun_Bot"
	cfg.TelegramChatInviteURL = "https://t.me/+mKYIjFMQLPozMmFi"
	cfg.TelegramNewUserChatID = -1003924523050
	cfg.TelegramNewUserTopicID = 572
	bot := NewBot(cfg, eng, eng.lighter, eng.hub)
	bot.tg.baseURL = tgSrv.URL

	user := &tgUser{
		ID:        8741018465,
		Username:  "mytraz9",
		FirstName: "Denis",
		LastName:  "Fedorov",
	}

	// 1. User first runs a command in a GROUP chat -> must NOT send onboarding or topic notification
	bot.handleMessage(context.Background(), &tgMessage{
		MessageID: 1,
		From:      user,
		Chat:      tgChat{ID: -100999888777, Type: "supergroup"},
		Text:      "/perps",
	})
	mu.Lock()
	for _, c := range calls {
		if txt, _ := c.Payload["text"].(string); strings.Contains(txt, "was created successfully") || strings.Contains(txt, "Join our chat") {
			mu.Unlock()
			t.Fatalf("group message must not trigger DM onboarding: %+v", c)
		}
		if cid, ok := c.Payload["chat_id"].(float64); ok && int64(cid) == -1003924523050 {
			mu.Unlock()
			t.Fatalf("group message must not trigger new-user topic notification: %+v", c)
		}
	}
	calls = nil
	mu.Unlock()

	// 2. Same user now enters @LightFun_Bot in private chat with /start -> must send:
	//    (1) "W1" was created successfully
	//    (2) Join our chat: https://t.me/+mKYIjFMQLPozMmFi
	//    (3) Main /start home screen
	//    AND notify topic -1003924523050 / 572
	bot.handleMessage(context.Background(), &tgMessage{
		MessageID: 2,
		From:      user,
		Chat:      tgChat{ID: user.ID, Type: "private"},
		Text:      "/start",
	})

	var topicCall tgCall
	select {
	case topicCall = <-topicCh:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for new-user topic notification")
	}

	mu.Lock()
	dmCalls := make([]tgCall, 0, len(calls))
	for _, c := range calls {
		if cid, ok := c.Payload["chat_id"].(float64); ok && int64(cid) == user.ID {
			dmCalls = append(dmCalls, c)
		}
	}
	mu.Unlock()

	if len(dmCalls) != 3 {
		t.Fatalf("expected 3 DM messages on first /start (W1 created, Join chat, Home), got %d: %+v", len(dmCalls), dmCalls)
	}
	if dmCalls[0].Method != "sendMessage" || dmCalls[0].Payload["text"] != `"W1" was created successfully` {
		t.Fatalf("first onboarding message mismatch: %+v", dmCalls[0])
	}
	wantJoin := `Join our chat: <a href="https://t.me/+mKYIjFMQLPozMmFi">https://t.me/+mKYIjFMQLPozMmFi</a>`
	if dmCalls[1].Method != "sendMessage" || dmCalls[1].Payload["text"] != wantJoin {
		t.Fatalf("second onboarding message mismatch: %+v", dmCalls[1])
	}
	if dmCalls[2].Method != "sendRichMessage" || dmCalls[2].PhotoName != "lightfun_banner_tg.jpg" || dmCalls[2].PhotoBytes == 0 {
		t.Fatalf("third message should be rich home menu with embedded banner photo, got: %+v", dmCalls[2])
	}
	if rm, _ := dmCalls[2].Payload["rich_message"].(map[string]any); rm != nil {
		htmlStr, _ := rm["html"].(string)
		if !strings.Contains(htmlStr, "LightFun - the fastest Trading Bot for Lighter") {
			t.Fatalf("home rich html missing updated title:\n%s", htmlStr)
		}
	}

	if tid, _ := topicCall.Payload["message_thread_id"].(float64); int64(tid) != 572 {
		t.Fatalf("expected message_thread_id=572, got %+v", topicCall.Payload)
	}
	topicText, _ := topicCall.Payload["text"].(string)
	wantTopic := strings.Join([]string{
		"<b>New Telegram user</b>",
		"User: @mytraz9",
		"ID: <code>8741018465</code>",
		"Name: Denis Fedorov",
		"Chat: <code>8741018465</code> private",
		"Source: start",
	}, "\n")
	if topicText != wantTopic {
		t.Fatalf("topic notification text mismatch:\nwant:\n%s\ngot:\n%s", wantTopic, topicText)
	}

	// 3. Returning user sends /start again -> ONLY main screen, NO onboarding & NO duplicate topic alert
	mu.Lock()
	calls = nil
	mu.Unlock()
	bot.handleMessage(context.Background(), &tgMessage{
		MessageID: 3,
		From:      user,
		Chat:      tgChat{ID: user.ID, Type: "private"},
		Text:      "/start",
	})
	select {
	case dup := <-topicCh:
		t.Fatalf("returning user must not trigger duplicate topic alert: %+v", dup)
	case <-time.After(150 * time.Millisecond):
	}
	mu.Lock()
	if len(calls) != 1 || calls[0].Method != "sendRichMessage" {
		mu.Unlock()
		t.Fatalf("returning user /start should send only main home message, got %d calls: %+v", len(calls), calls)
	}
	mu.Unlock()

	// 4. Verify dmSourceFromMessage extracts deep-link start args cleanly
	if got := dmSourceFromMessage("/start perp_24"); got != "start perp_24" {
		t.Fatalf("expected 'start perp_24', got %q", got)
	}
	if got := dmSourceFromMessage("/start@LightFun_Bot"); got != "start" {
		t.Fatalf("expected 'start', got %q", got)
	}

	// 5. Verify Perps LONG/SHORT buttons replace trailing "USDC" text with custom USDC icon
	setActiveUSDCEmojiID("999888777666555444")
	defer setActiveUSDCEmojiID("")
	for _, tc := range []struct {
		text     string
		wantIcon string
		wantVal  string
	}{
		{"LONG 50 USDC", emojiLong, "50"},
		{"LONG 250 USDC", emojiLong, "250"},
		{"LONG X USDC", emojiLong, "X"},
		{"SHORT 50 USDC", emojiShort, "50"},
		{"SHORT 250 USDC", emojiShort, "250"},
		{"SHORT X USDC", emojiShort, "X"},
	} {
		got := renderRichButtonLabel(tgButton{Text: tc.text})
		want := customEmojiHTML(tc.wantIcon, customEmojiFallback(tc.wantIcon)) + " " + tc.wantVal + ` <tg-emoji emoji-id="999888777666555444">🪙</tg-emoji>`
		if got != want {
			t.Fatalf("perp button %q mismatch:\nwant: %s\ngot:  %s", tc.text, want, got)
		}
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
