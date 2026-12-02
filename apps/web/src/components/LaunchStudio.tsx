import React, { useMemo, useState } from "react";
import {
  getFixedFeeSplit,
  LAUNCH_CREATION_FEE_USDC,
  type LaunchDetail,
  type LaunchMode,
  type LighterPerpMarket,
  type LighterSpotMarket,
  type TickerAuction,
} from "@lighter-pad/shared";
import { api } from "../lib/api";
import { fmtPct, fmtUsd } from "../lib/format";
import { DotMatrixIcon } from "./DotMatrixIcon";

interface LaunchStudioProps {
  perps: LighterPerpMarket[];
  spots: LighterSpotMarket[];
  walletAddress: string | null;
  initialMode?: LaunchMode;
  preselectedAuction?: TickerAuction | null;
  onConnectWallet: () => void;
  onLaunched: (detail: LaunchDetail) => void;
}

const PERP_CATS = ["ALL", "CRYPTO", "PRE_IPO", "EQUITIES", "COMMODITIES", "FOREX"] as const;

export const LaunchStudio: React.FC<LaunchStudioProps> = ({
  perps,
  spots,
  walletAddress,
  initialMode = "EVM_PERP_BACKED",
  preselectedAuction = null,
  onConnectWallet,
  onLaunched,
}) => {
  const [mode, setMode] = useState<LaunchMode>(
    preselectedAuction ? "CORE_TICKER_LAUNCH" : initialMode,
  );

  const [name, setName] = useState(
    preselectedAuction ? `${preselectedAuction.ticker} Token` : "",
  );
  const [symbol, setSymbol] = useState(preselectedAuction ? preselectedAuction.ticker : "");
  const [description, setDescription] = useState("");
  const [twitter, setTwitter] = useState("");
  const [website, setWebsite] = useState("");
  const [initialBuyUsdc, setInitialBuyUsdc] = useState("250");
  const [graduationTargetUsdc, setGraduationTargetUsdc] = useState("50000");

  const [perpCat, setPerpCat] = useState<(typeof PERP_CATS)[number]>("ALL");
  const [perpSearch, setPerpSearch] = useState("");
  const [selectedPerpId, setSelectedPerpId] = useState<number>(() => {
    const preferred =
      perps.find((p) => p.symbol === "BTC") ||
      perps.find((p) => p.symbol === "SPACEX") ||
      perps[0];
    return preferred?.marketId ?? 1;
  });
  const [perpDirection, setPerpDirection] = useState<"LONG" | "SHORT">("LONG");
  const [perpLeverage, setPerpLeverage] = useState(5);

  const [selectedRewardSymbol, setSelectedRewardSymbol] = useState<string>(() => {
    const lit = spots.find((s) => s.baseSymbol === "LIT") || spots[0];
    return lit?.baseSymbol ?? "USDC";
  });
  const [rewardVenue, setRewardVenue] = useState<"LIGHTER_CORE" | "LIGHTER_EVM">("LIGHTER_EVM");

  const [auctionBidUsdc, setAuctionBidUsdc] = useState(
    preselectedAuction
      ? String(preselectedAuction.paidPriceUsdc ?? preselectedAuction.currentPriceUsdc)
      : "500",
  );

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const filteredPerps = useMemo(() => {
    const q = perpSearch.trim().toLowerCase();
    return perps
      .filter((p) => (perpCat === "ALL" ? true : p.category === perpCat))
      .filter((p) => (q ? p.symbol.toLowerCase().includes(q) : true))
      .slice(0, 60);
  }, [perps, perpCat, perpSearch]);

  const selectedPerp = useMemo(
    () => perps.find((p) => p.marketId === selectedPerpId) || perps[0],
    [perps, selectedPerpId],
  );

  const selectedSpot = useMemo(
    () => spots.find((s) => s.baseSymbol === selectedRewardSymbol) || null,
    [spots, selectedRewardSymbol],
  );

  const fixedFees = useMemo(() => getFixedFeeSplit(mode), [mode]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    if (!name.trim() || !symbol.trim()) {
      setError("Name and symbol required");
      return;
    }

    setSubmitting(true);
    setError(null);
    try {
      const created = await api.createLaunch({
        mode,
        name: name.trim(),
        symbol: symbol.trim().toUpperCase(),
        description: description.trim(),
        twitter: twitter.trim() || undefined,
        website: website.trim() || undefined,
        creatorAddress: walletAddress,
        initialBuyUsdc: Math.max(0, Number(initialBuyUsdc) || 0),
        graduationTargetUsdc: Math.max(5000, Number(graduationTargetUsdc) || 50000),
        feeSplit: fixedFees,
        perpMarketId: mode === "EVM_PERP_BACKED" ? selectedPerp?.marketId : undefined,
        perpDirection,
        perpLeverage: Math.min(perpLeverage, selectedPerp?.maxLeverage ?? 20),
        antiLiquidationEnabled: false,
        profitRatchetPct: 0,
        rewardSpotMarketId: mode === "EVM_CLASSIC_REWARDS" ? (selectedSpot?.marketId ?? null) : undefined,
        rewardSymbol: mode === "EVM_CLASSIC_REWARDS" ? selectedRewardSymbol : undefined,
        rewardVenue: mode === "EVM_CLASSIC_REWARDS" ? rewardVenue : undefined,
        auctionId: mode === "CORE_TICKER_LAUNCH" ? preselectedAuction?.id : undefined,
        auctionBidUsdc: mode === "CORE_TICKER_LAUNCH" ? Number(auctionBidUsdc) || 0 : undefined,
      });
      onLaunched(created);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Deploy failed");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <form
      onSubmit={handleSubmit}
      className="bg-[#0b0c12] border border-white/[0.07] divide-y divide-white/[0.07]"
    >
      {/* Fused Mode Switcher Header */}
      <div className="grid grid-cols-1 md:grid-cols-3 divide-y md:divide-y-0 md:divide-x divide-white/[0.07]">
        {(
          [
            {
              id: "EVM_PERP_BACKED",
              title: "Backed by Perps",
              sub: "Lighter EVM · Core Interop",
              variant: "perp" as const,
              accent: "#3cffb2",
            },
            {
              id: "EVM_CLASSIC_REWARDS",
              title: "Spot Holder Rewards",
              sub: "Lighter EVM · 1h Airdrops",
              variant: "rewards" as const,
              accent: "#45f3ff",
            },
            {
              id: "CORE_TICKER_LAUNCH",
              title: "Core Ticker Spot",
              sub: "Lighter Core · HIP-1 Style",
              variant: "core" as const,
              accent: "#f5c95c",
            },
          ] as const
        ).map((item) => {
          const active = mode === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => setMode(item.id)}
              className={`px-4 py-3 flex items-center gap-3 text-left transition cursor-pointer ${
                active ? "bg-white/[0.06]" : "opacity-60 hover:opacity-100 hover:bg-white/[0.02]"
              }`}
            >
              <DotMatrixIcon variant={item.variant} size={22} accentColor={item.accent} />
              <div>
                <div className="text-xs font-semibold text-white">{item.title}</div>
                <div className="font-mono text-[10px] text-[#7e8192]">{item.sub}</div>
              </div>
            </button>
          );
        })}
      </div>

      {error && (
        <div className="px-4 py-2 bg-[#ff0040]/10 font-mono text-xs text-[#ff8aa0]">{error}</div>
      )}

      {/* Main 2-Column Fused Workspace */}
      <div className="grid grid-cols-1 lg:grid-cols-12 divide-y lg:divide-y-0 lg:divide-x divide-white/[0.07]">
        {/* Left: Form Inputs */}
        <div className="lg:col-span-8 divide-y divide-white/[0.07]">
          {/* Token Fields */}
          <div className="p-4 space-y-3">
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div className="sm:col-span-2">
                <label className="block text-[11px] text-[#7e8192] mb-1">Token Name</label>
                <input
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="SpaceX Turbo"
                  required
                  className="w-full px-2.5 h-9 bg-white/[0.04] border border-white/[0.08] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white"
                />
              </div>
              <div>
                <label className="block text-[11px] text-[#7e8192] mb-1">Ticker</label>
                <input
                  value={symbol}
                  onChange={(e) =>
                    setSymbol(e.target.value.toUpperCase().replace(/[^A-Z0-9]/g, ""))
                  }
                  placeholder="SPACEX5X"
                  maxLength={12}
                  required
                  className="w-full px-2.5 h-9 bg-white/[0.04] border border-white/[0.08] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white uppercase"
                />
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div className="sm:col-span-1">
                <label className="block text-[11px] text-[#7e8192] mb-1">Initial Buy (USDC)</label>
                <input
                  type="number"
                  min={0}
                  value={initialBuyUsdc}
                  onChange={(e) => setInitialBuyUsdc(e.target.value)}
                  className="w-full px-2.5 h-9 bg-white/[0.04] border border-white/[0.08] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white tabular-nums"
                />
              </div>
              <div>
                <label className="block text-[11px] text-[#7e8192] mb-1">X / Twitter</label>
                <input
                  value={twitter}
                  onChange={(e) => setTwitter(e.target.value)}
                  placeholder="@handle"
                  className="w-full px-2.5 h-9 bg-white/[0.04] border border-white/[0.08] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white"
                />
              </div>
              <div>
                <label className="block text-[11px] text-[#7e8192] mb-1">Website</label>
                <input
                  value={website}
                  onChange={(e) => setWebsite(e.target.value)}
                  placeholder="https://"
                  className="w-full px-2.5 h-9 bg-white/[0.04] border border-white/[0.08] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white"
                />
              </div>
            </div>

            <input
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder="Short description (optional)"
              className="w-full px-2.5 h-9 bg-white/[0.04] border border-white/[0.08] focus:border-white/25 rounded-[3px] outline-none text-xs text-white"
            />
          </div>

          {/* Mode-Specific Selector */}
          {mode === "EVM_PERP_BACKED" && (
            <div className="p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-1">
                  {PERP_CATS.map((cat) => (
                    <button
                      key={cat}
                      type="button"
                      onClick={() => setPerpCat(cat)}
                      className={`px-2 py-1 font-mono text-[10px] rounded-[2px] cursor-pointer ${
                        perpCat === cat
                          ? "bg-white/[0.1] text-white"
                          : "text-[#7e8192] hover:text-white"
                      }`}
                    >
                      {cat.replace("_", "-")}
                    </button>
                  ))}
                </div>
                <input
                  value={perpSearch}
                  onChange={(e) => setPerpSearch(e.target.value)}
                  placeholder="Search BTC, SPACEX, XAU, TSLA..."
                  className="px-2.5 h-7 bg-white/[0.04] border border-white/[0.08] rounded-[3px] outline-none font-mono text-[11px] text-white w-52"
                />
              </div>

              <div className="max-h-48 overflow-y-auto border border-white/[0.06] divide-y divide-white/[0.04]">
                {filteredPerps.map((p) => {
                  const isSel = selectedPerp?.marketId === p.marketId;
                  return (
                    <button
                      key={p.marketId}
                      type="button"
                      onClick={() => {
                        setSelectedPerpId(p.marketId);
                        if (perpLeverage > p.maxLeverage) setPerpLeverage(p.maxLeverage);
                      }}
                      className={`w-full px-3 py-2 flex items-center justify-between font-mono text-xs cursor-pointer ${
                        isSel ? "bg-[#3cffb2]/10 text-white" : "hover:bg-white/[0.03] text-[#b4b7c5]"
                      }`}
                    >
                      <span className="font-semibold text-white">
                        {p.symbol}-PERP{" "}
                        <span className="text-[10px] font-normal text-[#7e8192] ml-1">
                          {p.category}
                        </span>
                      </span>
                      <span className="flex items-center gap-4 tabular-nums">
                        <span className="text-white">{fmtUsd(p.markPrice)}</span>
                        <span
                          className={
                            p.dailyPriceChange >= 0 ? "text-[#2ee59d]" : "text-[#e9445a]"
                          }
                        >
                          {fmtPct(p.dailyPriceChange)}
                        </span>
                        <span className="text-[10px] text-[#45f3ff]">{p.maxLeverage}x</span>
                      </span>
                    </button>
                  );
                })}
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 items-end">
                <div className="grid grid-cols-2 gap-1">
                  <button
                    type="button"
                    onClick={() => setPerpDirection("LONG")}
                    className={`h-8 text-xs font-semibold rounded-[3px] cursor-pointer ${
                      perpDirection === "LONG"
                        ? "bg-[#3cffb2] text-[#003e13]"
                        : "bg-white/[0.04] text-[#7e8192]"
                    }`}
                  >
                    Long
                  </button>
                  <button
                    type="button"
                    onClick={() => setPerpDirection("SHORT")}
                    className={`h-8 text-xs font-semibold rounded-[3px] cursor-pointer ${
                      perpDirection === "SHORT"
                        ? "bg-[#ff0040] text-white"
                        : "bg-white/[0.04] text-[#7e8192]"
                    }`}
                  >
                    Short
                  </button>
                </div>

                <div>
                  <div className="flex justify-between font-mono text-[10px] text-[#7e8192] mb-1">
                    <span>Leverage</span>
                    <span className="text-white">{perpLeverage}x</span>
                  </div>
                  <input
                    type="range"
                    min={1}
                    max={Math.min(50, selectedPerp?.maxLeverage ?? 20)}
                    value={perpLeverage}
                    onChange={(e) => setPerpLeverage(Number(e.target.value))}
                    className="w-full accent-[#3cffb2]"
                  />
                </div>
              </div>
            </div>
          )}

          {mode === "EVM_CLASSIC_REWARDS" && (
            <div className="p-4 space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="text-[11px] text-[#7e8192]">Spot Holder Reward Asset</div>
                <div className="inline-flex items-center bg-[#06060c] border border-white/[0.08] rounded-[2px] p-0.5 font-mono text-[10px]">
                  <button
                    type="button"
                    onClick={() => setRewardVenue("LIGHTER_EVM")}
                    className={`px-2 py-0.5 rounded-[2px] cursor-pointer transition-colors ${
                      rewardVenue === "LIGHTER_EVM"
                        ? "bg-white/[0.12] text-white font-semibold"
                        : "text-[#7e8192] hover:text-white"
                    }`}
                  >
                    Lighter EVM
                  </button>
                  <button
                    type="button"
                    onClick={() => setRewardVenue("LIGHTER_CORE")}
                    className={`px-2 py-0.5 rounded-[2px] cursor-pointer transition-colors ${
                      rewardVenue === "LIGHTER_CORE"
                        ? "bg-white/[0.12] text-white font-semibold"
                        : "text-[#7e8192] hover:text-white"
                    }`}
                  >
                    Lighter Core
                  </button>
                </div>
              </div>
              <div className="grid grid-cols-2 sm:grid-cols-4 gap-1.5">
                {[
                  ...spots.map((s) => ({
                    symbol: s.baseSymbol,
                    price: fmtUsd(s.lastTradePrice),
                    venueLabel: s.venue === "LIGHTER_EVM" ? "Lighter EVM" : "Lighter Core",
                  })),
                  { symbol: "USDC", price: "$1.00", venueLabel: "Lighter EVM" },
                  { symbol: "NONE", price: "Off", venueLabel: "" },
                ].map((opt) => (
                  <button
                    key={opt.symbol}
                    type="button"
                    onClick={() => setSelectedRewardSymbol(opt.symbol)}
                    className={`px-2.5 py-2 text-left rounded-[3px] border font-mono cursor-pointer ${
                      selectedRewardSymbol === opt.symbol
                        ? "border-[#45f3ff] bg-[#45f3ff]/10 text-white"
                        : "border-white/[0.07] bg-white/[0.02] text-[#b4b7c5] hover:border-white/20"
                    }`}
                  >
                    <div className="flex items-center justify-between gap-1">
                      <span className="text-xs font-semibold text-white">{opt.symbol}</span>
                      {opt.venueLabel && (
                        <span className="text-[9px] text-[#7e8192]">{opt.venueLabel}</span>
                      )}
                    </div>
                    <div className="text-[10px] text-[#7e8192] mt-0.5">{opt.price}</div>
                  </button>
                ))}
              </div>
            </div>
          )}

          {mode === "CORE_TICKER_LAUNCH" && (
            <div className="p-4 grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-[11px] text-[#7e8192] mb-1">
                  Ticker Auction Bid (USDC)
                </label>
                <input
                  type="number"
                  min={0}
                  value={auctionBidUsdc}
                  onChange={(e) => setAuctionBidUsdc(e.target.value)}
                  className="w-full px-2.5 h-9 bg-white/[0.04] border border-white/[0.08] rounded-[3px] outline-none font-mono text-xs text-white tabular-nums"
                />
              </div>
              <div>
                <label className="block text-[11px] text-[#7e8192] mb-1">
                  Graduation Target (USDC)
                </label>
                <input
                  type="number"
                  min={5000}
                  step={5000}
                  value={graduationTargetUsdc}
                  onChange={(e) => setGraduationTargetUsdc(e.target.value)}
                  className="w-full px-2.5 h-9 bg-white/[0.04] border border-white/[0.08] rounded-[3px] outline-none font-mono text-xs text-white tabular-nums"
                />
              </div>
            </div>
          )}

          {/* Fixed Protocol Fee Economics Strip */}
          <div className="px-4 py-3 flex flex-wrap items-center justify-between gap-3 font-mono text-[11px] bg-white/[0.015]">
            <div className="flex items-center gap-2 text-[#8a8f9e]">
              <span>Protocol Fee</span>
              <span className="text-white font-semibold">1.00% USDC</span>
            </div>
            <div className="text-[#b4b7c5]">
              {mode === "CORE_TICKER_LAUNCH" ? (
                <span>100% LightFun Treasury</span>
              ) : (
                <span>
                  <span className="text-[#3cffb2]">80%</span>{" "}
                  {mode === "EVM_PERP_BACKED"
                    ? "Token Perp & 0%-Fee Buyback"
                    : "1h Holder Rewards"}{" "}
                  · <span className="text-white">20%</span> LightFun
                </span>
              )}
            </div>
          </div>
        </div>

        {/* Right: Clean Summary & Deploy */}
        <div className="lg:col-span-4 p-4 flex flex-col justify-between gap-4">
          <div className="space-y-2.5 font-mono text-[11px] tabular-nums">
            <div className="text-xs text-white font-semibold pb-2 border-b border-white/[0.06]">
              Summary
            </div>
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Token</span>
              <span className="text-white">
                {name || "—"} ({symbol || "—"})
              </span>
            </div>
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Mode</span>
              <span className="text-[#45f3ff]">{mode.replace(/_/g, " ")}</span>
            </div>
            {mode === "EVM_PERP_BACKED" && selectedPerp && (
              <>
                <div className="flex justify-between">
                  <span className="text-[#7e8192]">Backing</span>
                  <span className="text-[#3cffb2]">
                    {perpDirection} {perpLeverage}x {selectedPerp.symbol}
                  </span>
                </div>
                <div className="flex justify-between">
                  <span className="text-[#7e8192]">Mark Price</span>
                  <span className="text-white">{fmtUsd(selectedPerp.markPrice)}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-[#7e8192]">Cycle</span>
                  <span className="text-[#b4b7c5]">24h · Min $12 · 0% Buyback</span>
                </div>
              </>
            )}
            {mode === "EVM_CLASSIC_REWARDS" && (
              <>
                <div className="flex justify-between">
                  <span className="text-[#7e8192]">Rewards</span>
                  <span className="text-[#45f3ff]">
                    {selectedRewardSymbol}{" "}
                    <span className="text-[#7e8192]">
                      ({rewardVenue === "LIGHTER_CORE" ? "Lighter Core" : "Lighter EVM"})
                    </span>
                  </span>
                </div>
                <div className="flex justify-between">
                  <span className="text-[#7e8192]">Airdrop Cycle</span>
                  <span className="text-[#b4b7c5]">1h · Min $15 · Full-Hr Hold</span>
                </div>
              </>
            )}
            {mode === "CORE_TICKER_LAUNCH" && (
              <div className="flex justify-between">
                <span className="text-[#7e8192]">Spot Pair</span>
                <span className="text-[#f5c95c]">{symbol || "TKN"}/USDC</span>
              </div>
            )}
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Fee</span>
              <span className="text-[#b4b7c5]">
                {mode === "CORE_TICKER_LAUNCH"
                  ? "1.00% (100% LightFun)"
                  : "1.00% (80% Token / 20% LightFun)"}
              </span>
            </div>
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Vault Creation Fee</span>
              <span className="text-white">{fmtUsd(LAUNCH_CREATION_FEE_USDC)}</span>
            </div>
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Initial Buy</span>
              <span className="text-white">{fmtUsd(Number(initialBuyUsdc) || 0)}</span>
            </div>
            <div className="flex justify-between pt-1.5 border-t border-white/[0.06]">
              <span className="text-[#b4b7c5] font-semibold">Total (1 Transfer)</span>
              <span className="text-[#3cffb2] font-semibold">
                {fmtUsd(LAUNCH_CREATION_FEE_USDC + Math.max(0, Number(initialBuyUsdc) || 0))}
              </span>
            </div>
            <div className="text-[10px] text-[#7e8192] leading-relaxed">
              Dedicated Lighter Core Master Vault + Strategy Subaccount · 100% verifiable on Lighter Explorer
            </div>
          </div>

          <button
            type="submit"
            disabled={submitting}
            className="w-full h-9 bg-[#f5f5f5] hover:bg-white disabled:opacity-40 text-[#06060c] text-xs font-semibold rounded-[3px] transition active:scale-[0.985] cursor-pointer"
          >
            {!walletAddress
              ? "Connect Wallet to Deploy"
              : submitting
                ? "Deploying..."
                : `Deploy ${symbol || "Token"}`}
          </button>
        </div>
      </div>
    </form>
  );
};
