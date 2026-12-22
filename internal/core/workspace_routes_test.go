package core

import (
	"reflect"
	"testing"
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
