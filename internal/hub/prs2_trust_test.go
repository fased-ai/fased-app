package hub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPRS2BuiltinImmutabilityAndDynamicTrustVerification(t *testing.T) {
	t.Parallel()
	now := time.Unix(1796000000, 0)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Close()

	// 1. Two independent services must NOT share a deterministic builtin signing key.
	svc2, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService #2 failed: %v", err)
	}
	defer svc2.Close()

	list1, err := svc.List(context.Background())
	if err != nil || len(list1.Packages) == 0 {
		t.Fatalf("svc1 List failed: %v", err)
	}
	list2, err := svc2.List(context.Background())
	if err != nil || len(list2.Packages) == 0 {
		t.Fatalf("svc2 List failed: %v", err)
	}
	if list1.Packages[0].AuthorPubKeyHex == list2.Packages[0].AuthorPubKeyHex {
		t.Fatalf("builtin seeded packages must use ephemeral keys, not deterministic key %s", list1.Packages[0].AuthorPubKeyHex)
	}

	// 2. Attempting to overwrite a seeded builtin package via Publish MUST fail with ErrBuiltinImmutable.
	_, attackerPriv, _ := ed25519.GenerateKey(rand.Reader)
	forged := Package{
		ID:            list1.Packages[0].ID,
		Name:          "Hijacked Builtin",
		Kind:          KindFasedScript,
		Version:       "9.9.9",
		Payload:       `const x = ema(close, 5); plot("X", x, "accent", "overlay");`,
		Verified4Gate: true,
	}
	if err := SignPackage(attackerPriv, &forged); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(context.Background(), PublishRequest{
		ID:              forged.ID,
		Name:            forged.Name,
		Kind:            forged.Kind,
		Version:         forged.Version,
		AuthorPubKeyHex: forged.AuthorPubKeyHex,
		Payload:         forged.Payload,
		SignatureHex:    forged.SignatureHex,
		Verified4Gate:   true,
	}); !errors.Is(err, ErrBuiltinImmutable) {
		t.Fatalf("expected ErrBuiltinImmutable overwriting builtin %q, got %v", forged.ID, err)
	}

	// 3. Self-signed third-party package cannot claim Verified4Gate=true.
	selfPkg := Package{
		ID:            "third-party-alpha",
		Name:          "Third Party Alpha",
		Kind:          KindFasedScript,
		Version:       "1.0.0",
		Payload:       `const x = ema(close, 8); plot("X", x, "accent", "overlay");`,
		Verified4Gate: true,
	}
	if err := SignPackage(attackerPriv, &selfPkg); err != nil {
		t.Fatal(err)
	}
	pub, err := svc.Publish(context.Background(), PublishRequest{
		ID:              selfPkg.ID,
		Name:            selfPkg.Name,
		Kind:            selfPkg.Kind,
		Version:         selfPkg.Version,
		AuthorPubKeyHex: selfPkg.AuthorPubKeyHex,
		Payload:         selfPkg.Payload,
		SignatureHex:    selfPkg.SignatureHex,
		Verified4Gate:   true,
	})
	if err != nil {
		t.Fatalf("self-signed Publish failed: %v", err)
	}
	if pub.TrustTier != TrustTierSelfSigned {
		t.Fatalf("expected self_signed trust tier, got %q", pub.TrustTier)
	}
	if pub.Verified4Gate {
		t.Fatal("self-signed third-party package must have Verified4Gate stripped")
	}

	// 4. Legacy Manifest v2 signature MUST be rejected on Publish (strict v3 required).
	v2Pkg := Package{
		ID:      "legacy-v2-pkg",
		Name:    "Legacy V2",
		Kind:    KindWatchlistPack,
		Version: "1.0.0",
		Payload: `{"symbols":["BTC"]}`,
		SATBond: SATBondMetadata{Status: StatusDeferredWEN},
	}
	v2Pkg.AuthorPubKeyHex = hex.EncodeToString(attackerPriv.Public().(ed25519.PublicKey))
	v2Pkg.PayloadSHA256 = HashPayload(v2Pkg.Payload)
	v2Pkg.SignatureHex = hex.EncodeToString(ed25519.Sign(attackerPriv, canonicalManifestV2Bytes(v2Pkg)))
	if _, err := svc.Publish(context.Background(), PublishRequest{
		ID:              v2Pkg.ID,
		Name:            v2Pkg.Name,
		Kind:            v2Pkg.Kind,
		Version:         v2Pkg.Version,
		AuthorPubKeyHex: v2Pkg.AuthorPubKeyHex,
		Payload:         v2Pkg.Payload,
		SignatureHex:    v2Pkg.SignatureHex,
	}); !errors.Is(err, ErrLegacyManifestRejected) {
		t.Fatalf("expected ErrLegacyManifestRejected for v2 publish, got %v", err)
	}

	// 5. Same-version conflict with mutated metadata/description MUST fail (full manifest hash enforced).
	mutated := selfPkg
	mutated.Description = "Mutated metadata without version bump"
	if err := SignPackage(attackerPriv, &mutated); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Publish(context.Background(), PublishRequest{
		ID:              mutated.ID,
		Name:            mutated.Name,
		Kind:            mutated.Kind,
		Version:         mutated.Version,
		Description:     mutated.Description,
		AuthorPubKeyHex: mutated.AuthorPubKeyHex,
		Payload:         mutated.Payload,
		SignatureHex:    mutated.SignatureHex,
		Verified4Gate:   mutated.Verified4Gate,
	}); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected ErrVersionConflict on same-version metadata mutation, got %v", err)
	}
}

func TestPRS2SignedMaintainersQuorumRotationAndRevocation(t *testing.T) {
	t.Parallel()
	now := time.Unix(1796000000, 0)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Close()

	root1Pub, root1Priv, _ := ed25519.GenerateKey(rand.Reader)
	root2Pub, root2Priv, _ := ed25519.GenerateKey(rand.Reader)
	root3Pub, _, _ := ed25519.GenerateKey(rand.Reader)
	trustedRoots := []string{
		hex.EncodeToString(root1Pub),
		hex.EncodeToString(root2Pub),
		hex.EncodeToString(root3Pub),
	}

	maintPub, maintPriv, _ := ed25519.GenerateKey(rand.Reader)
	maintHex := hex.EncodeToString(maintPub)
	_, authorPriv, _ := ed25519.GenerateKey(rand.Reader)

	// 1-of-3 signature MUST be rejected.
	doc1 := SignedMaintainersManifest{
		Epoch:         1,
		ExpiresAt:     now.Add(24 * time.Hour).Unix(),
		ActivePubKeys: []string{maintHex},
	}
	if err := SignMaintainersManifest(root1Priv, &doc1); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplySignedMaintainers(context.Background(), doc1, trustedRoots); err == nil {
		t.Fatal("expected 1-of-3 maintainers manifest to be rejected")
	}

	// 2-of-3 quorum activates maintHex.
	if err := SignMaintainersManifest(root2Priv, &doc1); err != nil {
		t.Fatal(err)
	}
	if err := svc.ApplySignedMaintainers(context.Background(), doc1, trustedRoots); err != nil {
		t.Fatalf("2-of-3 ApplySignedMaintainers failed: %v", err)
	}

	// Publish a package countersigned by maintPriv -> maintainer_verified + Verified4Gate allowed.
	pkg := Package{
		ID:            "quorum-verified-pkg",
		Name:          "Quorum Verified",
		Kind:          KindFasedScript,
		Version:       "1.0.0",
		Payload:       `const m = ema(close, 12); plot("M", m, "accent", "overlay");`,
		Verified4Gate: true,
	}
	if err := SignPackage(authorPriv, &pkg); err != nil {
		t.Fatal(err)
	}
	if err := SignMaintainerApproval(maintPriv, &pkg); err != nil {
		t.Fatal(err)
	}
	pub, err := svc.Publish(context.Background(), PublishRequest{
		ID:                     pkg.ID,
		Name:                   pkg.Name,
		Kind:                   pkg.Kind,
		Version:                pkg.Version,
		AuthorPubKeyHex:        pkg.AuthorPubKeyHex,
		MaintainerPubKeyHex:    pkg.MaintainerPubKeyHex,
		MaintainerSignatureHex: pkg.MaintainerSignatureHex,
		Payload:                pkg.Payload,
		SignatureHex:           pkg.SignatureHex,
		Verified4Gate:          true,
	})
	if err != nil {
		t.Fatalf("Publish maintainer-verified pkg failed: %v", err)
	}
	if pub.TrustTier != TrustTierMaintainerVerified || !pub.Verified4Gate {
		t.Fatalf("expected maintainer_verified + Verified4Gate=true, got tier=%q v4=%v", pub.TrustTier, pub.Verified4Gate)
	}

	// Epoch rollback MUST be rejected.
	if err := svc.ApplySignedMaintainers(context.Background(), doc1, trustedRoots); err == nil {
		t.Fatal("expected duplicate/rollback epoch to be rejected")
	}

	// Epoch 2 revokes maintHex -> List() dynamically downgrades the package to self_signed and strips Verified4Gate.
	doc2 := SignedMaintainersManifest{
		Epoch:          2,
		ExpiresAt:      now.Add(48 * time.Hour).Unix(),
		ActivePubKeys:  []string{},
		RevokedPubKeys: []string{maintHex},
	}
	_ = SignMaintainersManifest(root1Priv, &doc2)
	_ = SignMaintainersManifest(root2Priv, &doc2)
	if err := svc.ApplySignedMaintainers(context.Background(), doc2, trustedRoots); err != nil {
		t.Fatalf("epoch 2 revocation failed: %v", err)
	}

	list, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var found *Package
	for i := range list.Packages {
		if list.Packages[i].ID == pkg.ID {
			found = &list.Packages[i]
			break
		}
	}
	if found == nil {
		t.Fatal("published package missing from List()")
	}
	if found.TrustTier != TrustTierSelfSigned || found.Verified4Gate {
		t.Fatalf("expected revoked maintainer key to dynamically downgrade package to self_signed + v4=false, got tier=%q v4=%v", found.TrustTier, found.Verified4Gate)
	}
}

func TestPRS2HubSourceGuardsURLCredentialsAndIndexLimit(t *testing.T) {
	t.Parallel()
	now := time.Unix(1796000000, 0)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Close()

	// Reject embedded credentials in source URL.
	if _, _, err := NormalizeHubSourceURL("https://user:secret@raw.githubusercontent.com/org/repo/main/index.json", false); err == nil {
		t.Fatal("expected URL with userinfo credentials rejected")
	}

	// Cannot hijack built-in fased-official source URL.
	if _, err := svc.UpsertSource(
		context.Background(),
		DefaultGitHubHubSourceID,
		"Hijack Official",
		"https://raw.githubusercontent.com/attacker/evil/main/index.json",
		true,
		false,
	); !errors.Is(err, ErrBuiltInSourceLocked) {
		t.Fatalf("expected ErrBuiltInSourceLocked editing fased-official URL, got %v", err)
	}

	// Cap custom sources at MaxCustomHubSources.
	for i := 0; i < MaxCustomHubSources; i++ {
		if _, err := svc.UpsertSource(
			context.Background(),
			"",
			fmt.Sprintf("Custom %d", i),
			fmt.Sprintf("https://raw.githubusercontent.com/org-%d/repo/main/index.json", i),
			true,
			false,
		); err != nil {
			t.Fatalf("UpsertSource #%d failed: %v", i, err)
		}
	}
	if _, err := svc.UpsertSource(
		context.Background(),
		"",
		"Overflow",
		"https://raw.githubusercontent.com/org-overflow/repo/main/index.json",
		true,
		false,
	); !errors.Is(err, ErrSourceLimitReached) {
		t.Fatalf("expected ErrSourceLimitReached above %d custom sources, got %v", MaxCustomHubSources, err)
	}

	// 500-package full catalog feed must be accepted cleanly within MaxPackagesPerIndex / MaxGitHubIndexBytes.
	var catalogEntries []string
	for i := 0; i < 500; i++ {
		catalogEntries = append(catalogEntries, fmt.Sprintf(`{"id":"cat-%d","name":"Cat %d","kind":"watchlist_pack","version":"1.0.0","payload":"{}"}`, i, i))
	}
	catSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"packages":[` + strings.Join(catalogEntries, ",") + `]}`))
	}))
	defer catSrv.Close()
	if got, err := FetchGitHubHubIndex(context.Background(), catSrv.Client(), catSrv.URL); err != nil || len(got) != 500 {
		t.Fatalf("expected 500-package hub index accepted, got len=%d err=%v", len(got), err)
	}

	// Oversized index > MaxPackagesPerIndex must be rejected.
	var entries []string
	for i := 0; i < MaxPackagesPerIndex+1; i++ {
		entries = append(entries, fmt.Sprintf(`{"id":"p-%d","name":"P","kind":"watchlist_pack","version":"1.0.0","payload":"{}"}`, i))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"packages":[` + strings.Join(entries, ",") + `]}`))
	}))
	defer srv.Close()
	wantErr := fmt.Sprintf("%d package limit", MaxPackagesPerIndex)
	if _, err := FetchGitHubHubIndex(context.Background(), srv.Client(), srv.URL); err == nil || !strings.Contains(err.Error(), wantErr) {
		t.Fatalf("expected oversized hub index rejected with %q, got %v", wantErr, err)
	}
}
