package wenmining

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type blockingExecuteCustody struct {
	*custody.Service
	entered chan struct{}
	release chan struct{}
}

func (b *blockingExecuteCustody) ExecuteNativeReview(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
	close(b.entered)
	select {
	case <-b.release:
	case <-ctx.Done():
		return custody.LedgerEntry{}, ctx.Err()
	}
	return b.Service.ExecuteNativeReview(ctx, walletID, reviewID, actor)
}

func TestEngineHasInFlightExecutionTracksSelfKeeperAndReviews(t *testing.T) {
	t.Parallel()

	var nilEng *Engine
	if nilEng.HasInFlightExecution() {
		t.Fatal("nil Engine should report HasInFlightExecution() == false")
	}

	dir := t.TempDir()
	cs, err := custody.NewService(custody.Config{DataDir: dir, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	w, err := cs.CreateNativeWallet(t.Context(), "InFlightMining", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := custody.WalletPolicy{
		Role:         custody.RoleMining,
		ApprovalMode: custody.ApprovalBoundedAuto,
		Operations:   custody.AllMiningOperations(),
		Programs:     []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap:       custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 200_000_000, MaxDailyRaw: 500_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 200_000_000,
			MaxDailySOLLamports:   500_000_000,
		},
	}
	if _, err := cs.UpdatePolicy(t.Context(), w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	stub := &blockingExecuteCustody{
		Service: cs,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	eng, err := NewEngine(Config{
		DataDir:     dir,
		Custody:     stub,
		FixtureMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	if eng.HasInFlightExecution() {
		t.Fatal("expected HasInFlightExecution() == false initially")
	}

	doneTrack := eng.trackInFlightTx()
	if !eng.HasInFlightExecution() {
		t.Fatal("expected HasInFlightExecution() == true inside trackInFlightTx()")
	}
	doneTrack()
	if eng.HasInFlightExecution() {
		t.Fatal("expected HasInFlightExecution() == false after release")
	}

	saltHex := hex.EncodeToString(make([]byte, 32))
	sel := uint8(2)
	eng.recordEntry(t.Context(), w.ID, "devnet", 88, 0, 0, 0, 1, false, false, "commit", &sel, "wide", 0.02, 0, 0, saltHex, "sig_commit", custody.LedgerConfirmed)

	errCh := make(chan error, 1)
	go func() {
		_, _, revealErr := eng.SubmitReveal(t.Context(), RevealRequest{
			WalletID:   w.ID,
			Cluster:    "devnet",
			RoundSlot:  88,
			ShardID:    0,
			Page:       0,
			EntryRow:   0,
			Selection:  sel,
			SaltHex:    saltHex,
			Autonomous: true,
		})
		errCh <- revealErr
	}()

	select {
	case <-stub.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ExecuteNativeReview entry")
	}
	if !eng.HasInFlightExecution() {
		close(stub.release)
		t.Fatal("expected HasInFlightExecution() == true while SubmitReveal/executeNativeReview is active")
	}
	close(stub.release)
	if revealErr := <-errCh; revealErr != nil {
		t.Fatalf("SubmitReveal failed: %v", revealErr)
	}
	if eng.HasInFlightExecution() {
		t.Fatal("expected HasInFlightExecution() == false after SubmitReveal completes")
	}
}
