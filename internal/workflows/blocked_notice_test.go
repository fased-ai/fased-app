package workflows

import (
	"context"
	"testing"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/tasks"
)

func TestBlockedObservationInboxOnly(t *testing.T) {
	ctx := t.Context()
	svc, err := automation.NewService(automation.Config{DataDir: t.TempDir(), RunNoticeChannels: func(context.Context, string) []string { return []string{"telegram"} }, OnNotify: func(context.Context, automation.Notification) string {
		t.Error("unexpected outbound attempt")
		return "failed"
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	prefs := automation.DefaultNotificationPreferences()
	prefs.Engines[automation.SourceTasks].Events[automation.TaskRunEvent] = true
	if _, err = svc.SaveNotificationPreferences(ctx, prefs); err != nil {
		t.Fatal(err)
	}
	rt := Runtime{Notifications: func() (*automation.Service, error) { return svc, nil }}
	e, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	_, err = e.CreateTask(ctx, tasks.Task{Name: "Risk", Status: tasks.StatusActive, GoalDomain: tasks.GoalTrading, ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "market.trade"}, ExecMode: tasks.ExecStandalone, Constraints: tasks.TaskConstraints{DailyLossCapUSD: 5}})
	if err != nil {
		t.Fatal(err)
	}
	events, stop := e.Subscribe()
	defer stop()
	if e.Observe(ctx, tasks.Observation{Topic: "market.trade", Source: "market:fixture", Timestamp: 100, Payload: []byte("{}")}) != 1 {
		t.Fatal("missing admission")
	}
	e.Stop()
	for len(events) > 0 {
		hint := <-events
		if hint.Event == tasks.RunCompleted {
			if err = e.DeliverNotices(ctx, &hint, rt.ProjectRunNotice); err != nil {
				t.Fatal(err)
			}
		}
	}
	list, err := svc.ListNotifications(ctx, automation.NotificationFilter{})
	if err != nil || len(list.Notifications) != 1 {
		t.Fatal("missing blocked notice", err)
	}
	n := list.Notifications[0]
	if n.Tone != "warn" || n.DeliveryStatus != "unknown" || n.Severity != automation.SeverityWarn {
		t.Fatal("expected local warning", n.Tone, n.DeliveryStatus)
	}
}
