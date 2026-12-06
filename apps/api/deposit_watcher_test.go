package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDepositWatcherDetectsNewBridgeWithoutHistoricalSpam(t *testing.T) {
	var (
		mu      sync.Mutex
		bridges = []LighterBridgeRecord{
			{
				ID:            1001,
				Source:        "Arbitrum One",
				SourceChainID: "42161",
				Amount:        "10.000000",
				Status:        "completed",
			},
		}
		tgMessages []string
	)

	lighterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/bridges":
			mu.Lock()
			list := append([]LighterBridgeRecord(nil), bridges...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "bridges": list})
		case "/api/v1/account":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "accounts": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer lighterSrv.Close()

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/sendRichMessage") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body)
			mu.Lock()
			tgMessages = append(tgMessages, string(raw))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 1}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if txt, ok := body["text"].(string); ok {
				mu.Lock()
				tgMessages = append(tgMessages, txt)
				mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 1}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer tgSrv.Close()

	cfg := LoadConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "deposits.db")
	cfg.LighterAPIBase = lighterSrv.URL
	cfg.AllowPaperTrading = true
	cfg.TelegramBotToken = "123456:TESTTOKEN"

	db, err := OpenDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	hub := NewEventHub()
	lighter := NewLighterClient(cfg)
	eng := NewEngine(cfg, db, lighter, hub)
	bot := NewBot(cfg, eng, lighter, hub)
	bot.tg.baseURL = tgSrv.URL + "/bot" + cfg.TelegramBotToken
	watcher := NewDepositWatcher(db, eng, lighter, hub, bot)

	addr := "0x21B037b571d9B190d96b9Cb3D8b559AAc815D3e1"
	ctx := context.Background()

	// Seed wallet in tg_wallets
	_, err = db.Exec(`INSERT INTO tg_wallets (id, telegram_id, label, address, enc_privkey, is_watch_only, created_at) VALUES ('w_test', 999, 'W2', ?, '', 0, 1)`, addr)
	if err != nil {
		t.Fatalf("insert tg_wallet: %v", err)
	}

	// Register watch and wait until initial historical seed completes
	watcher.RegisterWatch(ctx, addr, 999, "W2", "Lighter Perps", "0xaCD5EA9D40F2AEa158Ca1451E3c84baA6656466b")
	for i := 0; i < 100; i++ {
		var seeded int64
		_ = db.QueryRow(`SELECT last_seeded_at FROM bridge_deposit_watches WHERE address=?`, strings.ToLower(addr)).Scan(&seeded)
		if seeded > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Polling right away should NOT notify historical bridge #1001
	watcher.PollOnce(ctx, false)
	mu.Lock()
	if len(tgMessages) != 0 {
		t.Fatalf("expected 0 messages for historical bridge, got %v", tgMessages)
	}
	mu.Unlock()

	// Subscribe to wallet SSE topic before the new deposit lands
	sub := hub.Subscribe("wallet:" + strings.ToLower(addr))
	defer hub.Unsubscribe(sub)

	// New completed deposit #1002 arrives on Lighter!
	mu.Lock()
	bridges = append(bridges, LighterBridgeRecord{
		ID:            1002,
		Source:        "Arbitrum One",
		SourceChainID: "42161",
		Amount:        "5.000000",
		Status:        "completed",
	})
	mu.Unlock()

	watcher.PollOnce(ctx, false)
	// Second poll must NOT duplicate notification
	watcher.PollOnce(ctx, false)

	mu.Lock()
	defer mu.Unlock()
	if len(tgMessages) != 1 {
		t.Fatalf("expected exactly 1 Telegram deposit message, got %d: %v", len(tgMessages), tgMessages)
	}
	want := "5 USDC was deposited to your Perps balance"
	if !strings.Contains(tgMessages[0], want) {
		t.Fatalf("expected Telegram message to contain %q, got %q", want, tgMessages[0])
	}
	if !strings.Contains(tgMessages[0], `W2`) || !strings.Contains(tgMessages[0], "Arbitrum") {
		t.Fatalf("expected wallet label W2 and network Arbitrum in %q", tgMessages[0])
	}

	// Verify SSE event delivered
	select {
	case raw := <-sub:
		var ev struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil || ev.Type != "DEPOSIT_COMPLETED" {
			t.Fatalf("expected SSE DEPOSIT_COMPLETED, got raw=%s err=%v", string(raw), err)
		}
	default:
		t.Fatalf("expected SSE DEPOSIT_COMPLETED event on wallet topic")
	}
}
