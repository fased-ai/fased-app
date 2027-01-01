package custody

import (
	"bytes"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

// Older filtered backups could retain the HD seed while excluding
// unrelated standalone keys. Both conditions matter for recovery.
func TestSnapshotMixedVaultDisclosure(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, _, err := s.CreateNativeWalletCluster(ctx, "HD vault", 1, RoleVault, OfficialMainnetRPC); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "Standalone", Role: EVMRoleVault}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	meta := CustodyBackupMeta{SolanaWallets: 1, HDRoots: 1, EVMWallets: 1, VaultWallets: 2}
	if err := CheckSnapshotInventory(ctx, path, meta); err != nil {
		t.Fatal("full inventory", err)
	}
	if err := ExcludeVaultKeysFromSnapshot(ctx, path); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var retained, omitted bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM wallets w JOIN hd_roots r ON r.id=w.hd_root_id JOIN wallet_keys k ON k.wallet_id=w.id
 WHERE w.role='vault' AND length(r.seed_nonce)>0 AND length(r.seed_ciphertext)>0
 AND k.key_nonce IS X'' AND k.key_ciphertext IS X''),
 EXISTS(SELECT 1 FROM evm_wallets WHERE role='vault' AND custody=? AND key_nonce IS X'' AND key_ciphertext IS X'')`, EVMCustodyNativeSigner).Scan(&retained, &omitted)
	if err != nil || !retained || !omitted {
		t.Fatalf("retained HD root=%t omitted EVM key=%t err=%v", retained, omitted, err)
	}
	meta.VaultKeysExcluded = true
	if err := CheckSnapshotInventory(ctx, path, meta); !errors.Is(err, ErrVaultRootIncluded) {
		t.Fatalf("expected retained root warning, got %v", err)
	}

	// Reproduce the key layout installed by a legacy filtered restore.
	if _, err := s.db.ExecContext(ctx, `UPDATE wallet_keys SET key_nonce=X'',key_ciphertext=X''; UPDATE evm_wallets SET key_nonce=X'',key_ciphertext=X''`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		exclude bool
		code    string
	}{{false, "vault_keys_incomplete"}, {true, "vault_root_included"}} {
		var out bytes.Buffer
		bundle, err := s.ExportCustodyBackup(ctx, &out, CustodyBackupOptions{ExcludeVaultKeys: tc.exclude}, "fixture")
		defer clear(bundle.SealedKey)
		if err == nil || out.Len() != 0 || len(bundle.SealedKey) != 0 {
			t.Fatal("incomplete backup exported")
		}
		code, status := socketErrCodeAndStatus(err)
		if code != tc.code || status != 409 || !errors.Is(mapSentinelCode(code, ""), err) {
			t.Errorf("exclude=%t: lost recovery guidance %q %d", tc.exclude, code, status)
		}
	}
}
