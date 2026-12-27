package providers

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/fased-ai/fased-app/internal/agents"
	"io"
	"net"
	"time"
)

var errWorker = errors.New("restricted session unavailable or not authorized")

// Only a single connected stream is available. No subprocess or shell fallback.
type isolatedRunner struct {
	conn   net.Conn
	verify func() error
}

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

const googleTarget = "google-included-v1:"

func workerTurn(ctx context.Context, c net.Conn, runtime, model string, instructions, data string, verify func() error) (Result, error) {
	// Let the protocol send its bounded interrupt before tearing down stdio.
	// A deadline also releases a stalled initialization or write without a turn ID.
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	stop := context.AfterFunc(ctx, func() {
		if c.SetDeadline(time.Now().Add(200*time.Millisecond)) != nil {
			_ = c.Close()
		}
	})
	defer stop()
	policy := agents.FieldPolicy{Remote: true}
	filtered := policy.JSON(data)
	if filtered == `{"error":"withheld"}` || agents.UnsafeAIText(filtered) {
		return Result{}, errWorker
	}
	prompt := agents.WrapUntrustedContextBlock("untrusted_workflow_data", filtered)
	runner := &isolatedRunner{c, verify}
	switch runtime {
	case "codex":
		r, _, err := runCodexAppServerTurn(ctx, runner, nil, codexAppServerTurnRequest{BinPath: "codex", Model: model, SystemPrompt: instructions, Prompt: prompt})
		return Result{Text: r.Text, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens}, err
	case "antigravity":
		return streamAntigravityACPV2(ctx, runner, Route{Model: model}, cliProviderCredential{}, agents.Prompt{Instructions: instructions, Messages: []agents.AgentV2Message{{Role: "user", Content: prompt}}}, nil, agents.Callbacks{})
	}
	return Result{}, errWorker
}
