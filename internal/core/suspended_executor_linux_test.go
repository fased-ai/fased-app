package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// A stalled process still owns its lock. Never infer permission to take
// over or retire it from the absence of a timely response.
func TestSuspendedPaperExecutor(t *testing.T) {
	if os.Getenv("FASED_TEST_SUSPEND_DIR") != "" {
		exerciseSuspendedPaper(t, false)
		return
	}
	t.Run("resume", func(t *testing.T) { exerciseSuspendedPaper(t, false) })
	t.Run("interrupted", func(t *testing.T) { exerciseSuspendedPaper(t, true) })
}
func exerciseSuspendedPaper(t *testing.T, interrupted bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	dir := os.Getenv("FASED_TEST_SUSPEND_DIR")
	child := dir != ""
	if !child {
		dir = fixtureDir(t)
	} else if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 || !filepath.IsAbs(dir) {
		t.Fatal("expected empty fixture directory")
	}
	open := func() (*Server, error) {
		return prepareServer(ctx, dir, "127.0.0.1:0", "", nil, true, providersecrets.Native{}, false, true)
	}
	record := filepath.Join(dir, "test-task-id")
	if !child {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSuspendedPaperExecutor$")
		cmd.Env = append(os.Environ(), "FASED_TEST_SUSPEND_DIR="+dir)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		}()
		var state syscall.WaitStatus
		if _, err := syscall.Wait4(cmd.Process.Pid, &state, syscall.WUNTRACED, nil); err != nil || !state.Stopped() || state.StopSignal() != syscall.SIGSTOP {
			t.Fatal("child did not suspend in the runner", state, err)
		}
		if other, err := open(); other != nil || !errors.Is(err, errInstanceOwned) {
			t.Fatal("competing Core did not refuse", err)
		}
		if err := RetireSource(dir); !errors.Is(err, errInstanceOwned) {
			t.Fatal("retirement did not refuse busy owner", err)
		}
		if err := CheckSourceActive(dir); err != nil {
			t.Fatal(err)
		}
		if interrupted {
			path := filepath.Join(dir, "instance.lock")
			if err := os.Rename(path, path+".saved"); err != nil {
				t.Fatal(err)
			}
			if candidate, err := LockInstance(path); !errors.Is(err, errInstanceOwned) {
				if candidate != nil {
					candidate.Close()
				}
				t.Fatal("second executor acquired replacement lock while original suspended", err)
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			err := cmd.Wait()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatal("expected interrupted runner", err)
			}
		} else {
			if err := cmd.Process.Signal(syscall.SIGCONT); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		}
	}
	srv, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	var calls atomic.Int32
	e, err := tasks.NewEngine(tasks.Config{DataDir: dir, Now: func() time.Time { return time.UnixMilli(1700000000555) }, DomainRunner: func(context.Context, tasks.Task, tasks.RunInput) (tasks.RunOutput, error) {
		if calls.Add(1) == 1 && child {
			if err := syscall.Kill(os.Getpid(), syscall.SIGSTOP); err != nil {
				return tasks.RunOutput{}, err
			}
		}
		return tasks.RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if child {
		task, err := e.CreateTask(ctx, tasks.Task{Name: "Paper delivery", GoalDomain: tasks.GoalMonitoring, GoalObjective: "Review Paper fills", ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "trade.fill"}, Status: tasks.StatusActive})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(record, []byte(task.ID), 0600); err != nil {
			t.Fatal(err)
		}
	}
	id, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	fill := trade.PaperFill{ID: "pf-suspended", Venue: "hyperliquid", Symbol: "BTC", CreatedAt: 1700000000, Quantity: 1, Price: 100}
	if err = fill.Deliver(ctx, e); err != nil {
		t.Fatal(err)
	}
	want := "completed"
	if interrupted {
		want = "uncertain"
	}
	for {
		runs, err := e.Store().ListRuns(ctx, string(id), 10)
		if err != nil || len(runs) != 1 {
			t.Fatal("expected one durable run", len(runs), err)
		}
		if runs[0].Status == want {
			break
		}
		if !child || (runs[0].Status != "running" && runs[0].Status != "uncertain") {
			t.Fatal("unexpected receipt", runs[0].Status)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if child {
		if calls.Load() != 1 {
			t.Fatal("expected one callback")
		}
		return
	}
	e.Stop()
	if calls.Load() != 0 {
		t.Fatal("replayed previous delivery")
	}
}

func TestPaperAuthorityCopyRefusesStartup(t *testing.T) {
	dir := fixtureDir(t)
	if err := os.WriteFile(filepath.Join(dir, "paper.authority"), []byte(filepath.Join(dir, "missing")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if s, e := PrepareInstalled(t.Context(), dir, "127.0.0.1:0", "", nil); s != nil || e == nil {
		t.Fatal("started without authority")
	}
	if s, e := OpenStore(dir); s != nil || e == nil {
		t.Fatal("opened unbound store")
	}
	if _, e := os.Lstat(filepath.Join(dir, "core.sqlite")); !os.IsNotExist(e) {
		t.Fatal("created profile before refusal", e)
	}
	lock, e := LockInstance(filepath.Join(dir, "instance.lock"))
	if e != nil {
		t.Fatal(e)
	}
	lock.Close()
}
