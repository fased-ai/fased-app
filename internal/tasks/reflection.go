package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

// SaveWorkflowGraph validates and persists the visual workflow graph for a task.
func (s *Store) SaveWorkflowGraph(ctx context.Context, taskID string, graph WorkflowGraph, expected ...string) (Task, error) {
	if err := ValidateWorkflowGraph(&graph); err != nil {
		return Task{}, err
	}
	t, err := s.GetTask(ctx, taskID)
	if err != nil {
		return Task{}, err
	}
	if len(expected) > 0 && expected[0] != "" && t.PolicyHash != expected[0] {
		return Task{}, errors.New("workflow changed, reload before saving")
	}
	t.WorkflowGraph = &graph
	return s.UpdateTask(ctx, t)
}

// DailyLossMicroUSD returns the sum of negative PnL (returned as a positive loss magnitude in micro-USD) since sinceUnix.
func (s *Store) DailyLossMicroUSD(ctx context.Context, taskID string, sinceUnix int64) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(SUM(CASE WHEN pnl_microusd < 0 THEN -pnl_microusd ELSE 0 END), 0)
FROM task_runs WHERE task_id=? AND started_at >= ?`, taskID, sinceUnix).Scan(&total)
	if err != nil {
		return 0, err
	}
	return total.Int64, nil
}

// CumulativeCostMicroUSD returns cumulative AI/execution cost spent by a task in micro-USD.
func (s *Store) CumulativeCostMicroUSD(ctx context.Context, taskID string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(cost_microusd), 0) FROM task_runs WHERE task_id=?`, taskID).Scan(&total)
	if err != nil {
		return 0, err
	}
	return total.Int64, nil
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
	_, err := s.db.ExecContext(ctx, `
INSERT INTO task_revisions (
  id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rev.ID, rev.TaskID, rev.Version, rev.Status, rev.ProposedBy, rev.Summary, rev.DiffJSON, rev.SnapshotJSON,
		rev.ValidationKind, vp, rev.ValidationSummary, rev.ValidationReportJSON,
		rev.CreatedAt, rev.PromotedAt, rev.RolledBackAt)
	return rev, err
}

// ListRevisions returns revisions for a task ordered newest first.
func (s *Store) ListRevisions(ctx context.Context, taskID string, limit int) ([]TaskRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return listRevisions(ctx, s.db, taskID, limit)
}

func listRevisions(ctx context.Context, q taskQuery, taskID string, limit int) ([]TaskRevision, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := q.QueryContext(ctx, `
SELECT id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
FROM task_revisions WHERE task_id=? ORDER BY version DESC, created_at DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskRevision, 0)
	for rows.Next() {
		var r TaskRevision
		var vp int
		if err := rows.Scan(
			&r.ID, &r.TaskID, &r.Version, &r.Status, &r.ProposedBy, &r.Summary, &r.DiffJSON, &r.SnapshotJSON,
			&r.ValidationKind, &vp, &r.ValidationSummary, &r.ValidationReportJSON,
			&r.CreatedAt, &r.PromotedAt, &r.RolledBackAt,
		); err != nil {
			return nil, err
		}
		r.ValidationPassed = vp != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRevision loads one revision by taskID and revision ID.
func (s *Store) GetRevision(ctx context.Context, taskID, revID string) (TaskRevision, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var r TaskRevision
	var vp int
	err := s.db.QueryRowContext(ctx, `
SELECT id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
FROM task_revisions WHERE task_id=? AND id=?`, taskID, revID).Scan(
		&r.ID, &r.TaskID, &r.Version, &r.Status, &r.ProposedBy, &r.Summary, &r.DiffJSON, &r.SnapshotJSON,
		&r.ValidationKind, &vp, &r.ValidationSummary, &r.ValidationReportJSON,
		&r.CreatedAt, &r.PromotedAt, &r.RolledBackAt,
	)
	if err != nil {
		return TaskRevision{}, err
	}
	r.ValidationPassed = vp != 0
	return r, nil
}

// PromoteRevision marks a revision active, records a baseline snapshot if none exists, and applies its safe parameters to the Task.
func (s *Store) PromoteRevision(ctx context.Context, taskID, revID string) (Task, TaskRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.getTaskLocked(ctx, taskID)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	if t.Attachments.MiningPolicyHash != "" {
		return Task{}, TaskRevision{}, errors.New("grouped mining plans require a new owner review")
	}
	var rev TaskRevision
	var vp int
	err = s.db.QueryRowContext(ctx, `
SELECT id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
FROM task_revisions WHERE task_id=? AND id=?`, taskID, revID).Scan(
		&rev.ID, &rev.TaskID, &rev.Version, &rev.Status, &rev.ProposedBy, &rev.Summary, &rev.DiffJSON, &rev.SnapshotJSON,
		&rev.ValidationKind, &vp, &rev.ValidationSummary, &rev.ValidationReportJSON,
		&rev.CreatedAt, &rev.PromotedAt, &rev.RolledBackAt,
	)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	rev.ValidationPassed = vp != 0
	if rev.Status == "rejected" {
		return Task{}, TaskRevision{}, errors.New("cannot promote a rejected revision")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	defer tx.Rollback()
	nowUnix := s.now().Unix()
	// Ensure version 1 baseline exists so rollback always has a known-good target.
	var baseCount int
	if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_revisions WHERE task_id=? AND version=1`, taskID).Scan(&baseCount); err != nil {
		return Task{}, TaskRevision{}, err
	}
	if baseCount == 0 {
		baseSnap, _ := json.Marshal(BuildSafeRevisionSnapshot(t))
		if _, err = tx.ExecContext(ctx, `
INSERT INTO task_revisions (
  id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
) VALUES (?, ?, 1, 'superseded', 'owner', 'Initial baseline revision', '{}', ?, 'baseline', 1, 'Initial configuration', '', ?, ?, 0)`,
			randomHexID("rev_"), taskID, string(baseSnap), t.CreatedAt, t.CreatedAt); err != nil {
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
	var r TaskRevision
	var vp int
	err = s.db.QueryRowContext(ctx, `
SELECT id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
FROM task_revisions WHERE task_id=? AND id=?`, taskID, revID).Scan(
		&r.ID, &r.TaskID, &r.Version, &r.Status, &r.ProposedBy, &r.Summary, &r.DiffJSON, &r.SnapshotJSON,
		&r.ValidationKind, &vp, &r.ValidationSummary, &r.ValidationReportJSON,
		&r.CreatedAt, &r.PromotedAt, &r.RolledBackAt,
	)
	r.ValidationPassed = vp != 0
	return r, err
}

// RollbackRevision restores the task to a prior known-good revision (or the previous version before revID).
func (s *Store) RollbackRevision(ctx context.Context, taskID, targetRevID string) (Task, TaskRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.getTaskLocked(ctx, taskID)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	if t.Attachments.MiningPolicyHash != "" {
		return Task{}, TaskRevision{}, errors.New("grouped mining plans require a new owner review")
	}
	var target TaskRevision
	var vp int
	var qErr error
	if targetRevID != "" {
		qErr = s.db.QueryRowContext(ctx, `
SELECT id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
FROM task_revisions WHERE task_id=? AND id=?`, taskID, targetRevID).Scan(
			&target.ID, &target.TaskID, &target.Version, &target.Status, &target.ProposedBy, &target.Summary, &target.DiffJSON, &target.SnapshotJSON,
			&target.ValidationKind, &vp, &target.ValidationSummary, &target.ValidationReportJSON,
			&target.CreatedAt, &target.PromotedAt, &target.RolledBackAt,
		)
	}
	if targetRevID == "" || qErr != nil || target.Status == "active" {
		// Roll back to the highest superseded/baseline revision below ActiveRevision.
		qErr = s.db.QueryRowContext(ctx, `
SELECT id, task_id, version, status, proposed_by, summary, diff_json, snapshot_json,
  validation_kind, validation_passed, validation_summary, validation_report_json,
  created_at, promoted_at, rolled_back_at
FROM task_revisions WHERE task_id=? AND version < ? AND status IN ('superseded', 'active')
ORDER BY version DESC LIMIT 1`, taskID, t.ActiveRevision).Scan(
			&target.ID, &target.TaskID, &target.Version, &target.Status, &target.ProposedBy, &target.Summary, &target.DiffJSON, &target.SnapshotJSON,
			&target.ValidationKind, &vp, &target.ValidationSummary, &target.ValidationReportJSON,
			&target.CreatedAt, &target.PromotedAt, &target.RolledBackAt,
		)
	}
	if qErr != nil {
		return Task{}, TaskRevision{}, errors.New("no prior revision available for rollback")
	}
	target.ValidationPassed = vp != 0
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	defer tx.Rollback()
	nowUnix := s.now().Unix()

	if strings.TrimSpace(target.SnapshotJSON) != "" {
		var snap SafeTaskRevisionSnapshot
		if uErr := json.Unmarshal([]byte(target.SnapshotJSON), &snap); uErr == nil {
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
	return t, target, nil
}

// RecordReflection persists one reflection cycle report.
func (s *Store) RecordReflection(ctx context.Context, ref TaskReflection) (TaskReflection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
	_, err := s.db.ExecContext(ctx, `
INSERT INTO task_reflections (
  id, task_id, revision_version, runs_evaluated, win_rate_pct, net_pnl_microusd, avg_slippage_bps,
  diagnosis, recommendation, proposed_revision_id, auto_promoted, rolled_back, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ref.ID, ref.TaskID, ref.RevisionVersion, ref.RunsEvaluated, ref.WinRatePct, ref.NetPnLMicroUSD, ref.AvgSlippageBps,
		ref.Diagnosis, ref.Recommendation, ref.ProposedRevisionID, autoInt, rbInt, ref.CreatedAt)
	return ref, err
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
FROM task_reflections WHERE task_id=? ORDER BY created_at DESC LIMIT ?`, taskID, limit)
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
	s.mu.Lock()
	defer s.mu.Unlock()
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
		return TaskLesson{}, errors.New("lesson text required")
	}
	if len(lesson.Lesson) > 400 {
		lesson.Lesson = lesson.Lesson[:400]
	}
	if lesson.CreatedAt == 0 {
		lesson.CreatedAt = s.now().Unix()
	}
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO task_lessons (id, task_id, category, severity, lesson, source_run_id, revision_version, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		lesson.ID, lesson.TaskID, lesson.Category, lesson.Severity, lesson.Lesson, lesson.SourceRunID, lesson.RevisionVersion, lesson.CreatedAt); err != nil {
		return TaskLesson{}, err
	}
	_, _ = s.db.ExecContext(ctx, `
DELETE FROM task_lessons WHERE task_id=? AND id NOT IN (
  SELECT id FROM task_lessons WHERE task_id=? ORDER BY created_at DESC LIMIT 50
)`, lesson.TaskID, lesson.TaskID)
	return lesson, nil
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
FROM task_lessons WHERE task_id=? ORDER BY created_at DESC LIMIT ?`, taskID, limit)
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

// SelectRevision changes the reviewed draft and invalidates running work.
func (e *Engine) SelectRevision(ctx context.Context, taskID, revID string, rollback bool) (Task, TaskRevision, error) {
	selectRev := e.store.PromoteRevision
	if rollback {
		selectRev = e.store.RollbackRevision
	}
	updated, rev, err := selectRev(ctx, taskID, revID)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	if updated.GoalDomain != GoalMining {
		e.cancelTaskRuns(taskID)
	}
	if rollback {
		_, _ = e.store.AddLesson(ctx, TaskLesson{TaskID: taskID, Category: "rollback", Severity: "warn", Lesson: fmt.Sprintf("Owner rolled back task to v%d", rev.Version), RevisionVersion: rev.Version})
	} else {
		_, _ = e.store.AppendLog(ctx, TaskLog{TaskID: taskID, Level: "info", Stage: "reflection", Message: fmt.Sprintf("Owner promoted revision v%d (%s)", rev.Version, rev.Summary)})
	}
	e.publish(TaskEvent{Event: "task.updated", TaskID: taskID, Task: &updated})
	return updated, rev, nil
}
