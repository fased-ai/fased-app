package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestHubCoreRoutesWSAndMCP(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. Optional SQLite registry includes only the Hub catalog.
	paths := OptionalStateSQLitePaths()
	if !slices.Contains(paths, "hub/hub.sqlite") || slices.Contains(paths, "swarm/swarm.sqlite") {
		t.Fatalf("missing stage6 sqlite paths: %v", paths)
	}

	// 2. Hub verified packages list + WEN held + install route.
	hubListResp := stage4Req(h, "GET", srv.URL, "/api/v1/hub/packages", "", token, "", "")
	if hubListResp.Code != 200 || !strings.Contains(hubListResp.Body.String(), `"wenHeld":true`) {
		t.Fatalf("GET /api/v1/hub/packages failed (%d): %s", hubListResp.Code, hubListResp.Body.String())
	}
	var view hub.ListView
	if err := json.Unmarshal(hubListResp.Body.Bytes(), &view); err != nil || len(view.Packages) == 0 {
		t.Fatalf("unexpected hub list view: %+v err=%v", view, err)
	}
	instResp := stage4Req(h, "POST", srv.URL, "/api/v1/hub/install", `{"id":"`+view.Packages[0].ID+`"}`, token, srv.URL, csrfToken(token))
	if instResp.Code != 200 || !strings.Contains(instResp.Body.String(), `"installed":true`) {
		t.Fatalf("POST /api/v1/hub/install failed (%d): %s", instResp.Code, instResp.Body.String())
	}
	var instPkg hub.Package
	if err := json.Unmarshal(instResp.Body.Bytes(), &instPkg); err != nil || instPkg.DeployedTarget == "" {
		t.Fatalf("expected deployedTarget on installed hub package: %+v err=%v", instPkg, err)
	}
	if instPkg.ID == "hub-momentum-rsi" {
		ql, qErr := srv.Store.quantLabService()
		if qErr != nil {
			t.Fatalf("quantLabService: %v", qErr)
		}
		if _, found, gErr := ql.GetScript(t.Context(), "hub-momentum-rsi"); gErr != nil || !found {
			t.Fatalf("expected hub-momentum-rsi deployed into quantlab: found=%v err=%v", found, gErr)
		}
	}
	instWL := stage4Req(h, "POST", srv.URL, "/api/v1/hub/install", `{"id":"hub-macro-watchlist"}`, token, srv.URL, csrfToken(token))
	if instWL.Code != 200 || !strings.Contains(instWL.Body.String(), `"deployedTarget":"marketdata"`) {
		t.Fatalf("POST /api/v1/hub/install hub-macro-watchlist failed (%d): %s", instWL.Code, instWL.Body.String())
	}
	mdSvc, mErr := srv.Store.marketDataService()
	if mErr != nil {
		t.Fatalf("marketDataService: %v", mErr)
	}
	wls, wErr := mdSvc.ListWatchlists(t.Context())
	if wErr != nil || !slices.ContainsFunc(wls, func(w marketdata.Watchlist) bool { return w.ID == "hub-macro-watchlist" && len(w.Items) > 0 }) {
		t.Fatalf("expected hub-macro-watchlist deployed into marketdata: %+v err=%v", wls, wErr)
	}

	if _, err := parseStreamTopic("swarm"); err == nil {
		t.Error("peer stream remains accessible")
	}
	if !agents.MCPDraftTools["draft_hub_install"] {
		t.Error("Hub draft unavailable")
	}
	if _, err := srv.Store.mcpHost().ReadToolResource(t.Context(), "fased://hub/packages"); err != nil {
		t.Fatalf("ReadToolResource(fased://hub/packages) failed: %v", err)
	}
}

func TestHubExportScriptAndInstallIndicatorAndTaskFlow(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. Export built-in indicator ind-ma-ribbon to Community Hub (signed + AST verified).
	expResp := stage4Req(h, "POST", srv.URL, "/api/v1/hub/export-script", `{"scriptId":"ind-ma-ribbon","authorName":"Chart Quant","version":"1.0.0"}`, token, srv.URL, csrfToken(token))
	if expResp.Code != 200 {
		t.Fatalf("POST /api/v1/hub/export-script failed (%d): %s", expResp.Code, expResp.Body.String())
	}
	var exported hub.Package
	if err := json.Unmarshal(expResp.Body.Bytes(), &exported); err != nil {
		t.Fatalf("decode exported pkg: %v", err)
	}
	if !exported.Verified || exported.Category != "indicator" || exported.ID != "ind-ma-ribbon" || exported.SignatureHex == "" {
		t.Fatalf("unexpected exported package: %+v", exported)
	}

	// Nonexistent script returns 404.
	missingResp := stage4Req(h, "POST", srv.URL, "/api/v1/hub/export-script", `{"scriptId":"does-not-exist"}`, token, srv.URL, csrfToken(token))
	if missingResp.Code != 404 {
		t.Fatalf("expected 404 for nonexistent scriptId, got %d: %s", missingResp.Code, missingResp.Body.String())
	}

	// 2. Install seeded indicator hub-vwap-sigma-bands and verify category == "indicator" in quantlab.
	instInd := stage4Req(h, "POST", srv.URL, "/api/v1/hub/install", `{"id":"hub-vwap-sigma-bands"}`, token, srv.URL, csrfToken(token))
	if instInd.Code != 200 {
		t.Fatalf("POST /api/v1/hub/install hub-vwap-sigma-bands failed (%d): %s", instInd.Code, instInd.Body.String())
	}
	ql, err := srv.Store.quantLabService()
	if err != nil {
		t.Fatalf("quantLabService: %v", err)
	}
	rec, found, err := ql.GetScript(t.Context(), "hub-vwap-sigma-bands")
	if err != nil || !found || rec.Category != "indicator" {
		t.Fatalf("expected installed indicator with category=indicator: found=%v rec=%+v err=%v", found, rec, err)
	}

	// 3. Install seeded strategy task flow hub-hl-breakout-flow and verify draft task created in Tasks engine.
	instFlow := stage4Req(h, "POST", srv.URL, "/api/v1/hub/install", `{"id":"hub-hl-breakout-flow"}`, token, srv.URL, csrfToken(token))
	if instFlow.Code != 200 || !strings.Contains(instFlow.Body.String(), `"deployedTarget":"tasks"`) {
		t.Fatalf("POST /api/v1/hub/install hub-hl-breakout-flow failed (%d): %s", instFlow.Code, instFlow.Body.String())
	}
	tasksResp := stage4Req(h, "GET", srv.URL, "/api/v1/tasks", "", token, "", "")
	if tasksResp.Code != 200 || !strings.Contains(tasksResp.Body.String(), "Hyperliquid Breakout Workflow") {
		t.Fatalf("expected Hyperliquid Breakout Workflow in GET /api/v1/tasks (%d): %s", tasksResp.Code, tasksResp.Body.String())
	}
}

func TestCoreLifecycleHub(t *testing.T) {
	s := fixtureStore(t)
	block := filepath.Join(s.dir, "hub")
	if err := os.WriteFile(block, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	if rt, err := s.hubService(); err == nil || rt != nil {
		t.Fatal("partial hub exposed")
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	one, err := s.hubService()
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.hubService()
	if err != nil || two != one {
		t.Fatal("duplicated hub")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if rt, err := s.hubService(); err == nil || rt != nil {
		t.Error("closed store recreated Hub")
	}
}

func TestHubWENCurveInstallAndReadback(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. Empty list before any WEN curve is installed.
	emptyResp := stage4Req(h, "GET", srv.URL, "/api/v1/hub/wen-curves", "", token, "", "")
	if emptyResp.Code != 200 {
		t.Fatalf("GET /api/v1/hub/wen-curves failed (%d): %s", emptyResp.Code, emptyResp.Body.String())
	}
	var before struct {
		Curves []hub.InstalledWENCurve `json:"curves"`
		Count  int                     `json:"count"`
	}
	if err := json.Unmarshal(emptyResp.Body.Bytes(), &before); err != nil || before.Count != 0 || len(before.Curves) != 0 {
		t.Fatalf("expected empty installed wen curves before install, got %+v err=%v", before, err)
	}

	// 2. Method guard rejects POST.
	badMethod := stage4Req(h, "POST", srv.URL, "/api/v1/hub/wen-curves", `{}`, token, srv.URL, csrfToken(token))
	if badMethod.Code != 405 {
		t.Fatalf("expected 405 on POST /api/v1/hub/wen-curves, got %d", badMethod.Code)
	}

	// 3. Install seeded hub-wen-adaptive-curve and read back cleanly via GET /api/v1/hub/wen-curves.
	instResp := stage4Req(h, "POST", srv.URL, "/api/v1/hub/install", `{"id":"hub-wen-adaptive-curve"}`, token, srv.URL, csrfToken(token))
	if instResp.Code != 200 || !strings.Contains(instResp.Body.String(), `"deployedTarget":"wen_mining"`) {
		t.Fatalf("POST /api/v1/hub/install hub-wen-adaptive-curve failed (%d): %s", instResp.Code, instResp.Body.String())
	}
	afterResp := stage4Req(h, "GET", srv.URL, "/api/v1/hub/wen-curves", "", token, "", "")
	if afterResp.Code != 200 {
		t.Fatalf("GET /api/v1/hub/wen-curves after install failed (%d): %s", afterResp.Code, afterResp.Body.String())
	}
	var after struct {
		Curves []hub.InstalledWENCurve `json:"curves"`
		Count  int                     `json:"count"`
	}
	if err := json.Unmarshal(afterResp.Body.Bytes(), &after); err != nil || after.Count != 1 || len(after.Curves) != 1 {
		t.Fatalf("expected 1 installed wen curve, got %+v err=%v", after, err)
	}
	curve := after.Curves[0]
	if curve.HubPackageID != "hub-wen-adaptive-curve" || curve.Preset != "wide" || len(curve.Weights) != 5 {
		t.Fatalf("unexpected installed wen curve payload: %+v", curve)
	}
	if curve.Weights[0] != 12 || curve.Weights[2] != 32 || curve.Weights[4] != 12 {
		t.Fatalf("unexpected wen curve weights: %+v", curve.Weights)
	}
}

func TestHubCurvePreservesUnreadableStore(t *testing.T) {
	dir := fixtureDir(t)
	srv, err := StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	path := filepath.Join(dir, "wen-hub-curves.json")
	if err = os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = srv.Store.deployment.Install(t.Context(), hub.InstallRequest{ID: "hub-wen-adaptive-curve"})
	if err == nil {
		t.Fatal("installed over corrupt curve store")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "{" {
		t.Fatal("original curve store lost")
	}
}

func TestE5HubInstallRetry(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	req := hub.InstallRequest{ID: "hub-hl-breakout-flow"}
	eng, err := s.deployment.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	interrupted := s.deployment
	interrupted.Tasks = func() (hub.TaskAccess, error) {
		access := eng
		access.CreateTask = func(ctx context.Context, in tasks.Task) (tasks.Task, error) {
			if _, err := eng.CreateTask(ctx, in); err != nil {
				t.Fatal(err)
			}
			return tasks.Task{}, errors.New("lost reply after task commit")
		}
		return access, nil
	}
	if _, err = interrupted.Install(ctx, req); err == nil {
		t.Fatal("lost reply reported success")
	}
	if _, err = interrupted.ForkTask(ctx, req.ID, "Retry Fork", "Fixture", "1.0.0", nil); err == nil {
		t.Fatal("lost fork reply reported success")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	s.providerFixture = true
	for range 2 {
		if _, err = s.deployment.Install(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.deployment.ForkTask(ctx, req.ID, "Retry Fork", "Fixture", "1.0.0", nil); err != nil {
		t.Fatal(err)
	}
	req.Bindings = &hub.InstallBindings{Symbol: "OTHER"}
	if _, err = s.deployment.Install(ctx, req); !errors.Is(err, hub.ErrLocalCollision) {
		t.Errorf("different binding reused draft: %v", err)
	}
	eng, err = s.deployment.Tasks()
	if err != nil {
		t.Fatal(err)
	}
	list, err := eng.ListTasks(ctx, tasks.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, v := range list {
		if v.TemplateID != req.ID {
			continue
		}
		counts[v.CreatedVia]++
		if !v.Tainted || v.Status != tasks.StatusDraft || v.ApprovalPolicy != tasks.ApprovalManual || v.ExecutionBinding.AccountID != "" || v.ExecutionBinding.WalletHandle != "" {
			t.Error("unbound task gained authority")
		}
	}
	if counts["hub"] != 1 || counts["hub_fork"] != 1 {
		t.Errorf("retry left %v tasks", counts)
	}
}

func TestE5HubApproval(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	args := json.RawMessage(`{"id":"hub-hl-breakout-flow"}`)
	th, err := s.History.CreateThread(ctx, "operator", "Hub", "", "")
	if err != nil {
		t.Fatal(err)
	}
	ap := createPendingApprovalFixture(t, s, th.ID, "draft_hub_install", args)
	var review map[string]any
	if err = json.Unmarshal([]byte(ap.PayloadJSON), &review); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"version", "name", "kind", "payloadPreview", "authorPubKeyHex", "payloadSha256"} {
		orig := review[key]
		review[key] = ""
		raw, _ := json.Marshal(review)
		if _, err := executeDraftHubInstall(ctx, s, "", raw); err == nil {
			t.Errorf("accepted missing %s", key)
		}
		review[key] = orig
	}
	mcp, err := s.History.SourceThread(ctx, "operator", "mcp", "mcp-approvals", "MCP Approvals")
	if err != nil {
		t.Fatal(err)
	}
	other, err := previewDraftHubInstall(ctx, s, "", json.RawMessage(`{"id":"hub-macro-watchlist"}`))
	if err != nil {
		t.Fatal(err)
	}
	changed, err := s.History.QueueReview(ctx, mcp, "draft_hub_install", string(args), other, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Turns.ResolveApproval(ctx, changed.ID, "approve", "", nil, false, nil); err == nil {
		t.Error("substituted review accepted")
	}
	if pending, err := s.History.GetApproval(ctx, changed.ID); err != nil || pending.Status != "pending" {
		t.Fatal("substituted review consumed", err)
	}
	result, err := s.Turns.ResolveApproval(ctx, ap.ID, "approve", "", nil, false, nil)
	if err != nil || result.ToolCall.Status != "completed" {
		t.Errorf("reviewed install failed: %v %s", err, result.ToolCall.ErrorText)
	}
	if _, err := s.Turns.ResolveApproval(ctx, ap.ID, "approve", "", nil, false, nil); !errors.Is(err, ErrConflict) {
		t.Errorf("replay: %v", err)
	}
}

func TestE5HubAdmission(t *testing.T) {
	s := fixtureStore(t)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:8181", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/hub/unknown", "/api/v1/hub/install/", "/api/v1/other"} {
		w := httptest.NewRecorder()
		if h.handleHubRoute(w, httptest.NewRequest("GET", path, nil), token) || w.Body.Len() != 0 {
			t.Error("lost fallthrough", path)
		}
	}
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/hub/sources?id=custom", strings.NewReader(`{"id":"other"}`))
	r.Header.Set("Origin", "http://127.0.0.1:8181")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", csrfToken(token))
	w := httptest.NewRecorder()
	if !h.handleHubRoute(w, r, token) || w.Code != 400 {
		t.Errorf("conflicting source IDs: %d", w.Code)
	}
	rt, err := s.hubService()
	if err != nil {
		t.Fatal(err)
	}
	src, err := rt.UpsertSource(t.Context(), "custom", "Fixture", "example/repo", false, false)
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://127.0.0.1:8181"
	for _, v := range []struct {
		origin, csrf string
		want         int
	}{{"https://invalid.example", csrfToken(token), 403}, {origin, "", 403}, {origin, csrfToken(token), 200}, {origin, csrfToken(token), 404}} {
		r := httptest.NewRequest("DELETE", "/api/v1/hub/sources?id="+src.ID, nil)
		r.Header.Set("Origin", v.origin)
		r.Header.Set("X-CSRF-Token", v.csrf)
		w := httptest.NewRecorder()
		if !h.handleHubRoute(w, r, token) || w.Code != v.want {
			t.Errorf("delete got %d want %d", w.Code, v.want)
		}
	}
}
