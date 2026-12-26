package custody

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	balanceCacheTTL         = 20 * time.Second
	historyCacheTTL         = 60 * time.Second
	blockhashCacheTTL       = 4 * time.Second
	altCacheTTL             = 5 * time.Minute
	rentExemptionCacheTTL   = 5 * time.Minute
	solPriceCacheTTL        = 5 * time.Minute
	maxTxBySigCacheEntries  = 1000
	maxRentCacheEntries     = 64
	maxDASConcurrencyPerURL = 2
	maxRetryAfterWait       = 15 * time.Second
)

// RPCUsageFunc is invoked whenever a real upstream Solana JSON-RPC call is issued.
// host is sanitized to scheme://host (never includes query params or API keys).
type RPCUsageFunc func(host, method string, credits int64)

// RPCQuotaCheckFunc optionally gates upstream RPC calls when a service quota is tripped.
type RPCQuotaCheckFunc func(host, method string) error

// rpcRateLimitError distinguishes HTTP 429 / JSON-RPC rate-limit errors so callers
// do not amplify a rate-limited primary host with redundant fallback methods on the same host.
type rpcRateLimitError struct {
	Host       string
	StatusCode int
	RetryAfter time.Duration
	Detail     string
}

func (e *rpcRateLimitError) Error() string {
	if e.Detail != "" {
		return e.Detail
	}
	return fmt.Sprintf("RPC HTTP %d", e.StatusCode)
}

func isRateLimitError(err error) bool {
	var rl *rpcRateLimitError
	return errors.As(err, &rl)
}

// DirectMiningUsage uses the same provider classification as the signer.
func DirectMiningUsage(rawURL string, credits int64, retry bool) MiningRPCUsage {
	u := MiningRPCUsage{Credits: credits, Attempts: 1, BreakdownKnown: true}
	if isHeliusRPCHost(rawURL) {
		u.HeliusCredits, u.HeliusAttempts = credits, 1
	}
	if retry {
		u.Retries = 1
	}
	return u
}

// ClassifyHeliusCredits estimates the methods used by Fased. Standard and
// historical RPCs (including signature history) cost one credit per request.
// https://www.helius.dev/docs/billing/credits
func ClassifyHeliusCredits(method string, _ any) int64 {
	switch method {
	case "getAssetsByOwner", "getProgramAccounts":
		return 10
	default:
		return 1
	}
}

func sanitizedRPCHostOnly(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "rpc"
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func rpcURLHashKey(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:8])
}

// callFlight is a zero-dependency generic singleflight coalescer.
type callFlight[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

type flightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

func (g *callFlight[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*flightCall[T])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-c.done
		return c.val, c.err
	}
	c := &flightCall[T]{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		close(c.done)
	}()

	c.val, c.err = fn()
	return c.val, c.err
}

type cachedBalanceEntry struct {
	val       BalanceResult
	expiresAt time.Time
}

type cachedHistoryEntry struct {
	records   []OnchainTxRecord
	newestSig string
	limit     int
	expiresAt time.Time
}

type cachedBlockhashEntry struct {
	blockhash            [32]byte
	lastValidBlockHeight uint64
	expiresAt            time.Time
}

type cachedALTEntry struct {
	addrs     []string
	expiresAt time.Time
}

type cachedRentEntry struct {
	lamports  uint64
	expiresAt time.Time
}

// rpcRuntime holds per-Service RPC caches, DAS concurrency semaphores, 429 cooldowns,
// and usage/quota hooks so parallel tests never share mutable package globals.
type rpcRuntime struct {
	onUsage    RPCUsageFunc
	checkQuota RPCQuotaCheckFunc

	mu             sync.Mutex
	cacheGen       uint64
	hostCooldown   map[string]time.Time
	dasSem         map[string]chan struct{}
	balanceCache   map[string]cachedBalanceEntry
	historyCache   map[string]cachedHistoryEntry
	txBySig        map[string]OnchainTxRecord
	txBySigOrder   []string
	loadCachedTx   func(ownerPubkey, sig string) (OnchainTxRecord, bool)
	saveCachedTx   func(ownerPubkey string, rec OnchainTxRecord)
	blockhashCache map[string]cachedBlockhashEntry
	altCache       map[string]cachedALTEntry
	rentCache      map[string]cachedRentEntry
	solPriceUSD    float64
	solPriceAt     time.Time

	balanceFlight   callFlight[BalanceResult]
	historyFlight   callFlight[[]OnchainTxRecord]
	blockhashFlight callFlight[cachedBlockhashEntry]
	rentFlight      callFlight[uint64]
}

func newRPCRuntime(onUsage RPCUsageFunc, checkQuota RPCQuotaCheckFunc) *rpcRuntime {
	return &rpcRuntime{
		onUsage:        onUsage,
		checkQuota:     checkQuota,
		hostCooldown:   make(map[string]time.Time),
		dasSem:         make(map[string]chan struct{}),
		balanceCache:   make(map[string]cachedBalanceEntry),
		historyCache:   make(map[string]cachedHistoryEntry),
		txBySig:        make(map[string]OnchainTxRecord),
		blockhashCache: make(map[string]cachedBlockhashEntry),
		altCache:       make(map[string]cachedALTEntry),
		rentCache:      make(map[string]cachedRentEntry),
	}
}

// MiningRPCUsage separates the local all-provider quota from Helius estimates.
// Only counters cross the signer socket, never provider credentials.
type MiningRPCUsage struct {
	Credits, HeliusCredits, Attempts int64
	HeliusAttempts, Retries          int64
	BreakdownKnown                   bool
}

// MiningRPCBudget keeps method weights independent of request rate. Zero is uncapped.
type MiningRPCBudget struct{ Credits, Attempts int64 }

// MiningRPCGate reserves a signer budget or charges an individual direct call.
type MiningRPCGate func(host string, cost int64) (limit MiningRPCBudget, finish func(MiningRPCUsage), err error)
type miningRPCKey struct{}

func WithMiningRPC(ctx context.Context, gate MiningRPCGate) context.Context {
	if gate == nil {
		return ctx
	}
	return context.WithValue(ctx, miningRPCKey{}, gate)
}
func miningGate(ctx context.Context) MiningRPCGate {
	gate, _ := ctx.Value(miningRPCKey{}).(MiningRPCGate)
	return gate
}

type rpcCtxKey struct{}

type rpcMeterScope struct {
	limit          int64
	attemptLimit   int64
	rt             *rpcRuntime
	credits        atomic.Int64
	helius         atomic.Int64
	attempts       atomic.Int64
	heliusAttempts atomic.Int64
	retries        atomic.Int64
}

func withRPCRuntime(ctx context.Context, rt *rpcRuntime) (context.Context, *rpcMeterScope) {
	if existing, ok := ctx.Value(rpcCtxKey{}).(*rpcMeterScope); ok && existing != nil && existing.rt == rt {
		return ctx, existing
	}
	scope := &rpcMeterScope{rt: rt}
	return context.WithValue(ctx, rpcCtxKey{}, scope), scope
}

func rpcScopeFromContext(ctx context.Context) *rpcMeterScope {
	if ctx == nil {
		return nil
	}
	if sc, ok := ctx.Value(rpcCtxKey{}).(*rpcMeterScope); ok {
		return sc
	}
	return nil
}

func (rt *rpcRuntime) checkHostCooldown(host string) (time.Duration, bool) {
	if rt == nil || host == "" {
		return 0, false
	}
	rt.mu.Lock()
	until := rt.hostCooldown[host]
	rt.mu.Unlock()
	if rem := time.Until(until); rem > 0 {
		return rem, true
	}
	return 0, false
}

func (rt *rpcRuntime) tripHostCooldown(host string, wait time.Duration) {
	if rt == nil || host == "" || wait <= 0 {
		return
	}
	if wait > maxRetryAfterWait {
		wait = maxRetryAfterWait
	}
	until := time.Now().Add(wait)
	rt.mu.Lock()
	if until.After(rt.hostCooldown[host]) {
		rt.hostCooldown[host] = until
	}
	rt.mu.Unlock()
}

func (rt *rpcRuntime) acquireDAS(ctx context.Context, host string) (func(), error) {
	if rt == nil || host == "" {
		return func() {}, nil
	}
	rt.mu.Lock()
	sem := rt.dasSem[host]
	if sem == nil {
		sem = make(chan struct{}, maxDASConcurrencyPerURL)
		rt.dasSem[host] = sem
	}
	rt.mu.Unlock()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (rt *rpcRuntime) gen() uint64 {
	if rt == nil {
		return 0
	}
	rt.mu.Lock()
	g := rt.cacheGen
	rt.mu.Unlock()
	return g
}

func (rt *rpcRuntime) invalidateWallet(walletID string) {
	if rt == nil || walletID == "" {
		return
	}
	rt.mu.Lock()
	rt.cacheGen++
	delete(rt.balanceCache, walletID)
	// Expire history freshness while preserving immutable txBySig cache.
	if hc, ok := rt.historyCache[walletID]; ok {
		hc.expiresAt = time.Time{}
		rt.historyCache[walletID] = hc
	}
	rt.mu.Unlock()
}

func (rt *rpcRuntime) purgeWallet(walletID string) {
	if rt == nil || walletID == "" {
		return
	}
	rt.mu.Lock()
	rt.cacheGen++
	delete(rt.balanceCache, walletID)
	delete(rt.historyCache, walletID)
	rt.mu.Unlock()
}

func (rt *rpcRuntime) clearAll() {
	if rt == nil {
		return
	}
	rt.mu.Lock()
	rt.cacheGen++
	clear(rt.balanceCache)
	clear(rt.historyCache)
	clear(rt.txBySig)
	clear(rt.rentCache)
	rt.txBySigOrder = nil
	rt.mu.Unlock()
}

func (rt *rpcRuntime) getOrFetchRentExemption(ctx context.Context, rpcURL string, dataLen uint64, fetch func(context.Context) (uint64, error)) (uint64, error) {
	if fetch == nil {
		return 0, errors.New("rent exemption fetch callback required")
	}
	if rt == nil {
		val, err := fetch(ctx)
		if err == nil && val == 0 {
			return 0, errors.New("invalid zero rent exemption lamports")
		}
		return val, err
	}
	key := fmt.Sprintf("%s|%d", rpcURLHashKey(rpcURL), dataLen)
	now := time.Now()
	rt.mu.Lock()
	if hit, ok := rt.rentCache[key]; ok && hit.lamports > 0 && now.Before(hit.expiresAt) {
		rt.mu.Unlock()
		return hit.lamports, nil
	}
	gen := rt.cacheGen
	rt.mu.Unlock()

	return rt.rentFlight.Do(fmt.Sprintf("%s:%d", key, gen), func() (uint64, error) {
		val, err := fetch(ctx)
		if err != nil {
			return 0, err
		}
		if val == 0 {
			return 0, errors.New("invalid zero rent exemption lamports")
		}
		rt.mu.Lock()
		if rt.cacheGen == gen {
			if len(rt.rentCache) >= maxRentCacheEntries {
				clear(rt.rentCache)
			}
			rt.rentCache[key] = cachedRentEntry{
				lamports:  val,
				expiresAt: time.Now().Add(rentExemptionCacheTTL),
			}
		}
		rt.mu.Unlock()
		return val, nil
	})
}

func txCacheKey(ownerPubkey, sig string) string {
	return strings.TrimSpace(ownerPubkey) + "|" + strings.TrimSpace(sig)
}

func (rt *rpcRuntime) insertCachedTxLocked(key string, rec OnchainTxRecord) {
	if _, exists := rt.txBySig[key]; !exists {
		if len(rt.txBySigOrder) >= maxTxBySigCacheEntries {
			evict := rt.txBySigOrder[0]
			rt.txBySigOrder = rt.txBySigOrder[1:]
			delete(rt.txBySig, evict)
		}
		rt.txBySigOrder = append(rt.txBySigOrder, key)
	}
	rt.txBySig[key] = rec
}

func (rt *rpcRuntime) getCachedTx(ownerPubkey, sig string) (OnchainTxRecord, bool) {
	if rt == nil || strings.TrimSpace(ownerPubkey) == "" || strings.TrimSpace(sig) == "" {
		return OnchainTxRecord{}, false
	}
	key := txCacheKey(ownerPubkey, sig)
	rt.mu.Lock()
	rec, ok := rt.txBySig[key]
	loadFn := rt.loadCachedTx
	rt.mu.Unlock()
	if ok {
		return rec, true
	}
	if loadFn != nil {
		if rec, ok := loadFn(strings.TrimSpace(ownerPubkey), strings.TrimSpace(sig)); ok {
			rt.mu.Lock()
			rt.insertCachedTxLocked(key, rec)
			rt.mu.Unlock()
			return rec, true
		}
	}
	return OnchainTxRecord{}, false
}

func (rt *rpcRuntime) putCachedTx(ownerPubkey string, rec OnchainTxRecord) {
	if rt == nil || strings.TrimSpace(ownerPubkey) == "" || strings.TrimSpace(rec.Signature) == "" || (rec.Status != "confirmed" && rec.Status != "failed") {
		return
	}
	owner := strings.TrimSpace(ownerPubkey)
	key := txCacheKey(owner, rec.Signature)
	rt.mu.Lock()
	rt.insertCachedTxLocked(key, rec)
	saveFn := rt.saveCachedTx
	rt.mu.Unlock()
	if saveFn != nil {
		saveFn(owner, rec)
	}
}

func (rt *rpcRuntime) getCachedALT(key string) ([]string, bool) {
	if rt == nil || key == "" {
		return nil, false
	}
	rt.mu.Lock()
	hit, ok := rt.altCache[key]
	rt.mu.Unlock()
	if !ok || time.Now().After(hit.expiresAt) {
		return nil, false
	}
	return hit.addrs, true
}

func (rt *rpcRuntime) putCachedALT(key string, addrs []string) {
	if rt == nil || key == "" {
		return
	}
	cp := make([]string, len(addrs))
	copy(cp, addrs)
	rt.mu.Lock()
	if len(rt.altCache) > 256 {
		clear(rt.altCache)
	}
	rt.altCache[key] = cachedALTEntry{addrs: cp, expiresAt: time.Now().Add(altCacheTTL)}
	rt.mu.Unlock()
}

func (rt *rpcRuntime) recordSOLPrice(price float64, now time.Time) {
	if rt == nil || price <= 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	rt.mu.Lock()
	rt.solPriceUSD = price
	rt.solPriceAt = now
	rt.mu.Unlock()
}

func (rt *rpcRuntime) cachedSOLPrice(now time.Time) float64 {
	if rt == nil {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	rt.mu.Lock()
	px := rt.solPriceUSD
	at := rt.solPriceAt
	rt.mu.Unlock()
	if px <= 0 || at.IsZero() || now.Before(at) || now.Sub(at) >= solPriceCacheTTL {
		return 0
	}
	return px
}

func recordRPCUsageFromContext(ctx context.Context, rpcURL, method string, params any) error {
	sc := rpcScopeFromContext(ctx)
	if sc == nil {
		return nil
	}
	credits := ClassifyHeliusCredits(method, params)
	if gate := miningGate(ctx); gate != nil {
		if _, _, err := gate(sanitizedRPCHostOnly(rpcURL), credits); err != nil {
			return err
		}
	}
	if n := sc.attempts.Add(1); sc.attemptLimit > 0 && n > sc.attemptLimit {
		sc.attempts.Add(-1)
		return errors.New("mining RPC request limit reached")
	}
	for {
		used := sc.credits.Load()
		if sc.limit > 0 && credits > sc.limit-used {
			sc.attempts.Add(-1)
			return errors.New("mining RPC credit limit reached")
		}
		if sc.credits.CompareAndSwap(used, used+credits) {
			break
		}
	}
	host := sanitizedRPCHostOnly(rpcURL)
	if isHeliusRPCHost(rpcURL) {
		sc.helius.Add(credits)
		sc.heliusAttempts.Add(1)
	}
	if miningGate(ctx) == nil && sc.rt != nil && sc.rt.onUsage != nil {
		sc.rt.onUsage(host, method, credits)
	}
	return nil
}
