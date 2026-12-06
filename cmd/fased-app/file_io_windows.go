//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
)

func readRegularNoFollowBounded(path string, maxBytes int64) ([]byte, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, info, fmt.Errorf("file must be regular non-symlink: %s", path)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, info, fmt.Errorf("file exceeds %d byte limit: %s", maxBytes, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, info, err
	}
	defer f.Close()
	limit := maxBytes
	if limit <= 0 {
		limit = 64 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, info, err
	}
	if int64(len(data)) > limit {
		return nil, info, fmt.Errorf("file exceeds %d byte limit: %s", limit, path)
	}
	return data, info, nil
}

func statFileOwnerUID(_ os.FileInfo) (uint32, bool) {
	return 0, false
}

func lookupLinuxUserGroup(_ string) (int, int, error) {
	return -1, -1, errors.New("not supported on windows")
}

func execPairAsHardenedUser(_, _ string, _ []string, _ *os.File, _, _ io.Writer) error {
	return errors.New("not supported on windows")
}
