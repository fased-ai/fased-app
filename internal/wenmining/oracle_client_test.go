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
	"strings"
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
					"clockSynced":      true,
					"clockBoundUs":     17900 + uint64(idx),
					"latestWindowSlot": "900",
					"latestPhase":      0,
				})
			case "/v1/oracle/latest":
				oldRep := buildSignedOracleTestPayload(t, privs[idx], progK, ledgerK, 899, 1, idx, 9_400_000+uint64(idx*100))
				newRep := buildSignedOracleTestPayload(t, privs[idx], progK, ledgerK, 900, 0, idx, 9_500_000+uint64(idx*100))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"schema":         "wen-oracle-latest/1",
					"recorderIndex":  idx,
					"recorderPubkey": onchain.Base58(pubs[idx][:]),
					"reports":        []onchain.WENMiningOracleReportPayload{oldRep, newRep},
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

	info := oc.FetchInfo(context.Background(), "devnet", eps, onchain.Base58(pubs[0][:]), onchain.Base58(pubs[1][:]), onchain.Base58(pubs[2][:]))
	if !info.QuorumMet || info.Online != 2 || info.Total != 3 {
		t.Fatalf("unexpected info quorum: %+v", info)
	}
	if !info.Nodes[0].PubkeyVerified || info.Nodes[0].ClockSynced == nil || !*info.Nodes[0].ClockSynced || info.Nodes[0].ClockBoundUs != 17900 {
		t.Fatalf("expected verified pubkey and clock telemetry on node 0, got %+v", info.Nodes[0])
	}
	if cached := oc.CachedStatus("devnet"); cached == nil || !cached.QuorumMet {
		t.Fatalf("expected CachedStatus hit, got %+v", cached)
	}

	latest, err := oc.FetchLatestReports(context.Background(), progB58, ledgerB58, pubs, eps)
	if err != nil {
		t.Fatalf("FetchLatestReports failed: %v", err)
	}
	if len(latest) != 3 || latest[0].Report.Slot != 900 || latest[1].Report.Slot != 900 {
		t.Fatalf("expected 3 newest reports from live reports wrapper at slot 900, got %+v", latest)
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

	// Already-finalized window must short-circuit to nil, nil even when reports are warm-cached and VotedMask covers all nodes.
	finalizedPrice := uint64(9_500_000)
	finClique, finErr := oc.FetchVerifiedQuorumReports(context.Background(), progB58, ledgerB58, 900, 0, pubs, eps, &onchain.WENMiningWindowVotes{
		VotedMask:      0b111,
		FinalizedPrice: &finalizedPrice,
	})
	if finErr != nil || finClique != nil {
		t.Fatalf("expected nil, nil on already-finalized window with warm cache, got clique=%+v err=%v", finClique, finErr)
	}
	// History inspects every recorder even with a warm quorum or missing close.
	rows := oc.inspectWindows(t.Context(), progK, ledgerK, pubs, eps, 900)
	for i, want := range []string{"valid", "valid", "invalid", "missing", "missing", "missing"} {
		if rows[i].Status != want || rows[i].Phase != uint8(i/3) || rows[i].Recorder != uint8(i%3) || (rows[i].MedianP2 != 0) != (want == "valid") {
			t.Fatalf("historical report %d: %+v", i, rows[i])
		}
	}
	swapped := []string{eps[1], eps[0], eps[2]}
	if bad := oc.inspectWindows(t.Context(), progK, ledgerK, pubs, swapped, 900); bad[0].Status == "valid" || bad[1].Status == "valid" {
		t.Fatal("recorder index changed")
	}

}

func TestOracleClientRejectsUnsyncedClockWideBoundAndIndexMismatch(t *testing.T) {
	t.Parallel()
	_, priv0, _ := ed25519.GenerateKey(nil)
	_, priv1, _ := ed25519.GenerateKey(nil)
	_, priv2, _ := ed25519.GenerateKey(nil)
	pub0 := onchain.Base58(priv0.Public().(ed25519.PublicKey))
	pub1 := onchain.Base58(priv1.Public().(ed25519.PublicKey))
	pub2 := onchain.Base58(priv2.Public().(ed25519.PublicKey))

	makeSrv := func(idx uint8, pub string, synced bool, boundUs uint64) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema":           "wen-oracle-info/1",
				"recorderIndex":    idx,
				"recorderPubkey":   pub,
				"clockSynced":      synced,
				"clockBoundUs":     boundUs,
				"latestWindowSlot": "901",
			})
		}))
	}
	s0 := makeSrv(0, pub0, false, 55_000) // unsynced clock -> rejected
	defer s0.Close()
	s1 := makeSrv(1, pub2, true, 55_000) // wrong pubkey -> rejected
	defer s1.Close()
	s2 := makeSrv(2, pub2, true, 55_000) // healthy
	defer s2.Close()

	oc := NewOracleClient(&http.Client{Timeout: 2 * time.Second}, true, nil)
	st := oc.FetchInfo(context.Background(), "devnet", []string{s0.URL, s1.URL, s2.URL}, pub0, pub1, pub2)
	if st.QuorumMet || st.Online != 1 {
		t.Fatalf("expected unsynced and pubkey-mismatched nodes to be marked unhealthy, got %+v", st)
	}
	if st.Nodes[0].Healthy || st.Nodes[0].Error != "oracle clock unsynced" {
		t.Fatalf("expected clock unsynced error on node 0, got %+v", st.Nodes[0])
	}
	if st.Nodes[1].Healthy || st.Nodes[1].Error != "recorder pubkey mismatch" {
		t.Fatalf("expected pubkey mismatch error on node 1, got %+v", st.Nodes[1])
	}
	if !st.Nodes[2].Healthy || !st.Nodes[2].PubkeyVerified {
		t.Fatalf("expected node 2 healthy & verified, got %+v", st.Nodes[2])
	}

	// Reject wide clockBoundUs (>250_000us) and recorderIndex mismatch.
	sWide := makeSrv(0, pub0, true, 300_000)
	defer sWide.Close()
	sWrongIdx := makeSrv(2, pub1, true, 20_000) // endpoint index 1 answers with recorderIndex 2
	defer sWrongIdx.Close()
	oc2 := NewOracleClient(&http.Client{Timeout: 2 * time.Second}, true, nil)
	st2 := oc2.FetchInfo(context.Background(), "devnet", []string{sWide.URL, sWrongIdx.URL, s2.URL}, pub0, pub1, pub2)
	if st2.Online != 1 || st2.Nodes[0].Healthy || !strings.Contains(st2.Nodes[0].Error, "clock bound too wide") {
		t.Fatalf("expected wide clock bound rejection on node 0, got %+v", st2.Nodes[0])
	}
	if st2.Nodes[1].Healthy || !strings.Contains(st2.Nodes[1].Error, "recorder index mismatch") {
		t.Fatalf("expected recorder index mismatch on node 1, got %+v", st2.Nodes[1])
	}
}

func TestOracleHistoryEvidence(t *testing.T) {
	var program, ledger [32]byte
	program[0], ledger[0] = 7, 9
	var keys [3][32]byte
	var endpoints []string
	for i := range keys {
		pub, private, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		copy(keys[i][:], pub)
		open := buildSignedOracleTestPayload(t, private, program, ledger, 900, 0, uint8(i), 9200123)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/oracle/report/900/0" {
				_ = json.NewEncoder(w).Encode(open)
				return
			}
			switch i {
			case 0:
				http.Error(w, "busy", 503)
			case 1:
				_, _ = w.Write([]byte("{"))
			case 2:
				_ = json.NewEncoder(w).Encode(open)
			}
		}))
		defer server.Close()
		endpoints = append(endpoints, server.URL)
	}
	client := NewOracleClient(&http.Client{Timeout: 2 * time.Second}, true, time.Now)
	proofs := client.inspectWindows(t.Context(), program, ledger, keys, endpoints, 900)
	for i, want := range []string{"valid", "valid", "valid", "unavailable", "invalid", "invalid"} {
		if proofs[i].Status != want {
			t.Errorf("row %d = %s, want %s", i, proofs[i].Status, want)
		}
	}
	for _, change := range []string{"program", "ledger", "recorders"} {
		p, l, k := program, ledger, keys
		switch change {
		case "program":
			p[0]++
		case "ledger":
			l[0]++
		case "recorders":
			k[0][0]++
		}
		if row := client.inspectWindows(t.Context(), p, l, k, endpoints, 900)[0]; row.Status != "invalid" || row.MedianP2 != 0 {
			t.Errorf("incorrect %s: %+v", change, row)
		}
	}
}
