package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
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

func TestI3ScopedAdmission(t *testing.T) {
	const origin = "http://127.0.0.1:7331"
	const tokens = "/api/v1/mcp/tokens"
	ctx := t.Context()
	now := time.Date(2026, 1, 31, 23, 59, 0, 0, time.UTC)
	s := fixtureStore(t)
	open := func() *HTTPHandler {
		s.Tokens = agents.NewTokens(s.db, func() time.Time { return now }, tokenHash)
		h, err := NewHTTPHandler(s, origin, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := open()
	owner := claimFixture(t, s)
	call := func(method, path, token, body, browser string, want int) string {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, method, origin+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		if browser == "origin" || token == owner {
			r.Header.Set("Origin", origin)
		}
		if browser == "fetch" {
			r.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if token == owner {
			r.Header.Set("X-CSRF-Token", csrfToken(token))
		}
		headers := r.Header.Clone()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || !reflect.DeepEqual(r.Header, headers) || r.Context() != ctx {
			t.Fatalf("%s %s: status %d want %d or request metadata changed", method, path, w.Code, want)
		}
		return w.Body.String()
	}
	call("POST", tokens, owner, `{"label":"`+strings.Repeat("x", 4096)+`"}`, "", 400)
	var issued struct {
		Token string
		Meta  agents.MCPTokenView
	}
	raw := call("POST", tokens, owner, `{"label":"fixture","scopes":["read"],"monthlyLimit":2,"ttlSeconds":3600}`, "", 200)
	if json.Unmarshal([]byte(raw), &issued) != nil || issued.Token == "" || issued.Meta.ID == "" {
		t.Fatal("missing issued token or metadata")
	}
	if strings.Contains(call("GET", tokens, owner, "", "", 200), issued.Token) {
		t.Fatal("listed secret")
	}
	key := issued.Token
	if !strings.Contains(call("GET", "/mcp", key, "", "", 200), `"scopes":["read"]`) {
		t.Fatal("wrong discovery scope")
	}
	const rpc = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if reply := call("POST", "/api/v1/mcp", key, rpc, "", 200); !strings.Contains(reply, `"result"`) || strings.Contains(reply, `"draft_task"`) {
		t.Fatal("wrong scoped tools")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	h = open()
	call("GET", "/mcp", key, "", "", 429)
	now = now.Add(time.Minute)
	call("GET", "/api/v1/market/recorder/status", key, "", "", 200)
	rows, err := s.Tokens.ListMCPTokens(ctx)
	if err != nil || len(rows) != 1 || rows[0].MonthUTC != "2026-02" || rows[0].CallsMonth != 1 {
		t.Fatal("quota rollover did not meter once", err)
	}
	call("POST", "/mcp", key, rpc, "", 200)
	now = now.Add(time.Hour)
	call("GET", "/api/v1/mcp", key, "", "", 401)
	draft, _, err := s.Tokens.CreateMCPTokenWithScopes(ctx, "draft", time.Hour, []string{"draft"})
	if err != nil {
		t.Fatal(err)
	}
	call("GET", "/mcp", draft, "", "origin", 403)
	call("POST", "/api/v1/mcp", draft, rpc, "fetch", 403)
	for _, path := range []string{"points", "composite", "heatmap", "tpo", "liquidations", "recorder/status"} {
		call("GET", "/api/v1/market/"+path, draft, "", "", 403)
	}
	call("PUT", "/api/v1/market/recorder/config", draft, "{}", "", 401)
	call("POST", "/api/v1/market/recorder/prune", draft, "", "", 401)
}
