package predictions

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFetchUserPositionsTradesAndGammaSearch(t *testing.T) {
	t.Parallel()
	const addr = "0x86c100000000000000000000000000000000fa50"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/positions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"proxy_wallet":    addr,
						"token_id":        "tok_win",
						"condition_id":    "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
						"current_size":    50.0,
						"avg_price":       0.40,
						"entry_cost_usdc": 20.0,
						"current_price":   1.0,
						"current_value":   50.0,
						"unrealized_pnl":  30.0,
						"total_pnl":       30.0,
						"percent_pnl":     150.0,
						"status":          "OPEN",
						"redeemable":      true,
						"negative_risk":   false,
						"title":           "Will CPI drop?",
						"slug":            "cpi-drop",
						"outcome":         "YES",
						"outcome_index":   0,
					},
					{
						"proxy_wallet":    addr,
						"token_id":        "tok_open",
						"condition_id":    "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
						"current_size":    100.0,
						"avg_price":       0.60,
						"entry_cost_usdc": 60.0,
						"current_price":   0.65,
						"current_value":   65.0,
						"unrealized_pnl":  5.0,
						"total_pnl":       5.0,
						"percent_pnl":     8.33,
						"status":          "OPEN",
						"redeemable":      false,
						"negative_risk":   true,
						"title":           "Fed rate decision?",
						"slug":            "fed-rate",
						"outcome":         "YES",
						"outcome_index":   0,
					},
				},
			})
		case "/v2/trades":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"proxy_wallet":     addr,
						"side":             "BUY",
						"token_id":         "tok_open",
						"condition_id":     "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
						"size":             100.0,
						"price":            0.60,
						"timestamp":        1760000000,
						"title":            "Fed rate decision?",
						"slug":             "fed-rate",
						"outcome":          "YES",
						"transaction_hash": "0xtx1",
					},
				},
			})
		case "/public-search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"events": []map[string]any{
					{
						"slug":  "fed-decision-jan",
						"title": "Fed Decision",
						"markets": []map[string]any{
							{
								"id":              "3215012",
								"conditionId":     "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
								"slug":            "fed-no-change",
								"question":        "Will Fed hold rates?",
								"active":          true,
								"closed":          false,
								"acceptingOrders": true,
								"outcomes":        `["Yes","No"]`,
								"outcomePrices":   `["0.34","0.66"]`,
								"volume24hr":      790000,
								"liquidityNum":    490000,
							},
						},
					},
				},
			})
		case "/book":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"bids": []map[string]string{
					{"price": "0.33", "size": "1200"},
					{"price": "0.32", "size": "2400"},
				},
				"asks": []map[string]string{
					{"price": "0.34", "size": "900"},
					{"price": "0.35", "size": "1800"},
				},
			})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	cli := NewPolymarketClient(ClientConfig{
		GammaBase:  srv.URL,
		CLOBBase:   srv.URL,
		DataBase:   srv.URL,
		HTTPClient: srv.Client(),
	})

	sum, err := cli.FetchUserPositions(t.Context(), "evm-1", addr, true)
	if err != nil {
		t.Fatalf("FetchUserPositions: %v", err)
	}
	if len(sum.Positions) != 2 || sum.RedeemableCount != 1 || sum.TotalValueUSD != 115.0 || sum.RedeemableValueUSD != 50.0 {
		t.Fatalf("unexpected positions summary: %+v", sum)
	}
	if !sum.Positions[0].Redeemable {
		t.Fatalf("expected redeemable position sorted first, got %+v", sum.Positions[0])
	}

	trades, err := cli.FetchUserTrades(t.Context(), addr, 50)
	if err != nil || len(trades) != 1 || trades[0].Side != "BUY" || trades[0].Price != 0.60 {
		t.Fatalf("unexpected trades: %+v err=%v", trades, err)
	}

	found, err := cli.SearchGammaMarkets(t.Context(), "fed", 10)
	if err != nil || len(found) != 1 || found[0].ID != "poly-3215012" || found[0].YesProb != 0.34 {
		t.Fatalf("unexpected gamma search results: %+v err=%v", found, err)
	}

	bid, ask, bids, asks, err := cli.fetchCLOBBookDepth(t.Context(), "tok_open")
	if err != nil || bid != 0.33 || ask != 0.34 || len(bids) != 2 || len(asks) != 2 {
		t.Fatalf("unexpected CLOB depth: bid=%v ask=%v bids=%+v asks=%+v err=%v", bid, ask, bids, asks, err)
	}

	// Verify SignatureType 1/2 (Proxy / Safe) separates Maker (funder) from Signer (EOA).
	book := fixtureMarketBook("poly_fed_cut", "fed-cut-25bps-q3", time.Now().UTC())
	const safeAddr = "0x1234567890abcdef1234567890abcdef12345678"
	intent, _, _, _, err := BuildOrderIntent(OrderRequest{
		MarketID:      book.MarketID,
		Outcome:       "YES",
		Side:          "buy",
		NotionalUSD:   50,
		LimitPrice:    0.63,
		SignatureType: 2,
		FunderAddress: safeAddr,
	}, book, addr, time.Now().UTC())
	if err != nil {
		t.Fatalf("BuildOrderIntent Safe: %v", err)
	}
	if intent.SignatureType != 2 || !strings.EqualFold(intent.Maker, safeAddr) || !strings.EqualFold(intent.Signer, addr) {
		t.Fatalf("expected Safe maker=%s signer=%s sigType=2, got %+v", safeAddr, addr, intent)
	}
	// Missing funderAddress for signatureType=2 must fail closed.
	if _, _, _, _, err := BuildOrderIntent(OrderRequest{
		MarketID:      book.MarketID,
		Outcome:       "YES",
		Side:          "buy",
		NotionalUSD:   50,
		LimitPrice:    0.63,
		SignatureType: 2,
	}, book, addr, time.Now().UTC()); err == nil {
		t.Fatal("expected error when funderAddress missing for signatureType=2")
	}
}

func TestPolymarketFixtureFillReplay(t *testing.T) {
	const address = "0x86c100000000000000000000000000000000fa50"
	now := time.Unix(1797662700, 0)
	read := func() []PolymarketTradeFill {
		c := NewPolymarketClient(ClientConfig{FixtureMode: true, Now: func() time.Time { return now }})
		rows, err := c.FetchUserTrades(t.Context(), address, 50)
		if err != nil || len(rows) != 2 {
			t.Fatalf("fills %d %v", len(rows), err)
		}
		return rows
	}
	first := read()
	now = now.Add(24 * time.Hour)
	for k, row := range read() {
		if first[k].TransactionHash != row.TransactionHash || first[k].Timestamp != row.Timestamp {
			t.Fatalf("historical fill %d moved from %d to %d", k, first[k].Timestamp, row.Timestamp)
		}
	}
}

func TestPolymarketTradesCursorChain(t *testing.T) {
	const addr = "0x86c100000000000000000000000000000000fa50"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/v2/trades" || !strings.EqualFold(q.Get("user"), addr) {
			http.Error(w, "bad address", 400)
			return
		}
		var next any = "a+b"
		side := "SELL"
		switch q.Get("cursor") {
		case "a+b":
			next = nil
			side = "BUY"
		case "":
		default:
			http.Error(w, "bad cursor", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"proxy_wallet": addr, "transaction_hash": "hash" + side, "side": side, "token_id": "101", "size": 12.345678, "price": 0.42, "timestamp": 123}}, "pagination": map[string]any{"next_cursor": next}})
	}))
	defer server.Close()
	c := NewPolymarketClient(ClientConfig{HTTPClient: server.Client(), DataBase: server.URL})
	fills, err := c.FetchUserTrades(t.Context(), addr, 200)
	if err != nil || len(fills) != 2 || fills[0].Side != "SELL" || fills[1].Side != "BUY" || fills[1].Size != 12.345678 {
		t.Fatalf("cursor chain: %+v %v", fills, err)
	}
}

func TestPolymarketPaperLotBoundary(t *testing.T) {
	for _, size := range []float64{0.29, 0.28999} {
		r := OrderRecord{Side: "buy", Shares: 10.29, LimitPrice: 0.52}
		err := r.fillPaper(MarketBook{Fees: &MarketFees{}, YesAsks: []BookLevel{{Price: 0.50, Size: 10}, {Price: 0.52, Size: size}}})
		if (err == nil) != (size == 0.29) {
			t.Errorf("last size %v: %v", size, err)
		}
	}
}
