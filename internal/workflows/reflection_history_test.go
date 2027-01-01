package workflows

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestReflectionHistorySample(t *testing.T) {
	ctx := t.Context()
	e, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rt := Runtime{Tasks: func() (*tasks.Engine, error) { return e, nil }}
	job, err := e.CreateTask(ctx, tasks.Task{Name: "History", GoalDomain: tasks.GoalMonitoring, Status: tasks.StatusDraft, ExecMode: tasks.ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	for range 14 {
		if _, err = e.Store().AddLesson(ctx, tasks.TaskLesson{TaskID: job.ID, Lesson: "synthetic"}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 31 {
		run := tasks.TaskRun{TaskID: job.ID, Status: "completed", StartedAt: int64(100 + i), FinishedAt: int64(101 + i), ResultJSON: `{"payload":"` + strings.Repeat("x", 8192) + `"}`}
		switch i {
		case 0:
			run.Status = "failed"
		case 1:
			run.PnLMicroUSD = -17
		case 2:
			run.PnLMicroUSD = 20
		case 3:
			run.SlippageBps = 6
		}
		if _, err = e.Store().RecordRun(ctx, run, 0); err != nil {
			t.Fatal(err)
		}
	}
	full := testing.AllocsPerRun(3, func() {
		if _, err := e.GetTask(ctx, job.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.ListRuns(ctx, job.ID, 30); err != nil {
			t.Fatal(err)
		}
		if _, err := e.ListLessons(ctx, job.ID, 10); err != nil {
			t.Fatal(err)
		}
	})
	narrow := testing.AllocsPerRun(3, func() {
		if _, err := e.ReadReflectionSample(ctx, job.ID); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("allocations per reflection read: full %.0f sample %.0f", full, narrow)
	if narrow >= full {
		t.Error("reflection did not reduce history allocations")
	}
	result, err := rt.Reflect(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := result.Reflection
	if r.RunsEvaluated != 30 || r.NetPnLMicroUSD != 3 || r.AvgSlippageBps != 6 || r.WinRatePct != 50 || !strings.Contains(r.Recommendation, "14 lessons retained") {
		t.Fatal("incorrect sample", r)
	}
	if result.Revision == nil || result.Revision.Status != "proposed" || result.Revision.Summary != r.Recommendation {
		t.Fatal("proposal diverged from report")
	}
}

func TestReflectionLessonWriteFailure(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	e, err := tasks.NewEngine(tasks.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rt := Runtime{Tasks: func() (*tasks.Engine, error) { return e, nil }}
	job, err := e.CreateTask(ctx, tasks.Task{Name: "Writer", GoalDomain: tasks.GoalMonitoring, Status: tasks.StatusDraft, ExecMode: tasks.ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().RecordRun(ctx, tasks.TaskRun{TaskID: job.ID, Status: "failed", SlippageBps: 40}, 0); err != nil {
		t.Fatal(err)
	}
	db := sqliteutil.LookupRegisteredDB(filepath.Join(dir, "tasks", "tasks.sqlite"))
	if db == nil {
		t.Fatal("fixture database unavailable")
	}
	if _, err = db.ExecContext(ctx, `CREATE TRIGGER reject_slip BEFORE INSERT ON task_lessons WHEN NEW.category='slippage' BEGIN SELECT RAISE(ABORT,'fixture failure'); END`); err != nil {
		t.Fatal(err)
	}
	if result, err := rt.Reflect(ctx, job.ID); err == nil || result.Revision != nil {
		t.Error("reported success after lesson failure")
	}
	if got, err := e.ListLessons(ctx, job.ID, 10); err != nil || len(got) != 0 {
		t.Error("partial lesson batch", len(got), err)
	}
	if revs, err := e.ListRevisions(ctx, job.ID, 10); err != nil || len(revs) != 0 {
		t.Error("proposal without supporting lessons", err)
	}
	if _, err = db.ExecContext(ctx, "DROP TRIGGER reject_slip"); err != nil {
		t.Fatal(err)
	}
	if result, err := rt.Reflect(ctx, job.ID); err != nil || len(result.Lessons) != 2 || result.Revision == nil {
		t.Fatal("retry failed", err)
	}
	if got, err := e.ListLessons(ctx, job.ID, 10); err != nil || len(got) != 2 {
		t.Error("unexpected retry count", len(got), err)
	}
}

func TestReflectionProposalRecovery(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	now := time.Unix(1900000000, 0)
	cfg := tasks.Config{DataDir: dir, Now: func() time.Time { return now }}
	e, err := tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rt := Runtime{Tasks: func() (*tasks.Engine, error) { return e, nil }}
	job, err := e.CreateTask(ctx, tasks.Task{Name: "Proposal", GoalDomain: tasks.GoalMonitoring, Status: tasks.StatusDraft, ExecMode: tasks.ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().RecordRun(ctx, tasks.TaskRun{TaskID: job.ID, Status: "failed", SlippageBps: 40}, 0); err != nil {
		t.Fatal(err)
	}
	prior := make([]tasks.TaskLesson, 50)
	for i := range prior {
		prior[i] = tasks.TaskLesson{TaskID: job.ID, Lesson: "prior"}
	}
	if _, err = e.Store().AddLessons(ctx, job.ID, prior); err != nil {
		t.Fatal(err)
	}
	prior, err = e.ListLessons(ctx, job.ID, 50)
	if err != nil {
		t.Fatal(err)
	}
	db := sqliteutil.LookupRegisteredDB(filepath.Join(dir, "tasks", "tasks.sqlite"))
	if db == nil {
		t.Fatal("fixture database unavailable")
	}
	checkFailure := func(t *testing.T) {
		t.Helper()
		if result, err := rt.Reflect(ctx, job.ID); err == nil || result.Revision != nil {
			t.Error("failed proposal reported success")
		}
		if got, err := e.ListLessons(ctx, job.ID, 50); err != nil || !reflect.DeepEqual(got, prior) {
			t.Error("lesson history changed", err)
		}
		if got, err := e.ListRevisions(ctx, job.ID, 10); err != nil || len(got) != 0 {
			t.Error("orphan proposal", len(got), err)
		}
		if got, err := e.Store().ListReflections(ctx, job.ID, 10); err != nil || len(got) != 0 {
			t.Error("orphan report", len(got), err)
		}
	}
	for _, fault := range []struct{ name, table, action string }{
		{"ignored proposal", "task_revisions", "IGNORE"},
		{"ignored report", "task_reflections", "IGNORE"},
		{"late report failure", "task_reflections", "ABORT,'late fault'"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			if _, err := db.ExecContext(ctx, "CREATE TRIGGER reject_write BEFORE INSERT ON "+fault.table+" BEGIN SELECT RAISE("+fault.action+"); END"); err != nil {
				t.Fatal(err)
			}
			checkFailure(t)
			if _, err := db.ExecContext(ctx, "DROP TRIGGER reject_write"); err != nil {
				t.Fatal(err)
			}
		})
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Now = func() time.Time { return now.Add(-time.Minute) }
	e, err = tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	checkFailure(t)
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Now = func() time.Time { return now }
	e, err = tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	result, err := rt.Reflect(ctx, job.ID)
	if err != nil || result.Revision == nil || result.Revision.Version != job.ActiveRevision+1 || result.Reflection.ProposedRevisionID != result.Revision.ID || len(result.Lessons) != 2 {
		t.Fatal("retry", err)
	}
	if got, err := e.ListLessons(ctx, job.ID, 50); err != nil || len(got) != 50 || got[0] != result.Lessons[1] || got[1] != result.Lessons[0] || !reflect.DeepEqual(got[2:], prior[:48]) {
		t.Error("retry retention", err)
	}
	if got, err := e.Store().ListReflections(ctx, job.ID, 10); err != nil || len(got) != 1 || got[0] != result.Reflection {
		t.Error("retry report", err)
	}
}
