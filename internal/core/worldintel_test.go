package core

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/worldintel"
)

func TestWorldIntelHTTPAndAgentMCPIntegration(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Unauthenticated request rejected cleanly.
	unauth := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/intel/events", "", "", "", "", "application/json")
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated /api/v1/intel/events, got %d", unauth.StatusCode)
	}

	// Read endpoints return deterministic multi-region fixture data + arbitrage spreads.
	for _, path := range []string{
		"/api/v1/intel/events?limit=10",
		"/api/v1/intel/events?region=mena&ticker=OIL",
		"/api/v1/intel/map?hours=72",
		"/api/v1/intel/predictions",
		"/api/v1/intel/sources",
	} {
		resp := doV2JSONRequest(t, http.MethodGet, ts.URL+path, "", token, "", "", "application/json")
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			t.Fatalf("GET %s expected 200, got %d", path, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// Prediction markets expose tradable Polymarket odds in fixture mode (zero retired Kalshi rows).
	predResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/intel/predictions", "", token, "", "", "application/json")
	var predBody map[string]any
	_ = json.NewDecoder(predResp.Body).Decode(&predBody)
	predResp.Body.Close()
	if int(predBody["count"].(float64)) < 3 {
		t.Fatalf("expected >=3 Polymarket predictions, got %+v", predBody)
	}
	if mkts, ok := predBody["markets"].([]any); ok {
		for _, item := range mkts {
			if m, ok := item.(map[string]any); ok && strings.EqualFold(m["venue"].(string), "kalshi") {
				t.Fatalf("expected retired Kalshi venue omitted, got %+v", m)
			}
		}
	}

	// CSRF enforced on PUT sources & POST sync.
	badCSRF := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/intel/sources", ts.URL, token, "", `{"id":"c1","name":"C1","kind":"rss","endpoint":"https://c1.invalid/rss.xml","category":"macro","region":"na"}`, "application/json")
	badCSRF.Body.Close()
	if badCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 missing CSRF on PUT /api/v1/intel/sources, got %d", badCSRF.StatusCode)
	}

	// Custom source PUT -> sync -> built-in delete refusal -> custom DELETE -> 404.
	putResp := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/intel/sources", ts.URL, token, csrf, `{"id":"custom-news","name":"Custom News","kind":"rss","endpoint":"https://custom.intel.invalid/rss.xml","category":"crypto","region":"global"}`, "application/json")
	if putResp.StatusCode != http.StatusOK {
		putResp.Body.Close()
		t.Fatalf("PUT custom source expected 200, got %d", putResp.StatusCode)
	}
	putResp.Body.Close()

	for _, enabled := range []string{"false", "true", "true"} {
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/intel/sources/custom-news/toggle", ts.URL, token, csrf, `{"enabled":`+enabled+`}`, "application/json")
		var row worldintel.SourceConfig
		err := json.NewDecoder(resp.Body).Decode(&row)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || row.ID != "custom-news" || row.Enabled != (enabled == "true") {
			t.Fatalf("toggle %s: %d %v", enabled, resp.StatusCode, err)
		}
	}
	syncResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/intel/sync", ts.URL, token, csrf, `{"sourceId":"custom-news"}`, "application/json")
	if syncResp.StatusCode != http.StatusOK {
		syncResp.Body.Close()
		t.Fatalf("POST /api/v1/intel/sync expected 200, got %d", syncResp.StatusCode)
	}
	syncResp.Body.Close()

	builtInDel := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/intel/sources/gdelt-global", ts.URL, token, csrf, "", "")
	builtInDel.Body.Close()
	if builtInDel.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting built-in source, got %d", builtInDel.StatusCode)
	}

	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/intel/sources/custom-news", ts.URL, token, csrf, "", "")
	if delResp.StatusCode != http.StatusOK {
		delResp.Body.Close()
		t.Fatalf("DELETE custom source expected 200, got %d", delResp.StatusCode)
	}
	delResp.Body.Close()

	missingDel := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/intel/sources/custom-news", ts.URL, token, csrf, "", "")
	missingDel.Body.Close()
	if missingDel.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 deleting already-deleted source, got %d", missingDel.StatusCode)
	}

	// Disconnect and reconnect with the same session. Each stream needs its own snapshot.
	for attempt := range 2 {
		streamCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/api/v1/intel/stream?region=global", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() && !strings.HasPrefix(sc.Text(), "event:") {
		}
		event := sc.Text()
		resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK || event != "event: snapshot" {
			t.Fatalf("stream %d got %d %q: %v", attempt, resp.StatusCode, event, sc.Err())
		}
	}

	// MCP tools & fased://intel/events resource work cleanly.
	mcpToolResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, `{"jsonrpc":"2.0","id":30,"method":"tools/call","params":{"name":"get_prediction_markets","arguments":{"limit":5}}}`, "application/json")
	if mcpToolResp.StatusCode != http.StatusOK {
		mcpToolResp.Body.Close()
		t.Fatalf("MCP get_prediction_markets failed: %d", mcpToolResp.StatusCode)
	}
	mcpToolResp.Body.Close()

	mcpIntelResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, `{"jsonrpc":"2.0","id":31,"method":"tools/call","params":{"name":"get_world_intel","arguments":{"ticker":"BTC","limit":5}}}`, "application/json")
	if mcpIntelResp.StatusCode != http.StatusOK {
		mcpIntelResp.Body.Close()
		t.Fatalf("MCP get_world_intel failed: %d", mcpIntelResp.StatusCode)
	}
	mcpIntelResp.Body.Close()

	mcpResResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/mcp", ts.URL, token, csrf, `{"jsonrpc":"2.0","id":32,"method":"resources/read","params":{"uri":"fased://intel/events"}}`, "application/json")
	if mcpResResp.StatusCode != http.StatusOK {
		mcpResResp.Body.Close()
		t.Fatalf("MCP fased://intel/events failed: %d", mcpResResp.StatusCode)
	}
	var resRPC map[string]any
	_ = json.NewDecoder(mcpResResp.Body).Decode(&resRPC)
	mcpResResp.Body.Close()
	text := resRPC["result"].(map[string]any)["contents"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "Federal Reserve") || !strings.Contains(text, `"untrusted":true`) {
		t.Fatalf("unexpected fased://intel/events content: %s", text)
	}

	// PR 6A.2 endpoints: stories, pulse, packs + toggle, scorecards, triage-config, story triage, x-list + audit.
	storiesResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/intel/stories?hours=72&minImportance=0&limit=20", "", token, "", "", "application/json")
	if storiesResp.StatusCode != http.StatusOK {
		storiesResp.Body.Close()
		t.Fatalf("GET /api/v1/intel/stories expected 200, got %d", storiesResp.StatusCode)
	}
	var storiesBody struct {
		Stories []struct {
			StoryID string `json:"storyId"`
		} `json:"stories"`
	}
	_ = json.NewDecoder(storiesResp.Body).Decode(&storiesBody)
	storiesResp.Body.Close()
	if len(storiesBody.Stories) == 0 {
		t.Fatal("expected seeded stories from /api/v1/intel/stories")
	}

	triageResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/intel/stories/"+storiesBody.Stories[0].StoryID+"/triage", ts.URL, token, csrf, `{"force":false}`, "application/json")
	if triageResp.StatusCode != http.StatusOK {
		triageResp.Body.Close()
		t.Fatalf("POST story triage expected 200, got %d", triageResp.StatusCode)
	}
	triageResp.Body.Close()

	pulseResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/intel/pulse?hours=24", "", token, "", "", "application/json")
	if pulseResp.StatusCode != http.StatusOK {
		pulseResp.Body.Close()
		t.Fatalf("GET /api/v1/intel/pulse expected 200, got %d", pulseResp.StatusCode)
	}
	var pulseBody map[string]any
	_ = json.NewDecoder(pulseResp.Body).Decode(&pulseBody)
	pulseResp.Body.Close()
	if pulseBody["sentiment4D"] == nil || pulseBody["marketTape"] == nil {
		t.Fatalf("unexpected /api/v1/intel/pulse payload: %+v", pulseBody)
	}

	packsResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/intel/packs", "", token, "", "", "application/json")
	if packsResp.StatusCode != http.StatusOK {
		packsResp.Body.Close()
		t.Fatalf("GET /api/v1/intel/packs expected 200, got %d", packsResp.StatusCode)
	}
	packsResp.Body.Close()

	packToggle := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/intel/packs/core-macro/toggle", ts.URL, token, csrf, `{"enabled":true}`, "application/json")
	if packToggle.StatusCode != http.StatusOK {
		packToggle.Body.Close()
		t.Fatalf("POST /api/v1/intel/packs/core-macro/toggle expected 200, got %d", packToggle.StatusCode)
	}
	packToggle.Body.Close()

	scorecardsResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/intel/scorecards", "", token, "", "", "application/json")
	if scorecardsResp.StatusCode != http.StatusOK {
		scorecardsResp.Body.Close()
		t.Fatalf("GET /api/v1/intel/scorecards expected 200, got %d", scorecardsResp.StatusCode)
	}
	scorecardsResp.Body.Close()

	badTriageCfg := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/intel/triage-config", ts.URL, token, csrf, `{"enabled":true,"localEnabled":true,"localEndpoint":"https://evil.example/v1"}`, "application/json")
	badTriageCfg.Body.Close()
	if badTriageCfg.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting non-loopback localEndpoint, got %d", badTriageCfg.StatusCode)
	}

	goodTriageCfg := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/intel/triage-config", ts.URL, token, csrf, `{"enabled":true,"localEnabled":true,"localEndpoint":"http://127.0.0.1:11434/v1","localModel":"qwen2.5:14b","escalateThreshold":80}`, "application/json")
	if goodTriageCfg.StatusCode != http.StatusOK {
		goodTriageCfg.Body.Close()
		t.Fatalf("PUT valid triage-config expected 200, got %d", goodTriageCfg.StatusCode)
	}
	goodTriageCfg.Body.Close()

	putX := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/intel/x-list", ts.URL, token, csrf, `{"listId":"190012345","bearerToken":"x-secret-bearer-do-not-echo","dailyPostLimit":500}`, "application/json")
	putX.Body.Close()
	if putX.StatusCode != 404 {
		t.Fatal("stored X credentials accepted")
	}
}

func TestWorldIntelDirectSourceReload(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	svc, err := s.worldIntelService()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	sources, err := svc.ListSources(ctx)
	if err != nil || len(sources) == 0 {
		t.Fatal("source list", err)
	}
	ch := s.worldIntelReloadChannel()
	select {
	case <-ch:
	default:
	}
	src := sources[0]
	if _, err = svc.ToggleSourceEnabled(ctx, src.ID, !src.Enabled); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	default:
		t.Error("non-HTTP source change missed reload")
	}
	if _, err = svc.ToggleSourceEnabled(ctx, "missing-id", true); err == nil {
		t.Fatal("accepted absent source")
	}
	select {
	case <-ch:
		t.Error("failed write produced reload")
	default:
	}
}

func TestWorldIntelSourceCannotChangeVenue(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	list, err := s.feeds.ListDataPlugins()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range list.Plugins {
		if v.ID != "hyperliquid" {
			continue
		}
		svc, err := s.worldIntelService()
		if err != nil {
			t.Fatal(err)
		}
		en := !v.Enabled
		if _, err = svc.SaveSource(t.Context(), worldintel.SourceInput{ID: v.ID, Name: "Example", Kind: worldintel.KindRSS, Category: worldintel.CategoryMacro, Region: worldintel.RegionGlobal, Endpoint: "https://example.com/feed.xml", Enabled: &en}); err != nil {
			t.Fatal(err)
		}
		after, err := s.feeds.ListDataPlugins()
		if err != nil {
			t.Fatal(err)
		}
		for _, next := range after.Plugins {
			if next.ID == v.ID {
				if next.Enabled != v.Enabled || next.Endpoint != v.Endpoint {
					t.Error("news source changed venue configuration")
				}
				return
			}
		}
	}
	t.Fatal("missing venue")
}

func TestJournalToolModes(t *testing.T) {
	for _, name := range []string{"analyze_journal", "list_desk_journal"} {
		e, ok := lookupAgentV2Tool(name)
		if !ok {
			t.Fatal(name)
		}
		raw, _ := json.Marshal(e.spec.Parameters)
		if !strings.Contains(string(raw), `"mode"`) {
			t.Errorf("%s has no environment selector", name)
		}
	}
}

func TestWorldIntelProjectionRetry(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	svc, err := s.worldIntelService()
	if err != nil {
		t.Fatal(err)
	}
	lookup := func() bool {
		list, err := s.feeds.ListDataPlugins()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list.Plugins {
			if p.ID == "finnhub" {
				return p.Enabled
			}
		}
		t.Fatal("missing news plugin")
		return false
	}
	initial := lookup()
	enabled := !initial
	in := worldintel.SourceInput{ID: "finnhub", Name: "Fixture feed", Kind: worldintel.KindRSS, Category: worldintel.CategoryMacro, Region: worldintel.RegionGlobal, Endpoint: "https://example.com/feed.xml", Enabled: &enabled}
	write := s.feeds.WritePrivate
	s.feeds.WritePrivate = func(string, any) error { return context.DeadlineExceeded }
	_, err = svc.SaveSource(t.Context(), in)
	s.feeds.WritePrivate = write
	if err == nil || lookup() != initial {
		t.Error("failed catalog projection was reported as complete")
	}
	if _, err := svc.SaveSource(t.Context(), in); err != nil || lookup() != enabled {
		t.Fatal("retry", err)
	}

	s.feeds.WritePrivate = func(string, any) error { return context.DeadlineExceeded }
	_, err = svc.DeleteSource(t.Context(), in.ID)
	s.feeds.WritePrivate = write
	if err == nil || lookup() != enabled {
		t.Error("lost pending removal")
	}
	if deleted, err := svc.DeleteSource(t.Context(), in.ID); err != nil || !deleted || lookup() {
		t.Error("delete retry", deleted, err)
	}
}

func TestE1IntelFiltersAndAdmission(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"GET", "events?minUrgency=NaN", "", 400},
		{"GET", "map?minUrgency=Inf", "", 400},
		{"GET", "events?minUrgency=1.1", "", 400},
		{"GET", "map?minUrgency=1", "", 200},
		{"GET", "events?since=-1", "", 400},
		{"GET", "predictions?limit=501", "", 400},
		{"GET", "stories?minImportance=101", "", 400},
		{"GET", "stories?minCredibility=0&hours=720", "", 200},
		{"GET", "directory?tier=5", "", 400},
		{"GET", "directory?offset=-1", "", 400},
		{"GET", "sources/missing/retry", "", 405},
		{"POST", "sources/a/b/toggle", "{}", 400},
		{"POST", "sources/missing/toggle", "{}", 404},
		{"POST", "sources/missing/retry", "", 404},
		{"POST", "sync", `{"sourceId":"missing"}`, 404},
		{"POST", "packs/missing/toggle", "{}", 404},
		{"POST", "packs/activate", `{"packIds":[]}`, 400},
		{"POST", "directory/toggle", `{"unknown":true}`, 400},
	} {
		resp := doV2JSONRequest(t, tc.method, ts.URL+"/api/v1/intel/"+tc.path, ts.URL, token, csrf, tc.body, "application/json")
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Errorf("%s %s got %d, want %d", tc.method, tc.path, resp.StatusCode, tc.status)
		}
	}
	for _, name := range []string{"get_world_intel", "get_prediction_markets"} {
		tool, ok := lookupAgentV2Tool(name)
		if !ok {
			t.Fatal(name)
		}
		for _, raw := range []string{`{}`, `{"limit":500}`} {
			if _, err := tool.execute(t.Context(), s, "", json.RawMessage(raw)); err != nil {
				t.Errorf("%s rejected %s: %v", name, raw, err)
			}
		}
		for _, raw := range []string{`{"limit":501}`, `{"limit":-1}`, `{"limit":0}`} {
			if _, err := tool.execute(t.Context(), s, "", json.RawMessage(raw)); err == nil {
				t.Errorf("%s accepted %s", name, raw)
			}
		}
	}
}
