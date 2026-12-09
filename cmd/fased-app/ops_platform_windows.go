//go:build windows

package main

import "golang.org/x/sys/windows"

func diskFreeBytes(path string) (uint64, bool) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeBytesAvailable, &totalNumberOfBytes, &totalNumberOfFreeBytes); err != nil {
		return 0, false
	}
	return freeBytesAvailable, true
}

func dirOwnerUIDGID(_ string) (int, int, bool) {
	return -1, -1, false
}
