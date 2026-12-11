package hub

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func marshalCanonicalJSON(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// officialMaintainerPubKeys pins the default Ed25519 public keys authorized to countersign
// maintainer_verified packages published through fased-ai/fased-hub. Unexported so callers
// cannot mutate trust roots at runtime.
var officialMaintainerPubKeys = []string{
	"506ece76e8985bb2ae0b314b565f10dee8ca8f104742628503d63d4a19af019f",
}

// OfficialMaintainerPubKeysCopy returns a defensive copy of the pinned maintainer keys.
func OfficialMaintainerPubKeysCopy() []string {
	return append([]string(nil), officialMaintainerPubKeys...)
}

// RootKeySignature binds a root Ed25519 key's signature over a signed maintainers manifest.
type RootKeySignature struct {
	RootPubKeyHex string `json:"rootPubKeyHex"`
	SignatureHex  string `json:"signatureHex"`
}

// SignedMaintainersManifest enables 2-of-3 quorum maintainer key rotation and revocation
// with monotonic epoch anti-rollback and expiry enforcement.
type SignedMaintainersManifest struct {
	Schema         string             `json:"schema"`
	Epoch          int64              `json:"epoch"`
	ExpiresAt      int64              `json:"expiresAt"`
	ActivePubKeys  []string           `json:"activePubKeys"`
	RevokedPubKeys []string           `json:"revokedPubKeys,omitempty"`
	RootSignatures []RootKeySignature `json:"rootSignatures"`
}

func canonicalMaintainersManifestBytes(doc SignedMaintainersManifest) []byte {
	active := make([]string, 0, len(doc.ActivePubKeys))
	for _, k := range doc.ActivePubKeys {
		if c := strings.ToLower(strings.TrimSpace(k)); c != "" {
			active = append(active, c)
		}
	}
	slices.Sort(active)
	revoked := make([]string, 0, len(doc.RevokedPubKeys))
	for _, k := range doc.RevokedPubKeys {
		if c := strings.ToLower(strings.TrimSpace(k)); c != "" {
			revoked = append(revoked, c)
		}
	}
	slices.Sort(revoked)
	payload := struct {
		Schema         string   `json:"schema"`
		Epoch          int64    `json:"epoch"`
		ExpiresAt      int64    `json:"expiresAt"`
		ActivePubKeys  []string `json:"activePubKeys"`
		RevokedPubKeys []string `json:"revokedPubKeys,omitempty"`
	}{
		Schema:         "fased-hub-maintainers/1",
		Epoch:          doc.Epoch,
		ExpiresAt:      doc.ExpiresAt,
		ActivePubKeys:  active,
		RevokedPubKeys: revoked,
	}
	return marshalCanonicalJSON(payload)
}

// SignMaintainersManifest attaches a root key signature over a maintainers rotation/revocation manifest.
func SignMaintainersManifest(rootPriv ed25519.PrivateKey, doc *SignedMaintainersManifest) error {
	if doc == nil || len(rootPriv) != ed25519.PrivateKeySize {
		return errors.New("valid root Ed25519 private key and manifest required")
	}
	doc.Schema = "fased-hub-maintainers/1"
	pubHex := hex.EncodeToString(rootPriv.Public().(ed25519.PublicKey))
	sigHex := hex.EncodeToString(ed25519.Sign(rootPriv, canonicalMaintainersManifestBytes(*doc)))
	for i := range doc.RootSignatures {
		if strings.EqualFold(doc.RootSignatures[i].RootPubKeyHex, pubHex) {
			doc.RootSignatures[i].SignatureHex = sigHex
			return nil
		}
	}
	doc.RootSignatures = append(doc.RootSignatures, RootKeySignature{
		RootPubKeyHex: pubHex,
		SignatureHex:  sigHex,
	})
	return nil
}

// VerifySignedMaintainersManifest verifies a 2-of-N (minimum 2 distinct trusted root keys)
// maintainer rotation/revocation manifest, enforcing monotonic epoch and expiry.
func VerifySignedMaintainersManifest(doc SignedMaintainersManifest, trustedRootKeys []string, minEpoch, nowUnix int64) (active []string, revoked []string, err error) {
	if strings.TrimSpace(doc.Schema) != "fased-hub-maintainers/1" {
		return nil, nil, errors.New("unsupported maintainers manifest schema")
	}
	if doc.Epoch <= minEpoch {
		return nil, nil, fmt.Errorf("maintainers manifest epoch %d must exceed %d (rollback rejected)", doc.Epoch, minEpoch)
	}
	if doc.ExpiresAt <= nowUnix {
		return nil, nil, errors.New("maintainers manifest expired")
	}
	if len(trustedRootKeys) < 2 {
		return nil, nil, errors.New("at least 2 trusted root keys required for quorum verification")
	}
	msg := canonicalMaintainersManifestBytes(doc)
	validRoots := make(map[string]struct{})
	for _, rs := range doc.RootSignatures {
		pubHex := strings.ToLower(strings.TrimSpace(rs.RootPubKeyHex))
		if !isPinnedPubKey(pubHex, trustedRootKeys) {
			continue
		}
		if _, dup := validRoots[pubHex]; dup {
			continue
		}
		pub, pErr := hex.DecodeString(pubHex)
		sig, sErr := hex.DecodeString(strings.ToLower(strings.TrimSpace(rs.SignatureHex)))
		if pErr != nil || len(pub) != ed25519.PublicKeySize || sErr != nil || len(sig) != ed25519.SignatureSize {
			continue
		}
		if ed25519.Verify(pub, msg, sig) {
			validRoots[pubHex] = struct{}{}
		}
	}
	if len(validRoots) < 2 {
		return nil, nil, fmt.Errorf("maintainers manifest requires >= 2 valid root signatures, got %d", len(validRoots))
	}
	revokedSet := make(map[string]struct{}, len(doc.RevokedPubKeys))
	for _, rk := range doc.RevokedPubKeys {
		c := strings.ToLower(strings.TrimSpace(rk))
		if b, dErr := hex.DecodeString(c); dErr == nil && len(b) == ed25519.PublicKeySize {
			if _, dup := revokedSet[c]; !dup {
				revokedSet[c] = struct{}{}
				revoked = append(revoked, c)
			}
		}
	}
	activeSeen := make(map[string]struct{}, len(doc.ActivePubKeys))
	for _, ak := range doc.ActivePubKeys {
		c := strings.ToLower(strings.TrimSpace(ak))
		if _, isRev := revokedSet[c]; isRev {
			continue
		}
		if b, dErr := hex.DecodeString(c); dErr == nil && len(b) == ed25519.PublicKeySize {
			if _, dup := activeSeen[c]; !dup {
				activeSeen[c] = struct{}{}
				active = append(active, c)
			}
		}
	}
	slices.Sort(active)
	slices.Sort(revoked)
	return active, revoked, nil
}

type canonicalManifestV3 struct {
	Schema           string `json:"schema"`
	ID               string `json:"id"`
	Kind             string `json:"kind"`
	Version          string `json:"version"`
	Name             string `json:"name"`
	AuthorName       string `json:"authorName"`
	AuthorPubKeyHex  string `json:"authorPubKeyHex"`
	Description      string `json:"description"`
	Category         string `json:"category"`
	PriceMonthlyUSD  string `json:"priceMonthlyUsd"`
	PriceMonthlyFCOD string `json:"priceMonthlyFcod"`
	PlatformFeePct   int    `json:"platformFeePct"`
	Verified4Gate    bool   `json:"verified4Gate"`
	SATBondAmount    int64  `json:"satBondAmount"`
	SATBondStatus    string `json:"satBondStatus"`
	PayloadSHA256    string `json:"payloadSha256"`
}

type canonicalMaintainerApproval struct {
	Schema          string `json:"schema"`
	ID              string `json:"id"`
	Version         string `json:"version"`
	AuthorPubKeyHex string `json:"authorPubKeyHex"`
	SignatureHex    string `json:"signatureHex"`
	ManifestSHA256  string `json:"manifestSha256"`
}

// CanonicalManifestBytes builds the deterministic Ed25519 v3 JSON manifest message covered by
// SignatureHex, binding every package metadata field (including description), fee, 4-Gate claim, and payload digest.
func CanonicalManifestBytes(pkg Package) []byte {
	payloadHash := strings.ToLower(strings.TrimSpace(pkg.PayloadSHA256))
	if payloadHash == "" {
		payloadHash = HashPayload(pkg.Payload)
	}
	satStatus := strings.TrimSpace(pkg.SATBond.Status)
	if satStatus == "" {
		satStatus = StatusDeferredWEN
	}
	doc := canonicalManifestV3{
		Schema:           "fased-hub-manifest/3",
		ID:               strings.ToLower(strings.TrimSpace(pkg.ID)),
		Kind:             strings.ToLower(strings.TrimSpace(pkg.Kind)),
		Version:          strings.TrimSpace(pkg.Version),
		Name:             strings.TrimSpace(pkg.Name),
		AuthorName:       strings.TrimSpace(pkg.AuthorName),
		AuthorPubKeyHex:  strings.ToLower(strings.TrimSpace(pkg.AuthorPubKeyHex)),
		Description:      strings.TrimSpace(pkg.Description),
		Category:         strings.ToLower(strings.TrimSpace(pkg.Category)),
		PriceMonthlyUSD:  fmt.Sprintf("%.6f", pkg.PriceMonthlyUSD),
		PriceMonthlyFCOD: fmt.Sprintf("%.6f", pkg.PriceMonthlyFCOD),
		PlatformFeePct:   pkg.PlatformFeePct,
		Verified4Gate:    pkg.Verified4Gate,
		SATBondAmount:    pkg.SATBond.AmountSAT,
		SATBondStatus:    satStatus,
		PayloadSHA256:    payloadHash,
	}
	return marshalCanonicalJSON(doc)
}

// CanonicalMaintainerApprovalBytes builds the canonical Ed25519 payload countersigned by Hub maintainers.
func CanonicalMaintainerApprovalBytes(pkg Package) []byte {
	doc := canonicalMaintainerApproval{
		Schema:          "fased-hub-maintainer-approval/1",
		ID:              strings.ToLower(strings.TrimSpace(pkg.ID)),
		Version:         strings.TrimSpace(pkg.Version),
		AuthorPubKeyHex: strings.ToLower(strings.TrimSpace(pkg.AuthorPubKeyHex)),
		SignatureHex:    strings.ToLower(strings.TrimSpace(pkg.SignatureHex)),
		ManifestSHA256:  HashPayload(string(CanonicalManifestBytes(pkg))),
	}
	return marshalCanonicalJSON(doc)
}

// SignPackage computes PayloadSHA256 and attaches an Ed25519 SignatureHex & AuthorPubKeyHex.
func SignPackage(priv ed25519.PrivateKey, pkg *Package) error {
	if pkg == nil || len(priv) != ed25519.PrivateKeySize {
		return errors.New("valid Ed25519 private key and package required")
	}
	pub := priv.Public().(ed25519.PublicKey)
	pkg.AuthorPubKeyHex = hex.EncodeToString(pub)
	if err := ValidatePackageFields(pkg); err != nil {
		return err
	}
	msg := CanonicalManifestBytes(*pkg)
	sig := ed25519.Sign(priv, msg)
	pkg.SignatureHex = hex.EncodeToString(sig)
	return nil
}

// SignMaintainerApproval attaches a maintainer Ed25519 countersignature over an already author-signed package.
func SignMaintainerApproval(maintainerPriv ed25519.PrivateKey, pkg *Package) error {
	if pkg == nil || len(maintainerPriv) != ed25519.PrivateKeySize {
		return errors.New("valid Ed25519 maintainer private key and package required")
	}
	if err := VerifyPackage(pkg); err != nil {
		return err
	}
	pub := maintainerPriv.Public().(ed25519.PublicKey)
	pkg.MaintainerPubKeyHex = hex.EncodeToString(pub)
	sig := ed25519.Sign(maintainerPriv, CanonicalMaintainerApprovalBytes(*pkg))
	pkg.MaintainerSignatureHex = hex.EncodeToString(sig)
	return nil
}

// VerifyMaintainerApproval checks the maintainer countersignature (if present) and reports whether it
// matches one of the pinned maintainer public keys. Invalid countersignatures fail closed.
func VerifyMaintainerApproval(pkg *Package, pinnedKeys []string) (bool, error) {
	if pkg == nil {
		return false, ErrMaintainerSignatureInvalid
	}
	pubHex := strings.ToLower(strings.TrimSpace(pkg.MaintainerPubKeyHex))
	sigHex := strings.ToLower(strings.TrimSpace(pkg.MaintainerSignatureHex))
	if pubHex == "" && sigHex == "" {
		return false, nil
	}
	if pubHex == "" || sigHex == "" {
		return false, ErrMaintainerSignatureInvalid
	}
	pub, err := hex.DecodeString(pubHex)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false, ErrMaintainerSignatureInvalid
	}
	sig, err := hex.DecodeString(sigHex)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false, ErrMaintainerSignatureInvalid
	}
	if !ed25519.Verify(pub, CanonicalMaintainerApprovalBytes(*pkg), sig) {
		return false, ErrMaintainerSignatureInvalid
	}
	return isPinnedPubKey(pubHex, pinnedKeys), nil
}

func isPinnedPubKey(pubHex string, pinnedKeys []string) bool {
	target := strings.ToLower(strings.TrimSpace(pubHex))
	if target == "" {
		return false
	}
	return slices.ContainsFunc(pinnedKeys, func(k string) bool {
		return strings.EqualFold(strings.TrimSpace(k), target)
	})
}

// ResolveTrustTier classifies a verified package cleanly into builtin, maintainer_verified, or self_signed.
func ResolveTrustTier(pkg Package, pinnedKeys []string, isBuiltin bool) string {
	if isBuiltin {
		return TrustTierBuiltin
	}
	if verified, err := VerifyMaintainerApproval(&pkg, pinnedKeys); err == nil && verified {
		return TrustTierMaintainerVerified
	}
	if isPinnedPubKey(pkg.AuthorPubKeyHex, pinnedKeys) {
		return TrustTierMaintainerVerified
	}
	return TrustTierSelfSigned
}

func canonicalManifestV2Bytes(pkg Package) []byte {
	payloadHash := strings.ToLower(strings.TrimSpace(pkg.PayloadSHA256))
	if payloadHash == "" {
		payloadHash = HashPayload(pkg.Payload)
	}
	return []byte(fmt.Sprintf(
		"fased-hub-v2|%s|%s|%s|%s|%s|%s|%s|%.6f|%.6f|%d|%t|%d|%s|%s",
		pkg.ID,
		pkg.Kind,
		pkg.Version,
		pkg.Name,
		strings.TrimSpace(pkg.AuthorName),
		strings.ToLower(strings.TrimSpace(pkg.AuthorPubKeyHex)),
		strings.ToLower(strings.TrimSpace(pkg.Category)),
		pkg.PriceMonthlyUSD,
		pkg.PriceMonthlyFCOD,
		pkg.PlatformFeePct,
		pkg.Verified4Gate,
		pkg.SATBond.AmountSAT,
		pkg.SATBond.Status,
		payloadHash,
	))
}

// VerifyPackageStrictV3 validates manifest bounds, strict fased-hub-manifest/3 Ed25519 signature
// (rejecting legacy v2 manifests), and payload AST/schema integrity. Used on all Publish/Sync calls.
func VerifyPackageStrictV3(pkg *Package) error {
	return verifyPackageInternal(pkg, false)
}

// VerifyPackage validates manifest bounds, Ed25519 signature (allowing read-only legacy v2
// author-only packages already stored prior to v3 upgrade), and payload AST/schema integrity.
func VerifyPackage(pkg *Package) error {
	return verifyPackageInternal(pkg, true)
}

func verifyPackageInternal(pkg *Package, allowLegacyV2 bool) error {
	if err := ValidatePackageFields(pkg); err != nil {
		return err
	}
	pub, err := hex.DecodeString(pkg.AuthorPubKeyHex)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return ErrSignatureInvalid
	}
	sig, err := hex.DecodeString(pkg.SignatureHex)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrSignatureInvalid
	}
	if !ed25519.Verify(pub, CanonicalManifestBytes(*pkg), sig) {
		if pkg.MaintainerPubKeyHex == "" && pkg.MaintainerSignatureHex == "" && ed25519.Verify(pub, canonicalManifestV2Bytes(*pkg), sig) {
			if !allowLegacyV2 {
				return ErrLegacyManifestRejected
			}
		} else {
			return ErrSignatureInvalid
		}
	}
	if pkg.Kind == KindFasedScript {
		if _, err := fasedscript.Compile(pkg.Payload); err != nil {
			return fmt.Errorf("fasedscript AST verification failed: %w", err)
		}
	}
	if pkg.Kind == KindTaskFlow {
		var flow struct {
			Name          string               `json:"name"`
			GoalDomain    string               `json:"goalDomain"`
			WorkflowGraph *tasks.WorkflowGraph `json:"workflowGraph"`
		}
		if err := json.Unmarshal([]byte(pkg.Payload), &flow); err != nil {
			return fmt.Errorf("task_flow JSON verification failed: %w", err)
		}
		if strings.TrimSpace(flow.Name) == "" {
			return errors.New("task_flow payload requires name")
		}
		if flow.WorkflowGraph != nil {
			if err := tasks.ValidateWorkflowGraph(flow.WorkflowGraph); err != nil {
				return fmt.Errorf("task_flow workflowGraph validation failed: %w", err)
			}
		}
	}
	if pkg.Kind == KindWENCurve {
		var curve struct {
			Name    string    `json:"name"`
			Weights []float64 `json:"weights"`
		}
		if err := json.Unmarshal([]byte(pkg.Payload), &curve); err != nil {
			return fmt.Errorf("wen_curve JSON verification failed: %w", err)
		}
		if len(curve.Weights) != 5 {
			return errors.New("wen_curve payload requires exactly 5 bucket weights")
		}
		sum := 0.0
		for _, w := range curve.Weights {
			if w < 0 || w > 100 {
				return errors.New("wen_curve weights must be 0..100")
			}
			sum += w
		}
		if sum < 99.5 || sum > 100.5 {
			return errors.New("wen_curve weights must sum to 100")
		}
	}
	pkg.Verified = true
	if strings.TrimSpace(pkg.TrustTier) == "" {
		pkg.TrustTier = TrustTierSelfSigned
	}
	return nil
}
