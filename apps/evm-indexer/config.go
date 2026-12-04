package main

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Port           string
	Host           string
	DatabaseURL    string
	EvmChainID     int64
	EvmRPCHTTP     string
	EvmRPCWS       string
	EvmExplorerURL string
	EvmFaucetURL   string
	WUSDCAddress   string
	WETHAddress    string
	LITEvmAddress  string
	LighterCoreAPI string
	LighterCoreWS  string
	MaxLogRange    int64
}

func LoadConfig() Config {
	rpcHTTP := strings.TrimRight(envStr("LIGHTER_EVM_RPC_URL", "https://evm-rpc.devnet.lighterevm.axiom.xyz"), "/")
	defaultWS := rpcHTTP
	if strings.HasPrefix(defaultWS, "https://") {
		defaultWS = "wss://" + strings.TrimPrefix(defaultWS, "https://")
	} else if strings.HasPrefix(defaultWS, "http://") {
		defaultWS = "ws://" + strings.TrimPrefix(defaultWS, "http://")
	}

	return Config{
		Port:           envStr("PORT", "4020"),
		Host:           envStr("HOST", "0.0.0.0"),
		DatabaseURL:    envStr("DATABASE_URL", "postgres://lightfun:lightfun@evm-postgres:5432/lightfun_evm?sslmode=disable"),
		EvmChainID:     envInt64("LIGHTER_EVM_CHAIN_ID", 19529),
		EvmRPCHTTP:     rpcHTTP,
		EvmRPCWS:       strings.TrimRight(envStr("LIGHTER_EVM_WS_URL", defaultWS), "/"),
		EvmExplorerURL: strings.TrimRight(envStr("LIGHTER_EVM_EXPLORER_URL", "https://evm-explorer.devnet.lighterevm.axiom.xyz"), "/"),
		EvmFaucetURL:   strings.TrimRight(envStr("LIGHTER_DEVNET_FAUCET_URL", "https://faucet.devnet.lighterevm.axiom.xyz"), "/"),
		WUSDCAddress:   strings.ToLower(envStr("LIGHTER_DEVNET_WUSDC", "0x10846f5B52bf7962FaBAC54EbBf981A03acdBE1a")),
		WETHAddress:    strings.ToLower(envStr("LIGHTER_DEVNET_WETH", "0x660000000000000000000000000000000000000c")),
		LITEvmAddress:  strings.ToLower(envStr("LIGHTER_DEVNET_LIT", "0x1B615D3771D508B4CC05b269621C0Ce92F7059d8")),
		LighterCoreAPI: strings.TrimRight(envStr("LIGHTER_API_BASE", "https://mainnet.zklighter.elliot.ai"), "/"),
		LighterCoreWS:  envStr("LIGHTER_WS_URL", "wss://mainnet.zklighter.elliot.ai/stream"),
		MaxLogRange:    envInt64("EVM_MAX_LOG_RANGE", 950),
	}
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt64(key string, def int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}
