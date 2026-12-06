package main

import (
	"context"
	"fmt"
	"image"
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
	inCustomBridge    inputKind = "CUSTOM_BRIDGE"
	inImportKey       inputKind = "IMPORT_KEY"
	inLinkWebAddr     inputKind = "LINK_WEB_ADDR"
	inWithdraw         inputKind = "WITHDRAW"
	inWalletSend       inputKind = "WALLET_SEND"
	inSendRoute        inputKind = "SEND_ROUTE"
	inWalletSendPreset inputKind = "WALLET_SEND_PRESET"
	inBuyPresets      inputKind = "BUY_PRESETS"
	inSellPresets     inputKind = "SELL_PRESETS"
	inBuyPresetSlot   inputKind = "BUY_PRESET_SLOT"
	inSellPresetSlot  inputKind = "SELL_PRESET_SLOT"
	inCustomSlippage  inputKind = "CUSTOM_SLIPPAGE"
	inLaunchNameSym    inputKind = "LAUNCH_NAME_SYM"
	inLaunchCustomBuy  inputKind = "LAUNCH_CUSTOM_BUY"
	inLaunchCustomLev  inputKind = "LAUNCH_CUSTOM_LEV"
	inLaunchField      inputKind = "LAUNCH_FIELD"
	inLaunchPerpSearch inputKind = "LAUNCH_PERP_SEARCH"
	inLaunchSpotSearch inputKind = "LAUNCH_SPOT_SEARCH"
)

const MinLaunchInitialBuyUSDC = 10.0

type userSession struct {
	Kind      inputKind
	LaunchID  string
	Extra     string
	PromptMsg int64
	CardMsg   int64
	ExpiresAt time.Time
	Draft     *launchDraft
}

type launchDraft struct {
	Mode             string
	PerpMarketID     *int
	PerpSymbol       string
	PerpMaxLeverage  int
	Direction        string
	Leverage         float64
	RewardSpotID     *int
	RewardSymbol     string
	RewardVenue      string
	Name             string
	Symbol           string
	Description      string
	Socials          string
	InitialBuy       float64
	PictureFileID    string
	PictureImageURL  string
	AwaitingField    string
	PanelMessageID   int64
	PanelPhotoFileID string
}

type Bot struct {
	cfg         Config
	eng         *Engine
	lighter     *LighterClient
	hub         *EventHub
	tg          *tgClient
	emojis      *EmojiPackManager
	botUsername string

	mu               sync.Mutex
	sessions         map[int64]*userSession
	watchers         map[int64]*coreCardWatcher
	posHiddenWallets map[int64]map[string]bool
}

func NewBot(cfg Config, eng *Engine, lighter *LighterClient, hub *EventHub) *Bot {
	tg := newTgClient(cfg.TelegramBotToken)
	var emojis *EmojiPackManager
	if eng != nil && eng.db != nil {
		tg.AttachDB(eng.db)
		emojis = NewEmojiPackManager(eng.db, tg, cfg)
	}
	return &Bot{
		cfg:              cfg,
		eng:              eng,
		lighter:          lighter,
		hub:              hub,
		tg:               tg,
		emojis:           emojis,
		botUsername:      cfg.TelegramBotUsername,
		sessions:         make(map[int64]*userSession),
		watchers:         make(map[int64]*coreCardWatcher),
		posHiddenWallets: make(map[int64]map[string]bool),
	}
}

func (b *Bot) resetPositionsWalletFilter(tgID int64) {
	b.mu.Lock()
	delete(b.posHiddenWallets, tgID)
	b.mu.Unlock()
}

func (b *Bot) togglePositionsWallet(tgID int64, walletID string) {
	walletID = strings.TrimSpace(walletID)
	if walletID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.posHiddenWallets[tgID]
	if m == nil {
		m = make(map[string]bool)
		b.posHiddenWallets[tgID] = m
	}
	if m[walletID] {
		delete(m, walletID)
	} else {
		m[walletID] = true
	}
}

func (b *Bot) isPositionsWalletEnabled(tgID int64, walletID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := b.posHiddenWallets[tgID]
	if m == nil {
		return true
	}
	return !m[walletID]
}

func (b *Bot) setSession(tgID int64, s *userSession) {
	s.ExpiresAt = time.Now().Add(30 * time.Minute)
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

func dmSourceFromMessage(text string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "message"
	}
	fields := strings.Fields(trimmed)
	cmd := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	if at := strings.IndexByte(cmd, '@'); at > 0 {
		cmd = cmd[:at]
	}
	if cmd == "" {
		return "message"
	}
	if cmd == "start" && len(fields) > 1 {
		arg := strings.TrimSpace(strings.Join(fields[1:], " "))
		if arg != "" {
			return "start " + arg
		}
	}
	return cmd
}

func (b *Bot) formatNewUserTopicAlert(from *tgUser, chat tgChat, source string) string {
	userStr := "—"
	if from != nil && strings.TrimSpace(from.Username) != "" {
		userStr = "@" + strings.TrimPrefix(strings.TrimSpace(from.Username), "@")
	}
	var nameParts []string
	if from != nil {
		if fn := strings.TrimSpace(from.FirstName); fn != "" {
			nameParts = append(nameParts, fn)
		}
		if ln := strings.TrimSpace(from.LastName); ln != "" {
			nameParts = append(nameParts, ln)
		}
	}
	nameStr := strings.Join(nameParts, " ")
	if nameStr == "" {
		nameStr = "—"
	}
	chatType := strings.TrimSpace(chat.Type)
	if chatType == "" {
		chatType = "private"
	}
	src := strings.TrimSpace(source)
	if src == "" {
		src = "start"
	}
	var uid int64
	if from != nil {
		uid = from.ID
	}
	return strings.Join([]string{
		"<b>New Telegram user</b>",
		"User: " + htmlEsc(userStr),
		fmt.Sprintf("ID: <code>%d</code>", uid),
		"Name: " + htmlEsc(nameStr),
		fmt.Sprintf("Chat: <code>%d</code> %s", chat.ID, htmlEsc(chatType)),
		"Source: " + htmlEsc(src),
	}, "\n")
}

func (b *Bot) maybeOnboardNewDMUser(ctx context.Context, chat tgChat, from *tgUser, w *TgWallet, source string) {
	if b == nil || b.eng == nil || from == nil || isGroupChat(chat) {
		return
	}
	claimed, err := b.eng.ClaimTgUserDMOnboarding(from.ID)
	if err != nil || !claimed {
		return
	}

	walletLabel := "W1"
	if w != nil && strings.TrimSpace(w.Label) != "" {
		walletLabel = strings.TrimSpace(w.Label)
	}
	if b.tg != nil && b.tg.token != "" {
		_, _ = b.tg.sendMessage(ctx, chat.ID, fmt.Sprintf(`"%s" was created successfully`, htmlEsc(walletLabel)), nil)
		if invite := strings.TrimSpace(b.cfg.TelegramChatInviteURL); invite != "" {
			_, _ = b.tg.sendMessage(ctx, chat.ID, fmt.Sprintf(`Join our chat: <a href="%s">%s</a>`, htmlEsc(invite), htmlEsc(invite)), nil)
		}
		if b.cfg.TelegramNewUserChatID != 0 {
			alertText := b.formatNewUserTopicAlert(from, chat, source)
			go func(chatID, topicID int64, body string) {
				notifyCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if _, err := b.tg.sendMessageThread(notifyCtx, chatID, topicID, body); err != nil {
					log.Printf("telegram new-user topic notify failed (chat=%d topic=%d): %v", chatID, topicID, err)
				}
			}(b.cfg.TelegramNewUserChatID, b.cfg.TelegramNewUserTopicID, alertText)
		}
	}
}

func (b *Bot) handleMessage(ctx context.Context, msg *tgMessage) {
	chatID := msg.Chat.ID
	text := strings.TrimSpace(msg.Text)
	hasPhoto := len(msg.Photo) > 0
	if text == "" && !hasPhoto {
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
	if !group && !u.DmOnboarded {
		b.maybeOnboardNewDMUser(ctx, msg.Chat, msg.From, w, dmSourceFromMessage(text))
		u.DmOnboarded = true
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
		b.handlePendingInput(ctx, chatID, msg, u, w, sess, text)
		return
	}

	if text == "" {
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
		fmt.Sprintf("Token <code>%s</code> not found.\nPaste any 0x address or ticker (e.g. <code>BTC</code>, <code>ETH</code>, <code>LIT</code>, <code>WETH</code>).", htmlEsc(text)),
		nil, [][]tgButton{
			{
				{Text: "Back", CallbackData: "h"},
				{Text: "Close", CallbackData: "del"},
			},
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
		if !group {
			return
		}
		if arg == "" {
			_, _ = b.tg.sendRich(ctx, chatID, "Usage: <code>/p BTC</code>, <code>/p LIT</code> or <code>/p 0x...</code>", nil, nil, nil, "")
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

	case "/evm", "/lighterevm":
		body, kb := b.renderMarkets("E", "A", "m", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
		return

	case "/lightfun", "/fun":
		body, kb := b.renderMarkets("L", "A", "m", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")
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
		b.sendHome(ctx, chatID, 0, u, w, "")

	case "/markets":
		body, kb := b.renderMarkets("E", "A", "m", 0)
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/positions", "/portfolio":
		b.resetPositionsWalletFilter(u.TelegramID)
		body, kb := b.renderPortfolio(ctx, u, w, 0)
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

	case "/bridge":
		body, kb := b.renderBridge(ctx, w, "")
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/launch":
		body, kb := b.renderLaunchModeStep()
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/wallet":
		body, kb := b.renderWalletManage(ctx, u, w, "")
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	case "/wallets":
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

	case "/settings":
		body, kb := b.renderSettings(u, "")
		_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, nil, "")

	default:
		b.sendHome(ctx, chatID, 0, u, w, "")
	}
}

func (b *Bot) handleChartCommand(ctx context.Context, chatID int64, group bool, u *TgUser, w *TgWallet, args []string) {
	if len(args) == 0 {
		_, _ = b.tg.sendRich(ctx, chatID, "Usage: <code>/chart BTC 15m</code> or <code>/chart ETH 1h</code>", nil, nil, nil, "")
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

// PrewarmActiveWallets hydrates recent Telegram user wallets into LighterClient's hot RAM cache
// and pins funded accounts to Lighter WebSocket so /start, /positions, /wallets, and /pnl reply instantaneously.
func (b *Bot) PrewarmActiveWallets(ctx context.Context) {
	if b == nil || b.eng == nil || b.eng.db == nil || b.lighter == nil {
		return
	}
	rows, err := b.eng.db.Query(`SELECT DISTINCT address FROM tg_wallets ORDER BY created_at DESC LIMIT 100`)
	if err != nil {
		return
	}
	var addrs []string
	for rows.Next() {
		var addr string
		if rows.Scan(&addr) == nil && evmAddrRe.MatchString(addr) {
			addrs = append(addrs, addr)
		}
	}
	_ = rows.Close()
	if len(addrs) == 0 {
		return
	}

	const workers = 6
	ch := make(chan string, len(addrs))
	for _, a := range addrs {
		ch <- a
	}
	close(ch)

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for addr := range ch {
				if ctx.Err() != nil {
					return
				}
				reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = b.lighter.FetchCoreAccount(reqCtx, addr)
				cancel()
			}
		}()
	}
	wg.Wait()
}

func (b *Bot) handlePnLCommand(ctx context.Context, chatID int64, w *TgWallet, arg string) {
	// 1. Check matching Lighter Core Perp / Spot position when arg matches a Core symbol (or as default fallback)
	if arg != "" {
		if p := b.lighter.FindPerpBySymbol(arg); p != nil {
			if cp := b.eng.GetCorePositionForMarketFast(ctx, w.Address, p.MarketID, "PERP"); cp != nil && cp.SizeBase > 1e-10 {
				var icon image.Image
				if b.emojis != nil {
					icon = b.emojis.GetCachedAvatarImage(ctx, "perp", cp.Symbol)
				}
				if pngBytes, err := RenderCorePnLCardPNG(cp, w.Address, icon); err == nil {
					totUsd, totPct := calcCorePosTotalPnl(cp)
					body := fmt.Sprintf("<b>%s %s %.0fX PNL: %s (%s)</b>",
						htmlEsc(cp.Symbol), cp.Side, math.Max(1, cp.Leverage), fmtSignedMoney(totUsd), fmtSignedPct(totPct))
					_, _ = b.tg.sendRich(ctx, chatID, body, nil, [][]tgButton{{
						{Text: "Trade " + cp.Symbol, IconID: emojiWallet, Style: "success", CallbackData: fmt.Sprintf("mc:%d:15m", cp.MarketID)},
						{Text: "Close", CallbackData: "del"},
					}}, pngBytes, strings.ToLower(cp.Symbol)+"_pnl.png")
					return
				}
			}
		}
		if s := b.lighter.FindSpotByBase(arg); s != nil {
			if cp := b.eng.GetCorePositionForMarketFast(ctx, w.Address, s.MarketID, "SPOT"); cp != nil && cp.SizeBase > 1e-10 {
				var icon image.Image
				if b.emojis != nil {
					icon = b.emojis.GetCachedAvatarImage(ctx, "spot", s.BaseSymbol)
				}
				if pngBytes, err := RenderCorePnLCardPNG(cp, w.Address, icon); err == nil {
					totUsd, totPct := calcCorePosTotalPnl(cp)
					body := fmt.Sprintf("<b>%s SPOT PNL: %s (%s)</b>",
						htmlEsc(s.BaseSymbol), fmtSignedMoney(totUsd), fmtSignedPct(totPct))
					_, _ = b.tg.sendRich(ctx, chatID, body, nil, [][]tgButton{{
						{Text: "Trade " + s.BaseSymbol, IconID: emojiWallet, Style: "success", CallbackData: fmt.Sprintf("mc:%d:15m", cp.MarketID)},
						{Text: "Close", CallbackData: "del"},
					}}, pngBytes, strings.ToLower(s.BaseSymbol)+"_spot_pnl.png")
					return
				}
			}
		}
	}

	// 2. Check LightFun Launchpad positions
	posList, _, _ := b.eng.GetWalletPositions(w.Address)
	var target *PortfolioPosition
	if arg != "" {
		if d, err := b.eng.ResolveLaunch(arg); err == nil && d != nil {
			target, _ = b.eng.GetPositionForLaunch(w.Address, d.ID)
		}
	} else if len(posList) > 0 {
		target = &posList[0]
	}

	// 3. If no arg and no Launchpad token open, auto-pick the user's largest open Core Perp position
	if (target == nil || target.Balance <= 1e-6) && arg == "" {
		snap := b.lighter.FetchCoreAccount(ctx, w.Address)
		if len(snap.Positions) > 0 {
			best := snap.Positions[0]
			for _, op := range snap.Positions[1:] {
				if op.PositionValueUsd > best.PositionValueUsd {
					best = op
				}
			}
			if cp := b.eng.GetCorePositionForMarketFast(ctx, w.Address, best.MarketID, "PERP"); cp != nil && cp.SizeBase > 1e-10 {
				var icon image.Image
				if b.emojis != nil {
					icon = b.emojis.GetCachedAvatarImage(ctx, "perp", cp.Symbol)
				}
				if pngBytes, err := RenderCorePnLCardPNG(cp, w.Address, icon); err == nil {
					totUsd, totPct := calcCorePosTotalPnl(cp)
					body := fmt.Sprintf("<b>%s %s %.0fX PNL: %s (%s)</b>",
						htmlEsc(cp.Symbol), cp.Side, math.Max(1, cp.Leverage), fmtSignedMoney(totUsd), fmtSignedPct(totPct))
					_, _ = b.tg.sendRich(ctx, chatID, body, nil, [][]tgButton{{
						{Text: "Trade " + cp.Symbol, IconID: emojiWallet, Style: "success", CallbackData: fmt.Sprintf("mc:%d:15m", cp.MarketID)},
						{Text: "Close", CallbackData: "del"},
					}}, pngBytes, strings.ToLower(cp.Symbol)+"_pnl.png")
					return
				}
			}
		}
	}

	if target == nil || target.Balance <= 1e-6 {
		_, _ = b.tg.sendRich(ctx, chatID, "No open position found for PNL card.", nil, nil, nil, "")
		return
	}
	var launchIcon image.Image
	if d, err := b.eng.GetLaunchDetail(target.LaunchID); err == nil && d != nil {
		launchIcon = b.resolveLaunchChartAvatar(ctx, d)
	}
	pngBytes, err := RenderPnLCardWithIconPNG(target, w.Address, launchIcon)
	if err != nil {
		return
	}
	body := fmt.Sprintf("<b>$%s PNL: %s (%s)</b>",
		htmlEsc(target.Symbol), fmtSignedMoney(target.UnrealizedPnlUsdc), fmtSignedPct(target.UnrealizedPnlPct))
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

func (b *Bot) sendHome(ctx context.Context, chatID, msgID int64, u *TgUser, w *TgWallet, note string) {
	body, kb := b.renderHome(ctx, u, w, note)
	if msgID > 0 {
		_ = b.tg.editRich(ctx, chatID, msgID, body, nil, kb, homeBannerJPEG, "lightfun_banner_tg.jpg")
		return
	}
	_, _ = b.tg.sendRich(ctx, chatID, body, nil, kb, homeBannerJPEG, "lightfun_banner_tg.jpg")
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

	if group && op != "m" && op != "pr" {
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
	if !group {
		fromCopy := cb.From
		b.maybeOnboardNewDMUser(ctx, cb.Message.Chat, &fromCopy, w, "callback")
	}

	switch op {
	case "h":
		b.stopChatLiveWatcher(chatID)
		b.clearSession(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		b.sendHome(ctx, chatID, msgID, u, w, "")

	case "cm", "co", "cox", "cc", "ccx", "brd", "brr", "plv", "pls", "plx", "po", "so", "pcp", "cpp", "cw", "prsearch", "ptpsl", "ptps", "ptpx", "ptpc":
		b.handleCoreCallback(ctx, cb, u, w, parts)

	case "lc": // Lighter Core: ONLY open Perps & held Spot positions across user's wallets
		b.stopChatLiveWatcher(chatID)
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLighterCoreView(ctx, u, w, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "lcp": // Perps: ONLY open Perps positions across user's wallets
		b.stopChatLiveWatcher(chatID)
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLighterCorePerpsView(ctx, u, w, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "lcs": // Spot: ONLY held Spot positions across user's wallets
		b.stopChatLiveWatcher(chatID)
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLighterCoreSpotView(ctx, u, w, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "le": // Lighter EVM: ONLY open EVM positions across user's wallets
		b.stopChatLiveWatcher(chatID)
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLighterEvmView(ctx, u, w, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "lf": // LightFun: ONLY open Launchpad positions across user's wallets
		b.stopChatLiveWatcher(chatID)
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderLightFunView(ctx, u, w, page)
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
		sc := u.ScopeSettings("lightfun")
		next := 1000
		switch slippageWholePct(sc.SlippageBps) {
		case 5:
			next = 1000
		case 10:
			next = 2000
		case 20:
			next = 5000
		default:
			next = 500
		}
		sc.SlippageBps = next
		_ = b.eng.UpdateTgUserSettings(u)
		tf := "5m"
		if len(parts) > 2 {
			tf = parts[2]
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Slippage set to %d%%", next/100), false)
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
		b.execBuyAndRender(ctx, cb.ID, chatID, msgID, u, w, parts[1], amt)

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
		b.execSellPctAndRender(ctx, cb.ID, chatID, msgID, u, w, parts[1], pct)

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
		b.setSession(u.TelegramID, &userSession{Kind: inCustomBuy, LaunchID: parts[1], PromptMsg: pID, CardMsg: msgID})

	case "xs":
		if len(parts) < 2 {
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendRich(ctx, chatID,
			"Enter sell percentage (1–100, e.g. <code>40</code>):",
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inCustomSellPct, LaunchID: parts[1], PromptMsg: pID, CardMsg: msgID})

	case "pc":
		if len(parts) < 2 {
			return
		}
		pos, err := b.eng.GetPositionForLaunch(w.Address, parts[1])
		if err != nil || pos == nil || pos.Balance <= 1e-6 {
			b.tg.answerCallback(ctx, cb.ID, "No open position", true)
			return
		}
		var launchIcon image.Image
		if d, err := b.eng.GetLaunchDetail(pos.LaunchID); err == nil && d != nil {
			launchIcon = b.resolveLaunchChartAvatar(ctx, d)
		}
		pngBytes, err := RenderPnLCardWithIconPNG(pos, w.Address, launchIcon)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, "Render failed", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		caption := fmt.Sprintf("<b>$%s PNL: %s (%s)</b>",
			htmlEsc(pos.Symbol), fmtSignedMoney(pos.UnrealizedPnlUsdc), fmtSignedPct(pos.UnrealizedPnlPct))
		_, _ = b.tg.sendRich(ctx, chatID, caption, nil, [][]tgButton{
			{{Text: "Trade " + pos.Symbol, IconID: emojiWallet, CallbackData: "t:" + pos.LaunchID + ":5m"}, {Text: "Close", CallbackData: "del"}},
		}, pngBytes, strings.ToLower(pos.Symbol)+"_pnl.png")

	case "pf":
		page := 0
		if len(parts) > 1 {
			page, _ = strconv.Atoi(parts[1])
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderPortfolio(ctx, u, w, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "pfw": // Toggle wallet visibility in /positions: pfw:<walletID>:<page>
		if len(parts) < 2 {
			return
		}
		b.togglePositionsWallet(u.TelegramID, parts[1])
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderPortfolio(ctx, u, w, 0)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "br":
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderBridge(ctx, w, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wbr": // Wallet-scoped Bridge menu: wbr:<walletID>
		walletID := ""
		if len(parts) > 1 {
			walletID = parts[1]
		}
		target := b.findUserWalletByID(u, w, walletID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderBridgeMenu(ctx, target, "wm:"+target.ID, "wbr:"+target.ID, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "bri": // Bridge In menu: bri:<walletID>[:<P|S|E>]
		walletID, destArg := "", "P"
		if len(parts) > 1 {
			walletID = parts[1]
		}
		if len(parts) > 2 {
			destArg = parts[2]
		}
		target := b.findUserWalletByID(u, w, walletID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderBridgeIn(ctx, u, target, destArg, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "bro": // Bridge Out menu: bro:<walletID>[:<auto|P|S|E>]
		walletID, srcArg := "", "auto"
		if len(parts) > 1 {
			walletID = parts[1]
		}
		if len(parts) > 2 {
			srcArg = parts[2]
		}
		target := b.findUserWalletByID(u, w, walletID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderBridgeOut(ctx, u, target, srcArg, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "bg":
		if len(parts) < 3 {
			return
		}
		walletID := ""
		if len(parts) > 3 {
			walletID = parts[3]
		}
		target := b.findUserWalletByID(u, w, walletID)
		fromR, toR := "LIGHTER_CORE", "LIGHTER_EVM"
		if parts[1] == "EC" {
			fromR, toR = "LIGHTER_EVM", "LIGHTER_CORE"
		}
		if parts[2] == "X" {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			dir := "Lighter Core → LighterEVM"
			if parts[1] == "EC" {
				dir = "LighterEVM → Lighter Core"
			}
			pID, _ := b.tg.sendRich(ctx, chatID, "<b>"+dir+"</b>\nEnter USDC amount:",
				nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
			b.setSession(u.TelegramID, &userSession{Kind: inCustomBridge, Extra: parts[1] + ":" + target.ID, PromptMsg: pID})
			return
		}
		coreBal, evmBal := b.eng.GetLiveRealmBalances(ctx, target.Address)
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
		bt, err := b.eng.BridgeUSDCForUser(u.TelegramID, target.Address, fromR, toR, amt)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Transferred "+fmtMoney(bt.AmountUsdc), false)
		body, kb := b.renderBridgeMenu(ctx, target, "wm:"+target.ID, "wbr:"+target.ID, "Transferred "+fmtMoney(bt.AmountUsdc))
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
		b.clearSession(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderWallets(ctx, u, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wm": // Manage single wallet (/wallet): wm:<walletID>
		b.clearSession(u.TelegramID)
		walletID := ""
		if len(parts) > 1 {
			walletID = parts[1]
		}
		target := b.findUserWalletByID(u, w, walletID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderWalletManage(ctx, u, target, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wb": // Wallet-scoped bucket positions (Spot / Perps / EVM / LightFun): wb:<S|P|E|L>:<walletID>[:<page>]
		b.clearSession(u.TelegramID)
		if len(parts) < 3 {
			return
		}
		bucket := parts[1]
		walletID := parts[2]
		page := 0
		if len(parts) > 3 {
			page, _ = strconv.Atoi(parts[3])
		}
		target := b.findUserWalletByID(u, w, walletID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderWalletBucketView(ctx, u, w, bucket, target, page)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wa": // Add wallet menu: Create wallet / Import key / Link web wallet
		b.clearSession(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderAddWalletMenu(u)
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wsnd": // Send USDC menu (Spot <-> Perps | To Another Wallet + wallet picker): wsnd:<walletID>
		walletID := ""
		if len(parts) > 1 {
			walletID = parts[1]
		}
		target := b.findUserWalletByID(u, w, walletID)
		if target == nil {
			b.tg.answerCallback(ctx, cb.ID, "Wallet not found", true)
			return
		}
		if target.IsWatchOnly {
			b.tg.answerCallback(ctx, cb.ID, "Watch-only wallet cannot sign transfers", true)
			return
		}
		b.clearSession(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb := b.renderWalletSend(ctx, u, target, "")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "wsr": // Spot <-> Perps smart route screen: wsr:<walletID>:<auto|S|P>
		walletID, fromArg := "", "auto"
		if len(parts) > 1 {
			walletID = parts[1]
		}
		if len(parts) > 2 {
			fromArg = parts[2]
		}
		target := b.findUserWalletByID(u, w, walletID)
		if target == nil || target.IsWatchOnly {
			b.tg.answerCallback(ctx, cb.ID, "Select a managed wallet", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb, fromCode := b.renderWalletSendRoute(ctx, u, target, fromArg, "")
		b.renderTo(ctx, chatID, msgID, body, kb)
		b.setSession(u.TelegramID, &userSession{Kind: inSendRoute, Extra: target.ID + ":" + fromCode})

	case "wsrx": // Execute Spot <-> Perps quick % or custom: wsrx:<walletID>:<S|P>:<25|50|100|X>
		if len(parts) < 4 {
			return
		}
		target := b.findUserWalletByID(u, w, parts[1])
		if target == nil || target.IsWatchOnly {
			b.tg.answerCallback(ctx, cb.ID, "Select a managed wallet", true)
			return
		}
		fromCode := strings.ToUpper(parts[2])
		fromRoute, toRoute, dirLabel := "PERPS", "SPOT", "Perps → Spot"
		if fromCode == "S" {
			fromRoute, toRoute, dirLabel = "SPOT", "PERPS", "Spot → Perps"
		} else {
			fromCode = "P"
		}
		if strings.EqualFold(parts[3], "X") {
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf(`Send USDC amount to transfer <b>%s</b> for <b>"%s"</b> (e.g. <code>50</code>):`, dirLabel, htmlEsc(target.Label)))
			b.setSession(u.TelegramID, &userSession{Kind: inSendRoute, Extra: target.ID + ":" + fromCode, PromptMsg: pID})
			return
		}
		pct, _ := strconv.ParseFloat(parts[3], 64)
		if pct <= 0 || pct > 100 {
			b.tg.answerCallback(ctx, cb.ID, "Invalid percentage", true)
			return
		}
		ov, _ := b.eng.GetWalletOverview(ctx, target.Address)
		spot, perps, _, _, _ := b.computeWalletBuckets(ov)
		avail := perps
		if fromRoute == "SPOT" {
			avail = spot
		}
		amt := math.Floor((avail*(pct/100.0))*100) / 100
		if amt < 0.01 {
			b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("No %s USDC balance available", fromRoute), true)
			return
		}
		res, err := b.eng.TransferCoreRouteForUser(ctx, u.TelegramID, target.Address, fromRoute, toRoute, amt)
		if err != nil {
			b.tg.answerCallback(ctx, cb.ID, err.Error(), true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, fmt.Sprintf("Sent %s (%s)", fmtMoney(res.AmountUsdc), dirLabel), false)
		body, kb, nextCode := b.renderWalletSendRoute(ctx, u, target, fromCode,
			fmt.Sprintf("Transferred %s (%s · TX %s)", fmtMoney(res.AmountUsdc), dirLabel, shortAddress(res.TxHash)))
		b.renderTo(ctx, chatID, msgID, body, kb)
		b.setSession(u.TelegramID, &userSession{Kind: inSendRoute, Extra: target.ID + ":" + nextCode})

	case "wsa": // To Another Wallet smart screen: wsa:<walletID>:<auto|S|P>
		walletID, fromArg := "", "auto"
		if len(parts) > 1 {
			walletID = parts[1]
		}
		if len(parts) > 2 {
			fromArg = parts[2]
		}
		target := b.findUserWalletByID(u, w, walletID)
		if target == nil || target.IsWatchOnly {
			b.tg.answerCallback(ctx, cb.ID, "Select a managed wallet", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		body, kb, fromCode := b.renderWalletSendExternal(ctx, u, target, fromArg, "")
		b.renderTo(ctx, chatID, msgID, body, kb)
		b.setSession(u.TelegramID, &userSession{Kind: inWalletSend, Extra: target.ID + ":" + fromCode})

	case "wsat": // Quick-send to another of user's own wallets: wsat:<fromWalletID>:<S|P>:<toWalletID>
		if len(parts) < 4 {
			return
		}
		src := b.findUserWalletByID(u, w, parts[1])
		dst := b.findUserWalletByID(u, w, parts[3])
		if src == nil || dst == nil || src.IsWatchOnly {
			b.tg.answerCallback(ctx, cb.ID, "Wallet not found", true)
			return
		}
		fromCode := "P"
		fromLabel := "Perps"
		if strings.EqualFold(parts[2], "S") {
			fromCode = "S"
			fromLabel = "Spot"
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendForceReply(ctx, chatID,
			fmt.Sprintf(`Send USDC amount from <b>"%s"</b> (%s) to <b>"%s"</b> (%s), e.g. <code>50</code>:`,
				htmlEsc(src.Label), fromLabel, htmlEsc(dst.Label), shortAddress(dst.Address)))
		b.setSession(u.TelegramID, &userSession{Kind: inWalletSendPreset, Extra: src.ID + ":" + fromCode + ":" + dst.ID, PromptMsg: pID})

	case "wsax": // Prompt custom 0x recipient & amount: wsax:<fromWalletID>:<S|P>
		if len(parts) < 3 {
			return
		}
		src := b.findUserWalletByID(u, w, parts[1])
		if src == nil || src.IsWatchOnly {
			b.tg.answerCallback(ctx, cb.ID, "Select a managed wallet", true)
			return
		}
		fromCode := "P"
		fromLabel := "Perps"
		if strings.EqualFold(parts[2], "S") {
			fromCode = "S"
			fromLabel = "Spot"
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		pID, _ := b.tg.sendForceReply(ctx, chatID,
			fmt.Sprintf(`Send <code>0xRecipient AMOUNT</code> from <b>"%s"</b> (%s), e.g. <code>0x1234... 50</code>:`,
				htmlEsc(src.Label), fromLabel))
		b.setSession(u.TelegramID, &userSession{Kind: inWalletSend, Extra: src.ID + ":" + fromCode, PromptMsg: pID})

	case "wwo": // Withdraw route from Bridge Out: wwo:<P|S>:<walletID>
		route := "PERPS"
		if len(parts) > 1 && strings.EqualFold(parts[1], "S") {
			route = "SPOT"
		}
		walletID := ""
		if len(parts) > 2 {
			walletID = parts[2]
		}
		target := b.findUserWalletByID(u, w, walletID)
		if target == nil {
			b.tg.answerCallback(ctx, cb.ID, "Wallet not found", true)
			return
		}
		if target.IsWatchOnly {
			b.tg.answerCallback(ctx, cb.ID, "Watch-only wallet cannot sign withdrawals", true)
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		routeLabel := "Perps"
		if route == "SPOT" {
			routeLabel = "Spot"
		}
		pID, _ := b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("<b>Withdraw %s USDC → Ethereum L1</b>\n\nSend USDC amount (e.g. <code>50</code>) to withdraw from <b>\"%s\"</b> to L1 address %s",
				routeLabel, htmlEsc(target.Label), copyAddrHTML(target.Address)),
			nil, [][]tgButton{{{Text: "Cancel", Style: "danger", CallbackData: "del"}}}, nil, "")
		b.setSession(u.TelegramID, &userSession{Kind: inWithdraw, Extra: route + ":" + target.ID, PromptMsg: pID})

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
		if u.ActiveWalletID == "" {
			u.ActiveWalletID = nw.ID
		}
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
		if parts[1] == u.ActiveWalletID {
			b.tg.answerCallback(ctx, cb.ID, "Switch active wallet before deleting", true)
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
		target := b.findUserWalletByID(u, w, parts[1])
		label := "selected"
		if target != nil && target.Label != "" {
			label = fmt.Sprintf(`"%s"`, htmlEsc(target.Label))
		}
		b.tg.answerCallback(ctx, cb.ID, "", false)
		_, _ = b.tg.sendRich(ctx, chatID,
			fmt.Sprintf("<b>Export Private Key</b>\n\nNever share your key. Reveal private key for %s wallet?", label),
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
		b.setSession(u.TelegramID, &userSession{Kind: inWithdraw, Extra: "PERPS:" + w.ID, PromptMsg: pID})

	case "st":
		b.clearSession(u.TelegramID)
		b.tg.answerCallback(ctx, cb.ID, "", false)
		if len(parts) >= 2 && parts[1] == "trade" {
			scope := "core"
			if len(parts) >= 3 {
				scope = normalizeSettingsScopeName(parts[2])
			}
			body, kb := b.renderSettingsTrade(ctx, u, w, scope, "")
			b.renderTo(ctx, chatID, msgID, body, kb)
			return
		}
		if len(parts) >= 2 && parts[1] == "general" {
			body, kb := b.renderSettingsGeneral(u, "")
			b.renderTo(ctx, chatID, msgID, body, kb)
			return
		}
		body, kb := b.renderSettingsMain("")
		b.renderTo(ctx, chatID, msgID, body, kb)

	case "sg": // Trade settings actions: sg:<scope>:<action>[:<val>]
		if len(parts) < 3 {
			return
		}
		scope := normalizeSettingsScopeName(parts[1])
		action := parts[2]
		valArg := ""
		if len(parts) >= 4 {
			valArg = parts[3]
		}
		// Backward compatibility for legacy sg:<action>:<val> callbacks
		if parts[1] != "core" && parts[1] != "evm" && parts[1] != "lightfun" {
			scope = "lightfun"
			action = parts[1]
			valArg = parts[2]
		}
		sc := u.ScopeSettings(scope)
		scopeLabel, _ := settingsScopeDisplay(scope)
		note := ""
		switch action {
		case "uta":
			if w == nil || w.IsWatchOnly {
				b.tg.answerCallback(ctx, cb.ID, "Select a managed wallet first", true)
				return
			}
			curSnap := b.lighter.FetchCoreAccount(ctx, w.Address)
			wantEnable := curSnap.AccountTradingMode != 1
			_, _, err := b.eng.SetCoreUnifiedBalanceForUser(ctx, u.TelegramID, w.Address, wantEnable)
			if err != nil {
				alertTxt := err.Error()
				if len(alertTxt) > 190 {
					alertTxt = alertTxt[:187] + "..."
				}
				b.tg.answerCallback(ctx, cb.ID, alertTxt, true)
				body, kb := b.renderSettingsTrade(ctx, u, w, "core", err.Error())
				b.renderTo(ctx, chatID, msgID, body, kb)
				return
			}
			stateLabel := "OFF"
			if wantEnable {
				stateLabel = "ON"
			}
			b.tg.answerCallback(ctx, cb.ID, "Unified Lighter Balance: "+stateLabel, false)
			body, kb := b.renderSettingsTrade(ctx, u, w, "core", fmt.Sprintf(`Unified Lighter Balance set to %s for "%s"`, stateLabel, w.Label))
			b.renderTo(ctx, chatID, msgID, body, kb)
			return
		case "sl":
			if v, err := strconv.Atoi(valArg); err == nil {
				pct := v
				if pct >= 100 && pct%100 == 0 {
					pct = pct / 100
				}
				if pct >= 1 && pct <= 50 {
					sc.SlippageBps = pct * 100
					_ = b.eng.UpdateTgUserSettings(u)
					note = fmt.Sprintf("%s Max Slippage set to %d%%", scopeLabel, pct)
				}
			}
		case "slx":
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf("Send <b>%s</b> max slippage as a whole percent from <code>1</code> to <code>50</code> (e.g. <code>10</code>):", htmlEsc(scopeLabel)))
			b.setSession(u.TelegramID, &userSession{Kind: inCustomSlippage, Extra: scope, PromptMsg: pID})
			return
		case "bl":
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf("Send USDC amount for <b>%s BUY LEFT</b> button (whole number, e.g. <code>50</code>):", htmlEsc(scopeLabel)))
			b.setSession(u.TelegramID, &userSession{Kind: inBuyPresetSlot, Extra: scope + ":L", PromptMsg: pID})
			return
		case "br":
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf("Send USDC amount for <b>%s BUY RIGHT</b> button (whole number, e.g. <code>250</code>):", htmlEsc(scopeLabel)))
			b.setSession(u.TelegramID, &userSession{Kind: inBuyPresetSlot, Extra: scope + ":R", PromptMsg: pID})
			return
		case "sl1":
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf("Send whole percent (<code>1</code>–<code>100</code>) for <b>%s SELL LEFT</b> button (e.g. <code>50</code>):", htmlEsc(scopeLabel)))
			b.setSession(u.TelegramID, &userSession{Kind: inSellPresetSlot, Extra: scope + ":L", PromptMsg: pID})
			return
		case "sl2":
			b.tg.answerCallback(ctx, cb.ID, "", false)
			pID, _ := b.tg.sendForceReply(ctx, chatID,
				fmt.Sprintf("Send whole percent (<code>1</code>–<code>100</code>) for <b>%s SELL RIGHT</b> button (e.g. <code>100</code>):", htmlEsc(scopeLabel)))
			b.setSession(u.TelegramID, &userSession{Kind: inSellPresetSlot, Extra: scope + ":R", PromptMsg: pID})
			return
		}
		b.tg.answerCallback(ctx, cb.ID, "Saved", false)
		body, kb := b.renderSettingsTrade(ctx, u, w, scope, note)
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

	case "lz", "lm", "lp", "lpp", "lps", "lpr", "lprs", "ld", "ldx", "ldback", "lfset", "lb", "lgo":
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
		MaxSlippageBps:   u.ScopeSettings("lightfun").SlippageBps,
		CallerTelegramID: u.TelegramID,
	})
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		return
	}
	b.tg.answerCallback(ctx, cbID, fmt.Sprintf("Bought %s for %s", detail.Symbol, fmtWholeMoney(tr.UsdcAmount)), false)
	if msgID > 0 {
		b.sendTokenCard(ctx, chatID, msgID, u, w, launchID, "5m", "")
	}
	b.sendTradeConfirmation(ctx, chatID, formatSpotOrLaunchTradeConfirm("BUY", detail.Symbol, tr.UsdcAmount))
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
		MaxSlippageBps:   u.ScopeSettings("lightfun").SlippageBps,
		CallerTelegramID: u.TelegramID,
	})
	if err != nil {
		b.tg.answerCallback(ctx, cbID, err.Error(), true)
		return
	}
	netUsdc := math.Max(0, tr.UsdcAmount-tr.FeeTotalUsdc)
	b.tg.answerCallback(ctx, cbID, fmt.Sprintf("Sold %s for %s", detail.Symbol, fmtWholeMoney(netUsdc)), false)
	if msgID > 0 {
		b.sendTokenCard(ctx, chatID, msgID, u, w, launchID, "5m", "")
	}
	b.sendTradeConfirmation(ctx, chatID, formatSpotOrLaunchTradeConfirm("SELL", detail.Symbol, netUsdc))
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
