package marketdata

import (
	"cmp"
	"errors"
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
	if limit > 0 {
		n = min(n, limit)
	}
	return r.copyRange(r.count-n, n)
}

// Copy a logical range from a nonempty ring without exposing its backing array.
func (r *ringBuf[T]) copyRange(start, count int) []T {
	out := make([]T, count)
	offset := (r.head + start) % len(r.buf)
	first := copy(out, r.buf[offset:])
	copy(out[first:], r.buf)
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
	tradeOrigins     []tradeOrigin // physical slots, allocated only for display or withheld prints
	lastTradeWriteMs int64
	book             *OrderBookSnapshot
	bookUpdatedMs    int64
	bookDepth        int // Requested REST coverage. Stream snapshots are independent of request limits.
	bookGeneration   uint64
	bookFloorMs      int64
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
	booksClosed  atomic.Bool
	bookSequence atomic.Uint64 // Unique across shard eviction and all invalidations.
	mu           sync.RWMutex
	shards       map[shardKey]*symbolBuffer
	liqsMu       sync.RWMutex
	liqsByBase   map[string]*ringBuf[LiquidationEvent]
	midsMu       sync.RWMutex
	midsByVenue  map[string]venueMids
	now          func() time.Time
}

func newFeedCache(nowFn func() time.Time) *FeedCache {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &FeedCache{
		shards:      make(map[shardKey]*symbolBuffer),
		liqsByBase:  make(map[string]*ringBuf[LiquidationEvent]),
		midsByVenue: make(map[string]venueMids),
		now:         nowFn,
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
		sb.lastAccessMs.Store(nowMs)
		fc.mu.RUnlock()
		return sb
	}
	key := canonicalShardKey(venue, symbol)
	sb, ok := fc.shards[key]
	if ok {
		sb.lastAccessMs.Store(nowMs)
	}
	fc.mu.RUnlock()
	if ok || !create {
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
		bookGeneration:   fc.bookSequence.Add(1),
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

// EvictIdleShards removes idle symbols and expired, unleased candle intervals
// on symbols still in use. Only whole symbols count toward the return value.
func (fc *FeedCache) EvictIdleShards(maxIdle time.Duration) int {
	if fc == nil || maxIdle <= 0 {
		return 0
	}
	nowMs := fc.now().UTC().UnixMilli()
	fc.mu.Lock()
	evicted := fc.evictIdleShardsLocked(nowMs, maxIdle)
	remaining := make([]*symbolBuffer, 0, len(fc.shards))
	for _, sb := range fc.shards {
		remaining = append(remaining, sb)
	}
	fc.mu.Unlock()

	// Scheduled maintenance only. Never hold the global lock while waiting
	// for an active chart to finish a history merge.
	cutoff := nowMs - maxIdle.Milliseconds()
	for _, sb := range remaining {
		sb.mu.Lock()
		for iv, updated := range sb.candlesUpdatedMs {
			if updated < cutoff && iv != "1m" && sb.intervalRefs[iv] == 0 {
				delete(sb.candles, iv)
				delete(sb.candlesUpdatedMs, iv)
			}
		}
		sb.mu.Unlock()
	}
	return evicted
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
	if !ok {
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
			if iv != "1m" {
				delete(sb.activeIntervals, iv)
			}
		}
	}
}

// Use the same event-time and ID order as replay. Without a provider ID,
// distinguish prints by their observed values, never by arrival order.
func compareTrades(a, b TradeTick) int {
	if a.Time != b.Time {
		return cmp.Compare(a.Time, b.Time)
	}
	if a.ID != b.ID {
		return cmp.Compare(a.ID, b.ID)
	}
	if a.ID != "" && a.ID != "0" {
		return 0
	}
	return cmp.Or(cmp.Compare(a.Price, b.Price), cmp.Compare(a.Size, b.Size), cmp.Compare(a.Side, b.Side))
}

func validTrade(t TradeTick, nowMs int64) bool {
	return t.Time > 0 && t.Time <= nowMs && isFinitePositive(t.Price) && isFiniteNonNeg(t.Size)
}

var errStaleTrade = errors.New("trade outside live freshness window")

func conflictingPrints(a, b TradeTick) bool {
	return a.Price != b.Price || a.Size != b.Size || a.Side != b.Side
}

type tradeOrigin uint8

const (
	livePrint tradeOrigin = iota
	displayPrint
	withheldPrint
)

// A REST display read can arrive before the matching socket frame. Keep the
// admission state in the same bounded slots as the tape, never in the payload.
func (sb *symbolBuffer) insertTrade(t TradeTick, source tradeOrigin) (int, error) {
	r := sb.trades
	n := r.len()
	i := n
	if last, ok := r.last(); ok && compareTrades(last, t) >= 0 {
		i = sort.Search(n, func(i int) bool { return compareTrades(r.at(i), t) >= 0 })
		old := r.at(i)
		if compareTrades(old, t) == 0 {
			slot := (r.head + i) % r.cap
			if conflictingPrints(old, t) {
				if sb.tradeOrigins != nil && sb.tradeOrigins[slot] == displayPrint {
					sb.tradeOrigins[slot] = withheldPrint
				}
				return -1, errConflictingTrade
			}
			if source != livePrint || sb.tradeOrigins == nil || sb.tradeOrigins[slot] != displayPrint {
				return -1, nil
			}
			sb.tradeOrigins[slot] = livePrint
			r.set(i, t)
			return i, nil
		}
		if i == 0 && n == r.cap {
			return -1, nil
		}
	}
	if source != livePrint && sb.tradeOrigins == nil {
		sb.tradeOrigins = make([]tradeOrigin, r.cap)
	}
	if n == r.cap {
		i--
	}
	r.push(t)
	for j := r.len() - 1; j > i; j-- {
		r.set(j, r.at(j-1))
		if sb.tradeOrigins != nil {
			sb.tradeOrigins[(r.head+j)%r.cap] = sb.tradeOrigins[(r.head+j-1)%r.cap]
		}
	}
	if i != r.len()-1 {
		r.set(i, t)
	}
	if sb.tradeOrigins != nil {
		sb.tradeOrigins[(r.head+i)%r.cap] = source
	}
	return i, nil
}

func applyTradeToCandleRing(bars *ringBuf[Candle], stepSec int64, t TradeTick, receivedMs int64, first, last, quote bool) (*ringBuf[Candle], Candle) {
	if bars == nil {
		bars = newRingBuf[Candle](maxCandlesLimit)
	}
	observed := max(t.Time, receivedMs) / 1000
	ts := candleStart(t.Time/1000, stepSec)
	n := bars.len()
	i := n
	for i > 0 && bars.at(i-1).Time >= ts {
		i--
	}
	var c Candle
	if i < n && bars.at(i).Time == ts {
		c = bars.at(i)
		// Preserve the provider's endpoints on a historical wick correction
		// when there are no other retained prints for this bucket.
		if first && !last {
			c.Open = t.Price
		}
		if last && (i == n-1 || !first) {
			c.Close = t.Price
		}
		c.High = math.Max(c.High, t.Price)
		c.Low = math.Min(c.Low, t.Price)
	} else {
		if i == 0 && n == bars.cap {
			return bars, Candle{}
		}
		c = Candle{Time: ts, Open: t.Price, Close: t.Price, High: t.Price, Low: t.Price}
		if n == bars.cap {
			i--
		}
		bars.push(c)
		for j := bars.len() - 1; j > i; j-- {
			bars.set(j, bars.at(j-1))
		}
	}
	c.AvailableAt = max(c.AvailableAt, observed)
	c.Volume += t.Size
	if t.Side == "buy" {
		c.BuyVolume += t.Size
	} else if t.Side == "sell" {
		c.SellVolume += t.Size
	}
	if !quote {
		c.Trades++
	}
	bars.set(i, c)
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
		bars, bar := applyTradeToCandleRing(sb.candles[iv], stepSec, tick, nowMs, false, true, true)
		if bar.Time == 0 {
			continue
		}
		sb.candles[iv] = bars
		sb.candlesUpdatedMs[iv] = nowMs
		updated[iv] = bar
	}
	return updated, true
}

// AppendTradeInto ingests a live trade tick, appends an in-order tick in O(1),
// and rolls only 1m + actively tracked interval candles into dst without heap allocations.
func (fc *FeedCache) AppendTradeInto(venue, symbol string, t TradeTick, dst *[maxTrackedIntervals]IntervalCandle) (int, bool) {
	n, ok, _ := fc.appendTradeInto(venue, symbol, t, dst, 0)
	return n, ok
}

func (fc *FeedCache) appendTradeInto(venue, symbol string, t TradeTick, dst *[maxTrackedIntervals]IntervalCandle, earliest int64) (int, bool, error) {
	nowMs := fc.now().UTC().UnixMilli()
	if !validTrade(t, nowMs) || venue == "" || symbol == "" {
		return 0, false, nil
	}
	sb := fc.shard(venue, symbol, true)
	sb.mu.Lock()
	defer sb.mu.Unlock()
	i, err := sb.insertTrade(t, livePrint)
	if i < 0 {
		return 0, false, err
	}
	if t.Time < earliest {
		if sb.tradeOrigins == nil {
			sb.tradeOrigins = make([]tradeOrigin, sb.trades.cap)
		}
		sb.tradeOrigins[(sb.trades.head+i)%sb.trades.cap] = withheldPrint
		return 0, false, errStaleTrade
	}
	sb.lastTradeWriteMs = nowMs

	// Only other observations that rolled bars can determine open/close.
	prev, next := i-1, i+1
	if sb.tradeOrigins != nil {
		for prev >= 0 && sb.tradeOrigins[(sb.trades.head+prev)%sb.trades.cap] != livePrint {
			prev--
		}
		for next < sb.trades.len() && sb.tradeOrigins[(sb.trades.head+next)%sb.trades.cap] != livePrint {
			next++
		}
	}
	if len(sb.activeIntervals) == 0 {
		sb.activeIntervals = map[string]int64{"1m": 60}
	}
	count := 0
	for iv, stepSec := range sb.activeIntervals {
		bucket := candleStart(t.Time/1000, stepSec)
		first := prev < 0 || sb.trades.at(prev).Time/1000 < bucket
		last := next == sb.trades.len() || sb.trades.at(next).Time/1000 >= bucket+stepSec
		bars, bar := applyTradeToCandleRing(sb.candles[iv], stepSec, t, nowMs, first, last, false)
		if bar.Time == 0 {
			continue
		}
		sb.candles[iv] = bars
		sb.candlesUpdatedMs[iv] = nowMs
		if dst != nil && count < len(dst) {
			dst[count] = IntervalCandle{Interval: iv, Candle: bar}
			count++
		}
	}
	return count, true, nil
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

// Warm the tape from already validated, ordered REST prints without synthesizing bars.
func (fc *FeedCache) appendOrderedTrades(venue, symbol string, ticks []TradeTick, received int64) error {
	sb := fc.shard(venue, symbol, true)
	sb.mu.Lock()
	defer sb.mu.Unlock()
	for _, t := range ticks {
		if i, err := sb.insertTrade(t, displayPrint); err != nil {
			return err
		} else if i >= 0 {
			sb.lastTradeWriteMs = received
		}
	}
	return nil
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
	// The upper bound includes every trade at endMs, including ties
	// on opposite sides of the physical wrap.
	count := n - idx
	if sb.trades.at(n-1).Time > endMs {
		count = sort.Search(count, func(i int) bool {
			return sb.trades.at(idx+i).Time > endMs
		})
	}
	return sb.trades.copyRange(idx, count)
}

// SetOrderBook stores an immutable L2 snapshot in the symbol shard with zero slice cloning.
// Producers must treat Bids/Asks as immutable after calling SetOrderBook.
func (fc *FeedCache) SetOrderBook(venue, symbol string, snap OrderBookSnapshot) {
	fc.setBook(venue, symbol, snap, nil, 0)
}

func (fc *FeedCache) bookEpoch(venue, symbol string) uint64 {
	// Reserve an identity before dispatch, including a cold REST miss.
	sb := fc.shard(venue, symbol, true)
	sb.mu.RLock()
	defer sb.mu.RUnlock()
	return sb.bookGeneration
}

// Called with the shard locked. Record the invalidated time separately
// because even a new HTTP request can return the previous observation.
func (fc *FeedCache) invalidateBook(sb *symbolBuffer, through int64) {
	sb.bookFloorMs = max(sb.bookFloorMs, through)
	sb.bookGeneration = fc.bookSequence.Add(1)
	sb.book = nil
}

// Retiring the last listener must not create a shard or discard an
// independent REST sample.
func (fc *FeedCache) releaseStreamBook(venue, symbol string) {
	if sb := fc.shard(venue, symbol, false); sb != nil {
		sb.mu.Lock()
		defer sb.mu.Unlock()
		// Retire pending recovery reads even when the last stream frame
		// was a gap and no replacement book has arrived yet.
		if sb.book != nil && sb.bookDepth == 0 {
			fc.invalidateBook(sb, max(sb.book.Time, fc.now().UnixMilli()-1))
		}
	}
}

// A deeper read may extend a sampled book, but must agree on every
// overlapping price and quantity for the same observation.
func conflictsWithBook(old, next *OrderBookSnapshot) bool {
	if old.Sequence > 0 && next.Sequence > 0 {
		if next.Sequence != old.Sequence {
			return next.Sequence < old.Sequence
		}
		if next.Time != old.Time || len(next.Bids) != len(old.Bids) || len(next.Asks) != len(old.Asks) {
			return true
		}
	} else if next.Time != old.Time {
		return false
	}
	for i, side := range [][]OrderBookLevel{old.Bids, old.Asks} {
		other := next.Bids
		if i == 1 {
			other = next.Asks
		}
		for j := range min(len(side), len(other)) {
			if side[j].Price != other[j].Price || side[j].Size != other[j].Size {
				return true
			}
		}
	}
	return false
}

func (b OrderBookSnapshot) predatesGap(floor int64) bool {
	return floor > 0 && (b.Time <= floor || b.streamSeedMs > 0 && b.streamSeedMs <= floor)
}

// A gap invalidates cached REST responses and any read started before it.
func (fc *FeedCache) setBook(venue, symbol string, snap OrderBookSnapshot, expected *uint64, depth int) bool {
	// A late worker must not recreate an evicted shard.
	sb := fc.shard(venue, symbol, expected == nil)
	if sb == nil {
		return false
	}
	nowMs := fc.now().UTC().UnixMilli()
	// Cap slice capacities to their lengths so downstream append cannot alias shared backing arrays.
	snap.Bids = snap.Bids[:len(snap.Bids):len(snap.Bids)]
	snap.Asks = snap.Asks[:len(snap.Asks):len(snap.Asks)]
	stored := snap
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if fc.booksClosed.Load() || (expected != nil && sb.bookGeneration != *expected) {
		return false
	}
	if snap.Source == "sequence-gap" {
		sb.bookGeneration = fc.bookSequence.Add(1)
		// A second outage can precede the first successful recovery.
		// Even a newly issued request must respect the latest gap.
		sb.bookFloorMs = max(sb.bookFloorMs, snap.Time-1)
		if old := sb.book; old != nil && old.Source != "sequence-gap" && old.Time <= nowMs {
			sb.bookFloorMs = max(sb.bookFloorMs, old.Time)
		}
	} else if expected != nil {
		if stored.predatesGap(sb.bookFloorMs) {
			return false
		}
		if old := sb.book; old != nil && old.Source != "sequence-gap" && old.Time <= nowMs {
			if stored.Time < old.Time {
				return false
			}
			if conflictsWithBook(old, &stored) {
				// A concurrent REST depth upgrade must also retire the
				// disputed shallower result, including in-flight readers.
				fc.invalidateBook(sb, max(old.Time, stored.Time))
				return false
			}
		}
	}
	sb.bookDepth = depth
	sb.book = &stored
	sb.bookUpdatedMs = nowMs
	return true
}

// GetOrderBook returns a zero-copy view of the immutable cached L2 book and last update time in ms.
// Callers must treat returned Bids/Asks slices as read-only.
func (fc *FeedCache) GetOrderBook(venue, symbol string, limit int) (OrderBookSnapshot, int64, bool) {
	return fc.getOrderBook(venue, symbol, limit, false)
}

func (fc *FeedCache) getOrderBook(venue, symbol string, limit int, decision bool) (OrderBookSnapshot, int64, bool) {
	sb := fc.shard(venue, symbol, false)
	if sb == nil {
		return OrderBookSnapshot{}, 0, false
	}
	sb.mu.RLock()
	defer sb.mu.RUnlock()
	if fc.booksClosed.Load() || sb.book == nil || sb.book.Source == "sequence-gap" || sb.bookDepth > 0 && (limit > sb.bookDepth || sb.book.Quality == "incomplete") {
		return OrderBookSnapshot{}, 0, false
	}
	updated := sb.bookUpdatedMs
	// A delayed REST result cannot buy another freshness window at receipt.
	// Stream observations must still pass through validation without substitution.
	if decision && sb.bookDepth > 0 {
		updated = min(updated, sb.book.Time)
	}
	return sb.book.limited(limit), updated, true
}

// Service responses and stream messages must not expose the cached levels
// used by executable quotes. One allocation holds both independent sides.
func (snap OrderBookSnapshot) detached() OrderBookSnapshot {
	n := len(snap.Bids)
	levels := make([]OrderBookLevel, n+len(snap.Asks))
	copy(levels, snap.Bids)
	copy(levels[n:], snap.Asks)
	if snap.Bids != nil {
		snap.Bids = levels[:n:n]
	}
	if snap.Asks != nil {
		snap.Asks = levels[n:]
	}
	return snap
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

	// replaceAll owns a copy. Only detach a truncated result to avoid
	// keeping the discarded prefix alive through the caller.
	if len(byTime) > len(merged) {
		out := make([]Candle, len(merged))
		copy(out, merged)
		return out
	}
	return merged
}

func aggregateCandlesFromRing(base *ringBuf[Candle], stepSec int64) []Candle {
	n := base.len()
	if n == 0 || stepSec <= 0 {
		return nil
	}
	out := make([]Candle, 0, rollupCapacity(base.at(0).Time, base.at(n-1).Time, stepSec, n))
	for i := 0; i < n; i++ {
		b := base.at(i)
		out = appendRollup(out, b, max(stepSec, candleStart(b.Time, stepSec)))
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

type midsVersion struct {
	generation uint64 // changes on disconnect and last release
	revision   uint64 // changes on every live observation
}

type venueMids struct {
	version midsVersion
	covered int64 // Start of partial coverage or last complete observation.
	updated int64
	prices  map[string]midPrice
	full    bool
}
type midPrice struct {
	price        float64
	liveRevision uint64 // zero while the price is only an HTTP seed
}

func (fc *FeedCache) currentMidsGeneration(v string, expected midsVersion) bool {
	fc.midsMu.RLock()
	defer fc.midsMu.RUnlock()
	return fc.midsByVenue[v].version.generation == expected.generation
}

func (fc *FeedCache) invalidateMids(v string) {
	fc.midsMu.Lock()
	defer fc.midsMu.Unlock()
	if fc.midsByVenue == nil {
		return
	}
	fc.midsByVenue[v] = venueMids{version: midsVersion{generation: fc.midsByVenue[v].version.generation + 1}}
}

// UpdateAllMids returns only live changes. An HTTP seed cannot consume the
// first genuine observation of the same price.
func (fc *FeedCache) UpdateAllMids(venue string, mids map[string]float64, nowMs int64) map[string]float64 {
	if fc == nil || len(mids) == 0 {
		return nil
	}
	if nowMs <= 0 {
		nowMs = fc.now().UnixMilli()
	}
	diff, _ := fc.mergeMids(strings.ToLower(strings.TrimSpace(venue)), mids, nowMs, nil, false)
	return diff
}

func (fc *FeedCache) mergeMids(v string, mids map[string]float64, now int64, expected *midsVersion, full bool) (map[string]float64, bool) {
	fc.midsMu.Lock()
	defer fc.midsMu.Unlock()
	if fc.midsByVenue == nil {
		fc.midsByVenue = make(map[string]venueMids)
	}
	state := fc.midsByVenue[v]
	if expected != nil && state.version.generation != expected.generation {
		return nil, false
	}
	if state.prices == nil {
		state.prices = make(map[string]midPrice, len(mids))
	}
	var diff map[string]float64
	observed := 0
	for coin, px := range mids {
		if coin == "" || !isFinitePositive(px) {
			continue
		}
		prev := state.prices[coin]
		if expected != nil {
			// Protect only symbols observed since the request began. An
			// update in one market must not freeze unrelated stale prices.
			if prev.liveRevision > expected.revision {
				continue
			}
			observed++
			if prev.price != px {
				state.prices[coin] = midPrice{price: px}
			}
			continue
		}
		observed++
		state.prices[coin] = midPrice{price: px, liveRevision: state.version.revision + 1}
		if prev.liveRevision != 0 && prev.price == px {
			continue
		}
		if diff == nil {
			diff = make(map[string]float64, 16)
		}
		diff[coin] = px
	}
	if observed == 0 {
		return nil, false
	}
	// Even an unchanged live observation supersedes an earlier HTTP read.
	// A partial heartbeat alone cannot refresh the rest of the venue.
	if expected == nil {
		state.version.revision++
		// After reconnect the first live frame starts the partial window.
		// Later deltas cannot postpone the missing snapshot indefinitely.
		if state.covered == 0 || (state.full && observed == len(state.prices) && len(diff) > 0) {
			state.covered = now
		}
	} else {
		// A new seed cannot refresh symbols missing from its response.
		// Preserve only observations made after this request began.
		for coin, price := range state.prices {
			if _, ok := mids[coin]; !ok && price.liveRevision <= expected.revision {
				delete(state.prices, coin)
			}
		}
		state.covered = now
		state.full = full
	}
	if expected != nil || len(diff) > 0 {
		state.updated = max(state.updated, now)
	}
	fc.midsByVenue[v] = state
	return diff, true
}

// Pass zero for an unconditional snapshot. On a stale lookup only the
// version is needed to coordinate the refresh.
func (fc *FeedCache) midsSnapshot(v string, freshAt int64) (AllMidsPayload, midsVersion) {
	if fc == nil {
		return AllMidsPayload{}, midsVersion{}
	}
	fc.midsMu.RLock()
	defer fc.midsMu.RUnlock()
	state := fc.midsByVenue[v]
	if len(state.prices) == 0 || freshAt != 0 && (freshAt < state.updated || freshAt-state.covered >= 5000) {
		return AllMidsPayload{}, state.version
	}
	out := make(map[string]float64, len(state.prices))
	for coin, value := range state.prices {
		out[coin] = value.price
	}
	// A single timestamp describes the entire map. A newer live price
	// must not advance the reported age of untouched prices.
	return AllMidsPayload{Venue: v, Timestamp: state.covered, Mids: out, Full: state.full}, state.version
}

// GetAllMids returns an independent copy of the cached venue prices.
func (fc *FeedCache) GetAllMids(venue string) (map[string]float64, int64, bool) {
	m, _ := fc.midsSnapshot(strings.ToLower(strings.TrimSpace(venue)), 0)
	return m.Mids, m.Timestamp, len(m.Mids) > 0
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
