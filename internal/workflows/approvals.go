package workflows

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/permissions"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

type workflowOrderApprovalPayload struct {
	Evidence          *orderEvidence `json:"evidence,omitempty"`
	TaskPolicy        string         `json:"taskPolicy"`
	AccountPolicy     string         `json:"accountPolicy"`
	TaskID            string         `json:"taskId"`
	TaskName          string         `json:"taskName"`
	RunID             string         `json:"runId,omitempty"`
	NodeID            string         `json:"nodeId,omitempty"`
	Venue             string         `json:"venue"`
	Symbol            string         `json:"symbol"`
	Interval          string         `json:"interval"`
	AccountID         string         `json:"accountId,omitempty"`
	WalletHandle      string         `json:"walletHandle,omitempty"`
	Strategy          string         `json:"strategy"`
	Side              string         `json:"side"`
	Quantity          float64        `json:"quantity"`
	CancelAfterMinute bool           `json:"cancelAfterMinute,omitempty"`
	EntryPrice        float64        `json:"entryPrice,omitempty"`
	NotionalUSD       float64        `json:"notionalUsd,omitempty"`
	GridLower         float64        `json:"gridLower,omitempty"`
	GridUpper         float64        `json:"gridUpper,omitempty"`
	GridLevels        int            `json:"gridLevels,omitempty"`
	Slices            int            `json:"slices,omitempty"`
	IntervalSeconds   int            `json:"intervalSeconds,omitempty"`
	ReduceOnly        bool           `json:"reduceOnly,omitempty"`
	StoryID           string         `json:"storyId,omitempty"`
	ClusterKey        string         `json:"clusterKey,omitempty"`
}

func (s Runtime) QueueOrder(ctx context.Context, task tasks.Task, runID, nodeID string, req trade.OrderRequest) (string, error) {
	if req.BotID != "" && req.BotID != task.ID || req.AgentID != "" {
		return "", errors.New("workflow actor changed")
	}
	req.BotID = task.ID
	req.ExpectedNetwork = task.ExecutionBinding.Cluster
	source, err := evidenceSource(task, nodeID, req)
	if err != nil {
		return "", err
	}
	var proof *orderEvidence
	if source != "" {
		proof, err = s.localEvidence(ctx, source, "", req)
		if err != nil {
			return "", err
		}
		req.Leverage, req.MarginMode = 1, "isolated"
	}
	policy, err := s.Review(ctx, req)
	if err != nil {
		return "", err
	}
	if policy == "" || task.ExecutionBinding.OrderAccount() != req.AccountID || req.AccountID == "" || req.AccountID == trade.ExecutionModePaper {
		return "", errors.New("workflow requires a reviewed live account")
	}
	if err := s.requireGrant(ctx, task); err != nil {
		return "", err
	}
	notional := req.Quantity * req.EntryPrice
	payload := workflowOrderApprovalPayload{
		Evidence:          proof,
		TaskPolicy:        tasks.ComputeTaskPolicyHash(task),
		AccountPolicy:     policy,
		TaskID:            task.ID,
		TaskName:          task.Name,
		RunID:             runID,
		NodeID:            nodeID,
		Venue:             req.Venue,
		Symbol:            req.Symbol,
		Interval:          req.Interval,
		AccountID:         req.AccountID,
		WalletHandle:      task.ExecutionBinding.WalletHandle,
		Strategy:          req.Strategy,
		Side:              req.Side,
		Quantity:          req.Quantity,
		EntryPrice:        req.EntryPrice,
		CancelAfterMinute: req.CancelAfterMinute,
		NotionalUSD:       notional,
		GridLower:         req.GridLower,
		GridUpper:         req.GridUpper,
		GridLevels:        req.GridLevels,
		Slices:            req.Slices,
		IntervalSeconds:   req.IntervalSeconds,
		ReduceOnly:        req.ReduceOnly,
		StoryID:           req.StoryID,
		ClusterKey:        req.ClusterKey,
	}
	return s.queuePayload(ctx, task, payload)
}
func (s Runtime) queuePayload(ctx context.Context, task tasks.Task, req workflowOrderApprovalPayload) (string, error) {
	proof, notional := req.Evidence, req.NotionalUSD
	rawArgs, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	summary := fmt.Sprintf("Workflow %s: %s %s %s (qty %.4f, ~$%.2f on %s)",
		nonEmpty(task.Name, task.ID), strings.ToUpper(req.Strategy), strings.ToUpper(req.Side),
		req.Symbol, req.Quantity, notional, nonEmpty(req.Venue, "hyperliquid"))
	if req.GridLevels > 0 {
		summary = fmt.Sprintf("Workflow %s: GRID %s [%.2f..%.2f] %d levels (~$%.2f)",
			nonEmpty(task.Name, task.ID), req.Symbol, req.GridLower, req.GridUpper, req.GridLevels, notional)
	}
	if proof != nil {
		summary = fmt.Sprintf("%s · %s %s %.8g @ $%.8g · %s", req.Venue, req.Side, req.Symbol, req.Quantity, req.EntryPrice, proof.summary())
	}
	if req.CancelAfterMinute {
		summary += " · Cancel after 1 min"
	}
	return s.Queue(ctx, task, fmt.Sprintf("Approve Workflow %s %s", strings.ToUpper(req.Strategy), req.Symbol), summary, rawArgs)
}

// Use the stored creation time and payload, never a caller-supplied timestamp.
// Legacy requests without a review digest must be reviewed again.
func (s Runtime) ReviewOrder(ctx context.Context, ap Approval, raw json.RawMessage) (workflowOrderApprovalPayload, tasks.Task, error) {
	p, ok := s.currentOrder(ap)
	if !ok || ap.PayloadJSON != string(raw) {
		return p, tasks.Task{}, errors.New("workflow order review expired or changed; request fresh approval")
	}
	eng, err := s.Tasks()
	if err != nil {
		return p, tasks.Task{}, err
	}
	t, err := eng.ActiveGrant(ctx, p.TaskID, p.TaskPolicy)
	if err != nil || t.ExecutionBinding.OrderAccount() != p.AccountID || ap.ID == "" {
		return p, t, errors.New("workflow task or account binding changed; request fresh approval")
	}
	policy, err := s.Review(ctx, trade.OrderRequest{Mode: trade.ModeBot, BotID: p.TaskID,
		ExpectedNetwork: t.ExecutionBinding.Cluster, AccountID: p.AccountID, ExecutionMode: trade.ExecutionModeLive, Venue: p.Venue, Symbol: p.Symbol, Quantity: p.Quantity, EntryPrice: p.EntryPrice, ReduceOnly: p.ReduceOnly})
	if permissions.Evaluate(permissions.WorkflowOrder, permissions.Evidence{
		permissions.Grant:    permissions.Check(p.TaskPolicy != "" && p.TaskID == t.ID),
		permissions.Account:  permissions.Check(p.AccountID != "" && t.ExecutionBinding.OrderAccount() == p.AccountID),
		permissions.Policy:   permissions.Check(err == nil && policy != "" && policy == p.AccountPolicy),
		permissions.Activity: permissions.Check(ctx.Err() == nil && t.Status == tasks.StatusActive),
	}).Effect != permissions.Allow {
		return p, t, errors.New("workflow account unavailable or policy changed; request fresh approval")
	}
	if err = eng.CheckPendingOrder(ctx, t, p.RunID, ap.ID, ap.CreatedAt); err != nil {
		return p, t, errors.New("workflow review expired or deployment changed; request fresh approval")
	}
	return p, t, s.checkOrderEvidence(ctx, t, p)
}

func (s Runtime) ExecuteApproval(ctx context.Context, approvalID string, rawArgs json.RawMessage) (any, error) {
	ap, err := s.Lookup(ctx, approvalID)
	if err != nil || ap.ID != approvalID || ap.Status != "approved" {
		return nil, errors.New("workflow order requires a reviewed approval")
	}
	p, t, err := s.ReviewOrder(ctx, ap, rawArgs)
	if err != nil {
		return nil, err
	}
	if s.Killed(ctx) {
		return nil, errors.New("kill switch active; cannot execute workflow order")
	}
	ts, err := s.Trade()
	if err != nil {
		return nil, err
	}
	eng, err := s.Tasks()
	if err != nil {
		return nil, err
	}

	if !p.ReduceOnly {
		mg := t.Constraints.EffectiveMacroGuard()
		if mg.Enabled {
			if blocked, detail := s.MacroWindow(ctx, mg.PreEventMin, mg.PostEventMin, mg.Impacts); blocked {
				switch mg.Action {
				case "reduce_size":
					if mg.SizeMultiplier > 0 && mg.SizeMultiplier < 1 {
						return nil, errors.New("macro guard changed order size, request fresh approval")
					}
				case "switch_regime":
				default:
					return nil, fmt.Errorf("macro auto-guard blackout active (%s); cannot execute order", detail)
				}
			}
		}
	}
	req := trade.OrderRequest{
		Venue:             p.Venue,
		Symbol:            p.Symbol,
		Interval:          nonEmpty(p.Interval, "15m"),
		ExecutionMode:     trade.ExecutionModeLive,
		ExpectedPolicy:    p.AccountPolicy,
		ExpectedNetwork:   t.ExecutionBinding.Cluster,
		TaskMaxUSD:        t.Constraints.MaxSpendUSD,
		TaskLossUSD:       t.Constraints.DailyLossCapUSD,
		AccountID:         p.AccountID,
		Strategy:          p.Strategy,
		Side:              p.Side,
		Quantity:          p.Quantity,
		EntryPrice:        p.EntryPrice,
		CancelAfterMinute: p.CancelAfterMinute,
		GridLower:         p.GridLower,
		GridUpper:         p.GridUpper,
		GridLevels:        p.GridLevels,
		Slices:            p.Slices,
		IntervalSeconds:   p.IntervalSeconds,
		ReduceOnly:        p.ReduceOnly,
		StoryID:           p.StoryID,
		ClusterKey:        p.ClusterKey,
		Mode:              trade.ModeBot,
		Source:            trade.SourceBot,
		BotID:             p.TaskID,
		AgentNote:         "Approved workflow " + nonEmpty(p.TaskName, p.TaskID),
	}
	if p.Evidence != nil {
		req.AgentNote = "Reviewed Testnet evidence " + p.Evidence.Run
	}
	if p.Evidence != nil || p.CancelAfterMinute {
		req.Leverage, req.MarginMode = 1, "isolated"
		if s.CheckTestnetEntry == nil {
			return nil, errEvidence
		}
		if err = s.CheckTestnetEntry(ctx, req); err != nil {
			return nil, err
		}
		if err = s.checkOrderEvidence(ctx, t, p); err != nil {
			return nil, err
		}
	}
	if err = eng.ClaimOrder(ctx, p.TaskID, p.RunID, approvalID, p.TaskPolicy, ap.CreatedAt); err != nil {
		return nil, err
	}
	plan, subErr := ts.SubmitOrder(ctx, req)
	finish := context.WithoutCancel(ctx)
	if errors.Is(subErr, trade.ErrExecutionUncertain) {
		// The dispatch claim is already durable. Only reconciliation may finish it.
		return nil, subErr
	}
	if subErr != nil {
		return nil, errors.Join(subErr, eng.ResolveOrder(finish, p.TaskID, p.RunID, approvalID, "failed", "Approved order execution failed: "+subErr.Error()))
	}
	summary := approvedOrderSummary(&plan)
	if err = eng.ResolveOrder(finish, p.TaskID, p.RunID, approvalID, "completed", summary); err != nil {
		return nil, fmt.Errorf("plan %s needs reconciliation: %w", plan.ID, err)
	}
	return map[string]any{
		"status":     "executed",
		"approvalId": approvalID,
		"planId":     plan.ID,
		"summary":    summary,
	}, nil
}

func (s Runtime) RejectApproval(ctx context.Context, approvalID string, rawArgs json.RawMessage, note string) {
	var p workflowOrderApprovalPayload
	if json.Unmarshal(rawArgs, &p) != nil {
		return
	}
	eng, _ := s.Tasks()
	if eng != nil {
		reason := nonEmpty(strings.TrimSpace(note), "Rejected by owner")
		_ = eng.ResolveOrder(ctx, p.TaskID, p.RunID, approvalID, "rejected", "Order approval rejected: "+reason)
	}
}

func (s Runtime) RouteOrder(ctx context.Context, task tasks.Task, runID, nodeID string, req trade.OrderRequest) (*trade.OrderPlan, string, bool, error) {
	ts, err := s.Trade()
	if err != nil {
		return nil, "", false, err
	}
	if scale := macroSizeScaleFromCtx(ctx); scale > 0 && scale < 1 && !req.ReduceOnly && req.Quantity > 0 {
		if task.ExecutionBinding.OrderAccount() != trade.ExecutionModePaper {
			return nil, "", false, errors.New("live sizing changed, review the order again")
		}
		req.Quantity = math.Round(req.Quantity*scale*1e8) / 1e8
	}
	if task.Constraints.ExpiresAt > 0 && s.Now().Unix() >= task.Constraints.ExpiresAt {
		return nil, "", false, errors.New("workflow task expired; order held")
	}
	binding := task.ExecutionBinding
	id := binding.OrderAccount()
	mode := trade.ExecutionModeLive
	if id == trade.ExecutionModePaper {
		mode = trade.ExecutionModePaper
	}
	if (binding.AccountID != "" && binding.WalletHandle != "") || (req.AccountID != "" && req.AccountID != id) || (req.ExecutionMode != "" && req.ExecutionMode != mode) || (mode == trade.ExecutionModeLive && binding.Venue != "" && !strings.EqualFold(binding.Venue, req.Venue)) {
		return nil, "", false, errors.New("workflow execution account changed; select and review again")
	}
	if mode == trade.ExecutionModeLive {
		if task.ID == "" || req.AgentID != "" || req.BotID != "" && req.BotID != task.ID || binding.Symbol != "" && !strings.EqualFold(binding.Symbol, req.Symbol) || req.ExpectedNetwork != "" && req.ExpectedNetwork != binding.Cluster {
			return nil, "", false, errors.New("workflow wallet scope changed")
		}
		req.ExpectedNetwork = binding.Cluster
		req.TaskMaxUSD, req.TaskLossUSD = task.Constraints.MaxSpendUSD, task.Constraints.DailyLossCapUSD
		if !req.ReduceOnly && req.TaskMaxUSD != 0 && (!(req.TaskMaxUSD > 0) || math.IsInf(req.TaskMaxUSD, 0) || !(req.Quantity*req.EntryPrice > 0 && req.Quantity*req.EntryPrice <= req.TaskMaxUSD)) {
			return nil, "", false, errors.New("order outside task spend limit")
		}
	}
	// A payload or AI result cannot arm or disable the saved timer.
	if task.WorkflowGraph != nil {
		for _, n := range task.WorkflowGraph.Nodes {
			if n.ID == nodeID && n.Config["cancelAfterMinute"] == true {
				if mode != trade.ExecutionModeLive || req.ExpectedNetwork != "testnet" || (req.Venue != "lighter" && req.Venue != "hyperliquid") || req.Strategy != trade.StrategyLimit || n.Subtype != "trade_order" {
					return nil, "", false, errors.New("timed cancellation requires a Testnet limit order")
				}
				req.CancelAfterMinute = true
				req.Leverage, req.MarginMode = 1, "isolated"
			}
		}
	}
	req.Mode = trade.ModeBot
	req.Source = trade.SourceBot
	req.BotID = task.ID
	req.ExecutionMode = mode
	req.AccountID = id
	if task.Imported() && mode != trade.ExecutionModePaper {
		return nil, "", false, errors.New("imported workflows require Paper")
	}
	if _, err := evidenceSource(task, nodeID, req); err != nil {
		return nil, "", false, err
	}
	if mode == trade.ExecutionModeLive && (task.Tainted || task.ApprovalPolicy != tasks.ApprovalAuto) {
		ap, apErr := s.QueueOrder(ctx, task, runID, nodeID, req)
		if apErr != nil {
			return nil, "", false, apErr
		}
		return nil, ap, false, nil
	}
	policy, err := s.Review(ctx, req)
	if err != nil {
		return nil, "", false, err
	}
	if mode == trade.ExecutionModeLive {
		if policy == "" {
			return nil, "", false, errors.New("missing wallet policy")
		}
		req.ExpectedPolicy = policy
		if err := s.requireGrant(ctx, task); err != nil {
			return nil, "", false, err
		}
	}
	if req.CancelAfterMinute {
		if s.CheckTestnetEntry == nil {
			return nil, "", false, errEvidence
		}
		if err := s.CheckTestnetEntry(ctx, req); err != nil {
			return nil, "", false, err
		}
		if err := s.requireGrant(ctx, task); err != nil {
			return nil, "", false, err
		}
	}
	if req.AgentNote == "" {
		req.AgentNote = "Workflow task " + task.Name
	}

	if req.Strategy == trade.StrategyGrid || req.Strategy == trade.StrategyDCA || req.Strategy == trade.StrategyTWAP {
		if snap, sErr := ts.GetSnapshot(ctx); sErr == nil {
			for i := range snap.Plans {
				p := snap.Plans[i]
				if p.BotID == task.ID && p.Strategy == req.Strategy && p.Status == trade.StatusActive && strings.EqualFold(p.Symbol, req.Symbol) {
					if p.AccountID != req.AccountID || p.ExecutionMode != req.ExecutionMode || !strings.EqualFold(p.Venue, req.Venue) {
						return nil, "", false, errors.New("active plan has a different account or venue; reconcile before continuing")
					}
					_, _ = ts.EvaluateActive(ctx)
					if fresh, fErr := ts.GetSnapshot(ctx); fErr == nil {
						for j := range fresh.Plans {
							if fresh.Plans[j].ID == p.ID {
								copyPlan := fresh.Plans[j]
								return &copyPlan, "", true, nil
							}
						}
					}
					return &p, "", true, nil
				}
			}
		}
	}

	if task.Imported() {
		eng, err := s.Tasks()
		if err != nil {
			return nil, "", false, err
		}
		if err = eng.ClaimPaperOrder(ctx, task, runID); err != nil {
			return nil, "", false, err
		}
	}
	if mode == trade.ExecutionModePaper && strategyTaskIdentity(task) {
		if err := s.requireGrant(ctx, task); err != nil {
			return nil, "", false, err
		}
	}
	plan, err := ts.SubmitOrder(ctx, req)
	if err != nil {
		return nil, "", false, err
	}
	return &plan, "", false, nil
}

func (s Runtime) requireGrant(ctx context.Context, task tasks.Task) error {
	eng, err := s.Tasks()
	if err != nil {
		return err
	}
	_, err = eng.ActiveGrant(ctx, task.ID, tasks.ComputeTaskPolicyHash(task))
	return err
}

func (s Runtime) MacroWindow(bCtx context.Context, preMin, postMin int, impacts []string) (bool, string) {
	md, err := s.Market()
	if err != nil || md == nil {
		return false, ""
	}
	blocked, ev, minTo := md.ActiveMacroWindow(bCtx, preMin, postMin, impacts)
	if !blocked {
		return false, ""
	}
	timing := fmt.Sprintf("T-%dm", minTo)
	if minTo < 0 {
		timing = fmt.Sprintf("T+%dm", -minTo)
	} else if minTo == 0 {
		timing = "LIVE"
	}
	return true, fmt.Sprintf("%s (%s, %s) at %s", ev.Title, ev.ShortLabel, timing, time.Unix(ev.Time, 0).UTC().Format("15:04 UTC"))
}

func approvedOrderSummary(plan *trade.OrderPlan) string {
	return fmt.Sprintf("Approved & routed %s %s %s (%s: %s)", strings.ToUpper(plan.Strategy), strings.ToUpper(plan.Side), plan.Symbol, orderDestination(plan), plan.ID)
}
