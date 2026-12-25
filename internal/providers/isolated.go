package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
)

var errWorker = errors.New("restricted session unavailable or not authorized")

// Only a single connected stream is available. No subprocess or shell fallback.
type isolatedRunner struct{ conn net.Conn }

func (*isolatedRunner) LookPath(string) (string, error) { return "", errWorker }
func (*isolatedRunner) FileExistsNonEmpty(string) bool  { return false }
func (*isolatedRunner) Run(context.Context, string, []string, string) ([]byte, []byte, int, error) {
	return nil, nil, -1, errWorker
}
func (*isolatedRunner) Start(context.Context, string, []string, string) (io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	return nil, nil, nil, nil, errWorker
}
func (r *isolatedRunner) StartInteractive(context.Context, string, []string, []string) (io.WriteCloser, io.ReadCloser, io.ReadCloser, func() error, func(), error) {
	c := r.conn
	r.conn = nil
	if c == nil {
		return nil, nil, nil, nil, nil, errWorker
	}
	return c, c, nil, c.Close, func() { c.Close() }, nil
}

// Only the worker's own current response can authorize included usage.
// Catalog availability and the desktop user's quota are not evidence of this.
func (s *codexAppServerSession) includedUsage(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	reply, err := s.call(ctx, "account/rateLimits/read", map[string]any{}, nil)
	var policy struct {
		OrdinaryUsageAllowed bool
		RateLimits           struct {
			Primary, Secondary   *CodexRateWindow
			Credits              struct{ HasCredits, Unlimited *bool }
			SpendControlReached  bool
			RateLimitReachedType *string
		}
	}
	if err != nil || reply.Error != nil || json.Unmarshal(reply.Result, &policy) != nil || !policy.OrdinaryUsageAllowed {
		return false
	}
	q := policy.RateLimits
	if q.SpendControlReached || q.RateLimitReachedType != nil || q.Primary == nil || q.Credits.HasCredits == nil || *q.Credits.HasCredits || q.Credits.Unlimited == nil || *q.Credits.Unlimited {
		return false
	}
	for _, w := range []*CodexRateWindow{q.Primary, q.Secondary} {
		if w != nil && (w.UsedPercent == nil || *w.UsedPercent < 0 || *w.UsedPercent >= 100) {
			return false
		}
	}
	return true
}
