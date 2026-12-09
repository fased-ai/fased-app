package custody

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func buildTestRecurringV1Tx(t *testing.T, ownerPK [32]byte) string {
	t.Helper()
	_, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	recKey, err := onchain.Key(onchain.JupiterRecurringV1)
	if err != nil {
		t.Fatal(err)
	}
	var bh [32]byte
	bh[0] = 0x22
	bh[31] = 0x88

	msg := make([]byte, 0, 160)
	msg = append(msg, 1, 0, 1) // 1 required signer: owner, 1 readonly unsigned: JupiterRecurringV1
	msg = append(msg, 2)       // 2 accounts
	msg = append(msg, ownerPK[:]...)
	msg = append(msg, recKey...)
	msg = append(msg, bh[:]...)
	msg = append(msg, 1) // 1 instruction
	msg = append(msg, 1, 1, 0, 4, 0x01, 0x02, 0x03, 0x04)

	pkt := make([]byte, 0, 1+64+len(msg))
	pkt = append(pkt, 1)
	pkt = append(pkt, make([]byte, 64)...)
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt)
}

func TestJupiterRecurringV1CustodyAndAutoConfirmGuard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "Recurring Trader", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.ApprovalMode = ApprovalBoundedAuto
	pol.AllowAnySwapToken = true
	pol.AutoConfirmManual = true
	pol.AutoApproveMaxUSD = 1000
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	pol.SOLCap.MaxPerTxRaw = 2_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	pol.MaxDailyUSD = 5000
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	_, ownerPK, err := ValidateSolanaPublicAddress(w.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	rawRecTx := buildTestRecurringV1Tx(t, ownerPK)

	// Bots/auto MUST be denied jupiter.recurringV1.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:            w.ID,
		Operation:           "jupiter.recurringV1",
		Mint:                onchain.USDC,
		OutputMint:          onchain.SOL,
		AmountHuman:         "50",
		EstimatedUSD:        50,
		IsBotOrAuto:         true,
		RawUnsignedTxBase64: rawRecTx,
	}); err == nil {
		t.Fatal("expected IsBotOrAuto jupiter.recurringV1 PrepareReview to be denied")
	}

	// Owner manual PrepareReview inherits jupiter.swap permission cleanly.
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:            w.ID,
		Operation:           "jupiter.recurringV1",
		Mint:                onchain.USDC,
		OutputMint:          onchain.SOL,
		AmountHuman:         "50",
		EstimatedUSD:        50,
		RawUnsignedTxBase64: rawRecTx,
	})
	if err != nil {
		t.Fatalf("PrepareReview jupiter.recurringV1: %v", err)
	}
	if rev.Destination != onchain.JupiterRecurringV1 || !rev.HasExternalRawTx {
		t.Fatalf("unexpected recurring review metadata: %+v", rev)
	}

	// AllowInteractiveAutoExecution MUST always reject jupiter.recurringV1.
	if AllowInteractiveAutoExecution(w, rev, "owner") {
		t.Fatal("AllowInteractiveAutoExecution MUST return false for jupiter.recurringV1")
	}

	// Execution succeeds for owner:jupiter-recurring-v1-create.
	led, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "owner:jupiter-recurring-v1-create")
	if err != nil {
		t.Fatalf("ExecuteNativeReview recurringV1: %v", err)
	}
	if led.Operation != "jupiter.recurringV1" || led.TxSignature == "" {
		t.Fatalf("unexpected ledger entry: %+v", led)
	}
}
