package core

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestParseStreamTopicHIP3AndHLUser(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw      string
		wantKind string
		wantVen  string
		wantSym  string
		wantIv   string
		wantSt   string
		wantAcct string
		wantVlt  string
		wantErr  bool
	}{
		{
			raw:      "candle:hyperliquid:xyz:XYZ100:1h",
			wantKind: "candle",
			wantVen:  marketdata.VenueHyperliquid,
			wantSym:  "xyz:XYZ100",
			wantIv:   "1h",
			wantSt:   marketdata.StyleStandard,
		},
		{
			raw:      "candle:hyperliquid_testnet:xyz:NVDA:15m:heikin_ashi",
			wantKind: "candle",
			wantVen:  marketdata.VenueHyperliquidTestnet,
			wantSym:  "xyz:NVDA",
			wantIv:   "15m",
			wantSt:   marketdata.StyleHeikinAshi,
		},
		{
			raw:      "orderbook:hyperliquid:xyz:XYZ100",
			wantKind: "orderbook",
			wantVen:  marketdata.VenueHyperliquid,
			wantSym:  "xyz:XYZ100",
		},
		{
			raw:      "trade:hyperliquid_testnet:BTC",
			wantKind: "trade",
			wantVen:  marketdata.VenueHyperliquidTestnet,
			wantSym:  "BTC",
		},
		{
			raw:      "footprint:hyperliquid:xyz:XYZ100:5m",
			wantKind: "footprint",
			wantVen:  marketdata.VenueHyperliquid,
			wantSym:  "xyz:XYZ100",
			wantIv:   "5m",
		},
		{
			raw:      "hl_user:ven_abc123",
			wantKind: "hl_user",
			wantAcct: "ven_abc123",
		},
		{
			raw:      "hl_user:ven_abc123:0x1111111111111111111111111111111111111111",
			wantKind: "hl_user",
			wantAcct: "ven_abc123",
			wantVlt:  "0x1111111111111111111111111111111111111111",
		},
		{
			raw:     "hl_user:ven_abc123:not-an-address",
			wantErr: true,
		},
		{
			raw:     "candle:hyperliquid:BTC:1h:not_a_style",
			wantErr: true,
		},
	}

	for _, tc := range cases {
		got, err := parseStreamTopic(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("parseStreamTopic(%q) expected error, got %+v", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("parseStreamTopic(%q) unexpected error: %v", tc.raw, err)
		}
		if got.kind != tc.wantKind || got.market.Venue != tc.wantVen || got.market.Symbol != tc.wantSym ||
			got.market.Interval != tc.wantIv || got.market.Style != tc.wantSt ||
			got.user.Account != tc.wantAcct || got.user.Vault != tc.wantVlt {
			t.Fatalf("parseStreamTopic(%q) = %+v", tc.raw, got)
		}
	}
}

func TestHyperliquidPR5B2EndpointsAndTestnetParity(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Testnet marketdata routing isolates venue as hyperliquid_testnet.
	instResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/market/instruments?venue=hyperliquid&network=testnet", "", token, "", "", "application/json")
	var instOut struct {
		Instruments []marketdata.Instrument `json:"instruments"`
	}
	_ = json.NewDecoder(instResp.Body).Decode(&instOut)
	instResp.Body.Close()
	if instResp.StatusCode != 200 || len(instOut.Instruments) == 0 {
		t.Fatalf("testnet instruments failed: status=%d count=%d", instResp.StatusCode, len(instOut.Instruments))
	}
	for _, it := range instOut.Instruments {
		if it.Venue != marketdata.VenueHyperliquidTestnet {
			t.Fatalf("expected hyperliquid_testnet venue, got %q", it.Venue)
		}
		if it.Category == "outcome" || it.AssetClass == "outcome" {
			t.Fatalf("HIP-4 outcome leaked: %+v", it)
		}
	}

	// 2. Create Testnet Hyperliquid account with 50x leverage cap and verify L1 endpoints.
	createBody, _ := json.Marshal(tradeexec.CreateVenueAccountRequest{
		Name:         "HL Testnet L1",
		AccountType:  "hyperliquid_api",
		Venue:        "hyperliquid",
		Network:      "testnet",
		MainAddress:  "0x2222222222222222222222222222222222222222",
		AgentAddress: "0x3333333333333333333333333333333333333333",
		Policy: VenueAccountPolicy{
			ApprovalMode:      "semi_auto",
			MaxOrderUSD:       5000,
			MaxDailyVolumeUSD: 50000,
			MaxDailyLossUSD:   5000,
			MaxLeverage:       venuecrypto.HyperliquidMaxHardLeverage,
		},
	})
	cResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, string(createBody), "application/json")
	var created struct {
		Account VenueAccountPublic `json:"account"`
	}
	_ = json.NewDecoder(cResp.Body).Decode(&created)
	cResp.Body.Close()
	if cResp.StatusCode != 201 || created.Account.Policy.MaxLeverage != 50 {
		t.Fatalf("create HL 50x account failed: status=%d lev=%d", cResp.StatusCode, created.Account.Policy.MaxLeverage)
	}
	acctID := created.Account.ID
	for _, agent := range []string{"0x2222222222222222222222222222222222222222", "0x4444444444444444444444444444444444444444"} {
		r := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/approve-agent", ts.URL, token, csrf, `{"agentAddress":"`+agent+`"}`, "application/json")
		r.Body.Close()
		if r.StatusCode != 400 {
			t.Errorf("approval target outside registered agent accepted: %d", r.StatusCode)
		}
	}
	for _, owner := range []string{"", "0x3333333333333333333333333333333333333333"} {
		var request tradeexec.CreateVenueAccountRequest
		if err := json.Unmarshal(createBody, &request); err != nil {
			t.Fatal(err)
		}
		request.Name = "Invalid owner " + owner
		request.MainAddress = owner
		body, _ := json.Marshal(request)
		r := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, string(body), "application/json")
		r.Body.Close()
		if r.StatusCode != 400 {
			t.Errorf("missing or identical owner accepted: %d", r.StatusCode)
		}
	}

	// 3. Subscribe/unsubscribe hl_user stream in fixture mode cleanly without dialing upstream.
	ch, unsub, sErr := st.hl.SubscribeHyperliquidUserStream(t.Context(), acctID, "")
	if sErr != nil || ch == nil {
		t.Fatalf("subscribeHyperliquidUserStream failed: %v", sErr)
	}
	unsub()

	// 4. Spot balances, subaccounts, TWAP fills.
	for _, path := range []string{"/spot-balances", "/subaccounts", "/twap/fills"} {
		r := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+acctID+path, "", token, "", "", "application/json")
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("GET %s expected 200, got %d", path, r.StatusCode)
		}
	}

	// 5. Batch order (HIP-3 + normalTpsl), batch modify, batch cancel, isolated margin, native TWAP + cancel, schedule cancel.
	postCases := []struct {
		path string
		body string
	}{
		{"/orders/batch", `{"grouping":"normalTpsl","orders":[{"symbol":"xyz:XYZ100","side":"buy","quantity":0.1,"price":26659,"orderType":"limit","leverage":10,"marginMode":"isolated"},{"symbol":"xyz:XYZ100","side":"sell","quantity":0.1,"price":27000,"orderType":"trigger","reduceOnly":true,"triggerPrice":27000,"triggerIsMarket":true,"tpsl":"tp"}]}`},
		{"/orders/batch-modify", `{"modifies":[{"orderId":101,"order":{"symbol":"BTC","side":"buy","price":95000,"size":0.01,"timeInForce":"Gtc"}}]}`},
		{"/orders/batch-cancel", `{"cancels":[{"symbol":"BTC","orderId":101}]}`},
		{"/isolated-margin", `{"symbol":"BTC","side":"long","deltaUsd":25}`},
		{"/twap", `{"symbol":"BTC","side":"buy","quantity":0.02,"minutes":30,"randomize":true,"leverage":5,"marginMode":"cross"}`},
		{"/twap/77/cancel", `{"symbol":"BTC"}`},
		{"/schedule-cancel", `{"timeMs":1800000000000}`},
		{"/usd-class-transfer", `{"amount":"50","toPerp":true}`},
		{"/approve-agent", `{"agentAddress":"0x3333333333333333333333333333333333333333","agentName":"FasedAgent"}`},
	}
	for _, pc := range postCases {
		r := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+pc.path, ts.URL, token, csrf, pc.body, "application/json")
		if r.StatusCode != 200 {
			var failure struct {
				Error string `json:"error"`
			}
			_ = json.NewDecoder(r.Body).Decode(&failure)
			r.Body.Close()
			t.Fatalf("POST %s expected 200, got %d: %s", pc.path, r.StatusCode, failure.Error)
		}
		r.Body.Close()
	}

	for _, bad := range []string{`{"cancels":[{"symbol":"BTC","orderId":0}]}`, `{"cancels":[{"symbol":"BTC","orderId":101},{"symbol":"BTC","orderId":101}]}`} {
		r := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues/"+acctID+"/orders/batch-cancel", ts.URL, token, csrf, bad, "application/json")
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("invalid batch cancellation accepted: %d", r.StatusCode)
		}
	}
	// 6. Verify leverage auto-sync cache state records changes accurately.
	if !st.hl.NeedsHyperliquidLeverageSync(acctID, "", "BTC", 20, "cross") {
		t.Fatal("expected initial BTC 20x cross to need sync")
	}
	st.hl.RecordHyperliquidLeverageSynced(acctID, "", "BTC", 20, true)
	if st.hl.NeedsHyperliquidLeverageSync(acctID, "", "BTC", 20, "cross") {
		t.Fatal("expected cached BTC 20x cross not to need re-sync")
	}
	if !st.hl.NeedsHyperliquidLeverageSync(acctID, "", "BTC", 25, "cross") {
		t.Fatal("expected BTC 25x cross to need sync after change")
	}
}

func TestMapHyperliquidOpenOrderPreservesTriggerMetadata(t *testing.T) {
	t.Parallel()
	got := tradeexec.MapHyperliquidOpenOrder(hyperliquid.OpenOrder{
		Symbol:           "xyz:XYZ100",
		Side:             "A",
		LimitPrice:       "27100",
		Size:             "0.5",
		OrigSize:         "1.0",
		OrderID:          99123,
		Timestamp:        1760000005000,
		ClientOrderID:    "cid-tp",
		OrderType:        "Take Profit Market",
		IsTrigger:        true,
		TriggerPrice:     "27000",
		TriggerCondition: "gt",
		IsPositionTPSL:   true,
		Dex:              "xyz",
	}, map[string]trade.OrderPlan{
		"99123": {TimeInForce: "Ioc", ReduceOnly: true},
	})
	if got.OrderID != "99123" || got.Side != "sell" || !got.ReduceOnly || got.TimeInForce != "Ioc" {
		t.Fatalf("unexpected mapped base order: %+v", got)
	}
	if !got.IsTrigger || !got.IsPositionTPSL || got.TriggerPrice != 27000 || got.TriggerCondition != "gt" || got.OrigSize != 1.0 || got.Dex != "xyz" {
		t.Fatalf("trigger metadata lost during mapping: %+v", got)
	}
}
