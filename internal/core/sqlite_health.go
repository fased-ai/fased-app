package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// SQLiteHealthReport summarizes bounded read-only diagnostics for a single
// SQLite state database without exposing any stored records or credentials.
type SQLiteHealthReport struct {
	Name       string `json:"name"`
	Exists     bool   `json:"exists"`
	Bytes      int64  `json:"bytes"`
	WALBytes   int64  `json:"walBytes"`
	QuickCheck string `json:"quickCheck"`
	Healthy    bool   `json:"healthy"`
}

// InspectSQLiteHealth inspects a SQLite database file and runs PRAGMA quick_check(1).
func InspectSQLiteHealth(ctx context.Context, dbPath string) SQLiteHealthReport {
	var lockPath string
	if filepath.Base(dbPath) == "custody.sqlite" {
		lockPath = filepath.Join(filepath.Dir(dbPath), "signer.lock")
	}
	return inspectSQLiteHealth(ctx, dbPath, lockPath)
}

func inspectSQLiteHealth(ctx context.Context, dbPath, lockPath string) SQLiteHealthReport {
	report := SQLiteHealthReport{Name: filepath.Base(dbPath)}
	if (report.Name == "core.sqlite" || report.Name == "custody.sqlite") && backup.CheckRestoreComplete(dbPath) != nil {
		report.Exists = true
		report.QuickCheck = "interrupted-restore"
		return report
	}
	if lockPath != "" {
		lock, err := lockIndexedWAL(ctx, dbPath, lockPath)
		if err != nil {
			report.Exists = true
			report.QuickCheck = "unverified-wal"
			return report
		}
		if lock != nil {
			defer lock.Close()
		}
	}
	info, err := os.Lstat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			report.QuickCheck = "missing"
		} else {
			report.QuickCheck = "stat-error"
		}
		return report
	}
	report.Exists = true
	if !info.Mode().IsRegular() {
		report.QuickCheck = "non-regular"
		return report
	}
	report.Bytes = info.Size()
	if walInfo, walErr := os.Lstat(dbPath + "-wal"); walErr == nil && walInfo.Mode().IsRegular() {
		report.WALBytes = walInfo.Size()
	}
	if ctx.Err() != nil {
		report.QuickCheck = ctx.Err().Error()
		return report
	}
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{ReadOnly: true, MaxOpenConns: 1, BusyTimeoutMs: 3000})
	if err != nil {
		report.QuickCheck = "open-error"
		return report
	}
	defer db.Close()
	if err := sqliteQuickCheck(ctx, db, report.Name); err != nil {
		report.QuickCheck = err.Error()
		return report
	}
	report.QuickCheck = "ok"
	report.Healthy = true
	return report
}

// InspectStateSQLiteHealth keeps both doctors on the same inventory. Only
// absent optional stores are omitted. Custody remains a separate CLI check.
func InspectStateSQLiteHealth(ctx context.Context, dir string) []SQLiteHealthReport {
	return inspectStateSQLiteHealth(ctx, dir, nil)
}

// withMarketInspection holds the service slot through the synchronous read,
// excluding construction and detach. A CLI cannot borrow another process's
// handles or distinguish a warm partition from an unopened crash copy.
func (s *Store) withMarketInspection(ctx context.Context, path string, inspect func() error) error {
	if s != nil {
		s.marketData.mu.Lock()
		defer s.marketData.mu.Unlock()
		if s.closing.Load() {
			return errors.New("market inspection unavailable")
		}
		if svc := s.marketData.current.Load(); svc != nil {
			return svc.WithPartitionInspection(ctx, path, inspect)
		}
	}
	if _, err := os.Lstat(path + "-shm"); !errors.Is(err, os.ErrNotExist) {
		return errors.New("unverified SQLite WAL, inspect with the owning market service or stop Core first")
	}
	return inspect()
}

func (owner *Store) inspectMarketPartition(ctx context.Context, path string) (report SQLiteHealthReport) {
	err := owner.withMarketInspection(ctx, path, func() error {
		report = InspectSQLiteHealth(ctx, path)
		return nil
	})
	if err != nil {
		report = SQLiteHealthReport{Exists: true, QuickCheck: "unverified-wal"}
	}
	return report
}

// The separate CLI cannot borrow a live partition. Only Core discovers paths
// and holds the inspection lease. Never accept a filename from the caller.
func (s *Store) inspectMarketPartitions(ctx context.Context) []SQLiteHealthReport {
	var reports []SQLiteHealthReport
	for _, rel := range DiscoverOptionalStateSQLitePaths(s.dir) {
		if ctx.Err() != nil {
			break
		}
		if !isMarketDataPartitionRelPath(rel) {
			continue
		}
		path := filepath.Join(s.dir, filepath.FromSlash(rel))
		if _, err := os.Lstat(path + "-shm"); err != nil {
			continue
		}
		report := s.inspectMarketPartition(ctx, path)
		report.Name = rel
		reports = append(reports, report)
	}
	return reports
}

func inspectStateSQLiteHealth(ctx context.Context, dir string, owner *Store) []SQLiteHealthReport {
	var reports []SQLiteHealthReport
	offline := sqliteutil.LookupRegisteredDB(filepath.Join(dir, "core.sqlite")) == nil && owner == nil
	for _, rel := range append([]string{"core.sqlite", "agents.sqlite"}, DiscoverOptionalStateSQLitePaths(dir)...) {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		var report SQLiteHealthReport
		if isMarketDataPartitionRelPath(rel) && !offline {
			report = owner.inspectMarketPartition(ctx, path)
		} else {
			var lockPath string
			if offline && (slices.Contains(financialSQLitePaths, rel) || isMarketDataPartitionRelPath(rel)) && sqliteutil.LookupRegisteredDB(path) == nil {
				lockPath = filepath.Join(dir, "instance.lock")
			}
			report = inspectSQLiteHealth(ctx, path, lockPath)
		}
		if report.QuickCheck == "missing" && rel != "core.sqlite" && rel != "agents.sqlite" {
			continue
		}
		if rel == "core.sqlite" && report.QuickCheck == "interrupted-restore" {
			return []SQLiteHealthReport{report}
		}
		report.Name = rel
		reports = append(reports, report)
	}
	return reports
}

// A read-only SQLite connection can rebuild a damaged index. Only inspect
// raw sidecars under the corresponding offline owner's lock. A running
// owner continues to use SQLite's normal online read and snapshot paths.
func lockIndexedWAL(ctx context.Context, path, lockPath string) (*InstanceLock, error) {
	if _, err := os.Lstat(path + "-shm"); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	unverified := errors.New("unverified SQLite WAL, preserve the database and sidecars for recovery")
	if info, err := os.Lstat(lockPath); err != nil || !info.Mode().IsRegular() {
		return nil, unverified
	}
	lock, err := LockInstance(lockPath)
	if errors.Is(err, errInstanceOwned) {
		if isMarketDataPartitionRelPath("marketdata/" + filepath.Base(path)) {
			return nil, unverified
		}
		return nil, nil
	}
	if err != nil {
		return nil, unverified
	}
	if info, e := os.Lstat(path); e != nil || !info.Mode().IsRegular() || ctx.Err() != nil || sqliteutil.CheckWALCoverageContext(ctx, path) != nil {
		lock.Close()
		return nil, unverified
	}
	return lock, nil
}

// SnapshotSQLite rejects aliases before staging a private standalone copy.
func SnapshotSQLite(ctx context.Context, srcPath, dstPath string) error {
	if strings.ContainsAny(srcPath+dstPath, "\x00\r\n") || dstPath == "" ||
		strings.HasSuffix(dstPath, "-wal") || strings.HasSuffix(dstPath, "-shm") || strings.HasSuffix(dstPath, "-journal") {
		return errors.New("invalid snapshot path")
	}
	src, err := os.Lstat(srcPath)
	if err != nil {
		return err
	}
	if !src.Mode().IsRegular() {
		return errors.New("sqlite source must be a regular file")
	}
	if filepath.Base(srcPath) == "custody.sqlite" {
		lock, err := lockIndexedWAL(ctx, srcPath, filepath.Join(filepath.Dir(srcPath), "signer.lock"))
		if err != nil {
			return err
		}
		if lock != nil {
			defer lock.Close()
		}
	}
	if name := filepath.Base(srcPath); name == "core.sqlite" || name == "custody.sqlite" {
		if err := backup.CheckRestoreComplete(srcPath); err != nil {
			return err
		}
	}
	if err = sqliteutil.Snapshot(ctx, srcPath, dstPath); err != nil {
		return fmt.Errorf("snapshot %s failed: %w", filepath.Base(srcPath), err)
	}
	return nil
}

// Core owns diagnostic labels and redaction for startup and doctor reports.
func sqliteQuickCheck(ctx context.Context, db *sql.DB, name string) error {
	if err := sqliteutil.QuickCheck(ctx, db); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s integrity check failed", filepath.Base(name))
	}
	return nil
}

// OptionalStateSQLitePaths returns the clean relative paths of optional Stage 1-6
// engine SQLite databases stored beneath the Core data directory (excluding secrets/keys).
func OptionalStateSQLitePaths() []string {
	return []string{
		"solana-tokens.sqlite",
		"marketdata/meta.sqlite",
		"integrations/mcpclient.sqlite",
		"worldintel/intel.sqlite",
		"automation/automation.sqlite",
		"tasks/tasks.sqlite",
		"mining/mining.sqlite",
		"mining/prices.sqlite",
		"quantlab/lab.sqlite",
		"desk/desk.sqlite",
		"trade/trade.sqlite",
		"hyperliquid/orders.sqlite",
		"hub/hub.sqlite",
		"predictions/polymarket.sqlite",
	}
}

func isMarketDataPartitionRelPath(rel string) bool {
	name, ok := strings.CutPrefix(rel, "marketdata/")
	if !ok {
		return false
	}
	var layout string
	switch {
	case strings.HasPrefix(name, "candles_"):
		layout = "candles_2006_01.sqlite"
	case strings.HasPrefix(name, "recorder_"):
		layout = "recorder_2006_01_02.sqlite"
	default:
		return false
	}
	_, err := time.Parse(layout, name)
	return err == nil
}

// IsAllowedOptionalStateSQLitePath reports whether rel is an allowed optional
// engine SQLite path (including dynamic marketdata candle/recorder partitions).
func IsAllowedOptionalStateSQLitePath(rel string) bool {
	return slices.Contains(OptionalStateSQLitePaths(), rel) || isMarketDataPartitionRelPath(rel)
}

// DiscoverOptionalStateSQLitePaths returns all static optional engine SQLite paths
// plus any existing regular marketdata candle/recorder partition SQLite files.
func DiscoverOptionalStateSQLitePaths(dataDir string) []string {
	out := OptionalStateSQLitePaths()
	if strings.TrimSpace(dataDir) == "" {
		return out
	}
	mdDir := filepath.Join(dataDir, "marketdata")
	info, err := os.Lstat(mdDir)
	if err != nil || !info.IsDir() {
		return out
	}
	entries, _ := os.ReadDir(mdDir) // already ordered by file name
	for _, entry := range entries {
		rel := "marketdata/" + entry.Name()
		if isMarketDataPartitionRelPath(rel) {
			if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
				out = append(out, rel)
			}
		}
	}
	return out
}

var financialSQLitePaths = []string{"agents.sqlite", "tasks/tasks.sqlite", "automation/automation.sqlite", "trade/trade.sqlite", "desk/desk.sqlite", "predictions/polymarket.sqlite", "hyperliquid/orders.sqlite"}

// Only call after taking the instance lock, before opening any services.
// Even a read-only first SQLite connection can rebuild a damaged index.
// Core owner setup and the signer use their own independent locks.
func checkColdFinancialWAL(ctx context.Context, dir string) error {
	for _, name := range financialSQLitePaths {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, filepath.FromSlash(name))
		if parent := filepath.Dir(path); parent != filepath.Clean(dir) {
			info, err := os.Lstat(parent)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || !info.IsDir() {
				return fmt.Errorf("invalid financial database directory for %s", filepath.Base(path))
			}
		}
		if sqliteutil.LookupRegisteredDB(path) != nil {
			return errors.New("financial database already open")
		}
		if info, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("incomplete financial database %s", filepath.Base(path))
				}
			}
			continue
		} else if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("invalid financial database %s", filepath.Base(path))
		}
		if err := sqliteutil.CheckWALCoverageContext(ctx, path); err != nil {
			return fmt.Errorf("unverified SQLite WAL for %s, preserve the database and sidecars for recovery", filepath.Base(path))
		}
	}
	return nil
}

// CheckpointWAL performs periodic WAL checkpointing + bounded incremental_vacuum + PRAGMA optimize
// on core.sqlite, agents.sqlite (when initialized), and all optional engine SQLite stores (reusing
// active in-process handles whenever open).
func (s *Store) CheckpointWAL(ctx context.Context) error {
	return s.checkpointWALMode(ctx, false)
}

// CheckpointWALOnShutdown flushes WAL sidecars with TRUNCATE mode cleanly prior to Store.Close().
func (s *Store) CheckpointWALOnShutdown(ctx context.Context) error {
	return s.checkpointWALMode(ctx, true)
}

func (s *Store) checkpointWALMode(ctx context.Context, forceTruncate bool) error {
	if s == nil {
		return nil
	}
	if s.restorePending.Load() || !s.maintenance.TryRLock() {
		return errRestoreBusy
	}
	defer s.maintenance.RUnlock()
	var first error
	run := func(db *sql.DB, rel string) {
		path := ""
		if s.dir != "" {
			path = filepath.Join(s.dir, filepath.FromSlash(rel))
		}
		if err := sqliteutil.Checkpoint(ctx, db, path, forceTruncate); err != nil && first == nil {
			first = err
		}
	}
	if s.db != nil {
		run(s.db, "core.sqlite")
	}
	if agent := s.agentV2.current.Load(); agent != nil && agent.DB != nil {
		run(agent.DB, "agents.sqlite")
	}
	if s.dir != "" && ctx.Err() == nil {
		for _, rel := range DiscoverOptionalStateSQLitePaths(s.dir) {
			run(nil, rel)
		}
	}
	if first != nil {
		return first
	}
	return ctx.Err()
}

// Only called with the maintenance lock held and producers stopped. A busy
// checkpoint is a refusal, not evidence that the previous WAL is disposable.
func checkRestoreReaders(ctx context.Context, dir string, names []string) error {
	for _, name := range names {
		if name != "core.sqlite" && name != "agents.sqlite" && !IsAllowedOptionalStateSQLitePath(name) {
			continue
		}
		if err := sqliteutil.Checkpoint(ctx, nil, filepath.Join(dir, filepath.FromSlash(name)), true); err != nil {
			return fmt.Errorf("checkpoint %s: %w", name, err)
		}
	}
	return nil
}
