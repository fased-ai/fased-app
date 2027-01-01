package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
		case strings.Contains(string(raw), `"getBalance"`):
			body = `{"jsonrpc":"2.0","id":1,"result":{"value":0}}`
		case strings.Contains(string(raw), `"getTokenAccountsByOwner"`):
			body = `{"jsonrpc":"2.0","id":1,"result":{"value":[]}}`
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
	activity := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/mining/sessions?cluster=devnet&entrySlot=2438", "", token, "", "")
	if activity.Code != http.StatusOK || !strings.Contains(activity.Body.String(), `"activity":[]`) {
		t.Errorf("missing empty wallet activity: %d", activity.Code)
	}
	badSlot := stage4Req(h, http.MethodGet, srv.URL, "/api/v1/mining/sessions?cluster=devnet&entrySlot=-1", "", token, "", "")
	if badSlot.Code != http.StatusBadRequest {
		t.Errorf("invalid activity slot accepted %d", badSlot.Code)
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
	// The route requires a completed sample. An offline store has no remote candles.
	db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(dir, "mining", "mining.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), "INSERT INTO mining_streak(round_slot,winning_range,code,move_bps,pool_sol,settled_at) VALUES (100,2,'C',0,1,1700000000)")
	if e := db.Close(); e != nil {
		t.Fatal(e)
	}
	if err != nil {
		t.Fatal(err)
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
			MaxPerTxRaw: 500_000_000,
			MaxDailyRaw: 1_000_000_000,
		},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 500_000_000,
			MaxDailySOLLamports:   1_000_000_000,
			AllowedStrategies:     []string{"wide", "center", "trend-up", "trend-down", "tails"},
			AutoClaim:             true,
		},
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	// A task must not trigger reconciliation for unrelated wallets.
	yOut, err := s.workflows().Run(ctx, tasks.Task{
		ID:          "tsk-yield-1",
		GoalDomain:  tasks.GoalMining,
		Attachments: tasks.TaskAttachments{StrategyID: "yield-sweep"},
	}, tasks.RunInput{TriggerSource: "schedule"})
	if err == nil || !strings.Contains(err.Error(), "explicit mining wallet") {
		t.Fatalf("unbound sweep accepted: out=%+v err=%v", yOut, err)
	}

	// 2. det-band adapts regime and idempotent per-slot guard skips duplicate commit on same round slot.
	detTask := tasks.Task{
		ID:               "tsk-det-1",
		GoalDomain:       tasks.GoalMining,
		ApprovalPolicy:   tasks.ApprovalAuto,
		Constraints:      tasks.TaskConstraints{MaxSpendLamports: 200_000_000},
		Attachments:      tasks.TaskAttachments{StrategyID: "det-band"},
		ExecutionBinding: tasks.ExecutionBinding{Cluster: "devnet", WalletHandle: "@wallet:" + w.ID},
	}
	d1, err := s.workflows().Run(ctx, detTask, tasks.RunInput{TriggerSource: "event:mining.round.opened"})
	if err != nil || d1.ActionTaken != "mining_auto_commit" {
		t.Fatalf("det-band first commit failed: out=%+v err=%v", d1, err)
	}
	d2, err := s.workflows().Run(ctx, detTask, tasks.RunInput{TriggerSource: "event:mining.round.opened"})
	if err != nil || d2.ActionTaken != "mining_slot_already_committed" {
		t.Fatalf("expected idempotent slot guard on duplicate run, got out=%+v err=%v", d2, err)
	}

	// A separate task cannot take the same wallet and round.
	duplicate := detTask
	duplicate.ID = "second-task"
	duplicate.Attachments = tasks.TaskAttachments{StrategyID: "wide", MiningMode: "fixed", MiningWeights: []uint16{2000, 2000, 2000, 2000, 2000}}
	duplicate.Constraints.MaxSpendLamports = 60000000
	// A rejected submission releases its slot only for a persisted task.
	// Without this record, the next policy check would be skipped as a duplicate.
	engine, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	duplicate.Name = "Fixed allocation policy check"
	duplicate, err = engine.Store().CreateTask(ctx, duplicate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.workflows().Run(ctx, duplicate, tasks.RunInput{TriggerSource: "schedule"}); err == nil || !strings.Contains(err.Error(), "already has") {
		t.Fatalf("second task not held: %v", err)
	}
	// 3. contrarian-ev selects the +EV bucket (>= 1.15x) from fixture crowd skew.
	other, err := cust.CreateNativeWallet(ctx, "Second Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	_, err = cust.UpdatePolicy(ctx, other.ID, w.Policy, true, other.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}
	cOut, err := s.workflows().Run(ctx, tasks.Task{
		ID:               "tsk-ev-1",
		GoalDomain:       tasks.GoalMining,
		ApprovalPolicy:   tasks.ApprovalAuto,
		Constraints:      tasks.TaskConstraints{MaxSpendLamports: 200_000_000},
		Attachments:      tasks.TaskAttachments{StrategyID: "contrarian-ev"},
		ExecutionBinding: tasks.ExecutionBinding{Cluster: "devnet", WalletHandle: "@wallet:" + other.ID},
	}, tasks.RunInput{TriggerSource: "schedule"})
	if err != nil || cOut.ActionTaken != "mining_auto_commit" || !strings.Contains(cOut.DecisionSummary, "Contrarian-EV selected bucket") {
		t.Fatalf("expected contrarian-ev commit on +EV bucket, got out=%+v err=%v", cOut, err)
	}
	third, err := cust.CreateNativeWallet(ctx, "Fixed Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cust.UpdatePolicy(ctx, third.ID, w.Policy, true, third.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	duplicate.ExecutionBinding.WalletHandle = third.Handle
	duplicate.Attachments.MiningWeights = []uint16{0, 2000, 6000, 2000, 0}
	if result, err := s.workflows().Run(ctx, duplicate, tasks.RunInput{TriggerSource: "schedule"}); err == nil || !strings.Contains(err.Error(), "custom") {
		t.Fatalf("expected custom allocation rejection, got action=%q err=%v", result.ActionTaken, err)
	}
	duplicate.Attachments.MiningWeights = []uint16{2000, 2000, 2000, 2000, 2000}
	out, err := s.workflows().Run(ctx, duplicate, tasks.RunInput{TriggerSource: "schedule"})
	if err != nil || out.ActionTaken != "mining_auto_commit" {
		t.Fatalf("fixed task retry: %v %s", err, out.ActionTaken)
	}
	eng, err := s.wenMiningEngine()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := eng.ListEntriesForCluster(ctx, "devnet", third.ID, 10)
	if err != nil || len(entries) != 5 {
		t.Fatalf("legs: %d %v", len(entries), err)
	}
	for _, leg := range entries {
		if leg.AmountSOL != 0.012 || leg.Kind != "commit" {
			t.Fatalf("leg: %s %.9f", leg.Kind, leg.AmountSOL)
		}
	}
}

func TestWENMiningResumeOnExternalSignerBinding(t *testing.T) {
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	socket := filepath.Join(t.TempDir(), "app.sock")
	srv.ConfigureCustodySocket(socket)
	if srv.Store.loadedWENMiningEngine() != nil {
		t.Fatal("fresh install must not initialize mining on signer binding")
	}
	// Model an existing workspace with an isolated signer and no browser client.
	if err := os.MkdirAll(filepath.Join(dir, "mining"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mining", "mining.sqlite"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	srv.ConfigureCustodySocket(socket)
	eng := srv.Store.loadedWENMiningEngine()
	if eng == nil {
		t.Fatal("existing mining workspace was skipped until a browser request")
	}
	if eng.IsMiningEnabled() || eng.IsSelfKeeperEnabled() {
		t.Fatal("attaching signer must not activate disabled mining")
	}
	srv.ConfigureCustodySocket(socket)
	if srv.Store.loadedWENMiningEngine() != eng {
		t.Fatal("binding twice replaced the mining engine")
	}
	if _, err := os.Stat(filepath.Join(dir, "signer-vault")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("external signer binding created an in-process vault")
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
	srv, err := start(t.Context(), dir, "127.0.0.1:0", "", nil, true)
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

	t.Run("passwordless sessions require explicit policy consent", func(t *testing.T) {
		act := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/lifecycle/activate", "{}", token, srv.URL, csrf)
		if act.Code != 200 {
			t.Fatal(act.Body.String())
		}
		eng, err := srv.Store.wenMiningEngine()
		if err != nil {
			t.Fatal(err)
		}
		current := eng.CurrentRound(t.Context(), "devnet").RoundSlot
		if current < 3 {
			t.Fatal("fixture round unavailable")
		}
		// Keep the schedule active across background sweeps while testing duplicate admission.
		slots := fmt.Sprintf("[%d,%d]", current+2, current+3)
		schedule := func(hash string, expected int) {
			t.Helper()
			in := `{"walletId":"sendable-miner","cluster":"devnet","mode":"auto","strategyId":"wide","selectedSlots":` + slots + `,"roundsCount":2,"perRoundSol":0.06,"depositSol":0.12,"sessionPolicyHash":"` + hash + `"}`
			res := stage4Req(h, http.MethodPost, srv.URL, "/api/v1/mining/sessions", in, token, srv.URL, csrf)
			if res.Code != expected {
				t.Fatalf("want %d, got %d %s", expected, res.Code, res.Body.String())
			}
		}
		schedule("", 403)
		schedule(updated.Policy.PolicyHash, 403)
		// Reproduce WalletLimitsTab's full-policy PUT, changing only the grant.
		policyURL := "/api/v1/wallets/" + updated.ID + "/policy"
		next := updated.Policy
		mining := *next.Mining
		mining.AllowPasswordlessSessions = true
		next.Mining = &mining
		raw, err := json.Marshal(map[string]any{"policy": next, "expectedPolicyHash": updated.Policy.PolicyHash, "confirmLoosen": true})
		if err != nil {
			t.Fatal(err)
		}
		opt := string(raw)
		challenge.BindingDigest = ""
		ch := stage4Req(h, http.MethodPut, srv.URL, policyURL, opt, token, srv.URL, csrf)
		if ch.Code != 403 || json.Unmarshal(ch.Body.Bytes(), &challenge) != nil || challenge.BindingDigest == "" {
			t.Fatalf("expected owner policy challenge: %d %s", ch.Code, ch.Body.String())
		}
		auth, _, err := h.issueStepUpTokenBound(token, "policy", updated.ID, challenge.BindingDigest, "")
		if err != nil {
			t.Fatal(err)
		}
		res := stage4ReqWithStepUp(h, http.MethodPut, srv.URL, policyURL, opt, token, srv.URL, csrf, auth)
		if res.Code != 200 {
			t.Fatal(res.Body.String())
		}
		approved, err := cust.GetWallet(t.Context(), updated.ID)
		if err != nil {
			t.Fatal(err)
		}
		schedule(updated.Policy.PolicyHash, 403)
		if approved.Policy.SOLCap != updated.Policy.SOLCap || approved.Policy.AutoConfirmManual != updated.Policy.AutoConfirmManual || !approved.Policy.Mining.AllowPasswordlessSessions {
			t.Fatal("grant did not preserve existing limits")
		}
		schedule(approved.Policy.PolicyHash, 201)
		if _, err := eng.TriggerSelfKeeperSweep(t.Context()); err != nil {
			t.Fatal(err)
		}
		schedule(approved.Policy.PolicyHash, 403)
		slots = fmt.Sprintf("[%d,%d]", current-2, current-1)
		schedule(approved.Policy.PolicyHash, 403)
	})
}

func TestInstalledMiningStartupWaitsForSigner(t *testing.T) {
	dir := fixtureDir(t)
	path := filepath.Join(dir, "mining", "mining.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	srv, err := PrepareInstalled(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close(context.Background())
	signerDir := t.TempDir()
	signer, err := custody.NewService(custody.Config{DataDir: signerDir, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer signer.Close()
	socket := filepath.Join(signerDir, "app.sock")
	peer, err := custody.StartSocketServerAt(signer, socket, os.Getuid(), 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close(context.Background())
	srv.ConfigureCustodySocket(socket)
	if srv.Store.loadedWENMiningEngine() != nil || srv.Store.loadedTasksEngine() != nil {
		t.Fatal("workers ran before signer configuration finished")
	}
	srv.StartBackground()
	eng := srv.Store.loadedWENMiningEngine()
	if eng == nil || srv.Store.loadedTasksEngine() == nil || srv.Store.Health().MiningStartupIssue != "" {
		t.Fatalf("unhealthy startup: %s", srv.Store.Health().MiningStartupIssue)
	}
	if err := eng.CheckAutomation(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "signer-vault")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created secondary in-process vault")
	}
	srv.StartBackground()
	if srv.Store.loadedWENMiningEngine() != eng {
		t.Fatal("duplicate keeper")
	}
}
