//go:build !windows

package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/fased-ai/fased-app/internal/sqliteutil"

	"golang.org/x/sys/unix"
)

func protectPath(path string, info os.FileInfo) error {
	if info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("private state permissions are too broad: %s", path)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) != os.Geteuid() {
		return errors.New("private state is owned by another user")
	}
	return nil
}

type InstanceLock struct {
	file      *os.File
	directory sqliteutil.ExecutorDirectory
}

func LockInstance(path string) (*InstanceLock, error) {
	return LockProfile(path, false)
}
func LockProfile(path string, paired bool) (*InstanceLock, error) {
	l := new(InstanceLock)
	switch filepath.Base(path) {
	case "instance.lock", "signer.lock":
		if err := l.directory.Acquire(filepath.Dir(path)); err != nil {
			if errors.Is(err, unix.EWOULDBLOCK) {
				return nil, ErrInstanceOwned
			}
			return nil, err
		}
		defer func() {
			if l.file == nil {
				l.directory.Close()
			}
		}()
	}
	var file *os.File
	var err error
	if paired {
		file, err = sqliteutil.PairedExecutorFile(filepath.Dir(path), filepath.Base(path))
	} else {
		if err = PrivateFile(path); err != nil {
			return nil, err
		}
		file, err = os.OpenFile(path, os.O_RDWR, 0600)
	}
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrInstanceOwned
		}
		return nil, err
	}
	l.file = file
	return l, nil
}
func (l *InstanceLock) Close() error {
	err := unix.Flock(int(l.file.Fd()), unix.LOCK_UN)
	return errors.Join(err, l.file.Close(), l.directory.Close())
}
