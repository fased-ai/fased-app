package worldintel

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	defaultFetchTimeout   = 15 * time.Second
	maxBreakerBackoff     = 30 * time.Minute
	baseBreakerBackoff    = 15 * time.Second
	maxHostBreakerEntries = 256
)

// ErrNotModified indicates a conditional GET (ETag / If-Modified-Since) returned HTTP 304.
var ErrNotModified = errors.New("upstream feed not modified")

// ErrBYOKNotConfigured indicates an opt-in BYOK feed lacks a configured API key in #data.
var ErrBYOKNotConfigured = errors.New("BYOK credentials not configured")

// BYOKCredentialFunc resolves optional sealed BYOK API credentials by provider ID ( "finnhub", "cryptopanic").
type BYOKCredentialFunc func(provider string) (apiKey, apiSecret string, ok bool)

type fetchOutcome struct {
	RetryAfter   time.Duration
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

func (r *hostBreakerRegistry) recordSuccess(host string, now time.Time) {
	if r == nil || host == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if st := r.hosts[host]; st != nil && (now.IsZero() || !now.Before(st.openUntil)) {
		delete(r.hosts, host)
	}
}

func (r *hostBreakerRegistry) resetHost(host string) {
	r.recordSuccess(strings.ToLower(strings.TrimSpace(host)), time.Time{})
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
			return // Allow 1 transient miss before tripping host cooldown
		}
		shift := st.failures - 2
		if shift > 6 {
			shift = 6
		}
		backoff = baseBreakerBackoff << shift
	}
	if retryAfter <= 0 && backoff > maxBreakerBackoff {
		backoff = maxBreakerBackoff
	}
	if until := now.Add(backoff); until.After(st.openUntil) {
		st.openUntil = until
	}
}

func isASCIIWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func safeRedirectPolicy(kind string, allowLocalhost bool) func(req *http.Request, via []*http.Request) error {
	// Never follow redirects for authenticated BYOK or local sidecar endpoints so API keys
	// cannot leak across redirect hops.
	switch kind {
	case KindFinnhub, KindCryptoPanic, KindMarketaux, KindSidecar:
		return netguard.RefuseRedirects
	}
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if _, err := ValidateSourceEndpoint(req.URL.String(), kind, allowLocalhost); err != nil {
			return fmt.Errorf("redirect target refused: %w", err)
		}
		if len(via) > 0 && !strings.EqualFold(via[0].URL.Hostname(), req.URL.Hostname()) {
			req.Header.Del("Authorization")
			req.Header.Del("X-Finnhub-Token")
			req.Header.Del("Cookie")
		}
		return nil
	}
}

func newHTTPClient(override http.RoundTripper, kind string, allowLocalhost bool) *http.Client {
	transport := override
	if transport == nil {
		transport = netguard.NewSafeTransport(netguard.Options{
			AllowLoopback:         allowLocalhost,
			DialTimeout:           6 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 12 * time.Second,
			IdleConnTimeout:       30 * time.Second,
			MaxIdleConns:          24,
			MaxIdleConnsPerHost:   6,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		})
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       defaultFetchTimeout,
		CheckRedirect: safeRedirectPolicy(kind, allowLocalhost),
	}
}

func fetchSourceConditionalWithAuth(ctx context.Context, client *http.Client, override http.RoundTripper, src SourceConfig, breakers *hostBreakerRegistry, now time.Time, byokFn BYOKCredentialFunc) (fetchOutcome, error) {
	if _, err := ValidateSourceEndpoint(src.Endpoint, src.Kind, src.AllowLocalhost); err != nil {
		return fetchOutcome{}, err
	}
	reqURL := src.Endpoint
	var extraHeaders map[string]string
	var host string
	if parsed, pErr := url.Parse(reqURL); pErr == nil {
		host = strings.ToLower(parsed.Hostname())
		switch src.Kind {
		case KindPolymarket:
			if host == "gamma-api.polymarket.com" {
				q := parsed.Query()
				if q.Get("end_date_min") == "" {
					q.Set("end_date_min", now.UTC().Format(time.RFC3339))
				}
				q.Set("active", "true")
				q.Set("closed", "false")
				if q.Get("limit") == "" || q.Get("limit") == "40" {
					q.Set("limit", "80")
				}
				parsed.RawQuery = q.Encode()
				reqURL = parsed.String()
			}
		case KindFinnhub:
			if byokFn != nil {
				apiKey, _, ok := byokFn("finnhub")
				if !ok || strings.TrimSpace(apiKey) == "" {
					return fetchOutcome{}, fmt.Errorf("%w: finnhub", ErrBYOKNotConfigured)
				}
				if host == "finnhub.io" || strings.HasSuffix(host, ".finnhub.io") {
					extraHeaders = map[string]string{"X-Finnhub-Token": strings.TrimSpace(apiKey)}
				}
			}
		case KindCryptoPanic:
			if byokFn != nil {
				apiKey, _, ok := byokFn("cryptopanic")
				if !ok || strings.TrimSpace(apiKey) == "" {
					return fetchOutcome{}, fmt.Errorf("%w: cryptopanic", ErrBYOKNotConfigured)
				}
				if host == "cryptopanic.com" || strings.HasSuffix(host, ".cryptopanic.com") {
					q := parsed.Query()
					q.Set("auth_token", strings.TrimSpace(apiKey))
					parsed.RawQuery = q.Encode()
					reqURL = parsed.String()
				}
			}
		case KindMarketaux:
			if byokFn != nil {
				apiKey, _, ok := byokFn("marketaux")
				if !ok || strings.TrimSpace(apiKey) == "" {
					return fetchOutcome{}, fmt.Errorf("%w: marketaux", ErrBYOKNotConfigured)
				}
				if host == "api.marketaux.com" || strings.HasSuffix(host, ".marketaux.com") {
					q := parsed.Query()
					q.Set("api_token", strings.TrimSpace(apiKey))
					parsed.RawQuery = q.Encode()
					reqURL = parsed.String()
				}
			}
		}
	}
	if err := breakers.check(host, now); err != nil {
		return fetchOutcome{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return fetchOutcome{}, err
	}
	ua := "FasedApp/1.0 (+https://fased.ai)"
	if host == "www.sec.gov" || host == "data.sec.gov" {
		ua = "FasedApp/1.0 (contact@fased.ai)"
	}
	req.Header.Set("User-Agent", ua)
	if src.Kind == KindTelegramChannel {
		req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	} else {
		req.Header.Set("Accept", "application/json, application/xml, application/rss+xml, application/atom+xml, text/xml;q=0.9")
	}
	for hk, hv := range extraHeaders {
		req.Header.Set(hk, hv)
	}
	if strings.TrimSpace(src.ETag) != "" {
		req.Header.Set("If-None-Match", strings.TrimSpace(src.ETag))
	}
	if strings.TrimSpace(src.LastModified) != "" {
		req.Header.Set("If-Modified-Since", strings.TrimSpace(src.LastModified))
	}

	if client == nil {
		client = newHTTPClient(override, src.Kind, src.Kind == KindSidecar && src.AllowLocalhost)
	} else {
		// Apply per-kind redirect policy (refuses redirects on authenticated BYOK/sidecar kinds;
		// validates every hop via SSRF netguard + ValidateSourceEndpoint on public RSS/Atom feeds).
		cp := *client
		cp.CheckRedirect = safeRedirectPolicy(src.Kind, src.Kind == KindSidecar && src.AllowLocalhost)
		client = &cp
	}
	resp, err := client.Do(req)
	if err != nil {
		breakers.recordFailure(host, now, 0)
		return fetchOutcome{}, sanitizeTransportErr(err, reqURL)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		breakers.recordSuccess(host, now)
		return fetchOutcome{
			ETag:         resp.Header.Get("ETag"),
			LastModified: resp.Header.Get("Last-Modified"),
			NotModified:  true,
		}, ErrNotModified
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryAfter := parseRetryAfterDuration(resp.Header.Get("Retry-After"), resp.Header.Get("x-rate-limit-reset"), now)
		breakers.recordFailure(host, now, retryAfter)
		return fetchOutcome{RetryAfter: retryAfter}, fmt.Errorf("upstream HTTP %d from %s", resp.StatusCode, src.ID)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		breakers.recordFailure(host, now, 0)
		return fetchOutcome{}, err
	}
	if len(raw) > maxResponseBytes {
		return fetchOutcome{}, errors.New("upstream response exceeded 2 MiB cap")
	}
	breakers.recordSuccess(host, now)
	return fetchOutcome{
		Body:         raw,
		ETag:         resp.Header.Get("ETag"),
		LastModified: resp.Header.Get("Last-Modified"),
	}, nil
}

func sanitizeTransportErr(err error, reqURL string) error {
	if err == nil {
		return nil
	}
	u, pErr := url.Parse(reqURL)
	if pErr != nil || u.RawQuery == "" {
		return err
	}
	q := u.Query()
	var secrets []string
	for _, key := range []string{"api_token", "auth_token", "apikey", "token"} {
		if v := strings.TrimSpace(q.Get(key)); len(v) >= 4 {
			secrets = append(secrets, v)
		}
	}
	if len(secrets) == 0 {
		return err
	}
	msg := err.Error()
	for _, sec := range secrets {
		msg = strings.ReplaceAll(msg, sec, "[redacted]")
	}
	return errors.New(msg)
}

func isFixtureEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".invalid") || host == "fixture.local"
}

func parseRetryAfterDuration(retryAfter, resetEpoch string, now time.Time) time.Duration {
	if s := strings.TrimSpace(retryAfter); s != "" {
		if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
			return min(time.Duration(secs), (1<<63-1)/time.Second) * time.Second
		}
		if t, err := http.ParseTime(s); err == nil && t.After(now) {
			return t.Sub(now)
		}
	}
	if r := strings.TrimSpace(resetEpoch); r != "" {
		if epoch, err := strconv.ParseInt(r, 10, 64); err == nil {
			target := time.Unix(epoch, 0)
			if target.After(now) {
				return target.Sub(now)
			}
		}
	}
	return 0
}
