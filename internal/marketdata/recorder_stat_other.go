//go:build !linux

package marketdata

import "os"

func recorderFileStat(_ *os.File, entry os.DirEntry) (size int64, regular bool, err error) {
	info, err := entry.Info()
	if err != nil {
		return 0, false, err
	}
	return info.Size(), info.Mode().IsRegular(), nil
}
