package main

import (
	"database/sql"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func OpenDB(dbPath string) (*sql.DB, error) {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	pragmas := `
		PRAGMA journal_mode=WAL;
		PRAGMA synchronous=NORMAL;
		PRAGMA busy_timeout=5000;
		PRAGMA cache_size=-65536;
		PRAGMA temp_store=MEMORY;
		PRAGMA mmap_size=268435456;
	`
	if _, err := db.Exec(pragmas); err != nil {
		_ = db.Close()
		return nil, err
	}

	schema := `
	CREATE TABLE IF NOT EXISTS launches (
		id TEXT PRIMARY KEY,
		mode TEXT NOT NULL,
		name TEXT NOT NULL,
		symbol TEXT NOT NULL,
		description TEXT NOT NULL,
		image_url TEXT,
		website TEXT,
		twitter TEXT,
		creator_address TEXT NOT NULL,
		evm_token_address TEXT NOT NULL,
		curve_contract_address TEXT NOT NULL,
		chain_id INTEGER NOT NULL,
		total_supply REAL NOT NULL,
		circulating_supply REAL NOT NULL,
		virtual_usdc_reserve REAL NOT NULL,
		virtual_token_reserve REAL NOT NULL,
		real_usdc_reserve REAL NOT NULL,
		graduation_target_usdc REAL NOT NULL,
		graduated INTEGER NOT NULL DEFAULT 0,
		price_usdc REAL NOT NULL,
		market_cap_usdc REAL NOT NULL,
		volume_24h_usdc REAL NOT NULL DEFAULT 0,
		trades_count INTEGER NOT NULL DEFAULT 0,
		holders_count INTEGER NOT NULL DEFAULT 0,
		fee_split_json TEXT NOT NULL,
		perp_backing_json TEXT,
		spot_rewards_json TEXT,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_launches_mode ON launches(mode);
	CREATE INDEX IF NOT EXISTS idx_launches_created ON launches(created_at DESC);

	CREATE TABLE IF NOT EXISTS trades (
		id TEXT PRIMARY KEY,
		launch_id TEXT NOT NULL,
		trader_address TEXT NOT NULL,
		side TEXT NOT NULL,
		usdc_amount REAL NOT NULL,
		token_amount REAL NOT NULL,
		price_usdc REAL NOT NULL,
		fee_total_usdc REAL NOT NULL,
		fee_backing_or_rewards_usdc REAL NOT NULL,
		fee_creator_usdc REAL NOT NULL,
		fee_protocol_usdc REAL NOT NULL,
		tx_hash TEXT NOT NULL,
		interop_status TEXT NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_trades_launch ON trades(launch_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_trades_trader ON trades(LOWER(trader_address), created_at DESC);

	CREATE TABLE IF NOT EXISTS holders (
		launch_id TEXT NOT NULL,
		address TEXT NOT NULL,
		balance REAL NOT NULL DEFAULT 0,
		reward_debt_usdc REAL NOT NULL DEFAULT 0,
		unclaimed_reward_usdc REAL NOT NULL DEFAULT 0,
		total_claimed_usdc REAL NOT NULL DEFAULT 0,
		held_since INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (launch_id, address)
	);
	CREATE INDEX IF NOT EXISTS idx_holders_address ON holders(LOWER(address));

	CREATE TABLE IF NOT EXISTS price_points (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		launch_id TEXT NOT NULL,
		ts INTEGER NOT NULL,
		price_usdc REAL NOT NULL,
		volume_usdc REAL NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_price_points_launch ON price_points(launch_id, ts ASC);

	CREATE TABLE IF NOT EXISTS wallet_balances (
		address TEXT PRIMARY KEY,
		core_usdc REAL NOT NULL DEFAULT 0,
		evm_usdc REAL NOT NULL DEFAULT 0,
		faucet_last_at INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS bridge_transfers (
		id TEXT PRIMARY KEY,
		address TEXT NOT NULL,
		from_realm TEXT NOT NULL,
		to_realm TEXT NOT NULL,
		amount_usdc REAL NOT NULL,
		tx_hash TEXT NOT NULL,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_bridge_address ON bridge_transfers(LOWER(address), created_at DESC);

	CREATE TABLE IF NOT EXISTS tg_users (
		telegram_id INTEGER PRIMARY KEY,
		username TEXT NOT NULL DEFAULT '',
		first_name TEXT NOT NULL DEFAULT '',
		active_wallet_id TEXT NOT NULL DEFAULT '',
		slippage_bps INTEGER NOT NULL DEFAULT 1000,
		turbo_mode INTEGER NOT NULL DEFAULT 1,
		buy_presets_json TEXT NOT NULL DEFAULT '[50,250]',
		sell_presets_json TEXT NOT NULL DEFAULT '[50,100]',
		alerts_new_launches INTEGER NOT NULL DEFAULT 0,
		alerts_rewards INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS tg_wallets (
		id TEXT PRIMARY KEY,
		telegram_id INTEGER NOT NULL,
		label TEXT NOT NULL,
		address TEXT NOT NULL,
		enc_privkey TEXT NOT NULL DEFAULT '',
		is_watch_only INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_tg_wallets_user ON tg_wallets(telegram_id, created_at ASC);
	CREATE INDEX IF NOT EXISTS idx_tg_wallets_addr ON tg_wallets(LOWER(address));

	CREATE TABLE IF NOT EXISTS limit_orders (
		id TEXT PRIMARY KEY,
		telegram_id INTEGER NOT NULL DEFAULT 0,
		trader_address TEXT NOT NULL,
		launch_id TEXT NOT NULL,
		order_type TEXT NOT NULL,
		trigger_price_usdc REAL NOT NULL,
		trigger_mcap_usdc REAL NOT NULL,
		amount_usdc REAL NOT NULL DEFAULT 0,
		sell_pct REAL NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'OPEN',
		tx_hash TEXT NOT NULL DEFAULT '',
		filled_price_usdc REAL NOT NULL DEFAULT 0,
		error_msg TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_limit_orders_open ON limit_orders(status, launch_id);
	CREATE INDEX IF NOT EXISTS idx_limit_orders_addr ON limit_orders(LOWER(trader_address), created_at DESC);

	CREATE TABLE IF NOT EXISTS price_alerts (
		id TEXT PRIMARY KEY,
		telegram_id INTEGER NOT NULL,
		launch_id TEXT NOT NULL,
		direction TEXT NOT NULL,
		target_mcap_usdc REAL NOT NULL,
		active INTEGER NOT NULL DEFAULT 1,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_price_alerts_active ON price_alerts(active, launch_id);

	CREATE TABLE IF NOT EXISTS lighter_candles (
		market_id INTEGER NOT NULL,
		tf TEXT NOT NULL,
		ts INTEGER NOT NULL,
		o REAL NOT NULL,
		h REAL NOT NULL,
		l REAL NOT NULL,
		c REAL NOT NULL,
		v REAL NOT NULL,
		q REAL NOT NULL,
		PRIMARY KEY (market_id, tf, ts)
	) WITHOUT ROWID;

	CREATE TABLE IF NOT EXISTS lighter_candle_sync (
		market_id INTEGER NOT NULL,
		tf TEXT NOT NULL,
		earliest_ts INTEGER NOT NULL DEFAULT 0,
		latest_ts INTEGER NOT NULL DEFAULT 0,
		backfill_done INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (market_id, tf)
	) WITHOUT ROWID;

	CREATE TABLE IF NOT EXISTS lighter_api_keys (
		address TEXT PRIMARY KEY,
		account_index INTEGER NOT NULL DEFAULT 0,
		api_key_index INTEGER NOT NULL DEFAULT 3,
		enc_api_privkey TEXT NOT NULL,
		api_pubkey TEXT NOT NULL,
		registered INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS web_lighter_sessions (
		address TEXT PRIMARY KEY,
		account_index INTEGER NOT NULL DEFAULT 0,
		api_key_index INTEGER NOT NULL DEFAULT 5,
		enc_api_privkey TEXT NOT NULL,
		api_pubkey TEXT NOT NULL,
		registered INTEGER NOT NULL DEFAULT 0,
		referral_applied INTEGER NOT NULL DEFAULT 0,
		referral_code TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS core_orders (
		id TEXT PRIMARY KEY,
		address TEXT NOT NULL,
		market_id INTEGER NOT NULL,
		symbol TEXT NOT NULL,
		market_kind TEXT NOT NULL,
		side TEXT NOT NULL,
		order_type TEXT NOT NULL,
		size_base REAL NOT NULL,
		price REAL NOT NULL,
		notional_usd REAL NOT NULL,
		leverage REAL NOT NULL DEFAULT 1,
		execution_mode TEXT NOT NULL,
		status TEXT NOT NULL,
		tx_hash TEXT NOT NULL,
		error_msg TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_core_orders_addr ON core_orders(LOWER(address), created_at DESC);

	CREATE TABLE IF NOT EXISTS core_tp_sl_orders (
		id TEXT PRIMARY KEY,
		address TEXT NOT NULL,
		market_id INTEGER NOT NULL,
		symbol TEXT NOT NULL,
		order_kind TEXT NOT NULL,
		client_order_index INTEGER NOT NULL,
		trigger_price REAL NOT NULL,
		size_base REAL NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'ACTIVE',
		tx_hash TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_core_tpsl_active ON core_tp_sl_orders(LOWER(address), market_id, status);

	CREATE TABLE IF NOT EXISTS core_positions (
		address TEXT NOT NULL,
		market_id INTEGER NOT NULL,
		symbol TEXT NOT NULL,
		market_kind TEXT NOT NULL,
		side TEXT NOT NULL,
		size_base REAL NOT NULL,
		entry_price REAL NOT NULL,
		margin_usd REAL NOT NULL,
		leverage REAL NOT NULL DEFAULT 1,
		execution_mode TEXT NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (address, market_id, market_kind)
	) WITHOUT ROWID;

	CREATE TABLE IF NOT EXISTS tg_custom_emoji_packs (
		namespace TEXT NOT NULL,
		sequence INTEGER NOT NULL,
		pack_name TEXT NOT NULL UNIQUE,
		title TEXT NOT NULL,
		sticker_count INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'open',
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (namespace, sequence)
	);

	CREATE TABLE IF NOT EXISTS tg_custom_emojis (
		namespace TEXT NOT NULL,
		entity_key TEXT NOT NULL,
		source_url TEXT NOT NULL,
		source_sha256 TEXT NOT NULL DEFAULT '',
		pack_name TEXT NOT NULL,
		file_id TEXT NOT NULL,
		file_unique_id TEXT NOT NULL DEFAULT '',
		custom_emoji_id TEXT NOT NULL,
		fallback_emoji TEXT NOT NULL DEFAULT '🪙',
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (namespace, entity_key)
	);
	CREATE INDEX IF NOT EXISTS idx_tg_custom_emojis_sha ON tg_custom_emojis(namespace, source_sha256);

	CREATE TABLE IF NOT EXISTS tg_photo_cache (
		sha256 TEXT PRIMARY KEY,
		file_id TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	) WITHOUT ROWID;

	CREATE TABLE IF NOT EXISTS bridge_deposit_watches (
		address TEXT PRIMARY KEY,
		telegram_id INTEGER NOT NULL DEFAULT 0,
		wallet_label TEXT NOT NULL DEFAULT '',
		dest_balance TEXT NOT NULL DEFAULT 'Perps',
		intent_address TEXT NOT NULL DEFAULT '',
		last_seeded_at INTEGER NOT NULL DEFAULT 0,
		boost_until INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL
	) WITHOUT ROWID;

	CREATE TABLE IF NOT EXISTS bridge_deposits_notified (
		bridge_id INTEGER PRIMARY KEY,
		address TEXT NOT NULL,
		amount_usdc REAL NOT NULL DEFAULT 0,
		source_network TEXT NOT NULL DEFAULT '',
		notified_at INTEGER NOT NULL
	) WITHOUT ROWID;

	CREATE TABLE IF NOT EXISTS tg_user_perps_prefs (
		telegram_id INTEGER NOT NULL,
		market_id INTEGER NOT NULL,
		leverage INTEGER NOT NULL DEFAULT 10,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (telegram_id, market_id)
	) WITHOUT ROWID;

	CREATE TABLE IF NOT EXISTS token_vault_pool (
		id TEXT PRIMARY KEY,
		master_address TEXT NOT NULL UNIQUE,
		enc_master_privkey TEXT NOT NULL,
		master_account_index INTEGER NOT NULL DEFAULT 0,
		subaccount_index INTEGER NOT NULL DEFAULT 0,
		master_api_key_index INTEGER NOT NULL DEFAULT 3,
		enc_master_api_privkey TEXT NOT NULL DEFAULT '',
		master_api_pubkey TEXT NOT NULL DEFAULT '',
		sub_api_key_index INTEGER NOT NULL DEFAULT 3,
		enc_sub_api_privkey TEXT NOT NULL DEFAULT '',
		sub_api_pubkey TEXT NOT NULL DEFAULT '',
		activation_chain_id TEXT NOT NULL DEFAULT '',
		activation_tx_hash TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'PROVISIONING',
		assigned_launch_id TEXT NOT NULL DEFAULT '',
		error_msg TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_vault_pool_status ON token_vault_pool(status, created_at ASC);
	CREATE INDEX IF NOT EXISTS idx_vault_pool_launch ON token_vault_pool(assigned_launch_id);

	CREATE TABLE IF NOT EXISTS settlement_ops (
		id TEXT PRIMARY KEY,
		idempotency_key TEXT NOT NULL UNIQUE,
		launch_id TEXT NOT NULL,
		trader_address TEXT NOT NULL,
		op_type TEXT NOT NULL,
		amount_usdc REAL NOT NULL DEFAULT 0,
		token_amount REAL NOT NULL DEFAULT 0,
		from_account_index INTEGER NOT NULL DEFAULT 0,
		to_account_index INTEGER NOT NULL DEFAULT 0,
		tx_hash TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'PENDING',
		error_msg TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_settlement_ops_launch ON settlement_ops(launch_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_settlement_ops_status ON settlement_ops(status, created_at ASC);`

	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}

	migrations := []struct {
		table string
		col   string
		def   string
	}{
		{"holders", "held_since", "INTEGER NOT NULL DEFAULT 0"},
		{"tg_users", "vault_pin_salt", "TEXT NOT NULL DEFAULT ''"},
		{"tg_users", "vault_pin_hash", "TEXT NOT NULL DEFAULT ''"},
		{"tg_users", "trade_settings_json", "TEXT NOT NULL DEFAULT ''"},
		{"tg_users", "dm_onboarded", "INTEGER NOT NULL DEFAULT 1"},
		{"launches", "master_account_index", "INTEGER NOT NULL DEFAULT 0"},
		{"launches", "subaccount_index", "INTEGER NOT NULL DEFAULT 0"},
		{"launches", "core_master_address", "TEXT NOT NULL DEFAULT ''"},
		{"launches", "settlement_mode", "TEXT NOT NULL DEFAULT 'PAPER_SIM'"},
		{"launches", "vault_id", "TEXT NOT NULL DEFAULT ''"},
		{"launches", "migration_status", "TEXT NOT NULL DEFAULT 'NONE'"},
		{"launches", "evm_pool_address", "TEXT NOT NULL DEFAULT ''"},
		{"launches", "evm_migration_tx", "TEXT NOT NULL DEFAULT ''"},
		{"launches", "evm_migrated_at", "INTEGER NOT NULL DEFAULT 0"},
		{"launches", "evm_migration_error", "TEXT NOT NULL DEFAULT ''"},
		{"lighter_api_keys", "referral_applied", "INTEGER NOT NULL DEFAULT 0"},
		{"lighter_api_keys", "referral_code", "TEXT NOT NULL DEFAULT ''"},
		{"lighter_api_keys", "integrator_approved_index", "INTEGER NOT NULL DEFAULT 0"},
		{"token_vault_pool", "referral_applied", "INTEGER NOT NULL DEFAULT 0"},
		{"token_vault_pool", "integrator_approved_index", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, m := range migrations {
		if err := ensureColumn(db, m.table, m.col, m.def); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	_, _ = db.Exec(`UPDATE holders SET held_since = updated_at WHERE balance > 0 AND held_since = 0`)
	_, _ = db.Exec(`UPDATE tg_wallets SET label = 'W' || SUBSTR(label, 9) WHERE label LIKE 'Wallet #%'`)
	_, _ = db.Exec(`UPDATE tg_wallets SET label = 'W' || SUBSTR(label, 11) WHERE label LIKE 'Imported #%'`)
	return db, nil
}

// ResetSimulatedBalances zeroes out legacy paper-trading ledger balances and clears simulated core positions.
func ResetSimulatedBalances(db *sql.DB) {
	if db == nil {
		return
	}
	_, _ = db.Exec(`UPDATE wallet_balances SET core_usdc = 0, evm_usdc = 0 WHERE core_usdc != 0 OR evm_usdc != 0`)
	_, _ = db.Exec(`DELETE FROM core_positions WHERE execution_mode = 'UNIFIED_SIM'`)
}

// PurgeDemoLaunches removes all synthetic seed tokens (BTC5X, LGOLD), their trades,
// holders, price history, limit orders, and price alerts, while preserving
// real user launches, Telegram wallets, and market candles.
func PurgeDemoLaunches(db *sql.DB) {
	if db == nil {
		return
	}
	const demoCreator = "0x71c7656ec7ab88b098defb751b7401b5f6d8976f"
	rows, err := db.Query(`SELECT id FROM launches WHERE LOWER(creator_address) = ?`, demoCreator)
	if err == nil {
		var demoIDs []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && id != "" {
				demoIDs = append(demoIDs, id)
			}
		}
		_ = rows.Close()
		for _, id := range demoIDs {
			_, _ = db.Exec(`DELETE FROM trades WHERE launch_id = ?`, id)
			_, _ = db.Exec(`DELETE FROM holders WHERE launch_id = ?`, id)
			_, _ = db.Exec(`DELETE FROM price_points WHERE launch_id = ?`, id)
			_, _ = db.Exec(`DELETE FROM limit_orders WHERE launch_id = ?`, id)
			_, _ = db.Exec(`DELETE FROM price_alerts WHERE launch_id = ?`, id)
			_, _ = db.Exec(`DELETE FROM settlement_ops WHERE launch_id = ?`, id)
			_, _ = db.Exec(`DELETE FROM launches WHERE id = ?`, id)
		}
	}
	_, _ = db.Exec(`DELETE FROM wallet_balances WHERE LOWER(address) IN (?, ?, ?)`,
		demoCreator,
		"0x3f5ce5fbfe3e9af3971dd833d26ba9b5c936f0be",
		"0x8894e0a0c962cb723c1976a4421c95949be2d4e3",
	)
}

func ensureColumn(db *sql.DB, table, col, def string) error {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()

	var cid int
	var name, ctype string
	var notnull, pk int
	var dflt sql.NullString
	for rows.Next() {
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil && name == col {
			return nil
		}
	}
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + col + " " + def)
	return err
}
