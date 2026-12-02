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
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/mcpclient"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/signer"
	"github.com/fased-ai/fased-app/internal/soltokens"
	"github.com/fased-ai/fased-app/internal/telegram"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/update"
	"github.com/fased-ai/fased-app/internal/worldintel"
	_ "modernc.org/sqlite"
)

type Store struct {
	appUpdates         applicationUpdates
	venueCredentials   venueCredentials
	onchain            *onchainRuntime   // Explicit controlled constructor only; ordinary/live admission stays closed.
	wenMining          *wenMiningRuntime // Explicit controlled constructor only; mining activation stays OFF.
	installationSource atomic.Uint32     // Verified installer class, never a browser preference.

	rpcCheckFixture               func(context.Context, RPCCheckRequest) (RPCCheckResult, error) // Tests only; never configuration or IPC.
	providerFixture               bool
	providerOnlyFixture           bool         // Installed provider proof never grants paper/mining/signer fixture authority.
	rpcAdmission                  bool         // Disabled in ordinary constructors; tests only.
	walletReadFixture             walletReader // Compiled Go tests only; never configuration or IPC.
	walletReadMu                  sync.Mutex
	sessionFixture                bool
	aiMu                          sync.Mutex
	chatEpoch                     atomic.Uint64
	progressMu                    sync.Mutex
	aiProgress                    map[string]string
	newsMu                        sync.Mutex
	provider                      providerState
	taskSecrets                   providersecrets.Source
	providerVaultFault            func() error // Controlled interruption tests only; never configuration or IPC.
	persistentTaskAccessAvailable bool
	pilot                         openAIPilotState // No ordinary constructor configures a target.
	db                            *sql.DB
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
	dataPlugins                   *dataPluginsDoc
	enforceDataPlugins            bool
	custodyMu                     sync.Mutex
	custodySvc                    *custody.Service
	custodySock                   *custody.SocketServer
	custodySocketPath             string
	custodyClient                 *custody.SocketClient
	custodyOwnerSocketPath        string
	custodyOwnerClient            *custody.SocketClient
	allowLiveCustody              bool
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
	fixture                       func(context.Context, signer.Request) (signer.Response, error)
	protectedOwnerUID             int  // Verified Local OS-owner identity; never wallet authority.
	custodyOwnerUID               int  // Verified custody signer OwnerUID for loopback peer-UID auth checks; never wallet authority.
	unconfiguredProtectedSigner   bool // Verified pre-wallet configuration; it does not prove the signer directory is empty.
	custodyOwnerSupported         bool
	custodyOwnerKey               bool                                                               // Owner-input provenance, distinct from disposable fixtures.
	custodyPackageLocation        string                                                             // Exact package signer profile; public routing metadata only.
	custodyPackageID              string                                                             // Public package identifier for owner SSH.
	custodyNetwork                string                                                             // Public immutable v2 configuration; no key material.
	researchRead                  func(context.Context, researchFactResult) (json.RawMessage, error) // Test-only local projection fault; never configuration/IPC.
	busNotifyCh                   chan struct{}
}

func (s *Store) notifyReactiveBus() {
	if s == nil || s.busNotifyCh == nil {
		return
	}
	select {
	case s.busNotifyCh <- struct{}{}:
	default:
	}
}

func sqliteDSN(dbPath string) string {
	return sqliteFileURI(dbPath, "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)")
}

func OpenStore(dir string) (_ *Store, resultErr error) {
	return openStoreWithTaskSecrets(dir, providersecrets.Native{})
}

func openStoreWithTaskSecrets(dir string, secrets providersecrets.Source) (_ *Store, resultErr error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = preflightOpenAIPilotBinding(dir, compiledOpenAIPilotBinding, openAIPilotActivationEnabled); err != nil {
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
		_, err = tx.ExecContext(ctx, `CREATE TABLE instance(id INTEGER PRIMARY KEY CHECK(id=1), instance_id TEXT NOT NULL, setup TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 0, password_salt BLOB, password_hash BLOB, claim_hash BLOB, claim_expires INTEGER);
CREATE TABLE sessions(token_hash TEXT PRIMARY KEY, expires INTEGER NOT NULL);
PRAGMA user_version=1;`)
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
	}
	if schema <= 1 {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		b, _ := json.Marshal(defaultAccounts())
		if _, e = tx.ExecContext(ctx, `CREATE TABLE accounts(id INTEGER PRIMARY KEY CHECK(id=1),document TEXT NOT NULL,revision INTEGER NOT NULL DEFAULT 0);`); e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO accounts(id,document) VALUES(1,?)", string(b)); e != nil {
			return nil, e
		}
		if _, e = tx.ExecContext(ctx, "PRAGMA user_version=2"); e != nil {
			return nil, e
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
	}
	if schema <= 2 {
		tx, e := db.BeginTx(ctx, nil)
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		if _, e = tx.ExecContext(ctx, pauseMigration); e != nil {
			return nil, e
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
	}
	if schema <= 3 {
		if err = migrateAgents(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 4 {
		if err = migrateAgentAI(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 5 {
		if err = migrateTaskAI(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 6 {
		if err = migrateAIConnections(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 7 {
		if err = migrateAgentNews(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 8 {
		if err = migrateAIAdmission(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 9 {
		if err = migrateWENPaper(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 10 {
		if err = migrateWENResearch(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 11 {
		if err = migrateWENResearchAI(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 12 {
		if err = migrateWENResearchLoop(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 13 {
		if err = migrateWENSessions(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 14 {
		if err = migrateWENFixtureRuns(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 15 {
		if err = migratePlaybooks(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 16 {
		if err = migrateTaskCalendar(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 17 {
		if err = migrateTaskCron(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 18 {
		if err = migrateAgentChat(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 19 {
		if err = migrateAccountRPC(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 20 {
		if err = migrateProviderRPC(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 21 {
		if err = migrateManagedKeys(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 22 {
		if err = migrateProviderAccounts(ctx, db, dir); err != nil {
			return nil, err
		}
	}
	if schema <= 23 {
		if err = migrateProviderModels(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 24 {
		if err = migrateNativeProviders(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 25 {
		if err = migrateSignInPlan(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 26 {
		if err = migrateLocalProviders(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 27 {
		if err = migrateNewsWatch(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 28 {
		if err = migrateTaskAnalysis(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 29 {
		if err = migrateStrategies(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 30 {
		if err = migrateOnchain(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 31 {
		if err = migrateManagedSwaps(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 32 {
		if err = migrateVenueCredentials(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 34 {
		if err = migrateApplicationUpdates(ctx, db); err != nil {
			return nil, err
		}
	}
	if schema <= 35 {
		if err = migrateOrdinaryCustody(ctx, db, dir); err != nil {
			return nil, err
		}
	}
	if schema == 0 {
		if _, err = db.ExecContext(ctx, "PRAGMA synchronous=FULL; PRAGMA wal_checkpoint(TRUNCATE);"); err != nil {
			return nil, err
		}
	}
	if _, _, err = readAgents(ctx, db); err != nil {
		return nil, err
	}
	store := &Store{db: db, dir: dir, now: time.Now, bootID: update.NewProbe(), rpcAdmission: rpcActivationEnabled, provider: providerState{apiCredentials: providerActivationEnabled}, taskSecrets: secrets, busNotifyCh: make(chan struct{}, 1)}
	if err = store.recoverOnchain(ctx); err != nil {
		return nil, err
	}
	if err = store.recoverWENMining(ctx); err != nil {
		return nil, err
	}
	if err = db.QueryRowContext(ctx, "SELECT instance_id FROM instance WHERE id=1").Scan(&store.instanceID); err != nil {
		return nil, err
	}
	if _, err = store.UpdatePause(ctx, update.CorePauseCommand{Action: "status", ProbeID: update.NewProbe()}); err != nil {
		return nil, err
	}
	if err = store.recoverWENSessions(ctx); err != nil {
		return nil, err
	}
	if err = store.recoverWENFixtureRuns(ctx); err != nil {
		return nil, err
	}
	if err = store.bindOpenAIPilot(compiledOpenAIPilotBinding, openAIPilotActivationEnabled); err != nil {
		return nil, err
	}
	if err = store.restoreTaskAccess(ctx); err != nil {
		return nil, err
	}
	if err = store.initCSRFSecret(ctx); err != nil {
		return nil, err
	}
	store.hardenSQLiteFilePermissions()
	store.probeTaskSecrets(ctx)
	store.restoreOSProtectedConnections(ctx)
	return store, nil
}
func (s *Store) Close() error {
	clearStoreSignal(s)
	s.closeApplicationChecks()
	s.closeVenueCredentials()
	s.lockAIConnection()
	evictCodexAppServerSessions()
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
	s.automationMu.Lock()
	auto := s.automationSvc
	s.automationSvc = nil
	s.telegramSvc = nil
	s.automationMu.Unlock()
	var autoErr error
	if auto != nil {
		autoErr = auto.Close()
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
	hlErr := s.clearHyperliquidRuntime()
	return errors.Join(v2Err, mdErr, decErr, mcpCErr, wiErr, autoErr, qlErr, dkErr, trErr, stErr, cErr, hlErr, s.db.Close())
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
