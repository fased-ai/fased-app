//go:build !windows

// Package executorlock protects local process handoff across lock-file replacement.
package executorlock

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// Directory adds a Linux kernel lock independent of the replaceable lock file.
// The kernel holds it across suspension and releases it at final close or death.
// Keep the file lock too for interoperability with older launchers.
type Directory struct{ dir *os.File }

func (d *Directory) Acquire(path string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return err
	}
	d.dir = f
	return nil
}

func (d *Directory) Close() error {
	if d.dir == nil {
		return nil
	}
	return d.dir.Close()
}

// PairedFile reopens the retained inode only after offline enrollment has
// replaced the legacy startup path. Never create a missing retained file.
func PairedFile(dir, name string) (*os.File, error) {
	for _, p := range []string{filepath.Join(dir, name), filepath.Join(dir, ".paper-locks")} {
		st, e := os.Lstat(p)
		if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
			return nil, os.ErrPermission
		}
	}
	f, e := os.OpenFile(filepath.Join(dir, ".paper-locks", name), os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Sys().(*syscall.Stat_t).Nlink != 1 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		f.Close()
		return nil, os.ErrPermission
	}
	return f, nil
}
