package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	preIPOSet = toSet(
		"SPCX", "ANT", "SPACEX", "ANTHROPIC", "OPENAI", "STRIPE", "SHEIN",
		"DATABRICKS", "ANDURIL", "XAI", "PERPLEXITY", "CURSOR", "KRAKEN",
		"DISCORD", "FIGMA", "CXMT", "UNITREE", "MINIMAX", "ZHIPU", "CBRS",
	)
	commSet = toSet(
		"XAU", "XAG", "XPD", "XPT", "XCU", "WTI", "BRENT", "BRENTOIL",
		"USOIL", "UKOIL", "NATGAS", "GOLD", "SILVER", "COPPER", "OIL", "URA",
	)
	eqSet = toSet(
		"TSLA", "NVDA", "AAPL", "MSFT", "META", "GOOG", "GOOGL", "AMZN",
		"COIN", "HOOD", "MSTR", "CRCL", "PLTR", "NFLX", "AMD", "INTC",
		"SPY", "QQQ", "IWM", "SOXS", "SOXL", "EWY", "US100", "US500", "US10Y",
		"MU", "SKHY", "SKHYNIXUSD", "HYUNDAIUSD", "SAMSUNGUSD", "SNDK", "NBIS",
		"DRAM", "DRV", "IBM", "MRVL", "BABA", "ORCL", "TSM", "MRNA", "RKLB",
		"TTWO", "DELL", "AVGO", "XIAOMI", "TENCENT", "KIOXIA", "ASML", "NOW",
		"GEV", "QCOM", "ARM", "WDC", "SMIC", "IREN", "CRWV", "KORU", "TUR30",
		"BB", "GME", "AMC", "RDDT", "BMNR", "AAOI", "ASELS",
	)
	fxRe = regexp.MustCompile(`^(EUR|GBP|JPY|CHF|AUD|NZD|CAD|KRW|CNH|CNY|MXN|SGD|HKD|TRY|ZAR|SEK|NOK)(USD)?$|^(USD)(JPY|CHF|CAD|KRW|CNH|MXN|SGD|HKD|TRY|ZAR|SEK|NOK)$`)

	resSeconds = map[string]int64{
		"1m": 60, "5m": 300, "15m": 900, "1h": 3600, "4h": 14400, "1d": 86400,
	}
)

func toSet(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}

func classifyPerp(sym string) string {
	s := strings.ToUpper(sym)
	if preIPOSet[s] {
		return "PRE_IPO"
	}
	if commSet[s] {
		return "COMMODITIES"
	}
	if fxRe.MatchString(s) {
		return "FOREX"
	}
	if eqSet[s] {
		return "EQUITIES"
	}
	return "CRYPTO"
}

type SyncStatus struct {
	Source              string  `json:"source"`
	PerpsCount          int     `json:"perpsCount"`
	SpotsCount          int     `json:"spotsCount"`
	WSConnected         bool    `json:"wsConnected"`
	WatchedMarkets      int     `json:"watchedMarkets"`
	CandleMarketsCached int64   `json:"candleMarketsCached"`
	LastSyncedAt        int64   `json:"lastSyncedAt"`
	LastError           *string `json:"lastError"`
}

type EvmRPCStatus struct {
	Configured        bool              `json:"configured"`
	Reachable         bool              `json:"reachable"`
	ChainID           int               `json:"chainId"`
	LatestBlock       *int64            `json:"latestBlock"`
	RPCURL            string            `json:"rpcUrl"`
	ExplorerURL       string            `json:"explorerUrl"`
	FaucetURL         string            `json:"faucetUrl"`
	Mode              string            `json:"mode"`
	Predeploys        map[string]string `json:"predeploys"`
	DeployedContracts any               `json:"deployedContracts"`
}

type candleCacheEntry struct {
	ts      time.Time
	candles []LighterCandle
}

type TransferFeeInfo struct {
	TransferFeeUSDC float64 `json:"transfer_fee_usdc"`
	RawFee          int64   `json:"transfer_fee_raw"`
}

type CoreSpotAsset struct {
	Symbol        string  `json:"symbol"`
	AssetID       int     `json:"assetId"`
	Balance       float64 `json:"balance"`
	LockedBalance float64 `json:"lockedBalance"`
	MarginBalance float64 `json:"marginBalance"`
}

type CoreOnChainPosition struct {
	MarketID          int     `json:"marketId"`
	Symbol            string  `json:"symbol"`
	Side              string  `json:"side"` // LONG | SHORT
	SizeBase          float64 `json:"sizeBase"`
	AvgEntryPrice     float64 `json:"avgEntryPrice"`
	PositionValueUsd  float64 `json:"positionValueUsd"`
	UnrealizedPnlUsd  float64 `json:"unrealizedPnlUsd"`
	RealizedPnlUsd    float64 `json:"realizedPnlUsd"`
	LiquidationPrice  float64 `json:"liquidationPrice"`
	AllocatedMargin   float64 `json:"allocatedMargin"`
	InitialMarginFrac float64 `json:"initialMarginFrac"`
	Leverage          float64 `json:"leverage"`
	MarginMode        int     `json:"marginMode"` // 0 = Cross, 1 = Isolated
}

type CoreAccountSnapshot struct {
	Found              bool                  `json:"found"`
	Source             string                `json:"source"`
	AccountIndex       int64                 `json:"accountIndex"`
	AccountTradingMode int                   `json:"accountTradingMode"` // 0 = Classic/Simple, 1 = Unified Trading Account (UTA)
	AvailableUsdc      float64               `json:"availableUsdc"`
	CollateralUsdc   float64               `json:"collateralUsdc"`
	TotalAssetValue  float64               `json:"totalAssetValue"`
	OpenPerpsCount   int                   `json:"openPerpsCount"`
	PendingOrders    int                   `json:"pendingOrders"`
	SpotAssets       []CoreSpotAsset       `json:"spotAssets"`
	Positions        []CoreOnChainPosition `json:"positions"`
}

type EvmOnChainBalance struct {
	Reachable bool    `json:"reachable"`
	Eth       float64 `json:"eth"`
	WUsdc     float64 `json:"wUsdc"`
}

type coreAccCacheEntry struct {
	ts     time.Time
	wsLive bool
	snap   CoreAccountSnapshot
}

type evmBalCacheEntry struct {
	ts  time.Time
	bal EvmOnChainBalance
}

type LighterClient struct {
	cfg     Config
	http    *http.Client
	candles *CandleStore
	stream  *LighterStream
	hub     *EventHub

	mu              sync.RWMutex
	perps           []LighterPerpMarket
	spots           []LighterSpotMarket
	evmTokens       []EvmEcosystemToken
	perpIdx         map[int]int
	spotIdx         map[int]int
	funding         []FundingRateItem
	fundingByID     map[int]float64
	source          string
	lastSyncedAt    int64
	lastErr         string
	onNewMarkets    func(perps []LighterPerpMarket, spots []LighterSpotMarket)
	lastUnknownSync time.Time

	candleMu    sync.RWMutex
	candleCache map[string]candleCacheEntry

	acctMu       sync.RWMutex
	coreCache    map[string]coreAccCacheEntry
	acctByIndex  map[int64]string // accountIndex -> lowercase L1 address
	evmBalCache  map[string]evmBalCacheEntry
	evmFailUntil time.Time
	coreInFlight map[string]chan struct{}
	evmInFlight  map[string]chan struct{}

	rpcMu        sync.Mutex
	rpcReachable bool
	rpcBlock     *int64
	rpcCheckedAt time.Time
}

func NewLighterClient(cfg Config) *LighterClient {
	c := &LighterClient{
		cfg: cfg,
		http: &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        128,
				MaxIdleConnsPerHost: 64,
				IdleConnTimeout:     90 * time.Second,
				ForceAttemptHTTP2:   true,
			},
		},
		perps:        fallbackPerps(),
		spots:        fallbackSpots(),
		evmTokens:    fallbackEvmTokens(cfg),
		perpIdx:      make(map[int]int),
		spotIdx:      make(map[int]int),
		fundingByID:  make(map[int]float64),
		source:       "FALLBACK_SNAPSHOT",
		candleCache:  make(map[string]candleCacheEntry),
		coreCache:    make(map[string]coreAccCacheEntry),
		acctByIndex:  make(map[int64]string),
		evmBalCache:  make(map[string]evmBalCacheEntry),
		coreInFlight: make(map[string]chan struct{}),
		evmInFlight:  make(map[string]chan struct{}),
	}
	c.rebuildIndexesLocked()
	return c
}

func (c *LighterClient) AttachRealtime(candles *CandleStore, stream *LighterStream) {
	c.candles = candles
	c.stream = stream
}

// AttachDiscoveryHooks connects real-time SSE broadcasting and background asset/emoji
// warming whenever Lighter lists a new Perp or Spot market.
func (c *LighterClient) AttachDiscoveryHooks(hub *EventHub, onNew func(perps []LighterPerpMarket, spots []LighterSpotMarket)) {
	c.mu.Lock()
	c.hub = hub
	c.onNewMarkets = onNew
	c.mu.Unlock()
}

func (c *LighterClient) rebuildIndexesLocked() {
	c.perpIdx = make(map[int]int, len(c.perps))
	for i := range c.perps {
		c.perpIdx[c.perps[i].MarketID] = i
	}
	c.spotIdx = make(map[int]int, len(c.spots))
	for i := range c.spots {
		c.spotIdx[c.spots[i].MarketID] = i
	}
}

type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = 0
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		v, _ := strconv.ParseFloat(s, 64)
		*f = flexFloat(v)
		return nil
	}
	var v float64
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*f = flexFloat(v)
	return nil
}

type rawOrderBookDetail struct {
	Symbol       string    `json:"symbol"`
	MarketID     int       `json:"market_id"`
	BaseAssetID  int       `json:"base_asset_id"`
	QuoteAssetID int       `json:"quote_asset_id"`
	Status       string    `json:"status"`
	TakerFee     flexFloat `json:"taker_fee"`
	MakerFee     flexFloat `json:"maker_fee"`
	MinBase      flexFloat `json:"min_base_amount"`
	MinQuote     flexFloat `json:"min_quote_amount"`
	SizeDec      int       `json:"size_decimals"`
	PriceDec     int       `json:"price_decimals"`
	MinIMF       flexFloat `json:"min_initial_margin_fraction"`
	DefaultIMF   flexFloat `json:"default_initial_margin_fraction"`
	MarkPrice    flexFloat `json:"mark_price"`
	IndexPrice   flexFloat `json:"index_price"`
	LastPrice    flexFloat `json:"last_trade_price"`
	DailyChange  flexFloat `json:"daily_price_change"`
	DailyVol     flexFloat `json:"daily_quote_token_volume"`
	OIUsd        flexFloat `json:"open_interest_usd"`
}

type rawOrderBookResp struct {
	Perps []rawOrderBookDetail `json:"order_book_details"`
	Spots []rawOrderBookDetail `json:"spot_order_book_details"`
}

type rawAssetResp struct {
	Assets []struct {
		AssetID     int       `json:"asset_id"`
		Symbol      string    `json:"symbol"`
		MinTransfer flexFloat `json:"min_transfer_amount"`
	} `json:"asset_details"`
}

type rawFundingResp struct {
	Rates []struct {
		MarketID int       `json:"market_id"`
		Exchange string    `json:"exchange"`
		Symbol   string    `json:"symbol"`
		Rate     flexFloat `json:"rate"`
	} `json:"funding_rates"`
}

func (c *LighterClient) SyncOnce(ctx context.Context) {
	var ob rawOrderBookResp
	var assets rawAssetResp
	var fund rawFundingResp
	var obErr error

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		obErr = c.getJSON(ctx, c.cfg.LighterAPIBase+"/api/v1/orderBookDetails?filter=all", &ob)
	}()
	go func() {
		defer wg.Done()
		_ = c.getJSON(ctx, c.cfg.LighterAPIBase+"/api/v1/assetDetails", &assets)
	}()
	go func() {
		defer wg.Done()
		_ = c.getJSON(ctx, c.cfg.LighterAPIBase+"/api/v1/funding-rates", &fund)
	}()
	wg.Wait()

	if obErr != nil {
		c.mu.Lock()
		c.lastErr = obErr.Error()
		c.mu.Unlock()
		return
	}

	minTxBySym := make(map[string]float64, len(assets.Assets))
	for _, a := range assets.Assets {
		minTxBySym[strings.ToUpper(a.Symbol)] = float64(a.MinTransfer)
	}

	fundingMap := make(map[int]float64, len(fund.Rates))
	fundingItems := make([]FundingRateItem, 0, len(fund.Rates))
	for _, f := range fund.Rates {
		// REST /api/v1/funding-rates reports 8-hour decimal rate (e.g. 0.000096 = 0.0096% / 8h = 0.0012% / 1h).
		// Normalize to 1-hour percentage (e.g. 0.0012 = 0.0012%/hr) to match WS current_funding_rate identically.
		rate1hPct := (float64(f.Rate) / 8.0) * 100.0
		// Prefer lighter exchange rate if multiple rows exist for a market
		if _, exists := fundingMap[f.MarketID]; !exists || strings.EqualFold(f.Exchange, "lighter") {
			fundingMap[f.MarketID] = rate1hPct
		}
		if strings.EqualFold(f.Exchange, "lighter") || f.Exchange == "" {
			fundingItems = append(fundingItems, FundingRateItem{
				MarketID: f.MarketID,
				Symbol:   f.Symbol,
				Exchange: f.Exchange,
				Rate:     rate1hPct,
				AprPct:   rate1hPct * 24 * 365,
			})
		}
	}
	if len(fundingItems) == 0 && len(fund.Rates) > 0 {
		seen := make(map[int]bool, len(fund.Rates))
		for _, f := range fund.Rates {
			if seen[f.MarketID] {
				continue
			}
			seen[f.MarketID] = true
			rate1hPct := (float64(f.Rate) / 8.0) * 100.0
			fundingItems = append(fundingItems, FundingRateItem{
				MarketID: f.MarketID,
				Symbol:   f.Symbol,
				Exchange: f.Exchange,
				Rate:     rate1hPct,
				AprPct:   rate1hPct * 24 * 365,
			})
		}
	}

	nowMs := time.Now().UnixMilli()
	var perps []LighterPerpMarket
	for _, m := range ob.Perps {
		if m.Status != "active" || m.Symbol == "" {
			continue
		}
		imf := float64(m.MinIMF)
		if imf <= 0 {
			imf = float64(m.DefaultIMF)
		}
		if imf <= 0 {
			imf = 1000
		}
		maxLev := int(math.Floor(10_000 / math.Max(200, imf)))
		if maxLev < 1 {
			maxLev = 1
		}
		if maxLev > 50 {
			maxLev = 50
		}
		mark := float64(m.MarkPrice)
		if mark <= 0 {
			mark = float64(m.LastPrice)
		}
		idx := float64(m.IndexPrice)
		if idx <= 0 {
			idx = mark
		}
		last := float64(m.LastPrice)
		if last <= 0 {
			last = mark
		}
		minQ := float64(m.MinQuote)
		if minQ <= 0 {
			minQ = 10
		}
		perps = append(perps, LighterPerpMarket{
			MarketID:         m.MarketID,
			Symbol:           m.Symbol,
			Category:         classifyPerp(m.Symbol),
			Status:           m.Status,
			MarkPrice:        mark,
			IndexPrice:       idx,
			LastTradePrice:   last,
			FundingRate:      fundingMap[m.MarketID],
			DailyPriceChange: float64(m.DailyChange),
			DailyQuoteVolume: float64(m.DailyVol),
			OpenInterestUsd:  float64(m.OIUsd),
			MaxLeverage:      maxLev,
			TakerFeeBps:      int(math.Round(float64(m.TakerFee) * 100)),
			MakerFeeBps:      int(math.Round(float64(m.MakerFee) * 100)),
			MinBaseAmount:    float64(m.MinBase),
			MinQuoteAmount:   minQ,
			SizeDecimals:     m.SizeDec,
			PriceDecimals:    m.PriceDec,
			UpdatedAt:        nowMs,
		})
	}
	sort.Slice(perps, func(i, j int) bool { return perps[i].DailyQuoteVolume > perps[j].DailyQuoteVolume })

	var spots []LighterSpotMarket
	for _, m := range ob.Spots {
		if m.Status != "active" || m.Symbol == "" {
			continue
		}
		base, quote := m.Symbol, "USDC"
		if parts := strings.SplitN(m.Symbol, "/", 2); len(parts) == 2 {
			base, quote = parts[0], parts[1]
		}
		spots = append(spots, LighterSpotMarket{
			MarketID:          m.MarketID,
			Symbol:            m.Symbol,
			BaseSymbol:        base,
			QuoteSymbol:       quote,
			BaseAssetID:       m.BaseAssetID,
			QuoteAssetID:      m.QuoteAssetID,
			Status:            m.Status,
			LastTradePrice:    float64(m.LastPrice),
			DailyPriceChange:  float64(m.DailyChange),
			DailyQuoteVolume:  float64(m.DailyVol),
			SizeDecimals:      m.SizeDec,
			PriceDecimals:     m.PriceDec,
			MinBaseAmount:     float64(m.MinBase),
			MinQuoteAmount:    float64(m.MinQuote),
			Venue:             "LIGHTER_CORE",
			MinTransferAmount: minTxBySym[strings.ToUpper(base)],
			UpdatedAt:         nowMs,
		})
	}
	sort.Slice(spots, func(i, j int) bool { return spots[i].DailyQuoteVolume > spots[j].DailyQuoteVolume })

	var newPerps []LighterPerpMarket
	var newSpots []LighterSpotMarket
	var hub *EventHub
	var onNew func([]LighterPerpMarket, []LighterSpotMarket)
	var candles *CandleStore

	c.mu.Lock()
	wasLive := c.source == "LIVE_LIGHTER_MAINNET"
	if len(perps) > 0 {
		// Preserve fresher WS bid/ask/mid/funding if already populated and detect newly listed perps.
		for i := range perps {
			if oldIdx, ok := c.perpIdx[perps[i].MarketID]; ok && oldIdx < len(c.perps) {
				old := c.perps[oldIdx]
				if perps[i].MidPrice == 0 && old.MidPrice > 0 {
					perps[i].MidPrice = old.MidPrice
				}
				if perps[i].BestBidPrice == 0 && old.BestBidPrice > 0 {
					perps[i].BestBidPrice = old.BestBidPrice
				}
				if perps[i].BestAskPrice == 0 && old.BestAskPrice > 0 {
					perps[i].BestAskPrice = old.BestAskPrice
				}
				if perps[i].FundingRate == 0 && old.FundingRate != 0 {
					perps[i].FundingRate = old.FundingRate
				}
			} else if wasLive {
				newPerps = append(newPerps, perps[i])
			}
		}
		c.perps = perps
	}
	if len(spots) > 0 {
		for i := range spots {
			if oldIdx, ok := c.spotIdx[spots[i].MarketID]; ok && oldIdx < len(c.spots) {
				old := c.spots[oldIdx]
				if spots[i].MidPrice == 0 && old.MidPrice > 0 {
					spots[i].MidPrice = old.MidPrice
				}
				if spots[i].IndexPrice == 0 && old.IndexPrice > 0 {
					spots[i].IndexPrice = old.IndexPrice
				}
				if spots[i].BestBidPrice == 0 && old.BestBidPrice > 0 {
					spots[i].BestBidPrice = old.BestBidPrice
				}
				if spots[i].BestAskPrice == 0 && old.BestAskPrice > 0 {
					spots[i].BestAskPrice = old.BestAskPrice
				}
			} else if wasLive {
				newSpots = append(newSpots, spots[i])
			}
		}
		c.spots = spots
	}
	if len(fundingMap) > 0 {
		c.fundingByID = fundingMap
		c.funding = fundingItems
	}
	c.rebuildIndexesLocked()
	c.lastSyncedAt = nowMs
	c.source = "LIVE_LIGHTER_MAINNET"
	c.lastErr = ""
	hub = c.hub
	onNew = c.onNewMarkets
	candles = c.candles
	c.mu.Unlock()

	if len(newPerps) > 0 || len(newSpots) > 0 {
		perpSyms := make([]string, 0, len(newPerps))
		for _, p := range newPerps {
			perpSyms = append(perpSyms, fmt.Sprintf("%s#%d(%dx)", p.Symbol, p.MarketID, p.MaxLeverage))
			if candles != nil {
				candles.PrioritizeMarket(p.MarketID)
			}
		}
		spotSyms := make([]string, 0, len(newSpots))
		for _, s := range newSpots {
			spotSyms = append(spotSyms, fmt.Sprintf("%s#%d", s.Symbol, s.MarketID))
			if candles != nil {
				candles.PrioritizeMarket(s.MarketID)
			}
		}
		log.Printf("lighter auto-discovery: +%d new perps %v, +%d new spots %v", len(newPerps), perpSyms, len(newSpots), spotSyms)

		if hub != nil {
			payload := map[string]any{}
			if len(newPerps) > 0 {
				payload["perps"] = newPerps
			}
			if len(newSpots) > 0 {
				payload["spots"] = newSpots
			}
			hub.PublishTopic("markets", "MARKET_STATS", payload)
		}
		if onNew != nil {
			go onNew(newPerps, newSpots)
		}
	}

	go c.SyncEvmEcosystemTokens(context.Background())
}

func (c *LighterClient) StartPolling(ctx context.Context) {
	go func() {
		t := time.NewTicker(c.cfg.SyncInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				c.SyncOnce(ctx)
			}
		}
	}()
}

func (c *LighterClient) GetPerps() []LighterPerpMarket {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]LighterPerpMarket, len(c.perps))
	copy(out, c.perps)
	return out
}

func (c *LighterClient) GetSpots() []LighterSpotMarket {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]LighterSpotMarket, len(c.spots))
	copy(out, c.spots)
	return out
}

func (c *LighterClient) GetFundingRates() []FundingRateItem {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]FundingRateItem, len(c.funding))
	copy(out, c.funding)
	return out
}

// ApplyLiveMarketStats merges real-time WebSocket `market_stats:all` and `spot_market_stats:all` deltas into RAM in O(1) per market.
func (c *LighterClient) ApplyLiveMarketStats(stats map[string]wsMarketStatItem, nowMs int64) []int {
	c.mu.Lock()

	changed := make([]int, 0, len(stats))
	hasUnknownActive := false
	for _, st := range stats {
		if idx, ok := c.perpIdx[st.MarketID]; ok && idx < len(c.perps) {
			p := &c.perps[idx]
			if v := float64(st.MarkPrice); v > 0 {
				p.MarkPrice = v
			}
			if v := float64(st.IndexPrice); v > 0 {
				p.IndexPrice = v
			}
			if v := float64(st.MidPrice); v > 0 {
				p.MidPrice = v
			}
			if v := float64(st.LastTradePrice); v > 0 {
				p.LastTradePrice = v
			}
			if v := float64(st.BestBidPrice); v > 0 {
				p.BestBidPrice = v
			}
			if v := float64(st.BestAskPrice); v > 0 {
				p.BestAskPrice = v
			}
			if v := float64(st.OpenInterestUsd); v > 0 {
				p.OpenInterestUsd = v
			}
			if v := float64(st.DailyQuoteVol); v > 0 {
				p.DailyQuoteVolume = v
			}
			if v := float64(st.DailyPriceHigh); v > 0 {
				p.DailyHigh = v
			}
			if v := float64(st.DailyPriceLow); v > 0 {
				p.DailyLow = v
			}
			if st.DailyPriceChange != 0 {
				p.DailyPriceChange = float64(st.DailyPriceChange)
			}
			fr := float64(st.CurrentFundingRate)
			if fr == 0 {
				fr = float64(st.FundingRate)
			}
			if fr != 0 {
				// Lighter WS reports funding rate as percentage string like "0.0012" (0.0012% per hr or raw)
				p.FundingRate = fr
				c.fundingByID[st.MarketID] = fr
			}
			p.UpdatedAt = nowMs
			changed = append(changed, st.MarketID)
			continue
		}
		if idx, ok := c.spotIdx[st.MarketID]; ok && idx < len(c.spots) {
			sp := &c.spots[idx]
			if v := float64(st.BestBidPrice); v > 0 {
				sp.BestBidPrice = v
			}
			if v := float64(st.BestAskPrice); v > 0 {
				sp.BestAskPrice = v
			}
			if v := float64(st.IndexPrice); v > 0 {
				sp.IndexPrice = v
			}
			if v := float64(st.MidPrice); v > 0 {
				sp.MidPrice = v
			} else if sp.BestBidPrice > 0 && sp.BestAskPrice > 0 {
				sp.MidPrice = (sp.BestBidPrice + sp.BestAskPrice) / 2
			}
			// Keep LastTradePrice populated cleanly with live mid/trade price for legacy readers
			if sp.MidPrice > 0 {
				sp.LastTradePrice = sp.MidPrice
			} else if v := float64(st.LastTradePrice); v > 0 {
				sp.LastTradePrice = v
			}
			if v := float64(st.DailyQuoteVol); v > 0 {
				sp.DailyQuoteVolume = v
			}
			if v := float64(st.DailyPriceHigh); v > 0 {
				sp.DailyHigh = v
			}
			if v := float64(st.DailyPriceLow); v > 0 {
				sp.DailyLow = v
			}
			if st.DailyPriceChange != 0 {
				sp.DailyPriceChange = float64(st.DailyPriceChange)
			}
			sp.UpdatedAt = nowMs
			changed = append(changed, st.MarketID)
			continue
		}
		// Unknown market_id emitting live price ticks on Lighter WS -> likely a brand-new Perp/Spot listing!
		if st.MarketID > 0 && (float64(st.MarkPrice) > 0 || float64(st.IndexPrice) > 0 || float64(st.MidPrice) > 0 || float64(st.LastTradePrice) > 0) {
			hasUnknownActive = true
		}
	}
	if len(changed) > 0 {
		c.lastSyncedAt = nowMs
		if c.source == "FALLBACK_SNAPSHOT" {
			c.source = "LIVE_LIGHTER_MAINNET"
		}
	}
	triggerDiscoverySync := false
	if hasUnknownActive && c.source == "LIVE_LIGHTER_MAINNET" && c.cfg.LighterAPIBase != "" && time.Since(c.lastUnknownSync) >= 30*time.Second {
		c.lastUnknownSync = time.Now()
		triggerDiscoverySync = true
	}
	c.mu.Unlock()

	if triggerDiscoverySync {
		go func() {
			sCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			c.SyncOnce(sCtx)
		}()
	}
	return changed
}

func (c *LighterClient) SnapshotMarketsByIDs(ids []int) ([]LighterPerpMarket, []LighterSpotMarket) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var perps []LighterPerpMarket
	var spots []LighterSpotMarket
	for _, id := range ids {
		if idx, ok := c.perpIdx[id]; ok && idx < len(c.perps) {
			perps = append(perps, c.perps[idx])
		} else if idx, ok := c.spotIdx[id]; ok && idx < len(c.spots) {
			spots = append(spots, c.spots[idx])
		}
	}
	return perps, spots
}

func (c *LighterClient) FindPerpByID(id int) *LighterPerpMarket {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if idx, ok := c.perpIdx[id]; ok && idx < len(c.perps) {
		cp := c.perps[idx]
		return &cp
	}
	return nil
}

func (c *LighterClient) FindPerpBySymbol(sym string) *LighterPerpMarket {
	u := strings.ToUpper(strings.TrimSpace(sym))
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, p := range c.perps {
		if strings.ToUpper(p.Symbol) == u {
			cp := p
			return &cp
		}
	}
	return nil
}

func (c *LighterClient) FindSpotByID(id int) *LighterSpotMarket {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if idx, ok := c.spotIdx[id]; ok && idx < len(c.spots) {
		cp := c.spots[idx]
		return &cp
	}
	return nil
}

func (c *LighterClient) FindSpotByBase(sym string) *LighterSpotMarket {
	u := strings.ToUpper(strings.TrimSpace(sym))
	u = strings.TrimSuffix(u, "/USDC")
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, s := range c.spots {
		if strings.ToUpper(s.BaseSymbol) == u || strings.ToUpper(s.Symbol) == u {
			cp := s
			return &cp
		}
	}
	return nil
}

func (c *LighterClient) Status() SyncStatus {
	c.mu.RLock()
	var errPtr *string
	if c.lastErr != "" {
		e := c.lastErr
		errPtr = &e
	}
	st := SyncStatus{
		Source:       c.source,
		PerpsCount:   len(c.perps),
		SpotsCount:   len(c.spots),
		LastSyncedAt: c.lastSyncedAt,
		LastError:    errPtr,
	}
	c.mu.RUnlock()

	if c.stream != nil {
		st.WSConnected = c.stream.Connected()
		st.WatchedMarkets = c.stream.WatchedMarketsCount()
	}
	if c.candles != nil {
		st.CandleMarketsCached = c.candles.CachedMarketsCount()
	}
	return st
}

func (c *LighterClient) GetCandles(ctx context.Context, marketID int, res string, countBack int) ([]LighterCandle, error) {
	return c.GetCandlesBefore(ctx, marketID, res, countBack, 0)
}

func (c *LighterClient) GetCandlesBundle(ctx context.Context, marketID int, countBack int) map[string][]LighterCandle {
	if c.candles != nil {
		return c.candles.GetCandlesBundle(ctx, marketID, countBack)
	}
	out := make(map[string][]LighterCandle, len(supportedCandleTFs))
	for _, tf := range supportedCandleTFs {
		if rows, err := c.GetCandles(ctx, marketID, tf, countBack); err == nil && len(rows) > 0 {
			out[tf] = rows
		}
	}
	return out
}

func (c *LighterClient) GetCandlesBefore(ctx context.Context, marketID int, res string, countBack int, endTsMs int64) ([]LighterCandle, error) {
	if c.candles != nil {
		if endTsMs > 0 {
			return c.candles.GetCandlesBefore(ctx, marketID, res, countBack, endTsMs)
		}
		return c.candles.GetCandles(ctx, marketID, res, countBack)
	}
	tf, _ := normalizeTF(res)
	if countBack < 20 {
		countBack = 20
	}
	if countBack > 400 {
		countBack = 400
	}
	if endTsMs > 0 {
		endSec := endTsMs
		if endSec >= 1e12 {
			endSec /= 1000
		}
		return c.fetchUpstreamCandles(ctx, marketID, tf, countBack, endSec)
	}
	key := fmt.Sprintf("%d:%s:%d", marketID, tf, countBack)
	c.candleMu.RLock()
	if ent, ok := c.candleCache[key]; ok && time.Since(ent.ts) < 5*time.Second {
		c.candleMu.RUnlock()
		return ent.candles, nil
	}
	c.candleMu.RUnlock()

	out, err := c.fetchUpstreamCandles(ctx, marketID, tf, countBack, 0)
	if err != nil {
		return nil, err
	}
	c.candleMu.Lock()
	c.candleCache[key] = candleCacheEntry{ts: time.Now(), candles: out}
	c.candleMu.Unlock()
	return out, nil
}

func (c *LighterClient) fetchUpstreamCandles(ctx context.Context, marketID int, tf string, countBack int, endSec int64) ([]LighterCandle, error) {
	tf, sec := normalizeTF(tf)
	if endSec <= 0 {
		endSec = time.Now().Unix()
	}
	startSec := endSec - sec*int64(countBack+10)
	if startSec < 0 {
		startSec = 0
	}

	markURL := fmt.Sprintf("%s/api/v1/markPriceCandles?market_id=%d&resolution=%s&start_timestamp=%d&end_timestamp=%d&count_back=%d",
		c.cfg.LighterAPIBase, marketID, tf, startSec, endSec, countBack)
	tradeURL := fmt.Sprintf("%s/api/v1/candles?market_id=%d&resolution=%s&start_timestamp=%d&end_timestamp=%d&count_back=%d",
		c.cfg.LighterAPIBase, marketID, tf, startSec, endSec, countBack)

	type candleResp struct {
		C []LighterCandle `json:"c"`
	}

	var (
		markResp  candleResp
		tradeResp candleResp
		markErr   error
		tradeErr  error
		wg        sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		markErr = c.getJSON(ctx, markURL, &markResp)
	}()
	go func() {
		defer wg.Done()
		tradeErr = c.getJSON(ctx, tradeURL, &tradeResp)
	}()
	wg.Wait()

	normalizeRows := func(raw []LighterCandle) []LighterCandle {
		out := make([]LighterCandle, 0, len(raw))
		for _, row := range raw {
			if row.T > 0 && row.C > 0 {
				if row.T < 1e12 {
					row.T *= 1000
				}
				if row.O <= 0 {
					row.O = row.C
				}
				if row.H < math.Max(row.O, row.C) {
					row.H = math.Max(row.O, row.C)
				}
				if row.L <= 0 || row.L > math.Min(row.O, row.C) {
					row.L = math.Min(row.O, row.C)
				}
				out = append(out, row)
			}
		}
		return out
	}

	markRows := normalizeRows(markResp.C)
	tradeRows := normalizeRows(tradeResp.C)

	bucketMs := sec * 1000
	if markErr == nil && len(markRows) > 0 {
		if tradeErr == nil && len(tradeRows) > 0 {
			type volPair struct {
				v float64
				q float64
			}
			volByTs := make(map[int64]volPair, len(tradeRows))
			for _, tr := range tradeRows {
				if tr.V > 0 || tr.Q > 0 {
					volByTs[tr.T] = volPair{v: tr.V, q: tr.Q}
				}
			}
			for i := range markRows {
				if vp, ok := volByTs[markRows[i].T]; ok {
					markRows[i].V = vp.v
					markRows[i].Q = vp.q
				}
			}
		}
		return normalizeCandleContinuity(markRows, bucketMs), nil
	}

	if tradeErr == nil && len(tradeRows) > 0 {
		return normalizeCandleContinuity(tradeRows, bucketMs), nil
	}
	if markErr != nil {
		return nil, markErr
	}
	if tradeErr != nil {
		return nil, tradeErr
	}
	return []LighterCandle{}, nil
}

func (c *LighterClient) FetchOrderBookREST(ctx context.Context, marketID, limit int) (OrderBookSnapshot, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	url := fmt.Sprintf("%s/api/v1/orderBookOrders?market_id=%d&limit=%d", c.cfg.LighterAPIBase, marketID, limit)
	var raw struct {
		Asks []struct {
			Price string `json:"price"`
			Size  string `json:"remaining_base_amount"`
		} `json:"asks"`
		Bids []struct {
			Price string `json:"price"`
			Size  string `json:"remaining_base_amount"`
		} `json:"bids"`
	}
	if err := c.getJSON(ctx, url, &raw); err != nil {
		return OrderBookSnapshot{MarketID: marketID}, err
	}
	st := &bookState{
		asks:      make(map[string]float64, len(raw.Asks)),
		bids:      make(map[string]float64, len(raw.Bids)),
		updatedAt: time.Now().UnixMilli(),
	}
	for _, a := range raw.Asks {
		if sz, err := strconv.ParseFloat(a.Size, 64); err == nil && sz > 0 {
			st.asks[a.Price] += sz
		}
	}
	for _, b := range raw.Bids {
		if sz, err := strconv.ParseFloat(b.Size, 64); err == nil && sz > 0 {
			st.bids[b.Price] += sz
		}
	}
	return buildBookSnapshot(marketID, st), nil
}

func (c *LighterClient) FetchRecentTradesREST(ctx context.Context, marketID, limit int) ([]MarketTrade, error) {
	if limit <= 0 || limit > 100 {
		limit = 40
	}
	url := fmt.Sprintf("%s/api/v1/recentTrades?market_id=%d&limit=%d", c.cfg.LighterAPIBase, marketID, limit)
	var raw struct {
		Trades []wsTradeRow `json:"trades"`
	}
	if err := c.getJSON(ctx, url, &raw); err != nil {
		return nil, err
	}
	out := make([]MarketTrade, 0, len(raw.Trades))
	for _, r := range raw.Trades {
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
			side = "BUY"
		}
		ts := r.Timestamp
		if ts < 1e12 {
			ts *= 1000
		}
		out = append(out, MarketTrade{
			TradeID:    r.TradeID,
			MarketID:   marketID,
			Symbol:     r.MarketSymbol,
			MarketKind: r.MarketKind,
			Side:       side,
			Price:      px,
			Size:       sz,
			UsdAmount:  usd,
			Type:       r.Type,
			Timestamp:  ts,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Timestamp > out[j].Timestamp })
	return out, nil
}

func (c *LighterClient) QueryTransferFee(ctx context.Context, fromAcc, toAcc int64, authToken string) TransferFeeInfo {
	tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	url := fmt.Sprintf("%s/api/v1/transferFeeInfo?account_index=%d&to_account_index=%d", c.cfg.LighterAPIBase, fromAcc, toAcc)
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, url, nil)
	if err != nil {
		return TransferFeeInfo{}
	}
	req.Header.Set("Accept", "application/json")
	if authToken != "" {
		req.Header.Set("Authorization", authToken)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return TransferFeeInfo{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return TransferFeeInfo{}
	}
	var raw struct {
		TransferFeeUSDC int64 `json:"transfer_fee_usdc"`
		TransferFeeInt  int64 `json:"transfer_fee_int"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return TransferFeeInfo{}
	}
	rawFee := raw.TransferFeeUSDC
	if rawFee <= 0 {
		rawFee = raw.TransferFeeInt
	}
	return TransferFeeInfo{
		RawFee:          rawFee,
		TransferFeeUSDC: float64(rawFee) / 1e6,
	}
}

func parseSuggestedTransferFee(err error) (int64, bool) {
	if err == nil {
		return 0, false
	}
	msg := err.Error()
	low := strings.ToLower(msg)
	const marker = "suggested fee:"
	idx := strings.Index(low, marker)
	if idx < 0 {
		return 0, false
	}
	rest := strings.TrimSpace(msg[idx+len(marker):])
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	val, pErr := strconv.ParseInt(rest[:end], 10, 64)
	if pErr != nil || val < 0 {
		return 0, false
	}
	return val, true
}

func (c *LighterClient) ExecuteCoreTransferWithRetry(
	ctx context.Context,
	fromAcc, toAcc int64,
	authToken string,
	submit func(fee TransferFeeInfo) error,
) error {
	var lastErr error
	var suggestedFee *TransferFeeInfo
	for attempt := 0; attempt < 3; attempt++ {
		var fee TransferFeeInfo
		if suggestedFee != nil {
			fee = *suggestedFee
			suggestedFee = nil
		} else {
			fee = c.QueryTransferFee(ctx, fromAcc, toAcc, authToken)
		}
		err := submit(fee)
		if err == nil {
			return nil
		}
		lastErr = err
		if rawFee, ok := parseSuggestedTransferFee(err); ok {
			f := TransferFeeInfo{RawFee: rawFee, TransferFeeUSDC: float64(rawFee) / 1e6}
			suggestedFee = &f
			continue
		}
		low := strings.ToLower(err.Error())
		if !strings.Contains(low, "fee") && !strings.Contains(low, "nonce") && !strings.Contains(low, "stale") {
			return err
		}
	}
	return lastErr
}

func (c *LighterClient) CheckEvmRPC(ctx context.Context) EvmRPCStatus {
	c.rpcMu.Lock()
	shouldRefresh := c.cfg.EvmRPCURL != "" && time.Since(c.rpcCheckedAt) > 15*time.Second
	if shouldRefresh {
		c.rpcCheckedAt = time.Now()
	}
	reachable := c.rpcReachable
	var blockCopy *int64
	if c.rpcBlock != nil {
		v := *c.rpcBlock
		blockCopy = &v
	}
	c.rpcMu.Unlock()

	if shouldRefresh {
		go c.refreshEvmRPCAsync()
	}

	mode := "BACKEND_FIRST_LOCAL"
	if reachable {
		mode = "DEVNET_RPC_LIVE"
	}
	return EvmRPCStatus{
		Configured:  c.cfg.EvmRPCURL != "",
		Reachable:   reachable,
		ChainID:     c.cfg.EvmChainID,
		LatestBlock: blockCopy,
		RPCURL:      c.cfg.EvmRPCURL,
		ExplorerURL: c.cfg.EvmExplorerURL,
		FaucetURL:   c.cfg.FaucetURL,
		Mode:        mode,
		Predeploys: map[string]string{
			"readCore":            "0x6600000000000000000000000000000000000000",
			"evmInteropManager":   "0x6600000000000000000000000000000000000001",
			"evmToCoreMessenger":  "0x6600000000000000000000000000000000000003",
			"evmToCoreEntrypoint": "0x6600000000000000000000000000000000000009",
			"weth9":               "0x660000000000000000000000000000000000000c",
			"wUsdc":               c.cfg.WUSDCAddress,
		},
	}
}

func (c *LighterClient) refreshEvmRPCAsync() {
	if c.cfg.EvmRPCURL == "" {
		return
	}
	tctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodPost, c.cfg.EvmRPCURL,
		strings.NewReader(`{"jsonrpc":"2.0","method":"eth_blockNumber","params":[],"id":1}`))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		c.rpcMu.Lock()
		c.rpcReachable = false
		c.rpcMu.Unlock()
		return
	}
	defer resp.Body.Close()
	var out struct {
		Result string `json:"result"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) == nil && strings.HasPrefix(out.Result, "0x") {
		if n, err := strconv.ParseInt(out.Result[2:], 16, 64); err == nil {
			c.rpcMu.Lock()
			c.rpcReachable = true
			c.rpcBlock = &n
			c.rpcMu.Unlock()
			return
		}
	}
	c.rpcMu.Lock()
	c.rpcReachable = false
	c.rpcMu.Unlock()
}

func (c *LighterClient) getJSON(ctx context.Context, url string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "LightFun/1.0")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}

// FetchCoreAccount returns the live Lighter Core account snapshot from hot RAM (WS-synced)
// or fetches fresh from Lighter Mainnet REST on cold/stale reads.
func (c *LighterClient) FetchCoreAccount(ctx context.Context, address string) CoreAccountSnapshot {
	return c.fetchCoreAccount(ctx, address, false)
}

// FetchCoreAccountFresh bypasses the RAM cache and fetches directly from Lighter Mainnet REST.
// On transient upstream errors it preserves the last-known-good snapshot rather than zeroing balances.
func (c *LighterClient) FetchCoreAccountFresh(ctx context.Context, address string) CoreAccountSnapshot {
	return c.fetchCoreAccount(ctx, address, true)
}

func (c *LighterClient) GetCachedCoreAccount(address string) (CoreAccountSnapshot, bool) {
	key := strings.ToLower(strings.TrimSpace(address))
	c.acctMu.RLock()
	ent, ok := c.coreCache[key]
	c.acctMu.RUnlock()
	if !ok {
		return CoreAccountSnapshot{}, false
	}
	return ent.snap, true
}

func (c *LighterClient) GetCachedEvmBalance(address string) EvmOnChainBalance {
	key := strings.ToLower(strings.TrimSpace(address))
	c.acctMu.RLock()
	ent, ok := c.evmBalCache[key]
	c.acctMu.RUnlock()
	if !ok {
		return EvmOnChainBalance{}
	}
	return ent.bal
}

func (c *LighterClient) RegisterAccountAddress(address string, accountIndex int64) {
	if accountIndex <= 0 || !evmAddrRe.MatchString(address) {
		return
	}
	key := strings.ToLower(strings.TrimSpace(address))
	c.acctMu.Lock()
	c.acctByIndex[accountIndex] = key
	c.acctMu.Unlock()
}

func (c *LighterClient) fetchCoreAccount(ctx context.Context, address string, forceFresh bool) CoreAccountSnapshot {
	if !evmAddrRe.MatchString(address) {
		return CoreAccountSnapshot{}
	}
	key := strings.ToLower(address)

	c.acctMu.RLock()
	if ent, ok := c.coreCache[key]; ok {
		if !forceFresh && !ent.ts.IsZero() {
			age := time.Since(ent.ts)
			freshTTL := 10 * time.Second
			if ent.wsLive && c.stream != nil && c.stream.Connected() && c.stream.IsAccountWatched(ent.snap.AccountIndex) {
				freshTTL = 60 * time.Second
			}
			if !ent.snap.Found {
				// Short negative TTL so newly funded accounts appear quickly
				freshTTL = 4 * time.Second
			}
			if age < freshTTL {
				c.acctMu.RUnlock()
				return ent.snap
			}
			// Stale-while-revalidate for warm found accounts (< 5m): return 0ms from hot RAM
			// and refresh asynchronously so Telegram commands and Web pages never block on REST!
			if ent.snap.Found && age < 5*time.Minute {
				c.acctMu.RUnlock()
				go func(addr string) {
					bgCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
					defer cancel()
					_ = c.fetchCoreAccountNetwork(bgCtx, addr)
				}(address)
				return ent.snap
			}
		}
	}
	c.acctMu.RUnlock()

	return c.fetchCoreAccountNetwork(ctx, address)
}

func (c *LighterClient) fetchCoreAccountNetwork(ctx context.Context, address string) CoreAccountSnapshot {
	key := strings.ToLower(address)

	// Singleflight dedup per wallet so concurrent requests (/positions, Web tabs) share ONE REST call
	c.acctMu.Lock()
	if ch, busy := c.coreInFlight[key]; busy {
		c.acctMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		c.acctMu.RLock()
		ent, ok := c.coreCache[key]
		c.acctMu.RUnlock()
		if ok {
			return ent.snap
		}
		return CoreAccountSnapshot{Source: "UNAVAILABLE"}
	}
	ch := make(chan struct{})
	c.coreInFlight[key] = ch
	prevEntry, hasPrev := c.coreCache[key]
	c.acctMu.Unlock()

	defer func() {
		c.acctMu.Lock()
		delete(c.coreInFlight, key)
		close(ch)
		c.acctMu.Unlock()
	}()

	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	baseURL := c.cfg.LighterAPIBase
	source := "MAINNET_CORE"
	if baseURL == "" && c.cfg.CoreDevnetAPIBase != "" {
		baseURL = c.cfg.CoreDevnetAPIBase
		source = "DEVNET_CORE"
	}
	if baseURL == "" {
		if hasPrev {
			return prevEntry.snap
		}
		return CoreAccountSnapshot{Source: "NOT_REGISTERED"}
	}

	url := fmt.Sprintf("%s/api/v1/account?by=l1_address&value=%s", baseURL, toEIP55Address(address))
	list, err := c.fetchAllCoreAccountsURLWithErr(tctx, url, source)
	if err != nil {
		// Transient upstream failure (timeout, 429, 5xx): NEVER poison cache with NOT_REGISTERED ($0.00)!
		if hasPrev && prevEntry.snap.Found {
			return prevEntry.snap
		}
		return CoreAccountSnapshot{Source: "UNAVAILABLE"}
	}

	snap := CoreAccountSnapshot{Source: "NOT_REGISTERED"}
	if len(list) > 0 {
		snap = list[0]
	}

	c.acctMu.Lock()
	wsLive := hasPrev && prevEntry.wsLive
	c.coreCache[key] = coreAccCacheEntry{ts: time.Now(), wsLive: wsLive, snap: snap}
	if snap.Found && snap.AccountIndex > 0 {
		c.acctByIndex[snap.AccountIndex] = key
	}
	c.acctMu.Unlock()

	// Automatically subscribe active funded accounts to Lighter WS so positions & balances stay live in RAM 24/7
	if snap.Found && snap.AccountIndex > 0 && c.stream != nil {
		c.stream.PinHotAccount(key, snap.AccountIndex)
	}
	return snap
}

// ApplyWSAccountAll merges a live Lighter WS account_all:{index} frame into hot RAM in O(1).
func (c *LighterClient) ApplyWSAccountAll(
	accountIndex int64,
	positions []CoreOnChainPosition,
	assets []CoreSpotAsset,
) (string, bool) {
	if accountIndex <= 0 {
		return "", false
	}
	c.acctMu.Lock()
	defer c.acctMu.Unlock()

	key, ok := c.acctByIndex[accountIndex]
	if !ok || key == "" {
		return "", false
	}
	ent, hasEnt := c.coreCache[key]
	snap := ent.snap
	if !hasEnt || !snap.Found {
		snap = CoreAccountSnapshot{
			Found:        true,
			Source:       "MAINNET_CORE",
			AccountIndex: accountIndex,
		}
	}

	changed := len(snap.Positions) != len(positions)
	if !changed {
		oldByMkt := make(map[int]CoreOnChainPosition, len(snap.Positions))
		for _, p := range snap.Positions {
			oldByMkt[p.MarketID] = p
		}
		for _, np := range positions {
			op, exists := oldByMkt[np.MarketID]
			if !exists || op.Side != np.Side ||
				math.Abs(op.SizeBase-np.SizeBase) > 1e-8 ||
				math.Abs(op.AvgEntryPrice-np.AvgEntryPrice) > 1e-8 ||
				math.Abs(op.Leverage-np.Leverage) > 0.01 {
				changed = true
				break
			}
		}
	}

	snap.Found = true
	snap.Source = "MAINNET_CORE"
	snap.AccountIndex = accountIndex
	snap.Positions = positions
	snap.OpenPerpsCount = len(positions)
	if assets != nil {
		snap.SpotAssets = assets
	}
	c.coreCache[key] = coreAccCacheEntry{ts: time.Now(), wsLive: true, snap: snap}
	return key, changed
}

// ApplyWSUserStats merges a live Lighter WS user_stats:{index} frame into hot RAM in O(1).
func (c *LighterClient) ApplyWSUserStats(
	accountIndex int64,
	available, collateral, totalAssetValue float64,
	tradingMode int,
	hasTradingMode bool,
) (string, bool) {
	if accountIndex <= 0 {
		return "", false
	}
	c.acctMu.Lock()
	defer c.acctMu.Unlock()

	key, ok := c.acctByIndex[accountIndex]
	if !ok || key == "" {
		return "", false
	}
	ent, hasEnt := c.coreCache[key]
	snap := ent.snap
	if !hasEnt || !snap.Found {
		snap = CoreAccountSnapshot{
			Found:        true,
			Source:       "MAINNET_CORE",
			AccountIndex: accountIndex,
		}
	}

	changed := math.Abs(snap.AvailableUsdc-available) > 0.005 ||
		math.Abs(snap.CollateralUsdc-collateral) > 0.005 ||
		(hasTradingMode && snap.AccountTradingMode != tradingMode)

	snap.Found = true
	snap.Source = "MAINNET_CORE"
	snap.AccountIndex = accountIndex
	snap.AvailableUsdc = available
	snap.CollateralUsdc = collateral
	snap.TotalAssetValue = totalAssetValue
	if hasTradingMode {
		snap.AccountTradingMode = tradingMode
	}
	c.coreCache[key] = coreAccCacheEntry{ts: time.Now(), wsLive: true, snap: snap}
	return key, changed
}

func (c *LighterClient) InvalidateCoreAccountCache(address string) {
	key := strings.ToLower(strings.TrimSpace(address))
	c.acctMu.Lock()
	if ent, ok := c.coreCache[key]; ok {
		// Mark stale rather than deleting so a transient error still has last-known-good fallback
		ent.ts = time.Time{}
		ent.wsLive = false
		c.coreCache[key] = ent
	}
	delete(c.evmBalCache, key)
	c.acctMu.Unlock()
}

// FetchCoreAccountByIndex queries Lighter Core Mainnet directly by numeric account_index
// (works for both Master vaults and Strategy Subaccounts).
func (c *LighterClient) FetchCoreAccountByIndex(ctx context.Context, accountIndex int64) CoreAccountSnapshot {
	if accountIndex <= 0 || c.cfg.LighterAPIBase == "" {
		return CoreAccountSnapshot{}
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	url := fmt.Sprintf("%s/api/v1/account?by=index&value=%d", c.cfg.LighterAPIBase, accountIndex)
	return c.fetchCoreAccountURL(tctx, url, "MAINNET_CORE")
}

// FetchCoreAccountsByL1 queries all Lighter Core accounts (master + subaccounts) owned by an L1 address.
func (c *LighterClient) FetchCoreAccountsByL1(ctx context.Context, address string) []CoreAccountSnapshot {
	if !evmAddrRe.MatchString(address) || c.cfg.LighterAPIBase == "" {
		return nil
	}
	tctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	url := fmt.Sprintf("%s/api/v1/account?by=l1_address&value=%s", c.cfg.LighterAPIBase, toEIP55Address(address))
	return c.fetchAllCoreAccountsURL(tctx, url, "MAINNET_CORE")
}

func (c *LighterClient) fetchCoreAccountFrom(ctx context.Context, baseURL, source, address string) CoreAccountSnapshot {
	url := fmt.Sprintf("%s/api/v1/account?by=l1_address&value=%s", baseURL, address)
	return c.fetchCoreAccountURL(ctx, url, source)
}

func (c *LighterClient) fetchCoreAccountURL(ctx context.Context, url, source string) CoreAccountSnapshot {
	list := c.fetchAllCoreAccountsURL(ctx, url, source)
	if len(list) == 0 {
		return CoreAccountSnapshot{}
	}
	return list[0]
}

func (c *LighterClient) fetchAllCoreAccountsURL(ctx context.Context, url, source string) []CoreAccountSnapshot {
	list, _ := c.fetchAllCoreAccountsURLWithErr(ctx, url, source)
	return list
}

func (c *LighterClient) fetchAllCoreAccountsURLWithErr(ctx context.Context, url, source string) ([]CoreAccountSnapshot, error) {
	var raw struct {
		Code     int    `json:"code"`
		Message  string `json:"message"`
		Accounts []struct {
			AccountIndex       int64     `json:"account_index"`
			AccountTradingMode int       `json:"account_trading_mode"`
			AvailableBalance   flexFloat `json:"available_balance"`
			Collateral         flexFloat `json:"collateral"`
			TotalAssetValue    flexFloat `json:"total_asset_value"`
			PendingOrderCount  int       `json:"pending_order_count"`
			Positions          []struct {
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
			Assets []struct {
				Symbol        string    `json:"symbol"`
				AssetID       int       `json:"asset_id"`
				Balance       flexFloat `json:"balance"`
				LockedBalance flexFloat `json:"locked_balance"`
				MarginBalance flexFloat `json:"margin_balance"`
			} `json:"assets"`
		} `json:"accounts"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "LightFun/1.0")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	decErr := json.NewDecoder(resp.Body).Decode(&raw)
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusNotFound {
		// Lighter returns HTTP 400 {"code":21100,"message":"account not found"} for genuinely unfunded addresses.
		lowMsg := strings.ToLower(raw.Message)
		if raw.Code == 21100 || strings.Contains(lowMsg, "not found") || resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, raw.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if decErr != nil {
		return nil, decErr
	}
	if len(raw.Accounts) == 0 {
		return nil, nil
	}
	out := make([]CoreAccountSnapshot, 0, len(raw.Accounts))
	for _, acc := range raw.Accounts {
		assets := make([]CoreSpotAsset, 0, len(acc.Assets))
		for _, a := range acc.Assets {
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
		positions := make([]CoreOnChainPosition, 0, len(acc.Positions))
		for _, p := range acc.Positions {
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
		out = append(out, CoreAccountSnapshot{
			Found:              true,
			Source:             source,
			AccountIndex:       acc.AccountIndex,
			AccountTradingMode: acc.AccountTradingMode,
			AvailableUsdc:      float64(acc.AvailableBalance),
			CollateralUsdc:     float64(acc.Collateral),
			TotalAssetValue:    float64(acc.TotalAssetValue),
			OpenPerpsCount:     len(positions),
			PendingOrders:      acc.PendingOrderCount,
			SpotAssets:         assets,
			Positions:          positions,
		})
	}
	return out, nil
}

// FetchEvmOnChainBalances queries Lighter EVM RPC for live native ETH and wUSDC ERC20 balances.
// Uses stale-while-revalidate, singleflight dedup, and a circuit breaker so an unreachable or slow
// EVM Devnet RPC NEVER stalls Telegram commands (/start, /positions) or Web portfolio loads.
func (c *LighterClient) FetchEvmOnChainBalances(ctx context.Context, address string) EvmOnChainBalance {
	if !evmAddrRe.MatchString(address) || c.cfg.EvmRPCURL == "" {
		return EvmOnChainBalance{}
	}
	key := strings.ToLower(address)

	c.acctMu.RLock()
	ent, hasEnt := c.evmBalCache[key]
	failUntil := c.evmFailUntil
	c.acctMu.RUnlock()

	if hasEnt {
		age := time.Since(ent.ts)
		if age < 30*time.Second {
			return ent.bal
		}
		// Serve warm cached value immediately (0ms) and refresh in background if RPC is healthy
		if age < 5*time.Minute {
			if time.Now().After(failUntil) {
				go func(addr string) {
					bgCtx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
					defer cancel()
					_ = c.fetchEvmOnChainBalancesNetwork(bgCtx, addr)
				}(address)
			}
			return ent.bal
		}
	}

	// Circuit breaker: if EVM RPC is known down (either from recent balance timeout or async health probe),
	// return immediately in 0ms instead of blocking user requests for seconds!
	if time.Now().Before(failUntil) {
		if hasEnt {
			return ent.bal
		}
		return EvmOnChainBalance{}
	}
	c.rpcMu.Lock()
	rpcChecked := !c.rpcCheckedAt.IsZero()
	rpcUp := c.rpcReachable
	c.rpcMu.Unlock()
	if rpcChecked && !rpcUp {
		if hasEnt {
			return ent.bal
		}
		return EvmOnChainBalance{}
	}

	return c.fetchEvmOnChainBalancesNetwork(ctx, address)
}

func (c *LighterClient) fetchEvmOnChainBalancesNetwork(ctx context.Context, address string) EvmOnChainBalance {
	key := strings.ToLower(address)

	c.acctMu.Lock()
	if ch, busy := c.evmInFlight[key]; busy {
		c.acctMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		c.acctMu.RLock()
		ent := c.evmBalCache[key]
		c.acctMu.RUnlock()
		return ent.bal
	}
	ch := make(chan struct{})
	c.evmInFlight[key] = ch
	prevEnt, hasPrev := c.evmBalCache[key]
	c.acctMu.Unlock()

	defer func() {
		c.acctMu.Lock()
		delete(c.evmInFlight, key)
		close(ch)
		c.acctMu.Unlock()
	}()

	tctx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()

	var ethHex, wusdcHex string
	var ethOK, usdcOK bool
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		body := fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_getBalance","params":["%s","latest"],"id":1}`, address)
		ethHex, ethOK = c.rpcCallString(tctx, body)
	}()

	go func() {
		defer wg.Done()
		if !evmAddrRe.MatchString(c.cfg.WUSDCAddress) {
			return
		}
		addrNoPrefix := strings.ToLower(strings.TrimPrefix(address, "0x"))
		data := "0x70a08231" + strings.Repeat("0", 24) + addrNoPrefix
		body := fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_call","params":[{"to":"%s","data":"%s"},"latest"],"id":2}`, c.cfg.WUSDCAddress, data)
		wusdcHex, usdcOK = c.rpcCallString(tctx, body)
	}()
	wg.Wait()

	if !ethOK && !usdcOK {
		c.acctMu.Lock()
		c.evmFailUntil = time.Now().Add(60 * time.Second)
		if !hasPrev {
			c.evmBalCache[key] = evmBalCacheEntry{ts: time.Now(), bal: EvmOnChainBalance{}}
		}
		c.acctMu.Unlock()
		if hasPrev {
			return prevEnt.bal
		}
		return EvmOnChainBalance{}
	}

	bal := EvmOnChainBalance{
		Reachable: true,
		Eth:       hexWeiToFloat(ethHex, 18),
		WUsdc:     hexWeiToFloat(wusdcHex, 6),
	}
	c.acctMu.Lock()
	c.evmFailUntil = time.Time{}
	c.evmBalCache[key] = evmBalCacheEntry{ts: time.Now(), bal: bal}
	c.acctMu.Unlock()
	return bal
}

func (c *LighterClient) rpcCallString(ctx context.Context, body string) (string, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.EvmRPCURL, strings.NewReader(body))
	if err != nil {
		return "", false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var out struct {
		Result string `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", false
	}
	if !strings.HasPrefix(out.Result, "0x") {
		return "", false
	}
	return out.Result, true
}

func hexWeiToFloat(hexStr string, decimals int) float64 {
	s := strings.TrimPrefix(strings.TrimSpace(hexStr), "0x")
	if s == "" || s == "0" {
		return 0
	}
	bi := new(big.Int)
	if _, ok := bi.SetString(s, 16); !ok {
		return 0
	}
	bf := new(big.Float).SetInt(bi)
	denom := new(big.Float).SetFloat64(math.Pow10(decimals))
	bf.Quo(bf, denom)
	v, _ := bf.Float64()
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func fallbackPerps() []LighterPerpMarket {
	return []LighterPerpMarket{
		{MarketID: 1, Symbol: "BTC", Category: "CRYPTO", Status: "active", MarkPrice: 60000, IndexPrice: 60000, LastTradePrice: 60000, MaxLeverage: 50, MinQuoteAmount: 10, SizeDecimals: 4, PriceDecimals: 1},
		{MarketID: 0, Symbol: "ETH", Category: "CRYPTO", Status: "active", MarkPrice: 1700, IndexPrice: 1700, LastTradePrice: 1700, MaxLeverage: 50, MinQuoteAmount: 10, SizeDecimals: 3, PriceDecimals: 2},
		{MarketID: 2, Symbol: "SOL", Category: "CRYPTO", Status: "active", MarkPrice: 75, IndexPrice: 75, LastTradePrice: 75, MaxLeverage: 25, MinQuoteAmount: 10, SizeDecimals: 2, PriceDecimals: 3},
	}
}

func fallbackSpots() []LighterSpotMarket {
	return []LighterSpotMarket{
		{MarketID: 2049, Symbol: "LIT/USDC", BaseSymbol: "LIT", QuoteSymbol: "USDC", BaseAssetID: 2, QuoteAssetID: 3, Status: "active", LastTradePrice: 2.15, SizeDecimals: 2, PriceDecimals: 4, Venue: "LIGHTER_CORE"},
		{MarketID: 2048, Symbol: "ETH/USDC", BaseSymbol: "ETH", QuoteSymbol: "USDC", BaseAssetID: 1, QuoteAssetID: 3, Status: "active", LastTradePrice: 1700, SizeDecimals: 4, PriceDecimals: 2, Venue: "LIGHTER_CORE"},
		{MarketID: 2056, Symbol: "XAUT/USDC", BaseSymbol: "XAUT", QuoteSymbol: "USDC", BaseAssetID: 11, QuoteAssetID: 3, Status: "active", LastTradePrice: 3600, SizeDecimals: 4, PriceDecimals: 2, Venue: "LIGHTER_CORE"},
	}
}

func fallbackEvmTokens(cfg Config) []EvmEcosystemToken {
	wusdc := cfg.WUSDCAddress
	if !evmAddrRe.MatchString(wusdc) {
		wusdc = "0x10846f5B52bf7962FaBAC54EbBf981A03acdBE1a"
	}
	return []EvmEcosystemToken{
		{Address: wusdc, Symbol: "wUSDC", Name: "Bridged USDC", Decimals: 6, PriceUsd: 1.0, Source: "PREDEPLOY"},
		{Address: "0x660000000000000000000000000000000000000c", Symbol: "WETH", Name: "Wrapped Ether", Decimals: 18, Source: "PREDEPLOY"},
	}
}

// SyncEvmEcosystemTokens fetches real ERC-20 tokens indexed by the Lighter EVM Blockscout explorer API.
func (c *LighterClient) SyncEvmEcosystemTokens(ctx context.Context) {
	base := strings.TrimRight(strings.TrimSpace(c.cfg.EvmExplorerURL), "/")
	if base == "" {
		return
	}
	tctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	var raw struct {
		Items []struct {
			AddressHash  string `json:"address_hash"`
			Address      string `json:"address"`
			Symbol       string `json:"symbol"`
			Name         string `json:"name"`
			Decimals     string `json:"decimals"`
			TotalSupply  string `json:"total_supply"`
			HoldersCount string `json:"holders_count"`
			Holders      string `json:"holders"`
			ExchangeRate string `json:"exchange_rate"`
		} `json:"items"`
	}
	if err := c.getJSON(tctx, base+"/api/v2/tokens?type=ERC-20", &raw); err != nil || len(raw.Items) == 0 {
		return
	}

	ethPrice := 0.0
	if p := c.FindPerpBySymbol("ETH"); p != nil && p.MarkPrice > 0 {
		ethPrice = p.MarkPrice
	}

	out := make([]EvmEcosystemToken, 0, len(raw.Items))
	seen := make(map[string]bool, len(raw.Items))
	for _, it := range raw.Items {
		addr := strings.TrimSpace(it.AddressHash)
		if addr == "" {
			addr = strings.TrimSpace(it.Address)
		}
		sym := strings.TrimSpace(it.Symbol)
		if !evmAddrRe.MatchString(addr) || sym == "" {
			continue
		}
		// Skip raw AMM LP tokens
		if strings.EqualFold(sym, "UNI-V2") || strings.EqualFold(sym, "SLP") {
			continue
		}
		low := strings.ToLower(addr)
		if seen[low] {
			continue
		}
		seen[low] = true

		dec, err := strconv.Atoi(strings.TrimSpace(it.Decimals))
		if err != nil || dec < 0 || dec > 36 {
			dec = 18
		}
		holdersStr := strings.TrimSpace(it.HoldersCount)
		if holdersStr == "" {
			holdersStr = strings.TrimSpace(it.Holders)
		}
		holders, _ := strconv.Atoi(holdersStr)

		supply := decimalStringToFloat(it.TotalSupply, dec)
		priceUsd, _ := strconv.ParseFloat(strings.TrimSpace(it.ExchangeRate), 64)
		if priceUsd <= 0 {
			switch strings.ToUpper(sym) {
			case "WUSDC", "USDC", "USDT":
				priceUsd = 1.0
			case "WETH", "ETH":
				priceUsd = ethPrice
			}
		}

		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = sym
		}
		out = append(out, EvmEcosystemToken{
			Address:      toEIP55Address(addr),
			Symbol:       sym,
			Name:         name,
			Decimals:     dec,
			TotalSupply:  supply,
			HoldersCount: holders,
			PriceUsd:     priceUsd,
			Source:       "LIGHTER_EVM_EXPLORER",
		})
	}
	if len(out) == 0 {
		return
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HoldersCount != out[j].HoldersCount {
			return out[i].HoldersCount > out[j].HoldersCount
		}
		return out[i].Symbol < out[j].Symbol
	})

	c.mu.Lock()
	c.evmTokens = out
	c.mu.Unlock()
}

func (c *LighterClient) GetEvmEcosystemTokens() []EvmEcosystemToken {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]EvmEcosystemToken, len(c.evmTokens))
	copy(out, c.evmTokens)
	return out
}

func (c *LighterClient) FindEvmEcosystemToken(query string) *EvmEcosystemToken {
	q := strings.TrimSpace(strings.TrimPrefix(query, "$"))
	if q == "" {
		return nil
	}
	low := strings.ToLower(q)
	c.mu.RLock()
	defer c.mu.RUnlock()
	for i := range c.evmTokens {
		t := &c.evmTokens[i]
		if strings.ToLower(t.Address) == low || strings.EqualFold(t.Symbol, q) {
			cp := *t
			return &cp
		}
	}
	// Support shortened prefix lookup (e.g. from compact callback_data et:<16-hex-prefix>)
	if strings.HasPrefix(low, "0x") && len(low) >= 10 {
		for i := range c.evmTokens {
			t := &c.evmTokens[i]
			if strings.HasPrefix(strings.ToLower(t.Address), low) {
				cp := *t
				return &cp
			}
		}
	}
	return nil
}

// FetchEvmTokenBalance reads live ERC-20 balanceOf(walletAddr) from Lighter EVM RPC.
func (c *LighterClient) FetchEvmTokenBalance(ctx context.Context, tokenAddr, walletAddr string, decimals int) float64 {
	if !evmAddrRe.MatchString(tokenAddr) || !evmAddrRe.MatchString(walletAddr) || c.cfg.EvmRPCURL == "" {
		return 0
	}
	tctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	addrNoPrefix := strings.ToLower(strings.TrimPrefix(walletAddr, "0x"))
	data := "0x70a08231" + strings.Repeat("0", 24) + addrNoPrefix
	body := fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_call","params":[{"to":"%s","data":"%s"},"latest"],"id":1}`, tokenAddr, data)
	hexBal, ok := c.rpcCallString(tctx, body)
	if !ok {
		return 0
	}
	return hexWeiToFloat(hexBal, decimals)
}

func decimalStringToFloat(raw string, decimals int) float64 {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" {
		return 0
	}
	bi := new(big.Int)
	if _, ok := bi.SetString(s, 10); !ok {
		return 0
	}
	bf := new(big.Float).SetInt(bi)
	denom := new(big.Float).SetFloat64(math.Pow10(decimals))
	bf.Quo(bf, denom)
	v, _ := bf.Float64()
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
