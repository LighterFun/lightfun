-- LightFun Backend-First EVM Indexer Schema (PostgreSQL 17)
-- Strict projection-only storage: ZERO raw blocks, ZERO raw tx archive, ZERO raw transfer archive.

CREATE TABLE IF NOT EXISTS evm_indexer_state (
    id                INTEGER PRIMARY KEY CHECK (id = 1),
    chain_id          BIGINT NOT NULL,
    last_block_number BIGINT NOT NULL DEFAULT 0,
    last_block_hash   TEXT NOT NULL DEFAULT '',
    last_block_time   BIGINT NOT NULL DEFAULT 0,
    backfilled        BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at        BIGINT NOT NULL DEFAULT 0
);

-- Compact reorg safety window (pruned to last 128 blocks automatically)
CREATE TABLE IF NOT EXISTS evm_block_headers_recent (
    block_number BIGINT PRIMARY KEY,
    block_hash   TEXT NOT NULL,
    parent_hash  TEXT NOT NULL,
    timestamp_ms BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS evm_tokens (
    address          TEXT PRIMARY KEY,
    address_checksum TEXT NOT NULL,
    symbol           TEXT NOT NULL,
    name             TEXT NOT NULL,
    decimals         INTEGER NOT NULL DEFAULT 18,
    total_supply_raw NUMERIC(78, 0) NOT NULL DEFAULT 0,
    total_supply     DOUBLE PRECISION NOT NULL DEFAULT 0,
    primary_pool     TEXT NOT NULL DEFAULT '',
    price_usd        DOUBLE PRECISION,
    price_quote      DOUBLE PRECISION,
    quote_symbol     TEXT NOT NULL DEFAULT '',
    market_cap_usd   DOUBLE PRECISION,
    liquidity_usd    DOUBLE PRECISION NOT NULL DEFAULT 0,
    change_24h_pct   DOUBLE PRECISION NOT NULL DEFAULT 0,
    volume_24h_usd   DOUBLE PRECISION NOT NULL DEFAULT 0,
    buys_24h         INTEGER NOT NULL DEFAULT 0,
    sells_24h        INTEGER NOT NULL DEFAULT 0,
    trades_total     INTEGER NOT NULL DEFAULT 0,
    holders_count    INTEGER NOT NULL DEFAULT 0,
    top10_pct        DOUBLE PRECISION NOT NULL DEFAULT 0,
    is_quote_asset   BOOLEAN NOT NULL DEFAULT FALSE,
    created_block    BIGINT NOT NULL DEFAULT 0,
    created_at       BIGINT NOT NULL DEFAULT 0,
    last_trade_at    BIGINT NOT NULL DEFAULT 0,
    updated_at       BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_evm_tokens_liq ON evm_tokens (liquidity_usd DESC, holders_count DESC);
CREATE INDEX IF NOT EXISTS idx_evm_tokens_vol ON evm_tokens (volume_24h_usd DESC);

CREATE TABLE IF NOT EXISTS evm_pools (
    address         TEXT PRIMARY KEY,
    address_checksum TEXT NOT NULL,
    dex_type        TEXT NOT NULL,
    factory         TEXT NOT NULL DEFAULT '',
    token0          TEXT NOT NULL,
    token1          TEXT NOT NULL,
    fee_bps         INTEGER NOT NULL DEFAULT 30,
    reserve0_raw    NUMERIC(78, 0) NOT NULL DEFAULT 0,
    reserve1_raw    NUMERIC(78, 0) NOT NULL DEFAULT 0,
    reserve0        DOUBLE PRECISION NOT NULL DEFAULT 0,
    reserve1        DOUBLE PRECISION NOT NULL DEFAULT 0,
    sqrt_price_x96  TEXT NOT NULL DEFAULT '',
    tick            INTEGER NOT NULL DEFAULT 0,
    liquidity_raw   NUMERIC(78, 0) NOT NULL DEFAULT 0,
    price0_usd      DOUBLE PRECISION,
    price1_usd      DOUBLE PRECISION,
    liquidity_usd   DOUBLE PRECISION NOT NULL DEFAULT 0,
    created_block   BIGINT NOT NULL DEFAULT 0,
    updated_at      BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_evm_pools_token0 ON evm_pools (token0);
CREATE INDEX IF NOT EXISTS idx_evm_pools_token1 ON evm_pools (token1);

CREATE TABLE IF NOT EXISTS evm_trades (
    tx_hash       TEXT NOT NULL,
    log_index     INTEGER NOT NULL,
    block_number  BIGINT NOT NULL,
    timestamp_ms  BIGINT NOT NULL,
    pool_address  TEXT NOT NULL,
    token_address TEXT NOT NULL,
    quote_address TEXT NOT NULL,
    quote_symbol  TEXT NOT NULL,
    side          TEXT NOT NULL,
    trader        TEXT NOT NULL,
    amount_token  DOUBLE PRECISION NOT NULL,
    amount_quote  DOUBLE PRECISION NOT NULL,
    amount_usd    DOUBLE PRECISION NOT NULL,
    price_usd     DOUBLE PRECISION NOT NULL,
    price_quote   DOUBLE PRECISION NOT NULL,
    PRIMARY KEY (tx_hash, log_index)
);

CREATE INDEX IF NOT EXISTS idx_evm_trades_token_time ON evm_trades (token_address, timestamp_ms DESC);
CREATE INDEX IF NOT EXISTS idx_evm_trades_trader_time ON evm_trades (trader, timestamp_ms DESC);
CREATE INDEX IF NOT EXISTS idx_evm_trades_block ON evm_trades (block_number DESC);

CREATE TABLE IF NOT EXISTS evm_candles (
    token_address TEXT NOT NULL,
    tf            TEXT NOT NULL,
    bucket_ms     BIGINT NOT NULL,
    open          DOUBLE PRECISION NOT NULL,
    high          DOUBLE PRECISION NOT NULL,
    low           DOUBLE PRECISION NOT NULL,
    close         DOUBLE PRECISION NOT NULL,
    volume_usd    DOUBLE PRECISION NOT NULL DEFAULT 0,
    trades        INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (token_address, tf, bucket_ms)
);

CREATE INDEX IF NOT EXISTS idx_evm_candles_lookup ON evm_candles (token_address, tf, bucket_ms DESC);

-- Exact current holder balances (zero balances removed on Transfer; no eternal raw transfer archive)
CREATE TABLE IF NOT EXISTS evm_holders (
    token_address   TEXT NOT NULL,
    holder_address  TEXT NOT NULL,
    holder_checksum TEXT NOT NULL,
    balance_raw     NUMERIC(78, 0) NOT NULL DEFAULT 0,
    balance         DOUBLE PRECISION NOT NULL DEFAULT 0,
    share_pct       DOUBLE PRECISION NOT NULL DEFAULT 0,
    is_pool         BOOLEAN NOT NULL DEFAULT FALSE,
    first_seen_at   BIGINT NOT NULL DEFAULT 0,
    updated_at      BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (token_address, holder_address)
);

CREATE INDEX IF NOT EXISTS idx_evm_holders_rank ON evm_holders (token_address, balance_raw DESC);

-- Incremental per-token trader accounting (unrealized PnL computed dynamically from live token price)
CREATE TABLE IF NOT EXISTS evm_token_traders (
    token_address     TEXT NOT NULL,
    trader_address    TEXT NOT NULL,
    trader_checksum   TEXT NOT NULL,
    bought_tokens     DOUBLE PRECISION NOT NULL DEFAULT 0,
    bought_usd        DOUBLE PRECISION NOT NULL DEFAULT 0,
    buy_count         INTEGER NOT NULL DEFAULT 0,
    sold_tokens       DOUBLE PRECISION NOT NULL DEFAULT 0,
    sold_usd          DOUBLE PRECISION NOT NULL DEFAULT 0,
    sell_count        INTEGER NOT NULL DEFAULT 0,
    avg_buy_price_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
    realized_pnl_usd  DOUBLE PRECISION NOT NULL DEFAULT 0,
    total_volume_usd  DOUBLE PRECISION NOT NULL DEFAULT 0,
    first_trade_at    BIGINT NOT NULL DEFAULT 0,
    last_trade_at     BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (token_address, trader_address)
);

CREATE INDEX IF NOT EXISTS idx_evm_traders_pnl ON evm_token_traders (token_address, realized_pnl_usd DESC);
CREATE INDEX IF NOT EXISTS idx_evm_traders_vol ON evm_token_traders (token_address, total_volume_usd DESC);
