package marketdata

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// StoredSeriesSummary describes one cached (venue, symbol, interval) candle series in SQLite.
type StoredSeriesSummary struct {
	Venue     string `json:"venue"`
	Symbol    string `json:"symbol"`
	Interval  string `json:"interval"`
	BarCount  int    `json:"barCount"`
	FirstTime int64  `json:"firstTime"`
	LastTime  int64  `json:"lastTime"`
	IsCustom  bool   `json:"isCustom,omitempty"`
}

// VenueStorageSummary aggregates local SQLite historical storage metrics for one exchange/venue.
type VenueStorageSummary struct {
	Venue             string `json:"venue"`
	SymbolCount       int    `json:"symbolCount"`
	SeriesCount       int    `json:"seriesCount"`
	TotalBars         int64  `json:"totalBars"`
	FirstTime         int64  `json:"firstTime,omitempty"`
	LastTime          int64  `json:"lastTime,omitempty"`
	DiskBytesEstimate int64  `json:"diskBytesEstimate"`
}

// StorageInventory reports local SQLite historical candle coverage grouped by exchange.
type StorageInventory struct {
	TotalDiskBytes int64                 `json:"totalDiskBytes"`
	PartitionCount int                   `json:"partitionCount"`
	TotalBars      int64                 `json:"totalBars"`
	TotalSeries    int                   `json:"totalSeries"`
	ByVenue        []VenueStorageSummary `json:"byVenue"`
	Series         []StoredSeriesSummary `json:"series"`
	UpdatedAt      int64                 `json:"updatedAt"`
}

// GapWindow represents a single missing candle time range in local SQLite storage.
type GapWindow struct {
	StartSec    int64  `json:"startSec"`
	EndSec      int64  `json:"endSec"`
	MissingBars int    `json:"missingBars"`
	Kind        string `json:"kind"` // interior | tail
}

// SeriesGapReport summarizes missing bars detected for one (venue, symbol, interval) series.
type SeriesGapReport struct {
	Venue       string      `json:"venue"`
	Symbol      string      `json:"symbol"`
	Interval    string      `json:"interval"`
	BarCount    int         `json:"barCount"`
	FirstTime   int64       `json:"firstTime"`
	LastTime    int64       `json:"lastTime"`
	MissingBars int         `json:"missingBars"`
	Gaps        []GapWindow `json:"gaps"`
}

// GapScanRequest filters which stored series are scanned for missing candles.
type GapScanRequest struct {
	Venue     string `json:"venue,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	Interval  string `json:"interval,omitempty"`
	MaxSeries int    `json:"maxSeries,omitempty"`
}

// GapScanResult returns all series with detected missing candle windows.
type GapScanResult struct {
	ScannedSeries int               `json:"scannedSeries"`
	SeriesWithGap int               `json:"seriesWithGap"`
	TotalGaps     int               `json:"totalGaps"`
	TotalMissing  int               `json:"totalMissingBars"`
	Reports       []SeriesGapReport `json:"reports"`
	ScannedAt     int64             `json:"scannedAt"`
}

// GapRepairRequest configures non-destructive range backfill of detected candle gaps.
type GapRepairRequest struct {
	Venue     string `json:"venue,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	Interval  string `json:"interval,omitempty"`
	MaxSeries int    `json:"maxSeries,omitempty"`
	MaxGaps   int    `json:"maxGaps,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
}

// GapRepairResult summarizes a completed non-destructive gap recovery pass.
type GapRepairResult struct {
	ScannedSeries  int      `json:"scannedSeries"`
	RepairedSeries int      `json:"repairedSeries"`
	GapsFound      int      `json:"gapsFound"`
	GapsFilled     int      `json:"gapsFilled"`
	BarsInserted   int      `json:"barsInserted"`
	Errors         []string `json:"errors,omitempty"`
}

// InsertMissingCandles writes candles into their UTC monthly partitions using INSERT OR IGNORE
// so existing historical or user-uploaded bars are strictly preserved intact.
func (s *Store) InsertMissingCandles(ctx context.Context, venue, symbol, interval string, candles []Candle) (int, error) {
	return s.insertCandles(ctx, venue, symbol, interval, candles, false, false)
}

// A verified chunk may cross months. A retry checks already committed
// partitions and only adds absent rows in fill-missing mode.
func (s *Store) insertCandles(ctx context.Context, venue, symbol, interval string, candles []Candle, verify, overwrite bool) (int, error) {
	if len(candles) == 0 {
		return 0, nil
	}
	clean, err := sanitizeCandles(candles)
	if err != nil {
		return 0, err
	}
	grouped := make(map[string][]Candle)
	for _, c := range clean {
		key := partitionKeyForTime(c.Time)
		grouped[key] = append(grouped[key], c)
	}
	totalInserted := 0
	insertBatch := func(monthKey string, batch []Candle) (int, error) {
		h, err := s.borrowPartitionDB(monthKey, true)
		if err != nil {
			return 0, err
		}
		defer s.releasePartitionDB(h)
		tx, err := h.db.BeginTx(ctx, nil)
		if err != nil {
			return 0, err
		}
		query := `
INSERT INTO candles (venue, symbol, interval, ts_sec, open, high, low, close, volume, buy_volume, sell_volume, trades, available_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`
		if overwrite {
			query = query + ` ON CONFLICT(venue,symbol,interval,ts_sec) DO UPDATE SET open=excluded.open,high=excluded.high,low=excluded.low,close=excluded.close,volume=excluded.volume,buy_volume=excluded.buy_volume,sell_volume=excluded.sell_volume,trades=excluded.trades,available_at=MAX(candles.available_at,excluded.available_at)`
		} else {
			query += " ON CONFLICT(venue,symbol,interval,ts_sec) DO NOTHING"
		}
		stmt, err := tx.PrepareContext(ctx, query)
		if err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		inserted := 0
		for _, c := range batch {
			res, execErr := stmt.ExecContext(ctx, venue, symbol, interval, c.Time, c.Open, c.High, c.Low, c.Close, c.Volume, c.BuyVolume, c.SellVolume, c.Trades, c.AvailableAt)
			if execErr != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				return 0, execErr
			}
			n, rErr := res.RowsAffected()
			if rErr != nil {
				_ = stmt.Close()
				_ = tx.Rollback()
				return 0, rErr
			}
			inserted += int(n)
			if verify {
				var got Candle
				err := tx.QueryRowContext(ctx, `SELECT ts_sec,open,high,low,close,volume,buy_volume,sell_volume,trades,available_at FROM candles WHERE venue=? AND symbol=? AND interval=? AND ts_sec=?`, venue, symbol, interval, c.Time).Scan(&got.Time, &got.Open, &got.High, &got.Low, &got.Close, &got.Volume, &got.BuyVolume, &got.SellVolume, &got.Trades, &got.AvailableAt)
				if err != nil || got != c {
					_ = stmt.Close()
					_ = tx.Rollback()
					if err != nil {
						return 0, err
					}
					return 0, fmt.Errorf("conflicting historical candle at %d, existing observation preserved", c.Time)
				}
			}
		}
		if err := stmt.Close(); err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return inserted, nil
	}
	for monthKey, batch := range grouped {
		n, err := insertBatch(monthKey, batch)
		if err != nil {
			return totalInserted, err
		}
		totalInserted += n
	}
	return totalInserted, nil
}

var ErrCustomFeedNotFound = errors.New("custom feed not found")

func normalizeSeries(venue, symbol, interval string) (string, string, string, error) {
	v, err := NormalizeVenue(venue)
	if err != nil {
		return "", "", "", err
	}
	sym, err := NormalizeSymbol(symbol)
	if err != nil {
		return "", "", "", err
	}
	iv, err := NormalizeInterval(interval)
	return v, sym, iv, err
}

func (svc *Service) deleteSeries(ctx context.Context, venue, symbol, interval string, customOnly bool) (int64, error) {
	if svc == nil || svc.store == nil {
		return 0, errors.New("marketdata store unavailable")
	}
	v, sym, iv, err := normalizeSeries(venue, symbol, interval)
	if err != nil {
		return 0, err
	}
	if svc.candleCache != nil {
		defer svc.candleCache.deletePrefix("candles:" + v + ":")
	}
	return svc.store.deleteSeries(ctx, v, sym, iv, customOnly)
}

// Keep the metadata until all monthly deletes succeed. After interruption,
// retrying the same key safely revisits already-cleared partitions.
func (s *Store) deleteSeries(ctx context.Context, v, sym, iv string, customOnly bool) (int64, error) {
	s.customFeedMu.Lock()
	defer s.customFeedMu.Unlock()
	s.mu.RLock()
	db := s.metaDB
	closed := s.closed
	s.mu.RUnlock()
	if closed || db == nil {
		return 0, errors.New("marketdata store closed")
	}
	if customOnly {
		var exists bool
		err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM custom_feeds WHERE venue=? AND symbol=? AND interval=?)", v, sym, iv).Scan(&exists)
		if err != nil {
			return 0, err
		}
		if !exists {
			return 0, ErrCustomFeedNotFound
		}
	}
	keys, err := s.listCandlePartitionKeys()
	if err != nil {
		return 0, err
	}
	var deleted int64
	for _, key := range keys {
		h, err := s.borrowPartitionDB(key, false)
		if err != nil {
			return deleted, err
		}
		if h == nil {
			continue
		}
		res, err := h.db.ExecContext(ctx, "DELETE FROM candles WHERE venue=? AND symbol=? AND interval=?", v, sym, iv)
		s.releasePartitionDB(h)
		if err != nil {
			return deleted, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return deleted, err
		}
		deleted += n
	}
	_, err = db.ExecContext(ctx, "DELETE FROM custom_feeds WHERE venue=? AND symbol=? AND interval=?", v, sym, iv)
	return deleted, err
}

// StorageInventory scans monthly candle partitions and aggregates coverage per exchange and series.
func (s *Store) StorageInventory(ctx context.Context, venueFilter string) (StorageInventory, error) {
	wantVenue := ""
	if strings.TrimSpace(venueFilter) != "" {
		v, err := NormalizeVenue(venueFilter)
		if err != nil {
			return StorageInventory{}, err
		}
		wantVenue = v
	}
	monthKeys, err := s.listCandlePartitionKeys()
	if err != nil {
		return StorageInventory{}, err
	}

	customMap := make(map[string]bool)
	cf, err := s.ListCustomFeeds(ctx)
	if err != nil {
		return StorageInventory{}, err
	}
	for _, f := range cf {
		v := strings.ToLower(strings.TrimSpace(f.Venue))
		if v == "" {
			v = VenueCustom
		}
		customMap[v+"|"+f.Symbol+"|"+f.Interval] = true
	}

	type seriesKey struct {
		venue    string
		symbol   string
		interval string
	}
	agg := make(map[seriesKey]*StoredSeriesSummary, 64)

	var totalDiskBytes int64
	for _, key := range monthKeys {
		p := filepath.Join(s.dir, partitionFileName(key))
		if st, statErr := os.Stat(p); statErr == nil {
			totalDiskBytes += st.Size()
		}
		if st, statErr := os.Stat(p + "-wal"); statErr == nil {
			totalDiskBytes += st.Size()
		}
		if ctx.Err() != nil {
			return StorageInventory{}, ctx.Err()
		}
		h, bErr := s.borrowPartitionDB(key, false)
		if bErr != nil {
			return StorageInventory{}, bErr
		}
		if h == nil {
			continue
		}
		var rows *sql.Rows
		var qErr error
		if wantVenue != "" {
			rows, qErr = h.reader().QueryContext(ctx, `
SELECT venue, symbol, interval, COUNT(*), MIN(ts_sec), MAX(ts_sec)
FROM candles
WHERE venue = ?
GROUP BY venue, symbol, interval
`, wantVenue)
		} else {
			rows, qErr = h.reader().QueryContext(ctx, `
SELECT venue, symbol, interval, COUNT(*), MIN(ts_sec), MAX(ts_sec)
FROM candles
GROUP BY venue, symbol, interval
`)
		}
		if qErr == nil {
			for rows.Next() {
				var v, sym, iv string
				var cnt int
				var minTs, maxTs int64
				if scanErr := rows.Scan(&v, &sym, &iv, &cnt, &minTs, &maxTs); scanErr != nil {
					qErr = scanErr
					break
				}
				sk := seriesKey{venue: v, symbol: sym, interval: iv}
				cur, exists := agg[sk]
				if !exists {
					agg[sk] = &StoredSeriesSummary{
						Venue:     v,
						Symbol:    sym,
						Interval:  iv,
						BarCount:  cnt,
						FirstTime: minTs,
						LastTime:  maxTs,
						IsCustom:  customMap[v+"|"+sym+"|"+iv],
					}
				} else {
					cur.BarCount += cnt
					if minTs < cur.FirstTime {
						cur.FirstTime = minTs
					}
					if maxTs > cur.LastTime {
						cur.LastTime = maxTs
					}
				}
			}
			qErr = errors.Join(qErr, rows.Err(), rows.Close())
		}
		s.releasePartitionDB(h)
		if qErr != nil {
			return StorageInventory{}, qErr
		}
	}

	series := make([]StoredSeriesSummary, 0, len(agg))
	venueAgg := make(map[string]*VenueStorageSummary)
	venueSyms := make(map[string]map[string]bool)
	var totalBars int64
	for _, item := range agg {
		series = append(series, *item)
		totalBars += int64(item.BarCount)
		vs, ok := venueAgg[item.Venue]
		if !ok {
			vs = &VenueStorageSummary{Venue: item.Venue, FirstTime: item.FirstTime, LastTime: item.LastTime}
			venueAgg[item.Venue] = vs
			venueSyms[item.Venue] = make(map[string]bool)
		}
		vs.SeriesCount++
		vs.TotalBars += int64(item.BarCount)
		venueSyms[item.Venue][item.Symbol] = true
		if item.FirstTime > 0 && (vs.FirstTime == 0 || item.FirstTime < vs.FirstTime) {
			vs.FirstTime = item.FirstTime
		}
		if item.LastTime > vs.LastTime {
			vs.LastTime = item.LastTime
		}
	}

	sort.Slice(series, func(i, j int) bool {
		if series[i].Venue != series[j].Venue {
			return series[i].Venue < series[j].Venue
		}
		if series[i].Symbol != series[j].Symbol {
			return series[i].Symbol < series[j].Symbol
		}
		return series[i].Interval < series[j].Interval
	})

	byVenue := make([]VenueStorageSummary, 0, len(venueAgg))
	for v, vs := range venueAgg {
		vs.SymbolCount = len(venueSyms[v])
		if totalBars > 0 && totalDiskBytes > 0 {
			vs.DiskBytesEstimate = (totalDiskBytes * vs.TotalBars) / totalBars
		}
		byVenue = append(byVenue, *vs)
	}
	sort.Slice(byVenue, func(i, j int) bool {
		if byVenue[i].TotalBars != byVenue[j].TotalBars {
			return byVenue[i].TotalBars > byVenue[j].TotalBars
		}
		return byVenue[i].Venue < byVenue[j].Venue
	})

	return StorageInventory{
		TotalDiskBytes: totalDiskBytes,
		PartitionCount: len(monthKeys),
		TotalBars:      totalBars,
		TotalSeries:    len(series),
		ByVenue:        byVenue,
		Series:         series,
		UpdatedAt:      time.Now().UTC().Unix(),
	}, nil
}

func partitionOverlapsRange(monthKey string, fromSec, toSec int64) bool {
	if fromSec <= 0 && toSec <= 0 {
		return true
	}
	t, err := time.Parse("2006_01", monthKey)
	if err != nil {
		return true
	}
	partStart := t.UTC().Unix()
	partEnd := t.UTC().AddDate(0, 1, 0).Unix() - 1
	if fromSec > 0 && partEnd < fromSec {
		return false
	}
	if toSec > 0 && partStart > toSec {
		return false
	}
	return true
}

// StreamExportCandles streams chronological ascending candles for one series across matching monthly partitions.
func (s *Store) StreamExportCandles(ctx context.Context, venue, symbol, interval string, fromSec, toSec int64, fn func(Candle) error) error {
	monthKeys, err := s.listCandlePartitionKeys()
	if err != nil {
		return err
	}
	// listCandlePartitionKeys returns descending order; iterate oldest -> newest for chronological export.
	for i := len(monthKeys) - 1; i >= 0; i-- {
		key := monthKeys[i]
		if !partitionOverlapsRange(key, fromSec, toSec) {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h, bErr := s.borrowPartitionDB(key, false)
		if bErr != nil {
			return bErr
		}
		if h == nil {
			continue
		}
		var rows *sql.Rows
		var qErr error
		if toSec > 0 {
			rows, qErr = h.reader().QueryContext(ctx, `
SELECT ts_sec, open, high, low, close, volume, buy_volume, sell_volume, trades, available_at
FROM candles
WHERE venue = ? AND symbol = ? AND interval = ? AND ts_sec >= ? AND ts_sec <= ?
ORDER BY ts_sec ASC
`, venue, symbol, interval, fromSec, toSec)
		} else {
			rows, qErr = h.reader().QueryContext(ctx, `
SELECT ts_sec, open, high, low, close, volume, buy_volume, sell_volume, trades, available_at
FROM candles
WHERE venue = ? AND symbol = ? AND interval = ? AND ts_sec >= ?
ORDER BY ts_sec ASC
`, venue, symbol, interval, fromSec)
		}
		if qErr != nil {
			s.releasePartitionDB(h)
			return qErr
		}
		var cbErr error
		for rows.Next() {
			var c Candle
			if scanErr := rows.Scan(&c.Time, &c.Open, &c.High, &c.Low, &c.Close, &c.Volume, &c.BuyVolume, &c.SellVolume, &c.Trades, &c.AvailableAt); scanErr != nil {
				cbErr = scanErr
				break
			}
			if cbErr = fn(c); cbErr != nil {
				break
			}
		}
		cbErr = errors.Join(cbErr, rows.Err(), rows.Close())
		s.releasePartitionDB(h)
		if cbErr != nil {
			return cbErr
		}
	}
	return ctx.Err()
}

// querySeriesTimestamps loads sorted ascending timestamps for one stored series (for gap detection).
func (s *Store) querySeriesTimestamps(ctx context.Context, venue, symbol, interval string) ([]int64, error) {
	monthKeys, err := s.listCandlePartitionKeys()
	if err != nil {
		return nil, err
	}
	var out []int64
	for i := len(monthKeys) - 1; i >= 0; i-- {
		key := monthKeys[i]
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		h, bErr := s.borrowPartitionDB(key, false)
		if bErr != nil {
			return nil, bErr
		}
		if h == nil {
			continue
		}
		rows, qErr := h.reader().QueryContext(ctx, `
SELECT ts_sec FROM candles
WHERE venue = ? AND symbol = ? AND interval = ?
ORDER BY ts_sec ASC
`, venue, symbol, interval)
		if qErr == nil {
			for rows.Next() {
				var ts int64
				if qErr = rows.Scan(&ts); qErr != nil {
					break
				}
				out = append(out, ts)
			}
			qErr = errors.Join(qErr, rows.Err(), rows.Close())
		}
		s.releasePartitionDB(h)
		if qErr != nil {
			return nil, qErr
		}
	}
	return out, ctx.Err()
}

func isTradFiSessionAsset(venue, symbol string) bool {
	switch strings.ToLower(strings.TrimSpace(venue)) {
	case VenueYahoo, VenueAlpaca, VenueFRED, VenueSEC:
		return true
	}
	symUpper := strings.ToUpper(strings.TrimSpace(symbol))
	if strings.HasPrefix(symUpper, "XYZ:") {
		return true
	}
	switch symUpper {
	case "SPX", "NDX", "NDQ", "DJI", "VIX", "DXY", "US10Y", "XAU", "XAG", "WTI", "EURUSD", "GBPUSD", "USDJPY", "AUDUSD", "NVDA", "AAPL", "TSLA", "MSFT", "GOOGL", "AMZN", "META", "COIN":
		return true
	}
	return false
}

// isExpectedTradFiClosure returns true when a gap on a TradFi/equity/FX market aligns with
// routine overnight or weekend exchange closures rather than missed live recording.
func isExpectedTradFiClosure(venue, symbol string, prevTs, nextTs, stepSec int64) bool {
	if !isTradFiSessionAsset(venue, symbol) {
		return false
	}
	delta := nextTs - prevTs
	// Daily bars naturally skip Sat/Sun + 3-day holiday weekends (up to 4 days = 345600s).
	if stepSec >= 86400 && delta <= 4*86400 {
		return true
	}
	tPrev := time.Unix(prevTs, 0).UTC()
	tNext := time.Unix(nextTs, 0).UTC()
	// Intraday overnight equity/FX sessions (<= 20h) or Fri->Mon weekend closures (<= 74h).
	if delta <= 20*3600 {
		return true
	}
	if delta <= 76*3600 && (tPrev.Weekday() == time.Friday || tPrev.Weekday() == time.Saturday || tNext.Weekday() == time.Monday || tNext.Weekday() == time.Sunday) {
		return true
	}
	return false
}

// detectTimestampGaps scans ascending candle timestamps for interior and stale tail gaps.
func detectTimestampGaps(venue, symbol string, timestamps []int64, stepSec, nowSec int64) []GapWindow {
	if len(timestamps) == 0 || stepSec <= 0 {
		return nil
	}
	var gaps []GapWindow
	// Interior gaps between stored bars.
	for i := 1; i < len(timestamps); i++ {
		prev := timestamps[i-1]
		cur := timestamps[i]
		if cur <= prev+stepSec {
			continue
		}
		missing := int((cur-prev)/stepSec) - 1
		if missing <= 0 {
			continue
		}
		if isExpectedTradFiClosure(venue, symbol, prev, cur, stepSec) {
			continue
		}
		gaps = append(gaps, GapWindow{
			StartSec:    prev + stepSec,
			EndSec:      cur - stepSec,
			MissingBars: missing,
			Kind:        "interior",
		})
	}
	// Stale tail gap from last stored bar up to the last completed bar bucket.
	lastTs := timestamps[len(timestamps)-1]
	lastClosedBucket := ((nowSec / stepSec) * stepSec) - stepSec
	if lastClosedBucket > lastTs+stepSec {
		missing := int((lastClosedBucket - lastTs) / stepSec)
		if missing > 0 && !isExpectedTradFiClosure(venue, symbol, lastTs, lastClosedBucket, stepSec) {
			gaps = append(gaps, GapWindow{
				StartSec:    lastTs + stepSec,
				EndSec:      lastClosedBucket,
				MissingBars: missing,
				Kind:        "tail",
			})
		}
	}
	return gaps
}

// StorageInventory returns per-exchange SQLite historical candle coverage.
func (s *Service) StorageInventory(ctx context.Context, venueFilter string) (StorageInventory, error) {
	if s == nil || s.store == nil {
		return StorageInventory{}, errors.New("marketdata store unavailable")
	}
	return s.store.StorageInventory(ctx, venueFilter)
}

// DeleteStoredSeries deletes one cached candle series from SQLite partitions.
func (s *Service) DeleteStoredSeries(ctx context.Context, venue, symbol, interval string) (int64, error) {
	return s.deleteSeries(ctx, venue, symbol, interval, false)
}

// ScanStorageGaps scans stored SQLite candle series for missing interior or tail windows.
func (s *Service) ScanStorageGaps(ctx context.Context, req GapScanRequest) (GapScanResult, error) {
	if s == nil || s.store == nil {
		return GapScanResult{}, errors.New("marketdata store unavailable")
	}
	inv, err := s.store.StorageInventory(ctx, req.Venue)
	if err != nil {
		return GapScanResult{}, err
	}
	maxSeries := req.MaxSeries
	if maxSeries <= 0 || maxSeries > 250 {
		maxSeries = 120
	}
	wantSym := strings.TrimSpace(req.Symbol)
	wantIv := strings.TrimSpace(req.Interval)
	nowSec := s.now().UTC().Unix()

	res := GapScanResult{
		Reports:   make([]SeriesGapReport, 0),
		ScannedAt: nowSec,
	}
	for _, ser := range inv.Series {
		if ctx.Err() != nil {
			break
		}
		if ser.Venue == VenueCustom || ser.Venue == VenueFRED || ser.Venue == VenueSEC {
			continue
		}
		if wantSym != "" && !strings.EqualFold(ser.Symbol, wantSym) && ser.Symbol != "mint:"+wantSym {
			continue
		}
		if wantIv != "" && !strings.EqualFold(ser.Interval, wantIv) {
			continue
		}
		if res.ScannedSeries >= maxSeries {
			break
		}
		stepSec, ivErr := IntervalSeconds(ser.Interval)
		if ivErr != nil || stepSec <= 0 {
			continue
		}
		res.ScannedSeries++
		ts, qErr := s.store.querySeriesTimestamps(ctx, ser.Venue, ser.Symbol, ser.Interval)
		if qErr != nil {
			return res, qErr
		}
		if len(ts) == 0 {
			continue
		}
		gaps := detectTimestampGaps(ser.Venue, ser.Symbol, ts, stepSec, nowSec)
		if len(gaps) == 0 {
			continue
		}
		missingTotal := 0
		for _, g := range gaps {
			missingTotal += g.MissingBars
		}
		res.SeriesWithGap++
		res.TotalGaps += len(gaps)
		res.TotalMissing += missingTotal
		res.Reports = append(res.Reports, SeriesGapReport{
			Venue:       ser.Venue,
			Symbol:      ser.Symbol,
			Interval:    ser.Interval,
			BarCount:    ser.BarCount,
			FirstTime:   ser.FirstTime,
			LastTime:    ser.LastTime,
			MissingBars: missingTotal,
			Gaps:        gaps,
		})
	}
	return res, ctx.Err()
}

// RepairStorageGaps fetches only the missing candle windows detected in SQLite and inserts them
// non-destructively (INSERT OR IGNORE unless Overwrite=true), leaving all existing bars intact.
func (s *Service) RepairStorageGaps(ctx context.Context, req GapRepairRequest) (GapRepairResult, error) {
	if s == nil || s.store == nil {
		return GapRepairResult{}, errors.New("marketdata store unavailable")
	}
	scanRes, err := s.ScanStorageGaps(ctx, GapScanRequest{
		Venue:     req.Venue,
		Symbol:    req.Symbol,
		Interval:  req.Interval,
		MaxSeries: req.MaxSeries,
	})
	if err != nil {
		return GapRepairResult{}, err
	}
	maxGaps := req.MaxGaps
	if maxGaps <= 0 || maxGaps > 60 {
		maxGaps = 24
	}
	out := GapRepairResult{
		ScannedSeries: scanRes.ScannedSeries,
		GapsFound:     scanRes.TotalGaps,
	}
	if len(scanRes.Reports) == 0 {
		return out, ctx.Err()
	}

	processedGaps := 0
	for _, rep := range scanRes.Reports {
		if ctx.Err() != nil || processedGaps >= maxGaps {
			break
		}
		stepSec, ivErr := IntervalSeconds(rep.Interval)
		if ivErr != nil || stepSec <= 0 {
			continue
		}
		seriesRepaired := false
		// Prioritize most recent gaps first (tail then newest interior gaps).
		for gi := len(rep.Gaps) - 1; gi >= 0 && processedGaps < maxGaps; gi-- {
			if ctx.Err() != nil {
				break
			}
			gap := rep.Gaps[gi]
			processedGaps++

			// Cap single-gap fetch to 1500 bars (3 pages of 500) per repair pass so requests stay bounded.
			chunkLimit := 500
			fetchEnd := gap.EndSec + stepSec
			fetchStart := gap.StartSec - stepSec
			if fetchStart < 0 {
				fetchStart = 0
			}
			minSpanStart := fetchEnd - int64(chunkLimit*3)*stepSec
			if fetchStart < minSpanStart {
				fetchStart = minSpanStart
			}

			var fetched []Candle
			var fErr error
			if s.fixtureMode {
				cnt := min(gap.MissingBars, chunkLimit)
				if cnt < 1 {
					cnt = 1
				}
				fetched = generateSyntheticCandles(rep.Venue, rep.Symbol, stepSec, gap.StartSec, cnt)
			} else if rep.Venue == VenueSolana {
				solSym := strings.TrimPrefix(rep.Symbol, "mint:")
				solPool := ""
				if strings.HasPrefix(rep.Symbol, "pool:") {
					solPool = strings.Split(strings.TrimPrefix(rep.Symbol, "pool:"), ":")[0]
					solSym = solPool
				}
				// Use GetCandlesWithOptions pagination for Solana which handles Jupiter/Gecko/BYOK fallbacks.
				series, gErr := s.GetCandlesWithOptions(ctx, CandleQuery{
					Venue:    VenueSolana,
					Symbol:   solSym,
					Pool:     solPool,
					Interval: rep.Interval,
					FromSec:  fetchStart,
					ToSec:    fetchEnd,
					Limit:    min(max(gap.MissingBars+4, 20), 500),
				})
				if gErr != nil {
					fErr = gErr
				} else {
					fetched = series.Candles
				}
			} else {
				// Paginate backward across chunks of up to 500 bars per call.
				cursorEnd := fetchEnd
				for pages := 0; pages < 3 && cursorEnd > fetchStart; pages++ {
					if pages > 0 {
						select {
						case <-ctx.Done():
							fErr = ctx.Err()
						case <-time.After(350 * time.Millisecond):
						}
						if fErr != nil {
							break
						}
					}
					pageStart := max(fetchStart, cursorEnd-int64(chunkLimit)*stepSec)
					bars, cErr := s.client.fetchCandles(ctx, rep.Venue, rep.Symbol, rep.Interval, pageStart, cursorEnd, chunkLimit)
					if cErr != nil {
						fErr = cErr
						break
					}
					if len(bars) == 0 {
						break
					}
					fetched = append(fetched, bars...)
					earliest := bars[0].Time
					for _, b := range bars {
						if b.Time < earliest {
							earliest = b.Time
						}
					}
					if earliest <= pageStart {
						break
					}
					cursorEnd = earliest - stepSec
				}
			}
			if fErr != nil {
				out.Errors = append(out.Errors, fmt.Sprintf("%s %s %s: %v", rep.Venue, rep.Symbol, rep.Interval, fErr))
				continue
			}
			// Keep only bars inside the requested gap window so repair is tightly scoped.
			filtered := make([]Candle, 0, len(fetched))
			for _, b := range fetched {
				if b.Time >= gap.StartSec-stepSec && b.Time <= gap.EndSec+stepSec {
					filtered = append(filtered, b)
				}
			}
			if len(filtered) == 0 {
				continue
			}
			var inserted int
			if req.Overwrite {
				if uErr := s.store.UpsertCandles(ctx, rep.Venue, rep.Symbol, rep.Interval, filtered); uErr != nil {
					out.Errors = append(out.Errors, fmt.Sprintf("%s %s %s upsert: %v", rep.Venue, rep.Symbol, rep.Interval, uErr))
					continue
				}
				inserted = len(filtered)
			} else {
				n, iErr := s.store.InsertMissingCandles(ctx, rep.Venue, rep.Symbol, rep.Interval, filtered)
				if iErr != nil {
					out.Errors = append(out.Errors, fmt.Sprintf("%s %s %s insert: %v", rep.Venue, rep.Symbol, rep.Interval, iErr))
					continue
				}
				inserted = n
			}
			if inserted > 0 {
				out.BarsInserted += inserted
				out.GapsFilled++
				seriesRepaired = true
				if s.candleCache != nil {
					s.candleCache.deletePrefix(fmt.Sprintf("candles:%s:", rep.Venue))
				}
			}
			if !s.fixtureMode {
				pace := 350 * time.Millisecond
				if rep.Venue == VenueSolana {
					pace = 850 * time.Millisecond
				}
				select {
				case <-ctx.Done():
					return out, ctx.Err()
				case <-time.After(pace):
				}
			}
		}
		if seriesRepaired {
			out.RepairedSeries++
		}
	}
	return out, ctx.Err()
}

// HistoryExport binds the attachment name and encoder to one validated selection.
type HistoryExport struct {
	Filename, Format string
	Write            func(context.Context, io.Writer) error
}

func (s *Service) PrepareHistoryExport(q url.Values) (HistoryExport, error) {
	from, to, err := ParseHistoryWindow(q)
	if err != nil {
		return HistoryExport{}, err
	}
	venue := strings.TrimSpace(q.Get("venue"))
	if venue == "" {
		return HistoryExport{}, errors.New("venue query parameter required")
	}
	v, err := NormalizeVenue(venue)
	if err != nil {
		return HistoryExport{}, err
	}
	sym := strings.TrimSpace(q.Get("symbol"))
	iv := strings.TrimSpace(q.Get("interval"))
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "csv"
		if sym == "" {
			format = "zip"
		}
	}
	name := "fased-" + sanitizeArchiveFilename(venue)
	if format == "zip" {
		if iv != "" {
			if _, err := NormalizeInterval(iv); err != nil {
				return HistoryExport{}, err
			}
		}
		return HistoryExport{Filename: name + "-history.zip", Format: format, Write: func(ctx context.Context, w io.Writer) error {
			_, err := s.ExportVenueZip(ctx, w, v, iv, from, to)
			return err
		}}, nil
	}
	if format != "csv" && format != "json" {
		return HistoryExport{}, errors.New("format must be csv, json, or zip")
	}
	if sym == "" {
		return HistoryExport{}, fmt.Errorf("symbol query parameter required for %s export (use format=zip for whole venue)", format)
	}
	if iv == "" {
		iv = "1h"
	}
	if _, _, _, err := normalizeSeries(v, sym, iv); err != nil {
		return HistoryExport{}, err
	}
	encode := s.ExportCandlesCSV
	if format == "json" {
		encode = s.ExportCandlesJSON
	}
	name += "-" + sanitizeArchiveFilename(sym) + "-" + sanitizeArchiveFilename(iv) + "." + format
	return HistoryExport{Filename: name, Format: format, Write: func(ctx context.Context, w io.Writer) error {
		_, err := encode(ctx, w, v, sym, iv, from, to)
		return err
	}}, nil
}

// ExportCandlesCSV streams a single stored candle series as RFC-4180 CSV.
func (s *Service) ExportCandlesCSV(ctx context.Context, w io.Writer, venue, symbol, interval string, fromSec, toSec int64) (int, error) {
	if s == nil || s.store == nil {
		return 0, errors.New("marketdata store unavailable")
	}
	v, sym, iv, err := normalizeSeries(venue, symbol, interval)
	if err != nil {
		return 0, err
	}
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"timestamp", "open", "high", "low", "close", "volume", "buy_volume", "sell_volume", "trades"}); err != nil {
		return 0, err
	}
	count := 0
	err = s.store.StreamExportCandles(ctx, v, sym, iv, fromSec, toSec, func(c Candle) error {
		count++
		return cw.Write([]string{
			strconv.FormatInt(c.Time, 10),
			strconv.FormatFloat(c.Open, 'f', -1, 64),
			strconv.FormatFloat(c.High, 'f', -1, 64),
			strconv.FormatFloat(c.Low, 'f', -1, 64),
			strconv.FormatFloat(c.Close, 'f', -1, 64),
			strconv.FormatFloat(c.Volume, 'f', -1, 64),
			strconv.FormatFloat(c.BuyVolume, 'f', -1, 64),
			strconv.FormatFloat(c.SellVolume, 'f', -1, 64),
			strconv.FormatInt(c.Trades, 10),
		})
	})
	cw.Flush()
	if err != nil {
		return count, err
	}
	return count, cw.Error()
}

// ExportCandlesJSON streams a single stored candle series as a structured JSON object.
func (s *Service) ExportCandlesJSON(ctx context.Context, w io.Writer, venue, symbol, interval string, fromSec, toSec int64) (int, error) {
	if s == nil || s.store == nil {
		return 0, errors.New("marketdata store unavailable")
	}
	v, sym, iv, err := normalizeSeries(venue, symbol, interval)
	if err != nil {
		return 0, err
	}
	header, _ := json.Marshal(struct {
		Venue    string `json:"venue"`
		Symbol   string `json:"symbol"`
		Interval string `json:"interval"`
	}{Venue: v, Symbol: sym, Interval: iv})
	if _, err := w.Write(header[:len(header)-1]); err != nil {
		return 0, err
	}
	if _, err := io.WriteString(w, `,"candles":[`); err != nil {
		return 0, err
	}
	count := 0
	err = s.store.StreamExportCandles(ctx, v, sym, iv, fromSec, toSec, func(c Candle) error {
		if count > 0 {
			if _, wErr := io.WriteString(w, ","); wErr != nil {
				return wErr
			}
		}
		b, mErr := json.Marshal(c)
		if mErr != nil {
			return mErr
		}
		count++
		_, wErr := w.Write(b)
		return wErr
	})
	if err != nil {
		return count, err
	}
	_, err = io.WriteString(w, "]}")
	return count, err
}

func sanitizeArchiveFilename(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "series"
	}
	return b.String()
}

// ExportVenueZip streams all stored candle series for one venue as a ZIP archive of CSV files.
func (s *Service) ExportVenueZip(ctx context.Context, w io.Writer, venue, intervalFilter string, fromSec, toSec int64) (int, error) {
	if s == nil || s.store == nil {
		return 0, errors.New("marketdata store unavailable")
	}
	v, err := NormalizeVenue(venue)
	if err != nil {
		return 0, err
	}
	inv, err := s.store.StorageInventory(ctx, v)
	if err != nil {
		return 0, err
	}
	wantIv := strings.TrimSpace(intervalFilter)
	zw := zip.NewWriter(w)
	const maxExportBars = 500_000
	totalBars := 0
	filesWritten := 0
	for _, ser := range inv.Series {
		if ctx.Err() != nil {
			_ = zw.Close()
			return filesWritten, ctx.Err()
		}
		if wantIv != "" && !strings.EqualFold(ser.Interval, wantIv) {
			continue
		}
		if totalBars >= maxExportBars {
			break
		}
		fname := fmt.Sprintf("%s_%s_%s.csv", sanitizeArchiveFilename(ser.Venue), sanitizeArchiveFilename(ser.Symbol), sanitizeArchiveFilename(ser.Interval))
		fw, fErr := zw.Create(fname)
		if fErr != nil {
			_ = zw.Close()
			return filesWritten, fErr
		}
		n, eErr := s.ExportCandlesCSV(ctx, fw, ser.Venue, ser.Symbol, ser.Interval, fromSec, toSec)
		if eErr != nil {
			_ = zw.Close()
			return filesWritten, eErr
		}
		totalBars += n
		filesWritten++
	}
	if err := zw.Close(); err != nil {
		return filesWritten, err
	}
	return filesWritten, nil
}
