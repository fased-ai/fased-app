package marketdata

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// WithPartitionInspection protects one existing partition for a synchronous
// diagnostic or snapshot. inspect must close its own SQLite connections before
// returning and must not reenter the partition store. The caller owns the
// service lifetime and must exclude replacement of the data directory.
func (s *Service) WithPartitionInspection(ctx context.Context, path string, inspect func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s == nil || s.store == nil || inspect == nil {
		return errors.New("partition inspection unavailable")
	}
	st := s.store
	dir, err := filepath.Abs(st.dir)
	if err != nil || !filepath.IsAbs(path) || path != filepath.Clean(path) || filepath.Dir(path) != dir {
		return errors.New("invalid partition path")
	}
	name := filepath.Base(path)
	pool, layout, keyLayout := &st.partitions, "candles_2006_01.sqlite", "2006_01"
	date, err := time.Parse(layout, name)
	if err != nil {
		pool, layout, keyLayout = &st.recPartitions, "recorder_2006_01_02.sqlite", "2006_01_02"
		date, err = time.Parse(layout, name)
	}
	if err != nil || date.Format(layout) != name {
		return errors.New("invalid partition name")
	}

	// Wait for racing openers and LRU closes before deciding whether any
	// SQLite handle owns the sidecars. Never open a live SHM descriptor.
	st.partitionIO.Lock()
	release := st.partitionIO.Unlock
	defer func() { release() }()
	if err := ctx.Err(); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.New("invalid partition directory")
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("invalid partition file")
	}
	st.mu.Lock()
	h := (*pool)[date.Format(keyLayout)]
	if st.closed || h != nil && (h.closing || h.db == nil) {
		st.mu.Unlock()
		return errors.New("partition unavailable")
	}
	if h != nil {
		h.refs++
	}
	st.mu.Unlock()
	if h != nil {
		release = func() { st.releasePartitionDB(h) }
		st.partitionIO.Unlock()
	} else {
		if sqliteutil.LookupRegisteredDB(path) != nil {
			return errors.New("partition owned outside this store")
		}
		if err := sqliteutil.CheckWALCoverageContext(ctx, path); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return inspect()
}
