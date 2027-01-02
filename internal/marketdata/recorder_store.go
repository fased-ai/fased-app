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

// A partial side changes the observed liquidity. Reject the whole side
// instead of dropping malformed levels or truncating a trailing pair.
func decodeOrderBookLevelsBlob(raw []byte, bids bool) []OrderBookLevel {
	n := len(raw) / 16
	if n == 0 || n > 64 || len(raw)%16 != 0 {
		return nil
	}
	out := make([]OrderBookLevel, 0, n)
	var running float64
	for i := 0; i < n; i++ {
		p := math.Float64frombits(binary.LittleEndian.Uint64(raw[i*16 : i*16+8]))
		sz := math.Float64frombits(binary.LittleEndian.Uint64(raw[i*16+8 : i*16+16]))
		running += sz
		if !isFinitePositive(p) || !isFinitePositive(sz) || !isFinitePositive(p*sz) || !isFinitePositive(running) {
			return nil
		}
		if i > 0 && ((bids && p >= out[i-1].Price) || (!bids && p <= out[i-1].Price)) {
			return nil
		}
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
CREATE TABLE IF NOT EXISTS recorder_session (
 id INTEGER PRIMARY KEY CHECK (id = 1), started INTEGER NOT NULL, config_json TEXT NOT NULL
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
	if strings.TrimSpace(raw) == "null" {
		return RecorderConfig{}, errors.New("missing recorder configuration")
	}
	cfg := DefaultRecorderConfig()
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DefaultRecorderConfig(), err
	}
	cfg.Enabled = enabledInt == 1
	cfg.UpdatedAt = updatedAt
	norm, nErr := NormalizeRecorderConfig(cfg)
	if nErr != nil {
		return DefaultRecorderConfig(), nErr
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

// Parse each partition once for window selection and row ownership.
// A late receipt may belong to the next day, but event time may not.
func recorderDayWindow(dayKey string, fromSec, toSec int64) (int64, bool) {
	day, err := time.Parse("2006_01_02", dayKey)
	if err != nil {
		return 0, false
	}
	start := day.Unix()
	return start, (fromSec <= 0 || fromSec < start+86400) && (toSec <= 0 || start <= toSec)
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
const hasReceipt = `SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='available_at_ms')`

// Upgrade on first write, keeping the unknown receipt of existing rows at zero.
// The table and statement come only from the three partition writers.
func prepareRecording(ctx context.Context, tx *sql.Tx, table, insert string) (*sql.Stmt, error) {
	var stamped bool
	if err := tx.QueryRowContext(ctx, hasReceipt, table).Scan(&stamped); err != nil {
		return nil, err
	}
	if !stamped {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN available_at_ms INTEGER NOT NULL DEFAULT 0"); err != nil {
			return nil, err
		}
	}
	return tx.PrepareContext(ctx, insert)
}

const hasSecondBooks = `SELECT EXISTS(SELECT 1 FROM pragma_table_info('rec_book_snapshots') WHERE name='ts_sec')`

func (s *Store) borrowRecorderPartitionDB(dayKey string, create bool) (*partitionHandle, error) {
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
	available_at_ms INTEGER NOT NULL DEFAULT 0,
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
	notional_usd REAL NOT NULL,
	available_at_ms INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_rec_liq_base_ts ON rec_liquidations (base, ts_ms DESC);
`
	return s.borrowPartition(dayKey, create, true, ddl)
}

type recorderFiles struct {
	keys  []string // main databases only, oldest first
	sizes map[string]int64
	total int64
}

type recorderScan uint8

const (
	recorderKeys      recorderScan = iota // replay
	recorderTotal                         // writer admission
	recorderStatus                        // status
	recorderInventory                     // pruning
)

// Always read current sizes for admission. Only pruning needs a size map,
// and only replay, status and pruning need an ordered partition list.
func (s *Store) scanRecorderFiles(mode recorderScan) (recorderFiles, error) {
	s.partitionIO.RLock()
	defer s.partitionIO.RUnlock()
	var files recorderFiles
	dir, err := os.Open(s.dir)
	if err != nil {
		return files, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return files, err
	}
	if mode == recorderInventory {
		files.sizes = make(map[string]int64)
	}
	for _, e := range entries {
		name, ok := strings.CutPrefix(e.Name(), "recorder_")
		if !ok {
			continue
		}
		key, suffix, ok := strings.Cut(name, ".sqlite")
		if !ok || (suffix != "" && (mode == recorderKeys || suffix != "-wal" && suffix != "-shm" && suffix != "-journal")) {
			continue
		}
		if _, err := time.Parse("2006_01_02", key); err != nil {
			continue
		}
		if mode != recorderKeys {
			size, regular, err := recorderFileStat(dir, e)
			if os.IsNotExist(err) {
				continue // SQLite closed a sidecar during the scan.
			}
			if err != nil {
				return files, err
			}
			if !regular {
				return files, fmt.Errorf("unexpected recorder file type: %s", e.Name())
			}
			files.total += size
			// Partition cleanup only removes main, WAL and SHM files.
			if mode == recorderInventory && suffix != "-journal" {
				files.sizes[key] += size
			}
		}
		if mode != recorderTotal && suffix == "" && !e.IsDir() {
			files.keys = append(files.keys, key)
		}
	}
	slices.Sort(files.keys)
	return files, nil
}

func (s *Store) listRecorderPartitionKeysDesc() ([]string, error) {
	files, err := s.scanRecorderFiles(recorderKeys)
	slices.Reverse(files.keys)
	return files.keys, err
}

// Keep one directory snapshot for both the data read and its coverage check.
// A row limit can stop the reader before it reaches a missing day.
type recorderDays []string
type recorderDaysKey struct{ store *Store }

func (s *Store) recorderReadDays(ctx context.Context) (recorderDays, error) {
	if days, ok := ctx.Value(recorderDaysKey{s}).(recorderDays); ok {
		return days, nil
	}
	return s.listRecorderPartitionKeysDesc()
}

// Coverage concerns elapsed time [from,to). A midnight cutoff alone does
// not require the following partition. Keys are unique UTC days, newest first.
func (days recorderDays) missing(from, to int64) bool {
	if to <= from || from/86400 == to/86400 {
		return false
	}
	newest, oldest := recorderDayKeyForUnixSec(to-1), recorderDayKeyForUnixSec(from)
	desc := func(a, b string) int { return strings.Compare(b, a) }
	first, hasEnd := slices.BinarySearchFunc(days, newest, desc)
	last, hasStart := slices.BinarySearchFunc(days, oldest, desc)
	return !hasEnd || !hasStart || int64(last-first) != (to-1)/86400-from/86400
}

// A copied partition can have the right filename but the wrong contents.
// Probe one timestamp per stream on first replay per handle. This detects a
// substituted day without scanning every tick or assuming all streams traded.
func (s *Store) borrowReplayDay(ctx context.Context, key string) (*partitionHandle, error) {
	h, err := s.borrowRecorderPartitionDB(key, false)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, errors.New("recorder partition disappeared during replay")
	}
	if !h.replayChecked.Load() {
		if err := checkReplayDay(ctx, h.reader(), key); err != nil {
			s.releasePartitionDB(h)
			return nil, err
		}
		h.replayChecked.Store(true)
	}
	return h, nil
}

func checkReplayDay(ctx context.Context, db *sql.DB, key string) error {
	var legacy bool
	if err := db.QueryRowContext(ctx, hasSecondBooks).Scan(&legacy); err != nil {
		return err
	}
	bookTime := "ts_ms/1000"
	if legacy {
		bookTime = "ts_sec"
	}
	var stamps [4]sql.NullInt64
	if err := db.QueryRowContext(ctx, `SELECT
	(SELECT ts_ms/1000 FROM rec_trades LIMIT 1),
	(SELECT `+bookTime+` FROM rec_book_snapshots LIMIT 1),
	(SELECT ts_sec FROM rec_derivatives LIMIT 1),
	(SELECT ts_ms/1000 FROM rec_liquidations LIMIT 1)`).Scan(&stamps[0], &stamps[1], &stamps[2], &stamps[3]); err != nil {
		return err
	}
	found := false
	for _, ts := range stamps {
		if ts.Valid {
			if recorderDayKeyForUnixSec(ts.Int64) != key {
				return fmt.Errorf("recorder partition date mismatch: %s", key)
			}
			found = true
		}
	}
	if !found {
		return fmt.Errorf("empty recorder partition: %s", key)
	}
	return nil
}

func (s *Store) recordedTradeID(tr RecordedTrade) string {
	tid := strings.TrimSpace(tr.TradeID)
	if tid == "" || tid == "0" {
		tid = fmt.Sprintf("%d:%d", tr.TimeMs, s.recIDSeq.Add(1))
	}
	return tid
}

func (s *Store) recordedLiquidationID(liq LiquidationEvent) string {
	id := strings.TrimSpace(liq.ID)
	if id == "" {
		id = fmt.Sprintf("%s:%s:%d:%s:%d", liq.Venue, liq.Symbol, liq.Time, liq.Side, s.recIDSeq.Add(1))
	}
	return id
}

func (s *Store) commitRecording(ctx context.Context, tx *sql.Tx, conflicts gapSet) error {
	// Persist the warning before the independent rows become visible.
	// On failure roll back the partition and let the recorder retry.
	if len(conflicts) > 0 {
		if err := s.saveRecorderGaps(ctx, conflicts.list(-1)); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

var errConflictingTrade = errors.New("conflicting recorded trade")

// InsertRecordedTrades writes a batch of trades into their UTC daily SQLite partitions.
func (s *Store) InsertRecordedTrades(ctx context.Context, trades []RecordedTrade) error {
	if len(trades) == 0 {
		return nil
	}
	var conflict error
	var invalid gapSet
	grouped := make(map[string][]RecordedTrade)
	for _, tr := range trades {
		if tr.TimeMs <= 0 || !isFiniteFloat(tr.Price) || tr.Price <= 0 || !isFiniteFloat(tr.Size) || tr.Size <= 0 {
			if invalid == nil {
				invalid = make(gapSet)
			}
			invalid.add(tradeGap(tr, "invalid recorded trade", s.now().Unix()))
			continue
		}
		dayKey := recorderDayKeyForUnixSec(tr.TimeMs / 1000)
		grouped[dayKey] = append(grouped[dayKey], tr)
	}
	if len(invalid) > 0 {
		if err := s.saveRecorderGaps(ctx, invalid.list(-1)); err != nil {
			return err
		}
	}
	writeDay := func(dayKey string, batch []RecordedTrade) error {
		var conflicts gapSet
		h, err := s.borrowRecorderPartitionDB(dayKey, true)
		if err != nil {
			return err
		}
		defer s.releasePartitionDB(h)
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		stmt, err := prepareRecording(ctx, tx, "rec_trades", `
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
			tid := s.recordedTradeID(tr)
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
						if conflicts == nil {
							conflicts = make(gapSet)
						}
						conflicts.add(tradeGap(tr, conflict.Error(), s.now().Unix()))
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
		return s.commitRecording(ctx, tx, conflicts)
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

func (b OrderBookSnapshot) recorderSource() bool {
	return b.Source == "" || b.Source == b.Venue || (b.Fixture && b.Source == "fixture")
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
			// A delayed observation cannot be visible before this recorder received it.
			snap.AvailableAtMs = s.now().UnixMilli()
		}
		if snap.AvailableAtMs < snap.Time || !snap.recorderSource() {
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
		stmt, err := prepareRecording(ctx, tx, "rec_derivatives", `
INSERT OR REPLACE INTO rec_derivatives
  (venue, symbol, base, ts_sec, mark_price, index_price, funding_rate, next_funding_at, oi_usd, vol24h_usd, status, available_at_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		for _, d := range batch {
			if d.AvailableAtMs == 0 {
				d.AvailableAtMs = s.now().UnixMilli()
			}
			if _, err := stmt.ExecContext(ctx, d.Venue, d.Symbol, NormalizeBaseAsset(firstNonEmptyStr(d.Base, d.Symbol)), d.Time, d.MarkPrice, d.IndexPrice, d.FundingRate, d.NextFundingAt, d.OpenInterestUSD, d.Volume24hUSD, firstNonEmptyStr(d.Status, "ok"), d.AvailableAtMs); err != nil {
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

var errConflictingLiquidation = errors.New("conflicting recorded liquidation")

// InsertRecordedLiquidations persists forced liquidation prints into their daily partitions.
func (s *Store) InsertRecordedLiquidations(ctx context.Context, items []LiquidationEvent) error {
	if len(items) == 0 {
		return nil
	}
	var conflict error
	grouped := make(map[string][]LiquidationEvent)
	for _, liq := range items {
		if liq.Time <= 0 || liq.Price <= 0 || liq.Size <= 0 {
			continue
		}
		dayKey := recorderDayKeyForUnixSec(liq.Time / 1000)
		grouped[dayKey] = append(grouped[dayKey], liq)
	}
	writeDay := func(dayKey string, batch []LiquidationEvent) error {
		var conflicts gapSet
		h, err := s.borrowRecorderPartitionDB(dayKey, true)
		if err != nil {
			return err
		}
		defer s.releasePartitionDB(h)
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		stmt, err := prepareRecording(ctx, tx, "rec_liquidations", `
INSERT INTO rec_liquidations (id, venue, symbol, base, ts_ms, side, price, size, notional_usd, available_at_ms)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		for _, liq := range batch {
			if liq.AvailableAtMs == 0 {
				liq.AvailableAtMs = s.now().UnixMilli()
			}
			notional := liq.NotionalUSD
			if notional <= 0 {
				notional = liq.Price * liq.Size
			}
			id := s.recordedLiquidationID(liq)
			base := NormalizeBaseAsset(firstNonEmptyStr(liq.Base, liq.Symbol))
			result, err := stmt.ExecContext(ctx, id, liq.Venue, liq.Symbol, base, liq.Time, liq.Side, liq.Price, liq.Size, notional, liq.AvailableAtMs)
			if err == nil {
				var n int64
				if n, err = result.RowsAffected(); err == nil && n == 0 {
					var match bool
					err = tx.QueryRowContext(ctx, `SELECT venue=? AND symbol=? AND base=? AND ts_ms=? AND side=? AND price=? AND size=? AND notional_usd=? FROM rec_liquidations WHERE id=?`, liq.Venue, liq.Symbol, base, liq.Time, liq.Side, liq.Price, liq.Size, notional, id).Scan(&match)
					if err == nil && !match {
						conflict = errConflictingLiquidation
						if conflicts == nil {
							conflicts = make(gapSet)
						}
						conflicts.add(liquidationGap(liq, conflict.Error(), s.now().Unix()))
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
		return s.commitRecording(ctx, tx, conflicts)
	}
	for dayKey, batch := range grouped {
		if err := writeDay(dayKey, batch); err != nil {
			return err
		}
	}
	return conflict
}

// QueryRecordedBookSnapshots returns decoded L2 snapshots ordered chronologically.
func (s *Store) QueryRecordedBookSnapshots(ctx context.Context, venue, symbol string, fromSec, toSec int64, limit int) ([]OrderBookSnapshot, error) {
	if limit <= 0 {
		limit = 180
	} else if limit > 600 {
		limit = 600
	}
	keys, err := s.recorderReadDays(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]OrderBookSnapshot, 0, min(limit, 64))
	readDay := func(dayKey string, start int64) error {
		h, err := s.borrowReplayDay(ctx, dayKey)
		if err != nil {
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
			if sec := snap.Time / 1000; sec < start || sec >= start+86400 {
				return fmt.Errorf("recorder partition date mismatch: %s", dayKey)
			}
			if !snap.recorderSource() {
				return errors.New("recorded depth source mismatch")
			}
			if snap.AvailableAtMs < snap.Time || !isFinitePositive(snap.MidPrice) || !isFiniteNonNeg(snap.Spread) {
				return errors.New("invalid recorded depth metadata")
			}
			// Legacy second buckets may contain only metadata. Keep those
			// available for raw inspection, including after schema migration.
			if snap.Quality != "legacy-seconds" || len(bids) != 0 || len(asks) != 0 {
				snap.Bids = decodeOrderBookLevelsBlob(bids, true)
				snap.Asks = decodeOrderBookLevelsBlob(asks, false)
				if len(snap.Bids) == 0 || len(snap.Asks) == 0 || snap.Bids[0].Price >= snap.Asks[0].Price {
					return errors.New("invalid recorded depth levels")
				}
			}
			out = append(out, snap)
		}
		return rows.Err()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		start, overlaps := recorderDayWindow(dayKey, fromSec, toSec)
		if !overlaps {
			continue
		}
		if err := readDay(dayKey, start); err != nil {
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
func (v recordedVenues) where(symbol, base string) (string, []any) {
	var filter string
	var args []any
	if v != nil {
		if len(v) == 0 {
			return " AND 0", nil
		}
		filter = " AND venue IN (?" + strings.Repeat(",?", len(v)-1) + ")"
		args = make([]any, 0, len(v)+2)
		for _, venue := range v {
			args = append(args, venue)
		}
	}
	if symbol != "" {
		filter += " AND symbol = ?"
		args = append(args, symbol)
	}
	if base != "" {
		filter += " AND base = ?"
		args = append(args, NormalizeBaseAsset(base))
	}
	return filter, args
}

// readRecordedRows applies the replay clock before LIMIT across all daily
// partitions. SQL identifiers are internal constants. Request values are bound.
func readRecordedRows[T any](ctx context.Context, s *Store, venues recordedVenues, symbol, base string, from, to, decisionMs int64, limit int, table, columns, tieBreak string, scan func(*sql.Rows, *T) (eventSec int64, err error)) ([]T, error) {
	keys, err := s.recorderReadDays(ctx)
	if err != nil {
		return nil, err
	}
	fromSec, toSec := from, to
	stamp, eventMs := "ts_sec", "ts_sec*1000"
	if table != "rec_derivatives" {
		stamp, eventMs = "ts_ms", "ts_ms"
		fromSec, toSec = from/1000, to/1000
		if to%1000 > 0 {
			toSec++
		}
	}
	filter, args := venues.where(symbol, base)
	if decisionMs > 0 {
		filter += " AND available_at_ms >= " + eventMs + " AND available_at_ms <= ?"
		args = append(args, decisionMs)
	}
	if from > 0 {
		filter += " AND " + stamp + " >= ?"
		args = append(args, from)
	}
	if to > 0 {
		filter += " AND " + stamp + " <= ?"
		args = append(args, to)
	}
	filter += " ORDER BY " + stamp + " DESC,venue DESC,symbol DESC" + tieBreak + " LIMIT ?"

	out := make([]T, 0, min(limit, 128))
	readDay := func(dayKey string, start int64) error {
		h, err := s.borrowReplayDay(ctx, dayKey)
		if err != nil {
			return err
		}
		defer s.releasePartitionDB(h)
		db := h.reader()
		var stamped bool
		if err := db.QueryRowContext(ctx, hasReceipt, table).Scan(&stamped); err != nil {
			return err
		}
		// Raw inspection can read old partitions. Never guess a receipt in replay.
		receipt := "0"
		if stamped {
			receipt = "available_at_ms"
		} else if decisionMs > 0 {
			return nil
		}
		q := "SELECT " + columns + ", " + receipt + " FROM " + table + " WHERE 1=1" + filter
		rows, err := db.QueryContext(ctx, q, append(args, limit-len(out))...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var item T
			sec, err := scan(rows, &item)
			if err != nil {
				return err
			}
			if sec < start || sec >= start+86400 {
				return fmt.Errorf("recorder partition date mismatch: %s", dayKey)
			}
			out = append(out, item)
		}
		return rows.Err()
	}
	for _, key := range keys {
		if len(out) >= limit {
			break
		}
		if start, overlaps := recorderDayWindow(key, fromSec, toSec); overlaps {
			if err := readDay(key, start); err != nil {
				return nil, err
			}
		}
	}
	// Days and all SQL tie breakers are newest first. Reverse once for replay.
	slices.Reverse(out)
	return out, nil
}

// QueryRecordedTrades returns recorded trades ordered chronologically.
const maxTapeRows = 20000

func (s *Store) QueryRecordedTrades(ctx context.Context, venue, symbol, base string, fromMs, toMs int64, limit int) ([]RecordedTrade, error) {
	return s.queryRecordedTrades(ctx, singleVenue(venue), symbol, base, fromMs, toMs, 0, min(limit, maxTapeRows))
}

func (s *Store) queryRecordedTrades(ctx context.Context, venues recordedVenues, symbol, base string, fromMs, toMs, decisionMs int64, limit int) ([]RecordedTrade, error) {
	if limit <= 0 {
		limit = 500
	} else if limit > maxTapeRows+1 {
		limit = maxTapeRows + 1
	}
	return readRecordedRows(ctx, s, venues, symbol, base, fromMs, toMs, decisionMs, limit,
		"rec_trades", "venue, symbol, base, ts_ms, trade_id, price, size, notional_usd, side", ",trade_id DESC",
		func(rows *sql.Rows, tr *RecordedTrade) (int64, error) {
			if err := rows.Scan(&tr.Venue, &tr.Symbol, &tr.Base, &tr.TimeMs, &tr.TradeID, &tr.Price, &tr.Size, &tr.NotionalUSD, &tr.Side, &tr.AvailableAtMs); err != nil {
				return 0, err
			}
			// Raw inspection retains damaged rows. Replay must never pass them
			// to a transform that discards invalid ticks and estimates a bar.
			if decisionMs > 0 && (!isFinitePositive(tr.Price) || !isFinitePositive(tr.Size) || !isFinitePositive(tr.NotionalUSD) || strings.TrimSpace(tr.TradeID) == "" || tr.TradeID == "0") {
				return 0, errors.New("invalid recorded trade in replay")
			}
			return tr.TimeMs / 1000, nil
		})
}

// QueryRecordedDerivatives returns recorded funding & open interest snapshots chronologically.
func (s *Store) QueryRecordedDerivatives(ctx context.Context, venue, base string, fromSec, toSec int64, limit int) ([]DerivativeSnapshot, error) {
	return s.queryRecordedDerivatives(ctx, singleVenue(venue), "", base, fromSec, toSec, 0, limit)
}

func (s *Store) queryRecordedDerivatives(ctx context.Context, venues recordedVenues, symbol, base string, fromSec, toSec, decisionMs int64, limit int) ([]DerivativeSnapshot, error) {
	if limit <= 0 {
		limit = 500
	} else if limit > 5000 {
		limit = 5000
	}
	return readRecordedRows(ctx, s, venues, symbol, base, fromSec, toSec, decisionMs, limit,
		"rec_derivatives", "venue, symbol, base, ts_sec, mark_price, index_price, funding_rate, next_funding_at, oi_usd, vol24h_usd, status", "",
		func(rows *sql.Rows, d *DerivativeSnapshot) (int64, error) {
			err := rows.Scan(&d.Venue, &d.Symbol, &d.Base, &d.Time, &d.MarkPrice, &d.IndexPrice, &d.FundingRate, &d.NextFundingAt, &d.OpenInterestUSD, &d.Volume24hUSD, &d.Status, &d.AvailableAtMs)
			return d.Time, err
		})
}

// QueryRecordedLiquidations returns recorded forced liquidations chronologically.
func (s *Store) QueryRecordedLiquidations(ctx context.Context, venue, base string, fromMs, toMs int64, limit int) ([]LiquidationEvent, error) {
	return s.queryRecordedLiquidations(ctx, singleVenue(venue), "", base, fromMs, toMs, 0, limit)
}

func (s *Store) queryRecordedLiquidations(ctx context.Context, venues recordedVenues, symbol, base string, fromMs, toMs, decisionMs int64, limit int) ([]LiquidationEvent, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	return readRecordedRows(ctx, s, venues, symbol, base, fromMs, toMs, decisionMs, limit,
		"rec_liquidations", "id, venue, symbol, base, ts_ms, side, price, size, notional_usd", ",id DESC",
		func(rows *sql.Rows, liq *LiquidationEvent) (int64, error) {
			err := rows.Scan(&liq.ID, &liq.Venue, &liq.Symbol, &liq.Base, &liq.Time, &liq.Side, &liq.Price, &liq.Size, &liq.NotionalUSD, &liq.AvailableAtMs)
			return liq.Time / 1000, err
		})
}

// RecorderStorageStats computes daily partition count, disk bytes, and row totals across recorder partitions.
func (s *Store) RecorderStorageStats(ctx context.Context) (partitions int, diskBytes, trades, snapshots, derivs, liqs int64) {
	st, _ := s.recorderStorageStats(ctx)
	return st.PartitionsCount, st.DiskUsageBytes, st.TotalTrades, st.TotalSnapshots, st.TotalDerivatives, st.TotalLiquidations
}

// The service needs to distinguish unavailable counters from empty history.
func (s *Store) recorderStorageStats(ctx context.Context) (RecorderStatus, error) {
	var st RecorderStatus
	if err := ctx.Err(); err != nil {
		return st, err
	}
	files, err := s.scanRecorderFiles(recorderStatus)
	if err != nil {
		return st, err
	}
	st.PartitionsCount, st.DiskUsageBytes = len(files.keys), files.total
	for _, dayKey := range files.keys {
		if err := ctx.Err(); err != nil {
			return st, err
		}
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil {
			return st, err
		}
		if h == nil {
			return st, errors.New("recorder partition disappeared during status read")
		}
		var trades, books, derivs, liqs int64
		// Read all counters from one SQLite snapshot of this partition.
		err = h.reader().QueryRowContext(ctx, `
SELECT (SELECT COUNT(*) FROM rec_trades),
       (SELECT COUNT(*) FROM rec_book_snapshots),
       (SELECT COUNT(*) FROM rec_derivatives),
       (SELECT COUNT(*) FROM rec_liquidations)`).Scan(&trades, &books, &derivs, &liqs)
		s.releasePartitionDB(h)
		if err != nil {
			return st, err
		}
		st.TotalTrades += trades
		st.TotalSnapshots += books
		st.TotalDerivatives += derivs
		st.TotalLiquidations += liqs
	}
	return st, nil
}

// pruneRecorderPartitions removes daily recorder SQLite partitions older than retentionDays
// and then deletes oldest remaining partitions until disk usage <= maxDiskBytes (when maxDiskBytes > 0).
func (s *Store) pruneRecorderPartitions(ctx context.Context, retentionDays int, maxDiskBytes int64) (int, error) {
	files, err := s.scanRecorderFiles(recorderInventory)
	if err != nil {
		return 0, err
	}
	cutoff := s.now().UTC().AddDate(0, 0, -max(1, retentionDays)).Truncate(24 * time.Hour)

	pruned := 0
	removeDay := func(key string) error {
		s.partitionIO.Lock()
		defer s.partitionIO.Unlock()
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		removed, err := s.removePartitionLocked(s.recPartitions, key, recorderFileName(key))
		if removed {
			pruned++
			files.total -= files.sizes[key]
		}
		return err
	}
	remaining := files.keys[:0]
	for _, key := range files.keys {
		if err := ctx.Err(); err != nil {
			return pruned, err
		}
		day, err := time.Parse("2006_01_02", key)
		if err != nil {
			continue
		}
		if retentionDays > 0 && day.Before(cutoff) {
			if err := removeDay(key); err != nil {
				return pruned, err
			}
		} else if maxDiskBytes > 0 {
			remaining = append(remaining, key)
		}
	}
	for i, key := range remaining {
		if files.total <= maxDiskBytes || i == len(remaining)-1 {
			break
		}
		if err := removeDay(key); err != nil {
			return pruned, err
		}
	}
	return pruned, nil
}

func (s *Store) recorderGaps(ctx context.Context, limit int) ([]RecordingGap, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, errors.New("marketdata store closed")
	}
	return readRecorderGaps(ctx, s.metaReaderLocked(), limit)
}

func readRecorderGaps(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, limit int) ([]RecordingGap, error) {
	rows, err := db.QueryContext(ctx, `SELECT day,venue,symbol,stream,reason,first_sec,last_sec FROM recorder_gaps ORDER BY last_sec DESC,venue,symbol,stream,reason LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var gaps []RecordingGap
	for rows.Next() {
		var g RecordingGap
		var day int64
		if err := rows.Scan(&day, &g.Venue, &g.Symbol, &g.Stream, &g.Reason, &g.First, &g.Last); err != nil {
			return nil, err
		}
		if !validRecorderGap(day, g) {
			return nil, errors.New("invalid recorder gap metadata")
		}
		gaps = append(gaps, g)
	}
	return gaps, rows.Err()
}

// Recorder partitions use four-digit UTC years. Reject millisecond values
// accidentally persisted in second fields without assuming a monotonic clock.
const maxRecorderSecond = 253402300799 // 9999-12-31T23:59:59Z

// Empty identity is deliberate for feed-wide losses and cross-venue
// captures. Never turn one missing component into a broader wildcard.
func validRecorderGap(day int64, g RecordingGap) bool {
	if g.First <= 0 || g.Last < g.First || g.Last > maxRecorderSecond || day != g.First/86400 || strings.TrimSpace(g.Reason) == "" {
		return false
	}
	global := g.Venue == "" && g.Symbol == ""
	switch g.Stream {
	case "trade", "depth":
		if g.Reason == "recorder interrupted" && global {
			return false
		}
	case "derivatives", "liquidation", "feed":
	default:
		return false
	}
	if global {
		return true
	}
	v, ve := NormalizeVenue(g.Venue)
	sym, se := NormalizeSymbol(g.Symbol)
	return ve == nil && se == nil && v == g.Venue && sym == g.Symbol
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
	if err := writeRecorderGaps(ctx, tx, gaps); err != nil {
		return err
	}
	return tx.Commit()
}

// SQLite RAISE(IGNORE) can report success without persisting evidence.
// Check the direct row count inside the transaction before consuming a marker.
func requireRecorderEvidence(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("recorder evidence write affected %d rows, expected 1", n)
	}
	return nil
}

func writeRecorderGaps(ctx context.Context, tx *sql.Tx, gaps []RecordingGap) error {
	save := func(g RecordingGap) error {
		return requireRecorderEvidence(tx.ExecContext(ctx, `INSERT INTO recorder_gaps VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(day,venue,symbol,stream,reason) DO UPDATE SET
 first_sec=min(first_sec,excluded.first_sec),last_sec=max(last_sec,excluded.last_sec)`, g.First/86400, g.Venue, g.Symbol, g.Stream, g.Reason, g.First, g.Last))
	}
	for _, g := range gaps {
		if err := save(g); err != nil {
			return err
		}
	}
	// A partition can outlive the detailed evidence budget. Keep a
	// conservative interval per stream for the displaced rows in the same
	// transaction. Avoid sorting at all while below the cap.
	const capacity = 2048
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM recorder_gaps").Scan(&count); err != nil || count <= capacity {
		return err
	}
	const streams = 5 // trade, depth, derivatives, liquidation, feed
	rows, err := tx.QueryContext(ctx, `DELETE FROM recorder_gaps WHERE rowid IN
 (SELECT rowid FROM recorder_gaps ORDER BY last_sec DESC,rowid DESC LIMIT -1 OFFSET ?)
 RETURNING day,venue,symbol,stream,reason,first_sec,last_sec`, capacity-streams)
	if err != nil {
		return err
	}
	defer rows.Close()
	merged := make(map[string]RecordingGap)
	for rows.Next() {
		var day int64
		var g RecordingGap
		if err := rows.Scan(&day, &g.Venue, &g.Symbol, &g.Stream, &g.Reason, &g.First, &g.Last); err != nil {
			return err
		}
		if !validRecorderGap(day, g) {
			return errors.New("invalid recorder gap metadata")
		}
		if prev, ok := merged[g.Stream]; ok {
			g.First, g.Last = min(prev.First, g.First), max(prev.Last, g.Last)
			if prev.Venue != g.Venue || prev.Symbol != g.Symbol {
				g.Venue, g.Symbol = "", ""
			}
		}
		g.Reason = "compacted recording gaps"
		merged[g.Stream] = g
		count--
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count+len(merged) > capacity {
		return errors.New("recorder gap compaction incomplete")
	}
	for _, g := range merged {
		if err := save(g); err != nil {
			return err
		}
	}
	return nil
}

// The service owns a single recorder. Preserve the actual worker configuration
// since a settings change may commit before the previous worker finishes.
// Consume an interrupted session and its evidence atomically, even when the
// saved settings now disable recording. No per-event metadata writes.
func (s *Store) beginRecorderSession(cfg *RecorderConfig, now int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx, err := s.metaDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var started int64
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT started,config_json FROM recorder_session WHERE id=1`).Scan(&started, &raw)
	if err == nil {
		var prev RecorderConfig
		if err := json.Unmarshal([]byte(raw), &prev); err != nil {
			return err
		}
		// This private marker is written by json.Marshal. Missing or duplicate
		// fields must not silently change the opted-in streams or targets.
		encoded, err := json.Marshal(prev)
		norm, nErr := NormalizeRecorderConfig(prev)
		if err != nil || string(encoded) != raw || nErr != nil || !prev.active() || !slices.Equal(norm.Symbols, prev.Symbols) ||
			started <= 0 || started > maxRecorderSecond {
			return errors.New("invalid recorder session metadata")
		}
		// A merging upsert could otherwise mask a damaged interval.
		if _, err := readRecorderGaps(ctx, tx, -1); err != nil {
			return err
		}
		// The exact crash time is unknown. Include the live freshness
		// window for provider timestamps preceding local subscription.
		var gaps []RecordingGap
		add := func(venue, symbol, stream string) {
			gaps = append(gaps, RecordingGap{Venue: venue, Symbol: symbol, Stream: stream, Reason: "recorder interrupted", First: max(1, min(started, now)-int64(defaultWSFreshnessWindow/time.Second)), Last: max(started, now)})
		}
		for _, target := range prev.Symbols {
			if prev.RecordTrades {
				add(target.Venue, target.Symbol, "trade")
			}
			if prev.RecordOrderbook {
				add(target.Venue, target.Symbol, "depth")
			}
		}
		// Composite and liquidation captures fan out across venues.
		if prev.RecordDerivatives {
			add("", "", "derivatives")
		}
		if prev.RecordLiquidations {
			add("", "", "liquidation")
		}
		if err := writeRecorderGaps(ctx, tx, gaps); err != nil {
			return err
		}
		if err := requireRecorderEvidence(tx.ExecContext(ctx, `DELETE FROM recorder_session WHERE id=1`)); err != nil {
			return err
		}
	} else if err != sql.ErrNoRows {
		return err
	}
	if cfg != nil {
		data, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		if err := requireRecorderEvidence(tx.ExecContext(ctx, `INSERT INTO recorder_session VALUES(1,?,?)`, now, string(data))); err != nil {
			return err
		}
	}
	return tx.Commit()
}
