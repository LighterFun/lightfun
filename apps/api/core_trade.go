package main

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	lighterclient "github.com/elliottech/lighter-go/client"
	lighterhttp "github.com/elliottech/lighter-go/client/http"
	lightertypes "github.com/elliottech/lighter-go/types"
	"github.com/elliottech/lighter-go/types/txtypes"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

const (
	defaultLighterAPIKeyIndex uint8 = 3
	usdcAssetIndex            int16 = 3
)

type CoreOrderInput struct {
	Address          string  `json:"address"`
	MarketID         int     `json:"marketId"`
	MarketKind       string  `json:"marketKind"` // PERP | SPOT (auto-detected if empty)
	Side             string  `json:"side"`       // LONG | SHORT | BUY | SELL
	OrderType        string  `json:"orderType"`  // MARKET | LIMIT
	AmountUsd        float64 `json:"amountUsd"`  // Margin USD for PERP, Quote USD for SPOT BUY
	SizeBase         float64 `json:"sizeBase"`   // Optional explicit base amount (e.g. SPOT SELL or Close)
	Price            float64 `json:"price"`      // Optional limit price
	Leverage         float64 `json:"leverage"`   // 1..maxLev for PERP
	MarginMode       string  `json:"marginMode"` // CROSS | ISOLATED
	ReduceOnly       bool    `json:"reduceOnly"`
	MaxSlippageBps     int     `json:"maxSlippageBps"` // 100..5000 bps (default 1000 = 10%)
	CallerTelegramID   int64   `json:"-"`              // Set strictly by Telegram bot or HMAC-verified Mini App initData
	VerifiedWebAddress string  `json:"-"`              // Set strictly by HMAC-verified X-LightFun-Session
}

func computeCoreIOCLimitPrice(refPrice float64, isAsk uint8, maxSlippageBps int, priceDec int) float64 {
	bps := maxSlippageBps
	if bps <= 0 {
		bps = DefaultSlippageBps
	}
	if bps < 30 {
		bps = 30
	}
	if bps > 5000 {
		bps = 5000
	}
	slip := float64(bps) / 10000.0
	if isAsk == 0 {
		return refPrice * (1.0 + slip)
	}
	minTick := math.Pow10(-priceDec)
	return math.Max(refPrice*(1.0-slip), minTick)
}

// computeSafeScaledBase converts desired sizeBase into Lighter integer base units while ensuring
// non-reduceOnly orders never round down below exchange min_base_amount or min_quote_amount
// (e.g. $10 @ 1x on LIT must never round to 4.87 LIT = $9.996 < $10.00).
func computeSafeScaledBase(
	sizeBase, refPrice, checkPrice, minQuote, minBase, leverage, availableUsdc float64,
	kind string,
	reduceOnly bool,
	sizeDec int,
) int64 {
	scale := math.Pow10(sizeDec)
	scaledBase := int64(math.Round(sizeBase * scale))
	if reduceOnly {
		return scaledBase
	}
	if minBase > 0 {
		minBaseScaled := int64(math.Ceil(minBase*scale - 1e-9))
		if scaledBase < minBaseScaled {
			scaledBase = minBaseScaled
		}
	}
	if minQuote > 0 && checkPrice > 0 {
		safeQuoteFloor := minQuote * 1.005 // +0.5% cushion ($10.05 on $10 min) against intra-second tick wiggle
		if (float64(scaledBase)/scale)*checkPrice < safeQuoteFloor {
			bumped := int64(math.Ceil((safeQuoteFloor / checkPrice) * scale))
			bumpedMargin := ((float64(bumped) / scale) * refPrice) / math.Max(1, leverage)
			if kind != "PERP" || availableUsdc <= 0 || bumpedMargin <= availableUsdc*0.998 {
				scaledBase = bumped
			} else {
				exactMin := int64(math.Ceil((minQuote / checkPrice) * scale))
				if exactMin > scaledBase {
					scaledBase = exactMin
				}
			}
		}
	}
	return scaledBase
}

type CoreOrderRecord struct {
	ID            string  `json:"id"`
	Address       string  `json:"address"`
	MarketID      int     `json:"marketId"`
	Symbol        string  `json:"symbol"`
	MarketKind    string  `json:"marketKind"` // PERP | SPOT
	Side          string  `json:"side"`       // LONG | SHORT | BUY | SELL
	OrderType     string  `json:"orderType"`  // MARKET | LIMIT
	SizeBase      float64 `json:"sizeBase"`
	Price         float64 `json:"price"`
	NotionalUsd   float64 `json:"notionalUsd"`
	Leverage      float64 `json:"leverage"`
	ExecutionMode string  `json:"executionMode"` // LIVE_LIGHTER_CORE | UNIFIED_SIM
	Status        string  `json:"status"`        // FILLED | SUBMITTED | REJECTED
	TxHash        string  `json:"txHash"`
	ErrorMsg      string  `json:"errorMsg,omitempty"`
	CreatedAt     int64   `json:"createdAt"`
}

type CorePositionView struct {
	MarketID         int     `json:"marketId"`
	Symbol           string  `json:"symbol"`
	MarketKind       string  `json:"marketKind"` // PERP | SPOT
	Side             string  `json:"side"`       // LONG | SHORT | SPOT
	SizeBase         float64 `json:"sizeBase"`
	EntryPrice       float64 `json:"entryPrice"`
	MarkPrice        float64 `json:"markPrice"`
	NotionalUsd      float64 `json:"notionalUsd"`
	MarginUsd        float64 `json:"marginUsd"`
	Leverage         float64 `json:"leverage"`
	LiquidationPrice float64 `json:"liquidationPrice"`
	UnrealizedPnlUsd float64 `json:"unrealizedPnlUsd"`
	RealizedPnlUsd   float64 `json:"realizedPnlUsd"`
	UnrealizedPnlPct float64 `json:"unrealizedPnlPct"`
	ExecutionMode    string  `json:"executionMode"` // LIVE_LIGHTER_CORE | UNIFIED_SIM
	UpdatedAt        int64   `json:"updatedAt"`
}

type CoreTpSlOrder struct {
	ID               string  `json:"id"`
	Address          string  `json:"address"`
	MarketID         int     `json:"marketId"`
	Symbol           string  `json:"symbol"`
	OrderKind        string  `json:"orderKind"` // TP | SL
	ClientOrderIndex int64   `json:"clientOrderIndex"`
	TriggerPrice     float64 `json:"triggerPrice"`
	SizeBase         float64 `json:"sizeBase"`
	Status           string  `json:"status"` // ACTIVE | CANCELLED | FILLED
	TxHash           string  `json:"txHash"`
	CreatedAt        int64   `json:"createdAt"`
}

type CorePortfolio struct {
	Address         string              `json:"address"`
	CoreTradingUsdc float64             `json:"coreTradingUsdc"`
	EvmTradingUsdc  float64             `json:"evmTradingUsdc"`
	OnChain         CoreAccountSnapshot `json:"onChain"`
	PerpPositions   []CorePositionView  `json:"perpPositions"`
	SpotHoldings    []CorePositionView  `json:"spotHoldings"`
	TpSlOrders      []CoreTpSlOrder     `json:"tpSlOrders"`
	RecentOrders    []CoreOrderRecord   `json:"recentOrders"`
	TotalUnrealized  float64            `json:"totalUnrealizedPnl"`
	TotalMarginUsd   float64            `json:"totalMarginUsd"`
	TotalSpotUsd     float64            `json:"totalSpotUsd"`
	UpdatedAt        int64              `json:"updatedAt"`
}

type storedLighterKey struct {
	Address       string
	AccountIndex  int64
	APIKeyIndex   uint8
	APIPrivateKey string // hex with 0x
	APIPublicKey  string // hex with 0x (40 bytes = 80 hex chars)
	Registered    bool
}

// SignL1PersonalMessage computes an EIP-191 personal_sign signature compatible with Lighter L2 ChangePubKey / Transfer verification.
func SignL1PersonalMessage(privHex string, message string) (string, error) {
	clean := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(privHex), "0x"), "0X")
	key, err := ethcrypto.HexToECDSA(clean)
	if err != nil {
		return "", fmt.Errorf("invalid L1 private key: %w", err)
	}
	prefixed := fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(message), message)
	hash := ethcrypto.Keccak256Hash([]byte(prefixed))
	sig, err := ethcrypto.Sign(hash.Bytes(), key)
	if err != nil {
		return "", fmt.Errorf("L1 sign failed: %w", err)
	}
	if len(sig) == 65 && sig[64] < 27 {
		sig[64] += 27
	}
	return hexutil.Encode(sig), nil
}

// EnsureLighterAPIKey loads or creates an HKDF+AES-256-GCM encrypted Poseidon-Schnorr Lighter API keypair.
func (e *Engine) EnsureLighterAPIKey(address string, accountIndex int64) (*storedLighterKey, error) {
	low := strings.ToLower(strings.TrimSpace(address))
	scope := fmt.Sprintf("lightfun:v2:apikey:%s", low)
	var accIdx int64
	var keyIdx int
	var encPriv, pubHex string
	var regInt int
	err := e.db.QueryRow(`SELECT account_index, api_key_index, enc_api_privkey, api_pubkey, registered FROM lighter_api_keys WHERE address=? LIMIT 1`,
		low).Scan(&accIdx, &keyIdx, &encPriv, &pubHex, &regInt)
	if err == nil {
		priv, wasLegacy, dErr := decryptScopedSecret(encPriv, e.cfg.WalletEncKey, nil, scope)
		if dErr == nil && priv != "" {
			if wasLegacy {
				if up, uErr := encryptScopedSecret(priv, e.cfg.WalletEncKey, nil, scope); uErr == nil {
					_, _ = e.db.Exec(`UPDATE lighter_api_keys SET enc_api_privkey=? WHERE address=?`, up, low)
				}
			}
			if accountIndex > 0 && accIdx != accountIndex {
				_, _ = e.db.Exec(`UPDATE lighter_api_keys SET account_index=?, updated_at=? WHERE address=?`,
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
		return nil, fmt.Errorf("generate Lighter API key: %w", err)
	}
	enc, err := encryptScopedSecret(privHex, e.cfg.WalletEncKey, nil, scope)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	_, err = e.db.Exec(`
		INSERT INTO lighter_api_keys (address, account_index, api_key_index, enc_api_privkey, api_pubkey, registered, updated_at)
		VALUES (?, ?, ?, ?, ?, 0, ?)
		ON CONFLICT(address) DO UPDATE SET
			account_index=excluded.account_index, enc_api_privkey=excluded.enc_api_privkey,
			api_pubkey=excluded.api_pubkey, registered=0, updated_at=excluded.updated_at
	`, low, accountIndex, int(defaultLighterAPIKeyIndex), enc, pubKeyHex, now)
	if err != nil {
		return nil, err
	}
	return &storedLighterKey{
		Address:       low,
		AccountIndex:  accountIndex,
		APIKeyIndex:   defaultLighterAPIKeyIndex,
		APIPrivateKey: privHex,
		APIPublicKey:  pubKeyHex,
		Registered:    false,
	}, nil
}

// buildTxClient prepares a ready-to-sign Lighter TxClient and automatically registers the API key on-chain if needed.
func (e *Engine) buildTxClient(ctx context.Context, address, l1PrivHex string, accountIndex int64) (*lighterclient.TxClient, *storedLighterKey, error) {
	if accountIndex <= 0 {
		return nil, nil, errors.New("Lighter account not registered on-chain yet")
	}
	apiKey, err := e.EnsureLighterAPIKey(address, accountIndex)
	if err != nil {
		return nil, nil, err
	}
	httpClient := lighterhttp.NewClient(e.cfg.LighterAPIBase)
	txClient, err := lighterclient.NewTxClient(httpClient, apiKey.APIPrivateKey, accountIndex, apiKey.APIKeyIndex, e.cfg.LighterChainID)
	if err != nil {
		return nil, nil, fmt.Errorf("init lighter tx client: %w", err)
	}

	// Register API key on Lighter Core if not yet registered
	if !apiKey.Registered {
		if err := txClient.Check(); err != nil {
			if l1PrivHex == "" {
				return nil, nil, errors.New("managed L1 private key required to register Lighter API key")
			}
			pubBytes, pErr := hex.DecodeString(strings.TrimPrefix(strings.TrimPrefix(apiKey.APIPublicKey, "0x"), "0X"))
			if pErr != nil || len(pubBytes) != 40 {
				return nil, nil, errors.New("invalid Lighter API public key")
			}
			var pub40 [40]byte
			copy(pub40[:], pubBytes)

			txInfo, cErr := txClient.GetChangePubKeyTransaction(&lightertypes.ChangePubKeyReq{PubKey: pub40}, nil)
			if cErr != nil {
				return nil, nil, fmt.Errorf("construct ChangePubKey tx: %w", cErr)
			}
			l1Sig, sErr := SignL1PersonalMessage(l1PrivHex, txInfo.GetL1SignatureBody())
			if sErr != nil {
				return nil, nil, sErr
			}
			txInfo.L1Sig = l1Sig
			if _, sendErr := e.lighter.SendSignedTx(ctx, txInfo); sendErr != nil {
				return nil, nil, fmt.Errorf("register Lighter API key: %w", sendErr)
			}
		}
		_, _ = e.db.Exec(`UPDATE lighter_api_keys SET registered=1, updated_at=? WHERE address=?`,
			time.Now().UnixMilli(), strings.ToLower(address))
		apiKey.Registered = true
	}
	e.ensureWalletReferralAppliedAsync(address, txClient)
	return txClient, apiKey, nil
}

// SendSignedTx submits any signed Lighter L2 transaction via POST /api/v1/sendTx.
func (c *LighterClient) SendSignedTx(ctx context.Context, tx txtypes.TxInfo) (string, error) {
	txJSON, err := tx.GetTxInfo()
	if err != nil {
		return "", fmt.Errorf("serialize tx_info: %w", err)
	}
	h, err := c.SendRawTxInfoJSON(ctx, tx.GetTxType(), txJSON)
	if err != nil {
		return "", err
	}
	if h != "" {
		return h, nil
	}
	return tx.GetTxHash(), nil
}

// SendRawTxInfoJSON submits a serialized Lighter Core tx_info JSON payload to POST /api/v1/sendTx.
func (c *LighterClient) SendRawTxInfoJSON(ctx context.Context, txType uint8, txJSON string) (string, error) {
	form := url.Values{}
	form.Set("tx_type", strconv.Itoa(int(txType)))
	form.Set("tx_info", txJSON)
	form.Set("price_protection", "true")

	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodPost, c.cfg.LighterAPIBase+"/api/v1/sendTx", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))

	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		TxHash  string `json:"tx_hash"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusOK || (out.Code != 0 && out.Code != 200) {
		msg := out.Message
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return "", errors.New(msg)
	}
	if out.TxHash != "" {
		return out.TxHash, nil
	}
	return "", nil
}

// PlaceCoreOrder executes a Lighter Core Perps (Long/Short) or Spot (Buy/Sell) order.
// Uses live signed Lighter L2 transactions whenever the wallet has on-chain Lighter collateral and a managed L1 key;
// seamlessly falls back to live-priced Unified Sim mode when on-chain L2 balance is $0 or wallet is web-linked.
func (e *Engine) PlaceCoreOrder(ctx context.Context, in CoreOrderInput) (*CoreOrderRecord, error) {
	if !evmAddrRe.MatchString(in.Address) {
		return nil, errors.New("valid 0x address required")
	}
	side := strings.ToUpper(strings.TrimSpace(in.Side))
	orderType := strings.ToUpper(strings.TrimSpace(in.OrderType))
	if orderType != "LIMIT" {
		orderType = "MARKET"
	}

	// Resolve market metadata (Perp or Spot)
	perp := e.lighter.FindPerpByID(in.MarketID)
	spot := e.lighter.FindSpotByID(in.MarketID)
	kind := strings.ToUpper(strings.TrimSpace(in.MarketKind))
	if kind == "" {
		if spot != nil {
			kind = "SPOT"
		} else if perp != nil {
			kind = "PERP"
		}
	}
	if kind == "PERP" && perp == nil {
		return nil, fmt.Errorf("perp market %d not found", in.MarketID)
	}
	if kind == "SPOT" && spot == nil {
		return nil, fmt.Errorf("spot market %d not found", in.MarketID)
	}
	if kind != "PERP" && kind != "SPOT" {
		return nil, fmt.Errorf("market %d not found", in.MarketID)
	}

	var symbol string
	var refPrice, checkPrice float64
	var minQuote, minBase float64
	var sizeDec, priceDec int
	var maxLev float64 = 1
	var isAsk uint8

	if kind == "PERP" {
		symbol = perp.Symbol
		sizeDec = perp.SizeDecimals
		priceDec = perp.PriceDecimals
		maxLev = float64(perp.MaxLeverage)
		minQuote = perp.MinQuoteAmount
		if minQuote <= 0 {
			minQuote = 10
		}
		minBase = perp.MinBaseAmount
		if side == "BUY" {
			side = "LONG"
		} else if side == "SELL" {
			side = "SHORT"
		}
		if side != "LONG" && side != "SHORT" {
			return nil, errors.New("perp side must be LONG or SHORT")
		}
		if side == "SHORT" {
			isAsk = 1
		}
		refPrice = perp.MarkPrice
		if refPrice <= 0 {
			refPrice = perp.LastTradePrice
		}
		if side == "LONG" && perp.BestAskPrice > 0 {
			refPrice = perp.BestAskPrice
		} else if side == "SHORT" && perp.BestBidPrice > 0 {
			refPrice = perp.BestBidPrice
		}
		checkPrice = refPrice
		if perp.MarkPrice > 0 && perp.MarkPrice < checkPrice {
			checkPrice = perp.MarkPrice
		}
		if perp.BestBidPrice > 0 && perp.BestBidPrice < checkPrice {
			checkPrice = perp.BestBidPrice
		}
		if in.Leverage <= 0 {
			in.Leverage = 1
		}
		if in.Leverage > maxLev {
			in.Leverage = maxLev
		}
	} else {
		symbol = spot.Symbol
		sizeDec = spot.SizeDecimals
		priceDec = spot.PriceDecimals
		minQuote = spot.MinQuoteAmount
		minBase = spot.MinBaseAmount
		if side == "LONG" {
			side = "BUY"
		} else if side == "SHORT" {
			side = "SELL"
		}
		if side != "BUY" && side != "SELL" {
			return nil, errors.New("spot side must be BUY or SELL")
		}
		if side == "SELL" {
			isAsk = 1
		}
		refPrice = spot.LastTradePrice
		if side == "BUY" && spot.BestAskPrice > 0 {
			refPrice = spot.BestAskPrice
		} else if side == "SELL" && spot.BestBidPrice > 0 {
			refPrice = spot.BestBidPrice
		}
		checkPrice = refPrice
		if spot.BestBidPrice > 0 && spot.BestBidPrice < checkPrice {
			checkPrice = spot.BestBidPrice
		}
		in.Leverage = 1
	}

	if orderType == "LIMIT" && in.Price > 0 {
		refPrice = in.Price
		checkPrice = in.Price
	}
	if refPrice <= 0 {
		return nil, errors.New("live market price unavailable")
	}
	if checkPrice <= 0 {
		checkPrice = refPrice
	}

	var sizeBase, notionalUsd, marginUsd float64
	if in.SizeBase > 0 {
		sizeBase = in.SizeBase
		notionalUsd = sizeBase * refPrice
		marginUsd = notionalUsd / math.Max(1, in.Leverage)
	} else if in.AmountUsd > 0 {
		if kind == "PERP" {
			marginUsd = in.AmountUsd
			notionalUsd = marginUsd * math.Max(1, in.Leverage)
			sizeBase = notionalUsd / refPrice
		} else {
			notionalUsd = in.AmountUsd
			marginUsd = in.AmountUsd
			sizeBase = notionalUsd / refPrice
		}
	} else {
		return nil, errors.New("amountUsd or sizeBase required")
	}

	if notionalUsd < 1 {
		return nil, errors.New("minimum order notional is $1")
	}

	// Enforce exchange minimum order size BEFORE signing/submitting so users get clear guidance
	// (and allow tiny rounding tolerance when user enters exact minimum like $10 @ 1x).
	minNotional := math.Max(minQuote, minBase*refPrice)
	if !in.ReduceOnly && minNotional > 0 && notionalUsd < minNotional-0.05 {
		if kind == "PERP" {
			minMargin := minNotional / math.Max(1, in.Leverage)
			return nil, fmt.Errorf("minimum order size for %s is $%.2f (at %.0fx leverage, margin must be at least $%.2f)", symbol, minNotional, in.Leverage, minMargin)
		}
		return nil, fmt.Errorf("minimum order size for %s is $%.2f", symbol, minNotional)
	}

	// Attempt real on-chain Lighter Core execution for either:
	//  1. Verified Telegram managed wallet (API key #3), OR
	//  2. Verified non-custodial Web browser session (API key #5 via X-LightFun-Session).
	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(in.CallerTelegramID, in.Address)
	if errors.Is(keyErr, ErrVaultLocked) {
		return nil, ErrVaultLocked
	}
	hasManagedKey := keyErr == nil && l1Priv != ""
	hasWebSession := !hasManagedKey && in.VerifiedWebAddress != "" &&
		strings.EqualFold(in.VerifiedWebAddress, in.Address) &&
		e.hasRegisteredWebSessionKey(in.Address)
	hasLiveAuth := hasManagedKey || hasWebSession

	snap := e.lighter.FetchCoreAccount(ctx, in.Address)
	// If user selected 100% margin right as mark PnL ticked down by a fraction of a cent,
	// gently fit within 99.5% of live available margin rather than failing with a $0.01 diff.
	if kind == "PERP" && !in.ReduceOnly && snap.Found && snap.AvailableUsdc > 0 &&
		marginUsd > snap.AvailableUsdc && marginUsd <= snap.AvailableUsdc*1.005 {
		marginUsd = snap.AvailableUsdc * 0.995
		notionalUsd = marginUsd * math.Max(1, in.Leverage)
		sizeBase = notionalUsd / refPrice
	}

	canLiveExec := hasLiveAuth && snap.Found && snap.Source == "MAINNET_CORE" && snap.AccountIndex > 0 &&
		((kind == "PERP" && (snap.AvailableUsdc >= marginUsd || in.ReduceOnly)) ||
			(kind == "SPOT" && ((side == "BUY" && snap.TotalAssetValue >= notionalUsd) || (side == "SELL" && e.spotAssetBalance(snap, spot.BaseSymbol) >= sizeBase*0.99))))

	if canLiveExec {
		rec, err := e.executeLiveLighterOrder(ctx, in, snap, l1Priv, kind, symbol, side, orderType, isAsk, sizeBase, refPrice, checkPrice, notionalUsd, minQuote, minBase, maxLev, sizeDec, priceDec)
		if err == nil {
			if orderType == "MARKET" || in.ReduceOnly {
				e.waitForCoreOrderSettlement(ctx, in.Address, snap, rec)
			} else {
				e.lighter.InvalidateCoreAccountCache(in.Address)
			}
			e.hub.PublishTopic("wallet:"+strings.ToLower(in.Address), "CORE_ORDER", rec)
			if port, pErr := e.GetCorePortfolio(ctx, in.Address); pErr == nil && port != nil {
				e.hub.PublishTopic("wallet:"+strings.ToLower(in.Address), "PORTFOLIO_UPDATE", port)
			}
			return rec, nil
		}
		// Surface live error clearly if user actually holds real L2 funds
		return nil, fmt.Errorf("Lighter Core live order failed: %w", err)
	}

	if !e.cfg.AllowPaperTrading {
		if !hasLiveAuth {
			return nil, errors.New("click Enable Trading in the header to authorize Lighter Core execution (or trade in @LightFun_Bot)")
		}
		if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
			return nil, errors.New("Lighter Mainnet account not funded yet — deposit USDC via Bridge -> Deposit")
		}
		if kind == "PERP" && !in.ReduceOnly && snap.AvailableUsdc < marginUsd {
			return nil, fmt.Errorf("insufficient Lighter Core USDC margin (available $%.2f, need $%.2f) — deposit USDC via Bridge -> Deposit", snap.AvailableUsdc, marginUsd)
		}
		if kind == "SPOT" && side == "BUY" && snap.TotalAssetValue < notionalUsd {
			return nil, fmt.Errorf("insufficient Lighter Core USDC (available $%.2f, need $%.2f) — deposit USDC via Bridge -> Deposit", snap.TotalAssetValue, notionalUsd)
		}
		if kind == "SPOT" && side == "SELL" {
			avail := e.spotAssetBalance(snap, spot.BaseSymbol)
			return nil, fmt.Errorf("insufficient %s spot balance on Lighter Core (available %.4f)", spot.BaseSymbol, avail)
		}
		return nil, errors.New("Lighter Core order requirements not met — check your on-chain balance")
	}

	// Optional paper trading mode (explicitly enabled via ALLOW_PAPER_TRADING=true)
	return e.executeUnifiedSimCoreOrder(in.Address, in.MarketID, kind, symbol, side, orderType, sizeBase, refPrice, notionalUsd, marginUsd, in.Leverage, in.ReduceOnly)
}

func (e *Engine) spotAssetBalance(snap CoreAccountSnapshot, baseSymbol string) float64 {
	for _, a := range snap.SpotAssets {
		if strings.EqualFold(a.Symbol, baseSymbol) {
			return a.Balance
		}
	}
	return 0
}

func isLighterNonceError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "nonce") || strings.Contains(low, "21104")
}

func (e *Engine) acquireCoreNonce(txClient *lighterclient.TxClient, accountIndex int64, apiKeyIndex uint8) int64 {
	if txClient == nil || accountIndex <= 0 {
		return -1
	}
	key := fmt.Sprintf("%d:%d", accountIndex, apiKeyIndex)
	e.coreExecMu.Lock()
	if st, ok := e.coreNonces[key]; ok && time.Since(st.updatedAt) < 90*time.Second && st.nextNonce >= 0 {
		n := st.nextNonce
		e.coreExecMu.Unlock()
		return n
	}
	e.coreExecMu.Unlock()

	if n, err := txClient.HTTP().GetNextNonce(accountIndex, apiKeyIndex); err == nil && n >= 0 {
		e.coreExecMu.Lock()
		e.coreNonces[key] = coreNonceState{nextNonce: n, updatedAt: time.Now()}
		e.coreExecMu.Unlock()
		return n
	}
	return -1
}

func (e *Engine) advanceCoreNonce(accountIndex int64, apiKeyIndex uint8, usedNonce int64) {
	if accountIndex <= 0 || usedNonce < 0 {
		return
	}
	key := fmt.Sprintf("%d:%d", accountIndex, apiKeyIndex)
	e.coreExecMu.Lock()
	e.coreNonces[key] = coreNonceState{nextNonce: usedNonce + 1, updatedAt: time.Now()}
	e.coreExecMu.Unlock()
}

func (e *Engine) invalidateCoreNonce(accountIndex int64, apiKeyIndex uint8) {
	if accountIndex <= 0 {
		return
	}
	key := fmt.Sprintf("%d:%d", accountIndex, apiKeyIndex)
	e.coreExecMu.Lock()
	delete(e.coreNonces, key)
	e.coreExecMu.Unlock()
}

func (e *Engine) isCoreLeverageCached(accountIndex int64, marketID int, imf uint16, mMode uint8) bool {
	if accountIndex <= 0 {
		return false
	}
	key := fmt.Sprintf("%d:%d", accountIndex, marketID)
	e.coreExecMu.Lock()
	st, ok := e.appliedLevs[key]
	e.coreExecMu.Unlock()
	return ok && time.Since(st.updatedAt) < 10*time.Minute && st.imf == imf && st.marginMode == mMode
}

func (e *Engine) rememberCoreLeverage(accountIndex int64, marketID int, imf uint16, mMode uint8) {
	if accountIndex <= 0 {
		return
	}
	key := fmt.Sprintf("%d:%d", accountIndex, marketID)
	e.coreExecMu.Lock()
	e.appliedLevs[key] = coreAppliedLevState{imf: imf, marginMode: mMode, updatedAt: time.Now()}
	e.coreExecMu.Unlock()
}

func (e *Engine) executeLiveLighterOrder(
	ctx context.Context,
	in CoreOrderInput,
	snap CoreAccountSnapshot,
	l1Priv string,
	kind, symbol, side, orderType string,
	isAsk uint8,
	sizeBase, refPrice, checkPrice, notionalUsd, minQuote, minBase, maxLev float64,
	sizeDec, priceDec int,
) (*CoreOrderRecord, error) {
	var txClient *lighterclient.TxClient
	var apiKey *storedLighterKey
	var err error
	if l1Priv != "" {
		txClient, apiKey, err = e.buildTxClient(ctx, in.Address, l1Priv, snap.AccountIndex)
	} else {
		txClient, apiKey, err = e.buildWebTxClient(ctx, in.Address, snap.AccountIndex)
	}
	if err != nil {
		return nil, err
	}

	// Ensure real-time account WS stream is watching this wallet so fills arrive immediately
	if e.lighter != nil && e.lighter.stream != nil && snap.AccountIndex > 0 {
		e.lighter.RegisterAccountAddress(in.Address, snap.AccountIndex)
	}

	// Auto-route USDC between Perps (0) and Spot (1) if trading Spot BUY using Perps collateral.
	// Managed Telegram wallets auto-sign L2Transfer; non-custodial web users move funds via Bridge -> Perps <-> Spot.
	if kind == "SPOT" && side == "BUY" {
		spotUsdc := e.spotAssetBalance(snap, "USDC")
		if spotUsdc < notionalUsd && snap.AvailableUsdc >= (notionalUsd-spotUsdc) {
			if l1Priv != "" {
				need := math.Ceil((notionalUsd-spotUsdc)*100) / 100
				_, _ = e.TransferCoreRouteForUser(ctx, in.CallerTelegramID, in.Address, "PERPS", "SPOT", need)
			} else if snap.AccountTradingMode != 1 {
				return nil, fmt.Errorf("insufficient Spot USDC ($%.2f available, need $%.2f) — move USDC from Perps to Spot in Bridge", spotUsdc, notionalUsd)
			}
		}
	}

	// 0ms cached nonce (fetches GetNextNonce only on cold cache or after nonce mismatch)
	var curNonce int64 = -1
	var keyIdx uint8
	if apiKey != nil {
		keyIdx = apiKey.APIKeyIndex
		curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
	}

	// Set leverage on-chain for Perps before opening, skipping redundant tx if already set identically
	if kind == "PERP" && !in.ReduceOnly && in.Leverage >= 1 {
		minMarketIMF := uint16(math.Max(200, math.Round(10000.0/math.Max(1, maxLev))))
		imf := uint16(math.Round(10000.0 / in.Leverage))
		if imf < minMarketIMF {
			imf = minMarketIMF
		}
		if imf > 10000 {
			imf = 10000
		}
		var mMode uint8 = txtypes.CrossMargin
		if strings.EqualFold(strings.TrimSpace(in.MarginMode), "ISOLATED") {
			mMode = txtypes.IsolatedMargin
		}

		alreadyMatches := e.isCoreLeverageCached(snap.AccountIndex, in.MarketID, imf, mMode)
		if !alreadyMatches {
			for _, pos := range snap.Positions {
				if pos.MarketID == in.MarketID && pos.InitialMarginFrac > 0 {
					curIMF := math.Round(pos.InitialMarginFrac * 100.0) // e.g. 20.00% -> 2000 bps
					if math.Abs(curIMF-float64(imf)) <= 15 && pos.MarginMode == int(mMode) {
						alreadyMatches = true
						e.rememberCoreLeverage(snap.AccountIndex, in.MarketID, imf, mMode)
					}
					break
				}
			}
		}

		if !alreadyMatches {
			var levOpts *lightertypes.TransactOpts
			if curNonce >= 0 {
				n := curNonce
				levOpts = &lightertypes.TransactOpts{Nonce: &n}
			}
			if levTx, lErr := txClient.GetUpdateLeverageTransaction(&lightertypes.UpdateLeverageTxReq{
				MarketIndex:           int64(in.MarketID),
				InitialMarginFraction: imf,
				MarginMode:            mMode,
			}, levOpts); lErr == nil {
				if _, sendErr := e.lighter.SendSignedTx(ctx, levTx); sendErr == nil {
					e.rememberCoreLeverage(snap.AccountIndex, in.MarketID, imf, mMode)
					if curNonce >= 0 {
						e.advanceCoreNonce(snap.AccountIndex, keyIdx, curNonce)
						curNonce++
					}
				} else if isLighterNonceError(sendErr) {
					e.invalidateCoreNonce(snap.AccountIndex, keyIdx)
					curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
					if curNonce >= 0 {
						n := curNonce
						if levTx2, lErr2 := txClient.GetUpdateLeverageTransaction(&lightertypes.UpdateLeverageTxReq{
							MarketIndex:           int64(in.MarketID),
							InitialMarginFraction: imf,
							MarginMode:            mMode,
						}, &lightertypes.TransactOpts{Nonce: &n}); lErr2 == nil {
							if _, sendErr2 := e.lighter.SendSignedTx(ctx, levTx2); sendErr2 == nil {
								e.rememberCoreLeverage(snap.AccountIndex, in.MarketID, imf, mMode)
								e.advanceCoreNonce(snap.AccountIndex, keyIdx, curNonce)
								curNonce++
							}
						}
					}
				}
			}
		}
	}

	scale := math.Pow10(sizeDec)
	scaledBase := computeSafeScaledBase(
		sizeBase, refPrice, checkPrice, minQuote, minBase, in.Leverage, snap.AvailableUsdc, kind, in.ReduceOnly, sizeDec,
	)
	if scaledBase <= 0 {
		return nil, errors.New("order size below market minimum precision")
	}
	sizeBase = float64(scaledBase) / scale
	notionalUsd = sizeBase * refPrice

	execPrice := refPrice
	var oType uint8 = txtypes.MarketOrder
	var tif uint8 = txtypes.ImmediateOrCancel
	var expiry int64 = 0
	if orderType == "LIMIT" {
		oType = txtypes.LimitOrder
		tif = txtypes.GoodTillTime
		expiry = time.Now().Add(28 * 24 * time.Hour).UnixMilli()
	} else {
		// Protective slippage band for IOC market orders (2.5% default; tightened cleanly near 100% balance on 1x)
		slipBps := in.MaxSlippageBps
		if slipBps <= 0 && in.CallerTelegramID > 0 {
			if u, uErr := e.GetTgUser(in.CallerTelegramID); uErr == nil && u != nil {
				slipBps = u.ScopeSettings("core").SlippageBps
			}
		}
		if slipBps <= 0 {
			slipBps = 250
		}
		if kind == "PERP" && !in.ReduceOnly && snap.AvailableUsdc > 0 {
			marginNeeded := notionalUsd / math.Max(1, in.Leverage)
			if marginNeeded > snap.AvailableUsdc*0.92 && slipBps > 80 {
				slipBps = 80
			}
		}
		execPrice = computeCoreIOCLimitPrice(refPrice, isAsk, slipBps, priceDec)
	}

	scaledPrice := uint32(math.Round(execPrice * math.Pow10(priceDec)))
	if scaledPrice == 0 {
		scaledPrice = 1
	}
	var reduceOnly uint8
	if in.ReduceOnly {
		reduceOnly = 1
	}

	orderReq := &lightertypes.CreateOrderTxReq{
		MarketIndex:      int64(in.MarketID),
		ClientOrderIndex: time.Now().UnixMicro() & ((1 << 48) - 1),
		BaseAmount:       scaledBase,
		Price:            scaledPrice,
		IsAsk:            isAsk,
		Type:             oType,
		TimeInForce:      tif,
		ReduceOnly:       reduceOnly,
		OrderExpiry:      expiry,
	}
	signAndSendOrder := func(nonceVal int64, allowPartner bool) (string, error) {
		var opts *lightertypes.TransactOpts
		if allowPartner {
			opts = buildZeroFeePartnerOpts(e.cfg.LighterIntegratorAccountIndex, snap.AccountIndex)
		}
		if nonceVal >= 0 {
			n := nonceVal
			if opts == nil {
				opts = &lightertypes.TransactOpts{Nonce: &n}
			} else {
				opts.Nonce = &n
			}
		}
		orderTx, sErr := txClient.GetCreateOrderTransaction(orderReq, opts)
		if sErr != nil {
			return "", fmt.Errorf("sign order: %w", sErr)
		}
		return e.lighter.SendSignedTx(ctx, orderTx)
	}

	curNonce, _ = e.ensureZeroFeeIntegratorApproved(ctx, in.Address, txClient, keyIdx, curNonce, false)

	txHash, err := signAndSendOrder(curNonce, true)
	if err != nil && isLighterNonceError(err) {
		e.invalidateCoreNonce(snap.AccountIndex, keyIdx)
		curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
		orderReq.ClientOrderIndex = time.Now().UnixMicro() & ((1 << 48) - 1)
		txHash, err = signAndSendOrder(curNonce, true)
	}
	if err != nil && isPartnerAttributionError(err) {
		log.Printf("partner attribution rejected on order (acct=%d integrator=%d): %v", snap.AccountIndex, e.cfg.LighterIntegratorAccountIndex, err)
		var ok bool
		curNonce, ok = e.ensureZeroFeeIntegratorApproved(ctx, in.Address, txClient, keyIdx, curNonce, true)
		if ok {
			orderReq.ClientOrderIndex = time.Now().UnixMicro() & ((1 << 48) - 1)
			txHash, err = signAndSendOrder(curNonce, true)
		}
		if err != nil && isPartnerAttributionError(err) {
			log.Printf("partner attribution fallback without integrator (acct=%d integrator=%d): %v", snap.AccountIndex, e.cfg.LighterIntegratorAccountIndex, err)
			orderReq.ClientOrderIndex = time.Now().UnixMicro() & ((1 << 48) - 1)
			txHash, err = signAndSendOrder(curNonce, false)
		}
	}
	if err != nil {
		if isLighterNonceError(err) {
			e.invalidateCoreNonce(snap.AccountIndex, keyIdx)
		}
		return nil, err
	}
	if curNonce >= 0 {
		e.advanceCoreNonce(snap.AccountIndex, keyIdx, curNonce)
	}

	rec := &CoreOrderRecord{
		ID:            uid("cord"),
		Address:       toEIP55Address(in.Address),
		MarketID:      in.MarketID,
		Symbol:        symbol,
		MarketKind:    kind,
		Side:          side,
		OrderType:     orderType,
		SizeBase:      sizeBase,
		Price:         refPrice,
		NotionalUsd:   notionalUsd,
		Leverage:      in.Leverage,
		ExecutionMode: "LIVE_LIGHTER_CORE",
		Status:        "SUBMITTED",
		TxHash:        txHash,
		CreatedAt:     time.Now().UnixMilli(),
	}
	e.saveCoreOrder(rec)
	return rec, nil
}

// waitForCoreOrderSettlement awaits Lighter L2 fill commitment via live account_all WS push
// (typically ~120-250ms) with a fast REST fallback so the response returns confirmed positions & balance.
func (e *Engine) waitForCoreOrderSettlement(ctx context.Context, address string, before CoreAccountSnapshot, rec *CoreOrderRecord) {
	if rec == nil || e.lighter == nil {
		return
	}
	beforeSize := 0.0
	for _, p := range before.Positions {
		if p.MarketID == rec.MarketID {
			beforeSize = p.SizeBase
			break
		}
	}
	beforeSpot := 0.0
	if rec.MarketKind == "SPOT" {
		baseSym := strings.SplitN(rec.Symbol, "/", 2)[0]
		beforeSpot = e.spotAssetBalance(before, baseSym)
	}

	isSettled := func(cur CoreAccountSnapshot) bool {
		if !cur.Found {
			return false
		}
		if rec.MarketKind == "SPOT" {
			baseSym := strings.SplitN(rec.Symbol, "/", 2)[0]
			if math.Abs(e.spotAssetBalance(cur, baseSym)-beforeSpot) > 1e-6 {
				return true
			}
		} else {
			curSize := 0.0
			for _, p := range cur.Positions {
				if p.MarketID == rec.MarketID {
					curSize = p.SizeBase
					break
				}
			}
			if math.Abs(curSize-beforeSize) > 1e-6 {
				return true
			}
		}
		if math.Abs(cur.AvailableUsdc-before.AvailableUsdc) > 0.01 {
			return true
		}
		return false
	}

	var sigCh <-chan struct{}
	var cancelSig func()
	if e.lighter.stream != nil && before.AccountIndex > 0 {
		releaseWatch := e.lighter.stream.WatchAccount(address, before.AccountIndex)
		defer releaseWatch()
		sigCh, cancelSig = e.lighter.stream.SubscribeAccountSignal(before.AccountIndex)
		defer cancelSig()
	}

	deadline := time.NewTimer(1400 * time.Millisecond)
	defer deadline.Stop()
	poll := time.NewTicker(120 * time.Millisecond)
	defer poll.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sigCh:
			if cur, ok := e.lighter.GetCachedCoreAccount(address); ok && isSettled(cur) {
				// Return immediately without blocking on an extra REST call (user_stats WS updates avail within ~20ms)
				e.markCoreOrderFilled(rec)
				return
			}
		case <-poll.C:
			cur := e.lighter.FetchCoreAccountFresh(ctx, address)
			if isSettled(cur) {
				e.markCoreOrderFilled(rec)
				return
			}
		case <-deadline.C:
			cur := e.lighter.FetchCoreAccountFresh(ctx, address)
			if isSettled(cur) {
				e.markCoreOrderFilled(rec)
			}
			return
		}
	}
}

func (e *Engine) markCoreOrderFilled(rec *CoreOrderRecord) {
	if rec == nil || rec.Status == "FILLED" {
		return
	}
	rec.Status = "FILLED"
	if e.db != nil && rec.ID != "" {
		_, _ = e.db.Exec(`UPDATE core_orders SET status='FILLED' WHERE id=?`, rec.ID)
	}
}

// HandleWSAccountUpdate is invoked by LighterStream whenever Lighter pushes a real-time
// account_all or user_stats frame; updates order statuses and pushes PORTFOLIO_UPDATE via SSE.
func (e *Engine) HandleWSAccountUpdate(address string, accountIndex int64, fills []wsAccountFill) {
	if e == nil || !evmAddrRe.MatchString(address) {
		return
	}
	for _, f := range fills {
		if f.TxHash != "" && e.db != nil {
			if f.Price > 0 && f.SizeBase > 0 {
				notional := f.UsdAmount
				if notional <= 0 {
					notional = f.Price * f.SizeBase
				}
				_, _ = e.db.Exec(`UPDATE core_orders SET status='FILLED', price=?, size_base=?, notional_usd=? WHERE tx_hash=? AND status!='FILLED'`,
					f.Price, f.SizeBase, notional, f.TxHash)
			} else {
				_, _ = e.db.Exec(`UPDATE core_orders SET status='FILLED' WHERE tx_hash=? AND status!='FILLED'`, f.TxHash)
			}
		}
	}
	snap, ok := e.lighter.GetCachedCoreAccount(address)
	if !ok || !snap.Found {
		return
	}
	port, err := e.buildCorePortfolioFromSnap(address, snap, e.lighter.GetCachedEvmBalance(address))
	if err != nil || port == nil {
		return
	}
	e.hub.PublishTopic("wallet:"+strings.ToLower(address), "PORTFOLIO_UPDATE", port)
}

func (e *Engine) executeUnifiedSimCoreOrder(
	address string,
	marketID int,
	kind, symbol, side, orderType string,
	sizeBase, execPrice, notionalUsd, marginUsd, leverage float64,
	reduceOnly bool,
) (*CoreOrderRecord, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	now := time.Now().UnixMilli()
	low := strings.ToLower(address)

	tx, err := e.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	coreBal, evmBal, err := e.getLedgerBalancesTx(tx, address, now)
	if err != nil {
		return nil, err
	}

	var posSide string
	var posSize, posEntry, posMargin, posLev float64
	hasPos := false
	err = tx.QueryRow(`SELECT side, size_base, entry_price, margin_usd, leverage FROM core_positions WHERE address=? AND market_id=? AND market_kind=?`,
		low, marketID, kind).Scan(&posSide, &posSize, &posEntry, &posMargin, &posLev)
	if err == nil && posSize > 1e-10 {
		hasPos = true
	}

	if kind == "SPOT" {
		if side == "BUY" {
			if notionalUsd > coreBal+1e-6 {
				return nil, fmt.Errorf("insufficient Lighter Core USDC (have $%.2f, need $%.2f) — deposit or bridge from EVM", coreBal, notionalUsd)
			}
			coreBal = math.Max(0, coreBal-notionalUsd)
			if hasPos {
				totalBase := posSize + sizeBase
				posEntry = (posSize*posEntry + sizeBase*execPrice) / totalBase
				posSize = totalBase
				posMargin += notionalUsd
			} else {
				posSide = "SPOT"
				posSize = sizeBase
				posEntry = execPrice
				posMargin = notionalUsd
				posLev = 1
			}
		} else {
			if !hasPos || sizeBase > posSize*1.001 {
				return nil, fmt.Errorf("insufficient %s spot balance (have %.4f)", symbol, posSize)
			}
			sellSz := math.Min(sizeBase, posSize)
			proceeds := sellSz * execPrice
			coreBal += proceeds
			frac := sellSz / posSize
			posSize = math.Max(0, posSize-sellSz)
			posMargin = math.Max(0, posMargin*(1-frac))
			sizeBase = sellSz
			notionalUsd = proceeds
		}
	} else {
		// PERP execution
		if reduceOnly {
			if !hasPos {
				return nil, errors.New("no open perp position to close")
			}
			closeSz := math.Min(sizeBase, posSize)
			frac := closeSz / posSize
			releasedMargin := posMargin * frac
			move := (execPrice - posEntry) / math.Max(1e-12, posEntry)
			if posSide == "SHORT" {
				move = -move
			}
			pnl := (closeSz * posEntry) * move
			credit := math.Max(0, releasedMargin+pnl)
			coreBal += credit
			posSize = math.Max(0, posSize-closeSz)
			posMargin = math.Max(0, posMargin-releasedMargin)
			sizeBase = closeSz
			notionalUsd = closeSz * execPrice
		} else if hasPos && posSide != side {
			// Opposite side reduces or flips existing position
			closeSz := math.Min(sizeBase, posSize)
			frac := closeSz / posSize
			releasedMargin := posMargin * frac
			move := (execPrice - posEntry) / math.Max(1e-12, posEntry)
			if posSide == "SHORT" {
				move = -move
			}
			pnl := (closeSz * posEntry) * move
			coreBal += math.Max(0, releasedMargin+pnl)
			remOpen := sizeBase - closeSz
			posSize = math.Max(0, posSize-closeSz)
			posMargin = math.Max(0, posMargin-releasedMargin)
			if remOpen > 1e-10 {
				needMargin := (remOpen * execPrice) / math.Max(1, leverage)
				if needMargin > coreBal+1e-6 {
					return nil, fmt.Errorf("insufficient Lighter Core USDC margin (have $%.2f, need $%.2f)", coreBal, needMargin)
				}
				coreBal = math.Max(0, coreBal-needMargin)
				posSide = side
				posSize = remOpen
				posEntry = execPrice
				posMargin = needMargin
				posLev = leverage
			}
		} else {
			// Open or add to same-direction perp position
			if marginUsd > coreBal+1e-6 {
				return nil, fmt.Errorf("insufficient Lighter Core USDC margin (have $%.2f, need $%.2f) — deposit or bridge from EVM", coreBal, marginUsd)
			}
			coreBal = math.Max(0, coreBal-marginUsd)
			if hasPos {
				totalBase := posSize + sizeBase
				posEntry = (posSize*posEntry + sizeBase*execPrice) / totalBase
				posSize = totalBase
				posMargin += marginUsd
				posLev = (posSize * posEntry) / math.Max(1e-9, posMargin)
			} else {
				posSide = side
				posSize = sizeBase
				posEntry = execPrice
				posMargin = marginUsd
				posLev = leverage
			}
		}
	}

	if _, err := tx.Exec(`UPDATE wallet_balances SET core_usdc=?, evm_usdc=?, updated_at=? WHERE address=?`,
		coreBal, evmBal, now, low); err != nil {
		return nil, err
	}

	if posSize <= 1e-10 {
		_, _ = tx.Exec(`DELETE FROM core_positions WHERE address=? AND market_id=? AND market_kind=?`, low, marketID, kind)
	} else {
		_, err = tx.Exec(`
			INSERT INTO core_positions (address, market_id, symbol, market_kind, side, size_base, entry_price, margin_usd, leverage, execution_mode, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'UNIFIED_SIM', ?)
			ON CONFLICT(address, market_id, market_kind) DO UPDATE SET
				side=excluded.side, size_base=excluded.size_base, entry_price=excluded.entry_price,
				margin_usd=excluded.margin_usd, leverage=excluded.leverage, updated_at=excluded.updated_at
		`, low, marketID, symbol, kind, posSide, posSize, posEntry, posMargin, posLev, now)
		if err != nil {
			return nil, err
		}
	}

	rec := &CoreOrderRecord{
		ID:            uid("cord"),
		Address:       toEIP55Address(address),
		MarketID:      marketID,
		Symbol:        symbol,
		MarketKind:    kind,
		Side:          side,
		OrderType:     orderType,
		SizeBase:      sizeBase,
		Price:         execPrice,
		NotionalUsd:   notionalUsd,
		Leverage:      leverage,
		ExecutionMode: "UNIFIED_SIM",
		Status:        "FILLED",
		TxHash:        DeriveTxHash(fmt.Sprintf("core:%s:%d:%s:%.6f", low, marketID, side, sizeBase)),
		CreatedAt:     now,
	}
	_, err = tx.Exec(`
		INSERT INTO core_orders (id, address, market_id, symbol, market_kind, side, order_type, size_base, price, notional_usd, leverage, execution_mode, status, tx_hash, error_msg, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)
	`, rec.ID, rec.Address, rec.MarketID, rec.Symbol, rec.MarketKind, rec.Side, rec.OrderType,
		rec.SizeBase, rec.Price, rec.NotionalUsd, rec.Leverage, rec.ExecutionMode, rec.Status, rec.TxHash, rec.CreatedAt)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	e.hub.PublishTopic("wallet:"+low, "CORE_ORDER", rec)
	e.hub.PublishTopic("wallet:"+low, "WALLET_UPDATE", map[string]any{
		"address":  rec.Address,
		"coreUsdc": coreBal,
		"evmUsdc":  evmBal,
	})
	return rec, nil
}

// UpdateCoreLeverageForCaller applies leverage and Cross/Isolated margin mode on Lighter Core when authorized.
func (e *Engine) UpdateCoreLeverageForCaller(
	ctx context.Context,
	callerTgID int64,
	verifiedWebAddr, address string,
	marketID int,
	leverage float64,
	marginMode string,
) (txHash string, appliedOnChain bool, err error) {
	if !evmAddrRe.MatchString(address) {
		return "", false, errors.New("valid 0x address required")
	}
	perp := e.lighter.FindPerpByID(marketID)
	if perp == nil {
		return "", false, errors.New("perp market not found")
	}
	if leverage < 1 {
		leverage = 1
	}
	if perp.MaxLeverage > 0 && leverage > float64(perp.MaxLeverage) {
		leverage = float64(perp.MaxLeverage)
	}

	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, address)
	hasManaged := keyErr == nil && l1Priv != ""
	hasWeb := !hasManaged && verifiedWebAddr != "" && strings.EqualFold(verifiedWebAddr, address) && e.hasRegisteredWebSessionKey(address)
	if !hasManaged && !hasWeb {
		return "", false, nil
	}

	snap := e.lighter.FetchCoreAccount(ctx, address)
	if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
		return "", false, nil
	}

	var txClient *lighterclient.TxClient
	var apiKey *storedLighterKey
	if hasManaged {
		txClient, apiKey, err = e.buildTxClient(ctx, address, l1Priv, snap.AccountIndex)
	} else {
		txClient, apiKey, err = e.buildWebTxClient(ctx, address, snap.AccountIndex)
	}
	if err != nil {
		return "", false, err
	}

	minMarketIMF := uint16(200)
	if perp.MaxLeverage > 0 {
		minMarketIMF = uint16(math.Max(200, math.Round(10000.0/float64(perp.MaxLeverage))))
	}
	imf := uint16(math.Round(10000.0 / leverage))
	if imf < minMarketIMF {
		imf = minMarketIMF
	}
	if imf > 10000 {
		imf = 10000
	}
	var mMode uint8 = txtypes.CrossMargin
	if strings.EqualFold(strings.TrimSpace(marginMode), "ISOLATED") {
		mMode = txtypes.IsolatedMargin
	}
	var keyIdx uint8
	var curNonce int64 = -1
	if apiKey != nil {
		keyIdx = apiKey.APIKeyIndex
		curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
	}
	var levOpts *lightertypes.TransactOpts
	if curNonce >= 0 {
		n := curNonce
		levOpts = &lightertypes.TransactOpts{Nonce: &n}
	}
	levTx, err := txClient.GetUpdateLeverageTransaction(&lightertypes.UpdateLeverageTxReq{
		MarketIndex:           int64(marketID),
		InitialMarginFraction: imf,
		MarginMode:            mMode,
	}, levOpts)
	if err != nil {
		return "", false, fmt.Errorf("sign leverage update: %w", err)
	}
	txHash, err = e.lighter.SendSignedTx(ctx, levTx)
	if err != nil && isLighterNonceError(err) {
		e.invalidateCoreNonce(snap.AccountIndex, keyIdx)
		curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
		if curNonce >= 0 {
			n := curNonce
			if levTx2, lErr2 := txClient.GetUpdateLeverageTransaction(&lightertypes.UpdateLeverageTxReq{
				MarketIndex:           int64(marketID),
				InitialMarginFraction: imf,
				MarginMode:            mMode,
			}, &lightertypes.TransactOpts{Nonce: &n}); lErr2 == nil {
				txHash, err = e.lighter.SendSignedTx(ctx, levTx2)
			}
		}
	}
	if err != nil {
		return "", false, err
	}
	if curNonce >= 0 {
		e.advanceCoreNonce(snap.AccountIndex, keyIdx, curNonce)
	}
	e.rememberCoreLeverage(snap.AccountIndex, marketID, imf, mMode)
	e.lighter.InvalidateCoreAccountCache(address)
	return txHash, true, nil
}

// SetCoreTpSlForCaller places native on-chain Lighter Core Take Profit and/or Stop Loss reduce-only trigger orders
// (using atomic OCO grouped orders when both TP & SL are specified).
func (e *Engine) SetCoreTpSlForCaller(
	ctx context.Context,
	callerTgID int64,
	verifiedWebAddr, address string,
	marketID int,
	tpPrice, slPrice float64,
) ([]CoreTpSlOrder, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
	}
	if tpPrice <= 0 && slPrice <= 0 {
		return nil, errors.New("enter at least a Take Profit or Stop Loss price")
	}
	perp := e.lighter.FindPerpByID(marketID)
	if perp == nil {
		return nil, errors.New("perp market not found")
	}

	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, address)
	hasManaged := keyErr == nil && l1Priv != ""
	hasWeb := !hasManaged && verifiedWebAddr != "" && strings.EqualFold(verifiedWebAddr, address) && e.hasRegisteredWebSessionKey(address)
	if !hasManaged && !hasWeb {
		return nil, errors.New("enable trading first to set TP / SL")
	}

	snap := e.lighter.FetchCoreAccount(ctx, address)
	if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
		return nil, errors.New("Lighter Core account not funded yet")
	}

	var pos *CoreOnChainPosition
	for i := range snap.Positions {
		if snap.Positions[i].MarketID == marketID && snap.Positions[i].SizeBase > 1e-10 {
			pos = &snap.Positions[i]
			break
		}
	}
	if pos == nil {
		return nil, fmt.Errorf("no open %s position to attach TP / SL", perp.Symbol)
	}

	refPrice := perp.MarkPrice
	if refPrice <= 0 {
		refPrice = perp.LastTradePrice
	}
	if refPrice <= 0 {
		refPrice = pos.AvgEntryPrice
	}

	var closeIsAsk uint8 = 1 // LONG closes by selling (ask)
	if pos.Side == "SHORT" {
		closeIsAsk = 0 // SHORT closes by buying (bid)
	}
	if pos.Side == "LONG" {
		if tpPrice > 0 && tpPrice <= refPrice {
			return nil, fmt.Errorf("Take Profit ($%.4f) must be above current price ($%.4f) for LONG", tpPrice, refPrice)
		}
		if slPrice > 0 && slPrice >= refPrice {
			return nil, fmt.Errorf("Stop Loss ($%.4f) must be below current price ($%.4f) for LONG", slPrice, refPrice)
		}
	} else {
		if tpPrice > 0 && tpPrice >= refPrice {
			return nil, fmt.Errorf("Take Profit ($%.4f) must be below current price ($%.4f) for SHORT", tpPrice, refPrice)
		}
		if slPrice > 0 && slPrice <= refPrice {
			return nil, fmt.Errorf("Stop Loss ($%.4f) must be above current price ($%.4f) for SHORT", slPrice, refPrice)
		}
	}

	var txClient *lighterclient.TxClient
	var apiKey *storedLighterKey
	var err error
	if hasManaged {
		txClient, apiKey, err = e.buildTxClient(ctx, address, l1Priv, snap.AccountIndex)
	} else {
		txClient, apiKey, err = e.buildWebTxClient(ctx, address, snap.AccountIndex)
	}
	if err != nil {
		return nil, err
	}

	var keyIdx uint8
	var curNonce int64 = -1
	if apiKey != nil {
		keyIdx = apiKey.APIKeyIndex
		curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
	}

	// Replace any existing active TP/SL order(s) of the same kind on this market cleanly on-chain
	existing := e.ListActiveCoreTpSl(address, marketID)
	for _, old := range existing {
		shouldReplace := (old.OrderKind == "TP" && tpPrice > 0) || (old.OrderKind == "SL" && slPrice > 0)
		if !shouldReplace {
			continue
		}
		if old.ClientOrderIndex > 0 {
			var cOpts *lightertypes.TransactOpts
			if curNonce >= 0 {
				n := curNonce
				cOpts = &lightertypes.TransactOpts{Nonce: &n}
			}
			if cTx, cErr := txClient.GetCancelOrderTransaction(&lightertypes.CancelOrderTxReq{
				MarketIndex: int64(marketID),
				Index:       old.ClientOrderIndex,
			}, cOpts); cErr == nil {
				if _, sErr := e.lighter.SendSignedTx(ctx, cTx); sErr == nil && curNonce >= 0 {
					e.advanceCoreNonce(snap.AccountIndex, keyIdx, curNonce)
					curNonce++
				} else if isLighterNonceError(sErr) {
					e.invalidateCoreNonce(snap.AccountIndex, keyIdx)
					curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
				}
			}
		}
		_, _ = e.db.Exec(`UPDATE core_tp_sl_orders SET status='CANCELLED' WHERE id=?`, old.ID)
	}

	priceDec := perp.PriceDecimals
	priceScale := math.Pow10(priceDec)
	expiry := time.Now().Add(28 * 24 * time.Hour).UnixMilli()
	baseClientIdx := (time.Now().UnixMicro() & ((1 << 46) - 1)) + 1

	buildTriggerOrder := func(kind string, trigPx float64, cIdx int64) *lightertypes.CreateOrderTxReq {
		oType := uint8(txtypes.TakeProfitOrder)
		if kind == "SL" {
			oType = uint8(txtypes.StopLossOrder)
		}
		scaledTrig := uint32(math.Round(trigPx * priceScale))
		if scaledTrig == 0 {
			scaledTrig = 1
		}
		execPx := computeCoreIOCLimitPrice(trigPx, closeIsAsk, 500, priceDec)
		scaledExec := uint32(math.Round(execPx * priceScale))
		if scaledExec == 0 {
			scaledExec = 1
		}
		return &lightertypes.CreateOrderTxReq{
			MarketIndex:      int64(marketID),
			ClientOrderIndex: cIdx,
			BaseAmount:       0, // Position-tied reduce-only: closes 100% of open position
			Price:            scaledExec,
			IsAsk:            closeIsAsk,
			Type:             oType,
			TimeInForce:      txtypes.ImmediateOrCancel,
			ReduceOnly:       1,
			TriggerPrice:     scaledTrig,
			OrderExpiry:      expiry,
		}
	}

	var created []CoreTpSlOrder
	nowMs := time.Now().UnixMilli()
	addr55 := toEIP55Address(address)

	if tpPrice > 0 && slPrice > 0 {
		tpIdx := baseClientIdx
		slIdx := baseClientIdx + 1
		grpReq := &lightertypes.CreateGroupedOrdersTxReq{
			GroupingType: txtypes.GroupingType_OneCancelsTheOther,
			Orders: []*lightertypes.CreateOrderTxReq{
				buildTriggerOrder("TP", tpPrice, tpIdx),
				buildTriggerOrder("SL", slPrice, slIdx),
			},
		}
		sendGrp := func(nonceVal int64) (string, error) {
			var opts *lightertypes.TransactOpts
			if nonceVal >= 0 {
				n := nonceVal
				opts = &lightertypes.TransactOpts{Nonce: &n}
			}
			txInfo, sErr := txClient.GetCreateGroupedOrdersTransaction(grpReq, opts)
			if sErr != nil {
				return "", fmt.Errorf("sign TP/SL OCO: %w", sErr)
			}
			return e.lighter.SendSignedTx(ctx, txInfo)
		}
		txHash, sErr := sendGrp(curNonce)
		if sErr != nil && isLighterNonceError(sErr) {
			e.invalidateCoreNonce(snap.AccountIndex, keyIdx)
			curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
			txHash, sErr = sendGrp(curNonce)
		}
		if sErr != nil {
			return nil, fmt.Errorf("Lighter TP/SL failed: %w", sErr)
		}
		if curNonce >= 0 {
			e.advanceCoreNonce(snap.AccountIndex, keyIdx, curNonce)
		}
		created = append(created,
			CoreTpSlOrder{
				ID: uid("tpsl"), Address: addr55, MarketID: marketID, Symbol: perp.Symbol,
				OrderKind: "TP", ClientOrderIndex: tpIdx, TriggerPrice: tpPrice, SizeBase: pos.SizeBase,
				Status: "ACTIVE", TxHash: txHash, CreatedAt: nowMs,
			},
			CoreTpSlOrder{
				ID: uid("tpsl"), Address: addr55, MarketID: marketID, Symbol: perp.Symbol,
				OrderKind: "SL", ClientOrderIndex: slIdx, TriggerPrice: slPrice, SizeBase: pos.SizeBase,
				Status: "ACTIVE", TxHash: txHash, CreatedAt: nowMs,
			},
		)
	} else {
		kind := "TP"
		trigPx := tpPrice
		if slPrice > 0 {
			kind = "SL"
			trigPx = slPrice
		}
		cIdx := baseClientIdx
		ordReq := buildTriggerOrder(kind, trigPx, cIdx)
		sendSingle := func(nonceVal int64) (string, error) {
			var opts *lightertypes.TransactOpts
			if nonceVal >= 0 {
				n := nonceVal
				opts = &lightertypes.TransactOpts{Nonce: &n}
			}
			txInfo, sErr := txClient.GetCreateOrderTransaction(ordReq, opts)
			if sErr != nil {
				return "", fmt.Errorf("sign %s: %w", kind, sErr)
			}
			return e.lighter.SendSignedTx(ctx, txInfo)
		}
		txHash, sErr := sendSingle(curNonce)
		if sErr != nil && isLighterNonceError(sErr) {
			e.invalidateCoreNonce(snap.AccountIndex, keyIdx)
			curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
			txHash, sErr = sendSingle(curNonce)
		}
		if sErr != nil {
			return nil, fmt.Errorf("Lighter %s failed: %w", kind, sErr)
		}
		if curNonce >= 0 {
			e.advanceCoreNonce(snap.AccountIndex, keyIdx, curNonce)
		}
		created = append(created, CoreTpSlOrder{
			ID: uid("tpsl"), Address: addr55, MarketID: marketID, Symbol: perp.Symbol,
			OrderKind: kind, ClientOrderIndex: cIdx, TriggerPrice: trigPx, SizeBase: pos.SizeBase,
			Status: "ACTIVE", TxHash: txHash, CreatedAt: nowMs,
		})
	}

	for _, rec := range created {
		_, _ = e.db.Exec(`
			INSERT INTO core_tp_sl_orders (id, address, market_id, symbol, order_kind, client_order_index, trigger_price, size_base, status, tx_hash, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, rec.ID, rec.Address, rec.MarketID, rec.Symbol, rec.OrderKind, rec.ClientOrderIndex, rec.TriggerPrice, rec.SizeBase, rec.Status, rec.TxHash, rec.CreatedAt)
	}
	if port, pErr := e.GetCorePortfolio(ctx, address); pErr == nil && port != nil {
		e.hub.PublishTopic("wallet:"+strings.ToLower(address), "PORTFOLIO_UPDATE", port)
	}
	return created, nil
}

// CancelCoreTpSlForCaller cancels an active on-chain Lighter TP or SL trigger order by its stored ID.
func (e *Engine) CancelCoreTpSlForCaller(
	ctx context.Context,
	callerTgID int64,
	verifiedWebAddr, address, orderID string,
) error {
	if !evmAddrRe.MatchString(address) || strings.TrimSpace(orderID) == "" {
		return errors.New("valid address and orderId required")
	}
	var marketID int
	var clientIdx int64
	err := e.db.QueryRow(`
		SELECT market_id, client_order_index
		FROM core_tp_sl_orders
		WHERE id=? AND LOWER(address)=LOWER(?) AND status='ACTIVE'
	`, orderID, address).Scan(&marketID, &clientIdx)
	if err != nil {
		return errors.New("active TP/SL order not found")
	}

	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, address)
	hasManaged := keyErr == nil && l1Priv != ""
	hasWeb := !hasManaged && verifiedWebAddr != "" && strings.EqualFold(verifiedWebAddr, address) && e.hasRegisteredWebSessionKey(address)
	if !hasManaged && !hasWeb {
		return errors.New("enable trading first to cancel TP / SL")
	}

	snap := e.lighter.FetchCoreAccount(ctx, address)
	if snap.Found && snap.Source == "MAINNET_CORE" && snap.AccountIndex > 0 && clientIdx > 0 {
		var txClient *lighterclient.TxClient
		var apiKey *storedLighterKey
		if hasManaged {
			txClient, apiKey, err = e.buildTxClient(ctx, address, l1Priv, snap.AccountIndex)
		} else {
			txClient, apiKey, err = e.buildWebTxClient(ctx, address, snap.AccountIndex)
		}
		if err == nil && txClient != nil {
			var keyIdx uint8
			var curNonce int64 = -1
			if apiKey != nil {
				keyIdx = apiKey.APIKeyIndex
				curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
			}
			sendCancel := func(nonceVal int64) error {
				var opts *lightertypes.TransactOpts
				if nonceVal >= 0 {
					n := nonceVal
					opts = &lightertypes.TransactOpts{Nonce: &n}
				}
				cTx, cErr := txClient.GetCancelOrderTransaction(&lightertypes.CancelOrderTxReq{
					MarketIndex: int64(marketID),
					Index:       clientIdx,
				}, opts)
				if cErr != nil {
					return cErr
				}
				_, sErr := e.lighter.SendSignedTx(ctx, cTx)
				return sErr
			}
			cErr := sendCancel(curNonce)
			if cErr != nil && isLighterNonceError(cErr) {
				e.invalidateCoreNonce(snap.AccountIndex, keyIdx)
				curNonce = e.acquireCoreNonce(txClient, snap.AccountIndex, keyIdx)
				cErr = sendCancel(curNonce)
			}
			if cErr == nil && curNonce >= 0 {
				e.advanceCoreNonce(snap.AccountIndex, keyIdx, curNonce)
			}
		}
	}

	_, _ = e.db.Exec(`UPDATE core_tp_sl_orders SET status='CANCELLED' WHERE id=?`, orderID)
	if port, pErr := e.GetCorePortfolio(ctx, address); pErr == nil && port != nil {
		e.hub.PublishTopic("wallet:"+strings.ToLower(address), "PORTFOLIO_UPDATE", port)
	}
	return nil
}

func (e *Engine) ListActiveCoreTpSl(address string, marketID int) []CoreTpSlOrder {
	if e.db == nil {
		return []CoreTpSlOrder{}
	}
	var rows *sql.Rows
	var err error
	if marketID >= 0 {
		rows, err = e.db.Query(`
			SELECT id, address, market_id, symbol, order_kind, client_order_index, trigger_price, size_base, status, tx_hash, created_at
			FROM core_tp_sl_orders
			WHERE LOWER(address)=LOWER(?) AND market_id=? AND status='ACTIVE'
			ORDER BY created_at DESC
		`, address, marketID)
	} else {
		rows, err = e.db.Query(`
			SELECT id, address, market_id, symbol, order_kind, client_order_index, trigger_price, size_base, status, tx_hash, created_at
			FROM core_tp_sl_orders
			WHERE LOWER(address)=LOWER(?) AND status='ACTIVE'
			ORDER BY created_at DESC
		`, address)
	}
	if err != nil {
		return []CoreTpSlOrder{}
	}
	defer rows.Close()
	out := make([]CoreTpSlOrder, 0, 8)
	for rows.Next() {
		var r CoreTpSlOrder
		if rows.Scan(&r.ID, &r.Address, &r.MarketID, &r.Symbol, &r.OrderKind, &r.ClientOrderIndex, &r.TriggerPrice, &r.SizeBase, &r.Status, &r.TxHash, &r.CreatedAt) == nil {
			out = append(out, r)
		}
	}
	return out
}

// UpdateCoreAccountModeForCaller switches Lighter Core account mode between Unified (1) and Standard (0).
func (e *Engine) UpdateCoreAccountModeForCaller(
	ctx context.Context,
	callerTgID int64,
	verifiedWebAddr, address string,
	mode string,
) (txHash string, tradingMode int, appliedOnChain bool, err error) {
	if !evmAddrRe.MatchString(address) {
		return "", 0, false, errors.New("valid 0x address required")
	}
	var target uint8 = 0
	if strings.EqualFold(strings.TrimSpace(mode), "UNIFIED") {
		target = 1
	}

	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, address)
	hasManaged := keyErr == nil && l1Priv != ""
	hasWeb := !hasManaged && verifiedWebAddr != "" && strings.EqualFold(verifiedWebAddr, address) && e.hasRegisteredWebSessionKey(address)
	if !hasManaged && !hasWeb {
		return "", int(target), false, errors.New("enable trading first to switch account mode")
	}

	snap := e.lighter.FetchCoreAccount(ctx, address)
	if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
		return "", int(target), false, errors.New("Lighter Core account not funded yet")
	}

	var txClient *lighterclient.TxClient
	if hasManaged {
		txClient, _, err = e.buildTxClient(ctx, address, l1Priv, snap.AccountIndex)
	} else {
		txClient, _, err = e.buildWebTxClient(ctx, address, snap.AccountIndex)
	}
	if err != nil {
		return "", int(target), false, err
	}

	cfgTx, err := txClient.GetUpdateAccountConfigTransaction(&lightertypes.UpdateAccountConfigTxReq{
		AccountTradingMode: target,
	}, nil)
	if err != nil {
		return "", int(target), false, fmt.Errorf("sign account mode update: %w", err)
	}
	txHash, err = e.lighter.SendSignedTx(ctx, cfgTx)
	if err != nil {
		return "", int(target), false, err
	}
	e.lighter.InvalidateCoreAccountCache(address)
	return txHash, int(target), true, nil
}

// CloseCorePosition closes a percentage (1..100) of an open Perp position or sells a Spot holding.
func (e *Engine) CloseCorePosition(ctx context.Context, address string, marketID int, marketKind string, pct float64) (*CoreOrderRecord, error) {
	return e.CloseCorePositionForUser(ctx, 0, address, marketID, marketKind, pct)
}

func (e *Engine) CloseCorePositionForUser(ctx context.Context, callerTgID int64, address string, marketID int, marketKind string, pct float64) (*CoreOrderRecord, error) {
	return e.CloseCorePositionForCaller(ctx, callerTgID, "", address, marketID, marketKind, pct)
}

func (e *Engine) CloseCorePositionForCaller(ctx context.Context, callerTgID int64, verifiedWebAddr, address string, marketID int, marketKind string, pct float64) (*CoreOrderRecord, error) {
	if pct <= 0 || pct > 100 {
		pct = 100
	}
	port, err := e.GetCorePortfolio(ctx, address)
	if err != nil {
		return nil, err
	}
	slipBps := DefaultSlippageBps
	if callerTgID > 0 {
		if u, uErr := e.GetTgUser(callerTgID); uErr == nil && u != nil {
			slipBps = u.ScopeSettings("core").SlippageBps
		}
	}
	kind := strings.ToUpper(strings.TrimSpace(marketKind))
	if kind == "SPOT" {
		for _, h := range port.SpotHoldings {
			if h.MarketID == marketID && h.SizeBase > 1e-10 {
				return e.PlaceCoreOrder(ctx, CoreOrderInput{
					Address:            address,
					MarketID:           marketID,
					MarketKind:         "SPOT",
					Side:               "SELL",
					OrderType:          "MARKET",
					SizeBase:           h.SizeBase * (pct / 100.0),
					MaxSlippageBps:     slipBps,
					CallerTelegramID:   callerTgID,
					VerifiedWebAddress: verifiedWebAddr,
				})
			}
		}
		return nil, errors.New("spot position not found")
	}
	for _, p := range port.PerpPositions {
		if p.MarketID == marketID && p.SizeBase > 1e-10 {
			closeSide := "SHORT"
			if p.Side == "SHORT" {
				closeSide = "LONG"
			}
			return e.PlaceCoreOrder(ctx, CoreOrderInput{
				Address:            address,
				MarketID:           marketID,
				MarketKind:         "PERP",
				Side:               closeSide,
				OrderType:          "MARKET",
				SizeBase:           p.SizeBase * (pct / 100.0),
				Leverage:           p.Leverage,
				ReduceOnly:         true,
				MaxSlippageBps:     slipBps,
				CallerTelegramID:   callerTgID,
				VerifiedWebAddress: verifiedWebAddr,
			})
		}
	}
	return nil, errors.New("perp position not found")
}

// GetCorePortfolio returns live on-chain Lighter Core Perps/Spot positions, real balances, and recent orders.
func (e *Engine) GetCorePortfolio(ctx context.Context, address string) (*CorePortfolio, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
	}
	var snap CoreAccountSnapshot
	var evmChain EvmOnChainBalance
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		snap = e.lighter.FetchCoreAccount(ctx, address)
	}()
	go func() {
		defer wg.Done()
		evmChain = e.lighter.FetchEvmOnChainBalances(ctx, address)
	}()
	wg.Wait()
	return e.buildCorePortfolioFromSnap(address, snap, evmChain)
}

func (e *Engine) buildCorePortfolioFromSnap(address string, snap CoreAccountSnapshot, evmChain EvmOnChainBalance) (*CorePortfolio, error) {
	coreBal := e.usableCoreUsdc(snap)
	evmBal := evmChain.WUsdc
	if e.cfg.AllowPaperTrading {
		cLed, eLed, err := e.GetLedgerBalances(address)
		if err != nil {
			return nil, err
		}
		if cLed > 0 || coreBal <= 0 {
			coreBal = cLed
		}
		if eLed > 0 || evmBal <= 0 {
			evmBal = eLed
		}
	}
	low := strings.ToLower(address)

	perps := make([]CorePositionView, 0, 8)
	spots := make([]CorePositionView, 0, 8)
	var totalUnrealized, totalMargin, totalSpotUsd float64

	// 1. Live on-chain Perp positions from Lighter Core
	for _, op := range snap.Positions {
		mark := op.AvgEntryPrice
		if m := e.lighter.FindPerpByID(op.MarketID); m != nil && m.MarkPrice > 0 {
			mark = m.MarkPrice
		}
		margin := op.AllocatedMargin
		if margin <= 0 && op.Leverage > 0 {
			margin = op.PositionValueUsd / op.Leverage
		}
		pnlPct := 0.0
		if margin > 1e-6 {
			pnlPct = (op.UnrealizedPnlUsd / margin) * 100
		}
		perps = append(perps, CorePositionView{
			MarketID:         op.MarketID,
			Symbol:           op.Symbol,
			MarketKind:       "PERP",
			Side:             op.Side,
			SizeBase:         op.SizeBase,
			EntryPrice:       op.AvgEntryPrice,
			MarkPrice:        mark,
			NotionalUsd:      op.PositionValueUsd,
			MarginUsd:        margin,
			Leverage:         op.Leverage,
			LiquidationPrice: op.LiquidationPrice,
			UnrealizedPnlUsd: op.UnrealizedPnlUsd,
			RealizedPnlUsd:   op.RealizedPnlUsd,
			UnrealizedPnlPct: pnlPct,
			ExecutionMode:    "LIVE_LIGHTER_CORE",
			UpdatedAt:        time.Now().UnixMilli(),
		})
		totalUnrealized += op.UnrealizedPnlUsd
		totalMargin += margin
	}

	// 2. Live on-chain Spot assets (non-USDC)
	for _, a := range snap.SpotAssets {
		if strings.EqualFold(a.Symbol, "USDC") || a.Balance <= 1e-8 {
			continue
		}
		if sm := e.lighter.FindSpotByBase(a.Symbol); sm != nil {
			val := a.Balance * sm.LastTradePrice
			spots = append(spots, CorePositionView{
				MarketID:      sm.MarketID,
				Symbol:        sm.Symbol,
				MarketKind:    "SPOT",
				Side:          "SPOT",
				SizeBase:      a.Balance,
				EntryPrice:    sm.LastTradePrice,
				MarkPrice:     sm.LastTradePrice,
				NotionalUsd:   val,
				MarginUsd:     val,
				Leverage:      1,
				ExecutionMode: "LIVE_LIGHTER_CORE",
				UpdatedAt:     time.Now().UnixMilli(),
			})
			totalSpotUsd += val
		}
	}

	// 3. Optional paper-mode positions & spot holdings from SQLite (only when AllowPaperTrading is enabled)
	if e.cfg.AllowPaperTrading {
		rows, qErr := e.db.Query(`
			SELECT market_id, symbol, market_kind, side, size_base, entry_price, margin_usd, leverage, execution_mode, updated_at
			FROM core_positions WHERE address=? AND size_base > 1e-10 ORDER BY updated_at DESC
		`, low)
		if qErr == nil {
			for rows.Next() {
				var mid int
				var sym, kind, side, mode string
				var sz, entry, margin, lev float64
				var upd int64
				if rows.Scan(&mid, &sym, &kind, &side, &sz, &entry, &margin, &lev, &mode, &upd) != nil {
					continue
				}
				mark := entry
				if kind == "PERP" {
					if m := e.lighter.FindPerpByID(mid); m != nil && m.MarkPrice > 0 {
						mark = m.MarkPrice
					}
					notional := sz * mark
					move := (mark - entry) / math.Max(1e-12, entry)
					if side == "SHORT" {
						move = -move
					}
					pnl := (sz * entry) * move
					pnlPct := 0.0
					if margin > 1e-6 {
						pnlPct = (pnl / margin) * 100
					}
					liqMove := 0.9 / math.Max(1, lev)
					liq := entry * math.Max(0, 1-liqMove)
					if side == "SHORT" {
						liq = entry * (1 + liqMove)
					}
					perps = append(perps, CorePositionView{
						MarketID:         mid,
						Symbol:           sym,
						MarketKind:       "PERP",
						Side:             side,
						SizeBase:         sz,
						EntryPrice:       entry,
						MarkPrice:        mark,
						NotionalUsd:      notional,
						MarginUsd:        margin,
						Leverage:         lev,
						LiquidationPrice: liq,
						UnrealizedPnlUsd: pnl,
						UnrealizedPnlPct: pnlPct,
						ExecutionMode:    mode,
						UpdatedAt:        upd,
					})
					totalUnrealized += pnl
					totalMargin += margin
				} else {
					if sm := e.lighter.FindSpotByID(mid); sm != nil && sm.LastTradePrice > 0 {
						mark = sm.LastTradePrice
					}
					val := sz * mark
					pnl := val - margin
					pnlPct := 0.0
					if margin > 1e-6 {
						pnlPct = (pnl / margin) * 100
					}
					spots = append(spots, CorePositionView{
						MarketID:         mid,
						Symbol:           sym,
						MarketKind:       "SPOT",
						Side:             "SPOT",
						SizeBase:         sz,
						EntryPrice:       entry,
						MarkPrice:        mark,
						NotionalUsd:      val,
						MarginUsd:        margin,
						Leverage:         1,
						UnrealizedPnlUsd: pnl,
						UnrealizedPnlPct: pnlPct,
						ExecutionMode:    mode,
						UpdatedAt:        upd,
					})
					totalUnrealized += pnl
					totalSpotUsd += val
				}
			}
			_ = rows.Close()
		}
	}

	orders := e.ListCoreOrders(address, 25)
	tpSlAll := e.ListActiveCoreTpSl(address, -1)
	activeTpSl := make([]CoreTpSlOrder, 0, len(tpSlAll))
	if len(tpSlAll) > 0 {
		openPerpMarkets := make(map[int]bool, len(perps))
		for _, p := range perps {
			openPerpMarkets[p.MarketID] = true
		}
		for _, o := range tpSlAll {
			if snap.Found && !openPerpMarkets[o.MarketID] {
				// Position has closed on-chain -> auto-retire attached TP/SL order rows
				_, _ = e.db.Exec(`UPDATE core_tp_sl_orders SET status='FILLED' WHERE id=?`, o.ID)
				continue
			}
			activeTpSl = append(activeTpSl, o)
		}
	}
	return &CorePortfolio{
		Address:         toEIP55Address(address),
		CoreTradingUsdc: coreBal,
		EvmTradingUsdc:  evmBal,
		OnChain:         snap,
		PerpPositions:   perps,
		SpotHoldings:    spots,
		TpSlOrders:      activeTpSl,
		RecentOrders:    orders,
		TotalUnrealized: totalUnrealized,
		TotalMarginUsd:  totalMargin,
		TotalSpotUsd:    totalSpotUsd,
		UpdatedAt:       time.Now().UnixMilli(),
	}, nil
}

func (e *Engine) saveCoreOrder(rec *CoreOrderRecord) {
	_, _ = e.db.Exec(`
		INSERT INTO core_orders (id, address, market_id, symbol, market_kind, side, order_type, size_base, price, notional_usd, leverage, execution_mode, status, tx_hash, error_msg, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.ID, rec.Address, rec.MarketID, rec.Symbol, rec.MarketKind, rec.Side, rec.OrderType,
		rec.SizeBase, rec.Price, rec.NotionalUsd, rec.Leverage, rec.ExecutionMode, rec.Status, rec.TxHash, rec.ErrorMsg, rec.CreatedAt)
}

func (e *Engine) ListCoreOrders(address string, limit int) []CoreOrderRecord {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := e.db.Query(`
		SELECT id, address, market_id, symbol, market_kind, side, order_type, size_base, price, notional_usd, leverage, execution_mode, status, tx_hash, error_msg, created_at
		FROM core_orders WHERE LOWER(address)=LOWER(?) ORDER BY created_at DESC LIMIT ?
	`, address, limit)
	if err != nil {
		return []CoreOrderRecord{}
	}
	defer rows.Close()
	out := make([]CoreOrderRecord, 0, limit)
	for rows.Next() {
		var r CoreOrderRecord
		if rows.Scan(&r.ID, &r.Address, &r.MarketID, &r.Symbol, &r.MarketKind, &r.Side, &r.OrderType,
			&r.SizeBase, &r.Price, &r.NotionalUsd, &r.Leverage, &r.ExecutionMode, &r.Status, &r.TxHash, &r.ErrorMsg, &r.CreatedAt) == nil {
			out = append(out, r)
		}
	}
	return out
}

// GetCorePositionForMarketFast returns the active Perp or Spot position straight from the hot
// Lighter Core account cache without blocking on EVM Devnet RPC or SQLite order/TP-SL queries.
func (e *Engine) GetCorePositionForMarketFast(ctx context.Context, address string, marketID int, kind string) *CorePositionView {
	if !evmAddrRe.MatchString(address) {
		return nil
	}
	snap := e.lighter.FetchCoreAccount(ctx, address)
	isSpot := strings.EqualFold(kind, "SPOT")
	if !isSpot {
		for _, op := range snap.Positions {
			if op.MarketID != marketID || op.SizeBase <= 1e-10 {
				continue
			}
			mark := op.AvgEntryPrice
			if m := e.lighter.FindPerpByID(op.MarketID); m != nil && m.MarkPrice > 0 {
				mark = m.MarkPrice
			}
			margin := op.AllocatedMargin
			if margin <= 0 && op.Leverage > 0 {
				margin = op.PositionValueUsd / op.Leverage
			}
			pnlPct := 0.0
			if margin > 1e-6 {
				pnlPct = (op.UnrealizedPnlUsd / margin) * 100
			}
			return &CorePositionView{
				MarketID:         op.MarketID,
				Symbol:           op.Symbol,
				MarketKind:       "PERP",
				Side:             op.Side,
				SizeBase:         op.SizeBase,
				EntryPrice:       op.AvgEntryPrice,
				MarkPrice:        mark,
				NotionalUsd:      op.PositionValueUsd,
				MarginUsd:        margin,
				Leverage:         op.Leverage,
				LiquidationPrice: op.LiquidationPrice,
				UnrealizedPnlUsd: op.UnrealizedPnlUsd,
				RealizedPnlUsd:   op.RealizedPnlUsd,
				UnrealizedPnlPct: pnlPct,
				ExecutionMode:    "LIVE_LIGHTER_CORE",
				UpdatedAt:        time.Now().UnixMilli(),
			}
		}
	} else {
		for _, a := range snap.SpotAssets {
			if strings.EqualFold(a.Symbol, "USDC") || a.Balance <= 1e-8 {
				continue
			}
			sm := e.lighter.FindSpotByBase(a.Symbol)
			if sm == nil || sm.MarketID != marketID {
				continue
			}
			val := a.Balance * sm.LastTradePrice
			return &CorePositionView{
				MarketID:      sm.MarketID,
				Symbol:        sm.Symbol,
				MarketKind:    "SPOT",
				Side:          "SPOT",
				SizeBase:      a.Balance,
				EntryPrice:    sm.LastTradePrice,
				MarkPrice:     sm.LastTradePrice,
				NotionalUsd:   val,
				MarginUsd:     val,
				Leverage:      1,
				ExecutionMode: "LIVE_LIGHTER_CORE",
				UpdatedAt:     time.Now().UnixMilli(),
			}
		}
	}
	if e.cfg.AllowPaperTrading {
		return e.GetCorePositionForMarket(ctx, address, marketID, kind)
	}
	return nil
}

// GetCorePositionForMarket returns the active Perp or Spot position for a single market if any.
func (e *Engine) GetCorePositionForMarket(ctx context.Context, address string, marketID int, kind string) *CorePositionView {
	port, err := e.GetCorePortfolio(ctx, address)
	if err != nil || port == nil {
		return nil
	}
	list := port.PerpPositions
	if strings.EqualFold(kind, "SPOT") {
		list = port.SpotHoldings
	}
	for i := range list {
		if list[i].MarketID == marketID {
			cp := list[i]
			return &cp
		}
	}
	return nil
}

var _ = sql.ErrNoRows
