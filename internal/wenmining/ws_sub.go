package wenmining

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strings"
	"sync"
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
		reconnecting := false
		for {
			if wsCtx.Err() != nil {
				return
			}
			var readyAt time.Time
			_ = e.runWSSubscriptionSession(wsCtx, c, func() {
				readyAt = time.Now()
				if reconnecting && wsCtx.Err() == nil {
					// Account notifications missed while offline cannot be replayed.
					e.invalidateRPCCacheScoped(c, "", true)
				}
			})
			reconnecting = true
			if wsCtx.Err() != nil {
				return
			}
			if !readyAt.IsZero() && time.Since(readyAt) >= 15*time.Second {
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

type wsSubKind uint8

const (
	wsSubKindRuntime wsSubKind = iota + 1
	wsSubKindStaking
	wsSubKindRound
	wsSubKindShard
	wsSubKindLiveRace

	// Periodic full-refresh ceiling so unsubscribed accounts (Treasury, SupplyAtoms, SysvarClock) stay fresh.
	wsDirectPatchMaxAgeSec int64 = 180
)

type wsSubTarget struct {
	addr    string
	kind    wsSubKind
	slot    uint64
	shardID uint8
}

func (e *Engine) wsSubscribeTargets(ctx context.Context, cluster string) ([]wsSubTarget, uint64) {
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if !bind.Enabled || bind.ProgramID == "" || bind.LedgerID == "" {
		return nil, 0
	}
	var targets []wsSubTarget
	if rt, err := onchain.WENMiningRuntimePDA(bind.ProgramID, bind.LedgerID); err == nil && rt != "" {
		targets = append(targets, wsSubTarget{addr: rt, kind: wsSubKindRuntime})
	}
	if stk, err := onchain.WENMiningStakingStatePDA(bind.ProgramID, bind.LedgerID); err == nil && stk != "" {
		targets = append(targets, wsSubTarget{addr: stk, kind: wsSubKindStaking})
	}
	// Also subscribe to the active and observing Round PDAs when runtime timing is cached,
	// so third-party commits, reveals, and oracle votes update the cache promptly.
	slot := e.wsCurrentDerivedSlot(ctx, c)
	if slot > 0 {
		if rkAddr, rkErr := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, slot); rkErr == nil && rkAddr != "" {
			targets = append(targets, wsSubTarget{addr: rkAddr, kind: wsSubKindRound, slot: slot})
			if sh0, shErr := onchain.WENMiningShardPDA(bind.ProgramID, rkAddr, 0); shErr == nil && sh0 != "" {
				targets = append(targets, wsSubTarget{addr: sh0, kind: wsSubKindShard, slot: slot, shardID: 0})
			}
		}
		if slot > 1 {
			if obsAddr, obsErr := onchain.WENMiningRoundPDA(bind.ProgramID, bind.LedgerID, slot-1); obsErr == nil && obsAddr != "" {
				targets = append(targets, wsSubTarget{addr: obsAddr, kind: wsSubKindLiveRace, slot: slot - 1})
			}
		}
	}
	return targets, slot
}

func (e *Engine) wsSubscribeAccounts(ctx context.Context, cluster string) ([]string, uint64) {
	targets, slot := e.wsSubscribeTargets(ctx, cluster)
	addrs := make([]string, len(targets))
	for i, t := range targets {
		addrs[i] = t.addr
	}
	return addrs, slot
}

type wsAccountNotification struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Method string          `json:"method"`
	Params struct {
		Subscription uint64 `json:"subscription"`
		Result       struct {
			Context struct {
				Slot uint64 `json:"slot"`
			} `json:"context"`
			Value struct {
				Owner string   `json:"owner"`
				Data  []string `json:"data"`
			} `json:"value"`
		} `json:"result"`
	} `json:"params"`
}

// applyWSAccountNotification decodes a Solana accountNotification base64 payload and patches the warm
// globalCache in place when owner, ledger, slot, and monotonic context.slot checks all pass.
// Returns true if the cache was patched in place (avoiding a full HTTP getMultipleAccounts round-trip);
// returns false when the caller should fall back to scheduled cache invalidation.
func (e *Engine) applyWSAccountNotification(ctx context.Context, cluster string, target wsSubTarget, notifSlot uint64, owner string, data []string) bool {
	if len(data) == 0 || strings.TrimSpace(data[0]) == "" {
		return false
	}
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if !bind.Enabled || bind.ProgramID == "" || bind.LedgerID == "" {
		return false
	}
	if strings.TrimSpace(owner) != bind.ProgramID {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(data[0])
	if err != nil || len(raw) == 0 {
		return false
	}
	if floor := e.clusterSlotFloorValue(c); floor > 0 && notifSlot > 0 && notifSlot < floor {
		// Stale relative to a recent local write; ignore older WS frame.
		return true
	}

	globalKey := c + ":" + bind.ProgramID + ":" + bind.LedgerID
	nowSec := e.now().UTC().Unix()

	var (
		decodedRT   *onchain.WENMiningRuntimeAccount
		decodedSTK  *onchain.WENMiningStakingStateAccount
		decodedRK   *onchain.WENMiningRoundAccount
		decodedSH   *onchain.WENMiningRoundShardAccount
		decodedLive *onchain.WENMiningRoundAccount
	)
	switch target.kind {
	case wsSubKindRuntime:
		if len(raw) != onchain.WENMiningSpaceRuntime {
			return false
		}
		rt, dErr := onchain.DecodeWENMiningRuntime(raw)
		if dErr != nil || rt.Ledger != bind.LedgerID {
			return false
		}
		decodedRT = &rt
	case wsSubKindStaking:
		if len(raw) != onchain.WENMiningSpaceStakingState {
			return false
		}
		st, dErr := onchain.DecodeWENMiningStakingState(raw)
		if dErr != nil || st.Ledger != bind.LedgerID {
			return false
		}
		decodedSTK = &st
	case wsSubKindRound:
		if len(raw) != onchain.WENMiningSpaceRound {
			return false
		}
		rk, dErr := onchain.DecodeWENMiningRound(raw)
		if dErr != nil || rk.Ledger != bind.LedgerID || (target.slot > 0 && rk.Slot != target.slot) {
			return false
		}
		decodedRK = &rk
	case wsSubKindShard:
		if len(raw) != onchain.WENMiningSpaceRoundShard {
			return false
		}
		sh, dErr := onchain.DecodeWENMiningRoundShard(raw)
		if dErr != nil || sh.ShardID != target.shardID {
			return false
		}
		decodedSH = &sh
	case wsSubKindLiveRace:
		if len(raw) != onchain.WENMiningSpaceRound {
			return false
		}
		lr, dErr := onchain.DecodeWENMiningRound(raw)
		if dErr != nil || lr.Ledger != bind.LedgerID || (target.slot > 0 && lr.Slot != target.slot) {
			return false
		}
		decodedLive = &lr
	default:
		return false
	}

	e.cacheMu.Lock()
	cached, ok := e.globalCache[globalKey]
	if !ok || cached.fetchedAt == 0 || cached.data.Runtime == nil {
		e.cacheMu.Unlock()
		return false
	}
	if cached.fullFetchedAt > 0 && nowSec-cached.fullFetchedAt >= wsDirectPatchMaxAgeSec {
		e.cacheMu.Unlock()
		return false
	}

	var prevRoleSlot uint64
	switch target.kind {
	case wsSubKindRuntime:
		prevRoleSlot = cached.runtimeSlot
	case wsSubKindStaking:
		prevRoleSlot = cached.stakingSlot
	case wsSubKindRound:
		prevRoleSlot = cached.roundSlot
	case wsSubKindShard:
		prevRoleSlot = cached.shardSlot
	case wsSubKindLiveRace:
		prevRoleSlot = cached.liveRaceSlot
	}
	if notifSlot > 0 && prevRoleSlot > 0 && notifSlot < prevRoleSlot {
		e.cacheMu.Unlock()
		return true
	}

	needsInvalidation := false
	triggerAsyncBackfill := false
	backfillSlot := cached.data.RoundSlot

	switch target.kind {
	case wsSubKindRuntime:
		cached.data.Runtime = decodedRT
		if strings.TrimSpace(decodedRT.BTCMint) != "" {
			cached.data.BTCMint = decodedRT.BTCMint
		}
		if strings.TrimSpace(decodedRT.Mint) != "" {
			cached.data.Mint = decodedRT.Mint
		}
		if notifSlot > cached.runtimeSlot {
			cached.runtimeSlot = notifSlot
		}
	case wsSubKindStaking:
		cached.data.Staking = decodedSTK
		if notifSlot > cached.stakingSlot {
			cached.stakingSlot = notifSlot
		}
	case wsSubKindRound:
		if cached.data.RoundSlot != decodedRK.Slot {
			e.cacheMu.Unlock()
			return false
		}
		if cached.data.Round != nil && decodedRK.ShardCount > cached.data.Round.ShardCount {
			needsInvalidation = true
		}
		cached.data.Round = decodedRK
		if notifSlot > cached.roundSlot {
			cached.roundSlot = notifSlot
		}
		delete(e.revealedDepthCache, fmtRoundDepthKey(c, bind.ProgramID, bind.LedgerID, decodedRK.Slot))
	case wsSubKindShard:
		if target.slot > 0 && cached.data.RoundSlot != target.slot {
			e.cacheMu.Unlock()
			return false
		}
		if target.shardID == 0 {
			cached.data.Shard = decodedSH
		}
		nextShards := make(map[uint8]*onchain.WENMiningRoundShardAccount, len(cached.data.Shards)+1)
		for sid, existing := range cached.data.Shards {
			nextShards[sid] = existing
		}
		shCopy := *decodedSH
		nextShards[decodedSH.ShardID] = &shCopy
		cached.data.Shards = nextShards
		if notifSlot > cached.shardSlot {
			cached.shardSlot = notifSlot
		}
		delete(e.revealedDepthCache, fmtRoundDepthKey(c, bind.ProgramID, bind.LedgerID, cached.data.RoundSlot))
	case wsSubKindLiveRace:
		if cached.data.RoundSlot == 0 || decodedLive.Slot+1 != cached.data.RoundSlot {
			e.cacheMu.Unlock()
			return false
		}
		wasSettled := cached.data.LiveRaceRound != nil && cached.data.LiveRaceRound.Stage >= 3
		cached.data.LiveRaceRound = decodedLive
		if notifSlot > cached.liveRaceSlot {
			cached.liveRaceSlot = notifSlot
		}
		if decodedLive.Stage >= 3 && !wasSettled {
			triggerAsyncBackfill = true
		}
	}

	if notifSlot > cached.contextSlot {
		cached.contextSlot = notifSlot
	}
	cached.fetchedAt = nowSec
	e.globalCache[globalKey] = cached
	e.cacheMu.Unlock()

	if notifSlot > 0 {
		e.recordObservedSlot(c, notifSlot)
		e.clearClusterSlotFloor(c, notifSlot)
	}
	if triggerAsyncBackfill && backfillSlot > 0 {
		e.launchAsyncRecentRoundsSync(c, "", bind.ProgramID, bind.LedgerID, backfillSlot, 144, true)
	}
	return !needsInvalidation
}

func fmtRoundDepthKey(cluster, prog, ledger string, slot uint64) string {
	return cluster + ":" + prog + ":" + ledger + ":" + formatUint64(slot)
}

func formatUint64(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func (e *Engine) runWSSubscriptionSession(ctx context.Context, cluster string, onReady func()) error {
	c := normalizeCluster(cluster)
	rawRPC, rpcHost, ok := e.resolveClusterDirectRPC(c)
	if !ok {
		return errors.New("Solana RPC unavailable for cluster")
	}
	wsURL, err := deriveSolanaWSURL(rawRPC)
	if err != nil {
		return err
	}
	if e.miningRPCGate != nil {
		if _, _, err := e.miningRPCGate(rpcHost, -1); err != nil {
			return err
		}
	} else if e.checkRPCQuota != nil {
		if qErr := e.checkRPCQuota(rpcHost, "accountSubscribe"); qErr != nil {
			return qErr
		}
	}
	initialTargets, subscribedSlot := e.wsSubscribeTargets(ctx, c)
	if len(initialTargets) == 0 {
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

	var (
		writeMu      sync.Mutex
		subMu        sync.Mutex
		nextReqID    uint64
		pendingSubs  = make(map[uint64]wsSubTarget, 8)
		activeByID   = make(map[uint64]wsSubTarget, 8)
		subIDByAddr  = make(map[string]uint64, 8)
		targetByAddr = make(map[string]wsSubTarget, 8)
		curSubSlot   = subscribedSlot
	)

	writeJSON := func(wCtx context.Context, payload any) error {
		rawReq, mErr := json.Marshal(payload)
		if mErr != nil {
			return mErr
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := conn.Write(wCtx, websocket.MessageText, rawReq); err != nil {
			return err
		}
		e.traffic.message(false, len(rawReq))
		return nil
	}

	subscribeTarget := func(wCtx context.Context, target wsSubTarget) error {
		subMu.Lock()
		nextReqID++
		reqID := nextReqID
		pendingSubs[reqID] = target
		targetByAddr[target.addr] = target
		subMu.Unlock()
		req := map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"method":  "accountSubscribe",
			"params": []any{
				target.addr,
				map[string]any{"encoding": "base64", "commitment": "confirmed"},
			},
		}
		cCtx, cCancel := context.WithTimeout(wCtx, 5*time.Second)
		wErr := writeJSON(cCtx, req)
		cCancel()
		if wErr != nil {
			subMu.Lock()
			delete(pendingSubs, reqID)
			subMu.Unlock()
		}
		return wErr
	}

	unsubscribeAddr := func(wCtx context.Context, addr string) error {
		subMu.Lock()
		subID, hasID := subIDByAddr[addr]
		delete(targetByAddr, addr)
		delete(subIDByAddr, addr)
		if hasID {
			delete(activeByID, subID)
		}
		nextReqID++
		reqID := nextReqID
		subMu.Unlock()
		if !hasID {
			return nil
		}
		req := map[string]any{
			"jsonrpc": "2.0",
			"id":      reqID,
			"method":  "accountUnsubscribe",
			"params":  []any{subID},
		}
		cCtx, cCancel := context.WithTimeout(wCtx, 5*time.Second)
		wErr := writeJSON(cCtx, req)
		cCancel()
		return wErr
	}

	reconcileSlot := func(wCtx context.Context, newSlot uint64) error {
		desired, resolvedSlot := e.wsSubscribeTargets(wCtx, c)
		if len(desired) == 0 || resolvedSlot == 0 {
			return nil
		}
		desiredByAddr := make(map[string]wsSubTarget, len(desired))
		for _, t := range desired {
			desiredByAddr[t.addr] = t
		}
		var toUnsub []string
		var toSub []wsSubTarget
		subMu.Lock()
		for addr := range targetByAddr {
			if next, keep := desiredByAddr[addr]; keep {
				// Promote Round(oldSlot) -> LiveRace(newSlot-1) in place without unsubscribing.
				targetByAddr[addr] = next
				if sid, ok := subIDByAddr[addr]; ok {
					activeByID[sid] = next
				}
			} else {
				toUnsub = append(toUnsub, addr)
			}
		}
		for _, t := range desired {
			if _, exists := targetByAddr[t.addr]; !exists {
				toSub = append(toSub, t)
			}
		}
		curSubSlot = resolvedSlot
		subMu.Unlock()

		for _, addr := range toUnsub {
			if uErr := unsubscribeAddr(wCtx, addr); uErr != nil {
				return uErr
			}
		}
		for _, t := range toSub {
			if sErr := subscribeTarget(wCtx, t); sErr != nil {
				return sErr
			}
		}
		// Refresh boundary metadata (EndsAt, Shards, Treasury, SupplyAtoms, settled-round sync) once on rollover.
		e.invalidateGlobalRPCCache(c)
		return nil
	}

	for _, t := range initialTargets {
		if wErr := subscribeTarget(ctx, t); wErr != nil {
			return wErr
		}
	}
	// Dial and ping success are insufficient. Require the provider to
	// acknowledge every initial subscription before extending cache TTLs.
	sessionCtx, sessionCancel := context.WithCancel(ctx)
	ackTimer := time.AfterFunc(10*time.Second, sessionCancel)
	defer ackTimer.Stop()
	ready := false
	pingErrCh := make(chan error, 1)
	pingDone := make(chan struct{})
	defer func() { sessionCancel(); <-pingDone }()
	go func() {
		defer close(pingDone)
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case <-t.C:
				writeMu.Lock()
				pCtx, pCancel := context.WithTimeout(sessionCtx, 5*time.Second)
				pErr := conn.Ping(pCtx)
				pCancel()
				writeMu.Unlock()
				if pErr != nil {
					select {
					case pingErrCh <- pErr:
					default:
					}
					sessionCancel()
					return
				}
				subMu.Lock()
				prevSlot := curSubSlot
				pending := len(pendingSubs)
				subMu.Unlock()
				if pending > 0 {
					sessionCancel()
					return
				}
				e.markWSHealthy(c, 90*time.Second)
				if curSlot := e.wsCurrentDerivedSlot(sessionCtx, c); curSlot > 0 && curSlot != prevSlot {
					if rErr := reconcileSlot(sessionCtx, curSlot); rErr != nil {
						select {
						case pingErrCh <- rErr:
						default:
						}
						sessionCancel()
						return
					}
				}
			}
		}
	}()

	for {
		select {
		case pErr := <-pingErrCh:
			return pErr
		default:
		}
		_, msg, rErr := conn.Read(sessionCtx)
		if rErr != nil {
			select {
			case pErr := <-pingErrCh:
				return pErr
			default:
			}
			return rErr
		}
		e.traffic.message(true, len(msg))
		var frame wsAccountNotification
		if json.Unmarshal(msg, &frame) != nil {
			continue
		}
		// Record JSON-RPC accountSubscribe acknowledgement (id -> subscription ID).
		if frame.Method == "" && frame.ID > 0 {
			subMu.Lock()
			target, pending := pendingSubs[frame.ID]
			if !pending {
				subMu.Unlock()
				continue
			}
			var subID uint64
			if json.Unmarshal(frame.Result, &subID) != nil || subID == 0 {
				subMu.Unlock()
				return errors.New("Solana account subscription rejected")
			}
			delete(pendingSubs, frame.ID)
			if latest, wanted := targetByAddr[target.addr]; wanted {
				activeByID[subID] = latest
				subIDByAddr[target.addr] = subID
			}
			allReady := len(pendingSubs) == 0 && len(activeByID) == len(targetByAddr)
			subMu.Unlock()
			if allReady && !ready {
				if !ackTimer.Stop() || sessionCtx.Err() != nil {
					return errors.New("Solana subscription timeout")
				}
				ready = true
				e.markWSHealthy(c, 90*time.Second)
				onReady()
			}
			continue
		}
		if frame.Method == "accountNotification" {
			var (
				target    wsSubTarget
				hasTarget bool
			)
			if frame.Params.Subscription > 0 {
				subMu.Lock()
				target, hasTarget = activeByID[frame.Params.Subscription]
				subMu.Unlock()
			}
			if !hasTarget {
				continue
			}
			if ready {
				e.markWSHealthy(c, 90*time.Second)
			}
			patched := e.applyWSAccountNotification(
				sessionCtx,
				c,
				target,
				frame.Params.Result.Context.Slot,
				frame.Params.Result.Value.Owner,
				frame.Params.Result.Value.Data,
			)
			if !patched {
				e.scheduleWSInvalidation(c)
			}
		}
	}
}
