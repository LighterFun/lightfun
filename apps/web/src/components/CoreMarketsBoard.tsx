import React, { useMemo, useState } from "react";
import type { LighterPerpMarket, LighterSpotMarket } from "@lighter-pad/shared";
import { ArrowUpRight, Search, X } from "lucide-react";
import { fmtChange24h, fmtFundingPct, fmtMarketPrice, fmtUsd } from "../lib/format";
import { SplitPrice } from "./SplitPrice";

type PerpCategoryFilter = "ALL" | "CRYPTO" | "EQUITIES" | "COMMODITIES" | "PRE_IPO" | "FOREX";
type SortCol = "volume" | "oi" | "change" | "price" | "funding";

interface CoreMarketsBoardProps {
  mode: "PERPS" | "SPOT";
  perps: LighterPerpMarket[];
  spots: LighterSpotMarket[];
  wsConnected: boolean;
  candleMarketsCached: number;
  onSelectMarket: (marketId: number, kind: "PERP" | "SPOT") => void;
  onOpenBridge: () => void;
}

const PERP_CATS: readonly { id: PerpCategoryFilter; label: string }[] = [
  { id: "ALL", label: "All" },
  { id: "CRYPTO", label: "Crypto" },
  { id: "EQUITIES", label: "Equities" },
  { id: "COMMODITIES", label: "Gold / Oil" },
  { id: "PRE_IPO", label: "Pre-IPO" },
  { id: "FOREX", label: "FX" },
];

export const CoreMarketsBoard: React.FC<CoreMarketsBoardProps> = ({
  mode,
  perps,
  spots,
  wsConnected,
  candleMarketsCached,
  onSelectMarket,
  onOpenBridge,
}) => {
  const [cat, setCat] = useState<PerpCategoryFilter>("ALL");
  const [search, setSearch] = useState("");
  const [sortBy, setSortBy] = useState<SortCol>("volume");

  const filteredPerps = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = perps.filter((p) => {
      if (cat !== "ALL" && p.category !== cat) return false;
      if (q && !p.symbol.toLowerCase().includes(q) && !p.category.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });
    const sorted = [...list];
    switch (sortBy) {
      case "oi":
        sorted.sort((a, b) => b.openInterestUsd - a.openInterestUsd);
        break;
      case "change":
        sorted.sort((a, b) => Math.abs(b.dailyPriceChange) - Math.abs(a.dailyPriceChange));
        break;
      case "price":
        sorted.sort((a, b) => b.markPrice - a.markPrice);
        break;
      case "funding":
        sorted.sort((a, b) => Math.abs(b.fundingRate ?? 0) - Math.abs(a.fundingRate ?? 0));
        break;
      default:
        sorted.sort((a, b) => b.dailyQuoteVolume - a.dailyQuoteVolume);
    }
    return sorted;
  }, [perps, cat, search, sortBy]);

  const filteredSpots = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = spots.filter((s) => {
      if (
        q &&
        !s.symbol.toLowerCase().includes(q) &&
        !s.baseSymbol.toLowerCase().includes(q)
      ) {
        return false;
      }
      return true;
    });
    const sorted = [...list];
    if (sortBy === "change") {
      sorted.sort((a, b) => Math.abs(b.dailyPriceChange) - Math.abs(a.dailyPriceChange));
    } else if (sortBy === "price") {
      sorted.sort(
        (a, b) =>
          (b.midPrice && b.midPrice > 0 ? b.midPrice : b.lastTradePrice) -
          (a.midPrice && a.midPrice > 0 ? a.midPrice : a.lastTradePrice),
      );
    } else {
      sorted.sort((a, b) => b.dailyQuoteVolume - a.dailyQuoteVolume);
    }
    return sorted;
  }, [spots, search, sortBy]);

  const totalVol = useMemo(
    () =>
      mode === "PERPS"
        ? perps.reduce((s, p) => s + p.dailyQuoteVolume, 0)
        : spots.reduce((s, p) => s + p.dailyQuoteVolume, 0),
    [mode, perps, spots],
  );

  const totalOI = useMemo(
    () => perps.reduce((s, p) => s + p.openInterestUsd, 0),
    [perps],
  );

  return (
    <div className="w-full">
      {/* Compact Telemetry Header */}
      <div className="border-b border-white/[0.07] bg-[#080910] px-3 py-3 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-4">
          <div>
            <div className="flex items-center gap-2">
              <span
                className={`w-2 h-2 rounded-[1px] ${
                  wsConnected ? "bg-[#3cffb2]" : "bg-[#f5c95c]"
                }`}
              />
              <h1 className="text-[16px] font-bold tracking-[-0.02em] text-white">
                {mode === "PERPS" ? "Lighter Core Perpetuals" : "Lighter Core Spot"}
              </h1>
              <span className="font-mono text-[11px] px-1.5 py-0.5 rounded-[2px] bg-[#3cffb2]/10 text-[#3cffb2] border border-[#3cffb2]/25">
                0% FEE
              </span>
            </div>
            <p className="text-[12px] text-[#7e8192] mt-0.5 font-mono">
              {mode === "PERPS"
                ? `${perps.length} live markets · 24h Vol ${fmtUsd(totalVol, true)} · OI ${fmtUsd(totalOI, true)}`
                : `${spots.length} native spot pairs · 24h Vol ${fmtUsd(totalVol, true)}`}
              {candleMarketsCached > 0 ? ` · ${candleMarketsCached} charts indexed` : ""}
            </p>
          </div>
        </div>

        <button
          type="button"
          onClick={onOpenBridge}
          className="h-9 px-3.5 rounded-[3px] bg-white/[0.06] hover:bg-white/[0.11] border border-white/[0.11] text-[12.5px] font-medium text-white transition-colors cursor-pointer"
        >
          Deposit / Bridge USDC
        </button>
      </div>

      {/* Filter & Search Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-2.5 border-b border-white/[0.07] bg-[#090a10] px-3 py-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {mode === "PERPS" && (
            <div className="flex flex-wrap items-center gap-1 text-[12.5px]">
              {PERP_CATS.map((tab) => {
                const active = cat === tab.id;
                const count =
                  tab.id === "ALL"
                    ? perps.length
                    : perps.filter((p) => p.category === tab.id).length;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    onClick={() => setCat(tab.id)}
                    className={`h-8 px-2.5 rounded-[3px] inline-flex items-center gap-1.5 cursor-pointer transition-colors ${
                      active
                        ? "bg-white/[0.1] text-white font-medium"
                        : "text-[#8a8f9e] hover:text-white hover:bg-white/[0.04]"
                    }`}
                  >
                    <span>{tab.label}</span>
                    <span className="font-mono text-[11px] text-[#6d7184] tabular-nums">
                      {count}
                    </span>
                  </button>
                );
              })}
            </div>
          )}

          <div className="flex items-center gap-2 h-8 px-2.5 bg-[#06060c] border border-white/[0.08] focus-within:border-white/25 rounded-[3px] text-[#7e8192] w-60">
            <Search className="w-3.5 h-3.5 opacity-60 shrink-0" />
            <input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={mode === "PERPS" ? "Search 248 perps..." : "Search spot pairs..."}
              className="bg-transparent outline-none text-white placeholder:text-[#666a7c] w-full text-[12.5px]"
            />
            {search && (
              <button
                type="button"
                onClick={() => setSearch("")}
                className="text-[#7e8192] hover:text-white cursor-pointer"
              >
                <X className="w-3.5 h-3.5" />
              </button>
            )}
          </div>
        </div>

        <div className="flex items-center gap-1 font-mono text-[11.5px]">
          {(
            [
              { id: "volume", label: "24h Vol" },
              ...(mode === "PERPS" ? [{ id: "oi", label: "Open Interest" }] : []),
              { id: "change", label: "24h %" },
              ...(mode === "PERPS" ? [{ id: "funding", label: "Funding" }] : []),
              { id: "price", label: "Price" },
            ] as const
          ).map((s) => (
            <button
              key={s.id}
              type="button"
              onClick={() => setSortBy(s.id as SortCol)}
              className={`h-8 px-2.5 rounded-[3px] cursor-pointer transition-colors ${
                sortBy === s.id
                  ? "bg-[#45f3ff]/15 text-[#45f3ff] font-medium"
                  : "text-[#8a8f9e] hover:text-white hover:bg-white/[0.04]"
              }`}
            >
              {s.label}
            </button>
          ))}
        </div>
      </div>

      {/* Table */}
      <div className="bg-[#08090e] overflow-x-auto pb-8">
        {mode === "PERPS" ? (
          <table className="w-full font-mono text-[13px] tabular-nums border-collapse text-left">
            <thead>
              <tr className="text-[11px] uppercase tracking-[0.08em] text-[#6d7184] border-b border-white/[0.07] bg-[#0b0c13]">
                <th className="py-2.5 pl-4 pr-3 font-medium">Market</th>
                <th className="py-2.5 px-3 font-medium">Price</th>
                <th className="py-2.5 px-3 font-medium">24h Change</th>
                <th className="py-2.5 px-3 font-medium">24h Volume</th>
                <th className="py-2.5 px-3 font-medium hidden md:table-cell">Open Interest</th>
                <th className="py-2.5 px-3 font-medium hidden sm:table-cell">Funding (1h)</th>
                <th className="py-2.5 pl-3 pr-4 font-medium text-right">Trade</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-white/[0.05]">
              {filteredPerps.map((p) => {
                const up = p.dailyPriceChange >= 0;
                const fr = p.fundingRate ?? 0;
                const livePx = p.markPrice > 0 ? p.markPrice : p.midPrice ?? p.lastTradePrice;
                return (
                  <tr
                    key={p.marketId}
                    onClick={() => onSelectMarket(p.marketId, "PERP")}
                    className="hover:bg-white/[0.035] transition-colors cursor-pointer"
                  >
                    <td className="py-3 pl-4 pr-3">
                      <div className="flex items-center gap-2">
                        <span className="font-bold text-white text-[14px]">{p.symbol}</span>
                        <span className="text-[10.5px] px-1.5 py-0.5 rounded-[2px] bg-white/[0.06] text-[#a9aec0]">
                          {p.maxLeverage}x
                        </span>
                        <span className="text-[10px] text-[#6d7184] hidden lg:inline">
                          {p.category}
                        </span>
                      </div>
                    </td>
                    <td className="py-3 px-3 text-white font-semibold">
                      <SplitPrice value={fmtMarketPrice(livePx, p.priceDecimals)} />
                    </td>
                    <td
                      className={`py-3 px-3 font-medium ${
                        up ? "text-[#3cffb2]" : "text-[#ff6678]"
                      }`}
                    >
                      {fmtChange24h(p.dailyPriceChange)}
                    </td>
                    <td className="py-3 px-3 text-[#d5d8e2]">{fmtUsd(p.dailyQuoteVolume, true)}</td>
                    <td className="py-3 px-3 text-[#a9aec0] hidden md:table-cell">
                      {fmtUsd(p.openInterestUsd, true)}
                    </td>
                    <td
                      className={`py-3 px-3 hidden sm:table-cell ${
                        fr >= 0 ? "text-[#3cffb2]" : "text-[#ff6678]"
                      }`}
                    >
                      {fmtFundingPct(fr)}
                    </td>
                    <td className="py-3 pl-3 pr-4 text-right">
                      <span className="inline-flex items-center gap-1 px-2.5 h-7 rounded-[3px] bg-[#45f3ff]/12 text-[#45f3ff] border border-[#45f3ff]/25 text-[11.5px] font-medium">
                        Trade
                        <ArrowUpRight className="w-3.5 h-3.5" />
                      </span>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        ) : (
          <table className="w-full font-mono text-[13px] tabular-nums border-collapse text-left">
            <thead>
              <tr className="text-[11px] uppercase tracking-[0.08em] text-[#6d7184] border-b border-white/[0.07] bg-[#0b0c13]">
                <th className="py-2.5 pl-4 pr-3 font-medium">Spot Pair</th>
                <th className="py-2.5 px-3 font-medium">Price</th>
                <th className="py-2.5 px-3 font-medium">24h Change</th>
                <th className="py-2.5 px-3 font-medium">24h Volume</th>
                <th className="py-2.5 px-3 font-medium hidden sm:table-cell">Bid / Ask</th>
                <th className="py-2.5 pl-3 pr-4 font-medium text-right">Trade</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-white/[0.05]">
              {filteredSpots.map((s) => {
                const up = s.dailyPriceChange >= 0;
                const spotLivePx =
                  s.midPrice && s.midPrice > 0
                    ? s.midPrice
                    : s.bestBidPrice && s.bestAskPrice
                      ? (s.bestBidPrice + s.bestAskPrice) / 2
                      : s.lastTradePrice;
                return (
                  <tr
                    key={s.marketId}
                    onClick={() => onSelectMarket(s.marketId, "SPOT")}
                    className="hover:bg-white/[0.035] transition-colors cursor-pointer"
                  >
                    <td className="py-3.5 pl-4 pr-3">
                      <div className="flex items-center gap-2">
                        <span className="font-bold text-white text-[14px]">{s.symbol}</span>
                        <span className="text-[10.5px] px-1.5 py-0.5 rounded-[2px] bg-[#f5c95c]/12 text-[#f5c95c] border border-[#f5c95c]/25">
                          SPOT
                        </span>
                      </div>
                    </td>
                    <td className="py-3.5 px-3 text-white font-semibold">
                      <SplitPrice value={fmtMarketPrice(spotLivePx, s.priceDecimals)} />
                    </td>
                    <td
                      className={`py-3.5 px-3 font-medium ${
                        up ? "text-[#3cffb2]" : "text-[#ff6678]"
                      }`}
                    >
                      {fmtChange24h(s.dailyPriceChange)}
                    </td>
                    <td className="py-3.5 px-3 text-[#d5d8e2]">{fmtUsd(s.dailyQuoteVolume, true)}</td>
                    <td className="py-3.5 px-3 text-[#8a8f9e] hidden sm:table-cell">
                      {s.bestBidPrice && s.bestAskPrice ? (
                        <>
                          <SplitPrice value={fmtMarketPrice(s.bestBidPrice, s.priceDecimals)} />
                          {" / "}
                          <SplitPrice value={fmtMarketPrice(s.bestAskPrice, s.priceDecimals)} />
                        </>
                      ) : (
                        "Live Book"
                      )}
                    </td>
                    <td className="py-3.5 pl-3 pr-4 text-right">
                      <span className="inline-flex items-center gap-1 px-2.5 h-7 rounded-[3px] bg-[#3cffb2]/12 text-[#3cffb2] border border-[#3cffb2]/25 text-[11.5px] font-medium">
                        Trade
                        <ArrowUpRight className="w-3.5 h-3.5" />
                      </span>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
};
