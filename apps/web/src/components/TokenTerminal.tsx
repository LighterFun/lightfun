import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  PERP_CYCLE_MS,
  PERP_FIRST_OPEN_MIN_USDC,
  REWARDS_CYCLE_MS,
  REWARDS_DROP_MIN_USDC,
  type LaunchDetail,
  type QuoteResult,
  type TopTrader,
} from "@lighter-pad/shared";
import { ArrowLeft, ExternalLink } from "lucide-react";
import { api, type EvmPublicConfig, type WalletOverviewResponse } from "../lib/api";
import { topicStream } from "../lib/stream";
import { ensureWebTradingSession, hasTelegramWebAppAuth, personalSign } from "../lib/webWallet";
import {
  fmtAgo,
  fmtChange24h,
  fmtCountdown,
  fmtNum,
  fmtPanelUsd,
  fmtPctInt,
  fmtSignedUsdcInt,
  fmtUsd,
  fmtUsdcInt,
  lighterExplorerTxUrl,
  shortAddr,
  shortTraderAddr,
} from "../lib/format";
import { AmountScrubInput, formatScrubAmount } from "./AmountScrubInput";
import { DotMatrixIcon } from "./DotMatrixIcon";
import { HeaderOledWave } from "./HeaderOledWave";
import { LedProgressBar } from "./LedProgressBar";
import { PixelEmblem } from "./PixelEmblem";
import {
  PnLCardModal,
  PnLShareIcon,
  prefetchPnLCard,
  type PnLCardModalTarget,
} from "./PnLCardModal";
import type { ToastKind } from "./ToastStack";
import { TradingViewChart, type ChartSource } from "./TradingViewChart";

interface TokenTerminalProps {
  launchId: string;
  walletAddress: string | null;
  isLiveCore?: boolean;
  needsEnableTrading?: boolean;
  enablingTrading?: boolean;
  onEnableTrading?: () => void;
  onConnectWallet: () => void;
  onOpenBridge?: () => void;
  onOpenEvmToken?: (address: string) => void;
  onBack: () => void;
  onToast: (text: string, kind?: ToastKind) => void;
}

type BottomTab =
  | "TRADES"
  | "HOLDERS"
  | "TOP_TRADERS"
  | "USER_BALANCES"
  | "USER_POSITIONS"
  | "USER_TRADES";

interface TokenSocialLink {
  key: "website" | "twitter";
  label: string;
  href: string;
}

const TokenSocialSvg: React.FC<{ kind: TokenSocialLink["key"] }> = ({ kind }) => {
  if (kind === "website") {
    return (
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth={1.65}
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
        className="w-[20px] h-[20px] block"
      >
        <circle cx="12" cy="12" r="9.5" />
        <ellipse cx="12" cy="12" rx="4.75" ry="9.5" />
        <line x1="2.5" y1="12" x2="21.5" y2="12" />
        <line x1="12" y1="2.5" x2="12" y2="21.5" />
        <path d="M4.2 7.3C6.5 8.5 9.1 9.1 12 9.1s5.5-.6 7.8-1.8" />
        <path d="M4.2 16.7C6.5 15.5 9.1 14.9 12 14.9s5.5.6 7.8 1.8" />
      </svg>
    );
  }
  return (
    <svg
      viewBox="0 0 16 16"
      fill="currentColor"
      aria-hidden="true"
      className="w-[18px] h-[18px] block"
    >
      <path d="M12.6 0.75h2.454l-5.36 6.142L16 15.25h-4.937l-3.867 -5.07 -4.425 5.07H0.316l5.733 -6.57L0 0.75h5.063l3.495 4.633L12.601 0.75Zm-0.86 13.028h1.36L4.323 2.145H2.865z" />
    </svg>
  );
};

function normalizeWebsiteUrl(raw?: string | null): string | null {
  const trimmed = raw?.trim() || "";
  if (!trimmed || trimmed === "#") return null;
  const candidate = /^https?:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`;
  try {
    const parsed = new URL(candidate);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
    return parsed.toString();
  } catch {
    return null;
  }
}

function normalizeTwitterUrl(raw?: string | null): string | null {
  const trimmed = raw?.trim() || "";
  if (!trimmed || trimmed === "#") return null;
  if (trimmed.startsWith("@")) {
    const handle = trimmed.slice(1).trim();
    return handle ? `https://x.com/${handle}` : null;
  }
  if (/^https?:\/\//i.test(trimmed)) {
    try {
      const parsed = new URL(trimmed);
      if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
      return parsed.toString();
    } catch {
      return null;
    }
  }
  if (/^(?:www\.)?(?:x\.com|twitter\.com)\//i.test(trimmed)) {
    return `https://${trimmed}`;
  }
  const cleanHandle = trimmed.replace(/^\/+/, "");
  return cleanHandle ? `https://x.com/${cleanHandle}` : null;
}

/**
 * Left-to-right feathered gradient bar behind trade Value cells.
 * Uses a log-saturating curve anchored at $5,000 so $5K trades already fill
 * almost the entire column (no waiting for $1M whale buys to show a big bar),
 * while smaller trades ($10-$2.5K) step up cleanly and whale trades ($10K+)
 * gain extra density without squashing normal trades.
 */
function tradeValueCellStyle(usdcAmount: number, side: "BUY" | "SELL"): React.CSSProperties {
  const usd = Math.max(0, Number.isFinite(usdcAmount) ? usdcAmount : 0);
  const REF_FULL_USD = 5000;
  const KNEE_USD = 140;
  const MAX_BAR_PX = 152;
  const MIN_BAR_PX = 30;
  const norm = Math.min(1, Math.log1p(usd / KNEE_USD) / Math.log1p(REF_FULL_USD / KNEE_USD));
  const endPx = MIN_BAR_PX + norm * (MAX_BAR_PX - MIN_BAR_PX);

  const whaleBoost =
    usd > REF_FULL_USD
      ? Math.min(1, Math.log1p((usd - REF_FULL_USD) / 4000) / Math.log1p(45000 / 4000))
      : 0;
  const holdPx = endPx * (0.56 + whaleBoost * 0.18);
  const peakAlpha = (side === "BUY" ? 0.24 : 0.26) + whaleBoost * 0.08;
  const midAlpha = peakAlpha * 0.62;
  const rgb = side === "BUY" ? "46, 229, 157" : "233, 68, 90";

  return {
    backgroundImage: `linear-gradient(90deg, rgba(${rgb}, ${peakAlpha.toFixed(3)}) 0px, rgba(${rgb}, ${midAlpha.toFixed(3)}) ${holdPx.toFixed(1)}px, rgba(${rgb}, 0) ${endPx.toFixed(1)}px)`,
  };
}

function resolveTraderPnl(
  tr: TopTrader,
  priceUsdc: number,
  recentTrades: LaunchDetail["recentTrades"],
): { realized: number; unrealized: number } {
  if (
    typeof tr.realizedPnlUsdc === "number" &&
    Number.isFinite(tr.realizedPnlUsdc) &&
    typeof tr.unrealizedPnlUsdc === "number" &&
    Number.isFinite(tr.unrealizedPnlUsdc)
  ) {
    return { realized: tr.realizedPnlUsdc, unrealized: tr.unrealizedPnlUsdc };
  }

  const currentValue = tr.currentBalance * priceUsdc;
  if (tr.currentBalance <= 1e-9) {
    return { realized: tr.soldUsdc - tr.boughtUsdc, unrealized: 0 };
  }
  if (tr.soldUsdc <= 1e-9) {
    return { realized: 0, unrealized: currentValue - tr.boughtUsdc };
  }

  const addrLower = tr.address.toLowerCase();
  let boughtTokens = 0;
  let soldTokens = 0;
  for (const t of recentTrades) {
    if (t.traderAddress.toLowerCase() !== addrLower) continue;
    if (t.side === "BUY") boughtTokens += t.tokenAmount;
    else soldTokens += t.tokenAmount;
  }

  let soldCostBasis = 0;
  if (boughtTokens > 0 && soldTokens > 0) {
    soldCostBasis = Math.min(tr.boughtUsdc, (soldTokens / boughtTokens) * tr.boughtUsdc);
  } else if (tr.soldUsdc + currentValue > 0) {
    soldCostBasis = tr.boughtUsdc * (tr.soldUsdc / (tr.soldUsdc + currentValue));
  }
  const heldCostBasis = Math.max(0, tr.boughtUsdc - soldCostBasis);
  return {
    realized: tr.soldUsdc - soldCostBasis,
    unrealized: currentValue - heldCostBasis,
  };
}

function pnlColorClass(n: number): string {
  const whole = Math.round(n);
  if (whole > 0) return "text-[#2ee59d]";
  if (whole < 0) return "text-[#e9445a]";
  return "text-[#7e8192]";
}

export const TokenTerminal: React.FC<TokenTerminalProps> = ({
  launchId,
  walletAddress,
  isLiveCore = true,
  needsEnableTrading = false,
  enablingTrading = false,
  onEnableTrading,
  onConnectWallet,
  onOpenBridge,
  onOpenEvmToken,
  onBack,
  onToast,
}) => {
  const [detail, setDetail] = useState<LaunchDetail | null>(null);
  const [evmCfg, setEvmCfg] = useState<EvmPublicConfig | null>(null);
  const [migrating, setMigrating] = useState(false);
  const [loading, setLoading] = useState(true);
  const [side, setSide] = useState<"BUY" | "SELL">("BUY");
  const [amount, setAmount] = useState("250");
  const [sliderPct, setSliderPct] = useState(0);
  const [quote, setQuote] = useState<QuoteResult | null>(null);
  const [bottomTab, setBottomTab] = useState<BottomTab>("TRADES");
  const [chartSource, setChartSource] = useState<ChartSource>("token");
  const [busy, setBusy] = useState(false);
  const [claimingRewards, setClaimingRewards] = useState(false);
  const [freshTradeIds, setFreshTradeIds] = useState<Set<string>>(new Set());
  const [bottomHeight, setBottomHeight] = useState<number>(() => {
    const saved = Number(localStorage.getItem("lighterpad_bottom_height"));
    return Number.isFinite(saved) && saved >= 120 && saved <= 700 ? saved : 250;
  });
  const [isResizingBottom, setIsResizingBottom] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [walletOv, setWalletOv] = useState<WalletOverviewResponse | null>(null);
  const [pnlModalTarget, setPnlModalTarget] = useState<PnLCardModalTarget | null>(null);

  const loadWalletOverview = () => {
    if (!walletAddress) {
      setWalletOv(null);
      return;
    }
    api.walletBalances(walletAddress).then(setWalletOv).catch(() => {});
  };

  useEffect(() => {
    loadWalletOverview();
  }, [walletAddress]);

  useEffect(() => {
    api.evmConfig().then(setEvmCfg).catch(() => {});
  }, []);

  const isCoreSettled = detail?.settlementMode === "CORE_DIRECT";

  const activeRealmUsdc = useMemo(() => {
    if (!walletOv) return 0;
    if (isCoreSettled) {
      return walletOv.lighterCore.tradingUsdc;
    }
    return walletOv.lighterEvm.tradingUsdc;
  }, [walletOv, isCoreSettled]);

  useEffect(() => {
    const t = setInterval(() => setNowMs(Date.now()), 1_000);
    return () => clearInterval(t);
  }, []);

  const leftPaneRef = useRef<HTMLDivElement | null>(null);
  const seenTradesRef = useRef<Set<string>>(new Set());
  const tradesInitializedRef = useRef(false);

  const startResizeBottom = (e: React.PointerEvent<HTMLDivElement>) => {
    e.preventDefault();
    const startY = e.clientY;
    const startHeight = bottomHeight;
    const prevCursor = document.body.style.cursor;
    const prevSelect = document.body.style.userSelect;
    document.body.style.cursor = "row-resize";
    document.body.style.userSelect = "none";
    setIsResizingBottom(true);

    let latestHeight = startHeight;

    const onMove = (ev: PointerEvent) => {
      const containerH = leftPaneRef.current?.clientHeight ?? window.innerHeight - 84;
      const maxH = Math.max(180, containerH - 210);
      const next = Math.round(Math.min(maxH, Math.max(110, startHeight + (startY - ev.clientY))));
      latestHeight = next;
      setBottomHeight(next);
    };

    const onUp = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onUp);
      document.body.style.cursor = prevCursor;
      document.body.style.userSelect = prevSelect;
      setIsResizingBottom(false);
      localStorage.setItem("lighterpad_bottom_height", String(latestHeight));
    };

    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onUp);
  };

  const applyDetail = (d: LaunchDetail) => {
    if (!tradesInitializedRef.current) {
      tradesInitializedRef.current = true;
      seenTradesRef.current = new Set(d.recentTrades.map((t) => t.id));
    } else {
      const newlyAdded: string[] = [];
      for (const t of d.recentTrades) {
        if (!seenTradesRef.current.has(t.id)) {
          seenTradesRef.current.add(t.id);
          newlyAdded.push(t.id);
        }
      }
      if (newlyAdded.length > 0) {
        setFreshTradeIds((prev) => {
          const next = new Set(prev);
          for (const id of newlyAdded) next.add(id);
          return next;
        });
        setTimeout(() => {
          setFreshTradeIds((prev) => {
            const next = new Set(prev);
            for (const id of newlyAdded) next.delete(id);
            return next;
          });
        }, 700);
      }
    }
    setDetail(d);
  };

  const loadDetail = async () => {
    try {
      const d = await api.getLaunch(launchId);
      applyDetail(d);
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Load failed", "err");
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    tradesInitializedRef.current = false;
    seenTradesRef.current = new Set();
    setFreshTradeIds(new Set());
    setChartSource("token");
    setLoading(true);
    void loadDetail();
  }, [launchId]);

  useEffect(() => {
    const topics = ["launches"];
    if (walletAddress) {
      topics.push(`wallet:${walletAddress.toLowerCase()}`);
    }
    return topicStream.subscribe(topics, (parsed) => {
      const payload = parsed.payload as { launchId?: string } | undefined;
      if (
        (parsed.type === "TRADE_EXECUTED" || parsed.type === "REWARDS_CLAIMED") &&
        payload?.launchId === launchId
      ) {
        void loadDetail();
        loadWalletOverview();
      } else if (
        parsed.type === "BRIDGE_COMPLETED" ||
        parsed.type === "ORDER_FILLED" ||
        parsed.type === "WALLET_UPDATE" ||
        parsed.type === "CORE_ORDER"
      ) {
        loadWalletOverview();
        if (payload?.launchId === launchId) {
          void loadDetail();
        }
      }
    });
  }, [launchId, walletAddress]);

  useEffect(() => {
    const val = Number(amount);
    if (!detail || !Number.isFinite(val) || val <= 0) {
      setQuote(null);
      return;
    }
    const t = setTimeout(() => {
      api
        .quote(detail.id, side, val)
        .then(setQuote)
        .catch(() => setQuote(null));
    }, 90);
    return () => clearTimeout(t);
  }, [detail, side, amount]);

  const myHolder = useMemo(
    () =>
      detail?.topHolders.find(
        (h) => walletAddress && h.address.toLowerCase() === walletAddress.toLowerCase(),
      ) ?? null,
    [detail, walletAddress],
  );

  const myTrades = useMemo(
    () =>
      detail?.recentTrades.filter(
        (tr) => walletAddress && tr.traderAddress.toLowerCase() === walletAddress.toLowerCase(),
      ) ?? [],
    [detail, walletAddress],
  );

  const myTraderSummary = useMemo(
    () =>
      detail?.topTraders?.find(
        (tr) => walletAddress && tr.address.toLowerCase() === walletAddress.toLowerCase(),
      ) ?? null,
    [detail, walletAddress],
  );

  const nowMinute = Math.floor(nowMs / 60_000);
  const change24hRounded = useMemo(() => {
    if (!detail) return 0;
    const series = detail.priceSeries ?? [];
    if (series.length === 0) return 0;
    const cutoff = nowMinute * 60_000 - 24 * 60 * 60 * 1000;
    let refPoint = series[0];
    for (let i = 0; i < series.length; i++) {
      if (series[i].ts <= cutoff) {
        refPoint = series[i];
      } else {
        break;
      }
    }
    const refPrice = refPoint.priceUsdc;
    const current =
      detail.priceUsdc > 0 ? detail.priceUsdc : series[series.length - 1].priceUsdc;
    if (refPrice <= 0 || current <= 0) return 0;
    const pct = ((current - refPrice) / refPrice) * 100;
    const rounded = Math.round(pct * 10) / 10;
    return Object.is(rounded, -0) ? 0 : rounded;
  }, [detail, nowMinute]);

  const handleSliderChange = (pct: number) => {
    setSliderPct(pct);
    const maxRef = side === "BUY" ? activeRealmUsdc : (myHolder?.balance ?? 0);
    if (maxRef > 0) {
      setAmount(formatScrubAmount((maxRef * pct) / 100, side === "BUY"));
    } else {
      setAmount("0");
    }
  };

  const isMigratedToEvm = detail?.migrationStatus === "MIGRATED" && Boolean(detail.evmTokenAddress);
  const canMigrateToEvm = useMemo(() => {
    if (!walletAddress || !detail) return false;
    const w = walletAddress.toLowerCase();
    if (detail.creatorAddress.toLowerCase() === w) return true;
    return (evmCfg?.adminWallets ?? []).some((a) => a.toLowerCase() === w);
  }, [walletAddress, detail, evmCfg?.adminWallets]);

  const handleMigrateToEvm = async () => {
    if (!detail || !walletAddress || migrating) return;
    setMigrating(true);
    try {
      const ts = Date.now();
      const msg = `LightFun EVM Migration\nLaunch: ${detail.id}\nSymbol: ${detail.symbol}\nCaller: ${walletAddress}\nTimestamp: ${ts}`;
      const sig = await personalSign(walletAddress, msg);
      const res = await api.migrateLaunchToEvm(detail.id, {
        callerAddress: walletAddress,
        signature: sig,
        timestamp: ts,
      });
      if (res.launch) setDetail(res.launch);
      onToast(`Migrated ${detail.symbol} to EVM (${res.holdersMigrated} holders)`, "ok");
      if (res.evmTokenAddress && onOpenEvmToken) {
        onOpenEvmToken(res.evmTokenAddress);
      }
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Migration failed", "err");
    } finally {
      setMigrating(false);
    }
  };

  const handleTrade = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!detail) return;
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    const val = Number(amount);
    if (!Number.isFinite(val) || val <= 0) return;

    setBusy(true);
    try {
      const useSignedWebFlow =
        isLiveCore && detail.settlementMode === "CORE_DIRECT" && !hasTelegramWebAppAuth();

      let res: { trade: LaunchDetail["recentTrades"][number]; launch: LaunchDetail };
      if (useSignedWebFlow) {
        await ensureWebTradingSession(walletAddress);
        if (side === "BUY") {
          const prep = await api.prepareTrade(detail.id, {
            traderAddress: walletAddress,
            amountUsdc: val,
          });
          const l1Sig = await personalSign(walletAddress, prep.l1SignatureBody);
          res = await api.submitSignedTrade(detail.id, {
            intentId: prep.intentId,
            l1Sig,
          });
        } else {
          res = await api.trade(detail.id, {
            traderAddress: walletAddress,
            side,
            amount: val,
            maxSlippageBps: 500,
          });
        }
      } else {
        res = await api.trade(detail.id, {
          traderAddress: walletAddress,
          side,
          amount: val,
          maxSlippageBps: 500,
        });
      }
      applyDetail(res.launch);
      loadWalletOverview();
      onToast(
        `${side === "BUY" ? "Bought" : "Sold"} ${fmtNum(res.trade.tokenAmount)} ${detail.symbol} for ${fmtUsdcInt(res.trade.usdcAmount)}`,
        side === "BUY" ? "buy" : "sell",
      );
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Trade failed";
      onToast(msg, "err");
      if (onOpenBridge && msg.toLowerCase().includes("deposit")) {
        onOpenBridge();
      }
    } finally {
      setBusy(false);
    }
  };

  const handleClaimRewards = async () => {
    if (!detail) return;
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    setClaimingRewards(true);
    try {
      if (isLiveCore && detail.settlementMode === "CORE_DIRECT" && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
      }
      const res = await api.claimRewards(detail.id, walletAddress);
      void loadDetail();
      loadWalletOverview();
      onToast(
        `Claimed ${fmtUsd(res.claimedUsdc)} (${res.rewardSymbol})`,
        "ok",
      );
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Claim failed", "err");
    } finally {
      setClaimingRewards(false);
    }
  };

  if (loading || !detail) {
    return (
      <div className="h-full flex flex-col items-center justify-center gap-3 bg-[#06060c]">
        <DotMatrixIcon variant="disconnected" size={38} accentColor="#ffffff" />
        <span className="font-mono text-[11px] uppercase tracking-widest text-[#7e8192]">
          LOADING MARKET
        </span>
      </div>
    );
  }

  const gradPct = Math.min(
    100,
    (detail.realUsdcReserve / Math.max(1, detail.graduationTargetUsdc)) * 100,
  );
  const isGraduated = gradPct >= 100 || detail.graduated;
  const nearGrad = !isGraduated && gradPct >= 90;
  const tel = detail.livePerpTelemetry;
  const userTokenValueUsdc = myHolder ? myHolder.balance * detail.priceUsdc : 0;
  const positionsCount = walletAddress && myHolder && myHolder.balance > 0 ? 1 : 0;
  const modeAccent =
    detail.mode === "EVM_PERP_BACKED" ? "#3cffb2" : "#45f3ff";
  const modeInfoLabel = detail.perpBacking
    ? `${detail.perpBacking.direction} ${detail.perpBacking.leverage}x ${detail.perpBacking.symbol}`
    : detail.spotRewards
      ? `${detail.spotRewards.rewardSymbol} REWARDS`
      : null;

  const websiteHref = normalizeWebsiteUrl(detail.website);
  const twitterHref = normalizeTwitterUrl(detail.twitter);
  const socialLinks: TokenSocialLink[] = [];
  if (websiteHref) {
    socialLinks.push({
      key: "website",
      label: "Website",
      href: websiteHref,
    });
  }
  if (twitterHref) {
    socialLinks.push({
      key: "twitter",
      label: "X",
      href: twitterHref,
    });
  }

  return (
    <div className="h-full w-full flex flex-col lg:flex-row bg-[#06060c] overflow-hidden">
      {/* LEFT MAIN AREA: Unified Token Info Strip + Wide TradingView Chart + Resizable Market/User Bottom Tabs */}
      <div ref={leftPaneRef} className="flex-1 min-w-0 min-h-0 flex flex-col">
        {/* Commanding 68px Token Header Strip with Silk Diagonal OLED Wave behind 34px Market Cap */}
        <div className="relative h-[68px] border-b border-white/[0.07] bg-[#0b0c12] overflow-hidden shrink-0">
          <HeaderOledWave
            trend={change24hRounded > 0 ? "up" : change24hRounded < 0 ? "down" : "flat"}
          />

          <div className="relative z-10 h-full px-4 flex items-center justify-between gap-6 overflow-x-auto whitespace-nowrap">
            <div className="flex items-center gap-6">
              <div className="flex items-center gap-3 pr-5 border-r border-white/[0.08]">
                <button
                  type="button"
                  onClick={onBack}
                  className="p-1 -ml-1 text-[#8a8f9e] hover:text-white flex items-center justify-center transition-[color,transform] duration-150 hover:-translate-x-0.5 cursor-pointer shrink-0"
                  title="Back to Markets"
                >
                  <ArrowLeft className="w-[17px] h-[17px]" strokeWidth={1.85} />
                </button>

                <PixelEmblem
                  seedKey={detail.id}
                  imageUrl={detail.imageUrl}
                  alt={detail.symbol}
                  accentColor={modeAccent}
                  size={44}
                />

                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="font-mono text-[20px] font-bold text-white tracking-[-0.02em] leading-none">
                      {detail.symbol}
                    </span>
                    {modeInfoLabel && (
                      <span className="font-mono text-[11.5px] text-[#a7acbd] bg-white/[0.045] border border-white/[0.085] px-1.5 py-0.5 rounded-[2px] leading-none">
                        {modeInfoLabel}
                      </span>
                    )}
                  </div>
                  <div className="flex items-center gap-2 mt-1 leading-none">
                    <span className="text-[12.5px] text-[#8a8f9e]">{detail.name}</span>
                    {detail.masterAccountIndex && detail.masterAccountIndex > 0 && detail.vaultExplorerUrl && (
                      <a
                        href={detail.vaultExplorerUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="font-mono text-[10px] text-[#3cffb2] hover:text-white bg-[#3cffb2]/10 border border-[#3cffb2]/25 px-1.5 py-0.5 rounded-[2px] transition-colors"
                        title="Verify Bonding-Curve Reserve Vault on Lighter Explorer"
                      >
                        Vault #{detail.masterAccountIndex} ↗
                      </a>
                    )}
                    {detail.subaccountIndex && detail.subaccountIndex > 0 && detail.strategyExplorerUrl && (
                      <a
                        href={detail.strategyExplorerUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="font-mono text-[10px] text-[#45f3ff] hover:text-white bg-[#45f3ff]/10 border border-[#45f3ff]/25 px-1.5 py-0.5 rounded-[2px] transition-colors"
                        title="Verify Strategy Subaccount on Lighter Explorer"
                      >
                        Sub #{detail.subaccountIndex} ↗
                      </a>
                    )}
                  </div>
                </div>
              </div>

              <div className="flex items-center gap-7 font-mono tabular-nums">
                <div className="w-[78px] shrink-0">
                  <div className="text-[10.5px] tracking-[0.08em] text-[#6d7184] uppercase">
                    24h Change
                  </div>
                  <div
                    className={`text-[16px] font-semibold mt-0.5 leading-tight ${
                      change24hRounded > 0
                        ? "text-[#3cffb2]"
                        : change24hRounded < 0
                          ? "text-[#ff6678]"
                          : "text-[#8a8f9e]"
                    }`}
                  >
                    {fmtChange24h(change24hRounded)}
                  </div>
                </div>

                <div className="w-[88px] shrink-0">
                  <div className="text-[10.5px] tracking-[0.08em] text-[#6d7184] uppercase">
                    24h Volume
                  </div>
                  <div className="text-[16px] text-[#d5d8e2] font-semibold mt-0.5 leading-tight">
                    {fmtUsd(detail.volume24hUsdc, true)}
                  </div>
                </div>

                <div className="w-44 space-y-1.5">
                  <div className="flex items-center justify-between text-[10.5px]">
                    {isGraduated ? (
                      <span className="uppercase tracking-[0.08em] text-[#3cffb2] font-semibold">
                        GRADUATED
                      </span>
                    ) : (
                      <>
                        <span
                          className={`uppercase tracking-[0.08em] ${
                            nearGrad ? "text-[#3cffb2] font-semibold" : "text-[#6d7184]"
                          }`}
                        >
                          Graduation
                        </span>
                        <span
                          className={
                            gradPct >= 65
                              ? "text-[#3cffb2] font-semibold"
                              : "text-[#c7cbd6] font-medium"
                          }
                        >
                          {gradPct.toFixed(1)}%
                        </span>
                      </>
                    )}
                  </div>
                  <LedProgressBar
                    pct={gradPct}
                    cells={14}
                    stretch
                    cellHeight={6}
                    accent={gradPct >= 65 ? "#3cffb2" : "#45f3ff"}
                  />
                </div>

                {socialLinks.length > 0 && (
                  <div className="flex items-center gap-3 shrink-0">
                    {socialLinks.map((social) => (
                      <a
                        key={social.key}
                        href={social.href}
                        target="_blank"
                        rel="noopener noreferrer"
                        aria-label={social.label}
                        title={social.label}
                        className="inline-flex items-center justify-center p-1 text-[#8f95a6] hover:text-white transition-colors duration-150 active:scale-[0.94] cursor-pointer"
                      >
                        <TokenSocialSvg kind={social.key} />
                      </a>
                    ))}
                  </div>
                )}
              </div>
            </div>

            {/* Far Right Corner: 34px Solid White Market Cap (no label) */}
            <div className="flex items-center font-mono tabular-nums shrink-0 pl-4">
              <span
                className="text-[34px] font-bold text-white tracking-[-0.03em] leading-none [text-shadow:0_1px_10px_rgba(6,6,12,0.95),0_0_24px_rgba(6,6,12,0.88)]"
                title="Market Cap"
              >
                {fmtUsd(detail.marketCapUsdc, true)}
              </span>
            </div>
          </div>
        </div>

        {/* Full-Width TradingView Candlestick Chart (Token MCap/Price + Lighter Core Perp Switcher) */}
        <TradingViewChart
          launchId={detail.id}
          symbol={detail.symbol}
          points={detail.priceSeries}
          totalSupply={detail.totalSupply}
          currentMarketCap={detail.marketCapUsdc}
          currentPrice={detail.priceUsdc}
          source={chartSource}
          onSourceChange={setChartSource}
          perpBacking={
            detail.perpBacking
              ? {
                  marketId: detail.perpBacking.marketId,
                  symbol: detail.perpBacking.symbol,
                  direction: detail.perpBacking.direction,
                  leverage: detail.perpBacking.leverage,
                  hasPosition:
                    detail.perpBacking.collateralUsdc > 0 && !detail.perpBacking.liquidatedInCycle,
                  isLiquidated: Boolean(
                    detail.perpBacking.liquidatedInCycle ||
                      detail.perpBacking.phase === "LIQUIDATED",
                  ),
                  collateralUsdc: detail.perpBacking.collateralUsdc,
                  notionalUsdc: detail.perpBacking.notionalUsdc,
                  entryPrice: tel?.entryPrice ?? detail.perpBacking.entryPrice,
                  markPrice: tel?.currentMarkPrice ?? 0,
                  liquidationPrice: tel?.liquidationPriceUsdc ?? 0,
                  unrealizedPnlUsdc: tel?.unrealizedPnlUsdc ?? 0,
                  roePct:
                    detail.perpBacking.collateralUsdc > 0 && tel
                      ? (tel.unrealizedPnlUsdc / detail.perpBacking.collateralUsdc) * 100
                      : 0,
                }
              : null
          }
        />

        {/* Bottom Fused Panel (Vertically Resizable via Top Hairline): Token Activity Tabs | Connected Wallet Tabs */}
        <div
          style={{ height: bottomHeight }}
          className="relative border-t border-white/[0.07] bg-[#08090e] flex flex-col shrink-0"
        >
          {/* Invisible 8px Drag Hit Zone keeping the exact same 1px hairline visual */}
          <div
            role="separator"
            aria-orientation="horizontal"
            aria-label="Resize trades panel"
            onPointerDown={startResizeBottom}
            onDoubleClick={() => {
              setBottomHeight(250);
              localStorage.setItem("lighterpad_bottom_height", "250");
            }}
            className="group absolute -top-[4px] inset-x-0 h-[8px] z-20 cursor-row-resize flex items-center"
          >
            <span
              className={`w-full h-[1px] transition-colors ${
                isResizingBottom
                  ? "bg-[#45f3ff]"
                  : "bg-transparent group-hover:bg-[#45f3ff]/60"
              }`}
            />
          </div>

          <div className="h-10 px-4 border-b border-white/[0.06] flex items-center gap-5 text-[13.5px] overflow-x-auto whitespace-nowrap shrink-0">
            {/* Group 1: Token Activity */}
            {(
              [
                { id: "TRADES", label: "Trades", count: null },
                { id: "HOLDERS", label: "Holders", count: detail.topHolders.length },
                { id: "TOP_TRADERS", label: "Top Traders", count: null },
              ] as const
            ).map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setBottomTab(t.id)}
                className={`h-10 inline-flex items-center gap-1.5 border-b-2 transition-colors cursor-pointer ${
                  bottomTab === t.id
                    ? "border-white text-white font-semibold"
                    : "border-transparent text-[#8a8f9e] hover:text-white"
                }`}
              >
                <span>{t.label}</span>
                {t.count !== null && (
                  <span className="text-[12.5px] font-normal text-[#64697c] tabular-nums">
                    {t.count}
                  </span>
                )}
              </button>
            ))}

            {/* Visual Separator between Token Tabs & Connected Wallet Tabs */}
            <span className="h-4 w-[1px] bg-white/15 mx-0.5 shrink-0" />

            {/* Group 2: Connected Wallet */}
            {(
              [
                { id: "USER_BALANCES", label: "Balances", count: null },
                { id: "USER_POSITIONS", label: "Positions", count: positionsCount },
                { id: "USER_TRADES", label: "Trade History", count: null },
              ] as const
            ).map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => setBottomTab(t.id)}
                className={`h-10 inline-flex items-center gap-1.5 border-b-2 transition-colors cursor-pointer ${
                  bottomTab === t.id
                    ? "border-[#45f3ff] text-white font-semibold"
                    : "border-transparent text-[#8a8f9e] hover:text-white"
                }`}
              >
                <span>{t.label}</span>
                {t.count !== null && (
                  <span className="text-[12.5px] font-normal text-[#64697c] tabular-nums">
                    {t.count}
                  </span>
                )}
              </button>
            ))}
          </div>

          <div className="flex-1 overflow-auto">
            {/* MARKET: TRADES */}
            {bottomTab === "TRADES" && (
              <table className="w-full min-w-[680px] table-fixed font-mono text-[13px] tabular-nums text-left">
                <colgroup>
                  <col className="w-[13%]" />
                  <col className="w-[14%]" />
                  <col className="w-[18%]" />
                  <col className="w-[16%]" />
                  <col className="w-[17%]" />
                  <col className="w-[16%]" />
                  <col className="w-[6%]" />
                </colgroup>
                <thead>
                  <tr className="text-[12px] text-[#7e8192] border-b border-white/[0.05] text-left">
                    <th className="py-2 pl-4 pr-3 font-normal whitespace-nowrap">Time</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Side</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Value</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">{detail.symbol}</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">MCap</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Trader</th>
                    <th className="py-2 pl-3 pr-4 font-normal whitespace-nowrap text-right">Tx</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {detail.recentTrades.map((tr) => {
                    const isFresh = freshTradeIds.has(tr.id);
                    const txUrl = lighterExplorerTxUrl(tr.txHash, tr.explorerUrl);
                    return (
                      <tr
                        key={tr.id}
                        className={`hover:bg-white/[0.02] ${
                          isFresh
                            ? tr.side === "BUY"
                              ? "animate-trade-buy"
                              : "animate-trade-sell"
                            : ""
                        }`}
                      >
                        <td className="py-1.5 pl-4 pr-3 text-[#7e8192] whitespace-nowrap">
                          {fmtAgo(tr.createdAt)}
                        </td>
                        <td
                          className={`py-1.5 px-3 font-medium whitespace-nowrap ${
                            tr.side === "BUY" ? "text-[#2ee59d]" : "text-[#e9445a]"
                          }`}
                        >
                          {tr.side}
                        </td>
                        <td
                          style={tradeValueCellStyle(tr.usdcAmount, tr.side)}
                          className={`py-1.5 px-3 font-medium whitespace-nowrap ${
                            tr.side === "BUY" ? "text-[#2ee59d]" : "text-[#e9445a]"
                          }`}
                        >
                          {fmtUsdcInt(tr.usdcAmount)}
                        </td>
                        <td className="py-1.5 px-3 text-[#b4b7c5] whitespace-nowrap">
                          {fmtNum(tr.tokenAmount)}
                        </td>
                        <td className="py-1.5 px-3 text-[#b4b7c5] whitespace-nowrap">
                          {fmtUsd(tr.priceUsdc * detail.totalSupply, true)}
                        </td>
                        <td
                          className="py-1.5 px-3 text-[#7e8192] whitespace-nowrap"
                          title={tr.traderAddress}
                        >
                          {shortTraderAddr(tr.traderAddress)}
                        </td>
                        <td className="py-1.5 pl-3 pr-4 whitespace-nowrap text-right">
                          {txUrl ? (
                            <a
                              href={txUrl}
                              target="_blank"
                              rel="noopener noreferrer"
                              aria-label="View transaction on Lighter Explorer"
                              title={`View on Lighter Explorer: ${tr.txHash}`}
                              className="inline-flex items-center justify-center align-middle text-[#7e8192] hover:text-white transition-colors"
                            >
                              <ExternalLink className="w-3.5 h-3.5 shrink-0" strokeWidth={1.85} />
                            </a>
                          ) : (
                            <span className="text-[#4c5064]">—</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                  {detail.recentTrades.length === 0 && (
                    <tr>
                      <td colSpan={7} className="py-8 text-center text-[#7e8192]">
                        No trades yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            )}

            {/* MARKET: HOLDERS */}
            {bottomTab === "HOLDERS" && (
              <table className="w-full min-w-[620px] table-fixed font-mono text-[13px] tabular-nums text-left">
                <colgroup>
                  <col className="w-[54px]" />
                  <col className="w-[30%]" />
                  <col className="w-[27%]" />
                  <col />
                  <col className="w-[132px]" />
                </colgroup>
                <thead>
                  <tr className="text-[12px] text-[#7e8192] border-b border-white/[0.05] text-left">
                    <th className="py-2 pl-4 pr-3 font-normal whitespace-nowrap">#</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Holder</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Share</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Balance</th>
                    <th className="py-2 pl-3 pr-4 font-normal whitespace-nowrap">Value</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {detail.topHolders.map((h, i) => (
                    <tr key={h.address} className="hover:bg-white/[0.02]">
                      <td className="py-1.5 pl-4 pr-3 text-[#7e8192] whitespace-nowrap">{i + 1}</td>
                      <td className="py-1.5 px-3 text-white whitespace-nowrap">
                        {shortAddr(h.address)}
                        {h.address.toLowerCase() === detail.creatorAddress.toLowerCase() && (
                          <span className="ml-1.5 px-1.5 py-0.5 text-[9.5px] bg-white/[0.07] text-[#45f3ff] rounded-[2px]">
                            DEV
                          </span>
                        )}
                      </td>
                      <td className="py-1.5 px-3 text-[#2ee59d] whitespace-nowrap">
                        {h.sharePct.toFixed(2)}%
                      </td>
                      <td className="py-1.5 px-3 text-[#b4b7c5] whitespace-nowrap">
                        {fmtNum(h.balance)}
                      </td>
                      <td className="py-1.5 pl-3 pr-4 text-white whitespace-nowrap">
                        {fmtUsdcInt(h.balance * detail.priceUsdc)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}

            {/* MARKET: TOP TRADERS */}
            {bottomTab === "TOP_TRADERS" && (
              <table className="w-full min-w-[700px] table-fixed font-mono text-[13px] tabular-nums text-left">
                <colgroup>
                  <col className="w-[54px]" />
                  <col className="w-[22%]" />
                  <col className="w-[19%]" />
                  <col className="w-[19%]" />
                  <col />
                  <col className="w-[154px]" />
                </colgroup>
                <thead>
                  <tr className="text-[12px] text-[#7e8192] border-b border-white/[0.05] text-left">
                    <th className="py-2 pl-4 pr-3 font-normal whitespace-nowrap">#</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Trader</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Bought</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Sold</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Realized PnL</th>
                    <th className="py-2 pl-3 pr-4 font-normal whitespace-nowrap">Unrealized PnL</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {(detail.topTraders ?? []).map((tr, i) => {
                    const pnl = resolveTraderPnl(tr, detail.priceUsdc, detail.recentTrades);
                    return (
                      <tr key={tr.address} className="hover:bg-white/[0.02]">
                        <td className="py-1.5 pl-4 pr-3 text-[#7e8192] whitespace-nowrap">
                          {i + 1}
                        </td>
                        <td className="py-1.5 px-3 text-white whitespace-nowrap">
                          {shortAddr(tr.address)}
                        </td>
                        <td className="py-1.5 px-3 text-[#2ee59d] whitespace-nowrap">
                          {fmtUsdcInt(tr.boughtUsdc)}
                        </td>
                        <td className="py-1.5 px-3 text-[#e9445a] whitespace-nowrap">
                          {fmtUsdcInt(tr.soldUsdc)}
                        </td>
                        <td
                          className={`py-1.5 px-3 font-medium whitespace-nowrap ${pnlColorClass(pnl.realized)}`}
                        >
                          {fmtSignedUsdcInt(pnl.realized)}
                        </td>
                        <td
                          className={`py-1.5 pl-3 pr-4 font-medium whitespace-nowrap ${pnlColorClass(pnl.unrealized)}`}
                        >
                          {fmtSignedUsdcInt(pnl.unrealized)}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}

            {/* USER TABS: DISCONNECTED STATE (Lighter Dot-Matrix Style) */}
            {(bottomTab === "USER_BALANCES" ||
              bottomTab === "USER_POSITIONS" ||
              bottomTab === "USER_TRADES") &&
              !walletAddress && (
                <div className="h-full flex flex-col items-center justify-center gap-2 py-4">
                  <DotMatrixIcon variant="disconnected" size={36} accentColor="#ffffff" />
                  <div className="font-mono text-[11.5px] tracking-widest text-[#b4b7c5] uppercase">
                    NOT CONNECTED
                  </div>
                  <button
                    type="button"
                    onClick={onConnectWallet}
                    className="mt-1 px-3.5 py-1.5 bg-[#f5f5f5] hover:bg-white text-[#06060c] text-[12.5px] font-semibold rounded-[3px] cursor-pointer"
                  >
                    Connect Wallet
                  </button>
                </div>
              )}

            {/* USER: BALANCES */}
            {bottomTab === "USER_BALANCES" && walletAddress && (
              <table className="w-full min-w-[560px] table-fixed font-mono text-[13px] tabular-nums text-left">
                <colgroup>
                  <col className="w-[27%]" />
                  <col className="w-[30%]" />
                  <col />
                  <col className="w-[140px]" />
                </colgroup>
                <thead>
                  <tr className="text-[12px] text-[#7e8192] border-b border-white/[0.05] text-left">
                    <th className="py-2 pl-4 pr-3 font-normal whitespace-nowrap">Asset</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Balance</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Value (USDC)</th>
                    <th className="py-2 pl-3 pr-4 font-normal whitespace-nowrap">Supply Share</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  <tr>
                    <td className="py-2 pl-4 pr-3 text-white font-semibold whitespace-nowrap">
                      {detail.symbol}
                    </td>
                    <td className="py-2 px-3 text-white whitespace-nowrap">
                      {myHolder ? fmtNum(myHolder.balance) : "0"}
                    </td>
                    <td className="py-2 px-3 text-[#2ee59d] whitespace-nowrap">
                      {fmtUsdcInt(userTokenValueUsdc)}
                    </td>
                    <td className="py-2 pl-3 pr-4 text-[#45f3ff] whitespace-nowrap">
                      {myHolder ? `${myHolder.sharePct.toFixed(2)}%` : "0.00%"}
                    </td>
                  </tr>
                  <tr>
                    <td className="py-2 pl-4 pr-3 text-white font-semibold whitespace-nowrap">
                      USDC (Lighter Core)
                    </td>
                    <td className="py-2 px-3 text-[#b4b7c5] whitespace-nowrap">
                      {Math.trunc(walletOv?.lighterCore.tradingUsdc ?? 0).toLocaleString("en-US")}
                    </td>
                    <td className="py-2 px-3 text-[#b4b7c5] whitespace-nowrap">
                      {fmtUsdcInt(walletOv?.lighterCore.tradingUsdc ?? 0)}
                    </td>
                    <td className="py-2 pl-3 pr-4 text-[#7e8192] whitespace-nowrap">—</td>
                  </tr>
                  {!isCoreSettled && (
                    <tr>
                      <td className="py-2 pl-4 pr-3 text-white font-semibold whitespace-nowrap">
                        USDC (EVM)
                      </td>
                      <td className="py-2 px-3 text-[#b4b7c5] whitespace-nowrap">
                        {Math.trunc(walletOv?.lighterEvm.tradingUsdc ?? 0).toLocaleString("en-US")}
                      </td>
                      <td className="py-2 px-3 text-[#b4b7c5] whitespace-nowrap">
                        {fmtUsdcInt(walletOv?.lighterEvm.tradingUsdc ?? 0)}
                      </td>
                      <td className="py-2 pl-3 pr-4 text-[#7e8192] whitespace-nowrap">—</td>
                    </tr>
                  )}
                </tbody>
              </table>
            )}

            {/* USER: POSITIONS */}
            {bottomTab === "USER_POSITIONS" && walletAddress && (
              <table className="w-full min-w-[660px] table-fixed font-mono text-[13px] tabular-nums text-left">
                <colgroup>
                  {detail.perpBacking ? (
                    <>
                      <col className="w-[15%]" />
                      <col className="w-[18%]" />
                      <col className="w-[18%]" />
                      <col className="w-[19%]" />
                      <col />
                      <col className="w-[132px]" />
                    </>
                  ) : (
                    <>
                      <col className="w-[20%]" />
                      <col className="w-[22%]" />
                      <col className="w-[23%]" />
                      <col />
                      <col className="w-[132px]" />
                    </>
                  )}
                </colgroup>
                <thead>
                  <tr className="text-[12px] text-[#7e8192] border-b border-white/[0.05] text-left">
                    <th className="py-2 pl-4 pr-3 font-normal whitespace-nowrap">Token</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Size</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Cost Basis</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Position Value</th>
                    {detail.perpBacking && (
                      <th className="py-2 px-3 font-normal whitespace-nowrap">
                        Your Perp Exposure
                      </th>
                    )}
                    <th className="py-2 pl-3 pr-4 font-normal whitespace-nowrap">PnL</th>
                  </tr>
                </thead>
                <tbody>
                  {myHolder && myHolder.balance > 0 ? (
                    <tr className="border-b border-white/[0.04] bg-white/[0.055]">
                      <td className="py-2 pl-4 pr-3 text-white font-semibold whitespace-nowrap shadow-[inset_2px_0_0_rgba(255,255,255,0.55)]">
                        {detail.symbol}
                      </td>
                      <td className="py-2 px-3 text-[#b4b7c5] whitespace-nowrap">
                        {fmtNum(myHolder.balance)}
                      </td>
                      <td className="py-2 px-3 text-[#b4b7c5] whitespace-nowrap">
                        {fmtUsdcInt(myTraderSummary?.boughtUsdc ?? userTokenValueUsdc)}
                      </td>
                      <td className="py-2 px-3 text-white whitespace-nowrap">
                        {fmtUsdcInt(userTokenValueUsdc)}
                      </td>
                      {detail.perpBacking && (
                        <td className="py-2 px-3 text-[#45f3ff] whitespace-nowrap">
                          {fmtUsdcInt((detail.perpBacking.notionalUsdc * myHolder.sharePct) / 100)}{" "}
                          {detail.perpBacking.symbol}
                        </td>
                      )}
                      <td
                        className={`py-2 pl-3 pr-4 font-semibold whitespace-nowrap ${
                          (myTraderSummary?.estPnlUsdc ?? 0) >= 0
                            ? "text-[#2ee59d]"
                            : "text-[#e9445a]"
                        }`}
                      >
                        <div className="inline-flex items-center gap-1.5">
                          <span>{fmtUsdcInt(myTraderSummary?.estPnlUsdc ?? 0)}</span>
                          {walletAddress && (() => {
                            const pnlUrl = `/api/pnl-card/launch?address=${encodeURIComponent(walletAddress)}&launchId=${encodeURIComponent(detail.id)}`;
                            return (
                              <button
                                type="button"
                                title="Share PNL Card"
                                aria-label={`Share ${detail.symbol} PNL Card`}
                                onPointerEnter={() => void prefetchPnLCard(pnlUrl).catch(() => {})}
                                onFocus={() => void prefetchPnLCard(pnlUrl).catch(() => {})}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  setPnlModalTarget({
                                    imageUrl: pnlUrl,
                                    filename: `lightfun-${detail.symbol.toLowerCase()}-pnl.png`,
                                    label: detail.symbol,
                                  });
                                }}
                                className="p-0.5 rounded-[3px] text-[#5c6273] opacity-65 hover:opacity-100 hover:text-[#53cbbd] transition-[color,opacity] cursor-pointer"
                              >
                                <PnLShareIcon className="w-3 h-3" />
                              </button>
                            );
                          })()}
                        </div>
                      </td>
                    </tr>
                  ) : (
                    <tr>
                      <td
                        colSpan={detail.perpBacking ? 6 : 5}
                        className="py-8 text-center text-[#7e8192]"
                      >
                        No open position in {detail.symbol}
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            )}

            {/* USER: MY TRADES */}
            {bottomTab === "USER_TRADES" && walletAddress && (
              <table className="w-full min-w-[620px] table-fixed font-mono text-[13px] tabular-nums text-left">
                <colgroup>
                  <col className="w-[16%]" />
                  <col className="w-[16%]" />
                  <col className="w-[22%]" />
                  <col className="w-[20%]" />
                  <col className="w-[20%]" />
                  <col className="w-[6%]" />
                </colgroup>
                <thead>
                  <tr className="text-[12px] text-[#7e8192] border-b border-white/[0.05] text-left">
                    <th className="py-2 pl-4 pr-3 font-normal whitespace-nowrap">Time</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Side</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">Value</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">{detail.symbol}</th>
                    <th className="py-2 px-3 font-normal whitespace-nowrap">MCap</th>
                    <th className="py-2 pl-3 pr-4 font-normal whitespace-nowrap text-right">Tx</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-white/[0.04]">
                  {myTrades.map((tr) => {
                    const isFresh = freshTradeIds.has(tr.id);
                    const txUrl = lighterExplorerTxUrl(tr.txHash, tr.explorerUrl);
                    return (
                      <tr
                        key={tr.id}
                        className={`hover:bg-white/[0.02] ${
                          isFresh
                            ? tr.side === "BUY"
                              ? "animate-trade-buy"
                              : "animate-trade-sell"
                            : ""
                        }`}
                      >
                        <td className="py-1.5 pl-4 pr-3 text-[#7e8192] whitespace-nowrap">
                          {fmtAgo(tr.createdAt)}
                        </td>
                        <td
                          className={`py-1.5 px-3 font-medium whitespace-nowrap ${
                            tr.side === "BUY" ? "text-[#2ee59d]" : "text-[#e9445a]"
                          }`}
                        >
                          {tr.side}
                        </td>
                        <td
                          style={tradeValueCellStyle(tr.usdcAmount, tr.side)}
                          className={`py-1.5 px-3 font-medium whitespace-nowrap ${
                            tr.side === "BUY" ? "text-[#2ee59d]" : "text-[#e9445a]"
                          }`}
                        >
                          {fmtUsdcInt(tr.usdcAmount)}
                        </td>
                        <td className="py-1.5 px-3 text-[#b4b7c5] whitespace-nowrap">
                          {fmtNum(tr.tokenAmount)}
                        </td>
                        <td className="py-1.5 px-3 text-[#b4b7c5] whitespace-nowrap">
                          {fmtUsd(tr.priceUsdc * detail.totalSupply, true)}
                        </td>
                        <td className="py-1.5 pl-3 pr-4 whitespace-nowrap text-right">
                          {txUrl ? (
                            <a
                              href={txUrl}
                              target="_blank"
                              rel="noopener noreferrer"
                              aria-label="View transaction on Lighter Explorer"
                              title={`View on Lighter Explorer: ${tr.txHash}`}
                              className="inline-flex items-center justify-center align-middle text-[#7e8192] hover:text-white transition-colors"
                            >
                              <ExternalLink className="w-3.5 h-3.5 shrink-0" strokeWidth={1.85} />
                            </a>
                          ) : (
                            <span className="text-[#4c5064]">—</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                  {myTrades.length === 0 && (
                    <tr>
                      <td colSpan={6} className="py-8 text-center text-[#7e8192]">
                        No personal trades yet
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>

      {/* RIGHT COLUMN: Backing Position (Top) + Order Entry (Bottom) */}
      <div className="w-full lg:w-[344px] xl:w-[360px] 2xl:w-[372px] shrink-0 border-t lg:border-t-0 lg:border-l border-white/[0.07] bg-[#090a10] flex flex-col overflow-y-auto">
        {/* TOP OF RIGHT COLUMN: Total Burned + Live Backing Position Card / Rewards / Core Slot */}
        {detail.perpBacking && tel && (() => {
          const p = detail.perpBacking;
          const hasPosition = p.collateralUsdc > 0 && !p.liquidatedInCycle;
          const isLiquidated = Boolean(p.liquidatedInCycle || p.phase === "LIQUIDATED");
          const isPreparing = !hasPosition && !isLiquidated;
          const isWarmup =
            p.phase === "WARMUP" && Boolean(p.warmupEndsAt && p.warmupEndsAt > nowMs);

          const totalBuybackUsdc = p.totalBuybackUsdc ?? 0;
          const buybackUsdLabel =
            totalBuybackUsdc === 0 ? "$0" : fmtUsd(totalBuybackUsdc, true);
          const pendingFunds =
            p.phase === "PREPARING"
              ? (p.pendingOpenUsdc ?? 0)
              : (p.nextCyclePoolUsdc ?? p.pendingOpenUsdc ?? 0);

          const fallbackNextCycle = (() => {
            const elapsed = Math.max(0, nowMs - detail.createdAt);
            const cycles = Math.floor(elapsed / PERP_CYCLE_MS) + 1;
            return detail.createdAt + cycles * PERP_CYCLE_MS;
          })();
          const countdownLabel = isWarmup || isLiquidated ? "Next Cycle in" : "Buyback in";
          const countdownTarget = isWarmup
            ? (p.warmupEndsAt ?? fallbackNextCycle)
            : (p.nextCycleAt ?? fallbackNextCycle);
          const roePct =
            p.collateralUsdc > 0 ? (tel.unrealizedPnlUsdc / p.collateralUsdc) * 100 : 0;
          const positionValueUsdc = Math.max(0, p.collateralUsdc + tel.unrealizedPnlUsdc);

          return (
            <div className="p-3.5 pb-0">
              <div className="p-3 rounded-[4px] border border-white/[0.09] bg-[#0f111a] space-y-2.5">
                {/* Card Header: Backed by SYMBOL Xx DIR (top-left) + Value & PnL (top-right when active) */}
                <div className="flex items-start justify-between gap-2">
                  <div className="flex items-center gap-1.5 font-mono text-[13px] tracking-[-0.01em] min-w-0 leading-tight">
                    <span className="text-[#8a8f9e] font-sans shrink-0">Backed by</span>
                    <button
                      type="button"
                      onClick={() => setChartSource("perp")}
                      className="inline-flex items-center gap-1.5 min-w-0 hover:opacity-85 transition-opacity cursor-pointer"
                      title={`View ${p.symbol}-PERP chart & position levels`}
                    >
                      <span className="text-white font-bold truncate underline decoration-white/20 underline-offset-2">
                        {p.symbol} {p.leverage}x
                      </span>
                      <span
                        className={`font-bold shrink-0 ${
                          p.direction === "LONG" ? "text-[#3cffb2]" : "text-[#ff335c]"
                        }`}
                      >
                        {p.direction}
                      </span>
                    </button>
                  </div>

                  {hasPosition && (
                    <div className="flex flex-col items-end gap-1 font-mono text-[12px] leading-tight tabular-nums shrink-0">
                      <div className="flex items-baseline gap-1.5">
                        <span className="text-[#8a8f9e] font-sans">Value</span>
                        <span className="text-white font-semibold">
                          {fmtPanelUsd(positionValueUsdc)}
                        </span>
                      </div>
                      <div className="flex items-baseline gap-1.5">
                        <span className="text-[#8a8f9e] font-sans">PnL</span>
                        <span
                          className={`font-semibold ${
                            tel.unrealizedPnlUsdc >= 0 ? "text-[#2ee59d]" : "text-[#e9445a]"
                          }`}
                        >
                          {tel.unrealizedPnlUsdc > 0 ? "+" : ""}
                          {fmtPanelUsd(tel.unrealizedPnlUsdc)} ({fmtPctInt(roePct)})
                        </span>
                      </div>
                    </div>
                  )}
                </div>

                {/* State 1: Preparing strategy funds (strictly Remaining / Required, nothing extra) */}
                {isPreparing && (
                  <div className="space-y-2.5">
                    <div className="text-[12.5px] font-medium text-white">
                      Preparing strategy funds
                    </div>
                    <div className="grid grid-cols-2 gap-4 font-mono tabular-nums">
                      <div>
                        <div className="text-[11px] text-[#7e8192]">Remaining</div>
                        <div className="text-[15px] font-semibold text-white mt-0.5">
                          {fmtPanelUsd(pendingFunds)}
                        </div>
                      </div>
                      <div>
                        <div className="text-[11px] text-[#7e8192]">Required</div>
                        <div className="text-[15px] font-semibold text-white mt-0.5">
                          {fmtPanelUsd(PERP_FIRST_OPEN_MIN_USDC)}
                        </div>
                      </div>
                    </div>
                  </div>
                )}

                {/* State 2: Liquidated in current cycle — waiting strictly for next 24h cycle */}
                {isLiquidated && (
                  <div className="space-y-2.5">
                    <div className="py-1.5 px-2.5 rounded-[3px] border border-[#ff335c]/25 bg-[#ff335c]/10 font-mono text-[11.5px] text-[#ff8aa0]">
                      Liquidated · waiting for next 24h cycle
                    </div>
                    <div className="grid grid-cols-2 gap-4 font-mono tabular-nums">
                      <div>
                        <div className="text-[11px] text-[#7e8192]">Remaining</div>
                        <div className="text-[15px] font-semibold text-white mt-0.5">
                          {fmtPanelUsd(p.nextCyclePoolUsdc ?? 0)}
                        </div>
                      </div>
                      <div>
                        <div className="text-[11px] text-[#7e8192]">Required</div>
                        <div className="text-[15px] font-semibold text-white mt-0.5">
                          {fmtPanelUsd(PERP_FIRST_OPEN_MIN_USDC)}
                        </div>
                      </div>
                    </div>
                  </div>
                )}

                {/* Bottom Footer: Next Cycle (left) + Total Burned (right) */}
                <div
                  className={`flex items-center gap-2 pt-2 border-t border-white/[0.06] font-mono text-[11px] tabular-nums ${
                    isPreparing ? "justify-end" : "justify-between"
                  }`}
                >
                  {!isPreparing && (
                    <span className="text-[#8a8f9e] whitespace-nowrap">
                      {countdownLabel}{" "}
                      <span className="text-[#d5d8e2]">
                        {fmtCountdown(countdownTarget, nowMs)}
                      </span>
                    </span>
                  )}
                  <span className="inline-flex items-baseline gap-1.5 whitespace-nowrap">
                    <span className="text-[#8a8f9e] font-sans">Total Burned</span>
                    <span className="text-white font-semibold">{buybackUsdLabel}</span>
                  </span>
                </div>
              </div>
            </div>
          );
        })()}

        {detail.spotRewards && (() => {
          const r = detail.spotRewards;
          const minAirdrop = r.minDropUsdc ?? REWARDS_DROP_MIN_USDC;
          const fallbackNextAirdrop = (() => {
            const elapsed = Math.max(0, nowMs - detail.createdAt);
            const cycles = Math.floor(elapsed / REWARDS_CYCLE_MS) + 1;
            return detail.createdAt + cycles * REWARDS_CYCLE_MS;
          })();
          const nextAirdropTarget = r.nextDropAt ?? fallbackNextAirdrop;
          const isPreparingRewards = r.pendingPoolUsdc < minAirdrop && r.totalDistributedUsdc <= 0;
          const totalDistributedUsdLabel =
            r.totalDistributedUsdc === 0 ? "$0" : fmtUsd(r.totalDistributedUsdc, true);

          return (
            <div className="p-3.5 pb-0">
              <div className="p-3 rounded-[4px] border border-white/[0.09] bg-[#0f111a] space-y-2.5">
                {/* Card Header: SYMBOL Holder Rewards (top-left) + To Be Airdropped (top-right when active) */}
                <div className="flex items-start justify-between gap-2">
                  <div className="font-mono text-[13px] font-semibold tracking-[-0.01em] text-white leading-tight min-w-0">
                    {r.rewardSymbol}{" "}
                    <span className="font-sans font-semibold text-white">Holder Rewards</span>
                  </div>

                  {!isPreparingRewards && (
                    <div className="flex flex-col items-end gap-0.5 leading-tight tabular-nums shrink-0">
                      <span className="text-[11px] font-sans text-[#8a8f9e] whitespace-nowrap">
                        To Be Airdropped
                      </span>
                      <span className="font-mono text-[14px] font-semibold text-white whitespace-nowrap">
                        {fmtPanelUsd(r.pendingPoolUsdc)}
                      </span>
                    </div>
                  )}
                </div>

                {isPreparingRewards && (
                  <div className="space-y-2">
                    <div className="font-sans text-[12.5px] font-medium text-white">
                      Preparing strategy funds
                    </div>
                    <div className="grid grid-cols-2 gap-4 font-mono tabular-nums">
                      <div>
                        <div className="text-[11px] text-[#7e8192]">Remaining</div>
                        <div className="text-[15px] font-semibold text-white mt-0.5">
                          {fmtPanelUsd(r.pendingPoolUsdc)}
                        </div>
                      </div>
                      <div>
                        <div className="text-[11px] text-[#7e8192]">Required</div>
                        <div className="text-[15px] font-semibold text-white mt-0.5">
                          {fmtPanelUsd(minAirdrop)}
                        </div>
                      </div>
                    </div>
                  </div>
                )}

                {/* Bottom Footer: Next Airdrop (left) + Total Distributed (right) */}
                <div className="flex items-center justify-between gap-2 pt-2 border-t border-white/[0.06] font-mono text-[11px] tabular-nums">
                  <span className="text-[#8a8f9e] whitespace-nowrap">
                    Next Airdrop in{" "}
                    <span className="text-[#d5d8e2]">
                      {fmtCountdown(nextAirdropTarget, nowMs)}
                    </span>
                  </span>
                  <span className="inline-flex items-baseline gap-1.5 whitespace-nowrap">
                    <span className="text-[#8a8f9e] font-sans">Total Airdropped</span>
                    <span className="text-white font-semibold">{totalDistributedUsdLabel}</span>
                  </span>
                </div>

                {walletAddress && myHolder && myHolder.claimableRewardUsdc > 0.001 && (
                  <button
                    type="button"
                    disabled={claimingRewards}
                    onClick={handleClaimRewards}
                    className="w-full h-8 rounded-[3px] bg-[#45f3ff]/15 hover:bg-[#45f3ff]/25 border border-[#45f3ff]/40 text-[#45f3ff] font-mono text-[11.5px] font-semibold cursor-pointer disabled:opacity-50 transition-colors"
                  >
                    {claimingRewards
                      ? "Claiming..."
                      : `Claim ${fmtUsd(myHolder.claimableRewardUsdc)} (${r.rewardSymbol})`}
                  </button>
                )}
              </div>
            </div>
          );
        })()}

        {/* BOTTOM OF RIGHT COLUMN: Migrated Banner OR Order Entry */}
        {isMigratedToEvm ? (
          <div className="p-3.5 flex flex-col gap-3 flex-1 font-mono">
            <div className="p-3 rounded-[4px] bg-[#06060c] border border-[#3cffb2]/30 space-y-2">
              <div className="text-[12px] font-bold text-[#3cffb2] uppercase tracking-[0.06em]">
                Migrated to EVM
              </div>
              <p className="font-sans text-[12.5px] text-[#a9aec0] leading-relaxed">
                All holder balances and liquidity for {detail.symbol} have moved to Lighter EVM.
              </p>
            </div>
            {onOpenEvmToken && (
              <button
                type="button"
                onClick={() => onOpenEvmToken(detail.evmTokenAddress)}
                className="trade-cta-btn trade-cta-buy w-full h-11 rounded-[4px] font-mono text-[13px] font-bold cursor-pointer"
              >
                <span className="relative z-10">Trade {detail.symbol} on EVM</span>
              </button>
            )}
            <a
              href={`${evmCfg?.explorerUrl || "https://evm-explorer.devnet.lighterevm.axiom.xyz"}/token/${detail.evmTokenAddress}`}
              target="_blank"
              rel="noopener noreferrer"
              className="w-full h-9 rounded-[4px] bg-white/[0.06] hover:bg-white/[0.11] border border-white/[0.1] text-[12px] text-white inline-flex items-center justify-center gap-1.5 transition-colors"
            >
              <span>View Token on Explorer</span>
              <ExternalLink className="w-3.5 h-3.5 opacity-80" />
            </a>
          </div>
        ) : (
        <form onSubmit={handleTrade} className="p-3.5 flex flex-col gap-3.5 flex-1">
          <div className="grid grid-cols-2 gap-1.5">
            <button
              type="button"
              onClick={() => {
                setSide("BUY");
                setAmount("250");
                setSliderPct(0);
              }}
              className={`h-[38px] text-[13.5px] font-semibold rounded-[4px] transition-colors cursor-pointer ${
                side === "BUY"
                  ? "bg-[#3cffb2] text-[#032615]"
                  : "bg-white/[0.04] text-[#7e8192] hover:text-white"
              }`}
            >
              Buy
            </button>
            <button
              type="button"
              onClick={() => {
                setSide("SELL");
                setAmount(myHolder ? String(Math.floor(myHolder.balance * 0.5)) : "0");
                setSliderPct(50);
              }}
              className={`h-[38px] text-[13.5px] font-semibold rounded-[4px] transition-colors cursor-pointer ${
                side === "SELL"
                  ? "bg-[#f04760] text-white"
                  : "bg-white/[0.04] text-[#7e8192] hover:text-white"
              }`}
            >
              Sell
            </button>
          </div>

          <div className="space-y-2">
            {/* Compact Balance Strip directly above Amount Scrubber Row */}
            <div className="flex items-center justify-between gap-2 text-[11.5px] font-mono tabular-nums">
              <div className="flex items-center gap-1.5 min-w-0">
                <span className="text-[#7e8192] truncate">{detail.symbol}</span>
                <span className="text-white font-medium">
                  {myHolder ? fmtNum(myHolder.balance) : "0"}
                </span>
                {sliderPct > 0 && (
                  <span className="font-semibold text-[#e6e9f2]">
                    · {sliderPct}%
                  </span>
                )}
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                <button
                  type="button"
                  onClick={() => {
                    const maxRef = side === "BUY" ? activeRealmUsdc : (myHolder?.balance ?? 0);
                    if (maxRef > 0) handleSliderChange(100);
                  }}
                  className="inline-flex items-center gap-1.5 text-[#7e8192] hover:text-white transition-colors cursor-pointer"
                  title="Use 100% of available balance"
                >
                  <span>{isCoreSettled ? "Core USDC" : "EVM USDC"}</span>
                  <span className="text-white font-medium">{fmtUsdcInt(activeRealmUsdc)}</span>
                </button>
                {walletAddress && activeRealmUsdc <= 0 && onOpenBridge && (
                  <button
                    type="button"
                    onClick={onOpenBridge}
                    className="text-[11px] text-[#45f3ff] hover:underline cursor-pointer"
                  >
                    Deposit
                  </button>
                )}
              </div>
            </div>

            <AmountScrubInput
              value={amount}
              onValueChange={(next) => {
                setAmount(next);
                const num = Number(next);
                const maxRef = side === "BUY" ? activeRealmUsdc : (myHolder?.balance ?? 0);
                if (Number.isFinite(num) && num > 0 && maxRef > 0) {
                  setSliderPct(Math.min(100, Math.max(0, Math.round((num / maxRef) * 100))));
                } else {
                  setSliderPct(0);
                }
              }}
              percent={sliderPct}
              onPercentChange={handleSliderChange}
              unit={side === "BUY" ? "USDC" : detail.symbol}
              tone={side === "SELL" ? "sell" : "buy"}
            />
          </div>

          <button
            type={walletAddress && !(needsEnableTrading && isCoreSettled) ? "submit" : "button"}
            onClick={
              !walletAddress
                ? onConnectWallet
                : needsEnableTrading && isCoreSettled && onEnableTrading
                  ? onEnableTrading
                  : undefined
            }
            disabled={busy || enablingTrading}
            className={`trade-cta-btn w-full h-11 rounded-[4px] flex items-center justify-center gap-2 text-[15px] font-bold tracking-[-0.015em] disabled:opacity-50 cursor-pointer ${
              !walletAddress || (needsEnableTrading && isCoreSettled)
                ? "trade-cta-connect"
                : side === "BUY"
                  ? "trade-cta-buy"
                  : "trade-cta-sell"
            }`}
          >
            <span className="relative z-10">
              {!walletAddress
                ? "Connect Wallet to Trade"
                : needsEnableTrading && isCoreSettled
                  ? enablingTrading
                    ? "Enabling Trading..."
                    : "Enable Trading"
                  : busy
                    ? "Submitting..."
                    : side === "BUY"
                      ? `Buy ${detail.symbol}`
                      : `Sell ${detail.symbol}`}
            </span>
          </button>

          {walletAddress && (
            <div className="pt-2.5 border-t border-white/[0.06] space-y-1.5 text-[12.5px] font-mono tabular-nums">
              <div className="flex justify-between">
                <span className="text-[#7e8192]">Est. Receive</span>
                <span className="text-white font-medium">
                  {quote
                    ? side === "BUY"
                      ? `${fmtNum(quote.tokenAmount)} ${detail.symbol}`
                      : fmtUsdcInt(quote.netUsdc)
                    : "—"}
                </span>
              </div>
              <div className="flex justify-between">
                <span className="text-[#7e8192]">Price Impact</span>
                <span className="text-[#45f3ff] font-medium">
                  {quote ? `${quote.priceImpactPct.toFixed(2)}%` : "—"}
                </span>
              </div>
            </div>
          )}

          {canMigrateToEvm && (
            <div className="mt-auto pt-3 border-t border-white/[0.06] space-y-1.5">
              <button
                type="button"
                disabled={migrating}
                onClick={() => void handleMigrateToEvm()}
                className="w-full h-9 rounded-[4px] bg-[#45f3ff]/12 hover:bg-[#45f3ff]/20 border border-[#45f3ff]/35 text-[#45f3ff] font-mono text-[12px] font-semibold cursor-pointer disabled:opacity-50 transition-colors"
              >
                {migrating ? "Migrating to EVM..." : `Migrate ${detail.symbol} to EVM`}
              </button>
              {detail.evmMigrationError && (
                <div className="text-[11px] font-mono text-[#ff6678] break-words">
                  {detail.evmMigrationError}
                </div>
              )}
            </div>
          )}
        </form>
        )}
      </div>
      <PnLCardModal target={pnlModalTarget} onClose={() => setPnlModalTarget(null)} />
    </div>
  );
};
