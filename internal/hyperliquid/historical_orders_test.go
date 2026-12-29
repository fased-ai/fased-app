package hyperliquid

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type historicalOrdersStubTransport struct {
	body string
}

func (s *historicalOrdersStubTransport) ControlledFixture() bool { return true }

func (s *historicalOrdersStubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(s.body)),
		Request:    req,
	}, nil
}

func TestFetchHistoricalOrdersParsesAndSortsNewestFirst(t *testing.T) {
	t.Parallel()
	wire := `[
		{
			"order": {
				"coin": "ETH",
				"side": "A",
				"limitPx": "3250.5",
				"sz": "0.5",
				"origSz": "0.5",
				"oid": 1001,
				"timestamp": 1700000100000,
				"orderType": "Limit",
				"tif": "Alo",
				"reduceOnly": false
			},
			"status": "canceled",
			"statusTimestamp": 1700000200000
		},
		{
			"order": {
				"coin": "BTC",
				"side": "B",
				"limitPx": "65000.0",
				"sz": "0.0",
				"origSz": "0.02",
				"oid": 1002,
				"timestamp": 1700000500000,
				"orderType": "Stop Market",
				"isTrigger": true,
				"triggerPx": "64800.0",
				"isPositionTpsl": true,
				"reduceOnly": true
			},
			"status": "filled",
			"statusTimestamp": 1700000900000
		},
		{
			"order": {
				"coin": "BTC",
				"side": "B",
				"limitPx": "65000.0",
				"sz": "0.02",
				"origSz": "0.02",
				"oid": 1002,
				"timestamp": 1700000500000,
				"orderType": "Stop Market",
				"isTrigger": true,
				"triggerPx": "64800.0",
				"isPositionTpsl": true,
				"reduceOnly": true
			},
			"status": "open",
			"statusTimestamp": 1700000900000
		},
		{
			"order": {
				"coin": "SOL",
				"side": "B",
				"limitPx": "100.0",
				"sz": "1.0",
				"origSz": "1.0",
				"oid": 1003,
				"timestamp": 1700000950000,
				"orderType": "Limit",
				"tif": "Gtc"
			},
			"status": "open",
			"statusTimestamp": 1700000950000
		}
	]`
	cli, err := NewControlledClient("testnet", &historicalOrdersStubTransport{body: wire})
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	orders, err := cli.FetchHistoricalOrders(context.Background(), "0xE963c638959E8d15269ED65Ac101da08b536Fafa")
	if err != nil {
		t.Fatalf("FetchHistoricalOrders: %v", err)
	}
	if len(orders) != 2 {
		t.Fatalf("expected 2 orders, got %d", len(orders))
	}
	if orders[0].OrderID != 1002 || orders[0].Coin != "BTC" || orders[0].Status != "filled" || !orders[0].IsTrigger || !orders[0].ReduceOnly {
		t.Fatalf("unexpected first (newest) order: %+v", orders[0])
	}
	if orders[1].OrderID != 1001 || orders[1].Coin != "ETH" || orders[1].Status != "canceled" || orders[1].TimeInForce != "Alo" {
		t.Fatalf("unexpected second order: %+v", orders[1])
	}
}

func TestTestnetMarginEvidence(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"leverage":{"type":"isolated","value":1}}`, true},
		{`{"leverage":{"type":"cross","value":1}}`, false},
		{`{"leverage":{"type":"isolated","value":2}}`, false},
		{`{}`, false},
	} {
		cli, err := NewControlledClient("testnet", &historicalOrdersStubTransport{body: tc.body})
		if err != nil {
			t.Fatal(err)
		}
		if (cli.CheckTestnetMargin(t.Context(), "0xE963c638959E8d15269ED65Ac101da08b536Fafa", "BTC") == nil) != tc.ok {
			t.Fatal(tc.body)
		}
	}
}
