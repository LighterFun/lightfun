import { api, type WebSessionStatus } from "./api";

const SESSION_PREFIX = "lightfun_web_session:";
const WALLET_STORAGE_KEY = "lighterpad_wallet";

interface StoredSession {
  token: string;
  expiresAt: number;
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
  if (!window.ethereum) {
    throw new Error("MetaMask / Rabby wallet not detected in this browser");
  }
  try {
    const sig = (await window.ethereum.request({
      method: "personal_sign",
      params: [message, address],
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
 * triggers a single MetaMask/Rabby personal_sign prompt when authorization is needed.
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
