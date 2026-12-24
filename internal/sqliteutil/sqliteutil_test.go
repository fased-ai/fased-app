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

func TestStep8CheckpointWithPinnedReader(t *testing.T) {
	t.Run("retry", func(t *testing.T) { checkPinnedReader(t, false) })
	t.Run("close", func(t *testing.T) { checkPinnedReader(t, true) })
}

func checkPinnedReader(t *testing.T, closePinned bool) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "prefs.sqlite")
	db, err := Open(file, OpenOptions{BusyTimeoutMs: 25, RegisterForMaintenance: true, EnableIncrementalVacuum: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db != nil {
			UnregisterDB(db)
			_ = db.Close()
		}
	}()
	if _, err = db.Exec("CREATE TABLE prefs(rev INTEGER PRIMARY KEY, value TEXT); INSERT INTO prefs VALUES(1,'first')"); err != nil {
		t.Fatal(err)
	}
	ro, err := Open(file, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	tx, err := ro.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var val string
	if err = tx.QueryRow("SELECT value FROM prefs").Scan(&val); err != nil || val != "first" {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO prefs VALUES(2,'later')"); err != nil {
		t.Fatal(err)
	}
	if err = Maintain(ctx, db, file, MaintainOptions{}); err != nil {
		t.Fatal("passive maintenance", err)
	}
	if closePinned {
		if err = CloseWithCheckpoint(db, file); err == nil {
			t.Error("close reported success with a pinned reader")
		}
		if LookupRegisteredDB(file) != nil || db.Ping() == nil {
			t.Fatal("busy checkpoint prevented cleanup")
		}
		db = nil
	} else {
		if err = Maintain(ctx, db, file, MaintainOptions{ForceTruncate: true}); err == nil {
			t.Error("forced checkpoint reported success with a pinned reader")
		}
		if LookupRegisteredDB(file) != db {
			t.Fatal("lost registered writer")
		}
	}
	var visible int
	if err = tx.QueryRow("SELECT count(*) FROM prefs").Scan(&visible); err != nil || visible != 1 {
		t.Fatalf("snapshot changed: %v count=%d", err, visible)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err = ro.Close(); err != nil {
		t.Fatal(err)
	}
	if !closePinned {
		if err = Maintain(ctx, db, file, MaintainOptions{ForceTruncate: true}); err != nil {
			t.Fatal(err)
		}
		if info, e := os.Stat(file + "-wal"); e != nil && !os.IsNotExist(e) || e == nil && info.Size() != 0 {
			t.Fatal("retry did not drain WAL")
		}
		if err = CloseWithCheckpoint(db, file); err != nil {
			t.Fatal(err)
		}
		db = nil
		if LookupRegisteredDB(file) != nil {
			t.Fatal("stale registry entry")
		}
	}
	reopened, err := Open(file, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if err = reopened.QueryRow("SELECT value FROM prefs WHERE rev=2").Scan(&val); err != nil || val != "later" {
		t.Fatal("lost committed write across checkpoint retry")
	}
}

func TestSQLiteFileURIFromSlash(t *testing.T) {
	const dsnQuery = "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)"
	cases := []struct {
		name      string
		slashPath string
		rawQuery  string
		want      string
	}{
		{
			name:      "unix absolute path",
			slashPath: "/tmp/fased/core.sqlite",
			rawQuery:  dsnQuery,
			want:      "file:///tmp/fased/core.sqlite?" + dsnQuery,
		},
		{
			name:      "windows drive letter path",
			slashPath: "C:/Users/runneradmin/AppData/Roaming/fased-app/core.sqlite",
			rawQuery:  dsnQuery,
			want:      "file:///C:/Users/runneradmin/AppData/Roaming/fased-app/core.sqlite?" + dsnQuery,
		},
		{
			name:      "windows path with spaces and reserved characters",
			slashPath: "d:/dir with spaces/100%/a#b?c/core.sqlite",
			rawQuery:  "mode=ro&immutable=1",
			want:      "file:///d:/dir%20with%20spaces/100%25/a%23b%3Fc/core.sqlite?mode=ro&immutable=1",
		},
		{
			name:      "windows unc path",
			slashPath: "//server/share/core.sqlite",
			rawQuery:  "mode=rw",
			want:      "file:////server/share/core.sqlite?mode=rw",
		},
		{
			name:      "relative path",
			slashPath: "sub/core.sqlite",
			rawQuery:  "mode=rw",
			want:      "file:sub/core.sqlite?mode=rw",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FileURI(tc.slashPath, tc.rawQuery)
			if got != tc.want {
				t.Fatalf("FileURI(%q, %q) = %q, want %q", tc.slashPath, tc.rawQuery, got, tc.want)
			}
		})
	}
}

func TestF4OfflineCheckpointAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "live #1.sqlite")
	db, err := Open(path, OpenOptions{BusyTimeoutMs: 50})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE probe(value); INSERT INTO probe VALUES(42)"); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(dir, "copy.sqlite")
	if err = Snapshot(t.Context(), path, copyPath); err != nil {
		t.Fatal(err)
	}
	copyDB, err := Open(copyPath, OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	var value int
	if err = copyDB.QueryRow("SELECT value FROM probe").Scan(&value); err != nil || value != 42 {
		t.Fatal("live WAL omitted", err)
	}
	if err = Checkpoint(t.Context(), nil, path, true); err != nil {
		t.Fatal(err)
	}
	if wal, err := os.Stat(path + "-wal"); err != nil || wal.Size() != 0 {
		t.Fatal("offline checkpoint", err)
	}
	if err = db.Ping(); err != nil {
		t.Fatal(err)
	}
}
