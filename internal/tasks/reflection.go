package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

// ReflectionPolicy configures the recursive self-learning evaluation & validation loop on a Task.
type ReflectionPolicy struct {
	Enabled        bool    `json:"enabled"`
	CadenceRuns    int     `json:"cadenceRuns,omitempty"`    // trigger reflection every N runs (min 3, default 5)
	MinRunsForEval int     `json:"minRunsForEval,omitempty"` // min runs before proposing revision (default 3)
	AutoPromote    bool    `json:"autoPromote,omitempty"`    // only allowed when ApprovalAuto && !Tainted && ValidationPassed
	MaxDrawdownPct float64 `json:"maxDrawdownPct,omitempty"` // auto-rollback threshold (default 10.0)
	ValidationMode string  `json:"validationMode,omitempty"` // quantlab_4gate | wen_oos_replay | heuristic
}

// NormalizeReflectionPolicy clamps bounds and applies safe defaults.
func NormalizeReflectionPolicy(p *ReflectionPolicy, domain GoalDomain) {
	if p == nil {
		return
	}
	if domain != GoalMining {
		p.AutoPromote = false
	}
	if p.CadenceRuns <= 0 {
		p.CadenceRuns = 5
	}
	if p.CadenceRuns < 3 {
		p.CadenceRuns = 3
	}
	if p.CadenceRuns > 100 {
		p.CadenceRuns = 100
	}
	if p.MinRunsForEval <= 0 {
		p.MinRunsForEval = 3
	}
	if p.MinRunsForEval > 50 {
		p.MinRunsForEval = 50
	}
	if p.MaxDrawdownPct <= 0 || p.MaxDrawdownPct > 50 {
		p.MaxDrawdownPct = 10.0
	}
	switch strings.ToLower(strings.TrimSpace(p.ValidationMode)) {
	case "quantlab_4gate", "wen_oos_replay", "heuristic":
		p.ValidationMode = strings.ToLower(strings.TrimSpace(p.ValidationMode))
	default:
		switch domain {
		case GoalTrading:
			p.ValidationMode = "quantlab_4gate"
		case GoalMining:
			p.ValidationMode = "wen_oos_replay"
		default:
			p.ValidationMode = "heuristic"
		}
	}
}

// SafeTaskRevisionSnapshot captures ONLY safe tunable strategy/schedule/prompt/graph parameters.
// Security boundaries (ApprovalPolicy, MaxSpendUSD, MaxSpendLamports, DailyLossCapUSD, WalletHandle, Tainted)
// are explicitly excluded so recursive self-learning can NEVER loosen capital or custody guardrails.
type SafeTaskRevisionSnapshot struct {
	StrategyID     string         `json:"strategyId,omitempty"`
	ScriptID       string         `json:"scriptId,omitempty"`
	PromptTemplate string         `json:"promptTemplate,omitempty"`
	IntervalSec    int64          `json:"intervalSec,omitempty"`
	CooldownSec    int64          `json:"cooldownSec,omitempty"`
	StopOnReversal bool           `json:"stopOnReversal,omitempty"`
	WorkflowGraph  *WorkflowGraph `json:"workflowGraph,omitempty"`
}

// BuildSafeRevisionSnapshot extracts the safe tunable fields of a Task.
func BuildSafeRevisionSnapshot(t Task) SafeTaskRevisionSnapshot {
	return SafeTaskRevisionSnapshot{
		StrategyID:     t.Attachments.StrategyID,
		ScriptID:       t.Attachments.ScriptID,
		PromptTemplate: t.Attachments.PromptTemplate,
		IntervalSec:    t.ScheduleSpec.IntervalSec,
		CooldownSec:    t.Constraints.CooldownSec,
		StopOnReversal: t.Constraints.StopOnReversal,
		WorkflowGraph:  t.WorkflowGraph,
	}
}

// ApplySafeRevisionSnapshot applies a validated snapshot onto t without ever loosening spend/approval caps.
func ApplySafeRevisionSnapshot(t *Task, snap SafeTaskRevisionSnapshot) {
	if t == nil {
		return
	}
	if snap.StrategyID != "" {
		t.Attachments.StrategyID = snap.StrategyID
	}
	if snap.ScriptID != "" {
		t.Attachments.ScriptID = snap.ScriptID
	}
	if snap.PromptTemplate != "" {
		t.Attachments.PromptTemplate = snap.PromptTemplate
	}
	if snap.IntervalSec > 0 && (t.ScheduleKind == ScheduleInterval || t.ScheduleKind == ScheduleContinuous) {
		t.ScheduleSpec.IntervalSec = snap.IntervalSec
	}
	if snap.CooldownSec >= t.Constraints.CooldownSec {
		// Cooldown can only stay equal or become safer (longer) automatically.
		t.Constraints.CooldownSec = snap.CooldownSec
	}
	if snap.StopOnReversal {
		t.Constraints.StopOnReversal = true
	}
	if snap.WorkflowGraph != nil {
		if err := ValidateWorkflowGraph(snap.WorkflowGraph); err == nil {
			t.WorkflowGraph = snap.WorkflowGraph
		}
	}
}

// TaskRevision is an immutable versioned strategy/graph change proposed or promoted by reflection.
type TaskRevision struct {
	ID                   string `json:"id"`
	TaskID               string `json:"taskId"`
	Version              int    `json:"version"`
	Status               string `json:"status"` // proposed | active | rejected | rolled_back
	ProposedBy           string `json:"proposedBy"`
	Summary              string `json:"summary"`
	DiffJSON             string `json:"diffJson,omitempty"`
	SnapshotJSON         string `json:"snapshotJson,omitempty"`
	ValidationKind       string `json:"validationKind,omitempty"`
	ValidationPassed     bool   `json:"validationPassed"`
	ValidationSummary    string `json:"validationSummary,omitempty"`
	ValidationReportJSON string `json:"validationReportJson,omitempty"`
	CreatedAt            int64  `json:"createdAt"`
	PromotedAt           int64  `json:"promotedAt,omitempty"`
	RolledBackAt         int64  `json:"rolledBackAt,omitempty"`
}

// TaskReflection records one periodic or on-demand performance evaluation cycle.
type TaskReflection struct {
	ID                 string  `json:"id"`
	TaskID             string  `json:"taskId"`
	RevisionVersion    int     `json:"revisionVersion"`
	RunsEvaluated      int     `json:"runsEvaluated"`
	WinRatePct         float64 `json:"winRatePct"`
	NetPnLMicroUSD     int64   `json:"netPnlMicroUsd"`
	AvgSlippageBps     float64 `json:"avgSlippageBps"`
	Diagnosis          string  `json:"diagnosis"`
	Recommendation     string  `json:"recommendation"`
	ProposedRevisionID string  `json:"proposedRevisionId,omitempty"`
	AutoPromoted       bool    `json:"autoPromoted,omitempty"`
	RolledBack         bool    `json:"rolledBack,omitempty"`
	CreatedAt          int64   `json:"createdAt"`
}

// TaskLesson is a durable negative or positive memory entry injected into future AI governor evaluations.
type TaskLesson struct {
	ID              string `json:"id"`
	TaskID          string `json:"taskId"`
	Category        string `json:"category"` // risk | regime | slippage | parameter | rollback
	Severity        string `json:"severity"` // info | warn | critical
	Lesson          string `json:"lesson"`
	SourceRunID     string `json:"sourceRunId,omitempty"`
	RevisionVersion int    `json:"revisionVersion"`
	CreatedAt       int64  `json:"createdAt"`
}

// Only proven non-losses can be omitted. Keep malformed values in
// the index and return NULL on invalid units so the integer scan fails.
const lossReceipt = `NOT (typeof(pnl_microusd)='integer' AND pnl_microusd>=0)`

const taskLossSQL = `SELECT CASE WHEN COUNT(*)=COUNT(CASE WHEN typeof(pnl_microusd)='integer' THEN 1 END)
 THEN COALESCE(SUM(-pnl_microusd),0) END FROM task_runs WHERE task_id=? AND started_at>=? AND ` + lossReceipt

// DailyLossMicroUSD returns the sum of negative PnL (returned as a positive loss magnitude in micro-USD) since sinceUnix.
func (s *Store) DailyLossMicroUSD(ctx context.Context, taskID string, sinceUnix int64) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total int64
	err := s.db.QueryRowContext(ctx, taskLossSQL, taskID, sinceUnix).Scan(&total)
	if err != nil {
		return 0, err
	}
	return total, nil
}

// CumulativeCostMicroUSD returns cumulative AI/execution cost spent by a task in micro-USD.
func (s *Store) CumulativeCostMicroUSD(ctx context.Context, taskID string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total int64
	err := s.db.QueryRowContext(ctx, taskCostSQL, taskID).Scan(&total)
	if err != nil {
		return 0, err
	}
	return total, nil
}

const reflectionProposalSQL = `
SELECT MAX(active_revision, COALESCE((SELECT MAX(version) FROM task_revisions WHERE task_id=tasks.id),1)),
 MAX(COALESCE((SELECT MAX(created_at) FROM task_lessons WHERE task_id=tasks.id),0),
     COALESCE((SELECT MAX(created_at) FROM task_reflections WHERE task_id=tasks.id),0))
FROM tasks WHERE id=? AND active_revision=? AND policy_hash=?`

// RecordReflectionProposal saves one review candidate with its report and
// supporting observations. Validation runs outside the transaction.
func (e *Engine) RecordReflectionProposal(ctx context.Context, task Task, rev TaskRevision, ref TaskReflection, lessons []TaskLesson) (TaskRevision, TaskReflection, []TaskLesson, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return TaskRevision{}, TaskReflection{}, nil, err
	}
	defer done()
	s := e.store
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TaskRevision{}, TaskReflection{}, nil, err
	}
	defer tx.Rollback()

	// Recheck the sampled deployment and use indexed history endpoints. A clock
	// rollback could otherwise prune the new lessons or hide the latest report.
	var version int
	var latest int64
	err = tx.QueryRowContext(ctx, reflectionProposalSQL, task.ID, task.ActiveRevision, task.PolicyHash).Scan(&version, &latest)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskRevision{}, TaskReflection{}, nil, errors.New("task changed during reflection")
	}
	if err != nil {
		return TaskRevision{}, TaskReflection{}, nil, err
	}
	if version == math.MaxInt {
		return TaskRevision{}, TaskReflection{}, nil, errors.New("task revision limit reached")
	}
	now := s.now().Unix()
	if now < latest {
		return TaskRevision{}, TaskReflection{}, nil, errors.New("reflection clock precedes task history")
	}
	rev.ID, rev.TaskID, rev.Version, rev.CreatedAt = randomHexID("rev_"), task.ID, version+1, now
	rev.Status, rev.ProposedBy = "proposed", "reflection"
	ref.ID, ref.TaskID, ref.RevisionVersion, ref.CreatedAt = "", task.ID, task.ActiveRevision, now
	ref.ProposedRevisionID, ref.AutoPromoted, ref.RolledBack = rev.ID, false, false
	saved, err := insertLessons(ctx, tx, task.ID, lessons, now)
	if err != nil {
		return TaskRevision{}, TaskReflection{}, nil, err
	}
	rev, err = s.insertRevision(ctx, tx, rev)
	if err != nil {
		return TaskRevision{}, TaskReflection{}, nil, err
	}
	ref, err = s.insertReflection(ctx, tx, ref)
	if err != nil {
		return TaskRevision{}, TaskReflection{}, nil, err
	}
	if err = tx.Commit(); err != nil {
		return TaskRevision{}, TaskReflection{}, nil, err
	}
	return rev, ref, saved, nil
}

// CreateRevision inserts a new immutable versioned TaskRevision.
func (s *Store) CreateRevision(ctx context.Context, rev TaskRevision) (TaskRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(rev.TaskID) == "" {
		return TaskRevision{}, errors.New("taskId required")
	}
	if rev.ID == "" {
		rev.ID = randomHexID("rev_")
	}
	if rev.Version <= 0 {
		var maxVer int
		_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 1) FROM task_revisions WHERE task_id=?`, rev.TaskID).Scan(&maxVer)
		if task, err := s.getTaskLocked(ctx, rev.TaskID); err == nil && task.ActiveRevision > maxVer {
			maxVer = task.ActiveRevision
		}
		rev.Version = maxVer + 1
	}
	return s.insertRevision(ctx, s.db, rev)
}

func (s *Store) insertRevision(ctx context.Context, w taskWriter, rev TaskRevision) (TaskRevision, error) {
	if rev.Status == "" {
		rev.Status = "proposed"
	}
	if rev.ProposedBy == "" {
		rev.ProposedBy = "reflection"
	}
	if rev.CreatedAt == 0 {
		rev.CreatedAt = s.now().Unix()
	}
	vp := 0
	if rev.ValidationPassed {
		vp = 1
	}
	result, err := w.ExecContext(ctx, `
INSERT INTO task_revisions (
  id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rev.ID, rev.TaskID, rev.Version, rev.Status, rev.ProposedBy, rev.Summary, rev.DiffJSON, rev.SnapshotJSON,
		rev.ValidationKind, vp, rev.ValidationSummary, rev.ValidationReportJSON,
		rev.CreatedAt, rev.PromotedAt, rev.RolledBackAt)
	if err != nil {
		return TaskRevision{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return TaskRevision{}, errors.New("task revision was not recorded")
	}
	return rev, nil
}

// ListRevisions returns revisions for a task ordered newest first.
func (s *Store) ListRevisions(ctx context.Context, taskID string, limit int) ([]TaskRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return listRevisions(ctx, s.db, taskID, limit)
}

const revisionSelect = `SELECT id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
FROM task_revisions`

func scanRevision(row interface{ Scan(...any) error }) (TaskRevision, error) {
	var r TaskRevision
	var vp int
	err := row.Scan(&r.ID, &r.TaskID, &r.Version, &r.Status, &r.ProposedBy, &r.Summary, &r.DiffJSON, &r.SnapshotJSON,
		&r.ValidationKind, &vp, &r.ValidationSummary, &r.ValidationReportJSON, &r.CreatedAt, &r.PromotedAt, &r.RolledBackAt)
	if err != nil {
		return TaskRevision{}, err
	}
	r.ValidationPassed = vp != 0
	return r, nil
}

func listRevisions(ctx context.Context, q taskQuery, taskID string, limit int) ([]TaskRevision, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := q.QueryContext(ctx, revisionSelect+` WHERE task_id=? ORDER BY version DESC, created_at DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskRevision, 0)
	for rows.Next() {
		r, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRevision loads one revision by taskID and revision ID.
func (s *Store) GetRevision(ctx context.Context, taskID, revID string) (TaskRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revisionLocked(ctx, taskID, revID)
}
func (s *Store) revisionLocked(ctx context.Context, taskID, revID string) (TaskRevision, error) {
	return scanRevision(s.db.QueryRowContext(ctx, revisionSelect+" WHERE task_id=? AND id=?", taskID, revID))
}

// PromoteRevision marks a revision active, records a baseline snapshot if none exists, and applies its safe parameters to the Task.
func (s *Store) PromoteRevision(ctx context.Context, taskID, revID string) (Task, TaskRevision, error) {
	s.mu.Lock()
	removedActive := false
	defer func() { s.finishMutation(removedActive, "") }()
	t, err := s.getTaskLocked(ctx, taskID)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	wasActive := t.Status == StatusActive
	if t.Attachments.MiningPolicyHash != "" {
		return Task{}, TaskRevision{}, errors.New("grouped mining plans require a new owner review")
	}
	rev, err := s.revisionLocked(ctx, taskID, revID)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	if rev.Status == "rejected" {
		return Task{}, TaskRevision{}, errors.New("cannot promote a rejected revision")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	defer tx.Rollback()
	nowUnix := s.now().Unix()
	// Draft edits advance active_revision before the first proposal.
	// Preserve that snapshot under its real version, never as a lost v1.
	baseVersion, baseTime := 1, t.CreatedAt
	if t.GoalDomain != GoalMining && t.ActiveRevision > 1 {
		baseVersion, baseTime = t.ActiveRevision, t.UpdatedAt
	}
	var needBaseline bool
	if err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM task_revisions WHERE task_id=? AND version<=?)`, taskID, baseVersion).Scan(&needBaseline); err != nil {
		return Task{}, TaskRevision{}, err
	}
	if needBaseline {
		baseSnap, _ := json.Marshal(BuildSafeRevisionSnapshot(t))
		if _, err = tx.ExecContext(ctx, `
INSERT INTO task_revisions (
  id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
) VALUES (?, ?, ?, 'superseded', 'owner', 'Initial baseline revision', '{}', ?, 'baseline', 1, 'Initial configuration', '', ?, ?, 0)`,
			randomHexID("rev_"), taskID, baseVersion, string(baseSnap), baseTime, baseTime); err != nil {
			return Task{}, TaskRevision{}, err
		}
	}

	var snap SafeTaskRevisionSnapshot
	if strings.TrimSpace(rev.SnapshotJSON) != "" {
		if uErr := json.Unmarshal([]byte(rev.SnapshotJSON), &snap); uErr != nil {
			return Task{}, TaskRevision{}, fmt.Errorf("invalid revision snapshot: %w", uErr)
		}
		ApplySafeRevisionSnapshot(&t, snap)
	}
	t.ActiveRevision = rev.Version
	t.UpdatedAt = nowUnix
	if _, err = tx.ExecContext(ctx, `UPDATE task_revisions SET status='superseded' WHERE task_id=? AND status='active'`, taskID); err != nil {
		return Task{}, TaskRevision{}, err
	}
	rev.Status = "active"
	rev.PromotedAt = nowUnix
	if _, err := tx.ExecContext(ctx, `UPDATE task_revisions SET status='active', promoted_at=? WHERE id=?`, nowUnix, rev.ID); err != nil {
		return Task{}, TaskRevision{}, err
	}
	if err := saveRevision(ctx, tx, &t); err != nil {
		return Task{}, TaskRevision{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, TaskRevision{}, err
	}
	removedActive = wasActive && t.Status == StatusDraft
	return t, rev, nil
}

// RejectRevision marks a proposed revision rejected without modifying the task.
func (s *Store) RejectRevision(ctx context.Context, taskID, revID string) (TaskRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE task_revisions SET status='rejected' WHERE task_id=? AND id=? AND status='proposed'`, taskID, revID)
	if err != nil {
		return TaskRevision{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return TaskRevision{}, errors.New("revision not found or not proposed")
	}
	return s.revisionLocked(ctx, taskID, revID)
}

// RollbackRevision restores the task to a prior known-good revision (or the previous version before revID).
func (s *Store) RollbackRevision(ctx context.Context, taskID, targetRevID string) (Task, TaskRevision, error) {
	s.mu.Lock()
	removedActive := false
	defer func() { s.finishMutation(removedActive, "") }()
	t, err := s.getTaskLocked(ctx, taskID)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	wasActive := t.Status == StatusActive
	if t.Attachments.MiningPolicyHash != "" {
		return Task{}, TaskRevision{}, errors.New("grouped mining plans require a new owner review")
	}
	var target TaskRevision
	if targetRevID != "" {
		target, err = s.revisionLocked(ctx, taskID, targetRevID)
		if err != nil {
			return Task{}, TaskRevision{}, err
		}
	}
	if targetRevID == "" || target.Status == "active" {
		target, err = scanRevision(s.db.QueryRowContext(ctx, revisionSelect+` WHERE task_id=? AND version < ? AND status IN ('superseded', 'active') ORDER BY version DESC LIMIT 1`, taskID, t.ActiveRevision))
		if errors.Is(err, sql.ErrNoRows) {
			return Task{}, TaskRevision{}, errors.New("no prior revision available for rollback")
		}
		if err != nil {
			return Task{}, TaskRevision{}, err
		}
	}
	if t.GoalDomain != GoalMining && (target.Status != "superseded" || target.Version >= t.ActiveRevision) {
		return Task{}, TaskRevision{}, errors.New("rollback requires a previously active earlier revision")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	defer tx.Rollback()
	nowUnix := s.now().Unix()

	if t.GoalDomain != GoalMining || strings.TrimSpace(target.SnapshotJSON) != "" {
		var snap SafeTaskRevisionSnapshot
		decodeErr := json.Unmarshal([]byte(target.SnapshotJSON), &snap)
		if t.GoalDomain != GoalMining {
			if decodeErr != nil || strings.TrimSpace(target.SnapshotJSON) == "null" || ValidateWorkflowGraph(snap.WorkflowGraph) != nil {
				return Task{}, TaskRevision{}, errors.New("invalid rollback snapshot")
			}
			// An owner baseline is a full snapshot. Fields omitted because
			// they were empty must not inherit a later strategy or graph.
			if target.ValidationKind == "baseline" && target.ProposedBy == "owner" {
				t.Attachments.StrategyID = snap.StrategyID
				t.Attachments.ScriptID = snap.ScriptID
				t.Attachments.PromptTemplate = snap.PromptTemplate
				t.WorkflowGraph = snap.WorkflowGraph
			}
		}
		if decodeErr == nil {
			ApplySafeRevisionSnapshot(&t, snap)
		}
	}
	t.ActiveRevision = target.Version
	t.UpdatedAt = nowUnix
	if _, err = tx.ExecContext(ctx, `UPDATE task_revisions SET status='rolled_back', rolled_back_at=? WHERE task_id=? AND status='active'`, nowUnix, taskID); err != nil {
		return Task{}, TaskRevision{}, err
	}
	target.Status = "active"
	target.PromotedAt = nowUnix
	if _, err = tx.ExecContext(ctx, `UPDATE task_revisions SET status='active', promoted_at=? WHERE id=?`, nowUnix, target.ID); err != nil {
		return Task{}, TaskRevision{}, err
	}
	if err := saveRevision(ctx, tx, &t); err != nil {
		return Task{}, TaskRevision{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, TaskRevision{}, err
	}
	removedActive = wasActive && t.Status == StatusDraft
	return t, target, nil
}

// RecordReflection persists one reflection cycle report.
func (s *Store) RecordReflection(ctx context.Context, ref TaskReflection) (TaskReflection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.insertReflection(ctx, s.db, ref)
}

func (s *Store) insertReflection(ctx context.Context, w taskWriter, ref TaskReflection) (TaskReflection, error) {
	if ref.ID == "" {
		ref.ID = randomHexID("ref_")
	}
	if ref.CreatedAt == 0 {
		ref.CreatedAt = s.now().Unix()
	}
	autoInt, rbInt := 0, 0
	if ref.AutoPromoted {
		autoInt = 1
	}
	if ref.RolledBack {
		rbInt = 1
	}
	result, err := w.ExecContext(ctx, `
INSERT INTO task_reflections (
  id, task_id, revision_version, runs_evaluated, win_rate_pct, net_pnl_microusd, avg_slippage_bps,
  diagnosis, recommendation, proposed_revision_id, auto_promoted, rolled_back, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ref.ID, ref.TaskID, ref.RevisionVersion, ref.RunsEvaluated, ref.WinRatePct, ref.NetPnLMicroUSD, ref.AvgSlippageBps,
		ref.Diagnosis, ref.Recommendation, ref.ProposedRevisionID, autoInt, rbInt, ref.CreatedAt)
	if err != nil {
		return TaskReflection{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return TaskReflection{}, errors.New("task reflection was not recorded")
	}
	return ref, nil
}

// ListReflections returns recent reflection reports for a task.
func (s *Store) ListReflections(ctx context.Context, taskID string, limit int) ([]TaskReflection, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return listReflections(ctx, s.db, taskID, limit)
}

func listReflections(ctx context.Context, q taskQuery, taskID string, limit int) ([]TaskReflection, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := q.QueryContext(ctx, `
SELECT id, task_id, revision_version, runs_evaluated, win_rate_pct, net_pnl_microusd, avg_slippage_bps,
  diagnosis, recommendation, proposed_revision_id, auto_promoted, rolled_back, created_at
FROM task_reflections WHERE task_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskReflection, 0)
	for rows.Next() {
		var r TaskReflection
		var autoInt, rbInt int
		if err := rows.Scan(
			&r.ID, &r.TaskID, &r.RevisionVersion, &r.RunsEvaluated, &r.WinRatePct, &r.NetPnLMicroUSD, &r.AvgSlippageBps,
			&r.Diagnosis, &r.Recommendation, &r.ProposedRevisionID, &autoInt, &rbInt, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		r.AutoPromoted = autoInt != 0
		r.RolledBack = rbInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddLesson records a durable lesson learned by a task (pruning oldest beyond 50 per task).
func (s *Store) AddLesson(ctx context.Context, lesson TaskLesson) (TaskLesson, error) {
	saved, err := s.AddLessons(ctx, lesson.TaskID, []TaskLesson{lesson})
	if err != nil {
		return TaskLesson{}, err
	}
	return saved[0], nil
}

// AddLessons commits one task's related observations and trims history once.
func (s *Store) AddLessons(ctx context.Context, taskID string, lessons []TaskLesson) ([]TaskLesson, error) {
	if len(lessons) == 0 {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	saved, err := insertLessons(ctx, tx, taskID, lessons, s.now().Unix())
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return saved, nil
}

func insertLessons(ctx context.Context, tx *sql.Tx, taskID string, lessons []TaskLesson, now int64) ([]TaskLesson, error) {
	if len(lessons) == 0 {
		return nil, nil
	}
	if len(lessons) > 50 {
		return nil, errors.New("lesson batch exceeds task retention")
	}
	saved := make([]TaskLesson, 0, len(lessons))
	for _, lesson := range lessons {
		if lesson.TaskID != taskID {
			return nil, errors.New("lesson task mismatch")
		}
		if lesson.ID == "" {
			lesson.ID = randomHexID("lsn_")
		}
		if lesson.Category == "" {
			lesson.Category = "risk"
		}
		if lesson.Severity == "" {
			lesson.Severity = "info"
		}
		lesson.Lesson = strings.TrimSpace(lesson.Lesson)
		if lesson.Lesson == "" {
			return nil, errors.New("lesson text required")
		}
		if len(lesson.Lesson) > 400 {
			lesson.Lesson = strings.ToValidUTF8(lesson.Lesson[:400], "")
		}
		if lesson.CreatedAt == 0 {
			lesson.CreatedAt = now
		}
		saved = append(saved, lesson)
	}
	for _, lesson := range saved {
		result, err := tx.ExecContext(ctx, `
INSERT INTO task_lessons (id, task_id, category, severity, lesson, source_run_id, revision_version, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			lesson.ID, lesson.TaskID, lesson.Category, lesson.Severity, lesson.Lesson, lesson.SourceRunID, lesson.RevisionVersion, lesson.CreatedAt)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return nil, errors.New("task lesson was not recorded")
		}
	}
	var count int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM task_lessons WHERE task_id=?", taskID).Scan(&count); err != nil {
		return nil, err
	}
	if count > 50 {
		result, err := tx.ExecContext(ctx, `
DELETE FROM task_lessons WHERE rowid IN (
 SELECT rowid FROM task_lessons WHERE task_id=? ORDER BY created_at DESC, rowid DESC LIMIT -1 OFFSET 50
)`, taskID)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil || n != count-50 {
			return nil, errors.New("task lesson retention incomplete")
		}
	}
	return saved, nil
}

// ListLessons returns durable learned lessons for a task ordered newest first.
func (s *Store) ListLessons(ctx context.Context, taskID string, limit int) ([]TaskLesson, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return listLessons(ctx, s.db, taskID, limit)
}

func listLessons(ctx context.Context, q taskQuery, taskID string, limit int) ([]TaskLesson, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := q.QueryContext(ctx, `
SELECT id, task_id, category, severity, lesson, source_run_id, revision_version, created_at
FROM task_lessons WHERE task_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskLesson, 0)
	for rows.Next() {
		var l TaskLesson
		if err := rows.Scan(&l.ID, &l.TaskID, &l.Category, &l.Severity, &l.Lesson, &l.SourceRunID, &l.RevisionVersion, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// A selected revision is a draft until explicitly deployed. Commit its
// snapshot and the revision history in the same transaction.
func saveRevision(ctx context.Context, tx *sql.Tx, t *Task) error {
	if t.GoalDomain != GoalMining {
		t.clearGrant()
		t.Status = StatusDraft
		t.NextRunAt = 0
	}
	t.PolicyHash = ComputeTaskPolicyHash(*t)

	schedB, _ := json.Marshal(t.ScheduleSpec)
	attB, _ := json.Marshal(t.Attachments)
	conB, _ := json.Marshal(t.Constraints)
	var graphStr string
	if t.WorkflowGraph != nil {
		gb, _ := json.Marshal(t.WorkflowGraph)
		graphStr = string(gb)
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE tasks SET status=?,next_run_at=?,schedule_spec_json=?, attachments_json=?, constraints_json=?, workflow_graph_json=?, active_revision=?, policy_hash=?, updated_at=?
WHERE id=?`,
		t.Status, t.NextRunAt, string(schedB), string(attB), string(conB), graphStr, t.ActiveRevision, t.PolicyHash, t.UpdatedAt, t.ID); err != nil {
		return err
	}
	return nil
}
