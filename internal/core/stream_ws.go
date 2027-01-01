package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/tradeexec"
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

func (h *HTTPHandler) closeSessionStreams(matches func(string) bool) {
	h.streamTicketMu.Lock()
	maps.DeleteFunc(h.streamTickets, func(_ string, t streamTicketEntry) bool { return matches(tokenHash(t.sessionToken)) })
	h.streamTicketMu.Unlock()

	h.streamRegMu.Lock()
	var cancels []context.CancelFunc
	for id, entry := range h.activeStreams {
		if matches(entry.sessionHash) {
			cancels = append(cancels, entry.cancel)
			delete(h.activeStreams, id)
		}
	}
	h.streamRegMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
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
	ticket, err := randomHexID(24)
	if err != nil {
		return "", 0, err
	}
	now := h.store.now()
	exp := now.Add(streamTicketTTL)

	h.streamTicketMu.Lock()
	defer h.streamTicketMu.Unlock()
	if h.streamTickets == nil {
		h.streamTickets = make(map[string]streamTicketEntry)
	}
	var oldest string
	for key, entry := range h.streamTickets {
		if !now.Before(entry.expiresAt) {
			delete(h.streamTickets, key)
		} else if oldest == "" || entry.expiresAt.Before(h.streamTickets[oldest].expiresAt) {
			oldest = key
		}
	}
	if len(h.streamTickets) >= maxStreamTickets {
		delete(h.streamTickets, oldest)
	}
	h.streamTickets[ticket] = streamTicketEntry{sessionToken: sessionToken, expiresAt: exp}
	return ticket, exp.UTC().UnixMilli(), nil
}

func (h *HTTPHandler) consumeStreamTicket(ticket string) string {
	cleaned := strings.TrimSpace(ticket)
	if h == nil || cleaned == "" {
		return ""
	}
	h.streamTicketMu.Lock()
	defer h.streamTicketMu.Unlock()
	entry, ok := h.streamTickets[cleaned]
	delete(h.streamTickets, cleaned)
	if !ok || !h.store.now().Before(entry.expiresAt) {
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
		for part := range strings.SplitSeq(hdr, ",") {
			if key, ok := strings.CutPrefix(strings.TrimSpace(part), streamTicketPrefix); ok {
				if tok := h.consumeStreamTicket(key); tok != "" {
					return tok
				}
			}
		}
	}
	return ""
}

func (h *HTTPHandler) streamTicketAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.v2Mutation(w, r, token, false) {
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
	raw    string
	kind   string
	market marketdata.Filter
	symbol string // task ID for task:<id>
	user   tradeexec.UserTopic
}

func parseStreamTopic(raw string) (parsedStreamTopic, error) {
	trimmed := strings.TrimSpace(raw)
	switch trimmed {
	case "intel", "automation", "tasks", "mining", "mining:price":
		return parsedStreamTopic{raw: trimmed, kind: trimmed}, nil
	}
	if rawID, ok := strings.CutPrefix(trimmed, "task:"); ok {
		id, err := tasks.StreamTaskID(rawID)
		return parsedStreamTopic{raw: trimmed, kind: "task", symbol: id}, err
	}
	if topic, ok, err := tradeexec.ParseUserTopic(trimmed); ok {
		return parsedStreamTopic{raw: trimmed, kind: topic.Kind, user: topic}, err
	}
	f, err := marketdata.ParseTopic(trimmed)
	return parsedStreamTopic{raw: trimmed, kind: f.Type, market: f}, err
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
		// Producers are serialized. Only the reader can reduce occupancy.
		if len(out) == cap(out) {
			for len(out) > cap(out)-2 {
				select {
				case <-out:
				default:
				}
			}
			out <- []byte(`{"type":"gap","gap":true}`)
		}
		out <- raw
	}
}

func liveStreamQuery(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	if !httpapi.RequireMethod(w, r, http.MethodGet) {
		return nil, false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, 400, "invalid stream query")
		return nil, false
	}
	if err := marketdata.ValidateLiveQuery(q); err != nil {
		writeError(w, 400, err.Error())
		return nil, false
	}
	return q, true
}

func (h *HTTPHandler) streamWSAPI(w http.ResponseWriter, r *http.Request, token string) {
	if _, ok := liveStreamQuery(w, r); !ok {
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
	defer h.registerSessionStream(tokenHash(token), cancel)()

	mux, sendCh := h.streamSession(ctx)

	mux.subWG.Go(func() {
		defer cancel()
		pumpStream(ctx, sendCh, wsHeartbeatInterval, func(raw []byte, heartbeat bool) bool {
			wCtx, done := context.WithTimeout(ctx, wsClientWriteTimeout)
			defer done()
			if heartbeat {
				return conn.Ping(wCtx) == nil
			}
			return conn.Write(wCtx, websocket.MessageText, raw) == nil
		})
	})

	mux.enqueue(mux.ready())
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
			mux.controlError("", "invalid stream control frame")
			continue
		}
		switch strings.ToLower(strings.TrimSpace(req.Op)) {
		case "ping":
			mux.enqueue(streamOutboundFrame{Type: "pong", Timestamp: h.store.now().UnixMilli()})
		case "sub":
			mux.subscribeMany(req.Topics)
		case "unsub":
			mux.ack("unsub", mux.unsubscribe(req.Topics))
		default:
			mux.controlError("", "unsupported stream operation")
		}
	}

	cancel()
	mux.stopAll()
	_ = conn.Close(websocket.StatusGoingAway, "")
	_ = conn.CloseNow()
	mux.wait()
}

// A session owns its wire queue and topic lifetimes. Both transports use
// the same framing, acknowledgement and slow-consumer gap behavior.
func (h *HTTPHandler) streamSession(ctx context.Context) (*streamSessionMux, <-chan []byte) {
	sendCh := make(chan []byte, streamOutboundBufferSize)
	return &streamSessionMux{ctx: ctx, h: h, enqueueRaw: streamWriterQueue(ctx, sendCh), activeTopics: make(map[string]*streamLease)}, sendCh
}

func (m *streamSessionMux) enqueue(frame streamOutboundFrame) {
	if raw, err := json.Marshal(frame); err == nil {
		m.enqueueRaw(raw)
	}
}

type streamLease struct {
	cancel  context.CancelFunc
	release func()
}

type streamSessionMux struct {
	ctx          context.Context
	h            *HTTPHandler
	enqueueRaw   func([]byte)
	topicMu      sync.Mutex
	activeTopics map[string]*streamLease
	subWG        sync.WaitGroup
}

func (m *streamSessionMux) subscribeMany(topics []string) {
	var subscribed []string
	for _, topic := range topics {
		if err := m.subscribe(topic); err != nil {
			m.controlError(topic, err.Error())
		} else {
			subscribed = append(subscribed, strings.TrimSpace(topic))
		}
	}
	m.ack("sub", subscribed)
}

func (m *streamSessionMux) ready() streamOutboundFrame {
	return streamOutboundFrame{Type: "ready", Protocol: streamSubprotocol, Timestamp: m.h.store.now().UnixMilli()}
}

func (m *streamSessionMux) ack(op string, topics []string) {
	if len(topics) > 0 {
		m.enqueue(streamOutboundFrame{Type: "ack", Event: op, Topics: topics, Timestamp: m.h.store.now().UnixMilli()})
	}
}

func (m *streamSessionMux) controlError(topic, msg string) {
	m.enqueue(streamOutboundFrame{Type: "error", Topic: topic, Error: msg, Timestamp: m.h.store.now().UnixMilli()})
}

func (m *streamSessionMux) stopAll() {
	m.topicMu.Lock()
	active := m.activeTopics
	m.activeTopics = nil
	m.topicMu.Unlock()
	for _, lease := range active {
		lease.release()
	}
}

func (m *streamSessionMux) wait() { m.subWG.Wait() }

func (m *streamSessionMux) unsubscribe(topics []string) []string {
	var removed []string
	var releases []func()
	m.topicMu.Lock()
	for _, topic := range topics {
		key := strings.TrimSpace(topic)
		if lease := m.activeTopics[key]; lease != nil {
			delete(m.activeTopics, key)
			removed = append(removed, key)
			releases = append(releases, lease.release)
		}
	}
	m.topicMu.Unlock()
	for _, release := range releases {
		release()
	}
	return removed
}

// A reader can finish after a replacement has subscribed to the same name.
func (m *streamSessionMux) finish(key string, lease *streamLease) {
	lease.cancel()
	m.topicMu.Lock()
	if m.activeTopics[key] == lease {
		delete(m.activeTopics, key)
	}
	m.topicMu.Unlock()
}

// Serialize queue admission with detach, keeping encoding outside the lock.
func (m *streamSessionMux) deliver(ctx context.Context, key string, lease *streamLease, raw []byte) {
	m.topicMu.Lock()
	defer m.topicMu.Unlock()
	if m.activeTopics[key] == lease && ctx.Err() == nil {
		m.enqueueRaw(raw)
	}
}

// Domain services own the channels. Core drains a typed subscription until
// its producer closes, the client unsubscribes or the connection ends.
func forwardTopic[T any](m *streamSessionMux, ctx context.Context, key string, lease *streamLease, ch <-chan T, unsub func(), frame func(T) streamOutboundFrame) {
	m.subWG.Go(func() {
		defer m.finish(key, lease)
		defer unsub()
		pumpStream(ctx, ch, 0, func(evt T, _ bool) bool {
			f := frame(evt)
			if f.Event != "" || f.Payload != nil {
				f.Type, f.Topic = "event", key
				if raw, err := json.Marshal(f); err == nil {
					m.deliver(ctx, key, lease, raw)
				}
			}
			return true
		})
	})
}

func moduleFrame[T any](event string, gap bool, ts int64, payload *T) streamOutboundFrame {
	f := streamOutboundFrame{Event: event, Gap: gap, Timestamp: ts}
	if payload != nil {
		f.Payload = *payload
	}
	return f
}

func userStreamFrame[T interface{ StreamMetadata() (string, int64, bool) }](event T) streamOutboundFrame {
	channel, timestamp, gap := event.StreamMetadata()
	return moduleFrame(channel, gap, timestamp, &event)
}

// Reserve before opening a provider. stopAll closes admission under the same
// lock, so wait also covers a provider still attaching its reader.
func (m *streamSessionMux) reserve(key string) (context.Context, *streamLease, error) {
	m.topicMu.Lock()
	defer m.topicMu.Unlock()
	if m.ctx.Err() != nil || m.activeTopics == nil {
		return nil, nil, context.Canceled
	}
	if m.activeTopics[key] != nil {
		return nil, nil, nil
	}
	if len(m.activeTopics) >= maxStreamTopicsPerConn {
		return nil, nil, errors.New("stream topic subscription limit exceeded")
	}
	ctx, cancel := context.WithCancel(m.ctx)
	lease := &streamLease{cancel: cancel, release: cancel}
	m.activeTopics[key] = lease
	m.subWG.Add(1)
	return ctx, lease, nil
}

func (m *streamSessionMux) subscribe(rawTopic string) (err error) {
	parsed, err := parseStreamTopic(rawTopic)
	if err != nil {
		return err
	}
	subCtx, lease, err := m.reserve(parsed.raw)
	if lease == nil {
		return err
	}
	defer m.subWG.Done()
	stopEntry := sync.OnceFunc(func() { m.finish(parsed.raw, lease) })
	h, enqueue := m.h, m.enqueue
	defer func() {
		if err != nil {
			stopEntry()
		}
	}()

	switch parsed.kind {
	case "intel":
		svc, err := h.store.worldIntelService()
		if err != nil {
			return errors.New("world intelligence unavailable")
		}
		ch, unsub := svc.Subscribe(worldintel.StreamFilter{})
		forwardTopic(m, subCtx, parsed.raw, lease, ch, unsub, func(e worldintel.StreamEvent) streamOutboundFrame {
			return moduleFrame(e.Type, e.Gap, e.Timestamp, &e)
		})
	case "automation":
		svc, err := h.store.automationService()
		if err != nil {
			return errors.New("automation unavailable")
		}
		ch, unsub := svc.Subscribe()
		forwardTopic(m, subCtx, parsed.raw, lease, ch, unsub, func(e automation.StreamEvent) streamOutboundFrame {
			return moduleFrame(e.Type, e.Gap, e.Timestamp, &e)
		})
	case "tasks", "task":
		eng, err := h.store.tasksEngine()
		if err != nil {
			return errors.New("tasks engine unavailable")
		}
		ch, unsub := eng.Subscribe()
		forwardTopic(m, subCtx, parsed.raw, lease, ch, unsub, func(e tasks.TaskEvent) streamOutboundFrame {
			kind, payload := e.ForSubscriber(parsed.symbol)
			return moduleFrame(string(kind), e.Gap, e.Timestamp, payload)
		})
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
	case tradeexec.HLUserTopic:
		ch, unsub, err := h.store.hl.SubscribeHyperliquidUserStream(subCtx, parsed.user.Account, parsed.user.Vault)
		if err != nil {
			return err
		}
		forwardTopic(m, subCtx, parsed.raw, lease, ch, unsub, userStreamFrame)
	case tradeexec.LighterUserTopic:
		ch, unsub, err := h.store.lt.SubscribeLighterUserStream(subCtx, parsed.user.Account)
		if err != nil {
			return err
		}
		forwardTopic(m, subCtx, parsed.raw, lease, ch, unsub, userStreamFrame)
	default:
		return m.openMarket(subCtx, parsed, lease)
	}
	return nil
}

func (m *streamSessionMux) openMarket(ctx context.Context, topic parsedStreamTopic, lease *streamLease) error {
	svc, err := m.h.store.marketDataService()
	if err != nil {
		return errors.New("market data service unavailable")
	}
	send := func(data []byte) { m.deliver(ctx, topic.raw, lease, data) }
	release, err := svc.SubscribeTopic(ctx, topic.raw, topic.market, encodeMarketEvent, send)
	if err == nil && !m.attachRelease(topic.raw, lease, ctx, release) {
		return context.Canceled
	}
	return err
}

// A connection may close or replace a topic while the provider is opening it.
func (m *streamSessionMux) attachRelease(key string, lease *streamLease, ctx context.Context, release func()) bool {
	m.topicMu.Lock()
	if m.activeTopics[key] != lease || ctx.Err() != nil {
		m.topicMu.Unlock()
		release()
		return false
	}
	lease.release = func() {
		lease.cancel()
		release()
	}
	m.topicMu.Unlock()
	return true
}

// The subscriber owns acquisition, snapshot ordering and teardown. Keep
// all typed module streams on the same write budget and flush-error path.
func serveModuleSSE[T any](ctx context.Context, w http.ResponseWriter, events <-chan T, period time.Duration, name string, initial any, dispatch func(T, func(string, any) bool) bool) {
	serveSSE(ctx, w, events, period, name, initial, nil, func() any { return map[string]any{"timestamp": time.Now().UnixMilli()} }, dispatch)
}

func serveSSE[T any](ctx context.Context, w http.ResponseWriter, events <-chan T, period time.Duration, name string, initial any, onReady func(), pulse func() any, dispatch func(T, func(string, any) bool) bool) {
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
	if onReady != nil {
		onReady()
	}
	pumpStream(ctx, events, period, func(evt T, heartbeat bool) bool {
		if heartbeat {
			return send("heartbeat", pulse())
		}
		return dispatch(evt, send)
	})
}

// A zero interval drains a domain subscription without transport heartbeats.
func pumpStream[T any](ctx context.Context, events <-chan T, period time.Duration, send func(T, bool) bool) {
	var ticks <-chan time.Time
	if period > 0 {
		timer := time.NewTicker(period)
		defer timer.Stop()
		ticks = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			var empty T
			if !send(empty, true) {
				return
			}
		case evt, ok := <-events:
			if !ok || ctx.Err() != nil || !send(evt, false) {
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
	q, ok := liveStreamQuery(w, r)
	if !ok {
		return
	}
	if !h.allowRate(r, "stream-sse", 60) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	if _, ok := w.(http.Flusher); !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}
	ctx, release, acquired := h.acquireSSEStream(w, r, token)
	if !acquired {
		return
	}
	defer release()

	var topics []string
	seen := make(map[string]bool)
	for part := range strings.SplitSeq(q.Get("topics"), ",") {
		if key := strings.TrimSpace(part); key != "" && !seen[key] {
			seen[key] = true
			topics = append(topics, key)
			if len(topics) == maxStreamTopicsPerConn {
				break
			}
		}
	}

	w.Header().Set("Connection", "keep-alive")
	mux, sendCh := h.streamSession(ctx)

	defer mux.wait()
	defer mux.stopAll()
	serveSSE(ctx, w, sendCh, 15*time.Second, "ready", mux.ready(), func() { mux.subscribeMany(topics) }, func() any { return map[string]any{"ts": h.store.now().UnixMilli()} }, func(raw []byte, _ func(string, any) bool) bool {
		return writeSSEFrame(w, "frame", raw)
	})
}
