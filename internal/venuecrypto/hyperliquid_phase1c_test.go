package venuecrypto

import (
	"bytes"
	"testing"
	"time"
)

func TestHyperliquidPhase1CSpotTriggerModifyAndLeverage(t *testing.T) {
	t.Parallel()
	now := time.Now().Unix()

	// 1. Extended symbol validator accepts kPEPE, HYPE/USDC, and @107.
	for _, sym := range []string{"kPEPE", "HYPE/USDC", "@107", "PURR/USDC", "BTC"} {
		if !validHyperliquidAssetSymbol(sym) {
			t.Fatalf("expected validHyperliquidAssetSymbol(%q) = true", sym)
		}
	}
	for _, bad := range []string{"", "BTC USD", "bad$sym", "HYPE/"} {
		if validHyperliquidAssetSymbol(bad) {
			t.Fatalf("expected validHyperliquidAssetSymbol(%q) = false", bad)
		}
	}

	spotPolicy := HyperliquidPolicy{
		Version:                   1,
		Network:                   "testnet",
		AllowedAssets:             []string{"HYPE/USDC", "BTC"},
		MaxLeverage:               5,
		MaxNotionalMicroUSD:       2_000_000_000,
		MaxOrderPriceBpsDeviation: 500,
		ExpiresAt:                 now + 300,
	}

	// 2. Spot asset index (>= 10000) order invariants: leverage=1, !isCross, !reduceOnly.
	spotOrder := HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "HYPE/USDC",
		AssetIndex:         10107,
		IsBuy:              true,
		IsCross:            false,
		LimitPrice:         "26.5",
		ReferenceMarkPrice: "26.4",
		Size:               "2",
		Leverage:           1,
		ReduceOnly:         false,
		TimeInForce:        "Gtc",
		Grouping:           "na",
		Nonce:              10,
		ExpiresAt:          now + 120,
	}
	notional, err := ValidateHyperliquidOrderIntent(spotOrder, spotPolicy, 9, now)
	if err != nil {
		t.Fatalf("valid spot order rejected: %v", err)
	}
	if notional != 53_000_000 {
		t.Fatalf("expected spot notional 53000000 microUSD, got %d", notional)
	}
	packedSpot, err := EncodeHyperliquidOrderAction(spotOrder)
	if err != nil {
		t.Fatalf("EncodeHyperliquidOrderAction(spot): %v", err)
	}
	if len(packedSpot) == 0 {
		t.Fatal("empty packed spot order")
	}

	badLevSpot := spotOrder
	badLevSpot.Leverage = 2
	if _, err := ValidateHyperliquidOrderIntent(badLevSpot, spotPolicy, 9, now); err == nil {
		t.Fatal("expected spot order with leverage > 1 to fail")
	}
	badCrossSpot := spotOrder
	badCrossSpot.IsCross = true
	if _, err := ValidateHyperliquidOrderIntent(badCrossSpot, spotPolicy, 9, now); err == nil {
		t.Fatal("expected spot order with IsCross=true to fail")
	}
	badReduceSpot := spotOrder
	badReduceSpot.ReduceOnly = true
	if _, err := ValidateHyperliquidOrderIntent(badReduceSpot, spotPolicy, 9, now); err == nil {
		t.Fatal("expected spot order with ReduceOnly=true to fail")
	}

	// 3. updateLeverage MUST reject spot asset index (>= 10000).
	if err := ValidateHyperliquidUpdateLeverageIntent(HyperliquidUpdateLeverageIntent{
		Network:    "testnet",
		Asset:      "HYPE/USDC",
		AssetIndex: HyperliquidSpotAssetIndexOffset + 107,
		Leverage:   2,
		IsCross:    false,
		Nonce:      11,
		ExpiresAt:  now + 120,
	}, spotPolicy, 10, now); err == nil {
		t.Fatal("expected ValidateHyperliquidUpdateLeverageIntent to reject spot asset index")
	}

	// 4. Trigger TP/SL order encoding & validation (reduce-only allowed up to 5000 bps away from mark).
	trigOrder := HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              false,
		IsCross:            false,
		LimitPrice:         "115000",
		ReferenceMarkPrice: "100000",
		Size:               "0.01",
		Leverage:           3,
		ReduceOnly:         true,
		TimeInForce:        "Gtc",
		Grouping:           "positionTpsl",
		Trigger: &HyperliquidOrderTrigger{
			IsMarket:     true,
			TriggerPrice: "115000",
			TPSL:         "tp",
		},
		Nonce:     12,
		ExpiresAt: now + 120,
	}
	if _, err := ValidateHyperliquidOrderIntent(trigOrder, spotPolicy, 11, now); err != nil {
		t.Fatalf("valid reduce-only TP trigger order rejected: %v", err)
	}
	packedTrig, err := EncodeHyperliquidOrderAction(trigOrder)
	if err != nil {
		t.Fatalf("EncodeHyperliquidOrderAction(trigger): %v", err)
	}
	if !bytes.Contains(packedTrig, []byte("trigger")) || !bytes.Contains(packedTrig, []byte("triggerPx")) {
		t.Fatalf("expected trigger fields in msgpack payload, got %x", packedTrig)
	}

	badTPSL := trigOrder
	badTPSL.Trigger = &HyperliquidOrderTrigger{IsMarket: true, TriggerPrice: "115000", TPSL: "stop"}
	if _, err := ValidateHyperliquidOrderIntent(badTPSL, spotPolicy, 11, now); err == nil {
		t.Fatal("expected invalid tpsl value to fail")
	}
	farTrig := trigOrder
	farTrig.Trigger = &HyperliquidOrderTrigger{IsMarket: true, TriggerPrice: "190000", TPSL: "tp"}
	farTrig.LimitPrice = "190000"
	if _, err := ValidateHyperliquidOrderIntent(farTrig, spotPolicy, 11, now); err == nil {
		t.Fatal("expected trigger price > 5000 bps from mark to fail")
	}

	// 5. Native HL L1 modify validation & encoding (distinct ConnectionID per oid & limit price).
	modIntent := HyperliquidModifyIntent{
		OrderID: 424242,
		Order: HyperliquidOrderIntent{
			Network:            "testnet",
			Asset:              "BTC",
			AssetIndex:         0,
			IsBuy:              true,
			LimitPrice:         "95000",
			ReferenceMarkPrice: "96000",
			Size:               "0.01",
			Leverage:           3,
			TimeInForce:        "Gtc",
			Grouping:           "na",
			Nonce:              13,
			ExpiresAt:          now + 120,
		},
	}
	if _, err := ValidateHyperliquidModifyIntent(modIntent, spotPolicy, 12, now); err != nil {
		t.Fatalf("ValidateHyperliquidModifyIntent failed: %v", err)
	}
	packedModA, err := EncodeHyperliquidModifyAction(modIntent)
	if err != nil {
		t.Fatalf("EncodeHyperliquidModifyAction failed: %v", err)
	}
	if !bytes.Contains(packedModA, []byte("modify")) || !bytes.Contains(packedModA, []byte("oid")) {
		t.Fatalf("expected modify/oid keys in msgpack bytes, got %x", packedModA)
	}
	connModA, err := HyperliquidActionConnectionID(packedModA, modIntent.Order.Nonce, spotPolicy.VaultAddress)
	if err != nil {
		t.Fatalf("HyperliquidActionConnectionID(modA): %v", err)
	}

	modDiffOID := modIntent
	modDiffOID.OrderID = 424243
	packedModB, _ := EncodeHyperliquidModifyAction(modDiffOID)
	connModB, _ := HyperliquidActionConnectionID(packedModB, modDiffOID.Order.Nonce, spotPolicy.VaultAddress)
	if connModA == connModB {
		t.Fatal("expected distinct ConnectionID for distinct modify OrderID")
	}

	modZeroOID := modIntent
	modZeroOID.OrderID = 0
	if _, err := ValidateHyperliquidModifyIntent(modZeroOID, spotPolicy, 12, now); err == nil {
		t.Fatal("expected ValidateHyperliquidModifyIntent to reject OrderID=0")
	}
}
