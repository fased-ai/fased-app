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

func resolveRecoverSignerDirs(dataDir, explicitSignerDir string) []string {
	if clean := strings.TrimSpace(explicitSignerDir); clean != "" {
		return []string{clean}
	}
	absData, _ := filepath.Abs(strings.TrimSpace(dataDir))
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	add(absData)
	// Hardened Linux server topology pairs /var/lib/fased-app with /var/lib/fased-signer.
	if absData == "/var/lib/fased-app" {
		add("/var/lib/fased-signer")
	}
	// Two-process local Linux topology pairs ~/.local/share/fased-app(-v2) with ~/.local/share/fased-signer.
	if parent := filepath.Dir(absData); parent != "" {
		base := filepath.Base(absData)
		if strings.HasPrefix(base, "fased-app") {
			add(filepath.Join(parent, "fased-signer"))
		}
	}
	return out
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
	signerUpdated, e := custody.RecoverOwnersOffline(ctx, resolveRecoverSignerDirs(*dir, *signerDir), string(a), strings.TrimSpace(*signerDir) != "", func() error { return core.RecoverPassword(ctx, *dir, string(a)) })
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
