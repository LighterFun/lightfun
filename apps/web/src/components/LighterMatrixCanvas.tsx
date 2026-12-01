import React, { useEffect, useRef } from "react";

export interface MatrixPulseSignal {
  id: number;
  color?: "cyan" | "buy" | "sell";
}

interface LighterMatrixCanvasProps {
  pulse: MatrixPulseSignal | null;
}

interface ActivePulse {
  x: number;
  y: number;
  r: number;
  maxR: number;
  rgb: [number, number, number];
}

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
  if (val < 0.18) return 0.12;
  if (val < 0.36) return 0.28;
  if (val < 0.58) return 0.52;
  if (val < 0.8) return 0.78;
  return 1.0;
}

function pulseRgb(color: MatrixPulseSignal["color"]): [number, number, number] {
  if (color === "buy") return [60, 255, 178];
  if (color === "sell") return [255, 51, 92];
  return [69, 243, 255];
}

export const LighterMatrixCanvas: React.FC<LighterMatrixCanvasProps> = React.memo(({ pulse }) => {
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
    pulsesRef.current.push({
      x: w * 0.51,
      y: h * 0.5,
      r: 8,
      maxR: Math.max(w, h) * 0.95,
      rgb: pulseRgb(pulse.color),
    });
    if (pulsesRef.current.length > 5) {
      pulsesRef.current.shift();
    }
  }, [pulse]);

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

      const t = prefersReduced ? 0 : now * 0.0007;
      const activePulses = pulsesRef.current;
      for (let i = activePulses.length - 1; i >= 0; i--) {
        activePulses[i].r += 11;
        if (activePulses[i].r > activePulses[i].maxR) {
          activePulses.splice(i, 1);
        }
      }

      ctx.clearRect(0, 0, width, height);

      const pitch = 7;
      const dotSize = 4;
      const cols = Math.ceil(width / pitch);
      const rows = Math.ceil(height / pitch);

      // Anchor Lighter double-blade emblem cleanly at the center-right of the spotlight pane
      const bladeCx = width * 0.51;
      const bladeCy = height * 0.5;
      const bladeScale = Math.max(height * 0.68, 96);

      for (let r = 0; r < rows; r++) {
        const y = r * pitch + 2;
        for (let c = 0; c < cols; c++) {
          const x = c * pitch + 2;

          // Subtle monochrome dither wave
          let energy = 0.024;
          if (!prefersReduced) {
            const wave = Math.sin(c * 0.11 - t * 1.35) * Math.cos(r * 0.16 + t * 0.75);
            if (wave > 0.35) {
              energy += (wave - 0.35) * 0.17;
            }
          }

          // Iconic Lighter pixelated double-blade silhouette
          const nx = (x - bladeCx) / bladeScale;
          const ny = (y - bladeCy) / bladeScale;
          const blade = sampleLighterBlades(nx, ny);
          if (blade > 0) {
            const breathe = prefersReduced ? 1 : 0.84 + 0.16 * Math.sin(t * 2.1 - r * 0.18);
            energy = Math.max(energy, blade * 0.7 * breathe);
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

          // Keep left typography zone clean and legible
          const textMask = x < width * 0.34 ? 0.32 + (x / (width * 0.34)) * 0.68 : 1.0;
          const q = quantizeLed(energy * textMask);
          if (q <= 0) continue;

          if (accentMix > 0.2) {
            ctx.fillStyle = `rgba(${accentRgb[0]}, ${accentRgb[1]}, ${accentRgb[2]}, ${(q * 0.92).toFixed(2)})`;
          } else {
            ctx.fillStyle = `rgba(244, 246, 255, ${(q * 0.56).toFixed(2)})`;
          }
          ctx.fillRect(x, y, dotSize, dotSize);
        }
      }
    };

    rafId = requestAnimationFrame(draw);

    return () => {
      cancelAnimationFrame(rafId);
      ro.disconnect();
    };
  }, []);

  return (
    <canvas
      ref={canvasRef}
      aria-hidden="true"
      className="absolute inset-0 w-full h-full pointer-events-none z-0"
    />
  );
});

LighterMatrixCanvas.displayName = "LighterMatrixCanvas";
