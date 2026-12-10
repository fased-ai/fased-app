package worldintel

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	defaultFetchTimeout   = 10 * time.Second
	maxBreakerBackoff     = 15 * time.Minute
	baseBreakerBackoff    = 15 * time.Second
	maxHostBreakerEntries = 256
)

// ErrNotModified indicates a conditional GET (ETag / If-Modified-Since) returned HTTP 304.
var ErrNotModified = errors.New("upstream feed not modified")

type fetchOutcome struct {
	Body         []byte
	ETag         string
	LastModified string
	NotModified  bool
}

type hostBreakerState struct {
	failures  int
	openUntil time.Time
}

type hostBreakerRegistry struct {
	mu    sync.Mutex
	hosts map[string]*hostBreakerState
}

func newHostBreakerRegistry() *hostBreakerRegistry {
	return &hostBreakerRegistry{hosts: make(map[string]*hostBreakerState)}
}

func (r *hostBreakerRegistry) check(host string, now time.Time) error {
	if r == nil || host == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.hosts[host]
	if !ok || !now.Before(st.openUntil) {
		return nil
	}
	return fmt.Errorf("circuit breaker open for %s (%s remaining)", host, st.openUntil.Sub(now).Round(time.Second))
}

func (r *hostBreakerRegistry) recordSuccess(host string) {
	if r == nil || host == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.hosts, host)
}

func (r *hostBreakerRegistry) recordFailure(host string, now time.Time, retryAfter time.Duration) {
	if r == nil || host == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.hosts) >= maxHostBreakerEntries {
		for k, v := range r.hosts {
			if !now.Before(v.openUntil) {
				delete(r.hosts, k)
			}
		}
	}
	st := r.hosts[host]
	if st == nil {
		st = &hostBreakerState{}
		r.hosts[host] = st
	}
	st.failures++
	backoff := retryAfter
	if backoff <= 0 {
		if st.failures < 2 {
			return // Allow 1 transient miss before tripping cooldown (WorldMonitor MAX_FAILURES=2)
		}
		shift := st.failures - 2
		if shift > 6 {
			shift = 6
		}
		backoff = baseBreakerBackoff << shift
	}
	if backoff > maxBreakerBackoff {
		backoff = maxBreakerBackoff
	}
	st.openUntil = now.Add(backoff)
}

func isASCIIWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func newHTTPClient(override http.RoundTripper, _ string, allowLocalhost bool) *http.Client {
	transport := override
	if transport == nil {
		transport = netguard.NewSafeTransport(netguard.Options{
			AllowLoopback:         allowLocalhost,
			DialTimeout:           5 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 8 * time.Second,
			IdleConnTimeout:       30 * time.Second,
			MaxIdleConns:          24,
			MaxIdleConnsPerHost:   6,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		})
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       defaultFetchTimeout,
		CheckRedirect: netguard.RefuseRedirects,
	}
}

func fetchSourceBytes(ctx context.Context, client *http.Client, override http.RoundTripper, src SourceConfig) ([]byte, error) {
	out, err := fetchSourceConditional(ctx, client, override, src, nil, time.Now())
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func fetchSourceConditional(ctx context.Context, client *http.Client, override http.RoundTripper, src SourceConfig, breakers *hostBreakerRegistry, now time.Time) (fetchOutcome, error) {
	if _, err := ValidateSourceEndpoint(src.Endpoint, src.Kind, src.AllowLocalhost); err != nil {
		return fetchOutcome{}, err
	}
	var host string
	if parsed, pErr := url.Parse(src.Endpoint); pErr == nil {
		host = strings.ToLower(parsed.Hostname())
	}
	if err := breakers.check(host, now); err != nil {
		return fetchOutcome{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.Endpoint, nil)
	if err != nil {
		return fetchOutcome{}, err
	}
	ua := "fased-worldintel/1.0"
	if host == "www.sec.gov" || host == "data.sec.gov" {
		ua = "FasedWorldIntel/1.0 (desktop@fased.local)"
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json, application/xml, application/rss+xml, application/atom+xml, text/xml;q=0.9")
	if strings.TrimSpace(src.ETag) != "" {
		req.Header.Set("If-None-Match", strings.TrimSpace(src.ETag))
	}
	if strings.TrimSpace(src.LastModified) != "" {
		req.Header.Set("If-Modified-Since", strings.TrimSpace(src.LastModified))
	}

	if client == nil {
		client = newHTTPClient(override, src.Kind, src.Kind == KindSidecar && src.AllowLocalhost)
	}
	resp, err := client.Do(req)
	if err != nil {
		breakers.recordFailure(host, now, 0)
		return fetchOutcome{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		breakers.recordSuccess(host)
		return fetchOutcome{
			ETag:         resp.Header.Get("ETag"),
			LastModified: resp.Header.Get("Last-Modified"),
			NotModified:  true,
		}, ErrNotModified
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfter := parseRetryAfterDuration(resp.Header.Get("Retry-After"), resp.Header.Get("x-rate-limit-reset"), now)
		breakers.recordFailure(host, now, retryAfter)
		return fetchOutcome{}, fmt.Errorf("upstream HTTP 429 from %s", src.ID)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		breakers.recordFailure(host, now, 0)
		return fetchOutcome{}, fmt.Errorf("upstream HTTP %d from %s", resp.StatusCode, src.ID)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		breakers.recordFailure(host, now, 0)
		return fetchOutcome{}, err
	}
	if len(raw) > maxResponseBytes {
		return fetchOutcome{}, errors.New("upstream response exceeded 2 MiB cap")
	}
	breakers.recordSuccess(host)
	return fetchOutcome{
		Body:         raw,
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
	}, nil
}

func isFixtureEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".invalid") || host == "fixture.local"
}
