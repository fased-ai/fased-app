package custody

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSignerRestoreHDKeys(t *testing.T) {
	ctx := t.Context()
	src := recoveryFixture(t)
	root, children, err := src.CreateNativeWalletCluster(ctx, "fixture", 2, RoleTrading, recoveryFixtureRPC)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = src.CreateNativeWalletCluster(ctx, "restricted", 1, RoleVault, recoveryFixtureRPC); err != nil {
		t.Fatal(err)
	}
	n, c, err := src.sealBytes("custody-hd-root:"+root, bytes.Repeat([]byte{7}, 64))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "source.sqlite")
	if _, err := src.db.ExecContext(ctx, "VACUUM INTO ?", file); err != nil {
		t.Fatal(err)
	}
	master := bytes.Clone(src.masterKey)
	defer clear(master)
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ExcludeVaultKeysFromSnapshot(ctx, file); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyCustodySnapshotWithMasterKey(ctx, file, master); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stmt string
		args       []any
		valid      bool
	}{
		{"missing root", "DELETE FROM hd_roots WHERE id=?", []any{root}, false},
		{"corrupt root", "UPDATE hd_roots SET seed_ciphertext=x'00' WHERE id=?", []any{root}, false},
		{"different sealed root", "UPDATE hd_roots SET seed_nonce=?, seed_ciphertext=? WHERE id=?", []any{n, c, root}, false},
		{"detached path", "UPDATE wallets SET hd_root_id='' WHERE id=?", []any{children[0].ID}, false},
		{"wrong index", "UPDATE wallets SET derivation_path=? WHERE id=?", []any{FormatSolanaDerivationPath(1), children[0].ID}, false},
		{"reused index", "UPDATE hd_roots SET next_index=1 WHERE id=?", []any{root}, false},
		{"excluded child binding", "UPDATE wallets SET hd_root_id=? WHERE role='vault'", []any{root}, false},
		{"sparse retained paths", "UPDATE hd_roots SET next_index=10000 WHERE id=?", []any{root}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cold.sqlite")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
			if err != nil {
				t.Fatal(err)
			}
			res, err := db.ExecContext(ctx, tc.stmt, tc.args...)
			if e := db.Close(); err != nil || e != nil {
				t.Fatal(err, e)
			}
			if count, err := res.RowsAffected(); err != nil || count != 1 {
				t.Fatal(count, err)
			}
			if _, err := VerifyCustodySnapshotWithMasterKey(ctx, path, master); (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}
