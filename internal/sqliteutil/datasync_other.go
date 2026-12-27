//go:build !linux

package sqliteutil

import "os"

// ConfigureCoreSync leaves the native SQLite sync primitive intact.
func ConfigureCoreSync(*os.File) {}
