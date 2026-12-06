import React, { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { API_BASE } from "../lib/api";

const LIGHTER_CDN_BASE = "https://assets.lighter.xyz/fe/token";
const PLACEHOLDER_SYMBOL_RE = /^(?:PERP|SPOT)\s*#\d+$/i;
const SINGLE_TOKEN_OVERRIDES: Record<string, string> = {
  xaut: "/tokens/xaut.png",
};

export interface MarketAvatarDescriptor {
  symbol: string;
  kind: "PERP" | "SPOT" | "TOKEN";
  baseSymbol?: string;
  quoteSymbol?: string;
}

// Module-level caches persist across dropdown opens, tab switches, and route changes
const resolvedUrlCache = new Map<string, string>();
const failedUrlCache = new Set<string>();
const decodedImgCache = new Map<string, HTMLImageElement>();
const inflightPreloads = new Map<string, Promise<string | null>>();
const avatarListeners = new Map<string, Set<() => void>>();

const AVATAR_BUNDLE_STORAGE_KEY = "lf_avatar_bundle_v1";
let bundleHydrated = false;
let bundleFetchPromise: Promise<void> | null = null;

function applyAvatarBundleItems(items: Record<string, string>): void {
  const updatedKeys: string[] = [];
  for (const [rawKey, uri] of Object.entries(items)) {
    if (!uri || !uri.startsWith("data:")) continue;
    const sep = rawKey.indexOf(":");
    if (sep <= 0) continue;
    const kind = rawKey.slice(0, sep).toUpperCase();
    const sym = rawKey.slice(sep + 1).toUpperCase();
    if (!sym) continue;
    const primaryKey = `${kind}:${sym}:USDC`;
    if (resolvedUrlCache.get(primaryKey) !== uri) {
      resolvedUrlCache.set(primaryKey, uri);
      updatedKeys.push(primaryKey);
    }
    if (kind === "PERP") {
      const tokenKey = `TOKEN:${sym}:USDC`;
      if (!resolvedUrlCache.has(tokenKey)) {
        resolvedUrlCache.set(tokenKey, uri);
        updatedKeys.push(tokenKey);
      }
    }
  }
  for (const k of updatedKeys) {
    const listeners = avatarListeners.get(k);
    if (listeners) {
      for (const cb of listeners) cb();
    }
  }
}

/**
 * Hydrates ALL 227+ Perp/Spot/Token avatars instantaneously:
 * 1) Synchronously from localStorage before first React paint (0ms on repeat visits),
 * 2) Single ETag-validated HTTP request (/api/avatars/bundle) in parallel with boot.
 */
export function hydrateWebAvatarBundle(): Promise<void> {
  if (typeof window === "undefined") return Promise.resolve();

  let savedEtag = "";
  if (!bundleHydrated) {
    bundleHydrated = true;
    try {
      const cached = localStorage.getItem(AVATAR_BUNDLE_STORAGE_KEY);
      if (cached) {
        const parsed = JSON.parse(cached) as { etag?: string; items?: Record<string, string> };
        if (parsed?.etag) savedEtag = parsed.etag;
        if (parsed?.items && typeof parsed.items === "object") {
          applyAvatarBundleItems(parsed.items);
        }
      }
    } catch {
      // ignore corrupted storage
    }
  }

  if (bundleFetchPromise) return bundleFetchPromise;

  const headers: Record<string, string> = {};
  if (savedEtag) {
    headers["If-None-Match"] = savedEtag;
  }

  bundleFetchPromise = fetch(`${API_BASE}/api/avatars/bundle`, { headers })
    .then(async (res) => {
      if (res.status === 304 || !res.ok) return;
      const etag = res.headers.get("ETag") || "";
      const data = (await res.json()) as { items?: Record<string, string> };
      if (data?.items && typeof data.items === "object" && Object.keys(data.items).length > 0) {
        applyAvatarBundleItems(data.items);
        try {
          localStorage.setItem(
            AVATAR_BUNDLE_STORAGE_KEY,
            JSON.stringify({ etag, items: data.items }),
          );
        } catch {
          // storage quota full — RAM cache still stays 100% hot
        }
      }
    })
    .catch(() => {})
    .finally(() => {
      bundleFetchPromise = null;
    });

  return bundleFetchPromise;
}

function titlePart(s: string): string {
  const clean = s.trim().toLowerCase();
  if (!clean) return "Usdc";
  return clean[0].toUpperCase() + clean.slice(1);
}

function getRawBase(symbol: string, baseSymbol?: string): string {
  return (baseSymbol || symbol.split("/")[0] || symbol).trim();
}

function getAvatarKey(
  symbol: string,
  kind: "PERP" | "SPOT" | "TOKEN",
  baseSymbol?: string,
  quoteSymbol = "USDC",
): string {
  const rawBase = getRawBase(symbol, baseSymbol).toUpperCase();
  const cleanQuote = (quoteSymbol || "USDC").trim().toUpperCase();
  return `${kind}:${rawBase}:${cleanQuote}`;
}

function buildAvatarCandidates(
  symbol: string,
  kind: "PERP" | "SPOT" | "TOKEN",
  baseSymbol?: string,
  quoteSymbol = "USDC",
): string[] {
  const rawBase = getRawBase(symbol, baseSymbol);
  if (!rawBase || PLACEHOLDER_SYMBOL_RE.test(rawBase)) {
    return [];
  }
  const lower = rawBase.toLowerCase();
  const upper = rawBase.toUpperCase();

  if (kind === "TOKEN") {
    const urls: string[] = [];
    if (SINGLE_TOKEN_OVERRIDES[lower]) {
      urls.push(SINGLE_TOKEN_OVERRIDES[lower]);
    }
    if (lower.startsWith("rh") && lower.length > 2) {
      urls.push(`${LIGHTER_CDN_BASE}/${lower.slice(2)}.png`);
    }
    urls.push(
      `${LIGHTER_CDN_BASE}/${lower}.png`,
      `${API_BASE}/api/avatars/perp/${encodeURIComponent(rawBase)}`,
      `https://app.hyperliquid.xyz/coins/${upper}.svg`,
      `${API_BASE}/api/avatars/spot/${encodeURIComponent(rawBase)}`,
    );
    return Array.from(new Set(urls));
  }

  const urls: string[] = [
    `${API_BASE}/api/avatars/${kind === "SPOT" ? "spot" : "perp"}/${encodeURIComponent(rawBase)}`,
  ];

  if (kind === "SPOT") {
    const qTitle = titlePart(quoteSymbol);
    urls.push(
      `${LIGHTER_CDN_BASE}/${lower}${qTitle}.png`,
      `${LIGHTER_CDN_BASE}/${lower}.png`,
    );
    if (lower.startsWith("rh") && lower.length > 2) {
      urls.push(`${LIGHTER_CDN_BASE}/${lower.slice(2)}.png`);
    }
  } else {
    urls.push(`${LIGHTER_CDN_BASE}/${lower}.png`, `${LIGHTER_CDN_BASE}/${lower}.svg`);
    if (lower.startsWith("1000") && lower.length > 4) {
      const stripped = lower.slice(4);
      urls.push(`${LIGHTER_CDN_BASE}/${stripped}.png`, `${LIGHTER_CDN_BASE}/${stripped}.svg`);
    }
    urls.push(`https://app.hyperliquid.xyz/coins/${upper}.svg`);
  }

  return Array.from(new Set(urls));
}

function findFirstViableIndex(candidates: readonly string[], startIdx = 0): number {
  for (let i = startIdx; i < candidates.length; i++) {
    if (!failedUrlCache.has(candidates[i])) return i;
  }
  return candidates.length;
}

function markAvatarResolved(avatarKey: string, url: string, img?: HTMLImageElement): void {
  const already = resolvedUrlCache.get(avatarKey);
  resolvedUrlCache.set(avatarKey, url);
  if (img) {
    decodedImgCache.set(url, img);
  } else if (typeof Image !== "undefined" && !decodedImgCache.has(url)) {
    // Retain a decoded reference so the browser keeps the bitmap warm across unmounts
    const keep = new Image();
    keep.src = url;
    decodedImgCache.set(url, keep);
  }
  if (already !== url) {
    const listeners = avatarListeners.get(avatarKey);
    if (listeners) {
      for (const cb of listeners) cb();
    }
  }
}

function subscribeAvatarKey(avatarKey: string, cb: () => void): () => void {
  let set = avatarListeners.get(avatarKey);
  if (!set) {
    set = new Set();
    avatarListeners.set(avatarKey, set);
  }
  set.add(cb);
  return () => {
    const cur = avatarListeners.get(avatarKey);
    if (!cur) return;
    cur.delete(cb);
    if (cur.size === 0) avatarListeners.delete(avatarKey);
  };
}

function loadSingleImage(url: string): Promise<HTMLImageElement | null> {
  if (typeof Image === "undefined" || failedUrlCache.has(url)) {
    return Promise.resolve(null);
  }
  const existing = decodedImgCache.get(url);
  if (existing && existing.complete && existing.naturalWidth > 0) {
    return Promise.resolve(existing);
  }
  return new Promise((resolve) => {
    const img = new Image();
    img.decoding = "async";
    const done = (ok: boolean) => {
      img.onload = null;
      img.onerror = null;
      if (ok && img.naturalWidth > 0) {
        if (typeof img.decode === "function") {
          img.decode().catch(() => {}).finally(() => resolve(img));
        } else {
          resolve(img);
        }
      } else {
        failedUrlCache.add(url);
        resolve(null);
      }
    };
    img.onload = () => done(true);
    img.onerror = () => done(false);
    img.src = url;
    if (img.complete && img.naturalWidth > 0) {
      done(true);
    }
  });
}

function preloadSingleAvatar(item: MarketAvatarDescriptor): Promise<string | null> {
  const key = getAvatarKey(item.symbol, item.kind, item.baseSymbol, item.quoteSymbol);
  const existing = resolvedUrlCache.get(key);
  if (existing) return Promise.resolve(existing);

  const pending = inflightPreloads.get(key);
  if (pending) return pending;

  const candidates = buildAvatarCandidates(
    item.symbol,
    item.kind,
    item.baseSymbol,
    item.quoteSymbol,
  );
  if (candidates.length === 0) return Promise.resolve(null);

  const task = (async () => {
    for (const url of candidates) {
      if (failedUrlCache.has(url)) continue;
      const img = await loadSingleImage(url);
      if (img) {
        markAvatarResolved(key, url, img);
        return url;
      }
    }
    return null;
  })().finally(() => {
    inflightPreloads.delete(key);
  });

  inflightPreloads.set(key, task);
  return task;
}

const queuedPreloadKeys = new Set<string>();
const preloadQueue: MarketAvatarDescriptor[] = [];
let activePreloadWorkers = 0;
const MAX_PRELOAD_CONCURRENCY = 8;

function pumpPreloadQueue(): void {
  while (activePreloadWorkers < MAX_PRELOAD_CONCURRENCY && preloadQueue.length > 0) {
    const next = preloadQueue.shift();
    if (!next) break;
    activePreloadWorkers++;
    void preloadSingleAvatar(next).finally(() => {
      activePreloadWorkers--;
      pumpPreloadQueue();
    });
  }
}

/**
 * Warms browser HTTP + decoded memory caches for market avatars so lists,
 * headers, and market switcher dropdowns render icons immediately with zero flicker.
 */
export function preloadMarketAvatars(
  items: readonly MarketAvatarDescriptor[],
  prioritize = false,
): void {
  if (typeof window === "undefined" || items.length === 0) return;

  const toAdd: MarketAvatarDescriptor[] = [];
  for (const item of items) {
    const key = getAvatarKey(item.symbol, item.kind, item.baseSymbol, item.quoteSymbol);
    if (!key || resolvedUrlCache.has(key) || queuedPreloadKeys.has(key)) continue;
    const rawBase = getRawBase(item.symbol, item.baseSymbol);
    if (!rawBase || PLACEHOLDER_SYMBOL_RE.test(rawBase)) continue;
    queuedPreloadKeys.add(key);
    toAdd.push(item);
  }
  if (toAdd.length === 0) return;

  if (prioritize) {
    preloadQueue.unshift(...toAdd);
  } else {
    preloadQueue.push(...toAdd);
  }
  pumpPreloadQueue();
}

const FALLBACK_PALETTES = [
  { bg: "rgba(69, 243, 255, 0.14)", text: "#45f3ff" },
  { bg: "rgba(60, 255, 178, 0.14)", text: "#3cffb2" },
  { bg: "rgba(245, 201, 92, 0.14)", text: "#f5c95c" },
  { bg: "rgba(167, 139, 250, 0.16)", text: "#c4b5fd" },
  { bg: "rgba(255, 51, 92, 0.15)", text: "#ff6b8a" },
] as const;

function pickPalette(seed: string) {
  let h = 0;
  for (let i = 0; i < seed.length; i++) {
    h = (h * 31 + seed.charCodeAt(i)) >>> 0;
  }
  return FALLBACK_PALETTES[h % FALLBACK_PALETTES.length];
}

interface MarketAvatarProps {
  symbol: string;
  kind: "PERP" | "SPOT" | "TOKEN";
  baseSymbol?: string;
  quoteSymbol?: string;
  size?: number;
  framed?: boolean;
  priority?: boolean;
  className?: string;
}

export const MarketAvatar: React.FC<MarketAvatarProps> = React.memo(
  ({
    symbol,
    kind,
    baseSymbol,
    quoteSymbol = "USDC",
    size = 28,
    framed = false,
    priority = false,
    className = "",
  }) => {
    const avatarKey = getAvatarKey(symbol, kind, baseSymbol, quoteSymbol);
    const candidates = useMemo(
      () => buildAvatarCandidates(symbol, kind, baseSymbol, quoteSymbol),
      [symbol, kind, baseSymbol, quoteSymbol],
    );

    const cachedUrl = resolvedUrlCache.get(avatarKey) ?? null;

    const [state, setState] = useState<{
      key: string;
      idx: number;
      loadedSrc: string | null;
    }>(() => ({
      key: avatarKey,
      idx: findFirstViableIndex(candidates, 0),
      loadedSrc: cachedUrl,
    }));

    const imgRef = useRef<HTMLImageElement | null>(null);

    const activeIdx =
      state.key === avatarKey ? state.idx : findFirstViableIndex(candidates, 0);
    const src = cachedUrl ?? candidates[activeIdx] ?? null;
    const isDataUri = Boolean(src && src.startsWith("data:"));
    const isLoaded = Boolean(
      src && (isDataUri || cachedUrl === src || (state.key === avatarKey && state.loadedSrc === src)),
    );
    const allFailed = !src;

    // Pick up background preloader completion immediately without remounting
    useEffect(() => {
      if (cachedUrl) return;
      const already = resolvedUrlCache.get(avatarKey);
      if (already) {
        setState({ key: avatarKey, idx: 0, loadedSrc: already });
        return;
      }
      return subscribeAvatarKey(avatarKey, () => {
        const resolved = resolvedUrlCache.get(avatarKey);
        if (resolved) {
          setState({ key: avatarKey, idx: 0, loadedSrc: resolved });
        }
      });
    }, [avatarKey, cachedUrl]);

    // Synchronously catch images already present in the browser HTTP/memory cache before paint
    useLayoutEffect(() => {
      if (!src || isLoaded) return;
      const img = imgRef.current;
      if (img && img.complete && img.naturalWidth > 0) {
        markAvatarResolved(avatarKey, src);
        setState({ key: avatarKey, idx: activeIdx, loadedSrc: src });
      }
    }, [avatarKey, src, isLoaded, activeIdx]);

    const label = getRawBase(symbol, baseSymbol)
      .replace(/^1000/i, "")
      .replace(/^rh/i, "")
      .slice(0, 3)
      .toUpperCase();
    const pal = pickPalette(label);

    return (
      <span
        aria-hidden="true"
        style={{ width: size, height: size, minWidth: size, minHeight: size }}
        className={`relative inline-flex shrink-0 aspect-square items-center justify-center overflow-hidden select-none ${
          framed
            ? "rounded-full bg-[#0e111b] ring-1 ring-inset ring-white/[0.12]"
            : "bg-transparent"
        } ${className}`}
      >
        {src ? (
          <img
            ref={imgRef}
            key={src}
            src={src}
            alt=""
            loading={priority || isLoaded || isDataUri ? "eager" : "lazy"}
            decoding={isLoaded || isDataUri ? "sync" : "async"}
            fetchPriority={priority ? "high" : undefined}
            onLoad={(e) => {
              if (e.currentTarget.naturalWidth > 0) {
                markAvatarResolved(avatarKey, src);
                setState({ key: avatarKey, idx: activeIdx, loadedSrc: src });
              }
            }}
            onError={() => {
              failedUrlCache.add(src);
              const nextIdx = findFirstViableIndex(candidates, activeIdx + 1);
              setState({ key: avatarKey, idx: nextIdx, loadedSrc: null });
            }}
            className={`h-full w-full object-contain ${
              isLoaded ? "opacity-100" : "opacity-0"
            }`}
          />
        ) : null}

        {!isLoaded && !allFailed && (
          <span className="absolute inset-0 rounded-full bg-white/[0.06]" />
        )}

        {allFailed && (
          <span
            style={{
              backgroundColor: pal.bg,
              color: pal.text,
              fontSize: Math.max(9, Math.round(size * 0.34)),
            }}
            className="absolute inset-0 flex items-center justify-center rounded-full font-mono font-bold tracking-tight"
          >
            {label}
          </span>
        )}
      </span>
    );
  },
);
MarketAvatar.displayName = "MarketAvatar";
