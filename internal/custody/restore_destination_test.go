package custody

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSignerRestoreDestination(t *testing.T) {
	ctx := t.Context()
	open := func(cfg Config) *Service {
		t.Helper()
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	config := func(id byte) Config {
		return Config{DataDir: t.TempDir(), FixtureMode: true, RequireOSKEK: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{id}, 32)}}
	}
	src := open(config(1))
	unrelated := open(config(2))
	empty := open(config(3))
	pending := open(config(4))
	prepareBackupTest(t, src, unrelated, empty, pending)
	var snap bytes.Buffer
	bundle, err := src.ExportCustodyBackup(ctx, &snap, CustodyBackupOptions{}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(bundle.SealedKey)
	restore := func(dst *Service) error {
		_, err := dst.RestoreCustodyBackup(ctx, bytes.NewReader(snap.Bytes()), bundle.SealedKey, "fixture")
		return err
	}
	t.Run("durable lock", func(t *testing.T) {
		if _, err := empty.db.ExecContext(ctx, "UPDATE signer_meta SET vault_lock='locked' WHERE id=1"); err != nil {
			t.Fatal(err)
		}
		if err := restore(empty); err == nil {
			t.Fatal("overwrote locked signer")
		}
		if _, err := empty.db.ExecContext(ctx, "UPDATE signer_meta SET vault_lock='' WHERE id=1"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("fresh", func(t *testing.T) {
		if err := restore(empty); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(empty.masterKey, src.masterKey) {
			t.Fatal("wrong restored signer")
		}
	})
	t.Run("ledger without wallet", func(t *testing.T) {
		if _, err := pending.db.ExecContext(ctx, `INSERT INTO evm_ledger(id,wallet_id,chain_id,tx_hash,to_address,asset_symbol,amount_raw,kind,state,created_at)
VALUES('pending','missing',1,'synthetic','recipient','ETH','1','transfer','unknown',1)`); err != nil {
			t.Fatal(err)
		}
		if err := restore(pending); err == nil {
			t.Fatal("replaced unresolved ledger")
		}
		var state string
		if err := pending.db.QueryRowContext(ctx, "SELECT state FROM evm_ledger WHERE id='pending'").Scan(&state); err != nil || state != "unknown" {
			t.Fatal("missing obligation", err)
		}
	})
	for name, dst := range map[string]*Service{"unrelated": unrelated, "newer": src} {
		t.Run(name, func(t *testing.T) {
			if _, err := dst.CreateNativeWallet(ctx, "synthetic", RoleVault, OfficialMainnetRPC); err != nil {
				t.Fatal(err)
			}
			original := bytes.Clone(dst.masterKey)
			defer clear(original)
			if err := restore(dst); err == nil {
				t.Error("accepted replacement over existing wallet")
			}
			if err := dst.Close(); err != nil {
				t.Fatal(err)
			}
			reopened := open(dst.cfg)
			var count int
			if err := reopened.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM wallet_keys").Scan(&count); err != nil || count != 1 || !bytes.Equal(original, reopened.masterKey) {
				t.Fatalf("lost signer or wallet at restart, count=%d err=%v", count, err)
			}
		})
	}
}

func TestSignerRestoreLegacyDestination(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{6}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.db.ExecContext(ctx, "ALTER TABLE signer_meta DROP COLUMN vault_lock"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.checkRestoreDestinationLocked(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, "DROP TABLE evm_transfer_intents"); err != nil {
		t.Fatal(err)
	}
	if err = s.checkRestoreDestinationLocked(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE signer_meta SET global_freeze=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err = s.checkRestoreDestinationLocked(ctx); err == nil {
		t.Fatal("allowed frozen legacy signer")
	}
}

// Exercise individual surviving records without a corresponding audit row.
// A normal write would hide missing coverage behind the audit-log guard.
func TestSignerRestoreResidualState(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{9}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, stmt := range map[string]string{
		"owner time":          "UPDATE signer_meta SET owner_pw_time=2",
		"owner threads":       "UPDATE signer_meta SET owner_pw_threads=1",
		"owner memory":        "UPDATE signer_meta SET owner_pw_memory=64",
		"idle policy":         "UPDATE signer_meta SET idle_lock_minutes=15",
		"previous freeze":     "UPDATE signer_meta SET global_freeze_at=1",
		"freeze actor":        "UPDATE signer_meta SET global_freeze_by='owner'",
		"freeze reason":       "UPDATE signer_meta SET global_freeze_reason='hold'",
		"live policy history": "UPDATE signer_meta SET mainnet_live_updated_at=1",
		"rpc status":          "UPDATE signer_meta SET default_rpc_status_json='{}'",
		"rpc nonce":           "UPDATE signer_meta SET default_rpc_nonce=x'01'",
		"rpc ciphertext":      "UPDATE signer_meta SET default_rpc_ciphertext=x'01'",
		"evm rpc":             "INSERT INTO evm_default_rpc (id,rpc_status_json,updated_at) VALUES(1,'{}',1)",
		"orphan key":          "INSERT INTO wallet_keys VALUES('missing',x'01',x'02',x'03',x'04')",
		"orphan intent":       "INSERT INTO evm_transfer_intents VALUES('missing','fixture',1,'1','','10','day','proof')",
		"orphan review":       "INSERT INTO reviews VALUES('id','missing','pending','{}',2,1)",
		"orphan reservation":  "INSERT INTO daily_asset_usage VALUES('missing','fixture','asset','day',0,5)",
		"owner passkey":       "INSERT INTO owner_passkeys VALUES('fixture','label','rp',1,'{}',0,1,1)",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.db.ExecContext(ctx, "SAVEPOINT fixture; PRAGMA defer_foreign_keys=ON"); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := s.db.ExecContext(ctx, "ROLLBACK TO fixture; RELEASE fixture"); err != nil {
					t.Fatal(err)
				}
			}()
			if _, err := s.db.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
			if err := s.checkRestoreDestinationLocked(ctx); err == nil {
				t.Error("accepted occupied destination")
			}
		})
	}
	if err := s.checkRestoreDestinationLocked(ctx); err != nil {
		t.Fatal(err)
	}
}

// v0.7.6 (73929c1) schema 4 predates both live-control columns,
// the durable latch, Lighter, token usage and transfer intents.
func TestSignerRestoreDestination076(t *testing.T) {
	ctx := t.Context()
	src := recoveryFixture(t)
	path := filepath.Join(t.TempDir(), "v4.sqlite")
	if _, err := src.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	prepare := func(path, stmt string) {
		t.Helper()
		db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(ctx, stmt)
		if e := db.Close(); err != nil || e != nil {
			t.Fatal(err, e)
		}
	}
	prepare(path, `DROP TABLE lighter_keys; DROP TABLE lighter_daily_usage; DROP TABLE evm_transfer_intents;
 DROP TABLE evm_token_daily_usage; ALTER TABLE signer_meta DROP COLUMN vault_lock;
 ALTER TABLE signer_meta DROP COLUMN mainnet_live_enabled;
 ALTER TABLE signer_meta DROP COLUMN mainnet_live_updated_at; PRAGMA user_version=4`)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, stmt := range map[string]string{
		"empty":                "",
		"authority":            "UPDATE signer_meta SET owner_pw_hash=x'01'",
		"hold":                 "UPDATE signer_meta SET global_freeze=1",
		"rpc":                  "UPDATE signer_meta SET default_rpc_nonce=x'01'",
		"receipt":              "INSERT INTO audit_log VALUES('id','owner','{}',1)",
		"reservation":          "INSERT INTO hyperliquid_daily_usage VALUES('key','day',1)",
		"partial upgrade":      "ALTER TABLE signer_meta ADD COLUMN mainnet_live_enabled INTEGER NOT NULL DEFAULT 0",
		"unexpected table":     "CREATE TABLE lighter_keys(id TEXT)",
		"missing records":      "DROP TABLE reviews",
		"view":                 "DROP TABLE reviews; CREATE VIEW reviews AS SELECT 1 WHERE 0",
		"unrecognized version": "PRAGMA user_version=3",
		"broken anchor":        "UPDATE signer_meta SET audit_hmac_nonce=NULL",
	} {
		t.Run(name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "target.sqlite")
			if err := os.WriteFile(target, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if stmt != "" {
				prepare(target, stmt)
			}
			before, err := os.ReadFile(target)
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", sqliteURI(target)+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			check := (&Service{db: db}).checkRestoreDestinationLocked(ctx)
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			if (check == nil) != (stmt == "") {
				t.Errorf("unexpected eligibility: %v", check)
			}
			if after, err := os.ReadFile(target); err != nil || !bytes.Equal(before, after) {
				t.Fatal("destination changed", err)
			}
		})
	}
}
