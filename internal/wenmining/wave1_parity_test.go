package wenmining

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func setupWave1MiningTestHarness(t *testing.T, customNow func() time.Time) (context.Context, *custody.Service, *Engine, custody.WalletPublic) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	cs, err := custody.NewService(custody.Config{
		DataDir:     filepath.Join(dir, "custody"),
		FixtureMode: true,
		FastKDF:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	w, err := cs.CreateNativeWallet(ctx, "Wave1 Miner", custody.RoleMining, "https://devnet.helius-rpc.com/?api-key=test")
	if err != nil {
		t.Fatal(err)
	}
	pol := custody.WalletPolicy{
		Role:         custody.RoleMining,
		ApprovalMode: custody.ApprovalBoundedAuto,
		Operations:   custody.AllMiningOperations(),
		Programs: []string{
			custody.SolanaSystemProgram,
			custody.SolanaComputeBudget,
			custody.SolanaTokenProgram,
			custody.SolanaATAProgram,
			onchain.WENMiningDevnetProgramID,
		},
		SOLCap: custody.AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 500_000_000,
			MaxDailyRaw: 5_000_000_000,
		},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 500_000_000,
			MaxDailySOLLamports:   5_000_000_000,
			AutoClaim:             true,
		},
	}
	if _, err := cs.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(Config{
		DataDir:     filepath.Join(dir, "mining"),
		Custody:     cs,
		FixtureMode: true,
		Now:         customNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return ctx, cs, eng, w
}

type wave1FaultCustody struct {
	*custody.Service
	onExec         func(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error)
	onPrepare      func(req custody.PrepareReviewRequest) error
	onReadAccounts func(addrs []string) (custody.WalletAccountsRPCResult, error)
	onReadTxDeltas func(txSig, owner string) (custody.TxBalanceDeltas, error)
	recordedCreate []custody.PrepareReviewRequest
}

func (f *wave1FaultCustody) ReadWalletAccountsRPC(ctx context.Context, walletID string, addrs []string) (custody.WalletAccountsRPCResult, error) {
	if f.onReadAccounts != nil {
		return f.onReadAccounts(addrs)
	}
	return f.Service.ReadWalletAccountsRPC(ctx, walletID, addrs)
}

func (f *wave1FaultCustody) ReadWalletAccountsSlicedRPC(ctx context.Context, walletID string, addrs []string, offset, length int) (custody.WalletAccountsRPCResult, error) {
	if f.onReadAccounts != nil {
		return f.onReadAccounts(addrs)
	}
	return f.Service.ReadWalletAccountsSlicedRPC(ctx, walletID, addrs, offset, length)
}

func (f *wave1FaultCustody) ReadWalletTxBalanceDeltasRPC(ctx context.Context, walletID, cluster, txSig, ownerPubkey string) (custody.TxBalanceDeltas, error) {
	if f.onReadTxDeltas != nil {
		return f.onReadTxDeltas(txSig, ownerPubkey)
	}
	return f.Service.ReadWalletTxBalanceDeltasRPC(ctx, walletID, cluster, txSig, ownerPubkey)
}

func (f *wave1FaultCustody) PrepareReview(ctx context.Context, req custody.PrepareReviewRequest) (custody.WalletReview, error) {
	f.recordedCreate = append(f.recordedCreate, req)
	if f.onPrepare != nil {
		if err := f.onPrepare(req); err != nil {
			return custody.WalletReview{}, err
		}
	}
	return f.Service.PrepareReview(ctx, req)
}

func (f *wave1FaultCustody) ExecuteNativeReview(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
	if f.onExec != nil {
		return f.onExec(ctx, walletID, reviewID, actor)
	}
	return f.Service.ExecuteNativeReview(ctx, walletID, reviewID, actor)
}

func TestStage3RentReclaimEligibilityAndStage4Rejected(t *testing.T) {
	t.Parallel()
	ctx, _, eng, w := setupWave1MiningTestHarness(t, nil)

	// Stage 0, 1, 2, and non-existent Stage 4 must NOT schedule rent reclaim.
	for _, st := range []uint8{0, 1, 2, 4} {
		if _, ok := eng.planReclaimRoundRentStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", onchain.WENMiningRoundAccount{
			Slot:      500,
			Stage:     st,
			RentPayer: w.PublicKey,
			Count:     4,
		}, w.PublicKey, nil); ok {
			t.Fatalf("expected stage %d NOT to schedule rent reclaim", st)
		}
	}

	// Stage 3 (Settled) with RentPayer == wallet pubkey and Count > 0, ClosedPages == 0 -> close_pages first,
	// and once all pages closed -> close_round.
	reqPages, ok := eng.planReclaimRoundRentStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", onchain.WENMiningRoundAccount{
		Slot:      501,
		Stage:     3,
		RentPayer: w.PublicKey,
		Count:     10,
	}, w.PublicKey, nil)
	if !ok || reqPages.Action != "close_pages" || len(reqPages.Pages) != 2 {
		t.Fatalf("expected Stage 3 close_pages for 2 pages, got ok=%v req=%+v", ok, reqPages)
	}
	reqRound, ok := eng.planReclaimRoundRentStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", onchain.WENMiningRoundAccount{
		Slot:        501,
		Stage:       3,
		RentPayer:   w.PublicKey,
		Count:       10,
		ClosedPages: 2,
	}, w.PublicKey, nil)
	if !ok || reqRound.Action != "close_round" {
		t.Fatalf("expected Stage 3 close_round once pages closed, got ok=%v req=%+v", ok, reqRound)
	}
}

func TestManualSubmitRevealAndReconcileForStopMultiPageGrouping(t *testing.T) {
	t.Parallel()
	// Wall-clock aligned inside reveal window: RemainingSec = 45 (30 < 45 <= 58).
	revealNow := func() time.Time {
		slotStart := int64(1796066400)
		return time.Unix(slotStart-45, 0)
	}
	ctx, _, eng, w := setupWave1MiningTestHarness(t, revealNow)
	round := eng.CurrentRound(ctx, "devnet")
	if round.RemainingSec != 45 {
		t.Fatalf("expected RemainingSec=45 inside reveal window, got %d", round.RemainingSec)
	}

	randSalt := func() string {
		var b [32]byte
		_, _ = rand.Read(b[:])
		return hex.EncodeToString(b[:])
	}

	// Seed 3 commits across 2 different (shard, page) groups with out-of-order entry_row.
	sel0, sel2, sel4 := uint8(0), uint8(2), uint8(4)
	eng.recordEntry(ctx, w.ID, "devnet", round.RoundSlot, 0, 0, 5, 1, false, false, "commit", &sel4, "wide", 0.01, 0, 0, randSalt(), "sig1", custody.LedgerConfirmed)
	eng.recordEntry(ctx, w.ID, "devnet", round.RoundSlot, 0, 0, 1, 2, false, false, "commit", &sel0, "wide", 0.01, 0, 0, randSalt(), "sig1", custody.LedgerConfirmed)
	eng.recordEntry(ctx, w.ID, "devnet", round.RoundSlot, 1, 2, 0, 3, false, false, "commit", &sel2, "wide", 0.01, 0, 0, randSalt(), "sig2", custody.LedgerConfirmed)

	// Verify buildGroupedRevealRequests produces 2 groups with ascending sorted rows and unsealed salts.
	plan, err := eng.buildGroupedRevealRequests(ctx, w.ID, "devnet", round.RoundSlot)
	if err != nil {
		t.Fatalf("buildGroupedRevealRequests: %v", err)
	}
	if len(plan.Batches) != 2 {
		t.Fatalf("expected 2 grouped reveal batches, got %d", len(plan.Batches))
	}
	if len(plan.Batches[0].Request.Items) != 2 || plan.Batches[0].Request.Items[0].EntryRow != 1 || plan.Batches[0].Request.Items[1].EntryRow != 5 {
		t.Fatalf("expected sorted EntryRows [1,5] in group 0, got %+v", plan.Batches[0].Request.Items)
	}
	if len(plan.Batches[0].Request.SaltHex) != 64 || len(plan.Batches[1].Request.SaltHex) != 64 {
		t.Fatalf("expected unsealed 64-char hex salts")
	}

	// Manual auto-resolving SubmitReveal (empty SaltHex & Items).
	_, led, err := eng.SubmitReveal(ctx, RevealRequest{
		WalletID:  w.ID,
		Cluster:   "devnet",
		RoundSlot: round.RoundSlot,
	})
	if err != nil || led == nil {
		t.Fatalf("manual auto SubmitReveal failed: led=%+v err=%v", led, err)
	}
	var remainingUnrevealed int
	if err := eng.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND round_slot = ? AND kind = 'commit' AND revealed = 0`, w.ID, int64(round.RoundSlot)).Scan(&remainingUnrevealed); err != nil {
		t.Fatal(err)
	}
	if remainingUnrevealed != 0 {
		t.Fatalf("expected all 3 multi-page commits marked revealed = 1, still unrevealed=%d", remainingUnrevealed)
	}

	// Seed a second batch across 2 pages and confirm ReconcileForStop reveals both cleanly with unsealed salts.
	eng.recordEntry(ctx, w.ID, "devnet", round.RoundSlot, 0, 1, 0, 10, false, false, "commit", &sel0, "wide", 0.01, 0, 0, randSalt(), "sig3", custody.LedgerConfirmed)
	eng.recordEntry(ctx, w.ID, "devnet", round.RoundSlot, 0, 2, 3, 11, false, false, "commit", &sel2, "wide", 0.01, 0, 0, randSalt(), "sig4", custody.LedgerConfirmed)
	_ = eng.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND round_slot = ? AND kind = 'commit' AND revealed = 0`, w.ID, int64(round.RoundSlot)).Scan(&remainingUnrevealed)
	if remainingUnrevealed != 2 {
		t.Fatalf("expected 2 seeded unrevealed entries before ReconcileForStop, got %d", remainingUnrevealed)
	}
	res, err := eng.ReconcileForStop(ctx, ReconcileStopRequest{Cluster: "devnet", WalletID: w.ID})
	if err != nil {
		t.Fatalf("ReconcileForStop: %v", err)
	}
	_ = eng.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND round_slot = ? AND kind = 'commit' AND revealed = 0`, w.ID, int64(round.RoundSlot)).Scan(&remainingUnrevealed)
	if remainingUnrevealed != 0 {
		t.Fatalf("expected ReconcileForStop to reveal all pages cleanly (actions=%+v, remaining=%d)", res.Actions, remainingUnrevealed)
	}
}

func TestSubmitCommitWriteAheadSaltDurability(t *testing.T) {
	t.Parallel()
	ctx, cs, eng, w := setupWave1MiningTestHarness(t, func() time.Time { return time.Unix(1796066400, 0) })

	// Case A: Pre-broadcast failure (no TxSignature returned) must remove write-ahead rows cleanly.
	fault := &wave1FaultCustody{
		Service: cs,
		onExec: func(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
			return custody.LedgerEntry{}, errors.New("simulation failed before broadcast")
		},
	}
	eng.custody = fault

	sel2 := uint8(2)
	_, _, err := eng.SubmitCommit(ctx, CommitRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		AmountSOL:  0.02,
		Selection:  &sel2,
		StrategyID: "center",
	})
	if err == nil {
		t.Fatal("expected pre-broadcast failure error")
	}
	var cnt int
	_ = eng.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND kind = 'commit'`, w.ID).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected write-ahead rows cleaned up on pre-broadcast failure, got count=%d", cnt)
	}

	// Case B: Mid-broadcast failure with TxSignature present must retain sealed salt & signature in SQLite!
	fault.onExec = func(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
		// Verify write-ahead row already exists BEFORE ExecuteNativeReview finishes!
		var preCnt int
		_ = eng.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_entries WHERE wallet_id = ? AND status = 'broadcasting' AND salt_hex != ''`, walletID).Scan(&preCnt)
		if preCnt != 1 {
			t.Fatalf("expected 1 write-ahead row with sealed salt persisted BEFORE broadcast, got %d", preCnt)
		}
		return custody.LedgerEntry{
			ID:          "led-midcrash",
			TxSignature: "sigMidBroadcast1111111111111111111111111",
			State:       custody.LedgerBroadcast,
		}, errors.New("confirmation timeout after broadcast")
	}
	_, led, err := eng.SubmitCommit(ctx, CommitRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		AmountSOL:  0.02,
		Selection:  &sel2,
		StrategyID: "center",
	})
	if err == nil || led == nil || led.TxSignature == "" {
		t.Fatalf("expected timeout error alongside broadcast ledger entry, got led=%+v err=%v", led, err)
	}
	var retainedSig, retainedSalt string
	if qErr := eng.db.QueryRowContext(ctx, `SELECT tx_signature, salt_hex FROM mining_entries WHERE wallet_id = ? AND kind = 'commit' LIMIT 1`, w.ID).Scan(&retainedSig, &retainedSalt); qErr != nil {
		t.Fatalf("expected retained write-ahead commit row: %v", qErr)
	}
	if retainedSig != "sigMidBroadcast1111111111111111111111111" || retainedSalt == "" {
		t.Fatalf("unexpected retained write-ahead values: sig=%q salt=%q", retainedSig, retainedSalt)
	}
}

func TestSubmitStakeExactAmountAtomsNoFloatDrift(t *testing.T) {
	t.Parallel()
	ctx, cs, eng, w := setupWave1MiningTestHarness(t, nil)
	spy := &wave1FaultCustody{Service: cs}
	eng.custody = spy

	// Large exact integer atoms where float64(x * 1e9) loses precision.
	exactAtoms := "9007199254740993"
	if _, _, err := eng.SubmitStake(ctx, StakeActionRequest{
		WalletID:    w.ID,
		Cluster:     "devnet",
		AmountSAT:   9007199.254740992, // intentionally 1 atom drifted float!
		AmountAtoms: exactAtoms,
	}); err != nil {
		t.Fatalf("SubmitStake with AmountAtoms failed: %v", err)
	}
	if len(spy.recordedCreate) != 1 || spy.recordedCreate[0].WENMining == nil {
		t.Fatalf("expected recorded PrepareReview call")
	}
	if got := spy.recordedCreate[0].WENMining.SatAmountAtoms; got != 9007199254740993 {
		t.Fatalf("expected exact SatAmountAtoms=9007199254740993, got %d", got)
	}

	for _, bad := range []string{"0", "-5", "1.5", "not-a-number"} {
		if _, _, err := eng.SubmitStake(ctx, StakeActionRequest{
			WalletID:    w.ID,
			Cluster:     "devnet",
			AmountAtoms: bad,
		}); err == nil {
			t.Fatalf("expected invalid AmountAtoms %q to fail", bad)
		}
	}
}

func TestReadGlobalSnapshotSysvarClockOffsetAndClamp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	localNow := int64(1_796_066_400)
	var reportedChainOffset int64 = 120 // first +120s, then +9999s -> clamped to +600s

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var res any
		if body.Method == "getMultipleAccounts" {
			var addrs []string
			_ = json.Unmarshal(body.Params[0], &addrs)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				if a == sysvarClockPubkey {
					clk := make([]byte, 40)
					binary.LittleEndian.PutUint64(clk[32:40], uint64(localNow+reportedChainOffset))
					vals = append(vals, map[string]any{
						"owner":    "Sysvar1111111111111111111111111111111111111",
						"lamports": 1_000_000,
						"data":     []string{base64.StdEncoding.EncodeToString(clk), "base64"},
					})
				} else {
					vals = append(vals, nil)
				}
			}
			res = map[string]any{"context": map[string]any{"slot": 777}, "value": vals}
		} else {
			res = map[string]any{"value": []any{}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
		Now:          func() time.Time { return time.Unix(localNow, 0) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	bind := eng.resolveClusterBinding(ctx, "devnet")
	_ = eng.readGlobalSnapshot(ctx, "devnet", "", bind)
	if got := eng.chainClockOffsetSec.Load(); got != 120 {
		t.Fatalf("expected SysvarC1ock offset +120s, got %d", got)
	}
	if gotNow := eng.chainNowUnix(); gotNow != localNow+120 {
		t.Fatalf("expected chainNowUnix=%d, got %d", localNow+120, gotNow)
	}

	// Verify extreme skew gets clamped to +/-600s and lastObservedSlot recorded context.slot.
	reportedChainOffset = 9_999
	eng.invalidateRPCCache("devnet")
	_ = eng.readGlobalSnapshot(ctx, "devnet", "", bind)
	if got := eng.chainClockOffsetSec.Load(); got != 600 {
		t.Fatalf("expected clamped offset 600s, got %d", got)
	}
	eng.cacheMu.RLock()
	obsSlot := eng.lastObservedSlot["devnet"]
	eng.cacheMu.RUnlock()
	if obsSlot != 777 {
		t.Fatalf("expected lastObservedSlot=777, got %d", obsSlot)
	}
}

func TestSubmitClaimAllPreChecksATAAndContinuesOnError(t *testing.T) {
	t.Parallel()
	ctx, cs, _, w := setupWave1MiningTestHarness(t, nil)

	var satATA, btcATA string
	srv := httptest.NewServer(http.HandlerFunc(func(wResp http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var res any
		if body.Method == "getMultipleAccounts" {
			var addrs []string
			_ = json.Unmarshal(body.Params[0], &addrs)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				switch a {
				case satATA:
					vals = append(vals, map[string]any{
						"owner":    custody.SolanaTokenProgram,
						"lamports": 2_039_280,
						"data":     []string{base64.StdEncoding.EncodeToString(make([]byte, 165)), "base64"},
					})
				case btcATA:
					vals = append(vals, nil) // missing BTC ATA -> CreateATA must stay true!
				default:
					vals = append(vals, nil)
				}
			}
			res = map[string]any{"context": map[string]any{"slot": 900}, "value": vals}
		} else {
			res = []any{}
		}
		wResp.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(wResp).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
	}))
	defer srv.Close()

	// Disable fixture ONLY temporarily or use non-fixture ClaimAll via fixture=false + mocked custody?
	// We test both live ATA pre-check path and error tolerance using non-fixture engine with stubbed custody!
	engLive, err := NewEngine(Config{
		DataDir:      filepath.Join(t.TempDir(), "live"),
		Custody:      cs,
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engLive.Close()

	bind := engLive.resolveClusterBinding(ctx, "devnet")
	if satATA, err = onchain.WENMiningAssociatedTokenAddress(w.PublicKey, bind.Mint); err != nil {
		t.Fatal(err)
	}
	if btcATA, err = onchain.WENMiningAssociatedTokenAddress(w.PublicKey, bind.BTCMint); err != nil {
		t.Fatal(err)
	}

	// Seed a settled claimable round item in cache so ListClaimableItemsForCluster returns SOL, SAT, BTC claimables.
	seedItems := []ClaimableRoundItem{
		{
			RoundSlot:   321,
			ShardID:     0,
			Page:        0,
			EntryRow:    0,
			SolLamports: 15_000_000,
			VestedAtoms: 2_000_000_000,
			BtcAtoms:    50_000,
		},
	}
	engLive.cacheMu.Lock()
	engLive.roundItemsCache["devnet:"+w.ID] = cachedRoundItems{
		fetchedAt:      time.Now().UTC().Unix(),
		cluster:        "devnet",
		walletID:       w.ID,
		allItems:       seedItems,
		claimableItems: seedItems,
	}
	engLive.cacheMu.Unlock()

	fault := &wave1FaultCustody{
		Service: cs,
		onPrepare: func(req custody.PrepareReviewRequest) error {
			if req.Operation == custody.MiningOpClaim {
				return errors.New("simulated SOL claim failure")
			}
			return nil
		},
		onExec: func(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
			return custody.LedgerEntry{ID: "led-" + reviewID, TxSignature: "sigClaimOK111", State: custody.LedgerConfirmed}, nil
		},
		onReadAccounts: func(addrs []string) (custody.WalletAccountsRPCResult, error) {
			out := custody.WalletAccountsRPCResult{
				Cluster:     "devnet",
				RPCHost:     "https://devnet.helius-rpc.com",
				ContextSlot: 900,
				Accounts:    make([][]byte, len(addrs)),
				Owners:      make([]string, len(addrs)),
				Lamports:    make([]uint64, len(addrs)),
			}
			for i, a := range addrs {
				if a == satATA {
					out.Accounts[i] = make([]byte, 165)
					out.Owners[i] = custody.SolanaTokenProgram
					out.Lamports[i] = 2_039_280
				}
			}
			return out, nil
		},
		onReadTxDeltas: func(txSig, owner string) (custody.TxBalanceDeltas, error) {
			return custody.TxBalanceDeltas{}, nil
		},
	}
	engLive.custody = fault

	ledgers, claimErr := engLive.SubmitClaimAll(ctx, ClaimAllRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		Autonomous: true,
	})
	if claimErr == nil || !strings.Contains(claimErr.Error(), "simulated SOL claim failure") {
		t.Fatalf("expected joined SOL failure error, got %v", claimErr)
	}
	if len(ledgers) != 2 {
		t.Fatalf("expected SAT and BTC claims to continue and succeed (2 ledgers), got %d (%+v)", len(ledgers), ledgers)
	}
	var sawSat, sawBtc bool
	for _, pr := range fault.recordedCreate {
		if pr.WENMining == nil {
			continue
		}
		if pr.Operation == custody.MiningOpClaimSat || pr.Operation == custody.MiningOpClaimSatBatch {
			sawSat = true
			if pr.WENMining.CreateATA {
				t.Fatalf("expected CreateATA=false for existing satATA")
			}
		}
		if pr.Operation == custody.MiningOpClaimBtc || pr.Operation == custody.MiningOpClaimBtcBatch {
			sawBtc = true
			if !pr.WENMining.CreateATA {
				t.Fatalf("expected CreateATA=true for missing btcATA")
			}
		}
	}
	if !sawSat || !sawBtc {
		t.Fatalf("expected both SAT and BTC PrepareReview calls (sat=%v btc=%v)", sawSat, sawBtc)
	}
}

func TestWSNotificationDebouncesAndPreservesFcodCache(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	eng.cacheMu.Lock()
	eng.globalCache["devnet:prog:led"] = cachedGlobalSnapshot{fetchedAt: time.Now().UTC().Unix(), cluster: "devnet"}
	eng.fcodCache["devnet:w1"] = cachedFcodState{fetchedAt: time.Now().UTC().Unix(), state: FcodStakingState{Cluster: "devnet", Configured: true}}
	eng.cacheMu.Unlock()

	// Schedule burst of WS notifications; timer debounces to 3000ms without immediately expiring globalCache.
	eng.scheduleWSInvalidation("devnet")
	time.Sleep(100 * time.Millisecond)
	eng.scheduleWSInvalidation("devnet")

	eng.cacheMu.RLock()
	globalDuring, hasGlobalDuring := eng.globalCache["devnet:prog:led"]
	eng.cacheMu.RUnlock()
	if !hasGlobalDuring || globalDuring.fetchedAt == 0 {
		t.Fatalf("expected globalCache to remain warm during debounce window (exists=%v fetchedAt=%d)", hasGlobalDuring, globalDuring.fetchedAt)
	}

	// Wait for debounced invalidation to fire; globalCache must expire in-place (fetchedAt==0) while fcodCache stays preserved!
	deadline := time.Now().Add(4500 * time.Millisecond)
	for time.Now().Before(deadline) {
		eng.cacheMu.RLock()
		cur, stillThere := eng.globalCache["devnet:prog:led"]
		eng.cacheMu.RUnlock()
		if !stillThere || cur.fetchedAt == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	eng.cacheMu.RLock()
	globalAfter, hasGlobalAfter := eng.globalCache["devnet:prog:led"]
	_, fcodAfter := eng.fcodCache["devnet:w1"]
	eng.cacheMu.RUnlock()
	if !hasGlobalAfter || globalAfter.fetchedAt != 0 {
		t.Fatalf("expected debounced WS invalidation to expire globalCache in-place (exists=%v fetchedAt=%d)", hasGlobalAfter, globalAfter.fetchedAt)
	}
	if !fcodAfter {
		t.Fatalf("expected WEN WS notification NOT to wipe independent fcodCache")
	}
}

func buildTestPageAccountBytes(t *testing.T, ledger, rentPayer, rowOwner string, slot uint64, index uint32, selections []uint8, amountLamports uint64) []byte {
	t.Helper()
	var body bytes.Buffer
	writeKey := func(addr string) {
		k, err := onchain.Key(addr)
		if err != nil {
			t.Fatal(err)
		}
		body.Write(k)
	}
	writeKey(ledger)
	writeKey(rentPayer)
	var b8 [8]byte
	var b4 [4]byte
	binary.LittleEndian.PutUint64(b8[:], slot)
	body.Write(b8[:])
	binary.LittleEndian.PutUint32(b4[:], index)
	body.Write(b4[:])
	body.WriteByte(uint8(len(selections)))
	for i, sel := range selections {
		writeKey(rowOwner)
		binary.LittleEndian.PutUint64(b8[:], uint64(i+1))
		body.Write(b8[:])
		binary.LittleEndian.PutUint64(b8[:], amountLamports)
		body.Write(b8[:])
		body.Write(make([]byte, 32)) // commitment
		body.WriteByte(1)            // optU8 Some
		body.WriteByte(sel)
		body.Write(make([]byte, 7*8)) // 7 uint64 fields
		body.WriteByte(0)             // Exact bool
		body.Write(make([]byte, 3*8)) // 3 uint64 fields
		body.Write([]byte{0, 0, 0})   // SolClaimed, BtcClaimed, LpReclaimed
	}
	out := make([]byte, onchain.WENMiningSpacePage)
	copy(out[:8], onchain.WENMiningMagicPage)
	binary.LittleEndian.PutUint32(out[8:12], uint32(body.Len()))
	copy(out[12:], body.Bytes())
	return out
}

func TestReadRevealedCrowdDepthAggregatesBuckets(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	prog := onchain.WENMiningDevnetProgramID
	ledger := onchain.WENMiningDevnetLedgerID
	slot := uint64(888)
	rkAddr, err := onchain.WENMiningRoundPDA(prog, ledger, slot)
	if err != nil {
		t.Fatal(err)
	}
	pg0Addr, err := onchain.WENMiningPagePDA(prog, rkAddr, 0)
	if err != nil {
		t.Fatal(err)
	}
	pgBytes := buildTestPageAccountBytes(t, ledger, onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetProgramID, slot, 0, []uint8{0, 2, 2, 4}, 250_000_000)

	var pageFetchCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var res any
		if body.Method == "getMultipleAccounts" {
			pageFetchCalls++
			var addrs []string
			_ = json.Unmarshal(body.Params[0], &addrs)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				if a == pg0Addr {
					vals = append(vals, map[string]any{
						"owner":    prog,
						"lamports": 1_000_000,
						"data":     []string{base64.StdEncoding.EncodeToString(pgBytes), "base64"},
					})
				} else {
					vals = append(vals, nil)
				}
			}
			res = map[string]any{"context": map[string]any{"slot": 555}, "value": vals}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	rk := &onchain.WENMiningRoundAccount{Slot: slot, Count: 4, ShardCount: 0}
	pools, sum, hasData := eng.readRevealedCrowdDepth(ctx, "devnet", rk, nil)
	if !hasData || sum != 1.0 {
		t.Fatalf("expected hasData=true totalRevealed=1.0 SOL, got hasData=%v sum=%v pools=%v", hasData, sum, pools)
	}
	if pools[0] != 0.25 || pools[2] != 0.50 || pools[4] != 0.25 || pools[1] != 0 || pools[3] != 0 {
		t.Fatalf("unexpected revealed bucket aggregation: %+v", pools)
	}
	// Second read within 10s TTL hits revealedDepthCache (0 extra RPC calls).
	_, _, _ = eng.readRevealedCrowdDepth(ctx, "devnet", rk, nil)
	if pageFetchCalls != 1 {
		t.Fatalf("expected revealedDepthCache to coalesce repeat calls (got %d)", pageFetchCalls)
	}
}
