//go:build windows

package main

func dirOwnerUIDGID(_ string) (int, int, bool) {
	return -1, -1, false
}
