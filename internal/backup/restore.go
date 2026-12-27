package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/fased-ai/fased-app/internal/providersecrets"
)

// Restore is a single verified file set. The caller holds the instance or
// signer lock and closes affected databases before Apply.
type Restore struct {
	files  []replacement
	absent []string
}

type replacement struct {
	src, dst string
	uid, gid int
}

var ErrRestoreConflict = errors.New("backup omits existing execution state, restore into an empty profile")

// RequireAbsent keeps destination-only authority out of a different snapshot.
// Check again after live services stop, before replacing the first file.
func (r *Restore) RequireAbsent(path string) {
	r.absent = append(r.absent, path)
}

func (r *Restore) Remove(path string) {
	r.files = append(r.files, replacement{dst: path})
}

func (r *Restore) Add(src, dst string, uid, gid int, sqlite bool) {
	if sqlite {
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			r.Remove(dst + suffix)
		}
	}
	r.files = append(r.files, replacement{src, dst, uid, gid})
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
	for _, path := range r.absent {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w (%s)", ErrRestoreConflict, filepath.Base(path))
		}
	}
	seen := make(map[string]bool, len(r.files))
	for _, file := range r.files {
		dst := filepath.Clean(file.dst)
		if seen[dst] {
			return fmt.Errorf("duplicate restore destination %s", filepath.Base(dst))
		}
		seen[dst] = true
		info, err := os.Lstat(dst)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("restore destination %s is not a regular file", filepath.Base(dst))
		}
	}
	return nil
}

// Apply retains previous files beside their destinations until the caller
// accepts the replacement. On error, close any opened candidates before
// returning from accept. The last step may commit a separate signer operation.
func (r *Restore) Apply(ctx context.Context, accept func() error) (err error) {
	if err := r.ValidateTargets(); err != nil {
		return err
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
