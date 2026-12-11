package providersecrets

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var warnedPlaintextKeys sync.Map

func warnPlaintextKeyFallback(keyPath, purpose string) {
	clean := filepath.Clean(keyPath)
	if _, already := warnedPlaintextKeys.LoadOrStore(clean, struct{}{}); !already {
		slog.Warn("providersecrets using plaintext file_0600 key storage because OS credential store is unavailable",
			"file", filepath.Base(clean),
			"purpose", purpose,
		)
	}
}

const (
	// SealedKeyMagic is the canonical header for HKDF-sealed DEK files.
	SealedKeyMagic = "FASED-SEALED-KEY:v1\n"
	sealedKeyMagic = SealedKeyMagic
	sealNonceSize  = 12
)

// LegacyKeyOpener attempts to unwrap a legacy key file format (e.g. JSON or pre-HKDF
// FASED-SEALED-V1 blobs) into a 32-byte raw DEK so LoadOrCreateSealedKeyWithLegacy
// can seamlessly migrate it to fased-app-master-key HKDF sealing.
type LegacyKeyOpener func(ctx context.Context, src Source, raw []byte) ([]byte, error)

// DeriveSubkey derives a deterministic 32-byte domain-separated subkey from a 32-byte master key
// using RFC 5869 HKDF-SHA256 (extract + single-block expand).
func DeriveSubkey(master []byte, purpose string) ([]byte, error) {
	if len(master) != 32 {
		return nil, ErrUnavailable
	}
	info := strings.TrimSpace(purpose)
	if info == "" {
		return nil, errors.New("HKDF purpose required")
	}
	// HKDF-Extract(salt="fased-providersecrets-hkdf:v1", IKM=master)
	ext := hmac.New(sha256.New, []byte("fased-providersecrets-hkdf:v1"))
	ext.Write(master)
	prk := ext.Sum(nil)
	defer clear(prk)

	// HKDF-Expand(PRK, info, 32) => T(1) = HMAC(PRK, info || 0x01)
	exp := hmac.New(sha256.New, prk)
	exp.Write([]byte(info))
	exp.Write([]byte{0x01})
	out := exp.Sum(nil)
	return out, nil
}

// ResolveAppMasterKey loads the consolidated fased-app-master-key root from src.
// If the canonical root is unavailable (e.g. a read-only systemd-creds unit that still
// provisions only fased-provider-task-key), it falls back read-only to CredentialName.
func ResolveAppMasterKey(ctx context.Context, src Source, create bool) ([]byte, error) {
	if src == nil {
		return nil, ErrUnavailable
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	key, err := src.Key(ctx, AppMasterKeyName, create)
	if err == nil && len(key) == 32 {
		return key, nil
	}
	if key != nil {
		clear(key)
	}
	if legacy, lErr := src.Key(ctx, CredentialName, false); lErr == nil && len(legacy) == 32 {
		return legacy, nil
	} else if legacy != nil {
		clear(legacy)
	}
	if err != nil {
		return nil, err
	}
	return nil, ErrUnavailable
}

func resolveDerivedSubkeyForRoot(ctx context.Context, src Source, rootName, purpose string, create bool) []byte {
	if src == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	master, err := src.Key(ctx, rootName, create)
	if err != nil || len(master) != 32 {
		if master != nil {
			clear(master)
		}
		return nil
	}
	defer clear(master)
	sub, err := DeriveSubkey(master, purpose)
	if err != nil {
		return nil
	}
	return sub
}

func resolveDerivedSubkey(ctx context.Context, src Source, purpose string) []byte {
	master, err := ResolveAppMasterKey(ctx, src, true)
	if err != nil || len(master) != 32 {
		if master != nil {
			clear(master)
		}
		return nil
	}
	defer clear(master)
	sub, err := DeriveSubkey(master, purpose)
	if err != nil {
		return nil
	}
	return sub
}

func sealKeyEnvelope(kek, rawKey []byte, purpose string) ([]byte, error) {
	nonce, ct, err := Seal(kek, rawKey, []byte(purpose))
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(sealedKeyMagic)+len(nonce)+len(ct))
	out = append(out, sealedKeyMagic...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

func openKeyEnvelope(kek, raw []byte, purpose string) ([]byte, error) {
	body := raw[len(sealedKeyMagic):]
	if len(body) <= sealNonceSize {
		return nil, errors.New("corrupted sealed key")
	}
	plain, err := Open(kek, body[:sealNonceSize], body[sealNonceSize:], []byte(purpose))
	if err != nil {
		return nil, err
	}
	if len(plain) != 32 {
		clear(plain)
		return nil, errors.New("invalid sealed key length")
	}
	return plain, nil
}

func writeKeyAtomic(keyPath string, data []byte) error {
	dir := filepath.Dir(keyPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(keyPath)+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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
	if err := os.Rename(tmpPath, keyPath); err != nil {
		return err
	}
	_ = os.Chmod(keyPath, 0o600)
	if df, dErr := os.Open(dir); dErr == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	return nil
}

// SealRawKey atomically persists an existing 32-byte data encryption key at keyPath,
// sealing it under the current machine's fased-app-master-key HKDF subkey whenever
// an OS credential store or systemd-creds key is available. Used during cross-machine
// backup restore to re-seal portable DEKs into the destination machine's OS store.
func SealRawKey(ctx context.Context, src Source, keyPath, purpose string, rawKey []byte, requireOS bool) (string, error) {
	if strings.TrimSpace(keyPath) == "" || strings.TrimSpace(purpose) == "" {
		return "", errors.New("key path and purpose required")
	}
	if len(rawKey) != 32 {
		return "", errors.New("raw key must be 32 bytes")
	}
	cleanPath := filepath.Clean(keyPath)
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o700); err != nil {
		return "", err
	}
	unlock, lockErr := acquireKeyFileLock(cleanPath + ".lock")
	if lockErr != nil {
		return "", lockErr
	}
	defer unlock()

	if linfo, lErr := os.Lstat(cleanPath); lErr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
			return "", fmt.Errorf("key file %s must be a regular non-symlink file", filepath.Base(cleanPath))
		}
	} else if !errors.Is(lErr, os.ErrNotExist) {
		return "", lErr
	}

	kek := resolveDerivedSubkey(ctx, src, purpose)
	defer func() {
		if kek != nil {
			clear(kek)
		}
	}()

	payload := rawKey
	mode := "file_0600"
	if kek != nil {
		sealed, sealErr := sealKeyEnvelope(kek, rawKey, purpose)
		if sealErr != nil {
			return "", sealErr
		}
		defer clear(sealed)
		payload = sealed
		mode = "os_hkdf"
	} else if requireOS {
		return "", fmt.Errorf("%w: OS credential store required for %s", ErrUnavailable, filepath.Base(cleanPath))
	} else {
		warnPlaintextKeyFallback(cleanPath, purpose)
	}

	if err := writeKeyAtomic(cleanPath, payload); err != nil {
		return "", err
	}
	return mode, nil
}

// LoadExistingSealedKeyWithLegacy unwraps an existing key file without creating a new
// key if absent. Returns os.ErrNotExist when the file does not exist.
func LoadExistingSealedKeyWithLegacy(ctx context.Context, src Source, keyPath, purpose string, legacyOpen LegacyKeyOpener) ([]byte, string, error) {
	if strings.TrimSpace(keyPath) == "" || strings.TrimSpace(purpose) == "" {
		return nil, "", errors.New("key path and purpose required")
	}
	cleanPath := filepath.Clean(keyPath)
	linfo, lErr := os.Lstat(cleanPath)
	if lErr != nil {
		return nil, "", lErr
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, "", fmt.Errorf("key file %s must be a regular non-symlink file", filepath.Base(cleanPath))
	}
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, "", err
	}
	defer clear(raw)

	if bytes.HasPrefix(raw, []byte(sealedKeyMagic)) {
		if kek := resolveDerivedSubkeyForRoot(ctx, src, AppMasterKeyName, purpose, false); kek != nil {
			plain, openErr := openKeyEnvelope(kek, raw, purpose)
			clear(kek)
			if openErr == nil {
				return plain, "os_hkdf", nil
			}
		}
		if legacyKEK := resolveDerivedSubkeyForRoot(ctx, src, CredentialName, purpose, false); legacyKEK != nil {
			plain, openErr := openKeyEnvelope(legacyKEK, raw, purpose)
			clear(legacyKEK)
			if openErr == nil {
				return plain, "os_hkdf", nil
			}
		}
		return nil, "", fmt.Errorf("%w: open sealed key %s failed", ErrUnavailable, filepath.Base(cleanPath))
	}
	if len(raw) == 32 {
		key := make([]byte, 32)
		copy(key, raw)
		return key, "file_0600", nil
	}
	if legacyOpen != nil {
		plain, openErr := legacyOpen(ctx, src, raw)
		if openErr == nil && len(plain) == 32 {
			return plain, "legacy", nil
		}
		if plain != nil {
			clear(plain)
		}
	}
	return nil, "", fmt.Errorf("corrupted key length in %s", filepath.Base(cleanPath))
}

// LoadOrCreateSealedKey loads or initializes a 32-byte data encryption key at keyPath,
// sealing it under an HKDF-SHA256 subkey derived from fased-app-master-key whenever
// an OS credential store or systemd-creds key is available. Legacy 32-byte plaintext keys
// and legacy fased-provider-task-key sealed envelopes are transparently migrated in place.
func LoadOrCreateSealedKey(ctx context.Context, src Source, keyPath, purpose string, requireOS bool) ([]byte, string, error) {
	return LoadOrCreateSealedKeyWithLegacy(ctx, src, keyPath, purpose, requireOS, nil)
}

// LoadOrCreateSealedKeyWithLegacy extends LoadOrCreateSealedKey with an optional
// legacy-format opener that transparently upgrades older sealed formats (such as
// FASED-SEALED-V1 or JSON sealed envelopes) into the consolidated HKDF format.
func LoadOrCreateSealedKeyWithLegacy(ctx context.Context, src Source, keyPath, purpose string, requireOS bool, legacyOpen LegacyKeyOpener) ([]byte, string, error) {
	if strings.TrimSpace(keyPath) == "" || strings.TrimSpace(purpose) == "" {
		return nil, "", errors.New("key path and purpose required")
	}
	cleanPath := filepath.Clean(keyPath)
	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o700); err != nil {
		return nil, "", err
	}
	unlock, lockErr := acquireKeyFileLock(cleanPath + ".lock")
	if lockErr != nil {
		return nil, "", lockErr
	}
	defer unlock()

	kek := resolveDerivedSubkey(ctx, src, purpose)
	defer func() {
		if kek != nil {
			clear(kek)
		}
	}()

	if linfo, lErr := os.Lstat(cleanPath); lErr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
			return nil, "", fmt.Errorf("key file %s must be a regular non-symlink file", filepath.Base(cleanPath))
		}
		raw, err := os.ReadFile(cleanPath)
		if err != nil {
			return nil, "", err
		}
		defer clear(raw)
		if bytes.HasPrefix(raw, []byte(sealedKeyMagic)) {
			if kek != nil {
				if plain, openErr := openKeyEnvelope(kek, raw, purpose); openErr == nil {
					return plain, "os_hkdf", nil
				}
			}
			// Transparent read-migration from legacy fased-provider-task-key root -> fased-app-master-key.
			if legacyKEK := resolveDerivedSubkeyForRoot(ctx, src, CredentialName, purpose, false); legacyKEK != nil {
				plain, openErr := openKeyEnvelope(legacyKEK, raw, purpose)
				clear(legacyKEK)
				if openErr == nil {
					if kek != nil {
						if resealed, sErr := sealKeyEnvelope(kek, plain, purpose); sErr == nil {
							_ = writeKeyAtomic(cleanPath, resealed)
							clear(resealed)
						}
					}
					return plain, "os_hkdf", nil
				}
			}
			if kek == nil {
				return nil, "", fmt.Errorf("%w: sealed key %s requires OS credential store", ErrUnavailable, filepath.Base(cleanPath))
			}
			return nil, "", fmt.Errorf("open sealed key %s: authentication failed", filepath.Base(cleanPath))
		}
		if len(raw) == 32 {
			key := make([]byte, 32)
			copy(key, raw)
			if kek != nil {
				sealed, sealErr := sealKeyEnvelope(kek, key, purpose)
				if sealErr != nil {
					clear(key)
					return nil, "", sealErr
				}
				if wErr := writeKeyAtomic(cleanPath, sealed); wErr != nil {
					clear(key)
					return nil, "", wErr
				}
				return key, "os_hkdf", nil
			}
			if requireOS {
				clear(key)
				return nil, "", fmt.Errorf("%w: OS credential store required for %s", ErrUnavailable, filepath.Base(cleanPath))
			}
			warnPlaintextKeyFallback(cleanPath, purpose)
			return key, "file_0600", nil
		}
		if legacyOpen != nil {
			plain, openErr := legacyOpen(ctx, src, raw)
			if openErr == nil && len(plain) == 32 {
				if kek != nil {
					if resealed, sErr := sealKeyEnvelope(kek, plain, purpose); sErr == nil {
						_ = writeKeyAtomic(cleanPath, resealed)
						clear(resealed)
					}
					return plain, "os_hkdf", nil
				}
				if requireOS {
					clear(plain)
					return nil, "", fmt.Errorf("%w: OS credential store required for %s", ErrUnavailable, filepath.Base(cleanPath))
				}
				return plain, "legacy", nil
			}
			if plain != nil {
				clear(plain)
			}
		}
		return nil, "", fmt.Errorf("corrupted key length in %s", filepath.Base(cleanPath))
	} else if !errors.Is(lErr, os.ErrNotExist) {
		return nil, "", lErr
	}

	if kek == nil && requireOS {
		return nil, "", fmt.Errorf("%w: OS credential store required to create %s", ErrUnavailable, filepath.Base(cleanPath))
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, "", err
	}
	payload := key
	mode := "file_0600"
	if kek != nil {
		sealed, sealErr := sealKeyEnvelope(kek, key, purpose)
		if sealErr != nil {
			clear(key)
			return nil, "", sealErr
		}
		payload = sealed
		mode = "os_hkdf"
	} else {
		warnPlaintextKeyFallback(cleanPath, purpose)
	}

	// Write atomically via temp-file + fsync + rename under the exclusive lockfile so concurrent
	// readers never see a zero-byte or partial key and concurrent creators never clobber.
	if wErr := writeKeyAtomic(cleanPath, payload); wErr != nil {
		clear(key)
		return nil, "", wErr
	}
	return key, mode, nil
}
