package providersecrets

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

type staticMemSource struct {
	key []byte
}

func (s staticMemSource) Key(_ context.Context, _ string, _ bool) ([]byte, error) {
	if len(s.key) != 32 {
		return nil, ErrUnavailable
	}
	out := make([]byte, 32)
	copy(out, s.key)
	return out, nil
}

func TestPRS1BLoadOrCreateSealedKeyConcurrentRaceAndAtomicCreate(t *testing.T) {
	t.Parallel()
	master := make([]byte, 32)
	_, _ = rand.Read(master)

	for _, tc := range []struct {
		name     string
		src      Source
		wantMode string
	}{
		{"os_hkdf", staticMemSource{key: master}, "os_hkdf"},
		{"file_0600_fallback", nil, "file_0600"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			keyPath := filepath.Join(t.TempDir(), "engine.key")
			const workers = 16
			keys := make([][]byte, workers)
			modes := make([]string, workers)
			errs := make([]error, workers)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					<-start
					k, m, err := LoadOrCreateSealedKey(t.Context(), tc.src, keyPath, "test-purpose", false)
					keys[idx], modes[idx], errs[idx] = k, m, err
				}(i)
			}
			close(start)
			wg.Wait()

			for i := 0; i < workers; i++ {
				if errs[i] != nil {
					t.Fatalf("worker %d failed: %v", i, errs[i])
				}
				if modes[i] != tc.wantMode {
					t.Fatalf("worker %d mode=%q want %q", i, modes[i], tc.wantMode)
				}
				if len(keys[i]) != 32 || !bytes.Equal(keys[i], keys[0]) {
					t.Fatalf("worker %d key mismatch (concurrent creation clobbered key)", i)
				}
			}
		})
	}
}

func TestPRS1BLoadOrCreateSealedKeyRejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires Unix")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real.key")
	if err := os.WriteFile(target, bytes.Repeat([]byte{0x42}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "sym.key")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadOrCreateSealedKey(t.Context(), nil, link, "symlink-test", false); err == nil {
		t.Fatal("expected symlink keyPath to be rejected")
	}
}
