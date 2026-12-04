package wenmining

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestPlanTier2FallbackStepWithALT16Shards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	eng, err := NewEngine(Config{DataDir: t.TempDir(), Custody: svc, FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	rk := onchain.WENMiningRoundAccount{
		Stage:      0,
		ShardCount: 20,
	}
	reqNoALT, ok := eng.planTier2FallbackStep(ctx, "devnet", "w1", onchain.WENMiningDevnetProgramID, "", 100, rk, nil)
	if !ok || reqNoALT.FallbackStep != "merge_shards" || len(reqNoALT.ShardIDs) != 8 {
		t.Fatalf("expected 8 shards without ALT, got ok=%v req=%+v", ok, reqNoALT)
	}

	var altKey [32]byte
	altKey[0] = 33
	alts := []onchain.AddressLookupTable{{AccountKey: onchain.Base58(altKey[:])}}
	reqALT, ok := eng.planTier2FallbackStepWithALT(ctx, "devnet", "w1", onchain.WENMiningDevnetProgramID, "", 100, rk, nil, alts)
	if !ok || reqALT.FallbackStep != "merge_shards" || len(reqALT.ShardIDs) != 16 || len(reqALT.AddressLookupTables) != 1 {
		t.Fatalf("expected 16 shards with ALT, got ok=%v req=%+v", ok, reqALT)
	}
}

func TestPlanPublicOpenRoundStepTimingGuard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	epoch := int64(1_699_760_400) // divisible by 600; 400 slots earlier than cut
	curIdx := uint64(400)
	cut := epoch + int64(curIdx)*onchain.WENMiningRoundIntervalSec
	prevSlot := uint64(400)
	adminPub := "AdminWallet11111111111111111111111111111111"
	snap := rpcSnapshot{
		Runtime: &onchain.WENMiningRuntimeAccount{
			Epoch:    epoch,
			Admins:   [3]string{adminPub},
			Issuance: onchain.WENMiningIssuanceAccount{LatestSlot: &prevSlot},
		},
		// Active live round right now has Start == cut and Slot == 400; must still plan next slot 401.
		Round: &onchain.WENMiningRoundAccount{
			Slot:       400,
			Start:      cut,
			ShardCount: 8,
		},
	}
	bind := clusterBinding{
		Cluster:   "devnet",
		ProgramID: onchain.WENMiningDevnetProgramID,
		LedgerID:  onchain.WENMiningDevnetLedgerID,
		Enabled:   true,
	}

	// Non-admin public self-keeper must wait until cut+15.
	if _, ok := eng.planPublicOpenRoundStep(ctx, "devnet", "w1", "PubWallet111111111111111111111111111111111", bind, snap, cut+14); ok {
		t.Fatal("expected non-admin OpenRound to wait before cut+15")
	}
	req, ok := eng.planPublicOpenRoundStep(ctx, "devnet", "w1", "PubWallet111111111111111111111111111111111", bind, snap, cut+16)
	if !ok || req.RoundSlot != 401 || req.ShardCount != 8 || req.InnerBps != 0 {
		t.Fatalf("unexpected public OpenRound plan: ok=%v req=%+v", ok, req)
	}

	// Missed previous slot (LatestSlot == 398 while runtime epoch is at curIdx=400) still computes targetSlot=401 (no drift).
	missedSlot := uint64(398)
	snapMissed := snap
	snapMissed.Runtime = &onchain.WENMiningRuntimeAccount{
		Epoch:    epoch,
		Admins:   [3]string{adminPub},
		Issuance: onchain.WENMiningIssuanceAccount{LatestSlot: &missedSlot},
	}
	reqMissed, ok := eng.planPublicOpenRoundStep(ctx, "devnet", "w1", "PubWallet111111111111111111111111111111111", bind, snapMissed, cut+16)
	if !ok || reqMissed.RoundSlot != 401 {
		t.Fatalf("expected non-drifting targetSlot=401 on missed slot, got ok=%v req=%+v", ok, reqMissed)
	}

	// Admin opens at cut+2 with Tag 54 ranges AND preserved ShardCount=8.
	reqAdmin, ok := eng.planPublicOpenRoundStep(ctx, "devnet", "w1", adminPub, bind, snap, cut+2)
	if !ok || reqAdmin.RoundSlot != 401 || reqAdmin.ShardCount != 8 || reqAdmin.InnerBps == 0 || reqAdmin.OuterBps == 0 {
		t.Fatalf("expected admin OpenRound to preserve ShardCount=8 and set ranges, got ok=%v req=%+v", ok, reqAdmin)
	}

	// When snap.Round is nil and active round sits in snap.LiveRaceRound with 16 shards, inherit ShardCount=16.
	snapLiveRace := snap
	snapLiveRace.Round = nil
	snapLiveRace.LiveRaceRound = &onchain.WENMiningRoundAccount{Slot: 400, Start: cut, ShardCount: 16}
	reqLiveRace, ok := eng.planPublicOpenRoundStep(ctx, "devnet", "w1", "PubWallet111111111111111111111111111111111", bind, snapLiveRace, cut+16)
	if !ok || reqLiveRace.ShardCount != 16 {
		t.Fatalf("expected ShardCount=16 from LiveRaceRound when snap.Round is nil, got ok=%v req=%+v", ok, reqLiveRace)
	}

	// Already open next round (Start == cut+600 / Slot == 401) skips.
	snapAlready := snap
	snapAlready.Round = &onchain.WENMiningRoundAccount{Slot: 401, Start: cut + onchain.WENMiningRoundIntervalSec}
	if _, ok := eng.planPublicOpenRoundStep(ctx, "devnet", "w1", "PubWallet111111111111111111111111111111111", bind, snapAlready, cut+16); ok {
		t.Fatal("expected already-open next round to be skipped")
	}
}

func TestRunOracleRelayPassAndReclaimRentOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FixtureMode: true, FastKDF: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	w, err := svc.CreateNativeWallet(ctx, "SelfKeeper Miner", custody.RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := custody.WalletPolicy{
		Role:              custody.RoleMining,
		ApprovalMode:      custody.ApprovalBoundedAuto,
		AutoApproveMaxUSD: 25.0,
		Operations:        custody.AllMiningOperations(),
		Programs:          []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, custody.SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap:            custody.AssetCap{Asset: "solana:native", Symbol: "SOL", Decimals: 9, MaxPerTxRaw: 100_000_000, MaxDailyRaw: 200_000_000},
		Mining: &custody.MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   150_000_000,
			AllowedStrategies:     []string{"wide"},
			AutoClaim:             true,
			AllowFallbackCrank:    true,
			AllowSelfKeeper:       true,
		},
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatal(err)
	}

	progRaw, _ := onchain.Key(onchain.WENMiningDevnetProgramID)
	ledgerRaw, _ := onchain.Key(onchain.WENMiningDevnetLedgerID)
	var progK, ledgerK [32]byte
	copy(progK[:], progRaw)
	copy(ledgerK[:], ledgerRaw)

	var privs [3]ed25519.PrivateKey
	var pubs [3]string
	for i := 0; i < 3; i++ {
		pub, priv, gErr := ed25519.GenerateKey(nil)
		if gErr != nil {
			t.Fatal(gErr)
		}
		privs[i] = priv
		pubs[i] = onchain.Base58(pub)
	}

	eps := make([]string, 3)
	for i := 0; i < 3; i++ {
		idx := uint8(i)
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/oracle/report/800/0" {
				p := buildSignedOracleTestPayload(t, privs[idx], progK, ledgerK, 800, 0, idx, 9_500_000+uint64(idx*50))
				_ = json.NewEncoder(rw).Encode(p)
				return
			}
			http.NotFound(rw, r)
		}))
		defer srv.Close()
		eps[i] = srv.URL
	}

	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		Custody:     svc,
		FixtureMode: true,
		HTTPClient:  &http.Client{Timeout: 2 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	bind := clusterBinding{
		Cluster:   "devnet",
		ProgramID: onchain.WENMiningDevnetProgramID,
		LedgerID:  onchain.WENMiningDevnetLedgerID,
		Enabled:   true,
		Manifest: &onchain.WENMiningVerifiedManifest{
			Compatible: true,
			Payload: onchain.WENMiningManifestPayload{
				Clusters: map[string]onchain.WENMiningManifestCluster{
					"devnet": {OracleEndpoints: eps},
				},
			},
		},
	}
	snap := rpcSnapshot{
		Runtime: &onchain.WENMiningRuntimeAccount{Recorders: [3]string{pubs[0], pubs[1], pubs[2]}},
		Round:   &onchain.WENMiningRoundAccount{Slot: 800, Start: 1_700_000_000, Stage: 0},
	}
	var res walletSweepResult
	eng.runOracleRelayPass(ctx, "devnet", w.ID, bind, snap, 1_700_000_010, &res)
	if res.lastErr != "" || len(res.summaryParts) == 0 {
		t.Fatalf("expected oracle relay submission to succeed, got res=%+v", res)
	}

	// Reclaim rent ordering: skips wrong RentPayer; sharded -> close_shards (ALT 16) -> close_round; unsharded -> close_pages -> close_round.
	if _, ok := eng.planReclaimRoundRentStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", onchain.WENMiningRoundAccount{Stage: 4, RentPayer: "OtherPayer"}, w.PublicKey, nil); ok {
		t.Fatal("expected wrong RentPayer to be skipped")
	}
	var altKey [32]byte
	altKey[0] = 44
	alts := []onchain.AddressLookupTable{{AccountKey: onchain.Base58(altKey[:])}}
	reqShards, ok := eng.planReclaimRoundRentStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", onchain.WENMiningRoundAccount{
		Slot: 790, Stage: 4, RentPayer: w.PublicKey, ShardCount: 20, ActiveShardsMask: 0, ClosedShardsMask: 0,
	}, w.PublicKey, alts)
	if !ok || reqShards.Action != "close_shards" || len(reqShards.ShardIDs) != 16 {
		t.Fatalf("expected close_shards 16 w/ ALT, got ok=%v req=%+v", ok, reqShards)
	}
	reqUnshardedPages, ok := eng.planReclaimRoundRentStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", onchain.WENMiningRoundAccount{
		Slot: 791, Stage: 4, RentPayer: w.PublicKey, Count: 50, ClosedPages: 2,
	}, w.PublicKey, nil)
	if !ok || reqUnshardedPages.Action != "close_pages" || len(reqUnshardedPages.Pages) != 4 {
		t.Fatalf("expected close_pages 4 pages, got ok=%v req=%+v", ok, reqUnshardedPages)
	}
	reqCloseRound, ok := eng.planReclaimRoundRentStep(ctx, "devnet", w.ID, onchain.WENMiningDevnetProgramID, "", onchain.WENMiningRoundAccount{
		Slot: 792, Stage: 4, RentPayer: w.PublicKey, Count: 8, ClosedPages: 1,
	}, w.PublicKey, nil)
	if !ok || reqCloseRound.Action != "close_round" {
		t.Fatalf("expected close_round once pages closed, got ok=%v req=%+v", ok, reqCloseRound)
	}
}
