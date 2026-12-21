package wenmining

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/miningcompat"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/manifests"
	_ "modernc.org/sqlite"
)

const MainnetGateMessage = "Mainnet WEN mining is strictly gated off until official Mainnet WEN mining program/mint IDs are published, signed manifest is verified active, BPF Loader ELF SHA-256 verified, and explicitly enabled by owner policy."

type postWriteFloor struct {
	slot      uint64
	expiresAt int64
}

const postWriteFloorTTLSec = int64(15)

// Engine manages WEN mining round telemetry, streak history, local/managed sessions,
// staking, saved strategies, candles, autonomous Self-Keeper, and Custody RoleMining execution.
type Engine struct {
	traffic              trafficMeter
	sweepCursor          uint64 // protected by keeperSweepMu
	dir                  string
	db                   *sql.DB
	custody              custody.Backend
	devnetRPC            string
	candleProvider       CandleProvider
	feedProvider         FeedProvider
	saltKey              []byte
	manifestURLs         []string
	embeddedManifest     []byte
	protocolStatsURLs    map[string][]string
	keeperInterval       time.Duration
	manifestSyncInterval time.Duration
	fixture              bool
	fixtureFunding       func(string) FundingQuote
	requireActivation    bool
	defaultDevnetProfile string
	priceRecorder        *MiningPriceRecorder
	miningRPCGate        custody.MiningRPCGate
	onRPCUsage           func(host, method string, credits int64)
	checkRPCQuota        func(host, method string) error
	resolveSolanaRPC     func(cluster string) (rawURL string, host string, ok bool)
	httpClient           *http.Client
	safeHTTPClient       *http.Client
	oracle               *OracleClient
	now                  func() time.Time

	taskShardMu sync.Mutex
	taskShards  map[taskShardKey]bool

	cacheMu                 sync.RWMutex
	globalCache             map[string]cachedGlobalSnapshot
	walletCache             map[string]cachedWalletOverlay
	progAuthCache           map[string]cachedProgramAuthority
	roundItemsCache         map[string]cachedRoundItems
	nilSlotTombstones       map[string]bool
	emptyDiscoverySlots     map[string]bool
	reclaimSkippedSlots     map[string]bool
	streakSyncAt            map[string]int64
	streakSyncSlot          map[string]uint64
	indexerCache            map[string]cachedIndexerPayload
	lpMarketCache           map[string]cachedLPMarket
	walletLedgerSyncAt      map[string]int64
	receiptReplayAt         map[string]int64
	fcodCache               map[string]cachedFcodState
	fcodBuybackCache        map[string]cachedFcodBuybacks
	fcodVerifiedBuybacks    map[string]bool
	revealedDepthCache      map[string]cachedRevealedDepth
	altCache                map[string][]string
	writeSlotFloor          map[string]postWriteFloor
	lastObservedSlot        map[string]uint64
	chainClockOffsetSec     atomic.Int64
	lastRPCHost             string
	lastUsingPublicFallback bool

	globalFlight        callFlight[rpcSnapshot]
	walletFlight        callFlight[cachedWalletOverlay]
	roundItemsFlight    callFlight[cachedRoundItems]
	indexerFlight       callFlight[cachedIndexerPayload]
	fcodFlight          callFlight[FcodStakingState]
	fcodBuybackFlight   callFlight[cachedFcodBuybacks]
	lpMarketFlight      callFlight[*LPMarketStats]
	revealedDepthFlight callFlight[cachedRevealedDepth]
	oracleWarmFlight    callFlight[OracleClusterStatus]
	streakSyncFlight    callFlight[struct{}]

	settingsMu     sync.RWMutex
	settingsCache  map[string]string
	settingsLoaded bool

	bgSyncMu     sync.Mutex
	bgSyncCtx    context.Context
	bgSyncCancel context.CancelFunc
	bgSyncWG     sync.WaitGroup
	historyBusy  bool
	claimSlots   map[string]uint64 // guarded by cacheMu, disposable on restart
	// Protected by bgSyncMu. Coalesce claim/close events across all QA wallets.
	historyStartedSlot uint64
	recentHistory      historySweep

	keeperSweepMu       sync.Mutex
	keeperMu            sync.Mutex
	keeperStarted       bool
	keeperBaseCtx       context.Context
	keeperStop          context.CancelFunc
	keeperWG            sync.WaitGroup
	keeperWakeCh        chan struct{}
	lastKeeperStatus    SelfKeeperStatus
	lastManifestSync    int64
	lastManifestSource  string
	lastSyncErr         string
	emittedEvents       map[string]int64
	lastSweepCheckAt    map[string]int64
	keeperErrStreak     int
	keeperRuntimePaused bool
	keeperNeedsCadence  bool
	keeperFailBackoff   map[string]keeperOpBackoff
	keeperVolState      map[string]VolatilityRegimeState

	wsMu                sync.Mutex
	wsGen               uint64
	wsCancels           map[string]wsWatcherHandle
	wsHealthyUntil      map[string]int64
	wsDebounceTimers    map[string]*time.Timer
	wsDebounceFirstAt   map[string]time.Time
	wsLastInvalidatedAt map[string]time.Time
	wsWG                sync.WaitGroup

	newsMu    sync.Mutex
	newsShock *NewsShockState

	mu     sync.RWMutex
	subs   map[chan MiningEvent]struct{}
	closed bool

	inFlightTx atomic.Int32
}

func (e *Engine) trackInFlightTx() func() {
	if e == nil {
		return func() {}
	}
	e.inFlightTx.Add(1)
	return func() {
		e.inFlightTx.Add(-1)
	}
}

// HasInFlightExecution reports whether any WEN mining transaction (commit, reveal,
// claim, staking, rent close, or autonomous SelfKeeper/task action) is currently executing.
func (e *Engine) HasInFlightExecution() bool {
	if e == nil {
		return false
	}
	return e.inFlightTx.Load() > 0
}

func (e *Engine) executeNativeReview(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
	defer e.trackInFlightTx()()
	return e.custody.ExecuteNativeReview(custody.WithMiningRPC(ctx, e.miningRPCGate), walletID, reviewID, actor)
}

type wsWatcherHandle struct {
	gen    uint64
	cancel context.CancelFunc
}

// MiningEvent is fanned out to WebSocket "mining" listeners and the Tasks Engine event bus.
type MiningEvent struct {
	Gap          bool   `json:"gap,omitempty"` // This subscriber lost earlier updates. Reload durable state.
	Event        string `json:"event"`         // round.opened | round.reveal_window | round.settled | stake.matured | manifest.updated | round.updated | commit.submitted | reveal.submitted | claim.submitted | stake.updated | session.updated
	Cluster      string `json:"cluster"`
	RoundSlot    uint64 `json:"roundSlot,omitempty"`
	SessionID    string `json:"sessionId,omitempty"`
	Participated bool   `json:"participated,omitempty"`
	Timestamp    int64  `json:"timestamp"`
}

// Check the live signer again on each admission. The signer may have
// restarted independently since the keeper booted. Recovery remains available.
func (e *Engine) CheckAutomation(ctx context.Context) error {
	if e.custody == nil {
		return errors.New("mining signer unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	status, err := e.custody.SecurityStatus(ctx)
	if err != nil {
		return errors.New("cannot verify mining signer, check the signer service")
	}
	return status.MiningCompatibility.Check()
}

func NewEngine(cfg Config) (*Engine, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, errors.New("wenmining DataDir required")
	}
	dir := filepath.Join(cfg.DataDir, "mining")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "mining.sqlite")
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousFull,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, err
	}
	if err := miningcompat.CheckSchema(context.Background(), db, miningcompat.MiningSchema); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	if err := migrateLegacyMiningTables(db); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	schema := `
CREATE TABLE IF NOT EXISTS mining_execution_receipts (
 cluster TEXT NOT NULL, program_id TEXT NOT NULL, ledger_id TEXT NOT NULL,
 wallet_id TEXT NOT NULL, wallet_pubkey TEXT NOT NULL, signature TEXT NOT NULL,
 payload_json TEXT, retry_after INTEGER NOT NULL DEFAULT 0, last_account TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(cluster,program_id,ledger_id,wallet_id,wallet_pubkey,signature)
);
CREATE TABLE IF NOT EXISTS mining_sessions (
	id TEXT PRIMARY KEY,
	wallet_id TEXT NOT NULL,
	wallet_handle TEXT NOT NULL,
	cluster TEXT NOT NULL,
	strategy_id TEXT NOT NULL,
	mode TEXT NOT NULL,
	status TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mining_streak (
	round_slot INTEGER PRIMARY KEY,
	winning_range INTEGER NOT NULL,
	code TEXT NOT NULL,
	move_bps INTEGER NOT NULL,
	pool_sol REAL NOT NULL,
	user_staked INTEGER NOT NULL DEFAULT 0,
	user_won INTEGER NOT NULL DEFAULT 0,
	sat_reward REAL NOT NULL DEFAULT 0,
	settled_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mining_settled_rounds (
	cluster TEXT NOT NULL,
	program_id TEXT NOT NULL,
	ledger_id TEXT NOT NULL,
	round_slot INTEGER NOT NULL,
	stage INTEGER NOT NULL DEFAULT 0,
	start_sec INTEGER NOT NULL DEFAULT 0,
	settled_at INTEGER NOT NULL DEFAULT 0,
	winning_range INTEGER NOT NULL DEFAULT -1,
	move_bps INTEGER NOT NULL DEFAULT 0,
	pool_sol REAL NOT NULL DEFAULT 0,
	exact_win_stake_sol REAL NOT NULL DEFAULT 0,
	miner_sat REAL NOT NULL DEFAULT 0,
	miner_btc REAL NOT NULL DEFAULT 0,
	total_credit_weight TEXT NOT NULL DEFAULT '',
	payload_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (cluster, program_id, ledger_id, round_slot)
);
CREATE INDEX IF NOT EXISTS idx_mining_settled_rounds_lookup
	ON mining_settled_rounds (cluster, program_id, ledger_id, round_slot DESC);
CREATE INDEX IF NOT EXISTS idx_mining_settled_rounds_settled_at
	ON mining_settled_rounds (cluster, program_id, ledger_id, stage, settled_at DESC);
CREATE TABLE IF NOT EXISTS mining_saved_strategies (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	description TEXT NOT NULL,
	mode TEXT NOT NULL,
	buckets_json TEXT NOT NULL,
	curve_json TEXT NOT NULL,
	source TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mining_entries (
	id TEXT PRIMARY KEY,
	wallet_id TEXT NOT NULL,
	cluster TEXT NOT NULL,
	round_slot INTEGER NOT NULL,
	shard_id INTEGER NOT NULL DEFAULT 0,
	page INTEGER NOT NULL DEFAULT 0,
	entry_row INTEGER NOT NULL DEFAULT 0,
	kind TEXT NOT NULL,
	selection INTEGER,
	strategy_id TEXT NOT NULL DEFAULT '',
	amount_sol REAL NOT NULL DEFAULT 0,
	amount_sat REAL NOT NULL DEFAULT 0,
	amount_btc REAL NOT NULL DEFAULT 0,
	salt_hex TEXT NOT NULL DEFAULT '',
	nonce INTEGER NOT NULL DEFAULT 0,
	revealed INTEGER NOT NULL DEFAULT 0,
	nonce_closed INTEGER NOT NULL DEFAULT 0,
	sol_claimed INTEGER NOT NULL DEFAULT 0,
	sat_claimed INTEGER NOT NULL DEFAULT 0,
	btc_claimed INTEGER NOT NULL DEFAULT 0,
	sol_escape INTEGER NOT NULL DEFAULT 0,
	tx_signature TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mining_pending_commits (
	review_id TEXT PRIMARY KEY,
	wallet_id TEXT NOT NULL,
	cluster TEXT NOT NULL,
	round_slot INTEGER NOT NULL,
	shard_id INTEGER NOT NULL,
	page INTEGER NOT NULL,
	entry_row INTEGER NOT NULL,
	nonce INTEGER NOT NULL,
	selection INTEGER NOT NULL,
	strategy_id TEXT NOT NULL DEFAULT '',
	amount_sol REAL NOT NULL DEFAULT 0,
	salt_hex TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mining_wallet_ledger (
	cluster TEXT NOT NULL,
	program_id TEXT NOT NULL,
	ledger_id TEXT NOT NULL,
	wallet_pubkey TEXT NOT NULL,
	round_slot INTEGER NOT NULL,
	start_sec INTEGER NOT NULL DEFAULT 0,
	payload_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (cluster, program_id, ledger_id, wallet_pubkey, round_slot)
);
CREATE INDEX IF NOT EXISTS idx_mining_wallet_ledger_lookup
	ON mining_wallet_ledger (cluster, program_id, ledger_id, wallet_pubkey, round_slot DESC);
CREATE INDEX IF NOT EXISTS idx_mining_receipts_pending ON mining_entries(wallet_id,cluster,tx_signature)
 WHERE status IN ('broadcast','unknown','broadcasting') AND tx_signature<>'';
CREATE INDEX IF NOT EXISTS idx_mining_archive_commits ON mining_entries(wallet_id,cluster,round_slot DESC)
 WHERE kind='commit' AND status!='failed';
CREATE INDEX IF NOT EXISTS idx_mining_entries_wallet_round_kind
	ON mining_entries (wallet_id, round_slot, kind, revealed);
CREATE INDEX IF NOT EXISTS idx_mining_entries_cluster_round
	ON mining_entries (cluster, round_slot);
CREATE INDEX IF NOT EXISTS idx_mining_entries_wallet_cluster_created
	ON mining_entries (wallet_id, cluster, kind, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_mining_sessions_status_cluster
	ON mining_sessions (status, cluster);
CREATE TABLE IF NOT EXISTS mining_journal_notes (
	cluster TEXT NOT NULL,
	wallet_id TEXT NOT NULL,
	round_slot INTEGER NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '[]',
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (cluster, wallet_id, round_slot)
);
CREATE TABLE IF NOT EXISTS mining_settled_entries (
	cluster TEXT NOT NULL,
	program_id TEXT NOT NULL,
	ledger_id TEXT NOT NULL,
	wallet_id TEXT NOT NULL,
	round_slot INTEGER NOT NULL,
	shard_id INTEGER NOT NULL,
	page INTEGER NOT NULL,
	entry_row INTEGER NOT NULL,
	selection INTEGER NOT NULL DEFAULT 2,
	winning_range INTEGER NOT NULL DEFAULT -1,
	exact INTEGER NOT NULL DEFAULT 0,
	revealed INTEGER NOT NULL DEFAULT 0,
	is_bootstrap INTEGER NOT NULL DEFAULT 0,
	amount_lamports INTEGER NOT NULL DEFAULT 0,
	sol_lamports INTEGER NOT NULL DEFAULT 0,
	sat_awarded_atoms INTEGER NOT NULL DEFAULT 0,
	sat_claimed_atoms INTEGER NOT NULL DEFAULT 0,
	btc_awarded_atoms INTEGER NOT NULL DEFAULT 0,
	escape_sol_lamports INTEGER NOT NULL DEFAULT 0,
	nonce INTEGER NOT NULL DEFAULT 0,
	session_ref INTEGER NOT NULL DEFAULT 0,
	return_to_budget INTEGER NOT NULL DEFAULT 0,
	has_lp_contribution INTEGER NOT NULL DEFAULT 0,
	lp_reclaimed INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (cluster, program_id, ledger_id, wallet_id, round_slot, shard_id, page, entry_row)
);
CREATE INDEX IF NOT EXISTS idx_mining_settled_entries_wallet
	ON mining_settled_entries (cluster, program_id, ledger_id, wallet_id, round_slot DESC);
CREATE TABLE IF NOT EXISTS fcod_verified_buybacks (
	cluster TEXT NOT NULL,
	program_id TEXT NOT NULL,
	tx_signature TEXT NOT NULL,
	verified INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (cluster, program_id, tx_signature)
);
CREATE TABLE IF NOT EXISTS mining_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, ddl := range []string{
		`ALTER TABLE mining_entries ADD COLUMN mining_task_id TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_mining_task_commits ON mining_entries(mining_task_id,round_slot) WHERE mining_task_id<>''`,
		`ALTER TABLE mining_entries ADD COLUMN review_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mining_entries ADD COLUMN claim_complete_mask INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN auto_claim INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN nonce INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN revealed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN nonce_closed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN sat_claimed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN sol_escape INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_streak ADD COLUMN inner_bps INTEGER NOT NULL DEFAULT 5`,
		`ALTER TABLE mining_streak ADD COLUMN outer_bps INTEGER NOT NULL DEFAULT 20`,
		`ALTER TABLE mining_saved_strategies ADD COLUMN config_json TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE mining_settled_rounds ADD COLUMN winning_range INTEGER NOT NULL DEFAULT -1`,
		`ALTER TABLE mining_settled_rounds ADD COLUMN move_bps INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_settled_rounds ADD COLUMN pool_sol REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_settled_rounds ADD COLUMN exact_win_stake_sol REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_settled_rounds ADD COLUMN miner_sat REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_settled_rounds ADD COLUMN miner_btc REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_settled_rounds ADD COLUMN total_credit_weight TEXT NOT NULL DEFAULT ''`,
	} {
		if _, aErr := db.Exec(ddl); aErr != nil && !strings.Contains(strings.ToLower(aErr.Error()), "duplicate column") {
			_ = db.Close()
			return nil, aErr
		}
	}
	if err := miningcompat.MarkSchema(db, miningcompat.MiningSchema); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	_ = os.Chmod(dbPath, 0o600)
	kekSrc := cfg.KEKSource
	if kekSrc == nil {
		kekSrc = providersecrets.Native{}
	}
	saltKey, _, kErr := providersecrets.LoadOrCreateSealedKey(
		context.Background(),
		kekSrc,
		filepath.Join(dir, "salt-master.key"),
		"fased-wen-lv1x-salts:v1",
		false,
	)
	if kErr != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init commit salt key: %w", kErr)
	}
	nowFn := time.Now
	if fn, ok := cfg.Now.(func() time.Time); ok && fn != nil {
		nowFn = fn
	}
	safeHC := netguard.NewSafeClient(15*time.Second, netguard.Options{})
	hc := safeHC
	if customHC, ok := cfg.HTTPClient.(*http.Client); ok && customHC != nil {
		hc = customHC
	}
	rpcURL := strings.TrimSpace(cfg.DevnetRPCURL)
	if rpcURL == "" {
		rpcURL = strings.TrimSpace(os.Getenv("FASED_WEN_DEVNET_RPC_URL"))
	}
	if rpcURL == "" {
		rpcURL = "https://api.devnet.solana.com"
	}
	kInterval := cfg.KeeperInterval
	if kInterval <= 0 {
		kInterval = 10 * time.Second
	}
	mInterval := cfg.ManifestSyncInterval
	if mInterval <= 0 {
		mInterval = 6 * time.Hour
	}
	var pStatsURLs map[string][]string
	if len(cfg.ProtocolStatsURLs) > 0 {
		pStatsURLs = make(map[string][]string, len(cfg.ProtocolStatsURLs))
		for k, v := range cfg.ProtocolStatsURLs {
			pStatsURLs[normalizeCluster(k)] = append([]string(nil), v...)
		}
	}
	defaultProfile := strings.ToLower(strings.TrimSpace(cfg.DefaultDevnetProfile))
	if defaultProfile != DevnetProfileQA {
		defaultProfile = DevnetProfileRelease
	}
	pr, prErr := newMiningPriceRecorder(dir, db, cfg.FixtureMode, nowFn, hc, nil)
	if prErr != nil {
		_ = db.Close()
		clear(saltKey)
		return nil, fmt.Errorf("init price recorder: %w", prErr)
	}
	var embeddedManifest []byte
	if len(cfg.ManifestURLs) == 0 {
		embeddedManifest = manifests.WENLeanV1JSON
	}
	eng := &Engine{
		dir:                  dir,
		db:                   db,
		custody:              cfg.Custody,
		devnetRPC:            rpcURL,
		candleProvider:       cfg.CandleProvider,
		feedProvider:         cfg.FeedProvider,
		saltKey:              saltKey,
		manifestURLs:         append([]string(nil), cfg.ManifestURLs...),
		embeddedManifest:     embeddedManifest,
		protocolStatsURLs:    pStatsURLs,
		keeperInterval:       kInterval,
		manifestSyncInterval: mInterval,
		fixture:              cfg.FixtureMode,
		fixtureFunding:       cfg.FixtureFunding,
		requireActivation:    cfg.RequireActivation,
		defaultDevnetProfile: defaultProfile,
		priceRecorder:        pr,
		onRPCUsage:           cfg.OnRPCUsage,
		checkRPCQuota:        cfg.CheckRPCQuota,
		resolveSolanaRPC:     cfg.ResolveSolanaRPC,
		httpClient:           hc,
		safeHTTPClient:       safeHC,
		oracle:               NewOracleClient(hc, cfg.HTTPClient != nil, nowFn),
		now:                  nowFn,
		globalCache:          make(map[string]cachedGlobalSnapshot),
		walletCache:          make(map[string]cachedWalletOverlay),
		progAuthCache:        make(map[string]cachedProgramAuthority),
		roundItemsCache:      make(map[string]cachedRoundItems),
		nilSlotTombstones:    make(map[string]bool),
		emptyDiscoverySlots:  make(map[string]bool),
		reclaimSkippedSlots:  make(map[string]bool),
		streakSyncAt:         make(map[string]int64),
		streakSyncSlot:       make(map[string]uint64),
		indexerCache:         make(map[string]cachedIndexerPayload),
		lpMarketCache:        make(map[string]cachedLPMarket),
		walletLedgerSyncAt:   make(map[string]int64),
		receiptReplayAt:      make(map[string]int64),
		fcodCache:            make(map[string]cachedFcodState),
		fcodBuybackCache:     make(map[string]cachedFcodBuybacks),
		fcodVerifiedBuybacks: make(map[string]bool),
		revealedDepthCache:   make(map[string]cachedRevealedDepth),
		altCache:             make(map[string][]string),
		writeSlotFloor:       make(map[string]postWriteFloor),
		lastObservedSlot:     make(map[string]uint64),
		wsCancels:            make(map[string]wsWatcherHandle),
		wsHealthyUntil:       make(map[string]int64),
		wsDebounceTimers:     make(map[string]*time.Timer),
		wsDebounceFirstAt:    make(map[string]time.Time),
		wsLastInvalidatedAt:  make(map[string]time.Time),
		keeperWakeCh:         make(chan struct{}, 1),
		emittedEvents:        make(map[string]int64),
		lastSweepCheckAt:     make(map[string]int64),
		keeperFailBackoff:    make(map[string]keeperOpBackoff),
		keeperVolState:       make(map[string]VolatilityRegimeState),
		settingsCache:        make(map[string]string),
		subs:                 make(map[chan MiningEvent]struct{}),
	}
	eng.traffic.counts.Since = nowFn().Unix()
	eng.miningRPCGate = eng.traffic.observeSigner(cfg.MiningRPCGate)
	eng.bgSyncCtx, eng.bgSyncCancel = context.WithCancel(context.Background())
	initEnabled := !cfg.RequireActivation
	if cfg.RequireActivation && !cfg.FixtureMode {
		// Preserve active live mining on upgrade if unrevealed commits or running sessions exist.
		var liveCnt int
		_ = db.QueryRow(`SELECT (SELECT COUNT(1) FROM mining_sessions WHERE status IN ('active','paused')) + (SELECT COUNT(1) FROM mining_entries WHERE kind = 'commit' AND revealed = 0)`).Scan(&liveCnt)
		if liveCnt > 0 {
			initEnabled = true
		}
	}
	enabledStr := "false"
	if initEnabled {
		enabledStr = "true"
	}
	_ = eng.seedSettingIfMissing(context.Background(), settingMiningEnabled, enabledStr)
	_ = eng.seedSettingIfMissing(context.Background(), settingSelfKeeperEnabled, enabledStr)
	_ = eng.seedSettingIfMissing(context.Background(), settingMiningStopping, "false")
	_ = eng.seedSettingIfMissing(context.Background(), settingDevnetProfile, defaultProfile)
	eng.hydrateSettingsCache()
	if eng.fixture {
		eng.seedInitialStreakIfEmpty(context.Background())
		if eng.IsMiningEnabled() {
			eng.priceRecorder.Start(context.Background())
		}
	}
	return eng, nil
}

func (e *Engine) Close() error {
	e.StopKeeper()
	e.stopWSWatcher()
	e.stopBackgroundSync()
	if e.priceRecorder != nil {
		_ = e.priceRecorder.Close()
	}
	e.mu.Lock()
	e.closed = true
	for ch := range e.subs {
		close(ch)
		delete(e.subs, ch)
	}
	e.mu.Unlock()
	if e.httpClient != nil {
		e.httpClient.CloseIdleConnections()
	}
	if e.safeHTTPClient != nil && e.safeHTTPClient != e.httpClient {
		e.safeHTTPClient.CloseIdleConnections()
	}
	if e.saltKey != nil {
		clear(e.saltKey)
		e.saltKey = nil
	}
	if e.db != nil {
		sqliteutil.UnregisterDB(e.db)
		return e.db.Close()
	}
	return nil
}

func (e *Engine) Subscribe() (<-chan MiningEvent, func()) {
	ch := make(chan MiningEvent, 32)
	e.mu.Lock()
	if e.closed {
		close(ch)
		e.mu.Unlock()
		return ch, func() {}
	}
	e.subs[ch] = struct{}{}
	e.mu.Unlock()
	return ch, func() {
		e.mu.Lock()
		if _, ok := e.subs[ch]; ok {
			delete(e.subs, ch)
			close(ch)
		}
		e.mu.Unlock()
	}
}

func (e *Engine) publish(ev MiningEvent) {
	if ev.Timestamp == 0 {
		ev.Timestamp = e.now().UTC().Unix()
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	for ch := range e.subs {
		select {
		case ch <- ev:
		default:
			latest := ev
			select {
			case <-ch:
				latest.Gap = true
			default:
			}
			select {
			case ch <- latest:
			default:
			}
		}
	}
}

func (e *Engine) seedInitialStreakIfEmpty(ctx context.Context) {
	var cnt int
	if e.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_streak`).Scan(&cnt) != nil || cnt > 0 {
		return
	}
	now := e.now().UTC().Unix()
	currentSlot := uint64(now / onchain.WENMiningRoundIntervalSec)
	pattern := []struct {
		r    uint8
		move int
		pool float64
	}{
		{2, 2, 1.85}, {3, 11, 2.40}, {1, -9, 2.10}, {2, -1, 1.95},
		{4, 24, 3.15}, {2, 3, 2.05}, {0, -23, 2.80}, {3, 14, 2.55},
		{2, 0, 1.75}, {1, -12, 2.25}, {2, 4, 1.90}, {3, 8, 2.30},
		{1, -7, 2.15}, {2, -3, 1.95}, {4, 29, 3.40}, {2, 1, 2.00},
		{3, 9, 2.20}, {1, -16, 2.50}, {0, -22, 2.95}, {2, 2, 1.85},
		{3, 15, 2.60}, {2, -2, 1.90}, {1, -8, 2.10}, {2, 1, 2.05},
	}
	for i, item := range pattern {
		slot := currentSlot - uint64(len(pattern)-i)
		settledAt := int64(slot+1) * onchain.WENMiningRoundIntervalSec
		_, _ = e.db.ExecContext(
			ctx,
			`INSERT OR IGNORE INTO mining_streak(round_slot, winning_range, code, move_bps, pool_sol, user_staked, user_won, sat_reward, settled_at) VALUES (?, ?, ?, ?, ?, 0, 0, 0, ?)`,
			int64(slot), int(item.r), BucketCodes[item.r], item.move, item.pool, settledAt,
		)
	}
}

// SetFeedProvider attaches or swaps the live USD FeedProvider after Engine construction.
func (e *Engine) SetFeedProvider(p FeedProvider) {
	e.mu.Lock()
	e.feedProvider = p
	e.mu.Unlock()
}

func (e *Engine) getFeedProvider() FeedProvider {
	e.mu.RLock()
	p := e.feedProvider
	e.mu.RUnlock()
	if p != nil {
		return p
	}
	if e.priceRecorder != nil && e.priceRecorder.IsRunning() {
		return e.priceRecorder
	}
	return nil
}

func (e *Engine) liveBTCPrices(ctx context.Context) (openPrice float64, markPrice float64, moveBps int, ok bool) {
	if e.fixture {
		return 0, 0, 0, false
	}
	if fp := e.getFeedProvider(); fp != nil {
		openP, markP, bps, stale, liveOK := fp.LiveQuote(ctx)
		if stale || !liveOK || openP <= 0 || markP <= 0 {
			return 0, 0, 0, false
		}
		return math.Round(openP*100) / 100, math.Round(markP*100) / 100, bps, true
	}
	if e.candleProvider == nil {
		return 0, 0, 0, false
	}
	bars, _, err := e.candleProvider(ctx, "10m", 2)
	if err != nil || len(bars) == 0 {
		bars, _, err = e.candleProvider(ctx, "1m", 10)
	}
	if err != nil || len(bars) == 0 {
		return 0, 0, 0, false
	}
	latest := bars[len(bars)-1]
	openP := latest.Open
	markP := latest.Close
	if openP <= 0 || markP <= 0 {
		return 0, 0, 0, false
	}
	bps := int(math.Round(((markP - openP) / openP) * 10000.0))
	return math.Round(openP*100) / 100, math.Round(markP*100) / 100, bps, true
}

// migrateLegacyMiningTables losslessly renames pre-rename mining tables when upgrading an existing mining.sqlite.
func migrateLegacyMiningTables(db *sql.DB) error {
	renames := [][2]string{
		{"lv1x_sessions", "mining_sessions"},
		{"lv1x_streak", "mining_streak"},
		{"lv1x_settled_rounds", "mining_settled_rounds"},
		{"lv1x_saved_strategies", "mining_saved_strategies"},
		{"lv1x_entries", "mining_entries"},
		{"lv1x_btc_bars", "mining_btc_bars"},
		{"lv1x_pending_commits", "mining_pending_commits"},
	}
	tableExists := func(name string) bool {
		var found string
		err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&found)
		return err == nil && found == name
	}
	for _, pair := range renames {
		oldName, newName := pair[0], pair[1]
		if tableExists(oldName) && !tableExists(newName) {
			if _, err := db.Exec(`ALTER TABLE ` + oldName + ` RENAME TO ` + newName); err != nil {
				return fmt.Errorf("migrate %s -> %s: %w", oldName, newName, err)
			}
		}
	}
	_, _ = db.Exec(`DROP INDEX IF EXISTS idx_lv1x_settled_rounds_lookup`)
	_, _ = db.Exec(`DROP INDEX IF EXISTS idx_lv1x_btc_bars_lookup`)
	return nil
}

// IsMainnetEnabled reports whether signed manifest + policy gates permit Mainnet WEN mining.
func (e *Engine) IsMainnetEnabled(ctx context.Context) bool {
	return e.resolveClusterBinding(ctx, "mainnet-beta").Enabled
}

func (e *Engine) Status(ctx context.Context, cluster string) (MiningStatus, error) {
	return e.StatusForWallet(ctx, cluster, "")
}

func (e *Engine) StatusForWallet(ctx context.Context, cluster, walletID string) (MiningStatus, error) {
	c := normalizeCluster(cluster)
	round := e.CurrentRound(ctx, c)
	binding := e.resolveClusterBinding(ctx, "mainnet-beta")
	enabled := binding.Enabled
	note := MainnetGateMessage
	verifiedWalletID := ""
	if c == "mainnet-beta" {
		enabled = enabled && binding.Manifest != nil && walletID != "" && round.ProgramID == binding.ProgramID && round.LedgerID == binding.LedgerID && e.custody.VerifyMiningWallet(custody.WithMiningRPC(ctx, e.miningRPCGate), walletID, binding.Manifest.PayloadSHA256)
		if enabled {
			note = ""
			verifiedWalletID = walletID
			round.BPFVerified = true
			round.DeployedSHA256 = binding.Manifest.Payload.Clusters[c].ExpectedELFSHA256
		}
	}
	oracleCached := e.oracle.CachedStatus(c)
	if oracleCached == nil && e.IsMiningEnabled() && !e.fixture {
		e.triggerBackgroundOracleWarm(c)
	}
	streak, err := e.ListStreakForWallet(ctx, 24, walletID)
	if err != nil {
		return MiningStatus{}, err
	}
	sessions, err := e.ListSessionsForWallet(ctx, walletID)
	if err != nil {
		return MiningStatus{}, err
	}
	saved, _ := e.ListSavedStrategies(ctx)
	life := e.GetLifecycleStatus(ctx, c, walletID)
	return MiningStatus{
		Cluster:             c,
		DevnetProfile:       e.DevnetProfile(),
		UsingPublicFallback: round.UsingPublicFallback || life.UsingPublicFallback,
		MainnetEnabled:      enabled,
		VerifiedWalletID:    verifiedWalletID,
		MainnetGateNote:     note,
		Lifecycle:           life,
		Round:               round,
		Oracle:              oracleCached,
		NewsShock:           e.ActiveNewsShock(),
		Streak:              streak,
		Presets:             BuiltInPresets(),
		SavedStrategies:     saved,
		Sessions:            sessions,
	}, nil
}

func (e *Engine) chainNowUnix() int64 {
	now := e.now().UTC().Unix()
	if e.fixture {
		return now
	}
	return now + e.chainClockOffsetSec.Load()
}

func (e *Engine) triggerBackgroundOracleWarm(cluster string) {
	c := normalizeCluster(cluster)
	baseCtx := e.longLivedCtx()
	go func() {
		_, _ = e.oracleWarmFlight.Do(c, func() (OracleClusterStatus, error) {
			wCtx, cancel := context.WithTimeout(baseCtx, 5*time.Second)
			defer cancel()
			return e.OracleStatus(wCtx, c), nil
		})
	}()
}

func (e *Engine) resolveOracleEndpoints(bind clusterBinding) []string {
	if bind.Manifest != nil {
		if cl, ok := bind.Manifest.Payload.Clusters[bind.Cluster]; ok && len(cl.OracleEndpoints) == 3 {
			return append([]string(nil), cl.OracleEndpoints...)
		}
	}
	return DefaultOracleEndpoints[:]
}

func (e *Engine) resolveOracleExpectedPubkeys(ctx context.Context, bind clusterBinding) []string {
	if bind.Manifest != nil {
		if cl, ok := bind.Manifest.Payload.Clusters[bind.Cluster]; ok && len(cl.OraclePubkeys) == 3 {
			return append([]string(nil), cl.OraclePubkeys...)
		}
	}
	if !e.fixture {
		snap := e.readGlobalOnlySnapshot(ctx, bind.Cluster)
		if snap.Runtime != nil && strings.TrimSpace(snap.Runtime.Recorders[0]) != "" {
			return append([]string(nil), snap.Runtime.Recorders[:]...)
		}
	}
	return nil
}

// OracleStatus probes the standalone 3-node WEN oracle cluster (/v1/oracle/info, 15s cached).
func (e *Engine) OracleStatus(ctx context.Context, cluster string) OracleClusterStatus {
	c := normalizeCluster(cluster)
	if e.oracle == nil {
		return OracleClusterStatus{Cluster: c, Total: 3, Endpoints: DefaultOracleEndpoints[:]}
	}
	bind := e.resolveClusterBinding(ctx, c)
	return e.oracle.FetchInfo(ctx, c, e.resolveOracleEndpoints(bind), e.resolveOracleExpectedPubkeys(ctx, bind)...)
}

func (e *Engine) PreviewCommit(ctx context.Context, req CommitRequest) CommitPreview {
	c := normalizeCluster(req.Cluster)
	round := e.CurrentRound(ctx, c)
	weights := BuiltInPresetWeights[CanonicalPresetID(req.StrategyID)]
	if req.BucketWeights != nil {
		weights = *req.BucketWeights
	} else if len(req.Curve) == CurveBarCount {
		weights = BucketsFromCurve(req.Curve)
	}
	dom := DominantBucket(weights)
	if req.Selection != nil && *req.Selection <= 4 {
		dom = *req.Selection
	}
	lamports := uint64(math.Round(req.AmountSOL * 1e9))
	if lamports < onchain.WENMiningMinCommitLamports {
		lamports = onchain.WENMiningMinCommitLamports
	}
	prev := CommitPreview{
		Cluster:        c,
		RoundSlot:      round.RoundSlot,
		AmountSOL:      float64(lamports) / 1e9,
		AmountLamports: lamports,
		DominantBucket: dom,
		DominantCode:   BucketCodes[dom],
		BucketWeights:  weights,
		ExpectedEVMult: ExpectedEVMultiple(weights, round.Buckets),
	}
	if c == "mainnet-beta" && !e.IsMainnetEnabled(ctx) {
		prev.MainnetBlocked = true
		prev.MainnetReason = MainnetGateMessage
	}
	return prev
}
func normalizeCluster(raw string) string {
	c := strings.ToLower(strings.TrimSpace(raw))
	if c == "mainnet" || c == "mainnet-beta" {
		return "mainnet-beta"
	}
	return "devnet"
}

func normalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto", "bounded_auto":
		return "auto"
	case "semi_auto", "semi-auto":
		return "semi_auto"
	default:
		return "manual"
	}
}

// IsAutoSessionMode reports whether raw resolves to autonomous Self-Keeper session dispatch.
func IsAutoSessionMode(raw string) bool {
	return normalizeMode(raw) == "auto"
}

func normalizeScheduleMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "choose", "cycle", "random":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "every"
	}
}

func normalizeStartMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "next", "plus2":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "now"
	}
}

func nonEmptyStr(a, fallback string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return fallback
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
