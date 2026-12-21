package desktop

import "testing"

func TestScopeRetirementProxy(t *testing.T) {
	for _, path := range []string{"wallets/id/ownership-proof", "cex/credentials", "cex/orders", "cex/status", "equities/status", "equities/orders", "equities/options", "cloud/status", "swarm/status", "solana/defi/pools", "solana/defi/action/prepare", "evm/wallets/id/send", "wallets/id/export-key", "wallets/id/defi/positions", "wallets/osint/detect", "wallets/private-send/config", "wallets/bridge/quote", "wallets/panic-evacuate", "market/options/gex", "intel/x-list", "intel/live-video/resolve"} {
		for _, m := range []string{"GET", "POST", "DELETE", "PUT"} {
			if allowed(m, "/api/v1/"+path) {
				t.Errorf("allowed %s %s", m, path)
			}
		}
	}
	for _, p := range []string{"hub/packages", "trade/accounts", "wallets/venues"} {
		if !allowed("GET", "/api/v1/"+p) {
			t.Errorf("blocked %s", p)
		}
	}
}
