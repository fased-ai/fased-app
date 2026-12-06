package wenmining

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestNormalizeSessionStrategyIDPreservesSavedAndPipeline(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want string
	}{
		{"strat-abc123", "strat-abc123"},
		{"pipeline:pipe-custom", "pipeline:pipe-custom"},
		{"  strat-77  ", "strat-77"},
		{"BULL", "trend-up"},
		{"unknown-id", "wide"},
	}
	for _, tc := range cases {
		if got := NormalizeSessionStrategyID(tc.in); got != tc.want {
			t.Fatalf("NormalizeSessionStrategyID(%q)=%q want %q", tc.in, got, tc.want)
		}
	}
}

func TestStakingOverviewPopulatesExactAtomStrings(t *testing.T) {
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

	ov, err := eng.StakingOverview(ctx, "devnet", "")
	if err != nil {
		t.Fatalf("StakingOverview: %v", err)
	}
	if ov.WalletSatAtoms == "" || ov.WalletBtcAtoms == "" {
		t.Fatalf("expected non-empty exact atom strings in StakingOverview, got %+v", ov)
	}
}

func TestIsFundRewardsRejectsZeroOrTruncatedPayload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	progID := onchain.FcodStakingDevnetProgramID
	fcodMint := onchain.FcodStakingDevnetMint
	pdas, err := onchain.DeriveFcodVaultPDAs(progID, fcodMint)
	if err != nil {
		t.Fatal(err)
	}
	zeroAmtData := onchain.Base58([]byte{onchain.FcodIxFundRewards, 0, 0, 0, 0, 0, 0, 0, 0})
	shortData := onchain.Base58([]byte{onchain.FcodIxFundRewards, 1})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var sig string
		if len(body.Params) > 0 {
			_ = json.Unmarshal(body.Params[0], &sig)
		}
		data := zeroAmtData
		if sig == "sigShort" {
			data = shortData
		}
		res := map[string]any{
			"transaction": map[string]any{
				"message": map[string]any{
					"instructions": []any{
						map[string]any{
							"programId": progID,
							"accounts":  []string{"11111111111111111111111111111111", pdas.VaultState},
							"data":      data,
						},
					},
				},
			},
			"meta": map[string]any{"err": nil},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	if eng.verifyFcodFundRewardsTx(ctx, "devnet", progID, pdas.VaultState, "sigZero") {
		t.Fatalf("expected zero-amount FundRewards instruction to be rejected")
	}
	if eng.verifyFcodFundRewardsTx(ctx, "devnet", progID, pdas.VaultState, "sigShort") {
		t.Fatalf("expected truncated FundRewards instruction to be rejected")
	}
}

func TestFcodStakeActionRejectsInvalidAmountAtoms(t *testing.T) {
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

	if _, _, err := eng.SubmitFcodStakeAction(ctx, "deposit", FcodStakeActionRequest{
		WalletID:    "w-1",
		Cluster:     "devnet",
		Amount:      1,
		AmountAtoms: "not-a-number",
	}); err == nil {
		t.Fatalf("expected invalid amountAtoms error")
	}
}

func TestSimulateStrategyCapAndNetSpendSatPer001SOL(t *testing.T) {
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

	sim, err := eng.SimulateStrategy(ctx, SimulateRequest{
		BucketsBps:  BuiltInPresetWeights["wide"],
		PerRoundSOL: 0.05,
		Limit:       1500,
	})
	if err != nil {
		t.Fatalf("SimulateStrategy: %v", err)
	}
	if sim.Rounds <= 0 {
		t.Fatalf("expected simulated rounds > 0, got %+v", sim)
	}
	netSpend := sim.TotalCommitted - (sim.TotalCommitted + sim.NetSOL)
	if netSpend > 1e-6 && sim.EstSat > 0 {
		wantSatPer := math.Round(((sim.EstSat/netSpend)*0.01)*1000) / 1000.0
		if math.Abs(sim.SatPer001SOL-wantSatPer) > 0.002 {
			t.Fatalf("SatPer001SOL=%v want net-spend based %v", sim.SatPer001SOL, wantSatPer)
		}
	}
}

func TestSessionRealizedDrawdownIsolatesFailedAndOtherStrategies(t *testing.T) {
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

	now := time.Now().Unix()
	sel := uint8(2)
	eng.recordEntry(ctx, "wal-iso", "devnet", 101, 0, 0, 0, 1, false, false, "commit", &sel, "strat-A", 1.0, 0, 0, "", "sig1", "confirmed")
	eng.recordEntry(ctx, "wal-iso", "devnet", 102, 0, 0, 0, 2, false, false, "commit", &sel, "strat-B", 5.0, 0, 0, "", "sig2", "confirmed")
	eng.recordEntry(ctx, "wal-iso", "devnet", 103, 0, 0, 0, 3, false, false, "commit", &sel, "strat-A", 2.0, 0, 0, "", "", "failed")

	dd, _, rounds := eng.sessionRealizedDrawdownSOL(ctx, "devnet", "wal-iso", SessionRecord{
		WalletID:   "wal-iso",
		Cluster:    "devnet",
		StrategyID: "strat-A",
		CreatedAt:  now - 60,
	}, 200)
	if rounds != 0 && dd > 1.5 {
		t.Fatalf("unexpected leakage of failed/other strategy commit into drawdown: dd=%v rounds=%d", dd, rounds)
	}
	// Record claim_sol and mark sol_claimed = 1 (matching live claim finalization) so slot 101 counts as settled
	eng.recordEntry(ctx, "wal-iso", "devnet", 101, 0, 0, 0, 1, true, false, "claim_sol", &sel, "strat-A", 0.5, 0, 0, "", "sig3", custody.LedgerConfirmed)
	_, _ = eng.db.ExecContext(ctx, `UPDATE mining_entries SET sol_claimed = 1 WHERE wallet_id = ? AND round_slot = 101 AND kind = 'commit'`, "wal-iso")
	dd2, _, r2 := eng.sessionRealizedDrawdownSOL(ctx, "devnet", "wal-iso", SessionRecord{
		WalletID:   "wal-iso",
		Cluster:    "devnet",
		StrategyID: "strat-A",
		CreatedAt:  now - 60,
	}, 200)
	if r2 != 1 || math.Abs(dd2-0.5) > 0.01 {
		t.Fatalf("expected isolated 1 settled round with 0.5 SOL drawdown, got dd=%v rounds=%d", dd2, r2)
	}
}

func TestCheckSavedStrategyScheduleGateCooldownDailyCapCadence(t *testing.T) {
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

	now := time.Now().UTC().Unix()
	sched := &StrategySchedule{
		EveryNthRound:      2,
		CooldownRounds:     2,
		MaxRoundsPerUtcDay: 2,
	}
	sess := SessionRecord{
		WalletID:      "wal-gate",
		Cluster:       "devnet",
		StrategyID:    "strat-gate",
		StartSlot:     100,
		LastRoundSlot: 100,
	}
	// Slot 101 blocked by cadence 1/2
	if ok, _ := eng.checkSavedStrategyScheduleGate(ctx, "wal-gate", "devnet", sess, "Gate", sched, 101, now); ok {
		t.Fatalf("expected slot 101 blocked by cadence")
	}
	// Slot 102 blocked by cooldown=2 (102-100 <= 2)
	if ok, _ := eng.checkSavedStrategyScheduleGate(ctx, "wal-gate", "devnet", sess, "Gate", sched, 102, now); ok {
		t.Fatalf("expected slot 102 blocked by cooldown")
	}
	// Slot 104 allowed (cadence (104-100)%2==0 and 104-100 > 2)
	if ok, reason := eng.checkSavedStrategyScheduleGate(ctx, "wal-gate", "devnet", sess, "Gate", sched, 104, now); !ok {
		t.Fatalf("expected slot 104 allowed, got blocked: %s", reason)
	}
	// Record 2 UTC today commits -> slot 106 blocked by daily cap
	sel := uint8(2)
	eng.recordEntry(ctx, "wal-gate", "devnet", 100, 0, 0, 0, 1, false, false, "commit", &sel, "strat-gate", 0.1, 0, 0, "", "s1", "confirmed")
	eng.recordEntry(ctx, "wal-gate", "devnet", 104, 0, 0, 0, 2, false, false, "commit", &sel, "strat-gate", 0.1, 0, 0, "", "s2", "confirmed")
	if ok, _ := eng.checkSavedStrategyScheduleGate(ctx, "wal-gate", "devnet", sess, "Gate", sched, 106, now); ok {
		t.Fatalf("expected slot 106 blocked by daily cap")
	}
}
