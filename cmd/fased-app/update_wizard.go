package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/update"
)

func formatDesktopReleaseSummary(out io.Writer, desk core.DesktopReleaseCheckView) {
	if desk.UpdateAvailable {
		fmt.Fprintf(out, "Update available: %s -> %s (%s)\nRun `fased update self` to upgrade binaries in place with SHA-256 verification.\n", desk.InstalledVersion, desk.LatestVersion, desk.ReleaseURL)
		return
	}
	fmt.Fprintf(out, "Already current (%s)\n", desk.InstalledVersion)
}

func ordinaryUpdateCommand(args []string, _ *os.File, out, errOut io.Writer) error {
	action := "check"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		args = args[1:]
	}
	switch action {
	case "status", "check", "self":
	default:
		return errors.New("usage: fased update [status|check|self]")
	}
	if action == "self" {
		return selfUpdateCLICommand(args, out, errOut)
	}
	f := flag.NewFlagSet("update", flag.ContinueOnError)
	f.SetOutput(errOut)
	base, e := defaultDir()
	if e != nil {
		return e
	}
	dir := f.String("data-dir", base, "existing instance")
	remote := f.Bool("remote", false, "update the connected Remote instance")
	if e = f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 {
		return errors.New("unexpected update arguments")
	}
	ctx := context.Background()
	var client *core.Client
	var err error
	if *remote {
		client, err = connectedRemoteClient(ctx, *dir)
	} else {
		client, err = openLocalCoreClient(ctx, *dir)
	}
	if err != nil {
		return err
	}
	defer client.Close()
	if action == "status" {
		var raw json.RawMessage
		if err = client.Do(ctx, http.MethodGet, "/api/v1/updates/status", nil, &raw); err != nil {
			return err
		}
		_, err = out.Write(append(raw, '\n'))
		return err
	}
	var desk core.DesktopReleaseCheckView
	if err = client.Do(ctx, http.MethodGet, "/api/v1/updates/desktop-release", nil, &desk); err != nil {
		return err
	}
	formatDesktopReleaseSummary(out, desk)
	return nil
}

func newLocalCoreClient(ctx context.Context, dir string) (*core.Client, bool, error) {
	c, err := core.NewClient(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	return c, false, nil
}

func openLocalCoreClient(ctx context.Context, dir string) (*core.Client, error) {
	c, err := core.NewClient(ctx, dir)
	if err != nil {
		return nil, err
	}
	if err = loadUpdateSession(ctx, c, dir); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func loadUpdateSession(ctx context.Context, c *core.Client, dir string) error {
	if err := c.LoadSession(ctx, dir); err == nil {
		return nil
	}
	return c.LocalOwner(ctx)
}

func selfUpdateCLICommand(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("update self", flag.ContinueOnError)
	f.SetOutput(errOut)
	checkOnly := f.Bool("check", false, "check for a newer release without replacing binaries")
	manifestURL := f.String("manifest-url", update.DefaultDesktopManifestURL, "HTTPS URL to desktop-release-manifest.json")
	targetDir := f.String("target-dir", "", "directory containing fased-app binary (defaults to running executable directory)")
	jsonOut := f.Bool("json", false, "output JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected update self arguments")
	}
	dir := strings.TrimSpace(*targetDir)
	if dir == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		dir = filepath.Dir(exe)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := update.SelfUpdateCLI(ctx, update.CLISelfUpdateOptions{
		CurrentVersion: core.Version,
		TargetDir:      dir,
		ManifestURL:    strings.TrimSpace(*manifestURL),
		CheckOnly:      *checkOnly,
	})
	if err != nil {
		return err
	}
	if *jsonOut {
		return json.NewEncoder(out).Encode(res)
	}
	if !res.UpdateAvailable {
		fmt.Fprintf(out, "Already current (%s)\n", res.CurrentVersion)
		return nil
	}
	if !res.Applied {
		fmt.Fprintf(out, "Update available: %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.AssetName)
		return nil
	}
	fmt.Fprintf(out, "Updated %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, strings.Join(res.UpdatedBinaries, ", "))
	return nil
}
