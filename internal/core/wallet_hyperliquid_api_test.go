package core

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"github.com/fased-ai/fased-app/internal/providers"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/dataplugins"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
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
		body, _ := json.Marshal(tradeexec.CreateVenueAccountRequest{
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

	accts, err := st.accounts.List()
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

	// 3. Verify recordSolanaRPCUsage & recordEVMRPCUsage store hostname-only ByHost attribution without query/API key leaks.
	st.recordSolanaRPCUsage("https://devnet.helius-rpc.com/?api-key=super-secret-123", "getBalance", 5)
	st.recordSolanaRPCUsage("https://api.mainnet-beta.solana.com", "getAssetsByOwner", 10)
	st.recordEVMRPCUsage("https://arb-mainnet.g.alchemy.com/v2/super-secret-evm-key", "balance", 3)
	st.recordEVMRPCUsage("https://ethereum-rpc.publicnode.com", "watch", 2)
	quotas, qErr := st.Quotas.ListServiceQuotas(ctx)
	if qErr != nil {
		t.Fatalf("ListServiceQuotas: %v", qErr)
	}
	sawEvmHost := false
	for _, q := range quotas {
		if q.ServiceID == "helius" {
			if q.ByHost["devnet.helius-rpc.com"] != 5 || q.ByHost["api.mainnet-beta.solana.com"] != 10 {
				t.Fatalf("unexpected ByHost attribution: %+v", q.ByHost)
			}
			for hostKey := range q.ByHost {
				if hostKey == "super-secret-123" || hostKey != providers.RPCHostLabel(hostKey) {
					t.Fatalf("secret or unsanitized host in ByHost: %q", hostKey)
				}
			}
		}
		if q.ServiceID == "evm_rpc" {
			sawEvmHost = true
			if q.ByHost["arb-mainnet.g.alchemy.com"] != 3 || q.ByHost["ethereum-rpc.publicnode.com"] != 2 {
				t.Fatalf("unexpected evm_rpc ByHost attribution: %+v", q.ByHost)
			}
			for hostKey := range q.ByHost {
				if hostKey == "super-secret-evm-key" || hostKey != providers.RPCHostLabel(hostKey) {
					t.Fatalf("secret or unsanitized host in evm_rpc ByHost: %q", hostKey)
				}
			}
		}
	}
	if !sawEvmHost {
		t.Fatalf("expected evm_rpc quota rule with ByHost attribution")
	}

	// 4. Verify multi-project Helius RPC credentials, creditsRemaining/pctRemaining/lowAlert computation & delete.
	if err := st.feeds.ChangeHeliusProject(dataplugins.HeliusProjectChange{ID: "proj-main", Label: "Mainnet Node", ProjectID: "proj-1111-aaaa", APIKey: "helius-key-11111111", LowCreditPct: 20}); err != nil {
		t.Fatalf("ChangeHeliusProject 1: %v", err)
	}
	if err := st.feeds.ChangeHeliusProject(dataplugins.HeliusProjectChange{ID: "proj-low", Label: "Low Reserve Node", ProjectID: "proj-2222-bbbb", APIKey: "helius-key-22222222", LowCreditPct: 20}); err != nil {
		t.Fatalf("ChangeHeliusProject 2: %v", err)
	}
	rep := st.feeds.FetchHeliusAdminUsage(ctx)
	if !rep.Configured || len(rep.Projects) != 2 {
		t.Fatalf("expected 2 Helius projects configured, got %+v", rep)
	}
	if !rep.LowAlert || rep.CreditsLimit != 2_000_000 || rep.CreditsRemaining != 1_067_600 {
		t.Fatalf("unexpected aggregate Helius report: %+v", rep)
	}
	if err := st.feeds.ChangeHeliusProject(dataplugins.HeliusProjectChange{Action: "delete", ID: "proj-low"}); err != nil {
		t.Fatalf("ChangeHeliusProject delete: %v", err)
	}
	repAfter := st.feeds.FetchHeliusAdminUsage(ctx)
	if len(repAfter.Projects) != 1 || repAfter.LowAlert {
		t.Fatalf("expected 1 healthy Helius project after delete, got %+v", repAfter)
	}
}

func TestP3HyperliquidPolicySyncToSignerDaemon(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, st)
	ctx := t.Context()

	created, err := tradeexec.EnrollAccount(ctx, &st.hl, &st.lt, tradeexec.CreateVenueAccountRequest{
		Name:            "HL Sync Guard",
		AccountType:     "hyperliquid_api",
		Venue:           "hyperliquid",
		Network:         "mainnet",
		MainAddress:     "0x3333333333333333333333333333333333333333",
		AgentPrivateKey: "0x2222222222222222222222222222222222222222222222222222222222222222",
		Policy: VenueAccountPolicy{
			ApprovalMode:      "manual_review",
			MaxOrderUSD:       250,
			MaxDailyVolumeUSD: 1000,
			MaxLeverage:       5,
		},
	})
	if err != nil || !created.CustodyV2Managed {
		t.Fatalf("CreateVenueAccount: %+v err=%v", created, err)
	}

	// PATCH /api/v1/wallets/venues/{id} syncs bounded_auto limits to fased-signer's hyperliquid_keys table.
	patchBody := `{"policy":{"approvalMode":"bounded_auto","maxOrderUsd":400,"maxDailyVolumeUsd":2000,"maxDailyLossUsd":500,"maxLeverage":12,"marginMode":"isolated","allowedPairs":["BTC","SOL"],"allowTasks":true,"allowAgents":false,"frozen":false}}`
	resp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/venues/"+created.ID, ts.URL, token, csrf, patchBody, "application/json")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH /venues/{id} status=%d", resp.StatusCode)
	}
	cs, err := st.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	keys, err := cs.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(keys) != 1 {
		t.Fatalf("ListHyperliquidAgentKeys: %+v err=%v", keys, err)
	}
	if keys[0].MaxLeverage != 12 || keys[0].MaxNotionalMicroUSD != 400_000_000 || keys[0].MaxDailyNotionalMicroUSD != 2_000_000_000 || keys[0].AutoApproveMaxMicroUSD != 400_000_000 {
		t.Fatalf("expected signer hyperliquid_keys synced with PATCH policy, got %+v", keys[0])
	}

	// Freezing zeroes AutoApproveMaxMicroUSD in signer.
	freezeBody := `{"policy":{"approvalMode":"bounded_auto","maxOrderUsd":400,"maxDailyVolumeUsd":2000,"maxDailyLossUsd":500,"maxLeverage":12,"marginMode":"isolated","allowedPairs":["BTC"],"allowTasks":true,"allowAgents":false,"frozen":true}}`
	fResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/venues/"+created.ID, ts.URL, token, csrf, freezeBody, "application/json")
	fResp.Body.Close()
	if fResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH freeze status=%d", fResp.StatusCode)
	}
	keys2, err := cs.ListHyperliquidAgentKeys(ctx)
	if err != nil || len(keys2) != 1 || keys2[0].AutoApproveMaxMicroUSD != 0 {
		t.Fatalf("expected frozen account to zero signer AutoApproveMaxMicroUSD, got %+v err=%v", keys2, err)
	}

	// Fail-closed: if signer key is deleted behind the scenes, UpdateVenueAccountPolicy refuses to diverge venue-accounts.json.
	if _, err := cs.DeleteHyperliquidAgentKey(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	policyTarget, lookupErr := st.accounts.Lookup(created.ID)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if _, err := st.UpdateVenueAccountPolicy(ctx, policyTarget, VenueAccountPolicy{
		ApprovalMode: "bounded_auto", MaxOrderUSD: 900, MaxDailyVolumeUSD: 5000, MaxLeverage: 15,
	}, nil, nil); err == nil {
		t.Fatal("expected fail-closed error when signer Hyperliquid key is missing")
	}
	accts, _ := st.accounts.List()
	if accts[0].Policy.MaxOrderUSD == 900 {
		t.Fatal("venue-accounts.json mutated despite failed signer sync!")
	}
}

func TestP4HyperliquidBridgeRejectsLiFiAndBindsAmountProvider(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := fixtureStore(t)
	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	devTrader, err := svc.CreateNativeWallet(ctx, "P4 Bridge Trader", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	pol := devTrader.Policy
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram}
	pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked"}
	pol.AllowAnySwapToken = true
	pol.AllowBridgeDeposits = true
	pol.MaxDailyUSD = 10_000
	pol.SOLCap.MaxPerTxRaw = 5_000_000_000
	pol.SOLCap.MaxDailyRaw = 10_000_000_000
	if _, err := svc.UpdatePolicy(ctx, devTrader.ID, pol, true, devTrader.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	st.providerFixture = false
	destEVM := "0x2222222222222222222222222222222222222222"
	qPub, _, _ := ed25519.GenerateKey(rand.Reader)
	quotedAddr := custody.Base58Encode(qPub)

	// 1. NaN, Inf, and LI.FI must all be rejected.
	for _, tc := range []struct {
		amt      string
		provider string
	}{
		{"NaN", "relay"},
		{"+Inf", "relay"},
		{"25", "lifi"},
	} {
		if _, qErr := st.funds.QuoteHyperliquidBridge(ctx, walletsvc.HyperliquidBridgeQuoteRequest{Network: "mainnet",
			SourceWalletID:     devTrader.ID,
			SourceAsset:        "USDC",
			AmountHuman:        tc.amt,
			Destination:        "hypercore",
			DestinationAddress: destEVM,
			Provider:           tc.provider,
		}); qErr == nil {
			t.Fatalf("expected QuoteHyperliquidBridge failure for amt=%q provider=%q", tc.amt, tc.provider)
		}
	}

	// 2. Relay quote binds (amount, provider, destination) and is single-use.
	var relayAmounts []string
	st.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() != "api.relay.link" {
			return marketJSONResponse(http.StatusOK, "{}"), nil
		}
		var input struct{ Amount string }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		relayAmounts = append(relayAmounts, input.Amount)
		body := `{"steps":[{"items":[{"data":{"depositAddress":"` + quotedAddr + `"}}]}],"details":{"currencyOut":{"amountFormatted":"24.92"},"timeEstimate":18},"fees":{"relayer":{"amountUsd":"0.05"},"gas":{"amountUsd":"0.03"}}}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	probe := walletsvc.HyperliquidBridgeQuoteRequest{Network: "mainnet", SourceWalletID: "missing", SourceAsset: "USDC", AmountHuman: "8.000001", DestinationAddress: destEVM}
	if _, err = st.funds.QuoteHyperliquidBridge(ctx, probe); err == nil || len(relayAmounts) != 0 {
		t.Error("missing wallet fell back to a different quote source")
	}
	probe.SourceWalletID = ""
	if estimate, err := st.funds.QuoteHyperliquidBridge(ctx, probe); err != nil || !estimate.Estimated || estimate.DepositReady || len(relayAmounts) != 0 {
		t.Error("unbound estimate authorized a deposit")
	}
	probe.SourceWalletID = devTrader.ID
	probe.AmountHuman = "8.0000001"
	if _, err = st.funds.QuoteHyperliquidBridge(ctx, probe); err == nil || len(relayAmounts) != 0 {
		t.Error("sub-atomic amount reached relay")
	}
	probe.AmountHuman = "8.000001"
	if _, err = st.funds.QuoteHyperliquidBridge(ctx, probe); err != nil || len(relayAmounts) != 1 || relayAmounts[0] != "8000001" {
		t.Errorf("wrong relay atomic amount %v %v", relayAmounts, err)
	}
	qRes, err := st.funds.QuoteHyperliquidBridge(ctx, walletsvc.HyperliquidBridgeQuoteRequest{Network: "mainnet",
		SourceWalletID:     devTrader.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		Provider:           "relay",
	})
	if err != nil || !qRes.DepositReady || qRes.DepositAddress != quotedAddr {
		t.Fatalf("expected valid Relay quote, got %+v err=%v", qRes, err)
	}
	// Wrong amount ("26" != "25") MUST be rejected without consuming the "25" quote!
	if _, mErr := st.funds.PrepareHyperliquidBridgeDeposit(ctx, walletsvc.HyperliquidBridgePrepareRequest{Network: "mainnet",
		SourceWalletID:     devTrader.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "26",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		DepositAddress:     quotedAddr,
		Provider:           "relay",
	}); !errors.Is(mErr, custody.ErrPolicyDenied) {
		t.Fatalf("expected mismatched amount rejected with ErrPolicyDenied, got %v", mErr)
	}
	if _, okErr := st.funds.PrepareHyperliquidBridgeDeposit(ctx, walletsvc.HyperliquidBridgePrepareRequest{Network: "mainnet",
		SourceWalletID:     devTrader.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		DepositAddress:     quotedAddr,
		Provider:           "relay",
	}); okErr != nil {
		t.Fatalf("expected bound amount prepare to succeed, got %v", okErr)
	}
	// Replay must fail closed.
	if _, repErr := st.funds.PrepareHyperliquidBridgeDeposit(ctx, walletsvc.HyperliquidBridgePrepareRequest{Network: "mainnet",
		SourceWalletID:     devTrader.ID,
		SourceAsset:        "USDC",
		AmountHuman:        "25",
		Destination:        "hypercore",
		DestinationAddress: destEVM,
		DepositAddress:     quotedAddr,
		Provider:           "relay",
	}); !errors.Is(repErr, custody.ErrPolicyDenied) {
		t.Fatalf("expected bridge quote replay rejected with ErrPolicyDenied, got %v", repErr)
	}
	// Exercise the public envelopes with the same fixed relay and signer.
	ts, token, csrf := startV2HTTPTestServer(t, st)
	base := ts.URL + "/api/v1/wallets/bridge/hyperliquid/"
	for _, network := range []string{"", "testnet"} {
		denied := probe
		denied.Network = network
		if status, _ := doPR5G1Req(t, "POST", base+"quote", ts.URL, token, csrf, "", denied); status != 400 {
			t.Fatalf("Relay allowed %q", network)
		}
	}
	code, body := doPR5G1Req(t, "POST", base+"quote", ts.URL, token, csrf, "", probe)
	var quote walletsvc.HyperliquidBridgeQuoteResponse
	if code != 200 || json.Unmarshal(body, &quote) != nil || !quote.DepositReady || quote.DepositAddress != quotedAddr {
		t.Fatalf("quote: %d %s", code, body)
	}
	deposit := walletsvc.HyperliquidBridgePrepareRequest{Network: "mainnet", SourceWalletID: devTrader.ID, SourceAsset: probe.SourceAsset, AmountHuman: probe.AmountHuman, Destination: quote.Destination, DestinationAddress: destEVM, DepositAddress: quote.DepositAddress, Provider: quote.Provider}
	code, body = doPR5G1Req(t, "POST", base+"prepare", ts.URL, token, csrf, "", deposit)
	var out struct {
		Review custody.WalletReview `json:"review"`
	}
	if code != 200 || json.Unmarshal(body, &out) != nil || out.Review.WalletID != devTrader.ID {
		t.Fatalf("prepare: %d %s", code, body)
	}
	if code, _ = doPR5G1Req(t, "POST", base+"prepare", ts.URL, token, csrf, "", deposit); code != 400 {
		t.Fatalf("replayed prepare: %d", code)
	}

}

func TestP4DeleteVenueAccountFailsClosedOnSignerError(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := fixtureStore(t)
	created, err := tradeexec.EnrollAccount(ctx, &st.hl, &st.lt, tradeexec.CreateVenueAccountRequest{
		Name:            "HL Delete Guard",
		AccountType:     "hyperliquid_api",
		Venue:           "hyperliquid",
		Network:         "testnet",
		MainAddress:     "0x4444444444444444444444444444444444444444",
		AgentPrivateKey: "0x2222222222222222222222222222222222222222222222222222222222222222",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Close signer so DeleteHyperliquidAgentKey fails; DeleteVenueAccount must fail closed and retain venue-accounts.json.
	cs, _ := st.custodyBackend()
	if svc, ok := cs.(*custody.Service); ok {
		_ = svc.Close()
	}
	target, lookupErr := st.accounts.Lookup(created.ID)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if dErr := st.deleteVenueAccount(ctx, target); dErr == nil {
		t.Fatal("expected DeleteVenueAccount to fail closed when signer store is closed")
	}
	accts, err := st.accounts.List()
	if err != nil || len(accts) != 1 || accts[0].ID != created.ID {
		t.Fatalf("expected venue-accounts.json untouched on signer failure, got %+v err=%v", accts, err)
	}
}

func TestVenueFrozenEnrollmentDoesNotGrantAutoApproval(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	_, err := tradeexec.EnrollAccount(t.Context(), &s.hl, &s.lt, tradeexec.CreateVenueAccountRequest{Name: "frozen", Venue: "hyperliquid", Network: "testnet", MainAddress: "0x3333333333333333333333333333333333333333", GenerateAgentKey: true, Policy: VenueAccountPolicy{Frozen: true, ApprovalMode: "bounded_auto", MaxOrderUSD: 10, MaxDailyVolumeUSD: 20}})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	keys, err := cs.ListHyperliquidAgentKeys(t.Context())
	if err != nil || len(keys) != 1 {
		t.Fatal("missing account", err)
	}
	if keys[0].AutoApproveMaxMicroUSD != 0 {
		t.Fatal("frozen account provisioned automatic signer allowance")
	}
}
