package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/custody"
)

func TestPublicScopeReviewRoutes(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, st)
	for method, paths := range map[string][]string{
		"GET":  {"solana/defi/pools", "wallets/example/defi/positions", "wallets/private-send/config", "wallets/private-deposit/status", "market/options/gex", "intel/live-video/resolve", "intel/x-list", "intel/x-list/catalog"},
		"POST": {"wallets/example/ownership-proof", "solana/defi/action/preview", "solana/defi/action/prepare", "wallets/bridge/quote", "wallets/bridge/prepare", "wallets/private-send/quote", "wallets/private-send/prepare", "wallets/private-deposit/quote", "wallets/osint/sleuth", "wallets/osint/token-map", "wallets/osint/detect", "wallets/panic-evacuate", "wallets/example/export-key", "evm/wallets/example/export-key", "evm/wallets/example/send", "evm/bridge/quote", "evm/bridge/send", "evm/private-send/quote", "evm/private-send/send", "intel/x-list/audit"},
		"PUT":  {"intel/x-list"},
	} {
		for _, p := range paths {
			t.Run(p, func(t *testing.T) {
				resp := doV2JSONRequest(t, method, ts.URL+"/api/v1/"+p, ts.URL, token, csrf, "{}", "")
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusNotFound {
					t.Errorf("%s %s = %d, want 404", method, p, resp.StatusCode)
				}
			})
		}
	}
}
func TestPublicScopeRetiredRoutes(t *testing.T) {
	st := fixtureStore(t)
	const origin = "http://127.0.0.1:7331"
	h, err := NewHTTPHandler(st, origin, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	token := claimFixture(t, st)
	for _, route := range []string{
		"cex/credentials", "cex/orders", "cex/status", "cex/venues", "equities/options", "equities/orders", "equities/quotes", "equities/status",
		"cloud/api-keys", "cloud/api-keys/id", "cloud/checkout/stripe", "cloud/claim/crypto", "cloud/claim/wallet", "cloud/config", "cloud/entitlement", "cloud/remote-status", "cloud/runner/alerts", "cloud/runner/alerts/test", "cloud/runner/status", "cloud/runner/sync", "cloud/runner/wakeup", "cloud/status",
		"swarm/config", "swarm/peers", "swarm/relay", "swarm/signals", "swarm/status",
	} {
		for _, method := range []string{"GET", "POST"} {
			r := stage4Req(h, method, origin, "/api/v1/"+route, "{}", token, origin, csrfToken(token))
			if r.Code != 404 {
				t.Errorf("%s %s: %d", method, route, r.Code)
			}
		}
	}
	for _, dir := range []string{"cex", "equities", "swarm", "cloud"} {
		if _, err := os.Stat(filepath.Join(st.dir, dir)); !os.IsNotExist(err) {
			t.Errorf("unexpected store %s: %v", dir, err)
		}
	}
}
func TestPublicScopeToolCatalog(t *testing.T) {
	for _, name := range []string{"get_options_gex", "cloud_status", "delegate_to_agent", "draft_cex_order", "draft_equities_order", "draft_swarm_signal", "get_cex_status", "get_equities_status", "get_options_chain", "get_swarm_status", "list_swarm_signals"} {
		if _, ok := lookupAgentV2Tool(name); ok || agents.MCPReadTools[name] || agents.MCPDraftTools[name] {
			t.Errorf("tool reachable %s", name)
		}
		for _, spec := range agents.Catalog() {
			if spec.Name == name {
				t.Errorf("tool advertised %s", name)
			}
		}
	}
	for _, res := range agents.Resources {
		switch res.URI {
		case "fased://cex/status", "fased://equities/status", "fased://swarm/status", "fased://market/options":
			t.Errorf("unsupported resource %s", res.URI)
		}
	}
}

func TestPublicScopeSavedProviders(t *testing.T) {
	st := fixtureStore(t)
	retired := dataplugins.Record{ID: "alpaca-news-ws", BuiltIn: true, Enabled: true, Endpoint: "https://old.invalid"}
	broker := dataplugins.Record{ID: "ibkr", BuiltIn: true, Enabled: true, DataFeedEnabled: true, Endpoint: "https://broker.invalid"}
	custom := dataplugins.Record{ID: "custom-feed", Enabled: true, TradingEnabled: true}
	if err := WritePrivateJSON(st.feeds.DataPluginsPath(), dataplugins.Document{Version: 1, Plugins: []dataplugins.Record{retired, broker, custom}}); err != nil {
		t.Fatal(err)
	}
	st.feeds.Invalidate()
	doc, err := st.feeds.ListDataPlugins()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range doc.Plugins {
		switch p.ID {
		case "evm-mainnet":
			if p.SupportsTrading || p.TradingEnabled {
				t.Error("watch RPC advertises execution")
			}
		case retired.ID, broker.ID, "evm-arbitrum":
			t.Errorf("inactive provider visible: %s", p.ID)
		case custom.ID:
			found = p.Enabled && !p.TradingEnabled
		}
	}
	if !found {
		t.Fatal("custom feed lost or trade-enabled")
	}
	if _, err = st.feeds.UpdateDataPlugin(t.Context(), custom.ID, dataplugins.DataPluginPatch{}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(st.feeds.DataPluginsPath())
	if err != nil || !strings.Contains(string(raw), retired.Endpoint) || !strings.Contains(string(raw), broker.Endpoint) {
		t.Fatal("inactive settings lost")
	}
}

func TestPublicScopeNoRetiredProof(t *testing.T) {
	for _, action := range []string{"panic-evacuate", "export-raw-key"} {
		if act, _ := custody.NormalizeOwnerScope(action, "fixture"); act != "" || signerActionRequiresOwnerProof(action) {
			t.Errorf("retired step-up still available: %s", action)
		}
	}
}
