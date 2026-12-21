package tasks

import (
	"context"
	"errors"
	"testing"
)

func TestMiningShortfallDoesNotForgetOlderSlots(t *testing.T) {
	ctx := t.Context()
	s, err := NewStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task, err := s.CreateTask(ctx, Task{Name: "prior", GoalDomain: GoalMining})
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range []uint64{17, 18} {
		if ok, err := s.ClaimMiningTaskSlot(ctx, task.ID, "devnet", slot); !ok || err != nil {
			t.Fatal(slot, err)
		}
	}
	if err := s.ReleaseMiningTaskSlot(ctx, task.ID, "devnet", 18); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimMiningTaskSlot(ctx, task.ID, "devnet", 17); ok || err != nil {
		t.Fatalf("old round became eligible after releasing an unsent commitment: %v %v", ok, err)
	}
	if ok, err := s.ClaimMiningTaskSlot(ctx, task.ID, "devnet", 18); !ok || err != nil {
		t.Fatal("could not recover unsent round", err)
	}
}

func TestPausedAutoMiningDoesNotExecuteQueuedRun(t *testing.T) {
	called := false
	e, err := NewEngine(Config{DataDir: t.TempDir(), DomainRunner: func(context.Context, Task, RunInput) (RunOutput, error) { called = true; return RunOutput{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	task, err := e.CreateTask(t.Context(), Task{Name: "member", GoalDomain: GoalMining, Status: StatusPaused, ApprovalPolicy: ApprovalAuto})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.RunTaskNow(t.Context(), task.ID, RunInput{TriggerSource: "scheduler"})
	if err == nil || called {
		t.Fatalf("queued execution reached paused wallet: called=%v error=%v", called, err)
	}
}

func groupFixture() MiningGroup {
	return MiningGroup{RequestID: "0123456789abcdef0123456789abcdef", Name: "Trend up", StrategyID: "trend-up", Schedule: ScheduleContinuous,
		Weights: []uint16{1667, 1667, 1667, 3214, 1785}, MaxRounds: 2, BudgetLamports: 260000000, Total: 130000000, Members: []MiningMember{{"one", "pk1", "policy1", 60000000}, {"two", "pk2", "policy2", 70000000}}}
}

func TestMiningGroupAtomicRestart(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if e != nil {
			e.Close()
		}
	}()
	p := groupFixture()
	// Abort the second insert after the first wallet has been written.
	if _, err = e.store.db.Exec(`CREATE TRIGGER break_member BEFORE INSERT ON tasks WHEN NEW.execution_binding_json LIKE '%@wallet:two%' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CreateMiningGroup(ctx, p); err == nil {
		t.Fatal("expected rollback")
	}
	if all, err := e.store.ActiveMiningTasks(ctx); err != nil || len(all) != 0 {
		t.Fatal(all, err)
	}
	if _, err = e.store.db.Exec("DROP TRIGGER break_member"); err != nil {
		t.Fatal(err)
	}
	members, err := e.CreateMiningGroup(ctx, p)
	if err != nil || len(members) != 2 {
		t.Fatal(members, err)
	}
	if !e.HasActiveEventTasks(ctx) || members[0].NextRunAt == 0 {
		t.Fatal("scheduler did not see active members")
	}
	if ok, err := e.store.ReserveMiningRun(ctx, members[0], 22); err != nil || !ok {
		t.Fatal(err)
	}
	if _, err = e.Pause(ctx, members[1].ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if err = e.CheckMiningRun(ctx, members[1]); err == nil {
		t.Fatal("paused during review")
	}
	if ok, err := e.store.ReserveMiningRun(ctx, members[1], 22); err == nil || ok {
		t.Fatal("stale reservation")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = NewEngine(Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.CreateMiningGroup(ctx, p)
	if err != nil || len(got) != 2 || got[1].Status != StatusPaused || got[0].ID != members[0].ID || got[1].ID != members[1].ID {
		t.Fatal(got, err)
	}
	if ok, err := e.store.ReserveMiningRun(ctx, got[0], 22); ok || err != nil {
		t.Fatal("replayed funded member", err)
	}
	active, err := e.Activate(ctx, got[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := e.store.ReserveMiningRun(ctx, active, 22); !ok || err != nil {
		t.Fatal("missed member blocked", err)
	}
	if active.Constraints.MaxSpendLamports != 70000000 || active.Attachments.MiningPolicyHash != "policy2" || active.Attachments.MiningWeights[3] != 3214 {
		t.Fatal("plan drift")
	}
	active.Constraints.MaxSpendLamports++
	if _, err = e.store.UpdateTask(ctx, active); err == nil {
		t.Fatal("mutated approved amount")
	}
	p.Members[0].PolicyHash = "different"
	if _, err = e.CreateMiningGroup(ctx, p); err == nil {
		t.Fatal("reused reviewed key for changed request")
	}
	p.RequestID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err = e.CreateMiningGroup(ctx, p); err == nil {
		t.Fatal("overlapping automation")
	}
}
func TestMiningGroupIntervalMatchesSlotGrid(t *testing.T) {
	g := groupFixture()
	g.Schedule = ScheduleInterval
	for sec, want := range map[int64]int64{300: 300, 600: 600, 900: 1200, 1200: 1200, 86400: 86400} {
		g.Interval = sec
		members, err := g.Tasks()
		if err != nil || computeNextRunAt(members[0], 100, false) != 100+want {
			t.Fatalf("interval %d: %v", sec, err)
		}
	}
}

func TestMiningGroupRejectsInvalidPlans(t *testing.T) {
	for i, invalid := range []func(*MiningGroup){
		func(g *MiningGroup) { g.MaxRounds = 0 }, func(g *MiningGroup) { g.BudgetLamports = g.Total - 1 }, func(g *MiningGroup) { g.BudgetLamports = 1 << 53 }, func(g *MiningGroup) { g.Total-- }, func(g *MiningGroup) { g.Weights[2]++ }, func(g *MiningGroup) { g.Members[0].PolicyHash = "" },
		func(g *MiningGroup) { g.Members[1].WalletID = "one" }, func(g *MiningGroup) { g.Members[1].PublicKey = "pk1" },
		func(g *MiningGroup) { g.Schedule = ScheduleInterval; g.Interval = 1 }, func(g *MiningGroup) { g.RequestID = "bad" },
	} {
		p := groupFixture()
		invalid(&p)
		if _, err := p.Tasks(); err == nil {
			t.Fatalf("accepted invalid plan %d", i)
		}
	}
}

func TestMiningGroupCannotResumeOverReplacement(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	members, err := e.CreateMiningGroup(ctx, groupFixture())
	if err != nil {
		t.Fatal(err)
	}
	other := Task{Name: "Second task", GoalDomain: GoalMining, ExecutionBinding: members[0].ExecutionBinding, ApprovalPolicy: ApprovalAuto, Status: StatusActive}
	if _, err = e.CreateTask(ctx, other); err == nil {
		t.Fatal("accepted overlapping task")
	}
	if _, err = e.Pause(ctx, members[0].ID, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.CreateTask(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Activate(ctx, members[0].ID); err == nil {
		t.Fatal("resumed two tasks for one wallet")
	}
}

func TestMiningGroupSchedulerBeyondDashboardWindow(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	members, err := e.CreateMiningGroup(ctx, groupFixture())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.store.db.ExecContext(ctx, "UPDATE tasks SET updated_at=1 WHERE swarm_group_id=?", members[0].SwarmGroupID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 201; i++ {
		if _, err = e.CreateTask(ctx, Task{Name: "Other", GoalDomain: GoalNews, Status: StatusActive}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := e.store.scheduledTasks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.ID] = true
	}
	if len(rows) != 202 || len(seen) != 202 || !seen[members[0].ID] || !seen[members[1].ID] {
		t.Fatalf("scheduler returned %d unique tasks, expected 200 ordinary tasks and both members", len(seen))
	}
}

func TestMiningGroupRequiresExplicitLimits(t *testing.T) {
	p := groupFixture()
	p.MaxRounds = 0
	p.BudgetLamports = 0
	// A stale client must not silently create a group with unlimited spending.
	if _, err := p.Tasks(); err == nil {
		t.Fatal("group accepted without explicit limits")
	}
}

func TestMiningGroupBudgetAndCompletionSurviveReopen(t *testing.T) {
	for _, tc := range []struct {
		name        string
		max, budget uint64
	}{{"rounds", 2, 500000000}, {"budget", 5, 389999999}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			g := groupFixture()
			g.MaxRounds = tc.max
			g.BudgetLamports = tc.budget
			open := func() *Engine {
				e, err := NewEngine(Config{DataDir: dir})
				if err != nil {
					t.Fatal(err)
				}
				return e
			}
			e := open()
			members, err := e.CreateMiningGroup(ctx, g)
			if err != nil {
				t.Fatal(err)
			}
			a, b := members[0], members[1]
			for _, task := range members {
				if task.Constraints.MiningRoundLimit() != 2 {
					t.Fatal("limit rounded up")
				}
			}
			if _, done, err := e.Store().ReconcileMining(ctx, a, []uint64{100}, 0, 0); done || err != nil {
				t.Fatal(done, err)
			}
			if _, _, err = e.Store().ReconcileMining(ctx, a, []uint64{}, 0, 0); err == nil {
				t.Fatal("lost history reopened allowance")
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e = open()
			a, err = e.Store().GetTask(ctx, a.ID)
			if err != nil || a.MiningRounds != 1 {
				t.Fatal("missing count", err)
			}
			if _, done, err := e.Store().ReconcileMining(ctx, a, []uint64{100, 101}, 0, 0); !done || err != nil {
				t.Fatal(err)
			}
			if _, err = e.Activate(ctx, a.ID); err == nil {
				t.Fatal("reactivated completed member")
			}
			if _, _, err = e.Store().ReconcileMining(ctx, a, []uint64{100, 101, 102}, 0, 0); err == nil {
				t.Fatal("over limit")
			}
			if err = e.Close(); err != nil {
				t.Fatal(err)
			}
			e = open()
			defer e.Close()
			replay, err := e.CreateMiningGroup(ctx, g)
			if err != nil || replay[0].NextRunAt != 0 || replay[0].Status != StatusCompleted || replay[1].Status != StatusActive || replay[1].MiningRounds != 0 {
				t.Fatalf("partial replay %v %v", replay, err)
			}
			g.BudgetLamports++
			if _, err = e.CreateMiningGroup(ctx, g); err == nil {
				t.Fatal("review changed budget")
			}
			if _, done, err := e.Store().ReconcileMining(ctx, b, []uint64{100, 101}, 0, 0); !done || err != nil {
				t.Fatal(err)
			}
			if e.HasActiveTasks(ctx) {
				t.Fatal("group continued after last wallet")
			}
		})
	}
}

func TestMiningGroupThreeWalletPendingAndCancellation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	open := func() *Engine {
		e, err := NewEngine(Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open()
	g := groupFixture()
	g.Members = append(g.Members, MiningMember{"three", "pk3", "policy3", 50000000})
	g.Total = 180000000
	g.BudgetLamports = 360000000
	members, err := e.CreateMiningGroupAt(ctx, g, 100)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.CreateMiningGroupAt(ctx, g, 101)
	if err != nil || again[0].ID != members[0].ID {
		t.Fatal("request replay shifted the window", err)
	}
	a, b, c := members[0], members[1], members[2]
	reserve := func(task Task, slot uint64, want bool) {
		t.Helper()
		if ok, err := e.Store().ReserveMiningRun(ctx, task, slot); err != nil || ok != want {
			t.Fatalf("reserve slot %d got %v, %v", slot, ok, err)
		}
	}
	progress := func() MiningProgress {
		t.Helper()
		p, err := e.Store().MiningGroupProgress(ctx, a.SwarmGroupID)
		if err != nil || len(p) != 3 {
			t.Fatal(err)
		}
		return p[a.ID]
	}
	reserve(a, 100, true)
	if err = e.Store().MarkMiningDispatch(ctx, a, 100); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.Store().ReconcileMining(ctx, a, nil, 100, 0); err != nil {
		t.Fatal(err)
	}
	reserve(b, 100, true)
	if _, _, err = e.Store().ReconcileMining(ctx, b, []uint64{100}, 0, 0); err != nil {
		t.Fatal(err)
	}
	reserve(c, 100, true)
	if _, err = e.StopTask(ctx, c.ID, "owner cancelled"); err != nil {
		t.Fatal(err)
	}
	if err = e.Store().MarkMiningDispatch(ctx, c, 100); err == nil {
		t.Fatal("cancelled preflight reached the signer")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e = open()
	defer e.Close()
	if err = e.Store().RecoverMiningPreflights(ctx); err != nil {
		t.Fatal(err)
	}
	p := progress()
	if p.Pending != 60000000 || p.Confirmed != 70000000 || p.Remaining != 230000000 || p.Available != 130000000 || p.State != "reconciling" || p.First != 100 || p.Last != 101 {
		t.Fatalf("bad restart: %+v", p)
	}
	reserve(a, 101, false)
	if _, err = e.StopTask(ctx, a.ID, "owner cancelled"); err != nil {
		t.Fatal(err)
	}
	other := Task{Name: "Replacement", GoalDomain: GoalMining, ExecutionBinding: a.ExecutionBinding, ApprovalPolicy: ApprovalAuto, Status: StatusActive}
	if _, err = e.CreateTask(ctx, other); err == nil {
		t.Fatal("replacement reused unresolved wallet")
	}
	if w, done, err := e.Store().ReconcileMining(ctx, a, nil, 0, 0); err != nil || !w.Awaiting || done {
		t.Fatal("missing submission evidence released reservation", w, err)
	}
	reserve(b, 101, true)
	if _, done, err := e.Store().ReconcileMining(ctx, b, []uint64{100, 101}, 0, 0); err != nil || !done {
		t.Fatal("healthy member blocked", err)
	}
	if p = progress(); p.State != "reconciling" || p.Pending != 60000000 || p.Confirmed != 140000000 || p.Available != 0 {
		t.Fatal("reported complete with pending funds", p)
	}
	if _, _, err = e.Store().ReconcileMining(ctx, a, []uint64{100}, 0, 0); err != nil {
		t.Fatal(err)
	}
	if p = progress(); p.State != "stopped" || p.Pending != 0 || p.Confirmed != 200000000 || p.Expired != 160000000 || p.Reason != "owner cancelled" {
		t.Fatalf("late receipt lost: %+v", p)
	}
	if _, err = e.Activate(ctx, a.ID); err == nil {
		t.Fatal("cancelled allocation resumed")
	}
	if _, err = e.CreateTask(ctx, other); err != nil {
		t.Fatal("reconciled wallet remains blocked", err)
	}
}

func TestMiningGroupAtomicCompetitionAndExpiredSlots(t *testing.T) {
	ctx := t.Context()
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	g := groupFixture()
	members, err := e.CreateMiningGroupAt(ctx, g, 50)
	if err != nil {
		t.Fatal(err)
	}
	a, b := members[0], members[1]
	results := make(chan bool, 8)
	for range 8 {
		go func() {
			ok, err := e.Store().ReserveMiningRun(ctx, a, 50)
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}
	wins := 0
	for range 8 {
		if <-results {
			wins++
		}
	}
	if wins != 1 {
		t.Fatal("duplicate reservation", wins)
	}
	if err = e.Store().FinishUnsentMining(ctx, a.ID, "devnet", 50, "Low SOL"); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.Store().ReserveMiningRun(ctx, a, 50); ok || err != nil {
		t.Fatal("reused skip", err)
	}
	if ok, err := e.Store().ReserveMiningRun(ctx, b, 52); ok || !errors.Is(err, ErrMiningExpired) {
		t.Fatal("late start after outage", err)
	}
	if _, _, err = e.Store().ReconcileMining(ctx, a, []uint64{52}, 0, 0); err == nil {
		t.Fatal("accepted out-of-window receipt")
	}
	if _, err = e.Store().db.Exec("UPDATE mining_group_members SET policy_hash='changed' WHERE task_id=?", b.ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.Store().ReserveMiningRun(ctx, a, 51); ok || !errors.Is(err, ErrMiningAccounting) {
		t.Fatal("changed group authorized a peer", err)
	}
}

func TestMiningGroupLegacyAndTerminalGuards(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{"legacy", "failed", "cancelled"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			e, err := NewEngine(Config{DataDir: dir})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if e != nil {
					e.Close()
				}
			}()
			members, err := e.CreateMiningGroupAt(ctx, groupFixture(), 100)
			if err != nil {
				t.Fatal(err)
			}
			a := members[0]
			switch kind {
			case "legacy":
				if _, err = e.Store().db.Exec("DROP TABLE mining_group_members; DROP TABLE mining_groups; PRAGMA user_version=1"); err != nil {
					t.Fatal(err)
				}
				if err = e.Close(); err != nil {
					t.Fatal(err)
				}
				e, err = NewEngine(Config{DataDir: dir})
				if err != nil {
					t.Fatal(err)
				}
				if v, err := e.Store().GetTask(ctx, a.ID); err != nil || v.Status != StatusPaused || v.NextRunAt != 0 || v.LastError == "" {
					t.Fatal("legacy task was lost or scheduled", err)
				}
			case "failed":
				if _, _, err = e.Store().ReconcileMining(ctx, a, nil, 0, 100); err != nil {
					t.Fatal(err)
				}
			case "cancelled":
				if _, err = e.StopTask(ctx, a.ID, "cancelled"); err != nil {
					t.Fatal(err)
				}
				if _, err = e.Pause(ctx, a.ID, "pause"); err == nil {
					t.Error("late pause overwrote cancellation")
				}
			}
			if _, err = e.Activate(ctx, a.ID); err == nil {
				t.Error("activation reopened an invalid authorization")
			}
		})
	}
}

func TestMiningGroupClosedWindowDoesNotSleepThroughNextRound(t *testing.T) {
	e, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	g := groupFixture()
	g.Schedule, g.Interval = ScheduleInterval, 3600
	members, err := e.CreateMiningGroupAt(t.Context(), g, 101)
	if err != nil {
		t.Fatal(err)
	}
	v, err := e.Store().RecordRun(t.Context(), TaskRun{TaskID: members[0].ID, Status: "skipped", ActionTaken: "mining_window_closed"}, 0)
	if err != nil || v.NextRunAt > v.UpdatedAt+60 {
		t.Fatalf("missed first eligible slot: delay %d, err %v", v.NextRunAt-v.UpdatedAt, err)
	}
	if err := e.Store().ExpireMiningWindow(t.Context(), v, 107); err == nil {
		t.Fatal("expired a live window")
	}
	if err := e.Store().ExpireMiningWindow(t.Context(), v, 108); err != nil {
		t.Fatal(err)
	}
	p, err := e.Store().MiningGroupProgress(t.Context(), v.SwarmGroupID)
	if err != nil || p[v.ID].Skipped != 2 || p[v.ID].Expired != 120000000 || p[v.ID].Available != 140000000 {
		t.Fatal("expiry charged or moved principal", err, p)
	}
}
