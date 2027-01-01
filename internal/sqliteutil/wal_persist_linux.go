package sqliteutil

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// PersistWALIndex flushes the SQLite mapping after first-open recovery.
// Even a read-only connection may truncate and rebuild this file. FULL
// flushes the WAL, not this separate mapping. The caller must keep the
// connection holding the index open until this returns.
//
// Do not open and close another descriptor for the file: on Unix that
// would drop this process's SQLite byte-range locks. Borrow only an fd
// already held for this inode, without changing its offset or ownership.
func PersistWALIndex(path string) error {
	var want unix.Stat_t
	if err := unix.Lstat(path+"-shm", &want); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		} // no mapping to persist
		return err
	}
	if want.Mode&unix.S_IFMT != unix.S_IFREG || want.Nlink != 1 || want.Size < 96 {
		return errors.New("unsafe SQLite WAL index")
	}
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return err
	}
	for _, entry := range fds {
		fd, err := strconv.Atoi(entry.Name())
		var st unix.Stat_t
		if err != nil || unix.Fstat(fd, &st) != nil || st.Dev != want.Dev || st.Ino != want.Ino {
			continue
		}
		if err := unix.Fsync(fd); err != nil {
			return err
		}
		if unix.Lstat(path+"-shm", &st) == nil && st.Dev == want.Dev && st.Ino == want.Ino && st.Size >= 96 && st.Nlink == 1 {
			return nil
		}
		break
	}
	return errors.New("SQLite WAL index is not held")
}
