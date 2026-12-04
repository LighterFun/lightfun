import React, { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { Check, Copy, ExternalLink, LogOut, RefreshCw, Wallet, X } from "lucide-react";
import type { WebSessionStatus } from "../lib/api";
import { shortAddr } from "../lib/format";
import {
  connectWithWallet,
  getDetectedWallets,
  refreshDetectedWallets,
  subscribeDetectedWallets,
  type DetectedWallet,
} from "../lib/webWallet";

interface ConnectWalletModalProps {
  open: boolean;
  walletAddress: string | null;
  webSession: WebSessionStatus | null;
  onClose: () => void;
  onConnected: (address: string, walletName: string) => void;
  onDisconnect: () => void;
}

const INSTALL_WALLETS = [
  { name: "Rabby Wallet", url: "https://rabby.io" },
  { name: "MetaMask", url: "https://metamask.io/download/" },
  { name: "Phantom", url: "https://phantom.app/download" },
] as const;

export const ConnectWalletModal: React.FC<ConnectWalletModalProps> = ({
  open,
  walletAddress,
  webSession,
  onClose,
  onConnected,
  onDisconnect,
}) => {
  const [wallets, setWallets] = useState<DetectedWallet[]>(() => getDetectedWallets());
  const [connectingId, setConnectingId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    const sync = () => setWallets(getDetectedWallets());
    const unsub = subscribeDetectedWallets(sync);
    sync();
    return unsub;
  }, []);

  useEffect(() => {
    if (!open) return;
    setError(null);
    setConnectingId(null);
    setWallets(refreshDetectedWallets());

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !connectingId) {
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [open, connectingId, onClose]);

  if (!open) return null;

  const handleSelectWallet = async (w: DetectedWallet) => {
    setConnectingId(w.id);
    setError(null);
    try {
      const addr = await connectWithWallet(w);
      onConnected(addr, w.name);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Wallet connection failed");
    } finally {
      setConnectingId(null);
    }
  };

  const handleCopy = () => {
    if (!walletAddress) return;
    void navigator.clipboard.writeText(walletAddress);
    setCopied(true);
    setTimeout(() => setCopied(false), 1400);
  };

  return createPortal(
    <div
      role="dialog"
      aria-modal="true"
      aria-label={walletAddress ? "Wallet" : "Connect Wallet"}
      className="fixed inset-0 z-[10000] bg-black/78 flex items-center justify-center p-4"
      onClick={() => {
        if (!connectingId) onClose();
      }}
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="w-[min(calc(100vw-2rem),420px)] rounded-[4px] border border-white/[0.12] bg-[#090a10] text-white shadow-[0_24px_72px_rgba(0,0,0,0.88)] overflow-hidden"
      >
        {/* Header */}
        <div className="h-12 px-4 border-b border-white/[0.08] bg-[#0b0c12] flex items-center justify-between">
          <div className="flex items-center gap-2">
            <span
              className="w-2 h-2 rounded-[1px]"
              style={{ backgroundColor: walletAddress ? "#3cffb2" : "#45f3ff" }}
            />
            <span className="font-semibold text-[14px]">
              {walletAddress ? "Connected Wallet" : "Connect Wallet"}
            </span>
          </div>
          <button
            type="button"
            disabled={Boolean(connectingId)}
            onClick={onClose}
            aria-label="Close"
            className="text-[#8a8f9e] hover:text-white transition-colors disabled:opacity-40 cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-4 space-y-3">
          {walletAddress && (
            <div className="p-3 rounded-[3px] bg-[#06060c] border border-white/[0.08] space-y-2.5">
              <div className="flex items-center justify-between gap-2">
                <span className="font-mono text-[13px] font-semibold text-white">
                  {shortAddr(walletAddress)}
                </span>
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    onClick={handleCopy}
                    className="h-7 px-2 rounded-[3px] bg-white/[0.06] hover:bg-white/[0.12] text-[#d5d8e2] text-[11px] font-mono inline-flex items-center gap-1 cursor-pointer"
                  >
                    {copied ? (
                      <>
                        <Check className="w-3 h-3 text-[#3cffb2]" />
                        <span>Copied</span>
                      </>
                    ) : (
                      <>
                        <Copy className="w-3 h-3" />
                        <span>Copy</span>
                      </>
                    )}
                  </button>
                  {webSession?.accountFound && webSession.explorerUrl && (
                    <a
                      href={webSession.explorerUrl}
                      target="_blank"
                      rel="noreferrer"
                      className="h-7 px-2 rounded-[3px] bg-white/[0.06] hover:bg-white/[0.12] text-[#45f3ff] text-[11px] font-mono inline-flex items-center gap-1"
                    >
                      <span>#{webSession.accountIndex}</span>
                      <ExternalLink className="w-3 h-3" />
                    </a>
                  )}
                </div>
              </div>

              <button
                type="button"
                onClick={() => {
                  onDisconnect();
                  onClose();
                }}
                className="w-full h-9 rounded-[3px] bg-[#ff335c]/12 hover:bg-[#ff335c]/20 border border-[#ff335c]/35 text-[#ff6b89] font-mono text-[12px] font-semibold inline-flex items-center justify-center gap-1.5 transition-colors cursor-pointer"
              >
                <LogOut className="w-3.5 h-3.5" />
                <span>Disconnect</span>
              </button>
            </div>
          )}

          {error && (
            <div className="px-3 py-2 rounded-[3px] bg-[#ff335c]/12 border border-[#ff335c]/35 font-mono text-[11.5px] text-[#ff8aa0] leading-snug">
              {error}
            </div>
          )}

          {wallets.length > 0 ? (
            <div className="space-y-1.5">
              {walletAddress && (
                <div className="font-mono text-[10.5px] uppercase tracking-[0.1em] text-[#7e8192]">
                  Switch Wallet
                </div>
              )}
              {wallets.map((w) => {
                const isBusy = connectingId === w.id;
                return (
                  <button
                    key={w.id}
                    type="button"
                    disabled={Boolean(connectingId)}
                    onClick={() => void handleSelectWallet(w)}
                    className="w-full h-11 px-3 rounded-[3px] bg-[#06060c] hover:bg-white/[0.06] border border-white/[0.09] hover:border-[#45f3ff]/45 flex items-center justify-between gap-3 transition-colors disabled:opacity-50 cursor-pointer"
                  >
                    <span className="flex items-center gap-2.5 min-w-0">
                      {w.icon ? (
                        <img
                          src={w.icon}
                          alt={w.name}
                          className="w-6 h-6 rounded-[3px] object-contain shrink-0"
                        />
                      ) : (
                        <span className="w-6 h-6 rounded-[3px] bg-white/[0.07] inline-flex items-center justify-center shrink-0">
                          <Wallet className="w-3.5 h-3.5 text-[#45f3ff]" />
                        </span>
                      )}
                      <span className="text-[13px] font-semibold text-white truncate">
                        {w.name}
                      </span>
                    </span>
                    <span className="font-mono text-[10.5px] text-[#3cffb2] shrink-0">
                      {isBusy ? "Connecting..." : "Detected"}
                    </span>
                  </button>
                );
              })}
            </div>
          ) : (
            <div className="space-y-3">
              <div className="p-3 rounded-[3px] bg-[#06060c] border border-white/[0.08] space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <span className="text-[12.5px] font-medium text-white">
                    No EVM browser wallet detected
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      setError(null);
                      setWallets(refreshDetectedWallets());
                    }}
                    className="h-7 px-2 rounded-[3px] bg-white/[0.06] hover:bg-white/[0.12] text-[#d5d8e2] font-mono text-[11px] inline-flex items-center gap-1 cursor-pointer"
                  >
                    <RefreshCw className="w-3 h-3" />
                    <span>Refresh</span>
                  </button>
                </div>
                <p className="text-[11.5px] text-[#8a8f9e] leading-relaxed">
                  Install or unlock a browser wallet extension (or allow it in incognito / site access), then click Refresh.
                </p>
              </div>

              <div className="grid grid-cols-3 gap-1.5 font-mono text-[11.5px]">
                {INSTALL_WALLETS.map((item) => (
                  <a
                    key={item.name}
                    href={item.url}
                    target="_blank"
                    rel="noreferrer"
                    className="h-9 px-2 rounded-[3px] bg-white/[0.04] hover:bg-white/[0.09] border border-white/[0.09] text-[#d5d8e2] hover:text-white inline-flex items-center justify-center gap-1 transition-colors"
                  >
                    <span className="truncate">{item.name.split(" ")[0]}</span>
                    <ExternalLink className="w-3 h-3 shrink-0 opacity-70" />
                  </a>
                ))}
              </div>

              <a
                href="https://t.me/LightFun_Bot"
                target="_blank"
                rel="noreferrer"
                className="w-full h-10 rounded-[3px] bg-[#45f3ff] hover:bg-[#6ef5ff] text-[#05060b] font-mono text-[12px] font-bold inline-flex items-center justify-center gap-1.5 transition-colors"
              >
                <span>Open @LightFun_Bot in Telegram</span>
                <ExternalLink className="w-3.5 h-3.5" />
              </a>
            </div>
          )}
        </div>
      </div>
    </div>,
    document.body,
  );
};
