package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"runtime"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
	"github.com/fased-ai/fased-app/internal/update"
)

func applicationUpdatesStatusCommand(args []string, out, errOut io.Writer) error {
	f := flag.NewFlagSet("updates status", flag.ContinueOnError)
	f.SetOutput(errOut)
	base, err := defaultDir()
	if err != nil {
		return err
	}
	dir := f.String("data-dir", base, "private instance directory; existing CLI login required")
	if err = f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("updates status is read-only; unexpected arguments")
	}
	ctx := context.Background()
	c, err := core.NewClient(ctx, *dir)
	if err != nil {
		return err
	}
	defer c.Close()
	if err = loadUpdateSession(ctx, c, *dir); err != nil {
		return err
	}
	var v json.RawMessage
	if err = c.Do(ctx, http.MethodGet, "/api/v1/updates/application", nil, &v); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(v)
}

func updatesCommand(args []string, out, errOut io.Writer) error {
	if len(args) > 0 && args[0] == "status" {
		return applicationUpdatesStatusCommand(args[1:], out, errOut)
	}
	if len(args) == 1 && args[0] == "compatibility" {
		contract := core.UpdateContract()
		return json.NewEncoder(out).Encode(struct {
			Version            int             `json:"version"`
			Target             update.Target   `json:"target"`
			Contract           update.Contract `json:"contract"`
			WalletSigner       bool            `json:"walletSigner"`
			FinancialExecution bool            `json:"financialExecution"`
			UpdaterEnabled     bool            `json:"updaterEnabled"`
		}{Version: 1, Target: update.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}, Contract: contract})
	}
	if len(args) == 0 || args[0] != "inspect" {
		return errors.New("usage: fased-app updates status | preferences [--request-stdin] [--data-dir <directory>] | compatibility | inspect --development --manifest <file> --trust-file <file> --inventory <file> --artifact-dir <directory>")
	}
	f := flag.NewFlagSet("updates inspect", flag.ContinueOnError)
	f.SetOutput(errOut)
	dev := f.Bool("development", false, "explicit disposable development trust; never installation authority")
	m := f.String("manifest", "", "signed development envelope")
	t := f.String("trust-file", "", "explicit development public trust (no built-in or public fallback)")
	i := f.String("inventory", "", "disposable state inventory, not an installed-state probe")
	dir := f.String("artifact-dir", "", "complete local artifact directory; no download or execution")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if !*dev || f.NArg() != 0 || *m == "" || *t == "" || *i == "" || *dir == "" {
		return errors.New("explicit development mode and all input paths required; automatic updates unavailable")
	}
	mb, err := update.ReadDocument(*m)
	if err != nil {
		return err
	}
	tb, err := update.ReadDocument(*t)
	if err != nil {
		return err
	}
	ib, err := update.ReadDocument(*i)
	if err != nil {
		return err
	}
	p, err := update.Inspect(mb, tb, ib, *dir, time.Now().Unix())
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(p)
}
