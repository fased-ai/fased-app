package automation

import (
	"context"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/worldintel"
)

func TestNewsRevisionReceiptRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		s.SetNotifyHook(func(context.Context, Notification) string { t.Error("external send"); return "" })
		return s
	}
	s := open()
	defer s.Close()
	original := worldintel.StreamEvent{Type: "event", Event: &worldintel.IntelEvent{ID: "original", SourceID: "wire", StoryID: "story", Title: "initial", Urgency: 1, Untrusted: true}}
	if err := s.ProjectNewsEvent(ctx, original); err != nil {
		t.Fatal(err)
	}
	read := func() Notification {
		t.Helper()
		list, err := s.ListNotifications(ctx, NotificationFilter{})
		if err != nil || len(list.Notifications) != 1 {
			t.Fatal("receipt count", len(list.Notifications), err)
		}
		return list.Notifications[0]
	}
	n := read()
	if _, err := s.MarkNotificationsRead(ctx, n.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.store.updateNotificationDelivery(ctx, n.ID, "unknown"); err != nil {
		t.Fatal(err)
	}
	prefs := DefaultNotificationPreferences()
	p := prefs.Engines[SourceNews]
	p.Enabled = false
	prefs.Engines[SourceNews] = p
	if _, err := s.SaveNotificationPreferences(ctx, prefs); err != nil {
		t.Fatal(err)
	}
	revision := func(root, source, phase, title string, number int64) error {
		e := worldintel.IntelEvent{ID: title, SourceID: source, StoryID: "story", Title: title, Phase: phase, IsHistorical: phase == "retracted"}
		return s.projectNews(ctx, worldintel.StreamEvent{Type: "event", Event: &e}, root, number)
	}
	if _, err := s.store.db.Exec("CREATE TRIGGER fail_projection BEFORE UPDATE OF title ON notifications BEGIN SELECT RAISE(ABORT,'fault'); END"); err != nil {
		t.Fatal(err)
	}
	if err := revision("original", "wire", "corrected", "update", 1); err == nil {
		t.Fatal("accepted partial revision")
	}
	if _, err := s.store.db.Exec("DROP TRIGGER fail_projection"); err != nil {
		t.Fatal(err)
	}
	if err := revision("original", "wire", "corrected", "update", 1); err != nil || !strings.Contains(read().Title, "update") {
		t.Fatal("revision retry", err)
	}
	if err := revision("original", "wire", "retracted", "withdrawal", 2); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	if _, err := s.SaveNotificationPreferences(ctx, DefaultNotificationPreferences()); err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct {
		source string
		number int64
	}{{"wire", 1}, {"wire", 2}, {"other", 3}} {
		if err := revision("original", v.source, "corrected", "stale", v.number); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ProjectNewsEvent(ctx, original); err != nil {
		t.Fatal(err)
	}
	got := read()
	if got.ID != n.ID || !got.Read || got.DeliveryStatus != "unknown" || got.CreatedAt != n.CreatedAt || got.Urgency != 0 || got.DedupeKey != "news:original" || !strings.Contains(got.Title, "Retracted") || !strings.Contains(got.MetadataJSON, `"revision":2`) {
		t.Fatal("lost withdrawal", got)
	}
	if _, err := s.ClearNotifications(ctx, SourceNews); err != nil {
		t.Fatal(err)
	}
	if err := s.ProjectNewsEvent(ctx, original); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ListNotifications(ctx, NotificationFilter{}); err != nil || len(list.Notifications) != 0 {
		t.Fatal("resurrected withdrawn alert", err)
	}
}

func TestNewsPollingExcludesRevisions(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), IntelEvents: func(context.Context, worldintel.EventFilter) ([]worldintel.IntelEvent, error) {
		return []worldintel.IntelEvent{{ID: "one", Phase: "corrected", Urgency: 1}, {ID: "two", Phase: "retracted", Urgency: 1}, {ID: "three", IsHistorical: true, Urgency: 1}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	result, err := s.evaluateCondition(t.Context(), Trigger{Kind: KindNews}, false, false)
	if err != nil || result.matched {
		t.Fatal("revised evidence matched", err)
	}
}
