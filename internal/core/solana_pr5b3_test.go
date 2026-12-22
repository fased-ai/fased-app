package core

import (
	"github.com/fased-ai/fased-app/internal/dataplugins"

	"encoding/json"
	"net/http"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/portfolio"
	"github.com/fased-ai/fased-app/internal/trade"
	walletsvc "github.com/fased-ai/fased-app/internal/wallets"
)

func TestSolanaPR5B3AuditPnLBatchSwapRecurringAndDataHub(t *testing.T) {
	st := fixtureStore(t)
	st.providerFixture = true
	ts, token, csrf := startV2HTTPTestServer(t, st)

	// 1. Token Security Audit endpoint returns fixture audit report.
	auditResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/solana/tokens/audit?mint=JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN&fresh=1", "", token, "", "", "application/json")
	var auditOut struct {
		Mint        string `json:"mint"`
		RiskLevel   string `json:"riskLevel"`
		CacheTTLSec int    `json:"cacheTtlSec"`
		Fixture     bool   `json:"fixture"`
	}
	_ = json.NewDecoder(auditResp.Body).Decode(&auditOut)
	auditResp.Body.Close()
	if auditResp.StatusCode != 200 || !auditOut.Fixture || auditOut.RiskLevel != "safe" || auditOut.CacheTTLSec <= 0 {
		t.Fatalf("solana/tokens/audit failed: status=%d out=%+v", auditResp.StatusCode, auditOut)
	}

	// 2. Confirmed-only on-chain PnL calculation prefers tx_cache confirmed deltas over pre-sign quote estimates.
	jupMint := "JUPyiwrYJFskUPiHa7hkeR8VUtAeFoSYbKedZNsDvCN"
	ledger := []custody.LedgerEntry{
		{
			ID:           "l1",
			WalletID:     "w1",
			Operation:    "jupiter.swap",
			Mint:         onchain.USDC,
			OutputMint:   jupMint,
			AmountRaw:    100_000_000,
			AmountHuman:  "100",
			QuotedOutRaw: 90_000_000, // quoted 90 JUP, but confirmed on-chain delta gave 100 JUP
			EstimatedUSD: 100.0,
			State:        custody.LedgerConfirmed,
			TxSignature:  "sig-confirmed-buy",
			CreatedAt:    1_700_000_100,
		},
		{
			ID:           "l-unconfirmed",
			WalletID:     "w1",
			Operation:    "jupiter.swap",
			Mint:         onchain.USDC,
			OutputMint:   jupMint,
			AmountRaw:    50_000_000,
			QuotedOutRaw: 50_000_000,
			EstimatedUSD: 50.0,
			State:        custody.LedgerBroadcast, // must be ignored in confirmed-only cost basis
			CreatedAt:    1_700_000_150,
		},
	}
	cached := []custody.OnchainTxRecord{
		{
			Signature: "sig-confirmed-buy",
			Status:    "confirmed",
			Direction: "swap",
			BlockTime: 1_700_000_101,
			TokenDeltas: []custody.OnchainTokenDelta{
				{Mint: onchain.USDC, Decimals: 6, DeltaHuman: "-100"},
				{Mint: jupMint, Decimals: 6, DeltaHuman: "100"},
			},
		},
	}
	if got := computeConfirmedSolanaMarkers(jupMint, "w1", 6, ledger, cached, 50); got.Count != 0 {
		t.Fatal("unscoped swap contributed to cost basis")
	}
	ledger[0].Cluster, cached[0].Cluster = "devnet", "devnet"
	markers := computeConfirmedSolanaMarkers(jupMint, "w1", 6, ledger, cached, 50)
	if !markers.ConfirmedOnly || markers.Count != 1 || markers.TotalBought != 100 || markers.CostBasisUSD != 1.0 {
		t.Fatalf("confirmed cost basis mismatch: %+v", markers)
	}

	// Wallet PnL HTTP endpoint in fixture mode.
	pnlResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/wallets/w1/pnl", "", token, "", "", "application/json")
	var pnlOut portfolio.WalletSolanaPnLResponse
	_ = json.NewDecoder(pnlResp.Body).Decode(&pnlOut)
	pnlResp.Body.Close()
	if pnlResp.StatusCode != 200 || !pnlOut.Fixture || len(pnlOut.Holdings) == 0 {
		t.Fatalf("wallet pnl failed: status=%d out=%+v", pnlResp.StatusCode, pnlOut)
	}

	// 3. Create 2 Solana wallets and verify POST /api/v1/wallets/batch/swap (dryRun + execute).
	cs, err := st.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w1, err := cs.CreateNativeWallet(t.Context(), "Fanout 1", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := cs.CreateNativeWallet(t.Context(), "Fanout 2", custody.RoleTrading, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	for _, wl := range []*custody.WalletPublic{&w1, &w2} {
		pol := wl.Policy
		pol.Operations = []string{"solana.nativeTransfer", "solana.splTransferChecked", "jupiter.swap"}
		pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, custody.SolanaJupiterV6Program}
		pol.AllowAnySwapToken = true
		pol.MaxDailyUSD = 5000
		pol.SOLCap.MaxPerTxRaw = 2_000_000_000
		pol.SOLCap.MaxDailyRaw = 5_000_000_000
		updated, uErr := cs.UpdatePolicy(t.Context(), wl.ID, pol, true, pol.PolicyHash, "owner")
		if uErr != nil {
			t.Fatal(uErr)
		}
		*wl = updated
	}

	// The fixture holds 250 USDC. Keep fixed amounts and percentage quotes on the same route.
	for _, tc := range []struct{ mode, amount, input, output, want string }{
		{"fixed", "0.25", onchain.SOL, onchain.USDC, "0.25"},
		{"percent", "", onchain.USDC, onchain.SOL, "0.725"},
	} {
		dryBody, _ := json.Marshal(walletsvc.BatchSwapRequest{
			WalletIDs:   []string{w1.ID, w2.ID},
			InputMint:   tc.input,
			OutputMint:  tc.output,
			AmountMode:  tc.mode,
			Percent:     0.29,
			AmountHuman: tc.amount,
			SlippageBps: 50,
			DryRun:      true,
		})
		dryResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/batch/swap", ts.URL, token, csrf, string(dryBody), "application/json")
		var dryOut walletsvc.BatchSwapResponse
		_ = json.NewDecoder(dryResp.Body).Decode(&dryOut)
		dryResp.Body.Close()
		if dryResp.StatusCode != 200 || dryOut.Quoted != 2 || dryOut.Failed != 0 || len(dryOut.Results) != 2 {
			t.Fatalf("batch/swap dryRun failed: status=%d out=%+v", dryResp.StatusCode, dryOut)
		}

		for _, result := range dryOut.Results {
			if result.AmountHuman != tc.want || result.ReviewID != "" {
				t.Fatalf("%s preview: %+v", tc.mode, result)
			}
		}
	}

	execBody, _ := json.Marshal(walletsvc.BatchSwapRequest{
		WalletIDs:   []string{w1.ID, w2.ID},
		InputMint:   onchain.SOL,
		OutputMint:  onchain.USDC,
		AmountMode:  "fixed",
		AmountHuman: "0.1",
		SlippageBps: 50,
		DryRun:      false,
	})
	execResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/wallets/batch/swap", ts.URL, token, csrf, string(execBody), "application/json")
	var execOut walletsvc.BatchSwapResponse
	_ = json.NewDecoder(execResp.Body).Decode(&execOut)
	execResp.Body.Close()
	if execResp.StatusCode != 200 || execOut.Executed != 2 || execOut.Failed != 0 {
		t.Fatalf("batch/swap execute failed: status=%d out=%+v", execResp.StatusCode, execOut)
	}

	// 4. Create + Cancel on-chain Jupiter Recurring DCA trigger.
	dcaBody, _ := json.Marshal(trade.CreateSolanaTriggerRequest{
		WalletID:        w1.ID,
		Kind:            trade.TriggerKindDCA,
		Engine:          trade.TriggerEngineOnchainJupRecurring,
		InputMint:       onchain.USDC,
		OutputMint:      onchain.SOL,
		AmountHuman:     "100",
		TotalSlices:     4,
		IntervalSeconds: 3600,
		MinPriceUSD:     100,
		MaxPriceUSD:     250,
	})
	dcaResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers", ts.URL, token, csrf, string(dcaBody), "application/json")
	var dcaOut trade.SolanaTrigger
	_ = json.NewDecoder(dcaResp.Body).Decode(&dcaOut)
	dcaResp.Body.Close()
	if dcaResp.StatusCode != 200 || dcaOut.Engine != trade.TriggerEngineOnchainJupRecurring || dcaOut.OnchainOrderPubkey == "" {
		t.Fatalf("create recurring DCA failed: status=%d out=%+v", dcaResp.StatusCode, dcaOut)
	}

	cancelResp := doV2JSONRequest(t, http.MethodPost, ts.URL+"/api/v1/trade/solana/triggers/"+dcaOut.ID+"/cancel", ts.URL, token, csrf, "{}", "application/json")
	var cancelOut trade.SolanaTrigger
	_ = json.NewDecoder(cancelResp.Body).Decode(&cancelOut)
	cancelResp.Body.Close()
	if cancelResp.StatusCode != 200 || cancelOut.Status != trade.TriggerStatusCancelled {
		t.Fatalf("cancel recurring DCA failed: status=%d out=%+v", cancelResp.StatusCode, cancelOut)
	}

	// 5. Data & APIs catalog includes rugcheck, goplus, finnhub, tradingeconomics, cryptopanic + DeleteCustomFeed works.
	dpResp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/data-plugins", "", token, "", "", "application/json")
	var dpOut dataplugins.DataPluginsResponse
	_ = json.NewDecoder(dpResp.Body).Decode(&dpOut)
	dpResp.Body.Close()
	if dpResp.StatusCode != 200 {
		t.Fatalf("GET data-plugins failed: %d", dpResp.StatusCode)
	}
	found := map[string]bool{}
	for _, p := range dpOut.Plugins {
		found[p.ID] = true
	}
	for _, want := range []string{"rugcheck", "goplus", "finnhub", "tradingeconomics", "cryptopanic"} {
		if !found[want] {
			t.Fatalf("missing expected Data & APIs plugin %q", want)
		}
	}

	// Ingest a custom feed then delete it via DELETE /api/v1/market/custom-feeds.
	mdSvc, err := st.marketDataService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mdSvc.IngestCustomCandles(t.Context(), marketdata.IngestCandlesRequest{
		Venue:    marketdata.VenueCustom,
		Symbol:   "TESTCSV",
		Interval: "1h",
		Candles: []marketdata.Candle{
			{Time: 1700000000, Open: 1, High: 2, Low: 0.9, Close: 1.5, Volume: 100},
		},
	}); err != nil {
		t.Fatal(err)
	}
	delResp := doV2JSONRequest(t, http.MethodDelete, ts.URL+"/api/v1/market/custom-feeds?venue=custom&symbol=TESTCSV&interval=1h", ts.URL, token, csrf, "", "application/json")
	delResp.Body.Close()
	if delResp.StatusCode != 200 {
		t.Fatalf("DELETE custom-feeds failed: status=%d", delResp.StatusCode)
	}
}
