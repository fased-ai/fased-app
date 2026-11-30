package wenmining

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestAtomicMultiRangeCommitDryRunAndStepUpExecuteRecordsAll5Legs(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cust, err := custody.NewService(custody.Config{
		DataDir:     filepath.Join(dir, "custody"),
		FixtureMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cust.Close()

	w, err := cust.CreateNativeWallet(ctx, "Atomic Miner", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=test")
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.ApprovalMode = custody.ApprovalSemiAuto
	pol.Operations = custody.AllMiningOperations()
	pol.Programs = []string{
		custody.SolanaSystemProgram,
		custody.SolanaComputeBudget,
		custody.SolanaTokenProgram,
		custody.SolanaATAProgram,
		onchain.WENMiningDevnetProgramID,
	}
	pol.SOLCap = custody.AssetCap{
		Asset:       "solana:native",
		Symbol:      "SOL",
		Decimals:    9,
		MaxPerTxRaw: 500_000_000,
		MaxDailyRaw: 5_000_000_000,
	}
	pol.Mining = &custody.MiningPolicy{
		Cluster:               "devnet",
		ProgramID:             onchain.WENMiningDevnetProgramID,
		LedgerID:              onchain.WENMiningDevnetLedgerID,
		ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
		MaxSOLPerRoundLamport: 500_000_000,
		MaxDailySOLLamports:   5_000_000_000,
		AutoClaim:             true,
	}
	if _, err := cust.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		DataDir:     filepath.Join(dir, "mining"),
		Custody:     cust,
		FixtureMode: true,
		Now:         func() time.Time { return time.Unix(1796066400, 0) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Even when a caller sends Selection: 0 alongside a 5-bucket Wide curve,
	// computeCommitLegs must split into 5 legs (0.01 SOL each) and pack them into 1 atomic tx!
	selZero := uint8(0)
	weights := [5]uint16{2000, 2000, 2000, 2000, 2000}
	req := CommitRequest{
		WalletID:      w.ID,
		Cluster:       "devnet",
		AmountSOL:     0.05,
		Selection:     &selZero,
		StrategyID:    "wide",
		BucketWeights: &weights,
		DryRunPreview: true,
	}
	rev, _, err := eng.SubmitCommit(ctx, req)
	if err != nil {
		t.Fatalf("DryRunPreview multi-range SubmitCommit failed: %v", err)
	}
	if rev.AmountRaw != 50_000_000 {
		t.Fatalf("expected combined atomic review amount 50000000, got %d", rev.AmountRaw)
	}

	// Execute that single review (simulating 1 owner password confirmation).
	execReq := req
	execReq.DryRunPreview = false
	execReq.ReviewID = rev.ID
	_, led, err := eng.SubmitCommit(ctx, execReq)
	if err != nil || led == nil || led.TxSignature == "" {
		t.Fatalf("step-up execute failed: led=%+v err=%v", led, err)
	}

	// Verify all 5 range entries (A..E) were recorded with distinct nonces & revealable salts!
	var cnt int
	if err := eng.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT selection) FROM mining_entries WHERE wallet_id = ? AND kind = 'commit' AND salt_hex != ''`, w.ID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 5 {
		t.Fatalf("expected 5 distinct range entries recorded with salts for Self-Keeper reveal, got %d", cnt)
	}
}
