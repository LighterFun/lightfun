import type { FeeSplit, LaunchMode, LaunchToken, LivePerpTelemetry, TickerAuction } from "./types.js";

export const DEFAULT_TOTAL_SUPPLY = 1_000_000_000; // 1B tokens
export const DEFAULT_VIRTUAL_USDC = 12_000; // Clean initial mcap ~ $12k
export const DEFAULT_VIRTUAL_TOKENS = 1_000_000_000;

// Fixed Protocol Economics (1% USDC fee on every buy & sell)
export const PROTOCOL_FEE_BPS = 100; // 1.00%
export const TOKEN_TREASURY_BPS = 80; // 80% of 1% (0.80%) -> token perp/rewards treasury
export const ADMIN_TREASURY_BPS = 20; // 20% of 1% (0.20%) -> LightFun project treasury
export const CORE_PROTOCOL_FEE_BPS = 100; // 100% of 1% (1.00%) -> LightFun project treasury

export const ZERO_FEE_SPLIT: FeeSplit = {
  totalFeeBps: 0,
  backingOrRewardsBps: 0,
  creatorBps: 0,
  protocolBps: 0,
};

// Backed by Perps 24h cycle parameters
export const PERP_FIRST_OPEN_MIN_USDC = 12; // Min $12 to open Position #1 and each new 24h cycle
export const PERP_ADD_STEP_MIN_USDC = 15; // Min $15 step for warmup market adds during first 24h
export const PERP_CYCLE_MS = 24 * 60 * 60 * 1000; // 24 hours

// Holder Rewards 1h cycle parameters
export const REWARDS_DROP_MIN_USDC = 15; // Min $15 accumulated at hourly tick to buy & distribute
export const REWARDS_CYCLE_MS = 60 * 60 * 1000; // 1 hour

// Tolerance for bridge/gas variance during Buyback & Burn settlement (never block on small deltas)
export const SETTLEMENT_SLIPPAGE_TOLERANCE_PCT = 0.03;

export const BURN_ADDRESS = "0x000000000000000000000000000000000000dEaD";

export function getFixedFeeSplit(mode: LaunchMode): FeeSplit {
  if (mode === "CORE_TICKER_LAUNCH") {
    return {
      totalFeeBps: PROTOCOL_FEE_BPS,
      backingOrRewardsBps: 0,
      creatorBps: 0,
      protocolBps: CORE_PROTOCOL_FEE_BPS,
    };
  }
  return {
    totalFeeBps: PROTOCOL_FEE_BPS,
    backingOrRewardsBps: TOKEN_TREASURY_BPS,
    creatorBps: 0,
    protocolBps: ADMIN_TREASURY_BPS,
  };
}

export interface QuoteResult {
  side: "BUY" | "SELL";
  inputAmount: number;
  grossUsdc: number;
  netUsdc: number;
  tokenAmount: number;
  feeTotalUsdc: number;
  feeBackingOrRewardsUsdc: number;
  feeCreatorUsdc: number;
  feeProtocolUsdc: number;
  executionPriceUsdc: number;
  newSpotPriceUsdc: number;
  priceImpactPct: number;
}

export function computeBuyQuote(
  virtualUsdcReserve: number,
  virtualTokenReserve: number,
  usdcIn: number,
  feeSplit: FeeSplit,
): QuoteResult {
  const feeTotalUsdc = (usdcIn * feeSplit.totalFeeBps) / 10_000;
  const feeBackingOrRewardsUsdc = (usdcIn * feeSplit.backingOrRewardsBps) / 10_000;
  const feeCreatorUsdc = (usdcIn * feeSplit.creatorBps) / 10_000;
  const feeProtocolUsdc = Math.max(0, feeTotalUsdc - feeBackingOrRewardsUsdc - feeCreatorUsdc);
  const netUsdc = Math.max(0, usdcIn - feeTotalUsdc);

  const k = virtualUsdcReserve * virtualTokenReserve;
  const newVirtualUsdc = virtualUsdcReserve + netUsdc;
  const newVirtualToken = k / newVirtualUsdc;
  const tokenOut = Math.max(0, virtualTokenReserve - newVirtualToken);

  const oldPrice = virtualUsdcReserve / virtualTokenReserve;
  const newPrice = newVirtualUsdc / newVirtualToken;
  const executionPriceUsdc = tokenOut > 0 ? netUsdc / tokenOut : oldPrice;
  const priceImpactPct = oldPrice > 0 ? ((newPrice - oldPrice) / oldPrice) * 100 : 0;

  return {
    side: "BUY",
    inputAmount: usdcIn,
    grossUsdc: usdcIn,
    netUsdc,
    tokenAmount: tokenOut,
    feeTotalUsdc,
    feeBackingOrRewardsUsdc,
    feeCreatorUsdc,
    feeProtocolUsdc,
    executionPriceUsdc,
    newSpotPriceUsdc: newPrice,
    priceImpactPct,
  };
}

export function computeSellQuote(
  virtualUsdcReserve: number,
  virtualTokenReserve: number,
  realUsdcReserve: number,
  tokenIn: number,
  feeSplit: FeeSplit,
): QuoteResult {
  const k = virtualUsdcReserve * virtualTokenReserve;
  const newVirtualToken = virtualTokenReserve + tokenIn;
  const newVirtualUsdc = k / newVirtualToken;
  const rawGrossUsdc = Math.max(0, virtualUsdcReserve - newVirtualUsdc);
  const grossUsdc = Math.min(rawGrossUsdc, realUsdcReserve);

  const feeTotalUsdc = (grossUsdc * feeSplit.totalFeeBps) / 10_000;
  const feeBackingOrRewardsUsdc = (grossUsdc * feeSplit.backingOrRewardsBps) / 10_000;
  const feeCreatorUsdc = (grossUsdc * feeSplit.creatorBps) / 10_000;
  const feeProtocolUsdc = Math.max(0, feeTotalUsdc - feeBackingOrRewardsUsdc - feeCreatorUsdc);
  const netUsdc = Math.max(0, grossUsdc - feeTotalUsdc);

  const oldPrice = virtualUsdcReserve / virtualTokenReserve;
  const newPrice = newVirtualUsdc / newVirtualToken;
  const executionPriceUsdc = tokenIn > 0 ? grossUsdc / tokenIn : oldPrice;
  const priceImpactPct = oldPrice > 0 ? ((oldPrice - newPrice) / oldPrice) * 100 : 0;

  return {
    side: "SELL",
    inputAmount: tokenIn,
    grossUsdc,
    netUsdc,
    tokenAmount: tokenIn,
    feeTotalUsdc,
    feeBackingOrRewardsUsdc,
    feeCreatorUsdc,
    feeProtocolUsdc,
    executionPriceUsdc,
    newSpotPriceUsdc: newPrice,
    priceImpactPct,
  };
}

export function computeLivePerpTelemetry(
  launch: LaunchToken,
  liveMarkPrice: number,
): LivePerpTelemetry | null {
  if (!launch.perpBacking) return null;
  const p = launch.perpBacking;
  const mark = liveMarkPrice > 0 ? liveMarkPrice : p.entryPrice;

  if (p.collateralUsdc <= 0 || p.notionalUsdc <= 0 || p.liquidatedInCycle) {
    return {
      currentMarkPrice: mark,
      entryPrice: 0,
      priceChangePct: 0,
      unrealizedPnlUsdc: 0,
      effectiveEquityUsdc: 0,
      liquidationPriceUsdc: 0,
      healthFactor: 99,
      shieldTriggered: false,
    };
  }

  const entry = p.entryPrice > 0 ? p.entryPrice : mark;
  const rawMove = entry > 0 ? (mark - entry) / entry : 0;
  const signedMove = p.direction === "LONG" ? rawMove : -rawMove;
  const unrealizedPnlUsdc = p.notionalUsdc * signedMove;

  // Liquidation buffer check (maintenance margin ~ 5% of notional)
  const maintenanceMargin = p.notionalUsdc * 0.05;
  const rawEquity = p.collateralUsdc + unrealizedPnlUsdc;
  const healthFactor =
    maintenanceMargin > 0 ? Math.max(0, rawEquity / maintenanceMargin) : 99;
  const shieldTriggered = false;

  const effectiveEquityUsdc = Math.max(0, rawEquity);

  const liqMove = p.leverage > 0 ? 0.9 / p.leverage : 0.9;
  const liquidationPriceUsdc =
    p.direction === "LONG" ? entry * Math.max(0, 1 - liqMove) : entry * (1 + liqMove);

  return {
    currentMarkPrice: mark,
    entryPrice: entry,
    priceChangePct: signedMove * 100,
    unrealizedPnlUsdc,
    effectiveEquityUsdc,
    liquidationPriceUsdc,
    healthFactor,
    shieldTriggered,
  };
}

export function computeDutchAuctionPrice(auction: Pick<TickerAuction, "startPriceUsdc" | "floorPriceUsdc" | "startedAt" | "endsAt">, nowMs: number): number {
  if (nowMs <= auction.startedAt) return auction.startPriceUsdc;
  if (nowMs >= auction.endsAt) return auction.floorPriceUsdc;
  const progress = (nowMs - auction.startedAt) / Math.max(1, auction.endsAt - auction.startedAt);
  // Smooth exponential-feel decay (quadratic easing) similar to HIP-1 Dutch auction
  const decayed =
    auction.floorPriceUsdc +
    (auction.startPriceUsdc - auction.floorPriceUsdc) * Math.pow(1 - progress, 1.65);
  return Math.round(decayed * 100) / 100;
}
