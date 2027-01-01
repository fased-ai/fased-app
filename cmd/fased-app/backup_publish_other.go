//go:build !linux

package main

import "os"

// Both names are in the same directory. The caller removes the staging name.
// Fail closed if this filesystem cannot link a finished file atomically.
func publishNewArchive(src, dst string) error {
	return os.Link(src, dst)
}
