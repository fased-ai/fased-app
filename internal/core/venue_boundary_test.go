package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestVenueBoundaryReadAndRevalidation(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, _ := startV2HTTPTestServer(t, s)
	check := func(want int) {
		t.Helper()
		r := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/trade/accounts", "", token, "", "", "application/json")
		defer r.Body.Close()
		var body struct {
			Accounts []TradeAccountOption
			Count    int
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != 200 || body.Count != want || len(body.Accounts) != want || body.Accounts[0].ID != "paper" || want == 2 && body.Accounts[1].ID != "venue:hl-main" {
			t.Fatalf("account response status=%d count=%d want=%d", r.StatusCode, body.Count, want)
		}
	}
	eligibilityFeed(t, s, true)
	check(1)
	eligibilityVenue(t, s, true)
	check(2)
	req := trade.OrderRequest{Mode: trade.ModeManual, AccountID: "venue:hl-main", ExecutionMode: trade.ExecutionModeLive, Venue: "hyperliquid", ExpectedNetwork: "testnet"}
	if digest, err := s.tradeAccounts().Review(t.Context(), req); err != nil || digest == "" {
		t.Fatalf("missing review: %v", err)
	}
	req.ExpectedNetwork = "mainnet"
	if err := s.tradeAccounts().Check(t.Context(), req); err == nil {
		t.Error("wrong network accepted")
	}
	req.ExpectedNetwork = "testnet"
	eligibilityFeed(t, s, false)
	check(1)
	if err := s.tradeAccounts().Check(t.Context(), req); err == nil {
		t.Error("stale enabled account accepted")
	}
}

func TestVenueClientsRequireExplicitNetwork(t *testing.T) {
	s := fixtureStore(t)
	for _, net := range []string{"", "unknown", "paper"} {
		t.Run("invalid-"+net, func(t *testing.T) {
			if cli, err := s.hl.HyperliquidInfoClient(net); err == nil || cli != nil {
				t.Error("Hyperliquid read client chose a network")
			}
			if cli, err := s.hl.ResolveHyperliquidExecClient(net); err == nil || cli != nil {
				t.Error("Hyperliquid execution client chose a network")
			}
			if cli, err := s.venueClients.Lighter(net); err == nil || cli != nil {
				t.Error("Lighter execution client chose a network")
			}
			if _, err := s.lt.FetchLighterApiKeys(t.Context(), net, 19); err == nil {
				t.Error("Lighter REST chose a network")
			}
			if ws, _ := s.lt.ResolveLighterUserWSURL(net); ws != "" {
				t.Error("Lighter stream chose a network")
			}
			if _, err := s.lt.FetchLighterAccountsByL1Address(t.Context(), net, "0x1111111111111111111111111111111111111111"); err == nil {
				t.Error("Lighter discovery chose a network")
			}
		})
	}
	for _, net := range []string{"testnet", "mainnet"} {
		read, err := s.hl.HyperliquidInfoClient(net)
		if err != nil || read.Network() != net {
			t.Fatal("read network mismatch", err)
		}
		client, err := s.venueClients.Lighter(net)
		if err != nil || client.Network() != net {
			t.Fatal("execution network mismatch", err)
		}
		again, err := s.venueClients.Lighter(net)
		if err != nil || again != client {
			t.Fatal("nonce client replaced", err)
		}
	}
}

func TestVenueBoundaryAtomicPatch(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	r := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "example", Venue: "hyperliquid", AccountType: "hyperliquid_api", Network: "testnet", Name: "original"}}
	if err := s.accounts.Add(r); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		status int
		want   string
		limit  float64
	}{{" ", 400, "original", 0}, {"new", 200, "new", 25}} {
		code, _ := doPR5G1Req(t, http.MethodPatch, ts.URL+"/api/v1/wallets/venues/example", ts.URL, token, csrf, "", map[string]any{"name": tt.name, "policy": map[string]any{"maxOrderUsd": 25}})
		s.accounts.Invalidate()
		got, err := s.accounts.Lookup(r.ID)
		if err != nil || code != tt.status || got.Name != tt.want || got.Policy.MaxOrderUSD != tt.limit {
			t.Fatalf("PATCH %q status=%d name=%q limit=%v err=%v", tt.name, code, got.Name, got.Policy.MaxOrderUSD, err)
		}
	}
}

func TestVenueBoundaryWrongExecutionProfile(t *testing.T) {
	s := fixtureStore(t)
	wrong, err := hyperliquid.NewMainnetCappedExecutionClient()
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.CloseIdleConnections()
	if err = s.ConfigureTestnetExecution(t.Context(), TestnetExecutionConfig{Profile: venuecrypto.ExecutionProfileTestnet, HyperliquidClient: wrong}); err == nil {
		t.Error("testnet accepted mainnet client")
	}
	if s.stage4HyperliquidClient("mainnet") != nil {
		t.Error("mismatched client installed")
	}
}

func TestVenueBoundaryLighterRejectsVault(t *testing.T) {
	s := fixtureStore(t)
	ts, token, csrf := startV2HTTPTestServer(t, s)
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "lt", Venue: "lighter", Network: "testnet", AccountType: "lighter_api", LighterAccountIndex: 7}}
	if err := s.accounts.Add(rec); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"positions", "balance", "spot-balances", "twap/states", "orders/prepare", "orders/42/modify", "orders/batch", "schedule-cancel"} {
		t.Run(path, func(t *testing.T) {
			method, body := http.MethodGet, ""
			switch path {
			case "orders/prepare", "orders/42/modify", "orders/batch", "schedule-cancel":
				method, body = http.MethodPost, `{"vaultAddress":"foreign"}`
			}
			resp := doV2JSONRequest(t, method, ts.URL+"/api/v1/wallets/venues/lt/"+path+"?vaultAddress=foreign", ts.URL, token, csrf, body, "application/json")
			defer resp.Body.Close()
			var result map[string]any
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil || resp.StatusCode != 400 || !strings.Contains(fmt.Sprint(result), "Lighter does not support a vault address") {
				t.Fatalf("status %d, response %v, err %v", resp.StatusCode, result, err)
			}
		})
	}
}

func TestH4VenueRoutes(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	base := ts.URL + "/api/v1/wallets/"
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "sample", Name: "original", Venue: "lighter", Network: "testnet", AccountType: "lighter_api", LighterAccountIndex: 7}}
	if err := s.accounts.Add(rec); err != nil {
		t.Fatal(err)
	}
	enroll := map[string]string{"name": "Scope", "accountType": "hyperliquid_api", "venue": "hyperliquid", "network": "testnet", "mainAddress": "0x1111111111111111111111111111111111111111"}
	status, raw := doPR5G1Req(t, "POST", base+"venues", ts.URL, token, csrf, "", enroll)
	var created struct{ Account VenueAccountPublic }
	if status != 201 || json.Unmarshal(raw, &created) != nil || created.Account.ID == "" {
		t.Fatalf("enrollment: %d %s", status, raw)
	}
	for _, method := range []string{"GET", "POST"} {
		status, raw := doPR5G1Req(t, method, base+"venues/"+created.Account.ID+"/balance", ts.URL, token, csrf, "", nil)
		var got struct{ Account VenueAccountPublic }
		if status != 200 || json.Unmarshal(raw, &got) != nil || got.Account.ID != created.Account.ID || got.Account.AccountValueUSD != 1250.50 {
			t.Errorf("%s balance: %d %s", method, status, raw)
		}
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "sample/extra/balance", 404}, {"POST", "sample/extra/test", 404}, {"GET", "sample/unknown", 404}, {"GET", "/balance", 404},
		{"GET", "missing/balance", 400}, {"POST", "missing/balance", 400}, {"GET", "sample/test", 405}, {"PATCH", "sample/balance", 405},
		{"GET", "sample/balance?vaultAddress=foreign", 400}, {"POST", "sample/balance?vaultAddress=foreign", 400},
		{"DELETE", "missing", 404}, {"PATCH", "missing", 404},
	} {
		code, _ := doPR5G1Req(t, tc.method, base+"venues/"+tc.path, ts.URL, token, csrf, "", map[string]string{"label": "changed"})
		if code != tc.status {
			t.Errorf("%s %s: got %d want %d", tc.method, tc.path, code, tc.status)
		}
	}
	code, data := doPR5G1Req(t, "POST", base+"venues/missing/test", ts.URL, token, csrf, "", nil)
	var failed map[string]json.RawMessage
	if code != 200 || json.Unmarshal(data, &failed) != nil || failed["account"] == nil || failed["probe"] == nil || failed["error"] == nil {
		t.Errorf("missing probe: %d %s", code, data)
	}
	for _, patch := range []map[string]string{{"label": "display"}, {"name": "display", "label": "ignored"}} {
		code, _ := doPR5G1Req(t, "PATCH", base+"venues/sample", ts.URL, token, csrf, "", patch)
		s.accounts.Invalidate()
		got, err := s.accounts.Lookup("sample")
		if code != 200 || err != nil || got.Name != "display" {
			t.Fatalf("rename %d %q %v", code, got.Name, err)
		}
	}
	for _, op := range []string{"quote", "prepare"} {
		path := base + "bridge/hyperliquid/" + op
		for _, tc := range []struct {
			method, body string
			want         int
		}{{"GET", "", 405}, {"POST", "{}", 400}, {"POST", `{"unknown":1}`, 400}, {"POST", "{}" + strings.Repeat(" ", 16*1024), 400}} {
			r := doV2JSONRequest(t, tc.method, path, ts.URL, token, csrf, tc.body, "application/json")
			r.Body.Close()
			if r.StatusCode != tc.want {
				t.Errorf("%s %s: %d", tc.method, op, r.StatusCode)
			}
		}
		code, _ := doPR5G1Req(t, "POST", path, ts.URL, token, csrf, "", nil)
		if op == "quote" && code != 400 || op == "prepare" && code != 415 {
			t.Errorf("%s content type: %d", op, code)
		}
	}
}
