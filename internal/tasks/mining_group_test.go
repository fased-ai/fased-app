package tasks

import (
	"context"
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
			if done, err := e.Store().SyncMiningRounds(ctx, a, 1); done || err != nil {
				t.Fatal(done, err)
			}
			if _, err = e.Store().SyncMiningRounds(ctx, a, 0); err == nil {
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
			if done, err := e.Store().SyncMiningRounds(ctx, a, 2); !done || err != nil {
				t.Fatal(err)
			}
			if _, err = e.Activate(ctx, a.ID); err == nil {
				t.Fatal("reactivated completed member")
			}
			if _, err = e.Store().SyncMiningRounds(ctx, a, 3); err == nil {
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
			if done, err := e.Store().SyncMiningRounds(ctx, b, 2); !done || err != nil {
				t.Fatal(err)
			}
			if e.HasActiveTasks(ctx) {
				t.Fatal("group continued after last wallet")
			}
		})
	}
}
