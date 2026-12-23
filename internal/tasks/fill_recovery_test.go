package tasks

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/fillevent"
)

func verifiedReceipt(id string, at int64) fillevent.Verified {
	return fillevent.Verified{Venue: "hyperliquid", Network: "testnet", AccountID: "venue:test", Symbol: "BTC", FillID: id, AtMS: at, Side: "buy", Quantity: 1, FilledPrice: 10, NotionalUSD: 10, VenueOrderID: "42"}
}

func TestFillDowntimeNeverDispatchesHistory(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	now := time.Unix(1700000000, 0)
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls.Add(1)
		return RunOutput{Status: "completed"}, nil
	}}
	eng, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.CreateTask(ctx, Task{Name: "Fills", GoalDomain: GoalMonitoring, GoalObjective: "Monitor fills", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "trade.fill"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	eng.Close()
	stamp := now.Add(time.Minute).UnixMilli()
	now = now.Add(time.Hour)
	eng, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	// Concurrent history pages may disagree on time but carry the same identity.
	results := make(chan error, 3)
	for _, at := range []int64{stamp, stamp, stamp + 1} {
		go func() {
			n, err := eng.AcceptFill(ctx, verifiedReceipt("id", at))
			if n != 0 {
				t.Errorf("dispatched stale event %d", n)
			}
			results <- err
		}()
	}
	for range 3 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	runs, err := eng.Store().ListRuns(ctx, task.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].Status != "blocked" || calls.Load() != 0 {
		t.Fatalf("expected one blocked recovery record: %+v %v", runs, err)
	}
}

func TestFillAdmissionCrashAndRetry(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	now := time.Unix(1700000000, 0)
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls.Add(1)
		return RunOutput{Status: "completed"}, nil
	}}
	eng, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.CreateTask(ctx, Task{Name: "Fills", GoalDomain: GoalMonitoring, GoalObjective: "Monitor fills", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "trade.fill"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	stamp := now.UnixMilli()
	st := eng.Store()
	_, err = st.db.Exec(`CREATE TRIGGER fail_admit BEFORE INSERT ON task_runs BEGIN SELECT RAISE(ABORT,'fault'); END`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.AcceptFill(ctx, verifiedReceipt("one", stamp)); err == nil {
		t.Fatal("failed write acknowledged")
	}
	if _, err = st.db.Exec("DROP TRIGGER fail_admit"); err != nil {
		t.Fatal(err)
	}
	if n, err := eng.AcceptFill(ctx, verifiedReceipt("one", stamp)); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for i := 0; i < 100; i++ {
		runs, _ := st.ListRuns(ctx, task.ID, 10)
		if len(runs) == 1 && runs[0].Status == "completed" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	task, err = st.GetTask(ctx, task.ID)
	if err != nil || task.RunCount != 1 {
		t.Fatal(task.RunCount, err)
	}
	if _, err = st.admitTrigger(ctx, task, "trade.fill:"+verifiedReceipt("two", stamp).Key(), stamp, "", false); err != nil {
		t.Fatal(err)
	}
	eng.Close()
	now = now.Add(31 * 24 * time.Hour)
	eng, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if ok, err := eng.Store().ClaimTaskSignal(ctx, task.ID, "bar", 1, "close"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	for _, id := range []string{"one", "two"} {
		if n, err := eng.AcceptFill(ctx, verifiedReceipt(id, stamp)); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	}
	runs, err := eng.Store().ListRuns(ctx, task.ID, 10)
	if err != nil || len(runs) != 2 || calls.Load() != 1 {
		t.Fatal(runs, err, calls.Load())
	}
}

func TestCoreLifecycleTaskCloseFinal(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	e.Start(t.Context())
	e.Stop()
	e.Start(t.Context())
	if !e.spawnTracked(func(context.Context) {}) {
		t.Fatal("Stop prevented normal restart")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	defer e.Stop()
	e.Start(t.Context())
	if e.spawnTracked(func(context.Context) {}) {
		t.Error("Start resurrected a closed engine")
	}
}

func TestStep312ParentCancellation(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e.Start(ctx)
	done := make(chan struct{})
	if !e.spawnTracked(func(ctx context.Context) { <-ctx.Done(); close(done) }) {
		t.Fatal("worker refused")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler cancellation orphaned a tracked worker")
	}
	if e.spawnTracked(func(context.Context) {}) {
		t.Error("admitted work on canceled parent")
	}
	e.Start(t.Context())
	restarted := make(chan error, 1)
	if !e.spawnTracked(func(ctx context.Context) { restarted <- ctx.Err() }) {
		t.Fatal("could not restart after cancellation")
	}
	select {
	case err := <-restarted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("new generation stalled")
	}
}

func TestStep312FillAuthority(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, err = e.CreateTask(ctx, Task{Name: "Fills", GoalDomain: GoalMonitoring, GoalObjective: "Review verified fills", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "trade.fill"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{"trade.fill", " TRADE.FILL ", "trade.fill:spoof", "trade.fill.fake"} {
		if n := e.EmitEvent(ctx, topic, `{"fillId":"unverified"}`); n != 0 {
			t.Errorf("unverified fill dispatched %d runs", n)
		}
	}
	for _, receipt := range []fillevent.Receipt{
		nil, fillevent.Verified{AtMS: 1, FillID: "fake"}, fillevent.PaperFill{CreatedAt: 1},
		fillevent.Recovered{Key: "paper:spoof", AtMS: 1}, fillevent.Recovered{Key: " ", AtMS: 1},
		verifiedReceipt("bad", 0), verifiedReceipt(" ", 1),
	} {
		if _, err = e.AcceptFill(ctx, receipt); err == nil {
			t.Errorf("invalid receipt accepted: %+v", receipt)
		}
	}
}

func TestStep312ManualRunDrain(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	dir := t.TempDir()
	e, err := NewEngine(Config{DataDir: dir, DomainRunner: func(ctx context.Context, _ Task, _ RunInput) (RunOutput, error) {
		close(started)
		<-ctx.Done()
		<-release
		return RunOutput{Status: "failed"}, ctx.Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(t.Context(), Task{Name: "Manual", GoalDomain: GoalMonitoring, GoalObjective: "Monitor manual action", ScheduleKind: ScheduleOnce, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = e.RunTaskNow(t.Context(), task.ID, RunInput{TriggerSource: "manual"})
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("runner did not start")
	}
	closing := make(chan error, 1)
	go func() { closing <- e.Close() }()
	select {
	case err := <-closing:
		t.Errorf("closed storage before runner drained: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("manual run not canceled")
	}
	if t.Failed() {
		return
	}
	if err := <-closing; err != nil {
		t.Fatal(err)
	}
	again, err := NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	runs, err := again.Store().ListRuns(t.Context(), task.ID, 5)
	if err != nil || len(runs) != 1 || runs[0].Status != "failed" {
		t.Fatalf("manual disposition after shutdown: %+v %v", runs, err)
	}
}

func TestStep312FillStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	e, err := NewEngine(Config{DataDir: t.TempDir(), IsKillActive: func(probe context.Context) bool {
		close(entered)
		<-probe.Done()
		return true
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Fills", GoalDomain: GoalMonitoring, GoalObjective: "Monitor fills", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "trade.fill"}, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalSemiAuto, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.AcceptFill(ctx, verifiedReceipt("one", time.Now().UnixMilli()))
		done <- err
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("admission skipped", err)
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("probe stalled")
	}
	stopped := make(chan struct{})
	go func() { e.Stop(); close(stopped) }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("canceled admission acknowledged")
		}
	case <-time.After(time.Second):
		cancel()
		<-done
		t.Error("stop did not cancel admission")
	}
	<-stopped
	if runs, err := e.Store().ListRuns(t.Context(), task.ID, 10); err != nil || len(runs) != 0 {
		t.Fatal(runs, err)
	}
}

func TestStep312AdmissionDrain(t *testing.T) {
	for _, path := range []string{"tick", "observation"} {
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			probe := make(chan context.Context, 1)
			release := make(chan struct{})
			e, err := NewEngine(Config{DataDir: t.TempDir(), IsKillActive: func(c context.Context) bool {
				probe <- c
				<-release
				return true
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			_, err = e.CreateTask(ctx, Task{Name: "Monitor", GoalDomain: GoalMonitoring, GoalObjective: "Watch ticks", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.tick"}, Status: StatusActive})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if path == "tick" {
					e.Tick(ctx)
					return
				}
				e.Observe(ctx, Observation{Topic: "market.tick", Source: "market:BTC", Timestamp: 1, Payload: []byte("{}")})
			}()
			var c context.Context
			select {
			case c = <-probe:
			case <-done:
				t.Fatal("missing policy check")
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("probe stalled")
			}
			stopped := make(chan struct{})
			go func() { e.Stop(); close(stopped) }()
			select {
			case <-stopped:
				t.Error("Stop returned with policy admission in flight")
			case <-c.Done():
			case <-time.After(2 * time.Second):
				t.Error("Stop did not cancel admission")
			}
			close(release)
			<-done
			<-stopped
			e.Tick(ctx)
			select {
			case <-probe:
				t.Error("stopped engine admitted tick")
			default:
			}
		})
	}
}

func TestStep312ReceiptScopeAndReportFailures(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Receipts", GoalDomain: GoalMonitoring, GoalObjective: "Verify scope", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "trade.fill"}, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	v := verifiedReceipt("x", time.Now().UnixMilli())
	v.AccountIndex = 7
	v.VaultAddress = "vault"
	if v.Key() != `["hyperliquid","testnet","venue:test",7,"vault","BTC","x"]` {
		t.Fatalf("changed durable key %s", v.Key())
	}
	if n, err := e.AcceptFill(ctx, fillevent.Recovered{Key: v.Key(), AtMS: v.AtMS}); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	v.AtMS++
	if n, err := e.AcceptFill(ctx, v); err != nil || n != 0 {
		t.Fatal("review-only recovery ran again", n, err)
	}
	overview, err := e.ReadOverview(ctx)
	if err != nil || !overview.Complete || overview.Source != "tasks" || overview.AsOf == 0 || len(overview.RecentRuns) != 1 || overview.RecentRuns[0].Outcome != "blocked" {
		t.Fatal(overview, err)
	}
	detail, err := e.ReadDetail(ctx, task.ID)
	if err != nil || detail.Task.ID != task.ID || len(detail.Runs) != 1 || detail.Runs[0].Status != "blocked" {
		t.Fatal("detail lost the recovered run", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if result, err := e.ReadDetail(cancelled, task.ID); err == nil || result != nil {
		t.Fatal("cancelled detail read reported success")
	}
	if _, err := e.store.db.Exec("ALTER TABLE task_revisions RENAME TO unavailable_revisions"); err != nil {
		t.Fatal(err)
	}
	if result, err := e.ReadDetail(ctx, task.ID); err == nil || result != nil {
		t.Fatal("partial task detail escaped")
	}
	if result, err := e.ReadReflections(ctx, task.ID, 10); err == nil || result != nil {
		t.Fatal("partial revision read reported success")
	}
	if _, err := e.store.db.Exec("ALTER TABLE task_logs RENAME TO unavailable_logs"); err != nil {
		t.Fatal(err)
	}
	if result, err := e.ReadRejections(ctx, task.ID, 10); err == nil || result != nil {
		t.Fatal("partial log read reported success")
	}
}

func BenchmarkTaskAdmissionIdle(b *testing.B) {
	e, err := NewEngine(Config{DataDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer e.Close()
	ctx := b.Context()
	e.Tick(ctx)
	b.ResetTimer()
	for range b.N {
		e.Tick(ctx)
	}
	b.StopTimer()
}

func TestStep312WatchAdmission(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { return RunOutput{Status: "completed"}, nil }}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Watch", GoalDomain: GoalMonitoring, GoalObjective: "Check updates", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "wallet.watch.activity"}, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	v := Observation{Topic: "wallet.watch.activity", Source: "watch:test:receive:balance", Timestamp: time.Now().Unix(), Payload: []byte(`{"walletId":"test","direction":"receive"}`)}
	if e.EmitEvent(ctx, v.Topic, string(v.Payload)) != 0 {
		t.Fatal("raw watch event bypassed identity")
	}
	bad := v
	bad.Payload = []byte("null")
	if e.Observe(ctx, bad) != 0 {
		t.Fatal("invalid watch payload admitted")
	}
	bad = v
	bad.Source = "intel:test"
	if e.Observe(ctx, bad) != 0 {
		t.Fatal("wrong source admitted")
	}
	if e.Observe(ctx, v) != 1 {
		t.Fatal("valid watch signal dropped")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if e.Observe(ctx, v) != 0 {
		t.Error("duplicate watch signal after restart")
	}
	e.Stop()
	if e.HasActiveTasks(ctx) || e.HasActiveEventTasks(ctx) {
		t.Error("stopped engine advertised active tasks")
	}
	if _, err = e.PrepareEdit(ctx, task); err == nil {
		t.Error("prepared edit after stop")
	}
	if _, err = e.Pause(ctx, task.ID, "stopped"); err == nil {
		t.Error("mutated task after stop")
	}
}

func TestStep312PaperSettlement(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(ctx, Task{Name: "Attribution", GoalDomain: GoalMonitoring, GoalObjective: "Review results", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "trade.fill"}})
	if err != nil {
		t.Fatal(err)
	}
	record := func(id string, n int64) error {
		return e.RecordPaperSettlement(ctx, PaperSettlement{TaskID: task.ID, PositionID: id, MicroUSD: n, ClosedAt: 1700000000, Summary: "closed"})
	}
	if err = record("pp-1-p-pf-1", -2000000); err != nil {
		t.Fatal(err)
	}
	if err = record("pp-1", -3000000); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Store().PruneRetention(ctx, 1, 0); err != nil {
		t.Fatal(err)
	}
	if loss, err := e.DailyLossMicroUSD(ctx, task.ID, 1700000001); err != nil || loss != 0 {
		t.Fatal("settlement moved to receipt day", loss, err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for _, id := range []string{"pp-1-p-pf-1", "pp-1"} {
		amount := int64(-2000000)
		if id == "pp-1" {
			amount = -3000000
		}
		if err = record(id, amount); err != nil {
			t.Fatal(err)
		}
	}
	if loss, err := e.DailyLossMicroUSD(ctx, task.ID, 0); err != nil || loss != 5000000 {
		t.Errorf("repeated paper loss %d %v", loss, err)
	}
	if err = record("pp-1", -4000000); err == nil {
		t.Error("accepted contradictory settlement")
	}
}
