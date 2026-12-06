package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	lighterclient "github.com/elliottech/lighter-go/client"
	lightertypes "github.com/elliottech/lighter-go/types"
	"github.com/elliottech/lighter-go/types/txtypes"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

const (
	LighterEthereumL1Bridge = "0x3B4D794a66304F130a4Db8F2551B0070dfCf5ca7"
	LighterEvmInteropMgr    = "0x6600000000000000000000000000000000000001"
)

type DepositNetwork struct {
	Name        string `json:"name"`
	ChainID     string `json:"chainId"`
	Explorer    string `json:"explorer"`
	DepositType string `json:"depositType"` // INTENT | L1_BRIDGE | EVM_INTEROP
	TokenSymbol string `json:"tokenSymbol"`
	MinUsdc     float64 `json:"minUsdc"`
	Note        string `json:"note"`
}

type DepositIntentResult struct {
	ChainID       string  `json:"chainId"`
	NetworkName   string  `json:"networkName"`
	FromAddress   string  `json:"fromAddress"`
	IntentAddress string  `json:"intentAddress"`
	DepositType   string  `json:"depositType"` // INTENT | L1_BRIDGE
	TokenSymbol   string  `json:"tokenSymbol"`
	AmountUsdc    float64 `json:"amountUsdc"`
	Explorer      string  `json:"explorer"`
	Note          string  `json:"note"`
}

type CoreRouteTransferResult struct {
	ID            string  `json:"id"`
	Address       string  `json:"address"`
	FromRoute     string  `json:"fromRoute"` // PERPS | SPOT
	ToRoute       string  `json:"toRoute"`   // PERPS | SPOT
	AmountUsdc    float64 `json:"amountUsdc"`
	FeeUsdc       float64 `json:"feeUsdc"`
	ExecutionMode string  `json:"executionMode"` // LIVE_LIGHTER_CORE | UNIFIED_SIM
	TxHash        string  `json:"txHash"`
	CreatedAt     int64   `json:"createdAt"`
}

var (
	depositNetMu    sync.RWMutex
	depositNetCache []DepositNetwork
	depositNetAt    time.Time
)

func normalizeDepositNetworkName(chainID, name string) string {
	switch strings.TrimSpace(chainID) {
	case "42161":
		return "Arbitrum"
	case "43114":
		return "Avalanche"
	case "1":
		return "Ethereum"
	}
	trimmed := strings.TrimSpace(name)
	low := strings.ToLower(trimmed)
	switch {
	case strings.HasPrefix(low, "arbitrum"):
		return "Arbitrum"
	case strings.HasPrefix(low, "avalanche"):
		return "Avalanche"
	case strings.HasPrefix(low, "ethereum"):
		return "Ethereum"
	default:
		return trimmed
	}
}

// GetDepositNetworks fetches Lighter's free cross-chain deposit networks (Arbitrum, Base, HyperEVM, Avalanche, Arc)
// and appends direct Ethereum L1 Bridge.
func (c *LighterClient) GetDepositNetworks(ctx context.Context) []DepositNetwork {
	depositNetMu.RLock()
	if len(depositNetCache) > 0 && time.Since(depositNetAt) < 10*time.Minute {
		out := append([]DepositNetwork(nil), depositNetCache...)
		depositNetMu.RUnlock()
		return out
	}
	depositNetMu.RUnlock()

	var raw struct {
		Networks []struct {
			Name     string `json:"name"`
			ChainID  string `json:"chain_id"`
			Explorer string `json:"explorer"`
		} `json:"networks"`
	}

	nets := make([]DepositNetwork, 0, 8)
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.getJSON(tctx, c.cfg.LighterAPIBase+"/api/v1/deposit/networks", &raw); err == nil {
		for _, n := range raw.Networks {
			if n.ChainID == "" || n.Name == "" {
				continue
			}
			cleanName := normalizeDepositNetworkName(n.ChainID, n.Name)
			nets = append(nets, DepositNetwork{
				Name:        cleanName,
				ChainID:     n.ChainID,
				Explorer:    n.Explorer,
				DepositType: "INTENT",
				TokenSymbol: "USDC",
				MinUsdc:     5,
				Note:        "Send native USDC on " + cleanName + " to the generated deposit address — credits Lighter Core automatically",
			})
		}
	}
	if len(nets) == 0 {
		nets = []DepositNetwork{
			{Name: "Arbitrum", ChainID: "42161", Explorer: "https://arbiscan.io/", DepositType: "INTENT", TokenSymbol: "USDC", MinUsdc: 5, Note: "Send native USDC on Arbitrum to the intent address"},
			{Name: "Base", ChainID: "8453", Explorer: "https://basescan.org/", DepositType: "INTENT", TokenSymbol: "USDC", MinUsdc: 5, Note: "Send native USDC on Base to the intent address"},
			{Name: "HyperEVM", ChainID: "999", Explorer: "https://hyperevmscan.io/", DepositType: "INTENT", TokenSymbol: "USDC", MinUsdc: 5, Note: "Send USDC on HyperEVM to the intent address"},
			{Name: "Avalanche", ChainID: "43114", Explorer: "https://snowtrace.io/", DepositType: "INTENT", TokenSymbol: "USDC", MinUsdc: 5, Note: "Send USDC on Avalanche to the intent address"},
		}
	}

	// Append Direct Ethereum Bridge
	nets = append(nets, DepositNetwork{
		Name:        "Ethereum",
		ChainID:     "1",
		Explorer:    "https://etherscan.io/",
		DepositType: "L1_BRIDGE",
		TokenSymbol: "USDC",
		MinUsdc:     5,
		Note:        "Direct deposit via official Lighter zkLighter Bridge contract on Ethereum",
	})

	depositNetMu.Lock()
	depositNetCache = nets
	depositNetAt = time.Now()
	depositNetMu.Unlock()
	return append([]DepositNetwork(nil), nets...)
}

// CreateDepositIntent calls Lighter's free /api/v1/createIntentAddress to generate a real cross-chain USDC deposit address.
func (c *LighterClient) CreateDepositIntent(ctx context.Context, chainID, fromAddr string, amountUsdc float64) (*DepositIntentResult, error) {
	if !evmAddrRe.MatchString(fromAddr) {
		return nil, errors.New("valid 0x wallet address required")
	}
	chainID = strings.TrimSpace(chainID)
	if chainID == "" {
		chainID = "42161"
	}
	if amountUsdc < 5 {
		amountUsdc = 10
	}

	nets := c.GetDepositNetworks(ctx)
	netInfo := DepositNetwork{Name: "Chain " + chainID, ChainID: chainID, TokenSymbol: "USDC", DepositType: "INTENT"}
	for _, n := range nets {
		if n.ChainID == chainID {
			netInfo = n
			break
		}
	}

	// Ethereum L1 direct bridge contract
	if chainID == "1" {
		return &DepositIntentResult{
			ChainID:       "1",
			NetworkName:   netInfo.Name,
			FromAddress:   toEIP55Address(fromAddr),
			IntentAddress: LighterEthereumL1Bridge,
			DepositType:   "L1_BRIDGE",
			TokenSymbol:   "USDC",
			AmountUsdc:    amountUsdc,
			Explorer:      "https://etherscan.io/address/" + LighterEthereumL1Bridge,
			Note:          "Deposit ERC-20 USDC via Lighter Ethereum L1 Bridge contract from your wallet " + shortAddress(fromAddr),
		}, nil
	}

	amountMicro := int64(math.Round(amountUsdc * 1e6))
	form := url.Values{}
	form.Set("chain_id", chainID)
	form.Set("from_addr", toEIP55Address(fromAddr))
	form.Set("amount", strconv.FormatInt(amountMicro, 10))
	form.Set("is_external_deposit", "true")

	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodPost, c.cfg.LighterAPIBase+"/api/v1/createIntentAddress", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("createIntentAddress request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))

	var out struct {
		Code          int    `json:"code"`
		Message       string `json:"message"`
		IntentAddress string `json:"intent_address"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("invalid deposit intent response: %w", err)
	}
	if resp.StatusCode != http.StatusOK || (out.Code != 0 && out.Code != 200) || out.IntentAddress == "" {
		msg := out.Message
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return nil, fmt.Errorf("deposit intent rejected: %s", msg)
	}

	return &DepositIntentResult{
		ChainID:       chainID,
		NetworkName:   netInfo.Name,
		FromAddress:   toEIP55Address(fromAddr),
		IntentAddress: out.IntentAddress,
		DepositType:   "INTENT",
		TokenSymbol:   "USDC",
		AmountUsdc:    amountUsdc,
		Explorer:      netInfo.Explorer,
		Note:          fmt.Sprintf("Send USDC on %s to this address — Lighter routes funds directly to your L2 account (%s)", netInfo.Name, shortAddress(fromAddr)),
	}, nil
}

// LighterBridgeRecord mirrors an item from Lighter's GET /api/v1/bridges?l1_address=... response.
type LighterBridgeRecord struct {
	ID                int64  `json:"id"`
	Source            string `json:"source"`
	SourceChainID     string `json:"source_chain_id"`
	Amount            string `json:"amount"`
	IntentAddress     string `json:"intent_address"`
	Status            string `json:"status"`
	Description       string `json:"description"`
	CreatedAt         int64  `json:"created_at"`
	UpdatedAt         int64  `json:"updated_at"`
	IsExternalDeposit bool   `json:"is_external_deposit"`
}

// GetLighterBridges fetches deposit bridge history for an L1 wallet address from Lighter Core.
func (c *LighterClient) GetLighterBridges(ctx context.Context, l1Address string) ([]LighterBridgeRecord, error) {
	if !evmAddrRe.MatchString(l1Address) || c.cfg.LighterAPIBase == "" {
		return nil, errors.New("valid 0x wallet address required")
	}
	var out struct {
		Code    int                   `json:"code"`
		Message string                `json:"message"`
		Bridges []LighterBridgeRecord `json:"bridges"`
	}
	tctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	endpoint := c.cfg.LighterAPIBase + "/api/v1/bridges?l1_address=" + url.QueryEscape(toEIP55Address(l1Address))
	if err := c.getJSON(tctx, endpoint, &out); err != nil {
		return nil, err
	}
	if out.Code != 0 && out.Code != 200 {
		if out.Message != "" {
			return nil, errors.New(out.Message)
		}
		return nil, fmt.Errorf("bridges api error code %d", out.Code)
	}
	return out.Bridges, nil
}

// TransferCoreRoute moves USDC between Lighter Core Perps (route 0) and Spot (route 1).
func (e *Engine) TransferCoreRoute(ctx context.Context, address, fromRoute, toRoute string, amountUsdc float64) (*CoreRouteTransferResult, error) {
	return e.TransferCoreRouteForUser(ctx, 0, address, fromRoute, toRoute, amountUsdc)
}

func (e *Engine) TransferCoreRouteForUser(ctx context.Context, callerTgID int64, address, fromRoute, toRoute string, amountUsdc float64) (*CoreRouteTransferResult, error) {
	if !evmAddrRe.MatchString(address) {
		return nil, errors.New("valid 0x address required")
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
	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, address)
	if errors.Is(keyErr, ErrVaultLocked) {
		return nil, ErrVaultLocked
	}
	hasManaged := keyErr == nil && l1Priv != ""
	if hasManaged && snap.Found && snap.Source == "MAINNET_CORE" && snap.AccountIndex > 0 && snap.TotalAssetValue >= amountUsdc {
		txClient, _, err := e.buildTxClient(ctx, address, l1Priv, snap.AccountIndex)
		if err != nil {
			return nil, err
		}
		authToken, _ := txClient.GetAuthToken(time.Now().Add(5 * time.Minute))
		var txHash string
		var usedFee float64
		err = e.lighter.ExecuteCoreTransferWithRetry(ctx, snap.AccountIndex, snap.AccountIndex, authToken, func(fee TransferFeeInfo) error {
			usedFee = fee.TransferFeeUSDC
			txInfo, tErr := txClient.GetTransferTransaction(&lightertypes.TransferTxReq{
				ToAccountIndex: snap.AccountIndex,
				AssetIndex:     usdcAssetIndex,
				FromRouteType:  fromCode,
				ToRouteType:    toCode,
				Amount:         int64(math.Round(amountUsdc * 1e6)),
				USDCFee:        fee.RawFee,
			}, nil)
			if tErr != nil {
				return tErr
			}
			l1Sig, sErr := SignL1PersonalMessage(l1Priv, txInfo.GetL1SignatureBody(e.cfg.LighterChainID))
			if sErr != nil {
				return sErr
			}
			txInfo.L1Sig = l1Sig
			h, sendErr := e.lighter.SendSignedTx(ctx, txInfo)
			if sendErr != nil {
				return sendErr
			}
			txHash = h
			return nil
		})
		if err != nil {
			return nil, err
		}
		e.lighter.InvalidateCoreAccountCache(address)
		res := &CoreRouteTransferResult{
			ID:            uid("crt"),
			Address:       toEIP55Address(address),
			FromRoute:     fromRoute,
			ToRoute:       toRoute,
			AmountUsdc:    amountUsdc,
			FeeUsdc:       usedFee,
			ExecutionMode: "LIVE_LIGHTER_CORE",
			TxHash:        txHash,
			CreatedAt:     time.Now().UnixMilli(),
		}
		e.hub.PublishTopic("wallet:"+strings.ToLower(address), "BRIDGE_COMPLETED", res)
		return res, nil
	}

	if !e.cfg.AllowPaperTrading {
		if !hasManaged {
			return nil, errors.New("managed wallet required to sign Lighter Core Perps <-> Spot transfers")
		}
		if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
			return nil, errors.New("Lighter Mainnet account not funded yet — deposit USDC via Bridge -> Deposit")
		}
		return nil, fmt.Errorf("insufficient Lighter Core USDC (available $%.2f, need $%.2f)", snap.TotalAssetValue, amountUsdc)
	}

	// Paper trading route transfer (only when ALLOW_PAPER_TRADING=true)
	coreBal, _, err := e.GetLedgerBalances(address)
	if err != nil {
		return nil, err
	}
	if amountUsdc > coreBal+1e-6 {
		return nil, fmt.Errorf("insufficient Lighter Core USDC (available $%.2f)", coreBal)
	}
	res := &CoreRouteTransferResult{
		ID:            uid("crt"),
		Address:       toEIP55Address(address),
		FromRoute:     fromRoute,
		ToRoute:       toRoute,
		AmountUsdc:    amountUsdc,
		FeeUsdc:       0,
		ExecutionMode: "UNIFIED_SIM",
		TxHash:        DeriveTxHash(fmt.Sprintf("route:%s:%s:%s:%.4f", address, fromRoute, toRoute, amountUsdc)),
		CreatedAt:     time.Now().UnixMilli(),
	}
	e.hub.PublishTopic("wallet:"+strings.ToLower(address), "BRIDGE_COMPLETED", res)
	return res, nil
}

// WithdrawCoreToL1 signs and submits a real L2 Withdraw tx to the wallet's L1 Ethereum address.
func (e *Engine) WithdrawCoreToL1(ctx context.Context, address string, route string, amountUsdc float64) (string, string, error) {
	return e.WithdrawCoreToL1ForUser(ctx, 0, address, route, amountUsdc)
}

func (e *Engine) WithdrawCoreToL1ForUser(ctx context.Context, callerTgID int64, address string, route string, amountUsdc float64) (string, string, error) {
	return e.WithdrawCoreToL1ForCaller(ctx, callerTgID, "", address, route, amountUsdc)
}

func (e *Engine) WithdrawCoreToL1ForCaller(ctx context.Context, callerTgID int64, verifiedWebAddr, address string, route string, amountUsdc float64) (string, string, error) {
	if !evmAddrRe.MatchString(address) {
		return "", "", errors.New("valid 0x address required")
	}
	if amountUsdc <= 0 || math.IsNaN(amountUsdc) || math.IsInf(amountUsdc, 0) {
		return "", "", errors.New("positive amount required")
	}
	var routeCode uint8 = txtypes.AssetRouteType_Perps
	if strings.EqualFold(route, "SPOT") {
		routeCode = txtypes.AssetRouteType_Spot
	}

	snap := e.lighter.FetchCoreAccount(ctx, address)
	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, address)
	if errors.Is(keyErr, ErrVaultLocked) {
		return "", "", ErrVaultLocked
	}
	hasManaged := keyErr == nil && l1Priv != ""
	hasWeb := !hasManaged && verifiedWebAddr != "" && strings.EqualFold(verifiedWebAddr, address) && e.hasRegisteredWebSessionKey(address)
	if !hasManaged && !hasWeb {
		return "", "", errors.New("click Enable Trading in the header to authorize Lighter Core L1 withdrawals")
	}
	if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
		return "", "", errors.New("Lighter Core Mainnet account not found yet — deposit USDC first")
	}
	if snap.TotalAssetValue+0.01 < amountUsdc {
		return "", "", fmt.Errorf("insufficient Lighter Core USDC to withdraw (available $%.2f, requested $%.2f)", snap.TotalAssetValue, amountUsdc)
	}

	var txClient *lighterclient.TxClient
	var err error
	if hasManaged {
		txClient, _, err = e.buildTxClient(ctx, address, l1Priv, snap.AccountIndex)
	} else {
		txClient, _, err = e.buildWebTxClient(ctx, address, snap.AccountIndex)
	}
	if err != nil {
		return "", "", err
	}
	wTx, err := txClient.GetWithdrawTransaction(&lightertypes.WithdrawTxReq{
		AssetIndex: usdcAssetIndex,
		RouteType:  routeCode,
		Amount:     uint64(math.Round(amountUsdc * 1e6)),
	}, nil)
	if err != nil {
		return "", "", fmt.Errorf("sign L1 withdraw: %w", err)
	}
	txHash, err := e.lighter.SendSignedTx(ctx, wTx)
	if err != nil {
		return "", "", err
	}
	e.lighter.InvalidateCoreAccountCache(address)
	return txHash, "LIVE_LIGHTER_CORE", nil
}

// SendCoreUSDCForUser sends USDC on Lighter Core L2 from a managed wallet to any destination 0x address.
func (e *Engine) SendCoreUSDCForUser(ctx context.Context, callerTgID int64, fromAddress, toAddress, route string, amountUsdc float64) (string, string, error) {
	if !evmAddrRe.MatchString(fromAddress) || !evmAddrRe.MatchString(toAddress) {
		return "", "", errors.New("valid 0x sender and recipient addresses required")
	}
	if strings.EqualFold(strings.TrimSpace(fromAddress), strings.TrimSpace(toAddress)) {
		return "", "", errors.New("recipient must be different from sender")
	}
	if amountUsdc <= 0 || math.IsNaN(amountUsdc) || math.IsInf(amountUsdc, 0) {
		return "", "", errors.New("positive amount required")
	}
	var routeCode uint8 = txtypes.AssetRouteType_Perps
	if strings.EqualFold(route, "SPOT") {
		routeCode = txtypes.AssetRouteType_Spot
	}

	fromSnap := e.lighter.FetchCoreAccount(ctx, fromAddress)
	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, fromAddress)
	if errors.Is(keyErr, ErrVaultLocked) {
		return "", "", ErrVaultLocked
	}
	hasManaged := keyErr == nil && l1Priv != ""
	if hasManaged && fromSnap.Found && fromSnap.Source == "MAINNET_CORE" && fromSnap.AccountIndex > 0 && fromSnap.TotalAssetValue >= amountUsdc {
		toSnap := e.lighter.FetchCoreAccount(ctx, toAddress)
		if !toSnap.Found || toSnap.Source != "MAINNET_CORE" || toSnap.AccountIndex <= 0 {
			return "", "", errors.New("recipient address does not have an active Lighter Core account yet")
		}
		txClient, _, err := e.buildTxClient(ctx, fromAddress, l1Priv, fromSnap.AccountIndex)
		if err != nil {
			return "", "", err
		}
		authToken, _ := txClient.GetAuthToken(time.Now().Add(5 * time.Minute))
		var txHash string
		err = e.lighter.ExecuteCoreTransferWithRetry(ctx, fromSnap.AccountIndex, toSnap.AccountIndex, authToken, func(fee TransferFeeInfo) error {
			txInfo, tErr := txClient.GetTransferTransaction(&lightertypes.TransferTxReq{
				ToAccountIndex: toSnap.AccountIndex,
				AssetIndex:     usdcAssetIndex,
				FromRouteType:  routeCode,
				ToRouteType:    routeCode,
				Amount:         int64(math.Round(amountUsdc * 1e6)),
				USDCFee:        fee.RawFee,
			}, nil)
			if tErr != nil {
				return tErr
			}
			l1Sig, sErr := SignL1PersonalMessage(l1Priv, txInfo.GetL1SignatureBody(e.cfg.LighterChainID))
			if sErr != nil {
				return sErr
			}
			txInfo.L1Sig = l1Sig
			h, sendErr := e.lighter.SendSignedTx(ctx, txInfo)
			if sendErr != nil {
				return sendErr
			}
			txHash = h
			return nil
		})
		if err != nil {
			return "", "", err
		}
		e.lighter.InvalidateCoreAccountCache(fromAddress)
		e.lighter.InvalidateCoreAccountCache(toAddress)
		return txHash, "LIVE_LIGHTER_CORE", nil
	}
	if !hasManaged {
		return "", "", errors.New("managed wallet required to send USDC")
	}
	return "", "", errors.New("insufficient live Lighter Core USDC balance to send")
}

// SetCoreUnifiedBalanceForUser switches Lighter Core's native Unified Trading Account (UTA) mode
// on-chain via signed L2 UpdateAccountConfig (0 = Classic/Simple, 1 = Unified).
// Signed strictly with the account's API key — no L1 signature required.
func (e *Engine) SetCoreUnifiedBalanceForUser(ctx context.Context, callerTgID int64, address string, enable bool) (string, string, error) {
	if !evmAddrRe.MatchString(address) {
		return "", "", errors.New("valid 0x address required")
	}
	var targetMode uint8
	if enable {
		targetMode = 1
	}

	snap := e.lighter.FetchCoreAccount(ctx, address)
	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, address)
	if errors.Is(keyErr, ErrVaultLocked) {
		return "", "", ErrVaultLocked
	}
	hasManaged := keyErr == nil && l1Priv != ""
	if hasManaged && snap.Found && snap.Source == "MAINNET_CORE" && snap.AccountIndex > 0 {
		if snap.AccountTradingMode == int(targetMode) {
			return "", "LIVE_LIGHTER_CORE", nil
		}
		txClient, _, err := e.buildTxClient(ctx, address, l1Priv, snap.AccountIndex)
		if err != nil {
			return "", "", err
		}
		txInfo, err := txClient.GetUpdateAccountConfigTransaction(&lightertypes.UpdateAccountConfigTxReq{
			AccountTradingMode: targetMode,
		}, nil)
		if err != nil {
			return "", "", fmt.Errorf("sign UpdateAccountConfig: %w", err)
		}
		txHash, err := e.lighter.SendSignedTx(ctx, txInfo)
		if err != nil {
			return "", "", formatUnifiedBalanceErr(err)
		}
		e.lighter.InvalidateCoreAccountCache(address)
		return txHash, "LIVE_LIGHTER_CORE", nil
	}
	if !hasManaged {
		return "", "", errors.New("Unified Lighter Balance can only be toggled for a bot-managed wallet (not a watch-only linked wallet)")
	}
	if enable {
		return "", "", errors.New("Cannot enable Unified Lighter Balance yet: your Lighter account is not activated until your first USDC deposit. Tap Bridge -> Bridge In to deposit USDC first.")
	}
	return "", "", errors.New("Cannot change Unified Lighter Balance yet: your Lighter account is not activated until your first USDC deposit.")
}

func formatUnifiedBalanceErr(err error) error {
	if err == nil {
		return nil
	}
	raw := strings.TrimSpace(err.Error())
	low := strings.ToLower(raw)
	switch {
	case strings.Contains(low, "open position") || strings.Contains(low, "has position") || strings.Contains(low, "positions"):
		return errors.New("Cannot switch Unified Lighter Balance while you have open Perps positions. Close open positions first.")
	case strings.Contains(low, "open order") || strings.Contains(low, "active order") || strings.Contains(low, "orders"):
		return errors.New("Cannot switch Unified Lighter Balance while you have open orders. Cancel open orders first.")
	case strings.Contains(low, "margin") || strings.Contains(low, "collateral") || strings.Contains(low, "insufficient"):
		return errors.New("Cannot switch Unified Lighter Balance: insufficient free collateral or active margin lock.")
	case strings.Contains(low, "not found") || strings.Contains(low, "account does not exist"):
		return errors.New("Cannot enable Unified Lighter Balance yet: deposit USDC to activate your Lighter account first.")
	default:
		return fmt.Errorf("Lighter rejected Unified Balance switch: %s", raw)
	}
}

// BuildSendToCoreCalldata ABI-encodes EvmInteropManager.sendToCore(address token, uint256 amount, address recipient).
func BuildSendToCoreCalldata(tokenAddr string, amountRaw *big.Int, recipientAddr string) ([]byte, error) {
	if !evmAddrRe.MatchString(tokenAddr) || !evmAddrRe.MatchString(recipientAddr) {
		return nil, errors.New("valid token and recipient 0x addresses required")
	}
	if amountRaw == nil || amountRaw.Sign() <= 0 {
		return nil, errors.New("positive amount required")
	}
	selector := ethcrypto.Keccak256([]byte("sendToCore(address,uint256,address)"))[:4]
	data := make([]byte, 4+32*3)
	copy(data[0:4], selector)
	copy(data[4+12:4+32], common.HexToAddress(tokenAddr).Bytes())
	amtBytes := amountRaw.Bytes()
	if len(amtBytes) > 32 {
		return nil, errors.New("amount overflows uint256")
	}
	copy(data[4+32+(32-len(amtBytes)):4+64], amtBytes)
	copy(data[4+64+12:4+96], common.HexToAddress(recipientAddr).Bytes())
	return data, nil
}

// SendEvmInteropToCore signs and broadcasts an on-chain EvmInteropManager.sendToCore transaction on Lighter EVM Devnet.
func (e *Engine) SendEvmInteropToCore(ctx context.Context, address string, amountUsdc float64) (string, error) {
	return e.SendEvmInteropToCoreForUser(ctx, 0, address, amountUsdc)
}

func (e *Engine) SendEvmInteropToCoreForUser(ctx context.Context, callerTgID int64, address string, amountUsdc float64) (string, error) {
	l1Priv, keyErr := e.lookupManagedL1PrivateKeyForUser(callerTgID, address)
	if errors.Is(keyErr, ErrVaultLocked) {
		return "", ErrVaultLocked
	}
	if keyErr != nil || l1Priv == "" {
		return "", errors.New("verified Telegram managed wallet required for on-chain EVM interop")
	}
	onChain := e.lighter.FetchEvmOnChainBalances(ctx, address)
	if !onChain.Reachable || onChain.Eth < 0.0002 || onChain.WUsdc < amountUsdc {
		return "", errors.New("insufficient on-chain Devnet ETH gas or wUSDC")
	}
	amountRaw := big.NewInt(int64(math.Round(amountUsdc * 1e6)))
	calldata, err := BuildSendToCoreCalldata(e.cfg.WUSDCAddress, amountRaw, address)
	if err != nil {
		return "", err
	}

	nonceHex, ok := e.lighter.rpcCallString(ctx, fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_getTransactionCount","params":["%s","pending"],"id":1}`, address))
	if !ok {
		return "", errors.New("failed to query EVM nonce")
	}
	nonce, err := strconv.ParseUint(strings.TrimPrefix(nonceHex, "0x"), 16, 64)
	if err != nil {
		return "", err
	}
	gasPriceHex, ok := e.lighter.rpcCallString(ctx, `{"jsonrpc":"2.0","method":"eth_gasPrice","params":[],"id":2}`)
	gasPrice := big.NewInt(1_000_000_000)
	if ok {
		if parsed, ok2 := new(big.Int).SetString(strings.TrimPrefix(gasPriceHex, "0x"), 16); ok2 && parsed.Sign() > 0 {
			gasPrice = parsed
		}
	}

	privKey, err := ethcrypto.HexToECDSA(strings.TrimPrefix(l1Priv, "0x"))
	if err != nil {
		return "", err
	}
	to := common.HexToAddress(LighterEvmInteropMgr)
	tx := ethtypes.NewTx(&ethtypes.LegacyTx{
		Nonce:    nonce,
		To:       &to,
		Value:    big.NewInt(0),
		Gas:      160_000,
		GasPrice: gasPrice,
		Data:     calldata,
	})
	signed, err := ethtypes.SignTx(tx, ethtypes.NewEIP155Signer(big.NewInt(int64(e.cfg.EvmChainID))), privKey)
	if err != nil {
		return "", err
	}
	rawBytes, err := signed.MarshalBinary()
	if err != nil {
		return "", err
	}
	rawHex := "0x" + hex.EncodeToString(rawBytes)
	txHash, ok := e.lighter.rpcCallString(ctx, fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_sendRawTransaction","params":["%s"],"id":3}`, rawHex))
	if !ok {
		return "", errors.New("EVM RPC rejected sendToCore transaction")
	}
	e.lighter.InvalidateCoreAccountCache(address)
	return txHash, nil
}

var _ = hexutil.Encode
