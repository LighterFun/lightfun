import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { LighterPerpMarket, LighterSpotMarket } from "@lighter-pad/shared";
import { ChevronDown, ExternalLink, Search, Star, X } from "lucide-react";
import { api, type EvmIndexedToken, type HealthResponse } from "../lib/api";
import { fmtChange24h, fmtMarketPrice, fmtUsd } from "../lib/format";
import { topicStream } from "../lib/stream";
import { MarketAvatar } from "./MarketAvatar";

export type TradeSelectorTab = "PERP" | "SPOT" | "EVM";
export type PerpCategoryFilter = "ALL" | "CRYPTO" | "EQUITIES" | "COMMODITIES" | "PRE_IPO" | "FOREX";
type SortCol = "symbol" | "price" | "change" | "volume" | "oi";

const PERP_CATS: readonly { id: PerpCategoryFilter; label: string }[] = [
  { id: "ALL", label: "All" },
  { id: "CRYPTO", label: "Crypto" },
  { id: "EQUITIES", label: "Equities" },
  { id: "COMMODITIES", label: "Gold/Oil" },
  { id: "PRE_IPO", label: "Pre-IPO" },
  { id: "FOREX", label: "FX" },
];

export interface UnifiedMarketRow {
  key: string;
  marketId: number;
  kind: "PERP" | "SPOT";
  symbol: string;
  displayLabel: string;
  baseSymbol: string;
  quoteSymbol: string;
  category: string;
  price: number;
  priceDecimals: number;
  change24h: number;
  volume24h: number;
  openInterestUsd: number;
  maxLeverage: number;
  bestBidPrice?: number;
  bestAskPrice?: number;
  fundingRate?: number;
}

export function getPerpLivePrice(p: LighterPerpMarket): number {
  if (p.markPrice > 0) return p.markPrice;
  if (p.midPrice && p.midPrice > 0) return p.midPrice;
  if (p.bestBidPrice && p.bestAskPrice) return (p.bestBidPrice + p.bestAskPrice) / 2;
  return p.lastTradePrice;
}

export function getSpotLivePrice(s: LighterSpotMarket): number {
  if (s.midPrice && s.midPrice > 0) return s.midPrice;
  if (s.bestBidPrice && s.bestAskPrice) return (s.bestBidPrice + s.bestAskPrice) / 2;
  return s.lastTradePrice;
}

export function makeMarketFavKey(kind: "PERP" | "SPOT", marketId: number): string {
  return `${kind}:${marketId}`;
}

interface TradeMarketsPanelProps {
  presentation: "panel" | "dropdown";
  perps: LighterPerpMarket[];
  spots: LighterSpotMarket[];
  selectedMarketId: number;
  selectedKind: "PERP" | "SPOT";
  selectedEvmAddress?: string;
  activeTab: TradeSelectorTab;
  onActiveTabChange: (tab: TradeSelectorTab) => void;
  favorites: ReadonlySet<string>;
  onToggleFavorite: (key: string) => void;
  onSelectMarket: (marketId: number, kind: "PERP" | "SPOT") => void;
  onSelectEvmToken?: (address: string) => void;
  onHoverMarket?: (marketId: number) => void;
  onCloseDropdown?: () => void;
  maxHeightPx?: number;
}

interface MarketListRowProps {
  row: UnifiedMarketRow;
  isPanel: boolean;
  isSelected: boolean;
  isFav: boolean;
  flash: "up" | "down" | undefined;
  isPriorityAvatar: boolean;
  showOpenInterestCol: boolean;
  dropdownGridClass: string;
  onSelectMarket: (marketId: number, kind: "PERP" | "SPOT") => void;
  onToggleFavorite: (key: string) => void;
  onHoverStart?: (marketId: number) => void;
  onHoverEnd?: () => void;
  onCloseDropdown?: () => void;
}

const ROW_CONTENT_VISIBILITY_STYLE: React.CSSProperties = {
  contentVisibility: "auto",
  containIntrinsicSize: "52px",
};

const MarketListRow = React.memo<MarketListRowProps>(
  ({
    row,
    isPanel,
    isSelected,
    isFav,
    flash,
    isPriorityAvatar,
    showOpenInterestCol,
    dropdownGridClass,
    onSelectMarket,
    onToggleFavorite,
    onHoverStart,
    onHoverEnd,
    onCloseDropdown,
  }) => {
    const up = row.change24h >= 0;
    const priceColorClass =
      flash === "up"
        ? "text-[#3cffb2]"
        : flash === "down"
          ? "text-[#ff6678]"
          : "text-white";

    if (isPanel) {
      return (
        <div
          role="button"
          tabIndex={0}
          aria-current={isSelected ? "page" : undefined}
          style={ROW_CONTENT_VISIBILITY_STYLE}
          onClick={() => onSelectMarket(row.marketId, row.kind)}
          onMouseEnter={onHoverStart ? () => onHoverStart(row.marketId) : undefined}
          onMouseLeave={onHoverEnd}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              onSelectMarket(row.marketId, row.kind);
            }
          }}
          className={`relative grid grid-cols-[minmax(0,1fr)_74px_96px] items-center gap-1.5 px-3 py-2 cursor-pointer transition-colors ${
            isSelected ? "bg-[#45f3ff]/[0.08]" : "hover:bg-white/[0.038]"
          }`}
        >
          {isSelected && (
            <span
              aria-hidden="true"
              className="absolute left-0 top-1 bottom-1 w-[2px] bg-[#45f3ff] rounded-r"
            />
          )}

          {/* Col 1: Star + Avatar + Symbol + Lev/Spot */}
          <div className="min-w-0 flex items-center gap-1.5">
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation();
                onToggleFavorite(row.key);
              }}
              aria-pressed={isFav}
              aria-label={isFav ? "Remove favorite" : "Add favorite"}
              className={`w-4 h-5 -ml-[2.5px] inline-flex items-center justify-center shrink-0 transition-colors cursor-pointer ${
                isFav
                  ? "text-[#f5c95c]"
                  : "text-[#3e4252] hover:text-[#f5c95c]"
              }`}
            >
              <Star className="w-3 h-3" fill={isFav ? "currentColor" : "none"} />
            </button>

            <MarketAvatar
              symbol={row.symbol}
              kind={row.kind}
              baseSymbol={row.baseSymbol}
              quoteSymbol={row.quoteSymbol}
              size={26}
              priority={isPriorityAvatar}
            />

            <div className="min-w-0 flex items-center gap-1.5">
              <span className="truncate font-semibold text-[12.5px] text-white leading-none">
                {row.displayLabel}
              </span>
              {row.kind === "PERP" && (
                <span className="shrink-0 font-mono text-[10px] font-medium text-[#f5c95c] leading-none">
                  {row.maxLeverage}x
                </span>
              )}
            </div>
          </div>

          {/* Col 2: 24h Vol */}
          <div className="text-right font-mono text-[11.5px] text-[#8a8f9e] tabular-nums whitespace-nowrap">
            {fmtUsd(row.volume24h, true)}
          </div>

          {/* Col 3: Live Price + 24h Change stacked (Chainzy compact panel pattern) */}
          <div className="text-right font-mono tabular-nums whitespace-nowrap leading-tight">
            <div
              className={`text-[12.5px] font-semibold transition-colors duration-200 ${priceColorClass}`}
            >
              {fmtMarketPrice(row.price, row.priceDecimals)}
            </div>
            <div
              className={`text-[10.5px] mt-0.5 ${
                up ? "text-[#3cffb2]" : "text-[#ff6678]"
              }`}
            >
              {fmtChange24h(row.change24h)}
            </div>
          </div>
        </div>
      );
    }

    // Full dropdown row
    return (
      <div
        role="button"
        tabIndex={0}
        aria-current={isSelected ? "page" : undefined}
        style={ROW_CONTENT_VISIBILITY_STYLE}
        onClick={() => {
          onSelectMarket(row.marketId, row.kind);
          onCloseDropdown?.();
        }}
        onMouseEnter={onHoverStart ? () => onHoverStart(row.marketId) : undefined}
        onMouseLeave={onHoverEnd}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            onSelectMarket(row.marketId, row.kind);
            onCloseDropdown?.();
          }
        }}
        className={`relative grid ${dropdownGridClass} items-center gap-2 px-3.5 py-2.5 text-[12.5px] cursor-pointer transition-colors ${
          isSelected ? "bg-[#45f3ff]/[0.09]" : "hover:bg-white/[0.04]"
        }`}
      >
        <div className="min-w-0 flex items-center gap-2">
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              onToggleFavorite(row.key);
            }}
            aria-pressed={isFav}
            aria-label={isFav ? "Remove favorite" : "Add favorite"}
            className={`w-5 h-5 inline-flex items-center justify-center shrink-0 transition-colors cursor-pointer ${
              isFav
                ? "text-[#f5c95c]"
                : "text-[#464a5c] hover:text-[#f5c95c]"
            }`}
          >
            <Star className="w-3.5 h-3.5" fill={isFav ? "currentColor" : "none"} />
          </button>

          <MarketAvatar
            symbol={row.symbol}
            kind={row.kind}
            baseSymbol={row.baseSymbol}
            quoteSymbol={row.quoteSymbol}
            size={26}
            priority={isPriorityAvatar}
          />

          <div className="min-w-0 flex items-center gap-1.5">
            <span className="truncate font-semibold text-white">
              {row.displayLabel}
            </span>
            {row.kind === "PERP" && (
              <span className="shrink-0 font-mono text-[10.5px] text-[#f5c95c]">
                {row.maxLeverage}x
              </span>
            )}
          </div>
        </div>

        <div
          className={`text-right font-mono font-semibold tabular-nums transition-colors duration-200 ${priceColorClass}`}
        >
          {fmtMarketPrice(row.price, row.priceDecimals)}
        </div>

        <div
          className={`text-right font-mono tabular-nums ${
            up ? "text-[#3cffb2]" : "text-[#ff6678]"
          }`}
        >
          {fmtChange24h(row.change24h)}
        </div>

        <div className="text-right font-mono text-[#c7cbd6] tabular-nums">
          {fmtUsd(row.volume24h, true)}
        </div>

        {showOpenInterestCol && (
          <div className="text-right font-mono text-[#8a8f9e] tabular-nums">
            {fmtUsd(row.openInterestUsd, true)}
          </div>
        )}
      </div>
    );
  },
  (prev, next) =>
    prev.isPanel === next.isPanel &&
    prev.isSelected === next.isSelected &&
    prev.isFav === next.isFav &&
    prev.flash === next.flash &&
    prev.isPriorityAvatar === next.isPriorityAvatar &&
    prev.showOpenInterestCol === next.showOpenInterestCol &&
    prev.dropdownGridClass === next.dropdownGridClass &&
    prev.onSelectMarket === next.onSelectMarket &&
    prev.onToggleFavorite === next.onToggleFavorite &&
    prev.onHoverStart === next.onHoverStart &&
    prev.onHoverEnd === next.onHoverEnd &&
    prev.onCloseDropdown === next.onCloseDropdown &&
    prev.row.key === next.row.key &&
    prev.row.price === next.row.price &&
    prev.row.priceDecimals === next.row.priceDecimals &&
    prev.row.change24h === next.row.change24h &&
    prev.row.volume24h === next.row.volume24h &&
    prev.row.openInterestUsd === next.row.openInterestUsd &&
    prev.row.maxLeverage === next.row.maxLeverage &&
    prev.row.displayLabel === next.row.displayLabel,
);

const TradeMarketsPanelInner: React.FC<TradeMarketsPanelProps> = ({
  presentation,
  perps,
  spots,
  selectedMarketId,
  selectedKind,
  selectedEvmAddress,
  activeTab,
  onActiveTabChange,
  favorites,
  onToggleFavorite,
  onSelectMarket,
  onSelectEvmToken,
  onHoverMarket,
  onCloseDropdown,
  maxHeightPx,
}) => {
  const [search, setSearch] = useState("");
  const [favOnly, setFavOnly] = useState(false);
  const [perpCat, setPerpCat] = useState<PerpCategoryFilter>("ALL");
  const [sortCol, setSortCol] = useState<SortCol>("volume");
  const [sortDir, setSortDir] = useState<"asc" | "desc">("desc");
  const [tickFlash, setTickFlash] = useState<Record<string, "up" | "down">>({});
  const [devnetInfo, setDevnetInfo] = useState<HealthResponse["evm"] | null>(null);
  const [evmTokens, setEvmTokens] = useState<EvmIndexedToken[]>([]);
  const [evmLoading, setEvmLoading] = useState(false);

  const prevPricesRef = useRef<Map<string, number>>(new Map());
  const flashTimerRef = useRef<number | null>(null);
  const hoverTimerRef = useRef<number | null>(null);
  const searchInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (activeTab !== "EVM") return;
    let alive = true;
    setEvmLoading(evmTokens.length === 0);
    Promise.all([
      api.devnetInfo().catch(() => null),
      api.evmTokens({ sort: "liquidity" }).catch(() => ({ items: [] })),
    ]).then(([info, tokRes]) => {
      if (!alive) return;
      if (info) setDevnetInfo(info);
      if (Array.isArray(tokRes?.items)) setEvmTokens(tokRes.items);
      setEvmLoading(false);
    });
    const unsub = topicStream.subscribe(["evm"], (ev) => {
      if (!alive) return;
      if (ev.type === "EVM_HEAD" && ev.payload && typeof ev.payload === "object") {
        const bn = Number((ev.payload as Record<string, unknown>).blockNumber);
        if (Number.isFinite(bn) && bn > 0) {
          setDevnetInfo((prev) =>
            prev ? { ...prev, latestBlock: bn, reachable: true, wsConnected: true } : prev,
          );
        }
      } else if (ev.type === "EVM_TOKENS" && Array.isArray(ev.payload)) {
        setEvmTokens(ev.payload as EvmIndexedToken[]);
      }
    });
    return () => {
      alive = false;
      unsub();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeTab]);

  const filteredEvmTokens = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return evmTokens;
    return evmTokens.filter(
      (t) =>
        t.symbol.toLowerCase().includes(q) ||
        t.name.toLowerCase().includes(q) ||
        t.address.toLowerCase().includes(q),
    );
  }, [evmTokens, search]);

  const handleRowHoverStart = useCallback(
    (marketId: number) => {
      if (!onHoverMarket) return;
      if (hoverTimerRef.current !== null) {
        window.clearTimeout(hoverTimerRef.current);
      }
      hoverTimerRef.current = window.setTimeout(() => {
        hoverTimerRef.current = null;
        onHoverMarket(marketId);
      }, 65);
    },
    [onHoverMarket],
  );

  const handleRowHoverEnd = useCallback(() => {
    if (hoverTimerRef.current !== null) {
      window.clearTimeout(hoverTimerRef.current);
      hoverTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    if (presentation === "dropdown") {
      searchInputRef.current?.focus();
    }
  }, [presentation]);

  const allRows = useMemo<UnifiedMarketRow[]>(() => {
    const perpRows: UnifiedMarketRow[] = perps.map((p) => ({
      key: makeMarketFavKey("PERP", p.marketId),
      marketId: p.marketId,
      kind: "PERP",
      symbol: p.symbol,
      displayLabel: p.symbol,
      baseSymbol: p.symbol,
      quoteSymbol: "USDC",
      category: p.category,
      price: getPerpLivePrice(p),
      priceDecimals: p.priceDecimals,
      change24h: p.dailyPriceChange,
      volume24h: p.dailyQuoteVolume,
      openInterestUsd: p.openInterestUsd,
      maxLeverage: p.maxLeverage,
      bestBidPrice: p.bestBidPrice,
      bestAskPrice: p.bestAskPrice,
      fundingRate: p.fundingRate,
    }));

    const spotRows: UnifiedMarketRow[] = spots.map((s) => ({
      key: makeMarketFavKey("SPOT", s.marketId),
      marketId: s.marketId,
      kind: "SPOT",
      symbol: s.symbol,
      displayLabel: s.baseSymbol || s.symbol.split("/")[0] || s.symbol,
      baseSymbol: s.baseSymbol,
      quoteSymbol: s.quoteSymbol || "USDC",
      category: "SPOT",
      price: getSpotLivePrice(s),
      priceDecimals: s.priceDecimals,
      change24h: s.dailyPriceChange,
      volume24h: s.dailyQuoteVolume,
      openInterestUsd: 0,
      maxLeverage: 1,
      bestBidPrice: s.bestBidPrice,
      bestAskPrice: s.bestAskPrice,
    }));

    return [...perpRows, ...spotRows];
  }, [perps, spots]);

  // Subtle live tick direction highlight whenever SSE MARKET_STATS pushes a price delta
  useEffect(() => {
    const prev = prevPricesRef.current;
    const changes: Record<string, "up" | "down"> = {};
    let count = 0;

    for (const row of allRows) {
      if (row.price <= 0) continue;
      const old = prev.get(row.key);
      if (old !== undefined && old > 0 && old !== row.price) {
        changes[row.key] = row.price > old ? "up" : "down";
        count++;
      }
      prev.set(row.key, row.price);
    }

    if (count > 0) {
      setTickFlash(changes);
      if (flashTimerRef.current !== null) {
        window.clearTimeout(flashTimerRef.current);
      }
      flashTimerRef.current = window.setTimeout(() => {
        flashTimerRef.current = null;
        setTickFlash({});
      }, 420);
    }
  }, [allRows]);

  useEffect(() => {
    return () => {
      if (flashTimerRef.current !== null) {
        window.clearTimeout(flashTimerRef.current);
      }
      if (hoverTimerRef.current !== null) {
        window.clearTimeout(hoverTimerRef.current);
      }
    };
  }, []);

  const perpCategoryCounts = useMemo(() => {
    const counts: Record<PerpCategoryFilter, number> = {
      ALL: perps.length,
      CRYPTO: 0,
      EQUITIES: 0,
      COMMODITIES: 0,
      PRE_IPO: 0,
      FOREX: 0,
    };
    for (const p of perps) {
      const cat = p.category as PerpCategoryFilter;
      if (cat in counts) counts[cat] += 1;
    }
    return counts;
  }, [perps]);

  const filteredRows = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = allRows.filter((row) => {
      if (favOnly) {
        if (!favorites.has(row.key)) return false;
      } else {
        if (row.kind !== activeTab) return false;
        if (activeTab === "PERP" && perpCat !== "ALL" && row.category !== perpCat) {
          return false;
        }
      }
      if (q) {
        return (
          row.symbol.toLowerCase().includes(q) ||
          row.baseSymbol.toLowerCase().includes(q) ||
          row.category.toLowerCase().includes(q)
        );
      }
      return true;
    });

    const dir = sortDir === "asc" ? 1 : -1;
    return [...list].sort((a, b) => {
      if (sortCol === "symbol") {
        return a.displayLabel.localeCompare(b.displayLabel) * dir;
      }
      const va =
        sortCol === "price"
          ? a.price
          : sortCol === "change"
            ? a.change24h
            : sortCol === "oi"
              ? a.openInterestUsd
              : a.volume24h;
      const vb =
        sortCol === "price"
          ? b.price
          : sortCol === "change"
            ? b.change24h
            : sortCol === "oi"
              ? b.openInterestUsd
              : b.volume24h;
      if (va === vb) {
        return a.displayLabel.localeCompare(b.displayLabel);
      }
      return (va - vb) * dir;
    });
  }, [allRows, favOnly, favorites, activeTab, perpCat, search, sortCol, sortDir]);

  const handleSort = (col: SortCol) => {
    if (sortCol === col) {
      setSortDir((d) => (d === "desc" ? "asc" : "desc"));
    } else {
      setSortCol(col);
      setSortDir(col === "symbol" ? "asc" : "desc");
    }
  };

  const renderSortIcon = (col: SortCol) => (
    <ChevronDown
      className={`w-3 h-3 shrink-0 transition-transform duration-150 ${
        sortCol === col ? "text-white" : "text-[#585c6e]"
      } ${sortCol === col && sortDir === "asc" ? "rotate-180" : ""}`}
    />
  );

  const isPanel = presentation === "panel";
  const showOpenInterestCol = activeTab === "PERP" && !favOnly;
  const dropdownGridClass = showOpenInterestCol
    ? "grid-cols-[minmax(170px,1.7fr)_minmax(96px,1fr)_minmax(82px,0.85fr)_minmax(92px,0.95fr)_minmax(96px,1fr)]"
    : "grid-cols-[minmax(190px,1.9fr)_minmax(108px,1.05fr)_minmax(92px,0.9fr)_minmax(104px,1fr)]";

  return (
    <div
      style={!isPanel && maxHeightPx ? { height: `${maxHeightPx}px` } : undefined}
      className={`flex flex-col min-h-0 bg-[#080910] text-[#f4f5f8] select-none ${
        isPanel
          ? "h-full w-full"
          : "w-[min(calc(100vw-1.5rem),700px)] h-[min(calc(100dvh-140px),560px)] rounded-[6px] border border-white/[0.11] shadow-[0_24px_64px_rgba(0,0,0,0.78)] overflow-hidden"
      }`}
    >
      {/* Top Tabs Bar (★ | Perps | Spot | EVM Devnet) */}
      <div className="shrink-0 h-10 px-3 border-b border-white/[0.07] flex items-center gap-1 bg-[#090a12]">
        <button
          type="button"
          onClick={() => setFavOnly((v) => !v)}
          aria-pressed={favOnly}
          aria-label="Favorite markets"
          title="Favorites"
          className={`h-7 w-6 -ml-[5.5px] inline-flex items-center justify-center rounded-[3px] transition-colors cursor-pointer active:scale-[0.96] shrink-0 ${
            favOnly
              ? "bg-[#f5c95c]/15 text-[#f5c95c]"
              : "text-[#6d7184] hover:text-[#f5c95c] hover:bg-white/[0.04]"
          }`}
        >
          <Star className="w-3.5 h-3.5" fill={favOnly ? "currentColor" : "none"} />
        </button>

        <button
          type="button"
          onClick={() => {
            setFavOnly(false);
            onActiveTabChange("PERP");
          }}
          aria-pressed={!favOnly && activeTab === "PERP"}
          className={`h-7 px-2 rounded-[3px] text-[12.5px] inline-flex items-center gap-1.5 transition-colors cursor-pointer active:scale-[0.96] shrink-0 ${
            !favOnly && activeTab === "PERP"
              ? "bg-white/[0.1] text-white font-semibold"
              : "text-[#8a8f9e] hover:text-white hover:bg-white/[0.04]"
          }`}
        >
          <span>Perps</span>
          <span className="font-mono text-[10.5px] text-[#6d7184] tabular-nums">
            {perps.length}
          </span>
        </button>

        <button
          type="button"
          onClick={() => {
            setFavOnly(false);
            onActiveTabChange("SPOT");
          }}
          aria-pressed={!favOnly && activeTab === "SPOT"}
          className={`h-7 px-2 rounded-[3px] text-[12.5px] inline-flex items-center gap-1.5 transition-colors cursor-pointer active:scale-[0.96] shrink-0 ${
            !favOnly && activeTab === "SPOT"
              ? "bg-white/[0.1] text-white font-semibold"
              : "text-[#8a8f9e] hover:text-white hover:bg-white/[0.04]"
          }`}
        >
          <span>Spot</span>
          <span className="font-mono text-[10.5px] text-[#6d7184] tabular-nums">
            {spots.length}
          </span>
        </button>

        <button
          type="button"
          onClick={() => {
            setFavOnly(false);
            onActiveTabChange("EVM");
          }}
          aria-pressed={!favOnly && activeTab === "EVM"}
          className={`h-7 px-2 rounded-[3px] text-[12.5px] inline-flex items-center gap-1.5 transition-colors cursor-pointer active:scale-[0.96] shrink-0 ${
            !favOnly && activeTab === "EVM"
              ? "bg-white/[0.1] text-white font-semibold"
              : "text-[#8a8f9e] hover:text-white hover:bg-white/[0.04]"
          }`}
        >
          <span>EVM</span>
          <span className="font-mono text-[9.5px] uppercase tracking-[0.04em] px-1 py-[2px] rounded-[2px] bg-[#45f3ff]/12 text-[#45f3ff] border border-[#45f3ff]/25 leading-none">
            Devnet
          </span>
        </button>
      </div>

      {!favOnly && activeTab === "EVM" ? (
        <div className="flex-1 min-h-0 flex flex-col bg-[#080910]">
          {/* Live EVM Devnet WSS Status Bar */}
          <div className="shrink-0 px-3 py-1.5 border-b border-white/[0.06] bg-[#080910] flex items-center justify-between gap-2 font-mono text-[10.5px] tabular-nums">
            <div className="flex items-center gap-1.5 min-w-0">
              <span
                className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                  devnetInfo?.wsConnected || devnetInfo?.reachable ? "bg-[#3cffb2]" : "bg-[#45f3ff]"
                }`}
              />
              <span className="text-[#a9aec0] truncate">
                {devnetInfo?.latestBlock
                  ? `#${devnetInfo.latestBlock.toLocaleString("en-US")}`
                  : `Chain ${devnetInfo?.chainId ?? 19529}`}
              </span>
              <span className="text-[#585c6e]">·</span>
              <span className="text-[#7e8192]">{evmTokens.length} tokens</span>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              <a
                href={devnetInfo?.explorerUrl || "https://evm-explorer.devnet.lighterevm.axiom.xyz"}
                target="_blank"
                rel="noopener noreferrer"
                className="text-[#7e8192] hover:text-white inline-flex items-center gap-0.5 transition-colors"
              >
                <span>Explorer</span>
                <ExternalLink className="w-2.5 h-2.5" />
              </a>
              <a
                href={devnetInfo?.faucetUrl || "https://faucet.devnet.lighterevm.axiom.xyz"}
                target="_blank"
                rel="noopener noreferrer"
                className="text-[#45f3ff]/85 hover:text-[#45f3ff] inline-flex items-center gap-0.5 transition-colors"
              >
                <span>Faucet</span>
                <ExternalLink className="w-2.5 h-2.5" />
              </a>
            </div>
          </div>

          {/* Search Bar aligned to 10.5px rail */}
          <div className="shrink-0 px-3 py-2 border-b border-white/[0.06] bg-[#090a12]">
            <div className="flex items-center gap-2 h-8 px-2.5 rounded-[4px] bg-[#06060c] border border-white/[0.09] focus-within:border-[#45f3ff]/45">
              <Search className="w-3.5 h-3.5 text-[#6d7184] shrink-0" />
              <input
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="Search TKA, TKB, WETH, 0x..."
                aria-label="Search EVM Devnet tokens"
                className="bg-transparent outline-none text-[12.5px] text-white placeholder:text-[#585c6e] w-full min-w-0"
              />
              {search && (
                <button
                  type="button"
                  onClick={() => setSearch("")}
                  className="text-[#6d7184] hover:text-white cursor-pointer shrink-0"
                >
                  <X className="w-3.5 h-3.5" />
                </button>
              )}
            </div>
          </div>

          {/* Column Headers aligned to px-3 */}
          <div className="shrink-0 grid grid-cols-[minmax(0,1fr)_74px_96px] items-center gap-1.5 px-3 h-8 border-b border-white/[0.07] bg-[#0b0c14] text-[11px] text-[#7e8192]">
            <span>Token</span>
            <span className="text-right">Liq / Holders</span>
            <span className="text-right">Price</span>
          </div>

          {/* Live Indexed Token Rows */}
          <div className="flex-1 min-h-0 overflow-y-auto divide-y divide-white/[0.035]">
            {evmLoading && filteredEvmTokens.length === 0 ? (
              <div className="py-10 text-center font-mono text-[11.5px] text-[#6d7184]">
                Syncing EVM Devnet index...
              </div>
            ) : filteredEvmTokens.length === 0 ? (
              <div className="py-10 text-center font-mono text-[11.5px] text-[#6d7184]">
                No EVM Devnet tokens match &ldquo;{search}&rdquo;
              </div>
            ) : (
              filteredEvmTokens.map((tok) => {
                const isSel =
                  Boolean(selectedEvmAddress) &&
                  selectedEvmAddress!.toLowerCase() === tok.address.toLowerCase();
                const up = tok.change24hPct >= 0;
                const hasPrice = typeof tok.priceUsd === "number" && tok.priceUsd > 0;
                return (
                  <button
                    key={tok.address}
                    type="button"
                    onClick={() => {
                      onSelectEvmToken?.(tok.address);
                      onCloseDropdown?.();
                    }}
                    className={`relative w-full grid grid-cols-[minmax(0,1fr)_74px_96px] items-center gap-1.5 px-3 py-2 text-left cursor-pointer transition-colors ${
                      isSel ? "bg-[#45f3ff]/[0.08]" : "hover:bg-white/[0.038]"
                    }`}
                  >
                    {isSel && (
                      <span
                        aria-hidden="true"
                        className="absolute left-0 top-1 bottom-1 w-[2px] bg-[#45f3ff] rounded-r"
                      />
                    )}

                    <div className="min-w-0 flex items-center gap-2">
                      <MarketAvatar
                        symbol={tok.symbol}
                        kind="SPOT"
                        baseSymbol={tok.symbol}
                        size={26}
                      />
                      <div className="min-w-0 leading-tight">
                        <div className="flex items-center gap-1.5">
                          <span className="truncate font-semibold text-[12.5px] text-white">
                            {tok.symbol}
                          </span>
                          {tok.tradesTotal > 0 && (
                            <span className="font-mono text-[9.5px] px-1 py-[1px] rounded-[2px] bg-[#3cffb2]/12 text-[#3cffb2] leading-none shrink-0">
                              DEX
                            </span>
                          )}
                        </div>
                        <div className="truncate text-[10.5px] text-[#6d7184] mt-0.5">
                          {tok.name}
                        </div>
                      </div>
                    </div>

                    <div className="text-right font-mono tabular-nums leading-tight whitespace-nowrap">
                      <div className="text-[11.5px] text-[#c7cbd6]">
                        {tok.liquidityUsd > 0 ? fmtUsd(tok.liquidityUsd, true) : "—"}
                      </div>
                      <div className="text-[10px] text-[#6d7184] mt-0.5">
                        {tok.holdersCount} hld
                      </div>
                    </div>

                    <div className="text-right font-mono tabular-nums leading-tight whitespace-nowrap">
                      <div className="text-[12.5px] font-semibold text-white">
                        {hasPrice ? fmtMarketPrice(tok.priceUsd!) : "—"}
                      </div>
                      <div
                        className={`text-[10.5px] mt-0.5 ${
                          !hasPrice
                            ? "text-[#585c6e]"
                            : tok.tradesTotal > 0
                              ? up
                                ? "text-[#3cffb2]"
                                : "text-[#ff6678]"
                              : "text-[#6d7184]"
                        }`}
                      >
                        {!hasPrice
                          ? "No pool"
                          : tok.tradesTotal > 0
                            ? `${tok.tradesTotal} swaps`
                            : "Ref"}
                      </div>
                    </div>
                  </button>
                );
              })
            )}
          </div>
        </div>
      ) : (
        <>

      {/* Category Filter Strip (Perps only) */}
      {!favOnly && activeTab === "PERP" && (
        <div
          className={`shrink-0 border-b border-white/[0.06] flex items-center overflow-x-auto bg-[#080910] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden ${
            isPanel ? "px-3 py-1.5 justify-between gap-0.5" : "px-3 py-1.5 gap-1"
          }`}
        >
          {PERP_CATS.map((cat) => {
            const count = perpCategoryCounts[cat.id];
            if (cat.id !== "ALL" && count === 0) return null;
            const active = perpCat === cat.id;
            return (
              <button
                key={cat.id}
                type="button"
                onClick={() => setPerpCat(cat.id)}
                className={`h-6 rounded-[3px] whitespace-nowrap inline-flex items-center transition-colors cursor-pointer shrink-0 ${
                  isPanel ? "px-1.5 text-[11px] gap-0.5" : "px-2 text-[11.5px] gap-1"
                } ${
                  active
                    ? "bg-[#45f3ff]/15 text-[#45f3ff] font-medium"
                    : "text-[#7e8192] hover:text-white hover:bg-white/[0.04]"
                }`}
              >
                <span>{cat.label}</span>
                {cat.id !== "ALL" && (
                  <span
                    className={`opacity-65 tabular-nums ${
                      isPanel ? "text-[9.5px]" : "text-[10px]"
                    }`}
                  >
                    {count}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      )}

      {/* Full-Width Search Row (unified style across panel & dropdown) */}
      <div className="shrink-0 px-3 py-2 border-b border-white/[0.06] bg-[#090a12]">
        <div className="flex items-center gap-2 h-8 px-2.5 rounded-[4px] bg-[#06060c] border border-white/[0.09] focus-within:border-[#45f3ff]/45">
          <Search className="w-3.5 h-3.5 text-[#6d7184] shrink-0" />
          <input
            ref={searchInputRef}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="Search BTC, ETH, NVDA, XAU, LIT..."
            aria-label="Search markets"
            className="bg-transparent outline-none text-[12.5px] text-white placeholder:text-[#585c6e] w-full min-w-0"
          />
          {search && (
            <button
              type="button"
              onClick={() => setSearch("")}
              className="text-[#6d7184] hover:text-white cursor-pointer shrink-0"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          )}
        </div>
      </div>

      {/* Column Headers */}
      {isPanel ? (
        <div className="shrink-0 grid grid-cols-[minmax(0,1fr)_74px_96px] items-center gap-1.5 px-3 h-8 border-b border-white/[0.07] bg-[#0b0c14] text-[11px] text-[#7e8192]">
          <button
            type="button"
            onClick={() => handleSort("symbol")}
            className="inline-flex items-center gap-1 hover:text-white cursor-pointer text-left"
          >
            <span>Market</span>
            {renderSortIcon("symbol")}
          </button>

          <button
            type="button"
            onClick={() => handleSort("volume")}
            className="inline-flex items-center justify-end gap-0.5 hover:text-white cursor-pointer whitespace-nowrap"
          >
            <span>Vol 24h</span>
            {renderSortIcon("volume")}
          </button>

          <button
            type="button"
            onClick={() => handleSort("price")}
            className="inline-flex items-center justify-end gap-0.5 hover:text-white cursor-pointer whitespace-nowrap"
          >
            <span>Price</span>
            {renderSortIcon("price")}
          </button>
        </div>
      ) : (
        <div
          className={`shrink-0 grid ${dropdownGridClass} items-center gap-2 px-3.5 h-8 border-b border-white/[0.07] bg-[#0b0c14] text-[11px] text-[#7e8192]`}
        >
          <button
            type="button"
            onClick={() => handleSort("symbol")}
            className="inline-flex items-center gap-1 hover:text-white cursor-pointer text-left"
          >
            <span>Market</span>
            {renderSortIcon("symbol")}
          </button>
          <button
            type="button"
            onClick={() => handleSort("price")}
            className="inline-flex items-center justify-end gap-1 hover:text-white cursor-pointer"
          >
            <span>Price</span>
            {renderSortIcon("price")}
          </button>
          <button
            type="button"
            onClick={() => handleSort("change")}
            className="inline-flex items-center justify-end gap-1 hover:text-white cursor-pointer"
          >
            <span>24h Change</span>
            {renderSortIcon("change")}
          </button>
          <button
            type="button"
            onClick={() => handleSort("volume")}
            className="inline-flex items-center justify-end gap-1 hover:text-white cursor-pointer"
          >
            <span>24h Vol</span>
            {renderSortIcon("volume")}
          </button>
          {showOpenInterestCol && (
            <button
              type="button"
              onClick={() => handleSort("oi")}
              className="inline-flex items-center justify-end gap-1 hover:text-white cursor-pointer"
            >
              <span>Open Interest</span>
              {renderSortIcon("oi")}
            </button>
          )}
        </div>
      )}

      {/* Scrollable Market List */}
      <div className="relative flex-1 min-h-0 flex flex-col">
        <div className="flex-1 min-h-0 overflow-y-auto divide-y divide-white/[0.035]">
          {filteredRows.length === 0 ? (
            <div className="px-4 py-10 text-center text-[12.5px] text-[#6d7184]">
              {favOnly
                ? "No favorite markets yet — click ★ next to any pair."
                : "No markets matching your filter."}
            </div>
          ) : (
            filteredRows.map((row, rowIdx) => (
              <MarketListRow
                key={row.key}
                row={row}
                isPanel={isPanel}
                isSelected={
                  row.marketId === selectedMarketId && row.kind === selectedKind
                }
                isFav={favorites.has(row.key)}
                flash={tickFlash[row.key]}
                isPriorityAvatar={rowIdx < 24}
                showOpenInterestCol={showOpenInterestCol}
                dropdownGridClass={dropdownGridClass}
                onSelectMarket={onSelectMarket}
                onToggleFavorite={onToggleFavorite}
                onHoverStart={onHoverMarket ? handleRowHoverStart : undefined}
                onHoverEnd={onHoverMarket ? handleRowHoverEnd : undefined}
                onCloseDropdown={onCloseDropdown}
              />
            ))
          )}
        </div>
      </div>
        </>
      )}
    </div>
  );
};

export const TradeMarketsPanel = React.memo(TradeMarketsPanelInner);
