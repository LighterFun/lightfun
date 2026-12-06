package main

import (
	"context"
	_ "embed"
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed assets/lightfun_banner_tg.jpg
var homeBannerJPEG []byte

func appendTokenButtonRows(kb [][]tgButton, btns []tgButton) [][]tgButton {
	if len(btns) < 10 && len(btns)%2 == 1 {
		for _, b := range btns {
			kb = append(kb, []tgButton{b})
		}
		return kb
	}
	for i := 0; i < len(btns); i += 2 {
		if i+1 < len(btns) {
			kb = append(kb, []tgButton{btns[i], btns[i+1]})
		} else {
			kb = append(kb, []tgButton{btns[i]})
		}
	}
	return kb
}

func htmlEsc(s string) string { return html.EscapeString(s) }

func modeDisplayLabel(mode string) string {
	switch mode {
	case "EVM_PERP_BACKED":
		return "LighterEVM · Perp-Backed"
	default:
		return "LighterEVM · Spot Rewards"
	}
}

func fmtHomeAmount(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v == 0 {
		return "0.0"
	}
	if math.Abs(v) >= 1000 {
		return formatThousands(v, 1)
	}
	return fmt.Sprintf("%.1f", v)
}

func fmtMoney(v float64) string {
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	}
	return fmt.Sprintf("%s$%s", sign, formatThousands(v, 2))
}

func fmtWholeMoney(v float64) string {
	sign := ""
	if v < 0 {
		sign = "-"
		v = -v
	}
	if v >= 100 {
		return fmt.Sprintf("%s$%s", sign, formatThousands(math.Floor(v), 0))
	}
	return fmt.Sprintf("%s$%.1f", sign, v)
}

func fmtSignedMoney(v float64) string {
	if v > 0.04 {
		return "+" + fmtWholeMoney(v)
	}
	if v < -0.04 {
		return fmtWholeMoney(v)
	}
	return "$0"
}

func fmtSignedPct(v float64) string {
	if v > 0.04 {
		return fmt.Sprintf("+%.1f%%", v)
	}
	if v < -0.04 {
		return fmt.Sprintf("%.1f%%", v)
	}
	return "0%"
}

func fmtPositionsWholeUSD(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return "$0"
	}
	return "$" + formatThousands(math.Round(v), 0)
}

func fmtPositionsPnL(pct float64) string {
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return "0%"
	}
	whole := int(math.Round(pct))
	if whole > 0 {
		return fmt.Sprintf("%s +%d%%", customEmojiHTML(emojiPnLPos, "⬆️"), whole)
	}
	if whole < 0 {
		return fmt.Sprintf("%s %d%%", customEmojiHTML(emojiPnLNeg, "⬇️"), whole)
	}
	return "0%"
}

func formatThousands(v float64, decimals int) string {
	s := fmt.Sprintf("%.*f", decimals, v)
	parts := strings.SplitN(s, ".", 2)
	intPart := parts[0]
	n := len(intPart)
	if n <= 3 {
		return s
	}
	var b strings.Builder
	rem := n % 3
	if rem > 0 {
		b.WriteString(intPart[:rem])
		b.WriteByte(',')
	}
	for i := rem; i < n; i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(intPart[i : i+3])
	}
	if len(parts) == 2 {
		b.WriteByte('.')
		b.WriteString(parts[1])
	}
	return b.String()
}

func fmtQty(v float64) string {
	av := math.Abs(v)
	switch {
	case av >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", v/1_000_000_000)
	case av >= 1_000_000:
		return fmt.Sprintf("%.1fM", v/1_000_000)
	case av >= 1_000:
		return fmt.Sprintf("%.1fK", v/1_000)
	case av >= 1:
		return fmt.Sprintf("%.2f", v)
	default:
		return fmt.Sprintf("%.4f", v)
	}
}

func ledBar(pct float64, width int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	filled := int(math.Round((pct / 100.0) * float64(width)))
	return strings.Repeat("▓", filled) + strings.Repeat("░", width-filled)
}

func fmtAge(createdMs int64) string {
	if createdMs <= 0 {
		return "just now"
	}
	age := time.Since(time.UnixMilli(createdMs))
	switch {
	case age >= 365*24*time.Hour:
		return fmt.Sprintf("%dy ago", int(age/(365*24*time.Hour)))
	case age >= 30*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(age/(30*24*time.Hour)))
	case age >= 24*time.Hour:
		return fmt.Sprintf("%dd ago", int(age/(24*time.Hour)))
	case age >= time.Hour:
		return fmt.Sprintf("%dh ago", int(age/time.Hour))
	case age >= time.Minute:
		return fmt.Sprintf("%dm ago", int(age/time.Minute))
	default:
		return "just now"
	}
}

func fmtCountdownMs(targetMs *int64) string {
	if targetMs == nil {
		return "—"
	}
	rem := *targetMs - time.Now().UnixMilli()
	if rem <= 0 {
		return "now"
	}
	d := time.Duration(rem) * time.Millisecond
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dm", h, m)
	}
	s := int(d.Seconds()) % 60
	return fmt.Sprintf("%dm %02ds", m, s)
}

func tradeReceiptLine(side, symbol string, usdcAmt, mcapUsdc float64) string {
	verb := "bought"
	if side == "SELL" {
		verb = "sold"
	}
	return fmt.Sprintf("%s You've %s <b>%s</b> for <b>%s</b> at <b>%s MCap</b>",
		emojiTag(emojiConfirm), verb, htmlEsc(symbol), fmtWholeMoney(usdcAmt), fmtCompactUSD(mcapUsdc))
}

func fmtTradeConfirmUSD(v float64) string {
	v = math.Abs(v)
	if v < 0.05 {
		return "$0"
	}
	if math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("$%.0f", math.Round(v))
	}
	return fmt.Sprintf("$%.1f", v)
}

func fmtTradeConfirmPrice(v float64) string {
	if v <= 0 {
		return "$0"
	}
	switch {
	case v >= 100:
		return fmt.Sprintf("$%.1f", v)
	case v >= 1:
		s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", v), "0"), ".")
		return "$" + s
	default:
		s := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.6f", v), "0"), ".")
		return "$" + s
	}
}

func fmtTradeConfirmPnL(pnlUsd, pnlPct float64) string {
	usdSign := ""
	if pnlUsd < -1e-6 {
		usdSign = "-"
	}
	pctSign := ""
	if pnlPct < -1e-6 {
		pctSign = "-"
	}
	return fmt.Sprintf("PNL: %s%s (%s%.1f%%)", usdSign, fmtTradeConfirmUSD(math.Abs(pnlUsd)), pctSign, math.Abs(pnlPct))
}

func formatPerpOpenConfirm(marginUsd float64, symbol string, lev int, side string, price float64) string {
	if lev < 1 {
		lev = 1
	}
	sym := strings.SplitN(strings.TrimSpace(symbol), "/", 2)[0]
	return fmt.Sprintf("You've opened %s %s %dx %s at %s",
		fmtTradeConfirmUSD(marginUsd), sym, lev, strings.ToUpper(strings.TrimSpace(side)), fmtTradeConfirmPrice(price))
}

func formatPerpCloseConfirm(pct float64, symbol string, lev int, posSide string, price, realizedPnlUsd, pnlPct float64) string {
	if lev < 1 {
		lev = 1
	}
	sym := strings.SplitN(strings.TrimSpace(symbol), "/", 2)[0]
	sideLabel := strings.ToUpper(strings.TrimSpace(posSide))
	if sideLabel != "LONG" && sideLabel != "SHORT" {
		sideLabel = "LONG"
	}
	return fmt.Sprintf("You've closed %.0f%% %s %dx %s at %s\n%s",
		pct, sym, lev, sideLabel, fmtTradeConfirmPrice(price),
		fmtTradeConfirmPnL(realizedPnlUsd, pnlPct))
}

func formatSpotOrLaunchTradeConfirm(side, symbol string, usdAmt float64) string {
	verb := "bought"
	if strings.EqualFold(strings.TrimSpace(side), "SELL") {
		verb = "sold"
	}
	sym := strings.SplitN(strings.TrimSpace(symbol), "/", 2)[0]
	return fmt.Sprintf("You've %s %s for %s", verb, sym, fmtTradeConfirmUSD(usdAmt))
}

func (b *Bot) sendTradeConfirmation(ctx context.Context, chatID int64, text string) {
	if b == nil || b.tg == nil || strings.TrimSpace(text) == "" {
		return
	}
	_, _ = b.tg.sendMessage(ctx, chatID, htmlEsc(text), nil)
}

func (b *Bot) loadUserWallets(u *TgUser, active *TgWallet) []TgWallet {
	var wallets []TgWallet
	if u != nil {
		wallets, _ = b.eng.ListTgWallets(u.TelegramID)
	}
	if len(wallets) == 0 && active != nil {
		return []TgWallet{*active}
	}
	if active != nil && len(wallets) > 1 {
		// Place active wallet first for predictable display order
		ordered := make([]TgWallet, 0, len(wallets))
		for _, wl := range wallets {
			if wl.ID == active.ID {
				ordered = append(ordered, wl)
			}
		}
		for _, wl := range wallets {
			if wl.ID != active.ID {
				ordered = append(ordered, wl)
			}
		}
		return ordered
	}
	return wallets
}

func (b *Bot) findUserWalletByID(u *TgUser, fallback *TgWallet, walletID string) *TgWallet {
	walletID = strings.TrimSpace(walletID)
	if walletID != "" && u != nil {
		if wallets, err := b.eng.ListTgWallets(u.TelegramID); err == nil {
			for i := range wallets {
				if wallets[i].ID == walletID {
					wCopy := wallets[i]
					return &wCopy
				}
			}
		}
	}
	return fallback
}

func (b *Bot) computeWalletBuckets(ov *WalletOverview) (spot, perps, evm, lightFun, total float64) {
	if ov == nil {
		return 0, 0, 0, 0, 0
	}
	for _, a := range ov.LighterCore.OnChain.SpotAssets {
		if a.Balance <= 1e-8 {
			continue
		}
		if strings.EqualFold(a.Symbol, "USDC") {
			spot += a.Balance
		} else if sm := b.lighter.FindSpotByBase(a.Symbol); sm != nil && sm.LastTradePrice > 0 {
			spot += a.Balance * sm.LastTradePrice
		}
	}
	perps = math.Max(0, ov.LighterCore.TotalCoreUsdc-spot)
	evm = ov.LighterEvm.TotalEvmUsdc + ov.LighterEvm.EvmTokensValue
	lightFun = ov.LighterEvm.EvmTokensValue + ov.LighterCore.CoreTokensValue
	total = ov.TotalNetWorthUsdc
	return spot, perps, evm, lightFun, total
}

// --- HOME (/start) ---

func (b *Bot) renderHome(ctx context.Context, u *TgUser, w *TgWallet, note string) (string, [][]tgButton) {
	wallets := b.loadUserWallets(u, w)

	type walletOverviewResult struct {
		ov *WalletOverview
	}
	results := make([]walletOverviewResult, len(wallets))
	var wg sync.WaitGroup
	for i, wl := range wallets {
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			ov, _ := b.eng.GetWalletOverview(ctx, addr)
			results[idx] = walletOverviewResult{ov: ov}
		}(i, wl.Address)
	}
	wg.Wait()

	var perpsTotal, spotTotal, evmTotal, lightFunTotal, netWorth float64
	for _, r := range results {
		if r.ov == nil {
			continue
		}
		wSpot, wPerps, wEvm, wLightFun, wTotal := b.computeWalletBuckets(r.ov)
		perpsTotal += wPerps
		spotTotal += wSpot
		evmTotal += wEvm
		lightFunTotal += wLightFun
		netWorth += wTotal
	}

	lines := []string{
		"<b>LightFun - the fastest Trading Bot for Lighter</b>",
		copyAddrHTML(w.Address),
		"",
		"Total Value: $" + fmtHomeAmount(netWorth),
		"--------------",
		fmt.Sprintf("<b>%s</b>: $%s", linkBtnHTML("Perps", "lcp:0"), fmtHomeAmount(perpsTotal)),
		fmt.Sprintf("<b>%s</b>: $%s", linkBtnHTML("Spot", "lcs:0"), fmtHomeAmount(spotTotal)),
		fmt.Sprintf("<b>%s</b>: $%s", linkBtnHTML("LighterEVM", "le:0"), fmtHomeAmount(evmTotal)),
		fmt.Sprintf("<b>%s</b>: $%s", linkBtnHTML("LightFun", "lf:0"), fmtHomeAmount(lightFunTotal)),
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Wallets", CallbackData: "wl"},
			{Text: "Positions", IconID: emojiPositions, CallbackData: "pf"},
		},
		{
			{Text: "Bridge", CallbackData: "br"},
			{Text: "Launch", CallbackData: "lz"},
		},
		{
			{Text: "Settings", CallbackData: "st"},
		},
		{
			{Text: "Refresh", CallbackData: "h"},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

// --- LIGHTER CORE POSITIONS (All Core, Perps-only, or Spot-only across all user wallets — no market explorer) ---

func (b *Bot) renderLighterCoreView(ctx context.Context, u *TgUser, w *TgWallet, page int) (string, [][]tgButton) {
	return b.renderLighterCoreFilteredView(ctx, u, w, "ALL", nil, page)
}

func (b *Bot) renderLighterCorePerpsView(ctx context.Context, u *TgUser, w *TgWallet, page int) (string, [][]tgButton) {
	return b.renderLighterCoreFilteredView(ctx, u, w, "PERP", nil, page)
}

func (b *Bot) renderLighterCoreSpotView(ctx context.Context, u *TgUser, w *TgWallet, page int) (string, [][]tgButton) {
	return b.renderLighterCoreFilteredView(ctx, u, w, "SPOT", nil, page)
}

func (b *Bot) renderWalletBucketView(ctx context.Context, u *TgUser, active *TgWallet, bucket string, target *TgWallet, page int) (string, [][]tgButton) {
	if target == nil {
		return b.renderWallets(ctx, u, "Wallet not found.")
	}
	switch strings.ToUpper(strings.TrimSpace(bucket)) {
	case "S":
		return b.renderLighterCoreFilteredView(ctx, u, active, "SPOT", target, page)
	case "P":
		return b.renderLighterCoreFilteredView(ctx, u, active, "PERP", target, page)
	case "E":
		return b.renderLighterEvmScopedView(ctx, u, active, target, page)
	case "L":
		return b.renderLightFunScopedView(ctx, u, active, target, page)
	default:
		return b.renderWalletManage(ctx, u, target, "")
	}
}

func (b *Bot) renderLighterCoreFilteredView(ctx context.Context, u *TgUser, w *TgWallet, filterKind string, onlyWallet *TgWallet, page int) (string, [][]tgButton) {
	var wallets []TgWallet
	if onlyWallet != nil {
		wallets = []TgWallet{*onlyWallet}
	} else {
		wallets = b.loadUserWallets(u, w)
	}
	multiWallet := onlyWallet == nil && len(wallets) > 1

	ports := make([]*CorePortfolio, len(wallets))
	var wg sync.WaitGroup
	for i, wl := range wallets {
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			ports[idx], _ = b.eng.GetCorePortfolio(ctx, addr)
		}(i, wl.Address)
	}
	wg.Wait()

	var totalEquity, totalSpotVal, totalUnrealized float64
	type corePosItem struct {
		wallet   TgWallet
		isActive bool
		kind     string // "PERP" | "SPOT"
		pos      CorePositionView
		tpOrd    *CoreTpSlOrder
		slOrd    *CoreTpSlOrder
	}
	var items []corePosItem
	for i, wl := range wallets {
		cp := ports[i]
		if cp == nil {
			continue
		}
		var walletSpot float64
		for _, a := range cp.OnChain.SpotAssets {
			if a.Balance <= 1e-8 {
				continue
			}
			if strings.EqualFold(a.Symbol, "USDC") {
				walletSpot += a.Balance
			} else if sm := b.lighter.FindSpotByBase(a.Symbol); sm != nil && sm.LastTradePrice > 0 {
				walletSpot += a.Balance * sm.LastTradePrice
			}
		}
		totalSpotVal += walletSpot
		totalEquity += math.Max(cp.OnChain.TotalAssetValue, cp.CoreTradingUsdc)
		isActive := w != nil && wl.ID == w.ID
		if filterKind == "ALL" || filterKind == "PERP" {
			for _, p := range cp.PerpPositions {
				if p.SizeBase <= 1e-10 {
					continue
				}
				pTot, _ := calcCorePosTotalPnl(&p)
				totalUnrealized += pTot
				tpOrd, slOrd := findActiveTpSlForMarket(cp.TpSlOrders, p.MarketID)
				items = append(items, corePosItem{wallet: wl, isActive: isActive, kind: "PERP", pos: p, tpOrd: tpOrd, slOrd: slOrd})
			}
		}
		if filterKind == "ALL" || filterKind == "SPOT" {
			for _, sh := range cp.SpotHoldings {
				if sh.SizeBase <= 1e-10 {
					continue
				}
				totalUnrealized += sh.UnrealizedPnlUsd
				items = append(items, corePosItem{wallet: wl, isActive: isActive, kind: "SPOT", pos: sh})
			}
		}
	}

	title := emojiTag(emojiLighter) + " <b>Lighter Core · Positions</b>"
	cbPrefix := "lc"
	balLine := fmt.Sprintf("Balance: %s <b>$%s</b>", emojiTag(emojiUSDC), fmtHomeAmount(totalEquity))
	if len(items) > 0 && math.Abs(totalUnrealized) > 0.04 {
		balLine += fmt.Sprintf(" · PNL: <b>%s</b>", fmtSignedMoney(totalUnrealized))
	}
	emptyText := "No open Lighter Core positions yet"
	switch filterKind {
	case "PERP":
		title = emojiTag(emojiLighter) + " <b>Perps · Positions</b>"
		cbPrefix = "lcp"
		perpsBal := math.Max(0, totalEquity-totalSpotVal)
		balLine = fmt.Sprintf("Balance: %s <b>$%s</b>", emojiTag(emojiUSDC), fmtHomeAmount(perpsBal))
		if len(items) > 0 && math.Abs(totalUnrealized) > 0.04 {
			balLine += fmt.Sprintf(" · PNL: <b>%s</b>", fmtSignedMoney(totalUnrealized))
		}
		emptyText = "No open Perps positions yet"
	case "SPOT":
		title = emojiTag(emojiLighter) + " <b>Spot · Positions</b>"
		cbPrefix = "lcs"
		balLine = fmt.Sprintf("Balance: %s <b>$%s</b>", emojiTag(emojiUSDC), fmtHomeAmount(totalSpotVal))
		if len(items) > 0 && math.Abs(totalUnrealized) > 0.04 {
			balLine += fmt.Sprintf(" · PNL: <b>%s</b>", fmtSignedMoney(totalUnrealized))
		}
		emptyText = "No open Spot positions yet"
	}

	backCB := "h"
	headerAddr := ""
	if w != nil {
		headerAddr = w.Address
	}
	if onlyWallet != nil {
		headerAddr = onlyWallet.Address
		backCB = "wm:" + onlyWallet.ID
		switch filterKind {
		case "PERP":
			title = fmt.Sprintf(`%s <b>Perps · "%s"</b>`, emojiTag(emojiLighter), htmlEsc(onlyWallet.Label))
			cbPrefix = "wb:P:" + onlyWallet.ID
		case "SPOT":
			title = fmt.Sprintf(`%s <b>Spot · "%s"</b>`, emojiTag(emojiLighter), htmlEsc(onlyWallet.Label))
			cbPrefix = "wb:S:" + onlyWallet.ID
		default:
			title = fmt.Sprintf(`%s <b>Lighter Core · "%s"</b>`, emojiTag(emojiLighter), htmlEsc(onlyWallet.Label))
		}
	}

	addrLine := copyAddrHTML(headerAddr)
	if multiWallet {
		addrLine = fmt.Sprintf("%s · %d wallets", copyAddrHTML(headerAddr), len(wallets))
	}
	lines := []string{
		title,
		addrLine,
		balLine,
		"",
	}

	const perPage = 6
	totalPages := maxInt(1, (len(items)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(items), start+perPage)

	var kb [][]tgButton
	if len(items) == 0 {
		lines = append(lines, emptyText)
	} else {
		for i := start; i < end; i++ {
			it := items[i]
			wTag := ""
			if multiWallet {
				wTag = fmt.Sprintf(" [%s]", htmlEsc(it.wallet.Label))
			}
			if it.kind == "PERP" {
				cp := it.pos
				pfx := ""
				eid := ""
				if b.emojis != nil {
					eid = b.emojis.PerpEmojiID(cp.Symbol)
					if eid != "" {
						pfx = customEmojiHTML(eid, "🪙") + " "
					}
				}
				openCB := fmt.Sprintf("mc:%d:15m", cp.MarketID)
				if !it.isActive {
					openCB = fmt.Sprintf("cw:%s:P:%d:15m", it.wallet.ID, cp.MarketID)
				}
				pTotUsd, pTotPct := calcCorePosTotalPnl(&cp)
				subLine := fmt.Sprintf("<b>└</b> Entry %s · Liq %s",
					fmtCoreCardPrice(cp.EntryPrice), fmtCoreCardPrice(cp.LiquidationPrice))
				if it.tpOrd != nil {
					subLine += " · TP " + fmtCoreCardPrice(it.tpOrd.TriggerPrice)
				}
				if it.slOrd != nil {
					subLine += " · SL " + fmtCoreCardPrice(it.slOrd.TriggerPrice)
				}
				lines = append(lines,
					fmt.Sprintf("%s<b>%s %s %.0fX</b>%s · %s (%s %s)",
						pfx, linkBtnHTML(cp.Symbol, openCB),
						cp.Side, math.Max(1, cp.Leverage), wTag,
						fmtCompactUSD(cp.NotionalUsd), fmtSignedMoney(pTotUsd), fmtSignedPct(pTotPct)),
					subLine,
				)
				btnLabel := cp.Symbol
				if !it.isActive {
					btnLabel = fmt.Sprintf("%s (%s)", cp.Symbol, it.wallet.Label)
				}
				kb = append(kb, []tgButton{
					{Text: btnLabel, IconID: eid, CallbackData: openCB},
				})
			} else {
				sh := it.pos
				base := strings.SplitN(sh.Symbol, "/", 2)[0]
				pfx := ""
				eid := ""
				if b.emojis != nil {
					eid = b.emojis.SpotEmojiID(base, "USDC")
					if eid != "" {
						pfx = customEmojiHTML(eid, "🪙") + " "
					}
				}
				openCB := fmt.Sprintf("mc:%d:15m", sh.MarketID)
				if !it.isActive {
					openCB = fmt.Sprintf("cw:%s:S:%d:15m", it.wallet.ID, sh.MarketID)
				}
				lines = append(lines,
					fmt.Sprintf("%s<b>%s</b>%s · %s (%s %s)",
						pfx, linkBtnHTML(sh.Symbol, openCB), wTag,
						fmtCompactUSD(sh.NotionalUsd), fmtSignedMoney(sh.UnrealizedPnlUsd), fmtSignedPct(sh.UnrealizedPnlPct)),
					fmt.Sprintf("<b>└</b> %s %s · Mark %s", fmtQty(sh.SizeBase), htmlEsc(base), fmtCoreCardPrice(sh.MarkPrice)),
				)
				btnLabel := sh.Symbol
				if !it.isActive {
					btnLabel = fmt.Sprintf("%s (%s)", sh.Symbol, it.wallet.Label)
				}
				kb = append(kb, []tgButton{
					{Text: btnLabel, IconID: eid, CallbackData: openCB},
				})
			}
		}
	}

	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "Prev Page", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next Page", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page+1)})
		}
		kb = append(kb, nav)
	}

	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: backCB},
		{Text: "Refresh", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page)},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

// --- LIGHTER EVM POSITIONS (Held EVM tokens across all user wallets ONLY — no market explorer) ---

func (b *Bot) renderLighterEvmView(ctx context.Context, u *TgUser, w *TgWallet, page int) (string, [][]tgButton) {
	return b.renderLighterEvmScopedView(ctx, u, w, nil, page)
}

func (b *Bot) renderLighterEvmScopedView(ctx context.Context, u *TgUser, w *TgWallet, onlyWallet *TgWallet, page int) (string, [][]tgButton) {
	var wallets []TgWallet
	if onlyWallet != nil {
		wallets = []TgWallet{*onlyWallet}
	} else {
		wallets = b.loadUserWallets(u, w)
	}
	multiWallet := onlyWallet == nil && len(wallets) > 1

	overviews := make([]*WalletOverview, len(wallets))
	var wg sync.WaitGroup
	for i, wl := range wallets {
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			overviews[idx], _ = b.eng.GetWalletOverview(ctx, addr)
		}(i, wl.Address)
	}
	wg.Wait()

	var totalWusdc, totalEth, totalPosVal, totalPnl float64
	type evmPosItem struct {
		wallet   TgWallet
		isActive bool
		pos      PortfolioPosition
	}
	var items []evmPosItem
	for i, wl := range wallets {
		ov := overviews[i]
		if ov == nil {
			continue
		}
		totalWusdc += ov.LighterEvm.TotalEvmUsdc
		totalEth += ov.LighterEvm.OnChain.Eth
		isActive := w != nil && wl.ID == w.ID
		for _, p := range ov.Positions {
			if p.Realm == "LIGHTER_CORE" || p.Balance <= 1e-6 {
				continue
			}
			totalPosVal += p.ValueUsdc
			totalPnl += p.UnrealizedPnlUsdc
			items = append(items, evmPosItem{wallet: wl, isActive: isActive, pos: p})
		}
	}

	title := emojiTag(emojiLighter) + " <b>LighterEVM · Positions</b>"
	cbPrefix := "le"
	backCB := "h"
	headerAddr := ""
	if w != nil {
		headerAddr = w.Address
	}
	if onlyWallet != nil {
		title = fmt.Sprintf(`%s <b>LighterEVM · "%s"</b>`, emojiTag(emojiLighter), htmlEsc(onlyWallet.Label))
		cbPrefix = "wb:E:" + onlyWallet.ID
		backCB = "wm:" + onlyWallet.ID
		headerAddr = onlyWallet.Address
	}
	addrLine := copyAddrHTML(headerAddr)
	if multiWallet {
		addrLine = fmt.Sprintf("%s · %d wallets", copyAddrHTML(headerAddr), len(wallets))
	}
	posLine := fmt.Sprintf("Positions: <b>$%s</b>", fmtHomeAmount(totalPosVal))
	if len(items) > 0 && math.Abs(totalPnl) > 0.04 {
		posLine += fmt.Sprintf(" · PNL: <b>%s</b>", fmtSignedMoney(totalPnl))
	}
	lines := []string{
		title,
		addrLine,
		fmt.Sprintf("Balance: %s <b>$%s</b> wUSDC · %.4f ETH", emojiTag(emojiUSDC), fmtHomeAmount(totalWusdc), totalEth),
		posLine,
		"",
	}

	const perPage = 6
	totalPages := maxInt(1, (len(items)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(items), start+perPage)

	var kb [][]tgButton
	if len(items) == 0 {
		lines = append(lines, "No open LighterEVM positions yet")
	} else {
		for i := start; i < end; i++ {
			it := items[i]
			p := it.pos
			wTag := ""
			if multiWallet {
				wTag = fmt.Sprintf(" [%s]", htmlEsc(it.wallet.Label))
			}
			openCB := "t:" + p.LaunchID + ":5m"
			if !it.isActive {
				openCB = "tw:" + it.wallet.ID + ":" + p.LaunchID
			}
			lines = append(lines,
				fmt.Sprintf("<b>%s</b>%s · %s (%s %s)",
					linkBtnHTML(p.Symbol, openCB), wTag,
					fmtWholeMoney(p.ValueUsdc), fmtSignedMoney(p.UnrealizedPnlUsdc), fmtSignedPct(p.UnrealizedPnlPct)),
				fmt.Sprintf("<b>└</b> %s %s · MCap %s", fmtQty(p.Balance), htmlEsc(p.Symbol), fmtCompactUSD(p.MarketCapUsdc)),
			)
			btnLabel := p.Symbol
			if !it.isActive {
				btnLabel = fmt.Sprintf("%s (%s)", p.Symbol, it.wallet.Label)
			}
			kb = append(kb, []tgButton{
				{Text: btnLabel, CallbackData: openCB},
			})
		}
	}

	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "Prev Page", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next Page", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page+1)})
		}
		kb = append(kb, nav)
	}

	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: backCB},
		{Text: "Refresh", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page)},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

// --- LIGHTFUN POSITIONS (Held Launchpad tokens across all user wallets ONLY — no market explorer) ---

func (b *Bot) renderLightFunView(ctx context.Context, u *TgUser, w *TgWallet, page int) (string, [][]tgButton) {
	return b.renderLightFunScopedView(ctx, u, w, nil, page)
}

func (b *Bot) renderLightFunScopedView(ctx context.Context, u *TgUser, w *TgWallet, onlyWallet *TgWallet, page int) (string, [][]tgButton) {
	var wallets []TgWallet
	if onlyWallet != nil {
		wallets = []TgWallet{*onlyWallet}
	} else {
		wallets = b.loadUserWallets(u, w)
	}
	multiWallet := onlyWallet == nil && len(wallets) > 1

	overviews := make([]*WalletOverview, len(wallets))
	var wg sync.WaitGroup
	for i, wl := range wallets {
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			overviews[idx], _ = b.eng.GetWalletOverview(ctx, addr)
		}(i, wl.Address)
	}
	wg.Wait()

	var totalVal, totalPnl float64
	type lfPosItem struct {
		wallet   TgWallet
		isActive bool
		pos      PortfolioPosition
	}
	var items []lfPosItem
	for i, wl := range wallets {
		ov := overviews[i]
		if ov == nil {
			continue
		}
		isActive := w != nil && wl.ID == w.ID
		for _, p := range ov.Positions {
			if p.Balance <= 1e-6 {
				continue
			}
			totalVal += p.ValueUsdc
			totalPnl += p.UnrealizedPnlUsdc
			items = append(items, lfPosItem{wallet: wl, isActive: isActive, pos: p})
		}
	}

	title := emojiTag(emojiLightFun) + " <b>LightFun · Positions</b>"
	cbPrefix := "lf"
	backCB := "h"
	headerAddr := ""
	if w != nil {
		headerAddr = w.Address
	}
	if onlyWallet != nil {
		title = fmt.Sprintf(`%s <b>LightFun · "%s"</b>`, emojiTag(emojiLightFun), htmlEsc(onlyWallet.Label))
		cbPrefix = "wb:L:" + onlyWallet.ID
		backCB = "wm:" + onlyWallet.ID
		headerAddr = onlyWallet.Address
	}
	addrLine := copyAddrHTML(headerAddr)
	if multiWallet {
		addrLine = fmt.Sprintf("%s · %d wallets", copyAddrHTML(headerAddr), len(wallets))
	}
	valLine := fmt.Sprintf("Total Value: <b>$%s</b>", fmtHomeAmount(totalVal))
	if len(items) > 0 && math.Abs(totalPnl) > 0.04 {
		valLine += fmt.Sprintf(" · PNL: <b>%s</b>", fmtSignedMoney(totalPnl))
	}
	lines := []string{
		title,
		addrLine,
		valLine,
		"",
	}

	const perPage = 6
	totalPages := maxInt(1, (len(items)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(items), start+perPage)

	var kb [][]tgButton
	if len(items) == 0 {
		lines = append(lines, "No open LightFun positions yet")
	} else {
		for i := start; i < end; i++ {
			it := items[i]
			p := it.pos
			wTag := ""
			if multiWallet {
				wTag = fmt.Sprintf(" [%s]", htmlEsc(it.wallet.Label))
			}
			openCB := "t:" + p.LaunchID + ":5m"
			if !it.isActive {
				openCB = "tw:" + it.wallet.ID + ":" + p.LaunchID
			}
			lines = append(lines,
				fmt.Sprintf("<b>%s</b>%s · %s (%s %s)",
					linkBtnHTML(p.Symbol, openCB), wTag,
					fmtWholeMoney(p.ValueUsdc), fmtSignedMoney(p.UnrealizedPnlUsdc), fmtSignedPct(p.UnrealizedPnlPct)),
				fmt.Sprintf("<b>└</b> %s %s · MCap %s", fmtQty(p.Balance), htmlEsc(p.Symbol), fmtCompactUSD(p.MarketCapUsdc)),
			)
			btnLabel := p.Symbol
			if !it.isActive {
				btnLabel = fmt.Sprintf("%s (%s)", p.Symbol, it.wallet.Label)
			}
			kb = append(kb, []tgButton{
				{Text: btnLabel, CallbackData: openCB},
			})
		}
	}

	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "Prev Page", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next Page", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page+1)})
		}
		kb = append(kb, nav)
	}

	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: backCB},
		{Text: "Refresh", CallbackData: fmt.Sprintf("%s:%d", cbPrefix, page)},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

// --- MARKETS BROWSER (LightFun Launchpad [EVM + Core] & Lighter EVM [Launchpad + External EVM Tokens]) ---

type marketBrowserRow struct {
	Launch   *LaunchListItem
	External *EvmEcosystemToken
}

func (b *Bot) renderMarkets(realm, filter, sortKey string, page int) (string, [][]tgButton) {
	items, _ := b.eng.ListLaunches("", "", "")

	if realm != "L" {
		realm = "E"
	}

	var launches []LaunchListItem
	launchAddrs := make(map[string]bool, len(items))
	for _, it := range items {
		launchAddrs[strings.ToLower(it.EvmTokenAddress)] = true
		if realm == "L" {
			launches = append(launches, it)
		} else {
			// Lighter EVM: launchpad EVM tokens + external Lighter EVM ERC-20 tokens
			if filter == "X" {
				continue
			}
			if filter == "P" && it.Mode != "EVM_PERP_BACKED" {
				continue
			}
			if filter == "R" && it.Mode != "EVM_CLASSIC_REWARDS" {
				continue
			}
			launches = append(launches, it)
		}
	}

	switch sortKey {
	case "v":
		sort.Slice(launches, func(i, j int) bool { return launches[i].Volume24hUsdc > launches[j].Volume24hUsdc })
	case "n":
		sort.Slice(launches, func(i, j int) bool { return launches[i].CreatedAt > launches[j].CreatedAt })
	default:
		sortKey = "m"
		sort.Slice(launches, func(i, j int) bool { return launches[i].MarketCapUsdc > launches[j].MarketCapUsdc })
	}

	rows := make([]marketBrowserRow, 0, len(launches)+16)
	for i := range launches {
		cp := launches[i]
		rows = append(rows, marketBrowserRow{Launch: &cp})
	}

	if realm == "E" && filter != "L" && filter != "P" && filter != "R" {
		extTokens := b.lighter.GetEvmEcosystemTokens()
		for i := range extTokens {
			et := extTokens[i]
			if launchAddrs[strings.ToLower(et.Address)] {
				continue
			}
			cp := et
			rows = append(rows, marketBrowserRow{External: &cp})
		}
	}

	const perPage = 10
	totalPages := maxInt(1, (len(rows)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(rows), start+perPage)

	header := emojiTag(emojiLighter) + " <b>LighterEVM</b>"
	if realm == "L" {
		header = emojiTag(emojiLightFun) + " <b>LightFun</b>"
	} else {
		switch filter {
		case "L":
			header = emojiTag(emojiLighter) + " <b>LighterEVM · LightFun Tokens</b>"
		case "X":
			header = emojiTag(emojiLighter) + " <b>LighterEVM · External Tokens</b>"
		}
	}

	sortLabel := "Market Cap"
	switch sortKey {
	case "v":
		sortLabel = "24h Volume"
	case "n":
		sortLabel = "Newest"
	}

	lines := []string{
		header,
		"<code>Sorted by " + sortLabel + "</code>",
	}
	if len(rows) == 0 {
		lines = append(lines, "", "No tokens found yet")
	} else {
		lines = append(lines, "")
		for i := start; i < end; i++ {
			row := rows[i]
			if row.Launch != nil {
				it := row.Launch
				tag := ""
				if it.PerpBacking != nil {
					tag = fmt.Sprintf(" · %s %.0fx %s", it.PerpBacking.Direction, it.PerpBacking.Leverage, it.PerpBacking.Symbol)
				} else if it.SpotRewards != nil && it.SpotRewards.Enabled {
					tag = " · " + it.SpotRewards.RewardSymbol + " Yield"
				}
				lines = append(lines,
					fmt.Sprintf("<b>%s</b> %s <code>EVM</code>", linkBtnHTML(it.Symbol, "t:"+it.ID+":5m"), htmlEsc(it.Name)),
					fmt.Sprintf("<b>└</b> MCap <b>%s</b> · Vol %s%s",
						fmtCompactUSD(it.MarketCapUsdc), fmtCompactUSD(it.Volume24hUsdc), htmlEsc(tag)),
				)
			} else if row.External != nil {
				et := row.External
				cbKey := extTokenCallbackKey(et.Address)
				subParts := []string{shortAddress(et.Address)}
				if et.PriceUsd > 0 {
					subParts = append(subParts, fmtCoreCardPrice(et.PriceUsd))
				}
				if et.HoldersCount > 0 {
					subParts = append(subParts, fmt.Sprintf("%d holders", et.HoldersCount))
				}
				lines = append(lines,
					fmt.Sprintf("<b>%s</b> %s <code>EVM</code>", linkBtnHTML(et.Symbol, "et:"+cbKey), htmlEsc(et.Name)),
					fmt.Sprintf("<b>└</b> %s", htmlEsc(strings.Join(subParts, " · "))),
				)
			}
		}
	}

	var kb [][]tgButton
	if !(realm == "E" && filter == "X") {
		kb = append(kb, []tgButton{
			{Text: "MCap", Style: styleIf(sortKey == "m", "success"), CallbackData: fmt.Sprintf("m:%s:%s:m:0", realm, filter)},
			{Text: "Vol", Style: styleIf(sortKey == "v", "success"), CallbackData: fmt.Sprintf("m:%s:%s:v:0", realm, filter)},
			{Text: "New", Style: styleIf(sortKey == "n", "success"), CallbackData: fmt.Sprintf("m:%s:%s:n:0", realm, filter)},
		})
	}

	var itemBtns []tgButton
	for i := start; i < end; i++ {
		row := rows[i]
		if row.Launch != nil {
			itemBtns = append(itemBtns, tgButton{
				Text:         fmt.Sprintf("%s · %s", row.Launch.Symbol, fmtCompactUSD(row.Launch.MarketCapUsdc)),
				CallbackData: "t:" + row.Launch.ID + ":5m",
			})
		} else if row.External != nil {
			label := row.External.Symbol
			if row.External.PriceUsd > 0 {
				label = fmt.Sprintf("%s · %s", row.External.Symbol, fmtPriceShort(row.External.PriceUsd))
			} else if row.External.HoldersCount > 0 {
				label = fmt.Sprintf("%s · %dh", row.External.Symbol, row.External.HoldersCount)
			}
			itemBtns = append(itemBtns, tgButton{
				Text:         label,
				CallbackData: "et:" + extTokenCallbackKey(row.External.Address),
			})
		}
	}
	kb = appendTokenButtonRows(kb, itemBtns)

	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "Prev Page", CallbackData: fmt.Sprintf("m:%s:%s:%s:%d", realm, filter, sortKey, page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next Page", CallbackData: fmt.Sprintf("m:%s:%s:%s:%d", realm, filter, sortKey, page+1)})
		}
		kb = append(kb, nav)
	}

	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "h"},
		{Text: "Refresh", CallbackData: fmt.Sprintf("m:%s:%s:%s:%d", realm, filter, sortKey, page)},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func extTokenCallbackKey(addr string) string {
	low := strings.ToLower(strings.TrimSpace(addr))
	if len(low) > 18 {
		return low[:18]
	}
	return low
}

// --- EXTERNAL LIGHTER EVM ERC-20 TOKEN CARD ---

func (b *Bot) renderExternalEvmTokenCard(ctx context.Context, w *TgWallet, token *EvmEcosystemToken) (string, [][]tgButton) {
	bal := b.lighter.FetchEvmTokenBalance(ctx, token.Address, w.Address, token.Decimals)
	lines := []string{
		fmt.Sprintf("<b>%s | %s</b>", htmlEsc(token.Name), htmlEsc(token.Symbol)),
		copyAddrHTML(token.Address),
		"LighterEVM · External ERC-20",
		fmt.Sprintf(`%s <a href="%s/token/%s">Explorer</a>`, emojiTag(emojiWebsite), b.cfg.EvmExplorerURL, token.Address),
		"",
		emojiTag(emojiSettings) + " <b>Token Data</b>",
	}
	dataRows := []string{
		fmt.Sprintf("Decimals: <b>%d</b> · Holders: <b>%d</b>", token.Decimals, token.HoldersCount),
	}
	if token.TotalSupply > 0 {
		dataRows = append(dataRows, fmt.Sprintf("Total Supply: <b>%s %s</b>", fmtQty(token.TotalSupply), htmlEsc(token.Symbol)))
	}
	if token.PriceUsd > 0 {
		dataRows = append(dataRows, fmt.Sprintf("Reference Price: <b>%s</b>", htmlEsc(fmtCoreCardPrice(token.PriceUsd))))
	}
	lines = append(lines, treeRows(dataRows)...)

	valSuffix := ""
	if token.PriceUsd > 0 && bal > 0 {
		valSuffix = fmt.Sprintf(" (%s)", fmtMoney(bal*token.PriceUsd))
	}
	lines = append(lines, "",
		fmt.Sprintf("%s <b>Your Balance</b> · %s: <b>%s %s</b>%s",
			emojiTag(emojiWallet), htmlEsc(w.Label), fmtQty(bal), htmlEsc(token.Symbol), valSuffix),
	)

	cbKey := extTokenCallbackKey(token.Address)
	kb := [][]tgButton{
		{
			{Text: "Explorer", URL: fmt.Sprintf("%s/token/%s", b.cfg.EvmExplorerURL, token.Address)},
			{Text: "Bridge", CallbackData: "br"},
		},
		{
			{Text: "Back", CallbackData: "le:0"},
			{Text: "Refresh", CallbackData: "et:" + cbKey},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

// --- TOKEN TRADING CARD (Tree layout + embedded PNG chart + custom emoji buttons) ---

type tokenCardView struct {
	Text     string
	TopRows  [][]tgButton
	Rows     [][]tgButton
	ChartPNG []byte
	Symbol   string
}

func (b *Bot) renderTokenCard(ctx context.Context, u *TgUser, w *TgWallet, launchID, tf, note string) (*tokenCardView, error) {
	d, err := b.eng.GetLaunchDetail(launchID)
	if err != nil || d == nil {
		return nil, fmt.Errorf("token not found")
	}
	if tf == "" {
		tf = "5m"
	}

	wallets, _ := b.eng.ListTgWallets(u.TelegramID)
	pos, _ := b.eng.GetPositionForLaunch(w.Address, d.ID)
	hasPos := pos != nil && pos.Balance > 1e-6

	gradPct := math.Min(100, (d.RealUsdcReserve/math.Max(1, d.GraduationTargetUsdc))*100)
	chgPct := 0.0
	if len(d.PriceSeries) >= 2 && d.PriceSeries[0].PriceUsdc > 0 {
		chgPct = ((d.PriceUsdc - d.PriceSeries[0].PriceUsdc) / d.PriceSeries[0].PriceUsdc) * 100
	}

	headerIcon := b.resolveLaunchHeaderIcon(ctx, d)
	headerPrefix := ""
	if headerIcon != "" {
		headerPrefix = headerIcon + " "
	}
	lines := []string{
		fmt.Sprintf("%s<b>%s</b> · %s / USDC", headerPrefix, htmlEsc(d.Symbol), htmlEsc(d.Symbol)),
		copyAddrHTML(d.EvmTokenAddress),
		fmt.Sprintf("Market Cap: <b>%s</b>", htmlEsc(fmtCompactUSD(d.MarketCapUsdc))),
		fmt.Sprintf("Price: <b>%s</b>", htmlEsc(fmtPriceShort(d.PriceUsdc))),
		fmt.Sprintf("24h: %s | 24h Volume: %s", htmlEsc(fmtSignedPct(chgPct)), htmlEsc(fmtCompactUSD(d.Volume24hUsdc))),
		fmt.Sprintf("Liquidity: %s | Holders: %d", htmlEsc(fmtCompactUSD(d.RealUsdcReserve)), d.HoldersCount),
	}
	if d.Graduated || gradPct >= 100 {
		lines = append(lines, "Bonding: <b>Graduated</b> "+emojiTag(emojiConfirm))
	} else {
		lines = append(lines, fmt.Sprintf("Bonding: <b>%.1f%%</b>", gradPct))
	}

	if d.PerpBacking != nil {
		p := d.PerpBacking
		if d.LivePerpTelemetry != nil && p.CollateralUsdc > 0 {
			tel := d.LivePerpTelemetry
			lines = append(lines, fmt.Sprintf("Perp Backing: <b>%s %.0fx %s</b> · PNL <b>%s</b>",
				p.Direction, p.Leverage, htmlEsc(p.Symbol), htmlEsc(fmtSignedMoney(tel.UnrealizedPnlUsdc))))
		} else {
			lines = append(lines, fmt.Sprintf("Perp Backing: <b>%s %.0fx %s</b> · Pool $%.1f / $%.0f",
				p.Direction, p.Leverage, htmlEsc(p.Symbol), p.PendingOpenUsdc, PerpOpenMinUSDC))
		}
	} else if d.SpotRewards != nil && d.SpotRewards.Enabled {
		r := d.SpotRewards
		lines = append(lines, fmt.Sprintf("Spot Rewards: <b>%s</b> · Pool $%.1f · Next %s",
			htmlEsc(r.RewardSymbol), r.PendingPoolUsdc, fmtCountdownMs(r.NextDropAt)))
	}

	var socials []string
	if d.Twitter != nil && strings.TrimSpace(*d.Twitter) != "" {
		tw := strings.TrimPrefix(strings.TrimSpace(*d.Twitter), "@")
		if !strings.HasPrefix(tw, "http") {
			tw = "https://x.com/" + tw
		}
		socials = append(socials, fmt.Sprintf(`<a href="%s">X</a>`, htmlEsc(tw)))
	}
	if d.Website != nil && strings.TrimSpace(*d.Website) != "" {
		socials = append(socials, fmt.Sprintf(`<a href="%s">Website</a>`, htmlEsc(strings.TrimSpace(*d.Website))))
	}
	if d.VaultExplorerURL != "" {
		socials = append(socials, fmt.Sprintf(`<a href="%s">Vault #%d</a>`, htmlEsc(d.VaultExplorerURL), d.MasterAccountIndex))
	}
	if d.StrategyExplorerURL != "" {
		socials = append(socials, fmt.Sprintf(`<a href="%s">Subaccount #%d</a>`, htmlEsc(d.StrategyExplorerURL), d.SubaccountIndex))
	}
	if d.VaultExplorerURL == "" {
		socials = append(socials, fmt.Sprintf(`<a href="%s/address/%s">Explorer</a>`, b.cfg.EvmExplorerURL, d.EvmTokenAddress))
	}
	lines = append(lines, emojiTag(emojiWebsite)+" "+strings.Join(socials, " · "))

	isCore := d.SettlementMode == "CORE_DIRECT"
	usdcIcon := emojiTag(emojiUSDC)
	cBal, eBal := b.eng.GetLiveRealmBalances(ctx, w.Address)
	activeBal := eBal
	balLabel := "LighterEVM USDC"
	if isCore {
		activeBal = cBal
		balLabel = "Lighter Core USDC"
	}
	lines = append(lines,
		"",
		"Wallet: "+copyAddrHTML(w.Address),
		fmt.Sprintf("%s %s: <b>%s</b>", usdcIcon, balLabel, htmlEsc(fmtCoreBalanceUSD(activeBal))),
	)

	if hasPos {
		avgEntryMcap := pos.AvgEntryPriceUsdc * d.TotalSupply
		lines = append(lines,
			fmt.Sprintf("Position: <b>%s %s</b> (Entry %s MC)", fmtQty(pos.Balance), htmlEsc(d.Symbol), htmlEsc(fmtCompactUSD(avgEntryMcap))),
			fmt.Sprintf("Value: <b>%s</b>", htmlEsc(fmtCompactUSD(pos.ValueUsdc))),
			fmt.Sprintf("PNL: <b>%s (%s)</b>", htmlEsc(fmtSignedMoney(pos.UnrealizedPnlUsdc)), htmlEsc(fmtSignedPct(pos.UnrealizedPnlPct))),
		)
	}

	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", note)
	}

	var tfRow []tgButton
	for _, item := range []string{"1m", "5m", "15m", "1h", "1d"} {
		btn := tgButton{Text: item, CallbackData: "t:" + d.ID + ":" + item}
		if item == tf {
			btn.Style = "primary"
		}
		tfRow = append(tfRow, btn)
	}

	var rows [][]tgButton
	sc := u.ScopeSettings("lightfun")
	buyLeft, buyRight := sc.BuyLeft, sc.BuyRight
	rows = append(rows, []tgButton{
		{Text: fmt.Sprintf("BUY %.0f USDC", buyLeft), Style: "success", CallbackData: fmt.Sprintf("qb:%s:%.0f", d.ID, buyLeft)},
		{Text: fmt.Sprintf("BUY %.0f USDC", buyRight), Style: "success", CallbackData: fmt.Sprintf("qb:%s:%.0f", d.ID, buyRight)},
		{Text: "BUY X USDC", Style: "success", CallbackData: "xb:" + d.ID},
	})

	if hasPos {
		sellLeft, sellRight := sc.SellLeft, sc.SellRight
		rows = append(rows, []tgButton{
			{Text: fmt.Sprintf("SELL %d%%", sellLeft), Style: "danger", CallbackData: fmt.Sprintf("qs:%s:%d", d.ID, sellLeft)},
			{Text: fmt.Sprintf("SELL %d%%", sellRight), Style: "danger", CallbackData: fmt.Sprintf("qs:%s:%d", d.ID, sellRight)},
			{Text: "SELL X %", Style: "danger", CallbackData: "xs:" + d.ID},
		})
	}

	utilRow := []tgButton{
		{Text: fmt.Sprintf("Slip %d%%", slippageWholePct(sc.SlippageBps)), IconID: emojiSettings, CallbackData: "tsl:" + d.ID + ":" + tf},
	}
	if hasPos {
		utilRow = append(utilRow, tgButton{Text: "PNL Card", CallbackData: "pc:" + d.ID})
	}
	if pageURL := b.launchPageURL(d); pageURL != "" {
		utilRow = append(utilRow, tgButton{Text: "Open Web", IconID: emojiLightFun, URL: pageURL})
	}
	rows = append(rows, utilRow)

	if len(wallets) > 1 {
		var wRow []tgButton
		for _, wl := range wallets {
			btn := tgButton{Text: wl.Label, IconID: emojiWallet, CallbackData: "tw:" + wl.ID + ":" + d.ID}
			if wl.ID == w.ID {
				btn.Style = "success"
			}
			wRow = append(wRow, btn)
		}
		rows = append(rows, wRow)
	}

	rows = append(rows, []tgButton{
		{Text: "Back", CallbackData: "lf:0"},
		{Text: "Refresh", CallbackData: "t:" + d.ID + ":" + tf},
		{Text: "Close", CallbackData: "del"},
	})

	avgEntry := 0.0
	if hasPos {
		avgEntry = pos.AvgEntryPriceUsdc
	}
	var iconImg = b.resolveLaunchChartAvatar(ctx, d)
	chartPNG, _ := RenderTokenChartWithIconPNG(d, avgEntry, iconImg, tf)

	return &tokenCardView{
		Text:     strings.Join(lines, "\n"),
		TopRows:  [][]tgButton{tfRow},
		Rows:     rows,
		ChartPNG: chartPNG,
		Symbol:   d.Symbol,
	}, nil
}

// --- QUICK PRICE CARD (/p or /price or group /chart) ---

func (b *Bot) renderQuickPriceCard(ctx context.Context, d *LaunchDetail, isGroup bool) (string, [][]tgButton) {
	gradPct := math.Min(100, (d.RealUsdcReserve/math.Max(1, d.GraduationTargetUsdc))*100)
	chgPct := 0.0
	if len(d.PriceSeries) >= 2 && d.PriceSeries[0].PriceUsdc > 0 {
		chgPct = ((d.PriceUsdc - d.PriceSeries[0].PriceUsdc) / d.PriceSeries[0].PriceUsdc) * 100
	}
	headerIcon := b.resolveLaunchHeaderIcon(ctx, d)
	headerPrefix := ""
	if headerIcon != "" {
		headerPrefix = headerIcon + " "
	}
	lines := []string{
		fmt.Sprintf("%s<b>%s</b> · %s", headerPrefix, htmlEsc(d.Symbol), htmlEsc(d.Name)),
		copyAddrHTML(d.EvmTokenAddress),
		fmt.Sprintf("Market Cap: <b>%s</b>", htmlEsc(fmtCompactUSD(d.MarketCapUsdc))),
		fmt.Sprintf("24h: %s | 24h Volume: %s", htmlEsc(fmtSignedPct(chgPct)), htmlEsc(fmtCompactUSD(d.Volume24hUsdc))),
		fmt.Sprintf("Liquidity: %s | Holders: %d", htmlEsc(fmtCompactUSD(d.RealUsdcReserve)), d.HoldersCount),
	}
	if d.Graduated || gradPct >= 100 {
		lines = append(lines, "Bonding: <b>Graduated</b> "+emojiTag(emojiConfirm))
	} else {
		lines = append(lines, fmt.Sprintf("Bonding: <b>%.1f%%</b>", gradPct))
	}

	var kb [][]tgButton
	if isGroup {
		tokenEmojiID := b.resolveLaunchHeaderEmojiID(d)
		buyBtn := tgButton{
			Text:   "Buy " + d.Symbol,
			IconID: tokenEmojiID,
			Style:  "primary",
			URL:    fmt.Sprintf("https://t.me/%s?start=tok_%s", b.botUsername, d.ID),
		}
		if tokenEmojiID != "" {
			buyBtn.RichHTML = fmt.Sprintf("Buy %s %s", customEmojiHTML(tokenEmojiID, "🪙"), htmlEsc(d.Symbol))
		}
		row := []tgButton{buyBtn}
		if pageURL := b.launchPageURL(d); pageURL != "" {
			row = append(row, tgButton{
				Text:   "Open Web",
				IconID: emojiLightFun,
				URL:    pageURL,
			})
		}
		kb = [][]tgButton{row}
	} else {
		kb = [][]tgButton{{
			{Text: "Trade " + d.Symbol, IconID: emojiWallet, Style: "primary", CallbackData: "t:" + d.ID + ":5m"},
			{Text: "Close", CallbackData: "del"},
		}}
	}
	return strings.Join(lines, "\n"), kb
}

// --- POSITIONS (/positions — strictly open Perps, LighterEVM & LightFun holdings; NO Spot) ---

func (b *Bot) renderPortfolio(ctx context.Context, u *TgUser, w *TgWallet, page int) (string, [][]tgButton) {
	wallets := b.loadUserWallets(u, w)

	type walletBundle struct {
		ov   *WalletOverview
		core *CorePortfolio
	}
	bundles := make([]walletBundle, len(wallets))
	enabledWallets := make([]bool, len(wallets))
	enabledCount := 0
	var wg sync.WaitGroup
	for i, wl := range wallets {
		if !b.isPositionsWalletEnabled(u.TelegramID, wl.ID) {
			continue
		}
		enabledWallets[i] = true
		enabledCount++
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			var ov *WalletOverview
			var cp *CorePortfolio
			var inner sync.WaitGroup
			inner.Add(2)
			go func() {
				defer inner.Done()
				ov, _ = b.eng.GetWalletOverview(ctx, addr)
			}()
			go func() {
				defer inner.Done()
				cp, _ = b.eng.GetCorePortfolio(ctx, addr)
			}()
			inner.Wait()
			bundles[idx] = walletBundle{ov: ov, core: cp}
		}(i, wl.Address)
	}
	wg.Wait()

	type openPosRow struct {
		symbol   string
		valueUsd float64
		pnlPct   float64
		openCB   string
	}
	var items []openPosRow
	var totalHoldings float64

	for i, wl := range wallets {
		if !enabledWallets[i] {
			continue
		}
		bd := bundles[i]
		isActive := w != nil && wl.ID == w.ID

		// 1. Open Perps positions (Spot holdings intentionally excluded)
		if bd.core != nil {
			for _, cp := range bd.core.PerpPositions {
				if cp.SizeBase <= 1e-10 {
					continue
				}
				pTotUsd, pTotPct := calcCorePosTotalPnl(&cp)
				val := math.Max(0, cp.MarginUsd+pTotUsd)
				if cp.MarginUsd <= 0 {
					val = cp.NotionalUsd
				}
				openCB := fmt.Sprintf("mc:%d:15m", cp.MarketID)
				if !isActive {
					openCB = fmt.Sprintf("cw:%s:P:%d:15m", wl.ID, cp.MarketID)
				}
				totalHoldings += val
				items = append(items, openPosRow{
					symbol:   cp.Symbol,
					valueUsd: val,
					pnlPct:   pTotPct,
					openCB:   openCB,
				})
			}
		}

		// 2. Open LighterEVM & LightFun token positions
		if bd.ov != nil {
			for _, p := range bd.ov.Positions {
				if p.Balance <= 1e-6 {
					continue
				}
				openCB := "t:" + p.LaunchID + ":5m"
				if !isActive {
					openCB = "tw:" + wl.ID + ":" + p.LaunchID
				}
				totalHoldings += p.ValueUsdc
				items = append(items, openPosRow{
					symbol:   p.Symbol,
					valueUsd: p.ValueUsdc,
					pnlPct:   p.UnrealizedPnlPct,
					openCB:   openCB,
				})
			}
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		return items[i].valueUsd > items[j].valueUsd
	})

	const perPage = 10
	totalPages := maxInt(1, (len(items)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(items), start+perPage)

	lines := []string{
		fmt.Sprintf("Your total holdings <b>%s</b>", fmtPositionsWholeUSD(totalHoldings)),
		"",
	}
	if enabledCount == 0 {
		lines = append(lines, "No wallets selected")
	} else if len(items) == 0 {
		lines = append(lines, "No open positions yet")
	} else {
		for i := start; i < end; i++ {
			it := items[i]
			lines = append(lines, fmt.Sprintf("<b>%s</b> - %s %s",
				linkBtnHTML(it.symbol, it.openCB),
				fmtPositionsWholeUSD(it.valueUsd),
				fmtPositionsPnL(it.pnlPct),
			))
		}
	}

	var kb [][]tgButton
	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "Prev Page", CallbackData: fmt.Sprintf("pf:%d", page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next Page", CallbackData: fmt.Sprintf("pf:%d", page+1)})
		}
		kb = append(kb, nav)
	}

	// Bottom wallet filter buttons: all wallets active (green) by default; tap to toggle on/off.
	if len(wallets) > 0 {
		cols := 3
		if len(wallets) == 4 {
			cols = 2
		}
		var wRow []tgButton
		for i, wl := range wallets {
			wRow = append(wRow, tgButton{
				Text:         wl.Label,
				IconID:       emojiWallet,
				Style:        styleIf(enabledWallets[i], "success"),
				CallbackData: fmt.Sprintf("pfw:%s:%d", wl.ID, page),
			})
			if len(wRow) == cols {
				kb = append(kb, wRow)
				wRow = nil
			}
		}
		if len(wRow) > 0 {
			kb = append(kb, wRow)
		}
	}

	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "h"},
		{Text: "Refresh", CallbackData: fmt.Sprintf("pf:%d", page)},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

// --- WALLETS (/wallets & /wallet) ---

func (b *Bot) renderWallets(ctx context.Context, u *TgUser, note string) (string, [][]tgButton) {
	wallets, _ := b.eng.ListTgWallets(u.TelegramID)
	if len(wallets) > 1 && u.ActiveWalletID != "" {
		ordered := make([]TgWallet, 0, len(wallets))
		for _, wl := range wallets {
			if wl.ID == u.ActiveWalletID {
				ordered = append(ordered, wl)
			}
		}
		for _, wl := range wallets {
			if wl.ID != u.ActiveWalletID {
				ordered = append(ordered, wl)
			}
		}
		wallets = ordered
	}

	overviews := make([]*WalletOverview, len(wallets))
	var wg sync.WaitGroup
	for i, wl := range wallets {
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			overviews[idx], _ = b.eng.GetWalletOverview(ctx, addr)
		}(i, wl.Address)
	}
	wg.Wait()

	lines := []string{
		emojiTag(emojiWallet) + " <b>Manage your wallets</b>",
		"",
	}
	total := 0.0
	for i, wl := range wallets {
		_, _, _, _, val := b.computeWalletBuckets(overviews[i])
		total += val

		prefix := ""
		action := " " + linkBtnHTML("Set active", "ws:"+wl.ID)
		if wl.ID == u.ActiveWalletID {
			prefix = emojiTag(emojiConfirm) + " "
			action = ""
		}
		if i > 0 {
			lines = append(lines, "---------------------")
		}
		walletLink := linkBtnHTML(fmt.Sprintf(`"%s"`, wl.Label), "wm:"+wl.ID)
		title := fmt.Sprintf(`%s<b>%s</b> - %s%s`, prefix, walletLink, fmtWholeMoney(val), action)
		lines = append(lines,
			title,
			copyAddrHTML(wl.Address),
		)
	}
	if len(wallets) > 1 {
		lines = append(lines, "---------------------", "Total "+fmtWholeMoney(total))
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Add wallet", CallbackData: "wa"},
			{Text: "Delete wallet", CallbackData: "wdl"},
		},
		{
			{Text: "Refresh", CallbackData: "wl"},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderWalletManage(ctx context.Context, u *TgUser, target *TgWallet, note string) (string, [][]tgButton) {
	if target == nil {
		return b.renderWallets(ctx, u, "Wallet not found.")
	}
	ov, _ := b.eng.GetWalletOverview(ctx, target.Address)
	spot, perps, evm, lightFun, total := b.computeWalletBuckets(ov)

	lines := []string{
		fmt.Sprintf(`<b>"%s" wallet</b> · %s`, htmlEsc(target.Label), copyAddrHTML(target.Address)),
		"",
		"Total holdings $" + fmtHomeAmount(total),
		"-------------",
		linkBtnHTML("Spot", "wb:S:"+target.ID+":0") + ": $" + fmtHomeAmount(spot),
		linkBtnHTML("Perps", "wb:P:"+target.ID+":0") + ": $" + fmtHomeAmount(perps),
		linkBtnHTML("EVM", "wb:E:"+target.ID+":0") + ": $" + fmtHomeAmount(evm),
		linkBtnHTML("LightFun", "wb:L:"+target.ID+":0") + ": $" + fmtHomeAmount(lightFun),
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Bridge", CallbackData: "wbr:" + target.ID},
			{Text: "Send", CallbackData: "wsnd:" + target.ID},
		},
	}
	if !target.IsWatchOnly {
		kb = append(kb, []tgButton{
			{Text: "Export private key", CallbackData: "we:" + target.ID},
		})
	}
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "wl"},
		{Text: "Refresh", CallbackData: "wm:" + target.ID},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderAddWalletMenu(u *TgUser) (string, [][]tgButton) {
	wallets, _ := b.eng.ListTgWallets(u.TelegramID)
	if len(wallets) >= MaxWalletsPerUser {
		lines := []string{
			emojiTag(emojiWallet) + " <b>Add wallet</b>",
			"",
			fmt.Sprintf("Maximum of %d wallets reached. Delete an unused wallet first.", MaxWalletsPerUser),
		}
		return strings.Join(lines, "\n"), [][]tgButton{
			{
				{Text: "Back", CallbackData: "wl"},
				{Text: "Close", CallbackData: "del"},
			},
		}
	}

	lines := []string{
		emojiTag(emojiWallet) + " <b>Add wallet</b>",
		"",
		"Choose how you want to add a wallet:",
	}
	kb := [][]tgButton{
		{
			{Text: "Create wallet", Style: "primary", CallbackData: "wn"},
			{Text: "Import key", Style: "primary", CallbackData: "wi"},
		},
		{
			{Text: "Back", CallbackData: "wl"},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderDeleteWalletMenu(u *TgUser) (string, [][]tgButton) {
	wallets, _ := b.eng.ListTgWallets(u.TelegramID)
	var deletable []TgWallet
	for _, wl := range wallets {
		if wl.ID != u.ActiveWalletID {
			deletable = append(deletable, wl)
		}
	}
	lines := []string{
		emojiTag(emojiDelete) + " <b>Delete wallet</b>",
		"",
	}
	var kb [][]tgButton
	if len(deletable) == 0 {
		lines = append(lines, "Add another wallet or switch active wallet before deleting.")
	} else {
		lines = append(lines, "Select a wallet to remove. Export its private key first if needed:")
		for _, wl := range deletable {
			kb = append(kb, []tgButton{{
				Text:         fmt.Sprintf(`Delete "%s" (%s)`, wl.Label, shortAddress(wl.Address)),
				Style:        "danger",
				CallbackData: "wd:" + wl.ID,
			}})
		}
	}
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "wl"},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func resolveDefaultSendRoute(fromArg string, spotUsdc, perpsUsdc float64) string {
	switch strings.ToUpper(strings.TrimSpace(fromArg)) {
	case "S", "SPOT":
		return "SPOT"
	case "P", "PERPS":
		return "PERPS"
	}
	if spotUsdc > 0 && perpsUsdc <= 0 {
		return "SPOT"
	}
	if perpsUsdc > 0 && spotUsdc <= 0 {
		return "PERPS"
	}
	if spotUsdc > perpsUsdc {
		return "SPOT"
	}
	return "PERPS"
}

func (b *Bot) appendSendWalletRows(kb [][]tgButton, wallets []TgWallet, selectedID string, cbPrefix, cbSuffix string) [][]tgButton {
	sendable := make([]TgWallet, 0, len(wallets))
	for _, wl := range wallets {
		if !wl.IsWatchOnly {
			sendable = append(sendable, wl)
		}
	}
	if len(sendable) == 0 {
		return kb
	}
	cols := 3
	if len(sendable) == 4 {
		cols = 2
	}
	var wRow []tgButton
	for _, wl := range sendable {
		wRow = append(wRow, tgButton{
			Text:         wl.Label,
			IconID:       emojiWallet,
			Style:        styleIf(wl.ID == selectedID, "success"),
			CallbackData: cbPrefix + wl.ID + cbSuffix,
		})
		if len(wRow) == cols {
			kb = append(kb, wRow)
			wRow = nil
		}
	}
	if len(wRow) > 0 {
		kb = append(kb, wRow)
	}
	return kb
}

func (b *Bot) renderWalletSend(ctx context.Context, u *TgUser, target *TgWallet, note string) (string, [][]tgButton) {
	wallets := b.loadUserWallets(u, target)
	ov, _ := b.eng.GetWalletOverview(ctx, target.Address)
	spot, perps, _, _, _ := b.computeWalletBuckets(ov)
	usdc := emojiTag(emojiUSDC)
	lines := []string{
		fmt.Sprintf(`%s <b>Send USDC · "%s"</b>`, emojiTag(emojiSend), htmlEsc(target.Label)),
		copyAddrHTML(target.Address),
		"",
		fmt.Sprintf("Perps: %s $%s · Spot: %s $%s", usdc, fmtHomeAmount(perps), usdc, fmtHomeAmount(spot)),
		"",
		"Choose transfer type:",
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}
	kb := [][]tgButton{
		{
			{Text: "Spot ⇄ Perps", IconID: emojiBridge, Style: "primary", CallbackData: "wsr:" + target.ID + ":auto"},
			{Text: "To Another Wallet", IconID: emojiSend, Style: "primary", CallbackData: "wsa:" + target.ID + ":auto"},
		},
	}
	kb = b.appendSendWalletRows(kb, wallets, target.ID, "wsnd:", "")
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "wm:" + target.ID},
		{Text: "Refresh", CallbackData: "wsnd:" + target.ID},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderWalletSendRoute(ctx context.Context, u *TgUser, target *TgWallet, fromArg, note string) (string, [][]tgButton, string) {
	wallets := b.loadUserWallets(u, target)
	ov, _ := b.eng.GetWalletOverview(ctx, target.Address)
	spot, perps, _, _, _ := b.computeWalletBuckets(ov)
	from := resolveDefaultSendRoute(fromArg, spot, perps)
	fromCode := "P"
	dirText := "You are sending from <b>Perps</b> to <b>Spot</b>"
	if from == "SPOT" {
		fromCode = "S"
		dirText = "You are sending from <b>Spot</b> to <b>Perps</b>"
	}
	usdc := emojiTag(emojiUSDC)
	lines := []string{
		fmt.Sprintf(`%s <b>Spot ⇄ Perps · "%s"</b>`, emojiTag(emojiSend), htmlEsc(target.Label)),
		copyAddrHTML(target.Address),
		"",
		fmt.Sprintf("Perps: %s $%s · Spot: %s $%s", usdc, fmtHomeAmount(perps), usdc, fmtHomeAmount(spot)),
		"",
		dirText,
	}
	if ov != nil && ov.LighterCore.OnChain.AccountTradingMode == 1 {
		lines = append(lines, "<i>Unified Lighter Balance is ON — Spot USDC is shared with Perps.</i>")
	}
	lines = append(lines, "", "Select % or send USDC amount (e.g. <code>50</code>):")
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Send From Spot", IconID: emojiLighter, Style: styleIf(from == "SPOT", "success"), CallbackData: "wsr:" + target.ID + ":S"},
			{Text: "Send From Perps", IconID: emojiLighter, Style: styleIf(from == "PERPS", "success"), CallbackData: "wsr:" + target.ID + ":P"},
		},
		{
			{Text: "25%", CallbackData: fmt.Sprintf("wsrx:%s:%s:25", target.ID, fromCode)},
			{Text: "50%", CallbackData: fmt.Sprintf("wsrx:%s:%s:50", target.ID, fromCode)},
			{Text: "100%", Style: "primary", CallbackData: fmt.Sprintf("wsrx:%s:%s:100", target.ID, fromCode)},
			{Text: "Custom", CallbackData: fmt.Sprintf("wsrx:%s:%s:X", target.ID, fromCode)},
		},
	}
	kb = b.appendSendWalletRows(kb, wallets, target.ID, "wsr:", ":auto")
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "wsnd:" + target.ID},
		{Text: "Refresh", CallbackData: "wsr:" + target.ID + ":" + fromCode},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb, fromCode
}

func (b *Bot) renderWalletSendExternal(ctx context.Context, u *TgUser, target *TgWallet, fromArg, note string) (string, [][]tgButton, string) {
	wallets := b.loadUserWallets(u, target)
	ov, _ := b.eng.GetWalletOverview(ctx, target.Address)
	spot, perps, _, _, _ := b.computeWalletBuckets(ov)
	from := resolveDefaultSendRoute(fromArg, spot, perps)
	fromCode := "P"
	fromLabel := "Perps"
	if from == "SPOT" {
		fromCode = "S"
		fromLabel = "Spot"
	}
	usdc := emojiTag(emojiUSDC)
	lines := []string{
		fmt.Sprintf(`%s <b>Send USDC · "%s"</b>`, emojiTag(emojiSend), htmlEsc(target.Label)),
		copyAddrHTML(target.Address),
		"",
		fmt.Sprintf("Perps: %s $%s · Spot: %s $%s", usdc, fmtHomeAmount(perps), usdc, fmtHomeAmount(spot)),
		"",
		fmt.Sprintf("You are sending from <b>%s</b> to another Lighter account.", fromLabel),
		fmt.Sprintf("If you want to withdraw from Lighter, %s.", linkBtnHTML("click here", "bro:"+target.ID)),
		"",
		"Send <code>0xRecipient AMOUNT</code> (e.g. <code>0x1234... 50</code>):",
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Send From Spot", IconID: emojiLighter, Style: styleIf(from == "SPOT", "success"), CallbackData: "wsa:" + target.ID + ":S"},
			{Text: "Send From Perps", IconID: emojiLighter, Style: styleIf(from == "PERPS", "success"), CallbackData: "wsa:" + target.ID + ":P"},
		},
	}

	// Quick destination shortcuts for user's other bot wallets
	var dstRow []tgButton
	for _, wl := range wallets {
		if wl.ID == target.ID {
			continue
		}
		dstRow = append(dstRow, tgButton{
			Text:         fmt.Sprintf(`To "%s"`, wl.Label),
			IconID:       emojiSend,
			CallbackData: fmt.Sprintf("wsat:%s:%s:%s", target.ID, fromCode, wl.ID),
		})
		if len(dstRow) == 2 {
			kb = append(kb, dstRow)
			dstRow = nil
		}
	}
	if len(dstRow) > 0 {
		kb = append(kb, dstRow)
	}

	kb = append(kb, []tgButton{
		{Text: "Enter 0x & Amount", IconID: emojiSend, Style: "primary", CallbackData: fmt.Sprintf("wsax:%s:%s", target.ID, fromCode)},
	})
	kb = b.appendSendWalletRows(kb, wallets, target.ID, "wsa:", ":auto")
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "wsnd:" + target.ID},
		{Text: "Refresh", CallbackData: "wsa:" + target.ID + ":" + fromCode},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb, fromCode
}

// --- FUNDS / BRIDGE (Bridge In / Bridge Out) ---

func (b *Bot) renderBridge(ctx context.Context, w *TgWallet, note string) (string, [][]tgButton) {
	return b.renderBridgeMenu(ctx, w, "h", "br", note)
}

func (b *Bot) renderBridgeMenu(ctx context.Context, target *TgWallet, backCB, refreshCB, note string) (string, [][]tgButton) {
	ov, _ := b.eng.GetWalletOverview(ctx, target.Address)
	spot, perps, _, _, _ := b.computeWalletBuckets(ov)
	var evmEth, evmWusdc float64
	if ov != nil {
		evmEth = ov.LighterEvm.OnChain.Eth
		evmWusdc = ov.LighterEvm.OnChain.WUsdc
	}
	usdc := emojiTag(emojiUSDC)
	lines := []string{
		fmt.Sprintf(`%s <b>Bridge · "%s"</b>`, emojiTag(emojiBridge), htmlEsc(target.Label)),
		copyAddrHTML(target.Address),
		"",
		fmt.Sprintf("Perps: %s $%s · Spot: %s $%s", usdc, fmtHomeAmount(perps), usdc, fmtHomeAmount(spot)),
		fmt.Sprintf("LighterEVM: %s $%s wUSDC · %.4f ETH", usdc, fmtHomeAmount(evmWusdc), evmEth),
		"",
		"Choose bridge direction:",
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Bridge In", Style: "success", CallbackData: "bri:" + target.ID},
			{Text: "Bridge Out", Style: "primary", CallbackData: "bro:" + target.ID},
		},
		{
			{Text: "Back", CallbackData: backCB},
			{Text: "Refresh", CallbackData: refreshCB},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

func resolveBridgeInDest(destArg string) (code, label string) {
	switch strings.ToUpper(strings.TrimSpace(destArg)) {
	case "S", "SPOT":
		return "S", "Lighter Spot"
	case "E", "EVM":
		return "E", "LighterEVM"
	default:
		return "P", "Lighter Perps"
	}
}

func resolveBridgeOutSource(srcArg string, perps, spot, evm float64) (code, label string) {
	switch strings.ToUpper(strings.TrimSpace(srcArg)) {
	case "P", "PERPS":
		return "P", "Lighter Perps"
	case "S", "SPOT":
		return "S", "Lighter Spot"
	case "E", "EVM":
		return "E", "LighterEVM"
	}
	if perps > 0.005 {
		return "P", "Lighter Perps"
	}
	if spot > 0.005 {
		return "S", "Lighter Spot"
	}
	if evm > 0.005 {
		return "E", "LighterEVM"
	}
	return "P", "Lighter Perps"
}

func (b *Bot) renderBridgeIn(ctx context.Context, u *TgUser, target *TgWallet, destArg, note string) (string, [][]tgButton) {
	wallets := b.loadUserWallets(u, target)
	ov, _ := b.eng.GetWalletOverview(ctx, target.Address)
	spot, perps, _, _, _ := b.computeWalletBuckets(ov)
	var evmEth, evmWusdc float64
	if ov != nil {
		evmEth = ov.LighterEvm.OnChain.Eth
		evmWusdc = ov.LighterEvm.OnChain.WUsdc
	}
	destCode, destLabel := resolveBridgeInDest(destArg)
	usdc := emojiTag(emojiUSDC)

	hint := "Select source chain"
	if destCode == "E" {
		hint = "Send wUSDC / ETH on LighterEVM to your wallet above, or bridge USDC from Lighter Core:"
	}
	lines := []string{
		fmt.Sprintf(`%s <b>Bridge In · "%s"</b>`, emojiTag(emojiBridge), htmlEsc(target.Label)),
		copyAddrHTML(target.Address),
		"",
		fmt.Sprintf("Perps: %s $%s · Spot: %s $%s", usdc, fmtHomeAmount(perps), usdc, fmtHomeAmount(spot)),
		fmt.Sprintf("EVM: %s $%s wUSDC · %.4f ETH", usdc, fmtHomeAmount(evmWusdc), evmEth),
		"",
		fmt.Sprintf("You are bridging in to <b>%s</b>.", destLabel),
		hint,
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Perps", IconID: emojiLighter, Style: styleIf(destCode == "P", "success"), CallbackData: "bri:" + target.ID + ":P"},
			{Text: "Spot", IconID: emojiLighter, Style: styleIf(destCode == "S", "success"), CallbackData: "bri:" + target.ID + ":S"},
			{Text: "EVM", IconID: emojiLighter, Style: styleIf(destCode == "E", "success"), CallbackData: "bri:" + target.ID + ":E"},
		},
	}

	if destCode == "E" {
		kb = append(kb, []tgButton{
			{Text: "Core → EVM", Style: "primary", CallbackData: "bg:CE:X:" + target.ID},
		})
	} else {
		nets := b.lighter.GetDepositNetworks(ctx)
		for i := 0; i < len(nets); i += 2 {
			row := []tgButton{{
				Text:         nets[i].Name,
				CallbackData: fmt.Sprintf("brd:%s:%s:%s", nets[i].ChainID, target.ID, destCode),
			}}
			if i+1 < len(nets) {
				row = append(row, tgButton{
					Text:         nets[i+1].Name,
					CallbackData: fmt.Sprintf("brd:%s:%s:%s", nets[i+1].ChainID, target.ID, destCode),
				})
			}
			kb = append(kb, row)
		}
	}

	kb = b.appendSendWalletRows(kb, wallets, target.ID, "bri:", ":"+destCode)
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "wbr:" + target.ID},
		{Text: "Refresh", CallbackData: "bri:" + target.ID + ":" + destCode},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderBridgeOut(ctx context.Context, u *TgUser, target *TgWallet, srcArg, note string) (string, [][]tgButton) {
	wallets := b.loadUserWallets(u, target)
	ov, _ := b.eng.GetWalletOverview(ctx, target.Address)
	spot, perps, _, _, _ := b.computeWalletBuckets(ov)
	var evmEth, evmWusdc float64
	if ov != nil {
		evmEth = ov.LighterEvm.OnChain.Eth
		evmWusdc = ov.LighterEvm.OnChain.WUsdc
	}
	srcCode, srcLabel := resolveBridgeOutSource(srcArg, perps, spot, evmWusdc)
	usdc := emojiTag(emojiUSDC)

	targetLine := fmt.Sprintf("You are bridging out from <b>%s</b> to Ethereum", srcLabel)
	if srcCode == "E" {
		targetLine = fmt.Sprintf("You are bridging out from <b>%s</b> to Lighter Core", srcLabel)
	}
	lines := []string{
		fmt.Sprintf(`%s <b>Bridge Out · "%s"</b>`, emojiTag(emojiBridge), htmlEsc(target.Label)),
		copyAddrHTML(target.Address),
		"",
		fmt.Sprintf("Perps: %s $%s · Spot: %s $%s", usdc, fmtHomeAmount(perps), usdc, fmtHomeAmount(spot)),
		fmt.Sprintf("EVM: %s $%s wUSDC · %.4f ETH", usdc, fmtHomeAmount(evmWusdc), evmEth),
		"",
		targetLine,
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Perps", IconID: emojiLighter, Style: styleIf(srcCode == "P", "success"), CallbackData: "bro:" + target.ID + ":P"},
			{Text: "Spot", IconID: emojiLighter, Style: styleIf(srcCode == "S", "success"), CallbackData: "bro:" + target.ID + ":S"},
			{Text: "EVM", IconID: emojiLighter, Style: styleIf(srcCode == "E", "success"), CallbackData: "bro:" + target.ID + ":E"},
		},
	}

	switch srcCode {
	case "S":
		kb = append(kb, []tgButton{{Text: "Withdraw Spot → Ethereum", Style: "primary", CallbackData: "wwo:S:" + target.ID}})
	case "E":
		kb = append(kb, []tgButton{{Text: "Bridge EVM → Core", Style: "primary", CallbackData: "bg:EC:X:" + target.ID}})
	default:
		kb = append(kb, []tgButton{{Text: "Withdraw Perps → Ethereum", Style: "primary", CallbackData: "wwo:P:" + target.ID}})
	}

	kb = b.appendSendWalletRows(kb, wallets, target.ID, "bro:", ":auto")
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "wbr:" + target.ID},
		{Text: "Refresh", CallbackData: "bro:" + target.ID + ":" + srcCode},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

// --- SETTINGS (Chainzy-style: Main -> Trade Settings [Lighter Core / LighterEVM / LightFun] + General Settings) ---

func slippageWholePct(bps int) int {
	pct := int(math.Round(float64(bps) / 100.0))
	if pct < 1 {
		pct = 1
	}
	if pct > 50 {
		pct = 50
	}
	return pct
}

func settingsScopeDisplay(scope string) (label string, icon string) {
	switch normalizeSettingsScopeName(scope) {
	case "evm":
		return "LighterEVM", emojiTag(emojiLighter)
	case "lightfun":
		return "LightFun", emojiTag(emojiLightFun)
	default:
		return "Lighter Core", emojiTag(emojiLighter)
	}
}

func (b *Bot) renderSettings(u *TgUser, note string) (string, [][]tgButton) {
	return b.renderSettingsMain(note)
}

func (b *Bot) renderSettingsMain(note string) (string, [][]tgButton) {
	lines := []string{
		emojiTag(emojiSettings) + " <b>Settings</b>",
		"Choose a section.",
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}
	kb := [][]tgButton{
		{{Text: "Trade Settings", IconID: emojiWallet, CallbackData: "st:trade:core"}},
		{{Text: "General Settings", IconID: emojiSettings, CallbackData: "st:general"}},
		{
			{Text: "Back", CallbackData: "h"},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderSettingsTrade(ctx context.Context, u *TgUser, w *TgWallet, scope, note string) (string, [][]tgButton) {
	scope = normalizeSettingsScopeName(scope)
	sc := u.ScopeSettings(scope)
	slipPct := slippageWholePct(sc.SlippageBps)
	scopeLabel, scopeIcon := settingsScopeDisplay(scope)
	usdc := emojiTag(emojiUSDC)

	unifiedOn := false
	accountActivated := false
	walletLabel := ""
	if scope == "core" && w != nil {
		walletLabel = w.Label
		snap := b.lighter.FetchCoreAccount(ctx, w.Address)
		accountActivated = snap.Found && snap.Source == "MAINNET_CORE" && snap.AccountIndex > 0
		unifiedOn = accountActivated && snap.AccountTradingMode == 1
	}

	lines := []string{
		emojiTag(emojiSettings) + " <b>Trade Settings</b>",
		"",
		fmt.Sprintf("Active: %s <b>%s</b>", scopeIcon, htmlEsc(scopeLabel)),
		"",
		"<b>BUY BUTTONS</b>",
		fmt.Sprintf("LEFT: <b>%.0f</b> %s", sc.BuyLeft, usdc),
		fmt.Sprintf("RIGHT: <b>%.0f</b> %s", sc.BuyRight, usdc),
		"",
		"<b>SELL BUTTONS</b>",
		fmt.Sprintf("LEFT: <b>%d%%</b>", sc.SellLeft),
		fmt.Sprintf("RIGHT: <b>%d%%</b>", sc.SellRight),
		"",
		"<b>SLIPPAGE</b>",
		fmt.Sprintf("MAX SLIPPAGE: <b>%d%%</b>", slipPct),
	}
	if scope == "core" {
		statusLine := fmt.Sprintf("STATUS: <b>%s</b>", onOff(unifiedOn))
		if walletLabel != "" {
			statusLine += fmt.Sprintf(` · "%s"`, htmlEsc(walletLabel))
		}
		lines = append(lines, "", "<b>UNIFIED LIGHTER BALANCE</b>", statusLine)
		if w != nil && !accountActivated {
			lines = append(lines, "<i>Requires first USDC deposit on Lighter Core to activate.</i>")
		}
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Core", IconID: emojiLighter, Style: styleIf(scope == "core", "primary"), CallbackData: "st:trade:core"},
			{Text: "EVM", IconID: emojiLighter, Style: styleIf(scope == "evm", "primary"), CallbackData: "st:trade:evm"},
			{Text: "LightFun", IconID: emojiLightFun, Style: styleIf(scope == "lightfun", "primary"), CallbackData: "st:trade:lightfun"},
		},
		{
			{Text: "BUY BUTTONS", Style: "success", CallbackData: "noop"},
		},
		{
			{Text: fmt.Sprintf("LEFT: %.0f USDC", sc.BuyLeft), Style: "success", CallbackData: "sg:" + scope + ":bl"},
			{Text: fmt.Sprintf("RIGHT: %.0f USDC", sc.BuyRight), Style: "success", CallbackData: "sg:" + scope + ":br"},
		},
		{
			{Text: "SELL BUTTONS", Style: "danger", CallbackData: "noop"},
		},
		{
			{Text: fmt.Sprintf("LEFT: %d%%", sc.SellLeft), Style: "danger", CallbackData: "sg:" + scope + ":sl1"},
			{Text: fmt.Sprintf("RIGHT: %d%%", sc.SellRight), Style: "danger", CallbackData: "sg:" + scope + ":sl2"},
		},
		{
			{Text: fmt.Sprintf("MAX SLIPPAGE: %d%%", slipPct), IconID: emojiSettings, CallbackData: "sg:" + scope + ":slx"},
		},
		{
			{Text: "5%", Style: styleIf(slipPct == 5, "primary"), CallbackData: "sg:" + scope + ":sl:5"},
			{Text: "10%", Style: styleIf(slipPct == 10, "primary"), CallbackData: "sg:" + scope + ":sl:10"},
			{Text: "20%", Style: styleIf(slipPct == 20, "primary"), CallbackData: "sg:" + scope + ":sl:20"},
			{Text: "50%", Style: styleIf(slipPct == 50, "primary"), CallbackData: "sg:" + scope + ":sl:50"},
		},
	}
	if scope == "core" {
		kb = append(kb, []tgButton{
			{
				Text:         "Unified Lighter Balance: " + onOff(unifiedOn),
				IconID:       emojiLighter,
				Style:        styleIf(unifiedOn, "success"),
				CallbackData: "sg:core:uta",
			},
		})
	}
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "st"},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderSettingsGeneral(u *TgUser, note string) (string, [][]tgButton) {
	vaultStatus := "HKDF-SHA256"
	if u.HasVaultPin {
		if b.eng.IsUserVaultUnlocked(u.TelegramID) {
			vaultStatus = "HKDF + PIN (Unlocked)"
		} else {
			vaultStatus = "HKDF + PIN (Locked)"
		}
	}
	lines := []string{
		emojiTag(emojiSettings) + " <b>General Settings</b>",
		"",
		fmt.Sprintf("Vault Protection: <b>%s</b>", htmlEsc(vaultStatus)),
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}
	var kb [][]tgButton
	kb = append(kb, []tgButton{{Text: "Wallets", CallbackData: "wl"}})
	if u.ActiveWalletID != "" {
		kb = append(kb, []tgButton{{Text: "Export private key", CallbackData: "we:" + u.ActiveWalletID}})
	}
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "st"},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func onOff(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}

func styleIf(cond bool, style string) string {
	if cond {
		return style
	}
	return ""
}

// --- LIVE LIGHTER CORE PERPS & SPOTS ---

func (b *Bot) renderPerpsBoard(cat string, page int) (string, [][]tgButton) {
	perps := b.lighter.GetPerps()
	spots := b.lighter.GetSpots()

	title := emojiTag(emojiLighter) + " <b>Perps markets</b>"
	if cat == "SPOT" {
		title = emojiTag(emojiLighter) + " <b>Spot markets</b>"
	}
	lines := []string{
		title,
		"<code>Sorted by 24h Volume</code>",
		"",
	}
	const perPage = 10
	var kb [][]tgButton
	totalPages := 1

	if cat == "SPOT" {
		totalPages = maxInt(1, (len(spots)+perPage-1)/perPage)
		page = clampInt(page, 0, totalPages-1)
		start := page * perPage
		end := minInt(len(spots), start+perPage)
		if start >= end {
			lines = append(lines, "No Spot markets yet.")
		}
		var pageBtns []tgButton
		for i := start; i < end; i++ {
			s := spots[i]
			eid := ""
			pfx := ""
			if b.emojis != nil {
				eid = b.emojis.SpotEmojiID(s.BaseSymbol, s.QuoteSymbol)
				if eid != "" {
					pfx = customEmojiHTML(eid, "🪙") + " "
				}
			}
			lines = append(lines, fmt.Sprintf("%d. %s<b>%s</b>  %s  %s  24h Vol %s",
				i+1, pfx,
				linkBtnHTML(s.Symbol, fmt.Sprintf("mc:%d:15m", s.MarketID)),
				htmlEsc(fmtCoreCardPrice(s.LastTradePrice)),
				htmlEsc(fmtSignedPct(s.DailyPriceChange)),
				htmlEsc(fmtCompactUSD(s.DailyQuoteVolume))))
			pageBtns = append(pageBtns, tgButton{
				Text:         fmt.Sprintf("%s %s", s.BaseSymbol, fmtPriceShort(s.LastTradePrice)),
				IconID:       eid,
				CallbackData: fmt.Sprintf("mc:%d:15m", s.MarketID),
			})
		}
		kb = appendTokenButtonRows(kb, pageBtns)
	} else {
		cat = "ALL"
		totalPages = maxInt(1, (len(perps)+perPage-1)/perPage)
		page = clampInt(page, 0, totalPages-1)
		start := page * perPage
		end := minInt(len(perps), start+perPage)
		if start >= end {
			lines = append(lines, "No Perps markets yet.")
		}
		var pageBtns []tgButton
		for i := start; i < end; i++ {
			p := perps[i]
			eid := ""
			pfx := ""
			if b.emojis != nil {
				eid = b.emojis.PerpEmojiID(p.Symbol)
				if eid != "" {
					pfx = customEmojiHTML(eid, "🪙") + " "
				}
			}
			lines = append(lines, fmt.Sprintf("%d. %s<b>%s</b> %dx  %s  %s  24h Vol %s",
				i+1, pfx,
				linkBtnHTML(p.Symbol, fmt.Sprintf("mc:%d:15m", p.MarketID)),
				p.MaxLeverage,
				htmlEsc(fmtCoreCardPrice(p.MarkPrice)),
				htmlEsc(fmtSignedPct(p.DailyPriceChange)),
				htmlEsc(fmtCompactUSD(p.DailyQuoteVolume))))
			pageBtns = append(pageBtns, tgButton{
				Text:         fmt.Sprintf("%s %s", p.Symbol, fmtPriceShort(p.MarkPrice)),
				IconID:       eid,
				CallbackData: fmt.Sprintf("mc:%d:15m", p.MarketID),
			})
		}
		kb = appendTokenButtonRows(kb, pageBtns)
	}

	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "Prev Page", CallbackData: fmt.Sprintf("pr:%s:%d", cat, page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next Page", CallbackData: fmt.Sprintf("pr:%s:%d", cat, page+1)})
		}
		kb = append(kb, nav)
	}
	kb = append(kb, []tgButton{
		{Text: "Search", CallbackData: "prsearch"},
		{Text: "Refresh", CallbackData: fmt.Sprintf("pr:%s:%d", cat, page)},
		{Text: "Wallet", CallbackData: "wl"},
	})
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "h"},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
