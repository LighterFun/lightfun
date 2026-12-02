import React, { useMemo, useState } from "react";
import {
  getFixedFeeSplit,
  LAUNCH_CREATION_FEE_USDC,
  type LaunchDetail,
  type LaunchMode,
  type LighterPerpMarket,
  type LighterSpotMarket,
  type VaultPoolStatus,
} from "@lighter-pad/shared";
import { api } from "../lib/api";
import { fmtPct, fmtUsd } from "../lib/format";
import { ensureWebTradingSession, hasTelegramWebAppAuth, personalSign } from "../lib/webWallet";
import { DotMatrixIcon } from "./DotMatrixIcon";

interface LaunchStudioProps {
  perps: LighterPerpMarket[];
  spots: LighterSpotMarket[];
  walletAddress: string | null;
  isLiveCore?: boolean;
  vaultPool?: VaultPoolStatus | null;
  initialMode?: LaunchMode;
  onConnectWallet: () => void;
  onOpenBridge?: () => void;
  onLaunched: (detail: LaunchDetail) => void;
}

type LiveLaunchMode = "EVM_PERP_BACKED" | "EVM_CLASSIC_REWARDS";

const PERP_CATS = ["ALL", "CRYPTO", "PRE_IPO", "EQUITIES", "COMMODITIES", "FOREX"] as const;

export const LaunchStudio: React.FC<LaunchStudioProps> = ({
  perps,
  spots,
  walletAddress,
  isLiveCore = true,
  vaultPool = null,
  initialMode = "EVM_PERP_BACKED",
  onConnectWallet,
  onOpenBridge,
  onLaunched,
}) => {
  const [mode, setMode] = useState<LiveLaunchMode>(
    initialMode === "EVM_CLASSIC_REWARDS" ? "EVM_CLASSIC_REWARDS" : "EVM_PERP_BACKED",
  );

  const [name, setName] = useState("");
  const [symbol, setSymbol] = useState("");
  const [description, setDescription] = useState("");
  const [twitter, setTwitter] = useState("");
  const [website, setWebsite] = useState("");
  const [initialBuyUsdc, setInitialBuyUsdc] = useState("25");

  const [perpCat, setPerpCat] = useState<(typeof PERP_CATS)[number]>("ALL");
  const [perpSearch, setPerpSearch] = useState("");
  const [selectedPerpId, setSelectedPerpId] = useState<number>(() => {
    const preferred =
      perps.find((p) => p.symbol === "BTC") ||
      perps.find((p) => p.symbol === "ETH") ||
      perps[0];
    return preferred?.marketId ?? 1;
  });
  const [perpDirection, setPerpDirection] = useState<"LONG" | "SHORT">("LONG");
  const [perpLeverage, setPerpLeverage] = useState(5);

  const [selectedRewardSymbol, setSelectedRewardSymbol] = useState<string>(() => {
    const lit = spots.find((s) => s.baseSymbol === "LIT") || spots[0];
    return lit?.baseSymbol ?? "USDC";
  });

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const filteredPerps = useMemo(() => {
    const q = perpSearch.trim().toLowerCase();
    return perps
      .filter((p) => (perpCat === "ALL" ? true : p.category === perpCat))
      .filter((p) => (q ? p.symbol.toLowerCase().includes(q) : true))
      .slice(0, 80);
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
  const creationFeeUsdc = vaultPool?.creationFeeUsdc ?? LAUNCH_CREATION_FEE_USDC;
  const parsedInitialBuy = Math.max(0, Number(initialBuyUsdc) || 0);
  const totalTransferUsdc = creationFeeUsdc + parsedInitialBuy;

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
      const payload = {
        mode,
        name: name.trim(),
        symbol: symbol.trim().toUpperCase(),
        description: description.trim(),
        twitter: twitter.trim() || undefined,
        website: website.trim() || undefined,
        creatorAddress: walletAddress,
        initialBuyUsdc: parsedInitialBuy,
        graduationTargetUsdc: 50000,
        feeSplit: fixedFees,
        perpMarketId: mode === "EVM_PERP_BACKED" ? selectedPerp?.marketId : undefined,
        perpDirection,
        perpLeverage: Math.min(perpLeverage, selectedPerp?.maxLeverage ?? 20),
        antiLiquidationEnabled: false,
        profitRatchetPct: 0,
        rewardSpotMarketId: mode === "EVM_CLASSIC_REWARDS" ? (selectedSpot?.marketId ?? null) : undefined,
        rewardSymbol: mode === "EVM_CLASSIC_REWARDS" ? selectedRewardSymbol : undefined,
        rewardVenue: mode === "EVM_CLASSIC_REWARDS" ? ("LIGHTER_CORE" as const) : undefined,
      };

      let created: LaunchDetail;
      if (isLiveCore && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
        const prep = await api.prepareLaunch(payload);
        const l1Sig = await personalSign(walletAddress, prep.l1SignatureBody);
        created = await api.submitSignedLaunch({
          intentId: prep.intentId,
          l1Sig,
        });
      } else {
        created = await api.createLaunch(payload);
      }
      onLaunched(created);
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Deploy failed";
      setError(msg);
      if (onOpenBridge && msg.toLowerCase().includes("deposit")) {
        onOpenBridge();
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <form
      onSubmit={handleSubmit}
      className="bg-[#0b0c12] border border-white/[0.07] divide-y divide-white/[0.07]"
    >
      {/* Clean 2-Mode Switcher Header (Live Lighter Core Architectures Only) */}
      <div className="grid grid-cols-1 md:grid-cols-2 divide-y md:divide-y-0 md:divide-x divide-white/[0.07]">
        {(
          [
            {
              id: "EVM_PERP_BACKED",
              title: "Backed by Perps",
              sub: "Lighter Core · 24h Perp Cycles & 0% Buyback",
              variant: "perp" as const,
              accent: "#3cffb2",
            },
            {
              id: "EVM_CLASSIC_REWARDS",
              title: "Spot Holder Rewards",
              sub: "Lighter Core · 1h Automatic Spot Airdrops",
              variant: "rewards" as const,
              accent: "#45f3ff",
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
                  placeholder="Bitcoin Turbo"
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
                  placeholder="BTC5X"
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
                  step="any"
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
                  placeholder="Search BTC, ETH, XAU, TSLA..."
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
                <div className="text-[11px] text-[#7e8192]">
                  Spot Holder Reward Asset (Lighter Core Mainnet)
                </div>
                <span className="font-mono text-[10px] text-[#3cffb2]">
                  Live Lighter Spot Markets
                </span>
              </div>
              <div className="grid grid-cols-2 sm:grid-cols-4 gap-1.5">
                {[
                  ...spots.map((s) => ({
                    symbol: s.baseSymbol,
                    price: fmtUsd(s.lastTradePrice),
                    sub: s.symbol,
                  })),
                  { symbol: "USDC", price: "$1.00", sub: "Native USDC" },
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
                      <span className="text-[9px] text-[#7e8192]">{opt.sub}</span>
                    </div>
                    <div className="text-[10px] text-[#7e8192] mt-0.5">{opt.price}</div>
                  </button>
                ))}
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
              <span>
                <span className="text-[#3cffb2]">80%</span>{" "}
                {mode === "EVM_PERP_BACKED"
                  ? "Token Perp & 0%-Fee Buyback"
                  : "1h Holder Rewards"}{" "}
                · <span className="text-white">20%</span> LightFun
              </span>
            </div>
          </div>
        </div>

        {/* Right: Clean Summary & Deploy */}
        <div className="lg:col-span-4 p-4 flex flex-col justify-between gap-4">
          <div className="space-y-2.5 font-mono text-[11px] tabular-nums">
            <div className="flex items-center justify-between pb-2 border-b border-white/[0.06]">
              <span className="text-xs text-white font-semibold">Summary</span>
              {isLiveCore && vaultPool && (
                <span
                  className={`text-[10px] px-1.5 py-0.5 rounded-[2px] border ${
                    vaultPool.readyCount > 0
                      ? "text-[#3cffb2] bg-[#3cffb2]/10 border-[#3cffb2]/30"
                      : "text-[#f5c95c] bg-[#f5c95c]/10 border-[#f5c95c]/30"
                  }`}
                >
                  Vault Pool: {vaultPool.readyCount} ready
                </span>
              )}
            </div>
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Token</span>
              <span className="text-white">
                {name || "—"} ({symbol || "—"})
              </span>
            </div>
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Architecture</span>
              <span className="text-[#45f3ff]">
                {mode === "EVM_PERP_BACKED" ? "Perp-Backed" : "Spot Rewards"}
              </span>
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
                    <span className="text-[#7e8192]">(Lighter Core)</span>
                  </span>
                </div>
                <div className="flex justify-between">
                  <span className="text-[#7e8192]">Airdrop Cycle</span>
                  <span className="text-[#b4b7c5]">1h · Min $15 · Full-Hr Hold</span>
                </div>
              </>
            )}
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Fee</span>
              <span className="text-[#b4b7c5]">1.00% (80% Token / 20% LightFun)</span>
            </div>
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Vault Creation Fee</span>
              <span className="text-white">{fmtUsd(creationFeeUsdc)}</span>
            </div>
            <div className="flex justify-between">
              <span className="text-[#7e8192]">Initial Buy</span>
              <span className="text-white">{fmtUsd(parsedInitialBuy)}</span>
            </div>
            <div className="flex justify-between pt-1.5 border-t border-white/[0.06]">
              <span className="text-[#b4b7c5] font-semibold">Total (1 Transfer)</span>
              <span className="text-[#3cffb2] font-semibold">
                {fmtUsd(totalTransferUsdc)}
              </span>
            </div>
            <div className="text-[10px] text-[#7e8192] leading-relaxed">
              Dedicated Lighter Core Master Vault + Strategy Subaccount · 100% verifiable on Lighter Explorer
            </div>
            {isLiveCore && vaultPool && vaultPool.readyCount === 0 && (
              <div className="p-2 rounded-[3px] border border-[#f5c95c]/30 bg-[#f5c95c]/10 text-[10.5px] text-[#f5c95c] leading-relaxed">
                Vault pool has 0 pre-warmed accounts right now. Configure REFILL_PRIVATE_KEY or register a funded vault on the server to enable instant token launches.
              </div>
            )}
          </div>

          <button
            type="submit"
            disabled={submitting}
            className="w-full h-9 bg-[#f5f5f5] hover:bg-white disabled:opacity-40 text-[#06060c] text-xs font-semibold rounded-[3px] transition active:scale-[0.985] cursor-pointer"
          >
            {!walletAddress
              ? "Connect Wallet to Deploy"
              : submitting
                ? "Sign & Deploying..."
                : `Deploy ${symbol || "Token"}`}
          </button>
        </div>
      </div>
    </form>
  );
};
