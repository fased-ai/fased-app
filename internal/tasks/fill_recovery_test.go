package tasks

import (
	"context"
	"strings"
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
	if _, err = st.admitTrigger(ctx, task, "trade.fill:"+verifiedReceipt("two", stamp).Key(), stamp, "", "event:trade.fill"); err != nil {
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
			// Give the timer path real expiry work. The observation path must
			// still drain its policy check without a timer.
			monitor := Task{Name: "Monitor", GoalDomain: GoalMonitoring, GoalObjective: "Watch ticks", ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.tick"}, Status: StatusActive}
			if path == "tick" {
				monitor.Constraints.ExpiresAt = time.Now().Add(time.Minute).Unix()
			}
			_, err = e.CreateTask(ctx, monitor)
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

func TestCompetingFillCanOnlyRecordBlocked(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1900000000, 0)
	var calls atomic.Int32
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls.Add(1)
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "One fill", Status: StatusActive, GoalDomain: GoalMonitoring, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "trade.fill"}, ExecMode: ExecStandalone, Constraints: TaskConstraints{MaxRuns: 1}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := e.store.admitTrigger(ctx, job, "trade.fill:first", now.UnixMilli(), "", "event:trade.fill")
	if err != nil || id == "" {
		t.Fatal(err)
	}
	events, detach := e.Subscribe()
	defer detach()
	if n, err := e.AcceptFill(ctx, verifiedReceipt("competing", now.UnixMilli())); err != nil || n != 0 {
		t.Errorf("blocked admission spawned work: %d %v", n, err)
	}
	e.wg.Wait()
	checkBlockedNotice(t, e, events, job.ID)
	runs, err := e.store.ListRuns(ctx, job.ID, 3)
	if err != nil || len(runs) != 2 || calls.Load() != 0 {
		t.Fatal("blocked fill took effect", calls.Load(), err)
	}
	if err = e.store.DeleteTask(ctx, job.ID); err == nil {
		t.Error("lost unresolved receipt")
	}
}

func TestObservationRiskRefusalBeforeDispatch(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		t.Error("ran without risk evidence")
		return RunOutput{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Risk", Status: StatusActive, GoalDomain: GoalTrading, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.trade"}, ExecMode: ExecStandalone, Constraints: TaskConstraints{DailyLossCapUSD: 5}})
	if err != nil {
		t.Fatal(err)
	}
	events, detach := e.Subscribe()
	defer detach()
	if e.Observe(ctx, Observation{Topic: "market.trade", Source: "market:1", Timestamp: 100, Payload: []byte("{}")}) != 1 {
		t.Fatal("not admitted")
	}
	e.wg.Wait()
	checkBlockedNotice(t, e, events, job.ID)
	runs, err := e.store.ListRuns(ctx, job.ID, 3)
	if err != nil || len(runs) != 1 || runs[0].Status != "blocked" || runs[0].ActionTaken != "trigger_blocked" {
		t.Fatal(runs, err)
	}
	cur, err := e.store.GetTask(ctx, job.ID)
	if err != nil || cur.RunCount != 0 {
		t.Fatal(cur.RunCount, err)
	}
}

func TestDeleteRollsBackWhenClaimCleanupFails(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, Task{Name: "Preserve", Status: StatusDraft, GoalDomain: GoalMonitoring})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := e.store.ClaimTaskSignal(ctx, a.ID, "condition", 1, "signal"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, err = e.store.db.Exec("CREATE TRIGGER reject_cleanup BEFORE DELETE ON task_signal_dedupe BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
		t.Fatal(err)
	}
	if err = e.DeleteTask(ctx, a.ID); err == nil {
		t.Fatal("partial cleanup reported success")
	}
	if _, err = e.GetTask(ctx, a.ID); err != nil {
		t.Fatal("lost task", err)
	}
	if ok, err := e.store.ClaimTaskSignal(ctx, a.ID, "condition", 1, "signal"); err != nil || ok {
		t.Fatal("lost claim", ok, err)
	}
}

func TestBroadcastAccountsForBusyAndFailedSubscribers(t *testing.T) {
	ctx := t.Context()
	var effects atomic.Int32
	cfg := Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		effects.Add(1)
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	create := func(name string) Task {
		task, err := e.CreateTask(ctx, Task{Name: name, GoalDomain: GoalMonitoring, Status: StatusActive,
			ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "webhook.tradingview"}})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	create("ready")
	busy, fault := create("busy"), create("fault")
	e.runMu.Lock()
	e.inFlight[busy.ID] = func() {}
	e.runMu.Unlock()
	if _, err = e.store.db.Exec("CREATE TRIGGER fail_one BEFORE INSERT ON task_runs WHEN NEW.task_id='" + fault.ID + "' BEGIN SELECT RAISE(ABORT,'private fault'); END"); err != nil {
		t.Fatal(err)
	}
	const payload = `{"source":"tradingview","alertId":"fanout-1"}`
	if _, n, err := e.DispatchWebhook(ctx, "", payload); err == nil || n != 1 {
		t.Errorf("partial admission reported success: %d %v", n, err)
	}
	e.wg.Wait()
	if _, err = e.store.db.Exec("DROP TRIGGER fail_one"); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rows, err := e.store.ListRuns(ctx, busy.ID, 2)
	if err != nil || len(rows) != 1 || rows[0].Status != "blocked" || rows[0].ActionTaken != "trigger_blocked" || rows[0].DecisionSummary == "" {
		t.Error("missing busy decision", rows, err)
	}
	if _, n, err := e.DispatchWebhook(ctx, "", payload); err != nil || n != 1 {
		t.Error("retry should admit only the failed write", n, err)
	}
	e.wg.Wait()
	if effects.Load() != 2 {
		t.Error("effects after replay", effects.Load())
	}
}

func TestLinkedTaskAdmissionRechecksParent(t *testing.T) {
	for _, mode := range []string{"removed", "replaced", "paused", "expired", "calendar unlink", "calendar pause", "calendar expiry", "replay", "receipt fault"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1900000000, 0)
			clock := func() time.Time { return now }
			var e *Engine
			var parent, child Task
			var edge TaskEdge
			var calls atomic.Int32
			var checked atomic.Bool
			cfg := Config{DataDir: t.TempDir(), Now: clock, DomainRunner: func(_ context.Context, job Task, _ RunInput) (RunOutput, error) {
				if job.ID == child.ID {
					calls.Add(1)
				}
				return RunOutput{Status: "completed"}, nil
			}, IsMacroWindow: func(context.Context, int, int, []string) (bool, string) {
				switch mode {
				case "calendar unlink":
					if err := e.store.DeleteEdge(ctx, parent.ID, edge.ID); err != nil {
						t.Error(err)
					}
				case "calendar pause":
					if _, err := e.Pause(ctx, parent.ID, "revoked"); err != nil {
						t.Error(err)
					}
				case "calendar expiry":
					now = now.Add(time.Minute)
				}
				return false, ""
			}, ReadPaperExposure: func(c context.Context, id string) (PaperExposure, error) {
				if id == child.ID && checked.CompareAndSwap(false, true) {
					switch mode {
					case "removed", "replaced":
						if err := e.store.DeleteEdge(ctx, parent.ID, edge.ID); err != nil {
							t.Error(err)
						}
						if mode == "replaced" {
							altered := edge
							altered.PayloadMapJSON = `{"source":"changed"}`
							if _, err := e.store.AddEdge(ctx, altered); err != nil {
								t.Error(err)
							}
						}
					case "expired":
						now = now.Add(time.Minute)
					case "paused":
						if _, err := e.Pause(ctx, parent.ID, "revoked"); err != nil {
							t.Error(err)
						}
					}
				}
				return flatPaperExposure(clock)(c, id)
			}}
			var err error
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			create := func(name string) Task {
				limits := TaskConstraints{DailyLossCapUSD: 10}
				if name == "Child" {
					limits.MacroBlackoutMin = 30
				}
				if mode == "expired" || mode == "calendar expiry" {
					limits.ExpiresAt = now.Unix() + 60
				}
				job, err := e.CreateTask(ctx, Task{Name: name, GoalDomain: GoalTrading, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 60}, Constraints: limits})
				if err != nil {
					t.Fatal(err)
				}
				return job
			}
			parent, child = create("Parent"), create("Child")
			edge, err = e.store.AddEdge(ctx, TaskEdge{ParentTaskID: parent.ID, ChildTaskID: child.ID, Condition: EdgeOnSuccess})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "receipt fault" {
				if _, err = e.store.db.Exec(`CREATE TRIGGER fail_child BEFORE INSERT ON task_runs
				WHEN NEW.status='completed' AND NEW.trigger_source LIKE 'dag:%' BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
					t.Fatal(err)
				}
			}
			run, err := e.RunTaskNow(ctx, parent.ID, RunInput{})
			if err != nil {
				t.Fatal(err)
			}
			e.wg.Wait()
			if !checked.Load() {
				t.Fatal("child never reached risk check")
			}
			if mode == "receipt fault" {
				rows, err := e.ListRuns(ctx, child.ID, 2)
				if err != nil || len(rows) != 1 || rows[0].Status != "uncertain" || rows[0].ParentRunID != run.ID || calls.Load() != 1 {
					t.Fatal("lost interrupted child identity", rows, err)
				}
				return
			}
			if mode == "calendar unlink" || mode == "calendar pause" || mode == "calendar expiry" {
				rows, err := e.ListRuns(ctx, child.ID, 2)
				if err != nil || len(rows) != 1 || rows[0].Status != "skipped" || rows[0].ParentRunID != run.ID || calls.Load() != 0 {
					t.Fatal("expected one skipped linked receipt", calls.Load(), rows, err)
				}
				return
			}
			if mode != "replay" {
				if calls.Load() != 0 {
					t.Fatal("dispatched after link or parent changed")
				}
				return
			}
			if calls.Load() != 1 {
				t.Fatal("missing first dispatch")
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			now = now.Add(31 * 24 * time.Hour)
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if _, err = e.store.ClaimTaskSignal(ctx, child.ID, "bar", 1, "close"); err != nil {
				t.Fatal(err)
			}
			e.dispatchChildren(ctx, parent, run, RunOutput{}, 1)
			e.wg.Wait()
			if calls.Load() != 1 {
				t.Fatal("replayed parent receipt", calls.Load())
			}
			if _, err = e.RunTaskNow(ctx, parent.ID, RunInput{}); err != nil {
				t.Fatal(err)
			}
			e.wg.Wait()
			if calls.Load() != 2 {
				t.Fatal("new parent receipt suppressed")
			}
		})
	}
}

func checkBlockedNotice(t *testing.T, e *Engine, events <-chan TaskEvent, taskID string) {
	t.Helper()
	hints, projections := 0, 0
	for len(events) > 0 {
		hint := <-events
		if hint.Event != RunCompleted {
			continue
		}
		hints++
		if hint.TaskID != taskID || hint.Run == nil || hint.Run.Status != "blocked" {
			t.Fatal("wrong blocked hint")
		}
		// The committed status must determine delivery, even with a stale hint.
		hint.Run.Status = "completed"
		for range 2 {
			err := e.DeliverNotices(t.Context(), &hint, func(_ context.Context, ev TaskEvent, recovery bool) error {
				projections++
				if !recovery || ev.Run.Status != "blocked" || ev.Run.ID != hint.Run.ID || ev.Run.DecisionSummary == "" {
					t.Error("blocked receipt was not inbox-only")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if hints != 1 || projections != 1 {
		t.Fatalf("blocked receipt hints=%d projections=%d", hints, projections)
	}
}

func TestPaperSettlementReceiptRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Settlement", GoalDomain: GoalMonitoring, Status: StatusDraft, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	leg := PaperSettlement{TaskID: job.ID, PositionID: "position-partial-1", ClosedAt: 1700000000, MicroUSD: -31}
	for _, fault := range []string{
		"BEFORE INSERT ON task_runs BEGIN SELECT RAISE(IGNORE); END",
		"BEFORE INSERT ON task_runs BEGIN SELECT RAISE(ABORT,'failed write'); END",
		"AFTER INSERT ON task_runs BEGIN UPDATE task_runs SET pnl_microusd=0 WHERE id=NEW.id; END",
	} {
		if _, err = e.store.db.Exec("CREATE TRIGGER miss_close " + fault); err != nil {
			t.Fatal(err)
		}
		if err = e.RecordPaperSettlement(ctx, leg); err == nil {
			t.Error("missing or altered loss acknowledged", fault)
		}
		if _, err = e.store.db.Exec("DROP TRIGGER miss_close"); err != nil {
			t.Fatal(err)
		}
		if got, err := e.ListRuns(ctx, job.ID, 10); err != nil || len(got) != 0 {
			t.Fatal("bad settlement committed", len(got), err)
		}
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	// Simultaneous redeliveries after a missed receipt, then a lost acknowledgement.
	results := make(chan error, 100)
	start := make(chan struct{})
	for range cap(results) {
		go func() { <-start; results <- e.RecordPaperSettlement(ctx, leg) }()
	}
	close(start)
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if _, err = e.store.db.Exec("CREATE TRIGGER fail_new BEFORE INSERT ON task_runs BEGIN SELECT RAISE(ABORT,'duplicate insert'); END"); err != nil {
		t.Fatal(err)
	}
	if err = e.RecordPaperSettlement(ctx, leg); err != nil {
		t.Fatal(err)
	}
	if rows, err := e.ListRuns(ctx, job.ID, 10); err != nil || len(rows) != 1 {
		t.Fatal("duplicate close", len(rows), err)
	}
	if n, err := e.DailyLossMicroUSD(ctx, job.ID, leg.ClosedAt); err != nil || n != 31 {
		t.Fatal("missing or repeated loss", n, err)
	}
	if n, err := e.DailyLossMicroUSD(ctx, job.ID, leg.ClosedAt+1); err != nil || n != 0 {
		t.Fatal("loss moved", n, err)
	}
}

func TestPaperSettlementZeroIdentity(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Flat", GoalDomain: GoalMonitoring, Status: StatusDraft, ExecMode: ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	leg := PaperSettlement{TaskID: job.ID, PositionID: "flat", ClosedAt: 1700000000}
	if err = e.RecordPaperSettlement(ctx, leg); err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.PruneRetention(ctx, 1, 1); err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if err = e.RecordPaperSettlement(ctx, leg); err != nil {
		t.Fatal(err)
	}
	leg.MicroUSD = -7
	if err = e.RecordPaperSettlement(ctx, leg); err == nil {
		t.Error("flat close replayed as loss")
	}
	if loss, err := e.DailyLossMicroUSD(ctx, job.ID, 0); err != nil || loss != 0 {
		t.Fatal(loss, err)
	}
}

func TestFillIgnoredClaimRecovery(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(1700000000, 0)
	e, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Claims", GoalDomain: GoalMonitoring, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "trade.fill"}, ExecMode: ExecStandalone, Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	// Outside the current window, so a blocked receipt is required.
	event := verifiedReceipt("replay", now.UnixMilli()+1)
	for _, fault := range []string{
		"BEFORE INSERT ON task_signal_dedupe WHEN NEW.signal_kind='event' BEGIN SELECT RAISE(IGNORE); END",
		"AFTER INSERT ON task_runs BEGIN DELETE FROM task_runs WHERE id=NEW.id; END",
		"BEFORE INSERT ON task_signal_dedupe WHEN NEW.signal_kind!='event' BEGIN SELECT RAISE(IGNORE); END",
	} {
		if _, err = e.store.db.Exec("CREATE TRIGGER drop_claim " + fault); err != nil {
			t.Fatal(err)
		}
		if _, err = e.AcceptFill(ctx, event); err == nil {
			t.Error("missing fill evidence acknowledged", fault)
		}
		if _, err = e.store.db.Exec("DROP TRIGGER drop_claim"); err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan error, 100)
	start := make(chan struct{})
	for range cap(results) {
		go func() {
			<-start
			n, err := e.AcceptFill(ctx, event)
			if n != 0 {
				t.Error("dispatched blocked fill", n)
			}
			results <- err
		}()
	}
	close(start)
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if rows, err := e.ListRuns(ctx, job.ID, 5); err != nil || len(rows) != 1 || rows[0].Status != "blocked" {
		t.Fatal("missing blocked disposition", len(rows), err)
	}
}

func TestWebhookReplayEvidence(t *testing.T) {
	for _, mode := range []string{"lost claim", "lost receipt", "lost log", "completed", "blocked"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1900000000, 0)
			var calls atomic.Int32
			cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
				calls.Add(1)
				return RunOutput{Status: "completed"}, nil
			}}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			job, err := e.CreateTask(ctx, Task{Name: "Replay", GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "webhook.tradingview"}})
			if err != nil {
				t.Fatal(err)
			}
			const payload = `{"source":"tradingview","alertId":"alert-A"}`
			const remove = `DELETE FROM task_signal_dedupe WHERE node_id GLOB '@source:webhook:*'`
			fault := map[string]string{
				"lost claim":   "AFTER INSERT ON task_logs BEGIN " + remove + "; END",
				"lost receipt": "AFTER INSERT ON task_logs BEGIN DELETE FROM task_runs WHERE id=NEW.run_id; END",
				"lost log":     "BEFORE INSERT ON task_logs BEGIN SELECT RAISE(IGNORE); END",
			}[mode]
			if fault != "" {
				if _, err = e.store.db.Exec("CREATE TRIGGER lose_identity " + fault); err != nil {
					t.Fatal(err)
				}
				if _, _, err = e.DispatchWebhook(ctx, job.ID, payload); err == nil || calls.Load() != 0 {
					t.Fatal("dispatched without identity", calls.Load(), err)
				}
				if _, err = e.store.db.Exec("DROP TRIGGER lose_identity"); err != nil {
					t.Fatal(err)
				}
			}
			want := int32(1)
			if mode == "blocked" {
				want = 0
				e.runMu.Lock()
				e.inFlight[job.ID] = func() {}
				e.runMu.Unlock()
				_, n, err := e.DispatchWebhook(ctx, "", payload)
				e.runMu.Lock()
				delete(e.inFlight, job.ID)
				e.runMu.Unlock()
				if err == nil || n != 0 {
					t.Fatal("expected blocked broadcast", n, err)
				}
			} else if _, _, err = e.DispatchWebhook(ctx, job.ID, payload); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != want {
				t.Fatal("first delivery", calls.Load())
			}
			if _, err = e.store.db.Exec(remove); err != nil {
				t.Fatal(err)
			}
			if mode == "completed" {
				// Reopen an older store with only the task-first log index.
				if _, err = e.store.db.Exec(`DROP INDEX idx_task_logs_webhook_source; DROP INDEX idx_task_webhook_source; CREATE INDEX idx_task_logs_trigger_source ON task_logs(task_id, ` + webhookLogSource + `) WHERE ` + webhookLog + `;`); err != nil {
					t.Fatal(err)
				}
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			now = now.Add(time.Hour)
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if mode == "completed" {
				var a, b, c int
				var plan string
				if err = e.store.db.QueryRowContext(ctx, "EXPLAIN QUERY PLAN "+webhookEvidenceSQL, job.ID, "webhook:tradingview:a", "run", "{}").Scan(&a, &b, &c, &plan); err != nil || !strings.Contains(plan, "SEARCH task_logs USING INDEX idx_task_logs_webhook_source") {
					t.Fatal("webhook identity lookup", plan, err)
				}
				t.Log(plan)
				rows, err := e.store.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+priorWebhookSQL, "@source:webhook:tradingview:a", "webhook:tradingview:a")
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var probes string
				for rows.Next() {
					if err = rows.Scan(&a, &b, &c, &plan); err != nil {
						t.Fatal(err)
					}
					probes += plan + " "
				}
				t.Log(probes)
				if err = rows.Err(); err != nil || !strings.Contains(probes, "idx_task_webhook_source") || !strings.Contains(probes, "idx_task_logs_webhook_source") || strings.Contains(probes, "SCAN task_") {
					t.Fatal("missing source lookup", err)
				}
			}
			target := ""
			if mode == "blocked" {
				target = job.ID
			}
			_, n, err := e.DispatchWebhook(ctx, target, `{"source":"tradingview","alertId":"alert-A","price":42}`)
			e.wg.Wait()
			if err == nil || n != 0 || calls.Load() != want {
				t.Fatal("lost marker allowed replay", n, calls.Load(), err)
			}
			if _, _, err = e.DispatchWebhook(ctx, job.ID, `{"source":"tradingview","alertId":"alert-B"}`); err != nil || calls.Load() != want+1 {
				t.Fatal("new alert blocked", calls.Load(), err)
			}
		})
	}
}

func TestWebhookRetryGrantBinding(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
		calls.Add(1)
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j, err := e.CreateTask(ctx, Task{Name: "Grant", Status: StatusActive, GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "webhook.tradingview"}})
	if err != nil {
		t.Fatal(err)
	}
	const payload = `{"source":"tradingview","alertId":"private-alert","message":"private-message"}`
	db := e.store.db
	if _, err = db.Exec(`CREATE TRIGGER skip_binding BEFORE INSERT ON task_signal_dedupe WHEN NEW.task_id='' BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.DispatchWebhook(ctx, j.ID, payload); err == nil || calls.Load() != 0 {
		t.Fatal("dispatched without audience", err)
	}
	if _, err = db.Exec(`DROP TRIGGER skip_binding; CREATE TRIGGER fail_task BEFORE INSERT ON task_runs BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.DispatchWebhook(ctx, j.ID, payload); err == nil || calls.Load() != 0 {
		t.Fatal("dispatched without receipt", err)
	}
	if _, err = db.Exec("DROP TRIGGER fail_task"); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err = db.QueryRow("SELECT node_id||signal_kind FROM task_signal_dedupe WHERE task_id=''").Scan(&stored); err != nil || strings.Contains(stored, "private") || strings.Contains(stored, j.ID) {
		t.Fatal("missing or unredacted binding", err)
	}
	if _, err = e.Pause(ctx, j.ID, "review"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Activate(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.DispatchWebhook(ctx, j.ID, payload); err != ErrWebhookDuplicate || calls.Load() != 0 {
		t.Fatal("old alert reached fresh grant", err)
	}
}

func TestWebhookBindingDuringRetry(t *testing.T) {
	for _, targeted := range []bool{true, false} {
		name := "broadcast"
		if targeted {
			name = "targeted"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			var calls atomic.Int32
			e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
				calls.Add(1)
				return RunOutput{Status: "completed"}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			job, err := e.CreateTask(ctx, Task{Name: "Binding", Status: StatusActive, GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "webhook.tradingview"}})
			if err != nil {
				t.Fatal(err)
			}
			target := ""
			if targeted {
				target = job.ID
			}
			send := func() error {
				_, _, err := e.DispatchWebhook(ctx, target, `{"source":"tradingview","alertId":"retry","side":"buy"}`)
				e.wg.Wait()
				return err
			}
			db := e.store.db
			if _, err = db.Exec("CREATE TRIGGER fail_once BEFORE INSERT ON task_runs BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
				t.Fatal(err)
			}
			if err = send(); err == nil || calls.Load() != 0 {
				t.Fatal("initial admission", err)
			}
			if _, err = db.Exec("DROP TRIGGER fail_once"); err != nil {
				t.Fatal(err)
			}
			for _, change := range []string{"DELETE FROM task_signal_dedupe WHERE task_id=''", "UPDATE task_signal_dedupe SET signal_kind='{}' WHERE task_id=''"} {
				if _, err = db.Exec("CREATE TRIGGER change_binding AFTER INSERT ON task_logs WHEN NEW.seq=0 BEGIN " + change + "; END"); err != nil {
					t.Fatal(err)
				}
				if err = send(); err == nil || calls.Load() != 0 {
					t.Fatal("changed binding dispatched", calls.Load(), err)
				}
				if _, err = db.Exec("DROP TRIGGER change_binding"); err != nil {
					t.Fatal(err)
				}
			}
			if err = send(); err != nil || calls.Load() != 1 {
				t.Fatal("retry lost", calls.Load(), err)
			}
			if err = send(); err == nil || calls.Load() != 1 {
				t.Fatal("replay", calls.Load(), err)
			}
		})
	}
}

func TestWebhookMissingBindingAfterRestart(t *testing.T) {
	for _, mode := range []string{"retarget", "changed payload", "expanded audience"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var calls atomic.Int32
			cfg := Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
				calls.Add(1)
				return RunOutput{Status: "completed"}, nil
			}}
			e, err := NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			add := func(name string) Task {
				t.Helper()
				job, err := e.CreateTask(ctx, Task{Name: name, GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, Status: StatusActive, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "webhook.tradingview"}})
				if err != nil {
					t.Fatal(err)
				}
				return job
			}
			old := add("original")
			const body = `{"source":"tradingview","alertId":"cold-A","side":"buy"}`
			var fresh Task
			target := ""
			damage := "DELETE FROM task_signal_dedupe WHERE task_id='';"
			switch mode {
			case "retarget":
				target = old.ID
			case "changed payload":
				// A genuine partial failure leaves an unclaimed subscriber.
				fresh = add("missed")
				if _, err = e.store.db.Exec("CREATE TRIGGER miss BEFORE INSERT ON task_runs WHEN NEW.task_id='" + fresh.ID + "' BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
					t.Fatal(err)
				}
				damage += "DROP TRIGGER miss; DELETE FROM task_logs WHERE stage='trigger';" // claim only
			case "expanded audience":
				damage += "DELETE FROM task_signal_dedupe WHERE signal_kind='event';" // log only
			}
			_, _, err = e.DispatchWebhook(ctx, target, body)
			e.wg.Wait()
			if (mode == "changed payload" && err != ErrWebhookAdmissionIncomplete) || (mode != "changed payload" && err != nil) || calls.Load() != 1 {
				t.Fatal("first delivery", calls.Load(), err)
			}
			if _, err = e.store.db.Exec(damage); err != nil {
				t.Fatal(err)
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = NewEngine(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if fresh.ID == "" {
				fresh = add("later")
			}
			payload := body
			if mode == "changed payload" {
				payload = strings.Replace(body, "buy", "sell", 1)
			}
			if mode == "retarget" {
				target = fresh.ID
			}
			_, n, err := e.DispatchWebhook(ctx, target, payload)
			e.wg.Wait()
			if err != ErrWebhookDuplicate || n != 0 || calls.Load() != 1 {
				t.Error("rebound surviving evidence", calls.Load(), n, err)
			}
			var count int
			if err = e.store.db.QueryRow("SELECT COUNT(*) FROM task_signal_dedupe WHERE task_id=''").Scan(&count); err != nil || count != 0 {
				t.Error("invented replacement binding", count, err)
			}
			if _, _, err = e.DispatchWebhook(ctx, fresh.ID, strings.Replace(body, "cold-A", "cold-B", 1)); err != nil || calls.Load() != 2 {
				t.Error("independent alert", calls.Load(), err)
			}
		})
	}
}

func TestObservationLookupGap(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(_ context.Context, _ Task, in RunInput) (RunOutput, error) {
		calls.Add(1)
		if in.EventPayloadJSON != `{"fresh":true}` {
			t.Error("failed observation replayed")
		}
		return RunOutput{Status: "completed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Liquidation", GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.*"}})
	if err != nil || !e.HasActiveEventTasks(ctx) || e.activeCacheDirty.Load() {
		t.Fatal("cold index", err)
	}
	stream, closeStream := e.Subscribe()
	defer closeStream()
	setCount := func(n any) {
		t.Helper()
		if _, err := e.store.db.Exec("UPDATE tasks SET run_count=? WHERE id=?", n, job.ID); err != nil {
			t.Fatal(err)
		}
	}
	setCount("private-database-detail")
	ev := Observation{Topic: "market.liquidation", Source: "market:private-source", Timestamp: 100, Payload: []byte(`{"private":true}`)}
	if n := e.Observe(ctx, ev); n != 0 {
		t.Fatal(n)
	}
	select {
	case msg := <-stream:
		if !msg.Gap || msg.Event != "tasks.resync" || msg.Reason == "" || strings.Contains(msg.Reason, "private") || msg.TaskID != "" {
			t.Fatal(msg)
		}
	default:
		t.Error("missing subscription failure signal")
	}
	setCount(0)
	alias := ev
	alias.Topic = "market.tick"
	if e.Observe(ctx, alias) != 0 || e.Observe(ctx, ev) != 0 {
		t.Error("accepted failed delivery")
	}
	e.wg.Wait()
	if rows, err := e.ListRuns(ctx, job.ID, 3); err != nil || len(rows) != 0 || calls.Load() != 0 {
		t.Fatal("unexpected effect", len(rows), calls.Load(), err)
	}
	ev.Timestamp++
	ev.Payload = []byte(`{"fresh":true}`)
	if e.Observe(ctx, ev) != 1 {
		t.Fatal("missed fresh delivery")
	}
	e.wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestObservationGapEviction(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	cfg := Config{DataDir: t.TempDir(), DomainRunner: func(_ context.Context, _ Task, in RunInput) (RunOutput, error) {
		calls.Add(1)
		if in.EventPayloadJSON != `{"fresh":true}` {
			t.Error("replayed withheld delivery")
		}
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	j, err := e.CreateTask(ctx, Task{Name: "Gap", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.*"}, ExecMode: ExecStandalone})
	if err != nil || !e.HasActiveEventTasks(ctx) {
		t.Fatal(err)
	}
	if _, err = e.store.db.Exec("UPDATE tasks SET run_count='broken' WHERE id=?", j.ID); err != nil {
		t.Fatal(err)
	}
	ev := Observation{Topic: "market.liquidation", Source: "market:original", Timestamp: 100, Payload: []byte("{}")}
	for i := range 65 {
		failed := ev
		failed.Timestamp += int64(i)
		if e.Observe(ctx, failed) != 0 {
			t.Fatal(i)
		}
	}
	if _, err = e.store.db.Exec("UPDATE tasks SET run_count=0 WHERE id=?", j.ID); err != nil {
		t.Fatal(err)
	}
	ev.Topic = "market.tick"
	if e.Observe(ctx, ev) != 0 {
		t.Error("alias bypass after 64 unrelated failures")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ev.Timestamp++
	if e.Observe(ctx, ev) != 0 {
		t.Error("alias bypass after reopen")
	}
	e.wg.Wait()
	if calls.Load() != 0 {
		t.Fatal(calls.Load())
	}
	ev.Source = "market:other"
	ev.Payload = []byte(`{"fresh":true}`)
	if e.Observe(ctx, ev) != 1 {
		t.Fatal("lost independent same-time delivery")
	}
	e.wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestObservationMarkerLossSignal(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	job, err := e.CreateTask(ctx, Task{Name: "Lookup", GoalDomain: GoalMonitoring, Status: StatusActive, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.*"}, ExecMode: ExecStandalone})
	if err != nil || !e.HasActiveEventTasks(ctx) {
		t.Fatal(err)
	}
	stream, stop := e.Subscribe()
	defer stop()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := e.store.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE tasks SET run_count='private' WHERE id=?", job.ID)
	ev := Observation{Topic: "market.liquidation", Source: "market:private", Timestamp: 100, Payload: []byte("{}")}
	exec("INSERT INTO task_signal_dedupe VALUES('@observation',?,100,'withheld',?)", digest([]byte(ev.Source)), e.now().Unix())
	for _, tc := range []struct{ name, trigger string }{
		{"duplicate", ""},
		{"ignored", `BEFORE INSERT ON task_signal_dedupe BEGIN SELECT RAISE(IGNORE); END`},
		{"substituted", `AFTER INSERT ON task_signal_dedupe BEGIN UPDATE task_signal_dedupe SET node_id='wrong' WHERE rowid=NEW.rowid; END`},
		{"failed", `BEFORE INSERT ON task_signal_dedupe BEGIN SELECT RAISE(ABORT,'private'); END`},
	} {
		if tc.trigger != "" {
			exec("CREATE TRIGGER fault " + tc.trigger)
		}
		if e.Observe(ctx, ev) != 0 {
			t.Fatal(tc.name)
		}
		select {
		case msg := <-stream:
			if !msg.Gap || msg.Event != "tasks.resync" || strings.Contains(msg.Reason, "private") || strings.Contains(msg.Reason, "Replay protection is limited") != (tc.trigger != "") {
				t.Errorf("%s: %+v", tc.name, msg)
			}
		default:
			t.Fatal("missing gap", tc.name)
		}
		if tc.trigger != "" {
			exec("DROP TRIGGER fault")
		}
		ev.Timestamp++
	}
	var n int
	if err = e.store.db.QueryRow("SELECT COUNT(*) FROM task_signal_dedupe WHERE task_id='@observation'").Scan(&n); err != nil || n != 1 {
		t.Fatal("unexpected persisted markers", n, err)
	}
}

func TestObservationCanceledLookupRecovery(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	cfg := Config{DataDir: t.TempDir(), DomainRunner: func(_ context.Context, _ Task, in RunInput) (RunOutput, error) {
		calls.Add(1)
		if in.EventPayloadJSON != `{"fresh":true}` {
			t.Error("replayed canceled delivery")
		}
		return RunOutput{Status: "completed"}, nil
	}}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, err = e.CreateTask(ctx, Task{Name: "Canceled", GoalDomain: GoalMonitoring, Status: StatusActive, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "market.*"}})
	if err != nil || !e.HasActiveEventTasks(ctx) {
		t.Fatal(err)
	}
	stream, unsubscribe := e.Subscribe()
	defer unsubscribe()
	// Hold the only connection until the warm subscription lookup is waiting.
	db := e.store.db
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waiting := db.Stats().WaitCount
	input, cancel := context.WithCancel(ctx)
	defer cancel()
	ev := Observation{Topic: "market.liquidation", Source: "market:canceled", Timestamp: 100, Payload: []byte("{}")}
	done := make(chan int, 1)
	go func() { done <- e.Observe(input, ev) }()
	deadline := time.Now().Add(3 * time.Second)
	for db.Stats().WaitCount == waiting {
		if time.Now().After(deadline) {
			t.Fatal("lookup never waited")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	if n := <-done; n != 0 {
		t.Fatal(n)
	}
	select {
	case msg := <-stream:
		if !msg.Gap || msg.Event != "tasks.resync" || msg.Reason == "" || strings.Contains(msg.Reason, "limited") {
			t.Error(msg)
		}
	default:
		t.Error("missing operational resync")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ev.Topic = "market.tick"
	if e.Observe(ctx, ev) != 0 {
		t.Error("lost withheld marker on restart")
	}
	e.wg.Wait()
	if calls.Load() != 0 {
		t.Fatal(calls.Load())
	}
	ev.Timestamp++
	ev.Payload = []byte(`{"fresh":true}`)
	if e.Observe(ctx, ev) != 1 {
		t.Fatal("fresh observation lost")
	}
	e.wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

func TestWebhookRetainedReceiptReplay(t *testing.T) {
	for _, targeted := range []bool{true, false} {
		ctx := t.Context()
		var calls atomic.Int32
		cfg := Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) {
			calls.Add(1)
			return RunOutput{Status: "completed"}, nil
		}}
		e, err := NewEngine(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		job, err := e.CreateTask(ctx, Task{Name: "Original", Status: StatusActive, GoalDomain: GoalMonitoring, ExecMode: ExecStandalone, ScheduleKind: ScheduleEvent, ScheduleSpec: ScheduleSpec{EventFilter: "webhook.tradingview"}})
		if err != nil {
			t.Fatal(err)
		}
		target := ""
		if targeted {
			target = job.ID
		}
		const payload = `{"source":"tradingview","alertId":"original"}`
		_, _, err = e.DispatchWebhook(ctx, target, payload)
		e.wg.Wait()
		if err != nil || calls.Load() != 1 {
			t.Fatal(err, calls.Load())
		}
		if _, err = e.store.db.Exec(`DELETE FROM task_signal_dedupe WHERE task_id<>'' AND signal_kind='event'; DELETE FROM task_logs WHERE stage='trigger'`); err != nil {
			t.Fatal(err)
		}
		if err = e.Close(); err != nil {
			t.Fatal(err)
		}
		e, err = NewEngine(cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer e.Close()
		_, n, err := e.DispatchWebhook(ctx, target, payload)
		e.wg.Wait()
		if err != ErrWebhookDuplicate || n != 0 || calls.Load() != 1 {
			t.Errorf("targeted=%t replay: %v %d %d", targeted, err, n, calls.Load())
		}
		_, _, err = e.DispatchWebhook(ctx, target, `{"source":"tradingview","alertId":"fresh"}`)
		e.wg.Wait()
		if err != nil || calls.Load() != 2 {
			t.Errorf("fresh targeted=%t: %v %d", targeted, err, calls.Load())
		}
	}
}
