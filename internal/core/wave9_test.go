package core

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestWave9HeliusPrivacyRingsStatusConfigAndViewingKeyBoundary(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Create hot trader wallet + vault wallet.
	hotResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Privacy Miner","role":"mining","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=secret"}`, "application/json",
	)
	rawHot, _ := io.ReadAll(hotResp.Body)
	hotResp.Body.Close()
	var hotWrap struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	if err := json.Unmarshal(rawHot, &hotWrap); err != nil || hotWrap.Wallet.ID == "" {
		t.Fatalf("create wallet failed: %s", rawHot)
	}

	vaultResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Shielded Vault","role":"vault","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=secret"}`, "application/json",
	)
	rawVault, _ := io.ReadAll(vaultResp.Body)
	vaultResp.Body.Close()
	var vaultWrap struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.Unmarshal(rawVault, &vaultWrap)

	// 1. GET privacy status -> pins verified Helius Privacy Rings program IDs and NEVER leaks raw viewingKeyHex!
	stResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/"+hotWrap.Wallet.ID+"/privacy/status", ts.URL, token, csrf, "", "application/json")
	rawSt, _ := io.ReadAll(stResp.Body)
	stResp.Body.Close()
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("GET privacy/status failed: %d %s", stResp.StatusCode, rawSt)
	}
	if strings.Contains(string(rawSt), "viewingKeyHex") {
		t.Fatalf("SECURITY FAILURE: raw viewing key leaked in GET privacy/status: %s", rawSt)
	}
	var st PrivacyRingStatus
	if err := json.Unmarshal(rawSt, &st); err != nil {
		t.Fatalf("decode privacy status: %v", err)
	}
	if st.ProgramID != custody.HeliusPrivacyProgramID ||
		st.RegistryProgramID != custody.HeliusPrivacyRegistryProgramID ||
		st.StateTreeID != custody.HeliusPrivacyStateTreeID ||
		st.Groth16ProofBytes != 192 ||
		!strings.HasPrefix(st.ViewingKeyPub, "pvk_") {
		t.Fatalf("unexpected Helius Privacy Rings metadata: %+v", st)
	}

	// 2. PUT privacy config -> enables Privacy Rings + Custom Enterprise Ring ID.
	cfgResp := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/"+hotWrap.Wallet.ID+"/privacy/config", ts.URL, token, csrf,
		`{"enabled":true,"customRingId":"enterprise-ring-01"}`, "application/json",
	)
	rawCfg, _ := io.ReadAll(cfgResp.Body)
	cfgResp.Body.Close()
	if cfgResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT privacy/config failed: %d %s", cfgResp.StatusCode, rawCfg)
	}
	var cfgOut PrivacyRingStatus
	if err := json.Unmarshal(rawCfg, &cfgOut); err != nil || !cfgOut.Enabled || cfgOut.RingID != "enterprise-ring-01" {
		t.Fatalf("unexpected privacy config response: %+v (%s)", cfgOut, rawCfg)
	}

	// 3. Plan Shield + Private Transfer (Miner -> Shielded Vault) + Unshield.
	for _, body := range []string{
		`{"action":"shield","amountHuman":"1.25"}`,
		`{"action":"transfer","amountHuman":"0.75","destination":"@wallet:` + vaultWrap.Wallet.ID + `"}`,
		`{"action":"unshield","amountHuman":"0.50","destination":"@wallet:` + vaultWrap.Wallet.ID + `"}`,
	} {
		planResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+hotWrap.Wallet.ID+"/privacy/plan", ts.URL, token, csrf, body, "application/json")
		rawPlan, _ := io.ReadAll(planResp.Body)
		planResp.Body.Close()
		if planResp.StatusCode != http.StatusOK {
			t.Fatalf("POST privacy/plan (%s) failed: %d %s", body, planResp.StatusCode, rawPlan)
		}
		var plan PrivacyActionPlan
		if err := json.Unmarshal(rawPlan, &plan); err != nil || !plan.Ready || plan.ProofSizeBytes != 192 || plan.ProgramID != custody.HeliusPrivacyProgramID {
			t.Fatalf("unexpected privacy plan: %+v (%s)", plan, rawPlan)
		}
	}

	// 4. Export read-only Viewing Key (Local mode) -> returns 64-char hex + readOnly=true + 30s auto-wipe.
	vkResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+hotWrap.Wallet.ID+"/privacy/viewing-key", ts.URL, token, csrf, "", "application/json")
	rawVK, _ := io.ReadAll(vkResp.Body)
	vkResp.Body.Close()
	if vkResp.StatusCode != http.StatusOK {
		t.Fatalf("POST privacy/viewing-key failed: %d %s", vkResp.StatusCode, rawVK)
	}
	var vk PrivacyViewingKeyExport
	if err := json.Unmarshal(rawVK, &vk); err != nil || !vk.ReadOnly || len(vk.ViewingKeyHex) != 64 || vk.AutoWipeSeconds != 30 {
		t.Fatalf("unexpected viewing key export: %+v", vk)
	}

	// 5. Frozen wallet MUST block privacy ring planning.
	svc, _ := s.custodyBackend()
	_, _ = svc.SetFreeze(t.Context(), hotWrap.Wallet.ID, true, "test freeze", "owner")
	frozenPlan := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/"+hotWrap.Wallet.ID+"/privacy/plan", ts.URL, token, csrf,
		`{"action":"shield","amountHuman":"0.1"}`, "application/json",
	)
	frozenPlan.Body.Close()
	if frozenPlan.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when planning privacy action on frozen wallet, got %d", frozenPlan.StatusCode)
	}
}

func TestWave9SweepPolicyPrivacyRingPersistence(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(t.Context(), "Miner ZK", custody.RoleMining, "https://mainnet.helius-rpc.com/?api-key=test")
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.Sweep = &custody.SweepPolicy{
		Enabled:              true,
		Destination:          "So11111111111111111111111111111111111111112",
		TriggerAboveLamports: 2_000_000_000,
		KeepReserveLamports:  100_000_000,
		SweepPercent:         90,
		ShieldViaPrivacyRing: true,
		CustomRingID:         "vault-ring-77",
	}
	updated, err := svc.UpdatePolicy(t.Context(), w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy with ShieldViaPrivacyRing failed: %v", err)
	}
	if updated.Policy.Sweep == nil || !updated.Policy.Sweep.ShieldViaPrivacyRing || updated.Policy.Sweep.CustomRingID != "vault-ring-77" {
		t.Fatalf("expected ShieldViaPrivacyRing persisted on SweepPolicy, got %+v", updated.Policy.Sweep)
	}
}
