import React, { useCallback, useEffect, useRef, useState } from "react";

const TICK_COUNT = 29; // Indices 0..28 => exact quarters at 7 (25%), 14 (50%), 21 (75%), 28 (100%)
const LAST_IDX = TICK_COUNT - 1;
const MILESTONES = new Set([7, 14, 21]);

export function formatScrubAmount(raw: number, isUsd = true): string {
  if (!Number.isFinite(raw) || raw <= 0) return "0";
  const decimals = isUsd ? 2 : raw >= 1000 ? 2 : raw >= 1 ? 4 : 6;
  const factor = Math.pow(10, decimals);
  const floored = Math.floor(raw * factor + 1e-9) / factor;
  if (floored <= 0) return "0";
  return Number(floored.toFixed(decimals)).toString();
}

function snapPercent(raw: number): number {
  const clamped = Math.max(0, Math.min(100, raw));
  if (clamped <= 1.5) return 0;
  if (clamped >= 98.5) return 100;
  for (const m of [25, 50, 75]) {
    if (Math.abs(clamped - m) <= 1.8) return m;
  }
  return Math.round(clamped);
}

export interface AmountScrubInputProps {
  /** Current text value of the amount input box. */
  value: string;
  /** Called whenever the user types in the numeric input box. */
  onValueChange: (next: string) => void;
  /** Current selected percentage (0..100). */
  percent: number;
  /** Called when the user drags, clicks, scrolls, or uses keyboard on the tick bar. */
  onPercentChange: (pct: number) => void;
  /** Unit label rendered inside the right end of the amount box (e.g. "USDC", "LIT", "TKA"). */
  unit: string;
  /** Color theme matching the active order side. */
  tone: "buy" | "sell";
  placeholder?: string;
}

export const AmountScrubInput: React.FC<AmountScrubInputProps> = ({
  value,
  onValueChange,
  percent,
  onPercentChange,
  unit,
  tone,
  placeholder = "0.00",
}) => {
  const trackRef = useRef<HTMLDivElement | null>(null);
  const draggingRef = useRef(false);
  const percentRef = useRef(percent);
  percentRef.current = percent;

  const [isDragging, setIsDragging] = useState(false);
  const [hoverPct, setHoverPct] = useState<number | null>(null);

  const safePct = Math.max(0, Math.min(100, Number.isFinite(percent) ? percent : 0));

  const pctFromClientX = useCallback((clientX: number): number => {
    const el = trackRef.current;
    if (!el) return 0;
    const rect = el.getBoundingClientRect();
    const padX = 10;
    const usable = Math.max(1, rect.width - padX * 2);
    const ratio = (clientX - rect.left - padX) / usable;
    return snapPercent(ratio * 100);
  }, []);

  const handlePointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0 && e.pointerType === "mouse") return;
    e.currentTarget.setPointerCapture(e.pointerId);
    draggingRef.current = true;
    setIsDragging(true);
    const next = pctFromClientX(e.clientX);
    setHoverPct(next);
    onPercentChange(next);
  };

  const handlePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    const next = pctFromClientX(e.clientX);
    setHoverPct(next);
    if (draggingRef.current) {
      onPercentChange(next);
    }
  };

  const handlePointerUp = (e: React.PointerEvent<HTMLDivElement>) => {
    if (draggingRef.current) {
      draggingRef.current = false;
      setIsDragging(false);
      try {
        e.currentTarget.releasePointerCapture(e.pointerId);
      } catch {
        // ignore if already released
      }
    }
  };

  const handlePointerLeave = () => {
    if (!draggingRef.current) {
      setHoverPct(null);
    }
  };

  // Support smooth mouse wheel & two-finger horizontal trackpad scroll over the tick bar
  useEffect(() => {
    const el = trackRef.current;
    if (!el) return;
    const onWheel = (e: WheelEvent) => {
      e.preventDefault();
      const dominant = Math.abs(e.deltaX) > Math.abs(e.deltaY) ? e.deltaX : -e.deltaY;
      if (dominant === 0) return;
      const dir = dominant > 0 ? 1 : -1;
      const cur = percentRef.current;
      const stepped =
        dir > 0
          ? Math.min(100, Math.floor(cur / 5) * 5 + 5)
          : Math.max(0, Math.ceil(cur / 5) * 5 - 5);
      onPercentChange(stepped);
      setHoverPct(stepped);
    };
    el.addEventListener("wheel", onWheel, { passive: false });
    return () => el.removeEventListener("wheel", onWheel);
  }, [onPercentChange]);

  const handleKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (e.key === "ArrowRight" || e.key === "ArrowUp") {
      e.preventDefault();
      onPercentChange(Math.min(100, Math.round(safePct / 5) * 5 + 5));
    } else if (e.key === "ArrowLeft" || e.key === "ArrowDown") {
      e.preventDefault();
      onPercentChange(Math.max(0, Math.round(safePct / 5) * 5 - 5));
    } else if (e.key === "Home") {
      e.preventDefault();
      onPercentChange(0);
    } else if (e.key === "End") {
      e.preventDefault();
      onPercentChange(100);
    }
  };

  const isBuy = tone === "buy";
  const accentHex = isBuy ? "#3cffb2" : "#ff6678";
  const accentRgb = isBuy ? "60, 255, 178" : "255, 102, 120";
  const hudPct = isDragging ? safePct : hoverPct;
  const hudVisible = hudPct !== null;
  const hudIsMilestone = hudPct === 25 || hudPct === 50 || hudPct === 75 || hudPct === 100;
  const hudLeftPct = hudPct !== null ? Math.max(15, Math.min(85, hudPct)) : 50;

  // Closest active frontier tick index when > 0%
  const frontierIdx = safePct > 0 ? Math.min(LAST_IDX, Math.round((safePct / 100) * LAST_IDX)) : -1;

  return (
    <div className="flex items-stretch gap-2">
      {/* LEFT: Futuristic OLED Vertical Tick-Meter Horizontal Scrubber */}
      <div
        ref={trackRef}
        role="slider"
        tabIndex={0}
        aria-label="Select percentage of available assets"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(safePct)}
        onPointerDown={handlePointerDown}
        onPointerMove={handlePointerMove}
        onPointerUp={handlePointerUp}
        onPointerCancel={handlePointerUp}
        onPointerLeave={handlePointerLeave}
        onKeyDown={handleKeyDown}
        className={`relative flex-1 min-w-0 h-11 px-2.5 rounded-[4px] bg-[#06060c] border flex items-center select-none touch-none cursor-ew-resize outline-none focus-visible:border-[#45f3ff]/60 transition-[border-color,box-shadow] duration-150 ${
          isDragging
            ? isBuy
              ? "border-[#3cffb2]/50 shadow-[inset_0_0_16px_rgba(60,255,178,0.08)]"
              : "border-[#ff6678]/50 shadow-[inset_0_0_16px_rgba(255,102,120,0.09)]"
            : "border-white/[0.1] hover:border-white/[0.19]"
        }`}
      >
        {/* Subtle ambient OLED under-glow clipped strictly to the active fill width */}
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-[1px] rounded-[3px] overflow-hidden"
        >
          <div
            className="h-full"
            style={{
              width: `${safePct}%`,
              background: `linear-gradient(90deg, rgba(${accentRgb}, 0.03) 0%, rgba(${accentRgb}, 0.14) 100%)`,
            }}
          />
        </div>

        {/* Floating HUD % readout pill (appears strictly while hovering or dragging) */}
        <div
          aria-hidden="true"
          style={{ left: `${hudLeftPct}%` }}
          className={`pointer-events-none absolute -top-7 -translate-x-1/2 z-30 px-1.5 h-5 rounded-[3px] bg-[#10131e]/95 border border-white/[0.14] shadow-[0_4px_12px_rgba(0,0,0,0.7)] font-mono text-[10.5px] font-semibold tabular-nums flex items-center justify-center transition-[opacity,transform] duration-100 ${
            hudVisible ? "opacity-100 translate-y-0" : "opacity-0 translate-y-1"
          } ${
            hudIsMilestone
              ? isBuy
                ? "text-[#3cffb2]"
                : "text-[#ff6678]"
              : "text-white"
          }`}
        >
          {hudPct ?? 0}%
        </div>

        {/* 29 Precision Vertical Ticks (|||||||||) with tall, brighter milestones at 25% / 50% / 75% */}
        <div className="relative z-10 w-full h-full flex items-center justify-between">
          {Array.from({ length: TICK_COUNT }, (_, idx) => {
            const tickPct = (idx / LAST_IDX) * 100;
            const isHalf = idx === 14;
            const isQuarter = idx === 7 || idx === 21;
            const isMilestone = MILESTONES.has(idx);
            const isEdge = idx === 0 || idx === LAST_IDX;

            const isFilled = safePct > 0 && tickPct <= safePct + 0.35;
            const isFrontier = idx === frontierIdx;
            const isHoverPreview =
              !isDragging &&
              hoverPct !== null &&
              hoverPct > 0 &&
              !isFilled &&
              tickPct <= hoverPct + 0.35;

            const heightPx = isHalf ? 24 : isQuarter ? 19 : isEdge ? 14 : 11;
            const widthPx = isHalf ? 2.5 : 2;

            // Graduated OLED intensity across the filled range (0.68 -> 1.0)
            const fillRatio = frontierIdx > 0 ? Math.min(1, idx / frontierIdx) : 1;
            const litAlpha = isFrontier ? 1 : 0.62 + fillRatio * 0.34;

            let bgColor: string;
            let glow = "none";

            if (isFilled) {
              bgColor = isFrontier ? accentHex : `rgba(${accentRgb}, ${litAlpha.toFixed(2)})`;
              if (isFrontier) {
                glow = `0 0 8px rgba(${accentRgb}, 0.85)`;
              } else if (isMilestone) {
                glow = `0 0 5px rgba(${accentRgb}, 0.5)`;
              }
            } else if (isHoverPreview) {
              bgColor = isMilestone
                ? `rgba(${accentRgb}, 0.52)`
                : `rgba(${accentRgb}, 0.28)`;
            } else if (isHalf) {
              bgColor = "rgba(255, 255, 255, 0.44)";
            } else if (isQuarter) {
              bgColor = "rgba(255, 255, 255, 0.32)";
            } else if (isEdge) {
              bgColor = "rgba(255, 255, 255, 0.2)";
            } else {
              bgColor = "rgba(255, 255, 255, 0.13)";
            }

            return (
              <span
                key={idx}
                aria-hidden="true"
                className="relative flex flex-col items-center justify-center h-full"
              >
                <span
                  style={{
                    width: `${widthPx}px`,
                    height: `${heightPx}px`,
                    backgroundColor: bgColor,
                    boxShadow: glow,
                    transform: isFrontier && isDragging ? "scaleY(1.12)" : "scaleY(1)",
                  }}
                  className="block rounded-full transition-[background-color,box-shadow,transform] duration-75"
                />
                {isMilestone && (
                  <span
                    style={{
                      backgroundColor: isFilled
                        ? accentHex
                        : isHoverPreview
                          ? `rgba(${accentRgb}, 0.55)`
                          : isHalf
                            ? "rgba(255, 255, 255, 0.4)"
                            : "rgba(255, 255, 255, 0.26)",
                    }}
                    className="absolute bottom-[3px] w-[2px] h-[2px] rounded-full transition-colors duration-75"
                  />
                )}
              </span>
            );
          })}
        </div>
      </div>

      {/* RIGHT: Compact Numeric Amount Box (100 USDC) */}
      <div className="w-[126px] shrink-0 h-11 px-2.5 rounded-[4px] bg-[#06060c] border border-white/[0.1] focus-within:border-[#45f3ff]/55 flex items-center gap-1.5 transition-colors">
        <input
          type="number"
          step="any"
          min="0"
          value={value}
          onChange={(e) => onValueChange(e.target.value)}
          placeholder={placeholder}
          className="w-full min-w-0 bg-transparent outline-none font-mono text-[14.5px] font-semibold text-white tabular-nums [appearance:textfield] [&::-webkit-outer-spin-button]:appearance-none [&::-webkit-inner-spin-button]:appearance-none"
        />
        <span className="shrink-0 font-mono text-[11px] text-[#7e8192] select-none max-w-[46px] truncate">
          {unit}
        </span>
      </div>
    </div>
  );
};
