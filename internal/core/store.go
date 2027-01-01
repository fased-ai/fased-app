package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"context"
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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/mcpclient"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/telegram"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/update"
	"github.com/fased-ai/fased-app/internal/wallets"
	"github.com/fased-ai/fased-app/internal/worldintel"
	_ "modernc.org/sqlite"
)

const StateSchema = 36

const pauseMigration = `CREATE TABLE IF NOT EXISTS update_pause(id INTEGER PRIMARY KEY CHECK(id=1),phase TEXT NOT NULL CHECK(phase IN ('idle','paused','released')),document TEXT NOT NULL);
INSERT OR IGNORE INTO update_pause VALUES(1,'idle','');
CREATE TRIGGER IF NOT EXISTS update_pause_instance BEFORE UPDATE OF setup,revision,password_salt,password_hash ON instance
WHEN (SELECT phase FROM update_pause WHERE id=1)='paused' BEGIN SELECT RAISE(ABORT,'core metadata paused for update'); END;`

type Store struct {
	maintenance     sync.RWMutex
	restorePending  atomic.Bool
	updateHeld      atomic.Bool
	pauseForRestore func() func()

	stage4Mu    sync.RWMutex
	stage4      *stage4Runtime
	intelReload chan struct{} // guarded by busNotifyMu
	funds       wallets.Service
	catalog     serviceSlot[hub.Service]
	deployment  hub.Deployment
	taskSlot    serviceSlot[tasks.Engine]
	closing     atomic.Bool
	closeOnce   sync.Once
	closeErr    error

	taskWorkerExpected atomic.Bool
	workers            workerHealth
	miningStartupIssue atomic.Pointer[string]
	installationSource atomic.Uint32 // Verified installer class, never a browser preference.
	updatePrefsMu      sync.Mutex

	reviewedHistory     trade.PaperHistory
	pairedPaper         bool
	paperGeneration     uint64
	providerFixture     bool
	providerOnlyFixture bool // Installed provider proof never grants paper/mining/signer fixture authority.
	rpcAdmission        bool // Disabled in ordinary constructors; tests only.
	aiMu                sync.Mutex

	progressMu         sync.Mutex
	aiProgress         map[string]string
	cliMCPMu           sync.Mutex
	cliMCPBridge       *agents.Bridge
	newsMu             sync.Mutex
	AI                 *providers.Connections
	Profiles           agents.Profiles
	Turns              agents.Turns
	History            agents.History
	Memory             agents.Memory
	Tokens             *agents.Tokens
	taskSecrets        providersecrets.Source
	providerVaultFault func() error // Controlled interruption tests only; never configuration or IPC.

	db                          *sql.DB
	readDB                      *sql.DB
	agentV2MirrorMu             sync.Mutex
	agentV2                     serviceSlot[agents.Database]
	agentV2TransportOverride    http.RoundTripper // Tests only; never configuration, CLI or IPC.
	marketData                  serviceSlot[marketdata.Service]
	marketDataTransport         http.RoundTripper // Tests only; never configuration, CLI or IPC.
	mcpClientSvc                serviceSlot[mcpclient.Service]
	mcpClientTransport          http.RoundTripper // Tests only; never configuration, CLI or IPC.
	worldIntelSvc               serviceSlot[worldintel.Service]
	worldIntelTransport         http.RoundTripper // Tests only; never configuration, CLI or IPC.
	predictionKeys              tradeexec.PredictionKeys
	predictionsSvc              serviceSlot[tradeexec.PredictionRuntime]
	automationSvc               serviceSlot[automation.Service]
	telegramSvc                 serviceSlot[telegram.Service]
	automationTransport         http.RoundTripper // Tests only; never configuration, CLI or IPC.
	telegramTransport           http.RoundTripper // Tests only; never configuration, CLI or IPC.
	quantLabSvc                 serviceSlot[quantlab.Service]
	deskSvc                     serviceSlot[desk.Service]
	tradeSlot                   serviceSlot[trade.Service]
	solTokensSvc                serviceSlot[soltokens.Engine]
	feeds                       dataplugins.Catalog
	enforceDataPlugins          bool
	mainnetMu                   sync.Mutex // serialize owner changes to the shared signer switch
	custodyMu                   sync.Mutex
	custodySvc                  *custody.Service
	custodySock                 *custody.SocketServer
	custodySocketPath           string
	custodyUnavailableReason    string
	custodyClient               *custody.SocketClient
	custodyOwnerSocketPath      string
	custodyOwnerClient          *custody.SocketClient
	custodyBootstrapTokenFile   string
	allowLiveCustody            bool
	forbidLiveCustody           bool
	signerMainnetLive           bool
	signerRevision              uint64
	signerMainnetCheckedAt      time.Time
	dir                         string
	instanceID                  string
	pauseFault                  func(string) error // Test-only interruption injection, never configuration or IPC.
	backupFault                 func(string) error // Test-only partial write/crash injection.
	bootID                      string
	csrfSecret                  []byte
	now                         func() time.Time
	authMu                      sync.Mutex
	localLaunch                 auth.LocalLaunch
	remoteSignedOut             map[string]bool
	protectedOwnerUID           int // Verified Local OS-owner identity; never wallet authority.
	custodyOwnerUID             int // Verified custody signer OwnerUID for loopback peer-UID auth checks; never wallet authority.
	unconfiguredProtectedSigner bool
	custodyNetwork              string
	taskBridge                  *taskBridgeHandle // guarded by busNotifyMu
	busNotifyMu                 sync.Mutex
	busNotifyCh                 chan struct{}

	sessions           auth.Sessions
	inFlightMiningExec atomic.Int32

	venueWork    sync.WaitGroup
	venueCtxMu   sync.Mutex
	venueCtx     context.Context
	cancelVenue  context.CancelFunc
	venueClients tradeexec.Clients
	reviews      tradeexec.Preparations
	execution    *tradeexec.VenueServices
	hl           tradeexec.HyperliquidAdapter
	lt           tradeexec.LighterAdapter
	accounts     *tradeaccounts.Book
	Quotas       *providers.QuotaBook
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

// Only initial setup may create the file. Restore must open the verified replacement.
func openCoreDB(ctx context.Context, dbPath string, initialize bool) (_ *sql.DB, _ string, resultErr error) {
	db, err := sql.Open("sqlite", sqliteDSN(dbPath)+"&mode=rw")
	if err != nil {
		return nil, "", err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, db.Close())
		}
	}()
	db.SetMaxOpenConns(1)

	if _, err = db.ExecContext(ctx, `PRAGMA journal_mode=WAL;`); err != nil {
		return nil, "", err
	}
	var schema int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema); err != nil {
		return nil, "", err
	}
	if schema > RemoteOwnerStateSchema {
		return nil, "", errors.New("core state schema is newer than this binary; refusing downgrade")
	}
	if schema > 0 {
		if err = sqliteQuickCheck(ctx, db, "core.sqlite"); err != nil {
			return nil, "", err
		}
	}
	if schema == 0 && !initialize {
		return nil, "", errors.New("uninitialized restored Core database")
	}
	if schema == 0 {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return nil, "", err
		}
		defer tx.Rollback()
		_, err = tx.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE instance(id INTEGER PRIMARY KEY CHECK(id=1), instance_id TEXT NOT NULL, setup TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 0, password_salt BLOB, password_hash BLOB, password_kdf_time INTEGER NOT NULL DEFAULT 0, password_kdf_memory INTEGER NOT NULL DEFAULT 0, password_kdf_threads INTEGER NOT NULL DEFAULT 0, claim_hash BLOB, claim_expires INTEGER);
CREATE TABLE sessions(token_hash TEXT PRIMARY KEY, expires INTEGER NOT NULL);
%s
PRAGMA user_version=%d;`, pauseMigration, StateSchema))
		if err != nil {
			return nil, "", err
		}
		id, err := auth.RandomToken()
		if err != nil {
			return nil, "", err
		}
		setup, _ := json.Marshal(DefaultSetup())
		if _, err = tx.ExecContext(ctx, `INSERT INTO instance(id,instance_id,setup) VALUES(1,?,?)`, id, string(setup)); err != nil {
			return nil, "", err
		}
		if err = tx.Commit(); err != nil {
			return nil, "", err
		}
		if _, err = db.ExecContext(ctx, "PRAGMA synchronous=FULL; PRAGMA wal_checkpoint(TRUNCATE);"); err != nil {
			return nil, "", err
		}
	} else if schema < StateSchema {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return nil, "", e
		}
		defer tx.Rollback()
		if _, e = tx.ExecContext(ctx, fmt.Sprintf(`%s
PRAGMA user_version=%d;`, pauseMigration, StateSchema)); e != nil {
			return nil, "", e
		}
		if e = tx.Commit(); e != nil {
			return nil, "", e
		}
	}
	if err = ensureInstanceKDFColumns(ctx, db); err != nil {
		return nil, "", err
	}
	var id string
	if err = db.QueryRowContext(ctx, "SELECT instance_id FROM instance WHERE id=1").Scan(&id); err != nil {
		return nil, "", err
	}
	return db, id, nil
}

func registerCoreReader(dbPath string, db *sql.DB) *sql.DB {
	sqliteutil.RegisterDB(dbPath, db)
	rdb, _ := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		ReadOnly:     true,
		CacheSizeKB:  -4000,
		MaxOpenConns: 4,
		MaxIdleConns: 2,
	})
	return rdb // reader falls back to the writer if the optional pool is unavailable.
}

func OpenStore(dir string) (_ *Store, resultErr error) {
	return openStoreWithTaskSecrets(dir, providersecrets.Native{})
}

func openStoreWithTaskSecrets(dir string, secrets providersecrets.Source) (*Store, error) {
	return openAuthorizedStore(context.Background(), dir, secrets)
}
func openAuthorizedStore(authorityCtx context.Context, dir string, secrets providersecrets.Source) (_ *Store, resultErr error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = EnsurePrivateDirectory(dir); err != nil {
		return nil, err
	}
	if err = custody.CheckPaperCore(authorityCtx, dir); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, "core.sqlite")
	if err = CheckSourceActive(dir); err != nil {
		return nil, err
	}
	if err = backup.CheckRestoreComplete(dbPath); err != nil {
		return nil, err
	}
	if err = privateFile(dbPath); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, id, err := openCoreDB(ctx, dbPath, true)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, db.Close())
		}
	}()
	store := &Store{Quotas: providers.NewQuotaBook(dir, 0), instanceID: id, accounts: tradeaccounts.OpenBook(dir), db: db, dir: dir, now: time.Now, bootID: update.NewProbe(), rpcAdmission: rpcActivationEnabled, taskSecrets: secrets, busNotifyCh: make(chan struct{})}
	store.feeds = dataplugins.Catalog{LowCredits: store.notifyLowCredits,
		OpenReader: func() (dataplugins.Unsealer, func(), error) { return openPluginReader(store) },
		Dir:        dir, Now: func() time.Time { return store.now() }, ReadPrivate: ReadPrivateFile, WritePrivate: WritePrivateJSON, Seal: store.sealPluginValue, Unseal: store.unsealPluginValue,
		LoadedMarket: func() dataplugins.MarketFeeds {
			if md := store.marketData.current.Load(); md != nil {
				return md
			}
			return nil
		},
		LoadedIntel: func() dataplugins.IntelSources {
			if wi := store.worldIntelSvc.current.Load(); wi != nil {
				return wi
			}
			return nil
		},
		OpenIntel: func() (dataplugins.IntelSources, error) { return store.worldIntelService() }, ValidName: validName,
		Fixture: func() bool { return store.providerFixture }, Transport: func(local bool) http.RoundTripper {
			if store.marketDataTransport != nil {
				return store.marketDataTransport
			}
			return getSharedSafeTransport(local)
		},
	}
	store.deployment = hub.Deployment{
		Catalog: store.hubService, Dir: dir, Secrets: store.taskSecretSource, Now: func() time.Time { return store.now() },
		Tasks: func() (hub.TaskAccess, error) {
			e, err := store.tasksEngine()
			if err != nil {
				return hub.TaskAccess{}, err
			}
			return hub.TaskAccess{GetTask: e.GetTask, ListTasks: e.ListTasks, ListRevisions: e.ListRevisions, CreateTask: e.CreateTask, PauseForScript: e.PauseForScript}, nil
		},
		Research: func() (hub.Scripts, error) { return store.quantLabService() },
		Market:   func() (hub.Watchlists, error) { return store.marketDataService() },
		Desk:     func() (hub.Lessons, error) { return store.deskService() },
		PaperResults: func(ctx context.Context, id string, cutoff int64) ([]float64, error) {
			tr, err := store.tradeService()
			if err != nil {
				return nil, err
			}
			return tr.ClosedPaperPnL(ctx, id, cutoff)
		},
		ImportSkill: store.Memory.ImportHubSkill,
	}
	store.predictionKeys = tradeexec.PredictionKeys{Dir: dir, Seal: store.sealPluginValue, Unseal: store.unsealPluginValue, WritePrivate: WritePrivateJSON}
	store.execution = &tradeexec.VenueServices{
		TradeAccounts: store.tradeAccounts, IsGlobalKillActive: store.isGlobalKillActive,
		Reviews: &store.reviews,

		Accounts:           store.accounts,
		VenueClients:       &store.venueClients,
		Now:                func() time.Time { return store.now() },
		ProviderFixture:    func() bool { return store.providerFixture },
		Closing:            store.closing.Load,
		BeginVenueWork:     store.beginVenueWork,
		FinishVenueWork:    store.venueWork.Done,
		CustodyBackend:     store.custodyBackend,
		LiveCustodyEnabled: store.liveCustodyEnabled,
		ActiveFeeTier:      store.ActiveFeeTier,

		TradeService:                 store.tradeService,
		LoadedOrExistingTradeService: store.loadedOrExistingTradeService,
		RecordTradeNotification:      store.recordTradeNotification,
		NotifyLossGap:                store.notifyLossGap,
	}
	store.funds = wallets.Service{
		ReadPrivate: ReadPrivateFile, WritePrivate: WritePrivateJSON,
		InvalidatePrediction: func() {
			if rt, rErr := store.predictionsService(); rErr == nil && rt != nil {
				rt.Client.InvalidateReadinessCache("")
				rt.Client.InvalidatePositionsCache("")
			}
		},
		Dir: dir, Backend: store.custodyBackend, Live: store.liveCustodyEnabled,
		Fixture: store.execution.ProviderFixture, Now: store.execution.Now, Stopped: store.isGlobalKillActive,
		Accounts: store.accounts, Trading: store.tradeService, Stop: store.syncGlobalKill,
		Tokens: store.solTokens, AccountReader: store.walletAccountReader, QuoteSwap: store.solanaExecution().QuoteSwap,
		Client: store.sharedPublicHTTPClient, CustomTransport: func() bool { return store.marketDataTransport != nil },
		Endpoint: store.feeds.ResolveWatchRPCEndpoint, PublicWatch: store.hl.PublicWatch, PublishWatch: store.publishWatch,
		EVMQuota: store.checkEVMRPCQuota, EVMUsage: store.recordEVMRPCUsage, SolanaUsage: store.recordSolanaRPCUsage,
		ActiveFeeTier: store.ActiveFeeTier,
		Quota: func(ctx context.Context, service, source string) string {
			d, err := store.Quotas.CheckServiceQuotaForSource(ctx, service, source)
			if err != nil {
				return err.Error()
			}
			if !d.Allowed && (d.FailClosed || source != "" && strings.Contains(strings.ToLower(d.Reason), "engine")) {
				return nonEmpty(d.Reason, "quota exceeded")
			}
			return ""
		},
	}
	store.hl = tradeexec.HyperliquidAdapter{
		VenueServices: store.execution,

		LoadedMarketDataService: store.marketData.current.Load,
		Stage4HyperliquidClient: store.stage4HyperliquidClient,
		Stage4MainnetCapped:     store.stage4MainnetCapped,

		IsCustodyGlobalFrozen: store.isCustodyGlobalFrozen,
		LegacySecretKey:       store.pluginSecretKey,
		SyncHyperliquidAddressJournal: func(ctx context.Context, network, address, accountID string) error {
			return store.journalSources().SyncHyperliquidAddressJournal(ctx, network, address, accountID)
		},
	}
	store.lt = tradeexec.LighterAdapter{
		VenueServices:                store.execution,
		IsExternalKillActiveForTrade: store.isExternalKillActiveForTrade,

		SyncJournal: func(ctx context.Context, rec tradeaccounts.Record) {
			if svc, err := store.deskService(); err == nil && svc != nil {
				store.journalSources().SyncLighterVenueAccountToJournal(ctx, svc, rec, store.now().UTC().UnixMilli())
			}
		},
	}

	store.bindAI()
	if err = store.initCSRFSecret(ctx); err != nil {
		return nil, err
	}
	store.hardenSQLiteFilePermissions()
	_ = sqliteutil.EnsureIncrementalVacuum(ctx, db, dbPath, sqliteutil.SafeAutoVacuumMaxBytes)
	store.readDB = registerCoreReader(dbPath, db)
	store.AI.ProbeTaskSecrets(ctx)
	store.AI.RestoreOSProtectedConnections(ctx)
	return store, nil
}
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.closing.Store(true)
		s.closeErr = s.closeResources()
	})
	return s.closeErr
}

// Stop ingress and join producers before detaching the services they call.
// Restore uses the same dependency order while keeping custody available.
func (s *Store) closeWorkspaceServices() error {
	s.stopTaskEventBridge()
	s.hl.CloseHLUserStreams()
	s.lt.CloseLighterUserStreams()
	s.venueCtxMu.Lock()
	if s.cancelVenue != nil {
		s.cancelVenue()
		s.cancelVenue = nil
		s.venueCtx = nil
	}
	s.venueCtxMu.Unlock()
	s.venueWork.Wait()
	s.hl.ResetAccountState()
	s.lt.ResetAccountState()
	s.reviews.Clear()
	taskErr := closeService(&s.taskSlot)
	s.sessions.InvalidateExcept("")
	s.AI.LockAIConnection()
	s.closeCLIMCPBridge()
	v2Err := s.agentV2.detach().Close()
	tgErr := closeService(&s.telegramSvc)
	autoErr := closeService(&s.automationSvc)
	err := errors.Join(taskErr, v2Err, tgErr, autoErr, closeService(&s.tradeSlot),
		closeService(&s.quantLabSvc), closeService(&s.predictionsSvc),
		closeService(&s.worldIntelSvc), closeService(&s.marketData),
		closeService(&s.mcpClientSvc), closeService(&s.deskSvc), closeService(&s.solTokensSvc))
	s.runStoreCloseHooks()
	return err
}

func (s *Store) closeResources() error {
	workspaceErr := s.closeWorkspaceServices()
	s.venueClients.Close()

	hubErr := closeService(&s.catalog)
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
	return errors.Join(hubErr, workspaceErr, cErr, s.Quotas.Close(), s.closeCoreDB())
}

func (s *Store) closeCoreDB() error {
	var readerErr, writerErr error
	if s.readDB != nil {
		readerErr = s.readDB.Close()
		s.readDB = nil
	}
	if s.db != nil {
		sqliteutil.UnregisterDB(s.db)
		writerErr = s.db.Close()
		s.db = nil
	}
	return errors.Join(readerErr, writerErr)
}

var (
	storeCloseHooksMu sync.Mutex
	storeCloseHooks   []func(*Store)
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
	storeCloseHooksMu.Lock()
	hooks := make([]func(*Store), len(storeCloseHooks))
	copy(hooks, storeCloseHooks)
	storeCloseHooksMu.Unlock()
	for _, fn := range hooks {
		fn(s)
	}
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
	if err = commitSetup(ctx, tx, bytes, expected); err != nil {
		return SetupRecord{}, err
	}
	return SetupRecord{Revision: expected + 1, Settings: setup}, nil
}

func commitSetup(ctx context.Context, tx *sql.Tx, data []byte, expected int64) error {
	result, err := tx.ExecContext(ctx, "UPDATE instance SET setup=?,revision=revision+1 WHERE id=1 AND revision=?", string(data), expected)
	if err != nil {
		return metadataWriteError(err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrConflict
	}
	return tx.Commit()
}

// EnsurePrivateDirectory is shared by the owner-run installer and the core.
func EnsurePrivateDirectory(dir string) error {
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

// LockOwnerSetup serializes direct owner setup/recovery writers with an
// enrollment snapshot without taking the running server's instance lock.
func LockOwnerSetup(dir string) (*InstanceLock, error) {
	if err := EnsurePrivateDirectory(dir); err != nil {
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
	if err := EnsurePrivateDirectory(filepath.Dir(path)); err != nil {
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

func ReadPrivateFile(path string) ([]byte, error) {
	if err := EnsurePrivateDirectory(filepath.Dir(path)); err != nil {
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

func (s *Store) taskSecretSource() providersecrets.Source {
	if s.taskSecrets != nil {
		return s.taskSecrets
	}
	return providersecrets.Native{}
}

// PrepareRestoredState only edits verified staging files. Each owner strips
// execution authority before either restore entry point can install a snapshot.
func PrepareRestoredState(ctx context.Context, plan *backup.Restore, stage, dir string, names []string) error {
	plan.ProtectProfile(dir, names)
	owners := map[string]func(context.Context, *sql.Tx) error{
		"core.sqlite":                   resetRestoredOwner,
		"agents.sqlite":                 agents.SuspendRestoredApprovals,
		"tasks/tasks.sqlite":            tasks.SuspendRestoredTasks,
		"automation/automation.sqlite":  automation.SuspendRestoredTriggers,
		"trade/trade.sqlite":            trade.SuspendRestoredBots,
		"predictions/polymarket.sqlite": nil,
		"desk/desk.sqlite":              nil,
	}
	for _, name := range names {
		switch name {
		case "ai-roles.json":
			if err := checkStagedRoles(ctx, stage); err != nil {
				return err
			}
		case "service-quotas.json", "desk/desk.sqlite", "trade/trade.sqlite", "tasks/tasks.sqlite", "predictions/polymarket.sqlite":
			plan.BeforeReplace(func(ctx context.Context) error {
				return checkFinancialRestore(ctx, dir, stage, name)
			})
		}
		// Plain recovery also enters here without encrypted archive verification.
		if name == "service-quotas.json" {
			if err := providers.ValidateQuotaSnapshot(stage); err != nil {
				return fmt.Errorf("prepare restored quotas: %w", err)
			}
		}
		if prepare, ok := owners[name]; ok {
			delete(owners, name)
			if prepare == nil {
				continue
			}
			if err := sqliteutil.PrepareSnapshot(ctx, filepath.Join(stage, filepath.FromSlash(name)), func(ctx context.Context, tx *sql.Tx) error {
				if err := prepare(ctx, tx); err != nil {
					return err
				}
				return verifyRestoredAuthority(ctx, tx, name)
			}); err != nil {
				return fmt.Errorf("prepare restored %s: %w", name, err)
			}
		}
	}
	for name := range owners {
		plan.RequireAbsent(filepath.Join(dir, filepath.FromSlash(name)))
	}
	for _, name := range []string{"claim-code.json", pairingStateFile, "cli-session.json"} {
		plan.Remove(filepath.Join(dir, name))
	}
	return nil
}

func resetRestoredOwner(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > RemoteOwnerStateSchema {
		return errors.New("newer Core schema, refusing downgrade")
	}
	if version == RemoteOwnerStateSchema {
		if err := resetRestoredDevices(ctx, tx); err != nil {
			return err
		}
	}
	for _, table := range []string{"remote_sessions", "sessions", "session_activity", "mcp_tokens"} {
		if err := sqliteutil.ExecIfPresent(ctx, tx, table, "DELETE FROM "+table); err != nil {
			return err
		}
	}
	if err := sqliteutil.ExecIfPresent(ctx, tx, "instance_security_meta", "DELETE FROM instance_security_meta WHERE k IN ('csrf_secret','backup_status_json')"); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE instance SET claim_hash=NULL,claim_expires=NULL")
	return err
}

// Reconcile only the Journal projection after handoff admission, without dispatch.
func recoverManualClose(dir string) trade.ManualCloseRecovery {
	return func(ctx context.Context, f trade.PaperFill, pos trade.PaperPosition) error {
		if err := tasks.CheckManualCloseSubscribers(ctx, dir, f.ID, f.CreatedAt); err != nil {
			return err
		}
		return desk.ReconcileManualClose(ctx, dir, pos, f.Price)
	}
}
