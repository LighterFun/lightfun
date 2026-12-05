package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	lightertypes "github.com/elliottech/lighter-go/types"
	"github.com/elliottech/lighter-go/types/txtypes"
)

// SettlementAdapter decouples bonding-curve execution from the underlying settlement rails.
//   - "CORE_DIRECT": live Lighter Core Mainnet L2Transfer into per-token Master+Subaccount vaults.
//   - "PAPER_SIM":   local SQLite ledger simulation for unit tests and dev sandboxes.
//   - "EVM_CONTRACT": drop-in hook for Lighter EVM Mainnet smart contracts on Day 1.
type SettlementAdapter interface {
	Mode() string
	SettleLaunchFunding(ctx context.Context, callerTgID int64, creatorAddr, launchID string, vault *TokenVault, creationFeeUsdc, devBuyUsdc float64) (string, error)
	SettleBuy(ctx context.Context, callerTgID int64, traderAddr, launchID string, vault *TokenVault, grossUsdc float64) (string, error)
	SettleSell(ctx context.Context, traderAddr, launchID string, vault *TokenVault, netUsdc float64) (string, error)
	SettleRewardClaim(ctx context.Context, holderAddr, launchID string, vault *TokenVault, rewardSymbol string, spotMarket *LighterSpotMarket, amountUsdc, amountUnits float64) (string, error)
	RouteTradeFees(ctx context.Context, launchID string, vault *TokenVault, backingOrRewardsUsdc, protocolUsdc float64)
}

// --- Paper Simulation Adapter (ALLOW_PAPER_TRADING=true / tests) ---

type PaperSettlementAdapter struct{}

func (PaperSettlementAdapter) Mode() string { return "PAPER_SIM" }

func (PaperSettlementAdapter) SettleLaunchFunding(_ context.Context, _ int64, creatorAddr, launchID string, _ *TokenVault, creationFeeUsdc, devBuyUsdc float64) (string, error) {
	return DeriveTxHash(fmt.Sprintf("paper-create:%s:%s:%.4f:%.4f", launchID, creatorAddr, creationFeeUsdc, devBuyUsdc)), nil
}

func (PaperSettlementAdapter) SettleBuy(_ context.Context, _ int64, traderAddr, launchID string, _ *TokenVault, grossUsdc float64) (string, error) {
	return DeriveTxHash(fmt.Sprintf("paper-buy:%s:%s:%.6f", launchID, traderAddr, grossUsdc)), nil
}

func (PaperSettlementAdapter) SettleSell(_ context.Context, traderAddr, launchID string, _ *TokenVault, netUsdc float64) (string, error) {
	return DeriveTxHash(fmt.Sprintf("paper-sell:%s:%s:%.6f", launchID, traderAddr, netUsdc)), nil
}

func (PaperSettlementAdapter) SettleRewardClaim(_ context.Context, holderAddr, launchID string, _ *TokenVault, rewardSymbol string, _ *LighterSpotMarket, amountUsdc, _ float64) (string, error) {
	return DeriveTxHash(fmt.Sprintf("paper-claim:%s:%s:%s:%.6f", launchID, holderAddr, rewardSymbol, amountUsdc)), nil
}

func (PaperSettlementAdapter) RouteTradeFees(_ context.Context, _ string, _ *TokenVault, _, _ float64) {
}

// --- Live Lighter Core Direct L2Transfer Adapter ---

type CoreDirectSettlementAdapter struct {
	eng *Engine
}

func (a *CoreDirectSettlementAdapter) Mode() string { return "CORE_DIRECT" }

// SettleLaunchFunding executes a SINGLE L2Transfer of (CreationFee + DevBuy) USDC from the creator
// to the token's dedicated Master vault, then routes CreationFee to Protocol Treasury asynchronously.
func (a *CoreDirectSettlementAdapter) SettleLaunchFunding(
	ctx context.Context,
	callerTgID int64,
	creatorAddr, launchID string,
	vault *TokenVault,
	creationFeeUsdc, devBuyUsdc float64,
) (string, error) {
	if vault == nil || vault.MasterAccountIndex <= 0 {
		return "", errors.New("token Master vault not assigned")
	}
	totalSend := creationFeeUsdc + devBuyUsdc
	if totalSend < 1.0 {
		return "", errors.New("minimum Lighter Core L2 transfer is 1.00 USDC")
	}
	txHash, err := a.transferUserToVaultMaster(ctx, callerTgID, creatorAddr, vault.MasterAccountIndex, totalSend, EncodeLightFunMemo(MemoOpCreate, launchID, uint64(math.Round(devBuyUsdc*100))))
	if err != nil {
		return "", err
	}

	// Sweep creation fee from Master -> Treasury asynchronously (leaves exact DevBuy reserve on Master).
	if creationFeeUsdc >= 1.0 {
		go a.sweepProtocolFee(vault.ID, launchID, creationFeeUsdc)
	}
	return txHash, nil
}

func (a *CoreDirectSettlementAdapter) SettleBuy(
	ctx context.Context,
	callerTgID int64,
	traderAddr, launchID string,
	vault *TokenVault,
	grossUsdc float64,
) (string, error) {
	if vault == nil || vault.MasterAccountIndex <= 0 {
		return "", errors.New("token has no live Lighter Core Master vault")
	}
	if grossUsdc < 1.0 {
		return "", errors.New("minimum Lighter Core BUY is 1.00 USDC")
	}
	return a.transferUserToVaultMaster(ctx, callerTgID, traderAddr, vault.MasterAccountIndex, grossUsdc, EncodeLightFunMemo(MemoOpBuy, launchID, uint64(math.Round(grossUsdc*100))))
}

func (a *CoreDirectSettlementAdapter) SettleSell(
	ctx context.Context,
	traderAddr, launchID string,
	vault *TokenVault,
	netUsdc float64,
) (string, error) {
	if vault == nil || vault.MasterAccountIndex <= 0 {
		return "", errors.New("token has no live Lighter Core Master vault")
	}
	if netUsdc < 1.0 {
		return "", errors.New("minimum Lighter Core SELL payout is 1.00 USDC")
	}
	userSnap := a.eng.lighter.FetchCoreAccount(ctx, traderAddr)
	if !userSnap.Found || userSnap.Source != "MAINNET_CORE" || userSnap.AccountIndex <= 0 {
		return "", errors.New("recipient Lighter Core account not found on Mainnet")
	}

	// Verify Master vault has sufficient live USDC before executing payout.
	masterSnap := a.eng.lighter.FetchCoreAccountByIndex(ctx, vault.MasterAccountIndex)
	if masterSnap.Found && math.Max(masterSnap.AvailableUsdc, masterSnap.TotalAssetValue)+0.05 < netUsdc {
		return "", fmt.Errorf("vault liquidity sync in progress (master available $%.2f, payout $%.2f)", masterSnap.AvailableUsdc, netUsdc)
	}

	rawAmt := int64(math.Round(netUsdc * 1e6))
	txHash, _, err := a.eng.vaults.TransferFromVaultNet(
		ctx,
		vault.ID,
		false, // from Master vault
		userSnap.AccountIndex,
		usdcAssetIndex,
		txtypes.AssetRouteType_Perps,
		txtypes.AssetRouteType_Perps,
		rawAmt,
		EncodeLightFunMemo(MemoOpSell, launchID, uint64(math.Round(netUsdc*100))),
	)
	if err != nil {
		return "", fmt.Errorf("Lighter Core SELL payout failed: %w", err)
	}
	a.eng.lighter.InvalidateCoreAccountCache(traderAddr)
	return txHash, nil
}

// RouteTradeFees moves 0.8% fee FREE from Master -> Strategy Subaccount and accumulates/sweeps 0.2% to Treasury.
func (a *CoreDirectSettlementAdapter) RouteTradeFees(_ context.Context, launchID string, vault *TokenVault, backingOrRewardsUsdc, protocolUsdc float64) {
	if vault == nil || vault.ID == "" {
		return
	}
	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		// 1. Free internal transfer: Master -> Strategy Subaccount (for 24h Perps / Hourly Rewards)
		if backingOrRewardsUsdc >= 0.01 && vault.SubaccountIndex > 0 {
			if _, err := a.eng.vaults.TransferInternal(bgCtx, vault.ID, true, backingOrRewardsUsdc, EncodeLightFunMemo(MemoOpFeeToSub, launchID, 0)); err != nil {
				log.Printf("vault fee route Master->Sub (%s): %v", launchID, err)
			}
		}

		// 2. Sweep protocol 0.2% fee when >= 1.00 USDC (Lighter min USDC transfer)
		if protocolUsdc >= 1.0 {
			a.sweepProtocolFee(vault.ID, launchID, protocolUsdc)
		}
	}()
}

func (a *CoreDirectSettlementAdapter) sweepProtocolFee(vaultID, launchID string, amountUsdc float64) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	treasuryIdx := a.eng.vaults.ResolveTreasuryAccountIndex(ctx)
	if treasuryIdx <= 0 || amountUsdc < 2.0 {
		return
	}
	_, _, err := a.eng.vaults.TransferFromVaultNet(
		ctx,
		vaultID,
		false,
		treasuryIdx,
		usdcAssetIndex,
		txtypes.AssetRouteType_Perps,
		txtypes.AssetRouteType_Perps,
		int64(math.Round(amountUsdc*1e6)),
		EncodeLightFunMemo(MemoOpFeeToTreasury, launchID, 0),
	)
	if err != nil {
		log.Printf("vault treasury fee sweep (%s, $%.2f): %v", launchID, amountUsdc, err)
	}
}

func (a *CoreDirectSettlementAdapter) SettleRewardClaim(
	ctx context.Context,
	holderAddr, launchID string,
	vault *TokenVault,
	rewardSymbol string,
	spotMarket *LighterSpotMarket,
	amountUsdc, amountUnits float64,
) (string, error) {
	if vault == nil || vault.SubaccountIndex <= 0 {
		return "", errors.New("token strategy subaccount not configured")
	}
	userSnap := a.eng.lighter.FetchCoreAccount(ctx, holderAddr)
	if !userSnap.Found || userSnap.Source != "MAINNET_CORE" || userSnap.AccountIndex <= 0 {
		return "", errors.New("holder Lighter Core account not found on Mainnet")
	}

	// Prefer native spot asset payout if Subaccount holds sufficient spot balance and meets minTransferAmount.
	subSnap := a.eng.lighter.FetchCoreAccountByIndex(ctx, vault.SubaccountIndex)
	if spotMarket != nil && !strings.EqualFold(rewardSymbol, "USDC") && amountUnits > 0 {
		minTx := spotMarket.MinTransferAmount
		subAssetBal := a.eng.spotAssetBalance(subSnap, spotMarket.BaseSymbol)
		if subAssetBal >= amountUnits*0.99 && (minTx <= 0 || amountUnits >= minTx) {
			rawUnits := int64(math.Round(amountUnits * math.Pow10(spotMarket.SizeDecimals)))
			if rawUnits > 0 {
				txHash, _, err := a.eng.vaults.TransferFromVault(
					ctx,
					vault.ID,
					true,
					userSnap.AccountIndex,
					int16(spotMarket.BaseAssetID),
					txtypes.AssetRouteType_Spot,
					txtypes.AssetRouteType_Spot,
					rawUnits,
					EncodeLightFunMemo(MemoOpRewardClaim, launchID, 0),
				)
				if err == nil {
					a.eng.lighter.InvalidateCoreAccountCache(holderAddr)
					return txHash, nil
				}
			}
		}
	}

	// Fallback / USDC reward payout (net of Lighter cross-account transfer fee so subaccount never drifts)
	if amountUsdc < 1.0 {
		return "", fmt.Errorf("minimum on-chain USDC claim is $1.00 (currently $%.2f accrued — keep holding)", amountUsdc)
	}
	txHash, _, err := a.eng.vaults.TransferFromVaultNet(
		ctx,
		vault.ID,
		true,
		userSnap.AccountIndex,
		usdcAssetIndex,
		txtypes.AssetRouteType_Perps,
		txtypes.AssetRouteType_Perps,
		int64(math.Round(amountUsdc*1e6)),
		EncodeLightFunMemo(MemoOpRewardClaim, launchID, 0),
	)
	if err != nil {
		return "", fmt.Errorf("Lighter Core reward payout failed: %w", err)
	}
	a.eng.lighter.InvalidateCoreAccountCache(holderAddr)
	return txHash, nil
}

func (a *CoreDirectSettlementAdapter) transferUserToVaultMaster(
	ctx context.Context,
	callerTgID int64,
	userAddr string,
	toMasterIdx int64,
	amountUsdc float64,
	memo [32]byte,
) (string, error) {
	l1Priv, keyErr := a.eng.lookupManagedL1PrivateKeyForUser(callerTgID, userAddr)
	if errors.Is(keyErr, ErrVaultLocked) {
		return "", ErrVaultLocked
	}
	if keyErr != nil || l1Priv == "" {
		return "", errors.New("verified Telegram managed wallet required (or use /trade/prepare + /trade/submit for browser wallet signing)")
	}

	snap := a.eng.lighter.FetchCoreAccount(ctx, userAddr)
	if !snap.Found || snap.Source != "MAINNET_CORE" || snap.AccountIndex <= 0 {
		return "", errors.New("Lighter Mainnet account not funded yet — deposit USDC via Bridge -> Deposit")
	}
	usable := a.eng.usableCoreUsdc(snap)
	if usable < amountUsdc {
		return "", fmt.Errorf("insufficient Lighter Core USDC (available $%.2f, need $%.2f)", usable, amountUsdc)
	}

	// Pick source route (Perps if sufficient, else Spot)
	fromRoute := uint8(txtypes.AssetRouteType_Perps)
	if snap.AvailableUsdc < amountUsdc && a.eng.spotAssetBalance(snap, "USDC") >= amountUsdc {
		fromRoute = uint8(txtypes.AssetRouteType_Spot)
	}

	txClient, _, err := a.eng.buildTxClient(ctx, userAddr, l1Priv, snap.AccountIndex)
	if err != nil {
		return "", err
	}
	authTok, _ := txClient.GetAuthToken(time.Now().Add(5 * time.Minute))
	var txHash string
	err = a.eng.lighter.ExecuteCoreTransferWithRetry(ctx, snap.AccountIndex, toMasterIdx, authTok, func(fee TransferFeeInfo) error {
		if usable < amountUsdc+fee.TransferFeeUSDC {
			return fmt.Errorf("insufficient USDC for amount ($%.2f) + Lighter transfer fee ($%.4f)", amountUsdc, fee.TransferFeeUSDC)
		}
		txInfo, tErr := txClient.GetTransferTransaction(&lightertypes.TransferTxReq{
			ToAccountIndex: toMasterIdx,
			AssetIndex:     usdcAssetIndex,
			FromRouteType:  fromRoute,
			ToRouteType:    txtypes.AssetRouteType_Perps,
			Amount:         int64(math.Round(amountUsdc * 1e6)),
			USDCFee:        fee.RawFee,
			Memo:           memo,
		}, nil)
		if tErr != nil {
			return tErr
		}
		sig, sErr := SignL1PersonalMessage(l1Priv, txInfo.GetL1SignatureBody(a.eng.cfg.LighterChainID))
		if sErr != nil {
			return sErr
		}
		txInfo.L1Sig = sig
		h, sendErr := a.eng.lighter.SendSignedTx(ctx, txInfo)
		if sendErr != nil {
			return sendErr
		}
		txHash = h
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("Lighter Core L2Transfer failed: %w", err)
	}
	a.eng.lighter.InvalidateCoreAccountCache(userAddr)
	return txHash, nil
}

// --- Live Strategy Execution on Token Subaccounts (Backed by Lighter PERPS + Holder Rewards) ---

// ExecuteSubaccountPerpOrder opens or adds to a real leveraged perp position inside a token's isolated Subaccount.
func (e *Engine) ExecuteSubaccountPerpOrder(ctx context.Context, vaultID string, market *LighterPerpMarket, direction string, leverage, marginUsdc float64) (string, float64, error) {
	if e.vaults == nil || vaultID == "" || market == nil || marginUsdc < 1.0 {
		return "", 0, errors.New("invalid subaccount perp order parameters")
	}
	tc, _, subIdx, err := e.vaults.buildVaultTxClient(ctx, vaultID, true)
	if err != nil {
		return "", 0, err
	}
	refPrice := market.MarkPrice
	if refPrice <= 0 {
		refPrice = market.LastTradePrice
	}
	if refPrice <= 0 {
		return "", 0, errors.New("live mark price unavailable")
	}

	var isAsk uint8
	execPrice := refPrice * 1.03
	if strings.EqualFold(direction, "SHORT") {
		isAsk = 1
		execPrice = refPrice * 0.97
	}

	imf := uint16(math.Round(10_000.0 / math.Max(1, leverage)))
	if imf < 200 {
		imf = 200
	}
	if imf > 10_000 {
		imf = 10_000
	}
	if levTx, lErr := tc.GetUpdateLeverageTransaction(&lightertypes.UpdateLeverageTxReq{
		MarketIndex:           int64(market.MarketID),
		InitialMarginFraction: imf,
		MarginMode:            txtypes.CrossMargin, // Subaccount is already 100% isolated from Master reserve!
	}, nil); lErr == nil {
		_, _ = e.lighter.SendSignedTx(ctx, levTx)
	}

	sizeBase := (marginUsdc * leverage) / refPrice
	scaledBase := int64(math.Round(sizeBase * math.Pow10(market.SizeDecimals)))
	if scaledBase <= 0 {
		return "", 0, errors.New("perp order size below market step precision")
	}
	scaledPrice := uint32(math.Round(execPrice * math.Pow10(market.PriceDecimals)))
	if scaledPrice == 0 {
		scaledPrice = 1
	}

	ordReq := &lightertypes.CreateOrderTxReq{
		MarketIndex:      int64(market.MarketID),
		ClientOrderIndex: time.Now().UnixMicro() & ((1 << 48) - 1),
		BaseAmount:       scaledBase,
		Price:            scaledPrice,
		IsAsk:            isAsk,
		Type:             txtypes.MarketOrder,
		TimeInForce:      txtypes.ImmediateOrCancel,
		ReduceOnly:       0,
		OrderExpiry:      0,
	}
	partnerOpts := buildZeroFeePartnerOpts(e.cfg.LighterIntegratorAccountIndex, subIdx)
	ordTx, err := tc.GetCreateOrderTransaction(ordReq, partnerOpts)
	if err != nil {
		return "", 0, err
	}
	txHash, err := e.lighter.SendSignedTx(ctx, ordTx)
	if err != nil && partnerOpts != nil && isPartnerAttributionError(err) {
		ordReq.ClientOrderIndex = time.Now().UnixMicro() & ((1 << 48) - 1)
		if plainTx, pErr := tc.GetCreateOrderTransaction(ordReq, nil); pErr == nil {
			txHash, err = e.lighter.SendSignedTx(ctx, plainTx)
		}
	}
	return txHash, refPrice, err
}

// CloseSubaccountPerpAndSweep closes the active 24h perp position on the token's Subaccount
// and sweeps realized USDC free back into the token's Master vault for 0%-fee Buyback & Burn.
func (e *Engine) CloseSubaccountPerpAndSweep(ctx context.Context, launchID, vaultID string, subIdx int64, market *LighterPerpMarket) (float64, string, error) {
	if e.vaults == nil || vaultID == "" || subIdx <= 0 || market == nil {
		return 0, "", errors.New("invalid subaccount close parameters")
	}
	snap := e.lighter.FetchCoreAccountByIndex(ctx, subIdx)
	var activePos *CoreOnChainPosition
	for i := range snap.Positions {
		if snap.Positions[i].MarketID == market.MarketID && snap.Positions[i].SizeBase > 1e-10 {
			cp := snap.Positions[i]
			activePos = &cp
			break
		}
	}

	if activePos != nil {
		tc, _, _, err := e.vaults.buildVaultTxClient(ctx, vaultID, true)
		if err != nil {
			return 0, "", err
		}
		refPrice := market.MarkPrice
		if refPrice <= 0 {
			refPrice = activePos.AvgEntryPrice
		}
		var isAsk uint8 = 1 // closing LONG -> sell
		execPrice := refPrice * 0.96
		if activePos.Side == "SHORT" {
			isAsk = 0
			execPrice = refPrice * 1.04
		}
		scaledBase := int64(math.Round(activePos.SizeBase * math.Pow10(market.SizeDecimals)))
		scaledPrice := uint32(math.Round(execPrice * math.Pow10(market.PriceDecimals)))
		if scaledBase > 0 && scaledPrice > 0 {
			closeReq := &lightertypes.CreateOrderTxReq{
				MarketIndex:      int64(market.MarketID),
				ClientOrderIndex: time.Now().UnixMicro() & ((1 << 48) - 1),
				BaseAmount:       scaledBase,
				Price:            scaledPrice,
				IsAsk:            isAsk,
				Type:             txtypes.MarketOrder,
				TimeInForce:      txtypes.ImmediateOrCancel,
				ReduceOnly:       1,
				OrderExpiry:      0,
			}
			partnerOpts := buildZeroFeePartnerOpts(e.cfg.LighterIntegratorAccountIndex, subIdx)
			closeTx, err := tc.GetCreateOrderTransaction(closeReq, partnerOpts)
			if err != nil {
				return 0, "", err
			}
			if _, err := e.lighter.SendSignedTx(ctx, closeTx); err != nil {
				if partnerOpts != nil && isPartnerAttributionError(err) {
					closeReq.ClientOrderIndex = time.Now().UnixMicro() & ((1 << 48) - 1)
					if plainTx, pErr := tc.GetCreateOrderTransaction(closeReq, nil); pErr == nil {
						if _, retryErr := e.lighter.SendSignedTx(ctx, plainTx); retryErr == nil {
							err = nil
						} else {
							err = retryErr
						}
					}
				}
				if err != nil {
					return 0, "", err
				}
			}
		}
		time.Sleep(1200 * time.Millisecond)
		snap = e.lighter.FetchCoreAccountByIndex(ctx, subIdx)
	}

	equity := math.Floor(snap.AvailableUsdc*100) / 100
	if equity < 0.05 {
		return 0, "", nil
	}
	txHash, err := e.vaults.TransferInternal(ctx, vaultID, false, equity, EncodeLightFunMemo(MemoOpBuybackIn, launchID, 0))
	if err != nil {
		return 0, "", err
	}
	return equity, txHash, nil
}

// ExecuteSubaccountSpotBuy converts accumulated USDC fees on a token's Subaccount into a live Spot asset (LIT, XAUT, ETH, rhSPY).
func (e *Engine) ExecuteSubaccountSpotBuy(ctx context.Context, vaultID string, spot *LighterSpotMarket, spendUsdc float64) (string, error) {
	if e.vaults == nil || vaultID == "" || spot == nil || spendUsdc < 1.0 {
		return "", errors.New("invalid spot reward buy parameters")
	}
	tc, masterPriv, subIdx, err := e.vaults.buildVaultTxClient(ctx, vaultID, true)
	if err != nil {
		return "", err
	}
	// Route Perps USDC -> Spot USDC inside Subaccount (0 fee)
	authTok, _ := tc.GetAuthToken(time.Now().Add(5 * time.Minute))
	_ = e.lighter.ExecuteCoreTransferWithRetry(ctx, subIdx, subIdx, authTok, func(fee TransferFeeInfo) error {
		tInfo, tErr := tc.GetTransferTransaction(&lightertypes.TransferTxReq{
			ToAccountIndex: subIdx,
			AssetIndex:     usdcAssetIndex,
			FromRouteType:  txtypes.AssetRouteType_Perps,
			ToRouteType:    txtypes.AssetRouteType_Spot,
			Amount:         int64(math.Round(spendUsdc * 1e6)),
			USDCFee:        fee.RawFee,
		}, nil)
		if tErr != nil {
			return tErr
		}
		sig, sErr := SignL1PersonalMessage(masterPriv, tInfo.GetL1SignatureBody(e.cfg.LighterChainID))
		if sErr != nil {
			return sErr
		}
		tInfo.L1Sig = sig
		_, sendErr := e.lighter.SendSignedTx(ctx, tInfo)
		return sendErr
	})

	refPrice := spot.BestAskPrice
	if refPrice <= 0 {
		refPrice = spot.LastTradePrice
	}
	if refPrice <= 0 {
		return "", errors.New("spot price unavailable")
	}
	execPrice := refPrice * 1.04
	sizeBase := spendUsdc / refPrice
	scaledBase := int64(math.Round(sizeBase * math.Pow10(spot.SizeDecimals)))
	scaledPrice := uint32(math.Round(execPrice * math.Pow10(spot.PriceDecimals)))
	if scaledBase <= 0 || scaledPrice == 0 {
		return "", errors.New("spot order size below market minimum")
	}

	ordReq := &lightertypes.CreateOrderTxReq{
		MarketIndex:      int64(spot.MarketID),
		ClientOrderIndex: time.Now().UnixMicro() & ((1 << 48) - 1),
		BaseAmount:       scaledBase,
		Price:            scaledPrice,
		IsAsk:            0,
		Type:             txtypes.MarketOrder,
		TimeInForce:      txtypes.ImmediateOrCancel,
		ReduceOnly:       0,
		OrderExpiry:      0,
	}
	partnerOpts := buildZeroFeePartnerOpts(e.cfg.LighterIntegratorAccountIndex, subIdx)
	ordTx, err := tc.GetCreateOrderTransaction(ordReq, partnerOpts)
	if err != nil {
		return "", err
	}
	txHash, err := e.lighter.SendSignedTx(ctx, ordTx)
	if err != nil && partnerOpts != nil && isPartnerAttributionError(err) {
		ordReq.ClientOrderIndex = time.Now().UnixMicro() & ((1 << 48) - 1)
		if plainTx, pErr := tc.GetCreateOrderTransaction(ordReq, nil); pErr == nil {
			txHash, err = e.lighter.SendSignedTx(ctx, plainTx)
		}
	}
	return txHash, err
}

// --- Non-Custodial Browser Web3 Signing (Prepare -> Client personal_sign -> Submit) ---

type PreparedWebTrade struct {
	IntentID           string      `json:"intentId"`
	LaunchID           string      `json:"launchId"`
	TraderAddress      string      `json:"traderAddress"`
	Side               string      `json:"side"`
	FromAccountIndex   int64       `json:"fromAccountIndex"`
	ToAccountIndex     int64       `json:"toAccountIndex"`
	AmountUsdc         float64     `json:"amountUsdc"`
	TransferFeeUsdc    float64     `json:"transferFeeUsdc"`
	TransferFeeRaw     int64       `json:"transferFeeRaw"`
	MemoHex            string      `json:"memoHex"`
	ChainID            uint32      `json:"chainId"`
	L1SignatureBody    string      `json:"l1SignatureBody"`
	Quote              QuoteResult `json:"quote"`
	ExpiresAt          int64       `json:"expiresAt"`
}

type preparedIntentRecord struct {
	Prep      PreparedWebTrade
	TxInfo    *txtypes.L2TransferTxInfo
	AmountIn  float64
	ExpiresAt time.Time
}

type webIntentStore struct {
	mu    sync.Mutex
	items map[string]*preparedIntentRecord
}

func newWebIntentStore() *webIntentStore {
	return &webIntentStore{items: make(map[string]*preparedIntentRecord)}
}

func (s *webIntentStore) Put(id string, rec *preparedIntentRecord) {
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

func (s *webIntentStore) Take(id string) (*preparedIntentRecord, bool) {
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

// PrepareWebBuy builds a non-custodial L2-signed Lighter Core L2Transfer payload for MetaMask/Rabby personal_sign.
func (e *Engine) PrepareWebBuy(ctx context.Context, verifiedWebAddr, launchID, traderAddr string, amountUsdc float64) (*PreparedWebTrade, error) {
	if !evmAddrRe.MatchString(traderAddr) {
		return nil, errors.New("valid 0x traderAddress required")
	}
	if verifiedWebAddr == "" || !strings.EqualFold(verifiedWebAddr, traderAddr) {
		return nil, errors.New("click Enable Trading in the header to authorize Lighter Core buys")
	}
	if amountUsdc < 1.0 {
		return nil, errors.New("minimum Lighter Core BUY is 1.00 USDC")
	}
	l, err := e.getLaunch(launchID)
	if err != nil || l == nil {
		return nil, errors.New("launch not found")
	}
	if l.MigrationStatus == "MIGRATING" || l.MigrationStatus == "MIGRATED" {
		return nil, errors.New("token has migrated to Lighter EVM — trade it in the EVM terminal")
	}
	if l.MasterAccountIndex <= 0 {
		return nil, errors.New("launch does not have an active Lighter Core Master vault")
	}
	userSnap := e.lighter.FetchCoreAccount(ctx, traderAddr)
	if !userSnap.Found || userSnap.Source != "MAINNET_CORE" || userSnap.AccountIndex <= 0 {
		return nil, errors.New("Lighter Core Mainnet account not funded yet — deposit USDC via Bridge -> Deposit")
	}

	txClient, _, err := e.buildWebTxClient(ctx, traderAddr, userSnap.AccountIndex)
	if err != nil {
		return nil, err
	}
	authToken, _ := txClient.GetAuthToken(time.Now().Add(5 * time.Minute))
	fee := e.lighter.QueryTransferFee(ctx, userSnap.AccountIndex, l.MasterAccountIndex, authToken)
	if userSnap.AvailableUsdc+0.01 < amountUsdc+fee.TransferFeeUSDC {
		return nil, fmt.Errorf("insufficient Lighter Core USDC (available $%.2f, need $%.2f)",
			userSnap.AvailableUsdc, amountUsdc+fee.TransferFeeUSDC)
	}

	memo := EncodeLightFunMemo(MemoOpBuy, launchID, uint64(math.Round(amountUsdc*100)))
	exp := time.Now().Add(5 * time.Minute)
	txInfo, err := txClient.GetTransferTransaction(&lightertypes.TransferTxReq{
		ToAccountIndex: l.MasterAccountIndex,
		AssetIndex:     usdcAssetIndex,
		FromRouteType:  txtypes.AssetRouteType_Perps,
		ToRouteType:    txtypes.AssetRouteType_Perps,
		Amount:         int64(math.Round(amountUsdc * 1e6)),
		USDCFee:        fee.RawFee,
		Memo:           memo,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("build Lighter transfer: %w", err)
	}

	q := ComputeBuyQuote(l.VirtualUsdcReserve, l.VirtualTokenReserve, amountUsdc, FixedFeeSplit(l.Mode))
	intentID := uid("wbi")
	prep := PreparedWebTrade{
		IntentID:         intentID,
		LaunchID:         launchID,
		TraderAddress:    toEIP55Address(traderAddr),
		Side:             "BUY",
		FromAccountIndex: userSnap.AccountIndex,
		ToAccountIndex:   l.MasterAccountIndex,
		AmountUsdc:       amountUsdc,
		TransferFeeUsdc:  fee.TransferFeeUSDC,
		TransferFeeRaw:   fee.RawFee,
		MemoHex:          "0x" + hex.EncodeToString(memo[:]),
		ChainID:          e.cfg.LighterChainID,
		L1SignatureBody:  txInfo.GetL1SignatureBody(e.cfg.LighterChainID),
		Quote:            q,
		ExpiresAt:        exp.UnixMilli(),
	}
	e.webIntents.Put(intentID, &preparedIntentRecord{
		Prep:      prep,
		TxInfo:    txInfo,
		AmountIn:  amountUsdc,
		ExpiresAt: exp,
	})
	return &prep, nil
}

// SubmitSignedWebBuy attaches the browser wallet's L1 personal_sign signature (or pre-submitted txHash)
// and settles the bonding curve trade once verified on Lighter Core Mainnet.
func (e *Engine) SubmitSignedWebBuy(ctx context.Context, verifiedWebAddr, launchID, intentID, l1Sig, signedTxInfoJSON string) (*LaunchTrade, *LaunchDetail, error) {
	rec, ok := e.webIntents.Take(intentID)
	if !ok || rec.Prep.LaunchID != launchID {
		return nil, nil, errors.New("prepared trade intent expired or not found")
	}
	if verifiedWebAddr != "" && !strings.EqualFold(verifiedWebAddr, rec.Prep.TraderAddress) {
		return nil, nil, errors.New("wallet session mismatch")
	}

	var txHash string
	if strings.TrimSpace(signedTxInfoJSON) != "" {
		// Client already built & signed full L2+L1 tx (e.g. via lighter-go web-wasm); forward to Lighter Core.
		h, err := e.lighter.SendRawTxInfoJSON(ctx, txtypes.TxTypeL2Transfer, signedTxInfoJSON)
		if err != nil {
			return nil, nil, fmt.Errorf("Lighter Core rejected signed transfer: %w", err)
		}
		txHash = h
	} else {
		l1Sig = strings.TrimSpace(l1Sig)
		if l1Sig == "" {
			return nil, nil, errors.New("l1Sig or signedTxInfo is required")
		}
		rec.TxInfo.L1Sig = l1Sig
		if err := rec.TxInfo.Validate(); err != nil {
			return nil, nil, fmt.Errorf("invalid L1 signature: %w", err)
		}
		// Verify L1 signature cryptographically matches the prepared trader address!
		recovered := rec.TxInfo.GetL1AddressBySignature(e.cfg.LighterChainID)
		if !strings.EqualFold(recovered.Hex(), rec.Prep.TraderAddress) {
			return nil, nil, errors.New("L1 signature signer does not match traderAddress")
		}
		h, err := e.lighter.SendSignedTx(ctx, rec.TxInfo)
		if err != nil {
			return nil, nil, fmt.Errorf("Lighter Core transfer submission failed: %w", err)
		}
		txHash = h
	}

	e.lighter.InvalidateCoreAccountCache(rec.Prep.TraderAddress)
	return e.commitVerifiedBuyTrade(ctx, launchID, rec.Prep.TraderAddress, rec.AmountIn, txHash, true)
}

// --- Day-1 Lighter EVM Mainnet Migration Snapshot ---

type MigrationHolderAllocation struct {
	Address       string  `json:"address"`
	Balance       float64 `json:"balance"`
	BalanceWei18  string  `json:"balanceWei18"`
	SharePct      float64 `json:"sharePct"`
}

type EvmMigrationSnapshot struct {
	LaunchID            string                      `json:"launchId"`
	Name                string                      `json:"name"`
	Symbol              string                      `json:"symbol"`
	Mode                string                      `json:"mode"`
	MasterAccountIndex  int64                       `json:"masterAccountIndex"`
	SubaccountIndex     int64                       `json:"subaccountIndex"`
	CoreMasterAddress   string                      `json:"coreMasterAddress"`
	VaultExplorerURL    string                      `json:"vaultExplorerUrl"`
	LedgerReserveUsdc   float64                     `json:"ledgerReserveUsdc"`
	OnChainMasterUsdc   float64                     `json:"onChainMasterUsdc"`
	TotalSupply         float64                     `json:"totalSupply"`
	CirculatingSupply   float64                     `json:"circulatingSupply"`
	HoldersCount        int                         `json:"holdersCount"`
	SnapshotHash        string                      `json:"snapshotHash"`
	SnapshotAt          int64                       `json:"snapshotAt"`
	Holders             []MigrationHolderAllocation `json:"holders"`
}

// ExportMigrationSnapshot produces a deterministic cap-table + USDC reserve snapshot ready for
// 1-click ERC-20 airdrop and DEX LP seeding the moment Lighter EVM Mainnet launches.
func (e *Engine) ExportMigrationSnapshot(ctx context.Context, launchID string) (*EvmMigrationSnapshot, error) {
	l, err := e.getLaunch(launchID)
	if err != nil || l == nil {
		return nil, errors.New("launch not found")
	}
	rows, err := e.db.Query(`
		SELECT address, balance FROM holders
		WHERE launch_id=? AND balance > 1e-8 AND LOWER(address) != ?
		ORDER BY balance DESC
	`, launchID, strings.ToLower(BurnAddress))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var holders []MigrationHolderAllocation
	for rows.Next() {
		var addr string
		var bal float64
		if rows.Scan(&addr, &bal) != nil || bal <= 0 {
			continue
		}
		// Convert float token balance -> exact 18-decimal ERC-20 integer string
		bf := new(big.Float).SetPrec(128).SetFloat64(bal)
		scale := new(big.Float).SetPrec(128).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
		bf.Mul(bf, scale)
		weiInt, _ := bf.Int(nil)
		share := 0.0
		if l.CirculatingSupply > 0 {
			share = (bal / l.CirculatingSupply) * 100
		}
		holders = append(holders, MigrationHolderAllocation{
			Address:      toEIP55Address(addr),
			Balance:      bal,
			BalanceWei18: weiInt.String(),
			SharePct:     share,
		})
	}
	sort.Slice(holders, func(i, j int) bool {
		if holders[i].Balance != holders[j].Balance {
			return holders[i].Balance > holders[j].Balance
		}
		return holders[i].Address < holders[j].Address
	})

	var onChainUsdc float64
	if l.MasterAccountIndex > 0 {
		snap := e.lighter.FetchCoreAccountByIndex(ctx, l.MasterAccountIndex)
		onChainUsdc = math.Max(snap.AvailableUsdc, snap.TotalAssetValue)
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s:%s:%d:%.6f:", l.ID, l.Symbol, l.MasterAccountIndex, l.RealUsdcReserve)
	for _, x := range holders {
		_, _ = fmt.Fprintf(h, "%s=%s;", x.Address, x.BalanceWei18)
	}

	return &EvmMigrationSnapshot{
		LaunchID:           l.ID,
		Name:               l.Name,
		Symbol:             l.Symbol,
		Mode:               l.Mode,
		MasterAccountIndex: l.MasterAccountIndex,
		SubaccountIndex:    l.SubaccountIndex,
		CoreMasterAddress:  l.CoreMasterAddress,
		VaultExplorerURL:   l.VaultExplorerURL,
		LedgerReserveUsdc:  l.RealUsdcReserve,
		OnChainMasterUsdc:  onChainUsdc,
		TotalSupply:        l.TotalSupply,
		CirculatingSupply:  l.CirculatingSupply,
		HoldersCount:       len(holders),
		SnapshotHash:       "0x" + hex.EncodeToString(h.Sum(nil)),
		SnapshotAt:         time.Now().UnixMilli(),
		Holders:            holders,
	}, nil
}

// --- Background On-Chain Reserve Reconciliation ---

type VaultReconcileItem struct {
	LaunchID           string  `json:"launchId"`
	Symbol             string  `json:"symbol"`
	MasterAccountIndex int64   `json:"masterAccountIndex"`
	LedgerReserveUsdc  float64 `json:"ledgerReserveUsdc"`
	OnChainUsdc        float64 `json:"onChainUsdc"`
	DriftUsdc          float64 `json:"driftUsdc"`
	Healthy            bool    `json:"healthy"`
}

func (e *Engine) ReconcileLiveVaults(ctx context.Context) []VaultReconcileItem {
	rows, err := e.db.Query(`
		SELECT id, symbol, master_account_index, real_usdc_reserve
		FROM launches WHERE master_account_index > 0 AND settlement_mode = 'CORE_DIRECT'
	`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []VaultReconcileItem
	for rows.Next() {
		var item VaultReconcileItem
		if rows.Scan(&item.LaunchID, &item.Symbol, &item.MasterAccountIndex, &item.LedgerReserveUsdc) != nil {
			continue
		}
		snap := e.lighter.FetchCoreAccountByIndex(ctx, item.MasterAccountIndex)
		if !snap.Found {
			continue
		}
		item.OnChainUsdc = math.Max(snap.AvailableUsdc, snap.TotalAssetValue)
		item.DriftUsdc = item.OnChainUsdc - item.LedgerReserveUsdc
		item.Healthy = item.DriftUsdc >= -0.25
		if !item.Healthy {
			log.Printf("RECONCILE WARNING: launch %s (%s) master=#%d ledger=$%.2f onChain=$%.2f drift=$%.2f",
				item.LaunchID, item.Symbol, item.MasterAccountIndex, item.LedgerReserveUsdc, item.OnChainUsdc, item.DriftUsdc)
		}
		out = append(out, item)
	}
	return out
}

func (e *Engine) StartReconcileLoop(ctx context.Context) {
	if e.cfg.AllowPaperTrading {
		return
	}
	go func() {
		t := time.NewTicker(60 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				e.ReconcileLiveVaults(ctx)
			}
		}
	}()
}

// --- Settlement Operation Audit Helpers ---

func (e *Engine) recordSettlementOp(opID, idemKey, launchID, trader, opType string, amtUsdc, tokAmt float64, fromIdx, toIdx int64) error {
	now := time.Now().UnixMilli()
	_, err := e.db.Exec(`
		INSERT INTO settlement_ops (
			id, idempotency_key, launch_id, trader_address, op_type,
			amount_usdc, token_amount, from_account_index, to_account_index,
			tx_hash, status, error_msg, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', 'PENDING', '', ?, ?)
	`, opID, idemKey, launchID, trader, opType, amtUsdc, tokAmt, fromIdx, toIdx, now, now)
	return err
}

func (e *Engine) completeSettlementOp(opID, status, txHash, errMsg string) {
	_, _ = e.db.Exec(`
		UPDATE settlement_ops SET status=?, tx_hash=?, error_msg=?, updated_at=? WHERE id=?
	`, status, txHash, errMsg, time.Now().UnixMilli(), opID)
}
