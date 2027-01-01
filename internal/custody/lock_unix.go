//go:build !windows

package custody

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

const vaultLockName = "signer.lock"

func acquireVaultLock(dir string) (*os.File, error) {
	lockPath := filepath.Join(dir, vaultLockName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.New("custody signer vault is already locked by another active instance")
		}
		return nil, err
	}
	if _, e := os.Lstat(filepath.Join(dir, "executor.retired")); !os.IsNotExist(e) {
		releaseVaultLock(f)
		return nil, errors.New("signer retirement marker present or unreadable; keep signer offline")
	}
	return f, nil
}

func releaseVaultLock(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}
