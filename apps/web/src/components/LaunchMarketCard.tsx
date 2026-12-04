import React, { useRef, useState } from "react";
import type { LaunchMode } from "@lighter-pad/shared";
import { Check, ImagePlus, X, Zap } from "lucide-react";
import type { LaunchListItem } from "../lib/api";
import { fmtAgo, fmtChange24h, fmtUsd } from "../lib/format";
import { LedProgressBar } from "./LedProgressBar";
import { PixelEmblem } from "./PixelEmblem";

function processUploadedAvatar(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    if (!file.type.startsWith("image/")) {
      reject(new Error("Please choose an image file"));
      return;
    }
    if (file.type === "image/gif" && file.size <= 512 * 1024) {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result || ""));
      reader.onerror = () => reject(new Error("Failed to read image"));
      reader.readAsDataURL(file);
      return;
    }

    const objUrl = URL.createObjectURL(file);
    const img = new Image();
    img.onload = () => {
      try {
        const outSize = 256;
        const canvas = document.createElement("canvas");
        canvas.width = outSize;
        canvas.height = outSize;
        const ctx = canvas.getContext("2d");
        if (!ctx) {
          URL.revokeObjectURL(objUrl);
          reject(new Error("Canvas unavailable"));
          return;
        }
        ctx.imageSmoothingEnabled = true;
        ctx.imageSmoothingQuality = "high";
        const minSide = Math.min(img.naturalWidth, img.naturalHeight);
        const sx = (img.naturalWidth - minSide) / 2;
        const sy = (img.naturalHeight - minSide) / 2;
        ctx.drawImage(img, sx, sy, minSide, minSide, 0, 0, outSize, outSize);
        URL.revokeObjectURL(objUrl);
        let dataUrl = canvas.toDataURL("image/webp", 0.92);
        if (!dataUrl.startsWith("data:image/webp")) {
          dataUrl = canvas.toDataURL("image/png");
        }
        resolve(dataUrl);
      } catch (err) {
        URL.revokeObjectURL(objUrl);
        reject(err);
      }
    };
    img.onerror = () => {
      URL.revokeObjectURL(objUrl);
      reject(new Error("Invalid image file"));
    };
    img.src = objUrl;
  });
}

export interface RowFlashState {
  id: string;
  side: "BUY" | "SELL" | "CYAN";
  nonce: number;
}

export function fmtQuickBuyAmount(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "$0";
  if (n >= 1_000_000) {
    const m = n / 1_000_000;
    return `$${Number.isInteger(m) ? m : Number(m.toFixed(1))}M`;
  }
  if (n >= 1_000) {
    const k = n / 1_000;
    return `$${Number.isInteger(k) ? k : Number(k.toFixed(1))}K`;
  }
  return `$${Number.isInteger(n) ? n : Number(n.toFixed(2))}`;
}

export function getModeStyle(mode: LaunchMode): {
  short: string;
  color: string;
  pillClass: string;
} {
  if (mode === "EVM_PERP_BACKED") {
    return {
      short: "PERP",
      color: "#3cffb2",
      pillClass: "text-[#3cffb2] bg-[#3cffb2]/10 border-[#3cffb2]/25",
    };
  }
  return {
    short: "YIELD",
    color: "#45f3ff",
    pillClass: "text-[#45f3ff] bg-[#45f3ff]/10 border-[#45f3ff]/25",
  };
}

export function getSimpleInfoLabel(item: LaunchListItem): string {
  if (item.perpBacking) {
    return `${item.perpBacking.direction} ${item.perpBacking.leverage}x ${item.perpBacking.symbol}`;
  }
  if (item.spotRewards) {
    return `${item.spotRewards.rewardSymbol} REWARDS`;
  }
  return "LIGHTER";
}

export function getSimpleInfoToneClass(item: LaunchListItem): string {
  if (item.perpBacking) {
    return item.perpBacking.direction === "SHORT" ? "text-[#de8f9e]" : "text-[#92d7b9]";
  }
  if (item.spotRewards) {
    return "bg-gradient-to-b from-[#f3f6fb] via-[#c6cddb] to-[#8f98aa] bg-clip-text text-transparent";
  }
  return "text-[#d5d8e2]";
}

function flashClassForSide(side: RowFlashState["side"]): string {
  if (side === "BUY") return "animate-flash-buy";
  if (side === "SELL") return "animate-flash-sell";
  return "animate-flash-cyan";
}

export interface LaunchMarketCardProps {
  item: LaunchListItem;
  changePct: number;
  presetLabel?: string;
  isBusy?: boolean;
  isConfirmed?: boolean;
  flashRow?: RowFlashState | null;
  preview?: boolean;
  ageLabel?: string;
  onSelect?: (id: string) => void;
  onQuickBuy?: (item: LaunchListItem) => void;
  onAvatarUpload?: (dataUrl: string) => void;
  onAvatarRemove?: () => void;
}

export const LaunchMarketCard: React.FC<LaunchMarketCardProps> = ({
  item,
  changePct,
  presetLabel = "",
  isBusy = false,
  isConfirmed = false,
  flashRow = null,
  preview = false,
  ageLabel,
  onSelect,
  onQuickBuy,
  onAvatarUpload,
  onAvatarRemove,
}) => {
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [isDraggingAvatar, setIsDraggingAvatar] = useState(false);

  const handleAvatarFile = async (file: File | undefined | null) => {
    if (!file || !onAvatarUpload) return;
    try {
      const dataUrl = await processUploadedAvatar(file);
      if (dataUrl) onAvatarUpload(dataUrl);
    } catch {
      // ignore invalid non-image drops
    }
  };
  const style = getModeStyle(item.mode);
  const infoLabel = getSimpleInfoLabel(item);
  const up = changePct >= 0;
  const gradPct = Math.min(
    100,
    (item.realUsdcReserve / Math.max(1, item.graduationTargetUsdc)) * 100,
  );
  const isGraduated = gradPct >= 100 || item.graduated;
  const nearGrad = !isGraduated && gradPct >= 90;
  const isFlashing = !preview && flashRow?.id === item.id;

  return (
    <div
      onClick={!preview && onSelect ? () => onSelect(item.id) : undefined}
      className={`relative flex flex-col justify-between gap-3.5 p-4 rounded-[4px] border bg-[#090a10] transition-[background-color,border-color] duration-150 ${
        preview ? "select-none" : "hover:bg-[#0d0f17] cursor-pointer"
      } ${
        isConfirmed
          ? "border-[#3cffb2]/55"
          : nearGrad
            ? "animate-grad-card border-[#3cffb2]/35"
            : preview
              ? "border-white/[0.1]"
              : "border-white/[0.08] hover:border-white/[0.16]"
      }`}
    >
      {/* Non-remounting flash overlay so card & Quick Buy button NEVER flicker or disappear */}
      {isFlashing && flashRow && (
        <div
          key={flashRow.nonce}
          aria-hidden="true"
          className={`pointer-events-none absolute inset-0 rounded-[4px] ${flashClassForSide(flashRow.side)}`}
        />
      )}

      {/* Top Section: Big Avatar on left + Info & Top-Right Market Cap / 24h Change */}
      <div className="flex items-stretch gap-3.5">
        {preview ? (
          <div className="relative shrink-0">
            <input
              ref={fileInputRef}
              type="file"
              accept="image/png,image/jpeg,image/webp,image/gif"
              className="hidden"
              onChange={(e) => {
                const file = e.target.files?.[0];
                void handleAvatarFile(file);
              }}
            />

            {item.imageUrl ? (
              <div
                role="button"
                tabIndex={0}
                onClick={() => fileInputRef.current?.click()}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    fileInputRef.current?.click();
                  }
                }}
                onDragOver={(e) => {
                  e.preventDefault();
                  setIsDraggingAvatar(true);
                }}
                onDragLeave={() => setIsDraggingAvatar(false)}
                onDrop={(e) => {
                  e.preventDefault();
                  setIsDraggingAvatar(false);
                  void handleAvatarFile(e.dataTransfer.files?.[0]);
                }}
                aria-label="Change token avatar"
                className={`group relative w-[84px] h-[84px] rounded-[4px] bg-transparent overflow-hidden cursor-pointer ${
                  isDraggingAvatar ? "ring-1 ring-[#45f3ff]" : ""
                }`}
              >
                <img
                  src={item.imageUrl}
                  alt={item.symbol}
                  className="w-full h-full object-cover"
                />
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    if (fileInputRef.current) fileInputRef.current.value = "";
                    onAvatarRemove?.();
                  }}
                  aria-label="Remove avatar"
                  title="Remove avatar"
                  className="absolute top-0 right-0 z-10 w-6 h-6 rounded-bl-[7px] bg-[#090a10]/90 hover:bg-[#ff335c] text-white/90 hover:text-white border-b border-l border-white/[0.16] flex items-center justify-center opacity-0 group-hover:opacity-100 focus-visible:opacity-100 transition-[opacity,background-color,color] duration-150 cursor-pointer"
                >
                  <X className="w-3.5 h-3.5" strokeWidth={2.25} />
                </button>
              </div>
            ) : (
              <button
                type="button"
                onClick={() => fileInputRef.current?.click()}
                onDragOver={(e) => {
                  e.preventDefault();
                  setIsDraggingAvatar(true);
                }}
                onDragLeave={() => setIsDraggingAvatar(false)}
                onDrop={(e) => {
                  e.preventDefault();
                  setIsDraggingAvatar(false);
                  void handleAvatarFile(e.dataTransfer.files?.[0]);
                }}
                aria-label="Upload token avatar"
                className={`w-[84px] h-[84px] rounded-[4px] border border-dashed bg-[#0d1018] hover:bg-white/[0.045] flex flex-col items-center justify-center gap-1.5 text-[#7e8192] hover:text-white transition-[background-color,border-color,color,transform] active:scale-[0.96] cursor-pointer ${
                  isDraggingAvatar
                    ? "border-[#45f3ff] text-white bg-[#45f3ff]/10"
                    : "border-white/[0.2] hover:border-white/[0.45]"
                }`}
              >
                <ImagePlus className="w-6 h-6 shrink-0" strokeWidth={1.75} />
                <span className="font-mono text-[9.5px] uppercase tracking-[0.08em]">Avatar</span>
              </button>
            )}
          </div>
        ) : (
          <PixelEmblem
            seedKey={item.id}
            imageUrl={item.imageUrl}
            alt={item.symbol}
            accentColor={style.color}
            size={84}
          />
        )}

        <div className="flex-1 min-w-0 flex flex-col justify-between">
          {/* Upper block: Token Symbol/Name on left, Big Market Cap + 24h Change on top-right */}
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <div className="font-mono text-[18px] font-bold text-white tracking-[-0.015em] leading-tight truncate">
                {item.symbol}
              </div>
              <div className="text-[13px] text-[#8a8f9e] truncate mt-0.5">{item.name}</div>
            </div>

            <div className="text-right font-mono tabular-nums shrink-0">
              <div className="text-[22px] font-bold text-white leading-none tracking-[-0.02em]">
                {fmtUsd(item.marketCapUsdc, true)}
              </div>
              <div
                className={`text-[13px] font-semibold mt-1 leading-none ${
                  up ? "text-[#3cffb2]" : "text-[#ff6678]"
                }`}
              >
                {fmtChange24h(changePct)}
              </div>
            </div>
          </div>

          {/* Lower line aligned with bottom of the 84px Avatar: LONG 5x BTC / SHORT 5x US100 / Rewards */}
          <div className="pt-2 font-mono">
            <span
              className={`text-[13px] font-medium truncate inline-block max-w-full align-bottom ${getSimpleInfoToneClass(item)}`}
            >
              {infoLabel}
            </span>
          </div>
        </div>
      </div>

      {/* Bottom: Age + LED Graduation + Quick Buy */}
      <div className="pt-3 border-t border-white/[0.06] flex items-center justify-between gap-3">
        <div className="flex-1 min-w-0 space-y-1.5">
          <div className="flex items-center justify-between font-mono text-[11px] tabular-nums">
            <div className="flex items-center gap-2">
              {!preview && (
                <span className="text-[#9ea3b4]">{ageLabel ?? fmtAgo(item.createdAt)}</span>
              )}
              {!isGraduated && (
                <span
                  className={`uppercase tracking-[0.08em] ${
                    nearGrad ? "text-[#3cffb2] font-semibold" : "text-[#6d7184]"
                  }`}
                >
                  Graduation
                </span>
              )}
            </div>
            <span
              className={
                isGraduated || gradPct >= 65
                  ? "text-[#3cffb2] font-semibold"
                  : "text-[#c7cbd6]"
              }
            >
              {isGraduated ? "GRADUATED" : `${gradPct.toFixed(1)}%`}
            </span>
          </div>
          <LedProgressBar
            pct={gradPct}
            cells={14}
            stretch
            cellHeight={7}
            accent={gradPct >= 65 ? "#3cffb2" : "#45f3ff"}
          />
        </div>

        {!preview && (
          <button
            type="button"
            disabled={isBusy}
            onClick={(e) => {
              e.stopPropagation();
              onQuickBuy?.(item);
            }}
            className={`quick-buy-btn shrink-0 min-w-[88px] px-3 h-10 rounded-[4px] font-mono font-semibold text-[13px] tabular-nums inline-flex items-center justify-center gap-1 cursor-pointer ${
              isBusy
                ? "quick-buy-btn--busy"
                : isConfirmed
                  ? "quick-buy-btn--done"
                  : ""
            }`}
          >
            <span className="relative z-10 inline-flex items-center gap-1">
              {isConfirmed ? (
                <Check className="w-3.5 h-3.5 shrink-0" strokeWidth={2.6} />
              ) : (
                <Zap
                  className={`w-3.5 h-3.5 shrink-0 ${isBusy ? "animate-pulse" : ""}`}
                  strokeWidth={2}
                />
              )}
              <span>{presetLabel}</span>
            </span>
          </button>
        )}
      </div>
    </div>
  );
};
