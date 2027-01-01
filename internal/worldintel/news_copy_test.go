package worldintel

import (
	"testing"
	"time"
)

func TestNewsSyndicatedRevisionPublication(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	now := time.Unix(1800000000, 0)
	open := func() *Service {
		s, err := NewService(Config{DataDir: dir, Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	defer func() { s.Close() }()
	ch, stop := s.Subscribe(StreamFilter{})
	defer func() { stop() }()
	const title = "Federal Reserve announces emergency rate increase on Wednesday"
	ingest := func(id, title string, want int) StreamEvent {
		t.Helper()
		src := SourceConfig{ID: id, Name: id, Kind: KindRSS, Endpoint: "https://" + id + ".example/feed", Tier: TierWire, Lane: LaneFast, Category: CategoryMacro}
		event := IntelEvent{ID: id + "-1", SourceID: id, SourceName: id, URL: "https://" + id + ".example/story", Title: title, Urgency: 1, PublishedAt: now.Unix(), Category: CategoryMacro}
		n, _, err := s.scoreAndStoreEventsWithSource(ctx, src, []IntelEvent{event}, true, "", now.UnixMilli())
		if err != nil || n != want || len(ch) != want {
			t.Fatalf("%s: stored=%d published=%d want=%d err=%v", id, n, len(ch), want, err)
		}
		if want == 0 {
			return StreamEvent{}
		}
		e := <-ch
		if e.Type != "event" || e.Event == nil || e.Story == nil || e.Gap {
			t.Fatal("incomplete publication")
		}
		return e
	}
	lead := ingest("wire", title, 1)
	if lead.Event.IsHistorical || lead.Event.Urgency < .75 {
		t.Fatal("missing breaking lead")
	}
	stop()
	s.Close()
	s = open()
	ch, stop = s.Subscribe(StreamFilter{})
	copy := ingest("mirror", title, 1)
	if copy.Event.ID == lead.Event.ID || copy.Story.StoryID != lead.Story.StoryID || copy.Story.MentionCount != 2 || copy.Story.UniquePublishers != 1 {
		t.Fatal("lost copy attribution")
	}
	if !copy.Event.IsHistorical || copy.Event.Urgency != 0 {
		t.Errorf("copy eligible for second alert: historical=%v urgency=%v", copy.Event.IsHistorical, copy.Event.Urgency)
	}
	for i, text := range []string{"Correction: Federal Reserve announces no emergency rate increase on Wednesday", "Retraction: Federal Reserve emergency rate report withdrawn by publisher"} {
		e := ingest("wire", text, 1)
		if e.Event.RootEventID() != lead.Event.ID || e.Event.RevisionNumber() != int64(i+1) || e.Event.Urgency != 0 || e.Story.RootStoryID() != lead.Story.StoryID {
			t.Fatal("revision escaped original receipt")
		}
		ingest("wire", text, 0)
	}
	stop()
	s.Close()
	s = open()
	ch, stop = s.Subscribe(StreamFilter{})
	ingest("mirror", title, 0)
	ingest("wire", title, 0)
	events, err := s.ListEvents(ctx, EventFilter{})
	if err != nil || len(events) != 4 {
		t.Fatalf("receipts=%d err=%v", len(events), err)
	}
	for _, e := range events {
		if e.ID == copy.Event.ID && (!e.IsHistorical || e.Urgency != 0) {
			t.Error("polling revived copy")
		}
	}
}
