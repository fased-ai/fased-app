package core

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/hub"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// Install factories during preparation, before any HTTP, tool or worker entry
// point runs. Opening a store must not create optional databases or keys.
type serviceFactories struct {
	catalog func(serviceInputs) (*hub.Service, error)
}

func defaultServiceFactories() serviceFactories {
	return serviceFactories{catalog: openHubService}
}

// Read configuration on first use: the launcher finishes configuring the
// execution profile after PrepareInstalled, before StartBackground.
type serviceInputs struct {
	dir     string
	fixture bool
	now     func() time.Time
}

// Each optional service group serializes its own first open. Failed opens
// publish nothing. Detach under this lock, then drain outside it.
type serviceSlot[T any] struct {
	mu        sync.Mutex
	current   atomic.Pointer[T]
	attaching atomic.Bool
}

func (slot *serviceSlot[T]) get(s *Store, open func(serviceInputs) (*T, error)) (*T, error) {
	return slot.load(s, open, nil)
}

func (slot *serviceSlot[T]) load(s *Store, open func(serviceInputs) (*T, error), published func()) (*T, error) {
	if s == nil {
		return nil, venuecrypto.ErrUnavailable
	}
	// Only construction and detach need serialization. Read the pointer
	// before the shutdown flag so a late open cannot escape during Close.
	if rt := slot.current.Load(); rt != nil && !slot.attaching.Load() && !s.closing.Load() {
		return rt, nil
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if s.closing.Load() || open == nil {
		return nil, venuecrypto.ErrUnavailable
	}
	if rt := slot.current.Load(); rt != nil {
		return rt, nil
	}
	rt, err := open(serviceInputs{dir: s.dir, fixture: s.providerFixture || s.dir == "", now: s.now})
	if err != nil {
		return nil, err
	}
	if rt == nil {
		return nil, venuecrypto.ErrUnavailable
	}
	// Internal event receivers need visibility during attachment. Other
	// callers wait until recovery has completed before using the service.
	if published != nil {
		slot.attaching.Store(true)
		defer slot.attaching.Store(false)
	}
	slot.current.Store(rt)
	// Close may have started during the open. Its waiting detach must
	// drain this instance, but no caller should receive it.
	if s.closing.Load() {
		return nil, venuecrypto.ErrUnavailable
	}
	if published != nil {
		published()
		if s.closing.Load() {
			return nil, venuecrypto.ErrUnavailable
		}
	}
	return rt, nil
}

func (slot *serviceSlot[T]) detach() *T {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.current.Swap(nil)
}

func closeService[T any, P interface {
	*T
	Close() error
}](slot *serviceSlot[T]) error {
	if svc := slot.detach(); svc != nil {
		return P(svc).Close()
	}
	return nil
}

// Register while holding the stream registry or timer lock. Shutdown
// drains those registries before waiting, including already-fired timers.
func (s *Store) beginVenueWork() context.Context {
	s.venueCtxMu.Lock()
	defer s.venueCtxMu.Unlock()
	if s.venueCtx == nil {
		s.venueCtx, s.cancelVenue = context.WithCancel(context.Background())
	}
	s.venueWork.Add(1)
	return s.venueCtx
}
