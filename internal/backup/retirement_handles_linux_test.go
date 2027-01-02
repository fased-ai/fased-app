package backup

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRetirementLeaseBreak(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "legacy-lock")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err = reserveRetirementHandle(file); err != nil {
		t.Fatal(err)
	}
	if err = confirmRetirementHandles([]*os.File{file}); err != nil {
		t.Fatal(err)
	}
	// Simulate an old launcher trying to open after preflight and before
	// exchange. A nonblocking open requests a lease break without waiting.
	fd, err := unix.Open(file.Name(), unix.O_RDWR|unix.O_NONBLOCK, 0)
	if err == nil {
		unix.Close(fd)
		t.Fatal("lease allowed competing open")
	}
	if !errors.Is(err, unix.EWOULDBLOCK) {
		t.Fatal(err)
	}
	if err = confirmRetirementHandles([]*os.File{file}); err == nil {
		t.Fatal("reported success after competing open")
	}
}
