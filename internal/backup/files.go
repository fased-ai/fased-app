package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

var ErrInstanceOwned = errors.New("an engine already owns this state directory")

// EnsurePrivateDirectory is shared by the owner-run installer and the core.
func EnsurePrivateDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("state directory must be a real private directory")
	}
	return protectPath(dir, info)
}

// LockOwnerSetup serializes direct owner setup/recovery writers with an
// enrollment snapshot without taking the running server's instance lock.
func LockOwnerSetup(dir string) (*InstanceLock, error) {
	if err := EnsurePrivateDirectory(dir); err != nil {
		return nil, err
	}
	// Linux enrollment also locks core.sqlite while it takes a snapshot. Non-Linux
	// platforms serialize owner setup on a separate private file so OS/SQLite
	// locks (macOS OFD/SQLite, Windows mandatory LockFileEx) do not interfere with
	// core.sqlite reads during server startup.
	name := "core.sqlite"
	if runtime.GOOS != "linux" {
		name = "owner-setup.lock"
	}
	return LockInstance(filepath.Join(dir, name))
}

func PrivateFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		var f *os.File
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular private state file: %s", filepath.Base(path))
	}
	return protectPath(path, info)
}
func WritePrivateJSON(path string, value any) error {
	if err := EnsurePrivateDirectory(filepath.Dir(path)); err != nil {
		return err
	}
	// Validate an existing destination without creating an empty placeholder.
	// Readers must see either absence or one complete published document.
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("private JSON destination must be a regular file")
		}
		if err = protectPath(path, info); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	// Parent is private and owner-controlled. No secrets are placed in arguments or logs.
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	// The destination is an owner-private file even when the process umask
	// would otherwise remove the owner's read or write permission.
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	info, err = f.Stat()
	if err == nil {
		err = protectPath(f.Name(), info)
	}
	if err != nil {
		f.Close()
		return err
	}
	_, writeErr := f.Write(append(data, '\n'))
	syncErr := f.Sync()
	closeErr := f.Close()
	if err = errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func ReadPrivateFile(path string) ([]byte, error) {
	if err := EnsurePrivateDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("private state must be a regular file")
	}
	if err = protectPath(path, info); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}
