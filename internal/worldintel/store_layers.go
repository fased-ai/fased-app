package worldintel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	hotRingWindowMs       = 96 * 3600 * 1000
	rawRetentionMs        = 7 * 24 * 3600 * 1000
	storyRetentionMs      = 30 * 24 * 3600 * 1000
	analysisRetentionMs   = 90 * 24 * 3600 * 1000
	maxLagSamplesPerSrc   = 64
	defaultFlushBatchWait = 500 * time.Millisecond
)

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func initNewsLayerTables(db *sql.DB) error {
	const ddl = `
CREATE TABLE IF NOT EXISTS news_raw_items (
	id TEXT PRIMARY KEY,
	source_id TEXT NOT NULL,
	body_sha256 TEXT NOT NULL,
	published_at INTEGER NOT NULL,
	received_at_ms INTEGER NOT NULL,
	url TEXT NOT NULL,
	link_verified INTEGER NOT NULL,
	lane TEXT NOT NULL,
	title TEXT NOT NULL,
	summary TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_news_raw_received ON news_raw_items(received_at_ms DESC);
CREATE INDEX IF NOT EXISTS idx_news_raw_source_url ON news_raw_items(source_id,url);
CREATE INDEX IF NOT EXISTS idx_news_raw_source_sha ON news_raw_items(source_id, body_sha256);

CREATE TABLE IF NOT EXISTS news_stories (
	story_id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	summary TEXT NOT NULL,
	primary_url TEXT NOT NULL,
	category TEXT NOT NULL,
	catalyst TEXT NOT NULL,
	region TEXT NOT NULL,
	country_code TEXT NOT NULL,
	lat REAL NOT NULL,
	lon REAL NOT NULL,
	tickers_json TEXT NOT NULL,
	importance INTEGER NOT NULL,
	credibility INTEGER NOT NULL,
	phase TEXT NOT NULL,
	velocity REAL NOT NULL,
	velocity_trend TEXT NOT NULL,
	unique_publishers INTEGER NOT NULL,
	mention_count INTEGER NOT NULL,
	publishers_json TEXT NOT NULL,
	event_ids_json TEXT NOT NULL,
	first_seen_ms INTEGER NOT NULL,
	last_seen_ms INTEGER NOT NULL,
	published_at INTEGER NOT NULL,
	received_at_ms INTEGER NOT NULL,
	lane TEXT NOT NULL,
	sentiment TEXT NOT NULL,
	is_opinion INTEGER NOT NULL,
	is_historical INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_news_stories_recent ON news_stories(last_seen_ms DESC, importance DESC);
CREATE INDEX IF NOT EXISTS idx_news_stories_cat ON news_stories(category, last_seen_ms DESC);

CREATE TABLE IF NOT EXISTS news_revisions (
    event_id TEXT PRIMARY KEY,
    story_id TEXT NOT NULL UNIQUE,
    root_event_id TEXT NOT NULL,
    root_story_id TEXT NOT NULL,
    revision INTEGER NOT NULL,
    UNIQUE(root_event_id,revision)
);
CREATE INDEX IF NOT EXISTS idx_intel_event_story ON intel_events(story_id);

CREATE TABLE IF NOT EXISTS news_analyses (
	story_id TEXT PRIMARY KEY,
	materiality INTEGER NOT NULL,
	surprise INTEGER NOT NULL,
	horizon TEXT NOT NULL,
	thesis TEXT NOT NULL,
	invalidation TEXT NOT NULL,
	action TEXT NOT NULL,
	asset_impacts_json TEXT NOT NULL,
	provider TEXT NOT NULL,
	model TEXT NOT NULL,
	tokens_in INTEGER NOT NULL,
	tokens_out INTEGER NOT NULL,
	cost_micro_usd INTEGER NOT NULL,
	analyzed_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_news_analyses_time ON news_analyses(analyzed_at_ms DESC);

CREATE TABLE IF NOT EXISTS news_source_stats (
	source_id TEXT PRIMARY KEY,
	source_name TEXT NOT NULL,
	lane TEXT NOT NULL,
	tier INTEGER NOT NULL,
	items_ingested INTEGER NOT NULL,
	first_to_break_count INTEGER NOT NULL,
	lag_samples_json TEXT NOT NULL,
	median_lag_sec REAL NOT NULL,
	corroborated_count INTEGER NOT NULL,
	false_alarm_count INTEGER NOT NULL,
	avg_post_15m_move_bps REAL NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS news_engine_settings (
	key TEXT PRIMARY KEY,
	value_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS news_translations (
	item_id TEXT NOT NULL,
	target_lang TEXT NOT NULL,
	source_lang TEXT NOT NULL,
	title TEXT NOT NULL,
	summary TEXT NOT NULL,
	provider TEXT NOT NULL,
	model TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (item_id, target_lang)
);
CREATE INDEX IF NOT EXISTS idx_news_translations_created ON news_translations(created_at DESC);
`
	_, err := db.Exec(ddl)
	if err != nil {
		return err
	}
	return initOutcomeCheckpointsTable(db)
}

func upsertRawItemsTx(ctx context.Context, tx *sql.Tx, items []RawNewsItem) error {
	if len(items) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO news_raw_items
	(id, source_id, body_sha256, published_at, received_at_ms, url, link_verified, lane, title, summary)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO NOTHING
`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, it := range items {
		lane := it.Lane
		if lane == "" {
			lane = LaneBroad
		}
		result, err := stmt.ExecContext(ctx,
			it.ID, it.SourceID, it.BodySHA256, it.PublishedAt, it.ReceivedAtMs,
			it.URL, boolToInt(it.LinkVerified), lane, it.Title, it.Summary,
		)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			// ON CONFLICT DO NOTHING is safe only for the same source receipt.
			var present bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM news_raw_items
				WHERE id=? AND source_id=? AND body_sha256=?)`, it.ID, it.SourceID, it.BodySHA256).Scan(&present); err != nil {
				return err
			}
			if !present {
				return errors.New("news raw item missing or conflicting")
			}
		}
	}
	return nil
}

func (s *store) upsertRawItems(ctx context.Context, items []RawNewsItem, nowMs int64) error {
	if len(items) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := upsertRawItemsTx(ctx, tx, items); err != nil {
		return err
	}
	return tx.Commit()
}

type rawKey struct {
	published int64
	id        string
}

// Check a batch using the primary key and source indexes. Never treat a
// failed read as proof that a conflicting article can be overwritten.
func (s *store) existingRawKeys(ctx context.Context, source string, ids, shas, links []string) (map[string]rawKey, map[string]bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, nil, errors.New("worldintel store closed")
	}
	array := func(v []string) string { b, _ := json.Marshal(v); return string(b) }
	rows, err := s.reader().QueryContext(ctx, `
 SELECT 'id',id,CASE WHEN source_id=? THEN published_at ELSE 0 END,id FROM news_raw_items WHERE id IN (SELECT value FROM json_each(?))
 UNION ALL SELECT 'sha',body_sha256,0,'' FROM news_raw_items WHERE source_id=? AND body_sha256 IN (SELECT value FROM json_each(?))
 UNION ALL SELECT 'url',url,published_at,id FROM news_raw_items WHERE source_id=? AND url IN (SELECT value FROM json_each(?)) ORDER BY 3,4`,
		source, array(ids), source, array(shas), source, array(links))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	published := map[string]rawKey{}
	seen := map[string]bool{}
	for rows.Next() {
		var kind, key, id string
		var ts int64
		if err = rows.Scan(&kind, &key, &ts, &id); err != nil {
			return nil, nil, err
		}
		if kind == "sha" {
			seen[key] = true
		} else if _, have := published[kind+key]; !have {
			published[kind+key] = rawKey{ts, id}
		}
	}
	return published, seen, rows.Err()
}

// Cold start needs the secondary wire copies too, not just the selected lead.
func (s *store) restoreOrigins(r *storyRing) error {
	rows, err := s.reader().Query(`SELECT st.story_id,raw.title,raw.summary,raw.url FROM
 (SELECT story_id,event_ids_json,mention_count FROM news_stories ORDER BY last_seen_ms DESC LIMIT ?) st
 JOIN json_each(CASE WHEN json_valid(st.event_ids_json) THEN st.event_ids_json ELSE '[]' END) ids JOIN news_raw_items raw ON raw.id=ids.value WHERE st.mention_count>1`, maxStoriesRetained)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, summary, link string
		if err = rows.Scan(&id, &title, &summary, &link); err != nil {
			return err
		}
		if e := r.entries[id]; e != nil {
			e.newOrigin(title, summary, link)
		}
	}
	return rows.Err()
}

func upsertStoriesTx(ctx context.Context, tx *sql.Tx, stories []CanonicalStory) error {
	if len(stories) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO news_stories
	(story_id, title, summary, primary_url, category, catalyst, region, country_code, lat, lon,
	 tickers_json, importance, credibility, phase, velocity, velocity_trend, unique_publishers,
	 mention_count, publishers_json, event_ids_json, first_seen_ms, last_seen_ms, published_at,
	 received_at_ms, lane, sentiment, is_opinion, is_historical)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(story_id) DO UPDATE SET
	title = excluded.title,
	summary = excluded.summary,
	primary_url = CASE WHEN excluded.primary_url != '' THEN excluded.primary_url ELSE news_stories.primary_url END,
	category = excluded.category,
	catalyst = excluded.catalyst,
	tickers_json = excluded.tickers_json,
	importance = excluded.importance,
	credibility = excluded.credibility,
	phase = excluded.phase,
	velocity = excluded.velocity,
	velocity_trend = excluded.velocity_trend,
	unique_publishers = excluded.unique_publishers,
	mention_count = excluded.mention_count,
	publishers_json = excluded.publishers_json,
	event_ids_json = excluded.event_ids_json,
	last_seen_ms = excluded.last_seen_ms,
	lane = CASE WHEN excluded.lane = 'fast' THEN 'fast' ELSE news_stories.lane END,
	sentiment = excluded.sentiment,
	is_opinion = excluded.is_opinion,
	is_historical = excluded.is_historical
`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, st := range stories {
		tickBytes, _ := json.Marshal(st.Tickers)
		pubBytes, _ := json.Marshal(st.Publishers)
		evBytes, _ := json.Marshal(st.EventIDs)
		if err := requireNewsWrite(stmt.ExecContext(ctx,
			st.StoryID, st.Title, st.Summary, st.PrimaryURL, st.Category, st.Catalyst,
			st.Region, st.CountryCode, st.Lat, st.Lon, string(tickBytes),
			st.Importance, st.Credibility, st.Phase, st.Velocity, st.VelocityTrend,
			st.UniquePublishers, st.MentionCount, string(pubBytes), string(evBytes),
			st.FirstSeenMs, st.LastSeenMs, st.PublishedAt, st.ReceivedAtMs, st.Lane,
			st.Sentiment, boolToInt(st.IsOpinion), boolToInt(st.IsHistorical),
		)); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) upsertStories(ctx context.Context, stories []CanonicalStory, nowMs int64) error {
	if len(stories) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := upsertStoriesTx(ctx, tx, stories); err != nil {
		return err
	}
	return tx.Commit()
}

// persistIngestBatchTx writes raw items, canonical stories, enriched events, and aggregated
// source statistics atomically in a single SQLite transaction.
func (s *store) persistIngestBatchTx(
	ctx context.Context,
	src SourceConfig,
	rawItems []RawNewsItem,
	stories []CanonicalStory,
	events []IntelEvent,
	statDeltas []sourceStatDelta,
	nowSec int64, retired map[string]bool,
) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := upsertRawItemsTx(ctx, tx, rawItems); err != nil {
		return err
	}
	if err := upsertStoriesTx(ctx, tx, stories); err != nil {
		return err
	}
	if err := upsertEventsTx(ctx, tx, events); err != nil {
		return err
	}
	if err := recordRevisions(ctx, tx, events, stories, retired); err != nil {
		return err
	}
	if err := recordSourceStatsTx(ctx, tx, statDeltas, nowSec); err != nil {
		return err
	}
	if src.ETag != "" || src.LastModified != "" {
		if err := writeSourceValidators(ctx, tx, src.ID, src.ETag, src.LastModified); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *store) loadRecentStories(ctx context.Context, sinceMs int64, limit int) ([]CanonicalStory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("worldintel store closed")
	}
	if limit <= 0 || limit > maxStoriesRetained {
		limit = maxStoriesRetained
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT story_id, title, summary, primary_url, category, catalyst, region, country_code, lat, lon,
       tickers_json, importance, credibility, phase, velocity, velocity_trend, unique_publishers,
       mention_count, publishers_json, event_ids_json, first_seen_ms, last_seen_ms, published_at,
       received_at_ms, lane, sentiment, is_opinion, is_historical,
       coalesce((SELECT root_story_id FROM news_revisions r WHERE r.story_id=news_stories.story_id),'')
FROM news_stories
WHERE last_seen_ms >= ?
ORDER BY last_seen_ms DESC, importance DESC
LIMIT ?
`, sinceMs, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]CanonicalStory, 0, 64)
	for rows.Next() {
		var st CanonicalStory
		var tickJSON, pubJSON, evJSON string
		var opInt, histInt int
		if err := rows.Scan(
			&st.StoryID, &st.Title, &st.Summary, &st.PrimaryURL, &st.Category, &st.Catalyst,
			&st.Region, &st.CountryCode, &st.Lat, &st.Lon, &tickJSON,
			&st.Importance, &st.Credibility, &st.Phase, &st.Velocity, &st.VelocityTrend,
			&st.UniquePublishers, &st.MentionCount, &pubJSON, &evJSON,
			&st.FirstSeenMs, &st.LastSeenMs, &st.PublishedAt, &st.ReceivedAtMs, &st.Lane,
			&st.Sentiment, &opInt, &histInt, &st.RevisionOf,
		); err != nil {
			return nil, err
		}
		st.IsOpinion = opInt != 0
		st.IsHistorical = histInt != 0
		st.Untrusted = true
		_ = json.Unmarshal([]byte(tickJSON), &st.Tickers)
		_ = json.Unmarshal([]byte(pubJSON), &st.Publishers)
		_ = json.Unmarshal([]byte(evJSON), &st.EventIDs)
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *store) upsertAnalysis(ctx context.Context, a NewsAnalysis, nowMs int64) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	impBytes, _ := json.Marshal(a.AssetImpacts)
	res, err := s.db.ExecContext(ctx, `
INSERT INTO news_analyses
	(story_id, materiality, surprise, horizon, thesis, invalidation, action, asset_impacts_json,
	 provider, model, tokens_in, tokens_out, cost_micro_usd, analyzed_at_ms)
SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
WHERE NOT EXISTS (SELECT 1 FROM news_stories WHERE story_id=?1 AND phase IN ('superseded','retracted'))
ON CONFLICT(story_id) DO UPDATE SET
	materiality = excluded.materiality,
	surprise = excluded.surprise,
	horizon = excluded.horizon,
	thesis = excluded.thesis,
	invalidation = excluded.invalidation,
	action = excluded.action,
	asset_impacts_json = excluded.asset_impacts_json,
	provider = excluded.provider,
	model = excluded.model,
	tokens_in = excluded.tokens_in,
	tokens_out = excluded.tokens_out,
	cost_micro_usd = excluded.cost_micro_usd,
	analyzed_at_ms = excluded.analyzed_at_ms
`, a.StoryID, a.Materiality, a.Surprise, a.Horizon, a.Thesis, a.Invalidation, a.Action,
		string(impBytes), a.Provider, a.Model, a.TokensIn, a.TokensOut, a.CostMicroUSD, a.AnalyzedAtMs)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errors.New("analysis superseded during triage")
	}
	if nowMs > analysisRetentionMs {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM news_analyses WHERE analyzed_at_ms < ?`, nowMs-analysisRetentionMs)
	}
	return nil
}

func (s *store) getAnalysis(ctx context.Context, storyID string) (NewsAnalysis, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return NewsAnalysis{}, false, errors.New("worldintel store closed")
	}
	var a NewsAnalysis
	var impJSON string
	err := s.reader().QueryRowContext(ctx, `
SELECT story_id, materiality, surprise, horizon, thesis, invalidation, action, asset_impacts_json,
       provider, model, tokens_in, tokens_out, cost_micro_usd, analyzed_at_ms
FROM news_analyses WHERE story_id = ? AND NOT EXISTS (SELECT 1 FROM news_stories s WHERE s.story_id=news_analyses.story_id AND s.phase IN ('superseded','retracted'))
`, storyID).Scan(
		&a.StoryID, &a.Materiality, &a.Surprise, &a.Horizon, &a.Thesis, &a.Invalidation, &a.Action,
		&impJSON, &a.Provider, &a.Model, &a.TokensIn, &a.TokensOut, &a.CostMicroUSD, &a.AnalyzedAtMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return NewsAnalysis{}, false, nil
	}
	if err != nil {
		return NewsAnalysis{}, false, err
	}
	_ = json.Unmarshal([]byte(impJSON), &a.AssetImpacts)
	return a, true, nil
}

func (s *store) listAnalysesForStories(ctx context.Context, storyIDs []string) (map[string]NewsAnalysis, error) {
	if len(storyIDs) == 0 {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("worldintel store closed")
	}
	placeholders := make([]string, 0, len(storyIDs))
	args := make([]any, 0, len(storyIDs))
	for _, id := range storyIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			placeholders = append(placeholders, "?")
			args = append(args, trimmed)
		}
	}
	if len(args) == 0 {
		return nil, nil
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT story_id, materiality, surprise, horizon, thesis, invalidation, action, asset_impacts_json,
       provider, model, tokens_in, tokens_out, cost_micro_usd, analyzed_at_ms
FROM news_analyses WHERE NOT EXISTS (SELECT 1 FROM news_stories s WHERE s.story_id=news_analyses.story_id AND s.phase IN ('superseded','retracted')) AND story_id IN (`+strings.Join(placeholders, ",")+`)
`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]NewsAnalysis, len(args))
	for rows.Next() {
		var a NewsAnalysis
		var impJSON string
		if err := rows.Scan(
			&a.StoryID, &a.Materiality, &a.Surprise, &a.Horizon, &a.Thesis, &a.Invalidation, &a.Action,
			&impJSON, &a.Provider, &a.Model, &a.TokensIn, &a.TokensOut, &a.CostMicroUSD, &a.AnalyzedAtMs,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(impJSON), &a.AssetImpacts)
		out[a.StoryID] = a
	}
	return out, rows.Err()
}

func (s *store) loadSetting(ctx context.Context, key string, dst any) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return false, errors.New("worldintel store closed")
	}
	var raw string
	err := s.reader().QueryRowContext(ctx, `SELECT value_json FROM news_engine_settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, err
	}
	return true, nil
}

func (s *store) saveSetting(ctx context.Context, key string, val any, nowSec int64) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO news_engine_settings (key, value_json, updated_at)
VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at
`, key, string(raw), nowSec)
	return err
}

type sourceStatDelta struct {
	sourceID     string
	sourceName   string
	lane         string
	tier         int
	firstToBreak bool
	lagSec       float64
	corroborated bool
	falseAlarm   bool
}

func recordSourceStatsTx(ctx context.Context, tx *sql.Tx, deltas []sourceStatDelta, nowSec int64) error {
	if len(deltas) == 0 {
		return nil
	}
	type sourceAgg struct {
		sourceID     string
		sourceName   string
		lane         string
		tier         int
		items        int
		ftb          int
		corroborated int
		falseAlarm   int
		lags         []float64
	}
	order := make([]string, 0, len(deltas))
	bySource := make(map[string]*sourceAgg, 8)
	for _, d := range deltas {
		if d.sourceID == "" {
			continue
		}
		agg, ok := bySource[d.sourceID]
		if !ok {
			agg = &sourceAgg{
				sourceID:   d.sourceID,
				sourceName: d.sourceName,
				lane:       d.lane,
				tier:       d.tier,
			}
			bySource[d.sourceID] = agg
			order = append(order, d.sourceID)
		}
		if d.sourceName != "" {
			agg.sourceName = d.sourceName
		}
		if d.lane != "" {
			agg.lane = d.lane
		}
		if d.tier != 0 {
			agg.tier = d.tier
		}
		agg.items++
		if d.firstToBreak {
			agg.ftb++
		}
		if d.corroborated {
			agg.corroborated++
		}
		if d.falseAlarm {
			agg.falseAlarm++
		}
		if d.lagSec >= 0 && !math.IsNaN(d.lagSec) && !math.IsInf(d.lagSec, 0) {
			agg.lags = append(agg.lags, math.Round(d.lagSec*10)/10)
		}
	}

	for _, srcID := range order {
		agg := bySource[srcID]
		var items, ftb, corr, fa int
		var lagsJSON string
		var avgBps float64
		err := tx.QueryRowContext(ctx, `
SELECT items_ingested, first_to_break_count, lag_samples_json, corroborated_count, false_alarm_count, avg_post_15m_move_bps
FROM news_source_stats WHERE source_id = ?
`, agg.sourceID).Scan(&items, &ftb, &lagsJSON, &corr, &fa, &avgBps)
		var lags []float64
		if err == nil && lagsJSON != "" {
			_ = json.Unmarshal([]byte(lagsJSON), &lags)
		}
		items += agg.items
		ftb += agg.ftb
		corr += agg.corroborated
		fa += agg.falseAlarm
		if len(agg.lags) > 0 {
			lags = append(lags, agg.lags...)
			if len(lags) > maxLagSamplesPerSrc {
				lags = lags[len(lags)-maxLagSamplesPerSrc:]
			}
		}
		medianLag := computeMedianFloat64(lags)
		newLagsBytes, _ := json.Marshal(lags)
		lane := agg.lane
		if lane == "" {
			lane = LaneBroad
		}
		tier := agg.tier
		if tier == 0 {
			tier = TierEstablished
		}
		if err := requireNewsWrite(tx.ExecContext(ctx, `
INSERT INTO news_source_stats
	(source_id, source_name, lane, tier, items_ingested, first_to_break_count, lag_samples_json,
	 median_lag_sec, corroborated_count, false_alarm_count, avg_post_15m_move_bps, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(source_id) DO UPDATE SET
	source_name = excluded.source_name,
	lane = excluded.lane,
	tier = excluded.tier,
	items_ingested = excluded.items_ingested,
	first_to_break_count = excluded.first_to_break_count,
	lag_samples_json = excluded.lag_samples_json,
	median_lag_sec = excluded.median_lag_sec,
	corroborated_count = excluded.corroborated_count,
	false_alarm_count = excluded.false_alarm_count,
	updated_at = excluded.updated_at
`, agg.sourceID, agg.sourceName, lane, tier, items, ftb, string(newLagsBytes), medianLag, corr, fa, avgBps, nowSec)); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) listSourceScorecards(ctx context.Context) ([]SourceScorecard, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("worldintel store closed")
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT source_id, source_name, lane, tier, items_ingested, first_to_break_count,
       median_lag_sec, corroborated_count, false_alarm_count, avg_post_15m_move_bps, updated_at
FROM news_source_stats
ORDER BY first_to_break_count DESC, median_lag_sec ASC, items_ingested DESC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []SourceScorecard{}
	for rows.Next() {
		var sc SourceScorecard
		var corr, fa int
		if err := rows.Scan(
			&sc.SourceID, &sc.SourceName, &sc.Lane, &sc.Tier, &sc.ItemsIngested, &sc.FirstToBreakCount,
			&sc.MedianLagSec, &corr, &fa, &sc.AvgPost15mMoveBps, &sc.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if sc.ItemsIngested > 0 {
			sc.CorroborationRate = math.Round((float64(corr)/float64(sc.ItemsIngested))*1000) / 1000
			sc.FalseAlarmRate = math.Round((float64(fa)/float64(sc.ItemsIngested))*1000) / 1000
		}
		sc.Grade = ComputeSourceGrade(sc)
		out = append(out, sc)
	}
	return out, rows.Err()
}

// ComputeSourceGrade maps a source's empirical corroboration, lag, tier, and false-alarm rate
// into an intuitive A | B | C | Noise quality grade.
func ComputeSourceGrade(sc SourceScorecard) string {
	if (sc.ItemsIngested >= 5 && sc.FalseAlarmRate >= 0.25) || (sc.ItemsIngested >= 3 && sc.FalseAlarmRate >= 0.40) {
		return "Noise"
	}
	if sc.FalseAlarmRate < 0.08 && (sc.Tier == TierWire || sc.CorroborationRate >= 0.30 || sc.FirstToBreakCount >= 3 || (sc.MedianLagSec > 0 && sc.MedianLagSec <= 90)) {
		return "A"
	}
	if sc.FalseAlarmRate < 0.18 && (sc.Tier <= TierEstablished || sc.CorroborationRate >= 0.12 || sc.FirstToBreakCount >= 1) {
		return "B"
	}
	return "C"
}

func computeMedianFloat64(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return math.Round(((cp[mid-1]+cp[mid])/2.0)*10) / 10
}

func (s *store) getTranslation(ctx context.Context, itemID, targetLang string) (HeadlineTranslation, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return HeadlineTranslation{}, false, errors.New("worldintel store closed")
	}
	var out HeadlineTranslation
	err := s.reader().QueryRowContext(ctx, `
SELECT item_id, target_lang, source_lang, title, summary, provider, model, created_at
FROM news_translations
WHERE item_id = ? AND target_lang = ?
`, itemID, targetLang).Scan(
		&out.ItemID, &out.TargetLang, &out.SourceLang, &out.Title, &out.Summary, &out.Provider, &out.Model, &out.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return HeadlineTranslation{}, false, nil
		}
		return HeadlineTranslation{}, false, err
	}
	out.Cached = true
	return out, true, nil
}

func (s *store) upsertTranslation(ctx context.Context, tr HeadlineTranslation) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO news_translations
	(item_id, target_lang, source_lang, title, summary, provider, model, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(item_id, target_lang) DO UPDATE SET
	source_lang = excluded.source_lang,
	title = excluded.title,
	summary = excluded.summary,
	provider = excluded.provider,
	model = excluded.model,
	created_at = excluded.created_at
`, tr.ItemID, tr.TargetLang, tr.SourceLang, tr.Title, tr.Summary, tr.Provider, tr.Model, tr.CreatedAt)
	return err
}

func (s *store) listTranslationsForIDs(ctx context.Context, itemIDs []string, targetLang string) (map[string]HeadlineTranslation, error) {
	out := make(map[string]HeadlineTranslation)
	if len(itemIDs) == 0 || targetLang == "" {
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return out, errors.New("worldintel store closed")
	}
	const chunkSize = 200
	db := s.reader()
	for start := 0; start < len(itemIDs); start += chunkSize {
		end := minInt(start+chunkSize, len(itemIDs))
		batch := itemIDs[start:end]
		args := make([]any, 0, len(batch)+1)
		args = append(args, targetLang)
		placeholders := make([]string, len(batch))
		for i, id := range batch {
			args = append(args, id)
			placeholders[i] = "?"
		}
		rows, err := db.QueryContext(ctx, `
SELECT item_id, target_lang, source_lang, title, summary, provider, model, created_at
FROM news_translations
WHERE target_lang = ? AND item_id IN (`+strings.Join(placeholders, ",")+`)
`, args...)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var tr HeadlineTranslation
			if err := rows.Scan(
				&tr.ItemID, &tr.TargetLang, &tr.SourceLang, &tr.Title, &tr.Summary, &tr.Provider, &tr.Model, &tr.CreatedAt,
			); err != nil {
				rows.Close()
				return out, err
			}
			tr.Cached = true
			out[tr.ItemID] = tr
		}
		rows.Close()
	}
	return out, nil
}

// storyRing holds the 96-hour hot in-memory story index with pre-computed 512-dim vectors,
// a lexical token inverted index for O(candidates) clustering, and O(1) recent-item dedupe sets.
type storyRingEntry struct {
	story         CanonicalStory
	vec           [lexicalVectorDims]float32
	tokens        []string
	pubSet        map[string]bool
	origins       map[string]bool
	eventIDSet    map[string]bool
	bestTier      int
	bestRisk      string
	bestClickbait bool
}

type storyRing struct {
	mu            sync.RWMutex
	entries       map[string]*storyRingEntry
	tokenIndex    map[string]map[string]struct{}
	seenEventIDs  map[string]int64
	seenSourceSHA map[string]int64
	lastEvictMs   int64
}

func newStoryRing() *storyRing {
	return &storyRing{
		entries:       make(map[string]*storyRingEntry, 256),
		tokenIndex:    make(map[string]map[string]struct{}, 1024),
		seenEventIDs:  make(map[string]int64, 1024),
		seenSourceSHA: make(map[string]int64, 1024),
	}
}

func (r *storyRing) indexEntryLocked(storyID string, tokens []string) {
	if r.tokenIndex == nil {
		r.tokenIndex = make(map[string]map[string]struct{}, 1024)
	}
	for _, tok := range tokens {
		bucket := r.tokenIndex[tok]
		if bucket == nil {
			bucket = make(map[string]struct{}, 4)
			r.tokenIndex[tok] = bucket
		}
		bucket[storyID] = struct{}{}
	}
}

func (r *storyRing) unindexEntryLocked(storyID string, tokens []string) {
	for _, tok := range tokens {
		if bucket := r.tokenIndex[tok]; bucket != nil {
			delete(bucket, storyID)
			if len(bucket) == 0 {
				delete(r.tokenIndex, tok)
			}
		}
	}
}

func (r *storyRing) removeEntryLocked(storyID string, ent *storyRingEntry) {
	if ent != nil {
		r.unindexEntryLocked(storyID, ent.tokens)
	}
	delete(r.entries, storyID)
}

func (r *storyRing) hasSeenEvent(eventID, sourceID, bodySHA string) bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if eventID != "" {
		if _, ok := r.seenEventIDs[eventID]; ok {
			return true
		}
	}
	if sourceID != "" && bodySHA != "" {
		if _, ok := r.seenSourceSHA[sourceID+"|"+bodySHA]; ok {
			return true
		}
	}
	return false
}

func (r *storyRing) markSeenEvent(eventID, sourceID, bodySHA string, nowMs int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.markSeenLocked(eventID, sourceID, bodySHA, nowMs)
}

func (r *storyRing) markSeenLocked(eventID, sourceID, bodySHA string, nowMs int64) {
	if r.seenEventIDs == nil {
		r.seenEventIDs = make(map[string]int64, 1024)
	}
	if r.seenSourceSHA == nil {
		r.seenSourceSHA = make(map[string]int64, 1024)
	}
	if eventID != "" {
		r.seenEventIDs[eventID] = nowMs
	}
	if sourceID != "" && bodySHA != "" {
		r.seenSourceSHA[sourceID+"|"+bodySHA] = nowMs
	}
}

// Track copies separately from publisher families. A shared article URL
// or the same wire text under a different masthead adds only a mention.
func (e *storyRingEntry) newOrigin(title, summary, link string) bool {
	if e.origins == nil {
		e.origins = make(map[string]bool)
	}
	normalize := func(v string) string { return strings.ToLower(strings.Join(strings.Fields(v), " ")) }
	text := makeEventID("copy", normalize(StripTrailingPublisher(title)), normalize(summary))
	link, _, _ = strings.Cut(link, "#")
	link, _, _ = strings.Cut(link, "?")
	fresh := !e.origins[text] && !e.origins[link]
	e.origins[text] = true
	if link != "" {
		e.origins[link] = true
	}
	return fresh
}

func (r *storyRing) seed(stories []CanonicalStory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, st := range stories {
		pubSet := make(map[string]bool, len(st.Publishers))
		for _, p := range st.Publishers {
			pubSet[p] = true
		}
		evSet := make(map[string]bool, len(st.EventIDs))
		for _, id := range st.EventIDs {
			evSet[id] = true
			if id != "" {
				r.seenEventIDs[id] = st.LastSeenMs
			}
		}
		toks := extractStoryIndexTokens(st.Title)
		if prev := r.entries[st.StoryID]; prev != nil {
			r.unindexEntryLocked(st.StoryID, prev.tokens)
		}
		r.entries[st.StoryID] = &storyRingEntry{
			story:      st,
			vec:        BuildLexicalVector(st.Title),
			tokens:     toks,
			pubSet:     pubSet,
			eventIDSet: evSet,
			bestTier:   TierEstablished,
			bestRisk:   RiskUnknown,
		}
		r.entries[st.StoryID].newOrigin(st.Title, st.Summary, st.PrimaryURL)
		r.indexEntryLocked(st.StoryID, toks)
	}
}

// clusterEvent merges ev into an existing matching story (cosine >= 0.604 or cross-publisher
// reworded-report match) or creates a new canonical story. Returns the updated story,
// whether this source was first-to-break, and lag in seconds vs the story's firstSeenMs.
func (r *storyRing) clusterEvent(ev IntelEvent, src SourceConfig, flags NoiseFlags, nowMs int64) (CanonicalStory, bool, float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, first, lag := r.clusterLocked(ev, src, flags, nowMs, nil)
	r.markSeenLocked(ev.ID, firstNonEmpty(ev.SourceID, src.ID), ev.BodySHA256, nowMs)
	return st, first, lag
}

// Only the stories changed by this batch need an undo copy. Never expose
// tentative revisions or mark them seen until the SQLite transaction commits.
func (r *storyRing) clusterLocked(ev IntelEvent, src SourceConfig, flags NoiseFlags, nowMs int64, before map[string]*storyRingEntry) (CanonicalStory, bool, float64) {
	vec := BuildLexicalVector(ev.Title)
	incomingTokens := extractStoryIndexTokens(ev.Title)
	pubFamily := CanonicalPublisherFamily(ev.SourceName, src.Endpoint)
	tier := src.Tier
	if tier < TierWire || tier > TierCommunity {
		tier = TierEstablished
	}
	risk := src.PropagandaRisk
	if risk == "" {
		risk = RiskUnknown
	}
	lane := ev.Lane
	if lane == "" {
		lane = src.Lane
	}
	if lane == "" {
		lane = LaneBroad
	}

	// Evict stories & dedupe keys older than 96h at most once per 60 seconds (or when ring is large).
	cutoffMs := nowMs - hotRingWindowMs
	if r.lastEvictMs == 0 || nowMs-r.lastEvictMs >= 60_000 || len(r.entries) > maxStoriesRetained {
		r.lastEvictMs = nowMs
		for id, ent := range r.entries {
			if ent.story.LastSeenMs < cutoffMs {
				r.removeEntryLocked(id, ent)
			}
		}
		if len(r.seenEventIDs) > maxRawItemsRetained {
			for id, ts := range r.seenEventIDs {
				if ts < cutoffMs {
					delete(r.seenEventIDs, id)
				}
			}
		}
		if len(r.seenSourceSHA) > maxRawItemsRetained {
			for key, ts := range r.seenSourceSHA {
				if ts < cutoffMs {
					delete(r.seenSourceSHA, key)
				}
			}
		}
	}

	// Candidate retrieval via inverted token index avoids scanning all stories on every incoming headline.
	var bestEntry *storyRingEntry
	bestSim := 0.0
	if len(incomingTokens) > 0 && len(r.tokenIndex) > 0 {
		checked := make(map[string]struct{}, 16)
		for _, tok := range incomingTokens {
			bucket := r.tokenIndex[tok]
			if len(bucket) == 0 {
				continue
			}
			for id := range bucket {
				if _, already := checked[id]; already {
					continue
				}
				checked[id] = struct{}{}
				ent := r.entries[id]
				if ent == nil || ent.story.LastSeenMs < cutoffMs {
					continue
				}
				if ent.story.retired() || ent.story.Phase == PhaseCorrected {
					// A late copy of a retired headline is evidence only.
					if ev.Phase == "" && ent.story.retired() && strings.EqualFold(StripTrailingPublisher(ent.story.Title), StripTrailingPublisher(ev.Title)) {
						return cloneCanonicalStory(ent.story), false, 0
					}
					continue
				}
				sim := CosineSim512(vec, ent.vec)
				matched := sim >= StorySimilarityThreshold
				if !matched && !ent.pubSet[pubFamily] && RewordedReportMatch(ev.Title, ent.story.Title) {
					matched = true
					if sim < StorySimilarityThreshold {
						sim = StorySimilarityThreshold
					}
				}
				if matched && sim > bestSim {
					bestSim = sim
					bestEntry = ent
				}
			}
		}
	}

	revision := strings.HasPrefix(ev.ID, "rev_")
	if bestEntry == nil || revision || ev.Phase == PhaseRetracted {
		storyID := MakeStoryID(ev.Title, nowMs)
		if revision || ev.Phase == PhaseRetracted {
			storyID = "st_" + ev.ID
		}
		ageHours := math.Max(0, float64(nowMs/1000-ev.PublishedAt)/3600.0)
		imp := ComputeImportanceScore(ev.Urgency, tier, 1, ageHours, ev.Title, flags)
		cred := ComputeCredibilityScore(tier, risk, 1)
		st := CanonicalStory{
			StoryID:          storyID,
			Title:            StripUntrustedMarkup(ev.Title, maxLLMTitleChars),
			Summary:          StripUntrustedMarkup(ev.Summary, maxLLMSnippetChars),
			PrimaryURL:       ev.URL,
			Category:         ev.Category,
			Catalyst:         ev.Catalyst,
			Region:           ev.Region,
			CountryCode:      ev.CountryCode,
			Lat:              ev.Lat,
			Lon:              ev.Lon,
			Tickers:          uniqueSortedStrings(ev.Tickers),
			Importance:       imp,
			Credibility:      cred,
			Phase:            PhaseBreaking,
			Velocity:         1.0,
			VelocityTrend:    "stable",
			UniquePublishers: 1,
			MentionCount:     1,
			Publishers:       []string{pubFamily},
			EventIDs:         []string{ev.ID},
			FirstSeenMs:      nowMs,
			LastSeenMs:       nowMs,
			PublishedAt:      ev.PublishedAt,
			ReceivedAtMs:     nowMs,
			Lane:             lane,
			Sentiment:        ev.Sentiment,
			IsOpinion:        flags.IsOpinion,
			IsHistorical:     flags.IsHistorical,
			Untrusted:        true,
		}
		if ev.Phase == PhaseRetracted || ev.Phase == PhaseCorrected {
			st.Phase = ev.Phase
		}
		if ev.Phase == PhaseRetracted {
			st.IsHistorical = true
			st.Importance = 0
			st.Credibility = 0
			st.Sentiment = "neutral"
		}
		if _, ok := before[storyID]; before != nil && !ok {
			before[storyID] = r.entries[storyID]
		}
		if prev := r.entries[storyID]; prev != nil {
			r.unindexEntryLocked(storyID, prev.tokens)
		}
		r.entries[storyID] = &storyRingEntry{
			story:         st,
			vec:           vec,
			tokens:        incomingTokens,
			pubSet:        map[string]bool{pubFamily: true},
			eventIDSet:    map[string]bool{ev.ID: true},
			bestTier:      tier,
			bestRisk:      risk,
			bestClickbait: flags.IsClickbait,
		}
		r.entries[storyID].newOrigin(st.Title, st.Summary, st.PrimaryURL)
		r.indexEntryLocked(storyID, incomingTokens)
		if before == nil && len(r.entries) > maxStoriesRetained {
			r.evictOldestLocked()
		}
		return cloneCanonicalStory(st), true, 0
	}

	// Merge into existing canonical story.
	id := bestEntry.story.StoryID
	if _, ok := before[id]; before != nil && !ok {
		before[id] = bestEntry
		next := *bestEntry
		next.story = cloneCanonicalStory(bestEntry.story)
		next.pubSet = maps.Clone(bestEntry.pubSet)
		next.eventIDSet = maps.Clone(bestEntry.eventIDSet)
		next.origins = maps.Clone(bestEntry.origins)
		bestEntry = &next
		r.entries[id] = bestEntry
	}
	st := &bestEntry.story
	isNewEvent := !bestEntry.eventIDSet[ev.ID]
	if isNewEvent {
		bestEntry.eventIDSet[ev.ID] = true
		st.EventIDs = append(st.EventIDs, ev.ID)
		st.MentionCount++
	}
	freshOrigin := bestEntry.newOrigin(ev.Title, ev.Summary, ev.URL)
	independent := freshOrigin && !bestEntry.pubSet[pubFamily]
	if independent {
		bestEntry.pubSet[pubFamily] = true
		st.Publishers = uniqueSortedStrings(append(st.Publishers, pubFamily))
		st.UniquePublishers = len(st.Publishers)
	}
	cleanSummary := StripUntrustedMarkup(ev.Summary, maxLLMSnippetChars)
	promoteTitle := tier < bestEntry.bestTier || (bestEntry.bestClickbait && !flags.IsClickbait && tier <= bestEntry.bestTier)
	if promoteTitle {
		if tier < bestEntry.bestTier {
			bestEntry.bestTier = tier
		}
		bestEntry.bestClickbait = flags.IsClickbait
		st.Title = StripUntrustedMarkup(ev.Title, maxLLMTitleChars)
		if cleanSummary != "" && (st.Summary == "" || len(cleanSummary) >= len(st.Summary)) {
			st.Summary = cleanSummary
		}
		if ev.URL != "" {
			st.PrimaryURL = ev.URL
		}
		r.unindexEntryLocked(st.StoryID, bestEntry.tokens)
		bestEntry.vec = vec
		bestEntry.tokens = incomingTokens
		r.indexEntryLocked(st.StoryID, incomingTokens)
	} else if !flags.IsClickbait && len(cleanSummary) > len(st.Summary)+40 {
		st.Summary = cleanSummary
	}
	if propagandaRiskWeight(risk) > propagandaRiskWeight(bestEntry.bestRisk) {
		bestEntry.bestRisk = risk
	}
	if len(ev.Tickers) > 0 {
		st.Tickers = uniqueSortedStrings(append(st.Tickers, ev.Tickers...))
	}
	if lane == LaneFast {
		st.Lane = LaneFast
	}
	if nowMs > st.LastSeenMs {
		st.LastSeenMs = nowMs
	}
	if ev.Catalyst != "" && ev.Catalyst != CatalystGeneral && st.Catalyst == CatalystGeneral {
		st.Catalyst = ev.Catalyst
	}

	ageHours := math.Max(0, float64(nowMs-st.FirstSeenMs)/3_600_000.0)
	st.Velocity, st.VelocityTrend = ComputeVelocity(st.MentionCount, st.FirstSeenMs, st.LastSeenMs)
	st.Phase = ComputeStoryPhase(st.MentionCount, ageHours, 0)
	mergedImp := ComputeImportanceScore(ev.Urgency, bestEntry.bestTier, st.UniquePublishers, ageHours, st.Title, flags)
	if mergedImp > st.Importance {
		st.Importance = mergedImp
	}
	st.Credibility = ComputeCredibilityScore(bestEntry.bestTier, bestEntry.bestRisk, st.UniquePublishers)

	lagSec := math.Max(0, float64(nowMs-st.FirstSeenMs)/1000.0)
	out := cloneCanonicalStory(*st)
	out.corroborated = independent
	out.syndicated = !freshOrigin
	return out, false, lagSec
}

func cloneCanonicalStory(st CanonicalStory) CanonicalStory {
	if len(st.Tickers) > 0 {
		st.Tickers = append([]string(nil), st.Tickers...)
	}
	if len(st.Publishers) > 0 {
		st.Publishers = append([]string(nil), st.Publishers...)
	}
	if len(st.EventIDs) > 0 {
		st.EventIDs = append([]string(nil), st.EventIDs...)
	}
	return st
}

func (r *storyRing) get(storyID string, nowMs int64) (CanonicalStory, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ent, ok := r.entries[storyID]
	if !ok {
		return CanonicalStory{}, false
	}
	st := cloneCanonicalStory(ent.story)
	sinceLastHours := math.Max(0, float64(nowMs-st.LastSeenMs)/3_600_000.0)
	ageHours := math.Max(0, float64(nowMs-st.FirstSeenMs)/3_600_000.0)
	if !st.retired() && st.Phase != PhaseCorrected {
		st.Phase = ComputeStoryPhase(st.MentionCount, ageHours, sinceLastHours)
	}
	return st, true
}

func (r *storyRing) evictOldestLocked() {
	var oldestID string
	var oldestTs int64 = math.MaxInt64
	for id, ent := range r.entries {
		if ent.story.LastSeenMs < oldestTs {
			oldestTs = ent.story.LastSeenMs
			oldestID = id
		}
	}
	if oldestID != "" {
		r.removeEntryLocked(oldestID, r.entries[oldestID])
	}
}

func (r *storyRing) query(filter StoryFilter, nowMs int64) []CanonicalStory {
	r.mu.RLock()
	defer r.mu.RUnlock()

	cat := NormalizeCategory(filter.Category)
	reg := NormalizeRegion(filter.Region)
	tk := NormalizeTicker(filter.Ticker)
	lane := strings.ToLower(strings.TrimSpace(filter.Lane))
	catalyst := strings.ToLower(strings.TrimSpace(filter.Catalyst))
	qLower := strings.ToLower(strings.TrimSpace(filter.Query))

	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	out := make([]CanonicalStory, 0, minInt(len(r.entries), limit))
	for _, ent := range r.entries {
		st := ent.story
		if st.Phase == PhaseSuperseded {
			continue
		}
		if filter.SinceMs > 0 && st.LastSeenMs < filter.SinceMs {
			continue
		}
		if cat != "" && st.Category != cat {
			continue
		}
		if catalyst != "" && st.Catalyst != catalyst {
			continue
		}
		if reg != "" && reg != RegionGlobal && st.Region != reg {
			continue
		}
		if lane != "" && st.Lane != lane {
			continue
		}
		if filter.MinImportance > 0 && st.Importance < filter.MinImportance {
			continue
		}
		if filter.MinCredibility > 0 && st.Credibility < filter.MinCredibility {
			continue
		}
		if filter.ExcludeNoise && (st.IsOpinion || st.IsHistorical) {
			continue
		}
		if filter.Lang != "" && !MatchesLanguageFilter(filter.Lang, st.Title, st.Summary) {
			continue
		}
		if tk != "" && !containsString(st.Tickers, tk) {
			continue
		}
		if qLower != "" {
			if !strings.Contains(strings.ToLower(st.Title), qLower) && !strings.Contains(strings.ToLower(st.Summary), qLower) {
				continue
			}
		}
		// Refresh fading phase dynamically on read.
		sinceLastHours := math.Max(0, float64(nowMs-st.LastSeenMs)/3_600_000.0)
		ageHours := math.Max(0, float64(nowMs-st.FirstSeenMs)/3_600_000.0)
		st = cloneCanonicalStory(st)
		if !st.retired() && st.Phase != PhaseCorrected {
			st.Phase = ComputeStoryPhase(st.MentionCount, ageHours, sinceLastHours)
		}
		out = append(out, st)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].LastSeenMs == out[j].LastSeenMs {
			if out[i].Importance == out[j].Importance {
				return out[i].StoryID < out[j].StoryID
			}
			return out[i].Importance > out[j].Importance
		}
		return out[i].LastSeenMs > out[j].LastSeenMs
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// The single SQLite writer assigns the next receipt revision. Neither the
// reported publication time nor the order of delivery is a version clock.
func recordRevisions(ctx context.Context, tx *sql.Tx, events []IntelEvent, stories []CanonicalStory, retired map[string]bool) error {
	for i := range events {
		ev := &events[i]
		if ev.RevisionOf == "" {
			continue
		}
		var root, story, lead string
		err := tx.QueryRowContext(ctx, `
SELECT coalesce(r.root_event_id,e.id),coalesce(r.root_story_id,e.story_id),coalesce(json_extract(s.event_ids_json,'$[0]'),'')
FROM intel_events e LEFT JOIN news_revisions r ON r.event_id=e.id
JOIN news_stories s ON s.story_id=e.story_id
WHERE e.id=? AND e.source_id=?`, ev.RevisionOf, ev.SourceID).Scan(&root, &story, &lead)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("news revision has no attributable original")
		}
		if err != nil {
			return err
		}
		// A syndicated copy cannot withdraw another publisher's lead.
		ownsLead := lead == root
		if root != ev.RevisionOf {
			if err = tx.QueryRowContext(ctx, "SELECT coalesce(json_extract(event_ids_json,'$[0]'),'') FROM news_stories WHERE story_id=?", story).Scan(&lead); err != nil {
				return err
			}
			ownsLead = lead == root
		}
		ev.RevisionOf = root
		if err = tx.QueryRowContext(ctx, `INSERT INTO news_revisions(event_id,story_id,root_event_id,root_story_id,revision)
SELECT ?,?,?,?,coalesce(max(revision),0)+1 FROM news_revisions WHERE root_event_id=? RETURNING revision`,
			ev.ID, ev.StoryID, root, story, root).Scan(&ev.Revision); err != nil {
			return err
		}
		for j := range stories {
			if stories[j].StoryID == ev.StoryID {
				stories[j].RevisionOf = story
				break
			}
		}
		// An unseen older edition must not reverse a publisher withdrawal.
		if ev.Phase != PhaseRetracted {
			var withdrawn bool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM news_revisions r JOIN news_stories s ON s.story_id=r.story_id WHERE r.root_event_id=? AND s.phase='retracted')`, root).Scan(&withdrawn)
			if err != nil {
				return err
			}
			if withdrawn {
				if _, err = tx.ExecContext(ctx, "UPDATE news_stories SET phase='superseded',is_historical=1,importance=0 WHERE story_id=?", ev.StoryID); err != nil {
					return err
				}
				retired[ev.StoryID] = true
				continue
			}
		}
		if !ownsLead {
			if _, err = tx.ExecContext(ctx, "UPDATE intel_events SET phase='superseded',is_historical=1,urgency=0 WHERE id=?", root); err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `UPDATE news_stories SET phase='superseded',is_historical=1,importance=0
WHERE phase!='superseded' AND ((story_id=? AND ?) OR story_id IN
(SELECT story_id FROM news_revisions WHERE root_event_id=? AND revision<?)) RETURNING story_id`, story, ownsLead, root, ev.Revision)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			retired[id] = true
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
	}
	for id := range retired {
		for _, q := range []string{
			"UPDATE intel_events SET phase='superseded',is_historical=1,importance=0,urgency=0 WHERE story_id=?",
			"DELETE FROM news_outcome_checkpoints WHERE story_id=? AND eval_24h_done=0",
		} {
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				return err
			}
		}
	}
	return nil
}
