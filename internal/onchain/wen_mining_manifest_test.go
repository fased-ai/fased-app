package onchain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

// Real signed manifest emitted by token/sat and published in wen/public/.well-known/wen-lean-v1.json.
const realPhase1ManifestJSON = `{
  "version": 1,
  "keyId": "2a7999659ee95287425ea6beba53b849857ca93e2ccb014ef699bd77bb7b53cb",
  "payload": {"schema":"wen-lean-v1-deployment-manifest/1","sequence":"2","issuedAt":1795914417,"expiresAt":1827450417,"minFasedVersion":"0.5.0","protocolSchemaHash":"76d3a86010f7e22a02006fdce70b79b7773dd2cd0f0462bef28548bbcb7d5d72","clusters":{"devnet":{"status":"active","genesisHash":"EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG","programId":"WAcbznz9veHLEU4qup2eqvwQcGzLeV7hYvAtfaQTrVY","programDataAddress":"6YHn2R8rauQs5JT1ACd6oyrZ5PsJ2SKEP6oZLdvx1S7z","ledgerId":"DXYmEs4veeHR5sFXMdnsfmrjL3gEuGhuawcQwxgb5V46","mint":"9GYRUQfTjz68Fuab7Mt1r9F8NT7YpV7qKyARw66RRwUE","btcMint":"2bBh5wMSYniLm8jpH9JtR4sxw4BCx7Q2q2AkX2FmGsd9","expectedElfBytes":641664,"expectedElfSha256":"944c26aa5ba1644bdfbed1fe697ab1cf25473b04ec0e2c2cb7da8ab5d6342612","deploymentSlot":"527416520","allowedUpgradeAuthorities":["C9y1TCfmUh3DbCpec1GvuuWdV4EYcE2N23tsgcUbgJ4N"],"allowImmutable":true,"minStakeAtoms":"1000000000","lookupTable":"","releaseNotesUrl":"https://docs.wen.network"},"mainnet-beta":{"status":"pending","genesisHash":"5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d","programId":"","programDataAddress":"","ledgerId":"","mint":"","btcMint":"cbbtcf3aa214zXHbiAZQwf4122FBYbraNdFqgw4iMij","expectedElfBytes":643840,"expectedElfSha256":"db7172b08c93b5136b83383bcaef183c1b8f31b269beb847a4ffe0521293af4d","deploymentSlot":"0","allowedUpgradeAuthorities":[],"allowImmutable":true,"minStakeAtoms":"1000000000","lookupTable":"","releaseNotesUrl":"https://docs.wen.network"}}},
  "signature": "AgZKHPoZnTHlCENxM7gvPDYpU0eF3Babzc3eun/xnT+EjUWxHPofLG8sL1Zislk6iHrcz+6+yJeRqVqTF1FQDw=="
}`

func signTestManifest(t *testing.T, priv ed25519.PrivateKey, keyID string, payload []byte) []byte {
	t.Helper()
	msg := append([]byte(WENMiningManifestDomain), payload...)
	sig := ed25519.Sign(priv, msg)
	raw, err := json.Marshal(WENMiningManifestEnvelope{
		Version:   1,
		KeyID:     keyID,
		Payload:   payload,
		Signature: sig,
	})
	if err != nil {
		t.Fatalf("marshal test manifest: %v", err)
	}
	return raw
}

func TestWENMiningManifestVerifyRealSignedPhase1AndGuards(t *testing.T) {
	t.Parallel()

	now := int64(1795915000)
	vm, err := VerifyWENMiningManifest([]byte(realPhase1ManifestJSON), WENMiningManifestVerifyOptions{
		NowUnix:       now,
		MinSequence:   2,
		ClientVersion: "0.0.0-core.1",
	})
	if err != nil {
		t.Fatalf("VerifyWENMiningManifest(real manifest) failed: %v", err)
	}
	if !vm.Compatible || vm.SequenceNum != 2 {
		t.Fatalf("expected compatible seq=2, got %+v", vm)
	}
	if vm.PayloadSHA256 != "5938c4fe6dd04c841e8ea4d391815538c92d10afbdc792b4e2bfb5cc27e2cecb" {
		t.Fatalf("unexpected manifest payload sha256: %s", vm.PayloadSHA256)
	}
	if vm.Payload.Clusters["devnet"].Status != "active" || vm.Payload.Clusters["mainnet-beta"].Status != "pending" {
		t.Fatalf("unexpected cluster statuses: %+v", vm.Payload.Clusters)
	}

	// Tampered payload rejected.
	tampered := strings.Replace(realPhase1ManifestJSON, `"sequence":"2"`, `"sequence":"3"`, 1)
	if _, err := VerifyWENMiningManifest([]byte(tampered), WENMiningManifestVerifyOptions{NowUnix: now}); err == nil {
		t.Fatal("expected tampered manifest failure")
	}

	// Sequence rollback rejected.
	if _, err := VerifyWENMiningManifest([]byte(realPhase1ManifestJSON), WENMiningManifestVerifyOptions{NowUnix: now, MinSequence: 3}); err == nil {
		t.Fatal("expected rollback rejection")
	}

	// Expired manifest rejected.
	if _, err := VerifyWENMiningManifest([]byte(realPhase1ManifestJSON), WENMiningManifestVerifyOptions{NowUnix: 1827450418}); err == nil {
		t.Fatal("expected expiration rejection")
	}

	// Old binary (< 0.5.0) triggers fail-closed Compatible=false gate without signature error.
	vmOld, err := VerifyWENMiningManifest([]byte(realPhase1ManifestJSON), WENMiningManifestVerifyOptions{NowUnix: now, ClientVersion: "0.4.9"})
	if err != nil || vmOld.Compatible || !strings.Contains(vmOld.CompatibilityError, "Update Required") {
		t.Fatalf("expected Update Required for v0.4.9, got compat=%v err=%q %v", vmOld.Compatible, vmOld.CompatibilityError, err)
	}

	// Signed payload with mismatched protocolSchemaHash triggers fail-closed Compatible=false gate.
	pub, priv, _ := ed25519.GenerateKey(nil)
	sum := sha256.Sum256(pub)
	keyID := hex.EncodeToString(sum[:])
	extra := map[string]string{keyID: hex.EncodeToString(pub)}
	changedSchema := WENMiningManifestPayload{
		Schema:             WENMiningManifestSchema,
		Sequence:           "3",
		IssuedAt:           now - 10,
		ExpiresAt:          now + 3600,
		MinFasedVersion:    "0.5.0",
		ProtocolSchemaHash: strings.Repeat("a", 64),
		Clusters:           vm.Payload.Clusters,
	}
	pBytes, _ := json.Marshal(changedSchema)
	signedBadSchema := signTestManifest(t, priv, keyID, pBytes)
	vmSchema, err := VerifyWENMiningManifest(signedBadSchema, WENMiningManifestVerifyOptions{
		NowUnix:      now,
		ExtraKeysHex: extra,
	})
	if err != nil || vmSchema.Compatible || !strings.Contains(vmSchema.CompatibilityError, "schema") {
		t.Fatalf("expected schema incompatibility verdict, got compat=%v err=%q %v", vmSchema.Compatible, vmSchema.CompatibilityError, err)
	}
}

func FuzzVerifyWENMiningManifest(f *testing.F) {
	f.Add([]byte(realPhase1ManifestJSON))
	f.Add([]byte(`{"version":1,"keyId":"bad"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = VerifyWENMiningManifest(data, WENMiningManifestVerifyOptions{NowUnix: 1795836000})
	})
}
