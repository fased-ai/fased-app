package core

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func TestUnifiedAIPipelineClassifyAndNewsDefaultProvider(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	ctx := t.Context()

	// 1. With zero #data/ai providers connected, ClassifyWithAI cleanly falls back to $0 deterministic scorer.
	fb, err := s.ClassifyWithAI(ctx, decision.EvaluateRequest{
		State: "Critical bridge exploit drain reported on Solana.",
		Questions: map[string]decision.QuestionSpec{
			"urgent": {Type: decision.TypeNoul, Instructions: "Rate market urgency 0..1."},
			"bias":   {Type: decision.TypeChoice, Choices: []string{"bullish", "bearish", "neutral"}},
		},
	})
	if err != nil {
		t.Fatalf("ClassifyWithAI fallback: %v", err)
	}
	if !fb.Fallback || fb.Provider != "deterministic-fallback" || fb.Answers["bias"].Choice != "bearish" {
		t.Fatalf("unexpected fallback result: %+v", fb)
	}

	// 2. Connect an OpenAI provider in #data/ai via offline test helper + mocked Responses SSE transport.
	_ = saveTestConnection(t, s)
	s.agentV2TransportOverride = coreRTFunc(func(r *http.Request) (*http.Response, error) {
		bodyBytes, _ := io.ReadAll(r.Body)
		bodyStr := string(bodyBytes)
		var outText string
		switch {
		case strings.Contains(bodyStr, "News Sentinel"):
			outText = `{"materiality":88,"surprise":76,"horizon":"1h","thesis":"ETF inflow catalyst drives BTC momentum.","invalidation":"Reversal below breakout.","action":"trade","assetImpacts":[{"symbol":"BTC","direction":0.8,"conviction":0.85,"pricedInProb":0.25}]}`
		default:
			outText = `{"answers":{"urgent":{"type":"noul","noul":0.94,"confidence":0.91},"bias":{"type":"choice","choice":"bullish","confidence":0.89}}}`
		}
		payload, _ := json.Marshal(map[string]any{
			"type": "response.completed",
			"response": map[string]any{
				"id": "resp-unified-1",
				"output": []map[string]any{
					{
						"type": "message",
						"role": "assistant",
						"content": []map[string]any{
							{"type": "output_text", "text": outText},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":  120,
					"output_tokens": 42,
				},
			},
		})
		sse := "event: response.completed\ndata: " + string(payload) + "\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(bytes.NewBufferString(sse)),
		}, nil
	})

	// 3. ClassifyWithAI now routes through the user's connected #data/ai provider (zero Jev!).
	live, err := s.ClassifyWithAI(ctx, decision.EvaluateRequest{
		State: "BTC breaks out on $1.2B spot ETF inflow.",
		Questions: map[string]decision.QuestionSpec{
			"urgent": {Type: decision.TypeNoul, Instructions: "Rate market urgency 0..1."},
			"bias":   {Type: decision.TypeChoice, Choices: []string{"bullish", "bearish", "neutral"}},
		},
	})
	if err != nil {
		t.Fatalf("ClassifyWithAI live: %v", err)
	}
	if live.Fallback || live.Provider != "openai" || live.Answers["bias"].Choice != "bullish" || live.Answers["urgent"].Noul == nil || *live.Answers["urgent"].Noul != 0.94 {
		t.Fatalf("expected live openai classification, got %+v", live)
	}

	// 4. Legacy trigger action "jev_triage" normalizes transparently to canonical "ai_triage".
	autoSvc, err := s.automationService()
	if err != nil {
		t.Fatalf("automationService: %v", err)
	}
	savedTrig, err := autoSvc.SaveTrigger(ctx, automation.TriggerInput{
		ID:              "legacy-triage-rule",
		Name:            "Legacy Rule",
		Kind:            automation.KindNews,
		CooldownSeconds: 60,
		Condition:       automation.TriggerCondition{Category: worldintel.CategoryCrypto, MinUrgency: 0.4},
		Action:          automation.TriggerAction{Type: automation.ActionJevTriage, Severity: automation.SeverityWarn},
	})
	if err != nil {
		t.Fatalf("SaveTrigger legacy jev_triage: %v", err)
	}
	if savedTrig.Action.Type != automation.ActionAITriage {
		t.Fatalf("expected legacy jev_triage normalized to %q, got %q", automation.ActionAITriage, savedTrig.Action.Type)
	}

	// 5. News Stage-2 default config has zero bogus Ollama loopback defaults and works with workspace default #data/ai provider.
	wiSvc, err := s.worldIntelService()
	if err != nil {
		t.Fatalf("worldIntelService: %v", err)
	}
	defCfg := wiSvc.GetStage2Config()
	if defCfg.LocalEnabled || defCfg.LocalEndpoint != "" || defCfg.LocalModel != "" {
		t.Fatalf("expected zero bogus Ollama defaults in Stage2Config, got %+v", defCfg)
	}
}
