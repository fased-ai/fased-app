package wenmining

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type testRoundTripFunc func(*http.Request) (*http.Response, error)

func (f testRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDormantLifecyclePriceRecorderAndZeroCoupling(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	var rpcCalls atomic.Int32
	mockRPC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rpcCalls.Add(1)
		http.Error(w, "unexpected rpc", http.StatusInternalServerError)
	}))
	defer mockRPC.Close()

	var krakenConnects atomic.Int32
	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		FixtureMode:       false,
		RequireActivation: true,
		DevnetRPCURL:      mockRPC.URL,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	eng.PriceRecorder().SetFeedConfigOverride(&marketdata.BTCUSDFeedConfig{
		KrakenWSURL: "http://127.0.0.1:1",
		Transport: testRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			krakenConnects.Add(1)
			return nil, errors.New("offline test")
		}),
	})

	// 1. Fresh install starts strictly Stage 0 (inactive): 0 WS, 0 RPC, recorder stopped.
	life := eng.GetLifecycleStatus(ctx, "devnet", "")
	if life.Stage != "inactive" || life.MiningEnabled || life.Recorder.Running || life.SelfKeeper.Running {
		t.Fatalf("expected dormant inactive stage on fresh boot, got %+v", life)
	}
	sk, sErr := eng.TriggerSelfKeeperSweep(ctx)
	if sErr != nil || sk.Running || rpcCalls.Load() != 0 || krakenConnects.Load() != 0 {
		t.Fatalf("expected zero network/RPC activity while inactive, sk=%+v rpc=%d feed=%d", sk, rpcCalls.Load(), krakenConnects.Load())
	}

	// Subscribing while inactive MUST NOT dial feeds; SubmitCommit & CreateSession MUST refuse.
	_, unsub := eng.PriceRecorder().Subscribe()
	defer unsub()
	if eng.PriceRecorder().IsRunning() {
		t.Fatal("Subscribe while inactive must not auto-start MiningPriceRecorder")
	}
	if _, _, err := eng.SubmitCommit(ctx, CommitRequest{AmountSOL: 0.1}); err == nil {
		t.Fatal("expected SubmitCommit rejected when inactive")
	}
	if _, err := eng.CreateSession(ctx, SessionRecord{PerRoundSOL: 0.1, RoundsCount: 1}); err == nil {
		t.Fatal("expected CreateSession rejected when inactive")
	}

	// 2. Stage 1 ActivateMining starts MiningPriceRecorder cleanly into isolated mining/prices.sqlite.
	life, err = eng.ActivateMining(ctx)
	if err != nil {
		t.Fatalf("ActivateMining: %v", err)
	}
	if life.Stage != "pricing_only" || !life.MiningEnabled || !life.Recorder.Running {
		t.Fatalf("expected pricing_only with running recorder, got %+v", life)
	}
	testBar := []CandleBar{{Time: 1700000600, Open: 90100, High: 90200, Low: 90050, Close: 90150, Volume: 2}}
	if err := eng.PriceRecorder().UpsertPersistedBars(ctx, "10m", testBar, "kraken"); err != nil {
		t.Fatalf("UpsertPersistedBars: %v", err)
	}
	if snap := eng.PriceRecorder().Snapshot(ctx); snap.BarsStored < 1 {
		t.Fatalf("expected >= 1 persisted bar in prices.sqlite, got %+v", snap)
	}

	// Stop and re-activate cleanly (BTCUSDFeed recreated cleanly without closed-feed panic).
	eng.PriceRecorder().Stop()
	if eng.PriceRecorder().IsRunning() {
		t.Fatal("expected recorder stopped after Stop()")
	}
	eng.PriceRecorder().Start(ctx)
	if !eng.PriceRecorder().IsRunning() {
		t.Fatal("expected recorder restarted cleanly after Stop()->Start()")
	}
	eng.PriceRecorder().Stop()

	// 3. Verify wenmining never imports or couples to Trade marketdata.Recorder.
	files, _ := filepath.Glob("*.go")
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		astFile, pErr := parser.ParseFile(fset, f, nil, 0)
		if pErr != nil {
			t.Fatalf("parse %s: %v", f, pErr)
		}
		for _, imp := range astFile.Imports {
			if strings.Contains(imp.Path.Value, "marketdata") && f != "price_recorder.go" {
				t.Fatalf("unexpected marketdata import in %s: %s", f, imp.Path.Value)
			}
		}
	}
}

func TestPreflightReconcileDeactivateSelfKeeperGatingDevnetQAAndTestRPC(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	eng, err := NewEngine(Config{
		DataDir:              t.TempDir(),
		Custody:              svc,
		FixtureMode:          true,
		RequireActivation:    true,
		DefaultDevnetProfile: DevnetProfileQA,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	// 1. DefaultDevnetProfile="qa" binds Devnet QA (2p7AcpX49...); toggling "release" binds WAcbznz9...
	if st, err := eng.Status(ctx, "devnet"); err != nil || st.DevnetProfile != DevnetProfileQA || st.Round.ProgramID != onchain.WENMiningDevnetQAProgramID || st.Round.BPFVerified || st.Round.DeployedSHA256 != "" {
		t.Fatalf("expected Devnet QA binding, got profile=%q prog=%s sha=%s err=%v", st.DevnetProfile, st.Round.ProgramID, st.Round.DeployedSHA256, err)
	}
	if _, err := eng.SetDevnetProfile(ctx, DevnetProfileRelease); err != nil {
		t.Fatalf("SetDevnetProfile release: %v", err)
	}
	if st, err := eng.Status(ctx, "devnet"); err != nil || st.DevnetProfile != DevnetProfileRelease || st.Round.ProgramID != onchain.WENMiningDevnetProgramID {
		t.Fatalf("expected Devnet Release binding, got profile=%q prog=%s err=%v", st.DevnetProfile, st.Round.ProgramID, err)
	}
	if _, err := eng.SetDevnetProfile(ctx, DevnetProfileQA); err != nil {
		t.Fatalf("SetDevnetProfile qa: %v", err)
	}

	// 2. SelfKeeper refuses activation before mining is activated & wallet is bound.
	if _, err := eng.SetSelfKeeperEnabled(ctx, true); err == nil {
		t.Fatal("expected SetSelfKeeperEnabled refused before ActivateMining")
	}
	if _, err := eng.ActivateMining(ctx); err != nil {
		t.Fatalf("ActivateMining: %v", err)
	}
	if _, err := eng.SetSelfKeeperEnabled(ctx, true); err == nil {
		t.Fatal("expected SetSelfKeeperEnabled refused without RoleMining wallet")
	}

	// Bind Devnet QA RoleMining wallet.
	w, err := svc.CreateNativeWallet(ctx, "QA Miner", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=secret123")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetQAProgramID},
		SOLCap:            custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 250_000_000, MaxDailyRaw: 1_000_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetQAProgramID,
			LedgerID:              onchain.WENMiningDevnetQALedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetQAELFSHA256,
			MaxSOLPerRoundLamport: 250_000_000,
			MaxDailySOLLamports:   1_000_000_000,
			AutoClaim:             true,
		},
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	life, err := eng.SetSelfKeeperEnabled(ctx, true)
	if err != nil || life.Stage != "ready" || !life.SelfKeeperEnabled || !life.SelfKeeper.Running {
		t.Fatalf("expected ready stage with running SelfKeeper, got life=%+v err=%v", life, err)
	}

	// 3. Create an active session + an unrevealed commit -> PreflightStop blocks DeactivateMining!
	sess, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "wide",
		PerRoundSOL: 0.05,
		RoundsCount: 2,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	round := eng.CurrentRound(ctx, "devnet")
	sel := uint8(2)
	eng.recordEntry(ctx, w.ID, "devnet", round.RoundSlot, 255, 0, 0, 7, false, false, "commit", &sel, "wide", 0.05, 0, 0, "salt123", "sig1", custody.LedgerConfirmed)

	_, pfBlocked, dErr := eng.DeactivateMining(ctx, DeactivateMiningRequest{WalletID: w.ID, Cluster: "devnet"})
	if !errors.Is(dErr, ErrStopBlocked) || pfBlocked == nil || pfBlocked.ActiveSessions != 1 || pfBlocked.UnrevealedCommits != 1 || pfBlocked.CanStopCompletely {
		t.Fatalf("expected ErrStopBlocked with 1 session + 1 unrevealed commit, got err=%v pf=%+v", dErr, pfBlocked)
	}
	// Force=true WITHOUT AcknowledgeForfeit MUST still protect unrevealed commits!
	if _, _, fErr := eng.DeactivateMining(ctx, DeactivateMiningRequest{WalletID: w.ID, Cluster: "devnet", Force: true}); !errors.Is(fErr, ErrStopBlocked) {
		t.Fatalf("expected unrevealed commit protected unless AcknowledgeForfeit=true, got %v", fErr)
	}

	// 4. ReconcileForStop enters stopping mode, stops active session, blocks new commits.
	recRes, rErr := eng.ReconcileForStop(ctx, ReconcileStopRequest{WalletID: w.ID, Cluster: "devnet"})
	if rErr != nil || recRes.Preflight.ActiveSessions != 0 {
		t.Fatalf("expected ReconcileForStop to stop session cleanly, got res=%+v err=%v", recRes, rErr)
	}
	if !eng.IsMiningStopping() {
		t.Fatal("expected mining_stopping=true after ReconcileForStop")
	}
	if _, _, err := eng.SubmitCommit(ctx, CommitRequest{WalletID: w.ID, Cluster: "devnet", AmountSOL: 0.05}); err == nil {
		t.Fatal("expected new commit refused while stopping")
	}
	_ = sess

	// Mark commit revealed & settled cleanly so PreflightStop clears and DeactivateMining returns to Stage 0.
	if _, err := eng.db.ExecContext(ctx, `UPDATE mining_entries SET revealed = 1, sol_claimed = 1, btc_claimed = 1, nonce_closed = 1 WHERE wallet_id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.db.ExecContext(ctx, `INSERT INTO mining_settled_rounds(cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at, payload_json, updated_at) VALUES (?, ?, ?, ?, 3, 0, 0, '{}', 0)`, "devnet", onchain.WENMiningDevnetQAProgramID, onchain.WENMiningDevnetQALedgerID, int64(round.RoundSlot)); err != nil {
		t.Fatal(err)
	}
	lifeDone, pfDone, dErr2 := eng.DeactivateMining(ctx, DeactivateMiningRequest{WalletID: w.ID, Cluster: "devnet"})
	if dErr2 != nil || lifeDone.Stage != "inactive" || lifeDone.Recorder.Running || lifeDone.SelfKeeper.Running || !pfDone.CanStopCompletely {
		t.Fatalf("expected clean deactivation to Stage 0, got life=%+v pf=%+v err=%v", lifeDone, pfDone, dErr2)
	}

	// 5. TestMiningRPC against mock RPC returns sanitized host (never leaking ?api-key=) & slot.
	rpcSrv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Method {
		case "getGenesisHash":
			_ = json.NewEncoder(rw).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": custody.SolanaDevnetGenesis})
		case "getSlot":
			_ = json.NewEncoder(rw).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": uint64(528609999)})
		default:
			_ = json.NewEncoder(rw).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": nil})
		}
	}))
	defer rpcSrv.Close()

	testRes := eng.TestMiningRPC(ctx, RPCTestRequest{RPCURL: rpcSrv.URL + "/?api-key=super-secret-do-not-leak"})
	if !testRes.OK || testRes.GenesisHash != custody.SolanaDevnetGenesis || testRes.Cluster != "devnet" || testRes.Slot != 528609999 {
		t.Fatalf("unexpected TestMiningRPC result: %+v", testRes)
	}
	if strings.Contains(testRes.SanitizedHost, "super-secret") || strings.Contains(testRes.SanitizedHost, "api-key") {
		t.Fatalf("TestMiningRPC leaked raw API key in SanitizedHost: %q", testRes.SanitizedHost)
	}
}

func TestOfflineStateNeverReportsBootstrapOrFakeRoundSlot(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		FixtureMode:       false,
		RequireActivation: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	round := eng.CurrentRound(ctx, "devnet")
	if round.Source != "stopped" || round.RoundSlot != 0 || round.EndsAt != 0 || round.Phase != "offline" {
		t.Fatalf("expected clean offline round telemetry (source=stopped slot=0 phase=offline), got %+v", round)
	}

	ps, err := eng.ProtocolStats(ctx, "devnet")
	if err != nil {
		t.Fatalf("ProtocolStats: %v", err)
	}
	if ps.Source != "stopped" || ps.Phase != 255 || ps.PhaseName != "offline" || ps.LPSolMin != 0 || ps.LPSatMin != 0 || ps.BoostMultiplier != 0 {
		t.Fatalf("expected offline ProtocolStats with zeroed bootstrap defaults, got %+v", ps)
	}

	stk, err := eng.StakingOverview(ctx, "devnet", "")
	if err != nil {
		t.Fatalf("StakingOverview: %v", err)
	}
	if stk.Source != "stopped" || stk.Phase != 255 {
		t.Fatalf("expected offline StakingOverview with Phase=255, got %+v", stk)
	}
}

func TestAutoDrainFinalizesDeactivateOnceCleared(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	eng, err := NewEngine(Config{
		DataDir:              t.TempDir(),
		Custody:              svc,
		FixtureMode:          true,
		RequireActivation:    true,
		DefaultDevnetProfile: DevnetProfileQA,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	defer eng.Close()

	if _, err := eng.ActivateMining(ctx); err != nil {
		t.Fatalf("ActivateMining: %v", err)
	}
	w, err := svc.CreateNativeWallet(ctx, "Drain Miner", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=secret123")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetQAProgramID},
		SOLCap:            custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 250_000_000, MaxDailyRaw: 1_000_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetQAProgramID,
			LedgerID:              onchain.WENMiningDevnetQALedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetQAELFSHA256,
			MaxSOLPerRoundLamport: 250_000_000,
			MaxDailySOLLamports:   1_000_000_000,
			AutoClaim:             false,
		},
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	// Verify draining works even when user had Auto-Mining (self_keeper_enabled) turned OFF.
	if _, err := eng.SetSelfKeeperEnabled(ctx, false); err != nil {
		t.Fatalf("SetSelfKeeperEnabled false: %v", err)
	}
	if _, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w.ID,
		Cluster:     "devnet",
		StrategyID:  "wide",
		PerRoundSOL: 0.05,
		RoundsCount: 2,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	round := eng.CurrentRound(ctx, "devnet")
	sel := uint8(2)
	eng.recordEntry(ctx, w.ID, "devnet", round.RoundSlot, 255, 0, 0, 7, false, false, "commit", &sel, "wide", 0.05, 0, 0, "salt123", "sig1", custody.LedgerConfirmed)

	recRes, err := eng.ReconcileForStop(ctx, ReconcileStopRequest{WalletID: w.ID, Cluster: "devnet"})
	if err != nil {
		t.Fatalf("ReconcileForStop: %v", err)
	}
	if recRes.Preflight.ActiveSessions != 0 || recRes.Preflight.CanStopCompletely {
		t.Fatalf("expected session stopped but still draining unrevealed commit, got %+v", recRes.Preflight)
	}

	// While unrevealed commit remains, SelfKeeper sweep stays active in draining stage.
	sk1, err := eng.TriggerSelfKeeperSweep(ctx)
	if err != nil {
		t.Fatalf("TriggerSelfKeeperSweep (draining): %v", err)
	}
	if !eng.IsMiningEnabled() || !eng.IsMiningStopping() || !strings.Contains(sk1.LastSweepSummary, "draining:") {
		t.Fatalf("expected mining still enabled & draining, enabled=%v stopping=%v sk=%+v", eng.IsMiningEnabled(), eng.IsMiningStopping(), sk1)
	}

	// Once commit is revealed, settled, claimed & nonce closed, SelfKeeper auto-finalizes DeactivateMining.
	if _, err := eng.db.ExecContext(ctx, `UPDATE mining_entries SET revealed = 1, sol_claimed = 1, btc_claimed = 1, nonce_closed = 1 WHERE wallet_id = ?`, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.db.ExecContext(ctx, `INSERT INTO mining_settled_rounds(cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at, payload_json, updated_at) VALUES (?, ?, ?, ?, 3, 0, 0, '{}', 0)`, "devnet", onchain.WENMiningDevnetQAProgramID, onchain.WENMiningDevnetQALedgerID, int64(round.RoundSlot)); err != nil {
		t.Fatal(err)
	}
	sk2, err := eng.TriggerSelfKeeperSweep(ctx)
	if err != nil {
		t.Fatalf("TriggerSelfKeeperSweep (finalize): %v", err)
	}
	life := eng.GetLifecycleStatus(ctx, "devnet", w.ID)
	if life.Stage != "inactive" || life.MiningEnabled || life.MiningStopping || life.Recorder.Running || sk2.Running {
		t.Fatalf("expected auto-drain to finalize Stage 0 inactive, got life=%+v sk=%+v", life, sk2)
	}
}

func TestEnsureSelfKeeperActiveWhenWalletBound(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		Custody:           svc,
		FixtureMode:       true,
		RequireActivation: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	// Cannot enable SelfKeeper before mining is activated or wallet is bound.
	if eng.EnsureSelfKeeperActive(ctx) {
		t.Fatal("expected EnsureSelfKeeperActive=false before ActivateMining")
	}
	if _, err := eng.ActivateMining(ctx); err != nil {
		t.Fatalf("ActivateMining: %v", err)
	}
	if eng.EnsureSelfKeeperActive(ctx) {
		t.Fatal("expected EnsureSelfKeeperActive=false without bound mining wallet")
	}

	w, err := svc.CreateNativeWallet(ctx, "Auto Keeper Wallet", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=secret123")
	if err != nil {
		t.Fatalf("CreateNativeWallet: %v", err)
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalBoundedAuto,
		AutoApproveMaxUSD: 50,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetQAProgramID},
		SOLCap:            custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 250_000_000, MaxDailyRaw: 1_000_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetQAProgramID,
			LedgerID:              onchain.WENMiningDevnetQALedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetQAELFSHA256,
			MaxSOLPerRoundLamport: 250_000_000,
			MaxDailySOLLamports:   1_000_000_000,
			AutoClaim:             true,
		},
	}, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}

	if !eng.EnsureSelfKeeperActive(ctx) {
		t.Fatal("expected EnsureSelfKeeperActive=true once mining is active and wallet is bound")
	}
	life := eng.GetLifecycleStatus(ctx, "devnet", w.ID)
	if !life.SelfKeeperEnabled || !life.SelfKeeper.Running {
		t.Fatalf("expected SelfKeeper enabled and running automatically, got %+v", life)
	}
}

func TestWaveAPreflightStopVsRemovalAndDrainingGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatalf("custody.NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		Custody:           svc,
		FixtureMode:       true,
		RequireActivation: true,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.ActivateMining(ctx); err != nil {
		t.Fatalf("ActivateMining: %v", err)
	}

	w1, err := svc.CreateNativeWallet(ctx, "Miner One", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet w1: %v", err)
	}
	w2, err := svc.CreateNativeWallet(ctx, "Miner Two", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatalf("CreateNativeWallet w2: %v", err)
	}
	for _, wl := range []custody.WalletPublic{w1, w2} {
		if _, uErr := svc.UpdatePolicy(ctx, wl.ID, custody.WalletPolicy{
			Role:              custody.RoleMining,
			ApprovalMode:      custody.ApprovalBoundedAuto,
			AutoApproveMaxUSD: 500,
			AutoConfirmManual: true,
			Operations:        custody.AllMiningOperations(),
			Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
			SOLCap:            custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 500_000_000, MaxDailyRaw: 5_000_000_000},
			Mining: &custody.MiningPolicy{
				Cluster:               "devnet",
				ProgramID:             onchain.WENMiningDevnetProgramID,
				LedgerID:              onchain.WENMiningDevnetLedgerID,
				ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
				MaxSOLPerRoundLamport: 500_000_000,
				MaxDailySOLLamports:   5_000_000_000,
				AutoClaim:             true,
			},
		}, true, wl.Policy.PolicyHash, "owner"); uErr != nil {
			t.Fatalf("UpdatePolicy(%s): %v", wl.ID, uErr)
		}
	}

	// 1. Seed settled staking entry only on w1? Actually test PreflightStop with 0 active rounds -> CanStopCompletely=true,
	// while active session + unrevealed commit on w2 blocks global PreflightStop(ctx, "devnet", "").
	if _, err := eng.CreateSession(ctx, SessionRecord{
		WalletID:    w2.ID,
		Cluster:     "devnet",
		StrategyID:  "wide",
		PerRoundSOL: 0.05,
		RoundsCount: 2,
	}); err != nil {
		t.Fatalf("CreateSession w2: %v", err)
	}
	round := eng.CurrentRound(ctx, "devnet")
	sel := uint8(2)
	eng.recordEntry(ctx, w2.ID, "devnet", round.RoundSlot, 255, 0, 0, 11, false, false, "commit", &sel, "wide", 0.05, 0, 0, "salt-w2", "sig-w2", custody.LedgerConfirmed)

	// Per-wallet preflight for w1 is clear, global preflight catches w2.
	rm1, err := eng.PreflightWalletRemoval(ctx, w1.ID)
	if err != nil || !rm1.CanArchive || len(rm1.BlockingReasons) != 0 {
		t.Fatalf("expected w1 removal clear, got rm=%+v err=%v", rm1, err)
	}
	rm2, err := eng.PreflightWalletRemoval(ctx, w2.ID)
	if err != nil || rm2.CanArchive || rm2.ActiveSessions != 1 || rm2.UnrevealedCommits != 1 {
		t.Fatalf("expected w2 removal blocked (1 session + 1 unrevealed), got rm=%+v err=%v", rm2, err)
	}
	globalPf, err := eng.PreflightStop(ctx, "devnet", "")
	if err != nil || globalPf.CanStopCompletely || globalPf.ActiveSessions != 1 || globalPf.UnrevealedCommits != 1 {
		t.Fatalf("expected global PreflightStop to catch w2 blockers, got %+v err=%v", globalPf, err)
	}

	// Both sessions coexist and retiring w2 must leave w1 running.
	first, err := eng.CreateSession(ctx, SessionRecord{WalletID: w1.ID, Cluster: "devnet", StrategyID: "wide", PerRoundSOL: 0.05, RoundsCount: 2})
	if err != nil {
		t.Fatal(err)
	}
	// 2. Setting Draining on w2 stops new commits & sessions, while listMiningWallets still includes w2 & frozen w1.
	if _, err := svc.SetFreeze(ctx, w1.ID, true, "test freeze", "owner"); err != nil {
		t.Fatalf("SetFreeze w1: %v", err)
	}
	w2Latest, _ := svc.GetWallet(ctx, w2.ID)
	drainPol := w2Latest.Policy
	drainPol.Draining = true
	if _, err := svc.UpdatePolicy(ctx, w2.ID, drainPol, false, w2Latest.Policy.PolicyHash, "owner"); err != nil {
		t.Fatalf("UpdatePolicy draining w2: %v", err)
	}
	if stopped := eng.StopSessionsForWallet(ctx, w2.ID); stopped != 1 {
		t.Fatalf("stopped %d sessions", stopped)
	}
	remaining, err := eng.ListSessionsForCluster(ctx, "devnet", w1.ID)
	if err != nil || len(remaining) != 1 || remaining[0].ID != first.ID || remaining[0].Status != "active" {
		t.Fatalf("sibling session interrupted: %v", err)
	}

	activeList := eng.listMiningWallets(ctx, "devnet")
	if len(activeList) != 2 {
		t.Fatalf("expected listMiningWallets to keep Frozen w1 & Draining w2 for SelfKeeper reveal/drain, got %d", len(activeList))
	}
	if _, _, cErr := eng.SubmitCommit(ctx, CommitRequest{WalletID: w2.ID, Cluster: "devnet", AmountSOL: 0.05}); !errors.Is(cErr, custody.ErrPolicyDenied) {
		t.Fatalf("expected SubmitCommit blocked on draining w2, got %v", cErr)
	}
	if _, sErr := eng.CreateSession(ctx, SessionRecord{WalletID: w2.ID, Cluster: "devnet", StrategyID: "wide", PerRoundSOL: 0.05, RoundsCount: 2}); !errors.Is(sErr, custody.ErrPolicyDenied) {
		t.Fatalf("expected CreateSession blocked on draining w2, got %v", sErr)
	}
}

func TestQABinaryPin(t *testing.T) {
	if onchain.WENMiningDevnetQAELFBytes != 617272 || onchain.WENMiningDevnetQAELFSHA256 != "8bc85ec24e26f31a20876320588b39f5d67b03133e2f87aabe3d85a7314627d8" {
		t.Fatal("QA pin differs from the finalized Devnet deployment at slot 532431584")
	}
}

func TestQABinaryStatusEvidence(t *testing.T) {
	s := rpcSnapshot{ProgramID: onchain.WENMiningDevnetQAProgramID, Source: "devnet-rpc", ProgramLive: true}
	if s.qaVerified(100) {
		t.Fatal("account presence is not binary evidence")
	}
	s.qaCheck = verifyQABinary(100, [][]byte{nil, make([]byte, 45+onchain.WENMiningDevnetQAELFBytes)}, []string{onchain.BPFLoaderUpgradeableID, onchain.BPFLoaderUpgradeableID})
	if s.qaVerified(100) || !s.qaCheck.fresh(129) || s.qaCheck.fresh(130) {
		t.Fatal("malformed QA binary or retry interval")
	}
	s.qaCheck = qaBinaryCheck{checkedAt: 100, verified: true}
	if !s.qaVerified(399) || s.qaVerified(400) || s.qaVerified(99) {
		t.Fatal("QA evidence lifetime")
	}
	for _, source := range []string{"cached", "stopped", "simulation", "gated", "mainnet-rpc"} {
		s.Source = source
		if s.qaVerified(101) {
			t.Fatalf("invalid source %q", source)
		}
	}
}

func TestExitCountsDistinctRoundsAndRentGroups(t *testing.T) {
	var out StopPreflightStatus
	items := []ClaimableRoundItem{
		{RoundSlot: 460, Nonce: 1, SolLamports: 9},
		{RoundSlot: 460, Nonce: 2, SolLamports: 8},
		{RoundSlot: 460, Nonce: 65, SolClaimed: true, PartialDualEscape: true, EscapeSolLamports: 7},
		{RoundSlot: 475, Nonce: 1, VestedAtoms: 11},
		{RoundSlot: 476, Nonce: 1, SolLamports: 100, HistoryOnly: true},
	}
	addWalletObligations(&out, items)
	if out.ClaimableRounds != 2 || out.OpenNonces != 3 || out.ClaimableSolLamports != 24 || out.ClaimableSatAtoms != 11 {
		t.Fatalf("bad totals: %+v", out)
	}
	if isPortfolioClaim(items[4]) || !isPortfolioClaim(items[0]) {
		t.Fatal("historical and live claim items confused")
	}
}
func TestFinalizedExitProof(t *testing.T) {
	const p = "testprogram"
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{`{"context":{"slot":100},"value":[{"owner":"testprogram","lamports":1},null,null,null]}`, true},
		{`{"context":{"slot":100},"value":[{"owner":"testprogram","lamports":1},null]}`, false},
		{`{"context":{"slot":100},"value":[null,null,null,null]}`, false},
		{`{"context":{"slot":100},"value":[{"owner":"testprogram","lamports":1},null,null,{"owner":"testprogram","lamports":1000}]}`, false},
		{`{"context":{"slot":100},"value":[{"owner":"testprogram","lamports":1},null,{},null]}`, false},
	} {
		if finalizedExitClear([]byte(tc.raw), p, 4) != tc.ok {
			t.Errorf("unexpected proof %s", tc.raw)
		}
	}
}

func TestExitUsesDerivedRuntimeAndChecksOrphanNonces(t *testing.T) {
	ctx := t.Context()
	var rt, program string
	var orphan bool
	var batches int
	mock := testRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		var addrs []string
		if req.Method != "getMultipleAccounts" || len(req.Params) != 2 || json.Unmarshal(req.Params[0], &addrs) != nil || len(addrs) != 4 || addrs[0] != rt || !strings.Contains(string(req.Params[1]), "finalized") {
			return nil, errors.New("unexpected exit query")
		}
		batches++
		vals := make([]any, 4)
		vals[0] = map[string]any{"owner": program, "lamports": 1}
		if orphan {
			vals[3] = vals[0]
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"context": map[string]int{"slot": 100}, "value": vals}})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})
	eng, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: "https://api.devnet.solana.com", HTTPClient: &http.Client{Transport: mock}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	binding := eng.resolveClusterBinding(ctx, "devnet")
	program = binding.ProgramID
	rt, err = onchain.WENMiningRuntimePDA(program, binding.LedgerID)
	if err != nil {
		t.Fatal(err)
	}
	w := custody.WalletPublic{ID: "w", PublicKey: onchain.WENMiningDevnetQAMint}
	if !eng.historicalExitClear(ctx, "devnet", w, nil) || batches != 0 {
		t.Fatal("unexpected idle work")
	}
	for i := 0; i < 5; i++ {
		_, err = eng.db.ExecContext(ctx, `INSERT INTO mining_entries (id,wallet_id,cluster,round_slot,kind,selection,strategy_id,amount_sol,amount_sat,amount_btc,shard_id,page,entry_row,nonce,revealed,sol_claimed,sat_claimed,btc_claimed,nonce_closed,status,created_at) VALUES (?, 'w','devnet',460,'commit',?,'wide',0.01,0,0,3,0,?,?,1,0,0,0,0,'broadcast',100)`, string(rune('a'+i)), i, i, i+1)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !eng.historicalExitClear(ctx, "devnet", w, nil) || batches != 1 {
		t.Fatal("missing verified runtime or repeated accounts")
	}
	orphan = true
	if eng.historicalExitClear(ctx, "devnet", w, nil) || batches != 2 {
		t.Fatal("orphan nonce passed")
	}
}

func TestFinalizedNonceRecovery2362(t *testing.T) {
	ctx := t.Context()
	var program, runtime, nonce, fault string
	var calls int
	mock := testRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var req struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		var result string
		switch req.Method {
		case "getSignatureStatuses":
			if string(req.Params[0]) != `["commit2362"]` {
				t.Fatal("expected one group signature")
			}
			result = `{"value":[{"slot":532815264,"confirmationStatus":"finalized","err":null}]}`
			if fault == "pending" {
				result = strings.ReplaceAll(result, "finalized", "confirmed")
			}
		case "getMultipleAccounts":
			if string(req.Params[0]) != `["`+runtime+`","`+nonce+`"]` || !strings.Contains(string(req.Params[1]), `"commitment":"finalized"`) || !strings.Contains(string(req.Params[1]), `"minContextSlot":532815264`) {
				t.Fatal("wrong closure proof")
			}
			result = `{"context":{"slot":532820897},"value":[{"owner":"` + program + `","lamports":1},null]}`
			switch fault {
			case "live":
				result = strings.ReplaceAll(result, "null", "{}")
			case "behind":
				result = strings.ReplaceAll(result, "532820897", "532815263")
			case "owner":
				result = strings.ReplaceAll(result, program, "wrong")
			case "down":
				return nil, errors.New("unavailable")
			}
		default:
			t.Fatal(req.Method)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":` + result + `}`))}, nil
	})
	eng, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: "https://api.devnet.solana.com", HTTPClient: &http.Client{Transport: mock}})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	b := eng.resolveClusterBinding(ctx, "devnet")
	pub := onchain.WENMiningDevnetQAMint
	program = b.ProgramID
	runtime, _ = onchain.WENMiningRuntimePDA(program, b.LedgerID)
	round, _ := onchain.WENMiningRoundPDA(program, b.LedgerID, 2362)
	nonce, _ = onchain.WENMiningNoncePDA(program, round, pub, 0)
	if _, err := eng.db.Exec(`INSERT INTO mining_settled_rounds(cluster,program_id,ledger_id,round_slot,stage,payload_json,updated_at) VALUES ('devnet',?,?,2362,3,'{}',1)`, program, b.LedgerID); err != nil {
		t.Fatal(err)
	}
	for _, wid := range []string{"first", "second"} {
		for i := 1; i <= 5; i++ {
			if _, err := eng.db.Exec(`INSERT INTO mining_entries(id,wallet_id,cluster,round_slot,kind,nonce,revealed,sol_claimed,sat_claimed,btc_claimed,status,tx_signature,created_at) VALUES (?,?,'devnet',2362,'commit',?,1,1,1,1,'confirmed','commit2362',1)`, wid+string(rune('a'+i)), wid, i); err != nil {
				t.Fatal(err)
			}
		}
	}
	// #2377 had five confirmed legs sharing one nonce account but only
	// two completed BTC flags. Closing rent must not invent a BTC payment.
	if _, err := eng.db.Exec("UPDATE mining_entries SET btc_claimed=0 WHERE wallet_id='first' AND nonce BETWEEN 2 AND 4"); err != nil {
		t.Fatal(err)
	}
	for i, mode := range []string{"pending", "behind", "owner", "down", "live", "closed", "repeat"} {
		fault = mode
		prev := calls
		eng.reconcileSettledNonces(ctx, b, "first", pub, 2366, 1000+int64(i)*600)
		var total, own, btc int
		if err := eng.db.QueryRow(`SELECT sum(nonce_closed),sum(nonce_closed*(wallet_id='first')),sum(btc_claimed*(wallet_id='first')) FROM mining_entries`).Scan(&total, &own, &btc); err != nil {
			t.Fatal(err)
		}
		if btc != 2 {
			t.Fatalf("closure changed BTC flags: %d", btc)
		}
		want, reads := 0, 2
		if mode == "pending" {
			reads = 1
		}
		if mode == "closed" || mode == "repeat" {
			want = 5
		}
		if mode == "repeat" {
			reads = 0
		}
		if total != want || own != want || calls-prev != reads {
			t.Fatalf("%s: total=%d own=%d reads=%d", mode, total, own, calls-prev)
		}
	}
}
