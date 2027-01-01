package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func TestNewsBridgeRefusesRevisionWithoutIdentity(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	svc, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"corrected", "retracted", "superseded", "historical"} {
		ev := worldintel.IntelEvent{ID: phase, SourceID: "publisher", StoryID: "story-" + phase, Phase: phase, Title: "not new", Urgency: 1, IsHistorical: phase == "historical"}
		s.handleWorldIntelNotificationEvent(ctx, worldintel.StreamEvent{Type: "event", Event: &ev})
	}
	for _, id := range []string{"first", "another", "first"} {
		ev := worldintel.IntelEvent{ID: id, SourceID: "publisher", StoryID: "one", Title: id, Urgency: 1, Untrusted: true}
		s.handleWorldIntelNotificationEvent(ctx, worldintel.StreamEvent{Type: "event", Event: &ev, Story: &worldintel.CanonicalStory{StoryID: "one"}})
	}
	got, err := svc.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceNews})
	if err != nil || len(got.Notifications) != 1 || got.Notifications[0].DedupeKey != "news:first" {
		t.Fatal("expected one original news alert", len(got.Notifications), err)
	}
}

func TestNewsBridgeRevisionStream(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	svc, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	send := func(payload string) {
		t.Helper()
		var e worldintel.IntelEvent
		if err := json.Unmarshal([]byte(payload), &e); err != nil {
			t.Fatal(err)
		}
		s.handleWorldIntelNotificationEvent(ctx, worldintel.StreamEvent{Type: "event", Event: &e, Story: &worldintel.CanonicalStory{StoryID: e.StoryID, Phase: e.Phase, IsHistorical: e.IsHistorical}})
	}
	const initial = `{"id":"a","sourceId":"s","storyId":"one","title":"Initial","urgency":1,"untrusted":true}`
	const correction = `{"id":"b","sourceId":"s","storyId":"two","revisionOf":"a","revision":1,"phase":"corrected","title":"Corrected","urgency":1}`
	const withdrawal = `{"id":"c","sourceId":"s","storyId":"three","revisionOf":"a","revision":2,"phase":"retracted","isHistorical":true,"title":"Withdrawn","urgency":0}`
	send(initial)
	send(correction)
	send(withdrawal)
	send(correction)
	send(initial)
	list, err := svc.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceNews})
	if err != nil || len(list.Notifications) != 1 || list.Notifications[0].DedupeKey != "news:a" {
		t.Fatal(len(list.Notifications), err)
	}
	n := list.Notifications[0]
	if _, ok := any(worldintel.IntelEvent{}).(interface{ RevisionNumber() int64 }); ok {
		if n.Urgency != 0 || !strings.Contains(n.Title, "Retracted") || !strings.Contains(n.MetadataJSON, `"revision":2`) {
			t.Fatal(n)
		}
	} else if n.Title != "Initial" {
		t.Fatal("legacy producer upgraded an unversioned event", n.Title)
	}
}
