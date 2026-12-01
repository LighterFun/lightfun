import React from "react";

type MatrixVariant = "brand" | "disconnected" | "perp" | "rewards" | "core" | "connected";

// 0 = dim grid dot, 1 = soft glow halo, 2 = crisp bright white/accent, 3 = inner neon mint flame spark
const MATRICES: Record<MatrixVariant, number[][]> = {
  // LightFun 9x9 ASCII / dot-matrix Candle + Flame logo
  brand: [
    [0, 0, 0, 0, 1, 0, 0, 0, 0],
    [0, 0, 0, 1, 2, 1, 0, 0, 0],
    [0, 0, 1, 2, 3, 2, 1, 0, 0],
    [0, 0, 1, 2, 3, 2, 0, 0, 0],
    [0, 0, 0, 1, 2, 1, 0, 0, 0],
    [0, 0, 0, 2, 2, 2, 0, 0, 0],
    [0, 0, 0, 2, 2, 2, 0, 0, 0],
    [0, 0, 0, 2, 2, 2, 0, 0, 0],
    [0, 0, 0, 0, 2, 0, 0, 0, 0],
  ],
  // Matches Lighter's NOT CONNECTED dot-matrix motif
  disconnected: [
    [0, 0, 0, 0, 0, 0, 0, 0, 0],
    [0, 0, 0, 0, 0, 0, 0, 0, 0],
    [0, 0, 0, 0, 2, 0, 0, 0, 0],
    [1, 2, 2, 2, 2, 2, 2, 2, 1],
    [1, 2, 2, 2, 2, 2, 2, 2, 1],
    [1, 2, 2, 2, 2, 2, 2, 2, 1],
    [0, 0, 0, 0, 2, 0, 0, 0, 0],
    [0, 0, 0, 0, 0, 0, 0, 0, 0],
    [0, 0, 0, 0, 0, 0, 0, 0, 0],
  ],
  perp: [
    [0, 0, 0, 2, 2, 2, 0],
    [0, 0, 0, 0, 2, 2, 0],
    [0, 0, 1, 2, 1, 2, 0],
    [0, 1, 2, 1, 0, 0, 0],
    [2, 2, 1, 0, 1, 2, 0],
    [2, 1, 0, 0, 1, 2, 0],
    [0, 0, 0, 0, 0, 0, 0],
  ],
  rewards: [
    [0, 0, 0, 2, 0, 0, 0],
    [0, 0, 2, 1, 2, 0, 0],
    [0, 2, 1, 2, 1, 2, 0],
    [2, 1, 2, 2, 2, 1, 2],
    [0, 2, 1, 2, 1, 2, 0],
    [0, 0, 2, 1, 2, 0, 0],
    [0, 0, 0, 2, 0, 0, 0],
  ],
  core: [
    [2, 2, 1, 0, 1, 2, 2],
    [2, 0, 0, 0, 0, 0, 2],
    [1, 0, 2, 2, 2, 0, 1],
    [0, 0, 2, 2, 2, 0, 0],
    [1, 0, 2, 2, 2, 0, 1],
    [2, 0, 0, 0, 0, 0, 2],
    [2, 2, 1, 0, 1, 2, 2],
  ],
  connected: [
    [0, 0, 0, 0, 0, 0, 0],
    [0, 0, 0, 0, 0, 2, 0],
    [0, 0, 0, 0, 2, 2, 0],
    [0, 2, 0, 2, 2, 0, 0],
    [0, 2, 2, 2, 0, 0, 0],
    [0, 0, 2, 0, 0, 0, 0],
    [0, 0, 0, 0, 0, 0, 0],
  ],
};

interface DotMatrixIconProps {
  variant: MatrixVariant;
  size?: number;
  accentColor?: string;
  sparkColor?: string;
  className?: string;
}

export const DotMatrixIcon: React.FC<DotMatrixIconProps> = ({
  variant,
  size = 28,
  accentColor = "#ffffff",
  sparkColor = "#3cffb2",
  className = "",
}) => {
  const grid = MATRICES[variant];
  const rows = grid.length;
  const cols = grid[0].length;
  const gap = 1.3;
  const cell = 3.2;
  const vbW = cols * cell + (cols - 1) * gap;
  const vbH = rows * cell + (rows - 1) * gap;

  return (
    <svg
      width={size}
      height={size}
      viewBox={`0 0 ${vbW} ${vbH}`}
      fill="none"
      className={className}
      aria-hidden="true"
    >
      {grid.map((row, r) =>
        row.map((val, c) => {
          const x = c * (cell + gap);
          const y = r * (cell + gap);
          const fill = val === 3 ? sparkColor : val === 0 ? "#ffffff" : accentColor;
          const opacity = val === 3 ? 1 : val === 2 ? 0.96 : val === 1 ? 0.34 : 0.08;
          return (
            <rect
              key={`${r}-${c}`}
              x={x}
              y={y}
              width={cell}
              height={cell}
              rx={0.45}
              fill={fill}
              fillOpacity={opacity}
            />
          );
        }),
      )}
    </svg>
  );
};
