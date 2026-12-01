package core

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/cloud"
	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestWave13ACloudEntitlementsRunnerMeteredAPIAndHubMarketplace(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	token := claimFixture(t, srv.Store)
	csrf := csrfToken(token)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. Default status is Free Self-Hosted with standard transparent fees and 0% WEN mining fee.
	stResp := stage4Req(h, "GET", srv.URL, "/api/v1/cloud/status", "", token, "", "")
	if stResp.Code != 200 {
		t.Fatalf("GET /api/v1/cloud/status failed (%d): %s", stResp.Code, stResp.Body.String())
	}
	var status CloudStatusView
	if err := json.Unmarshal(stResp.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Entitlement.Tier != cloud.TierFree || status.SolanaFeeBps != 20 || status.HyperliquidFeeTenthsBps != 30 || status.WENMiningFeeBps != 0 {
		t.Fatalf("unexpected default cloud status: %+v", status)
	}

	// 2. Configure test Ed25519 issuer key and verify tampered token rejected while valid Pro unlocks 0% fee.
	seed := sha256.Sum256([]byte("fased-wave13a-issuer"))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pubHex := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	srv.Store.SetCloudEntitlementVerifierKey(pubHex)

	now := time.Now().UTC()
	proClaims := cloud.EntitlementClaims{
		TokenID:          "ent-pro-wave13",
		Subject:          "owner-test",
		Tier:             cloud.TierPro,
		PaymentRail:      cloud.RailFCOD,
		Features:         cloud.DefaultFeaturesForTier(cloud.TierPro),
		APICallsPerMonth: 100_000,
		CloudRunnerSlots: 10,
		IssuedAt:         now.Unix() - 30,
		ExpiresAt:        now.Unix() + 86400*30,
	}
	if err := cloud.SignEntitlement(priv, &proClaims); err != nil {
		t.Fatal(err)
	}

	tampered := proClaims
	tampered.Tier = cloud.TierEnterprise
	tampBytes, _ := json.Marshal(tampered)
	badResp := stage4Req(h, "POST", srv.URL, "/api/v1/cloud/entitlement", string(tampBytes), token, srv.URL, csrf)
	if badResp.Code != 403 {
		t.Fatalf("expected 403 on tampered entitlement, got %d: %s", badResp.Code, badResp.Body.String())
	}

	proBytes, _ := json.Marshal(proClaims)
	okResp := stage4Req(h, "POST", srv.URL, "/api/v1/cloud/entitlement", string(proBytes), token, srv.URL, csrf)
	if okResp.Code != 200 {
		t.Fatalf("POST /api/v1/cloud/entitlement failed (%d): %s", okResp.Code, okResp.Body.String())
	}
	if got := srv.Store.ActiveFeeTier(t.Context()); got != onchain.FeeTierFcodePro {
		t.Fatalf("expected ActiveFeeTier=fcode_pro after Pro activation, got %q", got)
	}
	stAfter := stage4Req(h, "GET", srv.URL, "/api/v1/cloud/status", "", token, "", "")
	var proStatus CloudStatusView
	if err := json.Unmarshal(stAfter.Body.Bytes(), &proStatus); err != nil || proStatus.SolanaFeeBps != 0 || proStatus.HyperliquidFeeTenthsBps != 0 {
		t.Fatalf("expected 0 bps fees on Pro tier, got %+v err=%v", proStatus, err)
	}

	// 3. Cloud config SSRF rejection + zero-secret Cloud Runner sync against mock relay.
	badCfg := stage4Req(h, "PUT", srv.URL, "/api/v1/cloud/config", `{"apiBaseUrl":"https://169.254.169.254","rpcBaseUrl":"https://rpc.fased.ai"}`, token, srv.URL, csrf)
	if badCfg.Code != 400 {
		t.Fatalf("expected 400 rejecting metadata IP cloud endpoint, got %d", badCfg.Code)
	}

	var relayPayload string
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/runner/sync" {
			w.WriteHeader(404)
			return
		}
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		relayPayload = string(b)
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer relay.Close()

	// Create a task with a sensitive wallet handle to prove zero-secret stripping in Cloud Runner sync.
	eng, err := srv.Store.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	createdTask, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:          "Cloud Sync Guarded Task",
		GoalDomain:    tasks.GoalTrading,
		GoalObjective: "Monitor BTC breakout",
		ScheduleKind:  tasks.ScheduleInterval,
		ScheduleSpec:  tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:      tasks.ExecHybrid,
		ExecutionBinding: tasks.ExecutionBinding{
			WalletHandle: "@wallet:secret-hot-wallet-id",
			Venue:        "hyperliquid",
			Symbol:       "BTC",
		},
		Status: tasks.StatusDraft,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv.Store.SetCloudAllowLoopbackForTest(true)
	cfgResp := stage4Req(h, "PUT", srv.URL, "/api/v1/cloud/config",
		`{"apiBaseUrl":"`+relay.URL+`","rpcBaseUrl":"`+relay.URL+`","cloudRunnerEnabled":true,"managedRpcEnabled":true,"managedNewsEnabled":true,"hostedMcpEnabled":true,"mevRelayMode":"jito_turbo","cloudRunnerRegion":"eu-central"}`,
		token, srv.URL, csrf)
	if cfgResp.Code != 200 {
		t.Fatalf("PUT /api/v1/cloud/config failed (%d): %s", cfgResp.Code, cfgResp.Body.String())
	}

	syncResp := stage4Req(h, "POST", srv.URL, "/api/v1/cloud/runner/sync", `{"pushRemote":true}`, token, srv.URL, csrf)
	if syncResp.Code != 200 || !strings.Contains(syncResp.Body.String(), `"mode":"remote_synced"`) || !strings.Contains(syncResp.Body.String(), `"zeroSecretsOnly":true`) {
		t.Fatalf("POST /api/v1/cloud/runner/sync failed (%d): %s", syncResp.Code, syncResp.Body.String())
	}
	if strings.Contains(relayPayload, "secret-hot-wallet-id") {
		t.Fatalf("cloud runner payload leaked walletHandle: %s", relayPayload)
	}

	// 4. Metered Developer API / Hosted MCP Key quota enforcement (2 calls pass, 3rd returns 429, revoke blocks).
	keyResp := stage4Req(h, "POST", srv.URL, "/api/v1/cloud/api-keys", `{"label":"Quant Script","scopes":["read"],"monthlyLimit":2}`, token, srv.URL, csrf)
	if keyResp.Code != 200 {
		t.Fatalf("POST /api/v1/cloud/api-keys failed (%d): %s", keyResp.Code, keyResp.Body.String())
	}
	var keyOut struct {
		Token  string       `json:"token"`
		APIKey MCPTokenView `json:"apiKey"`
	}
	if err := json.Unmarshal(keyResp.Body.Bytes(), &keyOut); err != nil || keyOut.Token == "" || keyOut.APIKey.MonthlyLimit != 2 {
		t.Fatalf("unexpected api key response: %s", keyResp.Body.String())
	}
	callMCP := func() int {
		r := httptest.NewRequest(http.MethodPost, srv.URL+"/api/v1/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+keyOut.Token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c1, c2, c3 := callMCP(), callMCP(), callMCP(); c1 != 200 || c2 != 200 || c3 != 429 {
		t.Fatalf("expected MCP API key metering 200, 200, 429; got %d, %d, %d", c1, c2, c3)
	}
	delKey := stage4Req(h, "DELETE", srv.URL, "/api/v1/cloud/api-keys/"+keyOut.APIKey.ID, "", token, srv.URL, csrf)
	if delKey.Code != 200 {
		t.Fatalf("DELETE /api/v1/cloud/api-keys failed (%d): %s", delKey.Code, delKey.Body.String())
	}
	if cAfter := callMCP(); cAfter != 401 {
		t.Fatalf("expected 401 after API key revoke, got %d", cAfter)
	}

	// 5. Clear entitlement reverts cleanly to Free Self-Hosted (20 bps).
	clearResp := stage4Req(h, "DELETE", srv.URL, "/api/v1/cloud/entitlement", "", token, srv.URL, csrf)
	if clearResp.Code != 200 || srv.Store.ActiveFeeTier(t.Context()) != onchain.FeeTierStandard {
		t.Fatalf("DELETE /api/v1/cloud/entitlement failed (%d): tier=%s", clearResp.Code, srv.Store.ActiveFeeTier(t.Context()))
	}

	// 6. Hub Marketplace: install built-in Visual Task Flow (lands as manual Draft + Tainted) & WEN Curve, then export owner's task.
	instFlow := stage4Req(h, "POST", srv.URL, "/api/v1/hub/install", `{"id":"hub-btc-catalyst-flow"}`, token, srv.URL, csrf)
	if instFlow.Code != 200 || !strings.Contains(instFlow.Body.String(), `"deployedTarget":"tasks"`) {
		t.Fatalf("POST /api/v1/hub/install task_flow failed (%d): %s", instFlow.Code, instFlow.Body.String())
	}
	allTasks, _ := eng.Store().ListTasks(t.Context(), tasks.TaskFilter{Limit: 50})
	foundHubFlow := false
	for _, tk := range allTasks {
		if tk.CreatedVia == "hub" && tk.Status == tasks.StatusDraft && tk.Tainted && tk.ApprovalPolicy == tasks.ApprovalManual && tk.WorkflowGraph != nil && len(tk.WorkflowGraph.Nodes) == 5 {
			foundHubFlow = true
		}
	}
	if !foundHubFlow {
		t.Fatalf("expected hub task_flow installed as manual Draft+Tainted task with 5 nodes, tasks=%+v", allTasks)
	}

	instCurve := stage4Req(h, "POST", srv.URL, "/api/v1/hub/install", `{"id":"hub-wen-adaptive-curve"}`, token, srv.URL, csrf)
	if instCurve.Code != 200 || !strings.Contains(instCurve.Body.String(), `"deployedTarget":"wen_mining"`) {
		t.Fatalf("POST /api/v1/hub/install wen_curve failed (%d): %s", instCurve.Code, instCurve.Body.String())
	}

	expResp := stage4Req(h, "POST", srv.URL, "/api/v1/hub/export-task", `{"taskId":"`+createdTask.ID+`","authorName":"Owner Quant","priceMonthlyUsd":19,"priceMonthlyFcod":150}`, token, srv.URL, csrf)
	if expResp.Code != 200 {
		t.Fatalf("POST /api/v1/hub/export-task failed (%d): %s", expResp.Code, expResp.Body.String())
	}
	var exported hub.Package
	if err := json.Unmarshal(expResp.Body.Bytes(), &exported); err != nil || !exported.Verified || exported.Kind != hub.KindTaskFlow || exported.PlatformFeePct != hub.DefaultPlatformFeePct {
		t.Fatalf("unexpected exported hub package: %+v err=%v", exported, err)
	}
	if strings.Contains(exported.Payload, "secret-hot-wallet-id") {
		t.Fatalf("hub export leaked walletHandle: %s", exported.Payload)
	}
}
