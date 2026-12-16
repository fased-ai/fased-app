package wenmining

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestPresetsCurveReversalAndEngineLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. All 6 presets sum to 10000 bps and expand cleanly to 80 normalized bars.
	presets := BuiltInPresets()
	if len(presets) != 6 {
		t.Fatalf("expected 6 presets, got %d", len(presets))
	}
	for _, p := range presets {
		if len(p.Curve) != CurveBarCount {
			t.Fatalf("preset %s curve len=%d want 80", p.ID, len(p.Curve))
		}
		var sum float64
		for _, v := range p.Curve {
			sum += v
		}
		if math.Abs(sum-1.0) > 1e-6 {
			t.Fatalf("preset %s curve sum=%f want 1.0", p.ID, sum)
		}
		var bps int
		for _, w := range p.Buckets {
			bps += int(w)
		}
		if bps != 10000 {
			t.Fatalf("preset %s buckets sum=%d want 10000", p.ID, bps)
		}
	}

	// 2. Hybrid AI trend-reversal abort check.
	round := RoundTelemetry{
		Buckets: []RoundBucket{
			{Index: 0, Code: "A", EVMultiple: 0.9},
			{Index: 1, Code: "B", EVMultiple: 1.05},
			{Index: 2, Code: "C", EVMultiple: 1.25},
			{Index: 3, Code: "D", EVMultiple: 1.1},
			{Index: 4, Code: "E", EVMultiple: 0.8},
		},
	}
	decPause := EvaluateTrendDecision("trend-up", true, -18, 12, round, 0.02)
	if decPause.Action != "pause" || !decPause.SignalTriggered {
		t.Fatalf("expected reversal pause on -18bps against trend-up, got %+v", decPause)
	}
	decGo := EvaluateTrendDecision("wide", true, 14, 10, round, 0.02)
	if decGo.Action != "commit" || decGo.SelectedPreset != "trend-up" {
		t.Fatalf("expected commit with trend-up on +14bps, got %+v", decGo)
	}

	// 3. Engine + Custody RoleMining Devnet execution vs Mainnet hard gate.
	custSvc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	mineW, err := custSvc.CreateNativeWallet(ctx, "Devnet Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	mineW, err = custSvc.UpdatePolicy(ctx, mineW.ID, custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalBoundedAuto,
		AutoApproveMaxUSD: 25.0,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap: custody.AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 70_000_000, // Room for fees above the 0.05 SOL allocation.
			MaxDailyRaw: 200_000_000,
		},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   200_000_000,
			AllowedStrategies:     []string{"wide", "center", "trend-up"},
			AutoClaim:             true,
		},
	}, true, mineW.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{DataDir: t.TempDir(), Custody: custSvc, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	st, err := eng.Status(ctx, "devnet")
	if err != nil || st.MainnetEnabled || len(st.Streak) != 24 || len(st.Presets) != 6 {
		t.Fatalf("unexpected status: mainnet=%v streak=%d presets=%d err=%v", st.MainnetEnabled, len(st.Streak), len(st.Presets), err)
	}

	// Mainnet commit MUST be blocked.
	if _, _, err := eng.SubmitCommit(ctx, CommitRequest{
		WalletID:   mineW.ID,
		Cluster:    "mainnet-beta",
		AmountSOL:  0.02,
		StrategyID: "wide",
	}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied on mainnet commit, got %v", err)
	}

	// The 5% Center legs cannot be funded by 0.02 SOL. Never silently reassign them.
	if _, led, err := eng.SubmitCommit(ctx, CommitRequest{WalletID: mineW.ID, Cluster: "devnet", AmountSOL: 0.02, StrategyID: "center", Autonomous: true, TaskID: "tsk-small"}); err == nil || led != nil || !strings.Contains(err.Error(), "minimum") {
		t.Fatalf("small Center allocation: %v", err)
	}
	// Devnet autonomous commit + claim + session lifecycle succeed.
	rev, led, err := eng.SubmitCommit(ctx, CommitRequest{
		WalletID:   mineW.ID,
		Cluster:    "devnet",
		AmountSOL:  0.05,
		StrategyID: "wide",
		Autonomous: true,
		TaskID:     "tsk-mine-auto",
	})
	if err != nil || led == nil || led.State != custody.LedgerConfirmed || rev.Operation != custody.MiningOpCommit {
		t.Fatalf("Devnet auto commit failed: err=%v operation=%s", err, rev.Operation)
	}

	_, claimLed, err := eng.SubmitClaim(ctx, ClaimRequest{
		WalletID:   mineW.ID,
		RoundSlot:  st.Round.RoundSlot,
		Autonomous: true,
	})
	if err != nil || claimLed == nil || claimLed.State != custody.LedgerConfirmed {
		t.Fatalf("Devnet auto claim failed: led=%+v err=%v", claimLed, err)
	}

	sess, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:       mineW.ID,
		WalletHandle:   mineW.Handle,
		Cluster:        "devnet",
		StrategyID:     "center",
		Mode:           "auto",
		PerRoundSOL:    0.02,
		AutoClaim:      true,
		StopOnReversal: true,
	})
	if err != nil || sess.Status != "active" {
		t.Fatalf("CreateSession failed: %+v err=%v", sess, err)
	}
	stopped, err := eng.SetSessionStatus(ctx, sess.ID, "stopped")
	if err != nil || stopped.Status != "stopped" {
		t.Fatalf("SetSessionStatus failed: %+v err=%v", stopped, err)
	}
	topped, err := eng.DepositSession(ctx, sess.ID, 0.25)
	if err != nil || topped.DepositSOL < 0.25 {
		t.Fatalf("DepositSession failed: %+v err=%v", topped, err)
	}

	// 4. Candles, ProtocolStats, Leaderboard, Portfolio, StakingOverview, SavedStrategies + SimulateStrategy.
	candles, err := eng.GetCandles(ctx, "10m", 60)
	if err != nil || len(candles.Candles) != 60 || candles.Interval != "10m" {
		t.Fatalf("GetCandles failed: len=%d err=%v", len(candles.Candles), err)
	}
	pStats, err := eng.ProtocolStats(ctx, "devnet")
	if err != nil || pStats.ProgramID != onchain.WENMiningDevnetProgramID {
		t.Fatalf("ProtocolStats failed: %+v err=%v", pStats, err)
	}
	lb, err := eng.Leaderboard(ctx, "devnet", "24h")
	if err != nil || len(lb.Rounds) == 0 {
		t.Fatalf("Leaderboard failed: rounds=%d err=%v", len(lb.Rounds), err)
	}
	pf, err := eng.Portfolio(ctx, "devnet", mineW.ID)
	if err != nil || pf.WalletPublicKey != mineW.PublicKey || len(pf.ClaimItems) == 0 {
		t.Fatalf("Portfolio failed: pub=%s claims=%d err=%v", pf.WalletPublicKey, len(pf.ClaimItems), err)
	}
	stk, err := eng.StakingOverview(ctx, "devnet", mineW.ID)
	if err != nil || stk.MinStakeSat != 1 {
		t.Fatalf("StakingOverview failed: %+v err=%v", stk, err)
	}

	// Reveal + Claim SAT/BTC + Stake/Activate/ClaimStaking/Unstake + ClaimAll.
	saltHex := "0102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f20"
	if _, _, err := eng.SubmitReveal(ctx, RevealRequest{WalletID: mineW.ID, RoundSlot: st.Round.RoundSlot, Selection: 2, SaltHex: saltHex}); err != nil {
		t.Fatalf("SubmitReveal failed: %v", err)
	}
	if _, _, err := eng.SubmitClaim(ctx, ClaimRequest{WalletID: mineW.ID, Asset: "sat", RoundSlot: st.Round.RoundSlot, CreateATA: true}); err != nil {
		t.Fatalf("SubmitClaim(sat) failed: %v", err)
	}
	if _, _, err := eng.SubmitClaim(ctx, ClaimRequest{WalletID: mineW.ID, Asset: "btc", RoundSlot: st.Round.RoundSlot, CreateATA: true}); err != nil {
		t.Fatalf("SubmitClaim(btc) failed: %v", err)
	}
	if _, _, err := eng.SubmitStake(ctx, StakeActionRequest{WalletID: mineW.ID, AmountSAT: 25}); err != nil {
		t.Fatalf("SubmitStake failed: %v", err)
	}
	if _, _, err := eng.SubmitActivateStake(ctx, StakeActionRequest{WalletID: mineW.ID}); err != nil {
		t.Fatalf("SubmitActivateStake failed: %v", err)
	}
	if _, _, err := eng.SubmitClaimStaking(ctx, StakeActionRequest{WalletID: mineW.ID, CreateATA: true}); err != nil {
		t.Fatalf("SubmitClaimStaking failed: %v", err)
	}
	if _, _, err := eng.SubmitUnstake(ctx, StakeActionRequest{WalletID: mineW.ID, AmountSAT: 10, CreateATA: true}); err != nil {
		t.Fatalf("SubmitUnstake failed: %v", err)
	}

	saved, err := eng.SaveStrategy(ctx, SavedStrategy{
		Name:        "My Center Edge",
		Description: "Custom 80-bar test",
		Mode:        "neutral",
		Buckets:     [5]uint16{1000, 2000, 4000, 2000, 1000},
	})
	if err != nil || saved.ID == "" {
		t.Fatalf("SaveStrategy failed: %+v err=%v", saved, err)
	}
	listS, err := eng.ListSavedStrategies(ctx)
	if err != nil || len(listS) != 1 {
		t.Fatalf("ListSavedStrategies failed: %d err=%v", len(listS), err)
	}
	sim, err := eng.SimulateStrategy(ctx, SimulateRequest{BucketsBps: saved.Buckets, PerRoundSOL: 0.05, Limit: 24})
	if err != nil || sim.Rounds != 24 || sim.TotalCommitted <= 0 {
		t.Fatalf("SimulateStrategy failed: %+v err=%v", sim, err)
	}
	if err := eng.DeleteStrategy(ctx, saved.ID); err != nil {
		t.Fatalf("DeleteStrategy failed: %v", err)
	}
}

func TestRuntimeEpochSlotAndLiveCandleSync(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	epoch := int64(1795794600)
	nowSec := epoch + 21*600 + 123
	slot, endsAt := deriveWENMiningSlot(nowSec, &onchain.WENMiningRuntimeAccount{Epoch: epoch})
	if slot != 22 || endsAt != epoch+22*600 {
		t.Fatalf("deriveWENMiningSlot got (%d,%d), want (22,%d)", slot, endsAt, epoch+22*600)
	}
	if nowSec < endsAt-onchain.WENMiningRoundIntervalSec || nowSec >= endsAt-60 {
		t.Fatalf("nowSec=%d outside on-chain commit window [%d, %d)", nowSec, endsAt-onchain.WENMiningRoundIntervalSec, endsAt-60)
	}

	curUnix := nowSec
	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: "http://127.0.0.1:1",
		Now:          func() time.Time { return time.Unix(curUnix, 0).UTC() },
		CandleProvider: func(ctx context.Context, interval string, limit int) ([]CandleBar, string, error) {
			return []CandleBar{{Time: 1795794600, Open: 59900.0, High: 59960.0, Low: 59880.0, Close: 59918.0, Volume: 10}}, "marketdata", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	rt := eng.CurrentRound(ctx, "devnet")
	if rt.OpenPriceUSD != 59900.0 || rt.MarkPriceUSD != 59918.0 || rt.MoveBps != 3 {
		t.Fatalf("expected live BTC candle sync in CurrentRound, got open=%.2f mark=%.2f bps=%d", rt.OpenPriceUSD, rt.MarkPriceUSD, rt.MoveBps)
	}
	// Derive fallback slot endsAt and verify phase transitions at rem=120, rem=45, rem=15.
	_, baseEnd := deriveWENMiningSlot(epoch, nil)
	curUnix = baseEnd - 120
	if got := eng.CurrentRound(ctx, "devnet").Phase; got != "commit" {
		t.Fatalf("at rem=120 phase=%q want commit", got)
	}
	curUnix = baseEnd - 45
	if got := eng.CurrentRound(ctx, "devnet").Phase; got != "reveal" {
		t.Fatalf("at rem=45 phase=%q want reveal", got)
	}
	curUnix = baseEnd - 15
	if got := eng.CurrentRound(ctx, "devnet").Phase; got != "observe" {
		t.Fatalf("at rem=15 phase=%q want observe", got)
	}
}

func TestPortfolioSettledAndClaimableHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Insert one fully claimed+closed round (#102) and one unclaimed round (#103).
	_, err = eng.db.ExecContext(ctx, `
		INSERT INTO mining_entries (id, wallet_id, cluster, round_slot, kind, selection, strategy_id, amount_sol, amount_sat, amount_btc, shard_id, page, entry_row, nonce, revealed, sol_claimed, sat_claimed, btc_claimed, nonce_closed, status, created_at)
		VALUES
			('e-claimed', 'w-1', 'devnet', 102, 'commit', 2, 'wide', 0.25, 0, 0, 255, 0, 0, 11, 1, 1, 1, 1, 1, 'confirmed', 1700000100),
			('e-open',    'w-1', 'devnet', 103, 'commit', 3, 'wide', 0.50, 0, 0, 255, 0, 1, 12, 1, 0, 0, 0, 0, 'confirmed', 1700000700)
	`)
	if err != nil {
		t.Fatalf("seed mining_entries failed: %v", err)
	}

	pf, err := eng.Portfolio(ctx, "devnet", "w-1")
	if err != nil {
		t.Fatalf("Portfolio failed: %v", err)
	}
	if len(pf.SettledItems) != 2 {
		t.Fatalf("expected 2 SettledItems (including claimed round), got %d", len(pf.SettledItems))
	}
	if len(pf.ClaimItems) != 1 || pf.ClaimItems[0].RoundSlot != 103 {
		t.Fatalf("expected 1 open ClaimItem (#103), got %+v", pf.ClaimItems)
	}
	var claimedRow *ClaimableRoundItem
	for i := range pf.SettledItems {
		if pf.SettledItems[i].RoundSlot == 102 {
			claimedRow = &pf.SettledItems[i]
		}
	}
	if claimedRow == nil {
		t.Fatalf("missing settled round #102")
	}
	if claimedRow.SatAwardedAtoms == 0 || claimedRow.SatClaimedAtoms != claimedRow.SatAwardedAtoms {
		t.Fatalf("expected claimed round #102 satAwarded=%d == satClaimed=%d > 0", claimedRow.SatAwardedAtoms, claimedRow.SatClaimedAtoms)
	}
	if claimedRow.BtcAwardedAtoms == 0 || claimedRow.BtcAtoms != 0 {
		t.Fatalf("expected claimed round #102 btcAwarded=%d > 0 and unclaimed btcAtoms=0 (got %d)", claimedRow.BtcAwardedAtoms, claimedRow.BtcAtoms)
	}
	if !claimedRow.Exact {
		t.Fatalf("expected round #102 selection=2 (102%%5==2) to be Exact=true")
	}
}

func TestConvertIndexerRoundStakingInflows(t *testing.T) {
	t.Parallel()
	w := uint8(2)
	converted := convertIndexerRound(wenProtocolRound{
		RoundSlot:           flexUint64(56),
		Start:               1700000000,
		Phase:               "normal",
		WinningRange:        &w,
		WinningLetter:       "C",
		TotalStakeLamports:  "1500000000",
		MinerSatAtoms:       "28500000000",
		MinerBtcTotalAtoms:  "4500",
		MinerBtcSolLamports: "55000000",
		StakingSolLamports:  "10000000",
		TotalCreditWeight:   "1250000000000000",
	})
	if converted.RoundSlot != 56 {
		t.Fatalf("slot=%d want 56", converted.RoundSlot)
	}
	if converted.StakingSolSOL != 0.01 {
		t.Fatalf("stakingSolSol=%v want 0.01", converted.StakingSolSOL)
	}
	if converted.MinerBtcSolSOL != 0.055 {
		t.Fatalf("minerBtcSolSol=%v want 0.055", converted.MinerBtcSolSOL)
	}
	if converted.TotalCreditWeight != "1250000000000000" {
		t.Fatalf("totalCreditWeight=%q want 1250000000000000", converted.TotalCreditWeight)
	}
}

func TestBTCBarsSQLitePersistenceAndFailClosedCandles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Live mode (FixtureMode=false) with no connected feed MUST fail closed (stale=true, zero synthetic $94,250).
	liveEng, err := NewEngine(Config{
		DataDir:     dir,
		FixtureMode: false,
	})
	if err != nil {
		t.Fatalf("NewEngine live failed: %v", err)
	}
	defer liveEng.Close()

	resp, err := liveEng.GetCandles(context.Background(), "10m", 24)
	if err != nil {
		t.Fatalf("GetCandles failed: %v", err)
	}
	if !resp.Stale || resp.Source != "unavailable" || len(resp.Candles) != 0 {
		t.Fatalf("expected fail-closed stale empty candles in live mode, got %+v", resp)
	}

	// 2. Persist real 10s & 10m bars into mining.sqlite, reload, and verify pruning.
	bars := []CandleBar{
		{Time: 1700000000, Open: 95000, High: 95100, Low: 94950, Close: 95050, Volume: 1.25},
		{Time: 1700000600, Open: 95050, High: 95200, Low: 95010, Close: 95180, Volume: 2.50},
	}
	if err := liveEng.UpsertPersistedBars(context.Background(), "10m", bars, "kraken"); err != nil {
		t.Fatalf("UpsertPersistedBars failed: %v", err)
	}
	loaded, err := liveEng.LoadPersistedBars(context.Background(), "10m", 10)
	if err != nil || len(loaded) != 2 || loaded[1].Close != 95180 {
		t.Fatalf("LoadPersistedBars unexpected: loaded=%+v err=%v", loaded, err)
	}
	// When live feed drops after bars were persisted, GetCandles returns persisted bars marked stale=true.
	staleCached, err := liveEng.GetCandles(context.Background(), "10m", 10)
	if err != nil || !staleCached.Stale || len(staleCached.Candles) != 2 || staleCached.Candles[0].Open != 95000 {
		t.Fatalf("expected persisted bars flagged stale=true, got %+v err=%v", staleCached, err)
	}
	if err := liveEng.PrunePersistedBars(context.Background(), "10m", 1700000500); err != nil {
		t.Fatalf("PrunePersistedBars failed: %v", err)
	}
	afterPrune, err := liveEng.LoadPersistedBars(context.Background(), "10m", 10)
	if err != nil || len(afterPrune) != 1 || afterPrune[0].Time != 1700000600 {
		t.Fatalf("expected 1 bar remaining after prune, got %+v err=%v", afterPrune, err)
	}

	// 3. Fixture mode still serves deterministic bars cleanly with Fixture=true.
	fixEng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
	})
	if err != nil {
		t.Fatalf("NewEngine fixture failed: %v", err)
	}
	defer fixEng.Close()
	fixResp, err := fixEng.GetCandles(context.Background(), "10m", 12)
	if err != nil || !fixResp.Fixture || fixResp.Stale || len(fixResp.Candles) != 12 {
		t.Fatalf("expected 12 fixture candles, got %+v err=%v", fixResp, err)
	}
}

func TestResolveMiningWalletClusterIsolationAndVerifiedSPLBalance(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	custSvc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	devWallet, err := custSvc.CreateNativeWallet(ctx, "Devnet Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(Config{DataDir: t.TempDir(), Custody: custSvc, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// R5: Devnet mining wallet resolves on devnet, NEVER on mainnet-beta (even if passed as preferredID).
	if w := eng.resolveMiningWallet(ctx, "devnet", ""); w == nil || w.ID != devWallet.ID {
		t.Fatalf("expected devnet wallet on devnet, got %+v", w)
	}
	if w := eng.resolveMiningWallet(ctx, "mainnet-beta", ""); w != nil {
		t.Fatalf("expected nil wallet on mainnet-beta when only devnet wallet exists, got %+v", w)
	}
	if w := eng.resolveMiningWallet(ctx, "mainnet-beta", devWallet.ID); w != nil {
		t.Fatalf("expected nil wallet when devnet preferredID requested on mainnet-beta, got %+v", w)
	}

	// R6: Strict 165-byte SPL Token Account verification.
	mint := onchain.WENMiningDevnetBTCMint
	owner := devWallet.PublicKey
	validAcct := buildTestSPLAccount(mint, owner, 987_654_321)
	if got := parseVerifiedSPLTokenAmount(validAcct, custody.SolanaTokenProgram, mint, owner); got != 987_654_321 {
		t.Fatalf("expected valid SPL amount 987654321, got %d", got)
	}
	frozenAcct := append([]byte(nil), validAcct...)
	frozenAcct[108] = 2 // Frozen is still a valid balance-holding SPL account.
	if got := parseVerifiedSPLTokenAmount(frozenAcct, custody.SolanaTokenProgram, mint, owner); got != 987_654_321 {
		t.Fatalf("expected frozen SPL amount 987654321, got %d", got)
	}
	// Wrong program owner rejected.
	if got := parseVerifiedSPLTokenAmount(validAcct, custody.SolanaSystemProgram, mint, owner); got != 0 {
		t.Fatalf("expected wrong program owner to return 0, got %d", got)
	}
	// Uninitialized state (0) rejected.
	uninitAcct := append([]byte(nil), validAcct...)
	uninitAcct[108] = 0
	if got := parseVerifiedSPLTokenAmount(uninitAcct, custody.SolanaTokenProgram, mint, owner); got != 0 {
		t.Fatalf("expected uninitialized SPL account to return 0, got %d", got)
	}
	// Truncated buffer rejected.
	if got := parseVerifiedSPLTokenAmount(validAcct[:100], custody.SolanaTokenProgram, mint, owner); got != 0 {
		t.Fatalf("expected truncated SPL buffer to return 0, got %d", got)
	}
	// Wrong mint rejected.
	if got := parseVerifiedSPLTokenAmount(validAcct, custody.SolanaTokenProgram, onchain.WENMiningDevnetLedgerID, owner); got != 0 {
		t.Fatalf("expected mismatched mint to return 0, got %d", got)
	}
	// Wrong owner rejected.
	if got := parseVerifiedSPLTokenAmount(validAcct, custody.SolanaTokenProgram, mint, onchain.WENMiningDevnetLedgerID); got != 0 {
		t.Fatalf("expected mismatched owner to return 0, got %d", got)
	}
}

func TestSubmitCommitRejectsClosedEntryWindow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	custSvc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	w, err := custSvc.CreateNativeWallet(ctx, "Devnet Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	// Pin clock to 12 seconds past the 60s commit cutoff (endsAt - 48s).
	roundEnd := int64(1796068800)
	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		Custody:     custSvc,
		FixtureMode: false,
		Now:         func() time.Time { return time.Unix(roundEnd-48, 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	_, _, err = eng.SubmitCommit(ctx, CommitRequest{
		WalletID:  w.ID,
		Cluster:   "devnet",
		AmountSOL: 0.05,
	})
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "entry window closed") {
		t.Fatalf("expected entry window closed error during reveal phase, got %v", err)
	}
}

// Stage 3 RPC Regression Guard (fased-rpc-testing-and-overuse-guide.md):
// 1. 5 concurrent readSnapshot calls coalesce to 1 upstream batch via singleflight.
// 2. Closed/nil round slots older than currentSlot-2 are tombstoned and never re-fetched on subsequent syncRecentRoundsOnChain.
func TestReadSnapshotSingleflightAndClosedSlotTombstones(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	prog := onchain.WENMiningDevnetProgramID
	ledger := onchain.WENMiningDevnetLedgerID
	mint, _ := onchain.WENMiningMintPDA(prog, ledger)
	rtAddr, _ := onchain.WENMiningRuntimePDA(prog, ledger)
	nowVal := int64(1796068800)
	rtFrame := buildTestRuntimeFrame(ledger, mint, onchain.WENMiningDevnetBTCMint, nowVal-600*20, 1)

	var rtBatches atomic.Int64
	var syncCalls atomic.Int64
	mockRT := testRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		if req.Method == "getMultipleAccounts" {
			var params []json.RawMessage
			_ = json.Unmarshal(req.Params, &params)
			var addrs []string
			if len(params) > 0 {
				_ = json.Unmarshal(params[0], &addrs)
			}
			// Simulate brief network latency so all 5 concurrent callers overlap in flight.
			time.Sleep(15 * time.Millisecond)
			vals := make([]any, len(addrs))
			hasRT := false
			for i, a := range addrs {
				if a == rtAddr {
					hasRT = true
					vals[i] = map[string]any{"owner": prog, "lamports": 1000, "data": []string{base64.StdEncoding.EncodeToString(rtFrame), "base64"}}
				} else {
					vals[i] = nil
				}
			}
			if hasRT {
				rtBatches.Add(1)
			} else if len(addrs) > 5 {
				syncCalls.Add(1)
			}
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"value": vals}})
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":null}`))}, nil
	})

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: "https://devnet.helius-rpc.com/?api-key=test-sf",
		FixtureMode:  false,
		HTTPClient:   &http.Client{Transport: mockRT},
		Now:          func() time.Time { return time.Unix(nowVal, 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. Fire 5 concurrent readSnapshot calls -> must coalesce to 1 singleflight global batch!
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = eng.readSnapshot(ctx, "devnet", "")
		}()
	}
	wg.Wait()
	if got := rtBatches.Load(); got != 1 {
		t.Fatalf("expected 5 concurrent readSnapshot calls to coalesce to 1 upstream batch, got %d", got)
	}

	// 2. Advance clock past streakSyncThrottleSec (30s) and re-run syncRecentRoundsOnChain for same slot:
	// all nil closed slots (< currentSlot-2) were tombstoned on the 1st pass, so syncCalls must NOT increase!
	eng.waitBackgroundSync()
	beforeSync := syncCalls.Load()
	nowVal += 45
	eng.syncRecentRoundsOnChain(ctx, "devnet", "", prog, ledger, 20, 20, true)
	if afterSync := syncCalls.Load(); afterSync != beforeSync {
		t.Fatalf("expected tombstoned nil slots not to be re-scanned (before=%d after=%d)", beforeSync, afterSync)
	}
}

func TestSubmitCommitUnopenedRoundWindowMessages(t *testing.T) {
	t.Parallel()
	epoch := int64(1795361400)
	rt := &onchain.WENMiningRuntimeAccount{
		Epoch: epoch,
		Phase: 0,
	}
	slot := uint64(21)
	cutSec := epoch + int64(slot-1)*onchain.WENMiningRoundIntervalSec

	// 1. Inside 15s public delay window (cut + 5s) -> friendly opening message.
	if err := formatUnopenedRoundWindowError(rt, slot, cutSec+5); err == nil || !strings.Contains(err.Error(), "public entry opens in 10s") {
		t.Fatalf("expected public delay message during cut+5s, got %v", err)
	}
	// 2. Inside public open window (cut + 20s) -> nil (PrependOpenRound handles it).
	if err := formatUnopenedRoundWindowError(rt, slot, cutSec+20); err != nil {
		t.Fatalf("expected nil inside public open window, got %v", err)
	}
	// 3. Past 30s open window (cut + 45s) -> friendly unopened round message.
	if err := formatUnopenedRoundWindowError(rt, slot, cutSec+45); err == nil || !strings.Contains(err.Error(), "was not opened on-chain during its 30s open window") {
		t.Fatalf("expected unopened round message during cut+45s, got %v", err)
	}
}

func TestSavedStrategyRulesAndZeroLookaheadSimulation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	saved, err := eng.SaveStrategy(ctx, SavedStrategy{
		Name:       "Studio Rules Parity",
		Mode:       "neutral",
		Buckets:    [5]uint16{1000, 2000, 4000, 2000, 1000},
		UTCWindows: []StrategyUTCWindow{{StartMinute: 0, EndMinute: 1440}},
		Conditions: []StrategyCondition{{Metric: "realizedVolBps", LookbackMinutes: 30, Operator: "lte", ValueBps: 500}},
		Rules: []StrategyRule{{
			When:       []StrategyCondition{{Metric: "realizedVolBps", LookbackMinutes: 30, Operator: "lte", ValueBps: 500}},
			WeightsBps: [5]uint16{500, 1500, 6000, 1500, 500},
			Preset:     "center",
		}},
		Schedule: &StrategySchedule{EveryNthRound: 2, CooldownRounds: 0, MaxRoundsPerUtcDay: 20},
	})
	if err != nil {
		t.Fatalf("SaveStrategy: %v", err)
	}
	list, err := eng.ListSavedStrategies(ctx)
	if err != nil || len(list) == 0 || len(list[0].Rules) != 1 || len(list[0].Conditions) != 1 || list[0].Schedule == nil || list[0].Schedule.EveryNthRound != 2 {
		t.Fatalf("expected config_json rules/conditions/schedule round-trip on %s, got %+v err=%v", saved.ID, list, err)
	}

	sim, err := eng.SimulateStrategy(ctx, SimulateRequest{
		BucketsBps:  saved.Buckets,
		PerRoundSOL: 0.05,
		Limit:       20,
		UTCWindows:  saved.UTCWindows,
		Conditions:  saved.Conditions,
		Rules:       saved.Rules,
		Schedule:    saved.Schedule,
	})
	if err != nil || sim.Rounds == 0 || sim.SkippedRounds == 0 || len(sim.CumSeries) != sim.Rounds {
		t.Fatalf("expected rule-aware SimulateStrategy with skipped rounds & CumSeries, got %+v err=%v", sim, err)
	}
	if sim.SatPer001SOL <= 0 {
		t.Fatalf("expected positive SatPer001SOL, got %+v", sim)
	}
}

func TestMiningSessionBindsReviewedVersion(t *testing.T) {
	ctx := t.Context()
	signer, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer signer.Close()
	e, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true, Custody: signer})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	saved, err := e.SaveStrategy(ctx, SavedStrategy{Name: "Review", Buckets: BuiltInPresetWeights["wide"]})
	if err != nil {
		t.Fatal(err)
	}
	in := SessionRecord{Mode: "auto", Cluster: "devnet", StrategyID: saved.ID, PerRoundSOL: 0.06, StrategyVersion: saved.UpdatedAt}
	sess, err := e.CreateSession(ctx, in)
	if err != nil || sess.StrategyVersion != saved.UpdatedAt || BucketsFromCurve(sess.Curve) != saved.Buckets {
		t.Fatalf("session version %d: %v", sess.StrategyVersion, err)
	}
	saved.Name = "Edited"
	updated, err := e.SaveStrategy(ctx, saved)
	if err != nil || updated.UpdatedAt <= saved.UpdatedAt {
		t.Fatal("version did not advance", err)
	}
	if _, err := e.CreateSession(ctx, in); err == nil {
		t.Fatal("stale approval accepted")
	}
	if !commitResultUncertain(ctx, custody.LedgerEntry{}, fmt.Errorf("signer connection lost")) {
		t.Fatal("unresolved submission can be retried")
	}
}
