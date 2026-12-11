package core

import (
	"archive/tar"
	"compress/gzip"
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
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/cex"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/swarm"
	"github.com/fased-ai/fased-app/internal/vault"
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
	return relPath == "core.sqlite" ||
		relPath == "agents.sqlite" ||
		relPath == backup.CustodyArchiveEntry ||
		IsAllowedOptionalStateSQLitePath(relPath) ||
		backup.IsAllowedStateJSONPath(relPath)
}

func isSQLiteStateRelPath(relPath string) bool {
	return relPath == "core.sqlite" ||
		relPath == "agents.sqlite" ||
		relPath == backup.CustodyArchiveEntry ||
		IsAllowedOptionalStateSQLitePath(relPath)
}

// CollectPortableAppDEKs unwraps all existing application DEK files under dataDir into raw 32-byte
// keys for inclusion inside a passphrase-encrypted keybag.enc. Callers MUST clear every value.
func CollectPortableAppDEKs(ctx context.Context, dataDir string, src providersecrets.Source) (map[string][]byte, error) {
	if src == nil {
		src = providersecrets.Native{}
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	deks := make(map[string][]byte)
	clearAll := func() {
		for k, v := range deks {
			clear(v)
			delete(deks, k)
		}
	}

	for _, spec := range backup.AppDEKSpecs {
		keyPath := filepath.Join(absDir, filepath.FromSlash(spec.RelPath))
		var legacyOpen providersecrets.LegacyKeyOpener
		switch spec.RelPath {
		case "data-plugins.key.sealed":
			legacyOpen = func(ctx context.Context, s providersecrets.Source, raw []byte) ([]byte, error) {
				var env sealedPluginKeyEnvelope
				if err := json.Unmarshal(raw, &env); err == nil && env.Version == 1 && len(env.Nonce) == 12 && len(env.Ciphertext) > 0 {
					var kek []byte
					if k, kErr := s.Key(ctx, dataPluginsKEKInstanceID(absDir), false); kErr == nil && len(k) == 32 {
						kek = k
					} else if runtime.GOOS == "linux" {
						if k, kErr := s.Key(ctx, absDir+":data-plugins", false); kErr == nil && len(k) == 32 {
							kek = k
						}
					}
					if kek != nil {
						defer clear(kek)
						if plain, oErr := vault.OpenAESGCM(kek, env.Nonce, env.Ciphertext, []byte("fased-data-plugins-kek:v1")); oErr == nil && len(plain) == 32 {
							return plain, nil
						}
					}
				}
				return nil, errors.New("unrecognized legacy data-plugins key")
			}
		case "cex/cex.key":
			legacyOpen = cex.OpenLegacyMasterKey
		case "swarm/swarm.key":
			legacyOpen = swarm.OpenLegacySwarmSeed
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
			clearAll()
			return nil, fmt.Errorf("unwrap app DEK %s: %w", spec.RelPath, err)
		}
		if len(plain) != 32 {
			clear(plain)
			clearAll()
			return nil, fmt.Errorf("unexpected app DEK length for %s", spec.RelPath)
		}
		deks[spec.RelPath] = plain
	}
	return deks, nil
}

// ResealPortableAppDEKs writes each raw 32-byte App DEK from keybag.enc into dataDir,
// sealed under the destination machine's consolidated fased-app-master-key HKDF.
func ResealPortableAppDEKs(ctx context.Context, dataDir string, src providersecrets.Source, deks map[string][]byte, uid, gid int) (int, error) {
	if src == nil {
		src = providersecrets.Native{}
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return 0, err
	}
	specByPath := make(map[string]backup.AppDEKSpec, len(backup.AppDEKSpecs))
	for _, sp := range backup.AppDEKSpecs {
		specByPath[sp.RelPath] = sp
	}
	count := 0
	for relPath, rawKey := range deks {
		spec, ok := specByPath[relPath]
		if !ok {
			return count, fmt.Errorf("disallowed app DEK path in keybag: %s", relPath)
		}
		if len(rawKey) != 32 {
			return count, fmt.Errorf("invalid app DEK length for %s", relPath)
		}
		dstPath := filepath.Join(absDir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
			return count, err
		}
		if uid >= 0 && gid >= 0 {
			_ = os.Chown(filepath.Dir(dstPath), uid, gid)
		}
		if _, err := providersecrets.SealRawKey(ctx, src, dstPath, spec.Purpose, rawKey, false); err != nil {
			return count, fmt.Errorf("re-seal app DEK %s: %w", relPath, err)
		}
		if uid >= 0 && gid >= 0 {
			_ = os.Chown(dstPath, uid, gid)
		}
		// Remove legacy plaintext data-plugins.key if sealed key was restored.
		if relPath == "data-plugins.key.sealed" {
			_ = os.Remove(filepath.Join(absDir, "data-plugins.key"))
		}
		count++
	}
	return count, nil
}

// NormalizeStagedAIVaultForPortableBackup upgrades any pre-PR-S4 path/UID-bound OS-protected
// entries inside the staged ai-credentials.json copy to portable :os:v2 sealing using ai-vault.key.
func NormalizeStagedAIVaultForPortableBackup(ctx context.Context, dataDir, stageDir, instanceID string, src providersecrets.Source, deks map[string][]byte) error {
	stagedPath := filepath.Join(stageDir, "ai-credentials.json")
	raw, err := os.ReadFile(stagedPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var doc aiVaultCollection
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	if src == nil {
		src = providersecrets.Native{}
	}
	var legacyOSKey []byte
	defer func() {
		if legacyOSKey != nil {
			clear(legacyOSKey)
		}
	}()
	loadLegacyKey := func() []byte {
		if legacyOSKey != nil {
			return legacyOSKey
		}
		if k, kErr := src.Key(ctx, instanceID, false); kErr == nil && len(k) == 32 {
			legacyOSKey = k
		}
		return legacyOSKey
	}

	tmpStore := &Store{dir: absDir, instanceID: instanceID}
	changed := false
	ensureAIVaultDEK := func() ([]byte, error) {
		if existing, ok := deks["ai-vault.key"]; ok && len(existing) == 32 {
			return existing, nil
		}
		fresh, err := vault.RandomBytes(32)
		if err != nil {
			return nil, err
		}
		deks["ai-vault.key"] = fresh
		return fresh, nil
	}

	upgradeEntry := func(env *aiVaultEnvelope) error {
		if env == nil || !env.OSProtected || len(env.Nonce) != 12 || len(env.Ciphertext) == 0 {
			return nil
		}
		aadV2 := tmpStore.aiVaultAAD(*env)
		if dek, ok := deks["ai-vault.key"]; ok && len(dek) == 32 {
			derived := deriveOSVaultKey(dek, env.Salt)
			plain, oErr := openAIGCM(derived, *env, aadV2)
			clear(derived)
			if oErr == nil {
				clear(plain)
				return nil // Already portable :os:v2
			}
		}
		lk := loadLegacyKey()
		if len(lk) != 32 {
			return nil
		}
		legacyDerived := deriveOSVaultKey(lk, env.Salt)
		plain, oErr := openAIGCM(legacyDerived, *env, tmpStore.aiVaultAADLegacy(*env))
		clear(legacyDerived)
		if oErr != nil {
			return nil
		}
		defer clear(plain)
		dek, dErr := ensureAIVaultDEK()
		if dErr != nil {
			return dErr
		}
		nonce, nErr := vault.RandomBytes(12)
		if nErr != nil {
			return nErr
		}
		newDerived := deriveOSVaultKey(dek, env.Salt)
		ct, sErr := vault.SealAESGCM(newDerived, nonce, plain, aadV2)
		clear(newDerived)
		if sErr != nil {
			return sErr
		}
		env.Nonce = nonce
		env.Ciphertext = ct
		changed = true
		return nil
	}

	if len(doc.Accounts) > 0 {
		for i := range doc.Accounts {
			if err := upgradeEntry(&doc.Accounts[i]); err != nil {
				return err
			}
		}
	} else {
		var single aiVaultEnvelope
		if json.Unmarshal(raw, &single) == nil && single.OSProtected {
			if err := upgradeEntry(&single); err != nil {
				return err
			}
			if changed {
				outRaw, mErr := json.MarshalIndent(single, "", "  ")
				if mErr != nil {
					return mErr
				}
				return os.WriteFile(stagedPath, append(outRaw, '\n'), 0o600)
			}
			return nil
		}
	}
	if !changed {
		return nil
	}
	outRaw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(stagedPath, append(outRaw, '\n'), 0o600)
}

// StageStateFilesForBackup snapshots all SQLite state databases (via VACUUM INTO) and copies
// allowed JSON config files into stageDir, returning SHA-256 + size records.
func StageStateFilesForBackup(ctx context.Context, dataDir, stageDir string, includeMarketData, includeSealedJSONs bool, fallbackServerConfigPath string) (map[string]backup.FileRecord, bool, error) {
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, false, err
	}
	files := make(map[string]backup.FileRecord)
	hasAIVault := false

	dbPaths := append([]string{"core.sqlite", "agents.sqlite"}, DiscoverOptionalStateSQLitePaths(absData)...)
	for _, relPath := range dbPaths {
		if !includeMarketData && isMarketDataPartitionRelPath(relPath) {
			continue
		}
		src := filepath.Join(absData, filepath.FromSlash(relPath))
		if _, statErr := os.Stat(src); errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		dst := filepath.Join(stageDir, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return nil, false, err
		}
		if err := SnapshotSQLite(ctx, src, dst); err != nil {
			return nil, false, err
		}
		sum, size, err := backup.FileSHA256(dst)
		if err != nil {
			return nil, false, err
		}
		files[relPath] = backup.FileRecord{SHA256: sum, Size: size}
	}

	jsonList := append([]string(nil), backup.NonSecretUserJSONFiles...)
	if includeSealedJSONs {
		jsonList = append(jsonList, backup.SealedSecretJSONFiles...)
	}
	for _, relPath := range jsonList {
		src := filepath.Join(absData, filepath.FromSlash(relPath))
		info, statErr := os.Lstat(src)
		if (statErr != nil || !info.Mode().IsRegular()) && relPath == "server-config.json" && strings.TrimSpace(fallbackServerConfigPath) != "" {
			if hInfo, hErr := os.Lstat(fallbackServerConfigPath); hErr == nil && hInfo.Mode().IsRegular() {
				src = fallbackServerConfigPath
				info = hInfo
				statErr = nil
			}
		}
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		if relPath == "ai-credentials.json" {
			hasAIVault = true
		}
		dst := filepath.Join(stageDir, filepath.FromSlash(relPath))
		if err := backup.CopyFileAtomicStreaming(src, dst, -1, -1); err != nil {
			return nil, false, err
		}
		sum, size, err := backup.FileSHA256(dst)
		if err != nil {
			return nil, false, err
		}
		files[relPath] = backup.FileRecord{SHA256: sum, Size: size}
	}
	return files, hasAIVault, nil
}

// ScrubZeroSecretsSnapshot removes all secret rows, auth hashes, CSRF secrets, token hashes,
// encrypted API keys, WEN commit salts, and swarm seed material from staged SQLite DBs and
// VACUUMs each modified database so deleted pages cannot survive in raw file bytes.
func ScrubZeroSecretsSnapshot(ctx context.Context, stageDir string) error {
	// Ensure no sealed secret JSONs exist in stageDir.
	for _, rel := range backup.SealedSecretJSONFiles {
		_ = os.Remove(filepath.Join(stageDir, filepath.FromSlash(rel)))
	}
	_ = os.Remove(filepath.Join(stageDir, filepath.FromSlash(backup.CustodyArchiveEntry)))

	type dbScrub struct {
		relPath string
		stmts   []string
	}
	plan := []dbScrub{
		{
			relPath: "core.sqlite",
			stmts: []string{
				`DELETE FROM instance_security_meta WHERE k = 'csrf_secret'`,
				`DELETE FROM sessions`,
				`DELETE FROM remote_sessions`,
				`DELETE FROM session_activity`,
				`DELETE FROM mcp_tokens`,
				`UPDATE instance SET password_salt = NULL, password_hash = NULL, password_kdf_time = 0, password_kdf_memory = 0, password_kdf_threads = 0, claim_hash = NULL, claim_expires = NULL WHERE id = 1`,
			},
		},
		{
			relPath: "automation/automation.sqlite",
			stmts:   []string{`DELETE FROM kv_secrets`},
		},
		{
			relPath: "integrations/decision.sqlite",
			stmts:   []string{`UPDATE jev_config SET key_ciphertext = X''`},
		},
		{
			relPath: "integrations/mcpclient.sqlite",
			stmts:   []string{`UPDATE mcp_servers SET token_ciphertext = X''`},
		},
		{
			relPath: "cex/cex.sqlite",
			stmts:   []string{`DELETE FROM cex_credentials`},
		},
		{
			relPath: "mining/mining.sqlite",
			stmts: []string{
				`UPDATE mining_entries SET salt_hex = ''`,
				`DELETE FROM mining_pending_commits`,
			},
		},
		{
			relPath: "worldintel/intel.sqlite",
			stmts:   []string{`DELETE FROM news_engine_settings WHERE key = 'x_list_config'`},
		},
		{
			relPath: "swarm/swarm.sqlite",
			stmts:   []string{`UPDATE swarm_config SET local_seed = X''`},
		},
	}

	for _, item := range plan {
		dbPath := filepath.Join(stageDir, filepath.FromSlash(item.relPath))
		if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
			continue
		}
		db, err := sql.Open("sqlite", sqliteFileURI(dbPath, "_pragma=busy_timeout(5000)"))
		if err != nil {
			return fmt.Errorf("open staged %s for zero-secrets scrub: %w", item.relPath, err)
		}
		db.SetMaxOpenConns(1)
		for _, q := range item.stmts {
			if _, execErr := db.ExecContext(ctx, q); execErr != nil {
				// Ignore missing optional tables/columns in older or uninitialized DBs.
				msg := strings.ToLower(execErr.Error())
				if strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column") {
					continue
				}
				_ = db.Close()
				return fmt.Errorf("scrub %s (%s): %w", item.relPath, q, execErr)
			}
		}
		// Physically reclaim and overwrite deleted secret pages.
		if _, vErr := db.ExecContext(ctx, `VACUUM`); vErr != nil {
			_ = db.Close()
			return fmt.Errorf("vacuum scrubbed %s: %w", item.relPath, vErr)
		}
		if cErr := db.Close(); cErr != nil {
			return cErr
		}
		_ = os.Chmod(dbPath, 0o600)
	}
	return nil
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

func (s *Store) saveBackupMetaRecord(ctx context.Context, rec BackupMetaRecord) {
	if s == nil || s.db == nil {
		return
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	_, _ = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO instance_security_meta(k, v) VALUES(?, ?)`, backupStatusMetaKey, raw)
}

func (s *Store) countCurrentCustodyWallets(ctx context.Context) (count int, available bool, locked bool, passkeyEnabled bool) {
	if s == nil {
		return 0, false, false, false
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return 0, false, false, false
	}
	st, sErr := cs.SecurityStatus(ctx)
	if sErr != nil {
		return 0, false, false, false
	}
	available = true
	locked = st.VaultLocked
	passkeyEnabled = st.PasskeyCount > 0
	if ws, wErr := cs.ListWallets(ctx); wErr == nil {
		count += len(ws)
	}
	if evms, eErr := cs.ListEVMWallets(ctx); eErr == nil {
		count += len(evms)
	}
	if hls, hErr := cs.ListHyperliquidAgentKeys(ctx); hErr == nil {
		count += len(hls)
	}
	if lts, lErr := cs.ListLighterAPIKeys(ctx); lErr == nil {
		count += len(lts)
	}
	return count, available, locked, passkeyEnabled
}

// BuildBackupStatus computes backup freshness, wallet drift, and estimated archive size.
func (s *Store) BuildBackupStatus(ctx context.Context) BackupStatusView {
	view := BackupStatusView{}
	walletCount, custodyAvail, custodyLocked, passkeyEnabled := s.countCurrentCustodyWallets(ctx)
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

	stageDir, err := os.MkdirTemp(s.dir, ".fased-backup-v2-*")
	if err != nil {
		return 0, backup.ManifestV2{}, err
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0o700)

	files, hasAIVault, err := StageStateFilesForBackup(ctx, s.dir, stageDir, opts.IncludeMarketData, true, "")
	if err != nil {
		return 0, backup.ManifestV2{}, err
	}

	deks, err := CollectPortableAppDEKs(ctx, s.dir, s.taskSecretSource())
	if err != nil {
		return 0, backup.ManifestV2{}, err
	}
	defer func() {
		for k, v := range deks {
			clear(v)
			delete(deks, k)
		}
	}()

	if hasAIVault {
		if err := NormalizeStagedAIVaultForPortableBackup(ctx, s.dir, stageDir, s.instanceID, s.taskSecretSource(), deks); err != nil {
			return 0, backup.ManifestV2{}, fmt.Errorf("normalize staged ai vault: %w", err)
		}
		sum, size, sErr := backup.FileSHA256(filepath.Join(stageDir, "ai-credentials.json"))
		if sErr != nil {
			return 0, backup.ManifestV2{}, sErr
		}
		files["ai-credentials.json"] = backup.FileRecord{SHA256: sum, Size: size}
	}

	keybag := backup.PortableKeybag{
		Version: 2,
		AppDEKs: deks,
	}

	manifest := backup.ManifestV2{
		Format:             backup.FormatV2,
		Schema:             2,
		Version:            Version,
		CreatedAt:          s.now().UTC().Unix(),
		Mode:               "full",
		HasAIVault:         hasAIVault,
		VaultKeysExcluded:  opts.ExcludeVaultKeys,
		MarketDataIncluded: opts.IncludeMarketData,
		Files:              files,
	}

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
		closeErr := f.Close()
		if eErr != nil {
			if bundle.MasterKey != nil {
				clear(bundle.MasterKey)
			}
			return 0, backup.ManifestV2{}, eErr
		}
		defer clear(bundle.MasterKey)
		if closeErr != nil {
			return 0, backup.ManifestV2{}, closeErr
		}
		sum, size, hErr := backup.FileSHA256(custodyDst)
		if hErr != nil {
			return 0, backup.ManifestV2{}, hErr
		}
		manifest.Files[backup.CustodyArchiveEntry] = backup.FileRecord{SHA256: sum, Size: size}
		manifest.CustodyVaultIncluded = true
		manifest.CustodyMeta = &backup.CustodyMeta{
			SolanaWallets:     bundle.Meta.SolanaWallets,
			HDRoots:           bundle.Meta.HDRoots,
			EVMWallets:        bundle.Meta.EVMWallets,
			HyperliquidKeys:   bundle.Meta.HyperliquidKeys,
			LighterKeys:       bundle.Meta.LighterKeys,
			VaultWallets:      bundle.Meta.VaultWallets,
			VaultKeysExcluded: bundle.Meta.VaultKeysExcluded,
		}
		keybag.SignerMasterKey = bundle.MasterKey
	}

	hdr := backup.ArchiveHeader{
		AppVersion:        Version,
		CreatedAt:         manifest.CreatedAt,
		Mode:              "full",
		CustodyIncluded:   manifest.CustodyVaultIncluded,
		VaultKeysExcluded: manifest.VaultKeysExcluded,
		MarketDataHistory: manifest.MarketDataIncluded,
	}

	written, err := backup.StreamEncryptedArchive(ctx, w, stageDir, hdr, manifest, opts.Passphrase, &keybag)
	if err != nil {
		return 0, backup.ManifestV2{}, err
	}

	walletCount := 0
	if manifest.CustodyMeta != nil {
		walletCount = manifest.CustodyMeta.SolanaWallets + manifest.CustodyMeta.EVMWallets + manifest.CustodyMeta.HyperliquidKeys + manifest.CustodyMeta.LighterKeys
	} else {
		walletCount, _, _, _ = s.countCurrentCustodyWallets(ctx)
	}
	s.saveBackupMetaRecord(ctx, BackupMetaRecord{
		LastBackupAt:      s.now().UTC().UnixMilli(),
		Mode:              "full",
		CustodyIncluded:   manifest.CustodyVaultIncluded,
		VaultKeysExcluded: manifest.VaultKeysExcluded,
		WalletCount:       walletCount,
		Version:           Version,
	})
	return written, manifest, nil
}

// CreateZeroSecretsBackupStream writes an unencrypted .tar.gz archive with ALL credentials,
// auth hashes, sessions, tokens, encrypted API keys, WEN salts, and custody keys scrubbed.
func (s *Store) CreateZeroSecretsBackupStream(ctx context.Context, w io.Writer, includeMarketData bool) (int64, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return 0, errors.New("state directory unavailable")
	}
	stageDir, err := os.MkdirTemp(s.dir, ".fased-zerosecrets-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0o700)

	files, _, err := StageStateFilesForBackup(ctx, s.dir, stageDir, includeMarketData, false, "")
	if err != nil {
		return 0, err
	}
	if err := ScrubZeroSecretsSnapshot(ctx, stageDir); err != nil {
		return 0, err
	}
	// Recompute checksums after scrubbing + VACUUM.
	manifestFiles := make(map[string]string, len(files))
	for rel := range files {
		p := filepath.Join(stageDir, filepath.FromSlash(rel))
		if _, sErr := os.Stat(p); errors.Is(sErr, os.ErrNotExist) {
			continue
		}
		sum, _, hErr := backup.FileSHA256(p)
		if hErr != nil {
			return 0, hErr
		}
		manifestFiles[rel] = sum
	}
	manifest := coreBackupManifest{
		Schema:               1,
		Version:              Version,
		CreatedAt:            s.now().UTC().Unix(),
		Files:                manifestFiles,
		HasAIVault:           false,
		CustodyVaultIncluded: false,
	}
	manifestRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := os.WriteFile(filepath.Join(stageDir, "backup-manifest.json"), append(manifestRaw, '\n'), 0o600); err != nil {
		return 0, err
	}

	cw := &countingWriter{w: w}
	gz, err := gzip.NewWriterLevel(cw, gzip.BestSpeed)
	if err != nil {
		return 0, err
	}
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(manifestFiles)+1)
	names = append(names, "backup-manifest.json")
	for name := range manifestFiles {
		names = append(names, name)
	}
	sort.Strings(names)
	copyBuf := make([]byte, 32*1024)
	for _, name := range names {
		srcPath := filepath.Join(stageDir, filepath.FromSlash(name))
		info, sErr := os.Stat(srcPath)
		if sErr != nil {
			_ = tw.Close()
			_ = gz.Close()
			return 0, sErr
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:    name,
			Mode:    0o600,
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
		}); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return 0, err
		}
		f, oErr := os.Open(srcPath)
		if oErr != nil {
			_ = tw.Close()
			_ = gz.Close()
			return 0, oErr
		}
		_, cErr := io.CopyBuffer(tw, f, copyBuf)
		_ = f.Close()
		if cErr != nil {
			_ = tw.Close()
			_ = gz.Close()
			return 0, cErr
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		return 0, err
	}
	return cw.n, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func stageAndVerifyEncryptedStream(ctx context.Context, baseDir string, src io.Reader, passphrase string) (string, *backup.VerifiedArchive, BackupVerifyResult, error) {
	stageDir, err := os.MkdirTemp(baseDir, ".fased-verify-v2-*")
	if err != nil {
		return "", nil, BackupVerifyResult{}, err
	}
	_ = os.Chmod(stageDir, 0o700)
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(stageDir)
		}
	}()

	verified, err := backup.ExtractAndVerifyEncrypted(ctx, src, stageDir, passphrase, IsAllowedBackupStatePath)
	if err != nil {
		return "", nil, BackupVerifyResult{}, err
	}
	if verified.Manifest.Files["core.sqlite"].SHA256 == "" {
		return "", nil, BackupVerifyResult{}, fmt.Errorf("%w: backup missing core.sqlite", backup.ErrArchiveCorrupt)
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
		if isSQLiteStateRelPath(name) {
			res.DatabaseCount++
			dbPath := filepath.Join(stageDir, filepath.FromSlash(name))
			if name == backup.CustodyArchiveEntry {
				if verified.Keybag == nil || len(verified.Keybag.SignerMasterKey) != 32 {
					return "", nil, BackupVerifyResult{}, fmt.Errorf("%w: custody.sqlite present without signer master key in keybag", backup.ErrArchiveCorrupt)
				}
				cMeta, cErr := custody.VerifyCustodySnapshotWithMasterKey(ctx, dbPath, verified.Keybag.SignerMasterKey)
				if cErr != nil {
					return "", nil, BackupVerifyResult{}, fmt.Errorf("%w: %v", backup.ErrArchiveCorrupt, cErr)
				}
				res.CustodyMeta = &backup.CustodyMeta{
					SolanaWallets:     cMeta.SolanaWallets,
					HDRoots:           cMeta.HDRoots,
					EVMWallets:        cMeta.EVMWallets,
					HyperliquidKeys:   cMeta.HyperliquidKeys,
					LighterKeys:       cMeta.LighterKeys,
					VaultWallets:      cMeta.VaultWallets,
					VaultKeysExcluded: verified.Manifest.VaultKeysExcluded,
				}
			} else {
				rep := InspectSQLiteHealth(ctx, dbPath)
				if !rep.Healthy {
					return "", nil, BackupVerifyResult{}, fmt.Errorf("%w: %s failed integrity check (%s)", backup.ErrArchiveCorrupt, name, rep.QuickCheck)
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

	cleanupOnErr = false
	return stageDir, verified, res, nil
}

// VerifyEncryptedBackupStream verifies an encrypted .fasedbackup stream without touching live state.
func (s *Store) VerifyEncryptedBackupStream(ctx context.Context, src io.Reader, passphrase string) (BackupVerifyResult, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return BackupVerifyResult{}, errors.New("state directory unavailable")
	}
	stageDir, verified, res, err := stageAndVerifyEncryptedStream(ctx, s.dir, src, passphrase)
	if stageDir != "" {
		_ = os.RemoveAll(stageDir)
	}
	if verified != nil && verified.Keybag != nil {
		clearKeybag(verified.Keybag)
	}
	return res, err
}

// VerifyEncryptedBackupFile verifies an encrypted .fasedbackup file on disk (used by CLI `backup verify`).
func VerifyEncryptedBackupFile(ctx context.Context, archivePath, passphrase string) (BackupVerifyResult, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return BackupVerifyResult{}, err
	}
	defer f.Close()
	tmpBase, err := os.MkdirTemp("", ".fased-cli-verify-*")
	if err != nil {
		return BackupVerifyResult{}, err
	}
	defer os.RemoveAll(tmpBase)
	_ = os.Chmod(tmpBase, 0o700)
	stageDir, verified, res, err := stageAndVerifyEncryptedStream(ctx, tmpBase, f, passphrase)
	if stageDir != "" {
		_ = os.RemoveAll(stageDir)
	}
	if verified != nil && verified.Keybag != nil {
		clearKeybag(verified.Keybag)
	}
	return res, err
}

func clearKeybag(kb *backup.PortableKeybag) {
	if kb == nil {
		return
	}
	clear(kb.SignerMasterKey)
	for k, v := range kb.AppDEKs {
		clear(v)
		delete(kb.AppDEKs, k)
	}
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
	s.invalidateAllCachedSessions("")
	s.lockAIConnection()
	s.provider.mu.Lock()
	s.provider.accounts = nil
	s.provider.mu.Unlock()
	evictCodexAppServerSessions()
	s.closeCLIMCPBridge()

	s.agentV2Mu.Lock()
	v2 := s.agentV2
	s.agentV2 = nil
	s.agentV2Mu.Unlock()
	if v2 != nil {
		_ = v2.close()
	}

	s.marketDataMu.Lock()
	md := s.marketData
	s.marketData = nil
	s.marketDataMu.Unlock()
	if md != nil {
		_ = md.Close()
	}

	s.integrationsMu.Lock()
	dec := s.decisionSvc
	mcpC := s.mcpClientSvc
	s.decisionSvc = nil
	s.mcpClientSvc = nil
	s.integrationsMu.Unlock()
	if dec != nil {
		_ = dec.Close()
	}
	if mcpC != nil {
		_ = mcpC.Close()
	}

	s.worldIntelMu.Lock()
	wi := s.worldIntelSvc
	s.worldIntelSvc = nil
	s.worldIntelMu.Unlock()
	if wi != nil {
		_ = wi.Close()
	}

	s.predictionsMu.Lock()
	pred := s.predictionsSvc
	s.predictionsSvc = nil
	s.predictionsMu.Unlock()
	if pred != nil {
		_ = pred.Close()
	}

	s.closeHLUserStreams()
	s.closeLighterUserStreams()

	s.automationMu.Lock()
	auto := s.automationSvc
	tg := s.telegramSvc
	s.automationSvc = nil
	s.telegramSvc = nil
	s.automationMu.Unlock()
	if tg != nil {
		_ = tg.Close()
	}
	if auto != nil {
		_ = auto.Close()
	}

	s.quantLabMu.Lock()
	ql := s.quantLabSvc
	s.quantLabSvc = nil
	s.quantLabMu.Unlock()
	if ql != nil {
		_ = ql.Close()
	}

	s.deskMu.Lock()
	dk := s.deskSvc
	s.deskSvc = nil
	s.deskMu.Unlock()
	if dk != nil {
		_ = dk.Close()
	}

	s.tradeMu.Lock()
	tr := s.tradeSvc
	s.tradeSvc = nil
	s.tradeMu.Unlock()
	if tr != nil {
		_ = tr.Close()
	}

	s.solTokensMu.Lock()
	st := s.solTokensSvc
	s.solTokensSvc = nil
	s.solTokensMu.Unlock()
	if st != nil {
		_ = st.Close()
	}

	s.runStoreCloseHooks()
	s.clearStage4Runtime()
	s.closeServiceQuotas()

	// Reset in-memory JSON & wallet caches so restored files load cleanly on first access.
	s.pluginsMu.Lock()
	s.dataPlugins = nil
	s.venueCacheValid = false
	s.venueCacheMissing = false
	s.venueCacheList = nil
	s.venueCacheByID = nil
	s.pluginsMu.Unlock()

	s.quotasMu.Lock()
	s.quotasLoaded = false
	s.quotasCache = nil
	s.quotasDirty = false
	s.quotasClosed = false
	s.quotasMu.Unlock()

	s.walletBalanceCacheMu.Lock()
	s.walletBalanceCache = nil
	s.walletSummaryCache = nil
	s.walletBalanceCacheMu.Unlock()

	s.mcpTokensMu.Lock()
	s.mcpTokensReady = false
	s.mcpTokensMu.Unlock()

	s.authMu.Lock()
	s.sessionAutoLockLoaded = false
	s.authMu.Unlock()
}

// ApplyEncryptedBackupRestore verifies a streamed .fasedbackup archive, swaps all state DBs
// and JSON files atomically, re-seals all App DEKs under this machine's OS Keychain/DPAPI/systemd-creds,
// restores the custody signer vault (if present), and reloads core.sqlite cleanly in-process.
func (s *Store) ApplyEncryptedBackupRestore(ctx context.Context, src io.Reader, passphrase, actor string) (BackupRestoreResult, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return BackupRestoreResult{}, errors.New("state directory unavailable")
	}
	stageDir, verified, summary, err := stageAndVerifyEncryptedStream(ctx, s.dir, src, passphrase)
	if err != nil {
		return BackupRestoreResult{}, err
	}
	defer os.RemoveAll(stageDir)
	defer clearKeybag(verified.Keybag)

	// Step 1: Restore custody vault via signer IPC first (if included), because if step-up or
	// signer re-sealing fails we haven't modified Core state yet.
	custodyRestored := false
	var restoredCustodyMeta *backup.CustodyMeta
	if verified.Manifest.CustodyVaultIncluded {
		cs, cErr := s.custodyBackend()
		if cErr != nil || cs == nil {
			return BackupRestoreResult{}, errors.New("custody signer unavailable to restore wallet vault")
		}
		custodySrc := filepath.Join(stageDir, filepath.FromSlash(backup.CustodyArchiveEntry))
		cf, oErr := os.Open(custodySrc)
		if oErr != nil {
			return BackupRestoreResult{}, oErr
		}
		meta, rErr := cs.RestoreCustodyBackup(ctx, cf, verified.Keybag.SignerMasterKey, actor)
		_ = cf.Close()
		if rErr != nil {
			return BackupRestoreResult{}, fmt.Errorf("restore custody vault: %w", rErr)
		}
		custodyRestored = true
		restoredCustodyMeta = &backup.CustodyMeta{
			SolanaWallets:     meta.SolanaWallets,
			HDRoots:           meta.HDRoots,
			EVMWallets:        meta.EVMWallets,
			HyperliquidKeys:   meta.HyperliquidKeys,
			LighterKeys:       meta.LighterKeys,
			VaultWallets:      meta.VaultWallets,
			VaultKeysExcluded: verified.Manifest.VaultKeysExcluded,
		}
	}

	// Step 2: Close all open non-custody engines & core.sqlite handles cleanly before swapping files.
	s.closeNonCustodyEnginesLocked()
	sqliteutil.UnregisterDB(s.db)
	if s.readDB != nil {
		_ = s.readDB.Close()
		s.readDB = nil
	}
	if s.db != nil {
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
		_ = s.db.Close()
		s.db = nil
	}

	// Step 3: Re-seal all portable App DEKs into this machine's consolidated fased-app-master-key.
	deksResealed := 0
	if verified.Keybag != nil && len(verified.Keybag.AppDEKs) > 0 {
		n, rErr := ResealPortableAppDEKs(ctx, s.dir, s.taskSecretSource(), verified.Keybag.AppDEKs, -1, -1)
		if rErr != nil {
			return BackupRestoreResult{}, rErr
		}
		deksResealed = n
	}

	// Step 4: Atomically copy all staged SQLite DBs & JSONs into s.dir, clearing stale WAL/SHM sidecars.
	restoredCount := 0
	for relPath := range verified.Manifest.Files {
		if relPath == backup.CustodyArchiveEntry {
			continue
		}
		srcPath := filepath.Join(stageDir, filepath.FromSlash(relPath))
		dstPath := filepath.Join(s.dir, filepath.FromSlash(relPath))
		if isSQLiteStateRelPath(relPath) {
			_ = os.Remove(dstPath + "-wal")
			_ = os.Remove(dstPath + "-shm")
		}
		if err := backup.CopyFileAtomicStreaming(srcPath, dstPath, -1, -1); err != nil {
			return BackupRestoreResult{}, fmt.Errorf("restore %s: %w", relPath, err)
		}
		restoredCount++
	}
	_ = os.Remove(filepath.Join(s.dir, "claim-code.json"))

	// Step 5: Reopen core.sqlite + RO pool + reload instanceID, CSRF secret, and OS-protected AI connections.
	dbPath := filepath.Join(s.dir, "core.sqlite")
	newDB, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return BackupRestoreResult{}, fmt.Errorf("reopen restored core.sqlite: %w", err)
	}
	newDB.SetMaxOpenConns(1)
	if _, err := newDB.ExecContext(ctx, `PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA synchronous=FULL;`); err != nil {
		_ = newDB.Close()
		return BackupRestoreResult{}, err
	}
	if err := ensureInstanceKDFColumns(ctx, newDB); err != nil {
		_ = newDB.Close()
		return BackupRestoreResult{}, err
	}
	var newInstanceID string
	if err := newDB.QueryRowContext(ctx, `SELECT instance_id FROM instance WHERE id = 1`).Scan(&newInstanceID); err != nil {
		_ = newDB.Close()
		return BackupRestoreResult{}, err
	}
	s.db = newDB
	s.instanceID = newInstanceID
	if err := s.initCSRFSecret(ctx); err != nil {
		return BackupRestoreResult{}, err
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
	s.syncEndpointInstanceID(newInstanceID)
	s.probeTaskSecrets(ctx)
	s.restoreOSProtectedConnections(ctx)

	return BackupRestoreResult{
		Restored:        true,
		Format:          summary.Format,
		Version:         summary.Version,
		FileCount:       restoredCount,
		AppDEKsResealed: deksResealed,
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
