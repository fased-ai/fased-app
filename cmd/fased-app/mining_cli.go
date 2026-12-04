package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type miningHTTPDoer interface {
	Do(ctx context.Context, method, path string, in, out any) error
}

func miningCommand(args []string, _ *os.File, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: fased-app mining status|oracle|self-keeper|claim-all|manifest-sync [flags]")
	}
	sub := strings.TrimSpace(args[0])
	switch sub {
	case "status", "oracle", "self-keeper", "claim-all", "manifest-sync":
	default:
		return fmt.Errorf("unknown mining subcommand %q", sub)
	}

	flags := flag.NewFlagSet("mining "+sub, flag.ContinueOnError)
	flags.SetOutput(errOut)
	base, err := defaultDir()
	if err != nil {
		return err
	}
	dir := flags.String("data-dir", base, "private instance directory")
	cluster := flags.String("cluster", "devnet", "Solana cluster (devnet or mainnet-beta)")
	walletID := flags.String("wallet", "", "RoleMining wallet ID")
	toggle := flags.String("toggle", "", "enable or disable self-keeper (on|off)")
	sweep := flags.Bool("sweep", false, "trigger an immediate self-keeper sweep")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, enrolled, err := newLocalCoreClient(ctx, *dir)
	if err != nil {
		return err
	}
	defer c.Close()
	if enrolled {
		err = c.NativeLocalOwner(ctx)
	} else {
		err = c.LoadSession(ctx, *dir)
	}
	if err != nil {
		return err
	}

	return executeMiningCLI(ctx, c, sub, miningCLIOptions{
		Cluster:  *cluster,
		WalletID: *walletID,
		Toggle:   *toggle,
		Sweep:    *sweep,
	}, out)
}

type miningCLIOptions struct {
	Cluster  string
	WalletID string
	Toggle   string
	Sweep    bool
}

func executeMiningCLI(ctx context.Context, c miningHTTPDoer, sub string, opts miningCLIOptions, out io.Writer) error {
	q := url.Values{}
	if cl := strings.TrimSpace(opts.Cluster); cl != "" {
		q.Set("cluster", cl)
	}
	if wid := strings.TrimSpace(opts.WalletID); wid != "" {
		q.Set("walletId", wid)
	}

	switch sub {
	case "status":
		path := "/api/v1/mining/status"
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
		var res map[string]any
		if err := c.Do(ctx, http.MethodGet, path, nil, &res); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(res)

	case "oracle":
		path := "/api/v1/mining/oracle"
		if cl := strings.TrimSpace(opts.Cluster); cl != "" {
			path += "?cluster=" + url.QueryEscape(cl)
		}
		var res map[string]any
		if err := c.Do(ctx, http.MethodGet, path, nil, &res); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(res)

	case "self-keeper":
		var res map[string]any
		switch {
		case strings.TrimSpace(opts.Toggle) != "":
			val := strings.ToLower(strings.TrimSpace(opts.Toggle))
			var enabled bool
			switch val {
			case "on", "true", "1", "enable":
				enabled = true
			case "off", "false", "0", "disable":
				enabled = false
			default:
				return errors.New("--toggle must be on or off")
			}
			if err := c.Do(ctx, http.MethodPost, "/api/v1/mining/self-keeper/toggle", map[string]bool{"enabled": enabled}, &res); err != nil {
				return err
			}
		case opts.Sweep:
			if err := c.Do(ctx, http.MethodPost, "/api/v1/mining/self-keeper/sweep", map[string]any{}, &res); err != nil {
				return err
			}
		default:
			if err := c.Do(ctx, http.MethodGet, "/api/v1/mining/self-keeper", nil, &res); err != nil {
				return err
			}
		}
		return json.NewEncoder(out).Encode(res)

	case "claim-all":
		wid := strings.TrimSpace(opts.WalletID)
		if wid == "" {
			return errors.New("--wallet is required for claim-all")
		}
		body := map[string]any{
			"walletId": wid,
			"cluster":  strings.TrimSpace(opts.Cluster),
		}
		var res map[string]any
		if err := c.Do(ctx, http.MethodPost, "/api/v1/mining/claim-all", body, &res); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(res)

	case "manifest-sync":
		var res map[string]any
		if err := c.Do(ctx, http.MethodPost, "/api/v1/mining/manifest/sync", map[string]any{}, &res); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(res)

	default:
		return fmt.Errorf("unknown mining subcommand %q", sub)
	}
}
