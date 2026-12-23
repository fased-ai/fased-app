//go:build windows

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
)

func installedCommandDir() (string, error) {
	base := strings.TrimSpace(os.Getenv("LocalAppData"))
	if base == "" {
		dir, err := os.UserCacheDir()
		if err != nil || strings.TrimSpace(dir) == "" {
			return "", errors.New("cannot determine Windows LocalAppData directory")
		}
		base = dir
	}
	return filepath.Join(base, "Fased App", "bin"), nil
}

func windowsShimBodies(corePath string) [][]byte {
	bodies := [][]byte{[]byte(fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", corePath))}
	if absCore, err := filepath.Abs(corePath); err == nil && absCore != corePath {
		bodies = append(bodies, []byte(fmt.Sprintf("@echo off\r\n\"%s\" %%*\r\n", absCore)))
	}
	return bodies
}

func windowsShimMatches(body []byte, corePath string) bool {
	for _, want := range windowsShimBodies(corePath) {
		if bytes.Equal(body, want) {
			return true
		}
	}
	return false
}

func installCommand(corePath, _, _ string, _ bool, out io.Writer) error {
	binDir, err := installedCommandDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		return err
	}
	body := windowsShimBodies(corePath)[0]
	for _, name := range []string{"fased.cmd", "fased-app.cmd"} {
		cmdName := strings.TrimSuffix(name, ".cmd")
		shimPath := filepath.Join(binDir, name)
		found, lookupErr := exec.LookPath(cmdName)
		if lookupErr == nil {
			if absFound, absErr := filepath.Abs(found); absErr != nil || !strings.EqualFold(filepath.Clean(absFound), filepath.Clean(shimPath)) {
				continue
			}
		} else if !errors.Is(lookupErr, exec.ErrNotFound) {
			continue
		}
		info, statErr := os.Lstat(shimPath)
		if errors.Is(statErr, os.ErrNotExist) {
			f, openErr := os.OpenFile(shimPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
			if openErr == nil {
				_, we := f.Write(body)
				ce := f.Close()
				if we != nil {
					return we
				}
				if ce != nil {
					return ce
				}
				if out != nil {
					fmt.Fprintln(out, "Command:", shimPath, "-> unified CLI")
				}
				return nil
			}
			if !errors.Is(openErr, os.ErrExist) {
				return openErr
			}
			info, statErr = os.Lstat(shimPath)
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode().IsRegular() && info.Size() <= 4096 {
			existing, rErr := os.ReadFile(shimPath)
			if rErr == nil && windowsShimMatches(existing, corePath) {
				if out != nil {
					fmt.Fprintln(out, "Command:", shimPath, "-> unified CLI")
				}
				return nil
			}
		}
	}
	return errors.New("existing commands preserved; choose an unused command path before installing")
}

func removeCommand(corePath, _, _ string, _ bool) error {
	binDir, err := installedCommandDir()
	if err != nil {
		return nil
	}
	for _, name := range []string{"fased.cmd", "fased-app.cmd"} {
		shimPath := filepath.Join(binDir, name)
		info, err := os.Lstat(shimPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 4096 {
			continue
		}
		body, err := os.ReadFile(shimPath)
		if err != nil {
			return err
		}
		if windowsShimMatches(body, corePath) {
			if err := os.Remove(shimPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func verifiedInstalledCommand(_ string, corePath, _, _ string, _ bool) (string, error) {
	binDir, err := installedCommandDir()
	if err != nil {
		return "", err
	}
	for _, name := range []string{"fased.cmd", "fased-app.cmd"} {
		shimPath := filepath.Join(binDir, name)
		info, err := os.Lstat(shimPath)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			continue
		}
		body, err := os.ReadFile(shimPath)
		if err == nil && windowsShimMatches(body, corePath) {
			return shimPath, nil
		}
	}
	return "", errors.New("matching installed command is missing; preserve state and repair")
}
