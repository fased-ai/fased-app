//go:build !windows

package custody

import (
	"context"
	"os"
	"syscall"
	"time"
)

func watchParentExit(ctx context.Context, parentPID int, onExit func()) {
	if parentPID <= 0 || onExit == nil {
		return
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if os.Getppid() == 1 || syscall.Kill(parentPID, 0) == syscall.ESRCH {
			onExit()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
