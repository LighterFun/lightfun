import React from "react";
import { ArrowRight } from "lucide-react";
import type { HealthResponse, LaunchListItem } from "../lib/api";
import { fmtPct, fmtUsd } from "../lib/format";
import { LedProgressBar } from "./LedProgressBar";
import { LighterMatrixCanvas, type MatrixPulseSignal } from "./LighterMatrixCanvas";
import { PixelEmblem } from "./PixelEmblem";

export type EcosystemRealm = "EVM" | "CORE";

interface IgnitionBannerProps {
  realm: EcosystemRealm;
  king: LaunchListItem | null;
  totalVolume24h: number;
  marketsCount: number;
  health: HealthResponse | null;
  pulse: MatrixPulseSignal | null;
  busyLaunchId: string | null;
  onQuickBuy: (launch: LaunchListItem, amountUsdc: number) => void;
  onOpenToken: (id: string) => void;
  onOpenLaunch: () => void;
}

function getModeAccent(mode: LaunchListItem["mode"]): { label: string; color: string } {
  if (mode === "EVM_PERP_BACKED") return { label: "PERP-BACKED", color: "#3cffb2" };
  if (mode === "EVM_CLASSIC_REWARDS") return { label: "SPOT REWARDS", color: "#45f3ff" };
  return { label: "LIGHTER CORE", color: "#f5c95c" };
}

export const IgnitionBanner: React.FC<IgnitionBannerProps> = ({
  realm,
  king,
  totalVolume24h,
  marketsCount,
  health,
  pulse,
  busyLaunchId,
  onQuickBuy,
  onOpenToken,
  onOpenLaunch,
}) => {
  const gradPct = king
    ? Math.min(100, (king.realUsdcReserve / Math.max(1, king.graduationTargetUsdc)) * 100)
    : 0;
  const isGraduated = Boolean(king && (gradPct >= 100 || king.graduated));
  const nearGrad = !isGraduated && gradPct >= 90;
  const kingMeta = king ? getModeAccent(king.mode) : null;
  const tel = king?.livePerpTelemetry ?? null;
  const isKingBusy = king ? busyLaunchId === king.id : false;

  return (
    <section className="relative overflow-hidden border-b border-white/[0.07] bg-[#090a10] grid grid-cols-1 lg:grid-cols-12 min-h-[116px]">
      {/* Zero-lag Lighter Double-Blade Dot-Matrix Canvas (NO cursor hover effect; ripples on live trades) */}
      <LighterMatrixCanvas pulse={pulse} />

      {/* LEFT 9 COLS: KING OF THE CURVE */}
      <div className="relative z-10 lg:col-span-9 p-3 sm:px-4 flex flex-col justify-between gap-2.5 border-b lg:border-b-0 lg:border-r border-white/[0.07] bg-gradient-to-r from-[#090a10]/94 via-[#090a10]/70 to-transparent">
        {king && kingMeta ? (
          <>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <span className="inline-flex items-center gap-1.5 font-mono text-[10px] uppercase tracking-[0.12em] text-[#45f3ff] bg-[#45f3ff]/10 border border-[#45f3ff]/25 px-1.5 py-0.5 rounded-[2px]">
                  <span className="w-1.5 h-1.5 bg-[#45f3ff] rounded-[1px] animate-pulse" />
                  King of the Curve
                </span>
                <span className="font-mono text-[11px] text-[#7e8192] truncate">
                  {kingMeta.label}
                  {king.perpBacking
                    ? ` · ${king.perpBacking.direction} ${king.perpBacking.leverage}x ${king.perpBacking.symbol}`
                    : king.spotRewards
                      ? ` · ${king.spotRewards.rewardSymbol} YIELD`
                      : king.coreTicker
                        ? ` · ${king.coreTicker.targetSpotPair}`
                        : ""}
                </span>
              </div>

              {tel ? (
                <span
                  className={`font-mono text-[11px] tabular-nums px-1.5 py-0.5 rounded-[2px] border ${
                    tel.priceChangePct >= 0
                      ? "text-[#3cffb2] bg-[#3cffb2]/10 border-[#3cffb2]/20"
                      : "text-[#ff335c] bg-[#ff335c]/10 border-[#ff335c]/20"
                  }`}
                >
                  {fmtPct(tel.priceChangePct)} perp
                </span>
              ) : (
                <span className="font-mono text-[11px] tabular-nums text-[#8a8f9e] bg-white/[0.04] border border-white/[0.08] px-1.5 py-0.5 rounded-[2px]">
                  {king.tradesCount} trades
                </span>
              )}
            </div>

            <div className="flex flex-wrap items-center justify-between gap-3">
              <button
                type="button"
                onClick={() => onOpenToken(king.id)}
                className="flex items-center gap-3 text-left group cursor-pointer min-w-0"
              >
                <PixelEmblem
                  seedKey={king.id}
                  imageUrl={king.imageUrl}
                  alt={king.symbol}
                  accentColor={kingMeta.color}
                  size={40}
                />
                <div className="min-w-0">
                  <div className="flex items-baseline gap-2">
                    <span className="text-[18px] font-bold tracking-[-0.02em] text-white group-hover:text-[#45f3ff] transition-colors">
                      {king.symbol}
                    </span>
                    <span className="text-[12px] text-[#8a8f9e] truncate">{king.name}</span>
                  </div>
                  <div className="flex flex-wrap items-center gap-2 mt-0.5 font-mono text-[11px] tabular-nums text-[#9ea3b4]">
                    <span>
                      MCAP <strong className="text-white">{fmtUsd(king.marketCapUsdc, true)}</strong>
                    </span>
                    <span className="text-white/20">|</span>
                    <span>
                      VOL <strong className="text-white">{fmtUsd(king.volume24hUsdc, true)}</strong>
                    </span>
                    {tel && (
                      <>
                        <span className="text-white/20">|</span>
                        <span>
                          uPnL{" "}
                          <strong
                            className={
                              tel.unrealizedPnlUsdc >= 0 ? "text-[#3cffb2]" : "text-[#ff335c]"
                            }
                          >
                            {tel.unrealizedPnlUsdc >= 0 ? "+" : ""}
                            {fmtUsd(tel.unrealizedPnlUsdc)}
                          </strong>
                        </span>
                        <span className="text-white/20 hidden sm:inline">|</span>
                        <span className="hidden sm:inline">
                          HEALTH{" "}
                          <strong className="text-white">{tel.healthFactor.toFixed(2)}x</strong>
                        </span>
                      </>
                    )}
                    {!tel && king.spotRewards && (
                      <>
                        <span className="text-white/20">|</span>
                        <span>
                          PAID{" "}
                          <strong className="text-[#45f3ff]">
                            {fmtUsd(king.spotRewards.totalDistributedUsdc, true)}{" "}
                            {king.spotRewards.rewardSymbol}
                          </strong>
                        </span>
                      </>
                    )}
                  </div>
                </div>
              </button>

              <div className="flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  disabled={isKingBusy}
                  onClick={() => onQuickBuy(king, 50)}
                  className="h-7 px-2.5 font-mono text-[11px] tabular-nums bg-white/[0.05] hover:bg-[#45f3ff]/15 hover:border-[#45f3ff]/40 hover:text-[#45f3ff] border border-white/10 rounded-[2px] text-[#d5d8e2] transition-[background-color,border-color,color,transform] duration-150 active:scale-[0.96] disabled:opacity-50 cursor-pointer"
                >
                  +$50
                </button>
                <button
                  type="button"
                  disabled={isKingBusy}
                  onClick={() => onQuickBuy(king, 250)}
                  className="h-7 px-2.5 font-mono text-[11px] tabular-nums bg-white/[0.05] hover:bg-[#45f3ff]/15 hover:border-[#45f3ff]/40 hover:text-[#45f3ff] border border-white/10 rounded-[2px] text-[#d5d8e2] transition-[background-color,border-color,color,transform] duration-150 active:scale-[0.96] disabled:opacity-50 cursor-pointer"
                >
                  +$250
                </button>
                <button
                  type="button"
                  onClick={() => onOpenToken(king.id)}
                  className="h-7 px-3 font-mono text-[11px] bg-white text-[#06060c] hover:bg-[#e8ecf5] font-semibold rounded-[2px] inline-flex items-center gap-1 transition-[background-color,transform] duration-150 active:scale-[0.96] cursor-pointer"
                >
                  Trade
                  <ArrowRight className="w-3 h-3" strokeWidth={2} />
                </button>
              </div>
            </div>

            <div className="flex items-center gap-2.5 pt-0.5">
              {!isGraduated && (
                <span
                  className={`font-mono text-[10px] uppercase tracking-[0.1em] shrink-0 ${
                    nearGrad ? "text-[#3cffb2] font-semibold" : "text-[#7e8192]"
                  }`}
                >
                  Bonding Curve
                </span>
              )}
              <LedProgressBar
                pct={gradPct}
                cells={36}
                stretch
                cellHeight={5}
                accent={gradPct >= 65 ? "#3cffb2" : "#45f3ff"}
              />
              <span
                className={`font-mono text-[11px] font-semibold tabular-nums shrink-0 ${
                  isGraduated || gradPct >= 65 ? "text-[#3cffb2]" : "text-[#45f3ff]"
                }`}
              >
                {isGraduated ? "GRADUATED" : `${gradPct.toFixed(1)}%`}
              </span>
              {!isGraduated && (
                <span className="font-mono text-[10px] tabular-nums text-[#585c6e] hidden sm:inline shrink-0">
                  TARGET {fmtUsd(king.graduationTargetUsdc, true)}
                </span>
              )}
            </div>
          </>
        ) : (
          <div className="flex items-center justify-between gap-4 py-1">
            <div>
              <div className="font-mono text-[10px] uppercase tracking-[0.12em] text-[#45f3ff]">
                {realm === "CORE" ? "Lighter Core Launchpad" : "Lighter EVM Launchpad"}
              </div>
              <p className="text-[13px] text-[#c7cbd6] mt-0.5">
                {realm === "CORE"
                  ? "Reserve a canonical Core spot ticker and stage liquidity for L1Interop migration."
                  : "Launch Perp-Backed or Spot Rewards tokens synced with live Lighter Mainnet markets."}
              </p>
            </div>
            <button
              type="button"
              onClick={onOpenLaunch}
              className="h-8 px-3.5 shrink-0 bg-[#45f3ff] hover:bg-[#6ef5ff] text-[#05060b] font-semibold text-[12px] rounded-[2px] transition-[background-color,transform] duration-150 active:scale-[0.96] cursor-pointer"
            >
              + Launch
            </button>
          </div>
        )}
      </div>

      {/* RIGHT 3 COLS: COMPACT PROTOCOL VITALS */}
      <div className="relative z-10 lg:col-span-3 p-3 sm:px-4 flex lg:flex-col justify-between gap-3 bg-[#08090f]/86">
        <div className="flex items-center justify-between lg:block">
          <div className="font-mono text-[9px] uppercase tracking-[0.12em] text-[#6d7184]">
            {realm === "CORE" ? "Core 24H Volume" : "EVM 24H Volume"}
          </div>
          <div className="font-mono text-[15px] font-semibold tabular-nums text-white mt-0.5">
            {fmtUsd(totalVolume24h, true)}
            <span className="text-[10px] font-normal text-[#6d7184] ml-2">
              {marketsCount} {marketsCount === 1 ? "market" : "markets"}
            </span>
          </div>
        </div>

        <div className="h-px bg-white/[0.06] hidden lg:block" />

        {realm === "EVM" ? (
          <div className="flex items-center justify-between lg:block">
            <div className="font-mono text-[9px] uppercase tracking-[0.12em] text-[#6d7184]">
              Live Perp Feed
            </div>
            <div className="font-mono text-[14px] font-semibold tabular-nums text-white mt-0.5">
              {health?.lighterSync.perpsCount ?? 209}{" "}
              <span className="text-[10px] font-normal text-[#3cffb2]">MAINNET</span>
            </div>
          </div>
        ) : (
          <div className="flex items-center justify-between lg:block">
            <div className="font-mono text-[9px] uppercase tracking-[0.12em] text-[#6d7184]">
              Live Spot Feed
            </div>
            <div className="font-mono text-[14px] font-semibold tabular-nums text-white mt-0.5">
              {health?.lighterSync.spotsCount ?? 11}{" "}
              <span className="text-[10px] font-normal text-[#f5c95c]">CORE SPOT</span>
            </div>
          </div>
        )}
      </div>
    </section>
  );
};
