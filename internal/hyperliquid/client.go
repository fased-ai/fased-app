package hyperliquid

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const maxResponseBytes = 4 * 1024 * 1024

// ControlledTransport is a Go-test-only HTTP RoundTripper for isolated Hyperliquid
// simulation. Ordinary production clients always use NewClient.
type ControlledTransport interface {
	http.RoundTripper
	ControlledFixture() bool
}

const (
	defaultMarketsFreshTTL  = 5 * time.Minute
	defaultMarketsStaleTTL  = 15 * time.Minute
	minForceRefreshAge      = 10 * time.Second
	hip3MaxConcurrency      = 4
	maxTrackedHip3Dexs      = 16
	perpDexsCacheTTL        = 10 * time.Minute
	accountStateCacheTTL    = 2 * time.Second
	accountStateHip3Timeout = 4 * time.Second
)

// canonicalHip3DexPriority lists active curated HIP-3 builder DEX names checked first
// whenever perpDexs returns > maxTrackedHip3Dexs entries (e.g., Hyperliquid Testnet's
// 295 permissionless test DEXes). Original L1 dexIndex values are always preserved.
var canonicalHip3DexPriority = []string{
	"xyz", "flx", "vntl", "hyna", "km", "abcd", "cash", "para", "mkts", "io",
}

type hip3DexItem struct {
	index uint32
	name  string
}

type accountStateCall struct {
	done  chan struct{}
	state AccountState
	err   error
}

type accountStateCacheEntry struct {
	state    AccountState
	cachedAt time.Time
}

// ExtraAgent represents an authorized Hyperliquid L1 API agent entry returned by POST /info {"type":"extraAgents"}.
type ExtraAgent struct {
	Name       string `json:"name"`
	Address    string `json:"address"`
	ValidUntil int64  `json:"validUntil"`
}

type marketRefreshCall struct {
	done chan struct{}
	snap MarketSnapshot
	err  error
}

// Client is a bounded Hyperliquid Exchange & Info REST adapter.
type Client struct {
	network        string
	origin         string
	http           *http.Client
	controlled     bool
	testnetOnly    bool
	mainnetCapped  bool
	custodyMainnet bool

	cacheMu    sync.RWMutex
	cachedSnap MarketSnapshot
	hasCache   bool
	cachedAt   time.Time
	freshTTL   time.Duration
	staleTTL   time.Duration
	swrRunning bool
	nowFn      func() time.Time

	sfMu   sync.Mutex
	sfCall *marketRefreshCall

	perpDexsMu       sync.Mutex
	perpDexsCached   []hip3DexItem
	perpDexsCachedAt time.Time

	acctMu       sync.Mutex
	acctInFlight map[string]*accountStateCall
	acctCache    map[string]accountStateCacheEntry

	wsPost *wsPostTransport

	wsPostCount       atomic.Int64
	restFallbackCount atomic.Int64
	lastTransportCode atomic.Int32 // 0=none, 1=ws, 2=rest
	lastLatencyMs     atomic.Int64
}

// TransportStats reports live Hyperliquid exchange fast-lane (WS post vs REST fallback) telemetry.
type TransportStats struct {
	Enabled       bool   `json:"enabled"`
	Connected     bool   `json:"connected"`
	LastTransport string `json:"lastTransport,omitempty"` // "ws" | "rest"
	LastLatencyMs int64  `json:"lastLatencyMs,omitempty"`
	WSRequests    int64  `json:"wsRequests,omitempty"`
	RESTFallbacks int64  `json:"restFallbacks,omitempty"`
}

// TransportStats returns a lock-free snapshot of WS post fast-lane vs REST fallback telemetry.
func (c *Client) TransportStats() TransportStats {
	if c == nil {
		return TransportStats{}
	}
	lastTx := ""
	switch c.lastTransportCode.Load() {
	case 1:
		lastTx = "ws"
	case 2:
		lastTx = "rest"
	}
	return TransportStats{
		Enabled:       c.wsPost != nil,
		Connected:     c.wsPost != nil && c.wsPost.Connected(),
		LastTransport: lastTx,
		LastLatencyMs: c.lastLatencyMs.Load(),
		WSRequests:    c.wsPostCount.Load(),
		RESTFallbacks: c.restFallbackCount.Load(),
	}
}

// ValidateOrigin requires an exact match to the pinned Hyperliquid mainnet or testnet origin.
func ValidateOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("invalid Hyperliquid API origin")
	}
	canon := "https://" + u.Host
	if canon != MainnetAPIOrigin && canon != TestnetAPIOrigin {
		return "", errors.New("untrusted Hyperliquid API origin")
	}
	return canon, nil
}

func originForNetwork(network string) (string, error) {
	switch network {
	case "mainnet":
		return MainnetAPIOrigin, nil
	case "testnet":
		return TestnetAPIOrigin, nil
	default:
		return "", errors.New("Hyperliquid network must be mainnet or testnet")
	}
}

// NewClient constructs a strict SSRF-safe read/preview client pinned to official
// Hyperliquid origins with TLS 1.3 and redirects disabled.
func NewClient(network string) (*Client, error) {
	origin, err := originForNetwork(network)
	if err != nil {
		return nil, err
	}
	t := netguard.NewSafeTransport(netguard.Options{
		DialTimeout:           2 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       60 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion:       tls.VersionTLS13,
			CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384},
		},
	})
	return &Client{
		network: network,
		origin:  origin,
		http: &http.Client{
			Transport:     t,
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Hyperliquid redirects denied") },
		},
		controlled: false,
	}, nil
}

// CloseIdleConnections releases idle HTTP and persistent WS post connections.
func (c *Client) CloseIdleConnections() {
	if c == nil {
		return
	}
	if c.wsPost != nil {
		c.wsPost.Close()
	}
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
}

// Close tears down any active WS post transport and idle HTTP connections cleanly.
func (c *Client) Close() {
	c.CloseIdleConnections()
}

// NewTestnetExecutionClient constructs an opt-in owner-authorized Hyperliquid
// Testnet execution client pinned strictly to TestnetAPIOrigin. Mainnet intents
// remain fail-closed with ErrExecutionDisabled.
func NewTestnetExecutionClient() (*Client, error) {
	c, err := NewClient("testnet")
	if err != nil {
		return nil, err
	}
	c.controlled = true
	c.testnetOnly = true
	c.wsPost = newWSPostTransport("testnet")
	return c, nil
}

// NewMainnetCappedExecutionClient constructs an opt-in owner-confirmed Hyperliquid
// Mainnet execution client pinned strictly to MainnetAPIOrigin under mainnet-capped ceilings.
func NewMainnetCappedExecutionClient() (*Client, error) {
	c, err := NewClient("mainnet")
	if err != nil {
		return nil, err
	}
	c.controlled = true
	c.mainnetCapped = true
	c.wsPost = newWSPostTransport("mainnet")
	return c, nil
}

// NewCustodyMainnetExecutionClient constructs a Custody V2 owner-authorized Hyperliquid
// Mainnet execution client pinned strictly to MainnetAPIOrigin.
func NewCustodyMainnetExecutionClient() (*Client, error) {
	c, err := NewClient("mainnet")
	if err != nil {
		return nil, err
	}
	c.controlled = true
	c.custodyMainnet = true
	c.wsPost = newWSPostTransport("mainnet")
	return c, nil
}

// NewControlledClient attaches an isolated test transport for controlled Hyperliquid verification.
func NewControlledClient(network string, rt ControlledTransport) (*Client, error) {
	if rt == nil || !rt.ControlledFixture() {
		return nil, errors.New("controlled Hyperliquid transport required")
	}
	origin, err := originForNetwork(network)
	if err != nil {
		return nil, err
	}
	return &Client{
		network: network,
		origin:  origin,
		http: &http.Client{
			Transport:     rt,
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Hyperliquid redirects denied") },
		},
		controlled: true,
	}, nil
}

// NewControlledCustodyMainnetClient exercises custody execution with a fixture transport.
func NewControlledCustodyMainnetClient(rt ControlledTransport) (*Client, error) {
	c, err := NewControlledClient("mainnet", rt)
	if err != nil {
		return nil, err
	}
	c.custodyMainnet = true
	return c, nil
}

func (c *Client) CustodyMainnet() bool { return c != nil && c.custodyMainnet }

func (c *Client) Network() string { return c.network }
func (c *Client) Origin() string  { return c.origin }
func (c *Client) Controlled() bool {
	return c != nil && c.controlled
}
func (c *Client) MainnetCapped() bool {
	return c != nil && c.mainnetCapped
}

// postExchange sends a signed /exchange action via persistent WebSocket post when available,
// falling back to REST only before the WebSocket write starts.
func (c *Client) postExchange(ctx context.Context, reqBody any) ([]byte, error) {
	start := time.Now()
	if c != nil && c.wsPost != nil {
		raw, attempted, err := c.wsPost.PostAction(ctx, reqBody)
		if err == nil {
			c.wsPostCount.Add(1)
			c.lastTransportCode.Store(1)
			c.lastLatencyMs.Store(time.Since(start).Milliseconds())
			return raw, nil
		}
		if attempted || ctx.Err() != nil {
			c.wsPostCount.Add(1)
			c.lastTransportCode.Store(1)
			c.lastLatencyMs.Store(time.Since(start).Milliseconds())
			return nil, err
		}
		c.restFallbackCount.Add(1)
	}
	restStart := time.Now()
	raw, err := c.postJSON(ctx, "/exchange", reqBody)
	if c != nil {
		c.lastTransportCode.Store(2)
		c.lastLatencyMs.Store(time.Since(restStart).Milliseconds())
	}
	return raw, err
}

func (c *Client) postJSON(ctx context.Context, path string, reqBody any) ([]byte, error) {
	if c == nil || c.http == nil {
		return nil, errors.New("Hyperliquid client unavailable")
	}
	if path != "/info" && path != "/exchange" {
		return nil, errors.New("unsupported Hyperliquid API path")
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("Hyperliquid transport unavailable")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, errors.New("Hyperliquid transport read failed")
	}
	if len(raw) > maxResponseBytes {
		return nil, errors.New("Hyperliquid oversized response")
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, errors.New("Hyperliquid rate limited (HTTP 429); retry shortly")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Hyperliquid rejected request (HTTP %d)", resp.StatusCode)
	}
	return raw, nil
}

// FetchMarkets calls POST /info {"type":"metaAndAssetCtxs"} and normalizes perpetual metadata.
func (c *Client) FetchMarkets(ctx context.Context) (MarketSnapshot, error) {
	raw, err := c.postJSON(ctx, "/info", map[string]any{"type": "metaAndAssetCtxs"})
	if err != nil {
		return MarketSnapshot{}, err
	}
	markets, err := parsePerpMarketsResponse(raw, "", 0)
	if err != nil {
		return MarketSnapshot{}, err
	}
	if len(markets) == 0 {
		return MarketSnapshot{}, errors.New("no active Hyperliquid markets returned")
	}
	return MarketSnapshot{
		Network: c.network,
		Markets: markets,
	}, nil
}

func selectTrackedHip3Dexs(all []hip3DexItem, isTestnet bool) []hip3DexItem {
	if len(all) <= maxTrackedHip3Dexs {
		out := make([]hip3DexItem, len(all))
		copy(out, all)
		return out
	}
	byLower := make(map[string]hip3DexItem, len(all))
	for _, item := range all {
		k := strings.ToLower(strings.TrimSpace(item.name))
		if k != "" {
			if _, exists := byLower[k]; !exists {
				byLower[k] = item
			}
		}
	}
	out := make([]hip3DexItem, 0, maxTrackedHip3Dexs)
	picked := make(map[string]struct{}, maxTrackedHip3Dexs)
	for _, pref := range canonicalHip3DexPriority {
		if item, ok := byLower[pref]; ok {
			out = append(out, item)
			picked[pref] = struct{}{}
		}
	}
	if isTestnet {
		// Hyperliquid Testnet hosts 250+ permissionless junk DEXes; stick to canonical
		// builder DEXes (e.g. xyz) when present, or a tiny bounded fallback.
		if len(out) > 0 {
			return out
		}
		if len(all) > 4 {
			return append([]hip3DexItem(nil), all[:4]...)
		}
		return append([]hip3DexItem(nil), all...)
	}
	for _, item := range all {
		if len(out) >= maxTrackedHip3Dexs {
			break
		}
		k := strings.ToLower(strings.TrimSpace(item.name))
		if _, ok := picked[k]; ok {
			continue
		}
		picked[k] = struct{}{}
		out = append(out, item)
	}
	return out
}

func (c *Client) fetchTrackedHip3Dexs(ctx context.Context) ([]hip3DexItem, error) {
	now := c.now()
	c.perpDexsMu.Lock()
	if !c.perpDexsCachedAt.IsZero() && now.Sub(c.perpDexsCachedAt) < perpDexsCacheTTL {
		out := make([]hip3DexItem, len(c.perpDexsCached))
		copy(out, c.perpDexsCached)
		c.perpDexsMu.Unlock()
		return out, nil
	}
	c.perpDexsMu.Unlock()

	rawDexs, err := c.postJSON(ctx, "/info", map[string]any{"type": "perpDexs"})
	if err != nil {
		return nil, err
	}
	var rawList []json.RawMessage
	if err := json.Unmarshal(rawDexs, &rawList); err != nil {
		return nil, err
	}
	var all []hip3DexItem
	for i, rawEntry := range rawList {
		trimmed := strings.TrimSpace(string(rawEntry))
		if trimmed == "" || trimmed == "null" || i == 0 {
			continue
		}
		var entry struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawEntry, &entry); err != nil {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name != "" {
			all = append(all, hip3DexItem{index: uint32(i), name: name})
		}
	}
	tracked := selectTrackedHip3Dexs(all, strings.EqualFold(c.network, "testnet") || strings.Contains(strings.ToLower(c.origin), "testnet"))
	c.perpDexsMu.Lock()
	c.perpDexsCached = make([]hip3DexItem, len(tracked))
	copy(c.perpDexsCached, tracked)
	c.perpDexsCachedAt = c.now()
	c.perpDexsMu.Unlock()
	return tracked, nil
}

// FetchHip3Markets calls POST /info {"type":"perpDexs"} and fetches active builder-deployed HIP-3 perp DEX markets.
func (c *Client) FetchHip3Markets(ctx context.Context) ([]MarketMeta, error) {
	dexs, err := c.fetchTrackedHip3Dexs(ctx)
	if err != nil {
		return nil, err
	}
	if len(dexs) == 0 {
		return nil, nil
	}
	results := make([][]MarketMeta, len(dexs))
	sem := make(chan struct{}, hip3MaxConcurrency)
	var wg sync.WaitGroup
	for idx, d := range dexs {
		wg.Add(1)
		go func(pos int, item hip3DexItem) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			raw, dErr := c.postJSON(ctx, "/info", map[string]any{"type": "metaAndAssetCtxs", "dex": item.name})
			if dErr != nil {
				return
			}
			parsed, pErr := parsePerpMarketsResponse(raw, item.name, item.index)
			if pErr == nil && len(parsed) > 0 {
				results[pos] = parsed
			}
		}(idx, d)
	}
	wg.Wait()
	var out []MarketMeta
	for _, batch := range results {
		if len(batch) > 0 {
			out = append(out, batch...)
		}
	}
	return out, nil
}

func parsePerpMarketsResponse(raw []byte, dex string, dexIndex uint32) ([]MarketMeta, error) {
	var tuple []json.RawMessage
	if err := json.Unmarshal(raw, &tuple); err != nil || len(tuple) != 2 {
		return nil, errors.New("malformed metaAndAssetCtxs response")
	}
	var meta struct {
		Universe []struct {
			Name         string `json:"name"`
			SzDecimals   int    `json:"szDecimals"`
			MaxLeverage  uint32 `json:"maxLeverage"`
			OnlyIsolated bool   `json:"onlyIsolated"`
			IsDelisted   bool   `json:"isDelisted"`
		} `json:"universe"`
	}
	if err := json.Unmarshal(tuple[0], &meta); err != nil || len(meta.Universe) == 0 {
		return nil, errors.New("malformed Hyperliquid universe metadata")
	}
	var ctxs []struct {
		Funding      string `json:"funding"`
		OpenInterest string `json:"openInterest"`
		PrevDayPx    string `json:"prevDayPx"`
		DayNtlVlm    string `json:"dayNtlVlm"`
		OraclePx     string `json:"oraclePx"`
		MarkPx       string `json:"markPx"`
		MidPx        string `json:"midPx"`
	}
	if err := json.Unmarshal(tuple[1], &ctxs); err != nil || len(ctxs) != len(meta.Universe) {
		return nil, errors.New("mismatched Hyperliquid asset contexts")
	}
	isHip3 := dex != "" && dexIndex > 0
	markets := make([]MarketMeta, 0, len(meta.Universe))
	for i, u := range meta.Universe {
		ac := ctxs[i]
		if u.Name == "" || ac.MarkPx == "" || u.IsDelisted {
			continue
		}
		symbol := strings.TrimSpace(u.Name)
		coinID := symbol
		assetIdx := uint32(i)
		if isHip3 {
			if !strings.Contains(symbol, ":") {
				symbol = strings.ToLower(dex) + ":" + symbol
			}
			coinID = symbol
			assetIdx = 100000 + dexIndex*10000 + uint32(i)
		}
		markets = append(markets, MarketMeta{
			AssetIndex:   assetIdx,
			Symbol:       symbol,
			CoinID:       coinID,
			Dex:          strings.ToLower(dex),
			IsHip3:       isHip3,
			SzDecimals:   u.SzDecimals,
			MaxLeverage:  u.MaxLeverage,
			OnlyIsolated: u.OnlyIsolated,
			MarkPrice:    ac.MarkPx,
			OraclePrice:  ac.OraclePx,
			MidPrice:     ac.MidPx,
			PrevDayPrice: ac.PrevDayPx,
			DayNotional:  ac.DayNtlVlm,
			FundingRate:  ac.Funding,
			OpenInterest: ac.OpenInterest,
		})
	}
	return markets, nil
}

// FetchSpotMarkets calls POST /info {"type":"spotMetaAndAssetCtxs"} and normalizes spot market metadata (10000 + spotIndex).
func (c *Client) FetchSpotMarkets(ctx context.Context) ([]MarketMeta, error) {
	raw, err := c.postJSON(ctx, "/info", map[string]any{"type": "spotMetaAndAssetCtxs"})
	if err != nil {
		return nil, err
	}
	var tuple []json.RawMessage
	if err := json.Unmarshal(raw, &tuple); err != nil || len(tuple) != 2 {
		return nil, errors.New("malformed spotMetaAndAssetCtxs response")
	}
	var spotMeta struct {
		Tokens []struct {
			Name       string `json:"name"`
			SzDecimals int    `json:"szDecimals"`
			Index      int    `json:"index"`
		} `json:"tokens"`
		Universe []struct {
			Name   string `json:"name"`
			Tokens []int  `json:"tokens"`
			Index  uint32 `json:"index"`
		} `json:"universe"`
	}
	if err := json.Unmarshal(tuple[0], &spotMeta); err != nil {
		return nil, errors.New("malformed Hyperliquid spot metadata")
	}
	var ctxs []struct {
		PrevDayPx string `json:"prevDayPx"`
		DayNtlVlm string `json:"dayNtlVlm"`
		MarkPx    string `json:"markPx"`
		MidPx     string `json:"midPx"`
	}
	if len(tuple[1]) > 0 {
		_ = json.Unmarshal(tuple[1], &ctxs)
	}
	type tokenInfo struct {
		name       string
		szDecimals int
	}
	tokenByIdx := make(map[int]tokenInfo, len(spotMeta.Tokens))
	for i, tk := range spotMeta.Tokens {
		idx := tk.Index
		if idx == 0 && i > 0 {
			idx = i
		}
		tokenByIdx[idx] = tokenInfo{name: strings.TrimSpace(tk.Name), szDecimals: tk.SzDecimals}
	}
	out := make([]MarketMeta, 0, len(spotMeta.Universe))
	for i, u := range spotMeta.Universe {
		coinID := strings.TrimSpace(u.Name)
		if coinID == "" {
			continue
		}
		var markPx, midPx, prevPx, dayVol string
		if i < len(ctxs) {
			ac := ctxs[i]
			markPx = strings.TrimSpace(ac.MarkPx)
			midPx = strings.TrimSpace(ac.MidPx)
			if markPx == "" {
				markPx = midPx
			}
			prevPx = strings.TrimSpace(ac.PrevDayPx)
			dayVol = strings.TrimSpace(ac.DayNtlVlm)
		}
		if markPx == "" {
			continue
		}
		baseSym := coinID
		quoteSym := "USDC"
		szDec := 2
		if len(u.Tokens) >= 2 {
			if bt, ok := tokenByIdx[u.Tokens[0]]; ok && bt.name != "" {
				baseSym = bt.name
				szDec = bt.szDecimals
			}
			if qt, ok := tokenByIdx[u.Tokens[1]]; ok && qt.name != "" {
				quoteSym = qt.name
			}
		}
		displaySym := coinID
		if !strings.Contains(baseSym, "/") && !strings.HasPrefix(baseSym, "@") && quoteSym != "" {
			displaySym = baseSym + "/" + quoteSym
		}
		spotIdx := u.Index
		if spotIdx == 0 && i > 0 {
			spotIdx = uint32(i)
		}
		out = append(out, MarketMeta{
			AssetIndex:   venuecrypto.HyperliquidSpotAssetIndexOffset + spotIdx,
			Symbol:       displaySym,
			CoinID:       coinID,
			IsSpot:       true,
			SzDecimals:   szDec,
			MaxLeverage:  1,
			MarkPrice:    markPx,
			MidPrice:     midPx,
			PrevDayPrice: prevPx,
			DayNotional:  dayVol,
		})
	}
	return out, nil
}

func (c *Client) now() time.Time {
	if c != nil && c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *Client) cacheTTLs() (time.Duration, time.Duration) {
	fresh := defaultMarketsFreshTTL
	stale := defaultMarketsStaleTTL
	if c != nil {
		c.cacheMu.RLock()
		if c.freshTTL > 0 {
			fresh = c.freshTTL
		}
		if c.staleTTL > 0 {
			stale = c.staleTTL
		}
		c.cacheMu.RUnlock()
	}
	if stale < fresh {
		stale = fresh
	}
	return fresh, stale
}

// SetMarketsCacheTTL overrides fresh and stale-while-revalidate cache lifetimes (primarily for tests).
func (c *Client) SetMarketsCacheTTL(fresh, stale time.Duration) {
	if c == nil {
		return
	}
	c.cacheMu.Lock()
	c.freshTTL = fresh
	c.staleTTL = stale
	c.cacheMu.Unlock()
}

// InvalidateMarketsCache clears the in-memory market catalog snapshot.
func (c *Client) InvalidateMarketsCache() {
	if c == nil {
		return
	}
	c.cacheMu.Lock()
	c.hasCache = false
	c.cachedSnap = MarketSnapshot{}
	c.cachedAt = time.Time{}
	c.cacheMu.Unlock()
}

func cloneMarketSnapshotShallow(snap MarketSnapshot) MarketSnapshot {
	cp := snap
	if len(snap.Markets) > 0 {
		cp.Markets = make([]MarketMeta, len(snap.Markets))
		copy(cp.Markets, snap.Markets)
	}
	return cp
}

func (c *Client) fetchAllMarketsUncached(ctx context.Context) (MarketSnapshot, error) {
	var (
		snap  MarketSnapshot
		err   error
		spots []MarketMeta
		hip3  []MarketMeta
		wg    sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		snap, err = c.FetchMarkets(ctx)
	}()
	go func() {
		defer wg.Done()
		if s, sErr := c.FetchSpotMarkets(ctx); sErr == nil && len(s) > 0 {
			spots = s
		}
	}()
	go func() {
		defer wg.Done()
		if h, hErr := c.FetchHip3Markets(ctx); hErr == nil && len(h) > 0 {
			hip3 = h
		}
	}()
	wg.Wait()
	if err != nil {
		return MarketSnapshot{}, err
	}
	if len(spots) > 0 {
		snap.Markets = append(snap.Markets, spots...)
	}
	if len(hip3) > 0 {
		snap.Markets = append(snap.Markets, hip3...)
	}
	snap.FetchedAt = c.now().UTC().UnixMilli()
	snap.BuildIndex()
	return snap, nil
}

func (c *Client) fetchAllMarketsSingleflight(ctx context.Context) (MarketSnapshot, error) {
	c.sfMu.Lock()
	if call := c.sfCall; call != nil {
		c.sfMu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return MarketSnapshot{}, call.err
			}
			return cloneMarketSnapshotShallow(call.snap), nil
		case <-ctx.Done():
			return MarketSnapshot{}, ctx.Err()
		}
	}
	call := &marketRefreshCall{done: make(chan struct{})}
	c.sfCall = call
	c.sfMu.Unlock()

	// Run the shared upstream fetch with a detached bounded timeout so one cancelled waiter
	// does not abort the refresh for other coalesced callers.
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	snap, err := c.fetchAllMarketsUncached(fetchCtx)
	cancel()

	if err == nil {
		c.cacheMu.Lock()
		c.cachedSnap = snap
		c.hasCache = true
		c.cachedAt = c.now()
		c.cacheMu.Unlock()
	}

	call.snap = snap
	call.err = err
	close(call.done)

	c.sfMu.Lock()
	if c.sfCall == call {
		c.sfCall = nil
	}
	c.sfMu.Unlock()

	if err != nil {
		return MarketSnapshot{}, err
	}
	return cloneMarketSnapshotShallow(snap), nil
}

// FetchAllMarkets retrieves perpetual, spot, and HIP-3 builder DEX markets using an in-memory
// singleflight cache (5m fresh / 15m stale-while-revalidate) with bounded parallel HIP-3 fan-out.
func (c *Client) FetchAllMarkets(ctx context.Context) (MarketSnapshot, error) {
	freshTTL, staleTTL := c.cacheTTLs()
	now := c.now()

	c.cacheMu.RLock()
	if c.hasCache {
		age := now.Sub(c.cachedAt)
		if age < freshTTL {
			snap := cloneMarketSnapshotShallow(c.cachedSnap)
			c.cacheMu.RUnlock()
			return snap, nil
		}
		if age < staleTTL {
			snap := cloneMarketSnapshotShallow(c.cachedSnap)
			needSWR := !c.swrRunning
			c.cacheMu.RUnlock()
			if needSWR {
				c.cacheMu.Lock()
				if !c.swrRunning {
					c.swrRunning = true
					go func() {
						defer func() {
							c.cacheMu.Lock()
							c.swrRunning = false
							c.cacheMu.Unlock()
						}()
						bgCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_, _ = c.fetchAllMarketsSingleflight(bgCtx)
					}()
				}
				c.cacheMu.Unlock()
			}
			return snap, nil
		}
	}
	c.cacheMu.RUnlock()

	return c.fetchAllMarketsSingleflight(ctx)
}

// LookupMarket finds a market by symbol using the cached catalog, performing one self-healing
// singleflight refresh on a cache miss if the cached snapshot is older than 10 seconds.
func (c *Client) LookupMarket(ctx context.Context, symbol string) (MarketMeta, MarketSnapshot, bool, error) {
	snap, err := c.FetchAllMarkets(ctx)
	if err != nil {
		return MarketMeta{}, MarketSnapshot{}, false, err
	}
	if m, ok := snap.LookupMarket(symbol); ok {
		return m, snap, true, nil
	}
	c.cacheMu.RLock()
	staleEnough := !c.hasCache || c.now().Sub(c.cachedAt) >= minForceRefreshAge
	c.cacheMu.RUnlock()
	if staleEnough {
		if refreshed, rErr := c.fetchAllMarketsSingleflight(ctx); rErr == nil {
			if m, ok := refreshed.LookupMarket(symbol); ok {
				return m, refreshed, true, nil
			}
			return MarketMeta{}, refreshed, false, nil
		}
	}
	return MarketMeta{}, snap, false, nil
}

func addDecimalStrings(a, b string) string {
	af, errA := strconv.ParseFloat(strings.TrimSpace(a), 64)
	bf, errB := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if errA != nil {
		af = 0
	}
	if errB != nil {
		bf = 0
	}
	if af == 0 && bf == 0 {
		if strings.TrimSpace(a) != "" {
			return a
		}
		return b
	}
	return strconv.FormatFloat(af+bf, 'f', 6, 64)
}

func parseAccountStateWire(canon string, rawState []byte, rawOrders []byte, dexName string) (AccountState, error) {
	var stateWire struct {
		MarginSummary struct {
			AccountValue    string `json:"accountValue"`
			TotalMarginUsed string `json:"totalMarginUsed"`
			TotalNtlPos     string `json:"totalNtlPos"`
			TotalRawUsd     string `json:"totalRawUsd"`
		} `json:"marginSummary"`
		CrossMarginSummary struct {
			AccountValue    string `json:"accountValue"`
			TotalMarginUsed string `json:"totalMarginUsed"`
			TotalNtlPos     string `json:"totalNtlPos"`
			TotalRawUsd     string `json:"totalRawUsd"`
		} `json:"crossMarginSummary"`
		CrossMaintenanceMarginUsed string `json:"crossMaintenanceMarginUsed"`
		Withdrawable               string `json:"withdrawable"`
		AssetPositions             []struct {
			Position struct {
				Coin           string `json:"coin"`
				Szi            string `json:"szi"`
				EntryPx        string `json:"entryPx"`
				PositionValue  string `json:"positionValue"`
				UnrealizedPnl  string `json:"unrealizedPnl"`
				ReturnOnEquity string `json:"returnOnEquity"`
				LiquidationPx  string `json:"liquidationPx"`
				MarginUsed     string `json:"marginUsed"`
				MaxLeverage    uint32 `json:"maxLeverage"`
				Leverage       struct {
					Type  string `json:"type"`
					Value uint32 `json:"value"`
				} `json:"leverage"`
				CumFunding struct {
					AllTime     string `json:"allTime"`
					SinceOpen   string `json:"sinceOpen"`
					SinceChange string `json:"sinceChange"`
				} `json:"cumFunding"`
			} `json:"position"`
		} `json:"assetPositions"`
	}
	if err := json.Unmarshal(rawState, &stateWire); err != nil {
		return AccountState{}, errors.New("malformed clearinghouseState response")
	}
	var ordersWire []struct {
		Coin             string `json:"coin"`
		Side             string `json:"side"`
		LimitPx          string `json:"limitPx"`
		Sz               string `json:"sz"`
		OrigSz           string `json:"origSz"`
		Oid              uint64 `json:"oid"`
		Timestamp        int64  `json:"timestamp"`
		Cloid            string `json:"cloid"`
		OrderType        string `json:"orderType"`
		Tif              string `json:"tif"`
		ReduceOnly       bool   `json:"reduceOnly"`
		IsTrigger        bool   `json:"isTrigger"`
		TriggerPx        string `json:"triggerPx"`
		TriggerCondition string `json:"triggerCondition"`
		IsPositionTpsl   bool   `json:"isPositionTpsl"`
	}
	if len(rawOrders) > 0 {
		if err := json.Unmarshal(rawOrders, &ordersWire); err != nil {
			return AccountState{}, errors.New("malformed openOrders response")
		}
	}
	lowDex := strings.ToLower(strings.TrimSpace(dexName))
	qualifyCoin := func(c string) string {
		if lowDex != "" && !strings.Contains(c, ":") {
			return lowDex + ":" + c
		}
		return c
	}
	positions := make([]Position, 0, len(stateWire.AssetPositions))
	for _, ap := range stateWire.AssetPositions {
		p := ap.Position
		if p.Coin == "" || p.Szi == "" || p.Szi == "0" {
			continue
		}
		positions = append(positions, Position{
			Symbol:                qualifyCoin(p.Coin),
			Size:                  p.Szi,
			EntryPrice:            p.EntryPx,
			PositionValue:         p.PositionValue,
			UnrealizedPnL:         p.UnrealizedPnl,
			LiquidationPrice:      p.LiquidationPx,
			Leverage:              p.Leverage.Value,
			MaxLeverage:           p.MaxLeverage,
			MarginMode:            p.Leverage.Type,
			MarginUsed:            p.MarginUsed,
			ReturnOnEquity:        p.ReturnOnEquity,
			CumFundingAllTime:     p.CumFunding.AllTime,
			CumFundingSinceOpen:   p.CumFunding.SinceOpen,
			CumFundingSinceChange: p.CumFunding.SinceChange,
		})
	}
	openOrders := make([]OpenOrder, 0, len(ordersWire))
	for _, o := range ordersWire {
		openOrders = append(openOrders, OpenOrder{
			Symbol:           qualifyCoin(o.Coin),
			Side:             o.Side,
			LimitPrice:       o.LimitPx,
			Size:             o.Sz,
			OrigSize:         o.OrigSz,
			OrderID:          o.Oid,
			Timestamp:        o.Timestamp,
			ClientOrderID:    o.Cloid,
			OrderType:        o.OrderType,
			TimeInForce:      o.Tif,
			ReduceOnly:       o.ReduceOnly,
			IsTrigger:        o.IsTrigger,
			TriggerPrice:     o.TriggerPx,
			TriggerCondition: o.TriggerCondition,
			IsPositionTPSL:   o.IsPositionTpsl,
			Dex:              lowDex,
		})
	}
	return AccountState{
		Address:                    canon,
		AccountValue:               stateWire.MarginSummary.AccountValue,
		TotalMargin:                stateWire.MarginSummary.TotalMarginUsed,
		Withdrawable:               stateWire.Withdrawable,
		TotalNtlPos:                stateWire.MarginSummary.TotalNtlPos,
		TotalRawUsd:                stateWire.MarginSummary.TotalRawUsd,
		CrossMaintenanceMarginUsed: stateWire.CrossMaintenanceMarginUsed,
		CrossAccountValue:          stateWire.CrossMarginSummary.AccountValue,
		CrossTotalMarginUsed:       stateWire.CrossMarginSummary.TotalMarginUsed,
		CrossTotalNtlPos:           stateWire.CrossMarginSummary.TotalNtlPos,
		CrossTotalRawUsd:           stateWire.CrossMarginSummary.TotalRawUsd,
		Positions:                  positions,
		OpenOrders:                 openOrders,
	}, nil
}

// ParseTwapStates decodes Hyperliquid twapStates arrays (`[[twapId, {...}]]`) from either
// the twapStates WS frame (`{"user":"...","states":[...]}`) or webData2 (`twapStates`).
func ParseTwapStates(raw json.RawMessage) []TwapState {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	var pairs [][]json.RawMessage
	if trimmed[0] == '{' {
		var wrapper struct {
			States [][]json.RawMessage `json:"states"`
		}
		if json.Unmarshal(trimmed, &wrapper) != nil {
			return nil
		}
		pairs = wrapper.States
	} else {
		if json.Unmarshal(trimmed, &pairs) != nil {
			return nil
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	out := make([]TwapState, 0, len(pairs))
	for _, pair := range pairs {
		if len(pair) < 2 {
			continue
		}
		var twapID uint64
		if json.Unmarshal(pair[0], &twapID) != nil || twapID == 0 {
			continue
		}
		var item struct {
			Coin        string `json:"coin"`
			User        string `json:"user"`
			Side        string `json:"side"`
			Sz          string `json:"sz"`
			ExecutedSz  string `json:"executedSz"`
			ExecutedNtl string `json:"executedNtl"`
			Minutes     int    `json:"minutes"`
			ReduceOnly  bool   `json:"reduceOnly"`
			Randomize   bool   `json:"randomize"`
			Timestamp   int64  `json:"timestamp"`
		}
		if json.Unmarshal(pair[1], &item) != nil || strings.TrimSpace(item.Coin) == "" {
			continue
		}
		out = append(out, TwapState{
			TwapID:       twapID,
			Coin:         strings.TrimSpace(item.Coin),
			User:         strings.TrimSpace(item.User),
			Side:         strings.TrimSpace(item.Side),
			Size:         strings.TrimSpace(item.Sz),
			ExecutedSize: strings.TrimSpace(item.ExecutedSz),
			ExecutedNtl:  strings.TrimSpace(item.ExecutedNtl),
			Minutes:      item.Minutes,
			ReduceOnly:   item.ReduceOnly,
			Randomize:    item.Randomize,
			Timestamp:    item.Timestamp,
		})
	}
	return out
}

func (c *Client) fetchOrdersForDex(ctx context.Context, canon, dex string) ([]byte, error) {
	req := map[string]any{"type": "frontendOpenOrders", "user": canon}
	if strings.TrimSpace(dex) != "" {
		req["dex"] = strings.TrimSpace(dex)
	}
	raw, err := c.postJSON(ctx, "/info", req)
	if err == nil {
		return raw, nil
	}
	fallback := map[string]any{"type": "openOrders", "user": canon}
	if strings.TrimSpace(dex) != "" {
		fallback["dex"] = strings.TrimSpace(dex)
	}
	return c.postJSON(ctx, "/info", fallback)
}

// FetchAccountStateForDex retrieves clearinghouseState and frontendOpenOrders for a specific dex (empty = core L1 perp).
func (c *Client) FetchAccountStateForDex(ctx context.Context, address, dex string) (AccountState, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return AccountState{}, err
	}
	chReq := map[string]any{
		"type": "clearinghouseState",
		"user": canon,
	}
	if strings.TrimSpace(dex) != "" {
		chReq["dex"] = strings.TrimSpace(dex)
	}
	rawState, err := c.postJSON(ctx, "/info", chReq)
	if err != nil {
		return AccountState{}, err
	}
	rawOrders, err := c.fetchOrdersForDex(ctx, canon, dex)
	if err != nil {
		return AccountState{}, err
	}
	return parseAccountStateWire(canon, rawState, rawOrders, dex)
}

// FetchExtraAgents retrieves authorized L1 API agents for a Hyperliquid main address via POST /info {"type":"extraAgents"}.
func (c *Client) FetchExtraAgents(ctx context.Context, address string) ([]ExtraAgent, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{"type": "extraAgents", "user": canon})
	if err != nil {
		return nil, err
	}
	var out []ExtraAgent
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, errors.New("malformed extraAgents response")
	}
	return out, nil
}

// FetchAccountState retrieves clearinghouseState, frontendOpenOrders, spotClearinghouseState,
// and tracked HIP-3 perpDex equity/margin/positions/orders in parallel for a valid EIP-55 address.
// Concurrent requests for the same address share one in-flight fetch + 2s cache window so UI
// bursts (/positions + /orders + /balance + /test) never multiply upstream rate-limit weight.
func (c *Client) FetchAccountState(ctx context.Context, address string) (AccountState, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return AccountState{}, err
	}
	key := strings.ToLower(canon)
	now := c.now()

	c.acctMu.Lock()
	if !c.controlled && c.acctCache != nil {
		if hit, ok := c.acctCache[key]; ok && now.Sub(hit.cachedAt) < accountStateCacheTTL {
			c.acctMu.Unlock()
			return cloneAccountState(hit.state), nil
		}
	}
	if c.acctInFlight == nil {
		c.acctInFlight = make(map[string]*accountStateCall)
	}
	if call, ok := c.acctInFlight[key]; ok {
		c.acctMu.Unlock()
		select {
		case <-call.done:
			if call.err != nil {
				return AccountState{}, call.err
			}
			return cloneAccountState(call.state), nil
		case <-ctx.Done():
			return AccountState{}, ctx.Err()
		}
	}
	call := &accountStateCall{done: make(chan struct{})}
	c.acctInFlight[key] = call
	c.acctMu.Unlock()

	fetchCtx := context.WithoutCancel(ctx)
	fetchCtx, cancel := context.WithTimeout(fetchCtx, 12*time.Second)
	go func() {
		defer cancel()
		st, fErr := c.fetchAccountStateUncached(fetchCtx, canon)
		call.state = st
		call.err = fErr
		c.acctMu.Lock()
		delete(c.acctInFlight, key)
		if fErr == nil && !c.controlled {
			if c.acctCache == nil {
				c.acctCache = make(map[string]accountStateCacheEntry)
			}
			c.acctCache[key] = accountStateCacheEntry{state: st, cachedAt: c.now()}
		}
		c.acctMu.Unlock()
		close(call.done)
	}()

	select {
	case <-call.done:
		if call.err != nil {
			return AccountState{}, call.err
		}
		return cloneAccountState(call.state), nil
	case <-ctx.Done():
		return AccountState{}, ctx.Err()
	}
}

func cloneAccountState(in AccountState) AccountState {
	out := in
	if len(in.Positions) > 0 {
		out.Positions = append([]Position(nil), in.Positions...)
	}
	if len(in.OpenOrders) > 0 {
		out.OpenOrders = append([]OpenOrder(nil), in.OpenOrders...)
	}
	if len(in.SpotBalances) > 0 {
		out.SpotBalances = append([]SpotBalance(nil), in.SpotBalances...)
	}
	return out
}

func (c *Client) fetchAccountStateUncached(ctx context.Context, canon string) (AccountState, error) {
	var (
		coreState AccountState
		coreErr   error
		spots     []SpotBalance
		dexItems  []hip3DexItem
		wg        sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		coreState, coreErr = c.FetchAccountStateForDex(ctx, canon, "")
	}()
	go func() {
		defer wg.Done()
		if s, sErr := c.FetchSpotClearinghouseState(ctx, canon); sErr == nil && len(s) > 0 {
			spots = s
		}
	}()
	go func() {
		defer wg.Done()
		dCtx, dCancel := context.WithTimeout(ctx, accountStateHip3Timeout)
		defer dCancel()
		if items, dErr := c.fetchTrackedHip3Dexs(dCtx); dErr == nil && len(items) > 0 {
			dexItems = items
		}
	}()
	wg.Wait()
	if coreErr != nil {
		return AccountState{}, coreErr
	}
	st := coreState
	if len(spots) > 0 {
		st.SpotBalances = spots
	}
	if len(dexItems) > 0 {
		hip3Ctx, hip3Cancel := context.WithTimeout(ctx, accountStateHip3Timeout)
		defer hip3Cancel()
		results := make([]AccountState, len(dexItems))
		okFlags := make([]bool, len(dexItems))
		sem := make(chan struct{}, hip3MaxConcurrency)
		var dexWG sync.WaitGroup
		for idx, item := range dexItems {
			dexWG.Add(1)
			go func(i int, dex string) {
				defer dexWG.Done()
				select {
				case sem <- struct{}{}:
				case <-hip3Ctx.Done():
					return
				}
				defer func() { <-sem }()
				if dexSt, dsErr := c.FetchAccountStateForDex(hip3Ctx, canon, dex); dsErr == nil {
					results[i] = dexSt
					okFlags[i] = true
				}
			}(idx, item.name)
		}
		dexWG.Wait()
		for i, ok := range okFlags {
			if !ok {
				continue
			}
			dexSt := results[i]
			st.Positions = append(st.Positions, dexSt.Positions...)
			st.OpenOrders = append(st.OpenOrders, dexSt.OpenOrders...)
			st.AccountValue = addDecimalStrings(st.AccountValue, dexSt.AccountValue)
			st.TotalMargin = addDecimalStrings(st.TotalMargin, dexSt.TotalMargin)
			st.Withdrawable = addDecimalStrings(st.Withdrawable, dexSt.Withdrawable)
			st.TotalNtlPos = addDecimalStrings(st.TotalNtlPos, dexSt.TotalNtlPos)
			st.TotalRawUsd = addDecimalStrings(st.TotalRawUsd, dexSt.TotalRawUsd)
			st.CrossMaintenanceMarginUsed = addDecimalStrings(st.CrossMaintenanceMarginUsed, dexSt.CrossMaintenanceMarginUsed)
		}
	}
	return st, nil
}

func (c *Client) FetchAccountMode(ctx context.Context, address string) (string, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return "", err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{"type": "userAbstraction", "user": canon})
	if err != nil {
		return "", err
	}
	var mode string
	if err := json.Unmarshal(raw, &mode); err != nil {
		return "", err
	}
	return mode, nil
}

// FetchSpotClearinghouseState queries POST /info {"type":"spotClearinghouseState"}.
func (c *Client) FetchSpotClearinghouseState(ctx context.Context, address string) ([]SpotBalance, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type": "spotClearinghouseState",
		"user": canon,
	})
	if err != nil {
		return nil, err
	}
	var wire struct {
		Balances []SpotBalance `json:"balances"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errors.New("malformed spotClearinghouseState response")
	}
	return wire.Balances, nil
}

// FetchSubAccounts queries POST /info {"type":"subAccounts"} for a master L1 address.
func (c *Client) FetchSubAccounts(ctx context.Context, masterAddress string) ([]SubAccountSummary, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(masterAddress)
	if err != nil {
		return nil, err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type": "subAccounts",
		"user": canon,
	})
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return []SubAccountSummary{}, nil
	}
	var wire []struct {
		Name               string `json:"name"`
		SubAccountUser     string `json:"subAccountUser"`
		Master             string `json:"master"`
		ClearinghouseState *struct {
			MarginSummary struct {
				AccountValue    string `json:"accountValue"`
				TotalMarginUsed string `json:"totalMarginUsed"`
			} `json:"marginSummary"`
			Withdrawable   string            `json:"withdrawable"`
			AssetPositions []json.RawMessage `json:"assetPositions"`
		} `json:"clearinghouseState"`
		SpotState *struct {
			Balances []SpotBalance `json:"balances"`
		} `json:"spotState"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errors.New("malformed subAccounts response")
	}
	out := make([]SubAccountSummary, 0, len(wire))
	for _, item := range wire {
		addr, e := venuecrypto.ValidateEthereumAddress(item.SubAccountUser)
		if e != nil || !strings.EqualFold(item.Master, canon) || strings.EqualFold(addr, canon) || addr == "0x0000000000000000000000000000000000000000" {
			return nil, errors.New("invalid Hyperliquid subaccount ownership")
		}
		sub := SubAccountSummary{
			Name:           strings.TrimSpace(item.Name),
			SubAccountUser: item.SubAccountUser,
			Master:         item.Master,
		}
		if item.ClearinghouseState != nil {
			sub.AccountValue = item.ClearinghouseState.MarginSummary.AccountValue
			sub.TotalMargin = item.ClearinghouseState.MarginSummary.TotalMarginUsed
			sub.Withdrawable = item.ClearinghouseState.Withdrawable
			sub.OpenPositionsCnt = len(item.ClearinghouseState.AssetPositions)
		}
		if item.SpotState != nil {
			sub.SpotBalances = item.SpotState.Balances
		}
		out = append(out, sub)
	}
	return out, nil
}

// FetchUserTwapSliceFills queries POST /info {"type":"userTwapSliceFills"}.
func (c *Client) FetchUserTwapSliceFills(ctx context.Context, address string) ([]TwapSliceFill, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type": "userTwapSliceFills",
		"user": canon,
	})
	if err != nil {
		return nil, err
	}
	var out []TwapSliceFill
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, errors.New("malformed userTwapSliceFills response")
	}
	return out, nil
}

// FetchUserFills retrieves recent execution fills via POST /info {"type":"userFills"}.
func (c *Client) FetchUserFills(ctx context.Context, address string) ([]UserFill, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type": "userFills",
		"user": canon,
	})
	if err != nil {
		return nil, err
	}
	var fills []UserFill
	if err := json.Unmarshal(raw, &fills); err != nil {
		return nil, errors.New("malformed userFills response")
	}
	if len(fills) > 200 {
		fills = fills[:200]
	}
	return fills, nil
}

// FetchHistoricalOrders retrieves recent filled, cancelled, and rejected orders via
// POST /info {"type":"historicalOrders"}.
func (c *Client) FetchHistoricalOrders(ctx context.Context, address string) ([]HistoricalOrder, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type": "historicalOrders",
		"user": canon,
	})
	if err != nil {
		return nil, err
	}
	var wire []struct {
		Order struct {
			Coin             string `json:"coin"`
			Side             string `json:"side"`
			LimitPx          string `json:"limitPx"`
			Sz               string `json:"sz"`
			OrigSz           string `json:"origSz"`
			Oid              uint64 `json:"oid"`
			Timestamp        int64  `json:"timestamp"`
			TriggerCondition string `json:"triggerCondition"`
			IsTrigger        bool   `json:"isTrigger"`
			TriggerPx        string `json:"triggerPx"`
			IsPositionTpsl   bool   `json:"isPositionTpsl"`
			ReduceOnly       bool   `json:"reduceOnly"`
			OrderType        string `json:"orderType"`
			Tif              string `json:"tif"`
			Cloid            string `json:"cloid"`
		} `json:"order"`
		Status          string `json:"status"`
		StatusTimestamp int64  `json:"statusTimestamp"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errors.New("malformed historicalOrders response")
	}
	// Hyperliquid returns multiple lifecycle transitions per oid (e.g. an initial "open"
	// row and a terminal "filled"/"canceled" row, often at the exact same millisecond on IOC
	// orders). Collapse by oid preferring terminal non-"open" states over "open", and drop
	// pure "open" entries since live resting orders already appear in Open Orders.
	deduped := make(map[uint64]HistoricalOrder, len(wire))
	noOid := make([]HistoricalOrder, 0)
	for _, item := range wire {
		ts := item.StatusTimestamp
		if ts <= 0 {
			ts = item.Order.Timestamp
		}
		ho := HistoricalOrder{
			OrderID:          item.Order.Oid,
			ClientOrderID:    strings.TrimSpace(item.Order.Cloid),
			Coin:             strings.TrimSpace(item.Order.Coin),
			Side:             strings.TrimSpace(item.Order.Side),
			LimitPx:          strings.TrimSpace(item.Order.LimitPx),
			Sz:               strings.TrimSpace(item.Order.Sz),
			OrigSz:           strings.TrimSpace(item.Order.OrigSz),
			Timestamp:        item.Order.Timestamp,
			StatusTimestamp:  ts,
			Status:           strings.TrimSpace(item.Status),
			OrderType:        strings.TrimSpace(item.Order.OrderType),
			TimeInForce:      strings.TrimSpace(item.Order.Tif),
			ReduceOnly:       item.Order.ReduceOnly,
			IsTrigger:        item.Order.IsTrigger,
			TriggerPx:        strings.TrimSpace(item.Order.TriggerPx),
			TriggerCondition: strings.TrimSpace(item.Order.TriggerCondition),
			IsPositionTpsl:   item.Order.IsPositionTpsl,
		}
		if ho.OrderID == 0 {
			if !strings.EqualFold(ho.Status, "open") {
				noOid = append(noOid, ho)
			}
			continue
		}
		prev, exists := deduped[ho.OrderID]
		if !exists {
			deduped[ho.OrderID] = ho
			continue
		}
		prevOpen := strings.EqualFold(prev.Status, "open")
		curOpen := strings.EqualFold(ho.Status, "open")
		if (prevOpen && !curOpen) || (prevOpen == curOpen && ho.StatusTimestamp >= prev.StatusTimestamp) {
			deduped[ho.OrderID] = ho
		}
	}
	out := make([]HistoricalOrder, 0, len(deduped)+len(noOid))
	for _, ho := range deduped {
		if strings.EqualFold(ho.Status, "open") {
			continue
		}
		out = append(out, ho)
	}
	out = append(out, noOid...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].StatusTimestamp != out[j].StatusTimestamp {
			return out[i].StatusTimestamp > out[j].StatusTimestamp
		}
		return out[i].OrderID > out[j].OrderID
	})
	if len(out) > 500 {
		out = out[:500]
	}
	return out, nil
}

// FetchUserFillsByTime retrieves paginated execution fills via POST /info {"type":"userFillsByTime"}
// across up to 5 pages (up to 10,000 fills) without truncating at 200 rows.
func (c *Client) FetchUserFillsByTime(ctx context.Context, address string, startTimeMs, endTimeMs int64) ([]UserFill, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, err
	}
	if startTimeMs <= 0 {
		startTimeMs = time.Now().Add(-180 * 24 * time.Hour).UnixMilli()
	}
	const (
		maxPages    = 5
		pageFullLen = 2000
	)
	seen := make(map[string]struct{}, 256)
	out := make([]UserFill, 0, 256)
	cursor := startTimeMs

	for page := 0; page < maxPages; page++ {
		reqBody := map[string]any{
			"type":            "userFillsByTime",
			"user":            canon,
			"startTime":       cursor,
			"aggregateByTime": false,
		}
		if endTimeMs > 0 {
			reqBody["endTime"] = endTimeMs
		}
		raw, pErr := c.postJSON(ctx, "/info", reqBody)
		if pErr != nil {
			if page == 0 {
				return nil, pErr
			}
			break
		}
		var batch []UserFill
		if uErr := json.Unmarshal(raw, &batch); uErr != nil {
			if page == 0 {
				return nil, errors.New("malformed userFillsByTime response")
			}
			break
		}
		if len(batch) == 0 {
			break
		}
		var maxTs int64
		for _, f := range batch {
			if f.Time > maxTs {
				maxTs = f.Time
			}
			key := fmt.Sprintf("%d|%d|%d|%s|%s|%s", f.Tid, f.Oid, f.Time, f.Coin, f.Px, f.Sz)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, f)
		}
		if len(batch) < pageFullLen || maxTs < cursor {
			break
		}
		cursor = maxTs + 1
		if endTimeMs > 0 && cursor > endTimeMs {
			break
		}
	}
	return out, nil
}

// FetchUserFunding retrieves funding ledger events via POST /info {"type":"userFunding"}.
func (c *Client) FetchUserFunding(ctx context.Context, address string, startTimeMs int64) ([]UserFunding, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, err
	}
	if startTimeMs <= 0 {
		startTimeMs = time.Now().Add(-30 * 24 * time.Hour).UnixMilli()
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type":      "userFunding",
		"user":      canon,
		"startTime": startTimeMs,
	})
	if err != nil {
		return nil, err
	}
	var wire []struct {
		Time  int64  `json:"time"`
		Hash  string `json:"hash"`
		Delta struct {
			Coin        string `json:"coin"`
			Usdc        string `json:"usdc"`
			Szi         string `json:"szi"`
			FundingRate string `json:"fundingRate"`
		} `json:"delta"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errors.New("malformed userFunding response")
	}
	out := make([]UserFunding, 0, len(wire))
	for i := len(wire) - 1; i >= 0 && len(out) < 200; i-- {
		w := wire[i]
		out = append(out, UserFunding{
			Time:        w.Time,
			Hash:        w.Hash,
			Coin:        w.Delta.Coin,
			Usdc:        w.Delta.Usdc,
			Szi:         w.Delta.Szi,
			FundingRate: w.Delta.FundingRate,
		})
	}
	return out, nil
}

func parsePortfolioTupleSeries(raw [][2]json.RawMessage) []PortfolioPoint {
	out := make([]PortfolioPoint, 0, len(raw))
	for _, pair := range raw {
		var ts int64
		if err := json.Unmarshal(pair[0], &ts); err != nil {
			var f float64
			if err := json.Unmarshal(pair[0], &f); err == nil {
				ts = int64(f)
			}
		}
		var val float64
		if err := json.Unmarshal(pair[1], &val); err != nil {
			var s string
			if err := json.Unmarshal(pair[1], &s); err == nil {
				val, _ = strconv.ParseFloat(strings.TrimSpace(s), 64)
			}
		}
		if ts > 0 {
			out = append(out, PortfolioPoint{Timestamp: ts, Value: val})
		}
	}
	return out
}

// FetchPortfolio retrieves equity and PnL curve history across day/week/month/allTime periods.
func (c *Client) FetchPortfolio(ctx context.Context, address string) ([]PortfolioPeriod, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return nil, err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type": "portfolio",
		"user": canon,
	})
	if err != nil {
		return nil, err
	}
	var pairs [][2]json.RawMessage
	if err := json.Unmarshal(raw, &pairs); err != nil {
		return nil, errors.New("malformed portfolio response")
	}
	out := make([]PortfolioPeriod, 0, len(pairs))
	for _, item := range pairs {
		var period string
		if json.Unmarshal(item[0], &period) != nil || period == "" {
			continue
		}
		var wire struct {
			AccountValueHistory [][2]json.RawMessage `json:"accountValueHistory"`
			PnlHistory          [][2]json.RawMessage `json:"pnlHistory"`
			Vlm                 string               `json:"vlm"`
		}
		if json.Unmarshal(item[1], &wire) != nil {
			continue
		}
		out = append(out, PortfolioPeriod{
			Period:              period,
			AccountValueHistory: parsePortfolioTupleSeries(wire.AccountValueHistory),
			PnlHistory:          parsePortfolioTupleSeries(wire.PnlHistory),
			Volume:              wire.Vlm,
		})
	}
	return out, nil
}

func buildOrderWireObj(intent venuecrypto.HyperliquidOrderIntent) (map[string]any, error) {
	px, err := venuecrypto.NormalizeHyperliquidDecimal(intent.LimitPrice)
	if err != nil {
		return nil, err
	}
	sz, err := venuecrypto.NormalizeHyperliquidDecimal(intent.Size)
	if err != nil {
		return nil, err
	}
	var orderType any
	if intent.Trigger != nil {
		tpsl := strings.ToLower(strings.TrimSpace(intent.Trigger.TPSL))
		if tpsl != "tp" && tpsl != "sl" {
			return nil, errors.New("unsupported trigger tpsl")
		}
		trigPx, tErr := venuecrypto.NormalizeHyperliquidDecimal(intent.Trigger.TriggerPrice)
		if tErr != nil {
			return nil, tErr
		}
		orderType = map[string]any{
			"trigger": map[string]any{
				"isMarket":  intent.Trigger.IsMarket,
				"triggerPx": trigPx,
				"tpsl":      tpsl,
			},
		}
	} else {
		orderType = map[string]any{
			"limit": map[string]any{"tif": intent.TimeInForce},
		}
	}
	orderObj := map[string]any{
		"a": intent.AssetIndex,
		"b": intent.IsBuy,
		"p": px,
		"s": sz,
		"r": intent.ReduceOnly,
		"t": orderType,
	}
	if intent.ClientOrderID != "" {
		orderObj["c"] = strings.ToLower(intent.ClientOrderID)
	}
	return orderObj, nil
}

// BuildOrderWirePayload constructs the JSON body for POST /exchange limit or trigger orders.
func BuildOrderWirePayload(intent venuecrypto.HyperliquidOrderIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	if signed == nil {
		return nil, errors.New("signed EIP-712 action required")
	}
	orderObj, err := buildOrderWireObj(intent)
	if err != nil {
		return nil, err
	}
	grouping := intent.Grouping
	if grouping == "" {
		grouping = "na"
	}
	actionObj := map[string]any{
		"type":     "order",
		"orders":   []any{orderObj},
		"grouping": grouping,
	}
	if strings.TrimSpace(intent.BuilderAddress) != "" && intent.BuilderFeeTenthsBps > 0 {
		canonBuilder, bErr := venuecrypto.ValidateEthereumAddress(intent.BuilderAddress)
		if bErr != nil {
			return nil, bErr
		}
		if intent.BuilderFeeTenthsBps > 100 {
			return nil, errors.New("builderFeeTenthsBps exceeds Hyperliquid 0.10% perp cap (100)")
		}
		actionObj["builder"] = map[string]any{
			"b": strings.ToLower(canonBuilder),
			"f": intent.BuilderFeeTenthsBps,
		}
	}
	body := map[string]any{
		"action": actionObj,
		"nonce":  signed.Nonce,
		"signature": map[string]any{
			"r": signed.SignatureR,
			"s": signed.SignatureS,
			"v": signed.SignatureV,
		},
	}
	if vaultAddress != "" {
		canonVault, err := venuecrypto.ValidateEthereumAddress(vaultAddress)
		if err != nil {
			return nil, err
		}
		body["vaultAddress"] = canonVault
	}
	return body, nil
}

// BuildModifyWirePayload constructs the JSON body for POST /exchange native modify-by-oid.
func BuildModifyWirePayload(intent venuecrypto.HyperliquidModifyIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	if signed == nil || intent.OrderID == 0 {
		return nil, errors.New("signed modify action and orderId required")
	}
	if strings.TrimSpace(intent.Order.BuilderAddress) != "" || intent.Order.BuilderFeeTenthsBps > 0 {
		return nil, errors.New("modify payload cannot include builder fee fields")
	}
	orderObj, err := buildOrderWireObj(intent.Order)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"action": map[string]any{
			"type":  "modify",
			"oid":   intent.OrderID,
			"order": orderObj,
		},
		"nonce": signed.Nonce,
		"signature": map[string]any{
			"r": signed.SignatureR,
			"s": signed.SignatureS,
			"v": signed.SignatureV,
		},
	}
	if vaultAddress != "" {
		canonVault, err := venuecrypto.ValidateEthereumAddress(vaultAddress)
		if err != nil {
			return nil, err
		}
		body["vaultAddress"] = canonVault
	}
	return body, nil
}

// BuildApproveBuilderFeePayload constructs the EIP-712 user-signed Hyperliquid L1 approveBuilderFee payload
// that the user's main L1 wallet signs once to authorize Fased's builder fee ceiling.
func BuildApproveBuilderFeePayload(network, builderAddress, maxFeeRatePct string, nonce uint64) (map[string]any, error) {
	canonBuilder, err := venuecrypto.ValidateEthereumAddress(builderAddress)
	if err != nil {
		return nil, err
	}
	rate := strings.TrimSpace(maxFeeRatePct)
	if rate == "" {
		rate = "0.03%"
	}
	chain := "Mainnet"
	sigChainID := "0xa4b1" // Arbitrum One (42161) canonical Hyperliquid L1 user-signed chain ID
	if strings.EqualFold(strings.TrimSpace(network), "testnet") {
		chain = "Testnet"
		sigChainID = "0x66eee" // Arbitrum Sepolia (421614)
	}
	return map[string]any{
		"type":             "approveBuilderFee",
		"hyperliquidChain": chain,
		"signatureChainId": sigChainID,
		"maxFeeRate":       rate,
		"builder":          strings.ToLower(canonBuilder),
		"nonce":            nonce,
	}, nil
}

// BuildApproveBuilderFeeTypedData constructs the full EIP-712 typed-data JSON object ready for
// browser wallets (eth_signTypedData_v4) to sign Hyperliquid's approveBuilderFee authorization.
func BuildApproveBuilderFeeTypedData(network, builderAddress, maxFeeRatePct string, nonce uint64) (map[string]any, error) {
	canonBuilder, err := venuecrypto.ValidateEthereumAddress(builderAddress)
	if err != nil {
		return nil, err
	}
	rate := strings.TrimSpace(maxFeeRatePct)
	if rate == "" {
		rate = "0.03%"
	}
	chain := "Mainnet"
	chainID := 42161
	if strings.EqualFold(strings.TrimSpace(network), "testnet") {
		chain = "Testnet"
		chainID = 421614
	}
	return map[string]any{
		"domain": map[string]any{
			"name":              "HyperliquidSignTransaction",
			"version":           "1",
			"chainId":           chainID,
			"verifyingContract": "0x0000000000000000000000000000000000000000",
		},
		"primaryType": "HyperliquidTransaction:ApproveBuilderFee",
		"types": map[string]any{
			"EIP712Domain": []map[string]string{
				{"name": "name", "type": "string"},
				{"name": "version", "type": "string"},
				{"name": "chainId", "type": "uint256"},
				{"name": "verifyingContract", "type": "address"},
			},
			"HyperliquidTransaction:ApproveBuilderFee": []map[string]string{
				{"name": "hyperliquidChain", "type": "string"},
				{"name": "maxFeeRate", "type": "string"},
				{"name": "builder", "type": "address"},
				{"name": "nonce", "type": "uint64"},
			},
		},
		"message": map[string]any{
			"hyperliquidChain": chain,
			"maxFeeRate":       rate,
			"builder":          strings.ToLower(canonBuilder),
			"nonce":            nonce,
		},
	}, nil
}

// FetchMaxBuilderFee queries POST /info {"type":"maxBuilderFee"} and returns the approved ceiling
// in tenths of a basis point (e.g., 30 = 0.03%).
func (c *Client) FetchMaxBuilderFee(ctx context.Context, userAddress, builderAddress string) (uint64, error) {
	canonUser, err := venuecrypto.ValidateEthereumAddress(userAddress)
	if err != nil {
		return 0, err
	}
	canonBuilder, err := venuecrypto.ValidateEthereumAddress(builderAddress)
	if err != nil {
		return 0, err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type":    "maxBuilderFee",
		"user":    canonUser,
		"builder": strings.ToLower(canonBuilder),
	})
	if err != nil {
		return 0, err
	}
	var approved uint64
	if err := json.Unmarshal(raw, &approved); err != nil {
		return 0, errors.New("malformed maxBuilderFee response")
	}
	return approved, nil
}

// SubmitApproveBuilderFee posts a signed EIP-712 approveBuilderFee action to Hyperliquid L1 POST /exchange.
func (c *Client) SubmitApproveBuilderFee(ctx context.Context, network, builderAddress, maxFeeRatePct string, nonce uint64, rHex, sHex string, v uint8) error {
	action, err := BuildApproveBuilderFeePayload(network, builderAddress, maxFeeRatePct, nonce)
	if err != nil {
		return err
	}
	if v == 0 || v == 1 {
		v += 27
	}
	body := map[string]any{
		"action": action,
		"nonce":  nonce,
		"signature": map[string]any{
			"r": rHex,
			"s": sHex,
			"v": v,
		},
	}
	raw, err := c.postJSON(ctx, "/exchange", body)
	if err != nil {
		return err
	}
	var env struct {
		Status   string          `json:"status"`
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return errors.New("malformed approveBuilderFee response")
	}
	if env.Status != "ok" {
		msg := fmt.Sprintf("approveBuilderFee status %q", env.Status)
		var text string
		if json.Unmarshal(env.Response, &text) == nil && text != "" {
			msg = text
		}
		return errors.New(msg)
	}
	return nil
}

// BuildUpdateLeverageWirePayload constructs the JSON body for POST /exchange updateLeverage.
func BuildUpdateLeverageWirePayload(intent venuecrypto.HyperliquidUpdateLeverageIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	if signed == nil || intent.Leverage == 0 || venuecrypto.IsHyperliquidSpotAssetIndex(intent.AssetIndex) || intent.AssetIndex >= 100_000_000 {
		return nil, errors.New("signed updateLeverage action, leverage, and valid perp assetIndex required")
	}
	body := map[string]any{
		"action": map[string]any{
			"type":     "updateLeverage",
			"asset":    intent.AssetIndex,
			"isCross":  intent.IsCross,
			"leverage": intent.Leverage,
		},
		"nonce": signed.Nonce,
		"signature": map[string]any{
			"r": signed.SignatureR,
			"s": signed.SignatureS,
			"v": signed.SignatureV,
		},
	}
	if vaultAddress != "" {
		canonVault, err := venuecrypto.ValidateEthereumAddress(vaultAddress)
		if err != nil {
			return nil, err
		}
		body["vaultAddress"] = canonVault
	}
	return body, nil
}

// BuildCancelWirePayload constructs the JSON body for POST /exchange cancel-by-oid.
func BuildCancelWirePayload(intent venuecrypto.HyperliquidCancelIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	if signed == nil || intent.OrderID == 0 {
		return nil, errors.New("signed cancel action and orderId required")
	}
	body := map[string]any{
		"action": map[string]any{
			"type": "cancel",
			"cancels": []any{
				map[string]any{
					"a": intent.AssetIndex,
					"o": intent.OrderID,
				},
			},
		},
		"nonce": signed.Nonce,
		"signature": map[string]any{
			"r": signed.SignatureR,
			"s": signed.SignatureS,
			"v": signed.SignatureV,
		},
	}
	if vaultAddress != "" {
		canonVault, err := venuecrypto.ValidateEthereumAddress(vaultAddress)
		if err != nil {
			return nil, err
		}
		body["vaultAddress"] = canonVault
	}
	return body, nil
}

func parseExchangeStatuses(raw []byte, operation string) (ExchangeSubmissionResult, error) {
	var envelope struct {
		Status   string          `json:"status"`
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: "malformed exchange response"}, err
	}
	if envelope.Status != "ok" && envelope.Status != "err" {
		return ExchangeSubmissionResult{State: "unknown"}, errors.New("unrecognized exchange status")
	}
	if envelope.Status != "ok" {
		msg := fmt.Sprintf("exchange status %q", envelope.Status)
		var text string
		if json.Unmarshal(envelope.Response, &text) == nil && text != "" {
			msg = text
		}
		return ExchangeSubmissionResult{State: "rejected", Message: msg}, nil
	}
	var payload *struct {
		Type string `json:"type"`
		Data *struct {
			Statuses []json.RawMessage `json:"statuses"`
		} `json:"data"`
	}
	if err := json.Unmarshal(envelope.Response, &payload); err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: "malformed exchange response"}, err
	}
	if payload == nil || payload.Data == nil || len(payload.Data.Statuses) != 1 || (payload.Type != operation && !(operation == "modify" && payload.Type == "order")) {
		return ExchangeSubmissionResult{State: "unknown"}, errors.New("unconfirmed exchange operation or status count")
	}
	rawStatus := payload.Data.Statuses[0]
	var strStatus string
	if err := json.Unmarshal(rawStatus, &strStatus); err == nil {
		trimmed := strings.TrimSpace(strStatus)
		if operation != "cancel" || trimmed == "" {
			return ExchangeSubmissionResult{State: "unknown"}, errors.New("unexpected exchange status")
		}
		if strings.EqualFold(trimmed, "success") {
			return ExchangeSubmissionResult{State: "cancelled", Message: "success"}, nil
		}
		return ExchangeSubmissionResult{State: "rejected", Message: trimmed}, fmt.Errorf("hyperliquid exchange rejected: %s", trimmed)
	}
	var st struct {
		Resting *struct {
			Oid uint64 `json:"oid"`
		} `json:"resting"`
		Filled *struct {
			Oid     uint64 `json:"oid"`
			TotalSz string `json:"totalSz"`
			AvgPx   string `json:"avgPx"`
		} `json:"filled"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rawStatus, &st); err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: "malformed exchange status entry"}, err
	}
	if st.Error != "" {
		return ExchangeSubmissionResult{State: "rejected", Message: st.Error}, nil
	}
	if operation == "cancel" || st.Filled != nil && st.Resting != nil {
		return ExchangeSubmissionResult{State: "unknown"}, errors.New("unexpected exchange order result")
	}
	if st.Filled != nil {
		return ExchangeSubmissionResult{
			State:      "filled",
			OrderID:    st.Filled.Oid,
			FilledSize: st.Filled.TotalSz,
			AvgPrice:   st.Filled.AvgPx,
		}, nil
	}
	if st.Resting != nil {
		return ExchangeSubmissionResult{
			State:   "resting",
			OrderID: st.Resting.Oid,
		}, nil
	}
	return ExchangeSubmissionResult{State: "unknown"}, errors.New("unrecognized exchange order result")
}

func (c *Client) canSubmit(network string) error {
	if c == nil || !c.controlled {
		return ErrExecutionDisabled
	}
	if network != c.network || (c.testnetOnly && network != "testnet") {
		return ErrExecutionDisabled
	}
	if network == "mainnet" && !venuecrypto.HyperliquidActivationEnabled && !c.mainnetCapped && !c.custodyMainnet {
		return ErrExecutionDisabled
	}
	return nil
}

// SubmitSignedOrder fails closed with ErrExecutionDisabled unless this Client
// holds a ControlledFixture transport (or opt-in testnet execution) AND HyperliquidActivationEnabled is false on mainnet.
func (c *Client) SubmitSignedOrder(ctx context.Context, intent venuecrypto.HyperliquidOrderIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (ExchangeSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return ExchangeSubmissionResult{}, err
	}
	body, err := BuildOrderWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	return parseExchangeStatuses(raw, "order")
}

func parseModifyResponse(raw []byte, fallbackOID uint64) (ExchangeSubmissionResult, error) {
	var env struct {
		Status   string          `json:"status"`
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Status == "ok" {
		var def struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(env.Response, &def) == nil && def.Type == "default" {
			return ExchangeSubmissionResult{State: "ok", OrderID: fallbackOID}, nil
		}
	}
	res, err := parseExchangeStatuses(raw, "modify")
	if err == nil && res.OrderID == 0 {
		res.OrderID = fallbackOID
	}
	return res, err
}

// SubmitSignedModify submits a signed native modify-by-oid L1 action to POST /exchange.
func (c *Client) SubmitSignedModify(ctx context.Context, intent venuecrypto.HyperliquidModifyIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (ExchangeSubmissionResult, error) {
	if err := c.canSubmit(intent.Order.Network); err != nil {
		return ExchangeSubmissionResult{}, err
	}
	body, err := BuildModifyWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", OrderID: intent.OrderID, Message: err.Error()}, err
	}
	return parseModifyResponse(raw, intent.OrderID)
}

// SubmitSignedCancel fails closed unless this Client permits submission on intent.Network.
func (c *Client) SubmitSignedCancel(ctx context.Context, intent venuecrypto.HyperliquidCancelIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (ExchangeSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return ExchangeSubmissionResult{}, err
	}
	body, err := BuildCancelWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	return parseExchangeStatuses(raw, "cancel")
}

func parseUpdateLeverageResponse(raw []byte) (ExchangeSubmissionResult, error) {
	var resp struct {
		Status   string          `json:"status"`
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: "malformed updateLeverage response"}, err
	}
	if resp.Status != "ok" {
		msg := fmt.Sprintf("updateLeverage status %q", resp.Status)
		var textResp string
		if json.Unmarshal(resp.Response, &textResp) == nil && textResp != "" {
			msg = textResp
		}
		return ExchangeSubmissionResult{State: "rejected", Message: msg}, errors.New(msg)
	}
	var errCheck struct {
		Data *struct {
			Statuses []struct {
				Error string `json:"error"`
			} `json:"statuses"`
		} `json:"data"`
	}
	if json.Unmarshal(resp.Response, &errCheck) == nil && errCheck.Data != nil {
		for _, st := range errCheck.Data.Statuses {
			if st.Error != "" {
				return ExchangeSubmissionResult{State: "rejected", Message: st.Error}, errors.New(st.Error)
			}
		}
	}
	return ExchangeSubmissionResult{State: "ok"}, nil
}

// SubmitSignedUpdateLeverage fails closed unless this Client permits submission on intent.Network.
func (c *Client) SubmitSignedUpdateLeverage(ctx context.Context, intent venuecrypto.HyperliquidUpdateLeverageIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (ExchangeSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return ExchangeSubmissionResult{}, err
	}
	body, err := BuildUpdateLeverageWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	return parseUpdateLeverageResponse(raw)
}

func subtractDecimalStrings(origRaw, remRaw string) (string, bool) {
	origStr := strings.TrimSpace(origRaw)
	remStr := strings.TrimSpace(remRaw)
	if origStr == "" || remStr == "" {
		return "", false
	}
	origRat, ok1 := new(big.Rat).SetString(origStr)
	remRat, ok2 := new(big.Rat).SetString(remStr)
	if !ok1 || !ok2 {
		return "", false
	}
	diff := new(big.Rat).Sub(origRat, remRat)
	if diff.Sign() <= 0 {
		return "0", true
	}
	scale := 0
	for _, s := range []string{origStr, remStr} {
		if dot := strings.IndexByte(s, '.'); dot >= 0 {
			if frac := len(s) - dot - 1; frac > scale {
				scale = frac
			}
		}
	}
	if scale < 8 {
		scale = 8
	}
	out := diff.FloatString(scale)
	if strings.ContainsRune(out, '.') {
		out = strings.TrimRight(out, "0")
		out = strings.TrimSuffix(out, ".")
	}
	return out, true
}

func parseOrderStatusResponse(raw []byte, fallbackOID uint64, fallbackCloid string) (ExchangeSubmissionResult, error) {
	var resp struct {
		Status string `json:"status"`
		Order  *struct {
			Status string `json:"status"`
			Order  struct {
				Oid    uint64 `json:"oid"`
				Sz     string `json:"sz"`
				OrigSz string `json:"origSz"`
				Limit  string `json:"limitPx"`
				Cloid  string `json:"cloid"`
			} `json:"order"`
		} `json:"order"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return ExchangeSubmissionResult{State: "unknown", OrderID: fallbackOID, ClientOrderID: fallbackCloid, Message: "malformed orderStatus"}, err
	}
	if resp.Status != "order" || resp.Order == nil {
		return ExchangeSubmissionResult{State: "unknown", OrderID: fallbackOID, ClientOrderID: fallbackCloid, Message: "order not indexed"}, nil
	}
	state := "unknown"
	switch resp.Order.Status {
	case "open":
		state = "resting"
	case "filled":
		state = "filled"
	case "canceled", "rejected", "marginCanceled":
		state = "cancelled"
		if resp.Order.Status == "rejected" {
			state = "rejected"
		}
	}
	oid := resp.Order.Order.Oid
	if oid == 0 {
		oid = fallbackOID
	}
	cloid := resp.Order.Order.Cloid
	if cloid == "" {
		cloid = fallbackCloid
	}
	filledSize := strings.TrimSpace(resp.Order.Order.Sz)
	if strings.TrimSpace(resp.Order.Order.OrigSz) != "" {
		if computed, ok := subtractDecimalStrings(resp.Order.Order.OrigSz, resp.Order.Order.Sz); ok {
			filledSize = computed
		}
	}
	return ExchangeSubmissionResult{
		State:         state,
		OrderID:       oid,
		ClientOrderID: cloid,
		FilledSize:    filledSize,
		AvgPrice:      resp.Order.Order.Limit,
	}, nil
}

// ReconcileOrder queries POST /info orderStatus by numeric orderId to resolve uncertain submissions.
func (c *Client) ReconcileOrder(ctx context.Context, address string, orderID uint64) (ExchangeSubmissionResult, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	if orderID == 0 {
		return ExchangeSubmissionResult{}, errors.New("reconcile requires non-zero orderId")
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type": "orderStatus",
		"user": canon,
		"oid":  orderID,
	})
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", OrderID: orderID, Message: err.Error()}, err
	}
	return parseOrderStatusResponse(raw, orderID, "")
}

// ReconcileOrderByCloid queries POST /info orderStatus by 16-byte hex cloid when numeric orderId is unknown.
func (c *Client) ReconcileOrderByCloid(ctx context.Context, address, cloid string) (ExchangeSubmissionResult, error) {
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	canonCloid := strings.ToLower(strings.TrimSpace(cloid))
	if !strings.HasPrefix(canonCloid, "0x") || len(canonCloid) != 34 {
		return ExchangeSubmissionResult{}, errors.New("reconcile requires 16-byte 0x cloid")
	}
	if rawHex, err := hex.DecodeString(canonCloid[2:]); err != nil || len(rawHex) != 16 {
		return ExchangeSubmissionResult{}, errors.New("reconcile requires valid 16-byte hex cloid")
	}
	raw, err := c.postJSON(ctx, "/info", map[string]any{
		"type": "orderStatus",
		"user": canon,
		"oid":  canonCloid,
	})
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", ClientOrderID: canonCloid, Message: err.Error()}, err
	}
	return parseOrderStatusResponse(raw, 0, canonCloid)
}

func wrapSignedExchangeBody(actionObj map[string]any, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	if signed == nil {
		return nil, errors.New("signed EIP-712 action required")
	}
	body := map[string]any{
		"action": actionObj,
		"nonce":  signed.Nonce,
		"signature": map[string]any{
			"r": signed.SignatureR,
			"s": signed.SignatureS,
			"v": signed.SignatureV,
		},
	}
	if strings.TrimSpace(vaultAddress) != "" {
		canonVault, err := venuecrypto.ValidateEthereumAddress(vaultAddress)
		if err != nil {
			return nil, err
		}
		body["vaultAddress"] = canonVault
	}
	return body, nil
}

// BuildBatchOrderWirePayload builds POST /exchange JSON for 1..20 batch orders (normalTpsl/scale).
func BuildBatchOrderWirePayload(intent venuecrypto.HyperliquidBatchOrderIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	if len(intent.Orders) == 0 {
		return nil, errors.New("batch order requires at least 1 order")
	}
	orders := make([]any, 0, len(intent.Orders))
	for _, leg := range intent.Orders {
		obj, err := buildOrderWireObj(leg)
		if err != nil {
			return nil, err
		}
		orders = append(orders, obj)
	}
	grouping := intent.Grouping
	if grouping == "" {
		grouping = "na"
	}
	actionObj := map[string]any{
		"type":     "order",
		"orders":   orders,
		"grouping": grouping,
	}
	if strings.TrimSpace(intent.BuilderAddress) != "" && intent.BuilderFeeTenthsBps > 0 {
		canonBuilder, bErr := venuecrypto.ValidateEthereumAddress(intent.BuilderAddress)
		if bErr != nil {
			return nil, bErr
		}
		if intent.BuilderFeeTenthsBps > 100 {
			return nil, errors.New("builderFeeTenthsBps exceeds Hyperliquid 0.10% perp cap (100)")
		}
		actionObj["builder"] = map[string]any{
			"b": strings.ToLower(canonBuilder),
			"f": intent.BuilderFeeTenthsBps,
		}
	}
	return wrapSignedExchangeBody(actionObj, signed, vaultAddress)
}

// BuildBatchModifyWirePayload builds POST /exchange JSON for native batchModify.
func BuildBatchModifyWirePayload(intent venuecrypto.HyperliquidBatchModifyIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	if len(intent.Modifies) == 0 {
		return nil, errors.New("batchModify requires at least 1 modify")
	}
	modifies := make([]any, 0, len(intent.Modifies))
	for _, m := range intent.Modifies {
		if m.OrderID == 0 {
			return nil, errors.New("batchModify requires non-zero orderId")
		}
		if strings.TrimSpace(m.Order.BuilderAddress) != "" || m.Order.BuilderFeeTenthsBps > 0 {
			return nil, errors.New("batchModify payload cannot include builder fee fields")
		}
		obj, err := buildOrderWireObj(m.Order)
		if err != nil {
			return nil, err
		}
		modifies = append(modifies, map[string]any{
			"oid":   m.OrderID,
			"order": obj,
		})
	}
	return wrapSignedExchangeBody(map[string]any{
		"type":     "batchModify",
		"modifies": modifies,
	}, signed, vaultAddress)
}

// BuildBatchCancelWirePayload builds POST /exchange JSON for multi-order cancels.
func BuildBatchCancelWirePayload(intent venuecrypto.HyperliquidBatchCancelIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	if len(intent.Cancels) == 0 {
		return nil, errors.New("batchCancel requires at least 1 cancel")
	}
	cancels := make([]any, 0, len(intent.Cancels))
	for _, cItem := range intent.Cancels {
		if cItem.OrderID == 0 {
			return nil, errors.New("cancel requires non-zero orderId")
		}
		cancels = append(cancels, map[string]any{
			"a": cItem.AssetIndex,
			"o": cItem.OrderID,
		})
	}
	return wrapSignedExchangeBody(map[string]any{
		"type":    "cancel",
		"cancels": cancels,
	}, signed, vaultAddress)
}

// BuildUpdateIsolatedMarginWirePayload builds POST /exchange JSON for updateIsolatedMargin.
func BuildUpdateIsolatedMarginWirePayload(intent venuecrypto.HyperliquidUpdateIsolatedMarginIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	return wrapSignedExchangeBody(map[string]any{
		"type":  "updateIsolatedMargin",
		"asset": intent.AssetIndex,
		"isBuy": intent.IsBuy,
		"ntli":  intent.DeltaMicroUSD,
	}, signed, vaultAddress)
}

// BuildTwapOrderWirePayload builds POST /exchange JSON for native twapOrder.
func BuildTwapOrderWirePayload(intent venuecrypto.HyperliquidTwapOrderIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	sz, err := venuecrypto.NormalizeHyperliquidDecimal(intent.Size)
	if err != nil {
		return nil, err
	}
	return wrapSignedExchangeBody(map[string]any{
		"type": "twapOrder",
		"twap": map[string]any{
			"a": intent.AssetIndex,
			"b": intent.IsBuy,
			"s": sz,
			"r": intent.ReduceOnly,
			"m": intent.DurationMinutes,
			"t": intent.Randomize,
		},
	}, signed, vaultAddress)
}

// BuildTwapCancelWirePayload builds POST /exchange JSON for native twapCancel.
func BuildTwapCancelWirePayload(intent venuecrypto.HyperliquidTwapCancelIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	return wrapSignedExchangeBody(map[string]any{
		"type": "twapCancel",
		"a":    intent.AssetIndex,
		"t":    intent.TwapID,
	}, signed, vaultAddress)
}

// BuildScheduleCancelWirePayload builds POST /exchange JSON for scheduleCancel.
func BuildScheduleCancelWirePayload(intent venuecrypto.HyperliquidScheduleCancelIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (map[string]any, error) {
	action := map[string]any{
		"type": "scheduleCancel",
	}
	if intent.TimeMs > 0 {
		action["time"] = intent.TimeMs
	}
	return wrapSignedExchangeBody(action, signed, vaultAddress)
}

func parseBatchExchangeStatuses(raw []byte) (BatchOrderSubmissionResult, error) {
	var envelope struct {
		Status   string          `json:"status"`
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return BatchOrderSubmissionResult{State: "unknown", Message: "malformed exchange response"}, err
	}
	if envelope.Status != "ok" {
		msg := fmt.Sprintf("exchange status %q", envelope.Status)
		var text string
		if json.Unmarshal(envelope.Response, &text) == nil && text != "" {
			msg = text
		}
		return BatchOrderSubmissionResult{State: "rejected", Message: msg}, fmt.Errorf("hyperliquid rejected: %s", msg)
	}
	var payload *struct {
		Type string `json:"type"`
		Data *struct {
			Statuses []json.RawMessage `json:"statuses"`
		} `json:"data"`
	}
	if err := json.Unmarshal(envelope.Response, &payload); err == nil && payload != nil && payload.Type == "default" {
		return BatchOrderSubmissionResult{State: "ok"}, nil
	}
	if payload == nil || payload.Data == nil || len(payload.Data.Statuses) == 0 {
		return BatchOrderSubmissionResult{State: "ok"}, nil
	}
	out := BatchOrderSubmissionResult{
		State:    "ok",
		Statuses: make([]ExchangeSubmissionResult, 0, len(payload.Data.Statuses)),
	}
	for _, rawStatus := range payload.Data.Statuses {
		var strStatus string
		if json.Unmarshal(rawStatus, &strStatus) == nil {
			trimmed := strings.TrimSpace(strStatus)
			if trimmed == "waitingForFill" || trimmed == "waitingForTrigger" {
				out.Statuses = append(out.Statuses, ExchangeSubmissionResult{State: "pending", Message: trimmed})
			} else if strings.EqualFold(trimmed, "success") {
				out.Statuses = append(out.Statuses, ExchangeSubmissionResult{State: "cancelled", Message: "success"})
			} else {
				out.Statuses = append(out.Statuses, ExchangeSubmissionResult{State: "rejected", Message: trimmed})
			}
			continue
		}
		var st struct {
			Resting *struct {
				Oid uint64 `json:"oid"`
			} `json:"resting"`
			Filled *struct {
				Oid     uint64 `json:"oid"`
				TotalSz string `json:"totalSz"`
				AvgPx   string `json:"avgPx"`
			} `json:"filled"`
			Error string `json:"error"`
		}
		if json.Unmarshal(rawStatus, &st) != nil {
			out.Statuses = append(out.Statuses, ExchangeSubmissionResult{State: "unknown"})
			continue
		}
		switch {
		case st.Error != "":
			out.Statuses = append(out.Statuses, ExchangeSubmissionResult{State: "rejected", Message: st.Error})
		case st.Filled != nil:
			out.Statuses = append(out.Statuses, ExchangeSubmissionResult{State: "filled", OrderID: st.Filled.Oid, FilledSize: st.Filled.TotalSz, AvgPrice: st.Filled.AvgPx})
		case st.Resting != nil:
			out.Statuses = append(out.Statuses, ExchangeSubmissionResult{State: "resting", OrderID: st.Resting.Oid})
		default:
			out.Statuses = append(out.Statuses, ExchangeSubmissionResult{State: "ok"})
		}
	}
	return out, nil
}

// SubmitSignedBatchOrder submits 1..20 atomic orders (normalTpsl/scale) to POST /exchange.
func (c *Client) SubmitSignedBatchOrder(ctx context.Context, intent venuecrypto.HyperliquidBatchOrderIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (BatchOrderSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return BatchOrderSubmissionResult{}, err
	}
	body, err := BuildBatchOrderWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return BatchOrderSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return BatchOrderSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	return parseBatchExchangeStatuses(raw)
}

// SubmitSignedBatchModify submits 1..20 order modifications to POST /exchange.
func (c *Client) SubmitSignedBatchModify(ctx context.Context, intent venuecrypto.HyperliquidBatchModifyIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (BatchOrderSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return BatchOrderSubmissionResult{}, err
	}
	body, err := BuildBatchModifyWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return BatchOrderSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return BatchOrderSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	return parseBatchExchangeStatuses(raw)
}

// SubmitSignedBatchCancel submits up to 50 order cancellations to POST /exchange.
func (c *Client) SubmitSignedBatchCancel(ctx context.Context, intent venuecrypto.HyperliquidBatchCancelIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (BatchOrderSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return BatchOrderSubmissionResult{}, err
	}
	body, err := BuildBatchCancelWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return BatchOrderSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return BatchOrderSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	return parseBatchExchangeStatuses(raw)
}

// SubmitSignedUpdateIsolatedMargin submits updateIsolatedMargin to POST /exchange.
func (c *Client) SubmitSignedUpdateIsolatedMargin(ctx context.Context, intent venuecrypto.HyperliquidUpdateIsolatedMarginIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (ExchangeSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return ExchangeSubmissionResult{}, err
	}
	body, err := BuildUpdateIsolatedMarginWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	return parseUpdateLeverageResponse(raw)
}

// SubmitSignedTwapOrder submits twapOrder to POST /exchange and extracts the running twapId.
func (c *Client) SubmitSignedTwapOrder(ctx context.Context, intent venuecrypto.HyperliquidTwapOrderIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (ExchangeSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return ExchangeSubmissionResult{}, err
	}
	body, err := BuildTwapOrderWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	var env struct {
		Status   string          `json:"status"`
		Response json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: "malformed twapOrder response"}, err
	}
	if env.Status != "ok" {
		msg := fmt.Sprintf("twapOrder status %q", env.Status)
		var text string
		if json.Unmarshal(env.Response, &text) == nil && text != "" {
			msg = text
		}
		return ExchangeSubmissionResult{State: "rejected", Message: msg}, errors.New(msg)
	}
	var payload struct {
		Data *struct {
			Status *struct {
				Running *struct {
					TwapID uint64 `json:"twapId"`
				} `json:"running"`
				Error string `json:"error"`
			} `json:"status"`
		} `json:"data"`
	}
	if json.Unmarshal(env.Response, &payload) == nil && payload.Data != nil && payload.Data.Status != nil {
		if payload.Data.Status.Error != "" {
			return ExchangeSubmissionResult{State: "rejected", Message: payload.Data.Status.Error}, errors.New(payload.Data.Status.Error)
		}
		if payload.Data.Status.Running != nil {
			return ExchangeSubmissionResult{State: "running", TwapID: payload.Data.Status.Running.TwapID}, nil
		}
	}
	return ExchangeSubmissionResult{State: "running"}, nil
}

// SubmitSignedTwapCancel submits twapCancel to POST /exchange.
func (c *Client) SubmitSignedTwapCancel(ctx context.Context, intent venuecrypto.HyperliquidTwapCancelIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (ExchangeSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return ExchangeSubmissionResult{}, err
	}
	body, err := BuildTwapCancelWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	res, err := parseUpdateLeverageResponse(raw)
	if err == nil {
		res.State = "cancelled"
		res.TwapID = intent.TwapID
	}
	return res, err
}

// SubmitSignedScheduleCancel submits scheduleCancel to POST /exchange.
func (c *Client) SubmitSignedScheduleCancel(ctx context.Context, intent venuecrypto.HyperliquidScheduleCancelIntent, signed *venuecrypto.HyperliquidSignedAction, vaultAddress string) (ExchangeSubmissionResult, error) {
	if err := c.canSubmit(intent.Network); err != nil {
		return ExchangeSubmissionResult{}, err
	}
	body, err := BuildScheduleCancelWirePayload(intent, signed, vaultAddress)
	if err != nil {
		return ExchangeSubmissionResult{}, err
	}
	raw, err := c.postExchange(ctx, body)
	if err != nil {
		return ExchangeSubmissionResult{State: "unknown", Message: err.Error()}, err
	}
	return parseUpdateLeverageResponse(raw)
}

func userSignedChainParams(network string) (string, string, int) {
	if strings.EqualFold(strings.TrimSpace(network), "testnet") {
		return "Testnet", "0x66eee", 421614
	}
	return "Mainnet", "0xa4b1", 42161
}

// BuildUsdClassTransferPayload builds the POST /exchange action payload for Perp <-> Spot USDC transfers.
func BuildUsdClassTransferPayload(network, amount string, toPerp bool, nonce uint64) (map[string]any, error) {
	amtNorm, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(amount))
	if err != nil {
		return nil, err
	}
	chain, sigChainID, _ := userSignedChainParams(network)
	return map[string]any{
		"type":             "usdClassTransfer",
		"hyperliquidChain": chain,
		"signatureChainId": sigChainID,
		"amount":           amtNorm,
		"toPerp":           toPerp,
		"nonce":            nonce,
	}, nil
}

// BuildUsdClassTransferTypedData returns EIP-712 typed data JSON for browser/EVM wallet signing of usdClassTransfer.
func BuildUsdClassTransferTypedData(network, amount string, toPerp bool, nonce uint64) (map[string]any, error) {
	amtNorm, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(amount))
	if err != nil {
		return nil, err
	}
	chain, _, chainID := userSignedChainParams(network)
	return map[string]any{
		"domain": map[string]any{
			"name":              "HyperliquidSignTransaction",
			"version":           "1",
			"chainId":           chainID,
			"verifyingContract": "0x0000000000000000000000000000000000000000",
		},
		"primaryType": "HyperliquidTransaction:UsdClassTransfer",
		"types": map[string]any{
			"EIP712Domain": []map[string]string{
				{"name": "name", "type": "string"},
				{"name": "version", "type": "string"},
				{"name": "chainId", "type": "uint256"},
				{"name": "verifyingContract", "type": "address"},
			},
			"HyperliquidTransaction:UsdClassTransfer": []map[string]string{
				{"name": "hyperliquidChain", "type": "string"},
				{"name": "amount", "type": "string"},
				{"name": "toPerp", "type": "bool"},
				{"name": "nonce", "type": "uint64"},
			},
		},
		"message": map[string]any{
			"hyperliquidChain": chain,
			"amount":           amtNorm,
			"toPerp":           toPerp,
			"nonce":            nonce,
		},
	}, nil
}

// SubmitUsdClassTransfer submits a signed EIP-712 usdClassTransfer action to POST /exchange.
func (c *Client) SubmitUsdClassTransfer(ctx context.Context, network, amount string, toPerp bool, nonce uint64, rHex, sHex string, v uint8) error {
	if err := c.canSubmit(network); err != nil {
		return err
	}
	action, err := BuildUsdClassTransferPayload(network, amount, toPerp, nonce)
	if err != nil {
		return err
	}
	if v == 0 || v == 1 {
		v += 27
	}
	raw, err := c.postJSON(ctx, "/exchange", map[string]any{
		"action": action,
		"nonce":  nonce,
		"signature": map[string]any{
			"r": rHex,
			"s": sHex,
			"v": v,
		},
	})
	if err != nil {
		return err
	}
	_, err = parseUpdateLeverageResponse(raw)
	return err
}

// BuildApproveAgentPayload builds the POST /exchange action payload for approveAgent.
func BuildApproveAgentPayload(network, agentAddress, agentName string, nonce uint64) (map[string]any, error) {
	canonAgent, err := venuecrypto.ValidateEthereumAddress(agentAddress)
	if err != nil {
		return nil, err
	}
	chain, sigChainID, _ := userSignedChainParams(network)
	action := map[string]any{
		"type":             "approveAgent",
		"hyperliquidChain": chain,
		"signatureChainId": sigChainID,
		"agentAddress":     strings.ToLower(canonAgent),
		"nonce":            nonce,
	}
	if strings.TrimSpace(agentName) != "" {
		action["agentName"] = strings.TrimSpace(agentName)
	}
	return action, nil
}

// BuildApproveAgentTypedData returns EIP-712 typed data JSON for browser/EVM wallet signing of approveAgent.
func BuildApproveAgentTypedData(network, agentAddress, agentName string, nonce uint64) (map[string]any, error) {
	canonAgent, err := venuecrypto.ValidateEthereumAddress(agentAddress)
	if err != nil {
		return nil, err
	}
	chain, _, chainID := userSignedChainParams(network)
	return map[string]any{
		"domain": map[string]any{
			"name":              "HyperliquidSignTransaction",
			"version":           "1",
			"chainId":           chainID,
			"verifyingContract": "0x0000000000000000000000000000000000000000",
		},
		"primaryType": "HyperliquidTransaction:ApproveAgent",
		"types": map[string]any{
			"EIP712Domain": []map[string]string{
				{"name": "name", "type": "string"},
				{"name": "version", "type": "string"},
				{"name": "chainId", "type": "uint256"},
				{"name": "verifyingContract", "type": "address"},
			},
			"HyperliquidTransaction:ApproveAgent": []map[string]string{
				{"name": "hyperliquidChain", "type": "string"},
				{"name": "agentAddress", "type": "address"},
				{"name": "agentName", "type": "string"},
				{"name": "nonce", "type": "uint64"},
			},
		},
		"message": map[string]any{
			"hyperliquidChain": chain,
			"agentAddress":     strings.ToLower(canonAgent),
			"agentName":        strings.TrimSpace(agentName),
			"nonce":            nonce,
		},
	}, nil
}

// SubmitApproveAgent submits a signed EIP-712 approveAgent action to POST /exchange.
func (c *Client) SubmitApproveAgent(ctx context.Context, network, agentAddress, agentName string, nonce uint64, rHex, sHex string, v uint8) error {
	if err := c.canSubmit(network); err != nil {
		return err
	}
	action, err := BuildApproveAgentPayload(network, agentAddress, agentName, nonce)
	if err != nil {
		return err
	}
	if v == 0 || v == 1 {
		v += 27
	}
	raw, err := c.postJSON(ctx, "/exchange", map[string]any{
		"action": action,
		"nonce":  nonce,
		"signature": map[string]any{
			"r": rHex,
			"s": sHex,
			"v": v,
		},
	})
	if err != nil {
		return err
	}
	_, err = parseUpdateLeverageResponse(raw)
	return err
}

// BuildWithdrawPayload builds the POST /exchange action payload for Hyperliquid L1 withdraw3.
func BuildWithdrawPayload(network, destination, amount string, timeMs uint64) (map[string]any, error) {
	canonDest, err := venuecrypto.ValidateEthereumAddress(destination)
	if err != nil {
		return nil, err
	}
	amtNorm, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(amount))
	if err != nil {
		return nil, err
	}
	chain, sigChainID, _ := userSignedChainParams(network)
	return map[string]any{
		"type":             "withdraw3",
		"hyperliquidChain": chain,
		"signatureChainId": sigChainID,
		"destination":      strings.ToLower(canonDest),
		"amount":           amtNorm,
		"time":             timeMs,
	}, nil
}

// BuildWithdrawTypedData returns EIP-712 typed data JSON for browser/EVM wallet signing of withdraw3.
func BuildWithdrawTypedData(network, destination, amount string, timeMs uint64) (map[string]any, error) {
	canonDest, err := venuecrypto.ValidateEthereumAddress(destination)
	if err != nil {
		return nil, err
	}
	amtNorm, err := venuecrypto.NormalizeHyperliquidDecimal(strings.TrimSpace(amount))
	if err != nil {
		return nil, err
	}
	chain, _, chainID := userSignedChainParams(network)
	return map[string]any{
		"domain": map[string]any{
			"name":              "HyperliquidSignTransaction",
			"version":           "1",
			"chainId":           chainID,
			"verifyingContract": "0x0000000000000000000000000000000000000000",
		},
		"primaryType": "HyperliquidTransaction:Withdraw",
		"types": map[string]any{
			"EIP712Domain": []map[string]string{
				{"name": "name", "type": "string"},
				{"name": "version", "type": "string"},
				{"name": "chainId", "type": "uint256"},
				{"name": "verifyingContract", "type": "address"},
			},
			"HyperliquidTransaction:Withdraw": []map[string]string{
				{"name": "hyperliquidChain", "type": "string"},
				{"name": "destination", "type": "string"},
				{"name": "amount", "type": "string"},
				{"name": "time", "type": "uint64"},
			},
		},
		"message": map[string]any{
			"hyperliquidChain": chain,
			"destination":      strings.ToLower(canonDest),
			"amount":           amtNorm,
			"time":             timeMs,
		},
	}, nil
}

// SubmitWithdraw submits a signed EIP-712 Hyperliquid L1 withdraw3 action to POST /exchange.
func (c *Client) SubmitWithdraw(ctx context.Context, network, destination, amount string, timeMs uint64, rHex, sHex string, v uint8) error {
	if err := c.canSubmit(network); err != nil {
		return err
	}
	action, err := BuildWithdrawPayload(network, destination, amount, timeMs)
	if err != nil {
		return err
	}
	if v == 0 || v == 1 {
		v += 27
	}
	raw, err := c.postJSON(ctx, "/exchange", map[string]any{
		"action": action,
		"nonce":  timeMs,
		"signature": map[string]any{
			"r": rHex,
			"s": sHex,
			"v": v,
		},
	})
	if err != nil {
		return err
	}
	_, err = parseUpdateLeverageResponse(raw)
	return err
}

// A flat account has no position row, so read the asset's actual leverage.
func (c *Client) CheckTestnetMargin(ctx context.Context, address, symbol string) error {
	if c.Network() != "testnet" {
		return errors.New("expected Hyperliquid Testnet")
	}
	canon, err := venuecrypto.ValidateEthereumAddress(address)
	if err != nil {
		return err
	}
	raw, err := c.postJSON(ctx, "/info", map[string]string{"type": "activeAssetData", "user": canon, "coin": symbol})
	if err != nil {
		return err
	}
	var data struct {
		Leverage struct {
			Type  string
			Value int
		}
	}
	if json.Unmarshal(raw, &data) != nil || data.Leverage.Type != "isolated" || data.Leverage.Value != 1 {
		return errors.New("verify 1× isolated on Hyperliquid Testnet")
	}
	return nil
}
