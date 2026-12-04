package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	lighterclient "github.com/elliottech/lighter-go/client"
	lighterhttp "github.com/elliottech/lighter-go/client/http"
	lightertypes "github.com/elliottech/lighter-go/types"
	"github.com/elliottech/lighter-go/types/txtypes"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

const (
	webLighterAPIKeyIndex uint8 = 5
	webSessionTTL               = 7 * 24 * time.Hour
	webAuthIntentTTL            = 10 * time.Minute
	webActionIntentTTL          = 5 * time.Minute
)

// --- HMAC Web Session Token (X-LightFun-Session) ---

func webSessionHMACKey(masterKey string) ([]byte, error) {
	return deriveScopedKey(masterKey, nil, nil, "lightfun:v2:web-session-hmac")
}

// IssueWebSessionToken creates a signed, time-limited session token bound to a single 0x address.
func IssueWebSessionToken(masterKey, address string) (string, int64, error) {
	if !evmAddrRe.MatchString(address) {
		return "", 0, errors.New("valid 0x address required")
	}
	key, err := webSessionHMACKey(masterKey)
	if err != nil {
		return "", 0, err
	}
	defer wipeBytes(key)

	norm := strings.ToLower(strings.TrimSpace(address))
	exp := time.Now().Add(webSessionTTL).Unix()
	payload := fmt.Sprintf("v1.%s.%d", norm, exp)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, exp * 1000, nil
}

// VerifyWebSessionToken verifies an X-LightFun-Session token and returns its EIP-55 address.
func VerifyWebSessionToken(masterKey, token string) (string, bool) {
	token = strings.TrimSpace(token)
	if token == "" || masterKey == "" {
		return "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 4 || parts[0] != "v1" {
		return "", false
	}
	addr := parts[1]
	if !evmAddrRe.MatchString(addr) {
		return "", false
	}
	expSec, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || expSec <= time.Now().Unix() {
		return "", false
	}
	providedSig, err := hex.DecodeString(parts[3])
	if err != nil || len(providedSig) != sha256.Size {
		return "", false
	}
	key, err := webSessionHMACKey(masterKey)
	if err != nil {
		return "", false
	}
	defer wipeBytes(key)

	payload := fmt.Sprintf("v1.%s.%d", addr, expSec)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payload))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(providedSig, expectedSig) {
		return "", false
	}
	return toEIP55Address(addr), true
}

func extractVerifiedWebAddress(r *http.Request, masterKey string) string {
	if r == nil || masterKey == "" {
		return ""
	}
	raw := strings.TrimSpace(r.Header.Get("X-LightFun-Session"))
	if raw == "" {
		return ""
	}
	addr, ok := VerifyWebSessionToken(masterKey, raw)
	if !ok {
		return ""
	}
	return addr
}

// VerifyEIP191Signature verifies a MetaMask / Rabby personal_sign signature against expectedAddr.
func VerifyEIP191Signature(message, sigHex, expectedAddr string) error {
	if !evmAddrRe.MatchString(expectedAddr) {
		return errors.New("valid 0x address required")
	}
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(sigHex), "0x"), "0X")
	raw, err := hex.DecodeString(clean)
	if err != nil || len(raw) != 65 {
		return errors.New("invalid EIP-191 signature format")
	}
	sig := make([]byte, 65)
	copy(sig, raw)
	if sig[64] >= 27 {
		sig[64] -= 27
	}
	if sig[64] != 0 && sig[64] != 1 {
		return errors.New("invalid EIP-191 signature recovery id")
	}
	prefixed := fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(message), message)
	hash := ethcrypto.Keccak256Hash([]byte(prefixed))
	pub, err := ethcrypto.SigToPub(hash.Bytes(), sig)
	if err != nil {
		return fmt.Errorf("signature recovery failed: %w", err)
	}
	recovered := ethcrypto.PubkeyToAddress(*pub).Hex()
	if !strings.EqualFold(recovered, expectedAddr) {
		return errors.New("wallet signature does not match connected address")
	}
	return nil
}

// --- Web Lighter API Key Storage (index 5, isolated from Telegram index 3) ---

func (e *Engine) EnsureWebLighterAPIKey(address string, accountIndex int64) (*storedLighterKey, error) {
	low := strings.ToLower(strings.TrimSpace(address))
	scope := fmt.Sprintf("lightfun:v2:webapikey:%s", low)
	var accIdx int64
	var keyIdx int
	var encPriv, pubHex string
	var regInt int
	err := e.db.QueryRow(`
		SELECT account_index, api_key_index, enc_api_privkey, api_pubkey, registered
		FROM web_lighter_sessions WHERE address=? LIMIT 1
	`, low).Scan(&accIdx, &keyIdx, &encPriv, &pubHex, &regInt)
	if err == nil {
		priv, wasLegacy, dErr := decryptScopedSecret(encPriv, e.cfg.WalletEncKey, nil, scope)
		if dErr == nil && priv != "" {
			if wasLegacy {
				if up, uErr := encryptScopedSecret(priv, e.cfg.WalletEncKey, nil, scope); uErr == nil {
					_, _ = e.db.Exec(`UPDATE web_lighter_sessions SET enc_api_privkey=? WHERE address=?`, up, low)
				}
			}
			if accountIndex > 0 && accIdx != accountIndex {
				_, _ = e.db.Exec(`UPDATE web_lighter_sessions SET account_index=?, updated_at=? WHERE address=?`,
					accountIndex, time.Now().UnixMilli(), low)
				accIdx = accountIndex
			}
			return &storedLighterKey{
				Address:       low,
				AccountIndex:  accIdx,
				APIKeyIndex:   uint8(keyIdx),
				APIPrivateKey: priv,
				APIPublicKey:  pubHex,
				Registered:    regInt != 0,
			}, nil
		}
	}

	privHex, pubKeyHex, err := lighterclient.GenerateAPIKey()
	if err != nil {
		return nil, fmt.Errorf("generate Web Lighter API key: %w", err)
	}
	enc, err := encryptScopedSecret(privHex, e.cfg.WalletEncKey, nil, scope)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	_, err = e.db.Exec(`
		INSERT INTO web_lighter_sessions (address, account_index, api_key_index, enc_api_privkey, api_pubkey, registered, updated_at)
		VALUES (?, ?, ?, ?, ?, 0, ?)
		ON CONFLICT(address) DO UPDATE SET
			account_index=excluded.account_index, enc_api_privkey=excluded.enc_api_privkey,
			api_pubkey=excluded.api_pubkey, registered=0, updated_at=excluded.updated_at
	`, low, accountIndex, int(webLighterAPIKeyIndex), enc, pubKeyHex, now)
	if err != nil {
		return nil, err
	}
	return &storedLighterKey{
		Address:       low,
		AccountIndex:  accountIndex,
		APIKeyIndex:   webLighterAPIKeyIndex,
		APIPrivateKey: privHex,
		APIPublicKey:  pubKeyHex,
		Registered:    false,
	}, nil
}

func (e *Engine) lookupWebLighterAPIKey(address string) (*storedLighterKey, error) {
	low := strings.ToLower(strings.TrimSpace(address))
	scope := fmt.Sprintf("lightfun:v2:webapikey:%s", low)
	var accIdx int64
	var keyIdx int
	var encPriv, pubHex string
	var regInt int
	err := e.db.QueryRow(`
		SELECT account_index, api_key_index, enc_api_privkey, api_pubkey, registered
		FROM web_lighter_sessions WHERE address=? LIMIT 1
	`, low).Scan(&accIdx, &keyIdx, &encPriv, &pubHex, &regInt)
	if err != nil {
		return nil, err
	}
	priv, _, err := decryptScopedSecret(encPriv, e.cfg.WalletEncKey, nil, scope)
	if err != nil || priv == "" {
		return nil, errors.New("web trading session key unavailable")
	}
	return &storedLighterKey{
		Address:       low,
		AccountIndex:  accIdx,
		APIKeyIndex:   uint8(keyIdx),
		APIPrivateKey: priv,
		APIPublicKey:  pubHex,
		Registered:    regInt != 0,
	}, nil
}

func (e *Engine) hasRegisteredWebSessionKey(address string) bool {
	var reg int
	err := e.db.QueryRow(`SELECT registered FROM web_lighter_sessions WHERE address=? LIMIT 1`,
		strings.ToLower(strings.TrimSpace(address))).Scan(&reg)
	return err == nil && reg != 0
}

// buildWebTxClient loads a user's registered non-custodial browser API key (index 5) and builds a Lighter TxClient.
func (e *Engine) buildWebTxClient(ctx context.Context, address string, accountIndex int64) (*lighterclient.TxClient, *storedLighterKey, error) {
	if accountIndex <= 0 {
		return nil, nil, errors.New("Lighter Core Mainnet account not found yet — deposit USDC via Bridge -> Deposit")
	}
	key, err := e.lookupWebLighterAPIKey(address)
	if err != nil || key == nil || !key.Registered {
		return nil, nil, errors.New("trading session not enabled — click Enable Trading to authorize your wallet on Lighter Core")
	}
	httpClient := lighterhttp.NewClient(e.cfg.LighterAPIBase)
	txClient, err := lighterclient.NewTxClient(httpClient, key.APIPrivateKey, accountIndex, key.APIKeyIndex, e.cfg.LighterChainID)
	if err != nil {
		return nil, nil, fmt.Errorf("init web lighter tx client: %w", err)
	}
	return txClient, key, nil
}

// ensureCallerOwnsAddress enforces cryptographic ownership of targetAddr in live CORE_DIRECT mode
// via either verified Telegram owner or verified Web Session token.
func (e *Engine) ensureCallerOwnsAddress(callerTgID int64, verifiedWebAddr, targetAddr string) error {
	if verifiedWebAddr != "" && strings.EqualFold(verifiedWebAddr, targetAddr) {
		return nil
	}
	if callerTgID > 0 {
		var exists int
		err := e.db.QueryRow(`SELECT 1 FROM tg_wallets WHERE telegram_id=? AND LOWER(address)=LOWER(?) LIMIT 1`,
			callerTgID, targetAddr).Scan(&exists)
		if err == nil && exists == 1 {
			return nil
		}
	}
	return errors.New("wallet authorization required — click Enable Trading in the header or trade in @LightFun_Bot")
}

// --- Pending Web Auth / Launch / Core-Route Intent Stores ---

type WebSessionStatus struct {
	Address            string  `json:"address"`
	AccountFound       bool    `json:"accountFound"`
	AccountIndex       int64   `json:"accountIndex"`
	AccountTradingMode int     `json:"accountTradingMode"`
	AvailableUsdc      float64 `json:"availableUsdc"`
	SpotUsdc           float64 `json:"spotUsdc"`
	TotalAssetValue    float64 `json:"totalAssetValue"`
	APIKeyIndex        uint8   `json:"apiKeyIndex"`
	KeyRegistered      bool    `json:"keyRegistered"`
	SessionValid       bool    `json:"sessionValid"`
	ReadyToTrade       bool    `json:"readyToTrade"`
	ExplorerUrl        string  `json:"explorerUrl,omitempty"`
}

type PreparedWebSessionAuth struct {
	IntentID        string `json:"intentId"`
	Mode            string `json:"mode"` // CHANGE_PUB_KEY | LOGIN_CHALLENGE
	Address         string `json:"address"`
	AccountIndex    int64  `json:"accountIndex"`
	APIKeyIndex     uint8  `json:"apiKeyIndex"`
	L1SignatureBody string `json:"l1SignatureBody"`
	ExpiresAt       int64  `json:"expiresAt"`
}

type VerifiedWebSession struct {
	SessionToken string `json:"sessionToken"`
	ExpiresAt    int64  `json:"expiresAt"`
	Address      string `json:"address"`
	AccountIndex int64  `json:"accountIndex"`
	APIKeyIndex  uint8  `json:"apiKeyIndex"`
	Registered   bool   `json:"registered"`
	TxHash       string `json:"txHash,omitempty"`
}

type webAuthIntent struct {
	Mode           string
	Address        string
	AccountIndex   int64
	APIKeyIndex    uint8
	ChangePubKeyTx *txtypes.L2ChangePubKeyTxInfo
	Challenge      string
	ExpiresAt      time.Time
}

type webAuthIntentStore struct {
	mu    sync.Mutex
	items map[string]*webAuthIntent
}

func newWebAuthIntentStore() *webAuthIntentStore {
	return &webAuthIntentStore{items: make(map[string]*webAuthIntent)}
}

func (s *webAuthIntentStore) Put(id string, rec *webAuthIntent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.items {
		if now.After(v.ExpiresAt) {
			delete(s.items, k)
		}
	}
	s.items[id] = rec
}

func (s *webAuthIntentStore) Take(id string) (*webAuthIntent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.items[id]
	if !ok {
		return nil, false
	}
	delete(s.items, id)
	if time.Now().After(rec.ExpiresAt) {
		return nil, false
	}
	return rec, true
}

func (e *Engine) GetWebSessionStatus(ctx context.Context, address, verifiedSessionAddr string) (*WebSessionStatus, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
	}
	addr := toEIP55Address(address)
	snap := e.lighter.FetchCoreAccount(ctx, addr)
	accountFound := snap.Found && snap.Source == "MAINNET_CORE" && snap.AccountIndex > 0
	keyRegistered := e.hasRegisteredWebSessionKey(addr)
	sessionValid := verifiedSessionAddr != "" && strings.EqualFold(verifiedSessionAddr, addr)

	var explorer string
	if accountFound && e.vaults != nil {
		explorer = e.vaults.ExplorerAccountURL(snap.AccountIndex)
	}
	return &WebSessionStatus{
		Address:            addr,
		AccountFound:       accountFound,
		AccountIndex:       snap.AccountIndex,
		AccountTradingMode: snap.AccountTradingMode,
		AvailableUsdc:      snap.AvailableUsdc,
		SpotUsdc:           e.spotAssetBalance(snap, "USDC"),
		TotalAssetValue:    snap.TotalAssetValue,
		APIKeyIndex:        webLighterAPIKeyIndex,
		KeyRegistered:      keyRegistered,
		SessionValid:       sessionValid,
		ReadyToTrade:       accountFound && keyRegistered && sessionValid,
		ExplorerUrl:        explorer,
	}, nil
}

// PrepareWebSessionAuth returns a single EIP-191 message for MetaMask/Rabby personal_sign.
// First-time users sign a real Lighter ChangePubKey tx for API key #5; returning users sign a lightweight login challenge.
func (e *Engine) PrepareWebSessionAuth(ctx context.Context, address string) (*PreparedWebSessionAuth, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
	}
	addr := toEIP55Address(address)
	snap := e.lighter.FetchCoreAccount(ctx, addr)
	if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
		return nil, errors.New("Lighter Core Mainnet account not found yet — deposit at least $5 USDC via Bridge -> Deposit to activate")
	}

	key, err := e.EnsureWebLighterAPIKey(addr, snap.AccountIndex)
	if err != nil {
		return nil, err
	}
	httpClient := lighterhttp.NewClient(e.cfg.LighterAPIBase)
	txClient, err := lighterclient.NewTxClient(httpClient, key.APIPrivateKey, snap.AccountIndex, key.APIKeyIndex, e.cfg.LighterChainID)
	if err != nil {
		return nil, fmt.Errorf("init web lighter tx client: %w", err)
	}

	exp := time.Now().Add(webAuthIntentTTL)
	intentID := uid("wsa")

	alreadyRegistered := key.Registered
	if !alreadyRegistered && txClient.Check() == nil {
		alreadyRegistered = true
		_, _ = e.db.Exec(`UPDATE web_lighter_sessions SET registered=1, account_index=?, updated_at=? WHERE address=?`,
			snap.AccountIndex, time.Now().UnixMilli(), strings.ToLower(addr))
	}

	if alreadyRegistered {
		var rnd [12]byte
		_, _ = rand.Read(rnd[:])
		challenge := fmt.Sprintf(
			"LightFun Trading Session\nAddress: %s\nLighter Account: #%d\nAPI Key Index: %d\nNonce: %s\nExpires: %s",
			addr, snap.AccountIndex, key.APIKeyIndex, hex.EncodeToString(rnd[:]), exp.UTC().Format(time.RFC3339),
		)
		e.webAuth.Put(intentID, &webAuthIntent{
			Mode:         "LOGIN_CHALLENGE",
			Address:      addr,
			AccountIndex: snap.AccountIndex,
			APIKeyIndex:  key.APIKeyIndex,
			Challenge:    challenge,
			ExpiresAt:    exp,
		})
		return &PreparedWebSessionAuth{
			IntentID:        intentID,
			Mode:            "LOGIN_CHALLENGE",
			Address:         addr,
			AccountIndex:    snap.AccountIndex,
			APIKeyIndex:     key.APIKeyIndex,
			L1SignatureBody: challenge,
			ExpiresAt:       exp.UnixMilli(),
		}, nil
	}

	pubBytes, pErr := hex.DecodeString(strings.TrimPrefix(strings.TrimPrefix(key.APIPublicKey, "0x"), "0X"))
	if pErr != nil || len(pubBytes) != 40 {
		return nil, errors.New("invalid Lighter API public key")
	}
	var pub40 [40]byte
	copy(pub40[:], pubBytes)

	cpkTx, err := txClient.GetChangePubKeyTransaction(&lightertypes.ChangePubKeyReq{PubKey: pub40}, nil)
	if err != nil {
		return nil, fmt.Errorf("construct Lighter ChangePubKey tx: %w", err)
	}
	e.webAuth.Put(intentID, &webAuthIntent{
		Mode:           "CHANGE_PUB_KEY",
		Address:        addr,
		AccountIndex:   snap.AccountIndex,
		APIKeyIndex:    key.APIKeyIndex,
		ChangePubKeyTx: cpkTx,
		ExpiresAt:      exp,
	})
	return &PreparedWebSessionAuth{
		IntentID:        intentID,
		Mode:            "CHANGE_PUB_KEY",
		Address:         addr,
		AccountIndex:    snap.AccountIndex,
		APIKeyIndex:     key.APIKeyIndex,
		L1SignatureBody: cpkTx.GetL1SignatureBody(),
		ExpiresAt:       exp.UnixMilli(),
	}, nil
}

// VerifyWebSessionAuth verifies the browser personal_sign signature, submits ChangePubKey to Lighter Core Mainnet if needed,
// and issues an HMAC-signed X-LightFun-Session token.
func (e *Engine) VerifyWebSessionAuth(ctx context.Context, intentID, address, l1Sig string) (*VerifiedWebSession, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
	}
	intent, ok := e.webAuth.Take(intentID)
	if !ok {
		return nil, errors.New("trading authorization expired — please try again")
	}
	if !strings.EqualFold(intent.Address, address) {
		return nil, errors.New("wallet address mismatch")
	}
	l1Sig = strings.TrimSpace(l1Sig)
	if l1Sig == "" {
		return nil, errors.New("wallet signature required")
	}

	var txHash string
	switch intent.Mode {
	case "CHANGE_PUB_KEY":
		if intent.ChangePubKeyTx == nil {
			return nil, errors.New("invalid ChangePubKey intent")
		}
		intent.ChangePubKeyTx.L1Sig = l1Sig
		if err := intent.ChangePubKeyTx.Validate(); err != nil {
			return nil, fmt.Errorf("invalid Lighter ChangePubKey signature: %w", err)
		}
		recovered := intent.ChangePubKeyTx.GetL1AddressBySignature().Hex()
		if !strings.EqualFold(recovered, intent.Address) {
			return nil, errors.New("wallet signature signer does not match connected address")
		}
		h, err := e.lighter.SendSignedTx(ctx, intent.ChangePubKeyTx)
		if err != nil {
			return nil, fmt.Errorf("Lighter Core rejected API key authorization: %w", err)
		}
		txHash = h
		_, _ = e.db.Exec(`UPDATE web_lighter_sessions SET registered=1, account_index=?, updated_at=? WHERE address=?`,
			intent.AccountIndex, time.Now().UnixMilli(), strings.ToLower(intent.Address))

	case "LOGIN_CHALLENGE":
		if err := VerifyEIP191Signature(intent.Challenge, l1Sig, intent.Address); err != nil {
			return nil, err
		}

	default:
		return nil, errors.New("unknown authorization mode")
	}

	token, expMs, err := IssueWebSessionToken(e.cfg.WalletEncKey, intent.Address)
	if err != nil {
		return nil, err
	}
	return &VerifiedWebSession{
		SessionToken: token,
		ExpiresAt:    expMs,
		Address:      intent.Address,
		AccountIndex: intent.AccountIndex,
		APIKeyIndex:  intent.APIKeyIndex,
		Registered:   true,
		TxHash:       txHash,
	}, nil
}

// --- Non-Custodial Web Perps <-> Spot Route Transfer (Prepare -> personal_sign -> Submit) ---

type PreparedWebCoreRoute struct {
	IntentID        string  `json:"intentId"`
	Address         string  `json:"address"`
	FromRoute       string  `json:"fromRoute"`
	ToRoute         string  `json:"toRoute"`
	AccountIndex    int64   `json:"accountIndex"`
	AmountUsdc      float64 `json:"amountUsdc"`
	TransferFeeUsdc float64 `json:"transferFeeUsdc"`
	ChainID         uint32  `json:"chainId"`
	L1SignatureBody string  `json:"l1SignatureBody"`
	ExpiresAt       int64   `json:"expiresAt"`
}

type webRouteIntent struct {
	Prep      PreparedWebCoreRoute
	TxInfo    *txtypes.L2TransferTxInfo
	ExpiresAt time.Time
}

type webRouteIntentStore struct {
	mu    sync.Mutex
	items map[string]*webRouteIntent
}

func newWebRouteIntentStore() *webRouteIntentStore {
	return &webRouteIntentStore{items: make(map[string]*webRouteIntent)}
}

func (s *webRouteIntentStore) Put(id string, rec *webRouteIntent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.items {
		if now.After(v.ExpiresAt) {
			delete(s.items, k)
		}
	}
	s.items[id] = rec
}

func (s *webRouteIntentStore) Take(id string) (*webRouteIntent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.items[id]
	if !ok {
		return nil, false
	}
	delete(s.items, id)
	if time.Now().After(rec.ExpiresAt) {
		return nil, false
	}
	return rec, true
}

func (e *Engine) PrepareWebCoreRoute(ctx context.Context, verifiedWebAddr, address, fromRoute, toRoute string, amountUsdc float64) (*PreparedWebCoreRoute, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
	}
	if verifiedWebAddr == "" || !strings.EqualFold(verifiedWebAddr, address) {
		return nil, errors.New("click Enable Trading in the header to authorize Lighter Core transfers")
	}
	fromRoute = strings.ToUpper(strings.TrimSpace(fromRoute))
	toRoute = strings.ToUpper(strings.TrimSpace(toRoute))
	if (fromRoute != "PERPS" && fromRoute != "SPOT") || (toRoute != "PERPS" && toRoute != "SPOT") || fromRoute == toRoute {
		return nil, errors.New("route must be PERPS <-> SPOT")
	}
	if amountUsdc <= 0 || math.IsNaN(amountUsdc) || math.IsInf(amountUsdc, 0) {
		return nil, errors.New("positive amount required")
	}

	var fromCode, toCode uint8 = txtypes.AssetRouteType_Perps, txtypes.AssetRouteType_Spot
	if fromRoute == "SPOT" {
		fromCode, toCode = txtypes.AssetRouteType_Spot, txtypes.AssetRouteType_Perps
	}

	snap := e.lighter.FetchCoreAccount(ctx, address)
	if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
		return nil, errors.New("Lighter Core Mainnet account not found yet — deposit USDC via Bridge -> Deposit")
	}
	if fromRoute == "PERPS" && snap.AvailableUsdc+0.01 < amountUsdc {
		return nil, fmt.Errorf("insufficient Perps available USDC (have $%.2f, need $%.2f)", snap.AvailableUsdc, amountUsdc)
	}
	if fromRoute == "SPOT" {
		spotUsdc := e.spotAssetBalance(snap, "USDC")
		if spotUsdc+0.01 < amountUsdc {
			return nil, fmt.Errorf("insufficient Spot USDC (have $%.2f, need $%.2f)", spotUsdc, amountUsdc)
		}
	}

	txClient, _, err := e.buildWebTxClient(ctx, address, snap.AccountIndex)
	if err != nil {
		return nil, err
	}
	authToken, _ := txClient.GetAuthToken(time.Now().Add(5 * time.Minute))
	fee := e.lighter.QueryTransferFee(ctx, snap.AccountIndex, snap.AccountIndex, authToken)

	exp := time.Now().Add(webActionIntentTTL)
	txInfo, err := txClient.GetTransferTransaction(&lightertypes.TransferTxReq{
		ToAccountIndex: snap.AccountIndex,
		AssetIndex:     usdcAssetIndex,
		FromRouteType:  fromCode,
		ToRouteType:    toCode,
		Amount:         int64(math.Round(amountUsdc * 1e6)),
		USDCFee:        fee.RawFee,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("build Lighter route transfer: %w", err)
	}

	intentID := uid("wcr")
	prep := PreparedWebCoreRoute{
		IntentID:        intentID,
		Address:         toEIP55Address(address),
		FromRoute:       fromRoute,
		ToRoute:         toRoute,
		AccountIndex:    snap.AccountIndex,
		AmountUsdc:      amountUsdc,
		TransferFeeUsdc: fee.TransferFeeUSDC,
		ChainID:         e.cfg.LighterChainID,
		L1SignatureBody: txInfo.GetL1SignatureBody(e.cfg.LighterChainID),
		ExpiresAt:       exp.UnixMilli(),
	}
	e.webRoute.Put(intentID, &webRouteIntent{
		Prep:      prep,
		TxInfo:    txInfo,
		ExpiresAt: exp,
	})
	return &prep, nil
}

func (e *Engine) SubmitSignedWebCoreRoute(ctx context.Context, verifiedWebAddr, intentID, l1Sig string) (*CoreRouteTransferResult, error) {
	rec, ok := e.webRoute.Take(intentID)
	if !ok {
		return nil, errors.New("prepared route transfer expired or not found")
	}
	if verifiedWebAddr != "" && !strings.EqualFold(verifiedWebAddr, rec.Prep.Address) {
		return nil, errors.New("wallet session mismatch")
	}
	l1Sig = strings.TrimSpace(l1Sig)
	if l1Sig == "" {
		return nil, errors.New("l1Sig is required")
	}
	rec.TxInfo.L1Sig = l1Sig
	if err := rec.TxInfo.Validate(); err != nil {
		return nil, fmt.Errorf("invalid L1 signature: %w", err)
	}
	recovered := rec.TxInfo.GetL1AddressBySignature(e.cfg.LighterChainID)
	if !strings.EqualFold(recovered.Hex(), rec.Prep.Address) {
		return nil, errors.New("L1 signature signer does not match wallet address")
	}
	txHash, err := e.lighter.SendSignedTx(ctx, rec.TxInfo)
	if err != nil {
		return nil, fmt.Errorf("Lighter Core route transfer failed: %w", err)
	}
	e.lighter.InvalidateCoreAccountCache(rec.Prep.Address)
	res := &CoreRouteTransferResult{
		ID:            uid("crt"),
		Address:       rec.Prep.Address,
		FromRoute:     rec.Prep.FromRoute,
		ToRoute:       rec.Prep.ToRoute,
		AmountUsdc:    rec.Prep.AmountUsdc,
		FeeUsdc:       rec.Prep.TransferFeeUsdc,
		ExecutionMode: "LIVE_LIGHTER_CORE",
		TxHash:        txHash,
		CreatedAt:     time.Now().UnixMilli(),
	}
	e.hub.PublishTopic("wallet:"+strings.ToLower(rec.Prep.Address), "BRIDGE_COMPLETED", res)
	return res, nil
}

// --- Non-Custodial Web Launch Creation (Prepare -> personal_sign -> Submit) ---

type PreparedWebLaunch struct {
	IntentID             string  `json:"intentId"`
	LaunchID             string  `json:"launchId"`
	CreatorAddress       string  `json:"creatorAddress"`
	VaultMasterIndex     int64   `json:"vaultMasterIndex"`
	VaultSubaccountIndex int64   `json:"vaultSubaccountIndex"`
	CreationFeeUsdc      float64 `json:"creationFeeUsdc"`
	InitialBuyUsdc       float64 `json:"initialBuyUsdc"`
	TotalUsdc            float64 `json:"totalUsdc"`
	TransferFeeUsdc      float64 `json:"transferFeeUsdc"`
	ChainID              uint32  `json:"chainId"`
	L1SignatureBody      string  `json:"l1SignatureBody"`
	ExpiresAt            int64   `json:"expiresAt"`
}

type webLaunchIntent struct {
	Prep      PreparedWebLaunch
	Input     CreateLaunchInput
	Vault     *TokenVault
	TxInfo    *txtypes.L2TransferTxInfo
	ExpiresAt time.Time
}

type webLaunchIntentStore struct {
	mu    sync.Mutex
	items map[string]*webLaunchIntent
}

func newWebLaunchIntentStore() *webLaunchIntentStore {
	return &webLaunchIntentStore{items: make(map[string]*webLaunchIntent)}
}

func (s *webLaunchIntentStore) Put(id string, rec *webLaunchIntent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.items {
		if now.After(v.ExpiresAt) {
			delete(s.items, k)
		}
	}
	s.items[id] = rec
}

func (s *webLaunchIntentStore) Take(id string) (*webLaunchIntent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.items[id]
	if !ok {
		return nil, false
	}
	delete(s.items, id)
	if time.Now().After(rec.ExpiresAt) {
		return nil, false
	}
	return rec, true
}

func (e *Engine) PrepareWebLaunch(ctx context.Context, in CreateLaunchInput) (*PreparedWebLaunch, error) {
	if in.Mode != "EVM_PERP_BACKED" && in.Mode != "EVM_CLASSIC_REWARDS" {
		return nil, errors.New("select Perp-Backed or Spot Rewards mode")
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Symbol = cleanTicker(in.Symbol, 12)
	if len(in.Name) < 2 || len(in.Symbol) < 2 {
		return nil, errors.New("name and symbol required")
	}
	if !evmAddrRe.MatchString(in.CreatorAddress) {
		return nil, errors.New("valid 0x creatorAddress required")
	}
	if in.VerifiedWebAddress == "" || !strings.EqualFold(in.VerifiedWebAddress, in.CreatorAddress) {
		return nil, errors.New("click Enable Trading in the header to authorize token launch")
	}
	if in.InitialBuyUsdc < 0 || math.IsNaN(in.InitialBuyUsdc) || math.IsInf(in.InitialBuyUsdc, 0) {
		in.InitialBuyUsdc = 0
	}
	creationFee := e.cfg.LaunchCreationFeeUSDC
	totalSend := creationFee + in.InitialBuyUsdc
	if totalSend < 1.0 {
		return nil, errors.New("minimum Lighter Core transfer is 1.00 USDC")
	}

	snap := e.lighter.FetchCoreAccount(ctx, in.CreatorAddress)
	if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
		return nil, errors.New("Lighter Core Mainnet account not found yet — deposit USDC via Bridge -> Deposit")
	}
	txClient, _, err := e.buildWebTxClient(ctx, in.CreatorAddress, snap.AccountIndex)
	if err != nil {
		return nil, err
	}

	intentID := uid("wli")
	launchID := uid("lnch")
	vault, err := e.vaults.ReserveReadyVault(intentID)
	if err != nil {
		return nil, err
	}

	authToken, _ := txClient.GetAuthToken(time.Now().Add(5 * time.Minute))
	fee := e.lighter.QueryTransferFee(ctx, snap.AccountIndex, vault.MasterAccountIndex, authToken)
	needTotal := totalSend + fee.TransferFeeUSDC
	if snap.AvailableUsdc+0.01 < needTotal {
		e.vaults.ReleaseReservedVault(vault.ID, intentID)
		return nil, fmt.Errorf("insufficient Lighter Core USDC (available $%.2f, need $%.2f including $%.2f creation fee)",
			snap.AvailableUsdc, needTotal, creationFee)
	}

	memo := EncodeLightFunMemo(MemoOpCreate, launchID, uint64(math.Round(in.InitialBuyUsdc*100)))
	exp := time.Now().Add(webActionIntentTTL)
	txInfo, err := txClient.GetTransferTransaction(&lightertypes.TransferTxReq{
		ToAccountIndex: vault.MasterAccountIndex,
		AssetIndex:     usdcAssetIndex,
		FromRouteType:  txtypes.AssetRouteType_Perps,
		ToRouteType:    txtypes.AssetRouteType_Perps,
		Amount:         int64(math.Round(totalSend * 1e6)),
		USDCFee:        fee.RawFee,
		Memo:           memo,
	}, nil)
	if err != nil {
		e.vaults.ReleaseReservedVault(vault.ID, intentID)
		return nil, fmt.Errorf("build launch transfer: %w", err)
	}

	prep := PreparedWebLaunch{
		IntentID:             intentID,
		LaunchID:             launchID,
		CreatorAddress:       toEIP55Address(in.CreatorAddress),
		VaultMasterIndex:     vault.MasterAccountIndex,
		VaultSubaccountIndex: vault.SubaccountIndex,
		CreationFeeUsdc:      creationFee,
		InitialBuyUsdc:       in.InitialBuyUsdc,
		TotalUsdc:            totalSend,
		TransferFeeUsdc:      fee.TransferFeeUSDC,
		ChainID:              e.cfg.LighterChainID,
		L1SignatureBody:      txInfo.GetL1SignatureBody(e.cfg.LighterChainID),
		ExpiresAt:            exp.UnixMilli(),
	}
	in.CreatorAddress = prep.CreatorAddress
	e.webLaunch.Put(intentID, &webLaunchIntent{
		Prep:      prep,
		Input:     in,
		Vault:     vault,
		TxInfo:    txInfo,
		ExpiresAt: exp,
	})
	return &prep, nil
}

func (e *Engine) SubmitSignedWebLaunch(ctx context.Context, verifiedWebAddr, intentID, l1Sig string) (*LaunchDetail, error) {
	rec, ok := e.webLaunch.Take(intentID)
	if !ok {
		return nil, errors.New("prepared token launch expired or not found")
	}
	if verifiedWebAddr != "" && !strings.EqualFold(verifiedWebAddr, rec.Prep.CreatorAddress) {
		e.vaults.ReleaseReservedVault(rec.Vault.ID, intentID)
		return nil, errors.New("wallet session mismatch")
	}
	l1Sig = strings.TrimSpace(l1Sig)
	if l1Sig == "" {
		e.vaults.ReleaseReservedVault(rec.Vault.ID, intentID)
		return nil, errors.New("l1Sig is required")
	}
	rec.TxInfo.L1Sig = l1Sig
	if err := rec.TxInfo.Validate(); err != nil {
		e.vaults.ReleaseReservedVault(rec.Vault.ID, intentID)
		return nil, fmt.Errorf("invalid L1 signature: %w", err)
	}
	recovered := rec.TxInfo.GetL1AddressBySignature(e.cfg.LighterChainID)
	if !strings.EqualFold(recovered.Hex(), rec.Prep.CreatorAddress) {
		e.vaults.ReleaseReservedVault(rec.Vault.ID, intentID)
		return nil, errors.New("L1 signature signer does not match creatorAddress")
	}

	txHash, err := e.lighter.SendSignedTx(ctx, rec.TxInfo)
	if err != nil {
		e.vaults.ReleaseReservedVault(rec.Vault.ID, intentID)
		return nil, fmt.Errorf("Lighter Core launch funding transfer failed: %w", err)
	}

	if err := e.vaults.CommitReservedVault(rec.Vault.ID, intentID, rec.Prep.LaunchID); err != nil {
		return nil, fmt.Errorf("commit reserved vault: %w", err)
	}
	e.lighter.InvalidateCoreAccountCache(rec.Prep.CreatorAddress)

	// Sweep $5 creation fee from Master vault -> Protocol Treasury asynchronously.
	if rec.Prep.CreationFeeUsdc >= 1.0 {
		if adapter, ok := e.settlement.(*CoreDirectSettlementAdapter); ok {
			go adapter.sweepProtocolFee(rec.Vault.ID, rec.Prep.LaunchID, rec.Prep.CreationFeeUsdc)
		}
	}

	return e.finalizeLaunchRecord(rec.Prep.LaunchID, rec.Input, "CORE_DIRECT", rec.Vault, txHash)
}
