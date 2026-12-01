package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newTestEngine(t *testing.T) *Engine {
	t.Helper()
	cfg := LoadConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "test.db")
	cfg.AllowPaperTrading = true
	cfg.SettlementMode = "PAPER"
	cfg.SeedDemoLaunches = true
	cfg.DefaultCoreUSDC = 5000
	cfg.DefaultEvmUSDC = 20000
	db, err := OpenDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewEngine(cfg, db, NewLighterClient(cfg), NewEventHub())
}

func TestPerpCycleAndSingleSystemWallet(t *testing.T) {
	eng := newTestEngine(t)
	creator := "0x71C7656EC7ab88b098defB751B7401B5f6d8976F"
	mid := 1

	l, err := eng.CreateLaunch(CreateLaunchInput{
		Mode: "EVM_PERP_BACKED", Name: "BTC Perp", Symbol: "BTC5X",
		CreatorAddress: creator, PerpMarketID: &mid, PerpDirection: "LONG", PerpLeverage: 5,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if l.PerpBacking.Phase != "PREPARING" || l.PerpBacking.CollateralUsdc != 0 {
		t.Fatalf("expected PREPARING with 0 collateral, got %+v", l.PerpBacking)
	}
	if l.PerpBacking.SystemWalletAddress != eng.cfg.SystemWallet {
		t.Fatalf("expected single system wallet %s, got %s", eng.cfg.SystemWallet, l.PerpBacking.SystemWalletAddress)
	}

	// Buy $1000 -> 1% fee = $10 -> 80% = $8 (< $12, still PREPARING)
	_, d1, err := eng.ExecuteTrade(l.ID, TradeRequestInput{TraderAddress: creator, Side: "BUY", Amount: 1000})
	if err != nil {
		t.Fatalf("buy1: %v", err)
	}
	if d1.PerpBacking.Phase != "PREPARING" || d1.PerpBacking.PendingOpenUsdc < 7.99 {
		t.Fatalf("expected PREPARING with $8 pending, got %+v", d1.PerpBacking)
	}

	// Buy $1000 more -> +$8 = $16 >= $12 -> opens Position #1 and starts 24h WARMUP
	_, d2, err := eng.ExecuteTrade(l.ID, TradeRequestInput{TraderAddress: creator, Side: "BUY", Amount: 1000})
	if err != nil {
		t.Fatalf("buy2: %v", err)
	}
	if d2.PerpBacking.Phase != "WARMUP" || d2.PerpBacking.CollateralUsdc < 15.99 {
		t.Fatalf("expected WARMUP with $16 collateral, got %+v", d2.PerpBacking)
	}

	// Buy $2000 during WARMUP -> +$16 >= $15 -> adds to Position #1
	_, d3, err := eng.ExecuteTrade(l.ID, TradeRequestInput{TraderAddress: creator, Side: "BUY", Amount: 2000})
	if err != nil {
		t.Fatalf("buy3: %v", err)
	}
	if d3.PerpBacking.CollateralUsdc < 31.99 {
		t.Fatalf("expected warmup add to $32 collateral, got %.2f", d3.PerpBacking.CollateralUsdc)
	}

	// Fast-forward past warmup & 24h cycle with $7 in nextCyclePool (< $12):
	// Should close Position #1 -> 0%-fee Buyback & Burn -> NOT open new position (rolls $7 over)
	past := time.Now().UnixMilli() - 1000
	d3.PerpBacking.Phase = "ACTIVE"
	d3.PerpBacking.NextCycleAt = &past
	d3.PerpBacking.NextCyclePoolUsdc = 7
	_, _ = eng.db.Exec("UPDATE launches SET perp_backing_json=? WHERE id=?", marshalNullable(d3.PerpBacking), l.ID)

	eng.ProcessCycles()

	d4, _ := eng.GetLaunchDetail(l.ID)
	if d4.PerpBacking.TotalBuybackUsdc <= 0 || d4.PerpBacking.TotalBurnedTokens <= 0 {
		t.Fatalf("expected 0%% buyback & burn, got %+v", d4.PerpBacking)
	}
	if d4.PerpBacking.CollateralUsdc != 0 || d4.PerpBacking.NextCyclePoolUsdc != 7 {
		t.Fatalf("expected $7 pool rollover with 0 collateral, got %+v", d4.PerpBacking)
	}
}

func TestHourlyRewardsFullHourEligibility(t *testing.T) {
	eng := newTestEngine(t)
	holderA := "0x71C7656EC7ab88b098defB751B7401B5f6d8976F"
	holderB := "0x3f5CE5FBFe3E9af3971dD833D26bA9b5C936f0bE"

	l, err := eng.CreateLaunch(CreateLaunchInput{
		Mode: "EVM_CLASSIC_REWARDS", Name: "Gold Yield", Symbol: "GYLD",
		CreatorAddress: holderA, RewardSymbol: "XAUT", RewardVenue: "LIGHTER_EVM",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if l.SpotRewards.SystemWalletAddress != eng.cfg.SystemWallet {
		t.Fatalf("rewards must share single system wallet")
	}

	// Both buy $1500 each -> total 80% fee = $24 >= $15
	_, _, _ = eng.ExecuteTrade(l.ID, TradeRequestInput{TraderAddress: holderA, Side: "BUY", Amount: 1500})
	_, _, _ = eng.ExecuteTrade(l.ID, TradeRequestInput{TraderAddress: holderB, Side: "BUY", Amount: 1500})

	// Only holderA held for >1h; holderB just bought
	now := time.Now().UnixMilli()
	oldHold := now - RewardsCycleMs - 5000
	_, _ = eng.db.Exec("UPDATE holders SET held_since=? WHERE launch_id=? AND address=?", oldHold, l.ID, holderA)

	pastDrop := now - 1000
	l2, _ := eng.getLaunch(l.ID)
	l2.SpotRewards.NextDropAt = &pastDrop
	_, _ = eng.db.Exec("UPDATE launches SET spot_rewards_json=? WHERE id=?", marshalNullable(l2.SpotRewards), l.ID)

	eng.ProcessCycles()

	detail, _ := eng.GetLaunchDetail(l.ID)
	if detail.SpotRewards.TotalDistributedUsdc < 23.9 {
		t.Fatalf("expected full $24 drop, got %.2f", detail.SpotRewards.TotalDistributedUsdc)
	}
	for _, h := range detail.TopHolders {
		if h.Address == holderA && h.ClaimableRewardUsdc < 23.9 {
			t.Fatalf("eligible holderA should get full drop, got %.2f", h.ClaimableRewardUsdc)
		}
		if h.Address == holderB && h.ClaimableRewardUsdc > 0 {
			t.Fatalf("ineligible holderB (<1h) must get 0, got %.2f", h.ClaimableRewardUsdc)
		}
	}
}

func TestTransferFeeRetryNonBlocking(t *testing.T) {
	c := NewLighterClient(LoadConfig())
	attempts := 0
	err := c.ExecuteCoreTransferWithRetry(context.Background(), 1, 2, "", func(fee TransferFeeInfo) error {
		attempts++
		if attempts < 2 {
			return errors.New("transfer fee mismatch")
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("expected retry success on attempt 2, got err=%v attempts=%d", err, attempts)
	}
}
