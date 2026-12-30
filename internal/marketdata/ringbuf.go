package marketdata

import (
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxRingTrades           = 4096
	maxRingLiqs             = 500
	maxTrackedIntervals     = 14
	autoEvictShardThreshold = 256
	defaultShardIdleMaxAge  = 30 * time.Minute
)

// IntervalCandle pairs an interval label with its latest rolled candle without heap allocation.
type IntervalCandle struct {
	Interval string
	Candle   Candle
}

// ringBuf is a fixed-capacity circular buffer with O(1) push and zero slice-shift copies.
type ringBuf[T any] struct {
	buf   []T
	head  int
	count int
	cap   int
}

func newRingBuf[T any](capacity int) *ringBuf[T] {
	if capacity <= 0 {
		capacity = 1
	}
	return &ringBuf[T]{cap: capacity}
}

func (r *ringBuf[T]) len() int {
	if r == nil {
		return 0
	}
	return r.count
}

func (r *ringBuf[T]) at(i int) T {
	return r.buf[(r.head+i)%len(r.buf)]
}

func (r *ringBuf[T]) set(i int, v T) {
	r.buf[(r.head+i)%len(r.buf)] = v
}

func (r *ringBuf[T]) last() (T, bool) {
	var zero T
	if r == nil || r.count == 0 {
		return zero, false
	}
	return r.at(r.count - 1), true
}

func (r *ringBuf[T]) setLast(v T) {
	if r == nil || r.count == 0 {
		return
	}
	r.set(r.count-1, v)
}

func (r *ringBuf[T]) push(v T) {
	if r.count < r.cap {
		if len(r.buf) < r.cap {
			// Grow lazily until reaching full ring capacity; head is 0 while growing.
			r.buf = append(r.buf, v)
			r.count++
			return
		}
		idx := (r.head + r.count) % r.cap
		r.buf[idx] = v
		r.count++
		return
	}
	// Ring is full: overwrite oldest slot at head and advance head in O(1).
	r.buf[r.head] = v
	r.head = (r.head + 1) % len(r.buf)
}

func (r *ringBuf[T]) tail(limit int) []T {
	if r == nil || r.count == 0 {
		return nil
	}
	n := r.count
	start := 0
	if limit > 0 && n > limit {
		start = n - limit
		n = limit
	}
	out := make([]T, n)
	bufLen := len(r.buf)
	physStart := (r.head + start) % bufLen
	first := bufLen - physStart
	if first >= n {
		copy(out, r.buf[physStart:physStart+n])
		return out
	}
	copy(out, r.buf[physStart:])
	copy(out[first:], r.buf[:n-first])
	return out
}

func (r *ringBuf[T]) replaceAll(items []T) {
	if len(items) > r.cap {
		items = items[len(items)-r.cap:]
	}
	out := make([]T, len(items))
	copy(out, items)
	r.buf = out
	r.head = 0
	r.count = len(out)
}

type symbolBuffer struct {
	mu               sync.RWMutex
	venue            string
	canonSymbol      string
	lastAccessMs     atomic.Int64
	trades           *ringBuf[TradeTick]
	lastTradeWriteMs int64
	book             *OrderBookSnapshot
	bookUpdatedMs    int64
	bookDepth        int // Requested REST coverage. Stream snapshots are independent of request limits.
	bookGeneration   uint64
	candles          map[string]*ringBuf[Candle]
	candlesUpdatedMs map[string]int64
	activeIntervals  map[string]int64
	intervalRefs     map[string]int
}

type shardKey struct {
	venue  string
	symbol string
}

// FeedCache stores sharded per-symbol circular ring buffers for live trades, immutable L2 books,
// liquidations, real-time rolled OHLCV bars, and per-venue allMids snapshots.
type FeedCache struct {
	mu            sync.RWMutex
	shards        map[shardKey]*symbolBuffer
	liqsMu        sync.RWMutex
	liqsByBase    map[string]*ringBuf[LiquidationEvent]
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
		liqsByBase:    make(map[string]*ringBuf[LiquidationEvent]),
		midsByVenue:   make(map[string]map[string]float64),
		midsUpdatedMs: make(map[string]int64),
		now:           nowFn,
	}
}

// Market tickers have aliases, while mint and pool addresses can be case-sensitive.
func feedSymbol(v, symbol string) string {
	key := venueQuerySymbol(v, symbol)
	if v == VenueSolana || v == VenueDEX {
		return key
	}
	return strings.ToUpper(key)
}

func canonicalShardKey(venue, symbol string) shardKey {
	v := strings.ToLower(strings.TrimSpace(venue))
	return shardKey{venue: v, symbol: feedSymbol(v, symbol)}
}

func (fc *FeedCache) shard(venue, symbol string, create bool) *symbolBuffer {
	nowMs := fc.now().UTC().UnixMilli()
	// Zero-alloc fast lookup when caller already passes canonical venue + symbol (hot WS path).
	fc.mu.RLock()
	if sb, ok := fc.shards[shardKey{venue: venue, symbol: symbol}]; ok {
		fc.mu.RUnlock()
		sb.lastAccessMs.Store(nowMs)
		return sb
	}
	key := canonicalShardKey(venue, symbol)
	sb, ok := fc.shards[key]
	fc.mu.RUnlock()
	if ok || !create {
		if sb != nil {
			sb.lastAccessMs.Store(nowMs)
		}
		return sb
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	if sb, ok = fc.shards[key]; ok {
		sb.lastAccessMs.Store(nowMs)
		return sb
	}
	if len(fc.shards) >= autoEvictShardThreshold {
		fc.evictIdleShardsLocked(nowMs, defaultShardIdleMaxAge)
	}
	sb = &symbolBuffer{
		venue:            key.venue,
		canonSymbol:      venueQuerySymbol(venue, symbol),
		trades:           newRingBuf[TradeTick](maxRingTrades),
		candles:          make(map[string]*ringBuf[Candle], 4),
		candlesUpdatedMs: make(map[string]int64, 4),
		activeIntervals:  map[string]int64{"1m": 60},
	}
	sb.lastAccessMs.Store(nowMs)
	fc.shards[key] = sb
	if venue == key.venue && symbol != key.symbol {
		fc.shards[shardKey{venue: venue, symbol: symbol}] = sb
	}
	return sb
}

func (fc *FeedCache) evictIdleShardsLocked(nowMs int64, maxIdle time.Duration) int {
	if maxIdle <= 0 || len(fc.shards) == 0 {
		return 0
	}
	cutoff := nowMs - maxIdle.Milliseconds()
	evictedSet := make(map[*symbolBuffer]struct{})
	for k, sb := range fc.shards {
		if sb == nil || sb.lastAccessMs.Load() < cutoff {
			if sb != nil {
				sb.mu.RLock()
				active := len(sb.intervalRefs) > 0
				sb.mu.RUnlock()
				if active {
					continue
				}
			}
			if sb != nil {
				evictedSet[sb] = struct{}{}
			}
			delete(fc.shards, k)
		}
	}
	return len(evictedSet)
}

// EvictIdleShards removes per-symbol ring buffer shards untouched for longer than maxIdle.
func (fc *FeedCache) EvictIdleShards(maxIdle time.Duration) int {
	if fc == nil || maxIdle <= 0 {
		return 0
	}
	nowMs := fc.now().UTC().UnixMilli()
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.evictIdleShardsLocked(nowMs, maxIdle)
}

// ShardCount returns the count of unique live symbolBuffer instances currently cached.
func (fc *FeedCache) ShardCount() int {
	if fc == nil {
		return 0
	}
	fc.mu.RLock()
	defer fc.mu.RUnlock()
	seen := make(map[*symbolBuffer]struct{}, len(fc.shards))
	for _, sb := range fc.shards {
		if sb != nil {
			seen[sb] = struct{}{}
		}
	}
	return len(seen)
}

// Higher timeframes run only while subscribed. The base minute is always active.
func (fc *FeedCache) acquireInterval(venue, symbol, iv string) func() {
	step, ok := validIntervals[iv]
	if !ok || iv == "1m" {
		return func() {}
	}
	sb := fc.shard(venue, symbol, true)
	sb.mu.Lock()
	if sb.intervalRefs == nil {
		sb.intervalRefs = make(map[string]int)
	}
	sb.intervalRefs[iv]++
	sb.activeIntervals[iv] = step
	sb.mu.Unlock()
	return func() {
		sb.mu.Lock()
		defer sb.mu.Unlock()
		sb.intervalRefs[iv]--
		if sb.intervalRefs[iv] == 0 {
			delete(sb.intervalRefs, iv)
			delete(sb.activeIntervals, iv)
		}
	}
}

func isDuplicateTailTrade(trades *ringBuf[TradeTick], t TradeTick) bool {
	n := trades.len()
	if n == 0 {
		return false
	}
	start := n - 32
	if start < 0 {
		start = 0
	}
	for i := n - 1; i >= start; i-- {
		prev := trades.at(i)
		if t.ID != "" && prev.ID == t.ID && prev.Time == t.Time {
			return true
		}
		if t.ID == "" && prev.Time == t.Time && prev.Price == t.Price && prev.Size == t.Size && prev.Side == t.Side {
			return true
		}
	}
	return false
}

func applyTradeToCandleRing(bars *ringBuf[Candle], stepSec int64, t TradeTick, receivedMs int64) (*ringBuf[Candle], Candle) {
	if bars == nil {
		bars = newRingBuf[Candle](maxCandlesLimit)
	}
	// Late trades may revise a wick, but never before their receipt.
	observed := max(t.Time, receivedMs) / 1000
	tsSec := (t.Time / 1000 / stepSec) * stepSec
	if tsSec <= 0 {
		tsSec = stepSec
	}
	n := bars.len()
	if n > 0 {
		last := bars.at(n - 1)
		if last.Time == tsSec {
			c := last
			c.AvailableAt = max(c.AvailableAt, observed)
			c.High = math.Max(c.High, t.Price)
			c.Low = math.Min(c.Low, t.Price)
			c.Close = t.Price
			c.Volume += t.Size
			if t.Side == "buy" {
				c.BuyVolume += t.Size
			} else if t.Side == "sell" {
				c.SellVolume += t.Size
			}
			c.Trades++
			bars.set(n-1, c)
			return bars, c
		}
		if tsSec < last.Time {
			for i := n - 2; i >= 0 && i >= n-6; i-- {
				cand := bars.at(i)
				if cand.Time == tsSec {
					c := cand
					c.AvailableAt = max(c.AvailableAt, observed)
					c.High = math.Max(c.High, t.Price)
					c.Low = math.Min(c.Low, t.Price)
					c.Volume += t.Size
					if t.Side == "buy" {
						c.BuyVolume += t.Size
					} else if t.Side == "sell" {
						c.SellVolume += t.Size
					}
					c.Trades++
					bars.set(i, c)
					return bars, c
				}
			}
			return bars, last
		}
	}
	c := Candle{
		Time:        tsSec,
		AvailableAt: observed,
		Open:        t.Price,
		High:        t.Price,
		Low:         t.Price,
		Close:       t.Price,
		Volume:      t.Size,
		Trades:      1,
	}
	if t.Side == "buy" {
		c.BuyVolume = t.Size
	} else if t.Side == "sell" {
		c.SellVolume = t.Size
	}
	bars.push(c)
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
		var prevTrades int64
		hadBucket := false
		if last, ok := prevBars.last(); ok && last.Time == (tick.Time/1000/stepSec)*stepSec {
			prevTrades = last.Trades
			hadBucket = true
		}
		bars, bar := applyTradeToCandleRing(prevBars, stepSec, tick, nowMs)
		if last, ok := bars.last(); ok && last.Time == bar.Time {
			if hadBucket {
				bar.Trades = prevTrades
			} else {
				bar.Trades = 0
			}
			bars.setLast(bar)
		}
		sb.candles[iv] = bars
		sb.candlesUpdatedMs[iv] = nowMs
		updated[iv] = bar
	}
	return updated, true
}

// AppendTradeInto ingests a live trade tick, updates the circular trade ring buffer in O(1),
// and rolls only 1m + actively tracked interval candles into dst without heap allocations.
func (fc *FeedCache) AppendTradeInto(venue, symbol string, t TradeTick, dst *[maxTrackedIntervals]IntervalCandle) (int, bool) {
	if !isFinitePositive(t.Price) || !isFiniteNonNeg(t.Size) {
		return 0, false
	}
	sb := fc.shard(venue, symbol, true)
	nowMs := fc.now().UTC().UnixMilli()

	sb.mu.Lock()
	defer sb.mu.Unlock()
	if sb.trades == nil {
		sb.trades = newRingBuf[TradeTick](maxRingTrades)
	}
	if isDuplicateTailTrade(sb.trades, t) {
		return 0, false
	}
	sb.trades.push(t)
	if n := sb.trades.len(); n >= 2 && sb.trades.at(n-1).Time < sb.trades.at(n-2).Time {
		for i := n - 1; i > 0 && sb.trades.at(i).Time < sb.trades.at(i-1).Time && n-i <= 16; i-- {
			a, b := sb.trades.at(i), sb.trades.at(i-1)
			sb.trades.set(i, b)
			sb.trades.set(i-1, a)
		}
	}
	sb.lastTradeWriteMs = nowMs

	if len(sb.activeIntervals) == 0 {
		sb.activeIntervals = map[string]int64{"1m": 60}
	}
	count := 0
	for iv, stepSec := range sb.activeIntervals {
		bars, bar := applyTradeToCandleRing(sb.candles[iv], stepSec, t, nowMs)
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
	if sb.trades == nil {
		sb.trades = newRingBuf[TradeTick](maxRingTrades)
	}
	for _, t := range sorted {
		if isDuplicateTailTrade(sb.trades, t) {
			continue
		}
		sb.trades.push(t)
		if n := sb.trades.len(); n >= 2 && sb.trades.at(n-1).Time < sb.trades.at(n-2).Time {
			for i := n - 1; i > 0 && sb.trades.at(i).Time < sb.trades.at(i-1).Time && n-i <= 16; i-- {
				a, b := sb.trades.at(i), sb.trades.at(i-1)
				sb.trades.set(i, b)
				sb.trades.set(i-1, a)
			}
		}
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
	if sb.trades.len() == 0 {
		return nil, 0, false
	}
	return sb.trades.tail(limit), sb.lastTradeWriteMs, true
}

// TradesInRange returns all buffered trades within [startMs, endMs] using binary search.
func (fc *FeedCache) TradesInRange(venue, symbol string, startMs, endMs int64) []TradeTick {
	sb := fc.shard(venue, symbol, false)
	if sb == nil || endMs < startMs {
		return nil
	}
	sb.mu.RLock()
	defer sb.mu.RUnlock()
	n := sb.trades.len()
	if n == 0 {
		return nil
	}
	idx := sort.Search(n, func(i int) bool {
		return sb.trades.at(i).Time >= startMs
	})
	if idx >= n {
		return nil
	}
	// Back up slightly if small out-of-order timestamps sit just before idx.
	scanStart := idx
	for scanStart > 0 && idx-scanStart < 16 && sb.trades.at(scanStart-1).Time >= startMs {
		scanStart--
	}
	out := make([]TradeTick, 0, min(n-scanStart, 128))
	for i := scanStart; i < n; i++ {
		t := sb.trades.at(i)
		if t.Time > endMs {
			break
		}
		if t.Time >= startMs {
			out = append(out, t)
		}
	}
	return out
}

// SetOrderBook stores an immutable L2 snapshot in the symbol shard with zero slice cloning.
// Producers must treat Bids/Asks as immutable after calling SetOrderBook.
func (fc *FeedCache) SetOrderBook(venue, symbol string, snap OrderBookSnapshot) {
	fc.setBook(venue, symbol, snap, nil, 0)
}

func (fc *FeedCache) bookEpoch(venue, symbol string) uint64 {
	sb := fc.shard(venue, symbol, false)
	if sb == nil {
		return 0
	}
	sb.mu.RLock()
	defer sb.mu.RUnlock()
	return sb.bookGeneration
}

// A gap invalidates cached REST responses and any read started before it.
func (fc *FeedCache) setBook(venue, symbol string, snap OrderBookSnapshot, expected *uint64, depth int) bool {
	sb := fc.shard(venue, symbol, true)
	nowMs := fc.now().UTC().UnixMilli()
	// Cap slice capacities to their lengths so downstream append cannot alias shared backing arrays.
	snap.Bids = snap.Bids[:len(snap.Bids):len(snap.Bids)]
	snap.Asks = snap.Asks[:len(snap.Asks):len(snap.Asks)]
	stored := snap
	sb.mu.Lock()
	if expected != nil && sb.bookGeneration != *expected {
		sb.mu.Unlock()
		return false
	}
	if snap.Source == "sequence-gap" {
		sb.bookGeneration++
	}
	if expected != nil && sb.book != nil && sb.book.Source != "sequence-gap" && sb.book.Time > stored.Time && sb.book.Time <= nowMs {
		sb.mu.Unlock()
		return false
	}
	sb.bookDepth = depth
	sb.book = &stored
	sb.bookUpdatedMs = nowMs
	sb.mu.Unlock()
	return true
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
	if sb.book == nil || sb.book.Source == "sequence-gap" || sb.bookDepth > 0 && (limit > sb.bookDepth || sb.book.Quality == "incomplete") {
		return OrderBookSnapshot{}, 0, false
	}
	return sb.book.limited(limit), sb.bookUpdatedMs, true
}

func (snap OrderBookSnapshot) limited(limit int) OrderBookSnapshot {
	if limit > 0 {
		if len(snap.Bids) > limit {
			snap.Bids = snap.Bids[:limit:limit]
		}
		if len(snap.Asks) > limit {
			snap.Asks = snap.Asks[:limit:limit]
		}
	}
	return snap
}

// UpsertCandles merges REST/historical bars with any live WS-rolled tip bars without subscribing to live updates.
func (fc *FeedCache) UpsertCandles(venue, symbol, interval string, bars []Candle) []Candle {
	if len(bars) == 0 {
		return nil
	}
	sb := fc.shard(venue, symbol, true)
	nowMs := fc.now().UTC().UnixMilli()

	sb.mu.Lock()
	defer sb.mu.Unlock()
	existingRing := sb.candles[interval]
	existingLen := existingRing.len()
	var lastExistingTime int64
	if last, ok := existingRing.last(); ok {
		lastExistingTime = last.Time
	}
	byTime := make(map[int64]Candle, existingLen+len(bars))
	for i := 0; i < existingLen; i++ {
		c := existingRing.at(i)
		byTime[c.Time] = c
	}
	for _, c := range bars {
		prev := byTime[c.Time]
		c.AvailableAt = max(prev.AvailableAt, c.AvailableAt)
		if existingLen > 0 && prev.Volume > c.Volume && c.Time == lastExistingTime {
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
	if existingRing == nil {
		existingRing = newRingBuf[Candle](maxCandlesLimit)
		sb.candles[interval] = existingRing
	}
	existingRing.replaceAll(merged)
	sb.candlesUpdatedMs[interval] = nowMs

	out := make([]Candle, len(merged))
	copy(out, merged)
	return out
}

func aggregateCandlesFromRing(base *ringBuf[Candle], stepSec int64) []Candle {
	n := base.len()
	if n == 0 || stepSec <= 0 {
		return nil
	}
	out := make([]Candle, 0, rollupCapacity(base.at(0).Time, base.at(n-1).Time, stepSec, n))
	for i := 0; i < n; i++ {
		b := base.at(i)
		out = appendRollup(out, b, max(stepSec, b.Time/stepSec*stepSec))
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
	if bars.len() == 0 {
		stepSec, ok := validIntervals[interval]
		if !ok || interval == "1m" || stepSec < 60 || stepSec%60 != 0 {
			return nil, 0, false
		}
		base := sb.candles["1m"]
		if base.len() == 0 {
			return nil, 0, false
		}
		agg := aggregateCandlesFromRing(base, stepSec)
		updatedMs = sb.candlesUpdatedMs["1m"]
		if len(agg) == 0 {
			return nil, 0, false
		}
		if limit > 0 && len(agg) > limit {
			agg = agg[len(agg)-limit:]
		}
		return agg, updatedMs, true
	}
	return bars.tail(limit), updatedMs, true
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

// AppendLiquidation stores a live forced liquidation print in the per-base circular ring buffer.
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
		fc.liqsByBase = make(map[string]*ringBuf[LiquidationEvent])
	}
	ring := fc.liqsByBase[base]
	if ring == nil {
		ring = newRingBuf[LiquidationEvent](maxRingLiqs)
		fc.liqsByBase[base] = ring
	}
	n := ring.len()
	start := max(0, n-64)
	for i := n - 1; i >= start; i-- {
		prev := ring.at(i)
		if ev.ID != "" && prev.ID == ev.ID {
			return
		}
		if ev.ID == "" && prev.Time == ev.Time && prev.Venue == ev.Venue && prev.Side == ev.Side && prev.Price == ev.Price && prev.Size == ev.Size {
			return
		}
	}
	ring.push(ev)
}

// GetLiquidations returns matching live liquidations ordered chronologically, capped to limit.
func (fc *FeedCache) GetLiquidations(base, venue string, fromMs, toMs int64, limit int) []LiquidationEvent {
	if fc == nil {
		return nil
	}
	normBase := NormalizeBaseAsset(base)
	normVenue := strings.ToLower(strings.TrimSpace(venue))
	fc.liqsMu.RLock()
	ring := fc.liqsByBase[normBase]
	n := ring.len()
	if n == 0 {
		fc.liqsMu.RUnlock()
		return nil
	}
	out := make([]LiquidationEvent, 0, min(n, max(limit, 16)))
	for i := 0; i < n; i++ {
		ev := ring.at(i)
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
