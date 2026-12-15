package custody

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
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
	usdcKey, err := onchain.Key(onchain.USDC)
	if err != nil {
		t.Fatal(err)
	}
	solKey, err := onchain.Key(onchain.SOL)
	if err != nil {
		t.Fatal(err)
	}
	var bh [32]byte
	bh[0] = 0x22
	bh[31] = 0x88

	ixData := make([]byte, 40)
	copy(ixData[:8], onchain.DiscJupiterRecurringOpenDCAV2[:])
	binary.LittleEndian.PutUint64(ixData[8:16], 1)
	binary.LittleEndian.PutUint64(ixData[16:24], 50_000_000) // 50 USDC total
	binary.LittleEndian.PutUint64(ixData[24:32], 10_000_000) // 10 USDC/cycle
	binary.LittleEndian.PutUint64(ixData[32:40], 3600)       // 1h interval

	msg := make([]byte, 0, 220)
	msg = append(msg, 1, 0, 3) // 1 required signer: owner, 3 readonly unsigned: [USDC, SOL, JupiterRecurringV1]
	msg = append(msg, 4)       // 4 accounts
	msg = append(msg, ownerPK[:]...)
	msg = append(msg, usdcKey...)
	msg = append(msg, solKey...)
	msg = append(msg, recKey...)
	msg = append(msg, bh[:]...)
	msg = append(msg, 1) // 1 instruction
	msg = append(msg, 3, 3, 0, 1, 2, byte(len(ixData)))
	msg = append(msg, ixData...)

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

	// Bounded-auto Trading wallet with AutoConfirmManual allows interactive 1-click owner execution
	// strictly within caps, while rejecting over-cap, non-owner actors, and manual_review wallets.
	if !AllowInteractiveAutoExecution(w, rev, "owner:jupiter-recurring-v1-create") {
		t.Fatal("expected AllowInteractiveAutoExecution=true for bounded-auto Trading wallet within caps")
	}
	if AllowInteractiveAutoExecution(w, rev, "trade-bot") {
		t.Fatal("AllowInteractiveAutoExecution MUST reject non-owner actor for jupiter.recurringV1")
	}
	overCapRev := rev
	overCapRev.EstimatedUSD = w.Policy.AutoApproveMaxUSD + 1
	if AllowInteractiveAutoExecution(w, overCapRev, "owner:jupiter-recurring-v1-create") {
		t.Fatal("AllowInteractiveAutoExecution MUST reject jupiter.recurringV1 exceeding AutoApproveMaxUSD")
	}
	manualW := w
	manualW.Policy.ApprovalMode = ApprovalManualReview
	manualW.Policy.AutoConfirmManual = false
	if AllowInteractiveAutoExecution(manualW, rev, "owner:jupiter-recurring-v1-create") {
		t.Fatal("AllowInteractiveAutoExecution MUST reject manual_review wallet for jupiter.recurringV1")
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
