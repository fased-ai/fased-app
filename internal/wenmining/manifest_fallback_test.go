package wenmining

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/manifests"
)

func signManifestForTest(t *testing.T, priv ed25519.PrivateKey, keyID string, seq string, now int64) []byte {
	t.Helper()
	mintID, err := onchain.WENMiningMintPDA(onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID)
	if err != nil {
		t.Fatalf("derive devnet mint PDA: %v", err)
	}
	payloadBytes, err := json.Marshal(onchain.WENMiningManifestPayload{
		Schema:             onchain.WENMiningManifestSchema,
		Sequence:           seq,
		IssuedAt:           now - 60,
		ExpiresAt:          now + 86400,
		MinFasedVersion:    "0.5.0",
		ProtocolSchemaHash: onchain.WENMiningProtocolSchemaHash,
		Clusters: map[string]onchain.WENMiningManifestCluster{
			"devnet": {
				Status:            "active",
				GenesisHash:       custody.SolanaDevnetGenesis,
				ProgramID:         onchain.WENMiningDevnetProgramID,
				LedgerID:          onchain.WENMiningDevnetLedgerID,
				Mint:              mintID,
				BTCMint:           onchain.WENMiningDevnetBTCMint,
				ExpectedELFBytes:  onchain.WENMiningDevnetELFBytes,
				ExpectedELFSHA256: onchain.WENMiningDevnetELFSHA256,
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	msg := append([]byte(onchain.WENMiningManifestDomain), payloadBytes...)
	envBytes, err := json.Marshal(onchain.WENMiningManifestEnvelope{
		Version:   1,
		KeyID:     keyID,
		Payload:   json.RawMessage(payloadBytes),
		Signature: ed25519.Sign(priv, msg),
	})
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	return envBytes
}

func TestSyncManifestMirrorAndEmbeddedFallback(t *testing.T) {
	t.Setenv("FASED_FAST_TEST_KDF", "1")
	ctx := t.Context()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pub)
	keyID := hex.EncodeToString(sum[:])

	var seed struct {
		Payload onchain.WENMiningManifestPayload
	}
	if err := json.Unmarshal(manifests.WENLeanV1JSON, &seed); err != nil {
		t.Fatal(err)
	}
	nowUnix := seed.Payload.IssuedAt + 60
	base, err := strconv.ParseUint(seed.Payload.Sequence, 10, 63)
	if err != nil {
		t.Fatal(err)
	}
	var serveMirrorOnline atomic.Bool
	var serveNewer atomic.Bool
	newerBytes := signManifestForTest(t, priv, keyID, strconv.FormatUint(base+1, 10), nowUnix)

	var stalePrimary atomic.Bool
	primaryDown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if stalePrimary.Load() {
			_, _ = w.Write(manifests.WENLeanV1JSON)
			return
		}
		http.Error(w, "edge outage", http.StatusServiceUnavailable)
	}))
	defer primaryDown.Close()

	secondaryMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !serveMirrorOnline.Load() {
			http.Error(w, "mirror unavailable", http.StatusServiceUnavailable)
			return
		}
		if serveNewer.Load() {
			_, _ = w.Write(newerBytes)
			return
		}
		_, _ = w.Write(manifests.WENLeanV1JSON)
	}))
	defer secondaryMirror.Close()

	// 1. Primary mirror fails -> falls back to secondary mirror cleanly.
	cust1, err := custody.NewService(custody.Config{
		DataDir: t.TempDir(),
		FastKDF: true,
		Now:     func() time.Time { return time.Unix(nowUnix, 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cust1.Close()

	serveMirrorOnline.Store(true)
	eng1, err := NewEngine(Config{
		DataDir:        t.TempDir(),
		Custody:        cust1,
		FixtureMode:    true,
		HTTPClient:     secondaryMirror.Client(),
		ManifestURLs:   []string{primaryDown.URL, secondaryMirror.URL},
		Now:            func() time.Time { return time.Unix(nowUnix, 0).UTC() },
		KeeperInterval: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng1.Close()

	st1, err := eng1.SyncManifest(ctx)
	if err != nil {
		t.Fatalf("expected mirror fallback SyncManifest to succeed, got %v", err)
	}
	if !st1.Pinned || st1.Sequence != base || !st1.Compatible {
		t.Fatalf("unexpected mirror-synced manifest status: %+v", st1)
	}
	if st1.Source != secondaryMirror.URL || st1.LastSyncError != "" {
		t.Fatalf("expected source=%q and empty LastSyncError, got source=%q err=%q", secondaryMirror.URL, st1.Source, st1.LastSyncError)
	}

	// 2. All HTTP mirrors unreachable on fresh custody -> seeds compiled-in embedded manifest,
	//    then upgrades cleanly when a newer mirror comes online, and never rolls back on outage.
	cust2, err := custody.NewService(custody.Config{
		DataDir:            t.TempDir(),
		FastKDF:            true,
		ManifestVerifyKeys: map[string]string{keyID: hex.EncodeToString(pub)},
		Now:                func() time.Time { return time.Unix(nowUnix, 0).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cust2.Close()

	serveMirrorOnline.Store(false)
	eng2, err := NewEngine(Config{
		DataDir:        t.TempDir(),
		Custody:        cust2,
		FixtureMode:    true,
		HTTPClient:     secondaryMirror.Client(),
		ManifestURLs:   []string{primaryDown.URL, secondaryMirror.URL},
		Now:            func() time.Time { return time.Unix(nowUnix, 0).UTC() },
		KeeperInterval: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng2.Close()
	eng2.embeddedManifest = manifests.WENLeanV1JSON

	st2, err := eng2.SyncManifest(ctx)
	if err != nil {
		t.Fatalf("expected embedded fallback SyncManifest to succeed during outage, got %v", err)
	}
	if !st2.Pinned || st2.Sequence != base || !st2.Compatible || st2.Source != "embedded" {
		t.Fatalf("unexpected embedded-seeded status: %+v", st2)
	}
	if !strings.Contains(st2.LastSyncError, "embedded") {
		t.Fatalf("expected LastSyncError to note embedded fallback, got %q", st2.LastSyncError)
	}

	// 3. Mirror recovers with signed sequence 5 -> upgrades cleanly over embedded seed.
	stalePrimary.Store(true)
	serveNewer.Store(true)
	serveMirrorOnline.Store(true)
	st3, err := eng2.SyncManifest(ctx)
	if err != nil {
		t.Fatalf("expected new sequence upgrade SyncManifest to succeed, got %v", err)
	}
	if !st3.Pinned || st3.Sequence != base+1 || st3.Source != secondaryMirror.URL || st3.LastSyncError != "" {
		t.Fatalf("unexpected upgraded manifest status: %+v", st3)
	}

	// A still-valid old primary cannot undo an upgrade.
	serveNewer.Store(false)
	if st, err := eng2.SyncManifest(ctx); err == nil || st.Sequence != base+1 {
		t.Fatalf("rollback accepted: %+v %v", st, err)
	}
	stalePrimary.Store(false)
	// 4. Subsequent total outage preserves pinned new sequence (never rolls back to embedded seed).
	serveMirrorOnline.Store(false)
	st4, err := eng2.SyncManifest(ctx)
	if err == nil {
		t.Fatal("expected error when live mirrors fail after already pinning new sequence")
	}
	if !st4.Pinned || st4.Sequence != base+1 {
		t.Fatalf("expected new sequence preserved without rollback, got %+v", st4)
	}
}

func TestConflictingSignedMirrorsDoNotPin(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(pub)
	id := hex.EncodeToString(hash[:])
	now := time.Now().Unix()
	store, err := custody.NewService(custody.Config{DataDir: t.TempDir(), FastKDF: true, ManifestVerifyKeys: map[string]string{id: hex.EncodeToString(pub)}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var urls []string
	for _, delta := range []int64{0, 1} {
		body := signManifestForTest(t, priv, id, "12", now+delta)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
		defer srv.Close()
		urls = append(urls, srv.URL)
	}
	eng, err := NewEngine(Config{DataDir: t.TempDir(), Custody: store, FixtureMode: true, HTTPClient: http.DefaultClient, ManifestURLs: urls, KeeperInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if st, err := eng.SyncManifest(t.Context()); err == nil || !strings.Contains(err.Error(), "conflicting") || st.Pinned {
		t.Fatalf("expected conflict before custody write: %+v %v", st, err)
	}
}

func TestPublishedManifestRecorderPins(t *testing.T) {
	seed, err := embeddedFloor(manifests.WENLeanV1JSON)
	if err != nil {
		t.Fatal(err)
	}
	eng := &Engine{fixture: true}
	b := clusterBinding{Cluster: "devnet", Manifest: &seed}
	signed := seed.Payload.Clusters[b.Cluster]
	expected := signed.OracleEndpoints
	if len(expected) == 0 {
		expected = DefaultOracleEndpoints[:]
	}
	if !slices.Equal(eng.resolveOracleEndpoints(b), expected) || len(signed.OraclePubkeys) != 3 || !slices.Equal(eng.resolveOracleExpectedPubkeys(t.Context(), b), signed.OraclePubkeys) {
		t.Fatal("did not retain signed recorder keys with the selected endpoints")
	}
}
