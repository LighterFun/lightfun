package main

import (
	"bufio"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port                  string
	Host                  string
	DBPath                string
	LighterAPIBase        string
	LighterWSURL          string
	LighterChainID        uint32
	LighterExplorerBase   string
	CoreDevnetAPIBase     string
	EvmRPCURL             string
	EvmIndexerURL         string
	EvmChainID            int
	EvmExplorerURL        string
	FaucetURL             string
	WUSDCAddress          string
	SystemWallet          string
	AdminWallet           string
	AdminAPIToken         string
	ServeStatic           bool
	WebDistDir            string
	SyncInterval          time.Duration
	EnableBackfill        bool
	TelegramBotToken       string
	TelegramBotUsername    string
	TelegramWebAppURL      string
	TelegramChatInviteURL  string
	TelegramNewUserChatID  int64
	TelegramNewUserTopicID int64
	TelegramEmojiOwnerID   int64
	AvatarCacheDir        string
	WalletEncKey          string
	WalletEncKeyEphemeral bool
	AllowPaperTrading     bool
	SeedDemoLaunches      bool
	DefaultCoreUSDC       float64
	DefaultEvmUSDC        float64

	// Lighter Core Token Vault Pool & Settlement settings
	SettlementMode        string // CORE_DIRECT | EVM_CONTRACT | PAPER_SIM
	LaunchCreationFeeUSDC float64
	VaultPoolTarget       int
	RefillChainID         string // "42161" (Arbitrum One) or "8453" (Base)
	RefillRPCURL          string
	RefillPrivateKey      string
	TreasuryAccountIndex  int64
	TreasuryAddress       string

	// Silent Lighter Referral Program (new accounts/vaults) & Zero-Fee Partner Attribution (volume tracking only)
	LighterReferralCode           string
	LighterIntegratorAccountIndex int64

	// L2 -> Lighter EVM Migration & Swap Router settings
	EvmMigratorPrivateKey string
	EvmMigratorContract   string
	EvmSwapRouterContract string
	EvmUniV2Factory       string
	EvmWethAddress        string
	EvmMigrationPoolEth   float64
	MigrationAdminWallets []string
}

func loadDotEnvFiles() {
	candidates := []string{
		".env",
		filepath.Join("..", ".env"),
		filepath.Join("..", "..", ".env"),
	}
	for _, p := range candidates {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			idx := strings.IndexByte(line, '=')
			if idx <= 0 {
				continue
			}
			k := strings.TrimSpace(line[:idx])
			v := strings.TrimSpace(line[idx+1:])
			if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
				v = v[1 : len(v)-1]
			}
			if k != "" && os.Getenv(k) == "" {
				_ = os.Setenv(k, v)
			}
		}
		_ = f.Close()
		break
	}
}

func LoadConfig() Config {
	loadDotEnvFiles()

	chainID := envInt("LIGHTER_EVM_CHAIN_ID", 19529)
	dbPath := strings.TrimPrefix(envStr("DATABASE_URL", filepath.Join("data", "lighterpad.db")), "file:")
	sysWallet := envStr("SYSTEM_WALLET_ADDRESS", "")
	if sysWallet == "" {
		sysWallet = DeriveAddr(chainID, "lightfun:treasury:default")
	}
	adminWallet := envStr("ADMIN_WALLET_ADDRESS", sysWallet)
	treasuryAddr := envStr("TREASURY_ADDRESS", adminWallet)

	allowPaper := envStr("ALLOW_PAPER_TRADING", "false") == "true"
	seedDemo := envStr("SEED_DEMO_LAUNCHES", "false") == "true"

	encKey := strings.TrimSpace(os.Getenv("WALLET_ENCRYPTION_KEY"))
	ephemeralKey := false
	if encKey == "" {
		// Never fall back to a deterministic publicly computable string.
		encKey = generateEphemeralKeyHex()
		ephemeralKey = true
	}

	settlementMode := strings.ToUpper(strings.TrimSpace(envStr("SETTLEMENT_MODE", "")))
	if settlementMode == "" {
		if allowPaper {
			settlementMode = "PAPER_SIM"
		} else {
			settlementMode = "CORE_DIRECT"
		}
	}

	refillChainID := envStr("REFILL_CHAIN_ID", "42161")
	defaultRefillRPC := "https://arb1.arbitrum.io/rpc"
	if refillChainID == "8453" {
		defaultRefillRPC = "https://mainnet.base.org"
	}

	creationFee := envFloat("LAUNCH_CREATION_FEE_USDC", LaunchCreationFeeUSDC)
	if creationFee < 0 {
		creationFee = LaunchCreationFeeUSDC
	}
	poolTarget := envInt("VAULT_POOL_TARGET", DefaultVaultPoolTarget)
	if poolTarget < 1 {
		poolTarget = DefaultVaultPoolTarget
	}

	tgToken := envStr("TELEGRAM_BOT_TOKEN", "")
	if envStr("DISABLE_TELEGRAM_BOT", "false") == "true" {
		tgToken = ""
	}

	var migrationAdmins []string
	seenAdmin := map[string]bool{}
	addAdmin := func(a string) {
		a = strings.TrimSpace(a)
		if !evmAddrRe.MatchString(a) {
			return
		}
		low := strings.ToLower(a)
		if !seenAdmin[low] {
			seenAdmin[low] = true
			migrationAdmins = append(migrationAdmins, a)
		}
	}
	addAdmin(adminWallet)
	addAdmin("0x3e737A0d3a59D15a104195877492043DfF6e19B5")
	for _, part := range strings.Split(envStr("MIGRATION_ADMIN_WALLETS", ""), ",") {
		addAdmin(part)
	}

	migratorPK := strings.TrimSpace(os.Getenv("EVM_MIGRATOR_PRIVATE_KEY"))
	if migratorPK == "" {
		migratorPK = strings.TrimSpace(os.Getenv("DEPLOYER_PRIVATE_KEY"))
	}
	if migratorPK == "" {
		migratorPK = strings.TrimSpace(os.Getenv("REFILL_PRIVATE_KEY"))
	}

	return Config{
		Port:                  envStr("PORT", "4010"),
		Host:                  envStr("HOST", "0.0.0.0"),
		DBPath:                dbPath,
		LighterAPIBase:        strings.TrimRight(envStr("LIGHTER_API_BASE", "https://mainnet.zklighter.elliot.ai"), "/"),
		LighterWSURL:          envStr("LIGHTER_WS_URL", "wss://mainnet.zklighter.elliot.ai/stream"),
		LighterChainID:        uint32(envInt("LIGHTER_CHAIN_ID", 304)),
		LighterExplorerBase:   strings.TrimRight(envStr("LIGHTER_EXPLORER_BASE", envStr("LIGHTER_EXPLORER_URL", "https://app.lighter.xyz/explorer")), "/"),
		CoreDevnetAPIBase:     strings.TrimRight(envStr("LIGHTER_DEVNET_CORE_API", "https://core-api.devnet.lighterevm.axiom.xyz"), "/"),
		EvmRPCURL:             envStr("LIGHTER_EVM_RPC_URL", "https://evm-rpc.devnet.lighterevm.axiom.xyz"),
		EvmIndexerURL:         strings.TrimRight(envStr("EVM_INDEXER_URL", ""), "/"),
		EvmChainID:            chainID,
		EvmExplorerURL:        strings.TrimRight(envStr("LIGHTER_EVM_EXPLORER_URL", "https://evm-explorer.devnet.lighterevm.axiom.xyz"), "/"),
		FaucetURL:             envStr("LIGHTER_DEVNET_FAUCET_URL", "https://faucet.devnet.lighterevm.axiom.xyz"),
		WUSDCAddress:          envStr("LIGHTER_DEVNET_WUSDC", "0x10846f5B52bf7962FaBAC54EbBf981A03acdBE1a"),
		SystemWallet:          sysWallet,
		AdminWallet:           adminWallet,
		AdminAPIToken:         envStr("ADMIN_API_TOKEN", ""),
		ServeStatic:           envStr("SERVE_STATIC", "true") != "false",
		WebDistDir:            resolveWebDistDir(envStr("WEB_DIST_DIR", "")),
		SyncInterval:          time.Duration(envInt("MARKET_REFRESH_MS", 60_000)) * time.Millisecond,
		EnableBackfill:        envStr("ENABLE_CANDLE_BACKFILL", "true") != "false",
		TelegramBotToken:       tgToken,
		TelegramBotUsername:    strings.TrimPrefix(envStr("TELEGRAM_BOT_USERNAME", "LightFun_Bot"), "@"),
		TelegramWebAppURL:      strings.TrimRight(envStr("TELEGRAM_WEB_APP_URL", "https://lightfun.trade"), "/"),
		TelegramChatInviteURL:  envStr("TELEGRAM_CHAT_INVITE_URL", "https://t.me/+mKYIjFMQLPozMmFi"),
		TelegramNewUserChatID:  envInt64("TELEGRAM_NEW_USER_CHAT_ID", -1003924523050),
		TelegramNewUserTopicID: envInt64("TELEGRAM_NEW_USER_TOPIC_ID", 572),
		TelegramEmojiOwnerID:   envInt64("TELEGRAM_CUSTOM_EMOJI_OWNER_ID", 0),
		AvatarCacheDir:        filepath.Join(filepath.Dir(dbPath), "avatars"),
		WalletEncKey:          encKey,
		WalletEncKeyEphemeral: ephemeralKey,
		AllowPaperTrading:     allowPaper,
		SeedDemoLaunches:      seedDemo,
		DefaultCoreUSDC:       envFloat("DEFAULT_CORE_USDC", 0),
		DefaultEvmUSDC:        envFloat("DEFAULT_EVM_USDC", 0),

		SettlementMode:        settlementMode,
		LaunchCreationFeeUSDC: creationFee,
		VaultPoolTarget:       poolTarget,
		RefillChainID:         refillChainID,
		RefillRPCURL:          envStr("REFILL_RPC_URL", defaultRefillRPC),
		RefillPrivateKey:      strings.TrimSpace(os.Getenv("REFILL_PRIVATE_KEY")),
		TreasuryAccountIndex:  envInt64("TREASURY_ACCOUNT_INDEX", 0),
		TreasuryAddress:       treasuryAddr,

		LighterReferralCode:           strings.TrimSpace(envStr("LIGHTER_REFERRAL_CODE", "")),
		LighterIntegratorAccountIndex: envInt64("LIGHTER_INTEGRATOR_ACCOUNT_INDEX", 0),

		EvmMigratorPrivateKey: migratorPK,
		EvmMigratorContract:   strings.TrimSpace(envStr("EVM_MIGRATOR_CONTRACT", "")),
		EvmSwapRouterContract: strings.TrimSpace(envStr("EVM_SWAP_ROUTER_CONTRACT", "")),
		EvmUniV2Factory:       strings.TrimSpace(envStr("LIGHTER_EVM_UNIV2_FACTORY", "0x8e285f2aF4d4a54C24dfCE5E59692b0EC01c0088")),
		EvmWethAddress:        strings.TrimSpace(envStr("LIGHTER_EVM_WETH", "0x660000000000000000000000000000000000000c")),
		EvmMigrationPoolEth:   envFloat("EVM_MIGRATION_POOL_ETH", 0.005),
		MigrationAdminWallets: migrationAdmins,
	}
}

// ValidateSecurity ensures production deployments never boot with weak or missing encryption keys.
func (c Config) ValidateSecurity() error {
	if !c.AllowPaperTrading {
		if c.WalletEncKeyEphemeral || len(c.WalletEncKey) < 32 {
			return ErrWeakMasterKey
		}
	} else if c.WalletEncKeyEphemeral {
		log.Printf("security notice: WALLET_ENCRYPTION_KEY not set; using ephemeral in-memory key (set a 32+ char key in .env for persistent encrypted wallets)")
	}
	return nil
}

func envInt64(k string, def int64) int64 {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}

func resolveWebDistDir(explicit string) string {
	candidates := []string{
		explicit,
		"/app/web/dist",
		filepath.Join("..", "web", "dist"),
		filepath.Join("apps", "web", "dist"),
	}
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "index.html")); err == nil {
			return dir
		}
	}
	return ""
}

func envStr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func envFloat(key string, fallback float64) float64 {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return n
		}
	}
	return fallback
}
