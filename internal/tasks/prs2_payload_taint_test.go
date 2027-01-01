package tasks

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPRS2EvalPayloadMapTerminatesOnSelfReferentialTemplate(t *testing.T) {
	t.Parallel()
	// Regression: recursive self-substitution {{x}} -> {{x}}{{x}} previously looped indefinitely / OOM'd.
	parentBytes, _ := json.Marshal(map[string]any{
		"x":   "{{x}}{{x}}",
		"a":   "{{b}}",
		"b":   "{{a}}",
		"y":   strings.Repeat("Z", 5000),
		"sym": "BTC",
	})
	specBytes, _ := json.Marshal(map[string]string{
		"self":  "{{x}}",
		"cycle": "{{a}}",
		"big":   "{{y}}{{y}}",
		"ok":    "symbol={{sym}}",
	})
	start := time.Now()
	outJSON := EvalPayloadMap(string(specBytes), string(parentBytes))
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("EvalPayloadMap took too long (%v) on recursive template", elapsed)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(outJSON), &out); err != nil {
		t.Fatalf("EvalPayloadMap output invalid JSON: %v (%s)", err, outJSON)
	}
	if s, ok := out["self"].(string); !ok || s != "{{x}}{{x}}" {
		t.Fatalf("expected single-pass substitution without recursion, got %#v", out["self"])
	}
	if s, ok := out["big"].(string); !ok || len(s) > maxPayloadMapBytes {
		t.Fatalf("expected output capped at %d bytes, got len=%d", maxPayloadMapBytes, len(s))
	}
	if out["ok"] != "symbol=BTC" {
		t.Fatalf("expected normal substitution to work, got %#v", out["ok"])
	}
}

func TestPRS2InstantiateTemplatePropagatesTaintAndForcesManual(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(1796000000, 0) },
	})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	defer eng.Close()

	libs, err := eng.Store().ListLibraries(t.Context())
	if err != nil || len(libs.Templates) == 0 {
		t.Fatalf("expected seeded templates, got %d err=%v", len(libs.Templates), err)
	}
	created, err := eng.InstantiateTemplate(t.Context(), libs.Templates[0].ID, Task{
		Name:           "Tainted Template Instance",
		ApprovalPolicy: ApprovalAuto,
		Tainted:        true,
	})
	if err != nil {
		t.Fatalf("InstantiateTemplate failed: %v", err)
	}
	if !created.Tainted {
		t.Fatal("expected InstantiateTemplate to propagate overrides.Tainted=true")
	}
	if created.ApprovalPolicy != ApprovalManual {
		t.Fatalf("expected tainted template instance forced to ApprovalManual, got %q", created.ApprovalPolicy)
	}
	if !created.NeedsOwnerStepUpToActivate() {
		t.Fatal("expected tainted template instance to require owner step-up to activate")
	}
}

func TestLinkedTaskPayloadFanout(t *testing.T) {
	raw := `{"signal":{"symbol":"SOL","size":2},"unused":[` + strings.Repeat("123,", 128) + `0]}`
	parent := parentPayload{raw: raw}
	for _, spec := range []string{"", "{}", "invalid"} {
		if parent.project(spec) != raw || parent.decoded {
			t.Fatal("pass-through should not parse or alter the parent")
		}
	}
	specs := []string{`{"size":"$.signal.size"}`, `{"note":"Asset {{signal.symbol}}"}`, `{"absent":"$.missing"}`}
	for i, want := range []string{`{"size":2}`, `{"note":"Asset SOL"}`, `{"absent":null}`} {
		if got := parent.project(specs[i]); got != want {
			t.Fatalf("projection %d got %q want %q", i, got, want)
		}
	}
	separate := testing.AllocsPerRun(10, func() {
		for _, spec := range specs {
			EvalPayloadMap(spec, raw)
		}
	})
	shared := testing.AllocsPerRun(10, func() {
		payload := parentPayload{raw: raw}
		for _, spec := range specs {
			payload.project(spec)
		}
	})
	t.Logf("allocations per three projections: separate %.0f shared %.0f", separate, shared)
	if shared >= separate {
		t.Fatal("reparsed parent for each child")
	}
}
