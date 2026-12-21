package wenmining

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	priceRetention10sSec     = int64(48 * 3600)
	priceRetentionDefaultSec = int64(30 * 86400)
	priceRetentionLongSec    = int64(365 * 86400)
)

// MiningPriceRecorder owns the isolated WEN mining free-USD BTC price feed
// lifecycle and <dataDir>/mining/prices.sqlite storage. It has zero coupling to
// Trade/Perp marketdata.Recorder and guarantees zero network/WS activity while stopped.
type MiningPriceRecorder struct {
	db          *sql.DB
	fixture     bool
	now         func() time.Time
	httpClient  *http.Client
	overrideCfg *marketdata.BTCUSDFeedConfig

	mu             sync.RWMutex
	running        bool
	closed         bool
	feed           *marketdata.BTCUSDFeed
	feedCancel     context.CancelFunc
	fwdWG          sync.WaitGroup
	subs           map[chan marketdata.USDQuoteTick]struct{}
	barsCountMu    sync.Mutex
	barsStored     int64
	barsCountValid bool
	lastMaxBarTs   map[string]int64
	lastReadAtMs   atomic.Int64
}

func newMiningPriceRecorder(dir string, legacyDB *sql.DB, fixture bool, nowFn func() time.Time, hc *http.Client, overrideCfg *marketdata.BTCUSDFeedConfig) (*MiningPriceRecorder, error) {
	if nowFn == nil {
		nowFn = time.Now
	}
	dbPath := filepath.Join(dir, "prices.sqlite")
	db, err := sqliteutil.Open(dbPath, sqliteutil.OpenOptions{
		Durability:              sqliteutil.SynchronousNormal,
		CacheSizeKB:             -4000,
		MmapBytes:               sqliteutil.DefaultMmapBytes,
		EnableIncrementalVacuum: true,
		RegisterForMaintenance:  true,
	})
	if err != nil {
		return nil, err
	}
	const schema = `
CREATE TABLE IF NOT EXISTS mining_price_bars (
	interval TEXT NOT NULL,
	ts_sec INTEGER NOT NULL,
	open REAL NOT NULL,
	high REAL NOT NULL,
	low REAL NOT NULL,
	close REAL NOT NULL,
	volume REAL NOT NULL DEFAULT 0,
	source TEXT NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (interval, ts_sec)
);
CREATE INDEX IF NOT EXISTS idx_mining_price_bars_lookup
	ON mining_price_bars (interval, ts_sec DESC);`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	_ = os.Chmod(dbPath, 0o600)

	rec := &MiningPriceRecorder{
		db:           db,
		fixture:      fixture,
		now:          nowFn,
		httpClient:   hc,
		overrideCfg:  overrideCfg,
		subs:         make(map[chan marketdata.USDQuoteTick]struct{}),
		lastMaxBarTs: make(map[string]int64, 6),
	}
	if err := rec.migrateLegacyBarsOnce(context.Background(), legacyDB); err != nil {
		// Price history must never prevent recovery of an outstanding reveal.
		slog.Warn("Legacy price migration deferred; source retained", "error", err)
	}
	rec.pruneExpired(context.Background())
	rec.refreshBarsCountLocked(context.Background())
	return rec, nil
}

// The two databases commit separately. Copy first, then compare the committed
// rows to the same source snapshot before retiring it. A crash can leave both
// copies, so a retry must neither overwrite a conflict nor skip missing rows.
func (r *MiningPriceRecorder) migrateLegacyBarsOnce(ctx context.Context, legacyDB *sql.DB) error {
	if r == nil || r.db == nil || legacyDB == nil {
		return nil
	}
	src, err := legacyDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer src.Rollback()
	var exists bool
	if err = src.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='mining_btc_bars')`).Scan(&exists); err != nil || !exists {
		return err
	}
	const cols = "interval,ts_sec,open,high,low,close,volume,source,updated_at"
	visit := func(stmt *sql.Stmt, verify bool) error {
		rows, err := src.QueryContext(ctx, `SELECT `+cols+` FROM mining_btc_bars`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var iv, source string
			var ts, updated int64
			var o, h, l, c, v float64
			if err := rows.Scan(&iv, &ts, &o, &h, &l, &c, &v, &source, &updated); err != nil {
				return err
			}
			args := []any{iv, ts, o, h, l, c, v, source, updated}
			if verify {
				var matches bool
				if err := stmt.QueryRowContext(ctx, args...).Scan(&matches); err != nil {
					return err
				}
				if !matches {
					return errors.New("price history conflict")
				}
			} else if _, err := stmt.ExecContext(ctx, args...); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	dst, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer dst.Rollback()
	insert, err := dst.PrepareContext(ctx, `INSERT INTO mining_price_bars (`+cols+`) VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(interval,ts_sec) DO NOTHING`)
	if err != nil {
		return err
	}
	if err = visit(insert, false); err != nil {
		return err
	}
	if err = dst.Commit(); err != nil {
		return err
	}

	// Hold off destination writers through the source commit, including in WAL mode.
	check, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer check.Rollback()
	if _, err = check.ExecContext(ctx, `UPDATE mining_price_bars SET close=close WHERE 0`); err != nil {
		return err
	}
	match, err := check.PrepareContext(ctx, `SELECT EXISTS(SELECT 1 FROM mining_price_bars WHERE (`+cols+`)=(?,?,?,?,?,?,?,?,?))`)
	if err != nil {
		return err
	}
	if err = visit(match, true); err != nil {
		return err
	}
	if _, err = src.ExecContext(ctx, `DROP TABLE mining_btc_bars`); err != nil {
		return err
	}
	return src.Commit()
}

func (r *MiningPriceRecorder) pruneExpired(ctx context.Context) {
	if r == nil || r.db == nil {
		return
	}
	nowSec := r.now().UTC().Unix()
	_ = r.PrunePersistedBars(ctx, "10s", nowSec-priceRetention10sSec)
	for _, iv := range []string{"1m", "5m", "10m"} {
		_ = r.PrunePersistedBars(ctx, iv, nowSec-priceRetentionDefaultSec)
	}
	for _, iv := range []string{"1h", "1d"} {
		_ = r.PrunePersistedBars(ctx, iv, nowSec-priceRetentionLongSec)
	}
}

func (r *MiningPriceRecorder) SetFeedConfigOverride(cfg *marketdata.BTCUSDFeedConfig) {
	r.mu.Lock()
	r.overrideCfg = cfg
	r.mu.Unlock()
}

func (r *MiningPriceRecorder) IsRunning() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	running := r.running && !r.closed
	r.mu.RUnlock()
	return running
}

// Start creates and starts a fresh BTCUSDFeed instance unless already running.
func (r *MiningPriceRecorder) Start(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed || r.running {
		r.mu.Unlock()
		return
	}
	var cfg marketdata.BTCUSDFeedConfig
	if r.overrideCfg != nil {
		cfg = *r.overrideCfg
	}
	cfg.FixtureMode = r.fixture || cfg.FixtureMode
	if cfg.Now == nil {
		cfg.Now = r.now
	}
	if cfg.WSHTTP == nil && r.httpClient != nil {
		cfg.WSHTTP = r.httpClient
	}
	if cfg.Transport == nil && r.httpClient != nil && r.httpClient.Transport != nil {
		cfg.Transport = r.httpClient.Transport
	}
	cfg.LoadBars = func(c context.Context, interval string, limit int) ([]marketdata.Candle, error) {
		bars, err := r.LoadPersistedBars(c, interval, limit)
		if err != nil {
			return nil, err
		}
		out := make([]marketdata.Candle, len(bars))
		for i, b := range bars {
			out[i] = marketdata.Candle{Time: b.Time, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume}
		}
		return out, nil
	}
	cfg.UpsertBars = func(c context.Context, interval string, bars []marketdata.Candle, source string) error {
		in := make([]CandleBar, len(bars))
		for i, b := range bars {
			in[i] = CandleBar{Time: b.Time, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume}
		}
		return r.UpsertPersistedBars(c, interval, in, source)
	}
	cfg.PruneBars = func(c context.Context, interval string, cutoffTsSec int64) error {
		return r.PrunePersistedBars(c, interval, cutoffTsSec)
	}
	if cfg.HasActiveConsumers == nil {
		cfg.HasActiveConsumers = r.hasActiveConsumers
	}

	feed := marketdata.NewBTCUSDFeed(cfg)
	fwdCtx, cancel := context.WithCancel(context.Background())
	r.feed = feed
	r.feedCancel = cancel
	r.running = true
	r.fwdWG.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.fwdWG.Done()
		ch, unsub := feed.Subscribe()
		defer unsub()
		for {
			select {
			case <-fwdCtx.Done():
				return
			case tick, ok := <-ch:
				if !ok {
					return
				}
				r.broadcastTick(tick)
			}
		}
	}()
	_ = ctx
}

// Stop halts the underlying BTCUSDFeed and all exchange WebSocket/REST loops cleanly.
// Cached bars remain stored in mining/prices.sqlite and Start() can be called again later.
func (r *MiningPriceRecorder) Stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if !r.running {
		r.mu.Unlock()
		return
	}
	r.running = false
	feed := r.feed
	cancel := r.feedCancel
	r.feed = nil
	r.feedCancel = nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if feed != nil {
		feed.Close()
	}
	r.fwdWG.Wait()
}

func (r *MiningPriceRecorder) Close() error {
	if r == nil {
		return nil
	}
	r.Stop()
	r.mu.Lock()
	r.closed = true
	for ch := range r.subs {
		close(ch)
		delete(r.subs, ch)
	}
	r.mu.Unlock()
	if r.db != nil {
		sqliteutil.UnregisterDB(r.db)
		return r.db.Close()
	}
	return nil
}

func (r *MiningPriceRecorder) broadcastTick(tick marketdata.USDQuoteTick) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for ch := range r.subs {
		select {
		case ch <- tick:
		default:
			latest := tick
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- latest:
			default:
			}
		}
	}
}

// Subscribe registers a listener without starting the underlying feed while dormant.
func (r *MiningPriceRecorder) Subscribe() (<-chan marketdata.USDQuoteTick, func()) {
	ch := make(chan marketdata.USDQuoteTick, 32)
	if r == nil {
		close(ch)
		return ch, func() {}
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	r.subs[ch] = struct{}{}
	r.mu.Unlock()
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			r.mu.Lock()
			if _, ok := r.subs[ch]; ok {
				delete(r.subs, ch)
				close(ch)
			}
			r.mu.Unlock()
		})
	}
	return ch, unsub
}

func (r *MiningPriceRecorder) touchRead() {
	if r != nil {
		r.lastReadAtMs.Store(r.now().UTC().UnixMilli())
	}
}

func (r *MiningPriceRecorder) hasActiveConsumers() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	hasSubs := len(r.subs) > 0
	r.mu.RUnlock()
	if hasSubs {
		return true
	}
	lastRead := r.lastReadAtMs.Load()
	return lastRead > 0 && r.now().UTC().UnixMilli()-lastRead <= int64(2*time.Minute/time.Millisecond)
}

func (r *MiningPriceRecorder) CurrentTick() (marketdata.USDQuoteTick, bool) {
	if r == nil {
		return marketdata.USDQuoteTick{}, false
	}
	r.touchRead()
	r.mu.RLock()
	running := r.running
	feed := r.feed
	r.mu.RUnlock()
	if !running || feed == nil {
		return marketdata.USDQuoteTick{}, false
	}
	return feed.CurrentTick()
}

func (r *MiningPriceRecorder) refreshBarsCountLocked(ctx context.Context) int64 {
	if r == nil || r.db == nil {
		return 0
	}
	var cnt int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM mining_price_bars`).Scan(&cnt); err == nil {
		r.barsStored = cnt
		r.barsCountValid = true
		return cnt
	}
	return r.barsStored
}

func (r *MiningPriceRecorder) barsCount(ctx context.Context) int64 {
	if r == nil || r.db == nil {
		return 0
	}
	r.barsCountMu.Lock()
	defer r.barsCountMu.Unlock()
	if r.barsCountValid {
		return r.barsStored
	}
	return r.refreshBarsCountLocked(ctx)
}

func (r *MiningPriceRecorder) Snapshot(ctx context.Context) MiningRecorderStatus {
	if r == nil {
		return MiningRecorderStatus{ActiveFeed: "stopped", Connection: "stopped", Stale: true}
	}
	r.touchRead()
	r.mu.RLock()
	running := r.running && !r.closed
	feed := r.feed
	r.mu.RUnlock()
	count := r.barsCount(ctx)
	if !running || feed == nil {
		return MiningRecorderStatus{
			Running:    false,
			ActiveFeed: "stopped",
			Connection: "stopped",
			Stale:      true,
			BarsStored: count,
		}
	}
	snap := feed.Snapshot()
	return MiningRecorderStatus{
		Running:           true,
		ActiveFeed:        snap.ActiveFeed,
		Connection:        snap.Connection,
		Stale:             snap.Stale,
		LivePrice:         snap.LivePrice,
		Open10m:           snap.Open10m,
		MoveBps10m:        snap.MoveBps10m,
		BarsStored:        count,
		ConsensusAgreeing: snap.OracleAgreeing,
		OracleRefPriceUSD: snap.OracleRefPriceUSD,
	}
}

func (r *MiningPriceRecorder) GetCandles(ctx context.Context, interval string, limit int) (CandleResponse, error) {
	r.touchRead()
	iv, _ := normalizeCandleInterval(interval)
	r.mu.RLock()
	running := r.running && !r.closed
	feed := r.feed
	r.mu.RUnlock()
	if !running || feed == nil {
		bars, _ := r.LoadPersistedBars(ctx, iv, limit)
		if bars == nil {
			bars = []CandleBar{}
		}
		return CandleResponse{
			Interval:   iv,
			Symbol:     "BTC/USD",
			Source:     "stopped",
			ActiveFeed: "stopped",
			Connection: "stopped",
			Stale:      true,
			Fixture:    false,
			Candles:    bars,
		}, nil
	}
	bars, snap := feed.GetBars(ctx, iv, limit)
	out := make([]CandleBar, len(bars))
	for i, c := range bars {
		out[i] = CandleBar{Time: c.Time, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close, Volume: c.Volume}
	}
	return CandleResponse{
		Interval:          iv,
		Symbol:            "BTC/USD",
		Source:            snap.Source,
		ActiveFeed:        snap.ActiveFeed,
		Connection:        snap.Connection,
		Stale:             snap.Stale,
		Fixture:           snap.Fixture,
		ObservedAtMs:      snap.ObservedAtMs,
		LivePrice:         snap.LivePrice,
		Bid:               snap.Bid,
		Ask:               snap.Ask,
		Change24hPct:      snap.Change24hPct,
		Volume24h:         snap.Volume24h,
		High24h:           snap.High24h,
		Low24h:            snap.Low24h,
		OracleRefPriceUSD: snap.OracleRefPriceUSD,
		OracleAgreeing:    snap.OracleAgreeing,
		Candles:           out,
	}, nil
}

func (r *MiningPriceRecorder) LiveQuote(ctx context.Context) (float64, float64, int, bool, bool) {
	if r == nil {
		return 0, 0, 0, true, false
	}
	r.touchRead()
	r.mu.RLock()
	running := r.running && !r.closed
	feed := r.feed
	r.mu.RUnlock()
	if !running || feed == nil {
		return 0, 0, 0, true, false
	}
	snap := feed.Snapshot()
	if snap.Stale || snap.LivePrice <= 0 {
		return snap.Open10m, snap.LivePrice, snap.MoveBps10m, true, false
	}
	openP := snap.Open10m
	if openP <= 0 {
		openP = snap.LivePrice
	}
	return math.Round(openP*100) / 100, math.Round(snap.LivePrice*100) / 100, snap.MoveBps10m, false, true
}

func (r *MiningPriceRecorder) LoadPersistedBars(ctx context.Context, rawInterval string, limit int) ([]CandleBar, error) {
	if r == nil || r.db == nil {
		return nil, nil
	}
	iv, _ := normalizeCandleInterval(rawInterval)
	if limit <= 0 {
		limit = 720
	}
	if limit > 8760 {
		limit = 8760
	}
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ts_sec, open, high, low, close, volume
		 FROM mining_price_bars
		 WHERE interval = ?
		 ORDER BY ts_sec DESC
		 LIMIT ?`,
		iv, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CandleBar
	for rows.Next() {
		var b CandleBar
		if scanErr := rows.Scan(&b.Time, &b.Open, &b.High, &b.Low, &b.Close, &b.Volume); scanErr == nil && b.Close > 0 {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, rows.Err()
}

func (r *MiningPriceRecorder) UpsertPersistedBars(ctx context.Context, rawInterval string, bars []CandleBar, source string) error {
	if r == nil || r.db == nil || len(bars) == 0 {
		return nil
	}
	iv, _ := normalizeCandleInterval(rawInterval)
	nowSec := r.now().UTC().Unix()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(
		ctx,
		`INSERT INTO mining_price_bars (interval, ts_sec, open, high, low, close, volume, source, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(interval, ts_sec) DO UPDATE SET
			open = excluded.open,
			high = CASE WHEN excluded.high > mining_price_bars.high THEN excluded.high ELSE mining_price_bars.high END,
			low = CASE WHEN excluded.low > 0 AND (mining_price_bars.low <= 0 OR excluded.low < mining_price_bars.low) THEN excluded.low ELSE mining_price_bars.low END,
			close = excluded.close,
			volume = CASE WHEN excluded.volume > mining_price_bars.volume THEN excluded.volume ELSE mining_price_bars.volume END,
			source = excluded.source,
			updated_at = excluded.updated_at`,
	)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	var maxBarTs int64
	validBars := 0
	for _, b := range bars {
		if b.Time <= 0 || b.Open <= 0 || b.Close <= 0 {
			continue
		}
		if _, err := stmt.ExecContext(ctx, iv, b.Time, b.Open, b.High, b.Low, b.Close, b.Volume, source, nowSec); err != nil {
			_ = tx.Rollback()
			return err
		}
		validBars++
		if b.Time > maxBarTs {
			maxBarTs = b.Time
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if validBars > 0 {
		r.barsCountMu.Lock()
		if r.lastMaxBarTs == nil {
			r.lastMaxBarTs = make(map[string]int64, 6)
		}
		prevMax, seen := r.lastMaxBarTs[iv]
		if !seen || validBars > 1 || maxBarTs > prevMax {
			r.barsCountValid = false
		}
		if maxBarTs > prevMax {
			r.lastMaxBarTs[iv] = maxBarTs
		}
		r.barsCountMu.Unlock()
	}
	return nil
}

func (r *MiningPriceRecorder) PrunePersistedBars(ctx context.Context, rawInterval string, cutoffTsSec int64) error {
	if r == nil || r.db == nil || cutoffTsSec <= 0 {
		return nil
	}
	iv, _ := normalizeCandleInterval(rawInterval)
	res, err := r.db.ExecContext(ctx, `DELETE FROM mining_price_bars WHERE interval = ? AND ts_sec < ?`, iv, cutoffTsSec)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			r.barsCountMu.Lock()
			r.barsCountValid = false
			r.barsCountMu.Unlock()
		}
	}
	return err
}
