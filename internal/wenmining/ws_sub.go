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
		e.wsCancels = make(map[string]wsWatcherHandle)
	}
	if h, exists := e.wsCancels[c]; exists && h.cancel != nil {
		e.wsMu.Unlock()
		return
	}
	e.wsGen++
	myGen := e.wsGen
	wsCtx, cancel := context.WithCancel(ctx)
	e.wsCancels[c] = wsWatcherHandle{gen: myGen, cancel: cancel}
	e.wsWG.Add(1)
	e.wsMu.Unlock()

	go func() {
		defer e.wsWG.Done()
		defer func() {
			e.wsMu.Lock()
			if cur, ok := e.wsCancels[c]; ok && cur.gen == myGen {
				delete(e.wsCancels, c)
			}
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

// RestartWSWatcherIfEnabled cancels any active watcher for cluster and launches a fresh watcher
// against the latest resolved RPC endpoint when mining is enabled.
func (e *Engine) RestartWSWatcherIfEnabled(cluster string) {
	if e == nil || e.fixture || !e.IsMiningEnabled() {
		return
	}
	c := normalizeCluster(cluster)
	var prev context.CancelFunc
	e.wsMu.Lock()
	if h, ok := e.wsCancels[c]; ok {
		prev = h.cancel
		delete(e.wsCancels, c)
	}
	e.wsMu.Unlock()
	if prev != nil {
		prev()
	}
	e.StartWSWatcher(e.longLivedCtx(), c)
}

func (e *Engine) stopWSWatcher() {
	e.wsMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(e.wsCancels))
	for c, h := range e.wsCancels {
		if h.cancel != nil {
			cancels = append(cancels, h.cancel)
		}
		delete(e.wsCancels, c)
	}
	e.wsMu.Unlock()
	e.cacheMu.Lock()
	for k, t := range e.wsDebounceTimers {
		if t != nil {
			t.Stop()
		}
		delete(e.wsDebounceTimers, k)
	}
	clear(e.wsDebounceFirstAt)
	clear(e.wsLastInvalidatedAt)
	clear(e.wsHealthyUntil)
	e.cacheMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	e.wsWG.Wait()
}

func (e *Engine) markWSHealthy(cluster string, d time.Duration) {
	c := normalizeCluster(cluster)
	until := e.now().UTC().Add(d).Unix()
	e.cacheMu.Lock()
	if e.wsHealthyUntil == nil {
		e.wsHealthyUntil = make(map[string]int64)
	}
	e.wsHealthyUntil[c] = until
	e.cacheMu.Unlock()
}

func (e *Engine) clearWSHealthy(cluster string) {
	c := normalizeCluster(cluster)
	e.cacheMu.Lock()
	delete(e.wsHealthyUntil, c)
	e.cacheMu.Unlock()
}

const (
	wsInvalidationDebounceDelay = 3000 * time.Millisecond
	wsGlobalInvalidationMinGap  = 12 * time.Second
)

func (e *Engine) scheduleWSInvalidation(cluster string) {
	c := normalizeCluster(cluster)
	now := e.now().UTC()
	e.cacheMu.Lock()
	if e.wsDebounceTimers == nil {
		e.wsDebounceTimers = make(map[string]*time.Timer)
	}
	if e.wsDebounceFirstAt == nil {
		e.wsDebounceFirstAt = make(map[string]time.Time)
	}
	if e.wsLastInvalidatedAt == nil {
		e.wsLastInvalidatedAt = make(map[string]time.Time)
	}
	prev := e.wsDebounceTimers[c]
	lastAt := e.wsLastInvalidatedAt[c]
	delay := wsInvalidationDebounceDelay
	if !lastAt.IsZero() {
		if elapsed := now.Sub(lastAt); elapsed >= 0 && elapsed < wsGlobalInvalidationMinGap {
			// Inside cooldown window: keep an already-scheduled trailing-edge timer instead of thrashing
			// globalCache on every third-party Mainnet commit.
			if prev != nil {
				e.cacheMu.Unlock()
				return
			}
			if rem := wsGlobalInvalidationMinGap - elapsed; rem > delay {
				delay = rem
			}
		}
	}
	firstAt := e.wsDebounceFirstAt[c]
	if prev != nil {
		// Prevent continuous bursts from starving invalidation past wsGlobalInvalidationMinGap.
		if !firstAt.IsZero() && now.Sub(firstAt) >= wsGlobalInvalidationMinGap-wsInvalidationDebounceDelay {
			e.cacheMu.Unlock()
			return
		}
		prev.Stop()
	} else {
		e.wsDebounceFirstAt[c] = now
	}
	var gen *time.Timer
	gen = time.AfterFunc(delay, func() {
		firedAt := e.now().UTC()
		e.cacheMu.Lock()
		cur := e.wsDebounceTimers[c]
		if cur == gen {
			delete(e.wsDebounceTimers, c)
			delete(e.wsDebounceFirstAt, c)
		}
		if e.wsLastInvalidatedAt == nil {
			e.wsLastInvalidatedAt = make(map[string]time.Time)
		}
		e.wsLastInvalidatedAt[c] = firedAt
		e.cacheMu.Unlock()
		e.invalidateGlobalRPCCache(c)
	})
	e.wsDebounceTimers[c] = gen
	e.cacheMu.Unlock()
}

func (e *Engine) wsCurrentDerivedSlot(ctx context.Context, cluster string) uint64 {
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if !bind.Enabled || bind.ProgramID == "" || bind.LedgerID == "" {
		return 0
	}
	globalKey := c + ":" + bind.ProgramID + ":" + bind.LedgerID
	e.cacheMu.RLock()
	cached, hasCache := e.globalCache[globalKey]
	e.cacheMu.RUnlock()
	if hasCache && cached.data.Runtime != nil && cached.data.Runtime.Epoch > 0 {
		slot, _ := deriveWENMiningSlot(e.chainNowUnix(), cached.data.Runtime)
		return slot
	}
	return 0
}

func (e *Engine) wsSubscribeAccounts(ctx context.Context, cluster string) ([]string, uint64) {
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if !bind.Enabled || bind.ProgramID == "" || bind.LedgerID == "" {
		return nil, 0
	}
	var addrs []string
	if rt, err := onchain.WENMiningRuntimePDA(bind.ProgramID, bind.LedgerID); err == nil && rt != "" {
		addrs = append(addrs, rt)
	}
	if stk, err := onchain.WENMiningStakingStatePDA(bind.ProgramID, bind.LedgerID); err == nil && stk != "" {
		addrs = append(addrs, stk)
	}
	// Also subscribe to the active and observing Round PDAs when runtime timing is cached,
	// so third-party commits, reveals, and oracle votes invalidate the cache promptly.
	slot := e.wsCurrentDerivedSlot(ctx, c)
	if slot > 0 {
		if rkAddr, rkErr := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, slot); rkErr == nil && rkAddr != "" {
			addrs = append(addrs, rkAddr)
			if sh0, shErr := onchain.WENMiningShardPDA(bind.ProgramID, rkAddr, 0); shErr == nil && sh0 != "" {
				addrs = append(addrs, sh0)
			}
		}
		if slot > 1 {
			if obsAddr, obsErr := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, slot-1); obsErr == nil && obsAddr != "" {
				addrs = append(addrs, obsAddr)
			}
		}
	}
	return addrs, slot
}

var errWSSlotRollover = errors.New("wen mining slot rolled over")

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
	addrs, subscribedSlot := e.wsSubscribeAccounts(ctx, c)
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
	defer e.clearWSHealthy(c)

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
	e.markWSHealthy(c, 90*time.Second)

	sessionCtx, sessionCancel := context.WithCancel(ctx)
	defer sessionCancel()
	pingErrCh := make(chan error, 1)
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case <-t.C:
				pCtx, pCancel := context.WithTimeout(sessionCtx, 5*time.Second)
				pErr := conn.Ping(pCtx)
				pCancel()
				if pErr != nil {
					select {
					case pingErrCh <- pErr:
					default:
					}
					sessionCancel()
					return
				}
				e.markWSHealthy(c, 90*time.Second)
				if curSlot := e.wsCurrentDerivedSlot(sessionCtx, c); curSlot > 0 && curSlot != subscribedSlot {
					select {
					case pingErrCh <- errWSSlotRollover:
					default:
					}
					sessionCancel()
					return
				}
			}
		}
	}()

	for {
		select {
		case pErr := <-pingErrCh:
			if errors.Is(pErr, errWSSlotRollover) {
				return nil
			}
			return pErr
		default:
		}
		_, msg, rErr := conn.Read(sessionCtx)
		if rErr != nil {
			select {
			case pErr := <-pingErrCh:
				if errors.Is(pErr, errWSSlotRollover) {
					return nil
				}
				return pErr
			default:
			}
			return rErr
		}
		var frame struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(msg, &frame) == nil && frame.Method == "accountNotification" {
			e.markWSHealthy(c, 90*time.Second)
			e.scheduleWSInvalidation(c)
		}
	}
}
