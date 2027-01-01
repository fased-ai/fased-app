//go:build !windows

// Package executorlock protects local process handoff across lock-file replacement.
package executorlock

import (
	"os"
	"runtime"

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
