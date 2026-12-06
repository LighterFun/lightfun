import React, { useEffect, useState } from "react";
import type { DepositIntentResult, DepositNetwork } from "@lighter-pad/shared";
import { ArrowRight, Check, Copy, ExternalLink, X } from "lucide-react";
import { api, type WebSessionStatus } from "../lib/api";
import { fmtUsd, shortAddr } from "../lib/format";
import { ensureWebTradingSession, hasTelegramWebAppAuth, personalSign } from "../lib/webWallet";
import type { ToastKind } from "./ToastStack";

type BridgeTab = "deposit" | "route" | "withdraw";

const DEFAULT_DEPOSIT_NETWORKS: DepositNetwork[] = [
  {
    name: "Arbitrum",
    chainId: "42161",
    explorer: "https://arbiscan.io/",
    depositType: "INTENT",
    tokenSymbol: "USDC",
    minUsdc: 5,
    note: "Send native USDC on Arbitrum to the generated deposit address — credits Lighter Core automatically",
  },
  {
    name: "Base",
    chainId: "8453",
    explorer: "https://basescan.org/",
    depositType: "INTENT",
    tokenSymbol: "USDC",
    minUsdc: 5,
    note: "Send native USDC on Base to the generated deposit address — credits Lighter Core automatically",
  },
  {
    name: "HyperEVM",
    chainId: "999",
    explorer: "https://hyperevmscan.io/",
    depositType: "INTENT",
    tokenSymbol: "USDC",
    minUsdc: 5,
    note: "Send USDC on HyperEVM to the generated deposit address — credits Lighter Core automatically",
  },
  {
    name: "Avalanche",
    chainId: "43114",
    explorer: "https://snowtrace.io/",
    depositType: "INTENT",
    tokenSymbol: "USDC",
    minUsdc: 5,
    note: "Send native USDC on Avalanche to the generated deposit address — credits Lighter Core automatically",
  },
  {
    name: "Arc",
    chainId: "5042",
    explorer: "https://explorer.arc.io/",
    depositType: "INTENT",
    tokenSymbol: "USDC",
    minUsdc: 5,
    note: "Send native USDC on Arc to the generated deposit address — credits Lighter Core automatically",
  },
  {
    name: "Ethereum",
    chainId: "1",
    explorer: "https://etherscan.io/",
    depositType: "L1_BRIDGE",
    tokenSymbol: "USDC",
    minUsdc: 5,
    note: "Direct deposit via official Lighter zkLighter Bridge contract on Ethereum",
  },
];

const DEPOSIT_PRESETS = ["10", "50", "100", "500"] as const;
const PCT_PRESETS = [25, 50, 75, 100] as const;

interface BridgeModalProps {
  open: boolean;
  walletAddress: string | null;
  initialSession?: WebSessionStatus | null;
  isLiveCore?: boolean;
  onClose: () => void;
  onConnectWallet: () => void;
  onToast: (text: string, kind?: ToastKind) => void;
}

export const BridgeModal: React.FC<BridgeModalProps> = ({
  open,
  walletAddress,
  initialSession = null,
  isLiveCore = true,
  onClose,
  onConnectWallet,
  onToast,
}) => {
  const [tab, setTab] = useState<BridgeTab>("deposit");
  const [networks, setNetworks] = useState<DepositNetwork[]>(DEFAULT_DEPOSIT_NETWORKS);
  const [selectedChain, setSelectedChain] = useState("42161");
  const [amount, setAmount] = useState("100");
  const [intent, setIntent] = useState<DepositIntentResult | null>(null);
  const [sessionStatus, setSessionStatus] = useState<WebSessionStatus | null>(initialSession);
  const [loadingSession, setLoadingSession] = useState(false);
  const [routeDir, setRouteDir] = useState<"PS" | "SP">("PS");
  const [withdrawRoute, setWithdrawRoute] = useState<"PERPS" | "SPOT">("PERPS");
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);

  const loadState = () => {
    api
      .bridgeNetworks()
      .then((res) => {
        if (Array.isArray(res.networks) && res.networks.length > 0) {
          setNetworks(res.networks);
          if (!res.networks.some((n) => n.chainId === selectedChain)) {
            setSelectedChain(res.networks[0].chainId);
          }
        }
      })
      .catch(() => {});
    if (walletAddress) {
      if (initialSession && initialSession.address.toLowerCase() === walletAddress.toLowerCase()) {
        setSessionStatus((prev) => prev ?? initialSession);
      }
      setLoadingSession(true);
      api
        .webSessionStatus(walletAddress)
        .then((st) => {
          setSessionStatus(st);
          if (st.availableUsdc <= 0.01 && st.spotUsdc > 0.01) {
            setWithdrawRoute("SPOT");
          }
        })
        .catch(() => {})
        .finally(() => setLoadingSession(false));
    } else {
      setSessionStatus(null);
      setLoadingSession(false);
    }
  };

  useEffect(() => {
    if (!open) return;
    setIntent(null);
    loadState();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, walletAddress]);

  if (!open) return null;

  const perpsAvail = sessionStatus?.availableUsdc ?? 0;
  const spotAvail = sessionStatus?.spotUsdc ?? 0;
  const isUnified = sessionStatus?.accountTradingMode === 1;
  const activeNetwork =
    networks.find((n) => n.chainId === selectedChain) ?? networks[0] ?? DEFAULT_DEPOSIT_NETWORKS[0];
  const routeSourceAvail = routeDir === "PS" ? perpsAvail : spotAvail;
  const withdrawSourceAvail = withdrawRoute === "PERPS" ? perpsAvail : spotAvail;

  const applyPctAmount = (sourceAvail: number, pct: number) => {
    if (sourceAvail <= 0) {
      setAmount("0");
      return;
    }
    const raw = (sourceAvail * pct) / 100;
    const floored = Math.floor(raw * 100) / 100;
    setAmount(floored > 0 ? String(floored) : "0");
  };

  const copyAddr = (text: string) => {
    void navigator.clipboard.writeText(text);
    setCopied(true);
    setTimeout(() => setCopied(false), 1400);
  };

  const handleGenerateIntent = async () => {
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    setBusy(true);
    try {
      const res = await api.bridgeDepositIntent({
        chainId: selectedChain,
        fromAddress: walletAddress,
        amountUsdc: Math.max(5, Number(amount) || 50),
      });
      setIntent(res);
      onToast(`Deposit address ready on ${res.networkName}`, "ok");
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Failed to generate deposit address", "err");
    } finally {
      setBusy(false);
    }
  };

  const handleCoreRoute = async () => {
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    const amt = Number(amount) || 0;
    if (amt <= 0) {
      onToast("Enter a positive USDC amount", "err");
      return;
    }
    setBusy(true);
    try {
      const fromRoute = routeDir === "PS" ? "PERPS" : "SPOT";
      const toRoute = routeDir === "PS" ? "SPOT" : "PERPS";
      let res: { txHash: string; executionMode: string; amountUsdc: number; feeUsdc: number };
      if (isLiveCore && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
        const prep = await api.prepareCoreRoute({
          address: walletAddress,
          fromRoute,
          toRoute,
          amountUsdc: amt,
        });
        const l1Sig = await personalSign(walletAddress, prep.l1SignatureBody);
        res = await api.submitSignedCoreRoute({
          intentId: prep.intentId,
          l1Sig,
        });
      } else {
        res = await api.bridgeCoreRoute({
          address: walletAddress,
          fromRoute,
          toRoute,
          amountUsdc: amt,
        });
      }
      onToast(
        `Moved ${fmtUsd(res.amountUsdc)} ${routeDir === "PS" ? "Perps → Spot" : "Spot → Perps"}`,
        "ok",
      );
      loadState();
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Route transfer failed", "err");
    } finally {
      setBusy(false);
    }
  };

  const handleWithdrawL1 = async () => {
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    const amt = Number(amount) || 0;
    if (amt <= 0) {
      onToast("Enter a positive USDC amount", "err");
      return;
    }
    setBusy(true);
    try {
      if (isLiveCore && !hasTelegramWebAppAuth()) {
        await ensureWebTradingSession(walletAddress);
      }
      const res = await api.bridgeWithdrawL1({
        address: walletAddress,
        route: withdrawRoute,
        amountUsdc: amt,
      });
      onToast(`Withdraw submitted (${shortAddr(res.txHash)})`, "ok");
      loadState();
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Withdraw failed", "err");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      className="fixed inset-0 z-50 bg-black/75 backdrop-blur-sm flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        className="w-full max-w-lg rounded-[4px] border border-white/[0.12] bg-[#090a10] text-white shadow-2xl overflow-hidden flex flex-col"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="h-12 px-4 border-b border-white/[0.08] flex items-center justify-between shrink-0">
          <div className="flex items-center gap-2">
            <span className="w-2 h-2 rounded-[1px] bg-[#45f3ff]" />
            <span className="font-semibold text-[14.5px]">Lighter Core Bridge</span>
            {isUnified && (
              <span className="font-mono text-[9.5px] uppercase tracking-[0.06em] px-1.5 py-0.5 rounded-[2px] bg-[#45f3ff]/12 text-[#45f3ff] border border-[#45f3ff]/25">
                Unified
              </span>
            )}
          </div>
          <button
            type="button"
            onClick={onClose}
            className="text-[#8a8f9e] hover:text-white cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* Live Mainnet Balances Strip (fixed height whether connected or not) */}
        <div className="grid grid-cols-2 gap-2 px-4 py-2.5 bg-[#06060c] border-b border-white/[0.07] font-mono text-[11.5px] shrink-0">
          <div>
            <div className="text-[#6d7184] flex items-center gap-1.5">
              <span>Lighter Perps</span>
              {sessionStatus?.accountFound && sessionStatus.explorerUrl && (
                <a
                  href={sessionStatus.explorerUrl}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-0.5 text-[#3cffb2] hover:underline"
                >
                  #{sessionStatus.accountIndex}
                  <ExternalLink className="w-2.5 h-2.5" />
                </a>
              )}
            </div>
            <div className="text-white font-semibold mt-0.5 tabular-nums">
              {!walletAddress
                ? "—"
                : loadingSession && !sessionStatus
                  ? "…"
                  : fmtUsd(perpsAvail)}
              {sessionStatus?.accountFound && (
                <span className="text-[#7e8192] font-normal ml-1.5">
                  (Total {fmtUsd(sessionStatus.totalAssetValue)})
                </span>
              )}
            </div>
          </div>
          <div>
            <div className="text-[#6d7184]">Lighter Spot USDC</div>
            <div className="text-white font-semibold mt-0.5 tabular-nums">
              {!walletAddress
                ? "—"
                : loadingSession && !sessionStatus
                  ? "…"
                  : fmtUsd(spotAvail)}
              {walletAddress && !loadingSession && sessionStatus && !sessionStatus.accountFound && (
                <span className="text-[#f5c95c] font-normal ml-1.5">Unfunded</span>
              )}
              {isUnified && spotAvail <= 0.01 && perpsAvail > 0 && (
                <span className="text-[#45f3ff]/85 font-normal ml-1.5 text-[10.5px]">
                  Shared margin
                </span>
              )}
            </div>
          </div>
        </div>

        {/* Clean 3 Tabs */}
        <div className="grid grid-cols-3 border-b border-white/[0.07] font-mono text-[11.5px] shrink-0">
          {(
            [
              { id: "deposit", label: "Deposit" },
              { id: "route", label: "Perps ⇄ Spot" },
              { id: "withdraw", label: "Withdraw" },
            ] as const
          ).map((t) => (
            <button
              key={t.id}
              type="button"
              onClick={() => setTab(t.id)}
              className={`h-9 cursor-pointer transition-colors ${
                tab === t.id
                  ? "bg-white/[0.09] text-white font-semibold border-b-2 border-[#45f3ff]"
                  : "text-[#8a8f9e] hover:text-white"
              }`}
            >
              {t.label}
            </button>
          ))}
        </div>

        {/* Fixed Uniform Height Content Area (0px height jump across all 3 tabs) */}
        <div className="h-[364px] p-4 flex flex-col justify-between overflow-y-auto">
          {tab === "deposit" && (
            <>
              <div className="space-y-3">
                {/* Explicit From -> To route strip */}
                <div className="px-3 py-2 rounded-[3px] bg-[#06060c] border border-white/[0.07] flex items-center justify-between gap-2 font-mono text-[11px]">
                  <div className="min-w-0">
                    <span className="text-[#6d7184] block text-[9.5px] uppercase">From</span>
                    <span className="text-white font-semibold truncate block">
                      {activeNetwork.name} ({activeNetwork.tokenSymbol})
                    </span>
                  </div>
                  <ArrowRight className="w-3.5 h-3.5 text-[#45f3ff] shrink-0" />
                  <div className="min-w-0 text-right">
                    <span className="text-[#6d7184] block text-[9.5px] uppercase">To</span>
                    <span className="text-[#3cffb2] font-semibold truncate block">
                      Lighter Core{" "}
                      {walletAddress ? `(${shortAddr(walletAddress)})` : ""}
                    </span>
                  </div>
                </div>

                {/* Source Chain Grid (3 columns = compact 2 rows for all 6 networks) */}
                <div className="space-y-1.5">
                  <label className="text-[11px] font-mono text-[#7e8192]">
                    Select source chain
                  </label>
                  <div className="grid grid-cols-3 gap-1.5">
                    {networks.map((n) => (
                      <button
                        key={n.chainId}
                        type="button"
                        onClick={() => {
                          setSelectedChain(n.chainId);
                          setIntent(null);
                        }}
                        className={`h-8 px-2.5 rounded-[3px] border text-center font-mono text-[11.5px] cursor-pointer transition-colors truncate ${
                          selectedChain === n.chainId
                            ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white font-semibold"
                            : "bg-[#06060c] border-white/[0.08] text-[#a9aec0] hover:text-white"
                        }`}
                      >
                        {n.name}
                      </button>
                    ))}
                  </div>
                </div>

                {intent ? (
                  <div className="p-3 rounded-[3px] bg-[#06060c] border border-[#3cffb2]/35 space-y-2">
                    <div className="flex items-center justify-between text-[11px] font-mono">
                      <span className="text-[#3cffb2] font-semibold">
                        Deposit Address ({intent.networkName})
                      </span>
                      <button
                        type="button"
                        onClick={() => setIntent(null)}
                        className="text-[#7e8192] hover:text-white cursor-pointer"
                      >
                        Change amount
                      </button>
                    </div>
                    <div className="flex items-center justify-between gap-2 bg-white/[0.04] px-2.5 py-2 rounded-[2px]">
                      <code className="font-mono text-[11px] text-white break-all">
                        {intent.intentAddress}
                      </code>
                      <button
                        type="button"
                        onClick={() => copyAddr(intent.intentAddress)}
                        className="shrink-0 p-1.5 rounded-[2px] bg-white/[0.08] hover:bg-white/[0.15] cursor-pointer"
                      >
                        {copied ? (
                          <Check className="w-3.5 h-3.5 text-[#3cffb2]" />
                        ) : (
                          <Copy className="w-3.5 h-3.5" />
                        )}
                      </button>
                    </div>
                    <div className="flex items-center justify-between gap-2 text-[11px] font-mono">
                      <span className="text-white font-semibold">Min amount: 5 USDC</span>
                      <span className="text-[#8a8f9e]">Native USDC only</span>
                    </div>
                    <p className="text-[11px] text-[#8a8f9e] leading-snug">{intent.note}</p>
                  </div>
                ) : (
                  <>
                    <div className="space-y-1.5">
                      <div className="flex items-center justify-between text-[11px] font-mono">
                        <label className="text-[#7e8192]">Planned USDC Deposit (Min $5)</label>
                        <div className="flex items-center gap-1">
                          {DEPOSIT_PRESETS.map((p) => (
                            <button
                              key={p}
                              type="button"
                              onClick={() => setAmount(p)}
                              className={`px-1.5 py-0.5 rounded-[2px] text-[10px] border cursor-pointer transition-colors ${
                                amount === p
                                  ? "bg-[#45f3ff]/15 border-[#45f3ff]/40 text-[#45f3ff]"
                                  : "bg-[#06060c] border-white/[0.08] text-[#7e8192] hover:text-white"
                              }`}
                            >
                              ${p}
                            </button>
                          ))}
                        </div>
                      </div>
                      <input
                        type="number"
                        value={amount}
                        onChange={(e) => setAmount(e.target.value)}
                        className="w-full h-10 px-3 rounded-[3px] bg-[#06060c] border border-white/[0.1] outline-none font-mono text-[13px] text-white tabular-nums"
                      />
                    </div>

                    <p className="text-[11px] text-[#7e8192] leading-snug">
                      1. Choose source chain &rarr; 2. Generate your personal Lighter deposit address &rarr; 3. Send native USDC on {activeNetwork.name} (auto-credits Lighter Core).
                    </p>
                  </>
                )}
              </div>

              {intent ? (
                <button
                  type="button"
                  onClick={() => copyAddr(intent.intentAddress)}
                  className="w-full h-10 shrink-0 rounded-[3px] bg-[#3cffb2] hover:bg-[#5effc1] text-[#05060b] font-mono text-[12.5px] font-bold cursor-pointer inline-flex items-center justify-center gap-1.5"
                >
                  {copied ? <Check className="w-4 h-4" /> : <Copy className="w-4 h-4" />}
                  <span>{copied ? "Deposit Address Copied" : "Copy Deposit Address"}</span>
                </button>
              ) : (
                <button
                  type="button"
                  disabled={busy}
                  onClick={handleGenerateIntent}
                  className="w-full h-10 shrink-0 rounded-[3px] bg-[#3cffb2] hover:bg-[#5effc1] text-[#05060b] font-mono text-[12.5px] font-bold cursor-pointer disabled:opacity-50"
                >
                  {busy
                    ? "Generating..."
                    : `Generate ${activeNetwork.name} Deposit Address`}
                </button>
              )}
            </>
          )}

          {tab === "route" && (
            <>
              <div className="space-y-3">
                {/* Explicit From -> To route strip */}
                <div className="px-3 py-2 rounded-[3px] bg-[#06060c] border border-white/[0.07] flex items-center justify-between gap-2 font-mono text-[11px]">
                  <div className="min-w-0">
                    <span className="text-[#6d7184] block text-[9.5px] uppercase">From</span>
                    <span className="text-white font-semibold block tabular-nums">
                      {routeDir === "PS"
                        ? `Lighter Perps (${fmtUsd(perpsAvail)})`
                        : `Lighter Spot (${fmtUsd(spotAvail)})`}
                    </span>
                  </div>
                  <ArrowRight className="w-3.5 h-3.5 text-[#45f3ff] shrink-0" />
                  <div className="min-w-0 text-right">
                    <span className="text-[#6d7184] block text-[9.5px] uppercase">To</span>
                    <span className="text-[#3cffb2] font-semibold block tabular-nums">
                      {routeDir === "PS"
                        ? `Lighter Spot (${fmtUsd(spotAvail)})`
                        : `Lighter Perps (${fmtUsd(perpsAvail)})`}
                    </span>
                  </div>
                </div>

                {/* Direction toggle WITH available balances */}
                <div className="grid grid-cols-2 gap-1.5 font-mono text-[12px]">
                  <button
                    type="button"
                    onClick={() => setRouteDir("PS")}
                    className={`py-2 px-2.5 rounded-[3px] border cursor-pointer transition-colors ${
                      routeDir === "PS"
                        ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                        : "bg-[#06060c] border-white/[0.08] text-[#8a8f9e] hover:text-white"
                    }`}
                  >
                    <div className="font-semibold">Perps → Spot</div>
                    <div className="text-[10.5px] text-[#7e8192] mt-0.5 tabular-nums">
                      Avail {fmtUsd(perpsAvail)}
                    </div>
                  </button>
                  <button
                    type="button"
                    onClick={() => setRouteDir("SP")}
                    className={`py-2 px-2.5 rounded-[3px] border cursor-pointer transition-colors ${
                      routeDir === "SP"
                        ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                        : "bg-[#06060c] border-white/[0.08] text-[#8a8f9e] hover:text-white"
                    }`}
                  >
                    <div className="font-semibold">Spot → Perps</div>
                    <div className="text-[10.5px] text-[#7e8192] mt-0.5 tabular-nums">
                      Avail {fmtUsd(spotAvail)}
                    </div>
                  </button>
                </div>

                {/* Amount + percentage quick-fill */}
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between text-[11px] font-mono">
                    <span className="text-[#7e8192]">
                      Amount (Avail {fmtUsd(routeSourceAvail)})
                    </span>
                    <div className="flex items-center gap-1">
                      {PCT_PRESETS.map((pct) => (
                        <button
                          key={pct}
                          type="button"
                          onClick={() => applyPctAmount(routeSourceAvail, pct)}
                          className="px-1.5 py-0.5 rounded-[2px] text-[10px] bg-[#06060c] border border-white/[0.08] text-[#8a8f9e] hover:text-white hover:border-[#45f3ff]/40 cursor-pointer"
                        >
                          {pct === 100 ? "Max" : `${pct}%`}
                        </button>
                      ))}
                    </div>
                  </div>
                  <input
                    type="number"
                    value={amount}
                    onChange={(e) => setAmount(e.target.value)}
                    placeholder="USDC amount"
                    className="w-full h-10 px-3 rounded-[3px] bg-[#06060c] border border-white/[0.1] outline-none font-mono text-[13px] text-white tabular-nums"
                  />
                </div>

                <p className="text-[11px] text-[#7e8192] leading-snug">
                  {isUnified
                    ? "Your Lighter account uses Unified Margin — Perps and Spot already share available collateral."
                    : "Instant L2 transfer between your Lighter Perps margin and Spot USDC sub-balances."}
                </p>
              </div>

              <button
                type="button"
                disabled={busy}
                onClick={handleCoreRoute}
                className="w-full h-10 shrink-0 rounded-[3px] bg-[#45f3ff] hover:bg-[#6ef5ff] text-[#05060b] font-mono text-[12.5px] font-bold cursor-pointer disabled:opacity-50"
              >
                {busy
                  ? "Sign & Transferring..."
                  : `Move ${routeDir === "PS" ? "Perps → Spot" : "Spot → Perps"}`}
              </button>
            </>
          )}

          {tab === "withdraw" && (
            <>
              <div className="space-y-3">
                {/* Explicit From -> To route strip */}
                <div className="px-3 py-2 rounded-[3px] bg-[#06060c] border border-white/[0.07] flex items-center justify-between gap-2 font-mono text-[11px]">
                  <div className="min-w-0">
                    <span className="text-[#6d7184] block text-[9.5px] uppercase">From</span>
                    <span className="text-white font-semibold block tabular-nums">
                      Lighter {withdrawRoute === "SPOT" ? "Spot" : "Perps"} (
                      {fmtUsd(withdrawSourceAvail)})
                    </span>
                  </div>
                  <ArrowRight className="w-3.5 h-3.5 text-[#ff6678] shrink-0" />
                  <div className="min-w-0 text-right">
                    <span className="text-[#6d7184] block text-[9.5px] uppercase">To</span>
                    <span className="text-[#e2e5ef] font-semibold block truncate">
                      Ethereum {walletAddress ? `(${shortAddr(walletAddress)})` : ""}
                    </span>
                  </div>
                </div>

                {/* Source selector WITH live balances */}
                <div className="grid grid-cols-2 gap-1.5 font-mono text-[12px]">
                  <button
                    type="button"
                    onClick={() => setWithdrawRoute("PERPS")}
                    className={`py-2 px-2.5 rounded-[3px] border cursor-pointer transition-colors ${
                      withdrawRoute === "PERPS"
                        ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                        : "bg-[#06060c] border-white/[0.08] text-[#8a8f9e] hover:text-white"
                    }`}
                  >
                    <div className="font-semibold">Perps</div>
                    <div className="text-[10.5px] text-[#7e8192] mt-0.5 tabular-nums">
                      Avail {fmtUsd(perpsAvail)}
                    </div>
                  </button>
                  <button
                    type="button"
                    onClick={() => setWithdrawRoute("SPOT")}
                    className={`py-2 px-2.5 rounded-[3px] border cursor-pointer transition-colors ${
                      withdrawRoute === "SPOT"
                        ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                        : "bg-[#06060c] border-white/[0.08] text-[#8a8f9e] hover:text-white"
                    }`}
                  >
                    <div className="font-semibold">Spot</div>
                    <div className="text-[10.5px] text-[#7e8192] mt-0.5 tabular-nums">
                      Avail {fmtUsd(spotAvail)}
                    </div>
                  </button>
                </div>

                {/* Amount + percentage quick-fill */}
                <div className="space-y-1.5">
                  <div className="flex items-center justify-between text-[11px] font-mono">
                    <span className="text-[#7e8192]">
                      Amount (Avail {fmtUsd(withdrawSourceAvail)})
                    </span>
                    <div className="flex items-center gap-1">
                      {PCT_PRESETS.map((pct) => (
                        <button
                          key={pct}
                          type="button"
                          onClick={() => applyPctAmount(withdrawSourceAvail, pct)}
                          className="px-1.5 py-0.5 rounded-[2px] text-[10px] bg-[#06060c] border border-white/[0.08] text-[#8a8f9e] hover:text-white hover:border-[#45f3ff]/40 cursor-pointer"
                        >
                          {pct === 100 ? "Max" : `${pct}%`}
                        </button>
                      ))}
                    </div>
                  </div>
                  <input
                    type="number"
                    value={amount}
                    onChange={(e) => setAmount(e.target.value)}
                    placeholder="USDC amount"
                    className="w-full h-10 px-3 rounded-[3px] bg-[#06060c] border border-white/[0.1] outline-none font-mono text-[13px] text-white tabular-nums"
                  />
                </div>

                <p className="text-[11px] text-[#7e8192] leading-snug">
                  Bridges USDC from Lighter {withdrawRoute === "SPOT" ? "Spot" : "Perps"} back to your connected Ethereum L1 wallet.
                </p>
              </div>

              <button
                type="button"
                disabled={busy}
                onClick={handleWithdrawL1}
                className="w-full h-10 shrink-0 rounded-[3px] bg-[#f04760] hover:bg-[#ff5a70] text-white font-mono text-[12.5px] font-bold cursor-pointer disabled:opacity-50"
              >
                {busy ? "Submitting..." : "Withdraw to Ethereum"}
              </button>
            </>
          )}
        </div>
      </div>
    </div>
  );
};
