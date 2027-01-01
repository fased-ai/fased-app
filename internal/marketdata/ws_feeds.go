package marketdata

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	wsReadLimitBytes = 16 << 20 // 16 MiB max upstream WS frame (Coinbase level2_batch / OKX snapshots)
	wsWriteTimeout   = 5 * time.Second
	maxL2BookLevels  = 200
)

type wsLazyBookSetter interface {
	setLazyBookEmitter(fn func(canonSym string, build func() OrderBookSnapshot))
}

func emitStateBook(
	lazy func(canonSym string, build func() OrderBookSnapshot),
	emitBook func(string, OrderBookSnapshot),
	state *l2BookState,
	venue, canonSym string,
	tsMs int64,
) {
	if lazy != nil {
		lazy(canonSym, func() OrderBookSnapshot {
			return state.snapshot(venue, canonSym, tsMs, 25)
		})
		return
	}
	if emitBook != nil {
		emitBook(canonSym, state.snapshot(venue, canonSym, tsMs, 25))
	}
}

type wsVenueAdapter interface {
	subscribePayloads(canonSyms []string) [][]byte
	unsubscribePayloads(canonSyms []string) [][]byte
	pingPayload() []byte
	pingInterval() time.Duration
	handleFrame(
		raw []byte,
		emitTrade func(canonSym string, t TradeTick),
		emitBook func(canonSym string, snap OrderBookSnapshot),
		emitLiq func(ev LiquidationEvent),
	)
}

func (h *FeedHub) endpointsForVenue(venue string) ([]string, bool) {
	if len(h.wsEndpoints) > 0 {
		if raw, ok := h.wsEndpoints[venue]; ok && raw != "" {
			return []string{raw}, true
		}
	}
	switch venue {
	case VenueHyperliquid:
		return []string{"wss://api.hyperliquid.xyz/ws"}, false
	case VenueHyperliquidTestnet:
		return []string{"wss://api.hyperliquid-testnet.xyz/ws"}, false
	case VenueLighter:
		return []string{
			"wss://mainnet.zklighter.elliot.ai/stream?readonly=true",
			"wss://mainnet.zklighter.elliot.ai/stream",
		}, false
	case VenueLighterTestnet:
		return []string{
			"wss://api.testnet.lighter.xyz/stream?readonly=true",
			"wss://api.testnet.lighter.xyz/stream",
		}, false
	case VenueBinance:
		return []string{
			"wss://fstream.binance.com/stream",
			"wss://data-stream.binance.vision/stream",
			"wss://stream.binance.com:9443/stream",
		}, false
	case VenueBybit:
		return []string{"wss://stream.bybit.com/v5/public/linear"}, false
	case VenueOKX:
		return []string{"wss://ws.okx.com:8443/ws/v5/public"}, false
	case VenueDeribit:
		return []string{"wss://www.deribit.com/ws/api/v2"}, false
	case VenueKraken:
		return []string{"wss://ws.kraken.com/v2"}, false
	case VenueCoinbase:
		return []string{"wss://ws-feed.exchange.coinbase.com"}, false
	default:
		return nil, false
	}
}

func (h *FeedHub) runVenueLoop(ctx context.Context, vr *venueRunner, seq uint64) {
	defer func() {
		h.mu.Lock()
		if vr.runSeq == seq {
			if vr.idleTimer != nil {
				vr.idleTimer.Stop()
				vr.idleTimer = nil
			}
			vr.running = false
		}
		h.mu.Unlock()
	}()

	if vr.venue == VenueSolana {
		h.runSolanaPriceLoop(ctx, vr)
		return
	}

	backoffs := []time.Duration{
		time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		15 * time.Second,
		30 * time.Second,
	}
	attempt := 0

	for {
		if ctx.Err() != nil {
			return
		}
		// Wait briefly if no symbols or allMids are currently desired before dialing.
		desired := h.snapshotDesiredSymbols(vr)
		if len(desired) == 0 && !h.wantsAllMids(vr) {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-vr.pokeCh:
				timer.Stop()
				continue
			case <-timer.C:
				continue
			}
		}

		connectedAt := h.now()
		h.runVenueSession(ctx, vr, seq)
		if ctx.Err() != nil {
			return
		}
		if h.now().Sub(connectedAt) >= 15*time.Second {
			attempt = 0
		}
		wait := backoffs[minInt(attempt, len(backoffs)-1)]
		attempt++
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (h *FeedHub) runSolanaPriceLoop(ctx context.Context, vr *venueRunner) {
	pollOnce := func() {
		if h.solanaPriceFn == nil || h.cache == nil {
			return
		}
		desired := h.snapshotDesiredSymbols(vr)
		if len(desired) == 0 {
			return
		}
		for _, mint := range desired {
			if ctx.Err() != nil {
				return
			}
			pCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			px, ok := h.solanaPriceFn(pCtx, mint)
			cancel()
			if !ok || !isFinitePositive(px) {
				continue
			}
			nowMs := h.now().UTC().UnixMilli()
			updated, changed := h.cache.AppendPriceTick(VenueSolana, mint, px, nowMs)
			if !changed || h.bus == nil {
				continue
			}
			for iv, bar := range updated {
				evt := Event{
					Type:      "candle",
					Venue:     VenueSolana,
					Symbol:    mint,
					Interval:  iv,
					Style:     StyleStandard,
					Timestamp: nowMs,
					Payload:   bar,
				}
				if h.bus.HasSubscribers(evt) {
					h.bus.Publish(evt)
				}
			}
		}
	}

	pollOnce()
	iv := h.solanaPollFreq
	if iv <= 0 {
		iv = defaultSolanaPricePollFreq
	}
	ticker := time.NewTicker(iv)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-vr.pokeCh:
			pollOnce()
		case <-ticker.C:
			pollOnce()
		}
	}
}

func (h *FeedHub) dialVenue(ctx context.Context, venue string) (*websocket.Conn, string, bool, error) {
	urls, isOverride := h.endpointsForVenue(venue)
	if len(urls) == 0 {
		return nil, "", isOverride, fmt.Errorf("no WebSocket endpoints configured for %q", venue)
	}
	var lastErr error
	for _, rawURL := range urls {
		var dialOpts *websocket.DialOptions
		if !isOverride {
			if _, err := validateUpstreamWSURL(rawURL); err != nil {
				lastErr = err
				continue
			}
			dialOpts = &websocket.DialOptions{
				HTTPClient: h.wsHTTP,
				HTTPHeader: http.Header{"User-Agent": []string{defaultUserAgent}},
			}
		}
		dialCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		conn, _, err := websocket.Dial(dialCtx, rawURL, dialOpts)
		cancel()
		if err == nil {
			conn.SetReadLimit(wsReadLimitBytes)
			return conn, rawURL, isOverride, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("WebSocket dial failed")
	}
	return nil, "", isOverride, lastErr
}

func (h *FeedHub) newSessionAdapter(
	sessCtx context.Context,
	venue string,
	dialedURL string,
	isOverride bool,
) wsVenueAdapter {
	switch venue {
	case VenueHyperliquid, VenueHyperliquidTestnet:
		return &hyperliquidWSAdapter{
			venue: venue,
			now:   h.now,
			dexNamesFn: func() []string {
				if h.hlDexNamesFn == nil {
					return nil
				}
				return h.hlDexNamesFn(sessCtx, venue)
			},
		}
	case VenueBinance:
		return &binanceWSAdapter{
			now:        h.now,
			isFutures:  strings.Contains(dialedURL, "fstream.binance.com"),
			isOverride: isOverride,
			ctx:        sessCtx,
			depthFn:    h.depthSnapshotFn,
			books:      make(map[string]*binanceDiffBookState),
		}
	case VenueBybit:
		return &bybitWSAdapter{now: h.now}
	case VenueOKX:
		return &okxWSAdapter{now: h.now}
	case VenueDeribit:
		return &deribitWSAdapter{now: h.now}
	case VenueKraken:
		return &krakenWSAdapter{now: h.now}
	case VenueCoinbase:
		return &coinbaseWSAdapter{now: h.now}
	case VenueLighter, VenueLighterTestnet:
		return &lighterWSAdapter{
			venue:      venue,
			ctx:        sessCtx,
			now:        h.now,
			marketIDFn: h.lighterMarketIDFn,
			books:      make(map[string]*l2BookState),
			idToSym:    make(map[int]string),
			symToID:    make(map[string]int),
		}
	default:
		return nil
	}
}

// Retain the earliest missing minute across failed dials. A new TCP connection
// cannot make the previous session's order book usable again.
func (h *FeedHub) dropped(vr *venueRunner, seq uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if vr.runSeq != seq || !vr.running {
		return
	}
	vr.retries++
	if !vr.socket {
		return
	}
	vr.socket = false
	vr.ready = false
	now := h.now()
	for sym, st := range vr.streams {
		st.fresh, st.healing = false, false
		if sym == "" {
			h.retireMids(vr)
			if h.bus != nil {
				h.bus.Publish(Event{Type: "allmids", Venue: vr.venue, Timestamp: now.UnixMilli(), Gap: true})
			}
			continue
		}
		if st.MissingFrom == 0 {
			since := now
			if vr.messageMs > 0 && vr.messageMs < now.UnixMilli() {
				since = time.UnixMilli(vr.messageMs)
			}
			st.MissingFrom = since.Truncate(time.Minute).Unix()
		}
		h.clearDepth(vr, sym, now.UnixMilli())
	}
}

func (h *FeedHub) subscribed(ctx context.Context, vr *venueRunner, seq uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil || vr.runSeq != seq || !vr.socket {
		return
	}
	vr.ready = true
	until := h.now().Truncate(time.Minute).Unix()
	pending := map[string]*StreamHealth{}
	for sym, st := range vr.streams {
		if st.MissingFrom == 0 {
			continue
		}
		if until == st.MissingFrom {
			st.MissingFrom = 0
			continue
		}
		st.MissingUntil = until
		if h.onReconnect != nil && until > st.MissingFrom {
			pending[sym] = st
			st.healing = true
		}
	}
	if len(pending) == 0 {
		return
	}
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		heal, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		for sym, st := range pending {
			h.mu.Lock()
			from := st.MissingFrom
			h.mu.Unlock()
			ok := heal.Err() == nil && h.onReconnect(heal, vr.venue, sym, from, until)
			h.mu.Lock()
			if ctx.Err() == nil && vr.streams[sym] == st && vr.runSeq == seq && vr.socket {
				st.healing = false
				if ok {
					st.MissingFrom, st.MissingUntil, st.RecoveredMs = 0, 0, h.now().UnixMilli()
				}
			}
			h.mu.Unlock()
		}
	}()
}

func (h *FeedHub) runVenueSession(ctx context.Context, vr *venueRunner, seq uint64) {
	conn, dialedURL, isOverride, err := h.dialVenue(ctx, vr.venue)
	if err != nil {
		h.dropped(vr, seq)
		return
	}
	defer conn.CloseNow()
	sessCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	adapter := h.newSessionAdapter(sessCtx, vr.venue, dialedURL, isOverride)
	if adapter == nil {
		return
	}
	h.mu.Lock()
	if ctx.Err() != nil || vr.runSeq != seq {
		h.mu.Unlock()
		return
	}
	vr.socket = true
	vr.messageMs = 0
	h.mu.Unlock()
	// The single writer serializes subscription changes and heartbeat frames.
	var writeWG sync.WaitGroup
	writeWG.Add(1)
	go func() {
		defer writeWG.Done()
		defer cancel()
		write := func(frames [][]byte) bool {
			for _, payload := range frames {
				wc, stop := context.WithTimeout(sessCtx, wsWriteTimeout)
				err := conn.Write(wc, websocket.MessageText, payload)
				stop()
				if err != nil {
					return false
				}
			}
			return true
		}
		active := map[string]bool{}
		mids := false
		syncSubs := func() bool {
			desired := map[string]bool{}
			var add, remove []string
			for _, sym := range h.snapshotDesiredSymbols(vr) {
				desired[sym] = true
				if !active[sym] {
					add = append(add, sym)
				}
			}
			for sym := range active {
				if !desired[sym] {
					remove = append(remove, sym)
				}
			}
			sort.Strings(remove)
			sort.Strings(add)
			if len(remove) > 0 && !write(adapter.unsubscribePayloads(remove)) || len(add) > 0 && !write(adapter.subscribePayloads(add)) {
				return false
			}
			active = desired
			if a, ok := adapter.(interface{ allMidsPayloads(string) [][]byte }); ok && mids != h.wantsAllMids(vr) {
				mids = !mids
				op := "subscribe"
				if !mids {
					op = "unsubscribe"
				}
				if vr.venue == VenueBinance {
					op = strings.ToUpper(op)
				}
				return write(a.allMidsPayloads(op))
			}
			return true
		}
		if !syncSubs() {
			return
		}
		h.subscribed(sessCtx, vr, seq)
		pingIv := adapter.pingInterval()
		var pingC <-chan time.Time
		if pingIv > 0 {
			ticker := time.NewTicker(pingIv)
			defer ticker.Stop()
			pingC = ticker.C
		}

		for {
			select {
			case <-sessCtx.Done():
				return
			case <-vr.pokeCh:
				if !syncSubs() {
					return
				}
			case <-pingC:
				if p := adapter.pingPayload(); len(p) > 0 && !write([][]byte{p}) {
					return
				}
			}
		}
	}()
	emitTrade := func(canonSym string, t TradeTick) {
		if isFinitePositive(t.Price) && isFinitePositive(t.Size) && t.Time > 0 && sessCtx.Err() == nil {
			h.ingestTrade(vr.venue, canonSym, t)
		}
	}
	emitBook := func(canonSym string, snap OrderBookSnapshot) {
		if sessCtx.Err() != nil {
			return
		}
		// A late gap for an unsubscribed symbol must not tear down its peers.
		active := h.ingestOrderBook(vr.venue, canonSym, snap)
		if active && snap.Source == "sequence-gap" && vr.venue != VenueBinance {
			cancel()
		}
	}
	if lazySetter, ok := adapter.(wsLazyBookSetter); ok {
		lazySetter.setLazyBookEmitter(func(canonSym string, build func() OrderBookSnapshot) {
			if sessCtx.Err() == nil {
				h.ingestOrderBookLazy(vr.venue, canonSym, build)
			}
		})
	}
	emitLiq := func(ev LiquidationEvent) {
		h.ingestLiquidation(ev)
	}
	mids := func(values map[string]float64) {
		if sessCtx.Err() == nil {
			h.ingestAllMids(vr.venue, values)
		}
	}
	gap := func(sym string) { emitBook(sym, OrderBookSnapshot{Source: "sequence-gap"}) }
	switch a := adapter.(type) {
	case *okxWSAdapter:
		a.onGap = gap
	case *deribitWSAdapter:
		a.onGap = gap
	case *hyperliquidWSAdapter:
		a.onAllMids = mids
	case *lighterWSAdapter:
		a.onAllMids = mids
		a.onMarketStats = func(sym string, stats LighterMarketStats) {
			if h.onLighterStats != nil {
				h.onLighterStats(vr.venue, sym, stats)
			}
		}
	case *binanceWSAdapter:
		a.onAllMids = mids
	}
	// A silent socket cannot remain subscribed indefinitely. Heartbeats
	// keep transport alive but never advance the instrument clock.
	const silence = 90 * time.Second
	watchdog := time.AfterFunc(silence, cancel)
	defer watchdog.Stop()
	for {
		_, raw, err := conn.Read(sessCtx)
		if err != nil || sessCtx.Err() != nil {
			break
		}
		h.mu.Lock()
		watchdog.Reset(silence)
		vr.messageMs = h.now().UnixMilli()
		h.mu.Unlock()
		adapter.handleFrame(raw, emitTrade, emitBook, emitLiq)
		if sessCtx.Err() != nil {
			break
		}
	}
	cancel()
	h.dropped(vr, seq)
	_ = conn.CloseNow()
	writeWG.Wait()
	if worker, ok := adapter.(interface{ wait() }); ok {
		worker.wait()
	}
}
