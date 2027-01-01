package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestServerBoundedTaskDrain(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir := fixtureDir(t)
	srv, err := prepareServer(ctx, dir, "127.0.0.1:0", "", nil, true, providersecrets.Native{}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	var elapsed atomic.Int64
	now := func() time.Time { return time.Unix(1800000000, elapsed.Load()) }
	e, err := tasks.NewEngine(tasks.Config{DataDir: dir, Now: now, DomainRunner: func(c context.Context, _ tasks.Task, _ tasks.RunInput) (tasks.RunOutput, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return tasks.RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !srv.Store.taskSlot.current.CompareAndSwap(nil, e) {
		e.Close()
		t.Fatal("unexpected worker")
	}
	job, err := e.CreateTask(ctx, tasks.Task{Name: "Stalled callback", GoalDomain: tasks.GoalNews, ExecMode: tasks.ExecStandalone, ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "news.fast"}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _, _ = e.RunTaskNow(ctx, job.ID, tasks.RunInput{TriggerSource: "manual"}) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("runner never started")
	}
	elapsed.Store(int64(6 * time.Minute))
	report := (&HTTPHandler{store: srv.Store}).buildSystemDoctor(ctx)
	if report.Healthy || report.TaskWorker.State != "stalled" || report.TaskWorker.Active < 1 {
		t.Fatalf("missed stalled worker: %+v", report.TaskWorker)
	}
	for range 2 {
		wait, stop := context.WithTimeout(ctx, 30*time.Millisecond)
		result := make(chan error, 1)
		go func() { result <- srv.Close(wait) }()
		select {
		case err := <-result:
			stop()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("close during drain: %v", err)
			}
		case <-time.After(time.Second):
			stop()
			t.Fatal("shutdown ignored caller deadline")
		}
		if state, n := e.WorkerStatus(); state != "draining" || n < 1 {
			t.Fatalf("state %s work %d", state, n)
		}
		if l, err := LockInstance(filepath.Join(dir, "instance.lock")); err == nil {
			l.Close()
			t.Fatal("released ownership before drain")
		} else if !errors.Is(err, errInstanceOwned) {
			t.Fatal(err)
		}
	}
	close(release)
	if err := srv.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("runner did not drain")
	}
	l, err := LockInstance(filepath.Join(dir, "instance.lock"))
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	if state, n := e.WorkerStatus(); state != "stopped" || n != 0 {
		t.Fatalf("state %s work %d", state, n)
	}
}

func TestDoctorBackgroundRecovery(t *testing.T) {
	s := fixtureStore(t)
	h := &HTTPHandler{store: s}
	ctx := t.Context()
	const name = "trade evaluator"
	calls := 0
	evaluateSweep(&s.workers, ctx, name, time.Second, func(context.Context) (int, error) { calls++; return 0, errors.New("PRIVATE-DATA") })
	r := h.buildSystemDoctor(ctx)
	b, _ := json.Marshal(r)
	if r.Healthy || bytes.Contains(b, []byte("PRIVATE-DATA")) || r.Workers[name].State != "failed" || r.Workers[name].NextCheck == 0 {
		t.Fatal("failure missing or private error disclosed")
	}
	s.workers.check(ctx, name, time.Second, 15*time.Second, func(context.Context) error {
		calls++
		if _, ok := s.workers.snapshot(time.Now()); ok {
			t.Fatal("forgot unresolved failure")
		}
		if c, ok := s.workers.snapshot(time.Now().Add(2 * time.Second)); ok || c[name].State != "stalled" {
			t.Fatal("late callback hidden")
		}
		return nil
	})
	if c, ok := s.workers.snapshot(time.Now()); !ok || c[name].LastSuccess == 0 || c[name].LastFailure == 0 || calls != 2 {
		t.Fatal("recovery failed")
	}
	s.workers.supervise(ctx, "automation-evaluator", func(context.Context) { panic("fixture") })
	r = h.buildSystemDoctor(ctx)
	if r.Healthy || r.Workers["automation-evaluator"].State != "stopped" || r.Workers[name].State != "ok" || calls != 2 {
		t.Fatal("worker failure hidden or replayed")
	}
}

func TestSilentWorkerExit(t *testing.T) {
	s := fixtureStore(t)
	const base = "http://127.0.0.1:18765"
	h, err := NewHTTPHandler(s, base, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	probe := func(handler http.Handler, path string, wantPresent, wantHealthy bool) {
		t.Helper()
		r := stage4Req(handler, "GET", base, path, "", "", base, "")
		var v Health
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &v) != nil {
			t.Fatalf("health status %d", r.Code)
		}
		if ready, ok := v.Capabilities["workersHealthy"]; ok != wantPresent || ready != wantHealthy {
			t.Fatalf("worker check %v/%v", ok, ready)
		}
	}
	ipc := privateIPCHandler(h)
	probe(h, WorkerProbePath, false, false)
	probe(ipc, "/api/v1/health", false, false)
	probe(ipc, WorkerProbePath, true, false)
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	s.taskWorkerExpected.Store(true)
	e.Start(t.Context())
	s.workers.supervise(t.Context(), "hl-markets-warmup", func(context.Context) {})
	probe(ipc, WorkerProbePath, true, true)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.workers.supervise(ctx, "notifications-bridge", func(context.Context) {})
	if checks, ok := s.workers.snapshot(time.Now()); !ok || len(checks) != 0 {
		t.Fatal("normal shutdown reported as a failure")
	}
	s.workers.supervise(t.Context(), "notifications-bridge", func(context.Context) {})
	r := h.buildSystemDoctor(t.Context())
	if r.Healthy || r.Workers["notifications-bridge"].State != "stopped" {
		t.Fatal("silent exit remained healthy")
	}
	probe(ipc, WorkerProbePath, true, false)
}
