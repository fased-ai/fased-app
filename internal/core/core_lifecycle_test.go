package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func stage4Req(h http.Handler, method, baseURL, path, body, token, origin, csrf string) *httptest.ResponseRecorder {
	return stage4ReqWithStepUp(h, method, baseURL, path, body, token, origin, csrf, "")
}

func stage4ReqWithStepUp(h http.Handler, method, baseURL, path, body, token, origin, csrf, stepUp string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, baseURL+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	if stepUp != "" {
		r.Header.Set("X-Fased-Step-Up", stepUp)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestCoreLifecyclePreparedServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	dir := fixtureDir(t)
	open := func(addr string) (*Server, error) {
		return prepareServer(ctx, dir, addr, "", nil, true, fixtureTaskSecrets{}, false, true)
	}
	if failed, err := prepareServer(ctx, dir, "127.0.0.1:0", "", nil, true, fixtureTaskSecrets{}, false, true, "retired"); err == nil {
		_ = failed.Close(ctx)
		t.Fatal("retired configuration accepted")
	}
	srv, err := open("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	addr := srv.Listener.Addr().String()
	srv.StartBackground()
	first := srv.taskDone
	srv.StartBackground()
	if first == nil || first != srv.taskDone {
		t.Error("background workers started twice")
	}
	if err = srv.Close(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-first:
	default:
		t.Error("worker group not drained")
	}
	probe, err := net.Listen("tcp", addr)
	if err != nil {
		t.Errorf("prepared listener still bound: %v", err)
		_ = srv.Listener.Close()
	} else {
		probe.Close()
	}
	reopened, err := open(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close(context.Background())
	if err = reopened.Close(ctx); err != nil {
		t.Fatal(err)
	}
	reopened.StartBackground()
	if reopened.taskDone != nil {
		t.Error("closed server started background workers")
		reopened.taskCancel()
		<-reopened.taskDone
		_ = reopened.Store.Close()
	}
}

func TestCoreLifecycleAccountWire(t *testing.T) {
	s := fixtureStore(t)
	eligibilityFeed(t, s, true)
	eligibilityVenue(t, s, true)
	opts := s.tradeAccounts().List(t.Context())
	if len(opts) != 2 {
		t.Fatalf("expected paper and connected venue, got %d", len(opts))
	}
	raw, err := json.Marshal(opts)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[{"id":"paper","label":"Paper","kind":"paper","executionMode":"paper"},{"id":"venue:hl-main","label":"Test account","kind":"exchange","cluster":"testnet","executionMode":"live","address":"0x1111111111111111111111111111111111111111","venue":"hyperliquid"}]`
	if string(raw) != want {
		t.Errorf("account wire contract changed: %s", raw)
	}
}

// Compare the cold first open and the common warm lookup without starting a server.
func BenchmarkCoreLifecycle(b *testing.B) {
	for _, warm := range []bool{false, true} {
		name := "cold"
		if warm {
			name = "warm"
		}
		b.Run(name, func(b *testing.B) {
			b.StopTimer()
			newStore := func() *Store {
				dir := b.TempDir()
				if err := os.Chmod(dir, 0700); err != nil {
					b.Fatal(err)
				}
				s, err := openStoreWithTaskSecrets(dir, fixtureTaskSecrets{})
				if err != nil {
					b.Fatal(err)
				}
				s.providerFixture = true
				return s
			}
			load := func(s *Store) {
				if _, e := s.hubService(); e != nil {
					b.Fatal(e)
				}
			}
			if warm {
				s := newStore()
				defer s.Close()
				load(s)
				b.StartTimer()
				for i := 0; i < b.N; i++ {
					load(s)
				}
				b.StopTimer()
				return
			}
			for i := 0; i < b.N; i++ {
				s := newStore()
				b.StartTimer()
				load(s)
				b.StopTimer()
				if e := s.Close(); e != nil {
					b.Fatal(e)
				}
			}
		})
	}
}

func TestCoreLifecycleCloseDuringOpen(t *testing.T) {
	entered := make(chan struct{})
	unblock := make(chan struct{})
	open := func(in serviceInputs) (*hub.Service, error) {
		pair, err := openHubService(in)
		close(entered)
		<-unblock
		return pair, err
	}
	s, err := openStoreWithTaskSecrets(fixtureDir(t), fixtureTaskSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	s.providerFixture = true
	returned := make(chan bool, 1)
	go func() { rt, e := s.catalog.get(s, open); returned <- rt != nil || e == nil }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		close(unblock)
		_ = s.Close()
		t.Fatal("factory stalled")
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	deadline := time.Now().Add(5 * time.Second)
	for !s.closing.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(unblock)
	if <-returned {
		t.Error("published service after shutdown began")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s.catalog.current.Load() != nil {
		t.Error("retained a closed service")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func requireSealed[T interface{ Close() error }](t *testing.T, name string, open func() (T, error)) {
	t.Helper()
	if svc, err := open(); err == nil {
		t.Errorf("%s reopened after shutdown", name)
		_ = svc.Close()
	}
}

func TestCoreLifecycleSealedServices(t *testing.T) {
	s := fixtureStore(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	requireSealed(t, "marketDataService", s.marketDataService)
	requireSealed(t, "worldIntelService", s.worldIntelService)
	requireSealed(t, "predictionsService", s.predictionsService)
	requireSealed(t, "mcpClientService", s.mcpClientService)
	requireSealed(t, "automationService", s.automationService)
	requireSealed(t, "telegramService", s.telegramService)
	requireSealed(t, "quantLabService", s.quantLabService)
	requireSealed(t, "deskService", s.deskService)
	requireSealed(t, "solTokens", s.solTokens)
	requireSealed(t, "tradeService", s.tradeService)
	requireSealed(t, "tasksEngine", s.tasksEngine)
	requireSealed(t, "hubService", s.hubService)
	if cs, err := s.custodyBackend(); err == nil || cs != nil {
		t.Fatal("custody reopened after shutdown")
	}
	if ch := s.worldIntelReloadChannel(); ch != nil {
		t.Fatal("reload listener recreated after shutdown")
	}

	if a, err := s.ensureAgentV2(t.Context()); err == nil {
		t.Error("agent reopened after shutdown")
		_ = a.Close()
	}
}

func TestCoreLifecycleStreamDrain(t *testing.T) {
	s := fixtureStore(t)

	err := s.writeVenueFixture([]venueAccountRecord{
		{VenueAccountPublic: VenueAccountPublic{ID: "h", Venue: "hyperliquid", AccountType: "hyperliquid_api", Network: "testnet", MainAddress: "0x1111111111111111111111111111111111111111"}},
		{VenueAccountPublic: VenueAccountPublic{ID: "l", Venue: "lighter", AccountType: "lighter_api", Network: "testnet", LighterAccountIndex: 42}},
	})

	if err != nil {
		t.Fatal(err)
	}
	hl, unsubHL, err := s.hl.SubscribeHyperliquidUserStream(t.Context(), "h", "")
	if err != nil {
		t.Fatal(err)
	}
	defer unsubHL()
	lt, unsubLT, err := s.lt.SubscribeLighterUserStream(t.Context(), "l")
	if err != nil {
		t.Fatal(err)
	}
	defer unsubLT()
	// An already-running callback must observe cancellation and finish
	// before the workspace releases downstream handles.
	parent := s.beginVenueWork()
	drained := make(chan struct{})
	go func() { <-parent.Done(); close(drained); s.venueWork.Done() }()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-hl:
		if ok {
			t.Error("unexpected Hyperliquid event")
		}
	default:
		t.Error("Hyperliquid listener stranded")
	}
	select {
	case _, ok := <-lt:
		if ok {
			t.Error("unexpected Lighter event")
		}
	default:
		t.Error("Lighter listener stranded")
	}
	select {
	case <-drained:
	default:
		t.Error("callback outlived shutdown")
	}
	unsubHL()
	unsubLT()
	s.hl.ScheduleHyperliquidJournalAutoSync("testnet", "0x1111111111111111111111111111111111111111")
	s.lt.ScheduleLighterJournalAutoSync("acct")
	defer s.hl.CloseHLUserStreams()
	defer s.lt.CloseLighterUserStreams()
	if s.hl.PendingJournalSyncs()+s.lt.PendingJournalSyncs() != 0 {
		t.Error("journal timers rearmed after close")
	}
}

func TestCoreLifecyclePartialTaskOpen(t *testing.T) {
	s := fixtureStore(t)
	path := filepath.Join(s.dir, "tasks", "tasks.sqlite")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if eng, err := s.tasksEngine(); err == nil || eng != nil || s.loadedTasksEngine() != nil {
		t.Fatal("failed task open published")
	}
	if _, err := s.hubService(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	ch, unsub := eng.Subscribe()
	defer unsub()
	s.startTaskEventBridge(t.Context(), eng)
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- s.Close() }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	s.busNotifyMu.Lock()
	defer s.busNotifyMu.Unlock()
	if s.taskSlot.current.Load() != nil || s.taskBridge != nil {
		t.Error("task attachment leaked")
	}
	select {
	case _, ok := <-ch:
		if ok {
			t.Error("unexpected event")
		}
	default:
		t.Error("task listener not closed")
	}
}

// Attach Tasks after Trade has already replayed its outbox without a receiver.
func TestCoreLifecycleMissedFill(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	eng, err := tasks.NewEngine(tasks.Config{DataDir: s.dir})
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.CreateTask(ctx, tasks.Task{Name: "Fills", GoalDomain: tasks.GoalMonitoring, GoalObjective: "Monitor fills", ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "trade.fill"}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalSemiAuto, Status: tasks.StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if err = eng.Close(); err != nil {
		t.Fatal(err)
	}
	svc, err := trade.NewService(trade.Config{DataDir: s.dir, OnVerifiedFill: func(ctx context.Context, e trade.Effect) bool { return e.Deliver(ctx, s.loadedTasksEngine()) }, LiveExecutor: func(context.Context, trade.OrderRequest, float64) (trade.LiveExecReceipt, error) {
		return trade.LiveExecReceipt{VenueOrderID: "23", ExecutionNetwork: "testnet"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.tradeSlot.current.Store(svc)
	p, err := svc.SubmitOrder(ctx, trade.OrderRequest{AccountID: "venue:w", Venue: "hyperliquid", Side: trade.SideBuy, Symbol: "BTC", ExecutionMode: "live", Strategy: trade.StrategyLimit, Quantity: 1, EntryPrice: 100})
	if err != nil {
		t.Fatal(err)
	}
	ref := p.VenueOrderRef("23")
	evt := hyperliquid.UserStreamEvent{Channel: "userEvents", Network: "testnet", User: "0x1111111111111111111111111111111111111111", Data: []byte(`{"fills":[{"oid":23,"tid":1,"coin":"BTC","side":"B","px":"90","sz":"0.4","time":` + strconv.FormatInt(p.CreatedAt*1000, 10) + `}]}`)}
	for range 2 {
		if e := s.hl.HandleBoundHLNotifications(evt, ref); e != nil {
			t.Fatal(e)
		}
	}

	dir := s.dir
	for pass := 0; pass < 2; pass++ {
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		s = reopenFixtureStore(t, dir)
		s.providerFixture = true
		if pass == 0 {
			if _, err = s.tradeService(); err != nil {
				t.Fatal(err)
			}
		}
		eng, err = s.tasksEngine()
		if err != nil {
			t.Fatal(err)
		}
		if pass == 1 {
			if _, err = s.tradeService(); err != nil {
				t.Fatal(err)
			}
		}
		runs, e := eng.Store().ListRuns(ctx, task.ID, 10)
		if e != nil || len(runs) != 1 || runs[0].Status != "blocked" {
			t.Fatalf("restart %d: expected exactly one blocked fill, got %+v %v", pass, runs, e)
		}
	}

	// Both services may have been loaded during preparation. An admission
	// declined during downtime must still be revisited at background start.
	eng.Stop()
	evt.Data = []byte(strings.Replace(string(evt.Data), `"tid":1`, `"tid":2`, 1))
	if err = s.hl.HandleBoundHLNotifications(evt, ref); err != nil {
		t.Fatal(err)
	}
	s.startTasksEngine(ctx)
	runs, err := eng.Store().ListRuns(ctx, task.ID, 10)
	if err != nil || len(runs) != 2 || runs[0].Status != "blocked" || runs[1].Status != "blocked" {
		t.Fatalf("expected one blocked run per fill after reattachment: %+v %v", runs, err)
	}
}

func TestCoreLifecycleCloseDuringTaskAttachment(t *testing.T) {
	s := fixtureStore(t)
	// Hold Trade publication while Tasks installs its durable fill receiver.
	s.tradeSlot.mu.Lock()
	opened := make(chan bool, 1)
	go func() { eng, err := s.tasksEngine(); opened <- eng != nil || err == nil }()
	deadline := time.Now().Add(5 * time.Second)
	for s.taskSlot.current.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.taskSlot.current.Load() == nil {
		s.tradeSlot.mu.Unlock()
		t.Fatal("task attachment stalled")
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	for !s.closing.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	s.tradeSlot.mu.Unlock()
	if <-opened {
		t.Error("returned an engine during shutdown")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCoreLifecycleIncompleteFill(t *testing.T) {
	s := fixtureStore(t)
	if _, err := s.tradeService(); err != nil {
		t.Fatal(err)
	}
	ref := trade.VenueOrderRef{AccountID: "venue:w", Venue: "hyperliquid", Network: "testnet"}
	evt := hyperliquid.UserStreamEvent{Channel: "userEvents", Network: "testnet", User: "0x1111111111111111111111111111111111111111", Data: []byte(`{"isSnapshot":true,"fills":[{"coin":"BTC","side":"A","oid":77,"tid":11,"time":1700000000000}]}`)}
	if !errors.Is(s.hl.HandleBoundHLNotifications(evt, ref), trade.ErrExecutionUncertain) {
		t.Error("accepted a fill without price or quantity")
	}
}

func TestStep312TaskExposure(t *testing.T) {
	ctx := t.Context()
	for _, missing := range []bool{false, true} {
		t.Run("missing="+strconv.FormatBool(missing), func(t *testing.T) {
			s := fixtureStore(t)
			eng, err := s.tasksEngine()
			if err != nil {
				t.Fatal(err)
			}
			task, err := eng.CreateTask(ctx, tasks.Task{Name: "Scope", GoalDomain: tasks.GoalTrading, GoalObjective: "Monitor paper exposure", ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "market.tick"}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalSemiAuto, Status: tasks.StatusActive, Constraints: tasks.TaskConstraints{DailyLossCapUSD: 5}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.tradeService(); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", filepath.Join(s.dir, "trade", "trade.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if missing {
				_, err = db.Exec("DROP TABLE paper_positions")
			} else {
				_, err = db.Exec(`WITH RECURSIVE rows(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM rows WHERE n<=100)
 INSERT INTO paper_positions(id,task_id,venue,symbol,side,status,margin_mode,leverage,quantity,entry_price,mark_price,isolated_margin_usd,maintenance_margin_usd,liquidation_price,unrealized_pnl_usd,realized_pnl_usd,fees_usd,funding_usd,opened_at,updated_at)
 SELECT 'pos'||n,CASE WHEN n=1 THEN ? ELSE 'other' END,'hyperliquid','BTC','buy','open','cross',1,1,100,94,0,0,0,-6,0,0,0,n,n FROM rows`, task.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, err = eng.RunTaskNow(ctx, task.ID, tasks.RunInput{})
			want := "daily cap"
			if missing {
				want = "exposure unavailable"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected %s before execution, got %v", want, err)
			}
			runs, e := eng.Store().ListRuns(ctx, task.ID, 10)
			if e != nil || len(runs) != 0 {
				t.Fatalf("unexpected run before verified exposure: %d %v", len(runs), e)
			}
		})
	}
}

func TestStep312InstanceLifetime(t *testing.T) {
	a, b := fixtureStore(t), fixtureStore(t)
	defer a.clearStage4Runtime()
	cfg := TestnetExecutionConfig{Profile: venuecrypto.ExecutionProfileTestnet}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.ConfigureTestnetExecution(canceled, cfg); err == nil || a.stage4Runtime() != nil {
		t.Error("canceled configuration published")
	}
	if err := a.ConfigureTestnetExecution(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if a.stage4Runtime() == nil || b.stage4Runtime() != nil {
		t.Fatal("runtime crossed instances")
	}
	a.notifyWorldIntelConfigChanged()
	select {
	case <-b.worldIntelReloadChannel():
		t.Error("reload crossed instances")
	default:
	}
	select {
	case <-a.worldIntelReloadChannel():
	default:
		t.Fatal("reload lost")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.ConfigureTestnetExecution(t.Context(), cfg); err == nil || a.stage4Runtime() != nil {
		t.Error("closed store admitted execution configuration")
	}
	if a.worldIntelReloadChannel() != nil {
		t.Error("closed store recreated subscription")
	}
}

func TestStep312PaperReceiptRestart(t *testing.T) {
	ctx := t.Context()
	now := time.UnixMilli(1700000000555)
	dir := t.TempDir()
	seen := make(chan tasks.RunInput, 2)
	cfg := tasks.Config{DataDir: dir, Now: func() time.Time { return now }, DomainRunner: func(_ context.Context, _ tasks.Task, in tasks.RunInput) (tasks.RunOutput, error) {
		seen <- in
		return tasks.RunOutput{Status: "completed"}, nil
	}}
	e, err := tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, tasks.Task{Name: "Receipts", GoalDomain: tasks.GoalMonitoring, GoalObjective: "Review paper fills", ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "trade.fill"}, Status: tasks.StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	fill := trade.PaperFill{ID: "pf-example", Venue: "hyperliquid", Symbol: "BTC", CreatedAt: now.Unix(), Quantity: 1, Price: 100}
	if err = fill.Deliver(ctx, e); err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-seen:
		var got struct {
			FillID, ExecutionMode string
			Simulated             bool
		}
		if json.Unmarshal([]byte(input.EventPayloadJSON), &got) != nil || got.FillID != fill.ID || !got.Simulated || got.ExecutionMode != trade.ExecutionModePaper {
			t.Fatal("paper receipt lost its scope")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing paper run")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = fill.Deliver(ctx, e); err != nil {
		t.Fatal(err)
	}
	runs, err := e.Store().ListRuns(ctx, task.ID, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("replayed receipt created %d records: %v", len(runs), err)
	}
	// Same-second crash recovery must never get a live execution window.
	fill.ID = "pf-missed"
	fill.Recovered = true
	if err = fill.Deliver(ctx, e); err != nil {
		t.Fatal(err)
	}
	fill.Recovered = false
	if err = fill.Deliver(ctx, e); err != nil {
		t.Fatal(err)
	}
	runs, err = e.ListRuns(ctx, task.ID, 10)
	if err != nil || len(runs) != 2 || (runs[0].Status != "blocked" && runs[1].Status != "blocked") {
		t.Fatalf("missed receipt must produce one blocked review: %+v %v", runs, err)
	}

}

func TestStep312EmptyOpenCannotPublish(t *testing.T) {
	var slot serviceSlot[int]
	s := &Store{}
	published := false
	_, err := slot.load(s, func(serviceInputs) (*int, error) { return nil, nil }, func() { published = true })
	if !errors.Is(err, venuecrypto.ErrUnavailable) || published || slot.current.Load() != nil {
		t.Errorf("empty open: published=%v err=%v", published, err)
	}
	if v, err := slot.get(s, func(serviceInputs) (*int, error) { return new(int), nil }); err != nil || v == nil {
		t.Fatal("retry", err)
	}
}

func TestStep312TaskReadScope(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	for _, raw := range []string{`{"taskId":3}`, `{"taskID":"x","other":true}`, `{`} {
		if _, err := registeredTaskTool(t, "tasks_rejection_trace").execute(ctx, s, "", json.RawMessage(raw)); err == nil {
			t.Errorf("invalid scope silently accepted: %s", raw)
		}
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tasks_reflections", "tasks_lessons", "tasks_rejection_trace"} {
		if _, err := registeredTaskTool(t, name).execute(ctx, s, "", json.RawMessage(`{"taskId":" ","limit":2}`)); err == nil {
			t.Error("empty explicit scope widened to all tasks")
		}
	}
	task, err := eng.CreateTask(ctx, tasks.Task{Name: "History", GoalDomain: tasks.GoalMonitoring, GoalObjective: "Review history", ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "market.tick"}, Status: tasks.StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.Store().RecordRun(ctx, tasks.TaskRun{ID: "run_history", TaskID: task.ID, ExecMode: task.ExecMode, TriggerSource: "manual", StartedAt: 1, FinishedAt: 2, Status: "completed", ResultJSON: `{"private":"omit"}`}, 0); err != nil {
		t.Fatal(err)
	}
	res, err := registeredTaskTool(t, "list_tasks").execute(ctx, s, "", json.RawMessage("{}"))
	data, _ := json.Marshal(res)
	if err != nil || !strings.Contains(string(data), "run_history") || strings.Contains(string(data), "private") {
		t.Errorf("recent run projection incorrect: %s %v", data, err)
	}
	if _, err = registeredTaskTool(t, "list_tasks").execute(ctx, s, "", json.RawMessage(`{"profileId":"unrelated"}`)); err == nil {
		t.Error("unsupported filter exposed instance-wide results")
	}
	for _, name := range []string{"tasks_reflections", "tasks_lessons", "tasks_rejection_trace"} {
		if _, err := registeredTaskTool(t, name).execute(ctx, s, "", json.RawMessage(`{"taskId":"`+task.ID+`"}`)); err != nil {
			t.Error(err)
		}
	}
	if _, err := registeredTaskTool(t, "tasks_libraries").execute(ctx, s, "", json.RawMessage(`{"profileId":"other"}`)); err == nil {
		t.Error("unsupported library scope accepted")
	}
	eng.Stop()
	if _, err := eng.CreateTask(ctx, tasks.Task{Name: "Late", GoalDomain: tasks.GoalMonitoring, GoalObjective: "Review history", ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "market.tick"}}); err == nil {
		t.Error("created a task after stop")
	}
	for _, name := range []string{"tasks_list", "tasks_libraries", "tasks_runs"} {
		args := json.RawMessage("{}")
		if name == "tasks_runs" {
			args = json.RawMessage(`{"taskId":"` + task.ID + `"}`)
		}
		if _, err := registeredTaskTool(t, name).execute(ctx, s, "", args); err == nil {
			t.Errorf("%s used stopped store", name)
		}
	}
	for _, section := range []string{"", "libraries", "runs", "logs", "pulses", "edges", "lessons", "graph"} {
		w := httptest.NewRecorder()
		id := task.ID
		if section == "" {
			id = ""
		}
		taskHTTP{eng: eng, w: w, r: httptest.NewRequest(http.MethodGet, "/", nil)}.read(ctx, id, section)
		if w.Code < 500 {
			t.Errorf("stopped read %q returned %d", section, w.Code)
		}
	}
	if _, err := registeredTaskTool(t, "list_tasks").execute(ctx, s, "", json.RawMessage("{}")); err == nil {
		t.Error("list used stopped task store")
	}
	if _, err = registeredTaskTool(t, "tasks_rejection_trace").execute(ctx, s, "", json.RawMessage("{}")); err == nil {
		t.Error("stopped task service still exposed its store")
	}
}

// A partial close and the final close can share a second. Their original
// amounts must survive even though the position now holds cumulative PnL.
func TestStep312PaperCloseRetry(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	s.providerFixture = true
	dir := s.dir
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	task, err := e.CreateTask(ctx, tasks.Task{Name: "Close retry", GoalDomain: tasks.GoalTrading, GoalObjective: "Attribute losses", ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 300}, Status: tasks.StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SubmitOrder(ctx, trade.OrderRequest{BotID: task.ID, Venue: "hyperliquid", Symbol: "BTC", Interval: "1m", Strategy: trade.StrategyMarket, Side: trade.SideBuy, Quantity: 0.2, Leverage: 5}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "trade", "trade.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TRIGGER delayed_ack BEFORE UPDATE OF task_pending ON paper_fills BEGIN SELECT RAISE(ABORT,'retry'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ClosePaperPosition(ctx, "BTC", 0.1); err != nil {
		t.Fatal(err)
	}
	runs, err := e.ListRuns(ctx, task.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].PnLMicroUSD == 0 {
		t.Fatal("missing first leg", runs, err)
	}
	first := runs[0]
	e.Stop()
	if _, err = svc.ClosePaperPosition(ctx, "BTC", 0); err != nil {
		t.Fatal(err)
	}
	var pending int
	if err = db.QueryRow("SELECT count(*) FROM paper_fills WHERE task_pending=1 AND pending_close<>''").Scan(&pending); err != nil || pending != 2 {
		t.Fatal("missing close legs", pending, err)
	}
	if _, err = db.Exec("DROP TRIGGER delayed_ack"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		s = reopenFixtureStore(t, dir)
		s.providerFixture = true
		if _, err = s.tradeService(); err != nil {
			t.Fatal(err)
		}
		e, err = s.tasksEngine()
		if err != nil {
			t.Fatal(err)
		}
		runs, err = e.ListRuns(ctx, task.ID, 10)
		if err != nil || len(runs) != 2 {
			t.Fatal("missing or repeated settlement", runs, err)
		}
		if runs[0].ID != first.ID && runs[1].ID != first.ID {
			t.Fatal("replaced partial settlement")
		}
		if err = db.QueryRow("SELECT count(*) FROM paper_fills WHERE task_pending=1 OR pending_close<>''").Scan(&pending); err != nil || pending != 0 {
			t.Fatal("retained acknowledged close", pending, err)
		}
	}
}

func TestD3PartialStartRetry(t *testing.T) {
	dir := fixtureDir(t)
	nonce := filepath.Join(dir, localBootstrapNonceFile)
	if err := os.Mkdir(nonce, 0700); err != nil {
		t.Fatal(err)
	}
	startNow := func() (*Server, error) {
		return startModesWithTaskSecrets(t.Context(), dir, "127.0.0.1:0", "", nil, true, fixtureTaskSecrets{}, false)
	}
	if srv, err := startNow(); err == nil {
		srv.Close(t.Context())
		t.Fatal("started without nonce")
	}
	if _, err := os.Stat(filepath.Join(dir, "endpoint.json")); !os.IsNotExist(err) {
		t.Error("failed start advertised a dead endpoint", err)
	}
	if err := os.Remove(nonce); err != nil {
		t.Fatal(err)
	}
	srv, err := startNow()
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	first := srv.taskDone
	srv.StartBackground()
	if first == nil || first != srv.taskDone {
		t.Fatal("immediate startup worker mismatch")
	}
	if err := srv.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-first:
	default:
		t.Fatal("worker group still running")
	}
}

func TestD3RouteAdmission(t *testing.T) {
	s := fixtureStore(t)
	token := claimFixture(t, s)
	const base = "http://127.0.0.1:18765"
	h, err := NewHTTPHandler(s, base, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, session string
		status                int
	}{
		{"GET", "health", "", 200}, {"POST", "health", "", 405}, {"GET", "auth/state", "", 200}, {"PUT", "auth/login", "", 405}, {"GET", "setup", "", 401}, {"GET", "setup", token, 200}, {"PUT", "setup", token, 403}, {"GET", "stream", "", 401}, {"GET", "updates/status", token, 200}, {"POST", "updates/status", token, 405}, {"GET", "auth/sessions/unknown", "", 401}, {"POST", "missing", token, 404},
	} {
		if w := stage4Req(h, tc.method, base, "/api/v1/"+tc.path, "{}", tc.session, base, ""); w.Code != tc.status {
			t.Errorf("%s %s: got %d want %d", tc.method, tc.path, w.Code, tc.status)
		}
	}

	if w := stage4Req(h, "GET", base, "/api/v1/stream", "", "", "", ""); w.Code != 403 {
		t.Fatalf("missing origin: %d", w.Code)
	}
}

func TestD3ServiceNotification(t *testing.T) {
	s := &Server{Store: fixtureStore(t)}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	checks := 0
	if !s.waitForService(ctx, func() bool {
		checks++
		if checks == 1 {
			s.Store.notifyReactiveBus()
			return false
		}
		return true
	}) || checks != 2 {
		t.Fatal("missed activation during readiness check")
	}
	cancel()
	if s.waitForService(ctx, func() bool { return true }) {
		t.Fatal("activated after cancellation")
	}
}

// Missing optional stores are normal. A persisted stop that cannot be
// inspected must never be reported as permission to execute.
func TestColdControlDuringFirstOpen(t *testing.T) {
	s := &Store{dir: t.TempDir()}
	dir := filepath.Join(s.dir, "automation")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "automation.sqlite"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	var slot serviceSlot[int]
	ready := new(int)
	lookup := func() error {
		v, err := slot.existing(s, "automation", func() (*int, error) {
			return slot.get(s, func(serviceInputs) (*int, error) {
				return nil, errors.New("unexpected second open")
			})
		})
		if err == nil && v != ready {
			return errors.New("control did not use the published service")
		}
		return err
	}
	if err := lookup(); !errors.Is(err, venuecrypto.ErrUnavailable) {
		t.Fatalf("unowned empty control: %v", err)
	}
	// Hold publication at the point where SQLite has created its file.
	slot.mu.Lock()
	done := make(chan error, 1)
	go func() { done <- lookup() }()
	select {
	case err := <-done:
		slot.mu.Unlock()
		t.Fatalf("control decided before publication: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	slot.current.Store(ready)
	slot.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCompletion2ColdControls(t *testing.T) {
	for _, owner := range []string{"trade", "automation"} {
		t.Run(owner, func(t *testing.T) {
			ctx := t.Context()
			s := fixtureStore(t)
			eng, err := s.tasksEngine()
			if err != nil {
				t.Fatal(err)
			}
			task, err := eng.CreateTask(ctx, tasks.Task{Name: "cold stop", GoalDomain: tasks.GoalNews})
			if err != nil {
				t.Fatal(err)
			}
			if s.isGlobalKillActive(ctx) {
				t.Fatal("fresh workspace appears stopped")
			}
			dir := filepath.Join(s.dir, owner)
			if err = os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			db := filepath.Join(dir, owner+".sqlite")
			if err = os.WriteFile(db, []byte("unreadable test database"), 0600); err != nil {
				t.Fatal(err)
			}
			if !s.isGlobalKillActive(ctx) {
				t.Error("unreadable control reported clear")
			}
			if _, err = eng.RunTaskNow(ctx, task.ID, tasks.RunInput{TriggerSource: "manual"}); err == nil || !strings.Contains(err.Error(), "kill switch") {
				t.Error("Task did not stop at admission", err)
			}
			if result, err := toolGetKillSwitchStatus(ctx, s, "", json.RawMessage("{}")); err == nil && result.(map[string]any)["globalKillActive"] != true {
				t.Error("tool reported execution allowed")
			}
			if err = os.Rename(db, db+".bad"); err != nil {
				t.Fatal(err)
			}
			if s.isGlobalKillActive(ctx) {
				t.Error("failed open poisoned retries")
			}
			if _, err = os.Stat(db); !errors.Is(err, os.ErrNotExist) {
				t.Error("inspection provisioned a missing database")
			}
		})
	}
}

func TestCompletion2MissingStopRows(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct{ dir, table string }{{"trade", "trade_kill"}, {"automation", "control_state"}} {
		s := fixtureStore(t)
		svc, err := s.tradeService()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.automationService(); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(s.dir, tc.dir, tc.dir+".sqlite")))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.ExecContext(ctx, "DELETE FROM "+tc.table+" WHERE id=1"); err != nil {
			t.Fatal(err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
		if !s.isGlobalKillActive(ctx) {
			t.Errorf("%s missing row reported clear", tc.dir)
		}
		if snap, err := s.tradeSnapshot(ctx, svc); err == nil && !snap.KillSwitchActive {
			t.Errorf("%s missing row exposed a clear trade snapshot", tc.dir)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if !reopenFixtureStore(t, s.dir).isGlobalKillActive(ctx) {
			t.Errorf("%s restart reset missing control to clear", tc.dir)
		}
	}
}

func TestEightHookReplacement(t *testing.T) {
	type source struct {
		hook   func()
		writes int
	}
	var a, b source
	called := 0
	attach := serviceHook(func(s *source, f func()) { s.hook = f; s.writes++ }, func() { called++ })
	attach(nil)
	attach(&a)
	attach(&a)
	a.hook()
	attach(&b)
	if a.hook != nil || a.writes != 2 || b.hook == nil {
		t.Fatal("old service retained its hook or was rebound")
	}
	b.hook()
	attach(nil)
	attach(nil)
	if b.hook != nil || b.writes != 2 || called != 2 {
		t.Fatal("shutdown did not detach current service exactly once")
	}
}
