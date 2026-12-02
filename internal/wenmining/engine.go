package wenmining

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	_ "modernc.org/sqlite"
)

const MainnetGateMessage = "Mainnet WEN mining is strictly gated off until official Mainnet WEN mining program/mint IDs are published, signed manifest is verified active, BPF Loader ELF SHA-256 verified, and explicitly enabled by owner policy."

// Engine manages WEN mining round telemetry, streak history, local/managed sessions,
// staking, saved strategies, candles, autonomous Self-Keeper, and Custody RoleMining execution.
type Engine struct {
	dir                  string
	db                   *sql.DB
	custody              custody.Backend
	devnetRPC            string
	candleProvider       CandleProvider
	feedProvider         FeedProvider
	saltKey              []byte
	manifestURLs         []string
	protocolStatsURLs    map[string][]string
	keeperInterval       time.Duration
	manifestSyncInterval time.Duration
	fixture              bool
	onRPCUsage           func(host, method string, credits int64)
	httpClient           *http.Client
	now                  func() time.Time

	cacheMu            sync.RWMutex
	rpcCache           map[string]cachedRPCSnapshot
	globalCache        map[string]cachedGlobalSnapshot
	walletCache        map[string]cachedWalletOverlay
	progAuthCache      map[string]cachedProgramAuthority
	roundItemsCache    map[string]cachedRoundItems
	nilSlotTombstones  map[string]bool
	streakSyncAt       map[string]int64
	streakSyncSlot     map[string]uint64
	indexerCache       map[string]cachedIndexerPayload
	lpMarketCache      map[string]cachedLPMarket
	walletLedgerSyncAt map[string]int64
	fcodCache          map[string]cachedFcodState

	globalFlight     callFlight[rpcSnapshot]
	walletFlight     callFlight[cachedWalletOverlay]
	roundItemsFlight callFlight[[]ClaimableRoundItem]

	keeperMu            sync.Mutex
	keeperStarted       bool
	keeperStop          context.CancelFunc
	keeperWG            sync.WaitGroup
	keeperWakeCh        chan struct{}
	lastKeeperStatus    SelfKeeperStatus
	lastManifestSync    int64
	lastSyncErr         string
	emittedEvents       map[string]int64
	lastSweepCheckAt    map[string]int64
	keeperErrStreak     int
	keeperRuntimePaused bool
	keeperFailBackoff   map[string]keeperOpBackoff

	mu     sync.RWMutex
	subs   map[chan MiningEvent]struct{}
	closed bool
}

// MiningEvent is fanned out to WebSocket "mining" listeners and the Tasks Engine event bus.
type MiningEvent struct {
	Event     string `json:"event"` // round.opened | round.reveal_window | round.settled | stake.matured | manifest.updated | round.updated | commit.submitted | reveal.submitted | claim.submitted | stake.updated | session.updated
	Cluster   string `json:"cluster"`
	RoundSlot uint64 `json:"roundSlot,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Timestamp int64  `json:"timestamp"`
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
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrateLegacyMiningTables(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	schema := `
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
	payload_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (cluster, program_id, ledger_id, round_slot)
);
CREATE INDEX IF NOT EXISTS idx_mining_settled_rounds_lookup
	ON mining_settled_rounds (cluster, program_id, ledger_id, round_slot DESC);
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
CREATE TABLE IF NOT EXISTS mining_btc_bars (
	interval TEXT NOT NULL,
	ts_sec INTEGER NOT NULL,
	open REAL NOT NULL,
	high REAL NOT NULL,
	low REAL NOT NULL,
	close REAL NOT NULL,
	volume REAL NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (interval, ts_sec)
);
CREATE INDEX IF NOT EXISTS idx_mining_btc_bars_lookup
	ON mining_btc_bars (interval, ts_sec DESC);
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
CREATE TABLE IF NOT EXISTS mining_journal_notes (
	cluster TEXT NOT NULL,
	wallet_id TEXT NOT NULL,
	round_slot INTEGER NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	tags_json TEXT NOT NULL DEFAULT '[]',
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (cluster, wallet_id, round_slot)
);`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	for _, ddl := range []string{
		`ALTER TABLE mining_entries ADD COLUMN nonce INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN revealed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN nonce_closed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN sat_claimed INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_entries ADD COLUMN sol_escape INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE mining_streak ADD COLUMN inner_bps INTEGER NOT NULL DEFAULT 5`,
		`ALTER TABLE mining_streak ADD COLUMN outer_bps INTEGER NOT NULL DEFAULT 20`,
	} {
		if _, aErr := db.Exec(ddl); aErr != nil && !strings.Contains(strings.ToLower(aErr.Error()), "duplicate column") {
			_ = db.Close()
			return nil, aErr
		}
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
	hc := netguard.NewSafeClient(6*time.Second, netguard.Options{AllowLoopback: false})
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
	eng := &Engine{
		dir:                  dir,
		db:                   db,
		custody:              cfg.Custody,
		devnetRPC:            rpcURL,
		candleProvider:       cfg.CandleProvider,
		feedProvider:         cfg.FeedProvider,
		saltKey:              saltKey,
		manifestURLs:         append([]string(nil), cfg.ManifestURLs...),
		protocolStatsURLs:    pStatsURLs,
		keeperInterval:       kInterval,
		manifestSyncInterval: mInterval,
		fixture:              cfg.FixtureMode,
		onRPCUsage:           cfg.OnRPCUsage,
		httpClient:           hc,
		now:                  nowFn,
		rpcCache:             make(map[string]cachedRPCSnapshot),
		globalCache:          make(map[string]cachedGlobalSnapshot),
		walletCache:          make(map[string]cachedWalletOverlay),
		progAuthCache:        make(map[string]cachedProgramAuthority),
		roundItemsCache:      make(map[string]cachedRoundItems),
		nilSlotTombstones:    make(map[string]bool),
		streakSyncAt:         make(map[string]int64),
		streakSyncSlot:       make(map[string]uint64),
		indexerCache:         make(map[string]cachedIndexerPayload),
		lpMarketCache:        make(map[string]cachedLPMarket),
		walletLedgerSyncAt:   make(map[string]int64),
		fcodCache:            make(map[string]cachedFcodState),
		keeperWakeCh:         make(chan struct{}, 1),
		emittedEvents:        make(map[string]int64),
		lastSweepCheckAt:     make(map[string]int64),
		keeperFailBackoff:    make(map[string]keeperOpBackoff),
		subs:                 make(map[chan MiningEvent]struct{}),
	}
	if eng.fixture {
		eng.seedInitialStreakIfEmpty(context.Background())
	}
	return eng, nil
}

func (e *Engine) Close() error {
	e.StopKeeper()
	e.mu.Lock()
	e.closed = true
	for ch := range e.subs {
		close(ch)
		delete(e.subs, ch)
	}
	e.mu.Unlock()
	if e.saltKey != nil {
		clear(e.saltKey)
		e.saltKey = nil
	}
	if e.db != nil {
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
	return p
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

func (e *Engine) CurrentRound(ctx context.Context, cluster string) RoundTelemetry {
	c := normalizeCluster(cluster)
	snap := e.readSnapshot(ctx, c, "")
	return e.roundTelemetryFromSnapshot(ctx, c, snap)
}

func (e *Engine) roundTelemetryFromSnapshot(ctx context.Context, cluster string, snap rpcSnapshot) RoundTelemetry {
	c := normalizeCluster(cluster)
	now := e.now().UTC().Unix()
	prog := nonEmptyStr(snap.ProgramID, custody.EffectiveDevnetProgramID())
	ledger := nonEmptyStr(snap.LedgerID, custody.EffectiveDevnetLedgerID())
	slot := snap.RoundSlot
	endsAt := snap.EndsAt
	if endsAt == 0 {
		slot, endsAt = deriveWENMiningSlot(now, snap.Runtime)
	}
	rem := max(0, endsAt-now)

	phase := "commit"
	if rem <= 30 {
		phase = "locked"
	} else if rem <= 60 {
		phase = "reveal"
	}

	source := snap.Source
	if source == "" {
		source = "simulation"
	}
	bpfVerified := snap.ProgramLive && c == "devnet"

	openPrice := 0.0
	markPrice := 0.0
	moveBps := 0
	if e.fixture {
		openPrice = 94250.0
		markPrice = 94265.0
		moveBps = 2
	}
	if liveOpen, liveMark, liveBps, ok := e.liveBTCPrices(ctx); ok {
		openPrice = liveOpen
		markPrice = liveMark
		moveBps = liveBps
	}

	var crowdPool [5]float64
	modelProb := [5]float64{0.14, 0.22, 0.30, 0.21, 0.13}
	var totalPool float64
	var minerCount uint32
	innerBps := 5
	outerBps := 20
	var btcVaultSat uint64
	crowdHidden := !e.fixture
	if e.fixture {
		crowdPool = [5]float64{0.34, 0.58, 0.92, 0.64, 0.38}
		for _, p := range crowdPool {
			totalPool += p
		}
		minerCount = 18
		btcVaultSat = 125_000
	}

	if snap.Round != nil {
		// On-chain Round.ActiveStake is staked WENSAT atoms, NOT committed SOL!
		// Real committed SOL lives in AcceptedStake (summed across unmerged RoundShards)
		// or TotalStake once settlement scans complete (Stage >= 2).
		var poolLamports uint64
		if snap.Round.Stage >= 2 && snap.Round.TotalStake > 0 {
			poolLamports = snap.Round.TotalStake
			minerCount = snap.Round.Count
		} else {
			poolLamports = snap.Round.AcceptedStake
			minerCount = snap.Round.Count
			if snap.Round.ShardCount > 0 && len(snap.Shards) > 0 {
				for sid, sh := range snap.Shards {
					if sh == nil || sh.Merged {
						continue
					}
					if sid < 32 && (snap.Round.MergedShardsMask&(1<<sid)) != 0 {
						continue
					}
					poolLamports += sh.AcceptedStake
					minerCount += sh.Count
				}
			}
		}
		totalPool = float64(poolLamports) / 1e9
		if snap.Round.RangeInnerBps >= 4 {
			innerBps = int(snap.Round.RangeInnerBps)
		}
		if snap.Round.RangeOuterBps >= uint16(innerBps*2) {
			outerBps = int(snap.Round.RangeOuterBps)
		}
		if snap.Round.MinerBtcTotal > 0 {
			btcVaultSat = snap.Round.MinerBtcTotal
		}
	}

	bpfVerified = snap.ProgramLive && (c == "devnet" || snap.MainnetActive)
	deployedSHA := onchain.WENMiningDevnetELFSHA256
	if c == "mainnet-beta" {
		deployedSHA = onchain.WENMiningMainnetELFSHA256
	}

	var epoch int64
	if snap.Runtime != nil {
		epoch = snap.Runtime.Epoch
	}
	var liveRaceSlot uint64
	if slot > 0 {
		liveRaceSlot = slot - 1
	}
	liveRaceEndSec := endsAt
	liveRaceStartSec := endsAt - onchain.WENMiningRoundIntervalSec
	if liveRaceStartSec < 0 {
		liveRaceStartSec = 0
	}
	var liveOracleOpenUSD float64
	liveRaceInnerBps := innerBps
	liveRaceOuterBps := outerBps
	if snap.LiveRaceRound != nil {
		if snap.LiveRaceRound.Open != nil && *snap.LiveRaceRound.Open > 0 {
			liveOracleOpenUSD = float64(*snap.LiveRaceRound.Open) / 100.0
		}
		if snap.LiveRaceRound.RangeInnerBps >= 4 {
			liveRaceInnerBps = int(snap.LiveRaceRound.RangeInnerBps)
		}
		if snap.LiveRaceRound.RangeOuterBps >= uint16(liveRaceInnerBps*2) {
			liveRaceOuterBps = int(snap.LiveRaceRound.RangeOuterBps)
		}
		if liveOracleOpenUSD > 0 && markPrice > 0 {
			openPrice = liveOracleOpenUSD
			moveBps = int(math.Round(((markPrice - liveOracleOpenUSD) / liveOracleOpenUSD) * 10000.0))
		}
	}

	dynamicLabels := [5]string{
		fmt.Sprintf("Strong down (<-%dbps)", outerBps),
		fmt.Sprintf("Down (-%d..-%dbps)", outerBps, innerBps),
		fmt.Sprintf("Center (-%d..+%dbps)", innerBps, innerBps),
		fmt.Sprintf("Up (+%d..+%dbps)", innerBps, outerBps),
		fmt.Sprintf("Strong up (>+%dbps)", outerBps),
	}

	buckets := make([]RoundBucket, 5)
	for i := range 5 {
		share := 0.0
		ev := 0.0
		poolI := 0.0
		if !crowdHidden {
			poolI = crowdPool[i]
			share = poolI / maxFloat(totalPool, 1e-9)
			if share > 0 {
				ev = modelProb[i] / share
			}
		}
		buckets[i] = RoundBucket{
			Index:      uint8(i),
			Code:       BucketCodes[i],
			Label:      dynamicLabels[i],
			PoolSOL:    poolI,
			CrowdShare: share,
			ModelProb:  modelProb[i],
			EVMultiple: float64(int(ev*100)) / 100.0,
		}
	}

	roundAvailable := e.fixture || snap.Round != nil
	canOpenRound := false
	var publicOpenInSec int64
	if !e.fixture && snap.Round == nil && snap.Runtime != nil {
		rt := snap.Runtime
		nowSec := e.now().UTC().Unix()
		phaseOK := isOpenRoundPhaseEligible(rt, slot)
		latestOK := rt.Issuance.LatestSlot == nil || slot > *rt.Issuance.LatestSlot
		if !rt.Paused && phaseOK && rt.Epoch > 0 && latestOK {
			startSec := rt.Epoch + int64(slot)*onchain.WENMiningRoundIntervalSec
			cutSec := startSec - onchain.WENMiningRoundIntervalSec
			if nowSec < cutSec+onchain.WENMiningOpenRoundPublicDelaySec {
				publicOpenInSec = max(int64(1), cutSec+onchain.WENMiningOpenRoundPublicDelaySec-nowSec)
			} else if nowSec < cutSec+onchain.WENMiningOpenRoundWindowSec {
				canOpenRound = true
			}
		}
	}

	return RoundTelemetry{
		Cluster:           c,
		ProgramID:         prog,
		LedgerID:          ledger,
		Epoch:             epoch,
		RoundSlot:         slot,
		Phase:             phase,
		EndsAt:            endsAt,
		RemainingSec:      rem,
		LiveRaceSlot:      liveRaceSlot,
		LiveRaceStartSec:  liveRaceStartSec,
		LiveRaceEndSec:    liveRaceEndSec,
		LiveOracleOpenUSD: liveOracleOpenUSD,
		LiveRaceInnerBps:  liveRaceInnerBps,
		LiveRaceOuterBps:  liveRaceOuterBps,
		OpenPriceUSD:      openPrice,
		MarkPriceUSD:      markPrice,
		MoveBps:           moveBps,
		InnerBps:          innerBps,
		OuterBps:          outerBps,
		TotalPoolSOL:      totalPool,
		MinerCount:        minerCount,
		BTCVaultSat:       btcVaultSat,
		CrowdHidden:       crowdHidden,
		Buckets:           buckets,
		Source:            source,
		BPFVerified:       bpfVerified,
		DeployedSHA256:    deployedSHA,
		RoundAvailable:    roundAvailable,
		CanOpenRound:      canOpenRound,
		PublicOpenInSec:   publicOpenInSec,
	}
}

func (e *Engine) ListStreak(ctx context.Context, limit int) ([]StreakEntry, error) {
	return e.ListStreakForWallet(ctx, limit, "")
}

func (e *Engine) ListStreakForWallet(ctx context.Context, limit int, walletID string) ([]StreakEntry, error) {
	if limit <= 0 || limit > 48 {
		limit = 24
	}
	wid := strings.TrimSpace(walletID)
	walletSlots := map[uint64]bool{}
	walletSelections := map[uint64]map[uint8]bool{}
	if wid != "" {
		if wRows, wErr := e.db.QueryContext(ctx, `SELECT round_slot, COALESCE(selection, 255) FROM mining_entries WHERE wallet_id = ? AND kind = 'commit'`, wid); wErr == nil {
			for wRows.Next() {
				var sl uint64
				var sel uint8
				if wRows.Scan(&sl, &sel) == nil {
					walletSlots[sl] = true
					if sel <= 4 {
						if walletSelections[sl] == nil {
							walletSelections[sl] = map[uint8]bool{}
						}
						walletSelections[sl][sel] = true
					}
				}
			}
			_ = wRows.Close()
		}
	}
	rows, err := e.db.QueryContext(
		ctx,
		`SELECT round_slot, winning_range, code, move_bps, pool_sol, user_staked, user_won, sat_reward, settled_at, COALESCE(inner_bps, 5), COALESCE(outer_bps, 20) FROM mining_streak ORDER BY round_slot DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rev []StreakEntry
	for rows.Next() {
		var item StreakEntry
		var staked, won int
		if err := rows.Scan(&item.RoundSlot, &item.WinningRange, &item.Code, &item.MoveBps, &item.PoolSOL, &staked, &won, &item.SatReward, &item.SettledAt, &item.InnerBps, &item.OuterBps); err != nil {
			return nil, err
		}
		if wid != "" {
			item.UserStaked = walletSlots[item.RoundSlot]
			if sels := walletSelections[item.RoundSlot]; len(sels) > 0 {
				item.UserWon = sels[item.WinningRange]
			} else {
				item.UserWon = won == 1 && item.UserStaked
			}
		} else {
			item.UserStaked = staked == 1
			item.UserWon = won == 1
		}
		if item.InnerBps < 4 {
			item.InnerBps = 5
		}
		if item.OuterBps <= item.InnerBps {
			item.OuterBps = 20
		}
		rev = append(rev, item)
	}
	out := make([]StreakEntry, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out, rows.Err()
}

// ListSettledRounds loads full persisted on-chain settled round records for one (cluster, program, ledger),
// ordered newest-first by round_slot DESC.
func (e *Engine) ListSettledRounds(ctx context.Context, cluster, programID, ledgerID string, limit int) ([]LeaderboardRound, error) {
	if limit <= 0 || limit > 2000 {
		limit = 200
	}
	rows, err := e.db.QueryContext(
		ctx,
		`SELECT payload_json FROM mining_settled_rounds WHERE cluster = ? AND program_id = ? AND ledger_id = ? ORDER BY round_slot DESC LIMIT ?`,
		normalizeCluster(cluster), programID, ledgerID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LeaderboardRound, 0, min(limit, 144))
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var r LeaderboardRound
		if json.Unmarshal([]byte(raw), &r) == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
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
	if onchain.WENMiningMainnetProgramID != "" {
		return true
	}
	return e.resolveClusterBinding(ctx, "mainnet-beta").Enabled
}

func (e *Engine) Status(ctx context.Context, cluster string) (MiningStatus, error) {
	return e.StatusForWallet(ctx, cluster, "")
}

func (e *Engine) StatusForWallet(ctx context.Context, cluster, walletID string) (MiningStatus, error) {
	c := normalizeCluster(cluster)
	round := e.CurrentRound(ctx, c)
	streak, err := e.ListStreakForWallet(ctx, 24, walletID)
	if err != nil {
		return MiningStatus{}, err
	}
	sessions, err := e.ListSessionsForWallet(ctx, walletID)
	if err != nil {
		return MiningStatus{}, err
	}
	saved, _ := e.ListSavedStrategies(ctx)
	return MiningStatus{
		Cluster:         c,
		MainnetEnabled:  e.IsMainnetEnabled(ctx),
		MainnetGateNote: MainnetGateMessage,
		Round:           round,
		Streak:          streak,
		Presets:         BuiltInPresets(),
		SavedStrategies: saved,
		Sessions:        sessions,
	}, nil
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
	lamports := uint64(req.AmountSOL * 1e9)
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

func actorForAutonomous(auto bool, taskID string) string {
	if !auto {
		return "owner"
	}
	if clean := strings.TrimSpace(taskID); clean != "" {
		return "task:" + clean
	}
	return "mining-engine"
}

func (e *Engine) recordEntry(ctx context.Context, walletID, cluster string, slot uint64, shardID uint8, page uint32, row uint8, nonce uint64, revealed, solEscape bool, kind string, sel *uint8, strat string, sol, sat, btc float64, saltHex, sig, status string) {
	var b [6]byte
	_, _ = rand.Read(b[:])
	id := "ment-" + hex.EncodeToString(b[:])
	nowSec := e.now().UTC().Unix()
	var selVal any
	if sel != nil {
		selVal = int(*sel)
	}
	sealedSalt := ""
	if strings.TrimSpace(saltHex) != "" {
		var err error
		sealedSalt, err = e.sealSalt(walletID, cluster, slot, nonce, saltHex)
		if err != nil {
			// Never silently store unsealed plaintext salt hex on seal error.
			sealedSalt = ""
		}
	}
	revInt, escInt := 0, 0
	if revealed {
		revInt = 1
	}
	if solEscape {
		escInt = 1
	}
	_, _ = e.db.ExecContext(ctx, `
INSERT INTO mining_entries(id, wallet_id, cluster, round_slot, shard_id, page, entry_row, nonce, revealed, sol_escape, kind, selection, strategy_id, amount_sol, amount_sat, amount_btc, salt_hex, tx_signature, status, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, walletID, cluster, int64(slot), int(shardID), int(page), int(row), int64(nonce), revInt, escInt, kind, selVal, strat, sol, sat, btc, sealedSalt, sig, status, nowSec,
	)
}

func (e *Engine) ListEntries(ctx context.Context, walletID string, limit int) ([]EntryHistoryItem, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	query := `SELECT id, wallet_id, cluster, round_slot, kind, selection, strategy_id, amount_sol, amount_sat, amount_btc, tx_signature, status, created_at FROM mining_entries`
	var args []any
	if clean := strings.TrimSpace(walletID); clean != "" {
		query += ` WHERE wallet_id = ?`
		args = append(args, clean)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]EntryHistoryItem, 0)
	for rows.Next() {
		var item EntryHistoryItem
		var sel sql.NullInt64
		if err := rows.Scan(&item.ID, &item.WalletID, &item.Cluster, &item.RoundSlot, &item.Kind, &sel, &item.StrategyID, &item.AmountSOL, &item.AmountSAT, &item.AmountBTC, &item.TxSignature, &item.Status, &item.CreatedAt); err != nil {
			return nil, err
		}
		if sel.Valid && sel.Int64 >= 0 && sel.Int64 <= 4 {
			v := uint8(sel.Int64)
			item.Selection = &v
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (e *Engine) ListClaimableItems(ctx context.Context, walletID string) ([]ClaimableRoundItem, error) {
	return e.ListClaimableItemsForCluster(ctx, "devnet", walletID)
}

func (e *Engine) ListClaimableItemsForCluster(ctx context.Context, cluster, walletID string) ([]ClaimableRoundItem, error) {
	return e.listRoundItemsForCluster(ctx, cluster, walletID, false)
}

func (e *Engine) ListSettledItemsForCluster(ctx context.Context, cluster, walletID string) ([]ClaimableRoundItem, error) {
	return e.listRoundItemsForCluster(ctx, cluster, walletID, true)
}

func weightedShareU64(pool uint64, weight, totalWeight *big.Int) uint64 {
	if pool == 0 || weight == nil || totalWeight == nil || weight.Sign() <= 0 || totalWeight.Sign() <= 0 {
		return 0
	}
	num := new(big.Int).Mul(new(big.Int).SetUint64(pool), weight)
	q := new(big.Int).Div(num, totalWeight)
	if !q.IsUint64() {
		return pool
	}
	return q.Uint64()
}

func (e *Engine) listRoundItemsForCluster(ctx context.Context, cluster, walletID string, includeClaimed bool) ([]ClaimableRoundItem, error) {
	c := normalizeCluster(cluster)
	wid := strings.TrimSpace(walletID)
	nowSec := e.now().UTC().Unix()
	cacheKey := fmt.Sprintf("%s:%s:%t", c, wid, includeClaimed)
	if !e.fixture {
		e.cacheMu.RLock()
		hit, ok := e.roundItemsCache[cacheKey]
		e.cacheMu.RUnlock()
		if ok && nowSec >= hit.fetchedAt && nowSec-hit.fetchedAt < roundItemsCacheTTLSec {
			cp := make([]ClaimableRoundItem, len(hit.items))
			copy(cp, hit.items)
			return cp, nil
		}
		return e.roundItemsFlight.Do(cacheKey, func() ([]ClaimableRoundItem, error) {
			items, err := e.listRoundItemsForClusterUncached(ctx, c, wid, includeClaimed)
			if err != nil {
				return nil, err
			}
			cp := make([]ClaimableRoundItem, len(items))
			copy(cp, items)
			e.cacheMu.Lock()
			if len(e.roundItemsCache) > 128 {
				clear(e.roundItemsCache)
			}
			e.roundItemsCache[cacheKey] = cachedRoundItems{
				fetchedAt: e.now().UTC().Unix(),
				cluster:   c,
				walletID:  wid,
				items:     cp,
			}
			e.cacheMu.Unlock()
			return items, nil
		})
	}
	return e.listRoundItemsForClusterUncached(ctx, c, wid, includeClaimed)
}

func (e *Engine) listRoundItemsForClusterUncached(ctx context.Context, c, walletID string, includeClaimed bool) ([]ClaimableRoundItem, error) {
	query := `SELECT round_slot, shard_id, page, entry_row, nonce, COALESCE(selection, 2), amount_sol, revealed, sol_claimed, sat_claimed, btc_claimed, nonce_closed FROM mining_entries WHERE kind = 'commit' AND cluster = ?`
	args := []any{c}
	if clean := strings.TrimSpace(walletID); clean != "" {
		query += ` AND wallet_id = ?`
		args = append(args, clean)
	}
	if !includeClaimed {
		query += ` AND (sol_claimed = 0 OR sat_claimed = 0 OR btc_claimed = 0 OR nonce_closed = 0) ORDER BY round_slot DESC LIMIT 100`
	} else {
		query += ` ORDER BY round_slot DESC LIMIT 500`
	}
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type localCommitRow struct {
		slot       uint64
		shardID    uint8
		page       uint32
		entryRow   uint8
		nonce      uint64
		selection  uint8
		amountSOL  float64
		revealed   bool
		solClaimed bool
		satClaimed bool
		btcClaimed bool
		nonceClose bool
	}
	var locals []localCommitRow
	for rows.Next() {
		var r localCommitRow
		var rev, solC, satC, btcC, nc int
		if err := rows.Scan(&r.slot, &r.shardID, &r.page, &r.entryRow, &r.nonce, &r.selection, &r.amountSOL, &rev, &solC, &satC, &btcC, &nc); err != nil {
			return nil, err
		}
		r.revealed = rev == 1
		r.solClaimed = solC == 1
		r.satClaimed = satC == 1
		r.btcClaimed = btcC == 1
		r.nonceClose = nc == 1
		locals = append(locals, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if e.fixture {
		out := make([]ClaimableRoundItem, 0, len(locals))
		for _, r := range locals {
			mask := uint8(1 << (r.entryRow % 8))
			lamports := uint64(r.amountSOL * 0.90 * 1e9)
			satAwarded := uint64(r.amountSOL * 200.0 * 1e9)
			var satRemaining, satClaimedAmt uint64
			if r.satClaimed {
				satClaimedAmt = satAwarded
			} else {
				satRemaining = satAwarded
			}
			btcAwarded := uint64(r.amountSOL * 1200.0)
			var btcRemaining uint64
			if !r.btcClaimed {
				btcRemaining = btcAwarded
			}
			win := uint8(r.slot % 5)
			exact := r.selection == win
			if exact {
				lamports = uint64(r.amountSOL * 0.995 * 1e9)
			}
			winCopy := win
			out = append(out, ClaimableRoundItem{
				RoundSlot:       r.slot,
				ShardID:         r.shardID,
				Page:            r.page,
				EntryRow:        r.entryRow,
				EntriesMask:     mask,
				Selection:       r.selection,
				SelectionCod:    BucketCodes[r.selection%5],
				SolLamports:     lamports,
				SatAtoms:        satRemaining,
				VestedAtoms:     satRemaining,
				SatAwardedAtoms: satAwarded,
				SatClaimedAtoms: satClaimedAmt,
				BtcAtoms:        btcRemaining,
				BtcAwardedAtoms: btcAwarded,
				SolClaimed:      r.solClaimed,
				BtcClaimed:      r.btcClaimed,
				StakedSOL:       r.amountSOL,
				Nonce:           r.nonce,
				Revealed:        r.revealed,
				NonceClosed:     r.nonceClose,
				Exact:           exact,
				WinningRange:    &winCopy,
				IsBootstrap:     true,
			})
		}
		return out, nil
	}

	pub := e.resolveWalletPublicKey(ctx, walletID)
	if pub == "" || len(locals) == 0 {
		return []ClaimableRoundItem{}, nil
	}
	bind := e.resolveClusterBinding(ctx, c)
	nowSec := e.now().UTC().Unix()
	snap := e.readSnapshot(ctx, c, walletID)

	roundSet := make(map[uint64]string)
	pageSet := make(map[string]string)
	var fetchAddrs []string
	addAddr := func(a string) {
		if a != "" {
			fetchAddrs = append(fetchAddrs, a)
		}
	}
	pageKey := func(slot uint64, shard uint8, pg uint32) string {
		return fmt.Sprintf("%d:%d:%d", slot, shard, pg)
	}
	for _, r := range locals {
		rkAddr, rkErr := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, r.slot)
		if rkErr != nil {
			continue
		}
		if _, ok := roundSet[r.slot]; !ok {
			roundSet[r.slot] = rkAddr
			addAddr(rkAddr)
		}
		pk := pageKey(r.slot, r.shardID, r.page)
		if _, ok := pageSet[pk]; !ok {
			var pAddr string
			var pErr error
			if r.shardID == onchain.WENMiningUnshardedShardID {
				pAddr, pErr = onchain.WENMiningPagePDA(bind.ProgramID, rkAddr, r.page)
			} else {
				pAddr, pErr = onchain.WENMiningShardPagePDA(bind.ProgramID, rkAddr, r.shardID, r.page)
			}
			if pErr == nil && pAddr != "" {
				pageSet[pk] = pAddr
				addAddr(pAddr)
			}
		}
	}

	acctData := make(map[string][]byte, len(fetchAddrs))
	for start := 0; start < len(fetchAddrs); start += 100 {
		end := min(len(fetchAddrs), start+100)
		chunk := fetchAddrs[start:end]
		raws, _, _, fErr := e.fetchAccounts(ctx, c, walletID, chunk)
		if fErr != nil {
			continue
		}
		for i, a := range chunk {
			if i < len(raws) && len(raws[i]) > 0 {
				acctData[a] = raws[i]
			}
		}
	}

	roundsBySlot := make(map[uint64]onchain.WENMiningRoundAccount, len(roundSet))
	for slot, addr := range roundSet {
		if raw, ok := acctData[addr]; ok && len(raw) == onchain.WENMiningSpaceRound {
			if rk, dErr := onchain.DecodeWENMiningRound(raw); dErr == nil {
				roundsBySlot[slot] = rk
			}
		}
	}
	pagesByKey := make(map[string]onchain.WENMiningPageAccount, len(pageSet))
	for pk, addr := range pageSet {
		if raw, ok := acctData[addr]; ok && len(raw) == onchain.WENMiningSpacePage {
			if pg, dErr := onchain.DecodeWENMiningPage(raw); dErr == nil {
				pagesByKey[pk] = pg
			}
		}
	}

	out := make([]ClaimableRoundItem, 0, len(locals))
	for _, r := range locals {
		rk, hasRound := roundsBySlot[r.slot]
		if !hasRound || rk.Stage < 3 {
			continue
		}
		pg, hasPage := pagesByKey[pageKey(r.slot, r.shardID, r.page)]
		if !hasPage {
			continue
		}
		var matched *onchain.WENMiningPageRow
		var rowIdx uint8
		if int(r.entryRow) < len(pg.Rows) && pg.Rows[r.entryRow].Owner == pub && (r.nonce == 0 || pg.Rows[r.entryRow].Nonce == r.nonce) {
			matched = &pg.Rows[r.entryRow]
			rowIdx = r.entryRow
		} else {
			for j := range pg.Rows {
				if pg.Rows[j].Owner == pub && (r.nonce == 0 || pg.Rows[j].Nonce == r.nonce) {
					matched = &pg.Rows[j]
					rowIdx = uint8(j)
					break
				}
			}
		}
		if matched == nil {
			continue
		}
		solClaimed := matched.SolClaimed || r.solClaimed
		btcClaimed := matched.BtcClaimed || r.btcClaimed
		var satTotal uint64
		if matched.Sat > matched.SatClaimedAmount {
			satTotal = matched.Sat - matched.SatClaimedAmount
		}
		vestedAtoms := satTotal
		if rk.OriginalPhase == 0 && snap.Runtime != nil {
			vestedTotal := onchain.WENMiningVestedBootstrapSat(matched.Sat, snap.Runtime.Phase, snap.Runtime.GraduatedAt, nowSec, snap.Runtime.VestingDuration, snap.Runtime.TGEBps)
			if vestedTotal > matched.SatClaimedAmount {
				vestedAtoms = vestedTotal - matched.SatClaimedAmount
			} else {
				vestedAtoms = 0
			}
		}
		// Match on-chain Rust claims.rs:299, 327-352, 400-405, 527 strictly:
		// - Freeze grace window is round_start + 720 (600s round + 120s reveal) + 86_400 (24h).
		// - Frozen miner_btc_vault (SPL state byte 108 == 2) triggers frozen_vault_escape immediately.
		// - Escape SOL denominator is remaining_weight = credit_weight - miner_btc_allocated_weight.
		freezeGraceElapsed := (snap.Runtime != nil && snap.Runtime.Phase == 3) || (rk.Start > 0 && nowSec >= rk.Start+720+86_400)
		frozenVaultEscape := snap.MinerBTCVaultFrozen && rk.MinerBtcRemaining > 0
		allocWeightPos := rk.MinerBtcAllocatedWeight != nil && rk.MinerBtcAllocatedWeight.Sign() > 0
		timeoutOrDustEscape := rk.MinerBtcRemaining > 0 && rk.MinerBtcTotal == 0 && (freezeGraceElapsed || frozenVaultEscape || rk.MinerBtcRemaining < 10_000_000)
		solEscape := (rk.MinerBtcTotal == 0 && rk.MinerBtcRemaining > 0 && allocWeightPos) || timeoutOrDustEscape
		partialDualEscape := !solEscape && rk.MinerBtcTotal > 0 && rk.MinerBtcRemaining > 0 && (freezeGraceElapsed || frozenVaultEscape || allocWeightPos)

		entryWeight := new(big.Int).Mul(new(big.Int).SetUint64(matched.Amount), new(big.Int).SetUint64(uint64(matched.CreditPpm)))
		var btcAwarded uint64
		if !solEscape && (rk.MinerBtcRemaining == 0 || partialDualEscape) && rk.MinerBtcTotal > 0 && matched.CreditPpm > 0 {
			btcAwarded = weightedShareU64(rk.MinerBtcTotal, entryWeight, rk.CreditWeight)
		}
		var escapeSol uint64
		if (solEscape || partialDualEscape) && rk.MinerBtcRemaining > 0 && matched.CreditPpm > 0 {
			remainingWeight := new(big.Int)
			if rk.CreditWeight != nil {
				remainingWeight.Set(rk.CreditWeight)
			}
			if rk.MinerBtcAllocatedWeight != nil && rk.MinerBtcAllocatedWeight.Sign() > 0 {
				remainingWeight.Sub(remainingWeight, rk.MinerBtcAllocatedWeight)
			}
			if remainingWeight.Sign() <= 0 {
				remainingWeight = rk.CreditWeight
			}
			escapeSol = weightedShareU64(rk.MinerBtcRemaining, entryWeight, remainingWeight)
		}
		var btcAtoms uint64
		var unclaimedEscapeSol uint64
		if !btcClaimed {
			btcAtoms = btcAwarded
			unclaimedEscapeSol = escapeSol
		}
		solLamps := matched.Principal + matched.StakingRefund
		solDone := solClaimed || solLamps == 0
		btcDone := btcClaimed || rk.OriginalPhase == 0 || matched.CreditPpm == 0 || (rk.MinerBtcRemaining == 0 && btcAwarded == 0 && escapeSol == 0)
		satDone := satTotal == 0
		nonceDone := r.nonceClose || matched.Nonce == 0
		// Persist proven terminal completion flags back to SQLite so future sweeps skip settled/bootstrap rows with 0 RPC.
		if (solDone && !r.solClaimed) || (satDone && !r.satClaimed) || (btcDone && !r.btcClaimed) || (nonceDone && !r.nonceClose) {
			b2i := func(v bool) int {
				if v {
					return 1
				}
				return 0
			}
			_, _ = e.db.ExecContext(ctx, `
UPDATE mining_entries
SET sol_claimed = MAX(sol_claimed, ?),
    sat_claimed = MAX(sat_claimed, ?),
    btc_claimed = MAX(btc_claimed, ?),
    nonce_closed = MAX(nonce_closed, ?)
WHERE kind = 'commit' AND cluster = ? AND wallet_id = ? AND round_slot = ? AND shard_id = ? AND page = ? AND entry_row = ?`,
				b2i(solDone), b2i(satDone), b2i(btcDone), b2i(nonceDone),
				c, walletID, int64(r.slot), int(r.shardID), int(r.page), int(r.entryRow),
			)
		}
		if !includeClaimed && solDone && btcDone && vestedAtoms == 0 && nonceDone {
			continue
		}
		sel := r.selection
		if matched.Selection != nil && *matched.Selection <= 4 {
			sel = *matched.Selection
		}
		var winPtr *uint8
		if rk.Open != nil && rk.Close != nil && *rk.Open > 0 {
			inner := rk.RangeInnerBps
			outer := rk.RangeOuterBps
			if inner < 1 {
				inner = 5
			}
			if outer <= inner {
				outer = 20
			}
			if w, _, ok := onchain.WENMiningClassifyOpenClose(*rk.Open, *rk.Close, inner, outer); ok {
				wCopy := w
				winPtr = &wCopy
			}
		}
		out = append(out, ClaimableRoundItem{
			RoundSlot:         r.slot,
			ShardID:           r.shardID,
			Page:              r.page,
			EntryRow:          rowIdx,
			EntriesMask:       uint8(1 << (rowIdx % 8)),
			Selection:         sel,
			SelectionCod:      BucketCodes[sel%5],
			SolLamports:       solLamps,
			SatAtoms:          satTotal,
			VestedAtoms:       vestedAtoms,
			SatAwardedAtoms:   matched.Sat,
			SatClaimedAtoms:   matched.SatClaimedAmount,
			BtcAtoms:          btcAtoms,
			BtcAwardedAtoms:   btcAwarded,
			SolClaimed:        solClaimed,
			BtcClaimed:        btcClaimed,
			StakedSOL:         float64(matched.Amount) / 1e9,
			Nonce:             matched.Nonce,
			SolEscape:         solEscape,
			PartialDualEscape: partialDualEscape,
			EscapeSolLamports: unclaimedEscapeSol,
			Revealed:          matched.Selection != nil,
			NonceClosed:       r.nonceClose,
			Exact:             matched.Exact,
			WinningRange:      winPtr,
			IsBootstrap:       rk.OriginalPhase == 0,
		})
	}
	return out, nil
}

type commitLeg struct {
	Selection      uint8
	AmountLamports uint64
}

func computeCommitLegs(req CommitRequest, preview CommitPreview) []commitLeg {
	// Respect multi-bucket BucketWeights even if a caller also populates a default Selection;
	// only collapse to a single explicit Selection when BucketWeights is absent or single-bucket.
	multiBucket := false
	if req.BucketWeights != nil {
		nonZero := 0
		for _, w := range *req.BucketWeights {
			if w > 0 {
				nonZero++
			}
		}
		multiBucket = nonZero >= 2
	}
	if !multiBucket && req.Selection != nil && *req.Selection <= 4 {
		return []commitLeg{{Selection: *req.Selection, AmountLamports: preview.AmountLamports}}
	}
	weights := preview.BucketWeights
	if req.BucketWeights != nil {
		weights = *req.BucketWeights
	}
	total := preview.AmountLamports
	if total < 2*onchain.WENMiningMinCommitLamports {
		return []commitLeg{{Selection: preview.DominantBucket, AmountLamports: total}}
	}
	legs := make([]commitLeg, 0, 5)
	var allocated uint64
	maxWeightIdx := -1
	var maxWeight uint16
	for b := range uint8(5) {
		w := weights[b]
		if w == 0 {
			continue
		}
		amt := (total * uint64(w)) / 10_000
		if amt < onchain.WENMiningMinCommitLamports {
			continue
		}
		if maxWeightIdx == -1 || w > maxWeight {
			maxWeightIdx = len(legs)
			maxWeight = w
		}
		legs = append(legs, commitLeg{Selection: b, AmountLamports: amt})
		allocated += amt
	}
	if len(legs) == 0 {
		return []commitLeg{{Selection: preview.DominantBucket, AmountLamports: total}}
	}
	if total > allocated && maxWeightIdx >= 0 {
		legs[maxWeightIdx].AmountLamports += total - allocated
	}
	return legs
}

func selectBestCommitShard(rk *onchain.WENMiningRoundAccount, shards map[uint8]*onchain.WENMiningRoundShardAccount, reqShard uint8, explicit bool, legCount int) (uint8, uint32, error) {
	if rk == nil {
		return reqShard, 0, nil
	}
	if rk.ShardCount == 0 {
		maxUnshardedEntries := uint32(onchain.WENMiningMaxUnshardedPages * onchain.WENMiningPageEntries)
		if rk.Count+uint32(legCount) > maxUnshardedEntries {
			return onchain.WENMiningUnshardedShardID, rk.Count, fmt.Errorf("round is at capacity (%d/%d entries)", rk.Count, maxUnshardedEntries)
		}
		return onchain.WENMiningUnshardedShardID, rk.Count, nil
	}
	maxShardEntries := uint32(onchain.WENMiningMaxPagesPerShard * onchain.WENMiningPageEntries)
	if explicit || reqShard != 0 {
		sid := reqShard % rk.ShardCount
		var cnt uint32
		if sh := shards[sid]; sh != nil {
			cnt = sh.Count
		}
		if cnt+uint32(legCount) <= maxShardEntries {
			return sid, cnt, nil
		}
		if explicit {
			return sid, cnt, fmt.Errorf("shard %d is at capacity (%d/%d entries)", sid, cnt, maxShardEntries)
		}
	}
	// Prefer shards where all legs fit on the same 8-row page (single-tx RevealPageBatch)
	// with minimum load, breaking ties randomly across equally loaded shards.
	type cand struct {
		sid   uint8
		count uint32
		fits  bool
	}
	var cands []cand
	bestFits := false
	bestCount := uint32(math.MaxUint32)
	for sid := uint8(0); sid < rk.ShardCount; sid++ {
		var cnt uint32
		if sh := shards[sid]; sh != nil {
			cnt = sh.Count
		}
		if cnt+uint32(legCount) > maxShardEntries {
			continue
		}
		remOnPage := int(onchain.WENMiningPageEntries) - int(cnt%uint32(onchain.WENMiningPageEntries))
		fits := legCount <= remOnPage
		if (fits && !bestFits) || (fits == bestFits && cnt < bestCount) {
			bestFits = fits
			bestCount = cnt
			cands = cands[:0]
			cands = append(cands, cand{sid: sid, count: cnt, fits: fits})
		} else if fits == bestFits && cnt == bestCount {
			cands = append(cands, cand{sid: sid, count: cnt, fits: fits})
		}
	}
	if len(cands) == 0 {
		return 0, 0, fmt.Errorf("all %d shards in this round are at capacity (%d entries/shard)", rk.ShardCount, maxShardEntries)
	}
	pick := 0
	if len(cands) > 1 {
		var rb [1]byte
		_, _ = rand.Read(rb[:])
		pick = int(rb[0]) % len(cands)
	}
	return cands[pick].sid, cands[pick].count, nil
}

func isOpenRoundPhaseEligible(rt *onchain.WENMiningRuntimeAccount, roundSlot uint64) bool {
	if rt == nil {
		return false
	}
	if rt.Phase == 0 {
		return true
	}
	if rt.Phase == 1 {
		return rt.Issuance.BoostRetired && roundSlot >= rt.NormalFrom
	}
	return false
}

func isCommitPageCollisionErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "page") ||
		strings.Contains(msg, "simulation") ||
		strings.Contains(msg, "custom program error") ||
		strings.Contains(msg, "account")
}

// SubmitCommit prepares and (when owner/auto-authorized) executes a RoleMining WEN mining commit,
// splitting multi-bucket strategy distributions cleanly into per-bucket commits with sealed salts.
func formatUnopenedRoundWindowError(rt *onchain.WENMiningRuntimeAccount, roundSlot uint64, nowSec int64) error {
	if rt == nil || rt.Paused || !isOpenRoundPhaseEligible(rt, roundSlot) || rt.Epoch <= 0 {
		return nil
	}
	if rt.Issuance.LatestSlot != nil && roundSlot <= *rt.Issuance.LatestSlot {
		return nil
	}
	startSec := rt.Epoch + int64(roundSlot)*onchain.WENMiningRoundIntervalSec
	cutSec := startSec - onchain.WENMiningRoundIntervalSec
	if nowSec < cutSec+onchain.WENMiningOpenRoundPublicDelaySec {
		waitSec := max(int64(1), cutSec+onchain.WENMiningOpenRoundPublicDelaySec-nowSec)
		return fmt.Errorf("round #%d is opening on-chain — public entry opens in %ds", roundSlot, waitSec)
	}
	if nowSec >= cutSec+onchain.WENMiningOpenRoundWindowSec {
		nextOpenSec := max(int64(1), startSec-nowSec)
		return fmt.Errorf("round #%d was not opened on-chain during its 30s open window — next round #%d opens in %ds", roundSlot, roundSlot+1, nextOpenSec)
	}
	return nil
}

func (e *Engine) SubmitCommit(ctx context.Context, req CommitRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	round := e.CurrentRound(ctx, c)
	preview := e.PreviewCommit(ctx, req)
	legs := computeCommitLegs(req, preview)

	type pendingLegRecord struct {
		EntryIndex uint32  `json:"entryIndex"`
		Nonce      uint64  `json:"nonce"`
		Selection  uint8   `json:"selection"`
		AmountSOL  float64 `json:"amountSol"`
		SaltSealed string  `json:"saltSealed"`
	}

	if strings.TrimSpace(req.ReviewID) != "" {
		revID := strings.TrimSpace(req.ReviewID)
		rev, err := e.custody.GetReview(ctx, req.WalletID, revID)
		if err != nil {
			return custody.WalletReview{}, nil, err
		}
		if req.DryRunPreview {
			return rev, nil, nil
		}
		if !e.fixture && round.EndsAt > 0 && rev.MiningRoundSlot > 0 {
			nowSec := e.now().UTC().Unix()
			if rev.MiningRoundSlot < round.RoundSlot || (rev.MiningRoundSlot == round.RoundSlot && nowSec >= round.EndsAt-60) {
				return rev, nil, fmt.Errorf("round #%d entry window closed while confirming — start a fresh entry in round #%d", rev.MiningRoundSlot, rev.MiningRoundSlot+1)
			}
		}
		entry, execErr := e.custody.ExecuteNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
		if execErr != nil {
			return rev, nil, execErr
		}
		// Restore the exact sealed commit salt(s) & coordinates saved during DryRunPreview
		// so owner step-up commits are ALWAYS revealable (prevents 10% forfeiture).
		var pSlot, pNonce, pSel int64
		var pShard, pRow int
		var pPage uint32
		var pStrat, pSaltSealed string
		var pAmt float64
		if qErr := e.db.QueryRowContext(
			ctx,
			`SELECT round_slot, shard_id, page, entry_row, nonce, selection, strategy_id, amount_sol, salt_hex
			 FROM mining_pending_commits WHERE review_id = ? AND wallet_id = ?`,
			rev.ID, req.WalletID,
		).Scan(&pSlot, &pShard, &pPage, &pRow, &pNonce, &pSel, &pStrat, &pAmt, &pSaltSealed); qErr == nil && pSaltSealed != "" {
			_, _ = e.db.ExecContext(ctx, `DELETE FROM mining_pending_commits WHERE review_id = ?`, rev.ID)
			_, _ = e.db.ExecContext(ctx, `UPDATE mining_streak SET user_staked = 1 WHERE round_slot = ?`, pSlot)
			if strings.HasPrefix(pSaltSealed, "legs:") {
				var savedLegs []pendingLegRecord
				if jErr := json.Unmarshal([]byte(strings.TrimPrefix(pSaltSealed, "legs:")), &savedLegs); jErr == nil && len(savedLegs) > 0 {
					for _, sl := range savedLegs {
						plainSalt, _ := e.openSalt(req.WalletID, c, uint64(pSlot), sl.Nonce, sl.SaltSealed)
						sel := sl.Selection
						e.recordEntry(ctx, req.WalletID, c, uint64(pSlot), uint8(pShard), sl.EntryIndex/onchain.WENMiningPageEntries, uint8(sl.EntryIndex%onchain.WENMiningPageEntries), sl.Nonce, false, false, "commit", &sel, pStrat, sl.AmountSOL, 0, 0, plainSalt, entry.TxSignature, entry.State)
					}
				}
			} else {
				plainSalt, _ := e.openSalt(req.WalletID, c, uint64(pSlot), uint64(pNonce), pSaltSealed)
				sel := uint8(pSel)
				e.recordEntry(ctx, req.WalletID, c, uint64(pSlot), uint8(pShard), pPage, uint8(pRow), uint64(pNonce), false, false, "commit", &sel, pStrat, pAmt, 0, 0, plainSalt, entry.TxSignature, entry.State)
			}
		} else {
			_, _ = e.db.ExecContext(ctx, `UPDATE mining_streak SET user_staked = 1 WHERE round_slot = ?`, int64(round.RoundSlot))
			sel := preview.DominantBucket
			e.recordEntry(ctx, req.WalletID, c, round.RoundSlot, req.ShardID, 0, 0, req.Nonce, false, false, "commit", &sel, CanonicalPresetID(req.StrategyID), preview.AmountSOL, 0, 0, req.SaltHex, entry.TxSignature, entry.State)
		}
		if !e.fixture && entry.State == custody.LedgerBroadcast {
			_, _ = e.custody.ReconcileLedgerEntry(ctx, req.WalletID, entry.ID)
		}
		e.invalidateRPCCache(c)
		e.publish(MiningEvent{Event: "commit.submitted", Cluster: c, RoundSlot: round.RoundSlot})
		return rev, &entry, nil
	}

	if !e.fixture && round.EndsAt > 0 && e.now().UTC().Unix() >= round.EndsAt-60 {
		return custody.WalletReview{}, nil, fmt.Errorf("round #%d entry window closed (reveal phase active) — wait for round #%d", round.RoundSlot, round.RoundSlot+1)
	}

	// Read fresh non-cached Round + Shards before committing to pick least-loaded shard & accurate page index.
	var rk *onchain.WENMiningRoundAccount
	var shards map[uint8]*onchain.WENMiningRoundShardAccount
	var snap rpcSnapshot
	if !e.fixture {
		rk, shards = e.readFreshRoundAndShards(ctx, c, req.WalletID, round.ProgramID, round.LedgerID, round.RoundSlot)
	}
	if rk == nil {
		snap = e.readSnapshot(ctx, c, req.WalletID)
		rk = snap.Round
		shards = snap.Shards
	}
	shardID, baseEntryIndex, shardErr := selectBestCommitShard(rk, shards, req.ShardID, req.ExplicitShard, len(legs))
	if shardErr != nil {
		return custody.WalletReview{}, nil, shardErr
	}
	prependOpenRound := false
	govConfigAddr := ""
	var unopenedRoundErr error
	if !e.fixture && rk == nil && snap.Runtime != nil {
		rt := snap.Runtime
		nowSec := e.now().UTC().Unix()
		startSec := rt.Epoch + int64(round.RoundSlot)*onchain.WENMiningRoundIntervalSec
		cutSec := startSec - onchain.WENMiningRoundIntervalSec
		latestOK := rt.Issuance.LatestSlot == nil || round.RoundSlot > *rt.Issuance.LatestSlot
		if !rt.Paused && isOpenRoundPhaseEligible(rt, round.RoundSlot) && rt.Epoch > 0 && latestOK && nowSec >= cutSec+onchain.WENMiningOpenRoundPublicDelaySec && nowSec < cutSec+onchain.WENMiningOpenRoundWindowSec {
			prependOpenRound = true
			shardID = onchain.WENMiningUnshardedShardID
			baseEntryIndex = 0
			if rt.HasGovConfig {
				if addr, gErr := onchain.WENMiningGovernanceConfigPDA(round.ProgramID, round.LedgerID); gErr == nil {
					govConfigAddr = addr
				}
			}
		} else {
			unopenedRoundErr = formatUnopenedRoundWindowError(rt, round.RoundSlot, nowSec)
		}
	}

	baseNonce := req.Nonce
	if baseNonce == 0 {
		var maxNonce int64
		_ = e.db.QueryRowContext(
			ctx,
			`SELECT COALESCE(MAX(nonce), 0) FROM mining_entries WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND kind = 'commit'`,
			req.WalletID, c, int64(round.RoundSlot),
		).Scan(&maxNonce)
		baseNonce = uint64(maxNonce + 1)
	}

	// Generate cryptographically secure per-leg salts once so dry-run & execution share exact commitments.
	type preparedLeg struct {
		leg     commitLeg
		nonce   uint64
		saltHex string
	}
	prepLegs := make([]preparedLeg, 0, len(legs))
	var totalLamports uint64
	for idx, leg := range legs {
		nonce := baseNonce + uint64(idx)
		saltHex := ""
		if idx == 0 && len(legs) == 1 && strings.TrimSpace(req.SaltHex) != "" {
			saltHex = strings.TrimSpace(req.SaltHex)
		} else {
			var salt [32]byte
			_, _ = rand.Read(salt[:])
			saltHex = hex.EncodeToString(salt[:])
		}
		totalLamports += leg.AmountLamports
		prepLegs = append(prepLegs, preparedLeg{leg: leg, nonce: nonce, saltHex: saltHex})
	}

	prepareAndExecBatch := func(curBaseIdx uint32) (custody.WalletReview, *custody.LedgerEntry, error) {
		wmReq := &custody.WENMiningRequest{
			Cluster:              c,
			ProgramID:            round.ProgramID,
			LedgerID:             round.LedgerID,
			RoundSlot:            round.RoundSlot,
			ShardID:              shardID,
			EntryIndex:           curBaseIdx,
			Page:                 curBaseIdx / onchain.WENMiningPageEntries,
			EntryRow:             uint8(curBaseIdx % onchain.WENMiningPageEntries),
			Nonce:                prepLegs[0].nonce,
			Selection:            prepLegs[0].leg.Selection,
			AmountLamports:       totalLamports,
			SaltHex:              prepLegs[0].saltHex,
			PrependOpenRound:     prependOpenRound,
			GovernanceConfigAddr: govConfigAddr,
			StrategyID:           CanonicalPresetID(req.StrategyID),
		}
		if len(prepLegs) > 1 {
			wmReq.CommitItems = make([]custody.WENMiningCommitItem, 0, len(prepLegs))
			for idx, pl := range prepLegs {
				wmReq.CommitItems = append(wmReq.CommitItems, custody.WENMiningCommitItem{
					EntryIndex:     curBaseIdx + uint32(idx),
					Nonce:          pl.nonce,
					Selection:      pl.leg.Selection,
					AmountLamports: pl.leg.AmountLamports,
					SaltHex:        pl.saltHex,
				})
			}
		}
		rev, err := e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   custody.MiningOpCommit,
			AmountRaw:   totalLamports,
			IsBotOrAuto: req.Autonomous,
			Venue:       "wen-mining",
			WENMining:   wmReq,
		})
		if err != nil {
			if unopenedRoundErr != nil && strings.Contains(strings.ToLower(err.Error()), "simulation failed") {
				return custody.WalletReview{}, nil, unopenedRoundErr
			}
			return custody.WalletReview{}, nil, err
		}
		if !rev.SimulationOK && unopenedRoundErr != nil {
			return rev, nil, unopenedRoundErr
		}
		if req.DryRunPreview {
			// Seal and persist ALL leg salts keyed by reviewID so ONE owner step-up signs & reveals every range.
			nowSec := e.now().UTC().Unix()
			_, _ = e.db.ExecContext(ctx, `DELETE FROM mining_pending_commits WHERE created_at < ?`, nowSec-1800)
			var sealedPayload string
			if len(prepLegs) == 1 {
				sealedPayload, _ = e.sealSalt(req.WalletID, c, round.RoundSlot, prepLegs[0].nonce, prepLegs[0].saltHex)
			} else {
				recs := make([]pendingLegRecord, 0, len(prepLegs))
				for idx, pl := range prepLegs {
					s, sErr := e.sealSalt(req.WalletID, c, round.RoundSlot, pl.nonce, pl.saltHex)
					if sErr == nil && s != "" {
						recs = append(recs, pendingLegRecord{
							EntryIndex: curBaseIdx + uint32(idx),
							Nonce:      pl.nonce,
							Selection:  pl.leg.Selection,
							AmountSOL:  float64(pl.leg.AmountLamports) / 1e9,
							SaltSealed: s,
						})
					}
				}
				if rawLegs, mErr := json.Marshal(recs); mErr == nil {
					sealedPayload = "legs:" + string(rawLegs)
				}
			}
			if sealedPayload != "" {
				_, _ = e.db.ExecContext(
					ctx,
					`INSERT OR REPLACE INTO mining_pending_commits
					 (review_id, wallet_id, cluster, round_slot, shard_id, page, entry_row, nonce, selection, strategy_id, amount_sol, salt_hex, created_at)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					rev.ID, req.WalletID, c, int64(round.RoundSlot), int(shardID), int(curBaseIdx/onchain.WENMiningPageEntries),
					int(curBaseIdx%onchain.WENMiningPageEntries), int64(prepLegs[0].nonce), int(prepLegs[0].leg.Selection), CanonicalPresetID(req.StrategyID),
					float64(totalLamports)/1e9, sealedPayload, nowSec,
				)
			}
			return rev, nil, nil
		}
		entry, execErr := e.custody.ExecuteNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
		if execErr != nil {
			return rev, nil, execErr
		}
		return rev, &entry, nil
	}

	rev, entryPtr, stepErr := prepareAndExecBatch(baseEntryIndex)
	// Retry once on concurrent page-rollover collision by refreshing RoundShard.Count on-chain.
	if stepErr != nil && !req.DryRunPreview && !e.fixture && isCommitPageCollisionErr(stepErr) {
		if freshRk, freshShards := e.readFreshRoundAndShards(ctx, c, req.WalletID, round.ProgramID, round.LedgerID, round.RoundSlot); freshRk != nil {
			var refreshedIdx uint32
			if freshRk.ShardCount == 0 {
				refreshedIdx = freshRk.Count
			} else if sh := freshShards[shardID]; sh != nil {
				refreshedIdx = sh.Count
			}
			if refreshedIdx > baseEntryIndex {
				baseEntryIndex = refreshedIdx
				rev, entryPtr, stepErr = prepareAndExecBatch(baseEntryIndex)
			}
		}
	}
	if stepErr != nil {
		return rev, nil, stepErr
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	_, _ = e.db.ExecContext(ctx, `UPDATE mining_streak SET user_staked = 1 WHERE round_slot = ?`, int64(round.RoundSlot))
	for idx, pl := range prepLegs {
		entryIndex := baseEntryIndex + uint32(idx)
		sel := pl.leg.Selection
		e.recordEntry(ctx, req.WalletID, c, round.RoundSlot, shardID, entryIndex/onchain.WENMiningPageEntries, uint8(entryIndex%onchain.WENMiningPageEntries), pl.nonce, false, false, "commit", &sel, CanonicalPresetID(req.StrategyID), float64(pl.leg.AmountLamports)/1e9, 0, 0, pl.saltHex, entryPtr.TxSignature, entryPtr.State)
	}
	if !e.fixture && entryPtr.State == custody.LedgerBroadcast {
		_, _ = e.custody.ReconcileLedgerEntry(ctx, req.WalletID, entryPtr.ID)
	}
	e.invalidateRPCCache(c)
	e.publish(MiningEvent{Event: "commit.submitted", Cluster: c, RoundSlot: round.RoundSlot})
	return rev, entryPtr, nil
}

// SubmitReveal prepares and executes an WEN mining RevealBatch (7) or batched RevealPageBatch (37) transaction.
func (e *Engine) SubmitReveal(ctx context.Context, req RevealRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}

	items := req.Items
	if len(items) == 0 {
		items = []RevealItem{{
			EntryRow:  req.EntryRow,
			Selection: req.Selection,
			SaltHex:   req.SaltHex,
		}}
	}
	custItems := make([]custody.WENMiningRevealItem, len(items))
	for i, it := range items {
		custItems[i] = custody.WENMiningRevealItem{
			EntryRow:  it.EntryRow,
			Selection: it.Selection,
			SaltHex:   it.SaltHex,
		}
	}

	var rev custody.WalletReview
	var err error
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err = e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
	} else {
		rev, err = e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   custody.MiningOpReveal,
			IsBotOrAuto: req.Autonomous,
			Venue:       "wen-mining",
			WENMining: &custody.WENMiningRequest{
				Cluster:     c,
				ProgramID:   bind.ProgramID,
				LedgerID:    bind.LedgerID,
				RoundSlot:   req.RoundSlot,
				ShardID:     req.ShardID,
				Page:        req.Page,
				EntryRow:    items[0].EntryRow,
				Selection:   items[0].Selection,
				SaltHex:     items[0].SaltHex,
				RevealItems: custItems,
			},
		})
	}
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	entry, execErr := e.custody.ExecuteNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	if !e.fixture && entry.State == custody.LedgerBroadcast {
		e.reconcileWalletPending(ctx, req.WalletID)
		if recent, lErr := e.custody.ListLedgerEntries(ctx, req.WalletID, 12, 0, ""); lErr == nil {
			for _, rec := range recent {
				if rec.ID == entry.ID || (entry.TxSignature != "" && rec.TxSignature == entry.TxSignature) {
					entry = rec
					break
				}
			}
		}
	}
	confirmedReveal := entry.State == custody.LedgerConfirmed
	for _, it := range items {
		if confirmedReveal {
			_, _ = e.db.ExecContext(
				ctx,
				`UPDATE mining_entries SET revealed = 1
				 WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND shard_id = ? AND page = ? AND entry_row = ?`,
				req.WalletID, c, int64(req.RoundSlot), int(req.ShardID), int(req.Page), int(it.EntryRow),
			)
		}
		sel := it.Selection
		e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, req.ShardID, req.Page, it.EntryRow, 0, confirmedReveal, false, "reveal", &sel, "", 0, 0, 0, "", entry.TxSignature, entry.State)
	}
	e.invalidateRPCCache(c)
	e.publish(MiningEvent{Event: "reveal.submitted", Cluster: c, RoundSlot: req.RoundSlot})
	return rev, &entry, nil
}

// SubmitClaim prepares and executes an WEN mining SOL, SAT, or cbBTC claim transaction via Custody V2.
func (e *Engine) SubmitClaim(ctx context.Context, req ClaimRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	op := custody.MiningOpClaim
	kind := "claim_sol"
	useBatch := req.Batch || req.EntriesMask != 0
	switch strings.ToLower(strings.TrimSpace(req.Asset)) {
	case "sat":
		if useBatch {
			op = custody.MiningOpClaimSatBatch
		} else {
			op = custody.MiningOpClaimSat
		}
		kind = "claim_sat"
	case "btc", "cbbtc":
		if useBatch {
			op = custody.MiningOpClaimBtcBatch
		} else {
			op = custody.MiningOpClaimBtc
		}
		kind = "claim_btc"
	}
	mask := req.EntriesMask
	if mask == 0 {
		mask = uint8(1 << (req.EntryRow % 8))
	}
	var rev custody.WalletReview
	var err error
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err = e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
	} else {
		rev, err = e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   op,
			IsBotOrAuto: req.Autonomous,
			Venue:       "wen-mining",
			WENMining: &custody.WENMiningRequest{
				Cluster:           c,
				ProgramID:         bind.ProgramID,
				LedgerID:          bind.LedgerID,
				RoundSlot:         req.RoundSlot,
				ShardID:           req.ShardID,
				Page:              req.Page,
				EntryRow:          req.EntryRow,
				EntriesMask:       mask,
				BtcMint:           bind.BTCMint,
				CreateATA:         req.CreateATA && (!req.SolEscape || req.PartialDualEscape),
				SolEscape:         req.SolEscape,
				PartialDualEscape: req.PartialDualEscape,
			},
		})
	}
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	entry, execErr := e.custody.ExecuteNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	rowsMask := req.EntriesMask
	if rowsMask == 0 {
		rowsMask = uint8(1 << (req.EntryRow & 7))
	}
	var claimedSol, claimedSat, claimedBtc float64
	fullyVestedRows := make(map[uint8]bool)
	if items, cErr := e.ListClaimableItemsForCluster(ctx, c, req.WalletID); cErr == nil {
		for _, it := range items {
			if it.RoundSlot != req.RoundSlot || it.ShardID != req.ShardID || it.Page != req.Page {
				continue
			}
			if rowsMask&(1<<(it.EntryRow&7)) == 0 {
				continue
			}
			switch kind {
			case "claim_sol":
				claimedSol += float64(it.SolLamports) / 1e9
			case "claim_sat":
				vSat := float64(it.VestedAtoms) / 1e9
				if vSat <= 0 {
					vSat = float64(it.SatAtoms) / 1e9
				}
				claimedSat += vSat
				// Bootstrap SAT vests linearly over 30d; only mark sat_claimed=1 once all awarded SAT is vested.
				if it.SatAtoms <= it.VestedAtoms {
					fullyVestedRows[it.EntryRow] = true
				}
			case "claim_btc":
				claimedBtc += float64(it.BtcAtoms) / 1e8
				claimedSol += float64(it.EscapeSolLamports) / 1e9
			}
		}
	}
	for row := uint8(0); row < 8; row++ {
		if rowsMask&(1<<row) == 0 {
			continue
		}
		switch kind {
		case "claim_sol":
			_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET sol_claimed = 1 WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND shard_id = ? AND page = ? AND entry_row = ?`, req.WalletID, c, int64(req.RoundSlot), int(req.ShardID), int(req.Page), int(row))
		case "claim_sat":
			if len(fullyVestedRows) == 0 || fullyVestedRows[row] {
				_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET sat_claimed = 1 WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND shard_id = ? AND page = ? AND entry_row = ?`, req.WalletID, c, int64(req.RoundSlot), int(req.ShardID), int(req.Page), int(row))
			}
		case "claim_btc":
			_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET btc_claimed = 1 WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND shard_id = ? AND page = ? AND entry_row = ?`, req.WalletID, c, int64(req.RoundSlot), int(req.ShardID), int(req.Page), int(row))
		}
	}
	e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, req.ShardID, req.Page, req.EntryRow, 0, false, req.SolEscape, kind, nil, "", claimedSol, claimedSat, claimedBtc, "", entry.TxSignature, entry.State)
	e.publish(MiningEvent{Event: "claim.submitted", Cluster: c, RoundSlot: req.RoundSlot})
	return rev, &entry, nil
}

// SubmitCloseNonce reclaims SOL rent from a settled round's nonce PDA via CloseNonce (Tag 18).
func (e *Engine) SubmitCloseNonce(ctx context.Context, req CloseNonceRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	rev, err := e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    req.WalletID,
		Operation:   custody.MiningOpCloseNonce,
		IsBotOrAuto: req.Autonomous,
		Venue:       "wen-mining",
		WENMining: &custody.WENMiningRequest{
			Cluster:   c,
			ProgramID: bind.ProgramID,
			LedgerID:  bind.LedgerID,
			RoundSlot: req.RoundSlot,
			Nonce:     req.Nonce,
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	entry, execErr := e.custody.ExecuteNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	// On-chain CloseNonce closes an entire 64-nonce group PDA (nonce / 64).
	nonceGroup := int64(req.Nonce / 64)
	_, _ = e.db.ExecContext(ctx, `UPDATE mining_entries SET nonce_closed = 1 WHERE wallet_id = ? AND cluster = ? AND round_slot = ? AND (nonce / 64) = ?`, req.WalletID, c, int64(req.RoundSlot), nonceGroup)
	e.recordEntry(ctx, req.WalletID, c, req.RoundSlot, 0, 0, 0, req.Nonce, false, false, "close_nonce", nil, "", 0, 0, 0, "", entry.TxSignature, entry.State)
	return rev, &entry, nil
}

// SubmitFallbackSettle advances Tier 2 stalled-round settlement strictly within custody's daily cap.
func (e *Engine) SubmitFallbackSettle(ctx context.Context, req FallbackSettleRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	rev, err := e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    req.WalletID,
		Operation:   custody.MiningOpFallbackSettle,
		IsBotOrAuto: req.Autonomous,
		Venue:       "wen-mining",
		WENMining: &custody.WENMiningRequest{
			Cluster:      c,
			ProgramID:    bind.ProgramID,
			LedgerID:     bind.LedgerID,
			RoundSlot:    req.RoundSlot,
			FallbackStep: req.FallbackStep,
			ShardID:      req.ShardID,
			ShardIDs:     req.ShardIDs,
			StartPage:    req.StartPage,
			PageCount:    uint8(req.PageCount),
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	entry, execErr := e.custody.ExecuteNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(req.Autonomous, req.TaskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	return rev, &entry, nil
}

type coalescedClaimBatch struct {
	RoundSlot         uint64
	ShardID           uint8
	Page              uint32
	FirstEntryRow     uint8
	EntriesMask       uint8
	SolEscape         bool
	PartialDualEscape bool
}

// coalesceClaimItemsByPage folds multiple claimable entries sharing the same (slot, shard, page, escape mode)
// into a single 8-bit EntriesMask batch transaction, cutting claim fees & RPC calls by up to 8x.
func coalesceClaimItemsByPage(items []ClaimableRoundItem, asset string) []coalescedClaimBatch {
	norm := strings.ToLower(strings.TrimSpace(asset))
	type batchKey struct {
		slot    uint64
		shard   uint8
		page    uint32
		solEsc  bool
		dualEsc bool
	}
	order := make([]batchKey, 0, len(items))
	byKey := make(map[batchKey]*coalescedClaimBatch, len(items))
	for _, it := range items {
		switch norm {
		case "sol":
			if it.SolClaimed || it.SolLamports == 0 {
				continue
			}
		case "sat":
			if it.VestedAtoms == 0 {
				continue
			}
		case "btc":
			if it.BtcClaimed || (it.BtcAtoms == 0 && it.EscapeSolLamports == 0) {
				continue
			}
		default:
			continue
		}
		solEsc := norm == "btc" && it.SolEscape
		dualEsc := norm == "btc" && it.PartialDualEscape
		k := batchKey{slot: it.RoundSlot, shard: it.ShardID, page: it.Page, solEsc: solEsc, dualEsc: dualEsc}
		mask := it.EntriesMask
		if mask == 0 {
			mask = uint8(1 << (it.EntryRow & 7))
		}
		if cur, ok := byKey[k]; ok {
			cur.EntriesMask |= mask
		} else {
			order = append(order, k)
			byKey[k] = &coalescedClaimBatch{
				RoundSlot:         it.RoundSlot,
				ShardID:           it.ShardID,
				Page:              it.Page,
				FirstEntryRow:     it.EntryRow,
				EntriesMask:       mask,
				SolEscape:         solEsc,
				PartialDualEscape: dualEsc,
			}
		}
	}
	out := make([]coalescedClaimBatch, 0, len(order))
	for _, k := range order {
		out = append(out, *byKey[k])
	}
	return out
}

// SubmitClaimAll claims across claimable rounds for requested assets (default SOL, SAT, BTC),
// coalescing multiple rows on the same round/shard/page into single batch claim transactions.
func (e *Engine) SubmitClaimAll(ctx context.Context, req ClaimAllRequest) ([]custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	items, err := e.ListClaimableItemsForCluster(ctx, c, req.WalletID)
	if err != nil {
		return nil, err
	}
	assets := req.Assets
	if len(assets) == 0 {
		assets = []string{"sol", "sat", "btc"}
	}
	var out []custody.LedgerEntry
	for _, a := range assets {
		norm := strings.ToLower(strings.TrimSpace(a))
		batches := coalesceClaimItemsByPage(items, norm)
		for _, b := range batches {
			createATA := norm == "sat" || (norm == "btc" && (!b.SolEscape || b.PartialDualEscape))
			_, led, err := e.SubmitClaim(ctx, ClaimRequest{
				WalletID:          req.WalletID,
				Cluster:           c,
				Asset:             norm,
				RoundSlot:         b.RoundSlot,
				ShardID:           b.ShardID,
				Page:              b.Page,
				EntryRow:          b.FirstEntryRow,
				EntriesMask:       b.EntriesMask,
				Batch:             true,
				SolEscape:         b.SolEscape,
				PartialDualEscape: b.PartialDualEscape,
				CreateATA:         createATA,
				Autonomous:        req.Autonomous,
				TaskID:            req.TaskID,
			})
			if err != nil {
				return out, err
			}
			if led != nil {
				out = append(out, *led)
			}
		}
	}
	return out, nil
}

func (e *Engine) SubmitStake(ctx context.Context, req StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOp(ctx, req, custody.MiningOpStake, "stake")
}

func (e *Engine) SubmitActivateStake(ctx context.Context, req StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOp(ctx, req, custody.MiningOpActivateStake, "activate_stake")
}

func (e *Engine) SubmitUnstake(ctx context.Context, req StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOp(ctx, req, custody.MiningOpUnstake, "unstake")
}

func (e *Engine) SubmitClaimStaking(ctx context.Context, req StakeActionRequest) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOp(ctx, req, custody.MiningOpClaimStaking, "claim_staking")
}

func (e *Engine) submitStakingOp(ctx context.Context, req StakeActionRequest, op, kind string) (custody.WalletReview, *custody.LedgerEntry, error) {
	return e.submitStakingOpWithAuth(ctx, req, op, kind, false, "")
}

func (e *Engine) submitStakingOpWithAuth(ctx context.Context, req StakeActionRequest, op, kind string, autonomous bool, taskID string) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(req.Cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	atoms := uint64(req.AmountSAT * 1e9)
	var rev custody.WalletReview
	var err error
	if strings.TrimSpace(req.ReviewID) != "" {
		rev, err = e.custody.GetReview(ctx, req.WalletID, strings.TrimSpace(req.ReviewID))
	} else {
		rev, err = e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
			WalletID:    req.WalletID,
			Operation:   op,
			IsBotOrAuto: autonomous,
			Venue:       "wen-mining",
			WENMining: &custody.WENMiningRequest{
				Cluster:        c,
				ProgramID:      bind.ProgramID,
				LedgerID:       bind.LedgerID,
				SatAmountAtoms: atoms,
				BtcMint:        bind.BTCMint,
				CreateATA:      req.CreateATA,
			},
		})
	}
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	if req.DryRunPreview {
		return rev, nil, nil
	}
	entry, execErr := e.custody.ExecuteNativeReview(ctx, req.WalletID, rev.ID, actorForAutonomous(autonomous, taskID))
	if execErr != nil {
		return rev, nil, execErr
	}
	e.recordEntry(ctx, req.WalletID, c, 0, 0, 0, 0, 0, false, false, kind, nil, "", 0, req.AmountSAT, 0, "", entry.TxSignature, entry.State)
	e.publish(MiningEvent{Event: "stake.updated", Cluster: c})
	return rev, &entry, nil
}

// CreateSession opens and persists a local or managed WEN mining session.
func (e *Engine) CreateSession(ctx context.Context, in SessionRecord) (SessionRecord, error) {
	c := normalizeCluster(in.Cluster)
	if c == "mainnet-beta" && !e.IsMainnetEnabled(ctx) {
		return SessionRecord{}, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	now := e.now().UTC().Unix()
	var b [6]byte
	_, _ = rand.Read(b[:])
	roundsCount := in.RoundsCount
	if roundsCount <= 0 {
		roundsCount = max(1, len(in.SelectedSlots))
	}
	perRound := in.PerRoundSOL
	if perRound <= 0 {
		perRound = 0.02
	}
	deposit := in.DepositSOL
	if deposit <= 0 {
		deposit = float64(roundsCount) * perRound
	}
	schedMode := normalizeScheduleMode(in.ScheduleMode)
	startMode := normalizeStartMode(in.StartMode)
	var sanitizedPipe *PipelineSpec
	if in.Pipeline != nil {
		cleanP := SanitizePipeline(*in.Pipeline)
		sanitizedPipe = &cleanP
		if in.PerRoundSOL <= 0 && cleanP.Sizing.PerRoundSol > 0 {
			perRound = cleanP.Sizing.PerRoundSol
		}
		if in.RoundsCount <= 0 && len(in.SelectedSlots) == 0 && cleanP.Schedule.DurationHours > 0 {
			roundsCount = max(1, (cleanP.Schedule.DurationHours*6)/max(1, cleanP.Schedule.EveryN))
		}
		if in.DepositSOL <= 0 {
			deposit = float64(roundsCount) * perRound
		}
	}
	selectedSlots := append([]uint64(nil), in.SelectedSlots...)
	startSlot := in.StartSlot
	if len(selectedSlots) == 0 && roundsCount > 0 && roundsCount <= 144 {
		cur := e.CurrentRound(ctx, c)
		var offset uint64
		switch startMode {
		case "next":
			offset = 1
		case "plus2":
			offset = 2
		}
		if cur.RoundSlot > 0 {
			base := cur.RoundSlot + offset
			if startSlot == 0 {
				startSlot = base
			}
			// If a pipeline filters by a UTC sessionWindow (asia/london/ny), keep selectedSlots dynamic
			// so dispatchActiveSessionsForWallet evaluates live windows until RoundsPlayed == RoundsCount.
			if sanitizedPipe == nil || sanitizedPipe.Schedule.SessionWindow == "all" {
				step := uint64(1)
				if sanitizedPipe != nil && sanitizedPipe.Schedule.EveryN > 1 {
					step = uint64(sanitizedPipe.Schedule.EveryN)
				}
				selectedSlots = make([]uint64, 0, roundsCount)
				for i := 0; i < roundsCount; i++ {
					selectedSlots = append(selectedSlots, base+uint64(i)*step)
				}
			}
		}
	}
	skipWarn := ""
	if deposit < float64(roundsCount)*perRound*0.99 {
		skipWarn = "Deposit below total scheduled commitment; later rounds will rely on rolling SOL returns."
	}
	rec := SessionRecord{
		ID:              "msess-" + hex.EncodeToString(b[:]),
		WalletID:        strings.TrimSpace(in.WalletID),
		WalletHandle:    strings.TrimSpace(in.WalletHandle),
		Cluster:         c,
		StrategyID:      CanonicalPresetID(in.StrategyID),
		Mode:            normalizeMode(in.Mode),
		Status:          "active",
		ScheduleMode:    schedMode,
		HorizonLabel:    nonEmptyStr(in.HorizonLabel, "4h"),
		StartMode:       startMode,
		SelectedSlots:   selectedSlots,
		RoundsCount:     roundsCount,
		PerRoundSOL:     perRound,
		DepositSOL:      deposit,
		RollingBudget:   in.RollingBudget,
		SkipRiskWarning: skipWarn,
		AutoClaim:       in.AutoClaim,
		StopOnReversal:  in.StopOnReversal,
		Curve:           NormalizeCurve(in.Curve),
		Pipeline:        sanitizedPipe,
		StartSlot:       startSlot,
		SessionRef:      in.SessionRef,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	raw, _ := json.Marshal(rec)
	if _, err := e.db.ExecContext(
		ctx,
		`INSERT INTO mining_sessions(id, wallet_id, wallet_handle, cluster, strategy_id, mode, status, payload_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.WalletID, rec.WalletHandle, rec.Cluster, rec.StrategyID, rec.Mode, rec.Status, string(raw), rec.CreatedAt, rec.UpdatedAt,
	); err != nil {
		return SessionRecord{}, err
	}
	e.publish(MiningEvent{Event: "session.updated", Cluster: rec.Cluster, SessionID: rec.ID})
	return rec, nil
}

// DepositSession tops up an existing managed WEN mining session budget.
func (e *Engine) DepositSession(ctx context.Context, id string, depositSOL float64) (SessionRecord, error) {
	if depositSOL <= 0 {
		return SessionRecord{}, errors.New("depositSol must be positive")
	}
	var raw string
	if err := e.db.QueryRowContext(ctx, `SELECT payload_json FROM mining_sessions WHERE id = ?`, strings.TrimSpace(id)).Scan(&raw); err != nil {
		return SessionRecord{}, errors.New("mining session not found")
	}
	var rec SessionRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return SessionRecord{}, err
	}
	rec.DepositSOL += depositSOL
	rec.SkipRiskWarning = ""
	rec.UpdatedAt = e.now().UTC().Unix()
	up, _ := json.Marshal(rec)
	if _, err := e.db.ExecContext(ctx, `UPDATE mining_sessions SET payload_json = ?, updated_at = ? WHERE id = ?`, string(up), rec.UpdatedAt, rec.ID); err != nil {
		return SessionRecord{}, err
	}
	e.publish(MiningEvent{Event: "session.updated", Cluster: rec.Cluster, SessionID: rec.ID})
	return rec, nil
}

func (e *Engine) ListSessions(ctx context.Context) ([]SessionRecord, error) {
	return e.ListSessionsForWallet(ctx, "")
}

func (e *Engine) ListSessionsForWallet(ctx context.Context, walletID string) ([]SessionRecord, error) {
	wid := strings.TrimPrefix(strings.TrimSpace(walletID), "@wallet:")
	var (
		rows *sql.Rows
		err  error
	)
	if wid != "" {
		rows, err = e.db.QueryContext(ctx, `SELECT payload_json FROM mining_sessions WHERE wallet_id = ? ORDER BY created_at DESC LIMIT 50`, wid)
	} else {
		rows, err = e.db.QueryContext(ctx, `SELECT payload_json FROM mining_sessions ORDER BY created_at DESC LIMIT 50`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionRecord, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec SessionRecord
		if json.Unmarshal([]byte(raw), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out, rows.Err()
}

func (e *Engine) SetSessionStatus(ctx context.Context, id, nextStatus string) (SessionRecord, error) {
	var raw string
	if err := e.db.QueryRowContext(ctx, `SELECT payload_json FROM mining_sessions WHERE id = ?`, strings.TrimSpace(id)).Scan(&raw); err != nil {
		return SessionRecord{}, errors.New("mining session not found")
	}
	var rec SessionRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return SessionRecord{}, err
	}
	rec.Status = nextStatus
	rec.UpdatedAt = e.now().UTC().Unix()
	up, _ := json.Marshal(rec)
	if _, err := e.db.ExecContext(ctx, `UPDATE mining_sessions SET status = ?, payload_json = ?, updated_at = ? WHERE id = ?`, rec.Status, string(up), rec.UpdatedAt, rec.ID); err != nil {
		return SessionRecord{}, err
	}
	e.publish(MiningEvent{Event: "session.updated", Cluster: rec.Cluster, SessionID: rec.ID})
	return rec, nil
}

// SubmitSessionOp prepares and executes an on-chain WEN mining SessionState lifecycle tx
// (open, deposit, stop, or close) through Custody V2 RoleMining enforcement.
func (e *Engine) SubmitSessionOp(ctx context.Context, walletID, cluster, action string, ref, firstSlot, lastSlot uint64, expiresAt int64, maxEntry, maxTurnover, depositLamports uint64, strategyRootHex string, returnToBudget, autonomous bool) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	rtb := returnToBudget
	rev, err := e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    walletID,
		Operation:   custody.MiningOpSession,
		AmountRaw:   depositLamports,
		IsBotOrAuto: autonomous,
		Venue:       "wen-mining",
		WENMining: &custody.WENMiningRequest{
			Cluster:         c,
			ProgramID:       bind.ProgramID,
			LedgerID:        bind.LedgerID,
			SessionAction:   action,
			SessionRef:      ref,
			FirstSlot:       firstSlot,
			LastSlot:        lastSlot,
			ExpiresAt:       expiresAt,
			MaxEntry:        maxEntry,
			MaxTurnover:     maxTurnover,
			StrategyRootHex: strategyRootHex,
			ReturnToBudget:  &rtb,
			AmountLamports:  depositLamports,
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	entry, execErr := e.custody.ExecuteNativeReview(ctx, walletID, rev.ID, actorForAutonomous(autonomous, ""))
	if execErr != nil {
		return rev, nil, execErr
	}
	e.publish(MiningEvent{Event: "session.updated", Cluster: c})
	return rev, &entry, nil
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

// GetJournalNotes returns all SQLite-persisted trading journal notes & setup tags for one wallet & cluster.
func (e *Engine) GetJournalNotes(ctx context.Context, cluster, walletID string) (map[uint64]JournalNoteRecord, error) {
	out := map[uint64]JournalNoteRecord{}
	if e == nil || e.db == nil {
		return out, nil
	}
	c := normalizeCluster(cluster)
	wid := strings.TrimSpace(walletID)
	if wid == "" {
		wid = "_default"
	}
	rows, err := e.db.QueryContext(ctx, `
SELECT round_slot, note, tags_json, updated_at
FROM mining_journal_notes
WHERE cluster = ? AND wallet_id = ?
ORDER BY round_slot DESC
LIMIT 1000`, c, wid)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var rec JournalNoteRecord
		var tagsRaw string
		if sErr := rows.Scan(&rec.RoundSlot, &rec.Note, &tagsRaw, &rec.UpdatedAt); sErr != nil {
			continue
		}
		var tags []string
		_ = json.Unmarshal([]byte(tagsRaw), &tags)
		if tags == nil {
			tags = []string{}
		}
		rec.Tags = tags
		out[rec.RoundSlot] = rec
	}
	return out, rows.Err()
}

// UpsertJournalNote creates, updates, or clears one round's persistent trading journal note & tags.
func (e *Engine) UpsertJournalNote(ctx context.Context, cluster, walletID string, roundSlot uint64, note string, tags []string) (JournalNoteRecord, error) {
	if e == nil || e.db == nil {
		return JournalNoteRecord{}, errors.New("mining store unavailable")
	}
	c := normalizeCluster(cluster)
	wid := strings.TrimSpace(walletID)
	if wid == "" {
		wid = "_default"
	}
	cleanNote := truncateRunes(strings.TrimSpace(note), 2000)
	cleanTags := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, rawTag := range tags {
		t := truncateRunes(strings.TrimSpace(rawTag), 32)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		cleanTags = append(cleanTags, t)
		if len(cleanTags) >= 12 {
			break
		}
	}
	nowSec := e.now().UTC().Unix()
	if cleanNote == "" && len(cleanTags) == 0 {
		_, err := e.db.ExecContext(ctx, `DELETE FROM mining_journal_notes WHERE cluster = ? AND wallet_id = ? AND round_slot = ?`, c, wid, int64(roundSlot))
		return JournalNoteRecord{RoundSlot: roundSlot, Note: "", Tags: []string{}, UpdatedAt: nowSec}, err
	}
	tagsBytes, _ := json.Marshal(cleanTags)
	_, err := e.db.ExecContext(ctx, `
INSERT INTO mining_journal_notes(cluster, wallet_id, round_slot, note, tags_json, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(cluster, wallet_id, round_slot) DO UPDATE SET
  note = excluded.note,
  tags_json = excluded.tags_json,
  updated_at = excluded.updated_at`,
		c, wid, int64(roundSlot), cleanNote, string(tagsBytes), nowSec,
	)
	return JournalNoteRecord{
		RoundSlot: roundSlot,
		Note:      cleanNote,
		Tags:      cleanTags,
		UpdatedAt: nowSec,
	}, err
}
