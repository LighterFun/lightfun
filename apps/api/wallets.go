package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"golang.org/x/crypto/sha3"
)

const (
	MaxWalletsPerUser  = 5
	DefaultSlippageBps = 1000 // 10%
)

type TradeScopeSettings struct {
	BuyLeft     float64 `json:"buyLeft"`
	BuyRight    float64 `json:"buyRight"`
	SellLeft    int     `json:"sellLeft"`
	SellRight   int     `json:"sellRight"`
	SlippageBps int     `json:"slippageBps"`
}

type UserTradeSettings struct {
	Core     TradeScopeSettings `json:"core"`
	EVM      TradeScopeSettings `json:"evm"`
	LightFun TradeScopeSettings `json:"lightfun"`
}

func defaultTradeScopeSettings() TradeScopeSettings {
	return TradeScopeSettings{
		BuyLeft:     50,
		BuyRight:    250,
		SellLeft:    50,
		SellRight:   100,
		SlippageBps: DefaultSlippageBps,
	}
}

func defaultUserTradeSettings() UserTradeSettings {
	return UserTradeSettings{
		Core:     defaultTradeScopeSettings(),
		EVM:      defaultTradeScopeSettings(),
		LightFun: defaultTradeScopeSettings(),
	}
}

func normalizeTradeScope(s *TradeScopeSettings) {
	if s.BuyLeft <= 0 {
		s.BuyLeft = 50
	}
	if s.BuyRight <= 0 {
		s.BuyRight = 250
	}
	if s.SellLeft < 1 || s.SellLeft > 100 {
		s.SellLeft = 50
	}
	if s.SellRight < 1 || s.SellRight > 100 {
		s.SellRight = 100
	}
	if s.SlippageBps < 100 || s.SlippageBps > 5000 {
		s.SlippageBps = DefaultSlippageBps
	}
}

func (ts *UserTradeSettings) Normalize() {
	normalizeTradeScope(&ts.Core)
	normalizeTradeScope(&ts.EVM)
	normalizeTradeScope(&ts.LightFun)
}

func normalizeSettingsScopeName(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "evm", "lighterevm":
		return "evm"
	case "lightfun", "fun":
		return "lightfun"
	default:
		return "core"
	}
}

type TgUser struct {
	TelegramID        int64             `json:"telegramId"`
	Username          string            `json:"username"`
	FirstName         string            `json:"firstName"`
	ActiveWalletID    string            `json:"activeWalletId"`
	SlippageBps       int               `json:"slippageBps"`
	TurboMode         bool              `json:"turboMode"`
	BuyPresets        []float64         `json:"buyPresets"`
	SellPresets       []int             `json:"sellPresets"`
	TradeSettings     UserTradeSettings `json:"tradeSettings"`
	AlertsNewLaunches bool              `json:"alertsNewLaunches"`
	AlertsRewards     bool              `json:"alertsRewards"`
	HasVaultPin       bool              `json:"hasVaultPin"`
	DmOnboarded       bool              `json:"dmOnboarded"`
	CreatedAt         int64             `json:"createdAt"`
	UpdatedAt         int64             `json:"updatedAt"`
}

func (u *TgUser) ScopeSettings(scope string) *TradeScopeSettings {
	u.TradeSettings.Normalize()
	switch normalizeSettingsScopeName(scope) {
	case "evm":
		return &u.TradeSettings.EVM
	case "lightfun":
		return &u.TradeSettings.LightFun
	default:
		return &u.TradeSettings.Core
	}
}

type TgWallet struct {
	ID          string `json:"id"`
	TelegramID  int64  `json:"telegramId"`
	Label       string `json:"label"`
	Address     string `json:"address"`
	IsWatchOnly bool   `json:"isWatchOnly"`
	CreatedAt   int64  `json:"createdAt"`
}

// GenerateEvmKeypair creates a real secp256k1 private key and EIP-55 checksummed EVM address.
func GenerateEvmKeypair() (privHex string, address string, err error) {
	priv, err := secp256k1.GeneratePrivateKey()
	if err != nil {
		return "", "", err
	}
	raw := priv.Serialize()
	return hex.EncodeToString(raw), pubKeyToEvmAddress(priv.PubKey()), nil
}

// ImportEvmPrivateKey validates a 32-byte hex private key (with or without 0x) and derives its EIP-55 address.
func ImportEvmPrivateKey(input string) (privHex string, address string, err error) {
	clean := strings.TrimSpace(input)
	clean = strings.TrimPrefix(clean, "0x")
	clean = strings.TrimPrefix(clean, "0X")
	if len(clean) != 64 {
		return "", "", errors.New("private key must be 64 hex chars (32 bytes)")
	}
	raw, err := hex.DecodeString(clean)
	if err != nil || len(raw) != 32 {
		return "", "", errors.New("invalid hex private key")
	}
	allZero := true
	for _, b := range raw {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return "", "", errors.New("zero private key is invalid")
	}
	priv := secp256k1.PrivKeyFromBytes(raw)
	return strings.ToLower(clean), pubKeyToEvmAddress(priv.PubKey()), nil
}

func pubKeyToEvmAddress(pub *secp256k1.PublicKey) string {
	uncompressed := pub.SerializeUncompressed() // 65 bytes: 0x04 || X || Y
	h := sha3.NewLegacyKeccak256()
	_, _ = h.Write(uncompressed[1:])
	sum := h.Sum(nil)
	return toEIP55Address(hex.EncodeToString(sum[12:]))
}

func toEIP55Address(lowerHex40 string) string {
	lower := strings.ToLower(strings.TrimPrefix(lowerHex40, "0x"))
	h := sha3.NewLegacyKeccak256()
	_, _ = h.Write([]byte(lower))
	hashHex := hex.EncodeToString(h.Sum(nil))

	var out strings.Builder
	out.Grow(42)
	out.WriteString("0x")
	for i := 0; i < len(lower) && i < 40; i++ {
		c := lower[i]
		if c >= 'a' && c <= 'f' && hashHex[i] >= '8' {
			out.WriteByte(c - 32)
		} else {
			out.WriteByte(c)
		}
	}
	return out.String()
}

func encryptSecret(plaintext, secretKey string) (string, error) {
	k := sha256.Sum256([]byte(secretKey))
	block, err := aes.NewCipher(k[:])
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
	ct := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return base64.StdEncoding.EncodeToString(ct), nil
}

func decryptSecret(encoded, secretKey string) (string, error) {
	if encoded == "" {
		return "", errors.New("watch-only wallet has no private key")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	k := sha256.Sum256([]byte(secretKey))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns {
		return "", errors.New("corrupted encrypted key payload")
	}
	pt, err := gcm.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func defaultBuyPresets() []float64 { return []float64{50, 250} }
func defaultSellPresets() []int    { return []int{50, 100} }

// EnsureTgUser loads or auto-provisions a Telegram user and their default secp256k1 wallet.
// Managed wallets can ONLY be provisioned inside the Telegram bot context for this exact Telegram ID.
func (e *Engine) EnsureTgUser(telegramID int64, username, firstName string) (*TgUser, *TgWallet, error) {
	if telegramID <= 0 {
		return nil, nil, errors.New("valid Telegram user ID required")
	}
	u, err := e.GetTgUser(telegramID)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UnixMilli()
	if u == nil {
		privHex, addr, err := GenerateEvmKeypair()
		if err != nil {
			return nil, nil, err
		}
		enc, err := encryptScopedSecret(privHex, e.cfg.WalletEncKey, nil, walletScope(telegramID, addr))
		if err != nil {
			return nil, nil, err
		}
		wid := uid("wlt")
		buyJSON, _ := json.Marshal(defaultBuyPresets())
		sellJSON, _ := json.Marshal(defaultSellPresets())
		tsJSON, _ := json.Marshal(defaultUserTradeSettings())

		tx, err := e.db.Begin()
		if err != nil {
			return nil, nil, err
		}
		defer func() { _ = tx.Rollback() }()

		_, err = tx.Exec(`INSERT INTO tg_wallets (id, telegram_id, label, address, enc_privkey, is_watch_only, created_at)
			VALUES (?, ?, 'W1', ?, ?, 0, ?)`, wid, telegramID, addr, enc, now)
		if err != nil {
			return nil, nil, err
		}
		_, err = tx.Exec(`INSERT INTO tg_users (
			telegram_id, username, first_name, active_wallet_id, slippage_bps, turbo_mode,
			buy_presets_json, sell_presets_json, trade_settings_json, alerts_new_launches, alerts_rewards, dm_onboarded, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, 0, 0, 0, ?, ?)`,
			telegramID, username, firstName, wid, DefaultSlippageBps, string(buyJSON), string(sellJSON), string(tsJSON), now, now)
		if err != nil {
			return nil, nil, err
		}
		_, err = tx.Exec(`INSERT OR IGNORE INTO wallet_balances (address, core_usdc, evm_usdc, faucet_last_at, updated_at)
			VALUES (?, ?, ?, 0, ?)`, strings.ToLower(addr), e.cfg.DefaultCoreUSDC, e.cfg.DefaultEvmUSDC, now)
		if err != nil {
			return nil, nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, nil, err
		}

		u, err = e.GetTgUser(telegramID)
		if err != nil || u == nil {
			return nil, nil, errors.New("failed to load newly created user")
		}
	} else if (username != "" && username != u.Username) || (firstName != "" && firstName != u.FirstName) {
		_, _ = e.db.Exec("UPDATE tg_users SET username=?, first_name=?, updated_at=? WHERE telegram_id=?",
			username, firstName, now, telegramID)
		u.Username = username
		u.FirstName = firstName
	}

	w, err := e.GetActiveTgWallet(u)
	if err != nil {
		return nil, nil, err
	}
	if w == nil {
		w, err = e.CreateTgWallet(telegramID, "W1")
		if err != nil {
			return nil, nil, err
		}
		u.ActiveWalletID = w.ID
	}
	_ = e.EnsureWalletBalanceRow(w.Address)
	return u, w, nil
}

// ClaimTgUserDMOnboarding atomically marks a newly created user as DM-onboarded exactly once.
func (e *Engine) ClaimTgUserDMOnboarding(telegramID int64) (bool, error) {
	if telegramID <= 0 || e == nil || e.db == nil {
		return false, nil
	}
	res, err := e.db.Exec(`UPDATE tg_users SET dm_onboarded=1, updated_at=? WHERE telegram_id=? AND dm_onboarded=0`,
		time.Now().UnixMilli(), telegramID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (e *Engine) GetTgUser(telegramID int64) (*TgUser, error) {
	var u TgUser
	var turbo, aLaunch, aRew, dmOnboard int
	var buyJ, sellJ, tsJ, pinHash string
	err := e.db.QueryRow(`SELECT telegram_id, username, first_name, active_wallet_id, slippage_bps,
		turbo_mode, buy_presets_json, sell_presets_json, COALESCE(trade_settings_json, ''),
		alerts_new_launches, alerts_rewards, COALESCE(vault_pin_hash, ''), COALESCE(dm_onboarded, 0), created_at, updated_at
		FROM tg_users WHERE telegram_id=? LIMIT 1`, telegramID).Scan(
		&u.TelegramID, &u.Username, &u.FirstName, &u.ActiveWalletID, &u.SlippageBps,
		&turbo, &buyJ, &sellJ, &tsJ, &aLaunch, &aRew, &pinHash, &dmOnboard, &u.CreatedAt, &u.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u.HasVaultPin = strings.TrimSpace(pinHash) != ""
	u.DmOnboarded = dmOnboard != 0
	u.TurboMode = true // Always 1-tap execution
	u.AlertsNewLaunches = aLaunch != 0
	u.AlertsRewards = aRew != 0
	if json.Unmarshal([]byte(buyJ), &u.BuyPresets) != nil || len(u.BuyPresets) == 0 {
		u.BuyPresets = defaultBuyPresets()
	}
	if json.Unmarshal([]byte(sellJ), &u.SellPresets) != nil || len(u.SellPresets) == 0 {
		u.SellPresets = defaultSellPresets()
	}
	if strings.TrimSpace(tsJ) != "" && json.Unmarshal([]byte(tsJ), &u.TradeSettings) == nil {
		u.TradeSettings.Normalize()
	} else {
		base := defaultTradeScopeSettings()
		if len(u.BuyPresets) >= 1 && u.BuyPresets[0] > 0 {
			base.BuyLeft = u.BuyPresets[0]
		}
		if len(u.BuyPresets) >= 2 && u.BuyPresets[1] > 0 {
			base.BuyRight = u.BuyPresets[1]
		}
		if len(u.SellPresets) >= 1 && u.SellPresets[0] > 0 {
			base.SellLeft = u.SellPresets[0]
		}
		if len(u.SellPresets) >= 2 && u.SellPresets[1] > 0 {
			base.SellRight = u.SellPresets[1]
		}
		// Migrate legacy 3% default to new 10% default; preserve explicit custom values.
		if u.SlippageBps >= 100 && u.SlippageBps <= 5000 && u.SlippageBps != 300 {
			base.SlippageBps = u.SlippageBps
		}
		u.TradeSettings = UserTradeSettings{Core: base, EVM: base, LightFun: base}
		u.TradeSettings.Normalize()
	}
	u.SlippageBps = u.TradeSettings.LightFun.SlippageBps
	u.BuyPresets = []float64{u.TradeSettings.LightFun.BuyLeft, u.TradeSettings.LightFun.BuyRight}
	u.SellPresets = []int{u.TradeSettings.LightFun.SellLeft, u.TradeSettings.LightFun.SellRight}
	return &u, nil
}

func (e *Engine) UpdateTgUserSettings(u *TgUser) error {
	now := time.Now().UnixMilli()
	u.TurboMode = true
	u.TradeSettings.Normalize()
	u.SlippageBps = u.TradeSettings.LightFun.SlippageBps
	u.BuyPresets = []float64{u.TradeSettings.LightFun.BuyLeft, u.TradeSettings.LightFun.BuyRight}
	u.SellPresets = []int{u.TradeSettings.LightFun.SellLeft, u.TradeSettings.LightFun.SellRight}
	buyJ, _ := json.Marshal(u.BuyPresets)
	sellJ, _ := json.Marshal(u.SellPresets)
	tsJ, _ := json.Marshal(u.TradeSettings)
	aLaunch, aRew := 0, 0
	if u.AlertsNewLaunches {
		aLaunch = 1
	}
	if u.AlertsRewards {
		aRew = 1
	}
	_, err := e.db.Exec(`UPDATE tg_users SET active_wallet_id=?, slippage_bps=?, turbo_mode=1,
		buy_presets_json=?, sell_presets_json=?, trade_settings_json=?, alerts_new_launches=?, alerts_rewards=?, updated_at=?
		WHERE telegram_id=?`,
		u.ActiveWalletID, u.SlippageBps, string(buyJ), string(sellJ), string(tsJ), aLaunch, aRew, now, u.TelegramID,
	)
	return err
}

func (e *Engine) ListTgWallets(telegramID int64) ([]TgWallet, error) {
	rows, err := e.db.Query(`SELECT id, telegram_id, label, address, is_watch_only, created_at
		FROM tg_wallets WHERE telegram_id=? ORDER BY created_at ASC`, telegramID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TgWallet
	for rows.Next() {
		var w TgWallet
		var wo int
		if rows.Scan(&w.ID, &w.TelegramID, &w.Label, &w.Address, &wo, &w.CreatedAt) == nil {
			w.IsWatchOnly = wo != 0
			out = append(out, w)
		}
	}
	return out, nil
}

func (e *Engine) GetActiveTgWallet(u *TgUser) (*TgWallet, error) {
	wallets, err := e.ListTgWallets(u.TelegramID)
	if err != nil || len(wallets) == 0 {
		return nil, err
	}
	for i := range wallets {
		if wallets[i].ID == u.ActiveWalletID {
			return &wallets[i], nil
		}
	}
	_, _ = e.db.Exec("UPDATE tg_users SET active_wallet_id=? WHERE telegram_id=?", wallets[0].ID, u.TelegramID)
	u.ActiveWalletID = wallets[0].ID
	return &wallets[0], nil
}

func (e *Engine) resolveUserPinSecret(telegramID int64) ([]byte, error) {
	if telegramID <= 0 {
		return nil, ErrUnauthorizedOwner
	}
	var pinHash string
	err := e.db.QueryRow(`SELECT COALESCE(vault_pin_hash, '') FROM tg_users WHERE telegram_id=? LIMIT 1`, telegramID).Scan(&pinHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if strings.TrimSpace(pinHash) == "" {
		return nil, nil
	}
	secret, ok := e.keyring.Get(telegramID)
	if !ok {
		return nil, ErrVaultLocked
	}
	return secret, nil
}

func nextShortWalletLabel(existing []TgWallet) string {
	if len(existing) == 0 {
		return "W1"
	}
	used := make(map[string]bool, len(existing))
	for _, w := range existing {
		used[strings.ToUpper(strings.TrimSpace(w.Label))] = true
	}
	for n := 2; n <= MaxWalletsPerUser+10; n++ {
		cand := fmt.Sprintf("W%d", n)
		if !used[cand] {
			return cand
		}
	}
	return fmt.Sprintf("W%d", len(existing)+1)
}

func (e *Engine) CreateTgWallet(telegramID int64, label string) (*TgWallet, error) {
	if telegramID <= 0 {
		return nil, errors.New("valid Telegram user ID required")
	}
	userSecret, err := e.resolveUserPinSecret(telegramID)
	if err != nil {
		return nil, err
	}
	defer wipeBytes(userSecret)

	wallets, err := e.ListTgWallets(telegramID)
	if err != nil {
		return nil, err
	}
	if len(wallets) >= MaxWalletsPerUser {
		return nil, fmt.Errorf("wallet limit reached (%d max)", MaxWalletsPerUser)
	}
	if strings.TrimSpace(label) == "" {
		label = nextShortWalletLabel(wallets)
	}
	privHex, addr, err := GenerateEvmKeypair()
	if err != nil {
		return nil, err
	}
	enc, err := encryptScopedSecret(privHex, e.cfg.WalletEncKey, userSecret, walletScope(telegramID, addr))
	if err != nil {
		return nil, err
	}
	wid := uid("wlt")
	now := time.Now().UnixMilli()
	_, err = e.db.Exec(`INSERT INTO tg_wallets (id, telegram_id, label, address, enc_privkey, is_watch_only, created_at)
		VALUES (?, ?, ?, ?, ?, 0, ?)`, wid, telegramID, label, addr, enc, now)
	if err != nil {
		return nil, err
	}
	_ = e.EnsureWalletBalanceRow(addr)
	if len(wallets) == 0 {
		_, _ = e.db.Exec("UPDATE tg_users SET active_wallet_id=?, updated_at=? WHERE telegram_id=?", wid, now, telegramID)
	}
	return &TgWallet{ID: wid, TelegramID: telegramID, Label: label, Address: addr, CreatedAt: now}, nil
}

func (e *Engine) ImportTgWallet(telegramID int64, privInput, label string) (*TgWallet, error) {
	if telegramID <= 0 {
		return nil, errors.New("valid Telegram user ID required")
	}
	userSecret, err := e.resolveUserPinSecret(telegramID)
	if err != nil {
		return nil, err
	}
	defer wipeBytes(userSecret)

	wallets, err := e.ListTgWallets(telegramID)
	if err != nil {
		return nil, err
	}
	if len(wallets) >= MaxWalletsPerUser {
		return nil, fmt.Errorf("wallet limit reached (%d max)", MaxWalletsPerUser)
	}
	privHex, addr, err := ImportEvmPrivateKey(privInput)
	if err != nil {
		return nil, err
	}
	for _, w := range wallets {
		if strings.EqualFold(w.Address, addr) {
			_, _ = e.db.Exec("UPDATE tg_users SET active_wallet_id=? WHERE telegram_id=?", w.ID, telegramID)
			cp := w
			return &cp, nil
		}
	}
	if strings.TrimSpace(label) == "" {
		label = nextShortWalletLabel(wallets)
	}
	enc, err := encryptScopedSecret(privHex, e.cfg.WalletEncKey, userSecret, walletScope(telegramID, addr))
	if err != nil {
		return nil, err
	}
	wid := uid("wlt")
	now := time.Now().UnixMilli()
	_, err = e.db.Exec(`INSERT INTO tg_wallets (id, telegram_id, label, address, enc_privkey, is_watch_only, created_at)
		VALUES (?, ?, ?, ?, ?, 0, ?)`, wid, telegramID, label, addr, enc, now)
	if err != nil {
		return nil, err
	}
	_ = e.EnsureWalletBalanceRow(addr)
	if len(wallets) == 0 {
		_, _ = e.db.Exec("UPDATE tg_users SET active_wallet_id=?, updated_at=? WHERE telegram_id=?", wid, now, telegramID)
	}
	return &TgWallet{ID: wid, TelegramID: telegramID, Label: label, Address: addr, CreatedAt: now}, nil
}

func (e *Engine) LinkWebAddressWallet(telegramID int64, addrInput, label string) (*TgWallet, error) {
	addr := strings.TrimSpace(addrInput)
	if !evmAddrRe.MatchString(addr) {
		return nil, errors.New("valid 0x EVM address required")
	}
	addr = toEIP55Address(addr)
	wallets, err := e.ListTgWallets(telegramID)
	if err != nil {
		return nil, err
	}
	for _, w := range wallets {
		if strings.EqualFold(w.Address, addr) {
			_, _ = e.db.Exec("UPDATE tg_users SET active_wallet_id=? WHERE telegram_id=?", w.ID, telegramID)
			cp := w
			return &cp, nil
		}
	}
	if len(wallets) >= MaxWalletsPerUser {
		return nil, fmt.Errorf("wallet limit reached (%d max)", MaxWalletsPerUser)
	}
	if strings.TrimSpace(label) == "" {
		label = "Web Linked"
	}
	wid := uid("wlt")
	now := time.Now().UnixMilli()
	_, err = e.db.Exec(`INSERT INTO tg_wallets (id, telegram_id, label, address, enc_privkey, is_watch_only, created_at)
		VALUES (?, ?, ?, ?, '', 1, ?)`, wid, telegramID, label, addr, now)
	if err != nil {
		return nil, err
	}
	_ = e.EnsureWalletBalanceRow(addr)
	_, _ = e.db.Exec("UPDATE tg_users SET active_wallet_id=?, updated_at=? WHERE telegram_id=?", wid, now, telegramID)
	return &TgWallet{ID: wid, TelegramID: telegramID, Label: label, Address: addr, IsWatchOnly: true, CreatedAt: now}, nil
}

func (e *Engine) SwitchTgWallet(telegramID int64, walletID string) (*TgWallet, error) {
	wallets, err := e.ListTgWallets(telegramID)
	if err != nil {
		return nil, err
	}
	for i := range wallets {
		if wallets[i].ID == walletID {
			_, err = e.db.Exec("UPDATE tg_users SET active_wallet_id=?, updated_at=? WHERE telegram_id=?",
				walletID, time.Now().UnixMilli(), telegramID)
			return &wallets[i], err
		}
	}
	if len(wallets) == 0 {
		return nil, errors.New("wallet not found")
	}
	return nil, errors.New("wallet not found")
}

// DeleteTgWallet removes a non-last wallet belonging to the Telegram user and updates active wallet if needed.
func (e *Engine) DeleteTgWallet(telegramID int64, walletID string) error {
	wallets, err := e.ListTgWallets(telegramID)
	if err != nil {
		return err
	}
	if len(wallets) <= 1 {
		return errors.New("cannot delete your last wallet")
	}
	found := false
	var fallbackID string
	for _, w := range wallets {
		if w.ID == walletID {
			found = true
		} else if fallbackID == "" {
			fallbackID = w.ID
		}
	}
	if !found {
		return errors.New("wallet not found")
	}
	if _, err := e.db.Exec("DELETE FROM tg_wallets WHERE id=? AND telegram_id=?", walletID, telegramID); err != nil {
		return err
	}
	_, _ = e.db.Exec("UPDATE tg_users SET active_wallet_id=?, updated_at=? WHERE telegram_id=? AND active_wallet_id=?",
		fallbackID, time.Now().UnixMilli(), telegramID, walletID)
	return nil
}

func (e *Engine) ExportTgWalletPrivateKey(telegramID int64, walletID string) (string, string, error) {
	if telegramID <= 0 {
		return "", "", ErrUnauthorizedOwner
	}
	userSecret, err := e.resolveUserPinSecret(telegramID)
	if err != nil {
		return "", "", err
	}
	defer wipeBytes(userSecret)

	var addr, enc string
	var watchOnly int
	err = e.db.QueryRow(`SELECT address, enc_privkey, is_watch_only FROM tg_wallets WHERE id=? AND telegram_id=? LIMIT 1`,
		walletID, telegramID).Scan(&addr, &enc, &watchOnly)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errors.New("wallet not found")
	}
	if err != nil {
		return "", "", err
	}
	if watchOnly != 0 || enc == "" {
		return "", "", errors.New("watch-only web wallet has no exportable private key")
	}
	scope := walletScope(telegramID, addr)
	pk, wasLegacy, err := decryptScopedSecret(enc, e.cfg.WalletEncKey, userSecret, scope)
	if err != nil {
		return "", "", err
	}
	if wasLegacy {
		if upgraded, uErr := encryptScopedSecret(pk, e.cfg.WalletEncKey, userSecret, scope); uErr == nil {
			_, _ = e.db.Exec(`UPDATE tg_wallets SET enc_privkey=? WHERE id=? AND telegram_id=?`, upgraded, walletID, telegramID)
		}
	}
	return addr, "0x" + pk, nil
}

// SetUserVaultPin enables zero-operator-access mode for a Telegram user by re-encrypting all of
// their managed wallets with a scrypt-derived personal passphrase mixed into HKDF-SHA256.
// Once locked, even full database + WALLET_ENCRYPTION_KEY access cannot decrypt the user's keys.
func (e *Engine) SetUserVaultPin(telegramID int64, pin string) error {
	if telegramID <= 0 {
		return ErrUnauthorizedOwner
	}
	pin = strings.TrimSpace(pin)
	if len(pin) < 6 {
		return errors.New("vault PIN/passphrase must be at least 6 characters")
	}

	prevSecret, err := e.resolveUserPinSecret(telegramID)
	if err != nil {
		return err
	}
	defer wipeBytes(prevSecret)

	salt := make([]byte, vaultSaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	newSecret, err := deriveUserPinKey(pin, salt)
	if err != nil {
		return err
	}
	defer wipeBytes(newSecret)

	type rowItem struct {
		id   string
		addr string
		enc  string
	}
	rows, err := e.db.Query(`SELECT id, address, enc_privkey FROM tg_wallets WHERE telegram_id=? AND is_watch_only=0 AND enc_privkey != ''`, telegramID)
	if err != nil {
		return err
	}
	var items []rowItem
	for rows.Next() {
		var it rowItem
		if rows.Scan(&it.id, &it.addr, &it.enc) == nil {
			items = append(items, it)
		}
	}
	_ = rows.Close()

	tx, err := e.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, it := range items {
		scope := walletScope(telegramID, it.addr)
		pk, _, err := decryptScopedSecret(it.enc, e.cfg.WalletEncKey, prevSecret, scope)
		if err != nil {
			return fmt.Errorf("re-encrypt wallet %s: %w", shortAddress(it.addr), err)
		}
		reEnc, err := encryptScopedSecret(pk, e.cfg.WalletEncKey, newSecret, scope)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE tg_wallets SET enc_privkey=? WHERE id=? AND telegram_id=?`, reEnc, it.id, telegramID); err != nil {
			return err
		}
	}

	verifier := hashPinVerifier(newSecret, salt)
	if _, err := tx.Exec(`UPDATE tg_users SET vault_pin_salt=?, vault_pin_hash=?, updated_at=? WHERE telegram_id=?`,
		hex.EncodeToString(salt), verifier, time.Now().UnixMilli(), telegramID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	e.keyring.Set(telegramID, newSecret)
	return nil
}

// UnlockUserVault verifies a user's personal PIN and caches the derived secret in volatile RAM for 30 minutes.
func (e *Engine) UnlockUserVault(telegramID int64, pin string) error {
	if telegramID <= 0 {
		return ErrUnauthorizedOwner
	}
	var saltHex, hashHex string
	err := e.db.QueryRow(`SELECT COALESCE(vault_pin_salt, ''), COALESCE(vault_pin_hash, '') FROM tg_users WHERE telegram_id=? LIMIT 1`,
		telegramID).Scan(&saltHex, &hashHex)
	if err != nil {
		return errors.New("user not found")
	}
	if saltHex == "" || hashHex == "" {
		return nil
	}
	salt, err := hex.DecodeString(saltHex)
	if err != nil {
		return errors.New("corrupted vault PIN salt")
	}
	derived, err := deriveUserPinKey(strings.TrimSpace(pin), salt)
	if err != nil {
		return err
	}
	defer wipeBytes(derived)
	if !verifyPinKey(derived, salt, hashHex) {
		return errors.New("invalid vault PIN")
	}
	e.keyring.Set(telegramID, derived)
	return nil
}

// LockUserVault immediately wipes the user's derived PIN key from RAM.
func (e *Engine) LockUserVault(telegramID int64) {
	e.keyring.Lock(telegramID)
}

func (e *Engine) IsUserVaultUnlocked(telegramID int64) bool {
	var pinHash string
	if err := e.db.QueryRow(`SELECT COALESCE(vault_pin_hash, '') FROM tg_users WHERE telegram_id=? LIMIT 1`, telegramID).Scan(&pinHash); err != nil {
		return false
	}
	if strings.TrimSpace(pinHash) == "" {
		return true
	}
	sec, ok := e.keyring.Get(telegramID)
	wipeBytes(sec)
	return ok
}

// lookupManagedL1PrivateKeyForUser strictly enforces Telegram-ID ownership and HKDF+AAD isolation.
// Anonymous/HTTP callers with telegramID == 0 can NEVER decrypt any managed Telegram wallet.
func (e *Engine) lookupManagedL1PrivateKeyForUser(telegramID int64, address string) (string, error) {
	if telegramID <= 0 {
		return "", ErrUnauthorizedOwner
	}
	userSecret, err := e.resolveUserPinSecret(telegramID)
	if err != nil {
		return "", err
	}
	defer wipeBytes(userSecret)

	var id, canonicalAddr, enc string
	var watchOnly int
	err = e.db.QueryRow(`SELECT id, address, enc_privkey, is_watch_only FROM tg_wallets
		WHERE telegram_id=? AND LOWER(address)=LOWER(?) AND is_watch_only=0 AND enc_privkey != '' LIMIT 1`,
		telegramID, address).Scan(&id, &canonicalAddr, &enc, &watchOnly)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrUnauthorizedOwner
	}
	if err != nil || watchOnly != 0 || enc == "" {
		return "", ErrUnauthorizedOwner
	}
	scope := walletScope(telegramID, canonicalAddr)
	pk, wasLegacy, err := decryptScopedSecret(enc, e.cfg.WalletEncKey, userSecret, scope)
	if err != nil {
		return "", err
	}
	if wasLegacy {
		if upgraded, uErr := encryptScopedSecret(pk, e.cfg.WalletEncKey, userSecret, scope); uErr == nil {
			_, _ = e.db.Exec(`UPDATE tg_wallets SET enc_privkey=? WHERE id=? AND telegram_id=?`, upgraded, id, telegramID)
		}
	}
	return pk, nil
}

func (e *Engine) ListTgUsersWithLaunchAlerts() []int64 {
	rows, err := e.db.Query("SELECT telegram_id FROM tg_users WHERE alerts_new_launches = 1")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (e *Engine) FindTgUsersByWalletAddress(addr string) []int64 {
	rows, err := e.db.Query("SELECT DISTINCT telegram_id FROM tg_wallets WHERE LOWER(address) = LOWER(?)", addr)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	return ids
}
