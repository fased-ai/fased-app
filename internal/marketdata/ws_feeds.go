package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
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
	hadSession := false
	var disconnectedAt time.Time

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
		_ = h.runVenueSession(ctx, vr, hadSession, disconnectedAt)
		if ctx.Err() != nil {
			return
		}
		hadSession = true
		disconnectedAt = h.now()
		if disconnectedAt.Sub(connectedAt) >= 15*time.Second {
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
		return &bybitWSAdapter{
			now:   h.now,
			books: make(map[string]*l2BookState),
		}
	case VenueOKX:
		return &okxWSAdapter{
			now:   h.now,
			books: make(map[string]*l2BookState),
		}
	case VenueDeribit:
		return &deribitWSAdapter{
			now:   h.now,
			books: make(map[string]*l2BookState),
		}
	case VenueKraken:
		return &krakenWSAdapter{
			books: make(map[string]*l2BookState),
			now:   h.now,
		}
	case VenueCoinbase:
		return &coinbaseWSAdapter{
			now:   h.now,
			books: make(map[string]*l2BookState),
		}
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

func (h *FeedHub) runVenueSession(ctx context.Context, vr *venueRunner, isReconnect bool, disconnectedAt time.Time) error {
	conn, dialedURL, isOverride, err := h.dialVenue(ctx, vr.venue)
	if err != nil {
		return err
	}
	defer conn.CloseNow()

	sessCtx, sessCancel := context.WithCancel(ctx)
	defer sessCancel()

	adapter := h.newSessionAdapter(sessCtx, vr.venue, dialedURL, isOverride)
	if adapter == nil {
		return fmt.Errorf("unsupported WS adapter %q", vr.venue)
	}

	readyCh := make(chan struct{})
	var readyOnce sync.Once

	// Dedicated writer owns all conn.Write calls and tracks active upstream subscriptions.
	var writeWG sync.WaitGroup
	writeErrCh := make(chan error, 1)
	writeWG.Add(1)
	go func() {
		defer writeWG.Done()
		active := make(map[string]bool)
		allMidsActive := false
		syncSubs := func() error {
			desiredList := h.snapshotDesiredSymbols(vr)
			desired := make(map[string]bool, len(desiredList))
			var toSub, toUnsub []string
			for _, sym := range desiredList {
				desired[sym] = true
				if !active[sym] {
					toSub = append(toSub, sym)
				}
			}
			for sym := range active {
				if !desired[sym] {
					toUnsub = append(toUnsub, sym)
				}
			}
			sort.Strings(toUnsub)
			sort.Strings(toSub)
			if len(toUnsub) > 0 {
				for _, payload := range adapter.unsubscribePayloads(toUnsub) {
					wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
					err := conn.Write(wCtx, websocket.MessageText, payload)
					cancel()
					if err != nil {
						return err
					}
				}
				for _, sym := range toUnsub {
					delete(active, sym)
				}
			}
			if len(toSub) > 0 {
				for _, payload := range adapter.subscribePayloads(toSub) {
					wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
					err := conn.Write(wCtx, websocket.MessageText, payload)
					cancel()
					if err != nil {
						return err
					}
				}
				for _, sym := range toSub {
					active[sym] = true
				}
			}
			if hlAdapter, isHL := adapter.(*hyperliquidWSAdapter); isHL {
				wantMids := h.wantsAllMids(vr)
				if wantMids && !allMidsActive {
					for _, payload := range hlAdapter.allMidsPayloads("subscribe") {
						wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
						err := conn.Write(wCtx, websocket.MessageText, payload)
						cancel()
						if err != nil {
							return err
						}
					}
					allMidsActive = true
				} else if !wantMids && allMidsActive {
					for _, payload := range hlAdapter.allMidsPayloads("unsubscribe") {
						wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
						err := conn.Write(wCtx, websocket.MessageText, payload)
						cancel()
						if err != nil {
							return err
						}
					}
					allMidsActive = false
				}
			}
			if ltAdapter, isLT := adapter.(*lighterWSAdapter); isLT {
				wantMids := h.wantsAllMids(vr)
				if wantMids && !allMidsActive {
					for _, payload := range ltAdapter.allMidsPayloads("subscribe") {
						wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
						err := conn.Write(wCtx, websocket.MessageText, payload)
						cancel()
						if err != nil {
							return err
						}
					}
					allMidsActive = true
				} else if !wantMids && allMidsActive {
					for _, payload := range ltAdapter.allMidsPayloads("unsubscribe") {
						wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
						err := conn.Write(wCtx, websocket.MessageText, payload)
						cancel()
						if err != nil {
							return err
						}
					}
					allMidsActive = false
				}
			}
			if bnAdapter, isBN := adapter.(*binanceWSAdapter); isBN {
				wantMids := h.wantsAllMids(vr)
				if wantMids && !allMidsActive {
					for _, payload := range bnAdapter.allMidsPayloads("SUBSCRIBE") {
						wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
						err := conn.Write(wCtx, websocket.MessageText, payload)
						cancel()
						if err != nil {
							return err
						}
					}
					allMidsActive = true
				} else if !wantMids && allMidsActive {
					for _, payload := range bnAdapter.allMidsPayloads("UNSUBSCRIBE") {
						wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
						err := conn.Write(wCtx, websocket.MessageText, payload)
						cancel()
						if err != nil {
							return err
						}
					}
					allMidsActive = false
				}
			}
			return nil
		}

		if err := syncSubs(); err != nil {
			writeErrCh <- err
			sessCancel()
			return
		}
		readyOnce.Do(func() { close(readyCh) })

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
				if err := syncSubs(); err != nil {
					writeErrCh <- err
					sessCancel()
					return
				}
			case <-pingC:
				if payload := adapter.pingPayload(); len(payload) > 0 {
					wCtx, cancel := context.WithTimeout(sessCtx, wsWriteTimeout)
					err := conn.Write(wCtx, websocket.MessageText, payload)
					cancel()
					if err != nil {
						writeErrCh <- err
						sessCancel()
						return
					}
				}
			}
		}
	}()

	if isReconnect && h.onReconnect != nil {
		select {
		case <-readyCh:
			syms := h.snapshotDesiredSymbols(vr)
			if len(syms) > 0 {
				h.wg.Add(1)
				go func(venue string, symbols []string, discAt time.Time) {
					defer h.wg.Done()
					healCtx, healCancel := context.WithTimeout(sessCtx, 15*time.Second)
					defer healCancel()
					h.onReconnect(healCtx, venue, symbols, discAt)
				}(vr.venue, syms, disconnectedAt)
			}
		case <-sessCtx.Done():
		}
	}

	emitTrade := func(canonSym string, t TradeTick) {
		h.ingestTrade(vr.venue, canonSym, t)
	}
	emitBook := func(canonSym string, snap OrderBookSnapshot) {
		h.ingestOrderBook(vr.venue, canonSym, snap)
	}
	if lazySetter, ok := adapter.(wsLazyBookSetter); ok {
		lazySetter.setLazyBookEmitter(func(canonSym string, build func() OrderBookSnapshot) {
			h.ingestOrderBookLazy(vr.venue, canonSym, build)
		})
	}
	emitLiq := func(ev LiquidationEvent) {
		h.ingestLiquidation(ev)
	}
	if hlAdapter, isHL := adapter.(*hyperliquidWSAdapter); isHL {
		hlAdapter.onAllMids = func(mids map[string]float64) {
			h.ingestAllMids(vr.venue, mids)
		}
	}
	if ltAdapter, isLT := adapter.(*lighterWSAdapter); isLT {
		ltAdapter.onAllMids = func(mids map[string]float64) {
			h.ingestAllMids(vr.venue, mids)
		}
		ltAdapter.onMarketStats = func(canonSym string, stats LighterMarketStats) {
			if h.onLighterStats != nil {
				h.onLighterStats(vr.venue, canonSym, stats)
			}
		}
	}

	if bnAdapter, isBN := adapter.(*binanceWSAdapter); isBN {
		bnAdapter.onAllMids = func(mids map[string]float64) {
			h.ingestAllMids(vr.venue, mids)
		}
	}

	var readErr error
	for {
		msgType, raw, err := conn.Read(sessCtx)
		if err != nil {
			readErr = err
			break
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}
		adapter.handleFrame(raw, emitTrade, emitBook, emitLiq)
		if lt, ok := adapter.(*lighterWSAdapter); ok && lt.depthGap {
			readErr = errors.New("depth sequence gap, fresh snapshot required")
			break
		}
	}

	sessCancel()
	_ = conn.Close(websocket.StatusNormalClosure, "")
	_ = conn.CloseNow()
	writeWG.Wait()
	if ba, ok := adapter.(*binanceWSAdapter); ok {
		ba.wait()
	}

	select {
	case wErr := <-writeErrCh:
		if readErr == nil {
			return wErr
		}
	default:
	}
	return readErr
}

// --- Hyperliquid adapter ---

type hyperliquidWSAdapter struct {
	venue      string
	now        func() time.Time
	onAllMids  func(map[string]float64)
	dexNamesFn func() []string
}

func (a *hyperliquidWSAdapter) allMidsPayloads(method string) [][]byte {
	mainRaw, _ := json.Marshal(map[string]any{
		"method": method,
		"subscription": map[string]string{
			"type": "allMids",
		},
	})
	out := [][]byte{mainRaw}
	var dexes []string
	if a.dexNamesFn != nil {
		dexes = a.dexNamesFn()
	}
	if len(dexes) == 0 && a.effectiveVenue() == VenueHyperliquid {
		dexes = []string{"xyz"}
	}
	seen := make(map[string]struct{}, len(dexes))
	for _, rawDex := range dexes {
		d := strings.TrimSpace(rawDex)
		if d == "" {
			continue
		}
		low := strings.ToLower(d)
		if _, dup := seen[low]; dup {
			continue
		}
		seen[low] = struct{}{}
		dexRaw, _ := json.Marshal(map[string]any{
			"method": method,
			"subscription": map[string]string{
				"type": "allMids",
				"dex":  d,
			},
		})
		out = append(out, dexRaw)
	}
	return out
}

func (a *hyperliquidWSAdapter) effectiveVenue() string {
	if a.venue == VenueHyperliquidTestnet {
		return VenueHyperliquidTestnet
	}
	return VenueHyperliquid
}

func (a *hyperliquidWSAdapter) pingInterval() time.Duration { return 25 * time.Second }
func (a *hyperliquidWSAdapter) pingPayload() []byte         { return []byte(`{"method":"ping"}`) }

func (a *hyperliquidWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("subscribe", canonSyms)
}

func (a *hyperliquidWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("unsubscribe", canonSyms)
}

func (a *hyperliquidWSAdapter) opPayloads(method string, canonSyms []string) [][]byte {
	out := make([][]byte, 0, len(canonSyms)*2)
	for _, sym := range canonSyms {
		for _, subType := range []string{"trades", "l2Book"} {
			if raw, err := json.Marshal(map[string]any{
				"method": method,
				"subscription": map[string]string{
					"type": subType,
					"coin": sym,
				},
			}); err == nil {
				out = append(out, raw)
			}
		}
	}
	return out
}

func (a *hyperliquidWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	_ func(LiquidationEvent),
) {
	var env struct {
		Channel string          `json:"channel"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil || len(env.Data) == 0 {
		return
	}
	switch env.Channel {
	case "trades":
		var rows []struct {
			Coin string `json:"coin"`
			Px   string `json:"px"`
			Sz   string `json:"sz"`
			Side string `json:"side"`
			Time int64  `json:"time"`
			Tid  int64  `json:"tid"`
		}
		if json.Unmarshal(env.Data, &rows) != nil {
			return
		}
		for _, r := range rows {
			px, okP := parseFloatStrict(r.Px)
			sz, okS := parseFloatStrict(r.Sz)
			if !okP || !okS || px <= 0 || strings.TrimSpace(r.Coin) == "" {
				continue
			}
			side := hyperliquidTradeSide(r.Side)
			ts := r.Time
			if ts <= 0 {
				ts = a.now().UTC().UnixMilli()
			}
			v := a.effectiveVenue()
			canon := venueQuerySymbol(v, r.Coin)
			emitTrade(canon, TradeTick{
				ID:    strconv.FormatInt(r.Tid, 10),
				Time:  ts,
				Price: px,
				Size:  sz,
				Side:  side,
			})
		}
	case "l2Book":
		var book struct {
			Coin   string `json:"coin"`
			Time   int64  `json:"time"`
			Levels [][]struct {
				Px string `json:"px"`
				Sz string `json:"sz"`
			} `json:"levels"`
		}
		if json.Unmarshal(env.Data, &book) != nil || len(book.Levels) < 2 || strings.TrimSpace(book.Coin) == "" {
			return
		}
		bids := parseBookLevels(book.Levels[0], true)
		asks := parseBookLevels(book.Levels[1], false)
		v := a.effectiveVenue()
		canon := venueQuerySymbol(v, book.Coin)
		ts := book.Time
		if ts <= 0 {
			ts = a.now().UTC().UnixMilli()
		}
		emitBook(canon, buildOrderBookSnapshot(v, canon, ts, bids, asks, v))
	case "allMids":
		if a.onAllMids == nil {
			return
		}
		var payload struct {
			Mids map[string]string `json:"mids"`
		}
		if json.Unmarshal(env.Data, &payload) != nil || len(payload.Mids) == 0 {
			return
		}
		parsed := make(map[string]float64, len(payload.Mids))
		for coin, rawPx := range payload.Mids {
			if px, ok := parseFloatStrict(rawPx); ok && px > 0 && strings.TrimSpace(coin) != "" {
				parsed[coin] = px
			}
		}
		if len(parsed) > 0 {
			a.onAllMids(parsed)
		}
	}
}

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

func (b *l2BookState) depthCounts() (bids, asks int) {
	b.mu.Lock()
	bids = len(b.bids)
	asks = len(b.asks)
	b.mu.Unlock()
	return bids, asks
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
	bids := make([]OrderBookLevel, 0, len(b.bids))
	for px, sz := range b.bids {
		if sz > 0 {
			bids = append(bids, OrderBookLevel{Price: px, Size: sz})
		}
	}
	asks := make([]OrderBookLevel, 0, len(b.asks))
	for px, sz := range b.asks {
		if sz > 0 {
			asks = append(asks, OrderBookLevel{Price: px, Size: sz})
		}
	}
	seq, verified := int64(0), false
	if venue == VenueLighter || venue == VenueLighterTestnet {
		seq, verified = b.lastSeq, b.verified
	}
	b.mu.Unlock()

	sort.Slice(bids, func(i, j int) bool { return bids[i].Price > bids[j].Price })
	if len(bids) > maxLevels {
		bids = bids[:maxLevels]
	}
	var runBid float64
	for i := range bids {
		runBid += bids[i].Size
		bids[i].Total = runBid
	}

	sort.Slice(asks, func(i, j int) bool { return asks[i].Price < asks[j].Price })
	if len(asks) > maxLevels {
		asks = asks[:maxLevels]
	}
	var runAsk float64
	for i := range asks {
		runAsk += asks[i].Size
		asks[i].Total = runAsk
	}

	book := buildOrderBookSnapshot(venue, symbol, tsMs, bids, asks, venue)
	book.Sequence = seq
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

// --- Binance Futures + Spot adapter (with REST depth snapshot gate & forceOrder liquidations) ---

type binanceDepthDelta struct {
	FirstID     int64
	FinalID     int64
	PrevFinalID int64
	EventTimeMs int64
	Bids        [][2]float64
	Asks        [][2]float64
}

type binanceDiffBookState struct {
	book        *l2BookState
	pending     []binanceDepthDelta
	syncing     bool
	isFutures   bool
	lastRetryAt time.Time
}

type binanceWSAdapter struct {
	now        func() time.Time
	isFutures  bool
	isOverride bool
	ctx        context.Context
	depthFn    func(ctx context.Context, venue, symbol string, futures bool) (OrderBookSnapshot, int64, error)
	lazyBook   func(canonSym string, build func() OrderBookSnapshot)
	reqID      int64
	mu         sync.Mutex
	books      map[string]*binanceDiffBookState
	onAllMids  func(mids map[string]float64)
	wg         sync.WaitGroup
}

func (a *binanceWSAdapter) setLazyBookEmitter(fn func(canonSym string, build func() OrderBookSnapshot)) {
	a.lazyBook = fn
}

func (a *binanceWSAdapter) pingInterval() time.Duration { return 0 }
func (a *binanceWSAdapter) pingPayload() []byte         { return nil }
func (a *binanceWSAdapter) wait()                       { a.wg.Wait() }

func (a *binanceWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("SUBSCRIBE", canonSyms)
}

func (a *binanceWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.mu.Lock()
	for _, sym := range canonSyms {
		delete(a.books, strings.ToUpper(strings.TrimSpace(sym)))
		delete(a.books, sym)
	}
	a.mu.Unlock()
	return a.opPayloads("UNSUBSCRIBE", canonSyms)
}

func (a *binanceWSAdapter) allMidsPayloads(method string) [][]byte {
	a.reqID++
	raw, err := json.Marshal(map[string]any{
		"method": method,
		"params": []string{"!miniTicker@arr"},
		"id":     a.reqID,
	})
	if err != nil {
		return nil
	}
	return [][]byte{raw}
}

func (a *binanceWSAdapter) opPayloads(method string, canonSyms []string) [][]byte {
	if len(canonSyms) == 0 {
		return nil
	}
	params := make([]string, 0, len(canonSyms)*4)
	for _, sym := range canonSyms {
		lower := strings.ToLower(strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(sym)), "-PERP"))
		switch {
		case a.isOverride:
			params = append(params, lower+"@trade", lower+"@depth@100ms", lower+"@forceOrder")
		case a.isFutures:
			params = append(params, lower+"@aggTrade", lower+"@depth@100ms", lower+"@forceOrder")
		default:
			params = append(params, lower+"@trade", lower+"@depth@100ms")
		}
	}
	a.reqID++
	raw, err := json.Marshal(map[string]any{
		"method": method,
		"params": params,
		"id":     a.reqID,
	})
	if err != nil {
		return nil
	}
	return [][]byte{raw}
}

func (a *binanceWSAdapter) ensureSnapshotAsync(
	canon string,
	futures bool,
	emitBook func(string, OrderBookSnapshot),
) {
	if a.depthFn == nil {
		return
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	if a.books == nil {
		a.books = make(map[string]*binanceDiffBookState)
	}
	st, ok := a.books[canon]
	if !ok {
		st = &binanceDiffBookState{book: newL2BookState(), isFutures: futures}
		a.books[canon] = st
	}
	now := time.Now()
	if a.now != nil {
		now = a.now()
	}
	if st.syncing || (!st.lastRetryAt.IsZero() && now.Sub(st.lastRetryAt) < time.Second) {
		a.mu.Unlock()
		return
	}
	st.syncing = true
	st.lastRetryAt = now
	a.mu.Unlock()

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		sCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		snap, lastUpdateID, err := a.depthFn(sCtx, VenueBinance, canon, futures)
		cancel()

		a.mu.Lock()
		stCur := a.books[canon]
		if stCur == nil {
			a.mu.Unlock()
			return
		}
		stCur.syncing = false
		if err != nil || lastUpdateID <= 0 || (len(snap.Bids) == 0 && len(snap.Asks) == 0) {
			a.mu.Unlock()
			return
		}
		stCur.book.seedSnapshotLevels(snap.Bids, snap.Asks, lastUpdateID)
		pending := stCur.pending
		stCur.pending = nil
		appliedAny := false
		for _, ev := range pending {
			if ev.FinalID < lastUpdateID {
				continue
			}
			if !appliedAny && ev.FirstID > lastUpdateID+1 {
				// Buffered deltas started too far ahead of REST snapshot; wait for fresher snapshot.
				stCur.book.reset()
				a.mu.Unlock()
				return
			}
			if ev.FinalID <= stCur.book.lastSeq {
				continue
			}
			stCur.book.applyPairs(ev.Bids, ev.Asks)
			stCur.book.lastSeq = ev.FinalID
			appliedAny = true
		}
		ts := snap.Time
		if ts <= 0 && a.now != nil {
			ts = a.now().UTC().UnixMilli()
		}
		bookRef := stCur.book
		a.mu.Unlock()
		emitStateBook(a.lazyBook, emitBook, bookRef, VenueBinance, canon, ts)
	}()
}

func (a *binanceWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	emitLiq func(LiquidationEvent),
) {
	var env struct {
		Stream string          `json:"stream"`
		Data   json.RawMessage `json:"data"`
	}
	payload := raw
	streamSym := ""
	if json.Unmarshal(raw, &env) == nil && env.Stream != "" && len(env.Data) > 0 {
		payload = env.Data
		if idx := strings.IndexByte(env.Stream, '@'); idx > 0 {
			streamSym = strings.ToUpper(env.Stream[:idx])
		}
	}
	payloadStr := string(payload)

	// 0. !miniTicker@arr allMids broadcast
	if (env.Stream == "!miniTicker@arr" || strings.HasPrefix(strings.TrimSpace(payloadStr), "[")) && a.onAllMids != nil {
		var rows []struct {
			Symbol string `json:"s"`
			Close  string `json:"c"`
		}
		if json.Unmarshal(payload, &rows) == nil && len(rows) > 0 {
			mids := make(map[string]float64, len(rows))
			for _, r := range rows {
				sym := strings.ToUpper(strings.TrimSpace(r.Symbol))
				px, okP := parseFloatStrict(r.Close)
				if sym == "" || !okP || px <= 0 {
					continue
				}
				if a.isFutures {
					mids[sym+"-PERP"] = px
				} else {
					mids[sym] = px
				}
			}
			if len(mids) > 0 {
				a.onAllMids(mids)
			}
			return
		}
	}

	// 1. Live forceOrder liquidations (Futures)
	if strings.Contains(env.Stream, "@forceOrder") || strings.Contains(payloadStr, `"e":"forceOrder"`) {
		var msg struct {
			Event string `json:"e"`
			Order struct {
				Symbol string `json:"s"`
				Side   string `json:"S"`
				Price  string `json:"p"`
				AvgPx  string `json:"ap"`
				Qty    string `json:"q"`
				Filled string `json:"z"`
				LastQ  string `json:"l"`
				Time   int64  `json:"T"`
			} `json:"o"`
			EventTime int64 `json:"E"`
		}
		if json.Unmarshal(payload, &msg) != nil || msg.Order.Symbol == "" {
			return
		}
		px, okP := parseFloatStrict(firstNonEmptyStr(msg.Order.AvgPx, msg.Order.Price))
		sz, okS := parseFloatStrict(firstNonEmptyStr(msg.Order.Filled, msg.Order.LastQ, msg.Order.Qty))
		if !okP || !okS || px <= 0 || sz <= 0 {
			return
		}
		liqSide := "long"
		if strings.EqualFold(msg.Order.Side, "BUY") {
			liqSide = "short"
		}
		ts := msg.Order.Time
		if ts <= 0 {
			ts = msg.EventTime
		}
		if ts <= 0 && a.now != nil {
			ts = a.now().UTC().UnixMilli()
		}
		if emitLiq != nil {
			emitLiq(LiquidationEvent{
				Venue:       VenueBinance,
				Symbol:      strings.ToUpper(strings.TrimSpace(msg.Order.Symbol)),
				Base:        NormalizeBaseAsset(msg.Order.Symbol),
				Time:        ts,
				Side:        liqSide,
				Price:       px,
				Size:        sz,
				NotionalUSD: px * sz,
			})
		}
		return
	}

	// 2. Spot @trade or Futures @aggTrade
	if strings.Contains(env.Stream, "@trade") || strings.Contains(env.Stream, "@aggTrade") ||
		(env.Stream == "" && (strings.Contains(payloadStr, `"e":"trade"`) || strings.Contains(payloadStr, `"e":"aggTrade"`))) {
		var tr struct {
			Event        string `json:"e"`
			Symbol       string `json:"s"`
			TradeID      int64  `json:"t"`
			AggID        int64  `json:"a"`
			Price        string `json:"p"`
			Qty          string `json:"q"`
			TradeTime    int64  `json:"T"`
			EventTime    int64  `json:"E"`
			IsBuyerMaker bool   `json:"m"`
		}
		if json.Unmarshal(payload, &tr) != nil {
			return
		}
		px, okP := parseFloatStrict(tr.Price)
		sz, okS := parseFloatStrict(tr.Qty)
		if !okP || !okS || px <= 0 {
			return
		}
		canon := strings.ToUpper(strings.TrimSpace(tr.Symbol))
		if canon == "" {
			canon = streamSym
		}
		if canon == "" {
			return
		}
		side := "buy"
		if tr.IsBuyerMaker {
			side = "sell"
		}
		ts := tr.TradeTime
		if ts <= 0 {
			ts = tr.EventTime
		}
		if ts <= 0 && a.now != nil {
			ts = a.now().UTC().UnixMilli()
		}
		tid := tr.TradeID
		if tid == 0 {
			tid = tr.AggID
		}
		emitTrade(canon, TradeTick{
			ID:    strconv.FormatInt(tid, 10),
			Time:  ts,
			Price: px,
			Size:  sz,
			Side:  side,
		})
		return
	}

	// 3. Diff depth (@depth / depthUpdate) with REST snapshot-before-delta gate & pu continuity check
	if strings.Contains(payloadStr, `"e":"depthUpdate"`) || (strings.Contains(env.Stream, "@depth") && strings.Contains(payloadStr, `"b"`)) {
		var d struct {
			Event       string     `json:"e"`
			Symbol      string     `json:"s"`
			EventTime   int64      `json:"E"`
			FirstID     int64      `json:"U"`
			FinalID     int64      `json:"u"`
			PrevFinalID int64      `json:"pu"`
			Bids        [][]string `json:"b"`
			Asks        [][]string `json:"a"`
		}
		if json.Unmarshal(payload, &d) != nil {
			return
		}
		canon := strings.ToUpper(strings.TrimSpace(d.Symbol))
		if canon == "" {
			canon = streamSym
		}
		if canon == "" {
			return
		}
		ts := d.EventTime
		if ts <= 0 && a.now != nil {
			ts = a.now().UTC().UnixMilli()
		}
		evt := binanceDepthDelta{
			FirstID:     d.FirstID,
			FinalID:     d.FinalID,
			PrevFinalID: d.PrevFinalID,
			EventTimeMs: ts,
			Bids:        parseStringLevelPairs(d.Bids),
			Asks:        parseStringLevelPairs(d.Asks),
		}
		futures := a.isFutures || d.PrevFinalID > 0

		a.mu.Lock()
		if a.books == nil {
			a.books = make(map[string]*binanceDiffBookState)
		}
		st, ok := a.books[canon]
		if !ok {
			st = &binanceDiffBookState{book: newL2BookState(), isFutures: futures}
			a.books[canon] = st
		}
		if !st.book.initialized {
			if len(st.pending) < 256 {
				st.pending = append(st.pending, evt)
			}
			a.mu.Unlock()
			a.ensureSnapshotAsync(canon, futures, emitBook)
			return
		}
		if evt.FinalID > 0 && st.book.lastSeq > 0 && evt.FinalID <= st.book.lastSeq {
			a.mu.Unlock()
			return
		}
		seqGap := false
		if futures {
			if st.book.lastSeq > 0 && evt.PrevFinalID > 0 && evt.PrevFinalID != st.book.lastSeq {
				seqGap = true
			}
		} else {
			if st.book.lastSeq > 0 && evt.FirstID > st.book.lastSeq+1 {
				seqGap = true
			}
		}
		if seqGap {
			st.book.reset()
			st.pending = append(st.pending[:0], evt)
			a.mu.Unlock()
			a.ensureSnapshotAsync(canon, futures, emitBook)
			return
		}
		st.book.applyPairs(evt.Bids, evt.Asks)
		if evt.FinalID > 0 {
			st.book.lastSeq = evt.FinalID
		}
		bookRef := st.book
		a.mu.Unlock()
		emitStateBook(a.lazyBook, emitBook, bookRef, VenueBinance, canon, ts)
		return
	}

	// 4. Full partial snapshot fallback (@depth20@100ms, Spot legacy / mock servers)
	if strings.Contains(env.Stream, "@depth") || strings.Contains(payloadStr, `"bids"`) {
		if streamSym == "" {
			return
		}
		nowMs := time.Now().UTC().UnixMilli()
		if a.now != nil {
			nowMs = a.now().UTC().UnixMilli()
		}
		snap, lastID, err := ParseBinanceDepthWithSeq(payload, VenueBinance, streamSym, nowMs)
		if err == nil {
			a.mu.Lock()
			if a.books == nil {
				a.books = make(map[string]*binanceDiffBookState)
			}
			st, ok := a.books[streamSym]
			if !ok {
				st = &binanceDiffBookState{book: newL2BookState()}
				a.books[streamSym] = st
			}
			st.book.seedSnapshotLevels(snap.Bids, snap.Asks, lastID)
			a.mu.Unlock()
			emitBook(streamSym, snap)
		}
	}
}

// --- Bybit v5 adapter (snapshot-before-delta gate + allLiquidation) ---

type bybitWSAdapter struct {
	now      func() time.Time
	lazyBook func(canonSym string, build func() OrderBookSnapshot)
	mu       sync.Mutex
	books    map[string]*l2BookState
}

func (a *bybitWSAdapter) setLazyBookEmitter(fn func(canonSym string, build func() OrderBookSnapshot)) {
	a.lazyBook = fn
}

func (a *bybitWSAdapter) pingInterval() time.Duration { return 20 * time.Second }
func (a *bybitWSAdapter) pingPayload() []byte         { return []byte(`{"op":"ping"}`) }

func (a *bybitWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("subscribe", canonSyms)
}

func (a *bybitWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.mu.Lock()
	for _, sym := range canonSyms {
		delete(a.books, sym)
		delete(a.books, strings.ToUpper(strings.TrimSpace(sym)))
	}
	a.mu.Unlock()
	return a.opPayloads("unsubscribe", canonSyms)
}

func (a *bybitWSAdapter) opPayloads(op string, canonSyms []string) [][]byte {
	if len(canonSyms) == 0 {
		return nil
	}
	args := make([]string, 0, len(canonSyms)*3)
	for _, sym := range canonSyms {
		args = append(args, "publicTrade."+sym, "orderbook.50."+sym, "allLiquidation."+sym)
	}
	raw, err := json.Marshal(map[string]any{
		"op":   op,
		"args": args,
	})
	if err != nil {
		return nil
	}
	return [][]byte{raw}
}

func (a *bybitWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	emitLiq func(LiquidationEvent),
) {
	var env struct {
		Topic string          `json:"topic"`
		Type  string          `json:"type"`
		Ts    int64           `json:"ts"`
		Data  json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Topic == "" || len(env.Data) == 0 {
		return
	}
	if strings.HasPrefix(env.Topic, "publicTrade.") {
		sym := strings.TrimPrefix(env.Topic, "publicTrade.")
		var rows []struct {
			ExecID string `json:"i"`
			Time   int64  `json:"T"`
			Price  string `json:"p"`
			Size   string `json:"v"`
			Side   string `json:"S"`
		}
		if json.Unmarshal(env.Data, &rows) != nil {
			return
		}
		for _, r := range rows {
			px, okP := parseFloatStrict(r.Price)
			sz, okS := parseFloatStrict(r.Size)
			if !okP || !okS || px <= 0 {
				continue
			}
			side := "sell"
			if strings.EqualFold(r.Side, "Buy") {
				side = "buy"
			}
			emitTrade(sym, TradeTick{
				ID:    r.ExecID,
				Time:  r.Time,
				Price: px,
				Size:  sz,
				Side:  side,
			})
		}
		return
	}
	if strings.HasPrefix(env.Topic, "allLiquidation.") {
		if emitLiq == nil {
			return
		}
		type bybitLiqRow struct {
			Time   int64  `json:"T"`
			Symbol string `json:"s"`
			Side   string `json:"S"`
			Size   string `json:"v"`
			Price  string `json:"p"`
		}
		var rows []bybitLiqRow
		if err := json.Unmarshal(env.Data, &rows); err != nil {
			var single bybitLiqRow
			if json.Unmarshal(env.Data, &single) == nil && single.Symbol != "" {
				rows = []bybitLiqRow{single}
			}
		}
		fallbackSym := strings.TrimPrefix(env.Topic, "allLiquidation.")
		for _, r := range rows {
			sym := firstNonEmptyStr(r.Symbol, fallbackSym)
			px, okP := parseFloatStrict(r.Price)
			sz, okS := parseFloatStrict(r.Size)
			if !okP || !okS || px <= 0 || sz <= 0 || sym == "" {
				continue
			}
			// On Bybit allLiquidation, "Buy" closes a short (short liquidated), "Sell" closes a long (long liquidated).
			liqSide := "long"
			if strings.EqualFold(r.Side, "Buy") {
				liqSide = "short"
			}
			ts := r.Time
			if ts <= 0 {
				ts = env.Ts
			}
			if ts <= 0 && a.now != nil {
				ts = a.now().UTC().UnixMilli()
			}
			emitLiq(LiquidationEvent{
				Venue:       VenueBybit,
				Symbol:      strings.ToUpper(sym),
				Base:        NormalizeBaseAsset(sym),
				Time:        ts,
				Side:        liqSide,
				Price:       px,
				Size:        sz,
				NotionalUSD: px * sz,
			})
		}
		return
	}
	if strings.HasPrefix(env.Topic, "orderbook.") {
		var d struct {
			S   string     `json:"s"`
			B   [][]string `json:"b"`
			A   [][]string `json:"a"`
			U   int64      `json:"u"`
			Seq int64      `json:"seq"`
		}
		if json.Unmarshal(env.Data, &d) != nil || d.S == "" {
			return
		}
		a.mu.Lock()
		if a.books == nil {
			a.books = make(map[string]*l2BookState)
		}
		state, ok := a.books[d.S]
		if !ok {
			state = newL2BookState()
			a.books[d.S] = state
		}
		a.mu.Unlock()
		seq := d.Seq
		if seq <= 0 {
			seq = d.U
		}
		if env.Type == "snapshot" || d.U == 1 {
			state.resetSnapshot(seq)
		} else if !state.initialized {
			// Drop deltas arriving before initial snapshot.
			return
		} else if seq > 0 && state.lastSeq > 0 && seq < state.lastSeq {
			return
		} else if seq > state.lastSeq {
			state.lastSeq = seq
		}
		state.applyPairs(parseStringLevelPairs(d.B), parseStringLevelPairs(d.A))
		emitStateBook(a.lazyBook, emitBook, state, VenueBybit, d.S, env.Ts)
	}
}

// --- OKX v5 public WS adapter (trades, seqId-gated books, liquidation-orders) ---

type okxWSAdapter struct {
	now      func() time.Time
	lazyBook func(canonSym string, build func() OrderBookSnapshot)
	mu       sync.Mutex
	books    map[string]*l2BookState
}

func (a *okxWSAdapter) setLazyBookEmitter(fn func(canonSym string, build func() OrderBookSnapshot)) {
	a.lazyBook = fn
}

func (a *okxWSAdapter) pingInterval() time.Duration { return 25 * time.Second }
func (a *okxWSAdapter) pingPayload() []byte         { return []byte("ping") }

func (a *okxWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("subscribe", canonSyms)
}

func (a *okxWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.mu.Lock()
	for _, sym := range canonSyms {
		delete(a.books, sym)
		delete(a.books, venueQuerySymbol(VenueOKX, sym))
	}
	a.mu.Unlock()
	return a.opPayloads("unsubscribe", canonSyms)
}

func (a *okxWSAdapter) opPayloads(op string, canonSyms []string) [][]byte {
	if len(canonSyms) == 0 {
		return nil
	}
	args := make([]map[string]string, 0, len(canonSyms)*2+1)
	for _, sym := range canonSyms {
		instID := venueQuerySymbol(VenueOKX, sym)
		args = append(args,
			map[string]string{"channel": "trades", "instId": instID},
			map[string]string{"channel": "books", "instId": instID},
		)
	}
	if op == "subscribe" {
		args = append(args, map[string]string{"channel": "liquidation-orders", "instType": "SWAP"})
	}
	raw, err := json.Marshal(map[string]any{
		"op":   op,
		"args": args,
	})
	if err != nil {
		return nil
	}
	return [][]byte{raw}
}

func (a *okxWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	emitLiq func(LiquidationEvent),
) {
	if strings.TrimSpace(string(raw)) == "pong" {
		return
	}
	var env struct {
		Arg struct {
			Channel string `json:"channel"`
			InstID  string `json:"instId"`
		} `json:"arg"`
		Action string          `json:"action"`
		Data   json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Arg.Channel == "" || len(env.Data) == 0 {
		return
	}
	nowMs := time.Now().UTC().UnixMilli()
	if a.now != nil {
		nowMs = a.now().UTC().UnixMilli()
	}

	switch env.Arg.Channel {
	case "trades":
		var rows []struct {
			InstID  string `json:"instId"`
			TradeID string `json:"tradeId"`
			Px      string `json:"px"`
			Sz      string `json:"sz"`
			Side    string `json:"side"`
			Ts      string `json:"ts"`
		}
		if json.Unmarshal(env.Data, &rows) != nil {
			return
		}
		for _, r := range rows {
			inst := firstNonEmptyStr(r.InstID, env.Arg.InstID)
			px, okP := parseFloatStrict(r.Px)
			sz, okS := parseFloatStrict(r.Sz)
			if !okP || !okS || px <= 0 || inst == "" {
				continue
			}
			ts, _ := strconv.ParseInt(strings.TrimSpace(r.Ts), 10, 64)
			if ts <= 0 {
				ts = nowMs
			}
			side := "buy"
			if strings.EqualFold(r.Side, "sell") {
				side = "sell"
			}
			emitTrade(inst, TradeTick{
				ID:    r.TradeID,
				Time:  ts,
				Price: px,
				Size:  sz,
				Side:  side,
			})
		}

	case "books":
		var rows []struct {
			Bids      [][]string `json:"bids"`
			Asks      [][]string `json:"asks"`
			Ts        string     `json:"ts"`
			SeqID     int64      `json:"seqId"`
			PrevSeqID int64      `json:"prevSeqId"`
		}
		if json.Unmarshal(env.Data, &rows) != nil || env.Arg.InstID == "" {
			return
		}
		a.mu.Lock()
		if a.books == nil {
			a.books = make(map[string]*l2BookState)
		}
		state, ok := a.books[env.Arg.InstID]
		if !ok {
			state = newL2BookState()
			a.books[env.Arg.InstID] = state
		}
		a.mu.Unlock()
		for _, d := range rows {
			ts, _ := strconv.ParseInt(strings.TrimSpace(d.Ts), 10, 64)
			if ts <= 0 {
				ts = nowMs
			}
			if env.Action == "snapshot" || (env.Action == "" && !state.initialized && d.PrevSeqID <= 0) {
				state.resetSnapshot(d.SeqID)
			} else {
				if !state.initialized {
					continue
				}
				if d.PrevSeqID > 0 && state.lastSeq > 0 && d.PrevSeqID != state.lastSeq {
					// Sequence gap detected; clear initialized state so updates do not corrupt book.
					state.reset()
					continue
				}
				if d.SeqID > 0 {
					state.lastSeq = d.SeqID
				}
			}
			state.applyPairs(parseStringLevelPairs(d.Bids), parseStringLevelPairs(d.Asks))
			emitStateBook(a.lazyBook, emitBook, state, VenueOKX, env.Arg.InstID, ts)
		}

	case "liquidation-orders":
		if emitLiq == nil {
			return
		}
		var rows []struct {
			InstID  string `json:"instId"`
			Details []struct {
				Side    string `json:"side"`
				PosSide string `json:"posSide"`
				BkPx    string `json:"bkPx"`
				Sz      string `json:"sz"`
				Ts      string `json:"ts"`
			} `json:"details"`
		}
		if json.Unmarshal(env.Data, &rows) != nil {
			return
		}
		for _, r := range rows {
			inst := firstNonEmptyStr(r.InstID, env.Arg.InstID)
			if inst == "" {
				continue
			}
			for _, det := range r.Details {
				px, okP := parseFloatStrict(det.BkPx)
				sz, okS := parseFloatStrict(det.Sz)
				if !okP || !okS || px <= 0 || sz <= 0 {
					continue
				}
				ts, _ := strconv.ParseInt(strings.TrimSpace(det.Ts), 10, 64)
				if ts <= 0 {
					ts = nowMs
				}
				liqSide := "long"
				if strings.EqualFold(det.PosSide, "short") || (det.PosSide == "" && strings.EqualFold(det.Side, "buy")) {
					liqSide = "short"
				}
				base := NormalizeBaseAsset(inst)
				ctVal := defaultOKXSwapCtVal(base)
				baseSz := sz * ctVal
				notional := round2(px * baseSz)
				if notional <= 0 {
					continue
				}
				emitLiq(LiquidationEvent{
					Venue:       VenueOKX,
					Symbol:      inst,
					Base:        base,
					Time:        ts,
					Side:        liqSide,
					Price:       px,
					Size:        baseSz,
					NotionalUSD: notional,
				})
			}
		}
	}
}

// --- Deribit v2 WS adapter (JSON-RPC 2.0 book.<instr>.100ms & trades.<instr>.100ms) ---

type deribitWSAdapter struct {
	now      func() time.Time
	lazyBook func(canonSym string, build func() OrderBookSnapshot)
	reqID    int64
	mu       sync.Mutex
	books    map[string]*l2BookState
}

func (a *deribitWSAdapter) setLazyBookEmitter(fn func(canonSym string, build func() OrderBookSnapshot)) {
	a.lazyBook = fn
}

func (a *deribitWSAdapter) pingInterval() time.Duration { return 25 * time.Second }
func (a *deribitWSAdapter) pingPayload() []byte {
	a.reqID++
	b, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      a.reqID,
		"method":  "public/test",
	})
	return b
}

func (a *deribitWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("public/subscribe", canonSyms)
}

func (a *deribitWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.mu.Lock()
	for _, sym := range canonSyms {
		delete(a.books, sym)
		delete(a.books, venueQuerySymbol(VenueDeribit, sym))
	}
	a.mu.Unlock()
	return a.opPayloads("public/unsubscribe", canonSyms)
}

func (a *deribitWSAdapter) opPayloads(method string, canonSyms []string) [][]byte {
	if len(canonSyms) == 0 {
		return nil
	}
	channels := make([]string, 0, len(canonSyms)*2)
	for _, sym := range canonSyms {
		instr := venueQuerySymbol(VenueDeribit, sym)
		channels = append(channels, "trades."+instr+".100ms", "book."+instr+".100ms")
	}
	a.reqID++
	raw, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      a.reqID,
		"method":  method,
		"params": map[string]any{
			"channels": channels,
		},
	})
	if err != nil {
		return nil
	}
	return [][]byte{raw}
}

func parseDeribitBookLevels(rows [][]any) [][2]float64 {
	out := make([][2]float64, 0, len(rows))
	for _, r := range rows {
		switch len(r) {
		case 2:
			px, okP := parseFloatStrict(r[0])
			amt, okS := parseFloatStrict(r[1])
			if okP && okS && px > 0 {
				out = append(out, [2]float64{px, amt})
			}
		case 3:
			action, _ := r[0].(string)
			px, okP := parseFloatStrict(r[1])
			amt, okS := parseFloatStrict(r[2])
			if !okP || px <= 0 {
				continue
			}
			if strings.EqualFold(action, "delete") {
				amt = 0
			} else if !okS {
				continue
			}
			out = append(out, [2]float64{px, amt})
		}
	}
	return out
}

func (a *deribitWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	emitLiq func(LiquidationEvent),
) {
	var env struct {
		Method string `json:"method"`
		Params struct {
			Channel string          `json:"channel"`
			Data    json.RawMessage `json:"data"`
		} `json:"params"`
	}
	if json.Unmarshal(raw, &env) != nil || env.Method != "subscription" || len(env.Params.Data) == 0 {
		return
	}
	nowMs := time.Now().UTC().UnixMilli()
	if a.now != nil {
		nowMs = a.now().UTC().UnixMilli()
	}

	if strings.HasPrefix(env.Params.Channel, "trades.") {
		var rows []struct {
			TradeID        string  `json:"trade_id"`
			InstrumentName string  `json:"instrument_name"`
			Price          float64 `json:"price"`
			Amount         float64 `json:"amount"`
			Direction      string  `json:"direction"`
			Liquidation    string  `json:"liquidation"`
			Timestamp      int64   `json:"timestamp"`
		}
		if json.Unmarshal(env.Params.Data, &rows) != nil {
			return
		}
		for _, r := range rows {
			if !isFinitePositive(r.Price) || !isFinitePositive(r.Amount) || r.InstrumentName == "" {
				continue
			}
			ts := r.Timestamp
			if ts <= 0 {
				ts = nowMs
			}
			side := "buy"
			if strings.EqualFold(r.Direction, "sell") {
				side = "sell"
			}
			emitTrade(r.InstrumentName, TradeTick{
				ID:    r.TradeID,
				Time:  ts,
				Price: r.Price,
				Size:  r.Amount,
				Side:  side,
			})
			if emitLiq != nil && strings.TrimSpace(r.Liquidation) != "" {
				liqSide := "long"
				if side == "buy" {
					liqSide = "short"
				}
				notional := round2(r.Amount)
				baseSz := r.Amount / r.Price
				emitLiq(LiquidationEvent{
					ID:          "deribit-ws:" + r.TradeID,
					Venue:       VenueDeribit,
					Symbol:      r.InstrumentName,
					Base:        NormalizeBaseAsset(r.InstrumentName),
					Time:        ts,
					Side:        liqSide,
					Price:       r.Price,
					Size:        baseSz,
					NotionalUSD: notional,
				})
			}
		}
		return
	}

	if strings.HasPrefix(env.Params.Channel, "book.") {
		var d struct {
			Type           string  `json:"type"`
			InstrumentName string  `json:"instrument_name"`
			Timestamp      int64   `json:"timestamp"`
			ChangeID       int64   `json:"change_id"`
			PrevChangeID   int64   `json:"prev_change_id"`
			Bids           [][]any `json:"bids"`
			Asks           [][]any `json:"asks"`
		}
		if json.Unmarshal(env.Params.Data, &d) != nil || d.InstrumentName == "" {
			return
		}
		a.mu.Lock()
		if a.books == nil {
			a.books = make(map[string]*l2BookState)
		}
		state, ok := a.books[d.InstrumentName]
		if !ok {
			state = newL2BookState()
			a.books[d.InstrumentName] = state
		}
		a.mu.Unlock()
		if d.Type == "snapshot" {
			state.resetSnapshot(d.ChangeID)
		} else {
			if !state.initialized {
				return
			}
			if d.PrevChangeID > 0 && state.lastSeq > 0 && d.PrevChangeID != state.lastSeq {
				state.reset()
				return
			}
			if d.ChangeID > 0 {
				state.lastSeq = d.ChangeID
			}
		}
		ts := d.Timestamp
		if ts <= 0 {
			ts = nowMs
		}
		state.applyPairs(parseDeribitBookLevels(d.Bids), parseDeribitBookLevels(d.Asks))
		emitStateBook(a.lazyBook, emitBook, state, VenueDeribit, d.InstrumentName, ts)
	}
}

// --- Kraken v2 adapter (snapshot-before-delta gated) ---

type krakenWSAdapter struct {
	mu       sync.Mutex
	books    map[string]*l2BookState
	now      func() time.Time
	lazyBook func(canonSym string, build func() OrderBookSnapshot)
}

func (a *krakenWSAdapter) setLazyBookEmitter(fn func(canonSym string, build func() OrderBookSnapshot)) {
	a.lazyBook = fn
}

func (a *krakenWSAdapter) pingInterval() time.Duration { return 25 * time.Second }
func (a *krakenWSAdapter) pingPayload() []byte         { return []byte(`{"method":"ping"}`) }

func krakenToWSSymbol(canonSym string) string {
	up := strings.ToUpper(strings.TrimSpace(canonSym))
	if strings.Contains(up, "/") {
		return strings.ReplaceAll(up, "XBT/", "BTC/")
	}
	up = strings.ReplaceAll(up, "XBT", "BTC")
	for _, q := range []string{"USDT", "USDC", "USD", "EUR"} {
		if strings.HasSuffix(up, q) && len(up) > len(q) {
			return strings.TrimSuffix(up, q) + "/" + q
		}
	}
	return up + "/USD"
}

func krakenFromWSSymbol(wsSym string) string {
	noSlash := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(wsSym), "/", ""))
	if strings.HasPrefix(noSlash, "BTC") && noSlash == "BTCUSD" {
		return "XBTUSD"
	}
	return noSlash
}

func (a *krakenWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("subscribe", canonSyms)
}

func (a *krakenWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.mu.Lock()
	for _, sym := range canonSyms {
		delete(a.books, sym)
		delete(a.books, krakenFromWSSymbol(krakenToWSSymbol(sym)))
	}
	a.mu.Unlock()
	return a.opPayloads("unsubscribe", canonSyms)
}

func (a *krakenWSAdapter) opPayloads(method string, canonSyms []string) [][]byte {
	if len(canonSyms) == 0 {
		return nil
	}
	pairs := make([]string, 0, len(canonSyms))
	for _, sym := range canonSyms {
		pairs = append(pairs, krakenToWSSymbol(sym))
	}
	var out [][]byte
	if raw, err := json.Marshal(map[string]any{
		"method": method,
		"params": map[string]any{
			"channel": "trade",
			"symbol":  pairs,
		},
	}); err == nil {
		out = append(out, raw)
	}
	if raw, err := json.Marshal(map[string]any{
		"method": method,
		"params": map[string]any{
			"channel": "book",
			"symbol":  pairs,
			"depth":   25,
		},
	}); err == nil {
		out = append(out, raw)
	}
	return out
}

func parseKrakenTimestampMs(raw string, fallbackMs int64) int64 {
	if raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return t.UTC().UnixMilli()
		}
	}
	return fallbackMs
}

func (a *krakenWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	_ func(LiquidationEvent),
) {
	var env struct {
		Channel string          `json:"channel"`
		Type    string          `json:"type"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil || len(env.Data) == 0 {
		return
	}
	nowMs := a.now().UTC().UnixMilli()
	switch env.Channel {
	case "trade":
		var rows []struct {
			Symbol    string  `json:"symbol"`
			Side      string  `json:"side"`
			Qty       float64 `json:"qty"`
			Price     float64 `json:"price"`
			TradeID   int64   `json:"trade_id"`
			Timestamp string  `json:"timestamp"`
		}
		if json.Unmarshal(env.Data, &rows) != nil {
			return
		}
		for _, r := range rows {
			if !isFinitePositive(r.Price) || !isFiniteNonNeg(r.Qty) || r.Symbol == "" {
				continue
			}
			canon := krakenFromWSSymbol(r.Symbol)
			side := "sell"
			if strings.EqualFold(r.Side, "buy") {
				side = "buy"
			}
			emitTrade(canon, TradeTick{
				ID:    strconv.FormatInt(r.TradeID, 10),
				Time:  parseKrakenTimestampMs(r.Timestamp, nowMs),
				Price: r.Price,
				Size:  r.Qty,
				Side:  side,
			})
		}
	case "book":
		var rows []struct {
			Symbol string `json:"symbol"`
			Bids   []struct {
				Price float64 `json:"price"`
				Qty   float64 `json:"qty"`
			} `json:"bids"`
			Asks []struct {
				Price float64 `json:"price"`
				Qty   float64 `json:"qty"`
			} `json:"asks"`
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(env.Data, &rows) != nil {
			return
		}
		for _, r := range rows {
			if r.Symbol == "" {
				continue
			}
			canon := krakenFromWSSymbol(r.Symbol)
			a.mu.Lock()
			if a.books == nil {
				a.books = make(map[string]*l2BookState)
			}
			state, ok := a.books[canon]
			if !ok {
				state = newL2BookState()
				a.books[canon] = state
			}
			a.mu.Unlock()
			if env.Type == "snapshot" {
				state.resetSnapshot(0)
			} else if !state.initialized {
				// Gate updates on snapshot.
				continue
			}
			bidsPairs := make([][2]float64, 0, len(r.Bids))
			for _, b := range r.Bids {
				bidsPairs = append(bidsPairs, [2]float64{b.Price, b.Qty})
			}
			asksPairs := make([][2]float64, 0, len(r.Asks))
			for _, ak := range r.Asks {
				asksPairs = append(asksPairs, [2]float64{ak.Price, ak.Qty})
			}
			state.applyPairs(bidsPairs, asksPairs)
			emitStateBook(a.lazyBook, emitBook, state, VenueKraken, canon, parseKrakenTimestampMs(r.Timestamp, nowMs))
		}
	}
}

// ---- Coinbase Exchange WebSocket adapter (level2_batch + matches, zero fake Size:1 book) ----

type coinbaseWSAdapter struct {
	now      func() time.Time
	lazyBook func(canonSym string, build func() OrderBookSnapshot)
	mu       sync.Mutex
	books    map[string]*l2BookState
}

func (a *coinbaseWSAdapter) setLazyBookEmitter(fn func(canonSym string, build func() OrderBookSnapshot)) {
	a.lazyBook = fn
}

func (a *coinbaseWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("subscribe", canonSyms)
}

func (a *coinbaseWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.mu.Lock()
	for _, sym := range canonSyms {
		delete(a.books, sym)
	}
	a.mu.Unlock()
	return a.opPayloads("unsubscribe", canonSyms)
}

func (a *coinbaseWSAdapter) opPayloads(op string, canonSyms []string) [][]byte {
	if len(canonSyms) == 0 {
		return nil
	}
	b, err := json.Marshal(map[string]any{
		"type":        op,
		"product_ids": canonSyms,
		"channels":    []string{"level2_batch", "matches"},
	})
	if err != nil {
		return nil
	}
	return [][]byte{b}
}

func (a *coinbaseWSAdapter) pingPayload() []byte         { return nil }
func (a *coinbaseWSAdapter) pingInterval() time.Duration { return 25 * time.Second }

func (a *coinbaseWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	_ func(LiquidationEvent),
) {
	var msg struct {
		Type      string     `json:"type"`
		ProductID string     `json:"product_id"`
		Bids      [][]string `json:"bids"`
		Asks      [][]string `json:"asks"`
		Changes   [][]string `json:"changes"`
		Price     string     `json:"price"`
		Size      string     `json:"size"`
		LastSize  string     `json:"last_size"`
		BestBid   string     `json:"best_bid"`
		Side      string     `json:"side"`
		TradeID   int64      `json:"trade_id"`
		Time      string     `json:"time"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ProductID == "" {
		return
	}
	nowMs := time.Now().UTC().UnixMilli()
	if a.now != nil {
		nowMs = a.now().UTC().UnixMilli()
	}
	tsMs := parseKrakenTimestampMs(msg.Time, nowMs)
	if tsMs > nowMs+1000 {
		tsMs = nowMs
	}

	switch msg.Type {
	case "snapshot":
		a.mu.Lock()
		if a.books == nil {
			a.books = make(map[string]*l2BookState)
		}
		state, ok := a.books[msg.ProductID]
		if !ok {
			state = newL2BookState()
			a.books[msg.ProductID] = state
		}
		a.mu.Unlock()
		state.resetSnapshot(0)
		state.applyPairs(parseStringLevelPairs(msg.Bids), parseStringLevelPairs(msg.Asks))
		emitStateBook(a.lazyBook, emitBook, state, VenueCoinbase, msg.ProductID, tsMs)

	case "l2update":
		a.mu.Lock()
		var state *l2BookState
		if a.books != nil {
			state = a.books[msg.ProductID]
		}
		a.mu.Unlock()
		if state == nil || !state.initialized {
			return
		}
		var bidsPairs, asksPairs [][2]float64
		for _, ch := range msg.Changes {
			if len(ch) < 3 {
				continue
			}
			px, okP := parseFloatStrict(ch[1])
			sz, okS := parseFloatStrict(ch[2])
			if !okP || !okS || px <= 0 {
				continue
			}
			if strings.EqualFold(ch[0], "buy") {
				bidsPairs = append(bidsPairs, [2]float64{px, sz})
			} else if strings.EqualFold(ch[0], "sell") {
				asksPairs = append(asksPairs, [2]float64{px, sz})
			}
		}
		if len(bidsPairs) == 0 && len(asksPairs) == 0 {
			return
		}
		state.applyPairs(bidsPairs, asksPairs)
		emitStateBook(a.lazyBook, emitBook, state, VenueCoinbase, msg.ProductID, tsMs)

	case "match", "last_match":
		px, okP := parseFloatStrict(msg.Price)
		sz, okS := parseFloatStrict(msg.Size)
		if !okP || !okS || px <= 0 || sz <= 0 {
			return
		}
		side := "sell"
		// Coinbase Exchange `matches`: maker side = "sell" means taker lifted ask ("buy").
		if strings.EqualFold(msg.Side, "sell") {
			side = "buy"
		}
		emitTrade(msg.ProductID, TradeTick{
			ID:    strconv.FormatInt(msg.TradeID, 10),
			Time:  tsMs,
			Price: px,
			Size:  sz,
			Side:  side,
		})

	case "ticker":
		px, okP := parseFloatStrict(msg.Price)
		sz, okS := parseFloatStrict(msg.LastSize)
		if !okP || !okS || px <= 0 || sz <= 0 {
			return
		}
		side := "buy"
		if strings.EqualFold(msg.Side, "sell") {
			side = "sell"
		}
		emitTrade(msg.ProductID, TradeTick{
			ID:    strconv.FormatInt(msg.TradeID, 10),
			Time:  tsMs,
			Price: px,
			Size:  sz,
			Side:  side,
		})
	}
}

// --- Lighter adapter (order_book/{id}, trade/{id}, market_stats/{id}, market_stats/all) ---

type lighterWSAdapter struct {
	// Consumed by the same session reader, never by the writer.
	depthGap      bool
	venue         string
	ctx           context.Context
	now           func() time.Time
	marketIDFn    func(ctx context.Context, venue, symbol string) (int, error)
	onAllMids     func(map[string]float64)
	onMarketStats func(canonSym string, stats LighterMarketStats)
	lazyBook      func(canonSym string, build func() OrderBookSnapshot)

	mu      sync.Mutex
	books   map[string]*l2BookState
	idToSym map[int]string
	symToID map[string]int
}

func (a *lighterWSAdapter) effectiveVenue() string {
	if strings.TrimSpace(a.venue) != "" {
		return a.venue
	}
	return VenueLighter
}

func (a *lighterWSAdapter) setLazyBookEmitter(fn func(canonSym string, build func() OrderBookSnapshot)) {
	a.lazyBook = fn
}

func (a *lighterWSAdapter) pingPayload() []byte {
	return []byte(`{"type":"ping"}`)
}

func (a *lighterWSAdapter) pingInterval() time.Duration {
	return 45 * time.Second
}

func (a *lighterWSAdapter) allMidsPayloads(action string) [][]byte {
	if action != "unsubscribe" {
		action = "subscribe"
	}
	raw, _ := json.Marshal(map[string]string{
		"type":    action,
		"channel": "market_stats/all",
	})
	return [][]byte{raw}
}

func (a *lighterWSAdapter) resolveMarketID(canon string) (int, bool) {
	key := strings.ToUpper(strings.TrimSpace(canon))
	if key == "" {
		return 0, false
	}
	a.mu.Lock()
	if id, ok := a.symToID[key]; ok {
		a.mu.Unlock()
		return id, true
	}
	a.mu.Unlock()

	if a.marketIDFn == nil {
		return 0, false
	}
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	rCtx, cancel := context.WithTimeout(parent, 5*time.Second)
	id, err := a.marketIDFn(rCtx, a.effectiveVenue(), key)
	cancel()
	if err != nil {
		return 0, false
	}
	a.mu.Lock()
	if a.symToID == nil {
		a.symToID = make(map[string]int)
	}
	if a.idToSym == nil {
		a.idToSym = make(map[int]string)
	}
	a.symToID[key] = id
	a.idToSym[id] = key
	a.mu.Unlock()
	return id, true
}

func (a *lighterWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	out := make([][]byte, 0, len(canonSyms)*3)
	for _, rawSym := range canonSyms {
		id, ok := a.resolveMarketID(rawSym)
		if !ok {
			continue
		}
		for _, ch := range []string{
			fmt.Sprintf("order_book/%d", id),
			fmt.Sprintf("trade/%d", id),
			fmt.Sprintf("market_stats/%d", id),
		} {
			b, _ := json.Marshal(map[string]string{
				"type":    "subscribe",
				"channel": ch,
			})
			out = append(out, b)
		}
	}
	return out
}

func (a *lighterWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	out := make([][]byte, 0, len(canonSyms)*3)
	for _, rawSym := range canonSyms {
		key := strings.ToUpper(strings.TrimSpace(rawSym))
		a.mu.Lock()
		id, ok := a.symToID[key]
		if ok {
			delete(a.symToID, key)
			if cur, exists := a.idToSym[id]; exists && cur == key {
				delete(a.idToSym, id)
			}
		}
		delete(a.books, key)
		a.mu.Unlock()
		if !ok {
			continue
		}
		for _, ch := range []string{
			fmt.Sprintf("order_book/%d", id),
			fmt.Sprintf("trade/%d", id),
			fmt.Sprintf("market_stats/%d", id),
		} {
			b, _ := json.Marshal(map[string]string{
				"type":    "unsubscribe",
				"channel": ch,
			})
			out = append(out, b)
		}
	}
	return out
}

func parseLighterChannelMarketID(channel string) (int, bool) {
	c := strings.TrimSpace(channel)
	idx := strings.LastIndexAny(c, ":/")
	if idx < 0 || idx+1 >= len(c) {
		return 0, false
	}
	id, err := strconv.Atoi(strings.TrimSpace(c[idx+1:]))
	if err != nil || id < 0 {
		return 0, false
	}
	return id, true
}

func normalizeLighterTimestampMs(raw int64, nowFn func() time.Time) int64 {
	if raw > 0 {
		if raw < 1_000_000_000_000 {
			return raw * 1000
		}
		return raw
	}
	if nowFn != nil {
		return nowFn().UTC().UnixMilli()
	}
	return time.Now().UTC().UnixMilli()
}

type lighterWSMarketStatsWire struct {
	Symbol             string `json:"symbol"`
	MarketID           int    `json:"market_id"`
	IndexPrice         any    `json:"index_price"`
	MarkPrice          any    `json:"mark_price"`
	MidPrice           any    `json:"mid_price"`
	LastTradePrice     any    `json:"last_trade_price"`
	OpenInterest       any    `json:"open_interest"`
	OpenInterestUSD    any    `json:"open_interest_usd"`
	CurrentFundingRate any    `json:"current_funding_rate"`
	FundingRate        any    `json:"funding_rate"`
	DailyQuoteTokenVol any    `json:"daily_quote_token_volume"`
	DailyPriceChange   any    `json:"daily_price_change"`
}

func (a *lighterWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	emitLiq func(LiquidationEvent),
) {
	var msg struct {
		Type      string `json:"type"`
		Channel   string `json:"channel"`
		Timestamp int64  `json:"timestamp"`
		OrderBook struct {
			Offset        int64  `json:"offset"`
			Nonce         int64  `json:"nonce"`
			BeginNonce    *int64 `json:"begin_nonce"`
			LastUpdatedAt int64  `json:"last_updated_at"`
			Asks          []struct {
				Price any `json:"price"`
				Size  any `json:"size"`
			} `json:"asks"`
			Bids []struct {
				Price any `json:"price"`
				Size  any `json:"size"`
			} `json:"bids"`
		} `json:"order_book"`
		Trades []struct {
			TradeID      int64  `json:"trade_id"`
			TradeIDStr   string `json:"trade_id_str"`
			Type         string `json:"type"`
			MarketID     int    `json:"market_id"`
			MarketSymbol string `json:"market_symbol"`
			Size         any    `json:"size"`
			Price        any    `json:"price"`
			IsMakerAsk   *bool  `json:"is_maker_ask"`
			Timestamp    int64  `json:"timestamp"`
		} `json:"trades"`
		LiquidationTrades []struct {
			TradeID      int64  `json:"trade_id"`
			TradeIDStr   string `json:"trade_id_str"`
			Type         string `json:"type"`
			MarketID     int    `json:"market_id"`
			MarketSymbol string `json:"market_symbol"`
			Size         any    `json:"size"`
			Price        any    `json:"price"`
			IsMakerAsk   bool   `json:"is_maker_ask"`
			Timestamp    int64  `json:"timestamp"`
		} `json:"liquidation_trades"`
		MarketStats json.RawMessage `json:"market_stats"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}

	switch msg.Type {
	case "subscribed/order_book", "update/order_book":
		marketID, okID := parseLighterChannelMarketID(msg.Channel)
		if !okID {
			return
		}
		a.mu.Lock()
		canon, okSym := a.idToSym[marketID]
		if !okSym || canon == "" {
			a.mu.Unlock()
			return
		}
		if a.books == nil {
			a.books = make(map[string]*l2BookState)
		}
		state, exists := a.books[canon]
		if !exists {
			state = newL2BookState()
			a.books[canon] = state
		}
		isSnap := msg.Type == "subscribed/order_book"
		// An offset alone is a watermark, not proof of contiguous
		// deltas. Only check a predecessor when the feed supplies one.
		seq := msg.OrderBook.Nonce
		if seq == 0 {
			seq = msg.OrderBook.Offset
		}
		nonceBased := msg.OrderBook.Nonce > 0
		prior := msg.OrderBook.BeginNonce
		if !isSnap && !state.initialized {
			a.mu.Unlock()
			return
		} else if !isSnap && seq > 0 && state.nonceBased == nonceBased && seq <= state.lastSeq {
			a.mu.Unlock()
			return
		}
		invalid := seq < 0 || !isSnap && (seq == 0 || nonceBased != state.nonceBased || prior != nil && (!nonceBased || *prior != state.lastSeq))
		bids := make([][2]float64, 0, len(msg.OrderBook.Bids))
		for _, lv := range msg.OrderBook.Bids {
			px, okP := parseFloatStrict(lv.Price)
			sz, okS := parseFloatStrict(lv.Size)
			if !okP || !okS || px <= 0 || sz < 0 {
				continue
			}
			bids = append(bids, [2]float64{px, sz})
		}
		asks := make([][2]float64, 0, len(msg.OrderBook.Asks))
		for _, lv := range msg.OrderBook.Asks {
			px, okP := parseFloatStrict(lv.Price)
			sz, okS := parseFloatStrict(lv.Size)
			if !okP || !okS || px <= 0 || sz < 0 {
				continue
			}
			asks = append(asks, [2]float64{px, sz})
		}
		if invalid || len(bids) != len(msg.OrderBook.Bids) || len(asks) != len(msg.OrderBook.Asks) {
			state.reset()
			a.depthGap = true
			a.mu.Unlock()
			if emitBook != nil {
				emitBook(canon, OrderBookSnapshot{Venue: a.effectiveVenue(), Symbol: canon, Source: "sequence-gap", Time: a.now().UnixMilli()})
			}
			return
		}
		// Publish watermark and levels in one critical section for lazy book readers.
		state.mu.Lock()
		if isSnap {
			clear(state.bids)
			clear(state.asks)
			state.initialized = true
			state.nonceBased = nonceBased
			a.depthGap = false
		}
		state.verified = !isSnap && nonceBased && prior != nil && state.lastSeq > 0 && (state.verified || state.lastSeq == state.snapshotSeq)
		state.lastSeq = seq
		if isSnap {
			state.snapshotSeq = seq
		}
		state.applyPairsLocked(bids, asks)
		state.mu.Unlock()
		tsRaw := msg.OrderBook.LastUpdatedAt
		if tsRaw <= 0 {
			tsRaw = msg.Timestamp
		}
		tsMs := normalizeLighterTimestampMs(tsRaw, a.now)
		a.mu.Unlock()
		emitStateBook(a.lazyBook, emitBook, state, a.effectiveVenue(), canon, tsMs)

	case "update/trade":
		// Emit live trade & liquidation ticks on incremental updates only (skip initial snapshot replay).
		chID, hasChID := parseLighterChannelMarketID(msg.Channel)
		resolveSym := func(tMarketID int, marketSym string) string {
			a.mu.Lock()
			defer a.mu.Unlock()
			if s, ok := a.idToSym[tMarketID]; ok && s != "" {
				return s
			}
			if hasChID {
				if s, ok := a.idToSym[chID]; ok && s != "" {
					return s
				}
			}
			return normalizeLighterSymbol(marketSym)
		}
		seenLiq := make(map[string]struct{})
		for i, t := range msg.Trades {
			px, okP := parseFloatStrict(t.Price)
			sz, okS := parseFloatStrict(t.Size)
			if !okP || !okS || px <= 0 || sz <= 0 {
				continue
			}
			canon := resolveSym(t.MarketID, t.MarketSymbol)
			if canon == "" {
				continue
			}
			side := lighterTradeSide(t.IsMakerAsk)
			tsMs := normalizeLighterTimestampMs(t.Timestamp, a.now)
			tid := strings.TrimSpace(t.TradeIDStr)
			if tid == "" && t.TradeID > 0 {
				tid = strconv.FormatInt(t.TradeID, 10)
			}
			if tid == "" {
				tid = fmt.Sprintf("lt-%d-%d", tsMs, i)
			}
			emitTrade(canon, TradeTick{
				ID:    tid,
				Time:  tsMs,
				Price: px,
				Size:  sz,
				Side:  side,
			})
			if side != "unknown" && strings.EqualFold(t.Type, "liquidation") && emitLiq != nil {
				seenLiq[tid] = struct{}{}
				liqSide := "long"
				if side == "buy" {
					liqSide = "short"
				}
				emitLiq(LiquidationEvent{
					Venue:       a.effectiveVenue(),
					Symbol:      canon,
					Base:        NormalizeBaseAsset(canon),
					Time:        tsMs,
					Side:        liqSide,
					Price:       px,
					Size:        sz,
					NotionalUSD: px * sz,
				})
			}
		}
		if emitLiq != nil {
			for i, t := range msg.LiquidationTrades {
				px, okP := parseFloatStrict(t.Price)
				sz, okS := parseFloatStrict(t.Size)
				if !okP || !okS || px <= 0 || sz <= 0 {
					continue
				}
				tsMs := normalizeLighterTimestampMs(t.Timestamp, a.now)
				tid := strings.TrimSpace(t.TradeIDStr)
				if tid == "" && t.TradeID > 0 {
					tid = strconv.FormatInt(t.TradeID, 10)
				}
				if tid == "" {
					tid = fmt.Sprintf("lt-liq-%d-%d", tsMs, i)
				}
				if _, dup := seenLiq[tid]; dup {
					continue
				}
				canon := resolveSym(t.MarketID, t.MarketSymbol)
				if canon == "" {
					continue
				}
				liqSide := "long"
				if t.IsMakerAsk {
					liqSide = "short"
				}
				emitLiq(LiquidationEvent{
					Venue:       a.effectiveVenue(),
					Symbol:      canon,
					Base:        NormalizeBaseAsset(canon),
					Time:        tsMs,
					Side:        liqSide,
					Price:       px,
					Size:        sz,
					NotionalUSD: px * sz,
				})
			}
		}

	case "subscribed/market_stats", "update/market_stats":
		if len(msg.MarketStats) == 0 {
			return
		}
		var list []lighterWSMarketStatsWire
		// market_stats/all delivers a map keyed by market_id; single-market channels deliver one object.
		var single lighterWSMarketStatsWire
		if json.Unmarshal(msg.MarketStats, &single) == nil && (single.Symbol != "" || single.MarkPrice != nil || single.LastTradePrice != nil) {
			list = append(list, single)
		} else {
			var byID map[string]lighterWSMarketStatsWire
			if json.Unmarshal(msg.MarketStats, &byID) == nil {
				for _, item := range byID {
					list = append(list, item)
				}
			}
		}
		if len(list) == 0 {
			return
		}
		tsMs := normalizeLighterTimestampMs(msg.Timestamp, a.now)
		mids := make(map[string]float64, len(list))
		for _, item := range list {
			markPx, _ := parseFloatStrict(item.MarkPrice)
			indexPx, _ := parseFloatStrict(item.IndexPrice)
			midPx, _ := parseFloatStrict(item.MidPrice)
			lastPx, _ := parseFloatStrict(item.LastTradePrice)
			vol24h, _ := parseFloatStrict(item.DailyQuoteTokenVol)
			chg24h, _ := parseFloatStrict(item.DailyPriceChange)
			oiUSD, _ := parseFloatStrict(item.OpenInterestUSD)
			if oiUSD <= 0 {
				if oiBase, okOI := parseFloatStrict(item.OpenInterest); okOI && oiBase > 0 {
					ref := markPx
					if ref <= 0 {
						ref = lastPx
					}
					oiUSD = oiBase * ref
				}
			}
			funding, okF := parseFloatStrict(item.CurrentFundingRate)
			if !okF {
				funding, _ = parseFloatStrict(item.FundingRate)
			}

			normSym := normalizeLighterSymbol(item.Symbol)
			a.mu.Lock()
			mappedSym := a.idToSym[item.MarketID]
			a.mu.Unlock()

			primarySym := normSym
			if primarySym == "" {
				primarySym = mappedSym
			}
			if primarySym == "" {
				continue
			}
			stats := LighterMarketStats{
				MarketID:        item.MarketID,
				Symbol:          primarySym,
				MarkPrice:       markPx,
				IndexPrice:      indexPx,
				MidPrice:        midPx,
				LastTradePrice:  lastPx,
				Change24hPct:    chg24h,
				Volume24hUSD:    vol24h,
				OpenInterestUSD: oiUSD,
				FundingRate:     funding,
				UpdatedAtSec:    tsMs / 1000,
			}
			if a.onMarketStats != nil {
				a.onMarketStats(primarySym, stats)
				if mappedSym != "" && mappedSym != primarySym {
					a.onMarketStats(mappedSym, stats)
				}
			}
			bestMid := midPx
			if bestMid <= 0 {
				bestMid = markPx
			}
			if bestMid <= 0 {
				bestMid = lastPx
			}
			if bestMid <= 0 {
				bestMid = indexPx
			}
			if bestMid > 0 {
				mids[primarySym] = bestMid
				if mappedSym != "" && mappedSym != primarySym {
					mids[mappedSym] = bestMid
				}
			}
		}
		if len(mids) > 0 && a.onAllMids != nil {
			a.onAllMids(mids)
		}
	}
}
