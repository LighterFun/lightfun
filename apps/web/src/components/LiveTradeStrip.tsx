import React from "react";

export interface TapeEntry {
  id: string;
  launchId?: string;
  side: "BUY" | "SELL" | "CLAIM" | "LAUNCH";
  symbol: string;
  amountLabel: string;
  actor: string;
  ts: number;
  fresh?: boolean;
}

interface LiveTradeStripProps {
  entries: TapeEntry[];
  onSelectToken?: (launchId: string) => void;
}

function fmtTailAddr(addr: string): string {
  if (!addr) return "0x...0000";
  const clean = addr.trim();
  const tail = clean.length >= 4 ? clean.slice(-4) : clean;
  return `0x...${tail}`;
}

export const LiveTradeStrip: React.FC<LiveTradeStripProps> = ({ entries, onSelectToken }) => {
  if (entries.length === 0) return null;

  return (
    <div className="w-full h-10 border-b border-white/[0.07] bg-[#090a10] flex items-center divide-x divide-white/[0.08] overflow-hidden">
      {entries.slice(0, 12).map((ev) => {
        const amountColor =
          ev.side === "SELL"
            ? "text-[#ff6678]"
            : ev.side === "BUY"
              ? "text-[#3cffb2]"
              : "text-[#45f3ff]";
        const clickable = Boolean(ev.launchId && onSelectToken);

        return (
          <button
            key={ev.id}
            type="button"
            disabled={!clickable}
            onClick={() => {
              if (ev.launchId && onSelectToken) onSelectToken(ev.launchId);
            }}
            className={`shrink-0 h-full px-4 hover:bg-white/[0.04] font-mono text-[13px] tabular-nums inline-flex items-center gap-2 transition-colors ${
              clickable ? "cursor-pointer" : "cursor-default"
            } ${ev.fresh ? "animate-tape-in" : ""}`}
          >
            <span className="text-white font-semibold">{ev.symbol}</span>
            <span className={`font-medium ${amountColor}`}>{ev.amountLabel}</span>
            <span className="text-[#6d7184]">{fmtTailAddr(ev.actor)}</span>
          </button>
        );
      })}
    </div>
  );
};
