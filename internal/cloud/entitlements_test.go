package cloud

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func testSigningKey(label string) (ed25519.PublicKey, ed25519.PrivateKey) {
	seed := sha256.Sum256([]byte("fased-cloud-test-key:" + label))
	priv := ed25519.NewKeyFromSeed(seed[:])
	return priv.Public().(ed25519.PublicKey), priv
}

func TestEntitlementSignVerifyTamperExpiryAndFeeTier(t *testing.T) {
	pub, priv := testSigningKey("issuer-1")
	pubHex := hex.EncodeToString(pub)
	now := time.Unix(1_790_000_000, 0).UTC()

	claims := EntitlementClaims{
		TokenID:          "ent-pro-001",
		Subject:          "owner-1",
		Tier:             TierPro,
		PaymentRail:      RailFCOD,
		Features:         DefaultFeaturesForTier(TierPro),
		MaxActiveTasks:   0,
		APICallsPerMonth: DefaultMonthlyAPILimitForTier(TierPro),
		CloudRunnerSlots: 10,
		IssuedAt:         now.Unix() - 60,
		ExpiresAt:        now.Unix() + 86400*30,
	}
	if err := SignEntitlement(priv, &claims); err != nil {
		t.Fatalf("SignEntitlement: %v", err)
	}
	if err := VerifyEntitlement(&claims, pubHex, now); err != nil {
		t.Fatalf("VerifyEntitlement valid Pro failed: %v", err)
	}
	if got := ResolveFeeTier(claims); got != onchain.FeeTierFcodePro {
		t.Fatalf("expected FeeTierFcodePro, got %q", got)
	}

	// Tampered tier must fail verification and revert to standard fee tier.
	tampered := claims
	tampered.Tier = TierEnterprise
	if err := VerifyEntitlement(&tampered, pubHex, now); err == nil {
		t.Fatal("expected tampered entitlement to fail verification")
	}
	if got := ResolveFeeTier(tampered); got != onchain.FeeTierStandard {
		t.Fatalf("expected unverified entitlement to resolve standard fee tier, got %q", got)
	}

	// Expired token must fail.
	if err := VerifyEntitlement(&claims, pubHex, now.Add(31*24*time.Hour)); err != ErrEntitlementExpired {
		t.Fatalf("expected ErrEntitlementExpired, got %v", err)
	}

	// WENSAT Staker tier resolves 50% discount.
	staker := EntitlementClaims{
		TokenID:          "ent-sat-001",
		Subject:          "miner-1",
		Tier:             TierWensatStaker,
		PaymentRail:      RailXFCODStake,
		Features:         DefaultFeaturesForTier(TierWensatStaker),
		APICallsPerMonth: DefaultMonthlyAPILimitForTier(TierWensatStaker),
		IssuedAt:         now.Unix() - 10,
		ExpiresAt:        now.Unix() + 86400,
	}
	if err := SignEntitlement(priv, &staker); err != nil {
		t.Fatalf("SignEntitlement staker: %v", err)
	}
	if err := VerifyEntitlement(&staker, pubHex, now); err != nil {
		t.Fatalf("VerifyEntitlement staker: %v", err)
	}
	if got := ResolveFeeTier(staker); got != onchain.FeeTierWensatStaker {
		t.Fatalf("expected FeeTierWensatStaker, got %q", got)
	}
}

func TestReleaseBuildIgnoresEntitlementEnvOverride(t *testing.T) {
	origRelease := onchain.FasedReleaseBuild
	origPinned := FasedEntitlementVerifyPubKeyHex
	defer func() {
		onchain.FasedReleaseBuild = origRelease
		FasedEntitlementVerifyPubKeyHex = origPinned
	}()

	t.Setenv("FASED_ENTITLEMENT_PUBKEY_HEX", "deadbeef")
	onchain.FasedReleaseBuild = "true"
	FasedEntitlementVerifyPubKeyHex = ""
	if got := ResolveVerifierPubKeyHex("cafebabe"); got != "" {
		t.Fatalf("release build without pinned verifier must ignore overrides, got %q", got)
	}
	FasedEntitlementVerifyPubKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if got := ResolveVerifierPubKeyHex("cafebabe"); got != FasedEntitlementVerifyPubKeyHex {
		t.Fatalf("pinned verifier key must take precedence, got %q", got)
	}
}

func TestValidateCloudURLAndRunnerSync(t *testing.T) {
	for _, bad := range []string{
		"http://api.fased.ai",
		"https://127.0.0.1:7332",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.5/api",
		"https://user:pass@api.fased.ai",
		"https://internal.local/api",
	} {
		if _, err := ValidateCloudURL(bad, false); err == nil {
			t.Fatalf("expected SSRF/invalid URL %q to be rejected", bad)
		}
	}
	if got, err := ValidateCloudURL("https://api.fased.ai/", false); err != nil || got != "https://api.fased.ai" {
		t.Fatalf("expected valid https URL, got %q err=%v", got, err)
	}

	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()

	cfg, err := NormalizeServiceConfig(ServiceConfig{
		APIBaseURL:         ts.URL,
		RPCBaseURL:         ts.URL,
		CloudRunnerEnabled: true,
		MEVRelayMode:       MEVModeJitoTurbo,
		CloudRunnerRegion:  RegionEUCentral,
	}, true)
	if err != nil {
		t.Fatalf("NormalizeServiceConfig loopback test: %v", err)
	}
	status, err := PushRunnerSync(context.Background(), ts.Client(), cfg.APIBaseURL, "ent-pro-001", cfg.CloudRunnerRegion, []RunnerTaskSnapshot{
		{TaskID: "tsk-1", Name: "BTC Trend", GoalDomain: "trading", PolicyHash: "abc123", ActiveRevision: 2},
	})
	if err != nil || gotPath != "/v1/runner/sync" || status != "HTTP 200" {
		t.Fatalf("PushRunnerSync unexpected result: path=%q status=%q err=%v", gotPath, status, err)
	}
}
