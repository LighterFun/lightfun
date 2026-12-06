package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

type eventSub struct {
	ch     chan []byte
	topics map[string]struct{} // empty = wildcard (all launch/global events)
}

type EventHub struct {
	mu   sync.RWMutex
	subs map[chan []byte]*eventSub
}

func NewEventHub() *EventHub {
	return &EventHub{subs: make(map[chan []byte]*eventSub)}
}

// Subscribe opens a topic-filtered event channel. Passing no topics subscribes to
// default global launchpad events (backwards-compatible). Passing "*" receives everything.
func (h *EventHub) Subscribe(topics ...string) chan []byte {
	ch := make(chan []byte, 64)
	var set map[string]struct{}
	if len(topics) > 0 {
		set = make(map[string]struct{}, len(topics))
		for _, t := range topics {
			t = strings.TrimSpace(strings.ToLower(t))
			if t != "" {
				set[t] = struct{}{}
			}
		}
	}
	h.mu.Lock()
	h.subs[ch] = &eventSub{ch: ch, topics: set}
	h.mu.Unlock()
	return ch
}

func (h *EventHub) Unsubscribe(ch chan []byte) {
	h.mu.Lock()
	delete(h.subs, ch)
	close(ch)
	h.mu.Unlock()
}

// Publish broadcasts a global launchpad event (delivered to default subscribers and "launches" / "*").
func (h *EventHub) Publish(evType string, payload any) {
	h.PublishTopic("launches", evType, payload)
}

// PublishTopic delivers an event only to subscribers interested in the given topic (or "*").
// Default wildcard subscribers (len(topics)==0) also receive "launches" and "wallet:*" events.
func (h *EventHub) PublishTopic(topic, evType string, payload any) {
	topicNorm := strings.TrimSpace(strings.ToLower(topic))
	data, err := json.Marshal(map[string]any{
		"type":    evType,
		"topic":   topicNorm,
		"payload": payload,
		"ts":      time.Now().UnixMilli(),
	})
	if err != nil {
		return
	}
	isDefaultGlobal := topicNorm == "launches" || strings.HasPrefix(topicNorm, "wallet:")
	h.mu.RLock()
	for _, sub := range h.subs {
		if !subMatches(sub.topics, topicNorm, isDefaultGlobal) {
			continue
		}
		select {
		case sub.ch <- data:
		default:
		}
	}
	h.mu.RUnlock()
}

func subMatches(topics map[string]struct{}, topic string, isDefaultGlobal bool) bool {
	if len(topics) == 0 {
		return isDefaultGlobal
	}
	if _, all := topics["*"]; all {
		return true
	}
	if _, exact := topics[topic]; exact {
		return true
	}
	return false
}

const launchSelectCols = `id, mode, name, symbol, description, image_url, website, twitter,
	creator_address, evm_token_address, curve_contract_address, chain_id,
	master_account_index, subaccount_index, core_master_address, settlement_mode, vault_id,
	migration_status, evm_pool_address, evm_migration_tx, evm_migrated_at, evm_migration_error,
	total_supply, circulating_supply, virtual_usdc_reserve, virtual_token_reserve,
	real_usdc_reserve, graduation_target_usdc, graduated, price_usdc, market_cap_usdc,
	volume_24h_usdc, trades_count, holders_count, fee_split_json,
	perp_backing_json, spot_rewards_json, created_at, updated_at`

type coreNonceState struct {
	nextNonce int64
	updatedAt time.Time
}

type coreAppliedLevState struct {
	imf        uint16
	marginMode uint8
	updatedAt  time.Time
}

type Engine struct {
	cfg        Config
	db         *sql.DB
	lighter    *LighterClient
	hub        *EventHub
	keyring    *UserVaultKeyring
	vaults     *VaultPoolManager
	settlement SettlementAdapter
	webIntents *webIntentStore
	webAuth    *webAuthIntentStore
	webLaunch  *webLaunchIntentStore
	webRoute   *webRouteIntentStore
	deposits   *DepositWatcher

	mu                 sync.Mutex
	launchLocks        sync.Map // map[string]*sync.Mutex for non-blocking per-token trade serialization
	ensuredBalRows     sync.Map // map[string]struct{} avoids redundant SQLite INSERT OR IGNORE write locks
	integratorApproved sync.Map // map[string]bool ("acctIdx:integratorIdx") caches L2 zero-fee ApproveIntegrator

	coreExecMu  sync.Mutex
	coreNonces  map[string]coreNonceState
	appliedLevs map[string]coreAppliedLevState
}

func NewEngine(cfg Config, db *sql.DB, lighter *LighterClient, hub *EventHub) *Engine {
	e := &Engine{
		cfg:         cfg,
		db:          db,
		lighter:     lighter,
		hub:         hub,
		keyring:     NewUserVaultKeyring(),
		vaults:      NewVaultPoolManager(cfg, db, lighter),
		webIntents:  newWebIntentStore(),
		webAuth:     newWebAuthIntentStore(),
		webLaunch:   newWebLaunchIntentStore(),
		webRoute:    newWebRouteIntentStore(),
		coreNonces:  make(map[string]coreNonceState),
		appliedLevs: make(map[string]coreAppliedLevState),
	}
	if cfg.AllowPaperTrading || strings.EqualFold(cfg.SettlementMode, "PAPER_SIM") {
		e.settlement = PaperSettlementAdapter{}
	} else {
		e.settlement = &CoreDirectSettlementAdapter{eng: e}
	}
	return e
}

func (e *Engine) AttachDepositWatcher(w *DepositWatcher) {
	if e != nil {
		e.deposits = w
	}
}

func (e *Engine) WatchDeposit(ctx context.Context, address string, tgID int64, walletLabel, destBalance, intentAddr string) {
	if e != nil && e.deposits != nil {
		e.deposits.RegisterWatch(ctx, address, tgID, walletLabel, destBalance, intentAddr)
	}
}

func (e *Engine) lockLaunch(launchID string) func() {
	v, _ := e.launchLocks.LoadOrStore(launchID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (e *Engine) populateLaunchExplorerURLs(l *LaunchToken) {
	if l == nil || e.vaults == nil {
		return
	}
	if l.MasterAccountIndex > 0 {
		l.VaultExplorerURL = e.vaults.ExplorerAccountURL(l.MasterAccountIndex)
	}
	if l.SubaccountIndex > 0 {
		l.StrategyExplorerURL = e.vaults.ExplorerAccountURL(l.SubaccountIndex)
	}
}

func (e *Engine) liveMark(l *LaunchToken) float64 {
	if l.PerpBacking == nil {
		return 0
	}
	if m := e.lighter.FindPerpByID(l.PerpBacking.MarketID); m != nil && m.MarkPrice > 0 {
		return m.MarkPrice
	}
	if m := e.lighter.FindPerpBySymbol(l.PerpBacking.Symbol); m != nil && m.MarkPrice > 0 {
		return m.MarkPrice
	}
	return l.PerpBacking.EntryPrice
}

func (e *Engine) rewardSpotPrice(r *SpotRewardsConfig) float64 {
	if r == nil || !r.Enabled || strings.EqualFold(r.RewardSymbol, "USDC") {
		return 1
	}
	if r.MarketID != nil {
		if m := e.lighter.FindSpotByID(*r.MarketID); m != nil && m.LastTradePrice > 0 {
			return m.LastTradePrice
		}
	}
	if m := e.lighter.FindSpotByBase(r.RewardSymbol); m != nil && m.LastTradePrice > 0 {
		return m.LastTradePrice
	}
	return 1
}

func (e *Engine) ListLaunches(mode, search, sortBy string) ([]LaunchListItem, error) {
	var conds []string
	var args []any

	if validModes[mode] {
		conds = append(conds, "mode = ?")
		args = append(args, mode)
	} else {
		conds = append(conds, "mode IN ('EVM_PERP_BACKED', 'EVM_CLASSIC_REWARDS')")
	}
	if s := strings.TrimSpace(strings.ToLower(search)); s != "" {
		q := "%" + s + "%"
		conds = append(conds, "(LOWER(name) LIKE ? OR LOWER(symbol) LIKE ? OR LOWER(description) LIKE ?)")
		args = append(args, q, q, q)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	order := "ORDER BY created_at DESC"
	switch sortBy {
	case "mcap":
		order = "ORDER BY market_cap_usdc DESC"
	case "volume":
		order = "ORDER BY volume_24h_usdc DESC"
	}

	rows, err := e.db.Query("SELECT "+launchSelectCols+" FROM launches "+where+" "+order+" LIMIT 100", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]LaunchListItem, 0, 32)
	for rows.Next() {
		l, err := scanLaunch(rows)
		if err != nil {
			return nil, err
		}
		e.populateLaunchExplorerURLs(&l)
		out = append(out, LaunchListItem{
			LaunchToken:       l,
			LivePerpTelemetry: ComputeLivePerp(l.PerpBacking, e.liveMark(&l)),
		})
	}
	return out, nil
}

func (e *Engine) getLaunch(id string) (*LaunchToken, error) {
	row := e.db.QueryRow("SELECT "+launchSelectCols+" FROM launches WHERE id = ? LIMIT 1", id)
	l, err := scanLaunch(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.populateLaunchExplorerURLs(&l)
	return &l, nil
}

func (e *Engine) GetLaunchDetail(id string) (*LaunchDetail, error) {
	l, err := e.getLaunch(id)
	if err != nil || l == nil {
		return nil, err
	}

	trades := make([]LaunchTrade, 0, 32)
	if rows, err := e.db.Query("SELECT * FROM trades WHERE launch_id = ? ORDER BY created_at DESC LIMIT 80", id); err == nil {
		for rows.Next() {
			var t LaunchTrade
			if rows.Scan(&t.ID, &t.LaunchID, &t.TraderAddress, &t.Side, &t.UsdcAmount, &t.TokenAmount,
				&t.PriceUsdc, &t.FeeTotalUsdc, &t.FeeBackingOrRewardsUsdc, &t.FeeCreatorUsdc,
				&t.FeeProtocolUsdc, &t.TxHash, &t.InteropStatus, &t.CreatedAt) == nil {
				t.ExplorerURL = e.vaults.ExplorerTxURL(t.TxHash)
				trades = append(trades, t)
			}
		}
		_ = rows.Close()
	}

	rewardPrice := e.rewardSpotPrice(l.SpotRewards)
	accPerTok := 0.0
	if l.SpotRewards != nil {
		accPerTok = l.SpotRewards.AccRewardPerToken
	}

	holders := make([]TokenHolder, 0, 32)
	if rows, err := e.db.Query(
		"SELECT address, balance, reward_debt_usdc, unclaimed_reward_usdc, total_claimed_usdc, held_since FROM holders WHERE launch_id = ? AND balance > 0 AND LOWER(address) != ? ORDER BY balance DESC LIMIT 50",
		id, strings.ToLower(BurnAddress),
	); err == nil {
		for rows.Next() {
			var addr string
			var bal, debt, unclaimed, claimed float64
			var heldSince int64
			if rows.Scan(&addr, &bal, &debt, &unclaimed, &claimed, &heldSince) == nil {
				claimable := unclaimed + math.Max(0, bal*accPerTok-debt)
				share := 0.0
				if l.CirculatingSupply > 0 {
					share = (bal / l.CirculatingSupply) * 100
				}
				holders = append(holders, TokenHolder{
					Address:              addr,
					Balance:              bal,
					SharePct:             share,
					ClaimableRewardUsdc:  claimable,
					ClaimableRewardUnits: claimable / math.Max(1e-12, rewardPrice),
					TotalClaimedUsdc:     claimed,
					HeldSince:            heldSince,
				})
			}
		}
		_ = rows.Close()
	}

	points := make([]PricePoint, 0, 64)
	if rows, err := e.db.Query("SELECT ts, price_usdc, volume_usdc FROM price_points WHERE launch_id = ? ORDER BY ts ASC LIMIT 200", id); err == nil {
		for rows.Next() {
			var pt PricePoint
			if rows.Scan(&pt.Ts, &pt.PriceUsdc, &pt.VolumeUsdc) == nil {
				points = append(points, pt)
			}
		}
		_ = rows.Close()
	}

	topTraders := make([]TopTrader, 0, 16)
	if rows, err := e.db.Query(`
		SELECT t.trader_address, COUNT(*),
		       SUM(CASE WHEN t.side = 'BUY' THEN t.usdc_amount ELSE 0 END),
		       SUM(CASE WHEN t.side = 'SELL' THEN t.usdc_amount ELSE 0 END),
		       SUM(CASE WHEN t.side = 'BUY' THEN t.token_amount ELSE 0 END),
		       SUM(CASE WHEN t.side = 'SELL' THEN t.token_amount ELSE 0 END),
		       SUM(t.usdc_amount), COALESCE(h.balance, 0)
		FROM trades t
		LEFT JOIN holders h ON h.launch_id = t.launch_id AND h.address = t.trader_address
		WHERE t.launch_id = ?
		GROUP BY t.trader_address
		ORDER BY SUM(t.usdc_amount) DESC LIMIT 30`, id); err == nil {
		for rows.Next() {
			var tr TopTrader
			var boughtTokens, soldTokens float64
			if rows.Scan(&tr.Address, &tr.TradesCount, &tr.BoughtUsdc, &tr.SoldUsdc, &boughtTokens, &soldTokens, &tr.TotalVolumeUsdc, &tr.CurrentBalance) == nil {
				var soldCostBasis float64
				if tr.CurrentBalance <= 1e-9 {
					soldCostBasis = tr.BoughtUsdc
				} else if boughtTokens > 0 && soldTokens > 0 {
					avgCost := tr.BoughtUsdc / boughtTokens
					soldCostBasis = math.Min(tr.BoughtUsdc, soldTokens*avgCost)
				}
				heldCostBasis := math.Max(0, tr.BoughtUsdc-soldCostBasis)
				tr.RealizedPnlUsdc = tr.SoldUsdc - soldCostBasis
				if tr.CurrentBalance <= 1e-9 {
					tr.UnrealizedPnlUsdc = 0
				} else {
					tr.UnrealizedPnlUsdc = tr.CurrentBalance*l.PriceUsdc - heldCostBasis
				}
				tr.EstPnlUsdc = tr.RealizedPnlUsdc + tr.UnrealizedPnlUsdc
				topTraders = append(topTraders, tr)
			}
		}
		_ = rows.Close()
	}

	return &LaunchDetail{
		LaunchToken:       *l,
		LivePerpTelemetry: ComputeLivePerp(l.PerpBacking, e.liveMark(l)),
		RecentTrades:      trades,
		TopHolders:        holders,
		TopTraders:        topTraders,
		PriceSeries:       points,
	}, nil
}

func (e *Engine) CreateLaunch(in CreateLaunchInput) (*LaunchDetail, error) {
	if !validModes[in.Mode] {
		return nil, errors.New("invalid launch mode")
	}
	settlementMode := e.settlement.Mode()
	in.Name = strings.TrimSpace(in.Name)
	in.Symbol = cleanTicker(in.Symbol, 12)
	if len(in.Name) < 2 || len(in.Symbol) < 2 {
		return nil, errors.New("name and symbol required")
	}
	if !evmAddrRe.MatchString(in.CreatorAddress) {
		return nil, errors.New("valid 0x creatorAddress required")
	}

	id := uid("lnch")
	var assignedVault *TokenVault
	var createTxHash string

	// In live CORE_DIRECT mode: atomically claim a pre-warmed Master+Subaccount vault pair from the pool
	// and execute ONE single L2Transfer of (CreationFee + InitialBuyUsdc) from creator -> Token Master vault.
	if settlementMode == "CORE_DIRECT" {
		v, vErr := e.vaults.AcquireReadyVault(id)
		if vErr != nil {
			return nil, vErr
		}
		assignedVault = v

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		txh, sErr := e.settlement.SettleLaunchFunding(ctx, in.CallerTelegramID, in.CreatorAddress, id, v, e.cfg.LaunchCreationFeeUSDC, in.InitialBuyUsdc)
		cancel()
		if sErr != nil {
			e.vaults.ReleaseVault(v.ID)
			return nil, sErr
		}
		createTxHash = txh
	}

	return e.finalizeLaunchRecord(id, in, settlementMode, assignedVault, createTxHash)
}

func (e *Engine) finalizeLaunchRecord(id string, in CreateLaunchInput, settlementMode string, assignedVault *TokenVault, createTxHash string) (*LaunchDetail, error) {
	if in.GraduationTargetUsdc < 5000 {
		in.GraduationTargetUsdc = 50000
	}
	if in.PerpDirection != "SHORT" {
		in.PerpDirection = "LONG"
	}
	if in.PerpLeverage <= 0 {
		in.PerpLeverage = 5
	}

	now := time.Now().UnixMilli()
	fees := FixedFeeSplit(in.Mode)

	var perpCfg *PerpBackingConfig
	var rewCfg *SpotRewardsConfig

	switch in.Mode {
	case "EVM_PERP_BACKED":
		var perp *LighterPerpMarket
		if in.PerpMarketID != nil {
			perp = e.lighter.FindPerpByID(*in.PerpMarketID)
		}
		if perp == nil {
			perps := e.lighter.GetPerps()
			if len(perps) == 0 {
				return nil, errors.New("no Lighter perp market available")
			}
			p0 := perps[0]
			perp = &p0
		}
		lev := math.Max(1, math.Min(float64(perp.MaxLeverage), in.PerpLeverage))
		stratAddr := DeriveAddr(e.cfg.EvmChainID, id+":perp:"+perp.Symbol)
		if assignedVault != nil && assignedVault.MasterAddress != "" {
			stratAddr = assignedVault.MasterAddress
		}
		perpCfg = &PerpBackingConfig{
			MarketID:              perp.MarketID,
			Symbol:                perp.Symbol,
			Direction:             in.PerpDirection,
			Leverage:              lev,
			StrategyWalletAddress: stratAddr,
			SystemWalletAddress:   e.cfg.SystemWallet,
			Phase:                 "PREPARING",
		}

	case "EVM_CLASSIC_REWARDS":
		sym := strings.ToUpper(strings.TrimSpace(in.RewardSymbol))
		venue := in.RewardVenue
		if venue != "LIGHTER_CORE" && venue != "LIGHTER_EVM" {
			if settlementMode == "CORE_DIRECT" {
				venue = "LIGHTER_CORE"
			} else {
				venue = "LIGHTER_EVM"
			}
		}
		if sym == "NONE" {
			rewCfg = &SpotRewardsConfig{
				Enabled:             false,
				RewardSymbol:        "NONE",
				SystemWalletAddress: e.cfg.SystemWallet,
				RewardVenue:         venue,
				MinDropUsdc:         RewardsDropMinUSDC,
			}
		} else {
			var spot *LighterSpotMarket
			if in.RewardSpotMarketID != nil {
				spot = e.lighter.FindSpotByID(*in.RewardSpotMarketID)
			}
			if spot == nil && sym != "" && sym != "USDC" {
				spot = e.lighter.FindSpotByBase(sym)
			}
			if spot == nil && sym != "USDC" {
				if spots := e.lighter.GetSpots(); len(spots) > 0 {
					s0 := spots[0]
					spot = &s0
				}
			}
			nextDrop := now + RewardsCycleMs
			rewCfg = &SpotRewardsConfig{
				Enabled:             true,
				RewardSymbol:        "USDC",
				SystemWalletAddress: e.cfg.SystemWallet,
				RewardVenue:         venue,
				MinDropUsdc:         RewardsDropMinUSDC,
				NextDropAt:          &nextDrop,
			}
			if sym != "USDC" && spot != nil {
				mid := spot.MarketID
				pair := spot.Symbol
				rewCfg.MarketID = &mid
				rewCfg.RewardSymbol = spot.BaseSymbol
				rewCfg.RewardSpotPair = &pair
			}
		}
	}

	vUsdc := DefaultVirtualUSDC
	vTok := DefaultVirtualTokens
	initPrice := vUsdc / vTok
	initMcap := initPrice * DefaultTotalSupply
	tokenAddr := DeriveAddr(e.cfg.EvmChainID, id+":token:"+in.Symbol)
	curveAddr := DeriveAddr(e.cfg.EvmChainID, id+":curve:"+in.Mode)

	var masterIdx, subIdx int64
	var coreMasterAddr, vaultID string
	if assignedVault != nil {
		masterIdx = assignedVault.MasterAccountIndex
		subIdx = assignedVault.SubaccountIndex
		coreMasterAddr = assignedVault.MasterAddress
		vaultID = assignedVault.ID
	}

	feeJSON, _ := json.Marshal(fees)
	perpJSON := marshalNullable(perpCfg)
	rewJSON := marshalNullable(rewCfg)

	_, err := e.db.Exec(`INSERT INTO launches (
		id, mode, name, symbol, description, image_url, website, twitter,
		creator_address, evm_token_address, curve_contract_address, chain_id,
		master_account_index, subaccount_index, core_master_address, settlement_mode, vault_id,
		total_supply, circulating_supply, virtual_usdc_reserve, virtual_token_reserve,
		real_usdc_reserve, graduation_target_usdc, graduated, price_usdc, market_cap_usdc,
		volume_24h_usdc, trades_count, holders_count, fee_split_json,
		perp_backing_json, spot_rewards_json, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, 0, ?, ?, 0, 0, 0, ?, ?, ?, ?, ?)`,
		id, in.Mode, in.Name, in.Symbol, in.Description, nullStr(in.ImageURL), nullStr(in.Website), nullStr(in.Twitter),
		in.CreatorAddress, tokenAddr, curveAddr, e.cfg.EvmChainID,
		masterIdx, subIdx, coreMasterAddr, settlementMode, vaultID,
		DefaultTotalSupply, vUsdc, vTok, 0.0, in.GraduationTargetUsdc, initPrice, initMcap,
		string(feeJSON), perpJSON, rewJSON, now, now,
	)
	if err != nil {
		if assignedVault != nil && createTxHash == "" {
			e.vaults.ReleaseVault(assignedVault.ID)
		}
		return nil, err
	}
	_, _ = e.db.Exec("INSERT INTO price_points (launch_id, ts, price_usdc, volume_usdc) VALUES (?, ?, ?, 0)", id, now, initPrice)

	if in.InitialBuyUsdc > 0 {
		if settlementMode == "CORE_DIRECT" && createTxHash != "" {
			// DevBuy USDC was already delivered in the single unified (CreationFee + DevBuy) L2Transfer!
			if _, _, err = e.commitVerifiedBuyTrade(context.Background(), id, in.CreatorAddress, in.InitialBuyUsdc, createTxHash, false); err != nil {
				return nil, err
			}
		} else {
			_, _, err = e.ExecuteTrade(id, TradeRequestInput{
				TraderAddress:      in.CreatorAddress,
				Side:               "BUY",
				Amount:             in.InitialBuyUsdc,
				MaxSlippageBps:     5000,
				CallerTelegramID:   in.CallerTelegramID,
				VerifiedWebAddress: in.VerifiedWebAddress,
			})
			if err != nil {
				return nil, err
			}
		}
	}

	detail, err := e.GetLaunchDetail(id)
	if err != nil || detail == nil {
		return nil, errors.New("failed to load created launch")
	}
	e.hub.Publish("LAUNCH_CREATED", map[string]any{
		"id": detail.ID, "mode": detail.Mode, "symbol": detail.Symbol, "name": detail.Name,
		"masterAccountIndex": detail.MasterAccountIndex, "subaccountIndex": detail.SubaccountIndex,
	})
	return detail, nil
}

func (e *Engine) PreviewTrade(launchID, side string, amount float64) (*QuoteResult, error) {
	l, err := e.getLaunch(launchID)
	if err != nil {
		return nil, err
	}
	if l == nil {
		return nil, errors.New("launch not found")
	}
	fees := FixedFeeSplit(l.Mode)
	if side == "SELL" {
		q := ComputeSellQuote(l.VirtualUsdcReserve, l.VirtualTokenReserve, l.RealUsdcReserve, amount, fees)
		return &q, nil
	}
	q := ComputeBuyQuote(l.VirtualUsdcReserve, l.VirtualTokenReserve, amount, fees)
	return &q, nil
}

func (e *Engine) ExecuteTrade(launchID string, in TradeRequestInput) (*LaunchTrade, *LaunchDetail, error) {
	return e.executeTradeCore(launchID, in, true)
}

func (e *Engine) executeTradeCore(launchID string, in TradeRequestInput, evalOrders bool) (*LaunchTrade, *LaunchDetail, error) {
	if !evmAddrRe.MatchString(in.TraderAddress) {
		return nil, nil, errors.New("valid 0x traderAddress required")
	}
	if in.Side != "BUY" && in.Side != "SELL" {
		return nil, nil, errors.New("side must be BUY or SELL")
	}
	if in.Amount <= 0 || math.IsNaN(in.Amount) || math.IsInf(in.Amount, 0) {
		return nil, nil, errors.New("positive amount required")
	}

	unlock := e.lockLaunch(launchID)
	defer unlock()

	l, err := e.getLaunch(launchID)
	if err != nil {
		return nil, nil, err
	}
	if l == nil {
		return nil, nil, errors.New("launch not found")
	}
	if l.MigrationStatus == "MIGRATING" || l.MigrationStatus == "MIGRATED" {
		return nil, nil, errors.New("token has migrated to Lighter EVM — trade it in the EVM terminal")
	}

	// Live Lighter Core Direct Settlement (2-phase non-blocking against global DB mutex)
	if l.SettlementMode == "CORE_DIRECT" && !e.cfg.AllowPaperTrading {
		return e.executeLiveCoreTrade(launchID, l, in, evalOrders)
	}

	return e.commitTradeLocked(l, in, "", false, evalOrders)
}

// commitVerifiedBuyTrade finalizes a bonding-curve BUY whose Lighter Core L2Transfer has already succeeded
// (used by single-tx Launch+DevBuy and non-custodial Web MetaMask /trade/submit).
func (e *Engine) commitVerifiedBuyTrade(ctx context.Context, launchID, traderAddr string, usdcAmt float64, txHash string, evalOrders bool) (*LaunchTrade, *LaunchDetail, error) {
	unlock := e.lockLaunch(launchID)
	defer unlock()

	l, err := e.getLaunch(launchID)
	if err != nil || l == nil {
		return nil, nil, errors.New("launch not found")
	}
	trade, detail, err := e.commitTradeLocked(l, TradeRequestInput{
		TraderAddress: traderAddr,
		Side:          "BUY",
		Amount:        usdcAmt,
	}, txHash, true, evalOrders)
	if err != nil {
		return nil, nil, err
	}
	if vault, _ := e.vaults.GetVaultForLaunch(launchID); vault != nil {
		e.settlement.RouteTradeFees(ctx, launchID, vault, trade.FeeBackingOrRewardsUsdc, trade.FeeProtocolUsdc)
		e.maybeTriggerLivePerpStrategy(launchID, vault)
	}
	return trade, detail, nil
}

// executeLiveCoreTrade runs 2-phase crash-safe settlement against the token's dedicated Lighter Core Master vault.
func (e *Engine) executeLiveCoreTrade(launchID string, l *LaunchToken, in TradeRequestInput, evalOrders bool) (*LaunchTrade, *LaunchDetail, error) {
	vault, err := e.vaults.GetVaultForLaunch(launchID)
	if err != nil || vault == nil || vault.MasterAccountIndex <= 0 {
		return nil, nil, errors.New("token Lighter Core Master vault not initialized")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	opID := uid("sop")
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	if idemKey == "" {
		idemKey = opID
	}

	if in.Side == "BUY" {
		if in.Amount < 1.0 {
			return nil, nil, errors.New("minimum Lighter Core BUY is 1.00 USDC")
		}
		if err := e.recordSettlementOp(opID, idemKey, launchID, in.TraderAddress, "BUY", in.Amount, 0, 0, vault.MasterAccountIndex); err != nil {
			return nil, nil, errors.New("duplicate trade request already in flight")
		}
		txHash, err := e.settlement.SettleBuy(ctx, in.CallerTelegramID, in.TraderAddress, launchID, vault, in.Amount)
		if err != nil {
			e.completeSettlementOp(opID, "FAILED", "", err.Error())
			return nil, nil, err
		}
		trade, detail, err := e.commitTradeLocked(l, in, txHash, true, evalOrders)
		if err != nil {
			e.completeSettlementOp(opID, "FAILED", txHash, err.Error())
			return nil, nil, err
		}
		e.completeSettlementOp(opID, "SETTLED", txHash, "")
		e.settlement.RouteTradeFees(ctx, launchID, vault, trade.FeeBackingOrRewardsUsdc, trade.FeeProtocolUsdc)
		e.maybeTriggerLivePerpStrategy(launchID, vault)
		return trade, detail, nil
	}

	// SELL: Phase 0 — verify caller owns traderAddress (Telegram wallet or verified Web Session)
	if err := e.ensureCallerOwnsAddress(in.CallerTelegramID, in.VerifiedWebAddress, in.TraderAddress); err != nil {
		return nil, nil, err
	}

	// SELL: Phase 1 — verify holder balance & quote BEFORE payout, lock tokens atomically against double-spend
	var prevBal float64
	var canonicalHolder string
	err = e.db.QueryRow(
		"SELECT address, balance FROM holders WHERE launch_id=? AND LOWER(address)=LOWER(?) LIMIT 1",
		launchID, in.TraderAddress,
	).Scan(&canonicalHolder, &prevBal)
	if err != nil || prevBal <= 1e-8 || in.Amount > prevBal+1e-6 {
		return nil, nil, fmt.Errorf("insufficient balance (have %.2f)", prevBal)
	}
	sellTok := math.Min(in.Amount, prevBal)
	fees := FixedFeeSplit(l.Mode)
	quote := ComputeSellQuote(l.VirtualUsdcReserve, l.VirtualTokenReserve, l.RealUsdcReserve, sellTok, fees)
	if quote.NetUsdc < 1.0 {
		return nil, nil, fmt.Errorf("sell payout ($%.2f) is below Lighter Core minimum transfer ($1.00 USDC)", quote.NetUsdc)
	}
	if err := e.recordSettlementOp(opID, idemKey, launchID, in.TraderAddress, "SELL", quote.NetUsdc, sellTok, vault.MasterAccountIndex, 0); err != nil {
		return nil, nil, errors.New("duplicate sell request already in flight")
	}

	// Reserve tokens before network transfer (prevents double-spend on concurrent clicks)
	res, err := e.db.Exec(`UPDATE holders SET balance = MAX(0, balance - ?), updated_at = ? WHERE launch_id=? AND address=? AND balance >= ?`,
		sellTok, time.Now().UnixMilli(), launchID, canonicalHolder, sellTok-1e-6)
	if err != nil {
		e.completeSettlementOp(opID, "FAILED", "", err.Error())
		return nil, nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		e.completeSettlementOp(opID, "FAILED", "", "insufficient balance during reservation")
		return nil, nil, errors.New("insufficient balance")
	}

	// Phase 2 — execute real Lighter Core L2Transfer payout from Master vault -> seller
	txHash, err := e.settlement.SettleSell(ctx, in.TraderAddress, launchID, vault, quote.NetUsdc)
	if err != nil {
		// Roll back reserved tokens cleanly on network/sequencer failure!
		_, _ = e.db.Exec(`UPDATE holders SET balance = balance + ?, updated_at = ? WHERE launch_id=? AND address=?`,
			sellTok, time.Now().UnixMilli(), launchID, canonicalHolder)
		e.completeSettlementOp(opID, "FAILED", "", err.Error())
		return nil, nil, err
	}

	// Restore balance temporarily so commitTradeLocked applies exact single-path accounting cleanly
	_, _ = e.db.Exec(`UPDATE holders SET balance = balance + ? WHERE launch_id=? AND address=?`,
		sellTok, launchID, canonicalHolder)

	// Phase 3 — commit curve state with real Lighter Core txHash
	in.Amount = sellTok
	trade, detail, err := e.commitTradeLocked(l, in, txHash, true, evalOrders)
	if err != nil {
		e.completeSettlementOp(opID, "FAILED", txHash, err.Error())
		return nil, nil, err
	}
	e.completeSettlementOp(opID, "SETTLED", txHash, "")
	e.settlement.RouteTradeFees(ctx, launchID, vault, trade.FeeBackingOrRewardsUsdc, trade.FeeProtocolUsdc)
	e.maybeTriggerLivePerpStrategy(launchID, vault)
	return trade, detail, nil
}

// maybeTriggerLivePerpStrategy executes a real Lighter Core perp open/add on the token's Subaccount
// whenever a live CORE_DIRECT perp-backed launch queues a new async delta.
func (e *Engine) maybeTriggerLivePerpStrategy(launchID string, vault *TokenVault) {
	if vault == nil || vault.SubaccountIndex <= 0 {
		return
	}
	l, err := e.getLaunch(launchID)
	if err != nil || l == nil || l.PerpBacking == nil || l.PerpBacking.AsyncPendingDeltaUsdc <= 0 {
		return
	}
	deltaMargin := l.PerpBacking.AsyncPendingDeltaUsdc / math.Max(1, l.PerpBacking.Leverage)
	if deltaMargin < 1.0 {
		return
	}
	market := e.lighter.FindPerpByID(l.PerpBacking.MarketID)
	if market == nil {
		market = e.lighter.FindPerpBySymbol(l.PerpBacking.Symbol)
	}
	if market == nil {
		return
	}
	dir := l.PerpBacking.Direction
	lev := l.PerpBacking.Leverage

	go func() {
		// Brief delay to allow the free Master -> Subaccount fee transfer to finalize first.
		time.Sleep(1200 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, fillPx, err := e.ExecuteSubaccountPerpOrder(ctx, vault.ID, market, dir, lev, deltaMargin); err == nil {
			unlock := e.lockLaunch(launchID)
			defer unlock()
			if fresh, fErr := e.getLaunch(launchID); fErr == nil && fresh != nil && fresh.PerpBacking != nil {
				fresh.PerpBacking.AsyncPendingDeltaUsdc = 0
				if fillPx > 0 && fresh.PerpBacking.EntryPrice <= 0 {
					fresh.PerpBacking.EntryPrice = fillPx
				}
				_, _ = e.db.Exec("UPDATE launches SET perp_backing_json=?, updated_at=? WHERE id=?",
					marshalNullable(fresh.PerpBacking), time.Now().UnixMilli(), launchID)
			}
		}
	}()
}

func (e *Engine) commitTradeLocked(l *LaunchToken, in TradeRequestInput, liveTxHash string, isLiveCore bool, evalOrders bool) (*LaunchTrade, *LaunchDetail, error) {
	launchID := l.ID
	now := time.Now().UnixMilli()
	fees := FixedFeeSplit(l.Mode)

	var prevBal, prevDebt, prevUnclaimed, prevClaimed float64
	var prevHeldSince int64
	_ = e.db.QueryRow(
		"SELECT balance, reward_debt_usdc, unclaimed_reward_usdc, total_claimed_usdc, held_since FROM holders WHERE launch_id=? AND LOWER(address)=LOWER(?) LIMIT 1",
		launchID, in.TraderAddress,
	).Scan(&prevBal, &prevDebt, &prevUnclaimed, &prevClaimed, &prevHeldSince)

	if in.Side == "SELL" && in.Amount > prevBal+1e-6 {
		return nil, nil, fmt.Errorf("insufficient balance (have %.2f)", prevBal)
	}

	// Check local paper realm balance only when not settled directly via Lighter Core L2Transfer
	realm := realmForLaunchMode(l.Mode)
	if !isLiveCore && in.Side == "BUY" {
		coreBal, evmBal, bErr := e.GetLedgerBalances(in.TraderAddress)
		if bErr == nil {
			if realm == "LIGHTER_CORE" && in.Amount > coreBal+1e-6 {
				return nil, nil, fmt.Errorf("insufficient Lighter Core USDC balance (have $%.2f, need $%.2f)", coreBal, in.Amount)
			}
			if realm == "LIGHTER_EVM" && in.Amount > evmBal+1e-6 {
				return nil, nil, fmt.Errorf("insufficient Lighter EVM USDC balance (have $%.2f, need $%.2f)", evmBal, in.Amount)
			}
		}
	}

	var quote QuoteResult
	if in.Side == "BUY" {
		quote = ComputeBuyQuote(l.VirtualUsdcReserve, l.VirtualTokenReserve, in.Amount, fees)
	} else {
		quote = ComputeSellQuote(l.VirtualUsdcReserve, l.VirtualTokenReserve, l.RealUsdcReserve, math.Min(in.Amount, prevBal), fees)
	}
	if quote.TokenAmount <= 0 || quote.GrossUsdc <= 0 {
		return nil, nil, errors.New("trade amount too small")
	}
	// Real AMM execution slippage check (protects amountOutMin vs pre-trade spot price).
	if in.MaxSlippageBps > 0 && l.VirtualUsdcReserve > 0 && l.VirtualTokenReserve > 0 {
		spotBefore := l.VirtualUsdcReserve / l.VirtualTokenReserve
		var execSlipPct float64
		if in.Side == "BUY" {
			execSlipPct = ((quote.ExecutionPriceUsdc - spotBefore) / spotBefore) * 100
		} else {
			execSlipPct = ((spotBefore - quote.ExecutionPriceUsdc) / spotBefore) * 100
		}
		maxSlipPct := float64(in.MaxSlippageBps) / 100.0
		if execSlipPct > maxSlipPct+1e-9 {
			return nil, nil, fmt.Errorf("slippage exceeded: %.2f%% > max %.0f%% (adjust Max Slippage in /settings)", execSlipPct, maxSlipPct)
		}
	}

	acc := 0.0
	if l.SpotRewards != nil {
		acc = l.SpotRewards.AccRewardPerToken
	}
	unclaimed := prevUnclaimed + math.Max(0, prevBal*acc-prevDebt)

	vUsdc, vTok, rUsdc, circ, bal := l.VirtualUsdcReserve, l.VirtualTokenReserve, l.RealUsdcReserve, l.CirculatingSupply, prevBal
	if in.Side == "BUY" {
		vUsdc += quote.NetUsdc
		vTok = math.Max(1, vTok-quote.TokenAmount)
		rUsdc += quote.NetUsdc
		circ += quote.TokenAmount
		bal += quote.TokenAmount
	} else {
		vUsdc = math.Max(DefaultVirtualUSDC*0.25, vUsdc-quote.GrossUsdc)
		vTok += quote.TokenAmount
		rUsdc = math.Max(0, rUsdc-quote.GrossUsdc)
		circ = math.Max(0, circ-quote.TokenAmount)
		bal = math.Max(0, bal-quote.TokenAmount)
	}

	heldSince := prevHeldSince
	switch {
	case bal <= 1e-9:
		heldSince = 0
	case prevBal <= 1e-9 || in.Side == "SELL" || prevHeldSince <= 0:
		heldSince = now
	}

	interop := "SYNCED"
	if l.PerpBacking != nil {
		p := l.PerpBacking
		mark := e.liveMark(l)
		if p.StrategyWalletAddress == "" {
			p.StrategyWalletAddress = DeriveAddr(e.cfg.EvmChainID, l.ID+":perp:"+p.Symbol)
		}
		p.SystemWalletAddress = e.cfg.SystemWallet
		if p.Phase == "" {
			if p.CollateralUsdc > 0 {
				p.Phase = "ACTIVE"
			} else {
				p.Phase = "PREPARING"
			}
		}

		if p.Phase == "WARMUP" && p.WarmupEndsAt != nil && now >= *p.WarmupEndsAt {
			p.NextCyclePoolUsdc += p.PendingOpenUsdc
			p.PendingOpenUsdc = 0
			p.Phase = "ACTIVE"
			if p.NextCycleAt == nil {
				nc := *p.WarmupEndsAt + PerpCycleMs
				p.NextCycleAt = &nc
			}
		}

		switch p.Phase {
		case "PREPARING":
			p.PendingOpenUsdc += quote.FeeBackingOrRewardsUsdc
			if p.PendingOpenUsdc >= PerpOpenMinUSDC {
				margin := p.PendingOpenUsdc
				p.CollateralUsdc = margin
				p.NotionalUsdc = margin * p.Leverage
				if mark > 0 {
					p.EntryPrice = mark
				} else {
					p.EntryPrice = 1
				}
				p.PendingOpenUsdc = 0
				p.Phase = "WARMUP"
				ws := now
				we := now + PerpCycleMs
				nc := now + PerpCycleMs*2
				p.WarmupStartedAt = &ws
				p.WarmupEndsAt = &we
				p.NextCycleAt = &nc
				p.LiquidatedInCycle = false
				p.AsyncPendingDeltaUsdc = p.NotionalUsdc
				interop = "ASYNC_CORE_QUEUED"
			}
		case "WARMUP":
			p.PendingOpenUsdc += quote.FeeBackingOrRewardsUsdc
			if p.PendingOpenUsdc >= PerpAddMinUSDC && !p.LiquidatedInCycle {
				add := p.PendingOpenUsdc
				prevCol := p.CollateralUsdc
				nextCol := prevCol + add
				if mark > 0 {
					if prevCol > 0 && p.EntryPrice > 0 {
						p.EntryPrice = (p.EntryPrice*prevCol + mark*add) / nextCol
					} else {
						p.EntryPrice = mark
					}
				}
				p.CollateralUsdc = nextCol
				p.NotionalUsdc = nextCol * p.Leverage
				p.PendingOpenUsdc = 0
				p.AsyncPendingDeltaUsdc = add * p.Leverage
				interop = "ASYNC_CORE_QUEUED"
			}
		default:
			p.NextCyclePoolUsdc += quote.FeeBackingOrRewardsUsdc
		}
	}

	if l.SpotRewards != nil && l.SpotRewards.Enabled && quote.FeeBackingOrRewardsUsdc > 0 {
		l.SpotRewards.SystemWalletAddress = e.cfg.SystemWallet
		if l.SpotRewards.MinDropUsdc <= 0 {
			l.SpotRewards.MinDropUsdc = RewardsDropMinUSDC
		}
		if l.SpotRewards.NextDropAt == nil {
			nd := now + RewardsCycleMs
			l.SpotRewards.NextDropAt = &nd
		}
		l.SpotRewards.PendingPoolUsdc += quote.FeeBackingOrRewardsUsdc
	}

	grad := l.Graduated || rUsdc >= l.GraduationTargetUsdc

	newPrice := vUsdc / vTok
	newMcap := newPrice * l.TotalSupply
	newDebt := bal * acc

	tx, err := e.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Update local paper ledger balance only in paper mode; in live CORE_DIRECT mode, Lighter Core IS the balance sheet.
	if !isLiveCore {
		coreBal, evmBal, err := e.getLedgerBalancesTx(tx, in.TraderAddress, now)
		if err != nil {
			return nil, nil, err
		}
		if in.Side == "BUY" {
			if realm == "LIGHTER_CORE" {
				coreBal = math.Max(0, coreBal-quote.GrossUsdc)
			} else {
				evmBal = math.Max(0, evmBal-quote.GrossUsdc)
			}
		} else {
			if realm == "LIGHTER_CORE" {
				coreBal += quote.NetUsdc
			} else {
				evmBal += quote.NetUsdc
			}
		}
		if _, err := tx.Exec(`UPDATE wallet_balances SET core_usdc=?, evm_usdc=?, updated_at=? WHERE address=?`,
			coreBal, evmBal, now, strings.ToLower(in.TraderAddress)); err != nil {
			return nil, nil, err
		}
	}

	// Normalize any existing mixed-case holder row so (launch_id, address) stays consistent
	canonicalTrader := in.TraderAddress
	var existingAddr string
	if err := tx.QueryRow("SELECT address FROM holders WHERE launch_id=? AND LOWER(address)=LOWER(?) LIMIT 1", launchID, in.TraderAddress).Scan(&existingAddr); err == nil && existingAddr != "" {
		canonicalTrader = existingAddr
	}

	_, err = tx.Exec(`
		INSERT INTO holders (launch_id, address, balance, reward_debt_usdc, unclaimed_reward_usdc, total_claimed_usdc, held_since, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(launch_id, address) DO UPDATE SET
			balance=excluded.balance, reward_debt_usdc=excluded.reward_debt_usdc,
			unclaimed_reward_usdc=excluded.unclaimed_reward_usdc, held_since=excluded.held_since, updated_at=excluded.updated_at`,
		launchID, canonicalTrader, bal, newDebt, unclaimed, prevClaimed, heldSince, now,
	)
	if err != nil {
		return nil, nil, err
	}

	var holdersCount int
	_ = tx.QueryRow("SELECT COUNT(*) FROM holders WHERE launch_id=? AND balance > 0 AND LOWER(address) != ?",
		launchID, strings.ToLower(BurnAddress)).Scan(&holdersCount)

	tradeID := uid("trd")
	txHash := liveTxHash
	if txHash == "" {
		txHash = DeriveTxHash(fmt.Sprintf("%s:%s:%s:%.6f", tradeID, launchID, in.TraderAddress, quote.GrossUsdc))
	} else {
		interop = "SETTLED_CORE"
	}
	_, err = tx.Exec(`INSERT INTO trades (
		id, launch_id, trader_address, side, usdc_amount, token_amount, price_usdc,
		fee_total_usdc, fee_backing_or_rewards_usdc, fee_creator_usdc, fee_protocol_usdc,
		tx_hash, interop_status, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tradeID, launchID, in.TraderAddress, in.Side, quote.GrossUsdc, quote.TokenAmount, quote.ExecutionPriceUsdc,
		quote.FeeTotalUsdc, quote.FeeBackingOrRewardsUsdc, quote.FeeCreatorUsdc, quote.FeeProtocolUsdc,
		txHash, interop, now,
	)
	if err != nil {
		return nil, nil, err
	}

	gradInt := 0
	if grad {
		gradInt = 1
	}
	_, err = tx.Exec(`UPDATE launches SET
		circulating_supply=?, virtual_usdc_reserve=?, virtual_token_reserve=?, real_usdc_reserve=?,
		graduated=?, price_usdc=?, market_cap_usdc=?, volume_24h_usdc=volume_24h_usdc+?,
		trades_count=trades_count+1, holders_count=?, perp_backing_json=?, spot_rewards_json=?,
		updated_at=? WHERE id=?`,
		circ, vUsdc, vTok, rUsdc, gradInt, newPrice, newMcap, quote.GrossUsdc, holdersCount,
		marshalNullable(l.PerpBacking), marshalNullable(l.SpotRewards), now, launchID,
	)
	if err != nil {
		return nil, nil, err
	}
	_, _ = tx.Exec("INSERT INTO price_points (launch_id, ts, price_usdc, volume_usdc) VALUES (?, ?, ?, ?)",
		launchID, now, newPrice, quote.GrossUsdc)

	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}

	detail, err := e.GetLaunchDetail(launchID)
	if err != nil || detail == nil {
		return nil, nil, errors.New("failed to reload launch")
	}
	trade := &LaunchTrade{
		ID: tradeID, LaunchID: launchID, TraderAddress: in.TraderAddress, Side: in.Side,
		UsdcAmount: quote.GrossUsdc, TokenAmount: quote.TokenAmount, PriceUsdc: quote.ExecutionPriceUsdc,
		FeeTotalUsdc: quote.FeeTotalUsdc, FeeBackingOrRewardsUsdc: quote.FeeBackingOrRewardsUsdc,
		FeeCreatorUsdc: quote.FeeCreatorUsdc, FeeProtocolUsdc: quote.FeeProtocolUsdc,
		TxHash: txHash, ExplorerURL: e.vaults.ExplorerTxURL(txHash), InteropStatus: interop, CreatedAt: now,
	}
	e.hub.Publish("TRADE_EXECUTED", map[string]any{
		"launchId": launchID, "symbol": detail.Symbol, "side": trade.Side,
		"usdcAmount": trade.UsdcAmount, "priceUsdc": detail.PriceUsdc, "marketCapUsdc": detail.MarketCapUsdc,
	})
	if evalOrders {
		go e.EvaluateOrdersForLaunch(launchID)
	}
	return trade, detail, nil
}

func (e *Engine) ClaimRewards(launchID, holder string) (map[string]any, error) {
	return e.ClaimRewardsForCaller(launchID, holder, 0, "")
}

func (e *Engine) ClaimRewardsForCaller(launchID, holder string, callerTgID int64, verifiedWebAddr string) (map[string]any, error) {
	if !evmAddrRe.MatchString(holder) {
		return nil, errors.New("valid 0x holderAddress required")
	}
	unlock := e.lockLaunch(launchID)
	defer unlock()

	l, err := e.getLaunch(launchID)
	if err != nil || l == nil {
		return nil, errors.New("launch not found")
	}
	if l.SpotRewards == nil || !l.SpotRewards.Enabled {
		return nil, errors.New("spot rewards not enabled")
	}
	isLiveCore := l.SettlementMode == "CORE_DIRECT" && !e.cfg.AllowPaperTrading
	if isLiveCore {
		if err := e.ensureCallerOwnsAddress(callerTgID, verifiedWebAddr, holder); err != nil {
			return nil, err
		}
	}

	var bal, debt, unclaimed float64
	var holderRowAddr string
	if err := e.db.QueryRow(
		"SELECT address, balance, reward_debt_usdc, unclaimed_reward_usdc FROM holders WHERE launch_id=? AND LOWER(address)=LOWER(?) LIMIT 1",
		launchID, holder,
	).Scan(&holderRowAddr, &bal, &debt, &unclaimed); err != nil {
		return nil, errors.New("no holder position found")
	}

	acc := l.SpotRewards.AccRewardPerToken
	claimable := unclaimed + math.Max(0, bal*acc-debt)
	if claimable <= 1e-8 {
		return nil, errors.New("no claimable rewards yet")
	}

	price := e.rewardSpotPrice(l.SpotRewards)
	units := claimable / math.Max(1e-12, price)
	now := time.Now().UnixMilli()

	var txHash string
	if isLiveCore {
		vault, vErr := e.vaults.GetVaultForLaunch(launchID)
		if vErr != nil || vault == nil {
			return nil, errors.New("token strategy subaccount not found")
		}
		var spot *LighterSpotMarket
		if l.SpotRewards.MarketID != nil {
			spot = e.lighter.FindSpotByID(*l.SpotRewards.MarketID)
		}
		if spot == nil && !strings.EqualFold(l.SpotRewards.RewardSymbol, "USDC") {
			spot = e.lighter.FindSpotByBase(l.SpotRewards.RewardSymbol)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		txh, sErr := e.settlement.SettleRewardClaim(ctx, holder, launchID, vault, l.SpotRewards.RewardSymbol, spot, claimable, units)
		cancel()
		if sErr != nil {
			return nil, sErr
		}
		txHash = txh
	} else {
		txHash = DeriveTxHash(fmt.Sprintf("claim:%s:%s:%.6f", launchID, holder, claimable))
	}

	tx, err := e.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec(
		"UPDATE holders SET reward_debt_usdc=?, unclaimed_reward_usdc=0, total_claimed_usdc=total_claimed_usdc+?, updated_at=? WHERE launch_id=? AND address=?",
		bal*acc, claimable, now, launchID, holderRowAddr,
	)
	if err != nil {
		return nil, err
	}

	if !isLiveCore {
		coreBal, evmBal, err := e.getLedgerBalancesTx(tx, holder, now)
		if err != nil {
			return nil, err
		}
		if l.SpotRewards.RewardVenue == "LIGHTER_CORE" {
			coreBal += claimable
		} else {
			evmBal += claimable
		}
		if _, err := tx.Exec(`UPDATE wallet_balances SET core_usdc=?, evm_usdc=?, updated_at=? WHERE address=?`,
			coreBal, evmBal, now, strings.ToLower(holder)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	e.hub.Publish("REWARDS_CLAIMED", map[string]any{
		"launchId": launchID, "holderAddress": holder, "claimedUsdc": claimable,
		"claimedUnits": units, "rewardSymbol": l.SpotRewards.RewardSymbol, "txHash": txHash,
	})
	return map[string]any{
		"claimedUsdc": claimable, "claimedUnits": units,
		"rewardSymbol": l.SpotRewards.RewardSymbol, "txHash": txHash,
	}, nil
}

func (e *Engine) StartCycleLoop(ctx context.Context) {
	go func() {
		e.ProcessCycles()
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				e.ProcessCycles()
			}
		}
	}()
}

func (e *Engine) ProcessCycles() {
	now := time.Now().UnixMilli()
	rows, err := e.db.Query("SELECT " + launchSelectCols + " FROM launches WHERE mode IN ('EVM_PERP_BACKED', 'EVM_CLASSIC_REWARDS')")
	if err != nil {
		return
	}
	var launches []LaunchToken
	for rows.Next() {
		if l, err := scanLaunch(rows); err == nil {
			launches = append(launches, l)
		}
	}
	_ = rows.Close()

	for i := range launches {
		l := &launches[i]
		unlock := e.lockLaunch(l.ID)
		if l.Mode == "EVM_PERP_BACKED" && l.PerpBacking != nil {
			e.tickPerp(l, now)
		} else if l.Mode == "EVM_CLASSIC_REWARDS" && l.SpotRewards != nil && l.SpotRewards.Enabled {
			e.tickRewards(l, now)
		}
		unlock()
	}
}

func (e *Engine) tickPerp(l *LaunchToken, now int64) {
	p := l.PerpBacking
	dirty := false
	if p.StrategyWalletAddress == "" {
		p.StrategyWalletAddress = DeriveAddr(e.cfg.EvmChainID, l.ID+":perp:"+p.Symbol)
		dirty = true
	}
	if p.SystemWalletAddress != e.cfg.SystemWallet {
		p.SystemWalletAddress = e.cfg.SystemWallet
		dirty = true
	}
	if p.Phase == "" {
		if p.CollateralUsdc > 0 {
			p.Phase = "ACTIVE"
		} else {
			p.Phase = "PREPARING"
		}
		dirty = true
	}

	mark := e.liveMark(l)
	if p.Phase == "WARMUP" && p.WarmupEndsAt != nil && now >= *p.WarmupEndsAt {
		p.NextCyclePoolUsdc += p.PendingOpenUsdc
		p.PendingOpenUsdc = 0
		p.Phase = "ACTIVE"
		if p.NextCycleAt == nil {
			nc := *p.WarmupEndsAt + PerpCycleMs
			p.NextCycleAt = &nc
		}
		dirty = true
	}

	if p.CollateralUsdc > 0 && !p.LiquidatedInCycle {
		if tel := ComputeLivePerp(p, mark); tel != nil && (tel.EffectiveEquityUsdc <= 0 || tel.HealthFactor <= 0.01) {
			p.LiquidatedInCycle = true
			p.Phase = "LIQUIDATED"
			p.CollateralUsdc = 0
			p.NotionalUsdc = 0
			p.EntryPrice = 0
			dirty = true
		}
	}

	vUsdc, vTok, rUsdc, price, mcap := l.VirtualUsdcReserve, l.VirtualTokenReserve, l.RealUsdcReserve, l.PriceUsdc, l.MarketCapUsdc
	buybackUsdc := 0.0

	if p.Phase != "PREPARING" && p.NextCycleAt != nil && now >= *p.NextCycleAt {
		isLiveCore := l.SettlementMode == "CORE_DIRECT" && !e.cfg.AllowPaperTrading && l.VaultID != "" && l.SubaccountIndex > 0
		perpMarket := e.lighter.FindPerpByID(p.MarketID)
		if perpMarket == nil {
			perpMarket = e.lighter.FindPerpBySymbol(p.Symbol)
		}

		if p.CollateralUsdc > 0 && !p.LiquidatedInCycle {
			tel := ComputeLivePerp(p, mark)
			closedEquity := p.CollateralUsdc
			if tel != nil {
				closedEquity = math.Max(0, tel.EffectiveEquityUsdc)
			}
			buybackTxHash := DeriveTxHash(fmt.Sprintf("buyback-burn:%s:%.6f:%d", l.ID, closedEquity, now))
			if isLiveCore && perpMarket != nil {
				cCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				realEq, realHash, cErr := e.CloseSubaccountPerpAndSweep(cCtx, l.ID, l.VaultID, l.SubaccountIndex, perpMarket)
				cancel()
				if cErr == nil {
					closedEquity = realEq
					if realHash != "" {
						buybackTxHash = realHash
					}
				}
			}
			if closedEquity > 0.01 {
				q := ComputeBuyQuote(vUsdc, vTok, closedEquity, zeroFees)
				if q.TokenAmount > 0 {
					vUsdc += q.NetUsdc
					vTok = math.Max(1, vTok-q.TokenAmount)
					rUsdc += q.NetUsdc
					price = vUsdc / vTok
					mcap = price * l.TotalSupply
					p.TotalBuybackUsdc += closedEquity
					p.TotalBurnedTokens += q.TokenAmount
					buybackUsdc = closedEquity

					_, _ = e.db.Exec(`INSERT INTO trades (
						id, launch_id, trader_address, side, usdc_amount, token_amount, price_usdc,
						fee_total_usdc, fee_backing_or_rewards_usdc, fee_creator_usdc, fee_protocol_usdc,
						tx_hash, interop_status, created_at
					) VALUES (?, ?, ?, 'BUY', ?, ?, ?, 0, 0, 0, 0, ?, 'SETTLED_CORE', ?)`,
						uid("bbk"), l.ID, BurnAddress, closedEquity, q.TokenAmount, q.ExecutionPriceUsdc, buybackTxHash, now,
					)
					_, _ = e.db.Exec("INSERT INTO price_points (launch_id, ts, price_usdc, volume_usdc) VALUES (?, ?, ?, ?)",
						l.ID, now, price, closedEquity)
				}
			}
		}

		if p.NextCyclePoolUsdc >= PerpOpenMinUSDC {
			p.CollateralUsdc = p.NextCyclePoolUsdc
			p.NotionalUsdc = p.CollateralUsdc * p.Leverage
			if mark > 0 {
				p.EntryPrice = mark
			} else {
				p.EntryPrice = 1
			}
			if isLiveCore && perpMarket != nil {
				oCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				if _, fillPx, oErr := e.ExecuteSubaccountPerpOrder(oCtx, l.VaultID, perpMarket, p.Direction, p.Leverage, p.CollateralUsdc); oErr == nil && fillPx > 0 {
					p.EntryPrice = fillPx
				}
				cancel()
			}
			p.NextCyclePoolUsdc = 0
		} else {
			p.CollateralUsdc = 0
			p.NotionalUsdc = 0
			p.EntryPrice = 0
		}
		p.Phase = "ACTIVE"
		p.LiquidatedInCycle = false

		nextB := *p.NextCycleAt + PerpCycleMs
		for nextB <= now {
			nextB += PerpCycleMs
		}
		p.NextCycleAt = &nextB
		p.CyclesCompleted++
		dirty = true
	}

	if dirty {
		gradInt := 0
		if l.Graduated || rUsdc >= l.GraduationTargetUsdc {
			gradInt = 1
		}
		trdInc := 0
		if buybackUsdc > 0 {
			trdInc = 1
		}
		_, _ = e.db.Exec(`UPDATE launches SET
			virtual_usdc_reserve=?, virtual_token_reserve=?, real_usdc_reserve=?, graduated=?,
			price_usdc=?, market_cap_usdc=?, volume_24h_usdc=volume_24h_usdc+?,
			trades_count=trades_count+?, perp_backing_json=?, updated_at=? WHERE id=?`,
			vUsdc, vTok, rUsdc, gradInt, price, mcap, buybackUsdc, trdInc, marshalNullable(p), now, l.ID,
		)
		e.hub.Publish("TRADE_EXECUTED", map[string]any{
			"launchId": l.ID, "symbol": l.Symbol, "side": "BUY",
			"usdcAmount": buybackUsdc, "priceUsdc": price, "marketCapUsdc": mcap,
		})
		if buybackUsdc > 0 {
			go e.EvaluateOrdersForLaunch(l.ID)
		}
	}
}

func (e *Engine) tickRewards(l *LaunchToken, now int64) {
	r := l.SpotRewards
	dirty := false
	if r.SystemWalletAddress != e.cfg.SystemWallet {
		r.SystemWalletAddress = e.cfg.SystemWallet
		dirty = true
	}
	if r.MinDropUsdc <= 0 {
		r.MinDropUsdc = RewardsDropMinUSDC
		dirty = true
	}
	if r.NextDropAt == nil {
		nd := l.CreatedAt + RewardsCycleMs
		for nd <= now {
			nd += RewardsCycleMs
		}
		r.NextDropAt = &nd
		dirty = true
	}

	if now >= *r.NextDropAt {
		boundary := *r.NextDropAt
		cutoff := boundary - RewardsCycleMs

		if r.PendingPoolUsdc >= r.MinDropUsdc {
			rows, err := e.db.Query(
				"SELECT address, balance FROM holders WHERE launch_id=? AND balance > 0 AND LOWER(address) != ? AND held_since > 0 AND held_since <= ?",
				l.ID, strings.ToLower(BurnAddress), cutoff,
			)
			if err == nil {
				type elig struct {
					addr string
					bal  float64
				}
				var list []elig
				totalShare := 0.0
				for rows.Next() {
					var h elig
					if rows.Scan(&h.addr, &h.bal) == nil && h.bal > 0 {
						list = append(list, h)
						totalShare += h.bal / math.Max(1, l.TotalSupply)
					}
				}
				_ = rows.Close()

				if len(list) > 0 && totalShare > 0 {
					pool := r.PendingPoolUsdc
					if l.SettlementMode == "CORE_DIRECT" && !e.cfg.AllowPaperTrading && l.VaultID != "" && l.SubaccountIndex > 0 && !strings.EqualFold(r.RewardSymbol, "USDC") {
						var spot *LighterSpotMarket
						if r.MarketID != nil {
							spot = e.lighter.FindSpotByID(*r.MarketID)
						}
						if spot == nil {
							spot = e.lighter.FindSpotByBase(r.RewardSymbol)
						}
						if spot != nil {
							sCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
							_, _ = e.ExecuteSubaccountSpotBuy(sCtx, l.VaultID, spot, pool)
							cancel()
						}
					}
					price := e.rewardSpotPrice(r)
					for _, h := range list {
						share := (h.bal / math.Max(1, l.TotalSupply)) / totalShare
						payout := pool * share
						if payout > 0 {
							_, _ = e.db.Exec(
								"UPDATE holders SET unclaimed_reward_usdc=unclaimed_reward_usdc+?, updated_at=? WHERE launch_id=? AND address=?",
								payout, now, l.ID, h.addr,
							)
						}
					}
					r.TotalDistributedUsdc += pool
					r.TotalDistributedUnits += pool / math.Max(1e-12, price)
					r.PendingPoolUsdc = 0
					r.LastDropAt = &now
					r.DropsCompleted++
					r.EligibleHoldersLastDrop = len(list)
					var eligibleAddrs []string
					for _, h := range list {
						eligibleAddrs = append(eligibleAddrs, h.addr)
					}
					e.hub.Publish("REWARDS_CLAIMED", map[string]any{
						"launchId": l.ID, "symbol": l.Symbol, "rewardSymbol": r.RewardSymbol,
						"distributedUsdc": pool, "eligibleHolders": len(list), "eligibleAddresses": eligibleAddrs,
					})
				}
			}
		}

		nextB := boundary + RewardsCycleMs
		for nextB <= now {
			nextB += RewardsCycleMs
		}
		r.NextDropAt = &nextB
		dirty = true
	}

	if dirty {
		_, _ = e.db.Exec("UPDATE launches SET spot_rewards_json=?, updated_at=? WHERE id=?",
			marshalNullable(r), now, l.ID)
	}
}

func (e *Engine) SeedInitialEcosystem() {
	if !e.cfg.SeedDemoLaunches {
		return
	}
	var cnt int
	if err := e.db.QueryRow("SELECT COUNT(*) FROM launches").Scan(&cnt); err != nil || cnt > 0 {
		return
	}

	creator := "0x71C7656EC7ab88b098defB751B7401B5f6d8976F"
	traderA := "0x3f5CE5FBFe3E9af3971dD833D26bA9b5C936f0bE"
	traderB := "0x8894E0a0c962CB723c1976a4421c95949bE2D4E3"
	traderC := "0xA9D1e08C7793af67e9d92fe308d5697FB81d3E43"
	traderD := "0x28C6c06298d514Db089934071355E5743bf21d60"

	// Temporarily fund synthetic seed wallets solely to bootstrap local preview tokens,
	// then zero their ledger balances back to $0 when paper trading is disabled.
	seedAddrs := []string{creator, traderA, traderB, traderC, traderD}
	nowMs := time.Now().UnixMilli()
	for _, addr := range seedAddrs {
		_, _ = e.db.Exec(`INSERT INTO wallet_balances (address, core_usdc, evm_usdc, faucet_last_at, updated_at)
			VALUES (?, 250000, 250000, 0, ?)
			ON CONFLICT(address) DO UPDATE SET core_usdc=250000, evm_usdc=250000, updated_at=excluded.updated_at`,
			strings.ToLower(addr), nowMs)
	}
	prevSettlement := e.settlement
	e.settlement = &PaperSettlementAdapter{}
	defer func() {
		e.settlement = prevSettlement
		if !e.cfg.AllowPaperTrading {
			for _, addr := range seedAddrs {
				_, _ = e.db.Exec(`UPDATE wallet_balances SET core_usdc=0, evm_usdc=0, updated_at=? WHERE address=?`,
					time.Now().UnixMilli(), strings.ToLower(addr))
			}
		}
	}()

	findPerpID := func(sym string) (*int, float64) {
		p := e.lighter.FindPerpBySymbol(sym)
		if p == nil {
			perps := e.lighter.GetPerps()
			if len(perps) == 0 {
				return nil, 5
			}
			first := perps[0]
			p = &first
		}
		id := p.MarketID
		return &id, float64(p.MaxLeverage)
	}

	findSpotID := func(base string) (*int, string) {
		s := e.lighter.FindSpotByBase(base)
		if s == nil {
			s = e.lighter.FindSpotByBase("LIT")
		}
		if s == nil {
			return nil, "USDC"
		}
		id := s.MarketID
		return &id, s.BaseSymbol
	}

	type seedTrade struct {
		trader  string
		side    string
		amount  float64 // USDC for BUY, fraction (0..1) of trader balance for SELL
		minsAgo int64
	}

	type seedSpec struct {
		input      CreateLaunchInput
		ageHours   int64
		trades     []seedTrade
		startBump  float64 // optional price multiplier for initial point so pullbacks look realistic
	}

	btcID, btcMax := findPerpID("BTC")
	hypeID, hypeMax := findPerpID("HYPE")
	solID, solMax := findPerpID("SOL")
	us100ID, us100Max := findPerpID("US100")
	xautID, xautSym := findSpotID("XAUT")
	litID, litSym := findSpotID("LIT")

	specs := []seedSpec{
		{
			input: CreateLaunchInput{
				Mode:                 "EVM_PERP_BACKED",
				Name:                 "LightFun",
				Symbol:               "LFUN",
				Description:          "Native flagship token of LightFun — backed by 5x LONG BTC perps with 0% buyback cycles on Lighter Core Mainnet.",
				ImageURL:             "/tokens/lfun.png",
				Website:              "https://lightfun.trade",
				Twitter:              "@LightFun_Trade",
				CreatorAddress:       creator,
				InitialBuyUsdc:       4200,
				GraduationTargetUsdc: 50000,
				PerpMarketID:         btcID,
				PerpDirection:        "LONG",
				PerpLeverage:         math.Min(5, btcMax),
			},
			ageHours: 14,
			trades: []seedTrade{
				{traderA, "BUY", 6400, 680},
				{traderB, "BUY", 4850, 520},
				{traderC, "BUY", 5900, 340},
				{traderA, "SELL", 0.22, 230},
				{traderD, "BUY", 7350, 125},
				{traderB, "BUY", 4120, 42},
			},
		},
		{
			input: CreateLaunchInput{
				Mode:                 "EVM_PERP_BACKED",
				Name:                 "HyperWave",
				Symbol:               "HYPE3X",
				Description:          "3x LONG HYPE perp-backed launch funneling 80% of fees into automated 24h perp cycles.",
				ImageURL:             "/tokens/hype3x.jpg",
				CreatorAddress:       traderA,
				InitialBuyUsdc:       2800,
				GraduationTargetUsdc: 50000,
				PerpMarketID:         hypeID,
				PerpDirection:        "LONG",
				PerpLeverage:         math.Min(3, hypeMax),
			},
			ageHours: 11,
			trades: []seedTrade{
				{traderB, "BUY", 5400, 540},
				{traderC, "BUY", 4300, 390},
				{traderD, "BUY", 6150, 210},
				{traderB, "SELL", 0.18, 110},
				{creator, "BUY", 4950, 35},
			},
		},
		{
			input: CreateLaunchInput{
				Mode:                 "EVM_CLASSIC_REWARDS",
				Name:                 "Aurelia Gold",
				Symbol:               "GOLDX",
				Description:          "Hourly Tether Gold (XAUT) holder airdrops powered by Lighter Core spot routing.",
				ImageURL:             "/tokens/goldx.jpg",
				CreatorAddress:       traderB,
				InitialBuyUsdc:       3100,
				GraduationTargetUsdc: 50000,
				RewardSpotMarketID:   xautID,
				RewardSymbol:         xautSym,
				RewardVenue:          "LIGHTER_CORE",
			},
			ageHours: 9,
			trades: []seedTrade{
				{traderA, "BUY", 4700, 460},
				{traderD, "BUY", 3850, 290},
				{traderC, "BUY", 5250, 145},
				{traderA, "BUY", 2680, 28},
			},
		},
		{
			input: CreateLaunchInput{
				Mode:                 "EVM_PERP_BACKED",
				Name:                 "Solana Velocity",
				Symbol:               "SOL10X",
				Description:          "High-beta 10x LONG SOL momentum token with zero-fee buyback and burn.",
				ImageURL:             "/tokens/sol10x.jpg",
				CreatorAddress:       traderC,
				InitialBuyUsdc:       1950,
				GraduationTargetUsdc: 50000,
				PerpMarketID:         solID,
				PerpDirection:        "LONG",
				PerpLeverage:         math.Min(10, solMax),
			},
			ageHours: 6,
			trades: []seedTrade{
				{traderD, "BUY", 3600, 310},
				{traderA, "BUY", 4150, 195},
				{traderB, "BUY", 2890, 82},
				{traderD, "SELL", 0.15, 22},
			},
		},
		{
			input: CreateLaunchInput{
				Mode:                 "EVM_CLASSIC_REWARDS",
				Name:                 "Lighter Yield",
				Symbol:               "LITY",
				Description:          "Automatic hourly LIT spot rewards streamed directly to Lighter Core holders.",
				ImageURL:             "/tokens/lity.jpg",
				CreatorAddress:       traderD,
				InitialBuyUsdc:       1650,
				GraduationTargetUsdc: 50000,
				RewardSpotMarketID:   litID,
				RewardSymbol:         litSym,
				RewardVenue:          "LIGHTER_CORE",
			},
			ageHours: 4,
			trades: []seedTrade{
				{creator, "BUY", 2950, 200},
				{traderB, "BUY", 2420, 115},
				{traderC, "BUY", 1980, 48},
			},
		},
		{
			input: CreateLaunchInput{
				Mode:                 "EVM_PERP_BACKED",
				Name:                 "Nasdaq Bear",
				Symbol:               "NDX5S",
				Description:          "Tactical 5x SHORT US100 perp-backed hedge token settled in Lighter Core USDC.",
				ImageURL:             "/tokens/ndx5s.jpg",
				CreatorAddress:       traderA,
				InitialBuyUsdc:       2200,
				GraduationTargetUsdc: 50000,
				PerpMarketID:         us100ID,
				PerpDirection:        "SHORT",
				PerpLeverage:         math.Min(5, us100Max),
			},
			ageHours:  3,
			startBump: 1.075,
			trades: []seedTrade{
				{traderC, "BUY", 3150, 155},
				{traderB, "BUY", 1840, 105},
				{traderC, "SELL", 0.72, 44},
				{traderB, "SELL", 0.45, 16},
			},
		},
	}

	for _, spec := range specs {
		created, err := e.CreateLaunch(spec.input)
		if err != nil {
			continue
		}
		launchCreatedAt := nowMs - spec.ageHours*3600*1000
		_, _ = e.db.Exec("UPDATE launches SET created_at=? WHERE id=?", launchCreatedAt, created.ID)

		// Align initial creation price point & optional initial buy trade timestamp
		_, _ = e.db.Exec("UPDATE price_points SET ts=? WHERE launch_id=?", launchCreatedAt, created.ID)
		_, _ = e.db.Exec("UPDATE trades SET created_at=? WHERE launch_id=?", launchCreatedAt+60_000, created.ID)
		if spec.startBump > 1 {
			_, _ = e.db.Exec("UPDATE price_points SET price_usdc = price_usdc * ? WHERE launch_id=?", spec.startBump, created.ID)
		}

		for _, st := range spec.trades {
			tradeAmt := st.amount
			if st.side == "SELL" {
				var bal float64
				_ = e.db.QueryRow("SELECT balance FROM holders WHERE launch_id=? AND LOWER(address)=LOWER(?)",
					created.ID, st.trader).Scan(&bal)
				if bal <= 1 {
					continue
				}
				tradeAmt = math.Floor(bal * st.amount)
				if tradeAmt <= 1 {
					continue
				}
			}
			res, _, err := e.ExecuteTrade(created.ID, TradeRequestInput{
				TraderAddress:  st.trader,
				Side:           st.side,
				Amount:         tradeAmt,
				MaxSlippageBps: 5000,
			})
			if err == nil && res != nil {
				ts := nowMs - st.minsAgo*60*1000
				if ts <= launchCreatedAt {
					ts = launchCreatedAt + 120_000
				}
				_, _ = e.db.Exec("UPDATE trades SET created_at=? WHERE id=?", ts, res.ID)
				_, _ = e.db.Exec(`UPDATE price_points SET ts=? WHERE id=(SELECT MAX(id) FROM price_points WHERE launch_id=?)`,
					ts, created.ID)
			}
		}
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLaunch(s rowScanner) (LaunchToken, error) {
	var l LaunchToken
	var img, web, tw, perpJ, rewJ sql.NullString
	var feeJ string
	var grad int

	err := s.Scan(
		&l.ID, &l.Mode, &l.Name, &l.Symbol, &l.Description, &img, &web, &tw,
		&l.CreatorAddress, &l.EvmTokenAddress, &l.CurveContractAddress, &l.ChainID,
		&l.MasterAccountIndex, &l.SubaccountIndex, &l.CoreMasterAddress, &l.SettlementMode, &l.VaultID,
		&l.MigrationStatus, &l.EvmPoolAddress, &l.EvmMigrationTx, &l.EvmMigratedAt, &l.EvmMigrationError,
		&l.TotalSupply, &l.CirculatingSupply, &l.VirtualUsdcReserve, &l.VirtualTokenReserve,
		&l.RealUsdcReserve, &l.GraduationTargetUsdc, &grad, &l.PriceUsdc, &l.MarketCapUsdc,
		&l.Volume24hUsdc, &l.TradesCount, &l.HoldersCount, &feeJ, &perpJ, &rewJ,
		&l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		return l, err
	}
	l.Graduated = grad != 0
	if img.Valid {
		l.ImageURL = &img.String
	}
	if web.Valid {
		l.Website = &web.String
	}
	if tw.Valid {
		l.Twitter = &tw.String
	}
	_ = json.Unmarshal([]byte(feeJ), &l.FeeSplit)
	if perpJ.Valid && perpJ.String != "" {
		var p PerpBackingConfig
		if json.Unmarshal([]byte(perpJ.String), &p) == nil {
			l.PerpBacking = &p
		}
	}
	if rewJ.Valid && rewJ.String != "" {
		var r SpotRewardsConfig
		if json.Unmarshal([]byte(rewJ.String), &r) == nil {
			l.SpotRewards = &r
		}
	}
	return l, nil
}

func marshalNullable(v any) sql.NullString {
	if v == nil {
		return sql.NullString{}
	}
	switch x := v.(type) {
	case *PerpBackingConfig:
		if x == nil {
			return sql.NullString{}
		}
	case *SpotRewardsConfig:
		if x == nil {
			return sql.NullString{}
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return sql.NullString{}
	}
	return sql.NullString{String: string(b), Valid: true}
}

func nullStr(s string) sql.NullString {
	s = strings.TrimSpace(s)
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func cleanTicker(s string, maxLen int) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(s)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			if b.Len() >= maxLen {
				break
			}
		}
	}
	return b.String()
}
