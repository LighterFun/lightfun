import React, { useEffect, useState } from "react";
import type { DepositIntentResult, DepositNetwork } from "@lighter-pad/shared";
import { Check, Copy, X } from "lucide-react";
import { api, type WalletOverviewResponse } from "../lib/api";
import { fmtUsd, shortAddr } from "../lib/format";
import type { ToastKind } from "./ToastStack";

type BridgeTab = "deposit" | "route" | "evm" | "withdraw";

interface BridgeModalProps {
  open: boolean;
  walletAddress: string | null;
  onClose: () => void;
  onConnectWallet: () => void;
  onToast: (text: string, kind?: ToastKind) => void;
}

export const BridgeModal: React.FC<BridgeModalProps> = ({
  open,
  walletAddress,
  onClose,
  onConnectWallet,
  onToast,
}) => {
  const [tab, setTab] = useState<BridgeTab>("deposit");
  const [networks, setNetworks] = useState<DepositNetwork[]>([]);
  const [selectedChain, setSelectedChain] = useState("42161");
  const [amount, setAmount] = useState("100");
  const [intent, setIntent] = useState<DepositIntentResult | null>(null);
  const [wallet, setWallet] = useState<WalletOverviewResponse | null>(null);
  const [routeDir, setRouteDir] = useState<"PS" | "SP">("PS");
  const [evmDir, setEvmDir] = useState<"CE" | "EC">("EC");
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);

  const loadState = () => {
    api
      .bridgeNetworks()
      .then((res) => {
        setNetworks(res.networks);
        if (res.networks.length > 0 && !res.networks.some((n) => n.chainId === selectedChain)) {
          setSelectedChain(res.networks[0].chainId);
        }
      })
      .catch(() => {});
    if (walletAddress) {
      api
        .walletBalances(walletAddress)
        .then(setWallet)
        .catch(() => {});
    }
  };

  useEffect(() => {
    if (!open) return;
    setIntent(null);
    loadState();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, walletAddress]);

  if (!open) return null;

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
      onToast(err instanceof Error ? err.message : "Failed to generate intent", "err");
    } finally {
      setBusy(false);
    }
  };

  const handleCoreRoute = async () => {
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    setBusy(true);
    try {
      const res = await api.bridgeCoreRoute({
        address: walletAddress,
        fromRoute: routeDir === "PS" ? "PERPS" : "SPOT",
        toRoute: routeDir === "PS" ? "SPOT" : "PERPS",
        amountUsdc: Number(amount) || 0,
      });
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

  const handleEvmBridge = async () => {
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    setBusy(true);
    try {
      const fromRealm = evmDir === "CE" ? "LIGHTER_CORE" : "LIGHTER_EVM";
      const toRealm = evmDir === "CE" ? "LIGHTER_EVM" : "LIGHTER_CORE";
      const res = await api.bridgeUsdc(walletAddress, fromRealm, toRealm, Number(amount) || 0);
      setWallet(res.wallet);
      onToast(`Bridged ${fmtUsd(Number(amount) || 0)} ${evmDir === "CE" ? "Core → EVM" : "EVM → Core"}`, "ok");
    } catch (err) {
      onToast(err instanceof Error ? err.message : "Bridge failed", "err");
    } finally {
      setBusy(false);
    }
  };

  const handleWithdrawL1 = async () => {
    if (!walletAddress) {
      onConnectWallet();
      return;
    }
    setBusy(true);
    try {
      const res = await api.bridgeWithdrawL1({
        address: walletAddress,
        route: "PERPS",
        amountUsdc: Number(amount) || 0,
      });
      onToast(`L1 Withdraw submitted (${shortAddr(res.txHash)})`, "ok");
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
        className="w-full max-w-lg rounded-[4px] border border-white/[0.12] bg-[#090a10] text-white shadow-2xl overflow-hidden"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="h-12 px-4 border-b border-white/[0.08] flex items-center justify-between">
          <div className="flex items-center gap-2">
            <span className="w-2 h-2 rounded-[1px] bg-[#45f3ff]" />
            <span className="font-semibold text-[14.5px]">Lighter Bridge &amp; Deposits</span>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="text-[#8a8f9e] hover:text-white cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* Live Balances Strip */}
        {wallet && (
          <div className="grid grid-cols-2 gap-2 px-4 py-2.5 bg-[#06060c] border-b border-white/[0.07] font-mono text-[11.5px]">
            <div>
              <div className="text-[#6d7184]">Lighter Core (Mainnet L2)</div>
              <div className="text-white font-semibold mt-0.5">
                {fmtUsd(wallet.lighterCore.totalCoreUsdc)}
                {wallet.lighterCore.onChain.found && (
                  <span className="text-[#3cffb2] ml-1.5">
                    (Avail {fmtUsd(wallet.lighterCore.tradingUsdc)})
                  </span>
                )}
              </div>
            </div>
            <div>
              <div className="text-[#6d7184]">Lighter EVM (Devnet)</div>
              <div className="text-white font-semibold mt-0.5">
                {fmtUsd(wallet.lighterEvm.totalEvmUsdc)}
                {wallet.lighterEvm.onChain.reachable && (
                  <span className="text-[#45f3ff] ml-1.5">
                    ({wallet.lighterEvm.onChain.eth.toFixed(3)} ETH)
                  </span>
                )}
              </div>
            </div>
          </div>
        )}

        {/* Tabs */}
        <div className="grid grid-cols-4 border-b border-white/[0.07] font-mono text-[11.5px]">
          {(
            [
              { id: "deposit", label: "Deposit" },
              { id: "route", label: "Perps ⇄ Spot" },
              { id: "evm", label: "Core ⇄ EVM" },
              { id: "withdraw", label: "Withdraw L1" },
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

        <div className="p-4 space-y-3.5">
          {tab === "deposit" && (
            <>
              <div className="space-y-1.5">
                <label className="text-[11px] font-mono text-[#7e8192]">Source Network (Free Lighter Intent)</label>
                <div className="grid grid-cols-2 gap-1.5">
                  {networks.map((n) => (
                    <button
                      key={n.chainId}
                      type="button"
                      onClick={() => {
                        setSelectedChain(n.chainId);
                        setIntent(null);
                      }}
                      className={`px-3 py-2 rounded-[3px] border text-left font-mono text-[12px] cursor-pointer transition-colors ${
                        selectedChain === n.chainId
                          ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                          : "bg-[#06060c] border-white/[0.08] text-[#a9aec0] hover:text-white"
                      }`}
                    >
                      {n.name}
                    </button>
                  ))}
                </div>
              </div>

              <div className="space-y-1">
                <label className="text-[11px] font-mono text-[#7e8192]">Planned USDC Deposit (Min $5)</label>
                <input
                  type="number"
                  value={amount}
                  onChange={(e) => setAmount(e.target.value)}
                  className="w-full h-10 px-3 rounded-[3px] bg-[#06060c] border border-white/[0.1] outline-none font-mono text-[13px] text-white"
                />
              </div>

              {intent ? (
                <div className="p-3 rounded-[3px] bg-[#06060c] border border-[#3cffb2]/35 space-y-2">
                  <div className="text-[11.5px] font-mono text-[#3cffb2]">
                    Deposit Address ({intent.networkName})
                  </div>
                  <div className="flex items-center justify-between gap-2 bg-white/[0.04] px-2.5 py-2 rounded-[2px]">
                    <code className="font-mono text-[11.5px] text-white break-all">
                      {intent.intentAddress}
                    </code>
                    <button
                      type="button"
                      onClick={() => copyAddr(intent.intentAddress)}
                      className="shrink-0 p-1.5 rounded-[2px] bg-white/[0.08] hover:bg-white/[0.15] cursor-pointer"
                    >
                      {copied ? <Check className="w-3.5 h-3.5 text-[#3cffb2]" /> : <Copy className="w-3.5 h-3.5" />}
                    </button>
                  </div>
                  <p className="text-[11.5px] text-[#8a8f9e]">{intent.note}</p>
                </div>
              ) : (
                <button
                  type="button"
                  disabled={busy}
                  onClick={handleGenerateIntent}
                  className="w-full h-10 rounded-[3px] bg-[#3cffb2] hover:bg-[#5effc1] text-[#05060b] font-mono text-[12.5px] font-bold cursor-pointer disabled:opacity-50"
                >
                  {busy ? "Generating..." : "Generate Deposit Address"}
                </button>
              )}
            </>
          )}

          {tab === "route" && (
            <>
              <div className="grid grid-cols-2 gap-1.5 font-mono text-[12px]">
                <button
                  type="button"
                  onClick={() => setRouteDir("PS")}
                  className={`h-9 rounded-[3px] border cursor-pointer ${
                    routeDir === "PS"
                      ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                      : "bg-[#06060c] border-white/[0.08] text-[#8a8f9e]"
                  }`}
                >
                  Perps → Spot
                </button>
                <button
                  type="button"
                  onClick={() => setRouteDir("SP")}
                  className={`h-9 rounded-[3px] border cursor-pointer ${
                    routeDir === "SP"
                      ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                      : "bg-[#06060c] border-white/[0.08] text-[#8a8f9e]"
                  }`}
                >
                  Spot → Perps
                </button>
              </div>
              <input
                type="number"
                value={amount}
                onChange={(e) => setAmount(e.target.value)}
                placeholder="USDC amount"
                className="w-full h-10 px-3 rounded-[3px] bg-[#06060c] border border-white/[0.1] outline-none font-mono text-[13px] text-white"
              />
              <button
                type="button"
                disabled={busy}
                onClick={handleCoreRoute}
                className="w-full h-10 rounded-[3px] bg-[#45f3ff] hover:bg-[#6ef5ff] text-[#05060b] font-mono text-[12.5px] font-bold cursor-pointer disabled:opacity-50"
              >
                {busy ? "Transferring..." : "Transfer on Lighter Core"}
              </button>
            </>
          )}

          {tab === "evm" && (
            <>
              <div className="grid grid-cols-2 gap-1.5 font-mono text-[12px]">
                <button
                  type="button"
                  onClick={() => setEvmDir("EC")}
                  className={`h-9 rounded-[3px] border cursor-pointer ${
                    evmDir === "EC"
                      ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                      : "bg-[#06060c] border-white/[0.08] text-[#8a8f9e]"
                  }`}
                >
                  Lighter EVM → Core
                </button>
                <button
                  type="button"
                  onClick={() => setEvmDir("CE")}
                  className={`h-9 rounded-[3px] border cursor-pointer ${
                    evmDir === "CE"
                      ? "bg-[#45f3ff]/12 border-[#45f3ff]/45 text-white"
                      : "bg-[#06060c] border-white/[0.08] text-[#8a8f9e]"
                  }`}
                >
                  Lighter Core → EVM
                </button>
              </div>
              <input
                type="number"
                value={amount}
                onChange={(e) => setAmount(e.target.value)}
                placeholder="USDC amount"
                className="w-full h-10 px-3 rounded-[3px] bg-[#06060c] border border-white/[0.1] outline-none font-mono text-[13px] text-white"
              />
              <button
                type="button"
                disabled={busy}
                onClick={handleEvmBridge}
                className="w-full h-10 rounded-[3px] bg-[#45f3ff] hover:bg-[#6ef5ff] text-[#05060b] font-mono text-[12.5px] font-bold cursor-pointer disabled:opacity-50"
              >
                {busy ? "Submitting..." : "Bridge On-Chain USDC"}
              </button>
            </>
          )}

          {tab === "withdraw" && (
            <>
              <p className="text-[12px] text-[#8a8f9e]">
                Submit a signed L2 withdrawal from your Lighter Core Mainnet account back to your L1
                Ethereum address ({walletAddress ? shortAddr(walletAddress) : "connect wallet"}).
              </p>
              <input
                type="number"
                value={amount}
                onChange={(e) => setAmount(e.target.value)}
                placeholder="USDC amount"
                className="w-full h-10 px-3 rounded-[3px] bg-[#06060c] border border-white/[0.1] outline-none font-mono text-[13px] text-white"
              />
              <button
                type="button"
                disabled={busy}
                onClick={handleWithdrawL1}
                className="w-full h-10 rounded-[3px] bg-[#ff335c] hover:bg-[#ff4b70] text-white font-mono text-[12.5px] font-bold cursor-pointer disabled:opacity-50"
              >
                {busy ? "Submitting..." : "Withdraw to Ethereum L1"}
              </button>
            </>
          )}
        </div>
      </div>
    </div>
  );
};
