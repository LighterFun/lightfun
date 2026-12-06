import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, Minus, Plus, X } from "lucide-react";
import { MarketAvatar } from "./MarketAvatar";

export type PerpMarginMode = "CROSS" | "ISOLATED";
export type CoreAccountMode = "UNIFIED" | "STANDARD";

const TICK_COUNT = 29;
const LAST_IDX = TICK_COUNT - 1;

interface LeverageScrubInputProps {
  value: number;
  maxLeverage: number;
  onChange: (nextLeverage: number) => void;
}

/**
 * Compact single-row Leverage scrubber matching AmountScrubInput:
 * containerless feathered vertical tick-bar on the left + pixel-tight editable "25x" box on the right (no +/-).
 */
export const LeverageScrubInput: React.FC<LeverageScrubInputProps> = ({
  value,
  maxLeverage,
  onChange,
}) => {
  const safeMax = Math.max(1, Math.round(maxLeverage));
  const clampedValue = Math.min(safeMax, Math.max(1, Math.round(value)));
  const [textVal, setTextVal] = useState<string>(() => String(clampedValue));
  const [isDragging, setIsDragging] = useState(false);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const trackRef = useRef<HTMLDivElement | null>(null);
  const draggingRef = useRef(false);

  useEffect(() => {
    setTextVal(String(clampedValue));
  }, [clampedValue]);

  const setClamped = useCallback(
    (next: number) => {
      const c = Math.min(safeMax, Math.max(1, Math.round(next)));
      setTextVal(String(c));
      onChange(c);
    },
    [safeMax, onChange],
  );

  const presets = useMemo(() => {
    if (safeMax <= 1) return [1];
    const candidates = [
      1,
      Math.round(safeMax * 0.25),
      Math.round(safeMax * 0.5),
      Math.round(safeMax * 0.75),
      safeMax,
    ];
    const raw =
      safeMax === 50
        ? [1, 5, 10, 25, 50]
        : safeMax === 25
          ? [1, 5, 10, 15, 25]
          : safeMax === 20
            ? [1, 5, 10, 15, 20]
            : safeMax === 10
              ? [1, 2, 5, 8, 10]
              : safeMax === 5
                ? [1, 2, 3, 4, 5]
                : candidates;
    return Array.from(new Set(raw.filter((n) => n >= 1 && n <= safeMax))).sort((a, b) => a - b);
  }, [safeMax]);

  const ratioFromLev = useCallback(
    (lv: number) => {
      if (safeMax <= 1 || presets.length <= 1) return 1;
      const c = Math.min(safeMax, Math.max(1, lv));
      const segs = presets.length - 1;
      for (let i = 0; i < segs; i++) {
        const a = presets[i];
        const b = presets[i + 1];
        if (c <= b || i === segs - 1) {
          const t = b > a ? (c - a) / (b - a) : 0;
          return Math.max(0, Math.min(1, (i + t) / segs));
        }
      }
      return 1;
    },
    [safeMax, presets],
  );

  const levAndIdxFromClientX = useCallback(
    (clientX: number) => {
      const el = trackRef.current;
      if (!el || safeMax <= 1 || presets.length <= 1) return { lev: 1, idx: LAST_IDX };
      const rect = el.getBoundingClientRect();
      const ratio = Math.max(0, Math.min(1, (clientX - rect.left) / Math.max(1, rect.width)));
      const segs = presets.length - 1;
      const scaled = ratio * segs;
      const segIdx = Math.min(segs - 1, Math.floor(scaled));
      const t = scaled - segIdx;
      const raw = presets[segIdx] + t * (presets[segIdx + 1] - presets[segIdx]);
      return {
        lev: Math.min(safeMax, Math.max(1, Math.round(raw))),
        idx: Math.min(LAST_IDX, Math.round(ratio * LAST_IDX)),
      };
    },
    [safeMax, presets],
  );

  const pct = ratioFromLev(clampedValue) * 100;
  const frontierIdx =
    safeMax > 1 ? Math.min(LAST_IDX, Math.round((pct / 100) * LAST_IDX)) : LAST_IDX;
  const frontierPct = (frontierIdx / LAST_IDX) * 100;

  return (
    <div className="flex items-center gap-2.5">
      {/* LEFT: Containerless Feathered Vertical Tick-Bar Scrubber */}
      <div
        ref={trackRef}
        role="slider"
        tabIndex={0}
        aria-label="Leverage"
        aria-valuemin={1}
        aria-valuemax={safeMax}
        aria-valuenow={clampedValue}
        onPointerDown={(e) => {
          if (e.button !== 0 && e.pointerType === "mouse") return;
          e.currentTarget.setPointerCapture(e.pointerId);
          draggingRef.current = true;
          setIsDragging(true);
          const { lev } = levAndIdxFromClientX(e.clientX);
          setClamped(lev);
        }}
        onPointerMove={(e) => {
          const { lev, idx } = levAndIdxFromClientX(e.clientX);
          if (draggingRef.current) {
            setClamped(lev);
          } else {
            setHoverIdx(idx);
          }
        }}
        onPointerUp={(e) => {
          if (draggingRef.current) {
            draggingRef.current = false;
            setIsDragging(false);
            try {
              e.currentTarget.releasePointerCapture(e.pointerId);
            } catch {
              // ignore
            }
          }
        }}
        onPointerCancel={() => {
          draggingRef.current = false;
          setIsDragging(false);
        }}
        onPointerLeave={() => {
          if (!draggingRef.current) setHoverIdx(null);
        }}
        onKeyDown={(e) => {
          if (e.key === "ArrowRight" || e.key === "ArrowUp") {
            e.preventDefault();
            setClamped(clampedValue + 1);
          } else if (e.key === "ArrowLeft" || e.key === "ArrowDown") {
            e.preventDefault();
            setClamped(clampedValue - 1);
          } else if (e.key === "Home") {
            e.preventDefault();
            setClamped(1);
          } else if (e.key === "End") {
            e.preventDefault();
            setClamped(safeMax);
          }
        }}
        className="relative flex-1 min-w-0 h-9 px-0.5 flex items-center select-none touch-none cursor-ew-resize outline-none focus-visible:ring-1 focus-visible:ring-white/30 rounded-[3px]"
      >
        <div className="relative w-full h-full flex items-center justify-between">
          {frontierIdx > 0 && (
            <span
              aria-hidden="true"
              style={{
                width: `${frontierPct}%`,
                background:
                  "linear-gradient(90deg, rgba(235, 240, 255, 0) 0%, rgba(236, 241, 255, 0.09) 28%, rgba(242, 246, 255, 0.20) 74%, rgba(250, 252, 255, 0.34) 100%)",
                maskImage:
                  "linear-gradient(180deg, transparent 0%, rgba(0, 0, 0, 0.52) 26%, black 50%, rgba(0, 0, 0, 0.52) 74%, transparent 100%)",
                WebkitMaskImage:
                  "linear-gradient(180deg, transparent 0%, rgba(0, 0, 0, 0.52) 26%, black 50%, rgba(0, 0, 0, 0.52) 74%, transparent 100%)",
              }}
              className="pointer-events-none absolute left-0 top-1/2 -translate-y-1/2 h-[22px] z-0"
            />
          )}

          {Array.from({ length: TICK_COUNT }, (_, idx) => {
            const isHalf = idx === 14;
            const isQuarter = idx === 7 || idx === 21;
            const isFrontier = idx === frontierIdx;
            const isFilled = idx <= frontierIdx;
            const isNearLeft = idx === frontierIdx - 1;
            const isRightEcho = idx === frontierIdx + 1;
            const isHoverPreview =
              !isDragging && hoverIdx !== null && !isFilled && idx <= hoverIdx;

            const baseHeight = isHalf ? 16 : isQuarter ? 14 : 11;
            const heightPx = isFrontier
              ? 21
              : isNearLeft
                ? Math.max(baseHeight, 14)
                : baseHeight;
            const widthPx = isFrontier ? 3 : 2;

            const fillRatio = frontierIdx > 0 ? idx / frontierIdx : 1;
            const litAlpha = 0.28 + Math.pow(fillRatio, 1.55) * 0.64;

            let bgColor: string;
            if (isFrontier) {
              bgColor = "#ffffff";
            } else if (isFilled) {
              bgColor = `rgba(236, 240, 250, ${litAlpha.toFixed(2)})`;
            } else if (isHoverPreview) {
              bgColor = isHalf
                ? "rgba(236, 240, 250, 0.42)"
                : isQuarter
                  ? "rgba(236, 240, 250, 0.34)"
                  : "rgba(236, 240, 250, 0.24)";
            } else if (isRightEcho) {
              bgColor = isHalf
                ? "rgba(236, 240, 250, 0.38)"
                : isQuarter
                  ? "rgba(236, 240, 250, 0.30)"
                  : "rgba(236, 240, 250, 0.22)";
            } else if (isHalf) {
              bgColor = "rgba(255, 255, 255, 0.30)";
            } else if (isQuarter) {
              bgColor = "rgba(255, 255, 255, 0.22)";
            } else {
              bgColor = "rgba(255, 255, 255, 0.13)";
            }

            return (
              <span
                key={idx}
                aria-hidden="true"
                style={{
                  width: `${widthPx}px`,
                  height: `${heightPx}px`,
                  backgroundColor: bgColor,
                  boxShadow: isFrontier ? "0 0 12px rgba(255, 255, 255, 0.42)" : "none",
                  transform: isFrontier && isDragging ? "scaleY(1.08)" : "scaleY(1)",
                }}
                className="relative z-10 block rounded-full transition-[background-color,height,width,box-shadow,transform] duration-75"
              />
            );
          })}
        </div>
      </div>

      {/* RIGHT: Compact Pixel-Tight Leverage Box (e.g. "25x") */}
      <label className="w-[62px] shrink-0 h-9 px-2 rounded-[4px] bg-[#06060c] border border-white/[0.1] focus-within:border-white/30 flex items-center justify-center cursor-text transition-colors">
        <span className="inline-flex items-baseline justify-center font-mono tabular-nums">
          <span className="relative inline-block">
            <span
              aria-hidden="true"
              className="invisible whitespace-pre text-[13.5px] font-bold leading-none px-[1px]"
            >
              {textVal || "1"}
            </span>
            <input
              type="text"
              inputMode="numeric"
              pattern="[0-9]*"
              value={textVal}
              onChange={(e) => {
                const digits = e.target.value.replace(/[^0-9]/g, "").slice(0, 3);
                setTextVal(digits);
                const n = Number(digits);
                if (digits.length > 0 && Number.isFinite(n) && n >= 1) {
                  onChange(Math.min(safeMax, Math.round(n)));
                }
              }}
              onBlur={() => setTextVal(String(clampedValue))}
              aria-label="Leverage value"
              className="absolute inset-0 w-full h-full bg-transparent text-center text-[13.5px] font-bold text-white leading-none outline-none p-0 m-0"
            />
          </span>
          <span className="text-[12px] font-semibold text-[#8a8f9e] leading-none select-none">
            x
          </span>
        </span>
      </label>
    </div>
  );
};

interface LeverageTickControlProps {
  value: number;
  maxLeverage: number;
  onChange: (nextLeverage: number) => void;
  /** Optional control placed to the left of the numeric stepper (e.g. Long/Short toggle in LaunchStudio) */
  leadingControl?: React.ReactNode;
  compact?: boolean;
}

export const LeverageTickControl: React.FC<LeverageTickControlProps> = ({
  value,
  maxLeverage,
  onChange,
  leadingControl,
  compact = false,
}) => {
  const safeMax = Math.max(1, Math.round(maxLeverage));
  const clampedValue = Math.min(safeMax, Math.max(1, Math.round(value)));
  const [textVal, setTextVal] = useState<string>(() => String(clampedValue));
  const [isDragging, setIsDragging] = useState(false);
  const trackRef = useRef<HTMLDivElement | null>(null);
  const draggingRef = useRef(false);

  useEffect(() => {
    setTextVal(String(clampedValue));
  }, [clampedValue]);

  const setClamped = useCallback(
    (next: number) => {
      const c = Math.min(safeMax, Math.max(1, Math.round(next)));
      setTextVal(String(c));
      onChange(c);
    },
    [safeMax, onChange],
  );

  const presets = useMemo(() => {
    if (safeMax <= 1) return [1];
    const candidates = [
      1,
      Math.round(safeMax * 0.25),
      Math.round(safeMax * 0.5),
      Math.round(safeMax * 0.75),
      safeMax,
    ];
    const raw =
      safeMax === 50
        ? [1, 5, 10, 25, 50]
        : safeMax === 25
          ? [1, 5, 10, 15, 25]
          : safeMax === 20
            ? [1, 5, 10, 15, 20]
            : safeMax === 10
              ? [1, 2, 5, 8, 10]
              : safeMax === 5
                ? [1, 2, 3, 4, 5]
                : candidates;
    return Array.from(new Set(raw.filter((n) => n >= 1 && n <= safeMax))).sort((a, b) => a - b);
  }, [safeMax]);

  // Piecewise-linear mapping across presets so every preset lands directly on its exact major tick & label
  const ratioFromLev = useCallback(
    (lv: number) => {
      if (safeMax <= 1 || presets.length <= 1) return 1;
      const c = Math.min(safeMax, Math.max(1, lv));
      const segs = presets.length - 1;
      for (let i = 0; i < segs; i++) {
        const a = presets[i];
        const b = presets[i + 1];
        if (c <= b || i === segs - 1) {
          const t = b > a ? (c - a) / (b - a) : 0;
          return Math.max(0, Math.min(1, (i + t) / segs));
        }
      }
      return 1;
    },
    [safeMax, presets],
  );

  const levFromClientX = useCallback(
    (clientX: number) => {
      const el = trackRef.current;
      if (!el || safeMax <= 1 || presets.length <= 1) return 1;
      const rect = el.getBoundingClientRect();
      const ratio = Math.max(0, Math.min(1, (clientX - rect.left) / Math.max(1, rect.width)));
      const segs = presets.length - 1;
      const scaled = ratio * segs;
      const idx = Math.min(segs - 1, Math.floor(scaled));
      const t = scaled - idx;
      const raw = presets[idx] + t * (presets[idx + 1] - presets[idx]);
      return Math.min(safeMax, Math.max(1, Math.round(raw)));
    },
    [safeMax, presets],
  );

  const pct = ratioFromLev(clampedValue) * 100;
  const frontierIdx =
    safeMax > 1 ? Math.min(LAST_IDX, Math.round((pct / 100) * LAST_IDX)) : LAST_IDX;
  const frontierPct = (frontierIdx / LAST_IDX) * 100;

  const btnSizeClass = compact ? "w-9 h-9" : "w-10 h-10";
  const boxHeightClass = compact ? "h-9" : "h-10";
  const valueTextClass = compact ? "text-[15px]" : "text-[17px]";
  const unitTextClass = compact ? "text-[13.5px]" : "text-[15px]";

  return (
    <div className={compact ? "space-y-2" : "space-y-4"}>
      {/* Top Row: Optional Leading Control + Numeric Stepper Box */}
      <div className="flex items-center gap-2">
        {leadingControl}

        <div className="flex-1 min-w-0 flex items-center gap-1.5">
          <button
            type="button"
            disabled={clampedValue <= 1}
            onClick={() => setClamped(clampedValue - 1)}
            aria-label="Decrease leverage"
            className={`${btnSizeClass} shrink-0 rounded-[4px] bg-[#131520] hover:bg-[#1a1e2e] border border-white/[0.09] text-[#d5d8e2] hover:text-white inline-flex items-center justify-center disabled:opacity-35 transition-colors cursor-pointer active:scale-[0.96]`}
          >
            <Minus className="w-3.5 h-3.5" />
          </button>

          <label
            className={`flex-1 min-w-0 ${boxHeightClass} px-2.5 rounded-[4px] bg-[#06060c] border border-white/[0.1] focus-within:border-white/30 flex items-center justify-center cursor-text transition-colors`}
          >
            <span className="inline-flex items-baseline justify-center font-mono tabular-nums">
              <span className="relative inline-block">
                <span
                  aria-hidden="true"
                  className={`invisible whitespace-pre ${valueTextClass} font-bold leading-none px-[1px]`}
                >
                  {textVal || "1"}
                </span>
                <input
                  type="text"
                  inputMode="numeric"
                  pattern="[0-9]*"
                  value={textVal}
                  onChange={(e) => {
                    const digits = e.target.value.replace(/[^0-9]/g, "").slice(0, 3);
                    setTextVal(digits);
                    const n = Number(digits);
                    if (digits.length > 0 && Number.isFinite(n) && n >= 1) {
                      onChange(Math.min(safeMax, Math.round(n)));
                    }
                  }}
                  onBlur={() => setTextVal(String(clampedValue))}
                  aria-label="Leverage value"
                  className={`absolute inset-0 w-full h-full bg-transparent text-center ${valueTextClass} font-bold text-white leading-none outline-none p-0 m-0`}
                />
              </span>
              <span className={`${unitTextClass} font-semibold text-[#8a8f9e] leading-none select-none`}>
                x
              </span>
            </span>
          </label>

          <button
            type="button"
            disabled={clampedValue >= safeMax}
            onClick={() => setClamped(clampedValue + 1)}
            aria-label="Increase leverage"
            className={`${btnSizeClass} shrink-0 rounded-[4px] bg-[#131520] hover:bg-[#1a1e2e] border border-white/[0.09] text-[#d5d8e2] hover:text-white inline-flex items-center justify-center disabled:opacity-35 transition-colors cursor-pointer active:scale-[0.96]`}
          >
            <Plus className="w-3.5 h-3.5" />
          </button>
        </div>
      </div>

      {/* Precision Vertical Tick-Bar Slider (feathered atmospheric glow + solid white active tick) */}
      <div className={compact ? "space-y-1" : "space-y-2 pt-0.5"}>
        <div
          ref={trackRef}
          role="slider"
          tabIndex={0}
          aria-label="Leverage"
          aria-valuemin={1}
          aria-valuemax={safeMax}
          aria-valuenow={clampedValue}
          onPointerDown={(e) => {
            if (e.button !== 0 && e.pointerType === "mouse") return;
            e.currentTarget.setPointerCapture(e.pointerId);
            draggingRef.current = true;
            setIsDragging(true);
            setClamped(levFromClientX(e.clientX));
          }}
          onPointerMove={(e) => {
            if (!draggingRef.current) return;
            setClamped(levFromClientX(e.clientX));
          }}
          onPointerUp={(e) => {
            if (draggingRef.current) {
              draggingRef.current = false;
              setIsDragging(false);
              try {
                e.currentTarget.releasePointerCapture(e.pointerId);
              } catch {
                // ignore
              }
            }
          }}
          onPointerCancel={() => {
            draggingRef.current = false;
            setIsDragging(false);
          }}
          onKeyDown={(e) => {
            if (e.key === "ArrowRight" || e.key === "ArrowUp") {
              e.preventDefault();
              setClamped(clampedValue + 1);
            } else if (e.key === "ArrowLeft" || e.key === "ArrowDown") {
              e.preventDefault();
              setClamped(clampedValue - 1);
            }
          }}
          className={`relative ${compact ? "h-7" : "h-8"} px-0.5 flex items-center select-none touch-none cursor-ew-resize outline-none`}
        >
          <div className="relative w-full h-full flex items-center justify-between">
            {/* Feathered atmospheric fade along the selected path (dissolves to 0% on left/top/bottom, ends flush behind active tick) */}
            {frontierIdx > 0 && (
              <span
                aria-hidden="true"
                style={{
                  width: `${frontierPct}%`,
                  background:
                    "linear-gradient(90deg, rgba(235, 240, 255, 0) 0%, rgba(236, 241, 255, 0.09) 28%, rgba(242, 246, 255, 0.20) 74%, rgba(250, 252, 255, 0.34) 100%)",
                  maskImage:
                    "linear-gradient(180deg, transparent 0%, rgba(0, 0, 0, 0.52) 26%, black 50%, rgba(0, 0, 0, 0.52) 74%, transparent 100%)",
                  WebkitMaskImage:
                    "linear-gradient(180deg, transparent 0%, rgba(0, 0, 0, 0.52) 26%, black 50%, rgba(0, 0, 0, 0.52) 74%, transparent 100%)",
                }}
                className="pointer-events-none absolute left-0 top-1/2 -translate-y-1/2 h-[24px] z-0"
              />
            )}

            {Array.from({ length: TICK_COUNT }, (_, idx) => {
              const isHalf = idx === 14;
              const isQuarter = idx === 7 || idx === 21;
              const isFrontier = idx === frontierIdx;
              const isFilled = idx <= frontierIdx;
              const isNearLeft = idx === frontierIdx - 1;
              const isRightEcho = idx === frontierIdx + 1;

              const baseHeight = isHalf ? 16 : isQuarter ? 14 : 11;
              const heightPx = isFrontier
                ? 22
                : isNearLeft
                  ? Math.max(baseHeight, 14)
                  : baseHeight;
              const widthPx = isFrontier ? 3 : 2;

              const fillRatio = frontierIdx > 0 ? idx / frontierIdx : 1;
              const litAlpha = 0.28 + Math.pow(fillRatio, 1.55) * 0.64;

              let bgColor: string;
              if (isFrontier) {
                bgColor = "#ffffff";
              } else if (isFilled) {
                bgColor = `rgba(236, 240, 250, ${litAlpha.toFixed(2)})`;
              } else if (isRightEcho) {
                bgColor = isHalf
                  ? "rgba(236, 240, 250, 0.38)"
                  : isQuarter
                    ? "rgba(236, 240, 250, 0.30)"
                    : "rgba(236, 240, 250, 0.22)";
              } else if (isHalf) {
                bgColor = "rgba(255, 255, 255, 0.30)";
              } else if (isQuarter) {
                bgColor = "rgba(255, 255, 255, 0.22)";
              } else {
                bgColor = "rgba(255, 255, 255, 0.13)";
              }

              return (
                <span
                  key={idx}
                  aria-hidden="true"
                  style={{
                    width: `${widthPx}px`,
                    height: `${heightPx}px`,
                    backgroundColor: bgColor,
                    boxShadow: isFrontier ? "0 0 12px rgba(255, 255, 255, 0.42)" : "none",
                    transform: isFrontier && isDragging ? "scaleY(1.08)" : "scaleY(1)",
                  }}
                  className="relative z-10 block rounded-full transition-[background-color,height,width,box-shadow,transform] duration-75"
                />
              );
            })}
          </div>
        </div>

        <div className="flex items-center justify-between font-mono text-[11px] tabular-nums">
          {presets.map((lv) => (
            <button
              key={lv}
              type="button"
              onClick={() => setClamped(lv)}
              className={`px-1.5 py-0.5 rounded-[3px] transition-colors cursor-pointer ${
                clampedValue === lv
                  ? "text-white font-semibold bg-white/[0.08]"
                  : "text-[#6d7184] hover:text-white"
              }`}
            >
              {lv}x
            </button>
          ))}
        </div>
      </div>
    </div>
  );
};

interface LeverageModalProps {
  open: boolean;
  symbol: string;
  currentLeverage: number;
  maxLeverage: number;
  busy?: boolean;
  onClose: () => void;
  onConfirm: (nextLeverage: number) => void;
}

export const LeverageModal: React.FC<LeverageModalProps> = ({
  open,
  symbol,
  currentLeverage,
  maxLeverage,
  busy = false,
  onClose,
  onConfirm,
}) => {
  const safeMax = Math.max(1, Math.round(maxLeverage));
  const [draft, setDraft] = useState<number>(() => Math.min(safeMax, Math.max(1, currentLeverage)));

  useEffect(() => {
    if (!open) return;
    setDraft(Math.min(safeMax, Math.max(1, Math.round(currentLeverage))));
  }, [open, currentLeverage, safeMax]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  if (!open) return null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 backdrop-blur-[2px] p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-[380px] rounded-[6px] bg-[#0b0c13] border border-white/[0.11] shadow-[0_24px_64px_rgba(0,0,0,0.82)] overflow-hidden">
        <div className="flex items-center justify-between px-4 py-3 border-b border-white/[0.07]">
          <div className="flex items-center gap-2">
            <MarketAvatar symbol={symbol} kind="PERP" baseSymbol={symbol} size={20} priority />
            <h3 className="text-[14px] font-semibold text-white">Set Leverage</h3>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close"
            className="w-7 h-7 rounded-[4px] inline-flex items-center justify-center text-[#7e8192] hover:text-white hover:bg-white/[0.06] transition-colors cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-4 space-y-4">
          <LeverageTickControl value={draft} maxLeverage={safeMax} onChange={setDraft} />

          <button
            type="button"
            disabled={busy}
            onClick={() => onConfirm(draft)}
            className="w-full h-10 rounded-[4px] bg-[#f4f5f8] hover:bg-white text-[#06060c] font-mono text-[13px] font-bold transition-[background-color,transform] active:scale-[0.98] disabled:opacity-50 cursor-pointer"
          >
            {busy ? "Updating..." : `Confirm ${draft}x`}
          </button>
        </div>
      </div>
    </div>
  );
};

interface MarginModeModalProps {
  open: boolean;
  symbol: string;
  currentMode: PerpMarginMode;
  busy?: boolean;
  onClose: () => void;
  onConfirm: (mode: PerpMarginMode) => void;
}

export const MarginModeModal: React.FC<MarginModeModalProps> = ({
  open,
  symbol,
  currentMode,
  busy = false,
  onClose,
  onConfirm,
}) => {
  const [draft, setDraft] = useState<PerpMarginMode>(currentMode);

  useEffect(() => {
    if (open) setDraft(currentMode);
  }, [open, currentMode]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  if (!open) return null;

  const options: Array<{ id: PerpMarginMode; title: string; desc: string }> = [
    {
      id: "CROSS",
      title: "Cross",
      desc: "All cross positions share the same account collateral to help prevent liquidation on individual positions.",
    },
    {
      id: "ISOLATED",
      title: "Isolated",
      desc: "Restricts margin strictly to this position. If liquidated, only the margin allocated to this position is at risk.",
    },
  ];

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 backdrop-blur-[2px] p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-[390px] rounded-[6px] bg-[#0b0c13] border border-white/[0.11] shadow-[0_24px_64px_rgba(0,0,0,0.82)] overflow-hidden">
        <div className="flex items-center justify-between px-4 py-3 border-b border-white/[0.07]">
          <div className="flex items-center gap-2">
            <h3 className="text-[14px] font-semibold text-white">Margin Mode</h3>
            <span className="font-mono text-[11px] text-[#7e8192]">{symbol}</span>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close"
            className="w-7 h-7 rounded-[4px] inline-flex items-center justify-center text-[#7e8192] hover:text-white hover:bg-white/[0.06] transition-colors cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-4 space-y-3">
          <div className="space-y-2">
            {options.map((opt) => {
              const selected = draft === opt.id;
              return (
                <button
                  key={opt.id}
                  type="button"
                  onClick={() => setDraft(opt.id)}
                  className={`w-full text-left p-3 rounded-[4px] border transition-colors cursor-pointer ${
                    selected
                      ? "bg-white/[0.06] border-white/35"
                      : "bg-[#06060c] border-white/[0.08] hover:border-white/[0.16]"
                  }`}
                >
                  <div className="flex items-center justify-between">
                    <span className="font-mono text-[13px] font-semibold text-white">{opt.title}</span>
                    <span
                      className={`w-4 h-4 rounded-full border inline-flex items-center justify-center ${
                        selected ? "bg-white border-white text-[#06060c]" : "border-white/25"
                      }`}
                    >
                      {selected && <Check className="w-2.5 h-2.5" strokeWidth={3} />}
                    </span>
                  </div>
                  <p className="mt-1.5 text-[11.5px] text-[#8a8f9e] leading-relaxed">{opt.desc}</p>
                </button>
              );
            })}
          </div>

          <button
            type="button"
            disabled={busy}
            onClick={() => onConfirm(draft)}
            className="w-full h-10 rounded-[4px] bg-[#f4f5f8] hover:bg-white text-[#06060c] font-mono text-[13px] font-bold transition-[background-color,transform] active:scale-[0.98] disabled:opacity-50 cursor-pointer"
          >
            {busy ? "Updating..." : "Confirm"}
          </button>
        </div>
      </div>
    </div>
  );
};

interface AccountModeModalProps {
  open: boolean;
  currentMode: CoreAccountMode;
  busy?: boolean;
  onClose: () => void;
  onConfirm: (mode: CoreAccountMode) => void;
}

export const AccountModeModal: React.FC<AccountModeModalProps> = ({
  open,
  currentMode,
  busy = false,
  onClose,
  onConfirm,
}) => {
  const [draft, setDraft] = useState<CoreAccountMode>(currentMode);

  useEffect(() => {
    if (open) setDraft(currentMode);
  }, [open, currentMode]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  if (!open) return null;

  const options: Array<{ id: CoreAccountMode; title: string; desc: string }> = [
    {
      id: "UNIFIED",
      title: "Unified",
      desc: "Single shared USDC collateral across Perps and Spot. Trade both seamlessly without transferring funds between accounts.",
    },
    {
      id: "STANDARD",
      title: "Standard",
      desc: "Separate Perps margin and Spot balances. Move USDC manually between Perps and Spot whenever needed.",
    },
  ];

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 backdrop-blur-[2px] p-4"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-[390px] rounded-[6px] bg-[#0b0c13] border border-white/[0.11] shadow-[0_24px_64px_rgba(0,0,0,0.82)] overflow-hidden">
        <div className="flex items-center justify-between px-4 py-3 border-b border-white/[0.07]">
          <h3 className="text-[14px] font-semibold text-white">Account Mode</h3>
          <button
            type="button"
            onClick={onClose}
            aria-label="Close"
            className="w-7 h-7 rounded-[4px] inline-flex items-center justify-center text-[#7e8192] hover:text-white hover:bg-white/[0.06] transition-colors cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-4 space-y-3">
          <div className="space-y-2">
            {options.map((opt) => {
              const selected = draft === opt.id;
              return (
                <button
                  key={opt.id}
                  type="button"
                  onClick={() => setDraft(opt.id)}
                  className={`w-full text-left p-3 rounded-[4px] border transition-colors cursor-pointer ${
                    selected
                      ? "bg-white/[0.06] border-white/35"
                      : "bg-[#06060c] border-white/[0.08] hover:border-white/[0.16]"
                  }`}
                >
                  <div className="flex items-center justify-between">
                    <span className="font-mono text-[13px] font-semibold text-white">{opt.title}</span>
                    <span
                      className={`w-4 h-4 rounded-full border inline-flex items-center justify-center ${
                        selected ? "bg-white border-white text-[#06060c]" : "border-white/25"
                      }`}
                    >
                      {selected && <Check className="w-2.5 h-2.5" strokeWidth={3} />}
                    </span>
                  </div>
                  <p className="mt-1.5 text-[11.5px] text-[#8a8f9e] leading-relaxed">{opt.desc}</p>
                </button>
              );
            })}
          </div>

          <button
            type="button"
            disabled={busy}
            onClick={() => onConfirm(draft)}
            className="w-full h-10 rounded-[4px] bg-[#f4f5f8] hover:bg-white text-[#06060c] font-mono text-[13px] font-bold transition-[background-color,transform] active:scale-[0.98] disabled:opacity-50 cursor-pointer"
          >
            {busy ? "Switching..." : "Confirm"}
          </button>
        </div>
      </div>
    </div>
  );
};
