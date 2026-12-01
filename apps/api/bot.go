package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

type inputKind string

const (
	inCustomBuy       inputKind = "CUSTOM_BUY"
	inCustomSellPct   inputKind = "CUSTOM_SELL_PCT"
	inCustomOrder     inputKind = "CUSTOM_ORDER"
	inCustomAlert     inputKind = "CUSTOM_ALERT"
	inCustomBridge    inputKind = "CUSTOM_BRIDGE"
	inImportKey       inputKind = "IMPORT_KEY"
	inLinkWebAddr     inputKind = "LINK_WEB_ADDR"
	inWithdraw        inputKind = "WITHDRAW"
	inBuyPresets      inputKind = "BUY_PRESETS"
	inSellPresets     inputKind = "SELL_PRESETS"
	inLaunchNameSym   inputKind = "LAUNCH_NAME_SYM"
	inLaunchCustomBuy inputKind = "LAUNCH_CUSTOM_BUY"
)

type userSession struct {
	Kind      inputKind
	LaunchID  string
	Extra     string
	PromptMsg int64
	ExpiresAt time.Time
	Draft     *launchDraft
}

type launchDraft struct {
	Mode         string
	PerpMarketID *int
	PerpSymbol   string
	Direction    string
	Leverage     float64
	RewardSpotID *int
	RewardSymbol string
	RewardVenue  string
	Name         string
	Symbol       string
	InitialBuy   float64
}

type Bot struct {
	cfg         Config
	eng         *Engine
	lighter     *LighterClient
	hub         *EventHub
	tg          *tgClient
	emojis      *EmojiPackManager
	botUsername string

	mu       sync.Mutex
	sessions map[int64]*userSession
	watchers map[int64]*coreCardWatcher
}

func NewBot(cfg Config, eng *Engine, lighter *LighterClient, hub *EventHub) *Bot {
	tg := newTgClient(cfg.TelegramBotToken)
	var emojis *EmojiPackManager
	if eng != nil && eng.db != nil {
		emojis = NewEmojiPackManager(eng.db, tg, cfg)
	}
	return &Bot{
		cfg:         cfg,
		eng:         eng,
		lighter:     lighter,
		hub:         hub,
		tg:          tg,
		emojis:      emojis,
		botUsername: cfg.TelegramBotUsername,
		sessions:    make(map[int64]*userSession),
		watchers:    make(map[int64]*coreCardWatcher),
	}
}

func (b *Bot) setSession(tgID int64, s *userSession) {
	s.ExpiresAt = time.Now().Add(10 * time.Minute)
	b.mu.Lock()
	b.sessions[tgID] = s
	b.mu.Unlock()
}

func (b *Bot) getSession(tgID int64) *userSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, ok := b.sessions[tgID]
	if !ok || time.Now().After(s.ExpiresAt) {
		delete(b.sessions, tgID)
		return nil
	}
	return s
}

func (b *Bot) clearSession(tgID int64) {
	b.mu.Lock()
	delete(b.sessions, tgID)
	b.mu.Unlock()
}

func isGroupChat(chat tgChat) bool {
	return chat.Type == "group" || chat.Type == "supergroup"
}

func (b *Bot) handleUpdate(ctx context.Context, upd tgUpdate) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("telegram update panic recovered: %v", r)
		}
	}()

	if upd.CallbackQuery != nil {
		b.handleCallback(ctx, upd.CallbackQuery)
		return
	}
	if upd.Message != nil && upd.Message.From != nil && !upd.Message.From.IsBot {
		b.handleMessage(ctx, upd.Message)
	}
}

func (b *Bot) handleMessage(ctx context.Context, msg *tgMessage) {
	chatID := msg.Chat.ID
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}
	group := isGroupChat(msg.Chat)

	u, w, err := b.eng.EnsureTgUser(msg.From.ID, msg.From.Username, msg.From.FirstName)
	if err != nil {
		if !group {
			_, _ = b.tg.sendRich(ctx, chatID, "Account init error: "+htmlEsc(err.Error()), nil, nil, nil, "")
		}
		return
	}

	if strings.HasPrefix(text, "/") {
		if !group {
			// Immediately delete DM messages containing /pin or /unlock arguments so secrets never linger in chat history.
			lowCmd := strings.ToLower(strings.Fields(text)[0])
			if (strings.HasPrefix(lowCmd, "/pin") || strings.HasPrefix(lowCmd, "/unlock")) && len(strings.Fields(text)) > 1 {
				b.tg.deleteMessage(ctx, chatID, msg.MessageID)
			}
			b.clearSession(u.TelegramID)
		}
		b.handleCommand(ctx, chatID, group, u, w, text)
		return
	}

	// Never react to arbitrary chatter in group chats unless it's an exact 0x launchpad address.
	if group {
		if evmAddrRe.MatchString(text) {
			if d, err := b.eng.ResolveLaunchExact(text); err == nil && d != nil {
				b.sendGroupLaunchChart(ctx, chatID, 0, d, "15m")
			}
		}
		return
	}

	if sess := b.getSession(u.TelegramID); sess != nil && sess.Kind != "" {
		b.handlePendingInput(ctx, chatID, msg.MessageID, u, w, sess, text)
		return
	}

	// Paste exact launchpad 0x address, ID, or exact ticker -> open full trading card immediately.
	if d, err := b.eng.ResolveLaunchExact(text); err == nil && d != nil {
		b.sendTokenCard(ctx, chatID, 0, u, w, d.ID, "5m", "")
		return
	}

	// Or paste any Lighter Core perp/spot symbol (e.g. BTC, ETH, LIT) -> open interactive trading card!
	if b.trySendCoreChart(ctx, chatID, 0, u, w, text, "15m", false) {
		return
	}

	// Or paste an external Lighter EVM ERC-20 address or ticker -> open EVM token card
	if ext := b.lighter.FindEvmEcosystemToken(text); ext != nil {
		body, kb := b.renderExternalEvmTokenCard(ctx, w, ext)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		return
	}

	// Fuzzy prefix fallback for LightFun launchpad tokens (e.g. "BTC5" -> "BTC5X")
	if d, err := b.eng.ResolveLaunch(text); err == nil && d != nil {
		b.sendTokenCard(ctx, chatID, 0, u, w, d.ID, "5m", "")
		return
	}

	_, _ = b.tg.sendRich(ctx, chatID,
		fmt.Sprintf("Token <code>%s</code> not found.\nPaste any 0x address or ticker (e.g. <code>BTC</code>, <code>LIT</code>, <code>BTC5X</code>, <code>WETH</code>).", htmlEsc(text)),
		nil, [][]tgButton{
			{
				{Text: "Perps", CallbackData: "pr:ALL:0"},
				{Text: "Spot", CallbackData: "pr:SPOT:0"},
			},
			{
				{Text: "Lighter EVM", CallbackData: "m:E:A:m:0"},
				{Text: "LightFun", CallbackData: "m:L:A:m:0"},
			},
			{{Text: "Back", CallbackData: "h"}},
		}, nil, "")
}

func (b *Bot) requireDM(ctx context.Context, chatID int64) {
	_, _ = b.tg.sendRich(ctx, chatID,
		"Private wallet actions are only available in direct messages.",
		nil, [][]tgButton{{
			{Text: "Open @" + b.botUsername, Style: "primary", URL: "https://t.me/" + b.botUsername},
		}}, nil, "")
}

func (b *Bot) handleCommand(ctx context.Context, chatID int64, group bool, u *TgUser, w *TgWallet, text string) {
	fields := strings.Fields(text)
	cmd := strings.ToLower(fields[0])
	if at := strings.IndexByte(cmd, '@'); at > 0 {
		cmd = cmd[:at]
	}
	arg := ""
	if len(fields) > 1 {
		arg = strings.TrimSpace(strings.Join(fields[1:], " "))
	}

	// Group-safe public commands first
	switch cmd {
	case "/chart":
		b.handleChartCommand(ctx, chatID, group, u, w, fields[1:])
		return

	case "/p", "/price", "/info":
		if arg == "" {
			_, _ = b.tg.sendRich(ctx, chatID, "Usage: <code>/p BTC</code>, <code>/p BTC5X</code> or <code>/p 0x...</code>", nil, nil, nil, "")
			return
		}
		if d, err := b.eng.ResolveLaunchExact(arg); err == nil && d != nil {
			body, kb := b.renderQuickPriceCard(ctx, d, group)
			_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
			return
		}
		if p := b.lighter.FindPerpBySymbol(arg); p != nil {
			lines := []string{
				fmt.Sprintf("<b>%s Perp · Lighter Core</b>", htmlEsc(p.Symbol)),
				fmt.Sprintf("Mark: <b>%s</b> (%s) · Max %dx · Vol %s",
					fmtPriceShort(p.MarkPrice), fmtSignedPct(p.DailyPriceChange), p.MaxLeverage, fmtCompactUSD(p.DailyQuoteVolume)),
			}
			_, _ = b.tg.sendRich(ctx, chatID, strings.Join(lines, "\n"), nil, [][]tgButton{
				{{Text: "Chart 15m", Style: "primary", CallbackData: fmt.Sprintf("mc:%d:15m", p.MarketID)}},
			}, nil, "")
			return
		}
		if s := b.lighter.FindSpotByBase(arg); s != nil {
			lines := []string{
				fmt.Sprintf("<b>%s Spot · Lighter Core</b>", htmlEsc(s.Symbol)),
				fmt.Sprintf("Price: <b>%s</b> (%s) · 24h Vol %s",
					fmtPriceShort(s.LastTradePrice), fmtSignedPct(s.DailyPriceChange), fmtCompactUSD(s.DailyQuoteVolume)),
			}
			_, _ = b.tg.sendRich(ctx, chatID, strings.Join(lines, "\n"), nil, [][]tgButton{
				{{Text: "Chart 15m", Style: "primary", CallbackData: fmt.Sprintf("mc:%d:15m", s.MarketID)}},
			}, nil, "")
			return
		}
		if d, err := b.eng.ResolveLaunch(arg); err == nil && d != nil {
			body, kb := b.renderQuickPriceCard(ctx, d, group)
			_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID, "Token not found: <code>"+htmlEsc(arg)+"</code>", nil, nil, nil, "")
		return

	case "/pnl":
		b.handlePnLCommand(ctx, chatID, w, arg)
		return

	case "/auction", "/auctions":
		body, kb := b.renderAuctions(group)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		return

	case "/evm":
		body, kb := b.renderMarkets("E", "A", "m", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		return

	case "/lightfun":
		body, kb := b.renderMarkets("L", "A", "m", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		return

	case "/core":
		if !group && w != nil {
			body, kb := b.renderLighterCoreView(ctx, w, 0)
			_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		} else {
			body, kb := b.renderPerpsBoard("SPOT", 0)
			_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		}
		return

	case "/perps":
		if arg != "" {
			if b.trySendCoreChart(ctx, chatID, 0, u, w, arg, "15m", group) {
				return
			}
		}
		body, kb := b.renderPerpsBoard("ALL", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		return

	case "/spot":
		if arg != "" {
			if b.trySendCoreChart(ctx, chatID, 0, u, w, arg+" SPOT", "15m", group) {
				return
			}
		}
		body, kb := b.renderPerpsBoard("SPOT", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		return

	case "/cancel":
		b.clearSession(u.TelegramID)
		if !group {
			body, kb := b.renderHome(ctx, u, w, "Cancelled.")
			_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		}
		return
	}

	// Private-only commands (wallets / balances / trading / settings)
	if group {
		b.requireDM(ctx, chatID)
		return
	}

	switch cmd {
	case "/start":
		if arg != "" {
			if strings.HasPrefix(arg, "perp_") || strings.HasPrefix(arg, "spot_") {
				if mid, err := strconv.Atoi(arg[5:]); err == nil && mid >= 0 {
					b.renderCoreCardDirect(ctx, chatID, 0, u, w, mid, "15m", "", false, true)
					return
				}
			}
			q := strings.TrimPrefix(arg, "tok_")
			if d, err := b.eng.ResolveLaunch(q); err == nil && d != nil {
				b.sendTokenCard(ctx, chatID, 0, u, w, d.ID, "5m", "")
				return
			}
		}
		body, kb := b.renderHome(ctx, u, w, "")
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/markets":
		realm := "E"
		if strings.EqualFold(arg, "core") {
			realm = "C"
		}
		body, kb := b.renderMarkets(realm, "A", "m", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/positions", "/portfolio":
		body, kb := b.renderPortfolio(ctx, w, 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/trade":
		if arg != "" {
			if d, err := b.eng.ResolveLaunchExact(arg); err == nil && d != nil {
				b.sendTokenCard(ctx, chatID, 0, u, w, d.ID, "5m", "")
				return
			}
			if b.trySendCoreChart(ctx, chatID, 0, u, w, arg, "15m", false) {
				return
			}
			if d, err := b.eng.ResolveLaunch(arg); err == nil && d != nil {
				b.sendTokenCard(ctx, chatID, 0, u, w, d.ID, "5m", "")
				return
			}
		}
		body, kb := b.renderMarkets("E", "A", "m", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/orders":
		body, kb := b.renderOrders(u, w)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/funds", "/bridge":
		body, kb := b.renderBridge(ctx, w, "")
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/launch":
		body, kb := b.renderLaunchModeStep()
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/wallet", "/wallets":
		body, kb := b.renderWallets(ctx, u, "")
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/pin":
		if arg == "" {
			_, _ = b.tg.sendRich(ctx, chatID,
				"<b>Zero-Operator-Access Vault PIN</b>\n\nSend <code>/pin YOUR_SECRET_PIN</code> (min 6 chars) in DM to re-encrypt your Telegram wallets with a personal scrypt key.\nOnce locked via <code>/lock</code>, even full DB + server key access cannot decrypt your keys.",
				nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")
			return
		}
		if err := b.eng.SetUserVaultPin(u.TelegramID, arg); err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, nil, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID,
			emojiTag(emojiConfirm)+" <b>Vault PIN enabled</b>\nAll your managed wallets are now re-encrypted with HKDF-SHA256 + your personal scrypt PIN.\nSession auto-locks after 30m or on <code>/lock</code>. Remember your PIN — it is never stored.",
			nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")

	case "/unlock":
		if arg == "" {
			_, _ = b.tg.sendRich(ctx, chatID, "Usage: <code>/unlock YOUR_PIN</code>", nil, nil, nil, "")
			return
		}
		if err := b.eng.UnlockUserVault(u.TelegramID, arg); err != nil {
			_, _ = b.tg.sendRich(ctx, chatID, htmlEsc(err.Error()), nil, nil, nil, "")
			return
		}
		_, _ = b.tg.sendRich(ctx, chatID, emojiTag(emojiConfirm)+" <b>Vault unlocked for 30 minutes.</b>", nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")

	case "/lock":
		b.eng.LockUserVault(u.TelegramID)
		_, _ = b.tg.sendRich(ctx, chatID, emojiTag(emojiConfirm)+" <b>Vault locked.</b> Derived key wiped from RAM.", nil, [][]tgButton{{{Text: "Wallets", CallbackData: "wl"}}}, nil, "")

	case "/rewards", "/claim":
		body, kb := b.renderRewards(w)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/settings":
		body, kb := b.renderSettings(u)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	default:
		body, kb := b.renderHome(ctx, u, w, "")
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
	}
}

func (b *Bot) handleChartCommand(ctx context.Context, chatID int64, group bool, u *TgUser, w *TgWallet, args []string) {
	if len(args) == 0 {
		_, _ = b.tg.sendRich(ctx, chatID, "Usage: <code>/chart BTC 15m</code> or <code>/chart BTC5X</code>", nil, nil, nil, "")
		return
	}
	tf := "15m"
	var queryParts []string
	for _, a := range args {
		if norm, ok := parseTimeframe(a); ok {
			tf = norm
		} else {
			queryParts = append(queryParts, a)
		}
	}
	query := strings.TrimSpace(strings.Join(queryParts, " "))
	if query == "" {
		_, _ = b.tg.sendRich(ctx, chatID, "Specify a token or perp symbol, e.g. <code>/chart BTC 15m</code>.", nil, nil, nil, "")
		return
	}

	// 1. Exact LightFun launchpad token (0x address, exact ID, or exact symbol like BTC5X)
	if d, err := b.eng.ResolveLaunchExact(query); err == nil && d != nil {
		if !group {
			b.sendTokenCard(ctx, chatID, 0, u, w, d.ID, tf, "")
			return
		}
		b.sendGroupLaunchChart(ctx, chatID, 0, d, tf)
		return
	}

	// 2. Lighter Core Perps / Spot markets (e.g. BTC, ETH, LIT, SOL — live candles + interactive card)
	if b.trySendCoreChart(ctx, chatID, 0, u, w, query, tf, group) {
		return
	}

	// 3. Fuzzy prefix fallback for LightFun launchpad tokens (e.g. BTC5 -> BTC5X)
	if d, err := b.eng.ResolveLaunch(query); err == nil && d != nil {
		if !group {
			b.sendTokenCard(ctx, chatID, 0, u, w, d.ID, tf, "")
			return
		}
		b.sendGroupLaunchChart(ctx, chatID, 0, d, tf)
		return
	}

	_, _ = b.tg.sendRich(ctx, chatID, "Market not found: <code>"+htmlEsc(query)+"</code>", nil, nil, nil, "")
}

func (b *Bot) sendGroupLaunchChart(ctx context.Context, chatID, msgID int64, d *LaunchDetail, tf string) {
	if d == nil {
		return
	}
	if tf == "" {
		tf = "15m"
	}
	iconImg := b.resolveLaunchChartAvatar(ctx, d)
	pngBytes, err := RenderTokenChartWithIconPNG(d, 0, iconImg, tf)
	if err != nil {
		return
	}
	body, kb := b.renderQuickPriceCard(ctx, d, true)
	var tfRow []tgButton
	for _, item := range []string{"1m", "5m", "15m", "1h", "1d"} {
		btn := tgButton{Text: item, CallbackData: "gc:" + d.ID + ":" + item}
		if item == tf {
			btn.Style = "primary"
		}
		tfRow = append(tfRow, btn)
	}
	fname := strings.ToLower(d.Symbol) + "_" + tf + ".png"
	if msgID > 0 {
		_ = b.tg.editRich(ctx, chatID, msgID, body, [][]tgButton{tfRow}, kb, pngBytes, fname)
	} else {
		_, _ = b.tg.sendRich(ctx, chatID, body, [][]tgButton{tfRow}, kb, pngBytes, fname)
	}
}

func (b *Bot) trySendCoreChart(ctx context.Context, chatID, msgID int64, u *TgUser, w *TgWallet, query, tf string, group bool) bool {
	q := strings.ToUpper(strings.TrimSpace(query))
	isSpotHint := strings.Contains(q, "SPOT") || strings.Contains(q, "/USDC")
	sym := strings.TrimSpace(strings.ReplaceAll(q, "SPOT", ""))
	sym = strings.TrimSuffix(sym, "/USDC")
	sym = strings.TrimPrefix(sym, "$")
	if sym == "" {
		return false
	}

	var marketID int
	found := false

	if isSpotHint {
		if s := b.lighter.FindSpotByBase(sym); s != nil {
			marketID, found = s.MarketID, true
		}
	}
	if !found {
		if p := b.lighter.FindPerpBySymbol(sym); p != nil {
			marketID, found = p.MarketID, true
		}
	}
	if !found {
		if s := b.lighter.FindSpotByBase(sym); s != nil {
			marketID, found = s.MarketID, true
		}
	}
	if !found {
		return false
	}

	b.renderCoreCardDirect(ctx, chatID, msgID, u, w, marketID, tf, "", group, true)
	return true
}

func (b *Bot) sendCoreMarketChartByID(ctx context.Context, chatID, msgID int64, marketID int, title, subtitle, tf string, price, chg, vol float64, group bool) {
	b.renderCoreCardDirect(ctx, chatID, msgID, nil, nil, marketID, tf, "", group, false)
}

func (b *Bot) handlePnLCommand(ctx context.Context, chatID int64, w *TgWallet, arg string) {
	posList, _, _ := b.eng.GetWalletPositions(w.Address)
	var target *PortfolioPosition
	if arg != "" {
		if d, err := b.eng.ResolveLaunch(arg); err == nil && d != nil {
			target, _ = b.eng.GetPositionForLaunch(w.Address, d.ID)
		}
	} else if len(posList) > 0 {
		target = &posList[0]
	}
	if target == nil || target.Balance <= 1e-6 {
		_, _ = b.tg.sendRich(ctx, chatID, "No open position found for PNL card.", nil, nil, nil, "")
		return
	}
	pngBytes, err := RenderPnLCardPNG(target, w.Address)
	if err != nil {
		return
	}
	body := fmt.Sprintf("%s <b>$%s PNL: %s (%s)</b>",
		pnlEmoji(target.UnrealizedPnlUsdc), htmlEsc(target.Symbol), fmtSignedMoney(target.UnrealizedPnlUsdc), fmtSignedPct(target.UnrealizedPnlPct))
	_, _ = b.tg.sendRich(ctx, chatID, body, nil, [][]tgButton{{
		{Text: "Trade " + target.Symbol, IconID: emojiWallet, Style: "success", URL: fmt.Sprintf("https://t.me/%s?start=tok_%s", b.botUsername, target.LaunchID)},
		{Text: "Close", CallbackData: "del"},
	}}, pngBytes, strings.ToLower(target.Symbol)+"_pnl.png")
}

func (b *Bot) sendTokenCard(ctx context.Context, chatID, msgID int64, u *TgUser, w *TgWallet, launchID, tf, note string) {
	card, err := b.renderTokenCard(ctx, u, w, launchID, tf, note)
	if err != nil {
		_, _ = b.tg.sendRich(ctx, chatID, "Token not found.", nil, nil, nil, "")
		return
	}
	fname := strings.ToLower(card.Symbol) + "_" + tf + ".png"
	if msgID > 0 {
		_ = b.tg.editRich(ctx, chatID, msgID, card.Text, card.TopRows, card.Rows, card.ChartPNG, fname)
	} else {
		_, _ = b.tg.sendRich(ctx, chatID, card.Text, card.TopRows, card.Rows, card.ChartPNG, fname)
	}
}

func (b *Bot) renderTo(ctx context.Context, chatID, msgID int64, text string, kb [][]tgButton) {
	if msgID > 0 {
		if err := b.tg.editRich(ctx, chatID, msgID, text, nil, kb, nil, ""); err == nil {
			return
		}
	}
	_, _ = b.tg.sendRich(ctx, chatID, text, nil, kb, nil, "")
}

func (b *Bot) handleCallback(ctx context.Context, cb *tgCallbackQuery) {
	if cb.Message == nil {
		b.tg.answerCallback(ctx, cb.ID, "", false)
		return
	}
	chatID := cb.Message.Chat.ID
	msgID := cb.Message.MessageID
	group := isGroupChat(cb.Message.Chat)
	data := cb.Data

	if data == "noop" {
		b.tg.answerCallback(ctx, cb.ID, "", false)
		return
	}
	if data == "del" {
		b.stopChatLiveWatcher(chatID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.tg.deleteMessage(ctx, chatID, msgID)
		return
	}

	parts := strings.Split(data, ":")
	op := parts[0]

	// Public launchpad group chart timeframe callback (works in groups and DMs)
	if op == "gc" && len(parts) >= 3 {
		launchID := parts[1]
		tf := parts[2]
		b.tg.answerCallback(ctx, cb.ID, "", false)
		if d, err := b.eng.GetLaunchDetail(launchID); err == nil && d != nil {
			b.sendGroupLaunchChart(ctx, chatID, msgID, d, tf)
		}
		return
	}

	// Public chart / trade card callback works in both groups and DMs
	if op == "mc" && len(parts) >= 3 {
		mid, _ := strconv.Atoi(parts[1])
		tf := parts[2]
		b.tg.answerCallback(ctx, cb.ID, "", false)
		if group {
			b.sendCoreTradeCard(ctx, chatID, msgID, nil, nil, mid, tf, 0, "", true)
			return
		}
		u, w, err := b.eng.EnsureTgUser(cb.From.ID, cb.From.Username, cb.From.FirstName)
		if err != nil {
			return
		}
		if b.emojis != nil {
			b.emojis.SetBotIdentity(b.botUsername, u.TelegramID)
		}
		b.sendCoreTradeCard(ctx, chatID, msgID, u, w, mid, tf, 0, "", false)
		return
	}

	if group && op != "m" && op != "pr" && op != "au" {
		b.tg.answerCallback(ctx, cb.ID, "Open @"+b.botUsername+" in DM to trade", true)
		return
	}

	u, w, err := b.eng.EnsureTgUser(cb.From.ID, cb.From.Username, cb.From.FirstName)
	if err != nil {
		b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
		return
	}
	if b.emojis != nil {
		b.emojis.SetBotIdentity(b.botUsername, u.TelegramID)
	}

	switch op {
	case "h":
		b.stopChatLiveWatcher(chatID)
		b.clearSession(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderHome(ctx, u, w, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "cm", "co", "cox", "cc", "ccx", "brd", "brr", "plv", "pls", "plx", "po", "so", "pcp", "cpp", "cw", "prsearch":
		b.handleCoreCallback(ctx, cb, u, w, parts)

	case "lc": // Lighter Core overview: ONLY open Perps positions + Spot tokens
		b.stopChatLiveWatcher(chatID)
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLighterCoreView(ctx, w, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "et": // External Lighter EVM ERC-20 token card
		if len(parts) < 2 {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			return
		}
		tok := b.lighter.FindEvmEcosystemToken(parts[1])
		if tok == nil {
			b.tg.answerCallback(ctx, cb.ID, "EVM token not found", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderExternalEvmTokenCard(ctx, w, tok)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "m":
		realm, filter, sortKey, page := "E", "A", "m", 0
		if len(parts) > 1 {
			realm = parts[1]
		}
		if len(parts) > 2 {
			filter = parts[2]
		}
		if len(parts) > 3 {
			sortKey = parts[3]
		}
		if len(parts) > 4 {
			page, _ = strconv.Atoi(parts[4])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderMarkets(realm, filter, sortKey, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "t": // Token trading card with embedded chart: t:<launchID>:<tf>
		if len(parts) < 2 {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			return
		}
		tf := "5m"
		if len(parts) > 2 && parts[2] != "" {
			tf = parts[2]
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.sendTokenCard(ctx, chatID, msgID, u, w, parts[1], tf, "")

	case "tw": // Switch wallet right inside token card: tw:<walletID>:<launchID>
		if len(parts) < 3 {
			return
		}
		sw, err := b.eng.SwitchTgWallet(u.TelegramID, parts[1])
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		u.ActiveWalletID = sw.ID
		b.tg.answerCallback(ctx, cb.ID, "Active wallet: "+sw.Label, false)
		b.sendTokenCard(ctx, chatID, msgID, u, sw, parts[2], "5m", "")

	case "tsl": // Cycle slippage right inside token card: tsl:<launchID>:<tf>
		if len(parts) < 2 {
			return
		}
		next := 300
		switch u.SlippageBps {
		case 100:
			next = 300
		case 300:
			next = 500
		case 500:
			next = 1000
		default:
			next = 100
		}
		u.SlippageBps = next
		_ = b.eng.UpdateTgUserSettings(u)
		tf := "5m"
		if len(parts) > 2 {
			tf = parts[2]
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Slippage set to %.0f%%", float64(next)/100.0), false)
		b.sendTokenCard(ctx, chatID, msgID, u, w, parts[1], tf, "")

	case "qb":
		if len(parts) < 3 {
			return
		}
		amt, err := strconv.ParseFloat(parts[2], 64)
		if err != nil || amt <= 0 {
			b.tg.answerCallback(ctx, cb.ID, "Invalid amount", true)
			return
		}
		if u.TurboMode {
			b.execBuyAndRender(ctx, cb.ID, chatID, msgID, u, w, parts[1], amt)
		} else {
			b.showBuyConfirm(ctx, cb.ID, chatID, msgID, parts[1], amt)
		}

	case "cb":
		if len(parts) < 3 {
			return
		}
		amt, _ := strconv.ParseFloat(parts[2], 64)
		b.execBuyAndRender(ctx, cb.ID, chatID, msgID, u, w, parts[1], amt)

	case "qs":
		if len(parts) < 3 {
			return
		}
		pct, err := strconv.ParseFloat(parts[2], 64)
		if err != nil || pct <= 0 || pct > 100 {
			b.tg.answerCallback(ctx, cb.ID, "Invalid percent", true)
			return
		}
		if u.TurboMode {
			b.execSellPctAndRender(ctx, cb.ID, chatID, msgID, u, w, parts[1], pct)
		} else {
			b.showSellConfirm(ctx, cb.ID, chatID, msgID, w, parts[1], pct)
		}

	case "cs":
		if len(parts) < 3 {
			return
		}
		pct, _ := strconv.ParseFloat(parts[2], 64)
		b.execSellPctAndRender(ctx, cb.ID, chatID, msgID, u, w, parts[1], pct)

	case "xb":
		if len(parts) < 2 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			"Enter USDC amount to buy (e.g. <code>350</code>):",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inCustomBuy, LaunchID: parts[1], PromptMsg: pID})

	case "xs":
		if len(parts) < 2 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			"Enter sell percentage (1–100, e.g. <code>40</code>):",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inCustomSellPct, LaunchID: parts[1], PromptMsg: pID})

	case "pc":
		if len(parts) < 2 {
			return
		}
		pos, err := b.eng.GetPositionForLaunch(w.Address, parts[1])
		if err != nil || pos == nil || pos.Balance <= 1e-6 {
			b.tg.answerCallback(ctx, cb.ID, "No open position", true)
			return
		}
		pngBytes, err := RenderPnLCardPNG(pos, w.Address)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, "Render failed", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		caption := fmt.Sprintf("%s <b>$%s PNL: %s (%s)</b>",
			pnlEmoji(pos.UnrealizedPnlUsdc), htmlEsc(pos.Symbol), fmtSignedMoney(pos.UnrealizedPnlUsdc), fmtSignedPct(pos.UnrealizedPnlPct))
		_, _ = b.tg.sendRich(ctx, chatID, caption, nil, [][]tgButton{
			{{Text: "Trade " + pos.Symbol, IconID: emojiWallet, CallbackData: "t:" + pos.LaunchID + ":5m"}, {Text: "Close", CallbackData: "del"}},
		}, pngBytes, strings.ToLower(pos.Symbol)+"_pnl.png")

	case "cl":
		if len(parts) < 2 {
			return
		}
		res, err := b.eng.ClaimRewards(parts[1], w.Address)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Claimed %s (%s)", fmtMoney(floatField(res, "claimedUsdc")), strField(res, "rewardSymbol")), true)
		body, kb := b.renderRewards(w)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "rw":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderRewards(w)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "ra":
		posList, _, _ := b.eng.GetWalletPositions(w.Address)
		claimed, cnt := 0.0, 0
		for _, p := range posList {
			if p.ClaimableRewardUsdc > 0.001 {
				if res, err := b.eng.ClaimRewards(p.LaunchID, w.Address); err == nil {
					claimed += floatField(res, "claimedUsdc")
					cnt++
				}
			}
		}
		if cnt == 0 {
			b.tg.answerCallback(ctx, cb.ID, "No claimable rewards", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Claimed %s from %d tokens", fmtMoney(claimed), cnt), true)
		body, kb := b.renderRewards(w)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "pf":
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderPortfolio(ctx, w, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "ol":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderOrders(u, w)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "os":
		if len(parts) < 2 {
			return
		}
		body, kb, err := b.renderOrderSetup(parts[1])
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "oc":
		if len(parts) < 4 {
			return
		}
		d, err := b.eng.GetLaunchDetail(parts[1])
		if err != nil || d == nil {
			b.tg.answerCallback(ctx, cb.ID, "Token not found", true)
			return
		}
		pct, _ := strconv.ParseFloat(parts[3], 64)
		targetMcap := math.Max(100, d.MarketCapUsdc*(1+pct/100.0))
		in := CreateOrderInput{
			TelegramID:      u.TelegramID,
			TraderAddress:   w.Address,
			LaunchID:        d.ID,
			TriggerMcapUsdc: targetMcap,
		}
		switch parts[2] {
		case "LB":
			in.OrderType = "LIMIT_BUY"
			in.AmountUsdc = 250
		case "TP":
			in.OrderType = "TAKE_PROFIT"
			in.SellPct = 50
		case "SL":
			in.OrderType = "STOP_LOSS"
			in.SellPct = 100
		}
		ord, err := b.eng.CreateLimitOrder(in)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("%s set at %s MCap", ord.OrderType, fmtCompactUSD(ord.TriggerMcapUsdc)), true)
		body, kb := b.renderOrders(u, w)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "ox":
		if len(parts) < 3 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		hint := "Send: <code>TARGET_MCAP USDC_AMOUNT</code> (e.g. <code>20000 300</code>)"
		if parts[2] != "LB" {
			hint = "Send: <code>TARGET_MCAP SELL_PCT</code> (e.g. <code>50000 50</code>)"
		}
		pID, _ := b.tg.sendRich(ctx, chatID, "<b>Custom Order ("+parts[2]+")</b>\n"+hint,
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inCustomOrder, LaunchID: parts[1], Extra: parts[2], PromptMsg: pID})

	case "od":
		if len(parts) < 2 {
			return
		}
		if err := b.eng.CancelLimitOrder(parts[1], w.Address); err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Order cancelled", false)
		body, kb := b.renderOrders(u, w)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "as":
		if len(parts) < 2 {
			return
		}
		body, kb, err := b.renderAlertSetup(parts[1])
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "ac":
		if len(parts) < 3 {
			return
		}
		d, err := b.eng.GetLaunchDetail(parts[1])
		if err != nil || d == nil {
			b.tg.answerCallback(ctx, cb.ID, "Token not found", true)
			return
		}
		pct, _ := strconv.ParseFloat(parts[2], 64)
		target := math.Max(100, d.MarketCapUsdc*(1+pct/100.0))
		dir := "ABOVE"
		if pct < 0 {
			dir = "BELOW"
		}
		if _, err := b.eng.CreatePriceAlert(u.TelegramID, d.ID, dir, target); err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Alert %s @ %s MCap", d.Symbol, fmtCompactUSD(target)), true)
		body, kb := b.renderOrders(u, w)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "ax":
		if len(parts) < 2 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID, "Enter target <b>Market Cap (USDC)</b> (e.g. <code>100K</code>):",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inCustomAlert, LaunchID: parts[1], PromptMsg: pID})

	case "ad":
		if len(parts) < 2 {
			return
		}
		_ = b.eng.DeletePriceAlert(parts[1], u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "Alert removed", false)
		body, kb := b.renderOrders(u, w)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "br":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderBridge(ctx, w, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "bg":
		if len(parts) < 3 {
			return
		}
		fromR, toR := "LIGHTER_CORE", "LIGHTER_EVM"
		if parts[1] == "EC" {
			fromR, toR = "LIGHTER_EVM", "LIGHTER_CORE"
		}
		if parts[2] == "X" {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			dir := "Lighter Core → Lighter EVM"
			if parts[1] == "EC" {
				dir = "Lighter EVM → Lighter Core"
			}
			pID, _ := b.tg.sendRich(ctx, chatID, "<b>"+dir+"</b>\nEnter USDC amount:",
				nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
			b.setSession(u.TelegramID, &userSession{Kind: inCustomBridge, Extra: parts[1], PromptMsg: pID})
			return
		}
		coreBal, evmBal := b.eng.GetLiveRealmBalances(ctx, w.Address)
		var amt float64
		if parts[2] == "A" {
			if fromR == "LIGHTER_CORE" {
				amt = coreBal
			} else {
				amt = evmBal
			}
		} else {
			amt, _ = strconv.ParseFloat(parts[2], 64)
		}
		bt, err := b.eng.BridgeUSDCForUser(u.TelegramID, w.Address, fromR, toR, amt)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Transferred "+fmtMoney(bt.AmountUsdc), false)
		body, kb := b.renderBridge(ctx, w, "Transferred "+fmtMoney(bt.AmountUsdc))
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "fc":
		evmAdd, coreAdd, err := b.eng.FaucetTopUp(w.Address)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		note := fmt.Sprintf("Credited +%s EVM · +%s Core", fmtWholeMoney(evmAdd), fmtWholeMoney(coreAdd))
		b.tg.answerCallback(ctx, cb.ID, note, false)
		body, kb := b.renderBridge(ctx, w, note)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wl":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderWallets(ctx, u, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "ws":
		if len(parts) < 2 {
			return
		}
		sw, err := b.eng.SwitchTgWallet(u.TelegramID, parts[1])
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		u.ActiveWalletID = sw.ID
		b.tg.answerCallback(ctx, cb.ID, "Active: "+sw.Label, false)
		body, kb := b.renderWallets(ctx, u, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wn":
		nw, err := b.eng.CreateTgWallet(u.TelegramID, "")
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		u.ActiveWalletID = nw.ID
		b.tg.answerCallback(ctx, cb.ID, "Created "+nw.Label, false)
		body, kb := b.renderWallets(ctx, u, fmt.Sprintf(`Created "%s" (%s)`, nw.Label, shortAddress(nw.Address)))
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wdl":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderDeleteWalletMenu(u)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wd":
		if len(parts) < 2 {
			return
		}
		if err := b.eng.DeleteTgWallet(u.TelegramID, parts[1]); err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		u, _ = b.eng.GetTgUser(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "Wallet deleted", false)
		body, kb := b.renderWallets(ctx, u, "Wallet removed.")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wi":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			"<b>Import Private Key</b>\n\nSend your 64-char hex private key. Your message will be deleted immediately.",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inImportKey, PromptMsg: pID})

	case "wk":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			"<b>Link Web Wallet</b>\n\nSend your <code>0x...</code> address from LightFun Web to sync balances &amp; positions:",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inLinkWebAddr, PromptMsg: pID})

	case "we":
		if len(parts) < 2 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		_, _ = b.tg.sendRich(ctx, chatID,
			"<b>Export Private Key</b>\n\nNever share your key. Reveal active wallet private key?",
			nil, [][]tgButton{{
				{Text: "Reveal Key", Style: "danger", CallbackData: "wx:" + parts[1]},
				{Text: "Cancel", CallbackData: "del"},
			}}, nil, "")

	case "wx":
		if len(parts) < 2 {
			return
		}
		addr, pk, err := b.eng.ExportTgWalletPrivateKey(u.TelegramID, parts[1])
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.renderTo(ctx, chatID, msgID,
			fmt.Sprintf("<b>Private Key</b>\n%s\n\n<tg-spoiler><code>%s</code></tg-spoiler>\n\nDelete this message after copying.", copyAddrHTML(addr), pk),
			[][]tgButton{{{Text: "Delete Message", Style: "danger", CallbackData: "del"}}})

	case "ww":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			"<b>Withdraw Lighter Core USDC → Ethereum L1</b>\n\nSend amount (e.g. <code>50</code> or <code>50 spot</code>) to withdraw from Lighter L2 to your L1 wallet "+copyAddrHTML(w.Address),
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inWithdraw, PromptMsg: pID})

	case "st":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderSettings(u)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "sg":
		if len(parts) < 3 {
			return
		}
		switch parts[1] {
		case "tb":
			u.TurboMode = !u.TurboMode
			_ = b.eng.UpdateTgUserSettings(u)
		case "sl":
			if v, err := strconv.Atoi(parts[2]); err == nil && v >= 50 && v <= 5000 {
				u.SlippageBps = v
				_ = b.eng.UpdateTgUserSettings(u)
			}
		case "al":
			u.AlertsNewLaunches = !u.AlertsNewLaunches
			_ = b.eng.UpdateTgUserSettings(u)
		case "ar":
			u.AlertsRewards = !u.AlertsRewards
			_ = b.eng.UpdateTgUserSettings(u)
		case "bp":
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendRich(ctx, chatID,
				"Send 2 Buy USDC presets separated by space (e.g. <code>50 250</code>):",
				nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
			b.setSession(u.TelegramID, &userSession{Kind: inBuyPresets, PromptMsg: pID})
			return
		case "sp":
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendRich(ctx, chatID,
				"Send 2 Sell % presets separated by space (e.g. <code>50 100</code>):",
				nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
			b.setSession(u.TelegramID, &userSession{Kind: inSellPresets, PromptMsg: pID})
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Saved", false)
		body, kb := b.renderSettings(u)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "pr":
		cat, page := "ALL", 0
		if len(parts) > 1 {
			cat = parts[1]
		}
		if len(parts) > 2 {
			page, _ = strconv.Atoi(parts[2])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderPerpsBoard(cat, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "au":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderAuctions(group)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "aclaim":
		if len(parts) < 2 {
			return
		}
		auc, err := b.eng.ClaimAuction(parts[1], w.Address)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Claimed $%s for %s", auc.Ticker, fmtWholeMoney(auc.CurrentPriceUsdc)), true)
		body, kb := b.renderAuctions(false)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "lz", "lm", "lp", "ld", "lb", "lgo":
		b.handleLaunchCallback(ctx, cb, u, w, parts)

	default:
		b.tg.answerCallback(ctx, cb.ID, "", false)
	}
}

func (b *Bot) showBuyConfirm(ctx context.Context, cbID string, chatID, msgID int64, launchID string, amt float64) {
	d, err := b.eng.GetLaunchDetail(launchID)
	if err != nil || d == nil {
		b.tg.answerCallback(ctx, cbID, "Token not found", true)
		return
	}
	q, err := b.eng.PreviewTrade(launchID, "BUY", amt)
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		return
	}
	b.tg.answerCallback(ctx, cbID, "", false)
	lines := []string{
		fmt.Sprintf("<b>Confirm Buy · %s</b>", htmlEsc(d.Symbol)),
		"",
	}
	lines = append(lines, treeRows([]string{
		fmt.Sprintf("Spend: <b>%s</b>", fmtMoney(q.GrossUsdc)),
		fmt.Sprintf("Receive: <b>~%s %s</b>", fmtQty(q.TokenAmount), htmlEsc(d.Symbol)),
		fmt.Sprintf("Impact: <b>+%.2f%%</b> · Fee: $%.2f", q.PriceImpactPct, q.FeeTotalUsdc),
	})...)
	b.renderTo(ctx, chatID, msgID, strings.Join(lines, "\n"), [][]tgButton{
		{
			{Text: fmt.Sprintf("Confirm BUY %s", fmtWholeMoney(amt)), Style: "success", CallbackData: fmt.Sprintf("cb:%s:%.2f", d.ID, amt)},
			{Text: "Cancel", Style: "danger", CallbackData: "t:" + d.ID + ":5m"},
		},
	})
}

func (b *Bot) showSellConfirm(ctx context.Context, cbID string, chatID, msgID int64, w *TgWallet, launchID string, pct float64) {
	d, err := b.eng.GetLaunchDetail(launchID)
	if err != nil || d == nil {
		b.tg.answerCallback(ctx, cbID, "Token not found", true)
		return
	}
	pos, _ := b.eng.GetPositionForLaunch(w.Address, d.ID)
	if pos == nil || pos.Balance <= 1e-6 {
		b.tg.answerCallback(ctx, cbID, "No tokens to sell", true)
		return
	}
	tokAmt := pos.Balance * (pct / 100.0)
	q, err := b.eng.PreviewTrade(launchID, "SELL", tokAmt)
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		return
	}
	b.tg.answerCallback(ctx, cbID, "", false)
	lines := []string{
		fmt.Sprintf("<b>Confirm Sell · %s (%.0f%%)</b>", htmlEsc(d.Symbol), pct),
		"",
	}
	lines = append(lines, treeRows([]string{
		fmt.Sprintf("Sell: <b>%s %s</b>", fmtQty(tokAmt), htmlEsc(d.Symbol)),
		fmt.Sprintf("Receive: <b>%s</b>", fmtMoney(q.NetUsdc)),
		fmt.Sprintf("Impact: <b>-%.2f%%</b> · Fee: $%.2f", q.PriceImpactPct, q.FeeTotalUsdc),
	})...)
	b.renderTo(ctx, chatID, msgID, strings.Join(lines, "\n"), [][]tgButton{
		{
			{Text: fmt.Sprintf("Confirm SELL %.0f%%", pct), Style: "danger", CallbackData: fmt.Sprintf("cs:%s:%.2f", d.ID, pct)},
			{Text: "Cancel", CallbackData: "t:" + d.ID + ":5m"},
		},
	})
}

func (b *Bot) execBuyAndRender(ctx context.Context, cbID string, chatID, msgID int64, u *TgUser, w *TgWallet, launchID string, amt float64) {
	tr, detail, err := b.eng.ExecuteTrade(launchID, TradeRequestInput{
		TraderAddress:    w.Address,
		Side:             "BUY",
		Amount:           amt,
		MaxSlippageBps:   u.SlippageBps,
		CallerTelegramID: u.TelegramID,
	})
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		return
	}
	b.tg.answerCallback(ctx, cbID, fmt.Sprintf("Bought %s for %s", detail.Symbol, fmtWholeMoney(tr.UsdcAmount)), false)
	b.sendTokenCard(ctx, chatID, msgID, u, w, launchID, "5m", tradeReceiptLine("BUY", detail.Symbol, tr.UsdcAmount, detail.MarketCapUsdc))
}

func (b *Bot) execSellPctAndRender(ctx context.Context, cbID string, chatID, msgID int64, u *TgUser, w *TgWallet, launchID string, pct float64) {
	pos, err := b.eng.GetPositionForLaunch(w.Address, launchID)
	if err != nil || pos == nil || pos.Balance <= 1e-6 {
		b.tg.answerCallback(ctx, cbID, "No open position", true)
		return
	}
	tr, detail, err := b.eng.ExecuteTrade(launchID, TradeRequestInput{
		TraderAddress:    w.Address,
		Side:             "SELL",
		Amount:           pos.Balance * (pct / 100.0),
		MaxSlippageBps:   u.SlippageBps,
		CallerTelegramID: u.TelegramID,
	})
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		return
	}
	netUsdc := math.Max(0, tr.UsdcAmount-tr.FeeTotalUsdc)
	b.tg.answerCallback(ctx, cbID, fmt.Sprintf("Sold %s for %s", detail.Symbol, fmtWholeMoney(netUsdc)), false)
	b.sendTokenCard(ctx, chatID, msgID, u, w, launchID, "5m", tradeReceiptLine("SELL", detail.Symbol, netUsdc, detail.MarketCapUsdc))
}

func parseTimeframe(s string) (string, bool) {
	v := strings.ToLower(strings.TrimSpace(s))
	v = strings.TrimSuffix(v, "in") // 15min -> 15m
	switch v {
	case "1m", "5m", "15m", "1h", "4h", "1d":
		return v, true
	default:
		return "", false
	}
}
