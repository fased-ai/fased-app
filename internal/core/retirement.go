package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/backup"
)

const retiredSource = "executor.retired"

// CheckSourceActive rejects even malformed markers. The local tombstone is
// outside the archive inventory and is never consumed by a restore.
func CheckSourceActive(dir string) error {
	_, err := os.Lstat(filepath.Join(dir, retiredSource))
	if errors.Is(err, os.ErrNotExist) {
		return backup.CheckRetiredCopy(filepath.Join(dir, "core.sqlite"))
	}
	if err != nil {
		return fmt.Errorf("cannot verify Core retirement state: %w", err)
	}
	return errors.New("Core source retired: keep this executor offline and restore into a different empty directory")
}

// RetireSource serializes with startup and the entire worker drain. Leave the
// source databases intact for evidence and subsequent offline export.
func RetireSource(dir string) error { return RetireSourcePair(dir, "") }

// RetireSourcePair requires explicit selection of any independent signer.
// It never reads private keys or changes the databases.
func RetireSourcePair(dir, signer string) error {
	return RetireLocalSources(dir, signer, nil, nil)
}

// RetireLocalSources retires only explicitly selected paths. Copies must
// match their respective original. A recovery target can have the same ID.
func RetireLocalSources(dir, signer string, copies, signerCopies []string) error {
	return RetireReviewedSources(dir, signer, copies, signerCopies, "", "")
}

type RetirementInventory struct {
	InventorySHA256  string   `json:"inventorySha256"`
	CoreCopies       []string `json:"coreCopies"`
	SignerCopies     []string `json:"signerCopies"`
	ScanDir          string   `json:"scanDir"`
	CoreSource       string   `json:"coreSource"`
	SignerSource     string   `json:"signerSource,omitempty"`
	coreID, signerID string
}

func RetireReviewedSources(dir, signer string, copies, signerCopies []string, root, expected string) error {
	if (root == "") != (expected == "") {
		return errors.New("incomplete retirement inventory")
	}
	if len(signerCopies) > 0 && signer == "" {
		return errors.New("signer copies require a primary signer")
	}
	for _, root := range append([]string{dir}, copies...) {
		if err := validateSource(root); err != nil {
			return err
		}
	}
	return retireSourceLocks(dir, signer, copies, signerCopies, root, expected)
}

func validateSource(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errors.New("retirement requires a clean absolute source directory")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("retirement requires an existing source directory")
	}
	if err = protectPath(dir, info); err != nil {
		return err
	}
	db, err := os.Lstat(filepath.Join(dir, "core.sqlite"))
	if err != nil || !db.Mode().IsRegular() || db.Size() == 0 {
		return errors.New("retirement requires an existing Core database")
	}
	return nil
}

// After a Linux exchange only offline snapshot and retirement may lock the
// retained inode. Startup, recovery and replacement keep using the old path.
func offlineLock(dir, name string) (*InstanceLock, error) {
	path := filepath.Join(dir, name)
	st, err := os.Lstat(path)
	if err == nil && st.IsDir() {
		marker := filepath.Join(dir, retiredSource)
		if m, e := os.Lstat(marker); e != nil || !m.IsDir() {
			return nil, errors.New("missing retirement marker")
		}
		path = filepath.Join(marker, name)
		if f, e := os.Lstat(path); e != nil || !f.Mode().IsRegular() {
			return nil, errors.New("missing retained lock")
		}
	}
	return LockInstance(path)
}
