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

type miningHeaderHTTPDoer interface {
	DoWithHeaders(ctx context.Context, method, path string, headers map[string]string, in, out any) error
}

func miningCommandTimeout(sub string) time.Duration {
	if strings.EqualFold(strings.TrimSpace(sub), "claim-all") {
		return 120 * time.Second
	}
	return 30 * time.Second
}

func miningCommand(args []string, in *os.File, out, errOut io.Writer) error {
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
	stepUp := flags.Bool("step-up", false, "authorize manual claim-all with owner password step-up")
	ownerPassFile := flags.String("owner-password-file", "", "file containing owner password for step-up authorization")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}

	var stepUpPassword string
	if sub == "claim-all" && (*stepUp || strings.TrimSpace(*ownerPassFile) != "") {
		pw, pwErr := readCLIOwnerPassword(in, errOut, *ownerPassFile)
		if pwErr != nil {
			return pwErr
		}
		stepUpPassword = pw
	}

	ctx, cancel := context.WithTimeout(context.Background(), miningCommandTimeout(sub))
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
		Cluster:        *cluster,
		WalletID:       *walletID,
		Toggle:         *toggle,
		Sweep:          *sweep,
		StepUp:         *stepUp || stepUpPassword != "",
		StepUpPassword: stepUpPassword,
	}, out)
}

type miningCLIOptions struct {
	Cluster        string
	WalletID       string
	Toggle         string
	Sweep          bool
	StepUp         bool
	StepUpPassword string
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
		var hdrs map[string]string
		if opts.StepUp || strings.TrimSpace(opts.StepUpPassword) != "" {
			if strings.TrimSpace(opts.StepUpPassword) == "" {
				return errors.New("owner password required for --step-up")
			}
			var stepResp struct {
				StepUpToken string `json:"stepUpToken"`
			}
			if err := c.Do(ctx, http.MethodPost, "/api/v1/auth/step-up", map[string]string{
				"password": opts.StepUpPassword,
				"action":   "mining-claim-all",
				"walletId": wid,
			}, &stepResp); err != nil {
				return err
			}
			if strings.TrimSpace(stepResp.StepUpToken) == "" {
				return errors.New("step-up token missing from server response")
			}
			hdrs = map[string]string{"X-Fased-Step-Up": stepResp.StepUpToken}
		}
		body := map[string]any{
			"walletId": wid,
			"cluster":  strings.TrimSpace(opts.Cluster),
		}
		var res map[string]any
		if len(hdrs) > 0 {
			hc, ok := c.(miningHeaderHTTPDoer)
			if !ok {
				return errors.New("client does not support step-up headers")
			}
			if err := hc.DoWithHeaders(ctx, http.MethodPost, "/api/v1/mining/claim-all", hdrs, body, &res); err != nil {
				return err
			}
		} else if err := c.Do(ctx, http.MethodPost, "/api/v1/mining/claim-all", body, &res); err != nil {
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
