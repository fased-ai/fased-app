package marketdata

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPartitionInspection(t *testing.T) {
	for _, recorder := range []bool{false, true} {
		name, key := "candles_2026_02.sqlite", "2026_02"
		if recorder {
			name, key = "recorder_2026_02_01.sqlite", "2026_02_01"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if s != nil {
					s.Close()
				}
			}()
			st := s.store
			path := filepath.Join(st.dir, name)
			borrow := st.borrowPartitionDB
			if recorder {
				borrow = st.borrowRecorderPartitionDB
			}
			h, err := borrow(key, true)
			if err != nil {
				t.Fatal(err)
			}
			st.releasePartitionDB(h)
			want := errors.New("inspection error")
			err = s.WithPartitionInspection(ctx, path, func() error {
				if !st.partitionIO.TryLock() {
					t.Fatal("warm inspection blocked unrelated opens")
				}
				defer st.partitionIO.Unlock()
				st.mu.Lock()
				defer st.mu.Unlock()
				pool := st.partitions
				if recorder {
					pool = st.recPartitions
				}
				if h.refs != 1 {
					t.Fatalf("refs=%d", h.refs)
				}
				if removed, e := st.removePartitionLocked(pool, key, name); e != nil || removed {
					t.Fatalf("prune during inspection: %t %v", removed, e)
				}
				return want
			})
			if err != want || h.refs != 0 {
				t.Fatalf("warm release: %d %v", h.refs, err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			st = s.store
			borrow = st.borrowPartitionDB
			if recorder {
				borrow = st.borrowRecorderPartitionDB
			}
			reject := func() error { t.Fatal("unexpected inspection"); return nil }
			for _, bad := range []string{name, filepath.Join(cfg.DataDir, name), st.dir + "/./" + name, filepath.Join(st.dir, "meta.sqlite"), filepath.Join(st.dir, "recorder_2026_02_30.sqlite")} {
				if s.WithPartitionInspection(ctx, bad, reject) == nil {
					t.Fatal(bad)
				}
			}
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			if !errors.Is(s.WithPartitionInspection(cancelled, path, reject), context.Canceled) {
				t.Fatal("ignored cancellation")
			}
			err = s.WithPartitionInspection(ctx, path, func() error {
				if st.partitionIO.TryRLock() {
					st.partitionIO.RUnlock()
					t.Fatal("cold inspection lost exclusion")
				}
				return want
			})
			if err != want || st.OpenPartitionCount() != 0 {
				t.Fatalf("cold release: %v", err)
			}
			broken := []byte("truncated index")
			if err = os.WriteFile(path+"-shm", broken, 0600); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path+"-wal", nil, 0600); err != nil {
				t.Fatal(err)
			}
			if s.WithPartitionInspection(ctx, path, reject) == nil {
				t.Fatal("accepted damaged index")
			}
			for _, create := range []bool{false, true} {
				got, err := borrow(key, create)
				if got != nil {
					st.releasePartitionDB(got)
				}
				if err == nil {
					t.Fatalf("normal open accepted damaged index create=%v", create)
				}
			}
			if got, err := os.ReadFile(path + "-shm"); err != nil || !bytes.Equal(got, broken) {
				t.Fatalf("changed index: %v", err)
			}
		})
	}
}
