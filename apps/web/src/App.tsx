import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type {
  LaunchDetail,
  LaunchMode,
  LighterPerpMarket,
  LighterSpotMarket,
} from "@lighter-pad/shared";
import { BridgeModal } from "./components/BridgeModal";
import { ConnectWalletModal } from "./components/ConnectWalletModal";
import { CoreMarketTerminal } from "./components/CoreMarketTerminal";
import { EvmTokenTerminal } from "./components/EvmTokenTerminal";
import { IgnitionBanner } from "./components/IgnitionBanner";
import { LaunchStudio } from "./components/LaunchStudio";
import type { MatrixPulseSignal } from "./components/LighterMatrixCanvas";
import { LiveTradeStrip, type TapeEntry } from "./components/LiveTradeStrip";
import {
  hydrateWebAvatarBundle,
  preloadMarketAvatars,
  type MarketAvatarDescriptor,
} from "./components/MarketAvatar";
import {
  MarketsTerminal,
  type GradFilter,
  type LaunchCategoryFilter,
  type MarketSortOption,
  type QuickBuyPreset,
  type RowFlashState,
} from "./components/MarketsTerminal";
import { DotMatrixIcon } from "./components/DotMatrixIcon";
import { SplitPrice } from "./components/SplitPrice";
import { ToastStack, type ToastItem, type ToastKind } from "./components/ToastStack";
import { TokenTerminal } from "./components/TokenTerminal";
import { api, type HealthResponse, type LaunchListItem, type WebSessionStatus } from "./lib/api";
import {
  prefetchMarketBundle,
  prefetchMarketCandles,
  prefetchMarketDetail,
} from "./lib/candleCache";
import { fmtNum, fmtUsd, shortAddr } from "./lib/format";
import { topicStream } from "./lib/stream";
import {
  disconnectActiveWallet,
  ensureWebTradingSession,
  hasTelegramWebAppAuth,
  initWalletDiscovery,
  personalSign,
  subscribeAccountsChanged,
} from "./lib/webWallet";

type View = "MARKETS" | "TOKEN" | "CORE_TERMINAL" | "EVM_TERMINAL";

const LEGACY_DEMO_WALLET = "0x71c7656ec7ab88b098defb751b7401b5f6d8976f";
const BAR_CONTAINER = "w-full px-3";
const PINNED_FOOTER_SYMBOLS = ["LIT", "BTC", "ETH"] as const;
const DEFAULT_TRADE_SYMBOL = "BTC";
const DEFAULT_TRADE_MARKET_ID = 1;
const MARKETS_SNAP_KEY = "lf_markets_snap_v1";
const MARKETS_SNAP_MAX_AGE_MS = 10 * 60 * 1000;

// Kick off synchronous localStorage hydration + single ETag fetch for ALL 227+ market avatars immediately on boot
void hydrateWebAvatarBundle();

function loadCachedMarketsSnap(): { perps: LighterPerpMarket[]; spots: LighterSpotMarket[] } {
  try {
    const raw = localStorage.getItem(MARKETS_SNAP_KEY);
    if (!raw) return { perps: [], spots: [] };
    const parsed = JSON.parse(raw) as {
      ts?: number;
      perps?: LighterPerpMarket[];
      spots?: LighterSpotMarket[];
    };
    if (
      parsed &&
      typeof parsed.ts === "number" &&
      Date.now() - parsed.ts < MARKETS_SNAP_MAX_AGE_MS &&
      Array.isArray(parsed.perps) &&
      Array.isArray(parsed.spots)
    ) {
      return { perps: parsed.perps, spots: parsed.spots };
    }
  } catch {
    // ignore corrupt snapshot
  }
  return { perps: [], spots: [] };
}

function saveCachedMarketsSnap(perps: LighterPerpMarket[], spots: LighterSpotMarket[]): void {
  try {
    localStorage.setItem(MARKETS_SNAP_KEY, JSON.stringify({ ts: Date.now(), perps, spots }));
  } catch {
    // ignore quota errors
  }
}

function parseTokenRouteFromPathname(pathname: string): string | null {
  const seg = pathname.replace(/^\/+|\/+$/g, "");
  if (/^0x[a-fA-F0-9]{6,}$/.test(seg) || /^lnch_[a-zA-Z0-9_-]+$/.test(seg)) {
    return seg;
  }
  return null;
}

interface ParsedCoreRoute {
  kind: "PERP" | "SPOT";
  symbol: string;
  marketId?: number;
}

function buildCanonicalTradePath(kind: "PERP" | "SPOT", symbol: string, quote = "USDC"): string {
  const cleanSym = encodeURIComponent(symbol.trim());
  if (kind === "SPOT") {
    const cleanQuote = encodeURIComponent((quote || "USDC").trim());
    return `/trade/${cleanSym}/${cleanQuote}`;
  }
  return `/trade/${cleanSym}`;
}

function parseEvmTradeRoute(pathname: string): string | null {
  const parts = pathname
    .replace(/^\/+|\/+$/g, "")
    .split("/")
    .filter(Boolean);
  if (parts.length === 3 && parts[0].toLowerCase() === "trade" && parts[1].toLowerCase() === "evm" && parts[2]) {
    return decodeURIComponent(parts[2]);
  }
  return null;
}

function parseCoreMarketRoute(pathname: string, search = ""): ParsedCoreRoute | null {
  const parts = pathname
    .replace(/^\/+|\/+$/g, "")
    .split("/")
    .filter(Boolean);

  if (parts.length === 1 && parts[0].toLowerCase() === "trade") {
    return { kind: "PERP", symbol: DEFAULT_TRADE_SYMBOL, marketId: DEFAULT_TRADE_MARKET_ID };
  }
  if (parts.length === 2 && parts[0].toLowerCase() === "trade") {
    const seg = decodeURIComponent(parts[1]);
    const lower = seg.toLowerCase();
    if (lower === "perp" || lower === "perps") {
      return { kind: "PERP", symbol: DEFAULT_TRADE_SYMBOL, marketId: DEFAULT_TRADE_MARKET_ID };
    }
    if (lower === "spot") {
      return { kind: "SPOT", symbol: "LIT" };
    }
    return { kind: "PERP", symbol: seg.toUpperCase() };
  }
  if (parts.length === 3 && parts[0].toLowerCase() === "trade") {
    const seg1 = decodeURIComponent(parts[1]);
    const seg2 = decodeURIComponent(parts[2]);
    const lower1 = seg1.toLowerCase();
    // Legacy aliases: /trade/perp/:symbol and /trade/spot/:symbol
    if (lower1 === "perp" || lower1 === "perps") {
      return { kind: "PERP", symbol: seg2.toUpperCase() };
    }
    if (lower1 === "spot") {
      return { kind: "SPOT", symbol: seg2.toUpperCase() };
    }
    // Canonical Spot route: /trade/{BASE}/{QUOTE} (e.g. /trade/LIT/USDC)
    return { kind: "SPOT", symbol: seg1.toUpperCase() };
  }
  if (parts.length === 2 && (parts[0].toLowerCase() === "perp" || parts[0].toLowerCase() === "spot") && parts[1]) {
    return {
      kind: parts[0].toLowerCase() === "spot" ? "SPOT" : "PERP",
      symbol: decodeURIComponent(parts[1]).toUpperCase(),
    };
  }

  if (search) {
    const sp = new URLSearchParams(search);
    const mStr = sp.get("market");
    const kindParam = (sp.get("kind") || "").toLowerCase();
    const symParam = (sp.get("sym") || "").trim().toUpperCase();
    if (mStr || symParam) {
      const mid = mStr ? Number.parseInt(mStr, 10) : NaN;
      return {
        kind: kindParam === "spot" ? "SPOT" : "PERP",
        symbol: symParam || DEFAULT_TRADE_SYMBOL,
        marketId: Number.isFinite(mid) && mid >= 0 ? mid : undefined,
      };
    }
  }

  return null;
}

function isTokenGraduated(item: LaunchListItem): boolean {
  return item.graduated || (item.realUsdcReserve / Math.max(1, item.graduationTargetUsdc)) * 100 >= 100;
}

export const App: React.FC = () => {
  const initialRouteParam =
    typeof window !== "undefined" ? parseTokenRouteFromPathname(window.location.pathname) : null;
  const initialEvmRoute =
    typeof window !== "undefined" ? parseEvmTradeRoute(window.location.pathname) : null;
  const initialCoreRoute =
    typeof window !== "undefined" && !initialEvmRoute
      ? parseCoreMarketRoute(window.location.pathname, window.location.search)
      : null;
  const initialView: View = initialRouteParam
    ? "TOKEN"
    : initialEvmRoute
      ? "EVM_TERMINAL"
      : initialCoreRoute
        ? "CORE_TERMINAL"
        : "MARKETS";
  const initialMarketsSnap = useMemo(() => loadCachedMarketsSnap(), []);

  const [view, setView] = useState<View>(initialView);
  const [selectedEvmAddress, setSelectedEvmAddress] = useState<string | null>(initialEvmRoute);
  const [routeTokenParam, setRouteTokenParam] = useState<string | null>(initialRouteParam);
  const [routeCoreParam, setRouteCoreParam] = useState<ParsedCoreRoute | null>(
    initialCoreRoute,
  );
  const [selectedCoreMarket, setSelectedCoreMarket] = useState<{
    marketId: number;
    kind: "PERP" | "SPOT";
  } | null>(() => {
    if (!initialCoreRoute) return null;
    if (initialCoreRoute.marketId !== undefined) {
      return { marketId: initialCoreRoute.marketId, kind: initialCoreRoute.kind };
    }
    if (initialCoreRoute.kind === "SPOT") {
      const s = initialMarketsSnap.spots.find(
        (x) =>
          x.baseSymbol.toUpperCase() === initialCoreRoute.symbol ||
          x.symbol.toUpperCase() === initialCoreRoute.symbol,
      );
      if (s) return { marketId: s.marketId, kind: "SPOT" };
    } else {
      const p = initialMarketsSnap.perps.find(
        (x) => x.symbol.toUpperCase() === initialCoreRoute.symbol,
      );
      if (p) return { marketId: p.marketId, kind: "PERP" };
    }
    return null;
  });
  const [bridgeOpen, setBridgeOpen] = useState(false);
  const [launchOpen, setLaunchOpen] = useState(false);
  const [walletModalOpen, setWalletModalOpen] = useState(false);
  const [selectedLaunchId, setSelectedLaunchId] = useState<string | null>(null);
  const [launchInitialMode, setLaunchInitialMode] = useState<LaunchMode>("EVM_PERP_BACKED");
  const [walletAddress, setWalletAddress] = useState<string | null>(() => {
    const saved = localStorage.getItem("lighterpad_wallet");
    if (!saved || saved.toLowerCase() === LEGACY_DEMO_WALLET) {
      localStorage.removeItem("lighterpad_wallet");
      return null;
    }
    return saved;
  });
  const [webSession, setWebSession] = useState<WebSessionStatus | null>(null);
  const [authorizingSession, setAuthorizingSession] = useState(false);

  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [perps, setPerps] = useState<LighterPerpMarket[]>(initialMarketsSnap.perps);
  const [spots, setSpots] = useState<LighterSpotMarket[]>(initialMarketsSnap.spots);
  const [launches, setLaunches] = useState<LaunchListItem[]>([]);
  const [priceChanges, setPriceChanges] = useState<Record<string, number>>({});
  const [tape, setTape] = useState<TapeEntry[]>([]);

  const [categoryFilter, setCategoryFilter] = useState<LaunchCategoryFilter>("ALL");
  const [gradFilter, setGradFilter] = useState<GradFilter>("ALL");
  const [sortBy, setSortBy] = useState<MarketSortOption>("mcap");
  const [search, setSearch] = useState("");
  const [quickPreset, setQuickPreset] = useState<QuickBuyPreset>(() => {
    const saved = Number(localStorage.getItem("lighterpad_quick_buy"));
    return Number.isFinite(saved) && saved > 0 ? saved : 250;
  });

  const handleQuickPresetChange = useCallback((next: QuickBuyPreset) => {
    if (!Number.isFinite(next) || next <= 0) return;
    setQuickPreset(next);
    localStorage.setItem("lighterpad_quick_buy", String(next));
  }, []);
  const [loading, setLoading] = useState(true);

  const [matrixPulse, setMatrixPulse] = useState<MatrixPulseSignal | null>(null);
  const [flashRow, setFlashRow] = useState<RowFlashState | null>(null);
  const [busyLaunchId, setBusyLaunchId] = useState<string | null>(null);
  const [toasts, setToasts] = useState<ToastItem[]>([]);

  const pulseCounterRef = useRef(0);
  const hydratedRef = useRef(false);
  const recentLocalTradeAtRef = useRef<number>(0);
  const toastSeqRef = useRef(0);
  const lastToastExitAtRef = useRef(0);
  const toastTimersRef = useRef<Map<string, number>>(new Map());
  const perpsRef = useRef<LighterPerpMarket[]>(perps);
  const spotsRef = useRef<LighterSpotMarket[]>(spots);
  perpsRef.current = perps;
  spotsRef.current = spots;

  const firePulse = useCallback((color: MatrixPulseSignal["color"] = "cyan") => {
    pulseCounterRef.current += 1;
    setMatrixPulse({ id: pulseCounterRef.current, color });
  }, []);

  const triggerRowFlash = useCallback((id: string, side: RowFlashState["side"]) => {
    setFlashRow({ id, side, nonce: Date.now() });
  }, []);

  const dismissToast = useCallback((id: string) => {
    const existing = toastTimersRef.current.get(id);
    if (existing !== undefined) {
      window.clearTimeout(existing);
      toastTimersRef.current.delete(id);
    }

    setToasts((prev) => prev.map((t) => (t.id === id ? { ...t, exiting: true } : t)));

    if (!toastTimersRef.current.has(`${id}:rm`)) {
      const removeTimer = window.setTimeout(() => {
        toastTimersRef.current.delete(`${id}:rm`);
        setToasts((prev) => prev.filter((t) => t.id !== id));
      }, 230);
      toastTimersRef.current.set(`${id}:rm`, removeTimer);
    }
  }, []);

  const showToast = useCallback(
    (text: string, kind: ToastKind = "ok") => {
      const now = Date.now();
      const BASE_LIFETIME_MS = 3_400;
      const EXIT_CADENCE_MS = 380;
      const MAX_VISIBLE = 5;

      const exitAt = Math.max(now + BASE_LIFETIME_MS, lastToastExitAtRef.current + EXIT_CADENCE_MS);
      lastToastExitAtRef.current = exitAt;
      const durationMs = exitAt - now;

      toastSeqRef.current += 1;
      const id = `toast-${now}-${toastSeqRef.current}`;

      setToasts((prev) => {
        const next: ToastItem[] = [...prev, { id, kind, text, durationMs }];
        const active = next.filter((t) => !t.exiting);
        if (active.length > MAX_VISIBLE) {
          const overflowIds = active.slice(0, active.length - MAX_VISIBLE).map((t) => t.id);
          for (const oid of overflowIds) {
            const tmr = toastTimersRef.current.get(oid);
            if (tmr !== undefined) {
              window.clearTimeout(tmr);
              toastTimersRef.current.delete(oid);
            }
            if (!toastTimersRef.current.has(`${oid}:rm`)) {
              const rm = window.setTimeout(() => {
                toastTimersRef.current.delete(`${oid}:rm`);
                setToasts((cur) => cur.filter((x) => x.id !== oid));
              }, 230);
              toastTimersRef.current.set(`${oid}:rm`, rm);
            }
          }
          const overflowSet = new Set(overflowIds);
          return next.map((t) => (overflowSet.has(t.id) ? { ...t, exiting: true } : t));
        }
        return next;
      });

      const timer = window.setTimeout(() => {
        dismissToast(id);
      }, durationMs);
      toastTimersRef.current.set(id, timer);
    },
    [dismissToast],
  );

  useEffect(() => {
    const timers = toastTimersRef.current;
    return () => {
      for (const tmr of timers.values()) {
        window.clearTimeout(tmr);
      }
      timers.clear();
    };
  }, []);

  const hydrateDetails = useCallback(async (items: LaunchListItem[]) => {
    if (items.length === 0) return;
    const subset = items.slice(0, 12);
    const results = await Promise.allSettled(subset.map((it) => api.getLaunch(it.id)));

    const nextChanges: Record<string, number> = {};
    const collectedTrades: TapeEntry[] = [];

    for (const res of results) {
      if (res.status !== "fulfilled") continue;
      const d = res.value;
      if (d.priceSeries && d.priceSeries.length >= 2) {
        const first = d.priceSeries[0].priceUsdc;
        const last = d.priceSeries[d.priceSeries.length - 1].priceUsdc;
        if (first > 0) {
          nextChanges[d.id] = ((last - first) / first) * 100;
        }
      }
      if (!hydratedRef.current) {
        for (const tr of (d.recentTrades || []).slice(0, 5)) {
          collectedTrades.push({
            id: tr.id,
            launchId: d.id,
            side: tr.side,
            symbol: d.symbol,
            amountLabel: fmtUsd(tr.usdcAmount, true),
            actor: tr.traderAddress,
            ts: tr.createdAt,
            fresh: false,
          });
        }
      }
    }

    if (Object.keys(nextChanges).length > 0) {
      setPriceChanges((prev) => ({ ...prev, ...nextChanges }));
    }

    if (!hydratedRef.current && collectedTrades.length > 0) {
      hydratedRef.current = true;
      collectedTrades.sort((a, b) => b.ts - a.ts);
      setTape((prev) => (prev.length > 0 ? prev : collectedTrades.slice(0, 12)));
    }
  }, []);

  const loadAll = useCallback(async () => {
    // Decoupled backend-first hydration: never block trading UI on health or launches!
    const marketsPromise = api
      .markets()
      .then((m) => {
        setPerps(m.perps);
        setSpots(m.spots);
        saveCachedMarketsSnap(m.perps, m.spots);

        // Ensure any markets missing from the single 56x56 bundle still preload cleanly
        const sortedPerps = [...m.perps].sort((a, b) => b.dailyQuoteVolume - a.dailyQuoteVolume);
        const sortedSpots = [...m.spots].sort((a, b) => b.dailyQuoteVolume - a.dailyQuoteVolume);
        const spotAvatars: MarketAvatarDescriptor[] = sortedSpots.map((s) => ({
          symbol: s.symbol,
          kind: "SPOT",
          baseSymbol: s.baseSymbol,
          quoteSymbol: s.quoteSymbol || "USDC",
        }));
        const perpAvatars: MarketAvatarDescriptor[] = sortedPerps.map((p) => ({
          symbol: p.symbol,
          kind: "PERP",
          baseSymbol: p.symbol,
          quoteSymbol: "USDC",
        }));
        preloadMarketAvatars([...perpAvatars.slice(0, 48), ...spotAvatars], true);
        if (perpAvatars.length > 48) {
          preloadMarketAvatars(perpAvatars.slice(48), false);
        }

        // Pre-warm candles for top 3 volume markets + order books for top 6 volume markets
        if (sortedPerps.length > 0) {
          for (const p of sortedPerps.slice(0, 3)) {
            prefetchMarketCandles(p.marketId, "15m", 500);
          }
          for (const p of sortedPerps.slice(0, 6)) {
            prefetchMarketDetail(p.marketId);
          }
        }
      })
      .catch(() => {});

    const launchesPromise = api
      .listLaunches()
      .then((l) => {
        setLaunches(l.items);
        if (l.items.length > 0) {
          if (initialView === "MARKETS") {
            void hydrateDetails(l.items);
          } else {
            window.setTimeout(() => void hydrateDetails(l.items), 1500);
          }
        }
      })
      .catch(() => {})
      .finally(() => {
        setLoading(false);
      });

    // Non-blocking health check (header/footer status only)
    void api
      .health()
      .then((h) => setHealth(h))
      .catch(() => {});

    await Promise.all([marketsPromise, launchesPromise]);
  }, [hydrateDetails]);

  useEffect(() => {
    if (initialCoreRoute?.symbol) {
      preloadMarketAvatars(
        [{ symbol: initialCoreRoute.symbol, kind: initialCoreRoute.kind }],
        true,
      );
    }
    if (initialCoreRoute?.marketId !== undefined) {
      // Kick off 15m chart, all-TF bundle & live order book immediately on mount in parallel
      prefetchMarketCandles(initialCoreRoute.marketId, "15m", 500);
      prefetchMarketBundle(initialCoreRoute.marketId, 400);
      prefetchMarketDetail(initialCoreRoute.marketId);
    }
    void loadAll();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [loadAll]);

  // Live Push-Only Subscription Stream (zero polling!)
  useEffect(() => {
    const topics = ["launches", "markets"];
    if (walletAddress) {
      topics.push(`wallet:${walletAddress.toLowerCase()}`);
    }
    return topicStream.subscribe(topics, (parsed) => {
      const payload = (parsed.payload ?? {}) as Record<string, unknown>;
      const ts = typeof parsed.ts === "number" ? parsed.ts : Date.now();
      const isEchoOfLocalQuickBuy = Date.now() - recentLocalTradeAtRef.current < 1_500;

      if (parsed.type === "MARKET_STATS") {
        const upPerps = payload.perps as LighterPerpMarket[] | undefined;
        const upSpots = payload.spots as LighterSpotMarket[] | undefined;
        if (Array.isArray(upPerps) && upPerps.length > 0) {
          const byId = new Map(upPerps.map((p) => [p.marketId, p]));
          setPerps((prev) => {
            if (prev.length === 0) return upPerps;
            const seen = new Set<number>();
            const merged = prev.map((p) => {
              seen.add(p.marketId);
              return byId.get(p.marketId) ?? p;
            });
            for (const p of upPerps) {
              if (!seen.has(p.marketId)) merged.push(p);
            }
            return merged;
          });
        }
        if (Array.isArray(upSpots) && upSpots.length > 0) {
          const byId = new Map(upSpots.map((s) => [s.marketId, s]));
          setSpots((prev) => {
            if (prev.length === 0) return upSpots;
            const seen = new Set<number>();
            const merged = prev.map((s) => {
              seen.add(s.marketId);
              return byId.get(s.marketId) ?? s;
            });
            for (const s of upSpots) {
              if (!seen.has(s.marketId)) merged.push(s);
            }
            return merged;
          });
        }
        return;
      }

      if (parsed.type === "TRADE_EXECUTED") {
        const launchId = String(payload.launchId ?? "");
        const symbol = String(payload.symbol ?? "TOKEN");
        const side = payload.side === "SELL" ? "SELL" : "BUY";
        const usdcAmount = Number(payload.usdcAmount ?? 0);
        const nextPrice = Number(payload.priceUsdc ?? 0);
        const nextMcap = Number(payload.marketCapUsdc ?? 0);

        if (launchId && nextPrice > 0) {
          setLaunches((prev) =>
            prev.map((item) =>
              item.id === launchId
                ? {
                    ...item,
                    priceUsdc: nextPrice,
                    marketCapUsdc: nextMcap > 0 ? nextMcap : item.marketCapUsdc,
                    volume24hUsdc: item.volume24hUsdc + (isEchoOfLocalQuickBuy ? 0 : usdcAmount),
                    tradesCount: item.tradesCount + (isEchoOfLocalQuickBuy ? 0 : 1),
                  }
                : item,
            ),
          );
        }

        if (!isEchoOfLocalQuickBuy) {
          firePulse(side === "BUY" ? "cyan" : "sell");
          if (launchId) triggerRowFlash(launchId, side);
          setTape((prev) => [
            {
              id: `sse-${ts}-${Math.random().toString(36).slice(2, 6)}`,
              launchId: launchId || undefined,
              side,
              symbol,
              amountLabel: fmtUsd(usdcAmount, true),
              actor: "0xLIVE...CORE",
              ts,
              fresh: true,
            },
            ...prev.map((x) => ({ ...x, fresh: false })).slice(0, 11),
          ]);
        }
      } else if (parsed.type === "LAUNCH_CREATED") {
        const launchId = String(payload.id ?? "");
        const symbol = String(payload.symbol ?? "NEW");
        firePulse("cyan");
        setTape((prev) => [
          {
            id: `launch-${ts}`,
            launchId: launchId || undefined,
            side: "LAUNCH",
            symbol,
            amountLabel: "NEW CURVE",
            actor: "0xLIGHTER...EVM",
            ts,
            fresh: true,
          },
          ...prev.map((x) => ({ ...x, fresh: false })).slice(0, 11),
        ]);
        api
          .listLaunches()
          .then((l) => setLaunches(l.items))
          .catch(() => {});
      } else if (parsed.type === "REWARDS_CLAIMED") {
        const launchId = String(payload.launchId ?? "");
        const claimedUsdc = Number(payload.claimedUsdc ?? 0);
        const rewardSymbol = String(payload.rewardSymbol ?? "USDC");
        const actor = String(payload.holderAddress ?? "");
        firePulse("buy");
        setTape((prev) => [
          {
            id: `claim-${ts}`,
            launchId: launchId || undefined,
            side: "CLAIM",
            symbol: rewardSymbol,
            amountLabel: `${fmtUsd(claimedUsdc)} ${rewardSymbol}`,
            actor,
            ts,
            fresh: true,
          },
          ...prev.map((x) => ({ ...x, fresh: false })).slice(0, 11),
        ]);
      } else if (parsed.type === "DEPOSIT_COMPLETED") {
        const msg =
          typeof payload.message === "string" && payload.message.trim()
            ? payload.message.trim()
            : `${String(payload.amountText ?? "")} USDC was deposited to your ${String(payload.balanceType ?? "Perps")} balance`.trim();
        firePulse("buy");
        showToast(msg, "ok");
        window.dispatchEvent(new Event("lightfun-session-changed"));
      }
    });
  }, [firePulse, showToast, triggerRowFlash, walletAddress]);

  // Sync browser Back / Forward navigation with /0x..., /trade/..., /perp/..., /spot/... URLs
  useEffect(() => {
    const onPopState = () => {
      const param = parseTokenRouteFromPathname(window.location.pathname);
      const evmAddr = parseEvmTradeRoute(window.location.pathname);
      const coreRoute = evmAddr ? null : parseCoreMarketRoute(window.location.pathname, window.location.search);
      setRouteTokenParam(param);
      setRouteCoreParam(coreRoute);
      setSelectedEvmAddress(evmAddr);
      if (param) {
        setView("TOKEN");
      } else if (evmAddr) {
        setView("EVM_TERMINAL");
      } else if (coreRoute) {
        if (coreRoute.marketId !== undefined) {
          setSelectedCoreMarket({ marketId: coreRoute.marketId, kind: coreRoute.kind });
        }
        setView("CORE_TERMINAL");
      } else {
        setSelectedLaunchId(null);
        setSelectedCoreMarket(null);
        setView("MARKETS");
      }
    };
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, []);

  // Resolve /trade/perp/:symbol, /trade/spot/:symbol, /perp/:symbol, /spot/:symbol once markets hydrate
  useEffect(() => {
    if (!routeCoreParam || (perps.length === 0 && spots.length === 0)) return;
    if (routeCoreParam.kind === "SPOT") {
      const s =
        (routeCoreParam.marketId !== undefined
          ? spots.find((x) => x.marketId === routeCoreParam.marketId)
          : undefined) ??
        spots.find(
          (x) =>
            x.baseSymbol.toUpperCase() === routeCoreParam.symbol ||
            x.symbol.toUpperCase() === routeCoreParam.symbol,
        ) ??
        spots[0];
      if (s) {
        setSelectedCoreMarket({ marketId: s.marketId, kind: "SPOT" });
        setView("CORE_TERMINAL");
        const canonical = buildCanonicalTradePath("SPOT", s.baseSymbol, s.quoteSymbol || "USDC");
        if (window.location.pathname !== canonical) {
          window.history.replaceState(null, "", canonical);
        }
      }
    } else {
      const p =
        (routeCoreParam.marketId !== undefined
          ? perps.find((x) => x.marketId === routeCoreParam.marketId)
          : undefined) ??
        perps.find((x) => x.symbol.toUpperCase() === routeCoreParam.symbol) ??
        perps.find((x) => x.symbol.toUpperCase() === DEFAULT_TRADE_SYMBOL) ??
        perps[0];
      if (p) {
        setSelectedCoreMarket({ marketId: p.marketId, kind: "PERP" });
        setView("CORE_TERMINAL");
        const canonical = buildCanonicalTradePath("PERP", p.symbol);
        if (window.location.pathname !== canonical) {
          window.history.replaceState(null, "", canonical);
        }
      }
    }
  }, [routeCoreParam, perps, spots]);

  // Resolve /0x... (or /lnch_...) route to actual launch ID once launches load
  useEffect(() => {
    if (!routeTokenParam || launches.length === 0) return;
    const target = routeTokenParam.toLowerCase();
    const match = launches.find(
      (item) =>
        item.evmTokenAddress.toLowerCase() === target || item.id.toLowerCase() === target,
    );
    if (match) {
      setSelectedLaunchId(match.id);
      setView("TOKEN");
      const canonicalPath = `/${match.evmTokenAddress}`;
      if (window.location.pathname !== canonicalPath) {
        window.history.replaceState(null, "", canonicalPath);
      }
    } else if (!loading) {
      // Unknown address -> cleanly return to markets
      setRouteTokenParam(null);
      setSelectedLaunchId(null);
      setView("MARKETS");
      window.history.replaceState(null, "", "/");
    }
  }, [launches, loading, routeTokenParam]);

  const allLaunches = useMemo(
    () =>
      launches.filter(
        (item) => item.mode === "EVM_PERP_BACKED" || item.mode === "EVM_CLASSIC_REWARDS",
      ),
    [launches],
  );

  const filteredLaunches = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = allLaunches.filter((item) => {
      if (categoryFilter !== "ALL" && item.mode !== categoryFilter) return false;
      if (gradFilter === "GRADUATED" && !isTokenGraduated(item)) return false;
      if (
        q &&
        !item.symbol.toLowerCase().includes(q) &&
        !item.name.toLowerCase().includes(q) &&
        !item.evmTokenAddress.toLowerCase().includes(q)
      ) {
        return false;
      }
      return true;
    });

    const sorted = [...list];
    if (sortBy === "mcap") {
      sorted.sort((a, b) => b.marketCapUsdc - a.marketCapUsdc);
    } else if (sortBy === "volume") {
      sorted.sort((a, b) => b.volume24hUsdc - a.volume24hUsdc);
    } else if (sortBy === "grad") {
      sorted.sort(
        (a, b) =>
          b.realUsdcReserve / Math.max(1, b.graduationTargetUsdc) -
          a.realUsdcReserve / Math.max(1, a.graduationTargetUsdc),
      );
    } else {
      sorted.sort((a, b) => b.createdAt - a.createdAt);
    }
    return sorted;
  }, [allLaunches, categoryFilter, gradFilter, search, sortBy]);

  const bottomTickerMarks = useMemo(() => {
    const picked: Array<{
      key: string;
      marketId: number;
      kind: "PERP" | "SPOT";
      symbol: string;
      price: number;
      dailyPriceChange: number;
    }> = [];

    for (const sym of PINNED_FOOTER_SYMBOLS) {
      const perp = perps.find(
        (p) => p.symbol.toUpperCase() === sym || p.symbol.toUpperCase().startsWith(`${sym}-`),
      );
      if (perp && perp.markPrice > 0) {
        picked.push({
          key: `perp-${perp.marketId}`,
          marketId: perp.marketId,
          kind: "PERP",
          symbol: sym,
          price: perp.markPrice,
          dailyPriceChange: perp.dailyPriceChange,
        });
        continue;
      }

      const spot = spots.find(
        (s) =>
          s.baseSymbol.toUpperCase() === sym ||
          s.symbol.toUpperCase() === `${sym}/USDC`,
      );
      const spotPrice = spot
        ? spot.midPrice && spot.midPrice > 0
          ? spot.midPrice
          : spot.lastTradePrice
        : 0;
      if (spot && spotPrice > 0) {
        picked.push({
          key: `spot-${spot.marketId}`,
          marketId: spot.marketId,
          kind: "SPOT",
          symbol: sym,
          price: spotPrice,
          dailyPriceChange: spot.dailyPriceChange,
        });
      }
    }

    return picked;
  }, [perps, spots]);

  const isLiveCore = health?.settlementMode !== "PAPER_SIM";
  const needsEnableTrading = Boolean(
    walletAddress && isLiveCore && !hasTelegramWebAppAuth() && !webSession?.readyToTrade,
  );

  const refreshWebSession = useCallback((addr: string | null) => {
    if (!addr) {
      setWebSession(null);
      return;
    }
    api
      .webSessionStatus(addr)
      .then(setWebSession)
      .catch(() => {});
  }, []);

  useEffect(() => {
    refreshWebSession(walletAddress);
  }, [walletAddress, bridgeOpen, launchOpen, refreshWebSession]);

  useEffect(() => {
    const onSessionChanged = () => refreshWebSession(walletAddress);
    window.addEventListener("lightfun:session-changed", onSessionChanged);
    return () => window.removeEventListener("lightfun:session-changed", onSessionChanged);
  }, [walletAddress, refreshWebSession]);

  useEffect(() => {
    initWalletDiscovery();
    return subscribeAccountsChanged((next) => {
      setWalletAddress(next);
      if (next) {
        localStorage.setItem("lighterpad_wallet", next);
      } else {
        localStorage.removeItem("lighterpad_wallet");
        setWebSession(null);
      }
    });
  }, []);

  const handleEnableTrading = async () => {
    if (!walletAddress) {
      setWalletModalOpen(true);
      return;
    }
    if (webSession && !webSession.accountFound) {
      setBridgeOpen(true);
      showToast("Deposit at least $5 USDC to activate your Lighter Core Mainnet account", "ok");
      return;
    }
    setAuthorizingSession(true);
    try {
      const st = await ensureWebTradingSession(walletAddress);
      setWebSession(st);
      showToast(`Lighter Core trading enabled (Account #${st.accountIndex})`, "ok");
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Authorization failed";
      showToast(msg, "err");
      if (msg.toLowerCase().includes("deposit")) {
        setBridgeOpen(true);
      }
    } finally {
      setAuthorizingSession(false);
    }
  };

  const handleConnectWallet = useCallback(() => {
    setWalletModalOpen(true);
  }, []);

  const handleWalletConnected = useCallback(
    (address: string, walletName: string) => {
      setWalletAddress(address);
      localStorage.setItem("lighterpad_wallet", address);
      showToast(`Connected ${walletName} (${shortAddr(address)})`, "ok");
    },
    [showToast],
  );

  const handleDisconnectWallet = useCallback(() => {
    disconnectActiveWallet(walletAddress);
    setWalletAddress(null);
    setWebSession(null);
  }, [walletAddress]);

  const handleQuickBuy = useCallback(
    async (launch: LaunchListItem, amountUsdc: number) => {
      if (!walletAddress) {
        showToast("Connect your wallet first", "err");
        return;
      }
      const trader = walletAddress;

      setBusyLaunchId(launch.id);
      try {
        recentLocalTradeAtRef.current = Date.now();
        const useSignedWebFlow =
          isLiveCore &&
          launch.settlementMode === "CORE_DIRECT" &&
          !hasTelegramWebAppAuth();

        let res: { trade: LaunchDetail["recentTrades"][number]; launch: LaunchDetail };
        if (useSignedWebFlow) {
          const st = await ensureWebTradingSession(trader);
          setWebSession(st);
          const prep = await api.prepareTrade(launch.id, {
            traderAddress: trader,
            amountUsdc,
          });
          const l1Sig = await personalSign(trader, prep.l1SignatureBody);
          res = await api.submitSignedTrade(launch.id, {
            intentId: prep.intentId,
            l1Sig,
          });
        } else {
          res = await api.trade(launch.id, {
            side: "BUY",
            amount: amountUsdc,
            traderAddress: trader,
            maxSlippageBps: 500,
          });
        }

        firePulse("cyan");
        triggerRowFlash(launch.id, "BUY");

        if (res.launch.priceSeries && res.launch.priceSeries.length >= 2) {
          const first = res.launch.priceSeries[0].priceUsdc;
          const last = res.launch.priceSeries[res.launch.priceSeries.length - 1].priceUsdc;
          if (first > 0) {
            setPriceChanges((prev) => ({
              ...prev,
              [launch.id]: ((last - first) / first) * 100,
            }));
          }
        }

        setTape((prev) => [
          {
            id: res.trade.id,
            launchId: launch.id,
            side: "BUY",
            symbol: launch.symbol,
            amountLabel: fmtUsd(res.trade.usdcAmount, true),
            actor: trader,
            ts: res.trade.createdAt,
            fresh: true,
          },
          ...prev.map((x) => ({ ...x, fresh: false })).slice(0, 11),
        ]);

        setLaunches((prev) =>
          prev.map((item) =>
            item.id === launch.id
              ? {
                  ...item,
                  priceUsdc: res.launch.priceUsdc,
                  marketCapUsdc: res.launch.marketCapUsdc,
                  volume24hUsdc: res.launch.volume24hUsdc,
                  realUsdcReserve: res.launch.realUsdcReserve,
                  holdersCount: res.launch.holdersCount,
                  tradesCount: res.launch.tradesCount,
                  livePerpTelemetry: res.launch.livePerpTelemetry,
                  perpBacking: res.launch.perpBacking,
                  spotRewards: res.launch.spotRewards,
                }
              : item,
          ),
        );

        showToast(
          `Bought ${fmtNum(res.trade.tokenAmount)} ${launch.symbol} for ${fmtUsd(amountUsdc, true)}`,
          "buy",
        );
      } catch (err) {
        showToast(err instanceof Error ? err.message : "Quick buy failed", "err");
      } finally {
        setBusyLaunchId(null);
      }
    },
    [firePulse, isLiveCore, showToast, triggerRowFlash, walletAddress],
  );

  const goHome = useCallback(() => {
    setRouteTokenParam(null);
    setRouteCoreParam(null);
    setSelectedLaunchId(null);
    setSelectedCoreMarket(null);
    setView("MARKETS");
    if (window.location.pathname !== "/") {
      window.history.pushState(null, "", "/");
    }
  }, []);

  const openCoreMarket = useCallback((marketId: number, kind: "PERP" | "SPOT") => {
    setRouteTokenParam(null);
    setRouteCoreParam(null);
    setSelectedLaunchId(null);
    setSelectedEvmAddress(null);
    setSelectedCoreMarket({ marketId, kind });
    setView("CORE_TERMINAL");
    const spotItem =
      kind === "SPOT" ? spotsRef.current.find((s) => s.marketId === marketId) : undefined;
    const perpItem =
      kind === "PERP" ? perpsRef.current.find((p) => p.marketId === marketId) : undefined;
    const nextUrl =
      kind === "SPOT"
        ? buildCanonicalTradePath(
            "SPOT",
            spotItem?.baseSymbol || String(marketId),
            spotItem?.quoteSymbol || "USDC",
          )
        : buildCanonicalTradePath("PERP", perpItem?.symbol || String(marketId));
    if (window.location.pathname !== nextUrl) {
      window.history.pushState(null, "", nextUrl);
    }
  }, []);

  const openEvmToken = useCallback((address: string) => {
    setRouteTokenParam(null);
    setRouteCoreParam(null);
    setSelectedLaunchId(null);
    setSelectedCoreMarket(null);
    setSelectedEvmAddress(address);
    setView("EVM_TERMINAL");
    const nextUrl = `/trade/evm/${encodeURIComponent(address)}`;
    if (window.location.pathname !== nextUrl) {
      window.history.pushState(null, "", nextUrl);
    }
  }, []);

  const openTradeDefault = useCallback(() => {
    setRouteTokenParam(null);
    setSelectedLaunchId(null);
    const curPerps = perpsRef.current;
    const btcPerp =
      curPerps.find((p) => p.symbol.toUpperCase() === DEFAULT_TRADE_SYMBOL) ?? curPerps[0] ?? null;
    if (btcPerp) {
      setRouteCoreParam(null);
      setSelectedCoreMarket({ marketId: btcPerp.marketId, kind: "PERP" });
      setView("CORE_TERMINAL");
      const nextUrl = buildCanonicalTradePath("PERP", btcPerp.symbol);
      if (window.location.pathname !== nextUrl) {
        window.history.pushState(null, "", nextUrl);
      }
      return;
    }
    setRouteCoreParam({
      kind: "PERP",
      symbol: DEFAULT_TRADE_SYMBOL,
      marketId: DEFAULT_TRADE_MARKET_ID,
    });
    setSelectedCoreMarket({ marketId: DEFAULT_TRADE_MARKET_ID, kind: "PERP" });
    setView("CORE_TERMINAL");
    const nextUrl = buildCanonicalTradePath("PERP", DEFAULT_TRADE_SYMBOL);
    if (window.location.pathname !== nextUrl) {
      window.history.pushState(null, "", nextUrl);
    }
  }, []);

  const openToken = useCallback(
    (id: string, explicitAddress?: string) => {
      const found = launches.find((l) => l.id === id);
      const tokenPath = explicitAddress || found?.evmTokenAddress || id;
      setSelectedLaunchId(id);
      setRouteTokenParam(tokenPath);
      setView("TOKEN");
      const nextUrl = `/${tokenPath}`;
      if (window.location.pathname !== nextUrl) {
        window.history.pushState(null, "", nextUrl);
      }
    },
    [launches],
  );

  const openLaunchStudio = useCallback((mode?: LaunchMode) => {
    setLaunchInitialMode(mode ?? "EVM_PERP_BACKED");
    setLaunchOpen(true);
  }, []);

  const handleLaunched = (detail: LaunchDetail) => {
    setLaunchOpen(false);
    firePulse("cyan");
    void loadAll();
    openToken(detail.id, detail.evmTokenAddress);
  };

  const isTokenView = view === "TOKEN" || view === "CORE_TERMINAL" || view === "EVM_TERMINAL";
  const activeCorePerp = useMemo(
    () =>
      selectedCoreMarket && selectedCoreMarket.kind === "PERP"
        ? perps.find((p) => p.marketId === selectedCoreMarket.marketId) ?? null
        : null,
    [selectedCoreMarket, perps],
  );
  const activeCoreSpot = useMemo(
    () =>
      selectedCoreMarket && selectedCoreMarket.kind === "SPOT"
        ? spots.find((s) => s.marketId === selectedCoreMarket.marketId) ?? null
        : null,
    [selectedCoreMarket, spots],
  );

  return (
    <div
      className={`${
        isTokenView ? "h-[100dvh] overflow-hidden" : "min-h-[100dvh]"
      } flex flex-col bg-[#06060c] text-[#f4f5f8]`}
    >
      {/* HEADER */}
      <header className="sticky top-0 z-30 h-14 bg-[#06060c]/95 backdrop-blur-sm border-b border-white/[0.07] shrink-0">
        <div className={`${BAR_CONTAINER} h-full flex items-center justify-between gap-3`}>
          <div className="flex items-center gap-5">
            <button
              type="button"
              onClick={goHome}
              className="flex items-center cursor-pointer group select-none"
            >
              <img
                src="/lightfun_logo_text.webp"
                alt="LightFun"
                className="h-[30px] w-auto object-contain shrink-0 transition-opacity duration-150 group-hover:opacity-90"
              />
            </button>

            <nav className="flex items-center gap-1 text-[13.5px]">
              <button
                type="button"
                onClick={openTradeDefault}
                className={`px-3 py-1.5 rounded-[3px] transition-[background-color,color,transform] duration-150 active:scale-[0.96] cursor-pointer ${
                  view === "CORE_TERMINAL" || view === "EVM_TERMINAL"
                    ? "bg-white/[0.09] text-white font-medium"
                    : "text-[#8a8f9e] hover:text-white hover:bg-white/[0.04]"
                }`}
              >
                Trade
              </button>

              <button
                type="button"
                onClick={goHome}
                className={`px-3 py-1.5 rounded-[3px] transition-[background-color,color,transform] duration-150 active:scale-[0.96] cursor-pointer ${
                  view === "MARKETS" || view === "TOKEN"
                    ? "bg-white/[0.09] text-white font-medium"
                    : "text-[#8a8f9e] hover:text-white hover:bg-white/[0.04]"
                }`}
              >
                Launches
              </button>
            </nav>
          </div>

          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => openLaunchStudio()}
              className="px-3 h-[34px] bg-[#090a10] hover:bg-[#141622] border border-white/[0.16] hover:border-white/[0.28] text-white text-[12.5px] font-semibold rounded-[3px] transition-[background-color,border-color,transform] duration-150 active:scale-[0.96] cursor-pointer shrink-0"
            >
              + Launch Token
            </button>

            <button
              type="button"
              onClick={handleConnectWallet}
              className={`px-3 h-[34px] text-[12.5px] font-medium rounded-[3px] transition-[background-color,border-color,transform] duration-150 active:scale-[0.96] cursor-pointer flex items-center gap-1.5 shrink-0 ${
                walletAddress
                  ? "bg-white/[0.05] hover:bg-white/[0.09] border border-white/[0.09] text-white font-mono"
                  : "bg-[#f5f5f5] hover:bg-white text-[#06060c] font-semibold"
              }`}
            >
              {walletAddress && (
                <span
                  className={`w-1.5 h-1.5 rounded-[1px] ${
                    !isLiveCore || webSession?.readyToTrade ? "bg-[#3cffb2]" : "bg-[#f5c95c]"
                  }`}
                />
              )}
              {walletAddress ? shortAddr(walletAddress) : "Connect Wallet"}
            </button>
          </div>
        </div>
      </header>

      {/* MAIN VIEWPORT */}
      {isTokenView ? (
        <main className="flex-1 min-h-0 w-full overflow-hidden">
          {view === "EVM_TERMINAL" && selectedEvmAddress ? (
            <EvmTokenTerminal
              tokenAddress={selectedEvmAddress}
              perps={perps}
              spots={spots}
              walletAddress={walletAddress}
              onSelectCoreMarket={openCoreMarket}
              onSelectEvmToken={openEvmToken}
              onConnectWallet={handleConnectWallet}
              onToast={showToast}
            />
          ) : view === "CORE_TERMINAL" && selectedCoreMarket ? (
            <CoreMarketTerminal
              marketId={selectedCoreMarket.marketId}
              kind={selectedCoreMarket.kind}
              fallbackSymbol={routeCoreParam?.symbol}
              perp={activeCorePerp}
              spot={activeCoreSpot}
              perps={perps}
              spots={spots}
              walletAddress={walletAddress}
              isLiveCore={isLiveCore}
              needsEnableTrading={needsEnableTrading}
              enablingTrading={authorizingSession}
              onEnableTrading={handleEnableTrading}
              onSelectMarket={openCoreMarket}
              onSelectEvmToken={openEvmToken}
              onSelectLaunch={openToken}
              onConnectWallet={handleConnectWallet}
              onOpenBridge={() => setBridgeOpen(true)}
              onToast={showToast}
            />
          ) : selectedLaunchId ? (
            <TokenTerminal
              launchId={selectedLaunchId}
              walletAddress={walletAddress}
              isLiveCore={isLiveCore}
              needsEnableTrading={needsEnableTrading}
              enablingTrading={authorizingSession}
              onEnableTrading={handleEnableTrading}
              onConnectWallet={handleConnectWallet}
              onOpenBridge={() => setBridgeOpen(true)}
              onOpenEvmToken={openEvmToken}
              onBack={() => goHome()}
              onToast={showToast}
            />
          ) : (
            <div className="h-full flex flex-col items-center justify-center gap-3 bg-[#06060c]">
              <DotMatrixIcon variant="disconnected" size={38} accentColor="#ffffff" />
              <span className="font-mono text-[11px] uppercase tracking-widest text-[#7e8192]">
                LOADING MARKET
              </span>
            </div>
          )}
        </main>
      ) : (
        <main className="flex-1 w-full pb-7">
          {view === "MARKETS" && (
            <div className="w-full">
              <IgnitionBanner
                allLaunches={allLaunches}
                priceChanges={priceChanges}
                pulse={matrixPulse}
                onOpenToken={openToken}
                onOpenLaunch={() => openLaunchStudio()}
              />

              <LiveTradeStrip entries={tape} onSelectToken={openToken} />

              <MarketsTerminal
                launches={filteredLaunches}
                allLaunches={allLaunches}
                loading={loading}
                categoryFilter={categoryFilter}
                gradFilter={gradFilter}
                sortBy={sortBy}
                search={search}
                quickPreset={quickPreset}
                priceChanges={priceChanges}
                busyLaunchId={busyLaunchId}
                flashRow={flashRow}
                onCategoryFilterChange={setCategoryFilter}
                onGradFilterChange={setGradFilter}
                onSortChange={setSortBy}
                onSearchChange={setSearch}
                onQuickPresetChange={handleQuickPresetChange}
                onClearSearch={() => setSearch("")}
                onSelectToken={openToken}
                onQuickBuy={handleQuickBuy}
                onOpenLaunch={openLaunchStudio}
              />
            </div>
          )}
        </main>
      )}

      {/* BOTTOM STATUS DOCK */}
      <footer
        className={`${
          isTokenView ? "shrink-0" : "fixed bottom-0 inset-x-0"
        } z-30 h-7 bg-[#06060c]/95 border-t border-white/[0.07]`}
      >
        <div
          className={`${BAR_CONTAINER} h-full flex items-center justify-between gap-4 font-mono text-[11px] text-[#7e8192] tabular-nums`}
        >
          <div className="flex items-center gap-3 shrink-0">
            <span className="flex items-center gap-1.5 text-[#3cffb2]">
              <span className="w-1.5 h-1.5 rounded-[1px] bg-[#3cffb2]" />
              ONLINE
            </span>
            <span className="hidden sm:inline text-white/15">|</span>
            <a
              href="https://app.lighter.xyz/explorer"
              target="_blank"
              rel="noreferrer"
              className="hidden sm:inline hover:text-white transition-colors"
            >
              LIGHTER EXPLORER
            </a>
            <span className="text-white/15">|</span>
            <a
              href="https://t.me/LightFunChat"
              target="_blank"
              rel="noreferrer"
              className="hover:text-white transition-colors"
            >
              CHAT
            </a>
            <a
              href="https://t.me/LightFun_Bot"
              target="_blank"
              rel="noreferrer"
              className="hover:text-white transition-colors"
            >
              BOT
            </a>
          </div>

          {bottomTickerMarks.length > 0 && (
            <div className="flex items-center gap-4 text-[11px] overflow-x-auto whitespace-nowrap shrink-0">
              {bottomTickerMarks.map((item) => {
                const up = item.dailyPriceChange >= 0;
                return (
                  <button
                    key={item.key}
                    type="button"
                    onClick={() => openCoreMarket(item.marketId, item.kind)}
                    className="inline-flex items-center gap-1.5 shrink-0 hover:text-white transition-colors cursor-pointer"
                  >
                    <span>{item.symbol}</span>
                    <strong className="text-[#d5d8e2] font-medium">
                      <SplitPrice value={fmtUsd(item.price)} />
                    </strong>
                    <span className={up ? "text-[#3cffb2]" : "text-[#ff6678]"}>
                      {up ? "+" : ""}
                      {item.dailyPriceChange.toFixed(2)}%
                    </span>
                  </button>
                );
              })}
            </div>
          )}
        </div>
      </footer>

      <BridgeModal
        open={bridgeOpen}
        walletAddress={walletAddress}
        initialSession={webSession}
        isLiveCore={isLiveCore}
        onClose={() => setBridgeOpen(false)}
        onConnectWallet={handleConnectWallet}
        onToast={showToast}
      />

      <LaunchStudio
        open={launchOpen}
        onClose={() => setLaunchOpen(false)}
        perps={perps}
        spots={spots}
        walletAddress={walletAddress}
        webSession={webSession}
        isLiveCore={isLiveCore}
        vaultPool={health?.vaultPool ?? null}
        initialMode={launchInitialMode}
        onConnectWallet={handleConnectWallet}
        onOpenBridge={() => setBridgeOpen(true)}
        onLaunched={handleLaunched}
      />

      <ConnectWalletModal
        open={walletModalOpen}
        walletAddress={walletAddress}
        webSession={webSession}
        onClose={() => setWalletModalOpen(false)}
        onConnected={handleWalletConnected}
        onDisconnect={handleDisconnectWallet}
      />

      <ToastStack items={toasts} onDismiss={dismissToast} />
    </div>
  );
};
