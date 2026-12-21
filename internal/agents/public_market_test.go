package agents

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestAtomicAmountHelpers(t *testing.T) {
	t.Parallel()

	formatCases := []struct {
		atomic   string
		decimals int
		want     string
	}{
		{"0", 9, "0"},
		{"", 6, "0"},
		{"1000000000", 9, "1"},
		{"1500000000", 9, "1.5"},
		{"1000", 6, "0.001"},
		{"70059912", 6, "70.059912"},
		{"123", 0, "123"},
	}
	for _, tc := range formatCases {
		if got := formatAtomicUnits(tc.atomic, tc.decimals); got != tc.want {
			t.Fatalf("formatAtomicUnits(%q, %d) = %q, want %q", tc.atomic, tc.decimals, got, tc.want)
		}
	}
}

func TestPublicMarketTransportGuard(t *testing.T) {
	t.Parallel()
	rt := &publicMarketRoundTripper{
		next: marketTransportFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK}, nil
		}),
	}
	badReqs := []func() *http.Request{
		func() *http.Request {
			req, _ := http.NewRequest(http.MethodPost, jupiterPriceV3URL, nil)
			return req
		},
		func() *http.Request {
			req, _ := http.NewRequest(http.MethodGet, "http://lite-api.jup.ag/price/v3", nil)
			return req
		},
		func() *http.Request {
			req, _ := http.NewRequest(http.MethodGet, "https://127.0.0.1/price", nil)
			return req
		},
		func() *http.Request {
			req, _ := http.NewRequest(http.MethodGet, jupiterPriceV3URL, nil)
			req.Header.Set("Authorization", "Bearer secret")
			return req
		},
	}
	for i, mk := range badReqs {
		if _, err := rt.RoundTrip(mk()); err == nil {
			t.Fatalf("case %d: expected disallowed market request to be rejected", i)
		}
	}
}

type marketTransportFunc func(*http.Request) (*http.Response, error)

func (f marketTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMarketToolsSafetyFilteringAndRetry(t *testing.T) {
	t.Parallel()

	// isBase58Mint requires valid 32-byte decoded key, not just 32-44 base58 chars.
	if !isBase58Mint("So11111111111111111111111111111111111111112") || !isBase58Mint("EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v") {
		t.Fatal("expected valid Solana mints accepted")
	}
	if isBase58Mint(strings.Repeat("2", 32)) || isBase58Mint(strings.Repeat("z", 44)) || isBase58Mint("So1111111111111111111111111111111111111111O") {
		t.Fatal("expected invalid decoded-length or non-base58 strings rejected")
	}

	// resolveSolanaSwapToken rejects missing decimals field in Jupiter Price v3 response.
	const customMint = "9xQeWvG816bUx9EPjHmaT23yvVM2ZWbrrpZb9PusVFin"
	s2 := PublicTools{}
	s2.Transport = marketTransportFunc(func(r *http.Request) (*http.Response, error) {
		return jsonResponse(http.StatusOK, `{"`+customMint+`":{"usdPrice":1.25}}`), nil
	})
	if _, err := resolveSolanaSwapToken(t.Context(), newPublicMarketClient(s2), customMint, false); err == nil {
		t.Fatal("expected resolveSolanaSwapToken to reject omitted decimals field")
	}

	// fetchMarketJSON retries once on HTTP 429 and succeeds.
	var mu sync.Mutex
	attempts := 0
	client := &http.Client{Transport: marketTransportFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n == 1 {
			return jsonResponse(http.StatusTooManyRequests, `{"error":"rate limited"}`), nil
		}
		return jsonResponse(http.StatusOK, `{"ok":true}`), nil
	})}
	var payload map[string]bool
	if err := fetchMarketJSON(t.Context(), client, "https://lite-api.jup.ag/price/v3", &payload); err != nil || !payload["ok"] || attempts != 2 {
		t.Fatalf("expected single 429 retry to succeed in 2 attempts, attempts=%d payload=%v err=%v", attempts, payload, err)
	}
}
