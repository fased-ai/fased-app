package tasks

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSchedulerCoalescesReadyWakeAndTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		var checks, runs atomic.Int32
		var block atomic.Bool
		entered, release := make(chan struct{}), make(chan struct{})
		e, err := NewEngine(Config{DataDir: t.TempDir(), IsKillActive: func(ctx context.Context) bool {
			checks.Add(1)
			if block.Swap(false) {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			return false
		}, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
			runs.Add(1)
			return RunOutput{Status: "completed"}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		if _, err := e.CreateTask(ctx, Task{Name: "Event", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.tick"}}); err != nil {
			t.Fatal(err)
		}
		e.Start(ctx)
		synctest.Wait()
		check := func(wait time.Duration, want int32) {
			t.Helper()
			before := checks.Load()
			time.Sleep(wait)
			synctest.Wait()
			if got := checks.Load() - before; got != want {
				t.Errorf("after %v got %d scheduler checks, want %d", wait, got, want)
			}
		}
		check(3*time.Second, 0)
		job, err := e.CreateTask(ctx, Task{Name: "Later", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleOnce, ScheduleSpec: ScheduleSpec{RunAt: time.Now().Add(time.Hour).Unix()}})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		block.Store(true)
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-entered:
		default:
			t.Fatal("timer did not start")
		}
		// While the previous tick is in its policy read, queue both a committed
		// schedule change and a ticker notification. One fresh scan covers both.
		pause := func() {
			if _, err := e.Pause(ctx, job.ID, "review"); err != nil {
				t.Fatal(err)
			}
		}
		resume := func() {
			if _, err := e.Activate(ctx, job.ID); err != nil {
				t.Fatal(err)
			}
		}
		pause()
		resume()
		time.Sleep(time.Second)
		before := checks.Load()
		close(release)
		synctest.Wait()
		if got := checks.Load() - before; got != 1 {
			t.Errorf("one ready wake and tick caused %d policy reads, want 1", got)
		}
		check(2*time.Second, 2)
		pause()
		synctest.Wait()
		check(3*time.Second, 0)
		resume()
		synctest.Wait()
		check(2*time.Second, 2)
		e.Stop()
		check(3*time.Second, 0)
		e.Start(ctx)
		e.Start(ctx)
		synctest.Wait()
		check(2*time.Second, 2)
		e.Stop()
		if runs.Load() != 0 {
			t.Fatal("future task dispatched early")
		}
	})
}
