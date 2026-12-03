import { z } from "zod";

export const LAUNCH_MODES = [
  "EVM_PERP_BACKED",
  "EVM_CLASSIC_REWARDS",
  "CORE_TICKER_LAUNCH",
] as const;

export const LAUNCH_CREATION_FEE_USDC = 6;

export type LaunchMode = (typeof LAUNCH_MODES)[number];

export const MARKET_CATEGORIES = [
  "CRYPTO",
  "EQUITIES",
  "PRE_IPO",
  "COMMODITIES",
  "FOREX",
  "SPOT",
] as const;

export type MarketCategory = (typeof MARKET_CATEGORIES)[number];

export interface LighterPerpMarket {
  marketId: number;
  symbol: string;
  category: Exclude<MarketCategory, "SPOT">;
  status: string;
  markPrice: number;
  indexPrice: number;
  midPrice?: number;
  lastTradePrice: number;
  bestBidPrice?: number;
  bestAskPrice?: number;
  fundingRate?: number;
  dailyPriceChange: number;
  dailyQuoteVolume: number;
  dailyHigh?: number;
  dailyLow?: number;
  openInterestUsd: number;
  maxLeverage: number;
  takerFeeBps: number;
  makerFeeBps: number;
  minQuoteAmount: number;
  sizeDecimals: number;
  priceDecimals: number;
  updatedAt?: number;
}

export type RewardVenue = "LIGHTER_CORE" | "LIGHTER_EVM";

export interface LighterSpotMarket {
  marketId: number;
  symbol: string;
  baseSymbol: string;
  quoteSymbol: string;
  baseAssetId: number;
  quoteAssetId: number;
  status: string;
  midPrice?: number;
  indexPrice?: number;
  lastTradePrice: number;
  bestBidPrice?: number;
  bestAskPrice?: number;
  dailyPriceChange: number;
  dailyQuoteVolume: number;
  dailyHigh?: number;
  dailyLow?: number;
  sizeDecimals: number;
  priceDecimals: number;
  venue?: RewardVenue;
  minTransferAmount?: number;
  updatedAt?: number;
}

export interface OrderBookLevel {
  price: number;
  size: number;
  total: number;
}

export interface OrderBookSnapshot {
  marketId: number;
  asks: OrderBookLevel[];
  bids: OrderBookLevel[];
  bestAsk: number;
  bestBid: number;
  midPrice: number;
  spreadBps: number;
  offset: number;
  updatedAt: number;
}

export interface MarketTrade {
  tradeId: number;
  marketId: number;
  symbol: string;
  marketKind: string;
  side: "BUY" | "SELL";
  price: number;
  size: number;
  usdAmount: number;
  type: string;
  timestamp: number;
}

export interface CoreOrderRecord {
  id: string;
  address: string;
  marketId: number;
  symbol: string;
  marketKind: "PERP" | "SPOT";
  side: "LONG" | "SHORT" | "BUY" | "SELL";
  orderType: "MARKET" | "LIMIT";
  sizeBase: number;
  price: number;
  notionalUsd: number;
  leverage: number;
  executionMode: "LIVE_LIGHTER_CORE" | "UNIFIED_SIM";
  status: string;
  txHash: string;
  errorMsg?: string;
  createdAt: number;
}

export interface CorePositionView {
  marketId: number;
  symbol: string;
  marketKind: "PERP" | "SPOT";
  side: "LONG" | "SHORT" | "SPOT";
  sizeBase: number;
  entryPrice: number;
  markPrice: number;
  notionalUsd: number;
  marginUsd: number;
  leverage: number;
  liquidationPrice: number;
  unrealizedPnlUsd: number;
  unrealizedPnlPct: number;
  executionMode: "LIVE_LIGHTER_CORE" | "UNIFIED_SIM";
  updatedAt: number;
}

export interface CorePortfolio {
  address: string;
  coreTradingUsdc: number;
  evmTradingUsdc: number;
  onChain: {
    found: boolean;
    source: string;
    accountIndex: number;
    availableUsdc: number;
    collateralUsdc: number;
    totalAssetValue: number;
    openPerpsCount: number;
    pendingOrders: number;
  };
  perpPositions: CorePositionView[];
  spotHoldings: CorePositionView[];
  recentOrders: CoreOrderRecord[];
  totalUnrealizedPnl: number;
  totalMarginUsd: number;
  totalSpotUsd: number;
  updatedAt: number;
}

export interface DepositNetwork {
  name: string;
  chainId: string;
  explorer: string;
  depositType: "INTENT" | "L1_BRIDGE" | "EVM_INTEROP";
  tokenSymbol: string;
  minUsdc: number;
  note: string;
}

export interface DepositIntentResult {
  chainId: string;
  networkName: string;
  fromAddress: string;
  intentAddress: string;
  depositType: "INTENT" | "L1_BRIDGE";
  tokenSymbol: string;
  amountUsdc: number;
  explorer: string;
  note: string;
}

export interface FeeSplit {
  totalFeeBps: number; // e.g. 100 = 1.00%
  backingOrRewardsBps: number; // portion of fee going to Perp Margin (PERP_BACKED) or Spot Holder Rewards (CLASSIC_REWARDS) or Liquidity (CORE)
  creatorBps: number;
  protocolBps: number;
}

export type PerpCyclePhase = "PREPARING" | "WARMUP" | "ACTIVE" | "LIQUIDATED";

export interface PerpBackingConfig {
  marketId: number;
  symbol: string;
  direction: "LONG" | "SHORT";
  leverage: number; // 1..maxLeverage
  antiLiquidationEnabled: boolean;
  profitRatchetPct: number; // legacy field (0)
  entryPrice: number; // Avg Entry price of current active position
  collateralUsdc: number; // Active margin deployed in current 24h cycle
  notionalUsdc: number; // Active position size (collateralUsdc * leverage)
  asyncPendingDeltaUsdc: number;
  // Isolated per-token EVM strategy wallet & 24h cycle state machine
  strategyWalletAddress?: string;
  systemWalletAddress?: string; // Single shared system wallet for Buyback & Burn + Rewards
  phase?: PerpCyclePhase;
  warmupStartedAt?: number | null;
  warmupEndsAt?: number | null;
  nextCycleAt?: number | null;
  pendingOpenUsdc?: number; // Fees accumulating toward initial $12 open or $15 warmup adds
  nextCyclePoolUsdc?: number; // 80% fees accumulating during 24h cycle for next position
  totalBuybackUsdc?: number; // Cumulative USDC spent on 0%-fee Buyback & Burn
  totalBurnedTokens?: number; // Cumulative launchpad tokens burned
  cyclesCompleted?: number;
  liquidatedInCycle?: boolean;
}

export interface SpotRewardsConfig {
  enabled: boolean;
  marketId: number | null;
  rewardSymbol: string; // e.g. "LIT", "ETH", "XAUT", "rhSPY", "USDC"
  rewardSpotPair: string | null; // e.g. "LIT/USDC"
  accRewardPerToken: number;
  totalDistributedUsdc: number;
  totalDistributedUnits: number;
  pendingPoolUsdc: number;
  // Shared system rewards wallet & strict 1-hour cycle
  systemWalletAddress?: string;
  rewardVenue?: RewardVenue;
  minDropUsdc?: number;
  nextDropAt?: number | null;
  lastDropAt?: number | null;
  dropsCompleted?: number;
  eligibleHoldersLastDrop?: number;
}

export interface LighterCandle {
  t: number; // unix ms
  o: number;
  h: number;
  l: number;
  c: number;
  v: number; // base volume
  V: number; // quote volume (USDC)
}

export interface CoreTickerConfig {
  auctionId: string | null;
  tickerSlot: string;
  quoteSymbol: string; // USDC
  targetSpotPair: string; // e.g. MYTKN/USDC
  auctionPaidUsdc: number;
  coreListingStatus: "AUCTION_OPEN" | "PRE_CORE_STAGING" | "QUEUED_FOR_L1_INTEROP" | "LIVE_ON_CORE";
  l1InteropLinked: boolean;
}

export interface LaunchToken {
  id: string;
  mode: LaunchMode;
  name: string;
  symbol: string;
  description: string;
  imageUrl: string | null;
  website: string | null;
  twitter: string | null;
  creatorAddress: string;
  evmTokenAddress: string;
  curveContractAddress: string;
  chainId: number;
  totalSupply: number;
  circulatingSupply: number;
  virtualUsdcReserve: number;
  virtualTokenReserve: number;
  realUsdcReserve: number;
  graduationTargetUsdc: number;
  graduated: boolean;
  priceUsdc: number;
  marketCapUsdc: number;
  volume24hUsdc: number;
  tradesCount: number;
  holdersCount: number;
  feeSplit: FeeSplit;
  perpBacking: PerpBackingConfig | null;
  spotRewards: SpotRewardsConfig | null;
  coreTicker: CoreTickerConfig | null;
  masterAccountIndex?: number;
  subaccountIndex?: number;
  coreMasterAddress?: string;
  vaultExplorerUrl?: string;
  strategyExplorerUrl?: string;
  settlementMode?: string;
  createdAt: number;
  updatedAt: number;
}

export interface VaultPoolStatus {
  targetReady: number;
  readyCount: number;
  activatingCount: number;
  assignedCount: number;
  failedCount: number;
  autoRefillConfigured: boolean;
  refillChainId: string;
  treasuryAccountIndex: number;
  creationFeeUsdc: number;
}

export interface PreparedWebTrade {
  intentId: string;
  launchId: string;
  traderAddress: string;
  side: "BUY" | "SELL";
  fromAccountIndex: number;
  toAccountIndex: number;
  amountUsdc: number;
  transferFeeUsdc: number;
  transferFeeRaw: number;
  memoHex: string;
  chainId: number;
  l1SignatureBody: string;
  quote: {
    side: "BUY" | "SELL";
    inputAmount: number;
    grossUsdc: number;
    netUsdc: number;
    tokenAmount: number;
    feeTotalUsdc: number;
    feeBackingOrRewardsUsdc: number;
    feeCreatorUsdc: number;
    feeProtocolUsdc: number;
    avgPriceUsdc: number;
    newPriceUsdc: number;
    priceImpactPct: number;
  };
  expiresAt: number;
}

export interface MigrationHolderAllocation {
  address: string;
  balance: number;
  balanceWei18: string;
  sharePct: number;
}

export interface EvmMigrationSnapshot {
  launchId: string;
  name: string;
  symbol: string;
  mode: string;
  masterAccountIndex: number;
  subaccountIndex: number;
  coreMasterAddress: string;
  vaultExplorerUrl: string;
  ledgerReserveUsdc: number;
  onChainMasterUsdc: number;
  totalSupply: number;
  circulatingSupply: number;
  holdersCount: number;
  snapshotHash: string;
  snapshotAt: number;
  holders: MigrationHolderAllocation[];
}

export interface LivePerpTelemetry {
  currentMarkPrice: number;
  entryPrice: number;
  priceChangePct: number;
  unrealizedPnlUsdc: number;
  effectiveEquityUsdc: number;
  liquidationPriceUsdc: number;
  healthFactor: number; // >1 safe, <=1.15 triggers anti-liq shield
  shieldTriggered: boolean;
}

export interface TopTrader {
  address: string;
  tradesCount: number;
  boughtUsdc: number;
  soldUsdc: number;
  totalVolumeUsdc: number;
  currentBalance: number;
  realizedPnlUsdc?: number;
  unrealizedPnlUsdc?: number;
  estPnlUsdc: number;
}

export interface LaunchDetail extends LaunchToken {
  livePerpTelemetry: LivePerpTelemetry | null;
  recentTrades: LaunchTrade[];
  topHolders: TokenHolder[];
  topTraders: TopTrader[];
  priceSeries: PricePoint[];
}

export interface LaunchTrade {
  id: string;
  launchId: string;
  traderAddress: string;
  side: "BUY" | "SELL";
  usdcAmount: number;
  tokenAmount: number;
  priceUsdc: number;
  feeTotalUsdc: number;
  feeBackingOrRewardsUsdc: number;
  feeCreatorUsdc: number;
  feeProtocolUsdc: number;
  txHash: string;
  interopStatus: "SYNCED" | "ASYNC_CORE_QUEUED" | "SETTLED_CORE";
  createdAt: number;
}

export interface TokenHolder {
  address: string;
  balance: number;
  sharePct: number;
  claimableRewardUsdc: number;
  claimableRewardUnits: number;
  totalClaimedUsdc: number;
  heldSince?: number;
}

export interface PricePoint {
  ts: number;
  priceUsdc: number;
  volumeUsdc: number;
}

export interface TickerAuction {
  id: string;
  ticker: string;
  startPriceUsdc: number;
  floorPriceUsdc: number;
  currentPriceUsdc: number;
  startedAt: number;
  endsAt: number;
  status: "ACTIVE" | "CLAIMED" | "EXPIRED";
  winnerAddress: string | null;
  paidPriceUsdc: number | null;
  launchId: string | null;
  routeToMarginPct: number; // % of auction bid routed directly into token backing/liquidity
}

// ---------------------------------------------------------------------------
// Zod Request Schemas (Backend-first validation, zero extraneous blockers)
// ---------------------------------------------------------------------------

export const feeSplitSchema = z
  .object({
    totalFeeBps: z.number().int().min(0).max(500).default(100), // 0% - 5%
    backingOrRewardsBps: z.number().int().min(0).max(500).default(60),
    creatorBps: z.number().int().min(0).max(500).default(30),
    protocolBps: z.number().int().min(0).max(500).default(10),
  })
  .refine(
    (v) => v.backingOrRewardsBps + v.creatorBps + v.protocolBps === v.totalFeeBps,
    "Fee split components must sum to totalFeeBps",
  );

export const createLaunchSchema = z.object({
  mode: z.enum(LAUNCH_MODES),
  name: z.string().trim().min(2).max(48),
  symbol: z
    .string()
    .trim()
    .min(2)
    .max(12)
    .transform((s) => s.toUpperCase().replace(/[^A-Z0-9]/g, "")),
  description: z.string().trim().max(400).default(""),
  imageUrl: z.string().trim().url().optional().or(z.literal("")),
  website: z.string().trim().url().optional().or(z.literal("")),
  twitter: z.string().trim().max(120).optional().or(z.literal("")),
  creatorAddress: z
    .string()
    .trim()
    .regex(/^0x[a-fA-F0-9]{40}$/, "Valid 0x EVM address required"),
  initialBuyUsdc: z.number().min(0).max(250_000).default(0),
  graduationTargetUsdc: z.number().min(5_000).max(1_000_000).default(50_000),
  feeSplit: feeSplitSchema.optional(),

  // Mode 1: EVM_PERP_BACKED
  perpMarketId: z.number().int().optional(),
  perpDirection: z.enum(["LONG", "SHORT"]).default("LONG"),
  perpLeverage: z.number().min(1).max(50).default(5),
  antiLiquidationEnabled: z.boolean().default(false),
  profitRatchetPct: z.number().min(0).max(80).default(0),

  // Mode 2: EVM_CLASSIC_REWARDS
  rewardSpotMarketId: z.number().int().nullable().optional(),
  rewardSymbol: z.string().trim().max(16).optional(),
  rewardVenue: z.enum(["LIGHTER_CORE", "LIGHTER_EVM"]).optional(),

  // Mode 3: CORE_TICKER_LAUNCH
  auctionId: z.string().trim().optional(),
  auctionBidUsdc: z.number().min(0).max(1_000_000).optional(),
});

export type CreateLaunchInput = z.infer<typeof createLaunchSchema>;

export const tradeRequestSchema = z.object({
  traderAddress: z
    .string()
    .trim()
    .regex(/^0x[a-fA-F0-9]{40}$/, "Valid 0x EVM address required"),
  side: z.enum(["BUY", "SELL"]),
  amount: z.number().positive(), // BUY: USDC amount; SELL: Token amount
  maxSlippageBps: z.number().int().min(1).max(5000).default(300),
});

export type TradeRequestInput = z.infer<typeof tradeRequestSchema>;

export const createAuctionSchema = z.object({
  ticker: z
    .string()
    .trim()
    .min(2)
    .max(10)
    .transform((s) => s.toUpperCase().replace(/[^A-Z0-9]/g, "")),
  startPriceUsdc: z.number().min(50).max(500_000).default(2500),
  floorPriceUsdc: z.number().min(10).max(100_000).default(100),
  durationMinutes: z.number().int().min(5).max(10_080).default(180),
  routeToMarginPct: z.number().int().min(0).max(100).default(80),
});

export type CreateAuctionInput = z.infer<typeof createAuctionSchema>;

export const claimAuctionSchema = z.object({
  bidderAddress: z
    .string()
    .trim()
    .regex(/^0x[a-fA-F0-9]{40}$/, "Valid 0x EVM address required"),
});

export const claimRewardsSchema = z.object({
  holderAddress: z
    .string()
    .trim()
    .regex(/^0x[a-fA-F0-9]{40}$/, "Valid 0x EVM address required"),
});
