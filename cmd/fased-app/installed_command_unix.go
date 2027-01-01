//go:build !windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func legacyCoreQuoted(corePath string) string {
	return "core='" + strings.ReplaceAll(corePath, "'", "'\\''") + "'\n"
}

func isManagedLegacyV1Launcher(body []byte, expectedCores ...string) bool {
	if !bytes.HasPrefix(body, []byte("#!/bin/sh\n# Fased App installed command v1\n")) {
		return false
	}
	for _, corePath := range expectedCores {
		corePath = strings.TrimSpace(corePath)
		if corePath == "" {
			continue
		}
		if bytes.Contains(body, []byte(legacyCoreQuoted(corePath))) {
			return true
		}
		if absCore, err := filepath.Abs(corePath); err == nil && bytes.Contains(body, []byte(legacyCoreQuoted(absCore))) {
			return true
		}
	}
	return false
}

func installedCommandDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return ensureOwnerCommandDir(home)
}

func ensureOwnerCommandDir(home string) (string, error) {
	if os.Getuid() <= 0 || os.Getuid() != os.Geteuid() {
		return "", errors.New("installed command requires an ordinary owner")
	}
	directory := home
	for _, part := range []string{".local", "bin"} {
		directory = filepath.Join(directory, part)
		if e := os.Mkdir(directory, 0755); e != nil && !errors.Is(e, os.ErrExist) {
			return "", e
		}
		i, e := os.Lstat(directory)
		if e != nil {
			return "", e
		}
		owner, ok := i.Sys().(*syscall.Stat_t)
		if !ok || int(owner.Uid) != os.Getuid() || i.Mode()&os.ModeSymlink != 0 || !i.IsDir() || i.Mode().Perm()&0022 != 0 {
			return "", fmt.Errorf("command directory %q must be owner-controlled, without symlinks or group/other write access", directory)
		}
	}
	return directory, nil
}

func symlinkPointsTo(directory string, info os.FileInfo, linkPath, expectedTarget string) bool {
	if info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(owner.Uid) != os.Getuid() {
		return false
	}
	target, err := os.Readlink(linkPath)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(directory, target)
	}
	cleanTarget := filepath.Clean(target)
	if cleanTarget == filepath.Clean(expectedTarget) {
		return true
	}
	if absExpected, err := filepath.Abs(expectedTarget); err == nil && cleanTarget == filepath.Clean(absExpected) {
		return true
	}
	return false
}

func atomicReplaceWithSymlink(directory, path, corePath string) error {
	tempFile, err := os.CreateTemp(directory, ".fased-command-")
	if err != nil {
		return err
	}
	tempPath := tempFile.Name()
	_ = tempFile.Close()
	_ = os.Remove(tempPath)
	if err := os.Symlink(corePath, tempPath); err != nil {
		return err
	}
	defer os.Remove(tempPath)
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func installCommandAt(home, corePath, root, data string, remote bool) (string, error) {
	return installCommandAtWithPredecessor(home, corePath, root, data, remote, "", "")
}

// Rebind only the exact command installed for the same Local workspace. The
// caller must first verify the protected enrolled target and instance.
func rebindLocalInstalledCommand(home, oldCore, newCore, root, data string) error {
	for n := 0; n < 2; n++ {
		oldPath, err := verifiedInstalledCommand(home, oldCore, root, data, false)
		if err != nil {
			_, newErr := verifiedInstalledCommand(home, newCore, root, data, false)
			return newErr
		}
		if _, err = installCommandAtWithPredecessor(home, newCore, root, data, false, oldCore, oldPath); err != nil {
			return err
		}
	}
	return nil
}

func installCommandAtWithPredecessor(home, corePath, _, _ string, _ bool, predecessor, expectedPath string) (string, error) {
	directory, err := ensureOwnerCommandDir(home)
	if err != nil {
		return "", err
	}
	for _, name := range []string{"fased", "fased-app"} {
		path := filepath.Join(directory, name)
		if expectedPath != "" && path != expectedPath {
			continue
		}
		info, se := os.Lstat(path)
		if errors.Is(se, os.ErrNotExist) {
			if predecessor != "" {
				continue
			}
			if e := os.Symlink(corePath, path); e == nil {
				return path, nil
			} else if !errors.Is(e, os.ErrExist) {
				return "", e
			}
			info, se = os.Lstat(path)
		}
		if se != nil {
			return "", se
		}
		if symlinkPointsTo(directory, info, path, corePath) {
			return path, nil
		}
		matchesPredecessorSymlink := predecessor != "" && symlinkPointsTo(directory, info, path, predecessor)
		matchesManagedLegacy := false
		owner, ok := info.Sys().(*syscall.Stat_t)
		if ok && int(owner.Uid) == os.Getuid() && info.Mode().IsRegular() && info.Mode().Perm() == 0700 {
			prior, re := os.ReadFile(path)
			if re == nil && isManagedLegacyV1Launcher(prior, corePath, predecessor) {
				matchesManagedLegacy = true
			}
		}
		if matchesPredecessorSymlink || matchesManagedLegacy {
			if e := atomicReplaceWithSymlink(directory, path, corePath); e != nil {
				return "", e
			}
			return path, nil
		}
	}
	return "", errors.New("existing commands preserved; choose an unused command path before installing")
}

func installCommand(corePath, root, data string, remote bool, out io.Writer) error {
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	for _, name := range []string{"fased", "fased-app"} {
		path := filepath.Join(home, ".local", "bin", name)
		found, lookupErr := exec.LookPath(name)
		if lookupErr == nil {
			found, lookupErr = filepath.Abs(found)
			if lookupErr != nil || filepath.Clean(found) != path {
				continue
			}
		} else if !errors.Is(lookupErr, exec.ErrNotFound) {
			continue
		}
		installed, err := installCommandAtWithPredecessor(home, corePath, root, data, remote, "", path)
		if err != nil {
			continue
		}
		if out != nil {
			fmt.Fprintln(out, "Command:", installed, "-> unified CLI")
			if i := identifyInstallation(corePath); i.CLIConflict || i.DesktopLaunchers > 1 {
				fmt.Fprintf(out, "Check ownership with doctor before updating. Engine %q, profile %q.\n", corePath, data)
			}
		}
		return nil
	}
	return errors.New("existing commands preserved; choose an unused command path before installing")
}

func removeCommand(corePath, _, _ string, _ bool) error {
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	directory := filepath.Join(home, ".local", "bin")
	for _, name := range []string{"fased", "fased-app"} {
		path := filepath.Join(directory, name)
		i, e := os.Lstat(path)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		owner, ok := i.Sys().(*syscall.Stat_t)
		if !ok || int(owner.Uid) != os.Getuid() {
			continue
		}
		if symlinkPointsTo(directory, i, path, corePath) {
			if e = os.Remove(path); e != nil {
				return e
			}
			continue
		}
		if !i.Mode().IsRegular() || i.Mode().Perm() != 0700 {
			continue
		}
		b, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if isManagedLegacyV1Launcher(b, corePath) {
			if e = os.Remove(path); e != nil {
				return e
			}
		}
	}
	return nil
}

// Select only the exact pass-through symlink (or known managed v1 launcher)
// produced for this installation. Foreign commands remain untouched.
func verifiedInstalledCommand(home, corePath, _, _ string, _ bool) (string, error) {
	directory := filepath.Join(home, ".local", "bin")
	for _, name := range []string{"fased", "fased-app"} {
		path := filepath.Join(directory, name)
		info, e := os.Lstat(path)
		if e != nil {
			continue
		}
		if symlinkPointsTo(directory, info, path, corePath) {
			return path, nil
		}
		owner, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(owner.Uid) != os.Getuid() || !info.Mode().IsRegular() || info.Mode().Perm() != 0700 {
			continue
		}
		b, e := os.ReadFile(path)
		if e == nil && isManagedLegacyV1Launcher(b, corePath) {
			return path, nil
		}
	}
	return "", errors.New("matching installed command is missing; preserve state and repair")
}
