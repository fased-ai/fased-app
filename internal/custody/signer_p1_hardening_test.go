package custody

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestSignerP1HardeningFlockDaemonLockSDNotifyAndDeFiPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Exclusive vault flock MUST prevent a second concurrent Service from opening the same vault dir.
	dir := t.TempDir()
	svc1, err := NewService(Config{DataDir: dir, FastKDF: true, FixtureMode: true})
	if err != nil {
		t.Fatalf("first NewService: %v", err)
	}
	if svc2, err2 := NewService(Config{DataDir: dir, FastKDF: true, FixtureMode: true}); err2 == nil {
		_ = svc2.Close()
		_ = svc1.Close()
		t.Fatal("expected second concurrent NewService on same vault dir to fail with flock error")
	} else if !strings.Contains(strings.ToLower(err2.Error()), "locked") {
		_ = svc1.Close()
		t.Fatalf("unexpected second NewService error: %v", err2)
	}
	if err := svc1.Close(); err != nil {
		t.Fatalf("close svc1: %v", err)
	}
	// After Close releases lock, reopening succeeds cleanly.
	svcReopen, err := NewService(Config{DataDir: dir, FastKDF: true, FixtureMode: true})
	if err != nil {
		t.Fatalf("reopen NewService after Close: %v", err)
	}
	_ = svcReopen.Close()

	// 2. DaemonMode without --socket or --require-owner-auth MUST still enforce --allow-mainnet-custody=false!
	daemonDir := t.TempDir()
	dSvc, err := NewService(Config{
		DataDir:             daemonDir,
		DaemonMode:          true,
		AllowInsecureDevKEK: true,
		AllowMainnetCustody: false,
		FastKDF:             true,
	})
	if err != nil {
		t.Fatalf("daemon NewService: %v", err)
	}
	defer dSvc.Close()
	mw := WalletPublic{
		Custody: CustodyNativeSigner,
		RPC:     WalletRPCStatus{Cluster: "mainnet-beta"},
	}
	if !dSvc.mainnetCustodyBlocked(mw, DeFiOpDeposit) {
		t.Fatal("expected DaemonMode without --socket/--require-owner-auth to still block Mainnet DeFi when AllowMainnetCustody=false")
	}
	if !dSvc.mainnetCustodyBlocked(mw, "solana.nativeTransfer") {
		t.Fatal("expected DaemonMode without --socket/--require-owner-auth to still block Mainnet transfer when AllowMainnetCustody=false")
	}

	// 3. Neither imported grants nor saved reviews can enable unsupported actions.
	defiDir := t.TempDir()
	defiSvc, err := NewService(Config{DataDir: defiDir, FastKDF: true, FixtureMode: true})
	if err != nil {
		t.Fatalf("defi NewService: %v", err)
	}
	defer defiSvc.Close()
	w, err := defiSvc.CreateNativeWallet(ctx, "Strict DeFi", RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	// Allow Meteora DLMM only (NOT Raydium CLMM) and set MaxDailyUSD = $100.
	w, err = defiSvc.UpdatePolicy(ctx, w.ID, WalletPolicy{
		Role:         RoleTrading,
		ApprovalMode: ApprovalManualReview,
		Operations:   []string{"solana.nativeTransfer", "jupiter.swap", DeFiOpDeposit, DeFiOpClaim},
		Programs:     []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, "LBUZKhRxPF3XUpBCjp4YzTKgLccjZhTSDM9YuVaPwxo"},
		SOLCap: AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 5_000_000_000,
			MaxDailyRaw: 20_000_000_000,
		},
		MaxDailyUSD:       100,
		AllowAnySwapToken: true,
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}
	for _, op := range ReadyPolicyForRole(RoleTrading, "devnet", 0, 0).Operations {
		if isSolanaDeFiOp(op) {
			t.Errorf("default trading policy offers %s", op)
		}
	}
	for _, op := range []string{DeFiOpDeposit, DeFiOpClaim, DeFiOpWithdraw, DeFiOpStake, DeFiOpSupply} {
		_, err := defiSvc.PrepareReview(ctx, PrepareReviewRequest{WalletID: w.ID, Operation: op, Destination: "LBUZKhRxPF3XUpBCjp4YzTKgLccjZhTSDM9YuVaPwxo", Mint: onchain.USDC, Decimals: 6, AmountHuman: "60", EstimatedUSD: 60})
		if !errors.Is(err, ErrPolicyDenied) {
			t.Errorf("prepared %s: %v", op, err)
		}
	}
	// A pre-existing review must fail on its operation before any signing or retry.
	legacy := WalletReview{Status: ReviewStatusPrepared, ExpiresAt: time.Now().Add(time.Hour).Unix(), ID: "saved-lp-review", WalletID: w.ID, Operation: DeFiOpDeposit}
	payload, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = defiSvc.db.ExecContext(ctx, "INSERT INTO reviews (id,wallet_id,status,payload_json,expires_at,created_at) VALUES (?,?,?,?,?,?)", legacy.ID, w.ID, "prepared", string(payload), time.Now().Add(time.Hour).UnixMilli(), time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err = defiSvc.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(Config{DataDir: defiDir, FastKDF: true, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err = reopened.ExecuteNativeReview(ctx, w.ID, legacy.ID, "owner"); !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "unsupported operation") {
		t.Errorf("saved review: %v", err)
	}
	// 4. sdNotifyReady delivers READY=1 over NOTIFY_SOCKET unixgram on Unix.
	if runtime.GOOS != "windows" {
		sockPath := filepath.Join(t.TempDir(), "notify.sock")
		pc, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: sockPath, Net: "unixgram"})
		if err != nil {
			t.Fatalf("ListenUnixgram: %v", err)
		}
		defer pc.Close()
		prev := os.Getenv("NOTIFY_SOCKET")
		_ = os.Setenv("NOTIFY_SOCKET", sockPath)
		defer func() { _ = os.Setenv("NOTIFY_SOCKET", prev) }()

		sdNotifyReady()
		_ = pc.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 64)
		n, err := pc.Read(buf)
		if err != nil || strings.TrimSpace(string(buf[:n])) != "READY=1" {
			t.Fatalf("expected READY=1 on NOTIFY_SOCKET, got %q err=%v", string(buf[:n]), err)
		}
	}
}

func TestAtomicHDClusterCreationWithSignerOwnerAuth(t *testing.T) {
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
	if err := svc.ConfigureOwnerAuth(ctx, "cluster-owner-pass-2026!"); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}

	sock, err := StartSocketServer(svc)
	if err != nil {
		t.Fatalf("StartSocketServer: %v", err)
	}
	defer func() { _ = sock.Close(ctx) }()

	client, err := NewSocketClient(sock.SocketPath())
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}

	looserTmpl := ClusterPolicyTemplate{
		MaxPerTxLamports: 250_000_000,
		MaxDailyLamports: 1_000_000_000,
		ApprovalMode:     ApprovalBoundedAuto,
	}

	// 1. Custom loosened cluster policy MUST fail closed without a wallet-create owner proof, leaving zero orphaned wallets.
	if _, _, err := client.CreateNativeWalletCluster(ctx, "Unauthorized HD", 3, RoleTrading, OfficialDevnetRPC, looserTmpl); err == nil {
		t.Fatal("expected wallet-create owner proof rejection for loosened cluster policy")
	}
	if ws, _ := svc.ListWallets(ctx); len(ws) != 0 {
		t.Fatalf("expected 0 orphaned wallets after rejected cluster creation, got %d", len(ws))
	}

	// 2. With a valid wildcard wallet-create proof, all 3 SLIP-0010 child wallets and their policies commit atomically.
	proof, _, err := client.AuthorizeOwnerAction(ctx, "cluster-owner-pass-2026!", "wallet-create", "*")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction(wallet-create/*): %v", err)
	}
	rootID, wallets, err := client.CreateNativeWalletCluster(WithOwnerProof(ctx, proof), "Authorized HD", 3, RoleTrading, OfficialDevnetRPC, looserTmpl)
	if err != nil {
		t.Fatalf("CreateNativeWalletCluster with wallet-create proof failed: %v", err)
	}
	if rootID == "" || len(wallets) != 3 {
		t.Fatalf("expected rootID and 3 wallets, got rootID=%q len=%d", rootID, len(wallets))
	}
	for i, w := range wallets {
		if w.HDRootID != rootID {
			t.Fatalf("wallet[%d] hdRootId=%q want %q", i, w.HDRootID, rootID)
		}
		if w.Policy.ApprovalMode != ApprovalBoundedAuto || w.Policy.SOLCap.MaxPerTxRaw != 250_000_000 || w.Policy.SOLCap.MaxDailyRaw != 1_000_000_000 {
			t.Fatalf("wallet[%d] policy not applied atomically: %+v", i, w.Policy)
		}
	}
}
