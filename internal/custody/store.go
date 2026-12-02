package custody

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/vault"
	_ "modernc.org/sqlite"
)

const (
	vaultDirName    = "signer-vault"
	custodyDBName   = "custody.sqlite"
	masterKeyName   = "signer-master.key"
	masterKeyBytes  = 32
	recoveryFormat  = "fased-recovery/1"
	recoveryMinPass = 12
)

// Config configures the isolated custody signer vault.
type Config struct {
	DataDir              string
	DaemonMode           bool // Always true when launched via fased-signer daemon / fased-app signer-daemon
	FixtureMode          bool
	FastKDF              bool
	RequireOSKEK         bool
	RequireOwnerAuth     bool
	AllowMainnetCustody  bool // Must be explicitly enabled (--allow-mainnet-custody) to sign non-WEN Mainnet-Beta transactions in daemon mode
	MinOwnerPassChars    int  // Optional local-only minimum owner password length (6..12; defaults to 12)
	AllowLoopbackRPC     bool
	KEKSource            providersecrets.Source        // Optional override in tests
	SocketPath           string                        // Optional explicit socket path reported in status
	RPCTransport         http.RoundTripper             // Tests only
	ManifestVerifyKeys   map[string]string             // Optional test-only manifest trust key overrides
	OnRPCUsage           RPCUsageFunc                  // Optional telemetry/quota hook invoked on upstream RPC calls
	CheckRPCQuota        RPCQuotaCheckFunc             // Optional fail-closed quota guard evaluated before upstream RPC calls
	SOLPriceUSD          func(context.Context) float64 // Optional live SOL/USD oracle callback (falls back to 5m DAS cache then $250 ceiling)
	BroadcastRebroadcast *onchain.RebroadcastConfig    // Optional override for bounded broadcast retries (tests/tuning)
	Now                  func() time.Time
}

// Service owns private wallet keys, encrypted execution RPCs, fail-closed policies,
// immutable transaction reviews, and the durable broadcast ledger.
type Service struct {
	dir               string
	lockFile          *os.File
	db                *sql.DB
	masterKey         []byte
	auditHMACKey      []byte
	kekProtection     string
	cfg               Config
	now               func() time.Time
	rpcRT             *rpcRuntime
	mu                sync.Mutex
	proofMu           sync.Mutex
	ownerProofs       map[string]ownerProofEntry
	passkeyChallenges map[string]passkeyChallengeEntry
	kdfSlots          chan struct{}
	authFailMu        sync.Mutex
	authFailTimes     []time.Time
	authConsecFails   int
	authLockUntil     time.Time
	bpfVerifiedMu     sync.Mutex
	bpfVerified       map[string]int64
	closed            bool
	kdfTime           uint32
	kdfMemory         uint32
	kdfThreads        uint8
}

func sqliteURI(path string) string {
	slashPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	escaped := strings.ReplaceAll(slashPath, "?", "%3F")
	escaped = strings.ReplaceAll(escaped, "#", "%23")
	return "file://" + escaped
}

func randomHexID(prefix string, nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(b), nil
}

// NewService opens <dataDir>/signer-vault/ with mode 0o700 dir and 0o600 key/SQLite files.
func NewService(cfg Config) (*Service, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, errors.New("custody DataDir required")
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	dir := filepath.Join(cfg.DataDir, vaultDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	lockFile, err := acquireVaultLock(dir)
	if err != nil {
		return nil, err
	}

	ctxInit, cancelInit := context.WithTimeout(context.Background(), 5*time.Second)
	masterKey, kekProt, err := loadOrCreateMasterKeyWithKEK(ctxInit, dir, cfg)
	cancelInit()
	if err != nil {
		releaseVaultLock(lockFile)
		return nil, err
	}

	dbPath := filepath.Join(dir, custodyDBName)
	dsn := sqliteURI(dbPath) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		clear(masterKey)
		releaseVaultLock(lockFile)
		return nil, err
	}
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const schema = `
CREATE TABLE IF NOT EXISTS wallets (
	id TEXT PRIMARY KEY,
	handle TEXT UNIQUE NOT NULL,
	name TEXT NOT NULL,
	custody TEXT NOT NULL,
	role TEXT NOT NULL,
	public_key TEXT UNIQUE NOT NULL,
	hd_root_id TEXT NOT NULL DEFAULT '',
	derivation_path TEXT NOT NULL DEFAULT '',
	policy_json TEXT NOT NULL,
	policy_acknowledged INTEGER NOT NULL DEFAULT 1,
	connections_json TEXT NOT NULL,
	rpc_status_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS hd_roots (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	seed_nonce BLOB NOT NULL,
	seed_ciphertext BLOB NOT NULL,
	next_index INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hyperliquid_keys (
	account_id TEXT PRIMARY KEY,
	main_address TEXT NOT NULL DEFAULT '',
	agent_address TEXT NOT NULL,
	network TEXT NOT NULL DEFAULT 'testnet',
	key_nonce BLOB NOT NULL,
	key_ciphertext BLOB NOT NULL,
	last_nonce INTEGER NOT NULL DEFAULT 0,
	max_notional_micro_usd INTEGER NOT NULL DEFAULT 0,
	max_leverage INTEGER NOT NULL DEFAULT 5,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS wallet_keys (
	wallet_id TEXT PRIMARY KEY REFERENCES wallets(id) ON DELETE CASCADE,
	key_nonce BLOB,
	key_ciphertext BLOB,
	rpc_nonce BLOB NOT NULL,
	rpc_ciphertext BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS reviews (
	id TEXT PRIMARY KEY,
	wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
	status TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_reviews_wallet ON reviews (wallet_id, created_at DESC);

CREATE TABLE IF NOT EXISTS ledger (
	id TEXT PRIMARY KEY,
	review_id TEXT NOT NULL,
	wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
	cluster TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ledger_wallet ON ledger (wallet_id, created_at DESC);

CREATE TABLE IF NOT EXISTS daily_usage (
	wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
	cluster TEXT NOT NULL DEFAULT '',
	day_utc TEXT NOT NULL,
	spent_raw INTEGER NOT NULL DEFAULT 0,
	reserved_raw INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (wallet_id, cluster, day_utc)
);

CREATE TABLE IF NOT EXISTS daily_asset_usage (
	wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
	cluster TEXT NOT NULL DEFAULT '',
	asset_key TEXT NOT NULL,
	day_utc TEXT NOT NULL,
	spent_raw INTEGER NOT NULL DEFAULT 0,
	reserved_raw INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (wallet_id, cluster, asset_key, day_utc)
);

CREATE TABLE IF NOT EXISTS mining_round_usage (
	wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
	cluster TEXT NOT NULL,
	round_slot INTEGER NOT NULL,
	spent_lamports INTEGER NOT NULL DEFAULT 0,
	reserved_lamports INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (wallet_id, cluster, round_slot)
);

CREATE TABLE IF NOT EXISTS signer_meta (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	owner_pw_salt BLOB,
	owner_pw_hash BLOB,
	owner_pw_time INTEGER NOT NULL DEFAULT 0,
	owner_pw_memory INTEGER NOT NULL DEFAULT 0,
	owner_pw_threads INTEGER NOT NULL DEFAULT 0,
	audit_hmac_nonce BLOB,
	audit_hmac_ciphertext BLOB,
	audit_head_hash TEXT NOT NULL DEFAULT '',
	audit_count INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS owner_passkeys (
	credential_id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	rp_id TEXT NOT NULL,
	alg INTEGER NOT NULL,
	pub_key_json TEXT NOT NULL,
	sign_count INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS audit_log (
	id TEXT PRIMARY KEY,
	wallet_id TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	timestamp INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_wallet ON audit_log (wallet_id, timestamp DESC);
`
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close()
		clear(masterKey)
		releaseVaultLock(lockFile)
		return nil, err
	}
	if err := os.Chmod(dbPath, 0o600); err != nil && !os.IsNotExist(err) {
		_ = db.Close()
		clear(masterKey)
		releaseVaultLock(lockFile)
		return nil, err
	}

	kdfT, kdfM, kdfP := vault.ProdKDFTime, vault.ProdKDFMemory, vault.ProdKDFThreads
	if cfg.FastKDF {
		kdfT, kdfM, kdfP = 1, 64, 1
	}
	svc := &Service{
		dir:               dir,
		lockFile:          lockFile,
		db:                db,
		masterKey:         masterKey,
		kekProtection:     kekProt,
		cfg:               cfg,
		now:               nowFn,
		rpcRT:             newRPCRuntime(cfg.OnRPCUsage, cfg.CheckRPCQuota),
		ownerProofs:       make(map[string]ownerProofEntry),
		passkeyChallenges: make(map[string]passkeyChallengeEntry),
		bpfVerified:       make(map[string]int64),
		kdfSlots:          make(chan struct{}, 2),
		kdfTime:           kdfT,
		kdfMemory:         kdfM,
		kdfThreads:        kdfP,
	}
	if err := svc.initSignerMetaLocked(ctx); err != nil {
		_ = svc.Close()
		return nil, err
	}
	return svc, nil
}

func (s *Service) initSignerMetaLocked(ctx context.Context) error {
	// Idempotent schema migration for pre-Wave-S3/S5/S6 custody vaults.
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN audit_head_hash TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN audit_count INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN audit_anchor_mac TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN global_freeze INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN global_freeze_reason TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN global_freeze_by TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN global_freeze_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN wen_mining_manifest_json TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN wen_mining_manifest_seq INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN wen_mining_manifest_verified_at INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN default_rpc_status_json TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN default_rpc_nonce BLOB`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN default_rpc_ciphertext BLOB`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE ledger ADD COLUMN cluster TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE wallets ADD COLUMN hd_root_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `ALTER TABLE wallets ADD COLUMN derivation_path TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS hd_roots (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		seed_nonce BLOB NOT NULL,
		seed_ciphertext BLOB NOT NULL,
		next_index INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	)`)
	_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS hyperliquid_keys (
		account_id TEXT PRIMARY KEY,
		main_address TEXT NOT NULL DEFAULT '',
		agent_address TEXT NOT NULL,
		network TEXT NOT NULL DEFAULT 'testnet',
		key_nonce BLOB NOT NULL,
		key_ciphertext BLOB NOT NULL,
		last_nonce INTEGER NOT NULL DEFAULT 0,
		max_notional_micro_usd INTEGER NOT NULL DEFAULT 0,
		max_leverage INTEGER NOT NULL DEFAULT 5,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	)`)
	if err := s.migrateDailyUsageClusterLocked(ctx); err != nil {
		return err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE signer_meta SET wen_mining_manifest_json = lv1x_manifest_json, wen_mining_manifest_seq = lv1x_manifest_seq, wen_mining_manifest_verified_at = lv1x_manifest_verified_at WHERE id = 1 AND wen_mining_manifest_json = '' AND lv1x_manifest_json != ''`)
	_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS mining_round_usage (
		wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
		cluster TEXT NOT NULL,
		round_slot INTEGER NOT NULL,
		spent_lamports INTEGER NOT NULL DEFAULT 0,
		reserved_lamports INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (wallet_id, cluster, round_slot)
	)`)
	_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS mining_fallback_gas (
		wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
		day_utc TEXT NOT NULL,
		spent_lamports INTEGER NOT NULL DEFAULT 0,
		reserved_lamports INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (wallet_id, day_utc)
	)`)
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO signer_meta (id) VALUES (1)`); err != nil {
		return err
	}
	// Backfill anchored audit head/count for existing vaults upgraded from pre-Wave-S3.
	var anchoredCount int
	var anchoredHead string
	if err := s.db.QueryRowContext(ctx, `SELECT audit_count, audit_head_hash FROM signer_meta WHERE id = 1`).Scan(&anchoredCount, &anchoredHead); err == nil && anchoredCount == 0 && anchoredHead == "" {
		var actualCount int
		if s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM audit_log`).Scan(&actualCount) == nil && actualCount > 0 {
			var lastRaw string
			if s.db.QueryRowContext(ctx, `SELECT payload_json FROM audit_log ORDER BY rowid DESC LIMIT 1`).Scan(&lastRaw) == nil {
				var last AuditEntry
				if json.Unmarshal([]byte(lastRaw), &last) == nil && last.EntryHash != "" {
					_, _ = s.db.ExecContext(ctx, `UPDATE signer_meta SET audit_head_hash = ?, audit_count = ? WHERE id = 1`, last.EntryHash, actualCount)
				}
			}
		}
	}
	var nonce, ct []byte
	if err := s.db.QueryRowContext(ctx, `SELECT audit_hmac_nonce, audit_hmac_ciphertext FROM signer_meta WHERE id = 1`).Scan(&nonce, &ct); err != nil {
		return err
	}
	if len(nonce) == 12 && len(ct) > 0 {
		key, err := s.openBytes("fased-audit-hmac-key:v1", nonce, ct)
		if err != nil || len(key) != 32 {
			return errors.New("corrupt sealed audit HMAC key")
		}
		s.auditHMACKey = key
		return nil
	}
	key, err := vault.RandomBytes(32)
	if err != nil {
		return err
	}
	n, c, err := s.sealBytes("fased-audit-hmac-key:v1", key)
	if err != nil {
		clear(key)
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE signer_meta SET audit_hmac_nonce = ?, audit_hmac_ciphertext = ? WHERE id = 1`, n, c); err != nil {
		clear(key)
		return err
	}
	s.auditHMACKey = key
	return nil
}

func (s *Service) tableHasColumnLocked(ctx context.Context, table, column string) (bool, error) {
	rows, err := s.db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			cid        int
			name, ctyp string
			notNull    int
			dflt       sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &ctyp, &notNull, &dflt, &pk); err == nil {
			if strings.EqualFold(name, column) {
				return true, nil
			}
		}
	}
	return false, rows.Err()
}

func (s *Service) migrateDailyUsageClusterLocked(ctx context.Context) error {
	// Resolve existing wallets' cluster so pre-Phase-1 rows migrate under their actual cluster.
	walletClusters := make(map[string]string)
	if wRows, err := s.db.QueryContext(ctx, `SELECT id, rpc_status_json FROM wallets`); err == nil {
		for wRows.Next() {
			var id, raw string
			if wRows.Scan(&id, &raw) == nil {
				var st WalletRPCStatus
				_ = json.Unmarshal([]byte(raw), &st)
				walletClusters[id] = firstStr(st.Cluster, "mainnet-beta")
			}
		}
		_ = wRows.Close()
	}

	if has, err := s.tableHasColumnLocked(ctx, "daily_usage", "cluster"); err == nil && !has {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE daily_usage_v2 (
			wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
			cluster TEXT NOT NULL DEFAULT '',
			day_utc TEXT NOT NULL,
			spent_raw INTEGER NOT NULL DEFAULT 0,
			reserved_raw INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (wallet_id, cluster, day_utc)
		)`); err != nil {
			_ = tx.Rollback()
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT wallet_id, day_utc, spent_raw, reserved_raw FROM daily_usage`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		type oldRow struct {
			wid, day   string
			spent, res uint64
		}
		var legacy []oldRow
		for rows.Next() {
			var r oldRow
			if rows.Scan(&r.wid, &r.day, &r.spent, &r.res) == nil {
				legacy = append(legacy, r)
			}
		}
		_ = rows.Close()
		for _, r := range legacy {
			cl := firstStr(walletClusters[r.wid], "mainnet-beta")
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO daily_usage_v2 (wallet_id, cluster, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, ?)`, r.wid, cl, r.day, r.spent, r.res); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE daily_usage`); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE daily_usage_v2 RENAME TO daily_usage`); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}

	if has, err := s.tableHasColumnLocked(ctx, "daily_asset_usage", "cluster"); err == nil && !has {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE daily_asset_usage_v2 (
			wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
			cluster TEXT NOT NULL DEFAULT '',
			asset_key TEXT NOT NULL,
			day_utc TEXT NOT NULL,
			spent_raw INTEGER NOT NULL DEFAULT 0,
			reserved_raw INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (wallet_id, cluster, asset_key, day_utc)
		)`); err != nil {
			_ = tx.Rollback()
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT wallet_id, asset_key, day_utc, spent_raw, reserved_raw FROM daily_asset_usage`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		type oldAssetRow struct {
			wid, asset, day string
			spent, res      uint64
		}
		var legacy []oldAssetRow
		for rows.Next() {
			var r oldAssetRow
			if rows.Scan(&r.wid, &r.asset, &r.day, &r.spent, &r.res) == nil {
				legacy = append(legacy, r)
			}
		}
		_ = rows.Close()
		for _, r := range legacy {
			cl := firstStr(walletClusters[r.wid], "mainnet-beta")
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO daily_asset_usage_v2 (wallet_id, cluster, asset_key, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, ?, ?)`, r.wid, cl, r.asset, r.day, r.spent, r.res); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE daily_asset_usage`); err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE daily_asset_usage_v2 RENAME TO daily_asset_usage`); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) isGlobalFrozenLocked(ctx context.Context) (bool, string) {
	if s.db == nil {
		return true, "custody store closed"
	}
	var active int
	var reason string
	if err := s.db.QueryRowContext(ctx, `SELECT global_freeze, global_freeze_reason FROM signer_meta WHERE id = 1`).Scan(&active, &reason); err != nil {
		return false, ""
	}
	return active != 0, reason
}

// GetGlobalFreeze reports the signer-authoritative global emergency freeze latch.
func (s *Service) GetGlobalFreeze(ctx context.Context) (GlobalFreezeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return GlobalFreezeState{}, errors.New("custody store closed")
	}
	var active int
	var st GlobalFreezeState
	if err := s.db.QueryRowContext(ctx, `SELECT global_freeze, global_freeze_reason, global_freeze_by, global_freeze_at FROM signer_meta WHERE id = 1`).Scan(&active, &st.Reason, &st.UpdatedBy, &st.UpdatedAt); err != nil {
		return GlobalFreezeState{}, err
	}
	st.Active = active != 0
	return st, nil
}

// SetGlobalFreeze latches or clears the signer-authoritative global emergency freeze.
func (s *Service) SetGlobalFreeze(ctx context.Context, active bool, reason, actor string) (GlobalFreezeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return GlobalFreezeState{}, errors.New("custody store closed")
	}
	nowSec := s.now().UTC().Unix()
	cleanReason := strings.TrimSpace(reason)
	if active && cleanReason == "" {
		cleanReason = "Global emergency freeze"
	}
	cleanActor := firstStr(actor, "owner")
	flag := 0
	if active {
		flag = 1
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE signer_meta SET global_freeze = ?, global_freeze_reason = ?, global_freeze_by = ?, global_freeze_at = ? WHERE id = 1`,
		flag, cleanReason, cleanActor, nowSec,
	); err != nil {
		return GlobalFreezeState{}, err
	}
	action := "global_freeze_cleared"
	if active {
		action = "global_freeze_activated"
	}
	if err := s.appendAuditLocked(ctx, "global", action, cleanActor, cleanReason, ""); err != nil {
		return GlobalFreezeState{}, err
	}
	return GlobalFreezeState{
		Active:    active,
		Reason:    cleanReason,
		UpdatedBy: cleanActor,
		UpdatedAt: nowSec,
	}, nil
}

// SecurityStatus reports KEK protection and signer process isolation posture.
func (s *Service) SecurityStatus(ctx context.Context) (SecurityStatus, error) {
	hasOwner, _ := s.HasOwnerAuth(ctx)
	passkeys, _ := s.ListOwnerPasskeys(ctx)
	return SecurityStatus{
		ProcessIsolated:   false,
		KEKProtection:     firstStr(s.kekProtection, KEKFileDevOnly),
		OwnerAuthEnforced: hasOwner || len(passkeys) > 0 || s.cfg.RequireOwnerAuth,
		PasskeyCount:      len(passkeys),
		PasskeyEnabled:    len(passkeys) > 0,
		SocketPath:        s.cfg.SocketPath,
		AllowedPeerUID:    os.Getuid(),
	}, nil
}

// SetFastKDFForTests lowers Argon2id parameters strictly inside automated tests.
func (s *Service) SetFastKDFForTests() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kdfTime = 1
	s.kdfMemory = 64
	s.kdfThreads = 1
}

// Dir returns the isolated signer directory path.
func (s *Service) Dir() string {
	return s.dir
}

// Close closes SQLite and clears the in-memory master key.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	clear(s.masterKey)
	clear(s.auditHMACKey)
	s.proofMu.Lock()
	clear(s.ownerProofs)
	clear(s.passkeyChallenges)
	s.proofMu.Unlock()
	var dbErr error
	if s.db != nil {
		dbErr = s.db.Close()
		s.db = nil
	}
	if s.lockFile != nil {
		releaseVaultLock(s.lockFile)
		s.lockFile = nil
	}
	return dbErr
}

type sealedRPCPayload struct {
	PrimaryURL  string `json:"primaryUrl"`
	FallbackURL string `json:"fallbackUrl,omitempty"`
}

func (s *Service) sealBytes(aadLabel string, plain []byte) (nonce, ct []byte, err error) {
	nonce, err = vault.RandomBytes(12)
	if err != nil {
		return nil, nil, err
	}
	ct, err = vault.SealAESGCM(s.masterKey, nonce, plain, []byte(aadLabel))
	if err != nil {
		return nil, nil, err
	}
	return nonce, ct, nil
}

func (s *Service) openBytes(aadLabel string, nonce, ct []byte) ([]byte, error) {
	return vault.OpenAESGCM(s.masterKey, nonce, ct, []byte(aadLabel))
}

func (s *Service) dayUTC() string {
	return s.now().UTC().Format("2006-01-02")
}

type sqlExecQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func computeAuditEntryHashV1(prevHash string, entry AuditEntry) string {
	canon := AuditEntry{
		ID:         entry.ID,
		WalletID:   entry.WalletID,
		Action:     entry.Action,
		Actor:      entry.Actor,
		Summary:    entry.Summary,
		PolicyHash: entry.PolicyHash,
		Timestamp:  entry.Timestamp,
		PrevHash:   prevHash,
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(append([]byte("fased-audit-chain:v1:"+prevHash+"\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

func computeAuditEntryHashV2(hmacKey []byte, prevHash string, entry AuditEntry) string {
	canon := AuditEntry{
		ID:         entry.ID,
		WalletID:   entry.WalletID,
		Action:     entry.Action,
		Actor:      entry.Actor,
		Summary:    entry.Summary,
		PolicyHash: entry.PolicyHash,
		Timestamp:  entry.Timestamp,
		PrevHash:   prevHash,
	}
	raw, _ := json.Marshal(canon)
	mac := hmac.New(sha256.New, hmacKey)
	_, _ = mac.Write([]byte("fased-audit-chain:v2:" + prevHash + "\x00"))
	_, _ = mac.Write(raw)
	return "v2:" + hex.EncodeToString(mac.Sum(nil))
}

func computeAuditAnchorMAC(hmacKey []byte, count int, headHash string) string {
	mac := hmac.New(sha256.New, hmacKey)
	_, _ = mac.Write([]byte(fmt.Sprintf("fased-audit-anchor:v1:%d:%s", count, headHash)))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) appendAuditExecLocked(ctx context.Context, q sqlExecQuerier, walletID, action, actor, summary, policyHash string) error {
	id, err := randomHexID("aud", 8)
	if err != nil {
		return err
	}
	var prevHash string
	var prevRaw string
	if err := q.QueryRowContext(ctx, `SELECT payload_json FROM audit_log ORDER BY rowid DESC LIMIT 1`).Scan(&prevRaw); err == nil && prevRaw != "" {
		var prev AuditEntry
		if json.Unmarshal([]byte(prevRaw), &prev) == nil && prev.EntryHash != "" {
			prevHash = prev.EntryHash
		}
	}
	entry := AuditEntry{
		ID:         id,
		WalletID:   walletID,
		Action:     action,
		Actor:      actor,
		Summary:    summary,
		PolicyHash: policyHash,
		Timestamp:  s.now().UTC().Unix(),
		PrevHash:   prevHash,
	}
	if len(s.auditHMACKey) == 32 {
		entry.EntryHash = computeAuditEntryHashV2(s.auditHMACKey, prevHash, entry)
	} else {
		entry.EntryHash = computeAuditEntryHashV1(prevHash, entry)
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx,
		`INSERT INTO audit_log(id, wallet_id, payload_json, timestamp) VALUES (?, ?, ?, ?)`,
		entry.ID, entry.WalletID, string(raw), entry.Timestamp,
	); err != nil {
		return err
	}
	var curCount int
	_ = q.QueryRowContext(ctx, `SELECT audit_count FROM signer_meta WHERE id = 1`).Scan(&curCount)
	nextCount := curCount + 1
	anchorMAC := ""
	if len(s.auditHMACKey) == 32 {
		anchorMAC = computeAuditAnchorMAC(s.auditHMACKey, nextCount, entry.EntryHash)
	}
	_, err = q.ExecContext(ctx,
		`UPDATE signer_meta SET audit_head_hash = ?, audit_count = ?, audit_anchor_mac = ? WHERE id = 1`,
		entry.EntryHash, nextCount, anchorMAC,
	)
	return err
}

func (s *Service) appendAuditLocked(ctx context.Context, walletID, action, actor, summary, policyHash string) error {
	return s.appendAuditExecLocked(ctx, s.db, walletID, action, actor, summary, policyHash)
}

// VerifyAuditChain walks the tamper-evident audit log in insertion order, verifies every link
// (HMAC-SHA256 v2 keyed by signer-sealed audit key, forbidding v1 downgrade after v2), and
// verifies the final head hash, row count, and keyed HMAC anchor against signer_meta to detect truncation.
func (s *Service) VerifyAuditChain(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return 0, errors.New("custody store closed")
	}
	var expectedHead string
	var expectedCount int
	var anchorMAC string
	if err := s.db.QueryRowContext(ctx, `SELECT audit_head_hash, audit_count, audit_anchor_mac FROM signer_meta WHERE id = 1`).Scan(&expectedHead, &expectedCount, &anchorMAC); err != nil {
		return 0, fmt.Errorf("read audit anchor: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload_json FROM audit_log ORDER BY rowid ASC`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	prevHash := ""
	count := 0
	seenV2 := false
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return count, err
		}
		var e AuditEntry
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			return count, fmt.Errorf("corrupt audit entry at index %d: %w", count, err)
		}
		if e.PrevHash != prevHash {
			return count, fmt.Errorf("audit chain broken at %s: prevHash mismatch", e.ID)
		}
		var expected string
		if strings.HasPrefix(e.EntryHash, "v2:") {
			if len(s.auditHMACKey) != 32 {
				return count, fmt.Errorf("audit entry %s requires HMAC key", e.ID)
			}
			expected = computeAuditEntryHashV2(s.auditHMACKey, prevHash, e)
			seenV2 = true
		} else {
			if seenV2 {
				return count, fmt.Errorf("audit entry %s downgraded to unkeyed v1 hash", e.ID)
			}
			expected = computeAuditEntryHashV1(prevHash, e)
		}
		if !hmac.Equal([]byte(e.EntryHash), []byte(expected)) {
			return count, fmt.Errorf("audit entry %s hash tampered", e.ID)
		}
		prevHash = e.EntryHash
		count++
	}
	if err := rows.Err(); err != nil {
		return count, err
	}
	if count != expectedCount || !hmac.Equal([]byte(prevHash), []byte(expectedHead)) {
		return count, fmt.Errorf("audit chain truncated or head mismatch (got count=%d, want count=%d)", count, expectedCount)
	}
	if anchorMAC != "" && len(s.auditHMACKey) == 32 {
		wantAnchor := computeAuditAnchorMAC(s.auditHMACKey, expectedCount, expectedHead)
		if !hmac.Equal([]byte(anchorMAC), []byte(wantAnchor)) {
			return count, errors.New("audit anchor HMAC tampered")
		}
	}
	return count, nil
}

func (s *Service) getWalletLocked(ctx context.Context, idOrHandle string) (WalletPublic, error) {
	clean := strings.TrimSpace(idOrHandle)
	cleanID := strings.TrimPrefix(clean, "@wallet:")
	var (
		w      WalletPublic
		polRaw string
		ackInt int
		conRaw string
		rpcRaw string
	)
	err := s.db.QueryRowContext(ctx, `
SELECT id, handle, name, custody, role, public_key, hd_root_id, derivation_path, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at
FROM wallets WHERE id = ? OR handle = ?`, cleanID, clean).Scan(
		&w.ID, &w.Handle, &w.Name, &w.Custody, &w.Role, &w.PublicKey,
		&w.HDRootID, &w.DerivationPath,
		&polRaw, &ackInt, &conRaw, &rpcRaw, &w.CreatedAt, &w.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return WalletPublic{}, ErrWalletNotFound
	}
	if err != nil {
		return WalletPublic{}, err
	}
	w.PolicyAcknowledged = ackInt != 0
	_ = json.Unmarshal([]byte(polRaw), &w.Policy)
	w.Policy.Operations = normalizeMiningOps(w.Policy.Operations)
	_ = json.Unmarshal([]byte(conRaw), &w.Connections)
	_ = json.Unmarshal([]byte(rpcRaw), &w.RPC)
	if w.RPC.UsingDefaultRPC || !w.RPC.Configured {
		if defRPC, dErr := s.getDefaultRPCStatusLocked(ctx); dErr == nil && defRPC.Configured {
			defRPC.UsingDefaultRPC = true
			w.RPC = defRPC
		}
	}

	day := s.dayUTC()
	cluster := firstStr(w.RPC.Cluster, "mainnet-beta")
	w.DayUTC = day
	_ = s.db.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_usage WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, w.ID, cluster, day).
		Scan(&w.DailySpentLamports, &w.DailyReservedLamports)
	if tRows, tErr := s.db.QueryContext(ctx, `SELECT asset_key, spent_raw, reserved_raw FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, w.ID, cluster, day); tErr == nil {
		for tRows.Next() {
			var aKey string
			var sp, res uint64
			if tRows.Scan(&aKey, &sp, &res) == nil && strings.HasPrefix(aKey, "spl:") {
				if w.DailyTokenUsage == nil {
					w.DailyTokenUsage = make(map[string]TokenDailyUsage)
				}
				w.DailyTokenUsage[strings.TrimPrefix(aKey, "spl:")] = TokenDailyUsage{
					SpentRaw:    sp,
					ReservedRaw: res,
				}
			}
		}
		_ = tRows.Close()
	}
	w.Capabilities = ComputeWalletCapabilities(w)
	return w, nil
}

// ListWallets returns all public wallet metadata with daily signer usage.
func (s *Service) ListWallets(ctx context.Context) ([]WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM wallets ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if sErr := rows.Scan(&id); sErr == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	out := make([]WalletPublic, 0, len(ids))
	for _, id := range ids {
		w, gErr := s.getWalletLocked(ctx, id)
		if gErr == nil {
			out = append(out, w)
		}
	}
	return out, nil
}

// GetWallet returns public wallet metadata for id or @wallet:<id>.
func (s *Service) GetWallet(ctx context.Context, idOrHandle string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	return s.getWalletLocked(ctx, idOrHandle)
}

// GetReview returns an immutable prepared transaction review for walletID/reviewID.
func (s *Service) GetReview(ctx context.Context, walletID, reviewID string) (WalletReview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletReview{}, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletReview{}, err
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, strings.TrimSpace(reviewID), w.ID).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return WalletReview{}, ErrReviewNotFound
	} else if err != nil {
		return WalletReview{}, err
	}
	var rev WalletReview
	if err := json.Unmarshal([]byte(raw), &rev); err != nil {
		return WalletReview{}, err
	}
	return rev, nil
}

func (s *Service) allowLoopbackRPC() bool {
	return s.cfg.FixtureMode || s.cfg.AllowLoopbackRPC || s.cfg.RPCTransport != nil
}

func (s *Service) checkRPCURLsAllowed(primaryURL, fallbackURL string) error {
	if _, _, err := ValidateSolanaRPCURLWithOptions(primaryURL, s.allowLoopbackRPC()); err != nil {
		return err
	}
	if strings.TrimSpace(fallbackURL) != "" {
		if _, _, err := ValidateSolanaRPCURLWithOptions(fallbackURL, s.allowLoopbackRPC()); err != nil {
			return err
		}
	}
	return nil
}

func normalizeWalletSlug(name, role string) string {
	base := strings.ToLower(strings.TrimSpace(name))
	if base == "" {
		base = role
	}
	var b strings.Builder
	prevDash := false
	for i := 0; i < len(base) && b.Len() < 24; i++ {
		c := base[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = role
	}
	return slug
}

func (s *Service) uniqueWalletIDLocked(ctx context.Context, name, role string) (string, error) {
	base := normalizeWalletSlug(name, role)
	candidate := base
	for i := 0; i < 100; i++ {
		if i > 0 {
			candidate = fmt.Sprintf("%s-%d", base, i+1)
		}
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT 1 FROM wallets WHERE id = ?`, candidate).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return candidate, nil
		}
	}
	return randomHexID(base, 4)
}

// CreateNativeWallet creates a brand-new Ed25519 key inside the signer, pins the RPC genesis,
// applies a fail-closed read-only policy baseline, and returns ONLY public metadata.
func (s *Service) CreateNativeWallet(ctx context.Context, name, role, primaryRPCURL string) (WalletPublic, error) {
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if !ValidRole(cleanRole) {
		return WalletPublic{}, errors.New("wallet role must be agent, trading, vault, or mining")
	}
	if cleanRole == RoleWatch {
		return WalletPublic{}, errors.New("watch role cannot create native signing key")
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = strings.ToUpper(cleanRole[:1]) + cleanRole[1:]
	}
	if len(cleanName) > 64 {
		cleanName = cleanName[:64]
	}

	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return WalletPublic{}, err
	}
	seed := append([]byte(nil), priv.Seed()...)
	clear(priv)
	defer clear(seed)

	pubB58 := Base58Encode(pub)
	return s.insertWalletRecord(ctx, cleanName, CustodyNativeSigner, cleanRole, pubB58, seed, rpcStatus, canonRPC, "", "owner-create")
}

// CreateNativeWalletCluster generates a single 64-byte CSPRNG master seed sealed inside
// signer-vault's hd_roots table and derives count Ed25519 wallets along SLIP-0010 hardened
// Solana paths m/44'/501'/0'/0' .. m/44'/501'/(count-1)'/0' atomically in one transaction.
// ApplyClusterPolicyTemplate applies an optional initial ClusterPolicyTemplate onto
// DefaultBaselinePolicy(role) and returns the normalized policy with updated PolicyHash.
func ApplyClusterPolicyTemplate(role string, tmpl ClusterPolicyTemplate) (WalletPolicy, error) {
	pol := DefaultBaselinePolicy(role)
	if tmpl.MaxPerTxLamports > 0 {
		pol.SOLCap.MaxPerTxRaw = tmpl.MaxPerTxLamports
	}
	if tmpl.MaxDailyLamports > 0 {
		pol.SOLCap.MaxDailyRaw = tmpl.MaxDailyLamports
	}
	if m := strings.ToLower(strings.TrimSpace(tmpl.ApprovalMode)); m != "" {
		switch m {
		case ApprovalManualReview, ApprovalSemiAuto, ApprovalBoundedAuto:
			pol.ApprovalMode = m
		default:
			return WalletPolicy{}, fmt.Errorf("invalid approval mode %q", tmpl.ApprovalMode)
		}
	}
	if pol.SOLCap.MaxDailyRaw > 0 && pol.SOLCap.MaxPerTxRaw > pol.SOLCap.MaxDailyRaw {
		pol.SOLCap.MaxDailyRaw = pol.SOLCap.MaxPerTxRaw
	}
	pol = NormalizePolicy(pol)
	pol.PolicyHash = ComputePolicyHash(pol)
	return pol, nil
}

func (s *Service) CreateNativeWalletCluster(ctx context.Context, namePrefix string, count int, role, primaryRPCURL string, policyTmpl ...ClusterPolicyTemplate) (string, []WalletPublic, error) {
	if count < 1 || count > 25 {
		return "", nil, errors.New("HD wallet cluster count must be between 1 and 25")
	}
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if !ValidRole(cleanRole) || cleanRole == RoleWatch {
		return "", nil, errors.New("wallet role must be agent, trading, vault, or mining")
	}
	cleanPrefix := strings.TrimSpace(namePrefix)
	if cleanPrefix == "" {
		cleanPrefix = strings.ToUpper(cleanRole[:1]) + cleanRole[1:] + " Cluster"
	}
	if len(cleanPrefix) > 54 {
		cleanPrefix = cleanPrefix[:54]
	}

	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return "", nil, err
	}

	var rootSeed [64]byte
	if _, err := rand.Read(rootSeed[:]); err != nil {
		return "", nil, err
	}
	defer clear(rootSeed[:])

	rootID, err := randomHexID("hdroot", 8)
	if err != nil {
		return "", nil, err
	}

	type derivedSpec struct {
		name           string
		pubB58         string
		seed           []byte
		derivationPath string
	}
	specs := make([]derivedSpec, 0, count)
	defer func() {
		for i := range specs {
			clear(specs[i].seed)
		}
	}()
	for i := 0; i < count; i++ {
		child, dErr := DeriveSLIP10Ed25519(rootSeed[:], SolanaDerivationPath(uint32(i)))
		if dErr != nil {
			return "", nil, dErr
		}
		pub, priv := child.Ed25519KeyPair()
		seedCopy := append([]byte(nil), priv.Seed()...)
		clear(priv)
		child.Clear()
		wName := fmt.Sprintf("%s #%d", cleanPrefix, i+1)
		if len(wName) > 64 {
			wName = wName[:64]
		}
		specs = append(specs, derivedSpec{
			name:           wName,
			pubB58:         Base58Encode(pub),
			seed:           seedCopy,
			derivationPath: FormatSolanaDerivationPath(uint32(i)),
		})
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return "", nil, errors.New("custody store closed")
	}

	rootNonce, rootCT, err := s.sealBytes("custody-hd-root:"+rootID, rootSeed[:])
	if err != nil {
		return "", nil, err
	}
	pol := DefaultBaselinePolicy(cleanRole)
	if len(policyTmpl) > 0 {
		var pErr error
		pol, pErr = ApplyClusterPolicyTemplate(cleanRole, policyTmpl[0])
		if pErr != nil {
			return "", nil, pErr
		}
	}
	con := DefaultConnections()
	polBytes, _ := json.Marshal(pol)
	conBytes, _ := json.Marshal(con)
	rpcBytes, _ := json.Marshal(rpcStatus)
	nowSec := s.now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO hd_roots (id, name, seed_nonce, seed_ciphertext, next_index, created_at)
VALUES (?, ?, ?, ?, ?, ?)`,
		rootID, cleanPrefix, rootNonce, rootCT, count, nowSec,
	); err != nil {
		return "", nil, err
	}

	createdIDs := make([]string, 0, count)
	reservedIDs := make(map[string]bool, count)
	for _, sp := range specs {
		base := normalizeWalletSlug(sp.name, cleanRole)
		candidate := base
		found := false
		for suffix := 0; suffix < 100; suffix++ {
			if suffix > 0 {
				candidate = fmt.Sprintf("%s-%d", base, suffix+1)
			}
			if reservedIDs[candidate] {
				continue
			}
			var exists int
			if qErr := tx.QueryRowContext(ctx, `SELECT 1 FROM wallets WHERE id = ?`, candidate).Scan(&exists); errors.Is(qErr, sql.ErrNoRows) {
				found = true
				break
			}
		}
		if !found {
			candidate, err = randomHexID(base, 4)
			if err != nil {
				return "", nil, err
			}
		}
		reservedIDs[candidate] = true
		handle := "@wallet:" + candidate

		keyNonce, keyCT, sErr := s.sealBytes("custody-key:"+candidate+":"+sp.pubB58, sp.seed)
		if sErr != nil {
			return "", nil, sErr
		}
		rpcNonce, rpcCT := []byte{}, []byte{}
		if strings.TrimSpace(canonRPC) != "" {
			rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonRPC})
			rpcNonce, rpcCT, sErr = s.sealBytes("custody-rpc:"+candidate, rpcSecretBytes)
			clear(rpcSecretBytes)
			if sErr != nil {
				return "", nil, sErr
			}
		}

		if _, err := tx.ExecContext(ctx, `
INSERT INTO wallets (id, handle, name, custody, role, public_key, hd_root_id, derivation_path, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
			candidate, handle, sp.name, CustodyNativeSigner, cleanRole, sp.pubB58, rootID, sp.derivationPath,
			string(polBytes), string(conBytes), string(rpcBytes), nowSec, nowSec,
		); err != nil {
			return "", nil, err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO wallet_keys (wallet_id, key_nonce, key_ciphertext, rpc_nonce, rpc_ciphertext)
VALUES (?, ?, ?, ?, ?)`,
			candidate, keyNonce, keyCT, rpcNonce, rpcCT,
		); err != nil {
			return "", nil, err
		}
		if err := s.appendAuditExecLocked(ctx, tx, candidate, "wallet_created", "owner-cluster-hd",
			fmt.Sprintf("Derived SLIP-0010 %s wallet %s (%s, root=%s) pinned to %s", cleanRole, sp.derivationPath, sp.pubB58, rootID, rpcStatus.Cluster),
			pol.PolicyHash); err != nil {
			return "", nil, err
		}
		createdIDs = append(createdIDs, candidate)
	}

	if err := tx.Commit(); err != nil {
		return "", nil, err
	}
	wallets := make([]WalletPublic, 0, len(createdIDs))
	for _, id := range createdIDs {
		w, gErr := s.getWalletLocked(ctx, id)
		if gErr != nil {
			return rootID, wallets, gErr
		}
		wallets = append(wallets, w)
	}
	return rootID, wallets, nil
}

// AttachExternalWallet attaches a Hardware Wallet Standard account or Watch-Only address (public key only).
func (s *Service) AttachExternalWallet(ctx context.Context, custodyType, name, role, publicKey, primaryRPCURL string) (WalletPublic, error) {
	cleanCustody := strings.ToLower(strings.TrimSpace(custodyType))
	if cleanCustody != CustodyHardware && cleanCustody != CustodyWatch {
		return WalletPublic{}, errors.New("external attach custody must be hardware_standard or watch_only")
	}
	cleanPub, _, err := ValidateSolanaPublicAddress(publicKey)
	if err != nil {
		return WalletPublic{}, err
	}
	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if cleanCustody == CustodyWatch {
		cleanRole = RoleWatch
	} else if cleanRole == "" {
		cleanRole = RoleVault
	}
	if !ValidRole(cleanRole) {
		return WalletPublic{}, errors.New("unsupported external wallet role")
	}
	if cleanCustody == CustodyHardware && cleanRole != RoleVault {
		return WalletPublic{}, errors.New("external hardware wallets are restricted to vault custody; create an internal signer wallet for mining, trading, or agent automation")
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		if cleanCustody == CustodyHardware {
			cleanName = "Hardware Vault"
		} else {
			cleanName = "Watch Wallet"
		}
	}
	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}
	return s.insertWalletRecord(ctx, cleanName, cleanCustody, cleanRole, cleanPub, nil, rpcStatus, canonRPC, "", "owner-attach")
}

func (s *Service) insertWalletRecord(ctx context.Context, name, custodyType, role, pubB58 string, seed []byte, rpcStatus WalletRPCStatus, canonPrimary, canonFallback, actor string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	id, err := s.uniqueWalletIDLocked(ctx, name, role)
	if err != nil {
		return WalletPublic{}, err
	}
	handle := "@wallet:" + id
	pol := DefaultBaselinePolicy(role)
	con := DefaultConnections()
	polBytes, _ := json.Marshal(pol)
	conBytes, _ := json.Marshal(con)
	rpcBytes, _ := json.Marshal(rpcStatus)
	nowSec := s.now().UTC().Unix()

	var keyNonce, keyCT []byte
	if len(seed) > 0 {
		keyNonce, keyCT, err = s.sealBytes("custody-key:"+id+":"+pubB58, seed)
		if err != nil {
			return WalletPublic{}, err
		}
	}
	rpcNonce, rpcCT := []byte{}, []byte{}
	if strings.TrimSpace(canonPrimary) != "" {
		rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonPrimary, FallbackURL: canonFallback})
		rpcNonce, rpcCT, err = s.sealBytes("custody-rpc:"+id, rpcSecretBytes)
		clear(rpcSecretBytes)
		if err != nil {
			return WalletPublic{}, err
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
INSERT INTO wallets (id, handle, name, custody, role, public_key, policy_json, policy_acknowledged, connections_json, rpc_status_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
		id, handle, name, custodyType, role, pubB58, string(polBytes), string(conBytes), string(rpcBytes), nowSec, nowSec,
	); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return WalletPublic{}, errors.New("wallet with this public key already exists")
		}
		return WalletPublic{}, err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO wallet_keys (wallet_id, key_nonce, key_ciphertext, rpc_nonce, rpc_ciphertext)
VALUES (?, ?, ?, ?, ?)`,
		id, keyNonce, keyCT, rpcNonce, rpcCT,
	); err != nil {
		return WalletPublic{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, id, "wallet_created", actor, fmt.Sprintf("Created %s %s wallet (%s) pinned to %s", role, custodyType, pubB58, rpcStatus.Cluster), pol.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, id)
}

// UpdatePolicy validates and applies a signer policy update.
// Tightening or freezing applies immediately; loosening requires confirmLoosen == true + matching expectedPolicyHash.
func (s *Service) UpdatePolicy(ctx context.Context, walletID string, rawNext WalletPolicy, confirmLoosen bool, expectedPolicyHash, actor string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cur, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletPublic{}, err
	}
	next := NormalizePolicy(rawNext)
	next.Role = cur.Role
	next = NormalizePolicy(next)
	if cur.Custody == CustodyHardware {
		next.AutoConfirmManual = false
	}

	// Validate approval mode, numeric bounds, destinations, programs, and token caps strictly.
	switch next.ApprovalMode {
	case ApprovalManualReview, ApprovalSemiAuto, ApprovalBoundedAuto:
	default:
		return WalletPublic{}, fmt.Errorf("invalid approval mode %q", next.ApprovalMode)
	}
	if math.IsNaN(next.AutoApproveMaxUSD) || math.IsInf(next.AutoApproveMaxUSD, 0) || next.AutoApproveMaxUSD < 0 {
		return WalletPublic{}, errors.New("autoApproveMaxUsd must be a finite non-negative number")
	}
	if math.IsNaN(next.DailyLossCapUSD) || math.IsInf(next.DailyLossCapUSD, 0) || next.DailyLossCapUSD < 0 {
		return WalletPublic{}, errors.New("dailyLossCapUsd must be a finite non-negative number")
	}
	if next.MaxSlippageBps > 5000 {
		return WalletPublic{}, errors.New("maxSlippageBps cannot exceed 5000 (50%)")
	}
	next.Operations = normalizeMiningOps(next.Operations)
	seenMints := map[string]bool{}
	for _, tc := range next.TokenCaps {
		mint := strings.TrimSpace(tc.Mint)
		if _, _, mErr := ValidateSolanaPublicAddress(mint); mErr != nil {
			return WalletPublic{}, fmt.Errorf("invalid token cap mint %q", tc.Mint)
		}
		if seenMints[mint] {
			return WalletPublic{}, fmt.Errorf("duplicate token cap mint %q", mint)
		}
		seenMints[mint] = true
		if tc.Decimals > 18 {
			return WalletPublic{}, fmt.Errorf("invalid token decimals %d for %s", tc.Decimals, mint)
		}
		if tc.MaxDailyRaw > 0 && tc.MaxPerTxRaw > tc.MaxDailyRaw {
			return WalletPublic{}, fmt.Errorf("token cap maxPerTxRaw exceeds maxDailyRaw for %s", mint)
		}
	}
	for _, p := range next.Programs {
		if _, _, pErr := ValidateSolanaPublicAddress(p); pErr != nil {
			return WalletPublic{}, fmt.Errorf("invalid program ID %q", p)
		}
	}
	for _, d := range next.Destinations {
		if !strings.HasPrefix(d, "@wallet:") {
			if _, _, dErr := ValidateSolanaPublicAddress(d); dErr != nil {
				return WalletPublic{}, fmt.Errorf("invalid destination address %q", d)
			}
		}
	}
	if next.Mining != nil {
		if cur.Role != RoleMining {
			return WalletPublic{}, fmt.Errorf("%w: MiningPolicy requires role=mining", ErrRoleDenied)
		}
		var vm *onchain.WENMiningVerifiedManifest
		if m, mErr := s.getVerifiedMiningManifestLocked(ctx); mErr == nil {
			vm = m
		}
		if mErr := ValidateMiningPolicyWithManifest(next.Mining, vm); mErr != nil {
			return WalletPublic{}, mErr
		}
		normM := NormalizeMiningPolicy(next.Mining)
		if cur.RPC.Cluster != "" && cur.RPC.Cluster != "custom" && normM != nil && normM.Cluster != cur.RPC.Cluster {
			return WalletPublic{}, fmt.Errorf("%w: mining cluster %q does not match wallet pinned RPC cluster %q", ErrPolicyDenied, normM.Cluster, cur.RPC.Cluster)
		}
		if next.Mining.Cluster == "mainnet-beta" && next.Mining.AllowMainnet {
			rpcCreds, rErr := s.unsealRPCLocked(ctx, cur.ID)
			if rErr != nil {
				return WalletPublic{}, rErr
			}
			cl := vm.Payload.Clusters["mainnet-beta"]
			if bErr := s.verifyMiningProgramOnChain(ctx, rpcCreds.PrimaryURL, next.Mining, cl); bErr != nil {
				return WalletPublic{}, fmt.Errorf("%w: Mainnet WEN mining on-chain verification failed: %v", ErrPolicyDenied, bErr)
			}
		}
	}

	tightening := IsPolicyTighterOrEqual(cur.Policy, next)
	if !tightening {
		if !confirmLoosen {
			return WalletPublic{}, fmt.Errorf("%w: expanding policy requires explicit owner confirmation", ErrPolicyDenied)
		}
		if strings.TrimSpace(expectedPolicyHash) != cur.Policy.PolicyHash {
			return WalletPublic{}, ErrPolicyConflict
		}
	}

	next.Version = cur.Policy.Version + 1
	next.PolicyHash = ComputePolicyHash(next)
	polBytes, _ := json.Marshal(next)
	nowSec := s.now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE wallets SET policy_json = ?, policy_acknowledged = 1, updated_at = ? WHERE id = ?`,
		string(polBytes), nowSec, cur.ID,
	); err != nil {
		return WalletPublic{}, err
	}
	kind := "policy_tightened"
	if !tightening {
		kind = "policy_updated"
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur.ID, kind, firstStr(actor, "owner"), fmt.Sprintf("Policy v%d applied (mode=%s frozen=%t)", next.Version, next.ApprovalMode, next.Frozen), next.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, cur.ID)
}

// SetFreeze toggles emergency freeze immediately on a wallet without requiring loosen confirmation.
func (s *Service) SetFreeze(ctx context.Context, walletID string, frozen bool, reason, actor string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cur, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletPublic{}, err
	}
	if !frozen && cur.Policy.Frozen {
		// Unfreezing is an authority expansion -> bump version cleanly.
		cur.Policy.Frozen = false
		cur.Policy.FreezeReason = ""
	} else {
		cur.Policy.Frozen = frozen
		cur.Policy.FreezeReason = strings.TrimSpace(reason)
	}
	cur.Policy.Version++
	cur.Policy.PolicyHash = ComputePolicyHash(cur.Policy)
	polBytes, _ := json.Marshal(cur.Policy)
	nowSec := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE wallets SET policy_json = ?, updated_at = ? WHERE id = ?`,
		string(polBytes), nowSec, cur.ID,
	); err != nil {
		return WalletPublic{}, err
	}
	action := "wallet_frozen"
	if !frozen {
		action = "wallet_unfrozen"
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur.ID, action, firstStr(actor, "owner"), fmt.Sprintf("%s: %s", action, cur.Policy.FreezeReason), cur.Policy.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, cur.ID)
}

// UpdateConnections updates explicit module/agent bindings enforcing role constraints.
func (s *Service) UpdateConnections(ctx context.Context, walletID string, rawConn WalletConnections, actor string) (WalletPublic, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cur, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return WalletPublic{}, err
	}
	conn, err := ValidateConnectionsForRole(cur.Role, rawConn)
	if err != nil {
		return WalletPublic{}, err
	}
	nowSec := s.now().UTC().Unix()
	if conn.DefaultAgentWallet {
		// Ensure singleton default agent wallet across custody store.
		rows, rErr := s.db.QueryContext(ctx, `SELECT id, connections_json FROM wallets WHERE id != ?`, cur.ID)
		if rErr == nil {
			var updates []struct {
				id  string
				raw string
			}
			for rows.Next() {
				var oid, craw string
				if rows.Scan(&oid, &craw) == nil {
					var oc WalletConnections
					if json.Unmarshal([]byte(craw), &oc) == nil && oc.DefaultAgentWallet {
						oc.DefaultAgentWallet = false
						b, _ := json.Marshal(oc)
						updates = append(updates, struct {
							id  string
							raw string
						}{oid, string(b)})
					}
				}
			}
			_ = rows.Close()
			for _, u := range updates {
				_, _ = s.db.ExecContext(ctx, `UPDATE wallets SET connections_json = ?, updated_at = ? WHERE id = ?`, u.raw, nowSec, u.id)
			}
		}
	}
	conBytes, _ := json.Marshal(conn)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE wallets SET connections_json = ?, updated_at = ? WHERE id = ?`,
		string(conBytes), nowSec, cur.ID,
	); err != nil {
		return WalletPublic{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur.ID, "connections_updated", firstStr(actor, "owner"), fmt.Sprintf("agents=%v manual=%t bots=%t venues=%v", conn.AgentIDs, conn.AllowTradeManual, conn.AllowTradeBots, conn.AllowedVenues), cur.Policy.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, cur.ID)
}

func (s *Service) resolveWalletCreateRPC(ctx context.Context, primaryRPCURL string) (WalletRPCStatus, string, error) {
	if strings.TrimSpace(primaryRPCURL) == "" {
		s.mu.Lock()
		if s.closed || s.db == nil {
			s.mu.Unlock()
			return WalletRPCStatus{}, "", errors.New("custody store closed")
		}
		defRPC, err := s.getDefaultRPCStatusLocked(ctx)
		s.mu.Unlock()
		if err != nil {
			return WalletRPCStatus{}, "", err
		}
		if !defRPC.Configured {
			return WalletRPCStatus{}, "", errors.New("Solana RPC URL is required (or configure a workspace default RPC first)")
		}
		return WalletRPCStatus{UsingDefaultRPC: true}, "", nil
	}
	if err := s.checkRPCURLsAllowed(primaryRPCURL, ""); err != nil {
		return WalletRPCStatus{}, "", err
	}
	rpcStatus, canonRPC, _, err := VerifyAndPinRPC(ctx, s.cfg.RPCTransport, primaryRPCURL, "", "", s.cfg.FixtureMode)
	if err != nil {
		return WalletRPCStatus{}, "", err
	}
	rpcStatus.UsingDefaultRPC = false
	return rpcStatus, canonRPC, nil
}

func (s *Service) getDefaultRPCStatusLocked(ctx context.Context) (WalletRPCStatus, error) {
	if s.db == nil {
		return WalletRPCStatus{}, errors.New("custody store closed")
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT default_rpc_status_json FROM signer_meta WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || strings.TrimSpace(raw) == "" {
		return WalletRPCStatus{}, nil
	}
	if err != nil {
		return WalletRPCStatus{}, err
	}
	var out WalletRPCStatus
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return WalletRPCStatus{}, nil
	}
	return out, nil
}

func (s *Service) unsealDefaultRPCLocked(ctx context.Context) (sealedRPCPayload, error) {
	var nonce, ct []byte
	err := s.db.QueryRowContext(ctx, `SELECT default_rpc_nonce, default_rpc_ciphertext FROM signer_meta WHERE id = 1`).Scan(&nonce, &ct)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	if len(ct) == 0 {
		return sealedRPCPayload{}, errors.New("workspace default Solana RPC is not configured")
	}
	plain, err := s.openBytes("custody-rpc:default", nonce, ct)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	defer clear(plain)
	var out sealedRPCPayload
	if err := json.Unmarshal(plain, &out); err != nil {
		return sealedRPCPayload{}, err
	}
	return out, nil
}

// GetDefaultRPC returns the sanitized Workspace Default Solana RPC status (never raw URLs or keys).
func (s *Service) GetDefaultRPC(ctx context.Context) (WalletRPCStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletRPCStatus{}, errors.New("custody store closed")
	}
	return s.getDefaultRPCStatusLocked(ctx)
}

// SetDefaultRPC verifies, encrypts, and stores the Workspace Default Solana RPC inherited by all wallets
// without a per-wallet override. Refuses switching networks if any inheriting wallet has an unconfirmed broadcast.
func (s *Service) SetDefaultRPC(ctx context.Context, primaryURL, fallbackURL, actor string) (WalletRPCStatus, error) {
	if err := s.checkRPCURLsAllowed(primaryURL, fallbackURL); err != nil {
		return WalletRPCStatus{}, err
	}
	nextStatus, canonPrimary, canonFallback, err := VerifyAndPinRPC(ctx, s.cfg.RPCTransport, primaryURL, fallbackURL, "", s.cfg.FixtureMode)
	if err != nil {
		return WalletRPCStatus{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletRPCStatus{}, errors.New("custody store closed")
	}
	curDef, err := s.getDefaultRPCStatusLocked(ctx)
	if err != nil {
		return WalletRPCStatus{}, err
	}
	if curDef.GenesisHash != "" && curDef.GenesisHash != nextStatus.GenesisHash {
		rows, qErr := s.db.QueryContext(ctx, `SELECT wallet_id FROM wallet_keys WHERE length(rpc_ciphertext) = 0`)
		if qErr == nil {
			var inheriting []string
			for rows.Next() {
				var wid string
				if rows.Scan(&wid) == nil {
					inheriting = append(inheriting, wid)
				}
			}
			_ = rows.Close()
			for _, wid := range inheriting {
				if s.hasUnresolvedBroadcastLocked(ctx, wid) {
					return WalletRPCStatus{}, fmt.Errorf("%w: cannot switch workspace RPC network while wallet %s has an unconfirmed transaction; reconcile first", ErrAmbiguousState, wid)
				}
			}
		}
	}

	nextStatus.Version = curDef.Version + 1
	nextStatus.UsingDefaultRPC = false
	rpcBytes, _ := json.Marshal(nextStatus)
	rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonPrimary, FallbackURL: canonFallback})
	rpcNonce, rpcCT, err := s.sealBytes("custody-rpc:default", rpcSecretBytes)
	clear(rpcSecretBytes)
	if err != nil {
		return WalletRPCStatus{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletRPCStatus{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE signer_meta SET default_rpc_status_json = ?, default_rpc_nonce = ?, default_rpc_ciphertext = ? WHERE id = 1`, string(rpcBytes), rpcNonce, rpcCT); err != nil {
		return WalletRPCStatus{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, "*", "default_rpc_updated", firstStr(actor, "owner"), fmt.Sprintf("Workspace RPC v%d -> %s (%s)", nextStatus.Version, nextStatus.Host, nextStatus.Cluster), ""); err != nil {
		return WalletRPCStatus{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletRPCStatus{}, err
	}
	return nextStatus, nil
}

// SetWalletRPC sets a per-wallet encrypted execution RPC override, or clears the override to inherit
// the Workspace Default Solana RPC when primaryURL is empty. Network/cluster derives automatically from
// the RPC's verified genesis hash, blocking mid-flight cluster switches during unresolved broadcasts.
func (s *Service) SetWalletRPC(ctx context.Context, walletID, primaryURL, fallbackURL, actor string) (WalletPublic, error) {
	s.mu.Lock()
	cur, err := s.getWalletLocked(ctx, walletID)
	s.mu.Unlock()
	if err != nil {
		return WalletPublic{}, err
	}

	if strings.TrimSpace(primaryURL) == "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.db == nil {
			return WalletPublic{}, errors.New("custody store closed")
		}
		cur2, err := s.getWalletLocked(ctx, cur.ID)
		if err != nil {
			return WalletPublic{}, err
		}
		defRPC, err := s.getDefaultRPCStatusLocked(ctx)
		if err != nil {
			return WalletPublic{}, err
		}
		if !defRPC.Configured {
			return WalletPublic{}, errors.New("workspace default Solana RPC is not configured")
		}
		if cur2.RPC.GenesisHash != "" && defRPC.GenesisHash != "" && cur2.RPC.GenesisHash != defRPC.GenesisHash && s.hasUnresolvedBroadcastLocked(ctx, cur2.ID) {
			return WalletPublic{}, fmt.Errorf("%w: cannot switch wallet RPC network while an unconfirmed transaction is pending; reconcile first", ErrAmbiguousState)
		}
		inheritBytes, _ := json.Marshal(WalletRPCStatus{UsingDefaultRPC: true, Version: cur2.RPC.Version + 1})
		nowSec := s.now().UTC().Unix()
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return WalletPublic{}, err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `UPDATE wallets SET rpc_status_json = ?, updated_at = ? WHERE id = ?`, string(inheritBytes), nowSec, cur2.ID); err != nil {
			return WalletPublic{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE wallet_keys SET rpc_nonce = ?, rpc_ciphertext = ? WHERE wallet_id = ?`, []byte{}, []byte{}, cur2.ID); err != nil {
			return WalletPublic{}, err
		}
		if err := s.appendAuditExecLocked(ctx, tx, cur2.ID, "rpc_updated", firstStr(actor, "owner"), fmt.Sprintf("RPC reset to workspace default (%s)", defRPC.Host), cur2.Policy.PolicyHash); err != nil {
			return WalletPublic{}, err
		}
		if err := tx.Commit(); err != nil {
			return WalletPublic{}, err
		}
		return s.getWalletLocked(ctx, cur2.ID)
	}

	if err := s.checkRPCURLsAllowed(primaryURL, fallbackURL); err != nil {
		return WalletPublic{}, err
	}
	nextStatus, canonPrimary, canonFallback, err := VerifyAndPinRPC(ctx, s.cfg.RPCTransport, primaryURL, fallbackURL, "", s.cfg.FixtureMode)
	if err != nil {
		return WalletPublic{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletPublic{}, errors.New("custody store closed")
	}
	cur2, err := s.getWalletLocked(ctx, cur.ID)
	if err != nil {
		return WalletPublic{}, err
	}
	if cur2.RPC.GenesisHash != "" && nextStatus.GenesisHash != "" && cur2.RPC.GenesisHash != nextStatus.GenesisHash && s.hasUnresolvedBroadcastLocked(ctx, cur2.ID) {
		return WalletPublic{}, fmt.Errorf("%w: cannot switch wallet RPC network while an unconfirmed transaction is pending; reconcile first", ErrAmbiguousState)
	}
	nextStatus.Version = cur2.RPC.Version + 1
	nextStatus.UsingDefaultRPC = false
	rpcBytes, _ := json.Marshal(nextStatus)
	rpcSecretBytes, _ := json.Marshal(sealedRPCPayload{PrimaryURL: canonPrimary, FallbackURL: canonFallback})
	rpcNonce, rpcCT, err := s.sealBytes("custody-rpc:"+cur2.ID, rpcSecretBytes)
	clear(rpcSecretBytes)
	if err != nil {
		return WalletPublic{}, err
	}
	nowSec := s.now().UTC().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WalletPublic{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE wallets SET rpc_status_json = ?, updated_at = ? WHERE id = ?`, string(rpcBytes), nowSec, cur2.ID); err != nil {
		return WalletPublic{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE wallet_keys SET rpc_nonce = ?, rpc_ciphertext = ? WHERE wallet_id = ?`, rpcNonce, rpcCT, cur2.ID); err != nil {
		return WalletPublic{}, err
	}
	if err := s.appendAuditExecLocked(ctx, tx, cur2.ID, "rpc_updated", firstStr(actor, "owner"), fmt.Sprintf("RPC v%d -> %s (%s)", nextStatus.Version, nextStatus.Host, nextStatus.Cluster), cur2.Policy.PolicyHash); err != nil {
		return WalletPublic{}, err
	}
	if err := tx.Commit(); err != nil {
		return WalletPublic{}, err
	}
	return s.getWalletLocked(ctx, cur2.ID)
}

func (s *Service) unsealRPCLocked(ctx context.Context, walletID string) (sealedRPCPayload, error) {
	var nonce, ct []byte
	err := s.db.QueryRowContext(ctx, `SELECT rpc_nonce, rpc_ciphertext FROM wallet_keys WHERE wallet_id = ?`, walletID).Scan(&nonce, &ct)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	if len(ct) == 0 {
		return s.unsealDefaultRPCLocked(ctx)
	}
	plain, err := s.openBytes("custody-rpc:"+walletID, nonce, ct)
	if err != nil {
		return sealedRPCPayload{}, err
	}
	defer clear(plain)
	var out sealedRPCPayload
	if err := json.Unmarshal(plain, &out); err != nil {
		return sealedRPCPayload{}, err
	}
	return out, nil
}

// FetchBalance queries SOL, SPL, and Token-2022 balances using the wallet's signer-encrypted RPC.
// On Helius RPC endpoints it uses a 1-call DAS getAssetsByOwner fast path with seamless fallback
// to getBalance + dual-program (SPL + Token-2022) getTokenAccountsByOwner, guarded by a 20s TTL
// cache + singleflight coalescer so parallel UI/task callers never burst Helius DAS RPS limits.
func (s *Service) FetchBalance(ctx context.Context, walletID string) (BalanceResult, error) {
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return BalanceResult{}, err
	}

	if s.rpcRT != nil {
		now := s.now()
		s.rpcRT.mu.Lock()
		if hit, ok := s.rpcRT.balanceCache[w.ID]; ok && now.Before(hit.expiresAt) {
			s.rpcRT.mu.Unlock()
			return hit.val, nil
		}
		s.rpcRT.mu.Unlock()
		return s.rpcRT.balanceFlight.Do(w.ID, func() (BalanceResult, error) {
			return s.fetchBalanceUncached(ctx, w, rpcCreds)
		})
	}
	return s.fetchBalanceUncached(ctx, w, rpcCreds)
}

func (s *Service) fetchBalanceUncached(ctx context.Context, w WalletPublic, rpcCreds sealedRPCPayload) (BalanceResult, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	var lamports uint64
	var latency int64
	var solPriceUSD, solValueUSD float64
	var dasUsed bool
	var tokens []TokenBalance
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		lamports = 2_500_000_000
		latency = 3
		solPriceUSD = 150.0
		solValueUSD = 375.0
		tokens = []TokenBalance{
			{
				Mint:         "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v",
				TokenProgram: "spl",
				AmountRaw:    250_000_000,
				Decimals:     6,
				AmountHuman:  "250",
				Symbol:       "USDC",
				Name:         "USD Coin",
				PriceUSD:     1.0,
				ValueUSD:     250.0,
			},
		}
	} else {
		activeURL := rpcCreds.PrimaryURL
		dasOK := false
		var primaryDASErr error
		if isHeliusRPCHost(activeURL) {
			if das, dErr := fetchDASAssetsRPC(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey); dErr == nil {
				lamports = das.Lamports
				latency = das.LatencyMs
				solPriceUSD = das.SOLPriceUSD
				solValueUSD = das.SOLValueUSD
				tokens = das.Tokens
				dasUsed = true
				dasOK = true
			} else {
				primaryDASErr = dErr
			}
		}
		if !dasOK {
			// Never amplify a 429 rate-limited primary Helius host with getBalance + 2x getTokenAccountsByOwner on the same host.
			if primaryDASErr != nil && isRateLimitError(primaryDASErr) {
				if strings.TrimSpace(rpcCreds.FallbackURL) == "" {
					return BalanceResult{}, primaryDASErr
				}
				activeURL = rpcCreds.FallbackURL
				if isHeliusRPCHost(activeURL) {
					if das, dErr := fetchDASAssetsRPC(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey); dErr == nil {
						lamports = das.Lamports
						latency = das.LatencyMs
						solPriceUSD = das.SOLPriceUSD
						solValueUSD = das.SOLValueUSD
						tokens = das.Tokens
						dasUsed = true
						dasOK = true
					}
				}
				if !dasOK {
					var out struct {
						Value uint64 `json:"value"`
					}
					fbLat, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, activeURL, "getBalance", []any{w.PublicKey}, &out)
					if fbErr != nil {
						return BalanceResult{}, primaryDASErr
					}
					lamports = out.Value
					latency = fbLat
					if splTokens, sErr := fetchSPLBalancesRPC(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey); sErr == nil {
						tokens = splTokens
					}
				}
			} else {
				var out struct {
					Value uint64 `json:"value"`
				}
				lat, rErr := rpcJSONCall(ctx, s.cfg.RPCTransport, activeURL, "getBalance", []any{w.PublicKey}, &out)
				if rErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
					if isHeliusRPCHost(rpcCreds.FallbackURL) {
						if das, dErr := fetchDASAssetsRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey); dErr == nil {
							lamports = das.Lamports
							latency = das.LatencyMs
							solPriceUSD = das.SOLPriceUSD
							solValueUSD = das.SOLValueUSD
							tokens = das.Tokens
							dasUsed = true
							dasOK = true
							rErr = nil
						}
					}
					if !dasOK {
						if fbLat, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, "getBalance", []any{w.PublicKey}, &out); fbErr == nil {
							activeURL = rpcCreds.FallbackURL
							lat, rErr = fbLat, nil
						}
					}
				}
				if rErr != nil {
					return BalanceResult{}, rErr
				}
				if !dasOK {
					lamports = out.Value
					latency = lat
					if splTokens, sErr := fetchSPLBalancesRPC(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey); sErr == nil {
						tokens = splTokens
					} else if !isRateLimitError(sErr) && activeURL == rpcCreds.PrimaryURL && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
						if splTokens, fbErr := fetchSPLBalancesRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey); fbErr == nil {
							tokens = splTokens
						}
					}
				}
			}
		}
	}
	totalUSD := solValueUSD
	for _, tok := range tokens {
		totalUSD += tok.ValueUSD
	}
	res := BalanceResult{
		WalletID:    w.ID,
		PublicKey:   w.PublicKey,
		Cluster:     w.RPC.Cluster,
		RPCHost:     w.RPC.Host,
		Lamports:    lamports,
		SOL:         FormatLamportsToSOL(lamports),
		SOLPriceUSD: solPriceUSD,
		SOLValueUSD: solValueUSD,
		TotalUSD:    totalUSD,
		DASUsed:     dasUsed,
		Tokens:      tokens,
		LatencyMs:   latency,
	}
	if s.rpcRT != nil {
		if dasUsed && solPriceUSD > 0 && !math.IsNaN(solPriceUSD) && !math.IsInf(solPriceUSD, 0) {
			s.rpcRT.recordSOLPrice(solPriceUSD, s.now())
		}
		s.rpcRT.mu.Lock()
		if len(s.rpcRT.balanceCache) > 256 {
			clear(s.rpcRT.balanceCache)
		}
		s.rpcRT.balanceCache[w.ID] = cachedBalanceEntry{
			val:       res,
			expiresAt: s.now().Add(balanceCacheTTL),
		}
		s.rpcRT.mu.Unlock()
	}
	return res, nil
}

// FetchClosableTokenAccounts returns all SPL & Token-2022 accounts owned by walletID including
// 0-balance Associated Token Accounts (showZeroBalance: true on DAS; retain amt == 0 on RPC fallback)
// so Rent Reclaim & Token Incinerator find real closable accounts on live RPC.
func (s *Service) FetchClosableTokenAccounts(ctx context.Context, walletID string) ([]TokenBalance, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		bal, bErr := s.FetchBalance(ctx, w.ID)
		if bErr != nil {
			return nil, bErr
		}
		return bal.Tokens, nil
	}
	activeURL := rpcCreds.PrimaryURL
	if isHeliusRPCHost(activeURL) {
		if das, dErr := fetchDASAssetsRPCWithOptions(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey, true); dErr == nil {
			return das.Tokens, nil
		}
	}
	if toks, sErr := fetchSPLBalancesRPCWithOptions(ctx, s.cfg.RPCTransport, activeURL, w.PublicKey, true); sErr == nil {
		return toks, nil
	}
	if fb := strings.TrimSpace(rpcCreds.FallbackURL); fb != "" {
		if isHeliusRPCHost(fb) {
			if das, dErr := fetchDASAssetsRPCWithOptions(ctx, s.cfg.RPCTransport, fb, w.PublicKey, true); dErr == nil {
				return das.Tokens, nil
			}
		}
		if toks, fbErr := fetchSPLBalancesRPCWithOptions(ctx, s.cfg.RPCTransport, fb, w.PublicKey, true); fbErr == nil {
			return toks, nil
		}
	}
	return []TokenBalance{}, nil
}

// FetchWalletPrivacyRecords invokes Helius getUserRecords inside fased-signer using the wallet's
// decrypted full Helius RPC URL + API key so credentials never leak to Core.
func (s *Service) FetchWalletPrivacyRecords(ctx context.Context, walletID, programID, ringID string) ([]PrivacyRecordRPC, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return []PrivacyRecordRPC{}, nil
	}
	activeURL := strings.TrimSpace(rpcCreds.PrimaryURL)
	if !isHeliusRPCHost(activeURL) && isHeliusRPCHost(rpcCreds.FallbackURL) {
		activeURL = strings.TrimSpace(rpcCreds.FallbackURL)
	}
	if !isHeliusRPCHost(activeURL) {
		return []PrivacyRecordRPC{}, nil
	}
	var out struct {
		Records []PrivacyRecordRPC `json:"records"`
	}
	if _, rErr := rpcJSONCall(ctx, s.cfg.RPCTransport, activeURL, "getUserRecords", map[string]any{
		"owner":     w.PublicKey,
		"programId": firstStr(programID, HeliusPrivacyProgramID),
		"ringId":    firstStr(ringID, HeliusPermissionlessRingID),
	}, &out); rErr != nil {
		return []PrivacyRecordRPC{}, nil
	}
	if out.Records == nil {
		return []PrivacyRecordRPC{}, nil
	}
	return out.Records, nil
}

// FetchWalletHistory queries recent on-chain transactions (including incoming receives and swaps)
// via the wallet's signer-encrypted RPC, using a 60s TTL cache + singleflight + incremental
// `until` signature cursor and immutable per-signature decoded tx cache.
func (s *Service) FetchWalletHistory(ctx context.Context, walletID string, limit int) ([]OnchainTxRecord, error) {
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 15
	}
	if limit > 20 {
		limit = 20
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return []OnchainTxRecord{
			{
				Signature:        "5FixtureReceiveTx11111111111111111111111111111111111111111111111111111111111111111111",
				Slot:             300_000_001,
				BlockTime:        time.Now().Add(-5 * time.Minute).Unix(),
				Status:           "confirmed",
				FeeLamports:      5000,
				Direction:        "in",
				SOLDeltaLamports: 500_000_000,
				Counterparty:     "11111111111111111111111111111111",
				Cluster:          w.RPC.Cluster,
			},
		}, nil
	}
	if s.rpcRT != nil {
		now := s.now()
		s.rpcRT.mu.Lock()
		prev, hasPrev := s.rpcRT.historyCache[w.ID]
		s.rpcRT.mu.Unlock()
		if hasPrev && now.Before(prev.expiresAt) && prev.limit >= limit {
			out := prev.records
			if len(out) > limit {
				out = out[:limit]
			}
			cp := make([]OnchainTxRecord, len(out))
			copy(cp, out)
			return cp, nil
		}
		return s.rpcRT.historyFlight.Do(w.ID, func() ([]OnchainTxRecord, error) {
			rCtx, _ := withRPCRuntime(ctx, s.rpcRT)
			untilSig := ""
			if hasPrev && prev.limit >= limit && prev.newestSig != "" {
				untilSig = prev.newestSig
			}
			fresh, rErr := fetchWalletHistoryIncrementalRPC(rCtx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, w.PublicKey, w.RPC.Cluster, limit, untilSig)
			if rErr != nil && !isRateLimitError(rErr) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				if fbTxs, fbErr := fetchWalletHistoryIncrementalRPC(rCtx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey, w.RPC.Cluster, limit, untilSig); fbErr == nil {
					fresh, rErr = fbTxs, nil
				}
			}
			if rErr != nil {
				if hasPrev {
					out := prev.records
					if len(out) > limit {
						out = out[:limit]
					}
					cp := make([]OnchainTxRecord, len(out))
					copy(cp, out)
					return cp, nil
				}
				return nil, rErr
			}
			merged := fresh
			if untilSig != "" && len(prev.records) > 0 {
				seen := make(map[string]bool, len(fresh)+len(prev.records))
				merged = make([]OnchainTxRecord, 0, min(limit, len(fresh)+len(prev.records)))
				for _, r := range fresh {
					if !seen[r.Signature] {
						seen[r.Signature] = true
						merged = append(merged, r)
					}
				}
				for _, r := range prev.records {
					if len(merged) >= limit {
						break
					}
					if !seen[r.Signature] {
						seen[r.Signature] = true
						merged = append(merged, r)
					}
				}
			}
			newest := ""
			if len(merged) > 0 {
				newest = merged[0].Signature
			}
			s.rpcRT.mu.Lock()
			if len(s.rpcRT.historyCache) > 256 {
				clear(s.rpcRT.historyCache)
			}
			s.rpcRT.historyCache[w.ID] = cachedHistoryEntry{
				records:   merged,
				newestSig: newest,
				limit:     limit,
				expiresAt: s.now().Add(historyCacheTTL),
			}
			s.rpcRT.mu.Unlock()
			cp := make([]OnchainTxRecord, len(merged))
			copy(cp, merged)
			return cp, nil
		})
	}
	rCtx, _ := withRPCRuntime(ctx, s.rpcRT)
	txs, err := fetchWalletHistoryRPC(rCtx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, w.PublicKey, w.RPC.Cluster, limit)
	if err != nil && !isRateLimitError(err) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
		if fbTxs, fbErr := fetchWalletHistoryRPC(rCtx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey, w.RPC.Cluster, limit); fbErr == nil {
			return fbTxs, nil
		}
	}
	return txs, err
}

// FetchWalletHistoryPage fetches a paginated slice of decoded on-chain transactions (up to 100 per page)
// using an optional `beforeSig` cursor while reusing the immutable per-signature rpcRuntime.txBySig cache.
func (s *Service) FetchWalletHistoryPage(ctx context.Context, walletID string, limit int, beforeSig string) ([]OnchainTxRecord, error) {
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	var rpcCreds sealedRPCPayload
	if err == nil {
		rpcCreds, err = s.unsealRPCLocked(ctx, w.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		if strings.TrimSpace(beforeSig) != "" {
			return []OnchainTxRecord{}, nil
		}
		return []OnchainTxRecord{
			{
				Signature:        "5FixtureReceiveTx11111111111111111111111111111111111111111111111111111111111111111111",
				Slot:             300_000_001,
				BlockTime:        time.Now().Add(-5 * time.Minute).Unix(),
				Status:           "confirmed",
				FeeLamports:      5000,
				Direction:        "in",
				SOLDeltaLamports: 500_000_000,
				Counterparty:     "11111111111111111111111111111111",
				Cluster:          w.RPC.Cluster,
			},
		}, nil
	}
	rCtx, _ := withRPCRuntime(ctx, s.rpcRT)
	txs, err := fetchWalletHistoryCursorRPC(rCtx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, w.PublicKey, w.RPC.Cluster, limit, "", beforeSig, 100)
	if err != nil && !isRateLimitError(err) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
		if fbTxs, fbErr := fetchWalletHistoryCursorRPC(rCtx, s.cfg.RPCTransport, rpcCreds.FallbackURL, w.PublicKey, w.RPC.Cluster, limit, "", beforeSig, 100); fbErr == nil {
			return fbTxs, nil
		}
	}
	return txs, err
}

const fallbackSOLPriceUSD = 250.0

// effectiveSOLPriceUSD returns the live SOL/USD price for policy USD cap checks,
// preferring cfg.SOLPriceUSD, then the 5-minute Helius DAS price cache, and falling
// back to a conservative $250/SOL offline ceiling when unpriced. Must be called outside s.mu.
func (s *Service) effectiveSOLPriceUSD(ctx context.Context) float64 {
	if s != nil && s.cfg.SOLPriceUSD != nil {
		if px := s.cfg.SOLPriceUSD(ctx); px > 0 && !math.IsNaN(px) && !math.IsInf(px, 0) {
			if s.rpcRT != nil {
				s.rpcRT.recordSOLPrice(px, s.now())
			}
			return px
		}
	}
	if s != nil && s.rpcRT != nil {
		if px := s.rpcRT.cachedSOLPrice(s.now()); px > 0 && !math.IsNaN(px) && !math.IsInf(px, 0) {
			return px
		}
	}
	return fallbackSOLPriceUSD
}

func effectiveSOLValuationUSD(solPriceUSD float64, lamports uint64, callerHintUSD float64) float64 {
	if solPriceUSD <= 0 || math.IsNaN(solPriceUSD) || math.IsInf(solPriceUSD, 0) {
		solPriceUSD = fallbackSOLPriceUSD
	}
	signerEst := (float64(lamports) / 1e9) * solPriceUSD
	if callerHintUSD > signerEst && !math.IsNaN(callerHintUSD) && !math.IsInf(callerHintUSD, 0) {
		return callerHintUSD
	}
	return signerEst
}

// ResolveWallet enforces deterministic wallet selection precedence and role boundaries.
func (s *Service) ResolveWallet(ctx context.Context, sel WalletSelector) (WalletPublic, error) {
	wallets, err := s.ListWallets(ctx)
	if err != nil {
		return WalletPublic{}, err
	}
	checkEligible := func(w WalletPublic) error {
		if w.Custody == CustodyWatch || w.Role == RoleWatch {
			return fmt.Errorf("%w: watch-only wallet cannot execute", ErrRoleDenied)
		}
		if w.Policy.Frozen {
			return fmt.Errorf("%w: wallet %s is frozen", ErrPolicyDenied, w.Handle)
		}
		isMiningVenue := strings.HasPrefix(strings.ToLower(strings.TrimSpace(sel.Venue)), "wen-mining")
		if sel.IsAutonomous && (w.Role == RoleVault || (w.Role == RoleMining && !isMiningVenue) || (w.Role != RoleMining && !w.Connections.AllowTradeBots)) {
			return fmt.Errorf("%w: wallet %s is not authorized for autonomous execution", ErrRoleDenied, w.Handle)
		}
		if sel.Venue != "" {
			cleanVenue := strings.ToLower(strings.TrimSpace(sel.Venue))
			if sel.IsAutonomous {
				if len(w.Connections.AllowedVenues) == 0 || !slices.Contains(w.Connections.AllowedVenues, cleanVenue) {
					return fmt.Errorf("%w: wallet %s does not authorize autonomous execution on venue %s", ErrPolicyDenied, w.Handle, sel.Venue)
				}
			} else if len(w.Connections.AllowedVenues) > 0 && !slices.Contains(w.Connections.AllowedVenues, cleanVenue) {
				return fmt.Errorf("%w: wallet %s is not connected to venue %s", ErrPolicyDenied, w.Handle, sel.Venue)
			}
		}
		return nil
	}

	// 1. Explicit handle or walletId.
	if target := firstStr(strings.TrimPrefix(strings.TrimSpace(sel.WalletHandle), "@wallet:"), strings.TrimSpace(sel.WalletID)); target != "" {
		for _, w := range wallets {
			if w.ID == target || w.Handle == sel.WalletHandle {
				if err := checkEligible(w); err != nil {
					return WalletPublic{}, err
				}
				return w, nil
			}
		}
		return WalletPublic{}, ErrWalletNotFound
	}

	// 2. Calling skill's approved wallet grant.
	if sk := strings.TrimSpace(sel.SkillGrantID); sk != "" {
		var matches []WalletPublic
		for _, w := range wallets {
			for _, g := range w.Connections.SkillGrants {
				if g.SkillID == sk && (!sel.IsAutonomous || g.ScheduledAllowed) {
					if checkEligible(w) == nil {
						matches = append(matches, w)
					}
					break
				}
			}
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return WalletPublic{}, fmt.Errorf("%w: multiple wallets match skill %q; specify @wallet:<id>", ErrPolicyDenied, sk)
		}
	}

	// 3. Explicit agent assignment.
	if aid := strings.TrimSpace(sel.AgentID); aid != "" {
		var matches []WalletPublic
		for _, w := range wallets {
			if slices.Contains(w.Connections.AgentIDs, aid) && checkEligible(w) == nil {
				matches = append(matches, w)
			}
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		if len(matches) > 1 {
			return WalletPublic{}, fmt.Errorf("%w: multiple wallets assigned to agent %q; specify @wallet:<id>", ErrPolicyDenied, aid)
		}
	}

	// 4. Optional Default Agent wallet fallback.
	for _, w := range wallets {
		if w.Connections.DefaultAgentWallet && checkEligible(w) == nil {
			return w, nil
		}
	}
	return WalletPublic{}, fmt.Errorf("%w: no authorized wallet matched selection contract", ErrPolicyDenied)
}

func (s *Service) resolveDestinationAddressLocked(ctx context.Context, raw string) (canonical string, pubKey [32]byte, allowedForm string, err error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "@wallet:") {
		targetW, wErr := s.getWalletLocked(ctx, trimmed)
		if wErr != nil {
			return "", pubKey, "", wErr
		}
		canon, pk, vErr := ValidateSolanaPublicAddress(targetW.PublicKey)
		return canon, pk, targetW.Handle, vErr
	}
	canon, pk, err := ValidateSolanaPublicAddress(trimmed)
	return canon, pk, canon, err
}

func (s *Service) hasUnresolvedBroadcastLocked(ctx context.Context, walletID string) bool {
	var cnt int
	_ = s.db.QueryRowContext(ctx,
		`SELECT COUNT(1) FROM ledger WHERE wallet_id = ? AND state IN (?, ?, ?)`,
		walletID, LedgerReserved, LedgerBroadcast, LedgerUnknown,
	).Scan(&cnt)
	return cnt > 0
}

func (s *Service) fetchBlockhashOrFixture(ctx context.Context, walletID, primaryURL, fallbackURL string) ([32]byte, uint64, error) {
	var bh [32]byte
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		return sha256.Sum256([]byte("fixture-blockhash-" + walletID + "-" + fmt.Sprintf("%d", s.now().UnixNano()))), 0, nil
	}
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	cacheKey := rpcURLHashKey(primaryURL)
	if s.rpcRT != nil {
		now := s.now()
		s.rpcRT.mu.Lock()
		if hit, ok := s.rpcRT.blockhashCache[cacheKey]; ok && now.Before(hit.expiresAt) {
			s.rpcRT.mu.Unlock()
			return hit.blockhash, hit.lastValidBlockHeight, nil
		}
		s.rpcRT.mu.Unlock()
		entry, err := s.rpcRT.blockhashFlight.Do(cacheKey, func() (cachedBlockhashEntry, error) {
			b, lvh, fErr := s.fetchBlockhashUncached(ctx, primaryURL, fallbackURL)
			if fErr != nil {
				return cachedBlockhashEntry{}, fErr
			}
			ent := cachedBlockhashEntry{
				blockhash:            b,
				lastValidBlockHeight: lvh,
				expiresAt:            s.now().Add(blockhashCacheTTL),
			}
			s.rpcRT.mu.Lock()
			if len(s.rpcRT.blockhashCache) > 64 {
				clear(s.rpcRT.blockhashCache)
			}
			s.rpcRT.blockhashCache[cacheKey] = ent
			s.rpcRT.mu.Unlock()
			return ent, nil
		})
		if err != nil {
			return bh, 0, err
		}
		return entry.blockhash, entry.lastValidBlockHeight, nil
	}
	return s.fetchBlockhashUncached(ctx, primaryURL, fallbackURL)
}

func (s *Service) fetchBlockhashUncached(ctx context.Context, primaryURL, fallbackURL string) ([32]byte, uint64, error) {
	var bh [32]byte
	var bhResp struct {
		Value struct {
			Blockhash            string `json:"blockhash"`
			LastValidBlockHeight uint64 `json:"lastValidBlockHeight"`
		} `json:"value"`
	}
	_, err := rpcJSONCall(ctx, s.cfg.RPCTransport, primaryURL, "getLatestBlockhash", []any{map[string]string{"commitment": "confirmed"}}, &bhResp)
	if err != nil && strings.TrimSpace(fallbackURL) != "" {
		_, fbErr := rpcJSONCall(ctx, s.cfg.RPCTransport, fallbackURL, "getLatestBlockhash", []any{map[string]string{"commitment": "confirmed"}}, &bhResp)
		if fbErr == nil {
			err = nil
		}
	}
	if err != nil {
		return bh, 0, fmt.Errorf("fetch blockhash failed: %w", err)
	}
	rawBH, err := Base58Decode(bhResp.Value.Blockhash)
	if err != nil || len(rawBH) != 32 {
		return bh, 0, errors.New("invalid recent blockhash from RPC")
	}
	copy(bh[:], rawBH)
	return bh, bhResp.Value.LastValidBlockHeight, nil
}

func (s *Service) isOwnedWalletAddressLocked(ctx context.Context, pubkey string) (owned bool, isVault bool) {
	if strings.TrimSpace(pubkey) == "" {
		return false, false
	}
	var role string
	if err := s.db.QueryRowContext(ctx, `SELECT role FROM wallets WHERE public_key = ? LIMIT 1`, strings.TrimSpace(pubkey)).Scan(&role); err != nil {
		return false, false
	}
	return true, role == RoleVault
}

func (s *Service) mainnetCustodyBlocked(w WalletPublic, op string) bool {
	if isMiningOperation(op) || w.Custody != CustodyNativeSigner {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(w.RPC.Cluster), "mainnet-beta") {
		return false
	}
	if (s.cfg.DaemonMode || s.cfg.RequireOwnerAuth || strings.TrimSpace(s.cfg.SocketPath) != "") && !s.cfg.FixtureMode && !s.cfg.AllowMainnetCustody {
		return true
	}
	return false
}

func isOutgoingValueOp(op string) bool {
	switch op {
	case "solana.nativeTransfer", "solana.batchNativeTransfer", "solana.splTransferChecked",
		"jupiter.swap", "jupiter.triggerV1",
		DeFiOpDeposit, DeFiOpStake, DeFiOpSupply:
		return true
	default:
		return false
	}
}

func reviewSOLDebit(rev WalletReview) (uint64, error) {
	switch rev.Operation {
	case "solana.nativeTransfer", "solana.batchNativeTransfer", MiningOpCommit, MiningOpSession:
		if rev.AmountRaw > math.MaxUint64-rev.EstimatedFeeLamports {
			return 0, errors.New("debit overflows uint64")
		}
		return rev.AmountRaw + rev.EstimatedFeeLamports, nil
	case "jupiter.swap":
		if rev.Mint == onchain.SOL {
			if rev.AmountRaw > math.MaxUint64-rev.EstimatedFeeLamports {
				return 0, errors.New("debit overflows uint64")
			}
			return rev.AmountRaw + rev.EstimatedFeeLamports, nil
		}
		return rev.EstimatedFeeLamports, nil
	case "jupiter.triggerV1", DeFiOpDeposit, DeFiOpStake, DeFiOpSupply:
		if rev.Mint == onchain.SOL && rev.AmountRaw > 0 {
			if rev.AmountRaw > math.MaxUint64-rev.EstimatedFeeLamports {
				return 0, errors.New("debit overflows uint64")
			}
			return rev.AmountRaw + rev.EstimatedFeeLamports, nil
		}
		return rev.EstimatedFeeLamports, nil
	case "solana.closeTokenAccount", "solana.batchCloseTokenAccount", "solana.burnAndCloseTokenAccount":
		// Closing empty or burned dust token accounts reclaims ~0.00203928 SOL rent per account (net positive SOL).
		return 0, nil
	default:
		return rev.EstimatedFeeLamports, nil
	}
}

func reviewSPLDebit(rev WalletReview) (mint string, amountRaw uint64) {
	switch rev.Operation {
	case "solana.splTransferChecked":
		if rev.Mint != "" && rev.AmountRaw > 0 {
			return rev.Mint, rev.AmountRaw
		}
	case "jupiter.swap", "jupiter.triggerV1", DeFiOpDeposit, DeFiOpStake, DeFiOpSupply:
		if rev.Mint != "" && rev.Mint != onchain.SOL && rev.AmountRaw > 0 {
			return rev.Mint, rev.AmountRaw
		}
	}
	return "", 0
}

func findTokenCap(caps []AssetCap, mint string) (AssetCap, bool) {
	for _, tc := range caps {
		if strings.TrimSpace(tc.Mint) == mint {
			return tc, true
		}
	}
	return AssetCap{}, false
}

// PrepareReview validates signer policy fail-closed, constructs a canonical unsigned Solana transaction
// message, simulates it on the wallet's execution RPC, and persists an immutable review.
func (s *Service) PrepareReview(ctx context.Context, req PrepareReviewRequest) (WalletReview, error) {
	op := normalizeMiningOp(req.Operation)
	if op == "" {
		op = "solana.nativeTransfer"
	}
	if op != "solana.nativeTransfer" && op != "solana.batchNativeTransfer" && op != "solana.splTransferChecked" && op != "solana.closeTokenAccount" && op != "solana.batchCloseTokenAccount" && op != "solana.burnAndCloseTokenAccount" && op != "jupiter.swap" && op != "jupiter.triggerV1" && !isSolanaDeFiOp(op) && !isMiningOperation(op) {
		return WalletReview{}, fmt.Errorf("%w: unsupported prepare operation %q", ErrPolicyDenied, op)
	}

	solPriceUSD := s.effectiveSOLPriceUSD(ctx)

	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, req.WalletID)
	if err != nil {
		s.mu.Unlock()
		return WalletReview{}, err
	}
	if w.Custody == CustodyWatch || w.Role == RoleWatch {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: watch-only wallet cannot sign", ErrRoleDenied)
	}
	if w.Policy.Frozen {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: wallet is frozen", ErrPolicyDenied)
	}
	panicToVaultOK := false
	if req.PanicEvacuate && !req.IsBotOrAuto && w.Role != RoleVault && (op == "solana.nativeTransfer" || op == "solana.splTransferChecked") {
		if candDest, _, _, dErr := s.resolveDestinationAddressLocked(ctx, req.Destination); dErr == nil {
			if _, isVault := s.isOwnedWalletAddressLocked(ctx, candDest); isVault {
				panicToVaultOK = true
			}
		}
	}
	if gFrozen, gReason := s.isGlobalFrozenLocked(ctx); gFrozen && !panicToVaultOK {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(gReason, "owner freeze"))
	}
	if s.hasUnresolvedBroadcastLocked(ctx, w.ID) {
		s.mu.Unlock()
		return WalletReview{}, ErrAmbiguousState
	}
	if w.Policy.ExpiresAt > 0 && s.now().UTC().Unix() > w.Policy.ExpiresAt {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: wallet policy expired", ErrPolicyDenied)
	}
	// Enforce hourly and daily transaction count quotas per wallet+cluster.
	if w.Policy.MaxTxPerHour > 0 || w.Policy.MaxTxPerDay > 0 {
		nowUnix := s.now().UTC().Unix()
		activeCluster := firstStr(w.RPC.Cluster, "mainnet-beta")
		if w.Policy.MaxTxPerHour > 0 {
			var hrCount uint32
			_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ledger WHERE wallet_id = ? AND cluster = ? AND state != ? AND created_at >= ?`,
				w.ID, activeCluster, LedgerFailed, nowUnix-3600).Scan(&hrCount)
			if hrCount >= w.Policy.MaxTxPerHour {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: hourly transaction quota (%d/hr) reached", ErrPolicyDenied, w.Policy.MaxTxPerHour)
			}
		}
		if w.Policy.MaxTxPerDay > 0 {
			var dayCount uint32
			_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ledger WHERE wallet_id = ? AND cluster = ? AND state != ? AND created_at >= ?`,
				w.ID, activeCluster, LedgerFailed, nowUnix-86400).Scan(&dayCount)
			if dayCount >= w.Policy.MaxTxPerDay {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: daily transaction quota (%d/day) reached", ErrPolicyDenied, w.Policy.MaxTxPerDay)
			}
		}
	}
	reqAgentID := strings.TrimSpace(req.AgentID)
	reqVenue := strings.ToLower(strings.TrimSpace(req.Venue))
	reqSkillID := strings.TrimSpace(req.SkillGrantID)
	var activeSkillGrant *SkillGrant
	if reqSkillID != "" {
		for i := range w.Connections.SkillGrants {
			if strings.TrimSpace(w.Connections.SkillGrants[i].SkillID) == reqSkillID {
				g := w.Connections.SkillGrants[i]
				activeSkillGrant = &g
				break
			}
		}
		if activeSkillGrant == nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: skill grant %q is not bound to wallet %s", ErrRoleDenied, reqSkillID, w.Handle)
		}
		if len(activeSkillGrant.Actions) == 0 || !slices.Contains(activeSkillGrant.Actions, op) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: skill grant %q does not permit operation %q", ErrPolicyDenied, reqSkillID, op)
		}
		if req.IsBotOrAuto && !activeSkillGrant.ScheduledAllowed {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: skill grant %q prohibits scheduled/autonomous execution", ErrPolicyDenied, reqSkillID)
		}
	}
	if req.IsBotOrAuto {
		if isMiningOperation(op) {
			if w.Role != RoleMining || w.Policy.Mining == nil {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: mining wallet requires MiningPolicy", ErrRoleDenied)
			}
			// MiningOpReveal moves 0 SOL and strictly prevents irreversible 10% unrevealed
			// forfeiture, so locally sealed commits are ALWAYS auto-revealable across all
			// RoleMining approval modes independent of AutoClaim.
			if op != MiningOpReveal {
				if w.Policy.ApprovalMode == ApprovalManualReview {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: mining wallet requires Semi-Auto or Auto policy", ErrRoleDenied)
				}
				if w.Policy.ApprovalMode == ApprovalSemiAuto && !((isMiningClaimOp(op) && w.Policy.Mining.AutoClaim) || (op == MiningOpFallbackSettle && w.Policy.Mining.AllowFallbackCrank)) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: Semi-Auto mining prohibits unattended commit, stake, or session operations", ErrRoleDenied)
				}
				if op == MiningOpStake && !w.Policy.Mining.AutoStakeWensat {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: unattended stake requires AutoStakeWensat enabled on MiningPolicy", ErrRoleDenied)
				}
				if op == MiningOpUnstake || op == MiningOpFcodDeposit || op == MiningOpFcodRedeem {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: %s requires manual owner authorization", ErrRoleDenied, op)
				}
			}
		} else {
			// Allow owner-configured Auto-Sweep transfers to w.Policy.Sweep.Destination on any non-manual native wallet (including Mining).
			isAuthorizedSweep := false
			if (op == "solana.nativeTransfer" || op == "solana.splTransferChecked") &&
				w.Custody == CustodyNativeSigner &&
				w.Role != RoleVault &&
				w.Policy.ApprovalMode != ApprovalManualReview &&
				w.Policy.Sweep != nil &&
				w.Policy.Sweep.Enabled &&
				strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
				if op == "solana.nativeTransfer" || w.Policy.Sweep.SweepTokens {
					if reqDest, _, reqHandle, dErr := s.resolveDestinationAddressLocked(ctx, req.Destination); dErr == nil {
						if swDest, _, swHandle, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil {
							isAuthorizedSweep = reqDest == swDest || (swHandle != "" && reqHandle == swHandle)
						}
					}
				}
			}
			if !isAuthorizedSweep {
				if w.Role == RoleVault || w.Role == RoleMining || w.Policy.ApprovalMode == ApprovalManualReview || !w.Connections.AllowTradeBots {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: wallet prohibits autonomous execution", ErrRoleDenied)
				}
				if reqAgentID != "" && !slices.Contains(w.Connections.AgentIDs, reqAgentID) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: agent %q is not bound to wallet %s", ErrRoleDenied, reqAgentID, w.Handle)
				}
				if reqVenue != "" && (len(w.Connections.AllowedVenues) == 0 || !slices.Contains(w.Connections.AllowedVenues, reqVenue)) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: venue %q is not allowed on wallet %s", ErrPolicyDenied, reqVenue, w.Handle)
				}
			}
		}
	}
	opAllowed := op == "solana.closeTokenAccount" || op == "solana.batchCloseTokenAccount" || op == "solana.burnAndCloseTokenAccount" || panicToVaultOK || slices.Contains(w.Policy.Operations, op)
	if !opAllowed && op == "solana.batchNativeTransfer" {
		opAllowed = slices.Contains(w.Policy.Operations, "solana.nativeTransfer")
	}
	if !opAllowed && op == "jupiter.triggerV1" {
		opAllowed = slices.Contains(w.Policy.Operations, "jupiter.swap")
	}
	if !opAllowed && isSolanaDeFiOp(op) && !req.IsBotOrAuto {
		opAllowed = slices.Contains(w.Policy.Operations, "jupiter.swap")
	}
	if !opAllowed {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: operation %q is not permitted in policy", ErrPolicyDenied, op)
	}
	if s.mainnetCustodyBlocked(w, op) {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: mainnet non-WEN custody signing is locked inside fased-signer (start with --allow-mainnet-custody to unlock)", ErrPolicyDenied)
	}
	if op != "solana.closeTokenAccount" && op != "solana.batchCloseTokenAccount" && op != "solana.burnAndCloseTokenAccount" && !panicToVaultOK && (!slices.Contains(w.Policy.Programs, SolanaSystemProgram) || !slices.Contains(w.Policy.Programs, SolanaComputeBudget)) {
		s.mu.Unlock()
		return WalletReview{}, fmt.Errorf("%w: System and ComputeBudget programs must be allowed", ErrPolicyDenied)
	}

	var (
		destAddr          string
		destPK            [32]byte
		mintAddr          string
		outputMintAddr    string
		mintPK            [32]byte
		symbol            = "SOL"
		amountRaw         = req.AmountRaw
		amountHuman       string
		quotedOutRaw      uint64
		minOutRaw         uint64
		slippageBps       uint32
		estimatedUSD      float64
		decimals          uint8  = 9
		estFeeLamports    uint64 = 5_000
		programs          []string
		miningDetails     preparedMiningDetails
		batchTransferLegs []onchain.NativeTransferLeg
		batchCloseLegs    []onchain.CloseTokenAccountLeg
		batchBurnLegs     []onchain.BurnAndCloseTokenAccountLeg
		extMsgBytes       []byte
		extALTKeys        []string
		extHasCoSigs      bool
		usedBridgeDest    bool
	)

	switch op {
	case "solana.nativeTransfer":
		if amountRaw == 0 {
			parsed, pErr := ParseHumanSOLToLamports(req.AmountHuman)
			if pErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pErr
			}
			amountRaw = parsed
		}
		var destHandleForm string
		destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
		if err != nil {
			s.mu.Unlock()
			return WalletReview{}, err
		}
		sweepDestOK := false
		if w.Policy.Sweep != nil && w.Policy.Sweep.Enabled && strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
			if sd, _, sdHandle, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil {
				sweepDestOK = sd == destAddr || (sdHandle != "" && sdHandle == destHandleForm)
			}
		}
		destOwned, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
		bridgeDestOK := req.AllowBridgeDeposit && !req.IsBotOrAuto && w.Role != RoleVault
		if bridgeDestOK {
			usedBridgeDest = true
		}
		if !panicToVaultOK && !sweepDestOK && !bridgeDestOK && !(!req.IsBotOrAuto && destOwned) && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: destination %s is not in wallet allowlist", ErrPolicyDenied, destAddr)
		}
		if !panicToVaultOK && w.Policy.MinPerTxLamports > 0 && amountRaw < w.Policy.MinPerTxLamports {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: amount (%s SOL) is below minimum per-transaction floor (%s SOL)", ErrPolicyDenied, FormatLamportsToSOL(amountRaw), FormatLamportsToSOL(w.Policy.MinPerTxLamports))
		}
		if amountRaw > math.MaxUint64-estFeeLamports {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: amount overflows uint64 with fee", ErrPolicyDenied)
		}
		totalDebit := amountRaw + estFeeLamports
		if !panicToVaultOK {
			if w.Policy.SOLCap.MaxPerTxRaw == 0 || totalDebit > w.Policy.SOLCap.MaxPerTxRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: amount+fee exceeds per-transaction cap", ErrPolicyDenied)
			}
			if w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
				w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-totalDebit ||
				w.Policy.SOLCap.MaxDailyRaw == 0 ||
				w.DailySpentLamports+w.DailyReservedLamports+totalDebit > w.Policy.SOLCap.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: amount+fee exceeds remaining daily cap", ErrPolicyDenied)
			}
		}
		amountHuman = FormatLamportsToSOL(amountRaw)
		estimatedUSD = effectiveSOLValuationUSD(solPriceUSD, amountRaw, req.EstimatedUSD)
		programs = []string{SolanaComputeBudget, SolanaSystemProgram}

	case "solana.batchNativeTransfer":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batch native transfers require manual owner authorization", ErrRoleDenied)
		}
		if len(req.BatchTransfers) == 0 || len(req.BatchTransfers) > 16 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batchTransfers requires 1..16 legs", ErrPolicyDenied)
		}
		batchTransferLegs = make([]onchain.NativeTransferLeg, 0, len(req.BatchTransfers))
		var totalBatchLam uint64
		for i, leg := range req.BatchTransfers {
			if leg.AmountRaw == 0 {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: batch leg %d amount must be non-zero", ErrPolicyDenied, i)
			}
			dAddr, dPK, dHandle, dErr := s.resolveDestinationAddressLocked(ctx, leg.Destination)
			if dErr != nil {
				s.mu.Unlock()
				return WalletReview{}, dErr
			}
			dOwned, _ := s.isOwnedWalletAddressLocked(ctx, dAddr)
			if !dOwned && !slices.Contains(w.Policy.Destinations, dAddr) && !slices.Contains(w.Policy.Destinations, dHandle) {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: batch destination %s is not an owned wallet or allowlisted", ErrPolicyDenied, dAddr)
			}
			if totalBatchLam > math.MaxUint64-leg.AmountRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: batch transfer sum overflows uint64", ErrPolicyDenied)
			}
			totalBatchLam += leg.AmountRaw
			batchTransferLegs = append(batchTransferLegs, onchain.NativeTransferLeg{
				Destination: dPK,
				Lamports:    leg.AmountRaw,
			})
			if destAddr == "" {
				destAddr = dAddr
			}
		}
		amountRaw = totalBatchLam
		if len(batchTransferLegs) > 1 {
			destAddr = fmt.Sprintf("batch:%d-wallets", len(batchTransferLegs))
		}
		if amountRaw > math.MaxUint64-estFeeLamports {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batch amount overflows uint64 with fee", ErrPolicyDenied)
		}
		totalDebit := amountRaw + estFeeLamports
		if w.Policy.SOLCap.MaxPerTxRaw == 0 || totalDebit > w.Policy.SOLCap.MaxPerTxRaw {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batch amount+fee exceeds per-transaction cap", ErrPolicyDenied)
		}
		if w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
			w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-totalDebit ||
			w.Policy.SOLCap.MaxDailyRaw == 0 ||
			w.DailySpentLamports+w.DailyReservedLamports+totalDebit > w.Policy.SOLCap.MaxDailyRaw {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batch amount+fee exceeds remaining daily cap", ErrPolicyDenied)
		}
		amountHuman = FormatLamportsToSOL(amountRaw)
		estimatedUSD = effectiveSOLValuationUSD(solPriceUSD, amountRaw, req.EstimatedUSD)
		programs = []string{SolanaComputeBudget, SolanaSystemProgram}

	case "solana.splTransferChecked":
		mintAddr, mintPK, err = ValidateSolanaPublicAddress(req.Mint)
		if err != nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: invalid SPL mint address", ErrPolicyDenied)
		}
		var destHandleForm string
		destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
		if err != nil {
			s.mu.Unlock()
			return WalletReview{}, err
		}
		sweepTokenOK := false
		if w.Policy.Sweep != nil && w.Policy.Sweep.Enabled && w.Policy.Sweep.SweepTokens && strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
			if sd, _, sdHandle, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil {
				if sd == destAddr || (sdHandle != "" && sdHandle == destHandleForm) {
					if len(w.Policy.Sweep.SweepTokenMints) == 0 || slices.Contains(w.Policy.Sweep.SweepTokenMints, mintAddr) {
						sweepTokenOK = true
					}
				}
			}
		}
		destOwned, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
		tokProg := SolanaTokenProgram
		if strings.EqualFold(strings.TrimSpace(req.TokenProgram), "token-2022") || strings.TrimSpace(req.TokenProgram) == SolanaToken2022 {
			tokProg = SolanaToken2022
		}
		openManualSendOK := !req.IsBotOrAuto && (panicToVaultOK || w.Policy.AllowAnySwapToken || w.Policy.MaxDailyUSD > 0)
		tc, ok := findTokenCap(w.Policy.TokenCaps, mintAddr)
		if !sweepTokenOK && !openManualSendOK && (!ok || tc.MaxPerTxRaw == 0 || tc.MaxDailyRaw == 0) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: SPL mint %s has no active token cap", ErrPolicyDenied, mintAddr)
		}
		tokProgAllowed := slices.Contains(w.Policy.Programs, tokProg) || (tokProg == SolanaToken2022 && slices.Contains(w.Policy.Programs, SolanaTokenProgram))
		if !panicToVaultOK && (!tokProgAllowed || !slices.Contains(w.Policy.Programs, SolanaATAProgram)) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: Token and AssociatedToken programs must be allowed", ErrPolicyDenied)
		}
		decimals = req.Decimals
		if decimals == 0 && ok {
			decimals = tc.Decimals
		} else if ok && tc.Decimals != 0 && decimals != tc.Decimals {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: SPL decimals mismatch policy cap (%d != %d)", ErrPolicyDenied, decimals, tc.Decimals)
		}
		if amountRaw == 0 {
			parsed, pErr := ParseHumanAmountToRaw(req.AmountHuman, decimals)
			if pErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pErr
			}
			amountRaw = parsed
		}
		if !sweepTokenOK && !panicToVaultOK && ok && tc.MaxPerTxRaw > 0 && tc.MaxDailyRaw > 0 {
			if amountRaw > tc.MaxPerTxRaw || amountRaw > tc.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: SPL amount exceeds token cap", ErrPolicyDenied)
			}
			tokUse := w.DailyTokenUsage[mintAddr]
			if tokUse.SpentRaw > math.MaxUint64-tokUse.ReservedRaw ||
				tokUse.SpentRaw+tokUse.ReservedRaw > math.MaxUint64-amountRaw ||
				tokUse.SpentRaw+tokUse.ReservedRaw+amountRaw > tc.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: SPL amount exceeds remaining daily token cap", ErrPolicyDenied)
			}
		}
		bridgeTokenDestOK := req.AllowBridgeDeposit && !req.IsBotOrAuto && w.Role != RoleVault
		if bridgeTokenDestOK {
			usedBridgeDest = true
		}
		if !panicToVaultOK && !sweepTokenOK && !bridgeTokenDestOK && !(!req.IsBotOrAuto && destOwned) && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: destination %s is not in wallet allowlist", ErrPolicyDenied, destAddr)
		}
		if activeSkillGrant != nil && len(activeSkillGrant.AllowedMints) > 0 && !slices.Contains(activeSkillGrant.AllowedMints, mintAddr) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: skill grant %q does not allow mint %s", ErrPolicyDenied, activeSkillGrant.SkillID, mintAddr)
		}
		const splATARentLamports uint64 = 2_039_280
		if req.CreateDestATA {
			estFeeLamports += splATARentLamports
		}
		if !panicToVaultOK && (w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
			w.Policy.SOLCap.MaxDailyRaw == 0 ||
			w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: fee and ATA rent lamports exceed remaining SOL cap", ErrPolicyDenied)
		}
		symbol = firstStr(tc.Symbol, mintAddr[:6])
		amountHuman = FormatRawAmount(amountRaw, decimals)
		if mintAddr == onchain.USDC {
			estimatedUSD = float64(amountRaw) / 1_000_000.0
		} else if req.EstimatedUSD > 0 {
			estimatedUSD = req.EstimatedUSD
		}
		programs = []string{SolanaComputeBudget, SolanaATAProgram, tokProg}

	case "solana.closeTokenAccount":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: closing token accounts requires manual owner authorization", ErrRoleDenied)
		}
		mintAddr, mintPK, err = ValidateSolanaPublicAddress(req.Mint)
		if err != nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: invalid mint address for CloseAccount", ErrPolicyDenied)
		}
		if strings.TrimSpace(req.Destination) != "" {
			var destHandleForm string
			destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
			if destAddr != w.PublicKey {
				ownDest, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
				if !ownDest && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: rent reclaim destination %s must be an owned wallet or allowlisted destination", ErrPolicyDenied, destAddr)
				}
			}
		} else {
			destAddr, destPK, err = ValidateSolanaPublicAddress(w.PublicKey)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
		}
		tokProg := SolanaTokenProgram
		if strings.EqualFold(strings.TrimSpace(req.TokenProgram), "token-2022") || strings.TrimSpace(req.TokenProgram) == SolanaToken2022 {
			tokProg = SolanaToken2022
		}
		amountRaw = 0
		symbol = mintAddr[:6]
		amountHuman = "0.00203928"
		programs = []string{SolanaComputeBudget, tokProg}

	case "solana.batchCloseTokenAccount":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: closing token accounts requires manual owner authorization", ErrRoleDenied)
		}
		if len(req.BatchCloseAccounts) == 0 || len(req.BatchCloseAccounts) > 16 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: batchCloseAccounts requires 1..16 accounts", ErrPolicyDenied)
		}
		if strings.TrimSpace(req.Destination) != "" {
			var destHandleForm string
			destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
			if destAddr != w.PublicKey {
				ownDest, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
				if !ownDest && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: rent reclaim destination %s must be an owned wallet or allowlisted destination", ErrPolicyDenied, destAddr)
				}
			}
		} else {
			destAddr, destPK, err = ValidateSolanaPublicAddress(w.PublicKey)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
		}
		batchCloseLegs = make([]onchain.CloseTokenAccountLeg, 0, len(req.BatchCloseAccounts))
		progSet := map[string]bool{SolanaComputeBudget: true}
		programs = []string{SolanaComputeBudget}
		for i, cLeg := range req.BatchCloseAccounts {
			mAddr, mPK, mErr := ValidateSolanaPublicAddress(cLeg.Mint)
			if mErr != nil {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: invalid mint at batch close index %d", ErrPolicyDenied, i)
			}
			tp := SolanaTokenProgram
			if strings.EqualFold(strings.TrimSpace(cLeg.TokenProgram), "token-2022") || strings.TrimSpace(cLeg.TokenProgram) == SolanaToken2022 {
				tp = SolanaToken2022
			}
			if !progSet[tp] {
				progSet[tp] = true
				programs = append(programs, tp)
			}
			batchCloseLegs = append(batchCloseLegs, onchain.CloseTokenAccountLeg{
				Mint:           mPK,
				TokenProgramID: tp,
			})
			if mintAddr == "" {
				mintAddr = mAddr
			}
		}
		amountRaw = 0
		symbol = fmt.Sprintf("%d", len(batchCloseLegs))
		amountHuman = FormatLamportsToSOL(uint64(len(batchCloseLegs)) * 2_039_280)

	case "solana.burnAndCloseTokenAccount":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: burning and closing token accounts requires manual owner authorization", ErrRoleDenied)
		}
		burnInputs := req.BatchBurnCloseAccounts
		if len(burnInputs) == 0 && strings.TrimSpace(req.Mint) != "" && req.AmountRaw > 0 {
			burnInputs = []BatchBurnCloseInput{{
				Mint:         req.Mint,
				AmountRaw:    req.AmountRaw,
				Decimals:     req.Decimals,
				TokenProgram: req.TokenProgram,
			}}
		}
		if len(burnInputs) == 0 || len(burnInputs) > 8 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: burnAndCloseTokenAccount requires 1..8 dust accounts", ErrPolicyDenied)
		}
		if strings.TrimSpace(req.Destination) != "" {
			var destHandleForm string
			destAddr, destPK, destHandleForm, err = s.resolveDestinationAddressLocked(ctx, req.Destination)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
			if destAddr != w.PublicKey {
				ownDest, _ := s.isOwnedWalletAddressLocked(ctx, destAddr)
				if !ownDest && !slices.Contains(w.Policy.Destinations, destAddr) && !slices.Contains(w.Policy.Destinations, destHandleForm) {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: rent reclaim destination %s must be an owned wallet or allowlisted destination", ErrPolicyDenied, destAddr)
				}
			}
		} else {
			destAddr, destPK, err = ValidateSolanaPublicAddress(w.PublicKey)
			if err != nil {
				s.mu.Unlock()
				return WalletReview{}, err
			}
		}
		batchBurnLegs = make([]onchain.BurnAndCloseTokenAccountLeg, 0, len(burnInputs))
		progSet := map[string]bool{SolanaComputeBudget: true}
		programs = []string{SolanaComputeBudget}
		for i, bLeg := range burnInputs {
			mAddr, mPK, mErr := ValidateSolanaPublicAddress(bLeg.Mint)
			if mErr != nil || bLeg.AmountRaw == 0 || bLeg.Decimals > 18 {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: invalid burn-and-close leg at index %d", ErrPolicyDenied, i)
			}
			tp := SolanaTokenProgram
			if strings.EqualFold(strings.TrimSpace(bLeg.TokenProgram), "token-2022") || strings.TrimSpace(bLeg.TokenProgram) == SolanaToken2022 {
				tp = SolanaToken2022
			}
			if !progSet[tp] {
				progSet[tp] = true
				programs = append(programs, tp)
			}
			batchBurnLegs = append(batchBurnLegs, onchain.BurnAndCloseTokenAccountLeg{
				Mint:           mPK,
				AmountRaw:      bLeg.AmountRaw,
				Decimals:       bLeg.Decimals,
				TokenProgramID: tp,
			})
			if mintAddr == "" {
				mintAddr = mAddr
			}
		}
		amountRaw = 0
		symbol = fmt.Sprintf("%d", len(batchBurnLegs))
		amountHuman = FormatLamportsToSOL(uint64(len(batchBurnLegs)) * 2_039_280)

	case "jupiter.triggerV1":
		if req.IsBotOrAuto {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: on-chain Jupiter Trigger V1 orders require manual owner authorization", ErrRoleDenied)
		}
		if strings.TrimSpace(req.RawUnsignedTxBase64) == "" {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: rawUnsignedTxBase64 required for jupiter.triggerV1", ErrPolicyDenied)
		}
		_, ownerPK, pkErr := ValidateSolanaPublicAddress(w.PublicKey)
		if pkErr != nil {
			s.mu.Unlock()
			return WalletReview{}, pkErr
		}
		trigPkt, vErr := onchain.ExtractAndValidateJupiterTriggerPacket(req.RawUnsignedTxBase64, ownerPK)
		if vErr != nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, vErr)
		}
		extMsgBytes = trigPkt.Message
		extALTKeys = trigPkt.AddressLookupTables
		extHasCoSigs = trigPkt.RequiredSignatures > 1
		destAddr = onchain.JupiterTriggerV1
		mintAddr = strings.TrimSpace(req.Mint)
		outputMintAddr = strings.TrimSpace(req.OutputMint)
		decimals = req.Decimals
		if decimals == 0 {
			if mintAddr == onchain.SOL {
				decimals = 9
			} else {
				decimals = 6
			}
		}
		amountHuman = strings.TrimSpace(req.AmountHuman)
		if amountRaw == 0 && amountHuman != "" && amountHuman != "0" {
			parsed, pErr := ParseHumanAmountToRaw(amountHuman, decimals)
			if pErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pErr
			}
			amountRaw = parsed
		}
		if amountHuman == "" {
			amountHuman = FormatRawAmount(amountRaw, decimals)
		}
		symbol = firstStr(strings.TrimSpace(req.Symbol), firstStr(shortMintLabel(mintAddr), "ORDER"))
		estFeeLamports = 15_000
		estimatedUSD = req.EstimatedUSD
		if amountRaw > 0 {
			if mintAddr == onchain.SOL {
				if amountRaw > math.MaxUint64-estFeeLamports {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: Trigger V1 SOL amount overflows uint64", ErrPolicyDenied)
				}
				solNeed := amountRaw + estFeeLamports
				if w.Policy.SOLCap.MaxPerTxRaw < solNeed ||
					w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
					w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-solNeed ||
					w.DailySpentLamports+w.DailyReservedLamports+solNeed > w.Policy.SOLCap.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: Trigger V1 SOL amount exceeds wallet SOL cap", ErrPolicyDenied)
				}
				if estimatedUSD <= 0 {
					estimatedUSD = effectiveSOLValuationUSD(solPriceUSD, amountRaw, 0)
				}
			} else if mintAddr != "" {
				if tc, ok := findTokenCap(w.Policy.TokenCaps, mintAddr); ok {
					if amountRaw > tc.MaxPerTxRaw {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: Trigger V1 token amount exceeds per-tx cap for %s", ErrPolicyDenied, mintAddr)
					}
					tokUse := w.DailyTokenUsage[mintAddr]
					if tokUse.SpentRaw > math.MaxUint64-tokUse.ReservedRaw ||
						tokUse.SpentRaw+tokUse.ReservedRaw > math.MaxUint64-amountRaw ||
						tokUse.SpentRaw+tokUse.ReservedRaw+amountRaw > tc.MaxDailyRaw {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: Trigger V1 token amount exceeds daily cap for %s", ErrPolicyDenied, mintAddr)
					}
				} else if !w.Policy.AllowAnySwapToken && w.Policy.MaxDailyUSD <= 0 {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: Trigger V1 token mint %s is not allowlisted in wallet token caps", ErrPolicyDenied, mintAddr)
				}
				if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
					w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
				}
				if estimatedUSD <= 0 && mintAddr == onchain.USDC {
					estimatedUSD = float64(amountRaw) / 1_000_000.0
				}
			}
			if (w.Policy.MaxDailyUSD > 0 || w.Policy.MaxWeeklyUSD > 0 || w.Policy.DailyLossCapUSD > 0) && estimatedUSD <= 0 {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: Trigger V1 order requires non-zero USD valuation when USD caps are configured", ErrPolicyDenied)
			}
			if w.Policy.MaxDailyUSD > 0 && estimatedUSD > w.Policy.MaxDailyUSD {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: Trigger V1 order ($%.2f) exceeds max daily USD cap ($%.2f)", ErrPolicyDenied, estimatedUSD, w.Policy.MaxDailyUSD)
			}
		} else {
			if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
				w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
			}
		}
		programs = trigPkt.Programs

	case "jupiter.swap":
		if req.JupiterQuote == nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: jupiterQuote required for jupiter.swap", ErrPolicyDenied)
		}
		q := *req.JupiterQuote
		if !slices.Contains(w.Policy.Programs, SolanaJupiterV6Program) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: Jupiter v6 program is not permitted in policy", ErrPolicyDenied)
		}
		for _, ix := range q.Instructions {
			progOK := slices.Contains(w.Policy.Programs, ix.ProgramID)
			if !progOK && ix.ProgramID == SolanaToken2022 && slices.Contains(w.Policy.Programs, SolanaTokenProgram) {
				progOK = true
			}
			if !progOK {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap instruction program %s not permitted in policy", ErrPolicyDenied, ix.ProgramID)
			}
		}
		maxSlip := w.Policy.MaxSlippageBps
		if activeSkillGrant != nil && activeSkillGrant.MaxSlippageBps > 0 && activeSkillGrant.MaxSlippageBps < maxSlip {
			maxSlip = activeSkillGrant.MaxSlippageBps
		}
		if maxSlip == 0 || uint32(q.SlippageBPS) > maxSlip {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap slippage %d bps exceeds max %d bps", ErrPolicyDenied, q.SlippageBPS, maxSlip)
		}
		if req.OutputMint != "" && q.OutputMint != strings.TrimSpace(req.OutputMint) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap output mint mismatch", ErrPolicyDenied)
		}
		openSwapsEnabled := w.Policy.AllowAnySwapToken || w.Policy.MaxDailyUSD > 0
		if q.OutputMint != onchain.SOL && !openSwapsEnabled {
			if _, ok := findTokenCap(w.Policy.TokenCaps, q.OutputMint); !ok {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap output mint %s is not allowlisted in wallet token caps", ErrPolicyDenied, q.OutputMint)
			}
		}
		if w.Policy.BlockFreezeAuthority && req.OutputFreezeAuthority && q.OutputMint != onchain.SOL {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: output token has active freeze authority (blocked by wallet policy)", ErrPolicyDenied)
		}
		if w.Policy.MinOrganicScore > 0 && q.OutputMint != onchain.SOL && q.OutputMint != onchain.USDC && req.OutputOrganicScore != nil && *req.OutputOrganicScore < w.Policy.MinOrganicScore {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: output token organic score %.0f is below policy floor %.0f", ErrPolicyDenied, *req.OutputOrganicScore, w.Policy.MinOrganicScore)
		}
		if activeSkillGrant != nil && len(activeSkillGrant.AllowedMints) > 0 {
			if !slices.Contains(activeSkillGrant.AllowedMints, q.InputMint) || !slices.Contains(activeSkillGrant.AllowedMints, q.OutputMint) {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: skill grant %q does not allow swap mint pair", ErrPolicyDenied, activeSkillGrant.SkillID)
			}
		}
		if q.Owner != "" && q.Owner != w.PublicKey {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap quote owner differs from wallet", ErrPolicyDenied)
		}
		q.Owner = w.PublicKey
		inRaw, uErr := onchain.Uint(q.Amount)
		if uErr != nil || inRaw == 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: invalid swap input amount", ErrPolicyDenied)
		}
		outRaw, oErr := onchain.Uint(q.Output)
		if oErr != nil || outRaw == 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap output amount must be positive", ErrPolicyDenied)
		}
		// Compute conservative minOutRaw and enforce caller/floor minimums so worst-price
		// outputs (e.g. q.Output="1") cannot drain a wallet cap.
		minOutRaw = outRaw
		if q.SlippageBPS > 0 && q.SlippageBPS < 10_000 {
			minOutRaw = outRaw * uint64(10_000-q.SlippageBPS) / 10_000
		}
		if q.MinimumOutput != "" {
			if parsedMin, mErr := onchain.Uint(q.MinimumOutput); mErr == nil && parsedMin > minOutRaw {
				minOutRaw = parsedMin
			}
		}
		if req.MinOutputRaw > 0 && outRaw < req.MinOutputRaw {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap output %d below required floor %d", ErrPolicyDenied, outRaw, req.MinOutputRaw)
		}
		if minOutRaw == 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap minimum output must be positive after slippage", ErrPolicyDenied)
		}
		// Catch degenerate USDC/SOL worst-price drain (e.g. >= 0.01 SOL quoted for < $0.01 USDC).
		if q.InputMint == onchain.SOL && q.OutputMint == onchain.USDC && inRaw >= 10_000_000 && outRaw < 10_000 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: swap output %d micro-USDC for %d lamports fails minimum price floor", ErrPolicyDenied, outRaw, inRaw)
		}
		if q.InputMint == onchain.USDC {
			estimatedUSD = float64(inRaw) / 1_000_000.0
		} else if q.OutputMint == onchain.USDC {
			estimatedUSD = float64(outRaw) / 1_000_000.0
		} else if req.EstimatedUSD > 0 {
			estimatedUSD = req.EstimatedUSD
		} else if q.InputMint == onchain.SOL {
			estimatedUSD = effectiveSOLValuationUSD(solPriceUSD, inRaw, 0)
		}
		if w.Policy.MaxDailyUSD > 0 && estimatedUSD > w.Policy.MaxDailyUSD {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: estimated swap notional ($%.2f) exceeds daily USD cap ($%.2f)", ErrPolicyDenied, estimatedUSD, w.Policy.MaxDailyUSD)
		}
		quotedOutRaw = outRaw
		outputMintAddr = q.OutputMint
		slippageBps = uint32(q.SlippageBPS)

		feeWorst := max(q.FeeLamports, q.MaxFeeLamports)
		if feeWorst > estFeeLamports {
			estFeeLamports = feeWorst
		}
		// Derive ATA creation rent inside signer from actual AssociatedToken setup instructions
		// instead of trusting caller-supplied q.RentLamports (which could be zeroed).
		const solanaATARentLamports uint64 = 2_039_280
		var ataSetupCount uint64
		for _, ix := range q.Instructions {
			if ix.ProgramID == SolanaATAProgram {
				ataSetupCount++
			}
		}
		effectiveRent := max(q.RentLamports, ataSetupCount*solanaATARentLamports)
		if effectiveRent > 0 {
			if estFeeLamports > math.MaxUint64-effectiveRent {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap fee+rent overflows uint64", ErrPolicyDenied)
			}
			estFeeLamports += effectiveRent
		}
		if q.InputMint == onchain.SOL {
			if inRaw > math.MaxUint64-estFeeLamports {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap SOL amount overflows with fee", ErrPolicyDenied)
			}
			totalDebit := inRaw + estFeeLamports
			if w.Policy.SOLCap.MaxPerTxRaw == 0 || totalDebit > w.Policy.SOLCap.MaxPerTxRaw ||
				w.DailySpentLamports+w.DailyReservedLamports+totalDebit > w.Policy.SOLCap.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap SOL amount+fee exceeds wallet cap", ErrPolicyDenied)
			}
			amountHuman = FormatLamportsToSOL(inRaw)
		} else {
			tc, ok := findTokenCap(w.Policy.TokenCaps, q.InputMint)
			if ok {
				if tc.MaxPerTxRaw == 0 || tc.MaxDailyRaw == 0 || inRaw > tc.MaxPerTxRaw || inRaw > tc.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: swap input mint %s exceeds or lacks token cap", ErrPolicyDenied, q.InputMint)
				}
				tokUse := w.DailyTokenUsage[q.InputMint]
				if tokUse.SpentRaw > math.MaxUint64-tokUse.ReservedRaw ||
					tokUse.SpentRaw+tokUse.ReservedRaw > math.MaxUint64-inRaw ||
					tokUse.SpentRaw+tokUse.ReservedRaw+inRaw > tc.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: swap input mint %s exceeds remaining daily token cap", ErrPolicyDenied, q.InputMint)
				}
				amountHuman = FormatRawAmount(inRaw, tc.Decimals)
			} else if !openSwapsEnabled {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: swap input mint %s exceeds or lacks token cap", ErrPolicyDenied, q.InputMint)
			} else {
				inDec := req.Decimals
				if inDec == 0 {
					inDec = 6
				}
				amountHuman = FormatRawAmount(inRaw, inDec)
			}
			if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
				w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
			}
		}
		if vErr := onchain.ValidateInstructions(q); vErr != nil {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, vErr)
		}
		mintAddr = q.InputMint
		destAddr = q.OutputMint
		amountRaw = inRaw
		symbol = "JUP-SWAP"
		progList := []string{SolanaComputeBudget}
		for _, ix := range q.Instructions {
			if !slices.Contains(progList, ix.ProgramID) {
				progList = append(progList, ix.ProgramID)
			}
		}
		programs = progList

	case DeFiOpDeposit, DeFiOpWithdraw, DeFiOpClaim, DeFiOpStake, DeFiOpSupply:
		progID := strings.TrimSpace(req.DeFiProgramID)
		if progID == "" {
			progID = strings.TrimSpace(req.Destination)
		}
		if !onchain.IsAllowedSolanaDeFiProgram(progID) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: DeFi program %q is not in Fased pinned allowlist", ErrPolicyDenied, progID)
		}
		if !slices.Contains(w.Policy.Programs, progID) {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: DeFi execution requires program %s allowlisted in wallet policy", ErrPolicyDenied, progID)
		}
		destAddr = progID
		mintAddr = strings.TrimSpace(req.Mint)
		if mintAddr == "" {
			mintAddr = onchain.SOL
		}
		outputMintAddr = strings.TrimSpace(req.OutputMint)
		symbol = firstStr(strings.TrimSpace(req.Symbol), shortMintLabel(mintAddr))
		decimals = req.Decimals
		if decimals == 0 {
			if mintAddr == onchain.SOL {
				decimals = 9
			} else {
				decimals = 6
			}
		}
		amountHuman = strings.TrimSpace(req.AmountHuman)
		if amountRaw == 0 && amountHuman != "" && amountHuman != "0" {
			parsed, pErr := ParseHumanAmountToRaw(amountHuman, decimals)
			if pErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pErr
			}
			amountRaw = parsed
		}
		if isSolanaDeFiOutgoingOp(op) && amountRaw == 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: amount must be positive for %s", ErrPolicyDenied, op)
		}
		if amountHuman == "" {
			amountHuman = FormatRawAmount(amountRaw, decimals)
		}
		minOutRaw = req.MinOutputRaw
		slippageBps = req.SlippageBps
		rawTx := strings.TrimSpace(req.RawUnsignedTxBase64)
		if rawTx != "" {
			_, ownerPK, pkErr := ValidateSolanaPublicAddress(w.PublicKey)
			if pkErr != nil {
				s.mu.Unlock()
				return WalletReview{}, pkErr
			}
			defiPkt, vErr := onchain.ExtractAndValidateSolanaDeFiPacketStrict(rawTx, onchain.DeFiValidationSpec{
				Owner:             ownerPK,
				Op:                op,
				ExpectedProgramID: progID,
				InputMint:         mintAddr,
				OutputMint:        outputMintAddr,
				MaxInputRaw:       amountRaw,
				MinOutputRaw:      req.MinOutputRaw,
				MaxSlippageBps:    req.SlippageBps,
			})
			if vErr != nil {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, vErr)
			}
			extMsgBytes = defiPkt.Message
			extALTKeys = defiPkt.AddressLookupTables
			extHasCoSigs = defiPkt.RequiredSignatures > 1
			programs = defiPkt.Programs
		} else {
			isFixtureOrDevnet := s.cfg.FixtureMode || strings.EqualFold(strings.TrimSpace(w.RPC.Cluster), "devnet")
			if !isFixtureOrDevnet {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: Mainnet DeFi %s requires rawUnsignedTxBase64 from protocol builder or LST Jupiter route", ErrPolicyDenied, op)
			}
			programs = []string{SolanaComputeBudget, SolanaMemoProgram, progID}
		}
		estimatedUSD = req.EstimatedUSD
		estFeeLamports = 15_000
		if isSolanaDeFiOutgoingOp(op) {
			if mintAddr == onchain.SOL {
				if amountRaw > math.MaxUint64-estFeeLamports {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: DeFi SOL amount overflows uint64", ErrPolicyDenied)
				}
				solNeed := amountRaw + estFeeLamports
				if w.Policy.SOLCap.MaxPerTxRaw < solNeed ||
					w.DailySpentLamports > math.MaxUint64-w.DailyReservedLamports ||
					w.DailySpentLamports+w.DailyReservedLamports > math.MaxUint64-solNeed ||
					w.DailySpentLamports+w.DailyReservedLamports+solNeed > w.Policy.SOLCap.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: DeFi SOL amount exceeds wallet SOL cap", ErrPolicyDenied)
				}
			} else {
				if tc, ok := findTokenCap(w.Policy.TokenCaps, mintAddr); ok {
					if amountRaw > tc.MaxPerTxRaw {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: DeFi token amount exceeds per-tx cap for %s", ErrPolicyDenied, mintAddr)
					}
					tokUse := w.DailyTokenUsage[mintAddr]
					if tokUse.SpentRaw > math.MaxUint64-tokUse.ReservedRaw ||
						tokUse.SpentRaw+tokUse.ReservedRaw > math.MaxUint64-amountRaw ||
						tokUse.SpentRaw+tokUse.ReservedRaw+amountRaw > tc.MaxDailyRaw {
						s.mu.Unlock()
						return WalletReview{}, fmt.Errorf("%w: DeFi token amount exceeds daily cap for %s", ErrPolicyDenied, mintAddr)
					}
				} else if !w.Policy.AllowAnySwapToken && w.Policy.MaxDailyUSD <= 0 {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: DeFi token mint %s is not allowlisted in wallet token caps", ErrPolicyDenied, mintAddr)
				}
				if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
					w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
					s.mu.Unlock()
					return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
				}
			}
		} else {
			if w.Policy.SOLCap.MaxPerTxRaw < estFeeLamports ||
				w.DailySpentLamports+w.DailyReservedLamports+estFeeLamports > w.Policy.SOLCap.MaxDailyRaw {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: fee lamports exceed remaining SOL cap", ErrPolicyDenied)
			}
		}
		if isSolanaDeFiOutgoingOp(op) && estimatedUSD <= 0 {
			if mintAddr == onchain.USDC {
				estimatedUSD = float64(amountRaw) / 1_000_000.0
			} else if mintAddr == onchain.SOL {
				estimatedUSD = effectiveSOLValuationUSD(solPriceUSD, amountRaw, 0)
			}
		}
		if isSolanaDeFiOutgoingOp(op) && (w.Policy.MaxDailyUSD > 0 || w.Policy.MaxWeeklyUSD > 0 || w.Policy.DailyLossCapUSD > 0) && estimatedUSD <= 0 {
			s.mu.Unlock()
			return WalletReview{}, fmt.Errorf("%w: outgoing DeFi action requires non-zero USD valuation when USD caps are configured", ErrPolicyDenied)
		}
		if w.Policy.MaxDailyUSD > 0 && estimatedUSD > 0 {
			var usdSpent, usdReserved uint64
			usdCluster := firstStr(strings.TrimSpace(w.RPC.Cluster), "mainnet-beta")
			_ = s.db.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, w.ID, usdCluster, w.DayUTC).Scan(&usdSpent, &usdReserved)
			usedUSD := float64(usdSpent+usdReserved) / 1_000_000.0
			if usedUSD+estimatedUSD > w.Policy.MaxDailyUSD {
				s.mu.Unlock()
				return WalletReview{}, fmt.Errorf("%w: DeFi action ($%.2f + $%.2f used today) exceeds max daily USD cap ($%.2f)", ErrPolicyDenied, estimatedUSD, usedUSD, w.Policy.MaxDailyUSD)
			}
		}

	default:
		if !isMiningOperation(op) {
			break
		}
		md, mErr := s.validateMiningPrepareLocked(ctx, w, op, req, solPriceUSD)
		if mErr != nil {
			s.mu.Unlock()
			return WalletReview{}, mErr
		}
		miningDetails = md
		destAddr = md.DestAddr
		symbol = md.Symbol
		amountRaw = md.AmountLamports
		amountHuman = md.HumanAmount
		estimatedUSD = md.EstimatedUSD
		estFeeLamports = md.EstFeeLamports
		programs = md.Programs
	}

	rpcCreds, err := s.unsealRPCLocked(ctx, w.ID)
	s.mu.Unlock()
	if err != nil {
		return WalletReview{}, err
	}

	// Enforce minimum SOL gas/rent reserve floor (unlocked so RPC call never holds custody mutex).
	if w.Policy.MinReserveLamports > 0 && (op == "solana.nativeTransfer" || (op == "jupiter.swap" && mintAddr == onchain.SOL) || (op == "jupiter.triggerV1" && mintAddr == onchain.SOL && amountRaw > 0) || (isSolanaDeFiOutgoingOp(op) && mintAddr == onchain.SOL) || op == MiningOpCommit || (op == MiningOpSession && amountRaw > 0)) {
		solDebit := amountRaw + estFeeLamports
		var curBal uint64
		if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
			curBal = 2_500_000_000
		} else {
			var balOut struct {
				Value uint64 `json:"value"`
			}
			if _, bErr := rpcJSONCall(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, "getBalance", []any{w.PublicKey}, &balOut); bErr == nil {
				curBal = balOut.Value
			}
		}
		if curBal > 0 && (solDebit > curBal || curBal-solDebit < w.Policy.MinReserveLamports) {
			return WalletReview{}, fmt.Errorf("%w: transaction would breach minimum SOL reserve floor (%s SOL)", ErrPolicyDenied, FormatLamportsToSOL(w.Policy.MinReserveLamports))
		}
	}

	_, feePayerPK, err := ValidateSolanaPublicAddress(w.PublicKey)
	if err != nil {
		return WalletReview{}, err
	}

	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	priorityFeeMicro := uint64(0)
	if !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) && op != "jupiter.swap" {
		var feeAccts []string
		if isMiningOperation(op) && miningDetails.ProgramID != "" && miningDetails.LedgerID != "" {
			if rtAddr, rErr := onchain.WENMiningRuntimePDA(miningDetails.ProgramID, miningDetails.LedgerID); rErr == nil && rtAddr != "" {
				feeAccts = append(feeAccts, rtAddr)
			}
		}
		var feeErr error
		priorityFeeMicro, feeErr = estimatePriorityFeeRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, feeAccts...)
		if feeErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
			if fbFee, fbErr := estimatePriorityFeeRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, feeAccts...); fbErr == nil {
				priorityFeeMicro = fbFee
			}
		}
	}

	var msgBytes []byte
	var bhBytes [32]byte
	var lastValidBlockHeight uint64
	switch op {
	case "solana.nativeTransfer":
		bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
		if bErr != nil {
			return WalletReview{}, bErr
		}
		bhBytes, lastValidBlockHeight = bh, lvh
		msgBytes, err = onchain.BuildSolanaTransferMessage(feePayerPK, destPK, bh, amountRaw, 50_000, priorityFeeMicro)
	case "solana.batchNativeTransfer":
		bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
		if bErr != nil {
			return WalletReview{}, bErr
		}
		bhBytes, lastValidBlockHeight = bh, lvh
		msgBytes, err = onchain.BuildBatchSolanaTransferMessage(feePayerPK, bh, batchTransferLegs, 0, priorityFeeMicro)
	case "solana.splTransferChecked":
		bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
		if bErr != nil {
			return WalletReview{}, bErr
		}
		bhBytes, lastValidBlockHeight = bh, lvh
		msgBytes, err = onchain.BuildSPLTransferMessageForProgram(feePayerPK, destPK, mintPK, bh, req.TokenProgram, amountRaw, decimals, req.CreateDestATA, 100_000, priorityFeeMicro)
	case "solana.closeTokenAccount":
		bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
		if bErr != nil {
			return WalletReview{}, bErr
		}
		bhBytes, lastValidBlockHeight = bh, lvh
		msgBytes, err = onchain.BuildCloseTokenAccountMessage(feePayerPK, destPK, mintPK, bh, req.TokenProgram, 40_000, priorityFeeMicro)
	case "solana.batchCloseTokenAccount":
		bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
		if bErr != nil {
			return WalletReview{}, bErr
		}
		bhBytes, lastValidBlockHeight = bh, lvh
		msgBytes, err = onchain.BuildBatchCloseTokenAccountMessage(feePayerPK, destPK, bh, batchCloseLegs, 0, priorityFeeMicro)
	case "solana.burnAndCloseTokenAccount":
		bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
		if bErr != nil {
			return WalletReview{}, bErr
		}
		bhBytes, lastValidBlockHeight = bh, lvh
		msgBytes, err = onchain.BuildBatchBurnAndCloseTokenAccountMessage(feePayerPK, destPK, bh, batchBurnLegs, 0, priorityFeeMicro)
	case "jupiter.triggerV1":
		if len(extALTKeys) > 0 && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
			alts := make([]onchain.AddressLookupTable, 0, len(extALTKeys))
			for _, k := range extALTKeys {
				alts = append(alts, onchain.AddressLookupTable{AccountKey: k})
			}
			altErr := verifyAddressLookupTablesRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, alts)
			if altErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				altErr = verifyAddressLookupTablesRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, alts)
			}
			if altErr != nil {
				return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, altErr)
			}
		}
		msgBytes = extMsgBytes
	case DeFiOpDeposit, DeFiOpWithdraw, DeFiOpClaim, DeFiOpStake, DeFiOpSupply:
		if strings.TrimSpace(req.RawUnsignedTxBase64) != "" {
			if len(extALTKeys) > 0 && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
				alts := make([]onchain.AddressLookupTable, 0, len(extALTKeys))
				for _, k := range extALTKeys {
					alts = append(alts, onchain.AddressLookupTable{AccountKey: k})
				}
				altErr := verifyAddressLookupTablesRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, alts)
				if altErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
					altErr = verifyAddressLookupTablesRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, alts)
				}
				if altErr != nil {
					return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, altErr)
				}
			}
			msgBytes = extMsgBytes
			if !extHasCoSigs && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
				bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
				if bErr != nil {
					return WalletReview{}, bErr
				}
				if updatedMsg, repErr := ReplaceSolanaMessageBlockhash(msgBytes, bh); repErr == nil {
					msgBytes = updatedMsg
					bhBytes, lastValidBlockHeight = bh, lvh
				}
			}
		} else {
			bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
			if bErr != nil {
				return WalletReview{}, bErr
			}
			bhBytes, lastValidBlockHeight = bh, lvh
			msgBytes, err = onchain.BuildSolanaDeFiRehearsalMessage(feePayerPK, bh, destAddr, op, firstStr(strings.TrimSpace(req.DeFiPoolID), destAddr), amountHuman, 80_000, priorityFeeMicro)
		}
	case "jupiter.swap":
		q := *req.JupiterQuote
		q.Owner = w.PublicKey
		if len(q.AddressLookupTables) > 0 && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
			altErr := verifyAddressLookupTablesRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, q.AddressLookupTables)
			if altErr != nil && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				altErr = verifyAddressLookupTablesRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, q.AddressLookupTables)
			}
			if altErr != nil {
				return WalletReview{}, fmt.Errorf("%w: %v", ErrPolicyDenied, altErr)
			}
		}
		// Always populate recent blockhash from the signer's pinned RPC instead of trusting caller input.
		bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
		if bErr != nil {
			return WalletReview{}, bErr
		}
		bhBytes, lastValidBlockHeight = bh, lvh
		q.Blockhash = Base58Encode(bh[:])
		msgBytes, err = onchain.Message(q)
	default:
		if isMiningOperation(op) {
			bh, lvh, bErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcCreds.PrimaryURL, rpcCreds.FallbackURL)
			if bErr != nil {
				return WalletReview{}, bErr
			}
			bhBytes, lastValidBlockHeight = bh, lvh
			msgBytes, err = buildMiningReviewMessage(feePayerPK, bh, priorityFeeMicro, op, miningDetails)
		}
	}
	if err != nil {
		return WalletReview{}, err
	}
	unsignedPkt := BuildPacketPreservingCoSigs(msgBytes, req.RawUnsignedTxBase64)
	simOK := true
	simErr := ""
	if !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
		simOK, simErr = simulateRPCMessage(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, unsignedPkt)
		if !simOK && strings.Contains(simErr, "RPC ") && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
			if fbOK, fbErr := simulateRPCMessage(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, unsignedPkt); fbOK || !strings.Contains(fbErr, "RPC ") {
				simOK, simErr = fbOK, fbErr
			}
		}
	}
	digestBytes := sha256.Sum256(msgBytes)
	revID, err := randomHexID("rev", 8)
	if err != nil {
		return WalletReview{}, err
	}
	nowSec := s.now().UTC().Unix()
	blockhashStr := ""
	if lastValidBlockHeight > 0 {
		blockhashStr = Base58Encode(bhBytes[:])
	}
	review := WalletReview{
		ID:                   revID,
		WalletID:             w.ID,
		Role:                 w.Role,
		Custody:              w.Custody,
		Operation:            op,
		Programs:             programs,
		Destination:          destAddr,
		Mint:                 mintAddr,
		OutputMint:           outputMintAddr,
		Symbol:               symbol,
		AmountRaw:            amountRaw,
		AmountHuman:          amountHuman,
		QuotedOutRaw:         quotedOutRaw,
		MinOutRaw:            minOutRaw,
		SlippageBps:          slippageBps,
		EstimatedUSD:         estimatedUSD,
		EstimatedFeeLamports: estFeeLamports,
		PolicyVersion:        w.Policy.Version,
		PolicyHash:           w.Policy.PolicyHash,
		ConnectionsHash:      ComputeConnectionsHash(w.Connections),
		TxDigest:             hex.EncodeToString(digestBytes[:]),
		UnsignedTxBase64:     base64.StdEncoding.EncodeToString(unsignedPkt),
		UnsignedMsgBase64:    base64.StdEncoding.EncodeToString(msgBytes),
		SimulationOK:         simOK,
		SimulationError:      simErr,
		SimPreview:           buildReviewSimPreview(op, symbol, mintAddr, outputMintAddr, amountHuman, quotedOutRaw, minOutRaw, decimals, req.OutputDecimals, estimatedUSD, estFeeLamports, programs, simOK, simErr, req.OutputFreezeAuthority, req.JupiterQuote),
		IsBotOrAuto:          req.IsBotOrAuto,
		PanicEvacuate:        panicToVaultOK,
		AllowBridgeDeposit:   usedBridgeDest,
		HasExternalRawTx:     strings.TrimSpace(req.RawUnsignedTxBase64) != "",
		HasCoSignerSigs:      extHasCoSigs,
		MevProtectMode:       strings.ToLower(strings.TrimSpace(req.MevProtectMode)),
		AgentID:              reqAgentID,
		SkillGrantID:         strings.TrimSpace(req.SkillGrantID),
		Venue:                reqVenue,
		MiningCluster:        miningDetails.Cluster,
		MiningRoundSlot:      miningDetails.RoundSlot,
		Blockhash:            blockhashStr,
		LastValidBlockHeight: lastValidBlockHeight,
		ExpiresAt:            nowSec + 90,
		Status:               ReviewStatusPrepared,
		CreatedAt:            nowSec,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return WalletReview{}, errors.New("custody store closed")
	}
	rawRev, _ := json.Marshal(review)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO reviews (id, wallet_id, status, payload_json, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		review.ID, review.WalletID, review.Status, string(rawRev), review.ExpiresAt, review.CreatedAt,
	); err != nil {
		return WalletReview{}, err
	}
	if err := s.appendAuditLocked(ctx, w.ID, "review_prepared", "system", fmt.Sprintf("Prepared %s %s %s -> %s (simOK=%t)", review.ID, review.AmountHuman, review.Symbol, review.Destination, review.SimulationOK), w.Policy.PolicyHash); err != nil {
		return WalletReview{}, err
	}
	return review, nil
}

// ExecuteNativeReview signs an immutable review inside the signer after atomically reserving
// daily cap in SQLite, then broadcasts once and records durable state.
func (s *Service) ExecuteNativeReview(ctx context.Context, walletID, reviewID, actor string) (LedgerEntry, error) {
	return s.executePreparedReview(ctx, walletID, reviewID, "", firstStr(actor, "owner"))
}

// SignOwnershipProof signs ONLY the strictly domain-separated Fased Cloud tier-claim message
// ("fased-ownership-v1\naction:claim_tier\n...") using the wallet's sealed Ed25519 key inside
// fased-signer. Arbitrary messages and Solana transaction wire formats are never accepted.
func (s *Service) SignOwnershipProof(ctx context.Context, walletID, tier, nonce, issuer string) (OwnershipProof, error) {
	cleanTier := strings.ToLower(strings.TrimSpace(tier))
	if cleanTier != "wensat_staker" && cleanTier != "pro" {
		return OwnershipProof{}, fmt.Errorf("%w: ownership proof tier must be wensat_staker or pro", ErrPolicyDenied)
	}
	cleanIssuer := strings.ToLower(strings.TrimSpace(issuer))
	if cleanIssuer == "" {
		cleanIssuer = "api.fased.ai"
	}
	if len(cleanIssuer) > 128 || strings.ContainsAny(cleanIssuer, " \t\r\n/\\") {
		return OwnershipProof{}, fmt.Errorf("%w: invalid ownership proof issuer", ErrPolicyDenied)
	}
	cleanNonce := strings.TrimSpace(nonce)
	if cleanNonce == "" {
		var rnd [16]byte
		if _, err := rand.Read(rnd[:]); err != nil {
			return OwnershipProof{}, err
		}
		cleanNonce = hex.EncodeToString(rnd[:])
	}
	if len(cleanNonce) < 12 || len(cleanNonce) > 64 {
		return OwnershipProof{}, fmt.Errorf("%w: ownership proof nonce must be 12..64 safe chars", ErrPolicyDenied)
	}
	for _, r := range cleanNonce {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return OwnershipProof{}, fmt.Errorf("%w: ownership proof nonce contains invalid characters", ErrPolicyDenied)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return OwnershipProof{}, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return OwnershipProof{}, err
	}
	if w.Custody != CustodyNativeSigner || w.Role == RoleWatch {
		return OwnershipProof{}, fmt.Errorf("%w: ownership proof requires a native signer wallet", ErrRoleDenied)
	}
	if w.Policy.Frozen {
		return OwnershipProof{}, fmt.Errorf("%w: wallet is frozen", ErrPolicyDenied)
	}
	if gFrozen, gReason := s.isGlobalFrozenLocked(ctx); gFrozen {
		return OwnershipProof{}, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(gReason, "owner freeze"))
	}

	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		return OwnershipProof{}, err
	}
	seed, oErr := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
	if oErr != nil {
		return OwnershipProof{}, oErr
	}
	nowUnix := s.now().UTC().Unix()
	canonical := fmt.Sprintf(
		"fased-ownership-v1\naction:claim_tier\ntier:%s\nwallet:%s\nnonce:%s\nissuedAt:%d\nissuer:%s",
		cleanTier,
		w.PublicKey,
		cleanNonce,
		nowUnix,
		cleanIssuer,
	)
	priv := ed25519.NewKeyFromSeed(seed)
	clear(seed)
	sig := ed25519.Sign(priv, []byte(canonical))
	clear(priv)

	_ = s.appendAuditLocked(ctx, w.ID, "wallet.ownership_proof", "owner", fmt.Sprintf("Signed domain-separated ownership proof for %s (%s)", cleanTier, cleanIssuer), w.Policy.PolicyHash)
	return OwnershipProof{
		WalletID:     w.ID,
		WalletPubkey: w.PublicKey,
		Tier:         cleanTier,
		Nonce:        cleanNonce,
		IssuedAt:     nowUnix,
		Issuer:       cleanIssuer,
		Message:      canonical,
		SignatureHex: hex.EncodeToString(sig),
	}, nil
}

// SubmitHardwareSignedReview verifies a hardware/Wallet-Standard signed transaction matches
// the prepared message byte-for-byte, reserves daily allowance atomically, and broadcasts once.
func (s *Service) SubmitHardwareSignedReview(ctx context.Context, walletID, reviewID, signedTxBase64, actor string) (LedgerEntry, error) {
	if strings.TrimSpace(signedTxBase64) == "" {
		return LedgerEntry{}, errors.New("signedTxBase64 required")
	}
	return s.executePreparedReview(ctx, walletID, reviewID, signedTxBase64, firstStr(actor, "hardware-device"))
}

func (s *Service) executePreparedReview(ctx context.Context, walletID, reviewID, hardwareSignedB64, actor string) (LedgerEntry, error) {
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return LedgerEntry{}, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if w.Policy.Frozen {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: wallet is frozen", ErrPolicyDenied)
	}
	if s.hasUnresolvedBroadcastLocked(ctx, w.ID) {
		s.mu.Unlock()
		return LedgerEntry{}, ErrAmbiguousState
	}

	var revRaw string
	if err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, strings.TrimSpace(reviewID), w.ID).Scan(&revRaw); errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return LedgerEntry{}, ErrReviewNotFound
	} else if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	var review WalletReview
	if err := json.Unmarshal([]byte(revRaw), &review); err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	panicToVaultOK := false
	if review.PanicEvacuate && !review.IsBotOrAuto && w.Role != RoleVault && (review.Operation == "solana.nativeTransfer" || review.Operation == "solana.splTransferChecked") {
		if _, isVault := s.isOwnedWalletAddressLocked(ctx, review.Destination); isVault {
			panicToVaultOK = true
		}
	}
	if gFrozen, gReason := s.isGlobalFrozenLocked(ctx); gFrozen && !panicToVaultOK {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: global emergency freeze active: %s", ErrPolicyDenied, firstStr(gReason, "owner freeze"))
	}
	if (review.Operation == MiningOpUnstake || review.Operation == MiningOpFcodDeposit || review.Operation == MiningOpFcodRedeem) && strings.TrimSpace(actor) != "owner" {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: %s requires manual owner authorization", ErrRoleDenied, review.Operation)
	}
	if review.Status != ReviewStatusPrepared {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("review %s is %s, not prepared", review.ID, review.Status)
	}
	nowSec := s.now().UTC().Unix()
	if w.Policy.ExpiresAt > 0 && nowSec > w.Policy.ExpiresAt {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: wallet policy expired", ErrPolicyDenied)
	}
	if review.ExpiresAt <= nowSec {
		s.mu.Unlock()
		return LedgerEntry{}, errors.New("review expired; prepare a new transaction")
	}
	if review.PolicyHash != w.Policy.PolicyHash {
		s.mu.Unlock()
		return LedgerEntry{}, ErrPolicyConflict
	}
	if review.ConnectionsHash != "" && review.ConnectionsHash != ComputeConnectionsHash(w.Connections) {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: wallet connections or skill grants changed after review preparation", ErrPolicyConflict)
	}
	if !review.SimulationOK {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: simulation failed: %s", ErrPolicyDenied, firstStr(review.SimulationError, "unknown error"))
	}
	if s.mainnetCustodyBlocked(w, review.Operation) {
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: mainnet non-WEN custody signing is locked inside fased-signer (start with --allow-mainnet-custody to unlock)", ErrPolicyDenied)
	}
	if isMiningOperation(review.Operation) && review.MiningCluster == "mainnet-beta" {
		mPol := NormalizeMiningPolicy(w.Policy.Mining)
		vm, vmErr := s.getVerifiedMiningManifestLocked(ctx)
		if vmErr != nil || vm == nil || !vm.Compatible || mPol == nil || !mPol.AllowMainnet {
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: Mainnet WEN mining execution requires verified compatible manifest and AllowMainnet policy", ErrPolicyDenied)
		}
		cl, ok := vm.Payload.Clusters["mainnet-beta"]
		if !ok || cl.Status != "active" || mPol.ProgramID != cl.ProgramID || mPol.LedgerID != cl.LedgerID {
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: Mainnet WEN mining execution rejected by manifest gate", ErrPolicyDenied)
		}
		rpcCredsCheck, rErr := s.unsealRPCLocked(ctx, w.ID)
		if rErr != nil {
			s.mu.Unlock()
			return LedgerEntry{}, rErr
		}
		cachePrefix := fmt.Sprintf("mainnet-beta:%s:", mPol.ProgramID)
		cachedFresh := false
		nowSec := s.now().UTC().Unix()
		s.bpfVerifiedMu.Lock()
		for k, ts := range s.bpfVerified {
			if strings.HasPrefix(k, cachePrefix) && strings.HasSuffix(k, ":"+strings.ToLower(cl.ExpectedELFSHA256)) && nowSec-ts < 300 {
				cachedFresh = true
				break
			}
		}
		s.bpfVerifiedMu.Unlock()
		if !cachedFresh {
			s.mu.Unlock()
			if bErr := s.verifyMiningProgramOnChain(ctx, rpcCredsCheck.PrimaryURL, mPol, cl); bErr != nil {
				return LedgerEntry{}, fmt.Errorf("%w: live Mainnet BPF verification failed: %v", ErrPolicyDenied, bErr)
			}
			s.mu.Lock()
			if s.closed || s.db == nil {
				s.mu.Unlock()
				return LedgerEntry{}, errors.New("custody store closed")
			}
		}
	}

	msgBytes, err := base64.StdEncoding.DecodeString(review.UnsignedMsgBase64)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, errors.New("corrupt prepared message bytes")
	}
	// Interactive owner step-up reviews (password/passkey) can sit pending for 20-80s while
	// the user reviews details. Refresh ONLY the 32-byte recentBlockhash right before native
	// signing when the prepared review is >=10s old so Solana never rejects with BlockhashNotFound.
	// Never mutate blockhash on multi-signer co-signed packets (e.g., ephemeral NFT mint co-signers)
	// or Jupiter Trigger V1 API packets.
	canRefreshBlockhash := !review.HasExternalRawTx || (review.Operation != "jupiter.triggerV1" && !review.HasCoSignerSigs)
	if canRefreshBlockhash {
		if nSigs, sErr := messageRequiredSignatures(msgBytes); sErr != nil || nSigs != 1 {
			canRefreshBlockhash = false
		}
	}
	if hardwareSignedB64 == "" && w.Custody == CustodyNativeSigner && canRefreshBlockhash && !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) && nowSec-review.CreatedAt >= 10 {
		rpcRefresh, rErr := s.unsealRPCLocked(ctx, w.ID)
		if rErr == nil && strings.TrimSpace(rpcRefresh.PrimaryURL) != "" {
			s.mu.Unlock()
			freshBH, freshLVH, bhErr := s.fetchBlockhashOrFixture(ctx, w.ID, rpcRefresh.PrimaryURL, rpcRefresh.FallbackURL)
			s.mu.Lock()
			if s.closed || s.db == nil {
				s.mu.Unlock()
				return LedgerEntry{}, errors.New("custody store closed")
			}
			// Re-verify review & wallet invariants after reacquiring mutex.
			var curRevRaw string
			if qErr := s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, review.ID, w.ID).Scan(&curRevRaw); qErr != nil {
				s.mu.Unlock()
				return LedgerEntry{}, ErrReviewNotFound
			}
			var curRev WalletReview
			if uErr := json.Unmarshal([]byte(curRevRaw), &curRev); uErr != nil || curRev.Status != ReviewStatusPrepared {
				s.mu.Unlock()
				return LedgerEntry{}, fmt.Errorf("review %s is %s, not prepared", review.ID, curRev.Status)
			}
			curW, wErr := s.getWalletLocked(ctx, w.ID)
			if wErr != nil || curW.Policy.Frozen || curW.Policy.PolicyHash != review.PolicyHash || ComputeConnectionsHash(curW.Connections) != review.ConnectionsHash {
				s.mu.Unlock()
				return LedgerEntry{}, fmt.Errorf("%w: wallet state changed during blockhash refresh", ErrPolicyConflict)
			}
			if bhErr == nil {
				if updatedMsg, repErr := ReplaceSolanaMessageBlockhash(msgBytes, freshBH); repErr == nil {
					msgBytes = updatedMsg
					review.UnsignedMsgBase64 = base64.StdEncoding.EncodeToString(updatedMsg)
					if freshLVH > 0 {
						review.Blockhash = Base58Encode(freshBH[:])
						review.LastValidBlockHeight = freshLVH
					}
				}
			}
		}
	}
	_, pubPK, err := ValidateSolanaPublicAddress(w.PublicKey)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}

	var signedRawTx []byte
	var sigStr string
	if hardwareSignedB64 != "" {
		if w.Custody != CustodyHardware {
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: wallet is not hardware-backed", ErrRoleDenied)
		}
		sigStr, signedRawTx, err = VerifyHardwareSignedTransaction(msgBytes, pubPK, hardwareSignedB64)
		if err != nil {
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
	} else {
		if w.Custody != CustodyNativeSigner {
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: wallet requires hardware signature submission", ErrRoleDenied)
		}
		var kn, kc []byte
		if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
		seed, oErr := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
		if oErr != nil {
			s.mu.Unlock()
			return LedgerEntry{}, oErr
		}
		priv := ed25519.NewKeyFromSeed(seed)
		clear(seed)
		origUnsignedPkt, _ := base64.StdEncoding.DecodeString(review.UnsignedTxBase64)
		signedRawTx, sigStr = SignPreparedPacket(origUnsignedPkt, msgBytes, priv)
		clear(priv)
	}

	rpcCreds, err := s.unsealRPCLocked(ctx, w.ID)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}

	// Atomically reserve daily cap and mark review executed BEFORE broadcast, deriving day
	// from nowSec (matching entry.CreatedAt) to prevent UTC midnight rollover cap leaks.
	day := time.Unix(nowSec, 0).UTC().Format("2006-01-02")
	ledID, err := randomHexID("led", 8)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	entryCluster := firstStr(w.RPC.Cluster, "mainnet-beta")
	entry := LedgerEntry{
		ID:                   ledID,
		ReviewID:             review.ID,
		WalletID:             w.ID,
		Operation:            review.Operation,
		Destination:          review.Destination,
		Asset:                review.Symbol,
		Mint:                 review.Mint,
		OutputMint:           review.OutputMint,
		AmountRaw:            review.AmountRaw,
		AmountHuman:          review.AmountHuman,
		QuotedOutRaw:         review.QuotedOutRaw,
		FeeLamports:          review.EstimatedFeeLamports,
		EstimatedUSD:         review.EstimatedUSD,
		State:                LedgerReserved,
		TxSignature:          sigStr,
		Blockhash:            review.Blockhash,
		LastValidBlockHeight: review.LastValidBlockHeight,
		Cluster:              entryCluster,
		PolicyHash:           review.PolicyHash,
		CreatedAt:            nowSec,
		UpdatedAt:            nowSec,
	}

	internalOwnSPL := false
	if review.Operation == "solana.splTransferChecked" && review.EstimatedUSD <= 0 {
		internalOwnSPL, _ = s.isOwnedWalletAddressLocked(ctx, review.Destination)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO daily_usage(wallet_id, cluster, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, 0, 0)`, w.ID, entryCluster, day); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	var spent, reserved uint64
	if err := tx.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_usage WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, w.ID, entryCluster, day).Scan(&spent, &reserved); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	debitRaw, dErr := reviewSOLDebit(review)
	if dErr != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: %v", ErrPolicyDenied, dErr)
	}
	if review.Operation != "solana.closeTokenAccount" && review.Operation != "solana.batchCloseTokenAccount" && review.Operation != "solana.burnAndCloseTokenAccount" && !panicToVaultOK && (spent > math.MaxUint64-reserved || spent+reserved > math.MaxUint64-debitRaw || w.Policy.SOLCap.MaxDailyRaw == 0 || spent+reserved+debitRaw > w.Policy.SOLCap.MaxDailyRaw) {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, fmt.Errorf("%w: daily cap exhausted during atomic reservation", ErrPolicyDenied)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = reserved_raw + ? WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, debitRaw, w.ID, entryCluster, day); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if review.Operation == MiningOpCommit && review.AmountRaw > 0 {
		mPol := NormalizeMiningPolicy(w.Policy.Mining)
		if mPol == nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: missing mining policy on execution", ErrPolicyDenied)
		}
		if rErr := s.reserveMiningRoundTxLocked(ctx, tx, w.ID, firstStr(review.MiningCluster, mPol.Cluster), review.MiningRoundSlot, review.AmountRaw, mPol.MaxSOLPerRoundLamport); rErr != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, rErr
		}
	}
	if review.Operation == MiningOpFallbackSettle {
		gasFee := review.EstimatedFeeLamports
		if gasFee == 0 {
			gasFee = 10_000
		}
		if fErr := s.reserveFallbackGasTxLocked(ctx, tx, w.ID, day, gasFee); fErr != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, fErr
		}
	}
	splMint, splDebitRaw := reviewSPLDebit(review)
	if splMint != "" && splDebitRaw > 0 {
		tc, ok := findTokenCap(w.Policy.TokenCaps, splMint)
		openSwapOK := (review.Operation == "jupiter.swap" || review.Operation == "jupiter.triggerV1" || isSolanaDeFiOutgoingOp(review.Operation) || (!review.IsBotOrAuto && review.Operation == "solana.splTransferChecked")) && (panicToVaultOK || w.Policy.AllowAnySwapToken || w.Policy.MaxDailyUSD > 0)
		sweepTokenOK := false
		if review.Operation == "solana.splTransferChecked" && w.Policy.Sweep != nil && w.Policy.Sweep.Enabled && w.Policy.Sweep.SweepTokens && strings.TrimSpace(w.Policy.Sweep.Destination) != "" {
			if sd, _, _, sErr := s.resolveDestinationAddressLocked(ctx, w.Policy.Sweep.Destination); sErr == nil && sd == review.Destination {
				if len(w.Policy.Sweep.SweepTokenMints) == 0 || slices.Contains(w.Policy.Sweep.SweepTokenMints, splMint) {
					sweepTokenOK = true
				}
			}
		}
		if (!ok || tc.MaxDailyRaw == 0) && !openSwapOK && !sweepTokenOK {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: SPL mint %s cap removed before execution", ErrPolicyDenied, splMint)
		}
		splAssetKey := "spl:" + splMint
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO daily_asset_usage(wallet_id, cluster, asset_key, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, 0, 0)`, w.ID, entryCluster, splAssetKey, day); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
		var splSpent, splReserved uint64
		if err := tx.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, w.ID, entryCluster, splAssetKey, day).Scan(&splSpent, &splReserved); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
		if ok && tc.MaxDailyRaw > 0 && !sweepTokenOK && !panicToVaultOK {
			if splSpent > math.MaxUint64-splReserved || splSpent+splReserved > math.MaxUint64-splDebitRaw || splSpent+splReserved+splDebitRaw > tc.MaxDailyRaw {
				_ = tx.Rollback()
				s.mu.Unlock()
				return LedgerEntry{}, fmt.Errorf("%w: daily SPL token cap exhausted during atomic reservation", ErrPolicyDenied)
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = reserved_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splDebitRaw, w.ID, entryCluster, splAssetKey, day); err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, err
		}
	}
	var usdReservedMicro uint64
	hasUSDCap := w.Policy.MaxDailyUSD > 0 || w.Policy.MaxWeeklyUSD > 0 || w.Policy.DailyLossCapUSD > 0
	if !panicToVaultOK && hasUSDCap {
		if review.EstimatedUSD <= 0 && !internalOwnSPL && isOutgoingValueOp(review.Operation) && review.AmountRaw > 0 {
			_ = tx.Rollback()
			s.mu.Unlock()
			return LedgerEntry{}, fmt.Errorf("%w: outgoing %s requires non-zero USD valuation when USD caps are configured", ErrPolicyDenied, review.Operation)
		}
		if review.EstimatedUSD > 0 {
			usdMicro := uint64(math.Round(review.EstimatedUSD * 1_000_000))
			if usdMicro > 0 {
				const usdKey = "usd:daily"
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO daily_asset_usage(wallet_id, cluster, asset_key, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, 0, 0)`, w.ID, entryCluster, usdKey, day); err != nil {
					_ = tx.Rollback()
					s.mu.Unlock()
					return LedgerEntry{}, err
				}
				var usdSpent, usdReserved uint64
				if err := tx.QueryRowContext(ctx, `SELECT spent_raw, reserved_raw FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, w.ID, entryCluster, usdKey, day).Scan(&usdSpent, &usdReserved); err != nil {
					_ = tx.Rollback()
					s.mu.Unlock()
					return LedgerEntry{}, err
				}
				if usdSpent > math.MaxUint64-usdReserved || usdSpent+usdReserved > math.MaxUint64-usdMicro {
					_ = tx.Rollback()
					s.mu.Unlock()
					return LedgerEntry{}, fmt.Errorf("%w: daily USD reservation overflow", ErrPolicyDenied)
				}
				nextDailyUSD := usdSpent + usdReserved + usdMicro
				if w.Policy.MaxDailyUSD > 0 {
					capMicro := uint64(math.Round(w.Policy.MaxDailyUSD * 1_000_000))
					if capMicro > 0 && nextDailyUSD > capMicro {
						_ = tx.Rollback()
						s.mu.Unlock()
						return LedgerEntry{}, fmt.Errorf("%w: daily USD cap ($%.2f) exhausted during atomic reservation", ErrPolicyDenied, w.Policy.MaxDailyUSD)
					}
				}
				if w.Policy.DailyLossCapUSD > 0 {
					lossCapMicro := uint64(math.Round(w.Policy.DailyLossCapUSD * 1_000_000))
					if lossCapMicro > 0 && nextDailyUSD > lossCapMicro {
						_ = tx.Rollback()
						s.mu.Unlock()
						return LedgerEntry{}, fmt.Errorf("%w: daily loss cap ($%.2f) exhausted during atomic reservation", ErrPolicyDenied, w.Policy.DailyLossCapUSD)
					}
				}
				if w.Policy.MaxWeeklyUSD > 0 {
					weekCapMicro := uint64(math.Round(w.Policy.MaxWeeklyUSD * 1_000_000))
					weekStartDay := time.Unix(nowSec, 0).UTC().AddDate(0, 0, -6).Format("2006-01-02")
					var weekTotal uint64
					if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(spent_raw + reserved_raw), 0) FROM daily_asset_usage WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc >= ?`, w.ID, entryCluster, usdKey, weekStartDay).Scan(&weekTotal); err != nil {
						_ = tx.Rollback()
						s.mu.Unlock()
						return LedgerEntry{}, err
					}
					if weekTotal > math.MaxUint64-usdMicro || (weekCapMicro > 0 && weekTotal+usdMicro > weekCapMicro) {
						_ = tx.Rollback()
						s.mu.Unlock()
						return LedgerEntry{}, fmt.Errorf("%w: rolling 7-day USD cap ($%.2f) exhausted during atomic reservation", ErrPolicyDenied, w.Policy.MaxWeeklyUSD)
					}
				}
				if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = reserved_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, usdMicro, w.ID, entryCluster, usdKey, day); err != nil {
					_ = tx.Rollback()
					s.mu.Unlock()
					return LedgerEntry{}, err
				}
				usdReservedMicro = usdMicro
			}
		}
	}
	review.Status = ReviewStatusExecuted
	revBytes, _ := json.Marshal(review)
	if _, err := tx.ExecContext(ctx, `UPDATE reviews SET status = ?, payload_json = ? WHERE id = ?`, review.Status, string(revBytes), review.ID); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	ledBytes, _ := json.Marshal(entry)
	if _, err := tx.ExecContext(ctx, `INSERT INTO ledger (id, review_id, wallet_id, cluster, state, payload_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ID, entry.ReviewID, entry.WalletID, entryCluster, entry.State, string(ledBytes), entry.CreatedAt, entry.UpdatedAt,
	); err != nil {
		_ = tx.Rollback()
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	s.mu.Unlock()

	// Network broadcast runs outside DB mutex.
	nextState := LedgerBroadcast
	var sendErr error
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		nextState = LedgerConfirmed
	} else {
		var rbCfg onchain.RebroadcastConfig
		if s.cfg.BroadcastRebroadcast != nil {
			rbCfg = *s.cfg.BroadcastRebroadcast
		}
		rpcSig, stateHint, bErr := sendSignedRPCTxWithRebroadcast(
			ctx, s.cfg.RPCTransport,
			rpcCreds.PrimaryURL, rpcCreds.FallbackURL,
			entryCluster, review.MevProtectMode,
			sigStr, review.Blockhash, review.LastValidBlockHeight,
			signedRawTx, rbCfg,
		)
		if bErr != nil {
			sendErr = bErr
			if stateHint == LedgerFailed {
				nextState = LedgerFailed
			} else {
				nextState = LedgerUnknown
			}
		} else {
			if stateHint == LedgerConfirmed {
				nextState = LedgerConfirmed
			}
			if rpcSig != "" {
				sigStr = rpcSig
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return entry, errors.New("custody store closed")
	}
	entry.State = nextState
	entry.TxSignature = sigStr
	entry.UpdatedAt = s.now().UTC().Unix()
	if sendErr != nil {
		entry.Error = sendErr.Error()
	}
	postTx, pErr := s.db.BeginTx(ctx, nil)
	if pErr != nil {
		return entry, pErr
	}
	defer func() { _ = postTx.Rollback() }()
	switch nextState {
	case LedgerConfirmed:
		if _, err := postTx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, debitRaw, debitRaw, w.ID, entryCluster, day); err != nil {
			return entry, err
		}
		if splMint != "" && splDebitRaw > 0 {
			if _, err := postTx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splDebitRaw, splDebitRaw, w.ID, entryCluster, "spl:"+splMint, day); err != nil {
				return entry, err
			}
		}
		if usdReservedMicro > 0 {
			if _, err := postTx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, usdReservedMicro, usdReservedMicro, w.ID, entryCluster, day); err != nil {
				return entry, err
			}
		}
	case LedgerFailed:
		if _, err := postTx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, debitRaw, w.ID, entryCluster, day); err != nil {
			return entry, err
		}
		if splMint != "" && splDebitRaw > 0 {
			if _, err := postTx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splDebitRaw, w.ID, entryCluster, "spl:"+splMint, day); err != nil {
				return entry, err
			}
		}
		if usdReservedMicro > 0 {
			if _, err := postTx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, usdReservedMicro, w.ID, entryCluster, day); err != nil {
				return entry, err
			}
		}
	}
	if review.Operation == MiningOpCommit && review.AmountRaw > 0 && (nextState == LedgerConfirmed || nextState == LedgerFailed) {
		cluster := firstStr(review.MiningCluster, "devnet")
		if err := s.settleMiningRoundTxLocked(ctx, postTx, w.ID, cluster, review.MiningRoundSlot, review.AmountRaw, nextState == LedgerConfirmed); err != nil {
			return entry, err
		}
	}
	if review.Operation == MiningOpFallbackSettle && (nextState == LedgerConfirmed || nextState == LedgerFailed) {
		gasFee := review.EstimatedFeeLamports
		if gasFee == 0 {
			gasFee = 10_000
		}
		if err := s.settleFallbackGasTxLocked(ctx, postTx, w.ID, day, gasFee, nextState == LedgerConfirmed); err != nil {
			return entry, err
		}
	}
	updatedBytes, _ := json.Marshal(entry)
	if _, err := postTx.ExecContext(ctx, `UPDATE ledger SET state = ?, payload_json = ?, updated_at = ? WHERE id = ?`, entry.State, string(updatedBytes), entry.UpdatedAt, entry.ID); err != nil {
		return entry, err
	}
	auditSummary := fmt.Sprintf("%s %s %s -> %s sig=%s", review.ID, review.AmountHuman, review.Symbol, review.Destination, entry.TxSignature)
	if sendErr != nil {
		errTxt := scrubRPCSecrets(sendErr.Error())
		if len(errTxt) > 220 {
			errTxt = errTxt[:220] + "…"
		}
		auditSummary += " err=" + errTxt
	}
	if err := s.appendAuditExecLocked(ctx, postTx, w.ID, "tx_"+nextState, actor, auditSummary, review.PolicyHash); err != nil {
		return entry, err
	}
	if err := postTx.Commit(); err != nil {
		return entry, err
	}
	if s.rpcRT != nil {
		s.rpcRT.invalidateWallet(w.ID)
	}
	return entry, sendErr
}

// ReconcileWalletPending batches all pending (broadcast/unknown) ledger entries for walletID
// into ONE getSignatureStatuses RPC call (up to 256 signatures for 1 Helius credit) and only
// falls back to single-entry archival/witness reconciliation for entries that changed or aged >60s.
func (s *Service) ReconcileWalletPending(ctx context.Context, walletID string) ([]LedgerEntry, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload_json FROM ledger WHERE wallet_id = ? AND state IN (?, ?) ORDER BY created_at DESC LIMIT 64`, w.ID, LedgerBroadcast, LedgerUnknown)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	var pending []LedgerEntry
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var e LedgerEntry
			if json.Unmarshal([]byte(raw), &e) == nil && strings.TrimSpace(e.TxSignature) != "" {
				pending = append(pending, e)
			}
		}
	}
	_ = rows.Close()
	if len(pending) == 0 {
		s.mu.Unlock()
		return nil, nil
	}
	rpcCreds, err := s.unsealRPCLocked(ctx, w.ID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if s.cfg.FixtureMode && s.cfg.RPCTransport == nil {
		out := make([]LedgerEntry, 0, len(pending))
		for _, p := range pending {
			if rec, rErr := s.ReconcileLedgerEntry(ctx, w.ID, p.ID); rErr == nil {
				out = append(out, rec)
			}
		}
		return out, nil
	}
	sigs := make([]string, len(pending))
	for i, p := range pending {
		sigs[i] = p.TxSignature
	}
	batchRes, bErr := checkSignatureStatusesBatchRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, sigs, false)
	if bErr != nil && !isRateLimitError(bErr) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
		if fbRes, fbErr := checkSignatureStatusesBatchRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, sigs, false); fbErr == nil {
			batchRes, bErr = fbRes, nil
		}
	}
	if bErr != nil {
		return nil, bErr
	}
	nowUnix := s.now().UTC().Unix()
	updated := make([]LedgerEntry, 0, len(pending))
	for i, p := range pending {
		st := batchRes[i]
		// If confirmed directly in the 1-credit batch check, commit immediately without re-querying RPC.
		if st.State == LedgerConfirmed {
			if rec, cErr := s.finalizeLedgerEntryState(ctx, w, p, LedgerConfirmed, ""); cErr == nil {
				updated = append(updated, rec)
			}
			continue
		}
		// Only perform single-entry archival/expiry/witness checks on explicit failure or entries older than 45s.
		if st.State == LedgerFailed || (st.State == LedgerUnknown && nowUnix-p.CreatedAt >= 45) {
			if rec, rErr := s.reconcileLedgerEntryWithHint(ctx, w, p, rpcCreds, &st); rErr == nil {
				updated = append(updated, rec)
			}
		}
	}
	if len(updated) > 0 && s.rpcRT != nil {
		s.rpcRT.invalidateWallet(w.ID)
	}
	return updated, nil
}

// ReconcileLedgerEntry checks getSignatureStatuses on the signer execution RPC and transitions
// broadcast/unknown entries cleanly without rebroadcasting.
func (s *Service) ReconcileLedgerEntry(ctx context.Context, walletID, entryID string) (LedgerEntry, error) {
	ctx, _ = withRPCRuntime(ctx, s.rpcRT)
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT payload_json FROM ledger WHERE id = ? AND wallet_id = ?`, strings.TrimSpace(entryID), w.ID).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		s.mu.Unlock()
		return LedgerEntry{}, ErrLedgerNotFound
	} else if err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	var entry LedgerEntry
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		s.mu.Unlock()
		return LedgerEntry{}, err
	}
	if entry.State == LedgerConfirmed || entry.State == LedgerFailed {
		s.mu.Unlock()
		return entry, nil
	}
	if entry.Blockhash == "" || entry.LastValidBlockHeight == 0 {
		var revRaw string
		if s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, entry.ReviewID, w.ID).Scan(&revRaw) == nil {
			var rev WalletReview
			if json.Unmarshal([]byte(revRaw), &rev) == nil {
				if entry.Blockhash == "" {
					entry.Blockhash = rev.Blockhash
				}
				if entry.LastValidBlockHeight == 0 {
					entry.LastValidBlockHeight = rev.LastValidBlockHeight
				}
			}
		}
	}
	rpcCreds, err := s.unsealRPCLocked(ctx, w.ID)
	s.mu.Unlock()
	if err != nil {
		return LedgerEntry{}, err
	}
	return s.reconcileLedgerEntryWithHint(ctx, w, entry, rpcCreds, nil)
}

func (s *Service) reconcileLedgerEntryWithHint(ctx context.Context, w WalletPublic, entry LedgerEntry, rpcCreds sealedRPCPayload, hint *sigStatusResult) (LedgerEntry, error) {
	nextState := LedgerConfirmed
	statusErr := ""
	var checkErr error
	if !(s.cfg.FixtureMode && s.cfg.RPCTransport == nil) {
		if hint != nil {
			nextState, statusErr = hint.State, hint.Err
		} else {
			// Use 1-credit fast check first; only pay 10-credit archival searchTransactionHistory on entries >= 60s old.
			nextState, statusErr, checkErr = checkSignatureStatusWithHistoryRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, entry.TxSignature, false)
			if checkErr != nil && !isRateLimitError(checkErr) && rpcCreds.FallbackURL != "" {
				if fbState, fbStatusErr, fbErr := checkSignatureStatusWithHistoryRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, entry.TxSignature, false); fbErr == nil {
					nextState, statusErr, checkErr = fbState, fbStatusErr, nil
				}
			}
			if checkErr != nil {
				return entry, checkErr
			}
		}
		if nextState == LedgerUnknown && s.now().UTC().Unix()-entry.CreatedAt >= 60 {
			archState, archErrStr, archErr := checkSignatureStatusWithHistoryRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, entry.TxSignature, true)
			if archErr == nil {
				nextState, statusErr = archState, archErrStr
			}
		}
		expiredDropped := false
		if nextState == LedgerUnknown && entry.LastValidBlockHeight > 0 && entry.Blockhash != "" {
			exp, expErr := checkBlockhashExpiredRPC(ctx, s.cfg.RPCTransport, rpcCreds.PrimaryURL, entry.Blockhash, entry.LastValidBlockHeight)
			if expErr != nil && !isRateLimitError(expErr) && strings.TrimSpace(rpcCreds.FallbackURL) != "" {
				exp, expErr = checkBlockhashExpiredRPC(ctx, s.cfg.RPCTransport, rpcCreds.FallbackURL, entry.Blockhash, entry.LastValidBlockHeight)
			}
			if expErr == nil && exp {
				nextState = LedgerFailed
				statusErr = "transaction blockhash expired without landing on chain"
				expiredDropped = true
			}
		}
		if nextState == LedgerFailed {
			entryCluster := firstStr(firstStr(entry.Cluster, w.RPC.Cluster), "mainnet-beta")
			witnessURL := strings.TrimSpace(rpcCreds.FallbackURL)
			if witnessURL == "" {
				if pubWitness := WitnessOriginForCluster(entryCluster); pubWitness != "" && pubWitness != w.RPC.Host {
					witnessURL = pubWitness
				}
			}
			if witnessURL == "" {
				return entry, errors.New("no independent witness RPC configured to corroborate failure; keeping cap reservation")
			}
			wState, wStatusErr, wErr := checkSignatureStatusWithHistoryRPC(ctx, s.cfg.RPCTransport, witnessURL, entry.TxSignature, true)
			if wErr != nil {
				return entry, errors.New("independent witness RPC unreachable to corroborate failure; keeping cap reservation")
			}
			if wState == LedgerConfirmed {
				// Witness confirms the tx actually landed on-chain; treat as confirmed & spent!
				nextState = LedgerConfirmed
				statusErr = wStatusErr
			} else if expiredDropped && wState == LedgerUnknown {
				wExp, wExpErr := checkBlockhashExpiredRPC(ctx, s.cfg.RPCTransport, witnessURL, entry.Blockhash, entry.LastValidBlockHeight)
				if wExpErr != nil || !wExp {
					return entry, errors.New("independent witness RPC did not corroborate blockhash expiry; keeping reservation")
				}
			} else if wState != LedgerFailed {
				return entry, errors.New("independent witness RPC did not corroborate transaction failure; keeping reservation")
			}
		}
	}
	return s.finalizeLedgerEntryState(ctx, w, entry, nextState, statusErr)
}

func (s *Service) finalizeLedgerEntryState(ctx context.Context, w WalletPublic, entry LedgerEntry, nextState, statusErr string) (LedgerEntry, error) {

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return entry, errors.New("custody store closed")
	}
	reservedAmount := uint64(5_000)
	var splMint string
	var splReservedAmount uint64
	var usdReservedMicro uint64
	var revPayloadRaw string
	if s.db.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id = ? AND wallet_id = ?`, entry.ReviewID, w.ID).Scan(&revPayloadRaw) == nil {
		var rev WalletReview
		if json.Unmarshal([]byte(revPayloadRaw), &rev) == nil {
			if amt, err := reviewSOLDebit(rev); err == nil {
				reservedAmount = amt
			}
			splMint, splReservedAmount = reviewSPLDebit(rev)
			if rev.EstimatedUSD > 0 {
				usdReservedMicro = uint64(math.Round(rev.EstimatedUSD * 1_000_000))
			}
		}
	} else if entry.Operation == "solana.nativeTransfer" && entry.AmountRaw <= math.MaxUint64-5_000 {
		reservedAmount = entry.AmountRaw + 5_000
	}
	day := time.Unix(entry.CreatedAt, 0).UTC().Format("2006-01-02")
	tx, txErr := s.db.BeginTx(ctx, nil)
	if txErr != nil {
		return entry, txErr
	}
	defer func() { _ = tx.Rollback() }()
	entry.State = nextState
	entry.Error = statusErr
	entry.UpdatedAt = s.now().UTC().Unix()
	b, _ := json.Marshal(entry)
	updRes, err := tx.ExecContext(ctx, `UPDATE ledger SET state = ?, payload_json = ?, updated_at = ? WHERE id = ? AND state NOT IN (?, ?)`, entry.State, string(b), entry.UpdatedAt, entry.ID, LedgerConfirmed, LedgerFailed)
	if err != nil {
		return entry, err
	}
	affected, _ := updRes.RowsAffected()
	if affected == 0 {
		// Another concurrent reconcile already finalized this entry; return its committed state without double-adjusting caps.
		var curRaw string
		if sErr := tx.QueryRowContext(ctx, `SELECT payload_json FROM ledger WHERE id = ? AND wallet_id = ?`, entry.ID, w.ID).Scan(&curRaw); sErr == nil {
			var curEntry LedgerEntry
			if json.Unmarshal([]byte(curRaw), &curEntry) == nil {
				return curEntry, nil
			}
		}
		return entry, nil
	}
	entryCluster := firstStr(firstStr(entry.Cluster, w.RPC.Cluster), "mainnet-beta")
	switch nextState {
	case LedgerConfirmed:
		if _, err := tx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, reservedAmount, reservedAmount, w.ID, entryCluster, day); err != nil {
			return entry, err
		}
		if splMint != "" && splReservedAmount > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splReservedAmount, splReservedAmount, w.ID, entryCluster, "spl:"+splMint, day); err != nil {
				return entry, err
			}
		}
		if usdReservedMicro > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?), spent_raw = spent_raw + ? WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, usdReservedMicro, usdReservedMicro, w.ID, entryCluster, day); err != nil {
				return entry, err
			}
		}
	case LedgerFailed:
		if _, err := tx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND day_utc = ?`, reservedAmount, w.ID, entryCluster, day); err != nil {
			return entry, err
		}
		if splMint != "" && splReservedAmount > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND asset_key = ? AND day_utc = ?`, splReservedAmount, w.ID, entryCluster, "spl:"+splMint, day); err != nil {
				return entry, err
			}
		}
		if usdReservedMicro > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw = MAX(0, reserved_raw - ?) WHERE wallet_id = ? AND cluster = ? AND asset_key = 'usd:daily' AND day_utc = ?`, usdReservedMicro, w.ID, entryCluster, day); err != nil {
				return entry, err
			}
		}
	}
	if entry.Operation == MiningOpCommit && (nextState == LedgerConfirmed || nextState == LedgerFailed) && revPayloadRaw != "" {
		var rev WalletReview
		if json.Unmarshal([]byte(revPayloadRaw), &rev) == nil && rev.AmountRaw > 0 {
			cluster := firstStr(rev.MiningCluster, "devnet")
			if err := s.settleMiningRoundTxLocked(ctx, tx, w.ID, cluster, rev.MiningRoundSlot, rev.AmountRaw, nextState == LedgerConfirmed); err != nil {
				return entry, err
			}
		}
	}
	if entry.Operation == MiningOpFallbackSettle && (nextState == LedgerConfirmed || nextState == LedgerFailed) {
		var fallbackGas uint64 = 10_000
		if revPayloadRaw != "" {
			var rev WalletReview
			if json.Unmarshal([]byte(revPayloadRaw), &rev) == nil && rev.EstimatedFeeLamports > 0 {
				fallbackGas = rev.EstimatedFeeLamports
			}
		}
		if err := s.settleFallbackGasTxLocked(ctx, tx, w.ID, day, fallbackGas, nextState == LedgerConfirmed); err != nil {
			return entry, err
		}
	}
	if err := s.appendAuditExecLocked(ctx, tx, w.ID, "tx_reconciled", "owner", fmt.Sprintf("Reconciled %s -> %s", entry.ID, entry.State), entry.PolicyHash); err != nil {
		return entry, err
	}
	if err := tx.Commit(); err != nil {
		return entry, err
	}
	return entry, nil
}

// ListActivity returns recent prepared reviews, durable ledger entries, and signer audit logs.
func (s *Service) ListActivity(ctx context.Context, walletID string) (reviews []WalletReview, ledger []LedgerEntry, audit []AuditEntry, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return nil, nil, nil, err
	}
	reviews = []WalletReview{}
	if rows, qErr := s.db.QueryContext(ctx, `SELECT payload_json FROM reviews WHERE wallet_id = ? ORDER BY created_at DESC LIMIT 30`, w.ID); qErr == nil {
		for rows.Next() {
			var r string
			var item WalletReview
			if rows.Scan(&r) == nil && json.Unmarshal([]byte(r), &item) == nil {
				reviews = append(reviews, item)
			}
		}
		_ = rows.Close()
	}
	ledger = []LedgerEntry{}
	if rows, qErr := s.db.QueryContext(ctx, `SELECT payload_json FROM ledger WHERE wallet_id = ? ORDER BY created_at DESC LIMIT 50`, w.ID); qErr == nil {
		for rows.Next() {
			var r string
			var item LedgerEntry
			if rows.Scan(&r) == nil && json.Unmarshal([]byte(r), &item) == nil {
				ledger = append(ledger, item)
			}
		}
		_ = rows.Close()
	}
	audit = []AuditEntry{}
	if rows, qErr := s.db.QueryContext(ctx, `SELECT payload_json FROM audit_log WHERE wallet_id = ? ORDER BY timestamp DESC LIMIT 50`, w.ID); qErr == nil {
		for rows.Next() {
			var r string
			var item AuditEntry
			if rows.Scan(&r) == nil && json.Unmarshal([]byte(r), &item) == nil {
				audit = append(audit, item)
			}
		}
		_ = rows.Close()
	}
	return reviews, ledger, audit, nil
}

// ListLedgerEntries returns a cursor-paginated page of durable ledger entries (up to 1000/page)
// ordered newest-first by (created_at DESC, id DESC), eliminating silent 50-row tax export truncation.
func (s *Service) ListLedgerEntries(ctx context.Context, walletID string, limit int, beforeCreatedAt int64, beforeID string) ([]LedgerEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	var (
		rows *sql.Rows
		qErr error
	)
	cleanBeforeID := strings.TrimSpace(beforeID)
	if beforeCreatedAt > 0 {
		if cleanBeforeID != "" {
			rows, qErr = s.db.QueryContext(ctx,
				`SELECT payload_json FROM ledger WHERE wallet_id = ? AND (created_at < ? OR (created_at = ? AND id < ?)) ORDER BY created_at DESC, id DESC LIMIT ?`,
				w.ID, beforeCreatedAt, beforeCreatedAt, cleanBeforeID, limit,
			)
		} else {
			rows, qErr = s.db.QueryContext(ctx,
				`SELECT payload_json FROM ledger WHERE wallet_id = ? AND created_at < ? ORDER BY created_at DESC, id DESC LIMIT ?`,
				w.ID, beforeCreatedAt, limit,
			)
		}
	} else {
		rows, qErr = s.db.QueryContext(ctx,
			`SELECT payload_json FROM ledger WHERE wallet_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`,
			w.ID, limit,
		)
	}
	if qErr != nil {
		return nil, qErr
	}
	defer rows.Close()
	out := make([]LedgerEntry, 0, min(limit, 64))
	for rows.Next() {
		var r string
		var item LedgerEntry
		if rows.Scan(&r) == nil && json.Unmarshal([]byte(r), &item) == nil {
			out = append(out, item)
		}
	}
	return out, nil
}

func recoveryV2AAD(pkg RecoveryPackage) []byte {
	return []byte(fmt.Sprintf("%s:v2:%s:%s:%s:%s:%d:%d:%d",
		pkg.Format, pkg.WalletID, pkg.Role, pkg.PublicKey, pkg.KDF, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads))
}

// ExportEncryptedRecovery seals the native signer key into an Argon2id+AES-GCM recovery archive + SHA-256 checksum.
func (s *Service) ExportEncryptedRecovery(ctx context.Context, walletID, passphrase, actor string) (archive []byte, fingerprint string, err error) {
	if len(strings.TrimSpace(passphrase)) < recoveryMinPass {
		return nil, "", fmt.Errorf("recovery passphrase must be at least %d characters", recoveryMinPass)
	}
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return nil, "", errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	if w.Custody != CustodyNativeSigner {
		s.mu.Unlock()
		return nil, "", fmt.Errorf("%w: only native signer wallets have an exportable key", ErrRoleDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	seed, err := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
	kdfT, kdfM, kdfP := s.kdfTime, s.kdfMemory, s.kdfThreads
	s.mu.Unlock()
	if err != nil {
		return nil, "", err
	}
	defer clear(seed)

	salt, err := vault.RandomBytes(16)
	if err != nil {
		return nil, "", err
	}
	nonce, err := vault.RandomBytes(12)
	if err != nil {
		return nil, "", err
	}
	if err := s.acquireKDFSlot(ctx); err != nil {
		return nil, "", err
	}
	// Run Argon2id outside s.mu so concurrent signer RPCs never stall.
	key := vault.DeriveKey(passphrase, salt, kdfT, kdfM, kdfP)
	s.releaseKDFSlot()
	defer clear(key)
	pkg := RecoveryPackage{
		Version:    2,
		Format:     recoveryFormat,
		WalletID:   w.ID,
		Role:       w.Role,
		PublicKey:  w.PublicKey,
		KDF:        "argon2id",
		KDFTime:    kdfT,
		KDFMemory:  kdfM,
		KDFThreads: kdfP,
		Salt:       salt,
		Nonce:      nonce,
	}
	ct, err := vault.SealAESGCM(key, nonce, seed, recoveryV2AAD(pkg))
	if err != nil {
		return nil, "", err
	}
	pkg.Ciphertext = ct
	archive, err = json.MarshalIndent(pkg, "", "  ")
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(archive)
	fp := hex.EncodeToString(sum[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, "", errors.New("custody store closed")
	}
	if err := s.appendAuditLocked(ctx, w.ID, "encrypted_recovery_exported", firstStr(actor, "owner"), "Exported Argon2id v2 encrypted backup fp="+fp[:16], w.Policy.PolicyHash); err != nil {
		return nil, "", err
	}
	return archive, fp, nil
}

// ImportEncryptedRecovery decrypts an Argon2id RecoveryPackage inside signer and imports the wallet.
func (s *Service) ImportEncryptedRecovery(ctx context.Context, archiveRaw []byte, passphrase, name, role, primaryRPCURL string) (WalletPublic, error) {
	if len(archiveRaw) == 0 || len(archiveRaw) > 64*1024 {
		return WalletPublic{}, errors.New("invalid recovery archive size")
	}
	var pkg RecoveryPackage
	if err := json.Unmarshal(archiveRaw, &pkg); err != nil || (pkg.Version != 1 && pkg.Version != 2) || pkg.Format != recoveryFormat {
		return WalletPublic{}, errors.New("unsupported encrypted recovery package")
	}
	if pkg.KDF != "argon2id" || len(pkg.Salt) != 16 || len(pkg.Nonce) != 12 {
		return WalletPublic{}, errors.New("invalid recovery KDF parameters")
	}
	if pkg.KDFTime < 1 || pkg.KDFTime > 8 || pkg.KDFThreads < 1 || pkg.KDFThreads > 8 {
		return WalletPublic{}, errors.New("recovery KDF time/threads out of safe bounds")
	}
	minMem := uint32(16384)
	if s.cfg.FastKDF {
		minMem = 64
	}
	if pkg.KDFMemory < minMem || pkg.KDFMemory > 262144 {
		return WalletPublic{}, errors.New("recovery KDF memory out of safe bounds")
	}
	if err := s.acquireKDFSlot(ctx); err != nil {
		return WalletPublic{}, err
	}
	key := vault.DeriveKey(passphrase, pkg.Salt, pkg.KDFTime, pkg.KDFMemory, pkg.KDFThreads)
	s.releaseKDFSlot()
	defer clear(key)
	var aad []byte
	if pkg.Version == 2 {
		aad = recoveryV2AAD(pkg)
	} else {
		aad = []byte(recoveryFormat + ":" + pkg.PublicKey)
	}
	seed, err := vault.OpenAESGCM(key, pkg.Nonce, pkg.Ciphertext, aad)
	if err != nil || len(seed) != ed25519.SeedSize {
		return WalletPublic{}, ErrWrongPassword
	}
	defer clear(seed)
	priv := ed25519.NewKeyFromSeed(seed)
	derivedPub := Base58Encode(priv[32:])
	clear(priv)
	if derivedPub != pkg.PublicKey {
		return WalletPublic{}, errors.New("recovered keypair does not match package public key")
	}
	targetRole := strings.ToLower(strings.TrimSpace(role))
	if targetRole == "" {
		targetRole = pkg.Role
	}
	// Legacy v1 backups did not bind pkg.Role inside AES-GCM AAD; refuse non-vault target roles
	// on v1 imports to prevent plaintext role-downgrade attacks against Vault backups.
	if pkg.Version == 1 && targetRole != RoleVault {
		return WalletPublic{}, fmt.Errorf("%w: legacy v1 recovery archive lacks authenticated role metadata and may only be restored into role %q", ErrRoleDenied, RoleVault)
	}
	if pkg.Role == RoleVault && targetRole != RoleVault {
		return WalletPublic{}, fmt.Errorf("%w: vault recovery backup cannot be restored into role %q", ErrRoleDenied, targetRole)
	}
	if !ValidRole(targetRole) || targetRole == RoleWatch {
		return WalletPublic{}, errors.New("invalid restored wallet role")
	}
	targetName := strings.TrimSpace(name)
	if targetName == "" {
		targetName = "Restored " + targetRole
	}
	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}
	return s.insertWalletRecord(ctx, targetName, CustodyNativeSigner, targetRole, derivedPub, seed, rpcStatus, canonRPC, "", "owner-restore")
}

// ImportSolanaKeypairFile is strictly for native Local owner/CLI use: reads a 0o600 regular
// non-symlink single-link Solana CLI keypair JSON file directly into signer custody.
func (s *Service) ImportSolanaKeypairFile(ctx context.Context, absPath, name, role, primaryRPCURL string) (WalletPublic, error) {
	clean := strings.TrimSpace(absPath)
	if !filepath.IsAbs(clean) || filepath.Clean(clean) != clean {
		return WalletPublic{}, errors.New("--file must be a clean absolute path")
	}
	raw, err := readPrivateRegularFile(clean, 16*1024)
	if err != nil {
		return WalletPublic{}, err
	}
	priv, pubB58, err := ParseSolanaKeypair64(raw)
	clear(raw)
	if err != nil {
		return WalletPublic{}, err
	}
	seed := append([]byte(nil), priv.Seed()...)
	clear(priv)
	defer clear(seed)

	cleanRole := strings.ToLower(strings.TrimSpace(role))
	if !ValidRole(cleanRole) || cleanRole == RoleWatch {
		return WalletPublic{}, errors.New("role must be agent, trading, vault, or mining")
	}
	rpcStatus, canonRPC, err := s.resolveWalletCreateRPC(ctx, primaryRPCURL)
	if err != nil {
		return WalletPublic{}, err
	}
	return s.insertWalletRecord(ctx, firstStr(name, "Imported "+cleanRole), CustodyNativeSigner, cleanRole, pubB58, seed, rpcStatus, canonRPC, "", "owner-cli-import")
}

// ExportRawKeypairFile is strictly for native Local owner/CLI use (never exposed over HTTP):
// writes an atomic O_CREATE|O_EXCL 0o600 64-byte Solana CLI keypair JSON file after explicit
// custody-reduction acknowledgement and logs an immutable audit event.
func (s *Service) ExportRawKeypairFile(ctx context.Context, walletID, absOutPath string, acknowledgeCustodyReduction bool) error {
	if !acknowledgeCustodyReduction {
		return errors.New("--acknowledge-custody-reduction is required for raw keypair export")
	}
	clean := strings.TrimSpace(absOutPath)
	if !filepath.IsAbs(clean) || filepath.Clean(clean) != clean {
		return errors.New("--output must be a clean absolute path")
	}
	if _, err := os.Lstat(clean); err == nil {
		return errors.New("output file already exists; choose a new path")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return err
	}
	if w.Custody != CustodyNativeSigner {
		return fmt.Errorf("%w: only native signer wallets have raw key material", ErrRoleDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		return err
	}
	seed, err := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
	if err != nil {
		return err
	}
	priv := ed25519.NewKeyFromSeed(seed)
	clear(seed)
	defer clear(priv)

	nums := make([]int, len(priv))
	for i, by := range priv {
		nums[i] = int(by)
	}
	rawJSON, _ := json.Marshal(nums)
	rawJSON = append(rawJSON, '\n')
	defer clear(rawJSON)

	f, err := os.OpenFile(clean, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, wErr := f.Write(rawJSON); wErr != nil {
		_ = f.Close()
		_ = os.Remove(clean)
		return wErr
	}
	if sErr := f.Sync(); sErr != nil {
		_ = f.Close()
		_ = os.Remove(clean)
		return sErr
	}
	_ = f.Close()
	s.appendAuditLocked(ctx, w.ID, "raw_keypair_exported", "owner-cli", "Exported 0600 raw Solana CLI keypair with custody-reduction ack", w.Policy.PolicyHash)
	return nil
}

// DeleteWallet removes a wallet entry when no unresolved broadcast/unknown tx remains.
func (s *Service) DeleteWallet(ctx context.Context, walletID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if errors.Is(err, ErrWalletNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if s.hasUnresolvedBroadcastLocked(ctx, w.ID) {
		return false, ErrAmbiguousState
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM wallets WHERE id = ?`, w.ID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if err := s.appendAuditExecLocked(ctx, tx, w.ID, "wallet_deleted", "owner", "Removed wallet "+w.PublicKey, w.Policy.PolicyHash); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return n > 0, nil
}

// Sanity helper for tests / static checks so bytes.Equal stays imported cleanly.
var _ = bytes.Equal

func firstStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}
