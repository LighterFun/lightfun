# Security Architecture — LightFun

LightFun is open-source so anyone can independently audit how user wallets, token vaults, and Lighter Core settlements are secured.

---

## 1. Per-User Cryptographic Wallet Isolation (`apps/api/crypto_vault.go`)

Managed trading wallets are created **exclusively inside the Telegram Bot** and strictly isolated per `telegram_id`:

1. **Envelope Format (`v2`):**
   ```text
   v2:<base64(32-byte CSPRNG salt || 12-byte GCM nonce || AES-256-GCM ciphertext+tag)>
   ```
2. **Per-Wallet Key Derivation:**
   - Input Key Material (IKM): `masterKeyBytes || userPinSecret` (where `userPinSecret` is 32 bytes derived from the user's personal Vault PIN if enabled, or empty otherwise).
   - KDF: `HKDF-SHA256(IKM, salt, info = scope)`.
   - Scope / AAD: `lightfun:v2:tg:<telegram_id>:addr:<lowercase_0x_address>`.
3. **Authenticated Associated Data (AAD):**
   - `AES-256-GCM` binds the exact `scope` string as AAD. Even if an attacker could swap ciphertext rows in SQLite between two Telegram accounts or two addresses, GCM authentication fails immediately.
4. **Memory Hygiene:**
   - Derived subkeys and user PIN secrets are explicitly wiped (`wipeBytes`) immediately after encryption/decryption.

---

## 2. Zero-Operator-Access Vault PIN Mode

Users who want **zero operator access** to their managed Telegram keys can enable a personal Vault PIN directly in Telegram DM:

- `/pin <4-32 chars>` — Immediately deletes the user's Telegram message, derives a 32-byte key via `scrypt(N=32768, r=8, p=1)`, re-encrypts all managed wallets for that `telegram_id` atomically inside a SQLite transaction, and stores only `salt` + `SHA-256(derivedKey || salt)` (never the PIN or derived key).
- `/unlock <pin>` — Deletes the DM message, verifies the PIN in constant time (`subtle.ConstantTimeCompare`), and holds the derived key in volatile RAM only (`UserVaultKeyring`, sliding 30-minute TTL).
- `/lock` — Immediately zeroes and removes the user's key from RAM.

When a PIN-protected vault is locked (or after a server restart), **neither the operator nor the backend process can decrypt or sign with that user's private keys** until the user unlocks via `/unlock`.

---

## 3. Caller Authentication & Access Control

- **No Anonymous Signing:** `lookupManagedL1PrivateKeyForUser(callerTgID, address)` strictly rejects `callerTgID <= 0` (`ErrUnauthorizedOwner`). Every wallet signing path (launch creation, bonding-curve trade, Lighter Core perp/spot order, route transfer, L1 withdrawal, limit orders) requires an authenticated Telegram owner.
- **Telegram WebApp Verification:** Mutating HTTP requests from the Telegram Mini App must include `X-Telegram-Init-Data`, verified with Telegram's official `HMAC-SHA256("WebAppData", botToken)` specification and a 24-hour `auth_date` freshness window.
- **Non-Custodial Browser Trading:** External web wallets (MetaMask, Rabby, etc.) never send private keys to the server. They use `POST /api/launches/{id}/trade/prepare` → client-side `personal_sign` of the Lighter Core `L2Transfer` payload → `POST /api/launches/{id}/trade/submit`.
- **Admin Endpoints:** Vault registration and reconciliation endpoints (`/api/admin/vaults/*`) require `Authorization: Bearer <ADMIN_API_TOKEN>` verified in constant time; if `ADMIN_API_TOKEN` is unset, admin routes stay disabled (`503`).

---

## 4. Fail-Closed Startup Checks (`Config.ValidateSecurity`)

- No deterministic fallback encryption keys exist anywhere in the codebase.
- In production (`ALLOW_PAPER_TRADING=false`), startup aborts immediately if `WALLET_ENCRYPTION_KEY` is missing or shorter than 32 characters.
- In local paper/dev mode (`ALLOW_PAPER_TRADING=true`), an ephemeral 32-byte CSPRNG key is generated per process if `WALLET_ENCRYPTION_KEY` is omitted.
- Token Vault keys (`token_vault_pool`) use dedicated scopes (`lightfun:v2:vault:<vault_id>:<role>`) separated from user wallets.

---

## 5. Reporting a Vulnerability

If you discover a security vulnerability, please **do not** open a public issue. Contact the maintainers privately with reproduction details so we can patch and disclose responsibly.
