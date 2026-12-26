package tasks

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/permissions"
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
	for _, n := range t.WorkflowGraph.Nodes {
		if n.Subtype == "sample" {
			return errors.New("examples run manually only")
		}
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
	return s.researchRoutes(t, nil)
}

// Resolve all nodes before the first call, including manual drafts.
func (s *Store) researchRoutes(t Task, target ResearchTarget) (string, error) {
	if target == nil {
		target = s.researchTarget
	}
	if target == nil {
		return "", errors.New("research routing unavailable")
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
		destination, err := target(ref, model)
		if errors.Is(err, ErrReviewRequired) {
			return "", err
		}
		if err != nil || destination == "" {
			return "", errors.New("research route unavailable, check model access and included usage")
		}
		scope += ":" + digest([]byte(destination))
	}
	return digest([]byte(scope)), nil
}

func (s *Store) checkResearchGrant(t Task) error {
	scope, err := s.researchScope(t)
	if err != nil {
		return err
	}
	id, bound, ok := strings.Cut(t.Attachments.GrantID, ".")
	nonce, prefixed := strings.CutPrefix(id, "grant_")
	d := permissions.Evaluate(permissions.TaskRun, permissions.Evidence{
		permissions.Activity: permissions.Check(t.Status == StatusActive),
		permissions.Grant:    permissions.Check(ok && prefixed && len(nonce) == 24 && strings.Trim(nonce, "0123456789abcdef") == "" && bound == scope),
		permissions.Policy:   permissions.Check(t.PolicyHash == ComputeTaskPolicyHash(t)),
	})
	if d.Effect != permissions.Allow {
		return errors.New("research grant changed, review and activate again")
	}
	return nil
}

// The engine pins manual drafts for one run. Only a durable scheduler claim
// establishes a scheduled lease. Neither closure is serialized.
func (in RunInput) CheckResearchLease(ctx context.Context) error {
	if in.TriggerSource == "manual" {
		if in.researchLease != nil {
			return in.researchLease(ctx)
		}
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

func (e *Engine) pauseDeployment(t Task, err error) {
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

// Only a reviewed manual draft can carry a request-scoped example permission.
func (in RunInput) matchesExample(t Task) bool {
	if in.TriggerSource != "manual" || t.Status != StatusDraft || t.GoalDomain != GoalResearch || t.Tainted || t.Imported() || !t.ResearchGraph() || t.CheckResearchGraph() != nil || in.ExamplePolicy != ComputeTaskPolicyHash(t) {
		return false
	}
	for _, n := range t.WorkflowGraph.Nodes {
		if n.Kind == NodeKindData && n.Subtype == "sample" {
			return true
		}
	}
	return false
}
