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
	if id := run.PendingApprovalID(); id != "" && s.AlertApproval != nil && run.TaskID == task.ID && run.ID != "" {
		if ap, err := s.Lookup(ctx, id); err == nil && ap.ID == id && ap.Status == "pending" {
			if order, ok := s.currentOrder(ap); ok && order.TaskID == task.ID && order.RunID == run.ID {
				ap.Tainted = ap.Tainted || task.Tainted || run.Tainted
				s.AlertApproval(ctx, ap)
			}
		}
	}
	if len(task.ExecutionBinding.NotificationChannels) == 0 {
		return
	}
	// The hook is only a wake-up. Read the committed message and taint
	// from the same pending row used by the stream and restart recovery.
	if eng := s.LoadedTasks(); eng != nil {
		_ = eng.DeliverNotices(ctx, &tasks.TaskEvent{Event: tasks.RunCompleted, TaskID: task.ID, Run: &run}, s.ProjectRunNotice)
	}
}

// ProjectRunNotice uses one incident identity for completion, emergency stop and catch-up.
func (s Runtime) ProjectRunNotice(ctx context.Context, ev tasks.TaskEvent, recovery bool) error {
	if ev.Event == tasks.TasksKilled {
		if ev.StopID == "" {
			return errors.New("missing committed stop identity")
		}
		autoSvc, err := s.Notifications()
		if err != nil {
			return err
		}
		reason := strings.TrimSpace(ev.Reason)
		if reason == "" {
			reason = "Emergency tasks kill switch activated"
		}

		_, err = autoSvc.RecordNotification(ctx, automation.Notification{
			Source:      automation.SourceTasks,
			Category:    "security",
			EventKey:    "kill_switch",
			Kind:        "kill_switch",
			Severity:    automation.SeverityCritical,
			Tone:        "error",
			Sound:       "error",
			Title:       "Tasks stopped",
			Body:        reason,
			ActionRoute: "tasks",
			ActionLabel: "Open Tasks",
			DedupeKey:   "tasks-killed:" + ev.StopID,
			Urgency:     1.0,
		})
		return err
	}
	if ev.Task == nil || ev.Run == nil || ev.Run.ID == "" || ev.Run.TaskID != ev.Task.ID {
		return errors.New("invalid task notification identity")
	}
	autoSvc, err := s.Notifications()
	if err != nil {
		return err
	}
	sev := automation.SeverityInfo
	tone := "success"
	eventKey := automation.TaskRunEvent
	category := "task_run"
	urgency := 0.55
	sound := ""
	if ev.Run.Status == "failed" || ev.Run.Status == "uncertain" {
		sev = automation.SeverityCritical
		tone = "error"
		eventKey = "failures"
		category = "task_error"
		urgency = 0.90
		sound = "error"
	} else if ev.Run.Status == "blocked" || ev.Run.ThresholdHit {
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
