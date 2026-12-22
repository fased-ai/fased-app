package custody

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/vault"
)

const (
	sealedMasterKeyName = "signer-master.key.sealed"
	systemdKEKCredName  = "fased-signer-kek"
	masterKeyWrapAAD    = "fased-signer-master-kek:v1"
	KEKSystemdCreds     = "systemd-creds"
	KEKOSKeychain       = "os-keychain"
	KEKFileDevOnly      = "file-dev-only"
)

type sealedMasterKeyEnvelope struct {
	Version       int    `json:"version"`
	KEKProtection string `json:"kekProtection"`
	Nonce         []byte `json:"nonce"`
	Ciphertext    []byte `json:"ciphertext"`
}

// custodyKEKInstanceID derives a canonical, path-separator-free identifier safe for
// Linux Secret Service, macOS Keychain, and Windows DPAPI.
func custodyKEKInstanceID(dir string) string {
	sum := sha256.Sum256([]byte("fased-signer-kek-instance:v1\x00" + filepath.Clean(dir)))
	return "fased-signer-" + hex.EncodeToString(sum[:16])
}

func allowedCredDir(credDir string) bool {
	if !filepath.IsAbs(credDir) || filepath.Clean(credDir) != credDir {
		return false
	}
	if strings.HasPrefix(credDir, "/run/credentials/") {
		return true
	}
	if runtime.GOOS == "linux" {
		userPrefix := fmt.Sprintf("/run/user/%d/credentials/", os.Geteuid())
		if strings.HasPrefix(credDir, userPrefix) {
			return true
		}
	}
	return false
}

// Offline import and export have the same release policy as the daemon.
func requiresProtectedKEK(cfg Config) bool {
	return onchain.IsReleaseBuild() || cfg.RequireOSKEK || (cfg.DaemonMode && !cfg.FixtureMode && !cfg.AllowInsecureDevKEK)
}

func resolveSigningKEK(ctx context.Context, dir string, cfg Config, allowCreate bool) ([]byte, string, error) {
	requireProtected := requiresProtectedKEK(cfg)
	if credDir := strings.TrimSpace(os.Getenv("CREDENTIALS_DIRECTORY")); credDir != "" {
		if !allowedCredDir(credDir) {
			return nil, "", errors.New("CREDENTIALS_DIRECTORY outside trusted systemd credential path")
		}
		credPath := filepath.Join(credDir, systemdKEKCredName)
		raw, err := readCredentialRegularFile(credPath, 4096, true)
		if err != nil || len(raw) == 0 {
			return nil, "", fmt.Errorf("%w: systemd credential %s unavailable: %v", ErrProtectedKEKUnavailable, systemdKEKCredName, err)
		}
		defer clear(raw)
		h := sha256.New()
		h.Write([]byte("fased-signer-kek:systemd-v1\x00"))
		h.Write(raw)
		kek := h.Sum(nil)
		return kek, KEKSystemdCreds, nil
	}

	var srcErr error
	if !cfg.FixtureMode || cfg.KEKSource != nil {
		src := cfg.KEKSource
		if src == nil {
			src = providersecrets.Native{}
		}
		// Released per-directory keys are read only after validating a sealed envelope.
		key, err := src.Key(ctx, providersecrets.SignerKEKName, allowCreate)
		if err == nil && len(key) == masterKeyBytes {
			return key, KEKOSKeychain, nil
		}
		if key != nil {
			clear(key)
		}
		if err != nil {
			srcErr = err
		} else {
			srcErr = errors.New("invalid OS KEK key length")
		}
		if cfg.RequireOSKEK && srcErr != nil {
			return nil, "", fmt.Errorf("%w: %w", ErrProtectedKEKUnavailable, srcErr)
		}
	}

	if requireProtected {
		if srcErr != nil {
			return nil, "", fmt.Errorf("%w: %w", ErrProtectedKEKUnavailable, srcErr)
		}
		return nil, "", ErrProtectedKEKUnavailable
	}
	return nil, KEKFileDevOnly, nil
}

// ProbeOSKEKAvailable reports whether a non-plaintext OS KEK (systemd-creds or OS keychain)
// is reachable for dataDir without creating new keychain entries or leaving plaintext key files on disk.
func ProbeOSKEKAvailable(ctx context.Context, dataDir string) bool {
	vaultDir := filepath.Join(strings.TrimSpace(dataDir), vaultDirName)
	kek, _, err := resolveSigningKEK(ctx, vaultDir, Config{DataDir: dataDir, DaemonMode: true, RequireOSKEK: true}, false)
	if kek != nil {
		clear(kek)
		return true
	}
	return errors.Is(err, providersecrets.ErrMissing)
}

func readCredentialRegularFile(path string, maxBytes int64, allowSystemdACL bool) ([]byte, error) {
	f, err := openNoFollowReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("credential must be a regular non-symlink file")
	}
	if err := verifyCredentialOwner(info); err != nil {
		return nil, err
	}
	if info.Size() <= 0 || info.Size() > maxBytes {
		return nil, errors.New("credential file empty or oversized")
	}
	if runtime.GOOS != "windows" {
		perm := info.Mode().Perm()
		if perm&0o077 != 0 {
			// On Linux systemd LoadCredential, a root-owned 0440 credential file carries an
			// exact POSIX ACL mask granting read-only access solely to the service UID.
			// Generic 0440/0640 group-readable files without exactServiceACL are strictly rejected.
			if allowSystemdACL && perm == 0o440 {
				if aclErr := verifySystemdCredentialACL(f); aclErr != nil {
					return nil, aclErr
				}
			} else {
				return nil, errors.New("credential file permissions too permissive")
			}
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(raw)) > maxBytes {
		clear(raw)
		return nil, errors.New("credential read failed or oversized")
	}
	return raw, nil
}

func writePrivateAtomicFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".fsk-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if df, dErr := os.Open(dir); dErr == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	cleanup = false
	return nil
}

func sealMasterKeyEnvelope(sealedPath, protection string, kek, masterKey []byte) error {
	nonce, err := vault.RandomBytes(12)
	if err != nil {
		return err
	}
	ct, err := vault.SealAESGCM(kek, nonce, masterKey, []byte(masterKeyWrapAAD))
	if err != nil {
		return err
	}
	env := sealedMasterKeyEnvelope{
		Version:       1,
		KEKProtection: protection,
		Nonce:         nonce,
		Ciphertext:    ct,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return writePrivateAtomicFile(sealedPath, append(raw, '\n'))
}

func openSealedMasterKeyWithLegacyKEKs(ctx context.Context, dir string, cfg Config, env sealedMasterKeyEnvelope) ([]byte, bool) {
	if strings.TrimSpace(os.Getenv("CREDENTIALS_DIRECTORY")) != "" || (cfg.FixtureMode && cfg.KEKSource == nil) {
		return nil, false
	}
	src := cfg.KEKSource
	if src == nil {
		src = providersecrets.Native{}
	}
	candidates := []string{custodyKEKInstanceID(dir)}
	if runtime.GOOS == "linux" && cfg.KEKSource == nil {
		candidates = append(candidates, dir)
	}
	for _, id := range candidates {
		legacyK, lErr := src.Key(ctx, id, false)
		if lErr != nil || len(legacyK) != masterKeyBytes {
			if legacyK != nil {
				clear(legacyK)
			}
			continue
		}
		plain, oErr := vault.OpenAESGCM(legacyK, env.Nonce, env.Ciphertext, []byte(masterKeyWrapAAD))
		clear(legacyK)
		if oErr == nil && len(plain) == masterKeyBytes {
			return plain, true
		}
		if plain != nil {
			clear(plain)
		}
	}
	return nil, false
}

// ResealMasterKey writes an existing 32-byte signer master key into signerDataDir/signer-vault,
// sealing it under the current machine's canonical fased-signer-kek (systemd-creds or OS keychain)
// whenever available and removing any stale plaintext signer-master.key file.
func ResealMasterKey(ctx context.Context, signerDataDir string, cfg Config, rawMasterKey []byte) (string, error) {
	if len(rawMasterKey) != masterKeyBytes {
		return "", errors.New("signer master key must be 32 bytes")
	}
	vaultDir := filepath.Join(strings.TrimSpace(signerDataDir), vaultDirName)
	if err := os.MkdirAll(vaultDir, 0o700); err != nil {
		return "", err
	}
	kek, protection, err := resolveSigningKEK(ctx, vaultDir, cfg, true)
	if err != nil {
		return "", err
	}
	defer func() {
		if kek != nil {
			clear(kek)
		}
	}()
	// The keyring may return a key after the restore was cancelled.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	sealedPath := filepath.Join(vaultDir, sealedMasterKeyName)
	legacyPath := filepath.Join(vaultDir, masterKeyName)
	if kek != nil {
		if err := sealMasterKeyEnvelope(sealedPath, protection, kek, rawMasterKey); err != nil {
			return "", err
		}
		_ = os.Remove(legacyPath)
		return protection, nil
	}
	if requiresProtectedKEK(cfg) {
		return "", ErrProtectedKEKUnavailable
	}
	if err := writePrivateAtomicFile(legacyPath, rawMasterKey); err != nil {
		return "", err
	}
	_ = os.Remove(sealedPath)
	return KEKFileDevOnly, nil
}

// LoadMasterKeyFromDir unwraps the existing 32-byte signer master key from signerDataDir/signer-vault
// without creating a new key if absent (used by offline CLI full encrypted backup).
func LoadMasterKeyFromDir(ctx context.Context, signerDataDir string, cfg Config) ([]byte, string, error) {
	vaultDir := filepath.Join(strings.TrimSpace(signerDataDir), vaultDirName)
	return loadExistingMasterKeyWithKEK(ctx, vaultDir, cfg)
}

// AcquireSignerLock acquires the single-instance vault lock in signerDataDir/signer-vault
// so offline CLI restore cannot race with a live fased-signer process.
func AcquireSignerLock(signerDataDir string) (func(), error) {
	vaultDir := filepath.Join(strings.TrimSpace(signerDataDir), vaultDirName)
	if err := os.MkdirAll(vaultDir, 0o700); err != nil {
		return nil, err
	}
	f, err := acquireVaultLock(vaultDir)
	if err != nil {
		return nil, err
	}
	return func() { releaseVaultLock(f) }, nil
}

func loadOrCreateMasterKeyWithKEK(ctx context.Context, dir string, cfg Config) ([]byte, string, error) {
	return loadMasterKeyWithKEK(ctx, dir, cfg, true)
}

func loadExistingMasterKeyWithKEK(ctx context.Context, dir string, cfg Config) ([]byte, string, error) {
	return loadMasterKeyWithKEK(ctx, dir, cfg, false)
}

func loadMasterKeyWithKEK(ctx context.Context, dir string, cfg Config, createIfMissing bool) ([]byte, string, error) {
	return loadMasterKeyAt(ctx, dir, cfg, createIfMissing, filepath.Join(dir, sealedMasterKeyName))
}

// recoverRestoreSeal runs under the vault lock, before any key or database
// creation. A pending envelope is usable only with the database it authenticates.
func recoverRestoreSeal(ctx context.Context, dir string, cfg Config) error {
	live := filepath.Join(dir, sealedMasterKeyName)
	pending := live + ".pending"
	if _, err := os.Lstat(pending); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	db := filepath.Join(dir, custodyDBName)
	if info, err := os.Lstat(db); err != nil || !info.Mode().IsRegular() {
		return errors.New("interrupted signer restore: missing custody database, verify and restore the encrypted backup offline")
	}
	for _, path := range []string{live, pending} {
		key, _, err := loadMasterKeyAt(ctx, dir, cfg, false, path)
		if err != nil {
			continue
		}
		_, err = VerifyCustodySnapshotWithMasterKey(ctx, db, key)
		clear(key)
		if err != nil {
			continue
		}
		if path == live {
			return os.Remove(pending)
		}
		return os.Rename(pending, live)
	}
	return errors.New("interrupted signer restore: cannot authenticate custody database, check keyring or restore verified backup offline")
}

func loadMasterKeyAt(ctx context.Context, dir string, cfg Config, createIfMissing bool, sealedPath string) ([]byte, string, error) {
	legacyPath := filepath.Join(dir, masterKeyName)
	_, sealedStatErr := os.Stat(sealedPath)
	sealedExists := sealedStatErr == nil
	kek, protection, err := resolveSigningKEK(ctx, dir, cfg, createIfMissing && !sealedExists)
	if err != nil && !(sealedExists && errors.Is(err, providersecrets.ErrMissing)) {
		return nil, "", err
	}
	defer func() {
		if kek != nil {
			clear(kek)
		}
	}()

	if rawSealed, sErr := readCredentialRegularFile(sealedPath, 64*1024, false); sErr == nil {
		var env sealedMasterKeyEnvelope
		jErr := json.Unmarshal(rawSealed, &env)
		clear(rawSealed)
		if jErr != nil || env.Version != 1 || len(env.Nonce) != 12 {
			clear(env.Nonce)
			clear(env.Ciphertext)
			return nil, "", errors.New("corrupt sealed signer master key")
		}
		if kek != nil {
			if masterKey, oErr := vault.OpenAESGCM(kek, env.Nonce, env.Ciphertext, []byte(masterKeyWrapAAD)); oErr == nil && len(masterKey) == masterKeyBytes {
				clear(env.Nonce)
				clear(env.Ciphertext)
				_ = os.Chmod(sealedPath, 0o600)
				return masterKey, protection, nil
			}
		}
		// Keep the original envelope readable by the released signer on rollback.
		if masterKey, ok := openSealedMasterKeyWithLegacyKEKs(ctx, dir, cfg, env); ok {
			clear(env.Nonce)
			clear(env.Ciphertext)
			_ = os.Chmod(sealedPath, 0o600)
			return masterKey, KEKOSKeychain, nil
		}
		clear(env.Nonce)
		clear(env.Ciphertext)
		if err != nil {
			return nil, "", err
		}
		if kek == nil {
			return nil, "", fmt.Errorf("signer master key is sealed by %s, but KEK is unavailable", firstStr(env.KEKProtection, "protected-kek"))
		}
		return nil, "", errors.New("failed to unwrap sealed signer master key with current KEK")
	} else if sealedExists || !errors.Is(sErr, os.ErrNotExist) {
		return nil, "", sErr
	}

	if sealedPath != filepath.Join(dir, sealedMasterKeyName) {
		return nil, "", os.ErrNotExist
	}
	// Check for unsealed dev key (either reuse as dev-only or upgrade into sealed envelope if KEK is present).
	if rawLegacy, lErr := readCredentialRegularFile(legacyPath, masterKeyBytes, false); lErr == nil {
		if len(rawLegacy) != masterKeyBytes {
			clear(rawLegacy)
			return nil, "", errors.New("corrupt signer master key")
		}
		_ = os.Chmod(legacyPath, 0o600)
		if kek != nil {
			if sealErr := sealMasterKeyEnvelope(sealedPath, protection, kek, rawLegacy); sealErr != nil {
				clear(rawLegacy)
				return nil, "", sealErr
			}
			_ = os.Remove(legacyPath)
			return rawLegacy, protection, nil
		}
		if requiresProtectedKEK(cfg) {
			clear(rawLegacy)
			return nil, "", ErrProtectedKEKUnavailable
		}
		return rawLegacy, KEKFileDevOnly, nil
	} else if !errors.Is(lErr, os.ErrNotExist) {
		return nil, "", lErr
	}

	if !createIfMissing {
		return nil, "", errors.New("existing signer master key missing")
	}

	// Brand-new vault master key.
	masterKey, err := vault.RandomBytes(masterKeyBytes)
	if err != nil {
		return nil, "", err
	}
	if kek != nil {
		if sealErr := sealMasterKeyEnvelope(sealedPath, protection, kek, masterKey); sealErr != nil {
			clear(masterKey)
			return nil, "", sealErr
		}
		return masterKey, protection, nil
	}
	f, err := os.OpenFile(legacyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		clear(masterKey)
		return nil, "", err
	}
	if _, err := f.Write(masterKey); err != nil {
		_ = f.Close()
		_ = os.Remove(legacyPath)
		clear(masterKey)
		return nil, "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(legacyPath)
		clear(masterKey)
		return nil, "", err
	}
	_ = f.Close()
	return masterKey, KEKFileDevOnly, nil
}
