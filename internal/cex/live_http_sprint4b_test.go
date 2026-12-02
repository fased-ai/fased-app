package cex

import (
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
)

type sprint4BTransport func(*http.Request) (*http.Response, error)

func (f sprint4BTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func cexJSONResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func approxEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestSprint4BSpotEquityUSDEnrichment(t *testing.T) {
	t.Parallel()
	creds := LiveCredentials{APIKey: "k-test", APISecret: "c2VjcmV0a2V5dGVzdA=="}

	t.Run("BinanceSpotBTCAndETHValuedInUSD", func(t *testing.T) {
		client := NewClientWithHTTP(&http.Client{
			Transport: sprint4BTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/v3/account":
					return cexJSONResp(200, `{"canWithdraw":false,"balances":[{"asset":"USDT","free":"100","locked":"50"},{"asset":"BTC","free":"0.5","locked":"0.5"},{"asset":"ETH","free":"2","locked":"0"}]}`), nil
				case "/api/v3/ticker/price":
					return cexJSONResp(200, `[{"symbol":"BTCUSDT","price":"100000.00"},{"symbol":"ETHUSDT","price":"3000.00"}]`), nil
				default:
					return cexJSONResp(404, `{}`), nil
				}
			}),
		})
		snap, _, err := client.FetchBalances(t.Context(), VenueBinance, "mainnet", creds)
		if err != nil {
			t.Fatalf("FetchBalances binance failed: %v", err)
		}
		// Equity = 150 USDT + 1.0 BTC ($100k) + 2 ETH ($6k) = $106,150
		// Available = 100 USDT + 0.5 BTC ($50k) + 2 ETH ($6k) = $56,100
		if !approxEqual(snap.EquityUSD, 106150.0, 0.01) || !approxEqual(snap.AvailableUSD, 56100.0, 0.01) {
			t.Fatalf("unexpected binance enriched snapshot: equity=%.2f avail=%.2f assets=%+v", snap.EquityUSD, snap.AvailableUSD, snap.Assets)
		}
	})

	t.Run("KrakenLegacyAssetCodesXXBTAndXETHValuedInUSD", func(t *testing.T) {
		client := NewClientWithHTTP(&http.Client{
			Transport: sprint4BTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/0/private/Balance":
					return cexJSONResp(200, `{"error":[],"result":{"ZUSD":"200.0","XXBT":"0.25","XETH":"1.5"}}`), nil
				case "/0/public/Ticker":
					return cexJSONResp(200, `{"error":[],"result":{"XXBTZUSD":{"c":["96000.0","0.1"]},"XETHZUSD":{"c":["3200.0","1.0"]}}}`), nil
				default:
					return cexJSONResp(404, `{}`), nil
				}
			}),
		})
		snap, _, err := client.FetchBalances(t.Context(), VenueKraken, "mainnet", creds)
		if err != nil {
			t.Fatalf("FetchBalances kraken failed: %v", err)
		}
		// Equity = 200 + 0.25*96000 (24000) + 1.5*3200 (4800) = $29,000
		if !approxEqual(snap.EquityUSD, 29000.0, 0.01) || !approxEqual(snap.AvailableUSD, 29000.0, 0.01) {
			t.Fatalf("unexpected kraken enriched snapshot: equity=%.2f avail=%.2f assets=%+v", snap.EquityUSD, snap.AvailableUSD, snap.Assets)
		}
	})

	t.Run("CoinbaseSpotSOLAndBTCValuedInUSD", func(t *testing.T) {
		client := NewClientWithHTTP(&http.Client{
			Transport: sprint4BTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/v3/brokerage/accounts":
					return cexJSONResp(200, `{"accounts":[{"currency":"USD","available_balance":{"value":"50"},"hold":{"value":"0"}},{"currency":"SOL","available_balance":{"value":"10"},"hold":{"value":"2"}}]}`), nil
				case "/api/v3/brokerage/market/products":
					return cexJSONResp(200, `{"products":[{"product_id":"SOL-USD","price":"150.00"}]}`), nil
				default:
					return cexJSONResp(404, `{}`), nil
				}
			}),
		})
		snap, _, err := client.FetchBalances(t.Context(), VenueCoinbase, "mainnet", creds)
		if err != nil {
			t.Fatalf("FetchBalances coinbase failed: %v", err)
		}
		// Equity = 50 + 12*150 (1800) = 1850; Available = 50 + 10*150 = 1550
		if !approxEqual(snap.EquityUSD, 1850.0, 0.01) || !approxEqual(snap.AvailableUSD, 1550.0, 0.01) {
			t.Fatalf("unexpected coinbase enriched snapshot: equity=%.2f avail=%.2f assets=%+v", snap.EquityUSD, snap.AvailableUSD, snap.Assets)
		}
	})

	t.Run("GracefulFallbackWhenPublicTickerUnavailable", func(t *testing.T) {
		client := NewClientWithHTTP(&http.Client{
			Transport: sprint4BTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/api/v3/account" {
					return cexJSONResp(200, `{"canWithdraw":false,"balances":[{"asset":"USDT","free":"250","locked":"0"},{"asset":"BTC","free":"1","locked":"0"}]}`), nil
				}
				return cexJSONResp(500, `{"error":"ticker down"}`), nil
			}),
		})
		snap, _, err := client.FetchBalances(t.Context(), VenueBinance, "mainnet", creds)
		if err != nil {
			t.Fatalf("ticker error must not fail FetchBalances: %v", err)
		}
		if !approxEqual(snap.EquityUSD, 250.0, 0.01) {
			t.Fatalf("expected graceful fallback to stablecoin equity $250, got %.2f", snap.EquityUSD)
		}
	})
}
