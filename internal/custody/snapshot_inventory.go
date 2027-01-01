package custody

import (
	"context"
	"database/sql"
	"errors"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// ErrVaultRootIncluded prevents publishing a filtered backup from which
// the excluded private key can still be derived. Old archives remain restorable.
var ErrVaultRootIncluded = errors.New("An HD root can recreate vault keys. Keep the original backup. A filtered export is unavailable.")

// ErrVaultKeysIncomplete prevents a restored partial key set from masquerading as complete.
var ErrVaultKeysIncomplete = errors.New("Vault key records are incomplete. Keep the original backup and check your offline recovery material.")

// CheckSnapshotInventory compares the declared inventory with a private
// staging copy. Only counts and presence checks leave SQLite.
func CheckSnapshotInventory(ctx context.Context, path string, expected CustodyBackupMeta) error {
	db, err := sqliteutil.Open(path, sqliteutil.OpenOptions{ReadOnly: true, MaxOpenConns: 1})
	if err != nil {
		return err
	}
	defer db.Close()
	return checkSnapshotInventory(ctx, db, expected)
}

func checkSnapshotInventory(ctx context.Context, db *sql.DB, expected CustodyBackupMeta) error {
	version, err := signerSchema(ctx, db)
	if err != nil {
		return err
	}
	actual, err := countArchivedInventory(ctx, db, expected.VaultKeysExcluded, version)
	if err != nil {
		return err
	}
	if actual != expected {
		return errors.New("staged wallet inventory differs from backup metadata")
	}
	if err := checkVaultExclusion(ctx, db, expected.VaultKeysExcluded); err != nil {
		return err
	}
	if expected.VaultKeysExcluded {
		var linked bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM wallets WHERE role='vault' AND (hd_root_id<>'' OR derivation_path<>''))`).Scan(&linked); err != nil {
			return err
		}
		if linked {
			return ErrVaultRootIncluded
		}
	}
	return nil
}

func checkVaultExclusion(ctx context.Context, db *sql.DB, excluded bool) error {
	var mismatch bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM wallets w LEFT JOIN wallet_keys k ON k.wallet_id=w.id
 WHERE w.role='vault' AND w.custody=? AND NOT (
 CASE WHEN ? THEN k.key_nonce IS X'' AND k.key_ciphertext IS X''
 ELSE coalesce(length(k.key_nonce),0)>0 AND coalesce(length(k.key_ciphertext),0)>0 END)
 UNION ALL SELECT 1 FROM evm_wallets WHERE role='vault' AND custody=? AND NOT (
 CASE WHEN ? THEN key_nonce IS X'' AND key_ciphertext IS X''
 ELSE coalesce(length(key_nonce),0)>0 AND coalesce(length(key_ciphertext),0)>0 END))`, CustodyNativeSigner, excluded, EVMCustodyNativeSigner, excluded).Scan(&mismatch)
	if err != nil {
		return err
	}
	if mismatch {
		return ErrVaultKeysIncomplete
	}
	return nil
}
