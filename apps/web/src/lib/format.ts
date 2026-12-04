export function fmtUsd(n: number, compact = false): string {
  if (!Number.isFinite(n)) return "$0.00";
  const abs = Math.abs(n);
  if (abs === 0) return "$0.00";
  const sign = n < 0 ? "-" : "";
  if (compact) {
    if (abs >= 1_000_000_000) return `${sign}$${(abs / 1_000_000_000).toFixed(2)}B`;
    if (abs >= 1_000_000) return `${sign}$${(abs / 1_000_000).toFixed(2)}M`;
    if (abs >= 1_000) return `${sign}$${(abs / 1_000).toFixed(2)}K`;
  }
  if (abs < 0.0001) return `${sign}$${abs.toExponential(2)}`;
  if (abs < 0.01) return `${sign}$${abs.toFixed(6)}`;
  if (abs < 1) return `${sign}$${abs.toFixed(4)}`;
  return `${sign}$${abs.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

const SUBSCRIPT_DIGITS: Record<string, string> = {
  "0": "₀",
  "1": "₁",
  "2": "₂",
  "3": "₃",
  "4": "₄",
  "5": "₅",
  "6": "₆",
  "7": "₇",
  "8": "₈",
  "9": "₉",
};

function toSubscriptDigits(count: number): string {
  return String(count)
    .split("")
    .map((d) => SUBSCRIPT_DIGITS[d] ?? d)
    .join("");
}

/**
 * Formats USD prices with compact subscript zero count for small values
 * (e.g. $0.0012 -> $0.0₂1200, $0.0009003 -> $0.0₃9003, $0.00001025 -> $0.0₄1025).
 */
export function fmtSubscriptPrice(n: number, significantDigits = 4): string {
  if (!Number.isFinite(n) || n === 0) return "$0";
  const sign = n < 0 ? "-" : "";
  const abs = Math.abs(n);

  if (abs < 0.01) {
    const sigCount = Math.max(1, Math.min(8, Math.trunc(significantDigits)));
    const exp = abs.toExponential(sigCount - 1);
    const [mantissa = "", expText = "0"] = exp.split("e");
    const exponent = Number.parseInt(expText, 10);
    const leadingZeros =
      Number.isFinite(exponent) && exponent < 0 ? Math.max(0, -exponent - 1) : 0;
    const sig = mantissa.replace(".", "").slice(0, sigCount).padEnd(sigCount, "0");
    if (leadingZeros >= 2 && sig) {
      return `${sign}$0.0${toSubscriptDigits(leadingZeros)}${sig}`;
    }
  }

  if (abs < 1) return `${sign}$${abs.toFixed(4)}`;
  return fmtUsd(n);
}

/**
 * Formats a live market price with a SINGLE leading "$" (never "$$").
 * Adapts decimals smoothly for large assets ($60,520.2), mid-caps ($2.9113),
 * and micro-cap prices ($0.0₃9003).
 */
export function fmtMarketPrice(n: number, priceDecimals?: number): string {
  if (!Number.isFinite(n) || n <= 0) return "—";
  const abs = Math.abs(n);
  if (abs < 0.01) {
    return fmtSubscriptPrice(n, 4);
  }
  if (abs < 1) {
    const dec = Math.min(6, Math.max(4, priceDecimals ?? 4));
    return `$${abs.toFixed(dec)}`;
  }
  if (abs < 100) {
    const dec = Math.min(4, Math.max(2, priceDecimals ?? 2));
    return `$${abs.toLocaleString("en-US", {
      minimumFractionDigits: dec,
      maximumFractionDigits: dec,
    })}`;
  }
  if (abs < 10_000) {
    const dec = Math.min(2, Math.max(2, priceDecimals ?? 2));
    return `$${abs.toLocaleString("en-US", {
      minimumFractionDigits: dec,
      maximumFractionDigits: dec,
    })}`;
  }
  const dec = priceDecimals !== undefined ? Math.min(2, Math.max(0, priceDecimals)) : 1;
  return `$${abs.toLocaleString("en-US", {
    minimumFractionDigits: dec,
    maximumFractionDigits: dec,
  })}`;
}

/**
 * Formats a bare numeric price (no "$") for Order Book / Trades tables where
 * the column header already denotes USDC.
 */
export function fmtBookPrice(n: number, priceDecimals?: number): string {
  const formatted = fmtMarketPrice(n, priceDecimals);
  return formatted.startsWith("$") ? formatted.slice(1) : formatted;
}

/**
 * Formats Lighter 1-hour funding rate percentage (e.g. 0.0012 -> "+0.0012%").
 */
export function fmtFundingPct(raw?: number | null): string {
  if (typeof raw !== "number" || !Number.isFinite(raw)) return "—";
  if (raw === 0) return "0.0000%";
  const sign = raw > 0 ? "+" : "";
  return `${sign}${raw.toFixed(4)}%`;
}

export function fmtUsdcInt(n: number): string {
  if (!Number.isFinite(n)) return "$0";
  const sign = n < 0 ? "-" : "";
  const whole = Math.trunc(Math.abs(n));
  return `${sign}$${whole.toLocaleString("en-US")}`;
}

/**
 * Panel USD formatter: truncates to whole integer dollars once |n| >= 1,000
 * (e.g. 13308.9 -> "$13,308"), keeping 2 decimals below $1,000.
 */
export function fmtPanelUsd(n: number): string {
  if (!Number.isFinite(n)) return "$0";
  const abs = Math.abs(n);
  if (abs === 0) return "$0";
  const sign = n < 0 ? "-" : "";
  if (abs >= 1_000) {
    return `${sign}$${Math.trunc(abs).toLocaleString("en-US")}`;
  }
  if (abs < 0.01) return `${sign}$${abs.toFixed(4)}`;
  return `${sign}$${abs.toLocaleString("en-US", {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function fmtPctInt(n: number): string {
  if (!Number.isFinite(n)) return "0%";
  const whole = Math.trunc(n);
  if (whole === 0) return "0%";
  const sign = whole > 0 ? "+" : "";
  return `${sign}${whole.toLocaleString("en-US")}%`;
}

export function fmtSignedUsdcInt(n: number): string {
  if (!Number.isFinite(n)) return "$0";
  const whole = Math.round(n);
  if (whole === 0) return "$0";
  const sign = whole > 0 ? "+" : "-";
  return `${sign}$${Math.abs(whole).toLocaleString("en-US")}`;
}

export function fmtTradeValue(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "$0.00";
  if (n >= 1_000_000) return `$${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 10_000) return `$${(n / 1_000).toFixed(1)}K`;
  if (n >= 1_000) return `$${(n / 1_000).toFixed(2)}K`;
  if (n >= 0.01) {
    return `$${n.toLocaleString("en-US", {
      minimumFractionDigits: 2,
      maximumFractionDigits: 2,
    })}`;
  }
  return `$${n.toFixed(4)}`;
}

export function fmtNum(n: number, maxDec = 2): string {
  if (!Number.isFinite(n)) return "0";
  const abs = Math.abs(n);
  if (abs >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (abs >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (abs >= 1_000) return `${(n / 1_000).toFixed(2)}K`;
  return n.toLocaleString("en-US", { maximumFractionDigits: maxDec });
}

export function fmtPct(n: number): string {
  if (!Number.isFinite(n)) return "0.00%";
  const sign = n > 0 ? "+" : "";
  return `${sign}${n.toFixed(2)}%`;
}

export function fmtChange24h(pct: number): string {
  if (!Number.isFinite(pct)) return "0%";
  const abs = Math.abs(pct);
  const rounded = abs >= 1000 ? Math.round(pct) : Math.round(pct * 10) / 10;
  if (rounded === 0) return "0%";
  const sign = rounded > 0 ? "+" : "-";
  const absRounded = Math.abs(rounded);
  const absStr = absRounded.toLocaleString("en-US", {
    minimumFractionDigits: 0,
    maximumFractionDigits: absRounded >= 1000 ? 0 : 1,
  });
  return `${sign}${absStr}%`;
}

export function shortAddr(addr: string): string {
  if (!addr || addr.length < 10) return addr;
  return `${addr.slice(0, 6)}...${addr.slice(-4)}`;
}

export function shortTraderAddr(addr: string): string {
  const trimmed = (addr || "").trim();
  if (!trimmed) return "—";
  const clean = trimmed.replace(/^0x/i, "");
  if (clean.length <= 5) return `0x${clean}`;
  return `0x...${clean.slice(-5)}`;
}

export function shortTxHash(txHash?: string | null): string {
  const clean = (txHash || "").trim().replace(/^0x/i, "");
  if (!clean) return "—";
  if (clean.length <= 12) return clean;
  return `${clean.slice(0, 6)}…${clean.slice(-4)}`;
}

export function lighterExplorerTxUrl(
  txHash?: string | null,
  explorerUrl?: string | null,
): string | null {
  const explicit = (explorerUrl || "").trim();
  if (/^https?:\/\//i.test(explicit)) {
    return explicit;
  }
  const clean = (txHash || "").trim().replace(/^0x/i, "");
  if (!clean) return null;
  return `https://app.lighter.xyz/explorer/logs/${encodeURIComponent(clean)}`;
}

export function fmtAgo(ts: number): string {
  const diff = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diff < 60) return `${diff}s`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h`;
  return `${Math.floor(diff / 86400)}d`;
}

export function fmtCountdown(endsAt: number, nowMs: number): string {
  const rem = Math.max(0, Math.floor((endsAt - nowMs) / 1000));
  const h = Math.floor(rem / 3600);
  const m = Math.floor((rem % 3600) / 60);
  const s = rem % 60;
  return `${String(h).padStart(2, "0")}:${String(m).padStart(2, "0")}:${String(s).padStart(2, "0")}`;
}
