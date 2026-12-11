package sqliteutil

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileURIAndOpenIncrementalVacuumAndRegistry(t *testing.T) {
	t.Parallel()
	uri := FileURI("/tmp/dir?1#2/test.sqlite", "mode=ro")
	if !strings.HasPrefix(uri, "file:///tmp/dir%3F1%232/test.sqlite?mode=ro") {
		t.Fatalf("unexpected FileURI: %q", uri)
	}

	dbPath := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := Open(dbPath, OpenOptions{
		Durability:              SynchronousNormal,
		CacheSizeKB:             -2000,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if LookupRegisteredDB(dbPath) != db {
		t.Fatal("expected DB registered in maintenance registry")
	}

	var mode int
	if err := db.QueryRow("PRAGMA auto_vacuum").Scan(&mode); err != nil || mode != 2 {
		t.Fatalf("expected auto_vacuum=2 (INCREMENTAL), got %d err=%v", mode, err)
	}
	var jLimit int64
	if err := db.QueryRow("PRAGMA journal_size_limit").Scan(&jLimit); err != nil || jLimit != DefaultJournalSizeLimit {
		t.Fatalf("expected journal_size_limit=%d, got %d err=%v", DefaultJournalSizeLimit, jLimit, err)
	}

	if _, err := db.Exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, body TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO items(id, body) VALUES (1, 'hello')`); err != nil {
		t.Fatal(err)
	}

	// Open concurrent read-only pool and verify reads work while writer is open.
	rdb, err := Open(dbPath, OpenOptions{
		ReadOnly:     true,
		CacheSizeKB:  -2000,
		MaxOpenConns: 2,
		MaxIdleConns: 1,
	})
	if err != nil {
		t.Fatalf("Open ReadOnly failed: %v", err)
	}
	var got string
	if err := rdb.QueryRow(`SELECT body FROM items WHERE id=1`).Scan(&got); err != nil || got != "hello" {
		t.Fatalf("RO query failed: got=%q err=%v", got, err)
	}
	if _, err := rdb.Exec(`INSERT INTO items(id, body) VALUES (2, 'denied')`); err == nil {
		t.Fatal("expected write on ReadOnly pool to fail")
	}
	_ = rdb.Close()

	if err := Maintain(context.Background(), db, dbPath, MaintainOptions{
		IncrementalPages: 100,
		RunOptimize:      true,
	}); err != nil {
		t.Fatalf("Maintain failed: %v", err)
	}
	if err := CloseWithCheckpoint(db, dbPath); err != nil {
		t.Fatalf("CloseWithCheckpoint failed: %v", err)
	}
	if LookupRegisteredDB(dbPath) != nil {
		t.Fatal("expected DB unregistered after CloseWithCheckpoint")
	}
	if info, err := os.Stat(dbPath); err != nil || info.Size() == 0 {
		t.Fatalf("expected valid sqlite file on disk, err=%v", err)
	}
}
