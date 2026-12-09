//go:build unix

package main

import (
	"os"
	"syscall"
)

func diskFreeBytes(path string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	if st.Bsize <= 0 {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}

func dirOwnerUIDGID(path string) (int, int, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return -1, -1, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, -1, false
	}
	return int(st.Uid), int(st.Gid), true
}
