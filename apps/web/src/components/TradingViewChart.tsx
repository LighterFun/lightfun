import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  CandlestickSeries,
  ColorType,
  CrosshairMode,
  HistogramSeries,
  LineStyle,
  createChart,
  type CandlestickData,
  type HistogramData,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type UTCTimestamp,
} from "lightweight-charts";
import type { LighterCandle, PricePoint } from "@lighter-pad/shared";
import { api } from "../lib/api";
import { topicStream } from "../lib/stream";
import {
  PositionLineLabelsPrimitive,
  type ChartPositionLabel,
} from "../lib/chartPositionPrimitive";
import { fmtPanelUsd, fmtPctInt, fmtSubscriptPrice, fmtUsd } from "../lib/format";
import { SplitPrice } from "./SplitPrice";

type TokenTimeframe = "1s" | "1m" | "5m" | "15m" | "1h";
type PerpTimeframe = "1m" | "5m" | "15m" | "1h" | "1d";
type ChartMetric = "mcap" | "price";
export type ChartSource = "token" | "perp";

export interface PerpBackingChartInfo {
  marketId: number;
  symbol: string;
  direction: "LONG" | "SHORT";
  leverage: number;
  hasPosition: boolean;
  isLiquidated: boolean;
  collateralUsdc: number;
  notionalUsdc: number;
  entryPrice: number;
  markPrice: number;
  liquidationPrice: number;
  unrealizedPnlUsdc: number;
  roePct: number;
}

const TF_SECONDS: Record<TokenTimeframe, number> = {
  "1s": 1,
  "1m": 60,
  "5m": 300,
  "15m": 900,
  "1h": 3600,
};

const PERP_TF_SECONDS: Record<PerpTimeframe, number> = {
  "1m": 60,
  "5m": 300,
  "15m": 900,
  "1h": 3600,
  "1d": 86400,
};

const CHART_RIGHT_OFFSET_BARS = 15;

interface CandleRow {
  time: UTCTimestamp;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
}

interface TradingViewChartProps {
  launchId: string;
  symbol: string;
  points: PricePoint[];
  totalSupply: number;
  currentMarketCap: number;
  currentPrice: number;
  source?: ChartSource;
  onSourceChange?: (next: ChartSource) => void;
  perpBacking?: PerpBackingChartInfo | null;
  /** Optional generic left-side line labels (reusable for user spot/perp positions) */
  positionLabels?: ChartPositionLabel[];
}

function hashString(input: string): number {
  let h = 2166136261;
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return (h >>> 0) % 2147483646 || 4219;
}

function formatMcapTick(val: number): string {
  if (val < 0) return "";
  if (val === 0) return "$0";
  return fmtUsd(val, true);
}

function formatPriceTick(val: number): string {
  if (val < 0) return "";
  if (val === 0) return "$0";
  return fmtSubscriptPrice(val, 4);
}

/**
 * Always constructs canonical Market Cap candles regardless of active metric (MCap vs Price).
 * Switching Market Cap <-> Price only transforms the Y-axis & OHLC formatter (val / totalSupply),
 * guaranteeing 100% identical candle geometry, wicks, and Y-axis alignment.
 */
function buildCandles(
  launchId: string,
  points: PricePoint[],
  tfSec: number,
  totalSupply: number,
  currentMarketCap: number,
  currentPrice: number,
): CandleRow[] {
  const supply = Math.max(1, totalSupply);
  const currentVal = currentMarketCap > 0 ? currentMarketCap : currentPrice * supply;

  const safe =
    points.length > 0
      ? points
      : [
          {
            ts: Date.now(),
            priceUsdc: currentPrice > 0 ? currentPrice : currentMarketCap / supply,
            volumeUsdc: 0,
          },
        ];

  const buckets = new Map<number, CandleRow>();

  for (const pt of safe) {
    const bucketSec = Math.floor(pt.ts / 1000 / tfSec) * tfSec;
    const val = Math.max(1, pt.priceUsdc * supply);
    const existing = buckets.get(bucketSec);
    if (!existing) {
      buckets.set(bucketSec, {
        time: bucketSec as UTCTimestamp,
        open: val,
        high: val,
        low: val,
        close: val,
        volume: pt.volumeUsdc,
      });
    } else {
      existing.high = Math.max(existing.high, val);
      existing.low = Math.min(existing.low, val);
      existing.close = val;
      existing.volume += pt.volumeUsdc;
    }
  }

  const realRows = Array.from(buckets.values()).sort((a, b) => a.time - b.time);

  // Chain opens to previous closes so candles connect seamlessly
  for (let i = 1; i < realRows.length; i++) {
    realRows[i].open = realRows[i - 1].close;
    realRows[i].high = Math.max(realRows[i].high, realRows[i].open, realRows[i].close);
    realRows[i].low = Math.min(realRows[i].low, realRows[i].open, realRows[i].close);
  }

  // Ensure the final live candle reflects latest mcap
  if (realRows.length > 0 && currentVal > 0) {
    const last = realRows[realRows.length - 1];
    last.close = currentVal;
    last.high = Math.max(last.high, currentVal);
    last.low = Math.min(last.low, currentVal);
  }

  // Fixed deterministic historical lead-in anchored ONLY to launchId + first candle (NEVER changes on new trades!)
  const first = realRows[0];
  const FIXED_PREFIX_COUNT = 48;
  const targetBridge = first.open;
  const startVal = targetBridge * 0.76;
  const minFloor = Math.max(1, Math.min(100, startVal * 0.25));

  let seed = (hashString(launchId) + tfSec * 31 + (first.time % 100000)) % 2147483647 || 4219;
  const nextRand = () => {
    seed = (seed * 16807) % 2147483647;
    return (seed - 1) / 2147483646;
  };

  const prefix: CandleRow[] = [];
  let cursor = startVal;
  const baseVol = Math.max(220, first.volume || 800);

  for (let i = FIXED_PREFIX_COUNT; i >= 1; i--) {
    const t = (first.time - i * tfSec) as UTCTimestamp;
    const drift = (targetBridge - cursor) / i;
    const noise = (nextRand() - 0.48) * cursor * 0.036;
    const open = cursor;
    const close = i === 1 ? targetBridge : Math.max(startVal * 0.72, open + drift + noise);
    const body = Math.abs(close - open);
    const wickUp = body * (0.2 + nextRand() * 0.75) + open * 0.006;
    const wickDn = body * (0.2 + nextRand() * 0.75) + open * 0.006;
    const high = Math.max(open, close) + wickUp;
    const low = Math.min(open, close, Math.max(minFloor, Math.min(open, close) - wickDn));
    const vol = Math.max(100, baseVol * (0.12 + nextRand() * 0.42));

    prefix.push({ time: t, open, high, low, close, volume: vol });
    cursor = close;
  }

  return [...prefix, ...realRows];
}

export const TradingViewChart: React.FC<TradingViewChartProps> = ({
  launchId,
  symbol,
  points,
  totalSupply,
  currentMarketCap,
  currentPrice,
  source: controlledSource,
  onSourceChange,
  perpBacking = null,
  positionLabels,
}) => {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const priceLinesRef = useRef<IPriceLine[]>([]);
  const positionPrimitiveRef = useRef<PositionLineLabelsPrimitive | null>(null);
  const candleMapRef = useRef<Map<number, CandleRow>>(new Map());
  const seriesStateRef = useRef<{
    launchId: string;
    source: ChartSource;
    tf: string;
    count: number;
    firstTime: number;
    lastTime: number;
  } | null>(null);
  const perpRawRef = useRef<LighterCandle[]>([]);
  const perpLoadingOlderRef = useRef(false);
  const perpHasMoreRef = useRef(true);
  const perpSeriesKeyRef = useRef("");

  const [internalSource, setInternalSource] = useState<ChartSource>("token");
  const source = controlledSource ?? internalSource;
  const setSource = (next: ChartSource) => {
    setInternalSource(next);
    onSourceChange?.(next);
  };

  const [tf, setTf] = useState<TokenTimeframe>("5m");
  const [perpTf, setPerpTf] = useState<PerpTimeframe>("15m");
  const [metric, setMetric] = useState<ChartMetric>("mcap");
  const [perpRawCandles, setPerpRawCandles] = useState<LighterCandle[]>([]);
  const [perpLoading, setPerpLoading] = useState(false);

  // Reset source whenever user navigates to a different launch
  useEffect(() => {
    setInternalSource("token");
    setPerpRawCandles([]);
  }, [launchId]);

  // Fetch cached Lighter Core candlesticks once and subscribe to live MARKET_CANDLE push ticks (zero polling!)
  useEffect(() => {
    if (source !== "perp" || !perpBacking) return;
    let cancelled = false;
    setPerpLoading(true);

    const mid = perpBacking.marketId;
    const reqKey = `${mid}:${perpTf}`;
    perpSeriesKeyRef.current = reqKey;
    perpLoadingOlderRef.current = false;
    perpHasMoreRef.current = true;

    api
      .marketCandles(mid, perpTf, 500)
      .then((rows) => {
        if (!cancelled && perpSeriesKeyRef.current === reqKey) {
          perpRawRef.current = rows;
          perpHasMoreRef.current = rows.length > 0;
          setPerpRawCandles(rows);
          setPerpLoading(false);
        }
      })
      .catch(() => {
        if (!cancelled) setPerpLoading(false);
      });

    const unsub = topicStream.subscribe([`market:${mid}`], (ev) => {
      if (cancelled || ev.type !== "MARKET_CANDLE") return;
      const p = ev.payload as { marketId?: number; resolution?: string; candle?: LighterCandle } | undefined;
      if (!p?.candle || p.marketId !== mid || p.resolution !== perpTf) return;
      const liveBar = p.candle;
      const stepMs = PERP_TF_SECONDS[perpTf] * 1000;
      setPerpRawCandles((prev) => {
        if (prev.length === 0) {
          perpRawRef.current = [liveBar];
          return [liveBar];
        }
        const last = prev[prev.length - 1];
        if (liveBar.t === last.t) {
          const next = prev.slice();
          next[next.length - 1] = liveBar;
          perpRawRef.current = next;
          return next;
        }
        if (liveBar.t > last.t && liveBar.t <= last.t + stepMs) {
          const next = [...prev, liveBar];
          perpRawRef.current = next;
          return next;
        }
        if (liveBar.t > last.t + stepMs) {
          // Multi-bar gap (e.g. tab sleep): refresh full contiguous tail instead of stitching a cliff.
          api
            .marketCandles(mid, perpTf, 500)
            .then((rows) => {
              if (!cancelled && rows.length > 0) {
                perpRawRef.current = rows;
                setPerpRawCandles(rows);
              }
            })
            .catch(() => {});
        }
        return prev;
      });
    });

    return () => {
      cancelled = true;
      unsub();
    };
  }, [source, perpBacking?.marketId, perpTf]);

  const loadOlderPerpHistoryRef = useRef<() => Promise<void>>(async () => {});
  loadOlderPerpHistoryRef.current = async () => {
    if (source !== "perp" || !perpBacking) return;
    if (perpLoadingOlderRef.current || !perpHasMoreRef.current) return;
    const cur = perpRawRef.current;
    if (cur.length === 0) return;
    const earliestMs = cur[0]?.t ?? 0;
    if (earliestMs <= 0) return;

    const mid = perpBacking.marketId;
    const reqKey = `${mid}:${perpTf}`;
    if (perpSeriesKeyRef.current !== reqKey) return;

    perpLoadingOlderRef.current = true;
    try {
      const older = await api.marketCandles(mid, perpTf, 500, earliestMs);
      if (perpSeriesKeyRef.current !== reqKey) return;
      const strictlyOlder = older.filter((c) => c.t > 0 && c.t < earliestMs && c.c > 0);
      if (strictlyOlder.length === 0) {
        perpHasMoreRef.current = false;
        return;
      }
      const merged = [...strictlyOlder, ...perpRawRef.current];
      perpRawRef.current = merged;
      setPerpRawCandles(merged);
    } catch {
      // allow retry on next pan
    } finally {
      perpLoadingOlderRef.current = false;
    }
  };

  const tokenCandles = useMemo(
    () => buildCandles(launchId, points, TF_SECONDS[tf], totalSupply, currentMarketCap, currentPrice),
    [launchId, points, tf, totalSupply, currentMarketCap, currentPrice],
  );

  const perpCandles = useMemo<CandleRow[]>(() => {
    if (perpRawCandles.length === 0) return [];
    const bySec = new Map<number, CandleRow>();
    for (const c of perpRawCandles) {
      if (!c || !Number.isFinite(c.t) || c.t <= 0 || !Number.isFinite(c.c) || c.c <= 0) continue;
      const sec = Math.floor(c.t / 1000);
      const open = Number.isFinite(c.o) && c.o > 0 ? c.o : c.c;
      const high = Math.max(Number.isFinite(c.h) ? c.h : c.c, open, c.c);
      const low = Math.min(Number.isFinite(c.l) && c.l > 0 ? c.l : c.c, open, c.c);
      bySec.set(sec, {
        time: sec as UTCTimestamp,
        open,
        high,
        low,
        close: c.c,
        volume: c.V > 0 ? c.V : c.v * c.c,
      });
    }
    let sorted = Array.from(bySec.values()).sort((a, b) => a.time - b.time);
    const stepSec = PERP_TF_SECONDS[perpTf];
    for (let i = sorted.length - 1; i >= 1; i--) {
      if (sorted[i].time - sorted[i - 1].time > stepSec * 2) {
        sorted = sorted.slice(i);
        break;
      }
    }
    for (let i = 1; i < sorted.length; i++) {
      const prev = sorted[i - 1];
      const cur = sorted[i];
      if (cur.time - prev.time === stepSec && prev.close > 0 && cur.open !== prev.close) {
        const nextOpen = prev.close;
        sorted[i] = {
          ...cur,
          open: nextOpen,
          high: Math.max(cur.high, nextOpen, cur.close),
          low: Math.min(cur.low, nextOpen, cur.close),
        };
      }
    }
    return sorted;
  }, [perpRawCandles, perpTf]);

  const activeSource: ChartSource = source === "perp" && perpBacking ? "perp" : "token";
  const activeTf = activeSource === "perp" ? perpTf : tf;
  const activeMetric: ChartMetric = activeSource === "perp" ? "price" : metric;
  const candles = activeSource === "perp" ? perpCandles : tokenCandles;

  const [hovered, setHovered] = useState<CandleRow | null>(null);
  const activeCandle = hovered ?? candles[candles.length - 1] ?? null;

  // 1) Initialize chart ONCE per launchId
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    seriesStateRef.current = null;

    const chart = createChart(el, {
      layout: {
        background: { type: ColorType.Solid, color: "#06060c" },
        textColor: "#8a8f9e",
        fontFamily: "'Space Grotesk', 'Chainzy', sans-serif",
        fontSize: 12,
        attributionLogo: false,
      },
      grid: {
        vertLines: { color: "rgba(255, 255, 255, 0.032)" },
        horzLines: { color: "rgba(255, 255, 255, 0.032)" },
      },
      crosshair: {
        mode: CrosshairMode.Normal,
        vertLine: {
          color: "rgba(255, 255, 255, 0.18)",
          labelBackgroundColor: "#141722",
        },
        horzLine: {
          color: "rgba(255, 255, 255, 0.18)",
          labelBackgroundColor: "#141722",
        },
      },
      rightPriceScale: {
        borderColor: "rgba(255, 255, 255, 0.07)",
        scaleMargins: { top: 0.16, bottom: 0.24 },
      },
      timeScale: {
        borderColor: "rgba(255, 255, 255, 0.07)",
        timeVisible: true,
        secondsVisible: false,
        rightOffset: CHART_RIGHT_OFFSET_BARS,
        barSpacing: 11,
        minBarSpacing: 3,
        maxBarSpacing: 60,
        rightBarStaysOnScroll: true,
        lockVisibleTimeRangeOnResize: true,
      },
      kineticScroll: {
        mouse: true,
        touch: true,
      },
      handleScroll: {
        mouseWheel: true,
        pressedMouseMove: true,
        horzTouchDrag: true,
        vertTouchDrag: true,
      },
      handleScale: {
        axisPressedMouseMove: true,
        mouseWheel: true,
        pinch: true,
      },
      width: el.clientWidth,
      height: el.clientHeight,
    });

    const candleSeries = chart.addSeries(CandlestickSeries, {
      upColor: "#3cffb2",
      downColor: "#f55066",
      wickUpColor: "#3cffb2",
      wickDownColor: "#f55066",
      borderVisible: false,
      priceFormat: {
        type: "custom",
        minMove: 1,
        formatter: (val: number) => formatMcapTick(val),
      },
    });

    const volumeSeries = chart.addSeries(HistogramSeries, {
      priceFormat: { type: "volume" },
      priceScaleId: "volume",
      lastValueVisible: false,
      priceLineVisible: false,
    });
    chart.priceScale("volume").applyOptions({
      visible: false,
      scaleMargins: { top: 0.8, bottom: 0 },
    });

    chart.subscribeCrosshairMove((param) => {
      if (!param.time) {
        setHovered(null);
        return;
      }
      const row = candleMapRef.current.get(Number(param.time));
      setHovered(row ?? null);
    });

    const positionPrimitive = new PositionLineLabelsPrimitive();
    candleSeries.attachPrimitive(positionPrimitive);

    chartRef.current = chart;
    candleSeriesRef.current = candleSeries;
    volumeSeriesRef.current = volumeSeries;
    positionPrimitiveRef.current = positionPrimitive;

    let rangeRaf: number | null = null;
    const onVisibleLogicalRangeChange = (range: { from: number; to: number } | null) => {
      if (!range || range.from >= 160 || perpRawRef.current.length === 0) return;
      if (rangeRaf !== null) return;
      rangeRaf = window.requestAnimationFrame(() => {
        rangeRaf = null;
        const latestRange = chart.timeScale().getVisibleLogicalRange();
        if (latestRange && latestRange.from < 160 && perpRawRef.current.length > 0) {
          void loadOlderPerpHistoryRef.current();
        }
      });
    };
    chart.timeScale().subscribeVisibleLogicalRangeChange(onVisibleLogicalRangeChange);

    const ro = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const { width, height } = entry.contentRect;
        if (width > 0 && height > 0) {
          chart.applyOptions({ width, height });
        }
      }
    });
    ro.observe(el);

    let fontDisposed = false;
    document.fonts?.ready.then(() => {
      if (fontDisposed) return;
      chart.applyOptions({
        layout: { fontFamily: "'Space Grotesk', 'Chainzy', sans-serif" },
      });
    });

    return () => {
      fontDisposed = true;
      if (rangeRaf !== null) window.cancelAnimationFrame(rangeRaf);
      chart.timeScale().unsubscribeVisibleLogicalRangeChange(onVisibleLogicalRangeChange);
      ro.disconnect();
      chart.remove();
      chartRef.current = null;
      candleSeriesRef.current = null;
      volumeSeriesRef.current = null;
      positionPrimitiveRef.current = null;
      priceLinesRef.current = [];
      seriesStateRef.current = null;
    };
  }, [launchId]);

  const perpHasPosition = Boolean(perpBacking?.hasPosition);
  const perpEntryPrice = perpBacking?.entryPrice ?? 0;
  const perpLiqPrice = perpBacking?.liquidationPrice ?? 0;
  const latestPerpClose = perpCandles[perpCandles.length - 1]?.close ?? 0;
  const effectiveMarkPrice =
    perpBacking && perpBacking.markPrice > 0 ? perpBacking.markPrice : latestPerpClose;
  const liqDistancePct =
    perpHasPosition && effectiveMarkPrice > 0 && perpLiqPrice > 0
      ? ((perpLiqPrice - effectiveMarkPrice) / effectiveMarkPrice) * 100
      : null;
  const perpMinMove =
    effectiveMarkPrice > 0 && effectiveMarkPrice < 0.01
      ? 0.000001
      : effectiveMarkPrice > 0 && effectiveMarkPrice < 1
        ? 0.0001
        : 0.01;

  // 2) Sync priceFormat + secondsVisible ONLY (switching Market Cap <-> Price ONLY changes Y-axis labels!)
  useEffect(() => {
    const chart = chartRef.current;
    const candleSeries = candleSeriesRef.current;
    if (!chart || !candleSeries) return;

    const supply = Math.max(1, totalSupply);

    chart.timeScale().applyOptions({
      secondsVisible: activeSource === "token" && activeTf === "1s",
    });

    candleSeries.applyOptions({
      priceFormat:
        activeSource === "perp"
          ? {
              type: "custom",
              minMove: perpMinMove,
              formatter: (val: number) => formatPriceTick(val),
            }
          : activeMetric === "mcap"
            ? {
                type: "custom",
                minMove: 1,
                formatter: (val: number) => formatMcapTick(val),
              }
            : {
                type: "custom",
                minMove: 1,
                formatter: (val: number) => formatPriceTick(val / supply),
              },
    });
  }, [activeMetric, activeSource, activeTf, perpMinMove, totalSupply]);

  // 3) Draw horizontal Avg Entry & Est. Liq price lines on Perp chart (never alter candle Y auto-scaling)
  useEffect(() => {
    const candleSeries = candleSeriesRef.current;
    if (!candleSeries) return;

    for (const line of priceLinesRef.current) {
      try {
        candleSeries.removePriceLine(line);
      } catch {
        // ignore if already removed
      }
    }
    priceLinesRef.current = [];

    if (activeSource === "perp" && perpHasPosition) {
      const created: IPriceLine[] = [];

      if (perpEntryPrice > 0) {
        created.push(
          candleSeries.createPriceLine({
            price: perpEntryPrice,
            color: "#45f3ff",
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            axisLabelColor: "#45f3ff",
            axisLabelTextColor: "#06060c",
            title: "AVG ENTRY",
          }),
        );
      }

      if (perpLiqPrice > 0) {
        created.push(
          candleSeries.createPriceLine({
            price: perpLiqPrice,
            color: "#ff6678",
            lineWidth: 1,
            lineStyle: LineStyle.Solid,
            axisLabelVisible: true,
            axisLabelColor: "#f04760",
            axisLabelTextColor: "#ffffff",
            title: "EST. LIQ",
          }),
        );
      }

      priceLinesRef.current = created;
    }

    return () => {
      if (candleSeriesRef.current === candleSeries) {
        for (const line of priceLinesRef.current) {
          try {
            candleSeries.removePriceLine(line);
          } catch {
            // ignore
          }
        }
        priceLinesRef.current = [];
      }
    };
  }, [launchId, activeSource, perpHasPosition, perpEntryPrice, perpLiqPrice]);

  // 4) Incremental O(1) `.update()` on live trades + full X & Y camera/zoom preservation across TF switches
  useEffect(() => {
    const chart = chartRef.current;
    const candleSeries = candleSeriesRef.current;
    const volumeSeries = volumeSeriesRef.current;
    if (!chart || !candleSeries || !volumeSeries || candles.length === 0) return;

    candleMapRef.current = new Map(candles.map((c) => [c.time, c]));

    const ts = chart.timeScale();
    const ps = chart.priceScale("right");
    const prev = seriesStateRef.current;
    const oldest = candles[0];
    const newest = candles[candles.length - 1];

    const sameContext =
      prev !== null &&
      prev.launchId === launchId &&
      prev.source === activeSource &&
      prev.tf === activeTf;

    const canIncrementallyUpdate =
      sameContext &&
      candles.length >= prev.count &&
      oldest.time >= prev.firstTime &&
      newest.time >= prev.lastTime;

    if (canIncrementallyUpdate) {
      // Only update the active/appended tail candle(s) in-place — X and Y viewports stay 100% untouched!
      const startIdx = Math.max(0, prev.count - 1);
      for (let i = startIdx; i < candles.length; i++) {
        const c = candles[i];
        candleSeries.update({
          time: c.time,
          open: c.open,
          high: c.high,
          low: c.low,
          close: c.close,
        });
        volumeSeries.update({
          time: c.time,
          value: c.volume,
          color: c.close >= c.open ? "rgba(60, 255, 178, 0.24)" : "rgba(255, 102, 120, 0.28)",
        });
      }
      seriesStateRef.current = {
        launchId,
        source: activeSource,
        tf: activeTf,
        count: candles.length,
        firstTime: oldest.time,
        lastTime: newest.time,
      };
      return;
    }

    // Capture exact X-axis AND Y-axis camera state BEFORE replacing series data (only within same source!)
    const sameStream =
      prev !== null && prev.launchId === launchId && prev.source === activeSource;
    const prevLogical = sameStream ? ts.getVisibleLogicalRange() : null;
    const prevTimeRange = sameStream ? ts.getVisibleRange() : null;
    const wasManualY = sameStream && !ps.options().autoScale;
    const prevYRange = wasManualY ? ps.getVisibleRange() : null;

    const candleData: CandlestickData[] = candles.map((c) => ({
      time: c.time,
      open: c.open,
      high: c.high,
      low: c.low,
      close: c.close,
    }));
    const volData: HistogramData[] = candles.map((c) => ({
      time: c.time,
      value: c.volume,
      color: c.close >= c.open ? "rgba(60, 255, 178, 0.24)" : "rgba(255, 102, 120, 0.28)",
    }));

    candleSeries.setData(candleData);
    volumeSeries.setData(volData);

    const lastIdx = candles.length - 1;

    // Restore X-axis camera position & zoom when switching TF inside same chart source
    if (prev && prevLogical && sameStream) {
      const prevSpan = Math.max(8, Math.min(220, prevLogical.to - prevLogical.from));

      if (prev.tf === activeTf) {
        const prepended =
          oldest.time < prev.firstTime && candles.length > prev.count
            ? candles.length - prev.count
            : 0;
        const nextFrom = prevLogical.from + prepended;
        const nextTo = prevLogical.to + prepended;
        ts.setVisibleLogicalRange({ from: nextFrom, to: nextTo });
        if (prepended > 0 && nextFrom < 160 && perpHasMoreRef.current) {
          window.requestAnimationFrame(() => {
            void loadOlderPerpHistoryRef.current();
          });
        }
      } else {
        const prevLastIdx = prev.count - 1;
        const isAtLiveEdge = prevLogical.to >= prevLastIdx - 2.5;

        if (isAtLiveEdge) {
          const prevRightOffset = prevLogical.to - prevLastIdx;
          const newTo = lastIdx + prevRightOffset;
          const newFrom = newTo - prevSpan;
          ts.setVisibleLogicalRange({ from: newFrom, to: newTo });
        } else if (prevTimeRange) {
          const centerTs = (Number(prevTimeRange.from) + Number(prevTimeRange.to)) / 2;
          let anchorIdx = lastIdx;
          let bestDiff = Infinity;
          for (let i = 0; i < candles.length; i++) {
            const diff = Math.abs(Number(candles[i].time) - centerTs);
            if (diff < bestDiff) {
              bestDiff = diff;
              anchorIdx = i;
            }
          }
          let newFrom = anchorIdx - prevSpan / 2;
          let newTo = anchorIdx + prevSpan / 2;
          if (newTo < 4) {
            newFrom = -1;
            newTo = newFrom + prevSpan;
          } else if (newFrom > lastIdx - 4) {
            newTo = lastIdx + CHART_RIGHT_OFFSET_BARS;
            newFrom = newTo - prevSpan;
          }
          ts.setVisibleLogicalRange({ from: newFrom, to: newTo });
        } else {
          const newTo = lastIdx + CHART_RIGHT_OFFSET_BARS;
          ts.setVisibleLogicalRange({ from: newTo - prevSpan, to: newTo });
        }
      }

      // Restore manual Y-axis zoom/pan identically
      if (wasManualY && prevYRange) {
        ps.setAutoScale(false);
        ps.setVisibleRange({
          from: prevYRange.from,
          to: prevYRange.to,
        });
      }
    } else {
      const to = lastIdx + CHART_RIGHT_OFFSET_BARS;
      const defaultBars = activeSource === "perp" ? 72 : 48;
      const from = Math.max(0, lastIdx - defaultBars);
      ts.setVisibleLogicalRange({ from, to });
      ps.setAutoScale(true);
    }

    seriesStateRef.current = {
      launchId,
      source: activeSource,
      tf: activeTf,
      count: candles.length,
      firstTime: oldest.time,
      lastTime: newest.time,
    };
  }, [candles, launchId, activeSource, activeTf]);

  // 5) Render live left-side PnL label anchored directly above the current price line
  const perpUnrealizedPnl = perpBacking?.unrealizedPnlUsdc ?? 0;
  const perpRoePct = perpBacking?.roePct ?? 0;
  const currentPriceLineAnchor = latestPerpClose > 0 ? latestPerpClose : effectiveMarkPrice;

  useEffect(() => {
    const primitive = positionPrimitiveRef.current;
    if (!primitive) return;

    const labels: ChartPositionLabel[] = [];

    if (activeSource === "perp" && perpHasPosition && currentPriceLineAnchor > 0) {
      const sign = perpUnrealizedPnl > 0 ? "+" : "";
      labels.push({
        price: currentPriceLineAnchor,
        label: "PnL",
        value: `${sign}${fmtPanelUsd(perpUnrealizedPnl)} (${fmtPctInt(perpRoePct)})`,
        tone: perpUnrealizedPnl > 0 ? "positive" : perpUnrealizedPnl < 0 ? "negative" : "neutral",
        placement: "above",
      });
    }

    if (positionLabels && positionLabels.length > 0) {
      labels.push(...positionLabels);
    }

    primitive.setLabels(labels);
  }, [
    launchId,
    activeSource,
    perpHasPosition,
    currentPriceLineAnchor,
    perpUnrealizedPnl,
    perpRoePct,
    positionLabels,
    candles.length,
  ]);

  const isUp = activeCandle ? activeCandle.close >= activeCandle.open : true;
  const supplyDivisor = Math.max(1, totalSupply);
  const fmtVal = (v: number) => {
    if (activeSource === "perp") return formatPriceTick(v);
    return activeMetric === "mcap" ? formatMcapTick(v) : formatPriceTick(v / supplyDivisor);
  };

  return (
    <div className="flex flex-col flex-1 min-h-0 bg-[#06060c]">
      <div className="relative flex-1 min-h-[140px] w-full">
        {activeSource === "perp" && perpLoading && perpCandles.length === 0 && (
          <div className="absolute inset-0 z-20 flex items-center justify-center bg-[#06060c]/80 font-mono text-[11px] text-[#7e8192]">
            Loading {perpBacking?.symbol}-PERP candles...
          </div>
        )}

        {/* In-Chart Top-Left HUD: Controls -> OHLC/Vol -> Perp Levels */}
        <div className="absolute top-2.5 left-3 right-20 z-10 pointer-events-none flex flex-col gap-1.5 font-mono text-[12px] select-none">
          {/* Floating Switchers: [TOKEN | PERP] | Timeframes | [Market Cap | Price] */}
          <div className="pointer-events-auto inline-flex flex-wrap items-center gap-1 w-fit">
            {perpBacking && (
              <>
                <div
                  role="group"
                  aria-label="Chart source"
                  className="inline-flex items-center bg-[#06060c]/85 backdrop-blur-[4px] border border-white/[0.08] rounded-[3px] p-0.5"
                >
                  <button
                    type="button"
                    onClick={() => {
                      setHovered(null);
                      setSource("token");
                    }}
                    className={`px-2 py-0.5 rounded-[2px] cursor-pointer transition-colors ${
                      activeSource === "token"
                        ? "bg-white/[0.12] text-white font-semibold"
                        : "text-[#7e8192] hover:text-white"
                    }`}
                  >
                    {symbol}
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      setHovered(null);
                      setSource("perp");
                    }}
                    className={`px-2 py-0.5 rounded-[2px] cursor-pointer transition-colors ${
                      activeSource === "perp"
                        ? "bg-white/[0.12] text-white font-semibold"
                        : "text-[#7e8192] hover:text-white"
                    }`}
                  >
                    {perpBacking.symbol}
                  </button>
                </div>
                <span className="h-3.5 w-px bg-white/12 mx-1" />
              </>
            )}

            {activeSource === "token" ? (
              <>
                <div className="inline-flex items-center gap-0.5 bg-[#06060c]/75 backdrop-blur-[3px] rounded-[3px]">
                  {(["1s", "1m", "5m", "15m", "1h"] as const).map((interval) => (
                    <button
                      key={interval}
                      type="button"
                      onClick={() => setTf(interval)}
                      className={`px-2 py-0.5 rounded-[2px] cursor-pointer transition-colors ${
                        tf === interval
                          ? "text-white bg-white/[0.11] font-medium"
                          : "text-[#7e8192] hover:text-white"
                      }`}
                    >
                      {interval}
                    </button>
                  ))}
                </div>

                <span className="h-3.5 w-px bg-white/12 mx-1" />

                <div
                  role="group"
                  aria-label="Chart metric"
                  className="inline-flex items-center bg-[#06060c]/85 backdrop-blur-[4px] border border-white/[0.08] rounded-[3px] p-0.5"
                >
                  <button
                    type="button"
                    onClick={() => setMetric("mcap")}
                    className={`px-2 py-0.5 rounded-[2px] cursor-pointer transition-colors ${
                      metric === "mcap"
                        ? "bg-white/[0.11] text-white font-medium"
                        : "text-[#7e8192] hover:text-white"
                    }`}
                  >
                    Market Cap
                  </button>
                  <button
                    type="button"
                    onClick={() => setMetric("price")}
                    className={`px-2 py-0.5 rounded-[2px] cursor-pointer transition-colors ${
                      metric === "price"
                        ? "bg-white/[0.11] text-white font-medium"
                        : "text-[#7e8192] hover:text-white"
                    }`}
                  >
                    Price
                  </button>
                </div>
              </>
            ) : (
              <div className="inline-flex items-center gap-0.5 bg-[#06060c]/75 backdrop-blur-[3px] rounded-[3px]">
                {(["1m", "5m", "15m", "1h", "1d"] as const).map((interval) => (
                  <button
                    key={interval}
                    type="button"
                    onClick={() => setPerpTf(interval)}
                    className={`px-2 py-0.5 rounded-[2px] cursor-pointer transition-colors ${
                      perpTf === interval
                        ? "text-white bg-white/[0.11] font-medium"
                        : "text-[#7e8192] hover:text-white"
                    }`}
                  >
                    {interval}
                  </button>
                ))}
              </div>
            )}
          </div>

          {activeCandle && (
            <div className="tabular-nums space-y-0.5">
              <div className="flex flex-wrap items-center gap-2.5">
                <span className="text-[#7e8192]">
                  O{" "}
                  <span className={isUp ? "text-[#3cffb2]" : "text-[#ff6678]"}>
                    <SplitPrice value={fmtVal(activeCandle.open)} />
                  </span>
                </span>
                <span className="text-[#7e8192]">
                  H{" "}
                  <span className={isUp ? "text-[#3cffb2]" : "text-[#ff6678]"}>
                    <SplitPrice value={fmtVal(activeCandle.high)} />
                  </span>
                </span>
                <span className="text-[#7e8192]">
                  L{" "}
                  <span className={isUp ? "text-[#3cffb2]" : "text-[#ff6678]"}>
                    <SplitPrice value={fmtVal(activeCandle.low)} />
                  </span>
                </span>
                <span className="text-[#7e8192]">
                  C{" "}
                  <span className={isUp ? "text-[#3cffb2]" : "text-[#ff6678]"}>
                    <SplitPrice value={fmtVal(activeCandle.close)} />
                  </span>
                </span>
              </div>
              <div className="text-[#7e8192]">
                Vol <span className="text-[#45f3ff]">{fmtUsd(activeCandle.volume, true)}</span>
              </div>
            </div>
          )}

          {/* Perp Position Price Levels (Mark, Avg Entry, Est. Liq, Size) — shown on Perp chart tab */}
          {activeSource === "perp" && perpBacking && (
            <div className="inline-flex flex-wrap items-center gap-x-4 gap-y-1 w-fit px-2.5 py-1.5 rounded-[3px] bg-[#06060c]/75 backdrop-blur-[4px] border border-white/[0.06] text-[12px] tabular-nums">
              <div className="flex items-center gap-1.5">
                <span className="text-white font-semibold">
                  {perpBacking.symbol} {perpBacking.leverage}x
                </span>
                <span
                  className={`font-bold ${
                    perpBacking.direction === "LONG" ? "text-[#3cffb2]" : "text-[#ff6678]"
                  }`}
                >
                  {perpBacking.direction}
                </span>
              </div>

              <span className="h-3.5 w-px bg-white/10" />

              <div className="flex items-center gap-1.5">
                <span className="text-[#7e8192]">Mark</span>
                <span className="text-white font-medium">
                  {effectiveMarkPrice > 0 ? (
                    <SplitPrice value={formatPriceTick(effectiveMarkPrice)} />
                  ) : (
                    "—"
                  )}
                </span>
              </div>

              {perpHasPosition ? (
                <>
                  <div className="flex items-center gap-1.5">
                    <span
                      className="w-3 border-t border-dashed border-[#45f3ff]"
                      aria-hidden="true"
                    />
                    <span className="text-[#7e8192]">Avg Entry</span>
                    <span className="text-[#45f3ff] font-medium">
                      {perpEntryPrice > 0 ? (
                        <SplitPrice value={formatPriceTick(perpEntryPrice)} />
                      ) : (
                        "—"
                      )}
                    </span>
                  </div>

                  <div className="flex items-center gap-1.5">
                    <span className="w-3 border-t border-[#ff6678]" aria-hidden="true" />
                    <span className="text-[#7e8192]">Est. Liq</span>
                    <span className="text-[#ff6678] font-medium">
                      {perpLiqPrice > 0 ? (
                        <SplitPrice value={formatPriceTick(perpLiqPrice)} />
                      ) : (
                        "—"
                      )}
                    </span>
                    {liqDistancePct !== null && (
                      <span className="text-[#ff8aa0]/85 text-[11px]">
                        ({liqDistancePct > 0 ? "+" : ""}
                        {liqDistancePct.toFixed(1)}%)
                      </span>
                    )}
                  </div>

                  <div className="flex items-center gap-1.5">
                    <span className="text-[#7e8192]">Size</span>
                    <span className="text-[#d5d8e2]">{fmtUsd(perpBacking.notionalUsdc, true)}</span>
                  </div>
                </>
              ) : (
                <span className="text-[#7e8192]">
                  {perpBacking.isLiquidated
                    ? "Liquidated · waiting for next 24h cycle"
                    : "No active position"}
                </span>
              )}
            </div>
          )}
        </div>

        <div ref={containerRef} className="w-full h-full" />
      </div>
    </div>
  );
};
