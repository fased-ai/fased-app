package hub

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/providersecrets"
)

const hubAuthorKeyPurpose = "fased-hub-author-key:v1"

func (s *Deployment) AuthorKey(ctx context.Context) (ed25519.PrivateKey, error) {
	if s.Dir == "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		return priv, err
	}
	dir := filepath.Join(s.Dir, "hub")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dir, "author.key")
	// Transparently upgrade legacy 64-char plaintext hex author.key to raw 32-byte seed so
	// providersecrets.LoadOrCreateSealedKey immediately seals it with HKDF-SHA256 + AES-256-GCM.
	if raw, err := os.ReadFile(keyPath); err == nil {
		if !bytes.HasPrefix(raw, []byte("FASED-SEALED-KEY:v1\n")) && len(raw) != ed25519.SeedSize {
			trimmed := strings.TrimSpace(string(raw))
			if seed, decErr := hex.DecodeString(trimmed); decErr == nil && len(seed) == ed25519.SeedSize {
				tmp := keyPath + ".mig"
				if wErr := os.WriteFile(tmp, seed, 0o600); wErr == nil {
					_ = os.Rename(tmp, keyPath)
				}
				clear(seed)
			}
		}
		clear(raw)
	}
	seed, _, err := providersecrets.LoadOrCreateSealedKey(ctx, s.Secrets(), keyPath, hubAuthorKeyPurpose, false)
	if err != nil {
		return nil, err
	}
	defer clear(seed)
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid hub author seed length")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (s *Deployment) ExportTask(ctx context.Context, taskID, authorName, description, version string, priceUSD, priceFCOD float64, forkedFrom *ForkOrigin, includePaperProof bool, proofWindowDays int) (Package, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return Package{}, errors.New("taskId required")
	}
	eng, err := s.Tasks()
	if err != nil {
		return Package{}, err
	}
	t, err := eng.Store().GetTask(ctx, taskID)
	if err != nil {
		return Package{}, errors.New("task not found")
	}
	// Strictly non-custodial lossless export: strips walletHandle, accountId, broker, and secret bindings
	// while preserving scheduleSpec, attachments, constraints, reflectionPolicy, notificationChannels,
	// workflowGraph, portable binding slots (requires), capabilities, forkedFrom lineage, and optional anonymized proofs.
	payloadObj := serializeTaskNonCustodialPayload(t)
	if forkedFrom != nil && strings.TrimSpace(forkedFrom.PackageID) != "" {
		cp := *forkedFrom
		payloadObj.ForkedFrom = &cp
	}

	revs, _ := eng.Store().ListRevisions(ctx, t.ID, 10)
	verified4Gate := false
	var gateProof *QuantLab4GateProof
	for _, r := range revs {
		if r.ValidationPassed {
			verified4Gate = true
			gateProof = &QuantLab4GateProof{
				Passed:      true,
				GeneratedAt: r.CreatedAt,
			}
			break
		}
	}
	var paperProof *PaperJournalProof
	if includePaperProof {
		winDays := proofWindowDays
		if winDays < 7 {
			winDays = 7
		} else if winDays > 30 {
			winDays = 30
		}
		paperProof = s.paperProof(ctx, t.ID, winDays)
	}
	if gateProof != nil || paperProof != nil {
		payloadObj.ProofReceipts = &ProofReceipts{
			QuantLab4Gate: gateProof,
			PaperJournal:  paperProof,
		}
	}
	payloadBytes, err := json.Marshal(payloadObj)
	if err != nil {
		return Package{}, err
	}
	slug := strings.ToLower(strings.TrimSpace(t.Name))
	var cleanSlug strings.Builder
	lastDash := false
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cleanSlug.WriteRune(r)
			lastDash = false
		} else if !lastDash && cleanSlug.Len() > 0 {
			cleanSlug.WriteByte('-')
			lastDash = true
		}
		if cleanSlug.Len() >= 48 {
			break
		}
	}
	pkgID := "flow-" + strings.Trim(cleanSlug.String(), "-")
	if len(pkgID) < 8 {
		pkgID = "flow-custom-task"
	}
	ver := strings.TrimSpace(version)
	if ver == "" {
		ver = fmt.Sprintf("1.0.%d", max(0, t.ActiveRevision-1))
	}
	priv, err := s.AuthorKey(ctx)
	if err != nil {
		return Package{}, err
	}
	pkg := Package{
		ID:               pkgID,
		Name:             t.Name,
		Kind:             KindTaskFlow,
		Version:          ver,
		AuthorName:       cmp.Or(strings.TrimSpace(authorName), "Local Creator"),
		Description:      cmp.Or(strings.TrimSpace(description), t.GoalObjective),
		Category:         string(t.GoalDomain),
		PriceMonthlyUSD:  priceUSD,
		PriceMonthlyFCOD: priceFCOD,
		Verified4Gate:    verified4Gate,
		Payload:          string(payloadBytes),
	}
	if err := SignPackage(priv, &pkg); err != nil {
		return Package{}, err
	}
	rt, err := s.Catalog()
	if err != nil {
		return Package{}, err
	}
	rt.SetLocalAuthorPubKeyHex(pkg.AuthorPubKeyHex)
	return rt.Publish(ctx, PublishRequest{
		ID:               pkg.ID,
		Name:             pkg.Name,
		Kind:             pkg.Kind,
		Version:          pkg.Version,
		AuthorPubKeyHex:  pkg.AuthorPubKeyHex,
		AuthorName:       pkg.AuthorName,
		Description:      pkg.Description,
		Category:         pkg.Category,
		PriceMonthlyUSD:  pkg.PriceMonthlyUSD,
		PriceMonthlyFCOD: pkg.PriceMonthlyFCOD,
		PlatformFeePct:   pkg.PlatformFeePct,
		Verified4Gate:    pkg.Verified4Gate,
		Payload:          pkg.Payload,
		SignatureHex:     pkg.SignatureHex,
	})
}

func (s *Deployment) ExportScript(ctx context.Context, scriptID, authorName, description, version, category string) (Package, error) {
	scriptID = strings.TrimSpace(scriptID)
	if scriptID == "" {
		return Package{}, errors.New("scriptId required")
	}
	ql, err := s.Research()
	if err != nil {
		return Package{}, err
	}
	rec, found, err := ql.GetScript(ctx, scriptID)
	if err != nil {
		return Package{}, err
	}
	if !found {
		return Package{}, os.ErrNotExist
	}
	if _, err := fasedscript.Compile(rec.Source); err != nil {
		return Package{}, fmt.Errorf("invalid FasedScript source: %w", err)
	}
	verified4Gate := false
	if runs, rErr := ql.ListRuns(ctx, 25); rErr == nil {
		for _, r := range runs {
			if r.ScriptID == rec.ID && r.PromotionReady {
				verified4Gate = true
				break
			}
		}
	}
	cat := cmp.Or(strings.ToLower(strings.TrimSpace(category)), strings.ToLower(strings.TrimSpace(rec.Category)))
	if cat == "" {
		cat = "trend"
	}
	var cleanSlug strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(rec.ID) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cleanSlug.WriteRune(r)
			lastDash = false
		} else if !lastDash && cleanSlug.Len() > 0 {
			cleanSlug.WriteByte('-')
			lastDash = true
		}
		if cleanSlug.Len() >= 56 {
			break
		}
	}
	slug := strings.Trim(cleanSlug.String(), "-")
	prefix := "strat-"
	if cat == "indicator" {
		prefix = "ind-"
	}
	pkgID := slug
	if !strings.HasPrefix(pkgID, "ind-") && !strings.HasPrefix(pkgID, "strat-") {
		pkgID = prefix + pkgID
	}
	if len(pkgID) > 64 {
		pkgID = strings.TrimRight(pkgID[:64], "-")
	}
	if len(pkgID) < 3 {
		pkgID = prefix + "script"
	}
	ver := cmp.Or(strings.TrimSpace(version), "1.0.0")
	priv, err := s.AuthorKey(ctx)
	if err != nil {
		return Package{}, err
	}
	pkg := Package{
		ID:            pkgID,
		Name:          rec.Name,
		Kind:          KindFasedScript,
		Version:       ver,
		AuthorName:    cmp.Or(strings.TrimSpace(authorName), "Local Creator"),
		Description:   cmp.Or(strings.TrimSpace(description), rec.Description),
		Category:      cat,
		Verified4Gate: verified4Gate,
		Payload:       rec.Source,
	}
	if err := SignPackage(priv, &pkg); err != nil {
		return Package{}, err
	}
	rt, err := s.Catalog()
	if err != nil {
		return Package{}, err
	}
	rt.SetLocalAuthorPubKeyHex(pkg.AuthorPubKeyHex)
	return rt.Publish(ctx, PublishRequest{
		ID:              pkg.ID,
		Name:            pkg.Name,
		Kind:            pkg.Kind,
		Version:         pkg.Version,
		AuthorPubKeyHex: pkg.AuthorPubKeyHex,
		AuthorName:      pkg.AuthorName,
		Description:     pkg.Description,
		Category:        pkg.Category,
		Verified4Gate:   pkg.Verified4Gate,
		Payload:         pkg.Payload,
		SignatureHex:    pkg.SignatureHex,
	})
}
