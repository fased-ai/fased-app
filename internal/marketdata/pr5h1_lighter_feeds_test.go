package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestPR5H1LighterWSLiveOrderbookTradesLiqsAndMarketStats(t *testing.T) {
	if !supportsWSFeed(VenueLighter) {
		t.Fatalf("expected supportsWSFeed(VenueLighter) == true")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var (
		subMu    sync.Mutex
		channels = map[string]bool{}
		allSubCh = make(chan struct{}, 1)
	)
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"connected"}`))

		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				Type    string `json:"type"`
				Channel string `json:"channel"`
			}
			if json.Unmarshal(raw, &req) != nil || req.Type != "subscribe" {
				continue
			}
			subMu.Lock()
			channels[req.Channel] = true
			hasBook := channels["order_book/92"]
			hasTrade := channels["trade/92"]
			hasStats := channels["market_stats/92"]
			hasAll := channels["market_stats/all"]
			subMu.Unlock()

			switch req.Channel {
			case "order_book/92":
				// Initial full snapshot + incremental delta that adds a level and removes 3781.00.
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{
					"type":"subscribed/order_book",
					"channel":"order_book:92",
					"order_book":{
						"offset":10,
						"last_updated_at":1770007200100,
						"bids":[{"price":"3782.00","size":"4.5"},{"price":"3781.00","size":"2.0"}],
						"asks":[{"price":"3783.00","size":"3.0"}]
					}
				}`))
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{
					"type":"update/order_book",
					"channel":"order_book:92",
					"order_book":{
						"offset":11,
						"last_updated_at":1770007200200,
						"bids":[{"price":"3781.00","size":"0.0000"},{"price":"3782.50","size":"1.25"}],
						"asks":[{"price":"3783.50","size":"5.0"}]
					}
				}`))
			case "trade/92":
				// Historical snapshot should NOT be emitted into live bus.
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{
					"type":"subscribed/trade",
					"channel":"trade:92",
					"trades":[{"trade_id":1,"trade_id_str":"hist-1","type":"trade","market_id":92,"market_symbol":"XAU","size":"1.0","price":"3700.00","is_maker_ask":true,"timestamp":1770007100000}]
				}`))
				// Live trade + live liquidation.
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{
					"type":"update/trade",
					"channel":"trade:92",
					"trades":[{"trade_id":2,"trade_id_str":"live-2","type":"trade","market_id":92,"market_symbol":"XAU","size":"2.5","price":"3782.75","is_maker_ask":true,"timestamp":1770007200300}],
					"liquidation_trades":[{"trade_id":3,"trade_id_str":"liq-3","type":"liquidation","market_id":92,"market_symbol":"XAU","size":"10.0","price":"3782.00","is_maker_ask":false,"timestamp":1770007200400}]
				}`))
			case "market_stats/92":
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{
					"type":"update/market_stats",
					"channel":"market_stats:92",
					"timestamp":1770007200500,
					"market_stats":{
						"symbol":"XAU",
						"market_id":92,
						"mark_price":"3784.25",
						"index_price":"3784.00",
						"mid_price":"3784.10",
						"last_trade_price":"3784.20",
						"open_interest_usd":"91234567.5",
						"current_funding_rate":"0.00025",
						"daily_quote_token_volume":"88400000",
						"daily_price_change":"1.42"
					}
				}`))
			case "market_stats/all":
				_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{
					"type":"subscribed/market_stats",
					"channel":"market_stats:all",
					"timestamp":1770007200600,
					"market_stats":{
						"0":{"symbol":"ETH","market_id":0,"mark_price":"3355.5","mid_price":"3355.25","last_trade_price":"3355.0"},
						"1":{"symbol":"BTC","market_id":1,"mark_price":"95120.0","mid_price":"95125.0","last_trade_price":"95119.0"}
					}
				}`))
			}
			if hasBook && hasTrade && hasStats && hasAll {
				select {
				case allSubCh <- struct{}{}:
				default:
				}
			}
		}
	}))
	defer wsSrv.Close()

	lighterDetailsJSON := `{
		"code": 200,
		"order_book_details": [
			{"symbol":"ETH","market_id":0,"status":"active","last_trade_price":3350.0,"daily_price_change":0.5,"daily_quote_token_volume":120000000,"open_interest":10000,"size_decimals":3,"price_decimals":2,"default_initial_margin_fraction":200},
			{"symbol":"BTC","market_id":1,"status":"active","last_trade_price":95000.0,"daily_price_change":1.1,"daily_quote_token_volume":250000000,"open_interest":5000,"size_decimals":4,"price_decimals":1,"default_initial_margin_fraction":200},
			{"symbol":"XAU","market_id":92,"status":"active","last_trade_price":3780.0,"daily_price_change":-0.5,"daily_quote_token_volume":60000000,"open_interest":5000,"size_decimals":2,"price_decimals":2,"default_initial_margin_fraction":500}
		]
	}`

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		Now:         func() time.Time { return time.UnixMilli(1770007200600).UTC() },
		WSEndpoints: map[string]string{VenueLighter: wsURL},
		HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "orderBookDetails") {
				return pr5f2JSONResp(200, lighterDetailsJSON), nil
			}
			return pr5f2JSONResp(404, `{"error":"not found"}`), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Subscribe using alias XAUUSD (resolves to market_id 92), plus liquidation & allmids.
	bookCh, unsubBook := svc.Subscribe(Filter{Type: "orderbook", Venue: VenueLighter, Symbol: "XAUUSD"})
	defer unsubBook()
	tradeCh, unsubTrade := svc.Subscribe(Filter{Type: "trade", Venue: VenueLighter, Symbol: "XAUUSD"})
	defer unsubTrade()
	liqCh, unsubLiq := svc.Subscribe(Filter{Type: "liquidation"})
	defer unsubLiq()
	midsCh, unsubMids := svc.Subscribe(Filter{Type: "allmids", Venue: VenueLighter})
	defer unsubMids()
	releaseSym := svc.AcquireFeed(VenueLighter, "XAUUSD")
	defer releaseSym()
	releaseMids := svc.AcquireAllMids(VenueLighter)
	defer releaseMids()

	select {
	case <-allSubCh:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for Lighter WS subscriptions")
	}

	// Verify live book update with delta applied (3782.50 added, 3781.00 removed).
	var gotBook OrderBookSnapshot
	deadline := time.After(3 * time.Second)
	for len(gotBook.Bids) == 0 || gotBook.Bids[0].Price != 3782.50 {
		select {
		case ev := <-bookCh:
			if snap, ok := ev.Payload.(OrderBookSnapshot); ok {
				gotBook = snap
			}
		case <-deadline:
			t.Fatalf("timed out waiting for Lighter orderbook delta, last=%+v", gotBook)
		}
	}
	if len(gotBook.Bids) != 2 || gotBook.Bids[0].Price != 3782.50 || gotBook.Bids[1].Price != 3782.00 {
		t.Fatalf("unexpected Lighter bids after delta removal: %+v", gotBook.Bids)
	}
	if len(gotBook.Asks) != 2 || gotBook.Asks[0].Price != 3783.00 || gotBook.Asks[1].Price != 3783.50 {
		t.Fatalf("unexpected Lighter asks after delta: %+v", gotBook.Asks)
	}

	// Verify ONLY live trade arrived (historical snapshot skipped) with taker BUY (is_maker_ask=true).
	select {
	case ev := <-tradeCh:
		tr, ok := ev.Payload.(TradeTick)
		if !ok {
			t.Fatalf("expected TradeTick payload, got %T", ev.Payload)
		}
		if tr.ID != "live-2" || tr.Side != "buy" || tr.Price != 3782.75 || tr.Size != 2.5 {
			t.Fatalf("unexpected live Lighter trade: %+v", tr)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for live Lighter trade")
	}

	// Verify live liquidation event emitted from liquidation_trades.
	select {
	case ev := <-liqCh:
		liq, ok := ev.Payload.(LiquidationEvent)
		if !ok {
			t.Fatalf("expected LiquidationEvent payload, got %T", ev.Payload)
		}
		if liq.Venue != VenueLighter || liq.Side != "long" || liq.NotionalUSD != 37820.0 {
			t.Fatalf("unexpected Lighter liquidation: %+v", liq)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for Lighter liquidation")
	}

	// Verify allmids WS updates from both market_stats/92 and market_stats/all.
	sawBTC := false
	sawXAU := false
	midsDeadline := time.After(3 * time.Second)
	for !sawBTC || !sawXAU {
		select {
		case ev := <-midsCh:
			if p, ok := ev.Payload.(AllMidsPayload); ok {
				if p.Mids["BTC"] == 95125.0 {
					sawBTC = true
				}
				if p.Mids["XAU"] == 3784.10 || p.Mids["XAUUSD"] == 3784.10 {
					sawXAU = true
				}
			}
		case <-midsDeadline:
			t.Fatalf("timed out waiting for Lighter allMids (sawBTC=%v sawXAU=%v)", sawBTC, sawXAU)
		}
	}

	midsSnap, err := svc.GetAllMids(ctx, VenueLighter)
	if err != nil {
		t.Fatalf("GetAllMids(lighter): %v", err)
	}
	if midsSnap.Mids["BTC"] != 95125.0 || midsSnap.Mids["ETH"] != 3355.25 {
		t.Fatalf("unexpected cached Lighter allMids: %+v", midsSnap.Mids)
	}

	// Verify ListInstruments overlays live WS funding/OI/markPrice onto XAU.
	insts, err := svc.ListInstruments(ctx, VenueLighter)
	if err != nil {
		t.Fatalf("ListInstruments(lighter): %v", err)
	}
	var xau *Instrument
	for i := range insts {
		if insts[i].Symbol == "XAU" {
			xau = &insts[i]
			break
		}
	}
	if xau == nil {
		t.Fatalf("XAU missing from Lighter instruments: %+v", insts)
	}
	if xau.MarkPrice != 3784.25 || xau.FundingRate != 0.00025 || xau.OpenInterestUSD != 91234567.5 {
		t.Fatalf("expected live WS market_stats overlay on XAU, got %+v", *xau)
	}
}

func TestPR5H1LighterRESTOrderbookTradesAndSymbolAliases(t *testing.T) {
	aliasCases := map[string]string{
		"XAUUSD":   "XAU",
		"GOLD":     "XAU",
		"silver":   "XAG",
		"EUR/USD":  "EURUSD",
		"GBP/USD":  "GBPUSD",
		"USOIL":    "WTI",
		"SPX500":   "SPX",
		"NDQ":      "NDX",
		"BTC-USDC": "BTC",
		"BTCUSDT":  "BTC",
		"BTC-PERP": "BTC",
	}
	for in, want := range aliasCases {
		if got := normalizeLighterSymbol(in); got != want {
			t.Errorf("normalizeLighterSymbol(%q) = %q, want %q", in, got, want)
		}
	}

	bookRaw := []byte(`{
		"code": 200,
		"bids": [
			{"price":"3780.00","remaining_base_amount":"1.5"},
			{"price":"3780.00","remaining_base_amount":"2.5"},
			{"price":"3781.00","remaining_base_amount":"3.0"}
		],
		"asks": [
			{"price":"3783.00","remaining_base_amount":"5.0"},
			{"price":"3782.00","remaining_base_amount":"1.2"},
			{"price":"3782.00","remaining_base_amount":"0.8"}
		]
	}`)
	book, err := ParseLighterOrderBookForVenue(bookRaw, VenueLighter, "GOLD", 10, 1770007200000)
	if err != nil {
		t.Fatalf("ParseLighterOrderBook: %v", err)
	}
	if len(book.Bids) != 2 || book.Bids[0].Price != 3781.00 || book.Bids[1].Price != 3780.00 || book.Bids[1].Size != 4.0 {
		t.Fatalf("expected aggregated descending bids, got %+v", book.Bids)
	}
	if len(book.Asks) != 2 || book.Asks[0].Price != 3782.00 || book.Asks[0].Size != 2.0 || book.Asks[1].Price != 3783.00 {
		t.Fatalf("expected aggregated ascending asks, got %+v", book.Asks)
	}
	if book.MidPrice != 3781.50 {
		t.Fatalf("expected midPrice 3781.50, got %v", book.MidPrice)
	}

	tradesRaw := []byte(`{
		"code": 200,
		"trades": [
			{"trade_id":101,"trade_id_str":"t-101","price":"1.0855","size":"5000","is_maker_ask":true,"timestamp":1770007200},
			{"trade_id":102,"price":"1.0854","size":"2500","is_maker_ask":false,"timestamp":1770007201500}
		]
	}`)
	trades, err := ParseLighterTrades(tradesRaw)
	if err != nil {
		t.Fatalf("ParseLighterTrades: %v", err)
	}
	if len(trades) != 2 {
		t.Fatalf("expected 2 trades, got %d", len(trades))
	}
	if trades[0].ID != "t-101" || trades[0].Side != "buy" || trades[0].Time != 1770007200000 {
		t.Fatalf("unexpected trade[0]: %+v", trades[0])
	}
	if trades[1].ID != "102" || trades[1].Side != "sell" || trades[1].Time != 1770007201500 {
		t.Fatalf("unexpected trade[1]: %+v", trades[1])
	}

	// End-to-end Service REST GetOrderBook & GetTrades using symbol aliases GOLD & EUR/USD.
	detailsJSON := `{"code":200,"order_book_details":[
		{"symbol":"XAU","market_id":92,"status":"active","last_trade_price":3781.5,"daily_quote_token_volume":60000000},
		{"symbol":"EURUSD","market_id":96,"status":"active","last_trade_price":1.0855,"daily_quote_token_volume":25000000}
	]}`
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(1770007202, 0).UTC() },
		HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(req.URL.Path, "orderBookDetails"):
				return pr5f2JSONResp(200, detailsJSON), nil
			case strings.Contains(req.URL.Path, "orderBookOrders"):
				if !strings.Contains(req.URL.RawQuery, "market_id=92") {
					t.Errorf("expected market_id=92 for GOLD, got %s", req.URL.RawQuery)
				}
				return pr5f2JSONResp(200, string(bookRaw)), nil
			case strings.Contains(req.URL.Path, "recentTrades"):
				if !strings.Contains(req.URL.RawQuery, "market_id=96") {
					t.Errorf("expected market_id=96 for EUR/USD, got %s", req.URL.RawQuery)
				}
				return pr5f2JSONResp(200, string(tradesRaw)), nil
			default:
				return pr5f2JSONResp(404, `{"error":"not found"}`), nil
			}
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	gotBook, err := svc.GetOrderBook(context.Background(), VenueLighter, "GOLD", 10)
	if err != nil || len(gotBook.Bids) != 2 {
		t.Fatalf("GetOrderBook(lighter, GOLD) failed: err=%v book=%+v", err, gotBook)
	}
	gotTrades, err := svc.GetTrades(context.Background(), VenueLighter, "EUR/USD", 10)
	if err != nil || len(gotTrades) != 2 || gotTrades[0].Side != "buy" {
		t.Fatalf("GetTrades(lighter, EUR/USD) failed: err=%v trades=%+v", err, gotTrades)
	}
}

func TestPR5H1LighterResamplePagination(t *testing.T) {
	// Request 200 x 3m bars -> requires 600 raw 1m bars (> 500 Lighter API cap) -> 2 pages.
	endSec := int64(1770036000) // aligned to 3m (180s)
	var candleCalls atomic.Int32
	detailsJSON := `{"code":200,"order_book_details":[{"symbol":"BTC","market_id":1,"status":"active","last_trade_price":95000,"daily_quote_token_volume":250000000}]}`

	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(endSec, 0).UTC() },
		HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "orderBookDetails") {
				return pr5f2JSONResp(200, detailsJSON), nil
			}
			if strings.Contains(req.URL.Path, "/api/v1/candles") {
				candleCalls.Add(1)
				q := req.URL.Query()
				reqEndMs, _ := strconv.ParseInt(q.Get("end_timestamp"), 10, 64)
				reqStartMs, _ := strconv.ParseInt(q.Get("start_timestamp"), 10, 64)
				reqCount, _ := strconv.Atoi(q.Get("count_back"))
				if reqCount > 500 || reqCount <= 0 {
					reqCount = 500
				}
				// Generate up to 500 1m bars ending at reqEndMs (inclusive of minute buckets).
				pageEndSec := (reqEndMs / 1000 / 60) * 60
				pageStartSec := reqStartMs / 1000
				var sb strings.Builder
				sb.WriteString(`{"code":200,"r":"1m","c":[`)
				first := true
				startBar := pageEndSec - int64(reqCount-1)*60
				if startBar < pageStartSec {
					startBar = pageStartSec
				}
				for ts := startBar; ts <= pageEndSec; ts += 60 {
					if !first {
						sb.WriteByte(',')
					}
					first = false
					px := 95000.0 + float64((ts/60)%100)
					sb.WriteString(fmt.Sprintf(`{"t":%d,"o":%.2f,"h":%.2f,"l":%.2f,"c":%.2f,"v":1.0,"V":95000.0}`, ts*1000, px, px+5, px-5, px+1))
				}
				sb.WriteString(`]}`)
				return pr5f2JSONResp(200, sb.String()), nil
			}
			return pr5f2JSONResp(404, `{"error":"not found"}`), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	series, err := svc.GetCandles(context.Background(), VenueLighter, "BTC", "3m", TransformOptions{Style: StyleStandard}, 200)
	if err != nil {
		t.Fatalf("GetCandles(lighter, BTC, 3m, 200): %v", err)
	}
	if candleCalls.Load() < 2 {
		t.Fatalf("expected multi-page backward pagination (>=2 HTTP calls for 600 1m bars), got %d", candleCalls.Load())
	}
	if len(series.Candles) != 200 {
		t.Fatalf("expected 200 resampled 3m bars, got %d", len(series.Candles))
	}
	for i := 1; i < len(series.Candles); i++ {
		if series.Candles[i].Time <= series.Candles[i-1].Time {
			t.Fatalf("non-increasing resampled bar timestamps at %d: %d <= %d", i, series.Candles[i].Time, series.Candles[i-1].Time)
		}
	}
}

func TestPR5H1HonestUpstreamErrorsNoFakeFixtures(t *testing.T) {
	// 1. Cold upstream failure in live mode MUST return an error (never silent fake fixtures).
	failSvc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(1770007200, 0).UTC() },
		HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			return pr5f2JSONResp(503, `{"error":"upstream maintenance"}`), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService(fail): %v", err)
	}
	defer failSvc.Close()

	if items, lErr := failSvc.ListInstruments(context.Background(), VenueLighter); lErr == nil || len(items) > 0 {
		t.Fatalf("expected honest error on Lighter upstream 503 (no silent fake fixtures), got len=%d err=%v", len(items), lErr)
	}
	if items, yErr := failSvc.ListInstruments(context.Background(), VenueYahoo); yErr == nil || len(items) > 0 {
		t.Fatalf("expected honest error on Yahoo upstream 503 (no silent fake fixtures), got len=%d err=%v", len(items), yErr)
	}

	// 2. If a prior live fetch succeeded, transient outage serves real last-known live cache (not fake fixtures).
	var failUpstream atomic.Bool
	nowSec := atomic.Int64{}
	nowSec.Store(1770007200)
	liveDetails := `{"code":200,"order_book_details":[{"symbol":"XAU","market_id":92,"status":"active","last_trade_price":3812.34,"daily_quote_token_volume":77000000}]}`
	liveSvc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(nowSec.Load(), 0).UTC() },
		HTTPTransport: stubRoundTripper(func(req *http.Request) (*http.Response, error) {
			if failUpstream.Load() {
				return pr5f2JSONResp(503, `{"error":"temporary outage"}`), nil
			}
			return pr5f2JSONResp(200, liveDetails), nil
		}),
	})
	if err != nil {
		t.Fatalf("NewService(live): %v", err)
	}
	defer liveSvc.Close()

	first, err := liveSvc.ListInstruments(context.Background(), VenueLighter)
	if err != nil || len(first) != 1 || first[0].MarkPrice != 3812.34 {
		t.Fatalf("initial live Lighter fetch failed: err=%v items=%+v", err, first)
	}
	// Advance past TTL and simulate upstream 503 -> should preserve real 3812.34 last-known price.
	nowSec.Add(120)
	failUpstream.Store(true)
	cached, err := liveSvc.ListInstruments(context.Background(), VenueLighter)
	if err != nil || len(cached) != 1 || cached[0].MarkPrice != 3812.34 {
		t.Fatalf("expected last-known live Lighter cache on transient 503, got err=%v items=%+v", err, cached)
	}
}

func TestBookDepthAndExecutionIdentity(t *testing.T) {
	now := time.Unix(1800000000, 0)
	var calls atomic.Int32
	s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: stubRoundTripper(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Path, "orderBookDetails"):
			return pr5f2JSONResp(200, `{"code":200,"order_book_details":[{"symbol":"BTC","market_id":1,"status":"active","size_decimals":2,"price_decimals":1}]}`), nil
		case strings.Contains(r.URL.Path, "orderBookOrders"):
			calls.Add(1)
			return pr5f2JSONResp(200, `{"code":200,"bids":[{"price":"100","size":"1"},{"price":"99","size":"1"},{"price":"98","size":"1"}],"asks":[{"price":"101","size":"1"},{"price":"102","size":"1"},{"price":"103","size":"1"}]}`), nil
		}
		return nil, fmt.Errorf("unexpected path %s", r.URL.Path)
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	top := LoadedFeed(func() *Service { return s })
	for _, v := range []string{VenueLighter, VenueLighterTestnet} {
		t.Run(v, func(t *testing.T) {
			before := calls.Load()
			for _, limit := range []int{1, 25, 25, 1} {
				b, e := s.GetOrderBook(t.Context(), v, "BTC", limit)
				if e != nil || b.Venue != v || len(b.Bids) != min(limit, 3) || len(b.Asks) != min(limit, 3) {
					t.Errorf("depth %d got %s %d/%d %v", limit, b.Venue, len(b.Bids), len(b.Asks), e)
				}
			}
			if n := calls.Load() - before; n != 2 {
				t.Errorf("expected one depth upgrade and cached reuse, got %d requests", n)
			}
			for _, tc := range []struct {
				name   string
				change func(*OrderBookSnapshot)
			}{
				{"healthy", nil},
				{"no bids", func(b *OrderBookSnapshot) { b.Bids = nil }},
				{"no asks", func(b *OrderBookSnapshot) { b.Asks = nil }},
				{"invalid size", func(b *OrderBookSnapshot) { b.Asks[0].Size = math.Inf(1) }},
				{"invalid total", func(b *OrderBookSnapshot) { b.Bids[0].Total = math.Inf(1) }},
				{"invalid price", func(b *OrderBookSnapshot) { b.Bids[0].Price = math.NaN() }},
				{"stale", func(b *OrderBookSnapshot) { b.Time -= 60000 }},
				{"future", func(b *OrderBookSnapshot) { b.Time++ }},
				{"missing clock", func(b *OrderBookSnapshot) { b.Time = 0 }},
				{"future receipt", func(b *OrderBookSnapshot) { b.AvailableAtMs = b.Time + 1 }},
				{"locked", func(b *OrderBookSnapshot) { b.Asks[0].Price = 100 }},
				{"crossed", func(b *OrderBookSnapshot) { b.Asks[0].Price = 99 }},
				{"wrong network", func(b *OrderBookSnapshot) { b.Venue = VenueHyperliquid }},
				{"wrong instrument", func(b *OrderBookSnapshot) { b.Symbol = "ETH" }},
				{"wrong source", func(b *OrderBookSnapshot) { b.Source = "estimated" }},
				{"missing sequence", func(b *OrderBookSnapshot) { b.Quality = "sequence-verified" }},
				{"offset without continuity", func(b *OrderBookSnapshot) { b.Sequence = 17 }},
				{"missing quality", func(b *OrderBookSnapshot) { b.Quality = "" }},
				{"bad tick", func(b *OrderBookSnapshot) { b.Bids[0].Price = 99.99 }},
				{"bad size", func(b *OrderBookSnapshot) { b.Asks[0].Size = 0.001 }},
			} {
				b := buildOrderBookSnapshot(v, "BTC", now.UnixMilli(), []OrderBookLevel{{Price: 100, Size: 1}}, []OrderBookLevel{{Price: 101, Size: 1}}, v)
				if tc.change != nil {
					tc.change(&b)
				}
				s.cache.SetOrderBook(v, "BTC", b)
				bid, ask, ok := top.Top(WithTradeMarketVenue(t.Context(), v), VenueLighter, "BTC")
				if ok != (tc.change == nil) || ok && (bid != 100 || ask != 101) {
					t.Errorf("%s returned %v %v %v", tc.name, bid, ask, ok)
				}
			}
		})
	}
}

func TestExecutionBookProviderBoundaries(t *testing.T) {
	const v = VenueHyperliquidTestnet
	for _, bids := range []string{"", `{"px":"99","sz":"NaN"},{"px":"98","sz":"2"}`, `{"px":"99","sz":"1e308"},{"px":"98","sz":"1e308"}`} {
		raw := `{"coin":"BTC","time":1800000000000,"levels":[[` + bids + `],[{"px":"101","sz":"1"}]]}`
		if _, err := ParseHyperliquidBook([]byte(raw), v, "BTC"); err == nil {
			t.Errorf("accepted malformed Hyperliquid depth %s", bids)
		}
		a := &hyperliquidWSAdapter{now: func() time.Time { return time.Unix(1800000000, 0) }}
		a.handleFrame([]byte(`{"channel":"l2Book","data":`+raw+`}`), nil, func(_ string, b OrderBookSnapshot) {
			if b.Source != "sequence-gap" {
				t.Error("invalid WS depth published as usable")
			}
		}, nil)
		rows := strings.NewReplacer("px", "price", "sz", "size").Replace(bids)
		if _, err := ParseLighterOrderBookForVenue([]byte(`{"bids":[`+rows+`],"asks":[{"price":"101","size":"1"}]}`), VenueLighter, "BTC", 25, 1800000000000); err == nil {
			t.Errorf("accepted malformed Lighter depth %s", rows)
		}
	}
	if _, e := ParseHyperliquidBook([]byte(`{"coin":"ETH","time":1800000000000,"levels":[[{"px":"100","sz":"1"}],[{"px":"101","sz":"1"}]]}`), v, "BTC"); e == nil {
		t.Error("mismatched coin accepted")
	}
	a := &hyperliquidWSAdapter{now: time.Now}
	a.handleFrame([]byte(`{"channel":"l2Book","data":{"coin":"BTC","levels":[[{"px":"100","sz":"1"}],[{"px":"101","sz":"1"}]]}}`), nil, func(_ string, b OrderBookSnapshot) {
		if b.Time > 0 {
			t.Error("missing event time relabeled fresh")
		}
	}, nil)
	if _, e := ParseLighterOrderBookForVenue([]byte(`{"code":429,"bids":[{"price":"1","size":"2"}]}`), VenueLighter, "BTC", 25, 1800000000000); e == nil {
		t.Error("failed response accepted")
	}
	rows := strings.TrimSuffix(strings.Repeat(`{"price":"100","size":"1"},`, 100), ",")
	b, e := ParseLighterOrderBookForVenue([]byte(`{"code":200,"bids":[`+rows+`],"asks":[{"price":"101","size":"1"}]}`), VenueLighter, "BTC", 25, 1800000000000)
	if e != nil || b.Quality != "incomplete" {
		t.Error("truncated price aggregation looks complete")
	}
}

func TestAuditLighterPartialLastLevel(t *testing.T) {
	for _, levels := range []int{25, 26} {
		rows := make([]string, 100)
		for i := range rows {
			rows[i] = fmt.Sprintf(`{"price":"%d","size":"1"}`, 100-min(i, levels-1))
		}
		b, err := ParseLighterOrderBookForVenue([]byte(`{"code":200,"bids":[`+strings.Join(rows, ",")+`],"asks":[{"price":"101","size":"1"}]}`), VenueLighterTestnet, "BTC", 25, 1800000000000)
		if err != nil || len(b.Bids) != 25 || (b.Quality == "incomplete") != (levels == 25) {
			t.Errorf("%d prices at row cap, quality %q: %v", levels, b.Quality, err)
		}
	}
}

func TestTradeFrameSourceIdentity(t *testing.T) {
	clock := func() time.Time { return time.UnixMilli(1800000000100) }
	a := &lighterWSAdapter{now: clock, idToSym: map[int]string{0: "ETH", 1: "BTC", 92: "XAU"}}
	const row = `{"trade_id":7,"market_id":92,"market_symbol":"XAU","size":"2","price":"5","timestamp":1800000000000}`
	var got []string
	emit := func(symbol string, tick TradeTick) { got = append(got, symbol) }
	send := func(body string) {
		a.handleFrame([]byte(`{"type":"update/trade","channel":"trade:92","trades":[`+body+`]}`), emit, nil, nil)
	}
	for _, bad := range []string{
		strings.Replace(row, `"market_id":92`, `"market_id":1`, 1),
		strings.Replace(row, `"market_id":92`, `"market_id":0`, 1),
		strings.Replace(row, `"XAU"`, `"ETH"`, 1),
		strings.Replace(row, `"price":"5"`, `"price":"5","price":"10"`, 1),
		strings.Replace(row, `"price":"5"`, `"price":"5","Price":"10"`, 1),
		strings.Replace(row, "1800000000000", "0", 1),
		strings.Replace(row, "1800000000000", "1800000000101", 1),
	} {
		send(bad)
	}
	if len(got) != 0 {
		t.Errorf("delivered %d invalid Lighter rows: %v", len(got), got)
	}
	got = nil
	send(strings.Replace(row, `"market_id":92,`, "", 1))
	send(row)
	if strings.Join(got, ",") != "XAU,XAU" {
		t.Errorf("channel-scoped market: %v", got)
	}
	h := &hyperliquidWSAdapter{now: clock}
	got = nil
	h.handleFrame([]byte(`{"channel":"trades","data":[{"coin":"BTC","px":"5","px":"9","sz":"1","time":1800000000000,"tid":1}]}`), emit, nil, nil)
	if len(got) != 0 {
		t.Error("accepted ambiguous Hyperliquid price")
	}
	for _, bad := range []string{strings.Replace(row, `"market_id":92`, `"market_id":1`, 1), strings.Replace(row, `"price":"5"`, `"price":"5","price":"8"`, 1)} {
		if _, err := parseLighterTrades([]byte(`{"trades":[`+bad+`]}`), 92, "XAU"); err == nil {
			t.Error("invalid REST identity")
		}
	}

}
