package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

type PortfolioPosition struct {
	LaunchID             string  `json:"launchId"`
	Symbol               string  `json:"symbol"`
	Name                 string  `json:"name"`
	Mode                 string  `json:"mode"`
	Realm                string  `json:"realm"`
	EvmTokenAddress      string  `json:"evmTokenAddress"`
	Balance              float64 `json:"balance"`
	PriceUsdc            float64 `json:"priceUsdc"`
	MarketCapUsdc        float64 `json:"marketCapUsdc"`
	ValueUsdc            float64 `json:"valueUsdc"`
	AvgEntryPriceUsdc    float64 `json:"avgEntryPriceUsdc"`
	CostBasisUsdc        float64 `json:"costBasisUsdc"`
	BoughtUsdc           float64 `json:"boughtUsdc"`
	SoldUsdc             float64 `json:"soldUsdc"`
	RealizedPnlUsdc      float64 `json:"realizedPnlUsdc"`
	UnrealizedPnlUsdc    float64 `json:"unrealizedPnlUsdc"`
	UnrealizedPnlPct     float64 `json:"unrealizedPnlPct"`
	ClaimableRewardUsdc  float64 `json:"claimableRewardUsdc"`
	ClaimableRewardUnits float64 `json:"claimableRewardUnits"`
	RewardSymbol         string  `json:"rewardSymbol"`
	GradPct              float64 `json:"gradPct"`
	Graduated            bool    `json:"graduated"`
}

type WalletCoreSummary struct {
	TradingUsdc     float64             `json:"tradingUsdc"`
	OnChain         CoreAccountSnapshot `json:"onChain"`
	TotalCoreUsdc   float64             `json:"totalCoreUsdc"`
	CoreTokensValue float64             `json:"coreTokensValue"`
}

type WalletEvmSummary struct {
	TradingUsdc    float64           `json:"tradingUsdc"`
	OnChain        EvmOnChainBalance `json:"onChain"`
	TotalEvmUsdc   float64           `json:"totalEvmUsdc"`
	EvmTokensValue float64           `json:"evmTokensValue"`
}

type WalletOverview struct {
	Address              string              `json:"address"`
	LighterCore          WalletCoreSummary   `json:"lighterCore"`
	LighterEvm           WalletEvmSummary    `json:"lighterEvm"`
	TotalPositionsUsdc   float64             `json:"totalPositionsUsdc"`
	TotalUnrealizedPnl   float64             `json:"totalUnrealizedPnl"`
	TotalRealizedPnl     float64             `json:"totalRealizedPnl"`
	TotalClaimableUsdc   float64             `json:"totalClaimableUsdc"`
	TotalNetWorthUsdc    float64             `json:"totalNetWorthUsdc"`
	OpenOrdersCount      int                 `json:"openOrdersCount"`
	ActiveAlertsCount    int                 `json:"activeAlertsCount"`
	Positions            []PortfolioPosition `json:"positions"`
	UpdatedAt            int64               `json:"updatedAt"`
}

type BridgeTransfer struct {
	ID         string  `json:"id"`
	Address    string  `json:"address"`
	FromRealm  string  `json:"fromRealm"`
	ToRealm    string  `json:"toRealm"`
	AmountUsdc float64 `json:"amountUsdc"`
	TxHash     string  `json:"txHash"`
	CreatedAt  int64   `json:"createdAt"`
}

func realmForLaunchMode(_ string) string {
	return "LIGHTER_EVM"
}

func (e *Engine) EnsureWalletBalanceRow(address string) error {
	if !evmAddrRe.MatchString(address) {
		return errors.New("valid 0x address required")
	}
	low := strings.ToLower(address)
	if _, ok := e.ensuredBalRows.Load(low); ok {
		return nil
	}
	now := time.Now().UnixMilli()
	_, err := e.db.Exec(`INSERT OR IGNORE INTO wallet_balances (address, core_usdc, evm_usdc, faucet_last_at, updated_at)
		VALUES (?, ?, ?, 0, ?)`, low, e.cfg.DefaultCoreUSDC, e.cfg.DefaultEvmUSDC, now)
	if err == nil {
		e.ensuredBalRows.Store(low, struct{}{})
	}
	return err
}

func (e *Engine) GetLedgerBalances(address string) (coreUsdc float64, evmUsdc float64, err error) {
	if err := e.EnsureWalletBalanceRow(address); err != nil {
		return 0, 0, err
	}
	err = e.db.QueryRow(`SELECT core_usdc, evm_usdc FROM wallet_balances WHERE address=? LIMIT 1`,
		strings.ToLower(address)).Scan(&coreUsdc, &evmUsdc)
	return coreUsdc, evmUsdc, err
}

// usableCoreUsdc computes free Lighter Core USDC across Perps collateral and Spot USDC without double-counting.
func (e *Engine) usableCoreUsdc(snap CoreAccountSnapshot) float64 {
	spotUsdc := e.spotAssetBalance(snap, "USDC")
	sum := snap.AvailableUsdc + spotUsdc
	capVal := math.Max(snap.TotalAssetValue, snap.AvailableUsdc)
	if capVal > 0 && sum > capVal {
		return capVal
	}
	return sum
}

// GetLiveRealmBalances returns real on-chain Lighter Core USDC (equity/available) and Lighter EVM wUSDC
// when live mode is active, or SQLite paper balances when AllowPaperTrading is enabled.
func (e *Engine) GetLiveRealmBalances(ctx context.Context, address string) (coreUsdc float64, evmUsdc float64) {
	if e.cfg.AllowPaperTrading {
		c, ev, _ := e.GetLedgerBalances(address)
		return c, ev
	}
	var coreSnap CoreAccountSnapshot
	var evmChain EvmOnChainBalance
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		coreSnap = e.lighter.FetchCoreAccount(ctx, address)
	}()
	go func() {
		defer wg.Done()
		evmChain = e.lighter.FetchEvmOnChainBalances(ctx, address)
	}()
	wg.Wait()
	return math.Max(coreSnap.TotalAssetValue, coreSnap.AvailableUsdc), evmChain.WUsdc
}

func (e *Engine) getLedgerBalancesTx(tx *sql.Tx, address string, now int64) (coreUsdc float64, evmUsdc float64, err error) {
	low := strings.ToLower(address)
	_, err = tx.Exec(`INSERT OR IGNORE INTO wallet_balances (address, core_usdc, evm_usdc, faucet_last_at, updated_at)
		VALUES (?, ?, ?, 0, ?)`, low, e.cfg.DefaultCoreUSDC, e.cfg.DefaultEvmUSDC, now)
	if err != nil {
		return 0, 0, err
	}
	err = tx.QueryRow(`SELECT core_usdc, evm_usdc FROM wallet_balances WHERE address=? LIMIT 1`, low).Scan(&coreUsdc, &evmUsdc)
	return coreUsdc, evmUsdc, err
}

// GetWalletOverview aggregates live Lighter Core + Lighter EVM on-chain readings, unified ledger balances,
// all LightFun token positions with PnL & claimable rewards, and active order/alert counts.
func (e *Engine) GetWalletOverview(ctx context.Context, address string) (*WalletOverview, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
	}
	coreLedger, evmLedger, err := e.GetLedgerBalances(address)
	if err != nil {
		return nil, err
	}

	var coreSnap CoreAccountSnapshot
	var evmChain EvmOnChainBalance
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		coreSnap = e.lighter.FetchCoreAccount(ctx, address)
	}()
	go func() {
		defer wg.Done()
		evmChain = e.lighter.FetchEvmOnChainBalances(ctx, address)
	}()

	positions, totalRealized, err := e.GetWalletPositions(address)
	wg.Wait()
	if err != nil {
		return nil, err
	}

	var evmPosVal, corePosVal, totalUnrealized, totalClaimable float64
	for _, p := range positions {
		if p.Realm == "LIGHTER_CORE" {
			corePosVal += p.ValueUsdc
		} else {
			evmPosVal += p.ValueUsdc
		}
		totalUnrealized += p.UnrealizedPnlUsdc
		totalClaimable += p.ClaimableRewardUsdc
	}

	var onChainCorePosVal, onChainUnrealized float64
	for _, op := range coreSnap.Positions {
		margin := op.AllocatedMargin
		if margin <= 0 && op.Leverage > 0 {
			margin = op.PositionValueUsd / op.Leverage
		}
		if margin <= 0 {
			margin = op.PositionValueUsd
		}
		onChainCorePosVal += margin
		onChainUnrealized += op.UnrealizedPnlUsd
	}
	for _, a := range coreSnap.SpotAssets {
		if strings.EqualFold(a.Symbol, "USDC") || a.Balance <= 1e-8 {
			continue
		}
		if sm := e.lighter.FindSpotByBase(a.Symbol); sm != nil && sm.LastTradePrice > 0 {
			onChainCorePosVal += a.Balance * sm.LastTradePrice
		}
	}

	var openOrders, activeAlerts int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM limit_orders WHERE LOWER(trader_address)=LOWER(?) AND status='OPEN'`, address).Scan(&openOrders)
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM price_alerts pa
		JOIN tg_wallets tw ON tw.telegram_id = pa.telegram_id
		WHERE LOWER(tw.address)=LOWER(?) AND pa.active=1`, address).Scan(&activeAlerts)

	coreTrading := e.usableCoreUsdc(coreSnap)
	totalCoreUsdc := math.Max(coreSnap.TotalAssetValue, coreTrading)
	evmTrading := evmChain.WUsdc
	totalEvmUsdc := evmChain.WUsdc
	if e.cfg.AllowPaperTrading {
		coreTrading = coreLedger
		totalCoreUsdc = coreLedger + coreSnap.TotalAssetValue
		evmTrading = evmLedger
		totalEvmUsdc = evmLedger + evmChain.WUsdc
	}
	totalPositions := evmPosVal + corePosVal + onChainCorePosVal
	totalUnrealized += onChainUnrealized

	return &WalletOverview{
		Address: toEIP55Address(address),
		LighterCore: WalletCoreSummary{
			TradingUsdc:     coreTrading,
			OnChain:         coreSnap,
			TotalCoreUsdc:   totalCoreUsdc,
			CoreTokensValue: corePosVal,
		},
		LighterEvm: WalletEvmSummary{
			TradingUsdc:    evmTrading,
			OnChain:        evmChain,
			TotalEvmUsdc:   totalEvmUsdc,
			EvmTokensValue: evmPosVal,
		},
		TotalPositionsUsdc: totalPositions,
		TotalUnrealizedPnl: totalUnrealized,
		TotalRealizedPnl:   totalRealized,
		TotalClaimableUsdc: totalClaimable,
		TotalNetWorthUsdc:  totalCoreUsdc + totalEvmUsdc + evmPosVal + corePosVal + totalClaimable,
		OpenOrdersCount:    openOrders,
		ActiveAlertsCount:  activeAlerts,
		Positions:          positions,
		UpdatedAt:          time.Now().UnixMilli(),
	}, nil
}

func (e *Engine) GetWalletPositions(address string) ([]PortfolioPosition, float64, error) {
	rows, err := e.db.Query(`
		SELECT h.launch_id, h.balance, h.reward_debt_usdc, h.unclaimed_reward_usdc
		FROM holders h
		WHERE LOWER(h.address) = LOWER(?) AND (h.balance > 1e-6 OR h.unclaimed_reward_usdc > 1e-6)
	`, address)
	if err != nil {
		return nil, 0, err
	}
	type hRow struct {
		launchID  string
		bal       float64
		debt      float64
		unclaimed float64
	}
	var hList []hRow
	for rows.Next() {
		var r hRow
		if rows.Scan(&r.launchID, &r.bal, &r.debt, &r.unclaimed) == nil {
			hList = append(hList, r)
		}
	}
	_ = rows.Close()

	// Aggregate trade stats across all launches for this wallet
	type trStat struct {
		boughtUsdc float64
		soldUsdc   float64
		boughtTok  float64
		soldTok    float64
	}
	stats := make(map[string]trStat)
	if tRows, err := e.db.Query(`
		SELECT launch_id,
		       SUM(CASE WHEN side='BUY' THEN usdc_amount ELSE 0 END),
		       SUM(CASE WHEN side='SELL' THEN usdc_amount ELSE 0 END),
		       SUM(CASE WHEN side='BUY' THEN token_amount ELSE 0 END),
		       SUM(CASE WHEN side='SELL' THEN token_amount ELSE 0 END)
		FROM trades
		WHERE LOWER(trader_address) = LOWER(?)
		GROUP BY launch_id
	`, address); err == nil {
		for tRows.Next() {
			var lid string
			var st trStat
			if tRows.Scan(&lid, &st.boughtUsdc, &st.soldUsdc, &st.boughtTok, &st.soldTok) == nil {
				stats[lid] = st
			}
		}
		_ = tRows.Close()
	}

	seen := make(map[string]bool)
	positions := make([]PortfolioPosition, 0, len(hList))
	totalRealized := 0.0

	for _, h := range hList {
		seen[h.launchID] = true
		l, err := e.getLaunch(h.launchID)
		if err != nil || l == nil {
			continue
		}
		acc := 0.0
		rewSym := "USDC"
		rewPrice := 1.0
		if l.SpotRewards != nil && l.SpotRewards.Enabled {
			acc = l.SpotRewards.AccRewardPerToken
			rewSym = l.SpotRewards.RewardSymbol
			rewPrice = e.rewardSpotPrice(l.SpotRewards)
		}
		claimable := h.unclaimed + math.Max(0, h.bal*acc-h.debt)
		valUsdc := h.bal * l.PriceUsdc

		st := stats[h.launchID]
		var avgEntry, soldCost, heldCost, realized, unrealized, pnlPct float64
		if st.boughtTok > 0 {
			avgEntry = st.boughtUsdc / st.boughtTok
		}
		if h.bal <= 1e-9 {
			soldCost = st.boughtUsdc
		} else if st.boughtTok > 0 && st.soldTok > 0 {
			soldCost = math.Min(st.boughtUsdc, st.soldTok*avgEntry)
		}
		heldCost = math.Max(0, st.boughtUsdc-soldCost)
		realized = st.soldUsdc - soldCost
		if h.bal > 1e-9 {
			unrealized = valUsdc - heldCost
			if heldCost > 1e-6 {
				pnlPct = (unrealized / heldCost) * 100
			}
		}
		totalRealized += realized

		gradPct := math.Min(100, (l.RealUsdcReserve/math.Max(1, l.GraduationTargetUsdc))*100)
		positions = append(positions, PortfolioPosition{
			LaunchID:             l.ID,
			Symbol:               l.Symbol,
			Name:                 l.Name,
			Mode:                 l.Mode,
			Realm:                realmForLaunchMode(l.Mode),
			EvmTokenAddress:      l.EvmTokenAddress,
			Balance:              h.bal,
			PriceUsdc:            l.PriceUsdc,
			MarketCapUsdc:        l.MarketCapUsdc,
			ValueUsdc:            valUsdc,
			AvgEntryPriceUsdc:    avgEntry,
			CostBasisUsdc:        heldCost,
			BoughtUsdc:           st.boughtUsdc,
			SoldUsdc:             st.soldUsdc,
			RealizedPnlUsdc:      realized,
			UnrealizedPnlUsdc:    unrealized,
			UnrealizedPnlPct:     pnlPct,
			ClaimableRewardUsdc:  claimable,
			ClaimableRewardUnits: claimable / math.Max(1e-12, rewPrice),
			RewardSymbol:         rewSym,
			GradPct:              gradPct,
			Graduated:            l.Graduated || gradPct >= 100,
		})
	}

	// Include fully closed positions in totalRealized
	for lid, st := range stats {
		if !seen[lid] {
			totalRealized += st.soldUsdc - st.boughtUsdc
		}
	}

	sort.Slice(positions, func(i, j int) bool {
		return positions[i].ValueUsdc > positions[j].ValueUsdc
	})
	return positions, totalRealized, nil
}

func (e *Engine) GetPositionForLaunch(address, launchID string) (*PortfolioPosition, error) {
	list, _, err := e.GetWalletPositions(address)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].LaunchID == launchID {
			return &list[i], nil
		}
	}
	return nil, nil
}

// BridgeUSDC transfers USDC instantaneously between Lighter Core and Lighter EVM balances.
func (e *Engine) BridgeUSDC(address, fromRealm, toRealm string, amount float64) (*BridgeTransfer, error) {
	return e.BridgeUSDCForUser(0, address, fromRealm, toRealm, amount)
}

func (e *Engine) BridgeUSDCForUser(callerTgID int64, address, fromRealm, toRealm string, amount float64) (*BridgeTransfer, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
	}
	fromRealm = strings.ToUpper(strings.TrimSpace(fromRealm))
	toRealm = strings.ToUpper(strings.TrimSpace(toRealm))
	if (fromRealm != "LIGHTER_CORE" && fromRealm != "LIGHTER_EVM") ||
		(toRealm != "LIGHTER_CORE" && toRealm != "LIGHTER_EVM") ||
		fromRealm == toRealm {
		return nil, errors.New("invalid bridge direction: use LIGHTER_CORE <-> LIGHTER_EVM")
	}
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return nil, errors.New("positive amount required")
	}

	if !e.cfg.AllowPaperTrading {
		if fromRealm == "LIGHTER_CORE" {
			return nil, errors.New("Lighter Core Mainnet -> Lighter EVM Devnet bridge is not live on-chain yet — use Deposit (Cross-Chain) or Perps <-> Spot")
		}
		txHash, err := e.SendEvmInteropToCoreForUser(context.Background(), callerTgID, address, amount)
		if err != nil {
			return nil, err
		}
		now := time.Now().UnixMilli()
		bt := &BridgeTransfer{
			ID:         uid("brg"),
			Address:    toEIP55Address(address),
			FromRealm:  fromRealm,
			ToRealm:    toRealm,
			AmountUsdc: amount,
			TxHash:     txHash,
			CreatedAt:  now,
		}
		_, _ = e.db.Exec(`INSERT INTO bridge_transfers (id, address, from_realm, to_realm, amount_usdc, tx_hash, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, bt.ID, bt.Address, bt.FromRealm, bt.ToRealm, bt.AmountUsdc, bt.TxHash, bt.CreatedAt)
		e.hub.Publish("BRIDGE_COMPLETED", bt)
		e.hub.PublishTopic("wallet:"+strings.ToLower(address), "WALLET_UPDATE", map[string]any{
			"address": bt.Address,
		})
		return bt, nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now().UnixMilli()
	tx, err := e.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	coreBal, evmBal, err := e.getLedgerBalancesTx(tx, address, now)
	if err != nil {
		return nil, err
	}

	if fromRealm == "LIGHTER_CORE" {
		if amount > coreBal+1e-6 {
			return nil, fmt.Errorf("insufficient Lighter Core USDC (available $%.2f)", coreBal)
		}
		coreBal = math.Max(0, coreBal-amount)
		evmBal += amount
	} else {
		if amount > evmBal+1e-6 {
			return nil, fmt.Errorf("insufficient Lighter EVM USDC (available $%.2f)", evmBal)
		}
		evmBal = math.Max(0, evmBal-amount)
		coreBal += amount
	}

	if _, err := tx.Exec(`UPDATE wallet_balances SET core_usdc=?, evm_usdc=?, updated_at=? WHERE address=?`,
		coreBal, evmBal, now, strings.ToLower(address)); err != nil {
		return nil, err
	}

	bt := &BridgeTransfer{
		ID:         uid("brg"),
		Address:    toEIP55Address(address),
		FromRealm:  fromRealm,
		ToRealm:    toRealm,
		AmountUsdc: amount,
		TxHash:     DeriveTxHash(fmt.Sprintf("bridge:%s:%s:%s:%.4f", address, fromRealm, toRealm, amount)),
		CreatedAt:  now,
	}
	if _, err := tx.Exec(`INSERT INTO bridge_transfers (id, address, from_realm, to_realm, amount_usdc, tx_hash, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, bt.ID, bt.Address, bt.FromRealm, bt.ToRealm, bt.AmountUsdc, bt.TxHash, bt.CreatedAt); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	e.hub.Publish("BRIDGE_COMPLETED", bt)
	e.hub.PublishTopic("wallet:"+strings.ToLower(address), "WALLET_UPDATE", map[string]any{
		"address":  bt.Address,
		"coreUsdc": coreBal,
		"evmUsdc":  evmBal,
	})
	return bt, nil
}

// WithdrawUSDC transfers USDC from one wallet to another 0x address in the chosen realm.
func (e *Engine) WithdrawUSDC(fromAddr, toAddr, realm string, amount float64) (string, error) {
	if !evmAddrRe.MatchString(fromAddr) || !evmAddrRe.MatchString(toAddr) {
		return "", errors.New("valid 0x sender and recipient addresses required")
	}
	if strings.EqualFold(fromAddr, toAddr) {
		return "", errors.New("cannot transfer to self")
	}
	realm = strings.ToUpper(strings.TrimSpace(realm))
	if realm != "LIGHTER_CORE" && realm != "LIGHTER_EVM" {
		realm = "LIGHTER_EVM"
	}
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return "", errors.New("positive amount required")
	}
	if !e.cfg.AllowPaperTrading {
		return "", errors.New("internal simulated transfer is disabled — use Bridge -> Withdraw L1 for real Lighter Core withdrawals")
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now().UnixMilli()
	tx, err := e.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	fromCore, fromEvm, err := e.getLedgerBalancesTx(tx, fromAddr, now)
	if err != nil {
		return "", err
	}
	toCore, toEvm, err := e.getLedgerBalancesTx(tx, toAddr, now)
	if err != nil {
		return "", err
	}

	if realm == "LIGHTER_CORE" {
		if amount > fromCore+1e-6 {
			return "", fmt.Errorf("insufficient Lighter Core USDC (available $%.2f)", fromCore)
		}
		fromCore = math.Max(0, fromCore-amount)
		toCore += amount
	} else {
		if amount > fromEvm+1e-6 {
			return "", fmt.Errorf("insufficient Lighter EVM USDC (available $%.2f)", fromEvm)
		}
		fromEvm = math.Max(0, fromEvm-amount)
		toEvm += amount
	}

	if _, err := tx.Exec(`UPDATE wallet_balances SET core_usdc=?, evm_usdc=?, updated_at=? WHERE address=?`,
		fromCore, fromEvm, now, strings.ToLower(fromAddr)); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE wallet_balances SET core_usdc=?, evm_usdc=?, updated_at=? WHERE address=?`,
		toCore, toEvm, now, strings.ToLower(toAddr)); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return DeriveTxHash(fmt.Sprintf("withdraw:%s:%s:%s:%.4f", fromAddr, toAddr, realm, amount)), nil
}

// FaucetTopUp credits simulated Devnet USDC only when AllowPaperTrading is explicitly enabled.
func (e *Engine) FaucetTopUp(address string) (addedEvm float64, addedCore float64, err error) {
	if !evmAddrRe.MatchString(address) {
		return 0, 0, errors.New("valid 0x address required")
	}
	if !e.cfg.AllowPaperTrading {
		return 0, 0, errors.New("simulated faucet is disabled — deposit real USDC via Bridge -> Deposit or use the official Lighter EVM Devnet faucet")
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now().UnixMilli()
	tx, err := e.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	low := strings.ToLower(address)
	coreBal, evmBal, err := e.getLedgerBalancesTx(tx, address, now)
	if err != nil {
		return 0, 0, err
	}
	var lastAt int64
	_ = tx.QueryRow(`SELECT faucet_last_at FROM wallet_balances WHERE address=?`, low).Scan(&lastAt)
	const cooldownMs = int64(60_000)
	if lastAt > 0 && now-lastAt < cooldownMs {
		rem := (cooldownMs - (now - lastAt)) / 1000
		if rem < 1 {
			rem = 1
		}
		return 0, 0, fmt.Errorf("faucet cooldown active — retry in %ds", rem)
	}

	addedEvm = 5000
	addedCore = 2500
	if _, err := tx.Exec(`UPDATE wallet_balances SET core_usdc=?, evm_usdc=?, faucet_last_at=?, updated_at=? WHERE address=?`,
		coreBal+addedCore, evmBal+addedEvm, now, now, low); err != nil {
		return 0, 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return addedEvm, addedCore, nil
}

// ResolveLaunchExact finds a launch ONLY by exact ID, 0x token/curve address, or exact symbol match
// (never prefix/fuzzy matching so core tickers like "BTC" or "ETH" are not hijacked by "BTC5X").
func (e *Engine) ResolveLaunchExact(query string) (*LaunchDetail, error) {
	q := strings.TrimSpace(query)
	q = strings.TrimPrefix(q, "$")
	q = strings.TrimPrefix(q, "/")
	if q == "" {
		return nil, nil
	}
	var id string
	err := e.db.QueryRow(`
		SELECT id FROM launches
		WHERE LOWER(id) = LOWER(?)
		   OR LOWER(evm_token_address) = LOWER(?)
		   OR LOWER(curve_contract_address) = LOWER(?)
		   OR LOWER(symbol) = LOWER(?)
		LIMIT 1
	`, q, q, q, q).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return e.GetLaunchDetail(id)
}

// ResolveLaunch finds a launch by ID, 0x token/curve address, or exact/prefix symbol.
func (e *Engine) ResolveLaunch(query string) (*LaunchDetail, error) {
	q := strings.TrimSpace(query)
	q = strings.TrimPrefix(q, "$")
	q = strings.TrimPrefix(q, "/")
	if q == "" {
		return nil, nil
	}

	var id string
	err := e.db.QueryRow(`
		SELECT id FROM launches
		WHERE LOWER(id) = LOWER(?)
		   OR LOWER(evm_token_address) = LOWER(?)
		   OR LOWER(curve_contract_address) = LOWER(?)
		   OR LOWER(symbol) = LOWER(?)
		LIMIT 1
	`, q, q, q, q).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		// Try fuzzy prefix match on symbol or name or partial 0x address
		like := strings.ToLower(q) + "%"
		err = e.db.QueryRow(`
			SELECT id FROM launches
			WHERE LOWER(symbol) LIKE ?
			   OR LOWER(name) LIKE ?
			   OR LOWER(evm_token_address) LIKE ?
			ORDER BY market_cap_usdc DESC
			LIMIT 1
		`, like, like, like).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return e.GetLaunchDetail(id)
}
