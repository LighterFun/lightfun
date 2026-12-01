package main

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
)

func (b *Bot) handlePendingInput(ctx context.Context, chatID, userMsgID int64, u *TgUser, w *TgWallet, sess *userSession, text string) {
	b.clearSession(u.TelegramID)
	if sess.PromptMsg > 0 {
		b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
	}

	switch sess.Kind {
	case inCustomBuy:
		amt, err := parsePositiveNum(text)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive USDC amount.", nil, nil, nil, "")
			return
		}
		b.execBuyAndRender(ctx, "", chatID, 0, u, w, sess.LaunchID, amt)

	case inCustomSellPct:
		pct, err := parsePositiveNum(text)
		if err != nil || pct > 100 {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a percentage between 1 and 100.", nil, nil, nil, "")
			return
		}
		b.execSellPctAndRender(ctx, "", chatID, 0, u, w, sess.LaunchID, pct)

	case inCustomOrder:
		f := strings.Fields(text)
		if len(f) < 2 {
			_, _ = b.tg.sendRich(ctx, chatID, "Expected two values: <code>TARGET_MCAP AMOUNT_OR_PCT</code>", nil, nil, nil, "")
			return
		}
		mcap, err1 := parsePositiveNum(f[0])
		val, err2 := parsePositiveNum(f[1])
		if err1 != nil || err2 != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Invalid numeric input.", nil, nil, nil, "")
			return
		}
		in := CreateOrderInput{
			TelegramID:      u.TelegramID,
			TraderAddress:   w.Address,
			LaunchID:        sess.LaunchID,
			TriggerMcapUsdc: mcap,
		}
		switch sess.Extra {
		case "LB":
			in.OrderType = "LIMIT_BUY"
			in.AmountUsdc = val
		case "TP":
			in.OrderType = "TAKE_PROFIT"
			in.SellPct = math.Min(100, val)
		default:
			in.OrderType = "STOP_LOSS"
			in.SellPct = math.Min(100, val)
		}
		ord, err := b.eng.CreateLimitOrder(in)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, nil, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("Order created: <b>%s %s</b> @ <b>%s MCap</b>", orderTypeLabel(ord.OrderType), htmlEsc(ord.Symbol), fmtCompactUSD(ord.TriggerMcapUsdc)),
			nil, [][]tgButton{{{Text: "Orders", CallbackData: "ol:0"}, {Text: "Open Token", CallbackData: "t:" + ord.LaunchID + ":5m"}}}, nil, "")

	case inCustomAlert:
		target, err := parsePositiveNum(text)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive MCap value.", nil, nil, nil, "")
			return
		}
		al, err := b.eng.CreatePriceAlert(u.TelegramID, sess.LaunchID, "", target)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, nil, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("Alert set: <b>%s</b> at <b>%s MCap</b>", htmlEsc(al.Symbol), fmtCompactUSD(al.TargetMcapUsdc)),
			nil, [][]tgButton{{{Text: "Alerts", CallbackData: "ol:0"}, {Text: "Open Token", CallbackData: "t:" + al.LaunchID + ":5m"}}}, nil, "")

	case inCustomBridge:
		amt, err := parsePositiveNum(text)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a valid USDC amount.", nil, nil, nil, "")
			return
		}
		fromR, toR := "LIGHTER_CORE", "LIGHTER_EVM"
		if sess.Extra == "EC" {
			fromR, toR = "LIGHTER_EVM", "LIGHTER_CORE"
		}
		bt, err := b.eng.BridgeUSDCForUser(u.TelegramID, w.Address, fromR, toR, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Back", CallbackData: "br"}}}, nil, "")
			return
		}
		body, kb := b.renderBridge(ctx, w, fmt.Sprintf("Transferred %s (%s)", fmtMoney(bt.AmountUsdc), shortAddress(bt.TxHash)))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inImportKey:
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		nw, err := b.eng.ImportTgWallet(u.TelegramID, text, "")
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")
			return
		}
		u.ActiveWalletID = nw.ID
		body, kb := b.renderWallets(ctx, u, fmt.Sprintf(`Imported "%s" (%s)`, nw.Label, shortAddress(nw.Address)))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inLinkWebAddr:
		nw, err := b.eng.LinkWebAddressWallet(u.TelegramID, text, "Web")
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")
			return
		}
		u.ActiveWalletID = nw.ID
		body, kb := b.renderHome(ctx, u, nw, "Web wallet linked.")
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inWithdraw:
		f := strings.Fields(text)
		if len(f) == 0 {
			_, _ = b.tg.sendRich(ctx, chatID, "Send USDC amount (e.g. <code>50</code> or <code>50 spot</code>).", nil, nil, nil, "")
			return
		}
		// Primary live flow: Withdraw Lighter Core L2 USDC -> user's Ethereum L1 address
		if amt, err := parsePositiveNum(f[0]); err == nil {
			route := "PERPS"
			if len(f) >= 2 && strings.EqualFold(f[1], "spot") {
				route = "SPOT"
			}
			txh, mode, err := b.eng.WithdrawCoreToL1ForUser(ctx, u.TelegramID, w.Address, route, amt)
			if err != nil {
				_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Bridge", CallbackData: "br"}}}, nil, "")
				return
			}
			_, _ = b.tg.sendRich(ctx, chatID,
				fmt.Sprintf("%s <b>L1 Withdraw Submitted</b>\nTo L1: %s\nAmount: <b>%s</b> (%s · %s)\nTX: <code>%s</code>",
					emojiTag(emojiConfirm), copyAddrHTML(w.Address), fmtMoney(amt), route, mode, shortAddress(txh)),
				nil, [][]tgButton{{{Text: "Bridge", CallbackData: "br"}, {Text: "Back", CallbackData: "h"}}}, nil, "")
			return
		}
		if len(f) < 2 {
			_, _ = b.tg.sendRich(ctx, chatID, "Send USDC amount (e.g. <code>50</code> or <code>50 spot</code>).", nil, nil, nil, "")
			return
		}
		amt, err := parsePositiveNum(f[1])
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Invalid amount.", nil, nil, nil, "")
			return
		}
		realm := "LIGHTER_EVM"
		if len(f) >= 3 && strings.EqualFold(f[2], "core") {
			realm = "LIGHTER_CORE"
		}
		txh, err := b.eng.WithdrawUSDC(w.Address, f[0], realm, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("<b>Transfer Complete</b>\nTo: %s\nAmount: <b>%s</b> (%s)\nTX: <code>%s</code>",
				copyAddrHTML(f[0]), fmtMoney(amt), realm, shortAddress(txh)),
			nil, [][]tgButton{{{Text: "Back", CallbackData: "h"}}}, nil, "")

	case inBuyPresets:
		var vals []float64
		for _, tok := range strings.Fields(text) {
			if v, err := parsePositiveNum(tok); err == nil && len(vals) < 2 {
				vals = append(vals, math.Round(v))
			}
		}
		if len(vals) == 0 {
			_, _ = b.tg.sendRich(ctx, chatID, "Provide 1–2 positive USDC amounts.", nil, nil, nil, "")
			return
		}
		if len(vals) == 1 {
			vals = append(vals, vals[0]*5)
		}
		u.BuyPresets = vals
		_ = b.eng.UpdateTgUserSettings(u)
		body, kb := b.renderSettings(u)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inSellPresets:
		var vals []int
		for _, tok := range strings.Fields(text) {
			if v, err := strconv.Atoi(strings.TrimSuffix(tok, "%")); err == nil && v >= 1 && v <= 100 && len(vals) < 2 {
				vals = append(vals, v)
			}
		}
		if len(vals) == 0 {
			_, _ = b.tg.sendRich(ctx, chatID, "Provide 1–2 percentages between 1 and 100.", nil, nil, nil, "")
			return
		}
		if len(vals) == 1 {
			vals = append(vals, 100)
		}
		u.SellPresets = vals
		_ = b.eng.UpdateTgUserSettings(u)
		body, kb := b.renderSettings(u)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inLaunchNameSym:
		if sess.Draft == nil {
			return
		}
		name, sym := parseNameAndSymbol(text)
		if len(name) < 2 || len(sym) < 2 {
			_, _ = b.tg.sendRich(ctx, chatID, "Send <code>Name / TICKER</code> (e.g. <code>Turbo Gold / TGOLD</code>):", nil, nil, nil, "")
			b.setSession(u.TelegramID, sess)
			return
		}
		sess.Draft.Name = name
		sess.Draft.Symbol = sym
		sess.Kind = ""
		b.setSession(u.TelegramID, sess)
		body, kb := b.renderLaunchBuyStep(sess.Draft)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inCoreCustomOrder:
		amt, err := parsePositiveNum(text)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive USDC amount.", nil, nil, nil, "")
			return
		}
		p := strings.Split(sess.Extra, ":")
		if len(p) < 5 {
			return
		}
		mid, _ := strconv.Atoi(p[0])
		kind := "PERP"
		if p[1] == "S" {
			kind = "SPOT"
		}
		side := p[2]
		lev, _ := strconv.Atoi(p[3])
		tf := p[4]
		rec, err := b.eng.PlaceCoreOrder(ctx, CoreOrderInput{
			Address:          w.Address,
			MarketID:         mid,
			MarketKind:       kind,
			Side:             side,
			OrderType:        "MARKET",
			AmountUsd:        amt,
			Leverage:         float64(lev),
			CallerTelegramID: u.TelegramID,
		})
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Back", CallbackData: fmt.Sprintf("cm:%d:%s:%d", mid, tf, lev)}}}, nil, "")
			return
		}
		note := fmt.Sprintf("%s <b>%s %s</b> %s @ <b>%s</b> (<code>%s</code>)",
			emojiTag(emojiConfirm), rec.Side, htmlEsc(rec.Symbol), fmtWholeMoney(rec.NotionalUsd), fmtPriceShort(rec.Price), rec.ExecutionMode)
		b.sendCoreTradeCard(ctx, chatID, 0, u, w, mid, tf, lev, note, false)

	case inCoreCustomSell:
		pct, err := parsePositiveNum(text)
		if err != nil || pct > 100 {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a percentage between 1 and 100.", nil, nil, nil, "")
			return
		}
		p := strings.Split(sess.Extra, ":")
		if len(p) < 3 {
			return
		}
		mid, _ := strconv.Atoi(p[0])
		kind := "PERP"
		if p[1] == "S" {
			kind = "SPOT"
		}
		tf := p[2]
		rec, err := b.eng.CloseCorePositionForUser(ctx, u.TelegramID, w.Address, mid, kind, pct)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Back", CallbackData: fmt.Sprintf("cm:%d:%s:5", mid, tf)}}}, nil, "")
			return
		}
		note := fmt.Sprintf("%s Closed %.0f%% <b>%s</b> (%s @ <b>%s</b>)",
			emojiTag(emojiConfirm), pct, htmlEsc(rec.Symbol), fmtWholeMoney(rec.NotionalUsd), fmtPriceShort(rec.Price))
		b.sendCoreTradeCard(ctx, chatID, 0, u, w, mid, tf, 5, note, false)

	case inCoreRouteCustom:
		amt, err := parsePositiveNum(text)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive USDC amount.", nil, nil, nil, "")
			return
		}
		fromR, toR := "PERPS", "SPOT"
		if sess.Extra == "SP" {
			fromR, toR = "SPOT", "PERPS"
		}
		res, err := b.eng.TransferCoreRouteForUser(ctx, u.TelegramID, w.Address, fromR, toR, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Back", CallbackData: "br"}}}, nil, "")
			return
		}
		body, kb := b.renderBridge(ctx, w, fmt.Sprintf("Moved %s %s → %s (%s)", fmtMoney(res.AmountUsdc), fromR, toR, res.ExecutionMode))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inCoreLeverage:
		lvFloat, err := parsePositiveNum(strings.TrimRight(strings.TrimSpace(text), "xX"))
		if err != nil || lvFloat < 1 {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a valid leverage number (e.g. <code>10</code>).", nil, nil, nil, "")
			return
		}
		p := strings.Split(sess.Extra, ":")
		if len(p) < 2 {
			return
		}
		mid, _ := strconv.Atoi(p[0])
		tf := p[1]
		perp := b.lighter.FindPerpByID(mid)
		if perp == nil {
			return
		}
		applied := b.eng.SetUserPerpLeverage(u.TelegramID, perp.MarketID, int(math.Round(lvFloat)), perp.MaxLeverage)
		note := fmt.Sprintf("%s Leverage set to <b>%dX</b>", emojiTag(emojiConfirm), applied)
		b.renderCoreCardDirect(ctx, chatID, 0, u, w, perp.MarketID, tf, note, false, true)

	case inCoreSearch:
		if !b.trySendCoreChart(ctx, chatID, 0, u, w, text, "15m", false) {
			_, _ = b.tg.sendRich(ctx, chatID,
				fmt.Sprintf("Market <code>%s</code> not found. Try <code>BTC</code>, <code>ETH</code>, <code>SOL</code>, <code>LIT/USDC</code>, or <code>XAU</code>.", htmlEsc(text)),
				nil, [][]tgButton{{
					{Text: "Perps", CallbackData: "pr:ALL:0"},
					{Text: "Spot", CallbackData: "pr:SPOT:0"},
					{Text: "Close", CallbackData: "del"},
				}}, nil, "")
		}

	case inLaunchCustomBuy:
		if sess.Draft == nil {
			return
		}
		amt, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(text), "$"), 64)
		if err != nil || amt < 0 || math.IsNaN(amt) {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a non-negative USDC amount.", nil, nil, nil, "")
			b.setSession(u.TelegramID, sess)
			return
		}
		sess.Draft.InitialBuy = amt
		sess.Kind = ""
		b.setSession(u.TelegramID, sess)
		body, kb := b.renderLaunchConfirm(sess.Draft)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
	}
}

// --- TOKEN LAUNCH WIZARD ---

func (b *Bot) renderLaunchModeStep() (string, [][]tgButton) {
	lines := []string{
		"<b>Launch Studio</b>",
		"",
		"Select launch architecture:",
		"<b>├</b> <b>Perp-Backed (EVM)</b> — 80% of fees fund 24h Lighter Core perp cycles &amp; 0% Buyback &amp; Burn",
		"<b>├</b> <b>Spot Rewards (EVM)</b> — 80% of fees drop hourly to holders in XAUT / LIT / ETH / USDC",
		"<b>└</b> <b>Lighter Core Ticker</b> — native spot ticker staged for Lighter Core",
	}
	kb := [][]tgButton{
		{{Text: "Perp-Backed (EVM)", Style: "primary", CallbackData: "lm:P"}},
		{{Text: "Spot Rewards (EVM)", Style: "primary", CallbackData: "lm:R"}},
		{{Text: "Lighter Core Ticker", Style: "primary", CallbackData: "lm:C"}},
		{{Text: "Back", CallbackData: "h"}, {Text: "Close", CallbackData: "del"}},
	}
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) handleLaunchCallback(ctx context.Context, cb *tgCallbackQuery, u *TgUser, w *TgWallet, parts []string) {
	chatID := cb.Message.Chat.ID
	msgID := cb.Message.MessageID

	switch parts[0] {
	case "lz":
		b.clearSession(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLaunchModeStep()
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "lm":
		if len(parts) < 2 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		switch parts[1] {
		case "P":
			d := &launchDraft{Mode: "EVM_PERP_BACKED", Direction: "LONG", Leverage: 5}
			b.setSession(u.TelegramID, &userSession{Draft: d})
			perps := b.lighter.GetPerps()
			limit := minInt(8, len(perps))
			var kb [][]tgButton
			for i := 0; i < limit; i += 2 {
				row := []tgButton{{
					Text:         fmt.Sprintf("%s (%s)", perps[i].Symbol, fmtPriceShort(perps[i].MarkPrice)),
					CallbackData: fmt.Sprintf("lp:%d", i),
				}}
				if i+1 < limit {
					row = append(row, tgButton{
						Text:         fmt.Sprintf("%s (%s)", perps[i+1].Symbol, fmtPriceShort(perps[i+1].MarkPrice)),
						CallbackData: fmt.Sprintf("lp:%d", i+1),
					})
				}
				kb = append(kb, row)
			}
			kb = append(kb, []tgButton{{Text: "Back", CallbackData: "lz"}})
			b.renderTo(ctx, chatID, msgID, "<b>Step 1/4 · Backing Perp Market</b>\n\nChoose a live Lighter Core perp market:", kb)

		case "R":
			d := &launchDraft{Mode: "EVM_CLASSIC_REWARDS", RewardVenue: "LIGHTER_EVM", RewardSymbol: "USDC"}
			b.setSession(u.TelegramID, &userSession{Draft: d})
			spots := b.lighter.GetSpots()
			limit := minInt(6, len(spots))
			var kb [][]tgButton
			kb = append(kb, []tgButton{{Text: "USDC (EVM)", CallbackData: "lp:-1"}})
			for i := 0; i < limit; i += 2 {
				row := []tgButton{{
					Text:         fmt.Sprintf("%s (%s)", spots[i].BaseSymbol, fmtPriceShort(spots[i].LastTradePrice)),
					CallbackData: fmt.Sprintf("lp:%d", i),
				}}
				if i+1 < limit {
					row = append(row, tgButton{
						Text:         fmt.Sprintf("%s (%s)", spots[i+1].BaseSymbol, fmtPriceShort(spots[i+1].LastTradePrice)),
						CallbackData: fmt.Sprintf("lp:%d", i+1),
					})
				}
				kb = append(kb, row)
			}
			kb = append(kb, []tgButton{{Text: "Back", CallbackData: "lz"}})
			b.renderTo(ctx, chatID, msgID, "<b>Step 1/3 · Hourly Reward Asset</b>\n\nChoose the token distributed to holders:", kb)

		case "C":
			d := &launchDraft{Mode: "CORE_TICKER_LAUNCH"}
			b.setSession(u.TelegramID, &userSession{Kind: inLaunchNameSym, Draft: d})
			b.renderTo(ctx, chatID, msgID,
				"<b>Step 1/2 · Name &amp; Ticker</b>\n\nSend <code>Name / TICKER</code> (e.g. <code>Lighter Alpha / LALPHA</code>):",
				[][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "lz"}}})
		}

	case "lp":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil || len(parts) < 2 {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		idx, _ := strconv.Atoi(parts[1])
		b.tg.answerCallback(ctx, cb.ID, "", false)

		if sess.Draft.Mode == "EVM_PERP_BACKED" {
			perps := b.lighter.GetPerps()
			if idx < 0 || idx >= len(perps) {
				return
			}
			p := perps[idx]
			mid := p.MarketID
			sess.Draft.PerpMarketID = &mid
			sess.Draft.PerpSymbol = p.Symbol
			b.setSession(u.TelegramID, sess)

			maxL := p.MaxLeverage
			kb := [][]tgButton{
				{
					{Text: "LONG 3x", Style: "success", CallbackData: "ld:LONG:3"},
					{Text: "LONG 5x", Style: "success", CallbackData: "ld:LONG:5"},
					{Text: fmt.Sprintf("LONG %dx", minInt(10, maxL)), Style: "success", CallbackData: fmt.Sprintf("ld:LONG:%d", minInt(10, maxL))},
				},
				{
					{Text: "SHORT 3x", Style: "danger", CallbackData: "ld:SHORT:3"},
					{Text: "SHORT 5x", Style: "danger", CallbackData: "ld:SHORT:5"},
					{Text: fmt.Sprintf("SHORT %dx", minInt(10, maxL)), Style: "danger", CallbackData: fmt.Sprintf("ld:SHORT:%d", minInt(10, maxL))},
				},
				{{Text: "Back", CallbackData: "lm:P"}},
			}
			b.renderTo(ctx, chatID, msgID,
				fmt.Sprintf("<b>Step 2/4 · %s Direction &amp; Leverage</b> (Mark %s, max %dx)", p.Symbol, fmtPriceShort(p.MarkPrice), maxL),
				kb)
			return
		}

		if idx >= 0 {
			spots := b.lighter.GetSpots()
			if idx < len(spots) {
				mid := spots[idx].MarketID
				sess.Draft.RewardSpotID = &mid
				sess.Draft.RewardSymbol = spots[idx].BaseSymbol
			}
		} else {
			sess.Draft.RewardSpotID = nil
			sess.Draft.RewardSymbol = "USDC"
		}
		sess.Kind = inLaunchNameSym
		b.setSession(u.TelegramID, sess)
		b.renderTo(ctx, chatID, msgID,
			fmt.Sprintf("<b>Step 2/3 · Name &amp; Ticker</b> (Reward: %s)\n\nSend <code>Name / TICKER</code> (e.g. <code>Gold Yield / GYLD</code>):", htmlEsc(sess.Draft.RewardSymbol)),
			[][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "lz"}}})

	case "ld":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil || len(parts) < 3 {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		sess.Draft.Direction = parts[1]
		sess.Draft.Leverage, _ = strconv.ParseFloat(parts[2], 64)
		sess.Kind = inLaunchNameSym
		b.setSession(u.TelegramID, sess)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.renderTo(ctx, chatID, msgID,
			fmt.Sprintf("<b>Step 3/4 · Name &amp; Ticker</b> (%s %.0fx %s)\n\nSend <code>Name / TICKER</code> (e.g. <code>%s Turbo / %s%.0fX</code>):",
				sess.Draft.Direction, sess.Draft.Leverage, sess.Draft.PerpSymbol, sess.Draft.PerpSymbol, sess.Draft.PerpSymbol, sess.Draft.Leverage),
			[][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "lz"}}})

	case "lb":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil || len(parts) < 2 {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		if parts[1] == "X" {
			sess.Kind = inLaunchCustomBuy
			b.setSession(u.TelegramID, sess)
			b.renderTo(ctx, chatID, msgID, "Enter initial Dev Buy in USDC (e.g. <code>500</code> or <code>0</code>):",
				[][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "lz"}}})
			return
		}
		sess.Draft.InitialBuy, _ = strconv.ParseFloat(parts[1], 64)
		b.setSession(u.TelegramID, sess)
		body, kb := b.renderLaunchConfirm(sess.Draft)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "lgo":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		dr := sess.Draft
		b.clearSession(u.TelegramID)

		desc := fmt.Sprintf("Launched via @%s on LightFun.", b.botUsername)
		if dr.Mode == "EVM_PERP_BACKED" {
			desc = fmt.Sprintf("Isolated %.0fx %s %s perp-backed launch. 80%% of 1%% fees fund 24h Buyback & Burn cycles.", dr.Leverage, dr.Direction, dr.PerpSymbol)
		} else if dr.Mode == "EVM_CLASSIC_REWARDS" {
			desc = fmt.Sprintf("Hourly %s holder rewards funded by 80%% of 1%% USDC trading fees.", dr.RewardSymbol)
		} else {
			desc = fmt.Sprintf("Lighter Core native spot ticker launch (%s/USDC).", dr.Symbol)
		}

		detail, err := b.eng.CreateLaunch(CreateLaunchInput{
			Mode:                 dr.Mode,
			Name:                 dr.Name,
			Symbol:               dr.Symbol,
			Description:          desc,
			CreatorAddress:       w.Address,
			InitialBuyUsdc:       dr.InitialBuy,
			GraduationTargetUsdc: 50000,
			PerpMarketID:         dr.PerpMarketID,
			PerpDirection:        dr.Direction,
			PerpLeverage:         dr.Leverage,
			RewardSpotMarketID:   dr.RewardSpotID,
			RewardSymbol:         dr.RewardSymbol,
			RewardVenue:          dr.RewardVenue,
			CallerTelegramID:     u.TelegramID,
		})
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Launched $"+detail.Symbol, false)
		b.sendTokenCard(ctx, chatID, msgID, u, w, detail.ID, "5m", emojiTag(emojiConfirm)+" <b>Token deployed on LightFun</b>")
	}
}

func (b *Bot) renderLaunchBuyStep(dr *launchDraft) (string, [][]tgButton) {
	text := fmt.Sprintf("<b>Initial Dev Buy · %s (%s)</b>\n\nSelect initial USDC buy on bonding curve:",
		htmlEsc(dr.Symbol), htmlEsc(dr.Name))
	kb := [][]tgButton{
		{
			{Text: "$0", CallbackData: "lb:0"},
			{Text: "$250", Style: "success", CallbackData: "lb:250"},
			{Text: "$500", Style: "success", CallbackData: "lb:500"},
			{Text: "Custom", CallbackData: "lb:X"},
		},
		{{Text: "Cancel", Style: "danger", CallbackData: "lz"}},
	}
	return text, kb
}

func (b *Bot) renderLaunchConfirm(dr *launchDraft) (string, [][]tgButton) {
	rows := []string{
		fmt.Sprintf("Token: <b>%s ($%s)</b>", htmlEsc(dr.Name), htmlEsc(dr.Symbol)),
		fmt.Sprintf("Mode: <b>%s</b>", modeDisplayLabel(dr.Mode)),
	}
	switch dr.Mode {
	case "EVM_PERP_BACKED":
		rows = append(rows, fmt.Sprintf("Strategy: <b>%s %.0fx %s</b>", dr.Direction, dr.Leverage, dr.PerpSymbol))
	case "EVM_CLASSIC_REWARDS":
		rows = append(rows, fmt.Sprintf("Reward: <b>%s</b> (%s)", dr.RewardSymbol, dr.RewardVenue))
	case "CORE_TICKER_LAUNCH":
		rows = append(rows, fmt.Sprintf("Spot Pair: <b>%s/USDC</b>", dr.Symbol))
	}
	creationFee := b.cfg.LaunchCreationFeeUSDC
	totalSend := creationFee + dr.InitialBuy
	rows = append(rows,
		fmt.Sprintf("Vault Creation Fee: <b>%s</b> · Dev Buy: <b>%s</b>", fmtMoney(creationFee), fmtMoney(dr.InitialBuy)),
		fmt.Sprintf("Total (1 Transfer): <b>%s USDC</b> · Target: <b>$50K</b>", fmtMoney(totalSend)),
	)

	lines := append([]string{"<b>Confirm Token Launch</b>", ""}, treeRows(rows)...)
	kb := [][]tgButton{
		{
			{Text: "Launch $" + dr.Symbol, Style: "primary", CallbackData: "lgo"},
			{Text: "Cancel", Style: "danger", CallbackData: "lz"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

func parsePositiveNum(s string) (float64, error) {
	clean := strings.TrimSpace(s)
	clean = strings.TrimPrefix(clean, "$")
	clean = strings.TrimSuffix(clean, "%")
	clean = strings.ReplaceAll(clean, ",", "")
	mult := 1.0
	up := strings.ToUpper(clean)
	if strings.HasSuffix(up, "K") {
		mult = 1_000
		clean = clean[:len(clean)-1]
	} else if strings.HasSuffix(up, "M") {
		mult = 1_000_000
		clean = clean[:len(clean)-1]
	}
	v, err := strconv.ParseFloat(clean, 64)
	if err != nil || v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("invalid number")
	}
	return v * mult, nil
}

func parseNameAndSymbol(s string) (string, string) {
	if parts := strings.SplitN(s, "/", 2); len(parts) == 2 {
		return strings.TrimSpace(parts[0]), cleanTicker(parts[1], 12)
	}
	fields := strings.Fields(s)
	if len(fields) >= 2 {
		sym := cleanTicker(fields[len(fields)-1], 12)
		name := strings.TrimSpace(strings.Join(fields[:len(fields)-1], " "))
		return name, sym
	}
	t := cleanTicker(s, 12)
	return strings.TrimSpace(s), t
}
