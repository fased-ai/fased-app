package hub

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"testing"
)

func TestPR5D3TrustTiersVersionHistoryDowngradeAndDiff(t *testing.T) {
	t.Parallel()
	_, authorPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	maintPub, maintPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, rogueMaintPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	maintPubHex := hex.EncodeToString(maintPub)

	svc, err := NewService(Config{
		DataDir:           t.TempDir(),
		FixtureMode:       true,
		MaintainerPubKeys: []string{maintPubHex},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Built-in trust tier is preserved through GetVerified and Install (never overwritten to self_signed).
	gotBuiltin, err := svc.GetVerified(t.Context(), "hub-momentum-rsi")
	if err != nil {
		t.Fatalf("GetVerified builtin failed: %v", err)
	}
	if gotBuiltin.TrustTier != TrustTierBuiltin {
		t.Fatalf("expected TrustTierBuiltin from GetVerified, got %q", gotBuiltin.TrustTier)
	}
	instBuiltin, err := svc.Install(t.Context(), "hub-momentum-rsi")
	if err != nil {
		t.Fatalf("Install builtin failed: %v", err)
	}
	if instBuiltin.TrustTier != TrustTierBuiltin || !instBuiltin.Installed {
		t.Fatalf("expected installed builtin TrustTierBuiltin, got tier=%q installed=%t", instBuiltin.TrustTier, instBuiltin.Installed)
	}

	// 2. Maintainer-countersigned package gets TrustTierMaintainerVerified and preserves it.
	v1 := Package{
		ID:            "fased-alpha-ema",
		Name:          "Alpha EMA",
		Kind:          KindFasedScript,
		Version:       "1.0.0",
		AuthorName:    "Community Quant",
		Description:   "Initial release v1",
		Category:      "trading",
		Verified4Gate: true,
		Payload:       "const m = ema(close, 12);\nsignal(\"long\", close > m);\n",
	}
	if err := SignPackage(authorPriv, &v1); err != nil {
		t.Fatal(err)
	}
	if err := SignMaintainerApproval(maintPriv, &v1); err != nil {
		t.Fatal(err)
	}

	// Forged maintainer countersignature MUST fail closed.
	forged := v1
	forged.MaintainerSignatureHex = changedApproval(t, v1.MaintainerSignatureHex)
	if _, err := svc.Publish(t.Context(), PublishRequest{
		ID:                     forged.ID,
		Name:                   forged.Name,
		Kind:                   forged.Kind,
		Version:                forged.Version,
		AuthorPubKeyHex:        forged.AuthorPubKeyHex,
		AuthorName:             forged.AuthorName,
		MaintainerPubKeyHex:    forged.MaintainerPubKeyHex,
		MaintainerSignatureHex: forged.MaintainerSignatureHex,
		Description:            forged.Description,
		Category:               forged.Category,
		Verified4Gate:          forged.Verified4Gate,
		Payload:                forged.Payload,
		SignatureHex:           forged.SignatureHex,
	}); !errors.Is(err, ErrMaintainerSignatureInvalid) {
		t.Fatalf("expected ErrMaintainerSignatureInvalid on forged countersignature, got %v", err)
	}

	// Valid unpinned maintainer key stays TrustTierSelfSigned (never maintainer_verified).
	unpinnedPkg := v1
	unpinnedPkg.ID = "unpinned-alpha"
	unpinnedPkg.MaintainerPubKeyHex = ""
	unpinnedPkg.MaintainerSignatureHex = ""
	if err := SignPackage(authorPriv, &unpinnedPkg); err != nil {
		t.Fatal(err)
	}
	if err := SignMaintainerApproval(rogueMaintPriv, &unpinnedPkg); err != nil {
		t.Fatal(err)
	}
	pubUnpinned, err := svc.Publish(t.Context(), PublishRequest{
		ID:                     unpinnedPkg.ID,
		Name:                   unpinnedPkg.Name,
		Kind:                   unpinnedPkg.Kind,
		Version:                unpinnedPkg.Version,
		AuthorPubKeyHex:        unpinnedPkg.AuthorPubKeyHex,
		AuthorName:             unpinnedPkg.AuthorName,
		MaintainerPubKeyHex:    unpinnedPkg.MaintainerPubKeyHex,
		MaintainerSignatureHex: unpinnedPkg.MaintainerSignatureHex,
		Description:            unpinnedPkg.Description,
		Category:               unpinnedPkg.Category,
		Verified4Gate:          unpinnedPkg.Verified4Gate,
		Payload:                unpinnedPkg.Payload,
		SignatureHex:           unpinnedPkg.SignatureHex,
	})
	if err != nil {
		t.Fatalf("Publish unpinned valid sig failed: %v", err)
	}
	if pubUnpinned.TrustTier != TrustTierSelfSigned {
		t.Fatalf("expected unpinned maintainer key to resolve to TrustTierSelfSigned, got %q", pubUnpinned.TrustTier)
	}

	// Official pinned maintainer approval grants TrustTierMaintainerVerified across Publish, GetVerified, Install.
	pubV1, err := svc.Publish(t.Context(), PublishRequest{
		ID:                     v1.ID,
		Name:                   v1.Name,
		Kind:                   v1.Kind,
		Version:                v1.Version,
		AuthorPubKeyHex:        v1.AuthorPubKeyHex,
		AuthorName:             v1.AuthorName,
		MaintainerPubKeyHex:    v1.MaintainerPubKeyHex,
		MaintainerSignatureHex: v1.MaintainerSignatureHex,
		Description:            v1.Description,
		Category:               v1.Category,
		Verified4Gate:          v1.Verified4Gate,
		Payload:                v1.Payload,
		SignatureHex:           v1.SignatureHex,
	})
	if err != nil {
		t.Fatalf("Publish v1 failed: %v", err)
	}
	if pubV1.TrustTier != TrustTierMaintainerVerified {
		t.Fatalf("expected TrustTierMaintainerVerified, got %q", pubV1.TrustTier)
	}
	instV1, err := svc.Install(t.Context(), v1.ID)
	if err != nil || instV1.TrustTier != TrustTierMaintainerVerified {
		t.Fatalf("Install failed or lost tier: %+v err=%v", instV1, err)
	}

	// 3. Upgrade to v1.1.0, then test version history, same-version conflict, and downgrade rejection.
	v2 := Package{
		ID:            v1.ID,
		Name:          v1.Name,
		Kind:          KindFasedScript,
		Version:       "1.1.0",
		AuthorName:    v1.AuthorName,
		Description:   "Tighter EMA 21 filter",
		Category:      "trading",
		Verified4Gate: true,
		Payload:       "const m = ema(close, 21);\nsignal(\"long\", close > m);\n",
	}
	if err := SignPackage(authorPriv, &v2); err != nil {
		t.Fatal(err)
	}
	if err := SignMaintainerApproval(maintPriv, &v2); err != nil {
		t.Fatal(err)
	}
	pubV2, err := svc.Publish(t.Context(), PublishRequest{
		ID:                     v2.ID,
		Name:                   v2.Name,
		Kind:                   v2.Kind,
		Version:                v2.Version,
		AuthorPubKeyHex:        v2.AuthorPubKeyHex,
		AuthorName:             v2.AuthorName,
		MaintainerPubKeyHex:    v2.MaintainerPubKeyHex,
		MaintainerSignatureHex: v2.MaintainerSignatureHex,
		Description:            v2.Description,
		Category:               v2.Category,
		Verified4Gate:          v2.Verified4Gate,
		Payload:                v2.Payload,
		SignatureHex:           v2.SignatureHex,
	})
	if err != nil || !pubV2.Installed {
		t.Fatalf("Publish v2 failed or dropped installed flag: %+v err=%v", pubV2, err)
	}

	// Reject version downgrade back to v1.0.0.
	if _, err := svc.Publish(t.Context(), PublishRequest{
		ID:                     v1.ID,
		Name:                   v1.Name,
		Kind:                   v1.Kind,
		Version:                v1.Version,
		AuthorPubKeyHex:        v1.AuthorPubKeyHex,
		AuthorName:             v1.AuthorName,
		MaintainerPubKeyHex:    v1.MaintainerPubKeyHex,
		MaintainerSignatureHex: v1.MaintainerSignatureHex,
		Description:            v1.Description,
		Category:               v1.Category,
		Verified4Gate:          v1.Verified4Gate,
		Payload:                v1.Payload,
		SignatureHex:           v1.SignatureHex,
	}); !errors.Is(err, ErrVersionDowngrade) {
		t.Fatalf("expected ErrVersionDowngrade, got %v", err)
	}

	// Reject mutating payload at same version 1.1.0.
	v2Conflict := v2
	v2Conflict.Payload = "const m = ema(close, 34);\nsignal(\"long\", close > m);\n"
	v2Conflict.MaintainerPubKeyHex = ""
	v2Conflict.MaintainerSignatureHex = ""
	if err := SignPackage(authorPriv, &v2Conflict); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(t.Context(), PublishRequest{
		ID:              v2Conflict.ID,
		Name:            v2Conflict.Name,
		Kind:            v2Conflict.Kind,
		Version:         v2Conflict.Version,
		AuthorPubKeyHex: v2Conflict.AuthorPubKeyHex,
		AuthorName:      v2Conflict.AuthorName,
		Description:     v2Conflict.Description,
		Category:        v2Conflict.Category,
		Verified4Gate:   v2Conflict.Verified4Gate,
		Payload:         v2Conflict.Payload,
		SignatureHex:    v2Conflict.SignatureHex,
	}); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict on mutated payload at same version, got %v", err)
	}

	// Version history returns 1.1.0 then 1.0.0.
	versions, err := svc.ListVersions(t.Context(), v1.ID)
	if err != nil || len(versions) != 2 {
		t.Fatalf("ListVersions failed: len=%d err=%v", len(versions), err)
	}
	if versions[0].Version != "1.1.0" || versions[1].Version != "1.0.0" {
		t.Fatalf("unexpected version sort order: %+v", versions)
	}

	// Line diff clearly captures EMA 12 -> EMA 21 change.
	oldPkg, err := svc.GetVersion(t.Context(), v1.ID, "1.0.0")
	if err != nil {
		t.Fatalf("GetVersion 1.0.0 failed: %v", err)
	}
	lines, adds, dels := ComputeLineDiff(oldPkg.Payload, pubV2.Payload)
	if adds != 1 || dels != 1 || len(lines) < 3 {
		t.Fatalf("unexpected diff stats adds=%d dels=%d lines=%+v", adds, dels, lines)
	}

	// Legacy v2-signed author-only packages remain verifiable on upgrade while tampered v2 fails.
	v2Legacy := Package{
		ID:            "legacy-v2-script",
		Name:          "Legacy V2 Script",
		Kind:          KindFasedScript,
		Version:       "1.0.0",
		AuthorName:    "Legacy Author",
		Category:      "trading",
		Verified4Gate: false,
		Payload:       "plot(\"A\", ema(close, 8), \"accent\", \"overlay\");\n",
	}
	v2Legacy.AuthorPubKeyHex = v1.AuthorPubKeyHex
	if err := ValidatePackageFields(&v2Legacy); err != nil {
		t.Fatal(err)
	}
	v2Legacy.SignatureHex = hex.EncodeToString(ed25519.Sign(authorPriv, canonicalManifestV2Bytes(v2Legacy)))
	if err := VerifyPackage(&v2Legacy); err != nil {
		t.Fatalf("expected legacy v2 package to remain verifiable: %v", err)
	}
	v2LegacyTampered := v2Legacy
	v2LegacyTampered.Verified4Gate = true
	if err := VerifyPackage(&v2LegacyTampered); err == nil {
		t.Fatal("expected tampered legacy v2 package to fail")
	}
}

func changedApproval(t *testing.T, original string) string {
	t.Helper()
	raw, err := hex.DecodeString(original)
	if err != nil || len(raw) != ed25519.SignatureSize {
		t.Fatal("invalid fixture signature")
	}
	raw[0] ^= 1
	changed := hex.EncodeToString(raw)
	if changed == original {
		t.Fatal("negative fixture preserved the original approval")
	}
	return changed
}

func TestApprovalFixtureChangesZeroPrefix(t *testing.T) {
	changedApproval(t, hex.EncodeToString(make([]byte, ed25519.SignatureSize)))
}
