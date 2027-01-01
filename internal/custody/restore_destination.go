package custody

import (
	"context"
	"errors"
	"fmt"
)

// A recovery factor authenticates the archive, not permission to overwrite
// another signer or roll back this one. Hot replacement is for a fresh
// destination only. Hold s.mu from this check through the database swap.
func (s *Service) checkRestoreDestinationLocked(ctx context.Context) error {
	version, err := signerSchema(ctx, s.db)
	if err != nil {
		return err
	}
	var hasLock, hasIntents bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_table_info('signer_meta') WHERE name='vault_lock' COLLATE NOCASE),
 EXISTS(SELECT 1 FROM sqlite_schema WHERE name='evm_transfer_intents' COLLATE NOCASE AND type='table')`).Scan(&hasLock, &hasIntents); err != nil {
		return fmt.Errorf("check signer lock schema: %w", err)
	}
	query := `SELECT
 owner_pw_hash IS NULL AND owner_pw_salt IS NULL
 AND owner_pw_time=0 AND owner_pw_memory=0 AND owner_pw_threads=0 AND idle_lock_minutes=0
 AND global_freeze=0 AND global_freeze_at=0 AND global_freeze_by='' AND global_freeze_reason=''
 AND default_rpc_status_json='' AND default_rpc_nonce IS NULL AND default_rpc_ciphertext IS NULL
 AND NOT EXISTS(SELECT 1 FROM evm_default_rpc)
 AND audit_count=0 AND audit_head_hash='' AND audit_anchor_mac=''
 AND NOT EXISTS(SELECT 1 FROM audit_log)
 AND NOT EXISTS(SELECT 1 FROM owner_passkeys)
 AND NOT EXISTS(SELECT 1 FROM wallets)
 AND NOT EXISTS(SELECT 1 FROM wallet_keys)
 AND NOT EXISTS(SELECT 1 FROM hd_roots)
 AND NOT EXISTS(SELECT 1 FROM evm_wallets)
 AND NOT EXISTS(SELECT 1 FROM hyperliquid_keys)
 AND NOT EXISTS(SELECT 1 FROM reviews)
 AND NOT EXISTS(SELECT 1 FROM ledger)
 AND NOT EXISTS(SELECT 1 FROM evm_ledger)
 AND NOT EXISTS(SELECT 1 FROM daily_usage)
 AND NOT EXISTS(SELECT 1 FROM daily_asset_usage)
 AND NOT EXISTS(SELECT 1 FROM evm_daily_usage)
 AND NOT EXISTS(SELECT 1 FROM hyperliquid_daily_usage)
 FROM signer_meta WHERE id=1`
	if version == 4 {
		// The common checks above plus these three empty tables account
		// for all 19 tables and every signer_meta field of a fresh 0.7.6
		// database. Refuse partial migrations and schema substitutes.
		query += `
 AND (SELECT count(*) FROM sqlite_schema WHERE type='table' AND name NOT GLOB 'sqlite_*')=19
 AND NOT EXISTS(SELECT 1 FROM sqlite_schema WHERE type IN ('view','trigger'))
 AND (SELECT count(*) FROM pragma_table_xinfo('signer_meta'))=22
 AND (SELECT count(*) FROM signer_meta)=1
 AND typeof(audit_hmac_nonce)='blob' AND length(audit_hmac_nonce)=12
 AND typeof(audit_hmac_ciphertext)='blob' AND length(audit_hmac_ciphertext)=48
 AND wen_mining_manifest_json='' AND wen_mining_manifest_seq=0 AND wen_mining_manifest_verified_at=0
 AND NOT EXISTS(SELECT 1 FROM mining_round_usage)
 AND NOT EXISTS(SELECT 1 FROM mining_fallback_gas)
 AND NOT EXISTS(SELECT 1 FROM tx_cache)`
	} else {
		query += `
 AND mainnet_live_enabled=0 AND mainnet_live_updated_at=0
 AND NOT EXISTS(SELECT 1 FROM lighter_keys)
 AND NOT EXISTS(SELECT 1 FROM evm_token_daily_usage)
 AND NOT EXISTS(SELECT 1 FROM lighter_daily_usage)`
	}
	if hasLock {
		query += " AND vault_lock=''"
	}
	// Transfer intents predate the lock migration. A locked-schema
	// destination missing its intents table cannot prove it is empty.
	if hasLock || hasIntents {
		query += " AND NOT EXISTS(SELECT 1 FROM evm_transfer_intents)"
	}
	var fresh bool
	err = s.db.QueryRowContext(ctx, query).Scan(&fresh)
	if err != nil {
		return fmt.Errorf("check signer restore destination: %w", err)
	}
	if !fresh {
		return errors.New("existing signer state must be preserved: restore into a fresh signer")
	}
	return nil
}
