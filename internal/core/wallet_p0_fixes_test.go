package core

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestWalletP0PanicEvacuateBatchDisperseBridgeAndDeFiMints(t *testing.T) {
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
	disp, err := s.RunBatchDisperse(t.Context(), BatchDisperseRequest{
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
	bridgeRev, err := s.PrepareHyperliquidBridgeDeposit(t.Context(), HyperliquidBridgePrepareRequest{
		SourceWalletID:     hot1.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		Destination:        "hypercore",
		DestinationAddress: "0x2222222222222222222222222222222222222222",
		DepositAddress:     "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin",
		Provider:           "lifi",
	})
	if err != nil || !bridgeRev.SimulationOK {
		t.Fatalf("PrepareHyperliquidBridgeDeposit failed: rev=%+v err=%v", bridgeRev, err)
	}

	// 3. Live Panic Evacuate (DryRun: false) actually evacuates hot wallets (SPL + SOL) BEFORE engaging GlobalFreeze!
	evac, err := s.RunPanicEvacuate(t.Context(), PanicEvacuateRequest{
		DestinationVault: vault.Handle,
		DryRun:           false,
		Reason:           "live-panic-test",
	})
	if err != nil {
		t.Fatalf("RunPanicEvacuate failed: %v", err)
	}
	if !evac.GlobalKillActive || evac.EvacuatedWallets != 2 {
		t.Fatalf("expected 2 hot wallets evacuated AND global kill engaged after, got %+v", evac)
	}
	for _, wRes := range evac.Wallets {
		if wRes.Status != "executed" || wRes.TxSignature == "" {
			t.Fatalf("expected executed evacuation for %s, got %+v", wRes.WalletName, wRes)
		}
	}

	// 4. DeFi curated pools must never duplicate onchain.SOL as TokenAMint for WENSAT/SOL or FCOD/SOL.
	pools := curatedSolanaDeFiPools()
	for _, p := range pools {
		if (p.ID == "meteora-wensat-sol" || p.ID == "meteora-fcode-sol") && p.TokenAMint == onchain.SOL {
			t.Fatalf("pool %s still uses placeholder SOL mint as TokenAMint", p.ID)
		}
	}
}
