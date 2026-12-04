package wenmining

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/onchain"
)

func deriveSolanaWSURL(rawHTTP string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawHTTP))
	if err != nil || u.Host == "" {
		return "", errors.New("invalid Solana RPC URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "wss", "ws":
	default:
		return "", errors.New("unsupported Solana RPC scheme")
	}
	return u.String(), nil
}

// StartWSWatcher starts optional per-cluster Solana WebSocket accountSubscribe invalidation so cached
// runtime/staking snapshots invalidate immediately on accountNotification frames instead of polling.
func (e *Engine) StartWSWatcher(ctx context.Context, cluster string) {
	if e.fixture || strings.TrimSpace(os.Getenv("FASED_MINING_WS_DISABLE")) == "1" {
		return
	}
	c := normalizeCluster(cluster)
	rawRPC, _, ok := e.resolveClusterDirectRPC(c)
	if !ok {
		return
	}
	if _, err := deriveSolanaWSURL(rawRPC); err != nil {
		return
	}
	e.mu.RLock()
	closed := e.closed
	e.mu.RUnlock()
	if closed {
		return
	}

	e.wsMu.Lock()
	if e.wsCancels == nil {
		e.wsCancels = make(map[string]context.CancelFunc)
	}
	if e.wsCancels[c] != nil {
		e.wsMu.Unlock()
		return
	}
	wsCtx, cancel := context.WithCancel(ctx)
	e.wsCancels[c] = cancel
	e.wsWG.Add(1)
	e.wsMu.Unlock()

	go func() {
		defer e.wsWG.Done()
		defer func() {
			e.wsMu.Lock()
			delete(e.wsCancels, c)
			e.wsMu.Unlock()
		}()

		backoff := 2 * time.Second
		for {
			if wsCtx.Err() != nil {
				return
			}
			err := e.runWSSubscriptionSession(wsCtx, c)
			if wsCtx.Err() != nil {
				return
			}
			if err == nil {
				backoff = 2 * time.Second
			}
			t := time.NewTimer(backoff)
			select {
			case <-wsCtx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			if backoff < 60*time.Second {
				backoff *= 2
				if backoff > 60*time.Second {
					backoff = 60 * time.Second
				}
			}
		}
	}()
}

func (e *Engine) startWSWatcher(ctx context.Context, cluster string) {
	e.StartWSWatcher(ctx, cluster)
}

// StartWSWatcherIfEnabled starts the cluster WebSocket watcher under the engine's long-lived context
// when mining is active (used after runtime custody RPC updates).
func (e *Engine) StartWSWatcherIfEnabled(cluster string) {
	if e == nil || e.fixture || !e.IsMiningEnabled() {
		return
	}
	e.StartWSWatcher(e.longLivedCtx(), cluster)
}

func (e *Engine) stopWSWatcher() {
	e.wsMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(e.wsCancels))
	for c, cancel := range e.wsCancels {
		cancels = append(cancels, cancel)
		delete(e.wsCancels, c)
	}
	e.wsMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	e.wsWG.Wait()
}

func (e *Engine) wsSubscribeAccounts(ctx context.Context, cluster string) []string {
	bind := e.resolveClusterBinding(ctx, cluster)
	if !bind.Enabled || bind.ProgramID == "" || bind.LedgerID == "" {
		return nil
	}
	var addrs []string
	if rt, err := onchain.WENMiningRuntimePDA(bind.ProgramID, bind.LedgerID); err == nil && rt != "" {
		addrs = append(addrs, rt)
	}
	if stk, err := onchain.WENMiningStakingStatePDA(bind.ProgramID, bind.LedgerID); err == nil && stk != "" {
		addrs = append(addrs, stk)
	}
	return addrs
}

func (e *Engine) runWSSubscriptionSession(ctx context.Context, cluster string) error {
	c := normalizeCluster(cluster)
	rawRPC, rpcHost, ok := e.resolveClusterDirectRPC(c)
	if !ok {
		return errors.New("Solana RPC unavailable for cluster")
	}
	wsURL, err := deriveSolanaWSURL(rawRPC)
	if err != nil {
		return err
	}
	if e.checkRPCQuota != nil {
		if qErr := e.checkRPCQuota(rpcHost, "accountSubscribe"); qErr != nil {
			return qErr
		}
	}
	addrs := e.wsSubscribeAccounts(ctx, c)
	if len(addrs) == 0 {
		return errors.New("no WEN mining PDAs to watch")
	}

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPClient: e.httpClient,
	})
	dialCancel()
	if err != nil {
		return err
	}
	defer conn.CloseNow()

	for i, addr := range addrs {
		req := map[string]any{
			"jsonrpc": "2.0",
			"id":      i + 1,
			"method":  "accountSubscribe",
			"params": []any{
				addr,
				map[string]any{"encoding": "base64", "commitment": "confirmed"},
			},
		}
		rawReq, _ := json.Marshal(req)
		wCtx, wCancel := context.WithTimeout(ctx, 5*time.Second)
		wErr := conn.Write(wCtx, websocket.MessageText, rawReq)
		wCancel()
		if wErr != nil {
			return wErr
		}
	}

	for {
		_, msg, rErr := conn.Read(ctx)
		if rErr != nil {
			return rErr
		}
		var frame struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(msg, &frame) == nil && frame.Method == "accountNotification" {
			e.invalidateRPCCache(cluster)
			e.invalidateFcodCache()
		}
	}
}
