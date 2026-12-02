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
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const defaultFetchTimeout = 10 * time.Second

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
			MaxIdleConns:          16,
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
	if _, err := ValidateSourceEndpoint(src.Endpoint, src.Kind, src.AllowLocalhost); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.Endpoint, nil)
	if err != nil {
		return nil, err
	}
	ua := "fased-worldintel/1.0"
	if parsed, pErr := url.Parse(src.Endpoint); pErr == nil {
		h := strings.ToLower(parsed.Hostname())
		if h == "www.sec.gov" || h == "data.sec.gov" {
			ua = "FasedWorldIntel/1.0 (desktop@fased.local)"
		}
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "application/json, application/xml, application/rss+xml, application/atom+xml, text/xml;q=0.9")

	if client == nil {
		client = newHTTPClient(override, src.Kind, src.Kind == KindSidecar && src.AllowLocalhost)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("upstream HTTP %d from %s", resp.StatusCode, src.ID)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxResponseBytes {
		return nil, errors.New("upstream response exceeded 2 MiB cap")
	}
	return raw, nil
}

func isFixtureEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".invalid") || host == "fixture.local"
}
