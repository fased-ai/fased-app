package wenmining

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestLedgerRelativeRoundSlotCalculation(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Seed a cached runtime snapshot with a real non-zero ledger epoch.
	epoch := int64(1_760_000_000)
	eng.cacheMu.Lock()
	eng.globalCache["devnet"] = cachedGlobalSnapshot{
		fetchedAt: time.Now().Unix(),
		cluster:   "devnet",
		data: rpcSnapshot{
			Runtime: &onchain.WENMiningRuntimeAccount{Epoch: epoch},
		},
	}
	eng.cacheMu.Unlock()

	ts := epoch + 123*onchain.WENMiningRoundIntervalSec + 45
	got := eng.ledgerSlotForUnix(ts)
	if got != 123 {
		t.Fatalf("expected ledger-relative slot 123, got %d (raw ts/600 would be %d)", got, ts/600)
	}
	if before := eng.ledgerSlotForUnix(epoch - 10); before != 0 {
		t.Fatalf("expected timestamp before epoch to clamp to slot 0, got %d", before)
	}
}

func TestPipelineAtrHighBpsZeroLookaheadAndUnmarshalDefaults(t *testing.T) {
	t.Parallel()
	// 1. Omitted boolean indicator flags MUST default to true (pulseSkew=false), not Go zero-value false.
	var ind PipelineIndicators
	if err := json.Unmarshal([]byte(`{"pulseSkew":true}`), &ind); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if !ind.EmaCross || !ind.Rsi14 || !ind.Supertrend || !ind.BbSqueeze || !ind.Atr10m || !ind.PulseSkew {
		t.Fatalf("expected omitted indicators to default to true, got %+v", ind)
	}

	// 2. atrHighBps=50 MUST NOT be overridden by readings.IsHighVol (18.4 bps) when ATR is ~25 bps.
	bars := makePipelineTestBars(60, 100_000, 10, 260) // ~26 bps bar range -> ATR ~26 bps (>18.4 but <50)
	pipe := PipelineSpec{
		Schema:     PipelineSchemaV1,
		ID:         "atr-test",
		Name:       strings.Repeat("🚀", 80), // multi-byte UTF-8 rune truncation test
		Schedule:   PipelineSchedule{DurationHours: 4, EveryN: 1, SessionWindow: "all"},
		Indicators: PipelineIndicators{Atr10m: true, EmaCross: true},
		Thresholds: PipelineThresholds{Combinator: "or", RsiHigh: 60, RsiLow: 40, AtrHighBps: 50},
		Rules:      PipelineRules{Squeeze: "center", HighVol: "tails", Bullish: "trendUp", Bearish: "trendDown", Neutral: "wide"},
		Sizing:     PipelineSizing{PerRoundSol: 0.05},
	}
	safe := SanitizePipeline(pipe)
	if len([]rune(safe.Name)) != 48 || !utf8.ValidString(safe.Name) {
		t.Fatalf("expected valid rune-safe name truncation to 48 runes, got len=%d valid=%v", len([]rune(safe.Name)), utf8.ValidString(safe.Name))
	}
	eval := EvaluatePipelineLive(safe, bars, 5, 20)
	if eval.ActiveBranch == "highVol" {
		t.Fatalf("expected atrHighBps=50 to prevent highVol branch at ATR=%.1f bps, got highVol", eval.Readings.Atr10mBps)
	}

	// 3. Zero-lookahead Go BacktestPipeline runs cleanly over bars and records branch counts & drawdown.
	bt := BacktestPipeline(safe, bars, 5, 20)
	if bt.RoundsEvaluated == 0 || bt.RoundsPlayed == 0 || len(bt.Points) != bt.RoundsPlayed {
		t.Fatalf("expected populated Go backtest result, got %+v", bt)
	}
}

func TestImportSaltBackupChecksDeploymentAndAllowsSlotZero(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	w, err := svc.CreateNativeWallet(ctx, "Salt Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{DataDir: t.TempDir(), Custody: svc, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Record a Slot 0 commit with a real 64-hex salt.
	sel := uint8(2)
	saltHex := strings.Repeat("ab", 32)
	eng.recordEntry(ctx, w.ID, "devnet", 0, 0, 0, 0, 77, false, false, "commit", &sel, "wide", 0.05, 0, 0, saltHex, "sig0", "confirmed")

	env, err := eng.ExportSaltBackup(ctx, SaltBackupExportRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		Passphrase: "strong-passphrase-123",
	})
	if err != nil {
		t.Fatalf("ExportSaltBackup: %v", err)
	}
	if env.EntryCount != 1 {
		t.Fatalf("expected 1 exported entry (slot 0), got %d", env.EntryCount)
	}

	// Mismatched deployment ProgramID MUST be rejected BEFORE decrypting!
	badEnv := env
	badEnv.ProgramID = "11111111111111111111111111111111"
	if _, err := eng.ImportSaltBackup(ctx, SaltBackupImportRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		Passphrase: "strong-passphrase-123",
		Bundle:     badEnv,
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "deployment") {
		t.Fatalf("expected deployment mismatch error, got %v", err)
	}

	// Importing into a fresh engine MUST restore Slot 0!
	eng2, err := NewEngine(Config{DataDir: t.TempDir(), Custody: svc, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng2.Close()
	res, err := eng2.ImportSaltBackup(ctx, SaltBackupImportRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		Passphrase: "strong-passphrase-123",
		Bundle:     env,
	})
	if err != nil {
		t.Fatalf("ImportSaltBackup slot 0: %v", err)
	}
	if res.Imported != 1 {
		t.Fatalf("expected slot 0 salt to import (Imported=1), got %+v", res)
	}
}

func TestCoalesceClaimItemsByPageAndMultiRowMaskUpdate(t *testing.T) {
	t.Parallel()
	items := []ClaimableRoundItem{
		{RoundSlot: 10, ShardID: 1, Page: 0, EntryRow: 0, EntriesMask: 0x01, SolLamports: 100_000_000},
		{RoundSlot: 10, ShardID: 1, Page: 0, EntryRow: 3, EntriesMask: 0x08, SolLamports: 200_000_000},
		{RoundSlot: 10, ShardID: 1, Page: 1, EntryRow: 2, EntriesMask: 0x04, SolLamports: 50_000_000},
	}
	batches := coalesceClaimItemsByPage(items, "sol")
	if len(batches) != 2 {
		t.Fatalf("expected 2 coalesced page batches (page 0 merged mask=0x09 + page 1 mask=0x04), got %+v", batches)
	}
	if batches[0].EntriesMask != 0x09 || batches[0].FirstEntryRow != 0 {
		t.Fatalf("unexpected page 0 batch: %+v", batches[0])
	}
	if batches[1].EntriesMask != 0x04 || batches[1].FirstEntryRow != 2 {
		t.Fatalf("unexpected page 1 batch: %+v", batches[1])
	}
}

func TestJournalNotesWalletLedgerAndFcodStaking(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	w, err := svc.CreateNativeWallet(ctx, "Desk Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	nowSec := time.Now().UTC().Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__wen/mining-read/wallet-ledger":
			var request struct {
				Wallet string `json:"wallet"`
			}
			_ = json.NewDecoder(r.Body).Decode(&request)
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"schema":       "wen-wallet-ledger/1",
				"observedAtMs": nowSec * 1000,
				"wallet":       request.Wallet,
				"rounds": []map[string]any{
					{
						"roundSlot":          "99",
						"start":              nowSec - 1200,
						"phase":              "settled",
						"winningRange":       3,
						"winningLetter":      "D",
						"moveBps":            12,
						"rangeInnerBps":      5,
						"rangeOuterBps":      20,
						"stakeLamports":      "50000000",
						"returnedLamports":   "45000000",
						"satAtoms":           "28500000000",
						"btcAtoms":           "1200",
						"entries":            2,
						"exactHits":          1,
						"rangeStakeLamports": []string{"0", "0", "25000000", "25000000", "0"},
					},
				},
			})
		case "/__wen/fcod-staking/state":
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"mode":       "live",
				"configured": true,
				"programId":  onchain.WENMiningDevnetProgramID,
				"fcodMint":   onchain.WENMiningDevnetBTCMint,
				"vault": map[string]any{
					"paused":                false,
					"decimals":              9,
					"exitFeeBps":            25,
					"exchangeRate":          1.05,
					"effectiveAssetsFcod":   "1000000000000",
					"streamRemainingFcod":   "10000000000",
					"streamEndTs":           nowSec + 86400, // 1 day left -> remaining APY = (10/1000)*(365/1)*100 = 365%
					"streamDurationSecs":    7 * 86400,
					"xfcodSupply":           "952380952380",
					"totalRewardsFunded":    "50000000000",
					"totalExitFeesRetained": "1000000000",
					"epochCount":            "2",
				},
				"buybacks": []map[string]any{
					{"signature": "sig1", "blockTime": nowSec - 3600, "solSpent": 1.25, "fcodBought": 5000, "epoch": 1},
					{"signature": "sig2", "blockTime": nowSec - 1800, "solSpent": 0.75, "fcodBought": 3000, "epoch": 2},
				},
			})
		default:
			http.NotFound(rw, r)
		}
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		Custody:           svc,
		FixtureMode:       false,
		HTTPClient:        srv.Client(),
		ProtocolStatsURLs: map[string][]string{"devnet": {srv.URL + "/__wen/mining-read/protocol-stats"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. Journal notes upsert + read + delete.
	rec, err := eng.UpsertJournalNote(ctx, "devnet", w.ID, 99, "NY open breakout", []string{"NY Open", "Trend", "ny open"})
	if err != nil || len(rec.Tags) != 2 {
		t.Fatalf("UpsertJournalNote: rec=%+v err=%v", rec, err)
	}
	notes, err := eng.GetJournalNotes(ctx, "devnet", w.ID)
	if err != nil || notes[99].Note != "NY open breakout" {
		t.Fatalf("GetJournalNotes: %+v err=%v", notes, err)
	}

	// 2. Opt-in wallet-ledger sync persists into SQLite.
	archived, err := eng.SyncWalletLedger(ctx, "devnet", w.ID, true)
	if err != nil || len(archived) != 1 || archived[0].RoundSlot != 99 || archived[0].ReturnedSOL != 0.045 {
		t.Fatalf("SyncWalletLedger: %+v err=%v", archived, err)
	}

	// 3. Remote FCOD staking state computes remaining-stream APY cleanly & sums cumulative buybacks.
	fcodState, err := eng.GetFcodStakingState(ctx, "devnet", w.ID)
	if err != nil || fcodState.Mode != "live" || fcodState.TotalBuybackSol != 2.0 || fcodState.TotalBuybackFcod != 8000 {
		t.Fatalf("GetFcodStakingState: %+v err=%v", fcodState, err)
	}
	if fcodState.AnnualizedApyPct < 360 || fcodState.AnnualizedApyPct > 370 {
		t.Fatalf("expected ~365%% remaining-stream APY, got %.2f%%", fcodState.AnnualizedApyPct)
	}

	// 4. Unconfigured FCOD submit MUST fail closed with ErrPolicyDenied.
	if _, _, err := eng.SubmitFcodStakeAction(ctx, "deposit", FcodStakeActionRequest{
		WalletID: w.ID,
		Cluster:  "devnet",
		Amount:   10,
	}); !errors.Is(err, custody.ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when FCOD vault env pins are unset, got %v", err)
	}
}

func TestSprint8aWENMechanicsParityFixes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// 1. Frozen vault escape MUST allow sol_escape even when MinerBtcRemaining == 0.
	snapFrozen := rpcSnapshot{
		Runtime:             &onchain.WENMiningRuntimeAccount{Phase: 1},
		MinerBTCVaultFrozen: true,
	}
	solEsc, partialDual := computeClaimEscapeFlags(snapFrozen, onchain.WENMiningRoundAccount{
		Start:             1_700_000_000,
		MinerBtcTotal:     0,
		MinerBtcRemaining: 0,
	}, 1_700_001_000)
	if !solEsc || partialDual {
		t.Fatalf("expected frozenVaultEscape with remaining==0 to set solEscape=true, partialDual=false; got sol=%v dual=%v", solEsc, partialDual)
	}

	// 2. WindDown (Phase 3) releases remaining staking BTC stream immediately even when nowSec <= streamEndTs / streamLastTs.
	dist, rem := projectStakingStreamWithActiveForPhase(1000, 4000, 100, 2000, 3000, 2000, 3)
	if dist != 5000 || rem != 0 {
		t.Fatalf("WindDown phase=3 expected full stream release (5000, 0), got (%d, %d)", dist, rem)
	}
	st := &onchain.WENMiningStakingStateAccount{
		TotalActiveStake:   100,
		StreamRemainingBtc: 1000,
		StreamLastTs:       2000,
		StreamEndTs:        5000,
	}
	pos := &onchain.WENMiningStakePositionAccount{ActiveStake: 50}
	if claimable := computeClaimableStakingBtcAtomsForPhase(st, pos, 2000, 3); claimable != 500 {
		t.Fatalf("WindDown phase=3 expected 500 pro-rata BTC atoms immediately, got %d", claimable)
	}

	// 3. Custody ClaimDests derives session PDA + owner destinations when ReturnToBudget == false.
	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	w, err := svc.CreateNativeWallet(ctx, "Parity Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.Operations = custody.AllMiningOperations()
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, custody.EffectiveDevnetProgramID()}
	pol.SOLCap = custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 500_000_000, MaxDailyRaw: 2_000_000_000}
	pol.Mining = &custody.MiningPolicy{
		Cluster:               "devnet",
		ProgramID:             custody.EffectiveDevnetProgramID(),
		LedgerID:              custody.EffectiveDevnetLedgerID(),
		ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
		MaxSOLPerRoundLamport: 500_000_000,
		MaxDailySOLLamports:   2_000_000_000,
		AutoClaim:             true,
	}
	if _, err := svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	revClaim, err := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: custody.MiningOpClaim,
		WENMining: &custody.WENMiningRequest{
			Cluster:     "devnet",
			RoundSlot:   42,
			EntriesMask: 0x03, // row 0 (session, returnToBudget=false -> 2 dests) + row 1 (direct -> 1 dest)
			ClaimDests: []custody.WENMiningClaimDest{
				{Row: 0, SessionRef: 77, ReturnToBudget: false},
				{Row: 1, SessionRef: 0},
			},
		},
	})
	if err != nil || revClaim.ID == "" {
		t.Fatalf("PrepareReview(Claim with ClaimDests) failed: %v", err)
	}

	// 4. ReclaimLp end-to-end engine dry-run & execution succeeds cleanly.
	eng, err := NewEngine(Config{DataDir: t.TempDir(), Custody: svc, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	lpRev, lpLed, err := eng.SubmitReclaimLp(ctx, ClaimRequest{
		WalletID:  w.ID,
		Cluster:   "devnet",
		RoundSlot: 42,
		Page:      0,
		EntryRow:  0,
		CreateATA: true,
	})
	if err != nil || lpRev.Operation != custody.MiningOpReclaimLp || lpLed == nil {
		t.Fatalf("SubmitReclaimLp failed: rev=%+v led=%+v err=%v", lpRev, lpLed, err)
	}

	// 5. Phase 0 bootstrap Portfolio VestingProgressPct starts at 0.0 (not 100.0).
	pf, err := eng.Portfolio(ctx, "devnet", w.ID)
	if err != nil {
		t.Fatalf("Portfolio: %v", err)
	}
	if pf.VestingProgressPct != 0 {
		t.Fatalf("expected Phase 0 VestingProgressPct == 0, got %.1f", pf.VestingProgressPct)
	}
}
