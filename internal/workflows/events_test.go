package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/worldintel"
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

type observationList []tasks.Observation

func (s *observationList) PublishEvent(tasks.TaskEvent)             {}
func (s *observationList) HasActiveEventTasks(context.Context) bool { return true }
func (s *observationList) Observe(_ context.Context, ev tasks.Observation) int {
	*s = append(*s, ev)
	return 1
}

func TestObservationIdentitySurvivesRedelivery(t *testing.T) {
	var seen observationList
	c := bridgeClock{}
	for _, at := range []int64{1900000000, 1900000001} {
		c.market(t.Context(), &seen, marketdata.Event{Type: "trade", Venue: "hyperliquid", Symbol: "BTC", Timestamp: at, Payload: marketdata.TradeTick{ID: "42", Time: 1900000000000}})
		c.intel(t.Context(), &seen, worldintel.StreamEvent{Type: "analysis", Timestamp: at, Lane: worldintel.LaneFast, Story: &worldintel.CanonicalStory{StoryID: "st_one", ReceivedAtMs: at * 1000}})
		c.intel(t.Context(), &seen, worldintel.StreamEvent{Type: "urgent", Timestamp: at, Event: &worldintel.IntelEvent{SourceID: "feed", ID: "article", Urgency: .9, PublishedAt: 1900000000}})
	}
	if len(seen) != 8 {
		t.Fatal(len(seen))
	}
	for i := range 4 {
		if seen[i].Source != seen[i+4].Source || seen[i].Timestamp != seen[i+4].Timestamp {
			t.Errorf("%s got a fresh identity on redelivery", seen[i].Topic)
		}
	}
	if seen[0].Source != seen[1].Source || seen[2].Source == seen[3].Source {
		t.Fatal("alias or revision identity mismatch")
	}
}

type gapSink struct {
	observationList
	gaps []tasks.TaskEvent
}

func (g *gapSink) PublishEvent(ev tasks.TaskEvent) { g.gaps = append(g.gaps, ev) }
func TestSequenceGapNeverTriggersTask(t *testing.T) {
	sink := &gapSink{}
	f := Sources{Market: make(chan marketdata.Event), Intel: make(chan worldintel.StreamEvent)}
	f.marketFeed.reset(100)
	f.intelFeed.reset(100)
	for _, n := range []uint64{7, 8, 8} {
		f.OnMarket(t.Context(), sink, nil, marketdata.Event{Delivery: n, Gap: n == 7, Timestamp: 100, Type: "trade", Venue: "lighter", Symbol: "BTC", Payload: marketdata.TradeTick{Time: 100000, ID: "42"}}, true, 100)
		f.OnIntel(t.Context(), sink, nil, worldintel.StreamEvent{Delivery: n, Timestamp: 100, Event: &worldintel.IntelEvent{ID: "1", SourceID: "feed", Urgency: .9}}, true, 100)
	}
	if len(sink.gaps) != 2 || len(sink.observationList) != 3 {
		t.Fatal("gap accounting", len(sink.gaps), len(sink.observationList))
	}
	for _, ev := range sink.gaps {
		if !ev.Gap || ev.Reason == "" || ev.Run != nil {
			t.Fatal(ev)
		}
	}
}

func TestAnonymousTradeRedeliveryAndSourceClock(t *testing.T) {
	const at = int64(1900000000)
	sink := &gapSink{}
	f := Sources{Market: make(chan marketdata.Event)}
	f.marketFeed.reset(at)
	tick := marketdata.TradeTick{Time: at*1000 + 12, Price: 40, Size: 2, Side: "buy"}
	send := func(seq uint64, delivery int64, trade marketdata.TradeTick) {
		f.OnMarket(t.Context(), sink, nil, marketdata.Event{Delivery: seq, Timestamp: delivery * 1000,
			Type: "trade", Venue: "lighter", Symbol: "BTC", Payload: trade}, true, delivery)
	}
	send(1, at, tick)
	tick.ValueUSD = 80 // Enrichment on replay is not a new observation.
	send(2, at+1, tick)
	tick.Size++
	send(3, at+1, tick)
	if len(sink.observationList) != 6 {
		t.Fatal("missing trade aliases", len(sink.observationList))
	}
	got := sink.observationList
	if got[0].Timestamp != tick.Time || got[0].Source != got[2].Source || got[1].Source != got[3].Source || got[0].Source == got[4].Source {
		t.Error("anonymous trade identity depends on delivery or conflates different sizes")
	}
	f.marketFeed.reset(at + 2)
	send(1, at+2, tick)
	tick.ID = "identified"
	send(2, at+2, tick)
	tick.Time = 0
	send(3, at+2, tick)
	tick.Time = (at + 4) * 1000
	send(4, at+2, tick)
	if len(sink.observationList) != 6 {
		t.Error("new delivery clock authorized stale, untimed or future trades", len(sink.observationList))
	}
}

func TestNewsRevisionsCannotAdmitObservations(t *testing.T) {
	var seen observationList
	for _, phase := range []string{"corrected", "retracted", "superseded"} {
		ev := worldintel.StreamEvent{Type: "event", Timestamp: 1900000000, Lane: worldintel.LaneFast,
			Story: &worldintel.CanonicalStory{StoryID: "story", Importance: 100}, Event: &worldintel.IntelEvent{ID: "event", SourceID: "source", Urgency: 1}}
		ev.Event.Phase = phase
		bridgeClock{}.intel(t.Context(), &seen, ev)
		ev.Event.Phase, ev.Story.Phase = "", phase
		bridgeClock{}.intel(t.Context(), &seen, ev)
	}
	if len(seen) != 0 {
		t.Fatal("revision admitted as a fresh story or article", len(seen))
	}
}

func TestUnavailableStoryDoesNotReachGovernor(t *testing.T) {
	for _, node := range []tasks.WorkflowNode{
		{ID: "source", Kind: tasks.NodeKindTrigger, Subtype: tasks.SubtypeNewsEvent},
		{ID: "source", Kind: tasks.NodeKindData, Subtype: tasks.SubtypeStoryCluster},
	} {
		calls := 0
		rt := Runtime{Now: time.Now, Tasks: func() (*tasks.Engine, error) { return nil, nil }, Intel: func() (*worldintel.Service, error) { return nil, errors.New("offline") }, Ask: func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error) {
			calls++
			return Answer{Text: "APPROVE: ok"}, nil
		}}
		task := tasks.Task{GoalDomain: tasks.GoalNews, ExecMode: tasks.ExecHybrid, WorkflowGraph: &tasks.WorkflowGraph{
			Nodes: []tasks.WorkflowNode{node, {ID: "gov", Kind: tasks.NodeKindAIGovernor, Subtype: "llm_eval"}},
			Edges: []tasks.WorkflowEdge{{ID: "link", Source: "source", Target: "gov", Condition: tasks.EdgeAlways}},
		}}
		out, err := rt.RunGraph(t.Context(), task, tasks.RunInput{EventPayloadJSON: `{"storyId":"missing"}`})
		if calls != 0 || out.SignalEmitted {
			t.Errorf("%s authorized missing evidence: calls=%d err=%v", node.Subtype, calls, err)
		}
	}
}

func TestMarketConflictWithContiguousDeliveryRequestsRefresh(t *testing.T) {
	const at = int64(1900000000)
	sink := &gapSink{}
	f := Sources{Market: make(chan marketdata.Event)}
	f.marketFeed.reset(at)
	conflict := marketdata.Event{Delivery: 1, Gap: true, Type: "trade", Venue: "lighter", Symbol: "BTC", Timestamp: at * 1000}
	for range 2 {
		f.OnMarket(t.Context(), sink, nil, conflict, true, at)
	}
	if len(sink.observationList) != 0 || len(sink.gaps) != 1 || !sink.gaps[0].Gap || sink.gaps[0].Event != "tasks.resync" || strings.Contains(sink.gaps[0].Reason, "0 missing") {
		t.Fatal(sink.observationList, sink.gaps)
	}
	fresh := conflict
	fresh.Gap = false
	fresh.Delivery = 2
	fresh.Payload = marketdata.TradeTick{ID: "next", Time: at * 1000}
	for range 2 {
		f.OnMarket(t.Context(), sink, nil, fresh, true, at)
	}
	if len(sink.observationList) != 2 || sink.observationList[0].Source != sink.observationList[1].Source || len(sink.gaps) != 1 {
		t.Fatal("expected one fresh trade and its alias", sink)
	}
}
