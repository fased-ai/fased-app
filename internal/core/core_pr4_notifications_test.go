package core

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func TestCorePR4MiningIdleRoundSuppressionAndScopedClear(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "state")
	if err := EnsurePrivateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	ctx := context.Background()
	autoSvc, err := store.automationService()
	if err != nil {
		t.Fatal(err)
	}

	// 1. Idle rounds (Participated=false) must NOT flood the inbox.
	store.handleMiningNotificationEvent(ctx, wenmining.MiningEvent{
		Event:        "round.reveal_window",
		Cluster:      "devnet",
		RoundSlot:    100,
		Participated: false,
	})
	store.handleMiningNotificationEvent(ctx, wenmining.MiningEvent{
		Event:        "round.settled",
		Cluster:      "devnet",
		RoundSlot:    99,
		Participated: false,
	})
	list, err := autoSvc.ListNotifications(ctx, automation.NotificationFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Notifications) != 0 {
		t.Fatalf("expected 0 notifications for idle rounds, got %d", len(list.Notifications))
	}

	// 2. Participated rounds DO create inbox notifications.
	store.handleMiningNotificationEvent(ctx, wenmining.MiningEvent{
		Event:        "round.reveal_window",
		Cluster:      "devnet",
		RoundSlot:    101,
		Participated: true,
	})
	_, err = autoSvc.RecordNotification(ctx, automation.Notification{
		Source:   automation.SourceNews,
		Kind:     "news",
		Severity: automation.SeverityInfo,
		Title:    "Keep this news item",
		Body:     "Still visible after clearing mine",
		Urgency:  0.8,
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err = autoSvc.ListNotifications(ctx, automation.NotificationFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Notifications) != 2 {
		t.Fatalf("expected 2 notifications (1 participated mine + 1 news), got %d", len(list.Notifications))
	}

	// 3. ClearNotifications("mine") emits source-scoped broadcast and keeps news intact.
	ch, unsub := autoSvc.Subscribe()
	defer unsub()
	deleted, err := autoSvc.ClearNotifications(ctx, automation.SourceMine)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 mine notification deleted, got %d", deleted)
	}
	select {
	case ev := <-ch:
		if ev.Type != "notifications_cleared" || ev.Source != automation.SourceMine {
			t.Fatalf("expected notifications_cleared with source=mine, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for notifications_cleared event")
	}
	after, err := autoSvc.ListNotifications(ctx, automation.NotificationFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Notifications) != 1 || after.Notifications[0].Source != automation.SourceNews {
		t.Fatalf("expected only news notification to remain, got %+v", after.Notifications)
	}
}
