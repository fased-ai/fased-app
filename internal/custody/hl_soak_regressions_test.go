package custody

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestHyperliquidReduceOnlyAndPositionTpslExemptFromDailyCapAndMainnetAutoApprove(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir:             t.TempDir(),
		AllowMainnetCustody: true,
		FastKDF:             true,
		AllowInsecureDevKEK: true,
		Now:                 func() time.Time { return now },
		RPCTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"BTC":"50000"}`)),
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// 1. Register a Testnet Hyperliquid agent with $50 MaxOrder, $50 MaxDaily, $50 AutoApprove (Hybrid).
	rec, err := svc.GenerateHyperliquidAgentKey(ctx, HyperliquidKeyRegisterRequest{
		AccountID:                "ven_hl_soak",
		Network:                  "testnet",
		MaxNotionalMicroUSD:      50_000_000,
		MaxDailyNotionalMicroUSD: 50_000_000,
		MaxLeverage:              10,
		AllowedAssets:            []string{"BTC"},
		MaxPriceBpsDeviation:     1000,
		AutoApproveMaxMicroUSD:   50_000_000,
	})
	if err != nil {
		t.Fatalf("GenerateHyperliquidAgentKey: %v", err)
	}
	if rec.AutoApproveMaxMicroUSD != 50_000_000 {
		t.Fatalf("expected AutoApproveMaxMicroUSD=50M, got %d", rec.AutoApproveMaxMicroUSD)
	}

	pol := venuecrypto.HyperliquidPolicy{
		Version:                   1,
		Network:                   "testnet",
		AllowedAssets:             []string{"BTC"},
		MaxNotionalMicroUSD:       50_000_000,
		MaxLeverage:               10,
		MaxOrderPriceBpsDeviation: 1000,
		ExpiresAt:                 now.Unix() + 600,
	}

	// 2. Spend $40 of the $50 daily cap opening a BTC position.
	openIntent := venuecrypto.HyperliquidOrderIntent{
		Network:            "testnet",
		Asset:              "BTC",
		AssetIndex:         0,
		IsBuy:              true,
		LimitPrice:         "50000",
		Size:               "0.0008", // $40
		ReferenceMarkPrice: "50000",
		Leverage:           5,
		TimeInForce:        "Ioc",
		Grouping:           "na",
		Nonce:              1,
		ExpiresAt:          now.Unix() + 300,
	}
	if _, err := svc.SignHyperliquidOrder(ctx, "ven_hl_soak", openIntent, pol); err != nil {
		t.Fatalf("open order should succeed: %v", err)
	}

	// 3. Another opening order ($20) must be blocked by the $50 daily cap with human USD formatting.
	secondOpen := openIntent
	secondOpen.Size = "0.0004" // $20 -> $40 + $20 = $60 > $50
	secondOpen.Nonce = 2
	if _, err := svc.SignHyperliquidOrder(ctx, "ven_hl_soak", secondOpen, pol); !errors.Is(err, ErrPolicyDenied) || !strings.Contains(err.Error(), "$50.00") || !strings.Contains(err.Error(), "daily cap") {
		t.Fatalf("expected human USD daily cap rejection, got %v", err)
	}

	// 4. ReduceOnly close ($40) MUST succeed even with only $10 daily cap left, and MUST NOT increment daily spent.
	closeIntent := openIntent
	closeIntent.IsBuy = false
	closeIntent.ReduceOnly = true
	closeIntent.Nonce = 2
	if _, err := svc.SignHyperliquidOrder(ctx, "ven_hl_soak", closeIntent, pol); err != nil {
		t.Fatalf("ReduceOnly close must bypass daily cap, got %v", err)
	}
	keys, err := svc.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0].DailySpentMicroUSD != 40_000_000 {
		t.Fatalf("expected DailySpentMicroUSD to remain $40 after ReduceOnly close, got %+v err=%v", keys, err)
	}

	// 5. Mutually-exclusive positionTpsl TP ($44) + SL ($38) sums to $82 > $50 cap,
	//    but EffectiveHyperliquidBatchOrderNotional MUST evaluate max($44, $38) = $44 <= $50,
	//    bypass daily cap, and NOT increment daily spent.
	batchIntent := venuecrypto.HyperliquidBatchOrderIntent{
		Network:   "testnet",
		Grouping:  "positionTpsl",
		Nonce:     3,
		ExpiresAt: now.Unix() + 300,
		Orders: []venuecrypto.HyperliquidOrderIntent{
			{
				Network:            "testnet",
				Asset:              "BTC",
				AssetIndex:         0,
				IsBuy:              false,
				LimitPrice:         "55000",
				Size:               "0.0008", // $44
				ReferenceMarkPrice: "50000",
				Leverage:           5,
				ReduceOnly:         true,
				TimeInForce:        "Gtc",
				Trigger:            &venuecrypto.HyperliquidOrderTrigger{IsMarket: true, TriggerPrice: "55000", TPSL: "tp"},
			},
			{
				Network:            "testnet",
				Asset:              "BTC",
				AssetIndex:         0,
				IsBuy:              false,
				LimitPrice:         "47500",
				Size:               "0.0008", // $38
				ReferenceMarkPrice: "50000",
				Leverage:           5,
				ReduceOnly:         true,
				TimeInForce:        "Gtc",
				Trigger:            &venuecrypto.HyperliquidOrderTrigger{IsMarket: true, TriggerPrice: "47500", TPSL: "sl"},
			},
		},
	}
	eff, isExit, err := EffectiveHyperliquidBatchOrderNotional(batchIntent.Grouping, batchIntent.Orders)
	if err != nil || !isExit || eff != 44_000_000 {
		t.Fatalf("expected positionTpsl effective notional $44 & isExit=true, got eff=%d isExit=%v err=%v", eff, isExit, err)
	}
	if _, err := svc.SignHyperliquidBatchOrder(ctx, "ven_hl_soak", batchIntent, pol); err != nil {
		t.Fatalf("positionTpsl TP+SL batch should succeed within $50 per-order cap, got %v", err)
	}
	keys, _ = svc.ListHyperliquidAgentKeys(ctx)
	if len(keys) != 1 || keys[0].DailySpentMicroUSD != 40_000_000 {
		t.Fatalf("expected positionTpsl not to increment DailySpentMicroUSD, got %+v", keys)
	}

	// 6. Mainnet Hybrid/Auto policy respects AutoApproveMaxMicroUSD seamlessly (matching Solana UX).
	if err := svc.ConfigureOwnerAuth(ctx, "soak-owner-pass-2026"); err != nil {
		t.Fatalf("ConfigureOwnerAuth: %v", err)
	}
	if _, err := svc.GenerateHyperliquidAgentKey(ctx, HyperliquidKeyRegisterRequest{
		AccountID:                "ven_hl_main",
		Network:                  "mainnet",
		MaxNotionalMicroUSD:      50_000_000,
		MaxDailyNotionalMicroUSD: 200_000_000,
		MaxLeverage:              10,
		AllowedAssets:            []string{"BTC"},
		MaxPriceBpsDeviation:     1000,
		AutoApproveMaxMicroUSD:   50_000_000,
	}); err != nil {
		t.Fatalf("GenerateHyperliquidAgentKey mainnet: %v", err)
	}
	if need, err := svc.RequiresHyperliquidNotionalStepUp(ctx, "ven_hl_main", 25_000_000); err != nil || need {
		t.Fatalf("expected $25 mainnet order under $50 autoApprove to auto-sign seamlessly, got need=%v err=%v", need, err)
	}
	if need, err := svc.RequiresHyperliquidNotionalStepUp(ctx, "ven_hl_main", 60_000_000); err != nil || !need {
		t.Fatalf("expected $60 mainnet order above $50 autoApprove to require step-up, got need=%v err=%v", need, err)
	}

	// 7. mapSentinelCode does not double-wrap ErrPolicyDenied prefix.
	mapped := mapSentinelCode("policy_denied", "signer policy denied operation: order notional $60.00 exceeds cap")
	if !errors.Is(mapped, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied, got %v", mapped)
	}
	if strings.Count(mapped.Error(), ErrPolicyDenied.Error()) != 1 {
		t.Fatalf("expected single ErrPolicyDenied prefix, got %q", mapped.Error())
	}
}
