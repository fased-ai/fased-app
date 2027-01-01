package custody

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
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
	prepareBackupTest(t, src, dst)
	bundle, err := src.ExportCustodyBackup(ctx, &snapshot, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(bundle.SealedKey)
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	keyring.cancel = cancel
	_, err = dst.RestoreCustodyBackup(interrupted, bytes.NewReader(snapshot.Bytes()), bundle.SealedKey, "fixture")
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
	if _, err = dst.RestoreCustodyBackup(ctx, bytes.NewReader(snapshot.Bytes()), bundle.SealedKey, "fixture"); !errors.Is(err, ErrProtectedKEKUnavailable) {
		t.Fatalf("expected locked keyring, got %v", err)
	}
	keyring.err = nil
	check(dst, original)
	if _, err = dst.db.ExecContext(ctx, "SELECT 1 FROM signer_meta WHERE id=1"); err != nil {
		t.Fatalf("previous database not usable: %v", err)
	}
	if _, err = dst.RestoreCustodyBackup(ctx, bytes.NewReader(snapshot.Bytes()), bundle.SealedKey, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := open(cfg)
	check(reopened, src.masterKey)
	freeze, err := reopened.GetGlobalFreeze(ctx)
	if err != nil || !freeze.Active || freeze.UpdatedBy == TradeStopActor {
		t.Fatalf("replacement signer is armed: %+v %v", freeze, err)
	}
	if _, err := reopened.SetGlobalFreeze(ctx, false, "ordinary resume", TradeStopActor); err == nil {
		t.Fatal("trade resumed an independent recovery freeze")
	}
	if _, err := reopened.VerifyAuditChain(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := src.GetGlobalFreeze(ctx); err != nil || st.Active {
		t.Fatal("source signer changed", err)
	}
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
	prepareBackupTest(t, src, dst)
	b, err := src.ExportCustodyBackup(t.Context(), &snap, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(b.SealedKey)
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
	meta, err := client.RestoreCustodyBackup(t.Context(), bytes.NewReader(snap.Bytes()), b.SealedKey, "fixture")
	dst.mu.Lock()
	matched := bytes.Equal(dst.masterKey, src.masterKey)
	dst.mu.Unlock()
	if !matched {
		t.Fatal("signer did not commit", err)
	}
	if err != nil || transport.posts != 1 || transport.lookups != 1 || meta != b.Meta {
		t.Fatalf("lost response must reconcile committed restore without replay: %v (posts %d)", err, transport.posts)
	}
	for _, id := range []string{"", "another-restore"} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://fased-signer/v1/owner/protected-restore", nil)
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
	prepareBackupTest(t, svc)
	bundle, err := svc.ExportCustodyBackup(t.Context(), &b, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(bundle.SealedKey)
	path := filepath.Join(dir, "snapshot #1.sqlite")
	if err = os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	key, _, err := verifyStagedCustodyDB(t.Context(), path, svc.masterKey)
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

func TestProtectedBackupSocket(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	src, err := NewService(Config{DataDir: t.TempDir(), RequireOSKEK: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{9}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	server, err := StartSocketServer(src)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close(context.Background())
	c, err := NewSocketClient(server.sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.ExportCustodyBackup(t.Context(), io.Discard, CustodyBackupOptions{}, "fixture"); err == nil {
		t.Fatal("exported before recovery provisioning")
	}
	factor := prepareBackupTest(t, src)
	var snapshot bytes.Buffer
	b, err := c.ExportCustodyBackup(t.Context(), &snapshot, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(factor)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	if !ValidSignerBundle(b.SealedKey) || bytes.Contains(b.SealedKey, key) || bytes.Contains(b.SealedKey, src.masterKey) || bytes.Contains(snapshot.Bytes(), src.masterKey) || bytes.Contains(snapshot.Bytes(), key) {
		t.Fatal("signer returned its raw master key to the app socket client")
	}
	ctx := t.Context()
	digest := fmt.Sprintf("%x", sha256.Sum256(snapshot.Bytes()))
	if err = c.VerifySignerBundle(ctx, b.SealedKey, digest); err != nil {
		t.Fatal(err)
	}
	bad := bytes.Clone(b.SealedKey)
	bad[len(bad)-1] ^= 1
	if c.VerifySignerBundle(ctx, bad, digest) == nil {
		t.Fatal("accepted changed envelope")
	}
	cfg := Config{DataDir: t.TempDir(), RequireOSKEK: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{8}, 32)}}
	dst, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	original := bytes.Clone(dst.masterKey)
	defer clear(original)
	restore := func(data []byte) error {
		_, err := dst.RestoreCustodyBackup(ctx, bytes.NewReader(data), b.SealedKey, "fixture")
		return err
	}
	if restore(snapshot.Bytes()) == nil {
		t.Fatal("missing key accepted")
	}
	prepareBackupTest(t, dst)
	if restore(snapshot.Bytes()) == nil {
		t.Fatal("unrelated key accepted")
	}
	if err = ProvisionSignerRecovery(ctx, cfg.DataDir, cfg, "", factor); err != nil {
		t.Fatal(err)
	}
	if restore(append(bytes.Clone(snapshot.Bytes()), 0)) == nil || !bytes.Equal(original, dst.masterKey) {
		t.Fatal("changed snapshot accepted or destination modified")
	}
	if err = restore(snapshot.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err = dst.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if !bytes.Equal(reopened.masterKey, src.masterKey) {
		t.Fatal("recovered key mismatch")
	}

}

func prepareBackupTest(t *testing.T, src *Service, others ...*Service) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "recovery")
	if err := ProvisionSignerRecovery(t.Context(), filepath.Dir(src.dir), src.cfg, path, ""); err != nil {
		t.Fatal(err)
	}
	for _, dst := range others {
		if err := ProvisionSignerRecovery(t.Context(), filepath.Dir(dst.dir), dst.cfg, "", path); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestProtectedBackupProvisionRequiresOfflineCopy(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	cfg := Config{DataDir: t.TempDir(), RequireOSKEK: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{8}, 32)}}
	dest := filepath.Join(t.TempDir(), "existing")
	if err := os.WriteFile(dest, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	provision := func(out string) error { return ProvisionSignerRecovery(t.Context(), cfg.DataDir, cfg, out, "") }
	if err := provision(dest); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing file: %v", err)
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "untouched" {
		t.Fatal("overwrote existing file")
	}
	if _, err := os.Lstat(filepath.Join(cfg.DataDir, vaultDirName, recoveryName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("activated new factor without offline copy: %v", err)
	}
	for _, suffix := range []string{".first", ".second"} {
		if err := provision(dest + suffix); err != nil {
			t.Fatal(err)
		}
	}
	a, err := os.ReadFile(dest + ".first")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(a)
	b, err := os.ReadFile(dest + ".second")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(b)
	if len(a) != 32 || !bytes.Equal(a, b) {
		t.Fatal("re-export rotated recovery key")
	}
}

func TestDisarmStagedSigner(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []string{"legacy", "trade", "independent", "incomplete"} {
		t.Run(tc, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "stage.sqlite")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if tc == "legacy" {
				_, err = db.Exec("CREATE TABLE signer_meta(id INTEGER PRIMARY KEY); INSERT INTO signer_meta VALUES(1)")
			} else {
				_, err = db.Exec(`CREATE TABLE signer_meta(id INTEGER PRIMARY KEY,global_freeze INTEGER,global_freeze_by TEXT,global_freeze_reason TEXT,global_freeze_at INTEGER,mainnet_live_enabled INTEGER);
INSERT INTO signer_meta VALUES(1,1,'trade-stop','stop',1,1)`)
			}
			if err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "independent":
				_, err = db.Exec("UPDATE signer_meta SET global_freeze_by='vault-owner'")
			case "incomplete":
				_, err = db.Exec("DELETE FROM signer_meta")
			}
			if err != nil {
				t.Fatal(err)
			}
			err = sqliteutil.PrepareSnapshot(ctx, path, disarmRestoredSigner)
			if tc == "incomplete" {
				if err == nil {
					t.Fatal("accepted missing signer metadata")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var actor, reason string
			var active, live bool
			if err = db.QueryRow("SELECT global_freeze,global_freeze_by,global_freeze_reason,mainnet_live_enabled FROM signer_meta WHERE id=1").Scan(&active, &actor, &reason, &live); err != nil {
				t.Fatal(err)
			}
			if !active || live || actor == TradeStopActor || actor == "" || reason == "" {
				t.Fatal("unsafe staged controls")
			}
			if tc == "independent" && (actor != "vault-owner" || reason != "stop") {
				t.Fatal("independent freeze overwritten")
			}
		})
	}
}

func TestSignerControlReceiptFault(t *testing.T) {
	for _, mode := range []string{"unfreeze", "mainnet", "freeze", "disable"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			cfg := Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if mode == "unfreeze" {
				_, err = s.SetGlobalFreeze(ctx, true, "hold", "owner")
			}
			if mode == "disable" {
				_, err = s.SetMainnetLiveEnabled(ctx, true, "owner")
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := s.VerifyAuditChain(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.db.Exec("CREATE TRIGGER lost_anchor BEFORE UPDATE OF audit_count ON signer_meta BEGIN SELECT RAISE(ABORT,'audit receipt unavailable'); END"); err != nil {
				t.Fatal(err)
			}
			if mode == "freeze" || mode == "unfreeze" {
				_, err = s.SetGlobalFreeze(ctx, mode == "freeze", "manual", "owner")
			} else {
				_, err = s.SetMainnetLiveEnabled(ctx, mode == "mainnet", "owner")
			}
			if err == nil {
				t.Error("reported success without a receipt")
			}
			check := func(s *Service) {
				t.Helper()
				f, e := s.GetGlobalFreeze(ctx)
				if e != nil || f.Active != (mode == "freeze" || mode == "unfreeze") || s.isMainnetCustodyAllowed() {
					t.Errorf("unsafe control state frozen=%v mainnet=%v err=%v", f.Active, s.isMainnetCustodyAllowed(), e)
				}
				if n, e := s.VerifyAuditChain(ctx); e != nil || n != before {
					t.Errorf("partial receipt count=%d want=%d err=%v", n, before, e)
				}
			}
			check(s)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			r, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			check(r)
			if _, err = r.db.Exec("DROP TRIGGER lost_anchor"); err != nil {
				t.Fatal(err)
			}
			if mode == "freeze" || mode == "unfreeze" {
				_, err = r.SetGlobalFreeze(ctx, false, "reconciled", "owner")
			} else {
				_, err = r.SetMainnetLiveEnabled(ctx, true, "owner")
			}
			if err != nil {
				t.Fatal(err)
			}
			if n, e := r.VerifyAuditChain(ctx); e != nil || n != before+1 {
				t.Fatalf("retry count=%d err=%v", n, e)
			}
		})
	}
}

func TestSignerControlRefusesMissingHistory(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.SetGlobalFreeze(ctx, true, "hold", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DELETE FROM audit_log"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetGlobalFreeze(ctx, false, "resume", "owner"); err == nil {
		t.Error("unfroze with missing audit evidence")
	}
	if _, err = s.SetMainnetLiveEnabled(ctx, true, "owner"); err == nil {
		t.Error("enabled mainnet with missing audit evidence")
	}
	f, err := s.GetGlobalFreeze(ctx)
	if err != nil || !f.Active || s.isMainnetCustodyAllowed() {
		t.Fatal("controls released despite missing evidence")
	}
}

func TestSignerSnapshotAuditContinuity(t *testing.T) {
	ctx := t.Context()
	open := func(id byte) *Service {
		s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{id}, 32)}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	src, dst := open(1), open(2)
	prepareBackupTest(t, src, dst)
	if _, err := src.SetGlobalFreeze(ctx, true, "manual hold", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := src.db.Exec(`CREATE TRIGGER receipt_fault BEFORE INSERT ON audit_log WHEN json_extract(NEW.payload_json,'$.action')='custody.backup.restored' BEGIN SELECT RAISE(ABORT,'receipt refused'); END`); err != nil {
		t.Fatal(err)
	}
	var snap bytes.Buffer
	bundle, err := src.ExportCustodyBackup(ctx, &snap, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(bundle.SealedKey)
	original := bytes.Clone(dst.masterKey)
	defer clear(original)
	if _, err = dst.RestoreCustodyBackup(ctx, bytes.NewReader(snap.Bytes()), bundle.SealedKey, "owner"); err == nil {
		t.Error("installed signer without restore receipt")
	}
	if !bytes.Equal(dst.masterKey, original) {
		t.Error("previous identity lost after refused receipt")
	}
	if _, err = src.db.Exec("DELETE FROM audit_log WHERE rowid=(SELECT MIN(rowid) FROM audit_log)"); err != nil {
		t.Fatal(err)
	}
	var bad bytes.Buffer
	corrupt, err := src.ExportCustodyBackup(ctx, &bad, CustodyBackupOptions{}, "fixture")
	clear(corrupt.SealedKey)
	if err == nil || bad.Len() != 0 {
		t.Error("export accepted incomplete audit history")
	}
}

func TestHotRestoreRespectsVaultLock(t *testing.T) {
	ctx := t.Context()
	for _, locked := range []string{"destination", "snapshot"} {
		t.Run(locked, func(t *testing.T) {
			open := func(id byte) *Service {
				s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{id}, 32)}})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.Close() })
				return s
			}
			src, dst := open(1), open(2)
			prepareBackupTest(t, src, dst)
			if locked == "destination" {
				if _, err := dst.LockVault(ctx, "manual", "owner"); err != nil {
					t.Fatal(err)
				}
			} else {
				// Emulate a persisted lock in an archive even on a pre-latch signer.
				var present bool
				if err := src.db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('signer_meta') WHERE name='vault_lock')").Scan(&present); err != nil {
					t.Fatal(err)
				}
				if !present {
					if _, err := src.db.Exec("ALTER TABLE signer_meta ADD COLUMN vault_lock TEXT NOT NULL DEFAULT ''"); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := src.db.Exec(`UPDATE signer_meta SET vault_lock='{"at":1,"reason":"manual"}' WHERE id=1`); err != nil {
					t.Fatal(err)
				}
			}
			var buf bytes.Buffer
			bundle, err := src.ExportCustodyBackup(ctx, &buf, CustodyBackupOptions{}, "fixture")
			if err != nil {
				t.Fatal(err)
			}
			defer clear(bundle.SealedKey)
			before := bytes.Clone(dst.masterKey)
			defer clear(before)
			_, err = dst.RestoreCustodyBackup(ctx, &buf, bundle.SealedKey, "fixture")
			if !errors.Is(err, ErrVaultLocked) || !bytes.Equal(dst.masterKey, before) || dst.vaultLocked != (locked == "destination") {
				t.Fatalf("hot restore changed vault or missed lock: %v", err)
			}
		})
	}
}

func TestRestoreRechecksMigratedInventory(t *testing.T) {
	ctx := t.Context()
	config := func(key byte) Config {
		return Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{key}, 32)}}
	}
	open := func(cfg Config) *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	cfg := config(2)
	src, dst := open(config(1)), open(cfg)
	prepareBackupTest(t, src, dst)
	old := bytes.Clone(dst.masterKey)
	defer clear(old)
	// Simulate a migration changing the inventory after staged verification.
	if _, err := src.db.Exec(`CREATE TRIGGER changed_inventory BEFORE INSERT ON signer_meta BEGIN
 INSERT INTO hd_roots VALUES('unexpected','fixture',X'00',X'00',0,1); END`); err != nil {
		t.Fatal(err)
	}
	restore := func() error {
		var buf bytes.Buffer
		bundle, err := src.ExportCustodyBackup(ctx, &buf, CustodyBackupOptions{}, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		defer clear(bundle.SealedKey)
		_, err = dst.RestoreCustodyBackup(ctx, &buf, bundle.SealedKey, "owner")
		return err
	}
	if err := restore(); err == nil {
		t.Fatal("accepted inventory changed during migration")
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	dst = open(cfg)
	meta, err := countCustodyMeta(ctx, dst.db, false)
	if err != nil || meta.HDRoots != 0 || !bytes.Equal(old, dst.masterKey) {
		t.Fatal("original identity or inventory lost", err)
	}
	if _, err := src.db.Exec("DROP TRIGGER changed_inventory"); err != nil {
		t.Fatal(err)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
}

func TestLegacySnapshotReviewInventory(t *testing.T) {
	ctx := t.Context()
	src, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{1}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	if _, err = src.db.Exec("VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	edit := func(stmt string) {
		db, e := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
		if e != nil {
			t.Fatal(e)
		}
		_, e = db.Exec(stmt)
		if closeErr := db.Close(); e != nil || closeErr != nil {
			t.Fatal(e, closeErr)
		}
	}
	edit(`DROP TABLE lighter_keys; DROP TABLE lighter_daily_usage; DROP TABLE IF EXISTS evm_transfer_intents;
 DROP TABLE evm_token_daily_usage; ALTER TABLE signer_meta DROP COLUMN mainnet_live_enabled;
 ALTER TABLE signer_meta DROP COLUMN mainnet_live_updated_at; PRAGMA user_version=4`)
	var latch bool
	if err = src.db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('signer_meta') WHERE name='vault_lock')").Scan(&latch); err != nil {
		t.Fatal(err)
	}
	if latch {
		edit("ALTER TABLE signer_meta DROP COLUMN vault_lock")
	}
	if err = CheckSnapshotInventory(ctx, path, CustodyBackupMeta{}); err != nil {
		t.Fatal("legacy inventory", err)
	}
	if err = CheckSnapshotInventory(ctx, path, CustodyBackupMeta{LighterKeys: 1}); err == nil {
		t.Fatal("accepted unsupported inventory")
	}
	edit("CREATE TABLE lighter_daily_usage(id TEXT)")
	if err = CheckSnapshotInventory(ctx, path, CustodyBackupMeta{}); err == nil {
		t.Fatal("accepted partial migration")
	}
}
