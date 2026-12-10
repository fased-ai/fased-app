//go:build unix

package core

import (
	"os"
	"syscall"
)

func venueFileStatKey(fi os.FileInfo) (modTimeNano int64, size int64, ino uint64) {
	if fi == nil {
		return 0, 0, 0
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		return fi.ModTime().UnixNano(), fi.Size(), st.Ino
	}
	return fi.ModTime().UnixNano(), fi.Size(), 0
}
