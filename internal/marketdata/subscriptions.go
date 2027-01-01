package marketdata

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// ChartStream holds one bus subscription and the feed and rollup leases needed
// by its filters. The transport drains Events, then calls Dispatch for each.
type ChartStream struct {
	First   Filter
	Events  <-chan Event
	Close   func()
	service *Service
	source  *subscriber
	filters []Filter
	gaps    map[Filter]bool
}

// OpenChartQuery subscribes before fetching the initial snapshot so live updates queue during the read.
func (s *Service) OpenChartQuery(ctx context.Context, q url.Values) (*ChartStream, *CandleSeries, error) {
	filters, err := ParseChartFilters(q)
	if err != nil {
		return nil, nil, err
	}
	stream, err := s.OpenChart(ctx, filters)
	if err != nil {
		return nil, nil, err
	}
	first := filters[0]
	if strings.TrimSpace(q.Get("subs")) != "" || q.Get("noSnapshot") == "1" || strings.EqualFold(q.Get("noSnapshot"), "true") || first.Venue == "" || first.Symbol == "" {
		return stream, nil, nil
	}
	snap, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	series, err := s.GetCandles(snap, first.Venue, first.Symbol, first.Interval, TransformOptions{Style: first.Style}, 100)
	if err == nil {
		err = snap.Err()
	}
	if err != nil {
		stream.Close()
		return nil, nil, err
	}
	return stream, &series, nil
}

func (s *Service) OpenChart(ctx context.Context, filters []Filter) (*ChartStream, error) {
	stream, err := s.openChart(ctx, filters)
	if err != nil {
		return nil, err
	}
	closeStream := stream.Close
	stop := context.AfterFunc(ctx, closeStream)
	stream.Close = func() { stop(); closeStream() }
	return stream, nil
}

func (s *Service) openChart(ctx context.Context, filters []Filter) (*ChartStream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.hub.rootCtx.Err() != nil {
		return nil, context.Canceled
	}
	if len(filters) == 0 {
		return nil, errors.New("empty market subscription")
	}
	// A pane may request the same source for several display styles. Keep
	// distinct outputs but own just one source and one rollup per chart.
	var requested, upstream []Filter
	enabled := s.providerPolicy()
	addSource := func(f Filter) {
		if !slices.Contains(upstream, f) {
			upstream = append(upstream, f)
		}
	}
	for _, f := range filters {
		if f.Type == "heatmap" {
			f.Type = "orderbook"
		}
		if slices.Contains(requested, f) {
			continue
		}
		requested = append(requested, f)
		if f.Type == "liquidation" && f.Venue == "" {
			sources := liquidationSources(enabled, NormalizeBaseAsset(f.Symbol))
			if len(sources) == 0 {
				return nil, ErrDisabled
			}
			for _, source := range sources {
				addSource(source)
			}
			continue
		}
		if (f.Venue != "" || f.Type == "") && !enabled(f.Venue) {
			return nil, ErrDisabled
		}
		addSource(f)
		switch f.Style {
		case "", StyleStandard, StyleTick, StyleVolume:
		default:
			f.Style = StyleStandard
			addSource(f)
		}
	}
	source, unsub := s.bus.subscribeMulti(upstream)
	releases := []func(){unsub}
	init, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	type lease struct {
		shardKey
		interval string
	}
	acquired := make(map[lease]bool)
	for _, f := range upstream {
		if f.Type == "allmids" {
			k := lease{shardKey{venue: f.Venue}, ""}
			if !acquired[k] {
				acquired[k] = true
				releases = append(releases, s.AcquireAllMids(f.Venue))
			}
			continue
		}
		if f.Venue == "" || f.Symbol == "" {
			continue
		}
		k := lease{canonicalShardKey(f.Venue, f.Symbol), f.Interval}
		if f.Type != "liquidation" && k.interval != "" && !acquired[k] {
			acquired[k] = true
			releases = append(releases, s.cache.acquireInterval(f.Venue, f.Symbol, k.interval))
		}
		k.interval = ""
		if !acquired[k] {
			acquired[k] = true
			releases = append(releases, s.hub.acquire(init, f.Venue, f.Symbol))
		}
	}
	release := sync.OnceFunc(func() {
		for _, fn := range releases {
			fn()
		}
	})
	if s.hub.rootCtx.Err() != nil {
		release()
		return nil, context.Canceled
	}
	if err := init.Err(); err != nil {
		release()
		return nil, err
	}
	shutdown := context.AfterFunc(s.hub.rootCtx, release)
	return &ChartStream{First: filters[0], Events: source.ch, source: source, Close: func() { shutdown(); release() }, service: s, filters: requested}, nil
}

// Dispatch is single-reader. A dropped update remains visible even if the
// derived style cannot be computed until the next source bar.
func (c *ChartStream) Dispatch(evt Event, send func(Event) bool) bool {
	if evt.Type != "candle" || evt.Style != StyleStandard {
		return send(evt)
	}
	if matchesFilters(c.filters, evt) {
		if !send(evt) {
			return false
		}
	}
	var seen []string
	for _, f := range c.filters {
		switch f.Style {
		case "", StyleStandard, StyleTick, StyleVolume:
			continue
		}
		style := f.Style
		f.Style = StyleStandard
		if !matchesFilter(f, evt) || slices.Contains(seen, style) {
			continue
		}
		seen = append(seen, style)
		// Track a missing derived bar against its requested style. The key
		// is bounded by this pane's filters, even on a wildcard subscription.
		f.Style = style
		if evt.Gap {
			if c.gaps == nil {
				c.gaps = make(map[Filter]bool)
			}
			c.gaps[f] = true
		}
		bars, ok := c.service.CachedCandles(evt.Venue, evt.Symbol, evt.Interval, 160)
		if !ok {
			continue
		}
		transformed, err := TransformCandles(bars, TransformOptions{Style: style})
		if err != nil || len(transformed) == 0 {
			continue
		}
		next := evt
		next.Style = style
		next.Gap = c.gaps[f]
		delete(c.gaps, f)
		next.Payload = transformed[len(transformed)-1]
		if !send(next) {
			return false
		}
	}
	return true
}

type topicGroup struct {
	mu     sync.Mutex
	active map[string]*sharedTopic
	closed bool
	wg     sync.WaitGroup
}
type sharedTopic struct {
	filter    Filter
	stream    *ChartStream
	done      chan struct{}
	listeners map[*topicListener]struct{}
}
type topicListener struct {
	after   uint64
	deliver func([]byte)
	cancel  context.CancelFunc
}

// SubscribeTopic shares one encoding per wire topic in one service. Never
// perform provider I/O, encode or call connection queues under the group lock.
func (s *Service) SubscribeTopic(ctx context.Context, topic string, f Filter, encode func(string, Event) ([]byte, error), send func([]byte)) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.Venue != "" && !s.sourceEnabled(f.Venue) {
		return nil, ErrDisabled
	}
	g := &s.topics
	g.mu.Lock()
	if g.active == nil {
		g.active = make(map[string]*sharedTopic)
	}
	if err := ctx.Err(); err != nil {
		g.mu.Unlock()
		return nil, err
	}
	if g.active[topic] == nil && !g.closed {
		g.mu.Unlock()
		// The shared lease outlives the first listener. Registration itself must
		// still respect that listener's cancellation and deadline.
		stream, err := s.openChart(ctx, []Filter{f})
		if err != nil {
			return nil, err
		}
		g.mu.Lock()
		if g.closed || g.active[topic] != nil {
			stream.Close()
		} else {
			t := &sharedTopic{filter: f, stream: stream, done: make(chan struct{}), listeners: make(map[*topicListener]struct{})}
			g.active[topic] = t
			g.wg.Add(1)
			go func() {
				defer g.wg.Done()
				defer close(t.done)
				defer stream.Close()
				var listeners []*topicListener
				var sequence uint64
				var pendingGap bool
				for evt := range stream.Events {
					// The overflow marker is at the tail. Signal the jump on
					// the first surviving frame, even if a transform skips it.
					pendingGap = pendingGap || evt.Delivery != sequence+1
					sequence = evt.Delivery
					g.mu.Lock()
					listeners = listeners[:0]
					for l := range t.listeners {
						if evt.Delivery > l.after {
							listeners = append(listeners, l)
						}
					}
					g.mu.Unlock()
					if len(listeners) == 0 {
						pendingGap = false
						continue
					}
					stream.Dispatch(evt, func(e Event) bool {
						e.Gap = e.Gap || pendingGap
						data, err := encode(topic, e)
						pendingGap = err != nil || len(data) == 0
						if pendingGap {
							return true
						}
						for _, l := range listeners {
							l.deliver(data)
						}
						return true
					})
					clear(listeners)
				}
			}()
		}
	}
	if g.closed {
		g.mu.Unlock()
		return nil, errors.New("market service closed")
	}
	t := g.active[topic]
	if t.filter != f {
		g.mu.Unlock()
		return nil, errors.New("market topic already bound to a different filter")
	}
	// The first live frame supersedes a slower snapshot for this listener.
	listener, cancel := context.WithCancel(ctx)
	var delivery sync.Mutex
	live := false
	l := &topicListener{cancel: cancel, deliver: func(data []byte) {
		delivery.Lock()
		defer delivery.Unlock()
		if listener.Err() == nil {
			live = true
			send(data)
		}
	}}
	// A joining tab must not consume queued or in-flight frames from
	// before its subscription. The first listener owns the opening backlog.
	if len(t.listeners) != 0 {
		sub := t.stream.source
		sub.deliveryMu.Lock()
		l.after = sub.sequence
		sub.deliveryMu.Unlock()
	}
	t.listeners[l] = struct{}{}
	if read := s.topicSnapshot(f); read != nil {
		g.wg.Go(func() {
			snap, done := context.WithTimeout(listener, 10*time.Second)
			defer done()
			stop := context.AfterFunc(s.hub.rootCtx, done)
			defer stop()
			event, ok := read(snap)
			if !ok {
				return
			}
			// Avoid encoding a snapshot already superseded during the read.
			// Keep encoding outside the lock and recheck at delivery.
			delivery.Lock()
			superseded := live
			delivery.Unlock()
			if superseded || snap.Err() != nil {
				return
			}
			data, err := encode(topic, event)
			if err != nil {
				return
			}
			delivery.Lock()
			defer delivery.Unlock()
			if !live && snap.Err() == nil {
				send(data)
			}
		})
	}
	g.mu.Unlock()
	release := sync.OnceFunc(func() {
		cancel()
		g.mu.Lock()
		delete(t.listeners, l)
		last := len(t.listeners) == 0
		if last && g.active[topic] == t {
			delete(g.active, topic)
		}
		g.mu.Unlock()
		if last {
			t.stream.Close()
			<-t.done
		}
	})
	stop := context.AfterFunc(listener, release)
	return func() { stop(); release() }, nil
}

// topicSnapshot returns a deferred initial read only for feeds with a snapshot.
func (s *Service) topicSnapshot(f Filter) func(context.Context) (Event, bool) {
	switch f.Type {
	case "composite":
		return func(ctx context.Context) (Event, bool) {
			snap, err := s.GetCrossExchangeComposite(ctx, f.Symbol, 3600)
			return Event{Type: f.Type, Timestamp: snap.UpdatedAt * 1000, Payload: snap}, err == nil && ctx.Err() == nil
		}
	case "allmids":
		return func(ctx context.Context) (Event, bool) {
			snap, err := s.GetAllMids(ctx, f.Venue)
			return Event{Type: f.Type, Timestamp: snap.Timestamp, Payload: snap}, err == nil && len(snap.Mids) > 0 && ctx.Err() == nil
		}
	}
	return nil
}

// EvaluatorFeeds is confined to the automation evaluator loop. Alerts and
// forward Paper can share an upstream worker without depending on a chart.
type EvaluatorFeeds struct {
	Events      <-chan Event
	source      *Service
	unsubscribe func()
	leases      map[shardKey]func()
	sequence    uint64
	closed      bool
}

// The evaluator loop owns this subscription. Close is terminal.
func (f *EvaluatorFeeds) Close() { f.Attach(nil); f.closed = true }

func (f *EvaluatorFeeds) Attach(s *Service) {
	if f.closed || s == f.source {
		return
	}
	if f.unsubscribe != nil {
		f.unsubscribe()
	}
	for _, release := range f.leases {
		release()
	}
	*f = EvaluatorFeeds{}
	if s == nil {
		return
	}
	f.source = s
	f.leases = make(map[shardKey]func())
	f.Events, f.unsubscribe = s.SubscribeMulti([]Filter{{Type: "candle"}, {Type: "trade"}, {Type: "drawing"}, {Type: "allmids"}})
}

// EvaluatorUpdate carries only observed prices. Refresh requests a sweep
// from current records and never supplies a substitute for a lost tick.
type EvaluatorUpdate struct {
	Venue, Symbol string
	Price         float64
	AtSec         int64
	Mids          map[string]float64
	Refresh       bool
}

func (f *EvaluatorFeeds) Observe(ctx context.Context, current *Service, ev Event, ok bool) (out EvaluatorUpdate) {
	if f.closed || ctx.Err() != nil || f.Events == nil {
		return
	}
	if current != f.source {
		f.Attach(current)
		return
	}
	if !ok {
		f.Attach(nil)
		f.source = current // suppress reattachment until a replacement is published
		return
	}
	if ev.Delivery <= f.sequence {
		return
	}
	missed := ev.Delivery != f.sequence+1 || ev.Gap
	f.sequence = ev.Delivery
	if missed {
		out.Refresh = true
		return
	}
	out.Refresh = ev.Type == "candle" || ev.Type == "drawing"
	if ev.Venue == "" {
		return
	}
	out.Venue, out.Symbol = ev.Venue, ev.Symbol
	if ev.Type == "allmids" {
		m, valid := ev.Payload.(AllMidsPayload)
		if valid && m.Venue == ev.Venue && m.Timestamp >= 1000 && m.Timestamp <= ev.Timestamp && len(m.Mids) > 0 {
			for sym, px := range m.Mids {
				if sym == "" || !isFinitePositive(px) {
					return
				}
			}
			out.Mids, out.AtSec = m.Mids, m.Timestamp/1000
		}
	} else if ev.Symbol != "" {
		out.Price, out.AtSec = ev.ObservedTick()
	}
	return
}

func (f *EvaluatorFeeds) Reconcile(ctx context.Context, alerts, paper [][2]string) {
	if f.Events == nil {
		return
	}
	enabled := f.source.providerPolicy()
	wanted := make(map[shardKey]string)
	for i, targets := range [][][2]string{alerts, paper} {
		for _, pair := range targets {
			v, err := NormalizeVenue(pair[0])
			if err != nil || ctx.Err() != nil || !enabled(v) {
				continue
			}
			symbol, err := NormalizeSymbol(pair[1])
			if err != nil {
				continue
			}
			wanted[canonicalShardKey(v, symbol)] = symbol
			if i == 1 {
				switch v {
				case VenueHyperliquid, VenueHyperliquidTestnet, VenueLighter, VenueLighterTestnet:
					wanted[shardKey{venue: v}] = ""
				}
			}
		}
	}
	for k, release := range f.leases {
		if _, ok := wanted[k]; !ok {
			release()
			delete(f.leases, k)
		}
	}
	for k, symbol := range wanted {
		if ctx.Err() != nil {
			return
		}
		if _, held := f.leases[k]; held {
			continue
		}
		if symbol == "" {
			f.leases[k] = f.source.AcquireAllMids(k.venue)
		} else {
			f.leases[k] = f.source.hub.acquire(ctx, k.venue, symbol)
		}
	}
}

// TargetQuery reads a durable snapshot of one evaluator consumer's targets.
type TargetQuery func(context.Context) ([][2]string, error)

// RefreshTargets keeps the previous leases if either snapshot is unavailable.
// An empty successful pair releases all leases without starting a new service.
func (f *EvaluatorFeeds) RefreshTargets(ctx context.Context, open func() (*Service, error), alerts, paper TargetQuery) {
	var targets [2][][2]string
	for i, read := range []TargetQuery{alerts, paper} {
		if read == nil {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		rows, err := read(c)
		cancel()
		if err != nil || ctx.Err() != nil {
			return
		}
		targets[i] = rows
	}
	if ctx.Err() != nil || f.closed {
		return
	}
	if len(targets[0])+len(targets[1]) > 0 {
		md, err := open()
		if err != nil || md == nil {
			return
		}
		f.Attach(md)
	}
	f.Reconcile(ctx, targets[0], targets[1])
}
