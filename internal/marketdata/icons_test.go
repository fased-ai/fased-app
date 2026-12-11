package marketdata

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveHyperliquidIconCandidates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw   string
		first string
	}{
		{"BTC", "BTC"},
		{"BTC-PERP", "BTC"},
		{"BTC-USDC", "BTC"},
		{"BTCUSDT", "BTC"},
		{"ETH/USDC", "ETH"},
		{"xyz:NVDA", "xyz:NVDA"},
		{"NVDA", "xyz:NVDA"},
		{"SP500", "xyz:SP500"},
		{"SPY", "xyz:SP500"},
		{"xyz:SP500", "xyz:SP500"},
		{"NDQ100", "xyz:XYZ100"},
		{"USOIL", "xyz:CL"},
		{"WTI", "xyz:CL"},
		{"GOLD", "xyz:GOLD"},
		{"XAUUSD", "xyz:GOLD"},
		{"SILVER", "xyz:SILVER"},
		{"EURUSD", "xyz:EUR"},
		{"kPEPE", "kPEPE"},
		{"PEPE", "kPEPE"},
	}
	for _, tc := range cases {
		cands := ResolveHyperliquidIconCandidates(tc.raw)
		if len(cands) == 0 || cands[0] != tc.first {
			t.Errorf("ResolveHyperliquidIconCandidates(%q) = %v, want first=%q", tc.raw, cands, tc.first)
		}
	}
	if cands := ResolveHyperliquidIconCandidates("../etc/passwd"); len(cands) != 0 {
		t.Fatalf("expected path traversal input rejected, got %v", cands)
	}
}

func TestSanitizeSVGRejectsActiveContent(t *testing.T) {
	t.Parallel()
	good := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><circle cx="16" cy="16" r="14" fill="#F7931A"/></svg>`)
	if clean, err := SanitizeSVG(good); err != nil || len(clean) == 0 {
		t.Fatalf("expected valid svg accepted, got err=%v", err)
	}

	badPayloads := []string{
		`<svg><script>alert(1)</script></svg>`,
		`<svg onload="alert(1)"><circle r="10"/></svg>`,
		`<svg><foreignObject><body>hi</body></foreignObject></svg>`,
		`<svg><image href="https://evil.example/x.png"/></svg>`,
		`<svg><a xlink:href="javascript:alert(1)"><rect/></a></svg>`,
		`<svg style="background:url(https://evil.example/x)"></svg>`,
		`<html><body>not svg</body></html>`,
	}
	for _, bad := range badPayloads {
		if _, err := SanitizeSVG([]byte(bad)); err == nil {
			t.Errorf("expected SanitizeSVG to reject %q", bad)
		}
	}
}

func TestIconStoreCachesDiskAndNegativeResults(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		if strings.HasSuffix(r.URL.Path, "/BTC.svg") || strings.HasSuffix(r.URL.Path, "/xyz:NVDA.svg") {
			body := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24"/></svg>`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"image/svg+xml"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("not found")),
		}, nil
	})

	dir := t.TempDir()
	now := time.Unix(1_760_000_000, 0)
	store := newIconStore(dir, &http.Client{Transport: tr}, false, func() time.Time { return now })

	batch := store.GetIconsBatch(context.Background(), []string{"BTC", "xyz:NVDA", "NOPE999"})
	if !strings.HasPrefix(batch["BTC"], "data:image/svg+xml;base64,") {
		t.Fatalf("expected BTC data URI, got %q", batch["BTC"])
	}
	if !strings.HasPrefix(batch["xyz:NVDA"], "data:image/svg+xml;base64,") {
		t.Fatalf("expected xyz:NVDA data URI, got %q", batch["xyz:NVDA"])
	}
	if _, ok := batch["NOPE999"]; ok {
		t.Fatalf("expected NOPE999 omitted from batch")
	}
	firstHits := hits.Load()

	// Second call hits memory & negative cache -> 0 new upstream hits.
	batch2 := store.GetIconsBatch(context.Background(), []string{"BTC", "xyz:NVDA", "NOPE999"})
	if batch2["BTC"] != batch["BTC"] || batch2["xyz:NVDA"] != batch["xyz:NVDA"] {
		t.Fatalf("expected cached icons to match")
	}
	if hits.Load() != firstHits {
		t.Fatalf("expected 0 upstream hits on cached batch, got %d -> %d", firstHits, hits.Load())
	}

	// Fresh IconStore instance loads BTC from disk cache without hitting upstream.
	store2 := newIconStore(dir, &http.Client{Transport: tr}, false, func() time.Time { return now })
	if uri := store2.GetIcon(context.Background(), "BTC"); uri != batch["BTC"] {
		t.Fatalf("expected disk cached BTC icon, got %q", uri)
	}
	if hits.Load() != firstHits {
		t.Fatalf("expected 0 upstream hits on disk cache load, got %d -> %d", firstHits, hits.Load())
	}

	// Fixture mode returns empty with zero upstream hits.
	fixStore := newIconStore(dir, &http.Client{Transport: tr}, true, func() time.Time { return now })
	if uri := fixStore.GetIcon(context.Background(), "BTC"); uri != "" {
		t.Fatalf("expected empty icon in fixture mode, got %q", uri)
	}
}
