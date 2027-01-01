package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

var financialSQLitePaths = []string{"agents.sqlite", "tasks/tasks.sqlite", "automation/automation.sqlite", "trade/trade.sqlite", "desk/desk.sqlite", "predictions/polymarket.sqlite", "hyperliquid/orders.sqlite"}

// Only call after taking the instance lock, before opening any services.
// Even a read-only first SQLite connection can rebuild a damaged index.
// Core owner setup and the signer use their own independent locks.
func CheckColdFinancialWAL(ctx context.Context, dir string) error {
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

func FinancialPaths() []string { return append([]string(nil), financialSQLitePaths...) }

// ConfigureCoreSync probes the filesystem using the held instance lock.
func (l *InstanceLock) ConfigureCoreSync() { sqliteutil.ConfigureCoreSync(l.file) }
