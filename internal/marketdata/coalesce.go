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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, context.Canceled
	}
	c := g.calls[key]
	if c == nil {
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		c = &inflightCall{done: make(chan struct{}), cancel: cancel}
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
			c.val, c.err = fn(shared)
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

func (c *ttlCache[V]) set(key string, value V, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) >= c.maxEntries {
		for k, entry := range c.items {
			if !now.Before(entry.expiresAt) {
				delete(c.items, k)
			}
		}
		if len(c.items) >= c.maxEntries {
			var oldestKey string
			var oldestTime time.Time
			first := true
			for k, entry := range c.items {
				if first || entry.expiresAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = entry.expiresAt
					first = false
				}
			}
			if oldestKey != "" {
				delete(c.items, oldestKey)
			}
		}
	}
	c.items[key] = cacheEntry[V]{
		value:     value,
		expiresAt: now.Add(ttl),
	}
}

func (c *ttlCache[V]) deletePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.items {
		if strings.HasPrefix(k, prefix) {
			delete(c.items, k)
		}
	}
}
