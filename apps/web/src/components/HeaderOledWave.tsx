import React from "react";

export type OledWaveTrend = "up" | "down" | "flat";

interface HeaderOledWaveProps {
  trend: OledWaveTrend;
}

const WIDTH = 340;
const HEIGHT = 64;
const PITCH = 8;
const BASE_DOT = 2.2;
const WAVE_DOT = 2.8;

const BAYER4 = [
  [0, 8, 2, 10],
  [12, 4, 14, 6],
  [3, 11, 1, 9],
  [15, 7, 13, 5],
] as const;

function smoothstep(edge0: number, edge1: number, x: number): number {
  const t = Math.max(0, Math.min(1, (x - edge0) / (edge1 - edge0)));
  return t * t * (3 - 2 * t);
}

function hash2d(x: number, y: number): number {
  let n = Math.imul(x, 374761393) + Math.imul(y, 668265263);
  n = Math.imul(n ^ (n >>> 13), 1274126177);
  return ((n ^ (n >>> 16)) >>> 0) / 4294967295;
}

interface BaseDot {
  key: string;
  x: number;
  y: number;
  alpha: number;
}

interface WaveDot {
  key: string;
  x: number;
  y: number;
  c: number;
  r: number;
  weight: number;
}

// Precomputed once at module load — zero per-render geometry computation
const { BASE_DOTS, WAVE_DOTS } = (() => {
  const cols = Math.ceil(WIDTH / PITCH);
  const rows = Math.ceil(HEIGHT / PITCH);
  const base: BaseDot[] = [];
  const wave: WaveDot[] = [];

  for (let r = 0; r < rows; r++) {
    const cy = r * PITCH + PITCH * 0.5;
    const ny = cy / HEIGHT;
    const vSoft = 0.78 + 0.22 * (1 - Math.abs(ny - 0.5) * 1.5);

    for (let c = 0; c < cols; c++) {
      const cx = c * PITCH + PITCH * 0.5;
      const nx = cx / WIDTH;
      const env = smoothstep(0.06, 0.96, nx);
      if (env <= 0.01) continue;

      const u = Math.pow(env, 1.4);
      const threshold = BAYER4[r & 3][c & 3] / 16;
      const isWave = env > 0.02 && Math.min(0.46, Math.pow(env, 1.7) * 0.54) >= threshold;

      if (isWave) {
        wave.push({
          key: `w-${c}-${r}`,
          x: Number((cx - WAVE_DOT / 2).toFixed(1)),
          y: Number((cy - WAVE_DOT / 2).toFixed(1)),
          c,
          r,
          weight: (0.2 + u * 0.8) * vSoft,
        });
      } else if (hash2d(c, r) >= 0.18) {
        const a = Math.pow(env, 1.55) * 0.05 * vSoft;
        if (a >= 0.006) {
          base.push({
            key: `b-${c}-${r}`,
            x: Number((cx - BASE_DOT / 2).toFixed(1)),
            y: Number((cy - BASE_DOT / 2).toFixed(1)),
            alpha: Number(a.toFixed(3)),
          });
        }
      }
    }
  }

  return { BASE_DOTS: base, WAVE_DOTS: wave };
})();

const TREND_PALETTE: Record<
  OledWaveTrend,
  { rgb: string; dotPeak: number; glowPeak: number; glowMid: number; baseOpacity: number }
> = {
  up: {
    rgb: "60, 255, 178",
    dotPeak: 0.36,
    glowPeak: 0.075,
    glowMid: 0.026,
    baseOpacity: 1,
  },
  down: {
    // Clean luminous coral-red tuned to frame the white live price without washing over red stats
    rgb: "255, 102, 120",
    dotPeak: 0.46,
    glowPeak: 0.095,
    glowMid: 0.026,
    baseOpacity: 0.92,
  },
  flat: {
    // Deliberately quiet & subdued on 0% change so it never outshines green or red
    rgb: "136, 142, 162",
    dotPeak: 0.14,
    glowPeak: 0.02,
    glowMid: 0.007,
    baseOpacity: 0.72,
  },
};

/**
 * Pure-CSS GPU-animated diagonal OLED dot-matrix wave for the right corner of the token header.
 * Zero requestAnimationFrame loops, zero per-tick React re-renders (memoized strictly on trend).
 */
export const HeaderOledWave: React.FC<HeaderOledWaveProps> = React.memo(({ trend }) => {
  const pal = TREND_PALETTE[trend];

  return (
    <div
      aria-hidden="true"
      className="pointer-events-none absolute right-0 top-0 bottom-0 overflow-hidden select-none"
      style={{ width: WIDTH, contain: "layout style paint" }}
    >
      {/* Subtle obsidian glass corner glow */}
      <div
        className="absolute inset-0"
        style={{
          background: `radial-gradient(ellipse 70% 118% at 96% 50%, rgba(${pal.rgb}, ${pal.glowPeak}) 0%, rgba(${pal.rgb}, ${pal.glowMid}) 44%, transparent 78%)`,
        }}
      />

      {/* Seamless feathered OLED matrix (static mono base + diagonal CSS wave dots) */}
      <svg
        className="oled-fade-mask absolute right-0 top-0 bottom-0 h-full w-full"
        viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
        preserveAspectRatio="xMaxYMid slice"
      >
        <g opacity={pal.baseOpacity}>
          {BASE_DOTS.map((d) => (
            <rect
              key={d.key}
              x={d.x}
              y={d.y}
              width={BASE_DOT}
              height={BASE_DOT}
              fill={`rgba(255,255,255,${d.alpha})`}
            />
          ))}
        </g>

        <g>
          {WAVE_DOTS.map((d) => {
            const alpha = Math.min(0.68, pal.dotPeak * d.weight).toFixed(3);
            const PERIOD = 3.2;
            const raw =
              trend === "up"
                ? d.c * 0.09 - d.r * 0.16
                : trend === "down"
                  ? d.c * 0.09 + d.r * 0.16
                  : d.c * 0.09;
            const delay = (((raw % PERIOD) + PERIOD) % PERIOD) - PERIOD;
            return (
              <rect
                key={d.key}
                className="oled-dot-wave"
                style={{ animationDelay: `${delay.toFixed(2)}s` }}
                x={d.x}
                y={d.y}
                width={WAVE_DOT}
                height={WAVE_DOT}
                fill={`rgba(${pal.rgb},${alpha})`}
              />
            );
          })}
        </g>
      </svg>
    </div>
  );
});

HeaderOledWave.displayName = "HeaderOledWave";
