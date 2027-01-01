package sqliteutil

import (
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"testing"
)

func TestPersistWALIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.sqlite")
	db, e := Open(path, OpenOptions{Durability: SynchronousFull})
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if _, e = db.Exec("CREATE TABLE evidence(id INTEGER PRIMARY KEY); INSERT INTO evidence VALUES(1)"); e != nil {
		t.Fatal(e)
	}
	// A distinct open file description can observe process-owned locks.
	// Closing it before the end of this test would itself release them.
	observer, e := os.Open(path + "-shm")
	if e != nil {
		t.Fatal(e)
	}
	defer observer.Close()
	locked := func() {
		t.Helper()
		l := unix.Flock_t{Type: unix.F_WRLCK, Start: 128, Len: 1}
		if e := unix.FcntlFlock(observer.Fd(), unix.F_OFD_GETLK, &l); e != nil || l.Type != unix.F_RDLCK || l.Pid != int32(os.Getpid()) {
			t.Fatal("lost SQLite deadman lock", l, e)
		}
	}
	locked()
	if e = PersistWALIndex(path); e != nil {
		t.Fatal(e)
	}
	locked()
	bad := path + ".bad"
	if e = os.Symlink(path+"-shm", bad+"-shm"); e != nil {
		t.Fatal(e)
	}
	if PersistWALIndex(bad) == nil {
		t.Fatal("followed symlink")
	}
	for _, size := range []int{3, 32768} {
		name := filepath.Join(t.TempDir(), "cold.sqlite")
		if e = os.WriteFile(name+"-shm", make([]byte, size), 0600); e != nil {
			t.Fatal(e)
		}
		if PersistWALIndex(name) == nil {
			t.Fatal("accepted unheld index", size)
		}
	}
	locked()
}
