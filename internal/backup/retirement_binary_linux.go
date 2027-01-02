package backup

import (
	"crypto/sha256"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// RetireBinary removes only the execute bits of a pinned, stopped engine.
// This protects ordinary launches through that inode, independently of the
// profile path. It is not a host execution policy or a process kill switch.
func RetireBinary(path, expected string) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || path != real {
		return errors.New("expected a real absolute engine path")
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky|0022) != 0 {
		return errors.New("expected an ordinary user-owned engine without shared write access")
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	if err = reserveRetirementHandle(f); err != nil {
		return err
	}
	same := func(mode os.FileMode) error {
		current, e := os.Lstat(path)
		held, h := f.Stat()
		if e != nil || h != nil || !os.SameFile(st, held) || !os.SameFile(st, current) || held.Mode() != mode || held.Sys().(*syscall.Stat_t).Nlink != 1 {
			return errors.New("engine path or permissions changed during retirement")
		}
		return confirmRetirementHandles([]*os.File{f})
	}
	if err = same(st.Mode()); err != nil {
		return err
	}
	if _, err = unix.Fgetxattr(fd, "system.posix_acl_access", nil); err != unix.ENODATA && err != unix.ENOTSUP {
		return errors.New("cannot preserve or verify engine ACL")
	}
	digest := func(file *os.File) (string, error) {
		h := sha256.New()
		_, e := io.Copy(h, file)
		return fmt.Sprintf("%x", h.Sum(nil)), e
	}
	actual, err := digest(f)
	if err != nil || actual != expected {
		return errors.New("engine digest mismatch")
	}
	info, err := buildinfo.Read(f)
	if err != nil || info.Path != "github.com/fased-ai/fased-app/cmd/fased-app" {
		return errors.New("expected a Fased engine")
	}
	self, err := os.Open("/proc/self/exe")
	if err != nil {
		return err
	}
	defer self.Close()
	running, err := digest(self)
	if err != nil || running == actual {
		return errors.New("cannot retire the current build")
	}
	if err = same(st.Mode()); err != nil {
		return err
	}
	mode := st.Mode() &^ 0111
	if mode != st.Mode() {
		if err = f.Chmod(mode); err != nil {
			return err
		}
	}
	if err = f.Sync(); err == nil {
		err = same(mode)
	}
	if err != nil {
		return fmt.Errorf("retirement uncertain, keep launchers stopped and verify permissions: %w", err)
	}
	return nil
}
