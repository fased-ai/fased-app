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
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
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
	price REAL NOT NULL,
	size REAL NOT NULL,
	notional_usd REAL NOT NULL,
	side TEXT NOT NULL,
	PRIMARY KEY (venue, symbol, ts_ms, trade_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_rec_trades_base_ts ON rec_trades (base, ts_ms DESC);

CREATE TABLE IF NOT EXISTS rec_book_snapshots (
	venue TEXT NOT NULL,
	symbol TEXT NOT NULL,
	ts_sec INTEGER NOT NULL,
	mid REAL NOT NULL,
	spread REAL NOT NULL,
	bids_blob BLOB NOT NULL,
	asks_blob BLOB NOT NULL,
	PRIMARY KEY (venue, symbol, ts_sec)
);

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

// InsertRecordedTrades writes a batch of trades into their UTC daily SQLite partitions.
func (s *Store) InsertRecordedTrades(ctx context.Context, trades []RecordedTrade) error {
	if len(trades) == 0 {
		return nil
	}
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
		stmt, err := tx.PrepareContext(ctx, `
INSERT OR REPLACE INTO rec_trades (venue, symbol, base, ts_ms, trade_id, price, size, notional_usd, side)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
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
			if _, err := stmt.ExecContext(ctx, tr.Venue, tr.Symbol, base, tr.TimeMs, tid, tr.Price, tr.Size, notional, tr.Side); err != nil {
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

// InsertRecordedBookSnapshot persists a compact packed-float64 L2 snapshot into its daily partition.
func (s *Store) InsertRecordedBookSnapshot(ctx context.Context, snap OrderBookSnapshot) error {
	return s.InsertRecordedBookSnapshots(ctx, []OrderBookSnapshot{snap})
}

// InsertRecordedBookSnapshots persists a batch of L2 snapshots grouped by UTC day in single SQLite transactions.
func (s *Store) InsertRecordedBookSnapshots(ctx context.Context, snaps []OrderBookSnapshot) error {
	if len(snaps) == 0 {
		return nil
	}
	type daySnap struct {
		snap  OrderBookSnapshot
		tsSec int64
	}
	grouped := make(map[string][]daySnap)
	for _, snap := range snaps {
		if snap.Time <= 0 || (len(snap.Bids) == 0 && len(snap.Asks) == 0) {
			continue
		}
		tsSec := snap.Time / 1000
		if tsSec <= 0 {
			tsSec = s.now().UTC().Unix()
		}
		dayKey := recorderDayKeyForUnixSec(tsSec)
		grouped[dayKey] = append(grouped[dayKey], daySnap{snap: snap, tsSec: tsSec})
	}
	writeDay := func(dayKey string, batch []daySnap) error {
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
		stmt, err := tx.PrepareContext(ctx, `
INSERT OR REPLACE INTO rec_book_snapshots (venue, symbol, ts_sec, mid, spread, bids_blob, asks_blob)
VALUES (?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, item := range batch {
			bidsBlob := encodeOrderBookLevelsBlob(item.snap.Bids, 32)
			asksBlob := encodeOrderBookLevelsBlob(item.snap.Asks, 32)
			if _, err := stmt.ExecContext(ctx,
				item.snap.Venue, item.snap.Symbol, item.tsSec, item.snap.MidPrice, item.snap.Spread, bidsBlob, asksBlob,
			); err != nil {
				return err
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
	readDay := func(dayKey string) {
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			return
		}
		defer s.releasePartitionDB(h)
		q := `SELECT ts_sec, mid, spread, bids_blob, asks_blob FROM rec_book_snapshots WHERE venue = ? AND symbol = ?`
		args := []any{venue, symbol}
		if fromSec > 0 {
			q += ` AND ts_sec >= ?`
			args = append(args, fromSec)
		}
		if toSec > 0 {
			q += ` AND ts_sec <= ?`
			args = append(args, toSec)
		}
		q += ` ORDER BY ts_sec DESC LIMIT ?`
		args = append(args, limit-len(out))
		rows, err := h.reader().QueryContext(ctx, q, args...)
		if err != nil {
			return
		}
		for rows.Next() {
			var tsSec int64
			var mid, spread float64
			var bidsBlob, asksBlob []byte
			if err := rows.Scan(&tsSec, &mid, &spread, &bidsBlob, &asksBlob); err != nil {
				continue
			}
			out = append(out, OrderBookSnapshot{
				Venue:    venue,
				Symbol:   symbol,
				Time:     tsSec * 1000,
				MidPrice: mid,
				Spread:   spread,
				Bids:     decodeOrderBookLevelsBlob(bidsBlob),
				Asks:     decodeOrderBookLevelsBlob(asksBlob),
			})
		}
		_ = rows.Close()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		if !recorderDayOverlapsWindow(dayKey, fromSec, toSec) {
			continue
		}
		readDay(dayKey)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

// QueryRecordedTrades returns recorded trades ordered chronologically.
func (s *Store) QueryRecordedTrades(ctx context.Context, venue, symbol, base string, fromMs, toMs int64, limit int) ([]RecordedTrade, error) {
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
	readDay := func(dayKey string) {
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			return
		}
		defer s.releasePartitionDB(h)
		q := `SELECT venue, symbol, base, ts_ms, trade_id, price, size, notional_usd, side FROM rec_trades WHERE 1=1`
		var args []any
		if venue != "" {
			q += ` AND venue = ?`
			args = append(args, venue)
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
		q += ` ORDER BY ts_ms DESC LIMIT ?`
		args = append(args, limit-len(out))
		rows, err := h.reader().QueryContext(ctx, q, args...)
		if err != nil {
			return
		}
		for rows.Next() {
			var tr RecordedTrade
			if err := rows.Scan(&tr.Venue, &tr.Symbol, &tr.Base, &tr.TimeMs, &tr.TradeID, &tr.Price, &tr.Size, &tr.NotionalUSD, &tr.Side); err == nil {
				out = append(out, tr)
			}
		}
		_ = rows.Close()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		if !recorderDayOverlapsWindow(dayKey, fromSec, toSec) {
			continue
		}
		readDay(dayKey)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TimeMs < out[j].TimeMs })
	return out, nil
}

// QueryRecordedDerivatives returns recorded funding & open interest snapshots chronologically.
func (s *Store) QueryRecordedDerivatives(ctx context.Context, venue, base string, fromSec, toSec int64, limit int) ([]DerivativeSnapshot, error) {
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
	readDay := func(dayKey string) {
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			return
		}
		defer s.releasePartitionDB(h)
		q := `SELECT venue, symbol, base, ts_sec, mark_price, index_price, funding_rate, next_funding_at, oi_usd, vol24h_usd, status FROM rec_derivatives WHERE 1=1`
		var args []any
		if venue != "" {
			q += ` AND venue = ?`
			args = append(args, venue)
		}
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
		q += ` ORDER BY ts_sec DESC LIMIT ?`
		args = append(args, limit-len(out))
		rows, err := h.reader().QueryContext(ctx, q, args...)
		if err != nil {
			return
		}
		for rows.Next() {
			var d DerivativeSnapshot
			if err := rows.Scan(&d.Venue, &d.Symbol, &d.Base, &d.Time, &d.MarkPrice, &d.IndexPrice, &d.FundingRate, &d.NextFundingAt, &d.OpenInterestUSD, &d.Volume24hUSD, &d.Status); err == nil {
				out = append(out, d)
			}
		}
		_ = rows.Close()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		if !recorderDayOverlapsWindow(dayKey, fromSec, toSec) {
			continue
		}
		readDay(dayKey)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, nil
}

// QueryRecordedLiquidations returns recorded forced liquidations chronologically.
func (s *Store) QueryRecordedLiquidations(ctx context.Context, venue, base string, fromMs, toMs int64, limit int) ([]LiquidationEvent, error) {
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
	readDay := func(dayKey string) {
		h, err := s.borrowRecorderPartitionDB(dayKey, false)
		if err != nil || h == nil {
			return
		}
		defer s.releasePartitionDB(h)
		q := `SELECT id, venue, symbol, base, ts_ms, side, price, size, notional_usd FROM rec_liquidations WHERE 1=1`
		var args []any
		if venue != "" {
			q += ` AND venue = ?`
			args = append(args, venue)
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
		q += ` ORDER BY ts_ms DESC LIMIT ?`
		args = append(args, limit-len(out))
		rows, err := h.reader().QueryContext(ctx, q, args...)
		if err != nil {
			return
		}
		for rows.Next() {
			var liq LiquidationEvent
			if err := rows.Scan(&liq.ID, &liq.Venue, &liq.Symbol, &liq.Base, &liq.Time, &liq.Side, &liq.Price, &liq.Size, &liq.NotionalUSD); err == nil {
				out = append(out, liq)
			}
		}
		_ = rows.Close()
	}
	for _, dayKey := range keys {
		if len(out) >= limit {
			break
		}
		if !recorderDayOverlapsWindow(dayKey, fromSec, toSec) {
			continue
		}
		readDay(dayKey)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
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
