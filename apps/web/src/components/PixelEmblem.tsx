import React, { useEffect, useMemo, useState } from "react";

interface PixelEmblemProps {
  seedKey: string;
  imageUrl?: string | null;
  alt: string;
  accentColor: string;
  size?: number;
}

function hashSeed(input: string): number {
  let h = 2166136261;
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

export const PixelEmblem: React.FC<PixelEmblemProps> = React.memo(
  ({ seedKey, imageUrl, alt, accentColor, size = 32 }) => {
    const [imgFailed, setImgFailed] = useState(false);

    useEffect(() => {
      setImgFailed(false);
    }, [imageUrl]);

    const cells = useMemo(() => {
      const grid = 6;
      const out: Array<{ x: number; y: number; fill: string }> = [];
      let n = hashSeed(seedKey) || 1337;
      for (let y = 0; y < grid; y++) {
        for (let x = 0; x < 3; x++) {
          n = (Math.imul(n, 1664525) + 1013904223) >>> 0;
          const bit = (n >>> 24) % 100;
          if (bit > 44) {
            const fill = bit > 76 ? accentColor : "rgba(244, 246, 255, 0.84)";
            out.push({ x, y, fill });
            out.push({ x: grid - 1 - x, y, fill });
          }
        }
      }
      return out;
    }, [seedKey, accentColor]);

    if (imageUrl && !imgFailed) {
      return (
        <div
          style={{ width: size, height: size }}
          className="rounded-[4px] bg-transparent overflow-hidden shrink-0"
        >
          <img
            src={imageUrl}
            alt={alt}
            onError={() => setImgFailed(true)}
            className="w-full h-full object-cover"
          />
        </div>
      );
    }

    return (
      <div
        style={{ width: size, height: size }}
        className="rounded-[3px] border border-white/[0.1] bg-[#0d0f17] flex items-center justify-center shrink-0"
        aria-label={alt}
      >
        <svg
          width={Math.round(size * 0.72)}
          height={Math.round(size * 0.72)}
          viewBox="0 0 24 24"
          fill="none"
          aria-hidden="true"
        >
          {cells.map((cell, idx) => (
            <rect
              key={idx}
              x={cell.x * 4 + 0.5}
              y={cell.y * 4 + 0.5}
              width={3}
              height={3}
              rx={0.4}
              fill={cell.fill}
            />
          ))}
        </svg>
      </div>
    );
  },
);

PixelEmblem.displayName = "PixelEmblem";
