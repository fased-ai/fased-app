package wenmining

import (
	"crypto/ed25519"
	"crypto/sha256"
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

	nowUnix := int64(1796431000)
	var serveMirrorOnline atomic.Bool
	var serveSeq5 atomic.Bool
	seq5Bytes := signManifestForTest(t, priv, keyID, "5", nowUnix)

	primaryDown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "edge outage", http.StatusServiceUnavailable)
	}))
	defer primaryDown.Close()

	secondaryMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !serveMirrorOnline.Load() {
			http.Error(w, "mirror unavailable", http.StatusServiceUnavailable)
			return
		}
		if serveSeq5.Load() {
			_, _ = w.Write(seq5Bytes)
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
	if !st1.Pinned || st1.Sequence != 4 || !st1.Compatible {
		t.Fatalf("unexpected mirror-synced manifest status: %+v", st1)
	}
	if st1.Source != secondaryMirror.URL || st1.LastSyncError != "" {
		t.Fatalf("expected source=%q and empty LastSyncError, got source=%q err=%q", secondaryMirror.URL, st1.Source, st1.LastSyncError)
	}

	// 2. All HTTP mirrors unreachable on fresh custody -> seeds compiled-in embedded manifest,
	//    then upgrades cleanly when a seq=5 mirror comes online, and never rolls back on outage.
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
	if !st2.Pinned || st2.Sequence != 4 || !st2.Compatible || st2.Source != "embedded" {
		t.Fatalf("unexpected embedded-seeded status: %+v", st2)
	}
	if !strings.Contains(st2.LastSyncError, "embedded") {
		t.Fatalf("expected LastSyncError to note embedded fallback, got %q", st2.LastSyncError)
	}

	// 3. Mirror recovers with signed sequence 5 -> upgrades cleanly over embedded seq 4.
	serveSeq5.Store(true)
	serveMirrorOnline.Store(true)
	st3, err := eng2.SyncManifest(ctx)
	if err != nil {
		t.Fatalf("expected seq 5 upgrade SyncManifest to succeed, got %v", err)
	}
	if !st3.Pinned || st3.Sequence != 5 || st3.Source != secondaryMirror.URL || st3.LastSyncError != "" {
		t.Fatalf("unexpected upgraded manifest status: %+v", st3)
	}

	// 4. Subsequent total outage preserves pinned seq 5 (never rolls back to embedded seq 4).
	serveMirrorOnline.Store(false)
	st4, err := eng2.SyncManifest(ctx)
	if err == nil {
		t.Fatal("expected error when live mirrors fail after already pinning seq 5")
	}
	if !st4.Pinned || st4.Sequence != 5 {
		t.Fatalf("expected seq 5 preserved without rollback, got %+v", st4)
	}
}
