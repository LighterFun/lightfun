package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

var supportedCandleTFs = []string{"1m", "5m", "15m", "1h", "4h", "1d"}

const (
	maxHotBarsPerSeries = 1200
	maxHotSeries        = 1500
)

type candleKey struct {
	marketID int
	tf       string
}

type liveCandleEntry struct {
	candle    LighterCandle
	hasTrades bool
	dirty     bool
}

type hotCandleSeries struct {
	bars         []LighterCandle // sorted ascending, continuous, up to maxHotBarsPerSeries newest bars
	backfillDone bool
	ramTruncated bool // true whenever SQLite holds (or may hold) bars older than bars[0]
	lastAccess   time.Time
}

type inflightFetch struct {
	done chan struct{}
	err  error
}

// CandleStore manages persistent SQLite historical candles, a hot in-memory series cache (<0.1ms reads),
// live RAM rollups from WebSocket mark/index & trade feeds, coalesced WAL batch flushing,
// singleflight cold-misses, gap self-healing, and rate-limited background backfill.
type CandleStore struct {
	db      *sql.DB
	lighter *LighterClient
	hub     *EventHub

	mu          sync.RWMutex
	hot         map[candleKey]*hotCandleSeries
	live        map[candleKey]*liveCandleEntry
	headSyncAt  map[candleKey]time.Time
	lastPubAt   map[candleKey]time.Time
	lastPubPx   map[candleKey]float64
	inflight    map[string]*inflightFetch
	priorityCh  chan int
	cachedCount atomic.Int64
}

func NewCandleStore(db *sql.DB, lighter *LighterClient, hub *EventHub) *CandleStore {
	cs := &CandleStore{
		db:         db,
		lighter:    lighter,
		hub:        hub,
		hot:        make(map[candleKey]*hotCandleSeries),
		live:       make(map[candleKey]*liveCandleEntry),
		headSyncAt: make(map[candleKey]time.Time),
		lastPubAt:  make(map[candleKey]time.Time),
		lastPubPx:  make(map[candleKey]float64),
		inflight:   make(map[string]*inflightFetch),
		priorityCh: make(chan int, 64),
	}
	cs.migrateCandleStoreSchema()
	cs.refreshCachedCount()
	return cs
}

// normalizeCandleContinuity sorts candles ascending, deduplicates by timestamp,
// ensures valid OHLC bounds, and chains open = prev.close across adjacent bars
// so charts never show artificial body gaps.
func normalizeCandleContinuity(rows []LighterCandle, bucketMs int64) []LighterCandle {
	if len(rows) == 0 {
		return rows
	}
	byTs := make(map[int64]LighterCandle, len(rows))
	for _, c := range rows {
		if c.T <= 0 || c.C <= 0 {
			continue
		}
		if c.T < 1e12 {
			c.T *= 1000
		}
		if c.O <= 0 {
			c.O = c.C
		}
		if c.H < math.Max(c.O, c.C) {
			c.H = math.Max(c.O, c.C)
		}
		if c.L <= 0 || c.L > math.Min(c.O, c.C) {
			c.L = math.Min(c.O, c.C)
		}
		if prev, exists := byTs[c.T]; exists {
			if prev.V > c.V {
				c.V = prev.V
			}
			if prev.Q > c.Q {
				c.Q = prev.Q
			}
		}
		byTs[c.T] = c
	}
	out := make([]LighterCandle, 0, len(byTs))
	for _, c := range byTs {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	if bucketMs > 0 {
		for i := 1; i < len(out); i++ {
			if out[i].T-out[i-1].T == bucketMs && out[i-1].C > 0 && out[i].O != out[i-1].C {
				out[i].O = out[i-1].C
				if out[i].O > out[i].H {
					out[i].H = out[i].O
				}
				if out[i].O < out[i].L {
					out[i].L = out[i].O
				}
			}
		}
	}
	return out
}

// trimToContiguousTail guarantees no multi-bar gap (> 2*bucketMs) can ever appear in a series.
// Scanning backward from the newest bar, any older segment separated by a gap > 2*bucketMs
// is dropped so charts can never stitch disconnected months (e.g. Aug -> Nov) together.
func trimToContiguousTail(rows []LighterCandle, bucketMs int64) []LighterCandle {
	if len(rows) <= 1 || bucketMs <= 0 {
		return rows
	}
	maxGap := bucketMs * 2
	for i := len(rows) - 1; i >= 1; i-- {
		if rows[i].T-rows[i-1].T > maxGap {
			return rows[i:]
		}
	}
	return rows
}

// findNewestGap scans backward for any timestamp gap exceeding 1 bar (> bucketMs)
// and returns the timestamp right after the gap so callers can heal that exact window.
func findNewestGap(rows []LighterCandle, bucketMs int64) (bool, int64) {
	if len(rows) <= 1 || bucketMs <= 0 {
		return false, 0
	}
	for i := len(rows) - 1; i >= 1; i-- {
		if rows[i].T-rows[i-1].T > bucketMs {
			return true, rows[i].T
		}
	}
	return false, 0
}

// migrateCandleStoreSchema upgrades legacy trade-only fragmented/flat SQLite candle caches
// to schema v3 (continuous Lighter markPriceCandles OHLC + merged trade volume), and v4
// (non-destructive: re-enables full-genesis backfill for 1m/5m/15m series previously capped at 365d).
func (s *CandleStore) migrateCandleStoreSchema() {
	if s == nil || s.db == nil {
		return
	}
	var ver int
	_ = s.db.QueryRow(`PRAGMA user_version`).Scan(&ver)
	if ver < 3 {
		_, _ = s.db.Exec(`DELETE FROM lighter_candles`)
		_, _ = s.db.Exec(`DELETE FROM lighter_candle_sync`)
		_, _ = s.db.Exec(`PRAGMA user_version = 3`)
		ver = 3
		log.Printf("candle store migrated to schema v3 (continuous mark-price OHLC + trade volume)")
	}
	if ver < 4 {
		res, err := s.db.Exec(`
			UPDATE lighter_candle_sync
			SET backfill_done = 0
			WHERE tf IN ('1m', '5m', '15m')
			  AND backfill_done = 1
			  AND earliest_ts > 0
			  AND EXISTS (
				SELECT 1 FROM lighter_candle_sync h
				WHERE h.market_id = lighter_candle_sync.market_id
				  AND h.tf = '1h'
				  AND h.earliest_ts > 0
				  AND h.earliest_ts < lighter_candle_sync.earliest_ts - 86400000
			  )
		`)
		var affected int64
		if err == nil && res != nil {
			affected, _ = res.RowsAffected()
		}
		_, _ = s.db.Exec(`PRAGMA user_version = 4`)
		log.Printf("candle store migrated to schema v4 (unlocked full-genesis backfill for %d series)", affected)
	}
}

func (s *CandleStore) Start(ctx context.Context, enableBackfill bool) {
	go s.PreloadHotCache(ctx)
	go s.runFlushLoop(ctx)
	if enableBackfill {
		go s.runBackfillLoop(ctx)
	}
}

// PreloadHotCache warms the most recently active cached (market_id, tf) series from SQLite
// into RAM right after startup so the first user requests hit memory in <0.1ms.
func (s *CandleStore) PreloadHotCache(ctx context.Context) {
	if s == nil || s.db == nil {
		return
	}
	rows, err := s.db.Query(`
		SELECT market_id, tf
		FROM lighter_candle_sync
		WHERE latest_ts > 0
		ORDER BY updated_at DESC
		LIMIT 300
	`)
	if err != nil {
		return
	}
	var keys []candleKey
	for rows.Next() {
		var k candleKey
		if rows.Scan(&k.marketID, &k.tf) == nil {
			keys = append(keys, k)
		}
	}
	_ = rows.Close()

	for _, k := range keys {
		if ctx.Err() != nil {
			return
		}
		_, sec := normalizeTF(k.tf)
		s.hydrateHotFromSQLite(k.marketID, k.tf, sec*1000)
	}
	if len(keys) > 0 {
		log.Printf("candle hot RAM cache preloaded %d market-tf series from SQLite", len(keys))
	}
}

func (s *CandleStore) updateHotTailLocked(key candleKey, bar LighterCandle, stepMs int64) {
	hs, ok := s.hot[key]
	if !ok || len(hs.bars) == 0 || bar.T <= 0 || bar.C <= 0 {
		return
	}
	last := &hs.bars[len(hs.bars)-1]
	if bar.T == last.T {
		if bar.H > last.H {
			last.H = bar.H
		}
		if bar.L > 0 && (last.L <= 0 || bar.L < last.L) {
			last.L = bar.L
		}
		last.C = bar.C
		if bar.V > last.V {
			last.V = bar.V
		}
		if bar.Q > last.Q {
			last.Q = bar.Q
		}
		hs.lastAccess = time.Now()
		return
	}
	if bar.T == last.T+stepMs {
		cp := bar
		if last.C > 0 {
			cp.O = last.C
			if cp.O > cp.H {
				cp.H = cp.O
			}
			if cp.O < cp.L || cp.L <= 0 {
				cp.L = cp.O
			}
		}
		hs.bars = append(hs.bars, cp)
		if len(hs.bars) > maxHotBarsPerSeries {
			hs.bars = hs.bars[len(hs.bars)-maxHotBarsPerSeries:]
			hs.ramTruncated = true
		}
		hs.lastAccess = time.Now()
	}
}

func (s *CandleStore) mergeHotLocked(key candleKey, incoming []LighterCandle, markDone bool, bucketMs int64, isHistorical bool) {
	if len(incoming) == 0 && !markDone {
		return
	}
	hs, ok := s.hot[key]
	if isHistorical {
		// Historical backfill / left-scroll chunks (endSec > 0) must NEVER create a cold hot-cache
		// entry or splice ancient disconnected bars across a gap into the live tail cache.
		if !ok {
			return
		}
		if markDone {
			hs.backfillDone = true
		}
		if len(incoming) > 0 && len(hs.bars) > 0 {
			normIn := normalizeCandleContinuity(incoming, bucketMs)
			if len(normIn) > 0 {
				inMax := normIn[len(normIn)-1].T
				maxGap := bucketMs * 2
				if maxGap <= 0 {
					maxGap = 60_000
				}
				// Only merge into hot RAM if contiguous with or overlapping the current left edge.
				if inMax >= hs.bars[0].T-maxGap {
					combined := make([]LighterCandle, 0, len(hs.bars)+len(normIn))
					combined = append(combined, normIn...)
					combined = append(combined, hs.bars...)
					merged := trimToContiguousTail(normalizeCandleContinuity(combined, bucketMs), bucketMs)
					if len(merged) > maxHotBarsPerSeries {
						merged = merged[len(merged)-maxHotBarsPerSeries:]
						hs.ramTruncated = true
					}
					hs.bars = merged
				}
			}
		}
		hs.lastAccess = time.Now()
		return
	}

	if !ok {
		hs = &hotCandleSeries{}
		s.hot[key] = hs
	}
	if len(incoming) > 0 {
		normIn := trimToContiguousTail(normalizeCandleContinuity(incoming, bucketMs), bucketMs)
		if len(normIn) > 0 {
			maxGap := bucketMs * 2
			if len(hs.bars) > 0 && maxGap > 0 && normIn[0].T > hs.bars[len(hs.bars)-1].T+maxGap {
				// Existing hot tail is stale across a multi-bar gap: replace instead of stitching a cliff.
				hs.bars = normIn
			} else {
				combined := make([]LighterCandle, 0, len(hs.bars)+len(normIn))
				combined = append(combined, hs.bars...)
				combined = append(combined, normIn...)
				merged := trimToContiguousTail(normalizeCandleContinuity(combined, bucketMs), bucketMs)
				if len(merged) > maxHotBarsPerSeries {
					merged = merged[len(merged)-maxHotBarsPerSeries:]
					hs.ramTruncated = true
				}
				hs.bars = merged
			}
		}
	}
	if markDone {
		hs.backfillDone = true
	}
	hs.lastAccess = time.Now()

	if len(s.hot) > maxHotSeries {
		var oldestK candleKey
		var oldestT time.Time
		first := true
		for k, v := range s.hot {
			if k == key {
				continue
			}
			if first || v.lastAccess.Before(oldestT) {
				oldestK = k
				oldestT = v.lastAccess
				first = false
			}
		}
		if !first {
			delete(s.hot, oldestK)
		}
	}
}

func (s *CandleStore) hydrateHotFromSQLite(marketID int, tf string, bucketMs int64) ([]LighterCandle, int64, bool) {
	rows, latestTs := s.readSQLiteCandles(marketID, tf, maxHotBarsPerSeries)
	var earliestSync int64
	var doneInt int
	if s.db != nil {
		_ = s.db.QueryRow(`SELECT earliest_ts, backfill_done FROM lighter_candle_sync WHERE market_id=? AND tf=?`, marketID, tf).Scan(&earliestSync, &doneInt)
	}
	if len(rows) == 0 {
		return nil, 0, doneInt != 0
	}
	norm := trimToContiguousTail(normalizeCandleContinuity(rows, bucketMs), bucketMs)
	ramTruncated := len(rows) >= maxHotBarsPerSeries || (earliestSync > 0 && len(norm) > 0 && norm[0].T > earliestSync)
	key := candleKey{marketID: marketID, tf: tf}
	s.mu.Lock()
	s.hot[key] = &hotCandleSeries{
		bars:         norm,
		backfillDone: doneInt != 0,
		ramTruncated: ramTruncated,
		lastAccess:   time.Now(),
	}
	s.mu.Unlock()
	if len(norm) > 0 {
		latestTs = norm[len(norm)-1].T
	}
	return norm, latestTs, doneInt != 0
}

func (s *CandleStore) readHotTail(marketID int, tf string, countBack int) ([]LighterCandle, int64, bool, bool) {
	key := candleKey{marketID: marketID, tf: tf}
	s.mu.RLock()
	hs, ok := s.hot[key]
	if !ok || len(hs.bars) == 0 {
		s.mu.RUnlock()
		return nil, 0, false, false
	}
	n := len(hs.bars)
	start := 0
	if n > countBack {
		start = n - countBack
	}
	out := make([]LighterCandle, n-start)
	copy(out, hs.bars[start:])
	latest := hs.bars[n-1].T
	done := hs.backfillDone
	s.mu.RUnlock()
	return out, latest, done, true
}

func (s *CandleStore) readHotBefore(marketID int, tf string, endTsMs int64, countBack int) ([]LighterCandle, bool, bool) {
	key := candleKey{marketID: marketID, tf: tf}
	s.mu.RLock()
	hs, ok := s.hot[key]
	if !ok || len(hs.bars) == 0 {
		s.mu.RUnlock()
		return nil, false, false
	}
	endIdx := sort.Search(len(hs.bars), func(i int) bool { return hs.bars[i].T >= endTsMs })
	// Hot RAM keeps at most maxHotBarsPerSeries newest bars. If the requested window reaches
	// past the left edge of RAM, ONLY treat it as complete when BOTH backfillDone is true
	// AND RAM itself was NOT truncated (otherwise fall through to SQLite for full history!).
	if endIdx < countBack && (!hs.backfillDone || hs.ramTruncated) {
		s.mu.RUnlock()
		return nil, false, false
	}
	start := endIdx - countBack
	if start < 0 {
		start = 0
	}
	out := make([]LighterCandle, endIdx-start)
	copy(out, hs.bars[start:endIdx])
	done := hs.backfillDone
	s.mu.RUnlock()
	return out, done, true
}

func (s *CandleStore) CachedMarketsCount() int64 {
	return s.cachedCount.Load()
}

func (s *CandleStore) PrioritizeMarket(marketID int) {
	select {
	case s.priorityCh <- marketID:
	default:
	}
}

func normalizeTF(tf string) (string, int64) {
	if tf == "1s" {
		tf = "1m"
	}
	if sec, ok := resSeconds[tf]; ok {
		return tf, sec
	}
	return "5m", 300
}

// ApplyLiveTick updates the active candle's mark/index OHLC in RAM across all timeframes (1m..1d),
// anchors adjacent bucket rollovers seamlessly to prev.close, marks them dirty for batch SQLite
// persistence, and pushes live MARKET_CANDLE events for watched markets.
func (s *CandleStore) ApplyLiveTick(marketID int, price, baseSize, quoteSize float64, tsMs int64, publish bool) {
	if s == nil || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return
	}
	if tsMs <= 0 {
		tsMs = time.Now().UnixMilli()
	}
	// Normalize seconds vs milliseconds timestamps
	if tsMs < 1e12 {
		tsMs *= 1000
	}
	if baseSize < 0 {
		baseSize = 0
	}
	if quoteSize < 0 {
		quoteSize = 0
	}

	isRealTrade := baseSize > 0 || quoteSize > 0
	now := time.Now()
	var toPublish []struct {
		tf     string
		candle LighterCandle
	}

	s.mu.Lock()
	for _, tf := range supportedCandleTFs {
		sec := resSeconds[tf]
		stepMs := sec * 1000
		bucketMs := (tsMs / stepMs) * stepMs
		key := candleKey{marketID: marketID, tf: tf}
		ent, exists := s.live[key]
		if !exists || ent.candle.T < bucketMs {
			openPx := price
			if exists && ent.candle.C > 0 && bucketMs-ent.candle.T == stepMs {
				// Chain open directly to the previous bucket's close for seamless candle continuity
				openPx = ent.candle.C
			}
			ent = &liveCandleEntry{
				candle: LighterCandle{
					T: bucketMs,
					O: openPx,
					H: math.Max(openPx, price),
					L: math.Min(openPx, price),
					C: price,
					V: baseSize,
					Q: quoteSize,
				},
				hasTrades: isRealTrade,
				dirty:     true,
			}
			s.live[key] = ent
		} else if ent.candle.T == bucketMs {
			if price > ent.candle.H {
				ent.candle.H = price
			}
			if price < ent.candle.L {
				ent.candle.L = price
			}
			ent.candle.C = price
			ent.candle.V += baseSize
			ent.candle.Q += quoteSize
			if isRealTrade {
				ent.hasTrades = true
			}
			ent.dirty = true
		} else {
			// Out-of-order older tick: ignore live bucket mutation
			continue
		}
		s.updateHotTailLocked(key, ent.candle, stepMs)

		if publish && s.hub != nil {
			lastAt := s.lastPubAt[key]
			lastPx := s.lastPubPx[key]
			if now.Sub(lastAt) >= 250*time.Millisecond || lastPx != price {
				if now.Sub(lastAt) >= 120*time.Millisecond {
					s.lastPubAt[key] = now
					s.lastPubPx[key] = price
					toPublish = append(toPublish, struct {
						tf     string
						candle LighterCandle
					}{tf: tf, candle: ent.candle})
				}
			}
		}
	}
	s.mu.Unlock()

	if len(toPublish) > 0 && s.hub != nil {
		topic := fmt.Sprintf("market:%d", marketID)
		for _, item := range toPublish {
			s.hub.PublishTopic(topic, "MARKET_CANDLE", map[string]any{
				"marketId":   marketID,
				"resolution": item.tf,
				"candle":     item.candle,
			})
		}
	}
}

// ApplyTradeVolume accumulates live trade volume into the active candle bucket without
// letting thin-book outlier trade prints spike or disconnect continuous Mark Price OHLC.
func (s *CandleStore) ApplyTradeVolume(marketID int, price, baseSize, quoteSize float64, tsMs int64, publish bool) {
	if s == nil || (baseSize <= 0 && quoteSize <= 0) {
		return
	}
	if tsMs <= 0 {
		tsMs = time.Now().UnixMilli()
	}
	if tsMs < 1e12 {
		tsMs *= 1000
	}
	if baseSize < 0 {
		baseSize = 0
	}
	if quoteSize < 0 {
		quoteSize = 0
	}

	now := time.Now()
	var toPublish []struct {
		tf     string
		candle LighterCandle
	}

	s.mu.Lock()
	for _, tf := range supportedCandleTFs {
		sec := resSeconds[tf]
		stepMs := sec * 1000
		bucketMs := (tsMs / stepMs) * stepMs
		key := candleKey{marketID: marketID, tf: tf}
		ent, exists := s.live[key]
		if exists && ent.candle.T == bucketMs {
			ent.candle.V += baseSize
			ent.candle.Q += quoteSize
			ent.hasTrades = true
			ent.dirty = true
		} else if (!exists || ent.candle.T < bucketMs) && price > 0 && !math.IsNaN(price) && !math.IsInf(price, 0) {
			openPx := price
			if exists && ent.candle.C > 0 && bucketMs-ent.candle.T == stepMs {
				openPx = ent.candle.C
			}
			ent = &liveCandleEntry{
				candle: LighterCandle{
					T: bucketMs,
					O: openPx,
					H: math.Max(openPx, price),
					L: math.Min(openPx, price),
					C: price,
					V: baseSize,
					Q: quoteSize,
				},
				hasTrades: true,
				dirty:     true,
			}
			s.live[key] = ent
		} else {
			continue
		}
		s.updateHotTailLocked(key, ent.candle, stepMs)

		if publish && s.hub != nil {
			lastAt := s.lastPubAt[key]
			if now.Sub(lastAt) >= 200*time.Millisecond {
				s.lastPubAt[key] = now
				toPublish = append(toPublish, struct {
					tf     string
					candle LighterCandle
				}{tf: tf, candle: ent.candle})
			}
		}
	}
	s.mu.Unlock()

	if len(toPublish) > 0 && s.hub != nil {
		topic := fmt.Sprintf("market:%d", marketID)
		for _, item := range toPublish {
			s.hub.PublishTopic(topic, "MARKET_CANDLE", map[string]any{
				"marketId":   marketID,
				"resolution": item.tf,
				"candle":     item.candle,
			})
		}
	}
}

// GetCandles reads candles from the hot RAM series cache first (<0.1ms), falling back to SQLite (<2ms).
// Automatically self-heals cold misses and stale heads via singleflight REST reconciliation,
// and overlays the live open candle from RAM seamlessly.
func (s *CandleStore) GetCandles(ctx context.Context, marketID int, res string, countBack int) ([]LighterCandle, error) {
	tf, sec := normalizeTF(res)
	if countBack < 20 {
		countBack = 20
	}
	if countBack > 1000 {
		countBack = 1000
	}

	bucketMs := sec * 1000
	nowMs := time.Now().UnixMilli()
	currentBucketMs := (nowMs / bucketMs) * bucketMs
	prevClosedBucketMs := currentBucketMs - bucketMs

	rows, latestTs, backfillDone, hotHit := s.readHotTail(marketID, tf, countBack)
	hotStale := latestTs == 0 || latestTs < prevClosedBucketMs
	hotGap, _ := findNewestGap(rows, bucketMs)
	if !hotHit || (len(rows) < countBack && !backfillDone) || hotStale || hotGap {
		allHot, lts, done := s.hydrateHotFromSQLite(marketID, tf, bucketMs)
		if len(allHot) > 0 {
			start := 0
			if len(allHot) > countBack {
				start = len(allHot) - countBack
			}
			rows = make([]LighterCandle, len(allHot)-start)
			copy(rows, allHot[start:])
			latestTs = lts
			backfillDone = done
		} else {
			rows = nil
			latestTs = 0
			backfillDone = done
		}
	}

	key := candleKey{marketID: marketID, tf: tf}
	s.mu.RLock()
	lastSync := s.headSyncAt[key]
	s.mu.RUnlock()

	staleCooldownOK := lastSync.IsZero() || time.Since(lastSync) >= 15*time.Second
	bgCooldown := 45 * time.Second
	if sec >= 900 {
		bgCooldown = 60 * time.Second
	}
	if sec >= 3600 {
		bgCooldown = 120 * time.Second
	}
	bgCooldownOK := lastSync.IsZero() || time.Since(lastSync) >= bgCooldown

	hasGap, _ := findNewestGap(rows, bucketMs)

	isCold := len(rows) == 0 || (len(rows) < minInt(countBack, 40) && !backfillDone && staleCooldownOK)
	headStale := latestTs > 0 && latestTs < prevClosedBucketMs

	if isCold || ((headStale || hasGap) && staleCooldownOK) {
		fetchCount := countBack + 40
		if fetchCount < 500 {
			fetchCount = 500
		}
		if fetchCount > 500 {
			fetchCount = 500
		}
		fetchCtx := ctx
		var cancel context.CancelFunc
		if len(rows) > 0 {
			// Already have local cached candles: bound upstream reconciliation so response never stalls.
			fetchCtx, cancel = context.WithTimeout(ctx, 3000*time.Millisecond)
		}
		err := s.fetchAndPersistSingleflight(fetchCtx, marketID, tf, fetchCount, 0)
		if cancel != nil {
			cancel()
		}
		if err == nil {
			rows, latestTs, backfillDone, _ = s.readHotTail(marketID, tf, countBack)
			if len(rows) == 0 {
				rows, latestTs = s.readSQLiteCandles(marketID, tf, countBack)
			}
		} else if len(rows) == 0 {
			return nil, err
		}
	} else if latestTs < currentBucketMs && bgCooldownOK {
		// Cache already has up through prevClosedBucketMs: return immediately (<0.1ms) and reconcile head asynchronously.
		s.mu.Lock()
		s.headSyncAt[key] = time.Now()
		s.mu.Unlock()
		go s.refreshHeadAsync(marketID, tf, 120)
	}

	// Keep sibling timeframes warm in RAM/SQLite so switching 1m/5m/15m/1h/4h/1d is instant
	s.PrioritizeMarket(marketID)

	// Proactively keep 1 older chunk warmed behind the initial view so left-scrolling hits cache immediately
	if !backfillDone && len(rows) >= 200 && rows[0].T > 1000 && !s.hasEnoughOlderInSQLite(marketID, tf, rows[0].T, 200) {
		go s.prefetchOlderAsync(marketID, tf, 500, (rows[0].T/1000)-1)
	}

	// Overlay live open candle from RAM ONLY when it matches the latest bar or is immediately adjacent
	// (never append a detached bar across a timestamp gap).
	s.mu.RLock()
	ent := s.live[key]
	var liveCopy *LighterCandle
	if ent != nil && ent.candle.T > 0 && ent.candle.C > 0 {
		cp := ent.candle
		liveCopy = &cp
	}
	s.mu.RUnlock()

	if liveCopy != nil {
		if len(rows) == 0 {
			rows = append(rows, *liveCopy)
		} else {
			last := &rows[len(rows)-1]
			if last.T == liveCopy.T {
				if liveCopy.H > last.H {
					last.H = liveCopy.H
				}
				if liveCopy.L < last.L || last.L <= 0 {
					last.L = liveCopy.L
				}
				last.C = liveCopy.C
				if liveCopy.V > last.V {
					last.V = liveCopy.V
				}
				if liveCopy.Q > last.Q {
					last.Q = liveCopy.Q
				}
			} else if liveCopy.T > last.T && liveCopy.T-last.T <= bucketMs {
				// Always anchor open of the adjacent live bar seamlessly to previous closed bar's close
				if last.C > 0 {
					liveCopy.O = last.C
					if liveCopy.O > liveCopy.H {
						liveCopy.H = liveCopy.O
					}
					if liveCopy.O < liveCopy.L || liveCopy.L <= 0 {
						liveCopy.L = liveCopy.O
					}
				}
				rows = append(rows, *liveCopy)
				if len(rows) > countBack {
					rows = rows[len(rows)-countBack:]
				}
			} else if liveCopy.T > last.T+bucketMs && staleCooldownOK {
				// Live WS ticks are ahead of cached head across a gap: trigger async head reconciliation.
				go s.refreshHeadAsync(marketID, tf, 250)
			}
		}
	}

	return trimToContiguousTail(normalizeCandleContinuity(rows, bucketMs), bucketMs), nil
}

// GetCandlesBundle returns candles for all 6 timeframes (1m..1d) in one parallel call
// so the frontend can pre-warm all timeframe tabs in a single gzipped roundtrip.
func (s *CandleStore) GetCandlesBundle(ctx context.Context, marketID int, countBack int) map[string][]LighterCandle {
	if countBack < 50 {
		countBack = 50
	}
	if countBack > 500 {
		countBack = 500
	}
	bctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	out := make(map[string][]LighterCandle, len(supportedCandleTFs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)

	for _, tf := range supportedCandleTFs {
		tf := tf
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-bctx.Done():
				return
			}
			defer func() { <-sem }()

			rows, err := s.GetCandles(bctx, marketID, tf, countBack)
			if err == nil && len(rows) > 0 {
				mu.Lock()
				out[tf] = rows
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// GetCandlesBefore serves historical candles strictly older than endTsMs for infinite chart left-scroll.
// Reads hot RAM first (<0.1ms), falls back to SQLite (<2ms), triggers speculative background prefetch
// for the next chunk, and pulls/persists older batches from Lighter REST via singleflight on cache miss.
func (s *CandleStore) GetCandlesBefore(ctx context.Context, marketID int, res string, countBack int, endTsMs int64) ([]LighterCandle, error) {
	tf, sec := normalizeTF(res)
	bucketMs := sec * 1000
	if countBack < 20 {
		countBack = 20
	}
	if countBack > 1000 {
		countBack = 1000
	}
	if endTsMs <= 0 {
		return s.GetCandles(ctx, marketID, tf, countBack)
	}
	if endTsMs < 1e12 {
		endTsMs *= 1000
	}

	// Fast path 0: entire older page already resides in hot RAM (<0.1ms, zero SQLite lock!)
	if hotRows, done, hit := s.readHotBefore(marketID, tf, endTsMs, countBack); hit {
		hotBoundaryOK := len(hotRows) == 0 || endTsMs-hotRows[len(hotRows)-1].T <= bucketMs*2
		hotGap, _ := findNewestGap(hotRows, bucketMs)
		if hotBoundaryOK && !hotGap {
			if !done && len(hotRows) > 0 && hotRows[0].T > 1000 && !s.hasEnoughOlderInSQLite(marketID, tf, hotRows[0].T, countBack) {
				go s.prefetchOlderAsync(marketID, tf, 500, (hotRows[0].T/1000)-1)
			}
			return hotRows, nil
		}
	}

	rows := s.readSQLiteCandlesBefore(marketID, tf, endTsMs, countBack)

	var backfillDone int
	if s.db != nil {
		_ = s.db.QueryRow(`SELECT backfill_done FROM lighter_candle_sync WHERE market_id=? AND tf=?`, marketID, tf).Scan(&backfillDone)
	}

	boundaryGap := len(rows) > 0 && endTsMs-rows[len(rows)-1].T > bucketMs*2
	internalGap, gapAtTs := findNewestGap(rows, bucketMs)

	// Fast path 1: full contiguous page already cached in SQLite (<2ms)
	if len(rows) >= countBack && !boundaryGap && !internalGap {
		if backfillDone == 0 && rows[0].T > 1000 && !s.hasEnoughOlderInSQLite(marketID, tf, rows[0].T, countBack) {
			go s.prefetchOlderAsync(marketID, tf, 500, (rows[0].T/1000)-1)
		}
		return trimToContiguousTail(normalizeCandleContinuity(rows, bucketMs), bucketMs), nil
	}

	// Fast path 2: deep backfill already reached exchange genesis and no gap exists
	if backfillDone != 0 && !boundaryGap && !internalGap {
		return trimToContiguousTail(normalizeCandleContinuity(rows, bucketMs), bucketMs), nil
	}

	// Fast path 3: substantial contiguous partial page already in SQLite -> return immediately & prefetch older chunk asynchronously
	fastThreshold := minInt(countBack/2, 100)
	if len(rows) >= fastThreshold && !boundaryGap && !internalGap && rows[0].T > 1000 {
		go s.prefetchOlderAsync(marketID, tf, 500, (rows[0].T/1000)-1)
		return trimToContiguousTail(normalizeCandleContinuity(rows, bucketMs), bucketMs), nil
	}

	// Cache miss or gap detected: fetch 500 older bars from Lighter REST and persist to SQLite.
	// Lighter /api/v1/markPriceCandles treats end_timestamp inclusively, so stepping back by 1 second guarantees zero gap.
	fetchEndSec := (endTsMs / 1000) - 1
	if boundaryGap {
		fetchEndSec = (endTsMs / 1000) - 1
	} else if internalGap && gapAtTs > 1000 {
		fetchEndSec = (gapAtTs / 1000) - 1
	} else if len(rows) > 0 && rows[0].T > 1000 {
		fetchEndSec = (rows[0].T / 1000) - 1
	}
	if fetchEndSec <= 0 {
		return trimToContiguousTail(normalizeCandleContinuity(rows, bucketMs), bucketMs), nil
	}
	if err := s.fetchAndPersistSingleflight(ctx, marketID, tf, 500, fetchEndSec); err != nil && len(rows) == 0 {
		return nil, err
	}
	fresh := trimToContiguousTail(normalizeCandleContinuity(s.readSQLiteCandlesBefore(marketID, tf, endTsMs, countBack), bucketMs), bucketMs)
	// Never return disconnected ancient bars across a multi-bar gap before endTsMs.
	if len(fresh) > 0 && endTsMs-fresh[len(fresh)-1].T > bucketMs*2 {
		return nil, nil
	}
	if len(fresh) >= countBack && fresh[0].T > 1000 && !s.hasEnoughOlderInSQLite(marketID, tf, fresh[0].T, countBack) {
		go s.prefetchOlderAsync(marketID, tf, 500, (fresh[0].T/1000)-1)
	}
	return fresh, nil
}

func (s *CandleStore) hasEnoughOlderInSQLite(marketID int, tf string, beforeTsMs int64, minRows int) bool {
	if s == nil || s.db == nil || minRows <= 0 {
		return false
	}
	var cnt int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM lighter_candles
			WHERE market_id = ? AND tf = ? AND ts < ?
			LIMIT ?
		)
	`, marketID, tf, beforeTsMs, minRows).Scan(&cnt)
	return err == nil && cnt >= minRows
}

func (s *CandleStore) refreshHeadAsync(marketID int, tf string, countBack int) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	_ = s.fetchAndPersistSingleflight(ctx, marketID, tf, countBack, 0)
}

func (s *CandleStore) prefetchOlderAsync(marketID int, tf string, countBack int, endSec int64) {
	if endSec <= 0 {
		return
	}
	if s.db != nil {
		var done int
		if s.db.QueryRow(`SELECT backfill_done FROM lighter_candle_sync WHERE market_id=? AND tf=?`, marketID, tf).Scan(&done) == nil && done != 0 {
			key := candleKey{marketID: marketID, tf: tf}
			s.mu.Lock()
			if hs, ok := s.hot[key]; ok {
				hs.backfillDone = true
			}
			s.mu.Unlock()
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	_ = s.fetchAndPersistSingleflight(ctx, marketID, tf, countBack, endSec)
}

func (s *CandleStore) readSQLiteCandlesBefore(marketID int, tf string, endTsMs int64, limit int) []LighterCandle {
	if s == nil || s.db == nil {
		return nil
	}
	rows, err := s.db.Query(`
		SELECT ts, o, h, l, c, v, q
		FROM lighter_candles
		WHERE market_id = ? AND tf = ? AND ts < ?
		ORDER BY ts DESC
		LIMIT ?
	`, marketID, tf, endTsMs, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()

	out := make([]LighterCandle, 0, limit)
	for rows.Next() {
		var c LighterCandle
		if rows.Scan(&c.T, &c.O, &c.H, &c.L, &c.C, &c.V, &c.Q) == nil && c.T > 0 && c.C > 0 {
			out = append(out, c)
		}
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (s *CandleStore) readSQLiteCandles(marketID int, tf string, limit int) ([]LighterCandle, int64) {
	if s == nil || s.db == nil {
		return nil, 0
	}
	rows, err := s.db.Query(`
		SELECT ts, o, h, l, c, v, q
		FROM lighter_candles
		WHERE market_id = ? AND tf = ?
		ORDER BY ts DESC
		LIMIT ?
	`, marketID, tf, limit)
	if err != nil {
		return nil, 0
	}
	defer rows.Close()

	out := make([]LighterCandle, 0, limit)
	for rows.Next() {
		var c LighterCandle
		if rows.Scan(&c.T, &c.O, &c.H, &c.L, &c.C, &c.V, &c.Q) == nil && c.T > 0 && c.C > 0 {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return nil, 0
	}
	// Reverse DESC -> ASC
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, out[len(out)-1].T
}

func (s *CandleStore) fetchAndPersistSingleflight(ctx context.Context, marketID int, tf string, countBack int, endSec int64) error {
	key := fmt.Sprintf("%d:%s:%d", marketID, tf, endSec)
	s.mu.Lock()
	if existing, ok := s.inflight[key]; ok {
		s.mu.Unlock()
		select {
		case <-existing.done:
			return existing.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	call := &inflightFetch{done: make(chan struct{})}
	s.inflight[key] = call
	s.mu.Unlock()

	err := s.fetchAndPersist(ctx, marketID, tf, countBack, endSec)

	s.mu.Lock()
	call.err = err
	close(call.done)
	delete(s.inflight, key)
	s.mu.Unlock()
	return err
}

func (s *CandleStore) fetchAndPersist(ctx context.Context, marketID int, tf string, countBack int, endSec int64) error {
	candles, err := s.lighter.fetchUpstreamCandles(ctx, marketID, tf, countBack, endSec)
	if err != nil {
		return err
	}
	if endSec == 0 {
		s.mu.Lock()
		s.headSyncAt[candleKey{marketID: marketID, tf: tf}] = time.Now()
		s.mu.Unlock()
	}
	if len(candles) == 0 {
		if endSec > 0 {
			// Mark deep backfill done when exchange returns no older candles.
			_, _ = s.db.Exec(`
				INSERT INTO lighter_candle_sync (market_id, tf, earliest_ts, latest_ts, backfill_done, updated_at)
				VALUES (?, ?, 0, 0, 1, ?)
				ON CONFLICT(market_id, tf) DO UPDATE SET backfill_done=1, updated_at=excluded.updated_at
			`, marketID, tf, time.Now().UnixMilli())
		}
		return nil
	}
	return s.persistBatchWithMode(marketID, tf, candles, endSec > 0 && len(candles) < 20, endSec > 0)
}

func (s *CandleStore) persistBatch(marketID int, tf string, candles []LighterCandle, markDone bool) error {
	return s.persistBatchWithMode(marketID, tf, candles, markDone, false)
}

func (s *CandleStore) persistBatchWithMode(marketID int, tf string, candles []LighterCandle, markDone bool, isHistorical bool) error {
	if s == nil || s.db == nil || len(candles) == 0 {
		return nil
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].T < candles[j].T })
	earliest := candles[0].T
	latest := candles[len(candles)-1].T
	now := time.Now().UnixMilli()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	_, sec := normalizeTF(tf)
	bucketMs := sec * 1000
	currentBucketMs := (now / bucketMs) * bucketMs

	// Authoritative exchange bars overwrite closed candles completely (fixing any mid-candle open or 0-vol stub)
	// and reconcile open-candle OHLCV cleanly with live ticks.
	stmt, err := tx.Prepare(`
		INSERT INTO lighter_candles (market_id, tf, ts, o, h, l, c, v, q)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(market_id, tf, ts) DO UPDATE SET
			o = excluded.o,
			h = CASE WHEN excluded.ts < ? THEN excluded.h ELSE MAX(lighter_candles.h, excluded.h) END,
			l = CASE WHEN excluded.ts < ? OR lighter_candles.l <= 0 THEN excluded.l ELSE MIN(lighter_candles.l, excluded.l) END,
			c = excluded.c,
			v = CASE WHEN excluded.ts < ? THEN excluded.v ELSE MAX(lighter_candles.v, excluded.v) END,
			q = CASE WHEN excluded.ts < ? THEN excluded.q ELSE MAX(lighter_candles.q, excluded.q) END
	`)
	if err != nil {
		return err
	}
	var latestOpenBar *LighterCandle
	for _, c := range candles {
		if c.T <= 0 || c.C <= 0 {
			continue
		}
		ts := c.T
		if ts < 1e12 {
			ts *= 1000
		}
		if _, err := stmt.Exec(marketID, tf, ts, c.O, c.H, c.L, c.C, c.V, c.Q, currentBucketMs, currentBucketMs, currentBucketMs, currentBucketMs); err != nil {
			_ = stmt.Close()
			return err
		}
		if ts == currentBucketMs {
			cp := c
			cp.T = ts
			latestOpenBar = &cp
		}
	}
	_ = stmt.Close()

	if earliest < 1e12 {
		earliest *= 1000
	}
	if latest < 1e12 {
		latest *= 1000
	}
	doneInt := 0
	if markDone {
		doneInt = 1
	}
	_, err = tx.Exec(`
		INSERT INTO lighter_candle_sync (market_id, tf, earliest_ts, latest_ts, backfill_done, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(market_id, tf) DO UPDATE SET
			earliest_ts = CASE WHEN lighter_candle_sync.earliest_ts = 0 OR excluded.earliest_ts < lighter_candle_sync.earliest_ts THEN excluded.earliest_ts ELSE lighter_candle_sync.earliest_ts END,
			latest_ts   = CASE WHEN excluded.latest_ts > lighter_candle_sync.latest_ts THEN excluded.latest_ts ELSE lighter_candle_sync.latest_ts END,
			backfill_done = MAX(lighter_candle_sync.backfill_done, excluded.backfill_done),
			updated_at  = excluded.updated_at
	`, marketID, tf, earliest, latest, doneInt, now)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	// Sync RAM hot series + live bar with authoritative OHLCV from exchange REST
	key := candleKey{marketID: marketID, tf: tf}
	s.mu.Lock()
	s.mergeHotLocked(key, candles, markDone, bucketMs, isHistorical)
	if latestOpenBar != nil {
		ent := s.live[key]
		if ent == nil || ent.candle.T < latestOpenBar.T {
			s.live[key] = &liveCandleEntry{
				candle:    *latestOpenBar,
				hasTrades: latestOpenBar.V > 0 || latestOpenBar.Q > 0,
				dirty:     false,
			}
		} else if ent.candle.T == latestOpenBar.T {
			ent.candle.O = latestOpenBar.O
			if latestOpenBar.H > ent.candle.H {
				ent.candle.H = latestOpenBar.H
			}
			if latestOpenBar.L > 0 && (ent.candle.L <= 0 || latestOpenBar.L < ent.candle.L) {
				ent.candle.L = latestOpenBar.L
			}
			if latestOpenBar.V > ent.candle.V {
				ent.candle.V = latestOpenBar.V
				ent.hasTrades = true
			}
			if latestOpenBar.Q > ent.candle.Q {
				ent.candle.Q = latestOpenBar.Q
				ent.hasTrades = true
			}
		}
	}
	s.mu.Unlock()
	s.refreshCachedCount()
	return nil
}

func (s *CandleStore) runFlushLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.flushDirty()
			return
		case <-t.C:
			s.flushDirty()
		}
	}
}

func (s *CandleStore) flushDirty() {
	if s == nil || s.db == nil {
		return
	}
	type item struct {
		key    candleKey
		candle LighterCandle
	}
	var batch []item
	s.mu.Lock()
	for k, ent := range s.live {
		if ent.dirty && ent.candle.T > 0 && ent.candle.C > 0 {
			batch = append(batch, item{key: k, candle: ent.candle})
			ent.dirty = false
		}
	}
	s.mu.Unlock()
	if len(batch) == 0 {
		return
	}

	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
		INSERT INTO lighter_candles (market_id, tf, ts, o, h, l, c, v, q)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(market_id, tf, ts) DO UPDATE SET
			h = MAX(lighter_candles.h, excluded.h),
			l = CASE WHEN lighter_candles.l <= 0 THEN excluded.l ELSE MIN(lighter_candles.l, excluded.l) END,
			c = excluded.c,
			v = MAX(lighter_candles.v, excluded.v),
			q = MAX(lighter_candles.q, excluded.q)
	`)
	if err != nil {
		return
	}
	now := time.Now().UnixMilli()
	for _, it := range batch {
		// Guard against ever creating a detached island bar across a downtime gap:
		// only persist if this bar or its immediate predecessor already exists in SQLite.
		_, sec := normalizeTF(it.key.tf)
		prevTs := it.candle.T - sec*1000
		var exists int
		_ = tx.QueryRow(`SELECT 1 FROM lighter_candles WHERE market_id=? AND tf=? AND ts IN (?, ?) LIMIT 1`,
			it.key.marketID, it.key.tf, it.candle.T, prevTs).Scan(&exists)
		if exists == 0 {
			continue
		}
		o, h, l, c := it.candle.O, it.candle.H, it.candle.L, it.candle.C
		var prevClose float64
		if tx.QueryRow(`SELECT c FROM lighter_candles WHERE market_id=? AND tf=? AND ts=? LIMIT 1`,
			it.key.marketID, it.key.tf, prevTs).Scan(&prevClose) == nil && prevClose > 0 {
			o = prevClose
			if o > h {
				h = o
			}
			if o < l || l <= 0 {
				l = o
			}
		}
		_, _ = stmt.Exec(it.key.marketID, it.key.tf, it.candle.T, o, h, l, c, it.candle.V, it.candle.Q)
		_, _ = tx.Exec(`
			INSERT INTO lighter_candle_sync (market_id, tf, earliest_ts, latest_ts, backfill_done, updated_at)
			VALUES (?, ?, ?, ?, 0, ?)
			ON CONFLICT(market_id, tf) DO UPDATE SET
				latest_ts = MAX(lighter_candle_sync.latest_ts, excluded.latest_ts),
				updated_at = excluded.updated_at
		`, it.key.marketID, it.key.tf, it.candle.T, it.candle.T, now)
	}
	_ = stmt.Close()
	_ = tx.Commit()
}

func (s *CandleStore) refreshCachedCount() {
	if s == nil || s.db == nil {
		return
	}
	var n int64
	if err := s.db.QueryRow(`SELECT COUNT(DISTINCT market_id) FROM lighter_candle_sync WHERE latest_ts > 0`).Scan(&n); err == nil {
		s.cachedCount.Store(n)
	}
}

// runBackfillLoop gently downloads full candle history across all Perps + Spot markets
// while respecting Lighter's free REST rate limit (~32 req/min).
func (s *CandleStore) runBackfillLoop(ctx context.Context) {
	// Wait briefly so initial boot & WebSocket subscribe complete first
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Second):
	}

	// Rate limit: 1 market-TF pair (markPriceCandles + candles volume = 2 req) every 3.0s (~40 req/min, safely below 60 req/min free cap)
	ticker := time.NewTicker(3000 * time.Millisecond)
	defer ticker.Stop()

	// Priority order for stale-head healing and deep history backfill
	stageTFs := []string{"15m", "1h", "5m", "1m", "4h", "1d"}
	marketIdx := 0
	tfIdx := 0
	headAttemptedAt := make(map[candleKey]time.Time)

	for {
		select {
		case <-ctx.Done():
			return
		case prioID := <-s.priorityCh:
			for _, tf := range []string{"15m", "1h", "5m", "1m", "4h", "1d"} {
				if ctx.Err() != nil {
					return
				}
				if s.tfNeedsWarm(prioID, tf) {
					_ = s.fetchAndPersistSingleflight(ctx, prioID, tf, 500, 0)
					select {
					case <-ctx.Done():
						return
					case <-time.After(350 * time.Millisecond):
					}
				}
			}
		case <-ticker.C:
			allIDs := s.orderedMarketIDs()
			if len(allIDs) == 0 {
				continue
			}

			// Phase A (ALWAYS FIRST): heal any missing or stale (>2 bars behind) head across ALL markets & TFs
			// before spending any REST budget on deep historical backfill.
			if staleMid, staleTF, ok := s.nextStaleOrMissingHead(allIDs, stageTFs, headAttemptedAt); ok {
				headAttemptedAt[candleKey{marketID: staleMid, tf: staleTF}] = time.Now()
				if fErr := s.fetchAndPersistSingleflight(ctx, staleMid, staleTF, 500, 0); fErr != nil {
					log.Printf("candle head heal market=%d tf=%s: %v", staleMid, staleTF, fErr)
				}
				continue
			}

			// Phase B: all market heads are live & contiguous -> walk history backwards safely.
			if marketIdx >= len(allIDs) {
				marketIdx = 0
				tfIdx = (tfIdx + 1) % len(stageTFs)
			}
			mid := allIDs[marketIdx]
			tf := stageTFs[tfIdx]
			marketIdx++

			var earliest, latest int64
			var done int
			err := s.db.QueryRow(`SELECT earliest_ts, latest_ts, backfill_done FROM lighter_candle_sync WHERE market_id=? AND tf=?`, mid, tf).Scan(&earliest, &latest, &done)
			_, sec := normalizeTF(tf)
			bucketMs := sec * 1000
			prevClosedMs := ((time.Now().UnixMilli() / bucketMs) * bucketMs) - bucketMs
			if err == sql.ErrNoRows || latest == 0 || latest < prevClosedMs {
				if fErr := s.fetchAndPersistSingleflight(ctx, mid, tf, 500, 0); fErr != nil {
					log.Printf("candle backfill warm market=%d tf=%s: %v", mid, tf, fErr)
				}
				continue
			}
			if done == 0 && earliest > 0 {
				// Walk history all the way back to exchange genesis (only marks backfill_done=1
				// when Lighter Mainnet itself returns no older candles).
				endSec := (earliest / 1000) - 1
				if endSec > 0 {
					_ = s.fetchAndPersistSingleflight(ctx, mid, tf, 500, endSec)
				}
			}
		}
	}
}

func (s *CandleStore) nextStaleOrMissingHead(allIDs []int, stageTFs []string, attempted map[candleKey]time.Time) (int, string, bool) {
	if s == nil || s.db == nil {
		return 0, "", false
	}
	latestByKey := make(map[candleKey]int64, len(allIDs)*len(stageTFs))
	rows, err := s.db.Query(`SELECT market_id, tf, latest_ts FROM lighter_candle_sync`)
	if err == nil {
		for rows.Next() {
			var k candleKey
			var lts int64
			if rows.Scan(&k.marketID, &k.tf, &lts) == nil {
				latestByKey[k] = lts
			}
		}
		_ = rows.Close()
	}

	now := time.Now()
	nowMs := now.UnixMilli()
	for _, tf := range stageTFs {
		_, sec := normalizeTF(tf)
		bucketMs := sec * 1000
		// Allow 2 bars slack so live WS bars waiting for 2s SQLite flush are not treated as stale.
		staleBeforeMs := ((nowMs / bucketMs) * bucketMs) - 2*bucketMs
		for _, mid := range allIDs {
			k := candleKey{marketID: mid, tf: tf}
			if lastTry, ok := attempted[k]; ok && now.Sub(lastTry) < 90*time.Second {
				continue
			}
			lts, exists := latestByKey[k]
			if !exists || lts == 0 || lts < staleBeforeMs {
				return mid, tf, true
			}
		}
	}
	return 0, "", false
}

func (s *CandleStore) tfNeedsWarm(marketID int, tf string) bool {
	var latest int64
	err := s.db.QueryRow(`SELECT latest_ts FROM lighter_candle_sync WHERE market_id=? AND tf=?`, marketID, tf).Scan(&latest)
	if err != nil || latest == 0 {
		return true
	}
	return time.Now().UnixMilli()-latest > 10*60*1000
}

func (s *CandleStore) orderedMarketIDs() []int {
	perps := s.lighter.GetPerps()
	spots := s.lighter.GetSpots()
	// Interleave top spots first so all 12 spot pairs + top perps warm immediately
	out := make([]int, 0, len(perps)+len(spots))
	seen := make(map[int]bool, len(perps)+len(spots))
	topPerps := minInt(len(perps), 25)
	for i := 0; i < topPerps; i++ {
		if !seen[perps[i].MarketID] {
			seen[perps[i].MarketID] = true
			out = append(out, perps[i].MarketID)
		}
	}
	for _, sp := range spots {
		if !seen[sp.MarketID] {
			seen[sp.MarketID] = true
			out = append(out, sp.MarketID)
		}
	}
	for i := topPerps; i < len(perps); i++ {
		if !seen[perps[i].MarketID] {
			seen[perps[i].MarketID] = true
			out = append(out, perps[i].MarketID)
		}
	}
	return out
}
