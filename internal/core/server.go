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
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/tailnet"
	"github.com/fased-ai/fased-app/internal/worldintel"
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
	closeOnce        sync.Once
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
	lock, err := LockInstance(filepath.Join(dir, "instance.lock"))
	if err != nil {
		return nil, err
	}
	store, err := openStoreWithServices(dir, taskSecrets, defaultServiceFactories())
	if err != nil {
		lock.Close()
		return nil, err
	}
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
	if err = server.writeEndpoint(); err != nil {
		serverCancel()
		listener.Close()
		ipc.Close()
		return nil, err
	}
	if err = handler.initLocalBootstrapNonce(dir); err != nil {
		serverCancel()
		listener.Close()
		ipc.Close()
		return nil, err
	}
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
func (s *Server) startAgentTasks() {
	ctx, cancel := context.WithCancel(context.Background())
	s.taskCancel = cancel
	s.taskDone = make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); s.Store.runPortfolioDrawdownMonitor(ctx) }()
	if !s.agentFixture {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverBackgroundPanic("hl-markets-warmup")
			s.Store.hl.WarmHyperliquidMarketsCache(ctx)
		}()
	}
	if !s.agentFixture {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverBackgroundPanic("provider-model-refresh")
			startupTimer := time.NewTimer(5 * time.Second)
			defer startupTimer.Stop()
			select {
			case <-ctx.Done():
				return
			case <-startupTimer.C:
				s.Store.AI.RefreshStaleProviderModels(ctx)
			}
			ticker := time.NewTicker(providers.ProviderModelCacheTTL)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					s.Store.AI.RefreshStaleProviderModels(ctx)
				}
			}
		}()
	}
	if !s.agentFixture {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverBackgroundPanic("automation-evaluator")

			var (
				feeds               marketdata.EvaluatorFeeds
				wiCh                <-chan worldintel.StreamEvent
				wiUnsub             func()
				mdDebounce          *time.Timer
				mdDebCh             <-chan time.Time
				wiDebounce          *time.Timer
				wiDebCh             <-chan time.Time
				alertReconcileCh    = make(chan struct{}, 1)
				alertHookRegistered bool
				paperHookRegistered bool
			)
			defer func() {
				if mdDebounce != nil {
					mdDebounce.Stop()
				}
				if wiDebounce != nil {
					wiDebounce.Stop()
				}
				feeds.Close()
				if wiUnsub != nil {
					wiUnsub()
				}
			}()

			activeService := func() *automation.Service {
				autoDB := filepath.Join(s.Store.dir, "automation", "automation.sqlite")
				initialized := s.Store.automationSvc.current.Load() != nil
				if !initialized {
					if _, statErr := os.Stat(autoDB); statErr != nil {
						return nil
					}
				}
				svc, err := s.Store.automationService()
				if err != nil {
					return nil
				}
				return svc
			}

			isActive := func() bool {
				return activeService() != nil || s.Store.loadedOrExistingTradeService() != nil
			}

			for !isActive() {
				notifyCh := s.Store.busNotifyChannel()
				if isActive() {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-notifyCh:
				}
			}

			attachBuses := func() {
				if !isActive() {
					return
				}
				feeds.Attach(s.Store.loadedMarketDataService())
				if wiUnsub == nil && activeService() != nil {
					if wi := s.Store.loadedWorldIntelService(); wi != nil {
						wiCh, wiUnsub = wi.Subscribe(worldintel.StreamFilter{})
					}
				}
			}

			scheduleDebounce := func(timer **time.Timer, ch *<-chan time.Time) {
				if *timer == nil {
					t := time.NewTimer(500 * time.Millisecond)
					*timer = t
					*ch = t.C
					return
				}
				if !(*timer).Stop() {
					select {
					case <-(*timer).C:
					default:
					}
				}
				(*timer).Reset(500 * time.Millisecond)
				*ch = (*timer).C
			}

			runSweep := func(kinds ...string) {
				if svc := activeService(); svc != nil {
					evalCtx, stop := context.WithTimeout(ctx, 30*time.Second)
					var eErr error
					if len(kinds) == 0 {
						_, eErr = svc.EvaluateNow(evalCtx)
					} else {
						_, eErr = svc.EvaluateMatching(evalCtx, kinds...)
					}
					stop()
					if eErr != nil && !errors.Is(eErr, context.Canceled) {
						coreLogger.Warn("automation evaluator sweep held", "err", providers.SanitizeDiagValue(eErr.Error(), 200))
					}
				}
				if len(kinds) == 0 || len(kinds) > 2 {
					if ts := s.Store.loadedOrExistingTradeService(); ts != nil {
						evalCtx, stop := context.WithTimeout(ctx, 15*time.Second)
						_, tErr := ts.EvaluateActive(evalCtx)
						stop()
						if tErr != nil && !errors.Is(tErr, context.Canceled) {
							coreLogger.Warn("trade evaluator sweep held", "err", providers.SanitizeDiagValue(tErr.Error(), 200))
						}
						botCtx, stopBots := context.WithTimeout(ctx, 15*time.Second)
						s.Store.evaluateTradeBots(botCtx, ts)
						stopBots()
						trigCtx, stopTrigs := context.WithTimeout(ctx, 15*time.Second)
						_, _ = s.Store.evaluateSolanaTriggers(trigCtx, ts)
						stopTrigs()
					}
				}
			}

			reconcileAlertFeeds := func() {
				svc := activeService()
				if svc != nil && !alertHookRegistered {
					alertHookRegistered = true
					svc.SetTriggersChangedHook(func() {
						select {
						case alertReconcileCh <- struct{}{}:
						default:
						}
					})
				}
				ts := s.Store.loadedOrExistingTradeService()
				if ts != nil && !paperHookRegistered {
					paperHookRegistered = true
					ts.SetPaperStateChangedHook(func() {
						select {
						case alertReconcileCh <- struct{}{}:
						default:
						}
					})
				}
				if s.Store.providerFixture {
					return
				}
				var alerts, paper [][2]string
				if svc != nil {
					listCtx, cancelList := context.WithTimeout(ctx, 3*time.Second)
					triggers, lErr := svc.ListTriggers(listCtx)
					cancelList()
					if lErr == nil {
						for _, tr := range triggers {
							if !tr.Enabled {
								continue
							}
							switch tr.Kind {
							case automation.KindPrice, automation.KindIndicator, automation.KindDrawingBreach, automation.KindFasedScript:
								alerts = append(alerts, [2]string{tr.Condition.Venue, tr.Condition.Symbol})
							}
						}
					}
				}
				if ts != nil {
					paperCtx, cancelPaper := context.WithTimeout(ctx, 3*time.Second)
					paper = ts.ActivePaperFeedTargets(paperCtx)
					cancelPaper()
				}
				if len(alerts)+len(paper) > 0 {
					md, err := s.Store.marketDataService()
					if err != nil {
						return
					}
					feeds.Attach(md)
				}
				feeds.Reconcile(ctx, alerts, paper)
			}

			attachBuses()
			reconcileAlertFeeds()
			notifyCh := s.Store.busNotifyChannel()
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ctx.Done():
					return
				case <-notifyCh:
					attachBuses()
					reconcileAlertFeeds()
					notifyCh = s.Store.busNotifyChannel()
				case <-alertReconcileCh:
					reconcileAlertFeeds()
				case ev, ok := <-feeds.Events:
					if !ok {
						feeds.Close()
						continue
					}
					if ev.Type == "allmids" {
						if payload, ok := ev.Payload.(marketdata.AllMidsPayload); ok && len(payload.Mids) > 0 {
							if ts := s.Store.loadedOrExistingTradeService(); ts != nil {
								tsSec := payload.Timestamp / 1000
								if tsSec <= 0 {
									tsSec = ev.Timestamp / 1000
								}
								tickCtx, stopTick := context.WithTimeout(ctx, 2*time.Second)
								_, _ = ts.ProcessAllMids(tickCtx, ev.Venue, payload.Mids, tsSec)
								stopTick()
							}
						}
					}
					if ev.Type == "candle" || ev.Type == "trade" {
						if tickPx, tickTs := ev.ObservedTick(); tickPx > 0 {
							if ts := s.Store.loadedOrExistingTradeService(); ts != nil {
								tickCtx, stopTick := context.WithTimeout(ctx, 2*time.Second)
								_, _ = ts.ProcessTick(tickCtx, ev.Venue, ev.Symbol, tickPx, tickTs)
								stopTick()
							}
							if svc := activeService(); svc != nil {
								tickCtx, stopTick := context.WithTimeout(ctx, 2*time.Second)
								_, _ = svc.EvaluateTick(tickCtx, ev.Venue, ev.Symbol, tickPx, time.Unix(tickTs, 0))
								stopTick()
							}
						}
					}
					if ev.Type == "candle" || ev.Type == "drawing" {
						scheduleDebounce(&mdDebounce, &mdDebCh)
					}
				case <-mdDebCh:
					mdDebCh = nil
					runSweep(automation.KindPrice, automation.KindIndicator, automation.KindDrawingBreach, automation.KindFasedScript)
				case ev, ok := <-wiCh:
					if !ok {
						wiCh = nil
						continue
					}
					if ev.Type == "event" || ev.Type == "prediction" {
						scheduleDebounce(&wiDebounce, &wiDebCh)
					}
				case <-wiDebCh:
					wiDebCh = nil
					runSweep(automation.KindNews, automation.KindPrediction)
				case <-ticker.C:
					attachBuses()
					reconcileAlertFeeds()
					runSweep()
				}
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverBackgroundPanic("telegram-poller")
			for {
				autoDB := filepath.Join(s.Store.dir, "automation", "automation.sqlite")
				initialized := s.Store.telegramSvc.current.Load() != nil
				if !initialized {
					if _, statErr := os.Stat(autoDB); statErr != nil {
						notifyCh := s.Store.busNotifyChannel()
						if _, statAgain := os.Stat(autoDB); statAgain == nil {
							continue
						}
						initializedAgain := s.Store.telegramSvc.current.Load() != nil
						if initializedAgain {
							continue
						}
						select {
						case <-ctx.Done():
							return
						case <-notifyCh:
						}
						continue
					}
				}
				tg, err := s.Store.telegramService()
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					coreLogger.Warn("telegram poller initialization held", "err", providers.SanitizeDiagValue(err.Error(), 200))
					timer := time.NewTimer(10 * time.Second)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
					continue
				}
				tg.RunPollingLoop(ctx)
				return
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverBackgroundPanic("worldintel-sync")
			intelDB := filepath.Join(s.Store.dir, "worldintel", "intel.sqlite")
			hasIntel := func() bool {
				ready := s.Store.worldIntelSvc.current.Load() != nil
				if ready {
					return true
				}
				_, statErr := os.Stat(intelDB)
				return statErr == nil
			}
			if hasIntel() {
				startupTimer := time.NewTimer(4 * time.Second)
				select {
				case <-ctx.Done():
					startupTimer.Stop()
					return
				case <-startupTimer.C:
				}
			} else {
				for !hasIntel() {
					notifyCh := s.Store.busNotifyChannel()
					if hasIntel() {
						break
					}
					select {
					case <-ctx.Done():
						return
					case <-notifyCh:
					}
				}
			}
			runSync := func() {
				if s.Store.feeds.EnabledWorldIntelPluginCount() == 0 {
					return
				}
				svc, err := s.Store.worldIntelService()
				if err != nil {
					coreLogger.Warn("worldintel background service held", "err", providers.SanitizeDiagValue(err.Error(), 200))
					return
				}
				syncCtx, stop := context.WithTimeout(ctx, 25*time.Second)
				res, syncErr := svc.SyncDue(syncCtx)
				stop()
				if syncErr != nil && !errors.Is(syncErr, context.Canceled) {
					coreLogger.Warn("worldintel background sync held", "err", providers.SanitizeDiagValue(syncErr.Error(), 200))
				} else if len(res.Errors) > 0 {
					coreLogger.Warn("worldintel background sync partial source errors", "count", len(res.Errors))
				}
			}
			runSync()
			ticker := time.NewTicker(10 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					runSync()
				}
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverBackgroundPanic("worldintel-live-lanes")
			s.Store.runWorldIntelLiveLanes(ctx)
		}()

		if len(s.Store.feeds.EnabledMarketPluginIDs()) > 0 {
			if md, mErr := s.Store.marketDataService(); mErr == nil && md != nil {
				md.StartBackgroundSync(ctx)
			}
		}
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer recoverBackgroundPanic("notifications-bridge")
		s.Store.runNotificationsBridge(ctx)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer recoverBackgroundPanic("sqlite-wal-checkpoint")
		ticker := time.NewTicker(15 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c, stop := context.WithTimeout(ctx, 15*time.Second)
				if err := s.Store.CheckpointWAL(c); err != nil && !errors.Is(err, context.Canceled) {
					coreLogger.Warn("sqlite WAL checkpoint failed", "err", providers.SanitizeDiagValue(err.Error(), 200))
				}
				stop()
				if mdSvc := s.Store.loadedMarketDataService(); mdSvc != nil {
					if _, pErr := mdSvc.PruneOldPartitions(365); pErr != nil {
						coreLogger.Warn("marketdata partition prune held", "err", providers.SanitizeDiagValue(pErr.Error(), 200))
					}
					mc, mStop := context.WithTimeout(ctx, 10*time.Second)
					if _, rErr := mdSvc.PruneRecorderPartitions(mc); rErr != nil && !errors.Is(rErr, context.Canceled) {
						coreLogger.Warn("marketdata recorder partition prune held", "err", providers.SanitizeDiagValue(rErr.Error(), 200))
					}
					mStop()
				}
				ac, aStop := context.WithTimeout(ctx, 10*time.Second)
				if _, pErr := s.Store.History.PruneAgentHistoryByProfile(ac); pErr != nil && !errors.Is(pErr, context.Canceled) {
					coreLogger.Warn("agent history retention prune held", "err", providers.SanitizeDiagValue(pErr.Error(), 200))
				}
				if tEng := s.Store.loadedTasksEngine(); tEng != nil && tEng.Store() != nil {
					if _, pErr := tEng.Store().PruneRetention(ac, 500, 50); pErr != nil && !errors.Is(pErr, context.Canceled) {
						coreLogger.Warn("tasks retention prune held", "err", providers.SanitizeDiagValue(pErr.Error(), 200))
					}
				}
				if solSvc := s.Store.loadedSolTokens(); solSvc != nil {
					if _, _, pErr := solSvc.PruneCache(ac, 10000, 2000); pErr != nil && !errors.Is(pErr, context.Canceled) {
						coreLogger.Warn("soltokens cache prune held", "err", providers.SanitizeDiagValue(pErr.Error(), 200))
					}
				}
				if wiSvc := s.Store.loadedWorldIntelService(); wiSvc != nil {
					if pErr := wiSvc.PruneRetention(ac); pErr != nil && !errors.Is(pErr, context.Canceled) {
						coreLogger.Warn("worldintel retention prune held", "err", providers.SanitizeDiagValue(pErr.Error(), 200))
					}
				}
				aStop()
			}
		}
	}()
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
func (s *Server) Close(ctx context.Context) error {
	s.closeOnce.Do(func() {
		// Wait for an in-progress start, or prevent a deferred start after shutdown.
		s.backgroundOnce.Do(func() {})
		s.closeErr = s.closeResources(ctx)
	})
	return s.closeErr
}

func (s *Server) closeResources(ctx context.Context) error {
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
	// Cancel long-lived request contexts (e.g. SSE streams) immediately so
	// HTTP.Shutdown does not stall waiting for streaming responses to end.
	if s.serverCancel != nil {
		s.serverCancel()
	}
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
	providers.EvictCodexAppServerSessions()
	cpCtx, cpCancel := context.WithTimeout(context.Background(), 3*time.Second)
	if cpErr := s.Store.CheckpointWALOnShutdown(cpCtx); cpErr != nil {
		coreLogger.Warn("sqlite WAL shutdown checkpoint incomplete", "err", providers.SanitizeDiagValue(cpErr.Error(), 200))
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
