package marketdata

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultFeedIdleGrace       = 10 * time.Second
	defaultFeedEmitInterval    = 100 * time.Millisecond
	defaultBookEmitInterval    = 75 * time.Millisecond
	defaultAllMidsFlushWindow  = 250 * time.Millisecond
	defaultSolanaPricePollFreq = 15 * time.Second
)

type venueRunner struct {
	venue         string
	refs          map[string]int
	coinAliases   map[string]map[string]int
	allMidsRefs   int
	streams       map[string]*StreamHealth
	socket, ready bool
	retries       int
	messageMs     int64
	running       bool
	runSeq        uint64
	cancel        context.CancelFunc
	pokeCh        chan struct{}
	idleTimer     *time.Timer
}

type pendingBookEmit struct {
	venue    string
	canonSym string
	snap     OrderBookSnapshot
	build    func() OrderBookSnapshot
	lastEmit time.Time
	timer    *time.Timer
}

func (vr *venueRunner) poke() {
	select {
	case vr.pokeCh <- struct{}{}:
	default:
	}
}

// FeedHub manages strictly lazy, reference-counted upstream exchange WebSocket
// connections and feeds real-time ticks/depth/liquidations into FeedCache and Bus.
type FeedHub struct {
	hubOptions
	bookEmitWindow  time.Duration
	midsFlushWindow time.Duration
	wsHTTP          *http.Client

	rootCtx    context.Context
	rootCancel context.CancelFunc
	wg         sync.WaitGroup

	mu          sync.Mutex
	closed      bool
	venues      map[string]*venueRunner
	lastEmit    map[string]time.Time
	bookPending map[string]*pendingBookEmit
	midsDirty   map[string]map[string]float64
	midsTimers  map[string]*time.Timer
}

type hubOptions struct {
	fixtureMode       bool
	cache             *FeedCache
	bus               *Bus
	now               func() time.Time
	wsEndpoints       map[string]string
	idleGrace         time.Duration
	emitInterval      time.Duration
	solanaPollFreq    time.Duration
	solanaPriceFn     func(context.Context, string) (float64, bool)
	hlCoinFn          func(context.Context, string, string) string
	hlDexNamesFn      func(context.Context, string) []string
	lighterMarketIDFn func(context.Context, string, string) (int, error)
	onLighterStats    func(string, string, LighterMarketStats)
	depthSnapshotFn   func(context.Context, string, string, bool) (OrderBookSnapshot, int64, error)
	onReconnect       func(context.Context, string, string, int64, int64) bool
}

func newFeedHub(opts hubOptions) *FeedHub {
	if opts.now == nil {
		opts.now = time.Now
	}
	if opts.idleGrace <= 0 {
		opts.idleGrace = defaultFeedIdleGrace
	}
	if opts.emitInterval < 0 || (opts.emitInterval == 0 && len(opts.wsEndpoints) == 0) {
		opts.emitInterval = defaultFeedEmitInterval
	}
	if opts.solanaPollFreq <= 0 {
		opts.solanaPollFreq = defaultSolanaPricePollFreq
	}
	var copiedOverrides map[string]string
	if len(opts.wsEndpoints) > 0 {
		copiedOverrides = make(map[string]string, len(opts.wsEndpoints))
		for k, v := range opts.wsEndpoints {
			copiedOverrides[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	bookWin := time.Duration(0)
	midsWin := time.Duration(0)
	if opts.emitInterval > 0 {
		bookWin = defaultBookEmitInterval
		midsWin = defaultAllMidsFlushWindow
	}
	opts.wsEndpoints = copiedOverrides
	return &FeedHub{
		hubOptions:      opts,
		bookEmitWindow:  bookWin,
		midsFlushWindow: midsWin,
		wsHTTP:          newUpstreamWSHttpClient(),
		rootCtx:         rootCtx,
		rootCancel:      rootCancel,
		venues:          make(map[string]*venueRunner),
		lastEmit:        make(map[string]time.Time),
		bookPending:     make(map[string]*pendingBookEmit),
		midsDirty:       make(map[string]map[string]float64),
		midsTimers:      make(map[string]*time.Timer),
	}
}

func supportsWSFeed(venue string) bool {
	switch venue {
	case VenueHyperliquid, VenueHyperliquidTestnet, VenueLighter, VenueLighterTestnet, VenueBinance, VenueBybit, VenueOKX, VenueDeribit, VenueKraken, VenueCoinbase, VenueSolana:
		return true
	default:
		return false
	}
}

// Acquire reference-counts a live WebSocket or price-tick subscription for (venue, symbol).
// It never dials anything in FixtureMode or when idle before the first caller acquires.
func (h *FeedHub) Acquire(venue, symbol string) func() {
	if h == nil {
		return func() {}
	}
	return h.acquire(h.rootCtx, venue, symbol)
}

func (h *FeedHub) acquire(ctx context.Context, venue, symbol string) func() {
	if h == nil || h.fixtureMode {
		return func() {}
	}
	v, err := NormalizeVenue(venue)
	if err != nil || !supportsWSFeed(v) {
		return func() {}
	}
	if v == VenueSolana && h.solanaPriceFn == nil {
		return func() {}
	}
	sym, err := NormalizeSymbol(symbol)
	if err != nil {
		return func() {}
	}
	displaySym := venueQuerySymbol(v, sym)
	canon := displaySym
	if (v == VenueHyperliquid || v == VenueHyperliquidTestnet) && h.hlCoinFn != nil {
		if resolved := h.hlCoinFn(ctx, v, sym); resolved != "" {
			canon = resolved
		}
	}

	return h.retain(v, canon, displaySym)
}

// Empty symbol denotes the venue-wide mids subscription.
func (h *FeedHub) retain(v, canon, alias string) func() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return func() {}
	}
	vr := h.venues[v]
	if vr == nil {
		vr = &venueRunner{venue: v, refs: make(map[string]int), coinAliases: make(map[string]map[string]int), streams: make(map[string]*StreamHealth), pokeCh: make(chan struct{}, 1)}
		h.venues[v] = vr
	}
	if vr.idleTimer != nil {
		vr.idleTimer.Stop()
		vr.idleTimer = nil
	}
	if canon == "" {
		vr.allMidsRefs++
	} else {
		vr.refs[canon]++
		if vr.coinAliases[canon] == nil {
			vr.coinAliases[canon] = make(map[string]int)
		}
		vr.coinAliases[canon][alias]++
	}
	if vr.streams[canon] == nil {
		vr.streams[canon] = &StreamHealth{}
		if vr.running {
			vr.poke()
		}
	}
	if !vr.running {
		ctx, cancel := context.WithCancel(h.rootCtx)
		vr.cancel, vr.running = cancel, true
		vr.runSeq++
		seq := vr.runSeq
		h.wg.Add(1)
		go func() { defer h.wg.Done(); h.runVenueLoop(ctx, vr, seq) }()
	}
	return sync.OnceFunc(func() { h.release(vr, canon, alias) })
}

func (h *FeedHub) forgetBook(key string) {
	delete(h.lastEmit, key)
	if pb := h.bookPending[key]; pb != nil && pb.timer != nil {
		pb.timer.Stop()
	}
	delete(h.bookPending, key)
}

func (h *FeedHub) release(vr *venueRunner, canon, alias string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if canon == "" {
		vr.allMidsRefs--
		if vr.allMidsRefs > 0 {
			return
		}
	} else {
		names := vr.coinAliases[canon]
		names[alias]--
		if names[alias] == 0 {
			delete(names, alias)
			h.forgetBook(vKey(vr.venue, alias))
		}
		vr.refs[canon]--
		if vr.refs[canon] > 0 {
			return
		}
		delete(vr.coinAliases, canon)
		delete(vr.refs, canon)
		h.forgetBook(vKey(vr.venue, canon))
	}
	delete(vr.streams, canon)
	vr.poke()
	if len(vr.streams) == 0 && vr.running && vr.idleTimer == nil {
		vr.idleTimer = time.AfterFunc(h.idleGrace, func() { h.stopIdleVenue(vr.venue) })
	}
}

func (h *FeedHub) resolveEmitSymbols(venue, sym string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.targets(venue, sym)
}
func (h *FeedHub) targets(venue, sym string) []string {
	vr := h.venues[venue]
	if vr == nil || len(vr.coinAliases[sym]) == 0 {
		return []string{sym}
	}
	out := make([]string, 0, len(vr.coinAliases[sym]))
	for alias := range vr.coinAliases[sym] {
		out = append(out, alias)
	}
	sort.Strings(out)
	return out
}

// AcquireAllMids reference-counts a Hyperliquid allMids WebSocket subscription on
// the shared venue connection (mainnet or testnet). No-op in FixtureMode.
func (h *FeedHub) AcquireAllMids(venue string) func() {
	if h == nil || h.fixtureMode {
		return func() {}
	}
	v, err := NormalizeVenue(venue)
	if err != nil || (v != VenueHyperliquid && v != VenueHyperliquidTestnet && v != VenueLighter && v != VenueLighterTestnet && v != VenueBinance) {
		return func() {}
	}
	return h.retain(v, "", "")
}

func (h *FeedHub) wantsAllMids(vr *venueRunner) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return vr != nil && vr.allMidsRefs > 0
}

func (h *FeedHub) stopIdleVenue(venue string) {
	h.mu.Lock()
	vr, ok := h.venues[venue]
	if !ok || h.closed || len(vr.refs) > 0 || vr.allMidsRefs > 0 || !vr.running {
		if ok && vr.idleTimer != nil && (len(vr.refs) > 0 || vr.allMidsRefs > 0) {
			vr.idleTimer = nil
		}
		h.mu.Unlock()
		return
	}
	vr.idleTimer = nil
	vr.socket, vr.ready, vr.retries, vr.messageMs = false, false, 0, 0
	vr.running = false
	cancel := vr.cancel
	vr.cancel = nil
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// A socket for another network or symbol says nothing about this tape.
func (h *FeedHub) live(venue, sym string, now int64) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	vr := h.venues[venue]
	if vr == nil {
		return false
	}
	name := venueQuerySymbol(venue, sym)
	if st := vr.streams[name]; st != nil {
		return vr.status(*st, now) == "live"
	}
	for canon, aliases := range vr.coinAliases {
		if aliases[name] > 0 {
			return vr.status(*vr.streams[canon], now) == "live"
		}
	}
	return false
}

// ActiveConnections returns the count of established upstream WebSockets.
func (h *FeedHub) ActiveConnections() int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, vr := range h.venues {
		if vr.socket {
			n++
		}
	}
	return n
}

// VenueWSStates returns live per-venue WebSocket stream connection state and subscribed symbol count.
func (h *FeedHub) VenueWSStates() map[string]VenueWSState {
	out := make(map[string]VenueWSState)
	if h == nil {
		return out
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now().UnixMilli()
	for v, vr := range h.venues {
		id, _ := RecorderVenue(v, "")
		ws := out[id]
		if ws.State == "" {
			ws.State = "idle"
			ws.Streams = make(map[string]StreamHealth)
		}
		ws.SymbolCount += len(vr.refs)
		ws.Consumers += vr.allMidsRefs
		for _, n := range vr.refs {
			ws.Consumers += n
		}
		ws.Reconnects += vr.retries
		ws.AllMids = ws.AllMids || vr.allMidsRefs > 0
		if vr.socket {
			ws.Sockets++
		}
		for sym, health := range vr.streams {
			item := *health
			item.State = vr.status(item, now)
			item.LastMessageMs, item.Reconnects = vr.messageMs, vr.retries
			ws.Streams[vKey(v, sym)] = item
			if severity[item.State] > severity[ws.State] {
				ws.State = item.State
			}
		}
		out[id] = ws
	}
	return out
}

// Close shuts down all active venue WebSocket connections cleanly and waits for exit.
func (h *FeedHub) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	for _, vr := range h.venues {
		if vr.idleTimer != nil {
			vr.idleTimer.Stop()
			vr.idleTimer = nil
		}
		if vr.cancel != nil {
			vr.cancel()
		}
		vr.running, vr.socket = false, false
	}
	for k, pb := range h.bookPending {
		if pb.timer != nil {
			pb.timer.Stop()
			pb.timer = nil
		}
		delete(h.bookPending, k)
	}
	for k, tm := range h.midsTimers {
		if tm != nil {
			tm.Stop()
		}
		delete(h.midsTimers, k)
	}
	h.midsDirty = make(map[string]map[string]float64)
	h.mu.Unlock()
	h.rootCancel()
	h.wg.Wait()
}

func (h *FeedHub) snapshotDesiredSymbols(vr *venueRunner) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	syms := make([]string, 0, len(vr.refs))
	for sym := range vr.refs {
		syms = append(syms, sym)
	}
	sort.Strings(syms)
	return syms
}

func vKey(venue, canonSym string) string {
	return venue + ":" + canonSym
}

func (h *FeedHub) shouldEmitDerived(venue, canonSym string) bool {
	if h.emitInterval <= 0 {
		return true
	}
	now := h.now()
	key := vKey(venue, canonSym)
	h.mu.Lock()
	defer h.mu.Unlock()
	if prev, ok := h.lastEmit[key]; ok && now.Sub(prev) < h.emitInterval {
		return false
	}
	if len(h.lastEmit) > 512 {
		cutoff := now.Add(-10 * time.Minute)
		for k, ts := range h.lastEmit {
			if ts.Before(cutoff) {
				delete(h.lastEmit, k)
			}
		}
	}
	h.lastEmit[key] = now
	return true
}

func (h *FeedHub) ingestTrade(venue, canonSym string, t TradeTick) {
	if h.cache == nil {
		return
	}
	targets := h.resolveEmitSymbols(venue, canonSym)
	for _, targetSym := range targets {
		h.ingestTradeForSymbol(venue, targetSym, t)
	}
}

func (h *FeedHub) ingestTradeForSymbol(venue, canonSym string, t TradeTick) {
	var updated [maxTrackedIntervals]IntervalCandle
	nUpdated, ok := h.cache.AppendTradeInto(venue, canonSym, t, &updated)
	if !ok {
		return
	}
	nowMs := h.now().UTC().UnixMilli()
	if h.bus != nil {
		h.bus.Publish(Event{
			Type:      "trade",
			Venue:     venue,
			Symbol:    canonSym,
			Timestamp: nowMs,
			Payload:   t,
		})
	}
	if !h.shouldEmitDerived(venue, canonSym) || h.bus == nil {
		return
	}
	for i := 0; i < nUpdated; i++ {
		item := updated[i]
		h.bus.Publish(Event{
			Type:      "candle",
			Venue:     venue,
			Symbol:    canonSym,
			Interval:  item.Interval,
			Style:     StyleStandard,
			Timestamp: nowMs,
			Payload:   item.Candle,
		})
	}
	if !h.bus.HasSubscribers(Event{Type: "footprint", Venue: venue, Symbol: canonSym}) {
		return
	}
	for _, iv := range []string{"1m", "3m", "5m", "15m", "30m", "1h", "2h", "4h", "8h", "12h", "1d", "1w"} {
		if !h.bus.HasSubscribers(Event{Type: "footprint", Venue: venue, Symbol: canonSym, Interval: iv}) {
			continue
		}
		if bars, _, has := h.cache.GetCandles(venue, canonSym, iv, 1); has && len(bars) > 0 {
			startMs := bars[0].Time * 1000
			ticks := h.cache.TradesInRange(venue, canonSym, startMs, nowMs+1000)
			if fpBars, err := ComputeFootprintAndProfile(bars, ticks, 0); err == nil && len(fpBars) > 0 {
				h.bus.Publish(Event{
					Type:      "footprint",
					Venue:     venue,
					Symbol:    canonSym,
					Interval:  iv,
					Timestamp: nowMs,
					Payload:   fpBars[len(fpBars)-1],
				})
			}
		}
	}
}

func (h *FeedHub) observe(vr *venueRunner, sym string, ts int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if st := vr.streams[sym]; st != nil && vr.socket {
		st.observe(ts, h.now().UnixMilli())
	}
}

func (st *StreamHealth) observe(ts, now int64) bool {
	if ts <= 0 {
		return false
	}
	st.DriftMs = now - ts
	if ts > now || ts < st.LastEventMs || now-ts > defaultWSFreshnessWindow.Milliseconds() {
		return false
	}
	st.LastEventMs, st.fresh = ts, true
	return true
}

// Under h.mu invalidate the pending emitter and REST generation together.
func (h *FeedHub) clearDepth(vr *venueRunner, sym string, now int64) {
	h.forgetBook(vKey(vr.venue, sym))
	for _, alias := range h.targets(vr.venue, sym) {
		snap := OrderBookSnapshot{Venue: vr.venue, Symbol: alias, Time: now, Source: "sequence-gap"}
		if h.cache != nil {
			h.cache.SetOrderBook(vr.venue, alias, snap)
		}
		if h.bus != nil {
			h.bus.Publish(Event{Type: "orderbook", Venue: vr.venue, Symbol: alias, Gap: true, Timestamp: now, Payload: snap})
		}
	}
}

func (h *FeedHub) ingestOrderBookLazy(venue, sym string, build func() OrderBookSnapshot) {
	if build != nil {
		h.queueBook(venue, sym, OrderBookSnapshot{}, build)
	}
}
func (h *FeedHub) ingestOrderBook(venue, sym string, snap OrderBookSnapshot) {
	h.queueBook(venue, sym, snap, nil)
}

// Eager books update the cache immediately. Lazy adapters build only on emit.
func (h *FeedHub) queueBook(venue, sym string, snap OrderBookSnapshot, build func() OrderBookSnapshot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	vr := h.venues[venue]
	if h.closed || h.cache == nil || vr != nil && (!vr.socket || vr.streams[sym] == nil) {
		return
	}
	now := h.now()
	if snap.Source == "sequence-gap" {
		if vr != nil {
			st := vr.streams[sym]
			st.SequenceGaps++
			st.gap = true
		} else {
			vr = &venueRunner{venue: venue}
		}
		h.clearDepth(vr, sym, now.UnixMilli())
		return
	}
	key := vKey(venue, sym)
	pb := h.bookPending[key]
	if pb == nil {
		pb = &pendingBookEmit{venue: venue, canonSym: sym}
		h.bookPending[key] = pb
	}
	pb.snap, pb.build = snap, build
	if wait := h.bookEmitWindow - now.Sub(pb.lastEmit); wait > 0 && !pb.lastEmit.IsZero() {
		if build == nil {
			h.deliverBook(pb, false)
		}
		if pb.timer == nil {
			pb.timer = time.AfterFunc(max(wait, 5*time.Millisecond), func() {
				h.mu.Lock()
				defer h.mu.Unlock()
				if h.bookPending[key] == pb && !h.closed {
					pb.timer = nil
					h.deliverBook(pb, true)
				}
			})
		}
		return
	}
	if pb.timer != nil {
		pb.timer.Stop()
		pb.timer = nil
		pb = &pendingBookEmit{venue: venue, canonSym: sym, snap: snap, build: build}
		h.bookPending[key] = pb
	}
	h.deliverBook(pb, true)
}

func (s OrderBookSnapshot) streamObservation(venue, sym string) bool {
	if s.Venue != venue || s.Source != venue || s.Symbol != sym || s.Fixture || len(s.Bids) == 0 || len(s.Asks) == 0 || s.Bids[0].Price >= s.Asks[0].Price {
		return false
	}
	if !(s.Quality == "sampled" && s.Sequence == 0 || s.Quality == "sequence-verified" && s.Sequence > 0) {
		return false
	}
	for i, side := range [][]OrderBookLevel{s.Bids, s.Asks} {
		for j, level := range side {
			if !isFinitePositive(level.Price) || !isFinitePositive(level.Size) || j > 0 && (i == 0 && level.Price >= side[j-1].Price || i == 1 && level.Price <= side[j-1].Price) {
				return false
			}
		}
	}
	return true
}

func (h *FeedHub) deliverBook(pb *pendingBookEmit, publish bool) {
	now := h.now()
	snap := pb.snap
	if publish {
		pb.lastEmit = now
	}
	if pb.build != nil {
		snap = pb.build()
		pb.build = nil
	}
	venue, sym := pb.venue, pb.canonSym
	if vr := h.venues[venue]; vr != nil {
		st := vr.streams[sym]
		if st == nil || !vr.socket {
			return
		}
		if snap.streamObservation(venue, sym) && st.observe(snap.Time, now.UnixMilli()) {
			st.LastSnapshotMs, st.gap = snap.Time, false
		}
	}
	for _, alias := range h.targets(venue, sym) {
		snap.Symbol = alias
		h.cache.SetOrderBook(venue, alias, snap)
		if publish && h.bus != nil {
			h.bus.Publish(Event{Type: "orderbook", Venue: venue, Symbol: alias, Timestamp: now.UnixMilli(), Payload: snap})
		}
	}
}

func (h *FeedHub) ingestAllMids(venue string, mids map[string]float64) {
	if h.cache == nil || len(mids) == 0 {
		return
	}
	nowMs := h.now().UTC().UnixMilli()
	diff := h.cache.UpdateAllMids(venue, mids, nowMs)
	if len(diff) == 0 || h.bus == nil {
		return
	}
	if h.midsFlushWindow <= 0 {
		h.bus.Publish(Event{
			Type:      "allmids",
			Venue:     venue,
			Timestamp: nowMs,
			Payload: AllMidsPayload{
				Venue:     venue,
				Full:      false,
				Mids:      diff,
				Timestamp: nowMs,
			},
		})
		return
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	buf := h.midsDirty[venue]
	if buf == nil {
		buf = make(map[string]float64, len(diff))
		h.midsDirty[venue] = buf
	}
	for k, v := range diff {
		buf[k] = v
	}
	if h.midsTimers[venue] == nil {
		vCopy := venue
		h.midsTimers[venue] = time.AfterFunc(h.midsFlushWindow, func() {
			h.flushAllMidsDiff(vCopy)
		})
	}
	h.mu.Unlock()
}

func (h *FeedHub) flushAllMidsDiff(venue string) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	diff := h.midsDirty[venue]
	delete(h.midsDirty, venue)
	delete(h.midsTimers, venue)
	h.mu.Unlock()
	if len(diff) == 0 || h.bus == nil {
		return
	}
	nowMs := h.now().UTC().UnixMilli()
	h.bus.Publish(Event{
		Type:      "allmids",
		Venue:     venue,
		Timestamp: nowMs,
		Payload: AllMidsPayload{
			Venue:     venue,
			Full:      false,
			Mids:      diff,
			Timestamp: nowMs,
		},
	})
}

func (h *FeedHub) ingestLiquidation(ev LiquidationEvent) {
	if !isFinitePositive(ev.Price) || !isFinitePositive(ev.Size) {
		return
	}
	ev.Base = NormalizeBaseAsset(firstNonEmptyStr(ev.Base, ev.Symbol))
	if ev.Time <= 0 {
		ev.Time = h.now().UTC().UnixMilli()
	}
	if ev.NotionalUSD <= 0 {
		ev.NotionalUSD = ev.Price * ev.Size
	}
	if h.cache != nil {
		h.cache.AppendLiquidation(ev)
	}
	if h.bus != nil {
		h.bus.Publish(Event{
			Type:      "liquidation",
			Venue:     ev.Venue,
			Symbol:    ev.Base,
			Timestamp: ev.Time,
			Payload:   ev,
		})
	}
}
