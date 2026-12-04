package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// RefPriceOracle keeps live ETH and LIT USD prices via Lighter Core WebSocket subscription
// (with one-shot REST seed on startup) so WETH and LIT pools on Devnet always have exact USD pricing.
type RefPriceOracle struct {
	cfg      Config
	mu       sync.RWMutex
	ethUsd   float64
	litUsd   float64
	ethMktID int
	litMktID int
	onChange func()
}

func NewRefPriceOracle(cfg Config, onChange func()) *RefPriceOracle {
	return &RefPriceOracle{
		cfg:      cfg,
		ethUsd:   1600, // safe bootstrap fallback until initial Core REST/WS tick arrives
		litUsd:   2.40,
		ethMktID: -1,
		litMktID: -1,
		onChange: onChange,
	}
}

func (o *RefPriceOracle) Start(ctx context.Context) {
	o.seedOnce(ctx)
	go o.wsLoop(ctx)
}

func (o *RefPriceOracle) Get() (ethUsd, litUsd float64) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.ethUsd, o.litUsd
}

func (o *RefPriceOracle) BaseAssetUSD(addr string) (float64, bool) {
	low := strings.ToLower(addr)
	if low == o.cfg.WUSDCAddress {
		return 1.0, true
	}
	o.mu.RLock()
	eth, lit := o.ethUsd, o.litUsd
	o.mu.RUnlock()
	if low == o.cfg.WETHAddress && eth > 0 {
		return eth, true
	}
	if low == o.cfg.LITEvmAddress && lit > 0 {
		return lit, true
	}
	return 0, false
}

func (o *RefPriceOracle) IsBaseQuote(addr string) bool {
	low := strings.ToLower(addr)
	return low == o.cfg.WUSDCAddress || low == o.cfg.WETHAddress || low == o.cfg.LITEvmAddress
}

func (o *RefPriceOracle) QuotePriority(addr string) int {
	low := strings.ToLower(addr)
	switch low {
	case o.cfg.WUSDCAddress:
		return 3
	case o.cfg.WETHAddress:
		return 2
	case o.cfg.LITEvmAddress:
		return 1
	default:
		return 0
	}
}

func (o *RefPriceOracle) seedOnce(ctx context.Context) {
	tctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, o.cfg.LighterCoreAPI+"/api/v1/orderBookDetails", nil)
	if err != nil {
		return
	}
	resp, err := (&http.Client{Timeout: 6 * time.Second}).Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()

	var raw struct {
		OrderBookDetails []struct {
			Symbol         string `json:"symbol"`
			MarketID       int    `json:"market_id"`
			LastTradePrice any    `json:"last_trade_price"`
		} `json:"order_book_details"`
	}
	if json.NewDecoder(resp.Body).Decode(&raw) != nil {
		return
	}

	o.mu.Lock()
	for _, it := range raw.OrderBookDetails {
		sym := strings.ToUpper(strings.TrimSpace(it.Symbol))
		px := anyToFloat(it.LastTradePrice)
		if sym == "ETH" {
			o.ethMktID = it.MarketID
			if px > 0 {
				o.ethUsd = px
			}
		} else if sym == "LIT" {
			o.litMktID = it.MarketID
			if px > 0 {
				o.litUsd = px
			}
		}
	}
	eth, lit := o.ethUsd, o.litUsd
	o.mu.Unlock()
	log.Printf("[oracle] seeded Lighter Core reference prices: ETH=$%.2f (mkt %d), LIT=$%.4f (mkt %d)", eth, o.ethMktID, lit, o.litMktID)
}

func (o *RefPriceOracle) wsLoop(ctx context.Context) {
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := o.runWS(ctx)
		if err != nil && ctx.Err() == nil {
			log.Printf("[oracle] Core WS disconnected (%v), reconnecting in %s", err, backoff)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
	}
}

func (o *RefPriceOracle) runWS(ctx context.Context) error {
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second}
	conn, _, err := dialer.DialContext(ctx, o.cfg.LighterCoreWS, nil)
	if err != nil {
		return err
	}
	defer conn.Close()

	if err := conn.WriteJSON(map[string]any{"type": "subscribe", "channel": "market_stats/all"}); err != nil {
		return err
	}

	var lastNotify time.Time
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		var env struct {
			Type        string                     `json:"type"`
			MarketStats map[string]json.RawMessage `json:"market_stats"`
		}
		if json.Unmarshal(msg, &env) != nil {
			continue
		}
		if env.Type == "ping" {
			_ = conn.WriteJSON(map[string]string{"type": "pong"})
			continue
		}
		if len(env.MarketStats) == 0 {
			continue
		}

		o.mu.Lock()
		ethID, litID := o.ethMktID, o.litMktID
		changed := false
		for idStr, rawItem := range env.MarketStats {
			id, err := strconv.Atoi(idStr)
			if err != nil || (id != ethID && id != litID) {
				continue
			}
			var item struct {
				MarkPrice any `json:"mark_price"`
				LastPrice any `json:"last_trade_price"`
			}
			if json.Unmarshal(rawItem, &item) != nil {
				continue
			}
			px := anyToFloat(item.MarkPrice)
			if px <= 0 {
				px = anyToFloat(item.LastPrice)
			}
			if px <= 0 {
				continue
			}
			if id == ethID && absRelDiff(o.ethUsd, px) > 0.0015 {
				o.ethUsd = px
				changed = true
			}
			if id == litID && absRelDiff(o.litUsd, px) > 0.0015 {
				o.litUsd = px
				changed = true
			}
		}
		o.mu.Unlock()

		if changed && o.onChange != nil && time.Since(lastNotify) > 5*time.Second {
			lastNotify = time.Now()
			go o.onChange()
		}
	}
}

func anyToFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	case json.Number:
		f, _ := x.Float64()
		return f
	default:
		return 0
	}
}

func absRelDiff(a, b float64) float64 {
	if a <= 0 {
		return 1
	}
	d := a - b
	if d < 0 {
		d = -d
	}
	return d / a
}

// PoolGraphEntry is a lightweight pool snapshot used for 2-hop USD price routing.
type PoolGraphEntry struct {
	Address     string
	DexType     string
	Token0      string
	Token1      string
	Dec0        int
	Dec1        int
	Reserve0    float64
	Reserve1    float64
	SqrtPrice   string
	Price0In1   float64 // token0 priced in token1
}

// SolveTokenUSDPrices resolves USD prices across 0..2 hops:
// Hop 0: base quotes (wUSDC=$1, WETH=ETH, LIT=LIT)
// Hop 1: tokens paired directly with base quotes
// Hop 2: tokens paired with Hop-1 tokens (e.g. TKB/TKA -> TKA/WETH -> USD)
func SolveTokenUSDPrices(oracle *RefPriceOracle, pools []PoolGraphEntry) (tokenUSD map[string]float64, poolLiqUSD map[string]float64) {
	tokenUSD = make(map[string]float64, len(pools)*2+3)
	poolLiqUSD = make(map[string]float64, len(pools))

	// Hop 0: base quote assets
	for _, p := range pools {
		if px, ok := oracle.BaseAssetUSD(p.Token0); ok {
			tokenUSD[p.Token0] = px
		}
		if px, ok := oracle.BaseAssetUSD(p.Token1); ok {
			tokenUSD[p.Token1] = px
		}
	}

	// Up to 2 propagation hops; when multiple pools price the same token, pick highest liquidity!
	for hop := 0; hop < 2; hop++ {
		bestLiq := make(map[string]float64)
		bestPx := make(map[string]float64)
		for _, p := range pools {
			ratio01 := p.Price0In1
			if ratio01 <= 0 && p.Reserve0 > 0 && p.Reserve1 > 0 {
				ratio01 = p.Reserve1 / p.Reserve0
			}
			if ratio01 <= 0 {
				continue
			}

			px0, has0 := tokenUSD[p.Token0]
			px1, has1 := tokenUSD[p.Token1]

			if has0 && !has1 {
				derived1 := px0 / ratio01
				liq := p.Reserve0 * px0 * 2
				if derived1 > 0 && liq >= bestLiq[p.Token1] {
					bestLiq[p.Token1] = liq
					bestPx[p.Token1] = derived1
				}
			} else if has1 && !has0 {
				derived0 := px1 * ratio01
				liq := p.Reserve1 * px1 * 2
				if derived0 > 0 && liq >= bestLiq[p.Token0] {
					bestLiq[p.Token0] = liq
					bestPx[p.Token0] = derived0
				}
			}
		}
		for tok, px := range bestPx {
			if _, already := tokenUSD[tok]; !already {
				tokenUSD[tok] = px
			}
		}
	}

	// Compute final USD TVL for every pool
	for _, p := range pools {
		px0 := tokenUSD[p.Token0]
		px1 := tokenUSD[p.Token1]
		liq := 0.0
		if px0 > 0 && px1 > 0 {
			liq = p.Reserve0*px0 + p.Reserve1*px1
		} else if px0 > 0 {
			liq = p.Reserve0 * px0 * 2
		} else if px1 > 0 {
			liq = p.Reserve1 * px1 * 2
		}
		poolLiqUSD[p.Address] = liq
	}

	return tokenUSD, poolLiqUSD
}
