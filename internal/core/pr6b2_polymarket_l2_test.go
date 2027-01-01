package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/predictions"
)

func TestPR6B2PolymarketL2AuthSealedFailClosedCancelAndSync(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = false
	ctx := t.Context()

	var openPhase atomic.Int32
	var sawL1Derive, sawL2Submit, sawL2Cancel, sawL2Open atomic.Bool
	secretPlain := base64.URLEncoding.EncodeToString([]byte("pr6b2-live-polymarket-hmac-secret!"))
	const apiKeyPlain = "pm-live-api-key-9876543210"
	const passPlain = "pm-live-passphrase-secret"

	mockCLOB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/markets/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":               "m_live_6b2",
				"slug":             "fed-cut-live",
				"question":         "Will the Federal Reserve cut 25 bps?",
				"description":      "Resolves to YES if the official Federal Reserve FOMC statement cuts 25 bps.",
				"resolutionSource": "https://www.federalreserve.gov",
				"endDateIso":       time.Now().UTC().Add(72 * time.Hour).Format(time.RFC3339),
				"active":           true,
				"closed":           false,
				"outcomes":         `["Yes","No"]`,
				"clobTokenIds":     `["999001","999002"]`,
				"outcomePrices":    `["0.52","0.48"]`,
				"liquidityNum":     320000,
				"volume24hr":       910000,
			})
		case r.URL.Path == "/book":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"bids": []map[string]string{{"price": "0.51"}},
				"asks": []map[string]string{{"price": "0.53"}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/auth/derive-api-key":
			if r.Header.Get("POLY_SIGNATURE") == "" || r.Header.Get("POLY_ADDRESS") == "" {
				w.WriteHeader(401)
				return
			}
			sawL1Derive.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"apiKey":     apiKeyPlain,
				"secret":     secretPlain,
				"passphrase": passPlain,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/order":
			raw, _ := io.ReadAll(r.Body)
			if r.Header.Get("POLY_API_KEY") == apiKeyPlain && r.Header.Get("POLY_SIGNATURE") != "" && strings.Contains(string(raw), apiKeyPlain) {
				sawL2Submit.Store(true)
			}
			id := "clob_live_ord_42"
			if sawL2Cancel.Load() {
				id = "clob_live_ord_43"
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"orderID": id})
		case r.Method == http.MethodGet && r.URL.Path == "/data/orders":
			if r.Header.Get("POLY_API_KEY") == apiKeyPlain && r.Header.Get("POLY_SIGNATURE") != "" {
				sawL2Open.Store(true)
			}
			if openPhase.Load() == 0 && !sawL2Cancel.Load() {
				_ = json.NewEncoder(w).Encode([]predictions.LiveOpenOrder{{ID: "clob_live_ord_42", Status: "LIVE"}})
			} else if openPhase.Load() == 2 {
				_ = json.NewEncoder(w).Encode([]predictions.LiveOpenOrder{{ID: "clob_live_ord_43", Status: "LIVE", AssetID: "999001", Side: "BUY", Price: "0.53", OrigSize: "37.735849", SizeMatched: "5"}})
			} else if openPhase.Load() == 3 {
				_ = json.NewEncoder(w).Encode([]predictions.LiveOpenOrder{{ID: "clob_live_ord_43", Status: "MATCHED", AssetID: "999001", Side: "BUY", Price: "0.53", OrigSize: "37.735849", SizeMatched: "37.735849"}})
			} else {
				_ = json.NewEncoder(w).Encode([]predictions.LiveOpenOrder{})
			}
		case r.Method == http.MethodGet && r.URL.Path == "/data/order/clob_live_ord_42":
			if r.Header.Get("POLY_API_KEY") != apiKeyPlain || r.Header.Get("POLY_SIGNATURE") == "" {
				w.WriteHeader(401)
				return
			}
			_ = json.NewEncoder(w).Encode(predictions.LiveOpenOrder{ID: "clob_live_ord_42", Status: "CANCELED", AssetID: "999001", Side: "BUY", Price: "0.53", OrigSize: "75.471698", SizeMatched: "1.5"})
		case r.Method == http.MethodDelete && r.URL.Path == "/order":
			raw, _ := io.ReadAll(r.Body)
			if r.Header.Get("POLY_API_KEY") == apiKeyPlain && strings.Contains(string(raw), "clob_live_ord_42") {
				sawL2Cancel.Store(true)
			}
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"canceled":["clob_live_ord_42"]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer mockCLOB.Close()

	rt, err := s.predictionsService()
	if err != nil {
		t.Fatalf("predictionsService: %v", err)
	}
	rt.Client = predictions.NewPolymarketClient(predictions.ClientConfig{
		GammaBase:   mockCLOB.URL,
		CLOBBase:    mockCLOB.URL,
		HTTPClient:  mockCLOB.Client(),
		FixtureMode: false,
		Now:         s.now,
	})

	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	ew, err := cs.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
		Name: "Poly Live Trader",
		Role: custody.EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet: %v", err)
	}

	// 1. Status before derivation must be derived=false.
	stBefore, err := s.predictionKeys.GetPolymarketL2Status(ew.ID, "polygon")
	if err != nil || stBefore.Derived {
		t.Fatalf("expected derived=false before derive, got %+v err=%v", stBefore, err)
	}

	// 2. Live order BEFORE L2 derivation must fail closed with ErrL2CredentialsRequired.
	_, err = s.predictionExecution().Execute(ctx, predictions.OrderRequest{
		MarketID:      "m_live_6b2",
		Outcome:       "YES",
		Side:          "buy",
		NotionalUSD:   40,
		LimitPrice:    0.53,
		ExecutionMode: "live",
		WalletID:      ew.ID,
		Network:       "amoy",
	})
	if !errors.Is(err, predictions.ErrL2CredentialsRequired) {
		t.Fatalf("expected ErrL2CredentialsRequired before derive, got %v", err)
	}

	// 2.5. Derive MUST fail closed when Live Mainnet Trading is disabled in custody vault.
	if _, err := s.predictionExecution().DerivePolymarketL2Credentials(ctx, ew.ID, "polygon"); err == nil {
		t.Fatal("expected DerivePolymarketL2Credentials to fail closed while Mainnet custody is disabled")
	}
	if _, err := cs.SetMainnetLiveEnabled(ctx, true, "owner"); err != nil {
		t.Fatalf("SetMainnetLiveEnabled: %v", err)
	}

	if _, err := s.predictionExecution().Execute(ctx, predictions.OrderRequest{MarketID: "m_live_6b2", Outcome: "YES", Side: "buy", NotionalUSD: 40, LimitPrice: 0.53, ExecutionMode: "live", WalletID: ew.ID, Network: "polygon"}); err == nil || !strings.Contains(err.Error(), "protocol or fee evidence") || sawL2Submit.Load() {
		t.Fatalf("legacy order escaped: %v", err)
	}
	// Exercise the prior order format only on the local Amoy fixture.
	// 3. Derive L2 creds via Custody V2 EIP-712 ClobAuth.
	stAfter, err := s.predictionExecution().DerivePolymarketL2Credentials(ctx, ew.ID, "amoy")
	if err != nil {
		t.Fatalf("DerivePolymarketL2Credentials: %v", err)
	}
	if !stAfter.Derived || !sawL1Derive.Load() || stAfter.APIKeyMasked == "" {
		t.Fatalf("unexpected L2 status after derive: %+v sawL1=%v", stAfter, sawL1Derive.Load())
	}
	// Verify on-disk sealed file has 0o600 permissions and ZERO plaintext secrets.
	l2Path := s.dir + "/predictions/l2-creds.json"
	info, err := os.Stat(l2Path)
	if err != nil {
		t.Fatalf("stat l2-creds.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 on l2-creds.json, got %o", info.Mode().Perm())
	}
	rawDisk, _ := os.ReadFile(l2Path)
	for _, secret := range []string{apiKeyPlain, secretPlain, passPlain} {
		if strings.Contains(string(rawDisk), secret) {
			t.Fatalf("plaintext secret %q leaked into l2-creds.json!", secret)
		}
	}

	// 4. Live order AFTER L2 derivation succeeds with L2 HMAC headers.
	rec, err := s.predictionExecution().Execute(ctx, predictions.OrderRequest{
		MarketID:      "m_live_6b2",
		Outcome:       "YES",
		Side:          "buy",
		NotionalUSD:   40,
		LimitPrice:    0.53,
		ExecutionMode: "live",
		WalletID:      ew.ID,
		Network:       "amoy",
	})
	if err != nil {
		t.Fatalf("ExecutePolymarketOrder live after L2 derive: %v", err)
	}
	if rec.Status != "submitted_live" || rec.VenueOrderID != "clob_live_ord_42" || !sawL2Submit.Load() {
		t.Fatalf("unexpected live order: %+v sawL2Submit=%v", rec, sawL2Submit.Load())
	}

	// 5. Sync open orders while still resting -> stays submitted_live.
	sync1, err := s.predictionExecution().Sync(ctx, ew.ID, "amoy")
	if err != nil || !sawL2Open.Load() || sync1.OpenCount != 1 || sync1.UpdatedCount != 0 {
		t.Fatalf("unexpected sync1: %+v err=%v", sync1, err)
	}

	// 6. A cancellation acknowledgement alone does not say how much filled.
	cancelled, err := s.predictionExecution().CancelPolymarketOrder(ctx, rec.ID, func(wallet string) (context.Context, error) {
		if wallet != ew.ID {
			t.Fatal("wrong cancellation wallet")
		}
		return ctx, nil
	})
	if err != nil || cancelled.Status != "cancel_pending" || !sawL2Cancel.Load() {
		t.Fatalf("CancelPolymarketOrder failed: rec=%+v sawCancel=%v err=%v", cancelled, sawL2Cancel.Load(), err)
	}

	got, e := s.predictionExecution().Sync(ctx, ew.ID, "amoy")
	if e != nil || got.UpdatedCount != 1 || len(got.Orders) != 1 || got.Orders[0].Status != "partially_filled_cancelled" || got.Orders[0].MatchedShares != "1.5" {
		t.Fatalf("cancelled remainder lost its fill, updates %d: %v", got.UpdatedCount, e)
	}
	// 7. Submit a second live order and require terminal evidence even when a page omits the order.
	rec2, err := s.predictionExecution().Execute(ctx, predictions.OrderRequest{
		MarketID:      "m_live_6b2",
		Outcome:       "YES",
		Side:          "buy",
		NotionalUSD:   20,
		LimitPrice:    0.53,
		ExecutionMode: "live",
		WalletID:      ew.ID,
		Network:       "amoy",
	})
	if err != nil || rec2.VenueOrderID != "clob_live_ord_43" {
		t.Fatalf("second live order %q: %v", rec2.VenueOrderID, err)
	}
	for _, tc := range []struct {
		phase   int32
		updated int
		status  string
	}{
		{1, 0, "submitted_live"}, {2, 1, "submitted_live"}, {2, 0, "submitted_live"}, {3, 1, "filled_live"}, {3, 0, "filled_live"}, {1, 0, "filled_live"},
	} {
		openPhase.Store(tc.phase)
		got, e := s.predictionExecution().Sync(ctx, ew.ID, "amoy")
		reconciled, found, readErr := rt.Store.GetOrder(ctx, rec2.ID)
		if tc.phase == 2 && reconciled.MatchedShares != "5" {
			t.Errorf("partial fill not retained: %q", reconciled.MatchedShares)
		}
		if e != nil || readErr != nil || !found || got.UpdatedCount != tc.updated || reconciled.Status != tc.status {
			t.Errorf("phase %d updated %d state %s: %v %v", tc.phase, got.UpdatedCount, reconciled.Status, e, readErr)
		}
	}

}

func TestPR6B2PolymarketL2HTTPRoutesAndStepUp(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	const ownerPass = "PR6B2-Owner-Pass!2026"
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	ew, err := cs.CreateNativeEVMWallet(t.Context(), custody.EVMCreateWalletRequest{
		Name: "Poly HTTP Wallet",
		Role: custody.EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet: %v", err)
	}

	// 1. GET l2-status -> 200 derived=false
	code, body := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/l2-status?walletId="+ew.ID+"&network=polygon", ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(string(body), `"derived":false`) {
		t.Fatalf("expected 200 derived=false, got %d %s", code, body)
	}

	// 2. POST l2-derive WITHOUT step-up -> 403 with bindingDigest challenge.
	code, l2ChalBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/l2-derive", ts.URL, token, csrf, "", map[string]any{
		"walletId": ew.ID,
		"network":  "polygon",
	})
	if code != 403 {
		t.Fatalf("expected 403 on l2-derive without step-up, got %d", code)
	}
	var l2Chal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(l2ChalBody, &l2Chal); err != nil || l2Chal.BindingDigest == "" {
		t.Fatalf("expected bindingDigest on l2-derive challenge, got %s", l2ChalBody)
	}

	// 3. POST l2-derive WITH digest-bound step-up ("evm-sign") -> 200 derived=true
	suTok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "evm-sign", ew.ID, l2Chal.BindingDigest)
	code, body = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/l2-derive", ts.URL, token, csrf, suTok, map[string]any{
		"walletId": ew.ID,
		"network":  "polygon",
	})
	if code != 200 || !strings.Contains(string(body), `"derived":true`) {
		t.Fatalf("expected 200 derived=true, got %d %s", code, body)
	}

	// 4. An executed Paper fill is final. There is no resting order to cancel.
	code, ordBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/order", ts.URL, token, csrf, "", map[string]any{
		"marketId":      "poly_fed_cut",
		"slug":          "fed-cut-25bps-q3",
		"outcome":       "YES",
		"side":          "buy",
		"notionalUsd":   25,
		"executionMode": "paper",
	})
	if code != 200 {
		t.Fatalf("create paper order: %d %s", code, ordBody)
	}
	var ordOut struct {
		Order predictions.OrderRecord `json:"order"`
	}
	_ = json.Unmarshal(ordBody, &ordOut)
	code, cancelBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/orders/cancel", ts.URL, token, csrf, "", map[string]any{
		"orderId": ordOut.Order.ID,
	})
	if code != 400 || !strings.Contains(string(cancelBody), "filled") {
		t.Fatalf("cancel paper order: %d %s", code, cancelBody)
	}

	// 5. POST orders/sync -> 200
	code, syncBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/orders/sync", ts.URL, token, csrf, "", map[string]any{
		"walletId": ew.ID,
		"network":  "polygon",
	})
	if code != 200 || !strings.Contains(string(syncBody), `"openCount"`) {
		t.Fatalf("orders/sync: %d %s", code, syncBody)
	}

	// 6. GET readiness before approval -> 200 ready=false, missingApprovals=6
	code, rBody := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/readiness?walletId="+ew.ID+"&network=polygon&negRisk=true", ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(string(rBody), `"ready":false`) || !strings.Contains(string(rBody), `"missingApprovals":6`) {
		t.Fatalf("expected 200 ready=false missingApprovals=6, got %d %s", code, rBody)
	}

	for _, amount := range []any{nil, 0, -1, 0.0000001, 1.0000001, 1e18, json.Number("1.00000000000000001")} {
		code, _ := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/approve", ts.URL, token, csrf, "", map[string]any{"walletId": ew.ID, "network": "polygon", "maxApprovalUsd": amount, "dryRun": true})
		if code != 400 {
			t.Errorf("invalid cap %v returned %d", amount, code)
		}
	}
	for _, scope := range []string{"", "legacy", "ctf-all"} {
		code, _ := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/approve", ts.URL, token, csrf, "", map[string]any{"walletId": ew.ID, "network": "polygon", "includeNegRisk": false, "maxApprovalUsd": 25, "scope": scope})
		if code != 400 {
			t.Fatalf("scope %q allowed: %d", scope, code)
		}
	}
	// 7. POST approve WITHOUT step-up -> 403 with bindingDigest challenge.
	code, appChalBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/approve", ts.URL, token, csrf, "", map[string]any{
		"walletId": ew.ID,
		"network":  "polygon", "scope": "ctf-v2-pusd", "includeNegRisk": true, "maxApprovalUsd": 25.123456,
	})
	if code != 403 {
		t.Fatalf("expected 403 on approve without step-up, got %d", code)
	}
	var appChal struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(appChalBody, &appChal); err != nil || appChal.BindingDigest == "" {
		t.Fatalf("expected bindingDigest on approve challenge, got %s", appChalBody)
	}

	// 8. POST approve dryRun WITHOUT step-up -> 200 simulated (does not flip ready)
	code, dryBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/approve", ts.URL, token, csrf, "", map[string]any{
		"walletId": ew.ID,
		"network":  "polygon", "scope": "ctf-v2-pusd", "includeNegRisk": true, "maxApprovalUsd": 25.123456,
		"dryRun": true,
	})
	if code != 200 || !strings.Contains(string(dryBody), `"simulated"`) || !strings.Contains(string(dryBody), `"ready":false`) {
		t.Fatalf("expected 200 dryRun simulated + ready=false, got %d %s", code, dryBody)
	}

	wrong := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "polymarket-approve", ew.ID, appChal.BindingDigest)
	code, _ = doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/approve", ts.URL, token, csrf, wrong, map[string]any{"walletId": ew.ID, "network": "polygon", "scope": "ctf-v2-pusd", "includeNegRisk": true, "maxApprovalUsd": 25.123457})
	if code != 403 {
		t.Fatalf("changed approval cap: %d", code)
	}
	// 9. POST approve WITH digest-bound "polymarket-approve" step-up -> 200 confirmed without operator grants
	approveSu := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "polymarket-approve", ew.ID, appChal.BindingDigest)
	code, appBody := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/approve", ts.URL, token, csrf, approveSu, map[string]any{
		"walletId": ew.ID,
		"network":  "polygon", "scope": "ctf-v2-pusd", "includeNegRisk": true, "maxApprovalUsd": 25.123456,
	})
	if code != 200 || !strings.Contains(string(appBody), `"submitted":3`) || !strings.Contains(string(appBody), `"ready":false`) || !strings.Contains(string(appBody), `"usdcApproved":true`) || !strings.Contains(string(appBody), `"ctfApproved":false`) {
		t.Fatalf("expected 200 submitted=3 ready=false, got %d %s", code, appBody)
	}

	// 10. GET readiness after collateral approvals still requires 3 independent operators.
	code, rBody2 := doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/predictions/polymarket/readiness?walletId="+ew.ID+"&network=polygon&negRisk=true&force=true", ts.URL, token, csrf, "", nil)
	if code != 200 || !strings.Contains(string(rBody2), `"ready":false`) || !strings.Contains(string(rBody2), `"missingApprovals":3`) {
		t.Fatalf("expected 200 ready=false missingApprovals=3, got %d %s", code, rBody2)
	}
	v3 := map[string]any{"walletId": ew.ID, "network": "polygon", "scope": "exchange-v3-pusd", "includeNegRisk": false, "maxApprovalUsd": 25.748}
	code, challenge := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/approve", ts.URL, token, csrf, "", v3)
	old := appChal.BindingDigest
	if code != 403 || json.Unmarshal(challenge, &appChal) != nil || appChal.BindingDigest == "" || appChal.BindingDigest == old {
		t.Fatal("separate V3 scope", code)
	}
	proof := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "polymarket-approve", ew.ID, appChal.BindingDigest)
	code, v3body := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/predictions/polymarket/approve", ts.URL, token, csrf, proof, v3)
	for _, field := range []string{`"submitted":1`, `"positionAllowance":25.748`, `"allowanceCtf":25.123456`, `"positionApproved":false`} {
		if code != 200 || !strings.Contains(string(v3body), field) {
			t.Fatalf("independent scope: %d %s", code, v3body)
		}
	}

}

func TestOrderBoundaryPredictionCancellation(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	rt, err := s.predictionsService()
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []predictions.OrderRecord{
		{ExecutionMode: "live", Status: "submitted_live", WalletID: "w", Network: "polygon"},
		{ExecutionMode: "live", Status: "closed_live", WalletID: "w", Network: "polygon", VenueOrderID: "closed"},
		{ExecutionMode: "unknown", Status: "submitted_live", WalletID: "w", Network: "polygon", VenueOrderID: "wrong"},
	} {
		saved, err := rt.Store.SaveOrder(t.Context(), rec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.predictionExecution().CancelPolymarketOrder(t.Context(), saved.ID, func(string) (context.Context, error) { return t.Context(), nil }); err == nil {
			t.Errorf("cancelled %s %s without live evidence", rec.ExecutionMode, rec.Status)
		}
		got, found, err := rt.Store.GetOrder(t.Context(), saved.ID)
		if err != nil || !found || got.Status != rec.Status {
			t.Errorf("status changed to %s (%v)", got.Status, err)
		}
	}
}

func TestPredictionCredentialIdentity(t *testing.T) {
	s := &Store{dir: t.TempDir()}
	s.predictionKeys.Dir = s.dir
	for _, raw := range []string{
		`{"version":1,"entries":{"abc:137":{"walletId":"other","chainId":137}}}`,
		`{"version":1,"entries":{"abc:137":{"walletId":"abc","chainId":80002}}}`,
		`{"version":2,"entries":{}}`,
	} {
		if err := os.MkdirAll(s.dir+"/predictions", 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.dir+"/predictions/l2-creds.json", []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if st, err := s.predictionKeys.GetPolymarketL2Status("abc", "polygon"); err == nil || st.Derived {
			t.Errorf("accepted mismatched record %s", raw)
		}
		if _, err := s.predictionKeys.LoadCredentials("abc", 137); err == nil {
			t.Errorf("credential reader accepted %s", raw)
		}
	}
}
