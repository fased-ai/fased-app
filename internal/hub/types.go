package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

const (
	// MaxPayloadBytes limits Community Hub package payloads to 256 KiB.
	MaxPayloadBytes = 256 * 1024

	KindFasedScript   = "fasedscript"
	KindDeskBlueprint = "desk_blueprint"
	KindSkill         = "skill"
	KindWatchlistPack = "watchlist_pack"
	KindTaskFlow      = "task_flow"
	KindWENCurve      = "wen_curve"
	StatusDeferredWEN = "deferred_wen_hold"

	DefaultPlatformFeePct = 15
	MinPlatformFeePct     = 10
	MaxPlatformFeePct     = 20
	MaxPackagesPerIndex   = 2000
	MaxCustomHubSources   = 16

	TrustTierBuiltin            = "builtin"
	TrustTierMaintainerVerified = "maintainer_verified"
	TrustTierSelfSigned         = "self_signed"
)

var (
	ErrSignatureInvalid           = errors.New("hub package Ed25519 signature verification failed")
	ErrMaintainerSignatureInvalid = errors.New("hub package maintainer countersignature verification failed")
	ErrPackageTooLarge            = errors.New("hub package payload exceeds 256 KiB limit")
	ErrPackageNotFound            = errors.New("hub package not found")
	ErrAuthorMismatch             = errors.New("hub package id is already owned by a different author key")
	ErrVersionDowngrade           = errors.New("hub package version downgrade rejected")
	ErrVersionConflict            = errors.New("hub package version payload conflict")
	ErrBuiltinImmutable           = errors.New("built-in hub package cannot be overwritten")
	ErrLegacyManifestRejected     = errors.New("legacy hub manifest v2 rejected on publish; re-sign with manifest v3")
	ErrBuiltInSourceLocked        = errors.New("built-in official hub source cannot be redirected")
	ErrSourceLimitReached         = errors.New("maximum custom hub registries reached")
	ErrInstallHashMismatch        = errors.New("hub package version or payloadSha256 does not match reviewed pin")
	ErrLocalCollision             = errors.New("hub package id collides with an existing local custom item; confirm overwrite or install as copy")
	ErrOfficialSourceProtected    = errors.New("custom hub source cannot overwrite an official registry package id")

	idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{2,63}$`)
)

// SATBondMetadata is declarative metadata reserved for future WEN SAT bonding.
// WEN SAT bonding execution stays strictly held (Status == "deferred_wen_hold").
type SATBondMetadata struct {
	AmountSAT int64  `json:"amountSat"`
	Status    string `json:"status"`
}

// Package describes an Ed25519-signed community artifact verified before installation.
type Package struct {
	PaperReplay *ReplayCompatibility `json:"paperReplay,omitempty"` // Derived locally, never trusted from a manifest.

	Added                  bool            `json:"-"` // Only set on the Publish result for a newly committed package ID.
	ID                     string          `json:"id"`
	Name                   string          `json:"name"`
	Kind                   string          `json:"kind"`
	Version                string          `json:"version"`
	AuthorPubKeyHex        string          `json:"authorPubKeyHex"`
	AuthorName             string          `json:"authorName,omitempty"`
	MaintainerPubKeyHex    string          `json:"maintainerPubKeyHex,omitempty"`
	MaintainerSignatureHex string          `json:"maintainerSignatureHex,omitempty"`
	Description            string          `json:"description,omitempty"`
	Category               string          `json:"category,omitempty"`
	PriceMonthlyUSD        float64         `json:"priceMonthlyUsd,omitempty"`
	PriceMonthlyFCOD       float64         `json:"priceMonthlyFcod,omitempty"`
	PlatformFeePct         int             `json:"platformFeePct,omitempty"`
	Verified4Gate          bool            `json:"verified4Gate,omitempty"`
	TrustTier              string          `json:"trustTier,omitempty"`
	SourceID               string          `json:"sourceId,omitempty"`
	Payload                string          `json:"payload"`
	PayloadSHA256          string          `json:"payloadSha256"`
	SignatureHex           string          `json:"signatureHex"`
	SATBond                SATBondMetadata `json:"satBond"`
	Verified               bool            `json:"verified"`
	Installed              bool            `json:"installed"`
	DeployedID             string          `json:"deployedId,omitempty"`
	DeployedTarget         string          `json:"deployedTarget,omitempty"`
	DeployedSummary        string          `json:"deployedSummary,omitempty"`
	CreatedAt              int64           `json:"createdAt"`
}

// PublishRequest submits a signed community package to the local verified registry.
type PublishRequest struct {
	ID                     string  `json:"id"`
	Name                   string  `json:"name"`
	Kind                   string  `json:"kind"`
	Version                string  `json:"version"`
	AuthorPubKeyHex        string  `json:"authorPubKeyHex"`
	AuthorName             string  `json:"authorName,omitempty"`
	MaintainerPubKeyHex    string  `json:"maintainerPubKeyHex,omitempty"`
	MaintainerSignatureHex string  `json:"maintainerSignatureHex,omitempty"`
	Description            string  `json:"description,omitempty"`
	Category               string  `json:"category,omitempty"`
	PriceMonthlyUSD        float64 `json:"priceMonthlyUsd,omitempty"`
	PriceMonthlyFCOD       float64 `json:"priceMonthlyFcod,omitempty"`
	PlatformFeePct         int     `json:"platformFeePct,omitempty"`
	Verified4Gate          bool    `json:"verified4Gate,omitempty"`
	Payload                string  `json:"payload"`
	SignatureHex           string  `json:"signatureHex"`
	AmountSAT              int64   `json:"amountSat,omitempty"`
	SourceID               string  `json:"sourceId,omitempty"`
}

// PackageVersion describes one stored semver revision of a Hub package.
type PackageVersion struct {
	PackageID              string `json:"packageId"`
	Version                string `json:"version"`
	AuthorPubKeyHex        string `json:"authorPubKeyHex"`
	MaintainerPubKeyHex    string `json:"maintainerPubKeyHex,omitempty"`
	MaintainerSignatureHex string `json:"maintainerSignatureHex,omitempty"`
	TrustTier              string `json:"trustTier"`
	Description            string `json:"description,omitempty"`
	PayloadSHA256          string `json:"payloadSha256"`
	SignatureHex           string `json:"signatureHex"`
	CreatedAt              int64  `json:"createdAt"`
}

// DiffLine describes one line of a package diff preview.
type DiffLine struct {
	Kind    string `json:"kind"` // ctx | add | del
	OldLine int    `json:"oldLine,omitempty"`
	NewLine int    `json:"newLine,omitempty"`
	Text    string `json:"text"`
}

// PackageDiff describes a structured line diff between a Hub package and a base version or local install.
type PackageDiff struct {
	PackageID     string     `json:"packageId"`
	Version       string     `json:"version"`
	TrustTier     string     `json:"trustTier"`
	BaseLabel     string     `json:"baseLabel"`
	TargetLabel   string     `json:"targetLabel"`
	Against       string     `json:"against"`
	Changed       bool       `json:"changed"`
	Additions     int        `json:"additions"`
	Deletions     int        `json:"deletions"`
	Lines         []DiffLine `json:"lines"`
	BasePayload   string     `json:"basePayload,omitempty"`
	TargetPayload string     `json:"targetPayload"`
}

// InstallRequest marks a verified community package as installed, with optional version/hash pinning,
// collision resolution flags, and non-custodial Bind & Review overrides.
type InstallRequest struct {
	review           *InstallReview   // Set only by InstallReviewed, never by HTTP input.
	ID               string           `json:"id"`
	Version          string           `json:"version,omitempty"`
	PayloadSHA256    string           `json:"payloadSha256,omitempty"`
	OverwriteConfirm bool             `json:"overwriteConfirm,omitempty"`
	InstallAsCopy    bool             `json:"installAsCopy,omitempty"`
	Bindings         *InstallBindings `json:"bindings,omitempty"`
}

// ListView summarizes Community Hub packages alongside the active WEN SAT hold flag.
type ListView struct {
	WENHeld     bool      `json:"wenHeld"`
	SATStatus   string    `json:"satStatus"`
	Packages    []Package `json:"packages"`
	FixtureMode bool      `json:"fixtureMode"`
}

// ValidKind reports whether a Community Hub package kind is supported.
func ValidKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindFasedScript, KindDeskBlueprint, KindSkill, KindWatchlistPack, KindTaskFlow, KindWENCurve:
		return true
	default:
		return false
	}
}

// HashPayload computes the lowercase hex SHA-256 digest of a package payload.
func HashPayload(payload string) string {
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// ValidatePackageFields validates manifest metadata, size limit (<= 256 KiB), and deferred WEN bond status.
func ValidatePackageFields(pkg *Package) error {
	if pkg == nil {
		return errors.New("package required")
	}
	pkg.ID = strings.ToLower(strings.TrimSpace(pkg.ID))
	if !idPattern.MatchString(pkg.ID) {
		return errors.New("invalid hub package id")
	}
	pkg.Name = strings.TrimSpace(pkg.Name)
	if len(pkg.Name) < 2 || len(pkg.Name) > 80 {
		return errors.New("hub package name must be 2..80 characters")
	}
	pkg.Kind = strings.ToLower(strings.TrimSpace(pkg.Kind))
	if !ValidKind(pkg.Kind) {
		return errors.New("unsupported hub package kind")
	}
	pkg.Version = strings.TrimSpace(pkg.Version)
	if _, err := ParseSemver(pkg.Version); err != nil {
		return errors.New("hub package version must match semver")
	}
	if len(pkg.Payload) == 0 {
		return errors.New("hub package payload required")
	}
	if len(pkg.Payload) > MaxPayloadBytes {
		return ErrPackageTooLarge
	}
	pkg.AuthorPubKeyHex = strings.ToLower(strings.TrimSpace(pkg.AuthorPubKeyHex))
	pkg.SignatureHex = strings.ToLower(strings.TrimSpace(pkg.SignatureHex))
	pkg.MaintainerPubKeyHex = strings.ToLower(strings.TrimSpace(pkg.MaintainerPubKeyHex))
	pkg.MaintainerSignatureHex = strings.ToLower(strings.TrimSpace(pkg.MaintainerSignatureHex))
	pkg.AuthorName = strings.TrimSpace(pkg.AuthorName)
	if len(pkg.AuthorName) > 64 {
		pkg.AuthorName = pkg.AuthorName[:64]
	}
	pkg.Description = strings.TrimSpace(pkg.Description)
	if len(pkg.Description) > 280 {
		pkg.Description = pkg.Description[:280]
	}
	pkg.Category = strings.ToLower(strings.TrimSpace(pkg.Category))
	if len(pkg.Category) > 32 {
		pkg.Category = pkg.Category[:32]
	}
	if pkg.PriceMonthlyUSD < 0 {
		pkg.PriceMonthlyUSD = 0
	}
	if pkg.PriceMonthlyFCOD < 0 {
		pkg.PriceMonthlyFCOD = 0
	}
	if pkg.PriceMonthlyUSD > 0 || pkg.PriceMonthlyFCOD > 0 {
		if pkg.PlatformFeePct < MinPlatformFeePct || pkg.PlatformFeePct > MaxPlatformFeePct {
			pkg.PlatformFeePct = DefaultPlatformFeePct
		}
	}
	pkg.PayloadSHA256 = HashPayload(pkg.Payload)
	if pkg.SATBond.AmountSAT < 0 {
		pkg.SATBond.AmountSAT = 0
	}
	// Always force declarative WEN hold status until Lean V1 Mainnet authorization.
	pkg.SATBond.Status = StatusDeferredWEN
	return nil
}
