package wenmining

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

type stubBroadcastOnlyCustody struct {
	*custody.Service
	forceState string
}

func (s *stubBroadcastOnlyCustody) ExecuteNativeReview(ctx context.Context, walletID, reviewID, actor string) (custody.LedgerEntry, error) {
	entry, err := s.Service.ExecuteNativeReview(ctx, walletID, reviewID, actor)
	if err != nil {
		return entry, err
	}
	if s.forceState != "" {
		entry.State = s.forceState
	}
	return entry, nil
}

func TestSubmitRevealDoesNotMarkRevealedOnUnconfirmedBroadcast(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cs, err := custody.NewService(custody.Config{DataDir: dir, FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	w, err := cs.CreateNativeWallet(t.Context(), "RevealGuard", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := custody.WalletPolicy{
		Role:         custody.RoleMining,
		ApprovalMode: custody.ApprovalBoundedAuto,
		Operations:   custody.AllMiningOperations(),
		Programs:     []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap:       custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 200_000_000, MaxDailyRaw: 500_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 200_000_000,
			MaxDailySOLLamports:   500_000_000,
		},
	}
	if _, err := cs.UpdatePolicy(t.Context(), w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	stub := &stubBroadcastOnlyCustody{Service: cs, forceState: custody.LedgerBroadcast}
	eng, err := NewEngine(Config{
		DataDir:     dir,
		Custody:     stub,
		FixtureMode: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	saltHex := hex.EncodeToString(make([]byte, 32))
	sel := uint8(2)
	eng.recordEntry(t.Context(), w.ID, "devnet", 77, 0, 0, 0, 1, false, false, "commit", &sel, "wide", 0.02, 0, 0, saltHex, "sig_commit", custody.LedgerConfirmed)

	// 1. Broadcast-only reveal MUST NOT flip revealed = 1 in SQLite (prevents 10% forfeiture if dropped).
	_, led, err := eng.SubmitReveal(t.Context(), RevealRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		RoundSlot:  77,
		ShardID:    0,
		Page:       0,
		EntryRow:   0,
		Selection:  sel,
		SaltHex:    saltHex,
		Autonomous: true,
	})
	if err != nil {
		t.Fatalf("SubmitReveal broadcast: %v", err)
	}
	if led == nil || led.State != custody.LedgerBroadcast {
		t.Fatalf("expected LedgerBroadcast, got %+v", led)
	}
	var revealed int
	if err := eng.db.QueryRowContext(t.Context(), `SELECT revealed FROM mining_entries WHERE wallet_id = ? AND round_slot = 77 AND kind = 'commit'`, w.ID).Scan(&revealed); err != nil {
		t.Fatal(err)
	}
	if revealed != 0 {
		t.Fatalf("expected revealed=0 after unconfirmed broadcast, got %d", revealed)
	}

	// 2. Confirmed reveal MUST flip revealed = 1.
	stub.forceState = custody.LedgerConfirmed
	_, led2, err := eng.SubmitReveal(t.Context(), RevealRequest{
		WalletID:   w.ID,
		Cluster:    "devnet",
		RoundSlot:  77,
		ShardID:    0,
		Page:       0,
		EntryRow:   0,
		Selection:  sel,
		SaltHex:    saltHex,
		Autonomous: true,
	})
	if err != nil {
		t.Fatalf("SubmitReveal confirmed: %v", err)
	}
	if led2 == nil || led2.State != custody.LedgerConfirmed {
		t.Fatalf("expected LedgerConfirmed, got %+v", led2)
	}
	if err := eng.db.QueryRowContext(t.Context(), `SELECT revealed FROM mining_entries WHERE wallet_id = ? AND round_slot = 77 AND kind = 'commit'`, w.ID).Scan(&revealed); err != nil {
		t.Fatal(err)
	}
	if revealed != 1 {
		t.Fatalf("expected revealed=1 after confirmed reveal, got %d", revealed)
	}
}

func TestFetchRemoteFcodStateDevnetLiveSchema(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"schema":     "wen-fcod-staking-state/1",
			"configured": true,
			"mode":       "devnet-live",
			"programId":  "FcodProg11111111111111111111111111111111111",
			"fcodMint":   "FcodMint11111111111111111111111111111111111",
			"xfcodMint":  "XfcodMint1111111111111111111111111111111111",
			"vaultState": "VaultState111111111111111111111111111111111",
			"fcodVault":  "FcodVault1111111111111111111111111111111111",
			"vault": map[string]any{
				"paused":             false,
				"decimals":           9,
				"exitFeeBps":         25,
				"streamEndTs":        1790000000,
				"streamDurationSecs": 604800,
				"epochCount":         "4",
			},
			"projection": map[string]any{
				"exchangeRate":        1.0825,
				"effectiveAssetsFcod": "2165000000000",
				"streamRemainingFcod": "100000000000",
				"xfcodSupply":         "2000000000000",
				"totalShares":         "2000000000000",
				"annualizedApyPct":    14.5,
			},
			"walletBalances": map[string]any{
				"fcodAtoms":  "500000000000",
				"xfcodAtoms": "250000000000",
			},
			"recentBuybacks": []map[string]any{
				{
					"signature":    "sig_bb_1",
					"blockTime":    1789900000,
					"buybackSol":   3.5,
					"fcodStreamed": 42000.0,
					"epoch":        4,
					"source":       "buyback",
				},
			},
		})
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		HTTPClient:        srv.Client(),
		ProtocolStatsURLs: map[string][]string{"devnet": {srv.URL + "/__wen/mining-read/protocol-stats"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// fcodStateEndpoints derives /__wen/fcod-staking/state from ProtocolStatsURLs cleanly without touching env.
	st, ok := eng.fetchRemoteFcodState(t.Context(), "devnet", "Owner11111111111111111111111111111111111111", 1789950000)
	if !ok {
		t.Fatal("expected fetchRemoteFcodState ok")
	}
	if st.Mode != "live" || st.ExchangeRate != 1.0825 || st.EffectiveAssetsAtoms != "2165000000000" || st.TotalSharesAtoms != "2000000000000" {
		t.Fatalf("unexpected parsed FCOD state: %+v", st)
	}
	if st.WalletFcodBalance != 500 || st.WalletXfcodBalance != 250 || st.AnnualizedApyPct != 14.5 {
		t.Fatalf("expected walletBalances & projection APY parsed, got fcod=%v xfcod=%v apy=%v", st.WalletFcodBalance, st.WalletXfcodBalance, st.AnnualizedApyPct)
	}
	if len(st.Buybacks) != 1 || st.Buybacks[0].SolSpent != 3.5 || st.Buybacks[0].FcodBought != 42000 {
		t.Fatalf("expected recentBuybacks parsed, got %+v", st.Buybacks)
	}
}

func TestSyncWalletLedgerDevnetEndpointAndBody(t *testing.T) {
	t.Parallel()
	var gotOrigin string
	var gotBody map[string]any
	var requestNumber atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotOrigin = r.Header.Get("Origin")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		if _, hasLimit := gotBody["limit"]; hasLimit {
			http.Error(w, "unexpected field limit", http.StatusBadRequest)
			return
		}
		owner := gotBody["wallet"]
		slot := "101"
		switch requestNumber.Add(1) {
		case 3:
			http.Error(w, "untrusted detail", http.StatusTooManyRequests)
			return
		case 4:
			_ = json.NewEncoder(w).Encode(map[string]any{"schema": wenWalletLedgerSchema, "wallet": owner, "rounds": []map[string]any{{"roundSlot": "1940", "entries": 5, "stakeLamports": "60000000", "returnedLamports": "60000001"}}})
			return
		case 2:
			owner = strings.Repeat("f", 64)
			slot = "102"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"schema": wenWalletLedgerSchema, "wallet": owner,
			"rounds": []map[string]any{
				{"roundSlot": slot, "start": 1789900000, "phase": "normal", "winningRange": 2, "winningLetter": "C", "stakeLamports": "60000000", "returnedLamports": "55440000", "entries": 5,
					"completePrincipal": true, "fallbackPaidLamports": "3240000",
					"rangeStakeLamports": []string{"12000000", "12000000", "12000000", "12000000", "12000000"}},
			},
		})
	}))
	defer srv.Close()

	cs, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	w, err := cs.CreateNativeWallet(t.Context(), "LedgerSync", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		Custody:           cs,
		HTTPClient:        srv.Client(),
		ProtocolStatsURLs: map[string][]string{"devnet": {srv.URL + "/__wen/mining-read/protocol-stats"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Default devnet protocolStatsEndpoints must point to devnet.app.wen.network when unconfigured.
	defaultEng, err := NewEngine(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer defaultEng.Close()
	devURLs, _ := defaultEng.protocolStatsEndpoints("devnet")
	if len(devURLs) == 0 || devURLs[0] != "https://devnet.app.wen.network/__wen/mining-read/protocol-stats" {
		t.Fatalf("expected devnet.app.wen.network default, got %v", devURLs)
	}

	rounds, err := eng.SyncWalletLedger(t.Context(), "devnet", w.ID, true)
	if err != nil {
		t.Fatalf("SyncWalletLedger: %v", err)
	}
	if len(rounds) != 1 || rounds[0].RoundSlot != 101 {
		t.Fatalf("expected 1 synced round, got %+v", rounds)
	}
	var fields map[string]any
	encoded, _ := json.Marshal(rounds[0])
	if err := json.Unmarshal(encoded, &fields); err != nil || fields["completePrincipal"] != true || fields["fallbackPaidLamports"] != "3240000" || fields["stakeLamports"] != "60000000" {
		t.Fatalf("missing archived principal or verified fallback: %s", encoded)
	}
	if gotOrigin != srv.URL {
		t.Fatalf("expected Origin=%q, got %q", srv.URL, gotOrigin)
	}
	if _, hasLimit := gotBody["limit"]; hasLimit {
		t.Fatalf("SyncWalletLedger must not send forbidden limit field: %+v", gotBody)
	}
	again, err := eng.SyncWalletLedger(t.Context(), "devnet", w.ID, true)
	if err == nil || !strings.Contains(err.Error(), "wallet mismatch") || len(again) != 1 || again[0].RoundSlot != 101 {
		t.Fatalf("wrong wallet contaminated local archive: %v %+v", err, again)
	}
	for _, reason := range []string{"HTTP 429", "round #1940"} {
		cached, err := eng.SyncWalletLedger(t.Context(), "devnet", w.ID, true)
		if err == nil || !strings.Contains(err.Error(), reason) || strings.Contains(err.Error(), "untrusted detail") || strings.Contains(err.Error(), w.PublicKey) || len(cached) != 1 || cached[0].FallbackPaidLamports != "3240000" {
			t.Fatalf("expected safe %s diagnostic and intact cache, got %v", reason, err)
		}
	}
}

func TestSelectBestCommitShardCapacityErrorsAndSelfKeeperBackoff(t *testing.T) {
	t.Parallel()
	// 1. All shards full -> explicit error instead of returning (0, 0).
	fullCnt := uint32(onchain.WENMiningMaxPagesPerShard * onchain.WENMiningPageEntries)
	rk := &onchain.WENMiningRoundAccount{ShardCount: 2}
	shards := map[uint8]*onchain.WENMiningRoundShardAccount{
		0: {ShardID: 0, Count: fullCnt},
		1: {ShardID: 1, Count: fullCnt},
	}
	if _, _, err := selectBestCommitShard(rk, shards, 0, false, 1); err == nil {
		t.Fatal("expected error when all shards are at capacity")
	}
	// 2. Unsharded round at 768*8=6144 capacity -> explicit error.
	unshardedFull := &onchain.WENMiningRoundAccount{ShardCount: 0, Count: uint32(onchain.WENMiningMaxUnshardedPages * onchain.WENMiningPageEntries)}
	if _, _, err := selectBestCommitShard(unshardedFull, nil, 0, false, 1); err == nil {
		t.Fatal("expected error when unsharded round is at capacity")
	}
	// 3. Self-Keeper backoff: error streak caps at 30s normally, 5s inside reveal window, >=30s when paused.
	now := time.Unix(1_800_000_000, 0).UTC()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	eng.keeperMu.Lock()
	eng.lastKeeperStatus.SweptWallets = 1
	eng.lastKeeperStatus.PendingClaimsCount = 1
	eng.keeperErrStreak = 5
	eng.keeperMu.Unlock()
	if d := eng.nextKeeperDelay(t.Context(), 10*time.Second); d != 30*time.Second {
		t.Fatalf("expected 30s error backoff, got %v", d)
	}

	eng.keeperMu.Lock()
	eng.lastKeeperStatus.ActiveRoundCommits = 1
	eng.lastKeeperStatus.NextRevealAt = now.Unix() + 10 // rem = 70s -> inside reveal window
	eng.keeperMu.Unlock()
	if d := eng.nextKeeperDelay(t.Context(), 4*time.Second); d != 5*time.Second {
		t.Fatalf("expected 5s reveal-window error backoff cap, got %v", d)
	}

	eng.keeperMu.Lock()
	eng.keeperErrStreak = 0
	eng.keeperRuntimePaused = true
	eng.keeperMu.Unlock()
	if d := eng.nextKeeperDelay(t.Context(), 10*time.Second); d != 30*time.Second {
		t.Fatalf("expected 30s paused-runtime backoff, got %v", d)
	}

	// 4. Per-op claim backoff suppresses retries immediately after failure and clears on success.
	eng.recordKeeperOpOutcome("claim:w1:devnet:sol:10:0:0", false, 1000)
	if !eng.keeperOpBackedOff("claim:w1:devnet:sol:10:0:0", 1005) {
		t.Fatal("expected failed claim op to be backed off at t+5s")
	}
	if eng.keeperOpBackedOff("claim:w1:devnet:sol:10:0:0", 1020) {
		t.Fatal("expected backoff to expire after 15s")
	}
	eng.recordKeeperOpOutcome("claim:w1:devnet:sol:10:0:0", true, 1020)
	if eng.keeperOpBackedOff("claim:w1:devnet:sol:10:0:0", 1021) {
		t.Fatal("expected success to clear backoff")
	}
}

func TestFrozenVaultClaimEscapeStateMachine(t *testing.T) {
	t.Parallel()
	snapFrozen := rpcSnapshot{MinerBTCVaultFrozen: true}
	rkPartialPreGrace := onchain.WENMiningRoundAccount{
		Start:             1_000_000,
		MinerBtcTotal:     500_000,
		MinerBtcRemaining: 250_000,
	}
	// Pre-grace frozen vault with MinerBtcTotal > 0: must NOT claim SolEscape or PartialDualEscape.
	if solEsc, partialDual := computeClaimEscapeFlags(snapFrozen, rkPartialPreGrace, 1_001_000); solEsc || partialDual {
		t.Fatalf("expected frozen partial vault pre-grace solEsc=false partialDual=false, got %v/%v", solEsc, partialDual)
	}
	// Post-grace (Start + 720 + 86400 elapsed): unlocks full SolEscape and disables PartialDualEscape.
	if solEsc, partialDual := computeClaimEscapeFlags(snapFrozen, rkPartialPreGrace, 1_000_000+720+86_400); !solEsc || partialDual {
		t.Fatalf("expected frozen vault post-grace solEsc=true partialDual=false, got %v/%v", solEsc, partialDual)
	}
	// Unfrozen partial conversion with MinerBtcRemaining > 0 + MinerBtcTotal > 0 -> PartialDualEscape after grace.
	if solEsc, partialDual := computeClaimEscapeFlags(rpcSnapshot{MinerBTCVaultFrozen: false}, rkPartialPreGrace, 1_000_000+720+86_400); solEsc || !partialDual {
		t.Fatalf("expected unfrozen partial post-grace solEsc=false partialDual=true, got %v/%v", solEsc, partialDual)
	}
}

func TestFcodRedeemAllowedWhenVaultPaused(t *testing.T) {
	t.Setenv("FASED_FCOD_DEVNET_STAKING_PROGRAM_ID", onchain.WENMiningDevnetProgramID)
	t.Setenv("FASED_FCOD_DEVNET_MINT", onchain.WENMiningDevnetBTCMint)
	ctx := context.Background()
	cs, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	w, err := cs.CreateNativeWallet(ctx, "FCOD Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := custody.WalletPolicy{
		Role:         custody.RoleMining,
		ApprovalMode: custody.ApprovalBoundedAuto,
		Operations:   custody.AllMiningOperations(),
		Programs:     []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaToken2022, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap:       custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 200_000_000, MaxDailyRaw: 500_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 200_000_000,
			MaxDailySOLLamports:   500_000_000,
		},
	}
	if _, err := cs.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}
	eng, err := NewEngine(Config{DataDir: t.TempDir(), Custody: cs, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Cache a paused FcodStakingState and ensure deposit fails closed while redeem is allowed past pause gate.
	nowSec := eng.now().UTC().Unix()
	eng.cacheMu.Lock()
	eng.fcodCache["devnet:"+w.PublicKey] = cachedFcodState{
		fetchedAt: nowSec,
		state: FcodStakingState{
			Cluster:  "devnet",
			Paused:   true,
			Decimals: 9,
		},
	}
	eng.cacheMu.Unlock()

	if _, _, dErr := eng.SubmitFcodStakeAction(ctx, "deposit", FcodStakeActionRequest{
		WalletID:      w.ID,
		Cluster:       "devnet",
		Amount:        2,
		DryRunPreview: true,
	}); dErr == nil || dErr.Error() != "FCOD staking vault is currently paused" {
		t.Fatalf("expected paused deposit rejection, got %v", dErr)
	}
	if rev, _, rErr := eng.SubmitFcodStakeAction(ctx, "redeem", FcodStakeActionRequest{
		WalletID:      w.ID,
		Cluster:       "devnet",
		Amount:        2,
		DryRunPreview: true,
	}); rErr != nil || rev.ID == "" {
		t.Fatalf("expected instant redeem to bypass vault pause gate cleanly, got rev=%+v err=%v", rev, rErr)
	}
}
