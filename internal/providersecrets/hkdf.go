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
	sealedKeyMagic = "FASED-SEALED-KEY:v1\n"
	sealNonceSize  = 12
)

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

func resolveDerivedSubkey(ctx context.Context, src Source, purpose string) []byte {
	if src == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	master, err := src.Key(ctx, CredentialName, true)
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

func writeKeyAtomic(keyPath string, data []byte) error {
	dir := filepath.Dir(keyPath)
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

// LoadOrCreateSealedKey loads or initializes a 32-byte data encryption key at keyPath,
// sealing it under an HKDF-SHA256 subkey derived from src (fased-provider-task-key) whenever
// an OS credential store or systemd-creds key is available. Legacy 32-byte plaintext keys are
// transparently migrated to the sealed envelope format in place under an exclusive lockfile.
func LoadOrCreateSealedKey(ctx context.Context, src Source, keyPath, purpose string, requireOS bool) ([]byte, string, error) {
	if strings.TrimSpace(keyPath) == "" || strings.TrimSpace(purpose) == "" {
		return nil, "", errors.New("key path and purpose required")
	}
	cleanPath := filepath.Clean(keyPath)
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
			if kek == nil {
				return nil, "", fmt.Errorf("%w: sealed key %s requires OS credential store", ErrUnavailable, filepath.Base(cleanPath))
			}
			body := raw[len(sealedKeyMagic):]
			if len(body) <= sealNonceSize {
				return nil, "", fmt.Errorf("corrupted sealed key %s", filepath.Base(cleanPath))
			}
			plain, openErr := Open(kek, body[:sealNonceSize], body[sealNonceSize:], []byte(purpose))
			if openErr != nil {
				return nil, "", fmt.Errorf("open sealed key %s: %w", filepath.Base(cleanPath), openErr)
			}
			if len(plain) != 32 {
				clear(plain)
				return nil, "", fmt.Errorf("invalid sealed key length in %s", filepath.Base(cleanPath))
			}
			return plain, "os_hkdf", nil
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
