package custody

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mockSolanaRPCTransport(genesis string, blockhashB58 string, balance uint64, failBroadcast bool) http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = genesis
		case "getBalance":
			res = map[string]any{"value": balance}
		case "getLatestBlockhash":
			res = map[string]any{"value": map[string]any{"blockhash": blockhashB58}}
		case "simulateTransaction":
			res = map[string]any{"value": map[string]any{"err": nil}}
		case "sendTransaction":
			if failBroadcast {
				return nil, errors.New("rpc timeout")
			}
			res = "5xMockSig11111111111111111111111111111111111"
		case "getSignatureStatuses":
			res = map[string]any{"value": []any{map[string]any{"confirmationStatus": "finalized", "err": nil}}}
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})
}

func TestCustodyPoliciesRolesAtomicCapsRecoveryAndHardwareSigning(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	bh := Base58Encode(make([]byte, 32))
	bh = Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})

	svc, err := NewService(Config{
		DataDir:             tmpDir,
		FastKDF:             true,
		AllowMainnetCustody: true,
		RPCTransport:        mockSolanaRPCTransport(SolanaMainnetGenesis, bh, 5_000_000_000, false),
		Now:                 func() time.Time { return time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// 1. Socket server boots & responds.
	sockSrv, err := StartSocketServer(svc)
	if err != nil {
		t.Fatalf("StartSocketServer: %v", err)
	}
	t.Cleanup(func() { _ = sockSrv.Close(context.Background()) })
	if !ProbeSocket(ctx, tmpDir) {
		t.Fatalf("expected app.sock ProbeSocket=true")
	}

	// 2. Create native agent wallet + vault wallet -> pinned to mainnet-beta from genesis, fail-closed baseline, zero raw key in projection.
	agentW, err := svc.CreateNativeWallet(ctx, "Trading Bot", RoleAgent, "https://mainnet.helius-rpc.com/?api-key=secret123")
	if err != nil {
		t.Fatalf("CreateNativeWallet(agent): %v", err)
	}
	if agentW.RPC.Cluster != "mainnet-beta" || agentW.RPC.Host != "https://mainnet.helius-rpc.com" || strings.Contains(fmt.Sprintf("%+v", agentW), "secret123") {
		t.Fatalf("RPC sanitization/genesis pinning failed: %+v", agentW.RPC)
	}
	vaultW, err := svc.CreateNativeWallet(ctx, "Treasury Vault", RoleVault, "https://mainnet.helius-rpc.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(vault): %v", err)
	}

	// 3. Vault NEVER allows autonomous connections or loosening out of manual_review.
	if _, err := svc.UpdateConnections(ctx, vaultW.ID, WalletConnections{AgentIDs: []string{"op"}, AllowTradeBots: true}, "owner"); !errors.Is(err, ErrRoleDenied) {
		t.Fatalf("expected ErrRoleDenied binding vault to bots/agents, got %v", err)
	}

	// 4. Fail-closed baseline refuses transfers before explicit policy approval.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    agentW.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vaultW.Handle,
		AmountHuman: "0.1",
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected fail-closed baseline ErrPolicyDenied, got %v", err)
	}

	// 5. Expanding policy without confirmLoosen fails; with confirmLoosen + matching PolicyHash succeeds.
	expanded := agentW.Policy
	expanded.ApprovalMode = ApprovalBoundedAuto
	expanded.Operations = []string{"solana.nativeTransfer"}
	expanded.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	expanded.Destinations = []string{vaultW.Handle}
	expanded.SOLCap.MaxPerTxRaw = 500_000_000   // 0.5 SOL
	expanded.SOLCap.MaxDailyRaw = 1_000_000_000 // 1.0 SOL

	if _, err := svc.UpdatePolicy(ctx, agentW.ID, expanded, false, "", "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected loosen without confirmation rejected, got %v", err)
	}
	agentW, err = svc.UpdatePolicy(ctx, agentW.ID, expanded, true, agentW.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(loosen): %v", err)
	}

	// Tightening works WITHOUT confirmLoosen.
	tighter := agentW.Policy
	tighter.SOLCap.MaxPerTxRaw = 300_000_000 // 0.3 SOL
	agentW, err = svc.UpdatePolicy(ctx, agentW.ID, tighter, false, "", "owner")
	if err != nil || agentW.Policy.SOLCap.MaxPerTxRaw != 300_000_000 {
		t.Fatalf("UpdatePolicy(tighten) failed: %+v err=%v", agentW.Policy, err)
	}

	// 6. Connections binding & deterministic ResolveWallet contract.
	agentW, err = svc.UpdateConnections(ctx, agentW.ID, WalletConnections{
		AgentIDs:           []string{"operator"},
		AllowTradeBots:     true,
		AllowTradeManual:   true,
		DefaultAgentWallet: true,
	}, "owner")
	if err != nil {
		t.Fatalf("UpdateConnections(agent): %v", err)
	}
	resolved, err := svc.ResolveWallet(ctx, WalletSelector{AgentID: "operator", IsAutonomous: true})
	if err != nil || resolved.ID != agentW.ID {
		t.Fatalf("ResolveWallet failed: %+v err=%v", resolved, err)
	}

	// 7. Prepare + Execute native transfer tracks daily cap atomically.
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    agentW.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vaultW.Handle,
		AmountHuman: "0.25",
		IsBotOrAuto: true,
	})
	if err != nil || rev.AmountRaw != 250_000_000 {
		t.Fatalf("PrepareReview failed: %+v err=%v", rev, err)
	}
	entry, err := svc.ExecuteNativeReview(ctx, agentW.ID, rev.ID, "bot")
	if err != nil || entry.TxSignature == "" {
		t.Fatalf("ExecuteNativeReview failed: %+v err=%v", entry, err)
	}
	after, _ := svc.GetWallet(ctx, agentW.ID)
	if after.DailyReservedLamports != 250_005_000 {
		t.Fatalf("expected 250005000 reserved lamports before reconciliation, got %d", after.DailyReservedLamports)
	}
	reconciled, err := svc.ReconcileLedgerEntry(ctx, agentW.ID, entry.ID)
	if err != nil || reconciled.State != LedgerConfirmed {
		t.Fatalf("ReconcileLedgerEntry failed: %+v err=%v", reconciled, err)
	}
	afterRec, _ := svc.GetWallet(ctx, agentW.ID)
	if afterRec.DailySpentLamports != 250_005_000 || afterRec.DailyReservedLamports != 0 {
		t.Fatalf("expected spent=250005000 reserved=0 after reconcile, got spent=%d res=%d", afterRec.DailySpentLamports, afterRec.DailyReservedLamports)
	}

	// 8. RPC cluster mismatch rejected cleanly.
	_, _, _, mismatchErr := VerifyAndPinRPC(ctx, mockSolanaRPCTransport(SolanaDevnetGenesis, bh, 0, false), "https://api.devnet.solana.com", "", SolanaMainnetGenesis, false)
	if mismatchErr == nil {
		t.Fatalf("expected RPC genesis mismatch error when swapping mainnet wallet to devnet")
	}

	// 9. Hardware wallet attachment + role restriction (vault-only) + byte-for-byte tamper check.
	hwPub, hwPriv, _ := ed25519.GenerateKey(rand.Reader)
	hwPubB58 := Base58Encode(hwPub)
	for _, forbiddenRole := range []string{RoleMining, RoleTrading, RoleAgent} {
		if _, err := svc.AttachExternalWallet(ctx, CustodyHardware, "Bad "+forbiddenRole, forbiddenRole, hwPubB58, "https://mainnet.helius-rpc.com"); err == nil {
			t.Fatalf("expected AttachExternalWallet to reject hardware role %q", forbiddenRole)
		}
	}
	hwW, err := svc.AttachExternalWallet(ctx, CustodyHardware, "Ledger Vault", RoleVault, hwPubB58, "https://mainnet.helius-rpc.com")
	if err != nil {
		t.Fatalf("AttachExternalWallet: %v", err)
	}
	hwPol := hwW.Policy
	hwPol.Operations = []string{"solana.nativeTransfer"}
	hwPol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	hwPol.Destinations = []string{agentW.PublicKey}
	hwPol.SOLCap.MaxPerTxRaw = 500_000_000
	hwPol.SOLCap.MaxDailyRaw = 1_000_000_000
	hwW, err = svc.UpdatePolicy(ctx, hwW.ID, hwPol, true, hwW.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(hw): %v", err)
	}
	hwRev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    hwW.ID,
		Operation:   "solana.nativeTransfer",
		Destination: agentW.PublicKey,
		AmountHuman: "0.2",
	})
	if err != nil {
		t.Fatalf("PrepareReview(hw): %v", err)
	}
	msgBytes, _ := base64.StdEncoding.DecodeString(hwRev.UnsignedMsgBase64)
	tamperedMsg := append([]byte(nil), msgBytes...)
	tamperedMsg[len(tamperedMsg)-1] ^= 0xff
	tamperedTx, _ := SignLegacyMessage(tamperedMsg, hwPriv)
	if _, err := svc.SubmitHardwareSignedReview(ctx, hwW.ID, hwRev.ID, base64.StdEncoding.EncodeToString(tamperedTx), "ledger"); !errors.Is(err, ErrTxTampered) {
		t.Fatalf("expected ErrTxTampered on altered hardware tx, got %v", err)
	}
	validTx, _ := SignLegacyMessage(msgBytes, hwPriv)
	hwEntry, err := svc.SubmitHardwareSignedReview(ctx, hwW.ID, hwRev.ID, base64.StdEncoding.EncodeToString(validTx), "ledger")
	if err != nil || hwEntry.State != LedgerBroadcast {
		t.Fatalf("SubmitHardwareSignedReview failed: %+v err=%v", hwEntry, err)
	}

	// 10. Encrypted recovery export/import.
	archive, fp, err := svc.ExportEncryptedRecovery(ctx, agentW.ID, "recover-pass-123", "owner")
	if err != nil || fp == "" || strings.Contains(string(archive), "private") {
		t.Fatalf("ExportEncryptedRecovery failed: err=%v fp=%q", err, fp)
	}
}

type staticKEKSource struct{ key []byte }

func (k staticKEKSource) Key(_ context.Context, _ string, _ bool) ([]byte, error) {
	return append([]byte(nil), k.key...), nil
}

func TestCustodyHardeningSSRFWitnessKDFSimAuditAndFile(t *testing.T) {
	ctx := t.Context()

	// 1. SSRF private/RFC1918/CGNAT/link-local/loopback IP rejection.
	for _, blocked := range []string{"169.254.169.254", "10.0.0.1", "192.168.1.5", "100.64.0.10", "127.0.0.1"} {
		ip := netip.MustParseAddr(blocked)
		if netguard.IsPublicUnicastIP(ip) {
			t.Fatalf("expected IsPublicUnicastIP(%s)=false", blocked)
		}
		if blocked != "127.0.0.1" {
			if _, _, err := ValidateSolanaRPCURL("https://" + blocked); err == nil {
				t.Fatalf("expected ValidateSolanaRPCURL(%s) rejected", blocked)
			}
		}
	}
	if !netguard.IsPublicUnicastIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatalf("expected public IP 8.8.8.8 admitted")
	}

	// 2. Witness RPC genesis mismatch & slot skew > 250 rejected.
	skewedTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		isWitness := strings.Contains(r.URL.Host, "api.mainnet-beta.solana.com")
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = SolanaMainnetGenesis
		case "getSlot":
			if isWitness {
				res = uint64(1000)
			} else {
				res = uint64(1400) // skew = 400 > 250
			}
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})
	if _, _, _, err := VerifyAndPinRPC(ctx, skewedTransport, "https://custom-rpc.example.com", "", "", false); err == nil || !strings.Contains(err.Error(), "diverged from witness") {
		t.Fatalf("expected witness slot divergence error, got %v", err)
	}

	// 3. Argon2id KDF DoS bounds, 12-char min recovery passphrase, simulation failure block,
	//    hash-chained audit tamper detection, and O_NOFOLLOW symlink rejection.
	tmpDir := t.TempDir()
	bh := Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})
	failSimTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = SolanaMainnetGenesis
		case "getSlot":
			res = uint64(500)
		case "getLatestBlockhash":
			res = map[string]any{"value": map[string]any{"blockhash": bh}}
		case "simulateTransaction":
			res = map[string]any{"value": map[string]any{"err": "InsufficientFundsForFee"}}
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})
	svc, err := NewService(Config{DataDir: tmpDir, FastKDF: true, AllowMainnetCustody: true, RPCTransport: failSimTransport})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "SimGuard", RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	if _, _, err := svc.ExportEncryptedRecovery(ctx, w.ID, "short-11ch", "owner"); err == nil {
		t.Fatalf("expected 12-char min recovery passphrase rejection")
	}
	dosPkg, _ := json.Marshal(RecoveryPackage{
		Version: 1, Format: recoveryFormat, PublicKey: w.PublicKey, KDF: "argon2id",
		KDFTime: 99, KDFMemory: 512000, KDFThreads: 16, Salt: make([]byte, 16), Nonce: make([]byte, 12), Ciphertext: []byte{1, 2, 3},
	})
	if _, err := svc.ImportEncryptedRecovery(ctx, dosPkg, "twelve-chars-pass", "dos", RoleTrading, "https://api.mainnet-beta.solana.com"); err == nil || !strings.Contains(err.Error(), "bounds") {
		t.Fatalf("expected Argon2id KDF bounds rejection, got %v", err)
	}

	destPub, _, _ := ed25519.GenerateKey(rand.Reader)
	pol := w.Policy
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	pol.Destinations = []string{Base58Encode(destPub)}
	pol.SOLCap.MaxPerTxRaw = 500_000_000
	pol.SOLCap.MaxDailyRaw = 1_000_000_000
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "solana.nativeTransfer", Destination: Base58Encode(destPub), AmountHuman: "0.1",
	})
	if err != nil {
		t.Fatalf("PrepareReview: %v", err)
	}
	if rev.SimulationOK {
		t.Fatalf("expected SimulationOK=false on failed simulation")
	}
	if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ExecuteNativeReview hard block on failed simulation, got %v", err)
	}

	// File import rejects symlinks & broad permissions.
	kpTarget := filepath.Join(tmpDir, "real-key.json")
	_ = os.WriteFile(kpTarget, []byte("[]"), 0o644)
	if _, err := svc.ImportSolanaKeypairFile(ctx, kpTarget, "badperm", RoleTrading, "https://api.mainnet-beta.solana.com"); err == nil {
		t.Fatalf("expected broad 0644 keypair import rejected")
	}
	kpLink := filepath.Join(tmpDir, "link-key.json")
	_ = os.Symlink(kpTarget, kpLink)
	if _, err := svc.ImportSolanaKeypairFile(ctx, kpLink, "sym", RoleTrading, "https://api.mainnet-beta.solana.com"); err == nil {
		t.Fatalf("expected symlink keypair import rejected via O_NOFOLLOW")
	}

	// Hash-chained audit log detects tampering.
	cnt, err := svc.VerifyAuditChain(ctx)
	if err != nil || cnt < 2 {
		t.Fatalf("VerifyAuditChain failed before tamper: cnt=%d err=%v", cnt, err)
	}
	if _, err := svc.db.ExecContext(ctx, `UPDATE audit_log SET payload_json = replace(payload_json, 'Created', 'Tampered')`); err != nil {
		t.Fatalf("tamper SQL: %v", err)
	}
	if _, err := svc.VerifyAuditChain(ctx); err == nil {
		t.Fatalf("expected VerifyAuditChain to detect row tampering")
	}
}

func TestCustodyKEKSocketIsolationSPLAndJupiterV0(t *testing.T) {
	ctx := t.Context()
	tmpDir := t.TempDir()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)

	// 1. OS Keychain KEK wrapping seals master key into .sealed & removes bare master key.
	svc, err := NewService(Config{
		DataDir:      tmpDir,
		FixtureMode:  true,
		FastKDF:      true,
		RequireOSKEK: true,
		KEKSource:    staticKEKSource{key: kek},
	})
	if err != nil {
		t.Fatalf("NewService with KEK: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	if _, err := os.Stat(filepath.Join(svc.Dir(), sealedMasterKeyName)); err != nil {
		t.Fatalf("expected sealed master key: %v", err)
	}
	if _, err := os.Stat(filepath.Join(svc.Dir(), masterKeyName)); !os.IsNotExist(err) {
		t.Fatalf("expected bare master key absent when sealed, got err=%v", err)
	}

	// 2. Socket server with SO_PEERCRED UID verification + SocketClient round-trip + SPL TransferChecked + Jupiter v0 ALT.
	sockPath := filepath.Join(tmpDir, "isolated.sock")
	srv, err := StartSocketServerAt(svc, sockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close(context.Background()) })

	client, err := NewSocketClient(sockPath)
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	sec, err := client.SecurityStatus(ctx)
	if err != nil || !sec.ProcessIsolated || sec.KEKProtection != KEKOSKeychain {
		t.Fatalf("unexpected socket SecurityStatus: %+v err=%v", sec, err)
	}

	mintPub, _, _ := ed25519.GenerateKey(rand.Reader)
	mintAddr := Base58Encode(mintPub)
	destPub, _, _ := ed25519.GenerateKey(rand.Reader)
	destAddr := Base58Encode(destPub)

	w, err := client.CreateNativeWallet(ctx, "Desk Hot", RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("Socket CreateNativeWallet: %v", err)
	}
	pol := w.Policy
	pol.Operations = []string{"solana.splTransferChecked", "jupiter.swap"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	pol.Destinations = []string{destAddr}
	pol.SOLCap.MaxPerTxRaw = 100_000_000
	pol.SOLCap.MaxDailyRaw = 500_000_000
	pol.MaxSlippageBps = 100
	pol.TokenCaps = []AssetCap{{
		Asset: "solana:spl:" + mintAddr, Mint: mintAddr, Symbol: "USDC", Decimals: 6,
		MaxPerTxRaw: 50_000_000, MaxDailyRaw: 100_000_000,
	}}
	w, err = client.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("Socket UpdatePolicy: %v", err)
	}

	// SPL TransferChecked over socket.
	splRev, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "solana.splTransferChecked", Destination: destAddr,
		Mint: mintAddr, Decimals: 6, AmountHuman: "12.5", CreateDestATA: true,
	})
	if err != nil || splRev.AmountRaw != 12_500_000 || splRev.Symbol != "USDC" {
		t.Fatalf("SPL PrepareReview failed: %+v err=%v", splRev, err)
	}
	splEntry, err := client.ExecuteNativeReview(ctx, w.ID, splRev.ID, "owner")
	if err != nil || splEntry.State != LedgerConfirmed {
		t.Fatalf("SPL ExecuteNativeReview failed: %+v err=%v", splEntry, err)
	}

	// Jupiter v0 ALT swap message verification & slippage block.
	bh := Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})
	altPub, _, _ := ed25519.GenerateKey(rand.Reader)
	poolPub, _, _ := ed25519.GenerateKey(rand.Reader)
	srcATA, _ := onchain.TokenAccount(w.PublicKey, onchain.SOL)
	dstATA, _ := onchain.TokenAccount(w.PublicKey, mintAddr)
	swapData := make([]byte, 39)
	copy(swapData[:8], []byte{187, 100, 250, 204, 49, 196, 175, 20}) // onchain routeV2 discriminator
	binary.LittleEndian.PutUint64(swapData[8:], 20_000_000)
	binary.LittleEndian.PutUint64(swapData[16:], 1_000_000)
	binary.LittleEndian.PutUint16(swapData[24:], 50)
	binary.LittleEndian.PutUint32(swapData[30:], 1)
	quote := onchain.Quote{
		Version:        onchain.Version,
		Owner:          w.PublicKey,
		InputMint:      onchain.SOL,
		OutputMint:     mintAddr,
		Amount:         "20000000",
		Output:         "1000000",
		MinimumOutput:  "990000",
		SlippageBPS:    50,
		MaxFeeLamports: 100_000,
		FeeLamports:    5000,
		Blockhash:      bh,
		AddressLookupTables: []onchain.AddressLookupTable{{
			AccountKey: Base58Encode(altPub),
			Addresses:  []string{Base58Encode(poolPub)},
		}},
		Instructions: []onchain.Instruction{{
			ProgramID: SolanaJupiterV6Program,
			Accounts: []onchain.Meta{
				{Pubkey: w.PublicKey, IsSigner: true, IsWritable: true},
				{Pubkey: srcATA, IsWritable: true},
				{Pubkey: dstATA, IsWritable: true},
				{Pubkey: onchain.SOL},
				{Pubkey: mintAddr},
				{Pubkey: SolanaTokenProgram},
				{Pubkey: SolanaTokenProgram},
				{Pubkey: SolanaJupiterV6Program},
				{Pubkey: onchain.EventAuthority},
				{Pubkey: SolanaJupiterV6Program},
				{Pubkey: Base58Encode(poolPub), IsWritable: true},
			},
			Data: base64.StdEncoding.EncodeToString(swapData),
		}},
	}
	jupRev, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "jupiter.swap", OutputMint: mintAddr, JupiterQuote: &quote,
	})
	if err != nil {
		t.Fatalf("Jupiter v0 PrepareReview failed: %v", err)
	}
	rawMsg, _ := base64.StdEncoding.DecodeString(jupRev.UnsignedMsgBase64)
	if len(rawMsg) == 0 || rawMsg[0] != 0x80 {
		t.Fatalf("expected versioned v0 message (prefix 0x80), got %x", rawMsg)
	}
	quote.SlippageBPS = 500
	if _, err := client.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "jupiter.swap", OutputMint: mintAddr, JupiterQuote: &quote,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected excessive Jupiter slippage rejected, got %v", err)
	}

	// Mismatched SO_PEERCRED UID refuses client requests.
	badSock := filepath.Join(tmpDir, "denied.sock")
	deniedSrv, err := StartSocketServerAt(svc, badSock, os.Getuid()+9999, 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt(denied): %v", err)
	}
	defer deniedSrv.Close(context.Background())
	deniedClient, _ := NewSocketClient(badSock)
	defer deniedClient.Close()
	cctx, ccancel := context.WithTimeout(ctx, 2*time.Second)
	defer ccancel()
	if _, err := deniedClient.ListWallets(cctx); err == nil {
		t.Fatalf("expected SO_PEERCRED UID mismatch to fail socket request")
	}
}

func TestGlobalRPCInheritanceClusterScopedCapsAndMidFlightGuard(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// 1. Set Workspace Default Solana RPC once (Helius Mainnet).
	defRPC, err := svc.SetDefaultRPC(ctx, "https://mainnet.helius-rpc.com/?api-key=secret-global", "", "owner")
	if err != nil {
		t.Fatalf("SetDefaultRPC: %v", err)
	}
	if !defRPC.Configured || defRPC.Host != "https://mainnet.helius-rpc.com" || defRPC.Cluster != "mainnet-beta" {
		t.Fatalf("unexpected default RPC status: %+v", defRPC)
	}

	// 2. New wallets created with empty primaryRPCURL automatically inherit workspace default RPC.
	wInherit, err := svc.CreateNativeWallet(ctx, "Alpha", RoleTrading, "")
	if err != nil {
		t.Fatalf("CreateNativeWallet(inherit): %v", err)
	}
	if !wInherit.RPC.Configured || !wInherit.RPC.UsingDefaultRPC || wInherit.RPC.Host != "https://mainnet.helius-rpc.com" {
		t.Fatalf("expected wallet to inherit workspace RPC, got %+v", wInherit.RPC)
	}

	// Wallet with explicit per-wallet override keeps UsingDefaultRPC == false.
	wOverride, err := svc.CreateNativeWallet(ctx, "Devnet Test", RoleTrading, "https://devnet.helius-rpc.com/?api-key=secret-dev")
	if err != nil {
		t.Fatalf("CreateNativeWallet(override): %v", err)
	}
	if wOverride.RPC.UsingDefaultRPC || wOverride.RPC.Cluster != "devnet" {
		t.Fatalf("expected dedicated devnet override, got %+v", wOverride.RPC)
	}

	// Editing only the backup must never reset a Devnet override to the workspace Mainnet RPC.
	updated, err := svc.SetWalletRPC(ctx, wOverride.ID, "keep-primary", OfficialDevnetRPC, "owner")
	if err != nil || updated.RPC.UsingDefaultRPC || updated.RPC.Host != wOverride.RPC.Host || updated.RPC.FallbackHost != OfficialDevnetRPC || updated.RPC.GenesisHash != wOverride.RPC.GenesisHash {
		t.Fatalf("backup-only update lost the pinned primary: %v", err)
	}
	svc.mu.Lock()
	creds, err := svc.unsealRPCLocked(ctx, wOverride.ID)
	svc.mu.Unlock()
	if err != nil || creds.PrimaryURL != "https://devnet.helius-rpc.com/?api-key=secret-dev" {
		t.Fatal("sealed primary changed")
	}
	if _, err := svc.SetWalletRPC(ctx, wOverride.ID, "keep-primary", wOverride.RPC.Host, "owner"); err == nil {
		t.Fatal("accepted duplicate primary")
	}
	// 3. Updating Workspace Default RPC updates inheriting wallets while keeping overrides intact.
	if _, err := svc.SetDefaultRPC(ctx, "https://api.mainnet-beta.solana.com", "", "owner"); err != nil {
		t.Fatalf("SetDefaultRPC(2): %v", err)
	}
	wInherit2, err := svc.GetWallet(ctx, wInherit.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !wInherit2.RPC.UsingDefaultRPC || wInherit2.RPC.Host != "https://api.mainnet-beta.solana.com" {
		t.Fatalf("expected inheriting wallet to reflect updated default RPC, got %+v", wInherit2.RPC)
	}
	wOverride2, err := svc.GetWallet(ctx, wOverride.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wOverride2.RPC.UsingDefaultRPC || wOverride2.RPC.Host != "https://devnet.helius-rpc.com" {
		t.Fatalf("expected override wallet to remain untouched, got %+v", wOverride2.RPC)
	}

	// 4. Cluster-scoped daily usage: spend on devnet does NOT consume mainnet daily cap when switching RPC.
	dest, err := svc.CreateNativeWallet(ctx, "Dest", RoleVault, "")
	if err != nil {
		t.Fatal(err)
	}
	pol := wOverride2.Policy
	pol.Operations = []string{"solana.nativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	pol.Destinations = []string{dest.PublicKey}
	pol.SOLCap = AssetCap{
		Asset:       "solana:native",
		Symbol:      "SOL",
		Decimals:    9,
		MaxPerTxRaw: 500_000_000,
		MaxDailyRaw: 500_000_000,
	}
	wOverride2, err = svc.UpdatePolicy(ctx, wOverride2.ID, pol, true, wOverride2.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}
	// A matching address never overrides a different network, even on the allowlist.
	for _, recipient := range []string{dest.Handle, dest.PublicKey} {
		if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{WalletID: wOverride2.ID, Operation: "solana.nativeTransfer", Destination: recipient, AmountHuman: "0.2"}); !errors.Is(err, ErrPolicyDenied) {
			t.Fatalf("cross-network recipient: %v", err)
		}
	}
	if _, err := svc.SetWalletRPC(ctx, dest.ID, OfficialDevnetRPC, "", "owner"); err != nil {
		t.Fatal(err)
	}
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    wOverride2.ID,
		Operation:   "solana.nativeTransfer",
		Destination: dest.PublicKey,
		AmountHuman: "0.2",
	})
	if err != nil {
		t.Fatalf("PrepareReview(devnet): %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, wOverride2.ID, rev.ID, "owner"); err != nil {
		t.Fatalf("ExecuteNativeReview(devnet): %v", err)
	}
	afterDev, _ := svc.GetWallet(ctx, wOverride2.ID)
	if afterDev.DailySpentLamports == 0 {
		t.Fatalf("expected non-zero devnet daily spent")
	}

	// Reset override to inherit Mainnet workspace default -> Mainnet daily spent must start at 0!
	afterReset, err := svc.SetWalletRPC(ctx, wOverride2.ID, "", "", "owner")
	if err != nil {
		t.Fatalf("SetWalletRPC(reset): %v", err)
	}
	if !afterReset.RPC.UsingDefaultRPC || afterReset.RPC.Cluster != "mainnet-beta" {
		t.Fatalf("expected reset to inherit mainnet workspace default, got %+v", afterReset.RPC)
	}
	if afterReset.DailySpentLamports != 0 {
		t.Fatalf("expected mainnet daily spent isolated from devnet (0), got %d", afterReset.DailySpentLamports)
	}

	// 5. Mid-flight unresolved broadcast MUST block switching wallet or workspace RPC to another network.
	svc.mu.Lock()
	_, err = svc.db.ExecContext(ctx, `INSERT INTO ledger (id, review_id, wallet_id, cluster, state, payload_json, created_at, updated_at) VALUES ('led-pending', 'rev-p', ?, 'mainnet-beta', ?, '{}', 1, 1)`, wInherit2.ID, LedgerBroadcast)
	svc.mu.Unlock()
	if err != nil {
		t.Fatalf("seed pending ledger: %v", err)
	}
	if _, err := svc.SetWalletRPC(ctx, wInherit2.ID, "https://api.devnet.solana.com", "", "owner"); !errors.Is(err, ErrAmbiguousState) {
		t.Fatalf("expected ErrAmbiguousState switching wallet RPC with pending tx, got %v", err)
	}
	if _, err := svc.SetDefaultRPC(ctx, "https://api.devnet.solana.com", "", "owner"); !errors.Is(err, ErrAmbiguousState) {
		t.Fatalf("expected ErrAmbiguousState switching workspace default RPC with pending tx, got %v", err)
	}
}

func TestFetchBalanceHeliusDASAndDualToken2022FallbackAndHistory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t22Mint := "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	splMint := "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	var walletPub string

	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		rawBody, _ := io.ReadAll(r.Body)
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(rawBody, &req)
		host := strings.ToLower(r.URL.Hostname())
		resp := ""
		switch req.Method {
		case "getGenesisHash":
			resp = `{"jsonrpc":"2.0","id":1,"result":"` + SolanaMainnetGenesis + `"}`
		case "getSlot":
			resp = `{"jsonrpc":"2.0","id":1,"result":300000100}`
		case "getAssetsByOwner":
			if strings.Contains(host, "helius-rpc.com") {
				resp = `{"jsonrpc":"2.0","id":1,"result":{"nativeBalance":{"lamports":1500000000,"price_per_sol":180.0,"total_price":270.0},"items":[{"id":"` + t22Mint + `","interface":"FungibleToken","content":{"metadata":{"name":"Token22 Coin","symbol":"T22"},"links":{"image":"https://cdn.example.com/t22.png"}},"token_info":{"symbol":"T22","balance":500000000,"decimals":6,"token_program":"` + SolanaToken2022 + `","price_info":{"price_per_token":2.0,"total_price":1000.0}}}]}}`
			} else {
				resp = `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"Method not found"}}`
			}
		case "getBalance":
			resp = `{"jsonrpc":"2.0","id":1,"result":{"value":2000000000}}`
		case "getTokenAccountsByOwner":
			if strings.Contains(string(req.Params), SolanaToken2022) {
				resp = `{"jsonrpc":"2.0","id":1,"result":{"value":[{"account":{"data":{"parsed":{"info":{"mint":"` + t22Mint + `","tokenAmount":{"amount":"400000000","decimals":6,"uiAmountString":"400"}}}}}}]}}`
			} else {
				resp = `{"jsonrpc":"2.0","id":1,"result":{"value":[{"account":{"data":{"parsed":{"info":{"mint":"` + splMint + `","tokenAmount":{"amount":"100000000","decimals":6,"uiAmountString":"100"}}}}}}]}}`
			}
		case "getSignaturesForAddress":
			resp = `{"jsonrpc":"2.0","id":1,"result":[{"signature":"5LiveSigTest111111111111111111111111111111111111111111111111111111111111111111111111","slot":300000100,"err":null,"blockTime":1764000000}]}`
		case "getTransaction":
			resp = `{"jsonrpc":"2.0","id":1,"result":{"slot":300000100,"blockTime":1764000000,"meta":{"err":null,"fee":5000,"preBalances":[5000000000,1000000000],"postBalances":[4499995000,1500000000],"preTokenBalances":[],"postTokenBalances":[{"mint":"` + splMint + `","owner":"` + walletPub + `","uiTokenAmount":{"amount":"50000000","decimals":6}}]},"transaction":{"message":{"accountKeys":[{"pubkey":"Sender1111111111111111111111111111111111111"},{"pubkey":"` + walletPub + `"}]}}}}`
		default:
			resp = `{"jsonrpc":"2.0","id":1,"result":null}`
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(resp)),
		}, nil
	})

	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FixtureMode:  true,
		FastKDF:      true,
		RPCTransport: rt,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// 1. Helius RPC uses 1-call DAS fast path and parses Token-2022 + USD valuations.
	wHelius, err := svc.CreateNativeWallet(ctx, "Helius Wallet", RoleTrading, "https://mainnet.helius-rpc.com/?api-key=test-das")
	if err != nil {
		t.Fatalf("CreateNativeWallet(helius): %v", err)
	}
	walletPub = wHelius.PublicKey
	balDAS, err := svc.FetchBalance(ctx, wHelius.ID)
	if err != nil {
		t.Fatalf("FetchBalance(DAS): %v", err)
	}
	if !balDAS.DASUsed || balDAS.Lamports != 1_500_000_000 || balDAS.SOLPriceUSD != 180.0 || balDAS.TotalUSD != 1270.0 {
		t.Fatalf("expected Helius DAS snapshot, got %+v", balDAS)
	}
	if len(balDAS.Tokens) != 1 || balDAS.Tokens[0].TokenProgram != "token-2022" || balDAS.Tokens[0].Symbol != "T22" {
		t.Fatalf("expected Token-2022 item from DAS, got %+v", balDAS.Tokens)
	}

	// 2. Non-Helius RPC falls back cleanly to getBalance + dual Tokenkeg & Token-2022 queries.
	wPublic, err := svc.CreateNativeWallet(ctx, "Public Wallet", RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(public): %v", err)
	}
	balPub, err := svc.FetchBalance(ctx, wPublic.ID)
	if err != nil {
		t.Fatalf("FetchBalance(dual): %v", err)
	}
	if balPub.DASUsed || balPub.Lamports != 2_000_000_000 || len(balPub.Tokens) != 2 {
		t.Fatalf("expected dual-program SPL + Token-2022 fallback (2 tokens), got %+v", balPub)
	}
	foundSPL, foundT22 := false, false
	for _, tok := range balPub.Tokens {
		if tok.Mint == splMint && tok.TokenProgram == "spl" && tok.AmountHuman == "100" {
			foundSPL = true
		}
		if tok.Mint == t22Mint && tok.TokenProgram == "token-2022" && tok.AmountHuman == "400" {
			foundT22 = true
		}
	}
	if !foundSPL || !foundT22 {
		t.Fatalf("expected both SPL and Token-2022 balances, got %+v", balPub.Tokens)
	}

	// 3. FetchWalletHistory returns parsed incoming receive + token delta + counterparty.
	txs, err := svc.FetchWalletHistory(ctx, wHelius.ID, 5)
	if err != nil {
		t.Fatalf("FetchWalletHistory: %v", err)
	}
	if len(txs) != 1 || txs[0].Direction != "in" || txs[0].SOLDeltaLamports != 500_000_000 || len(txs[0].TokenDeltas) != 1 || txs[0].TokenDeltas[0].DeltaHuman != "+50" {
		t.Fatalf("unexpected parsed on-chain history: %+v", txs)
	}
	data, err := json.Marshal(txs[0])
	var snap struct {
		OpeningSOL  string `json:"openingSol"`
		ClosingSOL  string `json:"closingSol"`
		TokenDeltas []struct{ Opening, Closing string }
	}
	if err != nil || json.Unmarshal(data, &snap) != nil || snap.OpeningSOL != "1" || snap.ClosingSOL != "1.5" || len(snap.TokenDeltas) != 1 || snap.TokenDeltas[0].Opening != "0" || snap.TokenDeltas[0].Closing != "50" {
		t.Fatal("missing measured opening and closing balances", snap)
	}
}

func TestPhase3SmartQuotasAutoSweepAndOwnerSocketOnlyKeyExport(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	svc, err := NewService(Config{
		DataDir:          t.TempDir(),
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	if err := svc.ConfigureOwnerAuth(ctx, "phase3-owner-secret"); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}

	// Start BOTH app.sock and owner.sock to verify Wave S1 raw key isolation!
	appSockPath := filepath.Join(t.TempDir(), "app.sock")
	ownerSockPath := filepath.Join(t.TempDir(), "owner.sock")
	appSrv, err := StartSocketServerAt(svc, appSockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt(app): %v", err)
	}
	defer appSrv.Close(ctx)
	ownerSrv, err := StartOwnerSocketServerAt(svc, ownerSockPath, os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartOwnerSocketServerAt(owner): %v", err)
	}
	defer ownerSrv.Close(ctx)

	appCli, err := NewSocketClient(appSockPath)
	if err != nil {
		t.Fatalf("NewSocketClient(app): %v", err)
	}
	defer appCli.Close()
	ownerCli, err := NewSocketClient(ownerSockPath)
	if err != nil {
		t.Fatalf("NewSocketClient(owner): %v", err)
	}
	defer ownerCli.Close()

	wHot, err := svc.CreateNativeWallet(ctx, "Hot Trader", RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(hot): %v", err)
	}
	wVault, err := svc.CreateNativeWallet(ctx, "Cold Vault", RoleVault, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(vault): %v", err)
	}

	// 1. Raw key export MUST be rejected on app.sock (even with valid owner proof!),
	// rejected on owner.sock without owner proof, and succeed on owner.sock with valid proof + ack!
	proof, _, err := svc.AuthorizeOwnerAction(ctx, "phase3-owner-secret", "backup", wHot.ID)
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction: %v", err)
	}
	proofCtx := WithOwnerProof(ctx, proof)
	if err := appCli.do(proofCtx, "POST", "/v1/owner/export-raw-key", map[string]any{"walletId": wHot.ID, "acknowledgeCustodyReduction": true}, nil); err == nil {
		t.Fatalf("expected app.sock to reject /v1/owner/export-raw-key")
	}
	for _, auth := range []context.Context{ctx, proofCtx} {
		if err := ownerCli.do(auth, "POST", "/v1/owner/export-raw-key", map[string]any{"walletId": wHot.ID, "acknowledgeCustodyReduction": true}, nil); err == nil {
			t.Fatal("raw export exposed on owner socket")
		}
	}
	// 2. Smart Quotas & Auto-Sweep Policy enforcement.
	pol := wHot.Policy
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram}
	pol.Destinations = []string{wVault.PublicKey}
	pol.SOLCap = AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 2_000_000_000, MaxDailyRaw: 5_000_000_000}
	pol.MinPerTxLamports = 100_000_000   // min 0.1 SOL per tx
	pol.MinReserveLamports = 500_000_000 // keep at least 0.5 SOL (fixture balance is 2.5 SOL)
	pol.MaxTxPerHour = 1
	pol.Sweep = &SweepPolicy{
		Enabled:              true,
		Destination:          wVault.Handle,
		TriggerAboveLamports: 1_000_000_000, // sweep when > 1.0 SOL
		KeepReserveLamports:  500_000_000,   // keep 0.5 SOL
		SweepPercent:         50,            // sweep 50% of excess (~1.0 SOL)
		SweepTokens:          true,
	}
	if IsPolicyTighterOrEqual(wHot.Policy, pol) {
		t.Fatalf("enabling SweepPolicy must require confirmLoosen")
	}
	wHot, err = svc.UpdatePolicy(ctx, wHot.ID, pol, true, wHot.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// PlanWalletSweep computes 50% of (2.5 - 0.5 - fee) SOL AND 50% of fixture 250 USDC!
	plan, err := appCli.PlanWalletSweep(ctx, wHot.ID)
	if err != nil {
		t.Fatalf("PlanWalletSweep: %v", err)
	}
	if !plan.Eligible || plan.Destination != wVault.PublicKey || plan.SweepLamports < 990_000_000 || len(plan.TokenSweeps) != 1 || plan.TokenSweeps[0].AmountHuman != "125" {
		t.Fatalf("unexpected SweepPlan: %+v", plan)
	}

	// Below MinPerTxLamports (0.05 < 0.1 SOL) must fail closed.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: wHot.ID, Operation: "solana.nativeTransfer", Destination: wVault.PublicKey, AmountHuman: "0.05",
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected MinPerTxLamports denial, got %v", err)
	}
	// Breaching MinReserveLamports (2.1 SOL out of 2.5 SOL leaves 0.4 < 0.5 SOL) must fail closed.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: wHot.ID, Operation: "solana.nativeTransfer", Destination: wVault.PublicKey, AmountHuman: "2.1",
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected MinReserveLamports denial, got %v", err)
	}
	// Valid transfer executes, then 2nd transfer in same hour hits MaxTxPerHour=1!
	rev1, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: wHot.ID, Operation: "solana.nativeTransfer", Destination: wVault.PublicKey, AmountHuman: "0.2",
	})
	if err != nil {
		t.Fatalf("PrepareReview(valid): %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, wHot.ID, rev1.ID, "owner"); err != nil {
		t.Fatalf("ExecuteNativeReview(valid): %v", err)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: wHot.ID, Operation: "solana.nativeTransfer", Destination: wVault.PublicKey, AmountHuman: "0.2",
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected MaxTxPerHour quota denial, got %v", err)
	}
}

func TestPhase4OpenJupiterSwapsGuardrailsAndDailyUSDCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "Solana Trader", RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	pol := w.Policy
	pol.Operations = []string{"jupiter.swap"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	pol.SOLCap = AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 1_000_000_000, MaxDailyRaw: 5_000_000_000}
	pol.MaxSlippageBps = 100
	pol.AllowAnySwapToken = true
	pol.MaxDailyUSD = 100
	pol.BlockFreezeAuthority = true
	pol.MinOrganicScore = 50
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	t22MintPub, _, _ := ed25519.GenerateKey(rand.Reader)
	t22Mint := Base58Encode(t22MintPub)
	srcATA, _ := onchain.TokenAccount(w.PublicKey, onchain.SOL)
	dstATA, _ := onchain.TokenAccountForProgram(w.PublicKey, t22Mint, onchain.Token2022)
	bh := Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})
	swapData := make([]byte, 39)
	copy(swapData[:8], []byte{187, 100, 250, 204, 49, 196, 175, 20})
	binary.LittleEndian.PutUint64(swapData[8:], 100_000_000)
	binary.LittleEndian.PutUint64(swapData[16:], 500_000)
	binary.LittleEndian.PutUint16(swapData[24:], 50)
	binary.LittleEndian.PutUint32(swapData[30:], 1)
	makeQuote := func() *onchain.Quote {
		return &onchain.Quote{
			Owner: w.PublicKey, InputMint: onchain.SOL, OutputMint: t22Mint,
			Amount: "100000000", Output: "500000", MinimumOutput: "495000",
			SlippageBPS: 50, MaxFeeLamports: 100_000, FeeLamports: 5000, Blockhash: bh,
			Instructions: []onchain.Instruction{{
				ProgramID: SolanaJupiterV6Program,
				Accounts: []onchain.Meta{
					{Pubkey: w.PublicKey, IsSigner: true, IsWritable: true},
					{Pubkey: srcATA, IsWritable: true},
					{Pubkey: dstATA, IsWritable: true},
					{Pubkey: onchain.SOL},
					{Pubkey: t22Mint},
					{Pubkey: SolanaTokenProgram},
					{Pubkey: SolanaToken2022},
					{Pubkey: SolanaJupiterV6Program},
					{Pubkey: onchain.EventAuthority},
					{Pubkey: SolanaJupiterV6Program},
				},
				Data: base64.StdEncoding.EncodeToString(swapData),
			}},
		}
	}

	// 1. Freeze authority guardrail rejects risky mint.
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "jupiter.swap", OutputMint: t22Mint,
		EstimatedUSD: 40, OutputFreezeAuthority: true, JupiterQuote: makeQuote(),
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected BlockFreezeAuthority rejection, got %v", err)
	}

	// 2. MinOrganicScore guardrail rejects low-organic-score token.
	lowScore := 22.0
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "jupiter.swap", OutputMint: t22Mint,
		EstimatedUSD: 40, OutputOrganicScore: &lowScore, JupiterQuote: makeQuote(),
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected MinOrganicScore rejection, got %v", err)
	}

	// 2b. MinOrganicScore guardrail MUST fail closed when OutputOrganicScore is missing (nil).
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "jupiter.swap", OutputMint: t22Mint,
		EstimatedUSD: 40, OutputOrganicScore: nil, JupiterQuote: makeQuote(),
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected fail-closed MinOrganicScore rejection when score is nil, got %v", err)
	}

	// 2c. Swap USD valuation MUST use SOL notional floor before trusting caller EstimatedUSD.
	goodScore := 88.0
	polLowUSD := w.Policy
	polLowUSD.MaxDailyUSD = 5 // 0.1 SOL (~$15) exceeds $5 even if caller claims EstimatedUSD=0.01
	wLowUSD, err := svc.UpdatePolicy(ctx, w.ID, polLowUSD, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(lowUSD): %v", err)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: wLowUSD.ID, Operation: "jupiter.swap", OutputMint: t22Mint,
		EstimatedUSD: 0.01, OutputOrganicScore: &goodScore, JupiterQuote: makeQuote(),
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected MaxDailyUSD rejection on forged low EstimatedUSD for SOL input swap, got %v", err)
	}
	polRestore := wLowUSD.Policy
	polRestore.MaxDailyUSD = 100
	w, err = svc.UpdatePolicy(ctx, wLowUSD.ID, polRestore, true, wLowUSD.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(restoreUSD): %v", err)
	}

	// 3. Valid Token-2022 open swap (NOT in TokenCaps!) succeeds & executes, consuming $60 of $100 daily USD cap!
	rev1, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "jupiter.swap", OutputMint: t22Mint,
		EstimatedUSD: 60, OutputOrganicScore: &goodScore, JupiterQuote: makeQuote(),
	})
	if err != nil {
		t.Fatalf("open Token-2022 PrepareReview failed: %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev1.ID, "owner"); err != nil {
		t.Fatalf("ExecuteNativeReview(1): %v", err)
	}

	// 4. Second $60 swap exceeds cumulative $100 daily USD cap at atomic reservation!
	rev2, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID: w.ID, Operation: "jupiter.swap", OutputMint: t22Mint,
		EstimatedUSD: 60, OutputOrganicScore: &goodScore, JupiterQuote: makeQuote(),
	})
	if err != nil {
		t.Fatalf("PrepareReview(2): %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev2.ID, "owner"); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected cumulative MaxDailyUSD denial on 2nd $60 swap, got %v", err)
	}
}

func TestPhase5ComposableCapabilitiesAndMiningAutoSweep(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	wMine, err := svc.CreateNativeWallet(ctx, "Miner Alpha", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(mining): %v", err)
	}
	wTrade, err := svc.CreateNativeWallet(ctx, "Trader Alpha", RoleTrading, "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(trading): %v", err)
	}
	wVault, err := svc.CreateNativeWallet(ctx, "Cold Vault", RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(vault): %v", err)
	}
	hwPub, _, _ := ed25519.GenerateKey(rand.Reader)
	wHW, err := svc.AttachExternalWallet(ctx, CustodyHardware, "Ledger Cold", RoleVault, Base58Encode(hwPub), "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("AttachExternalWallet(hw): %v", err)
	}
	watchPub, _, _ := ed25519.GenerateKey(rand.Reader)
	wWatch, err := svc.AttachExternalWallet(ctx, CustodyWatch, "Watcher", RoleWatch, Base58Encode(watchPub), "https://api.mainnet-beta.solana.com")
	if err != nil {
		t.Fatalf("AttachExternalWallet(watch): %v", err)
	}

	hasCap := func(w WalletPublic, capName string) bool {
		for _, c := range w.Capabilities {
			if c == capName {
				return true
			}
		}
		return false
	}
	if !hasCap(wMine, "mine") || hasCap(wMine, "tasks") || hasCap(wMine, "vault") {
		t.Fatalf("unexpected initial manual mining capabilities: %v", wMine.Capabilities)
	}
	if !hasCap(wTrade, "trade") || hasCap(wTrade, "mine") {
		t.Fatalf("unexpected initial trading capabilities: %v", wTrade.Capabilities)
	}
	if !hasCap(wVault, "vault") || hasCap(wVault, "mine") {
		t.Fatalf("unexpected vault capabilities: %v", wVault.Capabilities)
	}
	if len(wHW.Capabilities) != 1 || wHW.Capabilities[0] != "vault" {
		t.Fatalf("hardware vault MUST have strictly ['vault'] capability, got %v", wHW.Capabilities)
	}
	if len(wWatch.Capabilities) != 1 || wWatch.Capabilities[0] != "watch" {
		t.Fatalf("watch wallet MUST have strictly ['watch'] capability, got %v", wWatch.Capabilities)
	}

	// Hardware vault must stay strictly manual-only (never autonomous), even if bounded_auto is submitted.
	hwPol := wHW.Policy
	hwPol.ApprovalMode = ApprovalBoundedAuto
	if updatedHW, uErr := svc.UpdatePolicy(ctx, wHW.ID, hwPol, true, wHW.Policy.PolicyHash, "owner"); uErr == nil {
		if updatedHW.Policy.ApprovalMode != ApprovalManualReview || len(updatedHW.Capabilities) != 1 || updatedHW.Capabilities[0] != "vault" {
			t.Fatalf("hardware vault MUST clamp to manual_review + ['vault'], got mode=%s caps=%v", updatedHW.Policy.ApprovalMode, updatedHW.Capabilities)
		}
	}

	// Mining wallet with Auto-Sweep policy allows autonomous sweep ONLY to configured Sweep.Destination,
	// while still rejecting arbitrary autonomous transfers to other destinations!
	mPol := wMine.Policy
	mPol.ApprovalMode = ApprovalBoundedAuto
	mPol.Operations = append(AllMiningOperations(), "solana.nativeTransfer")
	mPol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, onchain.WENMiningDevnetProgramID}
	mPol.Destinations = []string{wVault.PublicKey}
	mPol.SOLCap = AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 2_000_000_000, MaxDailyRaw: 5_000_000_000}
	mPol.Mining = &MiningPolicy{
		Cluster:               "devnet",
		ProgramID:             onchain.WENMiningDevnetProgramID,
		LedgerID:              onchain.WENMiningDevnetLedgerID,
		ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
		MaxSOLPerRoundLamport: 500_000_000,
		MaxDailySOLLamports:   2_000_000_000,
	}
	mPol.Sweep = &SweepPolicy{
		Enabled:              true,
		Destination:          wVault.Handle,
		TriggerAboveLamports: 1_000_000_000,
		KeepReserveLamports:  500_000_000,
		SweepPercent:         50,
	}
	wMine, err = svc.UpdatePolicy(ctx, wMine.ID, mPol, true, wMine.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(mining auto-sweep): %v", err)
	}
	if !hasCap(wMine, "mine") || !hasCap(wMine, "tasks") {
		t.Fatalf("bounded-auto mining wallet must expose ['mine','tasks'], got %v", wMine.Capabilities)
	}

	// Autonomous sweep transfer to configured Vault succeeds!
	revSweep, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    wMine.ID,
		Operation:   "solana.nativeTransfer",
		Destination: wVault.PublicKey,
		AmountRaw:   250_000_000,
		IsBotOrAuto: true,
	})
	if err != nil || !revSweep.SimulationOK {
		t.Fatalf("expected mining autonomous sweep to configured vault to pass, got rev=%+v err=%v", revSweep, err)
	}
	if !svc.AllowAutoSweepExecution(ctx, wMine, revSweep, "self-keeper:auto-sweep") {
		t.Fatalf("expected AllowAutoSweepExecution=true for pinned sweep destination")
	}
	if svc.AllowAutoSweepExecution(ctx, wMine, revSweep, "wrong-actor") {
		t.Fatalf("expected AllowAutoSweepExecution=false for non-sweep actor")
	}
	badDestRev := revSweep
	badDestRev.Destination = wMine.PublicKey
	if svc.AllowAutoSweepExecution(ctx, wMine, badDestRev, "self-keeper:auto-sweep") {
		t.Fatalf("expected AllowAutoSweepExecution=false when review destination != Policy.Sweep.Destination")
	}
	if _, err := svc.ExecuteNativeReview(ctx, wMine.ID, revSweep.ID, "self-keeper:auto-sweep"); err != nil {
		t.Fatalf("ExecuteNativeReview(mining sweep): %v", err)
	}

	// Autonomous transfer from mining wallet to ANY other address MUST fail closed!
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    wMine.ID,
		Operation:   "solana.nativeTransfer",
		Destination: Base58Encode(otherPub),
		AmountRaw:   100_000_000,
		IsBotOrAuto: true,
	}); !errors.Is(err, ErrRoleDenied) && !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected arbitrary autonomous transfer from mining wallet to be denied, got %v", err)
	}
}

func TestWalletDisplayPrecision(t *testing.T) {
	for _, tc := range []struct {
		raw   uint64
		scale uint8
		want  string
	}{
		{0, 20, "0"}, {1, 9, "0.000000001"}, {10, 0, "10"},
		{^uint64(0), 20, "0.18446744073709551615"},
		{1, 64, "0." + strings.Repeat("0", 63) + "1"},
		{10, 255, "0." + strings.Repeat("0", 253) + "1"},
	} {
		if got := FormatRawAmount(tc.raw, tc.scale); got != tc.want {
			t.Errorf("scale %d: got %s, want %s", tc.scale, got, tc.want)
		}
	}
	if _, err := ParseHumanAmountToRaw("1", 20); err == nil {
		t.Error("display precision expanded send permissions")
	}
}
