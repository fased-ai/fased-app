package custody

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"

	"os"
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

type lostRestoreReply struct {
	next    http.RoundTripper
	lookups int
	posts   int
}

func (l *lostRestoreReply) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet {
		l.lookups++
	}
	resp, err := l.next.RoundTrip(req)
	if req.Method == http.MethodPost {
		l.posts++
		if err == nil && resp.StatusCode == http.StatusOK {
			_ = resp.Body.Close()
			return nil, io.ErrUnexpectedEOF
		}
	}
	return resp, err
}

func TestRestoreLostReply(t *testing.T) {
	open := func(id byte) *Service {
		svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{id}, 32)}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		return svc
	}
	src, dst := open(1), open(2)
	var snap bytes.Buffer
	b, err := src.ExportCustodyBackup(t.Context(), &snap, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(b.MasterKey)
	server, err := StartSocketServer(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close(context.Background())
	client, err := NewSocketClient(server.sockPath)
	if err != nil {
		t.Fatal(err)
	}
	transport := &lostRestoreReply{next: client.client.Transport}
	client.client.Transport = transport
	defer func() { client.client.Transport = transport.next; _ = client.Close() }()
	meta, err := client.RestoreCustodyBackup(t.Context(), bytes.NewReader(snap.Bytes()), b.MasterKey, "fixture")
	dst.mu.Lock()
	matched := bytes.Equal(dst.masterKey, b.MasterKey)
	dst.mu.Unlock()
	if !matched {
		t.Fatal("signer did not commit", err)
	}
	if err != nil || transport.posts != 1 || transport.lookups != 1 || meta != b.Meta {
		t.Fatalf("lost response must reconcile committed restore without replay: %v (posts %d)", err, transport.posts)
	}
	for _, id := range []string{"", "another-restore"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://fased-signer/v1/owner/custody-restore", nil)
		req.Header.Set(restoreIDHeader, id)
		resp, e := client.client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("unexpected receipt for unrelated attempt: %d", resp.StatusCode)
		}
	}
}

func TestInterruptedRestoreSeal(t *testing.T) {
	for _, state := range []string{"prior", "missing", "incoming", "unrelated"} {
		t.Run(state, func(t *testing.T) {
			kek := bytes.Repeat([]byte{7}, 32)
			cfg := Config{DataDir: t.TempDir(), RequireOSKEK: true, KEKSource: m31KEKSource{key: kek}}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			key := bytes.Clone(s.masterKey)
			defer clear(key)
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(s.dir, sealedMasterKeyName)
			pending := path + ".pending"
			db := filepath.Join(s.dir, custodyDBName)
			other := bytes.Repeat([]byte{6}, 32)
			next := other
			if state == "incoming" {
				next = key
			}
			if state == "incoming" || state == "unrelated" {
				if err = sealMasterKeyEnvelope(path, KEKOSKeychain, kek, bytes.Repeat([]byte{5}, 32)); err != nil {
					t.Fatal(err)
				}
			}
			if err = sealMasterKeyEnvelope(pending, KEKOSKeychain, kek, next); err != nil {
				t.Fatal(err)
			}
			if state == "missing" {
				if err = os.Rename(db, db+".prior"); err != nil {
					t.Fatal(err)
				}
			}
			reopened, err := NewService(cfg)
			if reopened != nil {
				defer reopened.Close()
			}
			if state == "missing" || state == "unrelated" {
				if err == nil {
					t.Fatal("unexpected startup with unverified database")
				}
				if _, e := os.Stat(pending); e != nil {
					t.Fatal("lost recovery seal", e)
				}
				if _, e := os.Stat(db); state == "missing" && !os.IsNotExist(e) {
					t.Fatal("created replacement vault")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(reopened.masterKey, key) {
				t.Fatal("wrong signer identity")
			}
			if _, e := os.Stat(pending); !os.IsNotExist(e) {
				t.Fatal("stale restore seal")
			}
		})
	}
}

func TestPass3SnapshotPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "backup #1 %20 '")
	svc, err := NewService(Config{DataDir: dir, FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{2}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	var b bytes.Buffer
	bundle, err := svc.ExportCustodyBackup(t.Context(), &b, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(bundle.MasterKey)
	path := filepath.Join(dir, "snapshot #1.sqlite")
	if err = os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	key, _, err := verifyStagedCustodyDB(t.Context(), path, bundle.MasterKey)
	clear(key)
	if err != nil {
		t.Fatal(err)
	}
	if err = ExcludeVaultKeysFromSnapshot(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	var maxBytes int64
	if err = svc.db.QueryRow("PRAGMA journal_size_limit").Scan(&maxBytes); err != nil || maxBytes <= 0 {
		t.Fatalf("unbounded journal %d: %v", maxBytes, err)
	}
}

func TestPass3CoordinatedRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{4}, 32)}}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := open()
	const orig, next = "original-test-only", "changed-test-only"
	if err := s.ConfigureOwnerAuth(ctx, orig); err != nil {
		t.Fatal(err)
	}
	dirs := []string{t.TempDir(), cfg.DataDir}
	called := false
	commit := func() error { called = true; return nil }
	if _, err := RecoverOwnersOffline(ctx, []string{t.TempDir()}, next, true, commit); err == nil || called {
		t.Fatal("missing explicit signer admitted")
	}
	if _, err := RecoverOwnersOffline(ctx, dirs, next, true, commit); err == nil || called {
		t.Fatal("busy signer allowed Core reset")
	}
	s.Close()
	marker := filepath.Join(cfg.DataDir, vaultDirName, custodyDBName) + ".restoring"
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverOwnersOffline(ctx, dirs, next, true, commit); err == nil || called {
		t.Fatal("interrupted signer restore allowed owner change")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverOwnersOffline(ctx, dirs, next, true, func() error { return errors.New("busy Core") }); err == nil {
		t.Fatal("Core error ignored")
	}
	s = open()
	if ok, err := s.verifyOwnerPassword(ctx, orig); !ok || err != nil {
		t.Fatal("signer failed to roll back", err)
	}
	s.Close()
	if updated, err := RecoverOwnersOffline(ctx, dirs, next, true, commit); err != nil || !updated || !called {
		t.Fatal("paired recovery", err)
	}
	s = open()
	if ok, err := s.verifyOwnerPassword(ctx, next); !ok || err != nil {
		t.Fatal("new password rejected", err)
	}
}

func TestRestoreRefusesNewerSignerSchema(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{6}, 32)}}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	key := append([]byte(nil), svc.masterKey...)
	defer clear(key)
	path := filepath.Join(svc.dir, custodyDBName)
	if err := svc.ConfigureOwnerAuth(t.Context(), "synthetic-initial"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.db.Exec("PRAGMA user_version=999"); err != nil {
		t.Fatal(err)
	}
	if err = svc.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = RecoverOwnersOffline(t.Context(), []string{cfg.DataDir}, "synthetic-replacement", true, func() error {
		t.Fatal("Core reset attempted with unsupported signer schema")
		return nil
	})
	if err == nil {
		t.Fatal("recovered newer signer schema")
	}
	if _, err = VerifyCustodySnapshotWithMasterKey(t.Context(), path, key); err == nil {
		t.Error("accepted newer signer backup")
	}
	if next, err := NewService(cfg); err == nil {
		next.Close()
		t.Error("opened newer signer schema")
	}
}
