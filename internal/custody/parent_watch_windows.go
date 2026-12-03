//go:build windows

package custody

import (
	"context"

	"golang.org/x/sys/windows"
)

func watchParentExit(ctx context.Context, parentPID int, onExit func()) {
	if parentPID <= 0 || onExit == nil {
		return
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(parentPID))
	if err != nil {
		onExit()
		return
	}
	defer func() { _ = windows.CloseHandle(h) }()

	waitCh := make(chan struct{})
	go func() {
		defer close(waitCh)
		_, _ = windows.WaitForSingleObject(h, windows.INFINITE)
	}()

	select {
	case <-ctx.Done():
	case <-waitCh:
		onExit()
	}
}
