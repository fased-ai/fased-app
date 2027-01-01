package automation

import (
	"context"
	"testing"
)

func TestNoticeDeliveryReceiptRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), RunNoticeChannels: func(context.Context, string) []string { return []string{"telegram"} }}
	calls := 0
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		s.SetNotifyHook(func(_ context.Context, n Notification) string {
			calls++
			var status string
			if err := s.store.db.QueryRow("SELECT delivery_status FROM notifications WHERE id=?", n.ID).Scan(&status); err != nil || status != "unknown" {
				t.Error("missing pre-send marker", status, err)
			}
			return "sent"
		})
		return s
	}
	s := open()
	defer s.Close()
	n := Notification{Source: SourceTasks, Kind: "task", EventKey: "failures", Title: "Synthetic failure", DedupeKey: "task-run:fixture"}
	if _, err := s.store.db.Exec("CREATE TRIGGER fail_ack BEFORE UPDATE OF delivery_status ON notifications WHEN NEW.delivery_status='telegram:sent' BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
		t.Fatal(err)
	}
	saved, err := s.RecordNotification(ctx, n)
	if err == nil || saved.ID == "" || saved.DeliveryStatus != "unknown" || calls != 1 {
		t.Error("failed acknowledgement reported success", saved.DeliveryStatus, calls, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	got, err := s.RecoverNotification(ctx, n)
	if err != nil || got.ID != saved.ID || got.DeliveryStatus != "unknown" || calls != 1 {
		t.Error("recovered ambiguous delivery", got.DeliveryStatus, calls, err)
	}
	for _, want := range []int{1, 0} {
		if changed, err := s.MarkNotificationsRead(ctx, got.ID, false); err != nil || changed != want {
			t.Error("read transitions", changed, want, err)
		}
	}
	if _, err := s.store.db.Exec("CREATE TRIGGER fail_claim BEFORE UPDATE OF delivery_status ON notifications WHEN NEW.delivery_status='unknown' BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
		t.Fatal(err)
	}
	n.DedupeKey = "task-run:another"
	if _, err := s.RecordNotification(ctx, n); err == nil || calls != 1 {
		t.Error("sent without durable claim", calls, err)
	}
}

func TestNoticeCancellationKeepsConfirmedDelivery(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	s.SetNotifyHook(func(context.Context, Notification) string {
		calls++
		cancel()
		return "sent"
	})
	n, err := s.RecordNotification(ctx, Notification{Source: SourceTrade, Kind: "trade", Title: "Synthetic notice"})
	if err != nil || n.DeliveryStatus != "telegram:sent,webhook-permission-changed" && n.DeliveryStatus != "telegram:sent" {
		t.Fatal(n.DeliveryStatus, err)
	}
	if err := s.deliverNotification(t.Context(), &n, true, false, nil); err == nil || calls != 1 {
		t.Fatal("repeated delivery", calls, err)
	}
	got, err := s.ListNotifications(t.Context(), NotificationFilter{})
	if err != nil || len(got.Notifications) != 1 || got.Notifications[0].DeliveryStatus != n.DeliveryStatus {
		t.Fatal("lost acknowledgement", err)
	}
}
