package custody

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/vault"
)

// A signer recovery key is independent of the archive password and app DEKs.
// It travels only via the owner's offline file, never over either socket.
const recoveryName = "backup-recovery.sealed"
const recoveryAAD = "fased:signer-recovery:v1"
const bundleAAD = "fased:signer-backup:v1:"
const sealedSize = 12 + 32 + 16

func seal32(k, key []byte, aad string) ([]byte, error) {
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct, err := vault.SealAESGCM(k, nonce, key, []byte(aad))
	if err != nil {
		return nil, err
	}
	return append(nonce, ct...), nil
}

func open32(k, b []byte, aad string) ([]byte, error) {
	if len(b) != sealedSize {
		return nil, errors.New("invalid protected signer envelope")
	}
	return vault.OpenAESGCM(k, b[:12], b[12:], []byte(aad))
}

func recoveryPath(dir string, id []byte) string {
	if len(id) == 0 {
		return filepath.Join(dir, recoveryName)
	}
	return filepath.Join(dir, fmt.Sprintf("backup-import-%x.sealed", id))
}

func readRecovery(ctx context.Context, dir string, cfg Config, id []byte) ([]byte, error) {
	b, err := readCredentialRegularFile(recoveryPath(dir, id), sealedSize, false)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	cfg.RequireOSKEK = true
	kek, _, err := resolveSigningKEK(ctx, dir, cfg, false)
	if err != nil {
		return nil, err
	}
	defer clear(kek)
	return open32(kek, b, recoveryAAD)
}

// ProvisionSignerRecovery is an offline owner operation. Imports are indexed
// separately so a wrong file cannot overwrite an existing recovery factor.
func ProvisionSignerRecovery(ctx context.Context, root string, cfg Config, out, from string) error {
	if (out == "") == (from == "") {
		return errors.New("choose exactly one of --out or --from")
	}
	cfg.RequireOSKEK = true
	dir := filepath.Join(root, vaultDirName)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var key, id []byte
	var err error
	if from != "" {
		key, err = readCredentialRegularFile(from, 32, false)
		defer clear(key)
		if err != nil || len(key) != 32 {
			return errors.New("expected a private signer recovery file")
		}
		sum := sha256.Sum256(key)
		id = sum[:16]
	} else {
		base, e := filepath.EvalSymlinks(root)
		if e != nil {
			return e
		}
		parent, e := filepath.EvalSymlinks(filepath.Dir(out))
		if e != nil {
			return e
		}
		base, e = filepath.Abs(base)
		if e != nil {
			return e
		}
		parent, e = filepath.Abs(parent)
		if e != nil {
			return e
		}
		if rel, e := filepath.Rel(base, parent); e == nil && filepath.IsLocal(rel) {
			return errors.New("save the recovery file outside signer state")
		}
		if _, err = os.Lstat(recoveryPath(dir, nil)); errors.Is(err, os.ErrNotExist) {
			key = make([]byte, 32)
			_, err = rand.Read(key)
		} else if err == nil {
			key, err = readRecovery(ctx, dir, cfg, nil)
		}
		defer clear(key)
		if err != nil {
			return err
		}
	}
	path := recoveryPath(dir, id)
	if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		kek, _, e := resolveSigningKEK(ctx, dir, cfg, true)
		if e != nil {
			return e
		}
		defer clear(kek)
		b, e := seal32(kek, key, recoveryAAD)
		if e != nil {
			return e
		}
		// Do not enable backups under a new key until the owner has a
		// synced offline copy. Imports already have one.
		if out != "" {
			if e = saveRecoveryCopy(out, key); e != nil {
				return e
			}
			out = ""
		}
		if e = writePrivateAtomicFile(path, b); e != nil {
			return e
		}
	} else if err != nil {
		return err
	}
	stored, e := readRecovery(ctx, dir, cfg, id)
	if e != nil {
		return e
	}
	defer clear(stored)
	if subtle.ConstantTimeCompare(stored, key) != 1 {
		return errors.New("signer recovery key mismatch")
	}
	if out != "" {
		return saveRecoveryCopy(out, key)
	}
	return nil
}

func saveRecoveryCopy(out string, key []byte) error {
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(key)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(out)
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	parent, err := os.Open(filepath.Dir(out))
	if err != nil {
		return err
	}
	return errors.Join(parent.Sync(), parent.Close())
}

const bundleVersion = "FSB1"

func ValidSignerBundle(b []byte) bool {
	return len(b) == len(bundleVersion)+16+sealedSize && string(b[:4]) == bundleVersion
}

func protectSnapshot(ctx context.Context, dir string, cfg Config, path string, master []byte) ([]byte, error) {
	key, err := readRecovery(ctx, dir, cfg, nil)
	if err != nil {
		return nil, fmt.Errorf("prepare the signer recovery file with backup signer-key --out first: %w", err)
	}
	defer clear(key)
	hash, _, err := backup.FileSHA256(path)
	if err != nil {
		return nil, err
	}
	b, err := seal32(key, master, bundleAAD+hash)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(key)
	return append(append([]byte(bundleVersion), sum[:16]...), b...), nil
}

func openSnapshot(ctx context.Context, dir string, cfg Config, hash string, b []byte) ([]byte, error) {
	if !ValidSignerBundle(b) {
		return nil, errors.New("protected signer bundle required")
	}
	key, err := readRecovery(ctx, dir, cfg, b[4:20])
	if errors.Is(err, os.ErrNotExist) {
		key, err = readRecovery(ctx, dir, cfg, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("import the signer recovery file with backup signer-key --from: %w", err)
	}
	defer clear(key)
	sum := sha256.Sum256(key)
	if subtle.ConstantTimeCompare(sum[:16], b[4:20]) != 1 {
		return nil, errors.New("import the matching signer recovery file with backup signer-key --from")
	}
	master, err := open32(key, b[20:], bundleAAD+hash)
	if err != nil {
		return nil, errors.New("signer recovery file or snapshot does not match")
	}
	return master, nil
}

// SealOfflineSnapshot keeps the master key inside custody for stopped-service backups.
func SealOfflineSnapshot(ctx context.Context, root, path string, cfg Config) (CustodyBackupBundle, error) {
	master, _, err := LoadMasterKeyFromDir(ctx, root, cfg)
	if err != nil {
		return CustodyBackupBundle{}, err
	}
	defer clear(master)
	meta, err := VerifyCustodySnapshotWithMasterKey(ctx, path, master)
	if err != nil {
		return CustodyBackupBundle{}, err
	}
	b, err := protectSnapshot(ctx, filepath.Join(root, vaultDirName), cfg, path, master)
	return CustodyBackupBundle{SealedKey: b, Meta: meta}, err
}

// OfflineRecovery is used only by the stopped-service CLI. Old archives
// decode directly here, never into an app keybag or a live signer RPC.
type OfflineRecovery struct {
	Root   string
	Config Config
	master []byte
}

func (o *OfflineRecovery) Clear() { clear(o.master); o.master = nil }
func (o *OfflineRecovery) Legacy(key []byte) error {
	if len(key) != 32 || o.master != nil {
		return backup.ErrArchiveCorrupt
	}
	o.master = append([]byte(nil), key...)
	return nil
}
func (o *OfflineRecovery) Verify(ctx context.Context, path string, b []byte) (CustodyBackupMeta, error) {
	if o.master == nil {
		hash, _, err := backup.FileSHA256(path)
		if err != nil {
			return CustodyBackupMeta{}, err
		}
		o.master, err = openSnapshot(ctx, filepath.Join(o.Root, vaultDirName), o.Config, hash, b)
		if err != nil {
			return CustodyBackupMeta{}, err
		}
	} else if len(b) != 0 {
		return CustodyBackupMeta{}, backup.ErrArchiveCorrupt
	}
	return VerifyCustodySnapshotWithMasterKey(ctx, path, o.master)
}
func (o *OfflineRecovery) Reseal(ctx context.Context) error {
	_, err := ResealMasterKey(ctx, o.Root, o.Config, o.master)
	return err
}

type bundleCheck struct {
	Sealed []byte `json:"sealed"`
	Digest string `json:"digest"`
}

func (s *Service) VerifySignerBundle(ctx context.Context, b []byte, digest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("custody service closed")
	}
	if len(digest) != 64 {
		return backup.ErrArchiveCorrupt
	}
	key, err := openSnapshot(ctx, s.dir, s.cfg, digest, b)
	clear(key)
	return err
}
func (c *SocketClient) VerifySignerBundle(ctx context.Context, b []byte, digest string) error {
	return c.do(ctx, http.MethodPost, "/v1/owner/protected-verify", bundleCheck{b, digest}, nil)
}
func (s *SocketServer) handleBundleCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req bundleCheck
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	if err := s.svc.VerifySignerBundle(r.Context(), req.Sealed, req.Digest); err != nil {
		writeSockErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
