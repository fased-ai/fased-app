package marketdata

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"
)

// --- Binance Futures + Spot adapter (with REST depth snapshot gate & forceOrder liquidations) ---

type binanceDepthDelta struct {
	FirstID     int64
	FinalID     int64
	PrevFinalID int64
	EventTimeMs int64
	Bids        [][2]float64
	Asks        [][2]float64
}

func (d binanceDepthDelta) follows(last int64, checkPrevious bool) bool {
	if checkPrevious && d.PrevFinalID > 0 {
		return d.PrevFinalID == last
	}
	return d.FirstID > 0 && d.FirstID <= last+1 && d.FinalID > last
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
	now := adapterTime(a.now)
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
		if stCur != st || ctx.Err() != nil {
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
		// A REST snapshot seeds the local book. Only a contiguous exchange
		// delta can establish a live observation, including during bootstrap.
		var ts int64
		for _, ev := range pending {
			last := stCur.book.lastSeq
			if ev.FinalID <= last {
				continue
			}
			if !ev.follows(last, futures && last != lastUpdateID) {
				stCur.book.reset()
				a.mu.Unlock()
				if emitBook != nil {
					emitBook(canon, OrderBookSnapshot{Source: "sequence-gap"})
				}
				return
			}
			stCur.book.applyPairs(ev.Bids, ev.Asks)
			stCur.book.lastSeq = ev.FinalID
			ts = ev.EventTimeMs
		}
		if ts <= 0 {
			a.mu.Unlock()
			return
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
		if !evt.follows(st.book.lastSeq, futures) {
			st.book.reset()
			st.pending = append(st.pending[:0], evt)
			a.mu.Unlock()
			if emitBook != nil {
				emitBook(canon, OrderBookSnapshot{Source: "sequence-gap"})
			}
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
		nowMs := adapterTime(a.now).UnixMilli()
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
	now func() time.Time
	streamBooks
}

func (a *bybitWSAdapter) pingInterval() time.Duration { return 20 * time.Second }
func (a *bybitWSAdapter) pingPayload() []byte         { return []byte(`{"op":"ping"}`) }

func (a *bybitWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("subscribe", canonSyms)
}

func (a *bybitWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.drop(canonSyms, func(sym string) string { return strings.ToUpper(strings.TrimSpace(sym)) })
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
		state := a.book(d.S)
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
	onGap func(string)
	now   func() time.Time
	streamBooks
}

func (a *okxWSAdapter) pingInterval() time.Duration { return 25 * time.Second }
func (a *okxWSAdapter) pingPayload() []byte         { return []byte("ping") }

func (a *okxWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("subscribe", canonSyms)
}

func (a *okxWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.drop(canonSyms, func(sym string) string { return venueQuerySymbol(VenueOKX, sym) })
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
	nowMs := adapterTime(a.now).UnixMilli()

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
		state := a.book(env.Arg.InstID)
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
					if a.onGap != nil {
						a.onGap(env.Arg.InstID)
					}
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
	onGap func(string)
	now   func() time.Time
	streamBooks
	reqID int64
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
	a.drop(canonSyms, func(sym string) string { return venueQuerySymbol(VenueDeribit, sym) })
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
	nowMs := adapterTime(a.now).UnixMilli()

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
		state := a.book(d.InstrumentName)
		if d.Type == "snapshot" {
			state.resetSnapshot(d.ChangeID)
		} else {
			if !state.initialized {
				return
			}
			if d.PrevChangeID > 0 && state.lastSeq > 0 && d.PrevChangeID != state.lastSeq {
				state.reset()
				if a.onGap != nil {
					a.onGap(d.InstrumentName)
				}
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
	now func() time.Time
	streamBooks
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
	a.drop(canonSyms, func(sym string) string { return krakenFromWSSymbol(krakenToWSSymbol(sym)) })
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
			state := a.book(canon)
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
	now func() time.Time
	streamBooks
}

func (a *coinbaseWSAdapter) subscribePayloads(canonSyms []string) [][]byte {
	return a.opPayloads("subscribe", canonSyms)
}

func (a *coinbaseWSAdapter) unsubscribePayloads(canonSyms []string) [][]byte {
	a.drop(canonSyms, nil)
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
	nowMs := adapterTime(a.now).UnixMilli()
	tsMs := parseKrakenTimestampMs(msg.Time, nowMs)
	if tsMs > nowMs+1000 {
		tsMs = nowMs
	}

	switch msg.Type {
	case "snapshot":
		state := a.book(msg.ProductID)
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

func adapterTime(clock func() time.Time) time.Time {
	if clock != nil {
		return clock()
	}
	return time.Now()
}
