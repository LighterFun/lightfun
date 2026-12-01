package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"
	"golang.org/x/crypto/scrypt"
)

const (
	vaultEnvelopeV2Prefix = "v2:"
	vaultSaltLen          = 16
	vaultPinKeyLen        = 32
	vaultPinSessionTTL    = 30 * time.Minute
	initDataMaxAgeSec     = 86_400 // 24 hours
)

var (
	ErrVaultLocked       = errors.New("wallet vault is locked — unlock with /unlock <pin> in Telegram DM")
	ErrUnauthorizedOwner = errors.New("unauthorized: wallet belongs to a different Telegram account")
	ErrWeakMasterKey     = errors.New("WALLET_ENCRYPTION_KEY must be set (>= 32 chars) in live mode")
)

// wipeBytes zeroes a sensitive byte buffer in place to minimize key residency in RAM.
func wipeBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// deriveScopedKey uses HKDF-SHA256 to derive an isolated 256-bit AES key bound to a unique scope
// (e.g. a specific Telegram user + wallet address or a specific token vault) and optional user secret.
func deriveScopedKey(masterKey string, userSecret, salt []byte, scope string) ([]byte, error) {
	if len(masterKey) == 0 {
		return nil, errors.New("empty encryption master key")
	}
	ikm := make([]byte, 0, len(masterKey)+len(userSecret)+1)
	ikm = append(ikm, []byte(masterKey)...)
	if len(userSecret) > 0 {
		ikm = append(ikm, 0x00)
		ikm = append(ikm, userSecret...)
	}
	defer wipeBytes(ikm)

	r := hkdf.New(sha256.New, ikm, salt, []byte(scope))
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		wipeBytes(key)
		return nil, err
	}
	return key, nil
}

func walletScope(telegramID int64, address string) string {
	return fmt.Sprintf("lightfun:v2:tg:%d:addr:%s", telegramID, strings.ToLower(strings.TrimSpace(address)))
}

func tokenVaultScope(vaultID, role string) string {
	return fmt.Sprintf("lightfun:v2:vault:%s:role:%s", strings.TrimSpace(vaultID), strings.TrimSpace(role))
}

// encryptScopedSecret encrypts plaintext using HKDF-SHA256 + AES-256-GCM with AAD bound to scope.
// Ciphertext cannot be transplanted to another Telegram ID, address, or vault role.
func encryptScopedSecret(plaintext, masterKey string, userSecret []byte, scope string) (string, error) {
	salt := make([]byte, vaultSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", err
	}
	key, err := deriveScopedKey(masterKey, userSecret, salt, scope)
	if err != nil {
		return "", err
	}
	defer wipeBytes(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}

	aad := []byte(scope)
	pt := []byte(plaintext)
	defer wipeBytes(pt)

	ct := gcm.Seal(nil, nonce, pt, aad)
	blob := make([]byte, 0, len(salt)+len(nonce)+len(ct))
	blob = append(blob, salt...)
	blob = append(blob, nonce...)
	blob = append(blob, ct...)
	return vaultEnvelopeV2Prefix + base64.StdEncoding.EncodeToString(blob), nil
}

// decryptScopedSecret decrypts a v2 HKDF+AES-256-GCM+AAD envelope (or falls back to v1 legacy format
// when userSecret is empty so existing encrypted rows can be transparently migrated).
func decryptScopedSecret(encoded, masterKey string, userSecret []byte, scope string) (string, bool, error) {
	if encoded == "" {
		return "", false, errors.New("watch-only wallet has no private key")
	}
	if !strings.HasPrefix(encoded, vaultEnvelopeV2Prefix) {
		if len(userSecret) > 0 {
			return "", false, errors.New("legacy ciphertext incompatible with PIN-protected vault")
		}
		pt, err := decryptSecret(encoded, masterKey)
		return pt, true, err
	}

	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, vaultEnvelopeV2Prefix))
	if err != nil {
		return "", false, err
	}
	if len(raw) < vaultSaltLen+12+16 {
		return "", false, errors.New("corrupted v2 key envelope")
	}
	salt := raw[:vaultSaltLen]
	key, err := deriveScopedKey(masterKey, userSecret, salt, scope)
	if err != nil {
		return "", false, err
	}
	defer wipeBytes(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", false, err
	}
	ns := gcm.NonceSize()
	if len(raw) < vaultSaltLen+ns+gcm.Overhead() {
		return "", false, errors.New("truncated v2 key envelope")
	}
	nonce := raw[vaultSaltLen : vaultSaltLen+ns]
	ct := raw[vaultSaltLen+ns:]

	pt, err := gcm.Open(nil, nonce, ct, []byte(scope))
	if err != nil {
		return "", false, errors.New("key authentication failed (wrong PIN, scope, or master key)")
	}
	defer wipeBytes(pt)
	return string(pt), false, nil
}

// deriveUserPinKey computes a memory-hard scrypt secret from a user's personal Vault PIN/passphrase.
// Neither the PIN nor the derived secret is ever persisted to disk.
func deriveUserPinKey(pin string, salt []byte) ([]byte, error) {
	return scrypt.Key([]byte(pin), salt, 32768, 8, 1, vaultPinKeyLen)
}

func hashPinVerifier(derivedKey, salt []byte) string {
	mac := hmac.New(sha256.New, derivedKey)
	_, _ = mac.Write([]byte("lightfun:pin-verifier:v2:"))
	_, _ = mac.Write(salt)
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyPinKey(derivedKey, salt []byte, expectedHex string) bool {
	got := hashPinVerifier(derivedKey, salt)
	return subtle.ConstantTimeCompare([]byte(got), []byte(strings.ToLower(strings.TrimSpace(expectedHex)))) == 1
}

type unlockedPinSession struct {
	key       []byte
	expiresAt time.Time
}

// UserVaultKeyring holds per-user unlocked PIN secrets strictly in volatile RAM with sliding TTL.
// When locked or after restart, even an operator with DB + WALLET_ENCRYPTION_KEY cannot decrypt PIN-protected wallets.
type UserVaultKeyring struct {
	mu       sync.Mutex
	sessions map[int64]*unlockedPinSession
}

func NewUserVaultKeyring() *UserVaultKeyring {
	return &UserVaultKeyring{sessions: make(map[int64]*unlockedPinSession)}
}

func (k *UserVaultKeyring) Set(telegramID int64, derivedKey []byte) {
	if k == nil || telegramID <= 0 || len(derivedKey) == 0 {
		return
	}
	cp := make([]byte, len(derivedKey))
	copy(cp, derivedKey)

	k.mu.Lock()
	if prev, ok := k.sessions[telegramID]; ok && prev != nil {
		wipeBytes(prev.key)
	}
	k.sessions[telegramID] = &unlockedPinSession{
		key:       cp,
		expiresAt: time.Now().Add(vaultPinSessionTTL),
	}
	k.mu.Unlock()
}

func (k *UserVaultKeyring) Get(telegramID int64) ([]byte, bool) {
	if k == nil || telegramID <= 0 {
		return nil, false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	sess, ok := k.sessions[telegramID]
	if !ok || sess == nil {
		return nil, false
	}
	if time.Now().After(sess.expiresAt) {
		wipeBytes(sess.key)
		delete(k.sessions, telegramID)
		return nil, false
	}
	sess.expiresAt = time.Now().Add(vaultPinSessionTTL)
	cp := make([]byte, len(sess.key))
	copy(cp, sess.key)
	return cp, true
}

func (k *UserVaultKeyring) Lock(telegramID int64) {
	if k == nil || telegramID <= 0 {
		return
	}
	k.mu.Lock()
	if prev, ok := k.sessions[telegramID]; ok && prev != nil {
		wipeBytes(prev.key)
	}
	delete(k.sessions, telegramID)
	k.mu.Unlock()
}

// VerifiedTelegramAuth represents a cryptographically verified Telegram Mini App user session.
type VerifiedTelegramAuth struct {
	TelegramID int64
	Username   string
	FirstName  string
	AuthDate   int64
}

// VerifyTelegramInitData validates Telegram WebApp initData using HMAC-SHA256 per Telegram's official spec.
// Returns the verified Telegram user ID so HTTP requests can never impersonate another user's managed wallet.
func VerifyTelegramInitData(initData, botToken string) (*VerifiedTelegramAuth, error) {
	initData = strings.TrimSpace(initData)
	botToken = strings.TrimSpace(botToken)
	if initData == "" {
		return nil, errors.New("missing Telegram initData")
	}
	if botToken == "" {
		return nil, errors.New("Telegram bot token not configured")
	}
	vals, err := url.ParseQuery(initData)
	if err != nil {
		return nil, fmt.Errorf("invalid initData query: %w", err)
	}
	gotHash := strings.ToLower(strings.TrimSpace(vals.Get("hash")))
	if len(gotHash) != 64 {
		return nil, errors.New("missing or malformed initData hash")
	}

	keys := make([]string, 0, len(vals))
	for k := range vals {
		if k == "hash" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+vals.Get(k))
	}
	checkString := strings.Join(lines, "\n")

	secretMac := hmac.New(sha256.New, []byte("WebAppData"))
	_, _ = secretMac.Write([]byte(botToken))
	secretKey := secretMac.Sum(nil)

	dataMac := hmac.New(sha256.New, secretKey)
	_, _ = dataMac.Write([]byte(checkString))
	expectedHash := hex.EncodeToString(dataMac.Sum(nil))
	if !hmac.Equal([]byte(gotHash), []byte(expectedHash)) {
		return nil, errors.New("invalid Telegram initData signature")
	}

	authDate, err := strconv.ParseInt(vals.Get("auth_date"), 10, 64)
	if err != nil || authDate <= 0 {
		return nil, errors.New("invalid initData auth_date")
	}
	nowSec := time.Now().Unix()
	if nowSec-authDate > initDataMaxAgeSec || authDate-nowSec > 300 {
		return nil, errors.New("expired Telegram initData session")
	}

	userRaw := vals.Get("user")
	if userRaw == "" {
		return nil, errors.New("missing user payload in initData")
	}
	var u struct {
		ID        int64  `json:"id"`
		Username  string `json:"username"`
		FirstName string `json:"first_name"`
	}
	if err := json.Unmarshal([]byte(userRaw), &u); err != nil || u.ID <= 0 {
		return nil, errors.New("invalid user JSON in initData")
	}
	return &VerifiedTelegramAuth{
		TelegramID: u.ID,
		Username:   u.Username,
		FirstName:  u.FirstName,
		AuthDate:   authDate,
	}, nil
}

// extractVerifiedTelegramID inspects X-Telegram-Init-Data on HTTP requests.
// Returns 0 for anonymous web browser requests (which must use client-side Web3 signing).
func extractVerifiedTelegramID(r *http.Request, botToken string) int64 {
	if r == nil || botToken == "" {
		return 0
	}
	raw := strings.TrimSpace(r.Header.Get("X-Telegram-Init-Data"))
	if raw == "" {
		return 0
	}
	auth, err := VerifyTelegramInitData(raw, botToken)
	if err != nil || auth == nil {
		return 0
	}
	return auth.TelegramID
}

// generateEphemeralKeyHex creates a cryptographically random 32-byte hex key for local/test runs.
func generateEphemeralKeyHex() string {
	b := make([]byte, 32)
	_, _ = io.ReadFull(rand.Reader, b)
	return hex.EncodeToString(b)
}
