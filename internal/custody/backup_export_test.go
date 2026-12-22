package custody

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// Simulate cancellation while the destination keyring is answering. The
// keyring can return a usable key even though the caller has gone away.
type interruptedKeyring struct {
	m31KEKSource
	cancel context.CancelFunc
}

func (k *interruptedKeyring) Key(ctx context.Context, name string, create bool) ([]byte, error) {
	if k.cancel != nil {
		k.cancel()
	}
	return k.m31KEKSource.Key(ctx, name, create)
}

func TestRestoreSignerInterruptedKeyring(t *testing.T) {
	ctx := t.Context()
	open := func(cfg Config) *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	keyring := &interruptedKeyring{m31KEKSource: m31KEKSource{key: bytes.Repeat([]byte{3}, 32)}}
	cfg := Config{DataDir: t.TempDir(), RequireOSKEK: true, KEKSource: keyring}
	dst := open(cfg)
	original := bytes.Clone(dst.masterKey)
	defer clear(original)
	src := open(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{4}, 32)}})
	var snapshot bytes.Buffer
	bundle, err := src.ExportCustodyBackup(ctx, &snapshot, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(bundle.MasterKey)
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	keyring.cancel = cancel
	_, err = dst.RestoreCustodyBackup(interrupted, bytes.NewReader(snapshot.Bytes()), bundle.MasterKey, "fixture")
	keyring.cancel = nil
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled restore, got %v", err)
	}
	check := func(s *Service, want []byte) {
		t.Helper()
		if !bytes.Equal(s.masterKey, want) {
			t.Error("wrong signer identity after restore")
		}
		if s.db == nil {
			t.Fatal("signer database disconnected")
		}
		if _, err := VerifyCustodySnapshotWithMasterKey(ctx, filepath.Join(s.dir, custodyDBName), want); err != nil {
			t.Error("active signer database does not match expected key", err)
		}
	}
	check(dst, original)
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	dst = open(cfg)
	check(dst, original)
	keyring.err = errors.New("keyring locked")
	if _, err = dst.RestoreCustodyBackup(ctx, bytes.NewReader(snapshot.Bytes()), bundle.MasterKey, "fixture"); !errors.Is(err, ErrProtectedKEKUnavailable) {
		t.Fatalf("expected locked keyring, got %v", err)
	}
	keyring.err = nil
	check(dst, original)
	if _, err = dst.db.ExecContext(ctx, "SELECT 1 FROM signer_meta WHERE id=1"); err != nil {
		t.Fatalf("previous database not usable: %v", err)
	}
	if _, err = dst.RestoreCustodyBackup(ctx, bytes.NewReader(snapshot.Bytes()), bundle.MasterKey, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	check(open(cfg), bundle.MasterKey)
}
