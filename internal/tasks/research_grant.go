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

// Chat and Tasks present the saved draft policy for approval. Pin the actual
// source at save time too, without issuing a grant. Activation pins it again.
func (s *Store) pinResearchDraft(ctx context.Context, t *Task) error {
	renewed := t.Status == StatusCompleted && t.Constraints.MaxRuns > t.RunCount
	if (!renewed && t.Status != StatusDraft && t.Status != StatusPaused) || t.Attachments.GrantID != "" || !t.ResearchGraph() || t.Imported() || t.Tainted || len(t.scripts()) == 0 {
		return nil
	}
	if err := s.pinScripts(ctx, t); err != nil {
		return err
	}
	t.PolicyHash = ComputeTaskPolicyHash(*t)
	return nil
}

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
	return t.matchResearchGrant(scope, false)
}

// A finished schedule may supply a receipt, never a new inference lease.
func (t Task) matchResearchGrant(scope string, receipt bool) error {
	id, bound, ok := strings.Cut(t.Attachments.GrantID, ".")
	nonce, prefixed := strings.CutPrefix(id, "grant_")
	d := permissions.Evaluate(permissions.TaskRun, permissions.Evidence{
		permissions.Activity: permissions.Check(t.Status == StatusActive || receipt && t.Status == StatusCompleted),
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

// WithResearchReceipt pins the latest committed observation against pause,
// cancellation and revision changes. The consumer must not call Tasks back.
func (e *Engine) WithResearchReceipt(ctx context.Context, id, run string, consume func(context.Context, Task, TaskRun) error) error {
	return e.withResearchReceipt(ctx, id, run, nil, consume)
}

// WithLocalReceipt also verifies every node still resolves to this instance.
func (e *Engine) WithLocalReceipt(ctx context.Context, id, run string, consume func(context.Context, Task, TaskRun) error) error {
	if e.store.researchTarget == nil {
		return errors.New("local research unavailable")
	}
	return e.withResearchReceipt(ctx, id, run, e.store.localResearchTarget, consume)
}

func (e *Engine) withResearchReceipt(ctx context.Context, id, run string, target ResearchTarget, consume func(context.Context, Task, TaskRun) error) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	s := e.store
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, err := s.getTaskLocked(ctx, id)
	if err != nil {
		return err
	}
	if t.Tainted || t.Imported() || t.GoalDomain != GoalResearch || !t.ResearchGraph() || t.CheckResearchGraph() != nil || t.ScheduleKind != ScheduleInterval || t.Constraints.MaxSpendUSD != 0 || t.Constraints.ExpiresAt <= s.now().Unix() {
		return errors.New("select an approved research schedule")
	}
	var row TaskRun
	var policy string
	err = s.db.QueryRowContext(ctx, `SELECT id, deployment_policy, finished_at, result_json FROM task_runs
        WHERE task_id=? AND id=? AND id=(SELECT id FROM task_runs WHERE task_id=? ORDER BY started_at DESC,rowid DESC LIMIT 1)
        AND trigger_source='scheduler' AND status='completed' AND tainted=0 AND cost_microusd=0 AND error='' AND revision_version=?`, id, run, id, t.ActiveRevision).Scan(&row.ID, &policy, &row.FinishedAt, &row.ResultJSON)
	now := s.now().Unix()
	if err != nil || policy == "" || policy != t.PolicyHash || row.FinishedAt > now || now-row.FinishedAt >= 300 {
		return errors.New("a current, completed scheduled result is required")
	}
	scope, err := s.researchRoutes(t, target)
	if err != nil {
		return err
	}
	if err = t.matchResearchGrant(scope, true); err != nil {
		return err
	}
	for script := range t.scripts() {
		if s.scriptSource == nil {
			return errors.New("strategy source unavailable")
		}
		src, err := s.scriptSource(ctx, script)
		if err != nil {
			return err
		}
		if err = t.CheckSource(script, src); err != nil {
			return err
		}
	}
	// A completed one-run Task keeps its receipt when Stop cancels active jobs.
	if e.killBlocked(ctx) {
		return errors.New("kill switch active")
	}
	return consume(ctx, t, row)
}
