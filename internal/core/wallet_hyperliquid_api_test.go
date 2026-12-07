package core

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestHyperliquidMultiAccountsAndFillsFundingPortfolio(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, st)
	ctx := t.Context()

	// 1. Create two separate Hyperliquid API wallets (unlimited accounts allowed).
	for _, tc := range []struct {
		name string
		addr string
	}{
		{"HL Alpha", "0x1111111111111111111111111111111111111111"},
		{"HL Trend", "0x2222222222222222222222222222222222222222"},
	} {
		body, _ := json.Marshal(CreateVenueAccountRequest{
			Name:        tc.name,
			AccountType: "hyperliquid_api",
			Venue:       "hyperliquid",
			Network:     "mainnet",
			MainAddress: tc.addr,
			Policy: VenueAccountPolicy{
				ApprovalMode:      "semi_auto",
				MaxOrderUSD:       1000,
				MaxDailyVolumeUSD: 10000,
				MaxDailyLossUSD:   1000,
				MaxLeverage:       10,
				AllowTasks:        true,
			},
		})
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/venues", ts.URL, token, csrf, string(body), "application/json")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			t.Fatalf("create HL account %q failed: %d", tc.name, resp.StatusCode)
		}
	}

	accts, err := st.ListVenueAccounts(ctx)
	if err != nil || len(accts) != 2 {
		t.Fatalf("expected 2 HL accounts, got %d (err=%v)", len(accts), err)
	}
	id := accts[0].ID

	// 2. Verify /fills, /funding, and /portfolio endpoints return fixture analytics.
	fillsResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+id+"/fills", ts.URL, token, csrf, "", "")
	defer fillsResp.Body.Close()
	if fillsResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /fills failed: %d", fillsResp.StatusCode)
	}
	var fillsOut struct {
		Count int `json:"count"`
	}
	_ = json.NewDecoder(fillsResp.Body).Decode(&fillsOut)
	if fillsOut.Count < 1 {
		t.Fatalf("expected >= 1 fills, got %+v", fillsOut)
	}

	fundResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+id+"/funding", ts.URL, token, csrf, "", "")
	defer fundResp.Body.Close()
	if fundResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /funding failed: %d", fundResp.StatusCode)
	}

	pfResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/venues/"+id+"/portfolio", ts.URL, token, csrf, "", "")
	defer pfResp.Body.Close()
	if pfResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /portfolio failed: %d", pfResp.StatusCode)
	}
	var pfOut struct {
		Count int `json:"count"`
	}
	_ = json.NewDecoder(pfResp.Body).Decode(&pfOut)
	if pfOut.Count < 1 {
		t.Fatalf("expected >= 1 portfolio periods, got %+v", pfOut)
	}

	// 3. Verify recordSolanaRPCUsage stores hostname-only ByHost attribution without query/API key leaks.
	st.recordSolanaRPCUsage("https://devnet.helius-rpc.com/?api-key=super-secret-123", "getBalance", 5)
	st.recordSolanaRPCUsage("https://api.mainnet-beta.solana.com", "getAssetsByOwner", 10)
	quotas, qErr := st.ListServiceQuotas(ctx)
	if qErr != nil {
		t.Fatalf("ListServiceQuotas: %v", qErr)
	}
	for _, q := range quotas {
		if q.ServiceID == "helius" {
			if q.ByHost["devnet.helius-rpc.com"] != 5 || q.ByHost["api.mainnet-beta.solana.com"] != 10 {
				t.Fatalf("unexpected ByHost attribution: %+v", q.ByHost)
			}
			for hostKey := range q.ByHost {
				if hostKey == "super-secret-123" || hostKey != sanitizeRPCHostLabel(hostKey) {
					t.Fatalf("secret or unsanitized host in ByHost: %q", hostKey)
				}
			}
		}
	}

	// 4. Verify multi-project Helius RPC credentials, creditsRemaining/pctRemaining/lowAlert computation & delete.
	if err := st.UpsertHeliusProject("proj-main", "Mainnet Node", "proj-1111-aaaa", "helius-key-11111111", 20); err != nil {
		t.Fatalf("UpsertHeliusProject 1: %v", err)
	}
	if err := st.UpsertHeliusProject("proj-low", "Low Reserve Node", "proj-2222-bbbb", "helius-key-22222222", 20); err != nil {
		t.Fatalf("UpsertHeliusProject 2: %v", err)
	}
	rep := st.FetchHeliusAdminUsage(ctx)
	if !rep.Configured || len(rep.Projects) != 2 {
		t.Fatalf("expected 2 Helius projects configured, got %+v", rep)
	}
	if !rep.LowAlert || rep.CreditsLimit != 2_000_000 || rep.CreditsRemaining != 1_067_600 {
		t.Fatalf("unexpected aggregate Helius report: %+v", rep)
	}
	if err := st.DeleteHeliusProject("proj-low"); err != nil {
		t.Fatalf("DeleteHeliusProject: %v", err)
	}
	repAfter := st.FetchHeliusAdminUsage(ctx)
	if len(repAfter.Projects) != 1 || repAfter.LowAlert {
		t.Fatalf("expected 1 healthy Helius project after delete, got %+v", repAfter)
	}
}
