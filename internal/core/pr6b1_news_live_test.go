package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func TestPR6B1OutcomesEndpointBYOKAndReflectCheckpoint(t *testing.T) {
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	srv.Store.providerFixture = true
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)

	// 1. Verify worldIntelBYOKCredentials resolves sealed keys from data plugins.
	apiKey := "test-finnhub-key-6b1"
	if _, err := srv.Store.feeds.UpdateDataPlugin(t.Context(), "finnhub", dataplugins.DataPluginPatch{
		APIKey: &apiKey,
	}); err != nil {
		t.Fatalf("UpdateDataPlugin finnhub: %v", err)
	}
	gotKey, _, ok := srv.Store.feeds.WorldIntelBYOKCredentials("finnhub")
	if !ok || gotKey != apiKey {
		t.Fatalf("expected worldIntelBYOKCredentials(finnhub)=%q, got %q ok=%v", apiKey, gotKey, ok)
	}

	// 2. Verify evalNewsReflectNode schedules a real delayed outcome checkpoint visible via GET /api/v1/intel/outcomes.
	wi, err := srv.Store.worldIntelService()
	if err != nil {
		t.Fatalf("worldIntelService: %v", err)
	}
	gc := map[string]any{
		"storyId":   "st-reflect-6b1",
		"sourceId":  "sec-8k-filings",
		"symbol":    "BTC",
		"venue":     "hyperliquid",
		"lastPrice": 98500.0,
		"sentiment": "bullish",
		"yesProb":   0.65,
	}
	msg := srv.Store.workflows().ReflectNews(t.Context(), nil, tasks.Task{
		ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", Symbol: "BTC"},
	}, gc)
	if msg == "" {
		t.Fatal("expected non-empty reflect summary")
	}
	evalMap, _ := gc["newsOutcomeEval"].(map[string]any)
	if scheduled, _ := evalMap["delayedCheckpointScheduled"].(bool); !scheduled {
		t.Fatalf("expected delayedCheckpointScheduled=true in graphContext, got %+v", evalMap)
	}

	outResp := stage4Req(h, "GET", srv.URL, "/api/v1/intel/outcomes?limit=10", "", token, "", "")
	if outResp.Code != 200 {
		t.Fatalf("GET /api/v1/intel/outcomes failed (%d): %s", outResp.Code, outResp.Body.String())
	}
	var outBody struct {
		Outcomes []worldintel.OutcomeCheckpoint `json:"outcomes"`
		Count    int                            `json:"count"`
	}
	if err := json.Unmarshal(outResp.Body.Bytes(), &outBody); err != nil {
		t.Fatalf("decode outcomes: %v", err)
	}
	if outBody.Count < 1 || outBody.Outcomes[0].StoryID != "st-reflect-6b1" || outBody.Outcomes[0].EntryPrice != 98500 {
		t.Fatalf("unexpected outcomes payload: %+v", outBody)
	}

	// 3. Verify Stage-2 AutoTriage setting round-trips over PUT/GET /api/v1/intel/triage-config.
	putResp := stage4Req(h, "PUT", srv.URL, "/api/v1/intel/triage-config",
		`{"enabled":true,"autoTriage":true,"maxAutoTriagePerHour":45,"localEnabled":true,"localEndpoint":"http://127.0.0.1:11434/v1","localModel":"qwen2.5:14b","escalateToCloud":false,"escalateThreshold":80,"stage1MinImportance":55,"stage1MinCredibility":45}`,
		token, srv.URL, csrfToken(token))
	if putResp.Code != 200 {
		t.Fatalf("PUT /api/v1/intel/triage-config failed (%d): %s", putResp.Code, putResp.Body.String())
	}
	cfg := wi.GetStage2Config()
	if !cfg.Enabled || !cfg.AutoTriage || cfg.MaxAutoTriagePerHour != 45 {
		t.Fatalf("expected persisted AutoTriage=true max=45, got %+v", cfg)
	}

	// 4. Verify notifyWorldIntelConfigChanged is non-blocking even under repeated bursts.
	for i := 0; i < 10; i++ {
		srv.Store.notifyWorldIntelConfigChanged()
	}
	select {
	case <-srv.Store.worldIntelReloadChannel():
	case <-time.After(time.Second):
		t.Fatal("expected reload signal on worldIntelReloadChannel")
	}
}
