package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestSprint4ASQLiteDiscoveryAndAllowedPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mdDir := filepath.Join(dir, "marketdata")
	if err := os.MkdirAll(mdDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"candles_2026_12.sqlite",
		"recorder_2026_12_02.sqlite",
		"ignored_other.sqlite",
		"candles_bad.sqlite",
	} {
		if err := os.WriteFile(filepath.Join(mdDir, name), []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := DiscoverOptionalStateSQLitePaths(dir)
	for _, want := range []string{
		"solana-tokens.sqlite",
		"marketdata/meta.sqlite",
		"marketdata/candles_2026_12.sqlite",
		"marketdata/recorder_2026_12_02.sqlite",
	} {
		if !slices.Contains(got, want) {
			t.Fatalf("DiscoverOptionalStateSQLitePaths missing %q: %v", want, got)
		}
	}
	if slices.Contains(got, "marketdata/ignored_other.sqlite") || slices.Contains(got, "marketdata/candles_bad.sqlite") {
		t.Fatalf("unexpected non-partition sqlite discovered: %v", got)
	}
	if !IsAllowedOptionalStateSQLitePath("solana-tokens.sqlite") ||
		!IsAllowedOptionalStateSQLitePath("marketdata/candles_2026_12.sqlite") ||
		!IsAllowedOptionalStateSQLitePath("marketdata/recorder_2026_12_02.sqlite") {
		t.Fatal("expected valid optional/partition paths to be allowed")
	}
	for _, bad := range []string{
		"marketdata/../core.sqlite",
		"marketdata/candles_2026_12_99.sqlite",
		"signer-vault/custody.sqlite",
	} {
		if IsAllowedOptionalStateSQLitePath(bad) {
			t.Fatalf("expected disallowed path %q to be rejected", bad)
		}
	}
}

func TestSprint4ALocalClaimCodeRequiresPrivateIPC(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve() }()
	t.Cleanup(func() {
		_ = srv.Close(context.Background())
		<-serveDone
	})

	// Plain loopback HTTP without privateIPCKey must be rejected with 403.
	h := srv.HTTP.Handler.(*HTTPHandler)
	req := httptest.NewRequest(http.MethodPost, srv.URL+"/api/v1/auth/claim-code", nil)
	req.Header.Set("Origin", srv.URL)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-IPC claim-code request, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Private IPC client succeeds while unclaimed.
	cli, err := NewClient(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	code, err := cli.IssueClaimCode(t.Context())
	if err != nil || len(code.Code) != 43 {
		t.Fatalf("expected valid 43-char claim code over IPC, got %+v err=%v", code, err)
	}
}

func TestSprint4AGoalTradingBacktestReportsZeroRealizedPnL(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	ql, err := srv.Store.quantLabService()
	if err != nil {
		t.Fatal(err)
	}
	rec, err := ql.SaveScript(t.Context(), quantlab.ScriptInput{
		ID:     "sprint4-bt-script",
		Name:   "Sprint4 Backtest Script",
		Source: "const f = ema(close, 5);\nsignal(\"long\", close > f);\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := srv.Store.runTaskTradingCore(t.Context(), tasks.Task{
		ID:         "tsk_bt_1",
		GoalDomain: tasks.GoalTrading,
		Attachments: tasks.TaskAttachments{
			ScriptID: rec.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if out.ActionTaken != "fasedscript_eval" {
		t.Fatalf("expected fasedscript_eval, got %+v", out)
	}
	if out.PnLMicroUSD != 0 {
		t.Fatalf("historical backtest must never write simulated return into realized PnLMicroUSD, got %d", out.PnLMicroUSD)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(out.ResultJSON), &payload); err != nil {
		t.Fatal(err)
	}
	if sim, _ := payload["simulated"].(bool); !sim {
		t.Fatalf("expected simulated=true in ResultJSON, got %s", out.ResultJSON)
	}
}
