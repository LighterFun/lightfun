package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DepositWatcher tracks Lighter cross-chain / bridge deposits for watched wallets and
// delivers instant Telegram DM + Web SSE notifications when a deposit lands on Lighter Core.
type DepositWatcher struct {
	db      *sql.DB
	eng     *Engine
	lighter *LighterClient
	hub     *EventHub
	bot     *Bot

	mu      sync.Mutex
	seeding map[string]bool
}

type depositWatchRow struct {
	Address       string
	TelegramID    int64
	WalletLabel   string
	DestBalance   string
	IntentAddress string
	LastSeededAt  int64
	BoostUntil    int64
	UpdatedAt     int64
}

func NewDepositWatcher(db *sql.DB, eng *Engine, lighter *LighterClient, hub *EventHub, bot *Bot) *DepositWatcher {
	return &DepositWatcher{
		db:      db,
		eng:     eng,
		lighter: lighter,
		hub:     hub,
		bot:     bot,
		seeding: make(map[string]bool),
	}
}

// RegisterWatch starts (or boosts) deposit tracking for an L1 wallet address.
// For newly watched addresses, any already-completed historical bridges are seeded
// silently so users are never spammed with old deposits.
func (w *DepositWatcher) RegisterWatch(ctx context.Context, address string, tgID int64, walletLabel, destBalance, intentAddr string) {
	if w == nil || w.db == nil || !evmAddrRe.MatchString(address) {
		return
	}
	low := strings.ToLower(strings.TrimSpace(address))
	dest := normalizeDepositDestBalance(destBalance)
	now := time.Now().UnixMilli()
	boostUntil := now + int64(45*time.Minute/time.Millisecond)

	var prevSeeded int64
	_ = w.db.QueryRow(`SELECT last_seeded_at FROM bridge_deposit_watches WHERE address=?`, low).Scan(&prevSeeded)

	_, err := w.db.Exec(`
		INSERT INTO bridge_deposit_watches (
			address, telegram_id, wallet_label, dest_balance, intent_address, last_seeded_at, boost_until, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(address) DO UPDATE SET
			telegram_id = CASE WHEN excluded.telegram_id > 0 THEN excluded.telegram_id ELSE bridge_deposit_watches.telegram_id END,
			wallet_label = CASE WHEN excluded.wallet_label != '' THEN excluded.wallet_label ELSE bridge_deposit_watches.wallet_label END,
			dest_balance = CASE WHEN excluded.dest_balance != '' THEN excluded.dest_balance ELSE bridge_deposit_watches.dest_balance END,
			intent_address = CASE WHEN excluded.intent_address != '' THEN excluded.intent_address ELSE bridge_deposit_watches.intent_address END,
			boost_until = MAX(bridge_deposit_watches.boost_until, excluded.boost_until),
			updated_at = excluded.updated_at
	`, low, tgID, strings.TrimSpace(walletLabel), dest, strings.TrimSpace(intentAddr), prevSeeded, boostUntil, now)
	if err != nil {
		log.Printf("deposit watcher register failed for %s: %v", shortAddress(low), err)
		return
	}

	if prevSeeded == 0 {
		go w.seedHistoricalForAddress(context.Background(), low)
	}
}

func normalizeDepositDestBalance(dest string) string {
	d := strings.ToLower(strings.TrimSpace(dest))
	if strings.Contains(d, "spot") || d == "s" {
		return "Spot"
	}
	return "Perps"
}

func formatBridgeAmountText(raw string) (string, float64) {
	val, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return "0", 0
	}
	if math.Abs(val-math.Round(val)) < 1e-6 {
		return strconv.FormatInt(int64(math.Round(val)), 10), val
	}
	s := strconv.FormatFloat(val, 'f', 2, 64)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s, val
}

func (w *DepositWatcher) seedHistoricalForAddress(ctx context.Context, lowAddr string) {
	if w == nil || w.lighter == nil || w.db == nil {
		return
	}
	w.mu.Lock()
	if w.seeding[lowAddr] {
		w.mu.Unlock()
		return
	}
	w.seeding[lowAddr] = true
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.seeding, lowAddr)
		w.mu.Unlock()
	}()

	bridges, err := w.lighter.GetLighterBridges(ctx, lowAddr)
	if err != nil {
		return
	}
	now := time.Now().UnixMilli()
	for _, br := range bridges {
		if br.ID <= 0 || !strings.EqualFold(strings.TrimSpace(br.Status), "completed") {
			continue
		}
		_, amt := formatBridgeAmountText(br.Amount)
		netName := normalizeDepositNetworkName(br.SourceChainID, br.Source)
		_, _ = w.db.Exec(`
			INSERT OR IGNORE INTO bridge_deposits_notified (bridge_id, address, amount_usdc, source_network, notified_at)
			VALUES (?, ?, ?, ?, ?)
		`, br.ID, lowAddr, amt, netName, now)
	}
	_, _ = w.db.Exec(`UPDATE bridge_deposit_watches SET last_seeded_at=? WHERE address=? AND last_seeded_at=0`, now, lowAddr)
}

// Start launches the lightweight deposit watcher loop (10s fast path for active deposit windows,
// 60s baseline poll for previously watched / managed wallets).
func (w *DepositWatcher) Start(ctx context.Context) {
	if w == nil || w.db == nil || w.lighter == nil {
		return
	}
	// Seed existing Telegram wallets lazily so repeat deposits to saved intent addresses are also caught.
	w.syncManagedWallets(ctx)

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	tick := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tick++
			includeBaseline := tick%6 == 0
			if tick%30 == 0 {
				w.syncManagedWallets(ctx)
			}
			w.PollOnce(ctx, includeBaseline)
		}
	}
}

func (w *DepositWatcher) syncManagedWallets(ctx context.Context) {
	if w == nil || w.db == nil {
		return
	}
	rows, err := w.db.Query(`
		SELECT LOWER(address), telegram_id, label
		FROM tg_wallets
		WHERE address != ''
		ORDER BY created_at DESC
		LIMIT 120
	`)
	if err != nil {
		return
	}
	type item struct {
		addr  string
		tgID  int64
		label string
	}
	var list []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.addr, &it.tgID, &it.label); err == nil && evmAddrRe.MatchString(it.addr) {
			list = append(list, it)
		}
	}
	rows.Close()

	now := time.Now().UnixMilli()
	for _, it := range list {
		res, err := w.db.Exec(`
			INSERT OR IGNORE INTO bridge_deposit_watches (
				address, telegram_id, wallet_label, dest_balance, intent_address, last_seeded_at, boost_until, updated_at
			) VALUES (?, ?, ?, 'Perps', '', 0, 0, ?)
		`, it.addr, it.tgID, strings.TrimSpace(it.label), now)
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				w.seedHistoricalForAddress(ctx, it.addr)
			}
		}
	}
}

// PollOnce checks watched addresses for newly completed Lighter bridge deposits.
func (w *DepositWatcher) PollOnce(ctx context.Context, includeBaseline bool) {
	if w == nil || w.db == nil || w.lighter == nil {
		return
	}
	now := time.Now().UnixMilli()
	var (
		rows *sql.Rows
		err  error
	)
	if includeBaseline {
		cutoff := now - int64(14*24*time.Hour/time.Millisecond)
		rows, err = w.db.Query(`
			SELECT address, telegram_id, wallet_label, dest_balance, intent_address, last_seeded_at, boost_until, updated_at
			FROM bridge_deposit_watches
			WHERE boost_until > ? OR updated_at > ?
			ORDER BY (boost_until > ?) DESC, updated_at DESC
			LIMIT 120
		`, now, cutoff, now)
	} else {
		rows, err = w.db.Query(`
			SELECT address, telegram_id, wallet_label, dest_balance, intent_address, last_seeded_at, boost_until, updated_at
			FROM bridge_deposit_watches
			WHERE boost_until > ?
			ORDER BY updated_at DESC
			LIMIT 60
		`, now)
	}
	if err != nil {
		return
	}
	var watches []depositWatchRow
	for rows.Next() {
		var r depositWatchRow
		if err := rows.Scan(&r.Address, &r.TelegramID, &r.WalletLabel, &r.DestBalance, &r.IntentAddress, &r.LastSeededAt, &r.BoostUntil, &r.UpdatedAt); err == nil {
			watches = append(watches, r)
		}
	}
	rows.Close()
	if len(watches) == 0 {
		return
	}

	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, watch := range watches {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(row depositWatchRow) {
			defer wg.Done()
			defer func() { <-sem }()
			w.checkAddress(ctx, row)
		}(watch)
	}
	wg.Wait()
}

func (w *DepositWatcher) checkAddress(ctx context.Context, row depositWatchRow) {
	if row.LastSeededAt == 0 {
		w.seedHistoricalForAddress(ctx, row.Address)
		return
	}

	bridges, err := w.lighter.GetLighterBridges(ctx, row.Address)
	if err != nil || len(bridges) == 0 {
		return
	}

	now := time.Now().UnixMilli()
	var fresh []LighterBridgeRecord
	for _, br := range bridges {
		if br.ID <= 0 || !strings.EqualFold(strings.TrimSpace(br.Status), "completed") {
			continue
		}
		_, amt := formatBridgeAmountText(br.Amount)
		if amt <= 0 {
			continue
		}
		netName := normalizeDepositNetworkName(br.SourceChainID, br.Source)
		res, err := w.db.Exec(`
			INSERT OR IGNORE INTO bridge_deposits_notified (bridge_id, address, amount_usdc, source_network, notified_at)
			VALUES (?, ?, ?, ?, ?)
		`, br.ID, row.Address, amt, netName, now)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n > 0 {
			fresh = append(fresh, br)
		}
	}
	if len(fresh) == 0 {
		return
	}

	// Refresh hot Core account cache immediately and auto-pin newly activated accounts on WS.
	w.lighter.InvalidateCoreAccountCache(row.Address)
	_ = w.lighter.FetchCoreAccount(ctx, row.Address)
	var port *CorePortfolio
	if w.eng != nil {
		if p, pErr := w.eng.GetCorePortfolio(ctx, row.Address); pErr == nil {
			port = p
		}
	}

	for _, br := range fresh {
		w.notifyDeposit(ctx, row, br, port)
	}
}

func (w *DepositWatcher) notifyDeposit(ctx context.Context, row depositWatchRow, br LighterBridgeRecord, port *CorePortfolio) {
	amountText, amountVal := formatBridgeAmountText(br.Amount)
	netName := normalizeDepositNetworkName(br.SourceChainID, br.Source)
	if netName == "" {
		netName = "Lighter Bridge"
	}
	// Cross-chain CCTP bridges always credit Lighter Perps balance first; only Ethereum L1 can target Spot directly.
	balanceType := "Perps"
	if strings.EqualFold(row.DestBalance, "Spot") && strings.TrimSpace(br.SourceChainID) == "1" {
		balanceType = "Spot"
	}

	displayAddr := toEIP55Address(row.Address)
	summary := fmt.Sprintf("%s USDC was deposited to your %s balance", amountText, balanceType)

	// 1) Push real-time SSE events to Web UI (instant toast + live balance update)
	if w.hub != nil {
		topic := "wallet:" + row.Address
		w.hub.PublishTopic(topic, "DEPOSIT_COMPLETED", map[string]any{
			"bridgeId":    br.ID,
			"address":     displayAddr,
			"amountUsdc":  amountVal,
			"amountText":  amountText,
			"network":     netName,
			"balanceType": balanceType,
			"walletLabel": row.WalletLabel,
			"message":     summary,
		})
		if port != nil {
			w.hub.PublishTopic(topic, "PORTFOLIO_UPDATE", port)
		}
	}

	// 2) Push instant Telegram DM to every Telegram owner of this wallet
	if w.bot == nil || w.bot.tg == nil || strings.TrimSpace(w.bot.tg.token) == "" {
		return
	}
	type tgRecipient struct {
		tgID     int64
		walletID string
		label    string
	}
	recipients := make([]tgRecipient, 0, 2)
	seen := make(map[int64]bool)

	if rows, err := w.db.Query(`SELECT telegram_id, id, label FROM tg_wallets WHERE LOWER(address)=?`, row.Address); err == nil {
		for rows.Next() {
			var rec tgRecipient
			if err := rows.Scan(&rec.tgID, &rec.walletID, &rec.label); err == nil && rec.tgID > 0 && !seen[rec.tgID] {
				seen[rec.tgID] = true
				recipients = append(recipients, rec)
			}
		}
		rows.Close()
	}
	if row.TelegramID > 0 && !seen[row.TelegramID] {
		recipients = append(recipients, tgRecipient{
			tgID:  row.TelegramID,
			label: row.WalletLabel,
		})
	}

	for _, rec := range recipients {
		walletLine := copyAddrHTML(displayAddr)
		if lbl := strings.TrimSpace(rec.label); lbl != "" {
			walletLine = fmt.Sprintf(`<b>"%s"</b> · %s`, htmlEsc(lbl), copyAddrHTML(displayAddr))
		}
		lines := []string{
			fmt.Sprintf("%s <b>%s</b>", emojiTag(emojiConfirm), htmlEsc(summary)),
			"",
			"Wallet: " + walletLine,
			fmt.Sprintf("Network: <b>%s</b>", htmlEsc(netName)),
		}
		walletCb := "wl"
		if rec.walletID != "" {
			walletCb = "wm:" + rec.walletID
		}
		kb := [][]tgButton{
			{{Text: "Wallet", CallbackData: walletCb}, {Text: "Close", CallbackData: "del"}},
		}
		if _, err := w.bot.tg.sendRich(ctx, rec.tgID, strings.Join(lines, "\n"), nil, kb, nil, ""); err != nil {
			log.Printf("deposit notify tg=%d bridge=%d failed: %v", rec.tgID, br.ID, err)
		}
	}
}
