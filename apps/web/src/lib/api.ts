import type {
  CoreOrderRecord,
  CorePortfolio,
  CreateLaunchInput,
  DepositIntentResult,
  DepositNetwork,
  EvmMigrationSnapshot,
  LaunchDetail,
  LaunchMode,
  LaunchToken,
  LaunchTrade,
  LighterCandle,
  LighterPerpMarket,
  LighterSpotMarket,
  LivePerpTelemetry,
  MarketTrade,
  OrderBookSnapshot,
  PreparedWebTrade,
  QuoteResult,
  TradeRequestInput,
  VaultPoolStatus,
} from "@lighter-pad/shared";

import { getStoredWebSessionToken } from "./webWallet";

export const API_BASE = (import.meta.env.VITE_API_URL || "").replace(/\/+$/, "");

function getTelegramInitData(): string {
  try {
    const tg = (window as unknown as { Telegram?: { WebApp?: { initData?: string } } }).Telegram;
    return tg?.WebApp?.initData?.trim() || "";
  } catch {
    return "";
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const tgInitData = getTelegramInitData();
  const webSession = getStoredWebSessionToken();
  const res = await fetch(`${API_BASE}${path}`, {
    ...init,
    headers: {
      "content-type": "application/json",
      ...(tgInitData ? { "X-Telegram-Init-Data": tgInitData } : {}),
      ...(webSession ? { "X-LightFun-Session": webSession } : {}),
      ...(init?.headers || {}),
    },
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error((data as { error?: string }).error || `Request failed (${res.status})`);
  }
  return data as T;
}

export interface WebSessionStatus {
  address: string;
  accountFound: boolean;
  accountIndex: number;
  accountTradingMode?: number;
  availableUsdc: number;
  spotUsdc: number;
  totalAssetValue: number;
  apiKeyIndex: number;
  keyRegistered: boolean;
  sessionValid: boolean;
  readyToTrade: boolean;
  explorerUrl?: string;
}

export interface PreparedWebSessionAuth {
  intentId: string;
  mode: "CHANGE_PUB_KEY" | "LOGIN_CHALLENGE";
  address: string;
  accountIndex: number;
  apiKeyIndex: number;
  l1SignatureBody: string;
  expiresAt: number;
}

export interface VerifiedWebSession {
  sessionToken: string;
  expiresAt: number;
  address: string;
  accountIndex: number;
  apiKeyIndex: number;
  registered: boolean;
  txHash?: string;
}

export interface PreparedWebLaunch {
  intentId: string;
  launchId: string;
  creatorAddress: string;
  vaultMasterIndex: number;
  vaultSubaccountIndex: number;
  creationFeeUsdc: number;
  initialBuyUsdc: number;
  totalUsdc: number;
  transferFeeUsdc: number;
  chainId: number;
  l1SignatureBody: string;
  expiresAt: number;
}

export interface PreparedWebCoreRoute {
  intentId: string;
  address: string;
  fromRoute: "PERPS" | "SPOT";
  toRoute: "PERPS" | "SPOT";
  accountIndex: number;
  amountUsdc: number;
  transferFeeUsdc: number;
  chainId: number;
  l1SignatureBody: string;
  expiresAt: number;
}

export interface HealthResponse {
  ok: boolean;
  service: string;
  ts: number;
  settlementMode?: string;
  creationFee?: number;
  vaultPool?: VaultPoolStatus;
  lighterSync: {
    source: string;
    perpsCount: number;
    spotsCount: number;
    wsConnected?: boolean;
    watchedMarkets?: number;
    candleMarketsCached?: number;
    lastSyncedAt: number;
    lastError: string | null;
  };
  evm: {
    configured: boolean;
    reachable: boolean;
    wsConnected?: boolean;
    backfilled?: boolean;
    chainId: number;
    latestBlock: number | null;
    tokensCount?: number;
    poolsCount?: number;
    tradesCount?: number;
    rpcUrl?: string;
    explorerUrl?: string;
    faucetUrl?: string;
    mode: string;
  };
}

export interface EvmIndexedToken {
  address: string;
  symbol: string;
  name: string;
  decimals: number;
  totalSupply: number;
  primaryPool?: string;
  priceUsd: number | null;
  priceQuote?: number | null;
  quoteSymbol?: string;
  marketCapUsd: number | null;
  liquidityUsd: number;
  change24hPct: number;
  volume24hUsd: number;
  buys24h: number;
  sells24h: number;
  tradesTotal: number;
  holdersCount: number;
  top10Pct: number;
  isQuoteAsset: boolean;
  createdBlock: number;
  createdAt: number;
  lastTradeAt: number;
  explorerUrl: string;
}

export interface EvmIndexedPool {
  address: string;
  dexType: string;
  factory?: string;
  token0: string;
  token0Symbol: string;
  token1: string;
  token1Symbol: string;
  feeBps: number;
  reserve0: number;
  reserve1: number;
  liquidityUsd: number;
  price0Usd?: number | null;
  price1Usd?: number | null;
  explorerUrl: string;
}

export interface EvmTokenDetailResponse {
  token: EvmIndexedToken;
  pools: EvmIndexedPool[];
}

export interface EvmIndexedTrade {
  id: string;
  txHash: string;
  logIndex: number;
  blockNumber: number;
  timestamp: number;
  poolAddress: string;
  tokenAddress: string;
  quoteSymbol: string;
  side: "BUY" | "SELL";
  trader: string;
  amountToken: number;
  amountQuote: number;
  amountUsd: number;
  priceUsd: number;
  priceQuote: number;
  explorerUrl: string;
}

export interface EvmIndexedCandle {
  t: number;
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
  n: number;
}

export interface EvmIndexedHolder {
  rank: number;
  address: string;
  balance: number;
  sharePct: number;
  isPool: boolean;
  explorerUrl: string;
}

export interface EvmIndexedTrader {
  rank: number;
  address: string;
  boughtTokens: number;
  boughtUsd: number;
  buyCount: number;
  soldTokens: number;
  soldUsd: number;
  sellCount: number;
  remainingTokens: number;
  avgBuyPriceUsd: number;
  realizedPnlUsd: number;
  unrealizedPnlUsd: number;
  totalPnlUsd: number;
  totalVolumeUsd: number;
  lastTradeAt: number;
  explorerUrl: string;
}

export interface EvmPublicConfig {
  chainId: number;
  networkName: string;
  rpcUrl: string;
  explorerUrl: string;
  faucetUrl: string;
  wethAddress: string;
  wusdcAddress: string;
  factoryAddress: string;
  migratorContract: string;
  swapRouterContract: string;
  migratorAddress?: string;
  migratorBalanceEth: number;
  migrationReady: boolean;
  defaultPoolEth: number;
  adminWallets: string[];
}

export interface MigrateEvmResponse {
  launch: LaunchDetail;
  evmTokenAddress: string;
  evmPoolAddress: string;
  migrationTxHash: string;
  holdersMigrated: number;
  poolEthUsed: number;
  tokenExplorerUrl: string;
  txExplorerUrl: string;
}

export interface LaunchListItem extends LaunchToken {
  livePerpTelemetry: LivePerpTelemetry | null;
}

export interface LaunchPortfolioPosition {
  launchId: string;
  symbol: string;
  name: string;
  mode: string;
  realm: string;
  evmTokenAddress: string;
  balance: number;
  priceUsdc: number;
  marketCapUsdc: number;
  valueUsdc: number;
  avgEntryPriceUsdc: number;
  costBasisUsdc: number;
  boughtUsdc: number;
  soldUsdc: number;
  realizedPnlUsdc: number;
  unrealizedPnlUsdc: number;
  unrealizedPnlPct: number;
  claimableRewardUsdc: number;
  claimableRewardUnits: number;
  rewardSymbol: string;
  gradPct: number;
  graduated: boolean;
}

export interface WalletOverviewResponse {
  address: string;
  lighterCore: {
    tradingUsdc: number;
    totalCoreUsdc: number;
    coreTokensValue: number;
    onChain: {
      found: boolean;
      source: string;
      accountIndex: number;
      availableUsdc: number;
      collateralUsdc: number;
      totalAssetValue: number;
    };
  };
  lighterEvm: {
    tradingUsdc: number;
    totalEvmUsdc: number;
    evmTokensValue: number;
    onChain: {
      reachable: boolean;
      eth: number;
      wUsdc: number;
    };
  };
  totalPositionsUsdc: number;
  totalUnrealizedPnl: number;
  totalRealizedPnl: number;
  totalClaimableUsdc: number;
  totalNetWorthUsdc: number;
  openOrdersCount: number;
  positions?: LaunchPortfolioPosition[];
}

export const api = {
  health: () => request<HealthResponse>("/api/health"),
  devnetInfo: () => request<HealthResponse["evm"]>("/api/devnet/info"),

  evmTokens: (params?: { search?: string; sort?: string }) => {
    const sp = new URLSearchParams();
    if (params?.search) sp.set("search", params.search);
    if (params?.sort) sp.set("sort", params.sort);
    const qs = sp.toString();
    return request<{ chainId?: number; count?: number; items: EvmIndexedToken[] }>(
      `/api/evm/tokens${qs ? `?${qs}` : ""}`,
    );
  },

  evmTokenDetail: (address: string) =>
    request<EvmTokenDetailResponse>(`/api/evm/tokens/${encodeURIComponent(address)}`),

  evmTokenTrades: (address: string, limit = 100) =>
    request<{ items: EvmIndexedTrade[] }>(
      `/api/evm/tokens/${encodeURIComponent(address)}/trades?limit=${limit}`,
    ),

  evmTokenCandles: (
    address: string,
    tf: "1m" | "5m" | "15m" | "1h" | "4h" | "1d" = "15m",
    limit = 500,
    endTs?: number,
  ) => {
    const sp = new URLSearchParams({
      tf,
      limit: String(limit),
    });
    if (typeof endTs === "number" && Number.isFinite(endTs) && endTs > 0) {
      sp.set("endTs", String(Math.floor(endTs)));
    }
    return request<{ tf: string; items: EvmIndexedCandle[] }>(
      `/api/evm/tokens/${encodeURIComponent(address)}/candles?${sp.toString()}`,
    );
  },

  evmTokenHolders: (address: string, limit = 50) =>
    request<{ items: EvmIndexedHolder[] }>(
      `/api/evm/tokens/${encodeURIComponent(address)}/holders?limit=${limit}`,
    ),

  evmTokenTraders: (address: string, sort: "pnl" | "volume" = "pnl", limit = 50) =>
    request<{ items: EvmIndexedTrader[] }>(
      `/api/evm/tokens/${encodeURIComponent(address)}/traders?sort=${sort}&limit=${limit}`,
    ),

  markets: (params?: { type?: "perp" | "spot"; category?: string; search?: string }) => {
    const sp = new URLSearchParams();
    if (params?.type) sp.set("type", params.type);
    if (params?.category) sp.set("category", params.category);
    if (params?.search) sp.set("search", params.search);
    const qs = sp.toString();
    return request<{
      status: HealthResponse["lighterSync"];
      perps: LighterPerpMarket[];
      spots: LighterSpotMarket[];
    }>(`/api/markets${qs ? `?${qs}` : ""}`);
  },

  marketCandles: async (
    marketId: number,
    resolution: "1m" | "5m" | "15m" | "1h" | "4h" | "1d",
    countBack = 300,
    endTs?: number,
  ): Promise<LighterCandle[]> => {
    const sp = new URLSearchParams({
      resolution,
      countBack: String(countBack),
    });
    if (typeof endTs === "number" && Number.isFinite(endTs) && endTs > 0) {
      sp.set("endTs", String(Math.floor(endTs)));
    }
    const res = await fetch(
      `${API_BASE}/api/markets/${encodeURIComponent(String(marketId))}/candles?${sp.toString()}`,
    );
    if (!res.ok) {
      throw new Error(`Candles request failed (${res.status})`);
    }
    const data = (await res.json()) as { candles?: LighterCandle[] };
    return Array.isArray(data.candles) ? data.candles : [];
  },

  marketCandlesBundle: async (
    marketId: number,
    countBack = 400,
  ): Promise<Partial<Record<"1m" | "5m" | "15m" | "1h" | "4h" | "1d", LighterCandle[]>>> => {
    const res = await fetch(
      `${API_BASE}/api/markets/${encodeURIComponent(String(marketId))}/candles/bundle?countBack=${encodeURIComponent(String(countBack))}`,
    );
    if (!res.ok) {
      throw new Error(`Candles bundle failed (${res.status})`);
    }
    const data = (await res.json()) as {
      timeframes?: Partial<Record<"1m" | "5m" | "15m" | "1h" | "4h" | "1d", LighterCandle[]>>;
    };
    return data.timeframes ?? {};
  },

  marketDetail: (marketId: number) =>
    request<{
      marketId: number;
      kind: "PERP" | "SPOT";
      perp: LighterPerpMarket | null;
      spot: LighterSpotMarket | null;
      orderBook: OrderBookSnapshot;
      trades: MarketTrade[];
    }>(`/api/markets/${encodeURIComponent(String(marketId))}`),

  corePortfolio: (address: string) =>
    request<CorePortfolio>(`/api/core/portfolio/${encodeURIComponent(address)}`),

  coreOrder: (body: {
    address: string;
    marketId: number;
    marketKind?: "PERP" | "SPOT";
    side: "LONG" | "SHORT" | "BUY" | "SELL";
    orderType?: "MARKET" | "LIMIT";
    amountUsd?: number;
    sizeBase?: number;
    price?: number;
    leverage?: number;
    marginMode?: "CROSS" | "ISOLATED";
    reduceOnly?: boolean;
  }) =>
    request<{ order: CoreOrderRecord; portfolio: CorePortfolio }>("/api/core/order", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  coreUpdateLeverage: (body: {
    address: string;
    marketId: number;
    leverage: number;
    marginMode: "CROSS" | "ISOLATED";
  }) =>
    request<{ ok: boolean; txHash: string; appliedOnChain: boolean }>("/api/core/leverage", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  coreUpdateAccountMode: (body: { address: string; mode: "UNIFIED" | "STANDARD" }) =>
    request<{
      ok: boolean;
      txHash: string;
      accountTradingMode: number;
      appliedOnChain: boolean;
      portfolio?: CorePortfolio;
    }>("/api/core/account-mode", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  coreClose: (body: {
    address: string;
    marketId: number;
    marketKind: "PERP" | "SPOT";
    pct: number;
  }) =>
    request<{ order: CoreOrderRecord; portfolio: CorePortfolio }>("/api/core/close", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  coreSetTpSl: (body: {
    address: string;
    marketId: number;
    tpPrice?: number;
    slPrice?: number;
  }) =>
    request<{ ok: boolean; orders: import("@lighter-pad/shared").CoreTpSlOrder[]; portfolio: CorePortfolio }>(
      "/api/core/tpsl",
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    ),

  coreCancelTpSl: (body: { address: string; orderId: string }) =>
    request<{ ok: boolean; portfolio: CorePortfolio }>("/api/core/tpsl/cancel", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  bridgeNetworks: () =>
    request<{
      networks: DepositNetwork[];
      l1BridgeContract: string;
      evmInteropMgr: string;
      evmChainId: number;
      wUsdcAddress: string;
    }>("/api/bridge/networks"),

  bridgeDepositIntent: (body: { chainId: string; fromAddress: string; amountUsdc: number }) =>
    request<DepositIntentResult>("/api/bridge/deposit-intent", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  webSessionStatus: (address: string) =>
    request<WebSessionStatus>(`/api/web/session/status?address=${encodeURIComponent(address)}`),

  prepareWebSession: (address: string) =>
    request<PreparedWebSessionAuth>("/api/web/session/prepare", {
      method: "POST",
      body: JSON.stringify({ address }),
    }),

  verifyWebSession: (body: { intentId: string; address: string; l1Sig: string }) =>
    request<VerifiedWebSession>("/api/web/session/verify", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  bridgeCoreRoute: (body: {
    address: string;
    fromRoute: "PERPS" | "SPOT";
    toRoute: "PERPS" | "SPOT";
    amountUsdc: number;
  }) =>
    request<{ txHash: string; executionMode: string; amountUsdc: number; feeUsdc: number }>(
      "/api/bridge/core-route",
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    ),

  prepareCoreRoute: (body: {
    address: string;
    fromRoute: "PERPS" | "SPOT";
    toRoute: "PERPS" | "SPOT";
    amountUsdc: number;
  }) =>
    request<PreparedWebCoreRoute>("/api/bridge/core-route/prepare", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  submitSignedCoreRoute: (body: { intentId: string; l1Sig: string }) =>
    request<{ txHash: string; executionMode: string; amountUsdc: number; feeUsdc: number }>(
      "/api/bridge/core-route/submit",
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    ),

  bridgeWithdrawL1: (body: { address: string; route: "PERPS" | "SPOT"; amountUsdc: number }) =>
    request<{ txHash: string; executionMode: string }>("/api/bridge/withdraw-l1", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  listLaunches: (params?: { mode?: LaunchMode | "ALL"; search?: string; sort?: string }) => {
    const sp = new URLSearchParams();
    if (params?.mode && params.mode !== "ALL") sp.set("mode", params.mode);
    if (params?.search) sp.set("search", params.search);
    if (params?.sort) sp.set("sort", params.sort);
    const qs = sp.toString();
    return request<{ items: LaunchListItem[] }>(`/api/launches${qs ? `?${qs}` : ""}`);
  },

  getLaunch: (id: string) => request<LaunchDetail>(`/api/launches/${encodeURIComponent(id)}`),

  createLaunch: (body: CreateLaunchInput) =>
    request<LaunchDetail>("/api/launches", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  prepareLaunch: (body: CreateLaunchInput) =>
    request<PreparedWebLaunch>("/api/launches/prepare", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  submitSignedLaunch: (body: { intentId: string; l1Sig: string }) =>
    request<LaunchDetail>("/api/launches/submit", {
      method: "POST",
      body: JSON.stringify(body),
    }),

  quote: (id: string, side: "BUY" | "SELL", amount: number) =>
    request<QuoteResult>(
      `/api/launches/${encodeURIComponent(id)}/quote?side=${side}&amount=${encodeURIComponent(String(amount))}`,
    ),

  trade: (id: string, body: TradeRequestInput) =>
    request<{ trade: LaunchTrade; launch: LaunchDetail }>(`/api/launches/${encodeURIComponent(id)}/trade`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  prepareTrade: (id: string, body: { traderAddress: string; amountUsdc: number }) =>
    request<PreparedWebTrade>(`/api/launches/${encodeURIComponent(id)}/trade/prepare`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  submitSignedTrade: (
    id: string,
    body: { intentId: string; l1Sig?: string; signedTxInfo?: string },
  ) =>
    request<{ trade: LaunchTrade; launch: LaunchDetail }>(
      `/api/launches/${encodeURIComponent(id)}/trade/submit`,
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    ),

  migrationSnapshot: (id: string) =>
    request<EvmMigrationSnapshot>(`/api/launches/${encodeURIComponent(id)}/migration-snapshot`),

  evmConfig: () => request<EvmPublicConfig>("/api/evm/config"),

  migrateLaunchToEvm: (
    id: string,
    body: { callerAddress: string; signature?: string; timestamp?: number; poolEth?: number },
  ) =>
    request<MigrateEvmResponse>(`/api/launches/${encodeURIComponent(id)}/migrate-evm`, {
      method: "POST",
      body: JSON.stringify(body),
    }),

  vaultsStatus: () => request<VaultPoolStatus>("/api/vaults/status"),

  claimRewards: (id: string, holderAddress: string) =>
    request<{
      claimedUsdc: number;
      claimedUnits: number;
      rewardSymbol: string;
      txHash: string;
    }>(`/api/launches/${encodeURIComponent(id)}/rewards/claim`, {
      method: "POST",
      body: JSON.stringify({ holderAddress }),
    }),

  walletBalances: (address: string) =>
    request<WalletOverviewResponse>(`/api/wallets/${encodeURIComponent(address)}/balances`),

  bridgeUsdc: (address: string, fromRealm: "LIGHTER_CORE" | "LIGHTER_EVM", toRealm: "LIGHTER_CORE" | "LIGHTER_EVM", amountUsdc: number) =>
    request<{ wallet: WalletOverviewResponse }>(`/api/wallets/${encodeURIComponent(address)}/bridge`, {
      method: "POST",
      body: JSON.stringify({ fromRealm, toRealm, amountUsdc }),
    }),
};
