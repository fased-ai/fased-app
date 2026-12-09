package hub

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/tasks"
)

// CanonicalManifestBytes builds the canonical Ed25519 v2 manifest message covered by SignatureHex,
// binding identity, author, category, pricing/fee terms, 4-Gate claim, and payload SHA-256.
func CanonicalManifestBytes(pkg Package) []byte {
	payloadHash := pkg.PayloadSHA256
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

// VerifyPackage validates manifest bounds, Ed25519 signature, and for fasedscript
// packages validates AST/sandbox safety via fasedscript.Compile.
func VerifyPackage(pkg *Package) error {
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
		return ErrSignatureInvalid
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
