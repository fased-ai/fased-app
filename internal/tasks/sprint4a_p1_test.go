package tasks

import (
	"context"
	"testing"
	"time"
)

func TestSprint4AStopCancelsNotifyHookAndGuardsConcurrentEmit(t *testing.T) {
	t.Parallel()
	notifyStarted := make(chan struct{}, 1)
	notifyCanceled := make(chan struct{}, 1)

	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		DomainRunner: func(_ context.Context, _ Task, _ RunInput) (RunOutput, error) {
			return RunOutput{
				Status:        "completed",
				ActionTaken:   "signal",
				SignalEmitted: true,
			}, nil
		},
		NotifyHook: func(ctx context.Context, _ Task, _ TaskRun) {
			select {
			case notifyStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
			select {
			case notifyCanceled <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	task, err := eng.CreateTask(t.Context(), Task{
		Name:         "Notify Cancel Guard",
		GoalDomain:   GoalNews,
		ScheduleKind: ScheduleEvent,
		ScheduleSpec: ScheduleSpec{EventFilter: "world.*"},
		ExecutionBinding: ExecutionBinding{
			NotificationChannels: []string{"in_app"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Activate(t.Context(), task.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := eng.RunTaskNow(t.Context(), task.ID, RunInput{TriggerSource: "manual"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-notifyStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("notifyHook did not start")
	}

	startStop := time.Now()
	eng.Stop()
	if elapsed := time.Since(startStop); elapsed > 2*time.Second {
		t.Fatalf("Stop() took %v waiting on notifyHook cancellation", elapsed)
	}
	select {
	case <-notifyCanceled:
	default:
		t.Fatal("notifyHook context was not canceled by Stop()")
	}

	// Emitting events after Stop() must not spawn goroutines or panic WaitGroup.
	if got := eng.Observe(t.Context(), Observation{Topic: "world.urgent", Source: "intel:fixture", Timestamp: 100, Payload: []byte("{}")}); got != 0 {
		t.Fatalf("expected 0 dispatched after Stop(), got %d", got)
	}
	_ = eng.Close()
}
