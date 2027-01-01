package sqliteutil

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Freeze the bytes of an idle fixture while its only connection still holds
// the WAL, then work exclusively on the unpublished cold copy.
func coldWAL(t testing.TB) (string, int64) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "writer.sqlite")
	db, err := Open(src, OpenOptions{MaxOpenConns: 1, Durability: SynchronousFull})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("PRAGMA wal_autocheckpoint=0; CREATE TABLE history(data BLOB); INSERT INTO history VALUES(zeroblob(8388608))"); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "cold.sqlite")
	var size int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(src + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if suffix == "-wal" {
			size = int64(len(b))
		}
		if err := os.WriteFile(dst+suffix, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dst, size
}

func BenchmarkColdWALCoverage(b *testing.B) {
	path, size := coldWAL(b)
	b.SetBytes(size)
	b.ReportAllocs()
	for b.Loop() {
		if err := CheckWALCoverage(path); err != nil {
			b.Fatal(err)
		}
	}
}

type cancelDuringWAL struct {
	context.Context
	checks int
	cancel context.CancelFunc
}

func (c *cancelDuringWAL) Err() error {
	c.checks++
	if c.checks == 3 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestColdWALCancel(t *testing.T) {
	path, _ := coldWAL(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	probe := &cancelDuringWAL{Context: ctx, cancel: cancel}
	if err := Checkpoint(probe, nil, path, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("late cancellation: %v", err)
	}
	if _, err := os.Stat(path + "-shm"); err != nil {
		t.Fatal("canceled scan opened SQLite", err)
	}
	if err := CheckWALCoverage(path); err != nil {
		t.Fatal(err)
	}
}

func TestWALWordOrder(t *testing.T) {
	var a, b [2]uint32
	// The byte-swapped words encode the same values in each SQLite format.
	addWALWords(&a, []byte{1, 2, 3, 4, 5, 6, 7, 8}, true)
	addWALWords(&b, []byte{4, 3, 2, 1, 8, 7, 6, 5}, false)
	if a != b || a != [2]uint32{0x01020304, 0x06080a0c} {
		t.Fatal("header word order")
	}
	addWALWords(&a, make([]byte, 16), true)
	addWALWords(&b, make([]byte, 16), false)
	if a != b || a != [2]uint32{0x141c242c, 0x212e3b48} {
		t.Fatalf("rolling words %x %x", a, b)
	}
}
