package tasks

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

// Standard changes the owner interaction, never the scheduler's execution grant.
var ErrReviewRequired = errors.New("review this Task before activation")

// CheckActivationReview binds the requested start mode to the reviewed draft.
// The transport verifies the supplied version, Tasks decides when it is required.
func (t Task) CheckActivationReview(review Control, pinned, quick, preapprove bool) error {
	if (t.ResearchGraph() || t.FinancialDeployment() || quick || preapprove) && !pinned {
		return errors.New("Review the current Task permissions before activation")
	}
	if t.ResearchGraph() && review.Policy != t.PolicyHash {
		return errors.New("Script changed. Save the draft and review it again.")
	}
	if (quick || preapprove) && (quick && preapprove || review.Policy != t.PolicyHash) {
		return errors.New("Review current Task permissions")
	}
	return t.CheckResearchGraph()
}

type startPermit struct {
	session, policy string
	until           int64
}

func (s *Store) strictLocked(ctx context.Context) (bool, error) {
	var mode string
	err := s.db.QueryRowContext(ctx, "SELECT mode FROM task_confirmation WHERE id=1").Scan(&mode)
	return mode != "standard", err
}
func (e *Engine) StrictConfirmation(ctx context.Context) (bool, error) {
	return taskWork(e, ctx, func(ctx context.Context) (bool, error) {
		s := e.store
		s.mu.RLock()
		defer s.mu.RUnlock()
		return s.strictLocked(ctx)
	})
}
func (e *Engine) SetConfirmation(ctx context.Context, mode string) error {
	if mode != "standard" && mode != "strict" {
		return errors.New("unknown confirmation mode")
	}
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	s := e.store
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.ExecContext(ctx, "UPDATE task_confirmation SET mode=? WHERE id=1", mode)
	if err == nil {
		clear(s.permits)
	}
	return err
}

// A preapproval is single-use, local to the current owner session and Core
// lifetime. It authorizes exactly one draft, never another bot on the wallet.
func (e *Engine) PreapproveBot(ctx context.Context, review Control, session string) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	if e.killBlocked(ctx) {
		return ErrReviewRequired
	}
	s := e.store
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.getTaskLocked(ctx, review.TaskID)
	if err != nil {
		return err
	}
	strict, err := s.strictLocked(ctx)
	if err != nil {
		return err
	}
	if e.killed.Load() || strict || session == "" || review.Action != "activate" || review.Status != StatusDraft || t.Status != StatusDraft || t.GoalDomain != GoalTrading || !t.FinancialDeployment() || t.Imported() || t.Tainted || t.ParentTaskID != "" || t.ExecutionBinding.OrderAccount() == "paper" || t.Constraints.ExpiresAt <= s.now().Unix() || t.Constraints.MaxRuns <= 0 || t.runLimitReached() {
		return ErrReviewRequired
	}
	if err = s.pinScripts(ctx, &t); err != nil {
		return err
	}
	if review.Policy == "" || ComputeTaskPolicyHash(t) != review.Policy {
		return ErrReviewRequired
	}
	if err = s.checkAuthority(ctx, t); err != nil {
		return err
	}
	if s.permits == nil {
		s.permits = make(map[string]startPermit)
	}
	s.permits[t.ID] = startPermit{session, review.Policy, min(t.Constraints.ExpiresAt, s.now().Add(time.Hour).Unix())}
	return nil
}

// StartPaperStrategy uses the same policy comparison as owner activation.
// Trade may request only the linked, rules-only Paper path under Standard.
func (e *Engine) StartPaperStrategy(ctx context.Context, review Control) (Task, error) {
	if review.Action != "activate" || review.Policy == "" {
		return Task{}, ErrReviewRequired
	}
	return e.transition(ctx, review.TaskID, StatusActive, "", &Control{TaskID: review.TaskID, Action: "activate", Status: review.Status, Policy: review.Policy, paperStrategy: true})
}

func (e *Engine) QuickStart(ctx context.Context, review Control, session string) (Task, error) {
	if session == "" || review.Action != "activate" || review.Policy == "" {
		return Task{}, ErrReviewRequired
	}
	review.quickSession = session
	return e.ActivateReviewed(ctx, review)
}

// ReviewedTestnetOrder describes a proposal only. Workflows must still
// match fresh evidence and obtain an explicit decision before submission.
func (t Task) ReviewedTestnetOrder() bool {
	b, c := t.ExecutionBinding, t.Constraints
	return t.GoalDomain == GoalTrading && t.ExecMode == ExecStandalone && t.ApprovalPolicy == ApprovalSemiAuto && !t.Imported() && !t.Tainted &&
		t.ScheduleKind == ScheduleOnce && c.MaxRuns == 1 && c.MaxSpendUSD > 0 && c.MaxSpendUSD <= 25 && c.DailyLossCapUSD > 0 && c.DailyLossCapUSD <= 25 &&
		b.Cluster == "testnet" && (b.Venue == "hyperliquid" || b.Venue == "lighter") && b.Symbol == "BTC"
}

func (t Task) quickTestnetReview(now int64) bool {
	b, a, g := t.ExecutionBinding, t.Attachments, t.WorkflowGraph
	if !t.ReviewedTestnetOrder() || t.Status != StatusDraft || t.RunCount != 0 || t.Constraints.ExpiresAt <= now || g == nil ||
		!strings.HasPrefix(b.AccountID, "venue:") || len(b.AccountID) <= len("venue:") || b.WalletHandle != "" || b.Broker != "" || len(b.NotificationChannels) > 0 ||
		len(a.SkillIDs) > 0 || a.ScriptID != "" || (a.StrategyID != "" && a.StrategyID != "trend") || a.AIProvider != "" || a.AIModel != "" || a.PersonaID != "" {
		return false
	}
	var action, trigger string
	for _, n := range g.Nodes {
		if n.ID == "" {
			return false
		}
		if n.Kind == NodeKindTrigger && n.Subtype == "once" && trigger == "" && len(n.Config) == 0 {
			trigger = n.ID
			continue
		}
		if n.Kind != NodeKindAction || n.Subtype != "trade_order" || action != "" {
			return false
		}
		action = n.ID
		source, _ := n.Config["evidenceTask"].(string)
		amount, _ := n.Config["notionalUsd"].(float64)
		price, _ := n.Config["entryPrice"].(float64)
		if n.Config["cancelAfterMinute"] != true || strings.TrimSpace(source) == "" || source == t.ID || n.Config["orderType"] != "limit" || (n.Config["side"] != "buy" && n.Config["side"] != "sell") ||
			!(amount > 0 && amount <= t.Constraints.MaxSpendUSD && price > 0) {
			return false
		}
		for k := range n.Config {
			switch k {
			case "evidenceTask", "notionalUsd", "entryPrice", "orderType", "side", "cancelAfterMinute":
			default:
				return false
			}
		}
	}
	if action == "" {
		return false
	}
	if trigger == "" {
		return len(g.Edges) == 0
	}
	return len(g.Edges) == 1 && g.Edges[0].Source == trigger && g.Edges[0].Target == action && g.Edges[0].Condition == EdgeOnSuccess && len(g.Edges[0].PayloadMap) == 0
}

func (s *Store) quickAllowed(t Task, a Control) bool {
	if t.Tainted || t.Imported() || t.ParentTaskID != "" || t.GoalDomain == GoalMining || t.Status == StatusActive {
		return false
	}
	if t.FinancialDeployment() {
		if t.quickTestnetReview(s.now().Unix()) {
			return true
		}
		p := s.permits[t.ID]
		return t.Status == StatusDraft && p.session == a.quickSession && p.policy == a.Policy && p.until > s.now().Unix()
	}
	b := t.ExecutionBinding
	if len(b.NotificationChannels) > 0 || len(t.Attachments.SkillIDs) > 0 || b.WalletHandle != "" || b.OrderAccount() != "paper" {
		return false
	}
	if t.ResearchGraph() {
		return !t.intelRead() && s.researchTarget != nil
	}
	if t.GoalDomain != GoalTrading || t.ExecMode != ExecStandalone {
		return false
	}
	for _, n := range t.GraphOrDefault().Nodes {
		if n.Kind == NodeKindAIGovernor {
			return false
		}
		if n.Kind == NodeKindAction {
			switch n.Subtype {
			case "trade_order", "twap_order", "grid_ladder", "dca_buy":
			default:
				return false
			}
		}
	}
	return true
}

// Validate each destination on the same lookup that issues the grant.
func (s *Store) localResearchTarget(ref, model string) (string, error) {
	destination, err := s.researchTarget(ref, model)
	host, endpoint, ok := strings.Cut(destination, "\x00")
	u, parseErr := url.Parse(endpoint)
	if err != nil || !ok || host == "" || parseErr != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || !netguard.IsLoopbackHostname(u.Hostname()) {
		return "", ErrReviewRequired
	}
	return destination, nil
}

func (e *Engine) RevokeStart(ctx context.Context, id string) error {
	_, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	s := e.store
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.permits, id)
	return nil
}
