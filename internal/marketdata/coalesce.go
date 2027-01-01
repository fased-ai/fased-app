package marketdata

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

type inflightCall struct {
	done    chan struct{}
	waiters int
	limit   int
	work    func(context.Context) (any, error)
	cancel  context.CancelFunc
	val     any
	err     error
}

// callGroup coalesces concurrent identical upstream lookups into a single
// in-flight execution so UI grid tiles never stampede REST endpoints.
type callGroup struct {
	mu      sync.Mutex
	calls   map[string]*inflightCall
	workers sync.WaitGroup
	closed  bool
}

func newCallGroup() *callGroup {
	return &callGroup{
		calls: make(map[string]*inflightCall),
	}
}

// Each waiter keeps its deadline. The shared transport is bounded separately
// and canceled when its last observer leaves or the service shuts down.
func (g *callGroup) Do(ctx context.Context, key string, fn func(context.Context) (any, error)) (any, error) {
	return g.do(ctx, key, 0, fn)
}

// A positive limit joins compatible chart reads during one short collection
// window. Other lookups and trading reads dispatch immediately.
func (g *callGroup) do(ctx context.Context, key string, limit int, fn func(context.Context) (any, error)) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, context.Canceled
	}
	c := g.calls[key]
	if c != nil && c.work != nil && limit > c.limit {
		c.limit, c.work = limit, fn
	}
	if c == nil {
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		c = &inflightCall{done: make(chan struct{}), cancel: cancel, limit: limit, work: fn}
		g.calls[key] = c
		g.workers.Add(1)
		go func() {
			defer g.workers.Done()
			defer cancel()
			defer func() {
				if recover() != nil {
					c.err = errors.New("market provider failed")
				}
				g.mu.Lock()
				if g.calls[key] == c {
					delete(g.calls, key)
				}
				close(c.done)
				g.mu.Unlock()
			}()
			if limit > 0 {
				select {
				case <-shared.Done():
					c.err = shared.Err()
					return
				case <-time.After(6 * time.Millisecond):
				}
			}
			g.mu.Lock()
			run := c.work
			c.work = nil
			g.mu.Unlock()
			c.val, c.err = run(shared)
		}()
	}
	c.waiters++
	g.mu.Unlock()
	select {
	case <-ctx.Done():
		g.mu.Lock()
		c.waiters--
		if c.waiters == 0 && g.calls[key] == c {
			delete(g.calls, key)
			c.cancel()
		}
		g.mu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c.err == nil && limit > c.limit {
			// A larger reader arrived after dispatch. Never pass it a truncated result.
			return g.do(ctx, key, limit, fn)
		}
		return c.val, c.err
	}
}

func (g *callGroup) close() {
	g.mu.Lock()
	g.closed = true
	for _, c := range g.calls {
		c.cancel()
	}
	g.mu.Unlock()
	g.workers.Wait()
}

type cacheEntry[V any] struct {
	value     V
	expiresAt time.Time
}

// ttlCache stores bounded short-lived entries keyed by string with an injected clock.
type ttlCache[V any] struct {
	mu         sync.RWMutex
	maxEntries int
	weight     func(V) int
	now        func() time.Time
	items      map[string]cacheEntry[V]
}

func newTTLCache[V any](maxEntries int, now func() time.Time) *ttlCache[V] {
	if maxEntries <= 0 {
		maxEntries = 128
	}
	if now == nil {
		now = time.Now
	}
	return &ttlCache[V]{
		maxEntries: maxEntries,
		now:        now,
		items:      make(map[string]cacheEntry[V]),
	}
}

func (c *ttlCache[V]) get(key string) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}
	now := c.now()
	c.mu.RLock()
	entry, ok := c.items[key]
	c.mu.RUnlock()
	if !ok {
		return zero, false
	}
	if !now.Before(entry.expiresAt) {
		c.mu.Lock()
		if cur, still := c.items[key]; still && !now.Before(cur.expiresAt) {
			delete(c.items, key)
		}
		c.mu.Unlock()
		return zero, false
	}
	return entry.value, true
}

func (c *ttlCache[V]) expire() {
	if c == nil {
		return
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, entry := range c.items {
		if !now.Before(entry.expiresAt) {
			delete(c.items, k)
		}
	}
}

func (c *ttlCache[V]) set(key string, value V, ttl time.Duration) {
	if c == nil || ttl <= 0 {
		return
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, key)
	// Ordinary caches count entries. Chart pages charge by retained capacity.
	need := 1
	if c.weight != nil {
		need = c.weight(value)
		if need > c.maxEntries {
			return
		}
	}
	for c.weight != nil || len(c.items) >= c.maxEntries {
		var victim string
		var earliest time.Time
		used := 0
		for k, entry := range c.items {
			if !now.Before(entry.expiresAt) {
				delete(c.items, k)
				continue
			}
			if c.weight != nil {
				used += c.weight(entry.value)
			} else {
				used++
			}
			if earliest.IsZero() || entry.expiresAt.Before(earliest) {
				victim, earliest = k, entry.expiresAt
			}
		}
		if used+need <= c.maxEntries {
			break
		}
		delete(c.items, victim)
	}
	c.items[key] = cacheEntry[V]{
		value:     value,
		expiresAt: now.Add(ttl),
	}
}

// Cancel and detach matching loads before evicting. A later reader must
// never join a pre-invalidation flight, even if the provider ignores cancel.
func (s *Service) invalidateCharts(prefix string) {
	s.flight.mu.Lock()
	defer s.flight.mu.Unlock()
	for key, call := range s.flight.calls {
		if strings.HasPrefix(key, prefix) {
			delete(s.flight.calls, key)
			call.cancel()
		}
	}
	c := s.candleCache
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.items {
		if strings.HasPrefix(k, prefix) {
			delete(c.items, k)
		}
	}
}

// Share concurrent misses. Each source decides whether and how long to cache its result.
func (c *ttlCache[V]) load(ctx context.Context, g *callGroup, key string, fetch func(context.Context) (V, error)) (V, error) {
	if v, ok := c.get(key); ok {
		return v, nil
	}
	raw, err := g.Do(ctx, key, func(ctx context.Context) (any, error) {
		if v, ok := c.get(key); ok {
			return v, nil
		}
		return fetch(ctx)
	})
	var zero V
	if err != nil {
		return zero, err
	}
	v, ok := raw.(V)
	if !ok {
		return zero, errors.New("incompatible shared market response")
	}
	return v, nil
}
