package core

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tailnet"
	"github.com/fased-ai/fased-app/internal/trade"
)

type Server struct {
	Store            *Store
	HTTP             *http.Server
	Listener         net.Listener
	IPC              net.Listener
	IPCServer        *http.Server
	Remote           net.Listener
	RemoteHTTP       *http.Server
	Lock             *InstanceLock
	URL              string
	agentFixture     bool
	dir              string
	ipcNetwork       string
	ipcAddress       string
	serverCtx        context.Context
	serverCancel     context.CancelFunc
	taskCancel       context.CancelFunc
	taskDone         chan struct{}
	backgroundOnce   sync.Once
	backgroundMu     sync.Mutex
	closeOnce        sync.Once
	closeDone        chan struct{}
	closeErr         error
	deferBackground  bool
	selfUpdateMu     sync.Mutex
	selfUpdateCancel context.CancelFunc
	selfUpdateDone   chan struct{}
}

func Start(ctx context.Context, dir, listen, publicOrigin string, assets fs.FS, custodyConfig ...string) (*Server, error) {
	return start(ctx, dir, listen, publicOrigin, assets, false, custodyConfig...)
}

func start(ctx context.Context, dir, listen, publicOrigin string, assets fs.FS, fixture bool, custodyConfig ...string) (*Server, error) {
	return startModesWithTaskSecrets(ctx, dir, listen, publicOrigin, assets, fixture, providersecrets.Native{}, false, custodyConfig...)
}

func startModesWithTaskSecrets(ctx context.Context, dir, listen, publicOrigin string, assets fs.FS, fixture bool, taskSecrets providersecrets.Source, providerOnly bool, custodyConfig ...string) (*Server, error) {
	return prepareServer(ctx, dir, listen, publicOrigin, assets, fixture, taskSecrets, providerOnly, false, custodyConfig...)
}

// PrepareInstalled opens the instance but delays workers until the isolated
// signer and execution restrictions have been configured by the launcher.
func PrepareInstalled(ctx context.Context, dir, listen, publicOrigin string, assets fs.FS, custodyConfig ...string) (*Server, error) {
	return prepareServer(ctx, dir, listen, publicOrigin, assets, false, providersecrets.Native{}, false, true, custodyConfig...)
}

func prepareServer(ctx context.Context, dir, listen, publicOrigin string, assets fs.FS, fixture bool, taskSecrets providersecrets.Source, providerOnly, deferBackground bool, custodyConfig ...string) (*Server, error) {

	host, _, err := net.SplitHostPort(listen)
	if err != nil || !httpapi.IsLoopbackHost(host) {
		return nil, errors.New("listen address must be an explicit loopback IP and port")
	}
	if err = EnsurePrivateDirectory(dir); err != nil {
		return nil, err
	}
	if err = CheckSourceActive(dir); err != nil {
		return nil, err
	}
	authority, err := custody.PaperAuthorityPath(dir)
	if err != nil {
		return nil, err
	}
	lock, err := lockProfile(filepath.Join(dir, "instance.lock"), authority != "")
	if err != nil {
		return nil, err
	}
	if err = CheckSourceActive(dir); err != nil {
		lock.Close()
		return nil, err
	}
	if err = custody.CheckPaperCore(ctx, dir); err != nil {
		lock.Close()
		return nil, err
	}
	if err = checkColdFinancialWAL(ctx, dir); err != nil {
		lock.Close()
		return nil, err
	}
	var history trade.PaperHistory
	var generation uint64
	if authority != "" {
		generation = custody.PaperGeneration(ctx)
		if generation == 0 {
			lock.Close()
			return nil, errors.New("missing Paper generation")
		}
		if err = checkGenerationHandoff(ctx, dir, custody.PaperReview(ctx), &history, generation); err != nil {
			lock.Close()
			return nil, err
		}
	}
	if deferBackground {
		sqliteutil.ConfigureCoreSync(lock.file)
	}
	store, err := openAuthorizedStore(ctx, dir, taskSecrets)
	if err != nil {
		lock.Close()
		return nil, err
	}
	store.reviewedHistory = history
	store.pairedPaper = authority != ""
	store.paperGeneration = generation
	store.providerFixture = fixture
	store.providerOnlyFixture = providerOnly
	if fixture {
		store.rpcAdmission = false
		store.AI.Disable()
	}
	failed := true
	defer func() {
		if failed {
			store.Close()
			lock.Close()
		}
	}()
	if len(custodyConfig) > 0 {
		return nil, errors.New("legacy --custody-config is retired; use --custody-socket (Custody V2)")
	}
	if err = func() error {
		setupLock, err := LockOwnerSetup(dir)
		if err != nil {
			return err
		}
		defer setupLock.Close()
		claimed, err := store.Claimed(ctx)
		if err != nil {
			return err
		}
		if !claimed {
			_, err = store.IssueClaimCode(ctx)
		}
		return err
	}(); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return nil, err
	}
	baseURL := "http://" + listener.Addr().String()
	handler, err := NewHTTPHandler(store, baseURL, publicOrigin, assets)
	if err != nil {
		listener.Close()
		return nil, err
	}
	serverCtx, serverCancel := context.WithCancel(context.Background())
	baseCtx := func(net.Listener) context.Context { return serverCtx }
	httpErrLog := slog.NewLogLogger(coreLogger.Handler(), slog.LevelError)
	server := &Server{
		Store:        store,
		Listener:     listener,
		Lock:         lock,
		URL:          baseURL,
		dir:          dir,
		serverCtx:    serverCtx,
		serverCancel: serverCancel,
		HTTP:         &http.Server{Handler: handler, BaseContext: baseCtx, ErrorLog: httpErrLog, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 * 1024},
	}
	ipc, network, address, err := listenIPC(dir, store.instanceID)
	if err != nil {
		serverCancel()
		listener.Close()
		return nil, err
	}
	server.IPC = ipc
	server.ipcNetwork = network
	server.ipcAddress = address
	server.IPCServer = &http.Server{Handler: privateIPCHandler(handler), BaseContext: baseCtx, ErrorLog: httpErrLog, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 * 1024}
	if err = server.writeEndpoint(); err == nil {
		err = handler.initLocalBootstrapNonce(dir)
		if err != nil {
			_ = os.Remove(filepath.Join(dir, "endpoint.json"))
		}
	}
	if err != nil {
		serverCancel()
		listener.Close()
		ipc.Close()
		return nil, err
	}
	store.pauseForRestore = server.pauseForRestore
	handler.agentFixture = fixture
	server.agentFixture = fixture
	server.deferBackground = deferBackground
	if !deferBackground {
		server.StartBackground()
	}
	failed = false
	return server, nil
}

// StartBackground is called once during configuration, before serving HTTP.
// Attach the keeper context before recovering tasks that can load the engine.
func (s *Server) StartBackground() {
	s.backgroundOnce.Do(func() {
		s.deferBackground = false
		ctx := s.serverCtx
		if err := s.Store.recoverInterruptedResume(ctx); err != nil {
			slog.Warn("interrupted trading resume requires reconciliation")
		}
		if err := s.Store.recoverVenueAccounts(ctx, ""); err != nil {
			slog.Warn("venue accounts awaiting signer reconciliation")
		}
		if !s.agentFixture {
			s.Store.startWENMiningSelfKeeper(ctx)
		}
		s.startAgentTasks()
		s.Store.startTasksEngine(ctx)
		if !s.agentFixture && marketdata.RecorderEnabled(ctx, s.Store.dir) {
			_, _ = s.Store.marketDataService()
		}
	})
}

// Subscribe before checking readiness so a concurrent activation cannot be lost.
func (s *Server) waitForService(ctx context.Context, ready func() bool) bool {
	for ctx.Err() == nil {
		notify := s.Store.busNotifyChannel()
		if ready() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-notify:
		}
	}
	return false
}

func stateExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func waitDelay(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return ctx.Err() == nil
	}
}

func evaluateSweep[T any](health *workerHealth, ctx context.Context, label string, timeout time.Duration, run func(context.Context) (T, error)) {
	health.check(ctx, label, timeout, 15*time.Second, func(work context.Context) error {
		_, err := run(work)
		if err != nil && !errors.Is(err, context.Canceled) {
			warnBackground(label+" sweep held", err)
		}
		return err
	})
}

func repeatWork(ctx context.Context, interval time.Duration, immediate bool, run func(context.Context)) {
	if immediate && ctx.Err() == nil {
		run(ctx)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run(ctx)
		}
	}
}

func (s *Server) startAgentTasks() {
	ctx, cancel := context.WithCancel(context.Background())
	s.taskCancel = cancel
	s.taskDone = make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() { s.Store.runPortfolioDrawdownMonitor(ctx) })
	launch := func(name string, work func(context.Context)) {
		wg.Go(func() {
			s.Store.workers.supervise(ctx, name, work)
		})
	}
	if !s.agentFixture {
		launch("hl-markets-warmup", s.Store.hl.WarmHyperliquidMarketsCache)
		launch("provider-model-refresh", func(ctx context.Context) {
			if !waitDelay(ctx, 5*time.Second) {
				return
			}
			s.Store.AI.RunModelRefresh(ctx)
		})
		launch("automation-evaluator", func(ctx context.Context) {
			var (
				feeds            marketdata.EvaluatorFeeds
				intel            automation.IntelFeed
				schedule         automation.SweepSchedule
				alertReconcileCh = make(chan struct{}, 1)
			)
			defer intel.Close()
			defer feeds.Close()
			defer schedule.Stop()
			activeService := func() *automation.Service {
				svc, _ := s.Store.automationSvc.existing(s.Store, "automation", s.Store.automationService)
				return svc
			}
			if !s.waitForService(ctx, func() bool {
				return activeService() != nil || s.Store.loadedOrExistingTradeService() != nil
			}) {
				return
			}
			runSweep := func(scope automation.SweepScope) {
				if ctx.Err() != nil || s.Store.restorePending.Load() || !s.Store.maintenance.TryRLock() {
					return
				}
				defer s.Store.maintenance.RUnlock()
				if svc := activeService(); svc != nil {
					evaluateSweep(&s.Store.workers, ctx, "automation evaluator", 30*time.Second, func(c context.Context) (automation.SweepResult, error) {
						return svc.EvaluateScope(c, scope)
					})
				}
				if scope == automation.SweepAll || scope == automation.SweepMarket {
					if ts := s.Store.loadedOrExistingTradeService(); ts != nil {
						evaluateSweep(&s.Store.workers, ctx, "trade evaluator", 15*time.Second, ts.EvaluateActive)
						s.Store.workers.check(ctx, "solana triggers", 15*time.Second, 15*time.Second, func(trigCtx context.Context) error {
							_, err := s.Store.evaluateSolanaTriggers(trigCtx, ts)
							return err
						})
					}
				}
			}

			changed := func() {
				select {
				case alertReconcileCh <- struct{}{}:
				default:
				}
			}
			alertsChanged := serviceHook((*automation.Service).SetTriggersChangedHook, changed)
			paperChanged := serviceHook((*trade.Service).SetPaperStateChangedHook, changed)
			defer paperChanged(nil)
			defer alertsChanged(nil)
			reconcileAlertFeeds := func() {
				svc := activeService()
				ts := s.Store.loadedOrExistingTradeService()
				if svc != nil || ts != nil {
					feeds.Attach(s.Store.marketData.current.Load())
				} else {
					feeds.Attach(nil)
				}
				if svc != nil {
					intel.Attach(s.Store.worldIntelSvc.current.Load())
				} else {
					intel.Attach(nil)
				}
				alertsChanged(svc)
				paperChanged(ts)
				if s.Store.providerFixture {
					return
				}
				var alerts, paper marketdata.TargetQuery
				if svc != nil {
					alerts = svc.ActiveFeedTargets
				}
				if ts != nil {
					paper = ts.ActivePaperFeedTargets
				}
				feeds.RefreshTargets(ctx, s.Store.marketDataService, alerts, paper)
			}
			// A tick may have partially applied. Never replay it or log payloads.
			// Report once per consumer until the next periodic record sweep.
			var paperHeld, alertHeld bool
			reportTick := func(consumer string, err error, held *bool) {
				if err == nil || *held || ctx.Err() != nil {
					return
				}
				*held = true
				coreLogger.Warn("tick evaluation incomplete, awaiting record sweep", "consumer", consumer, "timeout", errors.Is(err, context.DeadlineExceeded))
			}
			notifyCh := s.Store.busNotifyChannel()
			reconcileAlertFeeds()
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ctx.Done():
					return
				case <-notifyCh:
					notifyCh = s.Store.busNotifyChannel()
					reconcileAlertFeeds()
				case <-alertReconcileCh:
					reconcileAlertFeeds()
				case ev, ok := <-feeds.Events:
					u := feeds.Observe(ctx, s.Store.marketData.current.Load(), ev, ok)
					if (u.Mids != nil || u.Price > 0) && !s.Store.restorePending.Load() && s.Store.maintenance.TryRLock() {
						func() {
							defer s.Store.maintenance.RUnlock()
							if ts := s.Store.loadedOrExistingTradeService(); ts != nil {
								tickCtx, stopTick := context.WithTimeout(ctx, 2*time.Second)
								var tickErr error
								if u.Mids != nil {
									_, tickErr = ts.ProcessAllMids(tickCtx, u.Venue, u.Mids, u.AtSec)
								} else {
									_, tickErr = ts.ProcessTick(tickCtx, u.Venue, u.Symbol, u.Price, u.AtSec)
								}
								stopTick()
								reportTick("paper", tickErr, &paperHeld)
							}
							if u.Price <= 0 {
								return
							}
							if svc := activeService(); svc != nil {
								tickCtx, stopTick := context.WithTimeout(ctx, 2*time.Second)
								_, tickErr := svc.EvaluateTick(tickCtx, u.Venue, u.Symbol, u.Price, time.Unix(u.AtSec, 0))
								stopTick()
								reportTick("automation", tickErr, &alertHeld)
							}
						}()
					}
					if u.Refresh {
						schedule.Market.Reset()
					}
				case <-schedule.Market.Ready():
					runSweep(automation.SweepMarket)
				case ev, ok := <-intel.Events:
					if intel.Refresh(ctx, s.Store.worldIntelSvc.current.Load(), ev, ok) {
						schedule.Intel.Reset()
					}
				case <-schedule.Intel.Ready():
					runSweep(automation.SweepIntel)
				case <-ticker.C:
					reconcileAlertFeeds()
					runSweep(automation.SweepAll)
					paperHeld, alertHeld = false, false
				}
			}
		})
		launch("telegram-poller", func(ctx context.Context) {
			autoDB := filepath.Join(s.Store.dir, "automation", "automation.sqlite")
			for s.waitForService(ctx, func() bool { return s.Store.telegramSvc.current.Load() != nil || stateExists(autoDB) }) {
				tg, err := s.Store.telegramService()
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					warnBackground("telegram poller initialization held", err)
					if !waitDelay(ctx, 10*time.Second) {
						return
					}
					continue
				}
				tg.RunPollingLoop(ctx)
				return
			}
		})
		launch("worldintel-sync", func(ctx context.Context) {
			intelDB := filepath.Join(s.Store.dir, "worldintel", "intel.sqlite")
			hasIntel := func() bool { return s.Store.worldIntelSvc.current.Load() != nil || stateExists(intelDB) }
			if hasIntel() {
				if !waitDelay(ctx, 4*time.Second) {
					return
				}
			} else if !s.waitForService(ctx, hasIntel) {
				return
			}
			repeatWork(ctx, 10*time.Minute, true, func(ctx context.Context) {
				if s.Store.feeds.EnabledWorldIntelPluginCount() == 0 {
					return
				}
				svc, err := s.Store.worldIntelService()
				if err != nil {
					warnBackground("worldintel background service held", err)
					return
				}
				syncCtx, stop := context.WithTimeout(ctx, 25*time.Second)
				res, syncErr := svc.SyncDue(syncCtx)
				stop()
				if syncErr != nil && !errors.Is(syncErr, context.Canceled) {
					warnBackground("worldintel background sync held", syncErr)
				} else if len(res.Errors) > 0 {
					coreLogger.Warn("worldintel background sync partial source errors", "count", len(res.Errors))
				}
			})
		})
		launch("worldintel-live-lanes", s.Store.runWorldIntelLiveLanes)
		if len(s.Store.feeds.EnabledMarketPluginIDs()) > 0 {
			if md, mErr := s.Store.marketDataService(); mErr == nil && md != nil {
				md.StartBackgroundSync(ctx)
			}
		}
	}

	launch("notifications-bridge", s.Store.runNotificationsBridge)
	launch("sqlite-wal-checkpoint", func(ctx context.Context) {
		report := func(message string, err error) {
			if err != nil && !errors.Is(err, context.Canceled) {
				warnBackground(message, err)
			}
		}
		repeatWork(ctx, 15*time.Minute, false, func(ctx context.Context) {
			c, stop := context.WithTimeout(ctx, 15*time.Second)
			report("sqlite WAL checkpoint failed", s.Store.CheckpointWAL(c))
			stop()
			if mdSvc := s.Store.marketData.current.Load(); mdSvc != nil {
				mc, mStop := context.WithTimeout(ctx, 10*time.Second)
				report("marketdata retention held", mdSvc.MaintainHistory(mc))
				mStop()
			}
			ac, aStop := context.WithTimeout(ctx, 10*time.Second)
			defer aStop()
			_, err := s.Store.History.PruneAgentHistoryByProfile(ac)
			report("agent history retention prune held", err)
			if tEng := s.Store.loadedTasksEngine(); tEng != nil {
				report("tasks retention prune held", tEng.MaintainHistory(ac))
			}
			if solSvc := s.Store.solTokensSvc.current.Load(); solSvc != nil {
				_, _, err := solSvc.PruneCache(ac, 10000, 2000)
				report("soltokens cache prune held", err)
			}
			if wiSvc := s.Store.worldIntelSvc.current.Load(); wiSvc != nil {
				report("worldintel retention prune held", wiSvc.PruneRetention(ac))
			}
		})
	})
	go func() {
		wg.Wait()
		close(s.taskDone)
	}()
}
func (s *Server) Serve() error {
	errorsC := make(chan error, 4)
	go func() { errorsC <- s.HTTP.Serve(s.Listener) }()
	go func() { errorsC <- s.IPCServer.Serve(s.IPC) }()
	if s.RemoteHTTP != nil {
		go func() { errorsC <- s.RemoteHTTP.Serve(s.Remote) }()
	}
	err := <-errorsC
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close starts one shutdown. The deadline bounds each caller's wait, while
// the shutdown retains the database and instance lock until workers finish.
func (s *Server) Close(ctx context.Context) error {
	s.closeOnce.Do(func() {
		s.closeDone = make(chan struct{})
		s.Store.closing.Store(true)
		if s.serverCancel != nil {
			s.serverCancel()
		}
		go func() {
			defer close(s.closeDone)
			// Join any in-progress startup before accessing its resources.
			s.backgroundOnce.Do(func() {})
			s.closeErr = s.closeResources(ctx)
		}()
	})
	select {
	case <-s.closeDone:
		return s.closeErr
	case <-ctx.Done():
		// A completed close has a stable result even for a canceled retry.
		select {
		case <-s.closeDone:
			return s.closeErr
		default:
			return ctx.Err()
		}
	}
}

// Join periodic producers before replacing any database. Serialize against shutdown.
func (s *Server) pauseForRestore() func() {
	s.backgroundMu.Lock()
	active := s.taskCancel != nil
	var updater *SelfUpdateController
	if h, ok := s.HTTP.Handler.(*HTTPHandler); ok {
		updater = h.selfUpdate.Load()
	}
	s.stopBackground()
	return func() {
		defer s.backgroundMu.Unlock()
		if s.Store.db == nil || s.serverCtx.Err() != nil || s.Store.closing.Load() {
			return
		}
		if active {
			s.startAgentTasks()
			s.Store.startTasksEngine(s.serverCtx)
		}
		if updater != nil {
			s.ConfigureSelfUpdate(updater.cfg)
		}
	}
}

func (s *Server) stopBackground() {
	s.selfUpdateMu.Lock()
	suCancel := s.selfUpdateCancel
	suDone := s.selfUpdateDone
	s.selfUpdateCancel = nil
	s.selfUpdateDone = nil
	s.selfUpdateMu.Unlock()
	if suCancel != nil {
		suCancel()
		if suDone != nil {
			<-suDone
		}
	}
	if s.taskCancel != nil {
		s.taskCancel()
		<-s.taskDone
	}
}
func (s *Server) closeResources(ctx context.Context) error {
	s.backgroundMu.Lock()
	s.stopBackground()
	s.backgroundMu.Unlock()
	err := errors.Join(s.HTTP.Shutdown(ctx), s.IPCServer.Shutdown(ctx))
	if s.RemoteHTTP != nil {
		err = errors.Join(err, s.RemoteHTTP.Shutdown(ctx))
		_ = s.RemoteHTTP.Close()
	}
	if err != nil {
		_ = s.HTTP.Close()
		_ = s.IPCServer.Close()
	}
	// Shutdown only knows about listeners handed to Serve. A prepared
	// server may be closed before Serve starts, including a failed launch.
	for _, listener := range []net.Listener{s.Listener, s.IPC, s.Remote} {
		if listener != nil {
			if e := listener.Close(); e != nil && !errors.Is(e, net.ErrClosed) {
				err = errors.Join(err, e)
			}
		}
	}
	// Keep a stale endpoint harmless: clients verify the instance ID before sending credentials.
	_ = os.Remove(filepath.Join(s.dir, "endpoint.json"))
	_ = os.Remove(filepath.Join(s.dir, localBootstrapNonceFile))
	// A manual run may still be writing its receipt after HTTP has closed.
	if e := s.Store.taskSlot.current.Load(); e != nil {
		e.Stop()
	}
	cpCtx, cpCancel := context.WithTimeout(context.Background(), 3*time.Second)
	if cpErr := s.Store.CheckpointWALOnShutdown(cpCtx); cpErr != nil {
		warnBackground("sqlite WAL shutdown checkpoint incomplete", cpErr)
	}
	cpCancel()
	return errors.Join(err, s.Store.Close(), s.Lock.Close())
}

func (s *Server) writeEndpoint() error {
	if s.dir == "" || s.ipcAddress == "" {
		return nil
	}
	h := s.HTTP.Handler.(*HTTPHandler)
	return WritePrivateJSON(filepath.Join(s.dir, "endpoint.json"), Endpoint{
		URL:             s.URL,
		InstanceID:      s.Store.instanceID,
		Network:         s.ipcNetwork,
		Address:         s.ipcAddress,
		PublicOrigin:    h.publicOriginURL(),
		RemoteTransport: h.effectiveRemoteTransport(),
	})
}

// ConfigureConnection is called before Serve using the installed service's host
// profile. A browser preference can never change this runtime descriptor.
func (s *Server) ConfigureConnection(location string, owner ...int) error {
	return s.ConfigureConnectionWithTransport(location, "", owner...)
}

// ConfigureConnectionWithTransport binds the runtime host location and optional
// Remote ingress transport ("tailscale", "cloudflare", "domain", "proxy", "ssh").
func (s *Server) ConfigureConnectionWithTransport(location, remoteTransport string, owner ...int) error {
	if location != "local" && location != "remote" {
		return errors.New("instance location must be local or remote")
	}
	if remoteTransport != "" && location != "remote" {
		return errors.New("remote transport requires a remote instance location")
	}
	switch remoteTransport {
	case "", "tailscale", "cloudflare", "domain", "proxy", "ssh":
	default:
		return errors.New("unsupported remote transport")
	}
	uid := 0
	if len(owner) > 1 {
		return errors.New("one installed owner identity is required")
	}
	if len(owner) == 1 {
		uid = owner[0]
	}
	if s.Store != nil && s.Store.unconfiguredProtectedSigner && uid != s.Store.protectedOwnerUID {
		return errors.New("verified pre-wallet owner identity required")
	}
	managedCustody := s.Store != nil && (s.Store.custodyNetwork != "" || s.Store.unconfiguredProtectedSigner)
	managedLocal := location == "local" && managedCustody
	if uid < 0 || int64(uid) > 4294967294 || (uid > 0 && location != "remote" && !managedLocal) {
		return errors.New("dedicated owner identity requires a verified managed profile and a valid UID")
	}
	h := s.HTTP.Handler.(*HTTPHandler)
	switch remoteTransport {
	case "tailscale":
		if h.publicHost == "" {
			return errors.New("Tailscale transport requires --public-origin")
		}
		if _, _, err := tailnet.Origin("https://" + h.publicHost); err != nil {
			return errors.New("Tailscale transport requires a .ts.net --public-origin")
		}
	case "cloudflare", "domain", "proxy":
		if h.publicHost == "" {
			return errors.New("proxy transport requires an exact HTTPS --public-origin")
		}
	case "ssh":
		if h.publicHost != "" {
			return errors.New("SSH tunnel transport cannot be combined with --public-origin")
		}
	}
	useTailscale := location == "remote" && h.publicHost != "" && (remoteTransport == "" || remoteTransport == "tailscale")
	if useTailscale {
		if s.RemoteHTTP != nil {
			return errors.New("Remote ingress is already configured")
		}
		listener, err := tailnet.Listen(s.dir)
		if err != nil {
			return err
		}
		s.Remote = listener
		h.remoteIngress = true
		h.remoteProxyTrust = false
		h.remoteTransport = "tailscale"
		s.RemoteHTTP = &http.Server{Handler: h.remoteProxy(tailnet.WhoIs), BaseContext: func(net.Listener) context.Context { return s.serverCtx }, ConnContext: tailnet.ConnContext, ErrorLog: slog.NewLogLogger(coreLogger.Handler(), slog.LevelError), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 * 1024}
	} else if location == "remote" && (remoteTransport == "cloudflare" || remoteTransport == "domain" || remoteTransport == "proxy") {
		h.remoteIngress = false
		h.remoteProxyTrust = true
		h.remoteTransport = remoteTransport
	} else if location == "remote" {
		h.remoteIngress = false
		h.remoteProxyTrust = false
		h.remoteTransport = "ssh"
	} else {
		h.remoteIngress = false
		h.remoteProxyTrust = false
		h.remoteTransport = ""
	}
	h.instanceLocation, h.instanceOwnerUID = location, uid
	h.instanceOwnerKind = ""
	if uid > 0 && managedCustody {
		h.instanceOwnerKind = "custody"
	}
	return s.writeEndpoint()
}

// ConfigureInstallationSource is called only after main verifies its installed
// sandbox/configuration. Preferences, account metadata and HTTP cannot set it.
func (s *Server) ConfigureInstallationSource(source string) error {
	var value uint32
	switch source {
	case "":
	case "local":
		value = 1
	case "remote":
		value = 2
	default:
		return errors.New("unknown installation source")
	}
	if s.Store == nil {
		return errors.New("core store unavailable")
	}
	s.Store.installationSource.Store(value)
	return nil
}

// ConfigureRequirePassword switches Local instances from instant loopback
// auto-entry back to explicit launch links or owner passwords.
func (s *Server) ConfigureRequirePassword(v bool) {
	s.HTTP.Handler.(*HTTPHandler).SetRequirePassword(v)
}

// ConfigureCustodySocket routes all custody operations through an external isolated
// fased-signer daemon over Unix socket so core never holds or opens signer-vault/.
func (s *Server) ConfigureCustodySocket(sockPath string) {
	if s == nil || s.Store == nil {
		return
	}
	s.Store.ConfigureCustodySocket(sockPath)
	// Installed runtimes attach the isolated signer after Start. At that
	// point the first keeper check may have deferred for lack of custody.
	// Resume existing state without creating mining storage on new installs.
	if s.deferBackground || strings.TrimSpace(sockPath) == "" || s.agentFixture || s.serverCtx == nil || s.serverCtx.Err() != nil || s.Store.loadedWENMiningEngine() != nil {
		return
	}
	if info, err := os.Stat(filepath.Join(s.Store.dir, "mining", "mining.sqlite")); err == nil && info.Mode().IsRegular() {
		s.Store.startWENMiningSelfKeeper(s.serverCtx)
	}
}

// ConfigureCustodyUnavailable locks the custody subsystem fail-closed when the isolated
// local signer cannot obtain a protected OS KEK (preventing insecure plaintext fallback).
func (s *Server) ConfigureCustodyUnavailable(reason string) {
	if s == nil || s.Store == nil {
		return
	}
	s.Store.ConfigureCustodyUnavailable(reason)
}

// ConfigureCustodyOwnerSocket configures the Local-only owner Unix socket for initial
// owner credential enrollment against an isolated local fased-signer daemon.
func (s *Server) ConfigureCustodyOwnerSocket(sockPath string) {
	if s == nil || s.Store == nil {
		return
	}
	s.Store.ConfigureCustodyOwnerSocket(sockPath)
}

// ConfigureCustodyBootstrapTokenFile configures an optional 0600 one-time bootstrap
// token file for initial hardened remote signer owner-password enrollment.
func (s *Server) ConfigureCustodyBootstrapTokenFile(path string) {
	if s == nil || s.Store == nil {
		return
	}
	s.Store.ConfigureCustodyBootstrapTokenFile(path)
}

// ConfigureProxySharedSecret configures the shared secret checked against X-Fased-Proxy-Secret
// on trusted loopback reverse-proxy remote ingress requests.
func (s *Server) ConfigureProxySharedSecret(secret string) {
	if s == nil || s.HTTP == nil || s.HTTP.Handler == nil {
		return
	}
	if h, ok := s.HTTP.Handler.(*HTTPHandler); ok {
		h.SetProxySharedSecret(secret)
	}
}

// CheckPaperHandoff is the last admission check before workers can resume.
// It cannot establish settlement outside the local receipt stores.
func (s *Server) CheckPaperHandoff(ctx context.Context, dir, app, owner string) error {
	if err := custody.VerifyPaperSigner(ctx, dir, app, owner); err != nil {
		return err
	}
	if ready, protected := s.Store.restartReadiness(ctx); !ready || !protected {
		return errors.New("Paper handoff requires reconciled local work and protected signer")
	}
	return custody.CheckPaperCore(ctx, dir)
}
