package quantlab

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestValidationTrialRecovery(t *testing.T) {
	ctx := t.Context()
	bars := syntheticCandles(160)
	cfg := Config{
		DataDir: t.TempDir(), FixtureMode: true,
		Now:          func() time.Time { return time.Unix(bars[len(bars)-1].Time+3600, 0) },
		MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) { return bars, nil },
	}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	t.Cleanup(func() { s.Close() })
	req := ValidateRequest{ScriptID: "failed-grid", Source: `const n = input("n", 5, 3, 7, 2);
const f = ema(close,n);
const p = ema(close,15);
strategy({short:crossover(f,p), exitShort:crossunder(f,p)});`,
		Config: BacktestConfig{Interval: "1h", Limit: 160, Seed: 37, Params: map[string]float64{"n": 5}, HoldoutPct: 0.25, Permutations: 50, WFPermutations: 25}}
	rec, err := s.RunValidation(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	g1, g3 := rec.Report.Gate1, rec.Report.Gate3
	t.Logf("grade=%s passing=%d/%d folds=%d holdout=%d bars/%d trades return=%g", rec.Report.Grade, g1.PassingCells, g1.TestedCells, len(g3.Folds), g3.HoldoutBars, g3.HoldoutTrades, g3.HoldoutReturnPct)
	if rec.Report.PromotionReady || g1.TestedCells <= g1.PassingCells || g3.HoldoutBars != 40 || len(g3.Folds) != 3 || g3.HoldoutTrades == 0 {
		t.Fatal("fixture must exercise failed cells and held-out trades")
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.store.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER ignore_run BEFORE INSERT ON validation_runs BEGIN SELECT RAISE(IGNORE); END")
	if ignored, err := s.RunValidation(ctx, req); err == nil || ignored.ID != "" {
		t.Error("ignored trial reported saved")
	}
	exec("DROP TRIGGER ignore_run")
	zeroReq := req
	zeroReq.Source = `strategy({long:close < 0,exitLong:close > 0});`
	zeroReq.Config.Params = nil
	zero, err := s.RunValidation(ctx, zeroReq)
	if err != nil {
		t.Fatal(err)
	}
	damages := map[string]string{
		"bad-config":   "config_json='{'",
		"bad-report":   "report_json='{'",
		"lost-config":  "config_json='{}'",
		"lost-report":  "report_json='null'",
		"lost-holdout": "report_json=json_remove(report_json,'$.gate3.holdoutBars')",
		"lost-trades":  "report_json=json_remove(report_json,'$.gate3.holdoutTrades')",
		"null-return":  "report_json=json_set(report_json,'$.gate3.holdoutReturnPct',null)",
		"lost-sharpe":  "report_json=json_remove(report_json,'$.gate3.holdoutSharpe')",
		"lost-cells":   "report_json=json_remove(report_json,'$.gate1.cells')",
	}
	for id, update := range damages {
		damaged := rec
		damaged.ID = id
		if _, err := s.store.insertRun(ctx, damaged); err != nil {
			t.Fatal(err)
		}
		exec("UPDATE validation_runs SET "+update+" WHERE id=?", id)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.MarketReader = nil
	s = open()
	got, found, err := s.GetRun(ctx, rec.ID)
	wantJSON, _ := json.Marshal(rec)
	gotJSON, _ := json.Marshal(got)
	if err != nil || !found || !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("reopened trial changed, found=%v err=%v", found, err)
	}
	noTrades, found, err := s.GetRun(ctx, zero.ID)
	if err != nil || !found || noTrades.Report.Gate3.HoldoutTrades != 0 || noTrades.Report.Gate3.HoldoutReturnPct != 0 {
		t.Fatalf("valid zero-trade holdout lost: %v", err)
	}
	for id := range damages {
		if broken, found, err := s.GetRun(ctx, id); err == nil || found || broken.ID != "" {
			t.Errorf("%s returned as recovered evidence", id)
		}
	}

	// Same-second records sort by insertion, not a random run ID suffix.
	exec(`WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<?)
 INSERT INTO validation_runs
 SELECT 'z-'||i,script_id,script_name,venue,symbol,interval,grade,gates_passed,promotion_ready,total_return_pct,sharpe,duration_ms,config_json,report_json,created_at
 FROM validation_runs,seq WHERE id=?`, maxRunsRetained, rec.ID)
	rec.ID = "a-newest"
	if _, err := s.store.insertRun(ctx, rec); err != nil {
		t.Fatal(err)
	}
	recent, err := s.ListRuns(ctx, 1)
	if err != nil || len(recent) != 1 || recent[0].ID != rec.ID {
		t.Errorf("newest trial missing at retention limit: %v %v", recent, err)
	}
	if _, ok, err := s.GetRun(ctx, rec.ID); !ok || err != nil {
		t.Errorf("acknowledged trial missing: %v", err)
	}

	rec.ID = "older-clock"
	rec.CreatedAt--
	if _, err := s.store.insertRun(ctx, rec); err == nil {
		t.Fatal("immediately pruned trial acknowledged")
	}
	var count int
	if err := s.store.db.QueryRowContext(ctx, "SELECT count(*) FROM validation_runs").Scan(&count); err != nil || count != maxRunsRetained {
		t.Fatalf("retained %d rows: %v", count, err)
	}
}
