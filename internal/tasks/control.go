package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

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

func ParseDraft(raw json.RawMessage) (DraftInput, error) {
	var a DraftInput
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, err
	}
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
	ownerPanel bool       // internal only, never accepted from a serialized control
	TaskID     string     `json:"taskId"`
	Action     string     `json:"action"`
	Reason     string     `json:"reason"`
	Policy     string     `json:"policy,omitempty"`
	Status     TaskStatus `json:"status,omitempty"`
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
	t, err := e.store.GetTask(ctx, a.TaskID)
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
	cur, err := e.store.GetTask(ctx, in.ID)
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
	t, err := e.store.UpdateTask(ctx, in)
	if err != nil {
		return Task{}, err
	}
	if t.Status != StatusActive && t.GoalDomain != GoalMining {
		e.cancelTaskRuns(t.ID)
	}
	e.publish(TaskEvent{Event: "task.updated", TaskID: t.ID, Task: &t})
	return t, nil
}
