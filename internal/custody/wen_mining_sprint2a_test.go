package custody

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestMiningSessionEnforcesMaxDailySolCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "Session Cap Miner", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap: AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 500_000_000, // 0.5 SOL general wallet cap
			MaxDailyRaw: 500_000_000,
		},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   100_000_000, // Tighter 0.10 SOL mining daily cap!
		},
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// Opening a session with 0.20 SOL (below 0.50 SOL wallet cap, above 0.10 SOL mining daily cap) MUST be denied!
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpSession,
		WENMining: &WENMiningRequest{
			Cluster:        "devnet",
			SessionAction:  "open",
			SessionRef:     1,
			AmountLamports: 200_000_000,
			MaxEntry:       50_000_000,
			MaxTurnover:    200_000_000,
			FirstSlot:      1,
			LastSlot:       10,
			ExpiresAt:      2_000_000_000,
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when session open exceeds mPol.MaxDailySOLLamports, got %v", err)
	}

	// Opening a session with 0.05 SOL (within both caps) MUST succeed!
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpSession,
		WENMining: &WENMiningRequest{
			Cluster:        "devnet",
			SessionAction:  "open",
			SessionRef:     2,
			AmountLamports: 50_000_000,
			MaxEntry:       50_000_000,
			MaxTurnover:    50_000_000,
			FirstSlot:      1,
			LastSlot:       10,
			ExpiresAt:      2_000_000_000,
		},
	}); err != nil {
		t.Fatalf("expected in-cap session open to succeed, got %v", err)
	}
}

func TestFcodCustodyOpsRequireEnvConfigAndOwnerAuth(t *testing.T) {
	// Uses t.Setenv, so intentionally NOT t.Parallel().
	ctx := context.Background()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "FCOD Miner", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap:            AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 500_000_000, MaxDailyRaw: 500_000_000},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   500_000_000,
		},
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// 1. Mainnet without env config -> MUST fail closed with ErrPolicyDenied.
	t.Setenv("FASED_FCOD_MAINNET_ENABLED", "")
	t.Setenv("FASED_FCOD_DEVNET_STAKING_PROGRAM_ID", "")
	t.Setenv("FASED_FCOD_STAKING_PROGRAM_ID", "")
	t.Setenv("FASED_FCOD_DEVNET_MINT", "")
	t.Setenv("FASED_FCOD_MINT", "")
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpFcodDeposit,
		WENMining: &WENMiningRequest{Cluster: "mainnet-beta", FcodAmountAtoms: 1_000_000_000},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied without Mainnet FCOD config, got %v", err)
	}

	// 1b. Devnet without fcodProg in wallet Policy.Programs -> MUST fail closed with ErrPolicyDenied.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpFcodDeposit,
		WENMining: &WENMiningRequest{Cluster: "devnet", FcodAmountAtoms: 1_000_000_000},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when fcodProg is absent from Policy.Programs, got %v", err)
	}

	// Allowlist pinned Devnet FCOD program in wallet policy.
	pol.Programs = append(pol.Programs, onchain.FcodStakingDevnetProgramID)
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(add devnet fcodProg): %v", err)
	}
	if revDef, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpFcodDeposit,
		WENMining: &WENMiningRequest{Cluster: "devnet", FcodAmountAtoms: 1_000_000_000},
	}); err != nil || len(revDef.Programs) == 0 || revDef.Programs[len(revDef.Programs)-1] != onchain.FcodStakingDevnetProgramID {
		t.Fatalf("expected pinned Devnet FCOD defaults (%s), got rev=%+v err=%v", onchain.FcodStakingDevnetProgramID, revDef, err)
	}

	// 2. With valid Devnet FCOD vault env config -> owner PrepareReview succeeds once allowlisted, autonomous actor denied!
	progPub, _, _ := ed25519.GenerateKey(rand.Reader)
	mintPub, _, _ := ed25519.GenerateKey(rand.Reader)
	fcodProg := Base58Encode(progPub)
	fcodMint := Base58Encode(mintPub)
	t.Setenv("FASED_FCOD_DEVNET_STAKING_PROGRAM_ID", fcodProg)
	t.Setenv("FASED_FCOD_DEVNET_MINT", fcodMint)
	pol.Programs = append(pol.Programs, fcodProg)
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(add custom fcodProg): %v", err)
	}

	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpFcodDeposit,
		WENMining: &WENMiningRequest{Cluster: "devnet", FcodProgramID: fcodProg, FcodMint: fcodMint, FcodAmountAtoms: 2_000_000_000, FcodMinOutAtoms: 1_900_000_000},
	})
	if err != nil {
		t.Fatalf("expected owner FCOD deposit review to succeed, got %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "task:autonomous-bot"); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected autonomous FCOD deposit execution to be rejected with ErrRoleDenied, got %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "owner"); err != nil {
		t.Fatalf("expected owner FCOD deposit execution to succeed, got %v", err)
	}
}

func TestResolveOutputDecimalsWENSATAndBTC(t *testing.T) {
	t.Parallel()
	cases := []struct {
		mint string
		want uint8
	}{
		{"9GYRUQfTjz68Fuab7Mt1r9F8NT7YpV7qKyARw66RRwUE", 9},
		{onchain.WENMiningDevnetQAMint, 9},
		{onchain.SOL, 9},
		{onchain.USDC, 6},
		{"cbbtcf3aa214zXHbiAZQwf4122FBYbraNdFqgw4iMij", 8},
		{"2bBh5wMSYniLm8jpH9JtR4sxw4BCx7Q2q2AkX2FmGsd9", 8},
		{onchain.WENMiningDevnetQABTCMint, 8},
	}
	for _, tc := range cases {
		if got := resolveOutputDecimals(tc.mint, 0, 0); got != tc.want {
			t.Fatalf("resolveOutputDecimals(%s) = %d, want %d", tc.mint, got, tc.want)
		}
	}
}
