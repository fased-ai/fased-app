package wenmining

import (
	"context"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/onchain"
)

func normalizeCandleInterval(raw string) (string, int64) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "10s":
		return "10s", 10
	case "1m":
		return "1m", 60
	case "5m":
		return "5m", 300
	case "1h":
		return "1h", 3600
	case "1d":
		return "1d", 86400
	default:
		return "10m", onchain.WENMiningRoundIntervalSec
	}
}

// GetCandles returns BTC/USD candles synced to 10m WEN mining round slots.
// In live mode, it strictly fails closed (stale=true, zero fabricated prices)
// whenever free public USD feeds are unavailable; deterministic fixture bars
// are emitted ONLY when e.fixture is true.
// knownRuntimeEpoch returns the cached ledger runtime epoch (Unix seconds) without triggering RPC calls.
func (e *Engine) knownRuntimeEpoch() int64 {
	if e == nil {
		return 0
	}
	e.cacheMu.RLock()
	defer e.cacheMu.RUnlock()
	for _, cached := range e.globalCache {
		if cached.data.Runtime != nil && cached.data.Runtime.Epoch > 0 {
			return cached.data.Runtime.Epoch
		}
	}
	return 0
}

// ledgerSlotForUnix converts a Unix bar timestamp to a ledger-relative round slot using the active
// runtime epoch ((ts - epoch) / 600), falling back to ts/600 only when no live runtime epoch is known.
func (e *Engine) ledgerSlotForUnix(tsSec int64) uint64 {
	if tsSec <= 0 {
		return 0
	}
	if epoch := e.knownRuntimeEpoch(); epoch > 0 {
		if tsSec < epoch {
			return 0
		}
		return uint64((tsSec - epoch) / onchain.WENMiningRoundIntervalSec)
	}
	return uint64(tsSec / onchain.WENMiningRoundIntervalSec)
}

func (e *Engine) GetCandles(ctx context.Context, rawInterval string, limit int) (CandleResponse, error) {
	interval, stepSec := normalizeCandleInterval(rawInterval)
	if limit <= 0 || limit > 720 {
		limit = 120
	}

	if e.fixture {
		bars := e.deterministicCandles(ctx, stepSec, limit)
		livePrice := 0.0
		if len(bars) > 0 {
			livePrice = bars[len(bars)-1].Close
		}
		return CandleResponse{
			Interval:     interval,
			Symbol:       "BTC/USD",
			Source:       "fixture",
			ActiveFeed:   "fixture",
			Connection:   "connected",
			Stale:        false,
			Fixture:      true,
			ObservedAtMs: e.now().UTC().UnixMilli(),
			LivePrice:    livePrice,
			Candles:      bars,
		}, nil
	}

	if fp := e.getFeedProvider(); fp != nil {
		resp, err := fp.GetCandles(ctx, interval, limit)
		if err == nil {
			resp.Interval = interval
			resp.Symbol = "BTC/USD"
			resp.Fixture = false
			if resp.Candles == nil {
				resp.Candles = []CandleBar{}
			}
			for i := range resp.Candles {
				resp.Candles[i].RoundSlot = e.ledgerSlotForUnix(resp.Candles[i].Time)
			}
			if resp.Source == "" {
				if resp.Stale {
					resp.Source = "unavailable"
				} else if resp.ActiveFeed != "" {
					resp.Source = resp.ActiveFeed
				} else {
					resp.Source = "kraken"
				}
			}
			return resp, nil
		}
	}

	if e.candleProvider != nil {
		if live, src, err := e.candleProvider(ctx, interval, limit); err == nil && len(live) > 0 {
			for i := range live {
				live[i].RoundSlot = e.ledgerSlotForUnix(live[i].Time)
			}
			if src == "" {
				src = "marketdata"
			}
			return CandleResponse{
				Interval:     interval,
				Symbol:       "BTC/USD",
				Source:       src,
				ActiveFeed:   src,
				Connection:   "connected",
				Stale:        false,
				Fixture:      false,
				ObservedAtMs: e.now().UTC().UnixMilli(),
				LivePrice:    live[len(live)-1].Close,
				Candles:      live,
			}, nil
		}
	}

	// Live mode fail-closed: return persisted SQLite bars marked stale (or empty)
	// rather than fabricating synthetic $94,250 sine-wave prices.
	cached, _ := e.LoadPersistedBars(ctx, interval, limit)
	if cached == nil {
		cached = []CandleBar{}
	}
	for i := range cached {
		cached[i].RoundSlot = e.ledgerSlotForUnix(cached[i].Time)
	}
	return CandleResponse{
		Interval:   interval,
		Symbol:     "BTC/USD",
		Source:     "unavailable",
		ActiveFeed: "unavailable",
		Connection: "disconnected",
		Stale:      true,
		Fixture:    false,
		Candles:    cached,
	}, nil
}

// LoadPersistedBars reads recent BTC/USD OHLCV bars from mining/prices.sqlite in ascending timestamp order.
func (e *Engine) LoadPersistedBars(ctx context.Context, rawInterval string, limit int) ([]CandleBar, error) {
	if e != nil && e.priceRecorder != nil {
		return e.priceRecorder.LoadPersistedBars(ctx, rawInterval, limit)
	}
	return nil, nil
}

// UpsertPersistedBars atomically persists live or backfilled BTC/USD bars into mining/prices.sqlite.
func (e *Engine) UpsertPersistedBars(ctx context.Context, rawInterval string, bars []CandleBar, source string) error {
	if e != nil && e.priceRecorder != nil {
		return e.priceRecorder.UpsertPersistedBars(ctx, rawInterval, bars, source)
	}
	return nil
}

// PrunePersistedBars removes expired persisted bars older than cutoffTsSec.
func (e *Engine) PrunePersistedBars(ctx context.Context, rawInterval string, cutoffTsSec int64) error {
	if e != nil && e.priceRecorder != nil {
		return e.priceRecorder.PrunePersistedBars(ctx, rawInterval, cutoffTsSec)
	}
	return nil
}

func (e *Engine) deterministicCandles(ctx context.Context, stepSec int64, limit int) []CandleBar {
	nowSec := e.now().UTC().Unix()
	alignedEnd := (nowSec / stepSec) * stepSec
	streak, _ := e.ListStreak(ctx, 48)
	streakBySlot := make(map[uint64]StreakEntry, len(streak))
	for _, s := range streak {
		streakBySlot[s.RoundSlot] = s
	}

	out := make([]CandleBar, 0, limit)
	price := 94250.0
	for i := limit - 1; i >= 0; i-- {
		ts := alignedEnd - int64(i)*stepSec
		slot := e.ledgerSlotForUnix(ts)
		wave := math.Sin(float64(ts)/900.0)*42.0 + math.Cos(float64(ts)/310.0)*18.0
		open := math.Round((price+wave)*100) / 100
		delta := math.Sin(float64(ts+stepSec)/420.0)*36.0 + math.Cos(float64(i)*0.7)*14.0
		var win *uint8
		if st, ok := streakBySlot[slot]; ok {
			delta = open * (float64(st.MoveBps) / 10000.0)
			r := st.WinningRange
			win = &r
		}
		closeP := math.Round((open+delta)*100) / 100
		spread := math.Max(12.0, math.Abs(delta)*0.45+16.0)
		high := math.Round((math.Max(open, closeP)+spread)*100) / 100
		low := math.Round((math.Min(open, closeP)-spread*0.85)*100) / 100
		moveBps := 0
		if open > 0 {
			moveBps = int(math.Round(((closeP - open) / open) * 10000.0))
		}
		vol := math.Round((12.5+math.Abs(delta)*0.45)*100) / 100
		out = append(out, CandleBar{
			Time:         ts,
			Open:         open,
			High:         high,
			Low:          low,
			Close:        closeP,
			Volume:       vol,
			RoundSlot:    slot,
			MoveBps:      moveBps,
			WinningRange: win,
		})
		price = closeP
	}
	return out
}
