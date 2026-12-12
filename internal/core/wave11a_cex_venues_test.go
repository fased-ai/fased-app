package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestWave11AVenueAccountOKXPassphraseBrokerAndPolicyRouting(t *testing.T) {
	t.Setenv("FASED_OKX_BROKER_TAG", "fasedokx01")
	ctx := context.Background()
	s := fixtureStore(t)
	s.providerFixture = true

	// 1. OKX account creation requires passphrase.
	_, err := s.CreateVenueAccount(ctx, CreateVenueAccountRequest{
		Name:        "OKX Missing Pass",
		AccountType: "cex_api",
		Venue:       "okx",
		Network:     "mainnet",
		APIKey:      "okx-key-123456",
		APISecret:   "okx-secret-123456",
		Policy: VenueAccountPolicy{
			ApprovalMode:      "semi_auto",
			MaxOrderUSD:       500,
			MaxDailyVolumeUSD: 2500,
			MaxDailyLossUSD:   250,
			AllowTasks:        true,
		},
	})
	if err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("expected OKX missing passphrase error, got %v", err)
	}

	// 2. OKX with passphrase succeeds, seals secrets, and advertises broker partner rebate metadata.
	okxAcct, err := s.CreateVenueAccount(ctx, CreateVenueAccountRequest{
		Name:        "OKX Spot",
		AccountType: "cex_api",
		Venue:       "okx",
		Network:     "testnet",
		APIKey:      "okx-key-987654",
		APISecret:   "okx-secret-987654",
		Passphrase:  "okx-pass-super-secret",
		Policy: VenueAccountPolicy{
			ApprovalMode:      "semi_auto",
			MaxOrderUSD:       200,
			MaxDailyVolumeUSD: 1000,
			MaxDailyLossUSD:   100,
			MaxLeverage:       3,
			SpotOnly:          true,
			AllowedPairs:      []string{"BTC-USD", "ETH-USD"},
			AllowTasks:        true,
		},
	})
	if err != nil {
		t.Fatalf("CreateVenueAccount(okx): %v", err)
	}
	if !okxAcct.HasCredentials || !okxAcct.BrokerTagEnabled || okxAcct.BrokerRebateNote == "" {
		t.Fatalf("expected OKX credentials & broker rebate metadata, got %+v", okxAcct)
	}
	rawJSON, _ := json.Marshal(okxAcct)
	if strings.Contains(string(rawJSON), "okx-pass-super-secret") || strings.Contains(string(rawJSON), "okx-secret-987654") {
		t.Fatalf("raw CEX secret or passphrase leaked in public account projection: %s", string(rawJSON))
	}

	// 3. TestConnection, FetchBalance, Positions, OpenOrders, and Cancel all work cleanly in fixture mode.
	testedAcct, probe, err := s.TestVenueAccountConnection(ctx, okxAcct.ID)
	if err != nil || !probe.OK || !testedAcct.LastConnectionOK || testedAcct.LastTestedAt == 0 {
		t.Fatalf("TestVenueAccountConnection: probe=%+v acct=%+v err=%v", probe, testedAcct, err)
	}
	balAcct, err := s.FetchVenueAccountBalance(ctx, okxAcct.ID)
	if err != nil || balAcct.AccountValueUSD <= 0 || balAcct.BalanceFetchedAt == 0 {
		t.Fatalf("FetchVenueAccountBalance(cex): acct=%+v err=%v", balAcct, err)
	}
	positions, err := s.FetchVenueAccountPositions(ctx, okxAcct.ID)
	if err != nil || len(positions) == 0 {
		t.Fatalf("FetchVenueAccountPositions: len=%d err=%v", len(positions), err)
	}
	orders, err := s.FetchVenueAccountOpenOrders(ctx, okxAcct.ID)
	if err != nil || len(orders) == 0 {
		t.Fatalf("FetchVenueAccountOpenOrders: len=%d err=%v", len(orders), err)
	}
	if err := s.CancelVenueAccountOrder(ctx, okxAcct.ID, "BTC-USD", orders[0].OrderID); err != nil {
		t.Fatalf("CancelVenueAccountOrder: %v", err)
	}

	// 4. Configure testnet execution profile and verify VenueAccountPolicy enforcement on executeLiveTradeRoute.
	if err := s.ConfigureTestnetExecution(ctx, TestnetExecutionConfig{
		Profile:      venuecrypto.ExecutionProfileTestnet,
		AgentVaultID: "0123456789abcdef0123456789abcdef",
	}); err != nil {
		t.Fatalf("ConfigureTestnetExecution: %v", err)
	}
	defer s.clearStage4Runtime()

	// Exceeds MaxOrderUSD ($200) -> denied.
	if _, err := s.executeLiveTradeRoute(ctx, trade.OrderRequest{
		Venue: "okx", Symbol: "BTC-USD", Side: "buy", Quantity: 1, Strategy: trade.StrategyLimit, EntryPrice: 250, Mode: trade.ModeManual, AccountID: "venue:" + okxAcct.ID,
	}, 250); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected MaxOrderUSD violation, got %v", err)
	}

	// Symbol not in AllowedPairs -> denied.
	if _, err := s.executeLiveTradeRoute(ctx, trade.OrderRequest{
		Venue: "okx", Symbol: "DOGE-USD", Side: "buy", Quantity: 100, Strategy: trade.StrategyLimit, EntryPrice: 0.2, Mode: trade.ModeManual, AccountID: "venue:" + okxAcct.ID,
	}, 0.2); err == nil || !strings.Contains(err.Error(), "allowed pairs") {
		t.Fatalf("expected AllowedPairs violation, got %v", err)
	}

	// SpotOnly denies leverage > 1x.
	if _, err := s.executeLiveTradeRoute(ctx, trade.OrderRequest{
		Venue: "okx", Symbol: "BTC-USD", Side: "buy", Quantity: 0.001, Leverage: 2, Strategy: trade.StrategyLimit, EntryPrice: 60000, Mode: trade.ModeManual, AccountID: "venue:" + okxAcct.ID,
	}, 60000); err == nil || !strings.Contains(err.Error(), "spot-only") {
		t.Fatalf("expected spot-only leverage violation, got %v", err)
	}

	// Valid order within policy succeeds and returns a CEX receipt.
	rec, err := s.executeLiveTradeRoute(ctx, trade.OrderRequest{
		Venue: "okx", Symbol: "BTC-USD", Side: "buy", Quantity: 0.002, Leverage: 1, Strategy: trade.StrategyLimit, EntryPrice: 50000, Mode: trade.ModeManual, AccountID: "venue:" + okxAcct.ID,
	}, 50000)
	if err != nil || !strings.HasPrefix(rec.VenueOrderID, "cex-") {
		t.Fatalf("expected valid venue:okx order to succeed, got rec=%+v err=%v", rec, err)
	}

	// Frozen account denies all orders.
	frozenPolicy := okxAcct.Policy
	frozenPolicy.Frozen = true
	if _, err := s.UpdateVenueAccountPolicy(ctx, okxAcct.ID, frozenPolicy, nil); err != nil {
		t.Fatalf("UpdateVenueAccountPolicy(freeze): %v", err)
	}
	if _, err := s.executeLiveTradeRoute(ctx, trade.OrderRequest{
		Venue: "okx", Symbol: "BTC-USD", Side: "buy", Quantity: 0.001, Leverage: 1, Strategy: trade.StrategyLimit, EntryPrice: 50000, Mode: trade.ModeManual, AccountID: "venue:" + okxAcct.ID,
	}, 50000); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("expected frozen venue account rejection, got %v", err)
	}
}

func TestWave11AVenueAccountHTTPRoutes(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	token := claimFixture(t, s)
	h, err := NewHTTPHandler(s, "http://127.0.0.1:7331", "", fstest.MapFS{"index.html": {Data: []byte("fixture")}})
	if err != nil {
		t.Fatalf("NewHTTPHandler: %v", err)
	}

	acct, err := s.CreateVenueAccount(context.Background(), CreateVenueAccountRequest{
		Name:        "Binance Test",
		AccountType: "cex_api",
		Venue:       "binance",
		Network:     "testnet",
		APIKey:      "bin-key-123456",
		APISecret:   "bin-secret-123456",
		Policy: VenueAccountPolicy{
			ApprovalMode:      "semi_auto",
			MaxOrderUSD:       500,
			MaxDailyVolumeUSD: 2500,
			MaxDailyLossUSD:   250,
			AllowTasks:        true,
		},
	})
	if err != nil {
		t.Fatalf("CreateVenueAccount: %v", err)
	}

	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:7331"+path, strings.NewReader(body))
		r.Header.Set("Origin", "http://127.0.0.1:7331")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-CSRF-Token", csrfToken(token))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	if w := call(http.MethodPost, "/api/v1/wallets/venues/"+acct.ID+"/test", `{}`); w.Code != http.StatusOK {
		t.Fatalf("POST /test: %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodGet, "/api/v1/wallets/venues/"+acct.ID+"/balance", ""); w.Code != http.StatusOK {
		t.Fatalf("GET /balance: %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodGet, "/api/v1/wallets/venues/"+acct.ID+"/positions", ""); w.Code != http.StatusOK {
		t.Fatalf("GET /positions: %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodGet, "/api/v1/wallets/venues/"+acct.ID+"/orders", ""); w.Code != http.StatusOK {
		t.Fatalf("GET /orders: %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodPost, "/api/v1/wallets/venues/"+acct.ID+"/orders/ord-fixture-1/cancel", `{"symbol":"BTC-USD"}`); w.Code != http.StatusOK {
		t.Fatalf("POST /orders/cancel: %d %s", w.Code, w.Body.String())
	}

	// PR 6D.5: Label-only PATCH renames API wallet without requiring policy or custody step-up.
	if w := call(http.MethodPatch, "/api/v1/wallets/venues/"+acct.ID, `{"name":"Main Perps Desk"}`); w.Code != http.StatusOK {
		t.Fatalf("PATCH rename: %d %s", w.Code, w.Body.String())
	} else if !strings.Contains(w.Body.String(), `"Main Perps Desk"`) {
		t.Fatalf("expected renamed account in response, got %s", w.Body.String())
	}
	if w := call(http.MethodPatch, "/api/v1/wallets/venues/"+acct.ID, `{"name":"   "}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty rename, got %d %s", w.Code, w.Body.String())
	}
	if w := call(http.MethodPatch, "/api/v1/wallets/venues/nonexistent-id", `{"name":"Ghost"}`); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown wallet rename, got %d %s", w.Code, w.Body.String())
	}
}
