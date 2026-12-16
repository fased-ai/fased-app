package core

import (
	"context"
	"encoding/json"
	"github.com/fased-ai/fased-app/internal/wenmining"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestMiningSprint2AHTTPAutonomousBypassRejectedAndClaimAllStepUp(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := start(t.Context(), dir, "127.0.0.1:0", "", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)
	csrf := csrfToken(token)

	// Create two Devnet RoleMining wallets in manual_review mode.
	cust, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w1, err := cust.CreateNativeWallet(t.Context(), "Miner One", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	w2, err := cust.CreateNativeWallet(t.Context(), "Miner Two", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	makePol := func() custody.WalletPolicy {
		return custody.WalletPolicy{
			Role:         custody.RoleMining,
			ApprovalMode: custody.ApprovalManualReview,
			Operations:   custody.AllMiningOperations(),
			Programs:     []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetQAProgramID},
			SOLCap:       custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 100_000_000, MaxDailyRaw: 500_000_000},
			Mining: &custody.MiningPolicy{
				Cluster:               "devnet",
				ProgramID:             onchain.WENMiningDevnetQAProgramID,
				LedgerID:              onchain.WENMiningDevnetQALedgerID,
				ExpectedELFSHA256:     onchain.WENMiningDevnetQAELFSHA256,
				MaxSOLPerRoundLamport: 100_000_000,
				MaxDailySOLLamports:   500_000_000,
			},
		}
	}
	w1, err = cust.UpdatePolicy(t.Context(), w1.ID, makePol(), true, w1.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	_, err = cust.UpdatePolicy(t.Context(), w2.ID, makePol(), true, w2.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// Keep the funding check and owner challenge independent of public RPC,
	// round timing and the balance of a random Devnet address.
	s := srv.Store
	m, err := wenmining.NewEngine(wenmining.Config{DataDir: s.dir, Custody: cust, KEKSource: s.taskSecretSource(), FixtureMode: true, RequireActivation: true, DefaultDevnetProfile: wenmining.DevnetProfileQA, Now: func() time.Time { return time.Unix(1800000545, 0) }, FixtureFunding: func(id string) wenmining.FundingQuote {
		q := wenmining.FundingQuote{Rent: 6509600, Fees: 30000}
		if id == w1.ID {
			q.Balance = 30000000
		}
		return q
	}})
	if err != nil {
		t.Fatal(err)
	}
	wenMiningMu.Lock()
	wenMiningEngines[s] = m
	wenMiningMu.Unlock()

	// Stage 0 sovereign lifecycle guard: /commit before activating mining is rejected cleanly.
	unactivatedCommit := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/commit",
		`{"walletId":"`+w1.ID+`","cluster":"devnet","amountSol":0.02,"strategyId":"wide","autonomous":true}`,
		token, srv.URL, csrf)
	if unactivatedCommit.Code == http.StatusOK || !strings.Contains(unactivatedCommit.Body.String(), "activate mining before submitting commits") {
		t.Fatalf("expected Stage 0 activation gate on /commit before activate, got (%d): %s", unactivatedCommit.Code, unactivatedCommit.Body.String())
	}
	actResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/lifecycle/activate", `{}`, token, srv.URL, csrf)
	if actResp.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/mining/lifecycle/activate failed (%d): %s", actResp.Code, actResp.Body.String())
	}

	// P0 #1: Sending "autonomous": true over HTTP MUST NOT bypass owner step-up on /commit, /claim, or /claim-all!
	commitBypass := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/commit",
		`{"walletId":"`+w1.ID+`","cluster":"devnet","amountSol":0.02,"strategyId":"wide","autonomous":true}`,
		token, srv.URL, csrf)
	if commitBypass.Code != http.StatusForbidden || !strings.Contains(commitBypass.Body.String(), "step_up_required") {
		t.Fatalf("funded manual commit must require approval, got %d %s", commitBypass.Code, commitBypass.Body.String())
	}
	short := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/commit", `{"walletId":"`+w2.ID+`","cluster":"devnet","amountSol":0.02,"strategyId":"wide","autonomous":true}`, token, srv.URL, csrf)
	if short.Code != http.StatusBadRequest || !strings.Contains(short.Body.String(), "mining funding check: need") {
		t.Fatalf("expected funding rejection: %d %s", short.Code, short.Body.String())
	}

	// A client cannot opt into autonomous claims.
	claimBypass := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/claim",
		`{"walletId":"`+w1.ID+`","cluster":"devnet","asset":"sol","roundSlot":1,"shardId":0,"page":0,"entryRow":0,"autonomous":true}`,
		token, srv.URL, csrf)
	if claimBypass.Code == http.StatusOK {
		t.Fatalf("autonomous=true on /claim MUST NEVER succeed without step-up, got (200): %s", claimBypass.Body.String())
	}
	if claimBypass.Code != http.StatusForbidden || !strings.Contains(claimBypass.Body.String(), "step_up_required") {
		t.Fatalf("expected step_up_required blocking autonomous=true on /claim, got (%d): %s", claimBypass.Code, claimBypass.Body.String())
	}

	claimAllBypass := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/claim-all",
		`{"walletId":"`+w1.ID+`","cluster":"devnet","autonomous":true}`,
		token, srv.URL, csrf)
	if claimAllBypass.Code != http.StatusForbidden || !strings.Contains(claimAllBypass.Body.String(), "step_up_required") {
		t.Fatalf("expected step_up_required blocking /claim-all without step-up, got (%d): %s", claimAllBypass.Code, claimAllBypass.Body.String())
	}

	// Mint a wallet-scoped "mining-claim-all" step-up token for w1.
	suResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/auth/step-up",
		`{"password":"`+testPassword+`","action":"mining-claim-all","walletId":"`+w1.ID+`"}`,
		token, srv.URL, csrf)
	if suResp.Code != http.StatusOK {
		t.Fatalf("mint mining-claim-all step-up failed (%d): %s", suResp.Code, suResp.Body.String())
	}
	var suParsed struct {
		StepUpToken string `json:"stepUpToken"`
	}
	if err := json.Unmarshal(suResp.Body.Bytes(), &suParsed); err != nil || suParsed.StepUpToken == "" {
		t.Fatalf("missing stepUpToken: %s", suResp.Body.String())
	}

	// Reusing w1's mining-claim-all token on w2 MUST be rejected!
	recW2 := stage4ReqWithStepUp(h, http.MethodPost, srv.URL, "/api/v1/mining/claim-all",
		`{"walletId":"`+w2.ID+`","cluster":"devnet"}`, token, srv.URL, csrf, suParsed.StepUpToken)
	if recW2.Code != http.StatusForbidden || !strings.Contains(recW2.Body.String(), "step_up_required") {
		t.Fatalf("expected cross-wallet mining-claim-all token reuse to be rejected with step_up_required, got (%d): %s", recW2.Code, recW2.Body.String())
	}

	// Using w1's mining-claim-all token on w1 MUST succeed!
	recW1 := stage4ReqWithStepUp(h, http.MethodPost, srv.URL, "/api/v1/mining/claim-all",
		`{"walletId":"`+w1.ID+`","cluster":"devnet"}`, token, srv.URL, csrf, suParsed.StepUpToken)
	if recW1.Code != http.StatusOK {
		t.Fatalf("expected valid mining-claim-all token on w1 to succeed, got (%d): %s", recW1.Code, recW1.Body.String())
	}

	// Verify Sprint 2A new routes: /wallet-ledger, /journal-notes, /pipeline/backtest, /fcod-staking/state.
	putNote := stage4Req(h, http.MethodPut, srv.URL, "/api/v1/mining/journal-notes",
		`{"cluster":"devnet","walletId":"`+w1.ID+`","roundSlot":42,"note":"Clean squeeze breakout","tags":["Squeeze","NY Open"]}`,
		token, srv.URL, csrf)
	if putNote.Code != http.StatusOK || !strings.Contains(putNote.Body.String(), `"Clean squeeze breakout"`) {
		t.Fatalf("PUT /journal-notes failed (%d): %s", putNote.Code, putNote.Body.String())
	}
	getNotes := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/mining/journal-notes?cluster=devnet&walletId="+w1.ID, "", token, "", "")
	if getNotes.Code != http.StatusOK || !strings.Contains(getNotes.Body.String(), `"Clean squeeze breakout"`) {
		t.Fatalf("GET /journal-notes failed (%d): %s", getNotes.Code, getNotes.Body.String())
	}
	getLedger := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/mining/wallet-ledger?cluster=devnet&walletId="+w1.ID, "", token, "", "")
	if getLedger.Code != http.StatusOK || !strings.Contains(getLedger.Body.String(), `"rounds"`) {
		t.Fatalf("GET /wallet-ledger failed (%d): %s", getLedger.Code, getLedger.Body.String())
	}
	postBT := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/pipeline/backtest",
		`{"cluster":"devnet","limit":48,"pipeline":{"id":"bt1","name":"Test","schedule":{"durationHours":4,"everyN":1,"sessionWindow":"all"},"indicators":{"emaCross":true,"rsi14":true},"thresholds":{"combinator":"or","rsiHigh":60,"rsiLow":40,"atrHighBps":50},"rules":{"squeeze":"center","highVol":"wide","bullish":"trendUp","bearish":"trendDown","neutral":"center"},"sizing":{"perRoundSol":0.05}}}`,
		token, srv.URL, csrf)
	if postBT.Code != http.StatusOK || !strings.Contains(postBT.Body.String(), `"roundsEvaluated"`) {
		t.Fatalf("POST /pipeline/backtest failed (%d): %s", postBT.Code, postBT.Body.String())
	}
	getFcod := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/mining/fcod-staking/state?cluster=devnet&walletId="+w1.ID, "", token, "", "")
	if getFcod.Code != http.StatusOK || (!strings.Contains(getFcod.Body.String(), `"mode":"live"`) && !strings.Contains(getFcod.Body.String(), `"mode":"preview"`)) {
		t.Fatalf("GET /fcod-staking/state failed (%d): %s", getFcod.Code, getFcod.Body.String())
	}
}
