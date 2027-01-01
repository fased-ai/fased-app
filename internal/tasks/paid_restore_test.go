package tasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/permissions"
)

// A fresh grant and a later draft must not make a partially priced webhook
// safe to replay. Exercise the restore gate on real snapshots, not hand-made
// receipt tables. No external provider or delivery is involved.
func TestPaidWebhookRestoreRegrant(t *testing.T) {
	ctx := t.Context()
	calls := 0
	cfg := Config{DataDir: t.TempDir(), AIGovernor: func(c context.Context, _ Task, _ []TaskPersona, _ []TaskSkill, _ RunOutput, _ RunInput) (RunOutput, error) {
		calls++
		if calls != 1 {
			return RunOutput{}, errors.New("unexpected replay")
		}
		settle, err := permissions.ReservePaidAttempt(c, 50)
		if err != nil || settle == nil {
			t.Fatal("first reservation", err)
		}
		if err = settle(20, true); err != nil {
			t.Fatal(err)
		}
		settle, err = permissions.ReservePaidAttempt(c, 70)
		if err != nil || settle == nil {
			t.Fatal("fallback reservation", err)
		}
		if err = settle(0, false); err == nil {
			t.Fatal("unknown fallback released")
		}
		return RunOutput{CostMicroUSD: 20}, permissions.ErrPaidAttemptUnresolved
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Paid alert", GoalDomain: GoalMonitoring, ExecMode: ExecAI, Status: StatusDraft, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "webhook.tradingview"}, Constraints: TaskConstraints{MaxSpendUSD: 0.0001}})
	if err != nil {
		t.Fatal(err)
	}
	old := grantReview(t, e, job)
	if _, err = e.Pause(ctx, job.ID, "re-review"); err != nil {
		t.Fatal(err)
	}
	fresh := grantReview(t, e, job)
	if fresh.PolicyHash == old.PolicyHash || fresh.Attachments.GrantID == old.Attachments.GrantID {
		t.Fatal("expected distinct grant")
	}

	snapshot := func() string {
		t.Helper()
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "tasks"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.db.ExecContext(ctx, "VACUUM INTO ?", filepath.Join(dir, "tasks", "tasks.sqlite")); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	stale := snapshot()
	const alert = `{"source":"tradingview","alertId":"paid-1"}`
	run, _, err := e.DispatchWebhook(ctx, job.ID, alert)
	if err == nil || run.Status != "uncertain" || run.CostMicroUSD != 90 || calls != 1 {
		t.Fatal("dispatch", run.Status, run.CostMicroUSD, calls, err)
	}
	check := func(dir, conflict string) {
		t.Helper()
		conn, err := e.store.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err = conn.ExecContext(ctx, "ATTACH DATABASE ? AS restored", filepath.Join(dir, "tasks", "tasks.sqlite")); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := conn.ExecContext(ctx, "DETACH DATABASE restored"); err != nil {
				t.Fatal(err)
			}
		}()
		err = CheckRestoreEvidence(ctx, conn)
		if conflict == "" && err != nil || conflict != "" && (err == nil || !strings.Contains(err.Error(), conflict)) {
			t.Fatal("expected restore conflict table", conflict, err)
		}
	}
	check(stale, "task_signal_dedupe")
	// Keep the genuine grant, claims and run identity, but drop just the
	// unresolved portion of the total in a separate rejected candidate.
	reduced := snapshot()
	if _, err = e.store.db.ExecContext(ctx, "ATTACH DATABASE ? AS reduced", filepath.Join(reduced, "tasks", "tasks.sqlite")); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, "UPDATE reduced.task_runs SET cost_microusd=20 WHERE id=?", run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, "DETACH DATABASE reduced"); err != nil {
		t.Fatal(err)
	}
	check(reduced, "task_runs")
	// Disarm only the staged copy. The destination still holds the original
	// policy and charge when the restore comparison runs.
	cfg.DataDir = snapshot()
	stage, err := NewStore(cfg.DataDir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	edited, err := stage.GetTask(ctx, job.ID)
	if err != nil || edited.Status != StatusPaused {
		t.Fatal(edited.Status, err)
	}
	edited.Status = StatusDraft
	edited.Constraints.MaxSpendUSD = 0
	edited, err = stage.UpdateTask(ctx, edited)
	if closeErr := stage.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || edited.Status != StatusDraft || edited.Attachments.GrantID != "" || edited.PolicyHash == fresh.PolicyHash {
		t.Fatal("disarm", err)
	}
	check(cfg.DataDir, "")
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}

	restored, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	review, _, err := restored.ReviewControl(ctx, Control{TaskID: job.ID, Action: "activate"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = restored.ActivateReviewed(ctx, review); !errors.Is(err, errSpendUnknown) {
		t.Fatal("new grant bypassed hold", err)
	}
	if _, err = restored.RunTaskNow(ctx, job.ID, RunInput{TriggerSource: "manual"}); !errors.Is(err, errSpendUnknown) {
		t.Fatal("draft bypassed hold", err)
	}
	if _, _, err = restored.DispatchWebhook(ctx, job.ID, alert); !errors.Is(err, ErrWebhookInactive) {
		t.Fatal("unexpected retry", err)
	}
	rows, err := restored.ListRuns(ctx, job.ID, 5)
	if err != nil || len(rows) != 1 || rows[0].ID != run.ID || rows[0].Status != "uncertain" || rows[0].CostMicroUSD != 90 || calls != 1 {
		t.Fatal("restored receipt", rows, calls, err)
	}
	var policy string
	if err = restored.store.db.QueryRowContext(ctx, "SELECT deployment_policy FROM task_runs WHERE id=?", run.ID).Scan(&policy); err != nil || policy != fresh.PolicyHash {
		t.Fatal("lost grant attribution", err)
	}
	if total, err := restored.store.CumulativeCostMicroUSD(ctx, job.ID); err != nil || total != 90 {
		t.Fatal("restored balance", total, err)
	}
}
