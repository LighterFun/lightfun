import { api, type WebSessionStatus } from "./api";

const SESSION_PREFIX = "lightfun_web_session:";
const WALLET_STORAGE_KEY = "lighterpad_wallet";
const WALLET_RDNS_STORAGE_KEY = "lightfun_wallet_rdns";

export interface EIP1193Provider {
  request: (args: { method: string; params?: unknown[] }) => Promise<unknown>;
  on?: (event: string, listener: (...args: unknown[]) => void) => void;
  removeListener?: (event: string, listener: (...args: unknown[]) => void) => void;
  providers?: EIP1193Provider[];
  isRabby?: boolean;
  isMetaMask?: boolean;
  isPhantom?: boolean;
  isCoinbaseWallet?: boolean;
  isOkxWallet?: boolean;
  isOKExWallet?: boolean;
  isBraveWallet?: boolean;
  isTrust?: boolean;
  isTrustWallet?: boolean;
  isRainbow?: boolean;
  isZerion?: boolean;
  isBackpack?: boolean;
}

export interface DetectedWallet {
  id: string;
  name: string;
  rdns: string;
  icon?: string;
  provider: EIP1193Provider;
}

interface EIP6963ProviderInfo {
  uuid: string;
  name: string;
  icon: string;
  rdns: string;
}

interface EIP6963AnnounceEvent extends Event {
  detail?: {
    info?: EIP6963ProviderInfo;
    provider?: EIP1193Provider;
  };
}

interface StoredSession {
  token: string;
  expiresAt: number;
}

type WalletWindow = Window & {
  ethereum?: EIP1193Provider;
  rabby?: EIP1193Provider;
  phantom?: { ethereum?: EIP1193Provider };
  okxwallet?: EIP1193Provider;
  coinbaseWalletExtension?: EIP1193Provider;
  trustwallet?: EIP1193Provider;
};

const eip6963Map = new Map<string, DetectedWallet>();
const walletListeners = new Set<() => void>();
const providerChangeListeners = new Set<() => void>();
let discoveryInitialized = false;
let activeProvider: EIP1193Provider | null = null;
let cachedSnapshot: DetectedWallet[] = [];

function notifyWalletListeners(): void {
  cachedSnapshot = buildDetectedWallets();
  for (const fn of walletListeners) {
    fn();
  }
}

function notifyProviderChange(): void {
  for (const fn of providerChangeListeners) {
    fn();
  }
}

function inferLegacyWalletMeta(p: EIP1193Provider, fallbackName: string, fallbackRdns: string): {
  name: string;
  rdns: string;
} {
  if (p.isRabby) return { name: "Rabby Wallet", rdns: "io.rabby" };
  if (p.isPhantom) return { name: "Phantom", rdns: "app.phantom" };
  if (p.isOkxWallet || p.isOKExWallet) return { name: "OKX Wallet", rdns: "com.okex.wallet" };
  if (p.isRainbow) return { name: "Rainbow", rdns: "me.rainbow" };
  if (p.isZerion) return { name: "Zerion", rdns: "io.zerion.wallet" };
  if (p.isCoinbaseWallet) return { name: "Coinbase Wallet", rdns: "com.coinbase.wallet" };
  if (p.isTrust || p.isTrustWallet) return { name: "Trust Wallet", rdns: "com.trustwallet.app" };
  if (p.isBraveWallet) return { name: "Brave Wallet", rdns: "com.brave.wallet" };
  if (p.isBackpack) return { name: "Backpack", rdns: "app.backpack" };
  if (p.isMetaMask) return { name: "MetaMask", rdns: "io.metamask" };
  return { name: fallbackName, rdns: fallbackRdns };
}

function buildDetectedWallets(): DetectedWallet[] {
  const out: DetectedWallet[] = [];
  const seenProviders = new Set<EIP1193Provider>();
  const seenRdns = new Set<string>();

  const add = (w: DetectedWallet) => {
    if (!w.provider || typeof w.provider.request !== "function") return;
    if (seenProviders.has(w.provider)) return;
    const key = w.rdns.toLowerCase();
    if (seenRdns.has(key)) return;
    seenProviders.add(w.provider);
    seenRdns.add(key);
    out.push(w);
  };

  for (const w of eip6963Map.values()) {
    add(w);
  }

  if (typeof window !== "undefined") {
    const win = window as WalletWindow;

    const addLegacy = (
      provider: EIP1193Provider | undefined,
      fallbackName: string,
      fallbackRdns: string,
    ) => {
      if (!provider || typeof provider.request !== "function") return;
      const meta = inferLegacyWalletMeta(provider, fallbackName, fallbackRdns);
      add({
        id: `legacy:${meta.rdns}`,
        name: meta.name,
        rdns: meta.rdns,
        provider,
      });
    };

    if (Array.isArray(win.ethereum?.providers)) {
      win.ethereum.providers.forEach((p, idx) => {
        addLegacy(p, `Browser Wallet ${idx + 1}`, `injected.provider.${idx}`);
      });
    }

    addLegacy(win.rabby, "Rabby Wallet", "io.rabby");
    addLegacy(win.phantom?.ethereum, "Phantom", "app.phantom");
    addLegacy(win.okxwallet, "OKX Wallet", "com.okex.wallet");
    addLegacy(win.coinbaseWalletExtension, "Coinbase Wallet", "com.coinbase.wallet");
    addLegacy(win.trustwallet, "Trust Wallet", "com.trustwallet.app");
    addLegacy(win.ethereum, "Browser Wallet", "injected.ethereum");
  }

  return out;
}

export function initWalletDiscovery(): void {
  if (typeof window === "undefined" || discoveryInitialized) return;
  discoveryInitialized = true;

  const onAnnounce = (event: Event) => {
    const detail = (event as EIP6963AnnounceEvent).detail;
    const info = detail?.info;
    const provider = detail?.provider;
    if (!info || !provider || typeof provider.request !== "function") return;
    const key = (info.rdns || info.uuid || info.name).toLowerCase();
    eip6963Map.set(key, {
      id: info.uuid || key,
      name: info.name || "Browser Wallet",
      rdns: info.rdns || key,
      icon: info.icon || undefined,
      provider,
    });
    notifyWalletListeners();
  };

  window.addEventListener("eip6963:announceProvider", onAnnounce);
  window.dispatchEvent(new Event("eip6963:requestProvider"));
  cachedSnapshot = buildDetectedWallets();
}

export function refreshDetectedWallets(): DetectedWallet[] {
  initWalletDiscovery();
  if (typeof window !== "undefined") {
    window.dispatchEvent(new Event("eip6963:requestProvider"));
  }
  notifyWalletListeners();
  return cachedSnapshot;
}

export function getDetectedWallets(): DetectedWallet[] {
  initWalletDiscovery();
  const next = buildDetectedWallets();
  if (
    next.length !== cachedSnapshot.length ||
    next.some((w, i) => w.rdns !== cachedSnapshot[i]?.rdns || w.provider !== cachedSnapshot[i]?.provider)
  ) {
    cachedSnapshot = next;
  }
  return cachedSnapshot;
}

export function subscribeDetectedWallets(listener: () => void): () => void {
  initWalletDiscovery();
  walletListeners.add(listener);
  return () => {
    walletListeners.delete(listener);
  };
}

export function getActiveProvider(): EIP1193Provider | null {
  if (activeProvider) return activeProvider;
  const wallets = getDetectedWallets();
  try {
    const savedRdns = localStorage.getItem(WALLET_RDNS_STORAGE_KEY)?.trim().toLowerCase();
    if (savedRdns) {
      const matched = wallets.find((w) => w.rdns.toLowerCase() === savedRdns);
      if (matched) {
        activeProvider = matched.provider;
        return activeProvider;
      }
    }
  } catch {
    // ignore storage errors
  }
  if (wallets[0]) {
    return wallets[0].provider;
  }
  if (typeof window !== "undefined") {
    return (window as WalletWindow).ethereum ?? null;
  }
  return null;
}

export function setActiveWalletProvider(wallet: DetectedWallet | null): void {
  activeProvider = wallet?.provider ?? null;
  try {
    if (wallet?.rdns) {
      localStorage.setItem(WALLET_RDNS_STORAGE_KEY, wallet.rdns);
    } else {
      localStorage.removeItem(WALLET_RDNS_STORAGE_KEY);
    }
  } catch {
    // ignore
  }
  notifyProviderChange();
}

export function subscribeAccountsChanged(onAccountsChanged: (address: string | null) => void): () => void {
  let boundProvider: EIP1193Provider | null = null;
  const handler = (accounts: unknown) => {
    const list = Array.isArray(accounts) ? (accounts as string[]) : [];
    const next = list[0] && /^0x[a-fA-F0-9]{40}$/.test(list[0]) ? list[0] : null;
    onAccountsChanged(next);
  };

  const rebind = () => {
    const next = getActiveProvider();
    if (next === boundProvider) return;
    boundProvider?.removeListener?.("accountsChanged", handler);
    boundProvider = next;
    boundProvider?.on?.("accountsChanged", handler);
  };

  rebind();
  providerChangeListeners.add(rebind);
  walletListeners.add(rebind);

  return () => {
    providerChangeListeners.delete(rebind);
    walletListeners.delete(rebind);
    boundProvider?.removeListener?.("accountsChanged", handler);
    boundProvider = null;
  };
}

export async function connectWithWallet(wallet: DetectedWallet): Promise<string> {
  try {
    const reqAccounts = (await wallet.provider.request({
      method: "eth_requestAccounts",
    })) as string[] | undefined;

    let account = Array.isArray(reqAccounts) ? reqAccounts[0] : undefined;
    if (!account) {
      const fallback = (await wallet.provider.request({
        method: "eth_accounts",
      })) as string[] | undefined;
      account = Array.isArray(fallback) ? fallback[0] : undefined;
    }

    if (!account || !/^0x[a-fA-F0-9]{40}$/.test(account)) {
      throw new Error(`No unlocked account returned by ${wallet.name}`);
    }

    setActiveWalletProvider(wallet);
    try {
      localStorage.setItem(WALLET_STORAGE_KEY, account);
    } catch {
      // ignore
    }
    return account;
  } catch (err) {
    const e = err as { code?: number; message?: string } | undefined;
    if (e?.code === 4001) {
      throw new Error("Connection cancelled in wallet");
    }
    if (e?.code === -32002) {
      throw new Error(`Pending request in ${wallet.name} — open your extension to approve`);
    }
    throw new Error(e?.message || `Failed to connect ${wallet.name}`);
  }
}

export function disconnectActiveWallet(address?: string | null): void {
  clearStoredWebSessionToken(address);
  setActiveWalletProvider(null);
  try {
    localStorage.removeItem(WALLET_STORAGE_KEY);
  } catch {
    // ignore
  }
}

function utf8ToHex(str: string): string {
  const bytes = new TextEncoder().encode(str);
  let hex = "0x";
  for (let i = 0; i < bytes.length; i++) {
    hex += bytes[i].toString(16).padStart(2, "0");
  }
  return hex;
}

export function hasTelegramWebAppAuth(): boolean {
  try {
    const tg = (window as unknown as { Telegram?: { WebApp?: { initData?: string } } }).Telegram;
    return Boolean(tg?.WebApp?.initData?.trim());
  } catch {
    return false;
  }
}

export function getActiveStoredWallet(): string | null {
  try {
    const w = localStorage.getItem(WALLET_STORAGE_KEY)?.trim();
    return w && /^0x[a-fA-F0-9]{40}$/.test(w) ? w : null;
  } catch {
    return null;
  }
}

export function getStoredWebSessionToken(address?: string | null): string {
  try {
    const addr = (address || getActiveStoredWallet() || "").trim().toLowerCase();
    if (!addr) return "";
    const raw = localStorage.getItem(`${SESSION_PREFIX}${addr}`);
    if (!raw) return "";
    const parsed = JSON.parse(raw) as StoredSession;
    if (!parsed?.token || typeof parsed.expiresAt !== "number" || Date.now() >= parsed.expiresAt - 10_000) {
      localStorage.removeItem(`${SESSION_PREFIX}${addr}`);
      return "";
    }
    return parsed.token;
  } catch {
    return "";
  }
}

export function setStoredWebSessionToken(address: string, token: string, expiresAt: number): void {
  try {
    const addr = address.trim().toLowerCase();
    if (!addr || !token) return;
    localStorage.setItem(`${SESSION_PREFIX}${addr}`, JSON.stringify({ token, expiresAt }));
    window.dispatchEvent(new CustomEvent("lightfun:session-changed", { detail: { address: addr } }));
  } catch {
    // ignore storage quota errors
  }
}

export function clearStoredWebSessionToken(address?: string | null): void {
  try {
    const addr = (address || getActiveStoredWallet() || "").trim().toLowerCase();
    if (!addr) return;
    localStorage.removeItem(`${SESSION_PREFIX}${addr}`);
    window.dispatchEvent(new CustomEvent("lightfun:session-changed", { detail: { address: addr } }));
  } catch {
    // ignore
  }
}

export async function personalSign(address: string, message: string): Promise<string> {
  const provider = getActiveProvider();
  if (!provider) {
    throw new Error("No EVM browser wallet detected — connect Rabby, MetaMask, or Phantom");
  }
  try {
    const hexMsg = utf8ToHex(message);
    const sig = (await provider.request({
      method: "personal_sign",
      params: [hexMsg, address],
    })) as string;
    if (typeof sig !== "string" || !sig.startsWith("0x")) {
      throw new Error("Wallet returned an invalid signature");
    }
    return sig;
  } catch (err) {
    const code = (err as { code?: number })?.code;
    if (code === 4001) {
      throw new Error("Signature cancelled in wallet");
    }
    throw err instanceof Error ? err : new Error("Wallet signature failed");
  }
}

/**
 * Ensures the browser wallet has an active, on-chain registered Lighter Core API key (#5)
 * and a valid HMAC X-LightFun-Session token. Zero popups when already authorized;
 * triggers a single personal_sign prompt when authorization is needed.
 */
export async function ensureWebTradingSession(address: string): Promise<WebSessionStatus> {
  const status = await api.webSessionStatus(address);
  if (status.readyToTrade) {
    return status;
  }
  if (!status.accountFound) {
    throw new Error(
      "Lighter Core Mainnet account not found yet — deposit at least $5 USDC via Bridge -> Deposit",
    );
  }
  const prep = await api.prepareWebSession(address);
  const l1Sig = await personalSign(address, prep.l1SignatureBody);
  const verified = await api.verifyWebSession({
    intentId: prep.intentId,
    address,
    l1Sig,
  });
  setStoredWebSessionToken(address, verified.sessionToken, verified.expiresAt);
  return {
    ...status,
    keyRegistered: true,
    sessionValid: true,
    readyToTrade: true,
  };
}
