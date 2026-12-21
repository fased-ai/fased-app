package custody

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestSection3APolicyTighterOrEqualGuards(t *testing.T) {
	t.Parallel()

	base := DefaultBaselinePolicy(RoleTrading)
	base.DailyLossCapUSD = 200
	base.MaxDailyUSD = 500
	base.AllowAnySwapToken = true
	base.TokenCaps = []AssetCap{
		{Mint: onchain.USDC, Symbol: "USDC", Decimals: 6, MaxPerTxRaw: 100_000_000, MaxDailyRaw: 500_000_000},
	}

	// 1. Setting DailyLossCapUSD back to 0 (unlimited) when prev > 0 MUST NOT count as tighter/equal.
	noDailyLoss := base
	noDailyLoss.DailyLossCapUSD = 0
	if IsPolicyTighterOrEqual(base, noDailyLoss) {
		t.Fatalf("expected DailyLossCapUSD 200 -> 0 to be rejected by IsPolicyTighterOrEqual")
	}

	// 2. Deleting a restrictive per-mint cap while AllowAnySwapToken=true or MaxDailyUSD>0 widens spend on that mint.
	droppedTokenCap := base
	droppedTokenCap.TokenCaps = nil
	if IsPolicyTighterOrEqual(base, droppedTokenCap) {
		t.Fatalf("expected dropping TokenCaps while AllowAnySwapToken=true to fail IsPolicyTighterOrEqual")
	}

	droppedWithUSD := base
	droppedWithUSD.AllowAnySwapToken = false
	droppedWithUSD.TokenCaps = nil
	if IsPolicyTighterOrEqual(base, droppedWithUSD) {
		t.Fatalf("expected dropping TokenCaps while MaxDailyUSD>0 to fail IsPolicyTighterOrEqual")
	}

	// 3. Keeping the token cap with equal/lower limits remains valid.
	tighter := base
	tighter.DailyLossCapUSD = 150
	tighter.TokenCaps = []AssetCap{
		{Mint: onchain.USDC, Symbol: "USDC", Decimals: 6, MaxPerTxRaw: 50_000_000, MaxDailyRaw: 200_000_000},
	}
	if !IsPolicyTighterOrEqual(base, tighter) {
		t.Fatalf("expected strictly tighter policy to satisfy IsPolicyTighterOrEqual")
	}
}

func TestSection3AExecuteBatchDrainGuards(t *testing.T) {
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
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	appSrv, err := StartSocketServerAt(svc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = appSrv.Close(ctx) })

	appCli, err := NewSocketClient(appSrv.SocketPath())
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	const ownerPass = "batch-guard-owner-pass-2026"
	if err := svc.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}

	src, err := appCli.CreateNativeWallet(ctx, "Batch Src", RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet(src): %v", err)
	}
	vault, err := appCli.CreateNativeWallet(ctx, "Batch Vault", RoleVault, OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet(vault): %v", err)
	}
	extPub, _, _ := ed25519.GenerateKey(rand.Reader)
	extAddr := Base58Encode(extPub)

	pol := src.Policy
	pol.Frozen = false
	pol.Operations = []string{"solana.nativeTransfer", "solana.batchNativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget}
	pol.Destinations = []string{extAddr}
	pol.SOLCap.MaxPerTxRaw = 1_000_000_000
	pol.SOLCap.MaxDailyRaw = 5_000_000_000
	polHash := pol
	polHash.Role = src.Role
	polHash.Version = src.Policy.Version + 1
	polProof, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "policy", src.ID, ComputePolicyHash(polHash))
	if err != nil {
		t.Fatalf("AuthorizeOwnerActionBound(policy): %v", err)
	}
	src, err = appCli.UpdatePolicy(WithOwnerProof(ctx, polProof), src.ID, pol, true, src.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	batchProof, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "execute-batch", "*")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction(execute-batch): %v", err)
	}

	// 1. Prepare review to extAddr while temporarily allowlisted, then tighten policy removing extAddr
	//    (tightening is allowed without owner proof); execute-batch MUST still refuse non-owned external destination.
	extRev, err := appCli.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    src.ID,
		Operation:   "solana.nativeTransfer",
		Destination: extAddr,
		AmountRaw:   10_000_000,
	})
	if err != nil {
		t.Fatalf("PrepareReview(ext): %v", err)
	}
	tightPol := src.Policy
	tightPol.Destinations = nil
	if _, err := appCli.UpdatePolicy(ctx, src.ID, tightPol, false, src.Policy.PolicyHash, "tighten"); err != nil {
		t.Fatalf("UpdatePolicy(tighten): %v", err)
	}
	if _, err := appCli.ExecuteNativeReview(WithOwnerProof(ctx, batchProof), src.ID, extRev.ID, "batch-consolidate"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected execute-batch consolidate to un-allowlisted external destination to fail, got %v", err)
	}

	// 2. AllowBridgeDeposit=true MUST be rejected for execute-batch wildcard proof even if destination is owned.
	bridgeRev, err := appCli.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:           src.ID,
		Operation:          "solana.nativeTransfer",
		Destination:        vault.PublicKey,
		AmountRaw:          10_000_000,
		AllowBridgeDeposit: true,
	})
	if err != nil {
		t.Fatalf("PrepareReview(bridge): %v", err)
	}
	if _, err := appCli.ExecuteNativeReview(WithOwnerProof(ctx, batchProof), src.ID, bridgeRev.ID, "batch-consolidate"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected AllowBridgeDeposit=true execute-batch to fail, got %v", err)
	}

	// 3. Owned-wallet consolidation without AllowBridgeDeposit succeeds cleanly ONLY with a manifest-bound execute-batch proof.
	ownRev, err := appCli.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    src.ID,
		Operation:   "solana.nativeTransfer",
		Destination: vault.PublicKey,
		AmountRaw:   10_000_000,
	})
	if err != nil {
		t.Fatalf("PrepareReview(own): %v", err)
	}
	// Unbound wildcard execute-batch proof MUST be rejected even for owned destination.
	if _, err := appCli.ExecuteNativeReview(WithOwnerProof(ctx, batchProof), src.ID, ownRev.ID, "batch-consolidate"); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected unbound execute-batch proof rejected even for owned destination, got %v", err)
	}
	manifestDigest, err := appCli.RegisterBatchManifest(ctx, "batch-consolidate", []BatchManifestItem{
		{WalletID: src.ID, ReviewID: ownRev.ID, Operation: ownRev.Operation, TxDigest: ownRev.TxDigest},
	})
	if err != nil {
		t.Fatalf("RegisterBatchManifest(own): %v", err)
	}
	boundBatchProof, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "execute-batch", "*", manifestDigest)
	if err != nil {
		t.Fatalf("AuthorizeOwnerActionBound(execute-batch): %v", err)
	}
	if _, err := appCli.ExecuteNativeReview(WithOwnerProof(ctx, boundBatchProof), src.ID, ownRev.ID, "batch-consolidate"); err != nil {
		t.Fatalf("expected owned-wallet batch-consolidate with manifest-bound execute-batch proof to succeed, got %v", err)
	}
}

func TestSection3AHyperliquidHardening(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	nowTime := time.Unix(1_850_000_000, 0).UTC()
	dir := t.TempDir()

	svc, err := NewService(Config{
		DataDir:          dir,
		FixtureMode:      true,
		FastKDF:          true,
		RequireOwnerAuth: true,
		Now:              func() time.Time { return nowTime },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	appSrv, err := StartSocketServerAt(svc, filepath.Join(dir, "app.sock"), os.Getuid(), 0o600)
	if err != nil {
		t.Fatalf("StartSocketServerAt: %v", err)
	}
	t.Cleanup(func() { _ = appSrv.Close(ctx) })

	appCli, err := NewSocketClient(appSrv.SocketPath())
	if err != nil {
		t.Fatalf("NewSocketClient: %v", err)
	}
	const ownerPass = "hl-hardening-owner-pass-2026"
	if err := svc.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}

	pinnedVault := "0x2222222222222222222222222222222222222222"
	otherVault := "0x3333333333333333333333333333333333333333"
	if _, _, wErr := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "*"); !errors.Is(wErr, ErrOwnerAuthRequired) {
		t.Fatalf("expected wildcard hyperliquid-key to be rejected, got %v", wErr)
	}
	regProof, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "ven_hl_pinned")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction(hyperliquid-key): %v", err)
	}
	hlPub, err := appCli.RegisterHyperliquidAgentKey(WithOwnerProof(ctx, regProof), HyperliquidKeyRegisterRequest{
		AccountID:                "ven_hl_pinned",
		AgentPrivateKey:          "0x1111111111111111111111111111111111111111111111111111111111111111",
		Network:                  "testnet",
		VaultAddress:             pinnedVault,
		AllowedAssets:            []string{"BTC"},
		AllowedAssetIndices:      map[string]uint32{"BTC": 0},
		MaxLeverage:              5,
		MaxNotionalMicroUSD:      1_000_000_000,
		MaxDailyNotionalMicroUSD: 5_000_000_000,
		MaxPriceBpsDeviation:     300,
		AutoApproveMaxMicroUSD:   200_000_000,
	})
	if err != nil {
		t.Fatalf("RegisterHyperliquidAgentKey: %v", err)
	}
	if !strings.EqualFold(hlPub.VaultAddress, pinnedVault) || hlPub.AllowedAssetIndices["BTC"] != 0 {
		t.Fatalf("unexpected persisted VaultAddress/AllowedAssetIndices: %+v", hlPub)
	}

	pinnedPol := venuecrypto.HyperliquidPolicy{
		Version:      1,
		Network:      "testnet",
		VaultAddress: pinnedVault,
		ExpiresAt:    nowTime.Unix() + 300,
	}

	// 0. Wildcard "hyperliquid-sign" ("*") MUST be rejected by owner auth.
	if _, _, wErr := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-sign", "*"); !errors.Is(wErr, ErrOwnerAuthRequired) {
		t.Fatalf("expected wildcard hyperliquid-sign authorization to fail, got %v", wErr)
	}

	// 1. /sign-leverage MUST require owner proof when owner auth is enforced.
	levIntent := venuecrypto.HyperliquidUpdateLeverageIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, Leverage: 3, IsCross: true, Nonce: 1, ExpiresAt: nowTime.Unix() + 300,
	}
	if _, err := appCli.SignHyperliquidUpdateLeverage(ctx, "ven_hl_pinned", levIntent, pinnedPol); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected /sign-leverage without owner proof to fail, got %v", err)
	}
	levDig := HyperliquidLeverageProofDigest("ven_hl_pinned", levIntent, pinnedPol)
	levProof, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_pinned", levDig)
	if err != nil {
		t.Fatalf("AuthorizeOwnerActionBound(leverage): %v", err)
	}
	if _, err := appCli.SignHyperliquidUpdateLeverage(WithOwnerProof(ctx, levProof), "ven_hl_pinned", levIntent, pinnedPol); err != nil {
		t.Fatalf("expected bound /sign-leverage proof to succeed, got %v", err)
	}

	// 2. /sign-order proof bound to orderA MUST fail when replayed on tampered orderB.
	orderA := venuecrypto.HyperliquidOrderIntent{
		Network: "testnet", Asset: "BTC", AssetIndex: 0, IsBuy: true,
		LimitPrice: "50000", Size: "0.01", ReferenceMarkPrice: "50000", // $500 > $200 auto-approve
		Leverage: 3, TimeInForce: "Gtc", Grouping: "na", Nonce: 2, ExpiresAt: nowTime.Unix() + 300,
	}
	orderB := orderA
	orderB.LimitPrice = "51000"
	orderDigA := HyperliquidOrderProofDigest("ven_hl_pinned", orderA, pinnedPol)
	orderProofA, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_pinned", orderDigA)
	if err != nil {
		t.Fatalf("AuthorizeOwnerActionBound(order): %v", err)
	}
	if _, err := appCli.SignHyperliquidOrder(WithOwnerProof(ctx, orderProofA), "ven_hl_pinned", orderB, pinnedPol); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected order digest binding mismatch on tampered orderB, got %v", err)
	}

	// 3. Mismatched or omitted VaultAddress MUST be rejected when VaultAddress is pinned.
	badVaultPol := pinnedPol
	badVaultPol.VaultAddress = otherVault
	badDig := HyperliquidOrderProofDigest("ven_hl_pinned", orderA, badVaultPol)
	badProof, _, _ := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_pinned", badDig)
	if _, err := appCli.SignHyperliquidOrder(WithOwnerProof(ctx, badProof), "ven_hl_pinned", orderA, badVaultPol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected mismatched policy.VaultAddress to fail with ErrPolicyDenied, got %v", err)
	}

	noVaultPol := pinnedPol
	noVaultPol.VaultAddress = ""
	noVaultDig := HyperliquidOrderProofDigest("ven_hl_pinned", orderA, noVaultPol)
	noVaultProof, _, _ := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_pinned", noVaultDig)
	if _, err := appCli.SignHyperliquidOrder(WithOwnerProof(ctx, noVaultProof), "ven_hl_pinned", orderA, noVaultPol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected omitted policy.VaultAddress on vault-pinned key to fail, got %v", err)
	}

	// 4. Mismatched AssetIndex for pinned Asset ("BTC": 0 vs 7) MUST be rejected.
	wrongIdxOrder := orderA
	wrongIdxOrder.AssetIndex = 7
	wrongIdxDig := HyperliquidOrderProofDigest("ven_hl_pinned", wrongIdxOrder, pinnedPol)
	wrongIdxProof, _, _ := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_pinned", wrongIdxDig)
	if _, err := appCli.SignHyperliquidOrder(WithOwnerProof(ctx, wrongIdxProof), "ven_hl_pinned", wrongIdxOrder, pinnedPol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected wrong AssetIndex to be rejected, got %v", err)
	}

	// 5. Valid pinned order with fresh bound proof succeeds.
	validProofA, _, _ := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_pinned", orderDigA)
	if _, err := appCli.SignHyperliquidOrder(WithOwnerProof(ctx, validProofA), "ven_hl_pinned", orderA, pinnedPol); err != nil {
		t.Fatalf("expected valid pinned HL order to succeed, got %v", err)
	}
}

func TestSection3AFailClosedStoreAndSigningInvariants(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	nowUnix := int64(1_850_000_000)
	dir := t.TempDir()

	svc, err := NewService(Config{
		DataDir:     dir,
		FixtureMode: true,
		FastKDF:     true,
		Now:         func() time.Time { return time.Unix(nowUnix, 0).UTC() },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "Swap Valuation", RoleTrading, OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	extDestPub, _, _ := ed25519.GenerateKey(rand.Reader)
	extDestAddr := Base58Encode(extDestPub)
	pol := w.Policy
	pol.Frozen = false
	pol.MaxDailyUSD = 50
	pol.AllowAnySwapToken = true
	pol.SOLCap.MaxPerTxRaw = 20_000_000_000
	pol.SOLCap.MaxDailyRaw = 20_000_000_000
	pol.Operations = []string{"jupiter.swap", "solana.nativeTransfer"}
	pol.Programs = []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, SolanaJupiterV6Program}
	pol.Destinations = []string{extDestAddr}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// 1. SOL -> USDC swap MUST take max(SOL_USD, USDC_USD, req.EstimatedUSD).
	// Input 10 SOL (~$1500+) -> Output 20 USDC ($20) MUST exceed MaxDailyUSD ($50)!
	bh := Base58Encode([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32})
	poolPub, _, _ := ed25519.GenerateKey(rand.Reader)
	srcATA, _ := onchain.TokenAccount(w.PublicKey, onchain.SOL)
	dstATA, _ := onchain.TokenAccount(w.PublicKey, onchain.USDC)
	routeData := make([]byte, 39)
	copy(routeData[:8], []byte{187, 100, 250, 204, 49, 196, 175, 20})
	binary.LittleEndian.PutUint64(routeData[8:], 10_000_000_000) // 10 SOL
	binary.LittleEndian.PutUint64(routeData[16:], 20_000_000)    // 20 USDC
	binary.LittleEndian.PutUint16(routeData[24:], 50)
	binary.LittleEndian.PutUint32(routeData[30:], 1)
	drainQuote := &onchain.Quote{
		Version:        onchain.Version,
		Owner:          w.PublicKey,
		InputMint:      onchain.SOL,
		OutputMint:     onchain.USDC,
		Amount:         "10000000000",
		Output:         "20000000",
		MinimumOutput:  "19900000",
		SlippageBPS:    50,
		MaxFeeLamports: 100_000,
		FeeLamports:    5000,
		Blockhash:      bh,
		Instructions: []onchain.Instruction{{
			ProgramID: SolanaJupiterV6Program,
			Accounts: []onchain.Meta{
				{Pubkey: w.PublicKey, IsSigner: true, IsWritable: true},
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
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:     w.ID,
		Operation:    "jupiter.swap",
		Mint:         onchain.SOL,
		OutputMint:   onchain.USDC,
		Decimals:     9,
		JupiterQuote: drainQuote,
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected 10 SOL -> 20 USDC swap to be rejected by $50 MaxDailyUSD using max() valuation, got %v", err)
	}

	// 2. recheckReviewAndWalletLocked MUST reject expired reviews, frozen wallets, and global freeze.
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   "solana.nativeTransfer",
		Destination: extDestAddr,
		AmountRaw:   1_000_000,
	})
	if err != nil {
		t.Fatalf("PrepareReview: %v", err)
	}
	svc.mu.Lock()
	if _, err := svc.recheckReviewAndWalletLocked(ctx, w.ID, rev.ID, w.Policy.PolicyHash, ComputeConnectionsHash(w.Connections)); err != nil {
		svc.mu.Unlock()
		t.Fatalf("expected valid review recheck to pass, got %v", err)
	}
	nowUnix = rev.ExpiresAt + 10
	_, expErr := svc.recheckReviewAndWalletLocked(ctx, w.ID, rev.ID, w.Policy.PolicyHash, ComputeConnectionsHash(w.Connections))
	svc.mu.Unlock()
	if !errors.Is(expErr, ErrPolicyDenied) {
		t.Fatalf("expected expired review recheck to fail closed, got %v", expErr)
	}

	// 2b. recheckReviewAndWalletLocked MUST reject expired wallet policy (Policy.ExpiresAt < now)
	// and unresolved broadcast (ErrAmbiguousState).
	nowUnix = rev.CreatedAt
	expPol := w.Policy
	expPol.ExpiresAt = nowUnix + 15
	wExp, err := svc.UpdatePolicy(ctx, w.ID, expPol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(ExpiresAt): %v", err)
	}
	rev2, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    wExp.ID,
		Operation:   "solana.nativeTransfer",
		Destination: extDestAddr,
		AmountRaw:   1_000_000,
	})
	if err != nil {
		t.Fatalf("PrepareReview(rev2): %v", err)
	}
	nowUnix = expPol.ExpiresAt + 5 // Policy expired while review (TTL >= 60s) is still un-expired
	svc.mu.Lock()
	_, polExpErr := svc.recheckReviewAndWalletLocked(ctx, wExp.ID, rev2.ID, wExp.Policy.PolicyHash, ComputeConnectionsHash(wExp.Connections))
	svc.mu.Unlock()
	if !errors.Is(polExpErr, ErrPolicyDenied) {
		t.Fatalf("expected expired wallet policy recheck to fail closed, got %v", polExpErr)
	}

	nowUnix = rev2.CreatedAt
	if _, err := svc.db.ExecContext(ctx,
		`INSERT INTO ledger (id, review_id, wallet_id, cluster, state, payload_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"led-ambig-1", "rev-other", wExp.ID, "devnet", LedgerBroadcast, `{}`, nowUnix, nowUnix,
	); err != nil {
		t.Fatalf("insert unresolved ledger: %v", err)
	}
	svc.mu.Lock()
	_, ambigErr := svc.recheckReviewAndWalletLocked(ctx, wExp.ID, rev2.ID, wExp.Policy.PolicyHash, ComputeConnectionsHash(wExp.Connections))
	svc.mu.Unlock()
	if !errors.Is(ambigErr, ErrAmbiguousState) {
		t.Fatalf("expected unresolved broadcast recheck to fail with ErrAmbiguousState, got %v", ambigErr)
	}

	// 3. Blanking audit_anchor_mac MUST fail both VerifyAuditChain and SecurityStatus.
	if _, err := svc.db.ExecContext(ctx, `UPDATE signer_meta SET audit_anchor_mac = '' WHERE id = 1`); err != nil {
		t.Fatalf("blank audit_anchor_mac: %v", err)
	}
	sec, err := svc.SecurityStatus(ctx)
	if err != nil {
		t.Fatalf("SecurityStatus: %v", err)
	}
	if sec.AuditAnchorValid {
		t.Fatalf("expected SecurityStatus.AuditAnchorValid=false when audit_anchor_mac is blanked")
	}
	if _, err := svc.VerifyAuditChain(ctx); err == nil {
		t.Fatalf("expected VerifyAuditChain to fail when audit_anchor_mac is blanked")
	}

	// 4. Missing signer_meta row MUST fail closed in isGlobalFrozenLocked.
	if _, err := svc.db.ExecContext(ctx, `DELETE FROM signer_meta WHERE id = 1`); err != nil {
		t.Fatalf("delete signer_meta: %v", err)
	}
	svc.mu.Lock()
	frozen, reason := svc.isGlobalFrozenLocked(ctx)
	svc.mu.Unlock()
	if !frozen || reason == "" {
		t.Fatalf("expected missing signer_meta row to fail closed as global freeze, got frozen=%t reason=%q", frozen, reason)
	}
}

type trackingKEKSource struct {
	mu          sync.Mutex
	key         []byte
	err         error
	createCalls int
}

func (s *trackingKEKSource) Key(_ context.Context, _ string, create bool) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if create {
		s.createCalls++
	}
	if s.err != nil {
		return nil, s.err
	}
	return append([]byte(nil), s.key...), nil
}

func TestSection3AKEKCreateGatingAndProbeNoWrite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)

	src := &trackingKEKSource{key: kek}
	svc, err := NewService(Config{
		DataDir:    dir,
		DaemonMode: true,
		FastKDF:    true,
		KEKSource:  src,
	})
	if err != nil {
		t.Fatalf("NewService(create): %v", err)
	}
	_ = svc.Close()
	if src.createCalls != 1 {
		t.Fatalf("expected 1 create=true call during initial sealed vault setup, got %d", src.createCalls)
	}

	// Reopening an already-sealed vault MUST NOT call KEKSource.Key with create=true.
	src.createCalls = 0
	svc2, err := NewService(Config{
		DataDir:    dir,
		DaemonMode: true,
		FastKDF:    true,
		KEKSource:  src,
	})
	if err != nil {
		t.Fatalf("NewService(reopen): %v", err)
	}
	_ = svc2.Close()
	if src.createCalls != 0 {
		t.Fatalf("expected 0 create=true calls when reopening existing sealed vault, got %d", src.createCalls)
	}

	// resolveSigningKEK with ErrMissing returns both ErrProtectedKEKUnavailable and ErrMissing without create=true.
	missSrc := &trackingKEKSource{err: providersecrets.ErrMissing}
	_, _, rErr := resolveSigningKEK(ctx, filepath.Join(t.TempDir(), vaultDirName), Config{
		DaemonMode:   true,
		RequireOSKEK: true,
		KEKSource:    missSrc,
	}, false)
	if !errors.Is(rErr, ErrProtectedKEKUnavailable) || !errors.Is(rErr, providersecrets.ErrMissing) {
		t.Fatalf("expected wrapped ErrProtectedKEKUnavailable + ErrMissing, got %v", rErr)
	}
	if missSrc.createCalls != 0 {
		t.Fatalf("expected allowCreate=false probe not to create keychain entries, got %d", missSrc.createCalls)
	}

	// Verify ProbeOSKEKAvailable compiles cleanly and returns cleanly with non-existent dir.
	_ = ProbeOSKEKAvailable(ctx, filepath.Join(t.TempDir(), "nonexistent"))
}

type releasedSignerKeys struct {
	t          *testing.T
	instance   string
	currentErr error
}

func (s releasedSignerKeys) Key(_ context.Context, id string, create bool) ([]byte, error) {
	if create {
		s.t.Fatal("existing signer must never create keys")
	}
	if id == providersecrets.SignerKEKName {
		if s.currentErr != nil {
			return nil, s.currentErr
		}
		return bytes.Repeat([]byte{3}, 32), nil
	}
	if id != s.instance || s.currentErr == providersecrets.ErrUnavailable {
		s.t.Fatal("unexpected fallback lookup")
	}
	return bytes.Repeat([]byte{1}, 32), nil
}

func TestReleasedSignerReadOnlyRollback(t *testing.T) {
	t.Setenv("CREDENTIALS_DIRECTORY", "")
	dir := t.TempDir()
	path := filepath.Join(dir, sealedMasterKeyName)
	master := bytes.Repeat([]byte{2}, 32)
	if err := sealMasterKeyEnvelope(path, KEKOSKeychain, bytes.Repeat([]byte{1}, 32), master); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []error{providersecrets.ErrMissing, nil, providersecrets.ErrUnavailable} {
		cfg := Config{DaemonMode: true, RequireOSKEK: true, KEKSource: releasedSignerKeys{t, custodyKEKInstanceID(dir), status}}
		got, kind, err := loadExistingMasterKeyWithKEK(t.Context(), dir, cfg)
		if status == providersecrets.ErrUnavailable {
			if !errors.Is(err, ErrProtectedKEKUnavailable) || got != nil {
				t.Fatal("locked keyring must fail closed")
			}
		} else if err != nil || kind != KEKOSKeychain || !bytes.Equal(got, master) {
			t.Errorf("released signer unavailable with current status %v: %v", status, err)
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
			t.Fatal("opening the vault broke released-reader rollback")
		}
	}
}
