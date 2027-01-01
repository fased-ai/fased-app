package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	hubDirName = "hub"
	hubDBName  = "hub.sqlite"
)

type store struct {
	dir string
	db  *sql.DB
	now func() time.Time
	mu  sync.Mutex
}

func openStore(dataDir string, nowFn func() time.Time) (*store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("hub DataDir required")
	}
	dir := filepath.Join(dataDir, hubDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, hubDBName)
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousFull,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const schemaSQL = `
CREATE TABLE IF NOT EXISTS hub_packages(
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	version TEXT NOT NULL,
	author_pubkey_hex TEXT NOT NULL,
	payload TEXT NOT NULL,
	payload_sha256 TEXT NOT NULL,
	signature_hex TEXT NOT NULL,
	sat_bond_amount INTEGER NOT NULL DEFAULT 0,
	sat_bond_status TEXT NOT NULL DEFAULT 'deferred_wen_hold',
	verified INTEGER NOT NULL DEFAULT 0,
	installed INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS hub_sources(
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	repo TEXT NOT NULL DEFAULT '',
	index_url TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	built_in INTEGER NOT NULL DEFAULT 0,
	last_synced_at INTEGER NOT NULL DEFAULT 0,
	last_status TEXT NOT NULL DEFAULT '',
	last_count INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS hub_package_versions(
	package_id TEXT NOT NULL,
	version TEXT NOT NULL,
	author_pubkey_hex TEXT NOT NULL,
	maintainer_pubkey_hex TEXT NOT NULL DEFAULT '',
	maintainer_signature_hex TEXT NOT NULL DEFAULT '',
	trust_tier TEXT NOT NULL DEFAULT '',
	description TEXT NOT NULL DEFAULT '',
	manifest_json TEXT NOT NULL,
	payload TEXT NOT NULL,
	payload_sha256 TEXT NOT NULL,
	signature_hex TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (package_id, version)
);
CREATE TABLE IF NOT EXISTS hub_meta(
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_hub_packages_created ON hub_packages(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_hub_pkg_versions_created ON hub_package_versions(package_id, created_at DESC);
`
	if _, err := db.ExecContext(ctx, schemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Additive marketplace metadata migrations (safe on existing hub.sqlite files).
	for _, stmt := range []string{
		`ALTER TABLE hub_packages ADD COLUMN author_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hub_packages ADD COLUMN description TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hub_packages ADD COLUMN category TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hub_packages ADD COLUMN price_monthly_usd REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE hub_packages ADD COLUMN price_monthly_fcod REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE hub_packages ADD COLUMN platform_fee_pct INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE hub_packages ADD COLUMN verified_4gate INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE hub_packages ADD COLUMN trust_tier TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hub_packages ADD COLUMN maintainer_pubkey_hex TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hub_packages ADD COLUMN maintainer_signature_hex TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE hub_packages ADD COLUMN source_id TEXT NOT NULL DEFAULT ''`,
	} {
		_, _ = db.ExecContext(ctx, stmt)
	}
	// Upgrade only the former built-in feed. Retain the owner's enabled setting.
	if _, err := db.ExecContext(ctx, `
INSERT INTO hub_sources(id, name, repo, index_url, enabled, built_in)
VALUES(?, ?, ?, ?, 1, 1)
ON CONFLICT(id) DO UPDATE SET index_url=excluded.index_url, last_synced_at=0, last_status='', last_count=0
WHERE built_in=1 AND index_url='https://raw.githubusercontent.com/fased-ai/fased-hub/main/index.json'
`, DefaultGitHubHubSourceID, DefaultGitHubHubName, DefaultGitHubHubRepo, DefaultGitHubHubURL); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	return &store{dir: dir, db: db, now: nowFn}, nil
}

func (s *store) close() error {
	if s.db != nil {
		sqliteutil.UnregisterDB(s.db)
		return s.db.Close()
	}
	return nil
}

func (s *store) savePackage(ctx context.Context, pkg Package) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := ParseSemver(pkg.Version); err != nil {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingAuthor, existingVersion, existingHash, existingTier, existingSourceID, existingMaintPub, existingMaintSig string
	var existingInst int
	err = tx.QueryRowContext(ctx, `
SELECT author_pubkey_hex, version, payload_sha256, trust_tier, source_id, maintainer_pubkey_hex, maintainer_signature_hex, installed
FROM hub_packages WHERE id = ?
`, pkg.ID).Scan(&existingAuthor, &existingVersion, &existingHash, &existingTier, &existingSourceID, &existingMaintPub, &existingMaintSig, &existingInst)
	added := errors.Is(err, sql.ErrNoRows)
	manifestJSON := string(CanonicalManifestBytes(pkg))
	if err == nil {
		if existingTier == TrustTierBuiltin {
			return false, ErrBuiltinImmutable
		}
		if existingSourceID == DefaultGitHubHubSourceID && pkg.SourceID != "" && pkg.SourceID != DefaultGitHubHubSourceID {
			return false, ErrOfficialSourceProtected
		}
		if !strings.EqualFold(strings.TrimSpace(existingAuthor), strings.TrimSpace(pkg.AuthorPubKeyHex)) {
			return false, ErrAuthorMismatch
		}
		cmp, cmpErr := CompareSemver(pkg.Version, existingVersion)
		if cmpErr != nil {
			return false, cmpErr
		}
		if cmp < 0 {
			return false, ErrVersionDowngrade
		}
		if cmp == 0 {
			if !strings.EqualFold(strings.TrimSpace(existingHash), strings.TrimSpace(pkg.PayloadSHA256)) {
				return false, ErrVersionConflict
			}
			var existingManifest string
			if mErr := tx.QueryRowContext(ctx, `SELECT manifest_json FROM hub_package_versions WHERE package_id = ? AND version = ?`, pkg.ID, pkg.Version).Scan(&existingManifest); mErr == nil && strings.TrimSpace(existingManifest) != "" {
				if HashPayload(existingManifest) != HashPayload(manifestJSON) {
					return false, ErrVersionConflict
				}
			}
			// Never strip an existing verified maintainer countersignature on same-semver re-publish.
			if existingMaintSig != "" && pkg.MaintainerSignatureHex == "" {
				pkg.MaintainerPubKeyHex = existingMaintPub
				pkg.MaintainerSignatureHex = existingMaintSig
				if existingTier == TrustTierMaintainerVerified {
					pkg.TrustTier = TrustTierMaintainerVerified
				}
			}
		}
		if existingInst == 1 {
			pkg.Installed = true
		}
		if pkg.SourceID == "" {
			pkg.SourceID = existingSourceID
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}

	ver, inst, v4g := 0, 0, 0
	if pkg.Verified {
		ver = 1
	}
	if pkg.Installed {
		inst = 1
	}
	if pkg.Verified4Gate {
		v4g = 1
	}
	trustTier := strings.TrimSpace(pkg.TrustTier)
	if trustTier == "" {
		trustTier = TrustTierSelfSigned
	}

	_, err = tx.ExecContext(ctx, `
INSERT INTO hub_packages(id, name, kind, version, author_pubkey_hex, author_name, maintainer_pubkey_hex, maintainer_signature_hex, description, category, price_monthly_usd, price_monthly_fcod, platform_fee_pct, verified_4gate, trust_tier, source_id, payload, payload_sha256, signature_hex, sat_bond_amount, sat_bond_status, verified, installed, created_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	name = excluded.name,
	kind = excluded.kind,
	version = excluded.version,
	author_pubkey_hex = excluded.author_pubkey_hex,
	author_name = excluded.author_name,
	maintainer_pubkey_hex = excluded.maintainer_pubkey_hex,
	maintainer_signature_hex = excluded.maintainer_signature_hex,
	description = excluded.description,
	category = excluded.category,
	price_monthly_usd = excluded.price_monthly_usd,
	price_monthly_fcod = excluded.price_monthly_fcod,
	platform_fee_pct = excluded.platform_fee_pct,
	verified_4gate = excluded.verified_4gate,
	trust_tier = excluded.trust_tier,
	source_id = excluded.source_id,
	payload = excluded.payload,
	payload_sha256 = excluded.payload_sha256,
	signature_hex = excluded.signature_hex,
	sat_bond_amount = excluded.sat_bond_amount,
	sat_bond_status = excluded.sat_bond_status,
	verified = excluded.verified,
	installed = MAX(hub_packages.installed, excluded.installed)
`, pkg.ID, pkg.Name, pkg.Kind, pkg.Version, pkg.AuthorPubKeyHex, pkg.AuthorName, pkg.MaintainerPubKeyHex, pkg.MaintainerSignatureHex, pkg.Description, pkg.Category, pkg.PriceMonthlyUSD, pkg.PriceMonthlyFCOD, pkg.PlatformFeePct, v4g, trustTier, pkg.SourceID, pkg.Payload, pkg.PayloadSHA256, pkg.SignatureHex, pkg.SATBond.AmountSAT, pkg.SATBond.Status, ver, inst, pkg.CreatedAt)
	if err != nil {
		return false, err
	}

	_, err = tx.ExecContext(ctx, `
INSERT INTO hub_package_versions(package_id, version, author_pubkey_hex, maintainer_pubkey_hex, maintainer_signature_hex, trust_tier, description, manifest_json, payload, payload_sha256, signature_hex, created_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(package_id, version) DO UPDATE SET
	maintainer_pubkey_hex = excluded.maintainer_pubkey_hex,
	maintainer_signature_hex = excluded.maintainer_signature_hex,
	trust_tier = excluded.trust_tier,
	description = excluded.description,
	manifest_json = excluded.manifest_json
`, pkg.ID, pkg.Version, pkg.AuthorPubKeyHex, pkg.MaintainerPubKeyHex, pkg.MaintainerSignatureHex, trustTier, pkg.Description, manifestJSON, pkg.Payload, pkg.PayloadSHA256, pkg.SignatureHex, pkg.CreatedAt)
	if err != nil {
		return false, err
	}
	// Catalog and version history must describe the same reviewed content.
	// An ignored SQLite write can otherwise commit just half of the upgrade.
	var matched int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM hub_packages p
JOIN hub_package_versions v ON v.package_id=p.id AND v.version=p.version
WHERE p.id=? AND p.version=? AND p.author_pubkey_hex=? AND p.payload_sha256=? AND p.payload=?
AND v.author_pubkey_hex=p.author_pubkey_hex AND v.payload_sha256=p.payload_sha256
AND v.payload=p.payload AND v.manifest_json=?`,
		pkg.ID, pkg.Version, pkg.AuthorPubKeyHex, pkg.PayloadSHA256, pkg.Payload, manifestJSON).Scan(&matched)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrVersionConflict
	}
	if err != nil {
		return false, err
	}
	return added, tx.Commit()
}

func (s *store) listPackages(ctx context.Context) ([]Package, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, kind, version, author_pubkey_hex, author_name, maintainer_pubkey_hex, maintainer_signature_hex, description, category, price_monthly_usd, price_monthly_fcod, platform_fee_pct, verified_4gate, trust_tier, source_id, payload, payload_sha256, signature_hex, sat_bond_amount, sat_bond_status, verified, installed, created_at
FROM hub_packages ORDER BY created_at DESC, id ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Package{}
	for rows.Next() {
		var p Package
		var ver, inst, v4g int
		if err := rows.Scan(&p.ID, &p.Name, &p.Kind, &p.Version, &p.AuthorPubKeyHex, &p.AuthorName, &p.MaintainerPubKeyHex, &p.MaintainerSignatureHex, &p.Description, &p.Category, &p.PriceMonthlyUSD, &p.PriceMonthlyFCOD, &p.PlatformFeePct, &v4g, &p.TrustTier, &p.SourceID, &p.Payload, &p.PayloadSHA256, &p.SignatureHex, &p.SATBond.AmountSAT, &p.SATBond.Status, &ver, &inst, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.Verified = ver == 1
		p.Installed = inst == 1
		p.Verified4Gate = v4g == 1
		if strings.TrimSpace(p.TrustTier) == "" {
			p.TrustTier = TrustTierSelfSigned
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *store) getPackage(ctx context.Context, id string) (Package, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p Package
	var ver, inst, v4g int
	err := s.db.QueryRowContext(ctx, `
SELECT id, name, kind, version, author_pubkey_hex, author_name, maintainer_pubkey_hex, maintainer_signature_hex, description, category, price_monthly_usd, price_monthly_fcod, platform_fee_pct, verified_4gate, trust_tier, source_id, payload, payload_sha256, signature_hex, sat_bond_amount, sat_bond_status, verified, installed, created_at
FROM hub_packages WHERE id = ?
`, id).Scan(&p.ID, &p.Name, &p.Kind, &p.Version, &p.AuthorPubKeyHex, &p.AuthorName, &p.MaintainerPubKeyHex, &p.MaintainerSignatureHex, &p.Description, &p.Category, &p.PriceMonthlyUSD, &p.PriceMonthlyFCOD, &p.PlatformFeePct, &v4g, &p.TrustTier, &p.SourceID, &p.Payload, &p.PayloadSHA256, &p.SignatureHex, &p.SATBond.AmountSAT, &p.SATBond.Status, &ver, &inst, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Package{}, ErrPackageNotFound
	}
	if err != nil {
		return Package{}, err
	}
	p.Verified = ver == 1
	p.Installed = inst == 1
	p.Verified4Gate = v4g == 1
	if strings.TrimSpace(p.TrustTier) == "" {
		p.TrustTier = TrustTierSelfSigned
	}
	return p, nil
}

func (s *store) listVersions(ctx context.Context, pkgID string) ([]PackageVersion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `
SELECT package_id, version, author_pubkey_hex, maintainer_pubkey_hex, maintainer_signature_hex, trust_tier, description, payload_sha256, signature_hex, created_at
FROM hub_package_versions WHERE package_id = ?
`, pkgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PackageVersion{}
	for rows.Next() {
		var v PackageVersion
		if err := rows.Scan(&v.PackageID, &v.Version, &v.AuthorPubKeyHex, &v.MaintainerPubKeyHex, &v.MaintainerSignatureHex, &v.TrustTier, &v.Description, &v.PayloadSHA256, &v.SignatureHex, &v.CreatedAt); err != nil {
			return nil, err
		}
		if strings.TrimSpace(v.TrustTier) == "" {
			v.TrustTier = TrustTierSelfSigned
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		cmp, err := CompareSemver(out[i].Version, out[j].Version)
		if err == nil && cmp != 0 {
			return cmp > 0
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out, nil
}

func (s *store) getVersion(ctx context.Context, pkgID, version string) (Package, error) {
	base, err := s.getPackage(ctx, pkgID)
	if err != nil {
		return Package{}, err
	}
	cleanVer := strings.TrimSpace(version)
	if cleanVer == "" || cleanVer == base.Version {
		return base, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var ver Package
	ver = base
	err = s.db.QueryRowContext(ctx, `
SELECT version, author_pubkey_hex, maintainer_pubkey_hex, maintainer_signature_hex, trust_tier, description, payload, payload_sha256, signature_hex, created_at
FROM hub_package_versions WHERE package_id = ? AND version = ?
`, pkgID, cleanVer).Scan(&ver.Version, &ver.AuthorPubKeyHex, &ver.MaintainerPubKeyHex, &ver.MaintainerSignatureHex, &ver.TrustTier, &ver.Description, &ver.Payload, &ver.PayloadSHA256, &ver.SignatureHex, &ver.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Package{}, ErrPackageNotFound
	}
	if err != nil {
		return Package{}, err
	}
	if strings.TrimSpace(ver.TrustTier) == "" {
		ver.TrustTier = TrustTierSelfSigned
	}
	return ver, nil
}

func (s *store) markInstalled(ctx context.Context, pkg Package) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE hub_packages SET installed = 1
WHERE id = ? AND version = ? AND author_pubkey_hex = ? AND payload_sha256 = ?`,
		pkg.ID, pkg.Version, pkg.AuthorPubKeyHex, pkg.PayloadSHA256)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrInstallHashMismatch
	}
	return nil
}

func (s *store) listSources(ctx context.Context) ([]Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, repo, index_url, enabled, built_in, last_synced_at, last_status, last_count
FROM hub_sources ORDER BY built_in DESC, id ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Source{}
	for rows.Next() {
		var src Source
		var en, bi int
		if err := rows.Scan(&src.ID, &src.Name, &src.Repo, &src.IndexURL, &en, &bi, &src.LastSyncedAt, &src.LastStatus, &src.LastCount); err != nil {
			return nil, err
		}
		src.Enabled = en == 1
		src.BuiltIn = bi == 1
		out = append(out, src)
	}
	return out, rows.Err()
}

func (s *store) upsertSource(ctx context.Context, src Source) (Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var existingBuiltIn int
	var existingName, existingRepo, existingURL string
	exists := false
	err := s.db.QueryRowContext(ctx, `SELECT built_in, name, repo, index_url FROM hub_sources WHERE id = ?`, src.ID).Scan(&existingBuiltIn, &existingName, &existingRepo, &existingURL)
	if err == nil {
		exists = true
		src.BuiltIn = existingBuiltIn == 1
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Source{}, err
	}
	if exists && src.BuiltIn {
		// Built-in official Hub source may only toggle enabled; never redirect URL or repo.
		if (src.IndexURL != "" && !strings.EqualFold(strings.TrimSpace(src.IndexURL), strings.TrimSpace(existingURL))) ||
			(src.Repo != "" && !strings.EqualFold(strings.TrimSpace(src.Repo), strings.TrimSpace(existingRepo))) {
			return Source{}, ErrBuiltInSourceLocked
		}
		en := 0
		if src.Enabled {
			en = 1
		}
		if _, err = s.db.ExecContext(ctx, `UPDATE hub_sources SET enabled = ? WHERE id = ?`, en, src.ID); err != nil {
			return Source{}, err
		}
	} else {
		if !exists {
			var customCount int
			if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM hub_sources WHERE built_in = 0`).Scan(&customCount); err != nil {
				return Source{}, err
			}
			if customCount >= MaxCustomHubSources {
				return Source{}, ErrSourceLimitReached
			}
		}
		en := 0
		if src.Enabled {
			en = 1
		}
		_, err = s.db.ExecContext(ctx, `
INSERT INTO hub_sources(id, name, repo, index_url, enabled, built_in)
VALUES(?, ?, ?, ?, ?, 0)
ON CONFLICT(id) DO UPDATE SET
	name = excluded.name,
	repo = excluded.repo,
	index_url = excluded.index_url,
	enabled = excluded.enabled
`, src.ID, src.Name, src.Repo, src.IndexURL, en)
		if err != nil {
			return Source{}, err
		}
	}
	var out Source
	var outEn, outBi int
	if err := s.db.QueryRowContext(ctx, `
SELECT id, name, repo, index_url, enabled, built_in, last_synced_at, last_status, last_count
FROM hub_sources WHERE id = ?
`, src.ID).Scan(&out.ID, &out.Name, &out.Repo, &out.IndexURL, &outEn, &outBi, &out.LastSyncedAt, &out.LastStatus, &out.LastCount); err != nil {
		return Source{}, err
	}
	out.Enabled = outEn == 1
	out.BuiltIn = outBi == 1
	return out, nil
}

type persistedMaintainerState struct {
	Epoch          int64    `json:"epoch"`
	ActivePubKeys  []string `json:"activePubKeys"`
	RevokedPubKeys []string `json:"revokedPubKeys"`
}

func (s *store) loadMaintainerState(ctx context.Context) (persistedMaintainerState, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM hub_meta WHERE key = 'maintainer_state'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return persistedMaintainerState{}, false, nil
	}
	if err != nil {
		return persistedMaintainerState{}, false, err
	}
	var st persistedMaintainerState
	if uErr := json.Unmarshal([]byte(raw), &st); uErr != nil {
		return persistedMaintainerState{}, false, uErr
	}
	return st, true, nil
}

func (s *store) saveMaintainerState(ctx context.Context, st persistedMaintainerState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO hub_meta(key, value) VALUES('maintainer_state', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value
`, string(raw))
	return err
}

func (s *store) deleteSource(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var builtIn int
	err := s.db.QueryRowContext(ctx, `SELECT built_in FROM hub_sources WHERE id = ?`, id).Scan(&builtIn)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPackageNotFound
	}
	if err != nil {
		return err
	}
	if builtIn == 1 {
		return errors.New("built-in official hub source cannot be deleted")
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM hub_sources WHERE id = ? AND built_in = 0`, id)
	return err
}

func (s *store) recordSourceSync(ctx context.Context, id string, syncedAt int64, status string, count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.db.ExecContext(ctx, `
UPDATE hub_sources SET last_synced_at = ?, last_status = ?, last_count = ? WHERE id = ?
`, syncedAt, status, count, id)
}
