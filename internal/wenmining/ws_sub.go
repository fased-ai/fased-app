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

// startWSWatcher starts optional Solana WebSocket accountSubscribe invalidation so cached
// runtime/staking snapshots invalidate immediately on accountNotification frames instead of polling.
func (e *Engine) startWSWatcher(ctx context.Context, cluster string) {
	if e.fixture || strings.TrimSpace(os.Getenv("FASED_MINING_WS_DISABLE")) == "1" {
		return
	}
	if _, err := deriveSolanaWSURL(e.devnetRPC); err != nil {
		return
	}
	e.mu.RLock()
	closed := e.closed
	e.mu.RUnlock()
	if closed {
		return
	}

	e.wsMu.Lock()
	if e.wsActive {
		e.wsMu.Unlock()
		return
	}
	wsCtx, cancel := context.WithCancel(ctx)
	e.wsCancel = cancel
	e.wsActive = true
	e.wsWG.Add(1)
	e.wsMu.Unlock()

	go func() {
		defer e.wsWG.Done()
		defer func() {
			e.wsMu.Lock()
			e.wsActive = false
			e.wsCancel = nil
			e.wsMu.Unlock()
		}()

		backoff := 2 * time.Second
		for {
			if wsCtx.Err() != nil {
				return
			}
			err := e.runWSSubscriptionSession(wsCtx, cluster)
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

func (e *Engine) stopWSWatcher() {
	e.wsMu.Lock()
	cancel := e.wsCancel
	e.wsMu.Unlock()
	if cancel != nil {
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
	wsURL, err := deriveSolanaWSURL(e.devnetRPC)
	if err != nil {
		return err
	}
	if e.checkRPCQuota != nil {
		if qErr := e.checkRPCQuota(sanitizeRPCHost(e.devnetRPC), "accountSubscribe"); qErr != nil {
			return qErr
		}
	}
	addrs := e.wsSubscribeAccounts(ctx, cluster)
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
