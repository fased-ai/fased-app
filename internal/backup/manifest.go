package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	// CustodyArchiveEntry is the canonical relative path of custody.sqlite inside archives.
	CustodyArchiveEntry = "signer-vault/custody.sqlite"
	// MaxArchiveEntries bounds tar entry count during extraction.
	MaxArchiveEntries = 512
	// MaxSingleFileBytes bounds any single extracted file (2 GiB).
	MaxSingleFileBytes int64 = 2 * 1024 * 1024 * 1024
	// MaxTotalExtractBytes bounds total uncompressed extracted bytes (4 GiB).
	MaxTotalExtractBytes int64 = 4 * 1024 * 1024 * 1024
)

// NonSecretUserJSONFiles are all plaintext user/config state JSON files in dataDir.
var NonSecretUserJSONFiles = []string{
	"address-book.json",
	"wallet-clusters.json",
	"watched-wallets.json",
	"service-quotas.json",
	"wen-hub-curves.json",
	"cloud-state.json",
	"predictions/wallet-config.json",
	"server-config.json",
	"model-manifest.json",
}

// SealedSecretJSONFiles includes protected configuration excluded from zero-secret exports.
var SealedSecretJSONFiles = []string{
	"ai-credentials.json",
	"ai-roles.json", // Instance-bound account and model preferences, never a grant.
	"data-plugins.json",
	"venue-accounts.json",
	"venue-accounts.json.pending",
	"rocketx-config.json",
	"jupiter-config.json",
	"helius-admin.json",
	"predictions/l2-creds.json",
}

// AppDEKSpec maps each application DEK file to its consolidated HKDF purpose.
type AppDEKSpec struct {
	RelPath   string
	Purpose   string
	RequireOS bool
}

// AppDEKSpecs lists all 8 portable application DEK files wrapped in keybag.enc.
var AppDEKSpecs = []AppDEKSpec{
	{RelPath: "ai-vault.key", Purpose: "fased-ai-credentials-key:v1", RequireOS: false},
	{RelPath: "data-plugins.key.sealed", Purpose: "fased-data-plugins-key:v1", RequireOS: false},
	{RelPath: "automation/automation.key", Purpose: "fased-automation-key:v1", RequireOS: false},
	{RelPath: "integrations/integrations.key", Purpose: "fased-integrations-key:v1", RequireOS: false},
	{RelPath: "mining/salt-master.key", Purpose: "fased-wen-lv1x-salts:v1", RequireOS: false},
	{RelPath: "hub/author.key", Purpose: "fased-hub-author-key:v1", RequireOS: false},
	{RelPath: "cex/cex.key", Purpose: "fased-cex-master-key:v1", RequireOS: false},
	{RelPath: "swarm/swarm.key", Purpose: "fased-swarm-seed-key:v1", RequireOS: false},
}

// IsAllowedStateJSONPath reports whether relPath is a canonical JSON file allowed in backup/restore.
func IsAllowedStateJSONPath(relPath string) bool {
	for _, p := range NonSecretUserJSONFiles {
		if relPath == p {
			return true
		}
	}
	for _, p := range SealedSecretJSONFiles {
		if relPath == p {
			return true
		}
	}
	return false
}

// FileRecord stores SHA-256 and byte size for each archived file.
type FileRecord struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Delivery records the last completed encrypted download. Keep the on-disk
// names compatible with profiles created before backup freshness moved here.
type Delivery struct {
	LastBackupAt      int64  `json:"lastBackupAt"`
	Mode              string `json:"mode"`
	CustodyIncluded   bool   `json:"custodyIncluded"`
	VaultKeysExcluded bool   `json:"vaultKeysExcluded,omitempty"`
	WalletCount       int    `json:"walletCount"`
	Version           string `json:"version"`
}

const deliveryKey = "backup_status_json"

func LastDelivery(ctx context.Context, db *sql.DB) Delivery {
	var rec Delivery
	var raw []byte
	if db == nil || db.QueryRowContext(ctx, "SELECT v FROM instance_security_meta WHERE k=?", deliveryKey).Scan(&raw) != nil ||
		json.Unmarshal(raw, &rec) != nil || rec.LastBackupAt <= 0 {
		return Delivery{}
	}
	return rec
}

func (rec Delivery) Save(ctx context.Context, db *sql.DB) error {
	raw, err := json.Marshal(rec)
	if err == nil {
		_, err = db.ExecContext(ctx, "INSERT OR REPLACE INTO instance_security_meta(k,v) VALUES(?,?)", deliveryKey, raw)
	}
	return err
}

func (rec Delivery) Freshness(wallets int, now time.Time) (int, string) {
	switch {
	case rec.LastBackupAt == 0:
		return 0, "never_backed_up"
	case wallets > rec.WalletCount:
		return wallets - rec.WalletCount, "new_wallets"
	case now.Sub(time.UnixMilli(rec.LastBackupAt)) > 30*24*time.Hour:
		return 0, "older_than_30d"
	case wallets > 0 && !rec.CustodyIncluded:
		return 0, "custody_not_backed_up"
	}
	return 0, ""
}

type ManifestV1 struct {
	Schema               int               `json:"schema"`
	Version              string            `json:"version"`
	CreatedAt            int64             `json:"createdAt"`
	Files                map[string]string `json:"files"`
	HasAIVault           bool              `json:"hasAiVault"`
	CustodyVaultIncluded bool              `json:"custodyVaultIncluded"`
}

// ManifestV2 is written as backup-manifest.json inside fased-backup/2 archives.
type ManifestV2 struct {
	ProtectedSigner      bool                  `json:"protectedSigner,omitempty"`
	Format               string                `json:"format"`
	Schema               int                   `json:"schema"`
	Version              string                `json:"version"`
	CreatedAt            int64                 `json:"createdAt"`
	Mode                 string                `json:"mode"`
	HasAIVault           bool                  `json:"hasAiVault"`
	CustodyVaultIncluded bool                  `json:"custodyVaultIncluded"`
	VaultKeysExcluded    bool                  `json:"vaultKeysExcluded,omitempty"`
	MarketDataIncluded   bool                  `json:"marketDataIncluded,omitempty"`
	HasKeybag            bool                  `json:"hasKeybag"`
	KeybagSHA256         string                `json:"keybagSha256,omitempty"`
	CustodyMeta          *CustodyMeta          `json:"custodyMeta,omitempty"`
	Files                map[string]FileRecord `json:"files"`
}

// VerifiedArchive represents a decrypted, checksum-verified backup staged on disk.
type VerifiedArchive struct {
	Header    ArchiveHeader
	Manifest  ManifestV2
	Keybag    *PortableKeybag
	Extracted map[string]FileRecord
}

// FileSHA256 streams a file to compute its SHA-256 hex digest and size without RAM buffering.
func FileSHA256(filePath string) (string, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// CopyFileAtomicStreaming copies srcPath to dstPath via temp+fsync+rename using a 32 KiB buffer.
func CopyFileAtomicStreaming(srcPath, dstPath string, uid, gid int) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return err
	}
	if uid >= 0 && gid >= 0 {
		_ = os.Chown(filepath.Dir(dstPath), uid, gid)
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".restore-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if uid >= 0 && gid >= 0 {
		_ = tmp.Chown(uid, gid)
	}
	buf := make([]byte, 32*1024)
	if _, err := io.CopyBuffer(tmp, in, buf); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		return err
	}
	cleanup = false
	_ = os.Chmod(dstPath, 0o600)
	if df, dErr := os.Open(filepath.Dir(dstPath)); dErr == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	return nil
}

// NewStage gives export, verification and restore their own private directory.
// The cleanup closure captures only that directory, never a caller-supplied path.
func NewStage(parent string) (string, func(), error) {
	dir, err := os.MkdirTemp(parent, ".fased-backup-*")
	if err != nil {
		return "", nil, err
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

// Inventory contains only files staged for this export. Refresh a record
// after normalizing secrets or vacuuming a scrubbed database.
type Inventory map[string]FileRecord

func (files Inventory) Record(dir, rel string) error {
	sum, size, err := FileSHA256(filepath.Join(dir, filepath.FromSlash(rel)))
	if err == nil {
		files[rel] = FileRecord{SHA256: sum, Size: size}
	}
	return err
}

// StageState uses the host's selected partitions and SQLite snapshot operation.
// Only absent optional files can be skipped.
func StageState(ctx context.Context, dir, stage string, dbs []string, sealed bool, fallback string, snapshot func(context.Context, string, string) error) (Inventory, error) {
	files := Inventory{}
	stageFile := func(rel string, db bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		src := filepath.Join(dir, filepath.FromSlash(rel))
		info, err := os.Lstat(src)
		if rel == "server-config.json" && strings.TrimSpace(fallback) != "" && (errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular()) {
			src = fallback
			info, err = os.Lstat(src)
		}
		if errors.Is(err, os.ErrNotExist) && rel != "core.sqlite" {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("backup source %s is not a regular file", rel)
		}
		dst := filepath.Join(stage, filepath.FromSlash(rel))
		if db {
			if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
				return err
			}
			err = snapshot(ctx, src, dst)
		} else {
			err = CopyFileAtomicStreaming(src, dst, -1, -1)
		}
		if err != nil {
			return err
		}
		return files.Record(stage, rel)
	}
	for _, name := range dbs {
		if err := stageFile(name, true); err != nil {
			return nil, err
		}
	}
	names := NonSecretUserJSONFiles
	if sealed {
		names = slices.Concat(names, SealedSecretJSONFiles)
	}
	for _, name := range names {
		if err := stageFile(name, false); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (files Inventory) FullManifest(version string, created int64, excludeVault, market bool) ManifestV2 {
	_, ai := files["ai-credentials.json"]
	return ManifestV2{Format: FormatV2, Schema: 2, Version: version, CreatedAt: created, Mode: "full",
		HasAIVault: ai, VaultKeysExcluded: excludeVault, MarketDataIncluded: market, Files: files}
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

// StreamPlainArchive preserves the schema 1 reader contract. Only legacy
// offline exports may include sealed files or a separate custody snapshot.
func StreamPlainArchive(ctx context.Context, dst io.Writer, stage string, files Inventory, version string, created int64, zeroSecrets bool) (int64, ManifestV1, error) {
	if zeroSecrets {
		if err := ScrubZeroSecretsSnapshot(ctx, stage); err != nil {
			return 0, ManifestV1{}, err
		}
	}
	manifest := ManifestV1{Schema: 1, Version: version, CreatedAt: created, Files: make(map[string]string, len(files))}
	names := []string{ManifestEntryName}
	for rel, record := range files {
		if zeroSecrets {
			if rel == CustodyArchiveEntry || slices.Contains(SealedSecretJSONFiles, rel) {
				continue
			}
			if err := files.Record(stage, rel); err != nil {
				return 0, ManifestV1{}, err
			}
			record = files[rel]
		}
		manifest.Files[rel] = record.SHA256
		names = append(names, rel)
	}
	_, manifest.HasAIVault = manifest.Files["ai-credentials.json"]
	_, manifest.CustodyVaultIncluded = manifest.Files[CustodyArchiveEntry]
	cw := &countingWriter{w: dst}
	if err := writeArchive(ctx, cw, stage, manifest, names); err != nil {
		return 0, ManifestV1{}, err
	}
	return cw.n, manifest, nil
}

// writeArchive owns framing and checks cancellation through the last write.
func writeArchive(ctx context.Context, dst io.Writer, dir string, manifest any, names []string) (err error) {
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, ManifestEntryName), append(raw, '\n'), 0600); err != nil {
		return err
	}
	sort.Strings(names)
	gz, err := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	defer func() { err = errors.Join(err, tw.Close(), gz.Close(), ctx.Err()) }()
	for _, name := range names {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = writeEntry(tw, dir, name); err != nil {
			return err
		}
	}
	return nil
}

func writeEntry(tw *tar.Writer, dir, name string) error {
	f, err := os.Open(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: info.Size(), ModTime: info.ModTime().UTC()}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// StreamEncryptedArchive streams stageDir (manifest.Files + optional keybag.enc + backup-manifest.json)
// through tar -> gzip -> chunked AES-256-GCM directly into dst without buffering the archive in RAM.
func StreamEncryptedArchive(ctx context.Context, dst io.Writer, stageDir string, manifest ManifestV2, passphrase string, keybag *PortableKeybag) (int64, error) {
	hdr := ArchiveHeader{AppVersion: manifest.Version, CreatedAt: manifest.CreatedAt, Mode: manifest.Mode,
		CustodyIncluded: manifest.CustodyVaultIncluded, VaultKeysExcluded: manifest.VaultKeysExcluded, MarketDataHistory: manifest.MarketDataIncluded}
	ew, streamKey, err := NewEncryptWriter(dst, passphrase, hdr)
	if err != nil {
		return 0, err
	}
	defer clear(streamKey)

	manifest.Format = FormatV2
	manifest.Schema = 2
	if keybag != nil {
		manifest.ProtectedSigner = len(keybag.SignerBundle) > 0
		kbRaw, kbErr := SealKeybag(streamKey, *keybag)
		if kbErr != nil {
			return 0, kbErr
		}
		kbPath := filepath.Join(stageDir, KeybagEntryName)
		if wErr := os.WriteFile(kbPath, kbRaw, 0o600); wErr != nil {
			return 0, wErr
		}
		kbSum := sha256.Sum256(kbRaw)
		manifest.HasKeybag = true
		manifest.KeybagSHA256 = hex.EncodeToString(kbSum[:])
	}

	names := make([]string, 0, len(manifest.Files)+2)
	names = append(names, ManifestEntryName)
	if manifest.HasKeybag {
		names = append(names, KeybagEntryName)
	}
	for name := range manifest.Files {
		names = append(names, name)
	}
	if err := writeArchive(ctx, ew, stageDir, manifest, names); err != nil {
		return 0, err
	}
	if err := errors.Join(ew.Close(), ctx.Err()); err != nil {
		return 0, err
	}
	return ew.BytesWritten(), nil
}

// extractEntries stages both formats with the same path, type and checksum
// checks. Schema 1 predates the aggregate limits and has no keybag.
func extractEntries(ctx context.Context, src io.Reader, stageDir string, isAllowed func(string) bool, encrypted bool) (Inventory, error) {
	gz, err := gzip.NewReader(src)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArchiveCorrupt, err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	extracted := make(map[string]FileRecord)
	copyBuf := make([]byte, 32*1024)
	var totalExtracted int64
	entryCount := 0

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		th, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrArchiveCorrupt, nextErr)
		}
		entryCount++
		if encrypted && entryCount > MaxArchiveEntries {
			return nil, fmt.Errorf("%w: too many entries", ErrArchiveCorrupt)
		}
		if th.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%w: non-regular entry %s", ErrArchiveCorrupt, th.Name)
		}
		if strings.Contains(th.Name, "\\") {
			return nil, fmt.Errorf("%w: unexpected archive entry: %s", ErrArchiveCorrupt, th.Name)
		}
		name := path.Clean(th.Name)
		if name != th.Name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "..") {
			return nil, fmt.Errorf("%w: unexpected archive entry: %s", ErrArchiveCorrupt, th.Name)
		}
		if name != ManifestEntryName && !(encrypted && name == KeybagEntryName) && (isAllowed == nil || !isAllowed(name)) {
			return nil, fmt.Errorf("%w: unexpected archive entry: %s", ErrArchiveCorrupt, name)
		}
		if th.Size < 0 || th.Size > MaxSingleFileBytes {
			return nil, fmt.Errorf("%w: entry size out of bounds %s", ErrArchiveCorrupt, name)
		}
		totalExtracted += th.Size
		if encrypted && totalExtracted > MaxTotalExtractBytes {
			return nil, fmt.Errorf("%w: total extracted size exceeds limit", ErrArchiveCorrupt)
		}
		if _, dup := extracted[name]; dup {
			return nil, fmt.Errorf("%w: duplicate entry %s", ErrArchiveCorrupt, name)
		}

		dstPath := filepath.Join(stageDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
			return nil, err
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		n, copyErr := io.CopyBuffer(io.MultiWriter(out, h), io.LimitReader(tr, MaxSingleFileBytes+1), copyBuf)
		closeErr := out.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			return nil, err
		}
		if n != th.Size {
			return nil, fmt.Errorf("%w: truncated entry %s", ErrArchiveCorrupt, name)
		}
		extracted[name] = FileRecord{
			SHA256: hex.EncodeToString(h.Sum(nil)),
			Size:   n,
		}
	}

	// tar EOF precedes gzip's checksum and size trailer. Close alone does
	// not validate it. No Fased writer appends data after the tar terminator.
	var extra [1]byte
	if n, err := gz.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: corrupt gzip trailer", ErrArchiveCorrupt)
	}
	return extracted, nil
}

// ExtractAndVerifyPlain authenticates no sender. Validate the complete
// schema 1 inventory before the CLI opens any staged database.
func ExtractAndVerifyPlain(ctx context.Context, src io.Reader, stage string, allowed func(string) bool) (ManifestV1, error) {
	files, err := extractEntries(ctx, src, stage, allowed, false)
	if err != nil {
		return ManifestV1{}, err
	}
	raw, err := os.ReadFile(filepath.Join(stage, ManifestEntryName))
	if err != nil {
		return ManifestV1{}, errors.New("backup archive is missing backup-manifest.json")
	}
	var manifest ManifestV1
	if json.Unmarshal(raw, &manifest) != nil || manifest.Schema != 1 || manifest.Files["core.sqlite"] == "" {
		return ManifestV1{}, errors.New("invalid backup-manifest.json")
	}
	delete(files, ManifestEntryName)
	for name, sum := range manifest.Files {
		if rec, ok := files[name]; !ok || rec.SHA256 != sum {
			return ManifestV1{}, fmt.Errorf("checksum mismatch for %s in backup archive", name)
		}
		delete(files, name)
	}
	for name := range files {
		return ManifestV1{}, fmt.Errorf("%s missing from backup manifest", name)
	}
	return manifest, nil
}

// ExtractAndVerifyEncrypted streams a .fasedbackup archive directly into stageDir on disk,
// verifying every AES-GCM chunk, manifest SHA-256 checksum, path allowlist, and keybag.enc.
func ExtractAndVerifyEncrypted(ctx context.Context, src io.Reader, stageDir, passphrase string, isAllowed func(string) bool) (*VerifiedArchive, error) {
	return ExtractForOffline(ctx, src, stageDir, passphrase, isAllowed, nil)
}

// ExtractForOffline routes historical keys directly to an offline recovery
// consumer. The live application never registers such a consumer.
func ExtractForOffline(ctx context.Context, src io.Reader, stageDir, passphrase string, isAllowed func(string) bool, legacy func([]byte) error) (*VerifiedArchive, error) {
	dr, hdr, streamKey, err := NewDecryptReader(src, passphrase)
	if err != nil {
		return nil, err
	}
	defer clear(streamKey)

	extracted, err := extractEntries(ctx, dr, stageDir, isAllowed, true)
	if err != nil {
		return nil, err
	}
	// Require the authenticated end of the encrypted stream too.
	var drain [1]byte
	if n, dErr := dr.Read(drain[:]); n > 0 || (dErr != nil && !errors.Is(dErr, io.EOF)) {
		return nil, ErrArchiveCorrupt
	}

	manifestRaw, err := os.ReadFile(filepath.Join(stageDir, ManifestEntryName))
	if err != nil {
		return nil, fmt.Errorf("%w: missing %s", ErrArchiveCorrupt, ManifestEntryName)
	}
	var manifest ManifestV2
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil || manifest.Format != FormatV2 || manifest.Schema != 2 || manifest.Files["core.sqlite"].SHA256 == "" {
		return nil, fmt.Errorf("%w: invalid %s", ErrArchiveCorrupt, ManifestEntryName)
	}

	if _, present := extracted[KeybagEntryName]; present != manifest.HasKeybag {
		return nil, fmt.Errorf("%w: inconsistent keybag entry", ErrArchiveCorrupt)
	}
	for name := range extracted {
		if name != ManifestEntryName && name != KeybagEntryName {
			if _, ok := manifest.Files[name]; !ok {
				return nil, fmt.Errorf("%w: unlisted archive entry %s", ErrArchiveCorrupt, name)
			}
		}
	}
	for name, rec := range manifest.Files {
		if name == ManifestEntryName || name == KeybagEntryName || (isAllowed != nil && !isAllowed(name)) {
			return nil, fmt.Errorf("%w: disallowed manifest entry %s", ErrArchiveCorrupt, name)
		}
		got, ok := extracted[name]
		if !ok || got.SHA256 != rec.SHA256 || got.Size != rec.Size {
			return nil, fmt.Errorf("%w: checksum mismatch for %s", ErrArchiveCorrupt, name)
		}
	}

	if manifest.CustodyVaultIncluded && !manifest.ProtectedSigner && legacy == nil {
		return nil, errors.New("legacy signer backup requires offline CLI recovery")
	}
	if !manifest.CustodyVaultIncluded || manifest.ProtectedSigner {
		legacy = nil
	}
	var keybag *PortableKeybag
	if manifest.HasKeybag {
		kbRec, ok := extracted[KeybagEntryName]
		if !ok || kbRec.SHA256 != manifest.KeybagSHA256 {
			return nil, fmt.Errorf("%w: keybag checksum mismatch", ErrArchiveCorrupt)
		}
		kbRaw, err := os.ReadFile(filepath.Join(stageDir, KeybagEntryName))
		if err != nil {
			return nil, err
		}
		bag, err := openKeybag(streamKey, kbRaw, legacy)
		if err != nil {
			return nil, err
		}
		if manifest.ProtectedSigner != (len(bag.SignerBundle) > 0) {
			bag.Clear()
			return nil, ErrArchiveCorrupt
		}
		keybag = &bag
	}

	return &VerifiedArchive{
		Header:    hdr,
		Manifest:  manifest,
		Keybag:    keybag,
		Extracted: extracted,
	}, nil
}
