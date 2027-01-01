package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
)

// Private subprocess of paper-failover-check. It cannot adopt a profile.
// The nomination travels only over an inherited pipe, never stdout.
func paperPrimary(venue string) error {
	if venue != marketdata.VenueHyperliquid && venue != marketdata.VenueLighter {
		return errors.New("invalid synthetic venue")
	}
	pipe := os.NewFile(3, "standby")
	if pipe == nil {
		return errors.New("missing standby pipe")
	}
	defer pipe.Close()
	if st, e := pipe.Stat(); e != nil || st.Mode()&os.ModeNamedPipe == 0 {
		return errors.New("missing standby pipe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	a, err := trade.NewPaperAuthority(ctx, os.TempDir(), checkBars())
	if err != nil {
		return err
	}
	defer a.Close()
	return a.Supervise(ctx, func(ctx context.Context, s trade.PaperSeat) error {
		ticket, err := a.Approve(ctx, s, "entry", checkOrder(venue))
		if err != nil {
			return err
		}
		if _, err = s.Execute(ctx, ticket); err != nil {
			return err
		}
		if err = a.ArmStandby(ctx, s, pipe); err != nil {
			return err
		}
		pipe.Close()
		<-ctx.Done()
		return ctx.Err()
	}, func(context.Context, trade.PaperSeat) error { return errors.New("unexpected worker handoff") })
}

func checkIndependentPaper(ctx context.Context, root, exe, venue string, out io.Writer) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := exec.CommandContext(ctx, exe, "paper-failover-check", "--primary", venue)
	cmd.Dir = root
	cmd.Env = []string{"HOME=" + root, "TMPDIR=" + root}
	cmd.ExtraFiles = []*os.File{w}
	err = cmd.Start()
	w.Close()
	if err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	grant, err := io.ReadAll(io.LimitReader(r, 2049))
	if err != nil || len(grant) == 0 || len(grant) > 2048 {
		return errors.New("failed to arm Paper standby")
	}
	if err = cmd.Process.Kill(); err != nil {
		return err
	}
	if cmd.Wait() == nil {
		return errors.New("expected interrupted synthetic primary")
	}
	return trade.FollowPaper(ctx, root, bytes.NewReader(grant), checkBars(), func(ctx context.Context, a *trade.PaperAuthority, s trade.PaperSeat) error {
		if s.Generation() != 2 || s.LastPlan() == "" {
			return errors.New("missing primary result")
		}
		req := checkOrder(venue)
		if _, e := a.Approve(ctx, s, "entry", req); e == nil {
			return errors.New("duplicate intent accepted")
		}
		req.Side, req.ReduceOnly = trade.SideSell, true
		ticket, e := a.Approve(ctx, s, "exit", req)
		if e != nil {
			return e
		}
		if _, e = s.Execute(ctx, ticket); e != nil {
			return e
		}
		st, e := a.Statement(ctx)
		if e != nil || len(st.Rows) != 2 || st.Rows[1].Remaining != 0 || st.Closing != st.Calculated || len(st.Issues) != 0 {
			return errors.New("independent Paper recovery did not reconcile")
		}
		return json.NewEncoder(out).Encode(map[string]any{"synthetic": true, "mode": "paper", "venue": venue, "independentStandby": true, "generation": s.Generation(), "fills": len(st.Rows), "closingUsd": st.Closing})
	})
}
