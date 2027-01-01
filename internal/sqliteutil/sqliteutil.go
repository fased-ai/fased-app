package sqliteutil

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	DefaultBusyTimeoutMs     = 5000
	DefaultJournalSizeLimit  = 8 * 1024 * 1024  // 8 MiB WAL cap
	DefaultMmapBytes         = 64 * 1024 * 1024 // 64 MiB
	DefaultCacheSizeKB       = -4000            // ~4 MiB
	SafeAutoVacuumMaxBytes   = 64 * 1024 * 1024 // Skip startup VACUUM on DBs >= 64 MiB
	DefaultIncrementalPages  = 200
	WALTruncateThresholdSize = 4 * 1024 * 1024
)

type Durability string

const (
	SynchronousFull   Durability = "FULL"
	SynchronousNormal Durability = "NORMAL"
)

// OpenOptions controls SQLite connection pragmas, pool sizes, and safe auto-vacuum migration.
type OpenOptions struct {
	Durability              Durability
	ReadOnly                bool
	BusyTimeoutMs           int
	CacheSizeKB             int
	MmapBytes               int64
	JournalSizeLimit        int64
	MaxOpenConns            int
	MaxIdleConns            int
	EnableIncrementalVacuum bool
	RegisterForMaintenance  bool
}

// FileURI constructs a cross-platform SQLite file:// URI safe on Windows drive letters
// (e.g. C:\path -> file:///C:/path) and POSIX paths containing '?' or '#'.
func FileURI(path string, rawQuery string) string {
	slashPath := filepath.ToSlash(path)
	// Use a path instead of an authority for drive letters, UNC shares and
	// relative files. Escape the path exactly once, leaving SQLite options intact.
	if len(slashPath) >= 2 && slashPath[1] == ':' && ((slashPath[0] >= 'A' && slashPath[0] <= 'Z') || (slashPath[0] >= 'a' && slashPath[0] <= 'z')) {
		slashPath = "/" + slashPath
	}
	u := url.URL{Scheme: "file", Path: slashPath, RawQuery: rawQuery, OmitHost: !strings.HasPrefix(slashPath, "/")}
	return u.String()
}

// Open initializes a SQLite database handle with standardized WAL, busy_timeout,
// foreign_keys, temp_store, journal_size_limit, cache_size, and safe incremental auto_vacuum.
func Open(path string, opts OpenOptions) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("sqlite path required")
	}
	busyMs := opts.BusyTimeoutMs
	if busyMs <= 0 {
		busyMs = DefaultBusyTimeoutMs
	}
	cacheKB := opts.CacheSizeKB
	if cacheKB == 0 {
		cacheKB = DefaultCacheSizeKB
	}
	mmapBytes := opts.MmapBytes
	if mmapBytes == 0 {
		mmapBytes = DefaultMmapBytes
	}
	journalLimit := opts.JournalSizeLimit
	if journalLimit <= 0 {
		journalLimit = DefaultJournalSizeLimit
	}
	dur := opts.Durability
	if dur == "" {
		dur = SynchronousNormal
	}

	var q []string
	if opts.ReadOnly {
		q = append(q,
			"mode=ro",
			"_pragma=query_only(1)",
			fmt.Sprintf("_pragma=busy_timeout(%d)", busyMs),
			fmt.Sprintf("_pragma=cache_size(%d)", cacheKB),
			"_pragma=temp_store(MEMORY)",
		)
	} else {
		q = append(q,
			fmt.Sprintf("_pragma=busy_timeout(%d)", busyMs),
			"_pragma=journal_mode(WAL)",
			fmt.Sprintf("_pragma=synchronous(%s)", dur),
			"_pragma=foreign_keys(ON)",
			fmt.Sprintf("_pragma=cache_size(%d)", cacheKB),
			"_pragma=temp_store(MEMORY)",
			fmt.Sprintf("_pragma=journal_size_limit(%d)", journalLimit),
		)
	}
	if mmapBytes > 0 {
		q = append(q, fmt.Sprintf("_pragma=mmap_size(%d)", mmapBytes))
	}

	db, err := sql.Open("sqlite", FileURI(path, strings.Join(q, "&")))
	if err != nil {
		return nil, err
	}
	if opts.ReadOnly {
		maxOpen := opts.MaxOpenConns
		if maxOpen <= 0 {
			maxOpen = 4
		}
		maxIdle := opts.MaxIdleConns
		if maxIdle <= 0 || maxIdle > maxOpen {
			maxIdle = min(2, maxOpen)
		}
		db.SetMaxOpenConns(maxOpen)
		db.SetMaxIdleConns(maxIdle)
	} else {
		maxOpen := opts.MaxOpenConns
		if maxOpen <= 0 {
			maxOpen = 1
		}
		db.SetMaxOpenConns(maxOpen)
		if opts.MaxIdleConns > 0 {
			db.SetMaxIdleConns(min(opts.MaxIdleConns, maxOpen))
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}

	if !opts.ReadOnly && opts.EnableIncrementalVacuum {
		_ = EnsureIncrementalVacuum(ctx, db, path, SafeAutoVacuumMaxBytes)
	}
	if !opts.ReadOnly && opts.RegisterForMaintenance {
		RegisterDB(path, db)
	}
	return db, nil
}

// EnsureIncrementalVacuum enables PRAGMA auto_vacuum=INCREMENTAL (2) on writable DBs.
// When an existing DB has auto_vacuum=0 (NONE), it runs the one-time VACUUM migration
// ONLY when the file is smaller than maxVacuumBytes (default 64 MiB) so large live DBs
// never stall startup.
func EnsureIncrementalVacuum(ctx context.Context, db *sql.DB, dbPath string, maxVacuumBytes int64) error {
	if db == nil {
		return nil
	}
	if maxVacuumBytes <= 0 {
		maxVacuumBytes = SafeAutoVacuumMaxBytes
	}
	var mode int
	if err := db.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		return err
	}
	if mode == 2 {
		return nil
	}
	var fileSize int64
	if info, err := os.Stat(dbPath); err == nil {
		fileSize = info.Size()
	}
	if fileSize >= maxVacuumBytes {
		return nil
	}
	if _, err := db.ExecContext(ctx, "PRAGMA auto_vacuum=INCREMENTAL;"); err != nil {
		return err
	}
	// SQLite requires VACUUM to apply an auto_vacuum mode change on an already-initialized file.
	if fileSize > 0 {
		if _, err := db.ExecContext(ctx, "VACUUM;"); err != nil {
			return err
		}
	}
	return nil
}

// MaintainOptions controls periodic or shutdown SQLite maintenance.
type MaintainOptions struct {
	IncrementalPages int
	ForceTruncate    bool
	RunOptimize      bool
}

// Maintain runs bounded incremental_vacuum, WAL checkpoint (upgrading to TRUNCATE when
// the WAL sidecar reaches 4 MiB or ForceTruncate is set), and optional PRAGMA optimize.
func Maintain(ctx context.Context, db *sql.DB, dbPath string, opts MaintainOptions) error {
	if db == nil {
		return nil
	}
	pages := opts.IncrementalPages
	if pages > 0 {
		_, _ = db.ExecContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", pages))
	}
	mode := "PASSIVE"
	if opts.ForceTruncate {
		mode = "TRUNCATE"
	} else if dbPath != "" {
		if walInfo, err := os.Lstat(dbPath + "-wal"); err == nil && walInfo.Mode().IsRegular() && walInfo.Size() >= WALTruncateThresholdSize {
			mode = "TRUNCATE"
		}
	}
	var busy, logPages, checkpointed int
	err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint("+mode+")").Scan(&busy, &logPages, &checkpointed)
	// A blocked TRUNCATE returns a result row, even when the SQL call succeeded.
	if err == nil && mode == "TRUNCATE" && busy != 0 {
		return fmt.Errorf("sqlite WAL truncate busy (%d of %d pages checkpointed)", checkpointed, logPages)
	}
	if opts.RunOptimize && err == nil {
		_, _ = db.ExecContext(ctx, "PRAGMA optimize")
	}
	return err
}

// In-process registry mapping canonical DB file paths to live writable *sql.DB handles
// so periodic WAL checkpoints and clean shutdown reuse active handles instead of fighting
// locks with transient sql.Open connections.
var (
	regMu sync.RWMutex
	regDB = map[string]*sql.DB{}
)

func canonicalRegPath(path string) string {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return ""
	}
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	return filepath.Clean(clean)
}

// RegisterDB registers a live writable SQLite handle for in-process maintenance.
func RegisterDB(path string, db *sql.DB) {
	key := canonicalRegPath(path)
	if key == "" || db == nil {
		return
	}
	regMu.Lock()
	regDB[key] = db
	regMu.Unlock()
}

// UnregisterDB removes a handle from the in-process maintenance registry.
func UnregisterDB(db *sql.DB) {
	if db == nil {
		return
	}
	regMu.Lock()
	for k, v := range regDB {
		if v == db {
			delete(regDB, k)
		}
	}
	regMu.Unlock()
}

// LookupRegisteredDB returns the active in-process handle for path, if registered.
func LookupRegisteredDB(path string) *sql.DB {
	key := canonicalRegPath(path)
	if key == "" {
		return nil
	}
	regMu.RLock()
	db := regDB[key]
	regMu.RUnlock()
	return db
}

// CloseWithCheckpoint checkpoints WAL cleanly, unregisters db, and closes it.
func CloseWithCheckpoint(db *sql.DB, dbPath string) error {
	if db == nil {
		return nil
	}
	UnregisterDB(db)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	cpErr := Maintain(ctx, db, dbPath, MaintainOptions{ForceTruncate: true})
	cancel()
	return errors.Join(cpErr, db.Close())
}

// QuickCheck runs one bounded integrity check without changing the database.
func QuickCheck(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return errors.New("sqlite database is nil")
	}
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&result); err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(result), "ok") {
		return errors.New(result)
	}
	return nil
}

// Snapshot uses a read-only source connection. VACUUM INTO needs a writable
// destination, so query_only cannot be used on this connection.
func Snapshot(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dest, err := os.Lstat(dst); err == nil {
		source, e := os.Stat(src)
		if e != nil {
			return e
		}
		if !dest.Mode().IsRegular() || os.SameFile(source, dest) {
			return errors.New("invalid snapshot destination")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	db, err := sql.Open("sqlite", FileURI(src, "mode=ro&_pragma=busy_timeout(5000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".snapshot-*")
	if err != nil {
		return err
	}
	path := tmp.Name()
	defer os.Remove(path)
	if err = tmp.Close(); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return os.Rename(path, dst)
}

// Checkpoint borrows live handles without closing them. Periodic maintenance
// is limited to registered or caller-owned handles. Only exclusive shutdown
// and restore may open a cold database with a nonempty WAL.
func Checkpoint(ctx context.Context, db *sql.DB, path string, shutdown bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if db == nil {
		db = LookupRegisteredDB(path)
	}
	if db != nil {
		return Maintain(ctx, db, path, MaintainOptions{
			IncrementalPages: DefaultIncrementalPages,
			ForceTruncate:    shutdown,
			RunOptimize:      !shutdown,
		})
	}
	// A registry miss does not establish exclusive access. SQLite may
	// rebuild or delete damaged sidecars even during passive maintenance.
	if !shutdown {
		return nil
	}
	if err := CheckWALCoverageContext(ctx, path); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("cannot verify SQLite WAL before offline checkpoint")
	}
	for _, file := range []string{path, path + "-wal"} {
		info, err := os.Lstat(file)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("non-regular SQLite database or WAL")
		}
		if file != path && info.Size() == 0 {
			return nil
		}
	}
	db, err := sql.Open("sqlite", FileURI(path, "mode=rw&_pragma=busy_timeout(3000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	return Maintain(ctx, db, path, MaintainOptions{ForceTruncate: shutdown})
}

// PrepareSnapshot updates a verified, private staging copy and flushes all
// changes into the database file that will be installed without its sidecars.
func PrepareSnapshot(ctx context.Context, path string, prepare func(context.Context, *sql.Tx) error) (err error) {
	db, err := sql.Open("sqlite", FileURI(path, "mode=rw&_pragma=synchronous(FULL)"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err = prepare(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return Checkpoint(ctx, db, path, true)
}

// InitSingleton seeds a control only when its table is new. A lost row in
// an existing database must never reset a stop to the initial clear state.
func InitSingleton(ctx context.Context, db *sql.DB, table, schema string, args ...any) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	present, err := HasTable(ctx, tx, table)
	if err != nil {
		return err
	}
	if !present {
		if _, err = tx.ExecContext(ctx, schema, args...); err != nil {
			return err
		}
	}
	var id int
	if err = tx.QueryRowContext(ctx, `SELECT id FROM "`+strings.ReplaceAll(table, `"`, `""`)+`" WHERE id=1`).Scan(&id); err != nil {
		return fmt.Errorf("%s control unavailable: %w", table, err)
	}
	return tx.Commit()
}

// Older snapshots may predate an optional table. A failed query or update on
// a table that exists must abort the restore.
func HasTable(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", name).Scan(&exists)
	return exists, err
}

func ExecIfPresent(ctx context.Context, tx *sql.Tx, table, query string) error {
	if ok, err := HasTable(ctx, tx, table); err != nil || !ok {
		return err
	}
	_, err := tx.ExecContext(ctx, query)
	return err
}

// NoRows checks an owner-supplied EXISTS query without starting a cold engine.
// Only a never-created database is idle by default. Failed reads defer restart.
func NoRows(ctx context.Context, path, query string) bool {
	db := LookupRegisteredDB(path)
	if db == nil {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return true
		}
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		db, err = Open(path, OpenOptions{ReadOnly: true})
		if err != nil {
			return false
		}
		defer db.Close()
	}
	var busy bool
	return db.QueryRowContext(ctx, query).Scan(&busy) == nil && !busy
}
