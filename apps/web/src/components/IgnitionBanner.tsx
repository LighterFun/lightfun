import React, { useMemo } from "react";
import { ArrowRight, TrendingUp } from "lucide-react";
import type { LaunchListItem } from "../lib/api";
import { fmtChange24h, fmtUsd } from "../lib/format";
import { DotMatrixIcon } from "./DotMatrixIcon";
import {
  getModeStyle,
  getSimpleInfoLabel,
  getSimpleInfoToneClass,
} from "./LaunchMarketCard";
import { LighterMatrixCanvas, type MatrixPulseSignal } from "./LighterMatrixCanvas";
import { PixelEmblem } from "./PixelEmblem";

interface IgnitionBannerProps {
  allLaunches: LaunchListItem[];
  priceChanges: Record<string, number>;
  pulse: MatrixPulseSignal | null;
  onOpenToken: (id: string) => void;
  onOpenLaunch: () => void;
}

const FLAGSHIP_SYMBOLS = new Set(["LFUN", "LIGHTFUN"]);

function resolveChangePct(item: LaunchListItem, priceChanges: Record<string, number>): number {
  const real = priceChanges[item.id];
  if (typeof real === "number" && Number.isFinite(real)) return real;
  const basePrice = Math.max(
    1e-12,
    item.priceUsdc / (1 + Math.min(2, item.realUsdcReserve / 12_000)),
  );
  return basePrice > 0 ? ((item.priceUsdc - basePrice) / basePrice) * 100 : 0;
}

export const IgnitionBanner: React.FC<IgnitionBannerProps> = ({
  allLaunches,
  priceChanges,
  pulse,
  onOpenToken,
  onOpenLaunch,
}) => {
  const trendingTop5 = useMemo(
    () =>
      [...allLaunches]
        .sort((a, b) => b.volume24hUsdc - a.volume24hUsdc || b.marketCapUsdc - a.marketCapUsdc)
        .slice(0, 5),
    [allLaunches],
  );

  const flagshipLaunch = useMemo(
    () =>
      allLaunches.find((item) => FLAGSHIP_SYMBOLS.has(item.symbol.trim().toUpperCase())) ?? null,
    [allLaunches],
  );

  const flagshipChangePct = flagshipLaunch
    ? resolveChangePct(flagshipLaunch, priceChanges)
    : 0;
  const flagshipUp = flagshipChangePct >= 0;

  return (
    <section className="w-full px-3 pt-3 pb-4 bg-[#06060c]">
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-3">
        {/* LEFT 8 COLS: RECTANGULAR FLAGSHIP $LFUN BANNER */}
        <div className="relative lg:col-span-8 overflow-hidden rounded-[4px] border border-white/[0.1] bg-[#08090f] min-h-[240px] lg:h-[248px] px-6 py-5 sm:px-7 sm:py-5 flex flex-col sm:flex-row sm:items-center justify-between gap-5 lighter-corners">
          {/* Architectural obsidian aura & precision diagonal sheen (zero circular dot blobs) */}
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-0"
            style={{
              background: [
                "radial-gradient(360px 240px at 11% 50%, rgba(69, 243, 255, 0.12) 0%, rgba(69, 243, 255, 0) 70%)",
                "radial-gradient(420px 220px at 88% 36%, rgba(60, 255, 178, 0.07) 0%, rgba(60, 255, 178, 0) 72%)",
                "linear-gradient(125deg, rgba(69, 243, 255, 0.04) 0%, rgba(8, 9, 15, 0) 42%, rgba(69, 243, 255, 0.05) 100%)",
              ].join(", "),
            }}
          />

          {/* Hardware LED Rising Pixel Embers + Crisp Lighter Double-Blade Logo centered directly above bottom-right CTA */}
          <LighterMatrixCanvas
            pulse={pulse}
            rightOffsetPx={120}
            anchorY={0.4}
            scaleFactor={0.5}
          />

          {/* Subtle left legibility scrim */}
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-0 bg-gradient-to-r from-[#08090f]/90 via-[#08090f]/45 via-38% to-transparent"
          />

          {/* LEFT: Unified Token Component ([Avatar + LightFun/$LFUN] tightly paired with [MCap + centered 24h %]) */}
          <div
            role={flagshipLaunch ? "button" : undefined}
            tabIndex={flagshipLaunch ? 0 : undefined}
            onClick={flagshipLaunch ? () => onOpenToken(flagshipLaunch.id) : undefined}
            onKeyDown={
              flagshipLaunch
                ? (e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      onOpenToken(flagshipLaunch.id);
                    }
                  }
                : undefined
            }
            className={`relative z-10 inline-flex flex-col justify-center gap-3.5 text-left ${
              flagshipLaunch ? "cursor-pointer group" : ""
            }`}
          >
            {/* Top: Large Avatar + Large LightFun / $LFUN */}
            <div className="flex items-center gap-4 sm:gap-5">
              <img
                src={flagshipLaunch?.imageUrl || "/tokens/lfun.png"}
                alt={flagshipLaunch ? flagshipLaunch.symbol : "LFUN"}
                className="w-[104px] h-[104px] sm:w-[132px] sm:h-[132px] rounded-[8px] object-cover shrink-0 select-none"
              />
              <div className="flex flex-col justify-center min-w-0">
                <h1 className="text-[34px] sm:text-[42px] font-bold tracking-[-0.035em] text-white group-hover:text-[#45f3ff] transition-colors leading-none">
                  {flagshipLaunch ? flagshipLaunch.name : "LightFun"}
                </h1>
                <span className="font-mono text-[17px] sm:text-[20px] font-semibold text-[#45f3ff] tracking-[-0.01em] mt-2 leading-none">
                  {flagshipLaunch ? `$${flagshipLaunch.symbol}` : "$LFUN"}
                </span>
              </div>
            </div>

            {/* Directly under avatar: Larger MCap + 24h Change vertically centered to MCap height */}
            <div className="flex items-center gap-3.5 font-mono tabular-nums">
              <span className="text-[30px] sm:text-[38px] font-bold text-white tracking-[-0.025em] leading-none">
                {flagshipLaunch ? fmtUsd(flagshipLaunch.marketCapUsdc, true) : "$0.00"}
              </span>
              <span
                className={`text-[16px] sm:text-[18px] font-semibold leading-none ${
                  flagshipUp ? "text-[#3cffb2]" : "text-[#ff6678]"
                }`}
              >
                {fmtChange24h(flagshipChangePct)}
              </span>
            </div>
          </div>

          {/* BOTTOM-RIGHT CTA (sitting directly underneath the centered Lighter double-blade logo) */}
          <div className="relative z-10 shrink-0 self-start sm:self-end">
            <button
              type="button"
              onClick={flagshipLaunch ? () => onOpenToken(flagshipLaunch.id) : onOpenLaunch}
              className="h-11 px-5 min-w-[184px] justify-center bg-[#45f3ff] hover:bg-[#6ef5ff] text-[#05060b] font-semibold text-[13.5px] rounded-[3px] inline-flex items-center gap-2 transition-[background-color,transform] duration-150 active:scale-[0.96] cursor-pointer"
            >
              <span>
                {flagshipLaunch ? `Trade $${flagshipLaunch.symbol}` : "Launch on LightFun"}
              </span>
              <ArrowRight className="w-4 h-4" strokeWidth={2.25} />
            </button>
          </div>
        </div>

        {/* RIGHT 4 COLS: TRENDING TOP-5 LAUNCHES BY 24H VOLUME */}
        <div className="lg:col-span-4 rounded-[4px] border border-white/[0.09] bg-[#090a10] min-h-[236px] lg:h-[248px] flex flex-col overflow-hidden">
          <div className="h-9 px-3.5 border-b border-white/[0.07] bg-[#0b0c13] flex items-center justify-between gap-2 shrink-0">
            <div className="flex items-center gap-2">
              <TrendingUp className="w-3.5 h-3.5 text-[#3cffb2] shrink-0" strokeWidth={2.2} />
              <span className="font-mono text-[11.5px] font-semibold uppercase tracking-[0.1em] text-white">
                Trending
              </span>
            </div>
            <div className="flex items-center gap-2.5 font-mono text-[10px] uppercase tracking-[0.08em] text-[#6d7184] shrink-0">
              <span className="w-[62px] text-right whitespace-nowrap">24h Vol</span>
              <span className="w-[52px] text-right whitespace-nowrap">24h</span>
            </div>
          </div>

          {trendingTop5.length > 0 ? (
            <div className="flex-1 min-h-0 grid grid-rows-5 divide-y divide-white/[0.05]">
              {[0, 1, 2, 3, 4].map((slotIdx) => {
                const item = trendingTop5[slotIdx];
                const rankLabel = String(slotIdx + 1).padStart(2, "0");
                if (!item) {
                  return (
                    <div
                      key={`empty-${slotIdx}`}
                      className="px-3.5 flex items-center justify-between font-mono text-[11px] text-[#3a3e4f] select-none"
                    >
                      <span className="tabular-nums">{rankLabel}</span>
                      <span className="text-[10px] uppercase tracking-[0.08em]">Open Slot</span>
                    </div>
                  );
                }

                const style = getModeStyle(item.mode);
                const chg = resolveChangePct(item, priceChanges);
                const up = chg >= 0;

                return (
                  <button
                    key={item.id}
                    type="button"
                    onClick={() => onOpenToken(item.id)}
                    className="w-full px-3.5 flex items-center justify-between gap-2.5 hover:bg-white/[0.04] transition-colors cursor-pointer text-left"
                  >
                    <div className="flex items-center gap-2.5 min-w-0">
                      <span
                        className={`font-mono text-[11px] font-semibold tabular-nums w-4 shrink-0 ${
                          slotIdx === 0 ? "text-[#3cffb2]" : "text-[#6d7184]"
                        }`}
                      >
                        {rankLabel}
                      </span>
                      <PixelEmblem
                        seedKey={item.id}
                        imageUrl={item.imageUrl}
                        alt={item.symbol}
                        accentColor={style.color}
                        size={24}
                      />
                      <div className="min-w-0 flex flex-col justify-center gap-[2px]">
                        <div className="text-[12.5px] font-semibold text-white leading-[1.1] truncate">
                          {item.symbol}
                        </div>
                        <span
                          className={`font-mono text-[10px] font-medium leading-[1.1] truncate w-fit max-w-full ${getSimpleInfoToneClass(item)}`}
                        >
                          {getSimpleInfoLabel(item)}
                        </span>
                      </div>
                    </div>

                    <div className="flex items-center gap-2.5 font-mono tabular-nums shrink-0">
                      <span className="text-[12px] font-semibold text-white w-[62px] text-right whitespace-nowrap">
                        {fmtUsd(item.volume24hUsdc, true)}
                      </span>
                      <span
                        className={`text-[11px] font-medium w-[52px] text-right whitespace-nowrap ${
                          up ? "text-[#3cffb2]" : "text-[#ff6678]"
                        }`}
                      >
                        {fmtChange24h(chg)}
                      </span>
                    </div>
                  </button>
                );
              })}
            </div>
          ) : (
            <div className="relative flex-1 min-h-0 flex flex-col">
              <div
                aria-hidden="true"
                className="absolute inset-0 grid grid-rows-5 divide-y divide-white/[0.04] pointer-events-none"
              >
                {["01", "02", "03", "04", "05"].map((rank) => (
                  <div
                    key={rank}
                    className="px-3.5 flex items-center justify-between font-mono text-[10.5px] text-white/[0.12] tabular-nums"
                  >
                    <span>{rank}</span>
                    <span>—</span>
                  </div>
                ))}
              </div>

              <div className="relative z-10 flex-1 flex flex-col items-center justify-center gap-2 px-4 text-center bg-[#090a10]/55">
                <DotMatrixIcon variant="perp" size={24} accentColor="#3cffb2" />
                <div className="space-y-0.5">
                  <div className="font-mono text-[12px] font-medium text-[#d5d8e2]">
                    No trending launches yet
                  </div>
                  <div className="text-[11px] text-[#6d7184]">
                    Top 5 tokens by 24h volume rank here live
                  </div>
                </div>
              </div>
            </div>
          )}
        </div>
      </div>
    </section>
  );
};
