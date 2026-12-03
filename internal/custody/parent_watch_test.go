package custody

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

func TestWatchParentExitTriggersWhenTargetExits(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Spawn a short-lived process that exits immediately so watchParentExit observes exit.
	var cmd *exec.Cmd
	if _, err := exec.LookPath("true"); err == nil {
		cmd = exec.Command("true")
	} else {
		cmd = exec.Command("cmd", "/c", "exit 0")
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dummy process: %v", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Wait()

	fired := make(chan struct{}, 1)
	go watchParentExit(ctx, pid, func() {
		select {
		case fired <- struct{}{}:
		default:
		}
	})

	select {
	case <-fired:
	case <-ctx.Done():
		t.Fatal("timed out waiting for watchParentExit after process exited")
	}
}
