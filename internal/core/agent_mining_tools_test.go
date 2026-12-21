package core

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
)

func TestWENMiningAgentToolsReadAndPreview(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	s := srv.Store
	ctx := context.Background()

	expectedTools := []string{
		"wen_mining_status",
		"wen_mining_round",
		"wen_mining_oracle_status",
		"wen_mining_portfolio",
		"wen_mining_preview",
		"wen_mining_simulate",
	}
	for _, name := range expectedTools {
		ent, ok := lookupAgentV2Tool(name)
		if !ok {
			t.Fatalf("missing agent v2 tool %q", name)
		}
		if ent.spec.Tier != agents.ToolTierRead {
			t.Fatalf("expected tool %q to be read tier, got %s", name, ent.spec.Tier)
		}
	}

	callTool := func(name string, payload any) map[string]any {
		raw, _ := json.Marshal(payload)
		ent, _ := lookupAgentV2Tool(name)
		res, err := ent.execute(ctx, s, "", raw)
		if err != nil {
			t.Fatalf("%s failed: %v", name, err)
		}
		b, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("%s marshal failed: %v", name, err)
		}
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s unmarshal failed: %v", name, err)
		}
		return out
	}

	st := callTool("wen_mining_status", map[string]any{"cluster": "devnet"})
	if st["status"] == nil || st["lifecycle"] == nil {
		t.Fatalf("unexpected wen_mining_status output: %+v", st)
	}
	rnd := callTool("wen_mining_round", map[string]any{"cluster": "devnet"})
	if rnd["cluster"] == nil {
		t.Fatalf("unexpected wen_mining_round output: %+v", rnd)
	}
	orc := callTool("wen_mining_oracle_status", map[string]any{"cluster": "devnet"})
	if orc["total"] == nil {
		t.Fatalf("unexpected wen_mining_oracle_status output: %+v", orc)
	}
	pf := callTool("wen_mining_portfolio", map[string]any{"cluster": "devnet"})
	if pf["portfolio"] == nil {
		t.Fatalf("unexpected wen_mining_portfolio output: %+v", pf)
	}
	prev := callTool("wen_mining_preview", map[string]any{"cluster": "devnet", "amountSol": 0.25, "presetId": "center"})
	if prev["amountSol"] != 0.25 {
		t.Fatalf("unexpected wen_mining_preview output: %+v", prev)
	}
	sim := callTool("wen_mining_simulate", map[string]any{"presetId": "tails", "perRoundSol": 0.1, "limit": 12})
	if sim["rounds"] == nil {
		t.Fatalf("unexpected wen_mining_simulate output: %+v", sim)
	}
}
