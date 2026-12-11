package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/mcpclient"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/telegram"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/update"
	"github.com/fased-ai/fased-app/internal/worldintel"
	_ "modernc.org/sqlite"
)

const StateSchema = 36

type sessionCacheEntry struct {
	expiresAt   int64
	lastSeen    int64
	dbTouchedAt int64
}

const pauseMigration = `CREATE TABLE update_pause(id INTEGER PRIMARY KEY CHECK(id=1),phase TEXT NOT NULL CHECK(phase IN ('idle','paused','released')),document TEXT NOT NULL);
INSERT INTO update_pause VALUES(1,'idle','');
CREATE TRIGGER update_pause_instance BEFORE UPDATE OF setup,revision,password_salt,password_hash ON instance
WHEN (SELECT phase FROM update_pause WHERE id=1)='paused' BEGIN SELECT RAISE(ABORT,'core metadata paused for update'); END;`

type Store struct {
	installationSource atomic.Uint32 // Verified installer class, never a browser preference.
	updatePrefsMu      sync.Mutex

	providerFixture               bool
	providerOnlyFixture           bool // Installed provider proof never grants paper/mining/signer fixture authority.
	rpcAdmission                  bool // Disabled in ordinary constructors; tests only.
	aiMu                          sync.Mutex
	chatEpoch                     atomic.Uint64
	progressMu                    sync.Mutex
	aiProgress                    map[string]string
	cliMCPMu                      sync.Mutex
	cliMCPBridge                  *cliMCPBridgeServer
	newsMu                        sync.Mutex
	provider                      providerState
	taskSecrets                   providersecrets.Source
	providerVaultFault            func() error // Controlled interruption tests only; never configuration or IPC.
	persistentTaskAccessAvailable bool
	db                            *sql.DB
	readDB                        *sql.DB
	agentV2Mu                     sync.Mutex
	agentV2MirrorMu               sync.Mutex
	agentV2                       *agentV2Store
	agentV2TransportOverride      http.RoundTripper // Tests only; never configuration, CLI or IPC.
	marketDataMu                  sync.Mutex
	marketData                    *marketdata.Service
	marketDataTransport           http.RoundTripper // Tests only; never configuration, CLI or IPC.
	integrationsMu                sync.Mutex
	decisionSvc                   *decision.Service
	mcpClientSvc                  *mcpclient.Service
	decisionTransport             http.RoundTripper // Tests only; never configuration, CLI or IPC.
	mcpClientTransport            http.RoundTripper // Tests only; never configuration, CLI or IPC.
	worldIntelMu                  sync.Mutex
	worldIntelSvc                 *worldintel.Service
	worldIntelTransport           http.RoundTripper // Tests only; never configuration, CLI or IPC.
	predictionsMu                 sync.Mutex
	predictionsL2Mu               sync.Mutex
	predictionsSvc                *predictionsRuntime
	automationMu                  sync.Mutex
	automationSvc                 *automation.Service
	telegramSvc                   *telegram.Service
	automationTransport           http.RoundTripper // Tests only; never configuration, CLI or IPC.
	telegramTransport             http.RoundTripper // Tests only; never configuration, CLI or IPC.
	quantLabMu                    sync.Mutex
	quantLabSvc                   *quantlab.Service
	deskMu                        sync.Mutex
	deskSvc                       *desk.Service
	tradeMu                       sync.Mutex
	tradeSvc                      *trade.Service
	solTokensMu                   sync.Mutex
	solTokensSvc                  *soltokens.Engine
	pluginsMu                     sync.Mutex
	watchMu                       sync.Mutex
	dataPlugins                   *dataPluginsDoc
	enforceDataPlugins            bool
	custodyMu                     sync.Mutex
	custodySvc                    *custody.Service
	custodySock                   *custody.SocketServer
	custodySocketPath             string
	custodyUnavailableReason      string
	custodyClient                 *custody.SocketClient
	custodyOwnerSocketPath        string
	custodyOwnerClient            *custody.SocketClient
	custodyBootstrapTokenFile     string
	allowLiveCustody              bool
	forbidLiveCustody             bool
	signerMainnetLive             bool
	signerMainnetCheckedAt        time.Time
	dir                           string
	instanceID                    string
	pauseFault                    func(string) error // Test-only interruption injection, never configuration or IPC.
	backupFault                   func(string) error // Test-only partial write/crash injection.
	bootID                        string
	csrfSecret                    []byte
	now                           func() time.Time
	authMu                        sync.Mutex
	localLaunchHash               string
	localLaunchExpires            time.Time
	remoteSignedOut               map[string]bool
	protectedOwnerUID             int // Verified Local OS-owner identity; never wallet authority.
	custodyOwnerUID               int // Verified custody signer OwnerUID for loopback peer-UID auth checks; never wallet authority.
	unconfiguredProtectedSigner   bool
	custodyNetwork                string
	busNotifyMu                   sync.Mutex
	busNotifyCh                   chan struct{}
	mcpTokensMu                   sync.Mutex
	mcpTokensReady                bool
	sessionCacheMu                sync.Mutex
	sessionCacheGen               uint64
	sessionCache                  map[string]sessionCacheEntry
	sessionAutoLockLoaded         bool
	sessionAutoLockMin            int
	inFlightMiningExec            atomic.Int32
	walletBalanceCacheMu          sync.Mutex
	walletBalanceCache            map[string]walletBalanceCacheEntry
	walletSummaryCache            map[string]walletBalanceCacheEntry
	hlPreparedMu                  sync.Mutex
	hlPrepared                    map[string]*hlPreparedAction
	batchPreparedMu               sync.Mutex
	batchPrepared                 map[string]*preparedCustodyPlan
	hlUserStreamsMu               sync.Mutex
	hlUserStreams                 map[string]*hlUserStreamRunner
	hlAutoSyncMu                  sync.Mutex
	hlAutoSyncTimers              map[string]*time.Timer
	hlLevSyncMu                   sync.Mutex
	hlLevSynced                   map[string]hlLevSyncState
	hlPinnedVaultMu               sync.Mutex
	hlPinnedVault                 map[string]string
	lighterClientsMu              sync.Mutex
	lighterClients                map[string]*lighter.Client
	lighterAuthMu                 sync.Mutex
	lighterAuthCache              map[string]custody.LighterAuthTokenResult
	lighterPreparedMu             sync.Mutex
	lighterPrepared               map[string]*lighterPreparedAction
	lighterUserStreamsMu          sync.Mutex
	lighterUserStreams            map[string]*lighterUserStreamRunner
	lighterAutoSyncMu             sync.Mutex
	lighterAutoSyncTimers         map[string]*time.Timer
	venueCacheValid               bool
	venueCacheMissing             bool
	venueCacheModTime             int64
	venueCacheSize                int64
	venueCacheIno                 uint64
	venueCacheList                []venueAccountRecord
	venueCacheByID                map[string]int
	quotasMu                      sync.Mutex
	quotasLoaded                  bool
	quotasCache                   []ServiceQuotaRule
	quotasDirty                   bool
	quotasClosed                  bool
	quotasTimer                   *time.Timer
	quotasFlushDelay              time.Duration
	quotasRPMWindow               map[string][]int64
}

func (s *Store) trackMiningExecution() func() {
	if s == nil {
		return func() {}
	}
	s.inFlightMiningExec.Add(1)
	return func() {
		s.inFlightMiningExec.Add(-1)
	}
}

// HasInFlightMiningExecution reports whether a live WEN mining transaction submission
// or claim is currently executing (via HTTP or autonomous SelfKeeper/Tasks), so background
// automatic updates defer restart.
func (s *Store) HasInFlightMiningExecution() bool {
	if s == nil {
		return false
	}
	if s.inFlightMiningExec.Load() > 0 {
		return true
	}
	eng := s.loadedWENMiningEngine()
	return eng != nil && eng.HasInFlightExecution()
}

func (s *Store) busNotifyChannel() <-chan struct{} {
	if s == nil {
		return nil
	}
	s.busNotifyMu.Lock()
	defer s.busNotifyMu.Unlock()
	if s.busNotifyCh == nil {
		s.busNotifyCh = make(chan struct{})
	}
	return s.busNotifyCh
}

func (s *Store) notifyReactiveBus() {
	if s == nil {
		return
	}
	s.busNotifyMu.Lock()
	if s.busNotifyCh != nil {
		close(s.busNotifyCh)
	}
	s.busNotifyCh = make(chan struct{})
	s.busNotifyMu.Unlock()
}

func sqliteDSN(dbPath string) string {
	return sqliteutil.FileURI(dbPath, fmt.Sprintf("_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)&_pragma=temp_store(MEMORY)&_pragma=journal_size_limit(%d)", sqliteutil.DefaultJournalSizeLimit))
}

func (s *Store) reader() *sql.DB {
	if s != nil && s.readDB != nil {
		return s.readDB
	}
	if s == nil {
		return nil
	}
	return s.db
}

func OpenStore(dir string) (_ *Store, resultErr error) {
	return openStoreWithTaskSecrets(dir, providersecrets.Native{})
}

func openStoreWithTaskSecrets(dir string, secrets providersecrets.Source) (_ *Store, resultErr error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = privateDir(dir); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "core.sqlite")
	if err = privateFile(dbPath); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			_ = db.Close()
		}
	}()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err = db.ExecContext(ctx, `PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA synchronous=FULL;`); err != nil {
		return nil, err
	}
	var schema int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema); err != nil {
		return nil, err
	}
	if schema > RemoteOwnerStateSchema {
		return nil, errors.New("core state schema is newer than this binary; refusing downgrade")
	}
	if schema > 0 {
		if err = sqliteQuickCheck(ctx, db, "core.sqlite"); err != nil {
			return nil, err
		}
	}
	if schema == 0 {
		if _, err = db.ExecContext(ctx, "PRAGMA synchronous=OFF;"); err != nil {
			return nil, err
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		_, err = tx.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE instance(id INTEGER PRIMARY KEY CHECK(id=1), instance_id TEXT NOT NULL, setup TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 0, password_salt BLOB, password_hash BLOB, password_kdf_time INTEGER NOT NULL DEFAULT 0, password_kdf_memory INTEGER NOT NULL DEFAULT 0, password_kdf_threads INTEGER NOT NULL DEFAULT 0, claim_hash BLOB, claim_expires INTEGER);
CREATE TABLE sessions(token_hash TEXT PRIMARY KEY, expires INTEGER NOT NULL);
%s
PRAGMA user_version=%d;`, pauseMigration, StateSchema))
		if err != nil {
			return nil, err
		}
		id, err := randomToken()
		if err != nil {
			return nil, err
		}
		setup, _ := json.Marshal(DefaultSetup())
		if _, err = tx.ExecContext(ctx, `INSERT INTO instance(id,instance_id,setup) VALUES(1,?,?)`, id, string(setup)); err != nil {
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		if _, err = db.ExecContext(ctx, "PRAGMA synchronous=FULL; PRAGMA wal_checkpoint(TRUNCATE);"); err != nil {
			return nil, err
		}
	} else if schema < StateSchema {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		if _, e = tx.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS update_pause(id INTEGER PRIMARY KEY CHECK(id=1),phase TEXT NOT NULL CHECK(phase IN ('idle','paused','released')),document TEXT NOT NULL);
INSERT OR IGNORE INTO update_pause VALUES(1,'idle','');
CREATE TRIGGER IF NOT EXISTS update_pause_instance BEFORE UPDATE OF setup,revision,password_salt,password_hash ON instance
WHEN (SELECT phase FROM update_pause WHERE id=1)='paused' BEGIN SELECT RAISE(ABORT,'core metadata paused for update'); END;
PRAGMA user_version=%d;`, StateSchema)); e != nil {
			return nil, e
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
	}
	if err = ensureInstanceKDFColumns(ctx, db); err != nil {
		return nil, err
	}
	store := &Store{db: db, dir: dir, now: time.Now, bootID: update.NewProbe(), rpcAdmission: rpcActivationEnabled, provider: providerState{apiCredentials: providerActivationEnabled}, taskSecrets: secrets, busNotifyCh: make(chan struct{})}
	if err = db.QueryRowContext(ctx, "SELECT instance_id FROM instance WHERE id=1").Scan(&store.instanceID); err != nil {
		return nil, err
	}
	if err = store.initCSRFSecret(ctx); err != nil {
		return nil, err
	}
	store.hardenSQLiteFilePermissions()
	_ = sqliteutil.EnsureIncrementalVacuum(ctx, db, dbPath, sqliteutil.SafeAutoVacuumMaxBytes)
	sqliteutil.RegisterDB(dbPath, db)
	if rdb, rErr := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		ReadOnly:     true,
		CacheSizeKB:  -4000,
		MaxOpenConns: 4,
		MaxIdleConns: 2,
	}); rErr == nil {
		store.readDB = rdb
	}
	store.probeTaskSecrets(ctx)
	store.restoreOSProtectedConnections(ctx)
	return store, nil
}
func (s *Store) Close() error {
	clearStoreSignal(s)
	s.invalidateAllCachedSessions("")
	s.lockAIConnection()
	evictCodexAppServerSessions()
	s.closeCLIMCPBridge()
	s.agentV2Mu.Lock()
	v2 := s.agentV2
	s.agentV2 = nil
	s.agentV2Mu.Unlock()
	var v2Err error
	if v2 != nil {
		v2Err = v2.close()
	}
	s.marketDataMu.Lock()
	md := s.marketData
	s.marketData = nil
	s.marketDataMu.Unlock()
	var mdErr error
	if md != nil {
		mdErr = md.Close()
	}
	s.integrationsMu.Lock()
	dec := s.decisionSvc
	mcpC := s.mcpClientSvc
	s.decisionSvc = nil
	s.mcpClientSvc = nil
	s.integrationsMu.Unlock()
	var decErr, mcpCErr error
	if dec != nil {
		decErr = dec.Close()
	}
	if mcpC != nil {
		mcpCErr = mcpC.Close()
	}
	s.worldIntelMu.Lock()
	wi := s.worldIntelSvc
	s.worldIntelSvc = nil
	s.worldIntelMu.Unlock()
	var wiErr error
	if wi != nil {
		wiErr = wi.Close()
	}
	s.predictionsMu.Lock()
	pred := s.predictionsSvc
	s.predictionsSvc = nil
	s.predictionsMu.Unlock()
	if pred != nil {
		wiErr = errors.Join(wiErr, pred.Close())
	}
	s.closeHLUserStreams()
	s.closeLighterUserStreams()
	s.automationMu.Lock()
	auto := s.automationSvc
	tg := s.telegramSvc
	s.automationSvc = nil
	s.telegramSvc = nil
	s.automationMu.Unlock()
	var autoErr error
	if tg != nil {
		autoErr = errors.Join(autoErr, tg.Close())
	}
	if auto != nil {
		autoErr = errors.Join(autoErr, auto.Close())
	}
	s.quantLabMu.Lock()
	ql := s.quantLabSvc
	s.quantLabSvc = nil
	s.quantLabMu.Unlock()
	var qlErr error
	if ql != nil {
		qlErr = ql.Close()
	}
	s.deskMu.Lock()
	dk := s.deskSvc
	s.deskSvc = nil
	s.deskMu.Unlock()
	var dkErr error
	if dk != nil {
		dkErr = dk.Close()
	}
	s.tradeMu.Lock()
	tr := s.tradeSvc
	s.tradeSvc = nil
	s.tradeMu.Unlock()
	var trErr error
	if tr != nil {
		trErr = tr.Close()
	}
	s.solTokensMu.Lock()
	st := s.solTokensSvc
	s.solTokensSvc = nil
	s.solTokensMu.Unlock()
	var stErr error
	if st != nil {
		stErr = st.Close()
	}
	s.runStoreCloseHooks()
	s.clearStage4Runtime()
	closeSharedCoreIdleConnections()
	s.custodyMu.Lock()
	cSvc := s.custodySvc
	cSock := s.custodySock
	cClient := s.custodyClient
	cOwnerClient := s.custodyOwnerClient
	s.custodySvc = nil
	s.custodySock = nil
	s.custodyClient = nil
	s.custodyOwnerClient = nil
	s.custodyMu.Unlock()
	var cErr error
	if cOwnerClient != nil {
		_ = cOwnerClient.Close()
	}
	if cClient != nil {
		_ = cClient.Close()
	}
	if cSock != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = cSock.Close(shutCtx)
		cancel()
	}
	if cSvc != nil {
		cErr = cSvc.Close()
	}
	s.closeServiceQuotas()
	sqliteutil.UnregisterDB(s.db)
	var rdbErr error
	if s.readDB != nil {
		rdbErr = s.readDB.Close()
		s.readDB = nil
	}
	return errors.Join(v2Err, mdErr, decErr, mcpCErr, wiErr, autoErr, qlErr, dkErr, trErr, stErr, cErr, rdbErr, s.db.Close())
}

var (
	storeCloseHooksMu         sync.Mutex
	storeCloseHooks           []func(*Store)
	stage4LiveExecutionHook   func(*Store) bool
	stage4MainnetCappedHook   func(*Store) (bool, uint64)
	stage4ClearHook           func(*Store)
	tradeGlobalKillActiveHook func(context.Context, *Store) bool
)

func registerStoreCloseHook(fn func(*Store)) {
	if fn == nil {
		return
	}
	storeCloseHooksMu.Lock()
	storeCloseHooks = append(storeCloseHooks, fn)
	storeCloseHooksMu.Unlock()
}

func (s *Store) runStoreCloseHooks() {
	if stage4ClearHook != nil {
		stage4ClearHook(s)
	}
	storeCloseHooksMu.Lock()
	hooks := make([]func(*Store), len(storeCloseHooks))
	copy(hooks, storeCloseHooks)
	storeCloseHooksMu.Unlock()
	for _, fn := range hooks {
		fn(s)
	}
}
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
func (s *Store) Claimed(ctx context.Context) (bool, error) {
	var claimed bool
	err := s.db.QueryRowContext(ctx, "SELECT password_hash IS NOT NULL FROM instance WHERE id=1").Scan(&claimed)
	return claimed, err
}
func (s *Store) Setup(ctx context.Context) (SetupRecord, error) {
	return readSetupRecord(ctx, s.db)
}
func readSetupRecord(ctx context.Context, reader snapshotReader) (SetupRecord, error) {
	var result SetupRecord
	var text string
	err := reader.QueryRowContext(ctx, "SELECT setup,revision FROM instance WHERE id=1").Scan(&text, &result.Revision)
	if err == nil {
		err = json.Unmarshal([]byte(text), &result.Settings)
	}
	if err == nil && result.Settings.Updates != nil {
		err = result.Settings.Updates.Validate()
	}
	return result, err
}
func (s *Store) UpdateSetup(ctx context.Context, expected int64, setup Setup) (SetupRecord, error) {
	if err := setup.Validate(); err != nil {
		return SetupRecord{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SetupRecord{}, err
	}
	defer tx.Rollback()
	current, err := readSetupRecord(ctx, tx)
	if err != nil {
		return SetupRecord{}, err
	}
	if current.Revision != expected {
		return SetupRecord{}, ErrConflict
	}
	if setup.Updates != nil && update.SnapshotDigest("preferences", setup.Updates) != update.SnapshotDigest("preferences", current.Settings.Updates) {
		return SetupRecord{}, errors.New("use the revision-checked update preferences API")
	}
	setup.Updates = current.Settings.Updates
	bytes, err := json.Marshal(setup)
	if err != nil {
		return SetupRecord{}, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE instance SET setup=?,revision=revision+1 WHERE id=1 AND revision=?", string(bytes), expected)
	if err != nil {
		return SetupRecord{}, metadataWriteError(err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return SetupRecord{}, err
	}
	if count != 1 {
		return SetupRecord{}, ErrConflict
	}
	if err = tx.Commit(); err != nil {
		return SetupRecord{}, err
	}
	return SetupRecord{Revision: expected + 1, Settings: setup}, nil
}
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("state directory must be a real private directory")
	}
	return protectPath(dir, info)
}

// EnsurePrivateDirectory is shared by the owner-run installer and the core.
func EnsurePrivateDirectory(dir string) error { return privateDir(dir) }

// LockOwnerSetup serializes direct owner setup/recovery writers with an
// enrollment snapshot without taking the running server's instance lock.
func LockOwnerSetup(dir string) (*InstanceLock, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	// Linux enrollment also locks core.sqlite while it takes a snapshot. Non-Linux
	// platforms serialize owner setup on a separate private file so OS/SQLite
	// locks (macOS OFD/SQLite, Windows mandatory LockFileEx) do not interfere with
	// core.sqlite reads during server startup.
	name := "core.sqlite"
	if runtime.GOOS != "linux" {
		name = "owner-setup.lock"
	}
	return LockInstance(filepath.Join(dir, name))
}

func ReadPrivateFile(path string) ([]byte, error) { return readPrivateFile(path) }
func privateFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		var f *os.File
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular private state file: %s", filepath.Base(path))
	}
	return protectPath(path, info)
}
func WritePrivateJSON(path string, value any) error {
	if err := privateDir(filepath.Dir(path)); err != nil {
		return err
	}
	// Validate an existing destination without creating an empty placeholder.
	// Readers must see either absence or one complete published document.
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("private JSON destination must be a regular file")
		}
		if err = protectPath(path, info); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	// Parent is private and owner-controlled. No secrets are placed in arguments or logs.
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	// The destination is an owner-private file even when the process umask
	// would otherwise remove the owner's read or write permission.
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	info, err = f.Stat()
	if err == nil {
		err = protectPath(f.Name(), info)
	}
	if err != nil {
		f.Close()
		return err
	}
	_, writeErr := f.Write(append(data, '\n'))
	syncErr := f.Sync()
	closeErr := f.Close()
	if err = errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func readPrivateFile(path string) ([]byte, error) {
	if err := privateDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("private state must be a regular file")
	}
	if err = protectPath(path, info); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}
