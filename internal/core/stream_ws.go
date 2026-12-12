package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

const (
	streamSubprotocol        = "fased.stream.v1"
	streamTicketPrefix       = "fased.ticket."
	streamTicketTTL          = 15 * time.Second
	maxStreamTickets         = 128
	maxActiveWSConns         = 32
	maxActiveSSEConns        = 32
	maxStreamTopicsPerConn   = 64
	streamOutboundBufferSize = 256
	wsHeartbeatInterval      = 20 * time.Second
	wsClientWriteTimeout     = 5 * time.Second
	wsInboundReadLimit       = 32 * 1024
)

type activeStreamEntry struct {
	sessionHash string
	cancel      context.CancelFunc
}

func (h *HTTPHandler) registerSessionStream(sessionHash string, cancel context.CancelFunc) func() {
	if h == nil || cancel == nil {
		return func() {}
	}
	h.streamRegMu.Lock()
	if h.activeStreams == nil {
		h.activeStreams = make(map[uint64]activeStreamEntry)
	}
	h.streamRegNext++
	id := h.streamRegNext
	h.activeStreams[id] = activeStreamEntry{
		sessionHash: sessionHash,
		cancel:      cancel,
	}
	h.streamRegMu.Unlock()
	return func() {
		h.streamRegMu.Lock()
		delete(h.activeStreams, id)
		h.streamRegMu.Unlock()
	}
}

func (h *HTTPHandler) closeStreamsForSessionHash(sessHash string) {
	if h == nil || sessHash == "" {
		return
	}
	h.streamTicketMu.Lock()
	for k, entry := range h.streamTickets {
		if tokenHash(entry.sessionToken) == sessHash {
			delete(h.streamTickets, k)
		}
	}
	h.streamTicketMu.Unlock()

	h.streamRegMu.Lock()
	var cancels []context.CancelFunc
	for id, entry := range h.activeStreams {
		if entry.sessionHash == sessHash {
			cancels = append(cancels, entry.cancel)
			delete(h.activeStreams, id)
		}
	}
	h.streamRegMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (h *HTTPHandler) closeStreamsExceptSessionHash(keepHash string) {
	if h == nil {
		return
	}
	h.streamTicketMu.Lock()
	for k, entry := range h.streamTickets {
		if keepHash == "" || tokenHash(entry.sessionToken) != keepHash {
			delete(h.streamTickets, k)
		}
	}
	h.streamTicketMu.Unlock()

	h.streamRegMu.Lock()
	var cancels []context.CancelFunc
	for id, entry := range h.activeStreams {
		if keepHash == "" || entry.sessionHash != keepHash {
			cancels = append(cancels, entry.cancel)
			delete(h.activeStreams, id)
		}
	}
	h.streamRegMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (h *HTTPHandler) closeAllStreams() {
	h.closeStreamsExceptSessionHash("")
}

func (h *HTTPHandler) acquireSSEStream(w http.ResponseWriter, r *http.Request, token string) (context.Context, func(), bool) {
	if h.activeSSEConns.Add(1) > maxActiveSSEConns {
		h.activeSSEConns.Add(-1)
		writeError(w, 429, "too many active event streams")
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(r.Context())
	unreg := h.registerSessionStream(tokenHash(token), cancel)
	release := func() {
		unreg()
		cancel()
		h.activeSSEConns.Add(-1)
	}
	return ctx, release, true
}

type streamTicketEntry struct {
	sessionToken string
	expiresAt    time.Time
}

type streamInboundFrame struct {
	Op     string   `json:"op"`
	Topics []string `json:"topics,omitempty"`
	Ts     int64    `json:"ts,omitempty"`
}

type streamOutboundFrame struct {
	Type      string   `json:"type"`
	Protocol  string   `json:"protocol,omitempty"`
	Topic     string   `json:"topic,omitempty"`
	Event     string   `json:"event,omitempty"`
	Topics    []string `json:"topics,omitempty"`
	Error     string   `json:"error,omitempty"`
	Timestamp int64    `json:"ts"`
	Payload   any      `json:"payload,omitempty"`
}

func (h *HTTPHandler) issueStreamTicket(sessionToken string) (string, int64, error) {
	if h == nil || sessionToken == "" {
		return "", 0, errors.New("session required")
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", 0, err
	}
	ticket := hex.EncodeToString(raw[:])
	now := h.store.now()
	exp := now.Add(streamTicketTTL)

	h.streamTicketMu.Lock()
	defer h.streamTicketMu.Unlock()
	if h.streamTickets == nil {
		h.streamTickets = make(map[string]streamTicketEntry)
	}
	for k, entry := range h.streamTickets {
		if !now.Before(entry.expiresAt) {
			delete(h.streamTickets, k)
		}
	}
	for len(h.streamTickets) >= maxStreamTickets {
		var oldestKey string
		var oldestExp time.Time
		first := true
		for k, entry := range h.streamTickets {
			if first || entry.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = entry.expiresAt
				first = false
			}
		}
		if oldestKey == "" {
			break
		}
		delete(h.streamTickets, oldestKey)
	}
	h.streamTickets[ticket] = streamTicketEntry{
		sessionToken: sessionToken,
		expiresAt:    exp,
	}
	return ticket, exp.UTC().UnixMilli(), nil
}

func (h *HTTPHandler) consumeStreamTicket(ticket string) string {
	cleaned := strings.TrimSpace(ticket)
	if h == nil || cleaned == "" {
		return ""
	}
	now := h.store.now()
	h.streamTicketMu.Lock()
	defer h.streamTicketMu.Unlock()
	entry, ok := h.streamTickets[cleaned]
	if !ok {
		return ""
	}
	delete(h.streamTickets, cleaned)
	if !now.Before(entry.expiresAt) {
		return ""
	}
	return entry.sessionToken
}

func (h *HTTPHandler) resolveStreamSession(r *http.Request) string {
	if tok := h.session(r); tok != "" {
		return tok
	}
	if r.URL.Path != "/api/v1/stream" || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return ""
	}
	for _, hdr := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, part := range strings.Split(hdr, ",") {
			p := strings.TrimSpace(part)
			if strings.HasPrefix(p, streamTicketPrefix) {
				if tok := h.consumeStreamTicket(strings.TrimPrefix(p, streamTicketPrefix)); tok != "" {
					return tok
				}
			}
		}
	}
	return ""
}

func (h *HTTPHandler) streamTicketAPI(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.v2Mutation(w, r, token, false) {
		return
	}
	if !h.allowRate(r, "stream-ticket", 60) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	ticket, expiresAt, err := h.issueStreamTicket(token)
	if err != nil {
		writeError(w, 500, "stream ticket unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{
		"ticket":    ticket,
		"expiresAt": expiresAt,
		"protocol":  streamSubprotocol,
	})
}

type parsedStreamTopic struct {
	raw             string
	kind            string // "candle", "orderbook", "trade", "footprint", "intel", "automation", "hl_user", "lighter_user"
	venue           string
	symbol          string
	interval        string
	style           string
	hlUserAcct      string
	hlUserVault     string
	lighterUserAcct string
}

func joinHIP3TopicSymbol(parts []string) (string, error) {
	if len(parts) == 0 || len(parts) > 2 {
		return "", errors.New("invalid symbol segment in stream topic")
	}
	joined := strings.Join(parts, ":")
	if strings.Count(joined, ":") > 1 {
		return "", errors.New("invalid symbol format in stream topic")
	}
	return marketdata.NormalizeSymbol(joined)
}

func parseStreamTopic(raw string) (parsedStreamTopic, error) {
	trimmed := strings.TrimSpace(raw)
	switch trimmed {
	case "intel", "automation", "swarm", "tasks", "mining", "mining:price":
		return parsedStreamTopic{raw: trimmed, kind: trimmed}, nil
	}
	if strings.HasPrefix(trimmed, "task:") {
		taskID := strings.TrimSpace(strings.TrimPrefix(trimmed, "task:"))
		if taskID == "" || strings.ContainsAny(taskID, " \t\r\n/") {
			return parsedStreamTopic{}, errors.New("invalid task stream topic")
		}
		return parsedStreamTopic{raw: trimmed, kind: "task", symbol: taskID}, nil
	}
	if strings.HasPrefix(trimmed, "hl_user:") {
		rest := strings.TrimPrefix(trimmed, "hl_user:")
		fields := strings.Split(rest, ":")
		if len(fields) < 1 || len(fields) > 2 {
			return parsedStreamTopic{}, errors.New("hl_user topic expects hl_user:<accountId>[:vaultAddress]")
		}
		acctID := strings.TrimSpace(fields[0])
		if acctID == "" || strings.ContainsAny(acctID, " \t\r\n/") {
			return parsedStreamTopic{}, errors.New("invalid hl_user accountId")
		}
		vaultAddr := ""
		if len(fields) == 2 && strings.TrimSpace(fields[1]) != "" {
			canonVault, vErr := venuecrypto.ValidateEthereumAddress(fields[1])
			if vErr != nil {
				return parsedStreamTopic{}, errors.New("invalid hl_user vaultAddress")
			}
			vaultAddr = canonVault
		}
		return parsedStreamTopic{raw: trimmed, kind: "hl_user", hlUserAcct: acctID, hlUserVault: vaultAddr}, nil
	}
	if strings.HasPrefix(trimmed, "lighter_user:") {
		acctID := strings.TrimSpace(strings.TrimPrefix(trimmed, "lighter_user:"))
		if acctID == "" || strings.ContainsAny(acctID, " \t\r\n/:") {
			return parsedStreamTopic{}, errors.New("lighter_user topic expects lighter_user:<accountId>")
		}
		return parsedStreamTopic{raw: trimmed, kind: "lighter_user", lighterUserAcct: acctID}, nil
	}
	if strings.HasPrefix(trimmed, "allmids:") {
		parts2 := strings.SplitN(trimmed, ":", 2)
		if len(parts2) != 2 || strings.TrimSpace(parts2[1]) == "" {
			return parsedStreamTopic{}, errors.New("allmids topic expects allmids:<venue>")
		}
		v, vErr := marketdata.NormalizeVenue(parts2[1])
		if vErr != nil || (v != marketdata.VenueHyperliquid && v != marketdata.VenueHyperliquidTestnet && v != marketdata.VenueLighter && v != marketdata.VenueLighterTestnet && v != marketdata.VenueBinance) {
			return parsedStreamTopic{}, errors.New("allmids topic supports hyperliquid, hyperliquid_testnet, lighter, lighter_testnet, or binance")
		}
		return parsedStreamTopic{raw: trimmed, kind: "allmids", venue: v}, nil
	}
	if strings.HasPrefix(trimmed, "composite:") || strings.HasPrefix(trimmed, "liquidation:") {
		parts2 := strings.SplitN(trimmed, ":", 2)
		if len(parts2) != 2 || strings.TrimSpace(parts2[1]) == "" {
			return parsedStreamTopic{}, errors.New("topic expects <composite|liquidation>:<base>")
		}
		base := marketdata.NormalizeBaseAsset(parts2[1])
		return parsedStreamTopic{raw: trimmed, kind: parts2[0], symbol: base}, nil
	}
	parts := strings.Split(trimmed, ":")
	if len(parts) < 3 {
		return parsedStreamTopic{}, errors.New("invalid topic format")
	}
	kind := parts[0]
	v, err := marketdata.NormalizeVenue(parts[1])
	if err != nil {
		return parsedStreamTopic{}, err
	}
	switch kind {
	case "candle":
		if len(parts) < 4 || len(parts) > 6 {
			return parsedStreamTopic{}, errors.New("candle topic expects candle:<venue>:<symbol>:<interval>[:style]")
		}
		last := strings.TrimSpace(parts[len(parts)-1])
		if len(parts) >= 5 && last != "" {
			if st, stErr := marketdata.NormalizeStyle(last); stErr == nil {
				if iv, ivErr := marketdata.NormalizeInterval(parts[len(parts)-2]); ivErr == nil {
					sym, symErr := joinHIP3TopicSymbol(parts[2 : len(parts)-2])
					if symErr != nil {
						return parsedStreamTopic{}, symErr
					}
					return parsedStreamTopic{raw: trimmed, kind: "candle", venue: v, symbol: sym, interval: iv, style: st}, nil
				}
			}
		}
		iv, ivErr := marketdata.NormalizeInterval(last)
		if ivErr != nil {
			return parsedStreamTopic{}, ivErr
		}
		sym, symErr := joinHIP3TopicSymbol(parts[2 : len(parts)-1])
		if symErr != nil {
			return parsedStreamTopic{}, symErr
		}
		return parsedStreamTopic{raw: trimmed, kind: "candle", venue: v, symbol: sym, interval: iv, style: marketdata.StyleStandard}, nil
	case "footprint":
		if len(parts) < 4 || len(parts) > 5 {
			return parsedStreamTopic{}, errors.New("footprint topic expects footprint:<venue>:<symbol>:<interval>")
		}
		iv, ivErr := marketdata.NormalizeInterval(parts[len(parts)-1])
		if ivErr != nil {
			return parsedStreamTopic{}, ivErr
		}
		sym, symErr := joinHIP3TopicSymbol(parts[2 : len(parts)-1])
		if symErr != nil {
			return parsedStreamTopic{}, symErr
		}
		return parsedStreamTopic{raw: trimmed, kind: "footprint", venue: v, symbol: sym, interval: iv}, nil
	case "orderbook", "trade", "heatmap":
		if len(parts) < 3 || len(parts) > 4 {
			return parsedStreamTopic{}, errors.New("topic expects <kind>:<venue>:<symbol>")
		}
		sym, symErr := joinHIP3TopicSymbol(parts[2:])
		if symErr != nil {
			return parsedStreamTopic{}, symErr
		}
		return parsedStreamTopic{raw: trimmed, kind: kind, venue: v, symbol: sym}, nil
	default:
		return parsedStreamTopic{}, errors.New("unsupported stream topic")
	}
}

type streamFanoutTopic struct {
	mu        sync.Mutex
	listeners map[uint64]func([]byte)
	cancel    context.CancelFunc
}

// streamFanoutBroker shares a single upstream marketdata subscription and single JSON marshal
// per topic across all connected WebSocket clients, eliminating duplicate encoding CPU.
type streamFanoutBroker struct {
	mu     sync.Mutex
	nextID uint64
	topics map[string]*streamFanoutTopic
}

func newStreamFanoutBroker() *streamFanoutBroker {
	return &streamFanoutBroker{
		topics: make(map[string]*streamFanoutTopic),
	}
}

func (b *streamFanoutBroker) subscribeMarket(parsed parsedStreamTopic, svc *marketdata.Service, deliver func([]byte)) func() {
	if b == nil || svc == nil {
		return func() {}
	}
	key := parsed.raw
	b.mu.Lock()
	b.nextID++
	lid := b.nextID
	ft, exists := b.topics[key]
	if !exists {
		tCtx, tCancel := context.WithCancel(context.Background())
		ft = &streamFanoutTopic{
			listeners: map[uint64]func([]byte){lid: deliver},
			cancel:    tCancel,
		}
		b.topics[key] = ft
		b.mu.Unlock()
		go b.runMarketTopic(tCtx, parsed, svc, ft)
	} else {
		ft.mu.Lock()
		ft.listeners[lid] = deliver
		ft.mu.Unlock()
		b.mu.Unlock()
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			cur, ok := b.topics[key]
			if !ok || cur != ft {
				b.mu.Unlock()
				return
			}
			ft.mu.Lock()
			delete(ft.listeners, lid)
			empty := len(ft.listeners) == 0
			ft.mu.Unlock()
			var cancelFn context.CancelFunc
			if empty {
				delete(b.topics, key)
				cancelFn = ft.cancel
			}
			b.mu.Unlock()
			if cancelFn != nil {
				cancelFn()
			}
		})
	}
}

func (b *streamFanoutBroker) runMarketTopic(ctx context.Context, parsed parsedStreamTopic, svc *marketdata.Service, ft *streamFanoutTopic) {
	var (
		ch          <-chan marketdata.Event
		unsub       func()
		releaseFeed func()
	)
	switch parsed.kind {
	case "allmids":
		ch, unsub = svc.Subscribe(marketdata.Filter{Type: "allmids", Venue: parsed.venue})
		releaseFeed = svc.AcquireAllMids(parsed.venue)
	case "composite", "liquidation":
		ch, unsub = svc.Subscribe(marketdata.Filter{Type: parsed.kind, Symbol: parsed.symbol})
		if parsed.kind == "liquidation" {
			releaseFeed = svc.AcquireLiquidations(parsed.symbol)
		}
	default:
		var filter marketdata.Filter
		switch parsed.kind {
		case "candle":
			svc.MarkIntervalActive(parsed.venue, parsed.symbol, parsed.interval)
			filter = marketdata.Filter{Type: "candle", Venue: parsed.venue, Symbol: parsed.symbol, Interval: parsed.interval}
		case "orderbook", "heatmap":
			filter = marketdata.Filter{Type: "orderbook", Venue: parsed.venue, Symbol: parsed.symbol}
		case "trade":
			filter = marketdata.Filter{Type: "trade", Venue: parsed.venue, Symbol: parsed.symbol}
		case "footprint":
			svc.MarkIntervalActive(parsed.venue, parsed.symbol, parsed.interval)
			filter = marketdata.Filter{Type: "footprint", Venue: parsed.venue, Symbol: parsed.symbol, Interval: parsed.interval}
		}
		ch, unsub = svc.Subscribe(filter)
		releaseFeed = svc.AcquireFeed(parsed.venue, parsed.symbol)
	}
	if releaseFeed != nil {
		defer releaseFeed()
	}
	if unsub != nil {
		defer unsub()
	}

	var snapshot []func([]byte)
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			payload := evt.Payload
			if parsed.kind == "candle" && parsed.style != "" && evt.Style != "" && evt.Style != parsed.style {
				if evt.Style != marketdata.StyleStandard {
					continue
				}
				if parsed.style == marketdata.StyleTick || parsed.style == marketdata.StyleVolume {
					continue
				}
				cached, has := svc.CachedCandles(parsed.venue, parsed.symbol, parsed.interval, 160)
				if !has || len(cached) == 0 {
					continue
				}
				transformed, tErr := marketdata.TransformCandles(cached, marketdata.TransformOptions{Style: parsed.style})
				if tErr != nil || len(transformed) == 0 {
					continue
				}
				payload = transformed[len(transformed)-1]
			}
			raw, mErr := json.Marshal(streamOutboundFrame{
				Type:      "event",
				Topic:     parsed.raw,
				Event:     evt.Type,
				Timestamp: evt.Timestamp,
				Payload:   payload,
			})
			if mErr != nil {
				continue
			}
			ft.mu.Lock()
			snapshot = snapshot[:0]
			for _, fn := range ft.listeners {
				snapshot = append(snapshot, fn)
			}
			ft.mu.Unlock()
			for _, fn := range snapshot {
				fn(raw)
			}
		}
	}
}

func (h *HTTPHandler) streamWSAPI(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	hasBearer := strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
	if r.Header.Get("Origin") == "" && !hasBearer {
		writeError(w, 403, "origin or bearer auth required")
		return
	}
	if !h.allowRate(r, "stream-ws", 30) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	if h.activeWSConns.Add(1) > maxActiveWSConns {
		h.activeWSConns.Add(-1)
		writeError(w, 429, "too many active streams")
		return
	}
	defer h.activeWSConns.Add(-1)

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	// HTTPHandler.ServeHTTP enforces r.Host, h.origins, and Sec-Fetch-Site before
	// dispatch, so InsecureSkipVerify simply skips coder/websocket's Host==Origin
	// duplicate check and allows configured --public-origin or loopback ports cleanly.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{streamSubprotocol},
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionNoContextTakeover,
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(wsInboundReadLimit)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	unreg := h.registerSessionStream(tokenHash(token), cancel)
	defer unreg()

	sendCh := make(chan []byte, streamOutboundBufferSize)
	enqueueRaw := func(raw []byte) {
		if len(raw) == 0 {
			return
		}
		select {
		case sendCh <- raw:
		case <-ctx.Done():
		default:
			select {
			case <-sendCh:
			default:
			}
			select {
			case sendCh <- raw:
			case <-ctx.Done():
			default:
			}
		}
	}
	enqueue := func(frame streamOutboundFrame) {
		raw, mErr := json.Marshal(frame)
		if mErr != nil {
			return
		}
		enqueueRaw(raw)
	}

	var writeWG sync.WaitGroup
	writeWG.Add(1)
	go func() {
		defer writeWG.Done()
		heartbeat := time.NewTicker(wsHeartbeatInterval)
		defer heartbeat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-heartbeat.C:
				wCtx, wCancel := context.WithTimeout(ctx, wsClientWriteTimeout)
				err := conn.Ping(wCtx)
				wCancel()
				if err != nil {
					cancel()
					return
				}
			case raw := <-sendCh:
				wCtx, wCancel := context.WithTimeout(ctx, wsClientWriteTimeout)
				err := conn.Write(wCtx, websocket.MessageText, raw)
				wCancel()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()

	mux := newStreamSessionMux(ctx, h, enqueueRaw, enqueue)

	enqueue(streamOutboundFrame{
		Type:      "ready",
		Protocol:  streamSubprotocol,
		Timestamp: h.store.now().UTC().UnixMilli(),
	})

	for {
		msgType, raw, readErr := conn.Read(ctx)
		if readErr != nil {
			break
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}
		var req streamInboundFrame
		if json.Unmarshal(raw, &req) != nil {
			enqueue(streamOutboundFrame{
				Type:      "error",
				Error:     "invalid stream control frame",
				Timestamp: h.store.now().UTC().UnixMilli(),
			})
			continue
		}
		switch strings.ToLower(strings.TrimSpace(req.Op)) {
		case "ping":
			enqueue(streamOutboundFrame{
				Type:      "pong",
				Timestamp: h.store.now().UTC().UnixMilli(),
			})
		case "sub":
			var subscribed []string
			for _, topic := range req.Topics {
				if sErr := mux.subscribe(topic); sErr != nil {
					enqueue(streamOutboundFrame{
						Type:      "error",
						Topic:     topic,
						Error:     sErr.Error(),
						Timestamp: h.store.now().UTC().UnixMilli(),
					})
				} else {
					subscribed = append(subscribed, strings.TrimSpace(topic))
				}
			}
			if len(subscribed) > 0 {
				enqueue(streamOutboundFrame{
					Type:      "ack",
					Event:     "sub",
					Topics:    subscribed,
					Timestamp: h.store.now().UTC().UnixMilli(),
				})
			}
		case "unsub":
			removed := mux.unsubscribe(req.Topics)
			if len(removed) > 0 {
				enqueue(streamOutboundFrame{
					Type:      "ack",
					Event:     "unsub",
					Topics:    removed,
					Timestamp: h.store.now().UTC().UnixMilli(),
				})
			}
		default:
			enqueue(streamOutboundFrame{
				Type:      "error",
				Error:     "unsupported stream operation",
				Timestamp: h.store.now().UTC().UnixMilli(),
			})
		}
	}

	cancel()
	mux.stopAll()
	_ = conn.Close(websocket.StatusGoingAway, "")
	_ = conn.CloseNow()
	writeWG.Wait()
	mux.wait()
}

type streamSessionMux struct {
	ctx        context.Context
	h          *HTTPHandler
	enqueueRaw func([]byte)
	enqueue    func(streamOutboundFrame)

	topicMu      sync.Mutex
	activeTopics map[string]func()
	subWG        sync.WaitGroup
}

func newStreamSessionMux(ctx context.Context, h *HTTPHandler, enqueueRaw func([]byte), enqueue func(streamOutboundFrame)) *streamSessionMux {
	return &streamSessionMux{
		ctx:          ctx,
		h:            h,
		enqueueRaw:   enqueueRaw,
		enqueue:      enqueue,
		activeTopics: make(map[string]func()),
	}
}

func (m *streamSessionMux) stopAll() {
	m.topicMu.Lock()
	cancels := make([]func(), 0, len(m.activeTopics))
	for k, fn := range m.activeTopics {
		cancels = append(cancels, fn)
		delete(m.activeTopics, k)
	}
	m.topicMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (m *streamSessionMux) wait() {
	m.subWG.Wait()
}

func (m *streamSessionMux) unsubscribe(topics []string) []string {
	var removed []string
	m.topicMu.Lock()
	for _, topic := range topics {
		k := strings.TrimSpace(topic)
		if fn, ok := m.activeTopics[k]; ok {
			fn()
			delete(m.activeTopics, k)
			removed = append(removed, k)
		}
	}
	m.topicMu.Unlock()
	return removed
}

func (m *streamSessionMux) subscribe(rawTopic string) error {
	parsed, err := parseStreamTopic(rawTopic)
	if err != nil {
		return err
	}
	m.topicMu.Lock()
	if _, exists := m.activeTopics[parsed.raw]; exists {
		m.topicMu.Unlock()
		return nil
	}
	if len(m.activeTopics) >= maxStreamTopicsPerConn {
		m.topicMu.Unlock()
		return errors.New("stream topic subscription limit exceeded")
	}
	subCtx, subCancel := context.WithCancel(m.ctx)
	m.activeTopics[parsed.raw] = subCancel
	m.topicMu.Unlock()

	stopEntry := func() {
		subCancel()
		m.topicMu.Lock()
		delete(m.activeTopics, parsed.raw)
		m.topicMu.Unlock()
	}

	h := m.h
	enqueue := m.enqueue
	enqueueRaw := m.enqueueRaw

	switch parsed.kind {
	case "intel":
		svc, sErr := h.store.worldIntelService()
		if sErr != nil {
			stopEntry()
			return errors.New("world intelligence unavailable")
		}
		ch, unsub := svc.Subscribe(worldintel.StreamFilter{})
		m.subWG.Add(1)
		go func() {
			defer m.subWG.Done()
			defer unsub()
			for {
				select {
				case <-subCtx.Done():
					return
				case evt, ok := <-ch:
					if !ok {
						return
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     evt.Type,
						Timestamp: evt.Timestamp,
						Payload:   evt,
					})
				}
			}
		}()
	case "automation":
		svc, sErr := h.store.automationService()
		if sErr != nil {
			stopEntry()
			return errors.New("automation unavailable")
		}
		ch, unsub := svc.Subscribe()
		m.subWG.Add(1)
		go func() {
			defer m.subWG.Done()
			defer unsub()
			for {
				select {
				case <-subCtx.Done():
					return
				case evt, ok := <-ch:
					if !ok {
						return
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     evt.Type,
						Timestamp: evt.Timestamp,
						Payload:   evt,
					})
				}
			}
		}()
	case "tasks", "task":
		eng, tErr := h.store.tasksEngine()
		if tErr != nil {
			stopEntry()
			return errors.New("tasks engine unavailable")
		}
		ch, unsub := eng.Subscribe()
		m.subWG.Add(1)
		go func() {
			defer m.subWG.Done()
			defer unsub()
			for {
				select {
				case <-subCtx.Done():
					return
				case evt, ok := <-ch:
					if !ok {
						return
					}
					if parsed.kind == "task" && evt.TaskID != parsed.symbol && evt.Event != "tasks.killed" {
						continue
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     evt.Event,
						Timestamp: evt.Timestamp,
						Payload:   evt,
					})
				}
			}
		}()
	case "mining":
		mEng, mErr := h.store.wenMiningEngine()
		if mErr != nil {
			stopEntry()
			return errors.New("mining engine unavailable")
		}
		ch, unsub := mEng.Subscribe()
		m.subWG.Add(1)
		go func() {
			defer m.subWG.Done()
			defer unsub()
			for {
				select {
				case <-subCtx.Done():
					return
				case evt, ok := <-ch:
					if !ok {
						return
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     evt.Event,
						Timestamp: evt.Timestamp,
						Payload:   evt,
					})
				}
			}
		}()
	case "mining:price":
		rec, fErr := h.store.miningPriceRecorder()
		if fErr != nil {
			stopEntry()
			return errors.New("mining USD feed unavailable")
		}
		ch, unsub := rec.Subscribe()
		m.subWG.Add(1)
		go func() {
			defer m.subWG.Done()
			defer unsub()
			for {
				select {
				case <-subCtx.Done():
					return
				case tick, ok := <-ch:
					if !ok {
						return
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     "tick",
						Timestamp: tick.QuoteAtMs,
						Payload:   tick,
					})
				}
			}
		}()
	case "swarm":
		svc, sErr := h.store.swarmService()
		if sErr != nil {
			stopEntry()
			return errors.New("swarm unavailable")
		}
		ch, unsub := svc.Subscribe()
		m.subWG.Add(1)
		go func() {
			defer m.subWG.Done()
			defer unsub()
			for {
				select {
				case <-subCtx.Done():
					return
				case evt, ok := <-ch:
					if !ok {
						return
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     evt.Type,
						Timestamp: evt.Timestamp,
						Payload:   evt.Envelope,
					})
				}
			}
		}()
	case "hl_user":
		ch, unsub, uErr := h.store.subscribeHyperliquidUserStream(subCtx, parsed.hlUserAcct, parsed.hlUserVault)
		if uErr != nil {
			stopEntry()
			return uErr
		}
		m.subWG.Add(1)
		go func() {
			defer m.subWG.Done()
			defer unsub()
			for {
				select {
				case <-subCtx.Done():
					return
				case evt, ok := <-ch:
					if !ok {
						return
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     evt.Channel,
						Timestamp: evt.Timestamp,
						Payload:   evt,
					})
				}
			}
		}()
	case "lighter_user":
		ch, unsub, uErr := h.store.subscribeLighterUserStream(subCtx, parsed.lighterUserAcct)
		if uErr != nil {
			stopEntry()
			return uErr
		}
		m.subWG.Add(1)
		go func() {
			defer m.subWG.Done()
			defer unsub()
			for {
				select {
				case <-subCtx.Done():
					return
				case evt, ok := <-ch:
					if !ok {
						return
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     evt.Channel,
						Timestamp: evt.Timestamp,
						Payload:   evt,
					})
				}
			}
		}()
	case "allmids", "composite", "liquidation", "candle", "orderbook", "heatmap", "trade", "footprint":
		if parsed.venue != "" && !h.store.isMarketVenueEnabled(parsed.venue) {
			stopEntry()
			return errors.New("data source disabled; enable in Data & APIs")
		}
		svc, sErr := h.store.marketDataService()
		if sErr != nil {
			stopEntry()
			return errors.New("market data service unavailable")
		}
		if h.streamFanout == nil {
			h.streamFanout = newStreamFanoutBroker()
		}
		unsubFanout := h.streamFanout.subscribeMarket(parsed, svc, enqueueRaw)
		m.topicMu.Lock()
		if _, stillActive := m.activeTopics[parsed.raw]; stillActive {
			m.activeTopics[parsed.raw] = func() {
				unsubFanout()
				subCancel()
			}
			m.topicMu.Unlock()
		} else {
			m.topicMu.Unlock()
			unsubFanout()
			subCancel()
			return nil
		}
		if parsed.kind == "composite" {
			m.subWG.Add(1)
			go func() {
				defer m.subWG.Done()
				initCtx, initCancel := context.WithTimeout(subCtx, 10*time.Second)
				snap, snapErr := svc.GetCrossExchangeComposite(initCtx, parsed.symbol, 3600)
				initCancel()
				if snapErr == nil {
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     "composite",
						Timestamp: snap.UpdatedAt * 1000,
						Payload:   snap,
					})
				}
			}()
		} else if parsed.kind == "allmids" {
			m.subWG.Add(1)
			go func() {
				defer m.subWG.Done()
				initCtx, initCancel := context.WithTimeout(subCtx, 10*time.Second)
				snap, snapErr := svc.GetAllMids(initCtx, parsed.venue)
				initCancel()
				if snapErr == nil && len(snap.Mids) > 0 {
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     "allmids",
						Timestamp: snap.Timestamp,
						Payload:   snap,
					})
				}
			}()
		}
	default:
		stopEntry()
		return errors.New("unsupported stream topic")
	}
	return nil
}

// streamSSEAPI serves GET /api/v1/stream/sse?topics=<comma-separated> — a unified single-connection
// multiplexed SSE endpoint supporting all WebSocket topics (including allmids:*, hl_user:*, heatmap:*,
// task:<id>, swarm, HIP-3 symbols, mining, tasks, automation, and intel) for transports without
// WebSocket upgrade (e.g. native Desktop WebViews).
func (h *HTTPHandler) streamSSEAPI(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.allowRate(r, "stream-sse", 60) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}
	ctx, release, acquired := h.acquireSSEStream(w, r, token)
	if !acquired {
		return
	}
	defer release()

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	rawTopicsParam := strings.TrimSpace(r.URL.Query().Get("topics"))
	rawTopics := make([]string, 0, 16)
	seenTopic := make(map[string]struct{}, 16)
	if rawTopicsParam != "" {
		for _, part := range strings.Split(rawTopicsParam, ",") {
			clean := strings.TrimSpace(part)
			if clean == "" {
				continue
			}
			if _, dup := seenTopic[clean]; dup {
				continue
			}
			seenTopic[clean] = struct{}{}
			rawTopics = append(rawTopics, clean)
			if len(rawTopics) >= maxStreamTopicsPerConn {
				break
			}
		}
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeSSEFrame := func(eventName string, raw []byte) bool {
		if _, err := w.Write([]byte("event: " + eventName + "\ndata: ")); err != nil {
			return false
		}
		if _, err := w.Write(raw); err != nil {
			return false
		}
		if _, err := w.Write([]byte("\n\n")); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	sendCh := make(chan []byte, streamOutboundBufferSize)
	enqueueRaw := func(raw []byte) {
		if len(raw) == 0 {
			return
		}
		select {
		case sendCh <- raw:
		case <-ctx.Done():
		default:
			select {
			case <-sendCh:
			default:
			}
			select {
			case sendCh <- raw:
			case <-ctx.Done():
			default:
			}
		}
	}
	enqueue := func(frame streamOutboundFrame) {
		raw, mErr := json.Marshal(frame)
		if mErr != nil {
			return
		}
		enqueueRaw(raw)
	}

	mux := newStreamSessionMux(ctx, h, enqueueRaw, enqueue)
	defer func() {
		mux.stopAll()
		mux.wait()
	}()

	readyBytes, _ := json.Marshal(streamOutboundFrame{
		Type:      "ready",
		Protocol:  streamSubprotocol,
		Timestamp: h.store.now().UTC().UnixMilli(),
	})
	if !writeSSEFrame("ready", readyBytes) {
		return
	}

	var subscribed []string
	for _, topic := range rawTopics {
		if sErr := mux.subscribe(topic); sErr != nil {
			enqueue(streamOutboundFrame{
				Type:      "error",
				Topic:     topic,
				Error:     sErr.Error(),
				Timestamp: h.store.now().UTC().UnixMilli(),
			})
		} else {
			subscribed = append(subscribed, topic)
		}
	}
	if len(subscribed) > 0 {
		enqueue(streamOutboundFrame{
			Type:      "ack",
			Event:     "sub",
			Topics:    subscribed,
			Timestamp: h.store.now().UTC().UnixMilli(),
		})
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			hb, _ := json.Marshal(map[string]any{"ts": h.store.now().UTC().UnixMilli()})
			if !writeSSEFrame("heartbeat", hb) {
				return
			}
		case raw := <-sendCh:
			if !writeSSEFrame("frame", raw) {
				return
			}
		}
	}
}
