package cloud

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/onchain"
)

const (
	TierFree         = "free"
	TierWensatStaker = "wensat_staker"
	TierPro          = "pro"
	TierBusiness     = "business"
	TierEnterprise   = "enterprise"

	RailNone       = "none"
	RailStripeCard = "stripe_card"
	RailUSDCSolana = "usdc_solana"
	RailUSDCBase   = "usdc_base"
	RailFCOD       = "fcod"
	RailXFCODStake = "xfcod_stake"

	maxClockSkewSeconds = 300
)

// Compile-time pinned Ed25519 public key (hex, 64 chars) used to verify signed Fased Cloud / Pro
// entitlement tokens issued by https://api.fased.ai/.well-known/fased-entitlement-key.json.
// On official release builds (onchain.IsReleaseBuild() == true), env and runtime overrides are strictly ignored.
var FasedEntitlementVerifyPubKeyHex = "8bfe17c545b2e0a800767f4c55ff9294abe9d5c7cbbd3005035dd827321944e0"

var (
	ErrEntitlementInvalid   = errors.New("signed entitlement verification failed")
	ErrEntitlementExpired   = errors.New("signed entitlement has expired")
	ErrEntitlementNotYet    = errors.New("signed entitlement issuedAt is too far in the future")
	ErrVerifierUnconfigured = errors.New("entitlement verifier public key is not configured")
)

// FeatureFlags summarizes capabilities unlocked by an entitlement tier.
type FeatureFlags struct {
	ZeroPlatformFees  bool `json:"zeroPlatformFees"`
	HalfPlatformFees  bool `json:"halfPlatformFees"`
	UnlimitedTasks    bool `json:"unlimitedTasks"`
	CloudRunner       bool `json:"cloudRunner"`
	ManagedFastRPC    bool `json:"managedFastRpc"`
	ManagedNewsStream bool `json:"managedNewsStream"`
	HostedMCPAPI      bool `json:"hostedMcpApi"`
	HubPublishing     bool `json:"hubPublishing"`
}

// EntitlementClaims is the canonical Ed25519-signed commercial/token tier credential.
type EntitlementClaims struct {
	TokenID          string       `json:"tokenId"`
	Subject          string       `json:"subject"`
	Tier             string       `json:"tier"`
	PaymentRail      string       `json:"paymentRail"`
	Features         FeatureFlags `json:"features"`
	MaxActiveTasks   int          `json:"maxActiveTasks"`
	APICallsPerMonth int64        `json:"apiCallsPerMonth"`
	CloudRunnerSlots int          `json:"cloudRunnerSlots"`
	IssuedAt         int64        `json:"issuedAt"`
	ExpiresAt        int64        `json:"expiresAt"`
	IssuerPubKeyHex  string       `json:"issuerPubKeyHex,omitempty"`
	SignatureHex     string       `json:"signatureHex,omitempty"`
	Verified         bool         `json:"verified"`
}

// NormalizeTier canonicalizes a tier identifier.
func NormalizeTier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case TierWensatStaker:
		return TierWensatStaker
	case TierPro:
		return TierPro
	case TierBusiness:
		return TierBusiness
	case TierEnterprise:
		return TierEnterprise
	default:
		return TierFree
	}
}

// NormalizePaymentRail canonicalizes a supported billing rail identifier.
func NormalizePaymentRail(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RailStripeCard:
		return RailStripeCard
	case RailUSDCSolana:
		return RailUSDCSolana
	case RailUSDCBase:
		return RailUSDCBase
	case RailFCOD:
		return RailFCOD
	case RailXFCODStake:
		return RailXFCODStake
	default:
		return RailNone
	}
}

// DefaultFeaturesForTier returns canonical feature entitlements for a tier.
func DefaultFeaturesForTier(tier string) FeatureFlags {
	switch NormalizeTier(tier) {
	case TierWensatStaker:
		return FeatureFlags{
			HalfPlatformFees: true,
			HubPublishing:    true,
		}
	case TierPro:
		return FeatureFlags{
			ZeroPlatformFees:  true,
			UnlimitedTasks:    true,
			CloudRunner:       true,
			ManagedFastRPC:    true,
			ManagedNewsStream: true,
			HostedMCPAPI:      true,
			HubPublishing:     true,
		}
	case TierBusiness, TierEnterprise:
		return FeatureFlags{
			ZeroPlatformFees:  true,
			UnlimitedTasks:    true,
			CloudRunner:       true,
			ManagedFastRPC:    true,
			ManagedNewsStream: true,
			HostedMCPAPI:      true,
			HubPublishing:     true,
		}
	default:
		return FeatureFlags{
			HubPublishing: true,
		}
	}
}

// DefaultMonthlyAPILimitForTier returns monthly external REST/MCP API call quota for a tier.
func DefaultMonthlyAPILimitForTier(tier string) int64 {
	switch NormalizeTier(tier) {
	case TierWensatStaker:
		return 10_000
	case TierPro:
		return 100_000
	case TierBusiness:
		return 500_000
	case TierEnterprise:
		return 5_000_000
	default:
		return 5_000
	}
}

// FreeEntitlement returns the default Phase 1 open self-hosted entitlement.
func FreeEntitlement() EntitlementClaims {
	return EntitlementClaims{
		TokenID:          "self-hosted-free",
		Subject:          "local-owner",
		Tier:             TierFree,
		PaymentRail:      RailNone,
		Features:         DefaultFeaturesForTier(TierFree),
		MaxActiveTasks:   0, // Phase 1 organic launch: zero local task cap on self-hosted builds
		APICallsPerMonth: DefaultMonthlyAPILimitForTier(TierFree),
		CloudRunnerSlots: 0,
		Verified:         true,
	}
}

// ResolveVerifierPubKeyHex returns the trusted Ed25519 verification public key hex.
// Official release builds strictly ignore env and runtime overrides, always using the pinned production key.
func ResolveVerifierPubKeyHex(explicitOverride string) string {
	pinned := strings.ToLower(strings.TrimSpace(FasedEntitlementVerifyPubKeyHex))
	if onchain.IsReleaseBuild() {
		return pinned
	}
	if ov := strings.ToLower(strings.TrimSpace(explicitOverride)); ov != "" {
		return ov
	}
	if env := strings.ToLower(strings.TrimSpace(os.Getenv("FASED_ENTITLEMENT_PUBKEY_HEX"))); env != "" {
		return env
	}
	return pinned
}

// CanonicalEntitlementBytes computes the exact canonical message signed by Ed25519.
func CanonicalEntitlementBytes(c EntitlementClaims) []byte {
	tier := NormalizeTier(c.Tier)
	rail := NormalizePaymentRail(c.PaymentRail)
	f := c.Features
	return []byte(fmt.Sprintf(
		"fased-ent-v1|%s|%s|%s|%s|%t|%t|%t|%t|%t|%t|%t|%t|%d|%d|%d|%d|%d",
		strings.TrimSpace(c.TokenID),
		strings.TrimSpace(c.Subject),
		tier,
		rail,
		f.ZeroPlatformFees,
		f.HalfPlatformFees,
		f.UnlimitedTasks,
		f.CloudRunner,
		f.ManagedFastRPC,
		f.ManagedNewsStream,
		f.HostedMCPAPI,
		f.HubPublishing,
		c.MaxActiveTasks,
		c.APICallsPerMonth,
		c.CloudRunnerSlots,
		c.IssuedAt,
		c.ExpiresAt,
	))
}

// SignEntitlement signs an EntitlementClaims payload with an Ed25519 private key.
func SignEntitlement(priv ed25519.PrivateKey, claims *EntitlementClaims) error {
	if claims == nil || len(priv) != ed25519.PrivateKeySize {
		return errors.New("valid Ed25519 private key and entitlement claims required")
	}
	claims.TokenID = strings.TrimSpace(claims.TokenID)
	claims.Subject = strings.TrimSpace(claims.Subject)
	claims.Tier = NormalizeTier(claims.Tier)
	claims.PaymentRail = NormalizePaymentRail(claims.PaymentRail)
	if claims.TokenID == "" || claims.Subject == "" {
		return errors.New("entitlement tokenId and subject are required")
	}
	if claims.IssuedAt <= 0 {
		claims.IssuedAt = time.Now().UTC().Unix()
	}
	if claims.ExpiresAt <= claims.IssuedAt {
		return errors.New("entitlement expiresAt must be after issuedAt")
	}
	pub := priv.Public().(ed25519.PublicKey)
	claims.IssuerPubKeyHex = hex.EncodeToString(pub)
	sig := ed25519.Sign(priv, CanonicalEntitlementBytes(*claims))
	claims.SignatureHex = hex.EncodeToString(sig)
	claims.Verified = true
	return nil
}

// VerifyEntitlement cryptographically verifies signature, pinned issuer key, and time window.
func VerifyEntitlement(claims *EntitlementClaims, trustedPubKeyHex string, now time.Time) error {
	if claims == nil {
		return ErrEntitlementInvalid
	}
	claims.Verified = false
	claims.TokenID = strings.TrimSpace(claims.TokenID)
	claims.Subject = strings.TrimSpace(claims.Subject)
	claims.Tier = NormalizeTier(claims.Tier)
	claims.PaymentRail = NormalizePaymentRail(claims.PaymentRail)
	if claims.TokenID == "" || claims.Subject == "" || len(claims.TokenID) > 96 || len(claims.Subject) > 128 {
		return ErrEntitlementInvalid
	}
	trusted := strings.ToLower(strings.TrimSpace(trustedPubKeyHex))
	if trusted == "" {
		return ErrVerifierUnconfigured
	}
	pubBytes, err := hex.DecodeString(trusted)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return ErrVerifierUnconfigured
	}
	if claims.IssuerPubKeyHex != "" && !strings.EqualFold(strings.TrimSpace(claims.IssuerPubKeyHex), trusted) {
		return ErrEntitlementInvalid
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(claims.SignatureHex))
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrEntitlementInvalid
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowSec := now.UTC().Unix()
	if claims.IssuedAt <= 0 || claims.ExpiresAt <= claims.IssuedAt {
		return ErrEntitlementInvalid
	}
	if claims.IssuedAt > nowSec+maxClockSkewSeconds {
		return ErrEntitlementNotYet
	}
	if nowSec >= claims.ExpiresAt {
		return ErrEntitlementExpired
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), CanonicalEntitlementBytes(*claims), sigBytes) {
		return ErrEntitlementInvalid
	}
	claims.IssuerPubKeyHex = trusted
	claims.Verified = true
	return nil
}

// ResolveFeeTier maps a verified entitlement to the canonical onchain fee discount tier.
func ResolveFeeTier(c EntitlementClaims) string {
	if !c.Verified {
		return onchain.FeeTierStandard
	}
	if c.Features.ZeroPlatformFees {
		return onchain.FeeTierFcodePro
	}
	if c.Features.HalfPlatformFees {
		return onchain.FeeTierWensatStaker
	}
	switch NormalizeTier(c.Tier) {
	case TierPro, TierBusiness, TierEnterprise:
		return onchain.FeeTierFcodePro
	case TierWensatStaker:
		return onchain.FeeTierWensatStaker
	default:
		return onchain.FeeTierStandard
	}
}
