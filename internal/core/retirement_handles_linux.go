package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/backup"
	"golang.org/x/sys/unix"
)

// flock does not notice an older process paused between open and flock.
// A write lease excludes separately opened descriptors, including readers.
// Keep it until the final path checks. The kernel drops it on close.
func reserveRetirementHandle(file *os.File) error {
	fd := file.Fd()
	var st unix.Stat_t
	if err := unix.Fstat(int(fd), &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return errors.New("retirement requires unshared regular files")
	}
	// Request a nonfatal notification on this descriptor only. F_GETLEASE,
	// rather than signal delivery, establishes whether a break was requested.
	if _, err := unix.FcntlInt(fd, unix.F_SETSIG, int(unix.SIGWINCH)); err != nil {
		return err
	}
	if _, err := unix.FcntlInt(fd, unix.F_SETLEASE, unix.F_WRLCK); err != nil {
		return fmt.Errorf("cannot exclude open handles on %s, stop all launchers and retry: %w", filepath.Base(file.Name()), err)
	}
	return nil
}

func confirmRetirementHandles(files []*os.File) error {
	for _, file := range files {
		state, err := unix.FcntlInt(file.Fd(), unix.F_GETLEASE, 0)
		if err != nil || state != unix.F_WRLCK {
			return errors.New("retirement interrupted by a possible concurrent open; keep all copies stopped and retry")
		}
	}
	return nil
}

// A raw copy has the same Core ID or the same persisted signer audit
// envelope. Never open a vault key. Reject uncheckpointed input instead of
// letting a read rewrite sidecars or comparing an older main-file snapshot.
func matchRetirementCopies(group []sourceFence, signer bool) error {
	if len(group) < 2 {
		return nil
	}
	name := "core.sqlite"
	if signer {
		name = "custody.sqlite"
	}
	var original string
	for i, f := range group {
		id, err := backup.RetirementIdentity(filepath.Join(f.dir, name))
		if err != nil {
			return err
		}
		if i > 0 && id != original {
			return fmt.Errorf("unrelated %s copy", name)
		}
		original = id
	}
	return nil
}
