//go:build !linux

package sqliteutil

import "os"

// ConfigureCoreSync leaves the native SQLite sync primitive intact.
func ConfigureCoreSync(*os.File) {}

// PersistWALIndex is used by the Linux paired Paper service only.
func PersistWALIndex(string) error { return nil }
