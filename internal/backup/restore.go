package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/fased-ai/fased-app/internal/providersecrets"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// Restore is a single verified file set. The caller holds the instance or
// signer lock and closes affected databases before Apply.
type Restore struct {
	files  []replacement
	absent []string
	checks []func(context.Context) error
}

type replacement struct {
	src, dst string
	uid, gid int
	sqlite   bool
}

var ErrRestoreConflict = errors.New("backup conflicts with existing execution state, preserve both copies and reconcile outstanding activity before retrying")

var sqliteSidecars = [...]string{"-wal", "-shm", "-journal"}

const pendingCluster = "wallet-clusters.json.tmp"

// CheckClusterSnapshot refuses a snapshot that would leave out a pending
// recovery reservation. Never copy this private operation into a backup.
func CheckClusterSnapshot(dir string) error {
	if _, err := os.Lstat(filepath.Join(dir, pendingCluster)); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w (pending wallet recovery)", ErrRestoreConflict)
	}
	return nil
}

// CheckClusterGeneration compares the wallet inventory after the signer
// snapshot. A recovery that completed between snapshots can already have
// removed its reservation while changing the published cluster list.
func (files Inventory) CheckClusterGeneration(dir string) error {
	const name = "wallet-clusters.json"
	path := filepath.Join(dir, name)
	expected, present := files[name]
	info, err := os.Lstat(path)
	if !present && errors.Is(err, os.ErrNotExist) {
		return CheckClusterSnapshot(dir)
	}
	if err == nil && present && info.Mode().IsRegular() && info.Size() == expected.Size {
		sum, size, err := FileSHA256(path)
		if err == nil && size == expected.Size && sum == expected.SHA256 {
			return CheckClusterSnapshot(dir)
		}
	}
	return fmt.Errorf("%w (wallet inventory changed during backup)", ErrRestoreConflict)
}

// ProtectProfile prevents a replacement from inheriting credentials, financial
// limits or account bindings omitted from the incoming snapshot. Check both
// during preflight and after writers stop. Nothing is deleted on a conflict.
func (r *Restore) ProtectProfile(dir string, names []string) {
	if !slices.Contains(names, "core.sqlite") {
		return
	}
	r.absent = append(r.absent, filepath.Join(dir, pendingCluster))
	for _, name := range slices.Concat(SealedSecretJSONFiles, []string{"service-quotas.json", "predictions/wallet-config.json", "wallet-clusters.json", "address-book.json", "watched-wallets.json", "cloud-state.json"}) {
		if !slices.Contains(names, name) {
			r.absent = append(r.absent, filepath.Join(dir, filepath.FromSlash(name)))
		}
	}
}

// RequireAbsent keeps destination-only SQLite authority out of a different snapshot.
// Check again after live services stop, before replacing the first file.
func (r *Restore) RequireAbsent(path string) {
	r.absent = append(r.absent, path)
	for _, suffix := range sqliteSidecars {
		r.absent = append(r.absent, path+suffix)
	}
}

// BeforeReplace registers checks that need the final, quiescent destination.
// Run these for both offline and in-process restore before moving any file.
func (r *Restore) BeforeReplace(check func(context.Context) error) {
	r.checks = append(r.checks, check)
}

func (r *Restore) Remove(path string) {
	r.files = append(r.files, replacement{dst: path})
}

func (r *Restore) Add(src, dst string, uid, gid int, sqlite bool) {
	if sqlite {
		for _, suffix := range sqliteSidecars {
			r.Remove(dst + suffix)
		}
	}
	r.files = append(r.files, replacement{src, dst, uid, gid, sqlite})
}

// StageAppKeys uses the destination's key source without changing live keys.
func (r *Restore) StageAppKeys(ctx context.Context, stage, dir string, src providersecrets.Source, keys map[string][]byte, uid, gid int) error {
	if src == nil {
		src = providersecrets.Native{}
	}
	count := 0
	for _, spec := range AppDEKSpecs {
		key, ok := keys[spec.RelPath]
		if !ok {
			continue
		}
		rel := filepath.FromSlash(spec.RelPath)
		path := filepath.Join(stage, rel)
		if _, err := providersecrets.SealRawKey(ctx, src, path, spec.Purpose, key, spec.RequireOS); err != nil {
			return fmt.Errorf("re-seal app DEK %s: %w", rel, err)
		}
		r.Add(path, filepath.Join(dir, rel), uid, gid, false)
		if rel == "data-plugins.key.sealed" {
			r.Remove(filepath.Join(dir, "data-plugins.key"))
		}
		count++
	}
	if count != len(keys) {
		return errors.New("disallowed app DEK path in keybag")
	}
	return nil
}

// CheckRestoreComplete protects startup when a process died between replacing
// files and accepting the whole set. Only a verified offline restore may retry.
func CheckRestoreComplete(dbPath string) error {
	_, err := os.Lstat(dbPath + ".restoring")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("interrupted restore: keep Core and signer stopped and retry the original verified backup")
}

func syncRestoreDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// ValidateTargets includes sidecars, seals and removals. Apply repeats the
// checks when swapping files, even if a caller performed an earlier preflight.
func (r *Restore) ValidateTargets() error {
	return r.validateTargets(context.Background(), false)
}

func (r *Restore) validateTargets(ctx context.Context, cold bool) error {
	for _, path := range r.absent {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w (%s)", ErrRestoreConflict, filepath.Base(path))
		}
	}
	// Add queues the sidecars before their main database. Reuse those
	// observations before any financial check can open SQLite and reset them.
	present := make(map[string]bool, len(r.files))
	for _, file := range r.files {
		dst := filepath.Clean(file.dst)
		if _, seen := present[dst]; seen {
			return fmt.Errorf("duplicate restore destination %s", filepath.Base(dst))
		}
		info, err := os.Lstat(dst)
		present[dst] = err == nil
		if file.sqlite {
			wal, shm := present[dst+"-wal"], present[dst+"-shm"]
			if (!present[dst] && (wal || shm || present[dst+"-journal"])) || (shm && !wal) {
				return fmt.Errorf("%w (incomplete SQLite destination %s)", ErrRestoreConflict, filepath.Base(dst))
			}
		}
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("restore destination %s is not a regular file", filepath.Base(dst))
		}
		// Only Apply owns the quiescent destination. A live preflight can
		// observe the index between writes and must not read its headers.
		if cold && file.sqlite && present[dst+"-shm"] {
			if err := sqliteutil.CheckWALCoverageContext(ctx, dst); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("%w (unverified SQLite WAL for %s)", ErrRestoreConflict, filepath.Base(dst))
			}
		}
	}
	return nil
}

// Apply retains previous files beside their destinations until the caller
// accepts the replacement. On error, close any opened candidates before
// returning from accept. The last step may commit a separate signer operation.
func (r *Restore) Apply(ctx context.Context, accept func() error) (err error) {
	if err := r.validateTargets(ctx, true); err != nil {
		return err
	}
	for _, check := range r.checks {
		if err := check(ctx); err != nil {
			return err
		}
	}
	previous := make([]string, len(r.files))
	applied := 0
	accepted := false
	rollbackFailed := false
	// Guard both roots before moving even the first key or SQLite sidecar.
	// A failed retry must never clear an earlier interrupted generation.
	var markers []string
	defer func() {
		if rollbackFailed {
			return
		}
		for i := len(markers) - 1; i >= 0; i-- {
			path := markers[i]
			if e := os.Remove(path); e != nil {
				err = errors.Join(err, e)
				continue
			}
			err = errors.Join(err, syncRestoreDir(filepath.Dir(path)))
		}
	}()
	var pending []string
	for _, file := range r.files {
		if file.src == "" {
			continue
		}
		switch filepath.Base(file.dst) {
		case "core.sqlite", "custody.sqlite":
		default:
			continue
		}
		dir := filepath.Dir(file.dst)
		if e := os.MkdirAll(dir, 0700); e != nil {
			return e
		}
		path := file.dst + ".restoring"
		if e := os.Mkdir(path, 0700); errors.Is(e, os.ErrExist) {
			if st, e := os.Lstat(path); e != nil || !st.IsDir() {
				return errors.New("invalid restore marker")
			}
			pending = append(pending, path)
		} else if e != nil {
			return e
		} else {
			markers = append(markers, path)
			if e := syncRestoreDir(dir); e != nil {
				return e
			}
		}
	}
	defer func() {
		for i := applied - 1; i >= 0; i-- {
			old, dst := previous[i], r.files[i].dst
			if !accepted {
				if old != "" {
					if e := os.Rename(old, dst); e != nil {
						rollbackFailed = true
						err = errors.Join(err, fmt.Errorf("restore prior file: %w", e))
						continue
					}
				} else if e := os.Remove(dst); e != nil && !errors.Is(e, os.ErrNotExist) {
					rollbackFailed = true
					err = errors.Join(err, e)
				}
			} else if old != "" {
				_ = os.Remove(old)
			}
			if old != "" {
				_ = os.Remove(filepath.Dir(old))
			}
		}
	}()
	for i, file := range r.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		info, e := os.Lstat(file.dst)
		if e == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("restore destination %s is not a regular file", file.dst)
			}
			tmp, e := os.MkdirTemp(filepath.Dir(file.dst), ".fased-prior-*")
			if e != nil {
				return e
			}
			previous[i] = filepath.Join(tmp, filepath.Base(file.dst))
			if e = os.Rename(file.dst, previous[i]); e != nil {
				_ = os.Remove(tmp)
				return e
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		applied++
		if file.src != "" {
			if e := CopyFileAtomicStreaming(file.src, file.dst, file.uid, file.gid); e != nil {
				return fmt.Errorf("restore %s: %w", filepath.Base(file.dst), e)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if accept != nil {
		if err := accept(); err != nil {
			return err
		}
	}
	accepted = true
	markers = append(markers, pending...)
	return nil
}
