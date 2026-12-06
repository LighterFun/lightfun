import React, { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { Check, Copy, Download, X } from "lucide-react";

export interface PnLCardModalTarget {
  imageUrl: string;
  filename: string;
  label?: string;
}

/** Crisp compact rounded-square share icon with flush top-right arrow (Hyperliquid-style). */
export const PnLShareIcon: React.FC<{ className?: string }> = ({ className = "w-3.5 h-3.5" }) => (
  <svg
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.55"
    strokeLinecap="round"
    strokeLinejoin="round"
    className={className}
    aria-hidden="true"
  >
    <path d="M7.2 2.75H4.25A1.75 1.75 0 0 0 2.5 4.5v7.25a1.75 1.75 0 0 0 1.75 1.75h7.25a1.75 1.75 0 0 0 1.75-1.75V8.8" />
    <path d="M9.75 2.75h3.5v3.5" />
    <path d="M13.25 2.75 8.1 7.9" />
  </svg>
);

/** Compact LightFun flame SVG silhouette (always muted/subtle mark for LightFun token rows). */
export const LightFunMarkIcon: React.FC<{ className?: string }> = ({ className = "w-2.5 h-3.5" }) => (
  <svg
    viewBox="0 0 170 256"
    fill="currentColor"
    fillRule="evenodd"
    className={className}
    aria-hidden="true"
  >
    <path d="M 0 117.8 L 22.3 147.3 C 29.5 102.4 32.7 52.8 32.7 0 L 79.6 90.9 Q 89.5 71.8 95.5 50 C 112.5 70.2 125.8 95.4 134.3 124.3 Q 144.8 105.8 150.8 84.9 C 160.2 112.4 170 139.8 170 168 C 170 215.8 132 256 85 256 C 38 256 0 215.8 0 168 Z M 40.8 165.8 L 78.5 197.4 C 68.6 210.4 51.4 207.3 40.8 165.8 Z M 136.8 165.8 L 99.1 197.4 C 109 210.4 126.2 207.3 136.8 165.8 Z" />
  </svg>
);

interface PnLPrefetchEntry {
  blob?: Blob;
  promise?: Promise<Blob>;
  ts: number;
}

const PNL_PREFETCH_TTL_MS = 10_000;
const pnlPrefetchCache = new Map<string, PnLPrefetchEntry>();

/**
 * Warms a PNL card PNG in browser RAM (on share-button hover/focus or for active positions)
 * so clicking the share icon displays the rendered 1360x758 card instantaneously (~0ms).
 */
export function prefetchPnLCard(url: string): Promise<Blob> {
  const now = Date.now();
  const existing = pnlPrefetchCache.get(url);
  if (existing) {
    if (existing.blob && now - existing.ts < PNL_PREFETCH_TTL_MS) {
      return Promise.resolve(existing.blob);
    }
    if (existing.promise && now - existing.ts < PNL_PREFETCH_TTL_MS) {
      return existing.promise;
    }
  }

  const entry: PnLPrefetchEntry = { ts: now };
  const promise = fetch(url, { cache: "no-store" })
    .then(async (res) => {
      if (!res.ok) throw new Error("Unable to load PNL card");
      const b = await res.blob();
      entry.blob = b;
      entry.ts = Date.now();
      entry.promise = undefined;
      return b;
    })
    .catch((err) => {
      if (pnlPrefetchCache.get(url) === entry) {
        pnlPrefetchCache.delete(url);
      }
      throw err;
    });

  entry.promise = promise;
  if (pnlPrefetchCache.size > 24) {
    const oldestKey = pnlPrefetchCache.keys().next().value;
    if (oldestKey !== undefined) pnlPrefetchCache.delete(oldestKey);
  }
  pnlPrefetchCache.set(url, entry);
  return promise;
}

interface PnLCardModalProps {
  target: PnLCardModalTarget | null;
  onClose: () => void;
}

/**
 * Clean, frameless centered overlay displaying the canonical LightFun PNL card
 * (rendered server-side at 1360x758, identical to @LightFun_Bot) with Copy & Download.
 */
export const PnLCardModal: React.FC<PnLCardModalProps> = ({ target, onClose }) => {
  const [blob, setBlob] = useState<Blob | null>(null);
  const [objectUrl, setObjectUrl] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!target) {
      setBlob(null);
      setObjectUrl(null);
      setError(null);
      setLoading(false);
      setCopied(false);
      return;
    }

    let cancelled = false;
    let createdUrl: string | null = null;
    setError(null);
    setCopied(false);

    // Check hot hover/active prefetch cache synchronously for 0ms instant paint!
    const cached = pnlPrefetchCache.get(target.imageUrl);
    if (cached?.blob && Date.now() - cached.ts < PNL_PREFETCH_TTL_MS) {
      createdUrl = URL.createObjectURL(cached.blob);
      setBlob(cached.blob);
      setObjectUrl(createdUrl);
      setLoading(false);
    } else {
      setLoading(true);
      setBlob(null);
      setObjectUrl(null);
      prefetchPnLCard(target.imageUrl)
        .then((b) => {
          if (cancelled) return;
          createdUrl = URL.createObjectURL(b);
          setBlob(b);
          setObjectUrl(createdUrl);
          setLoading(false);
        })
        .catch((err) => {
          if (cancelled) return;
          setError(err instanceof Error ? err.message : "Unable to load PNL card");
          setLoading(false);
        });
    }

    return () => {
      cancelled = true;
      if (createdUrl) {
        URL.revokeObjectURL(createdUrl);
      }
    };
  }, [target]);

  useEffect(() => {
    if (!target) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [target, onClose]);

  if (!target) return null;

  const handleCopy = async () => {
    if (!blob) return;
    try {
      if (typeof ClipboardItem !== "undefined" && navigator.clipboard?.write) {
        await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1800);
      } else {
        handleDownload();
      }
    } catch {
      handleDownload();
    }
  };

  const handleDownload = () => {
    if (!objectUrl) return;
    const a = document.createElement("a");
    a.href = objectUrl;
    a.download = target.filename || "lightfun-pnl.png";
    document.body.appendChild(a);
    a.click();
    a.remove();
  };

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={target.label ? `${target.label} PNL Card` : "PNL Card"}
      onClick={onClose}
      className="pnl-backdrop-in fixed inset-0 z-[9999] bg-black/80 backdrop-blur-[4px] flex items-center justify-center p-4 sm:p-6"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="pnl-card-pop w-[min(calc(100vw-2rem),700px)] flex flex-col items-center gap-3.5"
      >
        {/* Card + Seamless Top-Right Close Tab ("ярлычок") */}
        <div className="relative w-full pt-[28px]">
          <button
            type="button"
            onClick={onClose}
            aria-label="Close PNL Card"
            className="absolute top-0 right-4 z-20 h-[29px] w-[40px] rounded-t-[8px] rounded-b-none bg-[#06090e] border border-b-0 border-white/[0.11] text-white/60 hover:text-white flex items-center justify-center transition-colors cursor-pointer"
          >
            <X className="w-3.5 h-3.5" />
          </button>

          {/* Frameless PNL Card Image (1px border seamlessly joins the close tab with zero horizontal seam) */}
          <div className="relative z-10 w-full aspect-[1360/758] rounded-[10px] overflow-hidden bg-[#06090e] border border-white/[0.11] shadow-[0_32px_90px_rgba(0,0,0,0.88)]">
            {loading && (
              <div className="absolute inset-0 flex items-center justify-center bg-[#06090e]">
                <div className="w-6 h-6 rounded-full border-2 border-white/15 border-t-[#45f3ff] animate-spin" />
              </div>
            )}

            {error && !loading && (
              <div className="absolute inset-0 flex items-center justify-center text-[13px] font-mono text-[#ff6678] px-6 text-center">
                {error}
              </div>
            )}

            {objectUrl && (
              <img
                src={objectUrl}
                alt={target.label ? `${target.label} PNL` : "LightFun PNL Card"}
                draggable={false}
                className="w-full h-full object-cover block select-none"
              />
            )}
          </div>
        </div>

        {/* Minimal Floating Copy / Download Controls (no outer container box) */}
        {objectUrl && (
          <div className="flex items-center justify-center gap-2.5">
            <button
              type="button"
              onClick={() => void handleCopy()}
              className="h-9 px-4 rounded-[6px] bg-white/[0.08] hover:bg-white/[0.14] text-white ring-1 ring-white/[0.12] font-mono text-[12px] font-medium inline-flex items-center gap-1.5 transition-colors active:scale-[0.97] cursor-pointer"
            >
              {copied ? (
                <>
                  <Check className="w-3.5 h-3.5 text-[#3cffb2]" />
                  <span className="text-[#3cffb2]">Copied</span>
                </>
              ) : (
                <>
                  <Copy className="w-3.5 h-3.5 text-[#a9aec0]" />
                  <span>Copy</span>
                </>
              )}
            </button>
            <button
              type="button"
              onClick={handleDownload}
              className="h-9 px-4 rounded-[6px] bg-white/[0.08] hover:bg-white/[0.14] text-white ring-1 ring-white/[0.12] font-mono text-[12px] font-medium inline-flex items-center gap-1.5 transition-colors active:scale-[0.97] cursor-pointer"
            >
              <Download className="w-3.5 h-3.5 text-[#a9aec0]" />
              <span>Download</span>
            </button>
          </div>
        )}
      </div>
    </div>,
    document.body,
  );
};
