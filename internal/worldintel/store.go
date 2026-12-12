package worldintel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	worldIntelDirName = "worldintel"
	intelDBName       = "intel.sqlite"
)

type store struct {
	db     *sql.DB
	readDB *sql.DB
	mu     sync.RWMutex
	closed bool
}

func openStore(dataDir string) (*store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("worldintel requires non-empty DataDir")
	}
	dir := filepath.Join(dataDir, worldIntelDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dbPath := filepath.Join(dir, intelDBName)
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousNormal,
		CacheSizeKB:             -8000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, err
	}

	const ddl = `
CREATE TABLE IF NOT EXISTS intel_sources (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	kind TEXT NOT NULL,
	endpoint TEXT NOT NULL,
	category TEXT NOT NULL,
	region TEXT NOT NULL,
	enabled INTEGER NOT NULL,
	allow_localhost INTEGER NOT NULL,
	built_in INTEGER NOT NULL,
	last_sync_at INTEGER NOT NULL,
	last_error TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS intel_events (
	id TEXT PRIMARY KEY,
	source_id TEXT NOT NULL,
	source_name TEXT NOT NULL,
	category TEXT NOT NULL,
	title TEXT NOT NULL,
	summary TEXT NOT NULL,
	url TEXT NOT NULL,
	region TEXT NOT NULL,
	country_code TEXT NOT NULL,
	lat REAL NOT NULL,
	lon REAL NOT NULL,
	tickers_json TEXT NOT NULL,
	published_at INTEGER NOT NULL,
	ingested_at INTEGER NOT NULL,
	urgency REAL NOT NULL,
	sentiment TEXT NOT NULL,
	confidence REAL NOT NULL,
	score_provider TEXT NOT NULL,
	verified INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_intel_events_pub ON intel_events(published_at DESC, urgency DESC);

CREATE TABLE IF NOT EXISTS intel_predictions (
	id TEXT PRIMARY KEY,
	venue TEXT NOT NULL,
	slug TEXT NOT NULL,
	question TEXT NOT NULL,
	category TEXT NOT NULL,
	yes_prob REAL NOT NULL,
	no_prob REAL NOT NULL,
	volume_24h REAL NOT NULL,
	liquidity REAL NOT NULL,
	change_24h REAL NOT NULL,
	url TEXT NOT NULL,
	end_date TEXT NOT NULL,
	tickers_json TEXT NOT NULL,
	region TEXT NOT NULL,
	lat REAL NOT NULL,
	lon REAL NOT NULL,
	updated_at INTEGER NOT NULL,
	baseline_prob REAL NOT NULL DEFAULT -1,
	baseline_at INTEGER NOT NULL DEFAULT 0,
	yes_token_id TEXT NOT NULL DEFAULT '',
	no_token_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_intel_predictions_vol ON intel_predictions(volume_24h DESC);
`
	if _, err := db.Exec(ddl); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Additive columns for existing databases created before Wave 11B / Phase 6A.
	for _, stmt := range []string{
		`ALTER TABLE intel_predictions ADD COLUMN baseline_prob REAL NOT NULL DEFAULT -1`,
		`ALTER TABLE intel_predictions ADD COLUMN baseline_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_predictions ADD COLUMN yes_token_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE intel_predictions ADD COLUMN no_token_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE intel_sources ADD COLUMN lane TEXT NOT NULL DEFAULT 'broad'`,
		`ALTER TABLE intel_sources ADD COLUMN pack_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE intel_sources ADD COLUMN tier INTEGER NOT NULL DEFAULT 2`,
		`ALTER TABLE intel_sources ADD COLUMN source_type TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE intel_sources ADD COLUMN propaganda_risk TEXT NOT NULL DEFAULT 'unknown'`,
		`ALTER TABLE intel_sources ADD COLUMN poll_interval_sec INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_sources ADD COLUMN etag TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE intel_sources ADD COLUMN last_modified TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE intel_sources ADD COLUMN consecutive_failures INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_sources ADD COLUMN next_retry_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_events ADD COLUMN received_at_ms INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_events ADD COLUMN body_sha256 TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE intel_events ADD COLUMN lane TEXT NOT NULL DEFAULT 'broad'`,
		`ALTER TABLE intel_events ADD COLUMN story_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE intel_events ADD COLUMN catalyst TEXT NOT NULL DEFAULT 'general'`,
		`ALTER TABLE intel_events ADD COLUMN importance INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_events ADD COLUMN credibility INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_events ADD COLUMN phase TEXT NOT NULL DEFAULT 'breaking'`,
		`ALTER TABLE intel_events ADD COLUMN unique_publishers INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE intel_events ADD COLUMN velocity REAL NOT NULL DEFAULT 1`,
		`ALTER TABLE intel_events ADD COLUMN link_verified INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_events ADD COLUMN is_opinion INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE intel_events ADD COLUMN is_historical INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX IF NOT EXISTS idx_intel_predictions_yes_tok ON intel_predictions(venue, yes_token_id)`,
		`CREATE INDEX IF NOT EXISTS idx_intel_predictions_no_tok ON intel_predictions(venue, no_token_id)`,
	} {
		_, _ = db.Exec(stmt)
	}

	if err := initNewsLayerTables(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	// Open concurrent read-only pool (4 conns) so queries never block behind writes in WAL mode.
	readDB, rErr := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		ReadOnly:     true,
		MaxOpenConns: 4,
		MaxIdleConns: 2,
		CacheSizeKB:  -8000,
		MmapBytes:    sqliteutil.DefaultMmapBytes,
	})
	if rErr != nil {
		readDB = nil
	}

	st := &store{db: db, readDB: readDB}
	if err := st.seedDefaults(); err != nil {
		_ = st.close()
		return nil, err
	}
	return st, nil
}

func (s *store) reader() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

func (s *store) seedDefaults() error {
	for _, src := range DefaultSources() {
		enabledInt, allowInt := 0, 0
		if src.Enabled {
			enabledInt = 1
		}
		if src.AllowLocalhost {
			allowInt = 1
		}
		lane := src.Lane
		if lane == "" {
			lane = LaneBroad
		}
		tier := src.Tier
		if tier == 0 {
			tier = TierEstablished
		}
		risk := src.PropagandaRisk
		if risk == "" {
			risk = RiskUnknown
		}
		if _, err := s.db.Exec(`
INSERT OR IGNORE INTO intel_sources
	(id, name, kind, endpoint, category, region, enabled, allow_localhost, built_in, last_sync_at, last_error,
	 lane, pack_id, tier, source_type, propaganda_risk, poll_interval_sec)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, 0, '', ?, ?, ?, ?, ?, ?)
`, src.ID, src.Name, src.Kind, src.Endpoint, src.Category, src.Region, enabledInt, allowInt,
			lane, src.PackID, tier, src.SourceType, risk, src.PollIntervalSec); err != nil {
			return err
		}
		_, _ = s.db.Exec(`
UPDATE intel_sources
SET lane = CASE WHEN lane = '' THEN ? ELSE lane END,
    pack_id = CASE WHEN pack_id = '' THEN ? ELSE pack_id END,
    tier = CASE WHEN tier = 0 THEN ? ELSE tier END,
    source_type = CASE WHEN source_type = '' THEN ? ELSE source_type END,
    propaganda_risk = CASE WHEN propaganda_risk = '' OR propaganda_risk = 'unknown' THEN ? ELSE propaganda_risk END,
    poll_interval_sec = CASE WHEN poll_interval_sec = 0 THEN ? ELSE poll_interval_sec END
WHERE id = ? AND built_in = 1
`, lane, src.PackID, tier, src.SourceType, risk, src.PollIntervalSec, src.ID)
		if src.ID == "bluesky-jetstream" {
			// Fail closed against unfiltered global Bluesky firehose endpoints (no wantedDids=).
			// Auto-disable the default unfiltered connector and purge any previously ingested firehose spam.
			if res, err := s.db.Exec(`
UPDATE intel_sources
SET enabled = 0, pack_id = ''
WHERE id = 'bluesky-jetstream' AND built_in = 1 AND instr(endpoint, 'wantedDids=') = 0
`); err == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					_, _ = s.db.Exec(`
DELETE FROM news_stories
WHERE story_id IN (
	SELECT story_id FROM intel_events
	WHERE source_id = 'bluesky-jetstream' AND story_id != ''
)`)
					_, _ = s.db.Exec(`DELETE FROM news_raw WHERE source_id = 'bluesky-jetstream'`)
					_, _ = s.db.Exec(`DELETE FROM intel_events WHERE source_id = 'bluesky-jetstream'`)
				}
			}
		}
	}
	// Purge retired built-in sources (non-tradable Kalshi & legacy external sidecar) cleanly.
	_, _ = s.db.Exec(`DELETE FROM intel_sources WHERE id IN ('kalshi-open', 'worldmonitor-local') AND built_in = 1`)
	_, _ = s.db.Exec(`DELETE FROM intel_predictions WHERE lower(venue) = 'kalshi'`)

	// PR 6H.3 / 6H.4 / 6I.1: Heal stale built-in feed URLs, raise 429-prone poll intervals, and disable auth-walled defaults on existing DBs.
	urlMigrations := [][3]string{
		{"ft-home", "https://www.ft.com/rss/home", "https://www.ft.com/rss/home/international"},
		{"yahoo-finance", "https://finance.yahoo.com/rss/topstories", "https://feeds.finance.yahoo.com/rss/2.0/headline?s=^GSPC,BTC-USD&region=US&lang=en-US"},
		{"thedefiant-rss", "https://thedefiant.io/feed", "https://thedefiant.io/api/feed"},
		{"businessinsider-rss", "https://www.businessinsider.com/rss", "https://feeds.businessinsider.com/custom/all"},
		{"eia-press", "https://www.eia.gov/rss/press_room.xml", "https://www.eia.gov/rss/press_rss.xml"},
		{"goldseek-rss", "https://www.goldseek.com/rss.xml", "https://goldseek.com/rss.xml"},
		{"silverseek-rss", "https://www.silverseek.com/rss.xml", "https://silverseek.com/rss.xml"},
		{"sec-s3-13d", "https://www.sec.gov/cgi-bin/browse-edgar?action=getcurrent&type=SC%2013D&count=25&output=atom", "https://www.sec.gov/cgi-bin/browse-edgar?action=getcurrent&type=SC%2013D&count=20&output=atom"},
	}
	for _, m := range urlMigrations {
		_, _ = s.db.Exec(`UPDATE intel_sources SET endpoint = ?, last_error = '', consecutive_failures = 0, next_retry_at = 0 WHERE id = ? AND built_in = 1 AND endpoint = ?`, m[2], m[0], m[1])
	}
	_, _ = s.db.Exec(`UPDATE intel_sources SET poll_interval_sec = 600 WHERE id IN ('coindesk-rss', 'venturebeat-ai') AND built_in = 1 AND poll_interval_sec < 600`)
	_, _ = s.db.Exec(`UPDATE intel_sources SET poll_interval_sec = 900 WHERE id = 'gdelt-global' AND built_in = 1 AND poll_interval_sec < 900`)
	_, _ = s.db.Exec(`UPDATE intel_sources SET name = trim(replace(name, ' (BYOK)', '')) WHERE built_in = 1 AND instr(name, '(BYOK)') > 0`)
	_, _ = s.db.Exec(`UPDATE intel_sources SET enabled = 0, pack_id = '', last_error = '', consecutive_failures = 0, next_retry_at = 0 WHERE id IN ('ucdp-conflict', 'globenewswire-crypto', 'mining-com') AND built_in = 1 AND last_error != ''`)
	// PR 6J.1: Reset CoinDesk backoff after honest User-Agent fix; retire noisy/chronic-429 feeds from default packs.
	_, _ = s.db.Exec(`UPDATE intel_sources SET last_error = '', consecutive_failures = 0, next_retry_at = 0 WHERE id = 'coindesk-rss' AND built_in = 1 AND last_error != ''`)
	_, _ = s.db.Exec(`UPDATE intel_sources SET enabled = 0, pack_id = '', last_error = '', consecutive_failures = 0, next_retry_at = 0 WHERE id IN ('venturebeat-ai', 'gdelt-global') AND built_in = 1 AND last_error != ''`)
	_, _ = s.db.Exec(`UPDATE intel_sources SET enabled = 0, pack_id = '' WHERE id = 'sec-form4-insiders' AND built_in = 1 AND pack_id = 'sec-filings'`)
	_, _ = s.db.Exec(`UPDATE intel_sources SET pack_id = '' WHERE id IN ('venturebeat-ai', 'gdelt-global', 'sec-form4-insiders') AND built_in = 1`)
	return nil
}

func (s *store) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var firstErr error
	if s.readDB != nil {
		if err := s.readDB.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.readDB = nil
	}
	if s.db != nil {
		sqliteutil.UnregisterDB(s.db)
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.db = nil
	}
	return firstErr
}

func (s *store) listSources(ctx context.Context) ([]SourceConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("worldintel store closed")
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT id, name, kind, endpoint, category, region, enabled, allow_localhost, built_in, last_sync_at, last_error,
       lane, pack_id, tier, source_type, propaganda_risk, poll_interval_sec, etag, last_modified,
       consecutive_failures, next_retry_at
FROM intel_sources
ORDER BY built_in DESC, id ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []SourceConfig{}
	for rows.Next() {
		var cfg SourceConfig
		var en, allow, built int
		if err := rows.Scan(
			&cfg.ID, &cfg.Name, &cfg.Kind, &cfg.Endpoint, &cfg.Category, &cfg.Region,
			&en, &allow, &built, &cfg.LastSyncAt, &cfg.LastError,
			&cfg.Lane, &cfg.PackID, &cfg.Tier, &cfg.SourceType, &cfg.PropagandaRisk, &cfg.PollIntervalSec,
			&cfg.ETag, &cfg.LastModified, &cfg.ConsecutiveFailures, &cfg.NextRetryAt,
		); err != nil {
			return nil, err
		}
		cfg.Enabled = en != 0
		cfg.AllowLocalhost = allow != 0
		cfg.BuiltIn = built != 0
		out = append(out, cfg)
	}
	return out, rows.Err()
}

func (s *store) getSourceLocked(ctx context.Context, id string) (SourceConfig, error) {
	var cfg SourceConfig
	var en, allow, built int
	err := s.db.QueryRowContext(ctx, `
SELECT id, name, kind, endpoint, category, region, enabled, allow_localhost, built_in, last_sync_at, last_error,
       lane, pack_id, tier, source_type, propaganda_risk, poll_interval_sec, etag, last_modified,
       consecutive_failures, next_retry_at
FROM intel_sources WHERE id = ?
`, id).Scan(
		&cfg.ID, &cfg.Name, &cfg.Kind, &cfg.Endpoint, &cfg.Category, &cfg.Region,
		&en, &allow, &built, &cfg.LastSyncAt, &cfg.LastError,
		&cfg.Lane, &cfg.PackID, &cfg.Tier, &cfg.SourceType, &cfg.PropagandaRisk, &cfg.PollIntervalSec,
		&cfg.ETag, &cfg.LastModified, &cfg.ConsecutiveFailures, &cfg.NextRetryAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return SourceConfig{}, fmt.Errorf("intel source %q: %w", id, os.ErrNotExist)
	}
	if err != nil {
		return SourceConfig{}, err
	}
	cfg.Enabled = en != 0
	cfg.AllowLocalhost = allow != 0
	cfg.BuiltIn = built != 0
	return cfg, nil
}

func (s *store) getSource(ctx context.Context, id string) (SourceConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return SourceConfig{}, errors.New("worldintel store closed")
	}
	return s.getSourceLocked(ctx, id)
}

func (s *store) saveSource(ctx context.Context, in SourceInput) (SourceConfig, error) {
	norm, err := ValidateSourceInput(in)
	if err != nil {
		return SourceConfig{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return SourceConfig{}, errors.New("worldintel store closed")
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM intel_sources WHERE id != ?`, norm.ID).Scan(&count); err != nil {
		return SourceConfig{}, err
	}
	if count >= maxSources {
		return SourceConfig{}, fmt.Errorf("intel source limit (%d) reached", maxSources)
	}

	var (
		builtInInt                                         int
		prevLane, prevPackID, prevSourceType, prevPropRisk string
		prevTier, prevPollSec                              int
	)
	_ = s.db.QueryRowContext(ctx, `SELECT built_in, lane, pack_id, tier, source_type, propaganda_risk, poll_interval_sec FROM intel_sources WHERE id = ?`, norm.ID).
		Scan(&builtInInt, &prevLane, &prevPackID, &prevTier, &prevSourceType, &prevPropRisk, &prevPollSec)
	if strings.TrimSpace(in.Lane) == "" && prevLane != "" {
		norm.Lane = prevLane
	}
	if strings.TrimSpace(in.PackID) == "" && prevPackID != "" {
		norm.PackID = prevPackID
	}
	if in.Tier == 0 && prevTier > 0 {
		norm.Tier = prevTier
	}
	if strings.TrimSpace(in.SourceType) == "" && prevSourceType != "" {
		norm.SourceType = prevSourceType
	}
	if strings.TrimSpace(in.PropagandaRisk) == "" && prevPropRisk != "" {
		norm.PropagandaRisk = prevPropRisk
	}
	if in.PollIntervalSec == 0 && prevPollSec > 0 {
		norm.PollIntervalSec = prevPollSec
	}

	enInt, allowInt := 0, 0
	if *norm.Enabled {
		enInt = 1
	}
	if norm.AllowLocalhost {
		allowInt = 1
	}
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO intel_sources
	(id, name, kind, endpoint, category, region, enabled, allow_localhost, built_in, last_sync_at, last_error,
	 lane, pack_id, tier, source_type, propaganda_risk, poll_interval_sec)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, '', ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	name = excluded.name,
	kind = excluded.kind,
	endpoint = excluded.endpoint,
	category = excluded.category,
	region = excluded.region,
	enabled = excluded.enabled,
	allow_localhost = excluded.allow_localhost,
	lane = excluded.lane,
	pack_id = excluded.pack_id,
	tier = excluded.tier,
	source_type = excluded.source_type,
	propaganda_risk = excluded.propaganda_risk,
	poll_interval_sec = excluded.poll_interval_sec
`, norm.ID, norm.Name, norm.Kind, norm.Endpoint, norm.Category, norm.Region, enInt, allowInt, builtInInt,
		norm.Lane, norm.PackID, norm.Tier, norm.SourceType, norm.PropagandaRisk, norm.PollIntervalSec); err != nil {
		return SourceConfig{}, err
	}
	return s.getSourceLocked(ctx, norm.ID)
}

func (s *store) deleteSource(ctx context.Context, id string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return false, errors.New("worldintel store closed")
	}
	cfg, err := s.getSourceLocked(ctx, strings.TrimSpace(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if cfg.BuiltIn {
		return false, fmt.Errorf("built-in intel source %q cannot be deleted", cfg.ID)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM intel_sources WHERE id = ? AND built_in = 0`, cfg.ID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *store) markSourceSync(ctx context.Context, id string, ts int64, syncErr string, nextRetryAt int64) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	trimmed := trimText(syncErr, 280)
	if trimmed == "" {
		_, err := s.db.ExecContext(ctx, `
UPDATE intel_sources
SET last_sync_at = ?, last_error = '', consecutive_failures = 0, next_retry_at = 0
WHERE id = ?
`, ts, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE intel_sources
SET last_sync_at = ?, last_error = ?, consecutive_failures = consecutive_failures + 1, next_retry_at = ?
WHERE id = ?
`, ts, trimmed, nextRetryAt, id)
	return err
}

func (s *store) resetSourceBackoff(ctx context.Context, id string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE intel_sources SET next_retry_at = 0 WHERE id = ?
`, id)
	return err
}

func (s *store) updateSourceValidators(ctx context.Context, id, etag, lastModified string) error {
	if etag == "" && lastModified == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE intel_sources SET etag = ?, last_modified = ? WHERE id = ?
`, trimText(etag, 160), trimText(lastModified, 120), id)
	return err
}

func (s *store) upsertEvents(ctx context.Context, events []IntelEvent) error {
	if len(events) == 0 {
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

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO intel_events
	(id, source_id, source_name, category, title, summary, url, region, country_code,
	 lat, lon, tickers_json, published_at, ingested_at, urgency, sentiment, confidence, score_provider, verified,
	 received_at_ms, body_sha256, lane, story_id, catalyst, importance, credibility, phase,
	 unique_publishers, velocity, link_verified, is_opinion, is_historical)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	summary = excluded.summary,
	urgency = excluded.urgency,
	sentiment = excluded.sentiment,
	confidence = excluded.confidence,
	score_provider = excluded.score_provider,
	verified = excluded.verified,
	ingested_at = excluded.ingested_at,
	story_id = CASE WHEN excluded.story_id != '' THEN excluded.story_id ELSE intel_events.story_id END,
	catalyst = CASE WHEN excluded.catalyst != '' THEN excluded.catalyst ELSE intel_events.catalyst END,
	importance = excluded.importance,
	credibility = excluded.credibility,
	phase = excluded.phase,
	unique_publishers = excluded.unique_publishers,
	velocity = excluded.velocity,
	link_verified = excluded.link_verified,
	is_opinion = excluded.is_opinion,
	is_historical = excluded.is_historical
`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, ev := range events {
		tickBytes, _ := json.Marshal(ev.Tickers)
		verifiedInt, linkInt, opInt, histInt := boolToInt(ev.Verified), boolToInt(ev.LinkVerified), boolToInt(ev.IsOpinion), boolToInt(ev.IsHistorical)
		lane := ev.Lane
		if lane == "" {
			lane = LaneBroad
		}
		cat := ev.Catalyst
		if cat == "" {
			cat = CatalystGeneral
		}
		phase := ev.Phase
		if phase == "" {
			phase = PhaseBreaking
		}
		uniqPub := ev.UniquePublishers
		if uniqPub <= 0 {
			uniqPub = 1
		}
		vel := ev.Velocity
		if vel <= 0 {
			vel = 1
		}
		recvMs := ev.ReceivedAtMs
		if recvMs <= 0 && ev.IngestedAt > 0 {
			recvMs = ev.IngestedAt * 1000
		}
		if _, err := stmt.ExecContext(ctx,
			ev.ID, ev.SourceID, ev.SourceName, ev.Category, ev.Title, ev.Summary, ev.URL,
			ev.Region, ev.CountryCode, ev.Lat, ev.Lon, string(tickBytes),
			ev.PublishedAt, ev.IngestedAt, ev.Urgency, ev.Sentiment, ev.Confidence, ev.ScoreProvider, verifiedInt,
			recvMs, ev.BodySHA256, lane, ev.StoryID, cat, ev.Importance, ev.Credibility, phase,
			uniqPub, vel, linkInt, opInt, histInt,
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func upsertEventsTx(ctx context.Context, tx *sql.Tx, events []IntelEvent) error {
	if len(events) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO intel_events
	(id, source_id, source_name, category, title, summary, url, region, country_code, lat, lon,
	 tickers_json, published_at, ingested_at, urgency, sentiment, confidence, score_provider, verified,
	 received_at_ms, body_sha256, lane, story_id, catalyst, importance, credibility, phase,
	 unique_publishers, velocity, link_verified, is_opinion, is_historical)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	title = excluded.title,
	summary = excluded.summary,
	url = excluded.url,
	region = excluded.region,
	country_code = excluded.country_code,
	lat = excluded.lat,
	lon = excluded.lon,
	tickers_json = excluded.tickers_json,
	published_at = excluded.published_at,
	ingested_at = excluded.ingested_at,
	urgency = excluded.urgency,
	sentiment = excluded.sentiment,
	confidence = excluded.confidence,
	score_provider = excluded.score_provider,
	verified = excluded.verified,
	received_at_ms = excluded.received_at_ms,
	body_sha256 = excluded.body_sha256,
	lane = excluded.lane,
	story_id = excluded.story_id,
	catalyst = excluded.catalyst,
	importance = excluded.importance,
	credibility = excluded.credibility,
	phase = excluded.phase,
	unique_publishers = excluded.unique_publishers,
	velocity = excluded.velocity,
	link_verified = excluded.link_verified,
	is_opinion = excluded.is_opinion,
	is_historical = excluded.is_historical
`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, ev := range events {
		tickBytes, _ := json.Marshal(ev.Tickers)
		verifiedInt := boolToInt(ev.Verified)
		linkInt := boolToInt(ev.LinkVerified)
		opInt := boolToInt(ev.IsOpinion)
		histInt := boolToInt(ev.IsHistorical)
		lane := ev.Lane
		if lane == "" {
			lane = LaneBroad
		}
		cat := ev.Catalyst
		if cat == "" {
			cat = CatalystGeneral
		}
		phase := ev.Phase
		if phase == "" {
			phase = PhaseBreaking
		}
		uniqPub := ev.UniquePublishers
		if uniqPub <= 0 {
			uniqPub = 1
		}
		vel := ev.Velocity
		if vel <= 0 {
			vel = 1
		}
		recvMs := ev.ReceivedAtMs
		if recvMs <= 0 && ev.IngestedAt > 0 {
			recvMs = ev.IngestedAt * 1000
		}
		if _, err := stmt.ExecContext(ctx,
			ev.ID, ev.SourceID, ev.SourceName, ev.Category, ev.Title, ev.Summary, ev.URL,
			ev.Region, ev.CountryCode, ev.Lat, ev.Lon, string(tickBytes),
			ev.PublishedAt, ev.IngestedAt, ev.Urgency, ev.Sentiment, ev.Confidence, ev.ScoreProvider, verifiedInt,
			recvMs, ev.BodySHA256, lane, ev.StoryID, cat, ev.Importance, ev.Credibility, phase,
			uniqPub, vel, linkInt, opInt, histInt,
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) upsertPredictions(ctx context.Context, markets []PredictionMarket) error {
	if len(markets) == 0 {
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

	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO intel_predictions
	(id, venue, slug, question, category, yes_prob, no_prob, volume_24h, liquidity,
	 change_24h, url, end_date, tickers_json, region, lat, lon, updated_at, baseline_prob, baseline_at, yes_token_id, no_token_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	question = excluded.question,
	category = excluded.category,
	yes_prob = excluded.yes_prob,
	no_prob = excluded.no_prob,
	volume_24h = excluded.volume_24h,
	liquidity = excluded.liquidity,
	change_24h = excluded.change_24h,
	url = excluded.url,
	end_date = excluded.end_date,
	tickers_json = excluded.tickers_json,
	updated_at = excluded.updated_at,
	baseline_prob = excluded.baseline_prob,
	baseline_at = excluded.baseline_at,
	yes_token_id = CASE WHEN excluded.yes_token_id != '' THEN excluded.yes_token_id ELSE intel_predictions.yes_token_id END,
	no_token_id = CASE WHEN excluded.no_token_id != '' THEN excluded.no_token_id ELSE intel_predictions.no_token_id END
`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, m := range markets {
		var prevBaseProb float64 = -1
		var prevBaseAt int64
		var prevYesProb float64
		hasPrev := tx.QueryRowContext(ctx, `SELECT baseline_prob, baseline_at, yes_prob FROM intel_predictions WHERE id = ?`, m.ID).
			Scan(&prevBaseProb, &prevBaseAt, &prevYesProb) == nil

		baseProb := m.YesProb
		baseAt := m.UpdatedAt
		change24h := m.Change24h
		if hasPrev {
			if prevBaseProb < 0 {
				prevBaseProb = prevYesProb
				prevBaseAt = m.UpdatedAt
			}
			if m.UpdatedAt-prevBaseAt <= 86400 && m.UpdatedAt >= prevBaseAt {
				baseProb = prevBaseProb
				baseAt = prevBaseAt
				if change24h == 0 {
					change24h = math.Round((m.YesProb-baseProb)*10000) / 10000
				}
			}
		}

		tickBytes, _ := json.Marshal(m.Tickers)
		if _, err := stmt.ExecContext(ctx,
			m.ID, m.Venue, m.Slug, m.Question, m.Category, m.YesProb, m.NoProb,
			m.Volume24h, m.Liquidity, change24h, m.URL, m.EndDate, string(tickBytes),
			m.Region, m.Lat, m.Lon, m.UpdatedAt, baseProb, baseAt,
			strings.TrimSpace(m.YesTokenID), strings.TrimSpace(m.NoTokenID),
		); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// pruneRetention runs the bounded NOT IN & age-window cleanups outside the per-sync hot path.
func (s *store) pruneRetention(ctx context.Context, nowMs int64) error {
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

	if nowMs > rawRetentionMs {
		_, _ = tx.ExecContext(ctx, `DELETE FROM news_raw_items WHERE received_at_ms < ?`, nowMs-rawRetentionMs)
	}
	_, _ = tx.ExecContext(ctx, `
DELETE FROM news_raw_items
WHERE id NOT IN (
	SELECT id FROM news_raw_items ORDER BY received_at_ms DESC LIMIT ?
)`, maxRawItemsRetained)

	if nowMs > storyRetentionMs {
		_, _ = tx.ExecContext(ctx, `DELETE FROM news_stories WHERE last_seen_ms < ?`, nowMs-storyRetentionMs)
	}
	_, _ = tx.ExecContext(ctx, `
DELETE FROM news_stories
WHERE story_id NOT IN (
	SELECT story_id FROM news_stories ORDER BY last_seen_ms DESC, importance DESC LIMIT ?
)`, maxStoriesRetained)

	_, _ = tx.ExecContext(ctx, `
DELETE FROM intel_events
WHERE id NOT IN (
	SELECT id FROM intel_events ORDER BY published_at DESC, ingested_at DESC LIMIT ?
)`, maxEventsRetained)

	_, _ = tx.ExecContext(ctx, `
DELETE FROM intel_predictions
WHERE id NOT IN (
	SELECT id FROM intel_predictions ORDER BY updated_at DESC, volume_24h DESC LIMIT ?
)`, maxPredictionsRetained)

	if nowMs > translationRetentionMs {
		_, _ = tx.ExecContext(ctx, `DELETE FROM news_translations WHERE created_at < ?`, nowMs-translationRetentionMs)
	}

	return tx.Commit()
}

func (s *store) getEvent(ctx context.Context, id string) (IntelEvent, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return IntelEvent{}, false, errors.New("worldintel store closed")
	}
	var ev IntelEvent
	var tickJSON string
	var verifiedInt, linkInt, opInt, histInt int
	err := s.reader().QueryRowContext(ctx, `
SELECT id, source_id, source_name, category, title, summary, url, region, country_code,
       lat, lon, tickers_json, published_at, ingested_at, urgency, sentiment, confidence, score_provider, verified,
       received_at_ms, body_sha256, lane, story_id, catalyst, importance, credibility, phase,
       unique_publishers, velocity, link_verified, is_opinion, is_historical
FROM intel_events
WHERE id = ?
`, id).Scan(
		&ev.ID, &ev.SourceID, &ev.SourceName, &ev.Category, &ev.Title, &ev.Summary, &ev.URL,
		&ev.Region, &ev.CountryCode, &ev.Lat, &ev.Lon, &tickJSON, &ev.PublishedAt, &ev.IngestedAt,
		&ev.Urgency, &ev.Sentiment, &ev.Confidence, &ev.ScoreProvider, &verifiedInt,
		&ev.ReceivedAtMs, &ev.BodySHA256, &ev.Lane, &ev.StoryID, &ev.Catalyst, &ev.Importance, &ev.Credibility, &ev.Phase,
		&ev.UniquePublishers, &ev.Velocity, &linkInt, &opInt, &histInt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return IntelEvent{}, false, nil
		}
		return IntelEvent{}, false, err
	}
	ev.Verified = verifiedInt != 0
	ev.LinkVerified = linkInt != 0
	ev.IsOpinion = opInt != 0
	ev.IsHistorical = histInt != 0
	ev.Untrusted = true
	_ = json.Unmarshal([]byte(tickJSON), &ev.Tickers)
	return ev, true, nil
}

func (s *store) listEvents(ctx context.Context, filter EventFilter) ([]IntelEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("worldintel store closed")
	}
	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	clauses := []string{"1=1"}
	args := []any{}

	if cat := NormalizeCategory(filter.Category); cat != "" {
		clauses = append(clauses, "category = ?")
		args = append(args, cat)
	}
	if reg := NormalizeRegion(filter.Region); reg != "" && reg != RegionGlobal {
		clauses = append(clauses, "region = ?")
		args = append(args, reg)
	}
	if filter.MinUrgency > 0 {
		clauses = append(clauses, "urgency >= ?")
		args = append(args, filter.MinUrgency)
	}
	if filter.Since > 0 {
		clauses = append(clauses, "published_at >= ?")
		args = append(args, filter.Since)
	}
	if filter.SignalOnly {
		clauses = append(clauses, "is_opinion = 0 AND is_historical = 0")
	}
	if tk := NormalizeTicker(filter.Ticker); tk != "" {
		clauses = append(clauses, "tickers_json LIKE ?")
		args = append(args, "%\""+tk+"\"%")
	}
	if q := strings.ToLower(strings.TrimSpace(filter.Query)); q != "" {
		clauses = append(clauses, "(lower(title) LIKE ? OR lower(summary) LIKE ? OR lower(source_name) LIKE ?)")
		pat := "%" + q + "%"
		args = append(args, pat, pat, pat)
	}
	args = append(args, limit)

	query := `
SELECT id, source_id, source_name, category, title, summary, url, region, country_code,
       lat, lon, tickers_json, published_at, ingested_at, urgency, sentiment, confidence, score_provider, verified,
       received_at_ms, body_sha256, lane, story_id, catalyst, importance, credibility, phase,
       unique_publishers, velocity, link_verified, is_opinion, is_historical
FROM intel_events
WHERE ` + strings.Join(clauses, " AND ") + `
ORDER BY published_at DESC, urgency DESC, id ASC
LIMIT ?`

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []IntelEvent{}
	for rows.Next() {
		var ev IntelEvent
		var tickJSON string
		var verifiedInt, linkInt, opInt, histInt int
		if err := rows.Scan(
			&ev.ID, &ev.SourceID, &ev.SourceName, &ev.Category, &ev.Title, &ev.Summary, &ev.URL,
			&ev.Region, &ev.CountryCode, &ev.Lat, &ev.Lon, &tickJSON, &ev.PublishedAt, &ev.IngestedAt,
			&ev.Urgency, &ev.Sentiment, &ev.Confidence, &ev.ScoreProvider, &verifiedInt,
			&ev.ReceivedAtMs, &ev.BodySHA256, &ev.Lane, &ev.StoryID, &ev.Catalyst, &ev.Importance, &ev.Credibility, &ev.Phase,
			&ev.UniquePublishers, &ev.Velocity, &linkInt, &opInt, &histInt,
		); err != nil {
			return nil, err
		}
		ev.Verified = verifiedInt != 0
		ev.LinkVerified = linkInt != 0
		ev.IsOpinion = opInt != 0
		ev.IsHistorical = histInt != 0
		ev.Untrusted = true
		_ = json.Unmarshal([]byte(tickJSON), &ev.Tickers)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *store) listPredictions(ctx context.Context, filter PredictionFilter) ([]PredictionMarket, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("worldintel store closed")
	}
	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}

	clauses := []string{"1=1"}
	args := []any{}
	if v := strings.ToLower(strings.TrimSpace(filter.Venue)); v == VenuePolymarket || v == VenueKalshi {
		clauses = append(clauses, "venue = ?")
		args = append(args, v)
	}
	if cat := NormalizeCategory(filter.Category); cat != "" {
		clauses = append(clauses, "category = ?")
		args = append(args, cat)
	}
	if q := strings.ToLower(strings.TrimSpace(filter.Query)); q != "" {
		clauses = append(clauses, "(lower(question) LIKE ? OR lower(slug) LIKE ?)")
		pat := "%" + q + "%"
		args = append(args, pat, pat)
	}
	args = append(args, limit)

	query := `
SELECT id, venue, slug, question, category, yes_prob, no_prob, volume_24h, liquidity,
       change_24h, url, end_date, tickers_json, region, lat, lon, updated_at, yes_token_id, no_token_id
FROM intel_predictions
WHERE ` + strings.Join(clauses, " AND ") + `
ORDER BY volume_24h DESC, updated_at DESC, id ASC
LIMIT ?`

	rows, err := s.reader().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []PredictionMarket{}
	for rows.Next() {
		var m PredictionMarket
		var tickJSON string
		if err := rows.Scan(
			&m.ID, &m.Venue, &m.Slug, &m.Question, &m.Category, &m.YesProb, &m.NoProb,
			&m.Volume24h, &m.Liquidity, &m.Change24h, &m.URL, &m.EndDate, &tickJSON,
			&m.Region, &m.Lat, &m.Lon, &m.UpdatedAt, &m.YesTokenID, &m.NoTokenID,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tickJSON), &m.Tickers)
		out = append(out, m)
	}
	return out, rows.Err()
}

func isNoisyPolymarketMarket(question, slug, category string) bool {
	return IsNoisySportsOrMicroMarket(question, slug, category)
}

type polyPricePatch struct {
	ID        string
	YesProb   float64
	NoProb    float64
	Change24h float64
	UpdatedAt int64
}

func (s *store) listPolymarketTokenIDs(ctx context.Context, limit int) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return nil, errors.New("worldintel store closed")
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	fetchLimit := limit * 4
	if fetchLimit < 80 {
		fetchLimit = 80
	}
	rows, err := s.reader().QueryContext(ctx, `
SELECT yes_token_id, question, slug, category, end_date, yes_prob FROM intel_predictions
WHERE venue = ? AND yes_token_id != ''
ORDER BY volume_24h DESC, updated_at DESC
LIMIT ?`, VenuePolymarket, fetchLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := make([]string, 0, limit)
	seen := make(map[string]struct{}, limit)
	for rows.Next() {
		var tok, question, slug, category, endDate string
		var yesProb float64
		if err := rows.Scan(&tok, &question, &slug, &category, &endDate, &yesProb); err != nil {
			continue
		}
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		if isNoisyPolymarketMarket(question, slug, category) {
			continue
		}
		if IsExpiredOrResolvedPrediction(PredictionMarket{EndDate: endDate, YesProb: yesProb}, now) {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

func (s *store) lookupPredictionByToken(ctx context.Context, assetID string) (PredictionMarket, float64, bool, error) {
	assetID = strings.TrimSpace(assetID)
	if assetID == "" {
		return PredictionMarket{}, -1, false, nil
	}
	s.mu.RLock()
	if s.closed || s.db == nil {
		s.mu.RUnlock()
		return PredictionMarket{}, -1, false, errors.New("worldintel store closed")
	}
	var m PredictionMarket
	var tickJSON string
	var baselineProb float64
	err := s.reader().QueryRowContext(ctx, `
SELECT id, venue, slug, question, category, yes_prob, no_prob, volume_24h, liquidity,
       change_24h, url, end_date, tickers_json, region, lat, lon, updated_at,
       yes_token_id, no_token_id, baseline_prob
FROM intel_predictions
WHERE venue = ? AND yes_token_id = ?
LIMIT 1`, VenuePolymarket, assetID).Scan(
		&m.ID, &m.Venue, &m.Slug, &m.Question, &m.Category, &m.YesProb, &m.NoProb,
		&m.Volume24h, &m.Liquidity, &m.Change24h, &m.URL, &m.EndDate, &tickJSON,
		&m.Region, &m.Lat, &m.Lon, &m.UpdatedAt, &m.YesTokenID, &m.NoTokenID, &baselineProb,
	)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.reader().QueryRowContext(ctx, `
SELECT id, venue, slug, question, category, yes_prob, no_prob, volume_24h, liquidity,
       change_24h, url, end_date, tickers_json, region, lat, lon, updated_at,
       yes_token_id, no_token_id, baseline_prob
FROM intel_predictions
WHERE venue = ? AND no_token_id = ?
LIMIT 1`, VenuePolymarket, assetID).Scan(
			&m.ID, &m.Venue, &m.Slug, &m.Question, &m.Category, &m.YesProb, &m.NoProb,
			&m.Volume24h, &m.Liquidity, &m.Change24h, &m.URL, &m.EndDate, &tickJSON,
			&m.Region, &m.Lat, &m.Lon, &m.UpdatedAt, &m.YesTokenID, &m.NoTokenID, &baselineProb,
		)
	}
	s.mu.RUnlock()
	if errors.Is(err, sql.ErrNoRows) {
		return PredictionMarket{}, -1, false, nil
	}
	if err != nil {
		return PredictionMarket{}, -1, false, err
	}
	_ = json.Unmarshal([]byte(tickJSON), &m.Tickers)
	return m, baselineProb, true, nil
}

func (s *store) batchUpdatePredictionPrices(ctx context.Context, patches []polyPricePatch) error {
	if len(patches) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return errors.New("worldintel store closed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `
UPDATE intel_predictions
SET yes_prob = ?, no_prob = ?, change_24h = ?, updated_at = ?
WHERE id = ?`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, p := range patches {
		if _, eErr := stmt.ExecContext(ctx, p.YesProb, p.NoProb, p.Change24h, p.UpdatedAt, p.ID); eErr != nil {
			_ = tx.Rollback()
			return eErr
		}
	}
	return tx.Commit()
}

func (s *store) updatePredictionPriceByToken(ctx context.Context, assetID string, price float64, nowSec int64) (PredictionMarket, bool, error) {
	assetID = strings.TrimSpace(assetID)
	if assetID == "" || math.IsNaN(price) || math.IsInf(price, 0) || price <= 0 || price >= 1 {
		return PredictionMarket{}, false, nil
	}
	m, baselineProb, found, err := s.lookupPredictionByToken(ctx, assetID)
	if err != nil || !found {
		return PredictionMarket{}, false, err
	}
	if m.YesTokenID == assetID {
		m.YesProb = math.Round(clamp01(price)*10000) / 10000
		m.NoProb = math.Round(clamp01(1-m.YesProb)*10000) / 10000
	} else {
		m.NoProb = math.Round(clamp01(price)*10000) / 10000
		m.YesProb = math.Round(clamp01(1-m.NoProb)*10000) / 10000
	}
	if baselineProb >= 0 {
		m.Change24h = math.Round((m.YesProb-baselineProb)*10000) / 10000
	}
	m.UpdatedAt = nowSec
	if err := s.batchUpdatePredictionPrices(ctx, []polyPricePatch{{
		ID:        m.ID,
		YesProb:   m.YesProb,
		NoProb:    m.NoProb,
		Change24h: m.Change24h,
		UpdatedAt: m.UpdatedAt,
	}}); err != nil {
		return PredictionMarket{}, false, err
	}
	return m, true, nil
}

func (s *store) countEvents(ctx context.Context) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return 0
	}
	var n int
	_ = s.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM intel_events`).Scan(&n)
	return n
}

func (s *store) countPredictions(ctx context.Context) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return 0
	}
	var n int
	_ = s.reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM intel_predictions`).Scan(&n)
	return n
}
