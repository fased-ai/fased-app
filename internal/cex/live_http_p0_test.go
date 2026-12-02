package cex

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"strings"
	"testing"
)

func TestCheckVenueResponseErrorRejectsHTTP200Failures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		venue string
		body  string
		want  bool
	}{
		{VenueBybit, `{"retCode":170131,"retMsg":"Insufficient balance"}`, true},
		{VenueBybit, `{"retCode":0,"retMsg":"OK","result":{"orderId":"123"}}`, false},
		{VenueOKX, `{"code":"51008","msg":"Order failed"}`, true},
		{VenueOKX, `{"code":"0","data":[{"ordId":"","sCode":"51008","sMsg":"Order failed"}]}`, true},
		{VenueOKX, `{"code":"0","data":[{"ordId":"999","sCode":"0","sMsg":""}]}`, false},
		{VenueKraken, `{"error":["EOrder:Insufficient funds"],"result":{}}`, true},
		{VenueKraken, `{"error":[],"result":{"txid":["OABC"]}}`, false},
		{VenueCoinbase, `{"success":false,"error_response":{"error":"INSUFFICIENT_FUND","message":"Insufficient balance"}}`, true},
		{VenueCoinbase, `{"results":[{"success":false,"failure_reason":"UNKNOWN_CANCEL_ORDER","order_id":"x"}]}`, true},
		{VenueCoinbase, `{"success":true,"success_response":{"order_id":"cb-1"}}`, false},
		{VenueBinance, `{"code":-2010,"msg":"Account has insufficient balance"}`, true},
		{VenueBinance, `{"orderId":12345,"status":"NEW"}`, false},
		{VenueDeribit, `{"jsonrpc":"2.0","error":{"code":10009,"message":"not_enough_funds"}}`, true},
	}
	for _, tc := range cases {
		err := checkVenueResponseError(tc.venue, []byte(tc.body))
		if tc.want && err == nil {
			t.Errorf("venue=%s body=%s: expected rejection error, got nil", tc.venue, tc.body)
		}
		if !tc.want && err != nil {
			t.Errorf("venue=%s body=%s: expected nil error, got %v", tc.venue, tc.body, err)
		}
	}
}

func TestSignDeribitCanonicalHMACAndEd25519(t *testing.T) {
	t.Parallel()
	hmacSig := SignDeribitHMAC("test-secret", "1700000000000", "nonce1", "POST", "/api/v2/private/buy", `{"a":1}`)
	if len(hmacSig) != 64 {
		t.Fatalf("expected 64-char hex HMAC-SHA256, got %q", hmacSig)
	}
	// Must differ from Coinbase non-newline canonical concatenation.
	if hmacSig == SignCoinbaseHMAC("test-secret", "1700000000000", "POST", "/api/v2/private/buy", `{"a":1}`) {
		t.Fatal("Deribit HMAC must use newline-delimited canonical string, not Coinbase format")
	}

	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	edSig, err := SignDeribitEd25519(hex.EncodeToString(seed), "1700000000000", "nonce1", "POST", "/api/v2/private/buy", `{"a":1}`)
	if err != nil || strings.TrimSpace(edSig) == "" {
		t.Fatalf("SignDeribitEd25519 failed: sig=%q err=%v", edSig, err)
	}
}

func TestValidateLiveOrderPolicyPreservesDailyCapOnFailure(t *testing.T) {
	t.Parallel()
	svc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	if err := svc.ConfigureMainnetCapped(250_000_000); err != nil {
		t.Fatalf("ConfigureMainnetCapped: %v", err)
	}
	req := OrderRequest{
		Venue:       VenueKraken,
		Symbol:      "BTC-USD",
		Side:        "BUY",
		OrderType:   "LIMIT",
		Quantity:    1,
		Price:       200,
		Environment: "mainnet",
	}
	// Calling ValidateLiveOrderPolicy 10 times without RecordLiveOrder must NOT consume the $1,000 daily cap.
	for i := 0; i < 10; i++ {
		if err := svc.ValidateLiveOrderPolicy(context.Background(), req); err != nil {
			t.Fatalf("ValidateLiveOrderPolicy attempt %d failed unexpectedly: %v", i, err)
		}
	}
	// Recording 5 real $200 orders ($1,000) fills the daily budget; the 6th must be rejected.
	for i := 0; i < 5; i++ {
		if err := svc.RecordLiveOrder(context.Background(), OrderReceipt{
			ID:              "live-" + string(rune('a'+i)),
			Venue:           VenueKraken,
			Symbol:          "BTC-USD",
			Side:            "BUY",
			OrderType:       "LIMIT",
			Quantity:        1,
			Price:           200,
			Environment:     "mainnet",
			Status:          "submitted",
			Simulated:       false,
			ExchangeOrderID: "EXCH-" + string(rune('A'+i)),
			CreatedAt:       svc.now().UTC().Unix(),
		}); err != nil {
			t.Fatalf("RecordLiveOrder %d: %v", i, err)
		}
	}
	if err := svc.ValidateLiveOrderPolicy(context.Background(), req); err == nil || !strings.Contains(err.Error(), "daily spend cap") {
		t.Fatalf("expected daily spend cap violation after 5 recorded live orders, got %v", err)
	}
}
