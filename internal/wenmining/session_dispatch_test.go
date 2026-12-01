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
		PerRoundSOL: 0.02,
		DepositSOL:  0.04,
	})
	if err != nil {
		t.Fatalf("CreateSession(2r): %v", err)
	}
	if len(sess2r.SelectedSlots) != 2 || sess2r.SelectedSlots[0] != rt0.RoundSlot || sess2r.SelectedSlots[1] != rt0.RoundSlot+1 {
		t.Fatalf("expected deterministic SelectedSlots [%d, %d], got %+v", rt0.RoundSlot, rt0.RoundSlot+1, sess2r.SelectedSlots)
	}

	sess1rNext, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "wide",
		Mode:        "auto",
		StartMode:   "next",
		RoundsCount: 1,
		PerRoundSOL: 0.03,
		DepositSOL:  0.03,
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
	for _, s := range sessions {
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
	for _, s := range sessions2 {
		byID[s.ID] = s
	}
	if byID[sess2r.ID].RoundsPlayed != 2 || byID[sess2r.ID].Status != "closed" || byID[sess2r.ID].LastRoundSlot != rt0.RoundSlot+1 {
		t.Fatalf("expected sess2r completed & closed after Sweep 2, got %+v", byID[sess2r.ID])
	}
	if byID[sess1rNext.ID].RoundsPlayed != 1 || byID[sess1rNext.ID].Status != "closed" || byID[sess1rNext.ID].LastRoundSlot != rt0.RoundSlot+1 {
		t.Fatalf("expected sess1rNext completed & closed after Sweep 2, got %+v", byID[sess1rNext.ID])
	}
}
