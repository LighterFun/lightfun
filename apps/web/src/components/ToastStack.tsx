import React, { useEffect, useState } from "react";
import { AlertCircle, Check } from "lucide-react";

export type ToastKind = "buy" | "sell" | "ok" | "err";

export interface ToastItem {
  id: string;
  kind: ToastKind;
  text: string;
  durationMs: number;
  exiting?: boolean;
}

interface ToastStackProps {
  items: ToastItem[];
  onDismiss: (id: string) => void;
}

const TONE_STYLES: Record<
  ToastKind,
  {
    card: string;
    badge: string;
    bar: string;
  }
> = {
  buy: {
    card: "bg-[#0a1412]/95 border-[#3cffb2]/35 text-[#f4f5f8]",
    badge: "bg-[#3cffb2]/15 text-[#3cffb2]",
    bar: "bg-[#3cffb2]/70",
  },
  sell: {
    card: "bg-[#170b10]/95 border-[#ff335c]/40 text-[#f4f5f8]",
    badge: "bg-[#ff335c]/16 text-[#ff5c7c]",
    bar: "bg-[#ff335c]/75",
  },
  ok: {
    card: "bg-[#0b111a]/95 border-[#45f3ff]/38 text-[#f4f5f8]",
    badge: "bg-[#45f3ff]/15 text-[#45f3ff]",
    bar: "bg-[#45f3ff]/70",
  },
  err: {
    card: "bg-[#1a0a10]/95 border-[#ff335c]/50 text-[#ffd5de]",
    badge: "bg-[#ff335c]/20 text-[#ff5c7c]",
    bar: "bg-[#ff335c]/80",
  },
};

const ToastRow: React.FC<{
  item: ToastItem;
  isFirst: boolean;
  onDismiss: (id: string) => void;
}> = ({ item, isFirst, onDismiss }) => {
  const [entered, setEntered] = useState(false);

  useEffect(() => {
    let raf2 = 0;
    const raf1 = requestAnimationFrame(() => {
      raf2 = requestAnimationFrame(() => setEntered(true));
    });
    return () => {
      cancelAnimationFrame(raf1);
      cancelAnimationFrame(raf2);
    };
  }, []);

  const expanded = entered && !item.exiting;
  const tone = TONE_STYLES[item.kind];

  return (
    <div
      className="toast-slot"
      data-expanded={expanded ? "true" : "false"}
      data-first={isFirst ? "true" : "false"}
    >
      <div className="overflow-hidden">
        <button
          type="button"
          role="status"
          onClick={() => onDismiss(item.id)}
          title="Click to dismiss"
          className={`toast-card pointer-events-auto relative overflow-hidden flex items-center gap-2.5 min-w-[230px] max-w-[380px] px-3 py-2 rounded-[4px] border backdrop-blur-md shadow-[0_12px_28px_-10px_rgba(0,0,0,0.88)] font-mono text-[12px] font-medium tabular-nums text-left cursor-pointer ${tone.card}`}
          data-state={item.exiting ? "exiting" : entered ? "entered" : "entering"}
        >
          <span
            className={`w-[18px] h-[18px] rounded-[3px] flex items-center justify-center shrink-0 ${tone.badge}`}
            aria-hidden="true"
          >
            {item.kind === "err" ? (
              <AlertCircle className="w-3 h-3" strokeWidth={2.3} />
            ) : (
              <Check className="w-3 h-3" strokeWidth={2.6} />
            )}
          </span>

          <span className="leading-snug truncate">{item.text}</span>

          <span
            aria-hidden="true"
            className={`toast-progress absolute inset-x-0 bottom-0 h-[1.5px] origin-left ${tone.bar}`}
            style={{ animationDuration: `${item.durationMs}ms` }}
          />
        </button>
      </div>
    </div>
  );
};

export const ToastStack: React.FC<ToastStackProps> = ({ items, onDismiss }) => {
  if (items.length === 0) return null;

  return (
    <div
      aria-live="polite"
      className="fixed bottom-9 right-3.5 z-[10010] flex flex-col items-end pointer-events-none"
    >
      {items.map((item, idx) => (
        <ToastRow key={item.id} item={item} isFirst={idx === 0} onDismiss={onDismiss} />
      ))}
    </div>
  );
};
