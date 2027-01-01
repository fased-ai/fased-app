package core

import (
	"context"
	"sync"
	"time"
)

// Only static component names and times leave Core. These observations are
// process-local and never authorize a retry or an execution.
type workerCheck struct {
	unresolved  bool
	State       string `json:"state"`
	LastSuccess int64  `json:"lastSuccess,omitempty"`
	LastFailure int64  `json:"lastFailure,omitempty"`
	Deadline    int64  `json:"deadline,omitempty"`
	NextCheck   int64  `json:"nextCheck,omitempty"`
}

type workerHealth struct {
	mu     sync.Mutex
	checks map[string]workerCheck
}

func (h *workerHealth) record(name string, state string, at time.Time, deadline, next int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.checks == nil {
		h.checks = make(map[string]workerCheck)
	}
	c := h.checks[name]
	c.State, c.Deadline, c.NextCheck = state, deadline, next
	switch state {
	case "ok":
		c.unresolved = false
		c.LastSuccess = at.UnixMilli()
	case "failed", "stopped":
		c.unresolved = true
		c.LastFailure = at.UnixMilli()
	}
	h.checks[name] = c
}

// Each component has a single serial producer. A retry in progress does not
// clear the previous failure until it has actually succeeded.
func (h *workerHealth) check(ctx context.Context, name string, timeout, period time.Duration, run func(context.Context) error) {
	work, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	deadline, _ := work.Deadline()
	start := time.Now()
	h.record(name, "checking", start, deadline.UnixMilli(), 0)
	returned := false
	defer func() {
		if !returned {
			h.record(name, "stopped", time.Now(), 0, 0)
		}
	}()
	err := run(work)
	returned = true
	state := "ok"
	if ctx.Err() != nil {
		state = "stopped"
	} else if err != nil || work.Err() != nil {
		state = "failed"
	}
	next := int64(0)
	if period > 0 && ctx.Err() == nil {
		next = start.Add(period).UnixMilli()
	}
	h.record(name, state, time.Now(), 0, next)
}

// Resident loops must remain active until canceled. A completed warmup
// is expected to return, but its panic must still be reported.
func (h *workerHealth) supervise(ctx context.Context, name string, run func(context.Context)) {
	defer recoverBackgroundPanic(name)
	returned := false
	defer func() {
		if !returned || (ctx.Err() == nil && name != "hl-markets-warmup") {
			h.record(name, "stopped", time.Now(), 0, 0)
		}
	}()
	run(ctx)
	returned = true
}

func (h *workerHealth) snapshot(now time.Time) (map[string]workerCheck, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.checks) == 0 {
		return nil, true
	}
	out := make(map[string]workerCheck, len(h.checks))
	ok := true
	for name, c := range h.checks {
		if c.State == "checking" && now.UnixMilli() > c.Deadline {
			c.State = "stalled"
		} else if c.State == "checking" && c.unresolved {
			c.State = "retrying"
		}
		if c.State != "ok" && c.State != "checking" {
			ok = false
		}
		out[name] = c
	}
	return out, ok
}
