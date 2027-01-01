package core

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestTradingViewAdmissionRetry(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	s.providerFixture = true
	const secret = "synthetic-retry-secret"
	const path = "/api/v1/webhooks/tradingview"
	const host = "http://127.0.0.1:7331"
	const body = `{"alertId":"retry-1","symbol":"BTCUSD","action":"buy","secret":"` + secret + `"}`
	h, err := NewHTTPHandler(s, host, "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SaveInboundWebhookConfig(ctx, automation.InboundWebhookInput{Enabled: true, Secret: secret}); err != nil {
		t.Fatal(err)
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	add := func(id string) {
		t.Helper()
		if _, err := eng.CreateTask(ctx, tasks.Task{ID: id, Name: id, Status: tasks.StatusActive, GoalDomain: tasks.GoalMonitoring, ExecMode: tasks.ExecStandalone, ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "webhook.tradingview"}}); err != nil {
			t.Fatal(err)
		}
	}
	send := func(raw string) int {
		t.Helper()
		r := stage4Req(h, http.MethodPost, host, path, raw, "", "", "")
		if strings.Contains(r.Body.String(), secret) || strings.Contains(r.Body.String(), "private fault") {
			t.Fatal("leaked private details")
		}
		return r.Code
	}
	add("ready")
	add("failed")
	db := sqliteutil.LookupRegisteredDB(filepath.Join(s.dir, "tasks", "tasks.sqlite"))
	if db == nil {
		t.Fatal("missing task database")
	}
	if _, err = db.Exec(`CREATE TRIGGER fail_one BEFORE INSERT ON task_runs WHEN NEW.task_id='failed' BEGIN SELECT RAISE(ABORT,'private fault'); END`); err != nil {
		t.Fatal(err)
	}
	if code := send(body); code != http.StatusServiceUnavailable {
		t.Fatal("acknowledged partial admission", code)
	}
	if cfg, err := svc.GetInboundWebhookConfig(ctx); err != nil || cfg.ReceivedCount != 0 {
		t.Fatal("counted failed admission", cfg.ReceivedCount, err)
	}
	if _, err = db.Exec("DROP TRIGGER fail_one"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	s.providerFixture = true
	h, err = NewHTTPHandler(s, host, "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatal(err)
	}
	eng, err = s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	add("new")
	for _, changed := range []string{strings.Replace(body, "buy", "sell", 1), strings.Replace(body, "{", `{"taskId":"failed",`, 1)} {
		if code := send(changed); code != 409 {
			t.Error("changed replay", code)
		}
	}
	if code := send(body); code != 200 {
		t.Error("immediate retry blocked", code)
	}
	if code := send(body); code != 409 {
		t.Error("duplicate", code)
	}
	for id, want := range map[string]int{"ready": 1, "failed": 1, "new": 0} {
		rows, err := eng.ListRuns(ctx, id, 3)
		if err != nil || len(rows) != want {
			t.Errorf("task %s receipts %d want %d: %v", id, len(rows), want, err)
		}
	}
	svc, err = s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	stats, err := svc.GetInboundWebhookConfig(ctx)
	if err != nil || stats.ReceivedCount != 1 {
		t.Error("incorrect confirmation count", stats.ReceivedCount, err)
	}
}

func TestTradingViewConfirmationFailure(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	const secret = "local-fixture-only"
	const host = "http://127.0.0.1:7331"
	h, err := NewHTTPHandler(s, host, "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SaveInboundWebhookConfig(ctx, automation.InboundWebhookInput{Enabled: true, Secret: secret}); err != nil {
		t.Fatal(err)
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	db := sqliteutil.LookupRegisteredDB(filepath.Join(s.dir, "automation", "automation.sqlite"))
	if db == nil {
		t.Fatal("missing automation database")
	}
	for _, tc := range []struct{ name, sql string }{
		{"ignored", "BEFORE INSERT ON inbound_alerts BEGIN SELECT RAISE(IGNORE); END"},
		{"aborted", "BEFORE INSERT ON inbound_alerts BEGIN SELECT RAISE(ABORT,'private fault'); END"},
		{"deleted", "AFTER INSERT ON inbound_alerts BEGIN DELETE FROM inbound_alerts WHERE id=NEW.id; END"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job, err := eng.CreateTask(ctx, tasks.Task{Name: tc.name, Status: tasks.StatusActive, GoalDomain: tasks.GoalMonitoring, ExecMode: tasks.ExecStandalone, ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "webhook.tradingview"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("CREATE TRIGGER fault " + tc.sql); err != nil {
				t.Fatal(err)
			}
			send := func() int {
				body := `{"taskId":"` + job.ID + `","alertId":"` + tc.name + `","symbol":"BTCUSD","action":"buy","secret":"` + secret + `"}`
				r := stage4Req(h, http.MethodPost, host, "/api/v1/webhooks/tradingview", body, "", "", "")
				if strings.Contains(r.Body.String(), "private fault") {
					t.Fatal("leaked confirmation fault")
				}
				return r.Code
			}
			if code := send(); code != 500 {
				t.Errorf("unconfirmed admission returned %d", code)
			}
			if _, err = db.Exec("DROP TRIGGER fault"); err != nil {
				t.Fatal(err)
			}
			if code := send(); code != 409 {
				t.Errorf("retry returned %d", code)
			}
			if rows, err := eng.ListRuns(ctx, job.ID, 2); err != nil || len(rows) != 1 {
				t.Fatal("replayed", len(rows), err)
			}
		})
	}
}
