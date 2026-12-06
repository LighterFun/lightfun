package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

type CandleTF struct {
	Name   string
	StepMs int64
}

var SupportedCandleTFs = []CandleTF{
	{Name: "1m", StepMs: 60_000},
	{Name: "5m", StepMs: 300_000},
	{Name: "15m", StepMs: 900_000},
	{Name: "1h", StepMs: 3_600_000},
	{Name: "4h", StepMs: 14_400_000},
	{Name: "1d", StepMs: 86_400_000},
}

type IndexerState struct {
	ChainID         int64
	LastBlockNumber int64
	LastBlockHash   string
	LastBlockTime   int64
	Backfilled      bool
}

type TokenRecord struct {
	Address        string
	Symbol         string
	Name           string
	Decimals       int
	TotalSupplyRaw *big.Int
	TotalSupply    float64
	IsQuoteAsset   bool
	CreatedBlock   int64
	CreatedAt      int64
}

type PoolRecord struct {
	Address      string
	DexType      string
	Factory      string
	Token0       string
	Token1       string
	FeeBps       int
	Reserve0Raw  *big.Int
	Reserve1Raw  *big.Int
	Reserve0     float64
	Reserve1     float64
	SqrtPriceX96 string
	Tick         int
	LiquidityRaw *big.Int
	CreatedBlock int64
}

type TradeInput struct {
	TxHash       string
	LogIndex     int
	BlockNumber  int64
	TimestampMs  int64
	PoolAddress  string
	TokenAddress string
	QuoteAddress string
	QuoteSymbol  string
	Side         string // BUY or SELL
	Trader       string
	AmountToken  float64
	AmountQuote  float64
	AmountUsd    float64
	PriceUsd     float64
	PriceQuote   float64
}

type Store struct {
	pool *pgxpool.Pool
	cfg  Config
}

func NewStore(ctx context.Context, cfg Config) (*Store, error) {
	pCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	pCfg.MaxConns = 12
	pCfg.MinConns = 2
	pCfg.MaxConnLifetime = 30 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, pCfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}

	s := &Store{pool: pool, cfg: cfg}
	if err := s.InitSchema(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() {
	s.pool.Close()
}

func (s *Store) InitSchema(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO evm_indexer_state (id, chain_id, last_block_number, last_block_hash, last_block_time, backfilled, updated_at)
		VALUES (1, $1, 0, '', 0, FALSE, $2)
		ON CONFLICT (id) DO NOTHING
	`, s.cfg.EvmChainID, time.Now().UnixMilli())
	return err
}

func (s *Store) GetState(ctx context.Context) (IndexerState, error) {
	var st IndexerState
	err := s.pool.QueryRow(ctx, `
		SELECT chain_id, last_block_number, last_block_hash, last_block_time, backfilled
		FROM evm_indexer_state WHERE id = 1
	`).Scan(&st.ChainID, &st.LastBlockNumber, &st.LastBlockHash, &st.LastBlockTime, &st.Backfilled)
	return st, err
}

func (s *Store) SetBackfilled(ctx context.Context, blockNum int64, blockHash string, blockTimeMs int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE evm_indexer_state
		SET backfilled = TRUE,
		    last_block_number = GREATEST(last_block_number, $1::bigint),
		    last_block_hash = CASE WHEN $1::bigint >= last_block_number AND $2 <> '' THEN $2 ELSE last_block_hash END,
		    last_block_time = CASE WHEN $1::bigint >= last_block_number AND $3::bigint > 0 THEN $3::bigint ELSE last_block_time END,
		    updated_at = $4::bigint
		WHERE id = 1
	`, blockNum, blockHash, blockTimeMs, time.Now().UnixMilli())
	return err
}

// AdvanceCursor updates the single durable cursor row and maintains the 128-block reorg safety window.
// Returns reorgDetected=true if parentHash mismatches the stored hash for blockNum-1.
func (s *Store) AdvanceCursor(ctx context.Context, blockNum int64, blockHash, parentHash string, blockTimeMs int64) (reorgDetected bool, err error) {
	if blockNum <= 0 {
		return false, nil
	}
	if parentHash != "" {
		var prevHash string
		qErr := s.pool.QueryRow(ctx, `SELECT block_hash FROM evm_block_headers_recent WHERE block_number = $1`, blockNum-1).Scan(&prevHash)
		if qErr == nil && prevHash != "" && !strings.EqualFold(prevHash, parentHash) {
			reorgDetected = true
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return reorgDetected, err
	}
	defer tx.Rollback(ctx)

	if blockHash != "" {
		_, err = tx.Exec(ctx, `
			INSERT INTO evm_block_headers_recent (block_number, block_hash, parent_hash, timestamp_ms)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (block_number) DO UPDATE
			SET block_hash = EXCLUDED.block_hash,
			    parent_hash = EXCLUDED.parent_hash,
			    timestamp_ms = EXCLUDED.timestamp_ms
		`, blockNum, strings.ToLower(blockHash), strings.ToLower(parentHash), blockTimeMs)
		if err != nil {
			return reorgDetected, err
		}
		// Strictly prune beyond 128 blocks so raw header storage never grows
		_, _ = tx.Exec(ctx, `DELETE FROM evm_block_headers_recent WHERE block_number < $1`, blockNum-128)
	}

	_, err = tx.Exec(ctx, `
		UPDATE evm_indexer_state
		SET last_block_number = GREATEST(last_block_number, $1::bigint),
		    last_block_hash = CASE WHEN $1::bigint >= last_block_number AND $2 <> '' THEN $2 ELSE last_block_hash END,
		    last_block_time = CASE WHEN $1::bigint >= last_block_number AND $3::bigint > 0 THEN $3::bigint ELSE last_block_time END,
		    updated_at = $4::bigint
		WHERE id = 1
	`, blockNum, strings.ToLower(blockHash), blockTimeMs, time.Now().UnixMilli())
	if err != nil {
		return reorgDetected, err
	}
	return reorgDetected, tx.Commit(ctx)
}

func (s *Store) UpsertToken(ctx context.Context, tok TokenRecord) error {
	low := strings.ToLower(strings.TrimSpace(tok.Address))
	if !isEvmAddress(low) {
		return errors.New("invalid token address")
	}
	supRaw := "0"
	if tok.TotalSupplyRaw != nil && tok.TotalSupplyRaw.Sign() >= 0 {
		supRaw = tok.TotalSupplyRaw.String()
	}
	now := time.Now().UnixMilli()
	createdAt := tok.CreatedAt
	if createdAt <= 0 {
		createdAt = now
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO evm_tokens (
			address, address_checksum, symbol, name, decimals,
			total_supply_raw, total_supply, is_quote_asset,
			created_block, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6::numeric, $7, $8, $9, $10, $11)
		ON CONFLICT (address) DO UPDATE SET
			symbol = CASE WHEN EXCLUDED.symbol <> '' THEN EXCLUDED.symbol ELSE evm_tokens.symbol END,
			name = CASE WHEN EXCLUDED.name <> '' THEN EXCLUDED.name ELSE evm_tokens.name END,
			decimals = EXCLUDED.decimals,
			total_supply_raw = CASE WHEN EXCLUDED.total_supply_raw > 0 THEN EXCLUDED.total_supply_raw ELSE evm_tokens.total_supply_raw END,
			total_supply = CASE WHEN EXCLUDED.total_supply > 0 THEN EXCLUDED.total_supply ELSE evm_tokens.total_supply END,
			is_quote_asset = evm_tokens.is_quote_asset OR EXCLUDED.is_quote_asset,
			updated_at = EXCLUDED.updated_at
	`, low, toEIP55(low), tok.Symbol, tok.Name, tok.Decimals, supRaw, tok.TotalSupply, tok.IsQuoteAsset, tok.CreatedBlock, createdAt, now)
	return err
}

func (s *Store) GetTokenMetaMap(ctx context.Context) (map[string]TokenRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT address, symbol, name, decimals, total_supply, is_quote_asset FROM evm_tokens`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]TokenRecord)
	for rows.Next() {
		var t TokenRecord
		if err := rows.Scan(&t.Address, &t.Symbol, &t.Name, &t.Decimals, &t.TotalSupply, &t.IsQuoteAsset); err == nil {
			out[t.Address] = t
		}
	}
	return out, rows.Err()
}

func (s *Store) UpsertPool(ctx context.Context, p PoolRecord) error {
	low := strings.ToLower(strings.TrimSpace(p.Address))
	if !isEvmAddress(low) {
		return errors.New("invalid pool address")
	}
	r0Raw, r1Raw, liqRaw := "0", "0", "0"
	if p.Reserve0Raw != nil {
		r0Raw = p.Reserve0Raw.String()
	}
	if p.Reserve1Raw != nil {
		r1Raw = p.Reserve1Raw.String()
	}
	if p.LiquidityRaw != nil {
		liqRaw = p.LiquidityRaw.String()
	}
	now := time.Now().UnixMilli()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO evm_pools (
			address, address_checksum, dex_type, factory, token0, token1, fee_bps,
			reserve0_raw, reserve1_raw, reserve0, reserve1,
			sqrt_price_x96, tick, liquidity_raw, created_block, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9::numeric, $10, $11, $12, $13, $14::numeric, $15, $16)
		ON CONFLICT (address) DO UPDATE SET
			reserve0_raw = EXCLUDED.reserve0_raw,
			reserve1_raw = EXCLUDED.reserve1_raw,
			reserve0 = EXCLUDED.reserve0,
			reserve1 = EXCLUDED.reserve1,
			sqrt_price_x96 = CASE WHEN EXCLUDED.sqrt_price_x96 <> '' THEN EXCLUDED.sqrt_price_x96 ELSE evm_pools.sqrt_price_x96 END,
			tick = CASE WHEN EXCLUDED.sqrt_price_x96 <> '' THEN EXCLUDED.tick ELSE evm_pools.tick END,
			liquidity_raw = CASE WHEN EXCLUDED.liquidity_raw > 0 THEN EXCLUDED.liquidity_raw ELSE evm_pools.liquidity_raw END,
			updated_at = EXCLUDED.updated_at
	`, low, toEIP55(low), p.DexType, strings.ToLower(p.Factory), strings.ToLower(p.Token0), strings.ToLower(p.Token1),
		p.FeeBps, r0Raw, r1Raw, p.Reserve0, p.Reserve1, p.SqrtPriceX96, p.Tick, liqRaw, p.CreatedBlock, now)
	if err != nil {
		return err
	}
	// Mark this pool contract as is_pool=TRUE in evm_holders so LP reserves never skew retail Top-10 concentration
	_, _ = s.pool.Exec(ctx, `UPDATE evm_holders SET is_pool = TRUE WHERE holder_address = $1`, low)
	return nil
}

func (s *Store) UpdatePoolReservesV2(ctx context.Context, poolAddr string, r0Raw, r1Raw *big.Int, r0, r1 float64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE evm_pools
		SET reserve0_raw = $2::numeric,
		    reserve1_raw = $3::numeric,
		    reserve0 = $4,
		    reserve1 = $5,
		    updated_at = $6
		WHERE address = $1
	`, strings.ToLower(poolAddr), r0Raw.String(), r1Raw.String(), r0, r1, time.Now().UnixMilli())
	return err
}

func (s *Store) UpdatePoolStateV3(ctx context.Context, poolAddr string, sqrtPriceX96 *big.Int, tick int, liq *big.Int, r0Raw, r1Raw *big.Int, r0, r1 float64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE evm_pools
		SET sqrt_price_x96 = $2,
		    tick = $3,
		    liquidity_raw = $4::numeric,
		    reserve0_raw = CASE WHEN $5::numeric > 0 THEN $5::numeric ELSE reserve0_raw END,
		    reserve1_raw = CASE WHEN $6::numeric > 0 THEN $6::numeric ELSE reserve1_raw END,
		    reserve0 = CASE WHEN $7 > 0 THEN $7 ELSE reserve0 END,
		    reserve1 = CASE WHEN $8 > 0 THEN $8 ELSE reserve1 END,
		    updated_at = $9
		WHERE address = $1
	`, strings.ToLower(poolAddr), sqrtPriceX96.String(), tick, liq.String(), r0Raw.String(), r1Raw.String(), r0, r1, time.Now().UnixMilli())
	return err
}

func (s *Store) GetAllPoolsMap(ctx context.Context) (map[string]PoolRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT address, dex_type, factory, token0, token1, fee_bps, reserve0, reserve1, sqrt_price_x96, tick, created_block
		FROM evm_pools
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]PoolRecord)
	for rows.Next() {
		var p PoolRecord
		if err := rows.Scan(&p.Address, &p.DexType, &p.Factory, &p.Token0, &p.Token1, &p.FeeBps, &p.Reserve0, &p.Reserve1, &p.SqrtPriceX96, &p.Tick, &p.CreatedBlock); err == nil {
			out[p.Address] = p
		}
	}
	return out, rows.Err()
}

// ApplyTrade atomically persists a decoded swap into evm_trades, updates all 6 candle timeframes,
// and updates moving-average cost basis + realized PnL in evm_token_traders.
// Returns inserted=false if (tx_hash, log_index) was already processed (100% idempotent).
func (s *Store) ApplyTrade(ctx context.Context, tr TradeInput) (inserted bool, err error) {
	if tr.TxHash == "" || tr.TokenAddress == "" || tr.AmountToken <= 0 || tr.PriceUsd <= 0 {
		return false, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	var insertedHash string
	err = tx.QueryRow(ctx, `
		INSERT INTO evm_trades (
			tx_hash, log_index, block_number, timestamp_ms,
			pool_address, token_address, quote_address, quote_symbol,
			side, trader, amount_token, amount_quote, amount_usd, price_usd, price_quote
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		ON CONFLICT (tx_hash, log_index) DO NOTHING
		RETURNING tx_hash
	`, strings.ToLower(tr.TxHash), tr.LogIndex, tr.BlockNumber, tr.TimestampMs,
		strings.ToLower(tr.PoolAddress), strings.ToLower(tr.TokenAddress), strings.ToLower(tr.QuoteAddress), tr.QuoteSymbol,
		tr.Side, strings.ToLower(tr.Trader), tr.AmountToken, tr.AmountQuote, tr.AmountUsd, tr.PriceUsd, tr.PriceQuote,
	).Scan(&insertedHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil // already indexed
	}
	if err != nil {
		return false, err
	}

	// 1. Update OHLCV candles across all 6 timeframes incrementally
	tokLow := strings.ToLower(tr.TokenAddress)
	for _, tf := range SupportedCandleTFs {
		bucket := (tr.TimestampMs / tf.StepMs) * tf.StepMs
		_, err = tx.Exec(ctx, `
			INSERT INTO evm_candles (token_address, tf, bucket_ms, open, high, low, close, volume_usd, trades)
			VALUES ($1, $2, $3, $4, $4, $4, $4, $5, 1)
			ON CONFLICT (token_address, tf, bucket_ms) DO UPDATE SET
				high = GREATEST(evm_candles.high, EXCLUDED.high),
				low = LEAST(evm_candles.low, EXCLUDED.low),
				close = EXCLUDED.close,
				volume_usd = evm_candles.volume_usd + EXCLUDED.volume_usd,
				trades = evm_candles.trades + 1
		`, tokLow, tf.Name, bucket, tr.PriceUsd, tr.AmountUsd)
		if err != nil {
			return false, err
		}
	}

	// 2. Update trader accounting (moving-average cost basis + realized PnL)
	traderLow := strings.ToLower(tr.Trader)
	if isEvmAddress(traderLow) && traderLow != ZeroAddress {
		var boughtTok, boughtUsd, soldTok, soldUsd, avgBuy, realizedPnl, totalVol float64
		var buyCnt, sellCnt int
		var firstAt int64
		qErr := tx.QueryRow(ctx, `
			SELECT bought_tokens, bought_usd, buy_count, sold_tokens, sold_usd, sell_count,
			       avg_buy_price_usd, realized_pnl_usd, total_volume_usd, first_trade_at
			FROM evm_token_traders
			WHERE token_address = $1 AND trader_address = $2
			FOR UPDATE
		`, tokLow, traderLow).Scan(&boughtTok, &boughtUsd, &buyCnt, &soldTok, &soldUsd, &sellCnt, &avgBuy, &realizedPnl, &totalVol, &firstAt)

		exists := qErr == nil
		if !exists && !errors.Is(qErr, pgx.ErrNoRows) {
			return false, qErr
		}
		if !exists {
			firstAt = tr.TimestampMs
		}

		nextBoughtTok, nextBoughtUsd, nextBuyCnt, nextSoldTok, nextSoldUsd, nextSellCnt, nextAvgBuy, nextRealizedPnl, nextVol :=
			ComputeTraderAccountingStep(
				boughtTok, boughtUsd, buyCnt,
				soldTok, soldUsd, sellCnt,
				avgBuy, realizedPnl, totalVol,
				tr.Side, tr.AmountToken, tr.AmountUsd, tr.PriceUsd,
			)

		_, err = tx.Exec(ctx, `
			INSERT INTO evm_token_traders (
				token_address, trader_address, trader_checksum,
				bought_tokens, bought_usd, buy_count,
				sold_tokens, sold_usd, sell_count,
				avg_buy_price_usd, realized_pnl_usd, total_volume_usd,
				first_trade_at, last_trade_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			ON CONFLICT (token_address, trader_address) DO UPDATE SET
				bought_tokens = EXCLUDED.bought_tokens,
				bought_usd = EXCLUDED.bought_usd,
				buy_count = EXCLUDED.buy_count,
				sold_tokens = EXCLUDED.sold_tokens,
				sold_usd = EXCLUDED.sold_usd,
				sell_count = EXCLUDED.sell_count,
				avg_buy_price_usd = EXCLUDED.avg_buy_price_usd,
				realized_pnl_usd = EXCLUDED.realized_pnl_usd,
				total_volume_usd = EXCLUDED.total_volume_usd,
				last_trade_at = GREATEST(evm_token_traders.last_trade_at, EXCLUDED.last_trade_at)
		`, tokLow, traderLow, toEIP55(traderLow),
			nextBoughtTok, nextBoughtUsd, nextBuyCnt,
			nextSoldTok, nextSoldUsd, nextSellCnt,
			nextAvgBuy, nextRealizedPnl, nextVol,
			firstAt, tr.TimestampMs,
		)
		if err != nil {
			return false, err
		}
	}

	// 3. Increment token trade counter & last_trade_at
	_, err = tx.Exec(ctx, `
		UPDATE evm_tokens
		SET trades_total = trades_total + 1,
		    last_trade_at = GREATEST(last_trade_at, $2),
		    updated_at = $3
		WHERE address = $1
	`, tokLow, tr.TimestampMs, time.Now().UnixMilli())
	if err != nil {
		return false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// ComputeTraderAccountingStep is pure & deterministic (unit-tested) for moving-average cost basis + realized PnL.
func ComputeTraderAccountingStep(
	boughtTok, boughtUsd float64, buyCnt int,
	soldTok, soldUsd float64, sellCnt int,
	avgBuy, realizedPnl, totalVol float64,
	side string, amtTok, amtUsd, priceUsd float64,
) (float64, float64, int, float64, float64, int, float64, float64, float64) {
	remBefore := math.Max(0, boughtTok-soldTok)
	totalVol += amtUsd
	if side == "BUY" {
		newRem := remBefore + amtTok
		if newRem > 0 {
			avgBuy = (remBefore*avgBuy + amtUsd) / newRem
		}
		boughtTok += amtTok
		boughtUsd += amtUsd
		buyCnt++
	} else {
		matched := math.Min(amtTok, remBefore)
		if matched > 0 && avgBuy > 0 {
			realizedPnl += (priceUsd - avgBuy) * matched
		}
		soldTok += amtTok
		soldUsd += amtUsd
		sellCnt++
		if boughtTok-soldTok <= 1e-12 {
			avgBuy = 0
		}
	}
	return boughtTok, boughtUsd, buyCnt, soldTok, soldUsd, sellCnt, avgBuy, realizedPnl, totalVol
}

// ApplyTransfer updates exact current holder balances in-place without storing any raw transfer history.
func (s *Store) ApplyTransfer(ctx context.Context, tokenAddr, fromAddr, toAddr string, valueRaw *big.Int, decimals int, tsMs int64, knownPools map[string]bool) error {
	if valueRaw == nil || valueRaw.Sign() <= 0 {
		return nil
	}
	tokLow := strings.ToLower(tokenAddr)
	fromLow := strings.ToLower(fromAddr)
	toLow := strings.ToLower(toAddr)
	valStr := valueRaw.String()
	now := tsMs
	if now <= 0 {
		now = time.Now().UnixMilli()
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// Mint from 0x0 increases totalSupply; burn to 0x0 decreases totalSupply
	if fromLow == ZeroAddress && toLow != ZeroAddress {
		_, _ = tx.Exec(ctx, `
			UPDATE evm_tokens
			SET total_supply_raw = total_supply_raw + $2::numeric,
			    total_supply = (total_supply_raw + $2::numeric)::double precision / POWER(10, decimals),
			    updated_at = $3
			WHERE address = $1
		`, tokLow, valStr, now)
	} else if toLow == ZeroAddress && fromLow != ZeroAddress {
		_, _ = tx.Exec(ctx, `
			UPDATE evm_tokens
			SET total_supply_raw = GREATEST(0, total_supply_raw - $2::numeric),
			    total_supply = GREATEST(0, total_supply_raw - $2::numeric)::double precision / POWER(10, decimals),
			    updated_at = $3
			WHERE address = $1
		`, tokLow, valStr, now)
	}

	if fromLow != ZeroAddress {
		_, err = tx.Exec(ctx, `
			UPDATE evm_holders
			SET balance_raw = GREATEST(0, balance_raw - $3::numeric),
			    balance = GREATEST(0, balance_raw - $3::numeric)::double precision / POWER(10, $4),
			    updated_at = $5
			WHERE token_address = $1 AND holder_address = $2
		`, tokLow, fromLow, valStr, decimals, now)
		if err != nil {
			return err
		}
		_, _ = tx.Exec(ctx, `DELETE FROM evm_holders WHERE token_address = $1 AND holder_address = $2 AND balance_raw <= 0`, tokLow, fromLow)
	}

	if toLow != ZeroAddress {
		isPool := knownPools[toLow]
		_, err = tx.Exec(ctx, `
			INSERT INTO evm_holders (token_address, holder_address, holder_checksum, balance_raw, balance, is_pool, first_seen_at, updated_at)
			VALUES ($1, $2, $3, $4::numeric, ($4::numeric)::double precision / POWER(10, $5), $6, $7, $7)
			ON CONFLICT (token_address, holder_address) DO UPDATE SET
				balance_raw = evm_holders.balance_raw + EXCLUDED.balance_raw,
				balance = (evm_holders.balance_raw + EXCLUDED.balance_raw)::double precision / POWER(10, $5),
				is_pool = evm_holders.is_pool OR EXCLUDED.is_pool,
				updated_at = EXCLUDED.updated_at
		`, tokLow, toLow, toEIP55(toLow), valStr, decimals, isPool, now)
		if err != nil {
			return err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return s.RefreshTokenHolderStats(ctx, tokLow)
}

// UpsertHolderSnapshot stores an exact holder balance during initial one-time Blockscout backfill.
func (s *Store) UpsertHolderSnapshot(ctx context.Context, tokenAddr, holderAddr string, balRaw *big.Int, decimals int, isPool bool) error {
	if balRaw == nil || balRaw.Sign() <= 0 {
		return nil
	}
	tokLow := strings.ToLower(tokenAddr)
	holdLow := strings.ToLower(holderAddr)
	if holdLow == ZeroAddress {
		return nil
	}
	now := time.Now().UnixMilli()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO evm_holders (token_address, holder_address, holder_checksum, balance_raw, balance, is_pool, first_seen_at, updated_at)
		VALUES ($1, $2, $3, $4::numeric, $5, $6, $7, $7)
		ON CONFLICT (token_address, holder_address) DO UPDATE SET
			balance_raw = EXCLUDED.balance_raw,
			balance = EXCLUDED.balance,
			is_pool = evm_holders.is_pool OR EXCLUDED.is_pool,
			updated_at = EXCLUDED.updated_at
	`, tokLow, holdLow, toEIP55(holdLow), balRaw.String(), bigIntToFloat(balRaw, decimals), isPool, now)
	return err
}

func (s *Store) RefreshTokenHolderStats(ctx context.Context, tokenAddr string) error {
	tokLow := strings.ToLower(tokenAddr)
	var totalSupply float64
	if err := s.pool.QueryRow(ctx, `SELECT total_supply FROM evm_tokens WHERE address = $1`, tokLow).Scan(&totalSupply); err != nil {
		return nil
	}
	if totalSupply <= 0 {
		// Fallback to sum of holder balances if totalSupply was missing
		_ = s.pool.QueryRow(ctx, `SELECT COALESCE(SUM(balance), 0) FROM evm_holders WHERE token_address = $1`, tokLow).Scan(&totalSupply)
	}
	if totalSupply > 0 {
		_, _ = s.pool.Exec(ctx, `
			UPDATE evm_holders
			SET share_pct = LEAST(100.0, (balance / $2) * 100.0)
			WHERE token_address = $1
		`, tokLow, totalSupply)
	}

	var holdersCount int
	var top10Pct float64
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM evm_holders WHERE token_address = $1 AND balance_raw > 0`, tokLow).Scan(&holdersCount)
	_ = s.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(share_pct), 0)
		FROM (
			SELECT share_pct FROM evm_holders
			WHERE token_address = $1 AND balance_raw > 0 AND is_pool = FALSE
			ORDER BY balance_raw DESC
			LIMIT 10
		) t
	`, tokLow).Scan(&top10Pct)

	_, err := s.pool.Exec(ctx, `
		UPDATE evm_tokens
		SET holders_count = $2,
		    top10_pct = LEAST(100.0, $3),
		    updated_at = $4
		WHERE address = $1
	`, tokLow, holdersCount, top10Pct, time.Now().UnixMilli())
	return err
}

// RecomputeAllPricing solves 0..2 hop USD prices across all pools, selects each token's canonical
// primary pool strictly by highest liquidity_usd, and refreshes 24h rolling stats.
func (s *Store) RecomputeAllPricing(ctx context.Context, oracle *RefPriceOracle) error {
	tokens, err := s.GetTokenMetaMap(ctx)
	if err != nil {
		return err
	}
	poolsMap, err := s.GetAllPoolsMap(ctx)
	if err != nil {
		return err
	}

	graph := make([]PoolGraphEntry, 0, len(poolsMap))
	for _, p := range poolsMap {
		dec0, dec1 := 18, 18
		if t0, ok := tokens[p.Token0]; ok {
			dec0 = t0.Decimals
		}
		if t1, ok := tokens[p.Token1]; ok {
			dec1 = t1.Decimals
		}
		price0In1 := 0.0
		if p.DexType == "UNIV3" && p.SqrtPriceX96 != "" {
			if bi, ok := new(big.Int).SetString(p.SqrtPriceX96, 10); ok {
				price0In1 = sqrtPriceX96ToPrice(bi, dec0, dec1)
			}
		} else if p.Reserve0 > 0 && p.Reserve1 > 0 {
			price0In1 = p.Reserve1 / p.Reserve0
		}
		graph = append(graph, PoolGraphEntry{
			Address:   p.Address,
			DexType:   p.DexType,
			Token0:    p.Token0,
			Token1:    p.Token1,
			Dec0:      dec0,
			Dec1:      dec1,
			Reserve0:  p.Reserve0,
			Reserve1:  p.Reserve1,
			SqrtPrice: p.SqrtPriceX96,
			Price0In1: price0In1,
		})
	}

	tokenUSD, poolLiqUSD := SolveTokenUSDPrices(oracle, graph)
	// Ensure base quote tokens always carry their live reference price even without pools
	for addr := range tokens {
		if px, ok := oracle.BaseAssetUSD(addr); ok {
			tokenUSD[addr] = px
		}
	}

	now := time.Now().UnixMilli()
	since24h := now - 24*3600*1000

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	// 1. Update every pool's derived prices & liquidity_usd
	type bestPoolInfo struct {
		poolAddr    string
		liqUsd      float64
		priceQuote  float64
		quoteSymbol string
	}
	primaryByToken := make(map[string]bestPoolInfo)

	for _, g := range graph {
		liq := poolLiqUSD[g.Address]
		px0 := tokenUSD[g.Token0]
		px1 := tokenUSD[g.Token1]
		var p0Ptr, p1Ptr *float64
		if px0 > 0 {
			v := px0
			p0Ptr = &v
		}
		if px1 > 0 {
			v := px1
			p1Ptr = &v
		}
		_, err = tx.Exec(ctx, `
			UPDATE evm_pools
			SET price0_usd = $2, price1_usd = $3, liquidity_usd = $4, updated_at = $5
			WHERE address = $1
		`, g.Address, p0Ptr, p1Ptr, liq, now)
		if err != nil {
			return err
		}

		// Candidate primary pool for token0 (quoted in token1)
		sym0 := tokens[g.Token0].Symbol
		sym1 := tokens[g.Token1].Symbol
		if prev, ok := primaryByToken[g.Token0]; !ok || liq > prev.liqUsd {
			primaryByToken[g.Token0] = bestPoolInfo{
				poolAddr:    g.Address,
				liqUsd:      liq,
				priceQuote:  g.Price0In1,
				quoteSymbol: sym1,
			}
		}
		// Candidate primary pool for token1 (quoted in token0)
		inv := 0.0
		if g.Price0In1 > 0 {
			inv = 1.0 / g.Price0In1
		}
		if prev, ok := primaryByToken[g.Token1]; !ok || liq > prev.liqUsd {
			primaryByToken[g.Token1] = bestPoolInfo{
				poolAddr:    g.Address,
				liqUsd:      liq,
				priceQuote:  inv,
				quoteSymbol: sym0,
			}
		}
	}

	// 2. Update every token's canonical price, market cap, liquidity, and 24h rolling window
	for addr, tok := range tokens {
		px := tokenUSD[addr]
		var pxPtr, mcapPtr, pqPtr *float64
		if px > 0 {
			v := px
			pxPtr = &v
			if tok.TotalSupply > 0 {
				mc := px * tok.TotalSupply
				mcapPtr = &mc
			}
		}
		best := primaryByToken[addr]
		if best.priceQuote > 0 {
			v := best.priceQuote
			pqPtr = &v
		}

		var vol24 float64
		var buys24, sells24 int
		_ = tx.QueryRow(ctx, `
			SELECT COALESCE(SUM(amount_usd), 0),
			       COALESCE(SUM(CASE WHEN side = 'BUY' THEN 1 ELSE 0 END), 0),
			       COALESCE(SUM(CASE WHEN side = 'SELL' THEN 1 ELSE 0 END), 0)
			FROM evm_trades
			WHERE token_address = $1 AND timestamp_ms >= $2
		`, addr, since24h).Scan(&vol24, &buys24, &sells24)

		change24 := 0.0
		if px > 0 {
			var refPrice float64
			// Anchor 24h change against the price at/before 24h ago, or the earliest trade in the 24h window
			qErr := tx.QueryRow(ctx, `
				SELECT price_usd FROM evm_trades
				WHERE token_address = $1 AND timestamp_ms <= $2
				ORDER BY timestamp_ms DESC LIMIT 1
			`, addr, since24h).Scan(&refPrice)
			if qErr != nil || refPrice <= 0 {
				_ = tx.QueryRow(ctx, `
					SELECT price_usd FROM evm_trades
					WHERE token_address = $1 AND timestamp_ms >= $2
					ORDER BY timestamp_ms ASC LIMIT 1
				`, addr, since24h).Scan(&refPrice)
			}
			if refPrice > 0 {
				change24 = ((px - refPrice) / refPrice) * 100.0
			}
		}

		_, err = tx.Exec(ctx, `
			UPDATE evm_tokens
			SET primary_pool = $2,
			    price_usd = $3,
			    price_quote = $4,
			    quote_symbol = $5,
			    market_cap_usd = $6,
			    liquidity_usd = $7,
			    volume_24h_usd = $8,
			    buys_24h = $9,
			    sells_24h = $10,
			    change_24h_pct = $11,
			    updated_at = $12
			WHERE address = $1
		`, addr, best.poolAddr, pxPtr, pqPtr, best.quoteSymbol, mcapPtr, best.liqUsd, vol24, buys24, sells24, change24, now)
		if err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

// --- Read Queries for API ---

func (s *Store) Counts(ctx context.Context) (tokens, pools, trades int) {
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM evm_tokens`).Scan(&tokens)
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM evm_pools`).Scan(&pools)
	_ = s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM evm_trades`).Scan(&trades)
	return
}

func (s *Store) ListTokens(ctx context.Context, search, sortBy string) ([]TokenView, error) {
	orderClause := "ORDER BY (liquidity_usd > 0) DESC, liquidity_usd DESC, trades_total DESC, holders_count DESC, symbol ASC"
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "volume":
		orderClause = "ORDER BY volume_24h_usd DESC, liquidity_usd DESC, holders_count DESC"
	case "mcap":
		orderClause = "ORDER BY COALESCE(market_cap_usd, 0) DESC, liquidity_usd DESC, holders_count DESC"
	case "holders":
		orderClause = "ORDER BY holders_count DESC, liquidity_usd DESC"
	case "trades":
		orderClause = "ORDER BY trades_total DESC, liquidity_usd DESC"
	}

	args := []any{}
	where := ""
	if q := strings.TrimSpace(search); q != "" {
		where = "WHERE LOWER(symbol) LIKE $1 OR LOWER(name) LIKE $1 OR LOWER(address) LIKE $1"
		args = append(args, "%"+strings.ToLower(q)+"%")
	}

	query := fmt.Sprintf(`
		SELECT address_checksum, symbol, name, decimals, total_supply, primary_pool,
		       price_usd, price_quote, quote_symbol, market_cap_usd, liquidity_usd,
		       change_24h_pct, volume_24h_usd, buys_24h, sells_24h, trades_total,
		       holders_count, top10_pct, is_quote_asset, created_block, created_at, last_trade_at
		FROM evm_tokens
		%s
		%s
	`, where, orderClause)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TokenView, 0, 32)
	for rows.Next() {
		var t TokenView
		if err := rows.Scan(
			&t.Address, &t.Symbol, &t.Name, &t.Decimals, &t.TotalSupply, &t.PrimaryPool,
			&t.PriceUsd, &t.PriceQuote, &t.QuoteSymbol, &t.MarketCapUsd, &t.LiquidityUsd,
			&t.Change24hPct, &t.Volume24hUsd, &t.Buys24h, &t.Sells24h, &t.TradesTotal,
			&t.HoldersCount, &t.Top10Pct, &t.IsQuoteAsset, &t.CreatedBlock, &t.CreatedAt, &t.LastTradeAt,
		); err != nil {
			return nil, err
		}
		if t.PrimaryPool != "" {
			t.PrimaryPool = toEIP55(t.PrimaryPool)
		}
		t.ExplorerURL = s.cfg.EvmExplorerURL + "/token/" + t.Address
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetTokenDetail(ctx context.Context, addrOrSym string) (*TokenDetailView, error) {
	q := strings.ToLower(strings.TrimSpace(addrOrSym))
	var t TokenView
	var lowAddr string
	err := s.pool.QueryRow(ctx, `
		SELECT address, address_checksum, symbol, name, decimals, total_supply, primary_pool,
		       price_usd, price_quote, quote_symbol, market_cap_usd, liquidity_usd,
		       change_24h_pct, volume_24h_usd, buys_24h, sells_24h, trades_total,
		       holders_count, top10_pct, is_quote_asset, created_block, created_at, last_trade_at
		FROM evm_tokens
		WHERE address = $1 OR LOWER(symbol) = $1
		ORDER BY (address = $1) DESC, liquidity_usd DESC
		LIMIT 1
	`, q).Scan(
		&lowAddr, &t.Address, &t.Symbol, &t.Name, &t.Decimals, &t.TotalSupply, &t.PrimaryPool,
		&t.PriceUsd, &t.PriceQuote, &t.QuoteSymbol, &t.MarketCapUsd, &t.LiquidityUsd,
		&t.Change24hPct, &t.Volume24hUsd, &t.Buys24h, &t.Sells24h, &t.TradesTotal,
		&t.HoldersCount, &t.Top10Pct, &t.IsQuoteAsset, &t.CreatedBlock, &t.CreatedAt, &t.LastTradeAt,
	)
	if err != nil {
		return nil, err
	}
	if t.PrimaryPool != "" {
		t.PrimaryPool = toEIP55(t.PrimaryPool)
	}
	t.ExplorerURL = s.cfg.EvmExplorerURL + "/token/" + t.Address

	rows, err := s.pool.Query(ctx, `
		SELECT p.address_checksum, p.dex_type, p.factory,
		       p.token0, COALESCE(t0.symbol, ''),
		       p.token1, COALESCE(t1.symbol, ''),
		       p.fee_bps, p.reserve0, p.reserve1, p.liquidity_usd, p.price0_usd, p.price1_usd
		FROM evm_pools p
		LEFT JOIN evm_tokens t0 ON t0.address = p.token0
		LEFT JOIN evm_tokens t1 ON t1.address = p.token1
		WHERE p.token0 = $1 OR p.token1 = $1
		ORDER BY p.liquidity_usd DESC
	`, lowAddr)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	pools := make([]PoolView, 0, 4)
	for rows.Next() {
		var pv PoolView
		if err := rows.Scan(
			&pv.Address, &pv.DexType, &pv.Factory,
			&pv.Token0, &pv.Token0Symbol,
			&pv.Token1, &pv.Token1Symbol,
			&pv.FeeBps, &pv.Reserve0, &pv.Reserve1, &pv.LiquidityUsd, &pv.Price0Usd, &pv.Price1Usd,
		); err != nil {
			return nil, err
		}
		pv.Token0 = toEIP55(pv.Token0)
		pv.Token1 = toEIP55(pv.Token1)
		if pv.Factory != "" {
			pv.Factory = toEIP55(pv.Factory)
		}
		pv.ExplorerURL = s.cfg.EvmExplorerURL + "/address/" + pv.Address
		pools = append(pools, pv)
	}
	return &TokenDetailView{Token: t, Pools: pools}, nil
}

func (s *Store) ResolveTokenAddress(ctx context.Context, addrOrSym string) (string, error) {
	q := strings.ToLower(strings.TrimSpace(addrOrSym))
	var addr string
	err := s.pool.QueryRow(ctx, `
		SELECT address FROM evm_tokens
		WHERE address = $1 OR LOWER(symbol) = $1
		ORDER BY (address = $1) DESC, liquidity_usd DESC
		LIMIT 1
	`, q).Scan(&addr)
	return addr, err
}

func (s *Store) GetTokenTrades(ctx context.Context, tokenAddr string, limit int) ([]TradeView, error) {
	if limit <= 0 || limit > 300 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `
		SELECT tx_hash, log_index, block_number, timestamp_ms,
		       pool_address, token_address, quote_symbol,
		       side, trader, amount_token, amount_quote, amount_usd, price_usd, price_quote
		FROM evm_trades
		WHERE token_address = $1
		ORDER BY timestamp_ms DESC, log_index DESC
		LIMIT $2
	`, strings.ToLower(tokenAddr), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TradeView, 0, limit)
	for rows.Next() {
		var tr TradeView
		if err := rows.Scan(
			&tr.TxHash, &tr.LogIndex, &tr.BlockNumber, &tr.Timestamp,
			&tr.PoolAddress, &tr.TokenAddress, &tr.QuoteSymbol,
			&tr.Side, &tr.Trader, &tr.AmountToken, &tr.AmountQuote, &tr.AmountUsd, &tr.PriceUsd, &tr.PriceQuote,
		); err != nil {
			return nil, err
		}
		tr.ID = fmt.Sprintf("%s:%d", tr.TxHash, tr.LogIndex)
		tr.PoolAddress = toEIP55(tr.PoolAddress)
		tr.TokenAddress = toEIP55(tr.TokenAddress)
		tr.Trader = toEIP55(tr.Trader)
		tr.ExplorerURL = s.cfg.EvmExplorerURL + "/tx/" + tr.TxHash
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (s *Store) GetTokenCandles(ctx context.Context, tokenAddr, tf string, limit int) ([]CandleView, error) {
	return s.GetTokenCandlesBefore(ctx, tokenAddr, tf, limit, 0)
}

func (s *Store) GetTokenCandlesBefore(ctx context.Context, tokenAddr, tf string, limit int, endTsMs int64) ([]CandleView, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	valid := false
	for _, item := range SupportedCandleTFs {
		if item.Name == tf {
			valid = true
			break
		}
	}
	if !valid {
		tf = "15m"
	}

	var (
		rows pgx.Rows
		err  error
	)
	if endTsMs > 0 {
		rows, err = s.pool.Query(ctx, `
			SELECT bucket_ms, open, high, low, close, volume_usd, trades
			FROM (
				SELECT bucket_ms, open, high, low, close, volume_usd, trades
				FROM evm_candles
				WHERE token_address = $1 AND tf = $2 AND bucket_ms < $4
				ORDER BY bucket_ms DESC
				LIMIT $3
			) sub
			ORDER BY bucket_ms ASC
		`, strings.ToLower(tokenAddr), tf, limit, endTsMs)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT bucket_ms, open, high, low, close, volume_usd, trades
			FROM (
				SELECT bucket_ms, open, high, low, close, volume_usd, trades
				FROM evm_candles
				WHERE token_address = $1 AND tf = $2
				ORDER BY bucket_ms DESC
				LIMIT $3
			) sub
			ORDER BY bucket_ms ASC
		`, strings.ToLower(tokenAddr), tf, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]CandleView, 0, 128)
	for rows.Next() {
		var c CandleView
		if err := rows.Scan(&c.T, &c.O, &c.H, &c.L, &c.C, &c.V, &c.N); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetTokenHolders(ctx context.Context, tokenAddr string, limit int) ([]HolderView, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT holder_checksum, balance, share_pct, is_pool
		FROM evm_holders
		WHERE token_address = $1 AND balance_raw > 0
		ORDER BY balance_raw DESC
		LIMIT $2
	`, strings.ToLower(tokenAddr), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]HolderView, 0, limit)
	rank := 1
	for rows.Next() {
		var h HolderView
		if err := rows.Scan(&h.Address, &h.Balance, &h.SharePct, &h.IsPool); err != nil {
			return nil, err
		}
		h.Rank = rank
		h.ExplorerURL = s.cfg.EvmExplorerURL + "/address/" + h.Address
		out = append(out, h)
		rank++
	}
	return out, rows.Err()
}

func (s *Store) GetTokenTraders(ctx context.Context, tokenAddr, sortBy string, limit int) ([]TraderView, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	tokLow := strings.ToLower(tokenAddr)
	var livePricePtr *float64
	_ = s.pool.QueryRow(ctx, `SELECT price_usd FROM evm_tokens WHERE address = $1`, tokLow).Scan(&livePricePtr)
	livePrice := 0.0
	if livePricePtr != nil && *livePricePtr > 0 {
		livePrice = *livePricePtr
	}

	orderClause := "ORDER BY (realized_pnl_usd + CASE WHEN $2 > 0 AND avg_buy_price_usd > 0 AND bought_tokens > sold_tokens THEN ($2 - avg_buy_price_usd) * (bought_tokens - sold_tokens) ELSE 0 END) DESC, total_volume_usd DESC"
	if strings.EqualFold(sortBy, "volume") {
		orderClause = "ORDER BY total_volume_usd DESC"
	}

	query := fmt.Sprintf(`
		SELECT trader_checksum, bought_tokens, bought_usd, buy_count,
		       sold_tokens, sold_usd, sell_count, avg_buy_price_usd,
		       realized_pnl_usd, total_volume_usd, last_trade_at
		FROM evm_token_traders
		WHERE token_address = $1
		%s
		LIMIT $3
	`, orderClause)

	rows, err := s.pool.Query(ctx, query, tokLow, livePrice, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TraderView, 0, limit)
	rank := 1
	for rows.Next() {
		var tr TraderView
		if err := rows.Scan(
			&tr.Address, &tr.BoughtTokens, &tr.BoughtUsd, &tr.BuyCount,
			&tr.SoldTokens, &tr.SoldUsd, &tr.SellCount, &tr.AvgBuyPriceUsd,
			&tr.RealizedPnlUsd, &tr.TotalVolumeUsd, &tr.LastTradeAt,
		); err != nil {
			return nil, err
		}
		tr.Rank = rank
		tr.RemainingTokens = math.Max(0, tr.BoughtTokens-tr.SoldTokens)
		if livePrice > 0 && tr.AvgBuyPriceUsd > 0 && tr.RemainingTokens > 0 {
			tr.UnrealizedPnlUsd = (livePrice - tr.AvgBuyPriceUsd) * tr.RemainingTokens
		}
		tr.TotalPnlUsd = tr.RealizedPnlUsd + tr.UnrealizedPnlUsd
		tr.ExplorerURL = s.cfg.EvmExplorerURL + "/address/" + tr.Address
		out = append(out, tr)
		rank++
	}
	return out, rows.Err()
}
