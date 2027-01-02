//go:build !windows

package custody

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

const vaultLockName = "signer.lock"

type vaultLock struct {
	file      *os.File
	directory sqliteutil.ExecutorDirectory
}

func acquireVaultLock(dir string) (*vaultLock, error) {
	return lockSignerProfile(dir, false)
}
func lockSignerProfile(dir string, paired bool) (*vaultLock, error) {
	l := new(vaultLock)
	if err := l.directory.Acquire(dir); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("custody signer vault is already locked by another active instance")
		}
		return nil, err
	}
	defer func() {
		if l.file == nil {
			l.directory.Close()
		}
	}()
	lockPath := filepath.Join(dir, vaultLockName)
	var f *os.File
	var err error
	if paired {
		f, err = sqliteutil.PairedExecutorFile(dir, vaultLockName)
	} else {
		f, err = os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	}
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
		f.Close()
		return nil, errors.New("signer retirement marker present or unreadable; keep signer offline")
	}
	l.file = f
	return l, nil
}

func releaseVaultLock(l *vaultLock) {
	if l == nil {
		return
	}
	defer l.directory.Close()
	f := l.file
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}
