package custody

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/onchain"
)

type p1RoundTripFunc func(*http.Request) (*http.Response, error)

func (f p1RoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func encodeTestRuntimeFrame(t *testing.T, ledger string, recorders [3][32]byte) []byte {
	t.Helper()
	var body bytes.Buffer
	writeKey := func(k []byte) {
		body.Write(k[:32])
	}
	ledgerRaw, err := onchain.Key(ledger)
	if err != nil {
		t.Fatal(err)
	}
	writeKey(ledgerRaw)
	_ = binary.Write(&body, binary.LittleEndian, int64(1)) // epoch
	for i := 0; i < 3; i++ {
		writeKey(make([]byte, 32)) // admins
	}
	for i := 0; i < 3; i++ {
		writeKey(recorders[i][:])
	}
	body.WriteByte(2)          // quorum_threshold
	writeKey(make([]byte, 32)) // mint
	writeKey(make([]byte, 32)) // btc_mint
	body.WriteByte(0)          // phase
	body.WriteByte(0)          // paused
	body.WriteByte(0)          // bootstrap_winddown
	for i := 0; i < 4; i++ {   // issuance awarded, pending, boost_awarded, boost_pending
		_ = binary.Write(&body, binary.LittleEndian, uint64(0))
	}
	body.WriteByte(0) // boost_retired
	body.WriteByte(0) // latest_slot = None
	body.WriteByte(0) // settled_slot = None
	for i := 0; i < 5; i++ {
		_ = binary.Write(&body, binary.LittleEndian, uint64(0)) // bootstrap_gross..normal_from
	}
	_ = binary.Write(&body, binary.LittleEndian, int64(0)) // graduated_at
	writeKey(make([]byte, 32))                             // pool
	writeKey(make([]byte, 32))                             // btc_pool
	_ = binary.Write(&body, binary.LittleEndian, uint64(0))
	_ = binary.Write(&body, binary.LittleEndian, uint64(0))

	out := make([]byte, onchain.WENMiningSpaceRuntime)
	copy(out[:8], onchain.WENMiningMagicRuntime)
	binary.LittleEndian.PutUint32(out[8:12], uint32(body.Len()))
	copy(out[12:], body.Bytes())
	return out
}

func makeCustodyTestSignedOracleReport(
	t *testing.T,
	priv ed25519.PrivateKey,
	programID, ledgerID string,
	slot uint64,
	phase, recIdx uint8,
	priceP2 uint64,
) onchain.WENMiningOracleReportPayload {
	t.Helper()
	progRaw, _ := onchain.Key(programID)
	ledgerRaw, _ := onchain.Key(ledgerID)
	var progK, ledgerK [32]byte
	copy(progK[:], progRaw)
	copy(ledgerK[:], ledgerRaw)

	var prices [7]uint64
	var pStrs []string
	for i := 0; i < 7; i++ {
		prices[i] = priceP2
		pStrs = append(pStrs, strconv.FormatUint(priceP2, 10))
	}
	dig := sha256.Sum256([]byte("custody-oracle-test"))
	rep := onchain.WENMiningPriceWindowReport{
		Slot:            slot,
		Phase:           phase,
		Recorder:        recIdx,
		PricesP2:        prices,
		ValidMask:       0x7f,
		WindowDigest:    dig,
		MaxClockBoundUs: 1000,
	}
	digest := onchain.WENMiningWindowReportDigest(progK, ledgerK, rep)
	sig := ed25519.Sign(priv, digest[:])
	return onchain.WENMiningOracleReportPayload{
		Schema:         "wen-lean-recorder-report/1",
		RecorderIndex:  recIdx,
		RecorderPubkey: onchain.Base58(priv.Public().(ed25519.PublicKey)),
		Report: onchain.WENMiningOracleReportInner{
			Slot:            strconv.FormatUint(slot, 10),
			Phase:           phase,
			Recorder:        recIdx,
			PricesP2:        pStrs,
			ValidMask:       0x7f,
			WindowDigest:    hex.EncodeToString(dig[:]),
			MaxClockBoundUs: 1000,
		},
		SignatureHex: hex.EncodeToString(sig),
	}
}

func setupP1CustodyWallet(t *testing.T, rt http.RoundTripper, allowSelfKeeper bool) (*Service, WalletPublic) {
	t.Helper()
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FixtureMode:  rt == nil,
		FastKDF:      true,
		RPCTransport: rt,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	w, err := svc.CreateNativeWallet(ctx, "Keeper Miner", RoleMining, "https://api.devnet.solana.com")
	if err != nil {
		t.Fatal(err)
	}
	pol := WalletPolicy{
		Role:              RoleMining,
		ApprovalMode:      ApprovalBoundedAuto,
		AutoApproveMaxUSD: 25.0,
		Operations:        AllMiningOperations(),
		Programs:          []string{SolanaSystemProgram, SolanaComputeBudget, SolanaTokenProgram, SolanaATAProgram, onchain.WENMiningDevnetProgramID},
		SOLCap: AssetCap{
			Asset:       "solana:native",
			Symbol:      "SOL",
			Decimals:    9,
			MaxPerTxRaw: 100_000_000,
			MaxDailyRaw: 200_000_000,
		},
		Mining: &MiningPolicy{
			Cluster:               "devnet",
			ProgramID:             onchain.WENMiningDevnetProgramID,
			LedgerID:              onchain.WENMiningDevnetLedgerID,
			ExpectedELFSHA256:     onchain.WENMiningDevnetELFSHA256,
			MaxSOLPerRoundLamport: 50_000_000,
			MaxDailySOLLamports:   150_000_000,
			AllowedStrategies:     []string{"wide"},
			AutoClaim:             true,
			AllowFallbackCrank:    true,
			AllowSelfKeeper:       allowSelfKeeper,
		},
	}
	w, err = svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy: %v", err)
	}
	return svc, w
}

func TestMiningPolicyAllowSelfKeeperWideningAndGasCaps(t *testing.T) {
	t.Parallel()
	prev := &MiningPolicy{Cluster: "devnet", AllowFallbackCrank: true, AllowSelfKeeper: false}
	next := &MiningPolicy{Cluster: "devnet", AllowFallbackCrank: true, AllowSelfKeeper: true}
	if IsMiningPolicyTighterOrEqual(prev, next) {
		t.Fatal("enabling AllowSelfKeeper must be treated as policy widening")
	}
	if !IsMiningPolicyTighterOrEqual(next, prev) {
		t.Fatal("disabling AllowSelfKeeper should be allowed as tightening")
	}
	if effectiveDailyKeeperGasCap(prev) != MaxDailyFallbackGasLamports {
		t.Fatalf("want 5M fallback cap, got %d", effectiveDailyKeeperGasCap(prev))
	}
	if effectiveDailyKeeperGasCap(next) != DefaultMaxDailyKeeperGasLamports {
		t.Fatalf("want 25M keeper cap, got %d", effectiveDailyKeeperGasCap(next))
	}

	// Verify disabled AllowSelfKeeper blocks OpenRound & ReclaimRent, while enabled permits them.
	svc, w := setupP1CustodyWallet(t, nil, false)
	ctx := context.Background()
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:  w.ID,
		Operation: MiningOpOpenRound,
		WENMining: &WENMiningRequest{RoundSlot: 901, OpenShardCount: 4},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when AllowSelfKeeper=false, got %v", err)
	}

	// Tightening vs widening: UpdatePolicy with AllowSelfKeeper=true succeeds when owner confirmed.
	nextPol := w.Policy
	m := *nextPol.Mining
	m.AllowSelfKeeper = true
	nextPol.Mining = &m
	w, err := svc.UpdatePolicy(ctx, w.ID, nextPol, true, w.Policy.PolicyHash, "owner")
	if err != nil {
		t.Fatalf("UpdatePolicy AllowSelfKeeper=true: %v", err)
	}

	// OpenRound & ReclaimRent succeed autonomously under AllowSelfKeeper=true.
	revOpen, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpOpenRound,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{RoundSlot: 901, OpenShardCount: 4},
	})
	if err != nil {
		t.Fatalf("MiningOpOpenRound PrepareReview failed: %v", err)
	}
	if _, err := svc.ExecuteNativeReview(ctx, w.ID, revOpen.ID, "mining-engine"); err != nil {
		t.Fatalf("MiningOpOpenRound ExecuteNativeReview failed: %v", err)
	}

	for _, tc := range []struct {
		name string
		req  WENMiningRequest
	}{
		{"close_pages", WENMiningRequest{RoundSlot: 900, ReclaimAction: "close_pages", ReclaimPages: []uint32{0, 1}}},
		{"close_shard_pages", WENMiningRequest{RoundSlot: 900, ReclaimAction: "close_shard_pages", ShardID: 1, ReclaimPages: []uint32{0}}},
		{"close_shards", WENMiningRequest{RoundSlot: 900, ReclaimAction: "close_shards", ShardIDs: []uint8{0, 1}}},
		{"close_round", WENMiningRequest{RoundSlot: 900, ReclaimAction: "close_round"}},
	} {
		rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
			WalletID:    w.ID,
			Operation:   MiningOpReclaimRent,
			IsBotOrAuto: true,
			WENMining:   &tc.req,
		})
		if err != nil {
			t.Fatalf("%s PrepareReview failed: %v", tc.name, err)
		}
		if _, err := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "mining-engine"); err != nil {
			t.Fatalf("%s ExecuteNativeReview failed: %v", tc.name, err)
		}
	}

	// Enforce 25_000_000 keeper gas cap: pushing spent/reserved near 25M blocks next keeper op.
	dayUTC := svc.now().UTC().Format("2006-01-02")
	if _, err := svc.db.Exec(`UPDATE mining_fallback_gas SET spent_lamports = ? WHERE wallet_id = ? AND day_utc = ?`, DefaultMaxDailyKeeperGasLamports-5_000, w.ID, dayUTC); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpOpenRound,
		IsBotOrAuto: true,
		WENMining:   &WENMiningRequest{RoundSlot: 902, OpenShardCount: 4},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied when 25M keeper gas cap exhausted, got %v", err)
	}
}

func TestCustodySubmitPriceWindowLiveRuntimeVerificationAndRejection(t *testing.T) {
	t.Parallel()
	var privs [3]ed25519.PrivateKey
	var pubs [3][32]byte
	for i := 0; i < 3; i++ {
		pub, priv, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		privs[i] = priv
		copy(pubs[i][:], pub)
	}
	rtFrame := encodeTestRuntimeFrame(t, onchain.WENMiningDevnetLedgerID, pubs)
	rtPDA, _ := onchain.WENMiningRuntimePDA(onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID)
	var fakeBH [32]byte
	fakeBH[0] = 55

	rt := p1RoundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		var rpcReq struct {
			ID     any               `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(body, &rpcReq)

		var result any
		switch rpcReq.Method {
		case "getGenesisHash":
			result = SolanaDevnetGenesis
		case "getHealth":
			result = "ok"
		case "getSlot":
			result = uint64(100)
		case "getBalance":
			result = map[string]any{"value": uint64(3_500_000_000)}
		case "getAccountInfo":
			var key string
			if len(rpcReq.Params) > 0 {
				_ = json.Unmarshal(rpcReq.Params[0], &key)
			}
			if key == rtPDA {
				result = map[string]any{
					"value": map[string]any{
						"owner":      onchain.WENMiningDevnetProgramID,
						"executable": false,
						"data":       []string{base64.StdEncoding.EncodeToString(rtFrame), "base64"},
					},
				}
			} else {
				result = map[string]any{"value": nil}
			}
		case "getLatestBlockhash":
			result = map[string]any{
				"value": map[string]any{
					"blockhash":            onchain.Base58(fakeBH[:]),
					"lastValidBlockHeight": 12345,
				},
			}
		case "getRecentPrioritizationFees":
			result = []any{}
		case "simulateTransaction":
			result = map[string]any{"value": map[string]any{"err": nil}}
		default:
			result = map[string]any{}
		}
		respBytes, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      rpcReq.ID,
			"result":  result,
		})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(respBytes)),
		}, nil
	})

	svc, w := setupP1CustodyWallet(t, rt, true)
	ctx := context.Background()

	r0 := makeCustodyTestSignedOracleReport(t, privs[0], onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID, 777, 0, 0, 9_500_000)
	r1 := makeCustodyTestSignedOracleReport(t, privs[1], onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID, 777, 0, 1, 9_500_100)

	// Valid reports verified against Runtime PDA from mock RPC succeed even with empty RuntimeRecorders!
	rev, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpSubmitPriceWindow,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			RoundSlot:     777,
			OracleReports: []onchain.WENMiningOracleReportPayload{r0, r1},
		},
	})
	if err != nil {
		t.Fatalf("MiningOpSubmitPriceWindow valid failed: %v", err)
	}
	if len(rev.UnsignedTxBase64) == 0 {
		t.Fatal("expected non-empty unsigned transaction")
	}

	// Tampered signature MUST be rejected by fased-signer independent Runtime verification.
	forged := r0
	forged.SignatureHex = strings.Repeat("aa", 64)
	if _, err := svc.PrepareReview(ctx, PrepareReviewRequest{
		WalletID:    w.ID,
		Operation:   MiningOpSubmitPriceWindow,
		IsBotOrAuto: true,
		WENMining: &WENMiningRequest{
			RoundSlot:     777,
			OracleReports: []onchain.WENMiningOracleReportPayload{forged, r1},
		},
	}); !errors.Is(err, ErrPolicyDenied) {
		t.Fatalf("expected ErrPolicyDenied for forged oracle signature, got %v", err)
	}
}
