package tasks

import (
	"context"
	"errors"
	"strings"
	"time"
)

var errResearchQuota = errors.New("daily local research quota exhausted, review after UTC reset")

// ResearchTarget returns the local instance and provider destination identity.
// Only its digest is persisted. The policy hash covers the graph (including
// prompts and node pins), scripts, objective, schedule, revision and limits.
type ResearchTarget func(ref, model string) (string, error)

func (s *Store) checkResearchConstraints(t Task) error {
	if err := t.CheckResearchGraph(); err != nil {
		return err
	}
	c := t.Constraints
	now := s.now()
	if s.researchTarget == nil || t.GoalDomain != GoalResearch || strings.TrimSpace(t.GoalObjective) == "" || t.ParentTaskID != "" ||
		t.ScheduleKind != ScheduleInterval || t.ScheduleSpec.IntervalSec < 60 || t.ScheduleSpec.IntervalSec > 86400 ||
		c.ExpiresAt <= now.Unix() || c.ExpiresAt > now.Add(24*time.Hour).Unix() ||
		c.MaxRuns <= 0 || c.MaxRuns > 24 || c.MaxSpendUSD != 0 || t.runLimitReached() {
		return errors.New("review a research objective, eligible model, interval of at least 60 seconds, 1–24 total runs, zero spend and expiry within 24 hours")
	}
	return nil
}

func (s *Store) researchScope(t Task) (string, error) {
	if err := s.checkResearchConstraints(t); err != nil {
		return "", err
	}
	scope := "local-research-v1:news,closed-bars,prior:no-tools:45s:16384:zero-spend"
	if t.intelRead() {
		scope = "local-research-v2:news,closed-bars,prior:get_world_intel:1x5:1h:0.6:45s:16384:zero-spend"
	}
	for _, n := range t.WorkflowGraph.Nodes {
		if !n.ResearchNode() {
			continue
		}
		ref, model, err := t.AISelection(n)
		if err != nil || ref == "" || model == "" {
			return "", errors.New("pin each research account and model")
		}
		target, err := s.researchTarget(ref, model)
		if err != nil || target == "" {
			return "", errors.New("local research model unavailable, check access or quota")
		}
		scope += ":" + digest([]byte(target))
	}
	return digest([]byte(scope)), nil
}

func (s *Store) checkResearchGrant(t Task) error {
	scope, err := s.researchScope(t)
	if err != nil {
		return err
	}
	if t.Status != StatusActive || !strings.HasSuffix(t.Attachments.GrantID, "."+scope) || t.PolicyHash != ComputeTaskPolicyHash(t) {
		return errors.New("research grant changed, review and activate again")
	}
	return nil
}

// A lease is installed only after the durable scheduler claim. It cannot be
// constructed from a webhook, serialized RunInput or graph payload.
func (in RunInput) CheckResearchLease(ctx context.Context) error {
	if in.TriggerSource == "manual" {
		return ctx.Err()
	}
	if in.TriggerSource != "scheduler" || in.researchLease == nil || in.RunID == "" {
		return errors.New("missing research lease")
	}
	return in.researchLease(ctx)
}

func (e *Engine) reserveResearch(t Task) (func(), error) {
	refs := map[string]bool{}
	for _, n := range t.WorkflowGraph.Nodes {
		if n.ResearchNode() {
			ref, _, err := t.AISelection(n)
			if err != nil || ref == "" {
				return nil, errors.New("choose a research model")
			}
			refs[ref] = true
		}
	}
	e.runMu.Lock()
	defer e.runMu.Unlock()
	for ref := range refs {
		if e.researchBusy[ref] {
			return nil, errors.New("research account busy")
		}
	}
	for ref := range refs {
		e.researchBusy[ref] = true
	}
	return func() {
		e.runMu.Lock()
		defer e.runMu.Unlock()
		for ref := range refs {
			delete(e.researchBusy, ref)
		}
	}, nil
}

func (e *Engine) pauseResearch(t Task, err error) {
	_, _ = e.transition(context.Background(), t.ID, StatusPaused, err.Error(), &Control{Status: StatusActive, Policy: ComputeTaskPolicyHash(t)})
}

func (t Task) intelRead() bool {
	for _, n := range t.WorkflowGraph.Nodes {
		if n.Kind == NodeKindData && n.Subtype == "world_intel" && n.Config["mcpRead"] == "get_world_intel" {
			return true
		}
	}
	return false
}

// ClaimIntelRead consumes the run's single optional read. Copies of RunInput
// share the same claim. A manual draft cannot borrow a scheduled grant.
func (in RunInput) ClaimIntelRead(ctx context.Context) error {
	if in.TriggerSource != "scheduler" || in.CheckResearchLease(ctx) != nil || in.intelClaim == nil || !in.intelClaim(in.RunID) {
		return errors.New("scheduled World Intel read not granted")
	}
	return nil
}
