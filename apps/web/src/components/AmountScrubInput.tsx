import React, { useCallback, useEffect, useRef, useState } from "react";

const TICK_COUNT = 29; // Indices 0..28 => exact quarters at 7 (25%), 14 (50%), 21 (75%), 28 (100%)
const LAST_IDX = TICK_COUNT - 1;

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
  /** Reserved for semantic side context. */
  tone?: "buy" | "sell";
  placeholder?: string;
}

export const AmountScrubInput: React.FC<AmountScrubInputProps> = ({
  value,
  onValueChange,
  percent,
  onPercentChange,
  unit,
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
    const padX = 2;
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

  const hudPct = isDragging ? safePct : hoverPct;
  const hudVisible = hudPct !== null;
  const hudLeftPct = hudPct !== null ? Math.max(12, Math.min(88, hudPct)) : 50;
  const frontierIdx = safePct > 0 ? Math.min(LAST_IDX, Math.round((safePct / 100) * LAST_IDX)) : -1;

  return (
    <div className="flex items-center gap-2.5">
      {/* LEFT: Containerless Vertical Tick-Bar Horizontal Scrubber (fills strictly inside the ticks in crisp off-white) */}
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
        className="relative flex-1 min-w-0 h-9 px-0.5 flex items-center select-none touch-none cursor-ew-resize outline-none focus-visible:ring-1 focus-visible:ring-white/30 rounded-[3px]"
      >
        {/* Floating HUD % readout pill (visible strictly while hovering or dragging) */}
        <div
          aria-hidden="true"
          style={{ left: `${hudLeftPct}%` }}
          className={`pointer-events-none absolute -top-6 -translate-x-1/2 z-30 px-1.5 h-[19px] rounded-[3px] bg-[#131622]/95 border border-white/[0.12] shadow-[0_4px_10px_rgba(0,0,0,0.65)] font-mono text-[10px] font-semibold tabular-nums text-[#f2f4fa] flex items-center justify-center transition-[opacity,transform] duration-100 ${
            hudVisible ? "opacity-100 translate-y-0" : "opacity-0 translate-y-1"
          }`}
        >
          {hudPct ?? 0}%
        </div>

        {/* 29 Precision Vertical Ticks (|||||||||) — subtle height accents at 25% / 50% / 75%, zero dots, zero container */}
        <div className="w-full h-full flex items-center justify-between">
          {Array.from({ length: TICK_COUNT }, (_, idx) => {
            const tickPct = (idx / LAST_IDX) * 100;
            const isHalf = idx === 14;
            const isQuarter = idx === 7 || idx === 21;

            const isFilled = safePct > 0 && tickPct <= safePct + 0.35;
            const isFrontier = idx === frontierIdx;
            const isHoverPreview =
              !isDragging &&
              hoverPct !== null &&
              hoverPct > 0 &&
              !isFilled &&
              tickPct <= hoverPct + 0.35;

            const heightPx = isHalf ? 17 : isQuarter ? 15 : 12;

            // Fill strictly inside the bars themselves with a sleek whitish gradient (zero outside glow)
            const fillRatio = frontierIdx > 0 ? Math.min(1, idx / frontierIdx) : 1;
            const litAlpha = isFrontier ? 0.98 : 0.72 + fillRatio * 0.22;

            let bgColor: string;
            if (isFilled) {
              bgColor = `rgba(240, 243, 250, ${litAlpha.toFixed(2)})`;
            } else if (isHoverPreview) {
              bgColor = isHalf
                ? "rgba(240, 243, 250, 0.46)"
                : isQuarter
                  ? "rgba(240, 243, 250, 0.38)"
                  : "rgba(240, 243, 250, 0.28)";
            } else if (isHalf) {
              bgColor = "rgba(255, 255, 255, 0.36)";
            } else if (isQuarter) {
              bgColor = "rgba(255, 255, 255, 0.27)";
            } else {
              bgColor = "rgba(255, 255, 255, 0.14)";
            }

            return (
              <span
                key={idx}
                aria-hidden="true"
                style={{
                  width: "2px",
                  height: `${heightPx}px`,
                  backgroundColor: bgColor,
                  transform: isFrontier && isDragging ? "scaleY(1.1)" : "scaleY(1)",
                }}
                className="block rounded-full transition-[background-color,transform] duration-75"
              />
            );
          })}
        </div>
      </div>

      {/* RIGHT: Compact Numeric Amount Box */}
      <div className="w-[104px] shrink-0 h-9 px-2 rounded-[4px] bg-[#06060c] border border-white/[0.1] focus-within:border-white/30 flex items-center gap-1 transition-colors">
        <input
          type="number"
          step="any"
          min="0"
          value={value}
          onChange={(e) => onValueChange(e.target.value)}
          placeholder={placeholder}
          className="w-full min-w-0 bg-transparent outline-none font-mono text-[13px] font-semibold text-white tabular-nums [appearance:textfield] [&::-webkit-outer-spin-button]:appearance-none [&::-webkit-inner-spin-button]:appearance-none"
        />
        <span className="shrink-0 font-mono text-[10px] text-[#7e8192] select-none max-w-[38px] truncate">
          {unit}
        </span>
      </div>
    </div>
  );
};
