package core

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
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
	_ = s.Tokens.ValidateMCPToken(cancelledCtx, "fased_mcp_0123456789abcdef0123456789abcdef")

	rawTok, _, err := s.Tokens.CreateMCPTokenWithPlan(t.Context(), "Metered Agent", 24*time.Hour, []string{"read"}, "free", 5)
	if err != nil {
		t.Fatalf("CreateMCPTokenWithPlan after cancelled init failed: %v", err)
	}
	if !s.Tokens.ValidateMCPToken(t.Context(), rawTok) {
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
			ok, _, mErr := s.Tokens.ValidateAndMeterMCPToken(t.Context(), rawTok)
			if ok {
				allowed.Add(1)
			} else if errors.Is(mErr, agents.ErrMCPQuotaExceeded) {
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

func TestMCPGrantChecksRevocationWithoutRemetering(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	raw, token, err := s.Tokens.CreateMCPTokenWithScopes(ctx, "Turn", time.Hour, []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	ok, scopes, err := s.Tokens.ValidateAndMeterMCPToken(ctx, raw)
	if err != nil || !ok {
		t.Fatal("admission failed", err)
	}
	bound := s.Tokens.BindGrant(ctx, raw, scopes)
	if !agents.HasScope(bound, "read") || agents.HasScope(bound, "draft") {
		t.Fatal("grant changed")
	}
	rows, err := s.Tokens.ListMCPTokens(ctx)
	if err != nil || len(rows) != 1 || rows[0].CallsMonth != 1 {
		t.Fatal("dispatch metered again", err)
	}
	if ok, err = s.Tokens.RevokeMCPToken(ctx, token.ID); err != nil || !ok {
		t.Fatal("revocation failed", err)
	}
	if agents.HasScope(bound, "read") || len(agents.ToolDefinitions(bound, agentV2ToolSpecs())) != 0 {
		t.Fatal("revoked token still granted access")
	}
}
