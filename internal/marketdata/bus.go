package marketdata

import (
	"strings"
	"sync"
)

const subscriberBufferSize = 64

type subscriber struct {
	deliveryMu sync.Mutex
	sequence   uint64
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

func busTypeVenueSymKey(evType, venueLower, symUpper string) string {
	return evType + "\x00" + venueLower + "\x00" + symUpper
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
	canonSym := strings.ToUpper(venueQuerySymbol(vLow, sym))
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
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		closedCh := make(chan Event)
		close(closedCh)
		return closedCh, func() {}
	}
	b.nextID++
	id := b.nextID
	copied := make([]Filter, len(filters))
	copy(copied, filters)
	sub := &subscriber{
		id:      id,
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
	return sub.ch, cancel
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
	if f.Symbol != "" && evt.Symbol != "" {
		if !strings.EqualFold(f.Symbol, evt.Symbol) {
			venue := evt.Venue
			if venue == "" {
				venue = f.Venue
			}
			if venue == "" || !strings.EqualFold(venueQuerySymbol(venue, f.Symbol), venueQuerySymbol(venue, evt.Symbol)) {
				return false
			}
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
		case <-ch:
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

	// Empty Type/Venue/Symbol events can match broader filter buckets; fall back to full scan
	// only when evt.Type == "" or evt.Venue == "" (rare control/test events).
	if evt.Type == "" || (evt.Venue == "" && len(b.byTypeVenue)+len(b.byTypeVenueSym) > 0) {
		for _, sub := range b.subs {
			if matchesFilters(sub.filters, evt) {
				sub.deliver(evt)
			}
		}
		return
	}

	vLow := strings.ToLower(strings.TrimSpace(evt.Venue))
	symTrim := strings.TrimSpace(evt.Symbol)

	// If evt.Symbol is empty (e.g. venue-wide allmids event), check exact venue + type + wildcard buckets.
	var b1, b2, b3, b4 []*subscriber
	b1 = b.wildcards
	b2 = b.byType[evt.Type]
	if vLow != "" {
		b3 = b.byTypeVenue[busTypeVenueKey(evt.Type, vLow)]
		if symTrim != "" {
			canonSym := strings.ToUpper(venueQuerySymbol(vLow, symTrim))
			b4 = b.byTypeVenueSym[busTypeVenueSymKey(evt.Type, vLow, canonSym)]
		} else if len(b.byTypeVenueSym) > 0 {
			// Empty event symbol can match symbol-specific filters on the same (type, venue).
			prefix := busTypeVenueKey(evt.Type, vLow) + "\x00"
			for k, list := range b.byTypeVenueSym {
				if strings.HasPrefix(k, prefix) {
					b4 = append(b4, list...)
				}
			}
		}
	}

	nonEmptyBuckets := 0
	if len(b1) > 0 {
		nonEmptyBuckets++
	}
	if len(b2) > 0 {
		nonEmptyBuckets++
	}
	if len(b3) > 0 {
		nonEmptyBuckets++
	}
	if len(b4) > 0 {
		nonEmptyBuckets++
	}
	if nonEmptyBuckets == 0 {
		return
	}

	// Fast path: single active bucket (common steady-state) needs zero dedupe state.
	if nonEmptyBuckets == 1 {
		var only []*subscriber
		switch {
		case len(b4) > 0:
			only = b4
		case len(b3) > 0:
			only = b3
		case len(b2) > 0:
			only = b2
		default:
			only = b1
		}
		for _, sub := range only {
			if matchesFilters(sub.filters, evt) {
				sub.deliver(evt)
			}
		}
		return
	}

	// Multi-bucket path: stack-allocated small dedupe slice avoids heap allocs.
	var seenStack [8]uint64
	seenLen := 0
	var seenOverflow map[uint64]struct{}
	visit := func(list []*subscriber) {
		for _, sub := range list {
			dup := false
			for i := 0; i < seenLen; i++ {
				if seenStack[i] == sub.id {
					dup = true
					break
				}
			}
			if !dup && seenOverflow != nil {
				_, dup = seenOverflow[sub.id]
			}
			if dup {
				continue
			}
			if seenLen < len(seenStack) {
				seenStack[seenLen] = sub.id
				seenLen++
			} else {
				if seenOverflow == nil {
					seenOverflow = make(map[uint64]struct{}, 8)
				}
				seenOverflow[sub.id] = struct{}{}
			}
			if matchesFilters(sub.filters, evt) {
				sub.deliver(evt)
			}
		}
	}
	visit(b4)
	visit(b3)
	visit(b2)
	visit(b1)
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
		canonSym := strings.ToUpper(venueQuerySymbol(vLow, symTrim))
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
