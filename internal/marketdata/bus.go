package marketdata

import (
	"strings"
	"sync"
)

const subscriberBufferSize = 64

type subscriber struct {
	deliveryMu sync.Mutex
	sequence   uint64
	evicted    evictedPrints // Recorder only, protected by deliveryMu.
	id         uint64
	filters    []Filter
	ch         chan Event
	buckets    []busBucketRef
}

type busBucketKind uint8

const (
	bucketWildcard busBucketKind = iota
	bucketType
	bucketTypeVenue
	bucketTypeVenueSym
)

type busBucketRef struct {
	kind busBucketKind
	key  string
}

// Bus provides an in-process pub/sub channel with O(1) topic-indexed dispatch,
// concurrent RWMutex fan-out, bounded per-subscriber buffers, and non-blocking
// drop-oldest backpressure.
type Bus struct {
	mu             sync.RWMutex
	nextID         uint64
	subs           map[uint64]*subscriber
	byTypeVenueSym map[string][]*subscriber
	byTypeVenue    map[string][]*subscriber
	byType         map[string][]*subscriber
	wildcards      []*subscriber
	closed         bool
}

// NewBus constructs a new empty event bus.
func NewBus() *Bus {
	return &Bus{
		subs:           make(map[uint64]*subscriber),
		byTypeVenueSym: make(map[string][]*subscriber),
		byTypeVenue:    make(map[string][]*subscriber),
		byType:         make(map[string][]*subscriber),
	}
}

func busTypeVenueKey(evType, venueLower string) string {
	return evType + "\x00" + venueLower
}

func busTypeVenueSymKey(evType, venueLower, symbol string) string {
	return evType + "\x00" + venueLower + "\x00" + symbol
}

func classifyFilterBucket(f Filter) busBucketRef {
	if f.Type == "" {
		return busBucketRef{kind: bucketWildcard}
	}
	vLow := strings.ToLower(strings.TrimSpace(f.Venue))
	if vLow == "" {
		return busBucketRef{kind: bucketType, key: f.Type}
	}
	sym := strings.TrimSpace(f.Symbol)
	if sym == "" {
		return busBucketRef{kind: bucketTypeVenue, key: busTypeVenueKey(f.Type, vLow)}
	}
	canonSym := feedSymbol(vLow, sym)
	return busBucketRef{kind: bucketTypeVenueSym, key: busTypeVenueSymKey(f.Type, vLow, canonSym)}
}

func (b *Bus) indexSubscriberLocked(sub *subscriber) {
	if len(sub.filters) == 0 {
		ref := busBucketRef{kind: bucketWildcard}
		sub.buckets = []busBucketRef{ref}
		b.wildcards = append(b.wildcards, sub)
		return
	}
	seen := make(map[busBucketRef]struct{}, len(sub.filters))
	for _, f := range sub.filters {
		ref := classifyFilterBucket(f)
		if _, dup := seen[ref]; dup {
			continue
		}
		seen[ref] = struct{}{}
		sub.buckets = append(sub.buckets, ref)
		switch ref.kind {
		case bucketWildcard:
			b.wildcards = append(b.wildcards, sub)
		case bucketType:
			b.byType[ref.key] = append(b.byType[ref.key], sub)
		case bucketTypeVenue:
			b.byTypeVenue[ref.key] = append(b.byTypeVenue[ref.key], sub)
		case bucketTypeVenueSym:
			b.byTypeVenueSym[ref.key] = append(b.byTypeVenueSym[ref.key], sub)
		}
	}
}

func removeSubFromSlice(list []*subscriber, id uint64) []*subscriber {
	for i, s := range list {
		if s.id == id {
			last := len(list) - 1
			list[i] = list[last]
			list[last] = nil
			return list[:last]
		}
	}
	return list
}

func (b *Bus) unindexSubscriberLocked(sub *subscriber) {
	for _, ref := range sub.buckets {
		switch ref.kind {
		case bucketWildcard:
			b.wildcards = removeSubFromSlice(b.wildcards, sub.id)
		case bucketType:
			next := removeSubFromSlice(b.byType[ref.key], sub.id)
			if len(next) == 0 {
				delete(b.byType, ref.key)
			} else {
				b.byType[ref.key] = next
			}
		case bucketTypeVenue:
			next := removeSubFromSlice(b.byTypeVenue[ref.key], sub.id)
			if len(next) == 0 {
				delete(b.byTypeVenue, ref.key)
			} else {
				b.byTypeVenue[ref.key] = next
			}
		case bucketTypeVenueSym:
			next := removeSubFromSlice(b.byTypeVenueSym[ref.key], sub.id)
			if len(next) == 0 {
				delete(b.byTypeVenueSym, ref.key)
			} else {
				b.byTypeVenueSym[ref.key] = next
			}
		}
	}
	sub.buckets = nil
}

// Subscribe registers a listener matching filter and returns an event channel and cancel function.
func (b *Bus) Subscribe(filter Filter) (<-chan Event, func()) {
	return b.SubscribeMulti([]Filter{filter})
}

// SubscribeMulti registers a listener matching any of filters (or all events if filters is empty).
func (b *Bus) SubscribeMulti(filters []Filter) (<-chan Event, func()) {
	sub, cancel := b.subscribeMulti(filters)
	return sub.ch, cancel
}

func (b *Bus) subscribeMulti(filters []Filter) (*subscriber, func()) {
	return b.subscribeWithEvidence(filters, nil)
}

func (b *Bus) subscribeWithEvidence(filters []Filter, evicted evictedPrints) (*subscriber, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		closedCh := make(chan Event)
		close(closedCh)
		return &subscriber{ch: closedCh}, func() {}
	}
	b.nextID++
	id := b.nextID
	copied := make([]Filter, len(filters))
	copy(copied, filters)
	sub := &subscriber{
		id:      id,
		evicted: evicted,
		filters: copied,
		ch:      make(chan Event, subscriberBufferSize),
	}
	b.subs[id] = sub
	b.indexSubscriberLocked(sub)
	cancel := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if existing, ok := b.subs[id]; ok {
			b.unindexSubscriberLocked(existing)
			delete(b.subs, id)
			close(existing.ch)
		}
	}
	return sub, cancel
}

func matchesFilters(filters []Filter, evt Event) bool {
	if len(filters) == 0 {
		return true
	}
	for _, f := range filters {
		if matchesFilter(f, evt) {
			return true
		}
	}
	return false
}

func matchesFilter(f Filter, evt Event) bool {
	if f.Venue != "" && evt.Venue != "" && !strings.EqualFold(f.Venue, evt.Venue) {
		return false
	}
	if f.Symbol != "" && evt.Symbol != "" && f.Symbol != evt.Symbol {
		venue := strings.ToLower(firstNonEmptyStr(evt.Venue, f.Venue))
		if feedSymbol(venue, f.Symbol) != feedSymbol(venue, evt.Symbol) {
			return false
		}
	}
	if f.Interval != "" && evt.Interval != "" && f.Interval != evt.Interval {
		return false
	}
	if f.Style != "" && evt.Style != "" && f.Style != evt.Style {
		return false
	}
	if f.Type != "" && f.Type != evt.Type {
		return false
	}
	return true
}

func (sub *subscriber) deliver(evt Event) {
	sub.deliveryMu.Lock()
	defer sub.deliveryMu.Unlock()
	sub.sequence++
	evt.Delivery = sub.sequence
	ch := sub.ch
	select {
	case ch <- evt:
	default:
		select {
		case dropped := <-ch:
			if sub.evicted != nil {
				sub.evicted.recordEviction(dropped)
			}
			evt.Gap = true
		default:
		}
		select {
		case ch <- evt:
		default:
		}
	}
}

// Publish dispatches an event to all matching subscribers without blocking.
// Slow subscribers have their oldest queued event dropped before enqueuing the newest.
func (b *Bus) Publish(evt Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed || len(b.subs) == 0 {
		return
	}

	venue := strings.ToLower(strings.TrimSpace(evt.Venue))
	symbol := strings.TrimSpace(evt.Symbol)
	// A venue-wide message can match several symbol buckets belonging
	// to one listener. Visit each subscription once for broad events.
	if evt.Type == "" || venue == "" && len(b.byTypeVenue)+len(b.byTypeVenueSym) > 0 ||
		symbol == "" && len(b.byTypeVenueSym) > 0 {
		for _, sub := range b.subs {
			if matchesFilters(sub.filters, evt) {
				sub.deliver(evt)
			}
		}
		return
	}

	// Each subscriber is indexed once per distinct bucket. Visit narrower
	// buckets first and skip a listener if a narrower lookup already saw it.
	// Only listeners with overlapping filters need a duplicate check.
	var keys [bucketTypeVenueSym + 1]string
	visit := func(kind busBucketKind, list []*subscriber) {
	next:
		for _, sub := range list {
			if kind != bucketTypeVenueSym && len(sub.buckets) > 1 {
				for _, ref := range sub.buckets {
					if ref.kind > kind && keys[ref.kind] == ref.key {
						continue next
					}
				}
			}
			if matchesFilters(sub.filters, evt) {
				sub.deliver(evt)
			}
		}
	}
	if venue != "" {
		if symbol != "" && len(b.byTypeVenueSym) > 0 {
			keys[bucketTypeVenueSym] = busTypeVenueSymKey(evt.Type, venue, feedSymbol(venue, symbol))
			visit(bucketTypeVenueSym, b.byTypeVenueSym[keys[bucketTypeVenueSym]])
		}
		keys[bucketTypeVenue] = busTypeVenueKey(evt.Type, venue)
		visit(bucketTypeVenue, b.byTypeVenue[keys[bucketTypeVenue]])
	}
	keys[bucketType] = evt.Type
	visit(bucketType, b.byType[evt.Type])
	visit(bucketWildcard, b.wildcards)
}

// SubscriberCount reports active connected listeners.
func (b *Bus) SubscriberCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

// HasSubscribers reports whether at least one active subscriber matches evt.
func (b *Bus) HasSubscribers(evt Event) bool {
	if b == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed || len(b.subs) == 0 {
		return false
	}
	if evt.Type == "" || (evt.Venue == "" && len(b.byTypeVenue)+len(b.byTypeVenueSym) > 0) {
		for _, sub := range b.subs {
			if matchesFilters(sub.filters, evt) {
				return true
			}
		}
		return false
	}
	vLow := strings.ToLower(strings.TrimSpace(evt.Venue))
	symTrim := strings.TrimSpace(evt.Symbol)
	check := func(list []*subscriber) bool {
		for _, sub := range list {
			if matchesFilters(sub.filters, evt) {
				return true
			}
		}
		return false
	}
	if vLow != "" && symTrim != "" {
		canonSym := feedSymbol(vLow, symTrim)
		if check(b.byTypeVenueSym[busTypeVenueSymKey(evt.Type, vLow, canonSym)]) {
			return true
		}
	}
	if vLow != "" && check(b.byTypeVenue[busTypeVenueKey(evt.Type, vLow)]) {
		return true
	}
	if check(b.byType[evt.Type]) {
		return true
	}
	if check(b.wildcards) {
		return true
	}
	if vLow != "" && symTrim == "" && len(b.byTypeVenueSym) > 0 {
		prefix := busTypeVenueKey(evt.Type, vLow) + "\x00"
		for k, list := range b.byTypeVenueSym {
			if strings.HasPrefix(k, prefix) && check(list) {
				return true
			}
		}
	}
	return false
}

// Close closes all active subscriber channels deterministically.
func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for id, sub := range b.subs {
		close(sub.ch)
		delete(b.subs, id)
	}
	b.byTypeVenueSym = make(map[string][]*subscriber)
	b.byTypeVenue = make(map[string][]*subscriber)
	b.byType = make(map[string][]*subscriber)
	b.wildcards = nil
}
