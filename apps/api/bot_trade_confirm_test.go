package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestTradeConfirmationsAndWalletScopedBuckets(t *testing.T) {
	if got, want := formatPerpOpenConfirm(5, "BTC", 5, "LONG", 35546.6), "You've opened $5 BTC 5x LONG at $35546.6"; got != want {
		t.Fatalf("perp open confirm mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	if got, want := formatPerpCloseConfirm(100, "BTC", 5, "LONG", 35546.6, 523.4, 100.2), "You've closed 100% BTC 5x LONG at $35546.6\nPNL: $523.4 (100.2%)"; got != want {
		t.Fatalf("perp close positive mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	if got, want := formatPerpCloseConfirm(50, "ETH", 10, "SHORT", 1422.8, -12.4, -15.2), "You've closed 50% ETH 10x SHORT at $1422.8\nPNL: -$12.4 (-15.2%)"; got != want {
		t.Fatalf("perp close negative mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	if got, want := formatSpotOrLaunchTradeConfirm("BUY", "LIT/USDC", 34.5), "You've bought LIT for $34.5"; got != want {
		t.Fatalf("spot buy confirm mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	if got, want := formatSpotOrLaunchTradeConfirm("SELL", "LIT", 34.5), "You've sold LIT for $34.5"; got != want {
		t.Fatalf("spot sell confirm mismatch:\ngot:  %q\nwant: %q", got, want)
	}

	cfg := LoadConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "wallet_buckets.db")
	cfg.AllowPaperTrading = true
	db, err := OpenDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	hub := NewEventHub()
	lighter := NewLighterClient(cfg)
	eng := NewEngine(cfg, db, lighter, hub)
	bot := NewBot(cfg, eng, lighter, hub)
	ctx := context.Background()

	u, w1, err := eng.EnsureTgUser(777, "tester", "Test")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	w2, err := eng.CreateTgWallet(u.TelegramID, "")
	if err != nil {
		t.Fatalf("create w2: %v", err)
	}

	// Render wallet manage for W2 -> Spot, Perps, EVM, LightFun must be clickable links to W2's buckets
	wmTxt, _ := bot.renderWalletManage(ctx, u, w2, "")
	for _, want := range []string{
		linkBtnHTML("Spot", "wb:S:"+w2.ID+":0"),
		linkBtnHTML("Perps", "wb:P:"+w2.ID+":0"),
		linkBtnHTML("EVM", "wb:E:"+w2.ID+":0"),
		linkBtnHTML("LightFun", "wb:L:"+w2.ID+":0"),
	} {
		if !strings.Contains(wmTxt, want) {
			t.Fatalf("W2 wallet manage missing clickable bucket %q:\n%s", want, wmTxt)
		}
	}

	// Verify each wallet-scoped bucket filters strictly to W2 and returns Back -> wm:<w2.ID>
	for _, tc := range []struct {
		code  string
		title string
	}{
		{"S", `Spot · "` + w2.Label + `"`},
		{"P", `Perps · "` + w2.Label + `"`},
		{"E", `LighterEVM · "` + w2.Label + `"`},
		{"L", `LightFun · "` + w2.Label + `"`},
	} {
		body, kb := bot.renderWalletBucketView(ctx, u, w1, tc.code, w2, 0)
		if !strings.Contains(body, tc.title) {
			t.Fatalf("bucket %s missing title %q:\n%s", tc.code, tc.title, body)
		}
		if strings.Contains(body, shortAddress(w1.Address)) {
			t.Fatalf("bucket %s leaked W1 address %s into W2 view:\n%s", tc.code, shortAddress(w1.Address), body)
		}
		if !strings.Contains(body, shortAddress(w2.Address)) {
			t.Fatalf("bucket %s missing W2 address %s:\n%s", tc.code, shortAddress(w2.Address), body)
		}
		lastRow := kb[len(kb)-1]
		if len(lastRow) < 3 || lastRow[0].CallbackData != "wm:"+w2.ID || lastRow[1].CallbackData != "wb:"+tc.code+":"+w2.ID+":0" {
			t.Fatalf("bucket %s unexpected footer buttons: %+v", tc.code, lastRow)
		}
	}
}
