import React, { useEffect, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import {
  computeBuyQuote,
  DEFAULT_TOTAL_SUPPLY,
  DEFAULT_VIRTUAL_TOKENS,
  DEFAULT_VIRTUAL_USDC,
  getFixedFeeSplit,
  LAUNCH_CREATION_FEE_USDC,
  type LaunchDetail,
  type LaunchMode,
  type LighterPerpMarket,
  type LighterSpotMarket,
  type VaultPoolStatus,
} from "@lighter-pad/shared";
import { Search, X } from "lucide-react";
import { api, type LaunchListItem, type WebSessionStatus } from "../lib/api";
import { fmtPct, fmtUsd } from "../lib/format";
import { ensureWebTradingSession, hasTelegramWebAppAuth, personalSign } from "../lib/webWallet";
import { DotMatrixIcon } from "./DotMatrixIcon";
import { LaunchMarketCard } from "./LaunchMarketCard";
import { MarketAvatar, preloadMarketAvatars } from "./MarketAvatar";

interface LaunchStudioProps {
  open: boolean;
  onClose: () => void;
  perps: LighterPerpMarket[];
  spots: LighterSpotMarket[];
  walletAddress: string | null;
  webSession?: WebSessionStatus | null;
  isLiveCore?: boolean;
  vaultPool?: VaultPoolStatus | null;
  initialMode?: LaunchMode;
  onConnectWallet: () => void;
  onOpenBridge?: () => void;
  onLaunched: (detail: LaunchDetail) => void;
}

const PERP_CATS = ["ALL", "CRYPTO", "PRE_IPO", "EQUITIES", "COMMODITIES", "FOREX"] as const;
const PCT_TICKS = [0, 25, 50, 75, 100] as const;
const PREVIEW_MIN_GRAD_PCT = 27.4;
const PERP_GRID_COLS = "grid grid-cols-[minmax(0,1fr)_108px_86px_54px] items-center gap-2";
const PERP_ROW_VISIBILITY_STYLE: React.CSSProperties = {
  contentVisibility: "auto",
  containIntrinsicSize: "48px",
};

export const LaunchStudio: React.FC<LaunchStudioProps> = ({
  open,
  onClose,
  perps,
  spots,
  walletAddress,
  webSession = null,
  isLiveCore = true,
  vaultPool = null,
  initialMode = "EVM_PERP_BACKED",
  onConnectWallet,
  onOpenBridge,
  onLaunched,
}) => {
  const [mode, setMode] = useState<LaunchMode>(initialMode);

  const [name, setName] = useState("");
  const [symbol, setSymbol] = useState("");
  const [description, setDescription] = useState("");
  const [twitter, setTwitter] = useState("");
  const [website, setWebsite] = useState("");
  const [avatarImageUrl, setAvatarImageUrl] = useState<string | null>(null);
  const [initialBuyPct, setInitialBuyPct] = useState(0);

  const [perpCat, setPerpCat] = useState<(typeof PERP_CATS)[number]>("ALL");
  const [perpSearch, setPerpSearch] = useState("");
  const [selectedPerpId, setSelectedPerpId] = useState<number>(() => {
    const preferred =
      perps.find((p) => p.symbol === "BTC") ||
      perps.find((p) => p.symbol === "ETH") ||
      perps[0];
    return preferred?.marketId ?? 1;
  });
  const [perpDirection, setPerpDirection] = useState<"LONG" | "SHORT">("LONG");
  const [perpLeverage, setPerpLeverage] = useState(5);

  const [selectedRewardSymbol, setSelectedRewardSymbol] = useState<string>(() => {
    const lit = spots.find((s) => s.baseSymbol === "LIT") || spots[0];
    return lit?.baseSymbol ?? "USDC";
  });

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [liveAvailableUsdc, setLiveAvailableUsdc] = useState<number | null>(
    webSession ? webSession.availableUsdc : null,
  );

  useEffect(() => {
    if (!walletAddress) {
      setLiveAvailableUsdc(null);
      return;
    }
    if (isLiveCore && webSession) {
      setLiveAvailableUsdc(webSession.availableUsdc);
    }
  }, [walletAddress, isLiveCore, webSession]);

  useEffect(() => {
    if (!open || !walletAddress) return;
    let cancelled = false;
    if (isLiveCore) {
      api
        .webSessionStatus(walletAddress)
        .then((st) => {
          if (!cancelled) setLiveAvailableUsdc(st.availableUsdc);
        })
        .catch(() => {});
    } else {
      api
        .walletBalances(walletAddress)
        .then((ov) => {
          if (!cancelled) setLiveAvailableUsdc(ov.lighterCore.tradingUsdc);
        })
        .catch(() => {});
    }
    return () => {
      cancelled = true;
    };
  }, [open, walletAddress, isLiveCore]);

  useEffect(() => {
    if (!open) return;
    setMode(initialMode === "EVM_CLASSIC_REWARDS" ? "EVM_CLASSIC_REWARDS" : "EVM_PERP_BACKED");
    setError(null);
  }, [open, initialMode]);

  useEffect(() => {
    if (!open) return;
    preloadMarketAvatars(
      [
        ...spots.map((s) => ({
          symbol: s.baseSymbol,
          kind: "TOKEN" as const,
          baseSymbol: s.baseSymbol,
        })),
        { symbol: "USDC", kind: "TOKEN" as const, baseSymbol: "USDC" },
      ],
      true,
    );
  }, [open, spots]);

  useEffect(() => {
    if (perps.length === 0) return;
    if (!perps.some((p) => p.marketId === selectedPerpId)) {
      const preferred =
        perps.find((p) => p.symbol === "BTC") ||
        perps.find((p) => p.symbol === "ETH") ||
        perps[0];
      if (preferred) setSelectedPerpId(preferred.marketId);
    }
  }, [perps, selectedPerpId]);

  useEffect(() => {
    if (spots.length === 0) return;
    if (
      selectedRewardSymbol !== "USDC" &&
      !spots.some((s) => s.baseSymbol === selectedRewardSymbol)
    ) {
      const lit = spots.find((s) => s.baseSymbol === "LIT") || spots[0];
      if (lit) setSelectedRewardSymbol(lit.baseSymbol);
    }
  }, [spots, selectedRewardSymbol]);

  useEffect(() => {
    if (!open) return;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !submitting) {
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      document.body.style.overflow = prevOverflow;
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [open, submitting, onClose]);

  const filteredPerps = useMemo(() => {
    const q = perpSearch.trim().toLowerCase();
    return perps
      .filter((p) => (perpCat === "ALL" ? true : p.category === perpCat))
      .filter((p) => (q ? p.symbol.toLowerCase().includes(q) : true));
  }, [perps, perpCat, perpSearch]);

  const selectedPerp = useMemo(
    () => perps.find((p) => p.marketId === selectedPerpId) || perps[0],
    [perps, selectedPerpId],
  );

  const selectedSpot = useMemo(
    () => spots.find((s) => s.baseSymbol === selectedRewardSymbol) || null,
    [spots, selectedRewardSymbol],
  );

  const maxLev = Math.min(50, selectedPerp?.maxLeverage ?? 20);
  const effectiveLeverage = Math.min(perpLeverage, maxLev);

  const fixedFees = useMemo(() => getFixedFeeSplit(mode), [mode]);
  const creationFeeUsdc = vaultPool?.creationFeeUsdc ?? LAUNCH_CREATION_FEE_USDC;

  const availableUsdc = walletAddress ? Math.max(0, liveAvailableUsdc ?? 0) : 0;
  const maxBuyableUsdc = walletAddress
    ? Math.max(0, Math.floor((availableUsdc - creationFeeUsdc) * 100) / 100)
    : 0;
  const parsedInitialBuy =
    initialBuyPct <= 0 || maxBuyableUsdc <= 0
      ? 0
      : initialBuyPct >= 100
        ? maxBuyableUsdc
        : Math.floor(maxBuyableUsdc * (initialBuyPct / 100) * 100) / 100;
  const totalTransferUsdc = creationFeeUsdc + parsedInitialBuy;
  const insufficientBalance =
    Boolean(walletAddress) && liveAvailableUsdc !== null && totalTransferUsdc > availableUsdc + 0.01;

  const { previewLaunch, previewChangePct } = useMemo(() => {
    const cleanSym = symbol.trim().toUpperCase();
    const cleanName = name.trim();
    const displaySymbol = cleanSym || "TICKER";
    const displayName = cleanName || "Token Name";
    const gradTarget = 50_000;
    const initPrice = DEFAULT_VIRTUAL_USDC / DEFAULT_VIRTUAL_TOKENS;

    let priceUsdc = initPrice;
    let realUsdcReserve = 0;
    let circulatingSupply = 0;
    let virtualUsdcReserve = DEFAULT_VIRTUAL_USDC;
    let virtualTokenReserve = DEFAULT_VIRTUAL_TOKENS;

    if (parsedInitialBuy > 0) {
      const q = computeBuyQuote(
        DEFAULT_VIRTUAL_USDC,
        DEFAULT_VIRTUAL_TOKENS,
        parsedInitialBuy,
        fixedFees,
      );
      priceUsdc = q.newSpotPriceUsdc;
      realUsdcReserve = q.netUsdc;
      circulatingSupply = q.tokenAmount;
      virtualUsdcReserve = DEFAULT_VIRTUAL_USDC + q.netUsdc;
      virtualTokenReserve = Math.max(1, DEFAULT_VIRTUAL_TOKENS - q.tokenAmount);
    }

    const marketCapUsdc = priceUsdc * DEFAULT_TOTAL_SUPPLY;
    const changePct = initPrice > 0 ? ((priceUsdc - initPrice) / initPrice) * 100 : 0;
    const previewReserveUsdc = Math.max(realUsdcReserve, gradTarget * (PREVIEW_MIN_GRAD_PCT / 100));
    const now = Date.now();

    const item: LaunchListItem = {
      id: `preview:${displaySymbol}:${mode}`,
      mode,
      name: displayName,
      symbol: displaySymbol,
      description: description.trim(),
      imageUrl: avatarImageUrl,
      website: website.trim() || null,
      twitter: twitter.trim() || null,
      creatorAddress: walletAddress || "0x0000000000000000000000000000000000000000",
      evmTokenAddress: "0x0000000000000000000000000000000000000000",
      curveContractAddress: "0x0000000000000000000000000000000000000000",
      chainId: 19529,
      totalSupply: DEFAULT_TOTAL_SUPPLY,
      circulatingSupply,
      virtualUsdcReserve,
      virtualTokenReserve,
      realUsdcReserve: previewReserveUsdc,
      graduationTargetUsdc: gradTarget,
      graduated: previewReserveUsdc >= gradTarget,
      priceUsdc,
      marketCapUsdc,
      volume24hUsdc: parsedInitialBuy,
      tradesCount: parsedInitialBuy > 0 ? 1 : 0,
      holdersCount: parsedInitialBuy > 0 ? 1 : 0,
      feeSplit: fixedFees,
      perpBacking:
        mode === "EVM_PERP_BACKED"
          ? {
              marketId: selectedPerp?.marketId ?? 1,
              symbol: selectedPerp?.symbol ?? "BTC",
              direction: perpDirection,
              leverage: effectiveLeverage,
              antiLiquidationEnabled: false,
              profitRatchetPct: 0,
              entryPrice: selectedPerp?.markPrice ?? 0,
              collateralUsdc: 0,
              notionalUsdc: 0,
              asyncPendingDeltaUsdc: 0,
            }
          : null,
      spotRewards:
        mode === "EVM_CLASSIC_REWARDS"
          ? {
              enabled: true,
              marketId: selectedSpot?.marketId ?? null,
              rewardSymbol: selectedRewardSymbol,
              rewardSpotPair: selectedSpot?.symbol ?? null,
              accRewardPerToken: 0,
              totalDistributedUsdc: 0,
              totalDistributedUnits: 0,
              pendingPoolUsdc: 0,
            }
          : null,
      livePerpTelemetry: null,
      createdAt: now,
      updatedAt: now,
    };

    return { previewLaunch: item, previewChangePct: changePct };
  }, [
    avatarImageUrl,
    description,
    effectiveLeverage,
    fixedFees,
    mode,
    name,
    parsedInitialBuy,
    perpDirection,
    selectedPerp,
    selectedRewardSymbol,
    selectedSpot,
    symbol,
    twitter,
    walletAddress,
    website,
  ]);

  if (!open) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    if (!name.trim() || !symbol.trim()) {
      setError("Name and symbol required");
      return;
    }

    setSubmitting(true);
    setError(null);
    try {
      const payload = {
        mode,
        name: name.trim(),
        symbol: symbol.trim().toUpperCase(),
        description: description.trim(),
        imageUrl: avatarImageUrl || undefined,
        twitter: twitter.trim() || undefined,
        website: website.trim() || undefined,
        creatorAddress: walletAddress,
        initialBuyUsdc: parsedInitialBuy,
        graduationTargetUsdc: 50000,
        feeSplit: fixedFees,
        perpMarketId: mode === "EVM_PERP_BACKED" ? selectedPerp?.marketId : undefined,
        perpDirection,
        perpLeverage: effectiveLeverage,
        antiLiquidationEnabled: false,
        profitRatchetPct: 0,
        rewardSpotMarketId:
          mode === "EVM_CLASSIC_REWARDS" ? (selectedSpot?.marketId ?? null) : undefined,
        rewardSymbol: mode === "EVM_CLASSIC_REWARDS" ? selectedRewardSymbol : undefined,
        rewardVenue: mode === "EVM_CLASSIC_REWARDS" ? ("LIGHTER_CORE" as const) : undefined,
      };

      let created: LaunchDetail;
      if (isLiveCore && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
        const prep = await api.prepareLaunch(payload);
        const l1Sig = await personalSign(walletAddress, prep.l1SignatureBody);
        created = await api.submitSignedLaunch({
          intentId: prep.intentId,
          l1Sig,
        });
      } else {
        created = await api.createLaunch(payload);
      }

      setName("");
      setSymbol("");
      setDescription("");
      setTwitter("");
      setWebsite("");
      setAvatarImageUrl(null);
      setInitialBuyPct(0);
      setPerpSearch("");
      onLaunched(created);
    } catch (err) {
      const msg = err instanceof Error ? err.message : "Deploy failed";
      setError(msg);
      if (onOpenBridge && msg.toLowerCase().includes("deposit")) {
        onOpenBridge();
      }
    } finally {
      setSubmitting(false);
    }
  };

  const accentClass =
    mode === "EVM_PERP_BACKED" ? "accent-[#3cffb2]" : "accent-[#45f3ff]";
  const accentTextClass =
    mode === "EVM_PERP_BACKED" ? "text-[#3cffb2]" : "text-[#45f3ff]";

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label="Launch Token"
      className="fixed inset-0 z-[9999] bg-black/78 flex items-center justify-center p-3 sm:p-5"
      onClick={() => {
        if (!submitting) onClose();
      }}
    >
      <form
        onSubmit={handleSubmit}
        onClick={(e) => e.stopPropagation()}
        className="w-[min(calc(100vw-1.5rem),1060px)] max-h-[calc(100dvh-1.5rem)] lg:h-[min(calc(100dvh-2rem),740px)] flex flex-col rounded-[4px] border border-white/[0.12] bg-[#090a10] text-white shadow-[0_28px_80px_rgba(0,0,0,0.85)] overflow-hidden"
      >
        {/* Modal Header */}
        <div className="h-12 px-4 border-b border-white/[0.08] flex items-center justify-between shrink-0 bg-[#0b0c12]">
          <div className="flex items-center gap-2">
            <span
              className="w-2 h-2 rounded-[1px]"
              style={{ backgroundColor: mode === "EVM_PERP_BACKED" ? "#3cffb2" : "#45f3ff" }}
            />
            <span className="font-semibold text-[14.5px] tracking-[-0.01em] text-white">
              Launch Token
            </span>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            aria-label="Close"
            className="text-[#8a8f9e] hover:text-white transition-colors disabled:opacity-40 cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* 2-Mode Switcher */}
        <div className="grid grid-cols-2 divide-x divide-white/[0.07] border-b border-white/[0.07] shrink-0 bg-[#0a0b11]">
          {(
            [
              {
                id: "EVM_PERP_BACKED",
                title: "Backed by Perps",
                sub: "24h Perp Cycles · 0% Buyback",
                variant: "perp" as const,
                accent: "#3cffb2",
              },
              {
                id: "EVM_CLASSIC_REWARDS",
                title: "Spot Holder Rewards",
                sub: "1h Automatic Spot Airdrops",
                variant: "rewards" as const,
                accent: "#45f3ff",
              },
            ] as const
          ).map((item) => {
            const active = mode === item.id;
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => setMode(item.id)}
                style={active ? { borderBottomColor: item.accent } : undefined}
                className={`px-4 py-2.5 flex items-center gap-3 text-left border-b-2 transition-colors cursor-pointer ${
                  active
                    ? "bg-white/[0.06]"
                    : "border-transparent opacity-60 hover:opacity-100 hover:bg-white/[0.02]"
                }`}
              >
                <DotMatrixIcon variant={item.variant} size={22} accentColor={item.accent} />
                <div className="min-w-0">
                  <div className="text-[12.5px] font-semibold text-white truncate">
                    {item.title}
                  </div>
                  <div className="font-mono text-[10px] text-[#7e8192] truncate">{item.sub}</div>
                </div>
              </button>
            );
          })}
        </div>

        {/* Fixed-Height 2-Column Workspace */}
        <div className="flex-1 min-h-0 flex flex-col lg:flex-row divide-y lg:divide-y-0 lg:divide-x divide-white/[0.07] overflow-y-auto lg:overflow-hidden">
          {/* Left Column: Token Inputs + Fixed-Height Market Selector */}
          <div className="flex-1 min-w-0 lg:min-h-0 flex flex-col">
            {/* Token Metadata Inputs */}
            <div className="p-4 space-y-2.5 border-b border-white/[0.07] shrink-0">
              <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
                <div className="sm:col-span-2">
                  <label className="block text-[11px] text-[#7e8192] mb-1">Token Name</label>
                  <input
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="Bitcoin Turbo"
                    required
                    className="w-full px-2.5 h-9 bg-[#06060c] border border-white/[0.09] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white placeholder:text-[#55596b]"
                  />
                </div>
                <div>
                  <label className="block text-[11px] text-[#7e8192] mb-1">Ticker</label>
                  <input
                    value={symbol}
                    onChange={(e) =>
                      setSymbol(e.target.value.toUpperCase().replace(/[^A-Z0-9]/g, ""))
                    }
                    placeholder="BTC5X"
                    maxLength={12}
                    required
                    className="w-full px-2.5 h-9 bg-[#06060c] border border-white/[0.09] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white placeholder:text-[#55596b] uppercase"
                  />
                </div>
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <div>
                  <label className="block text-[11px] text-[#7e8192] mb-1">X / Twitter</label>
                  <input
                    value={twitter}
                    onChange={(e) => setTwitter(e.target.value)}
                    placeholder="@handle"
                    className="w-full px-2.5 h-9 bg-[#06060c] border border-white/[0.09] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white placeholder:text-[#55596b]"
                  />
                </div>
                <div>
                  <label className="block text-[11px] text-[#7e8192] mb-1">Website</label>
                  <input
                    value={website}
                    onChange={(e) => setWebsite(e.target.value)}
                    placeholder="https://"
                    className="w-full px-2.5 h-9 bg-[#06060c] border border-white/[0.09] focus:border-white/25 rounded-[3px] outline-none font-mono text-xs text-white placeholder:text-[#55596b]"
                  />
                </div>
              </div>

              <textarea
                rows={2}
                maxLength={400}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Short description (optional)"
                className="lighter-scroll block w-full px-2.5 py-2 h-[54px] bg-[#06060c] border border-white/[0.09] focus:border-white/25 rounded-[3px] outline-none text-xs leading-[1.45] text-white placeholder:text-[#55596b] resize-none overflow-y-auto"
              />
            </div>

            {/* Mode-Specific Selector — Fixed Container Height */}
            {mode === "EVM_PERP_BACKED" ? (
              <div className="p-4 flex-1 min-h-0 flex flex-col gap-2.5 lg:overflow-hidden">
                <div className="flex flex-wrap items-center justify-between gap-2 shrink-0">
                  <div className="flex flex-wrap items-center gap-1">
                    {PERP_CATS.map((cat) => (
                      <button
                        key={cat}
                        type="button"
                        onClick={() => setPerpCat(cat)}
                        className={`px-2 py-1 font-mono text-[10px] rounded-[2px] transition-colors cursor-pointer ${
                          perpCat === cat
                            ? "bg-white/[0.11] text-white font-medium"
                            : "text-[#7e8192] hover:text-white hover:bg-white/[0.04]"
                        }`}
                      >
                        {cat.replace("_", "-")}
                      </button>
                    ))}
                  </div>
                  <div className="flex items-center gap-1.5 h-7 px-2 bg-[#06060c] border border-white/[0.09] focus-within:border-white/25 rounded-[3px] w-full sm:w-48">
                    <Search className="w-3.5 h-3.5 text-[#6d7184] shrink-0" />
                    <input
                      value={perpSearch}
                      onChange={(e) => setPerpSearch(e.target.value)}
                      placeholder="Search BTC, ETH, XAU..."
                      className="bg-transparent outline-none font-mono text-[11px] text-white placeholder:text-[#585c6e] w-full min-w-0"
                    />
                    {perpSearch && (
                      <button
                        type="button"
                        onClick={() => setPerpSearch("")}
                        aria-label="Clear perp search"
                        className="text-[#6d7184] hover:text-white cursor-pointer shrink-0"
                      >
                        <X className="w-3 h-3" />
                      </button>
                    )}
                  </div>
                </div>

                {/* Strictly Fixed-Height Scrollable Perp List (all 215+ markets, left-aligned Price & 24h Change, right-aligned Leverage) */}
                <div className="lighter-scroll h-[216px] lg:h-auto lg:flex-1 lg:min-h-0 overflow-y-auto border border-white/[0.08] bg-[#06060c] rounded-[3px] divide-y divide-white/[0.04]">
                  {filteredPerps.length === 0 ? (
                    <div className="h-full flex items-center justify-center font-mono text-[11.5px] text-[#6d7184] px-4 text-center">
                      No matching perp markets
                    </div>
                  ) : (
                    filteredPerps.map((p, idx) => {
                      const isSel = selectedPerp?.marketId === p.marketId;
                      return (
                        <button
                          key={p.marketId}
                          type="button"
                          style={PERP_ROW_VISIBILITY_STYLE}
                          onClick={() => {
                            setSelectedPerpId(p.marketId);
                            if (perpLeverage > p.maxLeverage) setPerpLeverage(p.maxLeverage);
                          }}
                          className={`w-full ${PERP_GRID_COLS} px-3.5 py-2.5 font-mono transition-colors cursor-pointer ${
                            isSel
                              ? "bg-[#3cffb2]/12 text-white"
                              : "hover:bg-white/[0.04] text-[#b4b7c5]"
                          }`}
                        >
                          <span className="flex items-center gap-2.5 min-w-0 text-left">
                            <MarketAvatar
                              symbol={p.symbol}
                              kind="PERP"
                              baseSymbol={p.symbol}
                              quoteSymbol="USDC"
                              size={28}
                              priority={idx < 14}
                            />
                            <span className="text-[13.5px] font-semibold tracking-[-0.01em] text-white truncate">
                              {p.symbol}
                            </span>
                          </span>
                          <span className="text-[13px] font-medium text-white text-left tabular-nums truncate">
                            {fmtUsd(p.markPrice)}
                          </span>
                          <span
                            className={`text-[12.5px] font-medium text-left tabular-nums ${
                              p.dailyPriceChange >= 0 ? "text-[#3cffb2]" : "text-[#ff335c]"
                            }`}
                          >
                            {fmtPct(p.dailyPriceChange)}
                          </span>
                          <span className="justify-self-end text-[11px] font-semibold text-[#45f3ff] bg-[#45f3ff]/[0.08] border border-[#45f3ff]/20 px-1.5 py-0.5 rounded-[3px] min-w-[38px] text-center tabular-nums">
                            {p.maxLeverage}x
                          </span>
                        </button>
                      );
                    })
                  )}
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3.5 items-end shrink-0">
                  <div className="grid grid-cols-2 gap-1.5">
                    <button
                      type="button"
                      onClick={() => setPerpDirection("LONG")}
                      className={`h-8 text-xs font-semibold rounded-[3px] transition-colors cursor-pointer ${
                        perpDirection === "LONG"
                          ? "bg-[#3cffb2] text-[#032615]"
                          : "bg-white/[0.04] text-[#7e8192] hover:text-white"
                      }`}
                    >
                      Long
                    </button>
                    <button
                      type="button"
                      onClick={() => setPerpDirection("SHORT")}
                      className={`h-8 text-xs font-semibold rounded-[3px] transition-colors cursor-pointer ${
                        perpDirection === "SHORT"
                          ? "bg-[#ff335c] text-white"
                          : "bg-white/[0.04] text-[#7e8192] hover:text-white"
                      }`}
                    >
                      Short
                    </button>
                  </div>

                  <div>
                    <div className="flex justify-between font-mono text-[10.5px] text-[#7e8192] mb-1">
                      <span>Leverage</span>
                      <span className="text-white font-semibold tabular-nums">
                        {effectiveLeverage}x
                      </span>
                    </div>
                    <input
                      type="range"
                      min={1}
                      max={maxLev}
                      value={effectiveLeverage}
                      onChange={(e) => setPerpLeverage(Number(e.target.value))}
                      className="w-full accent-[#3cffb2] cursor-pointer"
                    />
                  </div>
                </div>
              </div>
            ) : (
              <div className="p-4 flex-1 min-h-0 flex flex-col gap-2.5 lg:overflow-hidden">
                <div className="text-[11.5px] text-[#7e8192] shrink-0">Choose Reward Asset</div>

                <div className="lighter-scroll h-[272px] lg:h-auto lg:flex-1 lg:min-h-0 overflow-y-auto pr-0.5">
                  <div className="grid grid-cols-2 gap-2 content-start">
                    {(() => {
                      const litSpot = spots.find((s) => s.baseSymbol.toUpperCase() === "LIT");
                      const restSpots = spots.filter((s) => s.baseSymbol.toUpperCase() !== "LIT");
                      return [
                        ...(litSpot
                          ? [{ symbol: litSpot.baseSymbol, price: fmtUsd(litSpot.lastTradePrice) }]
                          : []),
                        { symbol: "USDC", price: "$1.00" },
                        ...restSpots.map((s) => ({
                          symbol: s.baseSymbol,
                          price: fmtUsd(s.lastTradePrice),
                        })),
                      ];
                    })().map((opt) => {
                      const isSel = selectedRewardSymbol === opt.symbol;
                      return (
                        <button
                          key={opt.symbol}
                          type="button"
                          onClick={() => setSelectedRewardSymbol(opt.symbol)}
                          className={`px-3.5 py-3 text-left rounded-[4px] border font-mono transition-[background-color,border-color,transform] active:scale-[0.96] cursor-pointer flex items-center justify-between gap-2.5 ${
                            isSel
                              ? "border-[#45f3ff] bg-[#45f3ff]/10 text-white"
                              : "border-white/[0.08] bg-[#06060c] text-[#b4b7c5] hover:border-white/20 hover:bg-white/[0.025]"
                          }`}
                        >
                          <span className="flex items-center gap-2.5 min-w-0">
                            <MarketAvatar
                              symbol={opt.symbol}
                              kind="TOKEN"
                              baseSymbol={opt.symbol}
                              size={30}
                              priority
                            />
                            <span className="text-[13.5px] font-semibold tracking-[-0.01em] text-white truncate">
                              {opt.symbol}
                            </span>
                          </span>
                          <span
                            className={`text-[13px] font-medium tabular-nums shrink-0 ${
                              isSel ? "text-white" : "text-[#9ea3b4]"
                            }`}
                          >
                            {opt.price}
                          </span>
                        </button>
                      );
                    })}
                  </div>
                </div>
              </div>
            )}
          </div>

          {/* Right Column: Live Card Preview + Initial Buy Slider + Summary + Deploy */}
          <div className="w-full lg:w-[404px] xl:w-[420px] shrink-0 flex flex-col lg:min-h-0 bg-[#07080e]">
            {/* Exact Live Card Preview (interactive avatar upload, no header label, no inner Quick Buy button, no age) */}
            <div className="p-4 border-b border-white/[0.07] shrink-0">
              <LaunchMarketCard
                item={previewLaunch}
                changePct={previewChangePct}
                onAvatarUpload={setAvatarImageUrl}
                onAvatarRemove={() => setAvatarImageUrl(null)}
                preview
              />
            </div>

            {/* Initial Buy + Summary (inactive until wallet is connected) */}
            <div
              aria-disabled={!walletAddress}
              className={`flex-1 lg:min-h-0 lg:overflow-y-auto p-4 space-y-3.5 font-mono text-[11.5px] tabular-nums transition-opacity duration-150 ${
                !walletAddress ? "opacity-35 pointer-events-none select-none saturate-0" : ""
              }`}
            >
              {/* Initial Buy Selector (% of Available Balance, Leverage-style Slider) */}
              <div className="space-y-2 pb-3 border-b border-white/[0.07]">
                <div className="flex items-center justify-between gap-2 text-[11px]">
                  <div className="flex items-center gap-1.5">
                    <span className="text-[#7e8192]">Initial Buy</span>
                    <span
                      className={`font-semibold ${initialBuyPct > 0 ? accentTextClass : "text-white"}`}
                    >
                      {initialBuyPct}%
                    </span>
                  </div>
                  <div className="flex items-center gap-1.5 text-[#7e8192]">
                    <span>Available</span>
                    <span
                      className={
                        walletAddress
                          ? insufficientBalance
                            ? "text-[#ff335c] font-semibold"
                            : "text-white font-semibold"
                          : "text-[#8a8f9e]"
                      }
                    >
                      {fmtUsd(availableUsdc)}
                    </span>
                    {walletAddress && availableUsdc < creationFeeUsdc && onOpenBridge && (
                      <button
                        type="button"
                        onClick={onOpenBridge}
                        className="text-[10.5px] text-[#45f3ff] hover:underline cursor-pointer"
                      >
                        Deposit
                      </button>
                    )}
                  </div>
                </div>

                <div className="space-y-1">
                  <input
                    type="range"
                    min={0}
                    max={100}
                    step={1}
                    disabled={!walletAddress}
                    value={initialBuyPct}
                    onChange={(e) => setInitialBuyPct(Number(e.target.value))}
                    aria-label="Initial Buy percentage of available balance"
                    className={`w-full cursor-pointer disabled:cursor-not-allowed ${accentClass}`}
                  />
                  <div className="flex items-center justify-between text-[10.5px] text-[#6d7184]">
                    {PCT_TICKS.map((pct) => {
                      const isActive = initialBuyPct === pct;
                      return (
                        <button
                          key={pct}
                          type="button"
                          disabled={!walletAddress}
                          onClick={() => setInitialBuyPct(pct)}
                          className={`px-1 py-0.5 rounded-[2px] transition-colors cursor-pointer disabled:cursor-not-allowed ${
                            isActive ? `${accentTextClass} font-semibold` : "hover:text-white"
                          }`}
                        >
                          {pct}%
                        </button>
                      );
                    })}
                  </div>
                </div>
              </div>

              {/* Compact Launch Summary */}
              <div className="space-y-2">
                {isLiveCore && vaultPool && (
                  <div className="flex items-center justify-between pb-1.5 border-b border-white/[0.06]">
                    <span className="text-[#7e8192]">Vault Pool</span>
                    <span
                      className={`text-[10px] px-1.5 py-0.5 rounded-[2px] border ${
                        vaultPool.readyCount > 0
                          ? "text-[#3cffb2] bg-[#3cffb2]/10 border-[#3cffb2]/30"
                          : "text-[#f5c95c] bg-[#f5c95c]/10 border-[#f5c95c]/30"
                      }`}
                    >
                      {vaultPool.readyCount} ready
                    </span>
                  </div>
                )}

                {mode === "EVM_PERP_BACKED" && selectedPerp && (
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[#7e8192]">Backing</span>
                    <span className="inline-flex items-center gap-1.5 text-[#3cffb2]">
                      <MarketAvatar
                        symbol={selectedPerp.symbol}
                        kind="PERP"
                        baseSymbol={selectedPerp.symbol}
                        quoteSymbol="USDC"
                        size={18}
                        priority
                      />
                      <span>
                        {perpDirection} {effectiveLeverage}x {selectedPerp.symbol}
                      </span>
                    </span>
                  </div>
                )}

                {mode === "EVM_CLASSIC_REWARDS" && (
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[#7e8192]">Rewards</span>
                    <span className="inline-flex items-center gap-1.5 text-[#45f3ff]">
                      <MarketAvatar
                        symbol={selectedRewardSymbol}
                        kind="TOKEN"
                        baseSymbol={selectedRewardSymbol}
                        size={18}
                        priority
                      />
                      <span>
                        {selectedRewardSymbol}{" "}
                        <span className="text-[#7e8192]">(Lighter Core)</span>
                      </span>
                    </span>
                  </div>
                )}

                <div className="flex justify-between">
                  <span className="text-[#7e8192]">Creation Fee</span>
                  <span className="text-white">{fmtUsd(creationFeeUsdc)}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-[#7e8192]">Initial Buy</span>
                  <span className="text-white">{fmtUsd(parsedInitialBuy)}</span>
                </div>
                <div className="flex justify-between pt-2 border-t border-white/[0.06]">
                  <span className="text-[#b4b7c5] font-semibold">Total</span>
                  <span className="text-[#3cffb2] font-semibold">{fmtUsd(totalTransferUsdc)}</span>
                </div>
              </div>

              {isLiveCore && vaultPool && vaultPool.readyCount === 0 && (
                <div className="p-2 rounded-[3px] border border-[#f5c95c]/30 bg-[#f5c95c]/10 text-[10.5px] text-[#f5c95c] leading-relaxed">
                  Vault pool has 0 pre-warmed accounts right now.
                </div>
              )}
            </div>

            {/* Pinned Deploy CTA Footer */}
            <div className="p-4 pt-3 border-t border-white/[0.07] bg-[#090a10] shrink-0 space-y-2">
              {error && (
                <div className="px-2.5 py-1.5 rounded-[3px] bg-[#ff335c]/12 border border-[#ff335c]/35 font-mono text-[11px] text-[#ff8aa0] leading-snug">
                  {error}
                </div>
              )}
              <button
                type={walletAddress ? "submit" : "button"}
                onClick={!walletAddress ? onConnectWallet : undefined}
                disabled={submitting}
                className={`w-full h-10 text-xs font-semibold rounded-[3px] transition-[background-color,transform,opacity] active:scale-[0.96] disabled:opacity-40 cursor-pointer ${
                  !walletAddress
                    ? "bg-[#f5f5f5] hover:bg-white text-[#06060c]"
                    : "bg-[#45f3ff] hover:bg-[#6ef5ff] text-[#05060b]"
                }`}
              >
                {!walletAddress
                  ? "Connect Wallet to Deploy"
                  : submitting
                    ? "Sign & Deploying..."
                    : `Deploy ${symbol || "Token"}`}
              </button>
            </div>
          </div>
        </div>
      </form>
    </div>,
    document.body,
  );
};
