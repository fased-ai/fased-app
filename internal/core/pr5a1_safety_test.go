package core

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPR5A1HLSizeRoundingTriggerAnchorAndPolicy(t *testing.T) {
	if got, err := formatHyperliquidSize(0.1/3.0, 5); err != nil || got != "0.03333" {
		t.Fatalf("formatHyperliquidSize(0.1/3, 5) = %q, %v; want 0.03333", got, err)
	}
	if got, err := formatHyperliquidSize(0.0001, 2); err == nil || got != "" {
		t.Fatalf("expected sub-lot size to error at szDecimals=2, got %q, %v", got, err)
	}

	s, _, ts, token, csrf, acctID := setupPhase1CHyperliquidHTTPTest(t, "bounded_auto")

	// Stop-market reduceOnly trigger ~10% below fixture mark (~$60k) anchors LimitPrice off TriggerPrice cleanly.
	prep, _, err := s.prepareHLOrderAction(t.Context(), tokenHash(token), acctID, HyperliquidOrderPrepareRequest{
		Symbol:          "BTC",
		Side:            "sell",
		Quantity:        0.005,
		OrderType:       "market",
		Strategy:        "market",
		Leverage:        2,
		ReduceOnly:      true,
		TriggerPrice:    54000,
		TriggerIsMarket: true,
		TPSL:            "sl",
	}, hlPrepKindOrder, 0, false, nil)
	if err != nil || prep == nil || !strings.HasPrefix(prep.OrderIntent.LimitPrice, "53") {
		t.Fatalf("expected trigger-anchored limit price ~53190 without >500bps deviation error, got prep=%+v err=%v", prep, err)
	}

	// Live HL multi-slice DCA prepares & fills ONLY 1 slice (0.006 / 3 = 0.002 BTC, ~$122 <= $200 auto-approve; full 0.006 ~$368 would exceed).
	dcaResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/orders", ts.URL, token, csrf,
		`{"venue":"hyperliquid","accountId":"venue:`+acctID+`","symbol":"BTC","side":"buy","quantity":0.006,"strategy":"dca","slices":3,"intervalSeconds":60,"executionMode":"live","leverage":2}`,
		"application/json")
	dcaRaw, _ := io.ReadAll(dcaResp.Body)
	dcaResp.Body.Close()
	var dcaPlan trade.OrderPlan
	_ = json.Unmarshal(dcaRaw, &dcaPlan)
	if dcaResp.StatusCode != 200 || dcaPlan.SlicesFilled != 1 || dcaPlan.FilledQty < 0.0019 || dcaPlan.FilledQty > 0.0021 {
		t.Fatalf("expected live HL DCA slice 1 filledQty ~0.002, got status=%d raw=%s plan=%+v", dcaResp.StatusCode, string(dcaRaw), dcaPlan)
	}

	// SpotOnly denies HL 1x perp ("BTC") while allowing spot pair ("HYPE/USDC").
	spotRec := venueAccountRecord{
		VenueAccountPublic: VenueAccountPublic{
			ID: "ven_spot", Network: "testnet", Name: "HL Spot", AccountType: "hyperliquid_api", Venue: marketdata.VenueHyperliquid,
			Policy: VenueAccountPolicy{SpotOnly: true, MaxOrderUSD: 5000, MaxDailyVolumeUSD: 1000, MaxDailyLossUSD: 100},
		},
	}
	if err := validateVenueAccountOrderPolicy(spotRec, trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Side: "buy", Quantity: 0.01, Leverage: 1, Mode: trade.ModeManual}, 500); err == nil || !strings.Contains(err.Error(), "spot-only") {
		t.Fatalf("expected SpotOnly to reject 1x HL perp symbol BTC, got %v", err)
	}
	if err := validateVenueAccountOrderPolicy(spotRec, trade.OrderRequest{Venue: "hyperliquid", Symbol: "HYPE/USDC", Side: "buy", Quantity: 10, Leverage: 1, Mode: trade.ModeManual}, 250); err != nil {
		t.Fatalf("expected SpotOnly to allow HL spot HYPE/USDC, got %v", err)
	}

	// Corrupt venue-accounts.json returns explicit error instead of empty slice.
	corruptStore := fixtureStore(t)
	if err := os.WriteFile(corruptStore.venueAccountsPath(), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, lErr := corruptStore.loadVenueAccountsLocked(); lErr == nil || !strings.Contains(lErr.Error(), "parse venue-accounts.json") {
		t.Fatalf("expected explicit JSON parse error on corrupt venue-accounts.json, got %v", lErr)
	}

	// MaxDailyVolumeUSD enforces against today's live venue usage.
	rec, err := s.loadVenueAccountRecord(acctID)
	if err != nil {
		t.Fatal(err)
	}
	rec.Policy.MaxDailyVolumeUSD = 250
	if err := s.validateVenueAccountOrderPolicy(t.Context(), rec, trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Side: "buy", Quantity: 0.003, Leverage: 1, Mode: trade.ModeManual}, 200); err == nil || !strings.Contains(err.Error(), "daily volume") {
		t.Fatalf("expected MaxDailyVolumeUSD enforcement after ~$122 DCA slice + $200 open, got %v", err)
	}
}
