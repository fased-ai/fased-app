package wenmining

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func TestInvalidateGlobalRPCCachePreservesWalletAndRoundItems(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	eng.cacheMu.Lock()
	eng.globalCache["devnet:k"] = cachedGlobalSnapshot{
		cluster:   "devnet",
		fetchedAt: 100,
		data: rpcSnapshot{
			Runtime: &onchain.WENMiningRuntimeAccount{Epoch: 1795800000},
			Round:   &onchain.WENMiningRoundAccount{Slot: 7, ShardCount: 3},
		},
	}
	eng.revealedDepthCache["devnet:1:0"] = cachedRevealedDepth{fetchedAt: 100, hasData: true}
	eng.walletCache["devnet:w1"] = cachedWalletOverlay{cluster: "devnet", walletID: "w1", fetchedAt: 100}
	eng.roundItemsCache["devnet:w1"] = cachedRoundItems{cluster: "devnet", walletID: "w1", fetchedAt: 100}
	eng.cacheMu.Unlock()

	eng.invalidateGlobalRPCCache("devnet")

	eng.cacheMu.RLock()
	glob, hasGlobal := eng.globalCache["devnet:k"]
	_, hasDepth := eng.revealedDepthCache["devnet:1:0"]
	_, hasWallet := eng.walletCache["devnet:w1"]
	_, hasItems := eng.roundItemsCache["devnet:w1"]
	eng.cacheMu.RUnlock()

	if !hasGlobal || glob.fetchedAt != 0 {
		t.Fatalf("expected globalCache to expire in-place (has=%v fetchedAt=%d)", hasGlobal, glob.fetchedAt)
	}
	if glob.data.Runtime == nil || glob.data.Runtime.Epoch != 1795800000 || glob.data.Round == nil || glob.data.Round.ShardCount != 3 {
		t.Fatalf("expected globalCache Runtime/ShardCount metadata preserved for prefetch folding")
	}
	if hasDepth {
		t.Fatalf("expected revealedDepthCache to be cleared")
	}
	if !hasWallet || !hasItems {
		t.Fatalf("expected walletCache and roundItemsCache to be preserved (wallet=%v items=%v)", hasWallet, hasItems)
	}
	select {
	case <-eng.keeperWakeCh:
		t.Fatalf("invalidateGlobalRPCCache must not wake SelfKeeper")
	default:
	}
}

func TestListRoundItemsForClusterSharesCacheAndSkipsEmptyDiscoverySlots(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	epoch := int64(1795800000)
	var curNow atomic.Int64
	curNow.Store(epoch + 21*600 + 100) // slot 22

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	kh := sha256.Sum256(pub)
	keyID := hex.EncodeToString(kh[:])

	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, _ := onchain.WENMiningMintPDA(progID, ledgerID)
	btcMint := onchain.WENMiningDevnetBTCMint
	rtAddr, _ := onchain.WENMiningRuntimePDA(progID, ledgerID)
	stAddr, _ := onchain.WENMiningStakingStatePDA(progID, ledgerID)
	trAddr, _ := onchain.WENMiningTreasuryStatePDA(progID, ledgerID)

	settledSlot := uint64(20)
	settledRkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, settledSlot)
	settledPageAddr, _ := onchain.WENMiningShardPagePDA(progID, settledRkAddr, 0, 0)
	// Empty settled slot 19 (stage=3, count=4, but 0 rows owned by walletPub)
	emptySlot := uint64(19)
	emptyRkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, emptySlot)
	emptyPageAddr, _ := onchain.WENMiningShardPagePDA(progID, emptyRkAddr, 0, 0)

	var walletPub string
	var multiCalls atomic.Int32
	var emptyPageFetches atomic.Int32
	transport := testRT(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = custody.SolanaDevnetGenesis
		case "getBalance":
			res = map[string]any{"value": 5_000_000_000}
		case "getMultipleAccounts":
			multiCalls.Add(1)
			var addrs []string
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params[0], &addrs)
			}
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				var acct []byte
				owner := progID
				switch a {
				case progID:
					acct = []byte{2, 0, 0, 0}
					owner = onchain.BPFLoaderUpgradeableID
				case rtAddr:
					acct = buildTestRuntimeFrame(ledgerID, mintID, btcMint, epoch, 1)
				case stAddr:
					acct = buildTestStakingFrame(ledgerID)
				case trAddr:
					acct = buildTestTreasuryFrame(ledgerID, 55_000, 12_500_000_000)
				case settledRkAddr:
					acct = buildTestRoundFrame(ledgerID, settledSlot, epoch-90_000, 3, 2_000_000_000, 50_000_000_000, 100_000_000, 0, 6_000_000, 6_009_000)
				case settledPageAddr:
					if walletPub != "" {
						acct = buildTestPageFrame(ledgerID, settledRkAddr, walletPub, settledSlot, 9, 40_000_000, 38_000_000, 4_000_000_000)
					}
				case emptyRkAddr:
					acct = buildTestRoundFrame(ledgerID, emptySlot, epoch-90_600, 3, 1_000_000_000, 10_000_000_000, 0, 0, 6_000_000, 6_009_000)
				case emptyPageAddr:
					emptyPageFetches.Add(1)
					// Valid page belonging to another wallet (11111111111111111111111111111111)
					acct = buildTestPageFrame(ledgerID, emptyRkAddr, "11111111111111111111111111111111", emptySlot, 1, 10_000_000, 0, 0)
				}
				if acct == nil {
					vals = append(vals, nil)
				} else {
					vals = append(vals, map[string]any{
						"owner":    owner,
						"lamports": 1_000_000,
						"data":     []string{base64.StdEncoding.EncodeToString(acct), "base64"},
					})
				}
			}
			res = map[string]any{"context": map[string]any{"slot": 555}, "value": vals}
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
		}, nil
	})

	payloadBytes, _ := json.Marshal(onchain.WENMiningManifestPayload{
		Schema:             onchain.WENMiningManifestSchema,
		Sequence:           "1",
		IssuedAt:           curNow.Load() - 60,
		ExpiresAt:          curNow.Load() + 86400,
		MinFasedVersion:    "0.5.0",
		ProtocolSchemaHash: onchain.WENMiningProtocolSchemaHash,
		Clusters: map[string]onchain.WENMiningManifestCluster{
			"devnet": {
				Status:            "active",
				GenesisHash:       custody.SolanaDevnetGenesis,
				ProgramID:         progID,
				LedgerID:          ledgerID,
				Mint:              mintID,
				BTCMint:           btcMint,
				ExpectedELFBytes:  onchain.WENMiningDevnetELFBytes,
				ExpectedELFSHA256: onchain.WENMiningDevnetELFSHA256,
			},
		},
	})
	msg := append([]byte(onchain.WENMiningManifestDomain), payloadBytes...)
	envBytes, _ := json.Marshal(onchain.WENMiningManifestEnvelope{
		Version:   1,
		KeyID:     keyID,
		Payload:   json.RawMessage(payloadBytes),
		Signature: ed25519.Sign(priv, msg),
	})
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(envBytes)
	}))
	defer manifestSrv.Close()

	custSvc, err := custody.NewService(custody.Config{
		DataDir:            t.TempDir(),
		FastKDF:            true,
		RPCTransport:       transport,
		ManifestVerifyKeys: map[string]string{keyID: hex.EncodeToString(pub)},
		Now:                func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	w, err := custSvc.CreateNativeWallet(ctx, "Discovery Miner", custody.RoleMining, "https://devnet.helius.test/?api-key=secret-token")
	if err != nil {
		t.Fatal(err)
	}
	walletPub = w.PublicKey

	eng, err := NewEngine(Config{
		DataDir:              t.TempDir(),
		Custody:              custSvc,
		FixtureMode:          false,
		ManifestURLs:         []string{manifestSrv.URL},
		ManifestSyncInterval: time.Hour,
		HTTPClient:           manifestSrv.Client(),
		Now:                  func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	itemsClaimable, err := eng.ListClaimableItemsForCluster(ctx, "devnet", w.ID)
	if err != nil {
		t.Fatalf("ListClaimableItemsForCluster: %v", err)
	}
	if len(itemsClaimable) != 1 {
		t.Fatalf("expected 1 claimable item, got %d", len(itemsClaimable))
	}
	eng.waitBackgroundSync()
	callsAfterFirst := multiCalls.Load()
	fetchesAfterFirst := emptyPageFetches.Load()
	if fetchesAfterFirst < 1 {
		t.Fatalf("expected empty slot 19 page fetched at least once initially, got %d", fetchesAfterFirst)
	}

	// ListSettledItemsForCluster (includeClaimed=true) MUST share the cached superset -> 0 RPC calls!
	itemsAll, err := eng.ListSettledItemsForCluster(ctx, "devnet", w.ID)
	if err != nil {
		t.Fatalf("ListAllRoundItemsForCluster: %v", err)
	}
	if len(itemsAll) != 1 || multiCalls.Load() != callsAfterFirst {
		t.Fatalf("expected includeClaimed=true to hit shared roundItemsCache (len=%d calls=%d vs %d)", len(itemsAll), multiCalls.Load(), callsAfterFirst)
	}

	// Clear only roundItemsCache (simulating TTL expiry or claim mutation), keep emptyDiscoverySlots ->
	// empty slot 19 must NOT be re-scanned!
	eng.invalidateRPCCache("devnet")
	if _, err := eng.ListClaimableItemsForCluster(ctx, "devnet", w.ID); err != nil {
		t.Fatalf("second ListClaimableItemsForCluster: %v", err)
	}
	eng.waitBackgroundSync()
	if emptyPageFetches.Load() != fetchesAfterFirst {
		t.Fatalf("expected emptyDiscoverySlots to prevent re-scanning settled empty slot 19 (got %d vs initial %d)", emptyPageFetches.Load(), fetchesAfterFirst)
	}
}

func TestRunReclaimRentPassCachesNonOwnedSlots(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	epoch := int64(1795800000)
	otherRentPayer := "11111111111111111111111111111111"
	walletPub := "3BowF7jN3sW1h2zY4x5v6u7t8s9r1q2p3n4m5k6jVfwF"
	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	slot18 := uint64(18)
	rk18Addr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, slot18)

	var rpcCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rpcCalls.Add(1)
		rkBytes := buildTestRoundFrame(ledgerID, slot18, epoch, 3, 1_000_000, 10_000, 0, 0, 100, 101)
		// ledgerID was written as RentPayer (otherRentPayer != walletPub)
		_ = otherRentPayer
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"result": map[string]any{
				"value": []any{
					map[string]any{
						"owner":    progID,
						"lamports": 1_000_000,
						"data":     []string{base64.StdEncoding.EncodeToString(rkBytes), "base64"},
					},
				},
			},
		})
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

	if _, err := eng.db.ExecContext(ctx, `
INSERT INTO mining_settled_rounds (cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at, payload_json, updated_at)
VALUES ('devnet', ?, ?, ?, 3, ?, ?, '{}', ?)`, progID, ledgerID, int64(slot18), epoch, epoch, epoch); err != nil {
		t.Fatal(err)
	}

	bind := clusterBinding{Enabled: true, ProgramID: progID, LedgerID: ledgerID}
	res := &walletSweepResult{}
	eng.runReclaimRentPass(ctx, "devnet", "wal-1", walletPub, bind, rpcSnapshot{}, epoch+100, res)
	if rpcCalls.Load() != 1 {
		t.Fatalf("expected 1 RPC fetch for uncached settled slot 18 (%s), got %d", rk18Addr, rpcCalls.Load())
	}

	// Second sweep must skip non-owned slot 18 completely (0 RPC calls)
	eng.runReclaimRentPass(ctx, "devnet", "wal-1", walletPub, bind, rpcSnapshot{}, epoch+115, res)
	if rpcCalls.Load() != 1 {
		t.Fatalf("expected reclaimSkippedSlots to suppress second sweep RPC fetch, got %d total calls", rpcCalls.Load())
	}
}

func TestReadFcodBuybacksEpochGated(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	progID := "BbA19M4wUoxGN14bzoYPeeoRmA6EucVfZNEcBbVLYjDG"
	fcodMint := "DEWEH6Z8ft6oJ4nyD9HXXo8Ld7TkJVKyKGEY9HJ5H8hc"
	pdas, err := onchain.DeriveFcodVaultPDAs(progID, fcodMint)
	if err != nil {
		t.Fatal(err)
	}

	var curNow atomic.Int64
	curNow.Store(1_700_300_000)
	var sigCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Method == "getSignaturesForAddress" {
			sigCalls.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []any{}})
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
		Now:          func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	eng.readFcodBuybacksOnChain(ctx, "devnet", "", progID, pdas.VaultState, 5)
	if sigCalls.Load() != 1 {
		t.Fatalf("expected 1 initial getSignaturesForAddress call, got %d", sigCalls.Load())
	}

	// Advance +10m (past old 180s TTL) with same epoch=5 -> must stay cached (0 extra sig calls)
	curNow.Add(600)
	eng.readFcodBuybacksOnChain(ctx, "devnet", "", progID, pdas.VaultState, 5)
	if sigCalls.Load() != 1 {
		t.Fatalf("expected unchanged EpochCount=5 to skip sig scan for 30m, got %d calls", sigCalls.Load())
	}

	// Increment EpochCount to 6 -> must refresh immediately
	eng.readFcodBuybacksOnChain(ctx, "devnet", "", progID, pdas.VaultState, 6)
	if sigCalls.Load() != 2 {
		t.Fatalf("expected EpochCount increment 5->6 to refresh buybacks, got %d calls", sigCalls.Load())
	}

	// Advance +31m past 30m safety fallback with unchanged epoch=6 -> safety refresh fires
	curNow.Add(1860)
	eng.readFcodBuybacksOnChain(ctx, "devnet", "", progID, pdas.VaultState, 6)
	if sigCalls.Load() != 3 {
		t.Fatalf("expected 30m safety fallback refresh, got %d calls", sigCalls.Load())
	}
}

func TestReadGlobalSnapshotPrefetchesExtraShardsSingleBatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	epoch := int64(1795800000)
	var curNow atomic.Int64
	curNow.Store(epoch + 5*600 + 100) // slot 6

	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, _ := onchain.WENMiningMintPDA(progID, ledgerID)
	btcMint := onchain.WENMiningDevnetBTCMint
	rtAddr, _ := onchain.WENMiningRuntimePDA(progID, ledgerID)
	stAddr, _ := onchain.WENMiningStakingStatePDA(progID, ledgerID)
	trAddr, _ := onchain.WENMiningTreasuryStatePDA(progID, ledgerID)

	slot6RkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, 6)
	sh0Addr, _ := onchain.WENMiningShardPDA(progID, slot6RkAddr, 0)
	sh1Addr, _ := onchain.WENMiningShardPDA(progID, slot6RkAddr, 1)

	rkBytes := buildTestRoundFrame(ledgerID, 6, epoch+5*600, 0, 1_000_000_000, 0, 0, 0, 0, 0)
	// Locate encoded frame body end using the u32 frame length at [8:12], then set shardCount=2 (29 bytes from body end).
	bodyLen := int(binary.LittleEndian.Uint32(rkBytes[8:12]))
	rkBytes[12+bodyLen-29] = 2

	buildShard := func(id uint8, round string, slot uint64) []byte {
		var b bytes.Buffer
		writeKey(&b, ledgerID)
		writeKey(&b, ledgerID) // rentPayer
		writeKey(&b, round)
		writeU64(&b, slot)
		b.WriteByte(id)
		writeU32(&b, 1)           // count
		writeU64(&b, 500_000_000) // acceptedStake
		b.WriteByte(0)            // merged
		writeU32(&b, 1)           // scannedPages
		writeU32(&b, 1)           // allocatedPages
		writeU32(&b, 0)           // closedPages
		return encodeFrame(onchain.WENMiningMagicRoundShard, onchain.WENMiningSpaceRoundShard, b.Bytes())
	}
	sh0Bytes := buildShard(0, slot6RkAddr, 6)
	sh1Bytes := buildShard(1, slot6RkAddr, 6)
	liveAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, 5)
	liveShard, _ := onchain.WENMiningShardPDA(progID, liveAddr, 1)
	liveBytes := buildTestRoundFrame(ledgerID, 5, epoch+4*600, 0, 0, 0, 0, 0, 0, 0)
	liveBytes[12+bodyLen-29] = 2
	liveLeg := buildShard(1, liveAddr, 5)
	recentAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, 4)
	var checkedRecent atomic.Bool

	var multiCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(raw, &req)
		var res any
		switch req.Method {
		case "getMultipleAccounts":
			multiCalls.Add(1)
			var addrs []string
			_ = json.Unmarshal(req.Params[0], &addrs)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				var acct []byte
				owner := progID
				switch a {
				case progID:
					acct = []byte{2, 0, 0, 0}
					owner = onchain.BPFLoaderUpgradeableID
				case rtAddr:
					acct = buildTestRuntimeFrame(ledgerID, mintID, btcMint, epoch, 1)
				case stAddr:
					acct = buildTestStakingFrame(ledgerID)
				case trAddr:
					acct = buildTestTreasuryFrame(ledgerID, 55_000, 12_500_000_000)
				case recentAddr:
					checkedRecent.Store(true)
				case liveAddr:
					acct = liveBytes
				case liveShard:
					acct = liveLeg
				case slot6RkAddr:
					acct = rkBytes
				case sh0Addr:
					acct = sh0Bytes
				case sh1Addr:
					acct = sh1Bytes
				}
				if acct == nil {
					vals = append(vals, nil)
				} else {
					vals = append(vals, map[string]any{
						"owner":    owner,
						"lamports": 1_000_000,
						"data":     []string{base64.StdEncoding.EncodeToString(acct), "base64"},
					})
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
		Now:          func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Seed slots 0..5 as already settled so syncRecentRoundsOnChain doesn't add background backfill calls.
	for sl := int64(0); sl < 6; sl++ {
		if _, err := eng.db.ExecContext(ctx, `
INSERT INTO mining_settled_rounds (cluster, program_id, ledger_id, round_slot, stage, start_sec, settled_at, payload_json, updated_at)
VALUES ('devnet', ?, ?, ?, 3, ?, ?, '{}', ?)`, progID, ledgerID, sl, epoch, epoch, epoch); err != nil {
			t.Fatal(err)
		}
	}

	bind := clusterBinding{
		Enabled:   true,
		ProgramID: progID,
		LedgerID:  ledgerID,
		Mint:      mintID,
		BTCMint:   btcMint,
	}

	// First read learns runtime epoch & ShardCount=2 (prefetches sh1 on 2nd fetch)
	snap1 := eng.readGlobalSnapshot(ctx, "devnet", "", bind)
	if snap1.Round == nil || len(snap1.Shards) != 2 {
		t.Fatalf("expected initial read to decode Round + 2 shards, got round=%v shards=%d", snap1.Round != nil, len(snap1.Shards))
	}
	checkLive := func(snap rpcSnapshot) {
		t.Helper()
		r := eng.roundTelemetryFromSnapshot(ctx, "devnet", snap)
		encoded, _ := json.Marshal(r)
		var wire struct {
			LivePool *struct {
				RoundSlot, Entries int
				PoolSol            float64
			}
		}
		if err := json.Unmarshal(encoded, &wire); err != nil || wire.LivePool == nil || wire.LivePool.RoundSlot != 5 || wire.LivePool.Entries != 5 || wire.LivePool.PoolSol != .5 || r.TotalPoolSOL != 2 || r.MinerCount != 6 {
			t.Fatalf("live pool must include only slot 5 and its unmerged shard, got %+v, entry pool %v/%d", wire.LivePool, r.TotalPoolSOL, r.MinerCount)
		}
	}
	checkLive(snap1)
	callsAfterFirst := multiCalls.Load()

	// Advance past TTL so readGlobalSnapshot refreshes with cached ShardCount=2 -> MUST take only 1 getMultipleAccounts call!
	curNow.Add(60)
	snap2 := eng.readGlobalSnapshot(ctx, "devnet", "", bind)
	checkLive(snap2)
	if !checkedRecent.Load() {
		t.Fatal("recent discovery still requires a separate read per wallet")
	}
	now := curNow.Load()
	if !snap2.skipEmptyProbe(2, now, 555) || snap2.skipEmptyProbe(1, now, 555) || snap2.skipEmptyProbe(2, now+30, 555) || snap2.skipEmptyProbe(2, now, 556) || snap1.skipEmptyProbe(2, now, 0) {
		t.Fatal("empty round hint must be current and exclude present, cold or stale accounts")
	}
	for _, source := range []string{"cached", "mainnet-rpc"} {
		stale := snap2
		stale.Source = source
		if stale.skipEmptyProbe(2, now, 0) {
			t.Fatal("accepted stale or foreign evidence")
		}
	}
	if len(snap2.Shards) != 2 {
		t.Fatalf("expected 2 shards on second read, got %d", len(snap2.Shards))
	}
	if diff := multiCalls.Load() - callsAfterFirst; diff != 1 {
		t.Fatalf("expected single getMultipleAccounts batch when ShardCount=2 is cached, got %d calls", diff)
	}

	// Explicit invalidateRPCCacheScoped MUST keep Runtime & ShardCount=2 for 1-credit prefetch folding!
	callsBeforeInv := multiCalls.Load()
	eng.invalidateRPCCacheScoped("devnet", "", false)
	snap3 := eng.readGlobalSnapshot(ctx, "devnet", "", bind)
	if len(snap3.Shards) != 2 {
		t.Fatalf("expected 2 shards after in-place invalidation, got %d", len(snap3.Shards))
	}
	if diff := multiCalls.Load() - callsBeforeInv; diff != 1 {
		t.Fatalf("expected 1 getMultipleAccounts call after in-place invalidation, got %d", diff)
	}

	// readFreshRoundAndShards must also fold [rk, sh0, sh1] into 1 single call!
	callsBeforeFresh := multiCalls.Load()
	frk, fsh := eng.readFreshRoundAndShards(ctx, "devnet", "", progID, ledgerID, 6)
	if frk == nil || len(fsh) != 2 {
		t.Fatalf("expected readFreshRoundAndShards to decode Round + 2 shards, got round=%v shards=%d", frk != nil, len(fsh))
	}
	if diff := multiCalls.Load() - callsBeforeFresh; diff != 1 {
		t.Fatalf("expected readFreshRoundAndShards to fold into 1 call, got %d", diff)
	}
	_ = binary.LittleEndian
}

func TestInvalidateRPCCacheScopedIsolatesWalletsAndSuppressesWake(t *testing.T) {
	t.Parallel()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	eng.cacheMu.Lock()
	eng.globalCache["devnet:k"] = cachedGlobalSnapshot{
		cluster:   "devnet",
		fetchedAt: 500,
		data:      rpcSnapshot{Runtime: &onchain.WENMiningRuntimeAccount{Epoch: 42}},
	}
	eng.walletCache["devnet:w1"] = cachedWalletOverlay{cluster: "devnet", walletID: "w1", fetchedAt: 500}
	eng.walletCache["devnet:w2"] = cachedWalletOverlay{cluster: "devnet", walletID: "w2", fetchedAt: 500}
	eng.roundItemsCache["devnet:w1"] = cachedRoundItems{cluster: "devnet", walletID: "w1", fetchedAt: 500}
	eng.roundItemsCache["devnet:w2"] = cachedRoundItems{cluster: "devnet", walletID: "w2", fetchedAt: 500}
	eng.cacheMu.Unlock()

	eng.invalidateRPCCacheScoped("devnet", "w1", false)

	eng.cacheMu.RLock()
	glob, hasGlob := eng.globalCache["devnet:k"]
	_, hasW1 := eng.walletCache["devnet:w1"]
	_, hasW2 := eng.walletCache["devnet:w2"]
	_, hasI1 := eng.roundItemsCache["devnet:w1"]
	_, hasI2 := eng.roundItemsCache["devnet:w2"]
	eng.cacheMu.RUnlock()

	if !hasGlob || glob.fetchedAt != 0 || glob.data.Runtime == nil || glob.data.Runtime.Epoch != 42 {
		t.Fatalf("expected globalCache expired in-place with Runtime preserved")
	}
	if hasW1 || hasI1 {
		t.Fatalf("expected w1 walletCache & roundItemsCache cleared (w=%v i=%v)", hasW1, hasI1)
	}
	if !hasW2 || !hasI2 {
		t.Fatalf("expected w2 walletCache & roundItemsCache preserved (w=%v i=%v)", hasW2, hasI2)
	}
	select {
	case <-eng.keeperWakeCh:
		t.Fatalf("expected wake=false NOT to send onto keeperWakeCh")
	default:
	}

	eng.invalidateRPCCacheScoped("devnet", "w2", true)
	select {
	case <-eng.keeperWakeCh:
	default:
		t.Fatalf("expected wake=true to enqueue keeperWakeCh")
	}
}

func TestMaybeFinalizeAutoDrainDoesNotSpinWakeKeeper(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	eng, err := NewEngine(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Seed an active session so PreflightStop reports CanStopCompletely=false while stopping=true.
	if _, err := eng.db.ExecContext(ctx, `
INSERT INTO mining_sessions (id, wallet_id, wallet_handle, cluster, strategy_id, mode, status, payload_json, created_at, updated_at)
VALUES ('drain-sess-1', 'w1', 'miner-1', 'devnet', 'balanced', 'multi_round', 'active', '{}', 1795800000, 1795800000)`); err != nil {
		t.Fatal(err)
	}
	_ = eng.writeSetting(ctx, settingMiningStopping, "true")
	_ = eng.writeSetting(ctx, settingStoppingCluster, "devnet")
	_ = eng.writeSetting(ctx, settingStoppingWalletID, "w1")
	_ = eng.writeSetting(ctx, settingStoppingIncludeStaking, "false")
	// Drain any prior wake signal.
	select {
	case <-eng.keeperWakeCh:
	default:
	}

	finalized, summary, dErr := eng.maybeFinalizeAutoDrain(ctx, "devnet")
	if dErr != nil || finalized || summary == "" {
		t.Fatalf("expected draining non-finalized result, got finalized=%v summary=%q err=%v", finalized, summary, dErr)
	}
	select {
	case <-eng.keeperWakeCh:
		t.Fatalf("maybeFinalizeAutoDrain must NEVER wake keeperWakeCh (would cause 0ms spin-loop)")
	default:
	}
}

func TestScheduleWSInvalidationEnforcesMinGap(t *testing.T) {
	t.Parallel()
	nowBase := time.Unix(1_795_800_000, 0).UTC()
	eng, err := NewEngine(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return nowBase },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Simulate an invalidation that just happened 2 seconds ago (inside 12s cooldown gap).
	eng.cacheMu.Lock()
	eng.wsLastInvalidatedAt["devnet"] = nowBase.Add(-2 * time.Second)
	eng.globalCache["devnet:p:l"] = cachedGlobalSnapshot{cluster: "devnet", fetchedAt: nowBase.Unix()}
	eng.cacheMu.Unlock()

	eng.scheduleWSInvalidation("devnet")
	eng.cacheMu.RLock()
	firstTimer := eng.wsDebounceTimers["devnet"]
	eng.cacheMu.RUnlock()
	if firstTimer == nil {
		t.Fatalf("expected trailing-edge cooldown timer to be scheduled")
	}

	// Second notification inside cooldown must preserve the existing trailing-edge timer (no reset/starvation).
	eng.scheduleWSInvalidation("devnet")
	eng.cacheMu.RLock()
	secondTimer := eng.wsDebounceTimers["devnet"]
	entry := eng.globalCache["devnet:p:l"]
	eng.cacheMu.RUnlock()
	if secondTimer != firstTimer {
		t.Fatalf("expected second WS notification during cooldown to reuse pending trailing-edge timer")
	}
	if entry.fetchedAt == 0 {
		t.Fatalf("expected globalCache to stay warm during 12s cooldown window")
	}
}

func TestReadGlobalOnlySnapshotSkipsWalletOverlay(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	epoch := int64(1795800000)
	curNow := epoch + 5*600 + 100
	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, _ := onchain.WENMiningMintPDA(progID, ledgerID)
	btcMint := onchain.WENMiningDevnetBTCMint
	rtAddr, _ := onchain.WENMiningRuntimePDA(progID, ledgerID)
	stAddr, _ := onchain.WENMiningStakingStatePDA(progID, ledgerID)
	trAddr, _ := onchain.WENMiningTreasuryStatePDA(progID, ledgerID)

	var walletPub string
	var walletAddrFetches atomic.Int32
	transport := testRT(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = custody.SolanaDevnetGenesis
		case "getMultipleAccounts":
			var addrs []string
			_ = json.Unmarshal(req.Params[0], &addrs)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				if walletPub != "" && a == walletPub {
					walletAddrFetches.Add(1)
				}
				var acct []byte
				owner := progID
				switch a {
				case progID:
					acct = []byte{2, 0, 0, 0}
					owner = onchain.BPFLoaderUpgradeableID
				case rtAddr:
					acct = buildTestRuntimeFrame(ledgerID, mintID, btcMint, epoch, 1)
				case stAddr:
					acct = buildTestStakingFrame(ledgerID)
				case trAddr:
					acct = buildTestTreasuryFrame(ledgerID, 55_000, 12_500_000_000)
				}
				if acct == nil {
					vals = append(vals, nil)
				} else {
					vals = append(vals, map[string]any{
						"owner":    owner,
						"lamports": 1_000_000,
						"data":     []string{base64.StdEncoding.EncodeToString(acct), "base64"},
					})
				}
			}
			res = map[string]any{"context": map[string]any{"slot": 777}, "value": vals}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(b))}, nil
	})

	custSvc, err := custody.NewService(custody.Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: transport,
		Now:          func() time.Time { return time.Unix(curNow, 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()
	w, err := custSvc.CreateNativeWallet(ctx, "Global Test Miner", custody.RoleMining, "https://devnet.helius.test/?api-key=secret-token")
	if err != nil {
		t.Fatal(err)
	}
	walletPub = w.PublicKey

	eng, err := NewEngine(Config{
		DataDir:              t.TempDir(),
		Custody:              custSvc,
		ManifestSyncInterval: time.Hour,
		Now:                  func() time.Time { return time.Unix(curNow, 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	_ = eng.CurrentRound(ctx, "devnet")
	_, _ = eng.ProtocolStats(ctx, "devnet")
	if walletAddrFetches.Load() != 0 {
		t.Fatalf("expected CurrentRound/ProtocolStats to skip readWalletOverlay, got %d wallet pubkey fetches", walletAddrFetches.Load())
	}

	_ = eng.readSnapshot(ctx, "devnet", w.ID)
	if walletAddrFetches.Load() == 0 {
		t.Fatalf("expected explicit readSnapshot(walletID) to read wallet overlay")
	}
	before := walletAddrFetches.Load()
	ov, err := eng.StakingOverview(ctx, "devnet", w.ID)
	if err != nil || ov.WalletID != w.ID || ov.UserActiveSatAtoms != "0" || ov.UserPendingSatAtoms != "0" || ov.ClaimableBtcAtoms != "0" {
		t.Fatal("a confirmed absent stake position must return exact zeros")
	}
	if walletAddrFetches.Load() != before {
		t.Fatal("stake position should reuse the existing wallet read")
	}

}

func TestListRoundItemsReusesLiveRaceRoundAndCachesBootstrapVesting(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	epoch := int64(1795800000)
	graduatedAt := epoch + 10*600
	var curNow atomic.Int64
	curNow.Store(graduatedAt + 5*86400) // 5 days into 30-day bootstrap vesting
	curSlot, _ := deriveWENMiningSlot(curNow.Load(), &onchain.WENMiningRuntimeAccount{Epoch: epoch})

	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	mintID, _ := onchain.WENMiningMintPDA(progID, ledgerID)
	btcMint := onchain.WENMiningDevnetBTCMint

	bootSlot := uint64(5)
	bootRkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, bootSlot)
	bootPageAddr, _ := onchain.WENMiningShardPagePDA(progID, bootRkAddr, 0, 0)
	prevSlot := curSlot - 1
	prevRkAddr, _ := onchain.WENMiningRoundPDA(progID, ledgerID, prevSlot)

	bootRkBytes := buildTestRoundFrame(ledgerID, bootSlot, epoch+4*600, 3, 1_000_000_000, 10_000_000_000, 0, 0, 6_000_000, 6_001_000)
	// Set OriginalPhase = 0 (bootstrap) at body offset 81 (frame header is 12 bytes).
	bootRkBytes[12+81] = 0
	decBoot, err := onchain.DecodeWENMiningRound(bootRkBytes)
	if err != nil || decBoot.OriginalPhase != 0 {
		t.Fatalf("failed to build bootstrap round frame: origPhase=%d err=%v", decBoot.OriginalPhase, err)
	}

	var walletPub string
	var bootPageFetches atomic.Int32
	var prevRkFetches atomic.Int32
	transport := testRT(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = custody.SolanaDevnetGenesis
		case "getMultipleAccounts":
			var addrs []string
			_ = json.Unmarshal(req.Params[0], &addrs)
			vals := make([]any, 0, len(addrs))
			for _, a := range addrs {
				var acct []byte
				switch a {
				case bootRkAddr:
					acct = bootRkBytes
				case bootPageAddr:
					bootPageFetches.Add(1)
					acct = buildTestPageFrame(ledgerID, bootRkAddr, walletPub, bootSlot, 1, 100_000_000, 90_000_000, 10_000_000_000)
				case prevRkAddr:
					prevRkFetches.Add(1)
				}
				if acct == nil {
					vals = append(vals, nil)
				} else {
					vals = append(vals, map[string]any{
						"owner":    progID,
						"lamports": 1_000_000,
						"data":     []string{base64.StdEncoding.EncodeToString(acct), "base64"},
					})
				}
			}
			res = map[string]any{"context": map[string]any{"slot": 900}, "value": vals}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(b))}, nil
	})

	custSvc, err := custody.NewService(custody.Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: transport,
		Now:          func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()
	w, err := custSvc.CreateNativeWallet(ctx, "Bootstrap Miner", custody.RoleMining, "https://devnet.helius.test/?api-key=secret-token")
	if err != nil {
		t.Fatal(err)
	}
	walletPub = w.PublicKey

	eng, err := NewEngine(Config{
		DataDir:              t.TempDir(),
		Custody:              custSvc,
		ManifestSyncInterval: time.Hour,
		Now:                  func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Seed local bootstrap commit with SOL+BTC claimed & nonce closed, only SAT vesting pending.
	if _, err := eng.db.ExecContext(ctx, `
INSERT INTO mining_entries (id, wallet_id, cluster, round_slot, shard_id, page, entry_row, kind, selection, amount_sol, nonce, revealed, sol_claimed, sat_claimed, btc_claimed, nonce_closed, status, created_at)
VALUES ('boot-1', ?, 'devnet', ?, 0, 0, 0, 'commit', 2, 0.1, 1, 1, 1, 0, 1, 1, 'confirmed', ?)`, w.ID, int64(bootSlot), epoch); err != nil {
		t.Fatal(err)
	}

	seedWarmGlobal := func(now int64) {
		gKey := "devnet:" + progID + ":" + ledgerID
		eng.cacheMu.Lock()
		eng.globalCache[gKey] = cachedGlobalSnapshot{
			cluster:   "devnet",
			fetchedAt: now,
			data: rpcSnapshot{
				Source:    "devnet-rpc",
				ProgramID: progID,
				LedgerID:  ledgerID,
				Mint:      mintID,
				BTCMint:   btcMint,
				RoundSlot: curSlot,
				Runtime: &onchain.WENMiningRuntimeAccount{
					Epoch:           epoch,
					Phase:           1,
					GraduatedAt:     graduatedAt,
					VestingDuration: onchain.WENMiningBootstrapVestingSec,
					TGEBps:          onchain.WENMiningDefaultTGEBps,
				},
				LiveRaceRound: &onchain.WENMiningRoundAccount{
					Slot:  prevSlot,
					Start: now - 650,
					Stage: 1, // still observing (< 3)
				},
			},
		}
		eng.walletCache["devnet:"+w.ID+":"+progID+":"+ledgerID] = cachedWalletOverlay{
			cluster:   "devnet",
			walletID:  w.ID,
			fetchedAt: now,
		}
		eng.cacheMu.Unlock()
	}

	// 1. First read fetches bootstrap Round+Page once, persists mining_settled_entries, and skips fetching prevSlot (LiveRaceRound reused!).
	seedWarmGlobal(curNow.Load())
	items1, err := eng.ListClaimableItemsForCluster(ctx, "devnet", w.ID)
	if err != nil || len(items1) != 1 {
		t.Fatalf("first ListClaimableItemsForCluster: len=%d err=%v", len(items1), err)
	}
	if bootPageFetches.Load() != 1 {
		t.Fatalf("expected 1 initial bootstrap page fetch, got %d", bootPageFetches.Load())
	}
	if prevRkFetches.Load() != 0 {
		t.Fatalf("expected snap.LiveRaceRound to prevent fetching slot-1, got %d fetches", prevRkFetches.Load())
	}
	v1 := items1[0].VestedAtoms

	// 2. Advance +1 hour (within 6h bootstrap cache TTL) and clear roundItemsCache -> 0 bootstrap RPC fetches, vested SAT grows locally!
	curNow.Add(3600)
	seedWarmGlobal(curNow.Load())
	eng.cacheMu.Lock()
	clear(eng.roundItemsCache)
	eng.cacheMu.Unlock()

	items2, err := eng.ListClaimableItemsForCluster(ctx, "devnet", w.ID)
	if err != nil || len(items2) != 1 {
		t.Fatalf("second ListClaimableItemsForCluster: len=%d err=%v", len(items2), err)
	}
	if bootPageFetches.Load() != 1 {
		t.Fatalf("expected 0 repeat RPC fetches for cached bootstrap vesting entry, got %d total", bootPageFetches.Load())
	}
	if items2[0].VestedAtoms <= v1 {
		t.Fatalf("expected locally computed vested SAT to increase over time (%d -> %d)", v1, items2[0].VestedAtoms)
	}

	// 3. Invalidating the cached bootstrap entry (as SubmitClaim claim_sat does) forces a fresh RPC read.
	eng.deleteSettledBootstrapEntry(ctx, "devnet", w.ID, bootSlot, 0, 0, 0)
	eng.cacheMu.Lock()
	clear(eng.roundItemsCache)
	eng.cacheMu.Unlock()
	if _, err := eng.ListClaimableItemsForCluster(ctx, "devnet", w.ID); err != nil {
		t.Fatalf("third ListClaimableItemsForCluster: %v", err)
	}
	if bootPageFetches.Load() != 2 {
		t.Fatalf("expected deleted bootstrap entry to re-fetch page once, got %d", bootPageFetches.Load())
	}
}

func TestSubmitClaimSkipsGetTransactionWhenPreClaimHasExactPayout(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	progID := onchain.WENMiningDevnetProgramID
	ledgerID := onchain.WENMiningDevnetLedgerID
	var getTxCalls atomic.Int32
	var sends atomic.Uint32
	blockhash := "11111111111111111111111111111111"

	round, err := onchain.WENMiningRoundPDA(progID, ledgerID, 1186)
	if err != nil {
		t.Fatal(err)
	}
	var walletPub string
	transport := testRT(func(r *http.Request) (*http.Response, error) {
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var res any
		switch req.Method {
		case "getGenesisHash":
			res = custody.SolanaDevnetGenesis
		case "getLatestBlockhash":
			res = map[string]any{"value": map[string]any{"blockhash": blockhash, "lastValidBlockHeight": 999999}}
		case "simulateTransaction":
			res = map[string]any{"value": map[string]any{"err": nil, "unitsConsumed": 25000}}
		case "sendTransaction":
			res = onchain.Base58(bytes.Repeat([]byte{byte(sends.Add(1))}, 64))
		case "getSignatureStatuses":
			res = map[string]any{"value": []any{map[string]any{"confirmationStatus": "confirmed", "err": nil}}}
		case "getTransaction":
			getTxCalls.Add(1)
			res = map[string]any{
				"slot": 1234,
				"transaction": map[string]any{
					"signatures": []json.RawMessage{req.Params[0]},
					"message": map[string]any{
						"accountKeys": []any{walletPub, round},
					},
				},
				"meta": map[string]any{
					"err":               nil,
					"fee":               5000,
					"preBalances":       []uint64{1_000_000_000, 5_000_000},
					"postBalances":      []uint64{1_000_600_376, 4_394_624},
					"preTokenBalances":  []any{},
					"postTokenBalances": []any{},
				},
			}
		case "getMultipleAccounts":
			res = map[string]any{"context": map[string]any{"slot": 1234}, "value": []any{}}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": res})
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(b))}, nil
	})

	custSvc, err := custody.NewService(custody.Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer custSvc.Close()

	w, err := custSvc.CreateNativeWallet(ctx, "Claim Skip Miner", custody.RoleMining, "https://devnet.helius.test/?api-key=secret-token")
	if err != nil {
		t.Fatal(err)
	}
	walletPub = w.PublicKey
	pol := w.Policy
	pol.ApprovalMode = custody.ApprovalBoundedAuto
	pol.Operations = []string{custody.MiningOpClaim, custody.MiningOpClaimBtcBatch}
	pol.Programs = []string{custody.SolanaSystemProgram, custody.SolanaComputeBudget, custody.SolanaTokenProgram, progID}
	pol.SOLCap = custody.AssetCap{MaxPerTxRaw: 1_000_000_000, MaxDailyRaw: 5_000_000_000}
	pol.Mining = &custody.MiningPolicy{
		Cluster:   "devnet",
		ProgramID: progID,
		LedgerID:  ledgerID,
		AutoClaim: true,
	}
	if _, err := custSvc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner"); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(Config{
		DataDir:              t.TempDir(),
		Custody:              custSvc,
		ManifestSyncInterval: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. With preClaimItems containing exact payout for row 0 -> MUST skip getTransaction.
	pre := []ClaimableRoundItem{{
		RoundSlot:   42,
		ShardID:     0,
		Page:        0,
		EntryRow:    0,
		EntriesMask: 1,
		SolLamports: 90_000_000,
	}}
	if _, _, err := eng.SubmitClaim(ctx, ClaimRequest{
		WalletID:      w.ID,
		Cluster:       "devnet",
		Asset:         "sol",
		RoundSlot:     42,
		ShardID:       0,
		Page:          0,
		EntryRow:      0,
		EntriesMask:   1,
		Autonomous:    true,
		preClaimItems: pre,
	}); err != nil {
		t.Fatalf("SubmitClaim with preClaimItems failed: %v", err)
	}
	if getTxCalls.Load() != 0 {
		t.Fatalf("expected 0 getTransaction calls when preClaimItems has exact payout, got %d", getTxCalls.Load())
	}

	// 2. Without preClaimItems (empty fallback) -> MUST fall back to getTransaction once!
	if _, _, err := eng.SubmitClaim(ctx, ClaimRequest{
		WalletID:    w.ID,
		Cluster:     "devnet",
		Asset:       "sol",
		RoundSlot:   43,
		ShardID:     0,
		Page:        0,
		EntryRow:    0,
		EntriesMask: 1,
		Autonomous:  true,
	}); err != nil {
		t.Fatalf("SubmitClaim fallback failed: %v", err)
	}
	if getTxCalls.Load() != 1 {
		t.Fatalf("expected 1 fallback getTransaction call when preClaimItems is missing, got %d", getTxCalls.Load())
	}

	// Materialize the principal first, as happened in the local archive.
	win := uint8(3)
	for i, amt := range []float64{.03, .01} {
		sel := uint8(i + 3)
		eng.recordEntry(ctx, w.ID, "devnet", 1186, 3, 0, uint8(i), 64+uint64(i), true, false, "commit", &sel, "wide", amt, 0, 0, "", "commit", custody.LedgerConfirmed)
	}
	rec := LeaderboardRound{RoundSlot: 1186, Start: 1797198000, WinningRange: &win, EntryCount: 2, MinerCount: 1, PoolSOL: .04, MinerBtcSolSOL: .000605376,
		Miners: []RoundMinerEntry{{Address: walletPub, Entries: 2, CommittedSOL: .04, ReturnedSOL: .0390092, RangeStakeSOL: [5]float64{0, 0, 0, .03, .01}}}}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eng.db.ExecContext(ctx, `INSERT INTO mining_settled_rounds(cluster,program_id,ledger_id,round_slot,stage,start_sec,settled_at,payload_json,updated_at) VALUES ('devnet',?,?,1186,3,1797198000,1797198600,?,1797198700)`, progID, ledgerID, string(raw)); err != nil {
		t.Fatal(err)
	}
	bind := eng.resolveClusterBinding(ctx, "devnet")
	checkArchive := func(want string) {
		t.Helper()
		if err := eng.archiveLocalSettlements(ctx, "devnet", bind, w.ID, walletPub); err != nil {
			t.Fatal(err)
		}
		var amount, principal string
		if err := eng.db.QueryRowContext(ctx, `SELECT coalesce(json_extract(payload_json,'$.fallbackPaidLamports'),''),json_extract(payload_json,'$.returnedLamports') FROM mining_wallet_ledger WHERE round_slot=1186 AND wallet_pubkey=?`, walletPub).Scan(&amount, &principal); err != nil {
			t.Fatal(err)
		}
		if amount != want || principal != "39009200" {
			t.Fatalf("receipt amount=%q want=%q principal=%q", amount, want, principal)
		}
	}
	checkArchive("")

	// #1186 paid 605376, one more than the sum of independently floored rows.
	// Unlike principal, a fallback estimate is not a transaction receipt.
	if _, _, err := eng.SubmitClaim(ctx, ClaimRequest{
		WalletID: w.ID, Cluster: "devnet", Asset: "btc", RoundSlot: 1186, ShardID: 3,
		Batch: true, EntriesMask: 3, SolEscape: true, Autonomous: true,
		preClaimItems: []ClaimableRoundItem{
			{RoundSlot: 1186, ShardID: 3, EntryRow: 0, EscapeSolLamports: 400000},
			{RoundSlot: 1186, ShardID: 3, EntryRow: 1, EscapeSolLamports: 205375},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var got int64
	if err := eng.db.QueryRowContext(ctx, "SELECT cast(round(amount_sol*1e9) as integer) FROM mining_entries WHERE round_slot=1186 AND kind='claim_btc' AND status='confirmed'").Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != 605376 || getTxCalls.Load() != 2 {
		t.Fatalf("fallback=%d reads=%d, want 605376 and one additional read", got, getTxCalls.Load())
	}
	checkArchive("605376")

	// Re-run receipt admission against an unfilled archive in the fixture.
	// The actual claim alone cannot establish a split pool or another signature.
	var sig string
	if err := eng.db.QueryRowContext(ctx, "SELECT tx_signature FROM mining_entries WHERE round_slot=1186 AND kind='claim_btc'").Scan(&sig); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.db.ExecContext(ctx, `UPDATE mining_wallet_ledger SET payload_json=json_remove(payload_json,'$.fallbackPaidLamports') WHERE round_slot=1186`); err != nil {
		t.Fatal(err)
	}
	replay := func(signature string, miners int, want string) {
		t.Helper()
		if _, err := eng.db.ExecContext(ctx, `UPDATE mining_settled_rounds SET payload_json=json_set(payload_json,'$.minerCount',?) WHERE round_slot=1186`, miners); err != nil {
			t.Fatal(err)
		}
		if err := eng.archiveSettlements(ctx, "devnet", bind, w.ID, walletPub, fallbackReceipt{1186, signature, 605376}); err != nil {
			t.Fatal(err)
		}
		checkArchive(want)
	}
	replay("wrong-signature", 1, "")
	replay(sig, 2, "")
	replay(sig, 1, "605376")
	replay(sig, 1, "605376")
}

func TestFetchAccountsChunkedSplitsOver100Addresses(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var mu sync.Mutex
	var batchSizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Params []json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var addrs []string
		_ = json.Unmarshal(req.Params[0], &addrs)
		mu.Lock()
		batchSizes = append(batchSizes, len(addrs))
		mu.Unlock()
		vals := make([]any, len(addrs))
		for i, a := range addrs {
			vals[i] = map[string]any{
				"owner":    "11111111111111111111111111111111",
				"lamports": uint64(i + 1),
				"data":     []string{base64.StdEncoding.EncodeToString([]byte(a)), "base64"},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"value": vals}})
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: srv.URL, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	addrs := make([]string, 235)
	for i := range addrs {
		addrs[i] = fmt.Sprintf("addr-%03d", i)
	}
	raws, _, _, err := eng.fetchAccountsChunked(ctx, "devnet", "", addrs)
	if err != nil {
		t.Fatalf("fetchAccountsChunked: %v", err)
	}
	if len(batchSizes) != 3 || batchSizes[0] != 100 || batchSizes[1] != 100 || batchSizes[2] != 35 {
		t.Fatalf("expected batch sizes [100 100 35], got %v", batchSizes)
	}
	if len(raws) != 235 || string(raws[0]) != "addr-000" || string(raws[234]) != "addr-234" {
		t.Fatalf("expected preserved ordering across chunks (len=%d first=%q last=%q)", len(raws), string(raws[0]), string(raws[234]))
	}
}

func TestFcodStakingStage0GateErrorCacheAndSQLitePersistence(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	progID := "BbA19M4wUoxGN14bzoYPeeoRmA6EucVfZNEcBbVLYjDG"
	vaultAddr := "DEWEH6Z8ft6oJ4nyD9HXXo8Ld7TkJVKyKGEY9HJ5H8hc"
	var curNow atomic.Int64
	curNow.Store(1_795_800_000)

	var sigCalls atomic.Int32
	var getTxCalls atomic.Int32
	var anyCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		anyCalls.Add(1)
		var req struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "getSignaturesForAddress":
			sigCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32603, "message": "internal rpc error"}})
		case "getTransaction":
			getTxCalls.Add(1)
			ixData := make([]byte, 9)
			ixData[0] = onchain.FcodIxFundRewards
			binary.LittleEndian.PutUint64(ixData[1:9], 5_000_000_000)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"transaction": map[string]any{
						"message": map[string]any{
							"instructions": []any{
								map[string]any{
									"programId": progID,
									"accounts":  []string{"11111111111111111111111111111111", vaultAddr},
									"data":      onchain.Base58(ixData),
								},
							},
						},
					},
					"meta": map[string]any{"err": nil},
				},
			})
		}
	}))
	defer srv.Close()

	// 1. Stage-0 inactive engine must return Source="stopped" with 0 RPC calls.
	dormant, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		RequireActivation: true,
		DevnetRPCURL:      srv.URL,
		HTTPClient:        srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dormant.GetFcodStakingState(ctx, "devnet", "")
	dormant.Close()
	if err != nil || st.Source != "stopped" || anyCalls.Load() != 0 {
		t.Fatalf("expected Stage-0 gate stopped with 0 RPC calls, got source=%q calls=%d err=%v", st.Source, anyCalls.Load(), err)
	}

	// 2. Active engine caches getSignaturesForAddress errors for 120s and persists verified buyback signatures in SQLite.
	sharedDir := t.TempDir()
	eng1, err := NewEngine(Config{
		DataDir:      sharedDir,
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
		Now:          func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	eng1.readFcodBuybacksOnChain(ctx, "devnet", "", progID, vaultAddr, 1)
	callsAfterFirst := sigCalls.Load()
	if callsAfterFirst == 0 {
		t.Fatalf("expected initial getSignaturesForAddress RPC attempt")
	}
	eng1.readFcodBuybacksOnChain(ctx, "devnet", "", progID, vaultAddr, 1)
	if sigCalls.Load() != callsAfterFirst {
		t.Fatalf("expected getSignaturesForAddress error cached within 120s (got %d vs %d)", sigCalls.Load(), callsAfterFirst)
	}
	curNow.Add(121)
	eng1.readFcodBuybacksOnChain(ctx, "devnet", "", progID, vaultAddr, 1)
	if sigCalls.Load() <= callsAfterFirst {
		t.Fatalf("expected getSignaturesForAddress retry after 120s error TTL (got %d vs %d)", sigCalls.Load(), callsAfterFirst)
	}

	if !eng1.verifyFcodFundRewardsTx(ctx, "devnet", progID, vaultAddr, "sig-buyback-1") {
		t.Fatalf("expected valid fund_rewards tx to verify true")
	}
	if getTxCalls.Load() != 1 {
		t.Fatalf("expected 1 getTransaction call on first verify, got %d", getTxCalls.Load())
	}
	eng1.Close()

	// Re-open fresh Engine against the same SQLite DataDir -> must read persisted verification with 0 RPC calls!
	eng2, err := NewEngine(Config{
		DataDir:      sharedDir,
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
		Now:          func() time.Time { return time.Unix(curNow.Load(), 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng2.Close()
	if !eng2.verifyFcodFundRewardsTx(ctx, "devnet", progID, vaultAddr, "sig-buyback-1") {
		t.Fatalf("expected persisted fund_rewards verification to return true across restart")
	}
	if getTxCalls.Load() != 1 {
		t.Fatalf("expected 0 getTransaction calls across restart, got %d total", getTxCalls.Load())
	}
}
