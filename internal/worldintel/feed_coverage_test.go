package worldintel

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// A second feed can fill a known omission without repairing the first
// publisher's coverage. Charge the copy and failed poll to the comparison.
func TestOptionalFeedCoverageCost(t *testing.T) {
	const primary, candidate = "fed-press", "bis-speeches"
	const shared = "Federal Reserve announces emergency liquidity facility for Treasury dealers"
	const missed = "Central banks publish cross-border payment settlement standards"
	start := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	item := func(title, link string, published time.Time) string {
		return fmt.Sprintf("<item><title>%s</title><link>%s</link><pubDate>%s</pubDate></item>", title, link, published.Format(time.RFC1123Z))
	}
	feed := func(items string) string {
		return `<rss version="2.0"><channel><title>Fixture</title>` + items + "</channel></rss>"
	}
	const originalURL = "https://www.federalreserve.gov/fixture/lead"
	const mirrorURL = "https://www.bis.org/fixture/copy"
	const extraURL = "https://www.bis.org/fixture/extra"
	lead := feed(item(shared, originalURL, start))
	copyItem := item(shared, mirrorURL, start)
	extra := item(missed, extraURL, start.Add(4*time.Minute))
	for _, tc := range []struct {
		name, body string
		unique     int
	}{
		{"baseline", "", 1},
		{"copy only", feed(copyItem), 1},
		{"copy and missed", feed(copyItem + extra), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			now := start
			var attempts, bodyBytes int
			var endpoint string
			var status int
			var payload string
			s, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, HTTPTransport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.String() != endpoint {
					return nil, fmt.Errorf("unexpected poll %s", r.URL)
				}
				attempts++
				bodyBytes += len(payload)
				return httpResp(status, payload), nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			poll := func(id string, code int, body string, want int) SourceConfig {
				t.Helper()
				src, err := s.ToggleSourceEnabled(ctx, id, true)
				if err != nil {
					t.Fatal(err)
				}
				endpoint, status, payload = src.Endpoint, code, body
				before := attempts
				src, result, err := s.RetrySource(ctx, id)
				if err != nil || attempts != before+1 || result.EventCount != want || (len(result.Errors) > 0) != (code != 200) {
					t.Fatalf("%s: attempts=%d result=%+v err=%v", id, attempts-before, result, err)
				}
				return src
			}
			poll(primary, 200, lead, 1)
			now = start.Add(5 * time.Minute)
			failed := poll(primary, 503, "unavailable", 0)
			if failed.NextRetryAt <= now.Unix() || failed.LastError == "" {
				t.Fatal("missing outage evidence")
			}
			baselineBytes := bodyBytes
			if tc.body != "" {
				poll(candidate, 200, tc.body, tc.unique)
			}
			now = now.Add(15 * time.Second)
			sources, err := s.ListSources(ctx)
			if err != nil {
				t.Fatal(err)
			}
			state := map[string]SourceConfig{}
			for _, src := range sources {
				state[src.ID] = src
			}
			gap := state[primary]
			if gap.HealthState != "cooldown" || gap.FreshnessStatus != "cooldown" || gap.NextRetryAt != failed.NextRetryAt {
				t.Fatalf("lost primary gap: %s %s retry=%d", gap.HealthState, gap.FreshnessStatus, gap.NextRetryAt)
			}
			expected := map[string]string{originalURL: primary}
			wantCalls := 2
			if tc.body != "" {
				wantCalls++
				expected[mirrorURL] = candidate
				if src := state[candidate]; src.FreshnessStatus != "fresh" || src.AgeSeconds != 15 {
					t.Fatalf("candidate %s age=%d", src.FreshnessStatus, src.AgeSeconds)
				}
			}
			if tc.unique == 2 {
				expected[extraURL] = candidate
			}
			events, err := s.ListEvents(ctx, EventFilter{})
			if err != nil || len(events) != len(expected) {
				t.Fatalf("receipts=%d err=%v", len(events), err)
			}
			for _, ev := range events {
				age := now.Unix() - ev.PublishedAt
				wantAge := int64(315)
				if ev.URL == extraURL {
					wantAge = 75
				}
				if expected[ev.URL] != ev.SourceID || ev.SourceName != state[ev.SourceID].Name || !ev.LinkVerified || age != wantAge || ev.IsHistorical != (ev.URL == mirrorURL) {
					t.Fatalf("provenance %q %q verified=%t age=%d historical=%t", ev.SourceID, ev.URL, ev.LinkVerified, age, ev.IsHistorical)
				}
				delete(expected, ev.URL)
			}
			stories, err := s.ListStories(ctx, StoryFilter{})
			if err != nil || len(stories) != tc.unique || len(expected) != 0 {
				t.Fatalf("distinct=%d missing=%v err=%v", len(stories), expected, err)
			}
			mentions := map[string]int{shared: 1}
			if tc.body != "" {
				mentions[shared]++
			}
			if tc.unique == 2 {
				mentions[missed] = 1
			}
			for _, st := range stories {
				if st.UniquePublishers != 1 || mentions[st.Title] == 0 || st.MentionCount != mentions[st.Title] {
					t.Fatalf("unexpected story %q: publishers=%d mentions=%d", st.Title, st.UniquePublishers, st.MentionCount)
				}
				delete(mentions, st.Title)
			}
			if attempts != wantCalls || baselineBytes != len(lead)+len("unavailable") || bodyBytes-baselineBytes != len(tc.body) {
				t.Fatalf("attempts=%d bytes=%d", attempts, bodyBytes)
			}
			t.Logf("requests=%d (+%d) response bodies=%d B (+%d) receipts=%d distinct=%d/2 primary=%s", attempts, attempts-2, bodyBytes, bodyBytes-baselineBytes, len(events), len(stories), gap.FreshnessStatus)
		})
	}
}
