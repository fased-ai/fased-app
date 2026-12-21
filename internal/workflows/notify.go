package workflows

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func (s Runtime) Notify(ctx context.Context, task tasks.Task, run tasks.TaskRun) {
	if len(task.ExecutionBinding.NotificationChannels) == 0 {
		return
	}
	// The hook is only a wake-up. Read the committed message and taint
	// from the same pending row used by the stream and restart recovery.
	if eng := s.LoadedTasks(); eng != nil {
		_ = eng.DeliverNotices(ctx, &tasks.TaskEvent{Event: tasks.RunCompleted, TaskID: task.ID, Run: &run}, s.ProjectRunNotice)
	}
}

// ProjectRunNotice uses one incident identity for live completion and catch-up.
func (s Runtime) ProjectRunNotice(ctx context.Context, ev tasks.TaskEvent, recovery bool) error {
	if ev.Task == nil || ev.Run == nil || ev.Run.ID == "" || ev.Run.TaskID != ev.Task.ID {
		return errors.New("invalid task notification identity")
	}
	autoSvc, err := s.Notifications()
	if err != nil {
		return err
	}
	sev := automation.SeverityInfo
	tone := "success"
	eventKey := "runs"
	category := "task_run"
	urgency := 0.55
	sound := ""
	if ev.Run.Status == "failed" {
		sev = automation.SeverityCritical
		tone = "error"
		eventKey = "failures"
		category = "task_error"
		urgency = 0.90
		sound = "error"
	} else if ev.Run.ThresholdHit {
		sev = automation.SeverityWarn
		tone = "warn"
		urgency = 0.8
	}
	body := strings.TrimSpace(ev.Run.DecisionSummary)
	if body == "" {
		body = strings.TrimSpace(ev.Run.Error)
	}
	if body == "" {
		body = fmt.Sprintf("Task %s finished (%s)", ev.Task.Name, ev.Run.Status)
	}
	record := autoSvc.RecordNotification
	if recovery {
		record = autoSvc.RecoverNotification
	}
	_, err = record(ctx, automation.Notification{
		Source:      automation.SourceTasks,
		Category:    category,
		EventKey:    eventKey,
		Kind:        "task",
		Severity:    sev,
		Tone:        tone,
		Sound:       sound,
		Title:       fmt.Sprintf("[%s] %s", strings.ToUpper(string(ev.Task.GoalDomain)), ev.Task.Name),
		Body:        body,
		ActionRoute: "tasks",
		ActionLabel: "View",
		DedupeKey:   "task-run:" + ev.Run.ID,
		Urgency:     urgency,
		Untrusted:   ev.Task.Tainted || ev.Run.Tainted,
	})

	return err
}
