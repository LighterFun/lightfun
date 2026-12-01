package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestHKDFScopedEncryptionAndCrossUserIsolation(t *testing.T) {
	masterKey := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	secret := "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"

	scopeA := walletScope(1001, "0x71C7656EC7ab88b098defB751B7401B5f6d8976F")
	scopeB := walletScope(1002, "0x71C7656EC7ab88b098defB751B7401B5f6d8976F")
	scopeOtherAddr := walletScope(1001, "0x1111111111111111111111111111111111111111")

	ct, err := encryptScopedSecret(secret, masterKey, nil, scopeA)
	if err != nil {
		t.Fatalf("encryptScopedSecret: %v", err)
	}
	if !strings.HasPrefix(ct, vaultEnvelopeV2Prefix) {
		t.Fatalf("expected v2 prefix, got %q", ct)
	}

	// Owner with exact scope decrypts cleanly
	pt, wasLegacy, err := decryptScopedSecret(ct, masterKey, nil, scopeA)
	if err != nil {
		t.Fatalf("decryptScopedSecret owner: %v", err)
	}
	if wasLegacy {
		t.Fatal("expected v2 ciphertext not flagged as legacy")
	}
	if pt != secret {
		t.Fatalf("secret mismatch: got %q want %q", pt, secret)
	}

	// Cross-user decryption MUST fail (AAD + HKDF info mismatch)
	if _, _, err := decryptScopedSecret(ct, masterKey, nil, scopeB); err == nil {
		t.Fatal("expected cross-user decryption to fail")
	}

	// Different address under same user MUST fail
	if _, _, err := decryptScopedSecret(ct, masterKey, nil, scopeOtherAddr); err == nil {
		t.Fatal("expected different-address decryption to fail")
	}

	// Wrong master key MUST fail
	if _, _, err := decryptScopedSecret(ct, "ffffffffffffffffffffffffffffffff", nil, scopeA); err == nil {
		t.Fatal("expected wrong master key decryption to fail")
	}
}

func TestVaultPinZeroOperatorAccessAndOwnerEnforcement(t *testing.T) {
	eng := newTestEngine(t)

	_, w1, err := eng.EnsureTgUser(5001, "alice", "Alice")
	if err != nil {
		t.Fatalf("EnsureTgUser alice: %v", err)
	}
	_, _, err = eng.EnsureTgUser(5002, "bob", "Bob")
	if err != nil {
		t.Fatalf("EnsureTgUser bob: %v", err)
	}

	_, origPriv0x, err := eng.ExportTgWalletPrivateKey(5001, w1.ID)
	if err != nil {
		t.Fatalf("ExportTgWalletPrivateKey before pin: %v", err)
	}
	origPriv := strings.TrimPrefix(origPriv0x, "0x")

	// Anonymous HTTP (callerTgID == 0) MUST NEVER decrypt managed wallet
	if _, err := eng.lookupManagedL1PrivateKeyForUser(0, w1.Address); !errors.Is(err, ErrUnauthorizedOwner) {
		t.Fatalf("expected ErrUnauthorizedOwner for anonymous caller, got %v", err)
	}

	// Another Telegram user (Bob) MUST NEVER decrypt Alice's wallet
	if _, err := eng.lookupManagedL1PrivateKeyForUser(5002, w1.Address); !errors.Is(err, ErrUnauthorizedOwner) {
		t.Fatalf("expected ErrUnauthorizedOwner for cross-user caller, got %v", err)
	}

	// Enable personal Vault PIN for Alice
	if err := eng.SetUserVaultPin(5001, "s3cr3t-pin!"); err != nil {
		t.Fatalf("SetUserVaultPin: %v", err)
	}
	if !eng.IsUserVaultUnlocked(5001) {
		t.Fatal("expected vault unlocked immediately after setting PIN")
	}

	// Lock vault -> zero-operator-access: even Alice cannot decrypt without /unlock
	eng.LockUserVault(5001)
	if eng.IsUserVaultUnlocked(5001) {
		t.Fatal("expected vault locked after LockUserVault")
	}
	if _, err := eng.lookupManagedL1PrivateKeyForUser(5001, w1.Address); !errors.Is(err, ErrVaultLocked) {
		t.Fatalf("expected ErrVaultLocked when vault locked, got %v", err)
	}

	// Wrong PIN MUST fail
	if err := eng.UnlockUserVault(5001, "wrong-pin"); err == nil {
		t.Fatal("expected UnlockUserVault with wrong PIN to fail")
	}

	// Correct PIN unlocks RAM session and recovers exact original key
	if err := eng.UnlockUserVault(5001, "s3cr3t-pin!"); err != nil {
		t.Fatalf("UnlockUserVault valid PIN: %v", err)
	}
	gotPriv, err := eng.lookupManagedL1PrivateKeyForUser(5001, w1.Address)
	if err != nil {
		t.Fatalf("lookup after unlock: %v", err)
	}
	if gotPriv != origPriv {
		t.Fatalf("recovered key mismatch after PIN re-encryption")
	}
}

func TestVerifyTelegramInitDataHMAC(t *testing.T) {
	botToken := "123456:ABC-DEF1234ghIkl-zyx57W2v1u123ew11"
	buildInitData := func(authDate int64, userJSON string) string {
		params := map[string]string{
			"auth_date": fmt.Sprintf("%d", authDate),
			"query_id":  "AAHdF6IQAAAAAN0XohDhrOrc",
			"user":      userJSON,
		}
		keys := make([]string, 0, len(params))
		for k := range params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+params[k])
		}
		dcs := strings.Join(parts, "\n")

		skMac := hmac.New(sha256.New, []byte("WebAppData"))
		skMac.Write([]byte(botToken))
		secretKey := skMac.Sum(nil)

		mac := hmac.New(sha256.New, secretKey)
		mac.Write([]byte(dcs))
		hashHex := hex.EncodeToString(mac.Sum(nil))

		vals := url.Values{}
		for k, v := range params {
			vals.Set(k, v)
		}
		vals.Set("hash", hashHex)
		return vals.Encode()
	}

	valid := buildInitData(time.Now().Unix(), `{"id":777888,"username":"trader"}`)
	auth, err := VerifyTelegramInitData(valid, botToken)
	if err != nil || auth == nil || auth.TelegramID != 777888 {
		t.Fatalf("expected valid tgID 777888, got (%+v, %v)", auth, err)
	}

	// Tampered payload MUST fail
	tampered := strings.Replace(valid, "777888", "999999", 1)
	if a, err := VerifyTelegramInitData(tampered, botToken); err == nil || a != nil {
		t.Fatalf("expected tampered initData to fail, got (%+v, %v)", a, err)
	}

	// Expired auth_date (>24h old) MUST fail
	expired := buildInitData(time.Now().Add(-48*time.Hour).Unix(), `{"id":777888}`)
	if a, err := VerifyTelegramInitData(expired, botToken); err == nil || a != nil {
		t.Fatalf("expected expired initData to fail, got (%+v, %v)", a, err)
	}
}

func TestConfigValidateSecurityFailClosed(t *testing.T) {
	prodWeak := Config{AllowPaperTrading: false, WalletEncKey: "short"}
	if err := prodWeak.ValidateSecurity(); err == nil {
		t.Fatal("expected ValidateSecurity to reject short key in live mode")
	}

	prodStrong := Config{
		AllowPaperTrading: false,
		WalletEncKey:      "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2",
	}
	if err := prodStrong.ValidateSecurity(); err != nil {
		t.Fatalf("expected ValidateSecurity to accept strong key, got %v", err)
	}
}

func TestEncodeLightFunMemoAndVaultPoolAndMigrationSnapshot(t *testing.T) {
	memo := EncodeLightFunMemo(MemoOpBuy, "lnch_12345", 25000)
	if string(memo[0:4]) != "LF01" {
		t.Fatalf("expected LF01 magic, got %q", string(memo[0:4]))
	}
	if memo[4] != MemoOpBuy {
		t.Fatalf("expected op %d, got %d", MemoOpBuy, memo[4])
	}

	// Vault pool manual register -> acquire -> release
	cfg := LoadConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "vaults.db")
	cfg.AllowPaperTrading = true
	cfg.SettlementMode = "PAPER"
	cfg.SeedDemoLaunches = true
	cfg.DefaultCoreUSDC = 5000
	cfg.DefaultEvmUSDC = 20000
	cfg.WalletEncKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	db, err := OpenDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	eng := NewEngine(cfg, db, NewLighterClient(cfg), NewEventHub())
	masterPriv, masterAddr, _ := GenerateEvmKeypair()
	apiPriv, _, _ := GenerateEvmKeypair()
	vid := "vault_test_001"
	encMaster, err := encryptScopedSecret(masterPriv, cfg.WalletEncKey, nil, tokenVaultScope(vid, "master"))
	if err != nil {
		t.Fatalf("encrypt master: %v", err)
	}
	encAPI, err := encryptScopedSecret(apiPriv, cfg.WalletEncKey, nil, tokenVaultScope(vid, "master_api"))
	if err != nil {
		t.Fatalf("encrypt api: %v", err)
	}
	now := time.Now().UnixMilli()
	if _, err := db.Exec(`INSERT INTO token_vault_pool (
		id, master_address, enc_master_privkey, master_account_index, subaccount_index,
		master_api_key_index, enc_master_api_privkey, master_api_pubkey,
		sub_api_key_index, enc_sub_api_privkey, sub_api_pubkey,
		activation_chain_id, status, created_at, updated_at
	) VALUES (?, ?, ?, 100101, 200202, 3, ?, 'pub', 3, ?, 'pub', '42161', 'READY', ?, ?)`,
		vid, masterAddr, encMaster, encAPI, encAPI, now, now); err != nil {
		t.Fatalf("seed ready vault: %v", err)
	}

	st := eng.vaults.Status()
	if st.ReadyCount != 1 {
		t.Fatalf("expected ReadyCount=1, got %+v", st)
	}
	acq, err := eng.vaults.AcquireReadyVault("lnch_test")
	if err != nil || acq.ID != vid || acq.MasterAccountIndex != 100101 || acq.SubaccountIndex != 200202 {
		t.Fatalf("AcquireReadyVault mismatch: v=%+v err=%v", acq, err)
	}
	eng.vaults.ReleaseVault(vid)
	if eng.vaults.Status().ReadyCount != 1 {
		t.Fatal("expected vault back in READY after ReleaseVault")
	}

	// Deterministic Day-1 Lighter EVM Migration Snapshot
	creator := "0x71C7656EC7ab88b098defB751B7401B5f6d8976F"
	mid := 1
	l, err := eng.CreateLaunch(CreateLaunchInput{
		Mode: "EVM_PERP_BACKED", Name: "Snapshot Token", Symbol: "SNAP",
		CreatorAddress: creator, InitialBuyUsdc: 200, PerpMarketID: &mid, PerpDirection: "LONG", PerpLeverage: 3,
	})
	if err != nil {
		t.Fatalf("CreateLaunch: %v", err)
	}
	snap, err := eng.ExportMigrationSnapshot(context.Background(), l.ID)
	if err != nil {
		t.Fatalf("ExportMigrationSnapshot: %v", err)
	}
	if snap.HoldersCount != 1 || len(snap.Holders) != 1 || snap.Holders[0].BalanceWei18 == "" || snap.SnapshotHash == "" {
		t.Fatalf("unexpected migration snapshot: %+v", snap)
	}
}
