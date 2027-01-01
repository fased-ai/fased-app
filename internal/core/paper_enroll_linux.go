package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/fased-ai/fased-app/internal/backup"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
	"golang.org/x/sys/unix"
)

// enrollPaperPair is the offline filesystem step only. Keep it out of the
// normal installer until the owner cutover can independently exclude older
// copies. Never infer permission from a successful local ledger inspection.
func enrollPaperPair(ctx context.Context, dir, signer, path, coreIdentity, vaultIdentity string) error {
	return enrollReviewedPair(ctx, dir, signer, path, coreIdentity, vaultIdentity, "")
}

// Do not compute review from the candidate. It must come from a separately
// verified historical disposition, supplied by the offline operator.
func enrollReviewedPair(ctx context.Context, dir, signer, path, coreIdentity, vaultIdentity, review string) error {
	vault := filepath.Join(signer, "signer-vault")
	roots := []string{dir, vault, filepath.Dir(path)}
	if filepath.Clean(path) != path || strings.ContainsAny(path, "\r\n\x00") || len(path) > 4095 {
		return os.ErrInvalid
	}
	ids := []string{}
	for i, d := range roots {
		real, e := filepath.EvalSymlinks(d)
		if e != nil || d != real || !filepath.IsAbs(d) || privateFenceDir(d) != nil {
			return os.ErrInvalid
		}
		for _, other := range roots[:i] {
			if strings.HasPrefix(d+"/", other+"/") || strings.HasPrefix(other+"/", d+"/") {
				return os.ErrInvalid
			}
		}
		info, e := os.Stat(d)
		if e != nil {
			return e
		}
		ids = append(ids, pairIdentity(info))
	}
	if ids[0] == ids[1] || ids[0] == ids[2] || ids[1] == ids[2] {
		return os.ErrInvalid
	}
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		return os.ErrExist
	}
	fences := []sourceFence{{dir: dir, name: "instance.lock"}, {dir: vault, name: "signer.lock"}}
	var held []*os.File
	for i, f := range fences {
		for _, name := range []string{retiredSource, "paper.authority", ".paper-locks"} {
			if _, e := os.Lstat(filepath.Join(f.dir, name)); !os.IsNotExist(e) {
				return os.ErrExist
			}
		}
		name := filepath.Join(f.dir, f.name)
		st, e := os.Lstat(name)
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || protectPath(name, st) != nil {
			return os.ErrInvalid
		}
		lock, e := LockInstance(name)
		if e != nil {
			return e
		}
		defer lock.Close()
		fences[i].lock = lock
		db := filepath.Join(f.dir, []string{"core.sqlite", "custody.sqlite"}[i])
		if e = backup.CheckRestoreComplete(db); e != nil {
			return e
		}
		if e = backup.CheckRetiredCopy(db); e != nil {
			return e
		}
		id, e := backup.RetirementIdentity(db)
		if e != nil || id == "" || id != []string{coreIdentity, vaultIdentity}[i] {
			return errors.New("offline profile identity mismatch")
		}
		file, e := os.Open(db)
		if e != nil {
			return e
		}
		defer file.Close()
		held = append(held, lock.file, file)
	}
	if e := custody.CheckPaperSignerLedger(ctx, filepath.Join(vault, "custody.sqlite")); e != nil {
		return e
	}
	if e := checkColdFinancialWAL(ctx, dir); e != nil {
		return e
	}
	if e := checkReviewedHandoff(ctx, dir, review, &trade.PaperHistory{}); e != nil {
		return e
	}
	for _, file := range held {
		if e := reserveRetirementHandle(file); e != nil {
			return e
		}
	}
	if e := ctx.Err(); e != nil {
		return e
	}

	// Publish the authority last. A partial exchange keeps completed barriers
	// in place and cannot issue a generation. Never automatically undo a fence.
	for i := len(fences) - 1; i >= 0; i-- {
		f := fences[i]
		if e := f.exchange(".paper-locks"); e != nil {
			return e
		}
		st, e := os.Lstat(filepath.Join(f.dir, ".paper-locks", f.name))
		original, err := f.lock.file.Stat()
		if e != nil || err != nil || !os.SameFile(st, original) {
			return os.ErrInvalid
		}
		if e = writeEnrollment(filepath.Join(f.dir, "paper.authority"), func(os.FileInfo) string { return path + "\n" }); e != nil {
			return e
		}
	}
	if e := confirmRetirementHandles(held); e != nil {
		return e
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := writeEnrollment(path, func(info os.FileInfo) string {
		header := fmt.Sprintf("F2-v1 %s %s %s\n", ids[0], ids[1], pairIdentity(info))
		if review != "" {
			header += review + "\n"
		}
		return header + fmt.Sprintf("%020d\n", 0)
	}); e != nil {
		return e
	}
	return confirmRetirementHandles(held)
}
func pairIdentity(info os.FileInfo) string {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
}

func writeEnrollment(path string, content func(os.FileInfo) string) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".pair-preparing-")
	if e != nil {
		return e
	}
	defer f.Close()
	staged := true
	defer func() {
		if staged {
			os.Remove(f.Name())
		}
	}()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	data := content(info)
	if _, e = f.WriteString(data); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	b, e := os.ReadFile(f.Name())
	if e != nil || string(b) != data {
		return os.ErrInvalid
	}
	if e = unix.Renameat2(unix.AT_FDCWD, f.Name(), unix.AT_FDCWD, path, unix.RENAME_NOREPLACE); e != nil {
		return e
	}
	staged = false
	d, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	return errors.Join(d.Sync(), d.Close())
}
