package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

func (e *Engine) ReadOverview(ctx context.Context) (*TaskOverview, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	// Project only the tool fields. Both pages must describe the same commit.
	e.store.mu.RLock()
	defer e.store.mu.RUnlock()
	tx, err := e.store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	out := &TaskOverview{Tasks: []TaskSummary{}, RecentRuns: []RunSummary{}}
	tasks, err := tx.QueryContext(ctx, `SELECT id,name,exec_mode,status,schedule_kind,run_count,updated_at
 FROM tasks ORDER BY updated_at DESC,created_at DESC,id LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer tasks.Close()
	for tasks.Next() {
		var t TaskSummary
		if err := tasks.Scan(&t.ID, &t.Name, &t.Mode, &t.State, &t.Schedule, &t.Runs, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out.Tasks = append(out.Tasks, t)
	}
	if err := tasks.Err(); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT r.id,r.task_id,r.status,r.decision_summary,r.started_at
 FROM task_runs r JOIN tasks t ON t.id=r.task_id ORDER BY r.started_at DESC,r.id DESC LIMIT 10`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r RunSummary
		if err := rows.Scan(&r.ID, &r.TaskID, &r.Outcome, &r.Summary, &r.At); err != nil {
			return nil, err
		}
		out.RecentRuns = append(out.RecentRuns, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	out.ReportMeta = e.reportMeta()
	return out, nil
}

type ReflectionsReport struct {
	ReportMeta
	TaskID      string           `json:"taskId"`
	Reflections []TaskReflection `json:"reflections"`
	Revisions   []TaskRevision   `json:"revisions"`
}

func (e *Engine) ReadReflections(ctx context.Context, id string, limit int) (*ReflectionsReport, error) {
	if id == "" {
		return nil, errors.New("taskId is required")
	}
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	refs, err := e.store.ListReflections(ctx, id, limit)
	if err != nil {
		return nil, err
	}
	revs, err := e.store.ListRevisions(ctx, id, limit)
	if err != nil {
		return nil, err
	}
	return &ReflectionsReport{e.reportMeta(), id, refs, revs}, nil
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
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	lessons, err := e.store.ListLessons(ctx, id, limit)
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
