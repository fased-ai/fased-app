package onchain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/manifests"
)

// Real signed manifest emitted by token/sat and published in wen/public/.well-known/wen-lean-v1.json.
const realPhase1ManifestJSON = `{
  "version": 1,
  "keyId": "2a7999659ee95287425ea6beba53b849857ca93e2ccb014ef699bd77bb7b53cb",
  "payload": {"schema":"wen-lean-v1-deployment-manifest/1","sequence":"3","issuedAt":1796200462,"expiresAt":1827736462,"minFasedVersion":"0.5.0","protocolSchemaHash":"76d3a86010f7e22a02006fdce70b79b7773dd2cd0f0462bef28548bbcb7d5d72","clusters":{"devnet":{"status":"active","genesisHash":"EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG","programId":"WAcbznz9veHLEU4qup2eqvwQcGzLeV7hYvAtfaQTrVY","programDataAddress":"6YHn2R8rauQs5JT1ACd6oyrZ5PsJ2SKEP6oZLdvx1S7z","ledgerId":"DXYmEs4veeHR5sFXMdnsfmrjL3gEuGhuawcQwxgb5V46","mint":"9GYRUQfTjz68Fuab7Mt1r9F8NT7YpV7qKyARw66RRwUE","btcMint":"2bBh5wMSYniLm8jpH9JtR4sxw4BCx7Q2q2AkX2FmGsd9","expectedElfBytes":642624,"expectedElfSha256":"0f1a356ce4960f2fa50d3792f79eb41c9a1e8c4f94f1ccf94c81ebef8e44bb46","deploymentSlot":"528605332","allowedUpgradeAuthorities":["C9y1TCfmUh3DbCpec1GvuuWdV4EYcE2N23tsgcUbgJ4N"],"allowImmutable":true,"minStakeAtoms":"1000000000","lookupTable":"","releaseNotesUrl":"https://docs.wen.network"},"mainnet-beta":{"status":"pending","genesisHash":"5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d","programId":"","programDataAddress":"","ledgerId":"","mint":"","btcMint":"cbbtcf3aa214zXHbiAZQwf4122FBYbraNdFqgw4iMij","expectedElfBytes":644896,"expectedElfSha256":"260e34771cdad30e0cb8d86aa19c7145bee9b0b295f39b62645514896cfd34c6","deploymentSlot":"0","allowedUpgradeAuthorities":[],"allowImmutable":true,"minStakeAtoms":"1000000000","lookupTable":"","releaseNotesUrl":"https://docs.wen.network"}}},
  "signature": "gseL7GEso1vRuls2cbRM4LniwOF2guTfXsb+HVLqTXZwK3+v6ot3dOYnVJvrY/LKFtSz0xn+g/Qq9T5fQaAqCQ=="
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

	now := int64(1796201000)
	vm, err := VerifyWENMiningManifest([]byte(realPhase1ManifestJSON), WENMiningManifestVerifyOptions{
		NowUnix:       now,
		MinSequence:   3,
		ClientVersion: "0.0.0-core.1",
	})
	if err != nil {
		t.Fatalf("VerifyWENMiningManifest(real manifest) failed: %v", err)
	}
	if !vm.Compatible || vm.SequenceNum != 3 {
		t.Fatalf("expected compatible seq=3, got %+v", vm)
	}
	if vm.PayloadSHA256 != "0294262e2bf58e0743f3f34a6e734cb3ce1c52a86902848e3e7721be060092ab" {
		t.Fatalf("unexpected manifest payload sha256: %s", vm.PayloadSHA256)
	}
	if vm.Payload.Clusters["devnet"].Status != "active" || vm.Payload.Clusters["mainnet-beta"].Status != "pending" {
		t.Fatalf("unexpected cluster statuses: %+v", vm.Payload.Clusters)
	}

	// Tampered payload rejected.
	tampered := strings.Replace(realPhase1ManifestJSON, `"sequence":"3"`, `"sequence":"4"`, 1)
	if _, err := VerifyWENMiningManifest([]byte(tampered), WENMiningManifestVerifyOptions{NowUnix: now}); err == nil {
		t.Fatal("expected tampered manifest failure")
	}

	// Sequence rollback rejected.
	if _, err := VerifyWENMiningManifest([]byte(realPhase1ManifestJSON), WENMiningManifestVerifyOptions{NowUnix: now, MinSequence: 4}); err == nil {
		t.Fatal("expected rollback rejection")
	}

	// Expired manifest rejected.
	if _, err := VerifyWENMiningManifest([]byte(realPhase1ManifestJSON), WENMiningManifestVerifyOptions{NowUnix: 1827736463}); err == nil {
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
		Sequence:           "4",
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

	// Extended manifest fields (oracleEndpoints, oraclePubkeys, fcodStaking) validate cleanly.
	validClusters := map[string]WENMiningManifestCluster{
		"devnet": func() WENMiningManifestCluster {
			c := vm.Payload.Clusters["devnet"]
			c.OracleEndpoints = []string{
				"https://oracle0.wen.network",
				"https://oracle1.wen.network",
				"https://oracle2.wen.network",
			}
			c.OraclePubkeys = []string{
				"C745kQBNohGPvAXLzcrQM8qUAhbjAK16sNWXCZdRtBZY",
				"8nbSCGXsBvxcvqwcRvrjaSMzitFWxzL9B9oH2JeoDSFH",
				"98q5JWQEcZguYuWwsjvRZ1uBFXARm3J9JQUHXwhcFfXR",
			}
			c.FcodStaking = &WENMiningManifestFcodPin{
				ProgramID:         "BbA19M4wUoxGN14bzoYPeeoRmA6EucVfZNEcBbVLYjDG",
				Mint:              "DEWEH6Z8ft6oJ4nyD9HXXo8Ld7TkJVKyKGEY9HJ5H8hc",
				ExpectedELFBytes:  262144,
				ExpectedELFSHA256: strings.Repeat("b", 64),
			}
			return c
		}(),
	}
	extPayload := WENMiningManifestPayload{
		Schema:             WENMiningManifestSchema,
		Sequence:           "4",
		IssuedAt:           now - 10,
		ExpiresAt:          now + 3600,
		MinFasedVersion:    "0.5.0",
		ProtocolSchemaHash: WENMiningProtocolSchemaHash,
		Clusters:           validClusters,
	}
	extBytes, _ := json.Marshal(extPayload)
	vmExt, err := VerifyWENMiningManifest(signTestManifest(t, priv, keyID, extBytes), WENMiningManifestVerifyOptions{
		NowUnix:      now,
		ExtraKeysHex: extra,
	})
	if err != nil || !vmExt.Compatible || len(vmExt.Payload.Clusters["devnet"].OracleEndpoints) != 3 {
		t.Fatalf("expected valid extended manifest, got vm=%+v err=%v", vmExt, err)
	}

	// Private/loopback oracle endpoint or duplicate oracle pubkey must fail verification.
	badEP := vmExt.Payload.Clusters["devnet"]
	badEP.OracleEndpoints = []string{"https://127.0.0.1:8790", "https://oracle1.wen.network", "https://oracle2.wen.network"}
	extPayload.Clusters = map[string]WENMiningManifestCluster{"devnet": badEP}
	badEPBytes, _ := json.Marshal(extPayload)
	if _, err := VerifyWENMiningManifest(signTestManifest(t, priv, keyID, badEPBytes), WENMiningManifestVerifyOptions{NowUnix: now, ExtraKeysHex: extra}); err == nil {
		t.Fatal("expected loopback oracle endpoint to fail manifest verification")
	}

	badPK := vmExt.Payload.Clusters["devnet"]
	badPK.OraclePubkeys = []string{
		"C745kQBNohGPvAXLzcrQM8qUAhbjAK16sNWXCZdRtBZY",
		"C745kQBNohGPvAXLzcrQM8qUAhbjAK16sNWXCZdRtBZY",
		"98q5JWQEcZguYuWwsjvRZ1uBFXARm3J9JQUHXwhcFfXR",
	}
	extPayload.Clusters = map[string]WENMiningManifestCluster{"devnet": badPK}
	badPKBytes, _ := json.Marshal(extPayload)
	if _, err := VerifyWENMiningManifest(signTestManifest(t, priv, keyID, badPKBytes), WENMiningManifestVerifyOptions{NowUnix: now, ExtraKeysHex: extra}); err == nil {
		t.Fatal("expected duplicate oracle pubkey to fail manifest verification")
	}
}

func TestWENMiningManifestDefaultURLsIncludesGitHubMirror(t *testing.T) {
	t.Parallel()

	urls := WENMiningManifestDefaultURLs()
	if len(urls) < 4 {
		t.Fatalf("expected >= 4 default manifest URLs, got %d: %v", len(urls), urls)
	}
	if urls[0] != WENMiningManifestDefaultURL {
		t.Fatalf("expected primary manifest URL %q first, got %q", WENMiningManifestDefaultURL, urls[0])
	}
	foundGitHub := false
	for _, u := range urls {
		if !isValidPublicHTTPSURLSyntax(u) {
			t.Fatalf("default manifest URL %q failed public HTTPS validation", u)
		}
		if u == WENMiningManifestGitHubMirrorURL {
			foundGitHub = true
		}
	}
	if !foundGitHub {
		t.Fatalf("expected neutral GitHub raw mirror %q in default URLs %v", WENMiningManifestGitHubMirrorURL, urls)
	}
}

func FuzzVerifyWENMiningManifest(f *testing.F) {
	f.Add([]byte(realPhase1ManifestJSON))
	f.Add([]byte(`{"version":1,"keyId":"bad"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = VerifyWENMiningManifest(data, WENMiningManifestVerifyOptions{NowUnix: 1796201000})
	})
}

func TestPublishedManifestCompatibility(t *testing.T) {
	var env WENMiningManifestEnvelope
	if err := json.Unmarshal(manifests.WENLeanV1JSON, &env); err != nil {
		t.Fatal(err)
	}
	var meta struct{ IssuedAt int64 }
	if err := json.Unmarshal(env.Payload, &meta); err != nil {
		t.Fatal(err)
	}
	vm, err := VerifyWENMiningManifest(manifests.WENLeanV1JSON, WENMiningManifestVerifyOptions{NowUnix: meta.IssuedAt + 1, MinSequence: 11})
	if err != nil || !vm.Compatible {
		t.Fatalf("published deployment rejected: %v %s", err, vm.CompatibilityError)
	}
	if vm.SequenceNum == 11 && (vm.Payload.Clusters["devnet"].LedgerID != "4HoH9ijFWL9GDmkQbRxA1P2pbJqgijsXx9PMa4tyUYvg" || vm.Payload.Clusters["mainnet-beta"].Status != "pending") {
		t.Fatal("incorrect release identity")
	}
}

func TestSignedWriterProfileValidation(t *testing.T) {
	var env WENMiningManifestEnvelope
	if err := json.Unmarshal(manifests.WENLeanV1JSON, &env); err != nil {
		t.Fatal(err)
	}
	var p WENMiningManifestPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(pub)
	id := hex.EncodeToString(digest[:])
	opts := WENMiningManifestVerifyOptions{NowUnix: p.IssuedAt + 1, ExtraKeysHex: map[string]string{id: hex.EncodeToString(pub)}}
	original := p.PaidWriter
	for key, value := range map[string]any{"schema": "wen-paid-writer/2", "executor": "bad", "shards": 0, "reimbursement": nil, "primary": "bad", "unknown": true, "entire": nil} {
		var fields map[string]any
		if err := json.Unmarshal(original, &fields); err != nil {
			t.Fatal(err)
		}
		fields[key] = value
		p.PaidWriter, err = json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if key == "entire" {
			p.PaidWriter = []byte("null")
		}
		body, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyWENMiningManifest(signTestManifest(t, priv, id, body), opts); err == nil || !strings.Contains(err.Error(), "paidWriter") {
			t.Fatalf("accepted %s or wrong rejection: %v", key, err)
		}
	}
}
