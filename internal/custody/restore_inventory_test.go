package custody

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSignerRestoreRetainedInventory(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, FixtureMode: true, RPCTransport: multiEndpointMockTransport{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const rpc = "https://api.devnet.solana.com"
	root, children, err := s.CreateNativeWalletCluster(ctx, "tested", 1, RoleTrading, rpc)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.ExportEncryptedHDRootRecovery(ctx, root, recoveryFixturePass, "owner"); err != nil {
		t.Fatal(err)
	}
	id := children[0].ID
	b, err := s.FetchBalance(ForRemovalBalance(ctx), id)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.DeleteWallet(WithRemovalDigest(ctx, b.RemovalDigest), id); !ok || err != nil {
		t.Fatal("child removal", err)
	}
	if _, err = s.CreateNativeWallet(ctx, "kept", RoleTrading, rpc); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"removed", "kept"} {
		w, err := s.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: name, Role: EVMRoleTrading})
		if err != nil {
			t.Fatal(err)
		}
		if name == "removed" {
			if ok, err := s.DeleteEVMWallet(ctx, w.ID); !ok || err != nil {
				t.Fatal("evm removal", err)
			}
		}
	}
	for i := 0; i < 3; i++ {
		if _, err = s.GenerateHyperliquidAgentKey(ctx, HyperliquidKeyRegisterRequest{AccountID: "same", Network: "testnet"}); err != nil {
			t.Fatal(err)
		}
		if _, err = s.GenerateLighterAPIKey(ctx, LighterKeyRegisterRequest{AccountID: "same", Network: "testnet", ApiKeyIndex: 3}); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if ok, err := s.DeleteHyperliquidAgentKey(ctx, "same"); !ok || err != nil {
				t.Fatal("hl removal", err)
			}
			if ok, err := s.DeleteLighterAPIKey(ctx, "same"); !ok || err != nil {
				t.Fatal("lt removal", err)
			}
		}
	}
	master := bytes.Clone(s.masterKey)
	defer clear(master)
	for name, stmt := range map[string]string{
		"valid removals and rotations": "",
		"sol":                          "DELETE FROM wallet_keys; DELETE FROM wallets",
		"evm":                          "DELETE FROM evm_wallets",
		"empty exported root":          "DELETE FROM hd_roots",
		"hl":                           "DELETE FROM hyperliquid_keys",
		"lt":                           "DELETE FROM lighter_keys",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cold.sqlite")
			if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
				t.Fatal(err)
			}
			if stmt != "" {
				db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
				if err != nil {
					t.Fatal(err)
				}
				res, err := db.ExecContext(ctx, stmt)
				if e := db.Close(); err != nil || e != nil {
					t.Fatal(err, e)
				}
				if count, err := res.RowsAffected(); err != nil || count != 1 {
					t.Fatal(count, err)
				}
			}
			if _, err := VerifyCustodySnapshotWithMasterKey(ctx, path, master); (err == nil) != (stmt == "") {
				t.Fatalf("unexpected inventory verification: %v", err)
			}
		})
	}

	// Terminal venue deletions should remain valid as well.
	if ok, err := s.DeleteHyperliquidAgentKey(ctx, "same"); !ok || err != nil {
		t.Fatal("hl removal", err)
	}
	if ok, err := s.DeleteLighterAPIKey(ctx, "same"); !ok || err != nil {
		t.Fatal("lt removal", err)
	}
	path := filepath.Join(t.TempDir(), "retired.sqlite")
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyCustodySnapshotWithMasterKey(ctx, path, master); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreCustodyIdentity(t *testing.T) {
	ctx := t.Context()
	s := recoveryFixture(t)
	_, _, err := s.CreateNativeWalletCluster(ctx, "cluster", 2, RoleVault, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateNativeWallet(ctx, "single", RoleTrading, recoveryFixtureRPC); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "single", Role: EVMRoleTrading}); err != nil {
		t.Fatal(err)
	}
	other := recoveryFixture(t)
	watch, err := other.CreateNativeWallet(ctx, "watch", RoleTrading, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.AttachExternalWallet(ctx, CustodyWatch, "watch", RoleWatch, watch.PublicKey, recoveryFixtureRPC); err != nil {
		t.Fatal(err)
	}
	for name, stmt := range map[string]string{
		"valid watch and excluded children": "",
		"non-native sol":                    "UPDATE wallets SET custody='hardware_standard',role='vault' WHERE role='trading'",
		"non-native evm":                    "UPDATE evm_wallets SET custody='watch_only',role='watch',key_nonce=NULL,key_ciphertext=NULL",
		"lost cluster":                      "UPDATE wallets SET hd_root_id='',derivation_path=''; DELETE FROM hd_roots",
		"reassigned excluded children": `CREATE TEMP TABLE original AS SELECT id,public_key,derivation_path FROM wallets WHERE hd_root_id<>'';
 UPDATE wallets SET public_key=id WHERE hd_root_id<>'';
 UPDATE wallets SET (public_key,derivation_path)=(SELECT public_key,derivation_path FROM original WHERE id<>wallets.id)
 WHERE hd_root_id<>''`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cold.sqlite")
			if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
				t.Fatal(err)
			}
			if err := ExcludeVaultKeysFromSnapshot(ctx, path); err != nil {
				t.Fatal(err)
			}
			if stmt != "" {
				db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
				if err != nil {
					t.Fatal(err)
				}
				res, err := db.ExecContext(ctx, stmt)
				if e := db.Close(); err != nil || e != nil {
					t.Fatal(err, e)
				}
				if count, err := res.RowsAffected(); err != nil || count == 0 {
					t.Fatal(count, err)
				}
			}
			if _, err := VerifyCustodySnapshotWithMasterKey(ctx, path, s.masterKey); (err == nil) != (stmt == "") {
				t.Fatalf("unexpected verification: %v", err)
			}
		})
	}
}

// Before 60abac0 the EVM allocator checked current rows only, so a watch
// account could legitimately inherit a deleted native wallet's slug.
func TestRestoreRecreatedWalletHistory(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name, remove string
		valid        bool
	}{
		{"retired native then watch", "evm_wallet_deleted", true},
		{"missing removal", "", false},
		{"wrong family", "wallet_deleted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := recoveryFixture(t)
			w, err := s.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "same", Role: EVMRoleTrading})
			if err != nil {
				t.Fatal(err)
			}
			if tc.valid {
				if ok, err := s.DeleteEVMWallet(ctx, w.ID); !ok || err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := s.db.ExecContext(ctx, "DELETE FROM evm_wallets"); err != nil {
					t.Fatal(err)
				}
				if tc.remove != "" {
					if err := s.appendAuditLocked(ctx, w.ID, tc.remove, "owner", "removed unrelated wallet", ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			// Recreate the legacy watch row and its signed receipt without modifying
			// today's allocator, which permanently retires wallet IDs.
			if _, err := s.db.ExecContext(ctx, `INSERT INTO evm_wallets(id,handle,name,custody,role,address,policy_json,rpc_status_json,created_at,updated_at)
 VALUES(?,?,'same','watch_only','watch',?,'{}','{}',1,1)`, w.ID, "@wallet:"+w.ID, w.Address); err != nil {
				t.Fatal(err)
			}
			if err := s.appendAuditLocked(ctx, w.ID, "evm_wallet_created", "owner-watch", "Created watch watch_only EVM wallet ("+w.Address+")", ""); err != nil {
				t.Fatal(err)
			}
			if _, err := s.SetDefaultRPC(ctx, recoveryFixtureRPC, "", "owner"); err != nil {
				t.Fatal(err)
			}
			if _, err := s.VerifyAuditChain(ctx); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "legacy.sqlite")
			if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
				t.Fatal(err)
			}
			if _, err := VerifyCustodySnapshotWithMasterKey(ctx, path, s.masterKey); (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}

func TestRestoreRetiredHDPaths(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, FixtureMode: true, RPCTransport: multiEndpointMockTransport{}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	root, children, err := s.CreateNativeWalletCluster(ctx, "retired", 2, RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	// Back up children individually. No HD export receipt or child rows remain.
	for _, w := range children {
		if _, _, err := s.ExportEncryptedRecovery(ctx, w.ID, recoveryFixturePass, "owner"); err != nil {
			t.Fatal(err)
		}
		b, err := s.FetchBalance(ForRemovalBalance(ctx), w.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := s.DeleteWallet(WithRemovalDigest(ctx, b.RemovalDigest), w.ID); !ok || err != nil {
			t.Fatal("child removal", err)
		}
	}
	nonce, ct, err := s.sealBytes("custody-hd-root:"+root, bytes.Repeat([]byte{9}, 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyAuditChain(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stmt string
		args       []any
	}{
		{"valid", "", nil},
		{"lost root", "DELETE FROM hd_roots", nil},
		{"reused retired index", "UPDATE hd_roots SET next_index=1", nil},
		{"replaced root", "UPDATE hd_roots SET seed_nonce=?,seed_ciphertext=?", []any{nonce, ct}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cold.sqlite")
			if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
				t.Fatal(err)
			}
			if tc.stmt != "" {
				db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
				if err != nil {
					t.Fatal(err)
				}
				result, err := db.ExecContext(ctx, tc.stmt, tc.args...)
				if e := db.Close(); err != nil || e != nil {
					t.Fatal(err, e)
				}
				if n, err := result.RowsAffected(); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
			if _, err := VerifyCustodySnapshotWithMasterKey(ctx, path, s.masterKey); (err == nil) != (tc.stmt == "") {
				t.Fatalf("unexpected verification: %v", err)
			}
		})
	}
}

// v0.7.6 signer schema 4 predates both Lighter tables.
func TestRestorePreLighterSigner(t *testing.T) {
	ctx := t.Context()
	open := func(key byte) *Service {
		s, err := NewService(Config{DataDir: t.TempDir(), FastKDF: true, FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{key}, 32)}, RPCTransport: multiEndpointMockTransport{}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	src, dst, refused := open(1), open(2), open(3)
	prepareBackupTest(t, src, dst, refused)
	const rpc = "https://api.devnet.solana.com"
	root, ws, err := src.CreateNativeWalletCluster(ctx, "legacy", 2, RoleTrading, rpc)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := src.ExportEncryptedRecovery(ctx, ws[1].ID, recoveryFixturePass, "owner"); err != nil {
		t.Fatal(err)
	}
	b, err := src.FetchBalance(ForRemovalBalance(ctx), ws[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := src.DeleteWallet(WithRemovalDigest(ctx, b.RemovalDigest), ws[1].ID); !ok || err != nil {
		t.Fatal(err)
	}
	snapshot := func(stmt string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "legacy.sqlite")
		if _, err := src.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.ExecContext(ctx, stmt)
		if e := db.Close(); err != nil || e != nil {
			t.Fatal(err, e)
		}
		return path
	}
	const drop = "DROP TABLE lighter_keys; DROP TABLE lighter_daily_usage;"
	for _, stmt := range []string{drop, "DROP TABLE lighter_keys; PRAGMA user_version=4", "DROP TABLE lighter_daily_usage; PRAGMA user_version=4"} {
		if _, err := VerifyCustodySnapshotWithMasterKey(ctx, snapshot(stmt), src.masterKey); err == nil {
			t.Fatal("accepted incomplete schema", stmt)
		}
	}
	t.Run("locked archive", func(t *testing.T) {
		locked := snapshot(`UPDATE signer_meta SET vault_lock='{"At":123,"Reason":"manual"}' WHERE id=1`)
		sealed, err := protectSnapshot(ctx, src.dir, src.cfg, locked, src.masterKey)
		if err != nil {
			t.Fatal(err)
		}
		defer clear(sealed)
		data, err := os.ReadFile(locked)
		if err != nil {
			t.Fatal(err)
		}
		original := bytes.Clone(refused.masterKey)
		defer clear(original)
		if _, err = refused.RestoreCustodyBackup(ctx, bytes.NewReader(data), sealed, "fixture"); !errors.Is(err, ErrVaultLocked) || !bytes.Equal(original, refused.masterKey) {
			t.Fatal("locked archive replaced signer or wrong error", err)
		}
	})
	const legacy = drop + " DROP TABLE evm_transfer_intents; DROP TABLE evm_token_daily_usage; ALTER TABLE signer_meta DROP COLUMN vault_lock; PRAGMA user_version=4"
	path := snapshot(legacy)
	if _, err := src.GenerateLighterAPIKey(ctx, LighterKeyRegisterRequest{AccountID: "held", Network: "testnet", ApiKeyIndex: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyCustodySnapshotWithMasterKey(ctx, snapshot(legacy), src.masterKey); err == nil {
		t.Fatal("ignored surviving Lighter registration")
	}
	sealed, err := protectSnapshot(ctx, src.dir, src.cfg, path, src.masterKey)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(sealed)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dst.RestoreCustodyBackup(ctx, bytes.NewReader(raw), sealed, "fixture"); err != nil {
		t.Fatal(err)
	}
	w, err := dst.GetWallet(ctx, ws[0].ID)
	if err != nil || w.PublicKey != ws[0].PublicKey {
		t.Fatal("lost retained child", err)
	}
	next, err := dst.DeriveNextClusterWallet(ctx, root, "next", RoleTrading, rpc)
	if err != nil || next.DerivationPath != FormatSolanaDerivationPath(2) {
		t.Fatal("reused deleted path", err)
	}

	locked, err := dst.LockVault(ctx, "legacy-recovery", "fixture")
	if err != nil || !locked.Locked {
		t.Error("first post-restore lock failed", err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	cold, err := NewService(dst.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer cold.Close()
	status, err := cold.GetVaultLockStatus(ctx)
	if err != nil || !status.Locked || status.LockedReason != "legacy-recovery" || status.LockedAt != locked.LockedAt || len(cold.masterKey) != 0 {
		t.Fatal("lost durable latch after cold reopen", err)
	}
	if _, err := cold.DeriveNextClusterWallet(ctx, root, "blocked", RoleTrading, rpc); !errors.Is(err, ErrVaultLocked) {
		t.Fatal("locked signer permitted derivation", err)
	}
}
