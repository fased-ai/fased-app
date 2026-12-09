package desktop

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDesktopAllowlistSolanaAndDataHubPR5B3Routes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		method string
		url    string
		want   bool
	}{
		{http.MethodGet, "http://wails.localhost/api/v1/solana/tokens/audit?mint=So11111111111111111111111111111111111111112&walletId=w1&fresh=1", true},
		{http.MethodPost, "http://wails.localhost/api/v1/solana/tokens/audit", false},
		{http.MethodGet, "http://wails.localhost/api/v1/solana/tokens/audit?unknown=1", false},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/w_abc123/pnl", true},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/w_abc123/pnl", false},
		{http.MethodPost, "http://wails.localhost/api/v1/wallets/batch/swap", true},
		{http.MethodGet, "http://wails.localhost/api/v1/wallets/batch/swap", false},
		{http.MethodDelete, "http://wails.localhost/api/v1/market/custom-feeds?venue=custom&symbol=BTC&interval=1h", true},
		{http.MethodDelete, "http://wails.localhost/api/v1/market/custom-feeds?bad=1", false},
		{http.MethodDelete, "http://wails.localhost/api/v1/market/custom-feeds/custom::BTC::1h", true},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		if got := PublicRequestAllowed(req); got != tc.want {
			t.Fatalf("PublicRequestAllowed(%s %s) = %v, want %v", tc.method, tc.url, got, tc.want)
		}
	}
}
