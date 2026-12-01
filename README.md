# LightFun

**Token Launchpad & Trading Terminal built natively on Lighter Core Mainnet — engineered for Day-1 Lighter EVM migration.**

- **Website:** [lightfun.trade](https://lightfun.trade)
- **Telegram Bot:** [t.me/LightFunBot](https://t.me/LightFunBot)
- **Telegram Chat:** [t.me/LightFunChat](https://t.me/LightFunChat)
- **X (Twitter):** [x.com/LightFun_Trade](https://x.com/LightFun_Trade)

LightFun lets creators launch and trade tokens immediately on **real Lighter Core Mainnet USDC** without waiting for Lighter EVM Mainnet, while preserving 100% compatibility with **Backed by Lighter PERPS**, **1-Hour Spot Holder Rewards**, and one-click ERC-20 + DEX LP migration the moment Lighter EVM launches.

**Fees (Web & Telegram Bot):**
- **LighterCore:** `0%`
- **LightFun:** `1%` (80% goes back to user tokens — Perp-backed & Holder reward mechanisms)

---

## Core Architecture

### 1. Dedicated Vault Per Token (`1 Token = 1 Master + 1 Subaccount`)

Every token launched on LightFun is permanently bound to its own isolated Lighter Core account pair, publicly verifiable in real time on [Lighter Explorer](https://app.lighter.xyz/explorer):

| Account | Role | Risk Isolation |
| :--- | :--- | :--- |
| **Master Vault (`masterAccountIndex`)** | Holds 100% of the token's bonding-curve USDC reserve. Receives BUY `L2Transfer` inflows and pays SELL redemptions. | **Zero leverage.** Never opens perp positions and cannot be liquidated. |
| **Strategy Subaccount (`subaccountIndex`)** | Owned by that exact token's Master (`0 USDC` internal transfer fee). Receives 80% of trading fees to run **Backed by Perps** (24h cycles + 0%-fee Buyback & Burn) or **Holder Rewards** (hourly spot purchases & real `L2Transfer` claims). | **Fully isolated.** A perp liquidation on the Subaccount can never touch the Master bonding-curve reserve. |

### 2. Self-Funding Vault Pool & Single-Transfer Launch Economics

- **Pre-warmed Pool (`VAULT_POOL_TARGET=5`):** The backend maintains a ready buffer of 5 activated Master + Subaccount pairs (each activated via Lighter's official 5 USDC Arbitrum/Base `createIntentAddress`).
- **One Single Transfer on Launch:** Launching a token costs a flat **5 USDC Creation Fee** plus optional **Initial Dev Buy**, combined into **one single `L2Transfer`** of `5 + DevBuy` USDC to the token's Master Vault:
  - `5 USDC` Creation Fee + `0.2%` protocol share of Dev Buy → swept to Treasury (auto-triggering pool refill back to 5 ready pairs).
  - `0.8%` strategy share of Dev Buy → routed free (`0 USDC` fee) internally to the token's Strategy Subaccount.
  - `99%` of Dev Buy → stays locked inside the Master Vault as live bonding-curve liquidity.
- **Transparent 1.00% Trade Fee:** Every BUY and SELL charges exactly **1.00%** (`80%` to the token's Strategy Subaccount, `20%` to LightFun Treasury).
- **Verifiable On-Chain Memo (`LF01`):** Every Lighter Core `L2Transfer` carries a deterministic 32-byte L1-signed memo (`LF01` magic + op type + launch hash + amount), making all reserves and flows auditable on-chain.

### 3. Day-1 Lighter EVM Migration Ready

Every launch exposes `GET /api/launches/{id}/migration-snapshot`, exporting a deterministic SHA-256-hashed cap table (exact 18-decimal ERC-20 Wei allocations) alongside the Master Vault's live on-chain USDC reserve — ready for 1:1 ERC-20 airdrop and DEX LP deployment on Lighter EVM Mainnet via the Solidity contracts in [`packages/contracts`](packages/contracts).

---

## Wallet Security & Privacy Model

LightFun is designed for full open-source auditability. See [`SECURITY.md`](SECURITY.md) for the complete cryptographic specification.

- **Telegram-Only Wallet Provisioning:** Managed wallets can **only** be created inside the Telegram bot and are cryptographically bound to a single `telegram_id`.
- **HKDF-SHA256 + AES-256-GCM + AAD (`v2`):** Every managed private key is encrypted under a unique key derived via `HKDF-SHA256(masterKey || userPinSecret, salt, "lightfun:v2:tg:<id>:addr:<addr>")` with the exact scope bound as Authenticated Associated Data (AAD). Ciphertext copied to another user or wallet fails authentication.
- **Optional Zero-Operator-Access Vault PIN (`/pin`, `/unlock`, `/lock`):** Users can set a personal PIN derived with memory-hard `scrypt(N=32768, r=8, p=1)`. The derived key lives **only in volatile RAM** (30-minute sliding TTL, zeroed on `/lock` or process restart) and is never persisted to disk or database. Even with full database + server key access, a locked PIN-protected wallet cannot be decrypted.
- **Authenticated Mutating Endpoints:** HTTP endpoints require HMAC-SHA256 verified Telegram WebApp `X-Telegram-Init-Data` for managed wallets, or non-custodial client-side signing (`POST /api/launches/{id}/trade/prepare` → browser wallet `personal_sign` → `POST /api/launches/{id}/trade/submit`).
- **Fail-Closed Startup:** Production mode (`ALLOW_PAPER_TRADING=false`) refuses to boot without a high-entropy `WALLET_ENCRYPTION_KEY`.

---

## Repository Layout

```text
apps/
  api/          Unified Go backend (HTTP/SSE API, Lighter Core settlement, Vault Pool, Telegram Bot)
  web/          React + TypeScript + Tailwind trading terminal
packages/
  shared/       Shared TypeScript schemas, bonding-curve math, and API types
  contracts/    Solidity contracts for Lighter EVM launchpad & L1InteropManager
design/         Brand assets and SVGs
```

---

## Quick Start

### Prerequisites

- Go `1.24+`
- Node.js `20+` and `pnpm 9.12+`

### Local Development

```bash
# Set WALLET_ENCRYPTION_KEY (openssl rand -hex 32)
# For local paper testing without real funds, also set:
# SETTLEMENT_MODE=PAPER ALLOW_PAPER_TRADING=true SEED_DEMO_LAUNCHES=true

pnpm install
pnpm build:web
pnpm dev:api
```

In a second terminal (hot-reloading web UI):

```bash
pnpm dev:web
```

### Verification & Tests

```bash
pnpm typecheck
pnpm test:api
pnpm build
```

### Docker Deployment

```bash
# Configure required env vars (WALLET_ENCRYPTION_KEY, TELEGRAM_BOT_TOKEN, REFILL_RPC_URL, REFILL_PRIVATE_KEY, TREASURY_ACCOUNT_INDEX)
docker compose up -d --build
```
