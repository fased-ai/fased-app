package backup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// ColdUpgradeIdentity checks the financial WAL and reads the instance identity
// from the same offline profile whose Core lock the installer holds.
func (l *InstanceLock) ColdUpgradeIdentity(ctx context.Context) (string, error) {
	if l == nil || l.file == nil || filepath.Base(l.file.Name()) != "instance.lock" {
		return "", errors.New("upgrade requires the Core instance lock")
	}
	held, err := l.file.Stat()
	if err != nil {
		return "", err
	}
	current, err := os.Lstat(l.file.Name())
	if err != nil || !os.SameFile(held, current) {
		return "", errors.New("Core instance lock changed during upgrade")
	}
	dir := filepath.Dir(l.file.Name())
	if err := CheckColdFinancialWAL(ctx, dir); err != nil {
		return "", err
	}
	return RetirementIdentity(filepath.Join(dir, "core.sqlite"))
}

// RetirementIdentity compares only clean, offline databases. Immutable reads
// leave no sidecars. Never expose the instance ID or sealed signer material.
func RetirementIdentity(path string) (string, error) {
	name := filepath.Base(path)
	q := "SELECT instance_id FROM instance WHERE id=1 AND typeof(instance_id)='text' AND trim(instance_id)<>''"
	if name == "custody.sqlite" {
		q = "SELECT hex(audit_hmac_nonce)||hex(audit_hmac_ciphertext) FROM signer_meta WHERE id=1 AND typeof(audit_hmac_nonce)='blob' AND length(audit_hmac_nonce)=12 AND typeof(audit_hmac_ciphertext)='blob' AND length(audit_hmac_ciphertext)>0"
	} else if name != "core.sqlite" {
		return "", errors.New("unexpected retirement database")
	}
	if st, e := os.Lstat(path); e != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("expected regular %s", name)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, e := os.Lstat(path + suffix); !os.IsNotExist(e) {
			return "", errors.New("copy comparison requires cleanly closed databases without sidecars")
		}
	}
	db, e := sql.Open("sqlite", sqliteutil.FileURI(path, "mode=ro&immutable=1"))
	if e != nil {
		return "", e
	}
	var id string
	e = db.QueryRow(q).Scan(&id)
	if closeErr := db.Close(); e != nil || closeErr != nil || id == "" {
		return "", fmt.Errorf("unverified %s identity", name)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(name+"\x00"+id))), nil
}

const RetirementIndex = ".fased-retired"

// CheckRetiredCopy protects late arrivals in a reviewed source-only tree.
// Never infer that a matching ID outside the selected tree is a retired copy.
func CheckRetiredCopy(path string) error {
	if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
		return nil
	} else if e != nil {
		return e
	}
	dir, e := filepath.EvalSymlinks(filepath.Dir(path))
	if e != nil {
		return e
	}
	dir, e = filepath.Abs(dir)
	if e != nil {
		return e
	}
	var id string
	for ; dir != "/"; dir = filepath.Dir(dir) {
		index := filepath.Join(dir, RetirementIndex)
		st, e := os.Lstat(index)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || !st.IsDir() {
			return errors.New("cannot verify local retirement inventory")
		}
		if id == "" {
			id, e = RetirementIdentity(path)
			if e != nil {
				return e
			}
		}
		if _, e = os.Lstat(filepath.Join(index, id)); !errors.Is(e, os.ErrNotExist) {
			return errors.New("matching or unverifiable retired local copy; keep this source offline")
		}
	}
	return nil
}
