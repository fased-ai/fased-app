package hub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Config parameterizes the Stage 6 Community Hub service.
type Config struct {
	DataDir              string
	FixtureMode          bool
	Now                  func() time.Time
	MaintainerPubKeys    []string
	LocalAuthorPubKeyHex string
}

// Service manages signed Community Hub package verification, storage, and installation.
type Service struct {
	store             *store
	fixtureMode       bool
	now               func() time.Time
	mu                sync.RWMutex
	maintainerPubKeys []string
	revokedKeys       []string
	maintainerEpoch   int64
	localAuthorPubHex string
}

// NewService opens <dataDir>/hub/hub.sqlite and seeds verified fixture packages when empty in FixtureMode.
func NewService(cfg Config) (*Service, error) {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	st, err := openStore(cfg.DataDir, nowFn)
	if err != nil {
		return nil, err
	}
	keys := OfficialMaintainerPubKeysCopy()
	for _, k := range cfg.MaintainerPubKeys {
		if trimmed := strings.ToLower(strings.TrimSpace(k)); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	svc := &Service{
		store:             st,
		fixtureMode:       cfg.FixtureMode,
		now:               nowFn,
		maintainerPubKeys: keys,
		localAuthorPubHex: strings.ToLower(strings.TrimSpace(cfg.LocalAuthorPubKeyHex)),
	}
	if persisted, ok, lErr := st.loadMaintainerState(context.Background()); lErr == nil && ok {
		svc.maintainerEpoch = persisted.Epoch
		svc.revokedKeys = persisted.RevokedPubKeys
		if len(persisted.ActivePubKeys) > 0 {
			merged := append([]string(nil), persisted.ActivePubKeys...)
			for _, k := range cfg.MaintainerPubKeys {
				if trimmed := strings.ToLower(strings.TrimSpace(k)); trimmed != "" && !isPinnedPubKey(trimmed, persisted.RevokedPubKeys) {
					merged = append(merged, trimmed)
				}
			}
			svc.maintainerPubKeys = merged
		}
	}
	if cfg.FixtureMode {
		if err := svc.seedDefaultPackages(context.Background()); err != nil {
			_ = st.close()
			return nil, err
		}
	}
	return svc, nil
}

// SetLocalAuthorPubKeyHex registers this node's own Hub author public key so locally validated
// self-exported packages retain their QuantLab Verified4Gate status.
func (s *Service) SetLocalAuthorPubKeyHex(pubHex string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.localAuthorPubHex = strings.ToLower(strings.TrimSpace(pubHex))
	s.mu.Unlock()
}

func (s *Service) effectiveMaintainerKeys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.maintainerPubKeys))
	for _, k := range s.maintainerPubKeys {
		if !isPinnedPubKey(k, s.revokedKeys) {
			out = append(out, k)
		}
	}
	return out
}

func (s *Service) applyDynamicTrust(pkg *Package) {
	if pkg == nil {
		return
	}
	isBuiltin := pkg.TrustTier == TrustTierBuiltin
	keys := s.effectiveMaintainerKeys()
	pkg.TrustTier = ResolveTrustTier(*pkg, keys, isBuiltin)
	s.mu.RLock()
	localPub := s.localAuthorPubHex
	s.mu.RUnlock()
	if pkg.TrustTier != TrustTierBuiltin && pkg.TrustTier != TrustTierMaintainerVerified {
		if localPub == "" || !strings.EqualFold(strings.TrimSpace(pkg.AuthorPubKeyHex), localPub) {
			pkg.Verified4Gate = false
		}
	}
}

// ApplySignedMaintainers verifies and persists a 2-of-N signed maintainer rotation/revocation manifest.
func (s *Service) ApplySignedMaintainers(ctx context.Context, doc SignedMaintainersManifest, trustedRootKeys []string) error {
	if s == nil || s.store == nil {
		return errors.New("hub service closed")
	}
	s.mu.Lock()
	minEpoch := s.maintainerEpoch
	s.mu.Unlock()

	active, revoked, err := VerifySignedMaintainersManifest(doc, trustedRootKeys, minEpoch, s.now().UTC().Unix())
	if err != nil {
		return err
	}
	if err := s.store.saveMaintainerState(ctx, persistedMaintainerState{
		Epoch:          doc.Epoch,
		ActivePubKeys:  active,
		RevokedPubKeys: revoked,
	}); err != nil {
		return err
	}
	s.mu.Lock()
	s.maintainerEpoch = doc.Epoch
	s.maintainerPubKeys = active
	s.revokedKeys = revoked
	s.mu.Unlock()
	return nil
}

// Close releases the Hub SQLite connection.
func (s *Service) Close() error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.close()
}

func generateEphemeralBuiltinKey() (ed25519.PrivateKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	return priv, err
}

func (s *Service) seedDefaultPackages(ctx context.Context) error {
	existing, err := s.store.listPackages(ctx)
	if err != nil {
		return err
	}
	existingIDs := make(map[string]bool, len(existing))
	for _, p := range existing {
		existingIDs[p.ID] = true
	}
	priv, err := generateEphemeralBuiltinKey()
	if err != nil {
		return err
	}
	nowUnix := s.now().UTC().Unix()
	samples := []Package{
		{
			ID:            "hub-momentum-rsi",
			Name:          "Momentum RSI Filter",
			Kind:          KindFasedScript,
			Version:       "1.0.0",
			AuthorName:    "Fased Community",
			Description:   "EMA 12 + RSI 14 momentum crossover filter verified by FasedScript AST sandbox.",
			Category:      "trading",
			Verified4Gate: true,
			Payload: `const fast = ema(close, 12);
const r = rsi(close, 14);
const bull = crossunder(r, 32) || (close > fast && r > 52);
signal("long", bull);`,
			SATBond: SATBondMetadata{
				AmountSAT: 250,
				Status:    StatusDeferredWEN,
			},
			CreatedAt: nowUnix - 60,
		},
		{
			ID:          "hub-macro-watchlist",
			Name:        "Stage 5 Multi-Asset Watchlist",
			Kind:        KindWatchlistPack,
			Version:     "1.0.0",
			AuthorName:  "Fased Community",
			Description: "Cross-venue BTC/ETH/SOL + SPY/NVDA watchlist across Hyperliquid, Binance, OKX, and Alpaca.",
			Category:    "news",
			Payload:     `{"venues":["hyperliquid","binance","okx","alpaca"],"symbols":["BTC","ETH","SOL","SPY","NVDA"]}`,
			SATBond:     SATBondMetadata{AmountSAT: 100, Status: StatusDeferredWEN},
			CreatedAt:   nowUnix - 120,
		},
		{
			ID:            "hub-btc-catalyst-flow",
			Name:          "BTC Catalyst Self-Learning Flow",
			Kind:          KindTaskFlow,
			Version:       "1.0.0",
			AuthorName:    "Fased Quant",
			Description:   "5-node visual DAG combining WorldIntel catalysts, Hyperliquid BTC candles, AI Governor, and 4-Gate reflection.",
			Category:      "trading",
			Verified4Gate: true,
			Payload:       `{"name":"BTC Catalyst Self-Learning Flow","goalDomain":"trading","goalObjective":"Evaluate urgent macro catalysts against Hyperliquid BTC 15m trend and validate revisions via 4-Gate.","scheduleKind":"interval","intervalSec":300,"execMode":"hybrid","venue":"hyperliquid","symbol":"BTC","workflowGraph":{"version":1,"nodes":[{"id":"trigger","kind":"trigger","subtype":"interval","label":"5m Trigger","x":40,"y":60},{"id":"data","kind":"data","subtype":"world_intel","label":"WorldIntel Feed","x":360,"y":60},{"id":"cond","kind":"condition","subtype":"threshold","label":"Urgency >= 70%","x":680,"y":60,"config":{"minUrgency":0.7}},{"id":"gov","kind":"ai_governor","subtype":"llm_eval","label":"AI Governor","x":1000,"y":60},{"id":"reflect","kind":"reflect","subtype":"reflect_4gate","label":"4-Gate Self-Learn","x":1320,"y":60}],"edges":[{"id":"e1","source":"trigger","target":"data","condition":"always"},{"id":"e2","source":"data","target":"cond","condition":"on_success"},{"id":"e3","source":"cond","target":"gov","condition":"on_signal"},{"id":"e4","source":"gov","target":"reflect","condition":"on_success"}],"viewport":{"x":0,"y":0,"zoom":1}}}`,
			SATBond:       SATBondMetadata{AmountSAT: 500, Status: StatusDeferredWEN},
			CreatedAt:     nowUnix - 180,
		},
		{
			ID:            "hub-wen-adaptive-curve",
			Name:          "WEN Adaptive 5-Range Curve",
			Kind:          KindWENCurve,
			Version:       "1.0.0",
			AuthorName:    "WEN Miners Guild",
			Description:   "Balanced 5-range WEN mining distribution (12/22/32/22/12) tuned for 10m BTC volatility regimes.",
			Category:      "mining",
			Verified4Gate: true,
			Payload:       `{"name":"WEN Adaptive 5-Range Curve","preset":"wide","weights":[12,22,32,22,12],"regime":"balanced-10m"}`,
			SATBond:       SATBondMetadata{AmountSAT: 300, Status: StatusDeferredWEN},
			CreatedAt:     nowUnix - 240,
		},
		{
			ID:            "hub-vwap-sigma-bands",
			Name:          "VWAP Sigma Volatility Bands",
			Kind:          KindFasedScript,
			Version:       "1.0.0",
			AuthorName:    "Fased Indicators",
			Description:   "Session VWAP with +/-1.5 sigma volatility envelopes verified by FasedScript AST.",
			Category:      "indicator",
			Verified4Gate: true,
			Payload: `const period = input("period", 20, 10, 40, 5);
const mult = input("mult", 1.5, 1.0, 2.5, 0.5);
const basis = vwap();
const dev = stddev(close, period);
plot("VWAP Basis", basis, "accent", "overlay");
plot("Upper Band", basis + mult * dev, "ok", "overlay");
plot("Lower Band", basis - mult * dev, "danger", "overlay");`,
			SATBond:   SATBondMetadata{AmountSAT: 150, Status: StatusDeferredWEN},
			CreatedAt: nowUnix - 300,
		},
		{
			ID:            "hub-hl-breakout-flow",
			Name:          "Hyperliquid Breakout Workflow",
			Kind:          KindTaskFlow,
			Version:       "1.0.0",
			AuthorName:    "Fased Quant",
			Description:   "Hyperliquid breakout automation flow with market feed, condition gate, AI Governor, and 4-Gate reflection.",
			Category:      "trading",
			Verified4Gate: true,
			Payload:       `{"name":"Hyperliquid Breakout Workflow","goalDomain":"trading","goalObjective":"Track Hyperliquid BTC 15m breakout triggers, run AI Governor risk review, and validate revisions via 4-Gate.","scheduleKind":"interval","intervalSec":300,"execMode":"hybrid","venue":"hyperliquid","symbol":"BTC","workflowGraph":{"version":1,"nodes":[{"id":"trigger","kind":"trigger","subtype":"interval","label":"5m Trigger","x":40,"y":60},{"id":"data","kind":"data","subtype":"market_candles","label":"HL BTC 15m","x":360,"y":60},{"id":"cond","kind":"condition","subtype":"threshold","label":"Breakout Signal","x":680,"y":60},{"id":"gov","kind":"ai_governor","subtype":"llm_eval","label":"AI Governor","x":1000,"y":60},{"id":"reflect","kind":"reflect","subtype":"reflect_4gate","label":"4-Gate Reflect","x":1320,"y":60}],"edges":[{"id":"e1","source":"trigger","target":"data","condition":"always"},{"id":"e2","source":"data","target":"cond","condition":"on_success"},{"id":"e3","source":"cond","target":"gov","condition":"on_signal"},{"id":"e4","source":"gov","target":"reflect","condition":"on_success"}],"viewport":{"x":0,"y":0,"zoom":1}}}`,
			SATBond:       SATBondMetadata{AmountSAT: 400, Status: StatusDeferredWEN},
			CreatedAt:     nowUnix - 360,
		},
	}
	for i := range samples {
		if existingIDs[samples[i].ID] {
			continue
		}
		if err := SignPackage(priv, &samples[i]); err != nil {
			return err
		}
		if err := VerifyPackage(&samples[i]); err != nil {
			return err
		}
		samples[i].TrustTier = TrustTierBuiltin
		if err := s.store.savePackage(ctx, samples[i]); err != nil {
			return err
		}
	}
	return nil
}

// List returns Community Hub packages along with the WEN SAT hold metadata.
// Trust tiers and Verified4Gate claims are recomputed dynamically on every read.
func (s *Service) List(ctx context.Context) (ListView, error) {
	if s == nil || s.store == nil {
		return ListView{}, errors.New("hub service closed")
	}
	pkgs, err := s.store.listPackages(ctx)
	if err != nil {
		return ListView{}, err
	}
	for i := range pkgs {
		s.applyDynamicTrust(&pkgs[i])
	}
	return ListView{
		WENHeld:     true,
		SATStatus:   StatusDeferredWEN,
		Packages:    pkgs,
		FixtureMode: s.fixtureMode,
	}, nil
}

// Publish verifies the Ed25519 v3 signature, size limit, and (for fasedscript) AST compilation
// before persisting a package into hub.sqlite.
func (s *Service) Publish(ctx context.Context, req PublishRequest) (Package, error) {
	if s == nil || s.store == nil {
		return Package{}, errors.New("hub service closed")
	}
	pkg := Package{
		ID:                     req.ID,
		Name:                   req.Name,
		Kind:                   req.Kind,
		Version:                req.Version,
		AuthorPubKeyHex:        req.AuthorPubKeyHex,
		AuthorName:             req.AuthorName,
		MaintainerPubKeyHex:    req.MaintainerPubKeyHex,
		MaintainerSignatureHex: req.MaintainerSignatureHex,
		Description:            req.Description,
		Category:               req.Category,
		PriceMonthlyUSD:        req.PriceMonthlyUSD,
		PriceMonthlyFCOD:       req.PriceMonthlyFCOD,
		PlatformFeePct:         req.PlatformFeePct,
		Verified4Gate:          req.Verified4Gate,
		SourceID:               strings.ToLower(strings.TrimSpace(req.SourceID)),
		Payload:                req.Payload,
		SignatureHex:           req.SignatureHex,
		SATBond: SATBondMetadata{
			AmountSAT: req.AmountSAT,
			Status:    StatusDeferredWEN,
		},
		CreatedAt: s.now().UTC().Unix(),
	}
	if err := VerifyPackageStrictV3(&pkg); err != nil {
		return Package{}, err
	}
	keys := s.effectiveMaintainerKeys()
	if _, err := VerifyMaintainerApproval(&pkg, keys); err != nil {
		return Package{}, err
	}
	pkg.TrustTier = ResolveTrustTier(pkg, keys, false)
	// Never permit external Publish or remote sync to overwrite a TrustTierBuiltin package.
	if existing, gErr := s.store.getPackage(ctx, pkg.ID); gErr == nil {
		if existing.TrustTier == TrustTierBuiltin {
			return Package{}, ErrBuiltinImmutable
		}
		if existing.SourceID == DefaultGitHubHubSourceID && pkg.SourceID != "" && pkg.SourceID != DefaultGitHubHubSourceID {
			return Package{}, ErrOfficialSourceProtected
		}
		if !strings.EqualFold(existing.AuthorPubKeyHex, pkg.AuthorPubKeyHex) {
			return Package{}, fmt.Errorf("%w (hub TOFU violation)", ErrAuthorMismatch)
		}
	}
	if err := s.store.savePackage(ctx, pkg); err != nil {
		return Package{}, err
	}
	saved, err := s.store.getPackage(ctx, pkg.ID)
	if err != nil {
		return Package{}, err
	}
	s.applyDynamicTrust(&saved)
	return saved, nil
}

// GetVerified fetches and re-verifies a stored package's signature and AST without marking it installed.
func (s *Service) GetVerified(ctx context.Context, packageID string) (Package, error) {
	if s == nil || s.store == nil {
		return Package{}, errors.New("hub service closed")
	}
	cleanID := strings.ToLower(strings.TrimSpace(packageID))
	pkg, err := s.store.getPackage(ctx, cleanID)
	if err != nil {
		return Package{}, err
	}
	if err := VerifyPackage(&pkg); err != nil {
		return Package{}, err
	}
	if _, err := VerifyMaintainerApproval(&pkg, s.effectiveMaintainerKeys()); err != nil {
		return Package{}, err
	}
	s.applyDynamicTrust(&pkg)
	return pkg, nil
}

// Install re-verifies signature and AST integrity of a stored package before marking it installed.
func (s *Service) Install(ctx context.Context, packageID string) (Package, error) {
	if s == nil || s.store == nil {
		return Package{}, errors.New("hub service closed")
	}
	cleanID := strings.ToLower(strings.TrimSpace(packageID))
	pkg, err := s.store.getPackage(ctx, cleanID)
	if err != nil {
		return Package{}, err
	}
	if err := VerifyPackage(&pkg); err != nil {
		return Package{}, err
	}
	if _, err := VerifyMaintainerApproval(&pkg, s.effectiveMaintainerKeys()); err != nil {
		return Package{}, err
	}
	s.applyDynamicTrust(&pkg)
	if err := s.store.markInstalled(ctx, cleanID); err != nil {
		return Package{}, err
	}
	pkg.Installed = true
	return pkg, nil
}

// ListVersions returns all stored semver revisions for a Hub package, newest first.
func (s *Service) ListVersions(ctx context.Context, packageID string) ([]PackageVersion, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("hub service closed")
	}
	cleanID := strings.ToLower(strings.TrimSpace(packageID))
	if cleanID == "" {
		return nil, errors.New("package id required")
	}
	return s.store.listVersions(ctx, cleanID)
}

// GetVersion fetches and verifies a specific (or latest when version=="") revision of a Hub package.
func (s *Service) GetVersion(ctx context.Context, packageID, version string) (Package, error) {
	if s == nil || s.store == nil {
		return Package{}, errors.New("hub service closed")
	}
	cleanID := strings.ToLower(strings.TrimSpace(packageID))
	pkg, err := s.store.getVersion(ctx, cleanID, version)
	if err != nil {
		return Package{}, err
	}
	if err := VerifyPackage(&pkg); err != nil {
		return Package{}, err
	}
	if _, err := VerifyMaintainerApproval(&pkg, s.effectiveMaintainerKeys()); err != nil {
		return Package{}, err
	}
	s.applyDynamicTrust(&pkg)
	return pkg, nil
}

// ListSources returns configured GitHub/HTTPS Community Hub package registries.
func (s *Service) ListSources(ctx context.Context) ([]Source, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("hub service closed")
	}
	return s.store.listSources(ctx)
}

// UpsertSource validates and saves or toggles a GitHub/HTTPS Community Hub registry.
func (s *Service) UpsertSource(ctx context.Context, id, name, rawSource string, enabled bool, allowLoopback bool) (Source, error) {
	if s == nil || s.store == nil {
		return Source{}, errors.New("hub service closed")
	}
	repo, indexURL, err := NormalizeHubSourceURL(rawSource, allowLoopback)
	if err != nil {
		return Source{}, err
	}
	cleanID := slugifySourceID(strings.TrimSpace(id))
	if strings.TrimSpace(id) == "" {
		cleanID = slugifySourceID(repo + "-" + indexURL)
		if repo != "" {
			cleanID = slugifySourceID(strings.ReplaceAll(repo, "/", "-"))
		}
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = repo
	}
	if cleanName == "" {
		cleanName = indexURL
	}
	if len(cleanName) > 80 {
		cleanName = cleanName[:80]
	}
	return s.store.upsertSource(ctx, Source{
		ID:       cleanID,
		Name:     cleanName,
		Repo:     repo,
		IndexURL: indexURL,
		Enabled:  enabled,
	})
}

// DeleteSource deletes a custom Hub registry (built-in official source cannot be removed).
func (s *Service) DeleteSource(ctx context.Context, id string) error {
	if s == nil || s.store == nil {
		return errors.New("hub service closed")
	}
	cleanID := strings.ToLower(strings.TrimSpace(id))
	if cleanID == "" {
		return errors.New("source id required")
	}
	return s.store.deleteSource(ctx, cleanID)
}

// RecordSourceSync persists the last sync timestamp, outcome status, and imported package count.
func (s *Service) RecordSourceSync(ctx context.Context, id, status string, count int) {
	if s == nil || s.store == nil || strings.TrimSpace(id) == "" {
		return
	}
	s.store.recordSourceSync(ctx, strings.ToLower(strings.TrimSpace(id)), s.now().UTC().Unix(), strings.TrimSpace(status), count)
}
