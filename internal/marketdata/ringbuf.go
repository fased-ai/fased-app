package marketdata

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxRingTrades       = 4096
	maxRingLiqs         = 500
	maxTrackedIntervals = 14
)

// IntervalCandle pairs an interval label with its latest rolled candle without heap allocation.
type IntervalCandle struct {
	Interval string
	Candle   Candle
}

type symbolBuffer struct {
	mu               sync.RWMutex
	venue            string
	canonSymbol      string
	trades           []TradeTick
	lastTradeWriteMs int64
	book             *OrderBookSnapshot
	bookUpdatedMs    int64
	candles          map[string][]Candle
	candlesUpdatedMs map[string]int64
	activeIntervals  map[string]int64
}

type shardKey struct {
	venue  string
	symbol string
}

// FeedCache stores sharded per-symbol ring buffers for live trades, immutable L2 books,
// liquidations, real-time rolled OHLCV bars, and per-venue allMids snapshots.
type FeedCache struct {
	mu            sync.RWMutex
	shards        map[shardKey]*symbolBuffer
	liqsMu        sync.RWMutex
	liqsByBase    map[string][]LiquidationEvent
	midsMu        sync.RWMutex
	midsByVenue   map[string]map[string]float64
	midsUpdatedMs map[string]int64
	now           func() time.Time
}

func newFeedCache(nowFn func() time.Time) *FeedCache {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &FeedCache{
		shards:        make(map[shardKey]*symbolBuffer),
		liqsByBase:    make(map[string][]LiquidationEvent),
		midsByVenue:   make(map[string]map[string]float64),
		midsUpdatedMs: make(map[string]int64),
		now:           nowFn,
	}
}

func canonicalShardKey(venue, symbol string) shardKey {
	v := strings.ToLower(strings.TrimSpace(venue))
	return shardKey{venue: v, symbol: strings.ToUpper(venueQuerySymbol(v, symbol))}
}

func (fc *FeedCache) shard(venue, symbol string, create bool) *symbolBuffer {
	// Zero-alloc fast lookup when caller already passes canonical venue + symbol (hot WS path).
	fc.mu.RLock()
	if sb, ok := fc.shards[shardKey{venue: venue, symbol: symbol}]; ok {
		fc.mu.RUnlock()
		return sb
	}
	key := canonicalShardKey(venue, symbol)
	sb, ok := fc.shards[key]
	fc.mu.RUnlock()
	if ok || !create {
		return sb
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if sb, ok = fc.shards[key]; ok {
		return sb
	}
	sb = &symbolBuffer{
		venue:            key.venue,
		canonSymbol:      venueQuerySymbol(venue, symbol),
		candles:          make(map[string][]Candle, 4),
		candlesUpdatedMs: make(map[string]int64, 4),
		activeIntervals:  map[string]int64{"1m": 60},
	}
	fc.shards[key] = sb
	if venue == key.venue && symbol != key.symbol {
		fc.shards[shardKey{venue: venue, symbol: symbol}] = sb
	}
	return sb
}

// MarkIntervalActive registers an interval to be rolled incrementally on every live trade tick.
// Inactive higher timeframes are computed lazily from 1m bars on GetCandles.
func (fc *FeedCache) MarkIntervalActive(venue, symbol, interval string) {
	if fc == nil {
		return
	}
	iv := strings.TrimSpace(interval)
	stepSec, ok := validIntervals[iv]
	if !ok {
		return
	}
	sb := fc.shard(venue, symbol, true)
	sb.mu.Lock()
	if sb.activeIntervals == nil {
		sb.activeIntervals = map[string]int64{"1m": 60}
	}
	sb.activeIntervals[iv] = stepSec
	sb.mu.Unlock()
}

func isDuplicateTailTrade(trades []TradeTick, t TradeTick) bool {
	start := len(trades) - 32
	if start < 0 {
		start = 0
	}
	for i := len(trades) - 1; i >= start; i-- {
		prev := trades[i]
		if t.ID != "" && prev.ID == t.ID && prev.Time == t.Time {
			return true
		}
		if t.ID == "" && prev.Time == t.Time && prev.Price == t.Price && prev.Size == t.Size && prev.Side == t.Side {
			return true
		}
	}
	return false
}

func applyTradeToCandleSlice(bars []Candle, stepSec int64, t TradeTick) ([]Candle, Candle) {
	tsSec := (t.Time / 1000 / stepSec) * stepSec
	if tsSec <= 0 {
		tsSec = stepSec
	}
	n := len(bars)
	if n > 0 && bars[n-1].Time == tsSec {
		c := bars[n-1]
		c.High = math.Max(c.High, t.Price)
		c.Low = math.Min(c.Low, t.Price)
		c.Close = t.Price
		c.Volume += t.Size
		if t.Side == "buy" {
			c.BuyVolume += t.Size
		} else {
			c.SellVolume += t.Size
		}
		c.Trades++
		bars[n-1] = c
		return bars, c
	}
	if n > 0 && tsSec < bars[n-1].Time {
		for i := n - 2; i >= 0 && i >= n-6; i-- {
			if bars[i].Time == tsSec {
				c := bars[i]
				c.High = math.Max(c.High, t.Price)
				c.Low = math.Min(c.Low, t.Price)
				c.Volume += t.Size
				if t.Side == "buy" {
					c.BuyVolume += t.Size
				} else {
					c.SellVolume += t.Size
				}
				c.Trades++
				bars[i] = c
				return bars, c
			}
		}
		return bars, bars[n-1]
	}
	c := Candle{
		Time:   tsSec,
		Open:   t.Price,
		High:   t.Price,
		Low:    t.Price,
		Close:  t.Price,
		Volume: t.Size,
		Trades: 1,
	}
	if t.Side == "buy" {
		c.BuyVolume = t.Size
	} else {
		c.SellVolume = t.Size
	}
	if len(bars) >= maxCandlesLimit {
		drop := len(bars) - maxCandlesLimit + 1
		copy(bars, bars[drop:])
		bars = bars[:maxCandlesLimit-1]
	}
	bars = append(bars, c)
	return bars, c
}

// AppendPriceTick rolls a price-only forming quote (e.g. Solana live Jupiter Price v3)
// into active in-memory interval candles without synthesizing fake trades or volume.
func (fc *FeedCache) AppendPriceTick(venue, symbol string, priceUSD float64, nowMs int64) (map[string]Candle, bool) {
	if !isFinitePositive(priceUSD) {
		return nil, false
	}
	sb := fc.shard(venue, symbol, true)
	if nowMs <= 0 {
		nowMs = fc.now().UTC().UnixMilli()
	}
	tick := TradeTick{
		Time:  nowMs,
		Price: priceUSD,
		Size:  0,
		Side:  "buy",
	}

	sb.mu.Lock()
	defer sb.mu.Unlock()
	if len(sb.activeIntervals) == 0 {
		sb.activeIntervals = map[string]int64{"1m": 60}
	}
	updated := make(map[string]Candle, len(sb.activeIntervals))
	for iv, stepSec := range sb.activeIntervals {
		prevBars := sb.candles[iv]
		prevN := len(prevBars)
		var prevTrades int64
		hadBucket := false
		if prevN > 0 && prevBars[prevN-1].Time == (tick.Time/1000/stepSec)*stepSec {
			prevTrades = prevBars[prevN-1].Trades
			hadBucket = true
		}
		bars, bar := applyTradeToCandleSlice(prevBars, stepSec, tick)
		if len(bars) > 0 && bars[len(bars)-1].Time == bar.Time {
			if hadBucket {
				bar.Trades = prevTrades
			} else {
				bar.Trades = 0
			}
			bars[len(bars)-1] = bar
		}
		sb.candles[iv] = bars
		sb.candlesUpdatedMs[iv] = nowMs
		updated[iv] = bar
	}
	return updated, true
}

// AppendTradeInto ingests a live trade tick, updates the trade ring buffer, and rolls
// only 1m + actively tracked interval candles into dst without heap allocations.
func (fc *FeedCache) AppendTradeInto(venue, symbol string, t TradeTick, dst *[maxTrackedIntervals]IntervalCandle) (int, bool) {
	if !isFinitePositive(t.Price) || !isFiniteNonNeg(t.Size) {
		return 0, false
	}
	sb := fc.shard(venue, symbol, true)
	nowMs := fc.now().UTC().UnixMilli()

	sb.mu.Lock()
	defer sb.mu.Unlock()
	if isDuplicateTailTrade(sb.trades, t) {
		return 0, false
	}
	if len(sb.trades) >= maxRingTrades {
		drop := len(sb.trades) - maxRingTrades + 1
		copy(sb.trades, sb.trades[drop:])
		sb.trades = sb.trades[:maxRingTrades-1]
	}
	sb.trades = append(sb.trades, t)
	if n := len(sb.trades); n >= 2 && sb.trades[n-1].Time < sb.trades[n-2].Time {
		for i := n - 1; i > 0 && sb.trades[i].Time < sb.trades[i-1].Time && n-i <= 16; i-- {
			sb.trades[i], sb.trades[i-1] = sb.trades[i-1], sb.trades[i]
		}
	}
	sb.lastTradeWriteMs = nowMs

	if len(sb.activeIntervals) == 0 {
		sb.activeIntervals = map[string]int64{"1m": 60}
	}
	count := 0
	for iv, stepSec := range sb.activeIntervals {
		bars, bar := applyTradeToCandleSlice(sb.candles[iv], stepSec, t)
		sb.candles[iv] = bars
		sb.candlesUpdatedMs[iv] = nowMs
		if dst != nil && count < len(dst) {
			dst[count] = IntervalCandle{Interval: iv, Candle: bar}
			count++
		}
	}
	return count, true
}

// AppendTrade ingests a live trade tick, updates the trade ring buffer, and rolls
// active interval candles, returning the updated candles keyed by interval.
func (fc *FeedCache) AppendTrade(venue, symbol string, t TradeTick) (map[string]Candle, bool) {
	var buf [maxTrackedIntervals]IntervalCandle
	n, ok := fc.AppendTradeInto(venue, symbol, t, &buf)
	if !ok {
		return nil, false
	}
	updated := make(map[string]Candle, n)
	for i := 0; i < n; i++ {
		updated[buf[i].Interval] = buf[i].Candle
	}
	return updated, true
}

// AppendTrades ingests a batch of trades in chronological order without synthesizing
// unbacked interval bars (used to warm the trade tape from REST backfills).
func (fc *FeedCache) AppendTrades(venue, symbol string, ticks []TradeTick) {
	if len(ticks) == 0 {
		return
	}
	sb := fc.shard(venue, symbol, true)
	nowMs := fc.now().UTC().UnixMilli()

	sorted := make([]TradeTick, 0, len(ticks))
	for _, t := range ticks {
		if isFinitePositive(t.Price) && isFiniteNonNeg(t.Size) {
			sorted = append(sorted, t)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Time < sorted[j].Time
	})

	sb.mu.Lock()
	defer sb.mu.Unlock()
	for _, t := range sorted {
		if isDuplicateTailTrade(sb.trades, t) {
			continue
		}
		if len(sb.trades) >= maxRingTrades {
			drop := len(sb.trades) - maxRingTrades + 1
			copy(sb.trades, sb.trades[drop:])
			sb.trades = sb.trades[:maxRingTrades-1]
		}
		sb.trades = append(sb.trades, t)
	}
	sb.lastTradeWriteMs = nowMs
}

// RecentTrades returns the most recent up-to-limit trades and the last write timestamp in ms.
func (fc *FeedCache) RecentTrades(venue, symbol string, limit int) ([]TradeTick, int64, bool) {
	sb := fc.shard(venue, symbol, false)
	if sb == nil {
		return nil, 0, false
	}
	sb.mu.RLock()
	defer sb.mu.RUnlock()
	if len(sb.trades) == 0 {
		return nil, 0, false
	}
	start := 0
	if limit > 0 && len(sb.trades) > limit {
		start = len(sb.trades) - limit
	}
	out := make([]TradeTick, len(sb.trades)-start)
	copy(out, sb.trades[start:])
	return out, sb.lastTradeWriteMs, true
}

// TradesInRange returns all buffered trades within [startMs, endMs].
func (fc *FeedCache) TradesInRange(venue, symbol string, startMs, endMs int64) []TradeTick {
	sb := fc.shard(venue, symbol, false)
	if sb == nil {
		return nil
	}
	sb.mu.RLock()
	defer sb.mu.RUnlock()
	if len(sb.trades) == 0 {
		return nil
	}
	out := make([]TradeTick, 0, 128)
	for _, t := range sb.trades {
		if t.Time >= startMs && t.Time <= endMs {
			out = append(out, t)
		}
	}
	return out
}

// SetOrderBook stores an immutable L2 snapshot in the symbol shard with zero slice cloning.
// Producers must treat Bids/Asks as immutable after calling SetOrderBook.
func (fc *FeedCache) SetOrderBook(venue, symbol string, snap OrderBookSnapshot) {
	sb := fc.shard(venue, symbol, true)
	nowMs := fc.now().UTC().UnixMilli()
	// Cap slice capacities to their lengths so downstream append cannot alias shared backing arrays.
	snap.Bids = snap.Bids[:len(snap.Bids):len(snap.Bids)]
	snap.Asks = snap.Asks[:len(snap.Asks):len(snap.Asks)]
	stored := snap
	sb.mu.Lock()
	sb.book = &stored
	sb.bookUpdatedMs = nowMs
	sb.mu.Unlock()
}

// GetOrderBook returns a zero-copy view of the immutable cached L2 book and last update time in ms.
// Callers must treat returned Bids/Asks slices as read-only.
func (fc *FeedCache) GetOrderBook(venue, symbol string, limit int) (OrderBookSnapshot, int64, bool) {
	sb := fc.shard(venue, symbol, false)
	if sb == nil {
		return OrderBookSnapshot{}, 0, false
	}
	sb.mu.RLock()
	defer sb.mu.RUnlock()
	if sb.book == nil {
		return OrderBookSnapshot{}, 0, false
	}
	snap := *sb.book
	if limit > 0 {
		if len(snap.Bids) > limit {
			snap.Bids = snap.Bids[:limit:limit]
		}
		if len(snap.Asks) > limit {
			snap.Asks = snap.Asks[:limit:limit]
		}
	}
	return snap, sb.bookUpdatedMs, true
}

// UpsertCandles merges REST/historical bars with any live WS-rolled tip bars and marks interval active.
func (fc *FeedCache) UpsertCandles(venue, symbol, interval string, bars []Candle) []Candle {
	if len(bars) == 0 {
		return nil
	}
	sb := fc.shard(venue, symbol, true)
	nowMs := fc.now().UTC().UnixMilli()

	sb.mu.Lock()
	defer sb.mu.Unlock()
	if stepSec, ok := validIntervals[interval]; ok {
		if sb.activeIntervals == nil {
			sb.activeIntervals = map[string]int64{"1m": 60}
		}
		sb.activeIntervals[interval] = stepSec
	}
	existing := sb.candles[interval]
	byTime := make(map[int64]Candle, len(existing)+len(bars))
	for _, c := range existing {
		byTime[c.Time] = c
	}
	for _, c := range bars {
		if prev, ok := byTime[c.Time]; ok && len(existing) > 0 && prev.Volume > c.Volume && c.Time == existing[len(existing)-1].Time {
			merged := c
			merged.High = math.Max(c.High, prev.High)
			merged.Low = math.Min(c.Low, prev.Low)
			merged.Close = prev.Close
			merged.Volume = prev.Volume
			merged.BuyVolume = math.Max(c.BuyVolume, prev.BuyVolume)
			merged.SellVolume = math.Max(c.SellVolume, prev.SellVolume)
			merged.Trades = maxInt64(c.Trades, prev.Trades)
			byTime[c.Time] = merged
			continue
		}
		byTime[c.Time] = c
	}
	merged := make([]Candle, 0, len(byTime))
	for _, c := range byTime {
		merged = append(merged, c)
	}
	sort.Slice(merged, func(i, j int) bool {
		return merged[i].Time < merged[j].Time
	})
	if len(merged) > maxCandlesLimit {
		merged = merged[len(merged)-maxCandlesLimit:]
	}
	sb.candles[interval] = merged
	sb.candlesUpdatedMs[interval] = nowMs

	out := make([]Candle, len(merged))
	copy(out, merged)
	return out
}

func aggregateCandlesFromBase(base []Candle, stepSec int64) []Candle {
	if len(base) == 0 || stepSec <= 0 {
		return nil
	}
	out := make([]Candle, 0, len(base)/2+1)
	for _, b := range base {
		bucket := (b.Time / stepSec) * stepSec
		if bucket <= 0 {
			bucket = stepSec
		}
		n := len(out)
		if n > 0 && out[n-1].Time == bucket {
			cur := out[n-1]
			cur.High = math.Max(cur.High, b.High)
			cur.Low = math.Min(cur.Low, b.Low)
			cur.Close = b.Close
			cur.Volume += b.Volume
			cur.BuyVolume += b.BuyVolume
			cur.SellVolume += b.SellVolume
			cur.Trades += b.Trades
			out[n-1] = cur
		} else {
			cur := b
			cur.Time = bucket
			out = append(out, cur)
		}
	}
	return out
}

// GetCandles returns a bounded copy of cached candles for (venue, symbol, interval).
// Higher timeframes that were not actively rolled on tick are aggregated lazily from 1m bars.
func (fc *FeedCache) GetCandles(venue, symbol, interval string, limit int) ([]Candle, int64, bool) {
	sb := fc.shard(venue, symbol, false)
	if sb == nil {
		return nil, 0, false
	}
	sb.mu.RLock()
	defer sb.mu.RUnlock()
	bars := sb.candles[interval]
	updatedMs := sb.candlesUpdatedMs[interval]
	if len(bars) == 0 {
		stepSec, ok := validIntervals[interval]
		if !ok || interval == "1m" || stepSec < 60 || stepSec%60 != 0 {
			return nil, 0, false
		}
		base := sb.candles["1m"]
		if len(base) == 0 {
			return nil, 0, false
		}
		bars = aggregateCandlesFromBase(base, stepSec)
		updatedMs = sb.candlesUpdatedMs["1m"]
		if len(bars) == 0 {
			return nil, 0, false
		}
		if limit > 0 && len(bars) > limit {
			bars = bars[len(bars)-limit:]
		}
		return bars, updatedMs, true
	}
	start := 0
	if limit > 0 && len(bars) > limit {
		start = len(bars) - limit
	}
	out := make([]Candle, len(bars)-start)
	copy(out, bars[start:])
	return out, updatedMs, true
}

// UpdateAllMids merges incoming venue mid prices into the cache and returns only the changed keys.
func (fc *FeedCache) UpdateAllMids(venue string, mids map[string]float64, nowMs int64) map[string]float64 {
	if fc == nil || len(mids) == 0 {
		return nil
	}
	v := strings.ToLower(strings.TrimSpace(venue))
	if nowMs <= 0 {
		nowMs = fc.now().UTC().UnixMilli()
	}
	fc.midsMu.Lock()
	defer fc.midsMu.Unlock()
	if fc.midsByVenue == nil {
		fc.midsByVenue = make(map[string]map[string]float64)
		fc.midsUpdatedMs = make(map[string]int64)
	}
	cur := fc.midsByVenue[v]
	if cur == nil {
		cur = make(map[string]float64, len(mids))
		fc.midsByVenue[v] = cur
	}
	var diff map[string]float64
	for coin, px := range mids {
		if !isFinitePositive(px) || coin == "" {
			continue
		}
		if prev, ok := cur[coin]; !ok || prev != px {
			cur[coin] = px
			if diff == nil {
				diff = make(map[string]float64, 16)
			}
			diff[coin] = px
		}
	}
	if len(diff) > 0 || fc.midsUpdatedMs[v] == 0 {
		fc.midsUpdatedMs[v] = nowMs
	}
	return diff
}

// GetAllMids returns a shallow copy of the cached venue mid prices and their update timestamp.
func (fc *FeedCache) GetAllMids(venue string) (map[string]float64, int64, bool) {
	if fc == nil {
		return nil, 0, false
	}
	v := strings.ToLower(strings.TrimSpace(venue))
	fc.midsMu.RLock()
	defer fc.midsMu.RUnlock()
	cur := fc.midsByVenue[v]
	if len(cur) == 0 {
		return nil, 0, false
	}
	out := make(map[string]float64, len(cur))
	for k, val := range cur {
		out[k] = val
	}
	return out, fc.midsUpdatedMs[v], true
}

// AppendLiquidation stores a live forced liquidation print in the per-base ring buffer.
func (fc *FeedCache) AppendLiquidation(ev LiquidationEvent) {
	if fc == nil || !isFinitePositive(ev.Price) || !isFinitePositive(ev.Size) {
		return
	}
	base := NormalizeBaseAsset(firstNonEmptyStr(ev.Base, ev.Symbol))
	ev.Base = base
	if ev.NotionalUSD <= 0 {
		ev.NotionalUSD = ev.Price * ev.Size
	}
	fc.liqsMu.Lock()
	defer fc.liqsMu.Unlock()
	if fc.liqsByBase == nil {
		fc.liqsByBase = make(map[string][]LiquidationEvent)
	}
	list := fc.liqsByBase[base]
	start := max(0, len(list)-64)
	for i := len(list) - 1; i >= start; i-- {
		prev := list[i]
		if ev.ID != "" && prev.ID == ev.ID {
			return
		}
		if ev.ID == "" && prev.Time == ev.Time && prev.Venue == ev.Venue && prev.Side == ev.Side && prev.Price == ev.Price && prev.Size == ev.Size {
			return
		}
	}
	if len(list) >= maxRingLiqs {
		drop := len(list) - maxRingLiqs + 1
		copy(list, list[drop:])
		list = list[:maxRingLiqs-1]
	}
	list = append(list, ev)
	fc.liqsByBase[base] = list
}

// GetLiquidations returns matching live liquidations ordered chronologically, capped to limit.
func (fc *FeedCache) GetLiquidations(base, venue string, fromMs, toMs int64, limit int) []LiquidationEvent {
	if fc == nil {
		return nil
	}
	normBase := NormalizeBaseAsset(base)
	normVenue := strings.ToLower(strings.TrimSpace(venue))
	fc.liqsMu.RLock()
	list := fc.liqsByBase[normBase]
	if len(list) == 0 {
		fc.liqsMu.RUnlock()
		return nil
	}
	out := make([]LiquidationEvent, 0, min(len(list), max(limit, 16)))
	for _, ev := range list {
		if normVenue != "" && !strings.EqualFold(ev.Venue, normVenue) {
			continue
		}
		if fromMs > 0 && ev.Time < fromMs {
			continue
		}
		if toMs > 0 && ev.Time > toMs {
			continue
		}
		out = append(out, ev)
	}
	fc.liqsMu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}
