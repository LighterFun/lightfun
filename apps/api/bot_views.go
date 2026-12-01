package main

import (
	"context"
	"fmt"
	"html"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

func htmlEsc(s string) string { return html.EscapeString(s) }

func modeTagIcon(mode string) string {
	switch mode {
	case "EVM_PERP_BACKED":
		return emojiTag(emojiLong)
	case "CORE_TICKER_LAUNCH":
		return emojiTag(emojiBridge)
	default:
		return emojiTag(emojiAction)
	}
}

func modeDisplayLabel(mode string) string {
	switch mode {
	case "EVM_PERP_BACKED":
		return "Lighter EVM · Perp-Backed"
	case "CORE_TICKER_LAUNCH":
		return "Lighter Core · Ticker Launch"
	default:
		return "Lighter EVM · Spot Rewards"
	}
}

func orderTypeLabel(t string) string {
	switch t {
	case "LIMIT_BUY":
		return "Limit Buy"
	case "TAKE_PROFIT":
		return "Take Profit"
	case "STOP_LOSS":
		return "Stop Loss"
	default:
		return t
	}
}

func pnlEmoji(v float64) string {
	if v < -0.004 {
		return emojiTag(emojiPnLNeg)
	}
	return emojiTag(emojiPnLPos)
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

// --- HOME (/start) ---

func (b *Bot) renderHome(ctx context.Context, u *TgUser, w *TgWallet, note string) (string, [][]tgButton) {
	ov, _ := b.eng.GetWalletOverview(ctx, w.Address)

	var coreTotal, evmTotal, lightFunTotal, netWorth float64
	if ov != nil {
		coreTotal = ov.LighterCore.TotalCoreUsdc
		evmTotal = ov.LighterEvm.TotalEvmUsdc + ov.LighterEvm.EvmTokensValue
		lightFunTotal = ov.LighterEvm.EvmTokensValue + ov.LighterCore.CoreTokensValue
		netWorth = ov.TotalNetWorthUsdc
	}

	lines := []string{
		"<b>LightFun - Lighter EVM &amp; Core Trading Bot</b>",
		copyAddrHTML(w.Address),
		"Total Value: $" + fmtHomeAmount(netWorth),
		"",
		fmt.Sprintf("<b>%s</b>: $%s", linkBtnHTML("Lighter Core", "lc:0"), fmtHomeAmount(coreTotal)),
		fmt.Sprintf("<b>%s</b>: $%s", linkBtnHTML("Lighter EVM", "m:E:A:m:0"), fmtHomeAmount(evmTotal)),
		fmt.Sprintf("<b>%s</b>: $%s", linkBtnHTML("LightFun", "m:L:A:m:0"), fmtHomeAmount(lightFunTotal)),
	}
	if ov != nil && (ov.OpenOrdersCount > 0 || ov.ActiveAlertsCount > 0) {
		lines = append(lines, fmt.Sprintf("<b>%s</b>: %d open · %d alerts",
			linkBtnHTML("Orders", "ol:0"), ov.OpenOrdersCount, ov.ActiveAlertsCount))
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Perps", CallbackData: "pr:ALL:0"},
			{Text: "Spot", CallbackData: "pr:SPOT:0"},
		},
		{
			{Text: "Lighter EVM", CallbackData: "m:E:A:m:0"},
			{Text: "LightFun", CallbackData: "m:L:A:m:0"},
		},
		{
			{Text: "Wallets", CallbackData: "wl"},
			{Text: "Bridge", CallbackData: "br"},
			{Text: "Launch", CallbackData: "lz"},
		},
		{
			{Text: "Orders", IconID: emojiSearch, CallbackData: "ol:0"},
			{Text: "Settings", CallbackData: "st"},
		},
		{
			{Text: "Refresh", CallbackData: "h"},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

// --- LIGHTER CORE OVERVIEW (Open Perps Positions + Spot Tokens ONLY) ---

func (b *Bot) renderLighterCoreView(ctx context.Context, w *TgWallet, page int) (string, [][]tgButton) {
	corePort, _ := b.eng.GetCorePortfolio(ctx, w.Address)
	spots := b.lighter.GetSpots()

	var balanceUsdc, equityUsdc float64
	if corePort != nil {
		balanceUsdc = corePort.CoreTradingUsdc
		equityUsdc = math.Max(corePort.OnChain.TotalAssetValue, corePort.CoreTradingUsdc)
	}

	lines := []string{
		emojiTag(emojiBridge) + " <b>Lighter Core</b>",
		copyAddrHTML(w.Address),
		fmt.Sprintf("Balance: %s <b>$%s</b> (Available: $%s)", emojiTag(emojiUSDC), fmtHomeAmount(equityUsdc), fmtHomeAmount(balanceUsdc)),
		"",
	}

	var kb [][]tgButton

	// 1. ONLY Perps with an active open position
	if corePort != nil && len(corePort.PerpPositions) > 0 {
		lines = append(lines, emojiTag(emojiPNL)+" <b>Open Perps</b>")
		for _, cp := range corePort.PerpPositions {
			pfx := "🪙 "
			eid := ""
			if b.emojis != nil {
				eid = b.emojis.PerpEmojiID(cp.Symbol)
				if eid != "" {
					pfx = customEmojiHTML(eid, "🪙") + " "
				}
			}
			lines = append(lines,
				fmt.Sprintf("%s<b>%s %s %.0fX</b> · %s (%s %s)",
					pfx, linkBtnHTML(cp.Symbol, fmt.Sprintf("mc:%d:15m", cp.MarketID)),
					cp.Side, math.Max(1, cp.Leverage), fmtCompactUSD(cp.NotionalUsd), fmtSignedMoney(cp.UnrealizedPnlUsd), fmtSignedPct(cp.UnrealizedPnlPct)),
				fmt.Sprintf("<b>└</b> Entry %s · Mark %s · Liq %s",
					fmtCoreCardPrice(cp.EntryPrice), fmtCoreCardPrice(cp.MarkPrice), fmtCoreCardPrice(cp.LiquidationPrice)),
			)
			kb = append(kb, []tgButton{
				{Text: cp.Symbol, IconID: eid, CallbackData: fmt.Sprintf("mc:%d:15m", cp.MarketID)},
				{Text: "PNL Card", CallbackData: fmt.Sprintf("cpp:P:%d", cp.MarketID)},
				{Text: "Close Position", Style: "danger", CallbackData: fmt.Sprintf("pcp:%d:15m", cp.MarketID)},
			})
		}
		lines = append(lines, "")
	} else {
		lines = append(lines, emojiTag(emojiPNL)+" <b>Open Perps</b>: none", "")
	}

	// 2. Spot Tokens (held Spot balances first, then live Lighter Core Spot pairs)
	heldSpotIDs := make(map[int]bool)
	lines = append(lines, emojiTag(emojiBridge)+" <b>Spot Tokens</b>")
	if corePort != nil && len(corePort.SpotHoldings) > 0 {
		for _, sh := range corePort.SpotHoldings {
			heldSpotIDs[sh.MarketID] = true
			base := strings.SplitN(sh.Symbol, "/", 2)[0]
			pfx := "🪙 "
			eid := ""
			if b.emojis != nil {
				eid = b.emojis.SpotEmojiID(base, "USDC")
				if eid != "" {
					pfx = customEmojiHTML(eid, "🪙") + " "
				}
			}
			lines = append(lines,
				fmt.Sprintf("%s<b>%s</b> · %s (%s %s)",
					pfx, linkBtnHTML(sh.Symbol, fmt.Sprintf("mc:%d:15m", sh.MarketID)),
					fmtCompactUSD(sh.NotionalUsd), fmtSignedMoney(sh.UnrealizedPnlUsd), fmtSignedPct(sh.UnrealizedPnlPct)),
				fmt.Sprintf("<b>└</b> %s %s · Mark %s", fmtQty(sh.SizeBase), htmlEsc(base), fmtCoreCardPrice(sh.MarkPrice)),
			)
			kb = append(kb, []tgButton{
				{Text: sh.Symbol, IconID: eid, CallbackData: fmt.Sprintf("mc:%d:15m", sh.MarketID)},
				{Text: "PNL Card", CallbackData: fmt.Sprintf("cpp:S:%d", sh.MarketID)},
				{Text: "SELL 100%", Style: "danger", CallbackData: fmt.Sprintf("so:S:%d:100:15m", sh.MarketID)},
			})
		}
	}

	remainingSpots := make([]LighterSpotMarket, 0, len(spots))
	for _, s := range spots {
		if !heldSpotIDs[s.MarketID] {
			remainingSpots = append(remainingSpots, s)
		}
	}

	const perPage = 6
	totalPages := maxInt(1, (len(remainingSpots)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(remainingSpots), start+perPage)

	var spotBtns []tgButton
	for i := start; i < end; i++ {
		s := remainingSpots[i]
		eid := ""
		pfx := "🪙 "
		if b.emojis != nil {
			eid = b.emojis.SpotEmojiID(s.BaseSymbol, s.QuoteSymbol)
			if eid != "" {
				pfx = customEmojiHTML(eid, "🪙") + " "
			}
		}
		lines = append(lines, fmt.Sprintf("%s<b>%s</b>  %s  %s  24h Vol %s",
			pfx,
			linkBtnHTML(s.Symbol, fmt.Sprintf("mc:%d:15m", s.MarketID)),
			htmlEsc(fmtCoreCardPrice(s.LastTradePrice)),
			htmlEsc(fmtSignedPct(s.DailyPriceChange)),
			htmlEsc(fmtCompactUSD(s.DailyQuoteVolume))))
		spotBtns = append(spotBtns, tgButton{
			Text:         fmt.Sprintf("%s %s", s.BaseSymbol, fmtPriceShort(s.LastTradePrice)),
			IconID:       eid,
			CallbackData: fmt.Sprintf("mc:%d:15m", s.MarketID),
		})
	}
	if len(heldSpotIDs) == 0 && len(remainingSpots) == 0 {
		lines = append(lines, "No Spot tokens available")
	}
	for i := 0; i < len(spotBtns); i += 2 {
		if i+1 < len(spotBtns) {
			kb = append(kb, []tgButton{spotBtns[i], spotBtns[i+1]})
		} else {
			kb = append(kb, []tgButton{spotBtns[i]})
		}
	}

	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "‹ Prev", CallbackData: fmt.Sprintf("lc:%d", page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next ›", CallbackData: fmt.Sprintf("lc:%d", page+1)})
		}
		kb = append(kb, nav)
	}

	kb = append(kb,
		[]tgButton{
			{Text: "Perps", CallbackData: "pr:ALL:0"},
			{Text: "Spot", CallbackData: "pr:SPOT:0"},
			{Text: "Bridge", CallbackData: "br"},
		},
		[]tgButton{
			{Text: "Back", CallbackData: "h"},
			{Text: "Refresh", CallbackData: fmt.Sprintf("lc:%d", page)},
			{Text: "Close", CallbackData: "del"},
		},
	)
	return strings.Join(lines, "\n"), kb
}

// --- MARKETS BROWSER (LightFun Launchpad [EVM + Core] & Lighter EVM [Launchpad + External EVM Tokens]) ---

type marketBrowserRow struct {
	Launch   *LaunchListItem
	External *EvmEcosystemToken
}

func (b *Bot) renderMarkets(realm, filter, sortKey string, page int) (string, [][]tgButton) {
	items, _ := b.eng.ListLaunches("", "", "")

	// Backward compatibility: legacy "C" realm maps cleanly into LightFun Core filter ("L" + "C")
	if realm == "C" {
		realm = "L"
		filter = "C"
	}
	if realm != "L" {
		realm = "E"
	}

	var launches []LaunchListItem
	launchAddrs := make(map[string]bool, len(items))
	for _, it := range items {
		launchAddrs[strings.ToLower(it.EvmTokenAddress)] = true
		if realm == "L" {
			// LightFun: ALL launchpad tokens — both Lighter EVM & LightFun Core
			switch filter {
			case "E":
				if it.Mode == "CORE_TICKER_LAUNCH" {
					continue
				}
			case "C":
				if it.Mode != "CORE_TICKER_LAUNCH" {
					continue
				}
			}
			launches = append(launches, it)
		} else {
			// Lighter EVM: launchpad EVM tokens + external Lighter EVM ERC-20 tokens
			if filter == "X" {
				continue
			}
			if it.Mode == "CORE_TICKER_LAUNCH" {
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
	case "g":
		sort.Slice(launches, func(i, j int) bool {
			return launches[i].RealUsdcReserve/math.Max(1, launches[i].GraduationTargetUsdc) >
				launches[j].RealUsdcReserve/math.Max(1, launches[j].GraduationTargetUsdc)
		})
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

	const perPage = 6
	totalPages := maxInt(1, (len(rows)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(rows), start+perPage)

	header := "<b>Lighter EVM</b>"
	if realm == "L" {
		switch filter {
		case "E":
			header = "<b>LightFun · Lighter EVM</b>"
		case "C":
			header = "<b>LightFun · LightFun Core</b>"
		default:
			header = "<b>LightFun Launchpad</b>"
		}
	} else {
		switch filter {
		case "L":
			header = "<b>Lighter EVM · LightFun Tokens</b>"
		case "X":
			header = "<b>Lighter EVM · External Tokens</b>"
		}
	}

	lines := []string{header}
	if len(rows) == 0 {
		lines = append(lines, "", "No tokens found yet")
	} else {
		lines = append(lines, "")
		for i := start; i < end; i++ {
			row := rows[i]
			if row.Launch != nil {
				it := row.Launch
				gPct := math.Min(100, (it.RealUsdcReserve/math.Max(1, it.GraduationTargetUsdc))*100)
				realmTag := "EVM"
				if it.Mode == "CORE_TICKER_LAUNCH" {
					realmTag = "Core"
				}
				tag := ""
				if it.PerpBacking != nil {
					tag = fmt.Sprintf(" · %s %.0fx %s", it.PerpBacking.Direction, it.PerpBacking.Leverage, it.PerpBacking.Symbol)
				} else if it.SpotRewards != nil && it.SpotRewards.Enabled {
					tag = " · " + it.SpotRewards.RewardSymbol + " Yield"
				}
				lines = append(lines,
					fmt.Sprintf("%s <b>%s</b> %s <code>%s</code>", modeTagIcon(it.Mode), linkBtnHTML(it.Symbol, "t:"+it.ID+":5m"), htmlEsc(it.Name), realmTag),
					fmt.Sprintf("<b>└</b> MCap <b>%s</b> · Vol %s · %.0f%%%s",
						fmtCompactUSD(it.MarketCapUsdc), fmtCompactUSD(it.Volume24hUsdc), gPct, htmlEsc(tag)),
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
					fmt.Sprintf("%s <b>%s</b> %s <code>EVM</code>", emojiTag(emojiBridge), linkBtnHTML(et.Symbol, "et:"+cbKey), htmlEsc(et.Name)),
					fmt.Sprintf("<b>└</b> %s", htmlEsc(strings.Join(subParts, " · "))),
				)
			}
		}
	}

	var kb [][]tgButton
	evmBtn := tgButton{Text: "Lighter EVM", CallbackData: "m:E:A:" + sortKey + ":0"}
	lfBtn := tgButton{Text: "LightFun", CallbackData: "m:L:A:" + sortKey + ":0"}
	if realm == "L" {
		lfBtn.Style = "primary"
	} else {
		evmBtn.Style = "primary"
	}
	kb = append(kb, []tgButton{evmBtn, lfBtn, {Text: "Auctions", CallbackData: "au"}})

	if realm == "L" {
		bAll := tgButton{Text: "All", CallbackData: "m:L:A:" + sortKey + ":0"}
		bEvm := tgButton{Text: "Lighter EVM", CallbackData: "m:L:E:" + sortKey + ":0"}
		bCore := tgButton{Text: "LightFun Core", CallbackData: "m:L:C:" + sortKey + ":0"}
		switch filter {
		case "E":
			bEvm.Style = "success"
		case "C":
			bCore.Style = "success"
		default:
			bAll.Style = "success"
		}
		kb = append(kb, []tgButton{bAll, bEvm, bCore})
	} else {
		bAll := tgButton{Text: "All", CallbackData: "m:E:A:" + sortKey + ":0"}
		bLF := tgButton{Text: "LightFun", CallbackData: "m:E:L:" + sortKey + ":0"}
		bExt := tgButton{Text: "External EVM", CallbackData: "m:E:X:" + sortKey + ":0"}
		switch filter {
		case "L", "P", "R":
			bLF.Style = "success"
		case "X":
			bExt.Style = "success"
		default:
			bAll.Style = "success"
		}
		kb = append(kb, []tgButton{bAll, bLF, bExt})
	}

	if !(realm == "E" && filter == "X") {
		kb = append(kb, []tgButton{
			{Text: sortBtn(sortKey, "m", "MCap"), CallbackData: fmt.Sprintf("m:%s:%s:m:0", realm, filter)},
			{Text: sortBtn(sortKey, "v", "Vol"), CallbackData: fmt.Sprintf("m:%s:%s:v:0", realm, filter)},
			{Text: sortBtn(sortKey, "g", "Grad"), CallbackData: fmt.Sprintf("m:%s:%s:g:0", realm, filter)},
			{Text: sortBtn(sortKey, "n", "New"), CallbackData: fmt.Sprintf("m:%s:%s:n:0", realm, filter)},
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
	for i := 0; i < len(itemBtns); i += 2 {
		if i+1 < len(itemBtns) {
			kb = append(kb, []tgButton{itemBtns[i], itemBtns[i+1]})
		} else {
			kb = append(kb, []tgButton{itemBtns[i]})
		}
	}

	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "‹ Prev", CallbackData: fmt.Sprintf("m:%s:%s:%s:%d", realm, filter, sortKey, page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next ›", CallbackData: fmt.Sprintf("m:%s:%s:%s:%d", realm, filter, sortKey, page+1)})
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
		fmt.Sprintf("%s <b>%s | %s</b>", emojiTag(emojiBridge), htmlEsc(token.Name), htmlEsc(token.Symbol)),
		copyAddrHTML(token.Address),
		"Lighter EVM · External ERC-20",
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
			{Text: "Back", CallbackData: "m:E:A:m:0"},
			{Text: "Refresh", CallbackData: "et:" + cbKey},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

func sortBtn(cur, key, label string) string {
	if cur == key {
		return "· " + label
	}
	return label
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
	orders, _ := b.eng.ListLimitOrders(w.Address, d.ID, "OPEN")
	hasPos := pos != nil && pos.Balance > 1e-6

	gradPct := math.Min(100, (d.RealUsdcReserve/math.Max(1, d.GraduationTargetUsdc))*100)
	chgPct := 0.0
	if len(d.PriceSeries) >= 2 && d.PriceSeries[0].PriceUsdc > 0 {
		chgPct = ((d.PriceUsdc - d.PriceSeries[0].PriceUsdc) / d.PriceSeries[0].PriceUsdc) * 100
	}

	headerIcon := b.resolveLaunchHeaderIcon(ctx, d)
	lines := []string{
		fmt.Sprintf("%s <b>%s</b> · %s / USDC", headerIcon, htmlEsc(d.Symbol), htmlEsc(d.Symbol)),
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
			lines = append(lines, fmt.Sprintf("Perp Backing: <b>%s %.0fx %s</b> · PNL %s <b>%s</b>",
				p.Direction, p.Leverage, htmlEsc(p.Symbol), pnlEmoji(tel.UnrealizedPnlUsdc), htmlEsc(fmtSignedMoney(tel.UnrealizedPnlUsdc))))
		} else {
			lines = append(lines, fmt.Sprintf("Perp Backing: <b>%s %.0fx %s</b> · Pool $%.1f / $%.0f",
				p.Direction, p.Leverage, htmlEsc(p.Symbol), p.PendingOpenUsdc, PerpOpenMinUSDC))
		}
	} else if d.SpotRewards != nil && d.SpotRewards.Enabled {
		r := d.SpotRewards
		lines = append(lines, fmt.Sprintf("Spot Rewards: <b>%s</b> · Pool $%.1f · Next %s",
			htmlEsc(r.RewardSymbol), r.PendingPoolUsdc, fmtCountdownMs(r.NextDropAt)))
	} else if d.CoreTicker != nil {
		lines = append(lines, fmt.Sprintf("Lighter Core: <b>%s</b> (%s)",
			htmlEsc(d.CoreTicker.TargetSpotPair), cStatusLabel(d.CoreTicker.CoreListingStatus)))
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

	isCore := d.Mode == "CORE_TICKER_LAUNCH" || d.SettlementMode == "CORE_DIRECT"
	usdcIcon := emojiTag(emojiUSDC)
	cBal, eBal := b.eng.GetLiveRealmBalances(ctx, w.Address)
	activeBal := eBal
	balLabel := "Lighter EVM USDC"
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
			fmt.Sprintf("PNL: %s <b>%s (%s)</b>", pnlEmoji(pos.UnrealizedPnlUsdc), htmlEsc(fmtSignedMoney(pos.UnrealizedPnlUsdc)), htmlEsc(fmtSignedPct(pos.UnrealizedPnlPct))),
		)
		if pos.ClaimableRewardUsdc > 0.001 {
			lines = append(lines, fmt.Sprintf("Claimable: <b>%s (%s %s)</b>",
				fmtMoney(pos.ClaimableRewardUsdc), fmtQty(pos.ClaimableRewardUnits), htmlEsc(pos.RewardSymbol)))
		}
	}

	if len(orders) > 0 {
		lines = append(lines, fmt.Sprintf("Active orders: <b>%d</b>", len(orders)))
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
	buyLeft, buyRight := 50.0, 250.0
	if len(u.BuyPresets) >= 1 && u.BuyPresets[0] > 0 {
		buyLeft = u.BuyPresets[0]
	}
	if len(u.BuyPresets) >= 2 && u.BuyPresets[1] > 0 {
		buyRight = u.BuyPresets[1]
	}
	rows = append(rows, []tgButton{
		{Text: fmt.Sprintf("BUY %.0f USDC", buyLeft), Style: "success", CallbackData: fmt.Sprintf("qb:%s:%.0f", d.ID, buyLeft)},
		{Text: fmt.Sprintf("BUY %.0f USDC", buyRight), Style: "success", CallbackData: fmt.Sprintf("qb:%s:%.0f", d.ID, buyRight)},
		{Text: "BUY X USDC", Style: "success", CallbackData: "xb:" + d.ID},
	})

	if hasPos {
		sellLeft, sellRight := 50, 100
		if len(u.SellPresets) >= 1 && u.SellPresets[0] > 0 {
			sellLeft = u.SellPresets[0]
		}
		if len(u.SellPresets) >= 2 && u.SellPresets[1] > 0 {
			sellRight = u.SellPresets[1]
		}
		rows = append(rows, []tgButton{
			{Text: fmt.Sprintf("SELL %d%%", sellLeft), Style: "danger", CallbackData: fmt.Sprintf("qs:%s:%d", d.ID, sellLeft)},
			{Text: fmt.Sprintf("SELL %d%%", sellRight), Style: "danger", CallbackData: fmt.Sprintf("qs:%s:%d", d.ID, sellRight)},
			{Text: "SELL X %", Style: "danger", CallbackData: "xs:" + d.ID},
		})
	}

	rows = append(rows, []tgButton{
		{Text: fmt.Sprintf("Slip %.0f%%", float64(u.SlippageBps)/100.0), IconID: emojiSettings, CallbackData: "tsl:" + d.ID + ":" + tf},
		{Text: "Limit / TP-SL", IconID: emojiAction, CallbackData: "os:" + d.ID},
		{Text: "Alert", CallbackData: "as:" + d.ID},
	})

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

	if hasPos && pos.ClaimableRewardUsdc > 0.001 {
		rows = append(rows, []tgButton{
			{Text: fmt.Sprintf("Claim Rewards (%s)", fmtMoney(pos.ClaimableRewardUsdc)), Style: "success", CallbackData: "cl:" + d.ID},
		})
	}

	if hasPos {
		rows = append(rows, []tgButton{{Text: "PNL Card", CallbackData: "pc:" + d.ID}})
	}

	backRealm := "E"
	if isCore {
		backRealm = "C"
	}
	rows = append(rows, []tgButton{
		{Text: "Back", CallbackData: "m:" + backRealm + ":A:m:0"},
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

func cStatusLabel(s string) string {
	if s == "" {
		return "STAGING"
	}
	return s
}

// --- QUICK PRICE CARD (/p or /price or group /chart) ---

func (b *Bot) renderQuickPriceCard(ctx context.Context, d *LaunchDetail, isGroup bool) (string, [][]tgButton) {
	gradPct := math.Min(100, (d.RealUsdcReserve/math.Max(1, d.GraduationTargetUsdc))*100)
	chgPct := 0.0
	if len(d.PriceSeries) >= 2 && d.PriceSeries[0].PriceUsdc > 0 {
		chgPct = ((d.PriceUsdc - d.PriceSeries[0].PriceUsdc) / d.PriceSeries[0].PriceUsdc) * 100
	}
	headerIcon := b.resolveLaunchHeaderIcon(ctx, d)
	lines := []string{
		fmt.Sprintf("%s <b>%s</b> · %s", headerIcon, htmlEsc(d.Symbol), htmlEsc(d.Name)),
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
		kb = [][]tgButton{{
			{Text: "Trade " + d.Symbol, IconID: emojiWallet, Style: "primary", URL: fmt.Sprintf("https://t.me/%s?start=tok_%s", b.botUsername, d.ID)},
		}}
	} else {
		kb = [][]tgButton{{
			{Text: "Trade " + d.Symbol, IconID: emojiWallet, Style: "primary", CallbackData: "t:" + d.ID + ":5m"},
			{Text: "Close", CallbackData: "del"},
		}}
	}
	return strings.Join(lines, "\n"), kb
}

// --- POSITIONS & PnL (/positions) ---

func (b *Bot) renderPortfolio(ctx context.Context, w *TgWallet, page int) (string, [][]tgButton) {
	ov, err := b.eng.GetWalletOverview(ctx, w.Address)
	lines := []string{
		fmt.Sprintf("%s <b>Positions · %s</b>", emojiTag(emojiWallet), htmlEsc(w.Label)),
		copyAddrHTML(w.Address),
	}
	if err != nil || ov == nil {
		lines = append(lines, "", "Unable to load positions")
		return strings.Join(lines, "\n"), [][]tgButton{{{Text: "Back", CallbackData: "h"}}}
	}

	lines = append(lines,
		fmt.Sprintf("Total Value: <b>$%s</b> · PNL: %s <b>%s</b>",
			fmtHomeAmount(ov.TotalNetWorthUsdc), pnlEmoji(ov.TotalUnrealizedPnl), fmtSignedMoney(ov.TotalUnrealizedPnl)),
		fmt.Sprintf("Lighter Core: %s $%s · Lighter EVM: %s $%s",
			emojiTag(emojiUSDC), fmtHomeAmount(ov.LighterCore.TradingUsdc),
			emojiTag(emojiUSDC), fmtHomeAmount(ov.LighterEvm.TradingUsdc)),
		"",
	)

	corePort, _ := b.eng.GetCorePortfolio(ctx, w.Address)
	const perPage = 5
	posList := ov.Positions
	totalPages := maxInt(1, (len(posList)+perPage-1)/perPage)
	page = clampInt(page, 0, totalPages-1)
	start := page * perPage
	end := minInt(len(posList), start+perPage)

	var kb [][]tgButton
	hasAny := false
	if corePort != nil && len(corePort.PerpPositions) > 0 {
		hasAny = true
		lines = append(lines, emojiTag(emojiPNL)+" <b>Lighter Core Perps</b>")
		for _, cp := range corePort.PerpPositions {
			pfx := "🪙 "
			eid := ""
			if b.emojis != nil {
				eid = b.emojis.PerpEmojiID(cp.Symbol)
				if eid != "" {
					pfx = customEmojiHTML(eid, "🪙") + " "
				}
			}
			lines = append(lines,
				fmt.Sprintf("%s<b>%s %s %.0fX</b> · %s (%s %s)",
					pfx, linkBtnHTML(cp.Symbol, fmt.Sprintf("mc:%d:15m", cp.MarketID)),
					cp.Side, math.Max(1, cp.Leverage), fmtCompactUSD(cp.NotionalUsd), fmtSignedMoney(cp.UnrealizedPnlUsd), fmtSignedPct(cp.UnrealizedPnlPct)),
				fmt.Sprintf("<b>└</b> Entry %s · Mark %s · Liq %s",
					fmtCoreCardPrice(cp.EntryPrice), fmtCoreCardPrice(cp.MarkPrice), fmtCoreCardPrice(cp.LiquidationPrice)),
			)
			kb = append(kb, []tgButton{
				{Text: cp.Symbol, IconID: eid, CallbackData: fmt.Sprintf("mc:%d:15m", cp.MarketID)},
				{Text: "PNL Card", CallbackData: fmt.Sprintf("cpp:P:%d", cp.MarketID)},
				{Text: "Close Position", Style: "danger", CallbackData: fmt.Sprintf("pcp:%d:15m", cp.MarketID)},
			})
		}
		lines = append(lines, "")
	}
	if corePort != nil && len(corePort.SpotHoldings) > 0 {
		hasAny = true
		lines = append(lines, emojiTag(emojiBridge)+" <b>Lighter Core Spot</b>")
		for _, sh := range corePort.SpotHoldings {
			base := strings.SplitN(sh.Symbol, "/", 2)[0]
			pfx := "🪙 "
			eid := ""
			if b.emojis != nil {
				eid = b.emojis.SpotEmojiID(base, "USDC")
				if eid != "" {
					pfx = customEmojiHTML(eid, "🪙") + " "
				}
			}
			lines = append(lines,
				fmt.Sprintf("%s<b>%s</b> · %s (%s %s)",
					pfx, linkBtnHTML(sh.Symbol, fmt.Sprintf("mc:%d:15m", sh.MarketID)),
					fmtCompactUSD(sh.NotionalUsd), fmtSignedMoney(sh.UnrealizedPnlUsd), fmtSignedPct(sh.UnrealizedPnlPct)),
				fmt.Sprintf("<b>└</b> %s %s · Mark %s", fmtQty(sh.SizeBase), htmlEsc(base), fmtCoreCardPrice(sh.MarkPrice)),
			)
			kb = append(kb, []tgButton{
				{Text: sh.Symbol, IconID: eid, CallbackData: fmt.Sprintf("mc:%d:15m", sh.MarketID)},
				{Text: "PNL Card", CallbackData: fmt.Sprintf("cpp:S:%d", sh.MarketID)},
				{Text: "SELL 100%", Style: "danger", CallbackData: fmt.Sprintf("so:S:%d:100:15m", sh.MarketID)},
			})
		}
		lines = append(lines, "")
	}
	if len(posList) > 0 {
		hasAny = true
		lines = append(lines, emojiTag(emojiAction)+" <b>Launchpad Tokens</b>")
		for i := start; i < end; i++ {
			p := posList[i]
			lines = append(lines,
				fmt.Sprintf("%s <b>%s</b> · %s (%s %s)",
					pnlEmoji(p.UnrealizedPnlUsdc),
					linkBtnHTML(p.Symbol, "t:"+p.LaunchID+":5m"),
					fmtWholeMoney(p.ValueUsdc), fmtSignedMoney(p.UnrealizedPnlUsdc), fmtSignedPct(p.UnrealizedPnlPct)),
				fmt.Sprintf("<b>└</b> %s %s · MCap %s", fmtQty(p.Balance), htmlEsc(p.Symbol), fmtCompactUSD(p.MarketCapUsdc)),
			)
			kb = append(kb, []tgButton{
				{Text: p.Symbol, CallbackData: "t:" + p.LaunchID + ":5m"},
				{Text: "PNL Card", CallbackData: "pc:" + p.LaunchID},
				{Text: "SELL 100%", Style: "danger", CallbackData: "qs:" + p.LaunchID + ":100"},
			})
		}
	}
	if !hasAny {
		lines = append(lines, "No open positions yet")
	}

	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "‹ Prev", CallbackData: fmt.Sprintf("pf:%d", page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next ›", CallbackData: fmt.Sprintf("pf:%d", page+1)})
		}
		kb = append(kb, nav)
	}
	if ov.TotalClaimableUsdc > 0.001 {
		kb = append(kb, []tgButton{{Text: fmt.Sprintf("Claim All (%s)", fmtMoney(ov.TotalClaimableUsdc)), Style: "success", CallbackData: "ra"}})
	}
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "h"},
		{Text: "Refresh", CallbackData: fmt.Sprintf("pf:%d", page)},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

// --- WALLETS (/wallets) ---

func (b *Bot) renderWallets(ctx context.Context, u *TgUser, note string) (string, [][]tgButton) {
	wallets, _ := b.eng.ListTgWallets(u.TelegramID)
	pinBadge := "HKDF-SHA256 · Telegram-ID Isolated (<code>/pin</code> for zero-operator lock)"
	if u.HasVaultPin {
		if b.eng.IsUserVaultUnlocked(u.TelegramID) {
			pinBadge = "HKDF+PIN Protected · <b>Unlocked</b> (<code>/lock</code>)"
		} else {
			pinBadge = "HKDF+PIN Protected · <b>Locked</b> (<code>/unlock</code>)"
		}
	}
	lines := []string{
		emojiTag(emojiWallet) + " <b>Your wallets</b>",
		pinBadge,
	}
	total := 0.0
	var activeID string

	type walletBal struct {
		coreUsdc float64
		evmUsdc  float64
		posVal   float64
	}
	snapBals := make([]walletBal, len(wallets))
	var wg sync.WaitGroup
	for i, wl := range wallets {
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			cBal, eBal := b.eng.GetLiveRealmBalances(ctx, addr)
			posList, _, _ := b.eng.GetWalletPositions(addr)
			posVal := 0.0
			for _, p := range posList {
				posVal += p.ValueUsdc
			}
			snapBals[idx] = walletBal{coreUsdc: cBal, evmUsdc: eBal, posVal: posVal}
		}(i, wl.Address)
	}
	wg.Wait()

	for i, wl := range wallets {
		cBal := snapBals[i].coreUsdc
		eBal := snapBals[i].evmUsdc
		val := cBal + eBal + snapBals[i].posVal
		total += val

		prefix := ""
		action := "    " + linkBtnHTML("Set active", "ws:"+wl.ID)
		if wl.ID == u.ActiveWalletID {
			prefix = emojiTag(emojiConfirm) + " "
			action = ""
			activeID = wl.ID
		}
		title := fmt.Sprintf(`%s<b>"%s"</b> - %s%s`, prefix, htmlEsc(wl.Label), fmtWholeMoney(val), action)
		lines = append(lines,
			"---------------------",
			title,
			copyAddrHTML(wl.Address),
			fmt.Sprintf("Core: $%s · EVM: $%s", fmtHomeAmount(cBal), fmtHomeAmount(eBal)),
		)
	}
	lines = append(lines, "---------------------", "Total "+fmtWholeMoney(total))
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	var kb [][]tgButton
	row1 := []tgButton{}
	if len(wallets) < MaxWalletsPerUser {
		row1 = append(row1, tgButton{Text: "Create Wallet", Style: "primary", CallbackData: "wn"})
		row1 = append(row1, tgButton{Text: "Import Key", Style: "primary", CallbackData: "wi"})
	}
	if len(row1) > 0 {
		kb = append(kb, row1)
	}
	kb = append(kb, []tgButton{
		{Text: "Link Web Wallet", CallbackData: "wk"},
		{Text: "Withdraw", IconID: emojiBridge, CallbackData: "ww"},
	})
	row3 := []tgButton{}
	if activeID != "" {
		row3 = append(row3, tgButton{Text: "Export Key", IconID: emojiSettings, CallbackData: "we:" + activeID})
	}
	if len(wallets) > 1 {
		row3 = append(row3, tgButton{Text: "Delete Wallet", Style: "danger", CallbackData: "wdl"})
	}
	if len(row3) > 0 {
		kb = append(kb, row3)
	}
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "h"},
		{Text: "Refresh", CallbackData: "wl"},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderDeleteWalletMenu(u *TgUser) (string, [][]tgButton) {
	wallets, _ := b.eng.ListTgWallets(u.TelegramID)
	lines := []string{
		emojiTag(emojiDelete) + " <b>Delete Wallet</b>",
		"",
		"Select a wallet to remove. Export its private key first if needed",
	}
	var kb [][]tgButton
	for _, wl := range wallets {
		kb = append(kb, []tgButton{{
			Text:         fmt.Sprintf(`Delete "%s" (%s)`, wl.Label, shortAddress(wl.Address)),
			Style:        "danger",
			CallbackData: "wd:" + wl.ID,
		}})
	}
	kb = append(kb, []tgButton{{Text: "Back", CallbackData: "wl"}})
	return strings.Join(lines, "\n"), kb
}

// --- FUNDS / BRIDGE CORE <-> EVM ---

func (b *Bot) renderBridge(ctx context.Context, w *TgWallet, note string) (string, [][]tgButton) {
	ov, _ := b.eng.GetWalletOverview(ctx, w.Address)
	var coreAvail, coreEquity, evmEth, evmWusdc float64
	coreStatus := "Not deposited yet"
	if ov != nil {
		coreAvail = ov.LighterCore.TradingUsdc
		coreEquity = ov.LighterCore.TotalCoreUsdc
		if ov.LighterCore.OnChain.Found {
			coreStatus = ov.LighterCore.OnChain.Source
		}
		evmEth = ov.LighterEvm.OnChain.Eth
		evmWusdc = ov.LighterEvm.OnChain.WUsdc
	}
	usdc := emojiTag(emojiUSDC)
	lines := []string{
		emojiTag(emojiBridge) + " <b>Bridge &amp; Deposit · Lighter</b>",
		copyAddrHTML(w.Address),
		"",
		fmt.Sprintf("<b>Lighter Core (Mainnet L2)</b>: %s $%s (Available: $%s · %s)", usdc, fmtHomeAmount(coreEquity), fmtHomeAmount(coreAvail), htmlEsc(coreStatus)),
		fmt.Sprintf("<b>Lighter EVM (Devnet)</b>: %s $%s wUSDC · %.4f ETH", usdc, fmtHomeAmount(evmWusdc), evmEth),
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", htmlEsc(note))
	}

	kb := [][]tgButton{
		{
			{Text: "Deposit (Cross-Chain)", IconID: emojiBridge, Style: "success", CallbackData: "brd"},
		},
		{
			{Text: "Perps → Spot $100", CallbackData: "brr:PS:100"},
			{Text: "Spot → Perps $100", CallbackData: "brr:SP:100"},
		},
		{
			{Text: "Perps → Spot X", CallbackData: "brr:PS:X"},
			{Text: "Spot → Perps X", CallbackData: "brr:SP:X"},
		},
		{
			{Text: "EVM → Core (Devnet)", CallbackData: "bg:EC:X"},
			{Text: "Withdraw to L1", IconID: emojiBridge, CallbackData: "ww"},
		},
		{
			{Text: "Official EVM Devnet Faucet", URL: b.cfg.FaucetURL},
		},
		{
			{Text: "Back", CallbackData: "h"},
			{Text: "Refresh", CallbackData: "br"},
			{Text: "Close", CallbackData: "del"},
		},
	}
	return strings.Join(lines, "\n"), kb
}

// --- ORDERS & ALERTS ---

func (b *Bot) renderOrders(u *TgUser, w *TgWallet) (string, [][]tgButton) {
	orders, _ := b.eng.ListLimitOrders(w.Address, "", "OPEN")
	alerts, _ := b.eng.ListPriceAlerts(u.TelegramID)

	lines := []string{
		emojiTag(emojiAction) + " <b>Limit Orders &amp; Alerts</b>",
		copyAddrHTML(w.Address),
		"",
	}
	var kb [][]tgButton

	if len(orders) == 0 {
		lines = append(lines, "Orders: none active")
	} else {
		lines = append(lines, "<b>Active Orders</b>")
		for _, o := range orders {
			spec := fmtWholeMoney(o.AmountUsdc)
			if o.OrderType != "LIMIT_BUY" {
				spec = fmt.Sprintf("%.0f%% bag", o.SellPct)
			}
			lines = append(lines, fmt.Sprintf("<b>├</b> %s <b>%s</b> @ <b>%s MCap</b> (%s)",
				orderTypeLabel(o.OrderType), htmlEsc(o.Symbol), fmtCompactUSD(o.TriggerMcapUsdc), spec))
			kb = append(kb, []tgButton{{
				Text:         fmt.Sprintf("Cancel %s %s", o.OrderType, o.Symbol),
				Style:        "danger",
				CallbackData: "od:" + o.ID,
			}})
		}
	}

	lines = append(lines, "")
	if len(alerts) == 0 {
		lines = append(lines, "Alerts: none active")
	} else {
		lines = append(lines, "<b>Price Alerts</b>")
		for _, a := range alerts {
			op := "≥"
			if a.Direction == "BELOW" {
				op = "≤"
			}
			lines = append(lines, fmt.Sprintf("<b>├</b> <b>%s</b> %s <b>%s MCap</b>", htmlEsc(a.Symbol), op, fmtCompactUSD(a.TargetMcapUsdc)))
			kb = append(kb, []tgButton{{
				Text:         fmt.Sprintf("Delete Alert %s (%s)", a.Symbol, fmtCompactUSD(a.TargetMcapUsdc)),
				Style:        "danger",
				CallbackData: "ad:" + a.ID,
			}})
		}
	}

	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "h"},
		{Text: "Refresh", CallbackData: "ol:0"},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderOrderSetup(launchID string) (string, [][]tgButton, error) {
	d, err := b.eng.GetLaunchDetail(launchID)
	if err != nil || d == nil {
		return "", nil, fmt.Errorf("token not found")
	}
	lines := []string{
		emojiTag(emojiAction) + fmt.Sprintf(" <b>Limit / TP-SL · %s</b>", htmlEsc(d.Symbol)),
		fmt.Sprintf("Current MCap: <b>%s</b> · Price: %s", fmtCompactUSD(d.MarketCapUsdc), fmtPriceShort(d.PriceUsdc)),
		"",
		"Limit Buy executes $250 on dip · Take Profit sells 50% · Stop Loss sells 100%",
	}
	kb := [][]tgButton{
		{
			{Text: "Limit Buy -15%", Style: "success", CallbackData: "oc:" + d.ID + ":LB:-15"},
			{Text: "Limit Buy -30%", Style: "success", CallbackData: "oc:" + d.ID + ":LB:-30"},
		},
		{
			{Text: "TP +50%", Style: "primary", CallbackData: "oc:" + d.ID + ":TP:50"},
			{Text: "TP +100%", Style: "primary", CallbackData: "oc:" + d.ID + ":TP:100"},
			{Text: "TP +200%", Style: "primary", CallbackData: "oc:" + d.ID + ":TP:200"},
		},
		{
			{Text: "SL -20%", Style: "danger", CallbackData: "oc:" + d.ID + ":SL:-20"},
			{Text: "SL -35%", Style: "danger", CallbackData: "oc:" + d.ID + ":SL:-35"},
		},
		{
			{Text: "Custom Limit Buy", CallbackData: "ox:" + d.ID + ":LB"},
			{Text: "Custom TP", CallbackData: "ox:" + d.ID + ":TP"},
			{Text: "Custom SL", CallbackData: "ox:" + d.ID + ":SL"},
		},
		{
			{Text: "Back", CallbackData: "t:" + d.ID + ":5m"},
			{Text: "Orders", IconID: emojiSearch, CallbackData: "ol:0"},
		},
	}
	return strings.Join(lines, "\n"), kb, nil
}

func (b *Bot) renderAlertSetup(launchID string) (string, [][]tgButton, error) {
	d, err := b.eng.GetLaunchDetail(launchID)
	if err != nil || d == nil {
		return "", nil, fmt.Errorf("token not found")
	}
	text := fmt.Sprintf("%s <b>Price Alert · %s</b>\nCurrent MCap: <b>%s</b>",
		emojiTag(emojiChat), htmlEsc(d.Symbol), fmtCompactUSD(d.MarketCapUsdc))
	kb := [][]tgButton{
		{
			{Text: "+25% MCap", Style: "success", CallbackData: "ac:" + d.ID + ":25"},
			{Text: "+50% MCap", Style: "success", CallbackData: "ac:" + d.ID + ":50"},
			{Text: "+100% MCap", Style: "success", CallbackData: "ac:" + d.ID + ":100"},
		},
		{
			{Text: "-15% MCap", Style: "danger", CallbackData: "ac:" + d.ID + ":-15"},
			{Text: "-30% MCap", Style: "danger", CallbackData: "ac:" + d.ID + ":-30"},
			{Text: "Custom MCap", CallbackData: "ax:" + d.ID},
		},
		{{Text: "Back", CallbackData: "t:" + d.ID + ":5m"}},
	}
	return text, kb, nil
}

// --- SETTINGS ---

func (b *Bot) renderSettings(u *TgUser) (string, [][]tgButton) {
	turbo := "ON (1-Tap)"
	if !u.TurboMode {
		turbo = "OFF (Confirm Quote)"
	}
	var bStrs []string
	for _, v := range u.BuyPresets {
		bStrs = append(bStrs, fmt.Sprintf("$%.0f", v))
	}
	var sStrs []string
	for _, v := range u.SellPresets {
		sStrs = append(sStrs, fmt.Sprintf("%d%%", v))
	}
	lines := []string{
		emojiTag(emojiSettings) + " <b>Settings</b>",
		"",
		fmt.Sprintf("Execution: <b>%s</b>", turbo),
		fmt.Sprintf("Max Slippage: <b>%.1f%%</b>", float64(u.SlippageBps)/100.0),
		fmt.Sprintf("Buy Presets: <b>%s</b>", strings.Join(bStrs, " / ")),
		fmt.Sprintf("Sell Presets: <b>%s</b>", strings.Join(sStrs, " / ")),
		fmt.Sprintf("Launch Alerts: <b>%s</b> · Reward Alerts: <b>%s</b>", onOff(u.AlertsNewLaunches), onOff(u.AlertsRewards)),
	}
	kb := [][]tgButton{
		{{Text: "Turbo Mode: " + onOff(u.TurboMode), Style: styleIf(u.TurboMode, "success"), CallbackData: "sg:tb:0"}},
		{
			{Text: slipBtn(u.SlippageBps, 100), Style: styleIf(u.SlippageBps == 100, "primary"), CallbackData: "sg:sl:100"},
			{Text: slipBtn(u.SlippageBps, 300), Style: styleIf(u.SlippageBps == 300, "primary"), CallbackData: "sg:sl:300"},
			{Text: slipBtn(u.SlippageBps, 500), Style: styleIf(u.SlippageBps == 500, "primary"), CallbackData: "sg:sl:500"},
			{Text: slipBtn(u.SlippageBps, 1000), Style: styleIf(u.SlippageBps == 1000, "primary"), CallbackData: "sg:sl:1000"},
		},
		{
			{Text: "Edit Buy Presets", CallbackData: "sg:bp:0"},
			{Text: "Edit Sell Presets", CallbackData: "sg:sp:0"},
		},
		{
			{Text: "Launch Alerts: " + onOff(u.AlertsNewLaunches), CallbackData: "sg:al:0"},
			{Text: "Reward Alerts: " + onOff(u.AlertsRewards), CallbackData: "sg:ar:0"},
		},
		{
			{Text: "Back", CallbackData: "h"},
			{Text: "Close", CallbackData: "del"},
		},
	}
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

func slipBtn(cur, target int) string {
	return fmt.Sprintf("Slip %.0f%%", float64(target)/100.0)
}

// --- REWARDS ---

func (b *Bot) renderRewards(w *TgWallet) (string, [][]tgButton) {
	posList, _, _ := b.eng.GetWalletPositions(w.Address)
	lines := []string{emojiTag(emojiAction) + " <b>Spot Rewards</b>", ""}

	var kb [][]tgButton
	total := 0.0
	for _, p := range posList {
		if p.ClaimableRewardUsdc > 0.001 {
			total += p.ClaimableRewardUsdc
			lines = append(lines, fmt.Sprintf("<b>├</b> <b>%s</b>: %s (%s %s)",
				htmlEsc(p.Symbol), fmtMoney(p.ClaimableRewardUsdc), fmtQty(p.ClaimableRewardUnits), htmlEsc(p.RewardSymbol)))
			kb = append(kb, []tgButton{{
				Text:         fmt.Sprintf("Claim %s (%s)", p.Symbol, fmtMoney(p.ClaimableRewardUsdc)),
				Style:        "success",
				CallbackData: "cl:" + p.LaunchID,
			}})
		}
	}
	if total <= 0.001 {
		lines = append(lines, "No claimable rewards yet. Hold Spot Rewards tokens for 1h+ to earn hourly drops")
	} else {
		lines = append(lines, "", fmt.Sprintf("Total Claimable: <b>%s</b>", fmtMoney(total)))
		kb = append([][]tgButton{{{Text: fmt.Sprintf("Claim All (%s)", fmtMoney(total)), Style: "success", CallbackData: "ra"}}}, kb...)
	}

	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "h"},
		{Text: "Refresh", CallbackData: "rw"},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

// --- LIVE LIGHTER CORE PERPS & SPOTS ---

func (b *Bot) renderPerpsBoard(cat string, page int) (string, [][]tgButton) {
	perps := b.lighter.GetPerps()
	spots := b.lighter.GetSpots()

	title := "<b>Perps markets</b>"
	if cat == "SPOT" {
		title = "<b>Spot markets</b>"
	} else if cat != "ALL" {
		title = fmt.Sprintf("<b>Perps markets · %s</b>", htmlEsc(cat))
	}
	lines := []string{
		title,
		"Sorted by 24h volume.",
		"",
	}
	const perPage = 8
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
			pfx := "🪙 "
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
		for i := 0; i < len(pageBtns); i += 2 {
			if i+1 < len(pageBtns) {
				kb = append(kb, []tgButton{pageBtns[i], pageBtns[i+1]})
			} else {
				kb = append(kb, []tgButton{pageBtns[i]})
			}
		}
	} else {
		var list []LighterPerpMarket
		for _, p := range perps {
			if cat != "ALL" && p.Category != cat {
				continue
			}
			list = append(list, p)
		}
		totalPages = maxInt(1, (len(list)+perPage-1)/perPage)
		page = clampInt(page, 0, totalPages-1)
		start := page * perPage
		end := minInt(len(list), start+perPage)
		if start >= end {
			lines = append(lines, "No Perps markets in this category.")
		}
		var pageBtns []tgButton
		for i := start; i < end; i++ {
			p := list[i]
			eid := ""
			pfx := "🪙 "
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
		for i := 0; i < len(pageBtns); i += 2 {
			if i+1 < len(pageBtns) {
				kb = append(kb, []tgButton{pageBtns[i], pageBtns[i+1]})
			} else {
				kb = append(kb, []tgButton{pageBtns[i]})
			}
		}
	}

	kb = append(kb, []tgButton{
		{Text: "All", Style: styleIf(cat == "ALL", "primary"), CallbackData: "pr:ALL:0"},
		{Text: "Crypto", Style: styleIf(cat == "CRYPTO", "primary"), CallbackData: "pr:CRYPTO:0"},
		{Text: "Stocks", Style: styleIf(cat == "EQUITIES", "primary"), CallbackData: "pr:EQUITIES:0"},
	})
	kb = append(kb, []tgButton{
		{Text: "Gold/Oil", Style: styleIf(cat == "COMMODITIES", "primary"), CallbackData: "pr:COMMODITIES:0"},
		{Text: "Pre-IPO", Style: styleIf(cat == "PRE_IPO", "primary"), CallbackData: "pr:PRE_IPO:0"},
		{Text: "Spot", Style: styleIf(cat == "SPOT", "primary"), CallbackData: "pr:SPOT:0"},
	})
	if totalPages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{Text: "‹ Prev", CallbackData: fmt.Sprintf("pr:%s:%d", cat, page-1)})
		}
		if page+1 < totalPages {
			nav = append(nav, tgButton{Text: "Next ›", CallbackData: fmt.Sprintf("pr:%s:%d", cat, page+1)})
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

// --- DUTCH TICKER AUCTIONS (/auction) ---

func (b *Bot) renderAuctions(isGroup bool) (string, [][]tgButton) {
	items, _ := b.eng.ListAuctions()
	lines := []string{emojiTag(emojiSearch) + " <b>Lighter Core Dutch Ticker Auctions</b>", ""}

	var kb [][]tgButton
	for _, a := range items {
		state := "ACTIVE"
		if a.Status != "ACTIVE" {
			state = a.Status
		}
		lines = append(lines, fmt.Sprintf("<b>$%s</b> · <b>%s</b> (floor %s) · %d%% to pool · <code>%s</code>",
			htmlEsc(a.Ticker), fmtMoney(a.CurrentPriceUsdc), fmtMoney(a.FloorPriceUsdc), a.RouteToMarginPct, state))
		if !isGroup && a.Status == "ACTIVE" {
			kb = append(kb, []tgButton{{
				Text:         fmt.Sprintf("Claim $%s (%s)", a.Ticker, fmtWholeMoney(a.CurrentPriceUsdc)),
				Style:        "primary",
				CallbackData: "aclaim:" + a.ID,
			}})
		}
	}
	if len(items) == 0 {
		lines = append(lines, "No active auctions")
	}
	if isGroup {
		kb = append(kb, []tgButton{{Text: "Open @" + b.botUsername, Style: "primary", URL: "https://t.me/" + b.botUsername}})
	} else {
		kb = append(kb, []tgButton{
			{Text: "Back", CallbackData: "m:L:A:m:0"},
			{Text: "Refresh", CallbackData: "au"},
			{Text: "Close", CallbackData: "del"},
		})
	}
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
