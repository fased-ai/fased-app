package desktop

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDesktopAllowlistHyperliquidPR5B2Routes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/market/instruments?venue=hyperliquid&network=testnet", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/candles?venue=hyperliquid&network=testnet&symbol=BTC&interval=1h&style=standard&limit=100", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/orderbook?venue=hyperliquid&network=testnet&symbol=BTC&limit=12", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/trades?venue=hyperliquid&network=testnet&symbol=BTC&limit=35", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/footprint?venue=hyperliquid&network=testnet&symbol=BTC&interval=15m&limit=24", true},
		{http.MethodGet, "http://wails.localhost/api/v1/market/stream?venue=hyperliquid&network=testnet&symbol=BTC&interval=1h&style=standard", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_1/balance?vaultAddress=0x1111111111111111111111111111111111111111", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_1/positions?vaultAddress=0x1111111111111111111111111111111111111111", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_1/spot-balances?vaultAddress=0x1111111111111111111111111111111111111111", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_1/subaccounts", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_1/twap/fills?vaultAddress=0x1111111111111111111111111111111111111111", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/orders/batch", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/orders/batch-modify", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/orders/batch-cancel", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/isolated-margin", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/twap", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/twap/42/cancel", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/schedule-cancel", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/usd-class-transfer", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/approve-agent", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/venues/ven_1/spot-balances", false},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/venues/ven_1/orders/batch", false},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
}
