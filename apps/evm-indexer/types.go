package main

type IndexerHealth struct {
	Service        string  `json:"service"`
	ChainID        int64   `json:"chainId"`
	Reachable      bool    `json:"reachable"`
	WSConnected    bool    `json:"wsConnected"`
	Backfilled     bool    `json:"backfilled"`
	LatestBlock    int64   `json:"latestBlock"`
	LatestHash     string  `json:"latestHash"`
	LastBlockTime  int64   `json:"lastBlockTime"`
	TokensCount    int     `json:"tokensCount"`
	PoolsCount     int     `json:"poolsCount"`
	TradesCount    int     `json:"tradesCount"`
	EthRefPriceUsd float64 `json:"ethRefPriceUsd"`
	LitRefPriceUsd float64 `json:"litRefPriceUsd"`
	RPCURL         string  `json:"rpcUrl"`
	WSURL          string  `json:"wsUrl"`
	ExplorerURL    string  `json:"explorerUrl"`
	FaucetURL      string  `json:"faucetUrl"`
	Mode           string  `json:"mode"`
}

type TokenView struct {
	Address      string   `json:"address"`
	Symbol       string   `json:"symbol"`
	Name         string   `json:"name"`
	Decimals     int      `json:"decimals"`
	TotalSupply  float64  `json:"totalSupply"`
	PrimaryPool  string   `json:"primaryPool,omitempty"`
	PriceUsd     *float64 `json:"priceUsd"`
	PriceQuote   *float64 `json:"priceQuote,omitempty"`
	QuoteSymbol  string   `json:"quoteSymbol,omitempty"`
	MarketCapUsd *float64 `json:"marketCapUsd"`
	LiquidityUsd float64  `json:"liquidityUsd"`
	Change24hPct float64  `json:"change24hPct"`
	Volume24hUsd float64  `json:"volume24hUsd"`
	Buys24h      int      `json:"buys24h"`
	Sells24h     int      `json:"sells24h"`
	TradesTotal  int      `json:"tradesTotal"`
	HoldersCount int      `json:"holdersCount"`
	Top10Pct     float64  `json:"top10Pct"`
	IsQuoteAsset bool     `json:"isQuoteAsset"`
	CreatedBlock int64    `json:"createdBlock"`
	CreatedAt    int64    `json:"createdAt"`
	LastTradeAt  int64    `json:"lastTradeAt"`
	ExplorerURL  string   `json:"explorerUrl"`
}

type PoolView struct {
	Address      string   `json:"address"`
	DexType      string   `json:"dexType"`
	Factory      string   `json:"factory,omitempty"`
	Token0       string   `json:"token0"`
	Token0Symbol string   `json:"token0Symbol"`
	Token1       string   `json:"token1"`
	Token1Symbol string   `json:"token1Symbol"`
	FeeBps       int      `json:"feeBps"`
	Reserve0     float64  `json:"reserve0"`
	Reserve1     float64  `json:"reserve1"`
	LiquidityUsd float64  `json:"liquidityUsd"`
	Price0Usd    *float64 `json:"price0Usd,omitempty"`
	Price1Usd    *float64 `json:"price1Usd,omitempty"`
	ExplorerURL  string   `json:"explorerUrl"`
}

type TokenDetailView struct {
	Token TokenView  `json:"token"`
	Pools []PoolView `json:"pools"`
}

type TradeView struct {
	ID           string  `json:"id"`
	TxHash       string  `json:"txHash"`
	LogIndex     int     `json:"logIndex"`
	BlockNumber  int64   `json:"blockNumber"`
	Timestamp    int64   `json:"timestamp"`
	PoolAddress  string  `json:"poolAddress"`
	TokenAddress string  `json:"tokenAddress"`
	QuoteSymbol  string  `json:"quoteSymbol"`
	Side         string  `json:"side"`
	Trader       string  `json:"trader"`
	AmountToken  float64 `json:"amountToken"`
	AmountQuote  float64 `json:"amountQuote"`
	AmountUsd    float64 `json:"amountUsd"`
	PriceUsd     float64 `json:"priceUsd"`
	PriceQuote   float64 `json:"priceQuote"`
	ExplorerURL  string  `json:"explorerUrl"`
}

type CandleView struct {
	T int64   `json:"t"`
	O float64 `json:"o"`
	H float64 `json:"h"`
	L float64 `json:"l"`
	C float64 `json:"c"`
	V float64 `json:"v"`
	N int     `json:"n"`
}

type HolderView struct {
	Rank        int     `json:"rank"`
	Address     string  `json:"address"`
	Balance     float64 `json:"balance"`
	SharePct    float64 `json:"sharePct"`
	IsPool      bool    `json:"isPool"`
	ExplorerURL string  `json:"explorerUrl"`
}

type TraderView struct {
	Rank             int     `json:"rank"`
	Address          string  `json:"address"`
	BoughtTokens     float64 `json:"boughtTokens"`
	BoughtUsd        float64 `json:"boughtUsd"`
	BuyCount         int     `json:"buyCount"`
	SoldTokens       float64 `json:"soldTokens"`
	SoldUsd          float64 `json:"soldUsd"`
	SellCount        int     `json:"sellCount"`
	RemainingTokens  float64 `json:"remainingTokens"`
	AvgBuyPriceUsd   float64 `json:"avgBuyPriceUsd"`
	RealizedPnlUsd   float64 `json:"realizedPnlUsd"`
	UnrealizedPnlUsd float64 `json:"unrealizedPnlUsd"`
	TotalPnlUsd      float64 `json:"totalPnlUsd"`
	TotalVolumeUsd   float64 `json:"totalVolumeUsd"`
	LastTradeAt      int64   `json:"lastTradeAt"`
	ExplorerURL      string  `json:"explorerUrl"`
}

type StreamEvent struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}
