package custody

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestCustodyPhase1CHyperliquidModifySpotAndBoundStepUp(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	nowTime := time.Unix(1_860_000_000, 0).UTC()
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

	const ownerPass = "phase1c-signer-owner-pass-2026"
	if err := svc.ConfigureOwnerAuth(ctx, ownerPass); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}
	if _, _, wErr := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "*"); !errors.Is(wErr, ErrOwnerAuthRequired) {
		t.Fatalf("expected wildcard hyperliquid-key proof to be rejected, got %v", wErr)
	}
	regProof, _, err := appCli.AuthorizeOwnerAction(ctx, ownerPass, "hyperliquid-key", "ven_hl_p1c")
	if err != nil {
		t.Fatalf("AuthorizeOwnerAction: %v", err)
	}
	if _, err := appCli.RegisterHyperliquidAgentKey(WithOwnerProof(ctx, regProof), HyperliquidKeyRegisterRequest{
		AccountID:                "ven_hl_p1c",
		AgentPrivateKey:          "0x1111111111111111111111111111111111111111111111111111111111111111",
		Network:                  "testnet",
		AllowedAssets:            []string{"BTC", "HYPE/USDC"},
		AllowedAssetIndices:      map[string]uint32{"BTC": 0, "HYPE/USDC": 10107},
		MaxLeverage:              10,
		MaxNotionalMicroUSD:      2_000_000_000,
		MaxDailyNotionalMicroUSD: 10_000_000_000,
		MaxPriceBpsDeviation:     500,
		AutoApproveMaxMicroUSD:   200_000_000,
	}); err != nil {
		t.Fatalf("RegisterHyperliquidAgentKey: %v", err)
	}

	pol := venuecrypto.HyperliquidPolicy{
		Version:   1,
		Network:   "testnet",
		ExpiresAt: nowTime.Unix() + 300,
	}

	// 1. Auto-approve small order succeeds without owner proof, while trigger order digest differs from plain order.
	smallOrder := venuecrypto.HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              true,
		LimitPrice:         "95000",
		ReferenceMarkPrice: "95000",
		Size:               "0.001", // $95 <= $200 auto-approve
		Leverage:           3,
		TimeInForce:        "Gtc",
		Grouping:           "na",
		Nonce:              1,
		ExpiresAt:          nowTime.Unix() + 120,
	}
	smallTrig := smallOrder
	smallTrig.ReduceOnly = true
	smallTrig.Grouping = "positionTpsl"
	smallTrig.Trigger = &venuecrypto.HyperliquidOrderTrigger{
		IsMarket:     true,
		TriggerPrice: "98000",
		TPSL:         "tp",
	}
	if HyperliquidOrderProofDigest("ven_hl_p1c", smallOrder, pol) == HyperliquidOrderProofDigest("ven_hl_p1c", smallTrig, pol) {
		t.Fatal("expected trigger order proof digest to differ from non-trigger order")
	}

	// 2. Spot asset index (>= 10000) succeeds on SignHyperliquidOrder with lev=1, fails on SignHyperliquidUpdateLeverage.
	spotOrder := venuecrypto.HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "HYPE/USDC",
		AssetIndex:         10107,
		IsBuy:              true,
		IsCross:            false,
		LimitPrice:         "26.4",
		ReferenceMarkPrice: "26.4",
		Size:               "2", // $52.80 <= $200 auto-approve
		Leverage:           1,
		ReduceOnly:         false,
		TimeInForce:        "Gtc",
		Grouping:           "na",
		Nonce:              1,
		ExpiresAt:          nowTime.Unix() + 120,
	}
	if _, err := appCli.SignHyperliquidOrder(ctx, "ven_hl_p1c", spotOrder, pol); err != nil {
		t.Fatalf("expected auto-approved spot SignHyperliquidOrder to succeed: %v", err)
	}
	badSpotLev := venuecrypto.HyperliquidUpdateLeverageIntent{
		Network:    "testnet",
		Asset:      "HYPE/USDC",
		AssetIndex: 10107,
		Leverage:   2,
		IsCross:    false,
		Nonce:      2,
		ExpiresAt:  nowTime.Unix() + 120,
	}
	levProof, _, _ := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_p1c", HyperliquidLeverageProofDigest("ven_hl_p1c", badSpotLev, pol))
	if _, err := appCli.SignHyperliquidUpdateLeverage(WithOwnerProof(ctx, levProof), "ven_hl_p1c", badSpotLev, pol); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected spot updateLeverage to fail with ErrPolicyDenied, got %v", err)
	}

	// 3. SignHyperliquidModify enforces bound owner proof above auto-approve threshold & monotonic nonce.
	modIntent := venuecrypto.HyperliquidModifyIntent{
		OrderID: 55501,
		Order: venuecrypto.HyperliquidOrderIntent{
			Network:            "testnet",
			Asset:              "BTC",
			AssetIndex:         0,
			IsBuy:              true,
			LimitPrice:         "95000",
			ReferenceMarkPrice: "95000",
			Size:               "0.01", // $950 > $200 auto-approve
			Leverage:           3,
			TimeInForce:        "Gtc",
			Grouping:           "na",
			Nonce:              2,
			ExpiresAt:          nowTime.Unix() + 120,
		},
	}
	if _, err := appCli.SignHyperliquidModify(ctx, "ven_hl_p1c", modIntent, pol); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected SignHyperliquidModify without bound proof to return ErrOwnerAuthRequired, got %v", err)
	}
	wrongOID := modIntent
	wrongOID.OrderID = 55502
	wrongProof, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_p1c", HyperliquidModifyProofDigest("ven_hl_p1c", wrongOID, pol))
	if err != nil {
		t.Fatalf("AuthorizeOwnerActionBound(wrongOID): %v", err)
	}
	if _, err := appCli.SignHyperliquidModify(WithOwnerProof(ctx, wrongProof), "ven_hl_p1c", modIntent, pol); !errors.Is(err, ErrOwnerAuthRequired) {
		t.Fatalf("expected mismatched modify digest (wrong OrderID) to fail with ErrOwnerAuthRequired, got %v", err)
	}
	modProof, _, err := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_p1c", HyperliquidModifyProofDigest("ven_hl_p1c", modIntent, pol))
	if err != nil {
		t.Fatalf("AuthorizeOwnerActionBound(modIntent): %v", err)
	}
	signedMod, err := appCli.SignHyperliquidModify(WithOwnerProof(ctx, modProof), "ven_hl_p1c", modIntent, pol)
	if err != nil || signedMod.Nonce != 2 {
		t.Fatalf("expected SignHyperliquidModify to succeed, got signed=%+v err=%v", signedMod, err)
	}

	// PR S1b: SignHyperliquidModify MUST atomically increment hyperliquid_daily_usage so a
	// compromised caller cannot bypass MaxDailyNotionalMicroUSD via repeated upsize modifies.
	keysAfterMod, err := appCli.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(keysAfterMod) != 1 {
		t.Fatalf("ListHyperliquidAgentKeys: %v (%+v)", err, keysAfterMod)
	}
	spentBefore := keysAfterMod[0].DailySpentMicroUSD
	nextMod := modIntent
	nextMod.Order.Nonce = 3
	nextMod.Order.LimitPrice = "94900"
	nextProof, _, pErr := appCli.AuthorizeOwnerActionBound(ctx, ownerPass, "hyperliquid-sign", "ven_hl_p1c", HyperliquidModifyProofDigest("ven_hl_p1c", nextMod, pol))
	if pErr != nil {
		t.Fatalf("AuthorizeOwnerActionBound(mod 3): %v", pErr)
	}
	signedNext, mErr := appCli.SignHyperliquidModify(WithOwnerProof(ctx, nextProof), "ven_hl_p1c", nextMod, pol)
	if mErr != nil {
		t.Fatalf("modify 3 failed unexpectedly: %v", mErr)
	}
	keysAfterMod2, err := appCli.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(keysAfterMod2) != 1 {
		t.Fatalf("ListHyperliquidAgentKeys(after): %v", err)
	}
	if keysAfterMod2[0].DailySpentMicroUSD != spentBefore+signedNext.NotionalMicroUSD {
		t.Fatalf("expected modify to increment daily spent by %d (from %d to %d), got %d",
			signedNext.NotionalMicroUSD, spentBefore, spentBefore+signedNext.NotionalMicroUSD, keysAfterMod2[0].DailySpentMicroUSD)
	}
}
