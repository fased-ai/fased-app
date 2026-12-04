package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func devnetRPCTestTransport() http.RoundTripper {
	return aiTestTransport(func(r *http.Request) (*http.Response, error) {
		var raw []byte
		if r.Body != nil {
			raw, _ = io.ReadAll(r.Body)
		}
		body := `{"jsonrpc":"2.0","id":1,"result":{"value":[null]}}`
		switch {
		case strings.Contains(string(raw), `"getGenesisHash"`):
			body = `{"jsonrpc":"2.0","id":1,"result":"` + custody.SolanaDevnetGenesis + `"}`
		case strings.Contains(string(raw), `"getSlot"`):
			body = `{"jsonrpc":"2.0","id":1,"result":12345}`
		case strings.Contains(string(raw), `"getLatestBlockhash"`):
			body = `{"jsonrpc":"2.0","id":1,"result":{"context":{"slot":12345},"value":{"blockhash":"` + onchain.WENMiningDevnetLedgerID + `","lastValidBlockHeight":12345}}}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})
}

func TestWENMiningMiningCoreRoutesAndMainnetGate(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	srv.Store.marketDataTransport = devnetRPCTestTransport()
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)
	csrf := csrfToken(token)

	if !slices.Contains(OptionalStateSQLitePaths(), "mining/mining.sqlite") {
		t.Fatalf("missing mining/mining.sqlite in OptionalStateSQLitePaths(): %v", OptionalStateSQLitePaths())
	}

	// 1. /api/v1/mining/status returns dormant inactive lifecycle + Devnet telemetry + mainnetEnabled=false.
	stResp := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/mining/status?cluster=devnet", "", token, "", "")
	if stResp.Code != http.StatusOK || !strings.Contains(stResp.Body.String(), `"mainnetEnabled":false`) || !strings.Contains(stResp.Body.String(), `"trend-up"`) || !strings.Contains(stResp.Body.String(), `"stage":"inactive"`) {
		t.Fatalf("GET /api/v1/mining/status failed (%d): %s", stResp.Code, stResp.Body.String())
	}

	// Activate Stage 1 before creating Devnet sessions.
	actResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/lifecycle/activate", `{}`, token, srv.URL, csrf)
	if actResp.Code != http.StatusOK || !strings.Contains(actResp.Body.String(), `"stage":"pricing_only"`) {
		t.Fatalf("POST /api/v1/mining/lifecycle/activate failed (%d): %s", actResp.Code, actResp.Body.String())
	}

	// 2. /api/v1/mining/preview flags mainnetBlocked=true for mainnet-beta.
	prevMain := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/preview", `{"cluster":"mainnet-beta","amountSol":0.05,"strategyId":"wide"}`, token, srv.URL, csrf)
	if prevMain.Code != http.StatusOK || !strings.Contains(prevMain.Body.String(), `"mainnetBlocked":true`) {
		t.Fatalf("expected mainnetBlocked preview, got %d: %s", prevMain.Code, prevMain.Body.String())
	}

	// 3. Session creation blocked on mainnet-beta (403) and succeeds on devnet (201).
	sessMain := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/sessions", `{"cluster":"mainnet-beta","strategyId":"wide","mode":"manual","perRoundSol":0.02}`, token, srv.URL, csrf)
	if sessMain.Code != http.StatusForbidden {
		t.Fatalf("expected 403 mainnet session denial, got %d: %s", sessMain.Code, sessMain.Body.String())
	}
	sessDev := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/sessions", `{"cluster":"devnet","strategyId":"center","mode":"semi_auto","perRoundSol":0.02}`, token, srv.URL, csrf)
	if sessDev.Code != http.StatusCreated || !strings.Contains(sessDev.Body.String(), `"strategyId":"center"`) {
		t.Fatalf("expected 201 devnet session, got %d: %s", sessDev.Code, sessDev.Body.String())
	}

	// 4. Candles, protocol-stats, leaderboard, portfolio, staking & saved strategies endpoints.
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/v1/mining/candles?interval=10m&limit=30", `"interval":"10m"`},
		{"/api/v1/mining/protocol-stats?cluster=devnet", `"maxSupplySat":30000000`},
		{"/api/v1/mining/leaderboard?cluster=devnet&window=24h", `"window":"24h"`},
		{"/api/v1/mining/portfolio?cluster=devnet", `"cluster":"devnet"`},
		{"/api/v1/mining/staking?cluster=devnet", `"minStakeSat":1`},
		{"/api/v1/mining/strategies", `"presets"`},
		{"/api/v1/mining/manifest", `"devnetProgramId"`},
		{"/api/v1/mining/self-keeper", `"cluster":"devnet"`},
	} {
		resp := stage4Req(h, http.MethodGet, srv.URL, tc.path, "", token, "", "")
		if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), tc.want) {
			t.Fatalf("GET %s failed (%d): %s", tc.path, resp.Code, resp.Body.String())
		}
	}
	sweepResp := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/self-keeper/sweep", "{}", token, srv.URL, csrf)
	if sweepResp.Code != http.StatusOK || !strings.Contains(sweepResp.Body.String(), `"lastSweepSummary"`) {
		t.Fatalf("POST /api/v1/mining/self-keeper/sweep failed (%d): %s", sweepResp.Code, sweepResp.Body.String())
	}

	saveStrat := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/strategies", `{"name":"Custom Wing","bucketsBps":[1500,2000,3000,2000,1500]}`, token, srv.URL, csrf)
	if saveStrat.Code != http.StatusCreated || !strings.Contains(saveStrat.Body.String(), `"Custom Wing"`) {
		t.Fatalf("POST /api/v1/mining/strategies failed (%d): %s", saveStrat.Code, saveStrat.Body.String())
	}
	simStrat := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/strategies/simulate", `{"bucketsBps":[1500,2000,3000,2000,1500],"perRoundSol":0.05,"limit":24}`, token, srv.URL, csrf)
	var simOut struct {
		Rounds   int   `json:"rounds"`
		Outcomes []any `json:"outcomes"`
	}
	if simStrat.Code != http.StatusOK || json.Unmarshal(simStrat.Body.Bytes(), &simOut) != nil || simOut.Rounds <= 0 || len(simOut.Outcomes) != simOut.Rounds {
		t.Fatalf("POST /api/v1/mining/strategies/simulate failed (%d): %s", simStrat.Code, simStrat.Body.String())
	}

	// 5. Stream WS topics "mining" and "mining:price" parse cleanly.
	if p, err := parseStreamTopic("mining"); err != nil || p.kind != "mining" {
		t.Fatalf("parseStreamTopic(mining) failed: %+v err=%v", p, err)
	}
	if p, err := parseStreamTopic("mining:price"); err != nil || p.kind != "mining:price" {
		t.Fatalf("parseStreamTopic(mining:price) failed: %+v err=%v", p, err)
	}

	// 6. Unbound policy update fails closed with 403 step_up_required/owner_password_required when loosening policy.
	crW := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/create", `{"name":"Test Miner","role":"mining","rpcUrl":"https://api.devnet.solana.com"}`, token, srv.URL, csrf)
	if crW.Code == http.StatusOK || crW.Code == http.StatusCreated {
		polNoStep := stage4Req(h, http.MethodPut, srv.URL, "/api/v1/mining/policy", `{"walletId":"test-miner","confirmLoosen":true,"maxPerTxLamports":"50000000","maxDailyLamports":"150000000","mining":{"cluster":"devnet"}}`, token, srv.URL, csrf)
		if polNoStep.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on policy update without owner step-up, got %d: %s", polNoStep.Code, polNoStep.Body.String())
		}
	}
}

func TestGoalMiningStrategiesAndIdempotentSlotGuard(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := fixtureStore(t)

	cust, err := s.custodyBackend()
	if err != nil || cust == nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	w, err := cust.CreateNativeWallet(ctx, "Task Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	w, err = cust.UpdatePolicy(ctx, w.ID, custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50.0,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap: custody.AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 50_000_000,
			MaxDailyRaw: 200_000_000,
		},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   200_000_000,
			AllowedStrategies:     []string{"wide", "center", "trend-up", "trend-down", "tails"},
			AutoClaim:             true,
		},
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// 1. yield-sweep executes Self-Keeper sweep cleanly.
	yOut, err := s.runTaskDomain(ctx, tasks.Task{
		ID:          "tsk-yield-1",
		GoalDomain:  tasks.GoalMining,
		Attachments: tasks.TaskAttachments{StrategyID: "yield-sweep"},
	}, tasks.RunInput{TriggerSource: "schedule"})
	if err != nil || yOut.ActionTaken != "mining_yield_sweep" {
		t.Fatalf("yield-sweep failed: out=%+v err=%v", yOut, err)
	}

	// 2. det-band adapts regime and idempotent per-slot guard skips duplicate commit on same round slot.
	detTask := tasks.Task{
		ID:               "tsk-det-1",
		GoalDomain:       tasks.GoalMining,
		ApprovalPolicy:   tasks.ApprovalAuto,
		Attachments:      tasks.TaskAttachments{StrategyID: "det-band"},
		ExecutionBinding: tasks.ExecutionBinding{Cluster: "devnet", WalletHandle: "@wallet:" + w.ID},
	}
	d1, err := s.runTaskDomain(ctx, detTask, tasks.RunInput{TriggerSource: "event:mining.round.opened"})
	if err != nil || d1.ActionTaken != "mining_auto_commit" {
		t.Fatalf("det-band first commit failed: out=%+v err=%v", d1, err)
	}
	d2, err := s.runTaskDomain(ctx, detTask, tasks.RunInput{TriggerSource: "event:mining.round.opened"})
	if err != nil || d2.ActionTaken != "mining_slot_already_committed" {
		t.Fatalf("expected idempotent slot guard on duplicate run, got out=%+v err=%v", d2, err)
	}

	// 3. contrarian-ev selects the +EV bucket (>= 1.15x) from fixture crowd skew.
	cOut, err := s.runTaskDomain(ctx, tasks.Task{
		ID:               "tsk-ev-1",
		GoalDomain:       tasks.GoalMining,
		ApprovalPolicy:   tasks.ApprovalAuto,
		Attachments:      tasks.TaskAttachments{StrategyID: "contrarian-ev"},
		ExecutionBinding: tasks.ExecutionBinding{Cluster: "devnet", WalletHandle: "@wallet:" + w.ID},
	}, tasks.RunInput{TriggerSource: "schedule"})
	if err != nil || cOut.ActionTaken != "mining_auto_commit" || !strings.Contains(cOut.DecisionSummary, "Contrarian-EV selected bucket") {
		t.Fatalf("expected contrarian-ev commit on +EV bucket, got out=%+v err=%v", cOut, err)
	}
}

func TestWENMiningSelfKeeperDefersCustodyVaultInitOnEmptyStore(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	srv.Store.marketDataTransport = devnetRPCTestTransport()
	vaultPath := filepath.Join(dir, "signer-vault", "custody.sqlite")
	if _, statErr := os.Stat(vaultPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected empty Start not to create %s eagerly, got err=%v", vaultPath, statErr)
	}
	if srv.Store.hasNativeSigningWallet(t.Context()) {
		t.Fatal("expected hasNativeSigningWallet=false on empty store before wallet creation")
	}
	cust, cErr := srv.Store.custodyBackend()
	if cErr != nil || cust == nil {
		t.Fatalf("custodyBackend failed: %v", cErr)
	}
	w, wErr := cust.CreateNativeWallet(t.Context(), "Keeper Deferred", custody.RoleMining, "https://api.devnet.solana.com")
	if wErr != nil {
		t.Fatal(wErr)
	}
	w, pErr := cust.UpdatePolicy(t.Context(), w.ID, custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetQAProgramID},
		SOLCap:            custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 50_000_000, MaxDailyRaw: 200_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetQAProgramID,
			LedgerID:              onchain.WENMiningDevnetQALedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetQAELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   200_000_000,
		},
	}, true, w.Policy.PolicyHash, "owner")
	if pErr != nil {
		t.Fatal(pErr)
	}
	srv.Store.startWENMiningSelfKeeper(t.Context())
	eng, eErr := srv.Store.wenMiningEngine()
	if eErr != nil || eng == nil {
		t.Fatalf("wenMiningEngine failed: %v", eErr)
	}
	if sk := eng.SelfKeeperStatus(t.Context()); sk.Running {
		t.Fatalf("expected SelfKeeper dormant before explicit activation, got %+v", sk)
	}
	if _, aErr := eng.ActivateMining(t.Context()); aErr != nil {
		t.Fatalf("ActivateMining: %v", aErr)
	}
	if _, tErr := eng.SetSelfKeeperEnabled(t.Context(), true); tErr != nil {
		t.Fatalf("SetSelfKeeperEnabled: %v", tErr)
	}
	if sk := eng.SelfKeeperStatus(t.Context()); !sk.Running {
		t.Fatalf("expected SelfKeeper Running=true once activated & bound, got %+v", sk)
	}
}

func TestWENMiningPolicyAllowsOwnerSOLAndTokenTransfers(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())

	srv.Store.marketDataTransport = devnetRPCTestTransport()
	token := claimFixture(t, srv.Store)
	h := srv.HTTP.Handler.(*HTTPHandler)
	csrf := csrfToken(token)

	crW := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/wallets/create", `{"name":"Sendable Miner","role":"mining","rpcUrl":"https://api.devnet.solana.com"}`, token, srv.URL, csrf)
	if crW.Code != http.StatusOK && crW.Code != http.StatusCreated {
		t.Fatalf("create mining wallet failed: %d %s", crW.Code, crW.Body.String())
	}

	cust, err := srv.Store.custodyBackend()
	if err != nil || cust == nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	cur, err := cust.GetWallet(t.Context(), "sendable-miner")
	if err != nil {
		t.Fatalf("GetWallet: %v", err)
	}
	body := `{"walletId":"sendable-miner","approvalMode":"bounded_auto","autoApproveMaxUsd":250,"autoConfirmManual":true,"maxPerTxLamports":"500000000","maxDailyLamports":"5000000000","confirmLoosen":true,"expectedPolicyHash":"` + cur.Policy.PolicyHash + `","mining":{"cluster":"devnet","maxSolPerRoundLamports":"500000000","maxDailySolLamports":"5000000000","autoClaim":true}}`
	chW := stage4Req(h, http.MethodPut, srv.URL, "/api/v1/mining/policy", body, token, srv.URL, csrf)
	if chW.Code != http.StatusForbidden {
		t.Fatalf("expected initial 403 step-up challenge, got %d %s", chW.Code, chW.Body.String())
	}
	var challenge struct {
		BindingDigest string `json:"bindingDigest"`
	}
	if err := json.Unmarshal(chW.Body.Bytes(), &challenge); err != nil || challenge.BindingDigest == "" {
		t.Fatalf("expected bindingDigest in challenge, got %s", chW.Body.String())
	}
	stepTok, _, err := h.issueStepUpTokenBound(token, "policy", "sendable-miner", challenge.BindingDigest, "")
	if err != nil {
		t.Fatalf("issueStepUpTokenBound: %v", err)
	}
	polW := stage4ReqWithStepUp(h, http.MethodPut, srv.URL, "/api/v1/mining/policy", body, token, srv.URL, csrf, stepTok)
	if polW.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/mining/policy failed: %d %s", polW.Code, polW.Body.String())
	}

	updated, err := cust.GetWallet(t.Context(), "sendable-miner")
	if err != nil {
		t.Fatalf("GetWallet after update: %v", err)
	}
	for _, op := range []string{"mining.wen.commit", "solana.nativeTransfer", "solana.splTransferChecked"} {
		if !slices.Contains(updated.Policy.Operations, op) {
			t.Fatalf("expected operation %q enabled on mining wallet, got %v", op, updated.Policy.Operations)
		}
	}
	if !slices.Contains(updated.Policy.Programs, custody.SolanaToken2022) {
		t.Fatalf("expected Token-2022 program enabled on mining wallet, got %v", updated.Policy.Programs)
	}
	if !updated.Policy.AutoConfirmManual || updated.Policy.ApprovalMode != custody.ApprovalBoundedAuto {
		t.Fatalf("expected bounded_auto + AutoConfirmManual, got mode=%s autoConfirm=%v", updated.Policy.ApprovalMode, updated.Policy.AutoConfirmManual)
	}

	// Verify /api/v1/mining/close-nonce route is wired (400 validation + 200 dryRunPreview review, never 404).
	cnBad := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/close-nonce", `{"cluster":"devnet","roundSlot":10,"nonce":5}`, token, srv.URL, csrf)
	if cnBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing walletId for close-nonce, got %d: %s", cnBad.Code, cnBad.Body.String())
	}
	cnDry := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/close-nonce", `{"cluster":"devnet","walletId":"sendable-miner","roundSlot":10,"nonce":5,"dryRunPreview":true}`, token, srv.URL, csrf)
	if cnDry.Code != http.StatusOK || !strings.Contains(cnDry.Body.String(), `"review"`) {
		t.Fatalf("expected 200 dryRunPreview review from POST /api/v1/mining/close-nonce, got %d: %s", cnDry.Code, cnDry.Body.String())
	}
}
