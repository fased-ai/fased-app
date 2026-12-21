package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func miningGroupFixture(t *testing.T, s *Store, grants [2]bool) tasks.MiningGroup {
	t.Helper()
	ctx := t.Context()
	plan := tasks.MiningGroup{RequestID: "fedcba9876543210fedcba9876543210", Name: "Both", StrategyID: "wide", Weights: []uint16{2000, 2000, 2000, 2000, 2000}, MaxRounds: 2, BudgetLamports: 240000000, Total: 120000000, Schedule: tasks.ScheduleInterval, Interval: 300}
	for i, name := range []string{"first", "second"} {
		// Use the same strategy allowance as the two opted-in Devnet miners.
		allowed := []string{"wide", "center", "trend-up", "trend-down", "tails"}
		if grants[i] {
			allowed = nil
		}
		cust, err := s.custodyBackend()
		if err != nil || cust == nil {
			t.Fatalf("custodyBackend: %v", err)
		}
		w, err := cust.CreateNativeWallet(ctx, name, custody.RoleMining, "https://api.devnet.solana.com")
		if err != nil {
			t.Fatal(err)
		}
		w, err = cust.UpdatePolicy(ctx, w.ID, custody.WalletPolicy{
			Role:              custody.RoleMining,
			ApprovalMode:      custody.ApprovalBoundedAuto,
			AutoApproveMaxUSD: 50.0,
			Operations:        custody.AllMiningOperations(),
			Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
			SOLCap: custody.AssetCap{
				Asset:       "solana:native",
				Symbol:      "SOL",
				Decimals:    9,
				MaxPerTxRaw: 500_000_000,
				MaxDailyRaw: 1_000_000_000,
			},
			Mining: &custody.MiningPolicy{
				Cluster:                   "devnet",
				ProgramID:                 onchain.WENMiningDevnetProgramID,
				LedgerID:                  onchain.WENMiningDevnetLedgerID,
				ExpectedELFSHA256:         onchain.WENMiningDevnetELFSHA256,
				MaxSOLPerRoundLamport:     500_000_000,
				MaxDailySOLLamports:       1_000_000_000,
				AllowedStrategies:         allowed,
				AutoClaim:                 true,
				AllowPasswordlessSessions: grants[i],
			},
		}, true, w.Policy.PolicyHash, "owner")
		if err != nil {
			t.Fatal(err)
		}

		plan.Members = append(plan.Members, tasks.MiningMember{WalletID: w.ID, PublicKey: w.PublicKey, PolicyHash: w.Policy.PolicyHash, Lamports: 60000000})
	}
	return plan
}

func TestMiningGroupTwoIsolatedSigners(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	plan := miningGroupFixture(t, s, [2]bool{})
	// Keep this fixture inside a commit window irrespective of wall-clock time.
	var clock atomic.Int64
	clock.Store(1800000545)
	cust, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	m, err := wenmining.NewEngine(wenmining.Config{DataDir: s.dir, Custody: cust, KEKSource: s.taskSecretSource(), FixtureMode: true, DefaultDevnetProfile: wenmining.DevnetProfileRelease, Now: func() time.Time { return time.Unix(clock.Load(), 0) }})
	if err == nil {
		wenMiningMu.Lock()
		wenMiningEngines[s] = m
		wenMiningMu.Unlock()
	}
	if err != nil {
		t.Fatal(err)
	}
	if granted, err := validateMiningGroup(ctx, m, plan); err != nil || granted {
		t.Fatal(err)
	}
	hash := plan.Members[1].PolicyHash
	plan.Members[1].PolicyHash = "replaced"
	if _, err := validateMiningGroup(ctx, m, plan); err == nil {
		t.Fatal("stale policy accepted")
	}
	plan.Members[1].PolicyHash = hash
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	members, err := eng.CreateMiningGroup(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	// A scheduler tick during reveal must not sign, report an error or
	// consume the allowance. The next window still admits both wallets.
	skipped, err := eng.RunTaskNow(ctx, members[0].ID, tasks.RunInput{TriggerSource: "scheduler"})
	if err != nil || skipped.Status != "skipped" || skipped.ActionTaken != "mining_window_closed" {
		t.Fatalf("closed window: %s %s %v", skipped.Status, skipped.ActionTaken, err)
	}
	if v, err := eng.Store().GetTask(ctx, members[0].ID); err != nil || v.MiningRounds != 0 || v.ErrorCount != 0 {
		t.Fatal("closed round consumed a limit or raised an alert", err)
	}
	clock.Add(155)
	for _, task := range members {
		run, err := eng.RunTaskNow(ctx, task.ID, tasks.RunInput{TriggerSource: "scheduler"})
		if err != nil || run.ActionTaken != "mining_auto_commit" {
			t.Fatalf("member failed: %s %s %v", run.ActionTaken, run.DecisionSummary, err)
		}
		again, err := eng.RunTaskNow(ctx, task.ID, tasks.RunInput{TriggerSource: "scheduler"})
		if err != nil || again.ActionTaken != "mining_slot_already_committed" {
			t.Fatalf("duplicate: %s %s %v", again.ActionTaken, again.DecisionSummary, err)
		}
	}
	for _, member := range members {
		v, err := eng.Store().GetTask(ctx, member.ID)
		runs := int64(2)
		if member.ID == members[0].ID {
			runs++
		}
		if err != nil || v.MiningRounds != 1 || int64(v.RunCount) != runs || v.Status != tasks.StatusActive {
			t.Fatal("duplicate consumed a round", err, v.MiningRounds, v.RunCount, v.Status)
		}
	}
	clock.Add(600)
	// First member signs the final allocation, then the app exits before it
	// records a run or syncs its progress. Second member completes normally.
	first := members[0]
	round := m.CurrentRound(ctx, "devnet")
	weights := [5]uint16(plan.Weights)
	req := wenmining.CommitRequest{ExpectedRound: round.RoundSlot, WalletID: plan.Members[0].WalletID, Cluster: "devnet", AmountSOL: .06, BucketWeights: &weights, Curve: wenmining.CurveFromBuckets(weights), StrategyID: "wide", Autonomous: true, TaskID: first.ID}
	limit := &wenmining.TaskLimit{ID: first.ID, Amount: 60000000, Rounds: 2}
	_, led, err := m.SubmitTaskCommit(ctx, req, first.Attachments.MiningPolicyHash, limit, func() error { return nil })
	if err != nil || led == nil || led.State != custody.LedgerConfirmed {
		t.Fatal("missing last receipt", err)
	}
	second := members[1]
	if run, err := eng.RunTaskNow(ctx, second.ID, tasks.RunInput{TriggerSource: "scheduler"}); err != nil || run.ActionTaken != "mining_auto_commit" {
		t.Fatal(run.DecisionSummary, err)
	}
	if v, err := eng.Store().GetTask(ctx, second.ID); err != nil || v.Status != tasks.StatusCompleted || v.MiningRounds != 2 || v.NextRunAt != 0 {
		t.Fatal("second member did not finish", v.Status, err)
	}
	clock.Add(600)
	req.ExpectedRound = m.CurrentRound(ctx, "devnet").RoundSlot
	if _, entry, err := m.SubmitTaskCommit(ctx, req, first.Attachments.MiningPolicyHash, limit, func() error { return nil }); err == nil || entry != nil {
		t.Fatal("extra commit authorized before task count recovered")
	}
	dir := s.dir
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := reopenFixtureStore(t, dir)
	again, err := restarted.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	restarted.recoverMiningGroups(ctx, again.Store())
	totals, err := again.Store().MiningGroupProgress(ctx, first.SwarmGroupID)
	if err != nil || totals[first.ID].Confirmed != 240000000 || totals[first.ID].Pending != 0 || totals[first.ID].Available != 0 || totals[first.ID].State != "completed" {
		t.Fatal("four receipts did not reconcile", totals, err)
	}
	for _, task := range members {
		v, err := again.Store().GetTask(ctx, task.ID)
		if err != nil || v.MiningRounds != 2 || v.Status != tasks.StatusCompleted || v.NextRunAt != 0 {
			t.Fatal("lost completion on restart", err, v.MiningRounds, v.Status)
		}
		if _, err := again.RunTaskNow(ctx, task.ID, tasks.RunInput{TriggerSource: "scheduler"}); err == nil {
			t.Fatal("replayed completed task")
		}
	}

}

func pairedPlan() tasks.MiningGroup {
	return tasks.MiningGroup{RequestID: "12345678123456781234567812345678", Name: "Pair", StrategyID: "wide", Weights: []uint16{2000, 2000, 2000, 2000, 2000}, MaxRounds: 2, BudgetLamports: 240000000, Total: 120000000, Schedule: tasks.ScheduleInterval, Interval: 60, Members: []tasks.MiningMember{
		{WalletID: "a", PublicKey: "pk-a", PolicyHash: "h-a", Lamports: 60000000},
		{WalletID: "b", PublicKey: "pk-b", PolicyHash: "h-b", Lamports: 60000000},
	}}
}

const groupOrigin = "http://127.0.0.1:7331"

func miningGroupHTTP(t *testing.T, grants [2]bool) (*HTTPHandler, string, tasks.MiningGroup) {
	t.Helper()
	s := fixtureStore(t)
	token := claimFixture(t, s)
	h, err := NewHTTPHandler(s, groupOrigin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return h, token, miningGroupFixture(t, s, grants)
}

func TestMiningGroupPasswordlessActivation(t *testing.T) {
	h, token, plan := miningGroupHTTP(t, [2]bool{true, true})
	post := func(path string, payload any, csrf string, want int) []byte {
		t.Helper()
		raw, _ := json.Marshal(payload)
		r := stage4Req(h, http.MethodPost, groupOrigin, "/api/v1/tasks/"+path, string(raw), token, groupOrigin, csrf)
		if r.Code != want {
			t.Fatalf("%s expected %d got %d: %.120s", path, want, r.Code, r.Body.String())
		}
		return r.Body.Bytes()
	}
	csrf := csrfToken(token)
	post("mining-group", plan, "", http.StatusForbidden)
	hash := plan.Members[1].PolicyHash
	plan.Members[1].PolicyHash = "old"
	post("mining-group", plan, csrf, http.StatusBadRequest)
	plan.Members[1].PolicyHash = hash
	plan.Schedule = tasks.ScheduleContinuous
	m, err := h.store.wenMiningEngine()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := m.SaveStrategy(t.Context(), wenmining.SavedStrategy{Name: "Adjusted Trend Up", Buckets: [5]uint16{1667, 1667, 1667, 3214, 1785}})
	if err != nil {
		t.Fatal(err)
	}
	plan.StrategyID, plan.Version, plan.Weights = saved.ID, saved.UpdatedAt, saved.Buckets[:]
	changed := plan
	changed.Version--
	post("mining-group", changed, csrf, http.StatusBadRequest)
	changed = plan
	changed.MaxRounds = 0
	post("mining-group", changed, csrf, http.StatusBadRequest)
	plan.Members[0].Lamports = 510000000
	plan.Total, plan.BudgetLamports = 570000000, 1140000000
	post("mining-group", plan, csrf, http.StatusBadRequest)
	plan.Members[0].Lamports = 60000000
	plan.Total, plan.BudgetLamports = 120000000, 240000000
	var reply struct {
		Tasks []tasks.Task `json:"tasks"`
	}
	if err := json.Unmarshal(post("mining-group", plan, csrf, http.StatusCreated), &reply); err != nil || len(reply.Tasks) != 2 {
		t.Fatal("group missing", err)
	}
	for _, m := range reply.Tasks {
		if m.Status != tasks.StatusActive || m.Constraints.MiningRoundLimit() != 2 {
			t.Fatal("missing bound")
		}
	}
	first := reply.Tasks[0].ID
	post(first+"/pause", map[string]string{"reason": "fixture"}, csrf, http.StatusOK)
	post(first+"/activate", struct{}{}, csrf, http.StatusOK)
	post(first+"/pause", map[string]string{"reason": "policy changed"}, csrf, http.StatusOK)
	cust, err := h.store.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cust.GetWallet(t.Context(), plan.Members[0].WalletID)
	if err != nil {
		t.Fatal(err)
	}
	w.Policy.Mining.AllowPasswordlessSessions = false
	if _, err := cust.UpdatePolicy(t.Context(), w.ID, w.Policy, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	post(first+"/activate", struct{}{}, csrf, http.StatusBadRequest)
	// The immutable plan cannot be replayed with a newly revoked grant,
	// even if a delayed scheduler run still holds the old active task.
	if _, err := validateMiningMember(t.Context(), m, reply.Tasks[0]); err == nil {
		t.Fatal("revoked policy still matched the task")
	}
	if granted, err := validateMiningMember(t.Context(), m, reply.Tasks[1]); err != nil || !granted {
		t.Fatal("unaffected wallet lost its permission", err)
	}
}

func TestMiningGroupOwnerApprovalBindsAmounts(t *testing.T) {
	h, token, plan := miningGroupHTTP(t, [2]bool{true, false})
	post := func(step string) []byte {
		raw, _ := json.Marshal(plan)
		r := stage4ReqWithStepUp(h, http.MethodPost, groupOrigin, "/api/v1/tasks/mining-group", string(raw), token, groupOrigin, csrfToken(token), step)
		if r.Code != http.StatusForbidden {
			t.Fatalf("expected owner challenge, got %d %s", r.Code, r.Body.String())
		}
		return r.Body.Bytes()
	}
	var ch struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(post(""), &ch); err != nil || len(ch.BindingDigest) != 64 {
		t.Fatalf("missing review digest: %v", err)
	}
	step, _, err := h.issueStepUpTokenBound(token, "task-activate", plan.RequestID, ch.BindingDigest, "")
	if err != nil {
		t.Fatal(err)
	}
	plan.Members[0].Lamports += 5
	plan.Members[1].Lamports -= 5
	post(step)
}

func TestMiningGroupScheduledRecovery(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	start := time.Unix(1800000000, 0)
	open := func(at time.Time, short bool, slot uint64) *tasks.Engine {
		var e *tasks.Engine
		var err error
		e, err = tasks.NewEngine(tasks.Config{DataDir: dir, Now: func() time.Time { return at }, DomainRunner: func(ctx context.Context, task tasks.Task, _ tasks.RunInput) (tasks.RunOutput, error) {
			ok, err := e.Store().ReserveMiningRun(ctx, task, slot)
			if err != nil {
				return tasks.RunOutput{}, err
			}
			if !ok {
				return tasks.RunOutput{Status: "skipped", ActionTaken: "duplicate"}, nil
			}
			if short && task.ExecutionBinding.WalletHandle == "@wallet:b" {
				return miningTaskCommitFailure(ctx, e.Store(), task.ID, "devnet", slot, nil, &wenmining.FundingShortfall{Required: 66000000, Short: 6000000})
			}
			confirmed := []uint64{slot}
			if task.MiningRounds == 1 {
				confirmed = []uint64{101, slot}
			}
			if _, _, err = e.Store().ReconcileMining(ctx, task, confirmed, 0, 0); err != nil {
				return tasks.RunOutput{}, err
			}
			return tasks.RunOutput{Status: "completed", ActionTaken: "sent"}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := open(start, true, 101)
	members, err := e.CreateMiningGroup(ctx, pairedPlan())
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	tick := func(offset int, short bool, slot uint64, first, second string) {
		t.Helper()
		eng := open(start.Add(time.Duration(offset)*time.Second), short, slot)
		defer eng.Close()
		events, stop := eng.Subscribe()
		defer stop()
		eng.Tick(ctx)
		want := map[string]string{members[0].ID: first, members[1].ID: second}
		timeout := time.After(3 * time.Second)
		for len(want) > 0 {
			select {
			case ev := <-events:
				if ev.Event != "task.run.completed" {
					continue
				}
				if ev.Run == nil || ev.Run.ActionTaken != want[ev.TaskID] || ev.Task == nil || ev.Task.ErrorCount != 0 || (ev.Task.Status == tasks.StatusCompleted) != (slot == 102) || ev.Run.ActionTaken == "mining_low_sol" && ev.Run.Status != "skipped" {
					t.Fatalf("unexpected result %+v, expected %v", ev.Run, want)
				}
				delete(want, ev.TaskID)
			case <-timeout:
				t.Fatalf("scheduled runs missing %v", want)
			}
		}
	}
	tick(61, true, 101, "sent", "mining_low_sol")
	tick(122, false, 101, "duplicate", "duplicate")
	tick(183, false, 102, "sent", "sent")
	after := open(start.Add(244*time.Second), false, 103)
	defer after.Close()
	after.Tick(ctx)
	if after.HasActiveTasks(ctx) {
		t.Fatal("budget was reset")
	}
	for i, member := range members {
		task, err := after.Store().GetTask(ctx, member.ID)
		if err != nil || task.RunCount != 3 || task.MiningRounds != uint64(2-i) || task.Status != tasks.StatusCompleted || task.NextRunAt != 0 {
			t.Fatalf("wrong scheduled completion: %d %d %s %v", task.RunCount, task.MiningRounds, task.Status, err)
		}
	}
}

func TestMiningGroupUncertainSubmissionKeepsSlot(t *testing.T) {
	ctx := t.Context()
	s, err := tasks.NewStore(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	task, err := s.CreateTask(ctx, tasks.Task{Name: "pending", GoalDomain: tasks.GoalMining})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ClaimMiningTaskSlot(ctx, task.ID, "devnet", 42); err != nil || !ok {
		t.Fatal(err)
	}
	out, err := miningTaskCommitFailure(ctx, s, task.ID, "devnet", 42, nil, wenmining.ErrTaskWindowClosed)
	if err != nil || out.Status != "skipped" || out.ActionTaken != "mining_window_closed" {
		t.Fatal("closed window must release only unsent slot", out, err)
	}
	if ok, err := s.ClaimMiningTaskSlot(ctx, task.ID, "devnet", 42); err != nil || !ok {
		t.Fatal("unsent slot not released", err)
	}
	_, _ = miningTaskCommitFailure(ctx, s, task.ID, "devnet", 42, &custody.LedgerEntry{State: custody.LedgerFailed, TxSignature: "submitted"}, context.DeadlineExceeded)
	if ok, err := s.ClaimMiningTaskSlot(ctx, task.ID, "devnet", 42); err != nil || ok {
		t.Fatalf("submitted transaction reopened: %v %v", ok, err)
	}
}

func TestMiningGroupFailedReceiptRecovery(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	dir := s.dir
	plan := miningGroupFixture(t, s, [2]bool{true, true})
	if _, err := s.wenMiningEngine(); err != nil {
		t.Fatal(err)
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	members, err := eng.CreateMiningGroup(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	// Model #2624: both transactions were broadcast. One failed after
	// submission, before the next scheduler tick. Only the peer was funded.
	db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(dir, "mining", "mining.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, member := range members {
		for _, slot := range []int{2623, 2624} {
			status := "confirmed"
			if i == 0 && slot == 2624 {
				status = "failed"
			}
			for j, amt := range []float64{.010002, .010002, .010002, .019284, .01071} {
				_, err = db.Exec(`INSERT INTO mining_entries(id,wallet_id,cluster,round_slot,kind,amount_sol,status,tx_signature,review_id,mining_task_id,created_at)
    VALUES(?,?,'devnet',?,'commit',?,?,?,?,?,1)`, fmt.Sprintf("%d:%d:%d", slot, i, j), plan.Members[i].WalletID, slot, amt, status, fmt.Sprintf("sig%d-%d", slot, i), fmt.Sprintf("review%d-%d", slot, i), member.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := reopenFixtureStore(t, dir)
	next, err := reopened.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	reopened.recoverMiningGroups(ctx, next.Store())
	for i, member := range members {
		v, err := next.Store().GetTask(ctx, member.ID)
		if err != nil || v.NextRunAt != 0 || (i == 0 && (v.Status != tasks.StatusPaused || v.MiningRounds != 1 || v.LastError == "")) || (i == 1 && (v.Status != tasks.StatusCompleted || v.MiningRounds != 2)) {
			t.Fatalf("member %d: status %s funded %d next %d error %v", i, v.Status, v.MiningRounds, v.NextRunAt, err)
		}
	}
}

func TestMiningGroupLowSOLExpiresAfterRestart(t *testing.T) { runMiningPair(t, true) }
func TestMiningGroupFourReceiptsAfterRestart(t *testing.T)  { runMiningPair(t, false) }

func runMiningPair(t *testing.T, short bool) {
	ctx := t.Context()
	s := fixtureStore(t)
	dir := s.dir
	plan := miningGroupFixture(t, s, [2]bool{true, true})
	plan.StrategyID = "trend-up"
	plan.Weights = []uint16{1667, 1667, 1667, 3214, 1785}
	var clock atomic.Int64
	clock.Store(1800000100)
	var low atomic.Bool
	open := func(s *Store) *tasks.Engine {
		cust, err := s.custodyBackend()
		if err != nil {
			t.Fatal(err)
		}
		m, err := wenmining.NewEngine(wenmining.Config{DataDir: dir, Custody: cust, KEKSource: s.taskSecretSource(), FixtureMode: true, DefaultDevnetProfile: wenmining.DevnetProfileRelease, Now: func() time.Time { return time.Unix(clock.Load(), 0) }, FixtureFunding: func(id string) wenmining.FundingQuote {
			if low.Load() && id == plan.Members[0].WalletID {
				return wenmining.FundingQuote{Balance: 1}
			}
			return wenmining.FundingQuote{Balance: 1_000_000_000}
		}})
		if err != nil {
			t.Fatal(err)
		}
		wenMiningMu.Lock()
		wenMiningEngines[s] = m
		wenMiningMu.Unlock()
		eng, err := s.tasksEngine()
		if err != nil {
			t.Fatal(err)
		}
		s.recoverMiningGroups(ctx, eng.Store())
		return eng
	}
	eng := open(s)
	members, err := eng.CreateMiningGroup(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	run := func(i int, want string) {
		t.Helper()
		r, err := eng.RunTaskNow(ctx, members[i].ID, tasks.RunInput{TriggerSource: "scheduler"})
		if err != nil || r.ActionTaken != want {
			t.Fatalf("wallet %d got %s %s, expected %s, %v", i, r.ActionTaken, r.DecisionSummary, want, err)
		}
	}
	run(0, "mining_auto_commit")
	run(1, "mining_auto_commit")
	clock.Add(600)
	var missed uint64
	low.Store(short)
	if short {
		missed = 1
		run(0, "mining_low_sol")
	} else {
		run(0, "mining_auto_commit")
	}
	run(1, "mining_auto_commit")
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	clock.Add(600)
	low.Store(false)
	s = reopenFixtureStore(t, dir)
	eng = open(s)
	progress, err := eng.Store().MiningGroupProgress(ctx, members[0].SwarmGroupID)
	if err != nil {
		t.Fatal(err)
	}
	p := progress[members[0].ID]
	if p.Confirmed != (4-missed)*60000000 || p.Pending != 0 || p.Skipped != missed || p.Expired != missed*60000000 || p.Available != 0 || p.State != "completed" || progress[members[1].ID].Skipped != 0 {
		t.Fatalf("unexpected totals: %+v", p)
	}
	for i, task := range members {
		if r, err := eng.RunTaskNow(ctx, task.ID, tasks.RunInput{TriggerSource: "scheduler"}); err == nil && r.ActionTaken == "mining_auto_commit" {
			t.Fatalf("wallet %d spent expired principal in round three", i)
		}
		mining, err := s.wenMiningEngine()
		if err != nil {
			t.Fatal(err)
		}
		rows, err := mining.ListEntriesForCluster(ctx, "devnet", plan.Members[i].WalletID, 100)
		if err != nil || len(rows) == 0 {
			t.Fatalf("wallet %d history: %v", i, err)
		}
		for _, row := range rows {
			if row.Kind == "commit" && row.MiningTaskID != task.ID {
				t.Fatalf("wallet %d lost task attribution", i)
			}
		}
		current, err := eng.Store().GetTask(ctx, task.ID)
		want := uint64(2)
		if i == 0 {
			want -= missed
		}
		if err != nil || current.MiningRounds != want || current.Status != tasks.StatusCompleted || current.NextRunAt != 0 {
			t.Fatalf("wallet %d: %v %d %s", i, err, current.MiningRounds, current.Status)
		}
	}

	db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(dir, "mining", "mining.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var legs, positions, receipts, attributed uint64
	err = db.QueryRow(`SELECT count(*), count(DISTINCT printf('%d:%d:%d:%d',round_slot,shard_id,page,entry_row)),
	count(DISTINCT NULLIF(review_id,'')), count(DISTINCT wallet_id||':'||round_slot)
	FROM mining_entries WHERE kind='commit' AND status='confirmed' AND tx_signature<>'' AND
	((wallet_id=? AND mining_task_id=?) OR (wallet_id=? AND mining_task_id=?))`,
		plan.Members[0].WalletID, members[0].ID, plan.Members[1].WalletID, members[1].ID).Scan(&legs, &positions, &receipts, &attributed)
	if err != nil || legs != 5*(4-missed) || positions != legs || receipts != 4-missed || attributed != receipts {
		t.Fatalf("receipt evidence: %d legs, %d unique positions, %d reviews, %d wallet-rounds, err=%v", legs, positions, receipts, attributed, err)
	}
}
