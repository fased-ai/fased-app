package lighter

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockLighterRT struct {
	mu           sync.Mutex
	marketsCalls int
	nonceVal     int64
	userTier     string
	lastSendTx   url.Values
	lastBatchTx  url.Values
	lastTierForm url.Values
}

func (m *mockLighterRT) ControlledFixture() bool { return true }

func (m *mockLighterRT) RoundTrip(req *http.Request) (*http.Response, error) {
	var body string
	switch req.URL.Path {
	case "/api/v1/orderBookDetails":
		m.mu.Lock()
		m.marketsCalls++
		m.mu.Unlock()
		body = `{"code":200,"order_book_details":[{"symbol":"BTC","market_id":4096,"market_type":"perp","status":"active","size_decimals":5,"price_decimals":1,"supported_quote_decimals":6,"min_base_amount":"0.00020","min_quote_amount":"10.0","default_initial_margin_fraction":500,"min_initial_margin_fraction":200,"maintenance_margin_fraction":120,"mark_price":"48000.5","index_price":"48000.0","last_trade_price":48000.5,"taker_fee":"0.0000","maker_fee":"0.0000"},{"symbol":"XAU","market_id":92,"market_type":"perp","status":"active","size_decimals":4,"price_decimals":2,"supported_quote_decimals":6,"min_base_amount":"0.01","min_quote_amount":"10.0","default_initial_margin_fraction":500,"min_initial_margin_fraction":400,"mark_price":"3750.25"}],"spot_order_book_details":[{"symbol":"ETH/USDC","market_id":4098,"market_type":"spot","status":"active","size_decimals":4,"price_decimals":2,"supported_quote_decimals":6,"min_base_amount":"0.005","min_quote_amount":"10.0","last_trade_price":1450.5}]}`
	case "/api/v1/nextNonce":
		m.mu.Lock()
		n := m.nonceVal
		m.mu.Unlock()
		b, _ := json.Marshal(map[string]any{"code": 200, "nonce": n})
		body = string(b)
	case "/api/v1/account":
		body = `{"code":200,"accounts":[{"index":141,"l1_address":"0x0000000000000000000000000000000000000001","collateral":"10000.5","available_balance":"8500.25","total_asset_value":"10150.75","cross_asset_value":"10150.75","cross_maintenance_margin_requirement":"120.0","total_order_count":1,"pending_order_count":0,"positions":[{"market_id":4096,"symbol":"BTC","sign":1,"position":"0.05","avg_entry_price":"47000.0","position_value":"2400.0","unrealized_pnl":"50.0","realized_pnl":"12.5","liquidation_price":"38000.0","initial_margin_fraction":"10.00","margin_mode":0,"allocated_margin":"240.0","total_funding_paid_out":"-1.25"}],"assets":[{"symbol":"USDC","asset_id":3,"balance":"0","locked_balance":"0","margin_mode":"enabled","margin_balance":"10000.5"}]}]}`
	case "/api/v1/accountActiveOrders":
		if req.Header.Get("Authorization") == "partial" {
			msg := "market_id required"
			if req.URL.Query().Has("market_id") {
				msg = "unavailable"
			}
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"code":20001,"message":"` + msg + `"}`))}, nil
		}
		if req.Header.Get("Authorization") == "" {
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"code":20001,"message":"auth required"}`))}, nil
		}
		body = `{"code":200,"orders":[{"order_index":9001,"client_order_index":123,"market_index":4096,"is_ask":false,"type":"limit","time_in_force":"good-till-time","reduce_only":false,"price":"46500.0","initial_base_amount":"0.02","remaining_base_amount":"0.02","status":"open","created_at":1770000000}]}`
	case "/api/v1/accountInactiveOrders":
		if req.URL.Query().Get("limit") != "100" {
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader("invalid limit"))}, nil
		}
		body = `{"code":200,"orders":[{"order_index":9001,"client_order_index":123,"market_index":4096,"initial_base_amount":"0.00030","remaining_base_amount":"0","filled_base_amount":"0","status":"canceled","updated_at":1798495111}]}`
	case "/api/v1/trades":
		body = `{"code":200,"trades":[{"trade_id":777,"bid_account_pnl":"-0.008700","ask_account_pnl":"1.23","tx_hash":"0xabc","market_id":4096,"size":"0.05","price":"47000.0","usd_amount":"2350.0","ask_account_id":999,"bid_account_id":141,"is_maker_ask":true,"taker_fee":"0.705","maker_fee":"0","timestamp":1770000100,"type":"trade"}]}`
	case "/api/v1/positionFunding":
		if req.Header.Get("Authorization") == "" {
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"code":20001,"message":"auth required"}`))}, nil
		}
		body = `{"code":200,"position_fundings":[{"funding_id":11,"market_id":4096,"timestamp":1770000200,"change":"-0.42","rate":"0.0001","position_size":"0.05","position_side":"long"}]}`
	case "/api/v1/sendTx":
		raw, _ := io.ReadAll(req.Body)
		vals, _ := url.ParseQuery(string(raw))
		m.mu.Lock()
		m.lastSendTx = vals
		m.nonceVal++
		m.mu.Unlock()
		body = `{"code":200,"tx_hash":"0xsendtx_ok","predicted_execution_time_ms":25}`
	case "/api/v1/sendTxBatch":
		raw, _ := io.ReadAll(req.Body)
		vals, _ := url.ParseQuery(string(raw))
		m.mu.Lock()
		m.lastBatchTx = vals
		m.nonceVal += 2
		m.mu.Unlock()
		body = `{"code":200,"tx_hash":["0xbatch_1","0xbatch_2"],"predicted_execution_time_ms":30}`
	case "/api/v1/accountLimits":
		if req.Header.Get("Authorization") == "" {
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"code":20001,"message":"auth required"}`))}, nil
		}
		m.mu.Lock()
		tier := m.userTier
		if tier == "" {
			tier = "standard"
		}
		m.mu.Unlock()
		b, _ := json.Marshal(map[string]any{
			"code":                   200,
			"user_tier":              tier,
			"user_tier_name":         tier,
			"current_maker_fee_tick": 40,
			"current_taker_fee_tick": 100,
			"user_tier_last_update":  1770000300,
		})
		body = string(b)
	case "/api/v1/changeAccountTier":
		if req.Header.Get("Authorization") == "" {
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"code":20001,"message":"auth required"}`))}, nil
		}
		raw, _ := io.ReadAll(req.Body)
		vals, _ := url.ParseQuery(string(raw))
		m.mu.Lock()
		m.lastTierForm = vals
		if nt := vals.Get("new_tier"); nt != "" {
			m.userTier = nt
		}
		m.mu.Unlock()
		body = `{"code":200,"message":"ok"}`
	default:
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(`{"code":404}`))}, nil
	}
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestPR5H3LighterClientCatalogScalingNonceAndPrivateWS(t *testing.T) {
	t.Parallel()
	rt := &mockLighterRT{nonceVal: 5}
	cli, err := NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	ctx := context.Background()

	// 1. Catalog cache + symbol resolution (Perp, Commodity alias, Spot) + SWR cache hit.
	btc, err := cli.ResolveMarket(ctx, "BTC-USDC")
	if err != nil {
		t.Fatalf("ResolveMarket(BTC-USDC): %v", err)
	}
	if btc.MarketID != 4096 || btc.SizeDecimals != 5 || btc.PriceDecimals != 1 || btc.MaxLeverage != 50 || btc.IsSpot() {
		t.Fatalf("unexpected BTC meta: %+v", btc)
	}
	xau, err := cli.ResolveMarket(ctx, "XAUUSD")
	if err != nil || xau.MarketID != 92 || xau.MaxLeverage != 25 {
		t.Fatalf("ResolveMarket(XAUUSD): %+v err=%v", xau, err)
	}
	ethSpot, err := cli.ResolveMarket(ctx, "ETH/USDC")
	if err != nil || ethSpot.MarketID != 4098 || !ethSpot.IsSpot() || ethSpot.MaxLeverage != 1 {
		t.Fatalf("ResolveMarket(ETH/USDC): %+v err=%v", ethSpot, err)
	}
	if rt.marketsCalls != 1 {
		t.Fatalf("expected 1 cached orderBookDetails fetch, got %d", rt.marketsCalls)
	}

	// 2. Scaling round-trips.
	rawAmt, err := ScaleBaseAmount(0.05, btc.SizeDecimals)
	if err != nil || rawAmt != 5000 || UnscaleBaseAmount(rawAmt, btc.SizeDecimals) != 0.05 {
		t.Fatalf("ScaleBaseAmount(0.05, 5) = %d, err=%v", rawAmt, err)
	}
	rawPx, err := ScalePrice(48000.5, btc.PriceDecimals)
	if err != nil || rawPx != 480005 || UnscalePrice(rawPx, btc.PriceDecimals) != 48000.5 {
		t.Fatalf("ScalePrice(48000.5, 1) = %d, err=%v", rawPx, err)
	}

	// 3. Monotonic nonce allocator + reset.
	n0, err := cli.AllocateNonce(ctx, 141, 3)
	n1, err2 := cli.AllocateNonce(ctx, 141, 3)
	if err != nil || err2 != nil || n0 != 5 || n1 != 6 {
		t.Fatalf("expected nonces 5,6 got %d,%d (%v,%v)", n0, n1, err, err2)
	}
	cli.ResetNonce(141, 3)
	nResync, err := cli.AllocateNonce(ctx, 141, 3)
	if err != nil || nResync != 5 {
		t.Fatalf("expected resynced nonce 5, got %d err=%v", nResync, err)
	}

	// 4. Account state, active orders, trades, funding, sendTx, sendTxBatch.
	if _, err := cli.FetchActiveOrders(ctx, 141, -1, "partial"); err == nil {
		t.Error("failed market lookup reported empty orders")
	}
	if _, err := cli.FetchAccountState(ctx, 142); err == nil {
		t.Fatal("accepted another account’s balances and positions")
	}
	acct, err := cli.FetchAccountState(ctx, 141)
	if err != nil || len(acct.Positions) != 1 || acct.Positions[0].Leverage() != 10 || acct.Positions[0].Symbol != "BTC" {
		t.Fatalf("FetchAccountState: %+v err=%v", acct, err)
	}
	ords, err := cli.FetchActiveOrders(ctx, 141, -1, "tok-123")
	if err != nil || len(ords) != 1 || ords[0].OrderIndex != 9001 || ords[0].Symbol != "BTC" {
		t.Fatalf("FetchActiveOrders: %+v err=%v", ords, err)
	}
	trades, err := cli.FetchAccountTrades(ctx, 141, "tok-123", 10)
	if err != nil || len(trades) != 1 || trades[0].BidAccountID != 141 || trades[0].BidAccountPnL != "-0.008700" || trades[0].AskAccountPnL != "1.23" || trades[0].Symbol != "BTC" {
		t.Fatalf("FetchAccountTrades: %+v err=%v", trades, err)
	}
	funding, err := cli.FetchPositionFunding(ctx, 141, "tok-123", 10)
	if err != nil || len(funding) != 1 || funding[0].ChangeUSD != -0.42 || funding[0].Symbol != "BTC" {
		t.Fatalf("FetchPositionFunding: %+v err=%v", funding, err)
	}
	txRes, err := cli.SendTx(ctx, 14, `{"Nonce":5}`, true)
	if err != nil || txRes.TxHash != "0xsendtx_ok" || rt.lastSendTx.Get("price_protection") != "true" {
		t.Fatalf("SendTx: %+v err=%v form=%v", txRes, err, rt.lastSendTx)
	}
	batchRes, err := cli.SendTxBatch(ctx, []uint8{14, 15}, []string{`{"a":1}`, `{"b":2}`})
	if err != nil || len(batchRes.TxHashes) != 2 || rt.lastBatchTx.Get("tx_types") != "[14,15]" {
		t.Fatalf("SendTxBatch: %+v err=%v form=%v", batchRes, err, rt.lastBatchTx)
	}

	// 5. Private WS frame decoding.
	snap, _ := cli.GetMarketsCached(ctx)
	wsFrame := []byte(`{"type":"update/account_all","channel":"account_all:141","collateral":"10000.5","available_balance":"8500.25","positions":{"4096":{"market_id":4096,"symbol":"BTC","sign":1,"position":"0.05","avg_entry_price":"47000","unrealized_pnl":"50","initial_margin_fraction":"10.00"}},"trades":{"4096":[{"trade_id":888,"market_id":4096,"size":"0.01","price":"48000","bid_account_id":141,"ask_account_id":999,"is_maker_ask":true,"timestamp":1770000500}]}}`)
	ev, ok := ParseUserWSFrame(wsFrame, snap)
	if !ok || ev.Kind != "account" || len(ev.Positions) != 1 || len(ev.Trades) != 1 || ev.Trades[0].TradeID != 888 {
		t.Fatalf("ParseUserWSFrame: ok=%v ev=%+v", ok, ev)
	}

	// 6. AccountLimits & ChangeAccountTier (including legacy "premium" -> "advanced" normalization).
	lim0, err := cli.FetchAccountLimits(ctx, 141, "tok-123")
	if err != nil || lim0.UserTier != "standard" || IsLighterIntegratorTierEligible(lim0.UserTier) {
		t.Fatalf("FetchAccountLimits(standard): %+v err=%v", lim0, err)
	}
	if err := cli.ChangeAccountTier(ctx, 141, "invalid_tier", "tok-123"); err == nil {
		t.Fatal("expected ChangeAccountTier to reject invalid tier")
	}
	if err := cli.ChangeAccountTier(ctx, 141, "plus", "tok-123"); err != nil {
		t.Fatalf("ChangeAccountTier(plus): %v", err)
	}
	if rt.lastTierForm.Get("new_tier") != "plus" || rt.lastTierForm.Get("account_index") != "141" {
		t.Fatalf("unexpected changeAccountTier form: %v", rt.lastTierForm)
	}
	lim1, err := cli.FetchAccountLimits(ctx, 141, "tok-123")
	if err != nil || lim1.UserTier != "plus" || !IsLighterIntegratorTierEligible(lim1.UserTier) {
		t.Fatalf("FetchAccountLimits(plus): %+v err=%v", lim1, err)
	}
	rt.mu.Lock()
	rt.userTier = "premium_2"
	rt.mu.Unlock()
	lim2, err := cli.FetchAccountLimits(ctx, 141, "tok-123")
	if err != nil || lim2.UserTier != "advanced" || !IsLighterIntegratorTierEligible(lim2.UserTier) {
		t.Fatalf("FetchAccountLimits(premium_2 -> advanced): %+v err=%v", lim2, err)
	}
}

func TestLighterStreamClientPolicy(t *testing.T) {
	c := StreamClient()
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil || tr.DialContext == nil || tr.TLSHandshakeTimeout != 8*time.Second || c.Timeout != 0 {
		t.Fatal("unexpected stream transport")
	}
	if c.CheckRedirect == nil || c.CheckRedirect(&http.Request{}, nil) == nil {
		t.Fatal("stream may follow redirect")
	}
}

func TestLighterCancelledHistory(t *testing.T) {
	cli, err := NewControlledClient("testnet", &mockLighterRT{})
	if err != nil {
		t.Fatal(err)
	}
	history, err := cli.FetchInactiveOrders(context.Background(), 141, "test", 200)
	if err != nil || len(history) != 1 || history[0].ClientOrderIndex != 123 || history[0].FilledBaseAmount != 0 || history[0].UpdatedAtMs != 1798495111000 {
		t.Fatalf("cancelled history = %+v, %v", history, err)
	}
}

func TestTestnetMarginEvidence(t *testing.T) {
	const valid = `{"accounts":[{"index":530,"total_order_count":0,"pending_order_count":0,"positions":[{"symbol":"BTC","position":"0.00000","margin_mode":1,"initial_margin_fraction":"100.00"}]}]}`
	for _, tc := range []struct{ old, new string }{
		{"530", "531"}, {"100.00", "20.00"}, {"mode\":1", "mode\":0"}, {"0.00000", "0.01"}, {"0.00000", "bad"}, {"BTC", "ETH"}, {"count\":0", "count\":1"}, {"", ""},
	} {
		var snapshot testnetMarginSnapshot
		if err := json.Unmarshal([]byte(strings.Replace(valid, tc.old, tc.new, 1)), &snapshot); err != nil {
			if tc.new == "bad" {
				continue
			}
			t.Fatal(err)
		}
		if snapshot.ready(530, "BTC") != (tc.old == "") {
			t.Error(tc)
		}
	}
}

func TestBlock3UnsentNonce(t *testing.T) {
	c, err := NewControlledClient("testnet", &mockLighterRT{nonceVal: 5})
	if err != nil {
		t.Fatal(err)
	}
	take := func(want int64) {
		t.Helper()
		if got, err := c.AllocateNonce(t.Context(), 530, 3); err != nil || got != want {
			t.Fatalf("got %d want %d: %v", got, want, err)
		}
	}
	release := func(n int64) { c.ReleaseUnsentNonce(530, 3, n) }
	take(5)
	take(6)
	release(5)
	take(7)
	release(7)
	take(7)
	take(8)
}

type interruptedTrades struct {
	mockLighterRT
	fail bool
}

func (rt *interruptedTrades) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != "/api/v1/trades" {
		return rt.mockLighterRT.RoundTrip(req)
	}
	if req.URL.Query().Get("cursor") != "" && rt.fail {
		return nil, io.ErrUnexpectedEOF
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":200,"next_cursor":"again","trades":[{"trade_id":10,"timestamp":1798550000000}]}`)), Header: http.Header{}}, nil
}

func TestLighterIncompleteHistory(t *testing.T) {
	for _, fail := range []bool{false, true} {
		c, err := NewControlledClient("testnet", &interruptedTrades{fail: fail})
		if err != nil {
			t.Fatal(err)
		}
		if trades, err := c.FetchAccountTrades(t.Context(), 141, "fixture", 500); err == nil {
			t.Errorf("reported %d partial trades complete, failed=%v", len(trades), fail)
		}
	}
}
