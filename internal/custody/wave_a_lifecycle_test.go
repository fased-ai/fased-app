package custody

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestWaveAWalletLifecycleFreezeRevealExemptionDrainingAndArchived(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	vaultW, err := svc.CreateNativeWallet(ctx, "Vault", RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet vault: %v", err)
	}
	extW, err := svc.CreateNativeWallet(ctx, "External Trader", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet external: %v", err)
	}
	mineW, err := svc.CreateNativeWallet(ctx, "Lifecycle Miner", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet mining: %v", err)
	}

	ops := append(AllMiningOperations(), "solana.nativeTransfer", "jupiter.swap")
	pol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 500,
		AutoConfirmManual: true,
		Operations:        ops,
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaToken2022, SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		Destinations:      []string{vaultW.Handle, extW.PublicKey},
		SOLCap: AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 500_000_000,
			MaxDailyRaw: 5_000_000_000,
		},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 500_000_000,
			MaxDailySOLLamports:   5_000_000_000,
			AutoClaim:             true,
		},
	}
	mineW, err = svc.UpdatePolicy(ctx, mineW.ID, pol, true, mineW.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	saltHex := hex.EncodeToString(make([]byte, 32))
	revealReq := PrepareReviewRequest{
		WalletID:    mineW.ID,
		Operation:   MiningOpReveal,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			Cluster:   "devnet",
			RoundSlot: 1200,
			Selection: 2,
			SaltHex:   saltHex,
		},
	}
	commitReq := PrepareReviewRequest{
		WalletID:    mineW.ID,
		Operation:   MiningOpCommit,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			Cluster:        "devnet",
			RoundSlot:      1200,
			Selection:      2,
			AmountLamports: 20_000_000,
			SaltHex:        saltHex,
		},
	}

	// 1. Frozen wallet STILL allows autonomous MiningOpReveal (prevents 10% forfeiture),
	// while denying new MiningOpCommit and outgoing transfers.
	mineW, err = svc.SetFreeze(ctx, mineW.ID, true, "incident lock", "owner")
	if err != nil {
		t.Fatalf("SetFreeze(true): %v", err)
	}
	if rev, pErr := svc.PrepareReview(ctx, revealReq); pErr != nil {
		t.Fatalf("expected MiningOpReveal allowed while frozen, got %v", pErr)
	} else {
		if !allowMiningAutonomousExecution(mineW, rev, "mining-engine") {
			t.Fatal("expected allowMiningAutonomousExecution=true for MiningOpReveal on frozen wallet")
		}
		if _, eErr := svc.ExecuteNativeReview(ctx, mineW.ID, rev.ID, "mining-engine"); eErr != nil {
			t.Fatalf("expected frozen auto-reveal execution to succeed, got %v", eErr)
		}
	}
	if _, cErr := svc.PrepareReview(ctx, commitReq); !errors.Is(cErr, ErrPolicyDenied) {
		t.Fatalf("expected MiningOpCommit denied while frozen, got %v", cErr)
	}
	if _, tErr := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    mineW.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vaultW.Handle,
		AmountHuman: "0.05",
	}); !errors.Is(tErr, ErrPolicyDenied) {
		t.Fatalf("expected transfer denied while frozen, got %v", tErr)
	}

	// Unfreeze cleanly before testing Draining -> Archived.
	mineW, err = svc.SetFreeze(ctx, mineW.ID, false, "", "owner")
	if err != nil {
		t.Fatalf("SetFreeze(false): %v", err)
	}

	// 2. Draining is policy-tightening (no confirmLoosen needed):
	// allows reveal, claim, and vault sweep, while denying commit, swap, and external transfer.
	drainPol := mineW.Policy
	drainPol.Draining = true
	if !IsPolicyTighterOrEqual(mineW.Policy, drainPol) {
		t.Fatal("expected setting Draining=true to satisfy IsPolicyTighterOrEqual")
	}
	mineW, err = svc.UpdatePolicy(ctx, mineW.ID, drainPol, false, mineW.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy draining: %v", err)
	}
	if _, rErr := svc.PrepareReview(ctx, revealReq); rErr != nil {
		t.Fatalf("expected MiningOpReveal allowed while draining, got %v", rErr)
	}
	if _, clErr := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    mineW.ID,
		Operation:   MiningOpClaim,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{Cluster: "devnet", RoundSlot: 1199},
	}); clErr != nil {
		t.Fatalf("expected MiningOpClaim allowed while draining, got %v", clErr)
	}
	if _, vErr := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    mineW.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vaultW.Handle,
		AmountHuman: "0.05",
	}); vErr != nil {
		t.Fatalf("expected vault sweep transfer allowed while draining, got %v", vErr)
	}
	if _, eErr := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    mineW.ID,
		Operation:   "solana.nativeTransfer",
		Destination: extW.PublicKey,
		AmountHuman: "0.05",
	}); !errors.Is(eErr, ErrPolicyDenied) || !strings.Contains(eErr.Error(), "draining") {
		t.Fatalf("expected non-vault transfer denied while draining, got %v", eErr)
	}
	if _, cErr := svc.PrepareReview(ctx, commitReq); !errors.Is(cErr, ErrPolicyDenied) || !strings.Contains(cErr.Error(), "draining") {
		t.Fatalf("expected MiningOpCommit denied while draining, got %v", cErr)
	}

	// 3. Draining -> Archived is tightening via IsPolicyTighterOrEqual; Archived denies ALL signing including reveal.
	archPol := mineW.Policy
	archPol.Archived = true
	if !IsPolicyTighterOrEqual(mineW.Policy, archPol) {
		t.Fatal("expected Draining -> Archived transition to satisfy IsPolicyTighterOrEqual")
	}
	mineW, err = svc.UpdatePolicy(ctx, mineW.ID, archPol, false, mineW.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy archived: %v", err)
	}
	if !mineW.Policy.Archived || mineW.Policy.Draining {
		t.Fatalf("expected Archived=true & Draining=false after archive, got %+v", mineW.Policy)
	}
	if _, rErr := svc.PrepareReview(ctx, revealReq); !errors.Is(rErr, ErrPolicyDenied) || !strings.Contains(rErr.Error(), "archived") {
		t.Fatalf("expected MiningOpReveal denied when archived, got %v", rErr)
	}
}
