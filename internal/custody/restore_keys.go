package custody

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/vault"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// The audit key proves the master belongs to the database, but individual
// wallets may still have missing, corrupt or incorrectly associated keys.
func verifySnapshotWalletKeys(ctx context.Context, db *sql.DB, master []byte) error {
	// 0.7.6 used schema 4 without Lighter. Only omit the venue when
	// both tables are absent and the layout predates later migrations.
	var preLighter bool
	if err := db.QueryRowContext(ctx, `SELECT user_version=4
 AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE lower(name) IN ('lighter_keys','lighter_daily_usage','evm_transfer_intents','evm_token_daily_usage'))
 AND NOT EXISTS(SELECT 1 FROM pragma_table_info('signer_meta') WHERE name='vault_lock' COLLATE NOCASE)
 FROM pragma_user_version`).Scan(&preLighter); err != nil {
		return err
	}
	retired := make(retiredHDPaths)
	if err := verifyRetainedInventory(ctx, db, retired, preLighter); err != nil {
		return err
	}
	if err := verifySnapshotHDKeys(ctx, db, master, retired); err != nil {
		return err
	}
	// Usage belongs to a specific API credential. An absent row must
	// not turn surviving spend into an apparently empty account.
	var orphan bool
	usageQuery := `SELECT
 EXISTS(SELECT 1 FROM hyperliquid_daily_usage u WHERE NOT EXISTS(SELECT 1 FROM hyperliquid_keys k WHERE k.account_id=u.account_id))`
	if !preLighter {
		usageQuery += ` OR EXISTS(SELECT 1 FROM lighter_daily_usage u WHERE NOT EXISTS(SELECT 1 FROM lighter_keys k WHERE k.account_id=u.account_id))`
	}
	if err := db.QueryRowContext(ctx, usageQuery).Scan(&orphan); err != nil {
		return err
	}
	if orphan {
		return errors.New("staged signer missing venue key for recorded usage")
	}
	keysQuery := `SELECT 'sol',w.id,w.public_key,w.role,k.key_nonce,k.key_ciphertext,
 k.key_nonce IS X'' AND k.key_ciphertext IS X''
 FROM wallets w LEFT JOIN wallet_keys k ON k.wallet_id=w.id WHERE w.custody=?
 UNION ALL SELECT 'evm',id,address,role,key_nonce,key_ciphertext,
 key_nonce IS X'' AND key_ciphertext IS X'' FROM evm_wallets WHERE custody=?
 UNION ALL SELECT 'hl',account_id,agent_address,'',key_nonce,key_ciphertext,0 FROM hyperliquid_keys`
	if !preLighter {
		keysQuery += ` UNION ALL SELECT 'lt',account_id,public_key_hex,'',key_nonce,key_ciphertext,0 FROM lighter_keys`
	}
	rows, err := db.QueryContext(ctx, keysQuery, CustodyNativeSigner, EVMCustodyNativeSigner)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var chain, id, address, role string
		var nonce, ciphertext []byte
		var excluded bool
		if err := rows.Scan(&chain, &id, &address, &role, &nonce, &ciphertext, &excluded); err != nil {
			return err
		}
		// ExcludeVaultKeysFromSnapshot writes two empty blobs, never NULL
		// and never a missing row. Do not relax this for trading wallets.
		if excluded && role == RoleVault {
			continue
		}
		if !matchesSnapshotKey(master, chain, id, address, nonce, ciphertext) {
			return errors.New("staged signer wallet key missing or mismatched")
		}
	}
	return rows.Err()
}

func matchesSnapshotKey(master []byte, chain, id, address string, nonce, ciphertext []byte) bool {
	var aad string
	switch chain {
	case "sol":
		aad = "custody-key:" + id + ":" + address
	case "evm":
		aad = "custody-evm:" + id + ":" + address
	case "hl":
		aad = "custody-hl:" + id
	case "lt":
		aad = "custody-lighter:" + id
	default:
		return false
	}
	key, err := vault.OpenAESGCM(master, nonce, ciphertext, []byte(aad))
	defer clear(key)
	if err != nil {
		return false
	}
	if chain == "lt" {
		sk, err := venuecrypto.LighterPrivateKeyFromLE40(key)
		if err != nil {
			return false
		}
		defer sk.SetInt64(0)
		want, err := venuecrypto.ParseLighterPubKeyHex(address)
		return err == nil && venuecrypto.LighterPubKeyFromScalar(sk) == want
	}
	if chain == "hl" || chain == "evm" {
		pub, _, err := venuecrypto.Secp256k1PublicKey(key)
		if err != nil {
			return false
		}
		derived, err := venuecrypto.EthereumAddressFromPublicKey(pub)
		return err == nil && strings.EqualFold(derived, address)
	}
	if len(key) != ed25519.SeedSize {
		return false
	}
	priv := ed25519.NewKeyFromSeed(key)
	defer clear(priv)
	return Base58Encode(priv[ed25519.SeedSize:]) == address
}

// Removed children leave legitimate gaps. Check every surviving path (even
// excluded vaults) and authenticate roots with no remaining children too.
func verifySnapshotHDKeys(ctx context.Context, db *sql.DB, master []byte, retired retiredHDPaths) error {
	rows, err := db.QueryContext(ctx, `SELECT r.id,r.seed_nonce,r.seed_ciphertext,r.next_index,
 w.derivation_path,w.public_key,w.custody,w.role
 FROM hd_roots r FULL OUTER JOIN
 (SELECT * FROM wallets WHERE hd_root_id<>'' OR derivation_path<>'') w
 ON w.hd_root_id=r.id ORDER BY r.id,w.derivation_path`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var seed []byte
	defer func() { clear(seed) }()
	var root string
	for rows.Next() {
		var id string
		var nonce, ct []byte
		var next int
		var path, address, custody, role sql.NullString
		if err := rows.Scan(&id, &nonce, &ct, &next, &path, &address, &custody, &role); err != nil {
			return errors.New("missing or invalid staged HD root")
		}
		if id == "" || next < 1 || next > maxHDPaths {
			return errors.New("invalid staged HD root bounds")
		}
		if root != id {
			clear(seed)
			seed, err = vault.OpenAESGCM(master, nonce, ct, []byte("custody-hd-root:"+id))
			if err != nil || len(seed) != 64 {
				return errors.New("invalid staged HD root key")
			}
			root = id
			for path, address := range retired[id] {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := verifyHDAddress(seed, next, path, address); err != nil {
					return err
				}
			}
			delete(retired, id)
		}
		if !path.Valid {
			continue
		}
		if custody.String != CustodyNativeSigner || !slices.Contains(hdRoleCodes[:], role.String) {
			return errors.New("invalid staged HD child")
		}
		if err := verifyHDAddress(seed, next, path.String, address.String); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(retired) != 0 {
		return errors.New("missing staged HD root for retired child")
	}
	return nil
}

func verifyHDAddress(seed []byte, next int, path, address string) error {
	// Round-trip the canonical path to reject alternate or extra components.
	index, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(path, "m/44'/501'/"), "'/0'"), 10, 32)
	if err != nil || index >= uint64(next) || path != FormatSolanaDerivationPath(uint32(index)) {
		return errors.New("invalid staged HD child")
	}
	child, err := DeriveSLIP10Ed25519(seed, SolanaDerivationPath(uint32(index)))
	if err != nil {
		return err
	}
	pub, priv := child.Ed25519KeyPair()
	child.Clear()
	clear(priv)
	if Base58Encode(pub) != address {
		return errors.New("staged HD root does not match child address")
	}
	return nil
}
