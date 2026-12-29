package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestTaskSourceOrdering(t *testing.T) {
	clocks := bridgeClock{}
	if !clocks.ordered("a", 100) || clocks.ordered("a", 99) || !clocks.ordered("b", 99) {
		t.Fatal("source ordering crossed feeds")
	}
	var seq uint64
	if acceptTaskObservation(&seq, 3, false, 100, 99, 101) || acceptTaskObservation(&seq, 4, true, 100, 99, 101) || acceptTaskObservation(&seq, 5, false, 96, 99, 101) || !acceptTaskObservation(&seq, 6, false, 100, 99, 101) || acceptTaskObservation(&seq, 6, false, 100, 99, 101) {
		t.Fatal("accepted stale or incomplete event or rejected fresh observation")
	}
}

func TestStep6WalletMonitorScope(t *testing.T) {
	ctx := t.Context()
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for _, id := range []string{"a", "b"} {
		if _, err = svc.CreateSolanaTrigger(ctx, trade.CreateSolanaTriggerRequest{WalletID: id, Kind: trade.TriggerKindLimit, InputMint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", OutputMint: "So11111111111111111111111111111111111111112", AmountHuman: "50", TargetPriceUSD: 150, Direction: "below"}); err != nil {
			t.Fatal(err)
		}
	}
	rt := Runtime{Trade: func() (*trade.Service, error) { return svc, nil }}
	res, err := rt.Run(ctx, tasks.Task{GoalDomain: tasks.GoalTrading, ExecutionBinding: tasks.ExecutionBinding{WalletHandle: "@wallet:a"}}, tasks.RunInput{})
	var view struct {
		WalletID         string
		TriggersObserved int
	}
	if err != nil || res.SignalEmitted || json.Unmarshal([]byte(res.ResultJSON), &view) != nil || view.WalletID != "a" || view.TriggersObserved != 1 {
		t.Fatalf("wrong monitor result %s %v", res.ResultJSON, err)
	}
}

func TestWorkflowRevokedWhileReviewingAccount(t *testing.T) {
	ctx := t.Context()
	e, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := reviewedTask(t, e, tasks.Task{Name: "manual", GoalDomain: tasks.GoalTrading, ApprovalPolicy: tasks.ApprovalManual, ExecutionBinding: tasks.ExecutionBinding{Venue: "lighter", AccountID: "venue:a"}})
	if err != nil {
		t.Fatal(err)
	}
	queued := false
	s := Runtime{Tasks: func() (*tasks.Engine, error) { return e, nil }, Review: func(context.Context, trade.OrderRequest) (string, error) {
		_, err := e.Pause(ctx, a.ID, "revoked")
		return "policy", err
	}, Queue: func(context.Context, tasks.Task, string, string, json.RawMessage) (string, error) {
		queued = true
		return "id", nil
	}}
	if _, err = s.QueueOrder(ctx, a, "run", "node", trade.OrderRequest{AccountID: "venue:a", Venue: "lighter", Symbol: "BTC", Quantity: 1}); err == nil || queued {
		t.Errorf("review queued after revoke: %v %v", queued, err)
	}
}

func reviewExposure(now func() time.Time) tasks.ExposureReader {
	return func(_ context.Context, id string) (tasks.PaperExposure, error) {
		return tasks.PaperExposure{TaskID: id, AsOf: now(), InitialCapitalUSD: 1000}, nil
	}
}

func TestWorkflowReviewAfterAccountRead(t *testing.T) {
	for _, during := range []string{"expires", "revoked", "wrong revision", "valid"} {
		t.Run(during, func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1900000000, 0)
			e, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, ReadPaperExposure: reviewExposure(func() time.Time { return now })})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			task, err := reviewedTask(t, e, tasks.Task{Name: "Order", GoalDomain: tasks.GoalTrading, ExecutionBinding: tasks.ExecutionBinding{AccountID: "venue:a"}})
			if err != nil {
				t.Fatal(err)
			}
			p := workflowOrderApprovalPayload{TaskPolicy: task.PolicyHash, TaskID: task.ID, AccountID: "venue:a", RunID: "run", AccountPolicy: "current"}
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			ap := Approval{ToolName: "workflow_trade_order", PayloadJSON: string(raw), CreatedAt: now.Unix(), ID: "review", Status: "pending"}
			rev := task.ActiveRevision
			if during == "wrong revision" {
				rev++
			}
			if _, err = e.Store().RecordRun(ctx, tasks.TaskRun{ID: "run", TaskID: task.ID, RevisionVersion: rev, Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"review"}}}`}, 0); err != nil {
				t.Fatal(err)
			}
			wf := Runtime{Now: func() time.Time { return now }, Tasks: func() (*tasks.Engine, error) { return e, nil }, Review: func(context.Context, trade.OrderRequest) (string, error) {
				switch during {
				case "expires":
					now = now.Add(300 * time.Second)
				case "revoked":
					if _, err := e.Pause(ctx, task.ID, "hold"); err != nil {
						t.Fatal(err)
					}
				}
				return "current", nil
			}}
			_, _, err = wf.ReviewOrder(ctx, ap, raw)
			if (err == nil) != (during == "valid") {
				t.Fatalf("review result %v", err)
			}
		})
	}
}

func TestWorkflowFeedLifetime(t *testing.T) {
	open := func() *marketdata.Service {
		s, err := marketdata.NewService(marketdata.Config{DataDir: t.TempDir(), FixtureMode: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	a, b := open(), open()
	var f Sources
	defer f.Close()
	f.Attach(a, nil, 10)
	ch := f.Market
	f.Attach(a, nil, 20)
	if ch == nil || f.Market != ch || f.marketFeed.since != 10 {
		t.Fatal("reset active subscription")
	}
	f.OnMarket(t.Context(), nil, b, marketdata.Event{Delivery: 1, Timestamp: 20000}, true, 20)
	if f.Market == nil || f.Market == ch || f.marketFeed.seq != 0 {
		t.Fatal("admitted replaced source")
	}
	c, cancel := context.WithCancel(t.Context())
	cancel()
	f.OnMarket(c, nil, a, marketdata.Event{}, true, 21)
	if f.market != b {
		t.Error("canceled delivery replaced a live source")
	}
	f.OnMarket(t.Context(), nil, b, marketdata.Event{}, false, 21)
	if f.Market != nil {
		t.Fatal("closed channel left selectable")
	}
	f.Close()
	f.OnMarket(t.Context(), nil, a, marketdata.Event{}, true, 22)
	if f.marketFeed.close != nil || f.market != nil {
		t.Fatal("subscription retained")
	}
}

func TestWorkflowSweepAuthority(t *testing.T) {
	ctx := t.Context()
	eng, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	calls := 0
	wf := Runtime{Tasks: func() (*tasks.Engine, error) { return eng, nil }, Killed: func(context.Context) bool { return false }, PlanSweep: func(context.Context, string) (custody.SweepPlan, error) {
		return custody.SweepPlan{WalletID: "a", Enabled: true, Eligible: true, Destination: "vault", SweepLamports: 10}, nil
	}, SubmitSweep: func(context.Context, custody.SweepPlan, string, func(context.Context) error) ([]string, error) {
		calls++
		return nil, custody.ErrAmbiguousState
	}}
	for _, policy := range []tasks.ApprovalPolicy{tasks.ApprovalManual, tasks.ApprovalSemiAuto, tasks.ApprovalAuto} {
		a, err := reviewedTask(t, eng, tasks.Task{Name: string(policy), GoalDomain: tasks.GoalPortfolio, ApprovalPolicy: policy, ExecutionBinding: tasks.ExecutionBinding{WalletHandle: "@wallet:a"}, Attachments: tasks.TaskAttachments{StrategyID: "auto-sweep"}})
		if err != nil {
			t.Fatal(err)
		}
		calls = 0
		out, err := wf.Sweep(ctx, "a", a)
		if policy == tasks.ApprovalAuto {
			if calls != 1 || !errors.Is(err, custody.ErrAmbiguousState) || out.Status != "uncertain" {
				t.Error("unproven sweep", calls, out.Status, err)
			}
		} else if calls != 0 || err != nil || out.ActionTaken != "wallet_auto_sweep_preview" {
			t.Error("unexpected dispatch", policy, calls, err)
		}
	}
}

func TestWorkflowUncertainApprovalRestart(t *testing.T) {
	ctx := t.Context()
	cfg := tasks.Config{DataDir: t.TempDir(), ReadPaperExposure: reviewExposure(time.Now)}
	eng, err := tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a, err := reviewedTask(t, eng, tasks.Task{Name: "review", GoalDomain: tasks.GoalTrading, ExecutionBinding: tasks.ExecutionBinding{Venue: "hyperliquid", AccountID: "venue:a"}})
	if err != nil {
		t.Fatal(err)
	}
	p := workflowOrderApprovalPayload{TaskID: a.ID, TaskPolicy: a.PolicyHash, AccountPolicy: "current", RunID: "run", AccountID: "venue:a", Venue: "hyperliquid", Symbol: "BTC", Quantity: 1, EntryPrice: 100, Strategy: trade.StrategyLimit, Side: trade.SideBuy}
	raw, _ := json.Marshal(p)
	ap := Approval{ID: "review", Status: "approved", ToolName: "workflow_trade_order", PayloadJSON: string(raw), CreatedAt: time.Now().Unix()}
	if _, err = eng.Store().RecordRun(ctx, tasks.TaskRun{ID: "run", TaskID: a.ID, Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"review"}}}`}, 0); err != nil {
		t.Fatal(err)
	}
	calls := 0
	ts, err := trade.NewService(trade.Config{DataDir: t.TempDir(), BindAccount: func(context.Context, trade.OrderRequest) (trade.AccountScope, error) {
		return trade.AccountScope{Network: "testnet", PolicyID: "current"}, nil
	}, LiveExecutor: func(context.Context, trade.OrderRequest, float64) (trade.LiveExecReceipt, error) {
		calls++
		return trade.LiveExecReceipt{}, trade.ErrExecutionUncertain
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	wf := Runtime{Now: time.Now, Tasks: func() (*tasks.Engine, error) { return eng, nil }, Trade: func() (*trade.Service, error) { return ts, nil }, Lookup: func(context.Context, string) (Approval, error) { return ap, nil }, Review: func(context.Context, trade.OrderRequest) (string, error) { return "current", nil }, Killed: func(context.Context) bool { return false }}
	if _, err = wf.ExecuteApproval(ctx, ap.ID, raw); !errors.Is(err, trade.ErrExecutionUncertain) || calls != 1 {
		t.Fatal("dispatch", calls, err)
	}
	if err = eng.Close(); err != nil {
		t.Fatal(err)
	}
	eng, err = tasks.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, err = wf.ExecuteApproval(ctx, ap.ID, raw); err == nil || calls != 1 {
		t.Fatal("duplicate dispatch", calls, err)
	}
	runs, err := eng.ListRuns(ctx, a.ID, 1)
	if err != nil || len(runs) != 1 || runs[0].Status != "uncertain" {
		t.Fatal("lost uncertain run", runs, err)
	}
}

func TestC2ApprovalNotice(t *testing.T) {
	task := tasks.Task{ID: "t", Tainted: true}
	run := tasks.TaskRun{ID: "r", TaskID: "t", Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"a"}}}`}
	valid := Approval{ID: "a", Status: "pending", ToolName: "workflow_trade_order", CreatedAt: 100, PayloadJSON: `{"accountPolicy":"a","taskPolicy":"p","taskId":"t","runId":"r"}`}
	var got []Approval
	ap := valid
	rt := Runtime{Now: func() time.Time { return time.Unix(400, 0) }, Lookup: func(context.Context, string) (Approval, error) { return ap, nil }, AlertApproval: func(_ context.Context, a Approval) { got = append(got, a) }}
	rt.Notify(t.Context(), task, run)
	valid.CreatedAt = 101
	for label, change := range map[string]func(*Approval){
		"other run": func(a *Approval) {
			a.PayloadJSON = `{"accountPolicy":"a","taskPolicy":"p","taskId":"t","runId":"other"}`
		},
		"other task": func(a *Approval) {
			a.PayloadJSON = `{"accountPolicy":"a","taskPolicy":"p","taskId":"other","runId":"r"}`
		},
		"decided":          func(a *Approval) { a.Status = "approved" },
		"other tool":       func(a *Approval) { a.ToolName = "other" },
		"different record": func(a *Approval) { a.ID = "b" },
	} {
		ap = valid
		change(&ap)
		before := len(got)
		rt.Notify(t.Context(), task, run)
		if len(got) != before {
			t.Errorf("alerted for %s", label)
		}
	}
	ap = valid
	rt.Notify(t.Context(), task, run)
	if len(got) != 1 || !got[0].Tainted || got[0].ID != "a" {
		t.Fatalf("want only the fresh tainted approval, got %d alerts", len(got))
	}
}

func reviewedTask(t *testing.T, e *tasks.Engine, draft tasks.Task) (tasks.Task, error) {
	t.Helper()
	ctx := t.Context()
	draft.Status = tasks.StatusDraft
	draft.Constraints = tasks.TaskConstraints{MaxRuns: 5, MaxSpendUSD: 250}
	a, err := e.CreateTask(ctx, draft)
	if err != nil {
		return a, err
	}
	review, _, err := e.ReviewControl(ctx, tasks.Control{TaskID: a.ID, Action: "activate"})
	if err != nil {
		return a, err
	}
	return e.ActivateReviewed(ctx, review)
}

func TestRoutedOrderSummary(t *testing.T) {
	for _, tc := range []struct{ mode, network, label string }{
		{"live", "testnet", "testnet"},
		{"live", "mainnet", "mainnet"},
		{"live", "", "live"},
		{"paper", "testnet", "paper"},
	} {
		plan := &trade.OrderPlan{ID: "order", ExecutionMode: tc.mode, ExecutionNetwork: tc.network, Strategy: "limit", Side: "buy", Symbol: "BTC"}
		if got := approvedOrderSummary(plan); got != "Approved & routed LIMIT BUY BTC ("+tc.label+": order)" {
			t.Errorf("wrong approval destination: %s", got)
		}
		if got := routedOrderSummary("buy", "BTC", 13.65, plan); got != "Order BUY BTC $13.65 ("+tc.label+") routed: order" {
			t.Errorf("wrong amount or destination: %s", got)
		}
	}
}
