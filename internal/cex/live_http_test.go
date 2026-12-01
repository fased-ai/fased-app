package cex

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestCEXLiveHTTPBrokerTagsBalancesAndCancel(t *testing.T) {
	t.Setenv("FASED_BINANCE_BROKER_ID", "FSD42")
	t.Setenv("FASED_OKX_BROKER_TAG", "fasedokx")
	t.Setenv("FASED_BYBIT_REFERER", "FASED_BYB")
	t.Setenv("FASED_COINBASE_PARTNER_ID", "fasedcb")

	var captured []*http.Request
	var capturedBodies []string
	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			captured = append(captured, r)
			b, _ := io.ReadAll(r.Body)
			capturedBodies = append(capturedBodies, string(b))
			switch {
			case strings.Contains(r.URL.Host, "binance") && strings.Contains(r.URL.Path, "/account"):
				return jsonResp(200, `{"canWithdraw":true,"balances":[{"asset":"USDT","free":"420.5","locked":"10"}]}`), nil
			case strings.Contains(r.URL.Host, "binance") && r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/order"):
				return jsonResp(200, `{"orderId":991234}`), nil
			case strings.Contains(r.URL.Host, "binance") && r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/order"):
				return jsonResp(200, `{"orderId":991234,"status":"CANCELED"}`), nil
			case strings.Contains(r.URL.Host, "okx") && strings.Contains(r.URL.Path, "/trade/order"):
				return jsonResp(200, `{"code":"0","data":[{"ordId":"okx-777"}]}`), nil
			case strings.Contains(r.URL.Host, "bybit") && strings.Contains(r.URL.Path, "/order/create"):
				return jsonResp(200, `{"retCode":0,"result":{"orderId":"byb-888"}}`), nil
			case strings.Contains(r.URL.Host, "coinbase") && strings.Contains(r.URL.Path, "/brokerage/orders"):
				return jsonResp(200, `{"success":true,"success_response":{"order_id":"cb-999"}}`), nil
			default:
				return jsonResp(404, `{"error":"unexpected"}`), nil
			}
		}),
	}
	cli := NewClientWithHTTP(hc)
	ctx := context.Background()
	creds := LiveCredentials{APIKey: "test-key-123456", APISecret: "test-secret-12345678", Passphrase: "pass"}

	// 1. Binance TestConnection detects canWithdraw=true and parses live USDT equity.
	probe, err := cli.TestConnection(ctx, VenueBinance, "testnet", creds)
	if err != nil {
		t.Fatalf("binance TestConnection failed: %v", err)
	}
	if !probe.OK || !probe.WithdrawalsDetected || probe.EquityUSD != 430.5 || probe.AvailableUSD != 420.5 || !probe.BrokerTagEnabled {
		t.Fatalf("unexpected binance probe: %+v", probe)
	}

	// 2. Binance SubmitLiveOrder prefixes newClientOrderId with x-FSD42.
	binRec, err := cli.SubmitLiveOrder(ctx, "testnet", creds, OrderRequest{
		Venue: VenueBinance, Symbol: "BTC-USD", Side: "BUY", OrderType: "LIMIT", Quantity: 0.001, Price: 60000, ClientOrderID: "ord1",
	})
	if err != nil {
		t.Fatalf("binance SubmitLiveOrder failed: %v", err)
	}
	if binRec.ExchangeOrderID != "991234" || binRec.BrokerTag != "FSD42" || !strings.HasPrefix(binRec.ID, "x-FSD42") {
		t.Fatalf("unexpected binance receipt: %+v", binRec)
	}
	if !strings.Contains(captured[1].URL.RawQuery, "newClientOrderId=x-FSD42ord1") {
		t.Fatalf("expected x-FSD42 broker prefix in Binance query, got %q", captured[1].URL.RawQuery)
	}

	// 3. Binance CancelLiveOrder hits DELETE /api/v3/order.
	if err := cli.CancelLiveOrder(ctx, VenueBinance, "testnet", creds, "BTC-USD", "991234"); err != nil {
		t.Fatalf("binance CancelLiveOrder failed: %v", err)
	}

	// 4. OKX SubmitLiveOrder injects JSON body "tag": "fasedokx" and OK-ACCESS-PASSPHRASE.
	okxRec, err := cli.SubmitLiveOrder(ctx, "testnet", creds, OrderRequest{
		Venue: VenueOKX, Symbol: "ETH-USD", Side: "BUY", OrderType: "LIMIT", Quantity: 0.05, Price: 3000,
	})
	if err != nil {
		t.Fatalf("okx SubmitLiveOrder failed: %v", err)
	}
	if okxRec.ExchangeOrderID != "okx-777" || okxRec.BrokerTag != "fasedokx" {
		t.Fatalf("unexpected okx receipt: %+v", okxRec)
	}
	var okxBody map[string]any
	if err := json.Unmarshal([]byte(capturedBodies[3]), &okxBody); err != nil || okxBody["tag"] != "fasedokx" {
		t.Fatalf("expected OKX body tag=fasedokx, got %s", capturedBodies[3])
	}
	if captured[3].Header.Get("OK-ACCESS-PASSPHRASE") != "pass" {
		t.Fatalf("missing OK-ACCESS-PASSPHRASE header")
	}

	// 5. Bybit SubmitLiveOrder injects Referer and X-BAPI-REFERER headers.
	bybRec, err := cli.SubmitLiveOrder(ctx, "testnet", creds, OrderRequest{
		Venue: VenueBybit, Symbol: "SOL-USD", Side: "SELL", OrderType: "LIMIT", Quantity: 1, Price: 150,
	})
	if err != nil {
		t.Fatalf("bybit SubmitLiveOrder failed: %v", err)
	}
	if bybRec.ExchangeOrderID != "byb-888" {
		t.Fatalf("unexpected bybit receipt: %+v", bybRec)
	}
	if captured[4].Header.Get("Referer") != "FASED_BYB" || captured[4].Header.Get("X-BAPI-REFERER") != "FASED_BYB" {
		t.Fatalf("missing Bybit broker Referer headers: %v", captured[4].Header)
	}

	// 6. Coinbase SubmitLiveOrder injects X-CB-PARTNER-ID header.
	cbRec, err := cli.SubmitLiveOrder(ctx, "mainnet", creds, OrderRequest{
		Venue: VenueCoinbase, Symbol: "BTC-USD", Side: "BUY", OrderType: "LIMIT", Quantity: 0.001, Price: 60000,
	})
	if err != nil {
		t.Fatalf("coinbase SubmitLiveOrder failed: %v", err)
	}
	if cbRec.ExchangeOrderID != "cb-999" || captured[5].Header.Get("X-CB-PARTNER-ID") != "fasedcb" {
		t.Fatalf("unexpected coinbase result or missing partner header: %+v", cbRec)
	}

	// 7. Untrusted origin rejection check.
	if err := ValidateOriginURL(VenueBinance, "mainnet", "https://evil.example.com/api/v3/order"); err == nil {
		t.Fatal("expected untrusted mainnet origin to be denied")
	}
}
