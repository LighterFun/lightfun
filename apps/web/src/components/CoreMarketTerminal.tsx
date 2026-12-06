import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  CandlestickSeries,
  ColorType,
  CrosshairMode,
  HistogramSeries,
  LineStyle,
  createChart,
  type CandlestickData,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type UTCTimestamp,
} from "lightweight-charts";
import type {
  CorePortfolio,
  LighterCandle,
  LighterPerpMarket,
  LighterSpotMarket,
  MarketTrade,
  OrderBookSnapshot,
} from "@lighter-pad/shared";
import {
  BookOpen,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  ChevronUp,
  ExternalLink,
  Star,
  X,
} from "lucide-react";
import { api, type LaunchPortfolioPosition } from "../lib/api";
import {
  CORE_TF_SECONDS,
  applyLiveCandleToCache,
  fetchAndCacheCandles,
  fetchAndCacheMarketDetail,
  getCachedCandles,
  getCachedMarketDetail,
  markCachedSeriesHasMore,
  normalizeClientCandles,
  prefetchMarketBundle,
  prefetchMarketCandles,
  prefetchMarketDetail,
  setCachedCandles,
  updateCachedMarketOrderBook,
  updateCachedMarketTrades,
  type CoreCandleTF,
} from "../lib/candleCache";
import {
  PositionLineLabelsPrimitive,
  type ChartPositionLabel,
  type ChartRightAxisTag,
} from "../lib/chartPositionPrimitive";
import {
  fmtAgo,
  fmtBookPrice,
  fmtChange24h,
  fmtFundingPct,
  fmtMarketPrice,
  fmtNum,
  fmtPanelUsd,
  fmtPctInt,
  fmtTradeValue,
  fmtUsd,
  lighterExplorerTxUrl,
} from "../lib/format";
import { topicStream } from "../lib/stream";
import { ensureWebTradingSession, hasTelegramWebAppAuth } from "../lib/webWallet";
import { AmountScrubInput, formatScrubAmount } from "./AmountScrubInput";
import { DotMatrixIcon } from "./DotMatrixIcon";
import { HeaderOledWave } from "./HeaderOledWave";
import { MarketAvatar } from "./MarketAvatar";
import {
  AccountModeModal,
  LeverageModal,
  MarginModeModal,
  type CoreAccountMode,
  type PerpMarginMode,
} from "./PerpSettingsModals";
import {
  LightFunMarkIcon,
  PnLCardModal,
  PnLShareIcon,
  prefetchPnLCard,
  type PnLCardModalTarget,
} from "./PnLCardModal";
import { SplitPrice } from "./SplitPrice";
import type { ToastKind } from "./ToastStack";
import {
  TradeMarketsPanel,
  getPerpLivePrice,
  getSpotLivePrice,
  makeMarketFavKey,
  type TradeSelectorTab,
} from "./TradeMarketsPanel";

type CoreTF = CoreCandleTF;
const CORE_TFS: readonly CoreTF[] = ["1m", "5m", "15m", "1h", "4h", "1d"];
const FAVORITES_STORAGE_KEY = "lightfun_trade_favorites_v1";
const MARKETS_OPEN_STORAGE_KEY = "lightfun_trade_markets_open_v1";
const BOOK_OPEN_STORAGE_KEY = "lightfun_trade_book_open_v1";
const BOTTOM_HEIGHT_STORAGE_KEY = "lightfun_core_bottom_height_v1";
const PERP_PREFS_STORAGE_KEY = "lightfun_perp_market_prefs_v1";
const CHART_RIGHT_OFFSET_BARS = 15;

// Warm client-side wallet caches so switching markets never flashes empty positions/balances
const corePortfolioMemCache = new Map<string, CorePortfolio>();
const launchPositionsMemCache = new Map<string, LaunchPortfolioPosition[]>();

interface PerpMarketPref {
  leverage: number;
  marginMode: PerpMarginMode;
}

function loadPerpMarketPref(marketId: number, maxLev: number): PerpMarketPref {
  try {
    const raw = localStorage.getItem(PERP_PREFS_STORAGE_KEY);
    if (raw) {
      const map = JSON.parse(raw) as Record<string, Partial<PerpMarketPref>>;
      const hit = map[String(marketId)];
      if (hit) {
        const lev =
          typeof hit.leverage === "number" && Number.isFinite(hit.leverage)
            ? Math.min(Math.max(1, Math.round(maxLev)), Math.max(1, Math.round(hit.leverage)))
            : 1;
        const mm: PerpMarginMode = hit.marginMode === "ISOLATED" ? "ISOLATED" : "CROSS";
        return { leverage: lev, marginMode: mm };
      }
    }
  } catch {
    // ignore
  }
  return { leverage: 1, marginMode: "CROSS" };
}

function savePerpMarketPref(marketId: number, pref: PerpMarketPref): void {
  try {
    const raw = localStorage.getItem(PERP_PREFS_STORAGE_KEY);
    const map = raw ? (JSON.parse(raw) as Record<string, PerpMarketPref>) : {};
    map[String(marketId)] = pref;
    localStorage.setItem(PERP_PREFS_STORAGE_KEY, JSON.stringify(map));
  } catch {
    // ignore
  }
}

interface OhlcLegend {
  open: number;
  high: number;
  low: number;
  close: number;
}

interface CoreMarketTerminalProps {
  marketId: number;
  kind: "PERP" | "SPOT";
  fallbackSymbol?: string;
  perp: LighterPerpMarket | null;
  spot: LighterSpotMarket | null;
  perps: LighterPerpMarket[];
  spots: LighterSpotMarket[];
  walletAddress: string | null;
  isLiveCore?: boolean;
  needsEnableTrading?: boolean;
  enablingTrading?: boolean;
  onEnableTrading?: () => void;
  onSelectMarket: (marketId: number, kind: "PERP" | "SPOT") => void;
  onSelectEvmToken?: (address: string) => void;
  onSelectLaunch?: (launchId: string) => void;
  onConnectWallet: () => void;
  onOpenBridge: () => void;
  onToast: (text: string, kind?: ToastKind) => void;
}

function stripTrailingZeroes(value: string): string {
  return value.replace(/(\.\d*?[1-9])0+$/, "$1").replace(/\.0+$/, "");
}

function formatDocumentTitlePrice(value: number): string | null {
  if (!Number.isFinite(value) || value <= 0) return null;
  const abs = Math.abs(value);
  if (abs >= 1_000) return `$${Math.round(value)}`;
  if (abs >= 1) return `$${stripTrailingZeroes(value.toFixed(2))}`;
  if (abs >= 0.0001) return `$${stripTrailingZeroes(value.toFixed(6))}`;
  return `$${stripTrailingZeroes(value.toPrecision(4))}`;
}

function loadSavedFavorites(): Set<string> {
  try {
    const raw = localStorage.getItem(FAVORITES_STORAGE_KEY);
    if (!raw) return new Set(["PERP:1", "PERP:0"]);
    const parsed = JSON.parse(raw);
    if (Array.isArray(parsed)) {
      return new Set(parsed.filter((x): x is string => typeof x === "string"));
    }
  } catch {
    // ignore storage errors
  }
  return new Set(["PERP:1", "PERP:0"]);
}

function dedupeSortCandles(list: LighterCandle[], tfSec = 0): LighterCandle[] {
  return normalizeClientCandles(list, tfSec);
}

function toChartCandles(sorted: LighterCandle[]): CandlestickData<UTCTimestamp>[] {
  return sorted.map((c) => ({
    time: Math.floor(c.t / 1000) as UTCTimestamp,
    open: c.o,
    high: c.h,
    low: c.l,
    close: c.c,
  }));
}

function toVolumeBars(sorted: LighterCandle[]) {
  return sorted.map((c) => ({
    time: Math.floor(c.t / 1000) as UTCTimestamp,
    value: c.V > 0 ? c.V : c.v * c.c,
    color: c.c >= c.o ? "rgba(60, 255, 178, 0.24)" : "rgba(255, 102, 120, 0.28)",
  }));
}

export const CoreMarketTerminal: React.FC<CoreMarketTerminalProps> = ({
  marketId,
  kind,
  fallbackSymbol,
  perp,
  spot,
  perps,
  spots,
  walletAddress,
  isLiveCore = true,
  needsEnableTrading = false,
  enablingTrading = false,
  onEnableTrading,
  onSelectMarket,
  onSelectEvmToken,
  onSelectLaunch,
  onConnectWallet,
  onOpenBridge,
  onToast,
}) => {
  const isSpot = kind === "SPOT" || Boolean(spot && !perp);
  const symbol = isSpot
    ? spot?.symbol || fallbackSymbol || `SPOT #${marketId}`
    : perp?.symbol || fallbackSymbol || `PERP #${marketId}`;
  const baseSymbol = isSpot ? spot?.baseSymbol || symbol.split("/")[0] : perp?.symbol || symbol;
  const displayName = isSpot ? baseSymbol : symbol;
  const quoteSymbol = isSpot ? spot?.quoteSymbol || "USDC" : "USDC";
  const priceDecimals = Math.min(
    6,
    Math.max(1, isSpot ? spot?.priceDecimals ?? 4 : perp?.priceDecimals ?? 2),
  );
  const maxLev = isSpot ? 1 : perp?.maxLeverage ?? 20;

  // Layout panels (Chainzy collapsible left live markets dock + dropdown + resizable bottom dock)
  const [marketsDockOpen, setMarketsDockOpen] = useState<boolean>(() => {
    try {
      return localStorage.getItem(MARKETS_OPEN_STORAGE_KEY) !== "0";
    } catch {
      return true;
    }
  });
  const [bookDockOpen, setBookDockOpen] = useState<boolean>(() => {
    try {
      return localStorage.getItem(BOOK_OPEN_STORAGE_KEY) !== "0";
    } catch {
      return true;
    }
  });
  const [dockTab, setDockTab] = useState<TradeSelectorTab>(isSpot ? "SPOT" : "PERP");
  const [favorites, setFavorites] = useState<Set<string>>(() => loadSavedFavorites());
  const [bottomHeight, setBottomHeight] = useState<number>(() => {
    try {
      const saved = Number(localStorage.getItem(BOTTOM_HEIGHT_STORAGE_KEY));
      return Number.isFinite(saved) && saved >= 120 && saved <= 520 ? saved : 204;
    } catch {
      return 204;
    }
  });
  const [isResizingBottom, setIsResizingBottom] = useState(false);

  // Market data state
  const [tf, setTf] = useState<CoreTF>("15m");
  const [hasCandles, setHasCandles] = useState(false);
  const [candlesLoading, setCandlesLoading] = useState(false);
  const [historyLoading, setHistoryLoading] = useState(false);
  const [latestCandle, setLatestCandle] = useState<LighterCandle | null>(null);
  const [hoverOhlc, setHoverOhlc] = useState<OhlcLegend | null>(null);
  const [book, setBook] = useState<OrderBookSnapshot | null>(
    () => getCachedMarketDetail(marketId)?.orderBook ?? null,
  );
  const [trades, setTrades] = useState<MarketTrade[]>(
    () => getCachedMarketDetail(marketId)?.trades ?? [],
  );
  const [bookLoading, setBookLoading] = useState<boolean>(() => {
    const cached = getCachedMarketDetail(marketId)?.orderBook;
    return !(cached && (cached.asks.length > 0 || cached.bids.length > 0));
  });
  const [freshTradeIds, setFreshTradeIds] = useState<Set<number>>(new Set());
  const [portfolio, setPortfolio] = useState<CorePortfolio | null>(() =>
    walletAddress ? corePortfolioMemCache.get(walletAddress.toLowerCase()) ?? null : null,
  );
  const [launchPositions, setLaunchPositions] = useState<LaunchPortfolioPosition[]>(() =>
    walletAddress ? launchPositionsMemCache.get(walletAddress.toLowerCase()) ?? [] : [],
  );
  const [bookTab, setBookTab] = useState<"book" | "trades">("book");
  const [bottomTab, setBottomTab] = useState<"balances" | "positions" | "openOrders" | "history">(
    "positions",
  );

  // Execution ticket state (default leverage is strictly 1x unless user saved a custom preference)
  const [side, setSide] = useState<"LONG" | "SHORT" | "BUY" | "SELL">(isSpot ? "BUY" : "LONG");
  const [orderType, setOrderType] = useState<"MARKET" | "LIMIT">("MARKET");
  const [amountInput, setAmountInput] = useState("100");
  const [amountPct, setAmountPct] = useState(0);
  const [limitPrice, setLimitPrice] = useState("");
  const [leverage, setLeverage] = useState<number>(() =>
    isSpot ? 1 : loadPerpMarketPref(marketId, maxLev).leverage,
  );
  const [marginMode, setMarginMode] = useState<PerpMarginMode>(() =>
    isSpot ? "CROSS" : loadPerpMarketPref(marketId, maxLev).marginMode,
  );
  const [accountMode, setAccountMode] = useState<CoreAccountMode>("UNIFIED");
  const [levModalOpen, setLevModalOpen] = useState(false);
  const [marginModalOpen, setMarginModalOpen] = useState(false);
  const [accountModeModalOpen, setAccountModeModalOpen] = useState(false);
  const [settingsBusy, setSettingsBusy] = useState(false);
  const [pnlModalTarget, setPnlModalTarget] = useState<PnLCardModalTarget | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [tpSlOpen, setTpSlOpen] = useState(false);
  const [tpInput, setTpInput] = useState("");
  const [slInput, setSlInput] = useState("");
  const [tpSlBusy, setTpSlBusy] = useState(false);
  const tpInputRef = useRef<HTMLInputElement | null>(null);

  const mainPaneRef = useRef<HTMLDivElement | null>(null);
  const chartBoxRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const posPrimitiveRef = useRef<PositionLineLabelsPrimitive | null>(null);
  const posLinesRef = useRef<IPriceLine[]>([]);
  const barsRef = useRef<LighterCandle[]>([]);
  const latestCandleRef = useRef<LighterCandle | null>(null);
  const activeSeriesKeyRef = useRef<string>("");
  const loadingOlderRef = useRef(false);
  const hasMoreHistoryRef = useRef(true);
  const historyRetryAfterRef = useRef(0);
  const headResyncAtRef = useRef(0);
  const priceDecimalsRef = useRef(priceDecimals);
  priceDecimalsRef.current = priceDecimals;

  const toggleMarketsDock = () => {
    setMarketsDockOpen((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(MARKETS_OPEN_STORAGE_KEY, next ? "1" : "0");
      } catch {
        // ignore
      }
      return next;
    });
  };

  const toggleBookDock = () => {
    setBookDockOpen((prev) => {
      const next = !prev;
      try {
        localStorage.setItem(BOOK_OPEN_STORAGE_KEY, next ? "1" : "0");
      } catch {
        // ignore
      }
      return next;
    });
  };

  const handleToggleFavorite = useCallback((key: string) => {
    setFavorites((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      try {
        localStorage.setItem(FAVORITES_STORAGE_KEY, JSON.stringify(Array.from(next)));
      } catch {
        // ignore
      }
      return next;
    });
  }, []);

  // Reset ticket & transient state on market switch (hydrating cached detail instantly if warm)
  useEffect(() => {
    setSide(isSpot ? "BUY" : "LONG");
    if (isSpot) {
      setLeverage(1);
      setMarginMode("CROSS");
    } else {
      const pref = loadPerpMarketPref(marketId, maxLev);
      setLeverage(pref.leverage);
      setMarginMode(pref.marginMode);
    }
    setLimitPrice("");
    setAmountPct(0);
    setTpInput("");
    setSlInput("");
    const cachedDetail = getCachedMarketDetail(marketId);
    const cachedBook = cachedDetail?.orderBook ?? null;
    setBook(cachedBook);
    setTrades(cachedDetail?.trades ?? []);
    setBookLoading(
      !(cachedBook && (cachedBook.asks.length > 0 || cachedBook.bids.length > 0)),
    );
    setHoverOhlc(null);
    latestCandleRef.current = null;
  }, [marketId, isSpot, maxLev]);

  // Sync Unified / Standard account mode from live Lighter Core account snapshot
  useEffect(() => {
    const mode = portfolio?.onChain?.accountTradingMode;
    if (mode === 1) setAccountMode("UNIFIED");
    else if (mode === 0 && portfolio?.onChain?.found) setAccountMode("STANDARD");
  }, [portfolio?.onChain?.accountTradingMode, portfolio?.onChain?.found]);

  // 1. Instant single-flight read (reuses hover/startup prefetch if already in-flight)
  useEffect(() => {
    let cancelled = false;
    fetchAndCacheMarketDetail(marketId)
      .then((detail) => {
        if (cancelled || !detail) return;
        if (detail.orderBook) setBook(detail.orderBook);
        setTrades(detail.trades);
      })
      .finally(() => {
        if (!cancelled) setBookLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [marketId]);

  const applySeriesData = useCallback((sorted: LighterCandle[]) => {
    barsRef.current = sorted;
    const latest = sorted[sorted.length - 1] ?? null;
    latestCandleRef.current = latest;
    setLatestCandle(latest);
    setHasCandles(sorted.length > 0);
    if (!candleSeriesRef.current || !volSeriesRef.current) return;
    if (sorted.length === 0) {
      candleSeriesRef.current.setData([]);
      volSeriesRef.current.setData([]);
      return;
    }
    candleSeriesRef.current.setData(toChartCandles(sorted));
    volSeriesRef.current.setData(toVolumeBars(sorted));
  }, []);

  const applyInitialViewport = useCallback((totalBars: number) => {
    const chart = chartRef.current;
    if (!chart || totalBars <= 0) return;
    const plotWidth = Math.max(0, (chartBoxRef.current?.clientWidth ?? 0) - 68);
    const targetVisible =
      plotWidth > 0
        ? Math.max(45, Math.min(130, Math.round(plotWidth / 6) - CHART_RIGHT_OFFSET_BARS))
        : 130;
    const visible = Math.min(totalBars, targetVisible);
    chart.timeScale().setVisibleLogicalRange({
      from: Math.max(0, totalBars - visible),
      to: totalBars - 1 + CHART_RIGHT_OFFSET_BARS,
    });
  }, []);

  const loadOlderHistory = useCallback(async () => {
    if (loadingOlderRef.current || !hasMoreHistoryRef.current) return;
    if (Date.now() < historyRetryAfterRef.current) return;
    const currentBars = barsRef.current;
    if (currentBars.length === 0) return;
    const earliestMs = currentBars[0]?.t ?? 0;
    if (earliestMs <= 0) return;

    const reqKey = `${marketId}:${tf}`;
    if (activeSeriesKeyRef.current !== reqKey) return;

    loadingOlderRef.current = true;
    const spinnerTimer = window.setTimeout(() => {
      if (activeSeriesKeyRef.current === reqKey && loadingOlderRef.current) {
        setHistoryLoading(true);
      }
    }, 220);

    try {
      const older = await api.marketCandles(marketId, tf, 500, earliestMs);
      if (activeSeriesKeyRef.current !== reqKey) return;

      const maxGapMs = CORE_TF_SECONDS[tf] * 2000;
      const strictlyOlder = dedupeSortCandles(
        older.filter((c) => c.t < earliestMs),
        CORE_TF_SECONDS[tf],
      );
      if (
        strictlyOlder.length === 0 ||
        earliestMs - strictlyOlder[strictlyOlder.length - 1].t > maxGapMs
      ) {
        // Never stitch disconnected ancient bars across a multi-bar gap onto the left edge.
        hasMoreHistoryRef.current = false;
        markCachedSeriesHasMore(marketId, tf, false);
        return;
      }
      const beforeCount = barsRef.current.length;
      const merged = dedupeSortCandles([...strictlyOlder, ...barsRef.current], CORE_TF_SECONDS[tf]);
      const added = merged.length - beforeCount;

      if (added <= 0) {
        hasMoreHistoryRef.current = false;
        markCachedSeriesHasMore(marketId, tf, false);
        return;
      }

      setCachedCandles(marketId, tf, merged, { hasMore: true });
      const prevRange = chartRef.current?.timeScale().getVisibleLogicalRange();
      applySeriesData(merged);

      if (prevRange && chartRef.current) {
        const nextFrom = prevRange.from + added;
        const nextTo = prevRange.to + added;
        chartRef.current.timeScale().setVisibleLogicalRange({
          from: nextFrom,
          to: nextTo,
        });
        // Keep a generous 180-bar left buffer so fast panning never hits a wall
        if (nextFrom < 180 && hasMoreHistoryRef.current) {
          window.requestAnimationFrame(() => {
            void loadOlderHistoryRef.current();
          });
        }
      }
    } catch {
      // Transient error: allow retry after brief backoff without locking out history
      historyRetryAfterRef.current = Date.now() + 1200;
    } finally {
      window.clearTimeout(spinnerTimer);
      loadingOlderRef.current = false;
      setHistoryLoading(false);
    }
  }, [marketId, tf, applySeriesData]);

  const loadOlderHistoryRef = useRef(loadOlderHistory);
  loadOlderHistoryRef.current = loadOlderHistory;
  const loadedMarketIdRef = useRef<number | null>(null);

  // Self-heal chart head whenever the rightmost bar falls >1 bucket behind live time (e.g. tab sleep or reconnect)
  const resyncStaleHead = useCallback(() => {
    const now = Date.now();
    if (now - headResyncAtRef.current < 10_000) return;
    headResyncAtRef.current = now;
    const reqKey = `${marketId}:${tf}`;
    fetchAndCacheCandles(marketId, tf, 500, false)
      .then((fresh) => {
        if (activeSeriesKeyRef.current !== reqKey || fresh.length === 0) return;
        const prevRange = chartRef.current?.timeScale().getVisibleLogicalRange();
        const prevCount = barsRef.current.length;
        const wasNearRight = !prevRange || prevRange.to >= prevCount - 5;
        applySeriesData(fresh);
        if (wasNearRight) {
          applyInitialViewport(fresh.length);
        } else if (prevRange && chartRef.current) {
          const delta = fresh.length - prevCount;
          chartRef.current.timeScale().setVisibleLogicalRange({
            from: prevRange.from + delta,
            to: prevRange.to + delta,
          });
        }
      })
      .catch(() => {});
  }, [marketId, tf, applySeriesData, applyInitialViewport]);

  // Re-sync chart automatically when returning to a backgrounded browser tab
  useEffect(() => {
    const onVis = () => {
      if (document.visibilityState !== "visible") return;
      const last = latestCandleRef.current;
      if (!last) return;
      const tfMs = CORE_TF_SECONDS[tf] * 1000;
      const currentBucketMs = Math.floor(Date.now() / tfMs) * tfMs;
      if (currentBucketMs > last.t + tfMs) {
        resyncStaleHead();
      }
    };
    document.addEventListener("visibilitychange", onVis);
    return () => document.removeEventListener("visibilitychange", onVis);
  }, [tf, resyncStaleHead]);

  // 2. Instant 0ms render from client RAM candle cache + silent backend RAM/bundle pre-warming
  useEffect(() => {
    let cancelled = false;
    const reqKey = `${marketId}:${tf}`;
    const isMarketSwitch = loadedMarketIdRef.current !== marketId;
    loadedMarketIdRef.current = marketId;
    activeSeriesKeyRef.current = reqKey;
    loadingOlderRef.current = false;
    historyRetryAfterRef.current = 0;
    setHistoryLoading(false);

    let retryTimer: number | null = null;
    let overlayTimer: number | null = null;

    const cached = getCachedCandles(marketId, tf);
    if (cached && cached.bars.length > 0) {
      hasMoreHistoryRef.current = cached.hasMore;
      setCandlesLoading(false);
      applySeriesData(cached.bars);
      applyInitialViewport(cached.bars.length);

      // Warm all sibling TFs in one background gzipped bundle so every TF button is 0ms instant
      prefetchMarketBundle(marketId, 400);

      // If cached head is older than 25s, silently reconcile latest bars without flashing or resetting zoom
      if (Date.now() - cached.fetchedAt > 25_000) {
        fetchAndCacheCandles(marketId, tf, 350, true)
          .then((merged) => {
            if (cancelled || activeSeriesKeyRef.current !== reqKey || merged.length === 0) return;
            const prevRange = chartRef.current?.timeScale().getVisibleLogicalRange();
            const prevCount = barsRef.current.length;
            applySeriesData(merged);
            if (prevRange && chartRef.current) {
              const delta = merged.length - prevCount;
              chartRef.current.timeScale().setVisibleLogicalRange({
                from: prevRange.from + delta,
                to: prevRange.to + delta,
              });
            }
          })
          .catch(() => {});
      }

      return () => {
        cancelled = true;
      };
    }

    // Cache miss: clear immediately only on market switch (never flash blank on same-market TF click)
    hasMoreHistoryRef.current = true;
    if (isMarketSwitch) {
      applySeriesData([]);
    }
    overlayTimer = window.setTimeout(() => {
      if (!cancelled && activeSeriesKeyRef.current === reqKey && (isMarketSwitch || barsRef.current.length === 0)) {
        setCandlesLoading(true);
      }
    }, 180);

    const fetchInitial = (attempt: number) => {
      fetchAndCacheCandles(marketId, tf, 500, false)
        .then((sorted) => {
          if (cancelled || activeSeriesKeyRef.current !== reqKey) return;
          if (overlayTimer !== null) window.clearTimeout(overlayTimer);
          setCandlesLoading(false);
          applySeriesData(sorted);
          applyInitialViewport(sorted.length);
          // Immediately warm all 5 sibling timeframes in one background bundle request
          prefetchMarketBundle(marketId, 400);
        })
        .catch(() => {
          if (cancelled || activeSeriesKeyRef.current !== reqKey) return;
          if (attempt < 1) {
            retryTimer = window.setTimeout(() => fetchInitial(attempt + 1), 800);
          } else {
            if (overlayTimer !== null) window.clearTimeout(overlayTimer);
            setCandlesLoading(false);
          }
        });
    };

    fetchInitial(0);

    return () => {
      cancelled = true;
      if (overlayTimer !== null) window.clearTimeout(overlayTimer);
      if (retryTimer !== null) window.clearTimeout(retryTimer);
    };
  }, [marketId, tf, applySeriesData, applyInitialViewport]);

  // 3. Load wallet Core portfolio once + refresh only on push events
  const reloadPortfolio = useCallback(() => {
    if (!walletAddress) {
      setPortfolio(null);
      setLaunchPositions([]);
      return;
    }
    const low = walletAddress.toLowerCase();
    const cachedPort = corePortfolioMemCache.get(low);
    if (cachedPort) setPortfolio(cachedPort);
    const cachedLp = launchPositionsMemCache.get(low);
    if (cachedLp) setLaunchPositions(cachedLp);

    api
      .corePortfolio(walletAddress)
      .then((p) => {
        corePortfolioMemCache.set(low, p);
        setPortfolio(p);
      })
      .catch(() => {});
    api
      .walletBalances(walletAddress)
      .then((ov) => {
        const nextLp = (ov.positions ?? []).filter((p) => Number.isFinite(p.balance) && p.balance > 1e-6);
        launchPositionsMemCache.set(low, nextLp);
        setLaunchPositions(nextLp);
      })
      .catch(() => {});
  }, [walletAddress]);

  useEffect(() => {
    reloadPortfolio();
  }, [reloadPortfolio]);

  // 4. Real-time push subscription: activates upstream Lighter WS order_book/{id} + trade/{id}
  useEffect(() => {
    const topics = [`market:${marketId}`];
    if (walletAddress) {
      topics.push(`wallet:${walletAddress.toLowerCase()}`);
    }
    return topicStream.subscribe(topics, (ev) => {
      if (ev.type === "ORDERBOOK_UPDATE" && ev.payload) {
        const snap = ev.payload as unknown as OrderBookSnapshot;
        if (snap.marketId === marketId) {
          setBook(snap);
          setBookLoading(false);
          updateCachedMarketOrderBook(marketId, snap);
        }
      } else if (ev.type === "MARKET_TRADE" && ev.payload) {
        const p = ev.payload as { marketId?: number; trades?: MarketTrade[] };
        if (p.marketId === marketId && Array.isArray(p.trades) && p.trades.length > 0) {
          const incomingIds: number[] = [];
          setTrades((prev) => {
            const seen = new Set(prev.map((t) => t.tradeId));
            const fresh = p.trades!.filter((t) => !seen.has(t.tradeId));
            if (fresh.length === 0) return prev;
            for (const f of fresh) incomingIds.push(f.tradeId);
            const merged = [...fresh, ...prev].slice(0, 60);
            updateCachedMarketTrades(marketId, merged);
            return merged;
          });
          if (incomingIds.length > 0) {
            setFreshTradeIds((prev) => {
              const next = new Set(prev);
              for (const id of incomingIds) next.add(id);
              return next;
            });
            window.setTimeout(() => {
              setFreshTradeIds((prev) => {
                const next = new Set(prev);
                for (const id of incomingIds) next.delete(id);
                return next;
              });
            }, 600);
          }
        }
      } else if (ev.type === "MARKET_CANDLE" && ev.payload) {
        const p = ev.payload as { marketId?: number; resolution?: string; candle?: LighterCandle };
        if (p.marketId === marketId && p.resolution && p.candle && p.candle.c > 0) {
          // Keep ALL 6 cached timeframes updated live in client RAM so TF switches are always fresh
          applyLiveCandleToCache(marketId, p.resolution, p.candle);
        }
        if (p.marketId === marketId && p.resolution === tf && p.candle && p.candle.c > 0) {
          const incoming = p.candle;
          const bars = barsRef.current;
          const tfSec = CORE_TF_SECONDS[tf];
          const sec = Math.floor(incoming.t / 1000) as UTCTimestamp;
          if (bars.length > 0) {
            const lastIdx = bars.length - 1;
            const prevBar = bars[lastIdx];
            const lastSec = Math.floor(prevBar.t / 1000);
            if (sec < lastSec) {
              return;
            }
            // Never append a detached candle across a multi-bar gap: re-sync fresh contiguous head instead!
            if (sec > lastSec + tfSec) {
              resyncStaleHead();
              return;
            }
            let bar: LighterCandle;
            if (sec === lastSec) {
              const anchorO =
                lastIdx > 0 && Math.floor(bars[lastIdx - 1].t / 1000) === lastSec - tfSec
                  ? bars[lastIdx - 1].c
                  : prevBar.o;
              bar = {
                ...incoming,
                o: anchorO,
                h: Math.max(prevBar.h, incoming.h, anchorO, incoming.c),
                l: Math.min(prevBar.l, incoming.l, anchorO, incoming.c),
                c: incoming.c,
                v: Math.max(prevBar.v, incoming.v),
                V: Math.max(prevBar.V, incoming.V),
              };
              bars[lastIdx] = bar;
            } else {
              const anchorO = prevBar.c > 0 ? prevBar.c : incoming.o;
              bar = {
                ...incoming,
                o: anchorO,
                h: Math.max(incoming.h, anchorO, incoming.c),
                l: Math.min(incoming.l, anchorO, incoming.c),
                c: incoming.c,
              };
              bars.push(bar);
            }
            latestCandleRef.current = bar;
            setLatestCandle(bar);
            try {
              candleSeriesRef.current?.update({
                time: sec,
                open: bar.o,
                high: bar.h,
                low: bar.l,
                close: bar.c,
              });
              volSeriesRef.current?.update({
                time: sec,
                value: bar.V > 0 ? bar.V : bar.v * bar.c,
                color:
                  bar.c >= bar.o
                    ? "rgba(60, 255, 178, 0.24)"
                    : "rgba(255, 102, 120, 0.28)",
              });
            } catch {
              // ignore out-of-order tick race
            }
          }
        }
      } else if (ev.type === "PORTFOLIO_UPDATE" && ev.payload) {
        const nextPort = ev.payload as unknown as CorePortfolio;
        if (nextPort && Array.isArray(nextPort.perpPositions)) {
          setPortfolio(nextPort);
        }
      } else if (
        ev.type === "WALLET_UPDATE" ||
        ev.type === "BRIDGE_COMPLETED"
      ) {
        reloadPortfolio();
      }
    });
  }, [marketId, tf, walletAddress, reloadPortfolio, resyncStaleHead]);

  // 5. Initialize TradingView Lightweight Chart once per market (never tear down on priceDecimals hydration!)
  useEffect(() => {
    const el = chartBoxRef.current;
    if (!el) return;
    const dec = priceDecimalsRef.current;
    const chart = createChart(el, {
      layout: {
        background: { type: ColorType.Solid, color: "#06060c" },
        textColor: "#8a8f9e",
        fontFamily: "ui-monospace, 'Cascadia Mono', 'SFMono-Regular', Menlo, Consolas, monospace",
        fontSize: 11,
      },
      grid: {
        vertLines: { color: "rgba(255,255,255,0.032)" },
        horzLines: { color: "rgba(255,255,255,0.032)" },
      },
      crosshair: {
        mode: CrosshairMode.Normal,
        vertLine: { color: "rgba(255,255,255,0.18)", labelBackgroundColor: "#141722" },
        horzLine: { color: "rgba(255,255,255,0.18)", labelBackgroundColor: "#141722" },
      },
      rightPriceScale: {
        borderColor: "rgba(255,255,255,0.07)",
        scaleMargins: { top: 0.1, bottom: 0.2 },
      },
      timeScale: {
        borderColor: "rgba(255,255,255,0.07)",
        timeVisible: true,
        secondsVisible: false,
        rightOffset: CHART_RIGHT_OFFSET_BARS,
        rightBarStaysOnScroll: true,
      },
      width: el.clientWidth,
      height: el.clientHeight,
    });

    const cSeries = chart.addSeries(CandlestickSeries, {
      upColor: "#3cffb2",
      downColor: "#f55066",
      wickUpColor: "#3cffb2",
      wickDownColor: "#f55066",
      borderVisible: false,
      priceFormat: {
        type: "price",
        precision: dec,
        minMove: Math.pow(10, -dec),
      },
    });
    const vSeries = chart.addSeries(HistogramSeries, {
      priceFormat: { type: "volume" },
      priceScaleId: "",
      lastValueVisible: false,
      priceLineVisible: false,
    });
    vSeries.priceScale().applyOptions({ scaleMargins: { top: 0.82, bottom: 0 } });

    const posPrimitive = new PositionLineLabelsPrimitive();
    cSeries.attachPrimitive(posPrimitive);

    chart.subscribeCrosshairMove((param) => {
      if (!param.time) {
        setHoverOhlc(null);
        return;
      }
      const d = param.seriesData.get(cSeries) as CandlestickData<UTCTimestamp> | undefined;
      if (d && typeof d.open === "number") {
        setHoverOhlc({ open: d.open, high: d.high, low: d.low, close: d.close });
      } else {
        setHoverOhlc(null);
      }
    });

    let rangeRaf: number | null = null;
    const onVisibleLogicalRangeChange = (range: { from: number; to: number } | null) => {
      if (!range || range.from >= 180 || barsRef.current.length === 0) return;
      if (rangeRaf !== null) return;
      rangeRaf = window.requestAnimationFrame(() => {
        rangeRaf = null;
        const latestRange = chart.timeScale().getVisibleLogicalRange();
        if (latestRange && latestRange.from < 180 && barsRef.current.length > 0) {
          void loadOlderHistoryRef.current();
        }
      });
    };
    chart.timeScale().subscribeVisibleLogicalRangeChange(onVisibleLogicalRangeChange);

    chartRef.current = chart;
    candleSeriesRef.current = cSeries;
    volSeriesRef.current = vSeries;
    posPrimitiveRef.current = posPrimitive;

    // If candles already resolved before chart mounted, hydrate immediately
    if (barsRef.current.length > 0) {
      cSeries.setData(toChartCandles(barsRef.current));
      vSeries.setData(toVolumeBars(barsRef.current));
      applyInitialViewport(barsRef.current.length);
    }

    const ro = new ResizeObserver(() => {
      if (el.clientWidth > 0 && el.clientHeight > 0) {
        chart.applyOptions({ width: el.clientWidth, height: el.clientHeight });
      }
    });
    ro.observe(el);

    return () => {
      if (rangeRaf !== null) window.cancelAnimationFrame(rangeRaf);
      chart.timeScale().unsubscribeVisibleLogicalRangeChange(onVisibleLogicalRangeChange);
      ro.disconnect();
      chart.remove();
      chartRef.current = null;
      candleSeriesRef.current = null;
      volSeriesRef.current = null;
      posPrimitiveRef.current = null;
      posLinesRef.current = [];
    };
  }, [marketId, applyInitialViewport]);

  // Update price precision cleanly in-place when market metadata finishes hydrating
  useEffect(() => {
    candleSeriesRef.current?.applyOptions({
      priceFormat: {
        type: "price",
        precision: priceDecimals,
        minMove: Math.pow(10, -priceDecimals),
      },
    });
  }, [priceDecimals]);

  // Live price map across all markets so positions table PnL updates in real time!
  const livePricesMap = useMemo(() => {
    const map = new Map<string, number>();
    for (const p of perps) {
      map.set(`PERP:${p.marketId}`, getPerpLivePrice(p));
    }
    for (const s of spots) {
      map.set(`SPOT:${s.marketId}`, getSpotLivePrice(s));
    }
    return map;
  }, [perps, spots]);

  const livePrice = useMemo(() => {
    if (book?.midPrice && book.midPrice > 0) return book.midPrice;
    if (isSpot && spot) return getSpotLivePrice(spot);
    if (!isSpot && perp) return getPerpLivePrice(perp);
    return 0;
  }, [book?.midPrice, isSpot, perp, spot]);

  // Chart candles track Lighter's continuous Mark Price (perps) / Index Price (spot)
  const chartLivePrice = useMemo(() => {
    if (isSpot) {
      if (spot?.indexPrice && spot.indexPrice > 0) return spot.indexPrice;
      return livePrice;
    }
    if (perp?.markPrice && perp.markPrice > 0) return perp.markPrice;
    return livePrice;
  }, [isSpot, spot?.indexPrice, perp?.markPrice, livePrice]);

  // Keep rightmost chart candle close breathing with live mark/index ticks & clean bucket rollover
  useEffect(() => {
    const last = latestCandleRef.current;
    if (!last || !candleSeriesRef.current || barsRef.current.length === 0 || chartLivePrice <= 0) {
      return;
    }
    const tfMs = CORE_TF_SECONDS[tf] * 1000;
    const currentBucketMs = Math.floor(Date.now() / tfMs) * tfMs;
    if (currentBucketMs > last.t + tfMs) {
      // Multi-bar gap (e.g. tab resumed from sleep): fetch missing bars instead of freezing the chart!
      resyncStaleHead();
      return;
    }

    let updated: LighterCandle;
    if (currentBucketMs === last.t + tfMs) {
      const openPx = last.c > 0 ? last.c : chartLivePrice;
      updated = {
        t: currentBucketMs,
        o: openPx,
        h: Math.max(openPx, chartLivePrice),
        l: Math.min(openPx, chartLivePrice),
        c: chartLivePrice,
        v: 0,
        V: 0,
      };
      barsRef.current.push(updated);
    } else {
      updated = {
        ...last,
        h: Math.max(last.h, chartLivePrice),
        l: Math.min(last.l, chartLivePrice),
        c: chartLivePrice,
      };
      barsRef.current[barsRef.current.length - 1] = updated;
    }

    latestCandleRef.current = updated;
    setLatestCandle(updated);
    const sec = Math.floor(updated.t / 1000) as UTCTimestamp;
    try {
      candleSeriesRef.current.update({
        time: sec,
        open: updated.o,
        high: updated.h,
        low: updated.l,
        close: updated.c,
      });
      if (currentBucketMs === last.t + tfMs) {
        volSeriesRef.current?.update({
          time: sec,
          value: 0,
          color:
            updated.c >= updated.o
              ? "rgba(60, 255, 178, 0.24)"
              : "rgba(255, 102, 120, 0.28)",
        });
      }
    } catch {
      // ignore series teardown race
    }
  }, [chartLivePrice, tf, resyncStaleHead]);

  const change24h = isSpot ? spot?.dailyPriceChange ?? 0 : perp?.dailyPriceChange ?? 0;

  // Sync browser tab title like Chainzy (e.g. "BTC 50X ↑ $60336" / "LIT ↓ $2.89") without flicker
  const documentTitle = useMemo(() => {
    const label = !isSpot && maxLev > 1 ? `${displayName} ${maxLev}X` : displayName;
    const price = formatDocumentTitlePrice(livePrice);
    if (!price) return label;
    const arrow = change24h > 0 ? "↑" : change24h < 0 ? "↓" : "";
    return [label, arrow, price].filter(Boolean).join(" ");
  }, [displayName, isSpot, maxLev, livePrice, change24h]);

  useEffect(() => {
    if (documentTitle && document.title !== documentTitle) {
      document.title = documentTitle;
    }
  }, [documentTitle]);

  useEffect(() => {
    return () => {
      document.title = "LightFun — Lighter EVM & Core";
    };
  }, []);

  // Compute live-marked Perp positions (Positions tab) and Spot holdings (Balances tab) separately.
  const livePerpPositions = useMemo(() => {
    const mapped = (portfolio?.perpPositions ?? []).map((pos) => {
      const liveMark = livePricesMap.get(`PERP:${pos.marketId}`) ?? pos.markPrice;
      const mark = liveMark > 0 ? liveMark : pos.markPrice;
      const notional = Math.abs(pos.sizeBase) * mark;
      const diff = pos.side === "SHORT" ? pos.entryPrice - mark : mark - pos.entryPrice;
      const unrealizedUsd = pos.entryPrice > 0 ? diff * Math.abs(pos.sizeBase) : pos.unrealizedPnlUsd;
      const realizedUsd = pos.realizedPnlUsd ?? 0;
      const totalPnlUsd = unrealizedUsd + realizedUsd;
      const basis = pos.marginUsd;
      const totalPnlPct = basis > 0 ? (totalPnlUsd / basis) * 100 : pos.unrealizedPnlPct;
      return {
        ...pos,
        markPrice: mark,
        notionalUsd: notional > 0 ? notional : pos.notionalUsd,
        unrealizedPnlUsd: unrealizedUsd,
        realizedPnlUsd: realizedUsd,
        totalPnlUsd,
        totalPnlPct,
        unrealizedPnlPct: basis > 0 ? (unrealizedUsd / basis) * 100 : pos.unrealizedPnlPct,
      };
    });
    if (!isSpot) {
      mapped.sort((a, b) => Number(b.marketId === marketId) - Number(a.marketId === marketId));
    }
    return mapped;
  }, [portfolio?.perpPositions, livePricesMap, isSpot, marketId]);

  const liveSpotHoldings = useMemo(() => {
    const mapped = (portfolio?.spotHoldings ?? []).map((pos) => {
      const liveMark = livePricesMap.get(`SPOT:${pos.marketId}`) ?? pos.markPrice;
      const mark = liveMark > 0 ? liveMark : pos.markPrice;
      const notional = Math.abs(pos.sizeBase) * mark;
      const diff = mark - pos.entryPrice;
      const unrealizedUsd = pos.entryPrice > 0 ? diff * Math.abs(pos.sizeBase) : pos.unrealizedPnlUsd;
      const realizedUsd = pos.realizedPnlUsd ?? 0;
      const totalPnlUsd = unrealizedUsd + realizedUsd;
      const basis = pos.entryPrice * Math.abs(pos.sizeBase);
      const totalPnlPct = basis > 0 ? (totalPnlUsd / basis) * 100 : pos.unrealizedPnlPct;
      return {
        ...pos,
        markPrice: mark,
        notionalUsd: notional > 0 ? notional : pos.notionalUsd,
        unrealizedPnlUsd: unrealizedUsd,
        realizedPnlUsd: realizedUsd,
        totalPnlUsd,
        totalPnlPct,
        unrealizedPnlPct: basis > 0 ? (unrealizedUsd / basis) * 100 : pos.unrealizedPnlPct,
      };
    });
    if (isSpot) {
      mapped.sort((a, b) => Number(b.marketId === marketId) - Number(a.marketId === marketId));
    }
    return mapped;
  }, [portfolio?.spotHoldings, livePricesMap, isSpot, marketId]);

  const activePosition = useMemo(
    () =>
      (isSpot ? liveSpotHoldings : livePerpPositions).find((p) => p.marketId === marketId) ?? null,
    [isSpot, liveSpotHoldings, livePerpPositions, marketId],
  );

  // Silently pre-warm the active market's PNL card PNG in browser RAM so clicking Share opens at 0ms
  useEffect(() => {
    if (!walletAddress || !activePosition) return;
    const url = `/api/pnl-card/core?address=${encodeURIComponent(walletAddress)}&marketId=${activePosition.marketId}&kind=${isSpot ? "SPOT" : "PERP"}`;
    const timer = window.setTimeout(() => {
      void prefetchPnLCard(url).catch(() => {});
    }, 250);
    return () => window.clearTimeout(timer);
  }, [walletAddress, activePosition?.marketId, isSpot]);

  const openPositionsCount = livePerpPositions.length + launchPositions.length;

  const allOpenOrders = useMemo(
    () => (portfolio?.tpSlOrders ?? []).filter((o) => o.status === "ACTIVE"),
    [portfolio?.tpSlOrders],
  );
  const activeTpSlOrders = useMemo(
    () => allOpenOrders.filter((o) => o.marketId === marketId),
    [allOpenOrders, marketId],
  );
  const activeTpOrder = useMemo(
    () => activeTpSlOrders.find((o) => o.orderKind === "TP") ?? null,
    [activeTpSlOrders],
  );
  const activeSlOrder = useMemo(
    () => activeTpSlOrders.find((o) => o.orderKind === "SL") ?? null,
    [activeTpSlOrders],
  );

  const tpDraftNum = useMemo(() => {
    const n = Number(tpInput);
    return Number.isFinite(n) && n > 0 ? n : 0;
  }, [tpInput]);
  const slDraftNum = useMemo(() => {
    const n = Number(slInput);
    return Number.isFinite(n) && n > 0 ? n : 0;
  }, [slInput]);

  const calcProjectedPnl = useCallback(
    (targetPrice: number) => {
      if (!activePosition || targetPrice <= 0 || activePosition.entryPrice <= 0) return null;
      const diff =
        activePosition.side === "SHORT"
          ? activePosition.entryPrice - targetPrice
          : targetPrice - activePosition.entryPrice;
      const usd = diff * Math.abs(activePosition.sizeBase);
      const pct = activePosition.marginUsd > 0 ? (usd / activePosition.marginUsd) * 100 : 0;
      return { usd, pct };
    },
    [activePosition],
  );

  const tpDraftProj = useMemo(() => calcProjectedPnl(tpDraftNum), [calcProjectedPnl, tpDraftNum]);
  const slDraftProj = useMemo(() => calcProjectedPnl(slDraftNum), [calcProjectedPnl, slDraftNum]);

  const fmtPosEntry = useCallback((px: number) => {
    if (!Number.isFinite(px) || px <= 0) return "—";
    if (px >= 1000) return fmtMarketPrice(px, 2);
    if (px >= 1) return fmtMarketPrice(px, 3);
    if (px >= 0.01) return fmtMarketPrice(px, 4);
    return fmtMarketPrice(px, 5);
  }, []);

  // Draw color-coded Entry (Avg), current position (LONG/SHORT), deep crimson Liq, cyan TP, and red SL
  useEffect(() => {
    const cs = candleSeriesRef.current;
    if (!cs) return;
    for (const line of posLinesRef.current) {
      try {
        cs.removePriceLine(line);
      } catch {
        // ignore
      }
    }
    posLinesRef.current = [];
    const labels: ChartPositionLabel[] = [];
    const rightTags: ChartRightAxisTag[] = [];

    // Hide Lightweight Charts' default last-value box while a position is open so live price doesn't duplicate
    try {
      cs.applyOptions({ lastValueVisible: !activePosition });
    } catch {
      // ignore
    }

    if (activePosition) {
      const isShort = activePosition.side === "SHORT";
      const currentLinePrice =
        latestCandle?.c && latestCandle.c > 0
          ? latestCandle.c
          : chartLivePrice > 0
            ? chartLivePrice
            : activePosition.markPrice;

      // Entry line: obsidian black badge with pure white digits ("Avg")
      if (activePosition.entryPrice > 0) {
        posLinesRef.current.push(
          cs.createPriceLine({
            price: activePosition.entryPrice,
            color: "rgba(220, 226, 242, 0.45)",
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            axisLabelColor: "#141722",
            axisLabelTextColor: "#ffffff",
            title: "",
          }),
        );
        rightTags.push({
          price: activePosition.entryPrice,
          text: "Avg",
          bg: "#141722",
          textColor: "#ffffff",
          priority: 3,
        });
      }

      // Current live price line: emerald LONG / rose SHORT tag on Y-axis + pure PnL badge on left
      if (currentLinePrice > 0) {
        const posBg = isShort ? "#f0526b" : "#22e59b";
        const posInk = isShort ? "#ffffff" : "#04160e";
        posLinesRef.current.push(
          cs.createPriceLine({
            price: currentLinePrice,
            color: posBg,
            lineVisible: false,
            axisLabelVisible: true,
            axisLabelColor: posBg,
            axisLabelTextColor: posInk,
            title: "",
          }),
        );
        rightTags.push({
          price: currentLinePrice,
          text: isSpot ? "SPOT" : `${activePosition.side} ${activePosition.leverage}x`,
          bg: posBg,
          textColor: posInk,
          priority: 5,
        });
        labels.push({
          price: currentLinePrice,
          label: "",
          value: `${activePosition.totalPnlUsd >= 0 ? "+" : ""}${fmtPanelUsd(activePosition.totalPnlUsd)} (${fmtPctInt(activePosition.totalPnlPct)})`,
          tone:
            activePosition.totalPnlUsd > 0
              ? "positive"
              : activePosition.totalPnlUsd < 0
                ? "negative"
                : "neutral",
        });
      }

      // Liquidation line: deep blood crimson (visibly deeper red than SL), line-only on left
      if (!isSpot && activePosition.liquidationPrice > 0) {
        posLinesRef.current.push(
          cs.createPriceLine({
            price: activePosition.liquidationPrice,
            color: "#b81229",
            lineWidth: 1,
            lineStyle: LineStyle.Dotted,
            axisLabelVisible: true,
            axisLabelColor: "#990a1e",
            axisLabelTextColor: "#ffffff",
            title: "",
          }),
        );
        rightTags.push({
          price: activePosition.liquidationPrice,
          text: "Liq",
          bg: "#990a1e",
          textColor: "#ffffff",
          priority: 2,
        });
      }

      // Confirmed on-chain TP line: electric cyan (distinct from emerald LONG and black Avg)
      if (!isSpot && activeTpOrder && activeTpOrder.triggerPrice > 0) {
        const proj = calcProjectedPnl(activeTpOrder.triggerPrice);
        posLinesRef.current.push(
          cs.createPriceLine({
            price: activeTpOrder.triggerPrice,
            color: "#38e8ff",
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            axisLabelColor: "#38e8ff",
            axisLabelTextColor: "#03161d",
            title: "",
          }),
        );
        rightTags.push({
          price: activeTpOrder.triggerPrice,
          text: "TP",
          bg: "#38e8ff",
          textColor: "#03161d",
          priority: 4,
        });
        labels.push({
          price: activeTpOrder.triggerPrice,
          label: "",
          value: proj
            ? `${proj.usd >= 0 ? "+" : ""}${fmtPanelUsd(proj.usd)} (${fmtPctInt(proj.pct)})`
            : fmtPosEntry(activeTpOrder.triggerPrice),
          tone: "tp",
        });
      }

      // Confirmed on-chain SL line: alert red
      if (!isSpot && activeSlOrder && activeSlOrder.triggerPrice > 0) {
        const proj = calcProjectedPnl(activeSlOrder.triggerPrice);
        posLinesRef.current.push(
          cs.createPriceLine({
            price: activeSlOrder.triggerPrice,
            color: "#ef4760",
            lineWidth: 1,
            lineStyle: LineStyle.Dashed,
            axisLabelVisible: true,
            axisLabelColor: "#ef4760",
            axisLabelTextColor: "#ffffff",
            title: "",
          }),
        );
        rightTags.push({
          price: activeSlOrder.triggerPrice,
          text: "SL",
          bg: "#ef4760",
          textColor: "#ffffff",
          priority: 4,
        });
        labels.push({
          price: activeSlOrder.triggerPrice,
          label: "",
          value: proj
            ? `${proj.usd >= 0 ? "+" : ""}${fmtPanelUsd(proj.usd)} (${fmtPctInt(proj.pct)})`
            : fmtPosEntry(activeSlOrder.triggerPrice),
          tone: "negative",
        });
      }

      // Real-time draft TP line while typing or tapping ROE presets
      if (
        !isSpot &&
        tpDraftNum > 0 &&
        (!activeTpOrder || Math.abs(activeTpOrder.triggerPrice - tpDraftNum) > 1e-9)
      ) {
        posLinesRef.current.push(
          cs.createPriceLine({
            price: tpDraftNum,
            color: "rgba(56, 232, 255, 0.75)",
            lineWidth: 1,
            lineStyle: LineStyle.LargeDashed,
            axisLabelVisible: true,
            axisLabelColor: "#38e8ff",
            axisLabelTextColor: "#03161d",
            title: "",
          }),
        );
        rightTags.push({
          price: tpDraftNum,
          text: "TP",
          bg: "#38e8ff",
          textColor: "#03161d",
          priority: 4,
        });
        labels.push({
          price: tpDraftNum,
          label: "",
          value: tpDraftProj
            ? `${tpDraftProj.usd >= 0 ? "+" : ""}${fmtPanelUsd(tpDraftProj.usd)} (${fmtPctInt(tpDraftProj.pct)})`
            : fmtPosEntry(tpDraftNum),
          tone: "tp",
          dashed: true,
        });
      }

      // Real-time draft SL line while typing or tapping ROE presets
      if (
        !isSpot &&
        slDraftNum > 0 &&
        (!activeSlOrder || Math.abs(activeSlOrder.triggerPrice - slDraftNum) > 1e-9)
      ) {
        posLinesRef.current.push(
          cs.createPriceLine({
            price: slDraftNum,
            color: "rgba(239, 71, 96, 0.78)",
            lineWidth: 1,
            lineStyle: LineStyle.LargeDashed,
            axisLabelVisible: true,
            axisLabelColor: "#ef4760",
            axisLabelTextColor: "#ffffff",
            title: "",
          }),
        );
        rightTags.push({
          price: slDraftNum,
          text: "SL",
          bg: "#ef4760",
          textColor: "#ffffff",
          priority: 4,
        });
        labels.push({
          price: slDraftNum,
          label: "",
          value: slDraftProj
            ? `${slDraftProj.usd >= 0 ? "+" : ""}${fmtPanelUsd(slDraftProj.usd)} (${fmtPctInt(slDraftProj.pct)})`
            : fmtPosEntry(slDraftNum),
          tone: "negative",
          dashed: true,
        });
      }
    }
    posPrimitiveRef.current?.setLabels(labels, rightTags);
  }, [
    activePosition,
    latestCandle?.c,
    chartLivePrice,
    activeTpOrder,
    activeSlOrder,
    tpDraftNum,
    slDraftNum,
    tpDraftProj,
    slDraftProj,
    calcProjectedPnl,
    fmtPosEntry,
    isSpot,
  ]);

  const startResizeBottom = (e: React.PointerEvent<HTMLDivElement>) => {
    e.preventDefault();
    const startY = e.clientY;
    const startH = bottomHeight;
    const prevCursor = document.body.style.cursor;
    const prevSelect = document.body.style.userSelect;
    document.body.style.cursor = "row-resize";
    document.body.style.userSelect = "none";
    setIsResizingBottom(true);

    let latest = startH;
    const onMove = (ev: PointerEvent) => {
      const containerH = mainPaneRef.current?.clientHeight ?? window.innerHeight - 90;
      const maxH = Math.max(160, containerH - 260);
      const next = Math.round(Math.min(maxH, Math.max(120, startH + (startY - ev.clientY))));
      latest = next;
      setBottomHeight(next);
    };
    const onUp = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      document.body.style.cursor = prevCursor;
      document.body.style.userSelect = prevSelect;
      setIsResizingBottom(false);
      try {
        localStorage.setItem(BOTTOM_HEIGHT_STORAGE_KEY, String(latest));
      } catch {
        // ignore
      }
    };
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
  };

  const vol24h = isSpot ? spot?.dailyQuoteVolume ?? 0 : perp?.dailyQuoteVolume ?? 0;
  const availableUsdc = portfolio?.coreTradingUsdc ?? 0;
  const isSpotSell = isSpot && side === "SELL";
  const maxOrderAsset = isSpotSell ? (activePosition?.sizeBase ?? 0) : availableUsdc;

  const handleAmountTextChange = useCallback(
    (next: string) => {
      setAmountInput(next);
      const num = Number(next);
      if (Number.isFinite(num) && num > 0 && maxOrderAsset > 0) {
        setAmountPct(Math.min(100, Math.max(0, Math.round((num / maxOrderAsset) * 100))));
      } else {
        setAmountPct(0);
      }
    },
    [maxOrderAsset],
  );

  const handleAmountPercentChange = useCallback(
    (pct: number) => {
      setAmountPct(pct);
      if (maxOrderAsset > 0) {
        setAmountInput(formatScrubAmount(maxOrderAsset * (pct / 100), !isSpotSell));
      } else {
        setAmountInput("0");
      }
    },
    [maxOrderAsset, isSpotSell],
  );
  const totalLivePnl = useMemo(
    () =>
      livePerpPositions.reduce((sum, p) => sum + p.totalPnlUsd, 0) +
      launchPositions.reduce((sum, lp) => sum + lp.unrealizedPnlUsdc, 0),
    [livePerpPositions, launchPositions],
  );

  const amountNum = Number(amountInput) || 0;
  const execPx =
    orderType === "LIMIT" && Number(limitPrice) > 0 ? Number(limitPrice) : livePrice;
  const estNotional = isSpot
    ? side === "SELL"
      ? amountNum * execPx
      : amountNum
    : amountNum * leverage;
  const estSizeBase = isSpot
    ? side === "SELL"
      ? amountNum
      : execPx > 0
        ? amountNum / execPx
        : 0
    : execPx > 0
      ? estNotional / execPx
      : 0;
  const estLiqPrice = useMemo(() => {
    if (isSpot || execPx <= 0 || leverage <= 0) return 0;
    const move = 0.9 / leverage;
    return side === "SHORT" ? execPx * (1 + move) : execPx * Math.max(0, 1 - move);
  }, [isSpot, execPx, leverage, side]);

  const minOrderNotional = useMemo(() => {
    const minQ = isSpot ? spot?.minQuoteAmount ?? 0 : perp?.minQuoteAmount ?? 10;
    const minB = (isSpot ? spot?.minBaseAmount ?? 0 : perp?.minBaseAmount ?? 0) * execPx;
    return Math.max(minQ, minB);
  }, [isSpot, spot, perp, execPx]);

  const belowMinOrder =
    !isSpotSell && amountNum > 0 && minOrderNotional > 0 && estNotional < minOrderNotional - 0.05;

  const handleSubmitOrder = async () => {
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    if (amountNum <= 0) {
      onToast("Enter a positive amount", "err");
      return;
    }
    const limitPx = Number(limitPrice);
    if (orderType === "LIMIT" && (!Number.isFinite(limitPx) || limitPx <= 0)) {
      onToast("Enter a valid limit price", "err");
      return;
    }
    setSubmitting(true);
    try {
      if (isLiveCore && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
      }
      const payload: Parameters<typeof api.coreOrder>[0] = {
        address: walletAddress,
        marketId,
        marketKind: isSpot ? "SPOT" : "PERP",
        side,
        orderType,
        leverage: isSpot ? 1 : leverage,
        marginMode: isSpot ? undefined : marginMode,
        price: orderType === "LIMIT" ? limitPx : undefined,
      };
      if (isSpot && side === "SELL") {
        payload.sizeBase = amountNum;
      } else {
        payload.amountUsd = amountNum;
      }
      const res = await api.coreOrder(payload);
      if (res.portfolio) setPortfolio(res.portfolio);
      if (!isSpot || side === "BUY") {
        setBottomTab("positions");
      }
      if (res.order.status !== "FILLED") {
        window.setTimeout(() => reloadPortfolio(), 1200);
      }
      onToast(
        `${res.order.side} ${res.order.symbol} ${fmtUsd(res.order.notionalUsd, true)} @ ${fmtMarketPrice(res.order.price, priceDecimals)}`,
        res.order.side === "SHORT" || res.order.side === "SELL" ? "sell" : "buy",
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Order failed";
      onToast(msg, "err");
      const low = msg.toLowerCase();
      if (low.includes("insufficient") || low.includes("not funded")) {
        onOpenBridge();
      }
    } finally {
      setSubmitting(false);
    }
  };

  const handleClose = async (targetMarketId: number, targetKind: "PERP" | "SPOT", pct: number) => {
    if (!walletAddress) return;
    setSubmitting(true);
    try {
      if (isLiveCore && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
      }
      const res = await api.coreClose({
        address: walletAddress,
        marketId: targetMarketId,
        marketKind: targetKind,
        pct,
      });
      if (res.portfolio) setPortfolio(res.portfolio);
      if (res.order.status !== "FILLED") {
        window.setTimeout(() => reloadPortfolio(), 1200);
      }
      onToast(`Closed ${pct}% ${res.order.symbol} (${fmtUsd(res.order.notionalUsd, true)})`, "ok");
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Close failed", "err");
    } finally {
      setSubmitting(false);
    }
  };

  const applyTpSlRoePreset = (kind: "TP" | "SL", roePct: number) => {
    if (!activePosition || activePosition.entryPrice <= 0) return;
    const lev = Math.max(1, activePosition.leverage);
    const moveRatio = roePct / 100 / lev;
    const isShort = activePosition.side === "SHORT";
    const rawPrice =
      kind === "TP"
        ? isShort
          ? activePosition.entryPrice * (1 - moveRatio)
          : activePosition.entryPrice * (1 + moveRatio)
        : isShort
          ? activePosition.entryPrice * (1 + moveRatio)
          : activePosition.entryPrice * (1 - moveRatio);
    if (!Number.isFinite(rawPrice) || rawPrice <= 0) return;
    const dec = Math.min(6, Math.max(priceDecimals, rawPrice < 1 ? 4 : rawPrice < 1000 ? 3 : 2));
    const formatted = Number(rawPrice.toFixed(dec)).toString();
    if (kind === "TP") setTpInput(formatted);
    else setSlInput(formatted);
  };

  const handleSubmitTpSl = async () => {
    if (!walletAddress || !activePosition) return;
    if (tpDraftNum <= 0 && slDraftNum <= 0) {
      onToast("Enter a Take Profit or Stop Loss price", "err");
      return;
    }
    setTpSlBusy(true);
    try {
      if (isLiveCore && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
      }
      const res = await api.coreSetTpSl({
        address: walletAddress,
        marketId,
        tpPrice: tpDraftNum > 0 ? tpDraftNum : undefined,
        slPrice: slDraftNum > 0 ? slDraftNum : undefined,
      });
      if (res.portfolio) setPortfolio(res.portfolio);
      setTpInput("");
      setSlInput("");
      const parts: string[] = [];
      if (tpDraftNum > 0) parts.push(`TP ${fmtPosEntry(tpDraftNum)}`);
      if (slDraftNum > 0) parts.push(`SL ${fmtPosEntry(slDraftNum)}`);
      onToast(`${displayName} ${parts.join(" · ")} set`, "ok");
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Failed to set TP / SL", "err");
    } finally {
      setTpSlBusy(false);
    }
  };

  const handleCancelTpSl = async (orderId: string, label: string) => {
    if (!walletAddress) return;
    setTpSlBusy(true);
    try {
      if (isLiveCore && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
      }
      const res = await api.coreCancelTpSl({ address: walletAddress, orderId });
      if (res.portfolio) setPortfolio(res.portfolio);
      onToast(`Cancelled ${displayName} ${label}`, "ok");
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Cancel failed", "err");
    } finally {
      setTpSlBusy(false);
    }
  };

  const focusTpSlForPosition = (posMarketId: number, posKind: "PERP" | "SPOT") => {
    if (posMarketId !== marketId || (posKind === "SPOT") !== isSpot) {
      onSelectMarket(posMarketId, posKind);
    }
    if (posKind === "PERP") {
      setTpSlOpen(true);
      window.setTimeout(() => tpInputRef.current?.focus(), 80);
    }
  };

  const asksDisplay = (book?.asks ?? []).slice(0, 18).reverse();
  const bidsDisplay = (book?.bids ?? []).slice(0, 18);
  const hasBookLevels = asksDisplay.length > 0 || bidsDisplay.length > 0;
  const maxBookTotal = Math.max(
    1e-9,
    ...asksDisplay.map((a) => a.total),
    ...bidsDisplay.map((b) => b.total),
  );
  const bestAskPrice =
    book?.bestAsk && book.bestAsk > 0
      ? book.bestAsk
      : asksDisplay[asksDisplay.length - 1]?.price ?? 0;
  const bestBidPrice =
    book?.bestBid && book.bestBid > 0 ? book.bestBid : bidsDisplay[0]?.price ?? 0;
  const bookSpreadPct =
    bestAskPrice > 0 && bestBidPrice > 0 && bestAskPrice >= bestBidPrice
      ? ((bestAskPrice - bestBidPrice) / ((bestAskPrice + bestBidPrice) / 2)) * 100
      : book && Number.isFinite(book.spreadBps) && book.spreadBps > 0
        ? book.spreadBps / 100
        : null;
  const totalAskDepth = asksDisplay.length > 0 ? asksDisplay[0].total : 0;
  const totalBidDepth =
    bidsDisplay.length > 0 ? bidsDisplay[bidsDisplay.length - 1].total : 0;
  const totalVisibleDepth = totalAskDepth + totalBidDepth;
  const bidPressurePct =
    totalVisibleDepth > 0
      ? Math.max(8, Math.min(92, Math.round((totalBidDepth / totalVisibleDepth) * 100)))
      : 50;

  const favKey = makeMarketFavKey(isSpot ? "SPOT" : "PERP", marketId);
  const isCurrentFav = favorites.has(favKey);
  const displayOhlc: OhlcLegend | null = hoverOhlc
    ? hoverOhlc
    : latestCandle
      ? {
          open: latestCandle.o,
          high: latestCandle.h,
          low: latestCandle.l,
          close: latestCandle.c,
        }
      : null;

  const handleConfirmLeverage = async (nextLev: number) => {
    const clamped = Math.min(Math.max(1, maxLev), Math.max(1, Math.round(nextLev)));
    setLeverage(clamped);
    savePerpMarketPref(marketId, { leverage: clamped, marginMode });
    if (!walletAddress || isSpot) {
      setLevModalOpen(false);
      return;
    }
    setSettingsBusy(true);
    try {
      await api.coreUpdateLeverage({
        address: walletAddress,
        marketId,
        leverage: clamped,
        marginMode,
      });
      onToast(`${displayName} leverage set to ${clamped}x`, "ok");
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Failed to update leverage", "err");
    } finally {
      setSettingsBusy(false);
      setLevModalOpen(false);
    }
  };

  const handleConfirmMarginMode = async (nextMode: PerpMarginMode) => {
    setMarginMode(nextMode);
    savePerpMarketPref(marketId, { leverage, marginMode: nextMode });
    if (!walletAddress || isSpot) {
      setMarginModalOpen(false);
      return;
    }
    setSettingsBusy(true);
    try {
      await api.coreUpdateLeverage({
        address: walletAddress,
        marketId,
        leverage,
        marginMode: nextMode,
      });
      onToast(`${displayName} margin mode set to ${nextMode === "ISOLATED" ? "Isolated" : "Cross"}`, "ok");
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Failed to update margin mode", "err");
    } finally {
      setSettingsBusy(false);
      setMarginModalOpen(false);
    }
  };

  const handleConfirmAccountMode = async (nextMode: CoreAccountMode) => {
    if (!walletAddress) {
      setAccountMode(nextMode);
      setAccountModeModalOpen(false);
      onConnectWallet();
      return;
    }
    if (needsEnableTrading) {
      setAccountModeModalOpen(false);
      onToast("Enable Trading first to switch account mode", "err");
      return;
    }
    setSettingsBusy(true);
    try {
      const res = await api.coreUpdateAccountMode({
        address: walletAddress,
        mode: nextMode,
      });
      setAccountMode(res.accountTradingMode === 1 ? "UNIFIED" : "STANDARD");
      if (res.portfolio) setPortfolio(res.portfolio);
      onToast(`Account mode switched to ${nextMode === "UNIFIED" ? "Unified" : "Standard"}`, "ok");
      setAccountModeModalOpen(false);
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Failed to switch account mode", "err");
    } finally {
      setSettingsBusy(false);
    }
  };

  const handleHoverMarket = useCallback(
    (hoveredMarketId: number) => {
      prefetchMarketCandles(hoveredMarketId, tf, 500);
      prefetchMarketDetail(hoveredMarketId);
    },
    [tf],
  );

  const formattedLivePrice = fmtMarketPrice(livePrice, priceDecimals);

  // Monotonic per-market character-count tier: keeps the invisible price slot snug to the
  // market's price scale (so 24h Change sits right next to $2.4024) while never shrinking on ticks.
  const priceSlotCharsRef = useRef<{ key: string; chars: number }>({ key: "", chars: 7 });
  const priceSlotKey = `${kind}:${marketId}`;
  const currentPriceChars = formattedLivePrice === "—" ? 7 : formattedLivePrice.length;
  if (priceSlotCharsRef.current.key !== priceSlotKey) {
    priceSlotCharsRef.current = { key: priceSlotKey, chars: Math.max(7, currentPriceChars) };
  } else if (currentPriceChars > priceSlotCharsRef.current.chars) {
    priceSlotCharsRef.current.chars = currentPriceChars;
  }
  const priceSlotChars = priceSlotCharsRef.current.chars;
  const priceSlotWidthClass =
    priceSlotChars <= 7
      ? "w-[88px] sm:w-[92px] 2xl:w-[108px]"
      : priceSlotChars === 8
        ? "w-[100px] sm:w-[106px] 2xl:w-[122px]"
        : priceSlotChars === 9
          ? "w-[114px] sm:w-[120px] 2xl:w-[138px]"
          : "w-[128px] sm:w-[136px] 2xl:w-[156px]";

  return (
    <div className="h-full w-full flex flex-col lg:flex-row bg-[#06060c] text-[#f4f5f8] overflow-hidden">
      {/* LEFT + CENTER AREA */}
      <div ref={mainPaneRef} className="flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden">
        {/* TOP WORKSPACE: Collapsible Live Markets Dock + Market Header + Chart + Order Book */}
        <div className="flex-1 min-h-0 flex overflow-hidden relative">
          {/* LEFT COLLAPSIBLE MARKETS SIDEBAR (Chainzy TradeChartWorkspace style) */}
          <aside
            aria-label="Markets"
            className={`hidden xl:block relative shrink-0 overflow-hidden transition-[width] duration-200 ease-out border-r ${
              marketsDockOpen
                ? "w-[376px] 2xl:w-[396px] border-white/[0.07]"
                : "w-0 border-transparent"
            }`}
          >
            <div className="absolute inset-y-0 right-0 w-[375px] 2xl:w-[395px]">
              <TradeMarketsPanel
                presentation="panel"
                perps={perps}
                spots={spots}
                selectedMarketId={marketId}
                selectedKind={isSpot ? "SPOT" : "PERP"}
                activeTab={dockTab}
                onActiveTabChange={setDockTab}
                favorites={favorites}
                onToggleFavorite={handleToggleFavorite}
                onSelectMarket={onSelectMarket}
                onSelectEvmToken={onSelectEvmToken}
                onHoverMarket={handleHoverMarket}
              />
            </div>
          </aside>

          {/* CENTER COLUMN: Market Header + Chart/Book */}
          <div className="flex-1 min-w-0 min-h-0 flex flex-col relative overflow-hidden">
            {/* Chainzy-style edge pill toggle for the left Markets Dock */}
            <button
              type="button"
              onClick={toggleMarketsDock}
              aria-label={marketsDockOpen ? "Hide markets list" : "Show markets list"}
              aria-expanded={marketsDockOpen}
              title={marketsDockOpen ? "Hide markets" : "Show markets"}
              className="hidden xl:flex items-center justify-center absolute left-0 top-[54%] -translate-y-1/2 z-20 w-[20px] h-11 rounded-r-[8px] bg-[#0e1019] hover:bg-[#171b29] border border-l-0 border-white/[0.11] text-[#8a8f9e] hover:text-white shadow-[2px_2px_12px_rgba(0,0,0,0.45)] transition-colors cursor-pointer"
            >
              {marketsDockOpen ? (
                <ChevronLeft className="w-3.5 h-3.5" />
              ) : (
                <ChevronRight className="w-3.5 h-3.5" />
              )}
            </button>

            {/* MARKET HEADER STRIP (Chainzy TradeHeader + TradeMarketStats × LightFun HeaderOledWave) */}
            <div className="relative z-30 shrink-0 h-[62px] border-b border-white/[0.07] bg-[#0b0c12]">
              <div className="absolute inset-0 overflow-hidden pointer-events-none">
                <HeaderOledWave
                  trend={change24h > 0 ? "up" : change24h < 0 ? "down" : "flat"}
                />
              </div>

              <div className="relative z-10 h-full px-3 flex items-center justify-between gap-2">
                {/* Left: Static Market Identity + Favorite Star */}
                <div className="relative flex items-center gap-1 shrink-0">
                  <div className="h-10 pl-1 pr-1 inline-flex items-center gap-2 select-none">
                    <MarketAvatar
                      symbol={symbol}
                      kind={isSpot ? "SPOT" : "PERP"}
                      baseSymbol={baseSymbol}
                      quoteSymbol={quoteSymbol}
                      size={32}
                      priority
                    />
                    <div className="flex items-center gap-2 leading-none">
                      <span className="font-mono text-[18px] font-bold tracking-[-0.02em] text-white">
                        {displayName}
                      </span>
                      {!isSpot && (
                        <span className="font-mono text-[11px] font-semibold px-1.5 py-0.5 rounded-[3px] bg-[#f5c95c]/12 text-[#f5c95c] border border-[#f5c95c]/25">
                          {maxLev}x
                        </span>
                      )}
                    </div>
                  </div>

                  <button
                    type="button"
                    onClick={() => handleToggleFavorite(favKey)}
                    aria-pressed={isCurrentFav}
                    aria-label={isCurrentFav ? "Remove from favorites" : "Add to favorites"}
                    className={`w-7 h-7 rounded-[4px] inline-flex items-center justify-center transition-[color,background-color,transform] active:scale-[0.96] cursor-pointer ${
                      isCurrentFav
                        ? "text-[#f5c95c] hover:bg-white/[0.05]"
                        : "text-[#6d7184] hover:text-[#f5c95c] hover:bg-white/[0.05]"
                    }`}
                  >
                    <Star className="w-4 h-4" fill={isCurrentFav ? "currentColor" : "none"} />
                  </button>
                </div>

                {/* Right: Live Market Stats (Fixed-width invisible slots prevent any horizontal jitter on live ticks) */}
                <div className="flex items-center overflow-x-auto whitespace-nowrap [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
                  <div className="hidden md:flex items-center font-mono tabular-nums">
                    {!isSpot && perp && (
                      <>
                        <div className="w-[66px] 2xl:w-[74px] shrink-0">
                          <div className="text-[10px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                            Funding
                          </div>
                          <div
                            className={`text-[12.5px] 2xl:text-[13px] font-semibold mt-0.5 ${
                              (perp.fundingRate ?? 0) >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                            }`}
                          >
                            {fmtFundingPct(perp.fundingRate)}
                          </div>
                        </div>

                        <div aria-hidden="true" className="mx-2.5 2xl:mx-3.5 h-7 w-px bg-white/[0.08] shrink-0" />

                        <div className="w-[82px] 2xl:w-[90px] shrink-0">
                          <div className="text-[10px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                            Open Interest
                          </div>
                          <div className="text-[12.5px] 2xl:text-[13px] font-semibold text-[#e2e5ef] mt-0.5">
                            {fmtUsd(perp.openInterestUsd, true)}
                          </div>
                        </div>

                        <div aria-hidden="true" className="mx-2.5 2xl:mx-3.5 h-7 w-px bg-white/[0.08] shrink-0" />
                      </>
                    )}

                    <div className="w-[68px] 2xl:w-[76px] shrink-0">
                      <div className="text-[10px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        24h Volume
                      </div>
                      <div className="text-[12.5px] 2xl:text-[13px] font-semibold text-[#e2e5ef] mt-0.5">
                        {fmtUsd(vol24h, true)}
                      </div>
                    </div>

                    <div aria-hidden="true" className="mx-2.5 2xl:mx-3.5 h-7 w-px bg-white/[0.08] shrink-0" />

                    <div className="w-[62px] 2xl:w-[68px] shrink-0">
                      <div className="text-[10px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        24h Change
                      </div>
                      <div
                        className={`text-[12.5px] 2xl:text-[13px] font-semibold mt-0.5 [text-shadow:0_1px_8px_rgba(6,6,12,0.92)] ${
                          change24h >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                        }`}
                      >
                        {fmtChange24h(change24h)}
                      </div>
                    </div>

                    <div aria-hidden="true" className="ml-2 mr-1 2xl:ml-2.5 2xl:mr-1.5 h-7 w-px bg-white/[0.08] shrink-0" />
                  </div>

                  {/* Far-Right Live Price Readout inside a per-market monotonic invisible container */}
                  <div className={`${priceSlotWidthClass} text-right font-mono tabular-nums shrink-0`}>
                    <div className="text-[10px] text-[#7e8192] tracking-[0.08em] uppercase md:hidden">
                      {fmtChange24h(change24h)}
                    </div>
                    <div className="text-[21px] sm:text-[22px] 2xl:text-[26px] font-bold tracking-[-0.03em] leading-none text-white [text-shadow:0_1px_10px_rgba(6,6,12,0.95)]">
                      <SplitPrice value={formattedLivePrice} />
                    </div>
                  </div>
                </div>
              </div>
            </div>

            {/* CHART + LIVE ORDER BOOK / TRADES SPLIT */}
            <div className="flex-1 min-h-0 flex overflow-hidden">
              {/* CHART COLUMN */}
              <div className="flex-1 min-w-0 min-h-0 flex flex-col">
                {/* Timeframe + OHLC Legend Bar */}
                <div className="shrink-0 h-9 px-3 border-b border-white/[0.06] bg-[#080910] flex items-center justify-between gap-2">
                  <div className="min-w-0 flex-1 flex items-center gap-2.5 overflow-hidden">
                    <div className="flex items-center gap-0.5 font-mono text-[11.5px] shrink-0">
                      {CORE_TFS.map((item) => (
                        <button
                          key={item}
                          type="button"
                          onClick={() => setTf(item)}
                          onMouseEnter={() => prefetchMarketCandles(marketId, item, 500)}
                          onFocus={() => prefetchMarketCandles(marketId, item, 500)}
                          className={`px-2 h-6 rounded-[3px] cursor-pointer transition-colors ${
                            tf === item
                              ? "bg-white/[0.12] text-white font-semibold"
                              : "text-[#7e8192] hover:text-white hover:bg-white/[0.04]"
                          }`}
                        >
                          {item}
                        </button>
                      ))}
                    </div>

                    {displayOhlc && (
                      <div className="hidden 2xl:flex items-center gap-2 font-mono text-[11px] tabular-nums text-[#7e8192] truncate">
                        <span>
                          O{" "}
                          <strong className="font-medium text-[#d5d8e2]">
                            <SplitPrice value={fmtBookPrice(displayOhlc.open, priceDecimals)} />
                          </strong>
                        </span>
                        <span>
                          H{" "}
                          <strong className="font-medium text-[#3cffb2]">
                            <SplitPrice value={fmtBookPrice(displayOhlc.high, priceDecimals)} />
                          </strong>
                        </span>
                        <span>
                          L{" "}
                          <strong className="font-medium text-[#ff6678]">
                            <SplitPrice value={fmtBookPrice(displayOhlc.low, priceDecimals)} />
                          </strong>
                        </span>
                        <span>
                          C{" "}
                          <strong
                            className={`font-medium ${
                              displayOhlc.close >= displayOhlc.open
                                ? "text-[#3cffb2]"
                                : "text-[#ff6678]"
                            }`}
                          >
                            <SplitPrice value={fmtBookPrice(displayOhlc.close, priceDecimals)} />
                          </strong>
                        </span>
                      </div>
                    )}
                  </div>

                  <div className="flex items-center gap-2 shrink-0">
                    <button
                      type="button"
                      onClick={toggleBookDock}
                      aria-pressed={bookDockOpen}
                      title={bookDockOpen ? "Hide Order Book" : "Show Order Book"}
                      className={`hidden lg:inline-flex items-center gap-1 px-2 h-6 rounded-[3px] font-mono text-[11px] transition-colors cursor-pointer whitespace-nowrap ${
                        bookDockOpen
                          ? "bg-white/[0.09] text-white"
                          : "text-[#7e8192] hover:text-white hover:bg-white/[0.04]"
                      }`}
                    >
                      <BookOpen className="w-3 h-3" />
                      Book
                    </button>
                  </div>
                </div>

                {/* TradingView Lightweight Canvas */}
                <div className="flex-1 min-h-[210px] relative bg-[#06060c]">
                  <div ref={chartBoxRef} className="absolute inset-0" />
                  {historyLoading && hasCandles && (
                    <div className="absolute top-2 left-3 z-10 pointer-events-none px-2 py-0.5 rounded-[3px] bg-[#0b0d16]/85 border border-white/[0.08] font-mono text-[10px] tracking-[0.08em] uppercase text-[#8a8f9e]">
                      Loading history…
                    </div>
                  )}
                  {candlesLoading && !hasCandles && (
                    <div className="absolute inset-0 flex flex-col items-center justify-center gap-2 bg-[#06060c]/80 pointer-events-none">
                      <DotMatrixIcon variant="disconnected" size={30} accentColor="#45f3ff" />
                      <span className="font-mono text-[10.5px] uppercase tracking-[0.14em] text-[#7e8192]">
                        LOADING {displayName}
                      </span>
                    </div>
                  )}
                </div>
              </div>

              {/* LIVE ORDER BOOK & TRADES SIDE COLUMN (collapsible) */}
              {bookDockOpen && (
                <div className="hidden lg:flex w-[228px] xl:w-[244px] shrink-0 flex-col min-h-0 border-l border-white/[0.07] bg-[#08090e]">
                  <div className="shrink-0 h-9 px-2 border-b border-white/[0.06] flex items-center gap-1 font-mono text-[11.5px]">
                    <button
                      type="button"
                      onClick={() => setBookTab("book")}
                      className={`flex-1 h-6 rounded-[3px] cursor-pointer transition-colors ${
                        bookTab === "book"
                          ? "bg-white/[0.1] text-white font-medium"
                          : "text-[#7e8192] hover:text-white"
                      }`}
                    >
                      Order Book
                    </button>
                    <button
                      type="button"
                      onClick={() => setBookTab("trades")}
                      className={`flex-1 h-6 rounded-[3px] cursor-pointer transition-colors ${
                        bookTab === "trades"
                          ? "bg-white/[0.1] text-white font-medium"
                          : "text-[#7e8192] hover:text-white"
                      }`}
                    >
                      Trades
                    </button>
                  </div>

                  {bookTab === "book" ? (
                    <div className="flex-1 min-h-0 flex flex-col font-mono text-[11px] tabular-nums overflow-hidden">
                      <div className="shrink-0 grid grid-cols-2 px-2.5 py-1.5 text-[10px] tracking-[0.02em] text-[#6d7184] border-b border-white/[0.05] bg-[#07080d]">
                        <span>Price ({quoteSymbol})</span>
                        <span className="text-right">Size ({baseSymbol})</span>
                      </div>

                      {/* Asks */}
                      <div className="flex-1 min-h-0 flex flex-col justify-end overflow-hidden py-0.5">
                        {asksDisplay.length > 0 ? (
                          asksDisplay.map((lvl, idx) => {
                            const depthPct = Math.min(100, (lvl.total / maxBookTotal) * 100);
                            return (
                              <button
                                key={`a-${idx}`}
                                type="button"
                                onClick={() => {
                                  if (orderType === "LIMIT" && lvl.price > 0) {
                                    setLimitPrice(String(lvl.price));
                                  } else if (!isSpot && activePosition && lvl.price > 0) {
                                    setTpSlOpen(true);
                                    const isProfitSide =
                                      activePosition.side === "SHORT"
                                        ? lvl.price < livePrice
                                        : lvl.price > livePrice;
                                    if (isProfitSide) setTpInput(String(lvl.price));
                                    else setSlInput(String(lvl.price));
                                  }
                                }}
                                className="group relative w-full grid grid-cols-2 items-center px-2.5 h-[22px] shrink-0 hover:bg-white/[0.055] text-left cursor-pointer transition-colors"
                              >
                                <div
                                  className="absolute right-0 top-[1px] bottom-[1px] pointer-events-none transition-[width] duration-150 ease-out"
                                  style={{
                                    width: `${depthPct}%`,
                                    background:
                                      "linear-gradient(270deg, rgba(255, 102, 120, 0.22) 0%, rgba(255, 102, 120, 0.05) 100%)",
                                  }}
                                />
                                <span className="relative text-[#ff6678] font-medium group-hover:text-[#ff8392] transition-colors">
                                  <SplitPrice value={fmtBookPrice(lvl.price, priceDecimals)} />
                                </span>
                                <span className="relative text-right text-[#c9cdd9] group-hover:text-white transition-colors">
                                  {fmtNum(lvl.size, 4)}
                                </span>
                              </button>
                            );
                          })
                        ) : bookLoading ? (
                          Array.from({ length: 16 }, (_, i) => {
                            const depthW = Math.max(12, Math.round(88 - i * 4.8));
                            const sizeW = 34 + ((i * 19) % 28);
                            return (
                              <div
                                key={`ask-sk-${i}`}
                                className="relative w-full grid grid-cols-2 items-center px-2.5 h-[22px] shrink-0"
                              >
                                <div
                                  className="absolute right-0 top-[1px] bottom-[1px] ob-skel-bar"
                                  style={{
                                    width: `${depthW}%`,
                                    animationDelay: `${(15 - i) * 35}ms`,
                                    background:
                                      "linear-gradient(270deg, rgba(255, 102, 120, 0.10) 0%, rgba(255, 102, 120, 0.02) 100%)",
                                  }}
                                />
                                <span
                                  className="relative h-[9px] w-[58px] rounded-[2px] bg-[#ff6678]/[0.16] ob-skel-bar"
                                  style={{ animationDelay: `${(15 - i) * 35}ms` }}
                                />
                                <span
                                  className="relative justify-self-end h-[9px] rounded-[2px] bg-white/[0.065] ob-skel-bar"
                                  style={{
                                    width: `${sizeW}px`,
                                    animationDelay: `${(15 - i) * 35 + 90}ms`,
                                  }}
                                />
                              </div>
                            );
                          })
                        ) : (
                          <div className="my-auto text-center text-[11px] text-[#5c6072]">
                            No active asks
                          </div>
                        )}
                      </div>

                      {/* Mid Price & Live Spread Divider */}
                      <div className="shrink-0 px-2.5 py-2 border-y border-white/[0.07] bg-[#0b0d16] flex items-center justify-between gap-2">
                        <span className="text-[13.5px] font-bold tracking-[-0.02em] text-white leading-none">
                          <SplitPrice value={fmtMarketPrice(livePrice, priceDecimals)} />
                        </span>
                        {bookSpreadPct !== null ? (
                          <span className="text-[10px] text-[#7e8192] leading-none whitespace-nowrap">
                            Spread{" "}
                            <span className="text-[#b8bdcc] font-medium">
                              {bookSpreadPct < 0.01
                                ? bookSpreadPct.toFixed(3)
                                : bookSpreadPct.toFixed(2)}
                              %
                            </span>
                          </span>
                        ) : bookLoading ? (
                          <span className="h-[9px] w-[62px] rounded-[2px] bg-white/[0.07] ob-skel-bar" />
                        ) : null}
                      </div>

                      {/* Bids */}
                      <div className="flex-1 min-h-0 flex flex-col justify-start overflow-hidden py-0.5">
                        {bidsDisplay.length > 0 ? (
                          bidsDisplay.map((lvl, idx) => {
                            const depthPct = Math.min(100, (lvl.total / maxBookTotal) * 100);
                            return (
                              <button
                                key={`b-${idx}`}
                                type="button"
                                onClick={() => {
                                  if (orderType === "LIMIT" && lvl.price > 0) {
                                    setLimitPrice(String(lvl.price));
                                  } else if (!isSpot && activePosition && lvl.price > 0) {
                                    setTpSlOpen(true);
                                    const isProfitSide =
                                      activePosition.side === "SHORT"
                                        ? lvl.price < livePrice
                                        : lvl.price > livePrice;
                                    if (isProfitSide) setTpInput(String(lvl.price));
                                    else setSlInput(String(lvl.price));
                                  }
                                }}
                                className="group relative w-full grid grid-cols-2 items-center px-2.5 h-[22px] shrink-0 hover:bg-white/[0.055] text-left cursor-pointer transition-colors"
                              >
                                <div
                                  className="absolute right-0 top-[1px] bottom-[1px] pointer-events-none transition-[width] duration-150 ease-out"
                                  style={{
                                    width: `${depthPct}%`,
                                    background:
                                      "linear-gradient(270deg, rgba(60, 255, 178, 0.19) 0%, rgba(60, 255, 178, 0.04) 100%)",
                                  }}
                                />
                                <span className="relative text-[#3cffb2] font-medium group-hover:text-[#6fffc8] transition-colors">
                                  <SplitPrice value={fmtBookPrice(lvl.price, priceDecimals)} />
                                </span>
                                <span className="relative text-right text-[#c9cdd9] group-hover:text-white transition-colors">
                                  {fmtNum(lvl.size, 4)}
                                </span>
                              </button>
                            );
                          })
                        ) : bookLoading ? (
                          Array.from({ length: 16 }, (_, i) => {
                            const depthW = Math.min(88, Math.round(14 + i * 4.8));
                            const sizeW = 36 + ((i * 23) % 26);
                            return (
                              <div
                                key={`bid-sk-${i}`}
                                className="relative w-full grid grid-cols-2 items-center px-2.5 h-[22px] shrink-0"
                              >
                                <div
                                  className="absolute right-0 top-[1px] bottom-[1px] ob-skel-bar"
                                  style={{
                                    width: `${depthW}%`,
                                    animationDelay: `${i * 35}ms`,
                                    background:
                                      "linear-gradient(270deg, rgba(60, 255, 178, 0.09) 0%, rgba(60, 255, 178, 0.02) 100%)",
                                  }}
                                />
                                <span
                                  className="relative h-[9px] w-[58px] rounded-[2px] bg-[#3cffb2]/[0.15] ob-skel-bar"
                                  style={{ animationDelay: `${i * 35}ms` }}
                                />
                                <span
                                  className="relative justify-self-end h-[9px] rounded-[2px] bg-white/[0.065] ob-skel-bar"
                                  style={{
                                    width: `${sizeW}px`,
                                    animationDelay: `${i * 35 + 90}ms`,
                                  }}
                                />
                              </div>
                            );
                          })
                        ) : (
                          <div className="my-auto text-center text-[11px] text-[#5c6072]">
                            No active bids
                          </div>
                        )}
                      </div>

                      {/* Sleek Bid / Ask Depth Ratio Footer */}
                      <div className="shrink-0 px-2.5 py-1.5 border-t border-white/[0.06] bg-[#07080d] space-y-1">
                        <div className="flex items-center justify-between text-[9.5px] leading-none">
                          <span className={hasBookLevels ? "text-[#3cffb2]/90 font-medium" : "text-[#585c6e]"}>
                            B {hasBookLevels ? `${bidPressurePct}%` : "—"}
                          </span>
                          <span className={hasBookLevels ? "text-[#ff6678]/90 font-medium" : "text-[#585c6e]"}>
                            {hasBookLevels ? `${100 - bidPressurePct}%` : "—"} S
                          </span>
                        </div>
                        <div className="h-[3px] w-full rounded-full overflow-hidden bg-white/[0.06] flex gap-[2px]">
                          <div
                            className={`h-full rounded-l-full transition-[width] duration-300 ease-out ${
                              hasBookLevels ? "bg-[#3cffb2]/75" : "bg-white/[0.1] ob-skel-bar"
                            }`}
                            style={{ width: `${hasBookLevels ? bidPressurePct : 50}%` }}
                          />
                          <div
                            className={`h-full flex-1 rounded-r-full transition-colors ${
                              hasBookLevels ? "bg-[#ff6678]/75" : "bg-white/[0.07] ob-skel-bar"
                            }`}
                          />
                        </div>
                      </div>
                    </div>
                  ) : (
                    <div className="flex-1 overflow-y-auto font-mono text-[11px] tabular-nums">
                      <div className="grid grid-cols-[1fr_0.95fr_0.65fr] px-2.5 py-1.5 text-[10px] tracking-[0.02em] text-[#6d7184] border-b border-white/[0.05] bg-[#07080d]">
                        <span>Price</span>
                        <span className="text-right">{isSpot ? "Value" : "Size"}</span>
                        <span className="text-right">Time</span>
                      </div>
                      {trades.map((tr) => {
                        const isFresh = freshTradeIds.has(tr.tradeId);
                        const tradeUsd = tr.usdAmount > 0 ? tr.usdAmount : tr.price * tr.size;
                        return (
                          <div
                            key={tr.tradeId}
                            className={`grid grid-cols-[1fr_0.95fr_0.65fr] px-2.5 py-1 border-b border-white/[0.03] ${
                              isFresh
                                ? tr.side === "BUY"
                                  ? "animate-trade-buy"
                                  : "animate-trade-sell"
                                : ""
                            }`}
                          >
                            <span
                              className={
                                tr.side === "BUY" ? "text-[#3cffb2]" : "text-[#ff6678]"
                              }
                            >
                              <SplitPrice value={fmtBookPrice(tr.price, priceDecimals)} />
                            </span>
                            <span className="text-right text-[#c7cbd6] whitespace-nowrap">
                              {isSpot ? fmtTradeValue(tradeUsd) : fmtNum(tr.size, 3)}
                            </span>
                            <span className="text-right text-[#6d7184]">
                              {fmtAgo(tr.timestamp)}
                            </span>
                          </div>
                        );
                      })}
                      {trades.length === 0 && bookLoading && (
                        <div>
                          {Array.from({ length: 18 }, (_, i) => (
                            <div
                              key={`tr-sk-${i}`}
                              className="grid grid-cols-[1fr_0.95fr_0.65fr] items-center px-2.5 h-[24px] border-b border-white/[0.03]"
                            >
                              <span
                                className={`h-[9px] w-[54px] rounded-[2px] ob-skel-bar ${
                                  i % 2 === 0 ? "bg-[#3cffb2]/[0.14]" : "bg-[#ff6678]/[0.15]"
                                }`}
                                style={{ animationDelay: `${i * 35}ms` }}
                              />
                              <span
                                className="justify-self-end h-[9px] w-[38px] rounded-[2px] bg-white/[0.065] ob-skel-bar"
                                style={{ animationDelay: `${i * 35 + 80}ms` }}
                              />
                              <span
                                className="justify-self-end h-[9px] w-[24px] rounded-[2px] bg-white/[0.05] ob-skel-bar"
                                style={{ animationDelay: `${i * 35 + 140}ms` }}
                              />
                            </div>
                          ))}
                        </div>
                      )}
                      {trades.length === 0 && !bookLoading && (
                        <div className="py-8 text-center text-[11.5px] text-[#666a7c]">
                          No recent trades yet
                        </div>
                      )}
                    </div>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>

        {/* VERTICAL RESIZE HANDLE */}
        <div
          role="separator"
          aria-orientation="horizontal"
          aria-label="Resize bottom panel"
          onPointerDown={startResizeBottom}
          className={`shrink-0 h-[5px] border-t border-white/[0.07] bg-[#08090e] hover:bg-[#45f3ff]/25 cursor-row-resize flex items-center justify-center transition-colors ${
            isResizingBottom ? "bg-[#45f3ff]/35" : ""
          }`}
        >
          <span className="w-8 h-[2px] rounded-full bg-white/15" />
        </div>

        {/* BOTTOM BALANCES / POSITIONS / OPEN ORDERS / TRADE HISTORY DOCK */}
        <div
          style={{ height: bottomHeight }}
          className="shrink-0 bg-[#08090e] flex flex-col min-h-[120px]"
        >
          <div className="shrink-0 h-9 px-3 border-b border-white/[0.06] flex items-center font-mono text-[12px]">
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => setBottomTab("balances")}
                className={`px-2.5 h-6 rounded-[3px] cursor-pointer transition-colors ${
                  bottomTab === "balances"
                    ? "bg-white/[0.1] text-white font-medium"
                    : "text-[#7e8192] hover:text-white"
                }`}
              >
                Balances
              </button>
              <button
                type="button"
                onClick={() => setBottomTab("positions")}
                className={`px-2.5 h-6 rounded-[3px] cursor-pointer transition-colors ${
                  bottomTab === "positions"
                    ? "bg-white/[0.1] text-white font-medium"
                    : "text-[#7e8192] hover:text-white"
                }`}
              >
                Positions{openPositionsCount > 0 ? ` (${openPositionsCount})` : ""}
              </button>
              <button
                type="button"
                onClick={() => setBottomTab("openOrders")}
                className={`px-2.5 h-6 rounded-[3px] cursor-pointer transition-colors ${
                  bottomTab === "openOrders"
                    ? "bg-white/[0.1] text-white font-medium"
                    : "text-[#7e8192] hover:text-white"
                }`}
              >
                Open Orders{allOpenOrders.length > 0 ? ` (${allOpenOrders.length})` : ""}
              </button>
              <button
                type="button"
                onClick={() => setBottomTab("history")}
                className={`px-2.5 h-6 rounded-[3px] cursor-pointer transition-colors ${
                  bottomTab === "history"
                    ? "bg-white/[0.1] text-white font-medium"
                    : "text-[#7e8192] hover:text-white"
                }`}
              >
                Trade History
              </button>
            </div>
          </div>

          <div className="flex-1 overflow-auto font-mono text-[12px] tabular-nums">
            {!walletAddress ? (
              <div className="h-full flex flex-col items-center justify-center gap-2 py-4">
                <DotMatrixIcon variant="disconnected" size={32} accentColor="#ffffff" />
                <div className="font-mono text-[11px] tracking-widest text-[#8a8f9e] uppercase">
                  Connect wallet to view positions &amp; trade Lighter Core
                </div>
                <button
                  type="button"
                  onClick={onConnectWallet}
                  className="mt-0.5 px-3.5 py-1.5 bg-[#f5f5f5] hover:bg-white text-[#06060c] text-[12px] font-semibold rounded-[3px] active:scale-[0.96] transition-transform cursor-pointer"
                >
                  Connect Wallet
                </button>
              </div>
            ) : bottomTab === "positions" ? (
              <table className="w-full min-w-[700px] text-left border-collapse">
                <thead>
                  <tr className="text-[10.5px] uppercase tracking-[0.06em] text-[#666a7c] border-b border-white/[0.05]">
                    <th className="py-2 pl-3 pr-2 font-normal">Market</th>
                    <th className="py-2 px-2 font-normal">Size</th>
                    <th className="py-2 px-2 font-normal">Liq. Price</th>
                    <th className="py-2 px-2 font-normal">Entry</th>
                    <th className="py-2 px-2 font-normal">Margin</th>
                    <th className="py-2 px-2 font-normal">PnL</th>
                    <th className="py-2 pl-2 pr-3.5 font-normal text-right">Action</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {livePerpPositions.map((pos) => {
                    const posTpSl = (portfolio?.tpSlOrders ?? []).filter(
                      (o) => o.marketId === pos.marketId && o.status === "ACTIVE",
                    );
                    const hasTp = posTpSl.some((o) => o.orderKind === "TP");
                    const hasSl = posTpSl.some((o) => o.orderKind === "SL");
                    const isActiveRow = !isSpot && pos.marketId === marketId;
                    return (
                      <tr
                        key={`PERP-${pos.marketId}`}
                        onClick={() => onSelectMarket(pos.marketId, "PERP")}
                        className={`cursor-pointer transition-colors ${
                          isActiveRow
                            ? "bg-white/[0.055] hover:bg-white/[0.075]"
                            : "hover:bg-white/[0.03]"
                        }`}
                      >
                        <td
                          className={`py-2 pl-3 pr-2 ${
                            isActiveRow ? "shadow-[inset_2px_0_0_rgba(255,255,255,0.55)]" : ""
                          }`}
                        >
                          <div className="flex items-center gap-2">
                            <MarketAvatar
                              symbol={pos.symbol}
                              kind="PERP"
                              size={20}
                              priority
                            />
                            <span className="font-semibold text-white">
                              {`${pos.symbol} ${pos.side} ${pos.leverage}x`}
                            </span>
                            {(hasTp || hasSl) && (
                              <span className="inline-flex items-center gap-1 text-[9.5px] font-medium">
                                {hasTp && (
                                  <span className="px-1 py-[1px] rounded-[2px] bg-[#38e8ff]/12 text-[#38e8ff] border border-[#38e8ff]/28">
                                    TP
                                  </span>
                                )}
                                {hasSl && (
                                  <span className="px-1 py-[1px] rounded-[2px] bg-[#ff6678]/12 text-[#ff6678] border border-[#ff6678]/25">
                                    SL
                                  </span>
                                )}
                              </span>
                            )}
                          </div>
                        </td>
                        <td className="py-2 px-2 text-white">
                          {fmtNum(pos.sizeBase, 4)} ({fmtUsd(pos.notionalUsd, true)})
                        </td>
                        <td className="py-2 px-2 text-[#ff6678]">
                          {pos.liquidationPrice > 0 ? (
                            <SplitPrice value={fmtPosEntry(pos.liquidationPrice)} />
                          ) : (
                            "—"
                          )}
                        </td>
                        <td className="py-2 px-2 text-[#c8cdd9]">
                          <SplitPrice value={fmtPosEntry(pos.entryPrice)} />
                        </td>
                        <td className="py-2 px-2 text-[#d5d8e2]">
                          {fmtPanelUsd(pos.marginUsd)}
                        </td>
                        <td
                          className={`py-2 px-2 font-semibold ${
                            pos.totalPnlUsd >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                          }`}
                        >
                          <div className="inline-flex items-center gap-1.5">
                            <span>
                              {pos.totalPnlUsd > 0 ? "+" : ""}
                              {fmtPanelUsd(pos.totalPnlUsd)} ({fmtPctInt(pos.totalPnlPct)})
                            </span>
                            {walletAddress && (() => {
                              const pnlUrl = `/api/pnl-card/core?address=${encodeURIComponent(walletAddress)}&marketId=${pos.marketId}&kind=PERP`;
                              return (
                                <button
                                  type="button"
                                  title="Share PNL Card"
                                  aria-label={`Share ${pos.symbol} PNL Card`}
                                  onPointerEnter={() => void prefetchPnLCard(pnlUrl).catch(() => {})}
                                  onFocus={() => void prefetchPnLCard(pnlUrl).catch(() => {})}
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    const symClean = pos.symbol.replace("/", "_").toLowerCase();
                                    setPnlModalTarget({
                                      imageUrl: pnlUrl,
                                      filename: `lightfun-${symClean}-pnl.png`,
                                      label: pos.symbol,
                                    });
                                  }}
                                  className="p-0.5 rounded-[3px] text-[#5c6273] opacity-65 hover:opacity-100 hover:text-[#53cbbd] transition-[color,opacity] cursor-pointer"
                                >
                                  <PnLShareIcon className="w-3 h-3" />
                                </button>
                              );
                            })()}
                          </div>
                        </td>
                        <td
                          className="py-2 pl-2 pr-3.5 text-right"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <div className="inline-flex items-center gap-1.5">
                            <button
                              type="button"
                              onClick={() => focusTpSlForPosition(pos.marketId, "PERP")}
                              className="px-2 py-0.5 rounded-[3px] bg-white/[0.06] hover:bg-white/[0.12] text-[#d5d8e2] hover:text-white border border-white/[0.1] cursor-pointer text-[11px] transition-colors"
                            >
                              TP / SL
                            </button>
                            <button
                              type="button"
                              disabled={submitting}
                              onClick={() => handleClose(pos.marketId, "PERP", 100)}
                              className="px-2.5 py-0.5 rounded-[3px] bg-[#ff6678]/16 hover:bg-[#ff6678]/28 text-[#ff6678] border border-[#ff6678]/35 cursor-pointer text-[11px] font-medium transition-colors"
                            >
                              Market Close
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                  {launchPositions.map((lp) => {
                    const entryMcap =
                      lp.priceUsdc > 0 && lp.marketCapUsdc > 0 && lp.avgEntryPriceUsdc > 0
                        ? lp.avgEntryPriceUsdc * (lp.marketCapUsdc / lp.priceUsdc)
                        : 0;
                    const invested = lp.costBasisUsdc > 0 ? lp.costBasisUsdc : lp.boughtUsdc;
                    return (
                      <tr
                        key={`LAUNCH-${lp.launchId}`}
                        onClick={() => onSelectLaunch?.(lp.launchId)}
                        className="hover:bg-white/[0.03] cursor-pointer transition-colors"
                      >
                        <td className="py-2 pl-3 pr-2">
                          <div className="flex items-center gap-2">
                            <MarketAvatar
                              symbol={lp.symbol}
                              kind="TOKEN"
                              baseSymbol={lp.symbol}
                              size={20}
                            />
                            <span className="font-semibold text-white">
                              ${lp.symbol}
                            </span>
                            <LightFunMarkIcon className="w-[10px] h-[14px] text-[#5c6273] opacity-65 shrink-0" />
                          </div>
                        </td>
                        <td className="py-2 px-2 text-white">
                          {fmtNum(lp.balance, 2)} ({fmtUsd(lp.valueUsdc, true)})
                        </td>
                        <td className="py-2 px-2" />
                        <td className="py-2 px-2 text-[#c8cdd9]">
                          {entryMcap > 0 ? (
                            `${fmtUsd(entryMcap, true)} MC`
                          ) : (
                            <SplitPrice value={fmtPosEntry(lp.avgEntryPriceUsdc)} />
                          )}
                        </td>
                        <td className="py-2 px-2 text-[#d5d8e2]">
                          {fmtPanelUsd(invested)}
                        </td>
                        <td
                          className={`py-2 px-2 font-semibold ${
                            lp.unrealizedPnlUsdc >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                          }`}
                        >
                          <div className="inline-flex items-center gap-1.5">
                            <span>
                              {lp.unrealizedPnlUsdc > 0 ? "+" : ""}
                              {fmtPanelUsd(lp.unrealizedPnlUsdc)} ({fmtPctInt(lp.unrealizedPnlPct)})
                            </span>
                            {walletAddress && (() => {
                              const pnlUrl = `/api/pnl-card/launch?address=${encodeURIComponent(walletAddress)}&launchId=${encodeURIComponent(lp.launchId)}`;
                              return (
                                <button
                                  type="button"
                                  title="Share PNL Card"
                                  aria-label={`Share ${lp.symbol} PNL Card`}
                                  onPointerEnter={() => void prefetchPnLCard(pnlUrl).catch(() => {})}
                                  onFocus={() => void prefetchPnLCard(pnlUrl).catch(() => {})}
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    setPnlModalTarget({
                                      imageUrl: pnlUrl,
                                      filename: `lightfun-${lp.symbol.toLowerCase()}-pnl.png`,
                                      label: `$${lp.symbol}`,
                                    });
                                  }}
                                  className="p-0.5 rounded-[3px] text-[#5c6273] opacity-65 hover:opacity-100 hover:text-[#53cbbd] transition-[color,opacity] cursor-pointer"
                                >
                                  <PnLShareIcon className="w-3 h-3" />
                                </button>
                              );
                            })()}
                          </div>
                        </td>
                        <td className="py-2 pl-2 pr-3.5 text-right" />
                      </tr>
                    );
                  })}
                  {openPositionsCount === 0 && (
                    <tr>
                      <td colSpan={7} className="py-7 text-center text-[#666a7c]">
                        No open positions yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            ) : bottomTab === "balances" ? (
              <table className="w-full min-w-[620px] text-left border-collapse">
                <thead>
                  <tr className="text-[10.5px] uppercase tracking-[0.06em] text-[#666a7c] border-b border-white/[0.05]">
                    <th className="py-2 pl-3 pr-2 font-normal">Asset</th>
                    <th className="py-2 px-2 font-normal">Balance</th>
                    <th className="py-2 px-2 font-normal">Value / Entry</th>
                    <th className="py-2 px-2 font-normal">PnL</th>
                    <th className="py-2 pl-2 pr-3.5 font-normal text-right">Action</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  <tr>
                    <td className="py-2.5 pl-3 pr-2 text-white font-semibold">
                      Lighter Core USDC
                    </td>
                    <td className="py-2.5 px-2 text-white">
                      <SplitPrice value={fmtPanelUsd(portfolio?.coreTradingUsdc ?? 0)} />
                    </td>
                    <td className="py-2.5 px-2 text-[#a9aec0]">
                      Margin {fmtPanelUsd(portfolio?.totalMarginUsd ?? 0)} · Spot{" "}
                      {fmtPanelUsd(portfolio?.totalSpotUsd ?? 0)}
                    </td>
                    <td className="py-2.5 px-2 text-[#666a7c]">—</td>
                    <td className="py-2.5 pl-2 pr-3.5 text-right">
                      <button
                        type="button"
                        onClick={onOpenBridge}
                        className="px-2.5 py-1 rounded-[3px] bg-[#45f3ff]/12 hover:bg-[#45f3ff]/22 text-[#45f3ff] border border-[#45f3ff]/30 text-[11px] cursor-pointer"
                      >
                        Deposit / Bridge
                      </button>
                    </td>
                  </tr>
                  <tr>
                    <td className="py-2.5 pl-3 pr-2 text-white font-semibold">
                      Lighter EVM USDC
                    </td>
                    <td className="py-2.5 px-2 text-[#c7cbd6]">
                      <SplitPrice value={fmtPanelUsd(portfolio?.evmTradingUsdc ?? 0)} />
                    </td>
                    <td className="py-2.5 px-2 text-[#7e8192]">Cross-realm bridge ready</td>
                    <td className="py-2.5 px-2 text-[#666a7c]">—</td>
                    <td className="py-2.5 pl-2 pr-3.5 text-right">
                      <button
                        type="button"
                        onClick={onOpenBridge}
                        className="px-2.5 py-1 rounded-[3px] bg-white/[0.05] hover:bg-white/[0.1] text-[#d5d8e2] border border-white/[0.1] text-[11px] cursor-pointer"
                      >
                        Transfer
                      </button>
                    </td>
                  </tr>
                  {liveSpotHoldings.map((pos) => {
                    const baseSym = pos.symbol.split("/")[0];
                    const isActiveRow = isSpot && pos.marketId === marketId;
                    return (
                      <tr
                        key={`SPOT-${pos.marketId}`}
                        onClick={() => onSelectMarket(pos.marketId, "SPOT")}
                        className={`cursor-pointer transition-colors ${
                          isActiveRow
                            ? "bg-white/[0.055] hover:bg-white/[0.075]"
                            : "hover:bg-white/[0.03]"
                        }`}
                      >
                        <td
                          className={`py-2 pl-3 pr-2 ${
                            isActiveRow ? "shadow-[inset_2px_0_0_rgba(255,255,255,0.55)]" : ""
                          }`}
                        >
                          <div className="flex items-center gap-2">
                            <MarketAvatar
                              symbol={pos.symbol}
                              kind="SPOT"
                              size={20}
                              priority
                            />
                            <span className="font-semibold text-white">{baseSym}</span>
                          </div>
                        </td>
                        <td className="py-2 px-2 text-white">
                          {fmtNum(pos.sizeBase, 4)} {baseSym}
                        </td>
                        <td className="py-2 px-2 text-[#c8cdd9]">
                          {fmtUsd(pos.notionalUsd, true)}
                          {pos.entryPrice > 0 && (
                            <>
                              {" · Entry "}
                              <SplitPrice value={fmtPosEntry(pos.entryPrice)} />
                            </>
                          )}
                        </td>
                        <td
                          className={`py-2 px-2 font-semibold ${
                            pos.totalPnlUsd >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                          }`}
                        >
                          <div className="inline-flex items-center gap-1.5">
                            <span>
                              {pos.totalPnlUsd > 0 ? "+" : ""}
                              {fmtPanelUsd(pos.totalPnlUsd)} ({fmtPctInt(pos.totalPnlPct)})
                            </span>
                            {walletAddress && (() => {
                              const pnlUrl = `/api/pnl-card/core?address=${encodeURIComponent(walletAddress)}&marketId=${pos.marketId}&kind=SPOT`;
                              return (
                                <button
                                  type="button"
                                  title="Share PNL Card"
                                  aria-label={`Share ${baseSym} Spot PNL Card`}
                                  onPointerEnter={() => void prefetchPnLCard(pnlUrl).catch(() => {})}
                                  onFocus={() => void prefetchPnLCard(pnlUrl).catch(() => {})}
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    const symClean = baseSym.toLowerCase();
                                    setPnlModalTarget({
                                      imageUrl: pnlUrl,
                                      filename: `lightfun-${symClean}-spot-pnl.png`,
                                      label: `${baseSym} SPOT`,
                                    });
                                  }}
                                  className="p-0.5 rounded-[3px] text-[#5c6273] opacity-65 hover:opacity-100 hover:text-[#53cbbd] transition-[color,opacity] cursor-pointer"
                                >
                                  <PnLShareIcon className="w-3 h-3" />
                                </button>
                              );
                            })()}
                          </div>
                        </td>
                        <td
                          className="py-2 pl-2 pr-3.5 text-right"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <button
                            type="button"
                            disabled={submitting}
                            onClick={() => handleClose(pos.marketId, "SPOT", 100)}
                            className="px-2.5 py-0.5 rounded-[3px] bg-[#ff6678]/16 hover:bg-[#ff6678]/28 text-[#ff6678] border border-[#ff6678]/35 cursor-pointer text-[11px] font-medium transition-colors"
                          >
                            Market Sell
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            ) : bottomTab === "openOrders" ? (
              <table className="w-full min-w-[640px] text-left border-collapse">
                <thead>
                  <tr className="text-[10.5px] uppercase tracking-[0.06em] text-[#666a7c] border-b border-white/[0.05]">
                    <th className="py-2 pl-3 pr-2 font-normal">Time</th>
                    <th className="py-2 px-2 font-normal">Market</th>
                    <th className="py-2 px-2 font-normal">Order</th>
                    <th className="py-2 px-2 font-normal">Trigger Price</th>
                    <th className="py-2 px-2 font-normal">Est. PnL</th>
                    <th className="py-2 px-2 font-normal">Tx</th>
                    <th className="py-2 pl-2 pr-3.5 font-normal text-right">Action</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {allOpenOrders.map((ord) => {
                    const isTp = ord.orderKind === "TP";
                    const txUrl = lighterExplorerTxUrl(ord.txHash);
                    const matchPos = livePerpPositions.find(
                      (p) => p.marketId === ord.marketId,
                    );
                    let estUsd: number | null = null;
                    let estPct: number | null = null;
                    if (matchPos && matchPos.entryPrice > 0 && ord.triggerPrice > 0) {
                      const diff =
                        matchPos.side === "SHORT"
                          ? matchPos.entryPrice - ord.triggerPrice
                          : ord.triggerPrice - matchPos.entryPrice;
                      estUsd = diff * Math.abs(matchPos.sizeBase);
                      estPct = matchPos.marginUsd > 0 ? (estUsd / matchPos.marginUsd) * 100 : 0;
                    }
                    return (
                      <tr
                        key={ord.id}
                        onClick={() => focusTpSlForPosition(ord.marketId, "PERP")}
                        className="hover:bg-white/[0.025] cursor-pointer transition-colors"
                      >
                        <td className="py-2 pl-3 pr-2 text-[#7e8192]">
                          {fmtAgo(ord.createdAt)}
                        </td>
                        <td className="py-2 px-2">
                          <div className="flex items-center gap-2">
                            <MarketAvatar symbol={ord.symbol} kind="PERP" size={18} />
                            <span className="text-white font-medium">{ord.symbol}</span>
                          </div>
                        </td>
                        <td className="py-2 px-2">
                          <span
                            className={`px-1.5 py-0.5 rounded-[2px] text-[10.5px] font-semibold border ${
                              isTp
                                ? "bg-[#38e8ff]/12 text-[#38e8ff] border-[#38e8ff]/28"
                                : "bg-[#ef4760]/12 text-[#ff6678] border-[#ef4760]/28"
                            }`}
                          >
                            {isTp ? "Take Profit" : "Stop Loss"}
                          </span>
                        </td>
                        <td className="py-2 px-2 text-white font-medium">
                          <SplitPrice value={fmtPosEntry(ord.triggerPrice)} />
                        </td>
                        <td
                          className={`py-2 px-2 font-semibold ${
                            estUsd === null
                              ? "text-[#666a7c]"
                              : estUsd >= 0
                                ? "text-[#38e8ff]"
                                : "text-[#ff6678]"
                          }`}
                        >
                          {estUsd !== null && estPct !== null
                            ? `${estUsd >= 0 ? "+" : ""}${fmtPanelUsd(estUsd)} (${fmtPctInt(estPct)})`
                            : "—"}
                        </td>
                        <td
                          className="py-2 px-2 whitespace-nowrap"
                          onClick={(e) => e.stopPropagation()}
                        >
                          {txUrl ? (
                            <a
                              href={txUrl}
                              target="_blank"
                              rel="noopener noreferrer"
                              aria-label="View transaction on Lighter Explorer"
                              title={`View on Lighter Explorer: ${ord.txHash}`}
                              className="inline-flex items-center justify-center align-middle text-[#7e8192] hover:text-white transition-colors"
                            >
                              <ExternalLink className="w-3.5 h-3.5 shrink-0" strokeWidth={1.85} />
                            </a>
                          ) : (
                            <span className="text-[#4c5064]">—</span>
                          )}
                        </td>
                        <td
                          className="py-2 pl-2 pr-3.5 text-right"
                          onClick={(e) => e.stopPropagation()}
                        >
                          <button
                            type="button"
                            disabled={tpSlBusy}
                            onClick={() => void handleCancelTpSl(ord.id, ord.orderKind)}
                            className="px-2.5 py-0.5 rounded-[3px] bg-[#ff6678]/14 hover:bg-[#ff6678]/26 text-[#ff6678] border border-[#ff6678]/32 cursor-pointer text-[11px] font-medium disabled:opacity-40 transition-colors"
                          >
                            Cancel
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                  {allOpenOrders.length === 0 && (
                    <tr>
                      <td colSpan={7} className="py-7 text-center text-[#666a7c]">
                        No open orders yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            ) : (
              <table className="w-full min-w-[580px] text-left border-collapse">
                <thead>
                  <tr className="text-[10.5px] uppercase tracking-[0.06em] text-[#666a7c] border-b border-white/[0.05]">
                    <th className="py-2 pl-3 pr-2 font-normal">Time</th>
                    <th className="py-2 px-2 font-normal">Market</th>
                    <th className="py-2 px-2 font-normal">Side</th>
                    <th className="py-2 px-2 font-normal">Price</th>
                    <th className="py-2 px-2 font-normal">Notional</th>
                    <th className="py-2 pl-2 pr-3.5 font-normal text-right">Tx</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {(portfolio?.recentOrders ?? []).map((ord) => {
                    const txUrl = lighterExplorerTxUrl(ord.txHash);
                    return (
                      <tr key={ord.id} className="hover:bg-white/[0.025]">
                        <td className="py-1.5 pl-3 pr-2 text-[#7e8192]">
                          {fmtAgo(ord.createdAt)}
                        </td>
                        <td className="py-1.5 px-2 text-white font-medium">{ord.symbol}</td>
                        <td
                          className={`py-1.5 px-2 font-semibold ${
                            ord.side === "SHORT" || ord.side === "SELL"
                              ? "text-[#ff6678]"
                              : "text-[#3cffb2]"
                          }`}
                        >
                          {ord.side}
                        </td>
                        <td className="py-1.5 px-2 text-[#d5d8e2]">
                          <SplitPrice value={fmtMarketPrice(ord.price)} />
                        </td>
                        <td className="py-1.5 px-2 text-[#d5d8e2]">
                          {fmtUsd(ord.notionalUsd, true)}
                        </td>
                        <td className="py-1.5 pl-2 pr-3.5 text-right whitespace-nowrap">
                          {txUrl ? (
                            <a
                              href={txUrl}
                              target="_blank"
                              rel="noopener noreferrer"
                              aria-label="View transaction on Lighter Explorer"
                              title={`View on Lighter Explorer: ${ord.txHash}`}
                              className="inline-flex items-center justify-center align-middle text-[#7e8192] hover:text-white transition-colors"
                            >
                              <ExternalLink className="w-3.5 h-3.5 shrink-0" strokeWidth={1.85} />
                            </a>
                          ) : (
                            <span className="text-[#4c5064]">—</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                  {(portfolio?.recentOrders.length ?? 0) === 0 && (
                    <tr>
                      <td colSpan={6} className="py-7 text-center text-[#666a7c]">
                        No trades yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>

      {/* RIGHT EXECUTION RAIL (Chainzy CoreRightPanel × LightFun obsidian terminal) */}
      <aside className="w-full lg:w-[320px] xl:w-[340px] shrink-0 border-t lg:border-t-0 lg:border-l border-white/[0.07] bg-[#090a10] flex flex-col min-h-0 overflow-hidden">
        <div className="flex-1 min-h-0 overflow-y-auto p-3.5 flex flex-col gap-3">
          {/* Top 3-Button Perps Config Bar: Leverage | Cross/Isolated | Unified/Standard */}
          {!isSpot && (
            <div className="grid grid-cols-3 gap-1.5">
              <button
                type="button"
                onClick={() => setLevModalOpen(true)}
                title="Set Leverage"
                className="h-8 rounded-[4px] bg-[#13151f] hover:bg-[#1a1d2b] border border-white/[0.09] hover:border-white/[0.18] font-mono text-[12px] font-semibold text-[#eceef5] tabular-nums transition-[background-color,border-color,transform] active:scale-[0.97] cursor-pointer"
              >
                {leverage}x
              </button>
              <button
                type="button"
                onClick={() => setMarginModalOpen(true)}
                title="Margin Mode"
                className="h-8 rounded-[4px] bg-[#13151f] hover:bg-[#1a1d2b] border border-white/[0.09] hover:border-white/[0.18] font-mono text-[12px] font-semibold text-[#eceef5] transition-[background-color,border-color,transform] active:scale-[0.97] cursor-pointer"
              >
                {marginMode === "ISOLATED" ? "Isolated" : "Cross"}
              </button>
              <button
                type="button"
                onClick={() => setAccountModeModalOpen(true)}
                title="Account Mode"
                className="h-8 rounded-[4px] bg-[#13151f] hover:bg-[#1a1d2b] border border-white/[0.09] hover:border-white/[0.18] font-mono text-[12px] font-semibold text-[#eceef5] transition-[background-color,border-color,transform] active:scale-[0.97] cursor-pointer"
              >
                {accountMode === "STANDARD" ? "Standard" : "Unified"}
              </button>
            </div>
          )}

          {/* Order Type Switcher: Market / Limit */}
          <div className="flex items-center justify-between border-b border-white/[0.07] pb-2">
            <div className="flex items-center gap-3.5 font-mono text-[12px]">
              {(["MARKET", "LIMIT"] as const).map((t) => (
                <button
                  key={t}
                  type="button"
                  onClick={() => setOrderType(t)}
                  className={`relative pb-1 cursor-pointer transition-colors ${
                    orderType === t
                      ? "text-white font-semibold"
                      : "text-[#7e8192] hover:text-white"
                  }`}
                >
                  {t === "MARKET" ? "Market" : "Limit"}
                  {orderType === t && (
                    <span className="absolute left-0 right-0 -bottom-[9px] h-[2px] bg-[#45f3ff]" />
                  )}
                </button>
              ))}
            </div>
            <span className="font-mono text-[10.5px] px-1.5 py-0.5 rounded-[3px] bg-[#3cffb2]/10 text-[#3cffb2] border border-[#3cffb2]/25">
              0% FEE
            </span>
          </div>

          {/* Side Segmented Toggle */}
          <div className="grid grid-cols-2 gap-1.5 bg-[#06060c] p-1 rounded-[4px] border border-white/[0.07]">
            <button
              type="button"
              onClick={() => {
                setSide(isSpot ? "BUY" : "LONG");
                setAmountPct(0);
              }}
              className={`h-9 rounded-[3px] font-mono text-[12.5px] font-bold cursor-pointer transition-[background-color,color,transform] active:scale-[0.97] ${
                side === "LONG" || side === "BUY"
                  ? "bg-[#3cffb2] text-[#05060b]"
                  : "text-[#8a8f9e] hover:text-white"
              }`}
            >
              {isSpot ? "Buy" : "Long"}
            </button>
            <button
              type="button"
              onClick={() => {
                setSide(isSpot ? "SELL" : "SHORT");
                setAmountPct(0);
              }}
              className={`h-9 rounded-[3px] font-mono text-[12.5px] font-bold cursor-pointer transition-[background-color,color,transform] active:scale-[0.97] ${
                side === "SHORT" || side === "SELL"
                  ? "bg-[#f04760] text-white"
                  : "text-[#8a8f9e] hover:text-white"
              }`}
            >
              {isSpot ? "Sell" : "Short"}
            </button>
          </div>

          {/* Limit Price Input */}
          {orderType === "LIMIT" && (
            <div className="space-y-1">
              <div className="flex items-center justify-between text-[11px] font-mono text-[#7e8192]">
                <span>Limit Price (USDC)</span>
                {livePrice > 0 && (
                  <button
                    type="button"
                    onClick={() => setLimitPrice(String(livePrice))}
                    className="text-[#45f3ff] hover:underline cursor-pointer"
                  >
                    Mid
                  </button>
                )}
              </div>
              <input
                type="number"
                step="any"
                value={limitPrice}
                onChange={(e) => setLimitPrice(e.target.value)}
                placeholder={livePrice > 0 ? String(livePrice) : "0.00"}
                className="w-full h-9 px-3 rounded-[4px] bg-[#06060c] border border-white/[0.1] focus:border-[#45f3ff]/55 outline-none font-mono text-[13px] text-white tabular-nums"
              />
            </div>
          )}

          {/* Amount / Margin Input + Left Futuristic Tick-Bar % Scrubber */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between text-[11px] font-mono text-[#7e8192]">
              <div className="flex items-center gap-1.5">
                <span>
                  {isSpotSell
                    ? `Amount (${baseSymbol})`
                    : isSpot
                      ? "Amount (USDC)"
                      : "Margin (USDC)"}
                </span>
                {amountPct > 0 && (
                  <span className="tabular-nums font-semibold text-[#e6e9f2]">
                    {amountPct}%
                  </span>
                )}
              </div>
              <button
                type="button"
                onClick={() => {
                  if (maxOrderAsset > 0) handleAmountPercentChange(100);
                }}
                className="tabular-nums hover:text-white transition-colors cursor-pointer"
                title="Use 100% of available balance"
              >
                Avail:{" "}
                <strong className="text-white">
                  {isSpotSell && activePosition ? (
                    `${fmtNum(activePosition.sizeBase, 4)} ${baseSymbol}`
                  ) : (
                    <SplitPrice value={fmtPanelUsd(availableUsdc)} />
                  )}
                </strong>
              </button>
            </div>

            <AmountScrubInput
              value={amountInput}
              onValueChange={handleAmountTextChange}
              percent={amountPct}
              onPercentChange={handleAmountPercentChange}
              unit={isSpotSell ? baseSymbol : "USDC"}
              tone={side === "SHORT" || side === "SELL" ? "sell" : "buy"}
            />
          </div>

          {/* Order Summary Card */}
          <div className="p-2.5 rounded-[4px] bg-[#06060c] border border-white/[0.07] font-mono text-[11.5px] space-y-1.5 text-[#8a8f9e] tabular-nums">
            <div className="flex justify-between">
              <span>{orderType === "LIMIT" ? "Limit Price" : "Est. Price"}</span>
              <span className="text-white font-medium">
                <SplitPrice value={fmtMarketPrice(execPx, priceDecimals)} />
              </span>
            </div>
            <div className="flex justify-between">
              <span>Order Size</span>
              <span className="text-white">
                {fmtNum(estSizeBase, 4)} {baseSymbol} ({fmtUsd(estNotional, true)})
              </span>
            </div>
            {!isSpot && estLiqPrice > 0 && (
              <div className="flex justify-between">
                <span>Est. Liq. Price</span>
                <span className="text-[#ff6678]">
                  <SplitPrice value={fmtMarketPrice(estLiqPrice, priceDecimals)} />
                </span>
              </div>
            )}
            <div className="flex justify-between">
              <span>Lighter Core Fee</span>
              <span className="text-[#3cffb2]">0.00%</span>
            </div>
          </div>

          {belowMinOrder && (
            <div className="px-2.5 py-1.5 rounded-[4px] bg-[#f5c95c]/10 border border-[#f5c95c]/25 font-mono text-[11px] text-[#f5c95c] tabular-nums">
              Min order {fmtUsd(minOrderNotional)}
              {!isSpot && leverage >= 1
                ? ` (at ${leverage}x, margin ≥ ${fmtUsd(minOrderNotional / leverage)})`
                : ""}
            </div>
          )}

          {/* Primary Machined Execution CTA */}
          <button
            type="button"
            disabled={submitting || enablingTrading}
            onClick={() => {
              if (!walletAddress) {
                onConnectWallet();
              } else if (needsEnableTrading && onEnableTrading) {
                onEnableTrading();
              } else {
                void handleSubmitOrder();
              }
            }}
            className={`trade-cta-btn h-11 rounded-[4px] font-mono text-[13px] font-bold cursor-pointer disabled:opacity-50 ${
              !walletAddress || needsEnableTrading
                ? "trade-cta-connect"
                : side === "SHORT" || side === "SELL"
                  ? "trade-cta-sell"
                  : "trade-cta-buy"
            }`}
          >
            <span className="relative z-10">
              {!walletAddress
                ? "Connect Wallet"
                : needsEnableTrading
                  ? enablingTrading
                    ? "Enabling Trading..."
                    : "Enable Trading"
                  : submitting
                    ? "Executing..."
                    : orderType === "LIMIT"
                      ? `LIMIT ${side} ${displayName}`
                      : `${side} ${displayName}`}
            </span>
          </button>

          {/* Inline Live-Preview TP / SL Dock right under LONG/SHORT (chart stays 100% visible!) */}
          {!isSpot && activePosition && (
            <div className="rounded-[4px] bg-[#06060c] border border-white/[0.09] overflow-hidden font-mono tabular-nums">
              <button
                type="button"
                onClick={() => setTpSlOpen((prev) => !prev)}
                className="w-full px-2.5 py-2 flex items-center justify-between gap-2 hover:bg-white/[0.03] transition-colors cursor-pointer"
              >
                <div className="flex items-center gap-1.5 min-w-0">
                  <span className="text-[11.5px] font-semibold text-white">TP / SL</span>
                  <span className="text-[10.5px] text-[#6d7184] truncate">
                    {activePosition.side} {activePosition.leverage}x
                  </span>
                </div>
                <div className="flex items-center gap-1.5 shrink-0">
                  {activeTpOrder && (
                    <span className="text-[10px] px-1.5 py-0.5 rounded-[2px] bg-[#38e8ff]/12 text-[#38e8ff]">
                      TP <SplitPrice value={fmtPosEntry(activeTpOrder.triggerPrice)} />
                    </span>
                  )}
                  {activeSlOrder && (
                    <span className="text-[10px] px-1.5 py-0.5 rounded-[2px] bg-[#ff6678]/12 text-[#ff6678]">
                      SL <SplitPrice value={fmtPosEntry(activeSlOrder.triggerPrice)} />
                    </span>
                  )}
                  {!activeTpOrder && !activeSlOrder && !tpSlOpen && (
                    <span className="text-[10.5px] text-[#7e8192]">Add</span>
                  )}
                  {tpSlOpen ? (
                    <ChevronUp className="w-3.5 h-3.5 text-[#7e8192]" />
                  ) : (
                    <ChevronDown className="w-3.5 h-3.5 text-[#7e8192]" />
                  )}
                </div>
              </button>

              {tpSlOpen && (
                <div className="px-2.5 pb-2.5 pt-2 border-t border-white/[0.06] space-y-2.5">
                  {/* Active On-Chain TP / SL Pills with 1-click cancel */}
                  {activeTpSlOrders.length > 0 && (
                    <div className="flex flex-wrap gap-1.5">
                      {activeTpSlOrders.map((ord) => {
                        const isTp = ord.orderKind === "TP";
                        return (
                          <div
                            key={ord.id}
                            className={`inline-flex items-center gap-1.5 pl-2 pr-1 py-0.5 rounded-[3px] text-[10.5px] border ${
                              isTp
                                ? "bg-[#38e8ff]/10 border-[#38e8ff]/28 text-[#38e8ff]"
                                : "bg-[#ef4760]/10 border-[#ef4760]/28 text-[#ff6678]"
                            }`}
                          >
                            <span className="font-semibold">{ord.orderKind}</span>
                            <span className="text-white">
                              <SplitPrice value={fmtPosEntry(ord.triggerPrice)} />
                            </span>
                            <button
                              type="button"
                              disabled={tpSlBusy}
                              onClick={() => void handleCancelTpSl(ord.id, ord.orderKind)}
                              title={`Cancel ${ord.orderKind}`}
                              className="w-4 h-4 rounded-[2px] inline-flex items-center justify-center hover:bg-white/10 text-current cursor-pointer disabled:opacity-40"
                            >
                              <X className="w-2.5 h-2.5" />
                            </button>
                          </div>
                        );
                      })}
                    </div>
                  )}

                  {/* Take Profit Input + Instant ROE Presets (live preview line on chart!) */}
                  <div className="space-y-1">
                    <div className="flex items-center justify-between text-[10.5px]">
                      <span className="text-[#8a8f9e]">Take Profit</span>
                      {tpDraftProj && (
                        <span className="text-[#38e8ff] font-semibold">
                          {tpDraftProj.usd >= 0 ? "+" : ""}
                          {fmtPanelUsd(tpDraftProj.usd)} ({fmtPctInt(tpDraftProj.pct)})
                        </span>
                      )}
                    </div>
                    <div className="relative flex items-center">
                      <input
                        ref={tpInputRef}
                        type="number"
                        step="any"
                        value={tpInput}
                        onChange={(e) => setTpInput(e.target.value)}
                        placeholder={
                          activeTpOrder
                            ? String(activeTpOrder.triggerPrice)
                            : "TP price (USDC)"
                        }
                        className="w-full h-8 pl-2.5 pr-7 rounded-[3px] bg-[#0b0c14] border border-white/[0.1] focus:border-[#38e8ff]/55 outline-none text-[12px] text-white"
                      />
                      {tpInput && (
                        <button
                          type="button"
                          onClick={() => setTpInput("")}
                          aria-label="Clear TP"
                          className="absolute right-1.5 text-[#6d7184] hover:text-white cursor-pointer"
                        >
                          <X className="w-3 h-3" />
                        </button>
                      )}
                    </div>
                    <div className="grid grid-cols-4 gap-1">
                      {[10, 25, 50, 100].map((roe) => (
                        <button
                          key={roe}
                          type="button"
                          onClick={() => applyTpSlRoePreset("TP", roe)}
                          className="h-5 rounded-[2px] bg-[#38e8ff]/[0.08] hover:bg-[#38e8ff]/[0.18] text-[#38e8ff] text-[10px] font-medium transition-colors cursor-pointer"
                        >
                          +{roe}%
                        </button>
                      ))}
                    </div>
                  </div>

                  {/* Stop Loss Input + Instant ROE Presets (live preview line on chart!) */}
                  <div className="space-y-1">
                    <div className="flex items-center justify-between text-[10.5px]">
                      <span className="text-[#8a8f9e]">Stop Loss</span>
                      {slDraftProj && (
                        <span className="text-[#ff6678] font-semibold">
                          {slDraftProj.usd >= 0 ? "+" : ""}
                          {fmtPanelUsd(slDraftProj.usd)} ({fmtPctInt(slDraftProj.pct)})
                        </span>
                      )}
                    </div>
                    <div className="relative flex items-center">
                      <input
                        type="number"
                        step="any"
                        value={slInput}
                        onChange={(e) => setSlInput(e.target.value)}
                        placeholder={
                          activeSlOrder
                            ? String(activeSlOrder.triggerPrice)
                            : "SL price (USDC)"
                        }
                        className="w-full h-8 pl-2.5 pr-7 rounded-[3px] bg-[#0b0c14] border border-white/[0.1] focus:border-[#ff6678]/55 outline-none text-[12px] text-white"
                      />
                      {slInput && (
                        <button
                          type="button"
                          onClick={() => setSlInput("")}
                          aria-label="Clear SL"
                          className="absolute right-1.5 text-[#6d7184] hover:text-white cursor-pointer"
                        >
                          <X className="w-3 h-3" />
                        </button>
                      )}
                    </div>
                    <div className="grid grid-cols-4 gap-1">
                      {[5, 10, 25, 50].map((roe) => (
                        <button
                          key={roe}
                          type="button"
                          onClick={() => applyTpSlRoePreset("SL", roe)}
                          className="h-5 rounded-[2px] bg-[#ff6678]/[0.07] hover:bg-[#ff6678]/[0.16] text-[#ff6678] text-[10px] font-medium transition-colors cursor-pointer"
                        >
                          -{roe}%
                        </button>
                      ))}
                    </div>
                  </div>

                  <button
                    type="button"
                    disabled={tpSlBusy || (tpDraftNum <= 0 && slDraftNum <= 0)}
                    onClick={() => void handleSubmitTpSl()}
                    className="w-full h-8 rounded-[3px] bg-[#f4f5f8] hover:bg-white text-[#06060c] text-[11.5px] font-bold transition-[background-color,transform] active:scale-[0.98] disabled:opacity-35 cursor-pointer"
                  >
                    {tpSlBusy
                      ? "Applying..."
                      : tpDraftNum > 0 && slDraftNum > 0
                        ? "Set TP / SL"
                        : tpDraftNum > 0
                          ? "Set Take Profit"
                          : slDraftNum > 0
                            ? "Set Stop Loss"
                            : "Set TP / SL"}
                  </button>
                </div>
              )}
            </div>
          )}
        </div>

        {/* Pinned Bottom Account Funds Summary (Chainzy TradeFundsSummaryRows style) */}
        <div className="shrink-0 border-t border-white/[0.07] bg-[#07080e] px-3.5 py-3 space-y-2.5 font-mono text-[11.5px] tabular-nums">
          <div className="space-y-1.5">
            <div className="flex items-center justify-between text-[#8a8f9e]">
              <span>Core Available</span>
              <span className="text-white font-semibold">
                <SplitPrice value={fmtPanelUsd(availableUsdc)} />
              </span>
            </div>
            <div className="flex items-center justify-between text-[#8a8f9e]">
              <span>Margin Used</span>
              <span className="text-[#d5d8e2]">
                {fmtPanelUsd(portfolio?.totalMarginUsd ?? 0)}
              </span>
            </div>
            <div className="flex items-center justify-between text-[#8a8f9e]">
              <span>PnL</span>
              <span
                className={
                  totalLivePnl > 0
                    ? "text-[#3cffb2] font-semibold"
                    : totalLivePnl < 0
                      ? "text-[#ff6678] font-semibold"
                      : "text-[#8a8f9e]"
                }
              >
                {totalLivePnl > 0 ? "+" : ""}
                {fmtPanelUsd(totalLivePnl)}
              </span>
            </div>
          </div>

          <button
            type="button"
            onClick={onOpenBridge}
            className="w-full h-8 rounded-[4px] bg-white/[0.06] hover:bg-white/[0.11] border border-white/[0.1] text-[12px] font-medium text-white active:scale-[0.98] transition-[background-color,transform] cursor-pointer"
          >
            Deposit / Bridge USDC
          </button>
        </div>
      </aside>

      {!isSpot && (
        <>
          <LeverageModal
            open={levModalOpen}
            symbol={displayName}
            currentLeverage={leverage}
            maxLeverage={maxLev}
            busy={settingsBusy}
            onClose={() => setLevModalOpen(false)}
            onConfirm={(lv) => void handleConfirmLeverage(lv)}
          />
          <MarginModeModal
            open={marginModalOpen}
            symbol={displayName}
            currentMode={marginMode}
            busy={settingsBusy}
            onClose={() => setMarginModalOpen(false)}
            onConfirm={(mm) => void handleConfirmMarginMode(mm)}
          />
          <AccountModeModal
            open={accountModeModalOpen}
            currentMode={accountMode}
            busy={settingsBusy}
            onClose={() => setAccountModeModalOpen(false)}
            onConfirm={(am) => void handleConfirmAccountMode(am)}
          />
        </>
      )}
      <PnLCardModal target={pnlModalTarget} onClose={() => setPnlModalTarget(null)} />
    </div>
  );
};
