import React, { useEffect, useRef } from "react";

export interface MatrixPulseSignal {
  id: number;
  color?: "cyan" | "buy" | "sell";
}

interface LighterMatrixCanvasProps {
  pulse: MatrixPulseSignal | null;
  rightOffsetPx?: number;
  anchorY?: number;
  scaleFactor?: number;
}

interface ActivePulse {
  x: number;
  y: number;
  r: number;
  maxR: number;
  rgb: [number, number, number];
}

interface EmberSpec {
  x0: number;
  y0: number;
  speed: number;
  swayAmp: number;
  swayFreq: number;
  phase: number;
  cyan: boolean;
  tail: number;
}

function hash1(n: number): number {
  const s = Math.sin(n * 127.1 + 311.7) * 43758.5453123;
  return s - Math.floor(s);
}

// Deterministic rising pixel embers for the LightFun LED matrix
const PIXEL_EMBERS: EmberSpec[] = Array.from({ length: 58 }, (_, i) => ({
  x0: 0.2 + hash1(i * 3.1) * 0.78,
  y0: hash1(i * 7.3),
  speed: 0.13 + hash1(i * 11.7) * 0.22,
  swayAmp: 0.011 + hash1(i * 19.3) * 0.022,
  swayFreq: 1.4 + hash1(i * 23.9) * 2.2,
  phase: hash1(i * 29.1) * Math.PI * 2,
  cyan: i % 3 !== 0,
  tail: 0.08 + hash1(i * 31.7) * 0.13,
}));

// Faithful Lighter pixelated double-blade geometry (tall left blade + shorter right blade)
function sampleLighterBlades(nx: number, ny: number): number {
  let v = 0;
  if (nx >= -0.28 && nx <= -0.02) {
    const topY = -0.34 - (nx + 0.28) * 1.15;
    const botY = 0.56 - (nx + 0.28) * 0.95;
    if (ny >= topY && ny <= botY) {
      const distTop = (ny - topY) / 0.28;
      const distBot = (botY - ny) / 0.2;
      v = Math.max(v, Math.min(1, Math.min(distTop, distBot)));
    }
  }
  if (nx >= 0.06 && nx <= 0.3) {
    const topY = 0.14 - (nx - 0.06) * 1.12;
    const botY = 0.56 - (nx - 0.06) * 0.95;
    if (ny >= topY && ny <= botY) {
      const distTop = (ny - topY) / 0.24;
      const distBot = (botY - ny) / 0.16;
      v = Math.max(v, Math.min(1, Math.min(distTop, distBot)));
    }
  }
  return v;
}

// Quantize luminance to discrete LED steps (crisp hardware display, zero blurry wash)
function quantizeLed(val: number): number {
  if (val < 0.05) return 0;
  if (val < 0.16) return 0.12;
  if (val < 0.34) return 0.28;
  if (val < 0.56) return 0.52;
  if (val < 0.78) return 0.78;
  return 1.0;
}

function pulseRgb(color: MatrixPulseSignal["color"]): [number, number, number] {
  if (color === "buy") return [60, 255, 178];
  if (color === "sell") return [255, 51, 92];
  return [69, 243, 255];
}

export const LighterMatrixCanvas: React.FC<LighterMatrixCanvasProps> = React.memo(
  ({ pulse, rightOffsetPx, anchorY = 0.5, scaleFactor = 0.68 }) => {
    const canvasRef = useRef<HTMLCanvasElement | null>(null);
    const pulsesRef = useRef<ActivePulse[]>([]);
    const lastPulseIdRef = useRef<number>(0);

    // Queue a sharp LED ripple wave whenever a real trade or SSE event fires
    useEffect(() => {
      if (!pulse || pulse.id === lastPulseIdRef.current) return;
      lastPulseIdRef.current = pulse.id;
      const canvas = canvasRef.current;
      const w = canvas?.clientWidth || 900;
      const h = canvas?.clientHeight || 160;
      const originX =
        typeof rightOffsetPx === "number" ? Math.max(w * 0.5, w - rightOffsetPx) : w * 0.51;
      pulsesRef.current.push({
        x: originX,
        y: h * anchorY,
        r: 8,
        maxR: Math.max(w, h) * 0.95,
        rgb: pulseRgb(pulse.color),
      });
      if (pulsesRef.current.length > 5) {
        pulsesRef.current.shift();
      }
    }, [pulse, rightOffsetPx, anchorY]);

    useEffect(() => {
      const canvas = canvasRef.current;
      if (!canvas) return;
      const ctx = canvas.getContext("2d");
      if (!ctx) return;

      const prefersReduced =
        typeof window !== "undefined" &&
        window.matchMedia("(prefers-reduced-motion: reduce)").matches;

      let rafId = 0;
      let width = 0;
      let height = 0;
      let emberEnergy = new Float32Array(0);
      let emberCyan = new Float32Array(0);

      const resize = () => {
        const dpr = Math.min(window.devicePixelRatio || 1, 2);
        width = canvas.clientWidth;
        height = canvas.clientHeight;
        if (width <= 0 || height <= 0) return;
        canvas.width = Math.floor(width * dpr);
        canvas.height = Math.floor(height * dpr);
        ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      };

      resize();
      const ro = new ResizeObserver(resize);
      ro.observe(canvas);

      const draw = (now: number) => {
        rafId = requestAnimationFrame(draw);
        if (document.hidden || width <= 0 || height <= 0) return;

        const t = prefersReduced ? 0.6 : now * 0.00055;
        const activePulses = pulsesRef.current;
        for (let i = activePulses.length - 1; i >= 0; i--) {
          activePulses[i].r += 11;
          if (activePulses[i].r > activePulses[i].maxR) {
            activePulses.splice(i, 1);
          }
        }

        ctx.clearRect(0, 0, width, height);

        const pitch = 7;
        const dotSize = 3;
        const cols = Math.ceil(width / pitch);
        const rows = Math.ceil(height / pitch);
        const cellCount = rows * cols;
        if (emberEnergy.length < cellCount) {
          emberEnergy = new Float32Array(cellCount);
          emberCyan = new Float32Array(cellCount);
        }
        emberEnergy.fill(0.05, 0, cellCount);
        emberCyan.fill(0, 0, cellCount);

        // Stamp rising LightFun pixel embers into the LED grid in O(embers * local_window)
        const invW = 1 / Math.max(1, width);
        const invH = 1 / Math.max(1, height);
        for (let i = 0; i < PIXEL_EMBERS.length; i++) {
          const em = PIXEL_EMBERS[i];
          const py = 1.08 - ((em.y0 + t * em.speed) % 1.16);
          const px = em.x0 + Math.sin(t * em.swayFreq + em.phase) * em.swayAmp;

          const cMin = Math.max(0, Math.floor(((px - 0.011) * width - 2) / pitch));
          const cMax = Math.min(cols - 1, Math.ceil(((px + 0.011) * width - 2) / pitch));
          const rMin = Math.max(0, Math.floor(((py - 0.022) * height - 2) / pitch));
          const rMax = Math.min(rows - 1, Math.ceil(((py + em.tail) * height - 2) / pitch));

          for (let r = rMin; r <= rMax; r++) {
            const yn = (r * pitch + 2) * invH;
            const dy = yn - py;
            if (dy < -0.022 || dy > em.tail) continue;
            const yFall = dy < 0 ? 1 + dy / 0.022 : Math.pow(1 - dy / em.tail, 2.0);
            const rowBase = r * cols;
            for (let c = cMin; c <= cMax; c++) {
              const xn = (c * pitch + 2) * invW;
              const dx = Math.abs(xn - px);
              if (dx > 0.011) continue;
              const xFall = 1 - dx / 0.011;
              const val = xFall * yFall * (dy < 0.024 ? 0.66 : 0.34);
              const idx = rowBase + c;
              if (val > emberEnergy[idx]) {
                emberEnergy[idx] = Math.max(emberEnergy[idx], 0.05 + val);
                if (em.cyan) {
                  const cVal = yFall * 0.9;
                  if (cVal > emberCyan[idx]) emberCyan[idx] = cVal;
                }
              }
            }
          }
        }

        // Anchor Lighter double-blade emblem optically centered above the bottom-right CTA
        const bladeCx =
          typeof rightOffsetPx === "number"
            ? Math.max(width * 0.56, width - rightOffsetPx)
            : width * 0.51;
        const bladeCy = height * anchorY;
        const bladeScale = Math.max(height * scaleFactor, 98);

        for (let r = 0; r < rows; r++) {
          const y = r * pitch + 2;
          const rowBase = r * cols;
          for (let c = 0; c < cols; c++) {
            const x = c * pitch + 2;
            const idx = rowBase + c;

            // Rising LightFun pixel embers field
            let energy = emberEnergy[idx];
            const cyanTint = emberCyan[idx];

            // Iconic Lighter pixelated double-blade silhouette (razor-crisp, zero halo blobs)
            const nx = (x - bladeCx) / bladeScale;
            const ny = (y - bladeCy) / bladeScale;
            const blade = sampleLighterBlades(nx, ny);
            const isBlade = blade > 0;
            if (isBlade) {
              const breathe = prefersReduced ? 1 : 0.88 + 0.12 * Math.sin(t * 2.4 - r * 0.16);
              energy = Math.max(energy, blade * 0.96 * breathe);
            }

            // Trade pulse ripple ring (only activates on real trade / SSE event)
            let accentMix = 0;
            let accentRgb: [number, number, number] = [69, 243, 255];
            for (let i = 0; i < activePulses.length; i++) {
              const p = activePulses[i];
              const d = Math.hypot(x - p.x, y - p.y);
              const ring = Math.abs(d - p.r);
              if (ring < 22) {
                const k = (1 - ring / 22) * (1 - p.r / p.maxR);
                if (k > accentMix) {
                  accentMix = k;
                  accentRgb = p.rgb;
                }
                energy = Math.max(energy, k * 0.96);
              }
            }

            // Keep left typography zone subtle and high-contrast
            const textMask = isBlade
              ? 1.0
              : x < width * 0.36
                ? 0.22 + (x / (width * 0.36)) * 0.78
                : 1.0;
            const q = quantizeLed(energy * textMask);
            if (q <= 0) continue;

            const sz = isBlade ? 4 : dotSize;
            if (accentMix > 0.2) {
              ctx.fillStyle = `rgba(${accentRgb[0]}, ${accentRgb[1]}, ${accentRgb[2]}, ${(q * 0.92).toFixed(2)})`;
            } else if (isBlade) {
              ctx.fillStyle = `rgba(244, 248, 255, ${(q * 0.82).toFixed(2)})`;
            } else if (cyanTint > 0.22) {
              ctx.fillStyle = `rgba(69, 243, 255, ${(q * 0.44).toFixed(2)})`;
            } else {
              ctx.fillStyle = `rgba(210, 222, 245, ${(q * 0.24).toFixed(2)})`;
            }
            ctx.fillRect(x, y, sz, sz);
          }
        }
      };

      rafId = requestAnimationFrame(draw);

      return () => {
        cancelAnimationFrame(rafId);
        ro.disconnect();
      };
    }, [rightOffsetPx, anchorY, scaleFactor]);

    return (
      <canvas
        ref={canvasRef}
        aria-hidden="true"
        className="absolute inset-0 w-full h-full pointer-events-none z-0"
      />
    );
  },
);

LighterMatrixCanvas.displayName = "LighterMatrixCanvas";
