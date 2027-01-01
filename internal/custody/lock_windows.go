//go:build windows

package custody

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

type vaultLock = os.File

const vaultLockName = "signer.lock"

func acquireVaultLock(dir string) (*os.File, error) {
	lockPath := filepath.Join(dir, vaultLockName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	var ol windows.Overlapped
	if err := windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0,
		1,
		0,
		&ol,
	); err != nil {
		_ = f.Close()
		return nil, errors.New("custody signer vault is already locked by another active instance")
	}
	return f, nil
}

func releaseVaultLock(f *os.File) {
	if f == nil {
		return
	}
	var ol windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
	_ = f.Close()
}

func lockSignerProfile(dir string, paired bool) (*vaultLock, error) {
	if paired {
		return nil, os.ErrPermission
	}
	return acquireVaultLock(dir)
}
