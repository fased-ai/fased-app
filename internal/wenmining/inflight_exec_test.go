package wenmining

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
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

func TestRecoveryReceiptAndPriceOverflow(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), FixtureMode: true}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ch, off := e.Subscribe()
	defer off()
	for i := 0; i < cap(ch); i++ {
		e.publish(MiningEvent{Event: "round.updated", Cluster: "devnet"})
	}
	for i := uint8(0); i < 5; i++ {
		e.recordEntry(ctx, "one", "devnet", 2339, 2, 0, i, 64+uint64(i), true, false, "commit", &i, "wide", 0.012, 0, 0, "", "batch", custody.LedgerBroadcast)
	}
	receipt := custody.LedgerEntry{WalletID: "one", Cluster: "devnet", TxSignature: "batch", Operation: custody.MiningOpCommit, State: custody.LedgerConfirmed}
	if err = e.applyMiningReceipts(ctx, "one", []custody.LedgerEntry{receipt}); err != nil {
		t.Fatal(err)
	}
	seen := false
	for len(ch) > 0 {
		ev := <-ch
		if ev.Event == "receipt.updated" || ev.Event == "mining.resync" {
			seen = true
		}
	}
	if !seen {
		t.Error("confirmed receipt wakeup lost behind full queue")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := <-ch; ok {
		t.Fatal("subscriber survived close")
	}
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	updates, cancel := e.Subscribe()
	defer cancel()
	if err = e.applyMiningReceipts(ctx, "one", []custody.LedgerEntry{receipt}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = e.db.QueryRow("SELECT count(*) FROM mining_entries WHERE wallet_id='one' AND status='confirmed'").Scan(&n); err != nil || n != 5 || len(updates) != 0 {
		t.Fatalf("replay changed confirmed legs or sent duplicate %d %d %v", n, len(updates), err)
	}
	rec := &MiningPriceRecorder{subs: make(map[chan marketdata.USDQuoteTick]struct{})}
	ticks, unsub := rec.Subscribe()
	for i := 1; i <= 70; i++ {
		rec.broadcastTick(marketdata.USDQuoteTick{QuoteAtMs: int64(i)})
	}
	var last int64
	for len(ticks) > 0 {
		last = (<-ticks).QuoteAtMs
	}
	if last != 70 {
		t.Errorf("stale display tick %d", last)
	}
	unsub()
	unsub()
	if _, ok := <-ticks; ok {
		t.Fatal("tick subscriber survived detach")
	}
}
