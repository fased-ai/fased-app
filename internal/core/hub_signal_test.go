package core

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestHubSignalReview(t *testing.T) {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signed := func(id, kind, payload string) hub.PublishRequest {
		p := hub.Package{ID: id, Name: id, Version: "1.0.0", Kind: kind, Payload: payload}
		if err := hub.SignPackage(key, &p); err != nil {
			t.Fatal(err)
		}
		return hub.PublishRequest{ID: p.ID, Name: p.Name, Version: p.Version, Kind: p.Kind, Payload: p.Payload, AuthorPubKeyHex: p.AuthorPubKeyHex, SignatureHex: p.SignatureHex}
	}
	script := signed("preview-test-script", hub.KindFasedScript, `signal("long", close > 0);`)
	flow := signed("preview-test-flow", hub.KindTaskFlow, `{"name":"Preview","goalDomain":"trading","goalObjective":"Preview signal","scheduleKind":"interval","intervalSec":300,"execMode":"standalone","venue":"lighter","symbol":"BTC","workflowGraph":{"version":1,"nodes":[
 {"id":"a","label":"Clock","kind":"trigger","subtype":"interval","config":{"intervalSec":300}},
 {"id":"b","label":"Bars","kind":"data","subtype":"market_candle","config":{"venue":"lighter","symbol":"BTC","interval":"5m"}},
 {"id":"c","label":"Rule","kind":"condition","subtype":"fasedscript","config":{"scriptId":"preview-test-script"}},
 {"id":"d","label":"Order","kind":"action","subtype":"trade_order","config":{"venue":"lighter","orderType":"alo","maxNotionalUsd":100}},
 {"id":"e","label":"Audit","kind":"reflect","subtype":"reflect_4gate"}],
 "edges":[{"id":"1","source":"a","target":"b","condition":"always"},{"id":"2","source":"b","target":"c","condition":"on_success"},{"id":"3","source":"c","target":"d","condition":"on_signal"},{"id":"4","source":"d","target":"e","condition":"on_success"}]}}`)
	checkHubSignal(t, flow, script)
}

func checkHubSignal(t *testing.T, flow, script hub.PublishRequest) {
	ctx := t.Context()
	srv, err := StartAgentFixture(ctx, fixtureDir(t), "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(ctx)
	s := srv.Store
	token := claimFixture(t, s)
	catalog, err := s.hubService()
	if err != nil {
		t.Fatal(err)
	}
	install := func(req hub.PublishRequest) {
		p, err := catalog.Publish(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.deployment.Install(ctx, hub.InstallRequest{ID: p.ID, Version: p.Version, PayloadSHA256: p.PayloadSHA256}); err != nil {
			t.Fatal(err)
		}
	}
	install(flow)
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	list, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var draft tasks.Task
	for _, v := range list {
		if v.TemplateID == flow.ID {
			draft = v
		}
	}
	if draft.ID == "" {
		t.Fatal("missing draft")
	}
	post := func(action, policy string, want int) string {
		t.Helper()
		r := stage4Req(srv.HTTP.Handler.(*HTTPHandler), "POST", srv.URL, "/api/v1/tasks/"+draft.ID+"/"+action, `{"policyHash":"`+policy+`"}`, token, srv.URL, csrfToken(token))
		if r.Code != want {
			t.Fatalf("%s %d %s", action, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	const preview = "signal-preview"
	post(preview, draft.PolicyHash, 409)
	install(script)
	b := draft.ExecutionBinding
	iv := draft.WorkflowGraph.Nodes[1].Config["interval"].(string)
	md, err := s.marketDataService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = md.GetCandles(ctx, b.Venue, b.Symbol, iv, marketdata.TransformOptions{Style: marketdata.StyleStandard}, 201); err != nil {
		t.Fatal(err)
	}
	post(preview, "stale", 409)
	var result map[string]any
	body := post(preview, draft.PolicyHash, 200)
	if json.Unmarshal([]byte(body), &result) != nil || result["mode"] != "signal_preview" || result["scriptId"] != script.ID || result["reviewId"] != nil || result["signal"] == nil {
		t.Fatal("bad preview", body)
	}
	post("replay", draft.PolicyHash, 409)
	post("paper", draft.PolicyHash, 409)
	if runs, err := eng.Store().ListRuns(ctx, draft.ID, 10); err != nil || len(runs) != 0 {
		t.Fatal("preview created run", err)
	}
	trade, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	if snap, err := trade.GetSnapshot(ctx); err != nil || len(snap.Plans) != 0 {
		t.Fatal("preview created order", err)
	}
}
