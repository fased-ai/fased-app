package custody

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func buildTestTriggerV1TxWithCoSigner(t *testing.T, ownerPK [32]byte, coSignerSig [64]byte) string {
	t.Helper()
	coPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	trigKey, err := onchain.Key(onchain.JupiterTriggerV1)
	if err != nil {
		t.Fatal(err)
	}
	solKey, err := onchain.Key(onchain.SOL)
	if err != nil {
		t.Fatal(err)
	}
	usdcKey, err := onchain.Key(onchain.USDC)
	if err != nil {
		t.Fatal(err)
	}
	var bh [32]byte
	bh[0] = 0x19
	bh[31] = 0x77

	ixData := make([]byte, 33)
	copy(ixData[:8], onchain.DiscJupiterTriggerInitOrder[:])
	binary.LittleEndian.PutUint64(ixData[8:16], 7)
	binary.LittleEndian.PutUint64(ixData[16:24], 100_000_000) // 0.1 SOL makingAmount (<= 0.25 SOL cap)
	binary.LittleEndian.PutUint64(ixData[24:32], 20_000_000)  // 20 USDC takingAmount

	msg := make([]byte, 0, 280)
	msg = append(msg, 2, 0, 3) // 2 required signers: [owner, coSigner], 3 readonly unsigned: [SOL, USDC, JupiterTriggerV1]
	msg = append(msg, 5)       // 5 accounts
	msg = append(msg, ownerPK[:]...)
	msg = append(msg, coPub...)
	msg = append(msg, solKey...)
	msg = append(msg, usdcKey...)
	msg = append(msg, trigKey...)
	msg = append(msg, bh[:]...)
	msg = append(msg, 1) // 1 instruction
	msg = append(msg, 4, 4, 0, 1, 2, 3, byte(len(ixData)))
	msg = append(msg, ixData...)

	pkt := make([]byte, 0, 1+2*64+len(msg))
	pkt = append(pkt, 2)
	pkt = append(pkt, make([]byte, 64)...) // slot 0: wallet signs
	pkt = append(pkt, coSignerSig[:]...)   // slot 1: pre-signed co-signer
	pkt = append(pkt, msg...)
	return base64.StdEncoding.EncodeToString(pkt)
}

func TestSprint1BCoSignerPreservationAndSimPreviewOutputDecimals(t *testing.T) {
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

	w, err := svc.CreateNativeWallet(ctx, "Trigger Trader", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.ApprovalMode = ApprovalBoundedAuto
	pol.AllowAnySwapToken = true
	pol.MaxDailyUSD = 1000
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap", "jupiter.triggerV1"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	pol.SOLCap.MaxPerTxRaw = 2_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Multi-signer preservation: slot 1 co-signer signature MUST survive PrepareReview + SignPreparedPacket.
	_, ownerPK, err := ValidateSolanaPublicAddress(w.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var coSig [64]byte
	for i := range coSig {
		coSig[i] = byte(0x30 + (i % 50))
	}
	rawTrigB64 := buildTestTriggerV1TxWithCoSigner(t, ownerPK, coSig)
	trigRev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:            w.ID,
		Operation:           "jupiter.triggerV1",
		Mint:                onchain.SOL,
		OutputMint:          onchain.USDC,
		Decimals:            9,
		OutputDecimals:      6,
		AmountHuman:         "0.25",
		EstimatedUSD:        50,
		RawUnsignedTxBase64: rawTrigB64,
	})
	if err != nil {
		t.Fatalf("PrepareReview jupiter.triggerV1: %v", err)
	}
	if !trigRev.HasExternalRawTx {
		t.Fatal("expected HasExternalRawTx=true on external trigger review")
	}
	unsignedPkt, err := base64.StdEncoding.DecodeString(trigRev.UnsignedTxBase64)
	if err != nil || len(unsignedPkt) < 1+128 {
		t.Fatalf("unexpected unsigned packet: len=%d err=%v", len(unsignedPkt), err)
	}
	if unsignedPkt[0] != 2 || !bytes.Equal(unsignedPkt[1+64:1+128], coSig[:]) {
		t.Fatalf("co-signer signature was corrupted in prepared UnsignedTxBase64")
	}
	msgBytes, _ := base64.StdEncoding.DecodeString(trigRev.UnsignedMsgBase64)
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signedPkt, _ := SignPreparedPacket(unsignedPkt, msgBytes, priv)
	if signedPkt[0] != 2 {
		t.Fatalf("expected signed packet to keep 2 signature slots, got %d", signedPkt[0])
	}
	if !ed25519.Verify(priv.Public().(ed25519.PublicKey), msgBytes, signedPkt[1:65]) {
		t.Fatal("slot 0 signature failed Ed25519 verification")
	}
	if !bytes.Equal(signedPkt[65:129], coSig[:]) {
		t.Fatal("slot 1 co-signer signature was NOT preserved by SignPreparedPacket")
	}

	// 2. SimPreview output decimals: SOL (9 dec) -> USDC (6 dec) must format 150_000_000 as +150, NOT +0.15!
	sim := buildReviewSimPreview(
		"jupiter.swap",
		"JUP-SWAP",
		onchain.SOL,
		onchain.USDC,
		"1",
		150_000_000,
		148_500_000,
		9,
		6,
		150,
		5_000,
		[]string{SolanaComputeBudget, SolanaJupiterV6Program},
		true,
		"",
		false,
		false,
		nil,
	)
	foundUSDCOut := false
	for _, bc := range sim.Deltas {
		if bc.Direction == "in" && bc.Mint == onchain.USDC {
			foundUSDCOut = true
			if bc.AmountHuman != "+150" && bc.AmountHuman != "150" {
				t.Fatalf("expected USDC output AmountHuman=150 (6 decimals), got %q", bc.AmountHuman)
			}
		}
	}
	if !foundUSDCOut {
		t.Fatalf("expected incoming USDC balance change in SimPreview, got %+v", sim.Deltas)
	}
}

func TestSprint1BUSDCapsWeeklyLossFailClosedAndBridgeVaultGuard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	trader, err := svc.CreateNativeWallet(ctx, "USD Cap Trader", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	vault, err := svc.CreateNativeWallet(ctx, "Strict Vault", RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	extPub, _, _ := ed25519.GenerateKey(rand.Reader)
	extAddr := Base58Encode(extPub)

	// Vault MUST reject AllowBridgeDeposit to unallowlisted external address.
	vPol := vault.Policy
	vPol.Operations = []string{"solana.nativeTransfer"}
	vPol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	vPol.SOLCap.MaxPerTxRaw = 1_000_000_000
	vPol.SOLCap.MaxDailyRaw = 2_000_000_000
	vault, err = svc.UpdatePolicy(ctx, vault.ID, vPol, true, vault.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:           vault.ID,
		Operation:          "solana.nativeTransfer",
		Destination:        extAddr,
		AmountHuman:        "0.1",
		AllowBridgeDeposit: true,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected Vault AllowBridgeDeposit to fail allowlist, got %v", err)
	}

	for _, invalid := range []float64{0.0000001, 1e18, -1} {
		bad := trader.Policy
		bad.MaxDailyUSD = invalid
		if _, e := svc.UpdatePolicy(ctx, trader.ID, bad, true, trader.Policy.PolicyHash, "owner"); e == nil {
			t.Fatalf("accepted unrepresentable daily cap %g", invalid)
		}
	}
	// Configure trader with MaxDailyUSD=100, DailyLossCapUSD=80, MaxWeeklyUSD=120, AutoConfirmManual=true, AutoApproveMaxUSD=50.
	pol := trader.Policy
	pol.ApprovalMode = ApprovalBoundedAuto
	pol.AutoConfirmManual = true
	pol.AutoApproveMaxUSD = 50
	pol.AllowAnySwapToken = true
	pol.MaxDailyUSD = 100
	pol.DailyLossCapUSD = 80
	pol.MaxWeeklyUSD = 120
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram}
	pol.Destinations = []string{extAddr}
	pol.SOLCap.MaxPerTxRaw = 5_000_000_000
	pol.SOLCap.MaxDailyRaw = 20_000_000_000
	trader, err = svc.UpdatePolicy(ctx, trader.ID, pol, true, trader.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// AllowInteractiveAutoExecution MUST reject AllowBridgeDeposit=true, jupiter.triggerV1, HasExternalRawTx, and EstimatedUSD=0.
	bridgeRev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:           trader.ID,
		Operation:          "solana.nativeTransfer",
		Destination:        extAddr,
		AmountHuman:        "0.05",
		AllowBridgeDeposit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if AllowInteractiveAutoExecution(trader, bridgeRev, "owner") {
		t.Fatal("AllowInteractiveAutoExecution MUST return false when AllowBridgeDeposit=true")
	}

	// External unpriced SPL token (EstimatedUSD == 0) MUST FAIL CLOSED when USD caps are configured!
	zeroUSDRev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.splTransferChecked",
		Destination:   extAddr,
		Mint:          "XsbEhLAtcf6HdfpFZ5xEMdqW8nfAvcsP5bdudRLJzJp",
		Decimals:      8,
		AmountHuman:   "1",
		CreateDestATA: true,
	})
	if err != nil {
		t.Fatalf("PrepareReview external unpriced SPL: %v", err)
	}
	if AllowInteractiveAutoExecution(trader, zeroUSDRev, "owner") {
		t.Fatal("AllowInteractiveAutoExecution MUST return false when EstimatedUSD==0 on outgoing op")
	}
	if _, err := svc.ExecuteNativeReview(ctx, trader.ID, zeroUSDRev.ID, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected fail-closed ErrPolicyDenied for EstimatedUSD==0 external SPL under USD caps, got %v", err)
	}

	// Cumulative DailyLossCapUSD=80: Day 1 send 50 USDC (ok), then 35 USDC (total 85 > 80 -> rejected!).
	usdc1, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.splTransferChecked",
		Destination:   extAddr,
		Mint:          onchain.USDC,
		Decimals:      6,
		AmountHuman:   "50",
		CreateDestATA: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, trader.ID, usdc1.ID, "owner"); err != nil {
		t.Fatalf("expected Day 1 50 USDC tx to succeed, got %v", err)
	}
	usdc2, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.splTransferChecked",
		Destination:   extAddr,
		Mint:          onchain.USDC,
		Decimals:      6,
		AmountHuman:   "35",
		CreateDestATA: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, trader.ID, usdc2.ID, "owner"); !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "daily loss cap") {
		t.Fatalf("expected cumulative daily loss cap rejection, got %v", err)
	}

	// Rolling 7-day MaxWeeklyUSD=120: Advance clock +24h to Day 2, send 75 USDC -> 50 + 75 = 125 > 120 -> rejected!
	now = now.Add(24 * time.Hour)
	usdcDay2, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:      trader.ID,
		Operation:     "solana.splTransferChecked",
		Destination:   extAddr,
		Mint:          onchain.USDC,
		Decimals:      6,
		AmountHuman:   "75",
		CreateDestATA: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, trader.ID, usdcDay2.ID, "owner"); !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "7-day USD cap") {
		t.Fatalf("expected rolling 7-day MaxWeeklyUSD rejection, got %v", err)
	}
}

type noopRPCTransport struct{}

func (noopRPCTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body bytes.Buffer
	if r.Body != nil {
		_, _ = body.ReadFrom(r.Body)
	}
	if strings.Contains(body.String(), `"getGenesisHash"`) {
		respBody := `{"jsonrpc":"2.0","result":"5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d","id":1}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       ioNopCloser(strings.NewReader(respBody)),
		}, nil
	}
	return nil, errors.New("unexpected upstream RPC call")
}

type readCloser struct{ *strings.Reader }

func (readCloser) Close() error { return nil }

func ioNopCloser(r *strings.Reader) readCloser { return readCloser{r} }

func TestSprint1BSignerMainnetLock(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	dir := t.TempDir()
	svc, err := NewService(Config{
		DataDir:             dir,
		FixtureMode:         false,
		FastKDF:             true,
		RequireOwnerAuth:    true,
		AllowMainnetCustody: false,
		RPCTransport:        noopRPCTransport{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "Mainnet Wallet", RoleTrading, OfficialMainnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	pol := w.Policy
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	pol.Destinations = []string{w.PublicKey}
	pol.SOLCap.MaxPerTxRaw = 1_000_000_000
	pol.SOLCap.MaxDailyRaw = 2_000_000_000
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	_, err = svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: w.PublicKey,
		AmountHuman: "0.01",
	})
	if !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "--allow-mainnet-custody") {
		t.Fatalf("expected signer-side Mainnet lock ErrPolicyDenied, got %v", err)
	}
}

func TestSprint1BSocketOwnerAuthBatchEvacuateExportTriggerAndSovereign(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	dir := t.TempDir()
	svc, err := NewService(Config{
		DataDir:          dir,
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	const ownerPass = "Sprint1B-Owner-Pass!2026"
	if err := svc.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatal(err)
	}

	appSock, err := StartSocketServerAt(svc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appSock.Close(context.Background()) })

	ownerSock, err := StartOwnerSocketServerAt(svc, filepath.Join(dir, "owner.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ownerSock.Close(context.Background()) })

	appClient, err := NewSocketClient(appSock.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	ownerClient, err := NewSocketClient(ownerSock.SocketPath())
	if err != nil {
		t.Fatal(err)
	}

	w1, err := svc.CreateNativeWallet(ctx, "Hot 1", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := svc.CreateNativeWallet(ctx, "Hot 2", RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	vault, err := svc.CreateNativeWallet(ctx, "Cold Vault", RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	for _, w := range []*WalletPublic{&w1, &w2} {
		pol := w.Policy
		pol.ApprovalMode = ApprovalBoundedAuto
		pol.AutoApproveMaxUSD = 100
		pol.AllowAnySwapToken = true
		pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap", "jupiter.triggerV1"}
		pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
		pol.SOLCap.MaxPerTxRaw = 2_000_000_000
		pol.SOLCap.MaxDailyRaw = 10_000_000_000
		updated, uErr := svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
		if uErr != nil {
			t.Fatal(uErr)
		}
		conns := updated.Connections
		conns.AllowTradeBots = true
		conns.SkillGrants = []SkillGrant{{
			SkillID:          "trigger-grant-1",
			Actions:          []string{"jupiter.swap"},
			MaxPerTxUSD:      50,
			ScheduledAllowed: true,
		}}
		updated, uErr = svc.UpdateConnections(ctx, w.ID, conns, "owner")
		if uErr != nil {
			t.Fatal(uErr)
		}
		*w = updated
	}

	// 1. P0 #6: public owner socket excludes raw export even with a valid proof & rejects mismatched wallet!
	badKeyProof, _, err := svc.AuthorizeOwnerAction(ctx, ownerPass, "backup", w2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := ownerClient.do(WithOwnerProof(ctx, badKeyProof), "POST", "/v1/owner/export-raw-key", map[string]any{"walletId": w1.ID, "acknowledgeCustodyReduction": true}, nil); err == nil {
		t.Fatalf("expected export-raw-key wallet mismatch rejection, got %v", err)
	}
	goodKeyProof, _, err := svc.AuthorizeOwnerAction(ctx, ownerPass, "backup", w1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := ownerClient.do(WithOwnerProof(ctx, goodKeyProof), "POST", "/v1/owner/export-raw-key", map[string]any{"walletId": w1.ID, "acknowledgeCustodyReduction": true}, nil); err == nil {
		t.Fatal("public socket exposed raw export")
	}
	// 2. P0 #4 + PR S1a: execute-batch MUST be manifest-bound (unbound wildcard rejected), authorizes
	//    the exact registered [r1, r2] batch-consolidate reviews, and NEVER authorizes normal "owner" or extra reviews!
	r1, err := appClient.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w1.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountHuman: "0.05",
	})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := appClient.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w2.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountHuman: "0.05",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Unbound execute-batch proof MUST be rejected!
	unboundBatchProof, _, err := svc.AuthorizeOwnerAction(ctx, ownerPass, "execute-batch", "*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appClient.ExecuteNativeReview(WithOwnerProof(ctx, unboundBatchProof), w1.ID, r1.ID, "batch-consolidate"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected unbound execute-batch proof rejected, got %v", err)
	}
	manifestDigest, err := appClient.RegisterBatchManifest(ctx, "batch-consolidate", []BatchManifestItem{
		{WalletID: w1.ID, ReviewID: r1.ID, Operation: r1.Operation, TxDigest: r1.TxDigest},
		{WalletID: w2.ID, ReviewID: r2.ID, Operation: r2.Operation, TxDigest: r2.TxDigest},
	})
	if err != nil {
		t.Fatalf("RegisterBatchManifest: %v", err)
	}
	batchProof, _, err := svc.AuthorizeOwnerActionBound(ctx, ownerPass, "execute-batch", "*", manifestDigest)
	if err != nil {
		t.Fatal(err)
	}
	batchCtx := WithOwnerProof(ctx, batchProof)
	// Normal "owner" actor with execute-batch proof MUST BE REJECTED!
	if _, err := appClient.ExecuteNativeReview(batchCtx, w1.ID, r1.ID, "owner"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected execute-batch proof rejected for normal manual actor, got %v", err)
	}
	if _, err := appClient.ExecuteNativeReview(batchCtx, w1.ID, r1.ID, "batch-consolidate"); err != nil {
		t.Fatalf("expected batch-consolidate on w1 to succeed, got %v", err)
	}
	if _, err := appClient.ExecuteNativeReview(batchCtx, w2.ID, r2.ID, "batch-consolidate"); err != nil {
		t.Fatalf("expected batch-consolidate on w2 with manifest-bound execute-batch proof to succeed, got %v", err)
	}
	// Proof is exhausted once all manifest items are consumed: an extra un-manifested review MUST fail!
	r3, err := appClient.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w1.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountHuman: "0.05",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appClient.ExecuteNativeReview(batchCtx, w1.ID, r3.ID, "batch-consolidate"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected exhausted manifest-bound execute-batch proof rejected on extra review, got %v", err)
	}

	// Retired flags must not grant a transfer exemption, even to an owned vault.
	if _, err := appClient.PrepareReview(ctx, PrepareReviewRequest{WalletID: w1.ID, Operation: "solana.nativeTransfer", Destination: vault.PublicKey, AmountHuman: "0.05", PanicEvacuate: true}); err == nil {
		t.Fatal("retired evacuation flag accepted")
	}

	// 4. P0 #4: unfreeze-cluster reusable proof unfreezes both w1 and w2 with actor="owner-cluster".
	if _, err := appClient.SetFreeze(ctx, w1.ID, true, "cluster freeze", "owner-cluster"); err != nil {
		t.Fatal(err)
	}
	if _, err := appClient.SetFreeze(ctx, w2.ID, true, "cluster freeze", "owner-cluster"); err != nil {
		t.Fatal(err)
	}
	unfreezeProof, _, err := svc.AuthorizeOwnerAction(ctx, ownerPass, "unfreeze-cluster", "*")
	if err != nil {
		t.Fatal(err)
	}
	unfreezeCtx := WithOwnerProof(ctx, unfreezeProof)
	if _, err := appClient.SetFreeze(unfreezeCtx, w1.ID, false, "cluster unfreeze", "owner-cluster"); err != nil {
		t.Fatalf("expected cluster unfreeze on w1 to succeed, got %v", err)
	}
	if _, err := appClient.SetFreeze(unfreezeCtx, w2.ID, false, "cluster unfreeze", "owner-cluster"); err != nil {
		t.Fatalf("expected cluster unfreeze on w2 to succeed, got %v", err)
	}

	// 5. P0 #5 + PR S1a: trigger-order proof MUST be digest-bound to trigRev.TxDigest!
	_, w1PK, _ := ValidateSolanaPublicAddress(w1.PublicKey)
	var dummyCoSig [64]byte
	trigTx := buildTestTriggerV1TxWithCoSigner(t, w1PK, dummyCoSig)
	trigRev, err := appClient.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:            w1.ID,
		Operation:           "jupiter.triggerV1",
		Mint:                onchain.SOL,
		OutputMint:          onchain.USDC,
		Decimals:            9,
		AmountHuman:         "0.1",
		EstimatedUSD:        20,
		RawUnsignedTxBase64: trigTx,
	})
	if err != nil {
		t.Fatal(err)
	}
	unboundTrigProof, _, err := svc.AuthorizeOwnerAction(ctx, ownerPass, "trigger-order", w1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appClient.ExecuteNativeReview(WithOwnerProof(ctx, unboundTrigProof), w1.ID, trigRev.ID, "owner:jupiter-trigger-v1-create"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected unbound trigger-order proof rejected, got %v", err)
	}
	trigProof, _, err := svc.AuthorizeOwnerActionBound(ctx, ownerPass, "trigger-order", w1.ID, trigRev.TxDigest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appClient.ExecuteNativeReview(WithOwnerProof(ctx, trigProof), w1.ID, trigRev.ID, "owner:jupiter-trigger-v1-create"); err != nil {
		t.Fatalf("expected jupiter.triggerV1 create with bound trigger-order proof to succeed, got %v", err)
	}

	// 6. P0 #5: sovereign-trigger:<id> executes bounded-auto jupiter.swap without owner proof!
	bh := Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})
	poolPub, _, _ := ed25519.GenerateKey(rand.Reader)
	srcATA, _ := onchain.TokenAccount(w1.PublicKey, onchain.SOL)
	dstATA, _ := onchain.TokenAccount(w1.PublicKey, onchain.USDC)
	routeData := make([]byte, 39)
	copy(routeData[:8], []byte{187, 100, 250, 204, 49, 196, 175, 20})
	binary.LittleEndian.PutUint64(routeData[8:], 100_000_000)
	binary.LittleEndian.PutUint64(routeData[16:], 20_000_000)
	binary.LittleEndian.PutUint16(routeData[24:], 50)
	binary.LittleEndian.PutUint32(routeData[30:], 1)
	swapQuote := &onchain.Quote{
		Version:        onchain.Version,
		Owner:          w1.PublicKey,
		InputMint:      onchain.SOL,
		OutputMint:     onchain.USDC,
		Amount:         "100000000", // 0.1 SOL
		Output:         "20000000",  // 20 USDC <= $100 AutoApproveMaxUSD
		MinimumOutput:  "19900000",
		SlippageBPS:    50,
		MaxFeeLamports: 100_000,
		FeeLamports:    5000,
		Blockhash:      bh,
		Instructions: []onchain.Instruction{{
			ProgramID: SolanaJupiterV6Program,
			Accounts: []onchain.Meta{
				{Pubkey: w1.PublicKey, IsSigner: true, IsWritable: true},
				{Pubkey: srcATA, IsWritable: true},
				{Pubkey: dstATA, IsWritable: true},
				{Pubkey: onchain.SOL},
				{Pubkey: onchain.USDC},
				{Pubkey: SolanaTokenProgram},
				{Pubkey: SolanaTokenProgram},
				{Pubkey: SolanaJupiterV6Program},
				{Pubkey: onchain.EventAuthority},
				{Pubkey: SolanaJupiterV6Program},
				{Pubkey: Base58Encode(poolPub), IsWritable: true},
			},
			Data: base64.StdEncoding.EncodeToString(routeData),
		}},
	}

	sovRev, err := appClient.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     w1.ID,
		Operation:    "jupiter.swap",
		Mint:         onchain.SOL,
		OutputMint:   onchain.USDC,
		Decimals:     9,
		IsBotOrAuto:  true,
		JupiterQuote: swapQuote,
	})
	if err != nil {
		t.Fatalf("PrepareReview ungranted sovereign-trigger swap: %v", err)
	}
	if _, err := appClient.ExecuteNativeReview(ctx, w1.ID, sovRev.ID, "sovereign-trigger:trig-123"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected ungranted sovereign-trigger swap without owner proof to fail, got %v", err)
	}

	sovGrantedRev, err := appClient.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     w1.ID,
		Operation:    "jupiter.swap",
		Mint:         onchain.SOL,
		OutputMint:   onchain.USDC,
		Decimals:     9,
		IsBotOrAuto:  true,
		SkillGrantID: "trigger-grant-1",
		JupiterQuote: swapQuote,
	})
	if err != nil {
		t.Fatalf("PrepareReview granted sovereign-trigger swap: %v", err)
	}
	led, err := appClient.ExecuteNativeReview(ctx, w1.ID, sovGrantedRev.ID, "sovereign-trigger:trig-123")
	if err != nil || led.State != LedgerConfirmed {
		t.Fatalf("expected granted sovereign-trigger bounded-auto swap to succeed without owner proof, got state=%s err=%v", led.State, err)
	}

	// Raw export stays unavailable even on the owner socket.
	rawOutPath := filepath.Join(t.TempDir(), "raw-export.json")
	if err := ownerClient.do(ctx, "POST", "/v1/owner/export-raw", map[string]any{"walletId": w1.ID, "outputPath": rawOutPath, "acknowledgeCustodyReduction": true}, nil); err == nil {
		t.Fatalf("expected owner.sock ExportRawKeypairFile without owner proof to fail with ErrOwnerAuthRequired, got %v", err)
	}
	rawProof, _, err := svc.AuthorizeOwnerAction(ctx, ownerPass, "backup", w1.ID)
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction export-raw-key: %v", err)
	}
	if err := ownerClient.do(WithOwnerProof(ctx, rawProof), "POST", "/v1/owner/export-raw", map[string]any{"walletId": w1.ID, "outputPath": rawOutPath, "acknowledgeCustodyReduction": true}, nil); err == nil {
		t.Fatal("proof granted raw export")
	}
}

func TestPublicScopeNoRetiredOwnerAction(t *testing.T) {
	for _, action := range []string{"panic-evacuate", "export-raw-key"} {
		if act, _ := NormalizeOwnerScope(action, "fixture"); act != "" {
			t.Errorf("retired owner action still available: %s", action)
		}
	}
}

func TestUSDLimitPrecision(t *testing.T) {
	for _, tc := range []struct {
		v    float64
		want uint64
	}{{0, 0}, {0.000001, 1}, {1.000001, 1000001}, {25.123456, 25123456}, {0.0000001, 1}, {1.0000001, 1000001}} {
		got, e := usdMicros(tc.v, true)
		if e != nil || got != tc.want {
			t.Errorf("estimate %v got %d %v", tc.v, got, e)
		}
	}
	for _, v := range []float64{1e-7, 1e18, -1, math.NaN(), math.Inf(1)} {
		for _, p := range []WalletPolicy{{MaxDailyUSD: v}, {DailyLossCapUSD: v}, {MaxWeeklyUSD: v}} {
			if _, e := policyMicros(p); e == nil {
				t.Errorf("accepted invalid cap %v", v)
			}
		}
	}
}

func TestPass2USDPriceFreshness(t *testing.T) {
	now := time.Unix(1800000000, 0)
	rt := &rpcRuntime{}
	rt.recordSOLPrice(100, now)
	if rt.cachedSOLPrice(now) != 100 {
		t.Fatal("current price missing")
	}
	for _, at := range []time.Time{now.Add(-time.Second), now.Add(solPriceCacheTTL)} {
		if rt.cachedSOLPrice(at) != 0 {
			t.Error("accepted expired or future-dated valuation")
		}
	}
}
