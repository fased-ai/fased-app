package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

type orderEvidence struct {
	Task   string            `json:"taskId"`
	Run    string            `json:"runId"`
	Signal trade.PaperSignal `json:"signal"`
}

var errEvidence = errors.New("review a fresh matching local classification for a one-run Testnet limit order")

// Read the persisted graph, never the model output or an edge's payload,
// to select the source and the independently authored limit order.
func evidenceSource(t tasks.Task, node string, q trade.OrderRequest) (string, error) {
	if t.WorkflowGraph == nil {
		return "", nil
	}
	for _, n := range t.WorkflowGraph.Nodes {
		raw, linked := n.Config["evidenceTask"]
		if !linked {
			continue
		}
		id, ok := raw.(string)
		b, c := t.ExecutionBinding, t.Constraints
		if !ok || id == "" || id == t.ID || n.ID != node || n.Kind != tasks.NodeKindAction || n.Subtype != "trade_order" ||
			!t.ReviewedTestnetOrder() || b.Venue != q.Venue || q.Symbol != b.Symbol || b.OrderAccount() != q.AccountID || q.ExecutionMode != trade.ExecutionModeLive ||
			q.ReduceOnly || q.Strategy != trade.StrategyLimit || n.Config["orderType"] != "limit" || n.Config["side"] != q.Side || (q.Side != trade.SideBuy && q.Side != trade.SideSell) {
			return "", errEvidence
		}
		amount := configFloat(n.Config, "notionalUsd", 0)
		if !(amount > 0 && amount <= c.MaxSpendUSD && q.EntryPrice > 0 && q.EntryPrice == configFloat(n.Config, "entryPrice", 0) && q.Quantity == boundedQuantity(amount, q.EntryPrice)) {
			return "", errEvidence
		}
		for _, other := range t.WorkflowGraph.Nodes {
			if other.ID != node && other.Kind != tasks.NodeKindTrigger {
				return "", errEvidence
			}
		}
		for _, edge := range t.WorkflowGraph.Edges {
			if len(edge.PayloadMap) > 0 {
				return "", errEvidence
			}
		}
		return id, nil
	}
	return "", nil
}

func (s Runtime) localEvidence(ctx context.Context, id, run string, q trade.OrderRequest) (*orderEvidence, error) {
	eng, err := s.Tasks()
	if err != nil {
		return nil, err
	}
	if run == "" {
		rows, e := eng.ListRuns(ctx, id, 1)
		if e != nil || len(rows) != 1 {
			return nil, errEvidence
		}
		run = rows[0].ID
	}
	var out *orderEvidence
	err = eng.WithLocalReceipt(ctx, id, run, func(_ context.Context, t tasks.Task, r tasks.TaskRun) error {
		sig, e := paperSignal(t, r, s.Now().Unix())
		if e != nil {
			return e
		}
		if err := matchEvidence(sig, q); err != nil {
			return err
		}
		out = &orderEvidence{Task: id, Run: r.ID, Signal: sig}
		return nil
	})
	return out, err
}

func matchEvidence(sig trade.PaperSignal, q trade.OrderRequest) error {
	if sig.Venue != q.Venue+"_testnet" || sig.Symbol != q.Symbol || len(sig.Citations) == 0 || sig.Confidence < 0.6 ||
		!(sig.Direction == "positive" && q.Side == trade.SideBuy || sig.Direction == "negative" && q.Side == trade.SideSell) {
		return errEvidence
	}
	for _, c := range sig.Citations {
		if c.Source != "FasedScript" {
			return errEvidence
		}
	}
	return nil
}

func (s Runtime) checkOrderEvidence(ctx context.Context, t tasks.Task, p workflowOrderApprovalPayload) error {
	q := trade.OrderRequest{Venue: p.Venue, Symbol: p.Symbol, AccountID: p.AccountID, ExecutionMode: trade.ExecutionModeLive, Side: p.Side, Quantity: p.Quantity, EntryPrice: p.EntryPrice, Strategy: p.Strategy, ReduceOnly: p.ReduceOnly}
	id, err := evidenceSource(t, p.NodeID, q)
	if err != nil {
		return err
	}
	if id == "" && p.Evidence == nil {
		return nil
	}
	if p.Evidence == nil || id == "" || id != p.Evidence.Task || p.Evidence.Run == "" {
		return errEvidence
	}
	latest, err := s.localEvidence(ctx, id, p.Evidence.Run, q)
	if err != nil || !reflect.DeepEqual(latest, p.Evidence) {
		return errEvidence
	}
	return nil
}

func (e orderEvidence) summary() string {
	f := e.Signal
	return fmt.Sprintf("Testnet · 1× isolated · %s · %s %.0f%% · %s · expires %s", f.Model, f.Direction, f.Confidence*100, f.Citations[0].ID, time.Unix(f.Expires, 0).UTC().Format("15:04:05 UTC"))
}

// RefreshOrder never dispatches. Keep the immutable order and replace only
// expired evidence, requiring a separate decision on a new approval ID.
func (s Runtime) RefreshOrder(ctx context.Context, taskID, id string) error {
	ap, err := s.Lookup(ctx, id)
	var p workflowOrderApprovalPayload
	now := s.Now().Unix()
	if err != nil || id == "" || ap.ID != id || ap.Tainted || ap.Status != "pending" || ap.ToolName != "workflow_trade_order" || json.Unmarshal([]byte(ap.PayloadJSON), &p) != nil || p.TaskID != taskID || p.Evidence == nil || p.Evidence.Signal.Expires > now || p.Evidence.Signal.Expires <= 0 {
		return errEvidence
	}
	eng, err := s.Tasks()
	if err != nil {
		return err
	}
	t, err := eng.ActiveGrant(ctx, taskID, p.TaskPolicy)
	if err != nil {
		return err
	}
	q := trade.OrderRequest{Mode: trade.ModeBot, BotID: t.ID, Venue: p.Venue, Symbol: p.Symbol, AccountID: p.AccountID, ExecutionMode: trade.ExecutionModeLive, ExpectedNetwork: t.ExecutionBinding.Cluster, Side: p.Side, Quantity: p.Quantity, EntryPrice: p.EntryPrice, Strategy: p.Strategy, ReduceOnly: p.ReduceOnly, Leverage: 1, MarginMode: "isolated"}
	source, err := evidenceSource(t, p.NodeID, q)
	if err != nil || source == "" || source != p.Evidence.Task {
		return errEvidence
	}
	proof, err := s.localEvidence(ctx, source, "", q)
	if err != nil || proof.Run == p.Evidence.Run || proof.Signal.Model != p.Evidence.Signal.Model || proof.Signal.Account != p.Evidence.Signal.Account {
		return errEvidence
	}
	policy, err := s.Review(ctx, q)
	if err != nil || policy == "" || policy != p.AccountPolicy {
		return errEvidence
	}
	if err = eng.CheckReviewBinding(ctx, t, p.RunID, id); err != nil {
		return err
	}
	p.Evidence = proof
	next, err := s.queuePayload(ctx, t, p)
	if err != nil {
		return err
	}
	finish := context.WithoutCancel(ctx)
	if err = eng.ReplacePendingReview(finish, t, p.RunID, id, next); err != nil {
		return errors.Join(err, s.RetireReview(finish, next))
	}
	return s.RetireReview(finish, id)
}
