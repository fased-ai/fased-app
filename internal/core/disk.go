package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

const systemDoctorLowDiskBytes = 512 * 1024 * 1024

type StorageHealth struct {
	Exists, Private bool
	FreeBytes       uint64
	Warnings        []string
}

// InspectStorage shares the doctor checks without expanding the server's
// database scope. Only the local CLI supplies signer database reports.
func InspectStorage(dir string, databases []SQLiteHealthReport) StorageHealth {
	var view StorageHealth
	probe := dir
	info, err := os.Lstat(dir)
	switch {
	case os.IsNotExist(err):
		// The CLI may run before the first launch.
		probe = filepath.Dir(dir)
	case err != nil || !info.IsDir():
		view.Warnings = append(view.Warnings, "data directory is not accessible")
	default:
		view.Exists = true
		view.Private = runtime.GOOS == "windows" || info.Mode().Perm()&0077 == 0
		if !view.Private {
			view.Warnings = append(view.Warnings, "data directory permissions are wider than 0700")
		}
	}
	if available, ok := coreDiskFreeBytes(probe); ok {
		view.FreeBytes = available
		if available < systemDoctorLowDiskBytes {
			view.Warnings = append(view.Warnings, fmt.Sprintf("low free disk space (%d MiB available; recommend >= 512 MiB)", available/(1024*1024)))
		}
	}
	for _, db := range databases {
		if db.Exists && !db.Healthy {
			view.Warnings = append(view.Warnings, fmt.Sprintf("%s integrity check failed (%s)", db.Name, db.QuickCheck))
		}
	}
	return view
}
