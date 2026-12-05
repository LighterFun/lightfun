import type { LighterCandle, MarketTrade, OrderBookSnapshot } from "@lighter-pad/shared";
import { api } from "./api";

export type CoreCandleTF = "1m" | "5m" | "15m" | "1h" | "4h" | "1d";

export const CORE_TF_SECONDS: Record<CoreCandleTF, number> = {
  "1m": 60,
  "5m": 300,
  "15m": 900,
  "1h": 3600,
  "4h": 14400,
  "1d": 86400,
};

export interface CachedCandleEntry {
  bars: LighterCandle[];
  hasMore: boolean;
  fetchedAt: number;
}

export interface CachedMarketDetail {
  orderBook: OrderBookSnapshot | null;
  trades: MarketTrade[];
  fetchedAt: number;
}

const MAX_CACHED_SERIES = 72; // up to 12 markets x 6 TFs warm in browser RAM
const MAX_CACHED_BARS_PER_SERIES = 3000;
const MAX_CACHED_DETAILS = 48;

const seriesCache = new Map<string, CachedCandleEntry>();
const detailCache = new Map<number, CachedMarketDetail>();
const inflightSeries = new Map<string, Promise<LighterCandle[]>>();
const inflightDetails = new Map<number, Promise<CachedMarketDetail | null>>();
const inflightBundles = new Map<number, Promise<void>>();
const bundleWarmedAt = new Map<number, number>();

function makeSeriesKey(marketId: number, tf: CoreCandleTF): string {
  return `${marketId}:${tf}`;
}

export function normalizeClientCandles(list: LighterCandle[], tfSec = 0): LighterCandle[] {
  const bySec = new Map<number, LighterCandle>();
  for (const c of list) {
    if (!c || !Number.isFinite(c.t) || c.t <= 0 || !Number.isFinite(c.c) || c.c <= 0) continue;
    const o = Number.isFinite(c.o) && c.o > 0 ? c.o : c.c;
    const h = Math.max(Number.isFinite(c.h) ? c.h : c.c, o, c.c);
    const l = Math.min(Number.isFinite(c.l) && c.l > 0 ? c.l : c.c, o, c.c);
    bySec.set(Math.floor(c.t / 1000), { ...c, o, h, l });
  }
  let sorted = Array.from(bySec.entries())
    .sort((a, b) => a[0] - b[0])
    .map(([, c]) => c);

  if (tfSec > 0) {
    const stepMs = tfSec * 1000;
    // Never allow a multi-bar gap (> 2 bars) to stitch disconnected months together (e.g. Aug -> Nov).
    const maxGapMs = stepMs * 2;
    for (let i = sorted.length - 1; i >= 1; i--) {
      if (sorted[i].t - sorted[i - 1].t > maxGapMs) {
        sorted = sorted.slice(i);
        break;
      }
    }
    for (let i = 1; i < sorted.length; i++) {
      const prev = sorted[i - 1];
      const cur = sorted[i];
      if (cur.t - prev.t === stepMs && prev.c > 0 && cur.o !== prev.c) {
        const nextO = prev.c;
        sorted[i] = {
          ...cur,
          o: nextO,
          h: Math.max(cur.h, nextO, cur.c),
          l: Math.min(cur.l, nextO, cur.c),
        };
      }
    }
  }
  return sorted;
}

function touchSeries(key: string, entry: CachedCandleEntry): void {
  seriesCache.delete(key);
  seriesCache.set(key, entry);
  if (seriesCache.size > MAX_CACHED_SERIES) {
    const oldestKey = seriesCache.keys().next().value;
    if (oldestKey !== undefined) {
      seriesCache.delete(oldestKey);
    }
  }
}

export function getCachedCandles(marketId: number, tf: CoreCandleTF): CachedCandleEntry | null {
  const key = makeSeriesKey(marketId, tf);
  const existing = seriesCache.get(key);
  if (!existing || existing.bars.length === 0) return null;
  // Promote in LRU order
  seriesCache.delete(key);
  seriesCache.set(key, existing);
  return existing;
}

export function setCachedCandles(
  marketId: number,
  tf: CoreCandleTF,
  rawBars: LighterCandle[],
  opts?: { hasMore?: boolean; mergeExisting?: boolean },
): LighterCandle[] {
  const key = makeSeriesKey(marketId, tf);
  const prev = seriesCache.get(key);
  const tfSec = CORE_TF_SECONDS[tf];

  const source =
    opts?.mergeExisting && prev && prev.bars.length > 0
      ? [...prev.bars, ...rawBars]
      : rawBars;
  let sorted = normalizeClientCandles(source, tfSec);
  if (sorted.length > MAX_CACHED_BARS_PER_SERIES) {
    sorted = sorted.slice(sorted.length - MAX_CACHED_BARS_PER_SERIES);
  }
  if (sorted.length === 0) return [];

  touchSeries(key, {
    bars: sorted,
    hasMore: opts?.hasMore ?? prev?.hasMore ?? true,
    fetchedAt: Date.now(),
  });
  return sorted;
}

export function markCachedSeriesHasMore(
  marketId: number,
  tf: CoreCandleTF,
  hasMore: boolean,
): void {
  const key = makeSeriesKey(marketId, tf);
  const prev = seriesCache.get(key);
  if (prev) {
    prev.hasMore = hasMore;
  }
}

/**
 * Applies a live SSE MARKET_CANDLE tick to ANY cached timeframe of this market in O(1),
 * keeping background sibling timeframes 100% live so switching TFs never shows stale data.
 */
export function applyLiveCandleToCache(
  marketId: number,
  resolution: string,
  incoming: LighterCandle,
): LighterCandle | null {
  if (!(resolution in CORE_TF_SECONDS)) return null;
  const tf = resolution as CoreCandleTF;
  const key = makeSeriesKey(marketId, tf);
  const entry = seriesCache.get(key);
  if (!entry || entry.bars.length === 0) return null;

  const bars = entry.bars;
  const tfSec = CORE_TF_SECONDS[tf];
  const sec = Math.floor(incoming.t / 1000);
  const lastIdx = bars.length - 1;
  const prevBar = bars[lastIdx];
  const lastSec = Math.floor(prevBar.t / 1000);

  if (sec < lastSec || sec > lastSec + tfSec) {
    return null;
  }

  let updated: LighterCandle;
  if (sec === lastSec) {
    const anchorO =
      lastIdx > 0 && Math.floor(bars[lastIdx - 1].t / 1000) === lastSec - tfSec
        ? bars[lastIdx - 1].c
        : prevBar.o;
    updated = {
      ...incoming,
      o: anchorO,
      h: Math.max(prevBar.h, incoming.h, anchorO, incoming.c),
      l: Math.min(prevBar.l, incoming.l, anchorO, incoming.c),
      c: incoming.c,
      v: Math.max(prevBar.v, incoming.v),
      V: Math.max(prevBar.V, incoming.V),
    };
    bars[lastIdx] = updated;
  } else {
    const anchorO = prevBar.c > 0 ? prevBar.c : incoming.o;
    updated = {
      ...incoming,
      o: anchorO,
      h: Math.max(incoming.h, anchorO, incoming.c),
      l: Math.min(incoming.l, anchorO, incoming.c),
      c: incoming.c,
    };
    bars.push(updated);
    if (bars.length > MAX_CACHED_BARS_PER_SERIES) {
      bars.shift();
    }
  }
  return updated;
}

/**
 * Deduplicated single-flight candle fetch (used for active loads and hover prefetching).
 */
export function fetchAndCacheCandles(
  marketId: number,
  tf: CoreCandleTF,
  countBack = 500,
  mergeExisting = false,
): Promise<LighterCandle[]> {
  const key = makeSeriesKey(marketId, tf);
  const existing = inflightSeries.get(key);
  if (existing) return existing;

  const task = api
    .marketCandles(marketId, tf, countBack)
    .then((rows) => {
      if (rows.length === 0) return [];
      return setCachedCandles(marketId, tf, rows, { mergeExisting });
    })
    .finally(() => {
      inflightSeries.delete(key);
    });

  inflightSeries.set(key, task);
  return task;
}

/**
 * Prefetches a single market+TF silently (e.g., on sidebar hover or TF button hover).
 */
export function prefetchMarketCandles(
  marketId: number,
  tf: CoreCandleTF,
  countBack = 500,
): void {
  const cached = getCachedCandles(marketId, tf);
  if (cached && Date.now() - cached.fetchedAt < 30_000) return;
  void fetchAndCacheCandles(marketId, tf, countBack, Boolean(cached)).catch(() => {});
}

/**
 * Warms ALL 6 timeframes (1m..1d) of the active market in one gzipped request
 * so switching any timeframe button renders in 0ms from browser RAM.
 */
export function prefetchMarketBundle(marketId: number, countBack = 400): void {
  const lastWarmed = bundleWarmedAt.get(marketId) ?? 0;
  if (Date.now() - lastWarmed < 45_000) return;
  if (inflightBundles.has(marketId)) return;

  const task = api
    .marketCandlesBundle(marketId, countBack)
    .then((timeframes) => {
      bundleWarmedAt.set(marketId, Date.now());
      for (const [tfKey, rows] of Object.entries(timeframes)) {
        if (!(tfKey in CORE_TF_SECONDS) || !Array.isArray(rows) || rows.length === 0) continue;
        const tf = tfKey as CoreCandleTF;
        // Merge with existing cached history so any scrolled-back bars are never lost
        setCachedCandles(marketId, tf, rows, { mergeExisting: true });
      }
    })
    .catch(() => {})
    .finally(() => {
      inflightBundles.delete(marketId);
    });

  inflightBundles.set(marketId, task);
}

export function getCachedMarketDetail(marketId: number): CachedMarketDetail | null {
  const item = detailCache.get(marketId);
  if (!item) return null;
  detailCache.delete(marketId);
  detailCache.set(marketId, item);
  return item;
}

export function setCachedMarketDetail(
  marketId: number,
  orderBook: OrderBookSnapshot | null,
  trades: MarketTrade[],
): void {
  detailCache.delete(marketId);
  detailCache.set(marketId, {
    orderBook,
    trades,
    fetchedAt: Date.now(),
  });
  if (detailCache.size > MAX_CACHED_DETAILS) {
    const oldest = detailCache.keys().next().value;
    if (oldest !== undefined) detailCache.delete(oldest);
  }
}

export function updateCachedMarketOrderBook(
  marketId: number,
  orderBook: OrderBookSnapshot,
): void {
  const prev = detailCache.get(marketId);
  setCachedMarketDetail(marketId, orderBook, prev?.trades ?? []);
}

export function updateCachedMarketTrades(
  marketId: number,
  trades: MarketTrade[],
): void {
  const prev = detailCache.get(marketId);
  setCachedMarketDetail(marketId, prev?.orderBook ?? null, trades);
}

/**
 * Single-flight market detail (order book + recent trades) loader shared by
 * active views, sidebar hover prefetching, and startup top-market warming.
 */
export function fetchAndCacheMarketDetail(
  marketId: number,
): Promise<CachedMarketDetail | null> {
  const existing = inflightDetails.get(marketId);
  if (existing) return existing;

  const task = api
    .marketDetail(marketId)
    .then((res) => {
      const prev = detailCache.get(marketId);
      const nextBook =
        res.orderBook && (res.orderBook.asks.length > 0 || res.orderBook.bids.length > 0)
          ? res.orderBook
          : prev?.orderBook ?? res.orderBook ?? null;
      const nextTrades =
        Array.isArray(res.trades) && res.trades.length > 0
          ? res.trades
          : prev?.trades ?? [];
      setCachedMarketDetail(marketId, nextBook, nextTrades);
      return detailCache.get(marketId) ?? null;
    })
    .catch(() => detailCache.get(marketId) ?? null)
    .finally(() => {
      inflightDetails.delete(marketId);
    });

  inflightDetails.set(marketId, task);
  return task;
}

/**
 * Silently warms order book + recent trades for a market (e.g., on sidebar hover
 * or initial top-market hydration) so switching tokens shows the book in 0ms.
 */
export function prefetchMarketDetail(marketId: number): void {
  const cached = detailCache.get(marketId);
  const hasLevels =
    cached?.orderBook &&
    (cached.orderBook.asks.length > 0 || cached.orderBook.bids.length > 0);
  if (hasLevels && cached && Date.now() - cached.fetchedAt < 15_000) return;
  if (inflightDetails.has(marketId)) return;
  void fetchAndCacheMarketDetail(marketId);
}
