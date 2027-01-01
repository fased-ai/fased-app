package marketdata

import (
	"cmp"
	"slices"
	"sort"
	"sync"
)

// --- Shared mutable L2 orderbook delta helper (with snapshot-before-delta gate) ---

type l2BookState struct {
	mu          sync.Mutex
	bids        map[float64]float64
	asks        map[float64]float64
	initialized bool
	lastSeq     int64
	verified    bool
	nonceBased  bool
	snapshotSeq int64
	snapshotMs  int64
}

func newL2BookState() *l2BookState {
	return &l2BookState{
		bids: make(map[float64]float64),
		asks: make(map[float64]float64),
	}
}

func (b *l2BookState) reset() {
	b.mu.Lock()
	clear(b.bids)
	clear(b.asks)
	b.initialized = false
	b.lastSeq = 0
	b.snapshotMs = 0
	b.verified = false
	b.mu.Unlock()
}

func (b *l2BookState) resetSnapshot(seq int64) {
	b.mu.Lock()
	clear(b.bids)
	clear(b.asks)
	b.initialized = true
	b.lastSeq = seq
	b.verified = false
	b.mu.Unlock()
}

func (b *l2BookState) pruneSideLocked(side map[float64]float64, keepTop int, descending bool) {
	if len(side) <= keepTop {
		return
	}
	prices := make([]float64, 0, len(side))
	for px := range side {
		prices = append(prices, px)
	}
	if descending {
		sort.Slice(prices, func(i, j int) bool { return prices[i] > prices[j] })
	} else {
		sort.Slice(prices, func(i, j int) bool { return prices[i] < prices[j] })
	}
	for _, px := range prices[keepTop:] {
		delete(side, px)
	}
}

func (b *l2BookState) seedSnapshotLevels(bids, asks []OrderBookLevel, seq int64) {
	b.mu.Lock()
	clear(b.bids)
	clear(b.asks)
	b.initialized = true
	b.lastSeq = seq
	b.verified = false
	for _, lv := range bids {
		if lv.Price > 0 && lv.Size > 0 {
			b.bids[lv.Price] = lv.Size
		}
	}
	for _, lv := range asks {
		if lv.Price > 0 && lv.Size > 0 {
			b.asks[lv.Price] = lv.Size
		}
	}
	if len(b.bids) > maxL2BookLevels {
		b.pruneSideLocked(b.bids, maxL2BookLevels, true)
	}
	if len(b.asks) > maxL2BookLevels {
		b.pruneSideLocked(b.asks, maxL2BookLevels, false)
	}
	b.mu.Unlock()
}

func (b *l2BookState) applyPairs(bidsPairs, asksPairs [][2]float64) {
	b.mu.Lock()
	b.applyPairsLocked(bidsPairs, asksPairs)
	b.mu.Unlock()
}

func (b *l2BookState) applyPairsLocked(bidsPairs, asksPairs [][2]float64) {
	for _, lv := range bidsPairs {
		if lv[0] <= 0 {
			continue
		}
		if lv[1] <= 0 {
			delete(b.bids, lv[0])
		} else {
			b.bids[lv[0]] = lv[1]
		}
	}
	for _, lv := range asksPairs {
		if lv[0] <= 0 {
			continue
		}
		if lv[1] <= 0 {
			delete(b.asks, lv[0])
		} else {
			b.asks[lv[0]] = lv[1]
		}
	}
	// Hysteresis prune: trim far-from-BBO levels once side exceeds 2x cap (400 -> top 200).
	if len(b.bids) > maxL2BookLevels*2 {
		b.pruneSideLocked(b.bids, maxL2BookLevels, true)
	}
	if len(b.asks) > maxL2BookLevels*2 {
		b.pruneSideLocked(b.asks, maxL2BookLevels, false)
	}

}

func (b *l2BookState) snapshot(venue, symbol string, tsMs int64, maxLevels int) OrderBookSnapshot {
	if maxLevels <= 0 {
		maxLevels = 25
	}
	b.mu.Lock()
	// Keep the full mutable depth off the immutable display snapshot.
	// Sorting stays outside the lock and only visible levels escape.
	var bidBuf, askBuf [2 * maxL2BookLevels]OrderBookLevel
	bids := bidBuf[:0]
	for px, sz := range b.bids {
		if sz > 0 {
			bids = append(bids, OrderBookLevel{Price: px, Size: sz})
		}
	}
	asks := askBuf[:0]
	for px, sz := range b.asks {
		if sz > 0 {
			asks = append(asks, OrderBookLevel{Price: px, Size: sz})
		}
	}
	seq, seed, verified := int64(0), int64(0), false
	if venue == VenueLighter || venue == VenueLighterTestnet {
		seq, seed, verified = b.lastSeq, b.snapshotMs, b.verified
	}
	b.mu.Unlock()

	slices.SortFunc(bids, func(a, b OrderBookLevel) int { return cmp.Compare(b.Price, a.Price) })
	slices.SortFunc(asks, func(a, b OrderBookLevel) int { return cmp.Compare(a.Price, b.Price) })
	visible := func(levels []OrderBookLevel) ([]OrderBookLevel, float64) {
		out := make([]OrderBookLevel, min(len(levels), maxLevels))
		var total float64
		for i := range out {
			total += levels[i].Size
			out[i] = levels[i]
			out[i].Total = total
		}
		return out, total
	}
	bidLevels, runBid := visible(bids)
	askLevels, runAsk := visible(asks)

	if (venue == VenueLighter || venue == VenueLighterTestnet) && (!isFinitePositive(runBid) || !isFinitePositive(runAsk)) {
		return OrderBookSnapshot{Venue: venue, Symbol: symbol, Source: "sequence-gap", Time: tsMs}
	}
	book := buildOrderBookSnapshot(venue, symbol, tsMs, bidLevels, askLevels, venue)
	book.Sequence = seq
	book.streamSeedMs = seed
	if verified {
		book.Quality = "sequence-verified"
	}
	return book
}

func parseStringLevelPairs(pairs [][]string) [][2]float64 {
	out := make([][2]float64, 0, len(pairs))
	for _, p := range pairs {
		if len(p) < 2 {
			continue
		}
		px, okP := parseFloatStrict(p[0])
		sz, okS := parseFloatStrict(p[1])
		if !okP || !okS || px <= 0 {
			continue
		}
		out = append(out, [2]float64{px, sz})
	}
	return out
}

// A session owns its snapshots. Remove both wire and canonical symbols on detach.
type streamBooks struct {
	mu       sync.Mutex
	books    map[string]*l2BookState
	lazyBook func(string, func() OrderBookSnapshot)
}

func (b *streamBooks) setLazyBookEmitter(fn func(string, func() OrderBookSnapshot)) { b.lazyBook = fn }
func (b *streamBooks) book(sym string) *l2BookState {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.books == nil {
		b.books = make(map[string]*l2BookState)
	}
	if b.books[sym] == nil {
		b.books[sym] = newL2BookState()
	}
	return b.books[sym]
}
func (b *streamBooks) drop(symbols []string, wire func(string) string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, sym := range symbols {
		delete(b.books, sym)
		if wire != nil {
			delete(b.books, wire(sym))
		}
	}
}
