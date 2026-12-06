package wenmining

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
	eng.globalCache["devnet:k"] = cachedGlobalSnapshot{cluster: "devnet", fetchedAt: 100}
	eng.revealedDepthCache["devnet:1:0"] = cachedRevealedDepth{fetchedAt: 100, hasData: true}
	eng.walletCache["devnet:w1"] = cachedWalletOverlay{cluster: "devnet", walletID: "w1", fetchedAt: 100}
	eng.roundItemsCache["devnet:w1"] = cachedRoundItems{cluster: "devnet", walletID: "w1", fetchedAt: 100}
	eng.cacheMu.Unlock()

	eng.invalidateGlobalRPCCache("devnet")

	eng.cacheMu.RLock()
	_, hasGlobal := eng.globalCache["devnet:k"]
	_, hasDepth := eng.revealedDepthCache["devnet:1:0"]
	_, hasWallet := eng.walletCache["devnet:w1"]
	_, hasItems := eng.roundItemsCache["devnet:w1"]
	eng.cacheMu.RUnlock()

	if hasGlobal || hasDepth {
		t.Fatalf("expected globalCache and revealedDepthCache to be cleared (global=%v depth=%v)", hasGlobal, hasDepth)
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

	buildShard := func(id uint8) []byte {
		var b bytes.Buffer
		writeKey(&b, ledgerID)
		writeKey(&b, ledgerID) // rentPayer
		writeKey(&b, slot6RkAddr)
		writeU64(&b, 6)
		b.WriteByte(id)
		writeU32(&b, 1)           // count
		writeU64(&b, 500_000_000) // acceptedStake
		b.WriteByte(0)            // merged
		writeU32(&b, 1)           // scannedPages
		writeU32(&b, 1)           // allocatedPages
		writeU32(&b, 0)           // closedPages
		return encodeFrame(onchain.WENMiningMagicRoundShard, onchain.WENMiningSpaceRoundShard, b.Bytes())
	}
	sh0Bytes := buildShard(0)
	sh1Bytes := buildShard(1)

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
	callsAfterFirst := multiCalls.Load()

	// Advance past TTL so readGlobalSnapshot refreshes with cached ShardCount=2 -> MUST take only 1 getMultipleAccounts call!
	curNow.Add(60)
	snap2 := eng.readGlobalSnapshot(ctx, "devnet", "", bind)
	if len(snap2.Shards) != 2 {
		t.Fatalf("expected 2 shards on second read, got %d", len(snap2.Shards))
	}
	if diff := multiCalls.Load() - callsAfterFirst; diff != 1 {
		t.Fatalf("expected single getMultipleAccounts batch when ShardCount=2 is cached, got %d calls", diff)
	}
	_ = binary.LittleEndian
}
