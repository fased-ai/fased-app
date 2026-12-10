//go:build !unix

package core

import "os"

func venueFileStatKey(fi os.FileInfo) (modTimeNano int64, size int64, ino uint64) {
	if fi == nil {
		return 0, 0, 0
	}
	return fi.ModTime().UnixNano(), fi.Size(), 0
}
