import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Check, Minus, Plus, X } from "lucide-react";
import { MarketAvatar } from "./MarketAvatar";

export type PerpMarginMode = "CROSS" | "ISOLATED";
export type CoreAccountMode = "UNIFIED" | "STANDARD";

const TICK_COUNT = 29;
const LAST_IDX = TICK_COUNT - 1;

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
  const [textVal, setTextVal] = useState<string>(() => String(Math.min(safeMax, Math.max(1, currentLeverage))));
  const [isDragging, setIsDragging] = useState(false);
  const trackRef = useRef<HTMLDivElement | null>(null);
  const draggingRef = useRef(false);

  useEffect(() => {
    if (!open) return;
    const clamped = Math.min(safeMax, Math.max(1, Math.round(currentLeverage)));
    setDraft(clamped);
    setTextVal(String(clamped));
  }, [open, currentLeverage, safeMax]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);

  const setClamped = useCallback(
    (next: number) => {
      const c = Math.min(safeMax, Math.max(1, Math.round(next)));
      setDraft(c);
      setTextVal(String(c));
    },
    [safeMax],
  );

  const levFromClientX = useCallback(
    (clientX: number) => {
      const el = trackRef.current;
      if (!el || safeMax <= 1) return 1;
      const rect = el.getBoundingClientRect();
      const ratio = Math.max(0, Math.min(1, (clientX - rect.left) / Math.max(1, rect.width)));
      return Math.min(safeMax, Math.max(1, Math.round(1 + ratio * (safeMax - 1))));
    },
    [safeMax],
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
    // Snap friendly numbers when max is standard (e.g. 5, 10, 20, 25, 50)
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

  if (!open) return null;

  const pct = safeMax > 1 ? ((draft - 1) / (safeMax - 1)) * 100 : 100;
  const frontierIdx = Math.min(LAST_IDX, Math.round((pct / 100) * LAST_IDX));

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
          {/* Numeric Stepper Box */}
          <div className="flex items-center gap-2">
            <button
              type="button"
              disabled={draft <= 1}
              onClick={() => setClamped(draft - 1)}
              aria-label="Decrease leverage"
              className="w-10 h-10 rounded-[4px] bg-[#131520] hover:bg-[#1a1e2e] border border-white/[0.09] text-[#d5d8e2] hover:text-white inline-flex items-center justify-center disabled:opacity-35 transition-colors cursor-pointer active:scale-[0.96]"
            >
              <Minus className="w-3.5 h-3.5" />
            </button>

            <div className="flex-1 h-10 px-3 rounded-[4px] bg-[#06060c] border border-white/[0.1] focus-within:border-white/30 flex items-center justify-center gap-0.5 transition-colors">
              <input
                type="number"
                min={1}
                max={safeMax}
                step={1}
                value={textVal}
                onChange={(e) => {
                  const v = e.target.value;
                  setTextVal(v);
                  const n = Number(v);
                  if (Number.isFinite(n) && n >= 1) {
                    setDraft(Math.min(safeMax, Math.round(n)));
                  }
                }}
                onBlur={() => setTextVal(String(draft))}
                className="w-16 bg-transparent text-center font-mono text-[17px] font-bold text-white outline-none tabular-nums [appearance:textfield] [&::-webkit-outer-spin-button]:appearance-none [&::-webkit-inner-spin-button]:appearance-none"
              />
              <span className="font-mono text-[14px] font-semibold text-[#7e8192]">x</span>
            </div>

            <button
              type="button"
              disabled={draft >= safeMax}
              onClick={() => setClamped(draft + 1)}
              aria-label="Increase leverage"
              className="w-10 h-10 rounded-[4px] bg-[#131520] hover:bg-[#1a1e2e] border border-white/[0.09] text-[#d5d8e2] hover:text-white inline-flex items-center justify-center disabled:opacity-35 transition-colors cursor-pointer active:scale-[0.96]"
            >
              <Plus className="w-3.5 h-3.5" />
            </button>
          </div>

          {/* Borderless Monochrome Vertical Tick Scrubber */}
          <div className="space-y-2">
            <div
              ref={trackRef}
              role="slider"
              tabIndex={0}
              aria-label="Leverage"
              aria-valuemin={1}
              aria-valuemax={safeMax}
              aria-valuenow={draft}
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
              className="h-8 px-0.5 flex items-center justify-between select-none touch-none cursor-ew-resize outline-none"
            >
              {Array.from({ length: TICK_COUNT }, (_, idx) => {
                const tickPct = (idx / LAST_IDX) * 100;
                const isHalf = idx === 14;
                const isQuarter = idx === 7 || idx === 21;
                const isFilled = tickPct <= pct + 0.35;
                const isFrontier = idx === frontierIdx;
                const heightPx = isHalf ? 18 : isQuarter ? 15 : 12;
                const fillRatio = frontierIdx > 0 ? Math.min(1, idx / frontierIdx) : 1;
                const litAlpha = isFrontier ? 0.98 : 0.7 + fillRatio * 0.24;

                const bgColor = isFilled
                  ? `rgba(240, 243, 250, ${litAlpha.toFixed(2)})`
                  : isHalf
                    ? "rgba(255, 255, 255, 0.36)"
                    : isQuarter
                      ? "rgba(255, 255, 255, 0.27)"
                      : "rgba(255, 255, 255, 0.14)";

                return (
                  <span
                    key={idx}
                    aria-hidden="true"
                    style={{
                      width: "2px",
                      height: `${heightPx}px`,
                      backgroundColor: bgColor,
                      transform: isFrontier && isDragging ? "scaleY(1.12)" : "scaleY(1)",
                    }}
                    className="block rounded-full transition-[background-color,transform] duration-75"
                  />
                );
              })}
            </div>

            <div className="flex items-center justify-between font-mono text-[11px] tabular-nums">
              {presets.map((lv) => (
                <button
                  key={lv}
                  type="button"
                  onClick={() => setClamped(lv)}
                  className={`px-1.5 py-0.5 rounded-[3px] transition-colors cursor-pointer ${
                    draft === lv
                      ? "text-white font-semibold bg-white/[0.08]"
                      : "text-[#6d7184] hover:text-white"
                  }`}
                >
                  {lv}x
                </button>
              ))}
            </div>
          </div>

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
