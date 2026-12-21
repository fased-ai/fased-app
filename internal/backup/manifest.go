package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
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

// SealedSecretJSONFiles are all encrypted/sealed config/secret JSON files in dataDir.
var SealedSecretJSONFiles = []string{
	"ai-credentials.json",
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

// ManifestV2 is written as backup-manifest.json inside fased-backup/2 archives.
type ManifestV2 struct {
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

// StreamEncryptedArchive streams stageDir (manifest.Files + optional keybag.enc + backup-manifest.json)
// through tar -> gzip -> chunked AES-256-GCM directly into dst without buffering the archive in RAM.
func StreamEncryptedArchive(ctx context.Context, dst io.Writer, stageDir string, hdr ArchiveHeader, manifest ManifestV2, passphrase string, keybag *PortableKeybag) (int64, error) {
	ew, streamKey, err := NewEncryptWriter(dst, passphrase, hdr)
	if err != nil {
		return 0, err
	}
	defer clear(streamKey)

	manifest.Format = FormatV2
	manifest.Schema = 2
	if keybag != nil {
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

	manifestRaw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return 0, err
	}
	manifestPath := filepath.Join(stageDir, ManifestEntryName)
	if err := os.WriteFile(manifestPath, append(manifestRaw, '\n'), 0o600); err != nil {
		return 0, err
	}

	names := make([]string, 0, len(manifest.Files)+2)
	names = append(names, ManifestEntryName)
	if manifest.HasKeybag {
		names = append(names, KeybagEntryName)
	}
	for name := range manifest.Files {
		names = append(names, name)
	}
	sort.Strings(names)

	gz, err := gzip.NewWriterLevel(ew, gzip.BestSpeed)
	if err != nil {
		return 0, err
	}
	tw := tar.NewWriter(gz)
	copyBuf := make([]byte, 32*1024)

	for _, name := range names {
		if err := ctx.Err(); err != nil {
			_ = tw.Close()
			_ = gz.Close()
			return 0, err
		}
		srcPath := filepath.Join(stageDir, filepath.FromSlash(name))
		info, sErr := os.Stat(srcPath)
		if sErr != nil {
			_ = tw.Close()
			_ = gz.Close()
			return 0, sErr
		}
		th := &tar.Header{
			Name:    name,
			Mode:    0o600,
			Size:    info.Size(),
			ModTime: info.ModTime().UTC(),
		}
		if err := tw.WriteHeader(th); err != nil {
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

	if err := errors.Join(tw.Close(), gz.Close(), ew.Close()); err != nil {
		return 0, err
	}
	return ew.BytesWritten(), nil
}

// ExtractAndVerifyEncrypted streams a .fasedbackup archive directly into stageDir on disk,
// verifying every AES-GCM chunk, manifest SHA-256 checksum, path allowlist, and keybag.enc.
func ExtractAndVerifyEncrypted(ctx context.Context, src io.Reader, stageDir, passphrase string, isAllowed func(string) bool) (*VerifiedArchive, error) {
	dr, hdr, streamKey, err := NewDecryptReader(src, passphrase)
	if err != nil {
		return nil, err
	}
	defer clear(streamKey)

	gz, err := gzip.NewReader(dr)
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
		if entryCount > MaxArchiveEntries {
			return nil, fmt.Errorf("%w: too many entries", ErrArchiveCorrupt)
		}
		if th.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%w: non-regular entry %s", ErrArchiveCorrupt, th.Name)
		}
		if strings.Contains(th.Name, "\\") {
			return nil, fmt.Errorf("%w: invalid entry name %s", ErrArchiveCorrupt, th.Name)
		}
		name := path.Clean(th.Name)
		if name != th.Name || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "..") {
			return nil, fmt.Errorf("%w: invalid entry path %s", ErrArchiveCorrupt, th.Name)
		}
		if name != ManifestEntryName && name != KeybagEntryName && (isAllowed == nil || !isAllowed(name)) {
			return nil, fmt.Errorf("%w: disallowed entry %s", ErrArchiveCorrupt, name)
		}
		if th.Size < 0 || th.Size > MaxSingleFileBytes {
			return nil, fmt.Errorf("%w: entry size out of bounds %s", ErrArchiveCorrupt, name)
		}
		totalExtracted += th.Size
		if totalExtracted > MaxTotalExtractBytes {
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

	// Ensure the underlying DecryptReader reached its authenticated final chunk cleanly.
	if err := gz.Close(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrArchiveCorrupt, err)
	}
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

	for name, rec := range manifest.Files {
		if name == ManifestEntryName || name == KeybagEntryName || (isAllowed != nil && !isAllowed(name)) {
			return nil, fmt.Errorf("%w: disallowed manifest entry %s", ErrArchiveCorrupt, name)
		}
		got, ok := extracted[name]
		if !ok || got.SHA256 != rec.SHA256 || got.Size != rec.Size {
			return nil, fmt.Errorf("%w: checksum mismatch for %s", ErrArchiveCorrupt, name)
		}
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
		bag, err := OpenKeybag(streamKey, kbRaw)
		if err != nil {
			return nil, err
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
