import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { LighterPerpMarket, LighterSpotMarket } from "@lighter-pad/shared";
import {
  CandlestickSeries,
  ColorType,
  CrosshairMode,
  HistogramSeries,
  createChart,
  type CandlestickData,
  type IChartApi,
  type ISeriesApi,
  type UTCTimestamp,
} from "lightweight-charts";
import { Check, ChevronLeft, ChevronRight, Copy, ExternalLink } from "lucide-react";
import {
  api,
  type EvmIndexedCandle,
  type EvmIndexedHolder,
  type EvmIndexedPool,
  type EvmIndexedToken,
  type EvmIndexedTrade,
  type EvmIndexedTrader,
  type EvmPublicConfig,
  type HealthResponse,
} from "../lib/api";
import {
  executeEvmBuy,
  executeEvmSell,
  fmtEthCompact,
  formatUnits,
  parseUnits,
  quoteRouterExactIn,
  readEvmWalletBalances,
  resolveBuyPairsPath,
} from "../lib/evmTrade";
import { fmtAgo, fmtChange24h, fmtMarketPrice, fmtNum, fmtUsd, shortTraderAddr } from "../lib/format";
import { topicStream } from "../lib/stream";
import { AmountScrubInput, formatScrubAmount } from "./AmountScrubInput";
import { HeaderOledWave } from "./HeaderOledWave";
import { MarketAvatar } from "./MarketAvatar";
import { SplitPrice } from "./SplitPrice";
import type { ToastKind } from "./ToastStack";
import { TradeMarketsPanel, type TradeSelectorTab } from "./TradeMarketsPanel";

type EvmTF = "1m" | "5m" | "15m" | "1h" | "4h" | "1d";
type ChartMetric = "mcap" | "price";
type BottomTab = "trades" | "holders" | "traders" | "pools";

const EVM_TFS: EvmTF[] = ["1m", "5m", "15m", "1h", "4h", "1d"];

const TF_MS: Record<EvmTF, number> = {
  "1m": 60_000,
  "5m": 300_000,
  "15m": 900_000,
  "1h": 3_600_000,
  "4h": 14_400_000,
  "1d": 86_400_000,
};

interface OhlcPoint {
  time: UTCTimestamp;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
}

interface EvmTokenTerminalProps {
  tokenAddress: string;
  perps: LighterPerpMarket[];
  spots: LighterSpotMarket[];
  walletAddress: string | null;
  onSelectCoreMarket: (marketId: number, kind: "PERP" | "SPOT") => void;
  onSelectEvmToken: (address: string) => void;
  onConnectWallet: () => void;
  onToast: (text: string, kind?: ToastKind) => void;
}

function fmtSignedUsd(n: number): string {
  if (!Number.isFinite(n) || Math.abs(n) < 0.005) return "$0.00";
  const sign = n > 0 ? "+" : "-";
  return `${sign}${fmtUsd(Math.abs(n), Math.abs(n) >= 1000)}`;
}

function fmtCompactPrice(n: number | null | undefined): string {
  if (typeof n !== "number" || !Number.isFinite(n) || n <= 0) return "—";
  return fmtMarketPrice(n);
}

/**
 * Formats Total Supply cleanly without decimal dots (e.g. 1,000,000,000,000 -> "1T",
 * 1,000,000,000 -> "1B", 100,000,000 -> "100M", 50,000 -> "50K").
 */
function fmtWholeSupply(n: number | null | undefined): string {
  if (typeof n !== "number" || !Number.isFinite(n) || n <= 0) return "—";
  if (n >= 999_500_000_000) return `${Math.round(n / 1e12).toLocaleString("en-US")}T`;
  if (n >= 999_500_000) return `${Math.round(n / 1e9).toLocaleString("en-US")}B`;
  if (n >= 999_500) return `${Math.round(n / 1e6).toLocaleString("en-US")}M`;
  if (n >= 10_000) return `${Math.round(n / 1e3).toLocaleString("en-US")}K`;
  if (n < 1) return "<1";
  return Math.round(n).toLocaleString("en-US");
}

function fmtConcentrationPct(pct: number | null | undefined): string {
  if (typeof pct !== "number" || !Number.isFinite(pct)) return "—";
  const rounded = Math.round(pct * 10) / 10;
  return Number.isInteger(rounded) ? `${rounded}%` : `${rounded.toFixed(1)}%`;
}

function formatMcapAxis(val: number): string {
  if (!Number.isFinite(val) || val <= 0) return "";
  if (val >= 1e9) return `$${(val / 1e9).toFixed(2)}B`;
  if (val >= 1e6) return `$${(val / 1e6).toFixed(2)}M`;
  if (val >= 1e3) return `$${(val / 1e3).toFixed(1)}K`;
  return `$${val.toFixed(0)}`;
}

function formatPriceAxis(val: number): string {
  if (!Number.isFinite(val) || val <= 0) return "";
  return fmtMarketPrice(val);
}

/**
 * Builds continuous OHLC candlesticks (open = previous close, clamped high/low)
 * so DEX swap charts have crisp, connected bodies and wicks just like Perp/Spot charts.
 */
function buildContinuousEvmCandles(
  raw: EvmIndexedCandle[],
  scale: number,
  livePrice?: number | null,
): OhlcPoint[] {
  if (raw.length === 0) return [];
  const sorted = [...raw]
    .filter((c) => Number.isFinite(c.t) && c.t > 0 && Number.isFinite(c.c) && c.c > 0)
    .sort((a, b) => a.t - b.t);
  if (sorted.length === 0) return [];

  const mult = scale > 0 ? scale : 1;
  const out: OhlcPoint[] = [];
  let prevClose = 0;

  for (let i = 0; i < sorted.length; i++) {
    const c = sorted[i];
    const rawOpen = (c.o > 0 ? c.o : c.c) * mult;
    const rawClose = c.c * mult;
    const rawHigh = (c.h > 0 ? c.h : Math.max(c.o, c.c)) * mult;
    const rawLow = (c.l > 0 ? c.l : Math.min(c.o, c.c)) * mult;

    const open = prevClose > 0 ? prevClose : rawOpen;
    const close = rawClose;
    const high = Math.max(open, close, rawHigh);
    const low = Math.min(open, close, rawLow);

    out.push({
      time: Math.floor(c.t / 1000) as UTCTimestamp,
      open,
      high,
      low,
      close,
      volume: Math.max(0, c.v),
    });
    prevClose = close;
  }

  // Anchor the latest candle close to live spot price when close enough in time
  if (typeof livePrice === "number" && livePrice > 0 && out.length > 0) {
    const scaledLive = livePrice * mult;
    const last = out[out.length - 1];
    last.close = scaledLive;
    last.high = Math.max(last.high, scaledLive);
    last.low = Math.min(last.low, scaledLive);
  }

  return out;
}

export const EvmTokenTerminal: React.FC<EvmTokenTerminalProps> = ({
  tokenAddress,
  perps,
  spots,
  walletAddress,
  onSelectCoreMarket,
  onSelectEvmToken,
  onConnectWallet,
  onToast,
}) => {
  const [marketsDockOpen, setMarketsDockOpen] = useState(true);
  const [dockTab, setDockTab] = useState<TradeSelectorTab>("EVM");
  const [favorites, setFavorites] = useState<Set<string>>(() => {
    try {
      const saved = localStorage.getItem("lighterpad_fav_markets");
      return new Set(saved ? (JSON.parse(saved) as string[]) : []);
    } catch {
      return new Set();
    }
  });

  const [token, setToken] = useState<EvmIndexedToken | null>(null);
  const [pools, setPools] = useState<EvmIndexedPool[]>([]);
  const [trades, setTrades] = useState<EvmIndexedTrade[]>([]);
  const [holders, setHolders] = useState<EvmIndexedHolder[]>([]);
  const [traders, setTraders] = useState<EvmIndexedTrader[]>([]);
  const [candles, setCandles] = useState<EvmIndexedCandle[]>([]);
  const [devnetInfo, setDevnetInfo] = useState<HealthResponse["evm"] | null>(null);
  const [evmCfg, setEvmCfg] = useState<EvmPublicConfig | null>(null);
  const [wethPools, setWethPools] = useState<EvmIndexedPool[]>([]);

  const [tf, setTf] = useState<EvmTF>("15m");
  const [chartMetric, setChartMetric] = useState<ChartMetric>("mcap");
  const [hoverCandle, setHoverCandle] = useState<OhlcPoint | null>(null);
  const [bottomTab, setBottomTab] = useState<BottomTab>("trades");
  const [traderSort, setTraderSort] = useState<"pnl" | "volume">("pnl");
  const [loading, setLoading] = useState(true);
  const [copied, setCopied] = useState(false);

  // Right trading panel state (native ETH default + silent automatic WETH support)
  const [tradeSide, setTradeSide] = useState<"BUY" | "SELL">("BUY");
  const [amountInput, setAmountInput] = useState("0.01");
  const [amountPct, setAmountPct] = useState(0);
  const [nativeEthWei, setNativeEthWei] = useState<bigint>(0n);
  const [wethWei, setWethWei] = useState<bigint>(0n);
  const [onChainTokenWei, setOnChainTokenWei] = useState<bigint>(0n);
  const [quotedOut, setQuotedOut] = useState<number>(0);
  const [swapBusy, setSwapBusy] = useState(false);
  const [swapStatus, setSwapStatus] = useState<string>("");

  const chartBoxRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const candleBySecRef = useRef<Map<number, OhlcPoint>>(new Map());
  const rawCandlesRef = useRef<EvmIndexedCandle[]>([]);
  const loadingOlderRef = useRef(false);
  const hasMoreHistoryRef = useRef(true);
  const candleSourceRef = useRef<"evm" | "core">("evm");
  const activeSeriesKeyRef = useRef("");
  const lastChartContextRef = useRef<{
    key: string;
    metric: ChartMetric;
    count: number;
    firstTime: number;
  } | null>(null);

  // Match bridged EVM assets (e.g. WETH -> ETH, LIT -> LIT) to a live Lighter Core market as full-history fallback
  // whenever the devnet token itself has zero DEX swap candles yet.
  const matchedCorePerp = useMemo(() => {
    const sym = (token?.symbol ?? "").trim().toUpperCase();
    if (!sym) return null;
    const alias =
      sym === "WETH"
        ? "ETH"
        : sym === "WBTC"
          ? "BTC"
          : sym === "WSOL"
            ? "SOL"
            : sym;
    return perps.find((p) => p.symbol.toUpperCase() === alias) ?? null;
  }, [token?.symbol, perps]);

  const handleToggleFavorite = useCallback((key: string) => {
    setFavorites((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      try {
        localStorage.setItem("lighterpad_fav_markets", JSON.stringify(Array.from(next)));
      } catch {
        // ignore
      }
      return next;
    });
  }, []);

  const loadTokenData = useCallback(async () => {
    setLoading(true);
    try {
      const [detail, trRes, hRes, tRes, info, cfg] = await Promise.all([
        api.evmTokenDetail(tokenAddress),
        api.evmTokenTrades(tokenAddress, 120).catch(() => ({ items: [] })),
        api.evmTokenHolders(tokenAddress, 60).catch(() => ({ items: [] })),
        api.evmTokenTraders(tokenAddress, traderSort, 60).catch(() => ({ items: [] })),
        api.devnetInfo().catch(() => null),
        api.evmConfig().catch(() => null),
      ]);
      setToken(detail.token);
      setPools(detail.pools ?? []);
      setTrades(trRes.items ?? []);
      setHolders(hRes.items ?? []);
      setTraders(tRes.items ?? []);
      if (info) setDevnetInfo(info);
      if (cfg) {
        setEvmCfg(cfg);
        if (cfg.wethAddress && cfg.wethAddress.toLowerCase() !== tokenAddress.toLowerCase()) {
          api
            .evmTokenDetail(cfg.wethAddress)
            .then((w) => setWethPools(w.pools ?? []))
            .catch(() => {});
        }
      }
    } catch {
      // keep previous state if transient error
    } finally {
      setLoading(false);
    }
  }, [tokenAddress, traderSort]);

  useEffect(() => {
    void loadTokenData();
  }, [loadTokenData]);

  const refreshWalletBalances = useCallback(async () => {
    if (!walletAddress) {
      setNativeEthWei(0n);
      setWethWei(0n);
      setOnChainTokenWei(0n);
      return;
    }
    const rpc = evmCfg?.rpcUrl || devnetInfo?.rpcUrl || "https://evm-rpc.devnet.lighterevm.axiom.xyz";
    const wethAddr = evmCfg?.wethAddress || "0x660000000000000000000000000000000000000c";
    try {
      const res = await readEvmWalletBalances(
        rpc,
        walletAddress,
        wethAddr,
        tokenAddress,
        token?.decimals ?? 18,
      );
      setNativeEthWei(res.nativeEthWei);
      setWethWei(res.wethWei);
      setOnChainTokenWei(res.tokenWei);
    } catch {
      // keep previous balances on transient network error
    }
  }, [walletAddress, evmCfg?.rpcUrl, evmCfg?.wethAddress, devnetInfo?.rpcUrl, tokenAddress, token?.decimals]);

  useEffect(() => {
    void refreshWalletBalances();
  }, [refreshWalletBalances]);

  useEffect(() => {
    setAmountPct(0);
    setQuotedOut(0);
  }, [tokenAddress]);

  useEffect(() => {
    let alive = true;
    const reqKey = `${tokenAddress.toLowerCase()}:${tf}:${matchedCorePerp?.marketId ?? "none"}`;
    activeSeriesKeyRef.current = reqKey;
    loadingOlderRef.current = false;
    hasMoreHistoryRef.current = true;
    candleSourceRef.current = "evm";

    api
      .evmTokenCandles(tokenAddress, tf, 500)
      .then(async (res) => {
        if (!alive || activeSeriesKeyRef.current !== reqKey) return;
        const evmItems = res.items ?? [];
        if (evmItems.length > 0) {
          candleSourceRef.current = "evm";
          hasMoreHistoryRef.current = evmItems.length >= 500;
          rawCandlesRef.current = evmItems;
          setCandles(evmItems);
          return;
        }
        // Fallback for bridged EVM assets with 0 devnet swaps yet (e.g. WETH -> ETH, LIT -> LIT)
        if (matchedCorePerp) {
          const coreRows = await api.marketCandles(matchedCorePerp.marketId, tf, 500).catch(() => []);
          if (!alive || activeSeriesKeyRef.current !== reqKey) return;
          const mapped: EvmIndexedCandle[] = coreRows.map((c) => ({
            t: c.t,
            o: c.o,
            h: c.h,
            l: c.l,
            c: c.c,
            v: c.V > 0 ? c.V : c.v * c.c,
            n: 1,
          }));
          candleSourceRef.current = "core";
          hasMoreHistoryRef.current = mapped.length > 0;
          rawCandlesRef.current = mapped;
          setCandles(mapped);
          return;
        }
        hasMoreHistoryRef.current = false;
        rawCandlesRef.current = [];
        setCandles([]);
      })
      .catch(() => {
        if (alive && activeSeriesKeyRef.current === reqKey) {
          hasMoreHistoryRef.current = false;
          rawCandlesRef.current = [];
          setCandles([]);
        }
      });
    return () => {
      alive = false;
    };
  }, [tokenAddress, tf, matchedCorePerp?.marketId]);

  const loadOlderEvmHistory = useCallback(async () => {
    if (loadingOlderRef.current || !hasMoreHistoryRef.current) return;
    const cur = rawCandlesRef.current;
    if (cur.length === 0) return;
    const earliestMs = cur[0]?.t ?? 0;
    if (earliestMs <= 0) return;
    const reqKey = activeSeriesKeyRef.current;
    loadingOlderRef.current = true;

    try {
      let olderItems: EvmIndexedCandle[] = [];
      if (candleSourceRef.current === "core" && matchedCorePerp) {
        const coreRows = await api.marketCandles(matchedCorePerp.marketId, tf, 500, earliestMs);
        olderItems = coreRows.map((c) => ({
          t: c.t,
          o: c.o,
          h: c.h,
          l: c.l,
          c: c.c,
          v: c.V > 0 ? c.V : c.v * c.c,
          n: 1,
        }));
      } else {
        const res = await api.evmTokenCandles(tokenAddress, tf, 500, earliestMs);
        olderItems = res.items ?? [];
      }
      if (activeSeriesKeyRef.current !== reqKey) return;

      const strictlyOlder = olderItems.filter((c) => c.t > 0 && c.t < earliestMs && c.c > 0);
      if (strictlyOlder.length === 0) {
        hasMoreHistoryRef.current = false;
        return;
      }

      const byTs = new Map<number, EvmIndexedCandle>();
      for (const c of [...strictlyOlder, ...rawCandlesRef.current]) {
        byTs.set(c.t, c);
      }
      const merged = Array.from(byTs.values()).sort((a, b) => a.t - b.t);
      if (merged.length <= rawCandlesRef.current.length) {
        hasMoreHistoryRef.current = false;
        return;
      }
      rawCandlesRef.current = merged;
      setCandles(merged);
    } catch {
      // ignore transient error
    } finally {
      loadingOlderRef.current = false;
    }
  }, [tokenAddress, tf, matchedCorePerp]);

  const loadOlderEvmHistoryRef = useRef(loadOlderEvmHistory);
  loadOlderEvmHistoryRef.current = loadOlderEvmHistory;

  // Pure push SSE subscription for live blocks, token price updates, and incoming DEX swaps
  useEffect(() => {
    const low = tokenAddress.toLowerCase();
    return topicStream.subscribe(["evm", `evm:${low}`], (ev) => {
      const payload = (ev.payload ?? {}) as Record<string, unknown>;
      if (ev.type === "EVM_HEAD") {
        const bn = Number(payload.blockNumber);
        if (Number.isFinite(bn) && bn > 0) {
          setDevnetInfo((prev) =>
            prev ? { ...prev, latestBlock: bn, reachable: true, wsConnected: true } : prev,
          );
        }
      } else if (ev.type === "EVM_TOKENS" && Array.isArray(ev.payload)) {
        const list = ev.payload as EvmIndexedToken[];
        const hit = list.find((it) => it.address.toLowerCase() === low);
        if (hit) setToken(hit);
      } else if (ev.type === "EVM_TRADE") {
        const tr = ev.payload as unknown as EvmIndexedTrade;
        if (tr && tr.tokenAddress?.toLowerCase() === low) {
          setTrades((prev) => {
            if (prev.some((x) => x.id === tr.id)) return prev;
            return [tr, ...prev].slice(0, 150);
          });
          const step = TF_MS[tf];
          const bucket = Math.floor(tr.timestamp / step) * step;
          setCandles((prev) => {
            if (prev.length === 0) {
              return [{ t: bucket, o: tr.priceUsd, h: tr.priceUsd, l: tr.priceUsd, c: tr.priceUsd, v: tr.amountUsd, n: 1 }];
            }
            const last = prev[prev.length - 1];
            if (last.t === bucket) {
              const updated = {
                ...last,
                h: Math.max(last.h, tr.priceUsd),
                l: Math.min(last.l, tr.priceUsd),
                c: tr.priceUsd,
                v: last.v + tr.amountUsd,
                n: last.n + 1,
              };
              return [...prev.slice(0, -1), updated];
            }
            if (bucket > last.t) {
              return [...prev, { t: bucket, o: tr.priceUsd, h: tr.priceUsd, l: tr.priceUsd, c: tr.priceUsd, v: tr.amountUsd, n: 1 }];
            }
            return prev;
          });
          void Promise.all([
            api.evmTokenHolders(tokenAddress, 60).then((r) => setHolders(r.items ?? [])).catch(() => {}),
            api.evmTokenTraders(tokenAddress, traderSort, 60).then((r) => setTraders(r.items ?? [])).catch(() => {}),
          ]);
        }
      }
    });
  }, [tokenAddress, tf, traderSort]);

  const supplyForMcap = token && token.totalSupply > 0 ? token.totalSupply : 0;
  const activeMetric: ChartMetric = chartMetric === "mcap" && supplyForMcap > 0 ? "mcap" : "price";

  const chartPoints = useMemo<OhlcPoint[]>(() => {
    const scale = activeMetric === "mcap" ? supplyForMcap : 1;
    return buildContinuousEvmCandles(candles, scale, token?.priceUsd);
  }, [candles, activeMetric, supplyForMcap, token?.priceUsd]);

  const displayOhlc = hoverCandle ?? (chartPoints.length > 0 ? chartPoints[chartPoints.length - 1] : null);

  // Initialize TradingView Lightweight Chart once per token
  useEffect(() => {
    const el = chartBoxRef.current;
    if (!el) return;
    const chart = createChart(el, {
      layout: {
        background: { type: ColorType.Solid, color: "#06060c" },
        textColor: "#8a8f9e",
        fontFamily: "'Space Grotesk', 'Chainzy', sans-serif",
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
        scaleMargins: { top: 0.12, bottom: 0.22 },
      },
      timeScale: {
        borderColor: "rgba(255,255,255,0.07)",
        timeVisible: true,
        secondsVisible: false,
        barSpacing: 14,
        minBarSpacing: 4,
        rightOffset: 10,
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
    });
    const vSeries = chart.addSeries(HistogramSeries, {
      priceFormat: { type: "volume" },
      priceScaleId: "",
      lastValueVisible: false,
      priceLineVisible: false,
    });
    vSeries.priceScale().applyOptions({ scaleMargins: { top: 0.82, bottom: 0 } });

    chart.subscribeCrosshairMove((param) => {
      if (!param.time) {
        setHoverCandle(null);
        return;
      }
      const hit = candleBySecRef.current.get(Number(param.time)) ?? null;
      setHoverCandle(hit);
    });

    let rangeRaf: number | null = null;
    const onVisibleLogicalRangeChange = (range: { from: number; to: number } | null) => {
      if (!range || range.from >= 160 || rawCandlesRef.current.length === 0) return;
      if (rangeRaf !== null) return;
      rangeRaf = window.requestAnimationFrame(() => {
        rangeRaf = null;
        const latestRange = chart.timeScale().getVisibleLogicalRange();
        if (latestRange && latestRange.from < 160 && rawCandlesRef.current.length > 0) {
          void loadOlderEvmHistoryRef.current();
        }
      });
    };
    chart.timeScale().subscribeVisibleLogicalRangeChange(onVisibleLogicalRangeChange);

    chartRef.current = chart;
    candleSeriesRef.current = cSeries;
    volSeriesRef.current = vSeries;

    const ro = new ResizeObserver((entries) => {
      for (const entry of entries) {
        const { width, height } = entry.contentRect;
        if (width > 0 && height > 0) {
          chart.applyOptions({ width, height });
        }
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
      lastChartContextRef.current = null;
    };
  }, [tokenAddress]);

  // Push continuous candles & formatter into Lightweight Chart
  useEffect(() => {
    const cs = candleSeriesRef.current;
    const vs = volSeriesRef.current;
    if (!cs || !vs) return;

    candleBySecRef.current = new Map(chartPoints.map((p) => [Number(p.time), p]));

    if (chartPoints.length === 0) {
      cs.setData([]);
      vs.setData([]);
      return;
    }

    if (activeMetric === "mcap") {
      cs.applyOptions({
        priceFormat: {
          type: "custom",
          minMove: 1,
          formatter: (val: number) => formatMcapAxis(val),
        },
      });
    } else {
      const samplePx = chartPoints[chartPoints.length - 1]?.close ?? 1;
      const minMove = samplePx < 0.001 ? 0.0000001 : samplePx < 0.1 ? 0.00001 : samplePx < 10 ? 0.0001 : 0.01;
      cs.applyOptions({
        priceFormat: {
          type: "custom",
          minMove,
          formatter: (val: number) => formatPriceAxis(val),
        },
      });
    }

    const cData: CandlestickData<UTCTimestamp>[] = chartPoints.map((c) => ({
      time: c.time,
      open: c.open,
      high: c.high,
      low: c.low,
      close: c.close,
    }));
    const vData = chartPoints.map((c) => ({
      time: c.time,
      value: c.volume,
      color: c.close >= c.open ? "rgba(60, 255, 178, 0.24)" : "rgba(255, 102, 120, 0.28)",
    }));

    const prevCtx = lastChartContextRef.current;
    const curKey = `${tokenAddress.toLowerCase()}:${tf}:${candleSourceRef.current}`;
    const prevLogical = chartRef.current?.timeScale().getVisibleLogicalRange() ?? null;
    const firstTime = Number(chartPoints[0].time);

    cs.setData(cData);
    vs.setData(vData);

    if (
      prevCtx &&
      prevCtx.key === curKey &&
      prevLogical &&
      chartPoints.length > prevCtx.count &&
      firstTime < prevCtx.firstTime
    ) {
      // Historical bars prepended on left scroll -> preserve exact camera viewport!
      const added = chartPoints.length - prevCtx.count;
      const nextFrom = prevLogical.from + added;
      const nextTo = prevLogical.to + added;
      chartRef.current?.timeScale().setVisibleLogicalRange({
        from: nextFrom,
        to: nextTo,
      });
      if (nextFrom < 160 && hasMoreHistoryRef.current) {
        window.requestAnimationFrame(() => {
          void loadOlderEvmHistoryRef.current();
        });
      }
    } else if (prevCtx && prevCtx.key === curKey && prevLogical) {
      // Same series live tick or metric switch -> keep user's current pan/zoom untouched!
      chartRef.current?.timeScale().setVisibleLogicalRange({
        from: prevLogical.from,
        to: prevLogical.to,
      });
    } else {
      // Initial load or TF/token change -> frame newest candles cleanly
      const visibleRight = chartPoints.length - 1 + 8;
      const visibleLeft = Math.max(0, chartPoints.length - 96);
      chartRef.current?.timeScale().setVisibleLogicalRange({
        from: chartPoints.length < 48 ? Math.min(0, chartPoints.length - 48) : visibleLeft,
        to: visibleRight,
      });
    }

    lastChartContextRef.current = {
      key: curKey,
      metric: activeMetric,
      count: chartPoints.length,
      firstTime,
    };
  }, [chartPoints, activeMetric, tokenAddress, tf]);

  const handleCopyAddress = () => {
    const addr = token?.address || tokenAddress;
    void navigator.clipboard?.writeText(addr);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1400);
  };

  const wethAddress = evmCfg?.wethAddress || "0x660000000000000000000000000000000000000c";
  const buyPairsPath = useMemo(
    () => resolveBuyPairsPath(tokenAddress, wethAddress, pools, wethPools),
    [tokenAddress, wethAddress, pools, wethPools],
  );
  const tokenDecimals = token?.decimals ?? 18;
  const nativeEthBal = formatUnits(nativeEthWei, 18);
  const wethBal = formatUnits(wethWei, 18);
  const spendableEthForScrub = useMemo(() => {
    const gasBuf = nativeEthBal > 0.001 ? 0.0005 : 0;
    const usableNative = Math.max(0, nativeEthBal - gasBuf);
    return usableNative + wethBal;
  }, [nativeEthBal, wethBal]);

  const ethUsdPrice = useMemo(() => {
    const ethPerp = perps.find((p) => p.symbol.toUpperCase() === "ETH");
    if (ethPerp && ethPerp.markPrice > 0) return ethPerp.markPrice;
    const ethPool = pools.find((p) => p.token0Symbol === "WETH" || p.token1Symbol === "WETH");
    if (ethPool) {
      if (ethPool.token0Symbol === "WETH" && ethPool.price0Usd) return ethPool.price0Usd;
      if (ethPool.token1Symbol === "WETH" && ethPool.price1Usd) return ethPool.price1Usd;
    }
    return 0;
  }, [perps, pools]);

  const change24h = token?.change24hPct ?? 0;
  const livePriceUsd = token?.priceUsd ?? null;
  const formattedPrice = fmtCompactPrice(livePriceUsd);
  const explorerBase = evmCfg?.explorerUrl || devnetInfo?.explorerUrl || "https://evm-explorer.devnet.lighterevm.axiom.xyz";
  const faucetUrl = evmCfg?.faucetUrl || devnetInfo?.faucetUrl || "https://faucet.devnet.lighterevm.axiom.xyz";
  const sym = token?.symbol || shortTraderAddr(tokenAddress);
  const myTokenBalance = useMemo(() => {
    const chainBal = formatUnits(onChainTokenWei, tokenDecimals);
    if (chainBal > 0) return chainBal;
    if (!walletAddress) return 0;
    const low = walletAddress.toLowerCase();
    return holders.find((h) => h.address.toLowerCase() === low)?.balance ?? 0;
  }, [onChainTokenWei, tokenDecimals, walletAddress, holders]);
  const maxOrderAsset = tradeSide === "BUY" ? spendableEthForScrub : myTokenBalance;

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
        setAmountInput(formatScrubAmount(maxOrderAsset * (pct / 100), false));
      } else {
        setAmountInput("0");
      }
    },
    [maxOrderAsset],
  );

  const parsedAmount = Math.max(0, Number(amountInput) || 0);

  // Live on-chain quote from LightFunSwapRouter whenever router & path are ready
  useEffect(() => {
    if (!evmCfg?.swapRouterContract || buyPairsPath.length === 0 || parsedAmount <= 0) {
      setQuotedOut(0);
      return;
    }
    let alive = true;
    const tmr = window.setTimeout(() => {
      const pairs = tradeSide === "BUY" ? buyPairsPath : [...buyPairsPath].reverse();
      const tokenIn = tradeSide === "BUY" ? wethAddress : tokenAddress;
      const inDecimals = tradeSide === "BUY" ? 18 : tokenDecimals;
      const outDecimals = tradeSide === "BUY" ? tokenDecimals : 18;
      const amtWei = parseUnits(amountInput, inDecimals);
      if (amtWei <= 0n) {
        if (alive) setQuotedOut(0);
        return;
      }
      quoteRouterExactIn(evmCfg.rpcUrl, evmCfg.swapRouterContract, pairs, tokenIn, amtWei)
        .then((outWei) => {
          if (alive) setQuotedOut(formatUnits(outWei, outDecimals));
        })
        .catch(() => {
          if (alive) setQuotedOut(0);
        });
    }, 180);
    return () => {
      alive = false;
      window.clearTimeout(tmr);
    };
  }, [evmCfg?.rpcUrl, evmCfg?.swapRouterContract, buyPairsPath, tradeSide, amountInput, parsedAmount, wethAddress, tokenAddress, tokenDecimals]);

  const fallbackEstOutput =
    livePriceUsd && livePriceUsd > 0 && ethUsdPrice > 0 && parsedAmount > 0
      ? tradeSide === "BUY"
        ? (parsedAmount * ethUsdPrice) / livePriceUsd
        : (parsedAmount * livePriceUsd) / ethUsdPrice
      : 0;
  const estOutput = quotedOut > 0 ? quotedOut : fallbackEstOutput;

  const handleTradeSubmit = async () => {
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    if (parsedAmount <= 0) {
      onToast("Enter a positive amount", "err");
      return;
    }
    if (buyPairsPath.length === 0) {
      onToast(`No active ETH liquidity pool found for ${sym} yet`, "err");
      return;
    }
    if (!evmCfg?.swapRouterContract) {
      onToast("Swap contract is being initialized — deploy router first", "err");
      return;
    }
    setSwapBusy(true);
    setSwapStatus("");
    try {
      let txHash: string;
      if (tradeSide === "BUY") {
        const totalWei = parseUnits(amountInput, 18);
        txHash = await executeEvmBuy({
          cfg: evmCfg,
          walletAddress,
          pairs: buyPairsPath,
          tokenOut: tokenAddress,
          totalEthWei: totalWei,
          nativeEthWei,
          wethWei,
          onStatus: setSwapStatus,
        });
        onToast(`Bought ${sym} (${txHash.slice(0, 10)}...)`, "ok");
      } else {
        const sellWei = parseUnits(amountInput, tokenDecimals);
        const clampedSellWei = onChainTokenWei > 0n && sellWei > onChainTokenWei ? onChainTokenWei : sellWei;
        txHash = await executeEvmSell({
          cfg: evmCfg,
          walletAddress,
          buyPairs: buyPairsPath,
          tokenIn: tokenAddress,
          amountInWei: clampedSellWei,
          onStatus: setSwapStatus,
        });
        onToast(`Sold ${sym} for ETH (${txHash.slice(0, 10)}...)`, "ok");
      }
      setAmountPct(0);
      void refreshWalletBalances();
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Swap failed";
      onToast(msg, "err");
    } finally {
      setSwapBusy(false);
      setSwapStatus("");
    }
  };

  const fmtOhlcVal = (v: number) =>
    (activeMetric === "mcap" ? formatMcapAxis(v) : formatPriceAxis(v)) || "—";

  const priceSlotWidthClass = useMemo(() => {
    const len = formattedPrice === "—" ? 7 : formattedPrice.length;
    if (len <= 7) return "w-[88px] sm:w-[92px] 2xl:w-[108px]";
    if (len === 8) return "w-[100px] sm:w-[106px] 2xl:w-[122px]";
    if (len === 9) return "w-[114px] sm:w-[120px] 2xl:w-[138px]";
    return "w-[128px] sm:w-[136px] 2xl:w-[156px]";
  }, [formattedPrice]);

  return (
    <div className="h-full w-full flex flex-col lg:flex-row bg-[#06060c] text-[#f4f5f8] overflow-hidden">
      {/* LEFT + CENTER AREA */}
      <div className="flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden">
        {/* TOP WORKSPACE: Collapsible Markets Sidebar + EVM Header + Chart */}
        <div className="flex-1 min-h-0 flex overflow-hidden relative">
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
                selectedMarketId={-1}
                selectedKind="PERP"
                selectedEvmAddress={tokenAddress}
                activeTab={dockTab}
                onActiveTabChange={setDockTab}
                favorites={favorites}
                onToggleFavorite={handleToggleFavorite}
                onSelectMarket={onSelectCoreMarket}
                onSelectEvmToken={onSelectEvmToken}
              />
            </div>
          </aside>

          <div className="flex-1 min-w-0 min-h-0 flex flex-col relative overflow-hidden">
            <button
              type="button"
              onClick={() => setMarketsDockOpen((v) => !v)}
              aria-label={marketsDockOpen ? "Hide markets list" : "Show markets list"}
              className="hidden xl:flex items-center justify-center absolute left-0 top-[54%] -translate-y-1/2 z-20 w-[20px] h-11 rounded-r-[8px] bg-[#0e1019] hover:bg-[#171b29] border border-l-0 border-white/[0.11] text-[#8a8f9e] hover:text-white shadow-[2px_2px_12px_rgba(0,0,0,0.45)] transition-colors cursor-pointer"
            >
              {marketsDockOpen ? <ChevronLeft className="w-3.5 h-3.5" /> : <ChevronRight className="w-3.5 h-3.5" />}
            </button>

            {/* EVM TOKEN HEADER STRIP */}
            <div className="relative z-30 shrink-0 h-[62px] border-b border-white/[0.07] bg-[#0b0c12]">
              <div className="absolute inset-0 overflow-hidden pointer-events-none">
                <HeaderOledWave trend={change24h > 0 ? "up" : change24h < 0 ? "down" : "flat"} />
              </div>

              <div className="relative z-10 h-full px-3 flex items-center justify-between gap-2">
                <div className="flex items-center gap-2 min-w-0 shrink">
                  <MarketAvatar
                    symbol={token?.symbol || "EVM"}
                    kind="SPOT"
                    baseSymbol={token?.symbol || "EVM"}
                    size={30}
                    priority
                  />
                  <div className="min-w-0 leading-none">
                    <div className="font-mono text-[17px] font-bold tracking-[-0.02em] text-white truncate">
                      {sym}
                    </div>
                    <div className="flex items-center gap-1.5 mt-1 text-[10.5px] text-[#8a8f9e] font-mono">
                      <span className="hidden 2xl:inline truncate max-w-[120px]">{token?.name || ""}</span>
                      <button
                        type="button"
                        onClick={handleCopyAddress}
                        title="Copy contract address"
                        className="inline-flex items-center gap-1 text-[#6d7184] hover:text-white transition-colors cursor-pointer shrink-0"
                      >
                        <span>{shortTraderAddr(token?.address || tokenAddress)}</span>
                        {copied ? (
                          <Check className="w-3 h-3 text-[#3cffb2]" />
                        ) : (
                          <Copy className="w-3 h-3" />
                        )}
                      </button>
                      <a
                        href={token?.explorerUrl || `${explorerBase}/token/${tokenAddress}`}
                        target="_blank"
                        rel="noopener noreferrer"
                        title="View on Explorer"
                        className="text-[#6d7184] hover:text-white transition-colors shrink-0"
                      >
                        <ExternalLink className="w-3 h-3" />
                      </a>
                    </div>
                  </div>
                </div>

                {/* Right Stats Strip: Market Cap | Liquidity | 24h Volume | 24h Change | Price */}
                <div className="flex items-center shrink-0 whitespace-nowrap">
                  <div className="hidden md:flex items-center font-mono tabular-nums">
                    <div className="w-[64px] 2xl:w-[76px] shrink-0">
                      <div className="text-[9.5px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        Market Cap
                      </div>
                      <div className="text-[12px] 2xl:text-[13px] font-semibold text-[#e2e5ef] mt-0.5">
                        {token?.marketCapUsd && token.marketCapUsd > 0 ? fmtUsd(token.marketCapUsd, true) : "—"}
                      </div>
                    </div>

                    <div aria-hidden="true" className="mx-1.5 2xl:mx-3 h-7 w-px bg-white/[0.08] shrink-0" />

                    <div className="w-[56px] 2xl:w-[70px] shrink-0">
                      <div className="text-[9.5px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        Liquidity
                      </div>
                      <div className="text-[12px] 2xl:text-[13px] font-semibold text-[#e2e5ef] mt-0.5">
                        {token && token.liquidityUsd > 0 ? fmtUsd(token.liquidityUsd, true) : "—"}
                      </div>
                    </div>

                    <div aria-hidden="true" className="mx-1.5 2xl:mx-3 h-7 w-px bg-white/[0.08] shrink-0" />

                    <div className="w-[64px] 2xl:w-[74px] shrink-0">
                      <div className="text-[9.5px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        24h Volume
                      </div>
                      <div className="text-[12px] 2xl:text-[13px] font-semibold text-[#e2e5ef] mt-0.5">
                        {token ? fmtUsd(token.volume24hUsd, true) : "—"}
                      </div>
                    </div>

                    <div aria-hidden="true" className="mx-1.5 2xl:mx-3 h-7 w-px bg-white/[0.08] shrink-0" />

                    <div className="w-[54px] 2xl:w-[66px] shrink-0">
                      <div className="text-[9.5px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        24h Change
                      </div>
                      <div
                        className={`text-[12px] 2xl:text-[13px] font-semibold mt-0.5 [text-shadow:0_1px_8px_rgba(6,6,12,0.92)] ${
                          change24h >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                        }`}
                      >
                        {token?.priceUsd ? fmtChange24h(change24h) : "—"}
                      </div>
                    </div>

                    <div aria-hidden="true" className="ml-1.5 mr-1 2xl:ml-2.5 2xl:mr-1.5 h-7 w-px bg-white/[0.08] shrink-0" />
                  </div>

                  <div className={`${priceSlotWidthClass} text-right font-mono tabular-nums shrink-0`}>
                    <div className="text-[19px] sm:text-[20px] 2xl:text-[24px] font-bold tracking-[-0.03em] leading-none text-white [text-shadow:0_1px_10px_rgba(6,6,12,0.95)]">
                      <SplitPrice value={formattedPrice} />
                    </div>
                  </div>
                </div>
              </div>
            </div>

            {/* TIMEFRAME + SINGLE PRICE/MARKET CAP TOGGLE BAR */}
            <div className="shrink-0 h-9 px-3 border-b border-white/[0.06] bg-[#080910] flex items-center gap-2">
              <div className="flex items-center gap-0.5 font-mono text-[11.5px] shrink-0">
                {EVM_TFS.map((item) => (
                  <button
                    key={item}
                    type="button"
                    onClick={() => setTf(item)}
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

              <span aria-hidden="true" className="h-4 w-px bg-white/[0.12] shrink-0" />

              {/* Single toggle button switching Price / Market Cap (defaults to Market Cap on EVM) */}
              <button
                type="button"
                onClick={() => setChartMetric((m) => (m === "mcap" ? "price" : "mcap"))}
                title="Switch between Market Cap and Price"
                className="px-2 h-6 rounded-[3px] bg-white/[0.05] hover:bg-white/[0.1] border border-white/[0.08] font-mono text-[11px] inline-flex items-center gap-1 cursor-pointer transition-colors shrink-0"
              >
                <span className={activeMetric === "price" ? "text-[#45f3ff] font-semibold" : "text-[#6d7184]"}>
                  Price
                </span>
                <span className="text-[#4c5064]">/</span>
                <span className={activeMetric === "mcap" ? "text-[#45f3ff] font-semibold" : "text-[#6d7184]"}>
                  Market Cap
                </span>
              </button>
            </div>

            {/* CHART CANVAS */}
            <div className="flex-1 min-h-[210px] relative bg-[#06060c]">
              <div ref={chartBoxRef} className="absolute inset-0" />
              {displayOhlc && (
                <div className="absolute top-2 left-3 z-10 pointer-events-none flex flex-wrap items-center gap-x-2.5 gap-y-0.5 font-mono text-[11px] tabular-nums text-[#7e8192]">
                  <span>
                    O{" "}
                    <strong className="font-medium text-[#d5d8e2]">
                      {fmtOhlcVal(displayOhlc.open)}
                    </strong>
                  </span>
                  <span>
                    H{" "}
                    <strong className="font-medium text-[#3cffb2]">
                      {fmtOhlcVal(displayOhlc.high)}
                    </strong>
                  </span>
                  <span>
                    L{" "}
                    <strong className="font-medium text-[#ff6678]">
                      {fmtOhlcVal(displayOhlc.low)}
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
                      {fmtOhlcVal(displayOhlc.close)}
                    </strong>
                  </span>
                </div>
              )}
              {!loading && chartPoints.length === 0 && (
                <div className="absolute inset-0 flex flex-col items-center justify-center gap-1.5 pointer-events-none text-center px-6">
                  <span className="font-mono text-[12px] font-medium text-[#a9aec0]">
                    {pools.length > 0
                      ? "No swap candles in this timeframe yet"
                      : "No active liquidity pool yet"}
                  </span>
                </div>
              )}
            </div>
          </div>
        </div>

        {/* BOTTOM ANALYTICS DOCK: Trades | Holders (N) | Top Traders | Pools (N) */}
        <div className="shrink-0 h-[280px] border-t border-white/[0.07] bg-[#08090e] flex flex-col">
          <div className="shrink-0 h-9 px-3 border-b border-white/[0.06] flex items-center justify-between font-mono text-[12px]">
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => setBottomTab("trades")}
                className={`px-2.5 h-6 rounded-[3px] cursor-pointer transition-colors ${
                  bottomTab === "trades"
                    ? "bg-white/[0.1] text-white font-medium"
                    : "text-[#7e8192] hover:text-white"
                }`}
              >
                Trades
              </button>
              <button
                type="button"
                onClick={() => setBottomTab("holders")}
                className={`px-2.5 h-6 rounded-[3px] cursor-pointer transition-colors ${
                  bottomTab === "holders"
                    ? "bg-white/[0.1] text-white font-medium"
                    : "text-[#7e8192] hover:text-white"
                }`}
              >
                Holders ({token?.holdersCount ?? holders.length})
              </button>
              <button
                type="button"
                onClick={() => setBottomTab("traders")}
                className={`px-2.5 h-6 rounded-[3px] cursor-pointer transition-colors ${
                  bottomTab === "traders"
                    ? "bg-white/[0.1] text-white font-medium"
                    : "text-[#7e8192] hover:text-white"
                }`}
              >
                Top Traders
              </button>
              <button
                type="button"
                onClick={() => setBottomTab("pools")}
                className={`px-2.5 h-6 rounded-[3px] cursor-pointer transition-colors ${
                  bottomTab === "pools"
                    ? "bg-white/[0.1] text-white font-medium"
                    : "text-[#7e8192] hover:text-white"
                }`}
              >
                Pools ({pools.length})
              </button>
            </div>

            {bottomTab === "traders" && (
              <div className="flex items-center gap-1 text-[11px]">
                <button
                  type="button"
                  onClick={() => setTraderSort("pnl")}
                  className={`px-2 h-6 rounded-[3px] cursor-pointer ${
                    traderSort === "pnl" ? "bg-[#45f3ff]/15 text-[#45f3ff]" : "text-[#7e8192] hover:text-white"
                  }`}
                >
                  By PnL
                </button>
                <button
                  type="button"
                  onClick={() => setTraderSort("volume")}
                  className={`px-2 h-6 rounded-[3px] cursor-pointer ${
                    traderSort === "volume" ? "bg-[#45f3ff]/15 text-[#45f3ff]" : "text-[#7e8192] hover:text-white"
                  }`}
                >
                  By Volume
                </button>
              </div>
            )}
          </div>

          <div className="flex-1 overflow-auto font-mono text-[12px] tabular-nums">
            {bottomTab === "trades" ? (
              <table className="w-full min-w-[660px] text-left border-collapse">
                <thead>
                  <tr className="text-[10.5px] uppercase tracking-[0.06em] text-[#666a7c] border-b border-white/[0.05]">
                    <th className="py-2 pl-3 pr-2 font-normal">Time</th>
                    <th className="py-2 px-2 font-normal">Side</th>
                    <th className="py-2 px-2 font-normal">Price (USD)</th>
                    <th className="py-2 px-2 font-normal">Amount ({token?.symbol || "Token"})</th>
                    <th className="py-2 px-2 font-normal">Value (USD)</th>
                    <th className="py-2 px-2 font-normal">Trader</th>
                    <th className="py-2 pl-2 pr-3 font-normal text-right">Tx</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {trades.map((tr) => (
                    <tr key={tr.id} className="hover:bg-white/[0.025]">
                      <td className="py-1.5 pl-3 pr-2 text-[#7e8192]">{fmtAgo(tr.timestamp)}</td>
                      <td
                        className={`py-1.5 px-2 font-semibold ${
                          tr.side === "BUY" ? "text-[#3cffb2]" : "text-[#ff6678]"
                        }`}
                      >
                        {tr.side}
                      </td>
                      <td className="py-1.5 px-2 text-white">
                        <SplitPrice value={fmtMarketPrice(tr.priceUsd)} />
                      </td>
                      <td className="py-1.5 px-2 text-[#d5d8e2]">{fmtNum(tr.amountToken, 4)}</td>
                      <td className="py-1.5 px-2 text-[#d5d8e2]">{fmtUsd(tr.amountUsd, tr.amountUsd >= 1000)}</td>
                      <td className="py-1.5 px-2 text-[#a9aec0]">
                        <a
                          href={`${explorerBase}/address/${tr.trader}`}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="hover:text-white transition-colors"
                        >
                          {shortTraderAddr(tr.trader)}
                        </a>
                      </td>
                      <td className="py-1.5 pl-2 pr-3 text-right">
                        <a
                          href={tr.explorerUrl}
                          target="_blank"
                          rel="noopener noreferrer"
                          aria-label="View transaction"
                          className="inline-flex items-center justify-center align-middle text-[#7e8192] hover:text-white transition-colors"
                        >
                          <ExternalLink className="w-3.5 h-3.5" strokeWidth={1.85} />
                        </a>
                      </td>
                    </tr>
                  ))}
                  {trades.length === 0 && (
                    <tr>
                      <td colSpan={7} className="py-8 text-center text-[#666a7c]">
                        No trades yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            ) : bottomTab === "holders" ? (
              <table className="w-full min-w-[540px] text-left border-collapse">
                <thead>
                  <tr className="text-[10.5px] uppercase tracking-[0.06em] text-[#666a7c] border-b border-white/[0.05]">
                    <th className="py-2 pl-3 pr-2 font-normal w-12">#</th>
                    <th className="py-2 px-2 font-normal">Holder</th>
                    <th className="py-2 px-2 font-normal text-right">Balance</th>
                    <th className="py-2 px-2 font-normal text-right">Share</th>
                    <th className="py-2 pl-2 pr-3 font-normal text-right">Explorer</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {holders.map((h) => (
                    <tr key={h.address} className="hover:bg-white/[0.025]">
                      <td className="py-1.5 pl-3 pr-2 text-[#6d7184]">{h.rank}</td>
                      <td className="py-1.5 px-2 text-[#d5d8e2]">
                        <div className="flex items-center gap-2">
                          <span>{shortTraderAddr(h.address)}</span>
                          {h.isPool && (
                            <span className="text-[9.5px] uppercase px-1.5 py-0.5 rounded-[2px] bg-[#45f3ff]/12 text-[#45f3ff] border border-[#45f3ff]/25">
                              POOL
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="py-1.5 px-2 text-right text-white">{fmtNum(h.balance, 4)}</td>
                      <td className="py-1.5 px-2 text-right text-[#a9aec0]">{h.sharePct.toFixed(2)}%</td>
                      <td className="py-1.5 pl-2 pr-3 text-right">
                        <a
                          href={h.explorerUrl}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="inline-flex items-center justify-center align-middle text-[#7e8192] hover:text-white transition-colors"
                        >
                          <ExternalLink className="w-3.5 h-3.5" strokeWidth={1.85} />
                        </a>
                      </td>
                    </tr>
                  ))}
                  {holders.length === 0 && (
                    <tr>
                      <td colSpan={5} className="py-8 text-center text-[#666a7c]">
                        No holders yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            ) : bottomTab === "traders" ? (
              <table className="w-full min-w-[700px] text-left border-collapse">
                <thead>
                  <tr className="text-[10.5px] uppercase tracking-[0.06em] text-[#666a7c] border-b border-white/[0.05]">
                    <th className="py-2 pl-3 pr-2 font-normal w-10">#</th>
                    <th className="py-2 px-2 font-normal">Trader</th>
                    <th className="py-2 px-2 font-normal text-right">Bought</th>
                    <th className="py-2 px-2 font-normal text-right">Sold</th>
                    <th className="py-2 px-2 font-normal text-right">Realized PnL</th>
                    <th className="py-2 px-2 font-normal text-right">Unrealized</th>
                    <th className="py-2 px-2 font-normal text-right">Total PnL</th>
                    <th className="py-2 pl-2 pr-3 font-normal text-right">Txns</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {traders.map((tr) => (
                    <tr key={tr.address} className="hover:bg-white/[0.025]">
                      <td className="py-1.5 pl-3 pr-2 text-[#6d7184]">{tr.rank}</td>
                      <td className="py-1.5 px-2 text-[#d5d8e2]">
                        <a
                          href={tr.explorerUrl}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="hover:text-white transition-colors"
                        >
                          {shortTraderAddr(tr.address)}
                        </a>
                      </td>
                      <td className="py-1.5 px-2 text-right text-[#3cffb2]">
                        {fmtUsd(tr.boughtUsd, tr.boughtUsd >= 1000)}
                      </td>
                      <td className="py-1.5 px-2 text-right text-[#ff6678]">
                        {fmtUsd(tr.soldUsd, tr.soldUsd >= 1000)}
                      </td>
                      <td
                        className={`py-1.5 px-2 text-right ${
                          tr.realizedPnlUsd >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                        }`}
                      >
                        {fmtSignedUsd(tr.realizedPnlUsd)}
                      </td>
                      <td
                        className={`py-1.5 px-2 text-right ${
                          tr.unrealizedPnlUsd >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                        }`}
                      >
                        {fmtSignedUsd(tr.unrealizedPnlUsd)}
                      </td>
                      <td
                        className={`py-1.5 px-2 text-right font-semibold ${
                          tr.totalPnlUsd >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                        }`}
                      >
                        {fmtSignedUsd(tr.totalPnlUsd)}
                      </td>
                      <td className="py-1.5 pl-2 pr-3 text-right text-[#8a8f9e]">
                        {tr.buyCount}B / {tr.sellCount}S
                      </td>
                    </tr>
                  ))}
                  {traders.length === 0 && (
                    <tr>
                      <td colSpan={8} className="py-8 text-center text-[#666a7c]">
                        No traders yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            ) : (
              <table className="w-full min-w-[580px] text-left border-collapse">
                <thead>
                  <tr className="text-[10.5px] uppercase tracking-[0.06em] text-[#666a7c] border-b border-white/[0.05]">
                    <th className="py-2 pl-3 pr-2 font-normal">DEX</th>
                    <th className="py-2 px-2 font-normal">Pair</th>
                    <th className="py-2 px-2 font-normal text-right">Fee</th>
                    <th className="py-2 px-2 font-normal text-right">Reserves</th>
                    <th className="py-2 px-2 font-normal text-right">Liquidity</th>
                    <th className="py-2 pl-2 pr-3 font-normal text-right">Pool</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {pools.map((p) => (
                    <tr key={p.address} className="hover:bg-white/[0.025]">
                      <td className="py-2 pl-3 pr-2 text-[#45f3ff] font-medium">{p.dexType}</td>
                      <td className="py-2 px-2 text-white font-semibold">
                        {p.token0Symbol} / {p.token1Symbol}
                      </td>
                      <td className="py-2 px-2 text-right text-[#8a8f9e]">
                        {(p.feeBps / 100).toFixed(2)}%
                      </td>
                      <td className="py-2 px-2 text-right text-[#c7cbd6]">
                        {fmtNum(p.reserve0, 3)} {p.token0Symbol} · {fmtNum(p.reserve1, 3)} {p.token1Symbol}
                      </td>
                      <td className="py-2 px-2 text-right text-white font-medium">
                        {p.liquidityUsd > 0 ? fmtUsd(p.liquidityUsd, true) : "—"}
                      </td>
                      <td className="py-2 pl-2 pr-3 text-right">
                        <a
                          href={p.explorerUrl}
                          target="_blank"
                          rel="noopener noreferrer"
                          className="inline-flex items-center justify-center align-middle text-[#7e8192] hover:text-white transition-colors"
                        >
                          <ExternalLink className="w-3.5 h-3.5" strokeWidth={1.85} />
                        </a>
                      </td>
                    </tr>
                  ))}
                  {pools.length === 0 && (
                    <tr>
                      <td colSpan={6} className="py-8 text-center text-[#666a7c]">
                        No liquidity pools yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>

      {/* RIGHT EXECUTION RAIL: Buy/Sell on top, clean Total Supply + Top 10 Concentration + Explorer/Faucet pinned to bottom */}
      <aside className="w-full lg:w-[320px] xl:w-[340px] shrink-0 border-t lg:border-t-0 lg:border-l border-white/[0.07] bg-[#090a10] flex flex-col min-h-0 overflow-hidden">
        <div className="flex-1 min-h-0 overflow-y-auto p-3.5 flex flex-col gap-3">
          {/* Buy / Sell Segmented Toggle */}
          <div className="grid grid-cols-2 gap-1.5 bg-[#06060c] p-1 rounded-[4px] border border-white/[0.07]">
            <button
              type="button"
              onClick={() => {
                setTradeSide("BUY");
                setAmountPct(0);
              }}
              className={`h-9 rounded-[3px] font-mono text-[12.5px] font-bold cursor-pointer transition-[background-color,color,transform] active:scale-[0.97] ${
                tradeSide === "BUY"
                  ? "bg-[#3cffb2] text-[#05060b]"
                  : "text-[#8a8f9e] hover:text-white"
              }`}
            >
              Buy
            </button>
            <button
              type="button"
              onClick={() => {
                setTradeSide("SELL");
                setAmountPct(0);
              }}
              className={`h-9 rounded-[3px] font-mono text-[12.5px] font-bold cursor-pointer transition-[background-color,color,transform] active:scale-[0.97] ${
                tradeSide === "SELL"
                  ? "bg-[#f04760] text-white"
                  : "text-[#8a8f9e] hover:text-white"
              }`}
            >
              Sell
            </button>
          </div>

          {/* Amount Input + Left Borderless Tick-Bar % Scrubber (native ETH default + silent WETH support) */}
          <div className="space-y-1.5">
            <div className="flex items-center justify-between font-mono text-[11px] text-[#7e8192]">
              <div className="flex items-center gap-1.5">
                <span>{tradeSide === "BUY" ? "Amount (ETH)" : `Amount (${sym})`}</span>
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
                title={
                  tradeSide === "BUY" && wethBal > 0
                    ? `Native ${fmtEthCompact(nativeEthBal)} ETH + ${fmtEthCompact(wethBal)} WETH (used automatically)`
                    : "Use 100% of available balance"
                }
              >
                Avail:{" "}
                <strong className="text-white">
                  {tradeSide === "BUY"
                    ? `${fmtEthCompact(nativeEthBal)} ETH`
                    : `${fmtNum(myTokenBalance, 4)} ${sym}`}
                </strong>
              </button>
            </div>

            <AmountScrubInput
              value={amountInput}
              onValueChange={handleAmountTextChange}
              percent={amountPct}
              onPercentChange={handleAmountPercentChange}
              unit={tradeSide === "BUY" ? "ETH" : sym}
              tone={tradeSide === "SELL" ? "sell" : "buy"}
            />
          </div>

          {/* Compact Trade Estimate */}
          {livePriceUsd && livePriceUsd > 0 && (
            <div className="space-y-1.5 pt-1 font-mono text-[11.5px] tabular-nums">
              <div className="flex items-center justify-between text-[#7e8192]">
                <span>Est. Price</span>
                <span className="text-[#e2e5ef]">{formattedPrice}</span>
              </div>
              {estOutput > 0 && (
                <div className="flex items-center justify-between text-[#7e8192]">
                  <span>Est. Receive</span>
                  <span className="text-white font-semibold">
                    {tradeSide === "BUY"
                      ? `${fmtNum(estOutput, 2)} ${sym}`
                      : `${fmtEthCompact(estOutput)} ETH`}
                  </span>
                </div>
              )}
            </div>
          )}

          {/* Primary Trade CTA */}
          <button
            type="button"
            disabled={swapBusy}
            onClick={() => void handleTradeSubmit()}
            className={`w-full h-11 rounded-[4px] font-mono text-[13px] font-bold tracking-[0.02em] cursor-pointer disabled:opacity-60 trade-cta-btn ${
              !walletAddress
                ? "trade-cta-connect"
                : tradeSide === "BUY"
                  ? "trade-cta-buy"
                  : "trade-cta-sell"
            }`}
          >
            <span className="relative z-10">
              {!walletAddress
                ? "Connect Wallet"
                : swapBusy
                  ? swapStatus || "Swapping..."
                  : tradeSide === "BUY"
                    ? `Buy ${sym}`
                    : `Sell ${sym}`}
            </span>
          </button>
        </div>

        {/* Pinned Bottom: Clean borderless Total Supply + Top 10 Concentration directly above Explorer / Faucet */}
        <div className="shrink-0 px-3.5 pb-3.5 pt-2 space-y-2.5 font-mono tabular-nums">
          <div className="space-y-1.5 text-[11.5px]">
            <div className="flex items-center justify-between">
              <span className="text-[#7e8192]">Total Supply</span>
              <span className="text-[#e2e5ef] font-medium">
                {fmtWholeSupply(token?.totalSupply)}
              </span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-[#7e8192]">Top 10 Concentration</span>
              <span className="text-[#e2e5ef] font-medium">
                {fmtConcentrationPct(token?.top10Pct)}
              </span>
            </div>
          </div>

          <div className="grid grid-cols-2 gap-2">
            <a
              href={token?.explorerUrl || `${explorerBase}/token/${tokenAddress}`}
              target="_blank"
              rel="noopener noreferrer"
              className="h-8 rounded-[4px] bg-white/[0.06] hover:bg-white/[0.11] border border-white/[0.1] text-[12px] font-medium text-white inline-flex items-center justify-center gap-1.5 transition-colors"
            >
              <span>Explorer</span>
              <ExternalLink className="w-3 h-3 opacity-80" />
            </a>
            <a
              href={faucetUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="h-8 rounded-[4px] bg-[#45f3ff]/12 hover:bg-[#45f3ff]/20 border border-[#45f3ff]/35 text-[12px] font-medium text-[#45f3ff] inline-flex items-center justify-center gap-1.5 transition-colors"
            >
              <span>Faucet</span>
              <ExternalLink className="w-3 h-3 opacity-80" />
            </a>
          </div>
        </div>
      </aside>
    </div>
  );
};
