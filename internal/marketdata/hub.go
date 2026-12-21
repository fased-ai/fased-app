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
	venue       string
	refs        map[string]int
	coinAliases map[string]map[string]int
	allMidsRefs int
	subscribed  map[string]bool
	running     bool
	runSeq      uint64
	cancel      context.CancelFunc
	pokeCh      chan struct{}
	idleTimer   *time.Timer
}

type pendingBookEmit struct {
	venue    string
	canonSym string
	snap     OrderBookSnapshot
	build    func() OrderBookSnapshot
	dirty    bool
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
	fixtureMode       bool
	cache             *FeedCache
	bus               *Bus
	now               func() time.Time
	wsEndpoints       map[string]string
	idleGrace         time.Duration
	emitInterval      time.Duration
	bookEmitWindow    time.Duration
	midsFlushWindow   time.Duration
	solanaPollFreq    time.Duration
	solanaPriceFn     func(context.Context, string) (float64, bool)
	hlCoinFn          func(context.Context, string, string) string
	hlDexNamesFn      func(context.Context, string) []string
	lighterMarketIDFn func(context.Context, string, string) (int, error)
	onLighterStats    func(string, string, LighterMarketStats)
	depthSnapshotFn   func(context.Context, string, string, bool) (OrderBookSnapshot, int64, error)
	onReconnect       func(context.Context, string, []string, time.Time)
	wsHTTP            *http.Client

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
	onReconnect       func(context.Context, string, []string, time.Time)
}

func newFeedHub(opts hubOptions) *FeedHub {
	if opts.now == nil {
		opts.now = time.Now
	}
	idle := opts.idleGrace
	if idle <= 0 {
		idle = defaultFeedIdleGrace
	}
	emitIv := opts.emitInterval
	if emitIv < 0 {
		emitIv = defaultFeedEmitInterval
	}
	if opts.emitInterval == 0 && len(opts.wsEndpoints) == 0 {
		emitIv = defaultFeedEmitInterval
	}
	solPoll := opts.solanaPollFreq
	if solPoll <= 0 {
		solPoll = defaultSolanaPricePollFreq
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
	if emitIv > 0 {
		bookWin = defaultBookEmitInterval
		midsWin = defaultAllMidsFlushWindow
	}
	return &FeedHub{
		fixtureMode:       opts.fixtureMode,
		cache:             opts.cache,
		bus:               opts.bus,
		now:               opts.now,
		wsEndpoints:       copiedOverrides,
		idleGrace:         idle,
		emitInterval:      emitIv,
		bookEmitWindow:    bookWin,
		midsFlushWindow:   midsWin,
		solanaPollFreq:    solPoll,
		solanaPriceFn:     opts.solanaPriceFn,
		hlCoinFn:          opts.hlCoinFn,
		hlDexNamesFn:      opts.hlDexNamesFn,
		lighterMarketIDFn: opts.lighterMarketIDFn,
		onLighterStats:    opts.onLighterStats,
		depthSnapshotFn:   opts.depthSnapshotFn,
		onReconnect:       opts.onReconnect,
		wsHTTP:            newUpstreamWSHttpClient(),
		rootCtx:           rootCtx,
		rootCancel:        rootCancel,
		venues:            make(map[string]*venueRunner),
		lastEmit:          make(map[string]time.Time),
		bookPending:       make(map[string]*pendingBookEmit),
		midsDirty:         make(map[string]map[string]float64),
		midsTimers:        make(map[string]*time.Timer),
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

// AcquireLiquidations reference-counts live liquidation WS subscriptions across supported
// public derivatives venues (Lighter, OKX Swap, Binance Futures, Bybit Linear) for a base asset.
// Note: Hyperliquid does not expose an unauthenticated global liquidation WS channel.
func (h *FeedHub) AcquireLiquidations(rawBase string) func() {
	if h == nil || h.fixtureMode {
		return func() {}
	}
	base := NormalizeBaseAsset(rawBase)
	if base == "" {
		return func() {}
	}
	releases := []func(){
		h.Acquire(VenueLighter, base),
		h.Acquire(VenueOKX, base+"-USDT-SWAP"),
		h.Acquire(VenueBinance, base+"USDT"),
		h.Acquire(VenueBybit, base+"USDT"),
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, rel := range releases {
				rel()
			}
		})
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

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return func() {}
	}
	vr, ok := h.venues[v]
	if !ok {
		vr = &venueRunner{
			venue:       v,
			refs:        make(map[string]int),
			coinAliases: make(map[string]map[string]int),
			subscribed:  make(map[string]bool),
			pokeCh:      make(chan struct{}, 1),
		}
		h.venues[v] = vr
	}
	if vr.coinAliases == nil {
		vr.coinAliases = make(map[string]map[string]int)
	}
	if vr.idleTimer != nil {
		vr.idleTimer.Stop()
		vr.idleTimer = nil
	}
	prevRefs := vr.refs[canon]
	vr.refs[canon] = prevRefs + 1
	if vr.coinAliases[canon] == nil {
		vr.coinAliases[canon] = make(map[string]int)
	}
	vr.coinAliases[canon][displaySym]++
	if !vr.running {
		ctx, cancel := context.WithCancel(h.rootCtx)
		vr.cancel = cancel
		vr.running = true
		vr.runSeq++
		seq := vr.runSeq
		h.wg.Add(1)
		go func(runner *venueRunner, runCtx context.Context, runSeq uint64) {
			defer h.wg.Done()
			h.runVenueLoop(runCtx, runner, runSeq)
		}(vr, ctx, seq)
	} else if prevRefs == 0 {
		vr.poke()
	}
	h.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			h.release(v, canon, displaySym)
		})
	}
}

func (h *FeedHub) release(venue, canon, displaySym string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	vr, ok := h.venues[venue]
	if !ok {
		return
	}
	if aliases := vr.coinAliases[canon]; aliases != nil {
		if cnt := aliases[displaySym]; cnt <= 1 {
			delete(aliases, displaySym)
		} else {
			aliases[displaySym] = cnt - 1
		}
		if len(aliases) == 0 {
			delete(vr.coinAliases, canon)
		}
	}
	cur := vr.refs[canon]
	if cur <= 1 {
		delete(vr.refs, canon)
		canonKey := vKey(venue, canon)
		delete(h.lastEmit, canonKey)
		if pb, exists := h.bookPending[canonKey]; exists {
			if pb.timer != nil {
				pb.timer.Stop()
				pb.timer = nil
			}
			delete(h.bookPending, canonKey)
		}
		if displaySym != "" && displaySym != canon {
			dispKey := vKey(venue, displaySym)
			delete(h.lastEmit, dispKey)
			if pb, exists := h.bookPending[dispKey]; exists {
				if pb.timer != nil {
					pb.timer.Stop()
					pb.timer = nil
				}
				delete(h.bookPending, dispKey)
			}
		}
		vr.poke()
	} else {
		vr.refs[canon] = cur - 1
	}
	if len(vr.refs) == 0 && vr.allMidsRefs == 0 && vr.running && vr.idleTimer == nil {
		vr.idleTimer = time.AfterFunc(h.idleGrace, func() {
			h.stopIdleVenue(venue)
		})
	}
}

func (h *FeedHub) resolveEmitSymbols(venue, canonSym string) []string {
	h.mu.Lock()
	vr := h.venues[venue]
	if vr == nil || len(vr.coinAliases) == 0 {
		h.mu.Unlock()
		return []string{canonSym}
	}
	aliases := vr.coinAliases[canonSym]
	if len(aliases) == 0 {
		h.mu.Unlock()
		return []string{canonSym}
	}
	out := make([]string, 0, len(aliases))
	for sym := range aliases {
		out = append(out, sym)
	}
	h.mu.Unlock()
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
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return func() {}
	}
	vr, ok := h.venues[v]
	if !ok {
		vr = &venueRunner{
			venue:      v,
			refs:       make(map[string]int),
			subscribed: make(map[string]bool),
			pokeCh:     make(chan struct{}, 1),
		}
		h.venues[v] = vr
	}
	if vr.idleTimer != nil {
		vr.idleTimer.Stop()
		vr.idleTimer = nil
	}
	prev := vr.allMidsRefs
	vr.allMidsRefs = prev + 1
	if !vr.running {
		ctx, cancel := context.WithCancel(h.rootCtx)
		vr.cancel = cancel
		vr.running = true
		vr.runSeq++
		seq := vr.runSeq
		h.wg.Add(1)
		go func(runner *venueRunner, runCtx context.Context, runSeq uint64) {
			defer h.wg.Done()
			h.runVenueLoop(runCtx, runner, runSeq)
		}(vr, ctx, seq)
	} else if prev == 0 {
		vr.poke()
	}
	h.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			h.releaseAllMids(v)
		})
	}
}

func (h *FeedHub) releaseAllMids(venue string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	vr, ok := h.venues[venue]
	if !ok {
		return
	}
	if vr.allMidsRefs <= 1 {
		vr.allMidsRefs = 0
		vr.poke()
	} else {
		vr.allMidsRefs--
	}
	if len(vr.refs) == 0 && vr.allMidsRefs == 0 && vr.running && vr.idleTimer == nil {
		vr.idleTimer = time.AfterFunc(h.idleGrace, func() {
			h.stopIdleVenue(venue)
		})
	}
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
	vr.running = false
	cancel := vr.cancel
	vr.cancel = nil
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ActiveConnections returns the count of active venue WS worker goroutines (useful for diagnostics/tests).
func (h *FeedHub) ActiveConnections() int {
	if h == nil {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, vr := range h.venues {
		if vr.running {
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
	for venue, vr := range h.venues {
		if vr == nil {
			continue
		}
		pluginID := strings.ToLower(strings.TrimSpace(venue))
		switch pluginID {
		case VenueHyperliquidTestnet:
			pluginID = VenueHyperliquid
		case VenueLighterTestnet:
			pluginID = VenueLighter
		}
		symCount := len(vr.refs)
		state := "idle"
		if vr.running {
			state = "connected"
		} else if symCount > 0 || vr.allMidsRefs > 0 {
			state = "disconnected"
		}
		cur := out[pluginID]
		if state == "connected" || cur.State == "" {
			cur.State = state
		}
		cur.SymbolCount += symCount
		cur.AllMids = cur.AllMids || vr.allMidsRefs > 0
		out[pluginID] = cur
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
		vr.running = false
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

func (h *FeedHub) ingestOrderBookLazy(venue, canonSym string, build func() OrderBookSnapshot) {
	if h.cache == nil || build == nil {
		return
	}
	if h.bookEmitWindow <= 0 {
		h.ingestOrderBook(venue, canonSym, build())
		return
	}
	now := h.now()
	key := vKey(venue, canonSym)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	pb, ok := h.bookPending[key]
	if !ok {
		pb = &pendingBookEmit{venue: venue, canonSym: canonSym}
		h.bookPending[key] = pb
	}
	if pb.lastEmit.IsZero() || now.Sub(pb.lastEmit) >= h.bookEmitWindow {
		pb.lastEmit = now
		pb.dirty = false
		pb.build = nil
		if pb.timer != nil {
			pb.timer.Stop()
			pb.timer = nil
		}
		h.mu.Unlock()
		snap := build()
		targets := h.resolveEmitSymbols(venue, canonSym)
		tsMs := now.UTC().UnixMilli()
		for _, targetSym := range targets {
			s := snap
			s.Symbol = targetSym
			h.cache.SetOrderBook(venue, targetSym, s)
			if h.bus != nil {
				h.bus.Publish(Event{
					Type:      "orderbook",
					Venue:     venue,
					Symbol:    targetSym,
					Timestamp: tsMs,
					Payload:   s,
				})
			}
		}
		return
	}
	pb.build = build
	pb.dirty = true
	if pb.timer == nil {
		wait := h.bookEmitWindow - now.Sub(pb.lastEmit)
		if wait < 5*time.Millisecond {
			wait = 5 * time.Millisecond
		}
		pb.timer = time.AfterFunc(wait, func() {
			h.flushPendingBook(key)
		})
	}
	h.mu.Unlock()
}

func (h *FeedHub) ingestOrderBook(venue, canonSym string, snap OrderBookSnapshot) {
	if h.cache == nil {
		return
	}
	targets := h.resolveEmitSymbols(venue, canonSym)
	for _, targetSym := range targets {
		s := snap
		s.Symbol = targetSym
		h.ingestOrderBookForSymbol(venue, targetSym, s)
	}
}

func (h *FeedHub) ingestOrderBookForSymbol(venue, canonSym string, snap OrderBookSnapshot) {
	if snap.Source == "sequence-gap" {
		h.mu.Lock()
		key := vKey(venue, canonSym)
		if pb := h.bookPending[key]; pb != nil && pb.timer != nil {
			pb.timer.Stop()
		}
		delete(h.bookPending, key)
		h.mu.Unlock()
		h.cache.SetOrderBook(venue, canonSym, snap)
		if h.bus != nil {
			h.bus.Publish(Event{Type: "orderbook", Venue: venue, Symbol: canonSym, Timestamp: snap.Time, Gap: true, Payload: snap})
		}
		return
	}
	h.cache.SetOrderBook(venue, canonSym, snap)
	if h.bus == nil {
		return
	}
	if h.bookEmitWindow <= 0 {
		h.bus.Publish(Event{
			Type:      "orderbook",
			Venue:     venue,
			Symbol:    canonSym,
			Timestamp: h.now().UTC().UnixMilli(),
			Payload:   snap,
		})
		return
	}
	now := h.now()
	key := vKey(venue, canonSym)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	pb, ok := h.bookPending[key]
	if !ok {
		pb = &pendingBookEmit{venue: venue, canonSym: canonSym}
		h.bookPending[key] = pb
	}
	if pb.lastEmit.IsZero() || now.Sub(pb.lastEmit) >= h.bookEmitWindow {
		pb.lastEmit = now
		pb.dirty = false
		if pb.timer != nil {
			pb.timer.Stop()
			pb.timer = nil
		}
		h.mu.Unlock()
		h.bus.Publish(Event{
			Type:      "orderbook",
			Venue:     venue,
			Symbol:    canonSym,
			Timestamp: now.UTC().UnixMilli(),
			Payload:   snap,
		})
		return
	}
	pb.snap = snap
	pb.dirty = true
	if pb.timer == nil {
		wait := h.bookEmitWindow - now.Sub(pb.lastEmit)
		if wait < 5*time.Millisecond {
			wait = 5 * time.Millisecond
		}
		pb.timer = time.AfterFunc(wait, func() {
			h.flushPendingBook(key)
		})
	}
	h.mu.Unlock()
}

func (h *FeedHub) flushPendingBook(key string) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	pb, ok := h.bookPending[key]
	if !ok || !pb.dirty {
		if ok {
			pb.timer = nil
		}
		h.mu.Unlock()
		return
	}
	snap := pb.snap
	build := pb.build
	venue := pb.venue
	canonSym := pb.canonSym
	pb.dirty = false
	pb.build = nil
	pb.timer = nil
	pb.lastEmit = h.now()
	h.mu.Unlock()
	if build != nil {
		snap = build()
		targets := h.resolveEmitSymbols(venue, canonSym)
		tsMs := h.now().UTC().UnixMilli()
		for _, targetSym := range targets {
			s := snap
			s.Symbol = targetSym
			if h.cache != nil {
				h.cache.SetOrderBook(venue, targetSym, s)
			}
			if h.bus != nil {
				h.bus.Publish(Event{
					Type:      "orderbook",
					Venue:     venue,
					Symbol:    targetSym,
					Timestamp: tsMs,
					Payload:   s,
				})
			}
		}
		return
	}
	if h.bus != nil {
		h.bus.Publish(Event{
			Type:      "orderbook",
			Venue:     venue,
			Symbol:    canonSym,
			Timestamp: h.now().UTC().UnixMilli(),
			Payload:   snap,
		})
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
