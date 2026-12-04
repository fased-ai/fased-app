package core

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMCPTokensCancelledFirstCallAndAtomicQuotaMetering(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Unix(1_760_000_000, 0).UTC()
	s.now = func() time.Time { return now }

	// An already-cancelled caller context on the very first ValidateMCPToken call
	// must NOT poison ensureMCPTokensTable for subsequent requests.
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_ = s.ValidateMCPToken(cancelledCtx, "fased_mcp_0123456789abcdef0123456789abcdef")

	rawTok, _, err := s.CreateMCPTokenWithPlan(t.Context(), "Metered Agent", 24*time.Hour, []string{"read"}, "free", 5)
	if err != nil {
		t.Fatalf("CreateMCPTokenWithPlan after cancelled init failed: %v", err)
	}
	if !s.ValidateMCPToken(t.Context(), rawTok) {
		t.Fatal("expected newly created MCP token to validate")
	}

	// 16 concurrent ValidateAndMeterMCPToken calls with monthlyLimit=5 must admit
	// strictly 5 calls and reject all remaining calls with ErrMCPQuotaExceeded.
	var allowed, quotaDenied atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, _, mErr := s.ValidateAndMeterMCPToken(t.Context(), rawTok)
			if ok {
				allowed.Add(1)
			} else if errors.Is(mErr, ErrMCPQuotaExceeded) {
				quotaDenied.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := allowed.Load(); got != 5 {
		t.Fatalf("expected strictly 5 metered calls under limit=5, got %d (denied=%d)", got, quotaDenied.Load())
	}
	if got := quotaDenied.Load(); got != 11 {
		t.Fatalf("expected 11 ErrMCPQuotaExceeded rejections, got %d", got)
	}
}
