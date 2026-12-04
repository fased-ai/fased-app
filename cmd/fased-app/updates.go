package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"

	"github.com/fased-ai/fased-app/internal/core"
)

func updatesStatusCommand(args []string, out, errOut io.Writer) error {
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
	if err = c.Do(ctx, http.MethodGet, "/api/v1/updates/status", nil, &v); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(v)
}

func updatesCommand(args []string, out, errOut io.Writer) error {
	if len(args) > 0 && args[0] == "status" {
		return updatesStatusCommand(args[1:], out, errOut)
	}
	return errors.New("usage: fased-app updates status [--data-dir <directory>] | preferences [--request-stdin] [--data-dir <directory>]")
}
