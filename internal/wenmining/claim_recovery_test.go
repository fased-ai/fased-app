package wenmining

import (
	"context"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestExplicitQAMint2734(t *testing.T) {
	t.Setenv("FASED_WEN_DEVNET_PROGRAM_ID", onchain.WENMiningDevnetQAProgramID)
	t.Setenv("FASED_WEN_DEVNET_LEDGER_ID", onchain.WENMiningDevnetQALedgerID)
	e := &Engine{}
	b := e.resolveClusterBinding(t.Context(), "devnet")
	if b.ProgramID != onchain.WENMiningDevnetQAProgramID || b.LedgerID != onchain.WENMiningDevnetQALedgerID || b.BTCMint != onchain.WENMiningDevnetQABTCMint {
		t.Fatal("QA override mixed in a different BTC mint")
	}
	if e.resolveClusterBinding(t.Context(), "mainnet-beta").Enabled {
		t.Fatal("Devnet override enabled mainnet")
	}
}

func TestUnconfirmedReward2734(t *testing.T) {
	for _, outcome := range []string{custody.LedgerConfirmed, custody.LedgerFailed} {
		t.Run(outcome, func(t *testing.T) { checkRewardOutcome(t, outcome) })
	}
}
func checkRewardOutcome(t *testing.T, outcome string) {
	ctx, cs, e, w := setupWave1MiningTestHarness(t, nil)
	mock := &wave1FaultCustody{Service: cs, onExec: func(ctx context.Context, wid, review, actor string) (custody.LedgerEntry, error) {
		return custody.LedgerEntry{WalletID: wid, Cluster: "devnet", TxSignature: "pending2734", State: custody.LedgerUnknown, Operation: custody.MiningOpClaimSatBatch}, nil
	}}
	e.custody = mock
	for i := uint8(0); i < 3; i++ {
		e.recordEntry(ctx, w.ID, "devnet", 2734, 0, 0, i, 1+uint64(i), true, false, "commit", &i, "wide", .01, 0, 0, "", "commit2734", custody.LedgerConfirmed)
	}
	_, entry, err := e.SubmitClaim(ctx, ClaimRequest{WalletID: w.ID, Cluster: "devnet", RoundSlot: 2734, Asset: "sat", Batch: true, EntriesMask: 7, Autonomous: true, preClaimItems: []ClaimableRoundItem{
		{RoundSlot: 2734, EntryRow: 0, SatAtoms: 12, VestedAtoms: 12},
		{RoundSlot: 2734, EntryRow: 1, SatAtoms: 12, VestedAtoms: 6, IsBootstrap: true},
		// At the local vesting boundary the block can still be one second
		// early. Even a confirmed transfer cannot prove this row is paid.
		{RoundSlot: 2734, EntryRow: 2, SatAtoms: 12, VestedAtoms: 12, IsBootstrap: true},
	}})
	if err != nil || entry == nil || entry.State != custody.LedgerUnknown {
		t.Fatalf("unknown claim: %v, %v", entry, err)
	}
	check := func(want int) {
		t.Helper()
		var n int
		if err := e.db.QueryRow("SELECT sum(sat_claimed << entry_row) FROM mining_entries WHERE kind='commit'").Scan(&n); err != nil || n != want {
			t.Fatalf("claimed mask %d, want %d: %v", n, want, err)
		}
	}
	check(0)
	if pending, err := e.pendingSettlement(ctx, "devnet", w.ID); err != nil || !pending {
		t.Fatalf("missing pending guard %v", err)
	}
	if pending, err := e.pendingSettlement(ctx, "devnet", "another"); err != nil || pending {
		t.Fatalf("blocked another wallet %v", err)
	}
	if !awaitingConfirmation(entry) {
		t.Fatal("would continue to another claim")
	}
	if result := e.sweepMiningWallet(ctx, "devnet", w, e.now().Unix(), walletSweepResult{}); result.lastErr != "" || result.pendingClaims < 1 || len(mock.recordedCreate) != 1 {
		t.Fatalf("should wait without retry: %+v", result)
	}

	entry.State = outcome
	if err = e.applyMiningReceipts(ctx, w.ID, []custody.LedgerEntry{*entry}); err != nil {
		t.Fatal(err)
	}
	if outcome == custody.LedgerConfirmed {
		check(1)
	} else {
		check(0)
	}
	if pending, err := e.pendingSettlement(ctx, "devnet", w.ID); err != nil || pending {
		t.Fatalf("failed to release pending guard %v", err)
	}
	history, err := e.ListEntriesForCluster(ctx, "devnet", w.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range history {
		if r.Kind == "claim_sat" && r.AutoClaim && r.Status == outcome {
			return
		}
	}
	t.Fatal("missing automatic claim outcome")
}
