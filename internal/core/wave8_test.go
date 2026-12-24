package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestWave8HDWalletClustersCreateAndOneClickFreeze(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// 1. Reject invalid cluster counts (<2 or >25).
	badResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/clusters/create", ts.URL, token, csrf,
		`{"name":"Too Small","count":1,"role":"trading"}`, "application/json",
	)
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for count=1, got %d", badResp.StatusCode)
	}

	// 2. Create 3-wallet HD cluster with shared policy template.
	createResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/clusters/create", ts.URL, token, csrf, `{
		"name": "Sniper Swarm",
		"count": 3,
		"role": "trading",
		"rpcUrl": "https://mainnet.helius-rpc.com/?api-key=cluster-secret",
		"maxPerTxSol": "0.5",
		"maxDailySol": "2.0",
		"approvalMode": "semi_auto"
	}`, "application/json")
	rawCreate, _ := io.ReadAll(createResp.Body)
	createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST clusters/create failed: %d %s", createResp.StatusCode, rawCreate)
	}
	if strings.Contains(string(rawCreate), "cluster-secret") {
		t.Fatalf("SECURITY FAILURE: RPC key leaked in cluster create response")
	}
	var out struct {
		Cluster walletsvc.WalletCluster `json:"cluster"`
		Wallets []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Policy struct {
				Frozen       bool   `json:"frozen"`
				ApprovalMode string `json:"approvalMode"`
			} `json:"policy"`
		} `json:"wallets"`
	}
	if err := json.Unmarshal(rawCreate, &out); err != nil {
		t.Fatalf("decode cluster create: %v", err)
	}
	if out.Cluster.ID == "" || len(out.Cluster.WalletIDs) != 3 || len(out.Wallets) != 3 {
		t.Fatalf("expected 3 wallets in cluster, got %+v", out)
	}
	if out.Wallets[0].Name != "Sniper Swarm #1" || out.Wallets[2].Name != "Sniper Swarm #3" {
		t.Fatalf("unexpected cluster member naming: %+v", out.Wallets)
	}

	// 3. List clusters -> returns our cluster.
	listResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/clusters", ts.URL, token, csrf, "", "application/json")
	rawList, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(rawList), out.Cluster.ID) {
		t.Fatalf("GET clusters failed: %d %s", listResp.StatusCode, rawList)
	}

	// 4. One-click Cluster Freeze freezes all 3 underlying wallets inside custody signer.
	freezeResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/clusters/"+out.Cluster.ID+"/freeze", ts.URL, token, csrf,
		`{"frozen":true,"reason":"volatility halt"}`, "application/json",
	)
	rawFreeze, _ := io.ReadAll(freezeResp.Body)
	freezeResp.Body.Close()
	if freezeResp.StatusCode != http.StatusOK || !strings.Contains(string(rawFreeze), `"updatedWallets":3`) {
		t.Fatalf("POST cluster freeze failed: %d %s", freezeResp.StatusCode, rawFreeze)
	}
	svc, _ := s.custodyBackend()
	ws, _ := svc.ListWallets(t.Context())
	frozenCount := 0
	for _, w := range ws {
		if w.Policy.Frozen {
			frozenCount++
		}
	}
	if frozenCount != 3 {
		t.Fatalf("expected all 3 cluster wallets frozen, got %d", frozenCount)
	}

	// 5. Ungroup cluster safely (leaves wallets intact).
	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/wallets/clusters/"+out.Cluster.ID, ts.URL, token, csrf, "", "application/json")
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE cluster failed: %d", delResp.StatusCode)
	}
	wsAfter, _ := svc.ListWallets(t.Context())
	if len(wsAfter) != 3 {
		t.Fatalf("ungrouping cluster must NOT delete underlying wallets, got %d", len(wsAfter))
	}
}

func TestWave8BatchDisperseSmartTopUpConsolidateAndRentReclaim(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)

	// Create Treasury source wallet + 2-wallet cluster.
	srcResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/create", ts.URL, token, csrf,
		`{"name":"Vault Funder","role":"vault","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=test"}`, "application/json",
	)
	rawSrc, _ := io.ReadAll(srcResp.Body)
	srcResp.Body.Close()
	var srcWrap struct {
		Wallet struct {
			ID string `json:"id"`
		} `json:"wallet"`
	}
	_ = json.Unmarshal(rawSrc, &srcWrap)

	cluResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/clusters/create", ts.URL, token, csrf,
		`{"name":"Grid Bots","count":2,"role":"trading","rpcUrl":"https://mainnet.helius-rpc.com/?api-key=test"}`, "application/json",
	)
	rawClu, _ := io.ReadAll(cluResp.Body)
	cluResp.Body.Close()
	var cluWrap struct {
		Cluster walletsvc.WalletCluster `json:"cluster"`
	}
	_ = json.Unmarshal(rawClu, &cluWrap)

	// 1. Batch Disperse (equal mode, dryRun=true): 1.0 SOL split equally -> 0.5 SOL x 2.
	dispResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/batch/disperse", ts.URL, token, csrf, `{
		"sourceWalletId": "`+srcWrap.Wallet.ID+`",
		"clusterId": "`+cluWrap.Cluster.ID+`",
		"mode": "equal",
		"totalSol": "1.0",
		"dryRun": true
	}`, "application/json")
	rawDisp, _ := io.ReadAll(dispResp.Body)
	dispResp.Body.Close()
	if dispResp.StatusCode != http.StatusOK {
		t.Fatalf("batch disperse equal failed: %d %s", dispResp.StatusCode, rawDisp)
	}
	var dispOut walletsvc.BatchDisperseResponse
	if err := json.Unmarshal(rawDisp, &dispOut); err != nil || len(dispOut.Items) != 2 || dispOut.TotalSol != "1" {
		t.Fatalf("unexpected disperse equal result: %+v (%s)", dispOut, rawDisp)
	}
	if dispOut.Items[0].AmountSol != "0.5" || dispOut.Items[0].Status != "planned" {
		t.Fatalf("expected 0.5 SOL planned split, got %+v", dispOut.Items[0])
	}

	// 2. Batch Disperse (smart_top_up mode, dryRun=true): top up to 5.0 SOL.
	topResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/batch/disperse", ts.URL, token, csrf, `{
		"sourceWalletId": "`+srcWrap.Wallet.ID+`",
		"clusterId": "`+cluWrap.Cluster.ID+`",
		"mode": "smart_top_up",
		"targetBalanceSol": "5.0",
		"dryRun": true
	}`, "application/json")
	rawTop, _ := io.ReadAll(topResp.Body)
	topResp.Body.Close()
	if topResp.StatusCode != http.StatusOK {
		t.Fatalf("batch smart_top_up failed: %d %s", topResp.StatusCode, rawTop)
	}

	// 3. Batch Consolidate to Vault (dryRun=true).
	consResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/batch/consolidate", ts.URL, token, csrf, `{
		"clusterId": "`+cluWrap.Cluster.ID+`",
		"destinationVault": "@wallet:`+srcWrap.Wallet.ID+`",
		"keepReserveSol": "0.01",
		"dryRun": true
	}`, "application/json")
	rawCons, _ := io.ReadAll(consResp.Body)
	consResp.Body.Close()
	if consResp.StatusCode != http.StatusOK {
		t.Fatalf("batch consolidate failed: %d %s", consResp.StatusCode, rawCons)
	}
	var consOut walletsvc.BatchConsolidateResponse
	if err := json.Unmarshal(rawCons, &consOut); err != nil || len(consOut.Items) != 2 {
		t.Fatalf("unexpected consolidate response: %+v (%s)", consOut, rawCons)
	}

	// 4. Rent Reclaim Scanner across cluster.
	rentResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/batch/reclaim-rent", ts.URL, token, csrf, `{
		"clusterId": "`+cluWrap.Cluster.ID+`",
		"includeDust": true,
		"destinationVault": "@wallet:`+srcWrap.Wallet.ID+`"
	}`, "application/json")
	rawRent, _ := io.ReadAll(rentResp.Body)
	rentResp.Body.Close()
	if rentResp.StatusCode != http.StatusOK {
		t.Fatalf("batch reclaim-rent failed: %d %s", rentResp.StatusCode, rawRent)
	}
	var rentOut walletsvc.RentReclaimResponse
	if err := json.Unmarshal(rawRent, &rentOut); err != nil || rentOut.ScannedWallets != 2 {
		t.Fatalf("unexpected reclaim-rent response: %+v (%s)", rentOut, rawRent)
	}
}

func TestWave8WhaleCopyTriggerValidationAndExecution(t *testing.T) {
	t.Parallel()
	s := fixtureStore(t)
	s.providerFixture = true
	trSvc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}

	// Reject missing whale address.
	if _, err := trSvc.CreateSolanaTrigger(t.Context(), trade.CreateSolanaTriggerRequest{
		WalletID: "w_1", Kind: trade.TriggerKindWhaleCopy,
		InputMint: onchain.USDC, OutputMint: onchain.SOL, AmountHuman: "50",
		MinWhaleTradeUSD: 25000,
	}); err == nil {
		t.Fatalf("expected error when whaleAddress missing")
	}

	// Create valid whale_copy trigger.
	tr, err := trSvc.CreateSolanaTrigger(t.Context(), trade.CreateSolanaTriggerRequest{
		WalletID:         "w_1",
		Kind:             trade.TriggerKindWhaleCopy,
		InputMint:        onchain.USDC,
		InputSymbol:      "USDC",
		OutputMint:       onchain.SOL,
		OutputSymbol:     "SOL",
		AmountHuman:      "100",
		WhaleAddress:     "So11111111111111111111111111111111111111112",
		WhaleLabel:       "@alpha-whale",
		MinWhaleTradeUSD: 50000,
		CopyScalePct:     20,
		CopyAction:       "mirror_swap",
	})
	if err != nil {
		t.Fatalf("CreateSolanaTrigger whale_copy failed: %v", err)
	}
	if tr.Kind != trade.TriggerKindWhaleCopy || tr.CopyScalePct != 20 {
		t.Fatalf("unexpected whale_copy trigger: %+v", tr)
	}

	// Below threshold -> does NOT fire.
	fired := 0
	sum1, err := trSvc.EvaluateSolanaTriggers(t.Context(),
		func(_ context.Context, _ []string) map[string]trade.SolanaPricePoint {
			return map[string]trade.SolanaPricePoint{
				onchain.SOL: {WhaleAddress: tr.WhaleAddress, PriceUSD: 150, WhaleTradeUSD: 10000, WhaleTradeSide: "buy"},
			}
		},
		func(_ context.Context, _ trade.SolanaTrigger, _ string, _, _, _ string) (string, error) {
			fired++
			return "sig_should_not_fire", nil
		},
	)
	if err != nil || sum1.Triggered != 0 || fired != 0 {
		t.Fatalf("expected 0 triggers below threshold, got sum=%+v fired=%d err=%v", sum1, fired, err)
	}

	// Above threshold ($75k whale buy) -> fires mirror_swap cleanly!
	var gotLeg string
	sum2, err := trSvc.EvaluateSolanaTriggers(t.Context(),
		func(_ context.Context, _ []string) map[string]trade.SolanaPricePoint {
			return map[string]trade.SolanaPricePoint{
				onchain.SOL: {WhaleAddress: tr.WhaleAddress, PriceUSD: 150, WhaleTradeUSD: 75000, WhaleTradeSide: "buy"},
			}
		},
		func(_ context.Context, _ trade.SolanaTrigger, leg, _, _, _ string) (string, error) {
			fired++
			gotLeg = leg
			return "sig_whale_copy_1", nil
		},
	)
	if err != nil || sum2.Triggered != 1 || fired != 1 || gotLeg != "whale_copy_mirror_swap" {
		t.Fatalf("expected whale_copy trigger fire, got sum=%+v fired=%d leg=%q err=%v", sum2, fired, gotLeg, err)
	}
}

func TestStep6CopyAuthority(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, s)
	for _, kind := range []string{"whale_copy", " COPY_TRADE "} {
		payload, _ := json.Marshal(trade.CreateSolanaTriggerRequest{Kind: kind})
		resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers", ts.URL, token, csrf, string(payload), "application/json")
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 400 || !strings.Contains(string(data), "whale_copy") {
			t.Errorf("%q bypassed watcher guard: %d", kind, resp.StatusCode)
		}
	}
	svc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	req := trade.CreateSolanaTriggerRequest{Kind: trade.TriggerKindWhaleCopy, WalletID: "w_1", InputMint: onchain.USDC, OutputMint: onchain.SOL, AmountHuman: "50", WhaleAddress: onchain.SOL, MinWhaleTradeUSD: 100}
	for _, action := range []string{"", "unknown"} {
		req.CopyAction = action
		if err := svc.ValidateSolanaTriggerRequest(ctx, req); err == nil {
			t.Errorf("granted implicit action %q", action)
		}
	}
	req.CopyAction = "alert_only"
	alert, err := svc.CreateSolanaTrigger(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.CopyAction = "mirror_swap"
	if _, err = svc.CreateSolanaTrigger(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		address, side string
		want          int
	}{
		{"", "buy", 0}, {onchain.USDC, "buy", 0}, {onchain.SOL, "", 0}, {onchain.SOL, "sell", 0}, {onchain.SOL, "buy", 1}, {onchain.SOL, "buy", 0},
	} {
		calls := 0
		_, err = svc.EvaluateSolanaTriggers(ctx, func(context.Context, []string) map[string]trade.SolanaPricePoint {
			return map[string]trade.SolanaPricePoint{onchain.SOL: {PriceUSD: 150, WhaleAddress: tc.address, WhaleTradeUSD: 200, WhaleTradeSide: tc.side}}
		}, func(_ context.Context, tr trade.SolanaTrigger, _, _, _, _ string) (string, error) {
			calls++
			if tr.CopyAction != "mirror_swap" {
				t.Error("alert dispatched swap")
			}
			return "fixture", nil
		})
		if err != nil || calls != tc.want {
			t.Fatalf("%+v dispatches=%d err=%v", tc, calls, err)
		}
	}
	saved, err := svc.GetSolanaTrigger(ctx, alert.ID)
	if err != nil || saved.TriggeredLeg != "whale_copy_alert_only" || saved.Status != trade.TriggerStatusPaused || saved.LastTxSignature != "" {
		t.Fatalf("missing alert or fabricated fill: %+v %v", saved, err)
	}
}

func TestE6ClusterMutations(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()
	if _, _, err := s.funds.CreateWalletCluster(ctx, walletsvc.CreateWalletClusterRequest{RPCURL: "https://api.devnet.solana.com", Name: "Watch", Count: 2, Role: "watch"}); err == nil {
		t.Error("watch role silently converted to trading")
	}
	c, _, err := s.funds.CreateWalletCluster(ctx, walletsvc.CreateWalletClusterRequest{RPCURL: "https://api.devnet.solana.com", Name: "E6", Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	ts, token, csrf := startV2HTTPTestServer(t, s)
	resp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/clusters/"+c.ID+"/freeze", ts.URL, token, csrf, "{}", "application/json")
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("missing freeze flag returned %d", resp.StatusCode)
	}
	tmp := filepath.Join(s.funds.Dir, "wallet-clusters.json.tmp")
	if err = os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	if _, n, e := s.funds.SetWalletClusterFreeze(ctx, c.ID, true, ""); e == nil || n != 2 {
		t.Errorf("failed metadata write reported %d, %v", n, e)
	}
	if err = os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	if got, n, e := s.funds.SetWalletClusterFreeze(ctx, c.ID, true, ""); e != nil || n != 2 || !got.Frozen {
		t.Fatal(n, e)
	}
	if _, _, e := s.funds.DeriveNextWalletInCluster(ctx, c.ID, "", "https://api.devnet.solana.com"); e == nil {
		t.Error("derived into frozen cluster")
	}
}

func TestE6DeriveReconcileAfterRestart(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ctx := t.Context()
	c, _, err := s.funds.CreateWalletCluster(ctx, walletsvc.CreateWalletClusterRequest{RPCURL: "https://api.devnet.solana.com", Name: "Retry", Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(s.funds.Dir, "wallet-clusters.json.tmp")
	if err = os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	_, child, err := s.funds.DeriveNextWalletInCluster(ctx, c.ID, "Third", "https://api.devnet.solana.com")
	if err == nil || child.ID == "" {
		t.Fatal("expected signer commit and failed metadata write", err)
	}
	if err = os.Remove(tmp); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	s.providerFixture = true
	got, recovered, err := s.funds.DeriveNextWalletInCluster(ctx, c.ID, "Third", "https://api.devnet.solana.com")
	if err != nil || recovered.ID != child.ID || len(got.WalletIDs) != 3 || got.WalletIDs[2] != child.ID {
		t.Fatal("retry failed to reconcile existing child", err)
	}
}
