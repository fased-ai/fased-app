package marketdata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	marketDataDirName        = "marketdata"
	defaultMaxOpenPartitions = 16
)

type partitionHandle struct {
	key           string
	isRecorder    bool
	replayChecked atomic.Bool
	db            *sql.DB
	readDB        *sql.DB
	refs          int
	lastUsed      uint64
	closing       bool
}

func (h *partitionHandle) reader() *sql.DB {
	if h == nil {
		return nil
	}
	if h.readDB != nil {
		return h.readDB
	}
	return h.db
}

func (h *partitionHandle) takeDBsLocked() []*sql.DB {
	if h == nil {
		return nil
	}
	var out []*sql.DB
	if h.readDB != nil {
		out = append(out, h.readDB)
		h.readDB = nil
	}
	if h.db != nil {
		out = append(out, h.db)
		h.db = nil
	}
	return out
}

func (h *partitionHandle) closeDBs() error {
	return closePartitionDBs(h.takeDBsLocked())
}

func closePartitionDBs(dbs []*sql.DB) error {
	var errs []error
	for _, db := range dbs {
		sqliteutil.UnregisterDB(db)
		if err := db.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Store manages isolated marketdata metadata and monthly SQLite partitions
// under <dataDir>/marketdata/ without touching core.sqlite or agents.sqlite.
type Store struct {
	// Opens and LRU closes can run outside mu. Never unlink a partition during either.
	partitionIO       sync.RWMutex
	customFeedMu      sync.Mutex // Serialize imported candles and their metadata with removal.
	canWriteHistory   func(uint64) bool
	dir               string
	now               func() time.Time
	mu                sync.RWMutex
	metaDB            *sql.DB
	metaReadDB        *sql.DB
	partitions        map[string]*partitionHandle
	recPartitions     map[string]*partitionHandle
	maxOpenPartitions int
	lruSeq            uint64
	recIDSeq          atomic.Uint64
	candleKeysCache   []string
	candleKeysAt      time.Time
	closed            bool
}

func (s *Store) invalidateCandleKeysCacheLocked() {
	s.candleKeysCache = nil
	s.candleKeysAt = time.Time{}
}

func (s *Store) listCandlePartitionKeys() ([]string, error) {
	now := s.now()
	s.mu.RLock()
	if s.candleKeysCache != nil && now.Sub(s.candleKeysAt) < 5*time.Second {
		cp := append([]string(nil), s.candleKeysCache...)
		s.mu.RUnlock()
		return cp, nil
	}
	dir := s.dir
	s.mu.RUnlock()

	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var monthKeys []string
	for _, ent := range entries {
		name := ent.Name()
		if !ent.IsDir() && strings.HasPrefix(name, "candles_") && strings.HasSuffix(name, ".sqlite") {
			key := strings.TrimSuffix(strings.TrimPrefix(name, "candles_"), ".sqlite")
			if _, parseErr := time.Parse("2006_01", key); parseErr == nil {
				monthKeys = append(monthKeys, key)
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(monthKeys)))
	s.mu.Lock()
	s.candleKeysCache = append([]string(nil), monthKeys...)
	s.candleKeysAt = now
	s.mu.Unlock()
	return monthKeys, nil
}

func (s *Store) metaReaderLocked() *sql.DB {
	if s.metaReadDB != nil {
		return s.metaReadDB
	}
	return s.metaDB
}

func openSQLiteMetaDB(path string) (*sql.DB, error) {
	return sqliteutil.Open(path, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousNormal,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
}

func openSQLiteMetaReadDB(path string) (*sql.DB, error) {
	return sqliteutil.Open(path, sqliteutil.OpenOptions{
		ReadOnly:     true,
		CacheSizeKB:  -4000,
		MmapBytes:    sqliteutil.DefaultMmapBytes,
		MaxOpenConns: 4,
		MaxIdleConns: 2,
	})
}

func openSQLiteDB(path string) (*sql.DB, error) {
	return sqliteutil.Open(path, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousNormal,
		CacheSizeKB:             -2000,
		MmapBytes:               16 * 1024 * 1024,
		EnableIncrementalVacuum: true,
	})
}

func openSQLiteReadDB(path string) (*sql.DB, error) {
	return sqliteutil.Open(path, sqliteutil.OpenOptions{
		ReadOnly:     true,
		CacheSizeKB:  -2000,
		MmapBytes:    16 * 1024 * 1024,
		MaxOpenConns: 2,
		MaxIdleConns: 1,
	})
}

// NewStore opens (or initializes) the isolated <dataDir>/marketdata store.
func NewStore(dataDir string, nowFn func() time.Time) (*Store, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("marketdata store requires non-empty dataDir")
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	dir := filepath.Join(dataDir, marketDataDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create marketdata dir: %w", err)
	}
	metaPath := filepath.Join(dir, "meta.sqlite")
	metaDB, err := openSQLiteMetaDB(metaPath)
	if err != nil {
		return nil, fmt.Errorf("open meta.sqlite: %w", err)
	}
	s := &Store{
		dir:               dir,
		now:               nowFn,
		metaDB:            metaDB,
		partitions:        make(map[string]*partitionHandle),
		recPartitions:     make(map[string]*partitionHandle),
		maxOpenPartitions: defaultMaxOpenPartitions,
	}
	if err := s.initMetaSchema(); err != nil {
		sqliteutil.UnregisterDB(metaDB)
		_ = metaDB.Close()
		return nil, err
	}
	if err := s.initRecorderMetaSchema(); err != nil {
		sqliteutil.UnregisterDB(metaDB)
		_ = metaDB.Close()
		return nil, err
	}
	metaReadDB, err := openSQLiteMetaReadDB(metaPath)
	if err != nil {
		sqliteutil.UnregisterDB(metaDB)
		_ = metaDB.Close()
		return nil, fmt.Errorf("open meta.sqlite reader: %w", err)
	}
	s.metaReadDB = metaReadDB
	return s, nil
}

func (s *Store) initMetaSchema() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS watchlists (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	items_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS instruments (
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (venue, symbol)
);
CREATE TABLE IF NOT EXISTS macro_cache (
	series_id TEXT PRIMARY KEY,
	payload_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sec_cache (
	cik TEXT PRIMARY KEY,
	payload_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS chart_drawings (
	id TEXT PRIMARY KEY,
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	interval TEXT NOT NULL DEFAULT '',
	kind TEXT NOT NULL,
	p1_time INTEGER NOT NULL,
	p1_price REAL NOT NULL,
	p2_time INTEGER,
	p2_price REAL,
	p3_time INTEGER,
	p3_price REAL,
	points_json TEXT NOT NULL DEFAULT '[]',
	meta_json TEXT NOT NULL DEFAULT '{}',
	label TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_chart_drawings_venue_symbol ON chart_drawings (venue, symbol, updated_at DESC);
CREATE TABLE IF NOT EXISTS custom_feeds (
	venue TEXT NOT NULL DEFAULT 'custom',
	symbol TEXT NOT NULL,
	interval TEXT NOT NULL,
	bar_count INTEGER NOT NULL,
	last_time INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (venue, symbol, interval)
);
`
	if _, err := s.metaDB.Exec(ddl); err != nil {
		return err
	}
	for _, stmt := range []string{
		`ALTER TABLE chart_drawings ADD COLUMN p3_time INTEGER;`,
		`ALTER TABLE chart_drawings ADD COLUMN p3_price REAL;`,
		`ALTER TABLE chart_drawings ADD COLUMN points_json TEXT NOT NULL DEFAULT '[]';`,
		`ALTER TABLE chart_drawings ADD COLUMN meta_json TEXT NOT NULL DEFAULT '{}';`,
		`ALTER TABLE watchlists ADD COLUMN sections_json TEXT NOT NULL DEFAULT '[]';`,
	} {
		if _, mErr := s.metaDB.Exec(stmt); mErr != nil && !strings.Contains(strings.ToLower(mErr.Error()), "duplicate column") {
			return mErr
		}
	}
	var cfSQL string
	if s.metaDB.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='custom_feeds'`).Scan(&cfSQL) == nil {
		if !strings.Contains(cfSQL, "PRIMARY KEY (venue, symbol, interval)") {
			hasVenue := strings.Contains(strings.ToLower(cfSQL), "venue text")
			selVenue := `'custom'`
			if hasVenue {
				selVenue = `COALESCE(NULLIF(venue, ''), 'custom')`
			}
			mig := fmt.Sprintf(`
BEGIN IMMEDIATE;
ALTER TABLE custom_feeds RENAME TO custom_feeds_old;
CREATE TABLE custom_feeds (
	venue TEXT NOT NULL DEFAULT 'custom',
	symbol TEXT NOT NULL,
	interval TEXT NOT NULL,
	bar_count INTEGER NOT NULL,
	last_time INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (venue, symbol, interval)
);
INSERT OR REPLACE INTO custom_feeds (venue, symbol, interval, bar_count, last_time, updated_at)
SELECT %s, symbol, interval, bar_count, last_time, updated_at FROM custom_feeds_old;
DROP TABLE custom_feeds_old;
COMMIT;`, selVenue)
			if _, migErr := s.metaDB.Exec(mig); migErr != nil {
				_, _ = s.metaDB.Exec(`ROLLBACK;`)
				return migErr
			}
		}
	}
	return nil
}

func partitionKeyForTime(tsSec int64) string {
	return time.Unix(tsSec, 0).UTC().Format("2006_01")
}

func partitionFileName(monthKey string) string {
	return fmt.Sprintf("candles_%s.sqlite", monthKey)
}

// SetMaxOpenPartitions overrides the combined monthly+daily partition LRU handle cap (used in tests).
func (s *Store) SetMaxOpenPartitions(n int) {
	if s == nil {
		return
	}
	s.partitionIO.RLock()
	defer s.partitionIO.RUnlock()
	s.mu.Lock()
	s.maxOpenPartitions = max(1, n)
	toClose := s.evictOverflowLocked()
	s.mu.Unlock()
	_ = closePartitionDBs(toClose)
}

// OpenPartitionCount reports the current number of cached open candle + recorder SQLite handles.
func (s *Store) OpenPartitionCount() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.partitions) + len(s.recPartitions)
}

func (s *Store) evictOverflowLocked() []*sql.DB {
	maxOpen := s.maxOpenPartitions
	if maxOpen <= 0 {
		maxOpen = defaultMaxOpenPartitions
	}
	var toClose []*sql.DB
	for len(s.partitions)+len(s.recPartitions) > maxOpen {
		var victim *partitionHandle
		for _, h := range s.partitions {
			if h == nil || h.refs > 0 || h.closing {
				continue
			}
			if victim == nil || h.lastUsed < victim.lastUsed {
				victim = h
			}
		}
		for _, h := range s.recPartitions {
			if h == nil || h.refs > 0 || h.closing {
				continue
			}
			if victim == nil || h.lastUsed < victim.lastUsed {
				victim = h
			}
		}
		if victim == nil {
			break
		}
		if victim.isRecorder {
			delete(s.recPartitions, victim.key)
		} else {
			delete(s.partitions, victim.key)
		}
		victim.closing = true
		toClose = append(toClose, victim.takeDBsLocked()...)
	}
	return toClose
}

func (s *Store) borrowPartitionDB(monthKey string, create bool) (*partitionHandle, error) {
	const ddl = `
CREATE TABLE IF NOT EXISTS candles (
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	interval TEXT NOT NULL,
	ts_sec INTEGER NOT NULL,
	open REAL NOT NULL,
	high REAL NOT NULL,
	low REAL NOT NULL,
	close REAL NOT NULL,
	volume REAL NOT NULL,
	buy_volume REAL NOT NULL,
	sell_volume REAL NOT NULL,
	trades INTEGER NOT NULL,
 available_at INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (venue, symbol, interval, ts_sec)
);
`
	return s.borrowPartition(monthKey, create, false, ddl)
}

// Candle and recorder partitions share the same handle limit and lifetime.
func (s *Store) borrowPartition(key string, create, recorder bool, ddl string) (*partitionHandle, error) {
	s.partitionIO.RLock()
	unlock := s.partitionIO.RUnlock
	defer func() { unlock() }()
	pool := &s.partitions
	filename := partitionFileName(key)
	if recorder {
		pool = &s.recPartitions
		filename = recorderFileName(key)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("marketdata store closed")
	}
	if *pool == nil {
		*pool = make(map[string]*partitionHandle)
	}
	// Both the fast path and a concurrent opener acquire a reference under mu.
	acquireLocked := func() *partitionHandle {
		h := (*pool)[key]
		if h == nil || h.closing || h.db == nil {
			return nil
		}
		h.refs++
		s.lruSeq++
		h.lastUsed = s.lruSeq
		return h
	}
	if h := acquireLocked(); h != nil {
		s.mu.Unlock()
		return h, nil
	}
	path := filepath.Join(s.dir, filename)
	s.mu.Unlock()

	// A new recorder file can be visible at size zero until SQLite finishes
	// its first write. Keep status and replay readers out until publication.
	if _, err := os.Lstat(path + "-shm"); err == nil || (recorder && create && os.IsNotExist(err)) {
		// Closing an independent SHM descriptor can release SQLite's
		// process locks. Exclude other openers and LRU closes, then
		// recheck for a winning handle before touching the index.
		s.partitionIO.RUnlock()
		s.partitionIO.Lock()
		unlock = s.partitionIO.Unlock
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, errors.New("marketdata store closed")
		}
		h := acquireLocked()
		s.mu.Unlock()
		if h != nil {
			return h, nil
		}
		if err := sqliteutil.CheckWALCoverage(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if !create {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if recorder && (!info.Mode().IsRegular() || info.Size() == 0) {
			return nil, errors.New("invalid recorder partition file")
		}
	}
	db, err := openSQLiteDB(path)
	if err != nil {
		return nil, err
	}
	// A read must not rebuild missing tables in a damaged recorder copy.
	if create || !recorder {
		if _, err := db.Exec(ddl); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if !recorder {
		// Legacy partitions lack publication times. Zero means unknown.
		if _, err := db.Exec("SELECT available_at FROM candles LIMIT 0"); err != nil {
			if _, err = db.Exec("ALTER TABLE candles ADD COLUMN available_at INTEGER NOT NULL DEFAULT 0"); err != nil {
				// A concurrent opener may have completed the same migration.
				if _, check := db.Exec("SELECT available_at FROM candles LIMIT 0"); check != nil {
					_ = db.Close()
					return nil, err
				}
			}
		}
	}
	readDB, rErr := openSQLiteReadDB(path)
	if rErr != nil {
		_ = db.Close()
		return nil, rErr
	}

	var toClose []*sql.DB
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = readDB.Close()
		_ = db.Close()
		return nil, errors.New("marketdata store closed")
	}
	if existing := acquireLocked(); existing != nil {
		s.mu.Unlock()
		_ = readDB.Close()
		_ = db.Close()
		return existing, nil
	}
	s.lruSeq++
	h := &partitionHandle{
		isRecorder: recorder,
		key:        key,
		db:         db,
		readDB:     readDB,
		refs:       1,
		lastUsed:   s.lruSeq,
	}
	(*pool)[key] = h
	// Only the winning opener may register its handle for maintenance.
	sqliteutil.RegisterDB(path, db)
	if !recorder {
		s.invalidateCandleKeysCacheLocked()
	}
	toClose = s.evictOverflowLocked()
	s.mu.Unlock()
	_ = closePartitionDBs(toClose)
	return h, nil
}

func (s *Store) releasePartitionDB(h *partitionHandle) {
	if s == nil || h == nil {
		return
	}
	var toClose []*sql.DB
	s.partitionIO.RLock()
	defer s.partitionIO.RUnlock()
	s.mu.Lock()
	if h.refs > 0 {
		h.refs--
	}
	if h.closing && h.refs <= 0 {
		toClose = append(toClose, h.takeDBsLocked()...)
	}
	toClose = append(toClose, s.evictOverflowLocked()...)
	s.mu.Unlock()
	_ = closePartitionDBs(toClose)
}

// UpsertCandles persists standard OHLCV candles into their UTC monthly partitions.
func (s *Store) UpsertCandles(ctx context.Context, venue, symbol, interval string, candles []Candle) error {
	_, err := s.insertCandles(ctx, venue, symbol, interval, candles, false, true)
	return err
}

// QueryCandles loads cached candles across existing monthly partitions ordered ascending by time.
func (s *Store) QueryCandles(ctx context.Context, venue, symbol, interval string, fromSec, toSec int64, limit int) ([]Candle, error) {
	return s.queryCandles(ctx, venue, symbol, interval, fromSec, toSec, 0, limit)
}

// Replay limits opening times and publication times independently. Filter
// before LIMIT so late observations cannot displace an older visible page.
func (s *Store) queryCandles(ctx context.Context, venue, symbol, interval string, fromSec, toSec, availableBy int64, limit int) ([]Candle, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > maxCandlesLimit {
		limit = maxCandlesLimit
	}
	monthKeys, err := s.listCandlePartitionKeys()
	if err != nil {
		return nil, err
	}

	out := make([]Candle, 0, min(limit, 512))
	queryOnePartition := func(key string, remaining int) error {
		h, err := s.borrowPartitionDB(key, false)
		if err != nil || h == nil {
			return err
		}
		defer s.releasePartitionDB(h)
		var rows *sql.Rows
		rdb := h.reader()
		if toSec > 0 {
			rows, err = rdb.QueryContext(ctx, `
SELECT ts_sec, open, high, low, close, volume, buy_volume, sell_volume, trades, available_at
FROM candles
WHERE venue = ? AND symbol = ? AND interval = ? AND ts_sec >= ? AND ts_sec <= ?
  AND (? = 0 OR available_at <= ?)
ORDER BY ts_sec DESC
LIMIT ?
`, venue, symbol, interval, fromSec, toSec, availableBy, availableBy, remaining)
		} else {
			rows, err = rdb.QueryContext(ctx, `
SELECT ts_sec, open, high, low, close, volume, buy_volume, sell_volume, trades, available_at
FROM candles
WHERE venue = ? AND symbol = ? AND interval = ? AND ts_sec >= ?
ORDER BY ts_sec DESC
LIMIT ?
`, venue, symbol, interval, fromSec, remaining)
		}
		if err != nil {
			return err
		}
		for rows.Next() {
			var c Candle
			if scanErr := rows.Scan(&c.Time, &c.Open, &c.High, &c.Low, &c.Close, &c.Volume, &c.BuyVolume, &c.SellVolume, &c.Trades, &c.AvailableAt); scanErr != nil {
				_ = rows.Close()
				return scanErr
			}
			out = append(out, c)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return rows.Close()
	}

	for _, key := range monthKeys {
		if len(out) >= limit {
			break
		}
		if !partitionOverlapsWindow(key, fromSec, toSec) {
			continue
		}
		if err := queryOnePartition(key, limit-len(out)); err != nil {
			return nil, err
		}
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out, nil
}

func partitionOverlapsWindow(monthKey string, fromSec, toSec int64) bool {
	start, err := time.Parse("2006_01", monthKey)
	if err != nil {
		return false
	}
	end := start.AddDate(0, 1, 0).Add(-time.Second)
	if fromSec > 0 && end.Unix() < fromSec {
		return false
	}
	if toSec > 0 && start.Unix() > toSec {
		return false
	}
	return true
}

// PruneOldPartitions closes and removes monthly candle partition files whose end month
// precedes now() - maxAgeDays.
func (s *Store) PruneOldPartitions(ctx context.Context, maxAgeDays int) (int, error) {
	if maxAgeDays <= 0 {
		return 0, nil
	}
	cutoff := s.now().UTC().Add(-time.Duration(maxAgeDays) * 24 * time.Hour)
	s.partitionIO.Lock()
	defer s.partitionIO.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, errors.New("marketdata store closed")
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return 0, err
	}
	pruned := 0
	for _, ent := range entries {
		if err := ctx.Err(); err != nil {
			return pruned, err
		}
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, "candles_") || !strings.HasSuffix(name, ".sqlite") {
			continue
		}
		key := strings.TrimSuffix(strings.TrimPrefix(name, "candles_"), ".sqlite")
		monthStart, parseErr := time.Parse("2006_01", key)
		if parseErr != nil {
			continue
		}
		monthEnd := monthStart.AddDate(0, 1, 0)
		if !monthEnd.Before(cutoff) {
			continue
		}
		removed, err := s.removePartitionLocked(s.partitions, key, name)
		if err != nil {
			return pruned, err
		}
		if removed {
			pruned++
			s.invalidateCandleKeysCacheLocked()
		}
	}
	return pruned, nil
}

// Caller holds partitionIO and mu. An active replay or writer keeps its
// partition until the next retention pass.
func (s *Store) removePartitionLocked(handles map[string]*partitionHandle, key, name string) (bool, error) {
	if s.closed {
		return false, errors.New("marketdata store closed")
	}
	if h := handles[key]; h != nil {
		if h.refs > 0 {
			return false, nil
		}
		delete(handles, key)
		h.closing = true
		if err := h.closeDBs(); err != nil {
			return false, err
		}
	}
	base := filepath.Join(s.dir, name)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(base + suffix); err != nil && !os.IsNotExist(err) {
			return false, err
		}
	}
	return true, nil
}

// ListWatchlists returns all persisted user watchlists sorted by updatedAt descending.
func (s *Store) ListWatchlists(ctx context.Context) ([]Watchlist, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return nil, errors.New("marketdata store closed")
	}
	rows, err := s.metaReaderLocked().QueryContext(ctx, `
SELECT id, name, items_json, COALESCE(sections_json, '[]'), created_at, updated_at
FROM watchlists
ORDER BY updated_at DESC, id ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Watchlist{}
	for rows.Next() {
		var w Watchlist
		var rawItems, rawSections string
		if err := rows.Scan(&w.ID, &w.Name, &rawItems, &rawSections, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(rawItems), &w.Items); err != nil {
			w.Items = []WatchlistItem{}
		}
		if strings.TrimSpace(rawSections) != "" && rawSections != "[]" {
			_ = json.Unmarshal([]byte(rawSections), &w.Sections)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// SaveWatchlist validates and persists a watchlist.
func (s *Store) SaveWatchlist(ctx context.Context, w Watchlist) (Watchlist, error) {
	clean, err := ValidateWatchlist(w)
	if err != nil {
		return Watchlist{}, err
	}
	now := s.now().UTC().Unix()
	if clean.CreatedAt == 0 {
		clean.CreatedAt = now
	}
	clean.UpdatedAt = now
	itemsBytes, err := json.Marshal(clean.Items)
	if err != nil {
		return Watchlist{}, err
	}
	sectionsList := clean.Sections
	if sectionsList == nil {
		sectionsList = []string{}
	}
	sectionsBytes, err := json.Marshal(sectionsList)
	if err != nil {
		return Watchlist{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return Watchlist{}, errors.New("marketdata store closed")
	}
	err = s.metaDB.QueryRowContext(ctx, `
INSERT INTO watchlists (id, name, items_json, sections_json, created_at, updated_at)
SELECT ?, ?, ?, ?, ?, ?
WHERE NOT ? OR NOT EXISTS (SELECT 1 FROM watchlists WHERE id=? COLLATE NOCASE)
ON CONFLICT(id) DO UPDATE SET
	name=excluded.name,
	items_json=excluded.items_json,
	sections_json=excluded.sections_json,
	updated_at=excluded.updated_at
RETURNING id`, clean.ID, clean.Name, string(itemsBytes), string(sectionsBytes), clean.CreatedAt, clean.UpdatedAt, w.CreateOnly, clean.ID).Scan(&clean.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return Watchlist{}, os.ErrExist
	}
	if err != nil {
		return Watchlist{}, err
	}
	return clean, nil
}

// DeleteWatchlist deletes a watchlist by ID.
func (s *Store) DeleteWatchlist(ctx context.Context, id string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return false, errors.New("marketdata store closed")
	}
	res, err := s.metaDB.ExecContext(ctx, `DELETE FROM watchlists WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func scanDrawingRow(scan func(dest ...any) error) (ChartDrawing, error) {
	var d ChartDrawing
	var p2Time, p3Time sql.NullInt64
	var p2Price, p3Price sql.NullFloat64
	var pointsJSON, metaJSON sql.NullString
	if err := scan(
		&d.ID,
		&d.Venue,
		&d.Symbol,
		&d.Interval,
		&d.Kind,
		&d.P1.Time,
		&d.P1.Price,
		&p2Time,
		&p2Price,
		&p3Time,
		&p3Price,
		&pointsJSON,
		&metaJSON,
		&d.Label,
		&d.CreatedAt,
		&d.UpdatedAt,
	); err != nil {
		return ChartDrawing{}, err
	}
	if p2Time.Valid && p2Price.Valid {
		d.P2 = &DrawingPoint{Time: p2Time.Int64, Price: p2Price.Float64}
	}
	if p3Time.Valid && p3Price.Valid {
		d.P3 = &DrawingPoint{Time: p3Time.Int64, Price: p3Price.Float64}
	}
	if pointsJSON.Valid {
		raw := strings.TrimSpace(pointsJSON.String)
		if raw != "" && raw != "[]" && raw != "null" {
			var pts []DrawingPoint
			if err := json.Unmarshal([]byte(raw), &pts); err == nil && len(pts) > 0 {
				d.Points = pts
			}
		}
	}
	if metaJSON.Valid {
		raw := strings.TrimSpace(metaJSON.String)
		if raw != "" && raw != "{}" && raw != "null" {
			var meta map[string]any
			if err := json.Unmarshal([]byte(raw), &meta); err == nil && len(meta) > 0 {
				d.Meta = meta
			}
		}
	}
	return d, nil
}

// ListDrawings lists saved chart drawings filtered optionally by venue, symbol, and interval.
func (s *Store) ListDrawings(ctx context.Context, venue, symbol, interval string) ([]ChartDrawing, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return nil, errors.New("marketdata store closed")
	}
	var clauses []string
	var args []any
	if v := strings.TrimSpace(venue); v != "" {
		clauses = append(clauses, "venue = ?")
		args = append(args, v)
	}
	if sym := strings.TrimSpace(symbol); sym != "" {
		clauses = append(clauses, "symbol = ?")
		args = append(args, sym)
	}
	if iv := strings.TrimSpace(interval); iv != "" {
		clauses = append(clauses, "(interval = '' OR interval = ?)")
		args = append(args, iv)
	}
	query := `
SELECT id, venue, symbol, interval, kind, p1_time, p1_price, p2_time, p2_price, p3_time, p3_price, points_json, meta_json, label, created_at, updated_at
FROM chart_drawings`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY updated_at DESC, id ASC"

	rows, err := s.metaReaderLocked().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ChartDrawing, 0)
	for rows.Next() {
		d, scanErr := scanDrawingRow(rows.Scan)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetDrawing returns a single saved chart drawing by ID.
func (s *Store) GetDrawing(ctx context.Context, id string) (ChartDrawing, bool, error) {
	cleanID := strings.TrimSpace(id)
	if !idPattern.MatchString(cleanID) {
		return ChartDrawing{}, false, errors.New("drawing id must match [A-Za-z0-9._-] (1-64 chars)")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return ChartDrawing{}, false, errors.New("marketdata store closed")
	}
	row := s.metaReaderLocked().QueryRowContext(ctx, `
SELECT id, venue, symbol, interval, kind, p1_time, p1_price, p2_time, p2_price, p3_time, p3_price, points_json, meta_json, label, created_at, updated_at
FROM chart_drawings
WHERE id = ?
`, cleanID)
	d, err := scanDrawingRow(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ChartDrawing{}, false, nil
		}
		return ChartDrawing{}, false, err
	}
	return d, true, nil
}

// SaveDrawing validates and upserts a chart drawing subject to per-symbol and total caps.
func (s *Store) SaveDrawing(ctx context.Context, d ChartDrawing) (ChartDrawing, error) {
	clean, err := ValidateChartDrawing(d)
	if err != nil {
		return ChartDrawing{}, err
	}
	now := s.now().UTC().Unix()
	if clean.CreatedAt == 0 {
		clean.CreatedAt = now
	}
	clean.UpdatedAt = now

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return ChartDrawing{}, errors.New("marketdata store closed")
	}

	var existingCreated int64
	exists := false
	err = s.metaDB.QueryRowContext(ctx, `SELECT created_at FROM chart_drawings WHERE id = ?`, clean.ID).Scan(&existingCreated)
	if err == nil {
		exists = true
		if existingCreated > 0 {
			clean.CreatedAt = existingCreated
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ChartDrawing{}, err
	}

	if !exists {
		var symCount int
		if err := s.metaDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM chart_drawings WHERE venue = ? AND symbol = ?`, clean.Venue, clean.Symbol).Scan(&symCount); err != nil {
			return ChartDrawing{}, err
		}
		if symCount >= maxDrawingsPerSymbol {
			return ChartDrawing{}, fmt.Errorf("symbol drawings limit (%d) reached", maxDrawingsPerSymbol)
		}
		var totalCount int
		if err := s.metaDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM chart_drawings`).Scan(&totalCount); err != nil {
			return ChartDrawing{}, err
		}
		if totalCount >= maxDrawingsTotal {
			return ChartDrawing{}, fmt.Errorf("total drawings limit (%d) reached", maxDrawingsTotal)
		}
	}

	var p2Time, p3Time sql.NullInt64
	var p2Price, p3Price sql.NullFloat64
	if clean.P2 != nil {
		p2Time = sql.NullInt64{Int64: clean.P2.Time, Valid: true}
		p2Price = sql.NullFloat64{Float64: clean.P2.Price, Valid: true}
	}
	if clean.P3 != nil {
		p3Time = sql.NullInt64{Int64: clean.P3.Time, Valid: true}
		p3Price = sql.NullFloat64{Float64: clean.P3.Price, Valid: true}
	}
	pointsJSON := "[]"
	if len(clean.Points) > 0 {
		raw, mErr := json.Marshal(clean.Points)
		if mErr != nil {
			return ChartDrawing{}, mErr
		}
		pointsJSON = string(raw)
	}
	metaJSON := "{}"
	if len(clean.Meta) > 0 {
		raw, mErr := json.Marshal(clean.Meta)
		if mErr != nil {
			return ChartDrawing{}, mErr
		}
		metaJSON = string(raw)
	}
	if _, err := s.metaDB.ExecContext(ctx, `
INSERT INTO chart_drawings (id, venue, symbol, interval, kind, p1_time, p1_price, p2_time, p2_price, p3_time, p3_price, points_json, meta_json, label, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	venue = excluded.venue,
	symbol = excluded.symbol,
	interval = excluded.interval,
	kind = excluded.kind,
	p1_time = excluded.p1_time,
	p1_price = excluded.p1_price,
	p2_time = excluded.p2_time,
	p2_price = excluded.p2_price,
	p3_time = excluded.p3_time,
	p3_price = excluded.p3_price,
	points_json = excluded.points_json,
	meta_json = excluded.meta_json,
	label = excluded.label,
	updated_at = excluded.updated_at
`, clean.ID, clean.Venue, clean.Symbol, clean.Interval, clean.Kind, clean.P1.Time, clean.P1.Price, p2Time, p2Price, p3Time, p3Price, pointsJSON, metaJSON, clean.Label, clean.CreatedAt, clean.UpdatedAt); err != nil {
		return ChartDrawing{}, err
	}
	return clean, nil
}

// DeleteDrawing removes a persisted chart drawing by ID.
func (s *Store) DeleteDrawing(ctx context.Context, id string) (bool, error) {
	cleanID := strings.TrimSpace(id)
	if !idPattern.MatchString(cleanID) {
		return false, errors.New("drawing id must match [A-Za-z0-9._-] (1-64 chars)")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return false, errors.New("marketdata store closed")
	}
	res, err := s.metaDB.ExecContext(ctx, `DELETE FROM chart_drawings WHERE id = ?`, cleanID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SaveMacroCache caches fetched FRED points.
func (s *Store) SaveMacroCache(ctx context.Context, seriesID string, pts []MacroPoint) error {
	raw, err := json.Marshal(pts)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return errors.New("marketdata store closed")
	}
	_, err = s.metaDB.ExecContext(ctx, `
INSERT INTO macro_cache (series_id, payload_json, updated_at)
VALUES (?, ?, ?)
ON CONFLICT(series_id) DO UPDATE SET payload_json=excluded.payload_json, updated_at=excluded.updated_at
`, seriesID, string(raw), s.now().UTC().Unix())
	return err
}

// LoadMacroCache retrieves cached FRED points if stored.
func (s *Store) LoadMacroCache(ctx context.Context, seriesID string) ([]MacroPoint, int64, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return nil, 0, false, errors.New("marketdata store closed")
	}
	var raw string
	var updated int64
	err := s.metaReaderLocked().QueryRowContext(ctx, `SELECT payload_json, updated_at FROM macro_cache WHERE series_id = ?`, seriesID).Scan(&raw, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	var pts []MacroPoint
	if err := json.Unmarshal([]byte(raw), &pts); err != nil {
		return nil, 0, false, nil
	}
	return pts, updated, true, nil
}

// UpsertCustomFeedMeta persists summary metadata for an imported OHLCV venue+symbol+interval feed (capped at 64).
func (s *Store) UpsertCustomFeedMeta(ctx context.Context, meta CustomFeedSummary) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return errors.New("marketdata store closed")
	}
	venue := strings.TrimSpace(meta.Venue)
	if venue == "" {
		venue = VenueCustom
	}
	var existing int
	err := s.metaDB.QueryRowContext(ctx, `SELECT 1 FROM custom_feeds WHERE venue = ? AND symbol = ? AND interval = ?`, venue, meta.Symbol, meta.Interval).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		var count int
		if err := s.metaDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM custom_feeds`).Scan(&count); err != nil {
			return err
		}
		if count >= maxCustomFeeds {
			return fmt.Errorf("custom feeds limit (%d) reached", maxCustomFeeds)
		}
	} else if err != nil {
		return err
	}
	_, err = s.metaDB.ExecContext(ctx, `
INSERT INTO custom_feeds (venue, symbol, interval, bar_count, last_time, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(venue, symbol, interval) DO UPDATE SET
	bar_count = excluded.bar_count,
	last_time = excluded.last_time,
	updated_at = excluded.updated_at
`, venue, meta.Symbol, meta.Interval, meta.BarCount, meta.LastTime, meta.UpdatedAt)
	if err != nil && strings.Contains(err.Error(), "ON CONFLICT clause does not match") {
		_, delErr := s.metaDB.ExecContext(ctx, `DELETE FROM custom_feeds WHERE venue = ? AND symbol = ? AND interval = ?`, venue, meta.Symbol, meta.Interval)
		if delErr == nil {
			_, err = s.metaDB.ExecContext(ctx, `
INSERT INTO custom_feeds (venue, symbol, interval, bar_count, last_time, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
`, venue, meta.Symbol, meta.Interval, meta.BarCount, meta.LastTime, meta.UpdatedAt)
		}
	}
	return err
}

// ListCustomFeeds returns stored custom feed summaries sorted by updated_at descending.
func (s *Store) ListCustomFeeds(ctx context.Context) ([]CustomFeedSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.metaDB == nil {
		return nil, errors.New("marketdata store closed")
	}
	rows, err := s.metaReaderLocked().QueryContext(ctx, `
SELECT venue, symbol, interval, bar_count, last_time, updated_at
FROM custom_feeds
ORDER BY updated_at DESC, symbol ASC, interval ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CustomFeedSummary, 0)
	for rows.Next() {
		var f CustomFeedSummary
		if err := rows.Scan(&f.Venue, &f.Symbol, &f.Interval, &f.BarCount, &f.LastTime, &f.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Close deterministically closes all SQLite partitions and meta.sqlite.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	var toClose []*sql.DB
	for _, pool := range []map[string]*partitionHandle{s.partitions, s.recPartitions} {
		for key, h := range pool {
			delete(pool, key)
			if h != nil {
				h.closing = true
				if h.refs <= 0 {
					toClose = append(toClose, h.takeDBsLocked()...)
				}
			}
		}
	}
	metaReadDB := s.metaReadDB
	s.metaReadDB = nil
	metaDB := s.metaDB
	s.metaDB = nil
	s.mu.Unlock()

	errs := []error{closePartitionDBs(toClose)}
	if metaReadDB != nil {
		if err := metaReadDB.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close meta.sqlite reader: %w", err))
		}
	}
	if metaDB != nil {
		sqliteutil.UnregisterDB(metaDB)
		if err := metaDB.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close meta.sqlite: %w", err))
		}
	}
	return errors.Join(errs...)
}
