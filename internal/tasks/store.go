package tasks

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/miningcompat"

	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/scheduler"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

// Store persists universal tasks, DAG edges, runs, logs, and composable libraries in SQLite.
type Store struct {
	permits        map[string]startPermit
	researchTarget ResearchTarget

	checkAI          func(context.Context, string, string) error
	scriptSource     func(context.Context, string) (string, error)
	mu               sync.RWMutex
	db               *sql.DB
	now              func() time.Time
	onMutate         func(deletedTaskID string, draftReceipt bool)
	routineRunsMuted func() bool
}

// SetMutationHook registers an optional callback invoked after task mutations
// commit (outside Store.mu). deletedTaskID is populated on DeleteTask.
func (s *Store) SetMutationHook(fn func(deletedTaskID string, draftReceipt bool)) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.onMutate = fn
	s.mu.Unlock()
}

func (s *Store) finishMutation(mutated bool, deletedTaskID string) {
	s.finishChange(mutated, deletedTaskID, false)
}

func (s *Store) finishChange(mutated bool, deletedTaskID string, draftReceipt bool) {
	hook := s.onMutate
	s.mu.Unlock()
	if mutated && hook != nil {
		hook(deletedTaskID, draftReceipt)
	}
}

// CountActiveTasks returns the counts of active tasks and active event-listening tasks.
func (s *Store) CountActiveTasks(ctx context.Context) (activeTotal int, activeEvent int, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT schedule_kind, schedule_spec_json FROM tasks WHERE status = ?`, string(StatusActive))
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, specJSON string
		if sErr := rows.Scan(&kind, &specJSON); sErr != nil {
			return 0, 0, sErr
		}
		activeTotal++
		if ScheduleKind(kind) == ScheduleEvent {
			activeEvent++
			continue
		}
		if ScheduleKind(kind) == ScheduleContinuous && strings.TrimSpace(specJSON) != "" {
			var spec ScheduleSpec
			if json.Unmarshal([]byte(specJSON), &spec) == nil && strings.TrimSpace(spec.EventFilter) != "" {
				activeEvent++
			}
		}
	}
	return activeTotal, activeEvent, rows.Err()
}

func randomHexID(prefix string) string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}

// NewStore opens or initializes the isolated tasks SQLite database inside dataDir.
func NewStore(dataDir string, now func() time.Time) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("dataDir required for tasks store")
	}
	if now == nil {
		now = time.Now
	}
	dir := filepath.Join(dataDir, "tasks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create tasks dir: %w", err)
	}
	dbPath := filepath.Join(dir, "tasks.sqlite")
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousFull,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, fmt.Errorf("open tasks sqlite: %w", err)
	}
	if err := os.Chmod(dbPath, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = db.Close()
		return nil, fmt.Errorf("chmod tasks sqlite: %w", err)
	}
	if err := miningcompat.CheckSchema(context.Background(), db, miningcompat.TaskSchema); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	if err := migrateTasksSchema(context.Background(), db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := miningcompat.MarkSchema(db, miningcompat.TaskSchema); err != nil {
		sqliteutil.UnregisterDB(db)
		_ = db.Close()
		return nil, err
	}
	if err := seedBuiltinsTx(context.Background(), db, now().Unix()); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("seed task libraries: %w", err)
	}
	if err := os.Chmod(dbPath, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = db.Close()
		return nil, fmt.Errorf("chmod tasks sqlite post-init: %w", err)
	}
	return &Store{db: db, now: now}, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	sqliteutil.UnregisterDB(s.db)
	return s.db.Close()
}

// PruneRetention bounds per-task run and revision history so long-running deployments
// do not accumulate unbounded telemetry. Loss evidence is financial history.
func (s *Store) PruneRetention(ctx context.Context, maxRunsPerTask, maxRevisionsPerTask int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var total int64
	if maxRunsPerTask > 0 {
		res, err := s.db.ExecContext(ctx, `
DELETE FROM task_runs
WHERE status NOT IN ('uncertain','pending_approval') AND id IN (
	SELECT id FROM (
		SELECT id, ROW_NUMBER() OVER (PARTITION BY task_id ORDER BY started_at DESC, id DESC) AS rn
		FROM task_runs WHERE trigger_source<>'pnl_settlement'
 ) WHERE rn > ?
) AND NOT EXISTS (SELECT 1 FROM task_signal_dedupe d WHERE d.task_id=task_runs.task_id AND d.node_id=? AND d.bar_time=1 AND d.signal_kind=task_runs.id)`, maxRunsPerTask, inboxNode)
		if err != nil {
			return total, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += n
		}
	}
	if maxRevisionsPerTask > 0 {
		res, err := s.db.ExecContext(ctx, `
DELETE FROM task_revisions
WHERE status NOT IN ('active', 'promoted') AND id IN (
	SELECT id FROM (
		SELECT id, ROW_NUMBER() OVER (PARTITION BY task_id ORDER BY version DESC, created_at DESC) AS rn
		FROM task_revisions
		WHERE status NOT IN ('active', 'promoted')
	) WHERE rn > ?
)`, maxRevisionsPerTask)
		if err != nil {
			return total, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += n
		}
	}
	return total, nil
}

func migrateTasksSchema(ctx context.Context, db *sql.DB) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS task_confirmation (id INTEGER PRIMARY KEY CHECK(id=1),mode TEXT NOT NULL CHECK(mode IN ('standard','strict')));
INSERT OR IGNORE INTO task_confirmation(id,mode) VALUES(1,'standard');
CREATE TABLE IF NOT EXISTS tasks (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  goal_domain TEXT NOT NULL,
  goal_objective TEXT NOT NULL DEFAULT '',
  schedule_kind TEXT NOT NULL,
  schedule_spec_json TEXT NOT NULL,
  exec_mode TEXT NOT NULL,
  approval_policy TEXT NOT NULL,
  execution_binding_json TEXT NOT NULL,
  attachments_json TEXT NOT NULL,
  constraints_json TEXT NOT NULL,
  status TEXT NOT NULL,
  tainted INTEGER NOT NULL DEFAULT 0,
  parent_task_id TEXT NOT NULL DEFAULT '',
  swarm_group_id TEXT NOT NULL DEFAULT '',
  template_id TEXT NOT NULL DEFAULT '',
  created_via TEXT NOT NULL DEFAULT 'ui',
  policy_hash TEXT NOT NULL,
  last_run_at INTEGER NOT NULL DEFAULT 0,
  next_run_at INTEGER NOT NULL DEFAULT 0,
  last_hybrid_at INTEGER NOT NULL DEFAULT 0,
  run_count INTEGER NOT NULL DEFAULT 0,
  error_count INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task_edges (
  id TEXT PRIMARY KEY,
  parent_task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  child_task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  condition TEXT NOT NULL,
  payload_map_json TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  UNIQUE(parent_task_id, child_task_id)
);

CREATE TABLE IF NOT EXISTS task_runs (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  parent_run_id TEXT NOT NULL DEFAULT '',
  trigger_source TEXT NOT NULL,
  exec_mode TEXT NOT NULL,
  status TEXT NOT NULL,
  tainted INTEGER NOT NULL DEFAULT 0,
  started_at INTEGER NOT NULL,
  finished_at INTEGER NOT NULL DEFAULT 0,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  tokens_in INTEGER NOT NULL DEFAULT 0,
  tokens_out INTEGER NOT NULL DEFAULT 0,
  cost_microusd INTEGER NOT NULL DEFAULT 0,
  pnl_microusd INTEGER NOT NULL DEFAULT 0,
  sat_earned_atoms INTEGER NOT NULL DEFAULT 0,
  signal_emitted INTEGER NOT NULL DEFAULT 0,
  threshold_hit INTEGER NOT NULL DEFAULT 0,
  action_taken TEXT NOT NULL DEFAULT '',
  decision_summary TEXT NOT NULL DEFAULT '',
  result_json TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_task_runs_task_started ON task_runs(task_id, started_at DESC);

CREATE TABLE IF NOT EXISTS task_logs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL DEFAULT '',
  seq INTEGER NOT NULL DEFAULT 0,
  ts INTEGER NOT NULL,
  level TEXT NOT NULL,
  stage TEXT NOT NULL,
  message TEXT NOT NULL,
  meta_json TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_task_logs_task_id ON task_logs(task_id, id DESC);

CREATE TABLE IF NOT EXISTS task_personas (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  role TEXT NOT NULL,
  goal_domains_json TEXT NOT NULL,
  system_prompt TEXT NOT NULL,
  risk_profile TEXT NOT NULL,
  builtin INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task_skills (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  goal_domain TEXT NOT NULL,
  instructions TEXT NOT NULL,
  allowed_tools_json TEXT NOT NULL,
  source TEXT NOT NULL DEFAULT 'user',
  sha256 TEXT NOT NULL,
  builtin INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task_templates (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  goal_domain TEXT NOT NULL,
  exec_mode TEXT NOT NULL,
  default_task_json TEXT NOT NULL,
  builtin INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS task_revisions (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  version INTEGER NOT NULL,
  status TEXT NOT NULL,
  proposed_by TEXT NOT NULL DEFAULT 'reflection',
  summary TEXT NOT NULL DEFAULT '',
  diff_json TEXT NOT NULL DEFAULT '{}',
  snapshot_json TEXT NOT NULL DEFAULT '{}',
  validation_kind TEXT NOT NULL DEFAULT '',
  validation_passed INTEGER NOT NULL DEFAULT 0,
  validation_summary TEXT NOT NULL DEFAULT '',
  validation_report_json TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  promoted_at INTEGER NOT NULL DEFAULT 0,
  rolled_back_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_task_revisions_task_ver ON task_revisions(task_id, version DESC);

CREATE TABLE IF NOT EXISTS task_reflections (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  revision_version INTEGER NOT NULL DEFAULT 1,
  runs_evaluated INTEGER NOT NULL DEFAULT 0,
  win_rate_pct REAL NOT NULL DEFAULT 0,
  net_pnl_microusd INTEGER NOT NULL DEFAULT 0,
  avg_slippage_bps REAL NOT NULL DEFAULT 0,
  diagnosis TEXT NOT NULL DEFAULT '',
  recommendation TEXT NOT NULL DEFAULT '',
  proposed_revision_id TEXT NOT NULL DEFAULT '',
  auto_promoted INTEGER NOT NULL DEFAULT 0,
  rolled_back INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_task_reflections_task_ts ON task_reflections(task_id, created_at DESC);

CREATE TABLE IF NOT EXISTS task_lessons (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  category TEXT NOT NULL DEFAULT 'risk',
  severity TEXT NOT NULL DEFAULT 'info',
  lesson TEXT NOT NULL,
  source_run_id TEXT NOT NULL DEFAULT '',
  revision_version INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_task_lessons_task_ts ON task_lessons(task_id, created_at DESC);

CREATE TABLE IF NOT EXISTS mining_groups (
 group_id TEXT PRIMARY KEY, plan_json TEXT NOT NULL, first_slot INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mining_group_members (
 task_id TEXT PRIMARY KEY, group_id TEXT NOT NULL REFERENCES mining_groups(group_id),
 policy_hash TEXT NOT NULL, elapsed INTEGER NOT NULL DEFAULT 0,
 pending_slot INTEGER NOT NULL DEFAULT 0, dispatch_ready INTEGER NOT NULL DEFAULT 0, failed_slot INTEGER NOT NULL DEFAULT 0,
 reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS mining_group_lookup ON mining_group_members(group_id);
CREATE TABLE IF NOT EXISTS mining_task_slots (
  task_id TEXT NOT NULL,
  cluster TEXT NOT NULL,
  last_slot INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (task_id, cluster)
);

CREATE TABLE IF NOT EXISTS pending_stop_notices (
  id TEXT PRIMARY KEY,
  reason TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS task_signal_dedupe (
  task_id TEXT NOT NULL,
  node_id TEXT NOT NULL,
  bar_time INTEGER NOT NULL,
  signal_kind TEXT NOT NULL,
  claimed_at INTEGER NOT NULL,
  PRIMARY KEY (task_id, node_id, bar_time, signal_kind)
);
CREATE INDEX IF NOT EXISTS idx_tasks_status_next_run ON tasks(status, next_run_at);
CREATE INDEX IF NOT EXISTS idx_task_signal_dedupe_ts ON task_signal_dedupe(claimed_at);`
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		return fmt.Errorf("migrate tasks sqlite: %w", err)
	}
	// Additive columns for existing SQLite databases created before Wave 12A.
	for _, stmt := range []string{
		`ALTER TABLE task_runs ADD COLUMN deployment_policy TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE tasks ADD COLUMN workflow_graph_json TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE tasks ADD COLUMN reflection_policy_json TEXT NOT NULL DEFAULT '{}'`,
		`ALTER TABLE tasks ADD COLUMN active_revision INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE task_runs ADD COLUMN outcome_kind TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE task_runs ADD COLUMN slippage_bps REAL NOT NULL DEFAULT 0`,
		`ALTER TABLE task_runs ADD COLUMN revision_version INTEGER NOT NULL DEFAULT 1`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return fmt.Errorf("add task column: %w", err)
		}
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE tasks ADD COLUMN mining_rounds INTEGER NOT NULL DEFAULT 0`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return fmt.Errorf("add mining progress: %w", err)
	}
	// A legacy active group has no approved schedule anchor. Keep its history
	// and require review instead of guessing a new spending window on upgrade.
	_, err := db.ExecContext(ctx, `UPDATE tasks SET status='paused',next_run_at=0,last_error='Review this legacy mining schedule before creating a replacement'
 WHERE goal_domain='mining' AND status='active' AND substr(swarm_group_id,1,5)='mine_' AND NOT EXISTS(SELECT 1 FROM mining_group_members WHERE task_id=tasks.id)`)
	return err
}

// CreateTask validates and persists a new task.
func (s *Store) CreateTask(ctx context.Context, in Task) (Task, error) {
	s.mu.Lock()
	mutated := false
	defer func() { s.finishMutation(mutated, "") }()
	if in.Constraints.HasMiningLimits() || in.Attachments.MiningPolicyHash != "" || strings.HasPrefix(in.SwarmGroupID, "mine_") {
		return Task{}, errors.New("use the reviewed mining group endpoint")
	}
	if in.ID == "" {
		in.ID = randomHexID("tsk_")
	}
	nowUnix := s.now().Unix()
	in.CreatedAt = nowUnix
	in.clearGrant()
	in.UpdatedAt = nowUnix
	if err := NormalizeAndValidate(&in); err != nil {
		return Task{}, err
	}
	if in.ParentTaskID != "" {
		parent, err := s.getTaskLocked(ctx, in.ParentTaskID)
		if err != nil {
			return Task{}, fmt.Errorf("parent task invalid: %w", err)
		}
		if err := CheckChildPrivilege(parent, in); err != nil {
			return Task{}, err
		}
		if parent.Tainted {
			in.Tainted = true
		}
		in.PolicyHash = ComputeTaskPolicyHash(in)
	}
	if in.Status == StatusActive {
		if in.GoalDomain != GoalMining {
			if strict, e := s.strictLocked(ctx); e != nil || strict {
				return Task{}, ErrReviewRequired
			}
		}
		if err := s.issueGrant(ctx, &in, nil); err != nil {
			return Task{}, err
		}
	}
	if in.Status == StatusActive && in.NextRunAt == 0 {
		in.NextRunAt = computeNextRunAt(in, nowUnix, true)
	}
	if err := s.pinResearchDraft(ctx, &in); err != nil {
		return Task{}, err
	}
	if err := s.checkMiningOverlapLocked(ctx, in); err != nil {
		return Task{}, err
	}
	if err := insertTask(ctx, s.db, in); err != nil {
		return Task{}, err
	}
	mutated = true
	return in, nil
}

type taskWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertTask(ctx context.Context, db taskWriter, t Task) error {
	schedB, _ := json.Marshal(t.ScheduleSpec)
	bindB, _ := json.Marshal(t.ExecutionBinding)
	attB, _ := json.Marshal(t.Attachments)
	conB, _ := json.Marshal(t.Constraints)
	refB, _ := json.Marshal(t.ReflectionPolicy)
	graphStr := ""
	if t.WorkflowGraph != nil {
		gb, _ := json.Marshal(t.WorkflowGraph)
		graphStr = string(gb)
	}
	if t.ActiveRevision <= 0 {
		t.ActiveRevision = 1
	}
	taintedInt := 0
	if t.Tainted {
		taintedInt = 1
	}
	_, err := db.ExecContext(ctx, `
INSERT INTO tasks (
  id, name, goal_domain, goal_objective, schedule_kind, schedule_spec_json,
  exec_mode, approval_policy, execution_binding_json, attachments_json, constraints_json,
  workflow_graph_json, reflection_policy_json, active_revision,
  status, tainted, parent_task_id, swarm_group_id, template_id, created_via, policy_hash,
  last_run_at, next_run_at, last_hybrid_at, run_count, error_count, last_error, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Name, string(t.GoalDomain), t.GoalObjective, string(t.ScheduleKind), string(schedB),
		string(t.ExecMode), string(t.ApprovalPolicy), string(bindB), string(attB), string(conB),
		graphStr, string(refB), t.ActiveRevision,
		string(t.Status), taintedInt, t.ParentTaskID, t.SwarmGroupID, t.TemplateID, t.CreatedVia, t.PolicyHash,
		t.LastRunAt, t.NextRunAt, t.LastHybridAt, t.RunCount, t.ErrorCount, t.LastError, t.CreatedAt, t.UpdatedAt)
	return err
}

func scanTaskRow(row interface{ Scan(dest ...any) error }) (Task, error) {
	var t Task
	var goalDomain, schedKind, schedJSON, execMode, appPol, bindJSON, attJSON, conJSON, graphJSON, refJSON, status string
	var taintedInt int
	if err := row.Scan(
		&t.ID, &t.Name, &goalDomain, &t.GoalObjective, &schedKind, &schedJSON,
		&execMode, &appPol, &bindJSON, &attJSON, &conJSON,
		&graphJSON, &refJSON, &t.ActiveRevision,
		&status, &taintedInt, &t.ParentTaskID, &t.SwarmGroupID, &t.TemplateID, &t.CreatedVia, &t.PolicyHash,
		&t.LastRunAt, &t.NextRunAt, &t.LastHybridAt, &t.RunCount, &t.ErrorCount, &t.LastError, &t.CreatedAt, &t.UpdatedAt, &t.MiningRounds,
	); err != nil {
		return Task{}, err
	}
	t.GoalDomain = GoalDomain(goalDomain)
	t.ScheduleKind = ScheduleKind(schedKind)
	t.ExecMode = ExecMode(execMode)
	t.ApprovalPolicy = ApprovalPolicy(appPol)
	t.Status = TaskStatus(status)
	t.Tainted = taintedInt != 0
	if t.ActiveRevision <= 0 {
		t.ActiveRevision = 1
	}
	_ = json.Unmarshal([]byte(schedJSON), &t.ScheduleSpec)
	_ = json.Unmarshal([]byte(bindJSON), &t.ExecutionBinding)
	_ = json.Unmarshal([]byte(attJSON), &t.Attachments)
	_ = json.Unmarshal([]byte(conJSON), &t.Constraints)
	if strings.TrimSpace(graphJSON) != "" {
		var wg WorkflowGraph
		if json.Unmarshal([]byte(graphJSON), &wg) == nil {
			t.WorkflowGraph = &wg
		}
	}
	if strings.TrimSpace(refJSON) != "" {
		_ = json.Unmarshal([]byte(refJSON), &t.ReflectionPolicy)
	}
	NormalizeReflectionPolicy(&t.ReflectionPolicy, t.GoalDomain)
	t.FinancialReview = t.FinancialDeployment()
	return t, nil
}

const taskSelectCols = `id, name, goal_domain, goal_objective, schedule_kind, schedule_spec_json,
  exec_mode, approval_policy, execution_binding_json, attachments_json, constraints_json,
  workflow_graph_json, reflection_policy_json, active_revision,
  status, tainted, parent_task_id, swarm_group_id, template_id, created_via, policy_hash,
  last_run_at, next_run_at, last_hybrid_at, run_count, error_count, last_error, created_at, updated_at, mining_rounds`

// List readers share their scanners between single queries and report transactions.
type taskQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// ErrTaskNotFound preserves the existing missing-row sentinel for single-task lookups.
var ErrTaskNotFound = sql.ErrNoRows

const taskByID = `SELECT ` + taskSelectCols + ` FROM tasks WHERE id=?`

func (s *Store) getTaskLocked(ctx context.Context, id string) (Task, error) {
	row := s.db.QueryRowContext(ctx, taskByID, id)
	return scanTaskRow(row)
}

// GetTask loads one task by ID.
func (s *Store) GetTask(ctx context.Context, id string) (Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getTaskLocked(ctx, id)
}

// ActiveMiningTasks inventories all running mining work for wallet exits.
// The UI's recent-task window can omit long-lived tasks.
func (s *Store) ActiveMiningTasks(ctx context.Context) ([]Task, error) {
	return s.listMatchingTasks(ctx, TaskFilter{GoalDomain: GoalMining, Status: StatusActive})
}

// Scheduler and event admission must see every active deployment, even
// when newer tasks have pushed it out of the dashboard window.
func (s *Store) scheduledTasks(ctx context.Context) ([]Task, error) {
	return s.listMatchingTasks(ctx, TaskFilter{Status: StatusActive})
}

// ListTasks applies the dashboard limit after filtering. Wallet exits need all matches.
func (s *Store) ListTasks(ctx context.Context, f TaskFilter) ([]Task, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 200
	}
	return s.listMatchingTasks(ctx, f)
}

func (s *Store) listMatchingTasks(ctx context.Context, f TaskFilter) ([]Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query := "SELECT " + taskSelectCols + " FROM tasks WHERE 1=1"
	var args []any
	if f.GoalDomain != "" {
		query += " AND goal_domain=?"
		args = append(args, f.GoalDomain)
	}
	if f.Status != "" {
		query += " AND status=?"
		args = append(args, f.Status)
	}
	query += " ORDER BY updated_at DESC, created_at DESC, id"
	if f.Limit > 0 && strings.TrimSpace(f.Query) == "" {
		query += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Task, 0)
	q := strings.ToLower(strings.TrimSpace(f.Query))
	for rows.Next() {
		t, err := scanTaskRow(rows)
		if err != nil {
			return nil, err
		}
		if q != "" {
			hay := strings.ToLower(t.Name + " " + t.GoalObjective + " " + t.ID + " " + string(t.GoalDomain))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, t)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out, rows.Err()
}

// UpdateTask updates mutable definition fields and recomputes PolicyHash.
func (s *Store) UpdateTask(ctx context.Context, in Task) (Task, error) {
	return s.updateTask(ctx, in, "")
}

func (s *Store) updateTask(ctx context.Context, in Task, expected TaskStatus) (Task, error) {
	s.mu.Lock()
	delete(s.permits, in.ID)
	mutated := false
	defer func() { s.finishMutation(mutated, "") }()
	cur, err := s.getTaskLocked(ctx, in.ID)
	if err != nil {
		return Task{}, err
	}
	if expected != "" && expected != cur.Status || cur.GoalDomain != GoalMining && in.PolicyHash != "" && in.PolicyHash != cur.PolicyHash {
		return Task{}, errors.New("task grant changed, reload before editing")
	}
	if cur.Attachments.MiningPolicyHash != "" || in.Attachments.MiningPolicyHash != "" || in.Constraints.HasMiningLimits() || strings.HasPrefix(in.SwarmGroupID, "mine_") {
		return Task{}, errors.New("grouped mining plans are immutable; pause or stop this wallet and create a reviewed replacement")
	}
	if cur.GoalDomain != in.GoalDomain {
		return Task{}, errors.New("cannot change deployment domain")
	}
	if in.GoalDomain != GoalMining && in.Status == StatusActive && cur.Status != StatusActive {
		return Task{}, errors.New("activate the reviewed task separately")
	}
	in.Attachments.GrantID = cur.Attachments.GrantID
	in.Attachments.ScriptDigests = cur.Attachments.ScriptDigests
	in.CreatedAt = cur.CreatedAt
	in.CreatedVia = cur.CreatedVia
	if in.Status == "" {
		in.Status = cur.Status
	}
	if in.ParentTaskID == "" {
		in.ParentTaskID = cur.ParentTaskID
	}
	if in.SwarmGroupID == "" {
		in.SwarmGroupID = cur.SwarmGroupID
	}
	if in.TemplateID == "" {
		in.TemplateID = cur.TemplateID
	}
	in.RunCount = cur.RunCount
	in.ErrorCount = cur.ErrorCount
	in.LastRunAt = cur.LastRunAt
	in.LastHybridAt = cur.LastHybridAt
	if in.ActiveRevision > 0 && in.ActiveRevision != cur.ActiveRevision {
		return Task{}, errors.New("task revision changed, reload before editing")
	}
	in.ActiveRevision = cur.ActiveRevision
	if in.WorkflowGraph == nil {
		in.WorkflowGraph = cur.WorkflowGraph
	}
	in.UpdatedAt = s.now().Unix()
	if cur.Tainted {
		in.Tainted = true
	}
	if err := NormalizeAndValidate(&in); err != nil {
		return Task{}, err
	}
	if in.GoalDomain != GoalMining && in.PolicyHash != ComputeTaskPolicyHash(cur) {
		in.ActiveRevision++
		in.clearGrant()
		in.PolicyHash = ComputeTaskPolicyHash(in)
		if in.Status == StatusActive {
			in.Status = StatusDraft
			in.NextRunAt = 0
		}
	}
	if in.Imported() && in.Status == StatusActive {
		return Task{}, errors.New("import requires a reviewed Paper run")
	}
	if err := s.pinResearchDraft(ctx, &in); err != nil {
		return Task{}, err
	}
	if err := s.checkMiningOverlapLocked(ctx, in); err != nil {
		return Task{}, err
	}
	if in.Status == StatusActive && in.NextRunAt == 0 {
		in.NextRunAt = computeNextRunAt(in, in.UpdatedAt, true)
	}
	if in.ParentTaskID != "" {
		parent, pErr := s.getTaskLocked(ctx, in.ParentTaskID)
		if pErr != nil {
			return Task{}, fmt.Errorf("parent task invalid: %w", pErr)
		}
		if err := CheckChildPrivilege(parent, in); err != nil {
			return Task{}, err
		}
	}
	schedB, _ := json.Marshal(in.ScheduleSpec)
	bindB, _ := json.Marshal(in.ExecutionBinding)
	attB, _ := json.Marshal(in.Attachments)
	conB, _ := json.Marshal(in.Constraints)
	refB, _ := json.Marshal(in.ReflectionPolicy)
	graphStr := ""
	if in.WorkflowGraph != nil {
		gb, _ := json.Marshal(in.WorkflowGraph)
		graphStr = string(gb)
	}
	taintedInt := 0
	if in.Tainted {
		taintedInt = 1
	}
	_, err = s.db.ExecContext(ctx, `
UPDATE tasks SET
  name=?, goal_domain=?, goal_objective=?, schedule_kind=?, schedule_spec_json=?,
  exec_mode=?, approval_policy=?, execution_binding_json=?, attachments_json=?, constraints_json=?,
  workflow_graph_json=?, reflection_policy_json=?, active_revision=?,
  status=?, tainted=?, parent_task_id=?, swarm_group_id=?, template_id=?, policy_hash=?,
  next_run_at=?, last_error=?, updated_at=?
WHERE id=?`,
		in.Name, string(in.GoalDomain), in.GoalObjective, string(in.ScheduleKind), string(schedB),
		string(in.ExecMode), string(in.ApprovalPolicy), string(bindB), string(attB), string(conB),
		graphStr, string(refB), in.ActiveRevision,
		string(in.Status), taintedInt, in.ParentTaskID, in.SwarmGroupID, in.TemplateID, in.PolicyHash,
		in.NextRunAt, in.LastError, in.UpdatedAt, in.ID)
	if err == nil {
		mutated = true
	}
	return in, err
}

// SetTaskStatus transitions a task status cleanly and updates next_run_at.
func (s *Store) SetTaskStatus(ctx context.Context, id string, status TaskStatus, lastErr string) (Task, error) {
	return s.setTaskStatus(ctx, id, status, lastErr, nil)
}
func (s *Store) setTaskStatus(ctx context.Context, id string, status TaskStatus, lastErr string, reviewed *Control) (Task, error) {
	s.mu.Lock()
	mutated := false
	defer func() { s.finishMutation(mutated, "") }()
	t, err := s.getTaskLocked(ctx, id)
	if err != nil {
		return Task{}, err
	}
	nowUnix := s.now().Unix()
	if status == StatusActive {
		if t.GoalDomain != GoalMining {
			strict, e := s.strictLocked(ctx)
			if e != nil {
				return Task{}, e
			}
			if strict && (reviewed == nil || !reviewed.ownerPanel || reviewed.quickSession != "") {
				return Task{}, ErrReviewRequired
			}
			if reviewed != nil && reviewed.quickSession != "" && !s.quickAllowed(t, *reviewed) {
				return Task{}, ErrReviewRequired
			}
		}
		if t.ResearchGraph() && (reviewed == nil || !reviewed.ownerPanel || t.Status == StatusActive) {
			return Task{}, errors.New("pause and review research before activation")
		}
		if reviewed != nil && reviewed.paperStrategy && (t.FinancialDeployment() || !s.quickAllowed(t, *reviewed) || t.CreatedVia != "trade" || t.Attachments.StrategyID != t.ID || t.WorkflowGraph != nil || t.GoalDomain != GoalTrading) {
			return Task{}, ErrReviewRequired
		}
		if reviewed != nil && !reviewed.ownerPanel && !reviewed.paperStrategy && (t.HasLiveWalletBinding() || t.NeedsOwnerStepUpToActivate()) {
			return Task{}, errors.New("activation requires owner step-up in the Tasks panel")
		}

		if t.Imported() {
			return Task{}, errors.New("import requires a reviewed Paper run")
		}
		if err := t.validateExecutionTarget(); err != nil {
			return Task{}, err
		}
	}
	if t.Constraints.HasMiningLimits() && (status == StatusActive || status == StatusPaused) {
		if t.MiningLimitReached() || t.Status == StatusCompleted || t.Status == StatusStopped || t.Status == StatusKilled {
			return Task{}, errors.New("mining task has ended")
		}
		if status == StatusActive {
			group, err := s.MiningGroupProgress(ctx, t.SwarmGroupID)
			if err != nil {
				return Task{}, err
			}
			if member, ok := group[id]; !ok || member.Failed != 0 || member.MemberPending != 0 {
				return Task{}, errors.New("review the outstanding mining receipt before starting another task")
			}
		}
	}
	previousGrant := t.Attachments.GrantID
	if status == StatusActive && (t.Status != StatusActive || t.Attachments.GrantID == "") {
		if err := s.issueGrant(ctx, &t, reviewed); err != nil {
			return Task{}, err
		}
	}
	if reviewed != nil {
		snapshot := t
		snapshot.Attachments.GrantID = previousGrant
		if reviewed.Status != t.Status || reviewed.Policy == "" || reviewed.Policy != ComputeTaskPolicyHash(snapshot) {
			return Task{}, errors.New("task changed, request fresh activation review")
		}
	}
	t.Status = status
	if err := s.checkMiningOverlapLocked(ctx, t); err != nil {
		return Task{}, err
	}
	t.UpdatedAt = nowUnix
	t.LastError = strings.TrimSpace(lastErr)
	if status == StatusActive {
		t.NextRunAt = computeNextRunAt(t, nowUnix, true)
		if t.ScheduleSpec.WaitFirstInterval && t.Constraints.ExpiresAt > 0 && t.NextRunAt >= t.Constraints.ExpiresAt {
			return Task{}, errors.New("first run must be before expiry")
		}
	} else {
		t.NextRunAt = 0
	}
	att, err := json.Marshal(t.Attachments)
	if err != nil {
		return Task{}, err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE tasks SET status=?, next_run_at=?, last_error=?, updated_at=?,attachments_json=?,policy_hash=? WHERE id=?`, string(t.Status), t.NextRunAt, t.LastError, t.UpdatedAt, string(att), t.PolicyHash, t.ID)
	if err == nil {
		delete(s.permits, id)
		mutated = true
	}
	return t, err
}

// killAllTasks marks all active/paused tasks as killed in SQLite.
func (s *Store) killAllTasks(ctx context.Context, reason, actor, incident string) ([]string, error) {
	s.mu.Lock()
	// Drafts are outside the status update. Revoke their one-start permissions
	// even if persisting the stop fails.
	clear(s.permits)
	mutated := false
	defer func() { s.finishMutation(mutated, "") }()
	nowUnix := s.now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "UPDATE tasks SET status=?, next_run_at=0, last_error=?, updated_at=? WHERE status IN ('active','paused') RETURNING id", string(StatusKilled), strings.TrimSpace(fmt.Sprintf("%s (%s)", reason, actor)), nowUnix)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A failed inbox enqueue must never undo an emergency stop.
	_, err = tx.ExecContext(ctx, "INSERT INTO pending_stop_notices(id,reason,created_at) VALUES(?,?,?)", incident, reason, nowUnix)
	if commitErr := tx.Commit(); commitErr != nil {
		return nil, commitErr
	}
	mutated = true
	if err != nil {
		return ids, fmt.Errorf("tasks stopped but alert could not be queued: %w", err)
	}
	return ids, err
}

// DeleteTask removes a task and cascading edges/runs/logs.
func (s *Store) DeleteTask(ctx context.Context, id string) error {
	s.mu.Lock()
	delete(s.permits, id)
	mutated := false
	deletedID := ""
	defer func() { s.finishMutation(mutated, deletedID) }()
	var retained bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM mining_group_members WHERE task_id=?)", id).Scan(&retained); err != nil {
		return err
	}
	if retained {
		return errors.New("stop the mining task instead; its group retains the budget and receipt history")
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM tasks WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM mining_task_slots WHERE task_id=?`, id)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM task_signal_dedupe WHERE task_id=?`, id)
	mutated = true
	deletedID = id
	return nil
}

// AddEdge validates DAG acyclicity, depth <= 6, fan-out <= 8, and privilege non-escalation before saving.
func (s *Store) AddEdge(ctx context.Context, edge TaskEdge) (TaskEdge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if edge.ParentTaskID == "" || edge.ChildTaskID == "" {
		return TaskEdge{}, errors.New("parentTaskId and childTaskId are required")
	}
	if edge.ParentTaskID == edge.ChildTaskID {
		return TaskEdge{}, errors.New("task cannot link to itself")
	}
	if edge.Condition == "" {
		edge.Condition = EdgeOnSuccess
	}
	if !ValidEdgeCondition(edge.Condition) {
		return TaskEdge{}, fmt.Errorf("invalid edge condition %q", edge.Condition)
	}
	parent, err := s.getTaskLocked(ctx, edge.ParentTaskID)
	if err != nil {
		return TaskEdge{}, fmt.Errorf("parent task not found: %w", err)
	}
	child, err := s.getTaskLocked(ctx, edge.ChildTaskID)
	if err != nil {
		return TaskEdge{}, fmt.Errorf("child task not found: %w", err)
	}
	if err := CheckChildPrivilege(parent, child); err != nil {
		return TaskEdge{}, err
	}
	edges, err := listEdges(ctx, s.db, "")
	if err != nil {
		return TaskEdge{}, err
	}
	childrenMap := map[string][]string{}
	parentsMap := map[string][]string{}
	for _, e := range edges {
		childrenMap[e.ParentTaskID] = append(childrenMap[e.ParentTaskID], e.ChildTaskID)
		parentsMap[e.ChildTaskID] = append(parentsMap[e.ChildTaskID], e.ParentTaskID)
	}
	if len(childrenMap[edge.ParentTaskID]) >= MaxDAGFanOut {
		return TaskEdge{}, fmt.Errorf("parent task fan-out exceeds max %d", MaxDAGFanOut)
	}
	// Cycle detection: BFS from ChildTaskID must never reach ParentTaskID.
	if reachesNode(childrenMap, edge.ChildTaskID, edge.ParentTaskID) {
		return TaskEdge{}, errors.New("cycle detected in task DAG")
	}
	// Depth bound: longest path through this edge must not exceed MaxDAGDepth edges/nodes.
	ancDepth := maxDepthBFS(parentsMap, edge.ParentTaskID)
	descDepth := maxDepthBFS(childrenMap, edge.ChildTaskID)
	if ancDepth+1+descDepth > MaxDAGDepth {
		return TaskEdge{}, fmt.Errorf("task DAG chain depth exceeds max %d", MaxDAGDepth)
	}
	if edge.ID == "" {
		edge.ID = randomHexID("edg_")
	}
	edge.CreatedAt = s.now().Unix()
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO task_edges (id, parent_task_id, child_task_id, condition, payload_map_json, created_at)
VALUES (?, ?, ?, ?, ?, ?)`,
		edge.ID, edge.ParentTaskID, edge.ChildTaskID, string(edge.Condition), edge.PayloadMapJSON, edge.CreatedAt); err != nil {
		return TaskEdge{}, err
	}
	if parent.Tainted && !child.Tainted {
		_, _ = s.db.ExecContext(ctx, `UPDATE tasks SET tainted=1 WHERE id=?`, child.ID)
	}
	return edge, nil
}

func reachesNode(adj map[string][]string, start, target string) bool {
	seen := map[string]bool{start: true}
	q := []string{start}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if cur == target {
			return true
		}
		for _, nxt := range adj[cur] {
			if !seen[nxt] {
				seen[nxt] = true
				q = append(q, nxt)
			}
		}
	}
	return false
}

func maxDepthBFS(adj map[string][]string, start string) int {
	type item struct {
		id    string
		depth int
	}
	best := 0
	seen := map[string]int{start: 0}
	q := []item{{id: start, depth: 0}}
	for len(q) > 0 {
		cur := q[0]
		q = q[1:]
		if cur.depth > best {
			best = cur.depth
		}
		if best >= MaxDAGDepth+2 {
			return best
		}
		for _, nxt := range adj[cur.id] {
			nd := cur.depth + 1
			if prev, ok := seen[nxt]; !ok || nd > prev {
				seen[nxt] = nd
				q = append(q, item{id: nxt, depth: nd})
			}
		}
	}
	return best
}

// ListEdges returns edges where taskID is either parent or child (or all edges if taskID is empty).
func (s *Store) ListEdges(ctx context.Context, taskID string) ([]TaskEdge, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return listEdges(ctx, s.db, taskID)
}

func listEdges(ctx context.Context, q taskQuery, taskID string) ([]TaskEdge, error) {
	query := `SELECT id, parent_task_id, child_task_id, condition, payload_map_json, created_at FROM task_edges`
	var args []any
	var out []TaskEdge
	if strings.TrimSpace(taskID) != "" {
		query += " WHERE parent_task_id=? OR child_task_id=?"
		args = []any{taskID, taskID}
		out = []TaskEdge{}
	}
	rows, err := q.QueryContext(ctx, query+" ORDER BY created_at ASC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e TaskEdge
		var cond string
		if err := rows.Scan(&e.ID, &e.ParentTaskID, &e.ChildTaskID, &cond, &e.PayloadMapJSON, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Condition = EdgeCondition(cond)
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteEdge accepts either endpoint shown by ListEdges, never an unrelated task.
func (s *Store) DeleteEdge(ctx context.Context, taskID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM task_edges WHERE id=? AND (parent_task_id=? OR child_task_id=?)`, id, taskID, taskID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

var errRunReplaced = errors.New("deployment changed during run")

func (t Task) runLimitReached() bool {
	return t.ScheduleKind == ScheduleOnce && t.RunCount > 0 || t.Constraints.MaxRuns > 0 && t.RunCount >= t.Constraints.MaxRuns
}

// RecordRun persists a run record and updates task counters / next_run_at atomically.
func (s *Store) RecordRun(ctx context.Context, run TaskRun, updatedHybridAt int64) (Task, error) {
	return s.recordRun(ctx, run, updatedHybridAt, false, nil)
}
func (s *Store) recordRun(ctx context.Context, run TaskRun, updatedHybridAt int64, admitted bool, original *Task, logs ...*TaskLog) (Task, error) {
	s.mu.Lock()
	mutated := false
	t, err := s.getTaskLocked(ctx, run.TaskID)
	// Use the locked row, not a potentially stale pre-run snapshot.
	defer func() { s.finishChange(mutated, "", t.Status == StatusDraft) }()
	if err != nil {
		return Task{}, err
	}
	discarded := original != nil && original.ResearchGraph() && admitted && (t.Status != StatusActive || t.PolicyHash != original.PolicyHash || s.checkResearchGrant(t) != nil)
	if discarded {
		run.Status, run.ResultJSON, run.DecisionSummary, run.Error = "failed", "", "", "research grant no longer valid"
	}
	if run.ID == "" {
		run.ID = randomHexID("run_")
	}
	taintedInt, sigInt, thrInt := 0, 0, 0
	if run.Tainted {
		taintedInt = 1
	}
	if run.SignalEmitted {
		sigInt = 1
	}
	if run.ThresholdHit {
		thrInt = 1
	}
	if run.RevisionVersion <= 0 {
		run.RevisionVersion = t.ActiveRevision
		if run.RevisionVersion <= 0 {
			run.RevisionVersion = 1
		}
	}
	if run.OutcomeKind == "" {
		switch {
		case run.Status == "failed":
			run.OutcomeKind = "error"
		case run.PnLMicroUSD > 0 || run.SatEarnedAtoms > 0:
			run.OutcomeKind = "win"
		case run.PnLMicroUSD < 0:
			run.OutcomeKind = "loss"
		default:
			run.OutcomeKind = "neutral"
		}
	}
	// Commit the run, task counters and pending inbox identity together.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	if admitted {
		result, err := tx.ExecContext(ctx, `DELETE FROM task_runs WHERE id=? AND task_id=? AND status='uncertain' AND action_taken IN ('fill_admitted','schedule_admitted','paper_admitted','paper_routing') AND trigger_source=?`, run.ID, t.ID, run.TriggerSource)
		if err != nil {
			return Task{}, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return Task{}, errors.New("missing trigger admission")
		}
	}
	policy := t.PolicyHash
	if original != nil {
		policy = original.PolicyHash
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO task_runs (
  id, task_id, parent_run_id, trigger_source, exec_mode, status, tainted,
  started_at, finished_at, duration_ms, tokens_in, tokens_out, cost_microusd,
  pnl_microusd, sat_earned_atoms, outcome_kind, slippage_bps, revision_version,
  signal_emitted, threshold_hit, action_taken, decision_summary, result_json, error,deployment_policy
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.TaskID, run.ParentRunID, run.TriggerSource, string(run.ExecMode), run.Status, taintedInt,
		run.StartedAt, run.FinishedAt, run.DurationMs, run.TokensIn, run.TokensOut, run.CostMicroUSD,
		run.PnLMicroUSD, run.SatEarnedAtoms, run.OutcomeKind, run.SlippageBps, run.RevisionVersion,
		sigInt, thrInt, run.ActionTaken, run.DecisionSummary, run.ResultJSON, run.Error, policy); err != nil {
		return Task{}, err
	}
	// Keep the original receipt, but never charge counters or route a notice
	// through a different deployment's bindings.
	if original != nil && original.GoalDomain != GoalMining && (t.Status != original.Status || ComputeTaskPolicyHash(t) != ComputeTaskPolicyHash(*original)) {
		if err := tx.Commit(); err != nil {
			return Task{}, err
		}
		mutated = true
		return t, errRunReplaced
	}
	previousErrors, previousMessage := t.ErrorCount, t.LastError
	t.RunCount++
	t.LastRunAt = run.FinishedAt
	if t.LastRunAt == 0 {
		t.LastRunAt = run.StartedAt
	}
	if updatedHybridAt > 0 {
		t.LastHybridAt = updatedHybridAt
	}
	if t.Constraints.HasMiningLimits() && t.Status != StatusActive {
		// A late scheduler result cannot erase a stop, skip or failure reason.
	} else if run.Status == "failed" {
		t.ErrorCount++
		t.LastError = run.Error
	} else {
		t.LastError = ""
	}
	previousStatus, previousNext := t.Status, t.NextRunAt
	if t.Status == StatusActive {
		if t.ResearchGraph() && run.Status != "completed" {
			t.Status = StatusPaused
			t.NextRunAt = 0
			if t.LastError == "" {
				t.LastError = "Review the research result before resuming"
			}
		} else if t.runLimitReached() {
			if run.Status != "pending_approval" || t.GoalDomain == GoalMining {
				t.Status = StatusCompleted
			}
			t.NextRunAt = 0
		} else {
			t.NextRunAt = computeNextRunAt(t, s.now().Unix(), false)
			// A late activation runs a read-only check before the first
			// eligible slot. Avoid sleeping through it on long schedules.
			if t.Constraints.HasMiningLimits() && t.ScheduleKind == ScheduleInterval && (run.ActionTaken == "mining_window_closed" || run.ActionTaken == "mining_off_schedule") {
				t.NextRunAt = min(t.NextRunAt, s.now().Unix()+60)
			}
		}
	}
	t.UpdatedAt = s.now().Unix()
	// Naming unchanged schedule columns still dirties the scheduler index in SQLite.
	update := "UPDATE tasks SET last_run_at=?, run_count=?, updated_at=?"
	args := []any{t.LastRunAt, t.RunCount, t.UpdatedAt}
	if updatedHybridAt > 0 {
		update += ", last_hybrid_at=?"
		args = append(args, updatedHybridAt)
	}
	if t.ErrorCount != previousErrors || t.LastError != previousMessage {
		update += ", error_count=?, last_error=?"
		args = append(args, t.ErrorCount, t.LastError)
	}
	if t.Status != previousStatus || t.NextRunAt != previousNext {
		update += ", status=?, next_run_at=?"
		args = append(args, string(t.Status), t.NextRunAt)
	}
	if _, err := tx.ExecContext(ctx, update+" WHERE id=?", append(args, t.ID)...); err != nil {
		return Task{}, err
	}
	// Only a muted routine draft can omit the inbox marker and its later
	// deletion. The receipt and both log entries still commit together.
	muted := run.Status == "completed" && t.manualObservation(run.TriggerSource) &&
		s.routineRunsMuted != nil && s.routineRunsMuted()
	if !muted {
		if _, err = tx.ExecContext(ctx, "INSERT INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at) VALUES(?,?,1,?,?)", t.ID, inboxNode, run.ID, s.now().Unix()); err != nil {
			return Task{}, err
		}
	}
	// Keep result telemetry visible with its receipt. A missing log must
	// never discard the outcome of an operation that already ran.
	if !discarded && len(logs) != 0 {
		var newest int64
		for _, entry := range logs {
			if entry != nil {
				*entry, _ = s.insertLog(ctx, tx, *entry)
				newest = max(newest, entry.ID)
			}
		}
		pruneLogs(ctx, tx, run.TaskID, newest)
	}
	if err = tx.Commit(); err != nil {
		return Task{}, err
	}
	mutated = true
	if discarded {
		return t, errRunReplaced
	}
	return t, nil
}

// A typical receipt adds 7–10 frames. Try a passive checkpoint around
// half the default 1000-frame threshold, after FULL commit. The counter
// permits only one tracked attempt. SQLite still handles busy or missed runs.
func (e *Engine) checkpointReceipts() {
	if e.receiptsSinceCheckpoint.Add(1) == 64 && !e.spawnTracked(func(ctx context.Context) {
		defer e.receiptsSinceCheckpoint.Store(0)
		_ = sqliteutil.Maintain(ctx, e.store.db, "", sqliteutil.MaintainOptions{})
	}) {
		e.receiptsSinceCheckpoint.Store(0)
	}
}

// Pending notices use the existing per-task identity table. Never infer
// completion from missing events or re-send a historical task to its runner.
const inboxNode = "@core:pending-inbox"

// DeliverNotices treats a live event only as an identity hint. A nil hint
// drains committed pages after attachment or loss. Never acknowledge failed delivery.
func (e *Engine) DeliverNotices(ctx context.Context, hint *TaskEvent, deliver func(context.Context, TaskEvent, bool) error) error {
	if hint == nil || hint.Event == TasksKilled {
		// Stops are independent of task lifetime, including when no task was active.
		for {
			var ev TaskEvent
			ev.Event = TasksKilled
			e.store.mu.RLock()
			err := e.store.db.QueryRowContext(ctx, "SELECT id,reason,created_at FROM pending_stop_notices ORDER BY rowid LIMIT 1").Scan(&ev.StopID, &ev.Reason, &ev.Timestamp)
			e.store.mu.RUnlock()
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			if err := deliver(ctx, ev, hint == nil); err != nil {
				return err
			}
			e.store.mu.Lock()
			_, err = e.store.db.ExecContext(ctx, "DELETE FROM pending_stop_notices WHERE id=?", ev.StopID)
			e.store.mu.Unlock()
			if err != nil {
				return err
			}
		}
		if hint != nil {
			return nil
		}
	}
	var taskID, runID string
	if hint != nil {
		if hint.Event != RunCompleted || hint.Run == nil || hint.TaskID == "" || hint.Run.ID == "" || hint.Run.TaskID != hint.TaskID {
			return nil
		}
		taskID, runID = hint.TaskID, hint.Run.ID
	}
	for ctx.Err() == nil {
		page, err := e.store.pendingNotices(ctx, taskID, runID)
		if err != nil {
			return err
		}
		for _, ev := range page {
			id := ev.Run.ID
			if err := deliver(ctx, ev, hint == nil); err != nil {
				return err
			}
			if err := e.store.acknowledgeNotice(ctx, ev.TaskID, id); err != nil {
				return err
			}
		}
		if hint != nil || len(page) < noticePageSize {
			return nil
		}
	}
	return ctx.Err()
}

const noticePageSize = 64

func (s *Store) pendingNotices(ctx context.Context, taskID, runID string) ([]TaskEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query := `
 SELECT t.id,t.name,t.goal_domain,r.id,r.status,r.finished_at,r.revision_version,r.decision_summary,r.error,r.threshold_hit,(r.tainted OR t.tainted)
 FROM task_signal_dedupe d JOIN task_runs r ON r.id=d.signal_kind AND r.task_id=d.task_id
 JOIN tasks t ON t.id=r.task_id
 WHERE d.node_id=? AND d.bar_time=1`
	args := []any{inboxNode}
	if taskID != "" {
		query += " AND d.task_id=? AND d.signal_kind=?"
		args = append(args, taskID, runID)
	}
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY d.claimed_at,r.rowid LIMIT ?", append(args, noticePageSize)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []TaskEvent
	for rows.Next() {
		var t Task
		var r TaskRun
		if err := rows.Scan(&t.ID, &t.Name, &t.GoalDomain, &r.ID, &r.Status, &r.FinishedAt, &r.RevisionVersion, &r.DecisionSummary, &r.Error, &r.ThresholdHit, &r.Tainted); err != nil {
			return nil, err
		}
		t.Tainted = r.Tainted
		r.TaskID = t.ID
		result = append(result, TaskEvent{Event: RunCompleted, TaskID: t.ID, Task: &t, Run: &r, Timestamp: r.FinishedAt})
	}
	return result, rows.Err()
}

// RunNoticeChannels resolves a committed run against its still-current task.
// Neither event payloads nor later revisions may grant delivery rights.
func (s *Store) RunNoticeChannels(ctx context.Context, runID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var id, policy string
	err := s.db.QueryRowContext(ctx, `SELECT r.task_id,r.deployment_policy FROM task_runs r JOIN tasks t ON t.id=r.task_id WHERE r.id=? AND r.tainted=0 AND r.revision_version=t.active_revision`, runID).Scan(&id, &policy)
	if err != nil {
		return nil
	}
	t, err := s.getTaskLocked(ctx, id)
	if err != nil || t.Tainted || t.Imported() {
		return nil
	}
	if t.GoalDomain != GoalMining && (policy == "" || t.PolicyHash != policy || t.Attachments.GrantID == "" || t.expired(s.now().Unix()) || t.Status != StatusActive && t.Status != StatusCompleted) {
		return nil
	}
	return t.ExecutionBinding.NotificationChannels
}

// acknowledgeNotice is called only after inbox persistence or preference suppression.
func (s *Store) acknowledgeNotice(ctx context.Context, taskID, runID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, "DELETE FROM task_signal_dedupe WHERE task_id=? AND node_id=? AND bar_time=1 AND signal_kind=?", taskID, inboxNode, runID)
	return err
}

// ListRecentPulses returns recent runs across tasks paired with task metadata for Live Pulses UI.
func (s *Store) ListRecentPulses(ctx context.Context, goal string, limit int) ([]TaskPulse, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := `
SELECT r.id, r.task_id, r.parent_run_id, r.trigger_source, r.exec_mode, r.status, r.tainted,
  r.started_at, r.finished_at, r.duration_ms, r.tokens_in, r.tokens_out, r.cost_microusd,
  r.pnl_microusd, r.sat_earned_atoms, r.outcome_kind, r.slippage_bps, r.revision_version,
  r.signal_emitted, r.threshold_hit, r.action_taken, r.decision_summary, r.result_json, r.error,
  t.name, t.status, t.goal_domain, t.execution_binding_json, t.next_run_at
FROM task_runs r
JOIN tasks t ON t.id = r.task_id`
	args := make([]any, 0, 2)
	if strings.TrimSpace(goal) != "" {
		q += ` WHERE t.goal_domain = ?`
		args = append(args, strings.TrimSpace(goal))
	}
	q += ` ORDER BY r.started_at DESC, r.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskPulse, 0)
	for rows.Next() {
		var p TaskPulse
		var em, tStatus, gDomain, bindJSON string
		var taintedInt, sigInt, thrInt int
		if err := rows.Scan(
			&p.Run.ID, &p.Run.TaskID, &p.Run.ParentRunID, &p.Run.TriggerSource, &em, &p.Run.Status, &taintedInt,
			&p.Run.StartedAt, &p.Run.FinishedAt, &p.Run.DurationMs, &p.Run.TokensIn, &p.Run.TokensOut, &p.Run.CostMicroUSD,
			&p.Run.PnLMicroUSD, &p.Run.SatEarnedAtoms, &p.Run.OutcomeKind, &p.Run.SlippageBps, &p.Run.RevisionVersion,
			&sigInt, &thrInt, &p.Run.ActionTaken, &p.Run.DecisionSummary, &p.Run.ResultJSON, &p.Run.Error,
			&p.TaskName, &tStatus, &gDomain, &bindJSON, &p.NextRunAt,
		); err != nil {
			return nil, err
		}
		p.Run.ExecMode = ExecMode(em)
		p.Run.Tainted = taintedInt != 0
		p.Run.SignalEmitted = sigInt != 0
		p.Run.ThresholdHit = thrInt != 0
		p.TaskStatus = TaskStatus(tStatus)
		p.GoalDomain = GoalDomain(gDomain)
		var binding ExecutionBinding
		if strings.TrimSpace(bindJSON) != "" && json.Unmarshal([]byte(bindJSON), &binding) == nil {
			p.Venue = binding.Venue
			p.Symbol = binding.Symbol
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// A chat decision authorizes only the waiting node of this run. Committing
// uncertain before submission prevents a second dispatch after a crash.
const approvalRun = ` WHERE task_id=? AND id=? AND status=? AND json_extract(result_json,'$.context.pendingOrder.approvalId')=?`

// The review and the final dispatch claim must refer to the same live
// deployment, including the revision recorded by the waiting run.
const waitingOrder = approvalRun + ` AND deployment_policy=? AND EXISTS(
 SELECT 1 FROM tasks t WHERE t.id=task_runs.task_id AND t.status='active'
 AND t.policy_hash=task_runs.deployment_policy AND t.active_revision=task_runs.revision_version)`

func (e *Engine) CheckPendingOrder(ctx context.Context, t Task, runID, id string, created int64) error {
	if !OrderReviewCurrent(created, e.now().Unix()) {
		return errors.New("workflow order review expired or revoked")
	}
	return e.CheckReviewBinding(ctx, t, runID, id)
}
func (e *Engine) CheckReviewBinding(ctx context.Context, t Task, runID, id string) error {
	if err := e.checkRunRisk(ctx, t, e.now().UTC(), false); err != nil {
		return err
	}
	var hit int
	if err := e.store.db.QueryRowContext(ctx, "SELECT 1 FROM task_runs"+waitingOrder, t.ID, runID, "pending_approval", id, t.PolicyHash).Scan(&hit); err != nil {
		return err
	}
	now := e.now().Unix()
	if e.killBlocked(ctx) || t.expired(now) {
		return errors.New("workflow order review expired or revoked")
	}
	return ctx.Err()
}

// ClaimOrder checks the saved review again after account and risk reads. The
// conditional write is the dispatch boundary. A crash leaves an uncertain run.
func (e *Engine) ClaimOrder(ctx context.Context, taskID, runID, id, policy string, created int64) error {
	t, err := e.ActiveGrant(ctx, taskID, policy)
	if err != nil {
		return err
	}
	if err = e.CheckPendingOrder(ctx, t, runID, id, created); err != nil {
		return err
	}
	result, err := e.store.db.ExecContext(ctx, `UPDATE task_runs SET status='uncertain',decision_summary='Approved. Reconcile before retry.'`+waitingOrder, taskID, runID, "pending_approval", id, policy)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("workflow order already claimed or grant revoked")
	}
	return nil
}

func OrderReviewCurrent(created, now int64) bool {
	return created > 0 && created <= now && now-created < 300
}

func (e *Engine) ResolveOrder(ctx context.Context, taskID, runID, id, status, summary string) error {
	from := "pending_approval"
	switch status {
	case "completed", "failed":
		from = "uncertain"
	case "rejected":
	default:
		return errors.New("invalid order decision")
	}
	if err := e.store.resolveOrder(ctx, taskID, runID, id, from, status, summary); err != nil {
		return err
	}
	reason := status
	if status == "completed" {
		reason = "approved"
	}
	e.publish(TaskEvent{Event: "task.approval.resolved", TaskID: taskID, ApprovalID: id, Reason: reason})
	return nil
}

// Complete a final waiting run and its deployment together. A late decision
// must never complete a replacement deployment or overwrite a pause.
func (s *Store) resolveOrder(ctx context.Context, taskID, runID, id, from, status, summary string) error {
	s.mu.Lock()
	changed := false
	defer func() { s.finishMutation(changed, "") }()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE task_runs SET status=?,decision_summary=?"+approvalRun, status, summary, taskID, runID, from, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("workflow order already handled or no longer waiting")
	}

	t, err := scanTaskRow(tx.QueryRowContext(ctx, "SELECT "+taskSelectCols+" FROM tasks WHERE id=?", taskID))
	if err != nil {
		return err
	}
	if t.Status == StatusActive && t.GoalDomain != GoalMining && t.runLimitReached() {
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET status='completed',next_run_at=0,updated_at=?
 WHERE id=? AND policy_hash=(SELECT deployment_policy FROM task_runs WHERE id=?)
 AND NOT EXISTS(SELECT 1 FROM task_runs WHERE task_id=tasks.id AND deployment_policy=tasks.policy_hash AND status IN ('pending_approval','uncertain'))`, s.now().Unix(), taskID, runID)
		if err != nil {
			return err
		}
	}
	err = tx.Commit()
	changed = err == nil
	return err
}

// PaperSettlement is a projection of one close leg. Partial closes have
// their own IDs. Delivery time must never move a loss to a different day.
type PaperSettlement struct {
	TaskID, PositionID, Summary string
	ClosedAt, MicroUSD          int64
}

func (e *Engine) RecordPaperSettlement(ctx context.Context, v PaperSettlement) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	if v.TaskID == "" || v.PositionID == "" || v.ClosedAt <= 0 {
		return errors.New("incomplete paper settlement")
	}
	s := e.store
	s.mu.Lock()
	mutated := false
	defer func() { s.finishMutation(mutated, "") }()
	runID := "pnl_paper_" + v.PositionID
	var same bool
	err = s.db.QueryRowContext(ctx, "SELECT task_id=? AND started_at=? AND pnl_microusd=? AND trigger_source='pnl_settlement' FROM task_runs WHERE id=?", v.TaskID, v.ClosedAt, v.MicroUSD, runID).Scan(&same)
	if err == nil {
		if !same {
			return errors.New("conflicting paper settlement")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if v.MicroUSD == 0 {
		return nil
	}
	t, err := s.getTaskLocked(ctx, v.TaskID)
	if errors.Is(err, ErrTaskNotFound) {
		return nil
	} // Deleted tasks cannot be recreated by replay.
	if err != nil {
		return err
	}
	outcome := "win"
	if v.MicroUSD < 0 {
		outcome = "loss"
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO task_runs (
  id, task_id, parent_run_id, trigger_source, exec_mode, status, tainted,
  started_at, finished_at, duration_ms, tokens_in, tokens_out, cost_microusd,
  pnl_microusd, sat_earned_atoms, outcome_kind, slippage_bps, revision_version,
  signal_emitted, threshold_hit, action_taken, decision_summary, result_json, error
) VALUES (?, ?, '', 'pnl_settlement', ?, 'completed', ?, ?, ?, 0, 0, 0, 0, ?, 0, ?, 0, ?, 0, 0, 'pnl_settlement', ?, '{}', '')`,
		runID, t.ID, string(t.ExecMode), t.Tainted,
		v.ClosedAt, v.ClosedAt, v.MicroUSD, outcome, t.ActiveRevision, strings.TrimSpace(v.Summary),
	)
	if err != nil {
		return err
	}
	mutated = true
	return nil
}

// ListRuns returns recent runs for a task.
func (s *Store) ListRuns(ctx context.Context, taskID string, limit int) ([]TaskRun, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return listRuns(ctx, s.db, taskID, limit)
}

func listRuns(ctx context.Context, q taskQuery, taskID string, limit int) ([]TaskRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := q.QueryContext(ctx, `
SELECT id, task_id, parent_run_id, trigger_source, exec_mode, status, tainted,
  started_at, finished_at, duration_ms, tokens_in, tokens_out, cost_microusd,
  pnl_microusd, sat_earned_atoms, outcome_kind, slippage_bps, revision_version,
  signal_emitted, threshold_hit, action_taken, decision_summary, result_json, error
FROM task_runs WHERE task_id=? ORDER BY started_at DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TaskRun, 0)
	for rows.Next() {
		var r TaskRun
		var em string
		var taintedInt, sigInt, thrInt int
		if err := rows.Scan(
			&r.ID, &r.TaskID, &r.ParentRunID, &r.TriggerSource, &em, &r.Status, &taintedInt,
			&r.StartedAt, &r.FinishedAt, &r.DurationMs, &r.TokensIn, &r.TokensOut, &r.CostMicroUSD,
			&r.PnLMicroUSD, &r.SatEarnedAtoms, &r.OutcomeKind, &r.SlippageBps, &r.RevisionVersion,
			&sigInt, &thrInt, &r.ActionTaken, &r.DecisionSummary, &r.ResultJSON, &r.Error,
		); err != nil {
			return nil, err
		}
		r.ExecMode = ExecMode(em)
		r.Tainted = taintedInt != 0
		r.SignalEmitted = sigInt != 0
		r.ThresholdHit = thrInt != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// AppendLog writes a structured telemetry line and prunes old entries above maxLogsPerTask.
func (s *Store) AppendLog(ctx context.Context, entry TaskLog) (TaskLog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, err := s.insertLog(ctx, s.db, entry)
	if err == nil {
		pruneLogs(ctx, s.db, entry.TaskID, saved.ID)
	}
	return saved, err
}

func (s *Store) insertLog(ctx context.Context, db taskWriter, entry TaskLog) (TaskLog, error) {
	if entry.Timestamp == 0 {
		entry.Timestamp = s.now().Unix()
	}
	if entry.Level == "" {
		entry.Level = "info"
	}
	res, err := db.ExecContext(ctx, `
INSERT INTO task_logs (task_id, run_id, seq, ts, level, stage, message, meta_json)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.TaskID, entry.RunID, entry.Seq, entry.Timestamp, entry.Level, entry.Stage, entry.Message, entry.MetaJSON)
	if err != nil {
		return TaskLog{}, err
	}
	entry.ID, _ = res.LastInsertId()
	return entry, nil
}

// Use the per-task index once per batch. No cutoff row means nothing to prune.
func pruneLogs(ctx context.Context, db taskWriter, taskID string, newest int64) {
	// The global AUTOINCREMENT id bounds every individual task's log count.
	if newest > 0 && newest <= maxLogsPerTask {
		return
	}
	_, _ = db.ExecContext(ctx, `
DELETE FROM task_logs WHERE task_id=? AND id <= (
 SELECT id FROM task_logs WHERE task_id=? ORDER BY id DESC LIMIT 1 OFFSET ?
)`, taskID, taskID, maxLogsPerTask)
}

// ListLogs returns bounded telemetry logs for a task ordered oldest-to-newest within recent window.
func (s *Store) ListLogs(ctx context.Context, taskID string, limit int) ([]TaskLog, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return listLogs(ctx, s.db, taskID, limit)
}

func listLogs(ctx context.Context, q taskQuery, taskID string, limit int) ([]TaskLog, error) {
	if limit <= 0 || limit > maxLogsPerTask {
		limit = 100
	}
	rows, err := q.QueryContext(ctx, `
SELECT id, task_id, run_id, seq, ts, level, stage, message, meta_json
FROM task_logs WHERE task_id=? ORDER BY id DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rev []TaskLog
	for rows.Next() {
		var l TaskLog
		if err := rows.Scan(&l.ID, &l.TaskID, &l.RunID, &l.Seq, &l.Timestamp, &l.Level, &l.Stage, &l.Message, &l.MetaJSON); err != nil {
			return nil, err
		}
		rev = append(rev, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]TaskLog, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out, nil
}

// ListLibraries returns all seeded + custom personas, skills, and task templates.
func (s *Store) ListLibraries(ctx context.Context) (TaskLibraries, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var libs TaskLibraries
	libs.Personas = []TaskPersona{}
	libs.Skills = []TaskSkill{}
	libs.Templates = []TaskTemplate{}

	pRows, err := s.db.QueryContext(ctx, `SELECT id, name, role, goal_domains_json, system_prompt, risk_profile, builtin, created_at FROM task_personas ORDER BY builtin DESC, name ASC`)
	if err != nil {
		return libs, err
	}
	for pRows.Next() {
		var p TaskPersona
		var domJSON string
		var bi int
		if err := pRows.Scan(&p.ID, &p.Name, &p.Role, &domJSON, &p.SystemPrompt, &p.RiskProfile, &bi, &p.CreatedAt); err != nil {
			_ = pRows.Close()
			return libs, err
		}
		p.BuiltIn = bi != 0
		_ = json.Unmarshal([]byte(domJSON), &p.GoalDomains)
		libs.Personas = append(libs.Personas, p)
	}
	_ = pRows.Close()

	sRows, err := s.db.QueryContext(ctx, `SELECT id, name, goal_domain, instructions, allowed_tools_json, source, sha256, builtin, created_at FROM task_skills WHERE builtin=0 OR id NOT IN ('sec-form4-cluster','prediction-odds-divergence') ORDER BY builtin DESC, goal_domain ASC, name ASC`)
	if err != nil {
		return libs, err
	}
	for sRows.Next() {
		var sk TaskSkill
		var gd, toolsJSON string
		var bi int
		if err := sRows.Scan(&sk.ID, &sk.Name, &gd, &sk.Instructions, &toolsJSON, &sk.Source, &sk.SHA256, &bi, &sk.CreatedAt); err != nil {
			_ = sRows.Close()
			return libs, err
		}
		sk.GoalDomain = GoalDomain(gd)
		sk.BuiltIn = bi != 0
		_ = json.Unmarshal([]byte(toolsJSON), &sk.AllowedTools)
		libs.Skills = append(libs.Skills, sk)
	}
	_ = sRows.Close()

	tRows, err := s.db.QueryContext(ctx, `SELECT id, name, description, goal_domain, exec_mode, default_task_json, builtin, created_at FROM task_templates ORDER BY builtin DESC, goal_domain ASC, name ASC`)
	if err != nil {
		return libs, err
	}
	for tRows.Next() {
		var tpl TaskTemplate
		var gd, em, defJSON string
		var bi int
		if err := tRows.Scan(&tpl.ID, &tpl.Name, &tpl.Description, &gd, &em, &defJSON, &bi, &tpl.CreatedAt); err != nil {
			_ = tRows.Close()
			return libs, err
		}
		tpl.GoalDomain = GoalDomain(gd)
		tpl.ExecMode = ExecMode(em)
		tpl.BuiltIn = bi != 0
		_ = json.Unmarshal([]byte(defJSON), &tpl.DefaultTask)
		libs.Templates = append(libs.Templates, tpl)
	}
	_ = tRows.Close()
	return libs, nil
}

// GetTemplate loads a template by ID.
func (s *Store) GetTemplate(ctx context.Context, id string) (TaskTemplate, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var tpl TaskTemplate
	var gd, em, defJSON string
	var bi int
	err := s.db.QueryRowContext(ctx, `SELECT id, name, description, goal_domain, exec_mode, default_task_json, builtin, created_at FROM task_templates WHERE id=?`, id).
		Scan(&tpl.ID, &tpl.Name, &tpl.Description, &gd, &em, &defJSON, &bi, &tpl.CreatedAt)
	if err != nil {
		return TaskTemplate{}, err
	}
	tpl.GoalDomain = GoalDomain(gd)
	tpl.ExecMode = ExecMode(em)
	tpl.BuiltIn = bi != 0
	_ = json.Unmarshal([]byte(defJSON), &tpl.DefaultTask)
	return tpl, nil
}

// ClaimMiningTaskSlot atomically persists slot for (taskID, cluster) only if no slot >= slot
// was already claimed, preventing duplicate task commits across daemon restarts.
func (s *Store) ClaimMiningTaskSlot(ctx context.Context, taskID, cluster string, slot uint64) (bool, error) {
	return s.claimMiningSlot(ctx, taskID, cluster, slot, "")
}

// ReserveMiningRun rechecks the persisted activation and policy after slow feed reads.
func (s *Store) ReserveMiningRun(ctx context.Context, task Task, slot uint64) (bool, error) {
	if task.PolicyHash == "" || task.PolicyHash != ComputeTaskPolicyHash(task) {
		return false, errors.New("mining plan changed")
	}
	return s.claimMiningSlot(ctx, task.ID, task.ExecutionBinding.Cluster, slot, task.PolicyHash)
}

func (s *Store) claimMiningSlot(ctx context.Context, taskID, cluster string, slot uint64, policy string) (bool, error) {
	if s == nil || s.db == nil || strings.TrimSpace(taskID) == "" || slot == 0 {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if policy != "" {
		current, err := s.getTaskLocked(ctx, taskID)
		if err != nil {
			return false, err
		}
		if current.Status != StatusActive || current.MiningLimitReached() || current.PolicyHash != policy || current.GoalDomain != GoalMining || current.ApprovalPolicy != ApprovalAuto {
			return false, errors.New("mining task paused or changed")
		}
		if current.Constraints.HasMiningLimits() {
			return s.reserveGroup(ctx, current, slot)
		}
	}
	nowUnix := s.now().UTC().Unix()
	res, err := s.db.ExecContext(ctx, `
INSERT INTO mining_task_slots (task_id, cluster, last_slot, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT(task_id, cluster) DO UPDATE SET
  last_slot = excluded.last_slot,
  updated_at = excluded.updated_at
WHERE mining_task_slots.last_slot < excluded.last_slot`,
		strings.TrimSpace(taskID), strings.TrimSpace(cluster), int64(slot), nowUnix,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ReleaseMiningTaskSlot rolls back a claimed slot when the commit attempt fails before succeeding.
func (s *Store) ReleaseMiningTaskSlot(ctx context.Context, taskID, cluster string, slot uint64) error {
	if s == nil || s.db == nil || strings.TrimSpace(taskID) == "" || slot == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.releaseMiningSlotLocked(ctx, taskID, cluster, slot)
}

func (s *Store) releaseMiningSlotLocked(ctx context.Context, taskID, cluster string, slot uint64) error {
	_, err := s.db.ExecContext(ctx,
		// Retain the high-water mark for every earlier round, including after restart.
		`UPDATE mining_task_slots SET last_slot=last_slot-1 WHERE task_id = ? AND cluster = ? AND last_slot = ? AND last_slot>0`,
		strings.TrimSpace(taskID), strings.TrimSpace(cluster), int64(slot),
	)
	return err
}

// ClaimTaskSignal atomically records (taskID, nodeID, barTime, signalKind) once so bar-close
// workflow triggers never fire duplicate orders across ticks or restarts.
func (s *Store) ClaimTaskSignal(ctx context.Context, taskID, nodeID string, barTime int64, signalKind string) (bool, error) {
	if s == nil || s.db == nil || strings.TrimSpace(taskID) == "" || strings.TrimSpace(nodeID) == "" || barTime <= 0 {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	nowUnix := s.now().Unix()
	_, _ = s.db.ExecContext(ctx, `DELETE FROM task_signal_dedupe WHERE claimed_at < ? AND node_id<>? AND node_id NOT GLOB '@source:trade.fill:*'`, nowUnix-30*86400, inboxNode)
	res, err := s.db.ExecContext(ctx, `
INSERT OR IGNORE INTO task_signal_dedupe (task_id, node_id, bar_time, signal_kind, claimed_at)
VALUES (?, ?, ?, ?, ?)`,
		strings.TrimSpace(taskID), strings.TrimSpace(nodeID), barTime, strings.TrimSpace(strings.ToLower(signalKind)), nowUnix,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func computeNextRunAt(t Task, nowUnix int64, activating bool) int64 {
	switch t.ScheduleKind {
	case ScheduleContinuous:
		sec := t.ScheduleSpec.IntervalSec
		if sec <= 0 {
			sec = 10
		}
		if activating {
			return nowUnix
		}
		return nowUnix + sec
	case ScheduleInterval:
		sec := t.ScheduleSpec.IntervalSec
		if sec <= 0 {
			sec = 60
		}
		if activating && !t.ScheduleSpec.WaitFirstInterval {
			return nowUnix
		}
		return nowUnix + sec
	case ScheduleCron:
		expr := strings.TrimSpace(t.ScheduleSpec.CronExpr)
		if expr != "" {
			cal := &scheduler.TaskCalendar{
				Version:    "cron-v1",
				Expression: expr,
				TimeZone:   "UTC",
				Until:      nowUnix + 366*86400,
			}
			if next := scheduler.NextCron(cal, nowUnix); next > 0 {
				return next
			}
		}
		return nowUnix + 60
	case ScheduleOnce:
		if t.ScheduleSpec.RunAt > 0 {
			return t.ScheduleSpec.RunAt
		}
		return nowUnix
	case ScheduleEvent:
		return 0
	default:
		return 0
	}
}

// SuspendRestoredTasks removes source-machine authority from a staged snapshot.
// Historical runs retain their original policy and receipt identifiers.
func SuspendRestoredTasks(ctx context.Context, tx *sql.Tx) error {
	if ok, err := sqliteutil.HasTable(ctx, tx, "tasks"); err != nil || !ok {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+taskSelectCols+" FROM tasks WHERE status='active' OR json_extract(attachments_json,'$.grantId') IS NOT NULL")
	if err != nil {
		return err
	}
	defer rows.Close()
	var changes []Task
	for rows.Next() {
		task, err := scanTaskRow(rows)
		if err != nil {
			return err
		}
		if task.GoalDomain == GoalMining {
			return errors.New("stop mining schedules on the source before restoring this backup")
		}
		task.clearGrant()
		if task.Status == StatusActive {
			task.Status = StatusPaused
		}
		changes = append(changes, task)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, t := range changes {
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET status=?, next_run_at=0, attachments_json=json_remove(attachments_json,'$.grantId','$.scriptDigests'),policy_hash=? WHERE id=?`, t.Status, ComputeTaskPolicyHash(t), t.ID); err != nil {
			return err
		}
	}
	return nil
}

// ReplacePendingReview only changes which owner decision can claim this run.
// Competing refreshes, cancellations and dispatches cannot acquire it twice.
func (e *Engine) ReplacePendingReview(ctx context.Context, t Task, run, oldID, newID string) error {
	if newID == "" || newID == oldID || t.ExecutionBinding.Cluster != "testnet" {
		return ErrReviewRequired
	}
	if _, err := e.ActiveGrant(ctx, t.ID, t.PolicyHash); err != nil {
		return err
	}
	res, err := e.store.db.ExecContext(ctx, `UPDATE task_runs SET result_json=json_set(result_json,'$.context.pendingOrder.approvalId',?)`+waitingOrder, newID, t.ID, run, "pending_approval", oldID, t.PolicyHash)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrReviewRequired
	}
	return nil
}

// RestartReady checks execution and unresolved admissions, not dormant schedules.
func (e *Engine) RestartReady(ctx context.Context, dir string) bool {
	if e != nil {
		e.runMu.Lock()
		busy := len(e.inFlight) > 0 || len(e.researchBusy) > 0
		e.runMu.Unlock()
		if busy {
			return false
		}
	}
	return sqliteutil.NoRows(ctx, filepath.Join(dir, "tasks", "tasks.sqlite"), `SELECT EXISTS(SELECT 1 FROM task_runs WHERE status IN ('uncertain','running'))`)
}
