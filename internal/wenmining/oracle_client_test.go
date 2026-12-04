package wenmining

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func buildSignedOracleTestPayload(
	t *testing.T,
	priv ed25519.PrivateKey,
	program, ledger [32]byte,
	slot uint64,
	phase, recIdx uint8,
	priceP2 uint64,
) onchain.WENMiningOracleReportPayload {
	t.Helper()
	var prices [7]uint64
	var pStrs []string
	for i := 0; i < 7; i++ {
		prices[i] = priceP2
		pStrs = append(pStrs, strconv.FormatUint(priceP2, 10))
	}
	dig := sha256.Sum256([]byte("test-oracle-window"))
	rep := onchain.WENMiningPriceWindowReport{
		Slot:            slot,
		Phase:           phase,
		Recorder:        recIdx,
		PricesP2:        prices,
		ValidMask:       0x7f,
		WindowDigest:    dig,
		MaxClockBoundUs: 1200,
	}
	digest := onchain.WENMiningWindowReportDigest(program, ledger, rep)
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
			MaxClockBoundUs: 1200,
		},
		SignatureHex: hex.EncodeToString(sig),
	}
}

func TestOracleClientFetchInfoAndVerifiedQuorum(t *testing.T) {
	t.Parallel()
	progB58 := onchain.WENMiningDevnetProgramID
	ledgerB58 := onchain.WENMiningDevnetLedgerID
	progRaw, _ := onchain.Key(progB58)
	ledgerRaw, _ := onchain.Key(ledgerB58)
	var progK, ledgerK [32]byte
	copy(progK[:], progRaw)
	copy(ledgerK[:], ledgerRaw)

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

	var reportCalls atomic.Int32
	var servers [3]*httptest.Server
	eps := make([]string, 3)

	for i := 0; i < 3; i++ {
		idx := uint8(i)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/oracle/info":
				if idx == 2 {
					http.Error(w, "down", http.StatusServiceUnavailable)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"schema":           "wen-oracle-info/1",
					"recorderIndex":    idx,
					"recorderPubkey":   onchain.Base58(pubs[idx][:]),
					"latestWindowSlot": "900",
					"latestPhase":      0,
				})
			case "/v1/oracle/report/900/0":
				reportCalls.Add(1)
				if idx == 2 {
					// Slow/tampered 3rd node: wait briefly or test signature tampering.
					tampered := buildSignedOracleTestPayload(t, privs[0], progK, ledgerK, 900, 0, idx, 9_500_000)
					_ = json.NewEncoder(w).Encode(tampered)
					return
				}
				payload := buildSignedOracleTestPayload(t, privs[idx], progK, ledgerK, 900, 0, idx, 9_500_000+uint64(idx*100))
				_ = json.NewEncoder(w).Encode(payload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		servers[i] = srv
		eps[i] = srv.URL
	}

	nowT := time.Unix(1_700_000_000, 0)
	oc := NewOracleClient(&http.Client{Timeout: 2 * time.Second}, true, func() time.Time { return nowT })

	info := oc.FetchInfo(context.Background(), "devnet", eps)
	if !info.QuorumMet || info.Online != 2 || info.Total != 3 {
		t.Fatalf("unexpected info quorum: %+v", info)
	}
	if cached := oc.CachedStatus("devnet"); cached == nil || !cached.QuorumMet {
		t.Fatalf("expected CachedStatus hit, got %+v", cached)
	}

	clique, err := oc.FetchVerifiedQuorumReports(context.Background(), progB58, ledgerB58, 900, 0, pubs, eps, nil)
	if err != nil {
		t.Fatalf("FetchVerifiedQuorumReports failed: %v", err)
	}
	if len(clique) != 2 {
		t.Fatalf("expected 2 verified agreeing reports (3rd tampered rejected), got %d", len(clique))
	}

	// Subsequent call returns nodes 0 & 1 from cache without re-fetching them.
	before := reportCalls.Load()
	clique2, err := oc.FetchVerifiedQuorumReports(context.Background(), progB58, ledgerB58, 900, 0, pubs, eps, &onchain.WENMiningWindowVotes{
		VotedMask: 0b001, // recorder 0 already voted on-chain -> only recorder 1 returned for clique completion
	})
	if err != nil {
		t.Fatalf("cached FetchVerifiedQuorumReports failed: %v", err)
	}
	if len(clique2) != 1 || clique2[0].Report.Recorder != 1 {
		t.Fatalf("expected only remaining recorder 1, got %+v", clique2)
	}
	if after := reportCalls.Load(); after != before+1 {
		// Node 2 (uncached because invalid) was retried, nodes 0 and 1 served from cache.
		t.Fatalf("expected only uncached node 2 to be retried (before=%d after=%d)", before, after)
	}
}
