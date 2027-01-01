package marketdata

import (
	"os"

	"golang.org/x/sys/unix"
)

// Avoid allocating a full path and FileInfo for every sidecar on every flush.
// Resolve against the directory we enumerated and never follow links.
func recorderFileStat(dir *os.File, entry os.DirEntry) (size int64, regular bool, err error) {
	var stat unix.Stat_t
	err = unix.Fstatat(int(dir.Fd()), entry.Name(), &stat, unix.AT_SYMLINK_NOFOLLOW)
	return stat.Size, stat.Mode&unix.S_IFMT == unix.S_IFREG, err
}
