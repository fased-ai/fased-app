package custody

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
)

// Root ID -> canonical path -> public address. Deletion retires the wallet,
// but not its root or the index already allocated to that address.
type retiredHDPaths map[string]map[string]string

// Replay only explicit lifecycle facts in signer audit order. Timestamps
// can tie, and a venue account may rotate or register again after removal.
// Exported HD roots outlive individual child removals.
func verifyRetainedInventory(ctx context.Context, db *sql.DB, retired retiredHDPaths, preLighter bool) error {
	var missing bool
	query := `WITH lifecycle(action,kind,retained) AS (VALUES
 ('wallet_created','sol',1), ('wallet_deleted','sol',0),
 ('evm_wallet_created','evm',1), ('evm_wallet_deleted','evm',0),
 ('hyperliquid_key_registered','hl',1), ('hyperliquid_key_deleted','hl',0),
 ('lighter_key_registered','lt',1), ('lighter_key_deleted','lt',0),
 ('hd_root_recovery_exported','root',1)
 ), events AS (
 SELECT l.kind, json_extract(a.payload_json,'$.walletId') AS ref, l.retained,
 row_number() OVER (PARTITION BY l.kind,json_extract(a.payload_json,'$.walletId') ORDER BY a.rowid DESC) AS latest
 FROM audit_log a JOIN lifecycle l ON l.action=json_extract(a.payload_json,'$.action')
 )
 SELECT EXISTS(
 SELECT kind,ref FROM events WHERE latest=1 AND retained=1
 EXCEPT SELECT 'sol',id FROM wallets
 EXCEPT SELECT 'evm',id FROM evm_wallets
 EXCEPT SELECT 'hl','hl:'||account_id FROM hyperliquid_keys
 EXCEPT SELECT 'root',id FROM hd_roots`
	// Keep registration receipts in the required set even on legacy
	// layouts. An omitted table cannot satisfy a surviving registration.
	if !preLighter {
		query += ` EXCEPT SELECT 'lt','lighter:'||account_id FROM lighter_keys`
	}
	err := db.QueryRowContext(ctx, query+")").Scan(&missing)
	if err != nil {
		return err
	}
	if missing {
		return errors.New("staged signer missing wallet, root or venue key recorded in audit history")
	}
	return verifyCreatedWallets(ctx, db, retired)
}

// Only the two known signer-generated HD creation formats bind the path
// and root in v2 history. Never extract identity from free-form notes.
var hdCreation = regexp.MustCompile(`^(?:Derived|Restored) SLIP-0010 [a-z]+ wallet (m/44'/501'/[0-9]{1,4}'/0') \(([1-9A-HJ-NP-Za-km-z]{32,44}), root=(hdroot-[0-9a-f]{16}(?:[0-9a-f]{16})?)\) (?:pinned to [a-zA-Z0-9_-]+|from encrypted HD root backup)$`)

func verifyCreatedWallets(ctx context.Context, db *sql.DB, retired retiredHDPaths) error {
	// Older allocators reused deleted IDs. Retire earlier creation facts
	// only across a recorded deletion followed by a creation in that family.
	// Two creations without a deletion must still satisfy both receipts.
	rows, err := db.QueryContext(ctx, `WITH history AS (
 SELECT rowid AS seq,json_extract(payload_json,'$.walletId') AS ref,json_extract(payload_json,'$.action') AS action,
 json_extract(payload_json,'$.actor') AS actor,json_extract(payload_json,'$.summary') AS summary
 FROM audit_log WHERE json_extract(payload_json,'$.action') IN ('wallet_created','evm_wallet_created','wallet_deleted','evm_wallet_deleted')
 AND json_extract(payload_json,'$.entryHash') LIKE 'v2:%'
 ), generations AS (
 SELECT *,max(CASE WHEN action IN ('wallet_deleted','evm_wallet_deleted') THEN seq END) OVER family AS removed,
 max(CASE WHEN action IN ('wallet_created','evm_wallet_created') THEN seq END) OVER family AS newest
 FROM history WINDOW family AS (PARTITION BY ref, action IN ('evm_wallet_created','evm_wallet_deleted'))
 ), created AS (
 SELECT * FROM generations WHERE removed IS NULL OR removed>newest OR seq>removed
 )
 SELECT a.actor,a.summary,w.custody,w.hd_root_id,w.derivation_path,w.public_key,0
 FROM created a JOIN wallets w ON a.ref=w.id WHERE a.action='wallet_created'
 UNION ALL SELECT a.actor,a.summary,e.custody,'','','',0
 FROM created a JOIN evm_wallets e ON a.ref=e.id WHERE a.action='evm_wallet_created'
 UNION ALL SELECT actor,summary,'','','','',1 FROM generations
 WHERE action='wallet_created' AND actor IN ('owner-cluster-hd','owner-cluster-restore') AND seq<removed`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var actor, summary, custody, root, path, address string
		var deleted bool
		if err := rows.Scan(&actor, &summary, &custody, &root, &path, &address, &deleted); err != nil {
			return err
		}
		if deleted {
			parts := hdCreation.FindStringSubmatch(summary)
			if parts == nil {
				continue
			}
			root, path, address = parts[3], parts[1], parts[2]
			if retired[root] == nil {
				retired[root] = make(map[string]string)
			}
			if prior, ok := retired[root][path]; ok && prior != address {
				return errors.New("conflicting retired HD addresses")
			}
			retired[root][path] = address
			continue
		}
		switch actor {
		case "owner-create", "owner-restore", "owner-cli-import":
			if custody != CustodyNativeSigner {
				return errors.New("staged native wallet custody changed")
			}
		case "owner-cluster-hd", "owner-cluster-restore":
			if custody != CustodyNativeSigner || root == "" || path == "" {
				return errors.New("staged HD child lost its root or path")
			}
			if parts := hdCreation.FindStringSubmatch(summary); parts != nil && (parts[1] != path || parts[2] != address || parts[3] != root) {
				return errors.New("staged HD child differs from its creation receipt")
			}
		}
	}
	return rows.Err()
}
