package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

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

// The JSON decoder normally accepts the last of multiple spellings of a
// field. Provider extensions are allowed, but trade facts must be unambiguous.
type tradeField[T any] struct {
	v   T
	set bool
}

func (f *tradeField[T]) UnmarshalJSON(raw []byte) error {
	if f.set {
		return fmt.Errorf("duplicate trade field")
	}
	f.set = true
	return json.Unmarshal(raw, &f.v)
}

type hyperliquidTradeWire struct {
	Coin tradeField[string] `json:"coin"`
	Px   tradeField[string] `json:"px"`
	Sz   tradeField[string] `json:"sz"`
	Side tradeField[string] `json:"side"`
	Time tradeField[int64]  `json:"time"`
	Tid  tradeField[int64]  `json:"tid"`
}

func (r hyperliquidTradeWire) tick() (TradeTick, bool) {
	px, okP := parseFloatStrict(r.Px.v)
	sz, okS := parseFloatStrict(r.Sz.v)
	return TradeTick{ID: strconv.FormatInt(r.Tid.v, 10), Time: r.Time.v, Price: px, Size: sz, Side: hyperliquidTradeSide(r.Side.v)}, okP && okS && px > 0 && sz > 0 && r.Time.v > 0
}

func (a *hyperliquidWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	_ func(LiquidationEvent),
) {
	var env struct {
		Channel tradeField[string] `json:"channel"`
		Data    json.RawMessage    `json:"data"`
	}
	if json.Unmarshal(raw, &env) != nil || len(env.Data) == 0 {
		return
	}
	switch env.Channel.v {
	case "trades":
		var rows []hyperliquidTradeWire
		if json.Unmarshal(env.Data, &rows) != nil {
			return
		}
		for _, r := range rows {
			tick, ok := r.tick()
			if ok && emitTrade != nil && strings.TrimSpace(r.Coin.v) != "" && (a.now == nil || tick.Time <= a.now().UnixMilli()) {
				emitTrade(venueQuerySymbol(a.effectiveVenue(), r.Coin.v), tick)
			}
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
		if json.Unmarshal(env.Data, &book) != nil || strings.TrimSpace(book.Coin) == "" {
			return
		}
		var bids, asks []OrderBookLevel
		if len(book.Levels) == 2 {
			bids = parseBookLevels(book.Levels[0], true)
			asks = parseBookLevels(book.Levels[1], false)
		}
		v := a.effectiveVenue()
		canon := venueQuerySymbol(v, book.Coin)
		if emitBook == nil {
			return
		}
		if len(bids) == 0 || len(asks) == 0 || book.Time <= 0 || a.now != nil && book.Time > a.now().UnixMilli() {
			emitBook(canon, OrderBookSnapshot{Venue: v, Symbol: canon, Source: "sequence-gap"})
			return
		}
		emitBook(canon, buildOrderBookSnapshot(v, canon, book.Time, bids, asks, v))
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

// --- Lighter adapter (order_book/{id}, trade/{id}, market_stats/{id}, market_stats/all) ---

type lighterWSAdapter struct {
	// Consumed by the same session reader, never by the writer.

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
	// Lighter book last_updated_at is in microseconds. Envelope timestamps
	// may already be milliseconds. Do not replace an old book with receipt time.
	if raw >= 1_000_000_000_000_000 {
		return raw / 1000
	}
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

type lighterTradeWire struct {
	TradeID      tradeField[int64]  `json:"trade_id"`
	TradeIDStr   tradeField[string] `json:"trade_id_str"`
	Type         tradeField[string] `json:"type"`
	MarketID     tradeField[*int]   `json:"market_id"`
	MarketSymbol tradeField[string] `json:"market_symbol"`
	Size         tradeField[any]    `json:"size"`
	Price        tradeField[any]    `json:"price"`
	IsMakerAsk   tradeField[*bool]  `json:"is_maker_ask"`
	Timestamp    tradeField[int64]  `json:"timestamp"`
}

func (r lighterTradeWire) tick(id int, symbol string) (TradeTick, bool) {
	if id >= 0 && r.MarketID.set && (r.MarketID.v == nil || *r.MarketID.v != id) ||
		symbol != "" && r.MarketSymbol.set && normalizeLighterSymbol(r.MarketSymbol.v) != normalizeLighterSymbol(symbol) || r.Timestamp.v <= 0 {
		return TradeTick{}, false
	}
	px, okP := parseFloatStrict(r.Price.v)
	sz, okS := parseFloatStrict(r.Size.v)
	tid := strings.TrimSpace(r.TradeIDStr.v)
	if tid == "" && r.TradeID.v > 0 {
		tid = strconv.FormatInt(r.TradeID.v, 10)
	}
	return TradeTick{ID: tid, Time: normalizeLighterTimestampMs(r.Timestamp.v, nil), Price: px, Size: sz, Side: lighterTradeSide(r.IsMakerAsk.v)}, okP && okS && px > 0 && sz > 0
}

func (a *lighterWSAdapter) handleFrame(
	raw []byte,
	emitTrade func(string, TradeTick),
	emitBook func(string, OrderBookSnapshot),
	emitLiq func(LiquidationEvent),
) {
	var msg struct {
		Type      tradeField[string] `json:"type"`
		Channel   tradeField[string] `json:"channel"`
		Timestamp int64              `json:"timestamp"`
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
		Trades            []lighterTradeWire `json:"trades"`
		LiquidationTrades []lighterTradeWire `json:"liquidation_trades"`
		MarketStats       json.RawMessage    `json:"market_stats"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}

	switch msg.Type.v {
	case "subscribed/order_book", "update/order_book":
		marketID, okID := parseLighterChannelMarketID(msg.Channel.v)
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
		isSnap := msg.Type.v == "subscribed/order_book"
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
		tsRaw := msg.OrderBook.LastUpdatedAt
		if tsRaw <= 0 {
			tsRaw = msg.Timestamp
		}
		tsMs := int64(0)
		if tsRaw > 0 {
			tsMs = normalizeLighterTimestampMs(tsRaw, a.now)
		}
		clock := a.now
		if clock == nil {
			clock = time.Now
		}
		now := clock().UnixMilli()
		invalid := tsMs <= 0 || tsMs > now || seq < 0 || !isSnap && (seq == 0 || nonceBased != state.nonceBased || prior != nil && (!nonceBased || *prior != state.lastSeq))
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
			a.mu.Unlock()
			if emitBook != nil {
				emitBook(canon, OrderBookSnapshot{Venue: a.effectiveVenue(), Symbol: canon, Source: "sequence-gap", Time: now})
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
		}
		state.verified = !isSnap && nonceBased && prior != nil && state.lastSeq > 0 && (state.verified || state.lastSeq == state.snapshotSeq)
		state.lastSeq = seq
		if isSnap {
			state.snapshotSeq = seq
			state.snapshotMs = tsMs
		}
		state.applyPairsLocked(bids, asks)
		state.mu.Unlock()
		a.mu.Unlock()
		emitStateBook(a.lazyBook, emitBook, state, a.effectiveVenue(), canon, tsMs)

	case "update/trade":
		// Emit live trade & liquidation ticks on incremental updates only (skip initial snapshot replay).
		id, ok := parseLighterChannelMarketID(msg.Channel.v)
		if !ok || (msg.Channel.v != "trade:"+strconv.Itoa(id) && msg.Channel.v != "trade/"+strconv.Itoa(id)) {
			return
		}
		a.mu.Lock()
		canon := a.idToSym[id]
		a.mu.Unlock()
		if canon == "" {
			return
		}
		clock := a.now
		if clock == nil {
			clock = time.Now
		}
		now := clock().UnixMilli()
		seen := make(map[string]bool)
		for lane, rows := range [][]lighterTradeWire{msg.Trades, msg.LiquidationTrades} {
			for _, row := range rows {
				tick, ok := row.tick(id, canon)
				if !ok || tick.Time > now {
					continue
				}
				if lane == 0 && emitTrade != nil {
					emitTrade(canon, tick)
				}
				if emitLiq == nil || tick.Side == "unknown" || lane == 0 && !strings.EqualFold(row.Type.v, "liquidation") || tick.ID != "" && seen[tick.ID] {
					continue
				}
				seen[tick.ID] = true
				side := "long"
				if tick.Side == "buy" {
					side = "short"
				}
				emitLiq(LiquidationEvent{Venue: a.effectiveVenue(), Symbol: canon, Base: NormalizeBaseAsset(canon), Time: tick.Time, Side: side, Price: tick.Price, Size: tick.Size, NotionalUSD: tick.Price * tick.Size})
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
			funding, okF := parseSignedFloatStrict(item.CurrentFundingRate)
			if !okF {
				funding, okF = parseSignedFloatStrict(item.FundingRate)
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
				FundingKnown:    okF, FundingRate: funding,
				UpdatedAtSec: tsMs / 1000,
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
