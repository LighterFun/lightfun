import React from "react";

interface LedProgressBarProps {
  pct: number;
  cells?: number;
  accent?: string;
  stretch?: boolean;
  cellHeight?: number;
}

export const LedProgressBar: React.FC<LedProgressBarProps> = React.memo(
  ({ pct, cells = 10, accent = "#45f3ff", stretch = false, cellHeight = 8 }) => {
    const clamped = Math.max(0, Math.min(100, pct));
    const isNearGrad = clamped >= 90 && clamped < 100;
    const rawLit = clamped > 0 ? Math.max(1, Math.round((clamped / 100) * cells)) : 0;
    // Keep at least 1 unlit beacon cell when 90% <= pct < 100% so user sees the final step pulsing
    const lit = isNearGrad ? Math.min(cells - 1, rawLit) : rawLit;

    return (
      <div
        className={stretch ? "flex items-center gap-[3px] flex-1" : "inline-flex items-center gap-[2px]"}
        role="progressbar"
        aria-valuenow={Math.round(clamped)}
        aria-valuemin={0}
        aria-valuemax={100}
      >
        {Array.from({ length: cells }).map((_, i) => {
          const isOn = i < lit;
          const isTip = isOn && i === lit - 1 && clamped >= 5 && clamped < 100;
          const isFinalBeacon = isNearGrad && !isOn;

          let backgroundColor = "rgba(255, 255, 255, 0.085)";
          if (isOn) {
            backgroundColor = isTip ? "#ffffff" : clamped >= 90 ? "#3cffb2" : accent;
          } else if (isFinalBeacon) {
            backgroundColor = "#3cffb2";
          }

          return (
            <span
              key={i}
              className={
                isNearGrad && isOn
                  ? "animate-led-surge"
                  : isFinalBeacon
                    ? "animate-led-beacon"
                    : undefined
              }
              style={{
                width: stretch ? undefined : 4,
                flex: stretch ? 1 : undefined,
                height: cellHeight,
                backgroundColor,
                borderRadius: 1,
                display: "inline-block",
                animationDelay: isNearGrad && isOn ? `${i * 55}ms` : undefined,
              }}
            />
          );
        })}
      </div>
    );
  },
);

LedProgressBar.displayName = "LedProgressBar";
