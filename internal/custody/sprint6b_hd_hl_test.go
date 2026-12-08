package custody

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestSprint6BHDRootsAndHyperliquidCustodyV2OverIPC(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	svc, err := NewService(Config{
		DataDir:     dir,
		FixtureMode: true,
		FastKDF:     true,
		Now:         func() time.Time { return time.Unix(1_800_000_000, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	srv, err := StartSocketServer(svc)
	if err != nil {
		t.Fatalf("StartSocketServer: %v", err)
	}
	defer srv.Close(ctx)

	cli, err := NewSocketClient(srv.SocketPath())
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}

	// 1. Create HD cluster, derive next child wallet, export encrypted HD root, and restore into a fresh vault.
	const testRPC = "https://api.devnet.solana.com"
	rootID, initialWallets, err := cli.CreateNativeWalletCluster(ctx, "Alpha", 2, RoleTrading, testRPC)
	if err != nil || len(initialWallets) != 2 {
		t.Fatalf("CreateNativeWalletCluster: root=%s n=%d err=%v", rootID, len(initialWallets), err)
	}
	w3, err := cli.DeriveNextClusterWallet(ctx, rootID, "Alpha #3", RoleTrading, testRPC)
	if err != nil {
		t.Fatalf("DeriveNextClusterWallet: %v", err)
	}
	if w3.HDRootID != rootID || w3.DerivationPath != "m/44'/501'/2'/0'" {
		t.Fatalf("unexpected derived child metadata: %+v", w3)
	}
	bh, _, err := cli.ReadWalletRecentBlockhashRPC(ctx, w3.ID)
	if err != nil || bh == ([32]byte{}) {
		t.Fatalf("ReadWalletRecentBlockhashRPC failed: bh=%x err=%v", bh, err)
	}

	archive, fp, err := cli.ExportEncryptedHDRootRecovery(ctx, rootID, "correct-horse-battery-staple", "owner")
	if err != nil || len(archive) == 0 || len(fp) != 64 {
		t.Fatalf("ExportEncryptedHDRootRecovery: len=%d fp=%s err=%v", len(archive), fp, err)
	}
	// Wrong passphrase MUST fail closed.
	if _, _, err := cli.ImportEncryptedHDRootRecovery(ctx, archive, "wrong-passphrase-1234", "Bad", 3, RoleTrading, testRPC); err == nil {
		t.Fatal("expected wrong passphrase rejection on ImportEncryptedHDRootRecovery")
	}

	dir2 := t.TempDir()
	svc2, err := NewService(Config{DataDir: dir2, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("NewService restore vault: %v", err)
	}
	defer svc2.Close()
	_, restoredWallets, err := svc2.ImportEncryptedHDRootRecovery(ctx, archive, "correct-horse-battery-staple", "Restored", 3, RoleTrading, testRPC)
	if err != nil || len(restoredWallets) != 3 {
		t.Fatalf("ImportEncryptedHDRootRecovery: n=%d err=%v", len(restoredWallets), err)
	}
	wantPubs := []string{initialWallets[0].PublicKey, initialWallets[1].PublicKey, w3.PublicKey}
	for i, want := range wantPubs {
		if restoredWallets[i].PublicKey != want {
			t.Fatalf("restored wallet[%d] pubkey mismatch: got %s want %s", i, restoredWallets[i].PublicKey, want)
		}
	}

	// 2. Native secp256k1/EIP-712 Hyperliquid Custody V2 over Unix socket IPC.
	privHex := "0x1111111111111111111111111111111111111111111111111111111111111111"
	hlPub, err := cli.RegisterHyperliquidAgentKey(ctx, HyperliquidKeyRegisterRequest{
		AccountID:           "ven_hl_testnet",
		AgentPrivateKey:     privHex,
		Network:             "testnet",
		MaxNotionalMicroUSD: 5_000_000_000, // $5,000
		MaxLeverage:         10,
	})
	if err != nil {
		t.Fatalf("RegisterHyperliquidAgentKey: %v", err)
	}
	if !strings.HasPrefix(hlPub.AgentAddress, "0x") || len(hlPub.AgentAddress) != 42 {
		t.Fatalf("unexpected derived Hyperliquid agent address: %+v", hlPub)
	}
	keys, err := cli.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].AccountID != "ven_hl_testnet" {
		t.Fatalf("ListHyperliquidAgentKeys: %+v err=%v", keys, err)
	}

	pol := venuecrypto.HyperliquidPolicy{
		Version:                   1,
		Network:                   "testnet",
		AllowedAssets:             []string{"BTC"},
		MaxLeverage:               5,
		MaxNotionalMicroUSD:       1_000_000_000,
		MaxOrderPriceBpsDeviation: 500,
		ExpiresAt:                 1_800_000_300,
	}
	orderIntent := venuecrypto.HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              true,
		LimitPrice:         "50000",
		Size:               "0.01",
		ReferenceMarkPrice: "50000",
		Leverage:           3,
		TimeInForce:        "Gtc",
		Grouping:           "na",
		Nonce:              1001,
		ExpiresAt:          1_800_000_120,
	}
	signed, err := cli.SignHyperliquidOrder(ctx, "ven_hl_testnet", orderIntent, pol)
	if err != nil {
		t.Fatalf("SignHyperliquidOrder: %v", err)
	}
	// Cryptographically verify the EIP-712 ECDSA signature recovers hlPub.AgentAddress!
	digRaw, _ := hex.DecodeString(strings.TrimPrefix(signed.TypedDataDigest, "0x"))
	var dig32 [32]byte
	copy(dig32[:], digRaw)
	ecSig, err := venuecrypto.ParseECDSASignature(signed.SignatureHex)
	if err != nil {
		t.Fatalf("ParseECDSASignature: %v", err)
	}
	if err := venuecrypto.VerifySecp256k1Signature(hlPub.AgentAddress, dig32, ecSig); err != nil {
		t.Fatalf("VerifySecp256k1Signature failed: %v", err)
	}

	// Replayed/non-increasing nonce MUST fail closed!
	if _, err := cli.SignHyperliquidOrder(ctx, "ven_hl_testnet", orderIntent, pol); err == nil || !strings.Contains(err.Error(), "must strictly exceed") {
		t.Fatalf("expected monotonic nonce replay rejection, got %v", err)
	}

	// Update leverage & Cancel with strictly increasing nonces succeed.
	if _, err := cli.SignHyperliquidUpdateLeverage(ctx, "ven_hl_testnet", venuecrypto.HyperliquidUpdateLeverageIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, Leverage: 4, IsCross: false, Nonce: 1002, ExpiresAt: 1_800_000_120,
	}, pol); err != nil {
		t.Fatalf("SignHyperliquidUpdateLeverage: %v", err)
	}
	if _, err := cli.SignHyperliquidCancel(ctx, "ven_hl_testnet", venuecrypto.HyperliquidCancelIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, OrderID: 777, Nonce: 1003, ExpiresAt: 1_800_000_120,
	}, pol); err != nil {
		t.Fatalf("SignHyperliquidCancel: %v", err)
	}

	// Mainnet Hyperliquid signing MUST fail closed when AllowMainnetCustody is false (default).
	if _, err := cli.RegisterHyperliquidAgentKey(ctx, HyperliquidKeyRegisterRequest{
		AccountID:       "ven_hl_mainnet",
		AgentPrivateKey: privHex,
		Network:         "mainnet",
		MaxLeverage:     5,
	}); err != nil {
		t.Fatalf("RegisterHyperliquidAgentKey(mainnet): %v", err)
	}
	mainPol := pol
	mainPol.Network = "mainnet"
	mainIntent := orderIntent
	mainIntent.Network = "mainnet"
	mainIntent.Nonce = 2001
	if _, err := cli.SignHyperliquidOrder(ctx, "ven_hl_mainnet", mainIntent, mainPol); err == nil || !strings.Contains(err.Error(), "mainnet Hyperliquid custody signing is locked") {
		t.Fatalf("expected mainnet Hyperliquid fail-closed lock, got %v", err)
	}

	// UpdateHyperliquidAgentKeyPolicy syncs tightened limits & Frozen zeroes AutoApproveMaxMicroUSD.
	updatedPol, err := cli.UpdateHyperliquidAgentKeyPolicy(ctx, "ven_hl_testnet", HyperliquidKeyPolicyUpdateRequest{
		MaxNotionalMicroUSD:      300_000_000,
		MaxDailyNotionalMicroUSD: 1_500_000_000,
		MaxLeverage:              8,
		AllowedAssets:            []string{"BTC", "SOL"},
		AutoApproveMaxMicroUSD:   200_000_000,
		Frozen:                   false,
	})
	if err != nil || updatedPol.MaxLeverage != 8 || updatedPol.MaxNotionalMicroUSD != 300_000_000 || updatedPol.AutoApproveMaxMicroUSD != 200_000_000 {
		t.Fatalf("UpdateHyperliquidAgentKeyPolicy: got %+v err=%v", updatedPol, err)
	}
	frozenPol, err := cli.UpdateHyperliquidAgentKeyPolicy(ctx, "ven_hl_testnet", HyperliquidKeyPolicyUpdateRequest{
		MaxNotionalMicroUSD:      300_000_000,
		MaxDailyNotionalMicroUSD: 1_500_000_000,
		MaxLeverage:              8,
		AutoApproveMaxMicroUSD:   200_000_000,
		Frozen:                   true,
	})
	if err != nil || frozenPol.AutoApproveMaxMicroUSD != 0 {
		t.Fatalf("expected Frozen=true to zero AutoApproveMaxMicroUSD, got %+v err=%v", frozenPol, err)
	}

	// Delete removes the sealed key cleanly.
	deleted, err := cli.DeleteHyperliquidAgentKey(ctx, "ven_hl_testnet")
	if err != nil || !deleted {
		t.Fatalf("DeleteHyperliquidAgentKey: deleted=%t err=%v", deleted, err)
	}
	if _, err := cli.VerifyAuditChain(ctx); err != nil {
		t.Fatalf("VerifyAuditChain failed: %v", err)
	}
}

func TestP4HyperliquidPolicyPreservesIndicesAndEnforcesFrozenAndSocketEVMQuota(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		FastKDF:     true,
		Now:         func() time.Time { return time.Unix(1_800_000_000, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer func() { _ = svc.Close() }()

	_, err = svc.RegisterHyperliquidAgentKey(ctx, HyperliquidKeyRegisterRequest{
		AccountID:            "ven_hl_preserve",
		Network:              "testnet",
		AgentPrivateKey:      "0x1111111111111111111111111111111111111111111111111111111111111111",
		MaxNotionalMicroUSD:  500_000_000,
		MaxLeverage:          10,
		AllowedAssets:        []string{"BTC"},
		AllowedAssetIndices:  map[string]uint32{"BTC": 0},
		MaxPriceBpsDeviation: 750,
	})
	if err != nil {
		t.Fatalf("RegisterHyperliquidAgentKey: %v", err)
	}

	// Update omitting AllowedAssetIndices and MaxPriceBpsDeviation must preserve prior values.
	upd, err := svc.UpdateHyperliquidAgentKeyPolicy(ctx, "ven_hl_preserve", HyperliquidKeyPolicyUpdateRequest{
		MaxNotionalMicroUSD:      600_000_000,
		MaxDailyNotionalMicroUSD: 2_000_000_000,
		MaxLeverage:              8,
		AllowedAssets:            []string{"BTC"},
		AutoApproveMaxMicroUSD:   250_000_000,
		Frozen:                   false,
	})
	if err != nil {
		t.Fatalf("UpdateHyperliquidAgentKeyPolicy: %v", err)
	}
	if upd.MaxPriceBpsDeviation != 750 || upd.AllowedAssetIndices["BTC"] != 0 || upd.Frozen {
		t.Fatalf("expected MaxPriceBpsDeviation=750, AllowedAssetIndices[BTC]=0, Frozen=false; got %+v", upd)
	}

	// Freezing must persist Frozen=true and block SignHyperliquidOrder at signer level.
	frz, err := svc.UpdateHyperliquidAgentKeyPolicy(ctx, "ven_hl_preserve", HyperliquidKeyPolicyUpdateRequest{
		MaxNotionalMicroUSD:      600_000_000,
		MaxDailyNotionalMicroUSD: 2_000_000_000,
		MaxLeverage:              8,
		AllowedAssets:            []string{"BTC"},
		Frozen:                   true,
	})
	if err != nil || !frz.Frozen || frz.AutoApproveMaxMicroUSD != 0 {
		t.Fatalf("expected Frozen=true and AutoApproveMaxMicroUSD=0, got %+v err=%v", frz, err)
	}
	if _, sErr := svc.SignHyperliquidOrder(ctx, "ven_hl_preserve", venuecrypto.HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              true,
		LimitPrice:         "50000",
		Size:               "0.01",
		ReferenceMarkPrice: "50000",
		Leverage:           2,
		TimeInForce:        "Gtc",
		Grouping:           "na",
		Nonce:              1001,
		ExpiresAt:          1_800_000_120,
	}, venuecrypto.HyperliquidPolicy{Version: 1, Network: "testnet"}); sErr == nil || !strings.Contains(sErr.Error(), "is frozen") {
		t.Fatalf("expected frozen Hyperliquid order rejected with 'is frozen', got %v", sErr)
	}

	// Regression check #3: /v1/evm/* balance paths must NOT hit Solana Helius quota tagging.
	if m, ok := socketPathRPCQuotaMethod("GET", "/v1/evm/wallets/evm-1/balance"); ok || m != "" {
		t.Fatalf("expected /v1/evm/.../balance to skip Solana quota check, got (%q, %v)", m, ok)
	}
	if m, ok := socketPathRPCQuotaMethod("GET", "/v1/wallets/sol-1/balance"); !ok || m != "getAssetsByOwner" {
		t.Fatalf("expected /v1/wallets/.../balance to still tag getAssetsByOwner, got (%q, %v)", m, ok)
	}
}
