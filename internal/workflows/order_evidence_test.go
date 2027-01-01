package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestReviewedTestnetEvidence(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		t.Run(venue, func(t *testing.T) {
			ctx := t.Context()
			now := time.Unix(1900000000, 0)
			clock := func() time.Time { return now }
			endpoint := "local\x00http://127.0.0.1:11434/v1"
			var providerErr error
			engine, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir(), Now: clock, ReadPaperExposure: reviewExposure(clock), ResearchTarget: func(string, string) (string, error) { return endpoint, providerErr }, CheckAI: func(context.Context, string, string) error { return nil }, ScriptSource: func(context.Context, string) (string, error) { return "source", nil }})
			if err != nil {
				t.Fatal(err)
			}
			defer engine.Close()
			activate := func(d tasks.Task) tasks.Task {
				d.Status = tasks.StatusDraft
				j, e := engine.CreateTask(ctx, d)
				if e != nil {
					t.Fatal(e)
				}
				c, _, e := engine.ReviewControl(ctx, tasks.Control{TaskID: j.ID, Action: "activate"})
				if e != nil {
					t.Fatal(e)
				}
				if j.GoalDomain == tasks.GoalTrading {
					if err := engine.SetConfirmation(ctx, "strict"); err != nil {
						t.Fatal(err)
					}
					if _, err := engine.QuickStart(ctx, c, "owner"); err != tasks.ErrReviewRequired {
						t.Fatalf("strict: %v", err)
					}
					if err := engine.SetConfirmation(ctx, "standard"); err != nil {
						t.Fatal(err)
					}
					j, e = engine.QuickStart(ctx, c, "owner")
				} else {
					j, e = engine.ActivateReviewed(ctx, c)
				}
				if e != nil {
					t.Fatal(e)
				}
				return j
			}
			source := activate(tasks.Task{Name: "Local bars", GoalDomain: tasks.GoalResearch, GoalObjective: "Classify", ExecMode: tasks.ExecAI, ScheduleKind: tasks.ScheduleInterval, ScheduleSpec: tasks.ScheduleSpec{IntervalSec: 60}, Constraints: tasks.TaskConstraints{MaxRuns: 2, ExpiresAt: now.Unix() + 3600}, Attachments: tasks.TaskAttachments{AIProvider: "local", AIModel: "qwen"}, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{{ID: "bars", Kind: tasks.NodeKindCondition, Subtype: "fasedscript", Config: map[string]any{"venue": venue + "_testnet", "symbol": "BTC", "scriptId": "vwap"}}, {ID: "class", Kind: tasks.NodeKindAIGovernor, Subtype: "classification"}}, Edges: []tasks.WorkflowEdge{{ID: "e", Source: "bars", Target: "class", Condition: tasks.EdgeOnSuccess}}}})
			result := fmt.Sprintf(`{"research":{"class":{"account":"local","model":"qwen","kind":"classification","expiresAt":%d,"evidence":[{"source":"FasedScript","id":"vwap","observedAt":%d,"unit":"closed_bars","value":120,"entry":"long","text":"confirmed up"}],"result":{"text":"up","signal":"positive","confidence":0.8,"sources":[1],"abstain":false}}}}`, now.Unix()+180, now.Unix()-10)
			if _, err = engine.Store().RecordRun(ctx, tasks.TaskRun{ID: "evidence", TaskID: source.ID, RevisionVersion: source.ActiveRevision, Status: "completed", TriggerSource: "scheduler", StartedAt: now.Unix() - 1, FinishedAt: now.Unix(), ResultJSON: result}, 0); err != nil {
				t.Fatal(err)
			}
			order := activate(tasks.Task{Name: "Review", Attachments: tasks.TaskAttachments{StrategyID: "trend"}, GoalDomain: tasks.GoalTrading, ApprovalPolicy: tasks.ApprovalSemiAuto, ScheduleKind: tasks.ScheduleOnce, ExecMode: tasks.ExecStandalone, ExecutionBinding: tasks.ExecutionBinding{AccountID: "venue:a", Venue: venue, Symbol: "BTC", Cluster: "testnet"}, Constraints: tasks.TaskConstraints{MaxRuns: 1, ExpiresAt: now.Unix() + 3600, MaxSpendUSD: 15, DailyLossCapUSD: 25}, WorkflowGraph: &tasks.WorkflowGraph{Version: 1, Nodes: []tasks.WorkflowNode{{ID: "action", Kind: tasks.NodeKindAction, Subtype: "trade_order", Config: map[string]any{"cancelAfterMinute": true, "evidenceTask": source.ID, "side": "buy", "orderType": "limit", "entryPrice": 45500.0, "notionalUsd": 13.65}}}}})
			for _, kind := range []string{"", "short", "exit_short"} {
				r := tasks.TaskRun{FinishedAt: now.Unix(), ResultJSON: strings.Replace(result, "long", kind, 1)}
				if _, err := paperSignal(source, r, now.Unix()); err == nil {
					t.Fatalf("accepted %q for positive entry", kind)
				}
			}
			var raw json.RawMessage
			rt := Runtime{Now: clock, Tasks: func() (*tasks.Engine, error) { return engine, nil }, Trade: func() (*trade.Service, error) { return nil, nil }, Review: func(context.Context, trade.OrderRequest) (string, error) { return "wallet", nil }, Queue: func(_ context.Context, _ tasks.Task, _, _ string, b json.RawMessage) (string, error) {
				raw = b
				return "review", nil
			}}
			q := trade.OrderRequest{Venue: venue, Symbol: "BTC", Quantity: boundedQuantity(13.65, 45500), EntryPrice: 45500, Side: trade.SideBuy, Strategy: trade.StrategyLimit}
			if plan, id, _, err := rt.RouteOrder(ctx, order, "run", "action", q); err != nil || id != "review" || plan != nil {
				t.Fatal(id, err)
			}
			if _, err = engine.Store().RecordRun(ctx, tasks.TaskRun{ID: "run", TaskID: order.ID, RevisionVersion: order.ActiveRevision, Status: "pending_approval", ResultJSON: `{"context":{"pendingOrder":{"approvalId":"review"}}}`}, 0); err != nil {
				t.Fatal(err)
			}
			ap := Approval{ToolName: "workflow_trade_order", PayloadJSON: string(raw), CreatedAt: now.Unix(), ID: "review", Status: "pending"}
			p, _, err := rt.ReviewOrder(ctx, ap, raw)
			if err != nil || !p.CancelAfterMinute || p.Evidence == nil || p.Evidence.Run != "evidence" || p.Evidence.Signal.Model != "qwen" {
				t.Fatal(err, p.Evidence)
			}
			// Lose the provider after initial review but before the durable claim.
			ap.Status = "approved"
			rt.Lookup = func(context.Context, string) (Approval, error) { return ap, nil }
			rt.Killed = func(context.Context) bool { return false }
			rt.CheckTestnetEntry = func(context.Context, trade.OrderRequest) error {
				providerErr = fmt.Errorf("provider offline")
				return nil
			}
			if _, err = rt.ExecuteApproval(ctx, ap.ID, raw); err != errEvidence || providerErr == nil {
				t.Fatal("provider failure at final check", err)
			}
			providerErr = nil
			if _, _, err = rt.ReviewOrder(ctx, ap, raw); err != nil {
				t.Fatal("failed preflight consumed dispatch", err)
			}
			local := endpoint
			endpoint = "local\x00https://remote.example"
			if _, _, err = rt.ReviewOrder(ctx, ap, raw); err == nil {
				t.Fatal("changed route")
			}
			endpoint = local
			fresh := now
			now = now.Add(180 * time.Second)
			if _, _, err = rt.ReviewOrder(ctx, ap, raw); err == nil {
				t.Fatal("expired evidence")
			}
			ap.Status = "pending"
			if err := rt.RefreshOrder(ctx, order.ID, ap.ID); err == nil {
				t.Fatal("renewed from stale evidence")
			}
			result = strings.ReplaceAll(result, fmt.Sprint(fresh.Unix()+180), fmt.Sprint(now.Unix()+180))
			if _, err = engine.Store().RecordRun(ctx, tasks.TaskRun{ID: "new", TaskID: source.ID, RevisionVersion: source.ActiveRevision, Status: "completed", TriggerSource: "scheduler", StartedAt: now.Unix() - 1, FinishedAt: now.Unix(), ResultJSON: result}, 0); err != nil {
				t.Fatal(err)
			}
			rt.Queue = func(_ context.Context, _ tasks.Task, _, _ string, b json.RawMessage) (string, error) {
				raw = b
				return "new-review", nil
			}
			rt.RetireReview = func(context.Context, string) error { return nil }
			if err := rt.RefreshOrder(ctx, order.ID, ap.ID); err != nil {
				t.Fatal(err)
			}
			if err := rt.RefreshOrder(ctx, order.ID, ap.ID); err == nil {
				t.Fatal("replayed expired review")
			}
			ap.ID, ap.CreatedAt, ap.PayloadJSON = "new-review", now.Unix(), string(raw)
			if renewed, _, err := rt.ReviewOrder(ctx, ap, raw); err != nil || renewed.Evidence.Run != "new" || renewed.EntryPrice != p.EntryPrice || renewed.Quantity != p.Quantity {
				t.Fatal("invalid renewal", err)
			}
			got, _ := engine.GetTask(ctx, order.ID)
			if got.RunCount != 1 || got.Attachments.GrantID != order.Attachments.GrantID {
				t.Fatal("changed run or grant")
			}
			if _, err = engine.StopTask(ctx, source.ID, "withdraw source"); err != nil {
				t.Fatal(err)
			}
			if _, _, err = rt.ReviewOrder(ctx, ap, raw); err != errEvidence {
				t.Fatal("revoked evidence accepted", err)
			}
		})
	}
}

func TestHeadlineCannotAuthorizeOrder(t *testing.T) {
	q := trade.OrderRequest{Venue: "lighter", Symbol: "BTC", Side: trade.SideBuy}
	sig := trade.PaperSignal{Venue: "lighter_testnet", Symbol: "BTC", Direction: "positive", Confidence: 1, Citations: []trade.PaperCitation{{ID: "Bitcoin", Source: "wire"}}}
	if matchEvidence(sig, q) == nil {
		t.Fatal("a headline authorized an order")
	}
}
