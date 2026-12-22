package marketdata

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

func recorderDayKeyForUnixSec(tsSec int64) string {
	return time.Unix(tsSec, 0).UTC().Format("2006_01_02")
}

func recorderFileName(dayKey string) string {
	return fmt.Sprintf("recorder_%s.sqlite", dayKey)
}

func encodeOrderBookLevelsBlob(levels []OrderBookLevel, maxLevels int) []byte {
	if maxLevels <= 0 || maxLevels > 64 {
		maxLevels = 32
	}
	n := len(levels)
	if n > maxLevels {
		n = maxLevels
	}
	buf := make([]byte, n*16)
	for i := 0; i < n; i++ {
		binary.LittleEndian.PutUint64(buf[i*16:i*16+8], math.Float64bits(levels[i].Price))
		binary.LittleEndian.PutUint64(buf[i*16+8:i*16+16], math.Float64bits(levels[i].Size))
	}
	return buf
}

func decodeOrderBookLevelsBlob(raw []byte) []OrderBookLevel {
	n := len(raw) / 16
	if n == 0 {
		return nil
	}
	out := make([]OrderBookLevel, 0, n)
	var running float64
	for i := 0; i < n; i++ {
		p := math.Float64frombits(binary.LittleEndian.Uint64(raw[i*16 : i*16+8]))
		sz := math.Float64frombits(binary.LittleEndian.Uint64(raw[i*16+8 : i*16+16]))
		if !isFiniteFloat(p) || !isFiniteFloat(sz) || p <= 0 || sz < 0 {
			continue
		}
		running += sz
		out = append(out, OrderBookLevel{Price: p, Size: sz, Total: running})
	}
	return out
}

func (s *Store) initRecorderMetaSchema() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS recorder_gaps (
 day INTEGER NOT NULL, venue TEXT NOT NULL, symbol TEXT NOT NULL, stream TEXT NOT NULL,
 reason TEXT NOT NULL, first_sec INTEGER NOT NULL, last_sec INTEGER NOT NULL,
 PRIMARY KEY(day,venue,symbol,stream,reason)
);
CREATE TABLE IF NOT EXISTS recorder_config (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	config_json TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);
`
	_, err := s.metaDB.Exec(ddl)
	return err
}

// GetRecorderConfig loads the persisted recorder configuration, defaulting to Enabled=false.
func (s *Store) GetRecorderConfig(ctx context.Context) (RecorderConfig, error) {
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return DefaultRecorderConfig(), errors.New("marketdata store closed")
	}
	db := s.metaReaderLocked()
	s.mu.RUnlock()

	return readRecorderConfig(ctx, db)
}

// RecorderEnabled probes only an existing read-only catalog. Cold profiles and
// disabled or invalid configurations do not start feeds or create partitions.
func RecorderEnabled(ctx context.Context, dir string) bool {
	if dir == "" || ctx.Err() != nil {
		return false
	}
	path := filepath.Join(dir, marketDataDirName, "meta.sqlite")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return false
	}
	db, err := openSQLiteMetaReadDB(path)
	if err != nil {
		return false
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cfg, err := readRecorderConfig(ctx, db)
	return err == nil && cfg.active()
}

func readRecorderConfig(ctx context.Context, db *sql.DB) (RecorderConfig, error) {
	var raw string
	var enabledInt int
	var updatedAt int64
	err := db.QueryRowContext(ctx, `SELECT enabled, config_json, updated_at FROM recorder_config WHERE id = 1`).Scan(&enabledInt, &raw, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultRecorderConfig(), nil
	}
	if err != nil {
		return DefaultRecorderConfig(), err
	}
	cfg := DefaultRecorderConfig()
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultRecorderConfig(), err
	}
	cfg.Enabled = enabledInt == 1
	cfg.UpdatedAt = updatedAt
	norm, nErr := NormalizeRecorderConfig(cfg)
	if nErr != nil {
		return DefaultRecorderConfig(), nil
	}
	return norm, nil
}

// SaveRecorderConfig validates and persists the recorder configuration in meta.sqlite.
func (s *Store) SaveRecorderConfig(ctx context.Context, cfg RecorderConfig) (RecorderConfig, error) {
	norm, err := NormalizeRecorderConfig(cfg)
	if err != nil {
		return RecorderConfig{}, err
	}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return RecorderConfig{}, errors.New("marketdata store closed")
	}
	db := s.metaDB
	s.mu.RUnlock()

	nowSec := s.now().UTC().Unix()
	norm.UpdatedAt = nowSec
	raw, err := json.Marshal(norm)
	if err != nil {
		return RecorderConfig{}, err
	}
	enInt := 0
	if norm.Enabled {
		enInt = 1
	}
	_, err = db.ExecContext(ctx, `
INSERT INTO recorder_config (id, enabled, config_json, updated_at)
VALUES (1, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
	enabled = excluded.enabled,
	config_json = excluded.config_json,
	updated_at = excluded.updated_at
`, enInt, string(raw), nowSec)
	if err != nil {
		return RecorderConfig{}, err
	}
	return norm, nil
}

func recorderDayOverlapsWindow(dayKey string, fromSec, toSec int64) bool {
	dayStart, err := time.Parse("2006_01_02", dayKey)
	if err != nil {
		return false
	}
	dayStart = dayStart.UTC()
	dayEnd := dayStart.Add(24*time.Hour - time.Second)
	if fromSec > 0 && dayEnd.Unix() < fromSec {
		return false
	}
	if toSec > 0 && dayStart.Unix() > toSec {
		return false
	}
	return true
}

const bookSchema = `
CREATE TABLE IF NOT EXISTS rec_book_snapshots (
	venue TEXT NOT NULL, symbol TEXT NOT NULL, ts_ms INTEGER NOT NULL,
	sequence INTEGER NOT NULL, available_ms INTEGER NOT NULL,
	source TEXT NOT NULL, quality TEXT NOT NULL, fixture INTEGER NOT NULL,
	mid REAL NOT NULL, spread REAL NOT NULL,
	bids_blob BLOB NOT NULL, asks_blob BLOB NOT NULL,
	PRIMARY KEY (venue, symbol, ts_ms, sequence)
) WITHOUT ROWID;`

// Older partitions contain only a second bucket. Do not expose its final
// sample at the beginning of that second, or infer verified provenance.
const legacyBookColumns = `ts_sec*1000,0,(ts_sec+1)*1000,'','legacy-seconds',0,mid,spread,bids_blob,asks_blob`
const hasTradeReceipt = `SELECT EXISTS(SELECT 1 FROM pragma_table_info('rec_trades') WHERE name='available_at_ms')`
const hasSecondBooks = `SELECT EXISTS(SELECT 1 FROM pragma_table_info('rec_book_snapshots') WHERE name='ts_sec')`

func (s *Store) borrowRecorderPartitionDB(dayKey string, create bool) (*partitionHandle, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("marketdata store closed")
	}
	if s.recPartitions == nil {
		s.recPartitions = make(map[string]*partitionHandle)
	}
	if h, ok := s.recPartitions[dayKey]; ok && h != nil && !h.closing && h.db != nil {
		h.refs++
		s.lruSeq++
		h.lastUsed = s.lruSeq
		s.mu.Unlock()
		return h, nil
	}
	path := filepath.Join(s.dir, recorderFileName(dayKey))
	s.mu.Unlock()

	if !create {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return nil, nil
		}
	}
	db, err := openSQLiteDB(path)
	if err != nil {
		return nil, err
	}
	const ddl = `
CREATE TABLE IF NOT EXISTS rec_trades (
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	base TEXT NOT NULL,
	ts_ms INTEGER NOT NULL,
	trade_id TEXT NOT NULL,
 available_at_ms INTEGER NOT NULL DEFAULT 0,
	price REAL NOT NULL,
	size REAL NOT NULL,
	notional_usd REAL NOT NULL,
	side TEXT NOT NULL,
	PRIMARY KEY (venue, symbol, ts_ms, trade_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_rec_trades_base_ts ON rec_trades (base, ts_ms DESC);

` + bookSchema + `
CREATE TABLE IF NOT EXISTS rec_derivatives (
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	base TEXT NOT NULL,
	ts_sec INTEGER NOT NULL,
	mark_price REAL NOT NULL,
	index_price REAL NOT NULL,
	funding_rate REAL NOT NULL,
	next_funding_at INTEGER NOT NULL DEFAULT 0,
	oi_usd REAL NOT NULL,
	vol24h_usd REAL NOT NULL,
	status TEXT NOT NULL DEFAULT 'ok',
	PRIMARY KEY (venue, symbol, ts_sec)
);
CREATE INDEX IF NOT EXISTS idx_rec_deriv_base_ts ON rec_derivatives (base, ts_sec DESC);

CREATE TABLE IF NOT EXISTS rec_liquidations (
	id TEXT PRIMARY KEY,
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	base TEXT NOT NULL,
	ts_ms INTEGER NOT NULL,
	side TEXT NOT NULL,
	price REAL NOT NULL,
	size REAL NOT NULL,
	notional_usd REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rec_liq_base_ts ON rec_liquidations (base, ts_ms DESC);
`
	if _, err := db.Exec(ddl); err != nil {
		_ = db.Close()
		return nil, err
	}
	readDB, rErr := openSQLiteReadDB(path)
	if rErr != nil {
		_ = db.Close()
		return nil, rErr
	}

	var closeDup []*sql.DB
	var toClose []*sql.DB
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = readDB.Close()
		_ = db.Close()
		return nil, errors.New("marketdata store closed")
	}
	if s.recPartitions == nil {
		s.recPartitions = make(map[string]*partitionHandle)
	}
	if existing, ok := s.recPartitions[dayKey]; ok && existing != nil && !existing.closing && existing.db != nil {
		existing.refs++
		s.lruSeq++
		existing.lastUsed = s.lruSeq
		closeDup = []*sql.DB{readDB, db}
		s.mu.Unlock()
		for _, cdb := range closeDup {
			_ = cdb.Close()
		}
		return existing, nil
	}
	s.lruSeq++
	h := &partitionHandle{
		key:        dayKey,
		isRecorder: true,
		db:         db,
		readDB:     readDB,
		refs:       1,
		lastUsed:   s.lruSeq,
	}
	s.recPartitions[dayKey] = h
	toClose = s.evictOverflowLocked()
	s.mu.Unlock()
	for _, cdb := range toClose {
		_ = cdb.Close()
	}
	return h, nil
}

func (s *Store) listRecorderPartitionKeysDesc() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "recorder_") || !strings.HasSuffix(name, ".sqlite") {
			continue
		}
		dayKey := strings.TrimSuffix(strings.TrimPrefix(name, "recorder_"), ".sqlite")
		if _, err := time.Parse("2006_01_02", dayKey); err != nil {
			continue
		}
		keys = append(keys, dayKey)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(keys)))
	return keys, nil
}

var errConflictingTrade = errors.New("conflicting recorded trade")

// InsertRecordedTrades writes a batch of trades into their UTC daily SQLite partitions.
func (s *Store) InsertRecordedTrades(ctx context.Context, trades []RecordedTrade) error {
	if len(trades) == 0 {
		return nil
	}
	var conflict error
	grouped := make(map[string][]RecordedTrade)
	for _, tr := range trades {
		if tr.TimeMs <= 0 || !isFiniteFloat(tr.Price) || tr.Price <= 0 || !isFiniteFloat(tr.Size) || tr.Size <= 0 {
			continue
		}
		dayKey := recorderDayKeyForUnixSec(tr.TimeMs / 1000)
		grouped[dayKey] = append(grouped[dayKey], tr)
	}
	writeDay := func(dayKey string, batch []RecordedTrade) error {
		h, err := s.borrowRecorderPartitionDB(dayKey, true)
		if err != nil {
			return err
		}
		defer s.releasePartitionDB(h)
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		// Upgrade only on a write. Never infer receipt time for existing rows.
		var stamped bool
		if err = tx.QueryRowContext(ctx, hasTradeReceipt).Scan(&stamped); err == nil && !stamped {
			_, err = tx.ExecContext(ctx, "ALTER TABLE rec_trades ADD COLUMN available_at_ms INTEGER NOT NULL DEFAULT 0")
		}
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO rec_trades (venue, symbol, base, ts_ms, trade_id, price, size, notional_usd, side, available_at_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(venue,symbol,ts_ms,trade_id) DO NOTHING`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		for _, tr := range batch {
			notional := tr.NotionalUSD
			if notional <= 0 {
				notional = tr.Price * tr.Size
			}
			tid := strings.TrimSpace(tr.TradeID)
			if tid == "" || tid == "0" {
				tid = fmt.Sprintf("%d:%d", tr.TimeMs, s.recIDSeq.Add(1))
			}
			base := tr.Base
			if base == "" {
				base = NormalizeBaseAsset(tr.Symbol)
			}
			if tr.AvailableAtMs == 0 {
				tr.AvailableAtMs = s.now().UnixMilli()
			}
			result, err := stmt.ExecContext(ctx, tr.Venue, tr.Symbol, base, tr.TimeMs, tid, tr.Price, tr.Size, notional, tr.Side, tr.AvailableAtMs)
			if err == nil {
				var n int64
				if n, err = result.RowsAffected(); err == nil && n == 0 {
					var match bool
					err = tx.QueryRowContext(ctx, `SELECT price=? AND size=? AND side=? AND base=? AND notional_usd=? FROM rec_trades WHERE venue=? AND symbol=? AND ts_ms=? AND trade_id=?`, tr.Price, tr.Size, tr.Side, base, notional, tr.Venue, tr.Symbol, tr.TimeMs, tid).Scan(&match)
					if err == nil && !match {
						conflict = errConflictingTrade
					}
				}
			}
			if err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				return err
			}
		}
		_ = stmt.Close()
		return tx.Commit()
	}
	for dayKey, batch := range grouped {
		if err := writeDay(dayKey, batch); err != nil {
			return err
		}
	}
	return conflict
}

// InsertRecordedBookSnapshot persists a compact packed-float64 L2 snapshot into its daily partition.
func (s *Store) InsertRecordedBookSnapshot(ctx context.Context, snap OrderBookSnapshot) error {
	return s.InsertRecordedBookSnapshots(ctx, []OrderBookSnapshot{snap})
}

// InsertRecordedBookSnapshots persists a batch of L2 snapshots grouped by UTC day in single SQLite transactions.
func (s *Store) InsertRecordedBookSnapshots(ctx context.Context, snaps []OrderBookSnapshot) error {
	if len(snaps) == 0 {
		return nil
	}
	grouped := make(map[string][]OrderBookSnapshot)
	for _, snap := range snaps {
		if snap.Time <= 0 || (len(snap.Bids) == 0 && len(snap.Asks) == 0) {
			continue
		}
		if snap.AvailableAtMs == 0 {
			snap.AvailableAtMs = snap.Time
		}
		if snap.AvailableAtMs < snap.Time || snap.Source == "sequence-gap" {
			return errors.New("invalid depth observation")
		}
		dayKey := recorderDayKeyForUnixSec(snap.Time / 1000)
		grouped[dayKey] = append(grouped[dayKey], snap)
	}
	writeDay := func(dayKey string, batch []OrderBookSnapshot) error {
		h, err := s.borrowRecorderPartitionDB(dayKey, true)
		if err != nil {
			return err
		}
		defer s.releasePartitionDB(h)
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		var legacy bool
		if err := tx.QueryRowContext(ctx, hasSecondBooks).Scan(&legacy); err != nil {
			return err
		}
		if legacy {
			// Budget for a second copy and its journal before touching the schema.
			if s.canWriteHistory != nil {
				var size uint64
				if err := tx.QueryRowContext(ctx, "SELECT page_count * page_size FROM pragma_page_count, pragma_page_size").Scan(&size); err != nil {
					return err
				}
				if !s.canWriteHistory((1 << 20) + 2*size + uint64(len(batch))*32*512) {
					return errHistorySpace
				}
			}
			// Upgrade only the daily partition being appended to. A failed
			// migration or batch rolls back the table and its original rows.
			if _, err := tx.ExecContext(ctx, `ALTER TABLE rec_book_snapshots RENAME TO rec_book_seconds;`+bookSchema+
				`INSERT INTO rec_book_snapshots SELECT venue,symbol,`+legacyBookColumns+` FROM rec_book_seconds;
				DROP TABLE rec_book_seconds;`); err != nil {
				return err
			}
		}
		stmt, err := tx.PrepareContext(ctx, `
INSERT INTO rec_book_snapshots (venue,symbol,ts_ms,sequence,available_ms,source,quality,fixture,mid,spread,bids_blob,asks_blob)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(venue,symbol,ts_ms,sequence) DO NOTHING`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, snap := range batch {
			bids := encodeOrderBookLevelsBlob(snap.Bids, 32)
			asks := encodeOrderBookLevelsBlob(snap.Asks, 32)
			result, err := stmt.ExecContext(ctx, snap.Venue, snap.Symbol, snap.Time, snap.Sequence, snap.AvailableAtMs, snap.Source, snap.Quality, snap.Fixture, snap.MidPrice, snap.Spread, bids, asks)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				// Sampling the same cached observation again must preserve its first availability.
				var same bool
				err = tx.QueryRowContext(ctx, `SELECT source=? AND quality=? AND fixture=? AND mid=? AND spread=? AND bids_blob=? AND asks_blob=?
					FROM rec_book_snapshots WHERE venue=? AND symbol=? AND ts_ms=? AND sequence=?`, snap.Source, snap.Quality, snap.Fixture, snap.MidPrice, snap.Spread, bids, asks, snap.Venue, snap.Symbol, snap.Time, snap.Sequence).Scan(&same)
				if err != nil {
					return err
				}
				if !same {
					return errors.New("conflicting recorded depth observation")
				}
			}
		}
		return tx.Commit()
	}
	for dayKey, batch := range grouped {
		if err := writeDay(dayKey, batch); err != nil {
			return err
		}
	}
	return nil
}

// InsertRecordedDerivatives persists a batch of funding/OI snapshots into their daily partitions.
func (s *Store) InsertRecordedDerivatives(ctx context.Context, items []DerivativeSnapshot) error {
	if len(items) == 0 {
		return nil
	}
	grouped := make(map[string][]DerivativeSnapshot)
	for _, d := range items {
		if d.Time <= 0 || d.Venue == "" {
			continue
		}
		dayKey := recorderDayKeyForUnixSec(d.Time)
		grouped[dayKey] = append(grouped[dayKey], d)
	}
	writeDay := func(dayKey string, batch []DerivativeSnapshot) error {
		h, err := s.borrowRecorderPartitionDB(dayKey, true)
		if err != nil {
			return err
		}
		defer s.releasePartitionDB(h)
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `
INSERT OR REPLACE INTO rec_derivatives
  (venue, symbol, base, ts_sec, mark_price, index_price, funding_rate, next_funding_at, oi_usd, vol24h_usd, status)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		for _, d := range batch {
			if _, err := stmt.ExecContext(ctx, d.Venue, d.Symbol, NormalizeBaseAsset(firstNonEmptyStr(d.Base, d.Symbol)), d.Time, d.MarkPrice, d.IndexPrice, d.FundingRate, d.NextFundingAt, d.OpenInterestUSD, d.Volume24hUSD, firstNonEmptyStr(d.Status, "ok")); err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				return err
			}
		}
		_ = stmt.Close()
		return tx.Commit()
	}
	for dayKey, batch := range grouped {
		if err := writeDay(dayKey, batch); err != nil {
			return err
		}
	}
	return nil
}

// InsertRecordedLiquidations persists forced liquidation prints into their daily partitions.
func (s *Store) InsertRecordedLiquidations(ctx context.Context, items []LiquidationEvent) error {
	if len(items) == 0 {
		return nil
	}
	grouped := make(map[string][]LiquidationEvent)
	for _, liq := range items {
		if liq.Time <= 0 || liq.Price <= 0 || liq.Size <= 0 {
			continue
		}
		dayKey := recorderDayKeyForUnixSec(liq.Time / 1000)
		grouped[dayKey] = append(grouped[dayKey], liq)
	}
	writeDay := func(dayKey string, batch []LiquidationEvent) error {
		h, err := s.borrowRecorderPartitionDB(dayKey, true)
		if err != nil {
			return err
		}
		defer s.releasePartitionDB(h)
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		stmt, err := tx.PrepareContext(ctx, `
INSERT OR IGNORE INTO rec_liquidations (id, venue, symbol, base, ts_ms, side, price, size, notional_usd)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		for _, liq := range batch {
			notional := liq.NotionalUSD
			if notional <= 0 {
				notional = liq.Price * liq.Size
			}
			id := strings.TrimSpace(liq.ID)
			if id == "" {
				id = fmt.Sprintf("%s:%s:%d:%s:%d", liq.Venue, liq.Symbol, liq.Time, liq.Side, s.recIDSeq.Add(1))
			}
			if _, err := stmt.ExecContext(ctx, id, liq.Venue, liq.Symbol, NormalizeBaseAsset(firstNonEmptyStr(liq.Base, liq.Symbol)), liq.Time, liq.Side, liq.Price, liq.Size, notional); err != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				return err
			}
		}
		_ = stmt.Close()
		return tx.Commit()
	}
	for dayKey, batch := range grouped {
		if err := writeDay(dayKey, batch); err != nil {
			return err
		}
	}
	return nil
}

// QueryRecordedBookSnapshots returns decoded L2 snapshots ordered chronologically.
func (s *Store) QueryRecordedBookSnapshots(ctx context.Context, venue, symbol string, fromSec, toSec int64, limit int) ([]OrderBookSnapshot, error) {
	if limit <= 0 {
		limit = 180
	} else if limit > 600 {
		limit = 600
	}
	keys, err := s.listRecorderPartitionKeysDesc()
	if err != nil {
		return nil, err
	}
	out := make([]OrderBookSnapshot, 0, min(limit, 64))
	readDay := func(dayKey string) error {
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			return err
		}
		defer s.releasePartitionDB(h)
		// Keep schema detection and the data query on one side of any upgrade.
		reader, err := h.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return err
		}
		defer reader.Rollback()
		var legacy bool
		if err := reader.QueryRowContext(ctx, hasSecondBooks).Scan(&legacy); err != nil {
			return err
		}
		columns := `ts_ms,sequence,available_ms,source,quality,fixture,mid,spread,bids_blob,asks_blob`
		if legacy {
			columns = legacyBookColumns
		}
		q := `SELECT ` + columns + ` FROM rec_book_snapshots WHERE venue=? AND symbol=?`
		args := []any{venue, symbol}
		if legacy {
			if fromSec > 0 {
				q += " AND ts_sec>=?"
				args = append(args, fromSec)
			}
			if toSec > 0 {
				q += " AND ts_sec<?"
				args = append(args, toSec)
			}
			q += " ORDER BY ts_sec DESC LIMIT ?"
		} else {
			if fromSec > math.MaxInt64/1000 {
				return nil
			}
			if fromSec > 0 {
				q += " AND ts_ms>=?"
				args = append(args, fromSec*1000)
			}
			if toSec > 0 && toSec <= math.MaxInt64/1000 {
				q += " AND ts_ms<=? AND available_ms<=?"
				args = append(args, toSec*1000, toSec*1000)
			}
			q += " ORDER BY ts_ms DESC,sequence DESC LIMIT ?"
		}
		args = append(args, limit-len(out))
		rows, err := reader.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			snap := OrderBookSnapshot{Venue: venue, Symbol: symbol}
			var bids, asks []byte
			if err := rows.Scan(&snap.Time, &snap.Sequence, &snap.AvailableAtMs, &snap.Source, &snap.Quality, &snap.Fixture, &snap.MidPrice, &snap.Spread, &bids, &asks); err != nil {
				return err
			}
			snap.Bids = decodeOrderBookLevelsBlob(bids)
			snap.Asks = decodeOrderBookLevelsBlob(asks)
			out = append(out, snap)
		}
		return rows.Err()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		if !recorderDayOverlapsWindow(dayKey, fromSec, toSec) {
			continue
		}
		if err := readDay(dayKey); err != nil {
			return nil, err
		}
	}
	slices.Reverse(out)
	return out, nil
}

// A nil selection is an unrestricted store read. An empty selection is
// deliberate and must never be widened to all venues.
type recordedVenues []string

func singleVenue(venue string) recordedVenues {
	if venue == "" {
		return nil
	}
	return recordedVenues{venue}
}

func (v recordedVenues) includes(venue string) bool {
	return v == nil || slices.Contains(v, venue)
}

// Apply the feed selection before LIMIT in each partition, just like the replay clock.
func (v recordedVenues) where() (string, []any) {
	if v == nil {
		return "", nil
	}
	if len(v) == 0 {
		return " AND 0", nil
	}
	args := make([]any, len(v))
	for i, venue := range v {
		args[i] = venue
	}
	return " AND venue IN (?" + strings.Repeat(",?", len(v)-1) + ")", args
}

// QueryRecordedTrades returns recorded trades ordered chronologically.
func (s *Store) QueryRecordedTrades(ctx context.Context, venue, symbol, base string, fromMs, toMs int64, limit int) ([]RecordedTrade, error) {
	return s.queryRecordedTrades(ctx, singleVenue(venue), symbol, base, fromMs, toMs, 0, limit)
}

// Apply the replay clock before LIMIT, so late arrivals cannot displace observations.
func (s *Store) queryRecordedTrades(ctx context.Context, venues recordedVenues, symbol, base string, fromMs, toMs, decisionMs int64, limit int) ([]RecordedTrade, error) {
	if limit <= 0 {
		limit = 500
	} else if limit > 20000 {
		limit = 20000
	}
	keys, err := s.listRecorderPartitionKeysDesc()
	if err != nil {
		return nil, err
	}
	fromSec := fromMs / 1000
	toSec := int64(0)
	if toMs > 0 {
		toSec = (toMs + 999) / 1000
	}
	out := make([]RecordedTrade, 0, min(limit, 128))
	readDay := func(dayKey string) error {
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			return err
		}
		defer s.releasePartitionDB(h)
		var stamped bool
		if err := h.reader().QueryRowContext(ctx, hasTradeReceipt).Scan(&stamped); err != nil {
			return err
		}
		receipt := "0"
		if stamped {
			receipt = "available_at_ms"
		} else if decisionMs > 0 {
			return nil
		}
		q := `SELECT venue, symbol, base, ts_ms, trade_id, price, size, notional_usd, side, ` + receipt + ` FROM rec_trades WHERE 1=1`
		filter, args := venues.where()
		q += filter
		if decisionMs > 0 {
			q += " AND available_at_ms >= ts_ms AND available_at_ms <= ?"
			args = append(args, decisionMs)
		}

		if symbol != "" {
			q += ` AND symbol = ?`
			args = append(args, symbol)
		}
		if base != "" {
			q += ` AND base = ?`
			args = append(args, NormalizeBaseAsset(base))
		}
		if fromMs > 0 {
			q += ` AND ts_ms >= ?`
			args = append(args, fromMs)
		}
		if toMs > 0 {
			q += ` AND ts_ms <= ?`
			args = append(args, toMs)
		}
		q += ` ORDER BY ts_ms DESC,venue DESC,symbol DESC,trade_id DESC LIMIT ?`
		args = append(args, limit-len(out))
		rows, err := h.reader().QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var tr RecordedTrade
			if err := rows.Scan(&tr.Venue, &tr.Symbol, &tr.Base, &tr.TimeMs, &tr.TradeID, &tr.Price, &tr.Size, &tr.NotionalUSD, &tr.Side, &tr.AvailableAtMs); err != nil {
				return err
			}
			out = append(out, tr)
		}
		return rows.Err()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		if !recorderDayOverlapsWindow(dayKey, fromSec, toSec) {
			continue
		}
		if err := readDay(dayKey); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.TimeMs != b.TimeMs {
			return a.TimeMs < b.TimeMs
		}
		if a.Venue != b.Venue {
			return a.Venue < b.Venue
		}
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		return a.TradeID < b.TradeID
	})
	return out, nil
}

// QueryRecordedDerivatives returns recorded funding & open interest snapshots chronologically.
func (s *Store) QueryRecordedDerivatives(ctx context.Context, venue, base string, fromSec, toSec int64, limit int) ([]DerivativeSnapshot, error) {
	return s.queryRecordedDerivatives(ctx, singleVenue(venue), base, fromSec, toSec, limit)
}

func (s *Store) queryRecordedDerivatives(ctx context.Context, venues recordedVenues, base string, fromSec, toSec int64, limit int) ([]DerivativeSnapshot, error) {
	if limit <= 0 {
		limit = 500
	} else if limit > 5000 {
		limit = 5000
	}
	keys, err := s.listRecorderPartitionKeysDesc()
	if err != nil {
		return nil, err
	}
	out := make([]DerivativeSnapshot, 0, min(limit, 128))
	readDay := func(dayKey string) error {
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			return err
		}
		defer s.releasePartitionDB(h)
		q := `SELECT venue, symbol, base, ts_sec, mark_price, index_price, funding_rate, next_funding_at, oi_usd, vol24h_usd, status FROM rec_derivatives WHERE 1=1`
		filter, args := venues.where()
		q += filter

		if base != "" {
			q += ` AND base = ?`
			args = append(args, NormalizeBaseAsset(base))
		}
		if fromSec > 0 {
			q += ` AND ts_sec >= ?`
			args = append(args, fromSec)
		}
		if toSec > 0 {
			q += ` AND ts_sec <= ?`
			args = append(args, toSec)
		}
		q += ` ORDER BY ts_sec DESC,venue DESC,symbol DESC LIMIT ?`
		args = append(args, limit-len(out))
		rows, err := h.reader().QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d DerivativeSnapshot
			if err := rows.Scan(&d.Venue, &d.Symbol, &d.Base, &d.Time, &d.MarkPrice, &d.IndexPrice, &d.FundingRate, &d.NextFundingAt, &d.OpenInterestUSD, &d.Volume24hUSD, &d.Status); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		if !recorderDayOverlapsWindow(dayKey, fromSec, toSec) {
			continue
		}
		if err := readDay(dayKey); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

// QueryRecordedLiquidations returns recorded forced liquidations chronologically.
func (s *Store) QueryRecordedLiquidations(ctx context.Context, venue, base string, fromMs, toMs int64, limit int) ([]LiquidationEvent, error) {
	return s.queryRecordedLiquidations(ctx, singleVenue(venue), base, fromMs, toMs, limit)
}

func (s *Store) queryRecordedLiquidations(ctx context.Context, venues recordedVenues, base string, fromMs, toMs int64, limit int) ([]LiquidationEvent, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	keys, err := s.listRecorderPartitionKeysDesc()
	if err != nil {
		return nil, err
	}
	fromSec := fromMs / 1000
	toSec := int64(0)
	if toMs > 0 {
		toSec = (toMs + 999) / 1000
	}
	out := make([]LiquidationEvent, 0, min(limit, 64))
	readDay := func(dayKey string) error {
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			return err
		}
		defer s.releasePartitionDB(h)
		q := `SELECT id, venue, symbol, base, ts_ms, side, price, size, notional_usd FROM rec_liquidations WHERE 1=1`
		filter, args := venues.where()
		q += filter

		if base != "" {
			q += ` AND base = ?`
			args = append(args, NormalizeBaseAsset(base))
		}
		if fromMs > 0 {
			q += ` AND ts_ms >= ?`
			args = append(args, fromMs)
		}
		if toMs > 0 {
			q += ` AND ts_ms <= ?`
			args = append(args, toMs)
		}
		q += ` ORDER BY ts_ms DESC,venue DESC,symbol DESC,id DESC LIMIT ?`
		args = append(args, limit-len(out))
		rows, err := h.reader().QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var liq LiquidationEvent
			if err := rows.Scan(&liq.ID, &liq.Venue, &liq.Symbol, &liq.Base, &liq.Time, &liq.Side, &liq.Price, &liq.Size, &liq.NotionalUSD); err != nil {
				return err
			}
			out = append(out, liq)
		}
		return rows.Err()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		if !recorderDayOverlapsWindow(dayKey, fromSec, toSec) {
			continue
		}
		if err := readDay(dayKey); err != nil {
			return nil, err
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

// RecorderStorageStats computes daily partition count, disk bytes, and row totals across recorder partitions.
func (s *Store) RecorderStorageStats(ctx context.Context) (partitions int, diskBytes, trades, snapshots, derivs, liqs int64) {
	keys, err := s.listRecorderPartitionKeysDesc()
	if err != nil {
		return 0, 0, 0, 0, 0, 0
	}
	partitions = len(keys)
	for _, dayKey := range keys {
		basePath := filepath.Join(s.dir, recorderFileName(dayKey))
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if st, err := os.Stat(basePath + suffix); err == nil {
				diskBytes += st.Size()
			}
		}
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			continue
		}
		var n1, n2, n3, n4 int64
		rdb := h.reader()
		_ = rdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM rec_trades`).Scan(&n1)
		_ = rdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM rec_book_snapshots`).Scan(&n2)
		_ = rdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM rec_derivatives`).Scan(&n3)
		_ = rdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM rec_liquidations`).Scan(&n4)
		s.releasePartitionDB(h)
		trades += n1
		snapshots += n2
		derivs += n3
		liqs += n4
	}
	return partitions, diskBytes, trades, snapshots, derivs, liqs
}

// PruneRecorderPartitions removes daily recorder SQLite partitions older than retentionDays
// and then deletes oldest remaining partitions until disk usage <= maxDiskBytes (when maxDiskBytes > 0).
func (s *Store) PruneRecorderPartitions(retentionDays int, maxDiskBytes int64) (int, error) {
	keys, err := s.listRecorderPartitionKeysDesc()
	if err != nil {
		return 0, err
	}
	// Work oldest -> newest so oldest partitions are deleted first.
	sort.Strings(keys)
	cutoff := s.now().UTC().AddDate(0, 0, -max(1, retentionDays)).Truncate(24 * time.Hour)

	removeDay := func(dayKey string) bool {
		var closeDBs []*sql.DB
		s.mu.Lock()
		if h, ok := s.recPartitions[dayKey]; ok {
			delete(s.recPartitions, dayKey)
			if h != nil {
				h.closing = true
				if h.refs <= 0 {
					closeDBs = h.takeDBsLocked()
				}
			}
		}
		s.mu.Unlock()
		for _, cdb := range closeDBs {
			_ = cdb.Close()
		}
		basePath := filepath.Join(s.dir, recorderFileName(dayKey))
		removed := false
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if err := os.Remove(basePath + suffix); err == nil && suffix == "" {
				removed = true
			}
		}
		return removed
	}

	pruned := 0
	remaining := make([]string, 0, len(keys))
	for _, dayKey := range keys {
		t, err := time.Parse("2006_01_02", dayKey)
		if err != nil {
			continue
		}
		if retentionDays > 0 && t.Before(cutoff) {
			if removeDay(dayKey) {
				pruned++
			}
			continue
		}
		remaining = append(remaining, dayKey)
	}

	if maxDiskBytes > 0 && len(remaining) > 1 {
		calcDisk := func(list []string) int64 {
			var total int64
			for _, dayKey := range list {
				basePath := filepath.Join(s.dir, recorderFileName(dayKey))
				for _, suffix := range []string{"", "-wal", "-shm"} {
					if st, err := os.Stat(basePath + suffix); err == nil {
						total += st.Size()
					}
				}
			}
			return total
		}
		for len(remaining) > 1 && calcDisk(remaining) > maxDiskBytes {
			oldest := remaining[0]
			remaining = remaining[1:]
			if removeDay(oldest) {
				pruned++
			}
		}
	}
	return pruned, nil
}

func (s *Store) recorderGaps(ctx context.Context) ([]RecordingGap, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, errors.New("marketdata store closed")
	}
	rows, err := s.metaReaderLocked().QueryContext(ctx, `SELECT venue,symbol,stream,reason,first_sec,last_sec FROM recorder_gaps ORDER BY last_sec DESC,venue,symbol,stream,reason LIMIT 128`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var gaps []RecordingGap
	for rows.Next() {
		var g RecordingGap
		if err := rows.Scan(&g.Venue, &g.Symbol, &g.Stream, &g.Reason, &g.First, &g.Last); err != nil {
			return nil, err
		}
		gaps = append(gaps, g)
	}
	return gaps, rows.Err()
}

func (s *Store) saveRecorderGaps(ctx context.Context, gaps []RecordingGap) error {
	if len(gaps) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return errors.New("marketdata store closed")
	}
	tx, err := s.metaDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, g := range gaps {
		_, err = tx.ExecContext(ctx, `INSERT INTO recorder_gaps VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(day,venue,symbol,stream,reason) DO UPDATE SET
 first_sec=min(first_sec,excluded.first_sec),last_sec=max(last_sec,excluded.last_sec)`, g.First/86400, g.Venue, g.Symbol, g.Stream, g.Reason, g.First, g.Last)
		if err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM recorder_gaps WHERE rowid IN
 (SELECT rowid FROM recorder_gaps ORDER BY last_sec DESC,rowid DESC LIMIT -1 OFFSET 2048)`); err != nil {
		return err
	}
	return tx.Commit()
}
