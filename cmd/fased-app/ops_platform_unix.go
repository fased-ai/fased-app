//go:build unix

package main

import (
	"os"
	"syscall"
)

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
