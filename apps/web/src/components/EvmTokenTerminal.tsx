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
import { Check, ChevronLeft, ChevronRight, Copy, ExternalLink, Layers, Users } from "lucide-react";
import {
  api,
  type EvmIndexedCandle,
  type EvmIndexedHolder,
  type EvmIndexedPool,
  type EvmIndexedToken,
  type EvmIndexedTrade,
  type EvmIndexedTrader,
  type HealthResponse,
} from "../lib/api";
import { fmtAgo, fmtChange24h, fmtMarketPrice, fmtNum, fmtUsd, shortTraderAddr } from "../lib/format";
import { topicStream } from "../lib/stream";
import { HeaderOledWave } from "./HeaderOledWave";
import { MarketAvatar } from "./MarketAvatar";
import { TradeMarketsPanel, type TradeSelectorTab } from "./TradeMarketsPanel";

type EvmTF = "1m" | "5m" | "15m" | "1h" | "4h" | "1d";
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

interface EvmTokenTerminalProps {
  tokenAddress: string;
  perps: LighterPerpMarket[];
  spots: LighterSpotMarket[];
  onSelectCoreMarket: (marketId: number, kind: "PERP" | "SPOT") => void;
  onSelectEvmToken: (address: string) => void;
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

export const EvmTokenTerminal: React.FC<EvmTokenTerminalProps> = ({
  tokenAddress,
  perps,
  spots,
  onSelectCoreMarket,
  onSelectEvmToken,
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

  const [tf, setTf] = useState<EvmTF>("15m");
  const [bottomTab, setBottomTab] = useState<BottomTab>("trades");
  const [traderSort, setTraderSort] = useState<"pnl" | "volume">("pnl");
  const [loading, setLoading] = useState(true);
  const [copied, setCopied] = useState(false);

  const chartBoxRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);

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
      const [detail, trRes, hRes, tRes, info] = await Promise.all([
        api.evmTokenDetail(tokenAddress),
        api.evmTokenTrades(tokenAddress, 120).catch(() => ({ items: [] })),
        api.evmTokenHolders(tokenAddress, 60).catch(() => ({ items: [] })),
        api.evmTokenTraders(tokenAddress, traderSort, 60).catch(() => ({ items: [] })),
        api.devnetInfo().catch(() => null),
      ]);
      setToken(detail.token);
      setPools(detail.pools ?? []);
      setTrades(trRes.items ?? []);
      setHolders(hRes.items ?? []);
      setTraders(tRes.items ?? []);
      if (info) setDevnetInfo(info);
    } catch {
      // keep previous state if transient error
    } finally {
      setLoading(false);
    }
  }, [tokenAddress, traderSort]);

  useEffect(() => {
    void loadTokenData();
  }, [loadTokenData]);

  useEffect(() => {
    let alive = true;
    api
      .evmTokenCandles(tokenAddress, tf, 500)
      .then((res) => {
        if (alive) setCandles(res.items ?? []);
      })
      .catch(() => {
        if (alive) setCandles([]);
      });
    return () => {
      alive = false;
    };
  }, [tokenAddress, tf]);

  // Pure push SSE subscription for live blocks, token price updates, and incoming DEX swaps!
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
          // Update active candle bucket in-place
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
          // Refresh holders & traders projections cleanly on real swap
          void Promise.all([
            api.evmTokenHolders(tokenAddress, 60).then((r) => setHolders(r.items ?? [])).catch(() => {}),
            api.evmTokenTraders(tokenAddress, traderSort, 60).then((r) => setTraders(r.items ?? [])).catch(() => {}),
          ]);
        }
      }
    });
  }, [tokenAddress, tf, traderSort]);

  // Initialize Lightweight Chart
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
      priceFormat: { type: "price", precision: 6, minMove: 0.000001 },
    });
    const vSeries = chart.addSeries(HistogramSeries, {
      priceFormat: { type: "volume" },
      priceScaleId: "",
      lastValueVisible: false,
      priceLineVisible: false,
    });
    vSeries.priceScale().applyOptions({ scaleMargins: { top: 0.82, bottom: 0 } });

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
      ro.disconnect();
      chart.remove();
      chartRef.current = null;
      candleSeriesRef.current = null;
      volSeriesRef.current = null;
    };
  }, [tokenAddress]);

  // Push candles into chart whenever candles change
  useEffect(() => {
    const cs = candleSeriesRef.current;
    const vs = volSeriesRef.current;
    if (!cs || !vs) return;
    if (candles.length === 0) {
      cs.setData([]);
      vs.setData([]);
      return;
    }
    const samplePx = candles[candles.length - 1]?.c ?? 1;
    const prec = samplePx < 0.01 ? 6 : samplePx < 1 ? 5 : samplePx < 100 ? 4 : 2;
    cs.applyOptions({
      priceFormat: { type: "price", precision: prec, minMove: Math.pow(10, -prec) },
    });

    const cData: CandlestickData<UTCTimestamp>[] = candles.map((c) => ({
      time: Math.floor(c.t / 1000) as UTCTimestamp,
      open: c.o,
      high: c.h,
      low: c.l,
      close: c.c,
    }));
    const vData = candles.map((c) => ({
      time: Math.floor(c.t / 1000) as UTCTimestamp,
      value: c.v,
      color: c.c >= c.o ? "rgba(60, 255, 178, 0.24)" : "rgba(255, 102, 120, 0.28)",
    }));
    cs.setData(cData);
    vs.setData(vData);
    chartRef.current?.timeScale().fitContent();
  }, [candles]);

  const handleCopyAddress = () => {
    const addr = token?.address || tokenAddress;
    void navigator.clipboard?.writeText(addr);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1400);
  };

  const change24h = token?.change24hPct ?? 0;
  const formattedPrice = fmtCompactPrice(token?.priceUsd);
  const buys24 = token?.buys24h ?? 0;
  const sells24 = token?.sells24h ?? 0;
  const totalTx24 = buys24 + sells24;
  const buyPct = totalTx24 > 0 ? Math.round((buys24 / totalTx24) * 100) : 50;
  const explorerBase = devnetInfo?.explorerUrl || "https://evm-explorer.devnet.lighterevm.axiom.xyz";
  const faucetUrl = devnetInfo?.faucetUrl || "https://faucet.devnet.lighterevm.axiom.xyz";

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
                <div className="flex items-center gap-2.5 min-w-0">
                  <MarketAvatar
                    symbol={token?.symbol || "EVM"}
                    kind="SPOT"
                    baseSymbol={token?.symbol || "EVM"}
                    size={32}
                    priority
                  />
                  <div className="min-w-0 leading-none">
                    <div className="flex items-center gap-2">
                      <span className="font-mono text-[17px] font-bold tracking-[-0.02em] text-white truncate">
                        {token?.symbol || shortTraderAddr(tokenAddress)}
                      </span>
                      <span className="font-mono text-[9.5px] uppercase tracking-[0.06em] px-1.5 py-0.5 rounded-[3px] bg-[#45f3ff]/12 text-[#45f3ff] border border-[#45f3ff]/25 shrink-0">
                        EVM Devnet
                      </span>
                    </div>
                    <div className="flex items-center gap-1.5 mt-1 text-[11px] text-[#8a8f9e] font-mono">
                      <span className="truncate max-w-[140px]">{token?.name || "Loading..."}</span>
                      <button
                        type="button"
                        onClick={handleCopyAddress}
                        title="Copy contract address"
                        className="inline-flex items-center gap-1 text-[#6d7184] hover:text-white transition-colors cursor-pointer"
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
                        title="View on Lighter EVM Devnet Explorer"
                        className="text-[#6d7184] hover:text-white transition-colors"
                      >
                        <ExternalLink className="w-3 h-3" />
                      </a>
                    </div>
                  </div>
                </div>

                {/* Right Stats Strip */}
                <div className="flex items-center overflow-x-auto whitespace-nowrap [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
                  <div className="hidden md:flex items-center font-mono tabular-nums">
                    <div className="w-[74px] 2xl:w-[82px] shrink-0">
                      <div className="text-[10px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        Market Cap
                      </div>
                      <div className="text-[12.5px] 2xl:text-[13px] font-semibold text-[#e2e5ef] mt-0.5">
                        {token?.marketCapUsd && token.marketCapUsd > 0 ? fmtUsd(token.marketCapUsd, true) : "—"}
                      </div>
                    </div>

                    <div aria-hidden="true" className="mx-2.5 2xl:mx-3.5 h-7 w-px bg-white/[0.08] shrink-0" />

                    <div className="w-[70px] 2xl:w-[78px] shrink-0">
                      <div className="text-[10px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        Liquidity
                      </div>
                      <div className="text-[12.5px] 2xl:text-[13px] font-semibold text-[#e2e5ef] mt-0.5">
                        {token && token.liquidityUsd > 0 ? fmtUsd(token.liquidityUsd, true) : "—"}
                      </div>
                    </div>

                    <div aria-hidden="true" className="mx-2.5 2xl:mx-3.5 h-7 w-px bg-white/[0.08] shrink-0" />

                    <div className="w-[62px] 2xl:w-[68px] shrink-0">
                      <div className="text-[10px] 2xl:text-[10.5px] text-[#6d7184] tracking-[0.04em] uppercase">
                        Holders
                      </div>
                      <div className="text-[12.5px] 2xl:text-[13px] font-semibold text-[#e2e5ef] mt-0.5">
                        {token ? token.holdersCount.toLocaleString("en-US") : "—"}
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
                        {token?.priceUsd ? fmtChange24h(change24h) : "—"}
                      </div>
                    </div>

                    <div aria-hidden="true" className="ml-2 mr-1 2xl:ml-2.5 2xl:mr-1.5 h-7 w-px bg-white/[0.08] shrink-0" />
                  </div>

                  <div className={`${priceSlotWidthClass} text-right font-mono tabular-nums shrink-0`}>
                    <div className="text-[21px] sm:text-[22px] 2xl:text-[26px] font-bold tracking-[-0.03em] leading-none text-white [text-shadow:0_1px_10px_rgba(6,6,12,0.95)]">
                      {formattedPrice}
                    </div>
                  </div>
                </div>
              </div>
            </div>

            {/* TIMEFRAME BAR */}
            <div className="shrink-0 h-9 px-3 border-b border-white/[0.06] bg-[#080910] flex items-center justify-between gap-2">
              <div className="flex items-center gap-0.5 font-mono text-[11.5px]">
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

              <div className="flex items-center gap-3 font-mono text-[11px] text-[#7e8192] tabular-nums">
                {pools[0] && (
                  <span>
                    Pool: <strong className="text-[#c7cbd6]">{pools[0].dexType}</strong>{" "}
                    {pools[0].token0Symbol}/{pools[0].token1Symbol}
                  </span>
                )}
                <span>
                  Trades: <strong className="text-white">{token?.tradesTotal ?? 0}</strong>
                </span>
              </div>
            </div>

            {/* CHART CANVAS */}
            <div className="flex-1 min-h-[210px] relative bg-[#06060c]">
              <div ref={chartBoxRef} className="absolute inset-0" />
              {!loading && candles.length === 0 && (
                <div className="absolute inset-0 flex flex-col items-center justify-center gap-1.5 pointer-events-none text-center px-6">
                  <span className="font-mono text-[12px] font-medium text-[#a9aec0]">
                    {pools.length > 0
                      ? "No swap candles recorded in this timeframe yet"
                      : "No active DEX liquidity pool indexed for this token yet"}
                  </span>
                  <span className="font-mono text-[11px] text-[#666a7c]">
                    Live WSS indexer is subscribed — new swaps appear automatically
                  </span>
                </div>
              )}
            </div>
          </div>
        </div>

        {/* BOTTOM ANALYTICS DOCK: Trades | Holders | Top Traders | Pools */}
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
                Trades ({trades.length})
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
                Top Traders ({traders.length})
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
                      <td className="py-1.5 px-2 text-white">{fmtMarketPrice(tr.priceUsd)}</td>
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
                          aria-label="View transaction on Lighter EVM Explorer"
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
                        No indexed DEX swaps for this token yet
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
                        No indexed holders yet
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
                        No trader history indexed yet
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
                        No DEX pools indexed for this token yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>

      {/* RIGHT TOKEN INTELLIGENCE RAIL */}
      <aside className="w-full lg:w-[320px] xl:w-[340px] shrink-0 border-t lg:border-t-0 lg:border-l border-white/[0.07] bg-[#090a10] flex flex-col min-h-0 overflow-hidden">
        <div className="flex-1 min-h-0 overflow-y-auto p-3.5 flex flex-col gap-3.5 font-mono">
          <div className="flex items-center justify-between border-b border-white/[0.07] pb-2.5">
            <div className="flex items-center gap-2">
              <span
                className={`w-2 h-2 rounded-full ${
                  devnetInfo?.wsConnected ? "bg-[#3cffb2]" : "bg-[#45f3ff]"
                }`}
              />
              <span className="text-[12px] font-semibold text-white">EVM Devnet Indexer</span>
            </div>
            <span className="text-[10.5px] text-[#45f3ff] tabular-nums">
              {devnetInfo?.latestBlock ? `#${devnetInfo.latestBlock.toLocaleString("en-US")}` : "WSS Live"}
            </span>
          </div>

          {/* 24h Buy / Sell Flow */}
          <div className="rounded-[4px] border border-white/[0.07] bg-[#0b0d15] p-3 space-y-2 tabular-nums">
            <div className="flex items-center justify-between text-[11px]">
              <span className="text-[#6d7184] uppercase">24h Volume</span>
              <span className="text-white font-semibold">
                {fmtUsd(token?.volume24hUsd ?? 0, true)}
              </span>
            </div>
            <div className="h-1.5 rounded-full overflow-hidden bg-white/[0.08] flex">
              <div className="bg-[#3cffb2] h-full" style={{ width: `${buyPct}%` }} />
              <div className="bg-[#ff6678] h-full" style={{ width: `${100 - buyPct}%` }} />
            </div>
            <div className="flex items-center justify-between text-[10.5px]">
              <span className="text-[#3cffb2]">{buys24} Buys</span>
              <span className="text-[#ff6678]">{sells24} Sells</span>
            </div>
          </div>

          {/* On-Chain Tokenomics */}
          <div className="rounded-[4px] border border-white/[0.07] bg-[#0b0d15] p-3 space-y-2 text-[11.5px] tabular-nums">
            <div className="flex items-center gap-1.5 text-[10.5px] uppercase tracking-[0.06em] text-[#6d7184] pb-1 border-b border-white/[0.06]">
              <Layers className="w-3.5 h-3.5 text-[#45f3ff]" />
              <span>On-Chain Metrics</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-[#7e8192]">Total Supply</span>
              <span className="text-[#d5d8e2]">
                {token && token.totalSupply > 0 ? fmtNum(token.totalSupply, 2) : "—"}
              </span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-[#7e8192]">Decimals</span>
              <span className="text-[#d5d8e2]">{token?.decimals ?? 18}</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-[#7e8192] inline-flex items-center gap-1">
                <Users className="w-3 h-3" /> Holders
              </span>
              <span className="text-white font-medium">
                {token ? token.holdersCount.toLocaleString("en-US") : "—"}
              </span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-[#7e8192]">Top 10 Concentration</span>
              <span className="text-[#d5d8e2]">
                {token ? `${token.top10Pct.toFixed(1)}%` : "—"}
              </span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-[#7e8192]">Indexed Swaps</span>
              <span className="text-white">{token?.tradesTotal ?? 0}</span>
            </div>
          </div>

          {/* Quick Actions */}
          <div className="grid grid-cols-2 gap-2">
            <a
              href={token?.explorerUrl || `${explorerBase}/token/${tokenAddress}`}
              target="_blank"
              rel="noopener noreferrer"
              className="h-9 rounded-[4px] bg-white/[0.06] hover:bg-white/[0.11] border border-white/[0.1] text-[12px] font-medium text-white inline-flex items-center justify-center gap-1.5 transition-colors"
            >
              <span>Explorer</span>
              <ExternalLink className="w-3.5 h-3.5 opacity-80" />
            </a>
            <a
              href={faucetUrl}
              target="_blank"
              rel="noopener noreferrer"
              className="h-9 rounded-[4px] bg-[#45f3ff]/12 hover:bg-[#45f3ff]/20 border border-[#45f3ff]/35 text-[12px] font-medium text-[#45f3ff] inline-flex items-center justify-center gap-1.5 transition-colors"
            >
              <span>Faucet</span>
              <ExternalLink className="w-3.5 h-3.5 opacity-80" />
            </a>
          </div>
        </div>

        <div className="shrink-0 border-t border-white/[0.07] bg-[#07080e] px-3.5 py-3 font-mono text-[11px] text-[#7e8192] flex items-center justify-between">
          <span>Chain ID {devnetInfo?.chainId ?? 19529}</span>
          <span className="text-[#3cffb2]">PostgreSQL · WSS</span>
        </div>
      </aside>
    </div>
  );
};
