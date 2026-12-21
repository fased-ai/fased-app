package core

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func TestWave3MCPExposesAllWENMiningReadTools(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	srv, err := Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve() }()
	t.Cleanup(func() {
		cCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Close(cCtx)
		<-serveDone
	})

	expected := []string{
		"wen_mining_status",
		"wen_mining_round",
		"wen_mining_oracle_status",
		"wen_mining_portfolio",
		"wen_mining_preview",
		"wen_mining_simulate",
	}
	defs := agents.ToolDefinitions(t.Context(), agentV2ToolSpecs())
	seen := make(map[string]bool, len(defs))
	for _, d := range defs {
		if name, _ := d["name"].(string); name != "" {
			seen[name] = true
		}
	}
	for _, name := range expected {
		if !seen[name] {
			t.Fatalf("expected mcpToolDefinitions() to include %q", name)
		}
	}

	rawTok, _, err := srv.Store.Tokens.CreateMCPTokenWithPlan(t.Context(), "Wave3 Reader", 24*time.Hour, []string{"read"}, "free", 50)
	if err != nil {
		t.Fatalf("CreateMCPTokenWithPlan: %v", err)
	}

	listResp := doV2JSONRequest(t, http.MethodPost, srv.URL+"/api/v1/mcp", "", rawTok, "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "application/json")
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("tools/list HTTP %d", listResp.StatusCode)
	}
	var listRPC struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listRPC); err != nil {
		listResp.Body.Close()
		t.Fatalf("decode tools/list: %v", err)
	}
	listResp.Body.Close()
	listed := make(map[string]bool, len(listRPC.Result.Tools))
	for _, tool := range listRPC.Result.Tools {
		listed[tool.Name] = true
	}
	for _, name := range expected {
		if !listed[name] {
			t.Fatalf("tools/list missing %q", name)
		}
	}

	toolArgs := map[string]string{
		"wen_mining_status":        `{"cluster":"devnet"}`,
		"wen_mining_round":         `{"cluster":"devnet"}`,
		"wen_mining_oracle_status": `{"cluster":"devnet"}`,
		"wen_mining_portfolio":     `{"cluster":"devnet"}`,
		"wen_mining_preview":       `{"cluster":"devnet","amountSol":0.25,"presetId":"center"}`,
		"wen_mining_simulate":      `{"presetId":"tails","perRoundSol":0.1,"limit":12}`,
	}
	for i, name := range expected {
		body := `{"jsonrpc":"2.0","id":` + string(rune('2'+i)) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + toolArgs[name] + `}}`
		callResp := doV2JSONRequest(t, http.MethodPost, srv.URL+"/api/v1/mcp", "", rawTok, "", body, "application/json")
		if callResp.StatusCode != http.StatusOK {
			callResp.Body.Close()
			t.Fatalf("tools/call %s HTTP %d", name, callResp.StatusCode)
		}
		var callRPC struct {
			Error  any `json:"error"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.NewDecoder(callResp.Body).Decode(&callRPC); err != nil {
			callResp.Body.Close()
			t.Fatalf("decode tools/call %s: %v", name, err)
		}
		callResp.Body.Close()
		if callRPC.Error != nil || callRPC.Result.IsError || len(callRPC.Result.Content) == 0 || strings.TrimSpace(callRPC.Result.Content[0].Text) == "" {
			t.Fatalf("unexpected tools/call %s response: %+v", name, callRPC)
		}
	}
}

func TestWave3BuiltInMiningSkillsAndTemplatesIntegrity(t *testing.T) {
	t.Parallel()

	hasMinerPersona := false
	for _, p := range tasks.BuiltInPersonas() {
		if p.ID == "miner" {
			hasMinerPersona = true
			break
		}
	}
	if !hasMinerPersona {
		t.Fatal("expected built-in 'miner' persona in BuiltInPersonas()")
	}

	miningSkills := 0
	for _, sk := range tasks.BuiltInSkills() {
		if sk.GoalDomain != tasks.GoalMining {
			continue
		}
		miningSkills++
		for _, toolName := range sk.AllowedTools {
			if strings.HasPrefix(toolName, "wen.") {
				t.Fatalf("skill %s still references removed tool %q", sk.ID, toolName)
			}
			if _, ok := lookupAgentV2Tool(toolName); !ok {
				t.Fatalf("skill %s references unregistered tool %q", sk.ID, toolName)
			}
		}
	}
	if miningSkills == 0 {
		t.Fatal("expected built-in GoalMining skills")
	}

	var detBandTpl *tasks.TaskTemplate
	for _, tpl := range tasks.BuiltInTemplates() {
		tplCopy := tpl
		if tpl.ID == "tpl-det-band-miner" {
			detBandTpl = &tplCopy
			break
		}
	}
	if detBandTpl == nil {
		t.Fatal("missing tpl-det-band-miner template")
	}
	if detBandTpl.DefaultTask.Attachments.StrategyID != "det-band" {
		t.Fatalf("expected tpl-det-band-miner StrategyID='det-band', got %q", detBandTpl.DefaultTask.Attachments.StrategyID)
	}
}

func TestWave3MiningVaultSweepExecutesCustodySweep(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	dir := fixtureDir(t)
	srv, err := Start(ctx, dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Close(cCtx)
	})
	srv.Store.providerFixture = true

	svc, err := srv.Store.custodyBackend()
	if err != nil {
		t.Fatalf("custodyBackend: %v", err)
	}
	wVault, err := svc.CreateNativeWallet(ctx, "Vault Cold", custody.RoleVault, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(vault): %v", err)
	}
	wMine, err := svc.CreateNativeWallet(ctx, "Miner Sweep", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet(mining): %v", err)
	}
	mPol := wMine.Policy
	mPol.ApprovalMode = custody.ApprovalBoundedAuto
	mPol.Operations = append(custody.AllMiningOperations(), "solana.nativeTransfer", "solana.splTransferChecked")
	mPol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID}
	mPol.Destinations = []string{wVault.PublicKey}
	mPol.SOLCap = custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 2_000_000_000, MaxDailyRaw: 5_000_000_000}
	mPol.Mining = &custody.MiningPolicy{
		Cluster:               "devnet",
		ProgramID:             onchain.WENMiningDevnetProgramID,
		LedgerID:              onchain.WENMiningDevnetLedgerID,
		ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
		MaxSOLPerRoundLamport: 50_000_000,
		MaxDailySOLLamports:   200_000_000,
		AutoClaim:             true,
	}
	mPol.Sweep = &custody.SweepPolicy{
		Enabled:              true,
		Destination:          wVault.Handle,
		TriggerAboveLamports: 1_000_000_000,
		KeepReserveLamports:  500_000_000,
		SweepPercent:         50,
	}
	wMine, err = svc.UpdatePolicy(ctx, wMine.ID, mPol, true, wMine.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy(mining): %v", err)
	}

	// 1. Manual approval previews custody vault sweep without moving funds.
	manualOut, err := srv.Store.workflows().Run(ctx, tasks.Task{
		ID:             "tsk-mine-sweep-manual",
		TemplateID:     "tpl-mining-vault-sweep",
		Name:           "Mining Vault Sweep Preview",
		GoalDomain:     tasks.GoalMining,
		ApprovalPolicy: tasks.ApprovalManual,
		ExecutionBinding: tasks.ExecutionBinding{
			Cluster:      "devnet",
			WalletHandle: wMine.Handle,
		},
		Attachments: tasks.TaskAttachments{StrategyID: "yield-sweep"},
	}, tasks.RunInput{TriggerSource: "schedule"})
	if err != nil || manualOut.ActionTaken != "mining_yield_sweep" {
		t.Fatalf("expected mining_yield_sweep on manual sweep, got out=%+v err=%v", manualOut, err)
	}
	var manualPayload struct {
		VaultSweep tasks.RunOutput `json:"vaultSweep"`
	}
	if err := json.Unmarshal([]byte(manualOut.ResultJSON), &manualPayload); err != nil {
		t.Fatalf("unmarshal manual ResultJSON: %v (%s)", err, manualOut.ResultJSON)
	}
	if manualPayload.VaultSweep.ActionTaken != "wallet_auto_sweep_preview" {
		t.Fatalf("expected vaultSweep.actionTaken=wallet_auto_sweep_preview, got %+v", manualPayload.VaultSweep)
	}

	// 2. Auto approval executes the bound wallet’s custody sweep only.
	autoOut, err := srv.Store.workflows().Run(ctx, tasks.Task{
		ID:             "tsk-mine-sweep-auto",
		TemplateID:     "tpl-mining-vault-sweep",
		Name:           "Mining Vault Sweep Auto",
		GoalDomain:     tasks.GoalMining,
		ApprovalPolicy: tasks.ApprovalAuto,
		ExecutionBinding: tasks.ExecutionBinding{
			Cluster:      "devnet",
			WalletHandle: wMine.Handle,
		},
		Attachments: tasks.TaskAttachments{StrategyID: "yield-sweep"},
	}, tasks.RunInput{TriggerSource: "schedule"})
	if err != nil || autoOut.ActionTaken != "mining_yield_sweep" || !autoOut.SignalEmitted {
		t.Fatalf("expected mining_yield_sweep signal on auto sweep, got out=%+v err=%v", autoOut, err)
	}
	var autoPayload struct {
		VaultSweep tasks.RunOutput `json:"vaultSweep"`
	}
	if err := json.Unmarshal([]byte(autoOut.ResultJSON), &autoPayload); err != nil {
		t.Fatalf("unmarshal auto ResultJSON: %v (%s)", err, autoOut.ResultJSON)
	}
	if autoPayload.VaultSweep.ActionTaken != "wallet_auto_sweep" {
		t.Fatalf("expected vaultSweep.actionTaken=wallet_auto_sweep, got %+v", autoPayload.VaultSweep)
	}
}

func TestWave3MiningRoundPhaseAndMultiBucketPresetCommit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	s := fixtureStore(t)

	cust, err := s.custodyBackend()
	if err != nil {
		t.Fatal(err)
	}
	w, err := cust.CreateNativeWallet(ctx, "MultiBucket Miner", custody.RoleMining, "https://api.devnet.solana.com")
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
			MaxPerTxRaw: 200_000_000,
			MaxDailyRaw: 500_000_000,
		},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 200_000_000,
			MaxDailySOLLamports:   500_000_000,
			AllowedStrategies:     []string{"wide", "center", "trend-up", "trend-down", "tails"},
			AutoClaim:             true,
		},
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	mEng, err := s.wenMiningEngine()
	if err != nil {
		t.Fatal(err)
	}
	curRound := mEng.CurrentRound(ctx, "devnet")
	mismatchedPhase := "reveal"
	if strings.EqualFold(curRound.Phase, "reveal") {
		mismatchedPhase = "commit"
	}

	phaseTask := tasks.Task{
		ID:             "tsk-phase-guard-1",
		GoalDomain:     tasks.GoalMining,
		ApprovalPolicy: tasks.ApprovalAuto,
		ScheduleSpec:   tasks.ScheduleSpec{RoundPhase: mismatchedPhase},
		Attachments:    tasks.TaskAttachments{StrategyID: "det-band"},
		ExecutionBinding: tasks.ExecutionBinding{
			Cluster:      "devnet",
			WalletHandle: "@wallet:" + w.ID,
		},
		Constraints: tasks.TaskConstraints{
			MaxSpendLamports: 100_000_000, // 0.1 SOL -> allows multi-bucket curve commit
		},
	}

	// 1. Scheduled trigger mismatches round phase and skips cleanly without committing.
	skipOut, err := s.workflows().Run(ctx, phaseTask, tasks.RunInput{TriggerSource: "schedule"})
	if err != nil || skipOut.ActionTaken != "mining_phase_skip" {
		t.Fatalf("expected mining_phase_skip on phase mismatch (%s vs %s), got out=%+v err=%v", mismatchedPhase, curRound.Phase, skipOut, err)
	}

	// 2. Manual trigger overrides phase guard and commits multi-bucket preset curve.
	commitOut, err := s.workflows().Run(ctx, phaseTask, tasks.RunInput{TriggerSource: "manual"})
	if err != nil || commitOut.ActionTaken != "mining_auto_commit" {
		t.Fatalf("expected mining_auto_commit on manual run, got out=%+v err=%v", commitOut, err)
	}
	entries, err := mEng.ListEntries(ctx, w.ID, 20)
	if err != nil {
		t.Fatalf("ListEntries: %v", err)
	}
	distinctBuckets := make(map[uint8]bool)
	for _, e := range entries {
		if e.Kind == "commit" && e.Selection != nil {
			distinctBuckets[*e.Selection] = true
		}
	}
	if len(distinctBuckets) < 2 {
		t.Fatalf("expected multi-bucket preset commit (>=2 distinct buckets), got %d buckets across %d entries (%+v)", len(distinctBuckets), len(entries), wenmining.BucketCodes)
	}
}

func TestUnfundedMiningDraftNeverCommits(t *testing.T) {
	s := fixtureStore(t)
	task := tasks.Task{ID: "draft-only", GoalDomain: tasks.GoalMining, ApprovalPolicy: tasks.ApprovalManual, Attachments: tasks.TaskAttachments{StrategyID: "wide"}}
	run := func() (tasks.RunOutput, error) {
		return s.workflows().Run(t.Context(), task, tasks.RunInput{TriggerSource: "manual"})
	}
	for _, policy := range []tasks.ApprovalPolicy{tasks.ApprovalManual, tasks.ApprovalSemiAuto} {
		task.ApprovalPolicy = policy
		out, err := run()
		if err != nil || out.Status != "skipped" || out.ActionTaken != "mining_allocation_required" || out.SignalEmitted {
			t.Fatalf("%s: expected a non-executing draft result, got %+v, %v", policy, out, err)
		}
	}
	task.Constraints.MaxSpendLamports = 20000000
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "minimum") {
		t.Fatalf("explicit invalid allocation was not rejected: %v", err)
	}
	task.ApprovalPolicy = tasks.ApprovalAuto
	task.Constraints.MaxSpendLamports = 0
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "wallet") {
		t.Fatalf("unbound automatic mining was not rejected: %v", err)
	}
}
