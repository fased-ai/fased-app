package wenmining

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

func TestSelfKeeperAutonomousMultiRoundAndScheduledSessionsAndLiveRaceTelemetry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	custSvc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = custSvc.Close() })

	w, err := custSvc.CreateNativeWallet(ctx, "Auto Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	// Enable Auto with limits + Mining policy for autonomous session commits.
	pol := w.Policy
	pol.ApprovalMode = custody.ApprovalBoundedAuto
	pol.Operations = []string{custody.MiningOpCommit, custody.MiningOpReveal, custody.MiningOpClaim}
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.EffectiveDevnetProgramID()}
	pol.SOLCap = custody.AssetCap{MaxPerTxRaw: 1_000_000_000, MaxDailyRaw: 5_000_000_000}
	pol.Mining = &custody.MiningPolicy{
		Cluster:               "devnet",
		MaxSOLPerRoundLamport: 500_000_000,
		MaxDailySOLLamports:   2_000_000_000,
		AllowedStrategies:     []string{"wide", "center", "trend-up"},
		AutoClaim:             true,
	}
	if _, err := custSvc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	// A second session may overlap the first on a different wallet.
	second, err := custSvc.CreateNativeWallet(ctx, "Second miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = custSvc.UpdatePolicy(ctx, second.ID, pol, true, second.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	// Start at T = 100s into a 600s round (RemainingSec = 500s > 65s entry window).
	var curNow atomic.Int64
	baseEpoch := int64(1_750_000_200) // divisible by 600
	curNow.Store(baseEpoch + 100)

	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		Custody:     custSvc,
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. Verify RoundTelemetry separates LiveRaceSlot (#slot-1) from Entry RoundSlot (#slot).
	rt0 := eng.CurrentRound(ctx, "devnet")
	if rt0.LiveRaceSlot != rt0.RoundSlot-1 || rt0.LiveRaceEndSec != rt0.EndsAt || rt0.LiveRaceStartSec != rt0.EndsAt-600 {
		t.Fatalf("expected LiveRaceSlot=%d [%d..%d], got %+v", rt0.RoundSlot-1, rt0.EndsAt-600, rt0.EndsAt, rt0)
	}

	// 2. Create a 2-round session starting NOW (slots [rt0.RoundSlot, rt0.RoundSlot+1])
	//    AND a 1-round session scheduled for NEXT (slot [rt0.RoundSlot+1]).
	sess2r, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "center",
		Mode:        "auto",
		StartMode:   "now",
		RoundsCount: 2,
		PerRoundSOL: 0.20,
		DepositSOL:  0.40,
	})
	if err != nil {
		t.Fatalf("CreateSession(2r): %v", err)
	}
	if len(sess2r.SelectedSlots) != 2 || sess2r.SelectedSlots[0] != rt0.RoundSlot || sess2r.SelectedSlots[1] != rt0.RoundSlot+1 {
		t.Fatalf("expected deterministic SelectedSlots [%d, %d], got %+v", rt0.RoundSlot, rt0.RoundSlot+1, sess2r.SelectedSlots)
	}

	sess1rNext, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    second.ID,
		Cluster:     "devnet",
		StrategyID:  "wide",
		Mode:        "auto",
		StartMode:   "next",
		RoundsCount: 1,
		PerRoundSOL: 0.06,
		DepositSOL:  0.06,
	})
	if err != nil {
		t.Fatalf("CreateSession(1r next): %v", err)
	}
	if len(sess1rNext.SelectedSlots) != 1 || sess1rNext.SelectedSlots[0] != rt0.RoundSlot+1 {
		t.Fatalf("expected 1r next slot [%d], got %+v", rt0.RoundSlot+1, sess1rNext.SelectedSlots)
	}

	// 3. Sweep #1 (in round rt0.RoundSlot): enters sess2r round 1 ONLY (sess1rNext must wait!).
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("Sweep 1: %v", err)
	}
	// Sweep #1b (same slot): strictly idempotent — MUST NOT double-enter!
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("Sweep 1b: %v", err)
	}
	sessions, _ := eng.ListSessionsForWallet(ctx, w.ID)
	byID := map[string]SessionRecord{}
	sessionsOther, err := eng.ListSessionsForWallet(ctx, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append(sessions, sessionsOther...) {
		byID[s.ID] = s
	}
	if byID[sess2r.ID].RoundsPlayed != 1 || byID[sess2r.ID].Status != "active" || byID[sess2r.ID].LastRoundSlot != rt0.RoundSlot {
		t.Fatalf("expected sess2r RoundsPlayed=1 active after Sweep 1, got %+v", byID[sess2r.ID])
	}
	if byID[sess1rNext.ID].RoundsPlayed != 0 || byID[sess1rNext.ID].Status != "active" {
		t.Fatalf("expected sess1rNext untouched during round 0, got %+v", byID[sess1rNext.ID])
	}

	// 4. Advance clock by +600s into rt0.RoundSlot+1 -> Sweep #2 enters BOTH sess2r round 2 AND sess1rNext, auto-closing both!
	curNow.Add(600)
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("Sweep 2: %v", err)
	}
	sessions2, _ := eng.ListSessionsForWallet(ctx, w.ID)
	sessions2Other, err := eng.ListSessionsForWallet(ctx, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append(sessions2, sessions2Other...) {
		byID[s.ID] = s
	}
	if byID[sess2r.ID].RoundsPlayed != 2 || byID[sess2r.ID].Status != "closed" || byID[sess2r.ID].LastRoundSlot != rt0.RoundSlot+1 {
		t.Fatalf("expected sess2r completed & closed after Sweep 2, got %+v", byID[sess2r.ID])
	}
	if byID[sess1rNext.ID].RoundsPlayed != 1 || byID[sess1rNext.ID].Status != "closed" || byID[sess1rNext.ID].LastRoundSlot != rt0.RoundSlot+1 {
		t.Fatalf("expected sess1rNext completed & closed after Sweep 2, got %+v", byID[sess1rNext.ID])
	}
}

func TestSelfKeeperSixWalletRound(t *testing.T) {
	runWalletRound(t, false)
}

func TestPasswordlessMultiWalletRound(t *testing.T) {
	runWalletRound(t, true)
}

func runWalletRound(t *testing.T, passwordless bool) {
	var now atomic.Int64
	now.Store(1796066400 - 120)
	ctx, cs, e, first := setupWave2Harness(t, func() time.Time { return time.Unix(now.Load(), 0) })
	ids := []string{first.ID}
	names := []string{"two", "three", "four", "five", "six"}
	if passwordless {
		names = names[:1]
	}
	for _, name := range names {
		w, err := cs.CreateNativeWallet(ctx, name, custody.RoleMining, "https://api.devnet.solana.com")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cs.UpdatePolicy(ctx, w.ID, first.Policy, true, w.Policy.PolicyHash, "owner"); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, w.ID)
	}
	if e.CheckTaskWallet(ctx, "devnet", "missing-wallet") == nil {
		t.Fatal("default wallet substituted")
	}
	for _, id := range ids {
		in := SessionRecord{WalletID: id, Cluster: "devnet", StrategyID: "wide", Mode: "auto", RoundsCount: 1, PerRoundSOL: 0.06, DepositSOL: 0.06}
		if passwordless {
			w, err := cs.GetWallet(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			pol := w.Policy
			pol.Mining.AllowPasswordlessSessions = true
			updated, err := cs.UpdatePolicy(ctx, id, pol, true, w.Policy.PolicyHash, "owner")
			if err != nil {
				t.Fatal(err)
			}
			in.SessionPolicyHash = updated.Policy.PolicyHash
			in.SelectedSlots = []uint64{e.CurrentRound(ctx, "devnet").RoundSlot}
			in.Curve = CurveFromBuckets(BuiltInPresetWeights["wide"])
		}
		if _, err := e.CreateSession(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	for _, remaining := range []int64{120, 119, 58, 50} {
		now.Store(1796066400 - remaining)
		if _, err := e.TriggerSelfKeeperSweep(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range ids {
		var legs, revealed, sigs int
		if err := e.db.QueryRow("SELECT count(*),sum(revealed),count(distinct tx_signature) FROM mining_entries WHERE kind='commit' AND wallet_id=?", id).Scan(&legs, &revealed, &sigs); err != nil || legs != 5 || sigs != 1 || revealed != 5 {
			t.Errorf("%s: legs %d revealed %d batches %d %v", id, legs, revealed, sigs, err)
		}
	}
}

// A later policy rejection must leave the first session intact. On recovery
// only the rejected wallet can enter the same round.
func TestPasswordlessPartialBatchRecovery(t *testing.T) {
	now := time.Unix(1796066400-120, 0)
	ctx, cs, e, a := setupWave2Harness(t, func() time.Time { return now })
	b, err := cs.CreateNativeWallet(ctx, "second", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	slot := e.CurrentRound(ctx, "devnet").RoundSlot
	requests := make([]SessionRecord, 0, 2)
	for _, id := range []string{a.ID, b.ID} {
		w, err := cs.GetWallet(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		policy := a.Policy
		mining := *policy.Mining
		mining.AllowPasswordlessSessions = true
		policy.Mining = &mining
		saved, err := cs.UpdatePolicy(ctx, id, policy, true, w.Policy.PolicyHash, "owner")
		if err != nil {
			t.Fatal(err)
		}
		requests = append(requests, SessionRecord{WalletID: id, Cluster: "devnet", StrategyID: "wide", Mode: "auto", RoundsCount: 1, PerRoundSOL: 0.06, DepositSOL: 0.06, SessionPolicyHash: saved.Policy.PolicyHash, SelectedSlots: []uint64{slot}, Curve: CurveFromBuckets(BuiltInPresetWeights["wide"])})
	}
	first, err := e.CreateSession(ctx, requests[0])
	if err != nil {
		t.Fatal(err)
	}
	bad := requests[1]
	bad.SessionPolicyHash = "stale"
	if _, err = e.CreateSession(ctx, bad); err == nil {
		t.Fatal("stale second member admitted")
	}
	if rows, err := e.ListSessionsForCluster(ctx, "devnet", ""); err != nil || len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatalf("lost first session: %d %v", len(rows), err)
	}
	if _, err = e.CreateSession(ctx, requests[0]); err == nil {
		t.Fatal("duplicate first member admitted")
	}
	if _, err = e.CreateSession(ctx, requests[1]); err != nil {
		t.Fatal(err)
	}
	// Both schedules are now valid. Only wallet two loses its RPC before
	// signing. Verify that a later sweep cannot spend wallet one's budget again.
	outage := &miningReviewOutage{Backend: cs, operation: custody.MiningOpCommit, blocked: b.ID}
	e.custody = outage
	if _, err = e.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatal(err)
	}
	for i, r := range requests {
		sessions, err := e.ListSessionsForWallet(ctx, r.WalletID)
		if err != nil || len(sessions) != 1 {
			t.Fatalf("wallet %d sessions: %d, %v", i, len(sessions), err)
		}
		got := sessions[0]
		if i == 0 && (got.Status != "closed" || got.RoundsPlayed != 1 || got.TotalCommitted != 0.06) {
			t.Fatal("successful wallet lost its completed schedule")
		}
		if i == 1 && (got.Status != "active" || got.RoundsPlayed != 0 || got.TotalCommitted != 0 || got.LastTxSignature != "") {
			t.Fatal("interrupted wallet consumed allocation before signing")
		}
	}
	if outage.failures.Load() != 1 || outage.reviews.Load() != 2 {
		t.Fatal("did not isolate the second commit")
	}
	outage.blocked = ""
	for range 2 {
		now = now.Add(10 * time.Second)
		if _, err = e.TriggerSelfKeeperSweep(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if outage.reviews.Load() != 3 {
		t.Fatal("successful wallet review repeated")
	}
	for _, r := range requests {
		var entries, txs int
		if err = e.db.QueryRow("SELECT count(*),count(distinct tx_signature) FROM mining_entries WHERE kind='commit' AND round_slot=? AND wallet_id=?", slot, r.WalletID).Scan(&entries, &txs); err != nil || entries != 5 || txs != 1 {
			t.Errorf("commits after recovery: %d legs, %d txs, %v", entries, txs, err)
		}
	}
}

func TestWalletRoundActivityAfterScheduleClose(t *testing.T) {
	ctx, _, e, w := setupWave1MiningTestHarness(t, nil)
	// Closed schedules have no work left to enter, even when reveals are pending.
	add := func(wid, cluster string, slot uint64, row uint8, kind, status string) {
		e.recordEntry(ctx, wid, cluster, slot, 0, 0, row, 64+uint64(row), false, false, kind, &row, "wide", .012, 0, 0, "", "tx", status)
	}
	for i := uint8(0); i < 5; i++ {
		add(w.ID, "devnet", 2438, i, "commit", "confirmed")
		add("second", "devnet", 2438, i, "commit", "confirmed")
		add(w.ID, "devnet", 2437, i, "commit", "confirmed")
		add(w.ID, "devnet", 2437, i, "reveal", "confirmed")
	}
	add(w.ID, "devnet", 2438, 0, "reveal", "confirmed")
	add(w.ID, "devnet", 2438, 1, "reveal", "broadcast")
	add("second", "devnet", 2438, 1, "reveal", "failed")
	add(w.ID, "mainnet-beta", 2438, 2, "reveal", "confirmed")
	add(w.ID, "devnet", 2436, 0, "commit", "confirmed")
	add(w.ID, "devnet", 2439, 0, "commit", "confirmed")
	got, err := e.WalletRoundActivity(ctx, "devnet", "", 2438)
	if err != nil || len(got) != 3 {
		t.Fatalf("missing wallet rows %+v err=%v", got, err)
	}
	for _, a := range got {
		want := 0
		if a.WalletID == w.ID {
			want = 1
		}
		if a.RoundSlot == 2437 {
			want = 5
		}
		if a.Committed != 5 || a.Revealed != want || a.Pending != 0 {
			t.Fatalf("wrong position %+v", a)
		}
	}
	got, err = e.WalletRoundActivity(ctx, "devnet", "second", 2438)
	if err != nil || len(got) != 1 || got[0].WalletID != "second" || got[0].Revealed != 0 {
		t.Fatalf("wrong wallet %+v %v", got, err)
	}
}
