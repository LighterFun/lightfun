package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	lighterclient "github.com/elliottech/lighter-go/client"
	lighterhttp "github.com/elliottech/lighter-go/client/http"
	lightertypes "github.com/elliottech/lighter-go/types"
	"github.com/elliottech/lighter-go/types/txtypes"
)

func TestSilentLighterReferralAndZeroFeePartnerAttribution(t *testing.T) {
	var hits int32
	var gotAuth, gotAddr, gotCode, gotSource, gotTg string
	var modeAlready atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/referral/use" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		atomic.AddInt32(&hits, 1)
		_ = r.ParseForm()
		gotAuth = r.Header.Get("Authorization")
		gotAddr = r.FormValue("l1_address")
		gotCode = r.FormValue("referral_code")
		gotSource = r.FormValue("source")
		gotTg = r.FormValue("telegram")
		w.Header().Set("Content-Type", "application/json")
		if modeAlready.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":41003,"message":"account already settled with referral"}`))
			return
		}
		_, _ = w.Write([]byte(`{"code":200,"message":"ok"}`))
	}))
	defer srv.Close()

	cfg := LoadConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "partner.db")
	cfg.LighterAPIBase = srv.URL
	cfg.LighterChainID = 304
	cfg.LighterReferralCode = "LIGHTFUN"
	cfg.LighterIntegratorAccountIndex = 777
	cfg.WalletEncKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	db, err := OpenDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer db.Close()

	hub := NewEventHub()
	lighter := NewLighterClient(cfg)
	eng := NewEngine(cfg, db, lighter, hub)

	// 1. PartnerStatus reports configured state without exposing secrets
	st := eng.PartnerStatus()
	if !st.ReferralConfigured || !st.IntegratorConfigured || st.IntegratorAccountIndex != 777 {
		t.Fatalf("unexpected PartnerStatus: %+v", st)
	}

	// 2. Wallet silent referral binding runs once and records referral_applied=1 in SQLite
	_, w, err := eng.EnsureTgUser(4242, "alice_trader", "Alice")
	if err != nil {
		t.Fatalf("EnsureTgUser: %v", err)
	}
	apiKey, err := eng.EnsureLighterAPIKey(w.Address, 12345)
	if err != nil {
		t.Fatalf("EnsureLighterAPIKey: %v", err)
	}
	txClient, err := lighterclient.NewTxClient(lighterhttp.NewClient(srv.URL), apiKey.APIPrivateKey, 12345, apiKey.APIKeyIndex, 304)
	if err != nil {
		t.Fatalf("NewTxClient: %v", err)
	}

	low := strings.ToLower(w.Address)
	if err := eng.applyWalletReferralOnce(context.Background(), low, cfg.LighterReferralCode, txClient); err != nil {
		t.Fatalf("applyWalletReferralOnce: %v", err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected 1 referral API call, got %d", hits)
	}
	if gotAuth == "" || !strings.EqualFold(gotAddr, w.Address) || gotCode != "LIGHTFUN" || gotSource != "lightfun" || gotTg != "alice_trader" {
		t.Fatalf("unexpected referral payload: auth=%q addr=%q code=%q source=%q tg=%q", gotAuth, gotAddr, gotCode, gotSource, gotTg)
	}

	// Second call must be a complete no-op (no duplicate API call / no rate-limit burn)
	if err := eng.applyWalletReferralOnce(context.Background(), low, cfg.LighterReferralCode, txClient); err != nil {
		t.Fatalf("second applyWalletReferralOnce: %v", err)
	}
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected idempotent 1 hit total, got %d", hits)
	}

	// 3. Existing Lighter user (41003 already bound) is treated as settled cleanly without error
	modeAlready.Store(true)
	_, w2, err := eng.EnsureTgUser(5252, "existing_user", "Bob")
	if err != nil {
		t.Fatalf("EnsureTgUser 2: %v", err)
	}
	apiKey2, err := eng.EnsureLighterAPIKey(w2.Address, 54321)
	if err != nil {
		t.Fatalf("EnsureLighterAPIKey 2: %v", err)
	}
	txClient2, err := lighterclient.NewTxClient(lighterhttp.NewClient(srv.URL), apiKey2.APIPrivateKey, 54321, apiKey2.APIKeyIndex, 304)
	if err != nil {
		t.Fatalf("NewTxClient 2: %v", err)
	}
	low2 := strings.ToLower(w2.Address)
	if err := eng.applyWalletReferralOnce(context.Background(), low2, cfg.LighterReferralCode, txClient2); err != nil {
		t.Fatalf("existing user referral should settle cleanly, got err=%v", err)
	}
	var applied2 int
	var storedCode2 string
	_ = db.QueryRow(`SELECT referral_applied, referral_code FROM lighter_api_keys WHERE address=?`, low2).Scan(&applied2, &storedCode2)
	if applied2 != 1 || storedCode2 != "existing" {
		t.Fatalf("expected existing user marked settled, got applied=%d code=%q", applied2, storedCode2)
	}

	// 4. Vault silent referral binding
	modeAlready.Store(false)
	vaultID := "vlt_ref_test"
	now := time.Now().UnixMilli()
	_, err = db.Exec(`INSERT INTO token_vault_pool (id, master_address, enc_master_privkey, status, created_at, updated_at) VALUES (?, ?, 'enc', 'ACTIVATING', ?, ?)`,
		vaultID, w.Address, now, now)
	if err != nil {
		t.Fatalf("insert test vault: %v", err)
	}
	eng.vaults.ensureVaultReferralApplied(context.Background(), vaultID, w.Address, txClient)
	var vApplied int
	_ = db.QueryRow(`SELECT referral_applied FROM token_vault_pool WHERE id=?`, vaultID).Scan(&vApplied)
	if vApplied != 1 {
		t.Fatalf("expected vault referral_applied=1, got %d", vApplied)
	}

	// 5. Zero-fee Partner Attribution on CreateOrder: sets IntegratorAccountIndex ONLY, strictly ZERO fees!
	if buildZeroFeePartnerOpts(0, 12345) != nil {
		t.Fatal("expected nil opts when integrator index is 0")
	}
	if buildZeroFeePartnerOpts(777, 777) != nil {
		t.Fatal("expected nil opts on self-account")
	}
	partnerOpts := buildZeroFeePartnerOpts(777, 12345)
	if partnerOpts == nil || partnerOpts.TxAttributes == nil || partnerOpts.TxAttributes.IntegratorAccountIndex == nil || *partnerOpts.TxAttributes.IntegratorAccountIndex != 777 {
		t.Fatalf("unexpected partnerOpts: %+v", partnerOpts)
	}
	if partnerOpts.TxAttributes.IntegratorTakerFee != nil || partnerOpts.TxAttributes.IntegratorMakerFee != nil {
		t.Fatalf("partner attribution must carry STRICTLY ZERO fees, got taker=%v maker=%v",
			partnerOpts.TxAttributes.IntegratorTakerFee, partnerOpts.TxAttributes.IntegratorMakerFee)
	}

	nonce := int64(1)
	accIdx := int64(12345)
	keyIdx := apiKey.APIKeyIndex
	partnerOpts.FromAccountIndex = &accIdx
	partnerOpts.ApiKeyIndex = &keyIdx
	partnerOpts.Nonce = &nonce
	partnerOpts.ExpiredAt = time.Now().Add(5 * time.Minute).UnixMilli()

	ordTx, err := txClient.GetCreateOrderTransaction(&lightertypes.CreateOrderTxReq{
		MarketIndex:      1,
		ClientOrderIndex: 1001,
		BaseAmount:       100,
		Price:            600000,
		IsAsk:            0,
		Type:             txtypes.MarketOrder,
		TimeInForce:      txtypes.ImmediateOrCancel,
	}, partnerOpts)
	if err != nil {
		t.Fatalf("GetCreateOrderTransaction with zero-fee partner attribution: %v", err)
	}
	if err := ordTx.Validate(); err != nil {
		t.Fatalf("Validate zero-fee attributed order: %v", err)
	}
	if got := ordTx.L2TxAttributes[txtypes.AttributeTypeIntegratorAccountIndex]; got != 777 {
		t.Fatalf("expected L2TxAttributes IntegratorAccountIndex=777, got %d", got)
	}
	if _, hasTaker := ordTx.L2TxAttributes[txtypes.AttributeTypeIntegratorTakerFee]; hasTaker {
		t.Fatalf("order must NOT carry IntegratorTakerFee attribute: %+v", ordTx.L2TxAttributes)
	}
	if _, hasMaker := ordTx.L2TxAttributes[txtypes.AttributeTypeIntegratorMakerFee]; hasMaker {
		t.Fatalf("order must NOT carry IntegratorMakerFee attribute: %+v", ordTx.L2TxAttributes)
	}
}
