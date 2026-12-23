package workflows

import (
	"context"
	"encoding/json"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"testing"
	"time"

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
	a, err := e.CreateTask(ctx, tasks.Task{Name: "manual", GoalDomain: tasks.GoalTrading, Status: tasks.StatusActive, ApprovalPolicy: tasks.ApprovalManual, ExecutionBinding: tasks.ExecutionBinding{Venue: "lighter", AccountID: "venue:a"}})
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

func TestWorkflowReviewAfterAccountRead(t *testing.T) {
	for _, during := range []string{"expires", "revoked", "wrong revision", "valid"} {
		t.Run(during, func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1900000000, 0)
			e, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			task, err := e.CreateTask(ctx, tasks.Task{Name: "Order", GoalDomain: tasks.GoalTrading, Status: tasks.StatusActive, ExecutionBinding: tasks.ExecutionBinding{AccountID: "venue:a"}})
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
