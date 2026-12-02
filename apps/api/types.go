package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"time"

	"golang.org/x/crypto/sha3"
)

const (
	DefaultTotalSupply   = 1_000_000_000.0
	DefaultVirtualUSDC   = 12_000.0
	DefaultVirtualTokens = 1_000_000_000.0

	ProtocolFeeBps   = 100
	TokenTreasuryBps = 80
	AdminTreasuryBps = 20

	LaunchCreationFeeUSDC  = 5.0
	DefaultVaultPoolTarget = 5

	PerpOpenMinUSDC    = 12.0
	PerpAddMinUSDC     = 15.0
	PerpCycleMs        = int64(24 * time.Hour / time.Millisecond)
	RewardsDropMinUSDC = 15.0
	RewardsCycleMs     = int64(time.Hour / time.Millisecond)

	BurnAddress = "0x000000000000000000000000000000000000dEaD"
)

var (
	evmAddrRe  = regexp.MustCompile(`^0x[a-fA-F0-9]{40}$`)
	zeroFees   = FeeSplit{}
	validModes = map[string]bool{
		"EVM_PERP_BACKED":     true,
		"EVM_CLASSIC_REWARDS": true,
		"CORE_TICKER_LAUNCH":  true,
	}
)

type LighterPerpMarket struct {
	MarketID         int     `json:"marketId"`
	Symbol           string  `json:"symbol"`
	Category         string  `json:"category"`
	Status           string  `json:"status"`
	MarkPrice        float64 `json:"markPrice"`
	IndexPrice       float64 `json:"indexPrice"`
	MidPrice         float64 `json:"midPrice,omitempty"`
	LastTradePrice   float64 `json:"lastTradePrice"`
	BestBidPrice     float64 `json:"bestBidPrice,omitempty"`
	BestAskPrice     float64 `json:"bestAskPrice,omitempty"`
	FundingRate      float64 `json:"fundingRate"`
	DailyPriceChange float64 `json:"dailyPriceChange"`
	DailyQuoteVolume float64 `json:"dailyQuoteVolume"`
	DailyHigh        float64 `json:"dailyHigh,omitempty"`
	DailyLow         float64 `json:"dailyLow,omitempty"`
	OpenInterestUsd  float64 `json:"openInterestUsd"`
	MaxLeverage      int     `json:"maxLeverage"`
	TakerFeeBps      int     `json:"takerFeeBps"`
	MakerFeeBps      int     `json:"makerFeeBps"`
	MinQuoteAmount   float64 `json:"minQuoteAmount"`
	SizeDecimals     int     `json:"sizeDecimals"`
	PriceDecimals    int     `json:"priceDecimals"`
	UpdatedAt        int64   `json:"updatedAt,omitempty"`
}

type LighterSpotMarket struct {
	MarketID          int     `json:"marketId"`
	Symbol            string  `json:"symbol"`
	BaseSymbol        string  `json:"baseSymbol"`
	QuoteSymbol       string  `json:"quoteSymbol"`
	BaseAssetID       int     `json:"baseAssetId"`
	QuoteAssetID      int     `json:"quoteAssetId"`
	Status            string  `json:"status"`
	MidPrice          float64 `json:"midPrice,omitempty"`
	IndexPrice        float64 `json:"indexPrice,omitempty"`
	LastTradePrice    float64 `json:"lastTradePrice"`
	BestBidPrice      float64 `json:"bestBidPrice,omitempty"`
	BestAskPrice      float64 `json:"bestAskPrice,omitempty"`
	DailyPriceChange  float64 `json:"dailyPriceChange"`
	DailyQuoteVolume  float64 `json:"dailyQuoteVolume"`
	DailyHigh         float64 `json:"dailyHigh,omitempty"`
	DailyLow          float64 `json:"dailyLow,omitempty"`
	SizeDecimals      int     `json:"sizeDecimals"`
	PriceDecimals     int     `json:"priceDecimals"`
	Venue             string  `json:"venue"`
	MinTransferAmount float64 `json:"minTransferAmount"`
	UpdatedAt         int64   `json:"updatedAt,omitempty"`
}

type EvmEcosystemToken struct {
	Address      string  `json:"address"`
	Symbol       string  `json:"symbol"`
	Name         string  `json:"name"`
	Decimals     int     `json:"decimals"`
	TotalSupply  float64 `json:"totalSupply"`
	HoldersCount int     `json:"holdersCount"`
	PriceUsd     float64 `json:"priceUsd,omitempty"`
	Source       string  `json:"source"` // LIGHTER_EVM_EXPLORER | PREDEPLOY
}

type OrderBookLevel struct {
	Price float64 `json:"price"`
	Size  float64 `json:"size"`
	Total float64 `json:"total"`
}

type OrderBookSnapshot struct {
	MarketID  int              `json:"marketId"`
	Asks      []OrderBookLevel `json:"asks"`
	Bids      []OrderBookLevel `json:"bids"`
	BestAsk   float64          `json:"bestAsk"`
	BestBid   float64          `json:"bestBid"`
	MidPrice  float64          `json:"midPrice"`
	SpreadBps float64          `json:"spreadBps"`
	Offset    int64            `json:"offset"`
	UpdatedAt int64            `json:"updatedAt"`
}

type MarketTrade struct {
	TradeID     int64   `json:"tradeId"`
	MarketID    int     `json:"marketId"`
	Symbol      string  `json:"symbol"`
	MarketKind  string  `json:"marketKind"`
	Side        string  `json:"side"` // BUY | SELL (taker side)
	Price       float64 `json:"price"`
	Size        float64 `json:"size"`
	UsdAmount   float64 `json:"usdAmount"`
	Type        string  `json:"type"` // trade | liquidation
	Timestamp   int64   `json:"timestamp"`
}

type FundingRateItem struct {
	MarketID int     `json:"marketId"`
	Symbol   string  `json:"symbol"`
	Exchange string  `json:"exchange"`
	Rate     float64 `json:"rate"`
	AprPct   float64 `json:"aprPct"`
}

type LighterCandle struct {
	T int64   `json:"t"`
	O float64 `json:"o"`
	H float64 `json:"h"`
	L float64 `json:"l"`
	C float64 `json:"c"`
	V float64 `json:"v"`
	Q float64 `json:"V"`
}

type FeeSplit struct {
	TotalFeeBps         int `json:"totalFeeBps"`
	BackingOrRewardsBps int `json:"backingOrRewardsBps"`
	CreatorBps          int `json:"creatorBps"`
	ProtocolBps         int `json:"protocolBps"`
}

type PerpBackingConfig struct {
	MarketID              int     `json:"marketId"`
	Symbol                string  `json:"symbol"`
	Direction             string  `json:"direction"`
	Leverage              float64 `json:"leverage"`
	AntiLiquidation       bool    `json:"antiLiquidationEnabled"`
	ProfitRatchetPct      float64 `json:"profitRatchetPct"`
	EntryPrice            float64 `json:"entryPrice"`
	CollateralUsdc        float64 `json:"collateralUsdc"`
	NotionalUsdc          float64 `json:"notionalUsdc"`
	AsyncPendingDeltaUsdc float64 `json:"asyncPendingDeltaUsdc"`
	StrategyWalletAddress string  `json:"strategyWalletAddress,omitempty"`
	SystemWalletAddress   string  `json:"systemWalletAddress,omitempty"`
	Phase                 string  `json:"phase,omitempty"`
	WarmupStartedAt       *int64  `json:"warmupStartedAt"`
	WarmupEndsAt          *int64  `json:"warmupEndsAt"`
	NextCycleAt           *int64  `json:"nextCycleAt"`
	PendingOpenUsdc       float64 `json:"pendingOpenUsdc"`
	NextCyclePoolUsdc     float64 `json:"nextCyclePoolUsdc"`
	TotalBuybackUsdc      float64 `json:"totalBuybackUsdc"`
	TotalBurnedTokens     float64 `json:"totalBurnedTokens"`
	CyclesCompleted       int     `json:"cyclesCompleted"`
	LiquidatedInCycle     bool    `json:"liquidatedInCycle"`
}

type SpotRewardsConfig struct {
	Enabled                 bool    `json:"enabled"`
	MarketID                *int    `json:"marketId"`
	RewardSymbol            string  `json:"rewardSymbol"`
	RewardSpotPair          *string `json:"rewardSpotPair"`
	AccRewardPerToken       float64 `json:"accRewardPerToken"`
	TotalDistributedUsdc    float64 `json:"totalDistributedUsdc"`
	TotalDistributedUnits   float64 `json:"totalDistributedUnits"`
	PendingPoolUsdc         float64 `json:"pendingPoolUsdc"`
	SystemWalletAddress     string  `json:"systemWalletAddress,omitempty"`
	RewardVenue             string  `json:"rewardVenue,omitempty"`
	MinDropUsdc             float64 `json:"minDropUsdc,omitempty"`
	NextDropAt              *int64  `json:"nextDropAt"`
	LastDropAt              *int64  `json:"lastDropAt"`
	DropsCompleted          int     `json:"dropsCompleted"`
	EligibleHoldersLastDrop int     `json:"eligibleHoldersLastDrop"`
}

type CoreTickerConfig struct {
	AuctionID         *string `json:"auctionId"`
	TickerSlot        string  `json:"tickerSlot"`
	QuoteSymbol       string  `json:"quoteSymbol"`
	TargetSpotPair    string  `json:"targetSpotPair"`
	AuctionPaidUsdc   float64 `json:"auctionPaidUsdc"`
	CoreListingStatus string  `json:"coreListingStatus"`
	L1InteropLinked   bool    `json:"l1InteropLinked"`
}

type LaunchToken struct {
	ID                   string             `json:"id"`
	Mode                 string             `json:"mode"`
	Name                 string             `json:"name"`
	Symbol               string             `json:"symbol"`
	Description          string             `json:"description"`
	ImageURL             *string            `json:"imageUrl"`
	Website              *string            `json:"website"`
	Twitter              *string            `json:"twitter"`
	CreatorAddress       string             `json:"creatorAddress"`
	EvmTokenAddress      string             `json:"evmTokenAddress"`
	CurveContractAddress string             `json:"curveContractAddress"`
	ChainID              int                `json:"chainId"`
	MasterAccountIndex   int64              `json:"masterAccountIndex,omitempty"`
	SubaccountIndex      int64              `json:"subaccountIndex,omitempty"`
	CoreMasterAddress    string             `json:"coreMasterAddress,omitempty"`
	VaultExplorerURL     string             `json:"vaultExplorerUrl,omitempty"`
	StrategyExplorerURL  string             `json:"strategyExplorerUrl,omitempty"`
	SettlementMode       string             `json:"settlementMode,omitempty"`
	VaultID              string             `json:"-"`
	TotalSupply          float64            `json:"totalSupply"`
	CirculatingSupply    float64            `json:"circulatingSupply"`
	VirtualUsdcReserve   float64            `json:"virtualUsdcReserve"`
	VirtualTokenReserve  float64            `json:"virtualTokenReserve"`
	RealUsdcReserve      float64            `json:"realUsdcReserve"`
	GraduationTargetUsdc float64            `json:"graduationTargetUsdc"`
	Graduated            bool               `json:"graduated"`
	PriceUsdc            float64            `json:"priceUsdc"`
	MarketCapUsdc        float64            `json:"marketCapUsdc"`
	Volume24hUsdc        float64            `json:"volume24hUsdc"`
	TradesCount          int                `json:"tradesCount"`
	HoldersCount         int                `json:"holdersCount"`
	FeeSplit             FeeSplit           `json:"feeSplit"`
	PerpBacking          *PerpBackingConfig `json:"perpBacking"`
	SpotRewards          *SpotRewardsConfig `json:"spotRewards"`
	CoreTicker           *CoreTickerConfig  `json:"coreTicker"`
	CreatedAt            int64              `json:"createdAt"`
	UpdatedAt            int64              `json:"updatedAt"`
}

type LivePerpTelemetry struct {
	CurrentMarkPrice     float64 `json:"currentMarkPrice"`
	EntryPrice           float64 `json:"entryPrice"`
	PriceChangePct       float64 `json:"priceChangePct"`
	UnrealizedPnlUsdc    float64 `json:"unrealizedPnlUsdc"`
	EffectiveEquityUsdc  float64 `json:"effectiveEquityUsdc"`
	LiquidationPriceUsdc float64 `json:"liquidationPriceUsdc"`
	HealthFactor         float64 `json:"healthFactor"`
	ShieldTriggered      bool    `json:"shieldTriggered"`
}

type LaunchListItem struct {
	LaunchToken
	LivePerpTelemetry *LivePerpTelemetry `json:"livePerpTelemetry"`
}

type LaunchDetail struct {
	LaunchToken
	LivePerpTelemetry *LivePerpTelemetry `json:"livePerpTelemetry"`
	RecentTrades      []LaunchTrade      `json:"recentTrades"`
	TopHolders        []TokenHolder      `json:"topHolders"`
	TopTraders        []TopTrader        `json:"topTraders"`
	PriceSeries       []PricePoint       `json:"priceSeries"`
}

type LaunchTrade struct {
	ID                      string  `json:"id"`
	LaunchID                string  `json:"launchId"`
	TraderAddress           string  `json:"traderAddress"`
	Side                    string  `json:"side"`
	UsdcAmount              float64 `json:"usdcAmount"`
	TokenAmount             float64 `json:"tokenAmount"`
	PriceUsdc               float64 `json:"priceUsdc"`
	FeeTotalUsdc            float64 `json:"feeTotalUsdc"`
	FeeBackingOrRewardsUsdc float64 `json:"feeBackingOrRewardsUsdc"`
	FeeCreatorUsdc          float64 `json:"feeCreatorUsdc"`
	FeeProtocolUsdc         float64 `json:"feeProtocolUsdc"`
	TxHash                  string  `json:"txHash"`
	InteropStatus           string  `json:"interopStatus"`
	CreatedAt               int64   `json:"createdAt"`
}

type TokenHolder struct {
	Address              string  `json:"address"`
	Balance              float64 `json:"balance"`
	SharePct             float64 `json:"sharePct"`
	ClaimableRewardUsdc  float64 `json:"claimableRewardUsdc"`
	ClaimableRewardUnits float64 `json:"claimableRewardUnits"`
	TotalClaimedUsdc     float64 `json:"totalClaimedUsdc"`
	HeldSince            int64   `json:"heldSince,omitempty"`
}

type TopTrader struct {
	Address           string  `json:"address"`
	TradesCount       int     `json:"tradesCount"`
	BoughtUsdc        float64 `json:"boughtUsdc"`
	SoldUsdc          float64 `json:"soldUsdc"`
	TotalVolumeUsdc   float64 `json:"totalVolumeUsdc"`
	CurrentBalance    float64 `json:"currentBalance"`
	RealizedPnlUsdc   float64 `json:"realizedPnlUsdc"`
	UnrealizedPnlUsdc float64 `json:"unrealizedPnlUsdc"`
	EstPnlUsdc        float64 `json:"estPnlUsdc"`
}

type PricePoint struct {
	Ts         int64   `json:"ts"`
	PriceUsdc  float64 `json:"priceUsdc"`
	VolumeUsdc float64 `json:"volumeUsdc"`
}

type TickerAuction struct {
	ID               string   `json:"id"`
	Ticker           string   `json:"ticker"`
	StartPriceUsdc   float64  `json:"startPriceUsdc"`
	FloorPriceUsdc   float64  `json:"floorPriceUsdc"`
	CurrentPriceUsdc float64  `json:"currentPriceUsdc"`
	StartedAt        int64    `json:"startedAt"`
	EndsAt           int64    `json:"endsAt"`
	Status           string   `json:"status"`
	WinnerAddress    *string  `json:"winnerAddress"`
	PaidPriceUsdc    *float64 `json:"paidPriceUsdc"`
	LaunchID         *string  `json:"launchId"`
	RouteToMarginPct int      `json:"routeToMarginPct"`
}

type QuoteResult struct {
	Side                    string  `json:"side"`
	InputAmount             float64 `json:"inputAmount"`
	GrossUsdc               float64 `json:"grossUsdc"`
	NetUsdc                 float64 `json:"netUsdc"`
	TokenAmount             float64 `json:"tokenAmount"`
	FeeTotalUsdc            float64 `json:"feeTotalUsdc"`
	FeeBackingOrRewardsUsdc float64 `json:"feeBackingOrRewardsUsdc"`
	FeeCreatorUsdc          float64 `json:"feeCreatorUsdc"`
	FeeProtocolUsdc         float64 `json:"feeProtocolUsdc"`
	ExecutionPriceUsdc      float64 `json:"executionPriceUsdc"`
	NewSpotPriceUsdc        float64 `json:"newSpotPriceUsdc"`
	PriceImpactPct          float64 `json:"priceImpactPct"`
}

type CreateLaunchInput struct {
	Mode                 string  `json:"mode"`
	Name                 string  `json:"name"`
	Symbol               string  `json:"symbol"`
	Description          string  `json:"description"`
	ImageURL             string  `json:"imageUrl"`
	Website              string  `json:"website"`
	Twitter              string  `json:"twitter"`
	CreatorAddress       string  `json:"creatorAddress"`
	InitialBuyUsdc       float64 `json:"initialBuyUsdc"`
	GraduationTargetUsdc float64 `json:"graduationTargetUsdc"`
	PerpMarketID         *int    `json:"perpMarketId"`
	PerpDirection        string  `json:"perpDirection"`
	PerpLeverage         float64 `json:"perpLeverage"`
	RewardSpotMarketID   *int    `json:"rewardSpotMarketId"`
	RewardSymbol         string  `json:"rewardSymbol"`
	RewardVenue          string  `json:"rewardVenue"`
	AuctionID            string  `json:"auctionId"`
	AuctionBidUsdc       float64 `json:"auctionBidUsdc"`
	CallerTelegramID     int64   `json:"-"` // Set strictly by Telegram bot or HMAC-verified Mini App initData
	VerifiedWebAddress   string  `json:"-"` // Set strictly by HMAC-verified X-LightFun-Session
}

type TradeRequestInput struct {
	TraderAddress      string  `json:"traderAddress"`
	Side               string  `json:"side"`
	Amount             float64 `json:"amount"`
	MaxSlippageBps     int     `json:"maxSlippageBps"`
	IdempotencyKey     string  `json:"idempotencyKey,omitempty"`
	CallerTelegramID   int64   `json:"-"` // Set strictly by Telegram bot or HMAC-verified Mini App initData
	VerifiedWebAddress string  `json:"-"` // Set strictly by HMAC-verified X-LightFun-Session
}

type CreateAuctionInput struct {
	Ticker           string  `json:"ticker"`
	StartPriceUsdc   float64 `json:"startPriceUsdc"`
	FloorPriceUsdc   float64 `json:"floorPriceUsdc"`
	DurationMinutes  int     `json:"durationMinutes"`
	RouteToMarginPct int     `json:"routeToMarginPct"`
}

func FixedFeeSplit(mode string) FeeSplit {
	if mode == "CORE_TICKER_LAUNCH" {
		return FeeSplit{TotalFeeBps: ProtocolFeeBps, ProtocolBps: ProtocolFeeBps}
	}
	return FeeSplit{
		TotalFeeBps:         ProtocolFeeBps,
		BackingOrRewardsBps: TokenTreasuryBps,
		ProtocolBps:         AdminTreasuryBps,
	}
}

func ComputeBuyQuote(vUsdc, vTok, usdcIn float64, fees FeeSplit) QuoteResult {
	feeTotal := usdcIn * float64(fees.TotalFeeBps) / 10_000
	feeBack := usdcIn * float64(fees.BackingOrRewardsBps) / 10_000
	feeCreator := usdcIn * float64(fees.CreatorBps) / 10_000
	feeProto := math.Max(0, feeTotal-feeBack-feeCreator)
	netUsdc := math.Max(0, usdcIn-feeTotal)

	k := vUsdc * vTok
	newVUsdc := vUsdc + netUsdc
	newVTok := k / newVUsdc
	tokOut := math.Max(0, vTok-newVTok)

	oldPrice := vUsdc / vTok
	newPrice := newVUsdc / newVTok
	execPrice := oldPrice
	if tokOut > 0 {
		execPrice = netUsdc / tokOut
	}
	impact := 0.0
	if oldPrice > 0 {
		impact = ((newPrice - oldPrice) / oldPrice) * 100
	}
	return QuoteResult{
		Side:                    "BUY",
		InputAmount:             usdcIn,
		GrossUsdc:               usdcIn,
		NetUsdc:                 netUsdc,
		TokenAmount:             tokOut,
		FeeTotalUsdc:            feeTotal,
		FeeBackingOrRewardsUsdc: feeBack,
		FeeCreatorUsdc:          feeCreator,
		FeeProtocolUsdc:         feeProto,
		ExecutionPriceUsdc:      execPrice,
		NewSpotPriceUsdc:        newPrice,
		PriceImpactPct:          impact,
	}
}

func ComputeSellQuote(vUsdc, vTok, realUsdc, tokIn float64, fees FeeSplit) QuoteResult {
	k := vUsdc * vTok
	newVTok := vTok + tokIn
	newVUsdc := k / newVTok
	grossUsdc := math.Min(math.Max(0, vUsdc-newVUsdc), realUsdc)

	feeTotal := grossUsdc * float64(fees.TotalFeeBps) / 10_000
	feeBack := grossUsdc * float64(fees.BackingOrRewardsBps) / 10_000
	feeCreator := grossUsdc * float64(fees.CreatorBps) / 10_000
	feeProto := math.Max(0, feeTotal-feeBack-feeCreator)
	netUsdc := math.Max(0, grossUsdc-feeTotal)

	oldPrice := vUsdc / vTok
	newPrice := newVUsdc / newVTok
	execPrice := oldPrice
	if tokIn > 0 {
		execPrice = grossUsdc / tokIn
	}
	impact := 0.0
	if oldPrice > 0 {
		impact = ((oldPrice - newPrice) / oldPrice) * 100
	}
	return QuoteResult{
		Side:                    "SELL",
		InputAmount:             tokIn,
		GrossUsdc:               grossUsdc,
		NetUsdc:                 netUsdc,
		TokenAmount:             tokIn,
		FeeTotalUsdc:            feeTotal,
		FeeBackingOrRewardsUsdc: feeBack,
		FeeCreatorUsdc:          feeCreator,
		FeeProtocolUsdc:         feeProto,
		ExecutionPriceUsdc:      execPrice,
		NewSpotPriceUsdc:        newPrice,
		PriceImpactPct:          impact,
	}
}

func ComputeLivePerp(p *PerpBackingConfig, liveMark float64) *LivePerpTelemetry {
	if p == nil {
		return nil
	}
	mark := liveMark
	if mark <= 0 {
		mark = p.EntryPrice
	}
	if p.CollateralUsdc <= 0 || p.NotionalUsdc <= 0 || p.LiquidatedInCycle {
		return &LivePerpTelemetry{CurrentMarkPrice: mark, HealthFactor: 99}
	}

	entry := p.EntryPrice
	if entry <= 0 {
		entry = mark
	}
	move := 0.0
	if entry > 0 {
		move = (mark - entry) / entry
	}
	if p.Direction == "SHORT" {
		move = -move
	}
	pnl := p.NotionalUsdc * move
	maint := p.NotionalUsdc * 0.05
	rawEquity := p.CollateralUsdc + pnl
	hf := 99.0
	if maint > 0 {
		hf = math.Max(0, rawEquity/maint)
	}
	liqMove := 0.9
	if p.Leverage > 0 {
		liqMove = 0.9 / p.Leverage
	}
	liqPrice := entry * math.Max(0, 1-liqMove)
	if p.Direction == "SHORT" {
		liqPrice = entry * (1 + liqMove)
	}
	return &LivePerpTelemetry{
		CurrentMarkPrice:     mark,
		EntryPrice:           entry,
		PriceChangePct:       move * 100,
		UnrealizedPnlUsdc:    pnl,
		EffectiveEquityUsdc:  math.Max(0, rawEquity),
		LiquidationPriceUsdc: liqPrice,
		HealthFactor:         hf,
	}
}

func DutchPrice(startPrice, floorPrice float64, startedAt, endsAt, nowMs int64) float64 {
	if nowMs <= startedAt {
		return startPrice
	}
	if nowMs >= endsAt {
		return floorPrice
	}
	progress := float64(nowMs-startedAt) / math.Max(1, float64(endsAt-startedAt))
	v := floorPrice + (startPrice-floorPrice)*math.Pow(1-progress, 1.65)
	return math.Round(v*100) / 100
}

func uid(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func keccakHex(input string) string {
	h := sha3.NewLegacyKeccak256()
	_, _ = h.Write([]byte(input))
	return hex.EncodeToString(h.Sum(nil))
}

func DeriveAddr(chainID int, salt string) string {
	h := keccakHex(fmt.Sprintf("LIGHTER_EVM_V1:%d:%s", chainID, salt))
	return "0x" + h[24:]
}

func DeriveTxHash(payload string) string {
	return "0x" + keccakHex(fmt.Sprintf("LIGHTER_TX:%d:%s", time.Now().UnixMilli(), payload))
}
