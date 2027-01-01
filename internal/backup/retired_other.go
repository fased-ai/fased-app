//go:build !linux

package backup

func CheckRetiredCopy(path string) error { return nil }
