package wenmining

import (
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

func makePipelineTestBars(count int, startClose, stepPerBar, spread float64) []CandleBar {
	bars := make([]CandleBar, count)
	price := startClose
	baseTime := int64(1_750_000_000)
	for i := 0; i < count; i++ {
		open := price
		closeP := price + stepPerBar
		high := math.Max(open, closeP) + spread
		low := math.Min(open, closeP) - spread
		bars[i] = CandleBar{
			Time:   baseTime + int64(i)*600,
			Open:   open,
			High:   high,
			Low:    low,
			Close:  closeP,
			Volume: 100,
		}
		price = closeP
	}
	return bars
}

func TestPipelineEvaluateAndSessionWindows(t *testing.T) {
	t.Parallel()

	// 1. Session window checks (UTC hours: Asia 0..7, London 7..15, NY 13..21).
	tAsia := time.Date(2026, 6, 1, 3, 30, 0, 0, time.UTC).Unix()
	tNY := time.Date(2026, 6, 1, 17, 0, 0, 0, time.UTC).Unix()
	if !IsInSessionWindow(tAsia, "asia") || IsInSessionWindow(tAsia, "ny") {
		t.Fatalf("unexpected asia/ny session window check for 03:30 UTC")
	}
	if !IsInSessionWindow(tNY, "ny") || IsInSessionWindow(tNY, "asia") {
		t.Fatalf("unexpected ny/asia session window check for 17:00 UTC")
	}

	// 2. Bullish uptrend with custom branch weights fires bullish branch under AND consensus.
	bullBars := makePipelineTestBars(60, 100_000, 90, 25)
	spec := PipelineSpec{
		Schema: PipelineSchemaV1,
		ID:     "center-core-test",
		Name:   "Center Core Test",
		Schedule: PipelineSchedule{
			DurationHours: 4,
			EveryN:        1,
			SessionWindow: "all",
		},
		Indicators: PipelineIndicators{
			EmaCross:   true,
			Rsi14:      true,
			BbSqueeze:  false,
			Supertrend: true,
			Atr10m:     true,
		},
		Thresholds: PipelineThresholds{
			Combinator: "and",
			RsiHigh:    60,
			RsiLow:     40,
			AtrHighBps: 50,
		},
		Rules: PipelineRules{
			Squeeze: "center",
			HighVol: "wide",
			Bullish: "custom",
			Bearish: "trendDown",
			Neutral: "center",
		},
		CustomWeights: map[string][]int{
			"bullish": {0, 1000, 4500, 3500, 1000},
		},
		Sizing: PipelineSizing{PerRoundSol: 0.2},
	}
	res := EvaluatePipelineLive(spec, bullBars, 5, 20)
	if !res.Readings.Ready {
		t.Fatalf("expected indicator readings ready")
	}
	if res.ActiveBranch != "bullish" || res.PresetKey != "custom" {
		t.Fatalf("expected bullish/custom, got %s/%s (readings=%+v)", res.ActiveBranch, res.PresetKey, res.Readings)
	}
	wantBull := [5]int{0, 1000, 4500, 3500, 1000}
	if res.RecommendedWeights != wantBull {
		t.Fatalf("expected custom bull weights %v, got %v", wantBull, res.RecommendedWeights)
	}

	// 3. High volatility bars trigger highVol branch ahead of directional votes.
	highVolBars := makePipelineTestBars(60, 100_000, 350, 200)
	spec.Thresholds.AtrHighBps = 20
	hvRes := EvaluatePipelineLive(spec, highVolBars, 5, 20)
	if hvRes.ActiveBranch != "highVol" || hvRes.PresetKey != "wide" {
		t.Fatalf("expected highVol/wide, got %s/%s (atr=%.1f)", hvRes.ActiveBranch, hvRes.PresetKey, hvRes.Readings.Atr10mBps)
	}
}

func TestSelfKeeperDynamicPipelineDispatchWindowAndDrawdownGuard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	custSvc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = custSvc.Close() })

	w, err := custSvc.CreateNativeWallet(ctx, "Pipeline Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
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

	// Start inside UTC 03:01 (Asia session, RemainingSec = 500s > 65s).
	var curNow atomic.Int64
	asiaStart := time.Date(2026, 6, 1, 3, 0, 0, 0, time.UTC).Unix()
	curNow.Store(asiaStart + 100)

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

	// Seed 60 bullish 10m bars into SQLite so dynamic pipeline picks the bullish branch.
	if err := eng.UpsertPersistedBars(ctx, "10m", makePipelineTestBars(60, 100_000, 90, 25), "test"); err != nil {
		t.Fatal(err)
	}

	maxDD := 0.003 // > 1-round near-miss loss (~0.002 SOL) so Round 2 plays, <= 2-round cumulative realized drawdown so Round 3 stops!
	asiaPipe := &PipelineSpec{
		Schema: PipelineSchemaV1,
		ID:     "asia-dyn",
		Name:   "Asia Dynamic",
		Schedule: PipelineSchedule{
			DurationHours: 2,
			EveryN:        1,
			SessionWindow: "asia",
		},
		Indicators: PipelineIndicators{EmaCross: true, Rsi14: true, Supertrend: true},
		Thresholds: PipelineThresholds{Combinator: "or", RsiHigh: 58, RsiLow: 42, AtrHighBps: 50},
		Rules: PipelineRules{
			Squeeze: "center",
			HighVol: "wide",
			Bullish: "trendUp",
			Bearish: "trendDown",
			Neutral: "center",
		},
		Sizing: PipelineSizing{
			PerRoundSol:    0.05,
			MaxDrawdownSol: &maxDD,
		},
	}

	// Also create an NY-only pipeline session that MUST stay paused during 03:00 UTC Asia hours!
	nyPipe := *asiaPipe
	nyPipe.ID = "ny-dyn"
	nyPipe.Schedule.SessionWindow = "ny"

	sAsia, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "wide",
		Mode:        "auto",
		RoundsCount: 3,
		PerRoundSOL: 0.02,
		DepositSOL:  0.06,
		Pipeline:    asiaPipe,
	})
	if err != nil {
		t.Fatalf("CreateSession(asia): %v", err)
	}
	sNY, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "wide",
		Mode:        "auto",
		RoundsCount: 3,
		PerRoundSOL: 0.02,
		DepositSOL:  0.06,
		Pipeline:    &nyPipe,
	})
	if err != nil {
		t.Fatalf("CreateSession(ny): %v", err)
	}

	// Sweep #1 at 03:01 UTC: Asia enters round 1 dynamically; NY pauses outside NY window.
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("Sweep 1: %v", err)
	}
	list1, err := eng.ListSessionsForWallet(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]SessionRecord{}
	for _, s := range list1 {
		byID[s.ID] = s
	}
	if byID[sAsia.ID].RoundsPlayed != 1 || byID[sAsia.ID].LastPipelineBranch != "bullish" {
		t.Fatalf("expected Asia dynamic session to play 1 round with bullish branch, got %+v", byID[sAsia.ID])
	}
	wantBuckets := [5]uint16{500, 1000, 1500, 4500, 2500}
	if gotBuckets := BucketsFromCurve(byID[sAsia.ID].Curve); gotBuckets != wantBuckets {
		t.Fatalf("expected dynamically selected trendUp weights %v, got %v", wantBuckets, gotBuckets)
	}
	if byID[sNY.ID].RoundsPlayed != 0 {
		t.Fatalf("expected NY pipeline to stay paused at 03:01 UTC, got %+v", byID[sNY.ID])
	}

	// Sweep #2 at next round (+700s): Round 1 realized drawdown (~0.002 SOL < 0.003) MUST NOT
	// falsely trip maxDrawdownSol (unlike gross committed 0.02), and MUST populate TotalClaimedSOL.
	curNow.Store(asiaStart + 700)
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("Sweep 2: %v", err)
	}
	list2, err := eng.ListSessionsForWallet(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list2 {
		byID[s.ID] = s
	}
	if byID[sAsia.ID].Status != "active" || byID[sAsia.ID].RoundsPlayed != 2 || byID[sAsia.ID].TotalClaimedSOL <= 0 {
		t.Fatalf("expected Asia session to stay active through round 2 with populated TotalClaimedSOL, got %+v", byID[sAsia.ID])
	}

	// Sweep #3 at +1400s: cumulative realized drawdown across settled rounds 1+2 exceeds 0.003 SOL -> stops before round 3!
	curNow.Store(asiaStart + 1400)
	if _, err := eng.TriggerSelfKeeperSweep(ctx); err != nil {
		t.Fatalf("Sweep 3: %v", err)
	}
	list3, err := eng.ListSessionsForWallet(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list3 {
		byID[s.ID] = s
	}
	if byID[sAsia.ID].Status != "stopped" || byID[sAsia.ID].RoundsPlayed != 2 {
		t.Fatalf("expected maxDrawdownSol circuit breaker to stop Asia session before round 3, got %+v", byID[sAsia.ID])
	}
}

func TestBacktestPipelineForfeitureMatchesOnChainConstants(t *testing.T) {
	t.Parallel()
	// Flat 100% tails preset: when all bars close in bucket C (0 bps move), every round is dist>=2 (far miss),
	// so on-chain forfeiture = 10% -> retained MUST be exact 90.00% (not legacy 85.00%).
	bars := make([]CandleBar, 40)
	baseTs := int64(1_760_000_000)
	for i := range bars {
		bars[i] = CandleBar{
			Time:   baseTs + int64(i*600),
			Open:   100_000,
			High:   100_005,
			Low:    99_995,
			Close:  100_000,
			Volume: 10,
		}
	}
	pipe := SanitizePipeline(PipelineSpec{
		Schema:     PipelineSchemaV1,
		ID:         "forf-check",
		Name:       "Forfeiture Check",
		Schedule:   PipelineSchedule{DurationHours: 4, EveryN: 1, SessionWindow: "all"},
		Indicators: PipelineIndicators{EmaCross: false, Rsi14: false, Supertrend: false, BbSqueeze: false, Atr10m: false},
		Thresholds: PipelineThresholds{Combinator: "or"},
		Rules:      PipelineRules{Squeeze: "tails", HighVol: "tails", Bullish: "tails", Bearish: "tails", Neutral: "tails"},
		Sizing:     PipelineSizing{PerRoundSol: 0.1},
	})
	bt := BacktestPipeline(pipe, bars, 5, 20)
	if bt.RoundsPlayed == 0 {
		t.Fatal("expected non-zero RoundsPlayed")
	}
	// Tails preset is {4000,1000,0,1000,4000}; on 0 bps move (inner=5, outer=20, prox=0.5):
	// ret = 0*0.995 + 0.20*(0.90 + 0.05*0.5) + 0.80*0.90 = 0.9050.
	wantNet := float64(bt.RoundsPlayed) * 0.1 * (0.905 - 1.0)
	if bt.NetSOL < wantNet-0.0001 || bt.NetSOL > wantNet+0.0001 {
		t.Fatalf("expected on-chain forfeiture NetSOL=%.6f (0.905 payout), got %.6f", wantNet, bt.NetSOL)
	}
	if bt.HitRatePct != 0 {
		t.Fatalf("expected 0.0%% stake-weighted hit rate on 0%% bucket C tails preset, got %.1f%%", bt.HitRatePct)
	}
}

func TestPipelineEmaSMASeedAndStakeWeightedHitRate(t *testing.T) {
	t.Parallel()
	bars := make([]CandleBar, 10)
	for i := range bars {
		bars[i] = CandleBar{Time: int64(1_760_000_000 + i*600), Open: 100, High: 101, Low: 99, Close: float64(10 + i*10)}
	}
	// Period 5: SMA(10,20,30,40,50) = 30; k = 2/6 = 1/3.
	// Step 5 (60): 30 + (60-30)/3 = 40; Step 6 (70): 50; Step 7 (80): 60; Step 8 (90): 70; Step 9 (100): 80.
	gotEma := calcPipelineEmaLast(bars, 5)
	if math.Abs(gotEma-80.0) > 1e-6 {
		t.Fatalf("expected SMA-seeded EMA(5)=80.0, got %.6f", gotEma)
	}

	// Flat 50/50 center/B on bucket C rounds => stake-weighted HitRatePct MUST be 50.0% (not 100%).
	flatBars := make([]CandleBar, 30)
	for i := range flatBars {
		flatBars[i] = CandleBar{Time: int64(1_760_000_000 + i*600), Open: 100_000, High: 100_005, Low: 99_995, Close: 100_000, Volume: 1}
	}
	halfSpec := SanitizePipeline(PipelineSpec{
		Schema:   PipelineSchemaV1,
		ID:       "half-hit",
		Name:     "Half Hit",
		Schedule: PipelineSchedule{DurationHours: 4, EveryN: 1, SessionWindow: "all"},
		Rules:    PipelineRules{Squeeze: "custom", HighVol: "custom", Bullish: "custom", Bearish: "custom", Neutral: "custom"},
		CustomWeights: map[string][]int{
			"neutral": {0, 5000, 5000, 0, 0},
		},
		Sizing: PipelineSizing{PerRoundSol: 0.1},
	})
	bt := BacktestPipeline(halfSpec, flatBars, 5, 20)
	if bt.HitRatePct != 50.0 {
		t.Fatalf("expected 50.0%% stake-weighted HitRatePct, got %.1f%%", bt.HitRatePct)
	}
}
