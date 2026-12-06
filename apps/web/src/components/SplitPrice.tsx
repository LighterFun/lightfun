import React from "react";

const PRICE_DECIMAL_RE = /^([^\d]*[\d,]+)(\.[\d₀₁₂₃₄₅₆₇₈₉]+)$/;

interface SplitPriceProps {
  value: string;
  fracClassName?: string;
}

/**
 * Renders a formatted price string with full emphasis on the whole-number part
 * and softly muted decimal point + fractional digits (e.g. "$45,924" + ".4").
 * Compact suffixed values like "$1.47B" or "$4.34K" are left untouched.
 */
export const SplitPrice: React.FC<SplitPriceProps> = ({
  value,
  fracClassName = "opacity-50",
}) => {
  const m = PRICE_DECIMAL_RE.exec(value);
  if (!m) return <>{value}</>;
  return (
    <>
      {m[1]}
      <span className={fracClassName}>{m[2]}</span>
    </>
  );
};
