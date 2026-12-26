package core

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestWalletP0BatchDisperseAndHyperliquidBridge(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	svc, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}

	vault, err := svc.CreateNativeWallet(t.Context(), "Emergency Vault", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	hot1, err := svc.CreateNativeWallet(t.Context(), "Hot Desk 1", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	hot2, err := svc.CreateNativeWallet(t.Context(), "Hot Desk 2", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	// Enable native transfers + caps on hot1 WITHOUT manually allowlisting hot2 or Relay solver address.
	pol := hot1.Policy
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram}
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked"}
	pol.AllowAnySwapToken = true
	pol.AllowBridgeDeposits = true
	pol.MaxDailyUSD = 10_000
	pol.SOLCap.MaxPerTxRaw = 5_000_000_000
	pol.SOLCap.MaxDailyRaw = 10_000_000_000
	if _, err := svc.UpdatePolicy(t.Context(), hot1.ID, pol, true, hot1.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	// 1. Batch Disperse across multiple owned wallets succeeds atomically in 1 batch tx without manual Destinations allowlist.
	disp, err := s.funds.RunBatchDisperse(t.Context(), walletsvc.BatchDisperseRequest{
		SourceWalletID:  hot1.ID,
		TargetWalletIDs: []string{hot2.ID, vault.ID},
		Mode:            "equal",
		TotalSol:        "0.4",
		DryRun:          false,
	})
	if err != nil {
		t.Fatalf("RunBatchDisperse failed: %v", err)
	}
	if disp.ExecutedCount != 2 || len(disp.Items) != 2 || disp.Items[0].TxSignature == "" || disp.Items[0].TxSignature != disp.Items[1].TxSignature {
		t.Fatalf("expected 2 targets packed into 1 atomic batch tx, got %+v", disp)
	}

	// 2. Bridge deposit prepare succeeds for dynamic solver deposit address without pre-allowlisting Destinations or USDC TokenCaps.
	req := walletsvc.HyperliquidBridgePrepareRequest{Network: "mainnet",
		SourceWalletID:     hot1.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		Destination:        "hypercore",
		DestinationAddress: "0x2222222222222222222222222222222222222222",
		DepositAddress:     "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin",
		Provider:           "lifi",
	}
	if _, err := s.funds.PrepareHyperliquidBridgeDeposit(t.Context(), req); err == nil {
		t.Fatal("fixture authorized a provider rejected by the quote route")
	}
	req.Provider = "relay"
	bridgeRev, err := s.funds.PrepareHyperliquidBridgeDeposit(t.Context(), req)
	if err != nil || !bridgeRev.SimulationOK {
		t.Fatalf("PrepareHyperliquidBridgeDeposit failed: rev=%+v err=%v", bridgeRev, err)
	}

}
