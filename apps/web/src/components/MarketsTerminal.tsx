import React, { useEffect, useRef, useState } from "react";
import type { LaunchMode } from "@lighter-pad/shared";
import { Check, ChevronDown, LayoutGrid, List, Search, X, Zap } from "lucide-react";
import type { LaunchListItem } from "../lib/api";
import { fmtAgo, fmtChange24h, fmtUsd } from "../lib/format";
import { DotMatrixIcon } from "./DotMatrixIcon";
import type { EcosystemRealm } from "./IgnitionBanner";
import { LedProgressBar } from "./LedProgressBar";
import { PixelEmblem } from "./PixelEmblem";

export type MarketSortOption = "mcap" | "volume" | "grad" | "newest";
export type EvmSubFilter = "ALL" | "EVM_PERP_BACKED" | "EVM_CLASSIC_REWARDS";
export type GradFilter = "ALL" | "GRADUATED";
export type QuickBuyPreset = number;
const QUICK_BUY_PRESETS = [50, 250, 1000] as const;
const SORT_OPTIONS: readonly { id: MarketSortOption; label: string }[] = [
  { id: "mcap", label: "Market Cap" },
  { id: "volume", label: "24h Volume" },
  { id: "grad", label: "Graduation %" },
  { id: "newest", label: "Newest" },
];

function fmtQuickBuyAmount(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "$0";
  if (n >= 1_000_000) {
    const m = n / 1_000_000;
    return `$${Number.isInteger(m) ? m : Number(m.toFixed(1))}M`;
  }
  if (n >= 1_000) {
    const k = n / 1_000;
    return `$${Number.isInteger(k) ? k : Number(k.toFixed(1))}K`;
  }
  return `$${Number.isInteger(n) ? n : Number(n.toFixed(2))}`;
}
type ViewStyle = "cards" | "list";

export interface RowFlashState {
  id: string;
  side: "BUY" | "SELL" | "CYAN";
  nonce: number;
}

interface MarketsTerminalProps {
  realm: EcosystemRealm;
  launches: LaunchListItem[];
  realmLaunches: LaunchListItem[];
  loading: boolean;
  evmFilter: EvmSubFilter;
  gradFilter: GradFilter;
  sortBy: MarketSortOption;
  search: string;
  quickPreset: QuickBuyPreset;
  priceChanges: Record<string, number>;
  busyLaunchId: string | null;
  flashRow: RowFlashState | null;
  onEvmFilterChange: (filter: EvmSubFilter) => void;
  onGradFilterChange: (filter: GradFilter) => void;
  onSortChange: (sort: MarketSortOption) => void;
  onSearchChange: (value: string) => void;
  onQuickPresetChange: (preset: QuickBuyPreset) => void;
  onClearSearch: () => void;
  onSelectToken: (id: string) => void;
  onQuickBuy: (launch: LaunchListItem, amountUsdc: number) => void;
  onOpenLaunch: (mode?: LaunchMode) => void;
}

function getModeStyle(mode: LaunchMode): {
  short: string;
  color: string;
  pillClass: string;
} {
  if (mode === "EVM_PERP_BACKED") {
    return {
      short: "PERP",
      color: "#3cffb2",
      pillClass: "text-[#3cffb2] bg-[#3cffb2]/10 border-[#3cffb2]/25",
    };
  }
  if (mode === "EVM_CLASSIC_REWARDS") {
    return {
      short: "YIELD",
      color: "#45f3ff",
      pillClass: "text-[#45f3ff] bg-[#45f3ff]/10 border-[#45f3ff]/25",
    };
  }
  return {
    short: "CORE",
    color: "#f5c95c",
    pillClass: "text-[#f5c95c] bg-[#f5c95c]/10 border-[#f5c95c]/25",
  };
}

function getSimpleInfoLabel(item: LaunchListItem): string {
  if (item.perpBacking) {
    return `${item.perpBacking.direction} ${item.perpBacking.leverage}x ${item.perpBacking.symbol}`;
  }
  if (item.spotRewards) {
    return `${item.spotRewards.rewardSymbol} REWARDS`;
  }
  if (item.coreTicker) {
    return item.coreTicker.targetSpotPair;
  }
  return "LIGHTER";
}

function fmtCompactAge(ts: number): string {
  return fmtAgo(ts);
}

function resolveChangePct(item: LaunchListItem, priceChanges: Record<string, number>): number {
  const real = priceChanges[item.id];
  if (typeof real === "number" && Number.isFinite(real)) return real;
  const basePrice = Math.max(
    1e-12,
    item.priceUsdc / (1 + Math.min(2, item.realUsdcReserve / 12_000)),
  );
  return basePrice > 0 ? ((item.priceUsdc - basePrice) / basePrice) * 100 : 0;
}

export const MarketsTerminal: React.FC<MarketsTerminalProps> = ({
  realm,
  launches,
  realmLaunches,
  loading,
  evmFilter,
  gradFilter,
  sortBy,
  search,
  quickPreset,
  priceChanges,
  busyLaunchId,
  flashRow,
  onEvmFilterChange,
  onGradFilterChange,
  onSortChange,
  onSearchChange,
  onQuickPresetChange,
  onClearSearch,
  onSelectToken,
  onQuickBuy,
  onOpenLaunch,
}) => {
  const [viewStyle, setViewStyle] = useState<ViewStyle>("cards");
  const [sortOpen, setSortOpen] = useState(false);
  const [customDraft, setCustomDraft] = useState<string>(() => String(quickPreset));
  const [confirmedMap, setConfirmedMap] = useState<Record<string, number>>({});
  const sortMenuRef = useRef<HTMLDivElement | null>(null);
  const lastQuickBuyIdRef = useRef<string | null>(null);
  const confirmTimersRef = useRef<Record<string, ReturnType<typeof setTimeout>>>({});

  useEffect(() => {
    if (!sortOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (sortMenuRef.current && !sortMenuRef.current.contains(e.target as Node)) {
        setSortOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setSortOpen(false);
    };
    document.addEventListener("mousedown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [sortOpen]);

  useEffect(() => {
    const parsed = Number(customDraft);
    if (!Number.isFinite(parsed) || parsed !== quickPreset) {
      setCustomDraft(String(quickPreset));
    }
    // Sync when quickPreset changes externally (e.g. clicking a preset button)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [quickPreset]);

  // Trigger clean emerald confirmation on the exact Quick Buy button that just filled
  useEffect(() => {
    if (!flashRow || flashRow.side !== "BUY") return;
    if (lastQuickBuyIdRef.current !== flashRow.id) return;

    const id = flashRow.id;
    lastQuickBuyIdRef.current = null;
    setConfirmedMap((prev) => ({ ...prev, [id]: flashRow.nonce }));

    if (confirmTimersRef.current[id]) {
      clearTimeout(confirmTimersRef.current[id]);
    }
    confirmTimersRef.current[id] = setTimeout(() => {
      setConfirmedMap((prev) => {
        if (!(id in prev)) return prev;
        const next = { ...prev };
        delete next[id];
        return next;
      });
      delete confirmTimersRef.current[id];
    }, 850);
  }, [flashRow]);

  useEffect(() => {
    return () => {
      Object.values(confirmTimersRef.current).forEach((t) => clearTimeout(t));
    };
  }, []);

  const triggerQuickBuy = (item: LaunchListItem) => {
    lastQuickBuyIdRef.current = item.id;
    onQuickBuy(item, quickPreset);
  };

  const evmCounts = {
    ALL: realmLaunches.length,
    EVM_PERP_BACKED: realmLaunches.filter((x) => x.mode === "EVM_PERP_BACKED").length,
    EVM_CLASSIC_REWARDS: realmLaunches.filter((x) => x.mode === "EVM_CLASSIC_REWARDS").length,
  };

  const presetLabel = fmtQuickBuyAmount(quickPreset);
  const isCustomAmount = !QUICK_BUY_PRESETS.some((p) => p === quickPreset);

  const flashClassFor = (id: string) => {
    if (!flashRow || flashRow.id !== id) return "";
    if (flashRow.side === "BUY") return "animate-flash-buy";
    if (flashRow.side === "SELL") return "animate-flash-sell";
    return "animate-flash-cyan";
  };

  return (
    <div>
      {/* SINGLE UNIFIED TOOLBAR: Category Tabs + All/Graduated + Search | Quick Buy + Cards/List + Sort */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-white/[0.07] bg-[#090a10] px-3 py-2">
        <div className="flex flex-wrap items-center gap-2.5">
          {/* Category Filters first */}
          {realm === "EVM" ? (
            <div
              role="tablist"
              aria-label="EVM market filters"
              className="flex flex-wrap items-center gap-1 text-[13px]"
            >
              {(
                [
                  { id: "ALL", label: "All Markets", dot: null },
                  { id: "EVM_PERP_BACKED", label: "Perp-Backed", dot: "#3cffb2" },
                  { id: "EVM_CLASSIC_REWARDS", label: "Spot Rewards", dot: "#45f3ff" },
                ] as const
              ).map((tab) => {
                const active = evmFilter === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    role="tab"
                    aria-selected={active}
                    onClick={() => onEvmFilterChange(tab.id)}
                    className={`h-9 px-3 rounded-[3px] inline-flex items-center gap-1.5 transition-[background-color,color,transform] duration-150 active:scale-[0.96] cursor-pointer ${
                      active
                        ? "bg-white/[0.09] text-white font-medium"
                        : "text-[#8a8f9e] hover:text-white hover:bg-white/[0.03]"
                    }`}
                  >
                    {tab.dot && (
                      <span
                        className="w-1.5 h-1.5 rounded-[1px]"
                        style={{ backgroundColor: tab.dot }}
                        aria-hidden="true"
                      />
                    )}
                    <span>{tab.label}</span>
                    <span className="font-mono text-[11.5px] text-[#6d7184] tabular-nums">
                      {evmCounts[tab.id]}
                    </span>
                  </button>
                );
              })}
            </div>
          ) : (
            <div className="flex items-center gap-2 text-[13px] px-1">
              <span className="w-1.5 h-1.5 rounded-[1px] bg-[#f5c95c]" aria-hidden="true" />
              <span className="font-medium text-white">Lighter Core</span>
              <span className="font-mono text-[11.5px] text-[#6d7184] tabular-nums">
                {realmLaunches.length}
              </span>
            </div>
          )}

          <span className="h-4 w-px bg-white/[0.08] hidden sm:inline-block" />

          {/* All / Graduated Switcher */}
          <div
            role="group"
            aria-label="Graduation filter"
            className="flex items-center h-9 bg-[#06060c] border border-white/[0.08] rounded-[3px] p-0.5 font-mono text-[12px]"
          >
            <button
              type="button"
              aria-pressed={gradFilter === "ALL"}
              onClick={() => onGradFilterChange("ALL")}
              className={`h-full px-3 rounded-[2px] transition-colors cursor-pointer ${
                gradFilter === "ALL"
                  ? "bg-white/[0.11] text-white font-medium"
                  : "text-[#8a8f9e] hover:text-white"
              }`}
            >
              All
            </button>
            <button
              type="button"
              aria-pressed={gradFilter === "GRADUATED"}
              onClick={() => onGradFilterChange("GRADUATED")}
              className={`h-full px-3 rounded-[2px] transition-colors cursor-pointer ${
                gradFilter === "GRADUATED"
                  ? "bg-[#3cffb2]/15 text-[#3cffb2] font-semibold"
                  : "text-[#8a8f9e] hover:text-white"
              }`}
            >
              Graduated
            </button>
          </div>

          {/* Search Input after filter buttons */}
          <div className="flex items-center gap-2 h-9 px-3 bg-[#06060c] border border-white/[0.08] focus-within:border-white/25 rounded-[3px] text-[#7e8192] w-full sm:w-64 lg:w-72 transition-colors">
            <Search className="w-4 h-4 opacity-60 shrink-0" strokeWidth={1.8} />
            <input
              value={search}
              onChange={(e) => onSearchChange(e.target.value)}
              placeholder="Search markets or address..."
              className="bg-transparent outline-none text-white placeholder:text-[#666a7c] w-full text-[13px] font-sans"
            />
            {search && (
              <button
                type="button"
                onClick={onClearSearch}
                aria-label="Clear search"
                className="text-[#7e8192] hover:text-white cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            )}
          </div>
        </div>

        {/* Right Group: Quick Buy (⚡ + Custom Input + Presets) -> View Switch (Cards / List) -> Sort */}
        <div className="flex flex-wrap items-center gap-2">
          <div
            className={`flex items-center gap-1 bg-[#06060c] border rounded-[3px] px-2 h-9 transition-colors ${
              isCustomAmount
                ? "border-[#45f3ff]/35"
                : "border-white/[0.08] focus-within:border-[#45f3ff]/40"
            }`}
          >
            <Zap
              className="w-3.5 h-3.5 text-[#45f3ff] shrink-0 mr-0.5"
              strokeWidth={2.2}
              aria-hidden="true"
            />
            <label className="inline-flex items-center gap-0.5 px-1.5 h-6 rounded-[2px] bg-white/[0.04] focus-within:bg-[#45f3ff]/10 transition-colors cursor-text">
              <span
                className={`font-mono text-[12px] select-none ${
                  isCustomAmount ? "text-[#45f3ff]" : "text-[#7e8192]"
                }`}
              >
                $
              </span>
              <input
                type="text"
                inputMode="decimal"
                value={customDraft}
                onChange={(e) => {
                  const cleaned = e.target.value.replace(/[^0-9.]/g, "");
                  const parts = cleaned.split(".");
                  const normalized =
                    parts.length > 2 ? `${parts[0]}.${parts.slice(1).join("")}` : cleaned;
                  setCustomDraft(normalized);
                  const num = Number(normalized);
                  if (Number.isFinite(num) && num > 0) {
                    onQuickPresetChange(Math.min(1_000_000, num));
                  }
                }}
                onBlur={() => {
                  const num = Number(customDraft);
                  if (!Number.isFinite(num) || num <= 0) {
                    setCustomDraft(String(quickPreset));
                  } else {
                    const clamped = Math.min(1_000_000, num);
                    setCustomDraft(String(clamped));
                    if (clamped !== quickPreset) onQuickPresetChange(clamped);
                  }
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.currentTarget.blur();
                  }
                }}
                aria-label="Custom Quick Buy USDC amount"
                placeholder="250"
                className="w-14 bg-transparent outline-none font-mono text-[12px] font-medium text-white placeholder:text-[#5b5f72] tabular-nums"
              />
            </label>

            <span className="h-3.5 w-px bg-white/[0.09] mx-1 shrink-0" />

            {QUICK_BUY_PRESETS.map((preset) => {
              const active = quickPreset === preset;
              return (
                <button
                  key={preset}
                  type="button"
                  onClick={() => {
                    onQuickPresetChange(preset);
                    setCustomDraft(String(preset));
                  }}
                  className={`px-2 text-center font-mono text-[12px] tabular-nums py-1 rounded-[2px] transition-[background-color,color,transform] duration-150 active:scale-[0.96] cursor-pointer ${
                    active
                      ? "bg-[#45f3ff]/15 text-[#45f3ff] font-medium"
                      : "text-[#8a8f9e] hover:text-white"
                  }`}
                >
                  {fmtQuickBuyAmount(preset)}
                </button>
              );
            })}
          </div>

          {/* Cards (default) / List Toggle — between Quick Buy and Sort */}
          <div
            role="group"
            aria-label="View layout"
            className="flex items-center h-9 bg-[#06060c] border border-white/[0.08] rounded-[3px] p-0.5"
          >
            <button
              type="button"
              title="Cards view"
              aria-pressed={viewStyle === "cards"}
              onClick={() => setViewStyle("cards")}
              className={`h-full px-2.5 rounded-[2px] inline-flex items-center justify-center transition-colors cursor-pointer ${
                viewStyle === "cards"
                  ? "bg-white/[0.11] text-white"
                  : "text-[#7e8192] hover:text-white"
              }`}
            >
              <LayoutGrid className="w-4 h-4" strokeWidth={1.8} />
            </button>
            <button
              type="button"
              title="List view"
              aria-pressed={viewStyle === "list"}
              onClick={() => setViewStyle("list")}
              className={`h-full px-2.5 rounded-[2px] inline-flex items-center justify-center transition-colors cursor-pointer ${
                viewStyle === "list"
                  ? "bg-white/[0.11] text-white"
                  : "text-[#7e8192] hover:text-white"
              }`}
            >
              <List className="w-4 h-4" strokeWidth={1.8} />
            </button>
          </div>

          <div ref={sortMenuRef} className="relative">
            <button
              type="button"
              aria-haspopup="listbox"
              aria-expanded={sortOpen}
              aria-label="Sort markets"
              onClick={() => setSortOpen((v) => !v)}
              className={`h-9 px-3 bg-[#06060c] border rounded-[3px] inline-flex items-center gap-1.5 font-mono text-[12px] transition-colors cursor-pointer ${
                sortOpen
                  ? "border-white/25 text-white"
                  : "border-white/[0.08] hover:border-white/[0.18] text-[#c7cbd6]"
              }`}
            >
              <span className="text-[#7e8192]">Sort:</span>
              <span className="text-white font-medium">
                {SORT_OPTIONS.find((o) => o.id === sortBy)?.label ?? "Market Cap"}
              </span>
              <ChevronDown
                className={`w-3.5 h-3.5 text-[#7e8192] ml-1 shrink-0 transition-transform duration-150 ${
                  sortOpen ? "rotate-180 text-white" : ""
                }`}
                strokeWidth={2}
              />
            </button>

            {sortOpen && (
              <div
                role="listbox"
                aria-label="Sort markets"
                className="absolute right-0 top-[calc(100%+5px)] z-40 min-w-[168px] p-1 rounded-[4px] bg-[#0c0e16]/98 backdrop-blur-md border border-white/[0.11] shadow-[0_14px_34px_-10px_rgba(0,0,0,0.9)] font-mono text-[12px]"
              >
                {SORT_OPTIONS.map((opt) => {
                  const active = opt.id === sortBy;
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      role="option"
                      aria-selected={active}
                      onClick={() => {
                        onSortChange(opt.id);
                        setSortOpen(false);
                      }}
                      className={`w-full px-2.5 py-1.5 rounded-[3px] flex items-center justify-between gap-3 text-left transition-colors cursor-pointer ${
                        active
                          ? "bg-white/[0.09] text-white font-medium"
                          : "text-[#9ea3b4] hover:text-white hover:bg-white/[0.05]"
                      }`}
                    >
                      <span>{opt.label}</span>
                      {active && (
                        <Check className="w-3.5 h-3.5 text-[#45f3ff] shrink-0" strokeWidth={2.4} />
                      )}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </div>

      {/* BODY: LOADING / EMPTY / CARDS (DEFAULT) / LIST */}
      {loading ? (
        viewStyle === "cards" ? (
          <div className="p-2.5 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4 gap-2.5">
            {Array.from({ length: 4 }).map((_, i) => (
              <div
                key={i}
                className="p-4 border border-white/[0.07] bg-[#090a10] rounded-[4px] space-y-4 animate-pulse"
              >
                <div className="flex items-center gap-3">
                  <div className="w-12 h-12 rounded-[3px] bg-white/[0.06]" />
                  <div className="space-y-1.5 flex-1">
                    <div className="h-4 w-28 bg-white/[0.07] rounded-[2px]" />
                    <div className="h-3 w-36 bg-white/[0.04] rounded-[2px]" />
                  </div>
                </div>
                <div className="h-3 w-24 bg-white/[0.05] rounded-[2px]" />
                <div className="h-8 w-full bg-white/[0.05] rounded-[3px]" />
              </div>
            ))}
          </div>
        ) : (
          <div className="border border-white/[0.07] bg-[#08090e] divide-y divide-white/[0.045]">
            {Array.from({ length: 4 }).map((_, i) => (
              <div key={i} className="px-4 py-4 flex items-center justify-between gap-4 animate-pulse">
                <div className="flex items-center gap-3.5">
                  <div className="w-11 h-11 rounded-[3px] bg-white/[0.06]" />
                  <div className="space-y-1.5">
                    <div className="h-3.5 w-28 bg-white/[0.07] rounded-[2px]" />
                    <div className="h-2.5 w-32 bg-white/[0.04] rounded-[2px]" />
                  </div>
                </div>
                <div className="h-3.5 w-24 bg-white/[0.05] rounded-[2px] hidden md:block" />
                <div className="h-9 w-20 bg-white/[0.06] rounded-[3px]" />
              </div>
            ))}
          </div>
        )
      ) : launches.length === 0 ? (
        <div className="border border-white/[0.07] bg-[#08090e] py-16 px-4 flex flex-col items-center justify-center gap-3 text-center">
          <DotMatrixIcon variant="disconnected" size={34} accentColor="#ffffff" />
          <span className="font-mono text-[11px] uppercase tracking-widest text-[#7e8192]">
            {search.trim()
              ? "NO MATCHING MARKETS FOUND"
              : realm === "CORE"
                ? "NO LIGHTER CORE MARKETS YET"
                : "NO MARKETS IN THIS CATEGORY YET"}
          </span>
          <div className="flex items-center gap-2 mt-1">
            {search.trim() ? (
              <button
                type="button"
                onClick={onClearSearch}
                className="px-3 h-7 rounded-[2px] bg-white/[0.07] hover:bg-white/[0.12] border border-white/[0.09] text-[12px] text-white font-medium cursor-pointer"
              >
                Clear search
              </button>
            ) : (
              <button
                type="button"
                onClick={() =>
                  onOpenLaunch(
                    realm === "CORE"
                      ? "CORE_TICKER_LAUNCH"
                      : evmFilter === "ALL"
                        ? "EVM_PERP_BACKED"
                        : evmFilter,
                  )
                }
                className="px-3 h-7 rounded-[2px] bg-[#45f3ff] hover:bg-[#6ef5ff] text-[#05060b] text-[12px] font-semibold cursor-pointer"
              >
                + Launch Market
              </button>
            )}
          </div>
        </div>
      ) : viewStyle === "cards" ? (
        /* DEFAULT VIEW: LARGE PRO CARDS GRID */
        <div className="p-2.5 grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4 gap-2.5">
          {launches.map((item) => {
            const style = getModeStyle(item.mode);
            const infoLabel = getSimpleInfoLabel(item);
            const changePct = resolveChangePct(item, priceChanges);
            const up = changePct >= 0;
            const gradPct = Math.min(
              100,
              (item.realUsdcReserve / Math.max(1, item.graduationTargetUsdc)) * 100,
            );
            const isGraduated = gradPct >= 100 || item.graduated;
            const nearGrad = !isGraduated && gradPct >= 90;
            const isBusy = busyLaunchId === item.id;
            const isConfirmed = !isBusy && Boolean(confirmedMap[item.id]);

            return (
              <div
                key={item.id}
                onClick={() => onSelectToken(item.id)}
                className={`relative flex flex-col justify-between gap-3.5 p-4 rounded-[4px] border bg-[#090a10] hover:bg-[#0d0f17] transition-[background-color,border-color] duration-150 cursor-pointer ${
                  isConfirmed
                    ? "border-[#3cffb2]/55"
                    : nearGrad
                      ? "animate-grad-card border-[#3cffb2]/35"
                      : "border-white/[0.08] hover:border-white/[0.16]"
                }`}
              >
                {/* Non-remounting flash overlay so card & Quick Buy button NEVER flicker or disappear */}
                {flashRow?.id === item.id && (
                  <div
                    key={flashRow.nonce}
                    aria-hidden="true"
                    className={`pointer-events-none absolute inset-0 rounded-[4px] ${flashClassFor(item.id)}`}
                  />
                )}
                {/* Top Section (from top all the way down to Graduation): Big Avatar on left + Info & Top-Right Market Cap / 24h Change */}
                <div className="flex items-stretch gap-3.5">
                  <PixelEmblem
                    seedKey={item.id}
                    imageUrl={item.imageUrl}
                    alt={item.symbol}
                    accentColor={style.color}
                    size={84}
                  />

                  <div className="flex-1 min-w-0 flex flex-col justify-between">
                    {/* Upper block: Token Symbol/Name on left, Big Market Cap + 24h Change on top-right */}
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <div className="font-mono text-[18px] font-bold text-white tracking-[-0.015em] leading-tight truncate">
                          {item.symbol}
                        </div>
                        <div className="text-[13px] text-[#8a8f9e] truncate mt-0.5">
                          {item.name}
                        </div>
                      </div>

                      <div className="text-right font-mono tabular-nums shrink-0">
                        <div className="text-[22px] font-bold text-white leading-none tracking-[-0.02em]">
                          {fmtUsd(item.marketCapUsdc, true)}
                        </div>
                        <div
                          className={`text-[13px] font-semibold mt-1 leading-none ${
                            up ? "text-[#3cffb2]" : "text-[#ff335c]"
                          }`}
                        >
                          {fmtChange24h(changePct)}
                        </div>
                      </div>
                    </div>

                    {/* Lower line aligned with bottom of the 84px Avatar: LONG 5x BTC / Rewards */}
                    <div className="pt-2 font-mono">
                      <span className="text-[13px] text-[#e2e5ef] font-medium truncate block">
                        {infoLabel}
                      </span>
                    </div>
                  </div>
                </div>

                {/* Bottom: Age + LED Graduation + Quick Buy */}
                <div className="pt-3 border-t border-white/[0.06] flex items-center justify-between gap-3">
                  <div className="flex-1 min-w-0 space-y-1.5">
                    <div className="flex items-center justify-between font-mono text-[11px] tabular-nums">
                      <div className="flex items-center gap-2">
                        <span className="text-[#9ea3b4]">{fmtCompactAge(item.createdAt)}</span>
                        {!isGraduated && (
                          <span
                            className={`uppercase tracking-[0.08em] ${
                              nearGrad ? "text-[#3cffb2] font-semibold" : "text-[#6d7184]"
                            }`}
                          >
                            Graduation
                          </span>
                        )}
                      </div>
                      <span
                        className={
                          isGraduated || gradPct >= 65
                            ? "text-[#3cffb2] font-semibold"
                            : "text-[#c7cbd6]"
                        }
                      >
                        {isGraduated ? "GRADUATED" : `${gradPct.toFixed(1)}%`}
                      </span>
                    </div>
                    <LedProgressBar
                      pct={gradPct}
                      cells={14}
                      stretch
                      cellHeight={7}
                      accent={gradPct >= 65 ? "#3cffb2" : "#45f3ff"}
                    />
                  </div>

                  <button
                    type="button"
                    disabled={isBusy}
                    onClick={(e) => {
                      e.stopPropagation();
                      triggerQuickBuy(item);
                    }}
                    className={`quick-buy-btn shrink-0 min-w-[88px] px-3 h-10 rounded-[4px] font-mono font-semibold text-[13px] tabular-nums inline-flex items-center justify-center gap-1 cursor-pointer ${
                      isBusy
                        ? "quick-buy-btn--busy"
                        : isConfirmed
                          ? "quick-buy-btn--done"
                          : ""
                    }`}
                  >
                    <span className="relative z-10 inline-flex items-center gap-1">
                      {isConfirmed ? (
                        <Check className="w-3.5 h-3.5 shrink-0" strokeWidth={2.6} />
                      ) : (
                        <Zap
                          className={`w-3.5 h-3.5 shrink-0 ${isBusy ? "animate-pulse" : ""}`}
                          strokeWidth={2}
                        />
                      )}
                      <span>{presetLabel}</span>
                    </span>
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      ) : (
        /* SECOND VIEW: CLEAN LIST TABLE */
        <div className="border-b border-white/[0.07] bg-[#08090e] overflow-x-auto">
          <table className="w-full font-mono text-[13px] tabular-nums border-collapse text-left">
            <thead>
              <tr className="text-[11px] uppercase tracking-[0.08em] text-[#6d7184] border-b border-white/[0.07] bg-[#0b0c13]/90 text-left">
                <th className="py-2.5 pl-4 pr-3 font-medium">Market</th>
                {realm === "EVM" && <th className="py-2.5 px-3 font-medium">Engine</th>}
                <th className="py-2.5 px-3 font-medium" aria-label="Details" />
                <th className="py-2.5 px-3 font-medium">24h Vol</th>
                <th className="py-2.5 px-3 font-medium">Holders</th>
                <th className="py-2.5 px-3 font-medium">Graduation</th>
                <th className="py-2.5 px-3 font-medium">Age</th>
                <th className="py-2.5 pl-3 pr-4 font-medium text-right" aria-label="Buy" />
              </tr>
            </thead>
            <tbody className="divide-y divide-white/[0.06]">
              {launches.map((item) => {
                const style = getModeStyle(item.mode);
                const infoLabel = getSimpleInfoLabel(item);
                const gradPct = Math.min(
                  100,
                  (item.realUsdcReserve / Math.max(1, item.graduationTargetUsdc)) * 100,
                );
                const isBusy = busyLaunchId === item.id;
                const isConfirmed = !isBusy && Boolean(confirmedMap[item.id]);

                return (
                  <tr
                    key={item.id}
                    onClick={() => onSelectToken(item.id)}
                    className={`market-row cursor-pointer ${flashClassFor(item.id)}`}
                  >
                    <td className="py-4 pl-4 pr-3">
                      <div className="flex items-center gap-3.5">
                        <PixelEmblem
                          seedKey={item.id}
                          imageUrl={item.imageUrl}
                          alt={item.symbol}
                          accentColor={style.color}
                          size={44}
                        />
                        <div>
                          <div className="flex items-baseline gap-2.5">
                            <span className="text-[16px] font-bold text-white tracking-[-0.015em]">
                              {item.symbol}
                            </span>
                            <span className="text-[14px] font-semibold text-[#45f3ff]">
                              {fmtUsd(item.marketCapUsdc, true)}
                            </span>
                          </div>
                          <div className="text-[12px] text-[#8a8f9e] font-sans mt-0.5">
                            {item.name}
                          </div>
                        </div>
                      </div>
                    </td>

                    {realm === "EVM" && (
                      <td className="py-4 px-3">
                        <span
                          className={`inline-flex items-center gap-1.5 px-2 py-1 text-[11px] font-semibold tracking-[0.06em] border rounded-[2px] ${style.pillClass}`}
                        >
                          <span
                            className="w-1.5 h-1.5 rounded-[1px]"
                            style={{ backgroundColor: style.color }}
                          />
                          {style.short}
                        </span>
                      </td>
                    )}

                    <td className="py-4 px-3">
                      <span className="text-[13px] text-[#d5d8e2] font-medium">{infoLabel}</span>
                    </td>

                    <td className="py-4 px-3 text-[14px] text-[#c7cbd6]">
                      {fmtUsd(item.volume24hUsdc, true)}
                    </td>

                    <td className="py-4 px-3 text-[14px] text-[#9ea3b4]">
                      {item.holdersCount}
                    </td>

                    <td className="py-4 px-3">
                      <div className="inline-flex items-center gap-2.5">
                        <LedProgressBar
                          pct={gradPct}
                          cells={12}
                          cellHeight={10}
                          accent={gradPct >= 65 ? "#3cffb2" : "#45f3ff"}
                        />
                        <span
                          className={`min-w-11 text-left text-[13px] font-medium ${
                            gradPct >= 65 ? "text-[#3cffb2] font-semibold" : "text-[#d5d8e2]"
                          }`}
                        >
                          {gradPct >= 100 || item.graduated ? "GRADUATED" : `${gradPct.toFixed(1)}%`}
                        </span>
                      </div>
                    </td>

                    <td className="py-4 px-3 text-[13px] text-[#7e8192]">
                      {fmtCompactAge(item.createdAt)}
                    </td>

                    <td
                      className="py-4 pl-3 pr-4 text-right"
                      onClick={(e) => e.stopPropagation()}
                    >
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => triggerQuickBuy(item)}
                        className={`quick-buy-btn min-w-[82px] px-2.5 h-9 rounded-[3px] font-semibold text-[12px] tabular-nums inline-flex items-center justify-center gap-1 cursor-pointer ${
                          isBusy
                            ? "quick-buy-btn--busy"
                            : isConfirmed
                              ? "quick-buy-btn--done"
                              : ""
                        }`}
                      >
                        <span className="relative z-10 inline-flex items-center gap-1">
                          {isConfirmed ? (
                            <Check className="w-3.5 h-3.5 shrink-0" strokeWidth={2.6} />
                          ) : (
                            <Zap
                              className={`w-3.5 h-3.5 shrink-0 ${isBusy ? "animate-pulse" : ""}`}
                              strokeWidth={2}
                            />
                          )}
                          <span>{presetLabel}</span>
                        </span>
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
};
