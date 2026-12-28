package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/tasks"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestWave3WatchlistBatchImportAndCheckAlerts(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()

	autoSvc, err := st.automationService()
	if err != nil {
		t.Fatalf("automationService: %v", err)
	}

	batchRaw := `
# comment line should be ignored
7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp, Alpha Miner
0x1111111111111111111111111111111111111111 # Main EVM Treasury
evm,0x1111111111111111111111111111111111111111,Duplicate EVM
bad-address-line
`
	res, err := st.funds.BatchImportWatchedWallets(ctx, walletsvc.WatchedWalletBatchRequest{RawText: batchRaw})
	if err != nil {
		t.Fatalf("BatchImportWatchedWallets: %v", err)
	}
	if res.Added != 2 || res.Skipped != 1 || len(res.Errors) != 1 || len(res.Items) != 2 {
		t.Fatalf("unexpected batch result: added=%d skipped=%d errs=%v len=%d", res.Added, res.Skipped, res.Errors, len(res.Items))
	}

	chk, err := st.funds.CheckWatchedWallets(ctx, nil)
	if err != nil {
		t.Fatalf("CheckWatchedWallets: %v", err)
	}
	if chk.Checked != 2 || len(chk.Events) != 2 {
		t.Fatalf("expected 2 checked & 2 fixture watch events, got %+v", chk)
	}

	ntfPage, err := autoSvc.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceWallets, Limit: 20})
	if err != nil {
		t.Fatalf("ListNotifications: %v", err)
	}
	watchAlerts := 0
	for _, n := range ntfPage.Notifications {
		if n.Source == automation.SourceWallets && n.EventKey == "watch" {
			watchAlerts++
		}
	}
	if watchAlerts < 2 {
		t.Fatalf("expected >= 2 wallet watch notifications, got %d", watchAlerts)
	}

	ts, token, csrf := startV2HTTPTestServer(t, st)
	targetID := res.Items[0].ID

	patchBody, _ := json.Marshal(map[string]any{"alertsEnabled": false, "label": "Renamed Watch"})
	patchResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/watch/"+targetID, ts.URL, token, csrf, string(patchBody), "application/json")
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH watch status %d", patchResp.StatusCode)
	}

	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/wallets/watch/"+targetID, ts.URL, token, csrf, "", "application/json")
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE watch status %d", delResp.StatusCode)
	}

	rem, err := st.funds.ListWatchedWallets(ctx)
	if err != nil || len(rem) != 1 {
		t.Fatalf("expected 1 watched wallet remaining, got len=%d err=%v", len(rem), err)
	}
}

func TestWave4RenameAndHyperliquidWatch(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	st.providerFixture = true
	ctx := context.Background()

	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	solW, err := svc.CreateNativeWallet(ctx, "Orig Sol", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	evmW, err := svc.CreateNativeEVMWallet(ctx, custody.EVMCreateWalletRequest{
		Name: "Orig EVM",
		Role: custody.EVMRoleTrading,
	})
	if err != nil {
		t.Fatalf("CreateNativeEVMWallet: %v", err)
	}

	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Solana wallet rename via PATCH
	solPatchBody, _ := json.Marshal(map[string]any{"name": "Desk Alpha"})
	solResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/"+solW.ID, ts.URL, token, csrf, string(solPatchBody), "application/json")
	if solResp.StatusCode != http.StatusOK {
		solResp.Body.Close()
		t.Fatalf("PATCH /api/v1/wallets/%s status %d", solW.ID, solResp.StatusCode)
	}
	var solOut struct {
		Wallet custody.WalletPublic `json:"wallet"`
	}
	_ = json.NewDecoder(solResp.Body).Decode(&solOut)
	solResp.Body.Close()
	if solOut.Wallet.Name != "Desk Alpha" || solOut.Wallet.Handle != solW.Handle || solOut.Wallet.Policy.PolicyHash != solW.Policy.PolicyHash {
		t.Fatalf("unexpected Solana rename result: %+v", solOut.Wallet)
	}

	// Empty name rejected
	badSolBody, _ := json.Marshal(map[string]any{"name": "   "})
	badSolResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/"+solW.ID, ts.URL, token, csrf, string(badSolBody), "application/json")
	badSolResp.Body.Close()
	if badSolResp.StatusCode == http.StatusOK {
		t.Fatalf("expected non-200 for blank Solana rename")
	}

	// 2. EVM wallet rename via PATCH
	evmPatchBody, _ := json.Marshal(map[string]any{"name": "Arbitrum Desk"})
	evmResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/evm/wallets/"+evmW.ID, ts.URL, token, csrf, string(evmPatchBody), "application/json")
	if evmResp.StatusCode != http.StatusOK {
		evmResp.Body.Close()
		t.Fatalf("PATCH /api/v1/evm/wallets/%s status %d", evmW.ID, evmResp.StatusCode)
	}
	var evmOut struct {
		Wallet custody.EVMWalletPublic `json:"wallet"`
	}
	_ = json.NewDecoder(evmResp.Body).Decode(&evmOut)
	evmResp.Body.Close()
	if evmOut.Wallet.Name != "Arbitrum Desk" || evmOut.Wallet.Address != evmW.Address {
		t.Fatalf("unexpected EVM rename result: %+v", evmOut.Wallet)
	}

	// 4. Hyperliquid Watch support + batch import + CheckWatchedWallets
	hlBatch, bErr := st.funds.BatchImportWatchedWallets(ctx, walletsvc.WatchedWalletBatchRequest{
		RawText: "hyperliquid,0x2222222222222222222222222222222222222222,HL Whale\n",
	})
	if bErr != nil || hlBatch.Added != 1 || hlBatch.Items[0].Chain != "hyperliquid" {
		t.Fatalf("Hyperliquid batch import failed: res=%+v err=%v", hlBatch, bErr)
	}
	chk, cErr := st.funds.CheckWatchedWallets(ctx, []string{hlBatch.Items[0].ID})
	if cErr != nil || chk.Checked != 1 {
		t.Fatalf("CheckWatchedWallets(hyperliquid): chk=%+v err=%v", chk, cErr)
	}
	list, _ := st.funds.ListWatchedWallets(ctx)
	if len(list) != 1 || !strings.Contains(list[0].LastEventSummary, "BTC") || list[0].LastBalanceNative != "12500.00" {
		t.Fatalf("expected Hyperliquid summary/balance updated, got %+v", list)
	}
}

func TestWave5ClusterRenameEngineQuotasAndJupiterConfig(t *testing.T) {
	t.Parallel()
	st := fixtureStore(t)
	ctx := context.Background()
	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Create Cluster + Rename via PATCH /api/v1/wallets/clusters/:id
	createReq, _ := json.Marshal(map[string]any{
		"name":   "Swarm Alpha",
		"role":   custody.RoleTrading,
		"count":  2,
		"rpcUrl": custody.OfficialDevnetRPC,
	})
	cResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/clusters/create", ts.URL, token, csrf, string(createReq), "application/json")
	if cResp.StatusCode != http.StatusCreated {
		cResp.Body.Close()
		t.Fatalf("POST clusters/create status %d", cResp.StatusCode)
	}
	var cData struct {
		Cluster walletsvc.WalletCluster `json:"cluster"`
	}
	_ = json.NewDecoder(cResp.Body).Decode(&cData)
	cResp.Body.Close()
	if cData.Cluster.ID == "" || cData.Cluster.Name != "Swarm Alpha" {
		t.Fatalf("unexpected cluster: %+v", cData.Cluster)
	}

	patchReq, _ := json.Marshal(map[string]any{"name": "Alpha Prime"})
	pResp := doV2JSONRequest(t, http.MethodPatch, ts.URL+"/api/v1/wallets/clusters/"+cData.Cluster.ID, ts.URL, token, csrf, string(patchReq), "application/json")
	if pResp.StatusCode != http.StatusOK {
		pResp.Body.Close()
		t.Fatalf("PATCH clusters rename status %d", pResp.StatusCode)
	}
	var pData struct {
		Cluster walletsvc.WalletCluster `json:"cluster"`
	}
	_ = json.NewDecoder(pResp.Body).Decode(&pData)
	pResp.Body.Close()
	if pData.Cluster.Name != "Alpha Prime" {
		t.Fatalf("expected renamed cluster 'Alpha Prime', got %q", pData.Cluster.Name)
	}

	// 2. Per-engine quota caps and paused engines
	if _, err := st.Quotas.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:     "helius",
		Category:      "data_api",
		Label:         "Helius",
		PausedEngines: []string{"watch"},
		EngineLimits:  map[string]int64{"wallets": 2},
	}); err != nil {
		t.Fatalf("UpsertServiceQuota: %v", err)
	}
	if err := st.checkSolanaRPCQuota("mainnet.helius-rpc.com", "watch"); err == nil {
		t.Fatalf("expected paused watch engine to be blocked")
	}
	if err := st.checkSolanaRPCQuota("mainnet.helius-rpc.com", "getBalance"); err != nil {
		t.Fatalf("expected wallets/balance under cap to pass, got %v", err)
	}
	st.recordSolanaRPCUsage("mainnet.helius-rpc.com", "getBalance", 2)
	if err := st.checkSolanaRPCQuota("mainnet.helius-rpc.com", "getBalance"); err == nil {
		t.Fatalf("expected wallets engine cap (2/2) to block next balance call")
	}
	if err := st.checkSolanaRPCQuota("mainnet.helius-rpc.com", "wenMining"); err != nil {
		t.Fatalf("expected uncapped mine engine to stay allowed, got %v", err)
	}

	// 3. Jupiter API key GET / PUT (0o600 sealed)
	jGet := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/jupiter/config", ts.URL, token, csrf, "", "")
	var jCfg dataplugins.JupiterConfigResponse
	_ = json.NewDecoder(jGet.Body).Decode(&jCfg)
	jGet.Body.Close()
	if jCfg.HasAPIKey {
		t.Fatalf("expected empty jupiter config initially, got %+v", jCfg)
	}

	jPutBody, _ := json.Marshal(map[string]any{"apiKey": "jup_live_secret_987654"})
	jPut := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/jupiter/config", ts.URL, token, csrf, string(jPutBody), "application/json")
	if jPut.StatusCode != http.StatusOK {
		jPut.Body.Close()
		t.Fatalf("PUT jupiter/config status %d", jPut.StatusCode)
	}
	_ = json.NewDecoder(jPut.Body).Decode(&jCfg)
	jPut.Body.Close()
	if !jCfg.HasAPIKey || jCfg.Source != "user" || jCfg.MaskedAPIKey == "" || strings.Contains(jCfg.MaskedAPIKey, "secret_987654") {
		t.Fatalf("unexpected saved Jupiter config: %+v", jCfg)
	}
	jfi, jStatErr := os.Stat(st.feeds.JupiterConfigPath())
	if jStatErr != nil || jfi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0o600 jupiter-config.json, got err=%v mode=%v", jStatErr, jfi.Mode().Perm())
	}

	// Clear Jupiter API key
	jClrBody, _ := json.Marshal(map[string]any{"apiKey": ""})
	jClr := doV2JSONRequest(t, http.MethodPut, ts.URL+"/api/v1/wallets/jupiter/config", ts.URL, token, csrf, string(jClrBody), "application/json")
	_ = json.NewDecoder(jClr.Body).Decode(&jCfg)
	jClr.Body.Close()
	if jCfg.HasAPIKey {
		t.Fatalf("expected HasAPIKey=false after Jupiter clear, got %+v", jCfg)
	}
}

func TestP2WatchlistBigIntEthQuotaNoAmplifyAndConcurrentSave(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := fixtureStore(t)
	st.providerFixture = false

	var individualFallbacks int
	st.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		var req struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		switch req.Method {
		case "eth_getBalance":
			// 500 ETH = 500 * 1e18 wei = 0x1b1ae4d6e2ef500000 (exceeds uint64 max ~18.44 ETH)
			body := `{"jsonrpc":"2.0","id":1,"result":"0x1b1ae4d6e2ef500000"}`
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		case "getMultipleAccounts":
			return &http.Response{StatusCode: 429, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":"rate limited"}`))}, nil
		case "getBalance", "getSignaturesForAddress":
			individualFallbacks++
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"value":0}}`))}, nil
		default:
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
	})

	bal, _, pErr := st.funds.ProbeEVMWatchState(ctx, "0x1111111111111111111111111111111111111111")
	if pErr != nil || bal != "500.0000" {
		t.Fatalf("expected big.Int EVM balance 500.0000, got bal=%q err=%v", bal, pErr)
	}

	if _, err := st.funds.AddWatchedWallet(ctx, walletsvc.WatchedWalletInput{
		Chain:   "solana",
		Address: "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp",
		Label:   "Watch Whale",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.funds.CheckWatchedWallets(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if individualFallbacks != 0 {
		t.Fatalf("expected 0 individual getBalance/getSignaturesForAddress fallbacks on 429 batch failure, got %d", individualFallbacks)
	}
}

func TestP4ResolveTargetWalletsEmptyFilterNeverSelectsVaults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := fixtureStore(t)
	svc, err := st.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	trader, err := svc.CreateNativeWallet(ctx, "P4 Trader", custody.RoleTrading, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	vault, err := svc.CreateNativeWallet(ctx, "P4 Vault", custody.RoleVault, custody.OfficialDevnetRPC)
	if err != nil {
		t.Fatal(err)
	}
	_ = vault
	emptyCluster := walletsvc.WalletCluster{
		ID:        "cl-empty",
		Name:      "Empty Cluster",
		Role:      custody.RoleTrading,
		WalletIDs: []string{},
		CreatedAt: 1,
		UpdatedAt: 1,
	}
	if err := WritePrivateJSON(filepath.Join(st.dir, "wallet-clusters.json"), []walletsvc.WalletCluster{emptyCluster}); err != nil {
		t.Fatal(err)
	}

	allW, err := svc.ListWallets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := st.funds.ResolveTargetWallets(ctx, "", []string{""}, allW); err != nil || len(res) != 0 {
		t.Fatalf("expected 0 wallets for explicitIDs=[\"\"], got %d (err=%v)", len(res), err)
	}
	if res, err := st.funds.ResolveTargetWallets(ctx, emptyCluster.ID, nil, allW); err != nil || len(res) != 0 {
		t.Fatalf("expected 0 wallets for empty cluster, got %d (err=%v)", len(res), err)
	}
	if res, err := st.funds.ResolveTargetWallets(ctx, "", nil, allW); err != nil || len(res) != 1 || res[0].ID != trader.ID {
		t.Fatalf("expected implicitAll to select only non-vault trader %q, got %+v (err=%v)", trader.ID, res, err)
	}
}

func TestP4HeliusAdminProjectsConcurrentAndPausedQuotaBlocks(t *testing.T) {
	ctx := context.Background()
	st := fixtureStore(t)
	st.providerFixture = true

	// 1. Two projects sharing identical masked prefix/suffix MUST both persist concurrently without collision.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := st.feeds.ChangeHeliusProject(dataplugins.HeliusProjectChange{ID: "proj-a", Label: "Node A", ProjectID: "abcd-1111-wxyz", APIKey: "helius-key-aaaa1111", LowCreditPct: 20}); err != nil {
				t.Errorf("ChangeHeliusProject A: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := st.feeds.ChangeHeliusProject(dataplugins.HeliusProjectChange{ID: "proj-b", Label: "Node B", ProjectID: "abcd-2222-wxyz", APIKey: "helius-key-bbbb2222", LowCreditPct: 20}); err != nil {
				t.Errorf("ChangeHeliusProject B: %v", err)
			}
		}()
		_ = st.feeds.FetchHeliusAdminUsage(ctx)
	}
	wg.Wait()
	rep := st.feeds.FetchHeliusAdminUsage(ctx)
	if len(rep.Projects) != 2 {
		t.Fatalf("expected 2 distinct Helius projects sharing mask, got %+v", rep.Projects)
	}

	// 2. Paused=true with FailClosed=false MUST block checkSolanaRPCQuota.
	if _, err := st.Quotas.UpsertServiceQuota(ctx, ServiceQuotaRule{
		ServiceID:  "helius",
		Paused:     true,
		FailClosed: false,
	}); err != nil {
		t.Fatalf("UpsertServiceQuota: %v", err)
	}
	if qErr := st.checkSolanaRPCQuota("https://mainnet.helius-rpc.com", "getAssetsByOwner"); qErr == nil || !strings.Contains(strings.ToLower(qErr.Error()), "paused") {
		t.Fatalf("expected paused Helius quota to block even with FailClosed=false, got %v", qErr)
	}
}

func TestHyperliquidWatchPreservesLastObservation(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = false
	ctx := t.Context()
	const addr = "0x2222222222222222222222222222222222222222"
	const open = `{"marginSummary":{"accountValue":"12500.00"},"assetPositions":[{"position":{"coin":"BTC","szi":"0.5","unrealizedPnl":"142.3"}}]}`
	body, status := open, http.StatusOK
	st.marketDataTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var q struct{ Type, User string }
		if r.Method != http.MethodPost || r.URL.String() != "https://api.hyperliquid.xyz/info" || json.NewDecoder(r.Body).Decode(&q) != nil || q.Type != "clearinghouseState" || q.User != addr {
			t.Fatalf("unexpected watch request: %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	res, err := st.funds.BatchImportWatchedWallets(ctx, walletsvc.WatchedWalletBatchRequest{RawText: "hyperliquid," + addr + ",HL Whale"})
	if err != nil || res.Added != 1 {
		t.Fatalf("watch setup: added=%d err=%v", res.Added, err)
	}
	check := func(t *testing.T) walletsvc.WatchedWalletCheckResult {
		t.Helper()
		got, err := st.funds.CheckWatchedWallets(ctx, nil)
		if err != nil || len(got.Items) != 1 {
			t.Fatalf("watch: items=%d err=%v", len(got.Items), err)
		}
		return got
	}
	first := check(t).Items[0]
	if first.LastBalanceNative != "12500.00" || first.LastBalanceUSD != 12500 || first.LastCheckedAt == 0 || !strings.Contains(first.LastEventSummary, "1 open: BTC") {
		t.Fatalf("initial watch: %+v", first)
	}
	for _, tc := range []struct {
		name string
		code int
		raw  string
	}{
		{"offline", 503, "unavailable"},
		{"truncated", 200, open[:len(open)-1]},
		{"oversized", 200, open + strings.Repeat(" ", 128*1024)},
		{"missing coin", 200, strings.Replace(open, "BTC", "", 1)},
		{"missing", 200, "{}"},
		{"bad equity", 200, strings.Replace(open, "12500.00", "bad", 1)},
		{"nonfinite", 200, strings.Replace(open, "12500.00", "NaN", 1)},
		{"missing positions", 200, `{"marginSummary":{"accountValue":"12500.00"}}`},
		{"bad size", 200, strings.Replace(open, "0.5", "bad", 1)},
		{"bad pnl", 200, strings.Replace(open, "142.3", "Inf", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, body = tc.code, tc.raw
			got := check(t)
			w := got.Items[0]
			if got.Unavailable != 1 || got.Checked != 1 {
				t.Error("expected one unavailable watch")
			}
			if got.Events == nil {
				t.Error("watch events must be an array even on outage")
			}
			if len(got.Events) != 0 || w.LastBalanceNative != first.LastBalanceNative || w.LastBalanceUSD != first.LastBalanceUSD || w.LastTxHash != first.LastTxHash || w.LastEventSummary != first.LastEventSummary || w.LastCheckedAt != first.LastCheckedAt {
				t.Errorf("invalid response replaced observation: balance=%q, events=%d", w.LastBalanceNative, len(got.Events))
			}
		})
	}
	status, body = http.StatusOK, `{"marginSummary":{"accountValue":"0"},"assetPositions":[]}`
	if got := check(t); got.Unavailable != 0 || got.Items[0].LastBalanceNative != "0.00" || len(got.Events) != 1 {
		t.Errorf("valid zero or transition lost: balance=%q events=%d", got.Items[0].LastBalanceNative, len(got.Events))
	}
	if got := check(t); len(got.Events) != 0 {
		t.Error("duplicate change on replay")
	}
}

func TestH1WatchCheckScope(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	ctx := t.Context()
	batch, err := s.funds.BatchImportWatchedWallets(ctx, walletsvc.WatchedWalletBatchRequest{RawText: "0x1111111111111111111111111111111111111111\n0x2222222222222222222222222222222222222222"})
	if err != nil || batch.Added != 2 {
		t.Fatal(batch, err)
	}
	id := batch.Items[0].ID
	call := func(body string, chunked bool, want int) walletsvc.WatchedWalletCheckResult {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", ts.URL+"/api/v1/wallets/watch/check", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Origin", ts.URL)
		req.Header.Set("X-CSRF-Token", csrf)
		if chunked {
			req.Body = io.NopCloser(strings.NewReader(body))
			req.ContentLength = -1
			req.TransferEncoding = []string{"chunked"}
		}
		res, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("chunked=%t body=%.50q status=%d want %d", chunked, body, res.StatusCode, want)
		}
		var out walletsvc.WatchedWalletCheckResult
		if want == 200 {
			if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	selected := `{"ids":["` + id + `"]}`
	for _, chunked := range []bool{true, false} {
		got := call(selected, chunked, 200)
		if got.Checked != 1 || len(got.Items) != 2 || got.Unavailable != 0 {
			t.Errorf("chunked=%t checked=%d items=%d", chunked, got.Checked, len(got.Items))
		}
		for _, item := range got.Items {
			if (item.ID == id) != (item.LastCheckedAt != 0) {
				t.Errorf("wrong observation for %s", item.ID)
			}
		}
		if chunked && (len(got.Events) != 1 || got.Events[0].WalletID != id) || !chunked && len(got.Events) != 0 {
			t.Errorf("chunked=%t events=%d", chunked, len(got.Events))
		}
	}
	for _, body := range []string{`{"ids":[]}`, `{"ids":[" "]}`, `{"ids":null}`, `null`, `{"ids":["` + id + `","missing"]}`, `{"ids":["` + id + `",""]}`, `{"ids":["` + id + `"],"ids":[]}`, `{"bad":1}`, `{`, `{}{}`, strings.Repeat(" ", 16384) + "{}"} {
		for _, chunked := range []bool{false, true} {
			call(body, chunked, 400)
		}
	}
	snapshot, err := s.funds.WatchSnapshot()
	if err != nil || snapshot[1].LastCheckedAt != 0 {
		t.Fatal("invalid selection updated another wallet", err)
	}
	for _, body := range []string{"", "{}"} {
		for _, chunked := range []bool{true, false} {
			if got := call(body, chunked, 200); got.Checked != 2 {
				t.Fatalf("check-all checked %d", got.Checked)
			}
		}
	}
}

func TestH1WatchMutedTask(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.CreateTask(ctx, tasks.Task{Name: "Watch", GoalDomain: tasks.GoalMonitoring, GoalObjective: "Check updates", ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "wallet.watch.activity"}, Status: tasks.StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.funds.AddWatchedWallet(ctx, walletsvc.WatchedWalletInput{Chain: "evm", Address: "0x1111111111111111111111111111111111111111", AlertsEnabled: new(false), WatchReceive: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.funds.CheckWatchedWallets(ctx, []string{w.ID})
	if err != nil || len(got.Events) != 1 {
		t.Fatal("missing muted event", err)
	}
	ev := got.Events[0]
	source := "@source:watch:" + w.ID + ":" + ev.Direction + ":" + nonEmpty(ev.TxHash, "balance")
	if fresh, err := eng.Store().ClaimTaskSignal(ctx, task.ID, source, ev.CheckedAt, "event"); err != nil || fresh {
		t.Fatal("muting alerts also suppressed task admission", err)
	}
	auto, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	page, err := auto.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceWallets, Limit: 20})
	if err != nil || len(page.Notifications) != 0 {
		t.Fatal("muted watch delivered an alert", err)
	}
}
