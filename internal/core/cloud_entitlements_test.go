package core

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/cloud"
	"github.com/fased-ai/fased-app/internal/custody"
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
	srv.Store.providerFixture = true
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
	if status.Entitlement.Tier != cloud.TierFree || status.SolanaFeeBps != 50 || status.HyperliquidFeeTenthsBps != 30 || status.WENMiningFeeBps != 0 {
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

func TestCloudRunnerWakeupAlertsAndLiveHubSync(t *testing.T) {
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

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)
	srv.Store.SetCloudEntitlementVerifierKey(pubHex)
	srv.Store.SetCloudAllowLoopbackForTest(true)

	// Prepare one valid signed remote hub package + one tampered package.
	authorPub, authorPriv, _ := ed25519.GenerateKey(nil)
	validRemote := hub.Package{
		ID:          "hub-remote-curve-live",
		Name:        "Live Synced Curve",
		Kind:        hub.KindWENCurve,
		Version:     "1.0.0",
		AuthorName:  "Live Publisher",
		Description: "Signed remote curve",
		Category:    "mining",
		Payload:     `{"name":"Live Synced Curve","weights":[10,20,40,20,10]}`,
	}
	if err := hub.SignPackage(authorPriv, &validRemote); err != nil {
		t.Fatal(err)
	}
	tamperedRemote := validRemote
	tamperedRemote.ID = "hub-remote-tampered"
	tamperedRemote.Payload = `{"name":"Tampered","weights":[100,0,0,0,0]}`
	_ = authorPub

	publishedToRemote := 0
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/runner/alerts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"subjectKey":    "self-hosted-free",
				"telegramReady": true,
				"targets": []map[string]any{
					{"targetId": "self-hosted-free:webhook", "channel": "webhook", "webhookUrl": "https://example.com/wakeup", "minNewsUrgency": 0.85, "enabled": true},
				},
				"deliveries": []map[string]any{},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/runner/alerts":
			_ = json.NewEncoder(w).Encode(map[string]any{"saved": true, "targetId": "self-hosted-free:webhook"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/runner/alerts/test":
			_ = json.NewEncoder(w).Encode(map[string]any{"delivered": true, "statusCode": 200, "deliveryId": "dlv_test_1", "summary": "webhook_delivered"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/runner/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":           "ok",
				"totalSyncedTasks": 2,
				"activeWorkspaces": 1,
				"regions":          []string{"us-east"},
				"recentTicks": []map[string]any{
					{"tick_at": time.Now().Unix(), "region": "global-edge", "due_tasks": 1, "dispatched_tasks": 1, "news_refreshed": 3, "duration_ms": 21, "summary": "ok"},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/hub/catalog":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"packages": []cloud.RemoteHubPackage{
					{
						ID:              validRemote.ID,
						Kind:            validRemote.Kind,
						Name:            validRemote.Name,
						Version:         validRemote.Version,
						AuthorName:      validRemote.AuthorName,
						Description:     validRemote.Description,
						Category:        validRemote.Category,
						AuthorPubKeyHex: validRemote.AuthorPubKeyHex,
						SignatureHex:    validRemote.SignatureHex,
						Payload:         validRemote.Payload,
					},
					{
						ID:              tamperedRemote.ID,
						Kind:            tamperedRemote.Kind,
						Name:            tamperedRemote.Name,
						Version:         tamperedRemote.Version,
						AuthorName:      tamperedRemote.AuthorName,
						AuthorPubKeyHex: tamperedRemote.AuthorPubKeyHex,
						SignatureHex:    tamperedRemote.SignatureHex,
						Payload:         tamperedRemote.Payload,
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/hub/publish":
			publishedToRemote++
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(map[string]any{"published": true})
		default:
			w.WriteHeader(404)
		}
	}))
	defer mockCloud.Close()

	// 1. Wake-up receiver MUST fail-closed with 403 while CloudRunnerEnabled is false.
	nowSec := time.Now().UTC().Unix()
	wakeBody := `{"schema":"fased-runner-alert/1","deliveryId":"dlv_wake_1","kind":"task_due","taskId":"tsk-1","title":"Scheduled task due","detail":"BTC trigger ready"}`
	wakeSig, _ := cloud.SignRunnerWakeupBody(priv, "dlv_wake_1", nowSec, []byte(wakeBody))
	postWake := func(sig string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, srv.URL+"/api/v1/cloud/runner/wakeup", strings.NewReader(wakeBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Fased-Cloud-Delivery-Id", "dlv_wake_1")
		req.Header.Set("X-Fased-Cloud-Timestamp", strconv.FormatInt(nowSec, 10))
		req.Header.Set("X-Fased-Cloud-Signature-Ed25519", sig)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := postWake(wakeSig); rec.Code != 403 {
		t.Fatalf("expected 403 when CloudRunnerEnabled=false, got %d: %s", rec.Code, rec.Body.String())
	}

	// Enable Cloud Runner and point apiBaseUrl to mockCloud.
	cfgBody := `{"apiBaseUrl":"` + mockCloud.URL + `","rpcBaseUrl":"` + mockCloud.URL + `","cloudRunnerEnabled":true,"mevRelayMode":"standard","cloudRunnerRegion":"us-east"}`
	if rec := stage4Req(h, http.MethodPut, srv.URL, "/api/v1/cloud/config", cfgBody, token, srv.URL, csrf); rec.Code != 200 {
		t.Fatalf("PUT /api/v1/cloud/config failed (%d): %s", rec.Code, rec.Body.String())
	}

	// 2. Tampered signature rejected (403); valid Ed25519 accepted (200) + records automation notification; replay rejected (409).
	if rec := postWake(strings.Repeat("00", 64)); rec.Code != 403 {
		t.Fatalf("expected 403 on bad wake-up signature, got %d", rec.Code)
	}
	if rec := postWake(wakeSig); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"verified":true`) {
		t.Fatalf("expected 200 on valid wake-up, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := postWake(wakeSig); rec.Code != 409 {
		t.Fatalf("expected 409 replay rejection, got %d: %s", rec.Code, rec.Body.String())
	}
	autoSvc, err := srv.Store.automationService()
	if err != nil {
		t.Fatal(err)
	}
	ntfs, err := autoSvc.ListNotifications(t.Context(), automation.NotificationFilter{Limit: 10})
	if err != nil || len(ntfs.Notifications) == 0 || ntfs.Notifications[0].Title != "Scheduled task due" {
		t.Fatalf("expected local notification from signed wake-up, got %+v err=%v", ntfs, err)
	}

	// 3. Alerts CRUD + Test + Runner Status proxy routes.
	if rec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/cloud/runner/alerts", `{"channel":"webhook","webhookUrl":"https://example.com/wakeup","minNewsUrgency":0.85,"enabled":true}`, token, srv.URL, csrf); rec.Code != 200 {
		t.Fatalf("POST /api/v1/cloud/runner/alerts failed (%d): %s", rec.Code, rec.Body.String())
	}
	if rec := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/cloud/runner/alerts", "", token, srv.URL, csrf); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"telegramReady":true`) {
		t.Fatalf("GET /api/v1/cloud/runner/alerts failed (%d): %s", rec.Code, rec.Body.String())
	}
	if rec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/cloud/runner/alerts/test", `{}`, token, srv.URL, csrf); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"delivered":true`) {
		t.Fatalf("POST /api/v1/cloud/runner/alerts/test failed (%d): %s", rec.Code, rec.Body.String())
	}
	if rec := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/cloud/runner/status", "", token, srv.URL, csrf); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"durationMs":21`) {
		t.Fatalf("GET /api/v1/cloud/runner/status failed (%d): %s", rec.Code, rec.Body.String())
	}

	// 4. Live Hub Sync imports signed package and rejects tampered package; export-task publishRemote pushes upstream.
	syncRec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/hub/sync", `{}`, token, srv.URL, csrf)
	if syncRec.Code != 200 {
		t.Fatalf("POST /api/v1/hub/sync failed (%d): %s", syncRec.Code, syncRec.Body.String())
	}
	var syncOut HubSyncResult
	if err := json.Unmarshal(syncRec.Body.Bytes(), &syncOut); err != nil || syncOut.Synced != 1 || syncOut.Rejected != 1 {
		t.Fatalf("expected 1 synced + 1 rejected hub package, got %+v err=%v", syncOut, err)
	}

	eng, _ := srv.Store.tasksEngine()
	tk, err := eng.CreateTask(t.Context(), tasks.Task{
		Name:          "Live Hub Export Flow",
		GoalDomain:    tasks.GoalTrading,
		GoalObjective: "Verify remote hub publishing",
		ScheduleKind:  tasks.ScheduleInterval,
		ScheduleSpec:  tasks.ScheduleSpec{IntervalSec: 300},
		ExecMode:      tasks.ExecStandalone,
		Status:        tasks.StatusDraft,
	})
	if err != nil {
		t.Fatal(err)
	}
	pubRec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/hub/export-task", `{"taskId":"`+tk.ID+`","publishRemote":true}`, token, srv.URL, csrf)
	if pubRec.Code != 200 || publishedToRemote != 1 {
		t.Fatalf("POST /api/v1/hub/export-task publishRemote failed (%d, remoteCount=%d): %s", pubRec.Code, publishedToRemote, pubRec.Body.String())
	}
}

func TestCloudLiveWalletClaimAndRemoteStatus(t *testing.T) {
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

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(pub)
	srv.Store.SetCloudEntitlementVerifierKey(pubHex)
	srv.Store.SetCloudAllowLoopbackForTest(true)

	cs, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cs.CreateNativeWallet(t.Context(), "Staker Wallet", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Direct ownership-proof endpoint produces domain-separated Ed25519 proof.
	proofRec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/"+w.ID+"/ownership-proof", `{"tier":"wensat_staker","issuer":"api.fased.ai"}`, token, srv.URL, csrf)
	if proofRec.Code != 200 || !strings.Contains(proofRec.Body.String(), "fased-ownership-v1") {
		t.Fatalf("POST /api/v1/wallets/{id}/ownership-proof failed (%d): %s", proofRec.Code, proofRec.Body.String())
	}

	// 2. Mock api.fased.ai verifying the signed ownership proof and returning a signed WENSAT Staker entitlement.
	mockCloud := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/health":
			_ = json.NewEncoder(rw).Encode(map[string]any{"service": "fased-cloud-control-plane", "status": "ok", "edgeColo": "DFW", "issuerSigningReady": true})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/pricing":
			_ = json.NewEncoder(rw).Encode(map[string]any{"currency": "USD", "fcodDiscountPct": 25, "tiers": []map[string]any{{"tier": "pro", "name": "Fased Pro", "monthlyUsd": 39}}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/runner/status":
			_ = json.NewEncoder(rw).Encode(map[string]any{"status": "ok", "totalSyncedTasks": 1, "activeWorkspaces": 1, "recentTicks": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/billing/wallet/claim":
			var p cloud.WalletClaimPayload
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				rw.WriteHeader(400)
				return
			}
			_, pkBytes, pkErr := custody.ValidateSolanaPublicAddress(p.WalletPubkey)
			sigBytes, sigErr := hex.DecodeString(p.SignatureHex)
			msg := "fased-ownership-v1\naction:claim_tier\ntier:" + p.Tier + "\nwallet:" + p.WalletPubkey + "\nnonce:" + p.Nonce + "\nissuedAt:" + strconv.FormatInt(p.IssuedAt, 10) + "\nissuer:api.fased.ai"
			if pkErr != nil || sigErr != nil || !ed25519.Verify(pkBytes[:], []byte(msg), sigBytes) {
				rw.WriteHeader(403)
				_ = json.NewEncoder(rw).Encode(map[string]any{"error": "wallet_ownership_signature_invalid"})
				return
			}
			ent := cloud.EntitlementClaims{
				TokenID:          "ent-wallet-claim-1",
				Subject:          p.WalletPubkey,
				Tier:             cloud.TierWensatStaker,
				PaymentRail:      cloud.RailNone,
				Features:         cloud.DefaultFeaturesForTier(cloud.TierWensatStaker),
				APICallsPerMonth: 10000,
				IssuedAt:         time.Now().UTC().Unix() - 10,
				ExpiresAt:        time.Now().UTC().Unix() + 86400,
			}
			_ = cloud.SignEntitlement(priv, &ent)
			_ = json.NewEncoder(rw).Encode(map[string]any{"verified": true, "walletPubkey": p.WalletPubkey, "tier": ent.Tier, "entitlement": ent})
		default:
			rw.WriteHeader(404)
		}
	}))
	defer mockCloud.Close()

	cfgBody := `{"apiBaseUrl":"` + mockCloud.URL + `","rpcBaseUrl":"` + mockCloud.URL + `","cloudRunnerEnabled":false,"mevRelayMode":"standard","cloudRunnerRegion":"us-east"}`
	if rec := stage4Req(h, http.MethodPut, srv.URL, "/api/v1/cloud/config", cfgBody, token, srv.URL, csrf); rec.Code != 200 {
		t.Fatalf("PUT /api/v1/cloud/config failed (%d): %s", rec.Code, rec.Body.String())
	}

	remoteRec := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/cloud/remote-status", "", token, srv.URL, csrf)
	if remoteRec.Code != 200 || !strings.Contains(remoteRec.Body.String(), `"reachable":true`) || !strings.Contains(remoteRec.Body.String(), `"edgeColo":"DFW"`) {
		t.Fatalf("GET /api/v1/cloud/remote-status failed (%d): %s", remoteRec.Code, remoteRec.Body.String())
	}

	// 3. 1-click wallet tier claim signs proof, verifies remotely, and auto-activates WENSAT Staker (25 bps).
	claimRec := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/cloud/claim/wallet", `{"walletId":"`+w.ID+`","tier":"wensat_staker"}`, token, srv.URL, csrf)
	if claimRec.Code != 200 || !strings.Contains(claimRec.Body.String(), `"solanaFeeBps":25`) {
		t.Fatalf("POST /api/v1/cloud/claim/wallet failed (%d): %s", claimRec.Code, claimRec.Body.String())
	}
}
