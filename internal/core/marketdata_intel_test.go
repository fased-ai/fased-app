package core

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestMarketIntelHTTPSEndpointsFixtureMode(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true

	ts, token, _ := startV2HTTPTestServer(t, s)

	for _, path := range []string{
		"/api/v1/market/intel/hyperliquid?window=week",
		"/api/v1/market/intel/defillama",
		"/api/v1/market/intel/calendar?days=14",
		"/api/v1/market/intel/perps-matrix?limit=15",
		"/api/v1/market/intel/screener",
		"/api/v1/market/intel/liqmap?venue=hyperliquid&symbol=BTC",
		"/api/v1/market/intel/seasonality?venue=hyperliquid&symbol=BTC",
	} {
		resp := doV2JSONRequest(t, http.MethodGet, ts.URL+path, "", token, "", "", "application/json")
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			t.Fatalf("GET %s expected 200, got %d", path, resp.StatusCode)
		}
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			resp.Body.Close()
			t.Fatalf("GET %s invalid JSON: %v", path, err)
		}
		resp.Body.Close()
		if body["updatedAt"] == nil {
			t.Fatalf("GET %s missing updatedAt field", path)
		}
	}
}
