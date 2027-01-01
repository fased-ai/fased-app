package core

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestHost7WorkspaceRoutes(t *testing.T) {
	for _, r := range []struct {
		path           string
		root, children bool
		want           workspaceHandler
	}{
		{"mcp/clients", true, true, (*HTTPHandler).mcpClientsAPI},
		{"mcp/tokens", true, true, (*HTTPHandler).mcpTokensAPI},
		{"agents/v2", true, true, (*HTTPHandler).agentsV2API},
		{"settings/service-quotas", true, false, (*HTTPHandler).handleServiceQuotasAPI},
		{"data-plugins", true, true, (*HTTPHandler).dataPluginsAPI},
		{"wallets", true, true, (*HTTPHandler).walletsAPI},
		{"evm", true, true, (*HTTPHandler).evmWalletsAPI},
		{"tasks", true, true, (*HTTPHandler).tasksAPI},
		{"market", false, true, (*HTTPHandler).marketDataAPI},
		{"intel", false, true, (*HTTPHandler).worldIntelAPI},
		{"predictions", false, true, (*HTTPHandler).predictionsAPI},
		{"automation", false, true, (*HTTPHandler).automationAPI},
		{"lab", false, true, (*HTTPHandler).quantLabAPI},
		{"desk", false, true, (*HTTPHandler).deskAPI},
		{"trade", false, true, (*HTTPHandler).tradeAPI},
		{"solana", false, true, (*HTTPHandler).solanaTokensAPI},
		{"system", false, true, (*HTTPHandler).systemAdminAPI},
	} {
		for suffix, matched := range map[string]bool{"": r.root, "/": r.children, "/a/b": r.children, "-other": false} {
			path := "/api/v1/" + r.path + suffix
			got := workspaceRoute(path)
			if (got != nil) != matched || matched && reflect.ValueOf(got).Pointer() != reflect.ValueOf(r.want).Pointer() {
				t.Errorf("wrong controller for %q", path)
			}
		}
	}
	for _, path := range []string{"/mcp", "/api/v1/mcp", "/api/v1/auth/login", "/api/v1/stream", "/api/v1/hub/packages", "/api/v1/execution/status", "/api/v1/signer/status", "/api/v2/tasks"} {
		if workspaceRoute(path) != nil {
			t.Errorf("claimed host or unsupported path %q", path)
		}
	}
}

func TestHost7RestoreAndSignerGates(t *testing.T) {
	store := fixtureStore(t)
	token := claimFixture(t, store)
	const base = "http://127.0.0.1:18765"
	h, err := NewHTTPHandler(store, base, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/system/restore", "/api/v1/system/restore/verify"} {
		resp := stage4Req(h, "GET", base, path, "", "", base, "")
		if resp.Code != 405 {
			t.Fatalf("%s: expected POST only, got %d", path, resp.Code)
		}
	}
	store.custodyUnavailableReason = "fixture signer offline"
	resp := stage4Req(h, "POST", base, "/api/v1/auth/step-up", `{"password":"`+testPassword+`","action":"system-restore","walletId":"*"}`, token, base, csrfToken(token))
	if resp.Code != 503 {
		t.Fatalf("step-up without required signer: status %d", resp.Code)
	}
}

func TestD8MutationAdmissionAndLimit(t *testing.T) {
	const origin = "http://127.0.0.1:7331"
	h := &HTTPHandler{store: fixtureStore(t), origins: map[string]bool{origin: true}}
	const token = "fixture"
	csrf := h.store.CSRFToken(token)
	for _, tc := range []struct {
		origin, media, csrf, body string
		strict                    bool
		want                      int
	}{
		{"", "application/json", csrf, "bad", true, 403},
		{origin, "text/plain", csrf, "bad", true, 415},
		{origin, "application/json", "", "bad", true, 403},
		{origin, "application/json", csrf, `{"x":1}`, true, 400},
		{origin, "application/json", csrf, "{}{}", true, 400},
		{origin, "application/json", csrf, strings.Repeat(" ", 15) + "{}", true, 400},
		{origin, "application/json", csrf, strings.Repeat(" ", 14) + "{}", true, 200},
		{origin, "", csrf, "{}", false, 200},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Content-Type", tc.media)
		r.Header.Set("X-CSRF-Token", tc.csrf)
		if ok := h.decodeMutation(w, r, token, tc.strict, 16, &struct{}{}); ok != (tc.want == 200) || w.Code != tc.want {
			t.Errorf("body %q strict=%v got %d want %d", tc.body, tc.strict, w.Code, tc.want)
		}
	}
}

func TestD8SweepLifetime(t *testing.T) {
	var child context.Context
	evaluateSweep(&workerHealth{}, t.Context(), "fixture", 15*time.Second, func(ctx context.Context) (int, error) {
		child = ctx
		if end, ok := ctx.Deadline(); !ok || time.Until(end) > 15*time.Second || ctx.Err() != nil {
			t.Error("unbounded or cancelled sweep")
		}
		return 0, context.Canceled
	})
	if child == nil || child.Err() != context.Canceled {
		t.Error("finished sweep retained context")
	}
}
