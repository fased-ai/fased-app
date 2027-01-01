package custody

import (
	"context"
	"crypto/subtle"
	"errors"
	"os"
	"path/filepath"
)

// PrepareInstallRecovery provisions a fresh offline signer or verifies an
// existing factor. No recovery material is returned to the installer.
func PrepareInstallRecovery(ctx context.Context, root, output string) error {
	return prepareInstallRecovery(ctx, root, output, Config{DataDir: root})
}

func prepareInstallRecovery(ctx context.Context, root, output string, cfg Config) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(output) || filepath.Clean(root) != root || filepath.Clean(output) != output {
		return errors.New("use clean absolute signer and recovery paths")
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(output))
	if err != nil {
		return err
	}
	info, err := os.Stat(parent)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("use a private recovery directory")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	if rel, e := filepath.Rel(base, parent); e != nil || filepath.IsLocal(rel) {
		return errors.New("save the recovery file outside signer state")
	}
	dir := filepath.Join(base, vaultDirName)
	if st, e := os.Lstat(dir); e == nil {
		if !st.IsDir() {
			return errors.New("expected signer vault directory")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if st, e := os.Lstat(filepath.Join(dir, vaultLockName)); e == nil {
		if !st.Mode().IsRegular() {
			return errors.New("invalid signer lock")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	release, err := AcquireSignerLock(base)
	if err != nil {
		return err
	}
	defer release()
	cfg.RequireOSKEK = true
	output = filepath.Join(parent, filepath.Base(output))
	outInfo, outErr := os.Lstat(output)
	if outErr == nil && !outInfo.Mode().IsRegular() {
		return errors.New("expected private regular recovery file")
	}
	if outErr != nil && !os.IsNotExist(outErr) {
		return outErr
	}
	if st, e := os.Lstat(recoveryPath(dir, nil)); os.IsNotExist(e) {
		// ProvisionSignerRecovery syncs the copy before publishing the seal.
		// A lone output cannot prove its origin after an interruption.
		if outErr == nil {
			return errors.New("unverified recovery file without signer seal")
		}
		entries, e := os.ReadDir(dir)
		if e != nil {
			return e
		}
		for _, entry := range entries {
			if entry.Name() != vaultLockName {
				return errors.New("existing signer state lacks recovery seal; keep signer offline")
			}
		}
	} else if e != nil {
		return e
	} else if !st.Mode().IsRegular() {
		return errors.New("invalid signer recovery seal")
	}
	if outErr != nil {
		if err := ProvisionSignerRecovery(ctx, base, cfg, output, ""); err != nil {
			return err
		}
	}
	saved, err := readCredentialRegularFile(output, 32, false)
	if err != nil {
		return err
	}
	defer clear(saved)
	sealed, err := readRecovery(ctx, dir, cfg, nil)
	if err != nil {
		return err
	}
	defer clear(sealed)
	if len(saved) != 32 || subtle.ConstantTimeCompare(saved, sealed) != 1 {
		return errors.New("saved recovery file does not match signer")
	}
	return nil
}
