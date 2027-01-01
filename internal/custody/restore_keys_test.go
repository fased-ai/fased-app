package custody

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSignerRestoreWalletKeys(t *testing.T) {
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
	sol, err := src.CreateNativeWallet(ctx, "synthetic", RoleTrading, OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "synthetic", Role: EVMRoleTrading}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.CreateNativeWallet(ctx, "excluded", RoleVault, OfficialMainnetRPC); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	bundle, err := src.ExportCustodyBackup(ctx, &buf, CustodyBackupOptions{ExcludeVaultKeys: true}, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(bundle.SealedKey)
	n, c, err := src.sealBytes("custody-key:"+sol.ID+":"+sol.PublicKey, bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, stmt string
		args       []any
	}{
		{"missing", "DELETE FROM wallet_keys WHERE wallet_id=?", []any{sol.ID}},
		{"wrong seed", "UPDATE wallet_keys SET key_nonce=?,key_ciphertext=? WHERE wallet_id=?", []any{n, c, sol.ID}},
		{"evm missing", "UPDATE evm_wallets SET key_nonce=x'',key_ciphertext=x''", nil},
		{"evm corrupted", "UPDATE evm_wallets SET key_nonce=zeroblob(12)", nil},
		{"partial exclusion", "UPDATE wallet_keys SET key_nonce=NULL WHERE wallet_id<>?", []any{sol.ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "snapshot.sqlite")
			if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", sqliteURI(path)+"?mode=rw")
			if err != nil {
				t.Fatal(err)
			}
			result, err := db.ExecContext(ctx, tc.stmt, tc.args...)
			if e := db.Close(); e != nil || err != nil {
				t.Fatal(err, e)
			}
			if rows, err := result.RowsAffected(); err != nil || rows != 1 {
				t.Fatal(rows, err)
			}
			if _, err := VerifyCustodySnapshotWithMasterKey(ctx, path, src.masterKey); err == nil {
				t.Error("accepted damaged keys")
			}
			if tc.name != "missing" {
				return
			}
			sealed, err := protectSnapshot(ctx, src.dir, src.cfg, path, src.masterKey)
			if err != nil {
				t.Fatal(err)
			}
			defer clear(sealed)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := dst.RestoreCustodyBackup(ctx, bytes.NewReader(data), sealed, "fixture"); err == nil || bytes.Equal(dst.masterKey, src.masterKey) {
				t.Fatal("installed missing key")
			}
		})
	}
	if _, err := dst.RestoreCustodyBackup(ctx, bytes.NewReader(buf.Bytes()), bundle.SealedKey, "fixture"); err != nil {
		t.Fatal(err)
	}
}
