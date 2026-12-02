package custody

import (
	"context"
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

	// 3. Interactive DeFi MUST enforce w.Policy.Programs allowlist AND cumulative daily USD cap in PrepareReview.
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
		Programs:     []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, onchain.MeteoraDLMMProgram},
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
	// Interactive call targeting Raydium CLMM (not in w.Policy.Programs) MUST be denied!
	if _, err := defiSvc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:      w.ID,
		Operation:     DeFiOpDeposit,
		Destination:   onchain.RaydiumCLMMProgram,
		DeFiProgramID: onchain.RaydiumCLMMProgram,
		DeFiPoolID:    "raydium-sol-usdc-clmm",
		Mint:          onchain.USDC,
		Decimals:      6,
		AmountHuman:   "50",
		EstimatedUSD:  50,
		IsBotOrAuto:   false,
	}); err == nil || !strings.Contains(err.Error(), "allowlisted in wallet policy") {
		t.Fatalf("expected interactive DeFi policy program rejection, got %v", err)
	}
	// First $60 Meteora deposit executes cleanly -> uses $60 of $100 daily USD cap.
	rev1, err := defiSvc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:      w.ID,
		Operation:     DeFiOpDeposit,
		Destination:   onchain.MeteoraDLMMProgram,
		DeFiProgramID: onchain.MeteoraDLMMProgram,
		DeFiPoolID:    "meteora-sol-usdc-dlmm",
		Mint:          onchain.USDC,
		Decimals:      6,
		AmountHuman:   "60",
		EstimatedUSD:  60,
	})
	if err != nil {
		t.Fatalf("first DeFi PrepareReview ($60): %v", err)
	}
	if _, err := defiSvc.ExecuteNativeReview(ctx, w.ID, rev1.ID, "owner"); err != nil {
		t.Fatalf("first DeFi ExecuteNativeReview: %v", err)
	}
	// Second $50 Meteora deposit ($60 + $50 = $110 > $100 daily cap) MUST be rejected upfront in PrepareReview!
	if _, err := defiSvc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:      w.ID,
		Operation:     DeFiOpDeposit,
		Destination:   onchain.MeteoraDLMMProgram,
		DeFiProgramID: onchain.MeteoraDLMMProgram,
		DeFiPoolID:    "meteora-sol-usdc-dlmm",
		Mint:          onchain.USDC,
		Decimals:      6,
		AmountHuman:   "50",
		EstimatedUSD:  50,
	}); err == nil || !strings.Contains(err.Error(), "exceeds max daily USD cap") {
		t.Fatalf("expected cumulative daily USD cap rejection in PrepareReview, got %v", err)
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
