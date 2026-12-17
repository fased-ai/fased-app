package wenmining

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func setupWave2Harness(t *testing.T, customNow func() time.Time) (context.Context, *custody.Service, *Engine, custody.WalletPublic) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	cs, err := custody.NewService(custody.Config{
		DataDir:     filepath.Join(dir, "custody"),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	w, err := cs.CreateNativeWallet(ctx, "Wave2 Miner", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=test")
	if err != nil {
		t.Fatal(err)
	}
	pol := custody.WalletPolicy{
		Role:         custody.RoleMining,
		ApprovalMode: custody.ApprovalBoundedAuto,
		Operations:   custody.AllMiningOperations(),
		Programs: []string{
			custody.SolanaSystemProgram,
			custody.SolanaComputeBudget,
			custody.SolanaTokenProgram,
			custody.SolanaATAProgram,
			onchain.WENMiningDevnetProgramID,
		},
		SOLCap: custody.AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 500_000_000,
			MaxDailyRaw: 5_000_000_000,
		},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 500_000_000,
			MaxDailySOLLamports:   5_000_000_000,
			AutoClaim:             true,
		},
	}
	w, err = cs.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(Config{
		DataDir:     filepath.Join(dir, "mining"),
		Custody:     cs,
		FixtureMode: true,
		Now:         customNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return ctx, cs, eng, w
}

func TestSelfKeeperEnforcesSessionModeAndApprovalMode(t *testing.T) {
	t.Parallel()
	slotBase := time.Unix(1_796_066_400-120, 0) // RemainingSec = 120 (>65s open commit window)
	ctx, cs, eng, w := setupWave2Harness(t, func() time.Time { return slotBase })

	// 1. Create a manual session on a bounded_auto wallet -> SelfKeeper MUST NOT dispatch it.
	manualSess, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "center",
		Mode:        "manual",
		PerRoundSOL: 0.20,
		RoundsCount: 2,
		DepositSOL:  0.40,
	})
	if err != nil {
		t.Fatalf("CreateSession(manual): %v", err)
	}
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("TriggerSelfKeeperSweep(manual): %v", err)
	}
	list, err := eng.ListSessionsForWallet(ctx, w.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListSessionsForWallet: %v len=%d", err, len(list))
	}
	if list[0].ID != manualSess.ID || list[0].RoundsPlayed != 0 || !strings.Contains(list[0].LastDecision, "Manual session") {
		t.Fatalf("expected manual session skipped cleanly without committing, got %+v", list[0])
	}

	// 2. Downgrade wallet to ApprovalSemiAuto + create bounded_auto alias session ->
	// must skip cleanly with bounded_auto message and zero ErrRoleDenied spam.
	semiPol := w.Policy
	semiPol.ApprovalMode = custody.ApprovalSemiAuto
	if w, err = cs.UpdatePolicy(ctx, w.ID, semiPol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	autoSess, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "center",
		Mode:        "bounded_auto",
		PerRoundSOL: 0.20,
		RoundsCount: 2,
		DepositSOL:  0.40,
	})
	if err != nil {
		t.Fatalf("CreateSession(bounded_auto): %v", err)
	}
	if autoSess.Mode != "auto" || !IsAutoSessionMode("bounded_auto") {
		t.Fatalf("expected bounded_auto normalized to auto, got %q", autoSess.Mode)
	}
	sk, err := eng.TriggerSelfKeeperSweep(ctx)
	if err != nil {
		t.Fatalf("TriggerSelfKeeperSweep(semi_auto): %v", err)
	}
	if strings.Contains(sk.LastError, "role") || strings.Contains(sk.LastError, "denied") {
		t.Fatalf("expected ApprovalSemiAuto skipped cleanly without custody error spam, got LastError=%q", sk.LastError)
	}
	list, _ = eng.ListSessionsForWallet(ctx, w.ID)
	for _, s := range list {
		if s.ID == autoSess.ID && (s.RoundsPlayed != 0 || !strings.Contains(s.LastDecision, "bounded_auto")) {
			t.Fatalf("expected auto session held cleanly on ApprovalSemiAuto, got %+v", s)
		}
	}

	// 3. Promote back to ApprovalBoundedAuto -> auto session executes immediately.
	autoPol := w.Policy
	autoPol.ApprovalMode = custody.ApprovalBoundedAuto
	if _, err = cs.UpdatePolicy(ctx, w.ID, autoPol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("TriggerSelfKeeperSweep(bounded_auto): %v", err)
	}
	list, _ = eng.ListSessionsForWallet(ctx, w.ID)
	for _, s := range list {
		if s.ID == autoSess.ID && s.RoundsPlayed != 1 {
			t.Fatalf("expected auto session to commit 1 round on bounded_auto wallet, got %+v", s)
		}
		if s.ID == manualSess.ID && s.RoundsPlayed != 0 {
			t.Fatalf("expected manual session still untouched, got %+v", s)
		}
	}
}

func TestCreateSessionWakesKeeperWarnsWhenOffAndRequiresWalletLive(t *testing.T) {
	t.Parallel()
	ctx, _, eng, w := setupWave2Harness(t, nil)

	// Drain any pre-existing signal, then toggle Self-Keeper OFF.
	select {
	case <-eng.keeperWakeCh:
	default:
	}
	if _, err := eng.SetSelfKeeperEnabled(ctx, false); err != nil {
		t.Fatalf("SetSelfKeeperEnabled(false): %v", err)
	}
	sess, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "wide",
		Mode:        "auto",
		PerRoundSOL: 0.02,
		RoundsCount: 1,
		DepositSOL:  0.02,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if !strings.Contains(sess.SkipRiskWarning, "Self-Keeper") {
		t.Fatalf("expected SkipRiskWarning when Self-Keeper is off, got %q", sess.SkipRiskWarning)
	}
	select {
	case <-eng.keeperWakeCh:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expected CreateSession(auto) to signal keeperWakeCh")
	}

	// Non-fixture auto session with empty WalletID must be rejected.
	eng.fixture = false
	if _, err := eng.CreateSession(ctx, SessionRecord{Mode: "bounded_auto", PerRoundSOL: 0.02}); err == nil {
		t.Fatal("expected live CreateSession with empty walletId to fail")
	}
}

func TestSelfKeeperStopOnReversalStopsDirectionalSession(t *testing.T) {
	t.Parallel()
	curNow := int64(1_796_066_400 - 120)
	ctx, _, eng, w := setupWave2Harness(t, func() time.Time { return time.Unix(curNow, 0) })

	// Bullish directional curve (>50% in D/E = index 3,4), StopOnReversal=true, 3 rounds.
	sess, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:       w.ID,
		Cluster:        "devnet",
		StrategyID:     "custom",
		Mode:           "auto",
		PerRoundSOL:    0.10,
		RoundsCount:    3,
		DepositSOL:     0.30,
		StopOnReversal: true,
		Curve:          WeightsBpsToCurve([5]int{0, 0, 1000, 5000, 4000}),
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	if sess.ID == "" || !sess.StopOnReversal {
		t.Fatalf("expected directional StopOnReversal session created, got %+v", sess)
	}

	// Enter round 1.
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("Sweep 1: %v", err)
	}
	list, _ := eng.ListSessionsForWallet(ctx, w.ID)
	if len(list) != 1 || list[0].RoundsPlayed != 1 {
		t.Fatalf("expected RoundsPlayed=1 after sweep 1, got %+v", list)
	}
	enteredSlot := list[0].LastRoundSlot

	// Seed a settled bearish reversal outcome at enteredSlot (WinningRange = 0, MoveBps = -35).
	if _, err := eng.db.ExecContext(ctx, `
INSERT INTO mining_streak (round_slot, winning_range, code, move_bps, pool_sol, user_staked, user_won, sat_reward, settled_at, inner_bps, outer_bps)
VALUES (?, 0, 'A', -35, 1.0, 1, 0, 0, ?, 5, 20)
ON CONFLICT(round_slot) DO UPDATE SET winning_range = 0, code = 'A', move_bps = -35, settled_at = excluded.settled_at`,
		int64(enteredSlot), curNow+60,
	); err != nil {
		t.Fatal(err)
	}

	// Advance clock by 1 full round (+600s) and sweep again -> reversal guard stops session cleanly.
	curNow += 600
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("Sweep 2: %v", err)
	}
	list, _ = eng.ListSessionsForWallet(ctx, w.ID)
	if list[0].Status != "stopped" || !strings.Contains(list[0].LastDecision, "reversal guard") || list[0].RoundsPlayed != 1 {
		t.Fatalf("expected directional session stopped by reversal guard after round 1, got %+v", list[0])
	}
}

func TestPasswordlessWalletPolicyAndRevocation(t *testing.T) {
	now := time.Unix(1_796_066_400-120, 0)
	ctx, cs, eng, w := setupWave2Harness(t, func() time.Time { return now })
	slot := eng.CurrentRound(ctx, "devnet").RoundSlot
	if slot == 0 {
		t.Fatal("missing fixture slot")
	}
	base := SessionRecord{WalletID: w.ID, Cluster: "devnet", StrategyID: "wide", Mode: "bounded_auto", RoundsCount: 1, SelectedSlots: []uint64{slot}, PerRoundSOL: 0.06, DepositSOL: 0.06, SessionPolicyHash: w.Policy.PolicyHash}
	if _, err := eng.CreateSession(ctx, base); err == nil {
		t.Fatal("existing bounded auto wallet implicitly opted in")
	}
	pol := w.Policy
	m := *pol.Mining
	m.AllowPasswordlessSessions = true
	pol.Mining = &m
	if custody.IsPolicyTighterOrEqual(w.Policy, pol) {
		t.Fatal("grant must require owner confirmation")
	}
	updated, err := cs.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	base.SessionPolicyHash = updated.Policy.PolicyHash
	for name, mutate := range map[string]func(*SessionRecord){
		"stale":             func(r *SessionRecord) { r.SessionPolicyHash = w.Policy.PolicyHash },
		"wallet":            func(r *SessionRecord) { r.WalletID = "another" },
		"mainnet":           func(r *SessionRecord) { r.Cluster = "mainnet-beta" },
		"over limit":        func(r *SessionRecord) { r.PerRoundSOL = 0.51; r.DepositSOL = 0.51 },
		"no fee room":       func(r *SessionRecord) { r.PerRoundSOL = 0.5; r.DepositSOL = 0.5 },
		"missing slots":     func(r *SessionRecord) { r.SelectedSlots = nil },
		"duplicate":         func(r *SessionRecord) { r.SelectedSlots = []uint64{slot, slot}; r.RoundsCount = 2 },
		"strategy mismatch": func(r *SessionRecord) { r.Curve = CurveFromBuckets(BuiltInPresetWeights["center"]) },
		"dynamic":           func(r *SessionRecord) { r.Pipeline = &PipelineSpec{} },
	} {
		invalid := base
		mutate(&invalid)
		if _, err := eng.CreateSession(ctx, invalid); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	now = now.Add(55 * time.Second)
	if _, err := eng.CreateSession(ctx, base); err == nil {
		t.Fatal("accepted current round at the keeper cutoff")
	}
	now = now.Add(-55 * time.Second)
	rec, err := eng.CreateSession(ctx, base)
	if err != nil || rec.SessionPolicyHash != updated.Policy.PolicyHash {
		t.Fatalf("create policy session: %v", err)
	}
	if _, err := eng.CreateSession(ctx, base); err == nil {
		t.Fatal("accepted duplicate")
	}
	if _, err := cs.UpdatePolicy(ctx, w.ID, w.Policy, true, updated.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatal(err)
	}
	sessions, err := eng.ListSessionsForWallet(ctx, w.ID)
	if err != nil || len(sessions) != 1 || sessions[0].Status != "stopped" || sessions[0].RoundsPlayed != 0 {
		t.Fatalf("revoked session dispatched: %+v %v", sessions, err)
	}
}
