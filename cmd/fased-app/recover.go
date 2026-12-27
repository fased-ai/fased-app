package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/custody"
	"golang.org/x/term"
)

// A profile name prefix is not a binding. Never reset two vaults merely
// because both happen to exist next to a Core directory.
func resolveRecoverSignerDirs(dataDir, explicitSignerDir string) []string {
	if clean := strings.TrimSpace(explicitSignerDir); clean != "" {
		return []string{normalizeSignerRootDir(clean)}
	}
	dir, err := filepath.Abs(strings.TrimSpace(dataDir))
	if err != nil {
		return nil
	}
	if base := filepath.Base(dir); base != "fased-app" && base != "fased-app-v2" {
		return []string{dir}
	}
	sibling := filepath.Join(filepath.Dir(dir), "fased-signer")
	present := 0
	for _, root := range []string{dir, sibling} {
		if _, err := os.Lstat(filepath.Join(root, "signer-vault", "custody.sqlite")); !errors.Is(err, os.ErrNotExist) {
			present++
		}
	}
	if present > 1 {
		return nil
	}
	return []string{dir, sibling}
}

func recoverCommand(args []string, in *os.File, out, errOut io.Writer) error {
	d, e := core.DefaultDataDir()
	if e != nil {
		return e
	}
	f := flag.NewFlagSet("recover", flag.ContinueOnError)
	f.SetOutput(errOut)
	dir := f.String("data-dir", d, "existing instance state")
	signerDir := f.String("signer-data-dir", "", "optional isolated fased-signer state directory (auto-detected if empty)")
	if e = f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 || !term.IsTerminal(int(in.Fd())) {
		return errors.New("recovery requires the OS owner's terminal; passwords are never command arguments")
	}
	dirs := resolveRecoverSignerDirs(*dir, *signerDir)
	if len(dirs) == 0 {
		return errors.New("cannot identify one signer, specify --signer-data-dir")
	}
	fmt.Fprintln(errOut, "Stop fased-app and fased-signer first. Recovery replaces the owner password across Core and Signer (when present) and revokes all sessions.")
	fmt.Fprint(errOut, "New owner password: ")
	a, e := term.ReadPassword(int(in.Fd()))
	fmt.Fprintln(errOut)
	if e != nil {
		return e
	}
	defer clear(a)
	fmt.Fprint(errOut, "Confirm new password: ")
	b, e := term.ReadPassword(int(in.Fd()))
	fmt.Fprintln(errOut)
	defer clear(b)
	if e != nil || string(a) != string(b) {
		return errors.New("password confirmation differs")
	}
	ctx := context.Background()
	signerUpdated, e := custody.RecoverOwnersOffline(ctx, dirs, string(a), strings.TrimSpace(*signerDir) != "", func() error { return core.RecoverPassword(ctx, *dir, string(a)) })
	if e != nil {
		return e
	}
	if signerUpdated {
		fmt.Fprintln(out, "Owner password replaced across Core and custody signer; all sessions revoked. Restart fased-signer and fased-app, then sign in.")
	} else {
		fmt.Fprintln(out, "Owner password replaced in Core; all sessions revoked. Restart the engine and sign in.")
	}
	return nil
}
