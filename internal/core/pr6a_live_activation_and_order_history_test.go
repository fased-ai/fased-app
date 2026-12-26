package core

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// TestPR6APerWalletMainnetLiveActivationAndOrderHistory verifies:
//  1. PUT /api/v1/wallets/venues/{id}/live-trading enforces owner step-up when enabling a Mainnet API wallet,
//     unlocks signer Mainnet capability, activates ONLY that wallet, and pins sibling Mainnet wallets to false.
//  2. General policy updates (PATCH /venues/{id}) cannot silently override per-wallet liveTradingEnabled=false.
//  3. Disabling live trading on a single wallet pauses execution on that wallet immediately while leaving
//     other enabled Mainnet wallets untouched, and respects --forbid-live-custody.
//  4. GET /api/v1/wallets/venues/{id}/order-history returns historical filled/cancelled orders.
func TestPR6APerWalletMainnetLiveActivationAndOrderHistory(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = false
	ownerPass := "PR6A-Owner-Pass!2026"
	ts, token, csrf := startV2HTTPTestServer(t, s)
	if code, data := doPR5G1Req(t, http.MethodPost, ts.URL+"/api/v1/auth/password", ts.URL, token, csrf, "", map[string]any{"password": ownerPass}); code != 200 {
		t.Fatalf("POST /api/v1/auth/password: %d %s", code, data)
	}

	// Create two Mainnet Hyperliquid API wallets (Alpha + Beta).
	createAcct := func(name, mainAddr string, explicitDisabled bool) VenueAccountPublic {
		pol := VenueAccountPolicy{
			ApprovalMode:      "bounded_auto",
			MaxOrderUSD:       200,
			MaxDailyVolumeUSD: 1000,
			MaxDailyLossUSD:   500,
			MaxLeverage:       5,
			MarginMode:        "isolated",
		}
		if explicitDisabled {
			pol.LiveTradingEnabled = new(false)
		}
		acct, err := tradeexec.EnrollAccount(context.Background(), &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{
			Name:             name,
			AccountType:      "hyperliquid_api",
			Venue:            "hyperliquid",
			Network:          "mainnet",
			MainAddress:      mainAddr,
			GenerateAgentKey: true,
			Policy:           pol,
		})
		if err != nil {
			t.Fatalf("CreateVenueAccount(%s): %v", name, err)
		}
		return acct
	}

	acctA := createAcct("HL Mainnet Alpha", "0x1111111111111111111111111111111111111111", true)
	acctB := createAcct("HL Mainnet Beta", "0x2222222222222222222222222222222222222222", false)

	// 1. Enabling without step-up MUST be rejected (403).
	code, data := doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/venues/"+acctA.ID+"/live-trading", ts.URL, token, csrf, "", map[string]any{"enabled": true})
	if code != 403 {
		t.Fatalf("expected 403 without step-up on live-trading enable, got %d %s", code, data)
	}

	// 2. Enabling Wallet A with step-up unlocks signer Mainnet + activates Wallet A + pins sibling Wallet B to false.
	tok := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "custody-mainnet-toggle", "*", "")
	code, data = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/venues/"+acctA.ID+"/live-trading", ts.URL, token, csrf, tok, map[string]any{"enabled": true})
	if code != 200 {
		t.Fatalf("PUT live-trading enable failed: %d %s", code, data)
	}
	var resp struct {
		Account            VenueAccountPublic `json:"account"`
		MainnetLiveEnabled bool               `json:"mainnetLiveEnabled"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.MainnetLiveEnabled || resp.Account.Policy.LiveTradingEnabled == nil || !*resp.Account.Policy.LiveTradingEnabled {
		t.Fatalf("expected Wallet A live enabled, got %+v", resp)
	}

	// Verify sibling Wallet B was pinned to false so enabling A did NOT silently unlock B.
	recB, err := s.accounts.Lookup(acctB.ID)
	if err != nil {
		t.Fatalf("load acctB: %v", err)
	}
	if recB.Policy.LiveTradingEnabled == nil || *recB.Policy.LiveTradingEnabled {
		t.Fatalf("expected sibling Wallet B pinned to liveTradingEnabled=false, got %+v", recB.Policy.LiveTradingEnabled)
	}
	if err := recB.CheckLiveEnabled(); err == nil {
		t.Fatalf("expected Wallet B mainnet guard to reject disabled wallet")
	}
	if err := recB.ValidateOrder(trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Quantity: 0.001, Leverage: 2}, 50); err == nil || !strings.Contains(strings.ToLower(err.Error()), "live trading is disabled") {
		t.Fatalf("expected order policy to block Wallet B when liveTradingEnabled=false, got %v", err)
	}

	// 3. Updating general limits on Wallet B MUST preserve liveTradingEnabled=false.
	policyTarget, lookupErr := s.accounts.Lookup(acctB.ID)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	updatedB, err := s.UpdateVenueAccountPolicy(context.Background(), policyTarget, VenueAccountPolicy{
		ApprovalMode:       "bounded_auto",
		MaxOrderUSD:        300,
		MaxDailyVolumeUSD:  1500,
		MaxDailyLossUSD:    500,
		MaxLeverage:        5,
		MarginMode:         "isolated",
		LiveTradingEnabled: new(true), // caller attempt via general policy update must be ignored
	}, nil, nil)
	if err != nil {
		t.Fatalf("UpdateVenueAccountPolicy: %v", err)
	}
	if updatedB.Policy.LiveTradingEnabled == nil || *updatedB.Policy.LiveTradingEnabled {
		t.Fatalf("expected general policy update to preserve liveTradingEnabled=false, got %+v", updatedB.Policy.LiveTradingEnabled)
	}

	// 4. Instant pause (enabled=false) on Wallet A requires no step-up and disables Wallet A.
	code, data = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/venues/"+acctA.ID+"/live-trading", ts.URL, token, csrf, "", map[string]any{"enabled": false})
	if code != 200 {
		t.Fatalf("PUT live-trading pause failed: %d %s", code, data)
	}
	recA, _ := s.accounts.Lookup(acctA.ID)
	if err := recA.CheckLiveEnabled(); err == nil {
		t.Fatalf("expected Wallet A guard to reject after pause")
	}

	// 5. Hard CLI lockdown (--forbid-live-custody) MUST reject enabling Wallet A even with valid step-up.
	s.ConfigureForbidLiveCustody(true)
	tokForbid := mintPR5G1StepUp(t, ts.URL, token, csrf, ownerPass, "custody-mainnet-toggle", "*", "")
	code, data = doPR5G1Req(t, http.MethodPut, ts.URL+"/api/v1/wallets/venues/"+acctA.ID+"/live-trading", ts.URL, token, csrf, tokForbid, map[string]any{"enabled": true})
	if code != 403 {
		t.Fatalf("expected 403 under --forbid-live-custody, got %d %s", code, data)
	}

	// 6. GET /api/v1/wallets/venues/{id}/order-history returns fixture historical orders cleanly.
	s.providerFixture = true
	code, data = doPR5G1Req(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+acctA.ID+"/order-history", ts.URL, token, csrf, "", nil)
	if code != 200 {
		t.Fatalf("GET /order-history failed: %d %s", code, data)
	}
	var histResp struct {
		Orders []map[string]any `json:"orders"`
		Count  int              `json:"count"`
	}
	if err := json.Unmarshal(data, &histResp); err != nil {
		t.Fatalf("decode order-history: %v", err)
	}
	if histResp.Count < 2 || len(histResp.Orders) < 2 {
		t.Fatalf("expected >= 2 fixture historical orders, got %d (%s)", histResp.Count, data)
	}
}

func TestVenueNetworkRequired(t *testing.T) {
	s := fixtureStore(t)
	for _, venue := range []string{"hyperliquid", "lighter"} {
		for _, net := range []string{"", "testent", "development"} {
			_, err := tradeexec.EnrollAccount(t.Context(), &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{Name: "No implicit environment", Venue: venue, Network: net, AccountType: venue + "_api"})
			if err == nil || !strings.Contains(err.Error(), "network") {
				t.Errorf("%s %q must fail on network before key handling, got %v", venue, net, err)
			}
		}
	}
}

func TestVenueAutomationRolesAndCaps(t *testing.T) {
	rec := venueAccountRecord{}
	rec.Network = "testnet"
	rec.Policy = VenueAccountPolicy{ApprovalMode: "bounded_auto", MaxOrderUSD: 50, MaxDailyVolumeUSD: 100, AllowTasks: true}
	bot := trade.OrderRequest{Mode: trade.ModeBot, BotID: "task"}
	agent := trade.OrderRequest{Mode: trade.ModeAIAgent, AgentID: "agent"}
	if rec.ValidateOrder(trade.OrderRequest{Mode: trade.ModeBot}, 50) == nil {
		t.Fatal("anonymous bot accepted")
	}
	if err := rec.ValidateOrder(bot, 50); err != nil {
		t.Fatal(err)
	}
	if rec.ValidateOrder(agent, 50) == nil || rec.ValidateOrder(bot, 0) == nil || rec.ValidateOrder(bot, 51) == nil {
		t.Fatal("crossed role or order limits")
	}
	rec.Policy.AllowTasks = false
	rec.Policy.AllowAgents = true
	if rec.ValidateOrder(agent, 50) != nil || rec.ValidateOrder(bot, 50) == nil {
		t.Fatal("wrong agent authority")
	}
	rec.Policy.MaxDailyVolumeUSD = 0
	if _, err := tradeaccounts.NormalizePolicy(rec.Policy, false); err == nil {
		t.Fatal("zero daily limit became a grant")
	}
	if rec.ValidateOrder(agent, 1) == nil {
		t.Fatal("zero daily limit accepted")
	}
	rec.Policy.MaxDailyVolumeUSD = 100
	rec.Policy.ApprovalMode = "manual_review"
	if rec.ValidateOrder(agent, 1) == nil {
		t.Fatal("manual-only account executed unattended")
	}
}
