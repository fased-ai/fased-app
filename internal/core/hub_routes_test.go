package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/marketdata"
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
	if _, err := readMCPResource(t.Context(), srv.Store, "fased://hub/packages"); err != nil {
		t.Fatalf("readMCPResource(fased://hub/packages) failed: %v", err)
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
