package custody

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/miningcompat"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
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
	paperPair               paperPair
	DataDir                 string
	DaemonMode              bool // Always true when launched via fased-signer daemon / fased-app signer-daemon
	FixtureMode             bool
	FastKDF                 bool
	RequireOSKEK            bool
	AllowInsecureDevKEK     bool          // Explicitly permits plaintext file-dev-only fallback in headless dev/CI daemon testing
	IdleLockTimeout         time.Duration // Optional override for automatic in-memory master-key zeroization timeout
	RequireOwnerAuth        bool
	OwnerBootstrapTokenFile string // Optional 0600 one-time root-minted token file for initial app.sock owner enrollment (deleted on first use or 5 failures)
	AllowMainnetCustody     bool   // Must be explicitly enabled (--allow-mainnet-custody or vault toggle) to sign non-WEN Mainnet transactions in daemon mode
	ForbidMainnetCustody    bool   // Hard CLI lockdown (--forbid-mainnet-custody) preventing Mainnet custody signing even if vault toggle was set
	MinOwnerPassChars       int    // Optional local-only minimum owner password length (6..12; defaults to 12)
	AllowLoopbackRPC        bool
	KEKSource               providersecrets.Source        // Optional override in tests
	SocketPath              string                        // Optional explicit socket path reported in status
	RPCTransport            http.RoundTripper             // Tests only
	ManifestVerifyKeys      map[string]string             // Optional test-only manifest trust key overrides
	OnRPCUsage              RPCUsageFunc                  // Optional telemetry/quota hook invoked on upstream RPC calls
	CheckRPCQuota           RPCQuotaCheckFunc             // Optional fail-closed quota guard evaluated before upstream RPC calls
	SOLPriceUSD             func(context.Context) float64 // Optional live SOL/USD oracle callback (falls back to 5m DAS cache then $250 ceiling)
	BroadcastRebroadcast    *onchain.RebroadcastConfig    // Optional override for bounded broadcast retries (tests/tuning)
	Now                     func() time.Time
}

// Service owns private wallet keys, encrypted execution RPCs, fail-closed policies,
// immutable transaction reviews, and the durable broadcast ledger.
type Service struct {
	dir                string
	lockFile           *vaultLock
	db                 *sql.DB
	masterKey          []byte
	auditHMACKey       []byte
	kekProtection      string
	cfg                Config
	now                func() time.Time
	rpcRT              *rpcRuntime
	rpcCacheBlocked    atomic.Bool
	txCacheWrites      atomic.Uint64
	mu                 sync.Mutex
	evmSendMu          sync.Mutex
	evmSendLocks       map[string]*sync.Mutex
	proofMu            sync.Mutex
	proofClock         time.Time
	ownerProofs        map[string]ownerProofEntry
	batchManifests     map[string]registeredBatchManifest
	passkeyChallenges  map[string]passkeyChallengeEntry
	kdfSlots           chan struct{}
	authFailMu         sync.Mutex
	authFailTimes      []time.Time
	authConsecFails    int
	authLockUntil      time.Time
	bpfVerifiedMu      sync.Mutex
	bpfVerified        map[string]bpfVerifiedRecord
	bpfVerifyFlight    callFlight[struct{}]
	hlMidsMu           sync.Mutex
	hlMidsCache        map[string]cachedHLMids
	hlMidsFlight       callFlight[map[string]string]
	vaultEpoch         uint64
	vaultLocked        bool
	vaultLockedAt      int64
	vaultLockedReason  string
	mainnetLiveEnabled bool
	idleLockAfter      time.Duration
	lastActivityAt     time.Time
	idleStopCh         chan struct{}
	idleDoneCh         chan struct{}
	idleResetCh        chan struct{}
	closed             bool
	kdfTime            uint32
	kdfMemory          uint32
	kdfThreads         uint8
}

var signerDBOptions = fmt.Sprintf("?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)&_pragma=journal_size_limit(%d)", sqliteutil.DefaultJournalSizeLimit)

func sqliteURI(path string) string {
	return sqliteutil.FileURI(path, "")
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
	invalidPair := func() bool {
		path, e := PaperAuthorityPath(dir)
		return e != nil || cfg.paperPair == nil && path != "" || cfg.paperPair != nil && !cfg.paperPair.current(path, dir)
	}
	if invalidPair() {
		return nil, errPaperPair
	}
	if err := backup.CheckRetiredCopy(filepath.Join(dir, custodyDBName)); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	lockFile, err := lockSignerProfile(dir, cfg.paperPair != nil)
	if err != nil {
		return nil, err
	}
	if invalidPair() {
		releaseVaultLock(lockFile)
		return nil, errPaperPair
	}

	if err := backup.CheckRetiredCopy(filepath.Join(dir, custodyDBName)); err != nil {
		releaseVaultLock(lockFile)
		return nil, err
	}
	dbPath := filepath.Join(dir, custodyDBName)
	if err := backup.CheckRestoreComplete(dbPath); err != nil {
		releaseVaultLock(lockFile)
		return nil, err
	}
	// Hold signer.lock before inspecting the cold index. Even restore-seal
	// recovery may open SQLite and rebuild it from an incomplete WAL.
	if err := sqliteutil.CheckWALCoverage(dbPath); err != nil {
		releaseVaultLock(lockFile)
		return nil, errors.New("signer WAL evidence incomplete; preserve the vault for offline recovery")
	}
	ctxInit, cancelInit := context.WithTimeout(context.Background(), 5*time.Second)
	if err := recoverRestoreSeal(ctxInit, dir, cfg); err != nil {
		cancelInit()
		releaseVaultLock(lockFile)
		return nil, err
	}
	masterKey, kekProt, err := loadOrCreateMasterKeyWithKEK(ctxInit, dir, cfg)
	cancelInit()
	if err != nil {
		releaseVaultLock(lockFile)
		return nil, err
	}

	dsn := sqliteURI(dbPath) + signerDBOptions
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
	max_daily_notional_micro_usd INTEGER NOT NULL DEFAULT 0,
	max_leverage INTEGER NOT NULL DEFAULT 5,
	allowed_assets_json TEXT NOT NULL DEFAULT '[]',
	max_price_bps_deviation INTEGER NOT NULL DEFAULT 500,
	auto_approve_max_micro_usd INTEGER NOT NULL DEFAULT 0,
	frozen INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS hyperliquid_daily_usage (
	account_id TEXT NOT NULL,
	day_utc TEXT NOT NULL,
	spent_micro_usd INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account_id, day_utc)
);

CREATE TABLE IF NOT EXISTS lighter_keys (
	account_id TEXT PRIMARY KEY,
	main_address TEXT NOT NULL DEFAULT '',
	l2_account_index INTEGER NOT NULL DEFAULT 0,
	api_key_index INTEGER NOT NULL DEFAULT 3,
	public_key_hex TEXT NOT NULL,
	network TEXT NOT NULL DEFAULT 'testnet',
	key_nonce BLOB NOT NULL,
	key_ciphertext BLOB NOT NULL,
	last_nonce INTEGER NOT NULL DEFAULT -1,
	max_notional_micro_usd INTEGER NOT NULL DEFAULT 0,
	max_daily_notional_micro_usd INTEGER NOT NULL DEFAULT 0,
	max_leverage INTEGER NOT NULL DEFAULT 5,
	allowed_assets_json TEXT NOT NULL DEFAULT '[]',
	max_price_bps_deviation INTEGER NOT NULL DEFAULT 500,
	auto_approve_max_micro_usd INTEGER NOT NULL DEFAULT 0,
	integrator_approved INTEGER NOT NULL DEFAULT 0,
	frozen INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS lighter_daily_usage (
	account_id TEXT NOT NULL,
	day_utc TEXT NOT NULL,
	spent_micro_usd INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account_id, day_utc)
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
CREATE INDEX IF NOT EXISTS idx_reviews_expires_at ON reviews (expires_at);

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
CREATE INDEX IF NOT EXISTS idx_ledger_pending ON ledger (wallet_id, state) WHERE state IN ('reserved', 'broadcast', 'unknown');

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

CREATE TABLE IF NOT EXISTS tx_cache (
	owner_pubkey TEXT NOT NULL,
	signature TEXT NOT NULL,
	record_json TEXT NOT NULL,
	cached_at INTEGER NOT NULL,
	PRIMARY KEY (owner_pubkey, signature)
);
CREATE INDEX IF NOT EXISTS idx_tx_cache_cached_at ON tx_cache(cached_at);
`
	if _, err = signerSchema(ctx, db); err == nil {
		_, err = db.ExecContext(ctx, schema)
	}
	if err != nil {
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
	if cfg.FastKDF && !onchain.IsReleaseBuild() {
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
		hlMidsCache:       make(map[string]cachedHLMids),
		batchManifests:    make(map[string]registeredBatchManifest),
		passkeyChallenges: make(map[string]passkeyChallengeEntry),
		bpfVerified:       make(map[string]bpfVerifiedRecord),
		kdfSlots:          make(chan struct{}, 2),
		idleLockAfter:     cfg.IdleLockTimeout,
		idleResetCh:       make(chan struct{}, 1),
		kdfTime:           kdfT,
		kdfMemory:         kdfM,
		kdfThreads:        kdfP,
	}
	if err := svc.initSignerMetaLocked(ctx); err != nil {
		_ = svc.Close()
		return nil, err
	}
	if err := svc.restoreVaultLockLocked(ctx); err != nil {
		_ = svc.Close()
		return nil, err
	}
	if cfg.paperPair != nil {
		if err := sqliteutil.PersistWALIndex(dbPath); err != nil {
			_ = svc.Close()
			return nil, err
		}
	}
	if svc.rpcRT != nil {
		svc.rpcRT.loadCachedTx = svc.loadPersistedTxCache
		svc.rpcRT.saveCachedTx = svc.savePersistedTxCache
	}
	svc.lastActivityAt = svc.now().UTC()
	svc.startIdleLockWatcher()
	return svc, nil
}

const custodySchemaVersion = 6

func signerSchema(ctx context.Context, db *sql.DB) (int, error) {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, err
	}
	if version > custodySchemaVersion {
		return 0, errors.New("signer schema is newer than this binary, refusing downgrade")
	}
	return version, nil
}
func (s *Service) initSignerMetaLocked(ctx context.Context) error {
	userVersion, err := signerSchema(ctx, s.db)
	if err != nil {
		return err
	}
	if userVersion < custodySchemaVersion {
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
		_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN idle_lock_minutes INTEGER NOT NULL DEFAULT 0`)
		_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN mainnet_live_enabled INTEGER NOT NULL DEFAULT 0`)
		_, _ = s.db.ExecContext(ctx, `ALTER TABLE signer_meta ADD COLUMN mainnet_live_updated_at INTEGER NOT NULL DEFAULT 0`)
		_, _ = s.db.ExecContext(ctx, `ALTER TABLE ledger ADD COLUMN cluster TEXT NOT NULL DEFAULT ''`)
		_, _ = s.db.ExecContext(ctx, `ALTER TABLE wallets ADD COLUMN hd_root_id TEXT NOT NULL DEFAULT ''`)
		_, _ = s.db.ExecContext(ctx, `ALTER TABLE wallets ADD COLUMN derivation_path TEXT NOT NULL DEFAULT ''`)
		_, _ = s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_ledger_pending ON ledger (wallet_id, state) WHERE state IN ('reserved', 'broadcast', 'unknown')`)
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
			max_daily_notional_micro_usd INTEGER NOT NULL DEFAULT 0,
			max_leverage INTEGER NOT NULL DEFAULT 5,
			allowed_assets_json TEXT NOT NULL DEFAULT '[]',
			max_price_bps_deviation INTEGER NOT NULL DEFAULT 500,
			auto_approve_max_micro_usd INTEGER NOT NULL DEFAULT 0,
			frozen INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`)
		for _, col := range []struct {
			name string
			ddl  string
		}{
			{"max_daily_notional_micro_usd", `ALTER TABLE hyperliquid_keys ADD COLUMN max_daily_notional_micro_usd INTEGER NOT NULL DEFAULT 0`},
			{"allowed_assets_json", `ALTER TABLE hyperliquid_keys ADD COLUMN allowed_assets_json TEXT NOT NULL DEFAULT '[]'`},
			{"max_price_bps_deviation", `ALTER TABLE hyperliquid_keys ADD COLUMN max_price_bps_deviation INTEGER NOT NULL DEFAULT 500`},
			{"auto_approve_max_micro_usd", `ALTER TABLE hyperliquid_keys ADD COLUMN auto_approve_max_micro_usd INTEGER NOT NULL DEFAULT 0`},
			{"vault_address", `ALTER TABLE hyperliquid_keys ADD COLUMN vault_address TEXT NOT NULL DEFAULT ''`},
			{"allowed_asset_indices_json", `ALTER TABLE hyperliquid_keys ADD COLUMN allowed_asset_indices_json TEXT NOT NULL DEFAULT '{}'`},
			{"frozen", `ALTER TABLE hyperliquid_keys ADD COLUMN frozen INTEGER NOT NULL DEFAULT 0`},
		} {
			if hasCol, cErr := s.tableHasColumnLocked(ctx, "hyperliquid_keys", col.name); cErr == nil && !hasCol {
				_, _ = s.db.ExecContext(ctx, col.ddl)
			}
		}
		_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS hyperliquid_daily_usage (
			account_id TEXT NOT NULL,
			day_utc TEXT NOT NULL,
			spent_micro_usd INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (account_id, day_utc)
		)`)
		if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lighter_keys (
			account_id TEXT PRIMARY KEY,
			main_address TEXT NOT NULL DEFAULT '',
			l2_account_index INTEGER NOT NULL DEFAULT 0,
			api_key_index INTEGER NOT NULL DEFAULT 3,
			public_key_hex TEXT NOT NULL,
			network TEXT NOT NULL DEFAULT 'testnet',
			key_nonce BLOB NOT NULL,
			key_ciphertext BLOB NOT NULL,
			last_nonce INTEGER NOT NULL DEFAULT -1,
			max_notional_micro_usd INTEGER NOT NULL DEFAULT 0,
			max_daily_notional_micro_usd INTEGER NOT NULL DEFAULT 0,
			max_leverage INTEGER NOT NULL DEFAULT 5,
			allowed_assets_json TEXT NOT NULL DEFAULT '[]',
			max_price_bps_deviation INTEGER NOT NULL DEFAULT 500,
			auto_approve_max_micro_usd INTEGER NOT NULL DEFAULT 0,
			integrator_approved INTEGER NOT NULL DEFAULT 0,
			frozen INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`); err != nil {
			return fmt.Errorf("migrate signer lighter_keys: %w", err)
		}
		if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lighter_daily_usage (
			account_id TEXT NOT NULL,
			day_utc TEXT NOT NULL,
			spent_micro_usd INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (account_id, day_utc)
		)`); err != nil {
			return fmt.Errorf("migrate signer lighter_daily_usage: %w", err)
		}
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
		_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS evm_wallets (
			id TEXT PRIMARY KEY,
			handle TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL,
			custody TEXT NOT NULL,
			role TEXT NOT NULL,
			address TEXT NOT NULL UNIQUE,
			key_nonce BLOB,
			key_ciphertext BLOB,
			policy_json TEXT NOT NULL,
			rpc_status_json TEXT NOT NULL,
			rpc_primary_nonce BLOB,
			rpc_primary_ct BLOB,
			rpc_fallback_nonce BLOB,
			rpc_fallback_ct BLOB,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`)
		_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS evm_default_rpc (
			id INTEGER PRIMARY KEY CHECK(id=1),
			rpc_status_json TEXT NOT NULL,
			primary_nonce BLOB,
			primary_ct BLOB,
			fallback_nonce BLOB,
			fallback_ct BLOB,
			updated_at INTEGER NOT NULL
		)`)
		_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS evm_daily_usage (
			wallet_id TEXT NOT NULL,
			chain_id INTEGER NOT NULL,
			day_utc TEXT NOT NULL,
			spent_wei TEXT NOT NULL DEFAULT '0',
			tx_count INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (wallet_id, chain_id, day_utc)
		)`)
		_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS evm_ledger (
			id TEXT PRIMARY KEY,
			wallet_id TEXT NOT NULL,
			chain_id INTEGER NOT NULL,
			tx_hash TEXT NOT NULL,
			to_address TEXT NOT NULL,
			asset_symbol TEXT NOT NULL,
			amount_raw TEXT NOT NULL,
			kind TEXT NOT NULL,
			state TEXT NOT NULL,
			error_msg TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`)
		_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS tx_cache (
			owner_pubkey TEXT NOT NULL,
			signature TEXT NOT NULL,
			record_json TEXT NOT NULL,
			cached_at INTEGER NOT NULL,
			PRIMARY KEY (owner_pubkey, signature)
		)`)
		_, _ = s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_tx_cache_cached_at ON tx_cache(cached_at)`)
		_, _ = s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_reviews_expires_at ON reviews (expires_at)`)
		_, _ = s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_evm_ledger_wallet ON evm_ledger (wallet_id, created_at DESC)`)
		_, _ = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS evm_token_daily_usage (
			wallet_id TEXT NOT NULL,
			chain_id INTEGER NOT NULL,
			token_contract TEXT NOT NULL,
			day_utc TEXT NOT NULL,
			spent_raw TEXT NOT NULL DEFAULT '0',
			tx_count INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (wallet_id, chain_id, token_contract, day_utc)
		)`)
		if _, err := s.db.ExecContext(ctx, `PRAGMA user_version = 5`); err != nil {
			return fmt.Errorf("migrate signer user_version: %w", err)
		}
	}
	if _, err := s.db.ExecContext(ctx, evmIntentSchema); err != nil {
		return fmt.Errorf("initialize EVM transfer intents: %w", err)
	}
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
	if s.idleLockAfter <= 0 {
		var idleMins int
		if err := s.db.QueryRowContext(ctx, `SELECT idle_lock_minutes FROM signer_meta WHERE id = 1`).Scan(&idleMins); err == nil && idleMins > 0 {
			s.idleLockAfter = time.Duration(idleMins) * time.Minute
		}
	}
	var mainnetLiveInt int
	if err := s.db.QueryRowContext(ctx, `SELECT mainnet_live_enabled FROM signer_meta WHERE id = 1`).Scan(&mainnetLiveInt); err == nil {
		s.mainnetLiveEnabled = mainnetLiveInt != 0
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
	hasDaily, err := s.tableHasColumnLocked(ctx, "daily_usage", "cluster")
	if err != nil {
		return err
	}
	hasAsset, err := s.tableHasColumnLocked(ctx, "daily_asset_usage", "cluster")
	if err != nil || (hasDaily && hasAsset) {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Resolve legacy usage before replacing either table. A failed read must
	// never turn a reservation into a missing row or a different cluster.
	walletClusters := make(map[string]string)
	wRows, err := tx.QueryContext(ctx, `SELECT id, rpc_status_json FROM wallets`)
	if err != nil {
		return err
	}
	defer wRows.Close()
	for wRows.Next() {
		var id, raw string
		if err := wRows.Scan(&id, &raw); err != nil {
			return err
		}
		var st WalletRPCStatus
		if raw != "" && json.Unmarshal([]byte(raw), &st) != nil {
			return errors.New("invalid wallet RPC status during usage migration")
		}
		walletClusters[id] = firstStr(st.Cluster, "mainnet-beta")
	}
	if err := wRows.Err(); err != nil {
		return err
	}

	if !hasDaily {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE daily_usage_v2 (
			wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
			cluster TEXT NOT NULL DEFAULT '',
			day_utc TEXT NOT NULL,
			spent_raw INTEGER NOT NULL DEFAULT 0,
			reserved_raw INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (wallet_id, cluster, day_utc)
		)`); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT wallet_id, day_utc, spent_raw, reserved_raw FROM daily_usage`)
		if err != nil {
			return err
		}
		type oldRow struct {
			wid, day   string
			spent, res uint64
		}
		var legacy []oldRow
		for rows.Next() {
			var r oldRow
			if err := rows.Scan(&r.wid, &r.day, &r.spent, &r.res); err != nil {
				_ = rows.Close()
				return errors.New("unreadable legacy daily usage")
			}
			legacy = append(legacy, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, r := range legacy {
			cl, ok := walletClusters[r.wid]
			if !ok {
				return errors.New("legacy usage missing wallet")
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO daily_usage_v2 (wallet_id, cluster, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, ?)`, r.wid, cl, r.day, r.spent, r.res); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE daily_usage`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE daily_usage_v2 RENAME TO daily_usage`); err != nil {
			return err
		}
	}

	if !hasAsset {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE daily_asset_usage_v2 (
			wallet_id TEXT NOT NULL REFERENCES wallets(id) ON DELETE CASCADE,
			cluster TEXT NOT NULL DEFAULT '',
			asset_key TEXT NOT NULL,
			day_utc TEXT NOT NULL,
			spent_raw INTEGER NOT NULL DEFAULT 0,
			reserved_raw INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (wallet_id, cluster, asset_key, day_utc)
		)`); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT wallet_id, asset_key, day_utc, spent_raw, reserved_raw FROM daily_asset_usage`)
		if err != nil {
			return err
		}
		type oldAssetRow struct {
			wid, asset, day string
			spent, res      uint64
		}
		var legacy []oldAssetRow
		for rows.Next() {
			var r oldAssetRow
			if err := rows.Scan(&r.wid, &r.asset, &r.day, &r.spent, &r.res); err != nil {
				_ = rows.Close()
				return errors.New("unreadable legacy daily usage")
			}
			legacy = append(legacy, r)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, r := range legacy {
			cl, ok := walletClusters[r.wid]
			if !ok {
				return errors.New("legacy usage missing wallet")
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO daily_asset_usage_v2 (wallet_id, cluster, asset_key, day_utc, spent_raw, reserved_raw) VALUES (?, ?, ?, ?, ?, ?)`, r.wid, cl, r.asset, r.day, r.spent, r.res); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DROP TABLE daily_asset_usage`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `ALTER TABLE daily_asset_usage_v2 RENAME TO daily_asset_usage`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// IsOwnedWalletAddress reports whether pubkey belongs to a wallet managed by this signer vault.
func (s *Service) IsOwnedWalletAddress(ctx context.Context, pubkey string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false
	}
	owned, _ := s.isOwnedWalletAddressLocked(ctx, pubkey)
	return owned
}

func (s *Service) isGlobalFrozenLocked(ctx context.Context) (bool, string) {
	if s.db == nil {
		return true, "custody store closed"
	}
	var active int
	var reason string
	if err := s.db.QueryRowContext(ctx, `SELECT global_freeze, global_freeze_reason FROM signer_meta WHERE id = 1`).Scan(&active, &reason); err != nil {
		return true, "global freeze state unavailable"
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

// TradeStopActor identifies the signer latch managed by the trade stop.
// Authorization to clear it still comes from the normal owner proof.
const TradeStopActor = "trade-stop"

// writeControlLocked requires intact history and a committed receipt to grant
// authority. Emergency restrictions must take effect even if auditing fails.
// The signer lock excludes other writers throughout verification and commit.
func (s *Service) writeControlLocked(ctx context.Context, restrict bool, subject, action, actor, detail, query string, args ...any) error {
	apply := func(q sqlExecQuerier) error {
		res, err := q.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("signer control unavailable")
		}
		return nil
	}
	if restrict {
		if err := apply(s.db); err != nil {
			return err
		}
	} else {
		verifier := Service{db: s.db, auditHMACKey: s.auditHMACKey}
		if _, err := verifier.VerifyAuditChain(ctx); err != nil {
			return fmt.Errorf("verify signer history: %w", err)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if !restrict {
		if err := apply(tx); err != nil {
			return err
		}
	}
	if err := s.appendAuditExecLocked(ctx, tx, subject, action, actor, detail, ""); err != nil {
		return err
	}
	return tx.Commit()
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
	// Recheck ownership under the signer lock. An independent freeze may
	// have arrived between Core reading the state and this mutation.
	if cleanActor == TradeStopActor {
		var current GlobalFreezeState
		if err := s.db.QueryRowContext(ctx, "SELECT global_freeze,global_freeze_reason,global_freeze_by,global_freeze_at FROM signer_meta WHERE id=1").Scan(&current.Active, &current.Reason, &current.UpdatedBy, &current.UpdatedAt); err != nil {
			return GlobalFreezeState{}, err
		}
		if current.Active && current.UpdatedBy != TradeStopActor {
			if active {
				return current, nil
			}
			return current, errors.New("independent signer freeze")
		}
	}
	flag := 0
	if active {
		flag = 1
	}
	action := "global_freeze_cleared"
	if active {
		action = "global_freeze_activated"
	}
	if err := s.writeControlLocked(ctx, active, "global", action, cleanActor, cleanReason,
		`UPDATE signer_meta SET global_freeze = ?, global_freeze_reason = ?, global_freeze_by = ?, global_freeze_at = ? WHERE id = 1`,
		flag, cleanReason, cleanActor, nowSec); err != nil {
		return GlobalFreezeState{}, err
	}
	return GlobalFreezeState{
		Active:    active,
		Reason:    cleanReason,
		UpdatedBy: cleanActor,
		UpdatedAt: nowSec,
	}, nil
}

// SecurityStatus reports KEK protection, signer process isolation, O(1) audit anchor status, and vault lock posture.
func (s *Service) SecurityStatus(ctx context.Context) (SecurityStatus, error) {
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return SecurityStatus{}, errors.New("custody store closed")
	}
	s.checkIdleLockLocked(ctx)
	var (
		pwSalt, pwHash []byte
		auditHead      string
		auditCount     int
		anchorMAC      string
	)
	var passkeyCount int
	err := s.db.QueryRowContext(ctx,
		`SELECT owner_pw_salt, owner_pw_hash, audit_head_hash, audit_count, audit_anchor_mac,
		        (SELECT COUNT(*) FROM owner_passkeys) FROM signer_meta WHERE id = 1`,
	).Scan(&pwSalt, &pwHash, &auditHead, &auditCount, &anchorMAC, &passkeyCount)
	defer clear(pwHash)
	if err != nil {
		s.mu.Unlock()
		return SecurityStatus{}, fmt.Errorf("read signer status: %w", err)
	}
	hasOwner := len(pwSalt) == 16 && len(pwHash) == 32
	// Updaters must respect the same unresolved outcomes as transfer admission,
	// including older ambiguous failures and intents without a matching receipt.
	var pending bool
	if err := s.db.QueryRowContext(ctx, pendingTransactionsSQL).Scan(&pending); err != nil {
		pending = true
	}

	auditAnchorValid := false
	if auditCount == 0 && auditHead == "" {
		auditAnchorValid = true
	} else if len(s.auditHMACKey) == 32 {
		auditAnchorValid = anchorMAC != "" && hmac.Equal([]byte(anchorMAC), []byte(computeAuditAnchorMAC(s.auditHMACKey, auditCount, auditHead)))
	} else if auditCount > 0 && auditHead != "" {
		auditAnchorValid = true
	}

	vaultLocked := s.vaultLocked || len(s.masterKey) != masterKeyBytes
	idleMins := idleMinutesFromDuration(s.idleLockAfter)
	lastAct := s.lastActivityAt.Unix()
	kekProt := firstStr(s.kekProtection, KEKFileDevOnly)
	sockPath := s.cfg.SocketPath
	requireOwner := s.cfg.RequireOwnerAuth
	mainnetAllowed := s.isMainnetCustodyAllowedLocked()
	mainnetForbidden := s.cfg.ForbidMainnetCustody
	mainnetSource := "disabled"
	switch {
	case mainnetForbidden:
		mainnetSource = "forbidden"
	case s.cfg.AllowMainnetCustody:
		mainnetSource = "cli"
	case s.mainnetLiveEnabled:
		mainnetSource = "vault"
	}
	s.mu.Unlock()
	return SecurityStatus{
		PendingTransactions:  pending,
		MiningCompatibility:  miningcompat.Current(),
		ProcessIsolated:      false,
		KEKProtection:        kekProt,
		OwnerAuthEnforced:    hasOwner || passkeyCount > 0 || requireOwner,
		PasskeyCount:         passkeyCount,
		PasskeyEnabled:       passkeyCount > 0,
		VaultLocked:          vaultLocked,
		IdleLockMinutes:      idleMins,
		LastActivityAt:       lastAct,
		MainnetLiveEnabled:   mainnetAllowed,
		MainnetLiveSource:    mainnetSource,
		MainnetLiveForbidden: mainnetForbidden,
		AuditCount:           auditCount,
		AuditAnchorValid:     auditAnchorValid,
		SocketPath:           sockPath,
		AllowedPeerUID:       os.Getuid(),
	}, nil
}

func (s *Service) isMainnetCustodyAllowedLocked() bool {
	if s == nil {
		return false
	}
	if s.cfg.ForbidMainnetCustody {
		return false
	}
	return s.cfg.AllowMainnetCustody || s.mainnetLiveEnabled
}

func (s *Service) isMainnetCustodyAllowed() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isMainnetCustodyAllowedLocked()
}

// SetMainnetLiveEnabled toggles and persists the signer-authoritative Mainnet live custody state in vault.sqlite.
// Rejected if the daemon was started with --forbid-mainnet-custody.
func (s *Service) SetMainnetLiveEnabled(ctx context.Context, enabled bool, actor string) (SecurityStatus, error) {
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return SecurityStatus{}, errors.New("custody store closed")
	}
	if enabled && s.cfg.ForbidMainnetCustody {
		s.mu.Unlock()
		return SecurityStatus{}, fmt.Errorf("%w: mainnet custody signing is locked by --forbid-mainnet-custody", ErrPolicyDenied)
	}
	nowSec := s.now().UTC().Unix()
	val := 0
	action := "mainnet_live_disabled"
	detail := "Disabled Mainnet live custody signing inside fased-signer vault"
	if enabled {
		val = 1
		action = "mainnet_live_enabled"
		detail = "Enabled Mainnet live custody signing inside fased-signer vault"
	}
	if !enabled {
		// Fail closed in memory even if storage has become unavailable.
		s.mainnetLiveEnabled = false
	}
	err := s.writeControlLocked(ctx, !enabled, "*", action, firstStr(strings.TrimSpace(actor), "owner"), detail,
		`UPDATE signer_meta SET mainnet_live_enabled = ?, mainnet_live_updated_at = ? WHERE id = 1`, val, nowSec)
	if err == nil {
		s.mainnetLiveEnabled = enabled
	}
	s.mu.Unlock()
	if err != nil {
		return SecurityStatus{}, err
	}
	return s.SecurityStatus(ctx)
}

// SetFastKDFForTests lowers Argon2id parameters strictly inside automated non-release tests.
func (s *Service) SetFastKDFForTests() {
	if onchain.IsReleaseBuild() || !testing.Testing() {
		return
	}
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

// Close stops background timers, closes SQLite, and clears the in-memory master key.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	stopCh := s.idleStopCh
	doneCh := s.idleDoneCh
	s.idleStopCh = nil
	s.idleDoneCh = nil
	s.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	s.rpcCacheBlocked.Store(true)
	s.rpcRT.clearAll()
	clear(s.masterKey)
	s.masterKey = nil
	clear(s.auditHMACKey)
	s.auditHMACKey = nil
	s.proofMu.Lock()
	clear(s.ownerProofs)
	clear(s.passkeyChallenges)
	s.proofMu.Unlock()
	var dbErr error
	if s.db != nil {
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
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
	s.checkIdleLockLocked(context.Background())
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		return nil, nil, ErrVaultLocked
	}
	nonce, err = vault.RandomBytes(12)
	if err != nil {
		return nil, nil, err
	}
	ct, err = vault.SealAESGCM(s.masterKey, nonce, plain, []byte(aadLabel))
	if err != nil {
		return nil, nil, err
	}
	s.lastActivityAt = s.now().UTC()
	return nonce, ct, nil
}

func (s *Service) openBytes(aadLabel string, nonce, ct []byte) ([]byte, error) {
	s.checkIdleLockLocked(context.Background())
	if s.vaultLocked || len(s.masterKey) != masterKeyBytes {
		return nil, ErrVaultLocked
	}
	plain, err := vault.OpenAESGCM(s.masterKey, nonce, ct, []byte(aadLabel))
	if err != nil {
		return nil, err
	}
	// Background balance refreshes unseal RPC configuration. Only key
	// operations count toward the signer activity deadline.
	if !strings.HasPrefix(aadLabel, "custody-rpc:") && !strings.HasPrefix(aadLabel, "custody-evm-rpc:") && aadLabel != "fased-audit-hmac-key:v1" {
		s.lastActivityAt = s.now().UTC()
	}
	return plain, nil
}

func (s *Service) dayUTC() string {
	return s.now().UTC().Format("2006-01-02")
}

func (s *Service) loadPersistedTxCache(ownerPubkey, sig string) (OnchainTxRecord, bool) {
	if s == nil || s.rpcCacheBlocked.Load() || strings.TrimSpace(ownerPubkey) == "" || strings.TrimSpace(sig) == "" {
		return OnchainTxRecord{}, false
	}
	s.mu.Lock()
	closed := s.closed
	db := s.db
	s.mu.Unlock()
	if closed || db == nil {
		return OnchainTxRecord{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT record_json FROM tx_cache WHERE owner_pubkey = ? AND signature = ?`, strings.TrimSpace(ownerPubkey), strings.TrimSpace(sig)).Scan(&raw); err != nil {
		return OnchainTxRecord{}, false
	}
	rec, err := decodeCachedTx(raw, strings.TrimSpace(sig))
	return rec, err == nil
}

func decodeCachedTx(raw, sig string) (OnchainTxRecord, error) {
	var rec OnchainTxRecord
	if json.Unmarshal([]byte(raw), &rec) != nil || sig == "" || rec.Signature != sig || (rec.Status != "confirmed" && rec.Status != "failed") {
		return OnchainTxRecord{}, errors.New("invalid cached wallet receipt")
	}
	return rec, nil
}

// ListCachedWalletHistory returns persisted confirmed/failed on-chain transaction records from SQLite tx_cache without making RPC calls.
func (s *Service) ListCachedWalletHistory(ctx context.Context, walletID string, limit int) ([]OnchainTxRecord, error) {
	if s == nil {
		return []OnchainTxRecord{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	closed := s.closed
	db := s.db
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if closed || db == nil || strings.TrimSpace(w.PublicKey) == "" {
		return []OnchainTxRecord{}, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT signature, record_json FROM tx_cache WHERE owner_pubkey = ? ORDER BY cached_at DESC, rowid DESC LIMIT ?`, strings.TrimSpace(w.PublicKey), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]OnchainTxRecord, 0, 32)
	for rows.Next() {
		var sig, raw string
		if err := rows.Scan(&sig, &raw); err != nil {
			return nil, err
		}
		rec, err := decodeCachedTx(raw, sig)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) savePersistedTxCache(ownerPubkey string, rec OnchainTxRecord) {
	if s == nil || s.rpcCacheBlocked.Load() || strings.TrimSpace(ownerPubkey) == "" || strings.TrimSpace(rec.Signature) == "" {
		return
	}
	if rec.Status != "confirmed" && rec.Status != "failed" {
		return
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	s.mu.Lock()
	closed := s.closed
	db := s.db
	s.mu.Unlock()
	if closed || db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	nowSec := s.now().UTC().Unix()
	if _, err := db.ExecContext(ctx, `INSERT OR REPLACE INTO tx_cache (owner_pubkey, signature, record_json, cached_at) VALUES (?, ?, ?, ?)`, strings.TrimSpace(ownerPubkey), strings.TrimSpace(rec.Signature), string(raw), nowSec); err != nil {
		return
	}
	if s.txCacheWrites.Add(1)%200 == 0 {
		const maxPersistedTxCacheRows = 10_000
		_, _ = db.ExecContext(ctx, `DELETE FROM tx_cache WHERE rowid IN (SELECT rowid FROM tx_cache ORDER BY cached_at DESC, rowid DESC LIMIT -1 OFFSET ?)`, maxPersistedTxCacheRows)
	}
}

// Sanity helper for tests / static checks so bytes.Equal stays imported cleanly.
var _ = bytes.Equal

func firstStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

// Same evidence for offline enrollment and daemon readiness. An unidentified
// transfer cannot be reconciled by starting a replacement signer.
const pendingTransactionsSQL = `SELECT
		EXISTS(SELECT 1 FROM ledger WHERE state IN ('reserved','broadcast','unknown'))
		OR EXISTS(SELECT 1 FROM evm_ledger WHERE ` + unresolvedEVM + `)
		OR EXISTS(` + orphanedTransfer + `)`

// CheckPaperSignerLedger requires the caller to hold the vault lock and
// verify a cold, checkpointed identity before reading immutable SQLite.
func CheckPaperSignerLedger(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", sqliteutil.FileURI(path, "mode=ro&immutable=1"))
	if err != nil {
		return err
	}
	defer db.Close()
	var pending bool
	if err = db.QueryRowContext(ctx, pendingTransactionsSQL).Scan(&pending); err != nil || pending {
		return errors.New("Paper enrollment requires reconciled signer evidence")
	}
	return nil
}
