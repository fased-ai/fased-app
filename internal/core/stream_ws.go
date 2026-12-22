package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	Gap       bool     `json:"gap,omitempty"`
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

func parseStreamTopic(raw string) (parsedStreamTopic, error) {
	trimmed := strings.TrimSpace(raw)
	switch trimmed {
	case "intel", "automation", "tasks", "mining", "mining:price":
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
	f, err := marketdata.ParseTopic(trimmed)
	if err != nil {
		return parsedStreamTopic{}, err
	}
	return parsedStreamTopic{raw: trimmed, kind: f.Type, venue: f.Venue, symbol: f.Symbol, interval: f.Interval, style: f.Style}, nil
}

func encodeMarketEvent(topic string, evt marketdata.Event) ([]byte, error) {
	return json.Marshal(streamOutboundFrame{Type: "event", Topic: topic, Event: evt.Type, Gap: evt.Gap, Timestamp: evt.Timestamp, Payload: evt.Payload})
}

// Both transports share one bounded queue. Never mutate a fanout frame shared
// by other clients. Loss here can affect any topic, so signal a connection gap.
func streamWriterQueue(ctx context.Context, out chan []byte) func([]byte) {
	var mu sync.Mutex
	return func(raw []byte) {
		if len(raw) == 0 || ctx.Err() != nil || cap(out) < 2 {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		select {
		case out <- raw:
			return
		default:
		}
		// The reader may have made space. Preserve the newest frame and a
		// connection-wide rescan hint even if no more updates arrive.
		for len(out) > cap(out)-2 {
			select {
			case <-out:
			default:
			}
		}
		out <- []byte(`{"type":"gap","gap":true}`)
		out <- raw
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
	enqueueRaw := streamWriterQueue(ctx, sendCh)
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
						Gap:       evt.Gap,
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
						Gap:       evt.Gap,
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
						if evt.Gap {
							enqueue(streamOutboundFrame{Type: "event", Topic: parsed.raw, Event: "tasks.resync", Gap: true, Timestamp: evt.Timestamp})
						}
						continue
					}
					enqueue(streamOutboundFrame{
						Type:      "event",
						Topic:     parsed.raw,
						Event:     string(evt.Event),
						Gap:       evt.Gap,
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
						Gap:       evt.Gap,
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
	case "hl_user":
		ch, unsub, uErr := h.store.hl.SubscribeHyperliquidUserStream(subCtx, parsed.hlUserAcct, parsed.hlUserVault)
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
		ch, unsub, uErr := h.store.lt.SubscribeLighterUserStream(subCtx, parsed.lighterUserAcct)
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
		svc, sErr := h.store.marketDataService()
		if sErr != nil {
			stopEntry()
			return errors.New("market data service unavailable")
		}
		filter := marketdata.Filter{Type: parsed.kind, Venue: parsed.venue, Symbol: parsed.symbol, Interval: parsed.interval, Style: parsed.style}
		unsubFanout, err := svc.SubscribeTopic(subCtx, parsed.raw, filter, encodeMarketEvent, enqueueRaw)
		if err != nil {
			stopEntry()
			return err
		}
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
		if parsed.kind == "composite" || parsed.kind == "allmids" {
			m.subWG.Add(1)
			go func() {
				defer m.subWG.Done()
				if snap, ok := svc.TopicSnapshot(subCtx, filter); ok {
					if raw, err := encodeMarketEvent(parsed.raw, snap); err == nil {
						enqueueRaw(raw)
					}
				}
			}()
		}
	default:
		stopEntry()
		return errors.New("unsupported stream topic")
	}
	return nil
}

// The subscriber owns acquisition, snapshot ordering and teardown. Keep
// all typed module streams on the same write budget and flush-error path.
func serveModuleSSE[T any](ctx context.Context, w http.ResponseWriter, events <-chan T, period time.Duration, name string, initial any, dispatch func(T, func(string, any) bool) bool) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(event string, payload any) bool {
		raw, err := json.Marshal(payload)
		return err == nil && writeSSEFrame(w, nonEmpty(event, "event"), raw)
	}
	if !send(name, initial) {
		return
	}
	heartbeat := time.NewTicker(period)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if !send("heartbeat", map[string]any{"timestamp": time.Now().UnixMilli()}) {
				return
			}
		case evt, ok := <-events:
			if !ok || !dispatch(evt, send) {
				return
			}
		}
	}
}

func writeSSEFrame(w http.ResponseWriter, eventName string, raw []byte) bool {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(wsClientWriteTimeout))
	defer rc.SetWriteDeadline(time.Time{})
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); err != nil {
		return false
	}
	return rc.Flush() == nil
}

// streamSSEAPI serves GET /api/v1/stream/sse?topics=<comma-separated> — a unified single-connection
// multiplexed SSE endpoint supporting all WebSocket topics (including allmids:*, hl_user:*, heatmap:*,
// task:<id>, HIP-3 symbols, mining, tasks, automation, and intel) for transports without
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
	_, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}
	ctx, release, acquired := h.acquireSSEStream(w, r, token)
	if !acquired {
		return
	}
	defer release()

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

	sendCh := make(chan []byte, streamOutboundBufferSize)
	enqueueRaw := streamWriterQueue(ctx, sendCh)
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
	if !writeSSEFrame(w, "ready", readyBytes) {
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
			if !writeSSEFrame(w, "heartbeat", hb) {
				return
			}
		case raw := <-sendCh:
			if !writeSSEFrame(w, "frame", raw) {
				return
			}
		}
	}
}
