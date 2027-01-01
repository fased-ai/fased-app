package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

// Both historical daemons must open their lock read/write. Exchange the
// held lock with a private directory without a gap in which an old binary
// could recreate the path. The original inode remains locked throughout.
type sourceFence struct {
	dir, name string
	lock      *InstanceLock
}

func (f sourceFence) publish() error {
	return f.exchange(retiredSource)
}
func (f sourceFence) exchange(folder string) error {
	marker := filepath.Join(f.dir, folder)
	if err := os.Mkdir(marker, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if err := privateFenceDir(marker); err != nil {
		return err
	}
	saved, path := filepath.Join(marker, f.name), filepath.Join(f.dir, f.name)
	held, err := f.lock.file.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if os.SameFile(current, held) {
		if err = os.Mkdir(saved, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		if err = privateFenceDir(saved); err != nil {
			return err
		}
		if err = unix.Renameat2(unix.AT_FDCWD, path, unix.AT_FDCWD, saved, unix.RENAME_EXCHANGE); err != nil {
			return err
		}
	}
	for _, dir := range []string{marker, f.dir} {
		d, e := os.Open(dir)
		if e != nil {
			return e
		}
		if e = errors.Join(d.Sync(), d.Close()); e != nil {
			return e
		}
	}
	if err = privateFenceDir(path); err != nil {
		return err
	}
	st, err := os.Lstat(saved)
	if err != nil || !os.SameFile(held, st) {
		return errors.New("retained lock changed")
	}
	return nil
}

func privateFenceDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return errors.New("expected private retirement directory")
	}
	return protectPath(path, info)
}

func retireSourceLocks(dir, signer string, copies, signerCopies []string, root, expected string) error {
	roots := append([]string{dir}, copies...)
	var signers []string
	if signer != "" {
		signers = append([]string{signer}, signerCopies...)
	}
	var fences []sourceFence
	seen := map[string]bool{}
	for _, root := range roots {
		if _, e := os.Lstat(filepath.Join(root, "signer-vault")); !os.IsNotExist(e) && !slices.Contains(signers, root) {
			return errors.New("co-located signer requires explicit matching signer root")
		}
		fences = append(fences, sourceFence{dir: root, name: "instance.lock"})
	}
	for _, root := range signers {
		vault := filepath.Join(root, "signer-vault")
		if err := privateFenceDir(vault); err != nil {
			return err
		}
		if st, e := os.Lstat(filepath.Join(vault, "custody.sqlite")); e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return errors.New("missing signer database")
		}
		fences = append(fences, sourceFence{dir: vault, name: "signer.lock"})
	}
	for _, f := range fences {
		resolved, e := filepath.EvalSymlinks(f.dir)
		if e != nil || !filepath.IsAbs(f.dir) || resolved != f.dir || seen[resolved] {
			return errors.New("retirement requires distinct real absolute paths")
		}
		seen[resolved] = true
	}
	// Same lock order as restore. Do not publish if either owner is active.
	for i := range fences {
		f := &fences[i]
		marker := filepath.Join(f.dir, retiredSource)
		if _, e := os.Lstat(marker); !os.IsNotExist(e) {
			if e = privateFenceDir(marker); e != nil {
				return e
			}
		}
		l, e := OfflineLock(f.dir, f.name)
		if e != nil {
			return fmt.Errorf("stop Core and signer before retirement: %w", e)
		}
		defer l.Close()
		f.lock = l
		// A previous interrupted exchange may leave an empty staging directory.
		// Never move unrelated contents into the historical lock path.
		if l.file.Name() == filepath.Join(f.dir, f.name) {
			staged := filepath.Join(marker, f.name)
			if _, e = os.Lstat(staged); !os.IsNotExist(e) {
				if err := privateFenceDir(staged); err != nil {
					return err
				}
				if entries, err := os.ReadDir(staged); err != nil || len(entries) != 0 {
					return errors.New("unexpected contents in retirement staging directory")
				}
			}
		}
	}
	// Read only checkpointed identity evidence under the full lock set.
	if err := matchRetirementCopies(fences[:len(roots)], false); err != nil {
		return err
	}
	if err := matchRetirementCopies(fences[len(roots):], true); err != nil {
		return err
	}
	var inventory RetirementInventory
	if root != "" {
		var err error
		inventory, err = DiscoverRetirement(dir, signer, root)
		if err != nil {
			return err
		}
		if inventory.InventorySHA256 != expected || !slices.Equal(copies, inventory.CoreCopies) || !slices.Equal(signerCopies, inventory.SignerCopies) {
			return errors.New("retirement inventory changed under lock")
		}
	}
	var leases []*os.File
	for _, f := range fences {
		dbName := "core.sqlite"
		if f.name == "signer.lock" {
			dbName = "custody.sqlite"
		}
		db, e := os.Open(filepath.Join(f.dir, dbName))
		if e != nil {
			return e
		}
		defer db.Close()
		leases = append(leases, f.lock.file, db)
	}
	for _, file := range leases {
		if err := reserveRetirementHandle(file); err != nil {
			return err
		}
	}
	if root != "" {
		if err := inventory.publish(); err != nil {
			return fmt.Errorf("incomplete retirement inventory, keep services stopped: %w", err)
		}
	}
	// Separate roots have no joint atomic commit. Keep completed fences on
	// failure and let an explicit retry finish the same pair.
	for i := len(fences) - 1; i >= 0; i-- {
		if err := fences[i].publish(); err != nil {
			return fmt.Errorf("retirement incomplete; keep all services stopped and retry with the same paths: %w", err)
		}
	}
	return confirmRetirementHandles(leases)
}

// ReserveRetiredCopy publishes an empty, permanently offline destination.
// Old executables ignore the ancestor index. Both lock directories must
// already exist when the destination first becomes visible to a copier.
func ReserveRetiredCopy(dest string) error {
	parent := filepath.Dir(dest)
	real, err := filepath.EvalSymlinks(parent)
	if err != nil || !filepath.IsAbs(dest) || dest != filepath.Clean(dest) || dest == parent || real != parent {
		return errors.New("expected a new absolute path under a real private directory")
	}
	if err = privateFenceDir(parent); err != nil {
		return err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New("offline copy destination must not exist")
	}
	stage, err := os.MkdirTemp(parent, ".fased-reserve-")
	if err != nil {
		return err
	}
	vault := filepath.Join(stage, "signer-vault")
	fences := []sourceFence{{dir: stage, name: "instance.lock"}, {dir: vault, name: "signer.lock"}}
	// On failure remove only the empty structures we created. Never recurse
	// into unexpected contents or remove a published destination.
	published := false
	defer func() {
		if published {
			return
		}
		for _, f := range fences {
			os.Remove(filepath.Join(f.dir, retiredSource, f.name))
			os.Remove(filepath.Join(f.dir, retiredSource))
			os.Remove(filepath.Join(f.dir, f.name))
		}
		os.Remove(vault)
		os.Remove(stage)
	}()
	if err = os.Mkdir(vault, 0700); err != nil {
		return err
	}
	for _, f := range fences {
		f.lock, err = LockInstance(filepath.Join(f.dir, f.name))
		if err != nil {
			return err
		}
		if err = errors.Join(f.publish(), f.lock.Close()); err != nil {
			return err
		}
	}
	if err = unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE); err != nil {
		return err
	}
	published = true
	d, err := os.Open(parent)
	if err == nil {
		err = errors.Join(d.Sync(), d.Close())
	}
	if err != nil {
		return fmt.Errorf("reserved directory durability uncertain, do not copy data: %w", err)
	}
	return nil
}
