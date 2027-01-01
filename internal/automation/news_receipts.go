package automation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/worldintel"
)

// Old producers have no revision fields. Only genuine originals may use
// that representation. Transport sequence and timestamps are not revisions.
type newsVersion interface {
	RootEventID() string
	RevisionNumber() int64
}

func revisedPhase(phase string) bool {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "corrected", "retracted", "superseded":
		return true
	}
	return false
}

func OriginalNewsEvent(e worldintel.IntelEvent) bool {
	if e.ID == "" || e.IsHistorical || revisedPhase(e.Phase) {
		return false
	}
	v, ok := any(e).(newsVersion)
	return !ok || v.RevisionNumber() == 0 && v.RootEventID() == e.ID
}

func OriginalNewsStory(s worldintel.CanonicalStory) bool {
	if s.IsHistorical || revisedPhase(s.Phase) {
		return false
	}
	v, ok := any(s).(interface{ RootStoryID() string })
	return !ok || v.RootStoryID() == s.StoryID
}

// ProjectNewsEvent is the inbox projection only. Revisions never pass through
// RecordNotification, which may initiate outbound delivery.
func (s *Service) ProjectNewsEvent(ctx context.Context, ev worldintel.StreamEvent) error {
	if ev.Type != "event" || ev.Event == nil {
		return nil
	}
	e := *ev.Event
	if ev.Gap {
		return errors.New("news feed requires refresh")
	}
	root, revision := e.ID, int64(0)
	if v, ok := any(e).(newsVersion); ok {
		root, revision = v.RootEventID(), v.RevisionNumber()
	}
	return s.projectNews(ctx, ev, root, revision)
}

func (s *Service) projectNews(ctx context.Context, ev worldintel.StreamEvent, root string, revision int64) error {
	e := *ev.Event
	story := e.StoryID
	if ev.Story != nil {
		if ev.Story.StoryID != "" {
			story = ev.Story.StoryID
		}
		if v, ok := any(*ev.Story).(interface{ RootStoryID() string }); ok && v.RootStoryID() != "" {
			story = v.RootStoryID()
		}
	}
	if e.ID == "" || root == "" || len("news:"+root) > 160 {
		return errors.New("missing news identity")
	}
	ticker := ""
	if len(e.Tickers) != 0 {
		ticker = e.Tickers[0]
	}
	n := Notification{Source: SourceNews, Category: "breaking", EventKey: "breaking", Kind: KindNews,
		Severity: SeverityInfo, Tone: "info", Title: e.Title, Body: strings.TrimSpace(e.SourceName + " · " + e.Category),
		Ticker: ticker, ActionRoute: "news", ActionLabel: "Read", DedupeKey: "news:" + root, Urgency: e.Urgency, Untrusted: e.Untrusted}
	if e.Urgency >= .85 {
		n.Severity, n.Tone = SeverityWarn, "warn"
	}
	if revision != 0 || root != e.ID || !OriginalNewsEvent(e) || ev.Story != nil && !OriginalNewsStory(*ev.Story) {
		phase := strings.ToLower(strings.TrimSpace(e.Phase))
		if phase == "superseded" || revisedPhase(phase) && (root == e.ID || revision <= 0) {
			return errors.New("news revision requires refresh")
		}
		if e.IsHistorical && phase != "retracted" {
			return nil
		}
		if phase != "corrected" && phase != "retracted" || revision <= 0 || root == e.ID || e.SourceID == "" {
			return errors.New("news revision requires refresh")
		}
		if phase == "retracted" {
			n.Title, n.Severity, n.Tone, n.Urgency = "Retracted · "+e.Title, SeverityInfo, "info", 0
		} else {
			n.Title = "Corrected · " + e.Title
		}
		changed, err := s.store.reviseNews(ctx, n, e.SourceID, story, e.ID, phase, revision)
		if changed && err == nil {
			s.PublishStream(StreamEvent{Type: "notifications_changed", Source: SourceNews})
		}
		return err
	}
	prefs, err := s.GetNotificationPreferences(ctx)
	if err != nil {
		return err
	}
	minUrgency := prefs.Engines[SourceNews].MinUrgency
	if minUrgency <= 0 {
		minUrgency = .75
	}
	if e.Urgency < minUrgency {
		return nil
	}
	meta, err := json.Marshal(map[string]string{"sourceId": e.SourceID, "storyId": story, "eventId": e.ID})
	if err != nil {
		return err
	}
	n.MetadataJSON = string(meta)
	_, err = s.RecordNotification(ctx, n)
	return err
}

// Remember revisions even when the original was filtered or cleared. Late
// originals must not recreate a withdrawn alert after restart.
func (st *store) reviseNews(ctx context.Context, n Notification, source, story, event, phase string, revision int64) (bool, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO news_revisions(receipt,source_id,story_id,revision)
		SELECT ?1,?2,?3,?4 WHERE NOT EXISTS (
			SELECT 1 FROM notifications WHERE dedupe_key=?1 AND json_valid(metadata_json)
			AND coalesce(json_extract(metadata_json,'$.sourceId'),'') NOT IN ('',?2))
		ON CONFLICT(receipt) DO UPDATE SET revision=excluded.revision
		WHERE news_revisions.source_id=excluded.source_id AND news_revisions.revision < excluded.revision`, n.DedupeKey, source, story, revision)
	if err != nil {
		return false, err
	}
	if count, err := res.RowsAffected(); err != nil || count == 0 {
		return false, err
	}
	res, err = tx.ExecContext(ctx, `UPDATE notifications SET title=?,body=?,ticker=?,severity=?,tone=?,urgency=?,untrusted=1,
		metadata_json=json_set(metadata_json,'$.sourceId',?,'$.eventId',?,'$.phase',?,'$.revision',?)
		WHERE source=? AND kind=? AND dedupe_key=? AND trigger_id=''`,
		clampText(n.Title, 180), clampText(n.Body, 800), clampText(n.Ticker, 32), n.Severity, n.Tone, n.Urgency, source, event, phase, revision, SourceNews, KindNews, n.DedupeKey)
	if err != nil {
		return false, err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return count > 0, tx.Commit()
}
