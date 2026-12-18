package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/swarm"
)

func TestStage6HubSwarmCoreRoutesWSAndMCP(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. Optional SQLite registry covers hub and swarm databases.
	paths := OptionalStateSQLitePaths()
	if !slices.Contains(paths, "hub/hub.sqlite") || !slices.Contains(paths, "swarm/swarm.sqlite") {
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

	// 3. Swarm opt-in disabled by default, live copy blocked, shadow/paper broadcast marks untrusted=true.
	swStatus := stage4Req(h, "GET", srv.URL, "/api/v1/swarm/status", "", token, "", "")
	if swStatus.Code != 200 {
		t.Fatalf("GET /api/v1/swarm/status failed (%d): %s", swStatus.Code, swStatus.Body.String())
	}
	var st swarm.StatusView
	if err := json.Unmarshal(swStatus.Body.Bytes(), &st); err != nil || st.Config.Enabled || !st.LiveCopyLocked || !st.WENHeld {
		t.Fatalf("unexpected default swarm status: %+v err=%v", st, err)
	}
	liveResp := stage4Req(h, "PUT", srv.URL, "/api/v1/swarm/config", `{"copyMode":"live"}`, token, srv.URL, csrfToken(token))
	if liveResp.Code != 403 {
		t.Fatalf("expected 403 for live copy mode, got %d: %s", liveResp.Code, liveResp.Body.String())
	}
	disabledSig := stage4Req(h, "POST", srv.URL, "/api/v1/swarm/signals", `{"symbol":"BTC","direction":"LONG","thesis":"Should fail","confidence":0.7}`, token, srv.URL, csrfToken(token))
	if disabledSig.Code != 403 {
		t.Fatalf("expected 403 while swarm disabled, got %d", disabledSig.Code)
	}
	enableResp := stage4Req(h, "PUT", srv.URL, "/api/v1/swarm/config", `{"enabled":true,"copyMode":"paper"}`, token, srv.URL, csrfToken(token))
	if enableResp.Code != 200 || !strings.Contains(enableResp.Body.String(), `"enabled":true`) {
		t.Fatalf("PUT /api/v1/swarm/config failed (%d): %s", enableResp.Code, enableResp.Body.String())
	}
	sigResp := stage4Req(h, "POST", srv.URL, "/api/v1/swarm/signals", `{"symbol":"SOL","direction":"LONG","thesis":"Volume impulse","confidence":0.8}`, token, srv.URL, csrfToken(token))
	if sigResp.Code != 200 || !strings.Contains(sigResp.Body.String(), `"untrusted":true`) {
		t.Fatalf("POST /api/v1/swarm/signals failed (%d): %s", sigResp.Code, sigResp.Body.String())
	}

	// 4. Stream WS topic parsing supports swarm, and MCP tools/resources expose Stage 6.
	if p, err := parseStreamTopic("swarm"); err != nil || p.kind != "swarm" {
		t.Fatalf("parseStreamTopic(swarm) failed: %+v err=%v", p, err)
	}
	if !mcpReadTools["list_hub_packages"] || !mcpReadTools["get_swarm_status"] || !mcpDraftTools["draft_hub_install"] || !mcpDraftTools["draft_swarm_signal"] {
		t.Fatal("missing Stage 6 MCP tools")
	}
	if _, err := readMCPResource(t.Context(), srv.Store, "fased://hub/packages"); err != nil {
		t.Fatalf("readMCPResource(fased://hub/packages) failed: %v", err)
	}
	if _, err := readMCPResource(t.Context(), srv.Store, "fased://swarm/status"); err != nil {
		t.Fatalf("readMCPResource(fased://swarm/status) failed: %v", err)
	}
}

func TestHubExportScriptAndInstallIndicatorAndTaskFlow(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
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

func TestHubWENCurveInstallAndReadback(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. Empty list before any WEN curve is installed.
	emptyResp := stage4Req(h, "GET", srv.URL, "/api/v1/hub/wen-curves", "", token, "", "")
	if emptyResp.Code != 200 {
		t.Fatalf("GET /api/v1/hub/wen-curves failed (%d): %s", emptyResp.Code, emptyResp.Body.String())
	}
	var before struct {
		Curves []InstalledHubWENCurve `json:"curves"`
		Count  int                    `json:"count"`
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
		Curves []InstalledHubWENCurve `json:"curves"`
		Count  int                    `json:"count"`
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
