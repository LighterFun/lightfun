package main

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

const lightFunMigratorABIJSON = `[
  {
    "type": "function",
    "name": "migrateWithETH",
    "stateMutability": "payable",
    "inputs": [
      {"name": "launchId", "type": "string"},
      {"name": "name", "type": "string"},
      {"name": "symbol", "type": "string"},
      {"name": "holders", "type": "address[]"},
      {"name": "amounts", "type": "uint256[]"},
      {"name": "poolTokenAmount", "type": "uint256"}
    ],
    "outputs": [
      {"name": "tokenAddr", "type": "address"},
      {"name": "pairAddr", "type": "address"}
    ]
  },
  {
    "type": "function",
    "name": "beginMigration",
    "stateMutability": "nonpayable",
    "inputs": [
      {"name": "launchId", "type": "string"},
      {"name": "name", "type": "string"},
      {"name": "symbol", "type": "string"}
    ],
    "outputs": [
      {"name": "tokenAddr", "type": "address"}
    ]
  },
  {
    "type": "function",
    "name": "distributeBatch",
    "stateMutability": "nonpayable",
    "inputs": [
      {"name": "launchId", "type": "string"},
      {"name": "holders", "type": "address[]"},
      {"name": "amounts", "type": "uint256[]"}
    ],
    "outputs": []
  },
  {
    "type": "function",
    "name": "finalizeWithETH",
    "stateMutability": "payable",
    "inputs": [
      {"name": "launchId", "type": "string"},
      {"name": "poolTokenAmount", "type": "uint256"}
    ],
    "outputs": [
      {"name": "pairAddr", "type": "address"}
    ]
  },
  {
    "type": "event",
    "name": "TokenMigrated",
    "anonymous": false,
    "inputs": [
      {"indexed": true, "name": "launchKey", "type": "bytes32"},
      {"indexed": false, "name": "launchId", "type": "string"},
      {"indexed": true, "name": "token", "type": "address"},
      {"indexed": true, "name": "pair", "type": "address"},
      {"indexed": false, "name": "quoteToken", "type": "address"},
      {"indexed": false, "name": "poolTokenAmount", "type": "uint256"},
      {"indexed": false, "name": "quoteAmount", "type": "uint256"},
      {"indexed": false, "name": "holdersCount", "type": "uint256"},
      {"indexed": false, "name": "burnedLp", "type": "uint256"}
    ]
  }
]`

var (
	parsedMigratorABI abi.ABI
	topicTokenMigrated common.Hash
)

func init() {
	var err error
	parsedMigratorABI, err = abi.JSON(strings.NewReader(lightFunMigratorABIJSON))
	if err != nil {
		panic("invalid LightFunMigrator ABI: " + err.Error())
	}
	topicTokenMigrated = parsedMigratorABI.Events["TokenMigrated"].ID
}

type EvmPublicConfig struct {
	ChainID            int      `json:"chainId"`
	NetworkName        string   `json:"networkName"`
	RPCURL             string   `json:"rpcUrl"`
	ExplorerURL        string   `json:"explorerUrl"`
	FaucetURL          string   `json:"faucetUrl"`
	WethAddress        string   `json:"wethAddress"`
	WusdcAddress       string   `json:"wusdcAddress"`
	FactoryAddress     string   `json:"factoryAddress"`
	MigratorContract   string   `json:"migratorContract"`
	SwapRouterContract string   `json:"swapRouterContract"`
	MigratorAddress    string   `json:"migratorAddress,omitempty"`
	MigratorBalanceEth float64  `json:"migratorBalanceEth"`
	MigrationReady     bool     `json:"migrationReady"`
	DefaultPoolEth     float64  `json:"defaultPoolEth"`
	AdminWallets       []string `json:"adminWallets"`
}

type MigrateEvmRequest struct {
	CallerAddress string  `json:"callerAddress"`
	Signature     string  `json:"signature,omitempty"`
	Timestamp     int64   `json:"timestamp,omitempty"`
	PoolEth       float64 `json:"poolEth,omitempty"`
}

type MigrateEvmResult struct {
	Launch           *LaunchDetail `json:"launch"`
	EvmTokenAddress  string        `json:"evmTokenAddress"`
	EvmPoolAddress   string        `json:"evmPoolAddress"`
	MigrationTxHash  string        `json:"migrationTxHash"`
	HoldersMigrated  int           `json:"holdersMigrated"`
	PoolEthUsed      float64       `json:"poolEthUsed"`
	TokenExplorerURL string        `json:"tokenExplorerUrl"`
	TxExplorerURL    string        `json:"txExplorerUrl"`
}

func (e *Engine) parseMigratorKey() (*ecdsa.PrivateKey, common.Address, error) {
	raw := strings.TrimSpace(e.cfg.EvmMigratorPrivateKey)
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "0x"), "0X")
	if raw == "" {
		return nil, common.Address{}, errors.New("EVM migrator wallet not configured")
	}
	pk, err := ethcrypto.HexToECDSA(raw)
	if err != nil {
		return nil, common.Address{}, fmt.Errorf("invalid EVM migrator key: %w", err)
	}
	addr := ethcrypto.PubkeyToAddress(pk.PublicKey)
	return pk, addr, nil
}

func (e *Engine) isMigrationAdmin(addr string) bool {
	low := strings.ToLower(strings.TrimSpace(addr))
	if low == "" {
		return false
	}
	for _, a := range e.cfg.MigrationAdminWallets {
		if strings.ToLower(strings.TrimSpace(a)) == low {
			return true
		}
	}
	return false
}

// GetEvmPublicConfig exposes safe on-chain endpoints, deployed migrator/router contracts,
// and live migrator readiness for frontend swaps and 1-click L2 -> EVM migration.
func (e *Engine) GetEvmPublicConfig(ctx context.Context) EvmPublicConfig {
	netName := "Lighter EVM Devnet"
	if e.cfg.EvmChainID != 19529 {
		netName = "Lighter EVM"
	}
	out := EvmPublicConfig{
		ChainID:            e.cfg.EvmChainID,
		NetworkName:        netName,
		RPCURL:             e.cfg.EvmRPCURL,
		ExplorerURL:        e.cfg.EvmExplorerURL,
		FaucetURL:          e.cfg.FaucetURL,
		WethAddress:        e.cfg.EvmWethAddress,
		WusdcAddress:       e.cfg.WUSDCAddress,
		FactoryAddress:     e.cfg.EvmUniV2Factory,
		MigratorContract:   e.cfg.EvmMigratorContract,
		SwapRouterContract: e.cfg.EvmSwapRouterContract,
		DefaultPoolEth:     e.cfg.EvmMigrationPoolEth,
		AdminWallets:       e.cfg.MigrationAdminWallets,
	}
	_, addr, err := e.parseMigratorKey()
	if err == nil {
		out.MigratorAddress = addr.Hex()
		if e.cfg.EvmRPCURL != "" {
			cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if cli, dErr := ethclient.DialContext(cctx, e.cfg.EvmRPCURL); dErr == nil {
				defer cli.Close()
				if bal, bErr := cli.BalanceAt(cctx, addr, nil); bErr == nil && bal != nil {
					f, _ := new(big.Float).Quo(new(big.Float).SetInt(bal), big.NewFloat(1e18)).Float64()
					out.MigratorBalanceEth = f
				}
			}
		}
	}
	out.MigrationReady = common.IsHexAddress(out.MigratorContract) && out.MigratorAddress != "" && out.MigratorBalanceEth >= 0.002
	return out
}

// BuildMigrationAuthMessage returns the exact EIP-191 text the creator/admin signs to trigger migration.
func BuildMigrationAuthMessage(launchID, symbol, caller string, ts int64) string {
	return fmt.Sprintf("LightFun EVM Migration\nLaunch: %s\nSymbol: %s\nCaller: %s\nTimestamp: %d",
		launchID, symbol, toEIP55Address(caller), ts)
}

// ExecuteEvmMigration freezes the L2 bonding curve, snapshots all holders 1:1, deploys the
// real ERC-20 token on Lighter EVM, distributes every holder's exact balance, seeds the
// UniV2 WETH/TOKEN pool (burning 100% LP to 0x...dEaD), and marks the launch MIGRATED.
func (e *Engine) ExecuteEvmMigration(ctx context.Context, launchID string, verifiedWebAddr string, req MigrateEvmRequest) (*MigrateEvmResult, error) {
	caller := strings.TrimSpace(req.CallerAddress)
	if caller == "" {
		caller = verifiedWebAddr
	}
	if !evmAddrRe.MatchString(caller) {
		return nil, errors.New("valid caller wallet address required")
	}

	if !common.IsHexAddress(e.cfg.EvmMigratorContract) {
		return nil, errors.New("EVM migrator contract is not deployed yet — deploy LightFunMigrator first")
	}
	pk, migratorAddr, err := e.parseMigratorKey()
	if err != nil {
		return nil, err
	}

	// Step 1: Lock launch, check permissions & atomically transition to MIGRATING
	unlock := e.lockLaunch(launchID)
	l, err := e.getLaunch(launchID)
	if err != nil || l == nil {
		unlock()
		return nil, errors.New("launch not found")
	}

	isCreator := strings.EqualFold(l.CreatorAddress, caller)
	isAdmin := e.isMigrationAdmin(caller)
	if !isCreator && !isAdmin {
		unlock()
		return nil, errors.New("only the token creator or admin can migrate this token to EVM")
	}

	// Require cryptographic proof of caller ownership (either active signed session or fresh personal_sign)
	if verifiedWebAddr == "" || !strings.EqualFold(verifiedWebAddr, caller) {
		if req.Signature == "" || req.Timestamp <= 0 {
			unlock()
			return nil, errors.New("wallet signature required to authorize migration")
		}
		nowMs := time.Now().UnixMilli()
		if math.Abs(float64(nowMs-req.Timestamp)) > float64(5*time.Minute/time.Millisecond) {
			unlock()
			return nil, errors.New("migration signature expired — please sign again")
		}
		msgExact := fmt.Sprintf("LightFun EVM Migration\nLaunch: %s\nSymbol: %s\nCaller: %s\nTimestamp: %d",
			l.ID, l.Symbol, caller, req.Timestamp)
		msgEIP55 := BuildMigrationAuthMessage(l.ID, l.Symbol, caller, req.Timestamp)
		if err1 := VerifyEIP191Signature(msgExact, req.Signature, caller); err1 != nil {
			if err2 := VerifyEIP191Signature(msgEIP55, req.Signature, caller); err2 != nil {
				unlock()
				return nil, fmt.Errorf("invalid migration signature: %w", err1)
			}
		}
	}

	if l.MigrationStatus == "MIGRATED" {
		unlock()
		return nil, errors.New("token is already migrated to Lighter EVM")
	}
	if l.MigrationStatus == "MIGRATING" {
		unlock()
		return nil, errors.New("migration is already in progress")
	}

	now := time.Now().UnixMilli()
	if _, err := e.db.Exec(
		`UPDATE launches SET migration_status='MIGRATING', evm_migration_error='', updated_at=? WHERE id=?`,
		now, launchID,
	); err != nil {
		unlock()
		return nil, err
	}

	// Take deterministic cap-table snapshot while launch is locked & frozen
	snap, err := e.ExportMigrationSnapshot(ctx, launchID)
	unlock()
	if err != nil {
		e.markMigrationFailed(launchID, err.Error())
		return nil, err
	}

	// Step 2: Prepare exact 18-decimal holder arrays + pool token reserve
	totalSupplyWei := floatToWei18(l.TotalSupply)
	if totalSupplyWei.Sign() <= 0 {
		totalSupplyWei = floatToWei18(DefaultTotalSupply)
	}

	holderAddrs := make([]common.Address, 0, len(snap.Holders))
	holderAmts := make([]*big.Int, 0, len(snap.Holders))
	totalHoldersWei := new(big.Int)

	for _, h := range snap.Holders {
		if !common.IsHexAddress(h.Address) {
			continue
		}
		amt, ok := new(big.Int).SetString(h.BalanceWei18, 10)
		if !ok || amt.Sign() <= 0 {
			continue
		}
		holderAddrs = append(holderAddrs, common.HexToAddress(h.Address))
		holderAmts = append(holderAmts, amt)
		totalHoldersWei.Add(totalHoldersWei, amt)
	}

	// Pool receives remaining supply (or at least 10% of totalSupply so DEX always has healthy depth)
	poolTokensWei := new(big.Int).Sub(totalSupplyWei, totalHoldersWei)
	minPoolWei := new(big.Int).Div(totalSupplyWei, big.NewInt(10))
	if poolTokensWei.Cmp(minPoolWei) < 0 {
		poolTokensWei = minPoolWei
	}

	// Step 3: Dial Lighter EVM RPC & verify migrator ETH balance
	rpcCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	client, err := ethclient.DialContext(rpcCtx, e.cfg.EvmRPCURL)
	if err != nil {
		e.markMigrationFailed(launchID, "EVM connection failed: "+err.Error())
		return nil, fmt.Errorf("connect EVM RPC: %w", err)
	}
	defer client.Close()

	chainID, err := client.ChainID(rpcCtx)
	if err != nil {
		e.markMigrationFailed(launchID, "failed to read chain ID: "+err.Error())
		return nil, err
	}

	migratorBal, err := client.BalanceAt(rpcCtx, migratorAddr, nil)
	if err != nil {
		e.markMigrationFailed(launchID, "failed to read migrator balance: "+err.Error())
		return nil, err
	}

	gasReserve := floatToWei18(0.002)
	if migratorBal.Cmp(gasReserve) <= 0 {
		msg := fmt.Sprintf("migrator wallet %s needs Devnet ETH from Faucet before migrating", migratorAddr.Hex())
		e.markMigrationFailed(launchID, msg)
		return nil, errors.New(msg)
	}

	targetEth := req.PoolEth
	if targetEth <= 0 {
		targetEth = e.cfg.EvmMigrationPoolEth
	}
	if targetEth <= 0 {
		targetEth = 0.005
	}
	poolEthWei := floatToWei18(targetEth)
	maxSeedWei := new(big.Int).Sub(migratorBal, gasReserve)
	if poolEthWei.Cmp(maxSeedWei) > 0 {
		poolEthWei = maxSeedWei
	}
	if poolEthWei.Sign() <= 0 {
		msg := fmt.Sprintf("insufficient ETH on migrator %s to seed liquidity pool", migratorAddr.Hex())
		e.markMigrationFailed(launchID, msg)
		return nil, errors.New(msg)
	}

	migratorContract := common.HexToAddress(e.cfg.EvmMigratorContract)
	var finalReceipt *types.Receipt

	const maxSingleTxHolders = 150
	if len(holderAddrs) <= maxSingleTxHolders {
		calldata, err := parsedMigratorABI.Pack(
			"migrateWithETH",
			l.ID,
			l.Name,
			l.Symbol,
			holderAddrs,
			holderAmts,
			poolTokensWei,
		)
		if err != nil {
			e.markMigrationFailed(launchID, err.Error())
			return nil, err
		}
		finalReceipt, err = sendAndWaitEvmTx(rpcCtx, client, pk, migratorAddr, migratorContract, chainID, poolEthWei, calldata)
		if err != nil {
			e.markMigrationFailed(launchID, err.Error())
			return nil, err
		}
	} else {
		// Multi-tx batch flow for large holder counts
		beginData, err := parsedMigratorABI.Pack("beginMigration", l.ID, l.Name, l.Symbol)
		if err != nil {
			e.markMigrationFailed(launchID, err.Error())
			return nil, err
		}
		if _, err := sendAndWaitEvmTx(rpcCtx, client, pk, migratorAddr, migratorContract, chainID, big.NewInt(0), beginData); err != nil {
			e.markMigrationFailed(launchID, err.Error())
			return nil, err
		}
		for start := 0; start < len(holderAddrs); start += maxSingleTxHolders {
			end := start + maxSingleTxHolders
			if end > len(holderAddrs) {
				end = len(holderAddrs)
			}
			batchData, err := parsedMigratorABI.Pack("distributeBatch", l.ID, holderAddrs[start:end], holderAmts[start:end])
			if err != nil {
				e.markMigrationFailed(launchID, err.Error())
				return nil, err
			}
			if _, err := sendAndWaitEvmTx(rpcCtx, client, pk, migratorAddr, migratorContract, chainID, big.NewInt(0), batchData); err != nil {
				e.markMigrationFailed(launchID, err.Error())
				return nil, err
			}
		}
		finData, err := parsedMigratorABI.Pack("finalizeWithETH", l.ID, poolTokensWei)
		if err != nil {
			e.markMigrationFailed(launchID, err.Error())
			return nil, err
		}
		finalReceipt, err = sendAndWaitEvmTx(rpcCtx, client, pk, migratorAddr, migratorContract, chainID, poolEthWei, finData)
		if err != nil {
			e.markMigrationFailed(launchID, err.Error())
			return nil, err
		}
	}

	// Step 4: Parse TokenMigrated event from receipt logs
	tokenAddr, pairAddr, err := extractMigratedAddresses(finalReceipt)
	if err != nil {
		e.markMigrationFailed(launchID, err.Error())
		return nil, err
	}

	migratedAt := time.Now().UnixMilli()
	txHashHex := finalReceipt.TxHash.Hex()
	poolEthUsed, _ := new(big.Float).Quo(new(big.Float).SetInt(poolEthWei), big.NewFloat(1e18)).Float64()

	// Step 5: Persist real EVM token + pool addresses & broadcast live event
	unlock = e.lockLaunch(launchID)
	_, err = e.db.Exec(`
		UPDATE launches
		SET migration_status='MIGRATED',
		    graduated=1,
		    evm_token_address=?,
		    evm_pool_address=?,
		    evm_migration_tx=?,
		    evm_migrated_at=?,
		    evm_migration_error='',
		    updated_at=?
		WHERE id=?
	`, tokenAddr.Hex(), pairAddr.Hex(), txHashHex, migratedAt, migratedAt, launchID)
	unlock()
	if err != nil {
		return nil, err
	}

	detail, _ := e.GetLaunchDetail(launchID)
	e.hub.Publish("LAUNCH_MIGRATED", map[string]any{
		"launchId":        launchID,
		"symbol":          l.Symbol,
		"evmTokenAddress": tokenAddr.Hex(),
		"evmPoolAddress":  pairAddr.Hex(),
		"migrationTxHash": txHashHex,
		"holdersMigrated": len(holderAddrs),
	})

	log.Printf("[evm-migration] migrated launch=%s (%s) -> token=%s pair=%s holders=%d eth=%.5f tx=%s",
		launchID, l.Symbol, tokenAddr.Hex(), pairAddr.Hex(), len(holderAddrs), poolEthUsed, txHashHex)

	return &MigrateEvmResult{
		Launch:           detail,
		EvmTokenAddress:  tokenAddr.Hex(),
		EvmPoolAddress:   pairAddr.Hex(),
		MigrationTxHash:  txHashHex,
		HoldersMigrated:  len(holderAddrs),
		PoolEthUsed:      poolEthUsed,
		TokenExplorerURL: fmt.Sprintf("%s/token/%s", e.cfg.EvmExplorerURL, tokenAddr.Hex()),
		TxExplorerURL:    fmt.Sprintf("%s/tx/%s", e.cfg.EvmExplorerURL, txHashHex),
	}, nil
}

func (e *Engine) markMigrationFailed(launchID, errMsg string) {
	if len(errMsg) > 400 {
		errMsg = errMsg[:400]
	}
	_, _ = e.db.Exec(
		`UPDATE launches SET migration_status='FAILED', evm_migration_error=?, updated_at=? WHERE id=? AND migration_status='MIGRATING'`,
		errMsg, time.Now().UnixMilli(), launchID,
	)
}

func sendAndWaitEvmTx(
	ctx context.Context,
	client *ethclient.Client,
	pk *ecdsa.PrivateKey,
	from common.Address,
	to common.Address,
	chainID *big.Int,
	value *big.Int,
	data []byte,
) (*types.Receipt, error) {
	nonce, err := client.PendingNonceAt(ctx, from)
	if err != nil {
		return nil, fmt.Errorf("nonce: %w", err)
	}
	gasPrice, err := client.SuggestGasPrice(ctx)
	if err != nil {
		return nil, fmt.Errorf("gasPrice: %w", err)
	}
	// Slight 15% tip buffer for fast next-block inclusion
	gasPrice = new(big.Int).Div(new(big.Int).Mul(gasPrice, big.NewInt(115)), big.NewInt(100))

	gasLimit, err := client.EstimateGas(ctx, ethereum.CallMsg{
		From:  from,
		To:    &to,
		Value: value,
		Data:  data,
	})
	if err != nil {
		return nil, fmt.Errorf("estimateGas: %w", err)
	}
	// 25% headroom so contract deploy + UniV2 pair create never runs out of gas
	gasLimit = gasLimit*125/100 + 80_000

	tx := types.NewTx(&types.LegacyTx{
		Nonce:    nonce,
		To:       &to,
		Value:    value,
		Gas:      gasLimit,
		GasPrice: gasPrice,
		Data:     data,
	})
	signer := types.LatestSignerForChainID(chainID)
	signed, err := types.SignTx(tx, signer, pk)
	if err != nil {
		return nil, fmt.Errorf("signTx: %w", err)
	}
	if err := client.SendTransaction(ctx, signed); err != nil {
		return nil, fmt.Errorf("sendTransaction: %w", err)
	}

	txHash := signed.Hash()
	ticker := time.NewTicker(700 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("timed out waiting for tx %s", txHash.Hex())
		case <-ticker.C:
			rec, err := client.TransactionReceipt(ctx, txHash)
			if err != nil {
				continue
			}
			if rec.Status != types.ReceiptStatusSuccessful {
				return nil, fmt.Errorf("migration transaction reverted (%s)", txHash.Hex())
			}
			return rec, nil
		}
	}
}

func extractMigratedAddresses(rec *types.Receipt) (common.Address, common.Address, error) {
	if rec == nil {
		return common.Address{}, common.Address{}, errors.New("empty transaction receipt")
	}
	for _, lg := range rec.Logs {
		if len(lg.Topics) >= 4 && lg.Topics[0] == topicTokenMigrated {
			tokenAddr := common.BytesToAddress(lg.Topics[2].Bytes())
			pairAddr := common.BytesToAddress(lg.Topics[3].Bytes())
			if tokenAddr != (common.Address{}) && pairAddr != (common.Address{}) {
				return tokenAddr, pairAddr, nil
			}
		}
	}
	return common.Address{}, common.Address{}, errors.New("TokenMigrated event not found in receipt")
}

func floatToWei18(v float64) *big.Int {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return big.NewInt(0)
	}
	bf := new(big.Float).SetPrec(128).SetFloat64(v)
	scale := new(big.Float).SetPrec(128).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil))
	bf.Mul(bf, scale)
	out, _ := bf.Int(nil)
	if out == nil {
		return big.NewInt(0)
	}
	return out
}
