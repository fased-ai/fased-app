package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/permissions"
)

// Reports are bounded reads. Complete means every requested query succeeded,
// not that the page contains the entire history.
type ReportMeta struct {
	Source   string `json:"source"`
	AsOf     int64  `json:"asOf"`
	Complete bool   `json:"complete"`
}

func (e *Engine) reportMeta() ReportMeta {
	return ReportMeta{Source: "tasks", AsOf: e.now().Unix(), Complete: true}
}

type TaskOverview struct {
	ReportMeta
	Tasks      []TaskSummary `json:"tasks"`
	RecentRuns []RunSummary  `json:"recentRuns"`
}
type TaskSummary struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Mode      ExecMode     `json:"mode"`
	State     TaskStatus   `json:"state"`
	Schedule  ScheduleKind `json:"schedule"`
	Runs      int64        `json:"runs"`
	UpdatedAt int64        `json:"updatedAt"`
}
type RunSummary struct {
	ID      string `json:"id"`
	TaskID  string `json:"taskId"`
	Outcome string `json:"outcome"`
	Summary string `json:"summary"`
	At      int64  `json:"at"`
}

// Keep report reads in the engine lifecycle and hold one SQLite snapshot.
// The callback uses the transaction directly, without re-locking the store.
func (e *Engine) readSnapshot(ctx context.Context, read func(context.Context, *sql.Tx) error) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	e.store.mu.RLock()
	defer e.store.mu.RUnlock()
	tx, err := e.store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := read(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (e *Engine) ReadOverview(ctx context.Context) (*TaskOverview, error) {
	out := &TaskOverview{Tasks: []TaskSummary{}, RecentRuns: []RunSummary{}}
	err := e.readSnapshot(ctx, out.load)
	if err != nil {
		return nil, err
	}
	out.ReportMeta = e.reportMeta()
	return out, nil
}

func (out *TaskOverview) load(ctx context.Context, tx *sql.Tx) error {
	tasks, err := tx.QueryContext(ctx, `SELECT id,name,exec_mode,status,schedule_kind,run_count,updated_at
 FROM tasks ORDER BY updated_at DESC,created_at DESC,id LIMIT 200`)
	if err != nil {
		return err
	}
	defer tasks.Close()
	for tasks.Next() {
		var t TaskSummary
		if err := tasks.Scan(&t.ID, &t.Name, &t.Mode, &t.State, &t.Schedule, &t.Runs, &t.UpdatedAt); err != nil {
			return err
		}
		out.Tasks = append(out.Tasks, t)
	}
	if err := tasks.Err(); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.id,r.task_id,r.status,r.decision_summary,r.started_at
 FROM task_runs r JOIN tasks t ON t.id=r.task_id ORDER BY r.started_at DESC,r.id DESC LIMIT 10`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r RunSummary
		if err := rows.Scan(&r.ID, &r.TaskID, &r.Outcome, &r.Summary, &r.At); err != nil {
			return err
		}
		out.RecentRuns = append(out.RecentRuns, r)
	}
	return rows.Err()
}

type RevisionHistory struct {
	Revisions   []TaskRevision   `json:"revisions"`
	Reflections []TaskReflection `json:"reflections"`
}

type TaskDetail struct {
	Task  Task       `json:"task"`
	Edges []TaskEdge `json:"edges"`
	Runs  []TaskRun  `json:"runs"`
	Logs  []TaskLog  `json:"logs"`
	RevisionHistory
	Lessons []TaskLesson `json:"lessons"`
}

// ReadDetail returns all sections from the same commit or no detail at all.
func (e *Engine) ReadDetail(ctx context.Context, id string) (*TaskDetail, error) {
	var out TaskDetail
	err := e.readSnapshot(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		out.Task, err = scanTaskRow(tx.QueryRowContext(ctx, taskByID, id))
		if err != nil {
			return err
		}
		if out.Edges, err = listEdges(ctx, tx, id); err != nil {
			return err
		}
		if out.Runs, err = listRuns(ctx, tx, id, 30); err != nil {
			return err
		}
		if out.Logs, err = listLogs(ctx, tx, id, 100); err != nil {
			return err
		}
		if out.RevisionHistory, err = revisionHistory(ctx, tx, id, 20, 20); err != nil {
			return err
		}
		out.Lessons, err = listLessons(ctx, tx, id, 30)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func revisionHistory(ctx context.Context, tx *sql.Tx, id string, revisionLimit, reflectionLimit int) (RevisionHistory, error) {
	revs, err := listRevisions(ctx, tx, id, revisionLimit)
	if err != nil {
		return RevisionHistory{}, err
	}
	refs, err := listReflections(ctx, tx, id, reflectionLimit)
	if err != nil {
		return RevisionHistory{}, err
	}
	return RevisionHistory{Revisions: revs, Reflections: refs}, nil
}

func (e *Engine) ReadRevisionHistory(ctx context.Context, id string) (*RevisionHistory, error) {
	return e.readHistory(ctx, id, 30, 20)
}

func (e *Engine) readHistory(ctx context.Context, id string, revisionLimit, reflectionLimit int) (*RevisionHistory, error) {
	if id == "" {
		return nil, errors.New("taskId is required")
	}
	var out RevisionHistory
	err := e.readSnapshot(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		out, err = revisionHistory(ctx, tx, id, revisionLimit, reflectionLimit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ReflectionSample keeps the task and the evaluator's 30 most recent
// observations in one snapshot. Result bodies and lesson text stay in SQLite.
type ReflectionSample struct {
	Task        Task
	Runs        []ReflectionRun
	LessonCount int
}

type ReflectionRun struct {
	Status, OutcomeKind         string
	PnLMicroUSD, SatEarnedAtoms int64
	SlippageBps                 float64
	RevisionVersion             int
}

func (e *Engine) ReadReflectionSample(ctx context.Context, id string) (ReflectionSample, error) {
	var sample ReflectionSample
	err := e.readSnapshot(ctx, func(ctx context.Context, tx *sql.Tx) error {
		task, err := scanTaskRow(tx.QueryRowContext(ctx, taskByID, id))
		if err != nil {
			return err
		}
		sample.Task = task
		if task.GoalDomain != GoalTrading && task.GoalDomain != GoalMining {
			if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM task_lessons WHERE task_id=?", id).Scan(&sample.LessonCount); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT status,outcome_kind,pnl_microusd,sat_earned_atoms,slippage_bps,revision_version
        FROM task_runs WHERE task_id=? ORDER BY started_at DESC, rowid ASC LIMIT 30`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r ReflectionRun
			if err = rows.Scan(&r.Status, &r.OutcomeKind, &r.PnLMicroUSD, &r.SatEarnedAtoms, &r.SlippageBps, &r.RevisionVersion); err != nil {
				return err
			}
			sample.Runs = append(sample.Runs, r)
		}
		return rows.Err()
	})
	if err != nil {
		return ReflectionSample{}, err
	}
	return sample, nil
}

type ReflectionsReport struct {
	ReportMeta
	TaskID string `json:"taskId"`
	RevisionHistory
}

func (e *Engine) ReadReflections(ctx context.Context, id string, limit int) (*ReflectionsReport, error) {
	history, err := e.readHistory(ctx, id, limit, limit)
	if err != nil {
		return nil, err
	}
	return &ReflectionsReport{e.reportMeta(), id, *history}, nil
}

type LessonsReport struct {
	ReportMeta
	TaskID  string       `json:"taskId"`
	Lessons []TaskLesson `json:"lessons"`
}

func (e *Engine) ReadLessons(ctx context.Context, id string, limit int) (*LessonsReport, error) {
	if id == "" {
		return nil, errors.New("taskId is required")
	}
	lessons, err := e.ListLessons(ctx, id, limit)
	if err != nil {
		return nil, err
	}
	return &LessonsReport{e.reportMeta(), id, lessons}, nil
}

type RejectionReport struct {
	ReportMeta
	Count          int              `json:"count"`
	Rejections     []RejectionEntry `json:"rejections"`
	RejectionLogs  []TaskLog        `json:"rejectionLogs"`
	FilteredTaskID string           `json:"filteredTaskId"`
}
type RejectionEntry struct {
	TaskID          string             `json:"taskId"`
	TaskName        string             `json:"taskName"`
	RunID           string             `json:"runId"`
	Status          string             `json:"status"`
	ActionTaken     string             `json:"actionTaken,omitempty"`
	DecisionSummary string             `json:"decisionSummary,omitempty"`
	FinishedAt      int64              `json:"finishedAt"`
	Rejection       *WorkflowRejection `json:"rejection,omitempty"`
	NodeTraces      []NodeTrace        `json:"nodeTraces,omitempty"`
	Error           string             `json:"error,omitempty"`
}

func (e *Engine) ReadRejections(ctx context.Context, id string, limit int) (*RejectionReport, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	var targetTasks []Task
	if id != "" {
		t, gErr := e.store.GetTask(ctx, id)
		if gErr != nil {
			return nil, gErr
		}
		targetTasks = []Task{t}
	} else {
		list, lErr := e.store.ListTasks(ctx, TaskFilter{Limit: 30})
		if lErr != nil {
			return nil, lErr
		}
		targetTasks = list
	}

	out := make([]RejectionEntry, 0, limit)
	for _, t := range targetTasks {
		runs, rErr := e.store.ListRuns(ctx, t.ID, limit)
		if rErr != nil {
			return nil, rErr
		}
		for _, r := range runs {
			rej := ParseRunRejection(r.ResultJSON)
			if rej == nil && r.Status != "skipped" && r.Status != "failed" && r.Status != "rejected" {
				continue
			}
			var parsed struct {
				NodeTraces []NodeTrace `json:"nodeTraces,omitempty"`
			}
			_ = json.Unmarshal([]byte(r.ResultJSON), &parsed)
			out = append(out, RejectionEntry{
				TaskID:          t.ID,
				TaskName:        t.Name,
				RunID:           r.ID,
				Status:          r.Status,
				ActionTaken:     r.ActionTaken,
				DecisionSummary: r.DecisionSummary,
				FinishedAt:      r.FinishedAt,
				Rejection:       rej,
				NodeTraces:      parsed.NodeTraces,
				Error:           r.Error,
			})
			if len(out) >= limit {
				break
			}
		}
		if len(out) >= limit {
			break
		}
	}

	var recentLogs []TaskLog
	if id != "" {
		logs, lErr := e.store.ListLogs(ctx, id, 20)
		if lErr != nil {
			return nil, lErr
		}
		for _, lg := range logs {
			if lg.Stage == "rejection" || lg.Level == "warn" || lg.Level == "error" {
				recentLogs = append(recentLogs, lg)
			}
		}
	}

	return &RejectionReport{e.reportMeta(), len(out), out, recentLogs, id}, nil
}

// taskWork admits a short operation into the same cancellation and drain
// boundary as a run. Callers never acquire the database or a shutdown lease.
func taskWork[T any](e *Engine, ctx context.Context, op func(context.Context) (T, error)) (T, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	defer done()
	return op(ctx)
}

func (e *Engine) ActiveCount(ctx context.Context) (int, error) {
	return taskWork(e, ctx, func(ctx context.Context) (int, error) { n, _, err := e.store.CountActiveTasks(ctx); return n, err })
}
func (e *Engine) RunNoticeChannels(ctx context.Context, id string) []string {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return nil
	}
	defer done()
	return e.store.RunNoticeChannels(ctx, id)
}
func (e *Engine) ListLibraries(ctx context.Context) (TaskLibraries, error) {
	return taskWork(e, ctx, e.store.ListLibraries)
}

// Agent reports are bounded independently of the owner's paged workspace.
const AgentPageSize = 50

// Only public account and model references leave the workflow. Never expose
// prompts, credentials, grant identifiers, policy hashes or execution bindings.
type TaskRoute struct {
	permissions.ModelAccess
	Ref          string `json:"connectionRef"`
	Model        string `json:"model"`
	Inherited    bool   `json:"inherited"`
	ResearchNode bool   `json:"researchNode"`
}

type TaskPermission struct {
	Grant          bool           `json:"grant,omitempty"`
	Routes         []TaskRoute    `json:"routes,omitempty"`
	NextRunAt      int64          `json:"nextRunAt,omitempty"`
	EffectiveUntil int64          `json:"effectiveUntil,omitempty"`
	Limit          string         `json:"limit,omitempty"`
	BlockedBy      string         `json:"blockedBy,omitempty"`
	StartUntil     int64          `json:"startUntil,omitempty"`
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Status         TaskStatus     `json:"status"`
	ApprovalPolicy ApprovalPolicy `json:"approvalPolicy"`
	ExpiresAt      int64          `json:"expiresAt,omitempty"`
}

// ReadPermissions includes schedules beyond the workspace page. A provider filter
// also considers saved draft pins. Only live and preapproved jobs need authority checks.
func (e *Engine) ReadPermissions(ctx context.Context, ref, model string) ([]TaskPermission, error) {
	return taskWork(e, ctx, func(ctx context.Context) ([]TaskPermission, error) {
		out, jobs, err := e.store.permissionSnapshot(ctx, ref, model)
		if err != nil {
			return nil, err
		}
		// Provider and script lookups must never hold a database cursor or the Store lock.
		for i, job := range jobs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			e.explainAccess(ctx, job, &out[i])
		}
		return out, nil
	})
}

func (s *Store) permissionSnapshot(ctx context.Context, ref, model string) ([]TaskPermission, map[int]Task, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cols := "id,name,status,approval_policy,COALESCE(json_extract(constraints_json,'$.expiresAt'),0)"
	if ref != "" {
		cols += ",attachments_json,workflow_graph_json,tainted,exec_mode"
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+cols+" FROM tasks WHERE goal_domain <> ? ORDER BY (status=?) DESC,updated_at DESC,id", GoalMining, StatusActive)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := []TaskPermission{}
	for rows.Next() {
		var row TaskPermission
		dest := []any{&row.ID, &row.Name, &row.Status, &row.ApprovalPolicy, &row.ExpiresAt}
		var a, g string
		var t Task
		if ref != "" {
			dest = append(dest, &a, &g, &t.Tainted, &t.ExecMode)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, nil, err
		}
		if permit, ok := s.permits[row.ID]; ok && row.Status == StatusDraft && permit.until > s.now().Unix() {
			row.StartUntil = permit.until
		}
		if ref != "" {
			if err := json.Unmarshal([]byte(a), &t.Attachments); err != nil {
				return nil, nil, err
			}
			if g != "" {
				if err := json.Unmarshal([]byte(g), &t.WorkflowGraph); err != nil {
					return nil, nil, err
				}
			}
			live := row.Status == StatusActive || row.StartUntil != 0
			if !t.linksModel(ref, model, live) {
				continue
			}
			row.Grant = live && t.Attachments.GrantID != ""
		}
		row.deadline("task", row.ExpiresAt)
		row.deadline("start", row.StartUntil)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	jobs := make(map[int]Task)
	for i, row := range out {
		if row.Status != StatusActive && row.StartUntil == 0 {
			continue
		}
		job, err := s.getTaskLocked(ctx, row.ID)
		if err != nil {
			return nil, nil, err
		}
		jobs[i] = job
	}
	return out, jobs, nil
}

// An unused Task default does not make a running node on another account dependent on it.
func (t Task) linksModel(ref, model string, live bool) bool {
	matches := func(account, id string) bool { return ref == account && (model == "" || id == model) }
	if !live && matches(t.Attachments.AIProvider, t.Attachments.AIModel) {
		return true
	}
	for _, n := range t.GraphOrDefault().Nodes {
		if !t.usesModel(n) {
			continue
		}
		account, id, err := t.AISelection(n)
		if err == nil && matches(account, id) {
			return true
		}
	}
	return false
}

func (p *TaskPermission) deadline(source string, until int64) {
	if until > 0 && (p.EffectiveUntil == 0 || until < p.EffectiveUntil) {
		p.EffectiveUntil, p.Limit = until, source
	}
}

func (e *Engine) explainAccess(ctx context.Context, j Task, p *TaskPermission) {
	p.NextRunAt = j.NextRunAt
	for _, n := range j.GraphOrDefault().Nodes {
		if !j.usesModel(n) {
			continue
		}
		ref, model, err := j.AISelection(n)
		if err != nil || ref == "" || e.modelAccess == nil {
			p.BlockedBy = "model"
			continue
		}
		provider, _ := n.Config["provider"].(string)
		a := e.modelAccess(ref, model)
		r := TaskRoute{ModelAccess: a, Ref: ref, Model: model, Inherited: j.Tainted || provider == "" || provider == "auto", ResearchNode: n.ResearchNode()}
		p.Routes = append(p.Routes, r)
		if (r.ResearchNode && !a.Research) || (!r.ResearchNode && !a.Scheduled) {
			p.BlockedBy = "model"
		} else if !a.Shared && p.BlockedBy == "" {
			p.BlockedBy = "sharing"
		}
		p.deadline("sharing", a.Until)
	}
	now := e.now().Unix()
	switch {
	case j.expired(now) || j.runLimitReached():
		p.BlockedBy = "task"
	case p.BlockedBy != "":
		return
	case e.CheckDeployment(ctx, j) != nil || (j.ResearchGraph() && e.store.checkResearchGrant(j) != nil):
		p.BlockedBy = "grant"
	case p.EffectiveUntil > 0 && max(now, p.NextRunAt) >= p.EffectiveUntil:
		p.BlockedBy = p.Limit + " expiry"
	}
}

func (e *Engine) ReadList(ctx context.Context, f TaskFilter) (map[string]any, error) {
	f.GoalDomain = GoalDomain(strings.TrimSpace(string(f.GoalDomain)))
	f.Status = TaskStatus(strings.TrimSpace(string(f.Status)))

	list, err := e.ListTasks(ctx, f)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tasks": list}, nil
}

func (e *Engine) ReadRuns(ctx context.Context, id string, limit int) (map[string]any, error) {
	if id == "" {
		return nil, errors.New("taskId is required")
	}
	if limit <= 0 {
		limit = 20
	}
	runs, err := e.ListRuns(ctx, id, min(limit, AgentPageSize))
	if err != nil {
		return nil, err
	}
	return map[string]any{"taskId": id, "runs": runs, "count": len(runs)}, nil
}

func (e *Engine) ListTasks(ctx context.Context, f TaskFilter) ([]Task, error) {
	return taskWork(e, ctx, func(ctx context.Context) ([]Task, error) {
		list, err := e.store.ListTasks(ctx, f)
		if err == nil && f.WithProgress {
			e.store.AttachMiningProgress(ctx, list)
		}
		return list, err
	})
}
func (e *Engine) GetTask(ctx context.Context, id string) (Task, error) {
	return taskWork(e, ctx, func(ctx context.Context) (Task, error) { return e.store.GetTask(ctx, id) })
}
func (e *Engine) ListEdges(ctx context.Context, id string) ([]TaskEdge, error) {
	return taskWork(e, ctx, func(ctx context.Context) ([]TaskEdge, error) { return e.store.ListEdges(ctx, id) })
}
func (e *Engine) ListRecentPulses(ctx context.Context, goal string, limit int) ([]TaskPulse, error) {
	return taskWork(e, ctx, func(ctx context.Context) ([]TaskPulse, error) { return e.store.ListRecentPulses(ctx, goal, limit) })
}
func (e *Engine) ListRuns(ctx context.Context, id string, limit int) ([]TaskRun, error) {
	return taskWork(e, ctx, func(ctx context.Context) ([]TaskRun, error) { return e.store.ListRuns(ctx, id, limit) })
}
func (e *Engine) ListLogs(ctx context.Context, id string, limit int) ([]TaskLog, error) {
	return taskWork(e, ctx, func(ctx context.Context) ([]TaskLog, error) { return e.store.ListLogs(ctx, id, limit) })
}
func (e *Engine) ListLessons(ctx context.Context, id string, limit int) ([]TaskLesson, error) {
	return taskWork(e, ctx, func(ctx context.Context) ([]TaskLesson, error) { return e.store.ListLessons(ctx, id, limit) })
}
func (e *Engine) ListRevisions(ctx context.Context, id string, limit int) ([]TaskRevision, error) {
	return taskWork(e, ctx, func(ctx context.Context) ([]TaskRevision, error) { return e.store.ListRevisions(ctx, id, limit) })
}
func (e *Engine) DailyLossMicroUSD(ctx context.Context, id string, since int64) (int64, error) {
	return taskWork(e, ctx, func(ctx context.Context) (int64, error) { return e.store.DailyLossMicroUSD(ctx, id, since) })
}
