package core

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

const (
	backupStatusMetaKey = "backup_status_json"
	backupStaleMaxAge   = 30 * 24 * time.Hour
)

// BackupMetaRecord persists the last verified backup metadata inside core.sqlite.
type BackupMetaRecord struct {
	LastBackupAt      int64  `json:"lastBackupAt"`
	Mode              string `json:"mode"`
	CustodyIncluded   bool   `json:"custodyIncluded"`
	VaultKeysExcluded bool   `json:"vaultKeysExcluded,omitempty"`
	WalletCount       int    `json:"walletCount"`
	Version           string `json:"version"`
}

// BackupStatusView is returned by GET /api/v1/system/backup/status.
type BackupStatusView struct {
	LastBackupAt        int64  `json:"lastBackupAt,omitempty"`
	LastBackupMode      string `json:"lastBackupMode,omitempty"`
	LastBackupCustody   bool   `json:"lastBackupCustody"`
	LastBackupVersion   string `json:"lastBackupVersion,omitempty"`
	LastWalletCount     int    `json:"lastWalletCount"`
	CurrentWalletCount  int    `json:"currentWalletCount"`
	WalletsCreatedSince int    `json:"walletsCreatedSince"`
	StaleWarning        bool   `json:"staleWarning"`
	StaleReason         string `json:"staleReason,omitempty"`
	EstimatedBytes      int64  `json:"estimatedBytes"`
	MarketDataBytes     int64  `json:"marketDataBytes"`
	CustodyAvailable    bool   `json:"custodyAvailable"`
	CustodyLocked       bool   `json:"custodyLocked"`
	PasskeyEnabled      bool   `json:"passkeyEnabled"`
}

// FullBackupOptions configures an encrypted fased-backup/2 archive stream.
type FullBackupOptions struct {
	Passphrase        string `json:"passphrase"`
	IncludeCustody    bool   `json:"includeCustody"`
	ExcludeVaultKeys  bool   `json:"excludeVaultKeys,omitempty"`
	IncludeMarketData bool   `json:"includeMarketData,omitempty"`
}

// BackupVerifyResult summarizes a verified .fasedbackup archive before restore.
type BackupVerifyResult struct {
	Valid              bool                `json:"valid"`
	Format             string              `json:"format"`
	Version            string              `json:"version"`
	CreatedAt          int64               `json:"createdAt"`
	Mode               string              `json:"mode"`
	FileCount          int                 `json:"fileCount"`
	DatabaseCount      int                 `json:"databaseCount"`
	AppDEKCount        int                 `json:"appDekCount"`
	CustodyIncluded    bool                `json:"custodyIncluded"`
	VaultKeysExcluded  bool                `json:"vaultKeysExcluded,omitempty"`
	MarketDataIncluded bool                `json:"marketDataIncluded,omitempty"`
	HasAIVault         bool                `json:"hasAiVault"`
	CustodyMeta        *backup.CustodyMeta `json:"custodyMeta,omitempty"`
	Warnings           []string            `json:"warnings,omitempty"`
	Files              []string            `json:"files,omitempty"`
}

// BackupRestoreResult summarizes a completed live restore.
type BackupRestoreResult struct {
	Restored        bool                `json:"restored"`
	Format          string              `json:"format"`
	Version         string              `json:"version"`
	FileCount       int                 `json:"fileCount"`
	AppDEKsResealed int                 `json:"appDeksResealed"`
	CustodyRestored bool                `json:"custodyRestored"`
	CustodyMeta     *backup.CustodyMeta `json:"custodyMeta,omitempty"`
	ReloadRequired  bool                `json:"reloadRequired"`
}

// IsAllowedBackupStatePath reports whether relPath is an allowed state file inside backups.
func IsAllowedBackupStatePath(relPath string) bool {
	return IsSQLiteStateRelPath(relPath) ||
		backup.IsAllowedStateJSONPath(relPath)
}

func IsSQLiteStateRelPath(relPath string) bool {
	return relPath == "core.sqlite" ||
		relPath == "agents.sqlite" ||
		relPath == backup.CustodyArchiveEntry ||
		IsAllowedOptionalStateSQLitePath(relPath)
}

// PreparePortableKeybag binds the staged credential file to its updated
// manifest digest for both HTTP and offline backups.
func PreparePortableKeybag(ctx context.Context, dataDir, stageDir, instanceID string, src providersecrets.Source, files backup.Inventory) (backup.PortableKeybag, error) {
	deks, err := collectPortableAppDEKs(ctx, dataDir, src)
	if err != nil {
		return backup.PortableKeybag{}, err
	}
	bag := backup.PortableKeybag{Version: 2, AppDEKs: deks}
	if _, ok := files["ai-credentials.json"]; ok && instanceID != "" {
		if err := providers.NormalizeStagedAIVaultForPortableBackup(ctx, dataDir, stageDir, instanceID, src, deks); err != nil {
			bag.Clear()
			return backup.PortableKeybag{}, fmt.Errorf("normalize staged ai vault: %w", err)
		}
		if err := files.Record(stageDir, "ai-credentials.json"); err != nil {
			bag.Clear()
			return backup.PortableKeybag{}, err
		}
	}
	return bag, nil
}

// collectPortableAppDEKs unwraps all existing application DEK files under dataDir into raw 32-byte
// keys for inclusion inside a passphrase-encrypted keybag.enc. Callers MUST clear every value.
func collectPortableAppDEKs(ctx context.Context, dataDir string, src providersecrets.Source) (map[string][]byte, error) {
	if src == nil {
		src = providersecrets.Native{}
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	deks := make(map[string][]byte)
	bag := backup.PortableKeybag{AppDEKs: deks}
	for _, spec := range backup.AppDEKSpecs {
		keyPath := filepath.Join(absDir, filepath.FromSlash(spec.RelPath))
		var legacyOpen providersecrets.LegacyKeyOpener
		switch spec.RelPath {
		case "data-plugins.key.sealed":
			legacyOpen = openLegacyDataPluginsSealedKey(absDir)
		case "cex/cex.key":
			legacyOpen = legacyArchiveReader("fased-cex-master-key", "fased-cex-master-v1")
		case "swarm/swarm.key":
			legacyOpen = legacyArchiveReader("fased-swarm-seed-key", "fased-swarm-seed-v1")
		case "hub/author.key":
			legacyOpen = func(_ context.Context, _ providersecrets.Source, raw []byte) ([]byte, error) {
				trimmed := strings.TrimSpace(string(raw))
				if len(trimmed) == 64 {
					if seed, hErr := hex.DecodeString(trimmed); hErr == nil && len(seed) == 32 {
						return seed, nil
					}
				}
				return nil, errors.New("unrecognized legacy hub author key")
			}
		}

		plain, _, err := providersecrets.LoadExistingSealedKeyWithLegacy(ctx, src, keyPath, spec.Purpose, legacyOpen)
		if errors.Is(err, os.ErrNotExist) {
			// Legacy plaintext fallback for pre-migration data-plugins.key.
			if spec.RelPath == "data-plugins.key.sealed" {
				legacyPlainPath := filepath.Join(absDir, "data-plugins.key")
				if raw, rErr := os.ReadFile(legacyPlainPath); rErr == nil {
					if len(raw) == 32 {
						deks[spec.RelPath] = raw
						continue
					}
					clear(raw)
				}
			}
			continue
		}
		if err != nil {
			bag.Clear()
			return nil, fmt.Errorf("unwrap app DEK %s: %w", spec.RelPath, err)
		}
		if len(plain) != 32 {
			clear(plain)
			bag.Clear()
			return nil, fmt.Errorf("unexpected app DEK length for %s", spec.RelPath)
		}
		deks[spec.RelPath] = plain
	}
	return deks, nil
}

// StageStateFilesForBackup snapshots all SQLite state databases (via VACUUM INTO) and copies
// allowed JSON config files into stageDir, returning SHA-256 + size records.
func StageStateFilesForBackup(ctx context.Context, dataDir, stageDir string, includeMarketData, includeSealedJSONs bool, fallbackServerConfigPath string) (backup.Inventory, error) {
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	dbs := []string{"core.sqlite", "agents.sqlite"}
	for _, rel := range DiscoverOptionalStateSQLitePaths(absData) {
		if includeMarketData || !isMarketDataPartitionRelPath(rel) {
			dbs = append(dbs, rel)
		}
	}
	return backup.StageState(ctx, absData, stageDir, dbs, includeSealedJSONs, fallbackServerConfigPath, SnapshotSQLite)
}

func (s *Store) loadBackupMetaRecord(ctx context.Context) (BackupMetaRecord, bool) {
	if s == nil || s.db == nil {
		return BackupMetaRecord{}, false
	}
	var raw []byte
	err := s.reader().QueryRowContext(ctx, `SELECT v FROM instance_security_meta WHERE k = ?`, backupStatusMetaKey).Scan(&raw)
	if err != nil || len(raw) == 0 {
		return BackupMetaRecord{}, false
	}
	var rec BackupMetaRecord
	if json.Unmarshal(raw, &rec) != nil || rec.LastBackupAt <= 0 {
		return BackupMetaRecord{}, false
	}
	return rec, true
}

// Capture inventory before the transfer, but publish freshness only after delivery.
func fullBackupRecord(ctx context.Context, s *Store, manifest backup.ManifestV2) BackupMetaRecord {
	walletCount := 0
	if manifest.CustodyMeta != nil {
		walletCount = manifest.CustodyMeta.SolanaWallets + manifest.CustodyMeta.EVMWallets + manifest.CustodyMeta.HyperliquidKeys + manifest.CustodyMeta.LighterKeys
	} else {
		walletCount, _, _, _ = s.funds.BackupInventory(ctx)
	}
	return BackupMetaRecord{
		LastBackupAt:      s.now().UTC().UnixMilli(),
		Mode:              "full",
		CustodyIncluded:   manifest.CustodyVaultIncluded,
		VaultKeysExcluded: manifest.VaultKeysExcluded,
		WalletCount:       walletCount,
		Version:           Version,
	}
}

func (s *Store) saveBackupMetaRecord(ctx context.Context, rec BackupMetaRecord) error {
	raw, err := json.Marshal(rec)
	if err == nil {
		_, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO instance_security_meta(k, v) VALUES(?, ?)`, backupStatusMetaKey, raw)
	}
	return err
}

// BuildBackupStatus computes backup freshness, wallet drift, and estimated archive size.
func (s *Store) BuildBackupStatus(ctx context.Context) BackupStatusView {
	view := BackupStatusView{}
	walletCount, custodyAvail, custodyLocked, passkeyEnabled := s.funds.BackupInventory(ctx)
	view.CurrentWalletCount = walletCount
	view.CustodyAvailable = custodyAvail
	view.CustodyLocked = custodyLocked
	view.PasskeyEnabled = passkeyEnabled

	if s != nil && strings.TrimSpace(s.dir) != "" {
		dbPaths := append([]string{"core.sqlite", "agents.sqlite"}, DiscoverOptionalStateSQLitePaths(s.dir)...)
		for _, rel := range dbPaths {
			info, err := os.Lstat(filepath.Join(s.dir, filepath.FromSlash(rel)))
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if isMarketDataPartitionRelPath(rel) {
				view.MarketDataBytes += info.Size()
			} else {
				view.EstimatedBytes += info.Size()
			}
		}
		for _, rel := range append(append([]string(nil), backup.NonSecretUserJSONFiles...), backup.SealedSecretJSONFiles...) {
			if info, err := os.Lstat(filepath.Join(s.dir, filepath.FromSlash(rel))); err == nil && info.Mode().IsRegular() {
				view.EstimatedBytes += info.Size()
			}
		}
	}

	rec, ok := s.loadBackupMetaRecord(ctx)
	if !ok {
		view.StaleWarning = true
		view.StaleReason = "never_backed_up"
		return view
	}
	view.LastBackupAt = rec.LastBackupAt
	view.LastBackupMode = rec.Mode
	view.LastBackupCustody = rec.CustodyIncluded
	view.LastBackupVersion = rec.Version
	view.LastWalletCount = rec.WalletCount
	if walletCount > rec.WalletCount {
		view.WalletsCreatedSince = walletCount - rec.WalletCount
	}

	age := s.now().UTC().Sub(time.UnixMilli(rec.LastBackupAt))
	if view.WalletsCreatedSince > 0 {
		view.StaleWarning = true
		view.StaleReason = "new_wallets"
	} else if age > backupStaleMaxAge {
		view.StaleWarning = true
		view.StaleReason = "older_than_30d"
	} else if walletCount > 0 && !rec.CustodyIncluded {
		view.StaleWarning = true
		view.StaleReason = "custody_not_backed_up"
	}
	return view
}

// CreateFullEncryptedBackupStream snapshots all state DBs, JSONs, App DEKs, and (optionally)
// the custody signer vault into a streaming fased-backup/2 archive written to w.
func (s *Store) CreateFullEncryptedBackupStream(ctx context.Context, w io.Writer, opts FullBackupOptions, actor string) (int64, backup.ManifestV2, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return 0, backup.ManifestV2{}, errors.New("state directory unavailable")
	}
	if len(opts.Passphrase) < backup.MinPassphraseLength {
		return 0, backup.ManifestV2{}, backup.ErrWeakPassphrase
	}

	stageDir, cleanup, err := backup.NewStage(s.dir)
	if err != nil {
		return 0, backup.ManifestV2{}, err
	}
	defer cleanup()

	files, err := StageStateFilesForBackup(ctx, s.dir, stageDir, opts.IncludeMarketData, true, "")
	if err != nil {
		return 0, backup.ManifestV2{}, err
	}

	keybag, err := PreparePortableKeybag(ctx, s.dir, stageDir, s.instanceID, s.taskSecretSource(), files)
	if err != nil {
		return 0, backup.ManifestV2{}, err
	}
	defer keybag.Clear()

	manifest := files.FullManifest(Version, s.now().Unix(), opts.ExcludeVaultKeys, opts.IncludeMarketData)
	if opts.IncludeCustody {
		cs, cErr := s.custodyBackend()
		if cErr != nil || cs == nil {
			return 0, backup.ManifestV2{}, errors.New("custody signer unavailable for full backup")
		}
		custodyDst := filepath.Join(stageDir, filepath.FromSlash(backup.CustodyArchiveEntry))
		if err := os.MkdirAll(filepath.Dir(custodyDst), 0o700); err != nil {
			return 0, backup.ManifestV2{}, err
		}
		f, fErr := os.OpenFile(custodyDst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if fErr != nil {
			return 0, backup.ManifestV2{}, fErr
		}
		bundle, eErr := cs.ExportCustodyBackup(ctx, f, custody.CustodyBackupOptions{
			ExcludeVaultKeys: opts.ExcludeVaultKeys,
		}, actor)
		keybag.SignerMasterKey = bundle.MasterKey
		if err := errors.Join(eErr, f.Close()); err != nil {
			return 0, backup.ManifestV2{}, err
		}
		if err := files.Record(stageDir, backup.CustodyArchiveEntry); err != nil {
			return 0, backup.ManifestV2{}, err
		}
		manifest.CustodyVaultIncluded = true
		manifest.CustodyMeta = (*backup.CustodyMeta)(&bundle.Meta)
	}

	written, err := backup.StreamEncryptedArchive(ctx, w, stageDir, manifest, opts.Passphrase, &keybag)
	if err != nil {
		return 0, backup.ManifestV2{}, err
	}

	return written, manifest, nil
}

// CreateZeroSecretsBackupStream writes an unencrypted .tar.gz archive with ALL credentials,
// auth hashes, sessions, tokens, encrypted API keys, WEN salts, and custody keys scrubbed.
func (s *Store) CreateZeroSecretsBackupStream(ctx context.Context, w io.Writer, includeMarketData bool) (int64, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return 0, errors.New("state directory unavailable")
	}
	stageDir, cleanup, err := backup.NewStage(s.dir)
	if err != nil {
		return 0, err
	}
	defer cleanup()

	files, err := StageStateFilesForBackup(ctx, s.dir, stageDir, includeMarketData, false, "")
	if err != nil {
		return 0, err
	}
	written, _, err := backup.StreamPlainArchive(ctx, w, stageDir, files, Version, s.now().Unix(), true)
	return written, err
}

// ExtractVerifiedBackup validates an encrypted archive in a private staging
// directory. Only the caller that succeeds owns the returned keybag.
func ExtractVerifiedBackup(ctx context.Context, src io.Reader, stageDir, passphrase string) (*backup.VerifiedArchive, BackupVerifyResult, error) {
	verified, err := backup.ExtractAndVerifyEncrypted(ctx, src, stageDir, passphrase, IsAllowedBackupStatePath)
	if err != nil {
		return nil, BackupVerifyResult{}, err
	}
	accepted := false
	defer func() {
		if !accepted {
			verified.Keybag.Clear()
		}
	}()
	if _, present := verified.Manifest.Files[backup.CustodyArchiveEntry]; present != verified.Manifest.CustodyVaultIncluded {
		return nil, BackupVerifyResult{}, fmt.Errorf("%w: inconsistent custody entry", backup.ErrArchiveCorrupt)
	}
	res := BackupVerifyResult{
		Valid:              true,
		Format:             verified.Manifest.Format,
		Version:            verified.Manifest.Version,
		CreatedAt:          verified.Manifest.CreatedAt,
		Mode:               verified.Manifest.Mode,
		FileCount:          len(verified.Manifest.Files),
		CustodyIncluded:    verified.Manifest.CustodyVaultIncluded,
		VaultKeysExcluded:  verified.Manifest.VaultKeysExcluded,
		MarketDataIncluded: verified.Manifest.MarketDataIncluded,
		HasAIVault:         verified.Manifest.HasAIVault,
		CustodyMeta:        verified.Manifest.CustodyMeta,
	}
	if verified.Keybag != nil {
		res.AppDEKCount = len(verified.Keybag.AppDEKs)
	}

	fileNames := make([]string, 0, len(verified.Manifest.Files))
	for name := range verified.Manifest.Files {
		fileNames = append(fileNames, name)
		if IsSQLiteStateRelPath(name) {
			res.DatabaseCount++
			dbPath := filepath.Join(stageDir, filepath.FromSlash(name))
			if name == backup.CustodyArchiveEntry {
				if verified.Keybag == nil || len(verified.Keybag.SignerMasterKey) != 32 {
					return nil, BackupVerifyResult{}, fmt.Errorf("%w: custody.sqlite present without signer master key in keybag", backup.ErrArchiveCorrupt)
				}
				cMeta, cErr := custody.VerifyCustodySnapshotWithMasterKey(ctx, dbPath, verified.Keybag.SignerMasterKey)
				if cErr != nil {
					return nil, BackupVerifyResult{}, fmt.Errorf("%w: %v", backup.ErrArchiveCorrupt, cErr)
				}
				cMeta.VaultKeysExcluded = verified.Manifest.VaultKeysExcluded
				res.CustodyMeta = (*backup.CustodyMeta)(&cMeta)
			} else {
				rep := InspectSQLiteHealth(ctx, dbPath)
				if !rep.Healthy {
					return nil, BackupVerifyResult{}, fmt.Errorf("%w: %s failed integrity check (%s)", backup.ErrArchiveCorrupt, name, rep.QuickCheck)
				}
			}
		}
	}
	sort.Strings(fileNames)
	res.Files = fileNames

	if res.VaultKeysExcluded {
		res.Warnings = append(res.Warnings, "Cold Vault private keys were excluded from this backup; restore them from offline seed phrases if needed.")
	}
	if !res.CustodyIncluded {
		res.Warnings = append(res.Warnings, "This backup does not include the custody wallet vault.")
	}
	if !res.MarketDataIncluded {
		res.Warnings = append(res.Warnings, "Historical candle partitions were omitted to keep backup compact and will re-sync on demand.")
	}

	accepted = true
	return verified, res, nil
}

// VerifyEncryptedBackupStream verifies an encrypted .fasedbackup stream without touching live state.
func (s *Store) VerifyEncryptedBackupStream(ctx context.Context, src io.Reader, passphrase string) (BackupVerifyResult, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return BackupVerifyResult{}, errors.New("state directory unavailable")
	}
	return verifyBackup(ctx, s.dir, src, passphrase)
}

func verifyBackup(ctx context.Context, baseDir string, src io.Reader, passphrase string) (BackupVerifyResult, error) {
	stageDir, cleanup, err := backup.NewStage(baseDir)
	if err != nil {
		return BackupVerifyResult{}, err
	}
	defer cleanup()
	verified, res, err := ExtractVerifiedBackup(ctx, src, stageDir, passphrase)
	if err != nil {
		return BackupVerifyResult{}, err
	}
	verified.Keybag.Clear()
	return res, nil
}

// VerifyEncryptedBackupFile verifies an encrypted .fasedbackup file on disk (used by CLI `backup verify`).
func VerifyEncryptedBackupFile(ctx context.Context, archivePath, passphrase string) (BackupVerifyResult, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return BackupVerifyResult{}, err
	}
	defer f.Close()
	return verifyBackup(ctx, "", f, passphrase)
}

// VerifyUnclaimedClaimCode checks whether this workspace is still unclaimed and code matches
// the active claim code hash (for pre-auth first-run onboarding restore).
func (s *Store) VerifyUnclaimedClaimCode(ctx context.Context, code string) bool {
	if s == nil || s.db == nil || strings.TrimSpace(code) == "" {
		return false
	}
	s.authMu.Lock()
	var hash string
	var expires int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(claim_hash,''), COALESCE(claim_expires,0) FROM instance WHERE id = 1 AND password_hash IS NULL`).Scan(&hash, &expires)
	s.authMu.Unlock()
	if err != nil || hash == "" || expires <= s.now().Unix() {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hash), []byte(tokenHash(strings.TrimSpace(code)))) == 1
}

// IsFreshUnconfiguredLocal reports whether this instance has never set an owner password and has zero wallets.
func (s *Store) IsFreshUnconfiguredLocal(ctx context.Context) bool {
	if s == nil || s.db == nil {
		return false
	}
	hasPW, err := s.hasPassword(ctx)
	if err != nil || hasPW {
		return false
	}
	return !s.hasNativeSigningWallet(ctx)
}

func (s *Store) closeNonCustodyEnginesLocked() {
	_ = s.closeWorkspaceServices()
	s.AI.Discard()
	s.clearStage4Runtime()
	s.closeServiceQuotas()

	// Reset in-memory JSON & wallet caches so restored files load cleanly on first access.
	s.feeds.Invalidate()
	s.accounts.Invalidate()

	s.quotasMu.Lock()
	s.quotasLoaded = false
	s.quotasCache = nil
	s.quotasDirty = false
	s.quotasClosed = false
	s.quotasMu.Unlock()

	s.funds.Reset()

}

func (s *Store) closeRestoreDB() {
	s.sessions.InvalidateExcept("")
	sqliteutil.UnregisterDB(s.db)
	if s.readDB != nil {
		_ = s.readDB.Close()
		s.readDB = nil
	}
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
}

func (s *Store) reopenRestoreDB(ctx context.Context) error {
	dbPath := filepath.Join(s.dir, "core.sqlite")
	newDB, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return fmt.Errorf("reopen restored core.sqlite: %w", err)
	}
	newDB.SetMaxOpenConns(1)
	if _, err := newDB.ExecContext(ctx, `PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA synchronous=FULL;`); err != nil {
		_ = newDB.Close()
		return err
	}
	var schema int
	if err := newDB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema); err != nil || schema > RemoteOwnerStateSchema {
		newDB.Close()
		return errors.New("incompatible restored Core schema")
	}
	if err := sqliteQuickCheck(ctx, newDB, "core.sqlite"); err != nil {
		newDB.Close()
		return err
	}
	if err := ensureInstanceKDFColumns(ctx, newDB); err != nil {
		_ = newDB.Close()
		return err
	}
	var newInstanceID string
	if err := newDB.QueryRowContext(ctx, `SELECT instance_id FROM instance WHERE id = 1`).Scan(&newInstanceID); err != nil {
		_ = newDB.Close()
		return err
	}
	s.db = newDB
	s.instanceID = newInstanceID
	s.AI.Db = newDB
	s.Tokens.Rebind(newDB)
	if err := s.initCSRFSecret(ctx); err != nil {
		s.closeRestoreDB()
		return err
	}
	sqliteutil.RegisterDB(dbPath, s.db)
	if rdb, rErr := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		ReadOnly:     true,
		CacheSizeKB:  -4000,
		MaxOpenConns: 4,
		MaxIdleConns: 2,
	}); rErr == nil {
		s.readDB = rdb
	}
	s.hardenSQLiteFilePermissions()

	return nil
}

var errRestoreBusy = errors.New("restore maintenance busy")

// Stop new readers, drain admitted work and reject overlapping restore attempts.
// The owner request exchanges its read lease only after authentication.
func (s *Store) beginRestore(ctx context.Context, h *HTTPHandler) (func(), error) {
	if !s.restorePending.CompareAndSwap(false, true) {
		return nil, errRestoreBusy
	}
	if release, ok := ctx.Value(restoreReaderKey{}).(func()); ok {
		release()
	}
	if h != nil {
		h.closeSessionStreams(func(string) bool { return true })
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for !s.maintenance.TryLock() {
		select {
		case <-ctx.Done():
			s.restorePending.Store(false)
			return nil, ctx.Err()
		case <-deadline.C:
			s.restorePending.Store(false)
			return nil, errRestoreBusy
		case <-time.After(10 * time.Millisecond):
		}
	}
	return func() { s.maintenance.Unlock(); s.restorePending.Store(false) }, nil
}

// ApplyEncryptedBackupRestore keeps the prior app files until the replacement
// database reopens and the signer accepts any included vault.
func (s *Store) ApplyEncryptedBackupRestore(ctx context.Context, src io.Reader, passphrase, actor string) (BackupRestoreResult, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return BackupRestoreResult{}, errors.New("state directory unavailable")
	}
	release, err := s.beginRestore(ctx, nil)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	defer release()
	return s.restoreExclusive(ctx, src, passphrase, actor)
}

func (s *Store) restoreExclusive(ctx context.Context, src io.Reader, passphrase, actor string) (BackupRestoreResult, error) {
	stageDir, cleanup, err := backup.NewStage(s.dir)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	defer cleanup()
	verified, summary, err := ExtractVerifiedBackup(ctx, src, stageDir, passphrase)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	defer verified.Keybag.Clear()

	var restoreCustody func() error
	custodyRestored := false
	var restoredCustodyMeta *backup.CustodyMeta
	if verified.Manifest.CustodyVaultIncluded {
		cs, cErr := s.custodyBackend()
		if cErr != nil || cs == nil {
			return BackupRestoreResult{}, errors.New("custody signer unavailable to restore wallet vault")
		}
		restoreCustody = func() error {
			custodySrc := filepath.Join(stageDir, filepath.FromSlash(backup.CustodyArchiveEntry))
			cf, oErr := os.Open(custodySrc)
			if oErr != nil {
				return oErr
			}
			meta, rErr := cs.RestoreCustodyBackup(ctx, cf, verified.Keybag.SignerMasterKey, actor)
			_ = cf.Close()
			if rErr != nil {
				return fmt.Errorf("restore custody vault: %w", rErr)
			}
			custodyRestored = true
			meta.VaultKeysExcluded = verified.Manifest.VaultKeysExcluded
			restoredCustodyMeta = (*backup.CustodyMeta)(&meta)
			return nil
		}
	}
	var plan backup.Restore
	if verified.Keybag != nil {
		if err := plan.StageAppKeys(ctx, stageDir, s.dir, s.taskSecretSource(), verified.Keybag.AppDEKs, -1, -1); err != nil {
			return BackupRestoreResult{}, err
		}
	}
	restoredCount := 0
	for _, name := range summary.Files {
		if name == backup.CustodyArchiveEntry {
			continue
		}
		rel := filepath.FromSlash(name)
		plan.Add(filepath.Join(stageDir, rel), filepath.Join(s.dir, rel), -1, -1, IsSQLiteStateRelPath(name))
		restoredCount++
	}
	if err := PrepareRestoredState(ctx, &plan, stageDir, s.dir, summary.Files); err != nil {
		return BackupRestoreResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return BackupRestoreResult{}, err
	}
	if err := plan.ValidateTargets(); err != nil {
		return BackupRestoreResult{}, err
	}
	if s.pauseForRestore != nil {
		resume := s.pauseForRestore()
		defer resume()
	}
	if err := checkRestoreReaders(ctx, s.dir, summary.Files); err != nil {
		return BackupRestoreResult{}, err
	}
	s.closeNonCustodyEnginesLocked()
	s.closeRestoreDB()
	err = plan.Apply(ctx, func() error {
		if err := s.reopenRestoreDB(ctx); err != nil {
			return err
		}
		if restoreCustody != nil {
			if err := restoreCustody(); err != nil {
				s.closeRestoreDB()
				return err
			}
		}
		return nil
	})
	if err != nil {
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if fence := backup.CheckRestoreComplete(filepath.Join(s.dir, "core.sqlite")); fence != nil {
			s.closeRestoreDB()
			return BackupRestoreResult{}, errors.Join(err, fence)
		}
		if reopenErr := s.reopenRestoreDB(recovery); reopenErr != nil {
			return BackupRestoreResult{}, errors.Join(err, reopenErr)
		}
		s.AI.ProbeTaskSecrets(recovery)
		s.AI.RestoreOSProtectedConnections(recovery)
		return BackupRestoreResult{}, err
	}
	s.syncEndpointInstanceID(s.instanceID)
	s.AI.ProbeTaskSecrets(ctx)
	s.AI.RestoreOSProtectedConnections(ctx)

	return BackupRestoreResult{
		Restored:        true,
		Format:          summary.Format,
		Version:         summary.Version,
		FileCount:       restoredCount,
		AppDEKsResealed: summary.AppDEKCount,
		CustodyRestored: custodyRestored,
		CustodyMeta:     restoredCustodyMeta,
		ReloadRequired:  true,
	}, nil
}

// syncEndpointInstanceID keeps endpoint.json's instanceId aligned with the restored core.sqlite
// so Desktop/CLI reconnections after a live restore do not trip instance-mismatch guards.
func (s *Store) syncEndpointInstanceID(newID string) {
	if s == nil || strings.TrimSpace(s.dir) == "" || strings.TrimSpace(newID) == "" {
		return
	}
	epPath := filepath.Join(s.dir, "endpoint.json")
	raw, err := os.ReadFile(epPath)
	if err != nil {
		return
	}
	var ep map[string]any
	if json.Unmarshal(raw, &ep) != nil {
		return
	}
	ep["instanceId"] = newID
	updated, err := json.MarshalIndent(ep, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(s.dir, ".endpoint-*")
	if err != nil {
		return
	}
	tmpPath := tmp.Name()
	_ = tmp.Chmod(0o600)
	_, wErr := tmp.Write(append(updated, '\n'))
	cErr := tmp.Close()
	if wErr != nil || cErr != nil {
		_ = os.Remove(tmpPath)
		return
	}
	_ = os.Rename(tmpPath, epPath)
}

// IsBackupHeaderV2 reports whether the file at archivePath begins with the FASEDBK2 magic header.
func IsBackupHeaderV2(archivePath string) (bool, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var magic [8]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false, nil
	}
	return string(magic[:]) == backup.MagicV2, nil
}

// Read-only compatibility for an existing encrypted archive. Never opens a trading service.
func legacyArchiveReader(name, aad string) providersecrets.LegacyKeyOpener {
	return func(ctx context.Context, src providersecrets.Source, raw []byte) ([]byte, error) {
		if !bytes.HasPrefix(raw, []byte("FASED-SEALED-V1:")) {
			return nil, errors.New("not a legacy sealed archive key")
		}
		if src == nil {
			return nil, providersecrets.ErrUnavailable
		}
		osKey, err := src.Key(ctx, name, false)
		if err != nil || len(osKey) != 32 {
			if osKey != nil {
				clear(osKey)
			}
			return nil, errors.New("sealed archive key requires OS credential store")
		}
		defer clear(osKey)
		body := raw[len("FASED-SEALED-V1:"):]
		if len(body) <= 12 {
			return nil, errors.New("corrupted sealed archive key")
		}
		plain, openErr := providersecrets.Open(osKey, body[:12], body[12:], []byte(aad))
		if openErr != nil {
			return nil, fmt.Errorf("open sealed archive key: %w", openErr)
		}
		if len(plain) != 32 {
			clear(plain)
			return nil, errors.New("invalid sealed archive key length")
		}
		return plain, nil
	}
}
