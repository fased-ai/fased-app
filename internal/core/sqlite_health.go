package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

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
	report := SQLiteHealthReport{Name: filepath.Base(dbPath)}
	info, err := os.Lstat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			report.QuickCheck = "missing"
		} else {
			report.QuickCheck = "stat-error"
		}
		return report
	}
	if !info.Mode().IsRegular() {
		report.QuickCheck = "non-regular"
		return report
	}
	report.Exists = true
	report.Bytes = info.Size()
	if walInfo, walErr := os.Lstat(dbPath + "-wal"); walErr == nil && walInfo.Mode().IsRegular() {
		report.WALBytes = walInfo.Size()
	}
	db, err := sql.Open("sqlite", sqliteFileURI(dbPath, "mode=ro&_pragma=busy_timeout(3000)"))
	if err != nil {
		report.QuickCheck = "open-error"
		return report
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := sqliteQuickCheck(ctx, db, report.Name); err != nil {
		report.QuickCheck = sanitizeDiagValue(err.Error(), 120)
		return report
	}
	report.QuickCheck = "ok"
	report.Healthy = true
	return report
}

// SnapshotSQLite creates a consistent standalone snapshot of srcPath at dstPath
// using SQLite VACUUM INTO (safe while Fased Core holds WAL readers/writers).
func SnapshotSQLite(ctx context.Context, srcPath, dstPath string) error {
	srcAbs, err := filepath.Abs(srcPath)
	if err != nil {
		return err
	}
	dstAbs, err := filepath.Abs(dstPath)
	if err != nil {
		return err
	}
	if strings.ContainsAny(dstAbs, "\x00\r\n") {
		return errors.New("invalid snapshot destination path")
	}
	info, err := os.Lstat(srcAbs)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("sqlite source must be a regular file")
	}
	if err := os.Remove(dstAbs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	db, err := sql.Open("sqlite", sqliteFileURI(srcAbs, "_pragma=busy_timeout(5000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dstAbs); err != nil {
		_ = os.Remove(dstAbs)
		return fmt.Errorf("snapshot %s failed: %w", filepath.Base(srcAbs), err)
	}
	if err := os.Chmod(dstAbs, 0600); err != nil {
		_ = os.Remove(dstAbs)
		return err
	}
	return nil
}

// sqliteQuickCheck runs SQLite's bounded integrity check (PRAGMA quick_check(1))
// at store startup so corrupted state surfaces explicitly before serving.
func sqliteQuickCheck(ctx context.Context, db *sql.DB, name string) error {
	if db == nil {
		return errors.New("sqlite database is nil")
	}
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&result); err != nil {
		return fmt.Errorf("%s integrity check failed: %w", name, err)
	}
	if !strings.EqualFold(strings.TrimSpace(result), "ok") {
		return fmt.Errorf("%s integrity check failed: %s", name, sanitizeDiagValue(result, 120))
	}
	return nil
}

// OptionalStateSQLitePaths returns the clean relative paths of optional Stage 1-6
// engine SQLite databases stored beneath the Core data directory (excluding secrets/keys).
func OptionalStateSQLitePaths() []string {
	return []string{
		"solana-tokens.sqlite",
		"marketdata/meta.sqlite",
		"integrations/decision.sqlite",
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
		"cex/cex.sqlite",
		"equities/equities.sqlite",
		"hub/hub.sqlite",
		"swarm/swarm.sqlite",
		"predictions/polymarket.sqlite",
	}
}

func isValidPartitionDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// IsMarketDataPartitionRelPath reports whether rel is a bulky marketdata candles/recorder partition SQLite DB.
func IsMarketDataPartitionRelPath(rel string) bool {
	return isMarketDataPartitionRelPath(rel)
}

func isMarketDataPartitionRelPath(rel string) bool {
	if !strings.HasPrefix(rel, "marketdata/") || !strings.HasSuffix(rel, ".sqlite") {
		return false
	}
	base := strings.TrimPrefix(rel, "marketdata/")
	if strings.Contains(base, "/") || strings.Contains(base, "\\") {
		return false
	}
	stem := strings.TrimSuffix(base, ".sqlite")
	if strings.HasPrefix(stem, "candles_") {
		// candles_YYYY_MM.sqlite
		parts := strings.Split(strings.TrimPrefix(stem, "candles_"), "_")
		return len(parts) == 2 && len(parts[0]) == 4 && len(parts[1]) == 2 &&
			isValidPartitionDigits(parts[0]) && isValidPartitionDigits(parts[1])
	}
	if strings.HasPrefix(stem, "recorder_") {
		// recorder_YYYY_MM_DD.sqlite
		parts := strings.Split(strings.TrimPrefix(stem, "recorder_"), "_")
		return len(parts) == 3 && len(parts[0]) == 4 && len(parts[1]) == 2 && len(parts[2]) == 2 &&
			isValidPartitionDigits(parts[0]) && isValidPartitionDigits(parts[1]) && isValidPartitionDigits(parts[2])
	}
	return false
}

// IsAllowedOptionalStateSQLitePath reports whether rel is an allowed optional
// engine SQLite path (including dynamic marketdata candle/recorder partitions).
func IsAllowedOptionalStateSQLitePath(rel string) bool {
	for _, p := range OptionalStateSQLitePaths() {
		if rel == p {
			return true
		}
	}
	return isMarketDataPartitionRelPath(rel)
}

// DiscoverOptionalStateSQLitePaths returns all static optional engine SQLite paths
// plus any existing regular marketdata candle/recorder partition SQLite files.
func DiscoverOptionalStateSQLitePaths(dataDir string) []string {
	out := OptionalStateSQLitePaths()
	if strings.TrimSpace(dataDir) == "" {
		return out
	}
	mdDir := filepath.Join(dataDir, "marketdata")
	entries, err := os.ReadDir(mdDir)
	if err != nil {
		return out
	}
	var dynamic []string
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		rel := "marketdata/" + ent.Name()
		if !isMarketDataPartitionRelPath(rel) {
			continue
		}
		info, sErr := os.Lstat(filepath.Join(mdDir, ent.Name()))
		if sErr != nil || !info.Mode().IsRegular() {
			continue
		}
		dynamic = append(dynamic, rel)
	}
	sort.Strings(dynamic)
	return append(out, dynamic...)
}

const walTruncateThresholdBytes = 4 * 1024 * 1024

func checkpointSQLiteDB(ctx context.Context, db *sql.DB, dbPath string) error {
	return sqliteutil.Maintain(ctx, db, dbPath, sqliteutil.MaintainOptions{
		IncrementalPages: sqliteutil.DefaultIncrementalPages,
		RunOptimize:      true,
	})
}

func checkpointSQLiteDBShutdown(ctx context.Context, db *sql.DB, dbPath string) error {
	return sqliteutil.Maintain(ctx, db, dbPath, sqliteutil.MaintainOptions{
		IncrementalPages: sqliteutil.DefaultIncrementalPages,
		ForceTruncate:    true,
	})
}

func checkpointSQLitePath(ctx context.Context, dbPath string, forceTruncate bool) error {
	// Prefer the active in-process handle when registered to avoid transient sql.Open lock fights.
	if live := sqliteutil.LookupRegisteredDB(dbPath); live != nil {
		return sqliteutil.Maintain(ctx, live, dbPath, sqliteutil.MaintainOptions{
			IncrementalPages: sqliteutil.DefaultIncrementalPages,
			ForceTruncate:    forceTruncate,
			RunOptimize:      !forceTruncate,
		})
	}
	info, err := os.Lstat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	// Avoid opening a duplicate transient sql.DB pool when no non-empty WAL sidecar exists.
	walInfo, walErr := os.Lstat(dbPath + "-wal")
	if walErr != nil || !walInfo.Mode().IsRegular() || walInfo.Size() == 0 {
		return nil
	}
	db, err := sql.Open("sqlite", sqliteFileURI(dbPath, "_pragma=busy_timeout(3000)"))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	return sqliteutil.Maintain(ctx, db, dbPath, sqliteutil.MaintainOptions{
		ForceTruncate: forceTruncate,
	})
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
	var firstErr error
	if s.db != nil {
		corePath := ""
		if s.dir != "" {
			corePath = filepath.Join(s.dir, "core.sqlite")
		}
		var err error
		if forceTruncate {
			err = checkpointSQLiteDBShutdown(ctx, s.db, corePath)
		} else {
			err = checkpointSQLiteDB(ctx, s.db, corePath)
		}
		if err != nil {
			firstErr = err
		}
	}
	s.agentV2Mu.Lock()
	v2 := s.agentV2
	s.agentV2Mu.Unlock()
	if v2 != nil && v2.db != nil {
		agentsPath := ""
		if s.dir != "" {
			agentsPath = filepath.Join(s.dir, "agents.sqlite")
		}
		var err error
		if forceTruncate {
			err = checkpointSQLiteDBShutdown(ctx, v2.db, agentsPath)
		} else {
			err = checkpointSQLiteDB(ctx, v2.db, agentsPath)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.dir != "" {
		for _, rel := range DiscoverOptionalStateSQLitePaths(s.dir) {
			if err := checkpointSQLitePath(ctx, filepath.Join(s.dir, filepath.FromSlash(rel)), forceTruncate); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}
