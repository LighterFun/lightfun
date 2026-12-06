package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (b *Bot) handlePendingInput(ctx context.Context, chatID int64, msg *tgMessage, u *TgUser, w *TgWallet, sess *userSession, text string) {
	userMsgID := int64(0)
	if msg != nil {
		userMsgID = msg.MessageID
	}
	b.clearSession(u.TelegramID)
	if sess.PromptMsg > 0 {
		b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
		sess.PromptMsg = 0
	}

	switch sess.Kind {
	case inCustomBuy:
		amt, err := parsePositiveNum(text)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive USDC amount.", nil, nil, nil, "")
			return
		}
		b.execBuyAndRender(ctx, "", chatID, sess.CardMsg, u, w, sess.LaunchID, amt)

	case inCustomSellPct:
		pct, err := parsePositiveNum(text)
		if err != nil || pct > 100 {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a percentage between 1 and 100.", nil, nil, nil, "")
			return
		}
		b.execSellPctAndRender(ctx, "", chatID, sess.CardMsg, u, w, sess.LaunchID, pct)

	case inCustomBridge:
		amt, err := parsePositiveNum(text)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a valid USDC amount.", nil, nil, nil, "")
			return
		}
		dirCode := sess.Extra
		walletID := ""
		if p := strings.SplitN(sess.Extra, ":", 2); len(p) == 2 {
			dirCode = p[0]
			walletID = p[1]
		}
		target := b.findUserWalletByID(u, w, walletID)
		fromR, toR := "LIGHTER_CORE", "LIGHTER_EVM"
		if dirCode == "EC" {
			fromR, toR = "LIGHTER_EVM", "LIGHTER_CORE"
		}
		bt, err := b.eng.BridgeUSDCForUser(u.TelegramID, target.Address, fromR, toR, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Back", CallbackData: "wbr:" + target.ID}}}, nil, "")
			return
		}
		body, kb := b.renderBridgeMenu(ctx, target, "wm:"+target.ID, "wbr:"+target.ID, fmt.Sprintf("Transferred %s (%s)", fmtMoney(bt.AmountUsdc), shortAddress(bt.TxHash)))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inImportKey:
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		nw, err := b.eng.ImportTgWallet(u.TelegramID, text, "")
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")
			return
		}
		if u.ActiveWalletID == "" {
			u.ActiveWalletID = nw.ID
		}
		body, kb := b.renderWallets(ctx, u, fmt.Sprintf(`Imported "%s" (%s)`, nw.Label, shortAddress(nw.Address)))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inLinkWebAddr:
		nw, err := b.eng.LinkWebAddressWallet(u.TelegramID, text, "Web")
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")
			return
		}
		u.ActiveWalletID = nw.ID
		body, kb := b.renderWallets(ctx, u, fmt.Sprintf(`Linked "%s" (%s)`, nw.Label, shortAddress(nw.Address)))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inSendRoute:
		walletID, fromCode := sess.Extra, "P"
		if p := strings.SplitN(sess.Extra, ":", 2); len(p) == 2 {
			walletID = p[0]
			fromCode = strings.ToUpper(p[1])
		}
		target := b.findUserWalletByID(u, w, walletID)
		if target == nil {
			return
		}
		amt, err := parsePositiveNum(strings.TrimPrefix(strings.TrimSpace(text), "$"))
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive USDC amount (e.g. <code>50</code>).",
				nil, [][]tgButton{{{Text: "Back", CallbackData: "wsr:" + target.ID + ":" + fromCode}}}, nil, "")
			return
		}
		fromRoute, toRoute, dirLabel := "PERPS", "SPOT", "Perps → Spot"
		if fromCode == "S" {
			fromRoute, toRoute, dirLabel = "SPOT", "PERPS", "Spot → Perps"
		}
		res, err := b.eng.TransferCoreRouteForUser(ctx, u.TelegramID, target.Address, fromRoute, toRoute, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()),
				nil, [][]tgButton{{{Text: "Back", CallbackData: "wsr:" + target.ID + ":" + fromCode}}}, nil, "")
			return
		}
		body, kb, _ := b.renderWalletSendRoute(ctx, u, target, fromCode,
			fmt.Sprintf("Transferred %s (%s · TX %s)", fmtMoney(res.AmountUsdc), dirLabel, shortAddress(res.TxHash)))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inWalletSendPreset:
		p := strings.SplitN(sess.Extra, ":", 3)
		if len(p) < 3 {
			return
		}
		src := b.findUserWalletByID(u, w, p[0])
		dst := b.findUserWalletByID(u, w, p[2])
		if src == nil || dst == nil {
			return
		}
		fromCode := strings.ToUpper(p[1])
		route := "PERPS"
		if fromCode == "S" {
			route = "SPOT"
		}
		amt, err := parsePositiveNum(strings.TrimPrefix(strings.TrimSpace(text), "$"))
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive USDC amount (e.g. <code>50</code>).",
				nil, [][]tgButton{{{Text: "Back", CallbackData: "wsa:" + src.ID + ":" + fromCode}}}, nil, "")
			return
		}
		txh, mode, err := b.eng.SendCoreUSDCForUser(ctx, u.TelegramID, src.Address, dst.Address, route, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()),
				nil, [][]tgButton{{{Text: "Back", CallbackData: "wsa:" + src.ID + ":" + fromCode}}}, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("%s <b>USDC Sent</b>\nFrom: \"%s\" (%s)\nTo: \"%s\" (%s)\nAmount: <b>%s</b> (%s · %s)\nTX: <code>%s</code>",
				emojiTag(emojiConfirm), htmlEsc(src.Label), copyAddrHTML(src.Address), htmlEsc(dst.Label), copyAddrHTML(dst.Address),
				fmtMoney(amt), route, mode, shortAddress(txh)),
			nil, [][]tgButton{{{Text: "Wallet", CallbackData: "wm:" + src.ID}, {Text: "Close", CallbackData: "del"}}}, nil, "")

	case inWalletSend:
		walletID, fromCode := sess.Extra, "P"
		if p := strings.SplitN(sess.Extra, ":", 2); len(p) == 2 {
			walletID = p[0]
			fromCode = strings.ToUpper(p[1])
		}
		target := b.findUserWalletByID(u, w, walletID)
		f := strings.Fields(text)
		if len(f) < 2 || !evmAddrRe.MatchString(f[0]) {
			_, _ = b.tg.sendRich(ctx, chatID,
				"Send recipient address and USDC amount (e.g. <code>0xRecipient 50</code>).",
				nil, [][]tgButton{{{Text: "Back", CallbackData: "wsa:" + target.ID + ":" + fromCode}}}, nil, "")
			return
		}
		amt, err := parsePositiveNum(strings.TrimPrefix(f[1], "$"))
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive USDC amount.",
				nil, [][]tgButton{{{Text: "Back", CallbackData: "wsa:" + target.ID + ":" + fromCode}}}, nil, "")
			return
		}
		route := "PERPS"
		if fromCode == "S" {
			route = "SPOT"
		}
		if len(f) >= 3 {
			if strings.EqualFold(f[2], "spot") {
				route = "SPOT"
			} else if strings.EqualFold(f[2], "perps") {
				route = "PERPS"
			}
		}
		txh, mode, err := b.eng.SendCoreUSDCForUser(ctx, u.TelegramID, target.Address, f[0], route, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()),
				nil, [][]tgButton{{{Text: "Back", CallbackData: "wsa:" + target.ID + ":" + fromCode}}}, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("%s <b>USDC Sent</b>\nFrom: %s\nTo: %s\nAmount: <b>%s</b> (%s · %s)\nTX: <code>%s</code>",
				emojiTag(emojiConfirm), copyAddrHTML(target.Address), copyAddrHTML(f[0]), fmtMoney(amt), route, mode, shortAddress(txh)),
			nil, [][]tgButton{{{Text: "Wallet", CallbackData: "wm:" + target.ID}, {Text: "Close", CallbackData: "del"}}}, nil, "")

	case inWithdraw:
		defaultRoute := "PERPS"
		walletID := ""
		if p := strings.SplitN(sess.Extra, ":", 2); len(p) == 2 {
			if strings.EqualFold(p[0], "SPOT") {
				defaultRoute = "SPOT"
			}
			walletID = p[1]
		}
		target := b.findUserWalletByID(u, w, walletID)
		f := strings.Fields(text)
		if len(f) == 0 {
			_, _ = b.tg.sendRich(ctx, chatID, "Send USDC amount (e.g. <code>50</code> or <code>50 spot</code>).", nil, nil, nil, "")
			return
		}
		// Primary live flow: Withdraw Lighter Core L2 USDC -> user's Ethereum L1 address
		if amt, err := parsePositiveNum(f[0]); err == nil {
			route := defaultRoute
			if len(f) >= 2 && strings.EqualFold(f[1], "spot") {
				route = "SPOT"
			} else if len(f) >= 2 && strings.EqualFold(f[1], "perps") {
				route = "PERPS"
			}
			txh, mode, err := b.eng.WithdrawCoreToL1ForUser(ctx, u.TelegramID, target.Address, route, amt)
			if err != nil {
				_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Bridge", CallbackData: "wbr:" + target.ID}}}, nil, "")
				return
			}
			_, _ = b.tg.sendRich(ctx, chatID,
				fmt.Sprintf("%s <b>L1 Withdraw Submitted</b>\nTo L1: %s\nAmount: <b>%s</b> (%s · %s)\nTX: <code>%s</code>",
					emojiTag(emojiConfirm), copyAddrHTML(target.Address), fmtMoney(amt), route, mode, shortAddress(txh)),
				nil, [][]tgButton{{{Text: "Wallet", CallbackData: "wm:" + target.ID}, {Text: "Bridge", CallbackData: "wbr:" + target.ID}}}, nil, "")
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
		txh, err := b.eng.WithdrawUSDC(target.Address, f[0], realm, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("<b>Transfer Complete</b>\nTo: %s\nAmount: <b>%s</b> (%s)\nTX: <code>%s</code>",
				copyAddrHTML(f[0]), fmtMoney(amt), realm, shortAddress(txh)),
			nil, [][]tgButton{{{Text: "Wallet", CallbackData: "wm:" + target.ID}, {Text: "Close", CallbackData: "del"}}}, nil, "")

	case inBuyPresets:
		var vals []float64
		for _, tok := range strings.Fields(text) {
			clean := strings.TrimPrefix(strings.TrimSpace(tok), "$")
			if v, err := strconv.Atoi(clean); err == nil && v > 0 && len(vals) < 2 {
				vals = append(vals, float64(v))
			}
		}
		if len(vals) == 0 {
			_, _ = b.tg.sendRich(ctx, chatID, "Provide 1–2 whole positive USDC amounts (e.g. <code>50 250</code>).", nil, nil, nil, "")
			return
		}
		if len(vals) == 1 {
			vals = append(vals, vals[0]*5)
		}
		u.BuyPresets = vals
		_ = b.eng.UpdateTgUserSettings(u)
		body, kb := b.renderSettings(u, fmt.Sprintf("Buy Presets set to $%.0f / $%.0f", vals[0], vals[1]))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inBuyPresetSlot:
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		scope, slot := "core", "L"
		if p := strings.SplitN(sess.Extra, ":", 2); len(p) == 2 {
			scope = normalizeSettingsScopeName(p[0])
			slot = p[1]
		} else if sess.Extra == "L" || sess.Extra == "R" {
			slot = sess.Extra
		}
		clean := strings.TrimPrefix(strings.TrimSpace(text), "$")
		v, err := strconv.Atoi(clean)
		if err != nil || v <= 0 {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a whole positive USDC amount (e.g. <code>50</code>).",
				nil, [][]tgButton{{{Text: "Back", CallbackData: "st:trade:" + scope}}}, nil, "")
			return
		}
		sc := u.ScopeSettings(scope)
		slotLabel := "BUY LEFT"
		if slot == "R" {
			sc.BuyRight = float64(v)
			slotLabel = "BUY RIGHT"
		} else {
			sc.BuyLeft = float64(v)
		}
		_ = b.eng.UpdateTgUserSettings(u)
		body, kb := b.renderSettingsTrade(ctx, u, w, scope, fmt.Sprintf("%s set to %d USDC", slotLabel, v))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inSellPresetSlot:
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		scope, slot := "core", "L"
		if p := strings.SplitN(sess.Extra, ":", 2); len(p) == 2 {
			scope = normalizeSettingsScopeName(p[0])
			slot = p[1]
		} else if sess.Extra == "L" || sess.Extra == "R" {
			slot = sess.Extra
		}
		clean := strings.TrimSuffix(strings.TrimSpace(text), "%")
		v, err := strconv.Atoi(clean)
		if err != nil || v < 1 || v > 100 {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a whole percent between <code>1</code> and <code>100</code> (e.g. <code>50</code>).",
				nil, [][]tgButton{{{Text: "Back", CallbackData: "st:trade:" + scope}}}, nil, "")
			return
		}
		sc := u.ScopeSettings(scope)
		slotLabel := "SELL LEFT"
		if slot == "R" {
			sc.SellRight = v
			slotLabel = "SELL RIGHT"
		} else {
			sc.SellLeft = v
		}
		_ = b.eng.UpdateTgUserSettings(u)
		body, kb := b.renderSettingsTrade(ctx, u, w, scope, fmt.Sprintf("%s set to %d%%", slotLabel, v))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inCustomSlippage:
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		scope := normalizeSettingsScopeName(sess.Extra)
		clean := strings.TrimSuffix(strings.TrimSpace(text), "%")
		pct, err := strconv.Atoi(clean)
		if err != nil || pct < 1 || pct > 50 {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a whole number between <code>1</code> and <code>50</code> (e.g. <code>10</code>).",
				nil, [][]tgButton{{{Text: "Back", CallbackData: "st:trade:" + scope}}}, nil, "")
			return
		}
		sc := u.ScopeSettings(scope)
		sc.SlippageBps = pct * 100
		_ = b.eng.UpdateTgUserSettings(u)
		body, kb := b.renderSettingsTrade(ctx, u, w, scope, fmt.Sprintf("Max Slippage set to %d%%", pct))
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case inLaunchCustomLev:
		if sess.Draft == nil {
			return
		}
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		maxL := sess.Draft.PerpMaxLeverage
		if maxL <= 0 {
			maxL = 50
		}
		clean := strings.TrimRight(strings.TrimSpace(text), "xX")
		lv, err := strconv.Atoi(clean)
		if err != nil || lv < 1 || lv > maxL {
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf("Enter a whole leverage number between <code>1</code> and <code>%d</code> (e.g. <code>10</code>):", maxL))
			sess.Kind = inLaunchCustomLev
			sess.PromptMsg = pID
			b.setSession(u.TelegramID, sess)
			return
		}
		sess.Draft.Leverage = float64(lv)
		if sess.Draft.InitialBuy < MinLaunchInitialBuyUSDC {
			sess.Draft.InitialBuy = MinLaunchInitialBuyUSDC
		}
		sess.Kind = ""
		b.setSession(u.TelegramID, sess)
		b.editOrSendLaunchPanel(ctx, chatID, sess.Draft, "")

	case inLaunchField:
		if sess.Draft == nil {
			return
		}
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		dr := sess.Draft
		ok, note := b.applyLaunchFieldInput(ctx, dr, msg, text)
		if !ok {
			b.editOrSendLaunchPanel(ctx, chatID, dr, "")
			pID, _ := b.tg.sendForceReply(ctx, chatID, note)
			sess.Kind = inLaunchField
			sess.PromptMsg = pID
			b.setSession(u.TelegramID, sess)
			return
		}
		dr.AwaitingField = ""
		sess.Kind = ""
		b.editOrSendLaunchPanel(ctx, chatID, dr, note)
		b.setSession(u.TelegramID, sess)

	case inLaunchNameSym:
		if sess.Draft == nil {
			return
		}
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		sym, name := parseTickerAndName(text)
		if len(name) < 2 || len(sym) < 2 {
			pID, _ := b.tg.sendForceReply(ctx, chatID, "Send <code>$TICKER / Name</code> (e.g. <code>$BTC5X / BTC Turbo</code>):")
			sess.Kind = inLaunchNameSym
			sess.PromptMsg = pID
			b.setSession(u.TelegramID, sess)
			return
		}
		sess.Draft.Symbol = sym
		sess.Draft.Name = name
		if sess.Draft.InitialBuy < MinLaunchInitialBuyUSDC {
			sess.Draft.InitialBuy = MinLaunchInitialBuyUSDC
		}
		sess.Kind = ""
		b.editOrSendLaunchPanel(ctx, chatID, sess.Draft, "Updated")
		b.setSession(u.TelegramID, sess)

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
			MaxSlippageBps:   u.ScopeSettings("core").SlippageBps,
			CallerTelegramID: u.TelegramID,
		})
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Back", CallbackData: fmt.Sprintf("cm:%d:%s:%d", mid, tf, lev)}}}, nil, "")
			return
		}
		if kind == "PERP" {
			b.sendTradeConfirmation(ctx, chatID, formatPerpOpenConfirm(amt, rec.Symbol, lev, rec.Side, rec.Price))
		} else {
			usdAmt := rec.NotionalUsd
			if usdAmt <= 0 {
				usdAmt = amt
			}
			b.sendTradeConfirmation(ctx, chatID, formatSpotOrLaunchTradeConfirm(rec.Side, rec.Symbol, usdAmt))
		}
		b.refreshCoreCardAfterTrade(ctx, chatID, sess.CardMsg, u, w, mid, tf)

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
		var prePos *CorePositionView
		if kind == "PERP" {
			prePos = b.eng.GetCorePositionForMarketFast(ctx, w.Address, mid, "PERP")
		}
		rec, err := b.eng.CloseCorePositionForUser(ctx, u.TelegramID, w.Address, mid, kind, pct)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Back", CallbackData: fmt.Sprintf("cm:%d:%s:5", mid, tf)}}}, nil, "")
			return
		}
		if kind == "PERP" {
			closeLev, posSide, pnlUsd, pnlPct := resolvePerpCloseMeta(prePos, rec, pct)
			b.sendTradeConfirmation(ctx, chatID, formatPerpCloseConfirm(pct, rec.Symbol, closeLev, posSide, rec.Price, pnlUsd, pnlPct))
		} else {
			b.sendTradeConfirmation(ctx, chatID, formatSpotOrLaunchTradeConfirm("SELL", rec.Symbol, rec.NotionalUsd))
		}
		b.refreshCoreCardAfterTrade(ctx, chatID, sess.CardMsg, u, w, mid, tf)

	case inCoreRouteCustom:
		amt, err := parsePositiveNum(text)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, "Enter a positive USDC amount.", nil, nil, nil, "")
			return
		}
		dirCode := sess.Extra
		walletID := ""
		if p := strings.SplitN(sess.Extra, ":", 2); len(p) == 2 {
			dirCode = p[0]
			walletID = p[1]
		}
		target := b.findUserWalletByID(u, w, walletID)
		fromR, toR := "PERPS", "SPOT"
		if dirCode == "SP" {
			fromR, toR = "SPOT", "PERPS"
		}
		res, err := b.eng.TransferCoreRouteForUser(ctx, u.TelegramID, target.Address, fromR, toR, amt)
		if err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, [][]tgButton{{{Text: "Back", CallbackData: "wbr:" + target.ID}}}, nil, "")
			return
		}
		body, kb := b.renderBridgeMenu(ctx, target, "wm:"+target.ID, "wbr:"+target.ID, fmt.Sprintf("Moved %s %s → %s", fmtMoney(res.AmountUsdc), fromR, toR))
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

	case inCoreSetTP, inCoreSetSL:
		kind := "TP"
		label := "Take Profit"
		if sess.Kind == inCoreSetSL {
			kind = "SL"
			label = "Stop Loss"
		}
		p := strings.Split(sess.Extra, ":")
		if len(p) < 2 {
			return
		}
		mid, _ := strconv.Atoi(p[0])
		tf := p[1]
		var menuMsgID int64
		if len(p) >= 3 {
			menuMsgID, _ = strconv.ParseInt(p[2], 10, 64)
		}
		perp := b.lighter.FindPerpByID(mid)
		if perp == nil {
			return
		}
		pos := b.eng.GetCorePositionForMarket(ctx, w.Address, mid, "PERP")
		if pos == nil || pos.SizeBase <= 1e-10 {
			_, _ = b.tg.sendRich(ctx, chatID, fmt.Sprintf("No open <b>%s</b> position.", htmlEsc(perp.Symbol)),
				nil, [][]tgButton{{{Text: "Back", CallbackData: fmt.Sprintf("mc:%d:%s", mid, tf)}}}, nil, "")
			return
		}

		raw := strings.TrimSpace(text)
		var targetPx float64
		if strings.HasSuffix(raw, "%") {
			pctStr := strings.TrimSpace(strings.TrimSuffix(raw, "%"))
			pctStr = strings.TrimLeft(pctStr, "+-")
			roeVal, err := parsePositiveNum(pctStr)
			if err != nil {
				_, _ = b.tg.sendRich(ctx, chatID, "Enter a valid price in USDC (e.g. <code>2.35</code>) or ROE % (e.g. <code>50%</code>).", nil, nil, nil, "")
				return
			}
			targetPx = calcCoreTpSlTargetFromRoe(pos, kind, roeVal, perp.PriceDecimals)
		} else {
			cleanPx := strings.TrimSpace(strings.TrimPrefix(raw, "$"))
			pxVal, err := parsePositiveNum(cleanPx)
			if err != nil {
				_, _ = b.tg.sendRich(ctx, chatID, "Enter a valid price in USDC (e.g. <code>2.35</code>) or ROE % (e.g. <code>50%</code>).", nil, nil, nil, "")
				return
			}
			targetPx = pxVal
		}

		var tpPx, slPx float64
		if kind == "TP" {
			tpPx = targetPx
		} else {
			slPx = targetPx
		}
		if _, err := b.eng.SetCoreTpSlForCaller(ctx, u.TelegramID, "", w.Address, mid, tpPx, slPx); err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, emojiTag(emojiCancel)+" "+htmlEsc(err.Error()),
				nil, [][]tgButton{{{Text: "Back to TP / SL", CallbackData: fmt.Sprintf("ptpsl:%d:%s", mid, tf)}}}, nil, "")
			return
		}

		b.tg.deleteMessage(ctx, chatID, userMsgID)
		usd, pct := calcCoreTpSlProjection(pos, targetPx)
		body, kb := b.renderPerpTpSlMenu(ctx, w, perp, tf, "")
		if menuMsgID > 0 {
			b.renderTo(ctx, chatID, menuMsgID, body, kb)
		} else {
			_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		}
		confirmMsg := fmt.Sprintf("%s <b>%s</b> %s set at <b>%s</b> (%s / %s)",
			emojiTag(emojiConfirm), htmlEsc(perp.Symbol), label, htmlEsc(fmtCoreCardPrice(targetPx)), htmlEsc(fmtSignedMoney(usd)), htmlEsc(fmtSignedPct(pct)))
		_, _ = b.tg.sendRich(ctx, chatID, confirmMsg, nil, [][]tgButton{{{Text: "Close", CallbackData: "del"}}}, nil, "")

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

	case inLaunchPerpSearch:
		if sess.Draft == nil {
			return
		}
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		q := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "$")))
		q = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(q, "/USDC"), "-PERP"), "-USD")
		perp := b.lighter.FindPerpBySymbol(q)
		if perp == nil {
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf("Perp market <code>%s</code> not found. Try a live ticker like <code>INJ</code>, <code>SOXS</code>, <code>BTC</code>, or <code>XAU</code>:", htmlEsc(text)))
			sess.Kind = inLaunchPerpSearch
			sess.PromptMsg = pID
			b.setSession(u.TelegramID, sess)
			return
		}
		mid := perp.MarketID
		sess.Draft.PerpMarketID = &mid
		sess.Draft.PerpSymbol = perp.Symbol
		sess.Draft.PerpMaxLeverage = perp.MaxLeverage
		sess.Kind = ""
		sess.PromptMsg = 0
		b.setSession(u.TelegramID, sess)
		body, kb := b.renderLaunchLeverageStep(sess.Draft)
		b.renderTo(ctx, chatID, sess.Draft.PanelMessageID, body, kb)

	case inLaunchSpotSearch:
		if sess.Draft == nil {
			return
		}
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		q := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "$")))
		q = strings.TrimSuffix(q, "/USDC")
		if q == "USDC" {
			sess.Draft.RewardSpotID = nil
			sess.Draft.RewardSymbol = "USDC"
		} else {
			spot := b.lighter.FindSpotByBase(q)
			if spot == nil {
				spots := b.lighter.GetSpots()
				avail := []string{"USDC"}
				for i := 0; i < minInt(8, len(spots)); i++ {
					avail = append(avail, spots[i].BaseSymbol)
				}
				pID, _ := b.tg.sendForceReply(ctx, chatID,
					fmt.Sprintf("Spot reward token <code>%s</code> not found. Live options include: <code>%s</code>",
						htmlEsc(text), htmlEsc(strings.Join(avail, ", "))))
				sess.Kind = inLaunchSpotSearch
				sess.PromptMsg = pID
				b.setSession(u.TelegramID, sess)
				return
			}
			mid := spot.MarketID
			sess.Draft.RewardSpotID = &mid
			sess.Draft.RewardSymbol = spot.BaseSymbol
		}
		if sess.Draft.InitialBuy < MinLaunchInitialBuyUSDC {
			sess.Draft.InitialBuy = MinLaunchInitialBuyUSDC
		}
		sess.Kind = ""
		sess.PromptMsg = 0
		b.setSession(u.TelegramID, sess)
		b.editOrSendLaunchPanel(ctx, chatID, sess.Draft, "")

	case inLaunchCustomBuy:
		if sess.Draft == nil {
			return
		}
		b.tg.deleteMessage(ctx, chatID, userMsgID)
		amt, err := parsePositiveNum(text)
		if err != nil || amt < MinLaunchInitialBuyUSDC {
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf("Initial USDC buy must be at least <code>$%.0f</code> (plus <code>$%.0f</code> creation fee). Example: <code>25</code>",
					MinLaunchInitialBuyUSDC, b.cfg.LaunchCreationFeeUSDC))
			sess.Kind = inLaunchCustomBuy
			sess.PromptMsg = pID
			b.setSession(u.TelegramID, sess)
			return
		}
		sess.Draft.InitialBuy = amt
		sess.Kind = ""
		b.editOrSendLaunchPanel(ctx, chatID, sess.Draft, "Updated")
		b.setSession(u.TelegramID, sess)
	}
}

// --- TOKEN LAUNCH WIZARD (Chainzy-style panel + ForceReply + required Picture) ---

func (b *Bot) renderLaunchModeStep() (string, [][]tgButton) {
	lines := []string{
		emojiTag(emojiLightFun) + " <b>Launch Studio</b>",
		"",
		"Select launch architecture (Lighter Core Mainnet):",
		"<b>├</b> <b>Perp-Backed</b> — 80% of fees fund 24h Lighter Core perp cycles &amp; 0% Buyback &amp; Burn",
		"<b>└</b> <b>Spot Rewards</b> — 80% of fees drop hourly to holders in USDC or any live Lighter Spot token",
	}
	kb := [][]tgButton{
		{{Text: "Perp-Backed", Style: "primary", CallbackData: "lm:P"}},
		{{Text: "Spot Rewards", Style: "primary", CallbackData: "lm:R"}},
		{{Text: "Back", CallbackData: "h"}, {Text: "Close", CallbackData: "del"}},
	}
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) launchPerpIconID(sym string) string {
	if b.emojis == nil {
		return ""
	}
	return b.emojis.PerpEmojiID(sym)
}

func (b *Bot) launchSpotIconID(base string) string {
	if strings.EqualFold(strings.TrimSpace(base), "USDC") {
		return emojiUSDC
	}
	if b.emojis == nil {
		return ""
	}
	if id := b.emojis.SpotEmojiID(base, "USDC"); id != "" {
		return id
	}
	return b.emojis.PerpEmojiID(base)
}

func launchIconPrefixHTML(iconID string) string {
	if iconID == "" {
		return ""
	}
	if iconID == emojiUSDC {
		return emojiTag(emojiUSDC) + " "
	}
	return customEmojiHTML(iconID, "🪙") + " "
}

func (b *Bot) renderLaunchPerpStep(page int) (string, [][]tgButton) {
	perps := b.lighter.GetPerps()
	const perPage = 10
	totalPages := maxInt(1, (len(perps)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(perps), start+perPage)

	var btns []tgButton
	for i := start; i < end; i++ {
		p := perps[i]
		btns = append(btns, tgButton{
			Text:         p.Symbol,
			IconID:       b.launchPerpIconID(p.Symbol),
			CallbackData: fmt.Sprintf("lp:P:%d", p.MarketID),
		})
	}
	kb := appendTokenButtonRows(nil, btns)
	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "Prev Page", CallbackData: fmt.Sprintf("lpp:%d", page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next Page", CallbackData: fmt.Sprintf("lpp:%d", page+1)})
		}
		kb = append(kb, nav)
	}
	kb = append(kb, []tgButton{
		{Text: "Search", CallbackData: "lps"},
		{Text: "Back", CallbackData: "lz"},
	})
	text := fmt.Sprintf("%s <b>Step 1/4 · Backing Perp Market</b>\n<code>Page %d/%d · %d live markets</code>\n\nChoose a live Lighter Core perp market or tap Search:",
		emojiTag(emojiLightFun), page+1, totalPages, len(perps))
	return text, kb
}

func (b *Bot) renderLaunchLeverageStep(dr *launchDraft) (string, [][]tgButton) {
	maxL := dr.PerpMaxLeverage
	if maxL <= 0 {
		maxL = 50
	}
	kb := [][]tgButton{
		{
			{Text: fmt.Sprintf("LONG %dx", maxL), Style: "success", CallbackData: fmt.Sprintf("ld:LONG:%d", maxL)},
			{Text: "LONG Set custom", Style: "success", CallbackData: "ldx:LONG"},
		},
		{
			{Text: fmt.Sprintf("SHORT %dx", maxL), Style: "danger", CallbackData: fmt.Sprintf("ld:SHORT:%d", maxL)},
			{Text: "SHORT Set custom", Style: "danger", CallbackData: "ldx:SHORT"},
		},
		{{Text: "Back", CallbackData: "lm:P"}},
	}
	text := fmt.Sprintf("<b>Step 2/4 · %s%s Direction &amp; Leverage</b> (max %dx)",
		launchIconPrefixHTML(b.launchPerpIconID(dr.PerpSymbol)), htmlEsc(dr.PerpSymbol), maxL)
	return text, kb
}

func (b *Bot) renderLaunchRewardStep(page int) (string, [][]tgButton) {
	spots := b.lighter.GetSpots()
	const perPage = 10
	totalPages := maxInt(1, (len(spots)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(spots), start+perPage)

	kb := [][]tgButton{{{Text: "USDC", IconID: emojiUSDC, CallbackData: "lp:S:-1"}}}
	var btns []tgButton
	for i := start; i < end; i++ {
		s := spots[i]
		btns = append(btns, tgButton{
			Text:         s.BaseSymbol,
			IconID:       b.launchSpotIconID(s.BaseSymbol),
			CallbackData: fmt.Sprintf("lp:S:%d", s.MarketID),
		})
	}
	kb = appendTokenButtonRows(kb, btns)
	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "Prev Page", CallbackData: fmt.Sprintf("lpr:%d", page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next Page", CallbackData: fmt.Sprintf("lpr:%d", page+1)})
		}
		kb = append(kb, nav)
	}
	kb = append(kb, []tgButton{
		{Text: "Search", CallbackData: "lprs"},
		{Text: "Back", CallbackData: "lz"},
	})
	text := fmt.Sprintf("%s <b>Step 1/3 · Hourly Reward Asset</b>\n<code>Page %d/%d · USDC + %d live spot markets</code>\n\nChoose the token distributed to holders:",
		emojiTag(emojiLightFun), page+1, totalPages, len(spots))
	return text, kb
}

func launchFieldPrompt(field string, creationFee float64) string {
	switch field {
	case "symbol":
		return "Send token symbol (e.g. <code>$BTC5X</code> or <code>BTC5X</code>, or <code>$BTC5X / BTC Turbo</code>):"
	case "name":
		return "Send token name (e.g. <code>BTC Turbo</code>):"
	case "desc":
		return "Send short description (up to 280 chars), or send <code>skip</code>:"
	case "initial":
		return fmt.Sprintf("Send initial USDC buy (min <code>$%.0f</code> + <code>$%.0f</code> creation fee). Example: <code>25</code>",
			MinLaunchInitialBuyUSDC, creationFee)
	case "socials":
		return "Send X / Website links in one message, or send <code>skip</code>:"
	case "picture":
		return "Send token picture as a photo:"
	default:
		return "Send value:"
	}
}

func launchDraftMissingFields(dr *launchDraft) []string {
	var missing []string
	if dr == nil {
		return []string{"symbol", "name", "initial USDC", "picture"}
	}
	if strings.TrimSpace(dr.Symbol) == "" {
		missing = append(missing, "symbol")
	}
	if strings.TrimSpace(dr.Name) == "" {
		missing = append(missing, "name")
	}
	if dr.InitialBuy < MinLaunchInitialBuyUSDC {
		missing = append(missing, fmt.Sprintf("initial USDC (min $%.0f)", MinLaunchInitialBuyUSDC))
	}
	if strings.TrimSpace(dr.PictureFileID) == "" {
		missing = append(missing, "picture")
	}
	return missing
}

func launchFieldLine(label, value string, required bool) string {
	v := strings.TrimSpace(value)
	if v == "" {
		if required {
			v = "required"
		} else {
			v = "not set"
		}
	}
	if len(v) > 72 {
		v = v[:69] + "..."
	}
	return fmt.Sprintf("%s: <b>%s</b>", htmlEsc(label), htmlEsc(v))
}

func (b *Bot) renderLaunchPanel(dr *launchDraft, note string) (string, [][]tgButton) {
	creationFee := b.cfg.LaunchCreationFeeUSDC
	lines := []string{
		emojiTag(emojiLightFun) + " <b>Create a token on LightFun</b>",
	}
	switch dr.Mode {
	case "EVM_PERP_BACKED":
		lines = append(lines, fmt.Sprintf("Strategy: <b>%s %.0fx %s%s</b>",
			htmlEsc(dr.Direction), dr.Leverage, launchIconPrefixHTML(b.launchPerpIconID(dr.PerpSymbol)), htmlEsc(dr.PerpSymbol)))
	case "EVM_CLASSIC_REWARDS":
		lines = append(lines, fmt.Sprintf("Reward: <b>%s%s</b> (LighterEVM)",
			launchIconPrefixHTML(b.launchSpotIconID(dr.RewardSymbol)), htmlEsc(dr.RewardSymbol)))
	}

	symDisp := ""
	if strings.TrimSpace(dr.Symbol) != "" {
		symDisp = "$" + dr.Symbol
	}
	initDisp := fmt.Sprintf("$%.0f (+ $%.0f fee)", dr.InitialBuy, creationFee)
	if dr.InitialBuy < MinLaunchInitialBuyUSDC {
		initDisp = ""
	}
	picDisp := ""
	if strings.TrimSpace(dr.PictureFileID) != "" {
		picDisp = "uploaded"
	}

	lines = append(lines,
		launchFieldLine("Symbol", symDisp, true),
		launchFieldLine("Name", dr.Name, true),
		launchFieldLine("Description", dr.Description, false),
		fmt.Sprintf("Initial %s: <b>%s</b>", emojiTag(emojiUSDC), htmlEsc(func() string {
			if initDisp == "" {
				return "required"
			}
			return initDisp
		}())),
		launchFieldLine("Socials", dr.Socials, false),
		launchFieldLine("Picture", picDisp, true),
	)
	if dr.AwaitingField != "" {
		lines = append(lines, "", "<b>Waiting:</b> "+launchFieldPrompt(dr.AwaitingField, creationFee))
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Symbol", CallbackData: "lfset:symbol"},
			{Text: "Name", CallbackData: "lfset:name"},
		},
		{
			{Text: "Description", CallbackData: "lfset:desc"},
			{Text: "Initial USDC", IconID: emojiUSDC, CallbackData: "lfset:initial"},
		},
		{
			{Text: "Socials", CallbackData: "lfset:socials"},
			{Text: "Picture", CallbackData: "lfset:picture"},
		},
		{
			{Text: "Launch", Style: "primary", CallbackData: "lgo"},
			{Text: "Cancel", Style: "danger", CallbackData: "lz"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) editOrSendLaunchPanel(ctx context.Context, chatID int64, dr *launchDraft, note string) {
	if dr == nil {
		return
	}
	body, kb := b.renderLaunchPanel(dr, note)
	picID := strings.TrimSpace(dr.PictureFileID)
	panelPicID := strings.TrimSpace(dr.PanelPhotoFileID)

	if picID != "" {
		if dr.PanelMessageID > 0 && panelPicID == picID {
			if err := b.tg.editRichWithPhotoFileID(ctx, chatID, dr.PanelMessageID, body, kb, picID); err == nil {
				return
			}
		}
		oldID := dr.PanelMessageID
		if newID, err := b.tg.sendRichWithPhotoFileID(ctx, chatID, body, kb, picID); err == nil && newID > 0 {
			if oldID > 0 {
				b.tg.deleteMessage(ctx, chatID, oldID)
			}
			dr.PanelMessageID = newID
			dr.PanelPhotoFileID = picID
			return
		}
	}

	if dr.PanelMessageID > 0 && panelPicID == "" {
		if err := b.tg.editRich(ctx, chatID, dr.PanelMessageID, body, nil, kb, nil, ""); err == nil {
			return
		}
	}
	oldID := dr.PanelMessageID
	if newID, err := b.tg.sendRich(ctx, chatID, body, nil, kb, nil, ""); err == nil && newID > 0 {
		if oldID > 0 {
			b.tg.deleteMessage(ctx, chatID, oldID)
		}
		dr.PanelMessageID = newID
		dr.PanelPhotoFileID = ""
	}
}

func (b *Bot) saveLaunchPhotoUpload(ctx context.Context, fileID string) string {
	data, ext, err := b.tg.downloadFile(ctx, fileID)
	if err != nil || len(data) == 0 {
		return ""
	}
	uploadsDir := filepath.Join(filepath.Dir(b.cfg.DBPath), "uploads")
	if err := os.MkdirAll(uploadsDir, 0o755); err != nil {
		return ""
	}
	fname := uid("img") + ext
	if err := os.WriteFile(filepath.Join(uploadsDir, fname), data, 0o644); err != nil {
		return ""
	}
	return "/uploads/" + fname
}

func (b *Bot) applyLaunchFieldInput(ctx context.Context, dr *launchDraft, msg *tgMessage, text string) (bool, string) {
	field := strings.TrimSpace(dr.AwaitingField)
	trimmed := strings.TrimSpace(text)
	switch field {
	case "symbol":
		if strings.Contains(trimmed, "/") {
			sym, name := parseTickerAndName(trimmed)
			if len(sym) < 1 || len(name) < 2 {
				return false, "Send <code>$TICKER / Name</code> (e.g. <code>$BTC5X / BTC Turbo</code>) or just <code>$BTC5X</code>:"
			}
			dr.Symbol = sym
			dr.Name = name
			return true, "Symbol & Name updated"
		}
		sym := cleanTicker(strings.TrimPrefix(trimmed, "$"), 12)
		if len(sym) < 1 {
			return false, "Send token symbol (1–12 letters/numbers, e.g. <code>$BTC5X</code> or <code>BTC5X</code>):"
		}
		dr.Symbol = sym
		return true, "Updated"

	case "name":
		if len(trimmed) < 2 || len(trimmed) > 64 {
			return false, "Name is required (2–64 chars). Example: <code>BTC Turbo</code>"
		}
		dr.Name = trimmed
		return true, "Updated"

	case "desc":
		if strings.EqualFold(trimmed, "skip") {
			dr.Description = ""
			return true, "Description cleared"
		}
		if len(trimmed) == 0 || len(trimmed) > 280 {
			return false, "Description must be 1–280 chars, or send <code>skip</code>:"
		}
		dr.Description = trimmed
		return true, "Updated"

	case "initial":
		amt, err := parsePositiveNum(trimmed)
		if err != nil || amt < MinLaunchInitialBuyUSDC {
			return false, fmt.Sprintf("Initial USDC buy must be at least <code>$%.0f</code> (plus <code>$%.0f</code> creation fee). Example: <code>25</code>",
				MinLaunchInitialBuyUSDC, b.cfg.LaunchCreationFeeUSDC)
		}
		dr.InitialBuy = amt
		return true, "Updated"

	case "socials":
		if strings.EqualFold(trimmed, "skip") {
			dr.Socials = ""
			return true, "Socials cleared"
		}
		if len(trimmed) == 0 || len(trimmed) > 500 {
			return false, "Socials must be 1–500 chars, or send <code>skip</code>:"
		}
		dr.Socials = trimmed
		return true, "Updated"

	case "picture":
		if msg == nil || len(msg.Photo) == 0 {
			return false, "Send token picture as a photo:"
		}
		fid := msg.Photo[len(msg.Photo)-1].FileID
		dr.PictureFileID = fid
		if imgURL := b.saveLaunchPhotoUpload(ctx, fid); imgURL != "" {
			dr.PictureImageURL = imgURL
		}
		return true, "Picture uploaded"

	default:
		return false, "Choose a field below first."
	}
}

func parseSocialLinks(raw string) (twitter string, website string) {
	for _, tok := range strings.Fields(strings.TrimSpace(raw)) {
		clean := strings.Trim(tok, ",;")
		low := strings.ToLower(clean)
		if strings.HasPrefix(clean, "@") || strings.Contains(low, "x.com/") || strings.Contains(low, "twitter.com/") {
			if twitter == "" {
				twitter = clean
			}
			continue
		}
		if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.Contains(clean, ".") {
			if website == "" {
				if !strings.HasPrefix(low, "http://") && !strings.HasPrefix(low, "https://") {
					clean = "https://" + clean
				}
				website = clean
			}
		}
	}
	return twitter, website
}

func (b *Bot) handleLaunchCallback(ctx context.Context, cb *tgCallbackQuery, u *TgUser, w *TgWallet, parts []string) {
	chatID := cb.Message.Chat.ID
	msgID := cb.Message.MessageID

	switch parts[0] {
	case "lz":
		if prev := b.getSession(u.TelegramID); prev != nil {
			if prev.PromptMsg > 0 {
				b.tg.deleteMessage(ctx, chatID, prev.PromptMsg)
			}
			if prev.Draft != nil && prev.Draft.PanelPhotoFileID != "" && msgID == prev.Draft.PanelMessageID {
				b.tg.deleteMessage(ctx, chatID, msgID)
				msgID = 0
			}
		}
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
			d := &launchDraft{Mode: "EVM_PERP_BACKED", Direction: "LONG", Leverage: 5, InitialBuy: MinLaunchInitialBuyUSDC, PanelMessageID: msgID}
			b.setSession(u.TelegramID, &userSession{Draft: d})
			body, kb := b.renderLaunchPerpStep(0)
			b.renderTo(ctx, chatID, msgID, body, kb)

		case "R":
			d := &launchDraft{Mode: "EVM_CLASSIC_REWARDS", RewardVenue: "LIGHTER_CORE", RewardSymbol: "USDC", InitialBuy: MinLaunchInitialBuyUSDC, PanelMessageID: msgID}
			b.setSession(u.TelegramID, &userSession{Draft: d})
			body, kb := b.renderLaunchRewardStep(0)
			b.renderTo(ctx, chatID, msgID, body, kb)

		default:
			body, kb := b.renderLaunchModeStep()
			b.renderTo(ctx, chatID, msgID, body, kb)
		}

	case "lpp": // Paginate Perp-Backed market picker
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil {
			sess = &userSession{Draft: &launchDraft{Mode: "EVM_PERP_BACKED", Direction: "LONG", Leverage: 5, InitialBuy: MinLaunchInitialBuyUSDC, PanelMessageID: msgID}}
		}
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
			sess.PromptMsg = 0
		}
		sess.Kind = ""
		sess.Draft.PanelMessageID = msgID
		b.setSession(u.TelegramID, sess)
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLaunchPerpStep(page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "lps": // Search live Lighter Core Perp market by ticker
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil {
			sess = &userSession{Draft: &launchDraft{Mode: "EVM_PERP_BACKED", Direction: "LONG", Leverage: 5, InitialBuy: MinLaunchInitialBuyUSDC, PanelMessageID: msgID}}
		}
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
			sess.PromptMsg = 0
		}
		sess.Draft.PanelMessageID = msgID
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendForceReply(ctx, chatID,
			"Send perp ticker to search (e.g. <code>INJ</code>, <code>SOXS</code>, <code>BTC</code>, <code>XAU</code>):")
		sess.Kind = inLaunchPerpSearch
		sess.PromptMsg = pID
		b.setSession(u.TelegramID, sess)

	case "lpr": // Paginate Spot Holder Rewards picker
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil {
			sess = &userSession{Draft: &launchDraft{Mode: "EVM_CLASSIC_REWARDS", RewardVenue: "LIGHTER_EVM", RewardSymbol: "USDC", InitialBuy: MinLaunchInitialBuyUSDC, PanelMessageID: msgID}}
		}
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
			sess.PromptMsg = 0
		}
		sess.Kind = ""
		sess.Draft.PanelMessageID = msgID
		b.setSession(u.TelegramID, sess)
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLaunchRewardStep(page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "lprs": // Search live Lighter Spot reward token by ticker
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil {
			sess = &userSession{Draft: &launchDraft{Mode: "EVM_CLASSIC_REWARDS", RewardVenue: "LIGHTER_EVM", RewardSymbol: "USDC", InitialBuy: MinLaunchInitialBuyUSDC, PanelMessageID: msgID}}
		}
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
			sess.PromptMsg = 0
		}
		sess.Draft.PanelMessageID = msgID
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendForceReply(ctx, chatID,
			"Send spot reward ticker to search (e.g. <code>USDC</code>, <code>LIT</code>, <code>ETH</code>, <code>XAUT</code>):")
		sess.Kind = inLaunchSpotSearch
		sess.PromptMsg = pID
		b.setSession(u.TelegramID, sess)

	case "lp":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil || len(parts) < 2 {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
			sess.PromptMsg = 0
		}
		sess.Kind = ""
		b.tg.answerCallback(ctx, cb.ID, "", false)
		sess.Draft.PanelMessageID = msgID

		if sess.Draft.Mode == "EVM_PERP_BACKED" {
			var p *LighterPerpMarket
			if len(parts) >= 3 && parts[1] == "P" {
				mid, _ := strconv.Atoi(parts[2])
				p = b.lighter.FindPerpByID(mid)
			} else {
				idx, _ := strconv.Atoi(parts[1])
				perps := b.lighter.GetPerps()
				if idx >= 0 && idx < len(perps) {
					cp := perps[idx]
					p = &cp
				}
			}
			if p == nil {
				return
			}
			mid := p.MarketID
			sess.Draft.PerpMarketID = &mid
			sess.Draft.PerpSymbol = p.Symbol
			sess.Draft.PerpMaxLeverage = p.MaxLeverage
			b.setSession(u.TelegramID, sess)

			body, kb := b.renderLaunchLeverageStep(sess.Draft)
			b.renderTo(ctx, chatID, msgID, body, kb)
			return
		}

		if len(parts) >= 3 && parts[1] == "S" {
			mid, _ := strconv.Atoi(parts[2])
			if mid >= 0 {
				if sp := b.lighter.FindSpotByID(mid); sp != nil {
					idCopy := sp.MarketID
					sess.Draft.RewardSpotID = &idCopy
					sess.Draft.RewardSymbol = sp.BaseSymbol
				}
			} else {
				sess.Draft.RewardSpotID = nil
				sess.Draft.RewardSymbol = "USDC"
			}
		} else {
			idx, _ := strconv.Atoi(parts[1])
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
		}
		if sess.Draft.InitialBuy < MinLaunchInitialBuyUSDC {
			sess.Draft.InitialBuy = MinLaunchInitialBuyUSDC
		}
		b.setSession(u.TelegramID, sess)
		b.editOrSendLaunchPanel(ctx, chatID, sess.Draft, "")

	case "ldback":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
			sess.PromptMsg = 0
		}
		sess.Kind = ""
		sess.Draft.PanelMessageID = msgID
		b.setSession(u.TelegramID, sess)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLaunchLeverageStep(sess.Draft)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "ld":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil || len(parts) < 3 {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		sess.Draft.Direction = parts[1]
		sess.Draft.Leverage, _ = strconv.ParseFloat(parts[2], 64)
		if sess.Draft.InitialBuy < MinLaunchInitialBuyUSDC {
			sess.Draft.InitialBuy = MinLaunchInitialBuyUSDC
		}
		sess.Draft.PanelMessageID = msgID
		sess.Kind = ""
		b.setSession(u.TelegramID, sess)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.editOrSendLaunchPanel(ctx, chatID, sess.Draft, "")

	case "ldx": // Set custom LONG or SHORT leverage in the same message
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil || len(parts) < 2 {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		dir := "LONG"
		dirTitle := "Long"
		if strings.EqualFold(parts[1], "SHORT") {
			dir = "SHORT"
			dirTitle = "Short"
		}
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
			sess.PromptMsg = 0
		}
		sess.Draft.Direction = dir
		sess.Draft.PanelMessageID = msgID
		maxL := sess.Draft.PerpMaxLeverage
		if maxL <= 0 {
			maxL = 50
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.renderTo(ctx, chatID, msgID,
			fmt.Sprintf("<b>Step 2/4 · Set Custom %s Leverage</b> (max %dx)", dirTitle, maxL),
			[][]tgButton{{{Text: "Back", CallbackData: "ldback"}}})
		pID, _ := b.tg.sendForceReply(ctx, chatID,
			fmt.Sprintf("Send custom %s leverage for %s%s (<code>1</code>–<code>%dx</code>, e.g. <code>10</code>):",
				dirTitle, launchIconPrefixHTML(b.launchPerpIconID(sess.Draft.PerpSymbol)), htmlEsc(sess.Draft.PerpSymbol), maxL))
		sess.Kind = inLaunchCustomLev
		sess.PromptMsg = pID
		b.setSession(u.TelegramID, sess)

	case "lfset": // Chainzy-style launch builder field selector: lfset:<symbol|name|desc|initial|socials|picture>
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil || len(parts) < 2 {
			b.tg.answerCallback(ctx, cb.ID, "Start /launch first.", true)
			return
		}
		field := parts[1]
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
			sess.PromptMsg = 0
		}
		sess.Draft.PanelMessageID = msgID
		sess.Draft.AwaitingField = field
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.editOrSendLaunchPanel(ctx, chatID, sess.Draft, "")
		pID, _ := b.tg.sendForceReply(ctx, chatID, launchFieldPrompt(field, b.cfg.LaunchCreationFeeUSDC))
		sess.Kind = inLaunchField
		sess.PromptMsg = pID
		b.setSession(u.TelegramID, sess)

	case "lb":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil || len(parts) < 2 {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		if parts[1] == "X" {
			sess.Kind = inLaunchCustomBuy
			pID, _ := b.tg.sendForceReply(ctx, chatID, launchFieldPrompt("initial", b.cfg.LaunchCreationFeeUSDC))
			sess.PromptMsg = pID
			b.setSession(u.TelegramID, sess)
			return
		}
		amt, _ := strconv.ParseFloat(parts[1], 64)
		if amt < MinLaunchInitialBuyUSDC {
			amt = MinLaunchInitialBuyUSDC
		}
		sess.Draft.InitialBuy = amt
		sess.Draft.PanelMessageID = msgID
		b.setSession(u.TelegramID, sess)
		b.editOrSendLaunchPanel(ctx, chatID, sess.Draft, "")

	case "lgo":
		sess := b.getSession(u.TelegramID)
		if sess == nil || sess.Draft == nil {
			b.tg.answerCallback(ctx, cb.ID, "Session expired", true)
			return
		}
		dr := sess.Draft
		dr.PanelMessageID = msgID
		if missing := launchDraftMissingFields(dr); len(missing) > 0 {
			note := "Complete required fields: " + strings.Join(missing, ", ")
			b.tg.answerCallback(ctx, cb.ID, "Complete required fields", true)
			b.editOrSendLaunchPanel(ctx, chatID, dr, note)
			b.setSession(u.TelegramID, sess)
			return
		}

		desc := strings.TrimSpace(dr.Description)
		if desc == "" {
			if dr.Mode == "EVM_PERP_BACKED" {
				desc = fmt.Sprintf("Isolated %.0fx %s %s perp-backed launch. 80%% of 1%% fees fund 24h Buyback & Burn cycles.", dr.Leverage, dr.Direction, dr.PerpSymbol)
			} else if dr.Mode == "EVM_CLASSIC_REWARDS" {
				desc = fmt.Sprintf("Hourly %s holder rewards funded by 80%% of 1%% USDC trading fees.", dr.RewardSymbol)
			} else {
				desc = fmt.Sprintf("Lighter Core native spot ticker launch (%s/USDC).", dr.Symbol)
			}
		}
		twitter, website := parseSocialLinks(dr.Socials)

		detail, err := b.eng.CreateLaunch(CreateLaunchInput{
			Mode:                 dr.Mode,
			Name:                 dr.Name,
			Symbol:               dr.Symbol,
			Description:          desc,
			ImageURL:             dr.PictureImageURL,
			Twitter:              twitter,
			Website:              website,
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
			b.editOrSendLaunchPanel(ctx, chatID, dr, err.Error())
			b.setSession(u.TelegramID, sess)
			return
		}
		if sess.PromptMsg > 0 {
			b.tg.deleteMessage(ctx, chatID, sess.PromptMsg)
		}
		oldPanel := dr.PanelMessageID
		b.clearSession(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "Launched $"+detail.Symbol, false)
		if dr.PanelPhotoFileID != "" && oldPanel > 0 {
			b.tg.deleteMessage(ctx, chatID, oldPanel)
			b.sendTokenCard(ctx, chatID, 0, u, w, detail.ID, "5m", emojiTag(emojiConfirm)+" <b>Token deployed on LightFun</b>")
		} else {
			b.sendTokenCard(ctx, chatID, msgID, u, w, detail.ID, "5m", emojiTag(emojiConfirm)+" <b>Token deployed on LightFun</b>")
		}
	}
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

// parseTickerAndName parses "$TICKER / Name" or "TICKER / Name" (leading $ optional, stripped from ticker).
func parseTickerAndName(s string) (sym string, name string) {
	if parts := strings.SplitN(s, "/", 2); len(parts) == 2 {
		left := strings.TrimSpace(parts[0])
		right := strings.TrimSpace(parts[1])
		sym = cleanTicker(strings.TrimPrefix(left, "$"), 12)
		name = right
		return sym, name
	}
	fields := strings.Fields(s)
	if len(fields) >= 2 {
		sym = cleanTicker(strings.TrimPrefix(fields[0], "$"), 12)
		name = strings.TrimSpace(strings.Join(fields[1:], " "))
		return sym, name
	}
	sym = cleanTicker(strings.TrimPrefix(strings.TrimSpace(s), "$"), 12)
	return sym, strings.TrimSpace(strings.TrimPrefix(s, "$"))
}
