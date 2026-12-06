package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultCorePerpLeverage = 10
	coreLiveRefreshInterval = 12 * time.Second
	coreLiveMaxDuration     = 4 * time.Minute

	inCoreCustomOrder inputKind = "CORE_CUSTOM_ORDER"
	inCoreCustomSell  inputKind = "CORE_CUSTOM_SELL"
	inCoreRouteCustom inputKind = "CORE_ROUTE_CUSTOM"
	inCoreLeverage    inputKind = "CORE_LEVERAGE"
	inCoreSearch      inputKind = "CORE_SEARCH"
	inCoreSetTP       inputKind = "CORE_SET_TP"
	inCoreSetSL       inputKind = "CORE_SET_SL"
)

type coreCardWatcher struct {
	cancel context.CancelFunc
	msgID  int64
}

func (b *Bot) stopChatLiveWatcher(chatID int64) {
	if b == nil || chatID == 0 {
		return
	}
	b.mu.Lock()
	w, ok := b.watchers[chatID]
	if ok {
		delete(b.watchers, chatID)
	}
	b.mu.Unlock()
	if ok && w != nil && w.cancel != nil {
		w.cancel()
	}
}

func (b *Bot) startChatLiveWatcher(chatID, msgID int64, u *TgUser, w *TgWallet, marketID int, tf string, group bool) {
	if b == nil || chatID == 0 || msgID <= 0 || b.hub == nil {
		return
	}
	b.stopChatLiveWatcher(chatID)
	wCtx, cancel := context.WithTimeout(context.Background(), coreLiveMaxDuration)
	watcher := &coreCardWatcher{cancel: cancel, msgID: msgID}
	b.mu.Lock()
	b.watchers[chatID] = watcher
	b.mu.Unlock()

	topic := fmt.Sprintf("market:%d", marketID)
	go func() {
		defer func() {
			cancel()
			b.mu.Lock()
			if b.watchers[chatID] == watcher {
				delete(b.watchers, chatID)
			}
			b.mu.Unlock()
		}()
		sub := b.hub.Subscribe(topic)
		defer b.hub.Unsubscribe(sub)

		ticker := time.NewTicker(coreLiveRefreshInterval)
		defer ticker.Stop()
		dirty := false
		for {
			select {
			case <-wCtx.Done():
				return
			case _, ok := <-sub:
				if !ok {
					return
				}
				dirty = true
			case <-ticker.C:
				if !dirty {
					continue
				}
				dirty = false
				curU, curW := u, w
				if !group && u != nil {
					if freshU, freshW, err := b.eng.EnsureTgUser(u.TelegramID, u.Username, u.FirstName); err == nil {
						curU, curW = freshU, freshW
					}
				}
				b.renderCoreCardDirect(wCtx, chatID, msgID, curU, curW, marketID, tf, "", group, false)
			}
		}
	}()
}

func (e *Engine) GetUserPerpLeverage(tgID int64, marketID, maxLev int) int {
	if maxLev <= 0 {
		maxLev = 20
	}
	def := minInt(defaultCorePerpLeverage, maxLev)
	if tgID <= 0 || e == nil || e.db == nil {
		return def
	}
	var lev int
	if err := e.db.QueryRow(`SELECT leverage FROM tg_user_perps_prefs WHERE telegram_id=? AND market_id=? LIMIT 1`,
		tgID, marketID).Scan(&lev); err == nil && lev >= 1 {
		if lev > maxLev {
			return maxLev
		}
		return lev
	}
	return def
}

func (e *Engine) SetUserPerpLeverage(tgID int64, marketID, lev, maxLev int) int {
	if maxLev <= 0 {
		maxLev = 20
	}
	lev = clampInt(lev, 1, maxLev)
	if tgID > 0 && e != nil && e.db != nil {
		_, _ = e.db.Exec(`
			INSERT INTO tg_user_perps_prefs (telegram_id, market_id, leverage, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(telegram_id, market_id) DO UPDATE SET leverage=excluded.leverage, updated_at=excluded.updated_at
		`, tgID, marketID, lev, time.Now().UnixMilli())
	}
	return lev
}

// buildCoreTimeframeRow builds clean timeframe pills with NO dot prefix on the active timeframe.
func buildCoreTimeframeRow(marketID int, activeTF string) []tgButton {
	row := make([]tgButton, 0, 5)
	for _, item := range []string{"1m", "5m", "15m", "1h", "1d"} {
		btn := tgButton{
			Text:         item,
			CallbackData: fmt.Sprintf("mc:%d:%s", marketID, item),
		}
		if item == activeTF {
			btn.Style = "primary"
		}
		row = append(row, btn)
	}
	return row
}

// buildCoreWalletRows formats the user's wallets into Chainzy-style compact pill rows (5 per row).
func buildCoreWalletRows(wallets []TgWallet, activeWalletID, kindCode string, marketID int, tf string) [][]tgButton {
	if len(wallets) == 0 {
		return nil
	}
	var rows [][]tgButton
	const perRow = 5
	for i := 0; i < len(wallets); i += perRow {
		end := minInt(len(wallets), i+perRow)
		row := make([]tgButton, 0, end-i)
		for _, wl := range wallets[i:end] {
			btn := tgButton{
				Text:         wl.Label,
				IconID:       emojiWallet,
				CallbackData: fmt.Sprintf("cw:%s:%s:%d:%s", wl.ID, kindCode, marketID, tf),
			}
			if wl.ID == activeWalletID {
				btn.Style = "success"
			}
			row = append(row, btn)
		}
		rows = append(rows, row)
	}
	return rows
}

func (b *Bot) webBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(b.cfg.TelegramWebAppURL), "/")
	if base == "" {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return ""
	}
	return base
}

func (b *Bot) coreMarketPageURL(kind, symbol string, marketID int) string {
	base := b.webBaseURL()
	if base == "" {
		return ""
	}
	sym := strings.TrimSpace(symbol)
	if strings.EqualFold(kind, "spot") {
		baseSym, quoteSym := sym, "USDC"
		if parts := strings.SplitN(sym, "/", 2); len(parts) == 2 {
			if strings.TrimSpace(parts[0]) != "" {
				baseSym = strings.TrimSpace(parts[0])
			}
			if strings.TrimSpace(parts[1]) != "" {
				quoteSym = strings.TrimSpace(parts[1])
			}
		}
		if baseSym == "" {
			baseSym = strconv.Itoa(marketID)
		}
		return fmt.Sprintf("%s/trade/%s/%s", base, url.PathEscape(baseSym), url.PathEscape(quoteSym))
	}
	if sym == "" {
		sym = strconv.Itoa(marketID)
	}
	return fmt.Sprintf("%s/trade/%s", base, url.PathEscape(sym))
}

func (b *Bot) launchPageURL(d *LaunchDetail) string {
	if d == nil {
		return ""
	}
	base := b.webBaseURL()
	if base == "" {
		return ""
	}
	tokenPath := strings.TrimSpace(d.EvmTokenAddress)
	if tokenPath == "" {
		tokenPath = strings.TrimSpace(d.ID)
	}
	if tokenPath == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s", base, url.PathEscape(tokenPath))
}

func (b *Bot) buildCorePerpGroupRows(p *LighterPerpMarket) [][]tgButton {
	if p == nil {
		return nil
	}
	row := []tgButton{{
		Text:  "Open Long/Short",
		Style: "primary",
		URL:   fmt.Sprintf("https://t.me/%s?start=perp_%d", b.botUsername, p.MarketID),
	}}
	if pageURL := b.coreMarketPageURL("perp", p.Symbol, p.MarketID); pageURL != "" {
		row = append(row, tgButton{
			Text:   "Open Web",
			IconID: emojiLightFun,
			URL:    pageURL,
		})
	}
	return [][]tgButton{row}
}

func (b *Bot) buildCoreSpotGroupRows(s *LighterSpotMarket, spotEmojiID string) [][]tgButton {
	if s == nil {
		return nil
	}
	baseSym := strings.TrimSpace(s.BaseSymbol)
	if baseSym == "" {
		baseSym = strings.SplitN(strings.TrimSpace(s.Symbol), "/", 2)[0]
	}
	tokenEmojiID := ""
	if b.emojis != nil {
		tokenEmojiID = b.emojis.PerpEmojiID(baseSym)
	}
	if tokenEmojiID == "" {
		tokenEmojiID = strings.TrimSpace(spotEmojiID)
	}
	buyBtn := tgButton{
		Text:   "Buy " + baseSym,
		IconID: tokenEmojiID,
		Style:  "primary",
		URL:    fmt.Sprintf("https://t.me/%s?start=spot_%d", b.botUsername, s.MarketID),
	}
	if tokenEmojiID != "" {
		buyBtn.RichHTML = fmt.Sprintf("Buy %s %s", customEmojiHTML(tokenEmojiID, "🪙"), htmlEsc(baseSym))
	}
	row := []tgButton{buyBtn}
	pair := strings.TrimSpace(s.Symbol)
	if !strings.Contains(pair, "/") {
		quote := strings.TrimSpace(s.QuoteSymbol)
		if quote == "" {
			quote = "USDC"
		}
		pair = baseSym + "/" + quote
	}
	if pageURL := b.coreMarketPageURL("spot", pair, s.MarketID); pageURL != "" {
		row = append(row, tgButton{
			Text:   "Open Web",
			IconID: emojiLightFun,
			URL:    pageURL,
		})
	}
	return [][]tgButton{row}
}

func fmtCoreCardPrice(p float64) string {
	switch {
	case p <= 0:
		return "$0.00"
	case p >= 1000:
		return "$" + formatThousands(p, 2)
	case p >= 1:
		return fmt.Sprintf("$%.4f", p)
	case p >= 0.0001:
		return fmt.Sprintf("$%.6f", p)
	default:
		return fmt.Sprintf("$%.8f", p)
	}
}

func fmtCoreBalanceUSD(v float64) string {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0.004 {
		return "$0"
	}
	if v >= 100 {
		return "$" + formatThousands(math.Floor(v+0.0001), 0)
	}
	return "$" + formatThousands(v, 2)
}

func fmtPresetAmount(v float64) string {
	if math.Abs(v-math.Round(v)) < 1e-6 {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	return fmt.Sprintf("%.2f", v)
}

func (b *Bot) resolveLaunchChartAvatar(ctx context.Context, d *LaunchDetail) image.Image {
	var dbPath string
	var emojis *EmojiPackManager
	if b != nil {
		dbPath = b.cfg.DBPath
		emojis = b.emojis
	}
	return resolveLaunchAvatarImage(ctx, dbPath, emojis, d)
}

func resolveLaunchAvatarImage(ctx context.Context, dbPath string, emojis *EmojiPackManager, d *LaunchDetail) image.Image {
	if d == nil {
		return nil
	}
	if emojis != nil {
		aCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		if d.ImageURL != nil && strings.TrimSpace(*d.ImageURL) != "" {
			rawURL := strings.TrimSpace(*d.ImageURL)
			if strings.HasPrefix(rawURL, "/uploads/") && dbPath != "" {
				name := filepath.Base(strings.TrimPrefix(rawURL, "/uploads/"))
				localPath := filepath.Join(filepath.Dir(dbPath), "uploads", name)
				if rawBytes, err := os.ReadFile(localPath); err == nil && len(rawBytes) > 0 {
					if img, _, decErr := image.Decode(bytes.NewReader(rawBytes)); decErr == nil && img != nil {
						return normalizeAvatar256(img, false)
					}
				}
			}
			if img := emojis.fetchAndDecodeImage(aCtx, rawURL); img != nil {
				return normalizeAvatar256(img, false)
			}
		}
		if d.PerpBacking != nil && strings.TrimSpace(d.PerpBacking.Symbol) != "" {
			if img, _ := emojis.GetPerpAvatar(aCtx, d.PerpBacking.Symbol); img != nil {
				return img
			}
		}
		if d.SpotRewards != nil && strings.TrimSpace(d.SpotRewards.RewardSymbol) != "" {
			if img, _ := emojis.GetPerpAvatar(aCtx, d.SpotRewards.RewardSymbol); img != nil {
				return img
			}
		}
	}
	return renderFallbackMonogramAvatar(d.Symbol, false)
}

func (b *Bot) resolveLaunchHeaderEmojiID(d *LaunchDetail) string {
	if d == nil || b == nil || b.emojis == nil {
		return ""
	}
	if d.PerpBacking != nil && strings.TrimSpace(d.PerpBacking.Symbol) != "" {
		if eid := b.emojis.PerpEmojiID(d.PerpBacking.Symbol); eid != "" {
			return eid
		}
	}
	if d.SpotRewards != nil && strings.TrimSpace(d.SpotRewards.RewardSymbol) != "" {
		if eid := b.emojis.PerpEmojiID(d.SpotRewards.RewardSymbol); eid != "" {
			return eid
		}
	}
	return ""
}

func (b *Bot) resolveLaunchHeaderIcon(ctx context.Context, d *LaunchDetail) string {
	if eid := b.resolveLaunchHeaderEmojiID(d); eid != "" {
		return customEmojiHTML(eid, "🪙")
	}
	return ""
}

func (b *Bot) ensurePerpAvatarAndEmoji(ctx context.Context, symbol string) (image.Image, string) {
	if b.emojis == nil {
		return nil, ""
	}
	eCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	img, eid := b.emojis.EnsurePerpEmoji(eCtx, symbol)
	if eid == "" {
		go func(sym string) {
			bgCtx, bgCancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer bgCancel()
			b.emojis.EnsurePerpEmoji(bgCtx, sym)
		}(symbol)
	}
	return img, eid
}

func (b *Bot) ensureSpotAvatarAndEmoji(ctx context.Context, baseSymbol, quoteSymbol string) (image.Image, string) {
	if b.emojis == nil {
		return nil, ""
	}
	eCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	img, eid := b.emojis.EnsureSpotEmoji(eCtx, baseSymbol, quoteSymbol)
	if eid == "" {
		go func(base, quote string) {
			bgCtx, bgCancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer bgCancel()
			b.emojis.EnsureSpotEmoji(bgCtx, base, quote)
		}(baseSymbol, quoteSymbol)
	}
	return img, eid
}

// sendCoreTradeCard renders a full Chainzy-style Perp or Spot card (backward-compatible with cm:/co:/cc: callers).
func (b *Bot) sendCoreTradeCard(ctx context.Context, chatID, msgID int64, u *TgUser, w *TgWallet, marketID int, tf string, lev int, note string, group bool) {
	if tf == "" {
		tf = "15m"
	}
	if !group && u != nil && lev > 0 {
		if p := b.lighter.FindPerpByID(marketID); p != nil {
			b.eng.SetUserPerpLeverage(u.TelegramID, p.MarketID, lev, p.MaxLeverage)
		}
	}
	b.renderCoreCardDirect(ctx, chatID, msgID, u, w, marketID, tf, note, group, true)
}

func (b *Bot) renderCoreCardDirect(ctx context.Context, chatID, msgID int64, u *TgUser, w *TgWallet, marketID int, tf, note string, group, startLive bool) {
	if p := b.lighter.FindPerpByID(marketID); p != nil {
		sentID := b.sendCorePerpCard(ctx, chatID, msgID, u, w, p, tf, note, group)
		if startLive && sentID > 0 {
			b.startChatLiveWatcher(chatID, sentID, u, w, p.MarketID, tf, group)
		}
		return
	}
	if s := b.lighter.FindSpotByID(marketID); s != nil {
		sentID := b.sendCoreSpotCard(ctx, chatID, msgID, u, w, s, tf, note, group)
		if startLive && sentID > 0 {
			b.startChatLiveWatcher(chatID, sentID, u, w, s.MarketID, tf, group)
		}
		return
	}
}

func (b *Bot) sendCorePerpCard(ctx context.Context, chatID, msgID int64, u *TgUser, w *TgWallet, p *LighterPerpMarket, tf, note string, group bool) int64 {
	if tf == "" {
		tf = "15m"
	}
	candles, err := b.lighter.GetCandles(ctx, p.MarketID, tf, 90)
	if err != nil || len(candles) == 0 {
		_, _ = b.tg.sendRich(ctx, chatID, "Candles temporarily unavailable for "+htmlEsc(p.Symbol), nil, nil, nil, "")
		return 0
	}

	avatar, emojiID := b.ensurePerpAvatarAndEmoji(ctx, p.Symbol)
	pngBytes, err := RenderCandlesChartWithIconPNG(p.Symbol, fmt.Sprintf("PERP %dx", p.MaxLeverage), tf, candles, avatar, p.DailyPriceChange)
	if err != nil {
		return 0
	}

	prefix := ""
	if emojiID != "" {
		prefix = customEmojiHTML(emojiID, "🪙") + " "
	}

	price := p.MarkPrice
	if price <= 0 {
		price = candles[len(candles)-1].C
	}
	oiStr := "Unavailable"
	if p.OpenInterestUsd > 0 {
		oiStr = fmtCompactUSD(p.OpenInterestUsd)
	}

	lines := []string{
		prefix + "<b>" + htmlEsc(p.Symbol) + "</b>",
		"Price: <b>" + htmlEsc(fmtCoreCardPrice(price)) + "</b>",
		fmt.Sprintf("24h: %s | 24h Volume: %s", htmlEsc(fmtSignedPct(p.DailyPriceChange)), htmlEsc(fmtCompactUSD(p.DailyQuoteVolume))),
		"Open interest: " + htmlEsc(oiStr),
		fmt.Sprintf("Max leverage: %dX", p.MaxLeverage),
	}

	tfRow := buildCoreTimeframeRow(p.MarketID, tf)
	var rows [][]tgButton

	if group || u == nil || w == nil {
		rows = b.buildCorePerpGroupRows(p)
	} else {
		port, _ := b.eng.GetCorePortfolio(ctx, w.Address)
		var lighterBal float64
		var pos *CorePositionView
		var tpOrd, slOrd *CoreTpSlOrder
		if port != nil {
			lighterBal = port.CoreTradingUsdc
			for i := range port.PerpPositions {
				if port.PerpPositions[i].MarketID == p.MarketID && port.PerpPositions[i].SizeBase > 1e-10 {
					cp := port.PerpPositions[i]
					pos = &cp
					break
				}
			}
			tpOrd, slOrd = findActiveTpSlForMarket(port.TpSlOrders, p.MarketID)
		}

		lines = append(lines,
			"",
			"Wallet: "+copyAddrHTML(w.Address),
			"Lighter Balance: <b>"+htmlEsc(fmtCoreBalanceUSD(lighterBal))+"</b>",
		)

		hasPos := pos != nil
		if hasPos {
			sideTitle := strings.ToUpper(strings.TrimSpace(pos.Side))
			if pos.Leverage > 0 {
				sideTitle += fmt.Sprintf(" %.0fX", pos.Leverage)
			}
			totalPnlUsd, totalPnlPct := calcCorePosTotalPnl(pos)
			lines = append(lines,
				fmt.Sprintf("Position: <b>%s</b> · Value: <b>%s</b>", htmlEsc(sideTitle), htmlEsc(fmtCompactUSD(pos.NotionalUsd))),
				fmt.Sprintf("Entry: <b>%s</b> · Liq: <b>%s</b>", htmlEsc(fmtCoreCardPrice(pos.EntryPrice)), htmlEsc(fmtCoreCardPrice(pos.LiquidationPrice))),
				fmt.Sprintf("PNL: <b>%s (%s)</b>", htmlEsc(fmtSignedMoney(totalPnlUsd)), htmlEsc(fmtSignedPct(totalPnlPct))),
			)
			if tpOrd != nil || slOrd != nil {
				var tpslParts []string
				if tpOrd != nil {
					tpslParts = append(tpslParts, "TP: <b>"+htmlEsc(fmtCoreCardPrice(tpOrd.TriggerPrice))+"</b>")
				}
				if slOrd != nil {
					tpslParts = append(tpslParts, "SL: <b>"+htmlEsc(fmtCoreCardPrice(slOrd.TriggerPrice))+"</b>")
				}
				lines = append(lines, strings.Join(tpslParts, " · "))
			}
		}
		if strings.TrimSpace(note) != "" {
			lines = append(lines, "", note)
		}

		lev := b.eng.GetUserPerpLeverage(u.TelegramID, p.MarketID, p.MaxLeverage)
		coreSc := u.ScopeSettings("core")
		leftStr := fmtPresetAmount(coreSc.BuyLeft)
		rightStr := fmtPresetAmount(coreSc.BuyRight)

		rows = append(rows,
			[]tgButton{{
				Text:         fmt.Sprintf("Current Leverage: %dX", lev),
				CallbackData: fmt.Sprintf("plv:%d:%s", p.MarketID, tf),
			}},
			[]tgButton{
				{Text: "LONG " + leftStr + " USDC", Style: "success", CallbackData: fmt.Sprintf("po:L:%d:%s:%s", p.MarketID, leftStr, tf)},
				{Text: "LONG " + rightStr + " USDC", Style: "success", CallbackData: fmt.Sprintf("po:L:%d:%s:%s", p.MarketID, rightStr, tf)},
				{Text: "LONG X USDC", Style: "success", CallbackData: fmt.Sprintf("po:L:%d:x:%s", p.MarketID, tf)},
			},
			[]tgButton{
				{Text: "SHORT " + leftStr + " USDC", Style: "danger", CallbackData: fmt.Sprintf("po:S:%d:%s:%s", p.MarketID, leftStr, tf)},
				{Text: "SHORT " + rightStr + " USDC", Style: "danger", CallbackData: fmt.Sprintf("po:S:%d:%s:%s", p.MarketID, rightStr, tf)},
				{Text: "SHORT X USDC", Style: "danger", CallbackData: fmt.Sprintf("po:S:%d:x:%s", p.MarketID, tf)},
			},
		)

		wallets, _ := b.eng.ListTgWallets(u.TelegramID)
		rows = append(rows, buildCoreWalletRows(wallets, w.ID, "P", p.MarketID, tf)...)

		if hasPos {
			tpSlBtn := tgButton{
				Text:         "TP / SL",
				CallbackData: fmt.Sprintf("ptpsl:%d:%s", p.MarketID, tf),
			}
			if tpOrd != nil || slOrd != nil {
				tpSlBtn.Style = "primary"
			}
			rows = append(rows, []tgButton{
				tpSlBtn,
				{Text: "PNL Card", CallbackData: fmt.Sprintf("cpp:P:%d", p.MarketID)},
				{Text: "Market Close", Style: "danger", CallbackData: fmt.Sprintf("pcp:%d:%s", p.MarketID, tf)},
			})
		}
		if pageURL := b.coreMarketPageURL("perp", p.Symbol, p.MarketID); pageURL != "" {
			rows = append(rows, []tgButton{{
				Text:   "Open Web",
				IconID: emojiLightFun,
				URL:    pageURL,
			}})
		}

		rows = append(rows, []tgButton{
			{Text: "Back", CallbackData: "lcp:0"},
			{Text: "Refresh", CallbackData: fmt.Sprintf("mc:%d:%s", p.MarketID, tf)},
			{Text: "Close", CallbackData: "del"},
		})
	}

	body := strings.Join(lines, "\n")
	fname := strings.ToLower(p.Symbol) + "_" + tf + ".png"
	if msgID > 0 {
		if err := b.tg.editRich(ctx, chatID, msgID, body, [][]tgButton{tfRow}, rows, pngBytes, fname); err == nil {
			return msgID
		}
	}
	id, _ := b.tg.sendRich(ctx, chatID, body, [][]tgButton{tfRow}, rows, pngBytes, fname)
	return id
}

func (b *Bot) sendCoreSpotCard(ctx context.Context, chatID, msgID int64, u *TgUser, w *TgWallet, s *LighterSpotMarket, tf, note string, group bool) int64 {
	if tf == "" {
		tf = "15m"
	}
	candles, err := b.lighter.GetCandles(ctx, s.MarketID, tf, 90)
	if err != nil || len(candles) == 0 {
		_, _ = b.tg.sendRich(ctx, chatID, "Candles temporarily unavailable for "+htmlEsc(s.Symbol), nil, nil, nil, "")
		return 0
	}

	avatar, emojiID := b.ensureSpotAvatarAndEmoji(ctx, s.BaseSymbol, s.QuoteSymbol)
	pngBytes, err := RenderCandlesChartWithIconPNG(s.Symbol, "SPOT", tf, candles, avatar, s.DailyPriceChange)
	if err != nil {
		return 0
	}

	prefix := ""
	if emojiID != "" {
		prefix = customEmojiHTML(emojiID, "🪙") + " "
	}

	price := s.LastTradePrice
	if price <= 0 {
		price = candles[len(candles)-1].C
	}
	pairLabel := s.Symbol
	if !strings.Contains(pairLabel, "/") {
		pairLabel = s.BaseSymbol + "/" + s.QuoteSymbol
	}

	lines := []string{
		prefix + "<b>" + htmlEsc(pairLabel) + "</b>",
		"Price: <b>" + htmlEsc(fmtCoreCardPrice(price)) + "</b>",
		fmt.Sprintf("24h: %s | 24h Volume: %s", htmlEsc(fmtSignedPct(s.DailyPriceChange)), htmlEsc(fmtCompactUSD(s.DailyQuoteVolume))),
	}

	tfRow := buildCoreTimeframeRow(s.MarketID, tf)
	var rows [][]tgButton

	if group || u == nil || w == nil {
		rows = b.buildCoreSpotGroupRows(s, emojiID)
	} else {
		port, _ := b.eng.GetCorePortfolio(ctx, w.Address)
		var lighterBal float64
		var holding *CorePositionView
		if port != nil {
			lighterBal = port.CoreTradingUsdc
			for i := range port.SpotHoldings {
				if port.SpotHoldings[i].MarketID == s.MarketID && port.SpotHoldings[i].SizeBase > 1e-10 {
					cp := port.SpotHoldings[i]
					holding = &cp
					break
				}
			}
		}

		lines = append(lines,
			"",
			"Wallet: "+copyAddrHTML(w.Address),
			"Lighter Balance: <b>"+htmlEsc(fmtCoreBalanceUSD(lighterBal))+"</b>",
		)

		hasPos := holding != nil
		if hasPos {
			lines = append(lines,
				fmt.Sprintf("Balance: <b>%s %s</b>", htmlEsc(fmtQty(holding.SizeBase)), htmlEsc(s.BaseSymbol)),
				"Value: <b>"+htmlEsc(fmtCompactUSD(holding.NotionalUsd))+"</b>",
			)
			if math.Abs(holding.UnrealizedPnlUsd) > 0.005 {
				lines = append(lines,
					fmt.Sprintf("PNL: <b>%s (%s)</b>", htmlEsc(fmtSignedMoney(holding.UnrealizedPnlUsd)), htmlEsc(fmtSignedPct(holding.UnrealizedPnlPct))),
				)
			}
		}
		if strings.TrimSpace(note) != "" {
			lines = append(lines, "", note)
		}

		coreSc := u.ScopeSettings("core")
		leftStr := fmtPresetAmount(coreSc.BuyLeft)
		rightStr := fmtPresetAmount(coreSc.BuyRight)

		rows = append(rows, []tgButton{
			{Text: "BUY " + leftStr + " USDC", Style: "success", CallbackData: fmt.Sprintf("so:B:%d:%s:%s", s.MarketID, leftStr, tf)},
			{Text: "BUY " + rightStr + " USDC", Style: "success", CallbackData: fmt.Sprintf("so:B:%d:%s:%s", s.MarketID, rightStr, tf)},
			{Text: "BUY X USDC", Style: "success", CallbackData: fmt.Sprintf("so:B:%d:x:%s", s.MarketID, tf)},
		})

		if hasPos {
			sellLeft, sellRight := coreSc.SellLeft, coreSc.SellRight
			rows = append(rows, []tgButton{
				{Text: fmt.Sprintf("SELL %d%%", sellLeft), Style: "danger", CallbackData: fmt.Sprintf("so:S:%d:%d:%s", s.MarketID, sellLeft, tf)},
				{Text: fmt.Sprintf("SELL %d%%", sellRight), Style: "danger", CallbackData: fmt.Sprintf("so:S:%d:%d:%s", s.MarketID, sellRight, tf)},
				{Text: "SELL X %", Style: "danger", CallbackData: fmt.Sprintf("so:S:%d:x:%s", s.MarketID, tf)},
			})
		}

		wallets, _ := b.eng.ListTgWallets(u.TelegramID)
		rows = append(rows, buildCoreWalletRows(wallets, w.ID, "S", s.MarketID, tf)...)

		var pageRow []tgButton
		if pageURL := b.coreMarketPageURL("spot", pairLabel, s.MarketID); pageURL != "" {
			pageRow = append(pageRow, tgButton{
				Text:   "Open Web",
				IconID: emojiLightFun,
				URL:    pageURL,
			})
		}
		if hasPos {
			pageRow = append(pageRow, tgButton{
				Text:         "PNL Card",
				CallbackData: fmt.Sprintf("cpp:S:%d", s.MarketID),
			})
		}
		if len(pageRow) > 0 {
			rows = append(rows, pageRow)
		}

		rows = append(rows, []tgButton{
			{Text: "Back", CallbackData: "lcs:0"},
			{Text: "Refresh", CallbackData: fmt.Sprintf("mc:%d:%s", s.MarketID, tf)},
			{Text: "Close", CallbackData: "del"},
		})
	}

	body := strings.Join(lines, "\n")
	fname := strings.ToLower(strings.ReplaceAll(pairLabel, "/", "_")) + "_" + tf + ".png"
	if msgID > 0 {
		if err := b.tg.editRich(ctx, chatID, msgID, body, [][]tgButton{tfRow}, rows, pngBytes, fname); err == nil {
			return msgID
		}
	}
	id, _ := b.tg.sendRich(ctx, chatID, body, [][]tgButton{tfRow}, rows, pngBytes, fname)
	return id
}

func (b *Bot) renderPerpLeveragePicker(u *TgUser, p *LighterPerpMarket, tf string) (string, [][]tgButton) {
	cur := b.eng.GetUserPerpLeverage(u.TelegramID, p.MarketID, p.MaxLeverage)
	prefix := ""
	if b.emojis != nil {
		if id := b.emojis.PerpEmojiID(p.Symbol); id != "" {
			prefix = customEmojiHTML(id, "🪙") + " "
		}
	}
	lines := []string{
		fmt.Sprintf("%s<b>%s Leverage</b>", prefix, htmlEsc(p.Symbol)),
		fmt.Sprintf("Current: <b>%dX</b> · Max: <b>%dX</b>", cur, p.MaxLeverage),
		"",
		"Select leverage for new orders:",
	}

	presets := []int{1, 2, 3, 5, 10, 15, 20, 25, 40, 50}
	var valid []int
	seen := make(map[int]bool)
	for _, lv := range presets {
		if lv <= p.MaxLeverage && !seen[lv] {
			seen[lv] = true
			valid = append(valid, lv)
		}
	}
	if p.MaxLeverage > 0 && !seen[p.MaxLeverage] {
		valid = append(valid, p.MaxLeverage)
	}

	var kb [][]tgButton
	for i := 0; i < len(valid); i += 4 {
		end := minInt(len(valid), i+4)
		row := make([]tgButton, 0, end-i)
		for _, lv := range valid[i:end] {
			btn := tgButton{
				Text:         fmt.Sprintf("%dX", lv),
				CallbackData: fmt.Sprintf("pls:%d:%d:%s", p.MarketID, lv, tf),
			}
			if lv == cur {
				btn.Style = "primary"
			}
			row = append(row, btn)
		}
		kb = append(kb, row)
	}
	kb = append(kb, []tgButton{
		{Text: "Custom X", CallbackData: fmt.Sprintf("plx:%d:%s", p.MarketID, tf)},
		{Text: "Back", CallbackData: fmt.Sprintf("mc:%d:%s", p.MarketID, tf)},
	})
	return strings.Join(lines, "\n"), kb
}

func calcCorePosTotalPnl(pos *CorePositionView) (float64, float64) {
	if pos == nil {
		return 0, 0
	}
	totalUsd := pos.UnrealizedPnlUsd + pos.RealizedPnlUsd
	basis := pos.MarginUsd
	if basis <= 1e-6 {
		basis = pos.NotionalUsd / math.Max(1, pos.Leverage)
	}
	if basis <= 1e-6 {
		return totalUsd, pos.UnrealizedPnlPct
	}
	return totalUsd, (totalUsd / basis) * 100
}

func calcCoreTpSlProjection(pos *CorePositionView, targetPrice float64) (float64, float64) {
	if pos == nil || targetPrice <= 0 || pos.EntryPrice <= 0 {
		return 0, 0
	}
	diff := targetPrice - pos.EntryPrice
	if strings.EqualFold(pos.Side, "SHORT") {
		diff = pos.EntryPrice - targetPrice
	}
	usd := diff * math.Abs(pos.SizeBase)
	basis := pos.MarginUsd
	if basis <= 1e-6 {
		basis = pos.NotionalUsd / math.Max(1, pos.Leverage)
	}
	pct := 0.0
	if basis > 1e-6 {
		pct = (usd / basis) * 100
	}
	return usd, pct
}

func calcCoreTpSlTargetFromRoe(pos *CorePositionView, kind string, roePct float64, priceDec int) float64 {
	if pos == nil || pos.EntryPrice <= 0 {
		return 0
	}
	lev := math.Max(1, pos.Leverage)
	move := math.Abs(roePct) / 100.0 / lev
	isShort := strings.EqualFold(pos.Side, "SHORT")
	isTp := strings.EqualFold(kind, "TP")
	var target float64
	if (!isShort && isTp) || (isShort && !isTp) {
		target = pos.EntryPrice * (1 + move)
	} else {
		target = pos.EntryPrice * math.Max(0.0001, 1-move)
	}
	if priceDec < 1 {
		priceDec = 4
	}
	pow := math.Pow10(priceDec)
	return math.Round(target*pow) / pow
}

func findActiveTpSlForMarket(orders []CoreTpSlOrder, marketID int) (*CoreTpSlOrder, *CoreTpSlOrder) {
	var tpOrd, slOrd *CoreTpSlOrder
	for i := range orders {
		o := orders[i]
		if o.MarketID != marketID || !strings.EqualFold(o.Status, "ACTIVE") {
			continue
		}
		cp := o
		if strings.EqualFold(o.OrderKind, "TP") && tpOrd == nil {
			tpOrd = &cp
		} else if strings.EqualFold(o.OrderKind, "SL") && slOrd == nil {
			slOrd = &cp
		}
	}
	return tpOrd, slOrd
}

func (b *Bot) renderPerpTpSlMenu(ctx context.Context, w *TgWallet, p *LighterPerpMarket, tf, note string) (string, [][]tgButton) {
	if tf == "" {
		tf = "15m"
	}
	prefix := ""
	if b.emojis != nil {
		if id := b.emojis.PerpEmojiID(p.Symbol); id != "" {
			prefix = customEmojiHTML(id, "🪙") + " "
		}
	}

	port, _ := b.eng.GetCorePortfolio(ctx, w.Address)
	var pos *CorePositionView
	var tpOrd, slOrd *CoreTpSlOrder
	if port != nil {
		for i := range port.PerpPositions {
			if port.PerpPositions[i].MarketID == p.MarketID && port.PerpPositions[i].SizeBase > 1e-10 {
				cp := port.PerpPositions[i]
				pos = &cp
				break
			}
		}
		tpOrd, slOrd = findActiveTpSlForMarket(port.TpSlOrders, p.MarketID)
	}

	if pos == nil {
		lines := []string{
			fmt.Sprintf("%s<b>%s · TP / SL</b>", prefix, htmlEsc(p.Symbol)),
			"",
			fmt.Sprintf("No open <b>%s</b> position.", htmlEsc(p.Symbol)),
		}
		if strings.TrimSpace(note) != "" {
			lines = append(lines, "", note)
		}
		return strings.Join(lines, "\n"), [][]tgButton{{
			{Text: "Back", CallbackData: fmt.Sprintf("mc:%d:%s", p.MarketID, tf)},
			{Text: "Close", CallbackData: "del"},
		}}
	}

	mark := p.MarkPrice
	if mark <= 0 {
		mark = pos.MarkPrice
	}
	totalPnlUsd, totalPnlPct := calcCorePosTotalPnl(pos)
	sideTitle := fmt.Sprintf("%s %.0fX", strings.ToUpper(strings.TrimSpace(pos.Side)), math.Max(1, pos.Leverage))

	tpLine := "Take Profit: <i>Not set</i>"
	if tpOrd != nil && tpOrd.TriggerPrice > 0 {
		usd, pct := calcCoreTpSlProjection(pos, tpOrd.TriggerPrice)
		tpLine = fmt.Sprintf("Take Profit: <b>%s</b> (%s / %s)",
			htmlEsc(fmtCoreCardPrice(tpOrd.TriggerPrice)), htmlEsc(fmtSignedMoney(usd)), htmlEsc(fmtSignedPct(pct)))
	}
	slLine := "Stop Loss: <i>Not set</i>"
	if slOrd != nil && slOrd.TriggerPrice > 0 {
		usd, pct := calcCoreTpSlProjection(pos, slOrd.TriggerPrice)
		slLine = fmt.Sprintf("Stop Loss: <b>%s</b> (%s / %s)",
			htmlEsc(fmtCoreCardPrice(slOrd.TriggerPrice)), htmlEsc(fmtSignedMoney(usd)), htmlEsc(fmtSignedPct(pct)))
	}

	lines := []string{
		fmt.Sprintf("%s<b>%s · TP / SL</b>", prefix, htmlEsc(p.Symbol)),
		fmt.Sprintf("<b>%s</b> · Margin: <b>%s</b> · Size: <b>%s</b>",
			htmlEsc(sideTitle), htmlEsc(fmtMoney(pos.MarginUsd)), htmlEsc(fmtCompactUSD(pos.NotionalUsd))),
		fmt.Sprintf("Entry: <b>%s</b> · Price: <b>%s</b> · Liq: <b>%s</b>",
			htmlEsc(fmtCoreCardPrice(pos.EntryPrice)), htmlEsc(fmtCoreCardPrice(mark)), htmlEsc(fmtCoreCardPrice(pos.LiquidationPrice))),
		fmt.Sprintf("PNL: <b>%s (%s)</b>", htmlEsc(fmtSignedMoney(totalPnlUsd)), htmlEsc(fmtSignedPct(totalPnlPct))),
		"",
		tpLine,
		slLine,
	}
	if strings.TrimSpace(note) != "" {
		lines = append(lines, "", note)
	}

	kb := [][]tgButton{
		{
			{Text: "TP +25%", Style: "success", CallbackData: fmt.Sprintf("ptps:%d:TP:25:%s", p.MarketID, tf)},
			{Text: "TP +50%", Style: "success", CallbackData: fmt.Sprintf("ptps:%d:TP:50:%s", p.MarketID, tf)},
			{Text: "TP +100%", Style: "success", CallbackData: fmt.Sprintf("ptps:%d:TP:100:%s", p.MarketID, tf)},
			{Text: "Custom TP", Style: "success", CallbackData: fmt.Sprintf("ptpx:%d:TP:%s", p.MarketID, tf)},
		},
		{
			{Text: "SL -10%", Style: "danger", CallbackData: fmt.Sprintf("ptps:%d:SL:10:%s", p.MarketID, tf)},
			{Text: "SL -25%", Style: "danger", CallbackData: fmt.Sprintf("ptps:%d:SL:25:%s", p.MarketID, tf)},
			{Text: "SL -50%", Style: "danger", CallbackData: fmt.Sprintf("ptps:%d:SL:50:%s", p.MarketID, tf)},
			{Text: "Custom SL", Style: "danger", CallbackData: fmt.Sprintf("ptpx:%d:SL:%s", p.MarketID, tf)},
		},
	}

	var cancelRow []tgButton
	if tpOrd != nil {
		cancelRow = append(cancelRow, tgButton{
			Text:         "Cancel TP",
			Style:        "danger",
			CallbackData: fmt.Sprintf("ptpc:%s:%d:%s", tpOrd.ID, p.MarketID, tf),
		})
	}
	if slOrd != nil {
		cancelRow = append(cancelRow, tgButton{
			Text:         "Cancel SL",
			Style:        "danger",
			CallbackData: fmt.Sprintf("ptpc:%s:%d:%s", slOrd.ID, p.MarketID, tf),
		})
	}
	if len(cancelRow) > 0 {
		kb = append(kb, cancelRow)
	}

	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: fmt.Sprintf("mc:%d:%s", p.MarketID, tf)},
		{Text: "Refresh", CallbackData: fmt.Sprintf("ptpsl:%d:%s", p.MarketID, tf)},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

func (b *Bot) renderCrossChainDepositMenu(ctx context.Context, w *TgWallet, chainID, destArg string) (string, [][]tgButton) {
	destCode, destLabel := resolveBridgeInDest(destArg)
	if destCode == "E" {
		destCode, destLabel = "P", "Lighter Perps"
	}
	nets := b.lighter.GetDepositNetworks(ctx)
	if chainID != "" {
		res, err := b.lighter.CreateDepositIntent(ctx, chainID, w.Address, 100)
		if err != nil {
			return emojiTag(emojiCancel) + " Deposit address error: " + htmlEsc(err.Error()), [][]tgButton{
				{{Text: "Back", CallbackData: "bri:" + w.ID + ":" + destCode}},
			}
		}
		b.eng.WatchDeposit(ctx, w.Address, w.TelegramID, w.Label, destLabel, res.IntentAddress)
		walletTag := ""
		if lbl := strings.TrimSpace(w.Label); lbl != "" {
			walletTag = fmt.Sprintf(` "%s"`, htmlEsc(lbl))
		}
		lines := []string{
			fmt.Sprintf("%s <b>Deposit USDC · %s</b>", emojiTag(emojiBridge), htmlEsc(res.NetworkName)),
			fmt.Sprintf("Destination: <b>%s</b>", htmlEsc(destLabel)),
			"",
			"Send native <b>USDC</b> to:",
			copyAddrHTML(res.IntentAddress),
			"",
			fmt.Sprintf("Target Lighter wallet%s: %s", walletTag, copyAddrHTML(w.Address)),
			"",
			"<b>Min amount: 5 USDC</b>",
		}
		kb := [][]tgButton{
			{{Text: "Back", CallbackData: "bri:" + w.ID + ":" + destCode}, {Text: "Close", CallbackData: "del"}},
		}
		return strings.Join(lines, "\n"), kb
	}

	lines := []string{
		emojiTag(emojiBridge) + " <b>Cross-Chain Deposit to " + htmlEsc(destLabel) + "</b>",
		copyAddrHTML(w.Address),
		"",
		"Choose source network to generate a live deposit address:",
	}
	var kb [][]tgButton
	for _, n := range nets {
		kb = append(kb, []tgButton{{
			Text:         fmt.Sprintf("%s (%s)", n.Name, n.TokenSymbol),
			CallbackData: fmt.Sprintf("brd:%s:%s:%s", n.ChainID, w.ID, destCode),
		}})
	}
	kb = append(kb, []tgButton{
		{Text: "Back", CallbackData: "bri:" + w.ID + ":" + destCode},
		{Text: "Close", CallbackData: "del"},
	})
	return strings.Join(lines, "\n"), kb
}

// handleCoreCallback handles all Lighter Core Perps, Spot, Leverage, Wallet Switch, PnL Card,
// Search, Cross-Chain Deposit, and Route Transfer callbacks cleanly.
func (b *Bot) handleCoreCallback(ctx context.Context, cb *tgCallbackQuery, u *TgUser, w *TgWallet, parts []string) {
	chatID := cb.Message.Chat.ID
	msgID := cb.Message.MessageID
	op := parts[0]

	switch op {
	case "cm": // cm:<marketID>:<tf>[:<lev>]
		if len(parts) < 3 {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		tf := parts[2]
		lev := 0
		if len(parts) >= 4 {
			lev, _ = strconv.Atoi(parts[3])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.sendCoreTradeCard(ctx, chatID, msgID, u, w, mid, tf, lev, "", false)

	case "plv": // Open leverage picker: plv:<mid>:<tf>
		if len(parts) < 3 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		tf := parts[2]
		p := b.lighter.FindPerpByID(mid)
		if p == nil {
			b.tg.answerCallback(ctx, cb.ID, "Perp market not found", true)
			return
		}
		b.stopChatLiveWatcher(chatID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderPerpLeveragePicker(u, p, tf)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "pls": // Select leverage preset: pls:<mid>:<lev>:<tf>
		if len(parts) < 4 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		lev, _ := strconv.Atoi(parts[2])
		tf := parts[3]
		p := b.lighter.FindPerpByID(mid)
		if p == nil {
			b.tg.answerCallback(ctx, cb.ID, "Perp market not found", true)
			return
		}
		applied := b.eng.SetUserPerpLeverage(u.TelegramID, p.MarketID, lev, p.MaxLeverage)
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Leverage set to %dX", applied), false)
		b.renderCoreCardDirect(ctx, chatID, msgID, u, w, p.MarketID, tf, "", false, true)

	case "plx": // Custom leverage prompt: plx:<mid>:<tf>
		if len(parts) < 3 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		tf := parts[2]
		p := b.lighter.FindPerpByID(mid)
		if p == nil {
			b.tg.answerCallback(ctx, cb.ID, "Perp market not found", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("<b>%s Leverage</b>\nSend leverage from <code>1</code> to <code>%d</code>:", htmlEsc(p.Symbol), p.MaxLeverage),
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{
			Kind:      inCoreLeverage,
			Extra:     fmt.Sprintf("%d:%s", mid, tf),
			PromptMsg: pID,
		})

	case "po": // Perp order: po:<L|S>:<mid>:<amt|x>:<tf>
		if len(parts) < 5 {
			return
		}
		side := "LONG"
		if parts[1] == "S" {
			side = "SHORT"
		}
		mid, _ := strconv.Atoi(parts[2])
		tf := parts[4]
		p := b.lighter.FindPerpByID(mid)
		if p == nil {
			b.tg.answerCallback(ctx, cb.ID, "Perp market not found", true)
			return
		}
		lev := b.eng.GetUserPerpLeverage(u.TelegramID, p.MarketID, p.MaxLeverage)
		if strings.EqualFold(parts[3], "x") {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendRich(ctx, chatID,
				fmt.Sprintf("<b>%s %s (%dX)</b>\nEnter USDC margin amount (e.g. <code>50</code>):", side, htmlEsc(p.Symbol), lev),
				nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
			b.setSession(u.TelegramID, &userSession{
				Kind:      inCoreCustomOrder,
				Extra:     fmt.Sprintf("%d:P:%s:%d:%s", mid, side, lev, tf),
				PromptMsg: pID,
				CardMsg:   msgID,
			})
			return
		}
		amt, err := strconv.ParseFloat(parts[3], 64)
		if err != nil || amt <= 0 {
			b.tg.answerCallback(ctx, cb.ID, "Invalid amount", true)
			return
		}
		b.execCorePerpOrderAndRender(ctx, cb.ID, chatID, msgID, u, w, mid, side, amt, tf)

	case "so": // Spot order: so:<B|S>:<mid>:<amtOrPct|x>:<tf>
		if len(parts) < 5 {
			return
		}
		mid, _ := strconv.Atoi(parts[2])
		tf := parts[4]
		s := b.lighter.FindSpotByID(mid)
		if s == nil {
			b.tg.answerCallback(ctx, cb.ID, "Spot market not found", true)
			return
		}
		if parts[1] == "B" {
			if strings.EqualFold(parts[3], "x") {
				b.tg.answerCallback(ctx, cb.ID, "", false)
				pID, _ := b.tg.sendRich(ctx, chatID,
					fmt.Sprintf("<b>BUY %s</b>\nEnter USDC amount (e.g. <code>50</code>):", htmlEsc(s.Symbol)),
					nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
				b.setSession(u.TelegramID, &userSession{
					Kind:      inCoreCustomOrder,
					Extra:     fmt.Sprintf("%d:S:BUY:1:%s", mid, tf),
					PromptMsg: pID,
					CardMsg:   msgID,
				})
				return
			}
			amt, err := strconv.ParseFloat(parts[3], 64)
			if err != nil || amt <= 0 {
				b.tg.answerCallback(ctx, cb.ID, "Invalid amount", true)
				return
			}
			b.execCoreSpotBuyAndRender(ctx, cb.ID, chatID, msgID, u, w, mid, amt, tf)
			return
		}
		if strings.EqualFold(parts[3], "x") {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendRich(ctx, chatID,
				fmt.Sprintf("<b>SELL %s</b>\nEnter sell percentage 1–100 (e.g. <code>50</code>):", htmlEsc(s.Symbol)),
				nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
			b.setSession(u.TelegramID, &userSession{
				Kind:      inCoreCustomSell,
				Extra:     fmt.Sprintf("%d:S:%s", mid, tf),
				PromptMsg: pID,
				CardMsg:   msgID,
			})
			return
		}
		pct, err := strconv.ParseFloat(parts[3], 64)
		if err != nil || pct <= 0 || pct > 100 {
			b.tg.answerCallback(ctx, cb.ID, "Invalid percentage", true)
			return
		}
		b.execCoreSpotSellPctAndRender(ctx, cb.ID, chatID, msgID, u, w, mid, pct, tf)

	case "ptpsl": // Open Perp TP / SL menu: ptpsl:<mid>:<tf>
		if len(parts) < 2 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		tf := "15m"
		if len(parts) >= 3 && parts[2] != "" {
			tf = parts[2]
		}
		p := b.lighter.FindPerpByID(mid)
		if p == nil {
			b.tg.answerCallback(ctx, cb.ID, "Perp market not found", true)
			return
		}
		b.stopChatLiveWatcher(chatID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderPerpTpSlMenu(ctx, w, p, tf, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "ptps": // Quick ROE TP / SL preset: ptps:<mid>:<TP|SL>:<roe>:<tf>
		if len(parts) < 5 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		kind := strings.ToUpper(strings.TrimSpace(parts[2]))
		roe, _ := strconv.ParseFloat(parts[3], 64)
		tf := parts[4]
		p := b.lighter.FindPerpByID(mid)
		if p == nil || roe <= 0 {
			b.tg.answerCallback(ctx, cb.ID, "Invalid TP / SL target", true)
			return
		}
		pos := b.eng.GetCorePositionForMarket(ctx, w.Address, mid, "PERP")
		if pos == nil || pos.SizeBase <= 1e-10 {
			b.tg.answerCallback(ctx, cb.ID, "No open position", true)
			body, kb := b.renderPerpTpSlMenu(ctx, w, p, tf, "")
			b.renderTo(ctx, chatID, msgID, body, kb)
			return
		}
		targetPx := calcCoreTpSlTargetFromRoe(pos, kind, roe, p.PriceDecimals)
		var tpPx, slPx float64
		if kind == "TP" {
			tpPx = targetPx
		} else {
			slPx = targetPx
		}
		if _, err := b.eng.SetCoreTpSlForCaller(ctx, u.TelegramID, "", w.Address, mid, tpPx, slPx); err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		label := "Take Profit"
		if kind == "SL" {
			label = "Stop Loss"
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("%s set @ %s", label, fmtCoreCardPrice(targetPx)), false)
		usd, pct := calcCoreTpSlProjection(pos, targetPx)
		body, kb := b.renderPerpTpSlMenu(ctx, w, p, tf, "")
		b.renderTo(ctx, chatID, msgID, body, kb)
		confirmMsg := fmt.Sprintf("%s <b>%s</b> %s set at <b>%s</b> (%s / %s)",
			emojiTag(emojiConfirm), htmlEsc(p.Symbol), label, htmlEsc(fmtCoreCardPrice(targetPx)), htmlEsc(fmtSignedMoney(usd)), htmlEsc(fmtSignedPct(pct)))
		_, _ = b.tg.sendRich(ctx, chatID, confirmMsg, nil, [][]tgButton{{{Text: "Close", CallbackData: "del"}}}, nil, "")

	case "ptpx": // Custom TP / SL price or ROE % prompt: ptpx:<mid>:<TP|SL>:<tf>
		if len(parts) < 4 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		kind := strings.ToUpper(strings.TrimSpace(parts[2]))
		tf := parts[3]
		p := b.lighter.FindPerpByID(mid)
		if p == nil {
			b.tg.answerCallback(ctx, cb.ID, "Perp market not found", true)
			return
		}
		pos := b.eng.GetCorePositionForMarket(ctx, w.Address, mid, "PERP")
		if pos == nil || pos.SizeBase <= 1e-10 {
			b.tg.answerCallback(ctx, cb.ID, "No open position", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		mark := p.MarkPrice
		if mark <= 0 {
			mark = pos.MarkPrice
		}
		title := "Take Profit"
		exPct := "+50%"
		sessKind := inCoreSetTP
		if kind == "SL" {
			title = "Stop Loss"
			exPct = "-15%"
			sessKind = inCoreSetSL
		}
		exPx := fmtCoreCardPrice(calcCoreTpSlTargetFromRoe(pos, kind, 25, p.PriceDecimals))
		prompt := fmt.Sprintf("<b>%s · %s</b>\n%s %.0fX · Entry <b>%s</b> · Price <b>%s</b>\n\nSend target price in USDC (e.g. <code>%s</code>) or ROE %% (e.g. <code>%s</code>):",
			htmlEsc(p.Symbol), title, htmlEsc(pos.Side), math.Max(1, pos.Leverage),
			htmlEsc(fmtCoreCardPrice(pos.EntryPrice)), htmlEsc(fmtCoreCardPrice(mark)),
			htmlEsc(strings.TrimPrefix(exPx, "$")), exPct)
		pID, _ := b.tg.sendRich(ctx, chatID, prompt, nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{
			Kind:      sessKind,
			Extra:     fmt.Sprintf("%d:%s:%d", mid, tf, msgID),
			PromptMsg: pID,
		})

	case "ptpc": // Cancel active TP or SL: ptpc:<orderID>:<mid>:<tf>
		if len(parts) < 4 {
			return
		}
		orderID := parts[1]
		mid, _ := strconv.Atoi(parts[2])
		tf := parts[3]
		p := b.lighter.FindPerpByID(mid)
		if err := b.eng.CancelCoreTpSlForCaller(ctx, u.TelegramID, "", w.Address, orderID); err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Cancelled", false)
		if p != nil {
			note := emojiTag(emojiConfirm) + " Target cancelled"
			body, kb := b.renderPerpTpSlMenu(ctx, w, p, tf, note)
			b.renderTo(ctx, chatID, msgID, body, kb)
		}

	case "pcp": // Close 100% Perp position: pcp:<mid>:<tf>
		if len(parts) < 3 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		tf := parts[2]
		prePos := b.eng.GetCorePositionForMarketFast(ctx, w.Address, mid, "PERP")
		rec, err := b.eng.CloseCorePositionForUser(ctx, u.TelegramID, w.Address, mid, "PERP", 100)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Closed "+rec.Symbol+" position", false)
		lev, posSide, pnlUsd, pnlPct := resolvePerpCloseMeta(prePos, rec, 100)
		b.sendTradeConfirmation(ctx, chatID, formatPerpCloseConfirm(100, rec.Symbol, lev, posSide, rec.Price, pnlUsd, pnlPct))
		b.refreshCoreCardAfterTrade(ctx, chatID, msgID, u, w, mid, tf)

	case "cw": // Switch wallet right inside Perp/Spot card: cw:<walletID>:<P|S>:<mid>:<tf>
		if len(parts) < 5 {
			return
		}
		sw, err := b.eng.SwitchTgWallet(u.TelegramID, parts[1])
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		u.ActiveWalletID = sw.ID
		mid, _ := strconv.Atoi(parts[3])
		tf := parts[4]
		b.tg.answerCallback(ctx, cb.ID, "Active wallet: "+sw.Label, false)
		b.renderCoreCardDirect(ctx, chatID, msgID, u, sw, mid, tf, "", false, true)

	case "cpp": // Core Perp/Spot PNL Card: cpp:<P|S>:<mid>
		if len(parts) < 3 {
			return
		}
		kind := "PERP"
		if parts[1] == "S" {
			kind = "SPOT"
		}
		mid, _ := strconv.Atoi(parts[2])
		pos := b.eng.GetCorePositionForMarketFast(ctx, w.Address, mid, kind)
		if pos == nil || pos.SizeBase <= 1e-10 {
			b.tg.answerCallback(ctx, cb.ID, "No open position", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		var icon image.Image
		if b.emojis != nil {
			if kind == "SPOT" {
				base := strings.SplitN(pos.Symbol, "/", 2)[0]
				icon = b.emojis.GetCachedAvatarImage(ctx, "spot", base)
			} else {
				icon = b.emojis.GetCachedAvatarImage(ctx, "perp", pos.Symbol)
			}
		}
		pngBytes, err := RenderCorePnLCardPNG(pos, w.Address, icon)
		if err != nil {
			return
		}
		totalPnlUsd, totalPnlPct := calcCorePosTotalPnl(pos)
		caption := fmt.Sprintf("<b>%s PNL: %s (%s)</b>",
			htmlEsc(pos.Symbol), fmtSignedMoney(totalPnlUsd), fmtSignedPct(totalPnlPct))
		_, _ = b.tg.sendRich(ctx, chatID, caption, nil, [][]tgButton{{
			{Text: "Trade " + pos.Symbol, IconID: emojiWallet, CallbackData: fmt.Sprintf("mc:%d:15m", pos.MarketID)},
			{Text: "Close", CallbackData: "del"},
		}}, pngBytes, strings.ToLower(strings.ReplaceAll(pos.Symbol, "/", "_"))+"_pnl.png")

	case "prsearch": // Search Perps / Spot market prompt
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			emojiTag(emojiSearch)+" <b>Search Lighter Core Markets</b>\nSend a Perp or Spot ticker (e.g. <code>BTC</code>, <code>ETH</code>, <code>SOL</code>, <code>LIT/USDC</code>, <code>XAU</code>):",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inCoreSearch, PromptMsg: pID})

	case "co": // Legacy co:<mid>:<kind>:<side>:<amt>:<lev>:<tf>
		if len(parts) < 7 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		kind := "PERP"
		if parts[2] == "S" {
			kind = "SPOT"
		}
		side := parts[3]
		amt, _ := strconv.ParseFloat(parts[4], 64)
		lev, _ := strconv.Atoi(parts[5])
		tf := parts[6]
		if kind == "PERP" {
			if lev > 0 {
				if p := b.lighter.FindPerpByID(mid); p != nil {
					b.eng.SetUserPerpLeverage(u.TelegramID, mid, lev, p.MaxLeverage)
				}
			}
			b.execCorePerpOrderAndRender(ctx, cb.ID, chatID, msgID, u, w, mid, side, amt, tf)
		} else {
			b.execCoreSpotBuyAndRender(ctx, cb.ID, chatID, msgID, u, w, mid, amt, tf)
		}

	case "cox": // Legacy cox:<mid>:<kind>:<side>:<lev>:<tf>
		if len(parts) < 6 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			"Enter USDC amount (e.g. <code>50</code>):",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{
			Kind:      inCoreCustomOrder,
			Extra:     strings.Join(parts[1:6], ":"),
			PromptMsg: pID,
			CardMsg:   msgID,
		})

	case "cc": // Legacy close/sell: cc:<mid>:<P|S>:<pct>:<tf>
		if len(parts) < 5 {
			return
		}
		mid, _ := strconv.Atoi(parts[1])
		kind := "PERP"
		if parts[2] == "S" {
			kind = "SPOT"
		}
		pct, _ := strconv.ParseFloat(parts[3], 64)
		tf := parts[4]
		var prePos *CorePositionView
		if kind == "PERP" {
			prePos = b.eng.GetCorePositionForMarketFast(ctx, w.Address, mid, "PERP")
		}
		rec, err := b.eng.CloseCorePositionForUser(ctx, u.TelegramID, w.Address, mid, kind, pct)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Closed %.0f%% %s", pct, rec.Symbol), false)
		if kind == "PERP" {
			lev, posSide, pnlUsd, pnlPct := resolvePerpCloseMeta(prePos, rec, pct)
			b.sendTradeConfirmation(ctx, chatID, formatPerpCloseConfirm(pct, rec.Symbol, lev, posSide, rec.Price, pnlUsd, pnlPct))
		} else {
			b.sendTradeConfirmation(ctx, chatID, formatSpotOrLaunchTradeConfirm("SELL", rec.Symbol, rec.NotionalUsd))
		}
		b.refreshCoreCardAfterTrade(ctx, chatID, msgID, u, w, mid, tf)

	case "ccx": // Legacy custom close %: ccx:<mid>:<P|S>:<tf>
		if len(parts) < 4 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			"Enter percentage to close/sell (1–100):",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{
			Kind:      inCoreCustomSell,
			Extra:     strings.Join(parts[1:4], ":"),
			PromptMsg: pID,
			CardMsg:   msgID,
		})

	case "brd": // Cross-chain deposit intent: brd or brd:<chainID>[:<walletID>[:<P|S>]]
		b.tg.answerCallback(ctx, cb.ID, "", false)
		chainID := ""
		walletID := ""
		destCode := "P"
		if len(parts) > 1 {
			chainID = parts[1]
		}
		if len(parts) > 2 {
			walletID = parts[2]
		}
		if len(parts) > 3 {
			destCode = parts[3]
		}
		target := b.findUserWalletByID(u, w, walletID)
		body, kb := b.renderCrossChainDepositMenu(ctx, target, chainID, destCode)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "brr": // Perps <-> Spot internal route transfer: brr:<PS|SP>:<amt|X>[:<walletID>]
		if len(parts) < 3 {
			return
		}
		walletID := ""
		if len(parts) > 3 {
			walletID = parts[3]
		}
		target := b.findUserWalletByID(u, w, walletID)
		if strings.EqualFold(parts[2], "X") {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			dir := "Perps → Spot"
			if parts[1] == "SP" {
				dir = "Spot → Perps"
			}
			pID, _ := b.tg.sendRich(ctx, chatID, "<b>"+dir+"</b>\nEnter USDC amount:",
				nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
			b.setSession(u.TelegramID, &userSession{Kind: inCoreRouteCustom, Extra: parts[1] + ":" + target.ID, PromptMsg: pID})
			return
		}
		amt, err := strconv.ParseFloat(parts[2], 64)
		if err != nil || amt <= 0 {
			b.tg.answerCallback(ctx, cb.ID, "Invalid amount", true)
			return
		}
		fromR, toR := "PERPS", "SPOT"
		if parts[1] == "SP" {
			fromR, toR = "SPOT", "PERPS"
		}
		res, err := b.eng.TransferCoreRouteForUser(ctx, u.TelegramID, target.Address, fromR, toR, amt)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Moved "+fmtMoney(res.AmountUsdc), false)
		body, kb := b.renderBridgeMenu(ctx, target, "wm:"+target.ID, "wbr:"+target.ID, fmt.Sprintf("Moved %s %s → %s", fmtMoney(res.AmountUsdc), fromR, toR))
		b.renderTo(ctx, chatID, msgID, body, kb)
	}
}

func (b *Bot) execCorePerpOrderAndRender(ctx context.Context, cbID string, chatID, msgID int64, u *TgUser, w *TgWallet, marketID int, side string, marginUsd float64, tf string) {
	p := b.lighter.FindPerpByID(marketID)
	if p == nil {
		b.tg.answerCallback(ctx, cbID, "Perp market not found", true)
		return
	}
	lev := b.eng.GetUserPerpLeverage(u.TelegramID, p.MarketID, p.MaxLeverage)
	rec, err := b.eng.PlaceCoreOrder(ctx, CoreOrderInput{
		Address:          w.Address,
		MarketID:         p.MarketID,
		MarketKind:       "PERP",
		Side:             side,
		OrderType:        "MARKET",
		AmountUsd:        marginUsd,
		Leverage:         float64(lev),
		MaxSlippageBps:   u.ScopeSettings("core").SlippageBps,
		CallerTelegramID: u.TelegramID,
	})
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		if cbID == "" {
			_, _ = b.tg.sendRich(ctx, chatID, emojiTag(emojiCancel)+" "+htmlEsc(err.Error()), nil, [][]tgButton{{
				{Text: "Back", CallbackData: fmt.Sprintf("mc:%d:%s", p.MarketID, tf)},
			}}, nil, "")
		}
		return
	}
	b.tg.answerCallback(ctx, cbID, fmt.Sprintf("%s %s %dx ($%.0f)", rec.Side, rec.Symbol, lev, marginUsd), false)
	b.sendTradeConfirmation(ctx, chatID, formatPerpOpenConfirm(marginUsd, rec.Symbol, lev, rec.Side, rec.Price))
	b.refreshCoreCardAfterTrade(ctx, chatID, msgID, u, w, p.MarketID, tf)
}

// refreshCoreCardAfterTrade waits briefly for Lighter Core to reflect the filled position/balance
// in /api/v1/account, invalidates cache, and edits the card message in place without a duplicate message.
func (b *Bot) refreshCoreCardAfterTrade(ctx context.Context, chatID, cardMsgID int64, u *TgUser, w *TgWallet, marketID int, tf string) {
	if cardMsgID <= 0 || w == nil {
		return
	}
	time.Sleep(450 * time.Millisecond)
	b.lighter.InvalidateCoreAccountCache(w.Address)
	b.renderCoreCardDirect(ctx, chatID, cardMsgID, u, w, marketID, tf, "", false, true)
}

func resolvePerpCloseMeta(prePos *CorePositionView, rec *CoreOrderRecord, pct float64) (lev int, posSide string, pnlUsd, pnlPct float64) {
	lev = 1
	if rec != nil {
		if strings.EqualFold(rec.Side, "SHORT") {
			posSide = "LONG"
		} else {
			posSide = "SHORT"
		}
		if rec.Leverage >= 1 {
			lev = int(math.Round(rec.Leverage))
		}
	}
	if prePos != nil {
		if prePos.Leverage >= 1 {
			lev = int(math.Round(prePos.Leverage))
		}
		if prePos.Side == "LONG" || prePos.Side == "SHORT" {
			posSide = prePos.Side
		}
		totUsd, totPct := calcCorePosTotalPnl(prePos)
		frac := math.Max(0, math.Min(1, pct/100.0))
		pnlUsd = totUsd * frac
		pnlPct = totPct
	}
	return lev, posSide, pnlUsd, pnlPct
}

func (b *Bot) execCoreSpotBuyAndRender(ctx context.Context, cbID string, chatID, msgID int64, u *TgUser, w *TgWallet, marketID int, amountUsd float64, tf string) {
	s := b.lighter.FindSpotByID(marketID)
	if s == nil {
		b.tg.answerCallback(ctx, cbID, "Spot market not found", true)
		return
	}
	rec, err := b.eng.PlaceCoreOrder(ctx, CoreOrderInput{
		Address:          w.Address,
		MarketID:         s.MarketID,
		MarketKind:       "SPOT",
		Side:             "BUY",
		OrderType:        "MARKET",
		AmountUsd:        amountUsd,
		MaxSlippageBps:   u.ScopeSettings("core").SlippageBps,
		CallerTelegramID: u.TelegramID,
	})
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		if cbID == "" {
			_, _ = b.tg.sendRich(ctx, chatID, emojiTag(emojiCancel)+" "+htmlEsc(err.Error()), nil, [][]tgButton{{
				{Text: "Back", CallbackData: fmt.Sprintf("mc:%d:%s", s.MarketID, tf)},
			}}, nil, "")
		}
		return
	}
	b.tg.answerCallback(ctx, cbID, fmt.Sprintf("Bought %s %s", fmtQty(rec.SizeBase), s.BaseSymbol), false)
	usdAmt := rec.NotionalUsd
	if usdAmt <= 0 {
		usdAmt = amountUsd
	}
	b.sendTradeConfirmation(ctx, chatID, formatSpotOrLaunchTradeConfirm("BUY", s.BaseSymbol, usdAmt))
	b.refreshCoreCardAfterTrade(ctx, chatID, msgID, u, w, s.MarketID, tf)
}

func (b *Bot) execCoreSpotSellPctAndRender(ctx context.Context, cbID string, chatID, msgID int64, u *TgUser, w *TgWallet, marketID int, pct float64, tf string) {
	s := b.lighter.FindSpotByID(marketID)
	if s == nil {
		b.tg.answerCallback(ctx, cbID, "Spot market not found", true)
		return
	}
	rec, err := b.eng.CloseCorePositionForUser(ctx, u.TelegramID, w.Address, s.MarketID, "SPOT", pct)
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		if cbID == "" {
			_, _ = b.tg.sendRich(ctx, chatID, emojiTag(emojiCancel)+" "+htmlEsc(err.Error()), nil, [][]tgButton{{
				{Text: "Back", CallbackData: fmt.Sprintf("mc:%d:%s", s.MarketID, tf)},
			}}, nil, "")
		}
		return
	}
	b.tg.answerCallback(ctx, cbID, fmt.Sprintf("Sold %.0f%% %s", pct, s.BaseSymbol), false)
	b.sendTradeConfirmation(ctx, chatID, formatSpotOrLaunchTradeConfirm("SELL", s.BaseSymbol, rec.NotionalUsd))
	b.refreshCoreCardAfterTrade(ctx, chatID, msgID, u, w, s.MarketID, tf)
}
