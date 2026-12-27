package sqliteutil

import (
	"os"

	"golang.org/x/sys/unix"
	"modernc.org/sqlite"
)

// ConfigureCoreSync selects the Linux SQLite sync primitive once at server
// startup. The driver switch is process-wide. Probe the held instance lock
// first so restricted hosts keep fsync. WAL and synchronous levels are unchanged.
func ConfigureCoreSync(lock *os.File) {
	if unix.Fdatasync(int(lock.Fd())) == nil {
		_, _ = sqlite.Fdatasync(true)
	}
}
