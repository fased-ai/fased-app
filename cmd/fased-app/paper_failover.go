package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
)

// The worker gets a pipe only. Quotes, grants, SQLite and the commit decision
// belong to the supervisor. The first worker exits before receiving its receipt.
func paperFailoverCheck(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 2 && args[0] == "--primary" {
		return paperPrimary(args[1])
	}
	if len(args) == 1 && args[0] == "--worker" {
		var role string
		if _, err := fmt.Fscan(in, &role); err != nil {
			return err
		}
		if role != "entry" && role != "exit" {
			return errors.New("invalid Paper worker role")
		}
		if _, err := fmt.Fprintln(out, role); err != nil {
			return err
		}
		var result string
		if _, err := fmt.Fscan(in, &result); err != nil {
			if role == "entry" && errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if role != "exit" || result != "confirmed" {
			return errors.New("unexpected Paper worker receipt")
		}
		return nil
	}
	if len(args) != 0 {
		return errors.New("paper-failover-check accepts no profile or order arguments")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp("", "fased-paper-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, venue := range []string{marketdata.VenueHyperliquid, marketdata.VenueLighter} {
		if err = checkPaperPair(ctx, root, exe, venue, out); err != nil {
			return err
		}
		if err = checkIndependentPaper(ctx, root, exe, venue, out); err != nil {
			return err
		}
	}
	return nil
}

func checkBars() trade.PaperBars {
	bar := marketdata.Candle{Time: time.Now().Unix() - 60, Open: 100, High: 101, Low: 99, Close: 100, Volume: 100}
	return func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return []marketdata.Candle{bar}, nil
	}
}
func checkOrder(venue string) trade.OrderRequest {
	return trade.OrderRequest{AccountID: "paper", ExecutionMode: trade.ExecutionModePaper, Mode: trade.ModeAIAgent, Source: trade.SourceAIAgent, Venue: venue, Symbol: "BTC", Strategy: trade.StrategyMarket, Side: trade.SideBuy, Quantity: 1, Interval: "1m"}
}
func checkPaperPair(ctx context.Context, root, exe, venue string, out io.Writer) error {
	authority, err := trade.NewPaperAuthority(ctx, root, checkBars())
	if err != nil {
		return err
	}
	defer authority.Close()
	var last string
	var lostAt time.Time
	var recovery time.Duration
	worker := func(ctx context.Context, seat trade.PaperSeat) error {
		r := checkOrder(venue)
		role := "entry"
		if seat.Generation() == 2 {
			if last == "" || seat.LastPlan() != last {
				return errors.New("Paper takeover receipt mismatch")
			}
			role, r.Side, r.ReduceOnly = "exit", trade.SideSell, true
		}
		cmd := exec.CommandContext(ctx, exe, "paper-failover-check", "--worker")
		cmd.Dir = root
		cmd.Env = []string{"HOME=" + root, "TMPDIR=" + root}
		requests, e := cmd.StdoutPipe()
		if e != nil {
			return e
		}
		replies, e := cmd.StdinPipe()
		if e != nil {
			return e
		}
		if e = cmd.Start(); e != nil {
			return e
		}
		defer func() {
			replies.Close()
			if cmd.ProcessState == nil {
				cmd.Wait()
			}
		}()
		if _, e = fmt.Fprintln(replies, role); e != nil {
			return e
		}
		msg, e := bufio.NewReader(requests).ReadString('\n')
		if e != nil || msg != role+"\n" {
			return errors.New("unexpected Paper worker request")
		}
		if role == "exit" {
			recovery = time.Since(lostAt)
		}
		ticket, e := authority.Approve(ctx, seat, role, r)
		if e != nil {
			return e
		}
		plan, e := seat.Execute(ctx, ticket)
		if e != nil {
			return e
		}
		if !plan.Simulated || plan.ID == "" || plan.FilledQty != 1 {
			return errors.New("expected one simulated fill")
		}
		if role == "entry" {
			last = plan.ID
			if e = replies.Close(); e != nil {
				return e
			}
			if e = cmd.Wait(); e != nil {
				return e
			}
			lostAt = time.Now()
			return trade.ErrPaperExecutorLost
		}
		if _, e = fmt.Fprintln(replies, "confirmed"); e != nil {
			return e
		}
		return cmd.Wait()
	}
	if err = authority.Supervise(ctx, worker, worker); err != nil {
		return err
	}
	again, err := authority.Reconnect(ctx)
	if err != nil {
		return err
	}
	defer again.Close()
	st, err := again.Statement(ctx)
	if err != nil {
		return err
	}
	if recovery <= 0 || len(st.Rows) != 2 || len(st.Issues) != 0 || st.Closing != st.Calculated || st.Rows[1].Remaining != 0 {
		return errors.New("Paper failover did not reconcile")
	}
	return json.NewEncoder(out).Encode(map[string]any{"mode": "paper", "synthetic": true, "venue": venue, "generation": 2, "recoveredPlan": last, "handoffMicros": recovery.Microseconds(), "coldReopen": true, "fills": len(st.Rows), "closingUsd": st.Closing})
}
