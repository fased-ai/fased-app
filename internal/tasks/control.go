package tasks

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ClearKill holds the task read lock through release so a concurrent edit
// cannot introduce a survivor between the check and the wakeup.
func (e *Engine) ClearKill(ctx context.Context) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	e.store.mu.RLock()
	defer e.store.mu.RUnlock()
	var active bool
	if err := e.store.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM tasks WHERE status=?)", string(StatusActive)).Scan(&active); err != nil {
		return err
	}
	if active {
		return errors.New("active tasks remain after stop")
	}
	e.killed.Store(false)
	e.signalWake()
	return nil
}

// DraftInput is the form shared by reviewed Chat and MCP task proposals.
type DraftInput struct {
	Name           string         `json:"name"`
	GoalDomain     string         `json:"goalDomain"`
	GoalObjective  string         `json:"goalObjective"`
	TemplateID     string         `json:"templateId"`
	ScheduleKind   string         `json:"scheduleKind"`
	IntervalSec    int64          `json:"intervalSec"`
	ExecMode       string         `json:"execMode"`
	ApprovalPolicy string         `json:"approvalPolicy"`
	PersonaID      string         `json:"personaId"`
	StrategyID     string         `json:"strategyId"`
	ScriptID       string         `json:"scriptId"`
	Venue          string         `json:"venue"`
	Symbol         string         `json:"symbol"`
	AccountID      string         `json:"accountId"`
	AIProvider     string         `json:"aiProvider"`
	AIModel        string         `json:"aiModel"`
	WorkflowGraph  *WorkflowGraph `json:"workflowGraph,omitempty"`
}

func (a DraftInput) Reviewed() (DraftInput, error) {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return a, errors.New("task name is required")
	}
	if a.WorkflowGraph != nil {
		if err := ValidateWorkflowGraph(a.WorkflowGraph); err != nil {
			return a, err
		}
	}
	return a, nil
}

func (eng *Engine) SaveDraft(ctx context.Context, a DraftInput, tainted bool) (Task, error) {
	approvalPolicy := ApprovalPolicy(strings.TrimSpace(a.ApprovalPolicy))
	if tainted {
		approvalPolicy = ApprovalManual
	}
	overrides := Task{
		Name:           a.Name,
		GoalDomain:     GoalDomain(strings.TrimSpace(a.GoalDomain)),
		GoalObjective:  a.GoalObjective,
		ScheduleKind:   ScheduleKind(strings.TrimSpace(a.ScheduleKind)),
		ScheduleSpec:   ScheduleSpec{IntervalSec: a.IntervalSec},
		ExecMode:       ExecMode(strings.TrimSpace(a.ExecMode)),
		ApprovalPolicy: approvalPolicy,
		ExecutionBinding: ExecutionBinding{
			Venue:     strings.TrimSpace(a.Venue),
			Symbol:    strings.ToUpper(strings.TrimSpace(a.Symbol)),
			AccountID: strings.TrimSpace(a.AccountID),
		},
		Attachments: TaskAttachments{
			PersonaID:  a.PersonaID,
			StrategyID: a.StrategyID,
			ScriptID:   strings.TrimSpace(a.ScriptID),
			AIProvider: strings.TrimSpace(a.AIProvider),
			AIModel:    strings.TrimSpace(a.AIModel),
		},
		WorkflowGraph: a.WorkflowGraph,
		Status:        StatusDraft,
		Tainted:       tainted,
		CreatedVia:    "chat",
	}
	if strings.TrimSpace(a.TemplateID) != "" {
		return eng.InstantiateTemplate(ctx, strings.TrimSpace(a.TemplateID), overrides)
	}
	return eng.CreateTask(ctx, overrides)
}

type Control struct {
	paperStrategy bool
	quickSession  string
	ownerPanel    bool       // internal only, never accepted from a serialized control
	TaskID        string     `json:"taskId"`
	Action        string     `json:"action"`
	Reason        string     `json:"reason"`
	Policy        string     `json:"policy,omitempty"`
	Status        TaskStatus `json:"status,omitempty"`
}

func (a Control) normalized() (Control, error) {
	a.TaskID = strings.TrimSpace(a.TaskID)
	a.Action = strings.ToLower(strings.TrimSpace(a.Action))
	a.Reason = strings.TrimSpace(a.Reason)
	if a.TaskID == "" {
		return a, errors.New("taskId is required")
	}
	switch a.Action {
	case "activate", "pause", "stop", "run_now":
	default:
		return a, errors.New("action must be activate, pause, stop, or run_now")
	}
	return a, nil
}

// ReviewControl captures the exact revision and grant observed by the reviewer.
func (e *Engine) ReviewControl(ctx context.Context, a Control) (Control, Task, error) {
	a, err := a.normalized()
	if err != nil {
		return a, Task{}, err
	}
	t, err := e.GetTask(ctx, a.TaskID)
	if err != nil {
		return a, t, err
	}
	if a.Action == "activate" && t.Status != StatusActive && t.GoalDomain != GoalMining {
		if err = e.store.pinScripts(ctx, &t); err != nil {
			return a, t, err
		}
	}
	a.Status = t.Status
	a.Policy = ComputeTaskPolicyHash(t)
	return a, t, nil
}

type ControlResult struct {
	Status string   `json:"status"`
	Task   *Task    `json:"task,omitempty"`
	Run    *TaskRun `json:"run,omitempty"`
}

func (e *Engine) ApplyControl(ctx context.Context, a Control, tainted bool) (ControlResult, error) {
	var out ControlResult
	a, err := a.normalized()
	if err != nil {
		return out, err
	}
	if a.Reason == "" {
		a.Reason = "agent approved action"
	}
	var t Task
	switch a.Action {
	case "activate":
		if tainted {
			return out, errors.New("task activation requires explicit owner step-up in the Tasks panel")
		}
		t, err = e.transition(ctx, a.TaskID, StatusActive, "", &a)
		out.Status = "activated"
	case "pause":
		t, err = e.transition(ctx, a.TaskID, StatusPaused, a.Reason, &a)
		out.Status = "paused"
	case "stop":
		t, err = e.transition(ctx, a.TaskID, StatusStopped, a.Reason, &a)
		out.Status = "stopped"
	case "run_now":
		r, err := e.RunTaskNow(ctx, a.TaskID, RunInput{TriggerSource: "agent_approved", queuedPolicy: a.Policy})
		if err != nil {
			return out, err
		}
		return ControlResult{Status: "triggered", Run: &r}, nil
	}
	if err != nil {
		return ControlResult{}, err
	}
	out.Task = &t
	return out, nil
}

// ControlFromTelegram authorizes only pause and resume, and checks the
// reviewed revision again at the transition. There is no remote run or stop.
func (e *Engine) ControlFromTelegram(ctx context.Context, action, id, reason string) (ControlResult, error) {
	if action != "activate" && action != "pause" {
		return ControlResult{}, errors.New("unsupported Telegram task action")
	}
	a, _, err := e.ReviewControl(ctx, Control{Action: action, TaskID: id, Reason: reason})
	if err != nil {
		return ControlResult{}, err
	}
	return e.ApplyControl(ctx, a, false)
}

func (e *Engine) DraftFromTelegram(ctx context.Context, templateID string) (Task, error) {
	return e.InstantiateTemplate(ctx, templateID, Task{Status: StatusDraft, CreatedVia: "telegram"})
}

// ActivateReviewed is the owner panel path after authentication. The store
// compares the pinned script digests, revision and status under its write lock.
func (e *Engine) ActivateReviewed(ctx context.Context, review Control) (Task, error) {
	if review.Action != "activate" || review.Policy == "" {
		return Task{}, errors.New("missing activation review")
	}
	review.ownerPanel = true
	return e.transition(ctx, review.TaskID, StatusActive, "", &review)
}

// PrepareEdit carries the existing deployment identity across owner authentication.
func (e *Engine) PrepareEdit(ctx context.Context, in Task) (Task, error) {
	cur, err := e.GetTask(ctx, in.ID)
	if err != nil {
		return Task{}, err
	}
	if in.Status == "" {
		in.Status = cur.Status
	}
	if in.GoalDomain == "" {
		in.GoalDomain = cur.GoalDomain
	}
	if in.ApprovalPolicy == "" {
		in.ApprovalPolicy = cur.ApprovalPolicy
	}
	in.Tainted = in.Tainted || cur.Tainted
	if in.PolicyHash == "" {
		in.PolicyHash = cur.PolicyHash
	}
	return in, nil
}

func (e *Engine) SaveEdit(ctx context.Context, in Task) (Task, error) {
	return e.saveEdit(ctx, in, "")
}

func (e *Engine) saveEdit(ctx context.Context, in Task, expected TaskStatus) (Task, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return Task{}, err
	}
	defer done()
	t, err := e.store.updateTask(ctx, in, expected)
	if err != nil {
		return Task{}, err
	}
	if t.Status != StatusActive && t.GoalDomain != GoalMining {
		e.cancelTaskRuns(t.ID)
	}
	e.publish(TaskEvent{Event: "task.updated", TaskID: t.ID, Task: &t})
	return t, nil
}

// PauseForScript invalidates every dependent task, including those beyond
// the dashboard page. Use the same script set as deployment grant checks.
func (e *Engine) PauseForScript(ctx context.Context, scriptID string) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	s := e.store
	list, err := s.listMatchingTasks(ctx, TaskFilter{})
	if err != nil {
		return err
	}
	var failures []error
	for _, tk := range list {
		if tk.GoalDomain == GoalMining {
			continue
		}
		for id := range tk.scripts() {
			if !strings.EqualFold(id, scriptID) {
				continue
			}
			tk.Tainted = true
			tk.ApprovalPolicy = ApprovalManual
			if tk.Status == StatusActive {
				tk.Status = StatusPaused
				tk.LastError = "bound script overwritten by Hub package; owner re-review required"
			}
			if _, err := e.SaveEdit(ctx, tk); err != nil {
				failures = append(failures, err)
			}
			break
		}
	}
	return errors.Join(failures...)
}

// GraphEdit binds a proposed DAG to the exact deployment seen in the preview.
type GraphEdit struct {
	TaskID string        `json:"taskId"`
	Graph  WorkflowGraph `json:"graph"`
	Note   string        `json:"note,omitempty"`
	Policy string        `json:"policyHash,omitempty"`
	Status TaskStatus    `json:"status,omitempty"`
}

func (e *Engine) graphTask(ctx context.Context, a GraphEdit) (Task, error) {
	if err := ValidateWorkflowGraph(&a.Graph); err != nil {
		return Task{}, err
	}
	t, err := e.GetTask(ctx, strings.TrimSpace(a.TaskID))
	if err != nil {
		return Task{}, err
	}
	if a.Policy != "" && a.Policy != t.PolicyHash || a.Status != "" && a.Status != t.Status {
		return Task{}, errors.New("workflow changed, reload before saving")
	}
	t.WorkflowGraph = &a.Graph
	return t, t.validateExecutionTarget()
}

func (e *Engine) ReviewGraph(ctx context.Context, a GraphEdit) (GraphEdit, error) {
	t, err := e.graphTask(ctx, a)
	if err != nil {
		return GraphEdit{}, err
	}
	a.TaskID, a.Policy, a.Status = t.ID, t.PolicyHash, t.Status
	return a, nil
}

func (e *Engine) ApplyGraphReview(ctx context.Context, a GraphEdit, tainted bool) (Task, error) {
	if a.Policy == "" || a.Status == "" {
		return Task{}, errors.New("missing workflow edit review")
	}
	t, err := e.graphTask(ctx, a)
	if err != nil {
		return Task{}, err
	}
	t.Tainted = t.Tainted || tainted
	if t.Tainted || t.Status == StatusActive {
		t.ApprovalPolicy = ApprovalManual
	}
	if t.Status == StatusActive {
		t.Status = StatusPaused
		t.LastError = "workflow edited by agent, review required"
	}
	return e.saveEdit(ctx, t, a.Status)
}

func (e *Engine) SaveWorkflowGraph(ctx context.Context, id string, graph WorkflowGraph, policy string) (Task, error) {
	t, err := e.graphTask(ctx, GraphEdit{TaskID: id, Graph: graph, Policy: policy})
	if err != nil {
		return Task{}, err
	}
	return e.saveEdit(ctx, t, t.Status)
}

func (e *Engine) DeleteTask(ctx context.Context, id string) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	if err = e.store.DeleteTask(ctx, id); err == nil {
		e.cancelTaskRuns(id)
	}
	return err
}
func (e *Engine) DeleteEdge(ctx context.Context, id, edge string) error {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return err
	}
	defer done()
	return e.store.DeleteEdge(ctx, id, edge)
}
func (e *Engine) AddEdge(ctx context.Context, edge TaskEdge) (TaskEdge, error) {
	return taskWork(e, ctx, func(ctx context.Context) (TaskEdge, error) { return e.store.AddEdge(ctx, edge) })
}
func (e *Engine) RejectRevision(ctx context.Context, id, rev string) (TaskRevision, error) {
	return taskWork(e, ctx, func(ctx context.Context) (TaskRevision, error) { return e.store.RejectRevision(ctx, id, rev) })
}

// SelectRevision changes the reviewed draft and invalidates running work.
func (e *Engine) SelectRevision(ctx context.Context, taskID, revID string, rollback bool) (Task, TaskRevision, error) {
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return Task{}, TaskRevision{}, err
	}
	defer done()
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
