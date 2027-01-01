package workflows

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
)

// The frame exists for one evaluation. Paper obtains fresh inputs and never
// reads a historical fill or a mark supplied by the caller.
type reviewFrame struct {
	replay  bool
	bars    []marketdata.Candle
	scripts map[string]quantlab.ScriptRecord
}
type reviewFrameKey struct{}

func workspaceFrame(ctx context.Context) *reviewFrame {
	f, _ := ctx.Value(reviewFrameKey{}).(*reviewFrame)
	return f
}

func (s Runtime) ReviewHubTask(ctx context.Context, eng *tasks.Engine, t tasks.Task, replay bool, policy, id string) (any, error) {
	b := t.ExecutionBinding
	if replay && (policy == "" || policy != tasks.ComputeTaskPolicyHash(t)) {
		return nil, errors.New("draft changed, reload before replay")
	}
	plan, err := t.PaperReplayPlan()
	if err != nil {
		return nil, err
	}
	if plan.Setup != "" {
		return nil, errors.New(plan.Setup)
	}
	frame := &reviewFrame{replay: replay, scripts: map[string]quantlab.ScriptRecord{}}
	for _, scriptID := range plan.ScriptIDs {
		rec, err := s.script(ctx, scriptID)
		if err != nil {
			return nil, err
		}
		frame.scripts[scriptID] = rec
	}
	interval := plan.Interval
	window := 200
	for _, node := range t.WorkflowGraph.Nodes {
		if node.Kind == tasks.NodeKindCondition && node.Subtype == "fasedscript" {
			window = max(window, strategyWindow(node.Config))
		}
	}
	digest, err := json.Marshal(frame.scripts)
	if err != nil {
		return nil, err
	}
	sources := fmt.Sprintf("%x", sha256.Sum256(digest))
	md, err := s.Market()
	if err != nil {
		return nil, err
	}
	asOf := s.Now().Unix()
	frame.bars, err = md.ClosedWindow(ctx, b.Venue, b.Symbol, interval, asOf, window)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, reviewFrameKey{}, frame)
	if !replay {
		run, err := eng.RunReviewedPaper(ctx, t, id, sources)
		return map[string]any{"run": run}, err
	}
	out, err := s.RunGraph(ctx, t, tasks.RunInput{TriggerSource: "replay"})
	if err != nil {
		return nil, err
	}
	if out.Status != "completed" {
		return nil, errors.New("workflow could not be replayed")
	}
	raw, _ := json.Marshal(frame.bars)
	evidence, err := json.Marshal(map[string]any{"venue": b.Venue, "symbol": b.Symbol, "interval": interval, "first": frame.bars[0].Time, "last": frame.bars[len(frame.bars)-1].Time, "barsDigest": fmt.Sprintf("%x", sha256.Sum256(raw)), "evaluation": json.RawMessage(out.ResultJSON)})
	if err != nil {
		return nil, err
	}
	return eng.Store().RecordPaperReview(ctx, t, tasks.PaperReview{AsOf: asOf, Bars: len(frame.bars), Sources: sources, Summary: strings.TrimSpace(out.DecisionSummary), Evidence: evidence})
}

// Both the approval notice and execution use the same stored review window.
// Execution additionally checks the current grant, account and pending run.
func (s Runtime) currentOrder(ap Approval) (workflowOrderApprovalPayload, bool) {
	var p workflowOrderApprovalPayload
	ok := ap.ToolName == "workflow_trade_order" && tasks.OrderReviewCurrent(ap.CreatedAt, s.Now().Unix()) &&
		json.Unmarshal([]byte(ap.PayloadJSON), &p) == nil && p.AccountPolicy != "" && p.TaskPolicy != ""
	return p, ok
}
