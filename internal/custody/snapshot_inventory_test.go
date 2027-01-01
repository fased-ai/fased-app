package custody

import (
	"bytes"
	"testing"
)

func TestSnapshotVaultDisclosure(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{6}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	prepareBackupTest(t, s)
	if _, err = s.CreateNativeWallet(ctx, "fixture", RoleVault, OfficialMainnetRPC); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateNativeEVMWallet(ctx, EVMCreateWalletRequest{Name: "fixture", Role: EVMRoleVault}); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"wallet_keys", "evm_wallets"} {
		t.Run(table, func(t *testing.T) {
			if _, err := s.db.Exec("CREATE TRIGGER ignored BEFORE UPDATE ON " + table + " BEGIN SELECT RAISE(IGNORE); END"); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := s.db.Exec("DROP TRIGGER ignored"); err != nil {
					t.Fatal(err)
				}
			}()
			var b bytes.Buffer
			bundle, err := s.ExportCustodyBackup(ctx, &b, CustodyBackupOptions{ExcludeVaultKeys: true}, "fixture")
			defer clear(bundle.SealedKey)
			if err == nil || b.Len() != 0 {
				t.Errorf("ignored vault exclusion published %d bytes: %v", b.Len(), err)
			}
		})
	}
	for _, exclude := range []bool{true, false} {
		var b bytes.Buffer
		bundle, err := s.ExportCustodyBackup(ctx, &b, CustodyBackupOptions{ExcludeVaultKeys: exclude}, "fixture")
		clear(bundle.SealedKey)
		if err != nil || b.Len() == 0 || bundle.Meta.VaultWallets != 2 || bundle.Meta.VaultKeysExcluded != exclude {
			t.Fatal("valid export", exclude, err)
		}
	}
}

func TestSnapshotHDVaultDisclosure(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, KEKSource: m31KEKSource{key: bytes.Repeat([]byte{9}, 32)}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	prepareBackupTest(t, s)
	for _, role := range []string{RoleTrading, RoleVault} {
		if _, _, err := s.CreateNativeWalletCluster(ctx, "fixture "+role, 1, role, OfficialMainnetRPC); err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		bundle, err := s.ExportCustodyBackup(ctx, &b, CustodyBackupOptions{ExcludeVaultKeys: true}, "fixture")
		clear(bundle.SealedKey)
		if role == RoleVault {
			if err == nil || b.Len() != 0 {
				t.Fatalf("filtered archive retained root for vault child: %d bytes", b.Len())
			}
		} else if err != nil || b.Len() == 0 {
			t.Fatal("unrelated trading root", err)
		}
	}
	var b bytes.Buffer
	bundle, err := s.ExportCustodyBackup(ctx, &b, CustodyBackupOptions{}, "fixture")
	clear(bundle.SealedKey)
	if err != nil || bundle.Meta.HDRoots != 2 || b.Len() == 0 {
		t.Fatal("full archive", err)
	}
}
