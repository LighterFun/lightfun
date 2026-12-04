package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	lighterclient "github.com/elliottech/lighter-go/client"
	lighterhttp "github.com/elliottech/lighter-go/client/http"
	lightertypes "github.com/elliottech/lighter-go/types"
	"github.com/elliottech/lighter-go/types/txtypes"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

const (
	vaultActivationDepositUSDC = 5.0
	arbitrumNativeUSDC         = "0xaf88d065e77c8cC2239327C5EDb3A432268e5831"
	baseNativeUSDC             = "0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913"
)

// TokenVault represents an isolated Lighter Core Master + Strategy Subaccount pair assigned to one launch token.
//   - Master account holds the bonding-curve USDC reserve (never opens leveraged positions; cannot be liquidated).
//   - Subaccount belongs to that exact Master (0 USDC internal transfer fee) and runs 24h Perps / Spot Rewards.
type TokenVault struct {
	ID                 string `json:"id"`
	MasterAddress      string `json:"masterAddress"`
	MasterAccountIndex int64  `json:"masterAccountIndex"`
	SubaccountIndex    int64  `json:"subaccountIndex"`
	MasterAPIKeyIndex  uint8  `json:"masterApiKeyIndex"`
	SubAPIKeyIndex     uint8  `json:"subApiKeyIndex"`
	ActivationChainID  string `json:"activationChainId"`
	ActivationTxHash   string `json:"activationTxHash,omitempty"`
	Status             string `json:"status"` // PROVISIONING | ACTIVATING | READY | ASSIGNED | FAILED
	AssignedLaunchID   string `json:"assignedLaunchId,omitempty"`
	ErrorMsg           string `json:"errorMsg,omitempty"`
	CreatedAt          int64  `json:"createdAt"`
	UpdatedAt          int64  `json:"updatedAt"`
}

type VaultPoolStatus struct {
	TargetReady          int    `json:"targetReady"`
	ReadyCount           int    `json:"readyCount"`
	ActivatingCount      int    `json:"activatingCount"`
	AssignedCount        int    `json:"assignedCount"`
	FailedCount          int    `json:"failedCount"`
	AutoRefillConfigured bool   `json:"autoRefillConfigured"`
	RefillChainID        string `json:"refillChainId"`
	TreasuryAccountIndex int64  `json:"treasuryAccountIndex"`
	CreationFeeUsdc      float64 `json:"creationFeeUsdc"`
}

type VaultPoolManager struct {
	cfg     Config
	db      *sql.DB
	lighter *LighterClient

	mu       sync.Mutex
	refillCh chan struct{}
	treasury int64
}

func NewVaultPoolManager(cfg Config, db *sql.DB, lighter *LighterClient) *VaultPoolManager {
	return &VaultPoolManager{
		cfg:      cfg,
		db:       db,
		lighter:  lighter,
		refillCh: make(chan struct{}, 1),
		treasury: cfg.TreasuryAccountIndex,
	}
}

func (m *VaultPoolManager) ExplorerAccountURL(accountIndex int64) string {
	if accountIndex <= 0 {
		return ""
	}
	base := strings.TrimRight(m.cfg.LighterExplorerBase, "/")
	if base == "" {
		base = "https://app.lighter.xyz/explorer"
	}
	return fmt.Sprintf("%s/accounts/%d", base, accountIndex)
}

func (m *VaultPoolManager) ExplorerTxURL(txHash string) string {
	clean := strings.TrimSpace(txHash)
	if clean == "" {
		return ""
	}
	clean = strings.TrimPrefix(strings.TrimPrefix(clean, "0x"), "0X")
	if clean == "" {
		return ""
	}
	base := strings.TrimRight(m.cfg.LighterExplorerBase, "/")
	if base == "" {
		base = "https://app.lighter.xyz/explorer"
	}
	return fmt.Sprintf("%s/logs/%s", base, clean)
}

func (m *VaultPoolManager) ResolveTreasuryAccountIndex(ctx context.Context) int64 {
	m.mu.Lock()
	idx := m.treasury
	m.mu.Unlock()
	if idx > 0 {
		return idx
	}
	if !evmAddrRe.MatchString(m.cfg.TreasuryAddress) {
		return 0
	}
	snap := m.lighter.FetchCoreAccount(ctx, m.cfg.TreasuryAddress)
	if snap.Found && snap.Source == "MAINNET_CORE" && snap.AccountIndex > 0 {
		m.mu.Lock()
		m.treasury = snap.AccountIndex
		m.mu.Unlock()
		return snap.AccountIndex
	}
	return 0
}

func (m *VaultPoolManager) Start(ctx context.Context) {
	go func() {
		// Initial check on startup
		m.ResolveTreasuryAccountIndex(ctx)
		m.tick(ctx)

		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.refillCh:
				m.tick(ctx)
			case <-ticker.C:
				m.tick(ctx)
			}
		}
	}()
}

func (m *VaultPoolManager) TriggerRefill() {
	select {
	case m.refillCh <- struct{}{}:
	default:
	}
}

func (m *VaultPoolManager) Status() VaultPoolStatus {
	st := VaultPoolStatus{
		TargetReady:          m.cfg.VaultPoolTarget,
		AutoRefillConfigured: m.cfg.RefillPrivateKey != "" && m.cfg.RefillRPCURL != "",
		RefillChainID:        m.cfg.RefillChainID,
		TreasuryAccountIndex: m.treasury,
		CreationFeeUsdc:      m.cfg.LaunchCreationFeeUSDC,
	}
	if m.db == nil {
		return st
	}
	rows, err := m.db.Query(`SELECT status, COUNT(*) FROM token_vault_pool GROUP BY status`)
	if err != nil {
		return st
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		var cnt int
		if rows.Scan(&s, &cnt) == nil {
			switch s {
			case "READY":
				st.ReadyCount = cnt
			case "PROVISIONING", "ACTIVATING":
				st.ActivatingCount += cnt
			case "ASSIGNED":
				st.AssignedCount = cnt
			case "FAILED":
				st.FailedCount = cnt
			}
		}
	}
	return st
}

// releaseExpiredReservedVaults returns stale web-launch vault reservations (>6m old) back to READY.
func (m *VaultPoolManager) releaseExpiredReservedVaults() {
	if m.db == nil {
		return
	}
	cutoff := time.Now().Add(-6 * time.Minute).UnixMilli()
	_, _ = m.db.Exec(`
		UPDATE token_vault_pool SET status='READY', assigned_launch_id='', updated_at=?
		WHERE status='RESERVED' AND updated_at < ?
	`, time.Now().UnixMilli(), cutoff)
}

// ReserveReadyVault temporarily reserves one READY Master+Subaccount vault pair for a pending web launch signature.
func (m *VaultPoolManager) ReserveReadyVault(holdID string) (*TokenVault, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseExpiredReservedVaults()

	tx, err := m.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var v TokenVault
	err = tx.QueryRow(`
		SELECT id, master_address, master_account_index, subaccount_index,
		       master_api_key_index, sub_api_key_index, activation_chain_id, activation_tx_hash,
		       status, assigned_launch_id, error_msg, created_at, updated_at
		FROM token_vault_pool
		WHERE status='READY' AND assigned_launch_id='' AND master_account_index > 0 AND subaccount_index > 0
		ORDER BY created_at ASC LIMIT 1
	`).Scan(
		&v.ID, &v.MasterAddress, &v.MasterAccountIndex, &v.SubaccountIndex,
		&v.MasterAPIKeyIndex, &v.SubAPIKeyIndex, &v.ActivationChainID, &v.ActivationTxHash,
		&v.Status, &v.AssignedLaunchID, &v.ErrorMsg, &v.CreatedAt, &v.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		m.TriggerRefill()
		return nil, errors.New("token vault pool has 0 ready Master+Subaccount vaults right now — configure REFILL_PRIVATE_KEY or register a vault")
	}
	if err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	res, err := tx.Exec(`
		UPDATE token_vault_pool SET status='RESERVED', assigned_launch_id=?, updated_at=?
		WHERE id=? AND status='READY' AND assigned_launch_id=''
	`, holdID, now, v.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errors.New("vault already claimed; retry")
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	v.Status = "RESERVED"
	v.AssignedLaunchID = holdID
	v.UpdatedAt = now
	return &v, nil
}

// CommitReservedVault promotes a reserved vault to ASSIGNED once the user's L2Transfer succeeds on Lighter Core.
func (m *VaultPoolManager) CommitReservedVault(vaultID, holdID, launchID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UnixMilli()
	res, err := m.db.Exec(`
		UPDATE token_vault_pool SET status='ASSIGNED', assigned_launch_id=?, updated_at=?
		WHERE id=? AND status='RESERVED' AND assigned_launch_id=?
	`, launchID, now, vaultID, holdID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("reserved vault no longer available")
	}
	m.TriggerRefill()
	return nil
}

// ReleaseReservedVault returns a reserved vault back to READY when a user cancels or signature fails.
func (m *VaultPoolManager) ReleaseReservedVault(vaultID, holdID string) {
	if strings.TrimSpace(vaultID) == "" || m.db == nil {
		return
	}
	_, _ = m.db.Exec(`
		UPDATE token_vault_pool SET status='READY', assigned_launch_id='', updated_at=?
		WHERE id=? AND status='RESERVED' AND assigned_launch_id=?
	`, time.Now().UnixMilli(), vaultID, holdID)
}

// AcquireReadyVault atomically pops a pre-warmed READY Master+Subaccount vault pair for a new token launch
// and immediately triggers background refill so the buffer returns to VaultPoolTarget (default 5).
func (m *VaultPoolManager) AcquireReadyVault(launchID string) (*TokenVault, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseExpiredReservedVaults()

	tx, err := m.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var v TokenVault
	err = tx.QueryRow(`
		SELECT id, master_address, master_account_index, subaccount_index,
		       master_api_key_index, sub_api_key_index, activation_chain_id, activation_tx_hash,
		       status, assigned_launch_id, error_msg, created_at, updated_at
		FROM token_vault_pool
		WHERE status='READY' AND assigned_launch_id='' AND master_account_index > 0 AND subaccount_index > 0
		ORDER BY created_at ASC LIMIT 1
	`).Scan(
		&v.ID, &v.MasterAddress, &v.MasterAccountIndex, &v.SubaccountIndex,
		&v.MasterAPIKeyIndex, &v.SubAPIKeyIndex, &v.ActivationChainID, &v.ActivationTxHash,
		&v.Status, &v.AssignedLaunchID, &v.ErrorMsg, &v.CreatedAt, &v.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		m.TriggerRefill()
		return nil, errors.New("token vault pool is temporarily refilling (0 ready Master+Subaccount pairs) — try again in a few seconds")
	}
	if err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	res, err := tx.Exec(`
		UPDATE token_vault_pool SET status='ASSIGNED', assigned_launch_id=?, updated_at=?
		WHERE id=? AND status='READY' AND assigned_launch_id=''
	`, launchID, now, v.ID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errors.New("vault already claimed; retry")
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	v.Status = "ASSIGNED"
	v.AssignedLaunchID = launchID
	v.UpdatedAt = now

	m.TriggerRefill()
	return &v, nil
}

// ReleaseVault returns an assigned vault back to READY if launch settlement fails before any funds arrive.
func (m *VaultPoolManager) ReleaseVault(vaultID string) {
	if strings.TrimSpace(vaultID) == "" || m.db == nil {
		return
	}
	_, _ = m.db.Exec(`
		UPDATE token_vault_pool SET status='READY', assigned_launch_id='', updated_at=?
		WHERE id=? AND status='ASSIGNED'
	`, time.Now().UnixMilli(), vaultID)
}

func (m *VaultPoolManager) GetVaultForLaunch(launchID string) (*TokenVault, error) {
	var v TokenVault
	err := m.db.QueryRow(`
		SELECT id, master_address, master_account_index, subaccount_index,
		       master_api_key_index, sub_api_key_index, activation_chain_id, activation_tx_hash,
		       status, assigned_launch_id, error_msg, created_at, updated_at
		FROM token_vault_pool WHERE assigned_launch_id=? LIMIT 1
	`, launchID).Scan(
		&v.ID, &v.MasterAddress, &v.MasterAccountIndex, &v.SubaccountIndex,
		&v.MasterAPIKeyIndex, &v.SubAPIKeyIndex, &v.ActivationChainID, &v.ActivationTxHash,
		&v.Status, &v.AssignedLaunchID, &v.ErrorMsg, &v.CreatedAt, &v.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// RegisterManualVault imports a pre-funded L1 private key into the vault pool, encrypts it with HKDF+AAD,
// verifies its Lighter Core account index, creates its isolated Strategy Subaccount, and marks it READY.
func (m *VaultPoolManager) RegisterManualVault(ctx context.Context, privInput string) (*TokenVault, error) {
	privHex, addr, err := ImportEvmPrivateKey(privInput)
	if err != nil {
		return nil, err
	}
	vaultID := uid("vlt")
	encPriv, err := encryptScopedSecret(privHex, m.cfg.WalletEncKey, nil, tokenVaultScope(vaultID, "master"))
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	_, err = m.db.Exec(`
		INSERT INTO token_vault_pool (
			id, master_address, enc_master_privkey, activation_chain_id, status, created_at, updated_at
		) VALUES (?, ?, ?, 'manual', 'ACTIVATING', ?, ?)
	`, vaultID, addr, encPriv, now, now)
	if err != nil {
		return nil, err
	}

	if err := m.finalizeSingleVault(ctx, vaultID, addr); err != nil {
		return nil, err
	}
	var v TokenVault
	_ = m.db.QueryRow(`
		SELECT id, master_address, master_account_index, subaccount_index,
		       master_api_key_index, sub_api_key_index, activation_chain_id, activation_tx_hash,
		       status, assigned_launch_id, error_msg, created_at, updated_at
		FROM token_vault_pool WHERE id=? LIMIT 1
	`, vaultID).Scan(
		&v.ID, &v.MasterAddress, &v.MasterAccountIndex, &v.SubaccountIndex,
		&v.MasterAPIKeyIndex, &v.SubAPIKeyIndex, &v.ActivationChainID, &v.ActivationTxHash,
		&v.Status, &v.AssignedLaunchID, &v.ErrorMsg, &v.CreatedAt, &v.UpdatedAt,
	)
	return &v, nil
}

// tick finalizes activating vaults and provisions new vaults via Arbitrum/Base when below VaultPoolTarget.
func (m *VaultPoolManager) tick(ctx context.Context) {
	if m.db == nil || m.cfg.AllowPaperTrading {
		return
	}
	m.releaseExpiredReservedVaults()
	m.finalizePendingVaults(ctx)

	if m.cfg.RefillPrivateKey == "" || m.cfg.RefillRPCURL == "" {
		return
	}
	st := m.Status()
	inFlight := st.ReadyCount + st.ActivatingCount
	deficit := m.cfg.VaultPoolTarget - inFlight
	if deficit <= 0 {
		return
	}
	// Provision one new vault per tick to avoid nonce collisions on the Arbitrum/Base refill wallet.
	if err := m.provisionNewVault(ctx); err != nil {
		log.Printf("vault pool auto-refill skipped/error: %v", err)
	}
}

func (m *VaultPoolManager) finalizePendingVaults(ctx context.Context) {
	rows, err := m.db.Query(`
		SELECT id, master_address FROM token_vault_pool
		WHERE status IN ('PROVISIONING', 'ACTIVATING')
		ORDER BY created_at ASC LIMIT 10
	`)
	if err != nil {
		return
	}
	type pending struct {
		id   string
		addr string
	}
	var list []pending
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.addr) == nil {
			list = append(list, p)
		}
	}
	_ = rows.Close()

	for _, p := range list {
		if err := m.finalizeSingleVault(ctx, p.id, p.addr); err != nil {
			if !strings.Contains(err.Error(), "waiting for initial 5 USDC") {
				log.Printf("vault pool: finalize %s (%s): %v", p.id, shortAddress(p.addr), err)
			}
			_, _ = m.db.Exec(`UPDATE token_vault_pool SET error_msg=?, updated_at=? WHERE id=?`,
				err.Error(), time.Now().UnixMilli(), p.id)
		}
	}
}

func (m *VaultPoolManager) finalizeSingleVault(ctx context.Context, vaultID, masterAddr string) error {
	accounts := m.lighter.FetchCoreAccountsByL1(ctx, masterAddr)
	if len(accounts) == 0 {
		return errors.New("waiting for initial 5 USDC activation deposit on Lighter Core")
	}

	var masterIdx, subIdx int64
	var masterAvail float64
	for _, a := range accounts {
		if a.AccountIndex > 0 && a.AccountIndex <= txtypes.MaxMasterAccountIndex {
			if masterIdx == 0 || a.AccountIndex < masterIdx {
				masterIdx = a.AccountIndex
				masterAvail = math.Max(a.AvailableUsdc, a.TotalAssetValue)
			}
		} else if a.AccountIndex >= txtypes.MinSubAccountIndex {
			if subIdx == 0 {
				subIdx = a.AccountIndex
			}
		}
	}
	if masterIdx <= 0 {
		return errors.New("master account index not yet assigned")
	}
	_, _ = m.db.Exec(`UPDATE token_vault_pool SET master_account_index=?, updated_at=? WHERE id=? AND master_account_index=0`,
		masterIdx, time.Now().UnixMilli(), vaultID)

	masterPriv, err := m.decryptVaultMasterKey(vaultID)
	if err != nil {
		return err
	}

	// 1. Register Master API key (automatically signs ChangePubKey L1 ownership proof & waits for sequencer confirmation)
	masterTxClient, masterAPIKey, err := m.ensureVaultAPIKey(ctx, vaultID, "master_api", masterIdx, masterPriv)
	if err != nil {
		return fmt.Errorf("register master API key: %w", err)
	}
	m.ensureVaultReferralApplied(ctx, vaultID, masterAddr, masterTxClient)

	// 2. Create isolated Strategy Subaccount if not yet present
	if subIdx <= 0 {
		subTx, err := masterTxClient.GetCreateSubAccountTransaction(nil)
		if err != nil {
			return fmt.Errorf("build CreateSubAccount tx: %w", err)
		}
		if _, err := m.lighter.SendSignedTx(ctx, subTx); err != nil {
			return fmt.Errorf("send CreateSubAccount tx: %w", err)
		}
		// Poll for newly allocated subaccount index
		for i := 0; i < 10; i++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(1000 * time.Millisecond):
			}
			refreshed := m.lighter.FetchCoreAccountsByL1(ctx, masterAddr)
			for _, a := range refreshed {
				if a.AccountIndex >= txtypes.MinSubAccountIndex {
					subIdx = a.AccountIndex
					break
				}
			}
			if subIdx > 0 {
				break
			}
		}
		if subIdx <= 0 {
			return errors.New("subaccount creation pending confirmation on Lighter Core")
		}
	}
	_, _ = m.db.Exec(`UPDATE token_vault_pool SET subaccount_index=?, updated_at=? WHERE id=? AND subaccount_index=0`,
		subIdx, time.Now().UnixMilli(), vaultID)

	// 3. Register Subaccount API key
	_, subAPIKey, err := m.ensureVaultAPIKey(ctx, vaultID, "sub_api", subIdx, masterPriv)
	if err != nil {
		return fmt.Errorf("register subaccount API key: %w", err)
	}

	// 4. Sweep initial activation 5 USDC back to Treasury so empty Master starts at ~0.00 USDC (no funds trapped)
	treasuryIdx := m.ResolveTreasuryAccountIndex(ctx)
	if treasuryIdx > 0 && treasuryIdx != masterIdx && masterAvail >= 1.05 {
		authTok, _ := masterTxClient.GetAuthToken(time.Now().Add(5 * time.Minute))
		var sweptAmt float64
		var sweepTxHash string
		sweepErr := m.lighter.ExecuteCoreTransferWithRetry(ctx, masterIdx, treasuryIdx, authTok, func(fee TransferFeeInfo) error {
			sweepAmt := math.Floor((masterAvail-fee.TransferFeeUSDC-0.01)*1e6) / 1e6
			if sweepAmt < 1.0 {
				return nil
			}
			txInfo, tErr := masterTxClient.GetTransferTransaction(&lightertypes.TransferTxReq{
				ToAccountIndex: treasuryIdx,
				AssetIndex:     usdcAssetIndex,
				FromRouteType:  txtypes.AssetRouteType_Perps,
				ToRouteType:    txtypes.AssetRouteType_Perps,
				Amount:         int64(math.Round(sweepAmt * 1e6)),
				USDCFee:        fee.RawFee,
				Memo:           EncodeLightFunMemo(MemoOpVaultInitSweep, vaultID, 0),
			}, nil)
			if tErr != nil {
				return tErr
			}
			sig, sErr := SignL1PersonalMessage(masterPriv, txInfo.GetL1SignatureBody(m.cfg.LighterChainID))
			if sErr != nil {
				return sErr
			}
			txInfo.L1Sig = sig
			h, sendErr := m.lighter.SendSignedTx(ctx, txInfo)
			if sendErr == nil {
				sweptAmt = sweepAmt
				sweepTxHash = h
			}
			return sendErr
		})
		if sweepErr != nil {
			log.Printf("vault pool: initial sweep master=#%d -> treasury=#%d skipped/err: %v", masterIdx, treasuryIdx, sweepErr)
		} else if sweptAmt > 0 {
			log.Printf("vault pool: swept $%.2f activation USDC from master=#%d -> treasury=#%d (tx=%s)",
				sweptAmt, masterIdx, treasuryIdx, shortAddress(sweepTxHash))
		}
	}

	now := time.Now().UnixMilli()
	_, err = m.db.Exec(`
		UPDATE token_vault_pool SET
			master_account_index=?, subaccount_index=?,
			master_api_key_index=?, enc_master_api_privkey=?, master_api_pubkey=?,
			sub_api_key_index=?, enc_sub_api_privkey=?, sub_api_pubkey=?,
			status='READY', error_msg='', updated_at=?
		WHERE id=?
	`, masterIdx, subIdx,
		int(masterAPIKey.APIKeyIndex), masterAPIKey.EncPriv, masterAPIKey.PubKey,
		int(subAPIKey.APIKeyIndex), subAPIKey.EncPriv, subAPIKey.PubKey,
		now, vaultID,
	)
	if err == nil {
		log.Printf("vault pool: vault %s READY (master=#%d sub=#%d addr=%s)", vaultID, masterIdx, subIdx, shortAddress(masterAddr))
	}
	return err
}

type vaultAPIKeyBundle struct {
	APIKeyIndex uint8
	EncPriv     string
	PubKey      string
}

func (m *VaultPoolManager) ensureVaultAPIKey(
	ctx context.Context,
	vaultID, role string,
	accountIndex int64,
	masterL1Priv string,
) (*lighterclient.TxClient, *vaultAPIKeyBundle, error) {
	colPriv, colPub, colIdx := "enc_master_api_privkey", "master_api_pubkey", "master_api_key_index"
	if role == "sub_api" {
		colPriv, colPub, colIdx = "enc_sub_api_privkey", "sub_api_pubkey", "sub_api_key_index"
	}

	var encPriv, pubHex string
	var keyIdx int
	_ = m.db.QueryRow(fmt.Sprintf(`SELECT %s, %s, %s FROM token_vault_pool WHERE id=? LIMIT 1`, colPriv, colPub, colIdx), vaultID).
		Scan(&encPriv, &pubHex, &keyIdx)
	if keyIdx <= 0 {
		keyIdx = int(defaultLighterAPIKeyIndex)
	}

	var apiPrivHex string
	scope := tokenVaultScope(vaultID, role)
	if encPriv != "" && pubHex != "" {
		if dec, _, err := decryptScopedSecret(encPriv, m.cfg.WalletEncKey, nil, scope); err == nil && dec != "" {
			apiPrivHex = dec
		}
	}
	if apiPrivHex == "" {
		priv, pub, err := lighterclient.GenerateAPIKey()
		if err != nil {
			return nil, nil, err
		}
		enc, err := encryptScopedSecret(priv, m.cfg.WalletEncKey, nil, scope)
		if err != nil {
			return nil, nil, err
		}
		apiPrivHex, pubHex, encPriv = priv, pub, enc
		// Persist immediately so any retry reuses the exact same keypair instead of regenerating.
		_, _ = m.db.Exec(
			fmt.Sprintf(`UPDATE token_vault_pool SET %s=?, %s=?, %s=?, updated_at=? WHERE id=?`, colIdx, colPriv, colPub),
			keyIdx, encPriv, pubHex, time.Now().UnixMilli(), vaultID,
		)
	}

	httpClient := lighterhttp.NewClient(m.cfg.LighterAPIBase)
	txClient, err := lighterclient.NewTxClient(httpClient, apiPrivHex, accountIndex, uint8(keyIdx), m.cfg.LighterChainID)
	if err != nil {
		return nil, nil, err
	}
	if err := txClient.Check(); err != nil {
		pubBytes, pErr := hex.DecodeString(strings.TrimPrefix(strings.TrimPrefix(pubHex, "0x"), "0X"))
		if pErr != nil || len(pubBytes) != 40 {
			return nil, nil, errors.New("invalid vault API public key")
		}
		var pub40 [40]byte
		copy(pub40[:], pubBytes)
		cTx, cErr := txClient.GetChangePubKeyTransaction(&lightertypes.ChangePubKeyReq{PubKey: pub40}, nil)
		if cErr != nil {
			return nil, nil, cErr
		}
		l1Sig, sErr := SignL1PersonalMessage(masterL1Priv, cTx.GetL1SignatureBody())
		if sErr != nil {
			return nil, nil, sErr
		}
		cTx.L1Sig = l1Sig
		if _, sendErr := m.lighter.SendSignedTx(ctx, cTx); sendErr != nil {
			return nil, nil, sendErr
		}
		// Wait briefly for Lighter sequencer to index the newly registered API key before follow-up txs.
		for i := 0; i < 10; i++ {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(600 * time.Millisecond):
			}
			if txClient.Check() == nil {
				break
			}
		}
	}
	return txClient, &vaultAPIKeyBundle{
		APIKeyIndex: uint8(keyIdx),
		EncPriv:     encPriv,
		PubKey:      pubHex,
	}, nil
}

func (m *VaultPoolManager) decryptVaultMasterKey(vaultID string) (string, error) {
	var enc string
	if err := m.db.QueryRow(`SELECT enc_master_privkey FROM token_vault_pool WHERE id=? LIMIT 1`, vaultID).Scan(&enc); err != nil {
		return "", err
	}
	pk, _, err := decryptScopedSecret(enc, m.cfg.WalletEncKey, nil, tokenVaultScope(vaultID, "master"))
	return pk, err
}

func (m *VaultPoolManager) buildVaultTxClient(ctx context.Context, vaultID string, isSubaccount bool) (*lighterclient.TxClient, string, int64, error) {
	var masterIdx, subIdx int64
	var encAPI, pubAPI string
	var keyIdx int
	role := "master_api"
	query := `SELECT master_account_index, subaccount_index, master_api_key_index, enc_master_api_privkey, master_api_pubkey FROM token_vault_pool WHERE id=? LIMIT 1`
	if isSubaccount {
		role = "sub_api"
		query = `SELECT master_account_index, subaccount_index, sub_api_key_index, enc_sub_api_privkey, sub_api_pubkey FROM token_vault_pool WHERE id=? LIMIT 1`
	}
	if err := m.db.QueryRow(query, vaultID).Scan(&masterIdx, &subIdx, &keyIdx, &encAPI, &pubAPI); err != nil {
		return nil, "", 0, err
	}
	targetIdx := masterIdx
	if isSubaccount {
		targetIdx = subIdx
	}
	if targetIdx <= 0 {
		return nil, "", 0, errors.New("token vault account index not initialized")
	}
	masterPriv, err := m.decryptVaultMasterKey(vaultID)
	if err != nil {
		return nil, "", 0, err
	}
	if encAPI == "" {
		tc, _, err := m.ensureVaultAPIKey(ctx, vaultID, role, targetIdx, masterPriv)
		return tc, masterPriv, targetIdx, err
	}
	apiPriv, _, err := decryptScopedSecret(encAPI, m.cfg.WalletEncKey, nil, tokenVaultScope(vaultID, role))
	if err != nil {
		return nil, "", 0, err
	}
	httpClient := lighterhttp.NewClient(m.cfg.LighterAPIBase)
	tc, err := lighterclient.NewTxClient(httpClient, apiPriv, targetIdx, uint8(keyIdx), m.cfg.LighterChainID)
	if err != nil {
		return nil, "", 0, err
	}
	return tc, masterPriv, targetIdx, nil
}

// TransferInternal moves USDC with 0 USDC fee between a token's Master vault and its own Strategy Subaccount.
func (m *VaultPoolManager) TransferInternal(ctx context.Context, vaultID string, masterToSub bool, amountUsdc float64, memo [32]byte) (string, error) {
	if amountUsdc < 0.01 {
		return "", nil
	}
	var masterIdx, subIdx int64
	if err := m.db.QueryRow(`SELECT master_account_index, subaccount_index FROM token_vault_pool WHERE id=? LIMIT 1`, vaultID).
		Scan(&masterIdx, &subIdx); err != nil {
		return "", err
	}
	tc, masterPriv, fromIdx, err := m.buildVaultTxClient(ctx, vaultID, !masterToSub)
	if err != nil {
		return "", err
	}
	toIdx := subIdx
	if !masterToSub {
		toIdx = masterIdx
	}
	authTok, _ := tc.GetAuthToken(time.Now().Add(5 * time.Minute))
	var txHash string
	err = m.lighter.ExecuteCoreTransferWithRetry(ctx, fromIdx, toIdx, authTok, func(fee TransferFeeInfo) error {
		txInfo, tErr := tc.GetTransferTransaction(&lightertypes.TransferTxReq{
			ToAccountIndex: toIdx,
			AssetIndex:     usdcAssetIndex,
			FromRouteType:  txtypes.AssetRouteType_Perps,
			ToRouteType:    txtypes.AssetRouteType_Perps,
			Amount:         int64(math.Round(amountUsdc * 1e6)),
			USDCFee:        fee.RawFee,
			Memo:           memo,
		}, nil)
		if tErr != nil {
			return tErr
		}
		sig, sErr := SignL1PersonalMessage(masterPriv, txInfo.GetL1SignatureBody(m.cfg.LighterChainID))
		if sErr != nil {
			return sErr
		}
		txInfo.L1Sig = sig
		h, sendErr := m.lighter.SendSignedTx(ctx, txInfo)
		if sendErr != nil {
			return sendErr
		}
		txHash = h
		return nil
	})
	return txHash, err
}

// TransferFromVault sends an asset (USDC or spot reward asset) from a token's Master or Subaccount to any Lighter account.
func (m *VaultPoolManager) TransferFromVault(
	ctx context.Context,
	vaultID string,
	fromSubaccount bool,
	toAccountIndex int64,
	assetIndex int16,
	fromRoute, toRoute uint8,
	rawAmount int64,
	memo [32]byte,
) (string, float64, error) {
	return m.transferFromVaultInternal(ctx, vaultID, fromSubaccount, toAccountIndex, assetIndex, fromRoute, toRoute, rawAmount, false, memo)
}

// TransferFromVaultNet deducts Lighter's live cross-account USDC transfer fee from grossRawAmount so the vault
// debits exactly grossRawAmount total (Amount + USDCFee == grossRawAmount) with zero bonding-curve reserve drift.
func (m *VaultPoolManager) TransferFromVaultNet(
	ctx context.Context,
	vaultID string,
	fromSubaccount bool,
	toAccountIndex int64,
	assetIndex int16,
	fromRoute, toRoute uint8,
	grossRawAmount int64,
	memo [32]byte,
) (string, float64, error) {
	return m.transferFromVaultInternal(ctx, vaultID, fromSubaccount, toAccountIndex, assetIndex, fromRoute, toRoute, grossRawAmount, true, memo)
}

func (m *VaultPoolManager) transferFromVaultInternal(
	ctx context.Context,
	vaultID string,
	fromSubaccount bool,
	toAccountIndex int64,
	assetIndex int16,
	fromRoute, toRoute uint8,
	rawAmount int64,
	deductFee bool,
	memo [32]byte,
) (string, float64, error) {
	if toAccountIndex <= 0 || rawAmount <= 0 {
		return "", 0, errors.New("valid recipient account index and positive amount required")
	}
	tc, masterPriv, fromIdx, err := m.buildVaultTxClient(ctx, vaultID, fromSubaccount)
	if err != nil {
		return "", 0, err
	}
	authTok, _ := tc.GetAuthToken(time.Now().Add(5 * time.Minute))
	var txHash string
	var usedFee float64
	err = m.lighter.ExecuteCoreTransferWithRetry(ctx, fromIdx, toAccountIndex, authTok, func(fee TransferFeeInfo) error {
		usedFee = fee.TransferFeeUSDC
		sendAmount := rawAmount
		if deductFee && assetIndex == usdcAssetIndex {
			sendAmount = rawAmount - fee.RawFee
			if sendAmount < 1_000_000 {
				return fmt.Errorf("payout ($%.2f) must exceed Lighter transfer fee ($%.2f) + $1.00 minimum",
					float64(rawAmount)/1e6, fee.TransferFeeUSDC)
			}
		}
		txInfo, tErr := tc.GetTransferTransaction(&lightertypes.TransferTxReq{
			ToAccountIndex: toAccountIndex,
			AssetIndex:     assetIndex,
			FromRouteType:  fromRoute,
			ToRouteType:    toRoute,
			Amount:         sendAmount,
			USDCFee:        fee.RawFee,
			Memo:           memo,
		}, nil)
		if tErr != nil {
			return tErr
		}
		sig, sErr := SignL1PersonalMessage(masterPriv, txInfo.GetL1SignatureBody(m.cfg.LighterChainID))
		if sErr != nil {
			return sErr
		}
		txInfo.L1Sig = sig
		h, sendErr := m.lighter.SendSignedTx(ctx, txInfo)
		if sendErr != nil {
			return sendErr
		}
		txHash = h
		return nil
	})
	return txHash, usedFee, err
}

// provisionNewVault generates a fresh Master keypair and activates it on Lighter Core via a 5 USDC
// cross-chain deposit intent from the configured Arbitrum/Base refill wallet.
func (m *VaultPoolManager) provisionNewVault(ctx context.Context) error {
	chainID := m.cfg.RefillChainID
	if chainID == "" {
		chainID = "42161"
	}
	usdcContract := arbitrumNativeUSDC
	if chainID == "8453" {
		usdcContract = baseNativeUSDC
	}

	privHex, masterAddr, err := GenerateEvmKeypair()
	if err != nil {
		return err
	}
	vaultID := uid("vlt")
	encPriv, err := encryptScopedSecret(privHex, m.cfg.WalletEncKey, nil, tokenVaultScope(vaultID, "master"))
	if err != nil {
		return err
	}

	intent, err := m.lighter.CreateDepositIntent(ctx, chainID, masterAddr, vaultActivationDepositUSDC)
	if err != nil {
		return fmt.Errorf("create activation deposit intent: %w", err)
	}

	txHash, err := sendERC20TransferEVM(
		ctx,
		m.cfg.RefillRPCURL,
		chainID,
		m.cfg.RefillPrivateKey,
		usdcContract,
		intent.IntentAddress,
		big.NewInt(int64(math.Round(vaultActivationDepositUSDC*1e6))),
	)
	if err != nil {
		return fmt.Errorf("send 5 USDC activation tx on chain %s: %w", chainID, err)
	}

	now := time.Now().UnixMilli()
	_, err = m.db.Exec(`
		INSERT INTO token_vault_pool (
			id, master_address, enc_master_privkey, activation_chain_id, activation_tx_hash,
			status, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, 'ACTIVATING', ?, ?)
	`, vaultID, masterAddr, encPriv, chainID, txHash, now, now)
	if err == nil {
		log.Printf("vault pool: activating %s (addr=%s chain=%s tx=%s)", vaultID, shortAddress(masterAddr), chainID, shortAddress(txHash))
	}
	return err
}

// sendERC20TransferEVM broadcasts a signed EIP-155 ERC-20 transfer(address,uint256) on Arbitrum or Base.
func sendERC20TransferEVM(ctx context.Context, rpcURL, chainIDStr, privHex, tokenAddr, toAddr string, amount *big.Int) (string, error) {
	chainIDInt, err := strconv.ParseInt(strings.TrimSpace(chainIDStr), 10, 64)
	if err != nil || chainIDInt <= 0 {
		return "", errors.New("invalid refill chain ID")
	}
	privKey, err := ethcrypto.HexToECDSA(strings.TrimPrefix(strings.TrimSpace(privHex), "0x"))
	if err != nil {
		return "", fmt.Errorf("invalid REFILL_PRIVATE_KEY: %w", err)
	}
	fromAddr := ethcrypto.PubkeyToAddress(privKey.PublicKey).Hex()

	httpCli := &http.Client{Timeout: 10 * time.Second}
	rpcCall := func(payload string) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, rpcURL, strings.NewReader(payload))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := httpCli.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		var out struct {
			Result string `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return "", err
		}
		if out.Error != nil {
			return "", errors.New(out.Error.Message)
		}
		if !strings.HasPrefix(out.Result, "0x") {
			return "", errors.New("empty RPC result")
		}
		return out.Result, nil
	}

	// Pre-check ERC-20 balance on refill wallet so we never broadcast a reverting transfer.
	balCall := "0x70a08231" + fmt.Sprintf("%064x", common.HexToAddress(fromAddr).Big())
	if balHex, bErr := rpcCall(fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_call","params":[{"to":"%s","data":"%s"},"latest"],"id":0}`, tokenAddr, balCall)); bErr == nil {
		if bal, ok := new(big.Int).SetString(strings.TrimPrefix(balHex, "0x"), 16); ok && bal.Cmp(amount) < 0 {
			haveUsdc := float64(bal.Int64()) / 1e6
			needUsdc := float64(amount.Int64()) / 1e6
			return "", fmt.Errorf("refill wallet USDC balance too low on chain %s (have $%.2f, need $%.2f)", chainIDStr, haveUsdc, needUsdc)
		}
	}

	nonceHex, err := rpcCall(fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_getTransactionCount","params":["%s","pending"],"id":1}`, fromAddr))
	if err != nil {
		return "", fmt.Errorf("get nonce: %w", err)
	}
	nonce, err := strconv.ParseUint(strings.TrimPrefix(nonceHex, "0x"), 16, 64)
	if err != nil {
		return "", err
	}
	gasPriceHex, err := rpcCall(`{"jsonrpc":"2.0","method":"eth_gasPrice","params":[],"id":2}`)
	gasPrice := big.NewInt(100_000_000) // 0.1 gwei default for Arbitrum/Base
	if err == nil {
		if parsed, ok := new(big.Int).SetString(strings.TrimPrefix(gasPriceHex, "0x"), 16); ok && parsed.Sign() > 0 {
			// Add 50% headroom with a 0.01 gwei floor for fast Base/Arbitrum next-block inclusion
			gasPrice = new(big.Int).Div(new(big.Int).Mul(parsed, big.NewInt(15)), big.NewInt(10))
			minFloor := big.NewInt(10_000_000) // 0.01 gwei
			if gasPrice.Cmp(minFloor) < 0 {
				gasPrice = minFloor
			}
		}
	}

	// ERC-20 transfer(address,uint256) selector = 0xa9059cbb
	data := make([]byte, 4+32*2)
	copy(data[0:4], []byte{0xa9, 0x05, 0x9c, 0xbb})
	copy(data[4+12:4+32], common.HexToAddress(toAddr).Bytes())
	amtBytes := amount.Bytes()
	if len(amtBytes) > 32 {
		return "", errors.New("amount overflow")
	}
	copy(data[4+32+(32-len(amtBytes)):4+64], amtBytes)

	to := common.HexToAddress(tokenAddr)
	tx := ethtypes.NewTx(&ethtypes.LegacyTx{
		Nonce:    nonce,
		To:       &to,
		Value:    big.NewInt(0),
		Gas:      120_000,
		GasPrice: gasPrice,
		Data:     data,
	})
	signed, err := ethtypes.SignTx(tx, ethtypes.NewEIP155Signer(big.NewInt(chainIDInt)), privKey)
	if err != nil {
		return "", err
	}
	rawBytes, err := signed.MarshalBinary()
	if err != nil {
		return "", err
	}
	return rpcCall(fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_sendRawTransaction","params":["0x%s"],"id":3}`, hex.EncodeToString(rawBytes)))
}

// --- Structured 32-byte Lighter Core L2Transfer Memo Protocol ("LF01") ---

const (
	MemoOpCreate         byte = 0x01
	MemoOpBuy            byte = 0x02
	MemoOpSell           byte = 0x03
	MemoOpFeeToSub       byte = 0x04
	MemoOpFeeToTreasury  byte = 0x05
	MemoOpBuybackIn      byte = 0x06
	MemoOpRewardClaim    byte = 0x07
	MemoOpVaultInitSweep byte = 0x08
)

// EncodeLightFunMemo packs a compact, deterministic 32-byte tag for Lighter Core L2Transfer transactions:
// [0..3]="LF01" | [4]=op | [5..12]=sha256(launchID)[:8] | [13..20]=aux uint64 | [21..31]=reserved zeros.
func EncodeLightFunMemo(op byte, launchID string, aux uint64) [32]byte {
	var memo [32]byte
	copy(memo[0:4], []byte("LF01"))
	memo[4] = op
	h := sha256.Sum256([]byte(launchID))
	copy(memo[5:13], h[:8])
	for i := 0; i < 8; i++ {
		memo[13+i] = byte(aux >> (56 - 8*i))
	}
	return memo
}
