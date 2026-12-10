package custody

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPR5E8FastSwapFreshnessAndSkipPreflightGate(t *testing.T) {
	nowMs := int64(1_700_000_000_000)

	// Fresh jupiter.swap quote (< 3s) is eligible.
	if !isFreshFastSwapQuote("jupiter.swap", true, nowMs-1500, nowMs) {
		t.Fatalf("expected fresh jupiter.swap quote to be fast-swap eligible")
	}
	// Stale quote (>= 3s) fails closed to full simulation.
	if isFreshFastSwapQuote("jupiter.swap", true, nowMs-3000, nowMs) {
		t.Fatalf("expected 3000ms stale quote to fall back to full simulation")
	}
	// Non-swap operations are never eligible.
	if isFreshFastSwapQuote("solana.nativeTransfer", true, nowMs-500, nowMs) {
		t.Fatalf("expected non-swap operation to reject fast swap")
	}
	// Default (FastSwap=false) always runs full simulation.
	if isFreshFastSwapQuote("jupiter.swap", false, nowMs-500, nowMs) {
		t.Fatalf("expected FastSwap=false to run full simulation")
	}

	// Execute-time freshness check must also enforce < 3s on both CreatedAtMs and QuoteFetchedAtMs.
	freshRev := WalletReview{
		Operation:        "jupiter.swap",
		FastSwap:         true,
		QuoteFetchedAtMs: nowMs - 1200,
		CreatedAtMs:      nowMs - 1000,
	}
	if !isFreshFastSwapExecution(freshRev, nowMs) {
		t.Fatalf("expected fresh review to allow skipPreflight")
	}
	staleRev := freshRev
	staleRev.CreatedAtMs = nowMs - 3500
	if isFreshFastSwapExecution(staleRev, nowMs) {
		t.Fatalf("expected stale review (>= 3s) to fail closed on execute")
	}

	// Verify sendSignedRPCTxOnceWithOpts sends skipPreflight ONLY when explicitly enabled.
	var lastSkip any
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(req.Body)
		var body struct {
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &body)
		if len(body.Params) == 2 {
			var opts map[string]any
			_ = json.Unmarshal(body.Params[1], &opts)
			lastSkip = opts["skipPreflight"]
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":"5sig"}`)),
			Request:    req,
		}, nil
	})
	if _, err := sendSignedRPCTxOnceWithOpts(context.Background(), rt, "http://127.0.0.1:8899", []byte{1, 2, 3}, false); err != nil {
		t.Fatalf("sendSignedRPCTxOnceWithOpts(false): %v", err)
	}
	if lastSkip != nil {
		t.Fatalf("expected skipPreflight omitted by default, got %v", lastSkip)
	}
	if _, err := sendSignedRPCTxOnceWithOpts(context.Background(), rt, "http://127.0.0.1:8899", []byte{1, 2, 3}, true); err != nil {
		t.Fatalf("sendSignedRPCTxOnceWithOpts(true): %v", err)
	}
	if lastSkip != true {
		t.Fatalf("expected skipPreflight=true when fastSwap active, got %v", lastSkip)
	}
}
