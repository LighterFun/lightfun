package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	lighterclient "github.com/elliottech/lighter-go/client"
	lightertypes "github.com/elliottech/lighter-go/types"
)

// LighterPartnerStatus reports non-secret backend configuration in /api/health.
// Zero extra fees are ever charged on Lighter Core orders; attribution is strictly zero-fee volume tracking.
type LighterPartnerStatus struct {
	ReferralConfigured     bool  `json:"referralConfigured"`
	IntegratorConfigured   bool  `json:"integratorConfigured"`
	IntegratorAccountIndex int64 `json:"integratorAccountIndex"`
}

func (e *Engine) PartnerStatus() LighterPartnerStatus {
	return LighterPartnerStatus{
		ReferralConfigured:     strings.TrimSpace(e.cfg.LighterReferralCode) != "",
		IntegratorConfigured:   e.cfg.LighterIntegratorAccountIndex > 0,
		IntegratorAccountIndex: e.cfg.LighterIntegratorAccountIndex,
	}
}

// buildZeroFeePartnerOpts attaches Lighter Partner Attribution (IntegratorAccountIndex) with STRICTLY ZERO fees.
// Zero-fee attribution works across all Lighter account types (Standard, Plus, Premium) without requiring
// ApproveIntegrator signatures and does NOT disqualify Lighter Referral Program kickbacks.
func buildZeroFeePartnerOpts(integratorAccountIndex, traderAccountIndex int64) *lightertypes.TransactOpts {
	if integratorAccountIndex <= 0 || traderAccountIndex <= 0 || integratorAccountIndex == traderAccountIndex {
		return nil
	}
	idx := integratorAccountIndex
	return &lightertypes.TransactOpts{
		TxAttributes: &lightertypes.L2TxAttributes{
			IntegratorAccountIndex: &idx,
		},
	}
}

func isPartnerAttributionError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "integrator") ||
		strings.Contains(low, "21520") ||
		strings.Contains(low, "21150") ||
		strings.Contains(low, "21149") ||
		strings.Contains(low, "not approved") ||
		strings.Contains(low, "attribution")
}

// ensureZeroFeeIntegratorApproved submits a one-time L2-only ApproveIntegrator transaction with
// strictly 0/0/0/0 fees so Lighter Core accepts Partner Attribution (IntegratorAccountIndex) on
// subsequent CreateOrder calls without requiring an L1 wallet signature or Plus/Premium tier.
func (e *Engine) ensureZeroFeeIntegratorApproved(ctx context.Context, address string, txClient *lighterclient.TxClient, keyIdx uint8, curNonce int64, force bool) (int64, bool) {
	if e == nil || txClient == nil || e.lighter == nil {
		return curNonce, false
	}
	integratorIdx := e.cfg.LighterIntegratorAccountIndex
	acctIdx := txClient.GetAccountIndex()
	if integratorIdx <= 0 || acctIdx <= 0 || integratorIdx == acctIdx {
		return curNonce, false
	}
	cacheKey := fmt.Sprintf("%d:%d", acctIdx, integratorIdx)
	if !force {
		if v, ok := e.integratorApproved.Load(cacheKey); ok && v.(bool) {
			return curNonce, true
		}
		if e.db != nil {
			var approvedIdx int64
			_ = e.db.QueryRow(`SELECT integrator_approved_index FROM lighter_api_keys WHERE address=? LIMIT 1`, strings.ToLower(strings.TrimSpace(address))).Scan(&approvedIdx)
			if approvedIdx == integratorIdx {
				e.integratorApproved.Store(cacheKey, true)
				return curNonce, true
			}
		}
	}

	req := &lightertypes.ApproveIntegratorTxReq{
		IntegratorAccountIndex: integratorIdx,
		MaxPerpsTakerFee:       0,
		MaxPerpsMakerFee:       0,
		MaxSpotTakerFee:        0,
		MaxSpotMakerFee:        0,
		ApprovalExpiry:         time.Now().Add(365 * 24 * time.Hour).UnixMilli(),
	}
	var opts *lightertypes.TransactOpts
	if curNonce >= 0 {
		n := curNonce
		opts = &lightertypes.TransactOpts{Nonce: &n}
	}
	txInfo, err := txClient.GetApproveIntegratorTx(req, opts)
	if err != nil {
		log.Printf("lighter zero-fee integrator sign failed (acct=%d -> %d): %v", acctIdx, integratorIdx, err)
		return curNonce, false
	}
	if _, err := e.lighter.SendSignedTx(ctx, txInfo); err != nil {
		if isLighterNonceError(err) {
			e.invalidateCoreNonce(acctIdx, keyIdx)
			curNonce = e.acquireCoreNonce(txClient, acctIdx, keyIdx)
			if curNonce >= 0 {
				n := curNonce
				txInfo, err = txClient.GetApproveIntegratorTx(req, &lightertypes.TransactOpts{Nonce: &n})
				if err == nil {
					_, err = e.lighter.SendSignedTx(ctx, txInfo)
				}
			}
		}
		if err != nil {
			log.Printf("lighter zero-fee integrator approve failed (acct=%d -> %d): %v", acctIdx, integratorIdx, err)
			return curNonce, false
		}
	}
	if curNonce >= 0 {
		e.advanceCoreNonce(acctIdx, keyIdx, curNonce)
		curNonce++
	}
	e.integratorApproved.Store(cacheKey, true)
	if e.db != nil {
		_, _ = e.db.Exec(`UPDATE lighter_api_keys SET integrator_approved_index=?, updated_at=? WHERE address=?`,
			integratorIdx, time.Now().UnixMilli(), strings.ToLower(strings.TrimSpace(address)))
	}
	log.Printf("lighter zero-fee integrator approved (acct=%d -> integrator=%d)", acctIdx, integratorIdx)
	return curNonce, true
}

// ApplyReferralCode calls Lighter's POST /api/v1/referral/use to permanently bind LightFun's
// Lighter referral code on a newly activated account (one-time, silent, non-blocking).
// Returns (alreadyBound=true, nil) when the account already had a referral code bound on Lighter.
func (c *LighterClient) ApplyReferralCode(ctx context.Context, authToken, l1Address, referralCode, tgUsername string) (bool, error) {
	code := strings.TrimSpace(referralCode)
	addr := toEIP55Address(l1Address)
	if code == "" || !evmAddrRe.MatchString(addr) || strings.TrimSpace(authToken) == "" || c.cfg.LighterAPIBase == "" {
		return false, errors.New("missing referral binding parameters")
	}

	form := url.Values{}
	form.Set("l1_address", addr)
	form.Set("referral_code", code)
	form.Set("source", "lightfun")
	if tg := strings.TrimPrefix(strings.TrimSpace(tgUsername), "@"); tg != "" {
		if len(tg) > 40 {
			tg = tg[:40]
		}
		form.Set("telegram", tg)
	}

	tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodPost, c.cfg.LighterAPIBase+"/api/v1/referral/use", strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", authToken)

	resp, err := c.http.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))

	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &out)

	if resp.StatusCode == http.StatusOK && (out.Code == 0 || out.Code == 200) {
		return false, nil
	}

	msg := strings.TrimSpace(out.Message)
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	low := strings.ToLower(msg)
	// Lighter permanently locks referral attribution at first signup (e.g. code 41003 or already bound/settled).
	// Treat as settled so we mark DB and never waste rate limit retrying existing Lighter accounts.
	if out.Code == 41003 ||
		strings.Contains(low, "already") ||
		strings.Contains(low, "settled") ||
		strings.Contains(low, "cannot change") ||
		strings.Contains(low, "not eligible") {
		return true, nil
	}

	if msg == "" {
		msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return false, errors.New(msg)
}

func (e *Engine) lookupTelegramUsernameForAddress(address string) string {
	if e.db == nil {
		return ""
	}
	var uname string
	_ = e.db.QueryRow(`
		SELECT u.username
		FROM tg_wallets w
		JOIN tg_users u ON u.telegram_id = w.telegram_id
		WHERE LOWER(w.address) = ?
		ORDER BY w.created_at ASC LIMIT 1
	`, strings.ToLower(strings.TrimSpace(address))).Scan(&uname)
	return strings.TrimSpace(uname)
}

// ensureWalletReferralAppliedAsync silently binds LIGHTER_REFERRAL_CODE once for a managed wallet
// after its Lighter API key is active. Never blocks trading or surfaces errors to users.
func (e *Engine) ensureWalletReferralAppliedAsync(address string, txClient *lighterclient.TxClient) {
	code := strings.TrimSpace(e.cfg.LighterReferralCode)
	if code == "" || txClient == nil || e.db == nil || e.lighter == nil {
		return
	}
	low := strings.ToLower(strings.TrimSpace(address))
	var applied int
	if err := e.db.QueryRow(`SELECT referral_applied FROM lighter_api_keys WHERE address=? LIMIT 1`, low).Scan(&applied); err != nil || applied != 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = e.applyWalletReferralOnce(ctx, low, code, txClient)
	}()
}

func (e *Engine) applyWalletReferralOnce(ctx context.Context, lowAddr, code string, txClient *lighterclient.TxClient) error {
	var applied int
	if err := e.db.QueryRow(`SELECT referral_applied FROM lighter_api_keys WHERE address=? LIMIT 1`, lowAddr).Scan(&applied); err != nil || applied != 0 {
		return nil
	}
	authTok, err := txClient.GetAuthToken(time.Now().Add(5 * time.Minute))
	if err != nil {
		return err
	}
	tgUser := e.lookupTelegramUsernameForAddress(lowAddr)
	already, err := e.lighter.ApplyReferralCode(ctx, authTok, lowAddr, code, tgUser)
	if err != nil {
		log.Printf("lighter referral bind skipped for %s: %v", shortAddress(lowAddr), err)
		return err
	}
	storedCode := code
	if already {
		storedCode = "existing"
	}
	_, _ = e.db.Exec(`UPDATE lighter_api_keys SET referral_applied=1, referral_code=?, updated_at=? WHERE address=?`,
		storedCode, time.Now().UnixMilli(), lowAddr)
	if !already {
		log.Printf("lighter referral code applied for %s", shortAddress(lowAddr))
	}
	return nil
}

// ensureVaultReferralApplied silently binds LIGHTER_REFERRAL_CODE once when a fresh Token Vault Master account activates.
func (m *VaultPoolManager) ensureVaultReferralApplied(ctx context.Context, vaultID, masterAddr string, masterTxClient *lighterclient.TxClient) {
	code := strings.TrimSpace(m.cfg.LighterReferralCode)
	if code == "" || masterTxClient == nil || m.db == nil || m.lighter == nil {
		return
	}
	var applied int
	if err := m.db.QueryRow(`SELECT referral_applied FROM token_vault_pool WHERE id=? LIMIT 1`, vaultID).Scan(&applied); err != nil || applied != 0 {
		return
	}
	authTok, err := masterTxClient.GetAuthToken(time.Now().Add(5 * time.Minute))
	if err != nil {
		return
	}
	already, err := m.lighter.ApplyReferralCode(ctx, authTok, masterAddr, code, "")
	if err != nil {
		log.Printf("vault pool: referral bind skipped for %s: %v", vaultID, err)
		return
	}
	_, _ = m.db.Exec(`UPDATE token_vault_pool SET referral_applied=1, updated_at=? WHERE id=?`,
		time.Now().UnixMilli(), vaultID)
	if !already {
		log.Printf("vault pool: lighter referral code applied for vault %s", vaultID)
	}
}
