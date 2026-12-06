package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	wsReadTimeout        = 60 * time.Second
	wsWriteTimeout       = 8 * time.Second
	wsPingInterval       = 25 * time.Second
	wsUnwatchGrace       = 90 * time.Second
	maxRecentTradesCache = 80
	maxOrderBookDepth    = 25
)

type bookState struct {
	asks      map[string]float64 // priceStr -> size
	bids      map[string]float64
	offset    int64
	updatedAt int64
	lastPubAt time.Time
	hydrated  bool
}

type watchedMarket struct {
	refs       int
	unwatchTmr *time.Timer
	subscribed bool
}

type watchedAccount struct {
	address    string
	refs       int
	unwatchTmr *time.Timer
	lastPubAt  time.Time
}

type wsAccountFill struct {
	TxHash    string
	MarketID  int
	Price     float64
	SizeBase  float64
	UsdAmount float64
}

// LighterStream maintains a single shared upstream WebSocket to Lighter Mainnet:
// - Always subscribed to `market_stats/all` & `spot_market_stats/all`
// - Ref-counted on-demand `order_book/{id}` + `trade/{id}` subscriptions
// - Ref-counted on-demand `account_all/{accountIndex}` + `user_stats/{accountIndex}` subscriptions
//   so connected wallets get instant push positions, balances, fills, and chart lines.
type LighterStream struct {
	wsURL   string
	lighter *LighterClient
	candles *CandleStore
	hub     *EventHub

	connected atomic.Bool
	msgCount  atomic.Int64

	wakeCh chan struct{}

	mu              sync.RWMutex
	watched         map[int]*watchedMarket
	watchedAccounts map[int64]*watchedAccount
	acctWaiters     map[int64][]chan struct{}
	onAccountUpdate func(address string, accountIndex int64, fills []wsAccountFill)
	books           map[int]*bookState
	trades          map[int][]MarketTrade
	dirtyStats      map[int]bool
}

func NewLighterStream(wsURL string, lighter *LighterClient, candles *CandleStore, hub *EventHub) *LighterStream {
	if strings.TrimSpace(wsURL) == "" {
		wsURL = "wss://mainnet.zklighter.elliot.ai/stream"
	}
	return &LighterStream{
		wsURL:           wsURL,
		lighter:         lighter,
		candles:         candles,
		hub:             hub,
		wakeCh:          make(chan struct{}, 1),
		watched:         make(map[int]*watchedMarket),
		watchedAccounts: make(map[int64]*watchedAccount),
		acctWaiters:     make(map[int64][]chan struct{}),
		books:           make(map[int]*bookState),
		trades:          make(map[int][]MarketTrade),
		dirtyStats:      make(map[int]bool),
	}
}

func (s *LighterStream) SetAccountUpdateHook(fn func(address string, accountIndex int64, fills []wsAccountFill)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onAccountUpdate = fn
	s.mu.Unlock()
}

func (s *LighterStream) IsAccountWatched(accountIndex int64) bool {
	if s == nil || accountIndex <= 0 {
		return false
	}
	s.mu.RLock()
	_, ok := s.watchedAccounts[accountIndex]
	s.mu.RUnlock()
	return ok
}

// PinHotAccount permanently subscribes an active funded wallet to Lighter WS (bounded to 200 accounts)
// so Telegram bot commands (/start, /positions, /pnl) and Web portfolio reads always hit 0ms hot RAM.
func (s *LighterStream) PinHotAccount(address string, accountIndex int64) {
	if s == nil || accountIndex <= 0 || !evmAddrRe.MatchString(address) {
		return
	}
	low := strings.ToLower(strings.TrimSpace(address))
	if s.lighter != nil {
		s.lighter.RegisterAccountAddress(low, accountIndex)
	}
	s.mu.Lock()
	wa, ok := s.watchedAccounts[accountIndex]
	if ok {
		if wa.address == "" {
			wa.address = low
		}
		if wa.unwatchTmr != nil {
			wa.unwatchTmr.Stop()
			wa.unwatchTmr = nil
		}
		if wa.refs < 1 {
			wa.refs = 1
		}
		s.mu.Unlock()
		return
	}
	if len(s.watchedAccounts) >= 200 {
		s.mu.Unlock()
		return
	}
	s.watchedAccounts[accountIndex] = &watchedAccount{address: low, refs: 1}
	s.mu.Unlock()
	s.signalWake()
}

// WatchAccount increments the ref-count for an account's live account_all + user_stats WS channels.
func (s *LighterStream) WatchAccount(address string, accountIndex int64) func() {
	if s == nil || accountIndex <= 0 || !evmAddrRe.MatchString(address) {
		return func() {}
	}
	low := strings.ToLower(strings.TrimSpace(address))
	if s.lighter != nil {
		s.lighter.RegisterAccountAddress(low, accountIndex)
	}

	s.mu.Lock()
	wa, ok := s.watchedAccounts[accountIndex]
	if !ok {
		wa = &watchedAccount{address: low}
		s.watchedAccounts[accountIndex] = wa
	} else if wa.address == "" {
		wa.address = low
	}
	if wa.unwatchTmr != nil {
		wa.unwatchTmr.Stop()
		wa.unwatchTmr = nil
	}
	wa.refs++
	needWake := wa.refs == 1
	s.mu.Unlock()

	if needWake {
		s.signalWake()
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			cur, exists := s.watchedAccounts[accountIndex]
			if !exists {
				s.mu.Unlock()
				return
			}
			cur.refs--
			if cur.refs <= 0 {
				cur.refs = 0
				cur.unwatchTmr = time.AfterFunc(wsUnwatchGrace, func() {
					s.mu.Lock()
					w2, ok2 := s.watchedAccounts[accountIndex]
					if ok2 && w2.refs <= 0 {
						delete(s.watchedAccounts, accountIndex)
						s.mu.Unlock()
						s.signalWake()
						return
					}
					s.mu.Unlock()
				})
			}
			s.mu.Unlock()
		})
	}
}

// SubscribeAccountSignal registers a temporary one-shot wakeup channel triggered as soon as
// Lighter WS pushes any account_all or user_stats update for accountIndex.
func (s *LighterStream) SubscribeAccountSignal(accountIndex int64) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 4)
	if s == nil || accountIndex <= 0 {
		return ch, func() {}
	}
	s.mu.Lock()
	s.acctWaiters[accountIndex] = append(s.acctWaiters[accountIndex], ch)
	s.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			list := s.acctWaiters[accountIndex]
			out := list[:0]
			for _, c := range list {
				if c != ch {
					out = append(out, c)
				}
			}
			if len(out) == 0 {
				delete(s.acctWaiters, accountIndex)
			} else {
				s.acctWaiters[accountIndex] = out
			}
			s.mu.Unlock()
		})
	}
}

func (s *LighterStream) notifyAccountWaiters(accountIndex int64) {
	s.mu.RLock()
	waiters := append([]chan struct{}(nil), s.acctWaiters[accountIndex]...)
	s.mu.RUnlock()
	for _, ch := range waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (s *LighterStream) Start(ctx context.Context) {
	go s.runLoop(ctx)
	go s.runStatsBroadcastLoop(ctx)
}

func (s *LighterStream) Connected() bool {
	return s.connected.Load()
}

func (s *LighterStream) WatchedMarketsCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.watched)
}

// WatchMarket increments the ref-count for a market's live orderbook + trade WebSocket stream.
// Returns an idempotent release function.
func (s *LighterStream) WatchMarket(marketID int) func() {
	if s == nil || marketID < 0 {
		return func() {}
	}
	s.mu.Lock()
	wm, ok := s.watched[marketID]
	if !ok {
		wm = &watchedMarket{}
		s.watched[marketID] = wm
	}
	if wm.unwatchTmr != nil {
		wm.unwatchTmr.Stop()
		wm.unwatchTmr = nil
	}
	wm.refs++
	needWake := wm.refs == 1
	s.mu.Unlock()

	if needWake {
		s.signalWake()
		if s.candles != nil {
			s.candles.PrioritizeMarket(marketID)
		}
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			cur, exists := s.watched[marketID]
			if !exists {
				s.mu.Unlock()
				return
			}
			cur.refs--
			if cur.refs <= 0 {
				cur.refs = 0
				cur.unwatchTmr = time.AfterFunc(wsUnwatchGrace, func() {
					s.mu.Lock()
					w2, ok2 := s.watched[marketID]
					if ok2 && w2.refs <= 0 {
						delete(s.watched, marketID)
						s.mu.Unlock()
						s.signalWake()
						return
					}
					s.mu.Unlock()
				})
			}
			s.mu.Unlock()
		})
	}
}

func (s *LighterStream) signalWake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// GetOrderBook returns the live L2 orderbook snapshot from RAM, hydrating once from REST if cold.
func (s *LighterStream) GetOrderBook(ctx context.Context, marketID int) OrderBookSnapshot {
	if s == nil {
		return OrderBookSnapshot{MarketID: marketID}
	}
	s.mu.RLock()
	st := s.books[marketID]
	hasData := st != nil && (len(st.asks) > 0 || len(st.bids) > 0)
	var snap OrderBookSnapshot
	if hasData {
		snap = buildBookSnapshot(marketID, st)
	}
	s.mu.RUnlock()

	if hasData {
		return snap
	}

	// Cold cache: hydrate once from Lighter REST and cache in RAM
	if fetched, err := s.lighter.FetchOrderBookREST(ctx, marketID, maxOrderBookDepth); err == nil {
		s.mu.Lock()
		st2 := s.books[marketID]
		if st2 == nil {
			st2 = &bookState{asks: make(map[string]float64), bids: make(map[string]float64)}
			s.books[marketID] = st2
		}
		if !st2.hydrated && len(st2.asks) == 0 && len(st2.bids) == 0 {
			for _, a := range fetched.Asks {
				st2.asks[strconv.FormatFloat(a.Price, 'f', -1, 64)] = a.Size
			}
			for _, b := range fetched.Bids {
				st2.bids[strconv.FormatFloat(b.Price, 'f', -1, 64)] = b.Size
			}
			st2.updatedAt = fetched.UpdatedAt
			st2.hydrated = true
		}
		snap = buildBookSnapshot(marketID, st2)
		s.mu.Unlock()
		return snap
	}
	return OrderBookSnapshot{MarketID: marketID, UpdatedAt: time.Now().UnixMilli()}
}

// GetRecentTrades returns recent trades from RAM ring buffer, hydrating once from REST if cold.
func (s *LighterStream) GetRecentTrades(ctx context.Context, marketID int) []MarketTrade {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	list := s.trades[marketID]
	if len(list) > 0 {
		out := append([]MarketTrade(nil), list...)
		s.mu.RUnlock()
		return out
	}
	s.mu.RUnlock()

	if fetched, err := s.lighter.FetchRecentTradesREST(ctx, marketID, 40); err == nil && len(fetched) > 0 {
		s.mu.Lock()
		if len(s.trades[marketID]) == 0 {
			s.trades[marketID] = fetched
		}
		out := append([]MarketTrade(nil), s.trades[marketID]...)
		s.mu.Unlock()
		return out
	}
	return []MarketTrade{}
}

func (s *LighterStream) runLoop(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		err := s.runConnection(ctx)
		s.connected.Store(false)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("lighter ws disconnected: %v (reconnecting in %s)", err, backoff)
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (s *LighterStream) runConnection(ctx context.Context) error {
	dialer := websocket.Dialer{
		HandshakeTimeout: 12 * time.Second,
	}
	conn, _, err := dialer.DialContext(ctx, s.wsURL, nil)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()

	_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
	})

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Dedicated writer goroutine owns all socket writes
	writeErrCh := make(chan error, 1)
	go func() {
		applied := make(map[int]bool)
		appliedAccounts := make(map[int64]bool)
		// Subscribe to global market_stats/all (perps) and spot_market_stats/all (spot) immediately on connect
		if err := wsWriteJSON(conn, map[string]any{"type": "subscribe", "channel": "market_stats/all"}); err != nil {
			writeErrCh <- err
			return
		}
		if err := wsWriteJSON(conn, map[string]any{"type": "subscribe", "channel": "spot_market_stats/all"}); err != nil {
			writeErrCh <- err
			return
		}
		if err := s.syncWatchedChannels(conn, applied, appliedAccounts); err != nil {
			writeErrCh <- err
			return
		}
		ping := time.NewTicker(wsPingInterval)
		defer ping.Stop()

		for {
			select {
			case <-connCtx.Done():
				return
			case <-s.wakeCh:
				if err := s.syncWatchedChannels(conn, applied, appliedAccounts); err != nil {
					writeErrCh <- err
					return
				}
			case <-ping.C:
				if err := wsWriteJSON(conn, map[string]any{"type": "ping"}); err != nil {
					writeErrCh <- err
					return
				}
			}
		}
	}()

	// Dedicated reader goroutine
	readErrCh := make(chan error, 1)
	go func() {
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				readErrCh <- err
				return
			}
			_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
			s.handleFrame(payload)
		}
	}()

	s.connected.Store(true)
	log.Printf("lighter ws connected: %s", s.wsURL)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-writeErrCh:
		return fmt.Errorf("write: %w", err)
	case err := <-readErrCh:
		return fmt.Errorf("read: %w", err)
	}
}

func (s *LighterStream) syncWatchedChannels(conn *websocket.Conn, applied map[int]bool, appliedAccounts map[int64]bool) error {
	s.mu.RLock()
	desired := make(map[int]bool, len(s.watched))
	for mid := range s.watched {
		desired[mid] = true
	}
	desiredAccts := make(map[int64]bool, len(s.watchedAccounts))
	for accIdx := range s.watchedAccounts {
		desiredAccts[accIdx] = true
	}
	s.mu.RUnlock()

	for mid := range applied {
		if !desired[mid] {
			_ = wsWriteJSON(conn, map[string]any{"type": "unsubscribe", "channel": fmt.Sprintf("order_book/%d", mid)})
			_ = wsWriteJSON(conn, map[string]any{"type": "unsubscribe", "channel": fmt.Sprintf("trade/%d", mid)})
			delete(applied, mid)
		}
	}
	for mid := range desired {
		if !applied[mid] {
			if err := wsWriteJSON(conn, map[string]any{"type": "subscribe", "channel": fmt.Sprintf("order_book/%d", mid)}); err != nil {
				return err
			}
			if err := wsWriteJSON(conn, map[string]any{"type": "subscribe", "channel": fmt.Sprintf("trade/%d", mid)}); err != nil {
				return err
			}
			applied[mid] = true
		}
	}

	for accIdx := range appliedAccounts {
		if !desiredAccts[accIdx] {
			_ = wsWriteJSON(conn, map[string]any{"type": "unsubscribe", "channel": fmt.Sprintf("account_all/%d", accIdx)})
			_ = wsWriteJSON(conn, map[string]any{"type": "unsubscribe", "channel": fmt.Sprintf("user_stats/%d", accIdx)})
			delete(appliedAccounts, accIdx)
		}
	}
	for accIdx := range desiredAccts {
		if !appliedAccounts[accIdx] {
			if err := wsWriteJSON(conn, map[string]any{"type": "subscribe", "channel": fmt.Sprintf("account_all/%d", accIdx)}); err != nil {
				return err
			}
			if err := wsWriteJSON(conn, map[string]any{"type": "subscribe", "channel": fmt.Sprintf("user_stats/%d", accIdx)}); err != nil {
				return err
			}
			appliedAccounts[accIdx] = true
		}
	}
	return nil
}

func wsWriteJSON(conn *websocket.Conn, v any) error {
	if err := conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	return conn.WriteJSON(v)
}

func (s *LighterStream) handleFrame(payload []byte) {
	s.msgCount.Add(1)
	var env struct {
		Type    string `json:"type"`
		Channel string `json:"channel"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		return
	}
	if env.Type == "pong" || env.Type == "connected" || env.Type == "ping" {
		return
	}
	ch := strings.TrimSpace(env.Channel)
	switch {
	case ch == "market_stats:all" || ch == "spot_market_stats:all":
		s.handleMarketStats(payload)
	case strings.HasPrefix(ch, "order_book:"):
		mid, err := strconv.Atoi(strings.TrimPrefix(ch, "order_book:"))
		if err == nil {
			s.handleOrderBook(mid, env.Type, payload)
		}
	case strings.HasPrefix(ch, "trade:"):
		mid, err := strconv.Atoi(strings.TrimPrefix(ch, "trade:"))
		if err == nil {
			s.handleTrades(mid, payload)
		}
	case strings.HasPrefix(ch, "account_all:"):
		accIdx, err := strconv.ParseInt(strings.TrimPrefix(ch, "account_all:"), 10, 64)
		if err == nil && accIdx > 0 {
			s.handleAccountAll(accIdx, env.Type, payload)
		}
	case strings.HasPrefix(ch, "user_stats:"):
		accIdx, err := strconv.ParseInt(strings.TrimPrefix(ch, "user_stats:"), 10, 64)
		if err == nil && accIdx > 0 {
			s.handleUserStats(accIdx, env.Type, payload)
		}
	}
}

func (s *LighterStream) handleAccountAll(accountIndex int64, msgType string, payload []byte) {
	var msg struct {
		Positions map[string]struct {
			MarketID              int       `json:"market_id"`
			Symbol                string    `json:"symbol"`
			InitialMarginFraction flexFloat `json:"initial_margin_fraction"`
			Sign                  int       `json:"sign"`
			Position              flexFloat `json:"position"`
			AvgEntryPrice         flexFloat `json:"avg_entry_price"`
			PositionValue         flexFloat `json:"position_value"`
			UnrealizedPnl         flexFloat `json:"unrealized_pnl"`
			RealizedPnl           flexFloat `json:"realized_pnl"`
			LiquidationPrice      flexFloat `json:"liquidation_price"`
			AllocatedMargin       flexFloat `json:"allocated_margin"`
			MarginMode            int       `json:"margin_mode"`
		} `json:"positions"`
		Assets map[string]struct {
			Symbol        string    `json:"symbol"`
			AssetID       int       `json:"asset_id"`
			Balance       flexFloat `json:"balance"`
			LockedBalance flexFloat `json:"locked_balance"`
			MarginBalance flexFloat `json:"margin_balance"`
		} `json:"assets"`
		Trades map[string][]struct {
			TxHash    string    `json:"tx_hash"`
			MarketID  int       `json:"market_id"`
			Price     flexFloat `json:"price"`
			Size      flexFloat `json:"size"`
			UsdAmount flexFloat `json:"usd_amount"`
		} `json:"trades"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}

	positions := make([]CoreOnChainPosition, 0, len(msg.Positions))
	for _, p := range msg.Positions {
		sz := math.Abs(float64(p.Position))
		if sz <= 1e-10 {
			continue
		}
		side := "LONG"
		if p.Sign < 0 || float64(p.Position) < 0 {
			side = "SHORT"
		}
		imf := float64(p.InitialMarginFraction)
		lev := 1.0
		if imf > 0 {
			lev = math.Round((100.0/imf)*10) / 10
			if lev < 1 {
				lev = 1
			}
		}
		positions = append(positions, CoreOnChainPosition{
			MarketID:          p.MarketID,
			Symbol:            p.Symbol,
			Side:              side,
			SizeBase:          sz,
			AvgEntryPrice:     float64(p.AvgEntryPrice),
			PositionValueUsd:  math.Abs(float64(p.PositionValue)),
			UnrealizedPnlUsd:  float64(p.UnrealizedPnl),
			RealizedPnlUsd:    float64(p.RealizedPnl),
			LiquidationPrice:  float64(p.LiquidationPrice),
			AllocatedMargin:   float64(p.AllocatedMargin),
			InitialMarginFrac: imf,
			Leverage:          lev,
			MarginMode:        p.MarginMode,
		})
	}
	sort.Slice(positions, func(i, j int) bool { return positions[i].MarketID < positions[j].MarketID })

	var assets []CoreSpotAsset
	if msg.Assets != nil {
		assets = make([]CoreSpotAsset, 0, len(msg.Assets))
		for _, a := range msg.Assets {
			if float64(a.Balance) > 0 || float64(a.MarginBalance) > 0 {
				assets = append(assets, CoreSpotAsset{
					Symbol:        a.Symbol,
					AssetID:       a.AssetID,
					Balance:       float64(a.Balance),
					LockedBalance: float64(a.LockedBalance),
					MarginBalance: float64(a.MarginBalance),
				})
			}
		}
	}

	var fills []wsAccountFill
	for _, list := range msg.Trades {
		for _, tr := range list {
			if strings.TrimSpace(tr.TxHash) != "" {
				fills = append(fills, wsAccountFill{
					TxHash:    tr.TxHash,
					MarketID:  tr.MarketID,
					Price:     float64(tr.Price),
					SizeBase:  float64(tr.Size),
					UsdAmount: float64(tr.UsdAmount),
				})
			}
		}
	}

	addr, changed := s.lighter.ApplyWSAccountAll(accountIndex, positions, assets)
	s.notifyAccountWaiters(accountIndex)
	if addr != "" {
		s.dispatchAccountUpdate(addr, accountIndex, fills, strings.HasPrefix(msgType, "subscribed/") || changed || len(fills) > 0)
	}
}

func (s *LighterStream) handleUserStats(accountIndex int64, msgType string, payload []byte) {
	var msg struct {
		Stats struct {
			Collateral         flexFloat `json:"collateral"`
			PortfolioValue     flexFloat `json:"portfolio_value"`
			AvailableBalance   flexFloat `json:"available_balance"`
			AccountTradingMode *int      `json:"account_trading_mode"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	mode := 0
	hasMode := false
	if msg.Stats.AccountTradingMode != nil {
		mode = *msg.Stats.AccountTradingMode
		hasMode = true
	}
	addr, changed := s.lighter.ApplyWSUserStats(
		accountIndex,
		float64(msg.Stats.AvailableBalance),
		float64(msg.Stats.Collateral),
		float64(msg.Stats.PortfolioValue),
		mode,
		hasMode,
	)
	s.notifyAccountWaiters(accountIndex)
	if addr != "" {
		s.dispatchAccountUpdate(addr, accountIndex, nil, strings.HasPrefix(msgType, "subscribed/") || changed)
	}
}

func (s *LighterStream) dispatchAccountUpdate(address string, accountIndex int64, fills []wsAccountFill, immediate bool) {
	now := time.Now()
	s.mu.Lock()
	hook := s.onAccountUpdate
	wa := s.watchedAccounts[accountIndex]
	shouldPub := immediate
	if !shouldPub && wa != nil && now.Sub(wa.lastPubAt) >= 350*time.Millisecond {
		shouldPub = true
	}
	if shouldPub && wa != nil {
		wa.lastPubAt = now
	}
	s.mu.Unlock()

	if shouldPub && hook != nil {
		go hook(address, accountIndex, fills)
	}
}

type wsMarketStatItem struct {
	Symbol             string    `json:"symbol"`
	MarketID           int       `json:"market_id"`
	IndexPrice         flexFloat `json:"index_price"`
	MarkPrice          flexFloat `json:"mark_price"`
	MidPrice           flexFloat `json:"mid_price"`
	BestAskPrice       flexFloat `json:"best_ask_price"`
	BestBidPrice       flexFloat `json:"best_bid_price"`
	OpenInterestUsd    flexFloat `json:"open_interest_usd"`
	LastTradePrice     flexFloat `json:"last_trade_price"`
	CurrentFundingRate flexFloat `json:"current_funding_rate"`
	FundingRate        flexFloat `json:"funding_rate"`
	DailyQuoteVol      flexFloat `json:"daily_quote_token_volume"`
	DailyPriceLow      flexFloat `json:"daily_price_low"`
	DailyPriceHigh     flexFloat `json:"daily_price_high"`
	DailyPriceChange   flexFloat `json:"daily_price_change"`
}

func (s *LighterStream) handleMarketStats(payload []byte) {
	var msg struct {
		MarketStats     map[string]wsMarketStatItem `json:"market_stats"`
		SpotMarketStats map[string]wsMarketStatItem `json:"spot_market_stats"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	isSpotStats := len(msg.SpotMarketStats) > 0
	statsMap := msg.MarketStats
	if len(statsMap) == 0 {
		statsMap = msg.SpotMarketStats
	}
	if len(statsMap) == 0 {
		return
	}

	nowMs := time.Now().UnixMilli()
	updatedIDs := s.lighter.ApplyLiveMarketStats(statsMap, nowMs)
	if len(updatedIDs) == 0 {
		return
	}

	type liveTickJob struct {
		marketID int
		price    float64
		publish  bool
	}
	ticks := make([]liveTickJob, 0, len(statsMap))

	s.mu.Lock()
	for _, id := range updatedIDs {
		s.dirtyStats[id] = true
	}
	// Feed continuous mark/index price ticks into CandleStore for ALL markets (including quiet
	// watched markets like ZK or Spot SKY) so live candles move smoothly and roll over on schedule.
	for _, item := range statsMap {
		px := float64(item.MarkPrice)
		if isSpotStats && float64(item.IndexPrice) > 0 {
			px = float64(item.IndexPrice)
		}
		if px <= 0 {
			px = float64(item.IndexPrice)
		}
		if px <= 0 {
			px = float64(item.MidPrice)
		}
		if px <= 0 {
			px = float64(item.LastTradePrice)
		}
		if px > 0 {
			_, isWatched := s.watched[item.MarketID]
			ticks = append(ticks, liveTickJob{
				marketID: item.MarketID,
				price:    px,
				publish:  isWatched,
			})
		}
	}
	s.mu.Unlock()

	if s.candles != nil {
		for _, tk := range ticks {
			s.candles.ApplyLiveTick(tk.marketID, tk.price, 0, 0, nowMs, tk.publish)
		}
	}
}

func (s *LighterStream) handleOrderBook(marketID int, msgType string, payload []byte) {
	var msg struct {
		Offset    int64 `json:"offset"`
		OrderBook struct {
			Asks []struct {
				Price string `json:"price"`
				Size  string `json:"size"`
			} `json:"asks"`
			Bids []struct {
				Price string `json:"price"`
				Size  string `json:"size"`
			} `json:"bids"`
		} `json:"order_book"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}

	isSnapshot := strings.HasPrefix(msgType, "subscribed/")
	now := time.Now()
	nowMs := now.UnixMilli()

	s.mu.Lock()
	st := s.books[marketID]
	if st == nil || isSnapshot {
		st = &bookState{
			asks:     make(map[string]float64, len(msg.OrderBook.Asks)+8),
			bids:     make(map[string]float64, len(msg.OrderBook.Bids)+8),
			hydrated: true,
		}
		s.books[marketID] = st
	}
	for _, a := range msg.OrderBook.Asks {
		sz, _ := strconv.ParseFloat(a.Size, 64)
		if sz <= 1e-12 {
			delete(st.asks, a.Price)
		} else {
			st.asks[a.Price] = sz
		}
	}
	for _, b := range msg.OrderBook.Bids {
		sz, _ := strconv.ParseFloat(b.Size, 64)
		if sz <= 1e-12 {
			delete(st.bids, b.Price)
		} else {
			st.bids[b.Price] = sz
		}
	}
	st.offset = msg.Offset
	st.updatedAt = nowMs

	shouldPub := isSnapshot || now.Sub(st.lastPubAt) >= 150*time.Millisecond
	var snap OrderBookSnapshot
	if shouldPub {
		st.lastPubAt = now
		snap = buildBookSnapshot(marketID, st)
	}
	s.mu.Unlock()

	if shouldPub && s.hub != nil {
		s.hub.PublishTopic(fmt.Sprintf("market:%d", marketID), "ORDERBOOK_UPDATE", snap)
	}
}

type wsTradeRow struct {
	TradeID      int64     `json:"trade_id"`
	Type         string    `json:"type"`
	MarketID     int       `json:"market_id"`
	MarketSymbol string    `json:"market_symbol"`
	MarketKind   string    `json:"market_kind"`
	Size         flexFloat `json:"size"`
	Price        flexFloat `json:"price"`
	UsdAmount    flexFloat `json:"usd_amount"`
	IsMakerAsk   bool      `json:"is_maker_ask"`
	Timestamp    int64     `json:"timestamp"`
}

func (s *LighterStream) handleTrades(marketID int, payload []byte) {
	var msg struct {
		Trades            []wsTradeRow `json:"trades"`
		LiquidationTrades []wsTradeRow `json:"liquidation_trades"`
	}
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	all := make([]wsTradeRow, 0, len(msg.Trades)+len(msg.LiquidationTrades))
	all = append(all, msg.Trades...)
	all = append(all, msg.LiquidationTrades...)
	if len(all) == 0 {
		return
	}

	converted := make([]MarketTrade, 0, len(all))
	for _, r := range all {
		px := float64(r.Price)
		sz := float64(r.Size)
		if px <= 0 || sz <= 0 {
			continue
		}
		usd := float64(r.UsdAmount)
		if usd <= 0 {
			usd = px * sz
		}
		side := "SELL"
		if r.IsMakerAsk {
			// Maker was ask -> taker lifted ask -> BUY
			side = "BUY"
		}
		ts := r.Timestamp
		if ts <= 0 {
			ts = time.Now().UnixMilli()
		} else if ts < 1e12 {
			ts *= 1000
		}
		tType := r.Type
		if tType == "" {
			tType = "trade"
		}
		converted = append(converted, MarketTrade{
			TradeID:    r.TradeID,
			MarketID:   marketID,
			Symbol:     r.MarketSymbol,
			MarketKind: r.MarketKind,
			Side:       side,
			Price:      px,
			Size:       sz,
			UsdAmount:  usd,
			Type:       tType,
			Timestamp:  ts,
		})
	}
	if len(converted) == 0 {
		return
	}

	// Sort chronologically for candle tick accuracy
	sort.Slice(converted, func(i, j int) bool {
		if converted[i].Timestamp != converted[j].Timestamp {
			return converted[i].Timestamp < converted[j].Timestamp
		}
		return converted[i].TradeID < converted[j].TradeID
	})

	for _, tr := range converted {
		if s.candles != nil {
			s.candles.ApplyTradeVolume(marketID, tr.Price, tr.Size, tr.UsdAmount, tr.Timestamp, true)
		}
	}

	// Prepend newest first into RAM ring buffer, deduplicating by TradeID
	s.mu.Lock()
	existing := s.trades[marketID]
	seen := make(map[int64]bool, len(existing)+len(converted))
	for _, e := range existing {
		seen[e.TradeID] = true
	}
	fresh := make([]MarketTrade, 0, len(converted))
	for i := len(converted) - 1; i >= 0; i-- {
		tr := converted[i]
		if tr.TradeID > 0 && seen[tr.TradeID] {
			continue
		}
		seen[tr.TradeID] = true
		fresh = append(fresh, tr)
	}
	if len(fresh) > 0 {
		merged := append(fresh, existing...)
		if len(merged) > maxRecentTradesCache {
			merged = merged[:maxRecentTradesCache]
		}
		s.trades[marketID] = merged
	}
	s.mu.Unlock()

	if len(fresh) > 0 && s.hub != nil {
		s.hub.PublishTopic(fmt.Sprintf("market:%d", marketID), "MARKET_TRADE", map[string]any{
			"marketId": marketID,
			"trades":   fresh,
		})
	}
}

func (s *LighterStream) runStatsBroadcastLoop(ctx context.Context) {
	t := time.NewTicker(400 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.flushDirtyStats()
		}
	}
}

func (s *LighterStream) flushDirtyStats() {
	if s.hub == nil {
		return
	}
	s.mu.Lock()
	if len(s.dirtyStats) == 0 {
		s.mu.Unlock()
		return
	}
	ids := make([]int, 0, len(s.dirtyStats))
	for id := range s.dirtyStats {
		ids = append(ids, id)
	}
	s.dirtyStats = make(map[int]bool)
	s.mu.Unlock()

	perps, spots := s.lighter.SnapshotMarketsByIDs(ids)
	if len(perps) == 0 && len(spots) == 0 {
		return
	}
	s.hub.PublishTopic("markets", "MARKET_STATS", map[string]any{
		"perps": perps,
		"spots": spots,
	})
}

func buildBookSnapshot(marketID int, st *bookState) OrderBookSnapshot {
	type rawLvl struct {
		p float64
		s float64
	}
	asksRaw := make([]rawLvl, 0, len(st.asks))
	for ps, sz := range st.asks {
		if sz <= 1e-12 {
			continue
		}
		if p, err := strconv.ParseFloat(ps, 64); err == nil && p > 0 {
			asksRaw = append(asksRaw, rawLvl{p: p, s: sz})
		}
	}
	bidsRaw := make([]rawLvl, 0, len(st.bids))
	for ps, sz := range st.bids {
		if sz <= 1e-12 {
			continue
		}
		if p, err := strconv.ParseFloat(ps, 64); err == nil && p > 0 {
			bidsRaw = append(bidsRaw, rawLvl{p: p, s: sz})
		}
	}

	sort.Slice(asksRaw, func(i, j int) bool { return asksRaw[i].p < asksRaw[j].p })
	sort.Slice(bidsRaw, func(i, j int) bool { return bidsRaw[i].p > bidsRaw[j].p })

	if len(asksRaw) > maxOrderBookDepth {
		asksRaw = asksRaw[:maxOrderBookDepth]
	}
	if len(bidsRaw) > maxOrderBookDepth {
		bidsRaw = bidsRaw[:maxOrderBookDepth]
	}

	asks := make([]OrderBookLevel, 0, len(asksRaw))
	cumAsk := 0.0
	for _, a := range asksRaw {
		cumAsk += a.s
		asks = append(asks, OrderBookLevel{Price: a.p, Size: a.s, Total: cumAsk})
	}
	bids := make([]OrderBookLevel, 0, len(bidsRaw))
	cumBid := 0.0
	for _, b := range bidsRaw {
		cumBid += b.s
		bids = append(bids, OrderBookLevel{Price: b.p, Size: b.s, Total: cumBid})
	}

	var bestAsk, bestBid, mid, spreadBps float64
	if len(asks) > 0 {
		bestAsk = asks[0].Price
	}
	if len(bids) > 0 {
		bestBid = bids[0].Price
	}
	if bestAsk > 0 && bestBid > 0 {
		mid = (bestAsk + bestBid) / 2
		spreadBps = math.Max(0, ((bestAsk-bestBid)/mid)*10_000)
	} else if bestAsk > 0 {
		mid = bestAsk
	} else if bestBid > 0 {
		mid = bestBid
	}

	return OrderBookSnapshot{
		MarketID:  marketID,
		Asks:      asks,
		Bids:      bids,
		BestAsk:   bestAsk,
		BestBid:   bestBid,
		MidPrice:  mid,
		SpreadBps: spreadBps,
		Offset:    st.offset,
		UpdatedAt: st.updatedAt,
	}
}
