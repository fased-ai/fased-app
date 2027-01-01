package core

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/fased-ai/fased-app/internal/backup"
)

// DiscoverRetirement is read-only. Never take a creating lock, open key
// material or authorize retirement merely because an instance ID matches.
func DiscoverRetirement(dir, signer, root string) (RetirementInventory, error) {
	r := RetirementInventory{ScanDir: root, CoreSource: dir, SignerSource: signer, CoreCopies: []string{}, SignerCopies: []string{}}
	real, e := filepath.EvalSymlinks(root)
	home, _ := os.UserHomeDir()
	if e != nil || real != root || !filepath.IsAbs(root) || root == "/" || root == home {
		return r, errors.New("select a dedicated real private offline directory")
	}
	st, e := os.Lstat(root)
	if e != nil || !st.IsDir() || protectPath(root, st) != nil {
		return r, errors.New("expected private inventory directory")
	}
	var mount unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, root, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &mount); err != nil || mount.Mask&unix.STATX_MNT_ID == 0 {
		return r, errors.New("cannot verify inventory mount")
	}
	rs := st.Sys().(*syscall.Stat_t)
	h := sha256.New()
	fmt.Fprintf(h, "inventory-v1 %q %d %d\n", root, rs.Dev, rs.Ino)
	read := func(path, want string) (string, error) {
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() || protectPath(path, st) != nil || st.Sys().(*syscall.Stat_t).Nlink != 1 {
			return "", fmt.Errorf("expected private unshared database %q", path)
		}
		id, e := backup.RetirementIdentity(path)
		if e != nil {
			return "", fmt.Errorf("unresolved offline database %q: %w", path, e)
		}
		if want == "" || want == id {
			s := st.Sys().(*syscall.Stat_t)
			fmt.Fprintf(h, "%q %s %d %d %d %d\n", path, id, s.Dev, s.Ino, st.Size(), st.ModTime().UnixNano())
		}
		return id, nil
	}
	for _, path := range []string{dir, signer} {
		if path == "" {
			continue
		}
		real, e := filepath.EvalSymlinks(path)
		if e != nil || real != path || !filepath.IsAbs(path) {
			return r, errors.New("expected real absolute source path")
		}
	}
	r.coreID, e = read(filepath.Join(dir, "core.sqlite"), "")
	if e != nil {
		return r, e
	}
	if signer != "" {
		vault := filepath.Join(signer, "signer-vault")
		if e = privateFenceDir(vault); e != nil {
			return r, e
		}
		r.signerID, e = read(filepath.Join(vault, "custody.sqlite"), "")
		if e != nil {
			return r, e
		}
	}
	count := 0
	e = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		count++
		if count > 20000 {
			return errors.New("inventory exceeds 20000 entries, narrow the source tree")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		var entry unix.Statx_t
		if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &entry); err != nil || entry.Mask&unix.STATX_MNT_ID == 0 || entry.Mnt_id != mount.Mnt_id {
			return fmt.Errorf("unverified mount at %q", path)
		}
		if info.Mode()&os.ModeSymlink != 0 || info.Sys().(*syscall.Stat_t).Dev != rs.Dev || !utf8.ValidString(path) {
			return fmt.Errorf("unsupported inventory entry %q", path)
		}
		if d.IsDir() {
			if d.Name() == "core.sqlite" || d.Name() == "custody.sqlite" {
				return fmt.Errorf("invalid database directory %q", path)
			}
			if strings.HasPrefix(d.Name(), ".fased-backup-") || strings.HasPrefix(d.Name(), ".fased-prior-") {
				return errors.New("move staging trees outside inventory before review")
			}
			return nil
		}
		parent := filepath.Dir(path)
		switch d.Name() {
		case "core.sqlite":
			if parent == dir {
				return nil
			}
			id, err := read(path, r.coreID)
			if err != nil {
				return err
			}
			if id == r.coreID {
				r.CoreCopies = append(r.CoreCopies, parent)
			}
		case "custody.sqlite":
			if filepath.Base(parent) != "signer-vault" || parent == root || signer == "" {
				return fmt.Errorf("unresolved signer location %q, specify a primary signer and scan its parent tree", path)
			}
			owner := filepath.Dir(parent)
			if owner == signer {
				return nil
			}
			id, err := read(path, r.signerID)
			if err != nil {
				return err
			}
			if id == r.signerID {
				r.SignerCopies = append(r.SignerCopies, owner)
			}
		}
		return nil
	})
	if e != nil {
		return r, e
	}
	r.InventorySHA256 = fmt.Sprintf("%x", h.Sum(nil))
	return r, nil
}

func (r RetirementInventory) publish() error {
	index := filepath.Join(r.ScanDir, backup.RetirementIndex)
	paths := []string{index, filepath.Join(index, r.coreID)}
	if r.signerID != "" {
		paths = append(paths, filepath.Join(index, r.signerID))
	}
	for _, p := range paths {
		if e := os.Mkdir(p, 0700); e != nil && !os.IsExist(e) {
			return e
		}
		if e := privateFenceDir(p); e != nil {
			return e
		}
	}
	for _, p := range []string{index, r.ScanDir} {
		d, e := os.Open(p)
		if e != nil {
			return e
		}
		if e = errors.Join(d.Sync(), d.Close()); e != nil {
			return e
		}
	}
	return nil
}
