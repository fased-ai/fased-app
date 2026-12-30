package marketdata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	defaultRequestTimeout = 10 * time.Second
	maxUpstreamBodyBytes  = 4 << 20 // 4 MiB hard cap per upstream response (Testnet spotMetaAndAssetCtxs > 1 MiB).
	secEDGARUserAgent     = "FasedMarketData/1.0 (desktop@fased.local)"
	defaultUserAgent      = "fased-marketdata/1.0"
)

var allowedUpstreamHosts = map[string]bool{
	"api.hyperliquid.xyz":         true,
	"api.hyperliquid-testnet.xyz": true,
	"stats-data.hyperliquid.xyz":  true,
	"api.binance.com":             true,
	"fapi.binance.com":            true,
	"data-api.binance.vision":     true,
	"api.bybit.com":               true,
	"api.kraken.com":              true,
	"futures.kraken.com":          true,
	"www.okx.com":                 true,
	"api.exchange.coinbase.com":   true,
	"www.bitstamp.net":            true,
	"api.gemini.com":              true,
	"www.deribit.com":             true,
	"data.alpaca.markets":         true,
	"api.geckoterminal.com":       true,
	"api.dexscreener.com":         true,
	"public-api.birdeye.so":       true,
	"pro-api.coingecko.com":       true,
	"api.mobula.io":               true,
	"fred.stlouisfed.org":         true,
	"data.sec.gov":                true,
	"www.sec.gov":                 true,
	"api.llama.fi":                true,
	"stablecoins.llama.fi":        true,
	"nfs.faireconomy.media":       true,
	"api.rugcheck.xyz":            true,
	"api.gopluslabs.io":           true,
	"finnhub.io":                  true,
	"cryptopanic.com":             true,
	"api.tradingeconomics.com":    true,
	"mainnet.zklighter.elliot.ai": true,
	"api.testnet.lighter.xyz":     true,
	"query1.finance.yahoo.com":    true,
	"datapi.jup.ag":               true,
	"publicreporting.cftc.gov":    true,
	"home.treasury.gov":           true,
	"farside.co.uk":               true,
	"mempool.space":               true,
	"api.blockchain.info":         true,
	"api.gateio.ws":               true,
}

var allowedUpstreamWSHosts = map[string]bool{
	"api.hyperliquid.xyz":           true,
	"api.hyperliquid-testnet.xyz":   true,
	"data-stream.binance.vision":    true,
	"stream.binance.com":            true,
	"fstream.binance.com":           true,
	"stream.bybit.com":              true,
	"ws.okx.com":                    true,
	"www.deribit.com":               true,
	"ws.kraken.com":                 true,
	"ws-feed.exchange.coinbase.com": true,
	"mainnet.zklighter.elliot.ai":   true,
	"api.testnet.lighter.xyz":       true,
}

var cgnatPrefix = mustParseCIDR("100.64.0.0/10")

func mustParseCIDR(cidr string) *net.IPNet {
	_, parsed, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(err)
	}
	return parsed
}

// isPublicUnicastIP enforces global unicast routing and rejects loopback,
// RFC1918 private networks, link-local, multicast, and Tailscale CGNAT ranges.
func isPublicUnicastIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
		if cgnatPrefix.Contains(ip) {
			return false
		}
		if ip[0] == 198 && (ip[1] == 18 || ip[1] == 19) {
			return false // RFC 2544 benchmarking block.
		}
		if ip[0] == 192 && ip[1] == 0 && ip[2] == 2 {
			return false // TEST-NET-1.
		}
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsPrivate() {
		return false
	}
	return ip.IsGlobalUnicast()
}

func interleavePublicIPs(addrs []net.IPAddr) []net.IPAddr {
	var v4s, v6s []net.IPAddr
	for _, a := range addrs {
		if !isPublicUnicastIP(a.IP) {
			continue
		}
		if a.IP.To4() != nil {
			v4s = append(v4s, a)
		} else {
			v6s = append(v6s, a)
		}
	}
	out := make([]net.IPAddr, 0, len(v4s)+len(v6s))
	for i := 0; i < len(v4s) || i < len(v6s); i++ {
		if i < len(v4s) {
			out = append(out, v4s[i])
		}
		if i < len(v6s) {
			out = append(out, v6s[i])
		}
	}
	return out
}

// RateLimitError reports a provider cooldown or local capacity limit.
type RateLimitError struct {
	Host       string
	RetryAfter time.Duration
	local      bool
}

func (e *RateLimitError) Error() string {
	if e == nil {
		return "upstream rate limited"
	}
	secs := int(math.Ceil(e.RetryAfter.Seconds()))
	if secs < 1 {
		secs = 1
	}
	return fmt.Sprintf("upstream %s rate-limited (retry after %ds)", e.Host, secs)
}

// upstreamClient wraps an SSRF-safe, redirect-disabled, TLS 1.2+ HTTP client.
type upstreamClient struct {
	http          *http.Client
	poolCache     *ttlCache[string]
	poolFlight    *callGroup
	cooldownMu    sync.Mutex
	cooldownUntil map[string]time.Time
	charges       map[string][]time.Time
	admit         func(string, string, string, int64) error
	lighterMu     sync.RWMutex
	lighterIDs    map[string]map[string]int
	lighterAt     map[string]time.Time
	telemetry     *venueTelemetryStore
	now           func() time.Time
}

func newUpstreamClient(override http.RoundTripper) *upstreamClient {
	transport := override
	if transport == nil {
		transport = netguard.NewSafeTransport(netguard.Options{
			DialTimeout:           5 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 8 * time.Second,
			MaxIdleConns:          16,
		})
	}
	return &upstreamClient{
		http: &http.Client{
			Transport:     transport,
			Timeout:       defaultRequestTimeout,
			CheckRedirect: netguard.RefuseRedirects,
		},
		poolCache:     newTTLCache[string](256, nil),
		poolFlight:    newCallGroup(),
		cooldownUntil: make(map[string]time.Time), charges: map[string][]time.Time{},
		lighterIDs: make(map[string]map[string]int),
		lighterAt:  make(map[string]time.Time),
		telemetry:  newVenueTelemetryStore(time.Now),
		now:        time.Now,
	}
}

func (c *upstreamClient) activeCooldownsByPlugin() map[string]int {
	out := map[string]int{}
	if c == nil {
		return out
	}
	now := c.nowTime()
	c.cooldownMu.Lock()
	defer c.cooldownMu.Unlock()
	for host, until := range c.cooldownUntil {
		rem := int(math.Ceil(until.Sub(now).Seconds()))
		if rem <= 0 {
			continue
		}
		id := hostToPluginID(host)
		if rem > out[id] {
			out[id] = rem
		}
	}
	return out
}

// Show the busiest rolling window, never add unrelated networks together.
func (c *upstreamClient) minuteUsage(out map[string]VenueTelemetry) {
	c.cooldownMu.Lock()
	defer c.cooldownMu.Unlock()
	now := c.nowTime()
	for key, entries := range c.charges {
		host, _, endpoint := strings.Cut(key, "/")
		id, _, _, limit := marketCost(&url.URL{Host: host}, nil)
		if endpoint {
			limit = lighterRecentLimit
		}
		item, ok := out[id]
		if !ok || limit == 0 {
			continue
		}
		used := 0
		for _, expiry := range entries {
			if expiry.After(now) {
				used++
			}
		}
		if item.MinuteLimit == 0 || used*item.MinuteLimit > item.MinuteUsed*limit {
			item.MinuteUsed, item.MinuteLimit = used, limit
			out[id] = item
		}
	}
}

func (c *upstreamClient) nowTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Binance spot mirrors serve the same API. A 429 is not permission
// to try the other hostname. Keep separate networks independent.
func marketBucket(host string) string {
	if host == "data-api.binance.vision" {
		return "api.binance.com"
	}
	return host
}

func parseRetryAfterHeader(raw string, now time.Time) time.Duration {
	clean := strings.TrimSpace(raw)
	if n, err := strconv.ParseUint(clean, 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		if n > math.MaxInt64/uint64(time.Second) {
			return time.Duration(math.MaxInt64)
		}
		return max(5*time.Second, time.Duration(n)*time.Second)
	}
	if t, err := http.ParseTime(clean); err == nil {
		return max(5*time.Second, t.Sub(now))
	}
	return 30 * time.Second
}

func (c *upstreamClient) recordRateLimit(host, header string) *RateLimitError {
	c.cooldownMu.Lock()
	defer c.cooldownMu.Unlock()
	now := c.nowTime()
	key := marketBucket(host)
	d := max(parseRetryAfterHeader(header, now), c.cooldownUntil[key].Sub(now))
	c.cooldownUntil[key] = now.Add(d)
	return &RateLimitError{Host: host, RetryAfter: d}
}

func (c *upstreamClient) checkCooldown(host string) error {
	c.cooldownMu.Lock()
	defer c.cooldownMu.Unlock()
	return c.blocked(marketBucket(host), c.nowTime())
}
func (c *upstreamClient) blocked(host string, now time.Time) error {
	if d := c.cooldownUntil[host].Sub(now); d > 0 {
		return &RateLimitError{Host: host, RetryAfter: d}
	}
	return nil
}

type etfRequest struct{}
type displayRead struct{}

// Standard requests are also subject to the tighter Advanced endpoint limit.
const lighterRecentLimit = 24000 / 600

// Leave one maximum candle request and book read above the display ceiling.
// The management allowance is already excluded from the market data limit.
func displayLimit(id string, capacity int) int {
	switch id {
	case VenueHyperliquid:
		return capacity - (20 + 5000/60) - 2
	case VenueLighter:
		return capacity - 2
	}
	return capacity
}

// Price public requests before dispatch. Reserve by requested range even
// for failed or short responses. These units are not an exchange invoice.
func marketCost(u *url.URL, body []byte) (id, source string, weight, capacity int) {
	host := u.Hostname()
	id, source, weight = hostToPluginID(host), "market", 1
	switch id {
	case VenueHyperliquid:
		// Leave a cancellation and two state checks outside the data budget.
		capacity, weight = 1200-5, 20
		var info struct {
			Type string
			Req  struct {
				StartTime, EndTime int64
				Interval           string
			}
		}
		_ = json.Unmarshal(body, &info)
		switch info.Type {
		case "l2Book", "allMids", "clearinghouseState", "orderStatus", "spotClearinghouseState", "exchangeStatus":
			weight = 2
		case "userRole":
			weight = 60
		case "recentTrades", "fundingHistory":
			source, weight = "trades", 20+2000/20
		case "candleSnapshot":
			source = "ohlcv"
			r := info.Req
			step, err := IntervalSeconds(r.Interval)
			rows := int64(5000)
			if err == nil && step > 0 && r.StartTime > 0 && r.EndTime >= r.StartTime {
				rows = min(rows, (r.EndTime-r.StartTime)/(1000*step)+1)
			}
			weight += int(rows / 60)
		}
	case VenueLighter, VenueLighterTestnet:
		capacity = 60 - 3 // Public reads only. Reserve a cancellation and two state reads.
		if strings.HasSuffix(u.Path, "/candles") {
			source = "ohlcv"
		}
	case VenueBinance:
		capacity = 1200
		limit, _ := strconv.Atoi(u.Query().Get("limit"))
		futures := host == "fapi.binance.com"
		switch {
		case strings.HasSuffix(u.Path, "/klines"):
			source, weight = "ohlcv", 2
			if futures {
				switch {
				case limit > 1000:
					weight = 10
				case limit >= 500 || limit == 0:
					weight = 5
				case limit < 100:
					weight = 1
				}
			}
		case strings.HasSuffix(u.Path, "/depth"):
			weight = 5
			if limit > 100 {
				weight = 25
			}
			if futures && limit <= 50 {
				weight = 2
			}
		case strings.HasSuffix(u.Path, "/trades"):
			source, weight = "trades", 25
			if futures {
				weight = 5
			}
		case strings.HasSuffix(u.Path, "/ticker/24hr") && u.Query().Get("symbol") == "":
			weight = 80
			if futures {
				weight = 40
			}
		case strings.HasSuffix(u.Path, "/premiumIndex") && u.Query().Get("symbol") == "":
			weight = 10
		}
	case "solana":
		if host == "datapi.jup.ag" {
			id, source = "jupiter", "ohlcv"
		} else {
			id, capacity, source = "geckoterminal", 10, "dex_pools"
			if strings.Contains(u.Path, "/ohlcv/") {
				source = "ohlcv"
			} else if strings.HasSuffix(u.Path, "/trades") {
				source = "trades"
			}
		}
	case "dexscreener":
		source = "pools"
	case "birdeye", "mobula", "coingecko_pro":
		source = "ohlcv"
	case "cftc_cot", "us_treasury", "etf_flows", "btc_onchain":
		source = "intel"
	case "www.bitstamp.net":
		id = "bitstamp"
	case "api.gemini.com":
		id = "gemini_market"
	}
	return
}

var errMarketQuota = errors.New("API quota")

func retryBlocked(err error) bool {
	_, limited := errors.AsType[*RateLimitError](err)
	return errors.Is(err, errMarketQuota) || limited
}

func (c *upstreamClient) admitRequest(ctx context.Context, u *url.URL, body []byte) (int, error) {
	id, source, cost, capacity := marketCost(u, body)
	if id == "yahoo" && ctx.Value(etfRequest{}) == true {
		id, source = "etf_flows", "intel"
	}
	key := marketBucket(u.Hostname())
	c.cooldownMu.Lock()
	defer c.cooldownMu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	now := c.nowTime()
	if err := c.blocked(key, now); err != nil {
		return 0, err
	}
	if ctx.Value(displayRead{}) == true {
		capacity = displayLimit(id, capacity)
	}
	windows := [2]int{capacity}
	if id == VenueLighter && u.Path == "/api/v1/recentTrades" {
		windows[1] = lighterRecentLimit
	}
	keys := [2]string{key, key + "/recentTrades"}
	for i, limit := range windows {
		if limit == 0 {
			continue
		}
		entries := c.charges[keys[i]]
		for len(entries) > 0 && !entries[0].After(now) {
			entries = entries[1:]
		}
		c.charges[keys[i]] = entries
		if cost > limit {
			return 0, errMarketQuota
		}
		if excess := len(entries) + cost - limit; excess > 0 {
			return 0, &RateLimitError{Host: key, local: true, RetryAfter: entries[excess-1].Sub(now)}
		}
	}
	if c.admit != nil {
		if err := c.admit(id, source, u.Hostname(), int64(cost)); err != nil {
			return 0, fmt.Errorf("%s %w: %w", id, errMarketQuota, err)
		}
	}
	for i, limit := range windows {
		if limit == 0 {
			continue
		}
		for range cost {
			c.charges[keys[i]] = append(c.charges[keys[i]], now.Add(time.Minute))
		}
	}
	return cost, nil
}

func validateUpstreamWSURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid upstream WebSocket URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "wss") {
		return nil, fmt.Errorf("refusing non-WSS upstream scheme %q", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if !allowedUpstreamWSHosts[host] {
		return nil, fmt.Errorf("upstream WS host %q is not in marketdata allowlist", host)
	}
	return u, nil
}

func newUpstreamWSHttpClient() *http.Client {
	transport := netguard.NewSafeTransport(netguard.Options{
		DialTimeout:         6 * time.Second,
		TLSHandshakeTimeout: 6 * time.Second,
	})
	transport.ForceAttemptHTTP2 = false
	return &http.Client{
		Transport:     transport,
		CheckRedirect: netguard.RefuseRedirects,
	}
}

func validateUpstreamURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid upstream URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, fmt.Errorf("refusing non-HTTPS upstream scheme %q", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if !allowedUpstreamHosts[host] {
		return nil, fmt.Errorf("upstream host %q is not in marketdata allowlist", host)
	}
	return u, nil
}

func (c *upstreamClient) openRequest(ctx context.Context, method, rawURL string, body []byte, contentType string, headers map[string]string) (*http.Response, string, error) {
	u, err := validateUpstreamURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	host := strings.ToLower(u.Hostname())

	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return nil, "", err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if host == "data.sec.gov" || host == "www.sec.gov" || host == "fred.stlouisfed.org" {
		req.Header.Set("User-Agent", secEDGARUserAgent)
	} else {
		req.Header.Set("User-Agent", defaultUserAgent)
	}
	req.Header.Set("Accept", "application/json, text/csv;q=0.9")
	for k, v := range headers {
		if k != "" && v != "" {
			req.Header.Set(k, v)
		}
	}

	weight, err := c.admitRequest(ctx, u, body)
	if err != nil {
		return nil, "", err
	}
	start := c.nowTime()
	resp, err := c.http.Do(req)
	lat := c.nowTime().Sub(start)
	if err != nil {
		c.telemetry.record(host, weight, 0, lat, err, false)
		return nil, "", err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		redirErr := errors.New("upstream redirect blocked by security policy")
		c.telemetry.record(host, weight, resp.StatusCode, lat, redirErr, false)
		return nil, "", redirErr
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 418 || resp.StatusCode == 503 && resp.Header.Get("Retry-After") != "" {
		ra := resp.Header.Get("Retry-After")
		resp.Body.Close()
		rlErr := c.recordRateLimit(host, ra)
		c.telemetry.record(host, weight, resp.StatusCode, lat, rlErr, true)
		return nil, "", rlErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.telemetry.record(host, weight, resp.StatusCode, lat, fmt.Errorf("upstream %s returned HTTP %d", host, resp.StatusCode), false)
	} else {
		c.telemetry.record(host, weight, resp.StatusCode, lat, nil, false)
	}
	return resp, host, nil
}

func (c *upstreamClient) doRequest(ctx context.Context, method, rawURL string, body []byte, contentType string, headers map[string]string) ([]byte, error) {
	raw, _, err := c.readResponse(ctx, method, rawURL, body, contentType, headers, 0)
	return raw, err
}

// streamGet enforces SSRF, TLS 1.2+, redirect, status, and bounded read
// controls while letting callers stop reading once top records are parsed.
func (c *upstreamClient) streamGet(ctx context.Context, rawURL string, fn func(io.Reader) error) error {
	return c.streamGetLimit(ctx, rawURL, maxUpstreamBodyBytes, fn)
}

func (c *upstreamClient) streamGetLimit(ctx context.Context, rawURL string, maxBytes int64, fn func(io.Reader) error) error {
	const hardMaxStreamBytes = 40 << 20 // 40 MiB cap for large endpoints like api.llama.fi/protocols
	if maxBytes <= 0 {
		maxBytes = maxUpstreamBodyBytes
	}
	if maxBytes > hardMaxStreamBytes {
		maxBytes = hardMaxStreamBytes
	}
	resp, host, err := c.openRequest(ctx, http.MethodGet, rawURL, nil, "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("upstream %s returned HTTP %d", host, resp.StatusCode)
	}
	return fn(io.LimitReader(resp.Body, maxBytes))
}

func (c *upstreamClient) get(ctx context.Context, rawURL string) ([]byte, error) {
	return c.doRequest(ctx, http.MethodGet, rawURL, nil, "", nil)
}

func (c *upstreamClient) getWithHeaders(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error) {
	return c.doRequest(ctx, http.MethodGet, rawURL, nil, "", headers)
}

func (c *upstreamClient) postJSON(ctx context.Context, rawURL string, body []byte) ([]byte, error) {
	return c.doRequest(ctx, http.MethodPost, rawURL, body, "application/json", nil)
}

func (c *upstreamClient) postJSONAllowStatus(ctx context.Context, rawURL string, body []byte, allowStatus int) ([]byte, int, error) {
	return c.readResponse(ctx, http.MethodPost, rawURL, body, "application/json", nil, allowStatus)
}
func (c *upstreamClient) readResponse(ctx context.Context, method, rawURL string, body []byte, contentType string, headers map[string]string, allowStatus int) ([]byte, int, error) {
	resp, host, err := c.openRequest(ctx, method, rawURL, body, contentType, headers)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	payload, readErr := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBodyBytes+1))
	if readErr != nil {
		return nil, resp.StatusCode, readErr
	}
	if len(payload) > maxUpstreamBodyBytes {
		return nil, resp.StatusCode, fmt.Errorf("upstream response exceeded %d bytes", maxUpstreamBodyBytes)
	}
	if allowStatus == -1 || resp.StatusCode == allowStatus {
		return payload, resp.StatusCode, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("upstream %s returned HTTP %d", host, resp.StatusCode)
	}
	return payload, resp.StatusCode, nil
}
