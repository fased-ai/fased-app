package hub

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func TestPR5A3ManifestV2TamperProtectionAndTrustTier(t *testing.T) {
	t.Parallel()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataDir: t.TempDir(), FixtureMode: true})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Seeded built-in packages carry TrustTierBuiltin.
	list, err := svc.List(t.Context())
	if err != nil || len(list.Packages) == 0 {
		t.Fatalf("List failed: %+v err=%v", list, err)
	}
	if list.Packages[0].TrustTier != TrustTierBuiltin {
		t.Fatalf("expected built-in seeded package to carry TrustTierBuiltin, got %q", list.Packages[0].TrustTier)
	}

	// Sign a community package with full v2 manifest fields.
	pkg := Package{
		ID:              "pkg-v2-signed",
		Name:            "VWAP Alpha",
		Kind:            KindFasedScript,
		Version:         "1.0.0",
		AuthorName:      "Alice",
		Description:     "Anchored VWAP trend breakout",
		Category:        "trading",
		PriceMonthlyUSD: 19.0,
		PlatformFeePct:  15,
		Verified4Gate:   false,
		Payload:         `const m = ema(close, 20); plot("M", m, "accent", "overlay");`,
		SATBond:         SATBondMetadata{AmountSAT: 0, Status: StatusDeferredWEN},
	}
	if err := SignPackage(priv, &pkg); err != nil {
		t.Fatal(err)
	}

	// Tampering Verified4Gate, AuthorName, PriceMonthlyUSD, Category, or Description MUST invalidate VerifyPackage!
	tamperedGate := pkg
	tamperedGate.Verified4Gate = true
	if err := VerifyPackage(&tamperedGate); err == nil {
		t.Fatal("expected tampering verified4Gate to fail signature verification")
	}

	tamperedDesc := pkg
	tamperedDesc.Description = "Backdoored description"
	if err := VerifyPackage(&tamperedDesc); err == nil {
		t.Fatal("expected tampering description to fail signature verification")
	}

	tamperedAuthor := pkg
	tamperedAuthor.AuthorName = "Imposter"
	if err := VerifyPackage(&tamperedAuthor); err == nil {
		t.Fatal("expected tampering authorName to fail signature verification")
	}

	tamperedPrice := pkg
	tamperedPrice.PriceMonthlyUSD = 999.0
	if err := VerifyPackage(&tamperedPrice); err == nil {
		t.Fatal("expected tampering priceMonthlyUsd to fail signature verification")
	}

	tamperedCat := pkg
	tamperedCat.Category = "indicator"
	if err := VerifyPackage(&tamperedCat); err == nil {
		t.Fatal("expected tampering category to fail signature verification")
	}

	// Publishing valid package sets Verified=true and TrustTier=TrustTierSelfSigned (never "builtin").
	pub, err := svc.Publish(t.Context(), PublishRequest{
		ID:              pkg.ID,
		Name:            pkg.Name,
		Kind:            pkg.Kind,
		Version:         pkg.Version,
		AuthorPubKeyHex: pkg.AuthorPubKeyHex,
		AuthorName:      pkg.AuthorName,
		Description:     pkg.Description,
		Category:        pkg.Category,
		PriceMonthlyUSD: pkg.PriceMonthlyUSD,
		PlatformFeePct:  pkg.PlatformFeePct,
		Verified4Gate:   pkg.Verified4Gate,
		Payload:         pkg.Payload,
		SignatureHex:    pkg.SignatureHex,
	})
	if err != nil {
		t.Fatalf("Publish valid v2 package failed: %v", err)
	}
	if !pub.Verified || pub.TrustTier != TrustTierSelfSigned {
		t.Fatalf("expected Verified=true TrustTierSelfSigned, got verified=%t trustTier=%q", pub.Verified, pub.TrustTier)
	}
}
