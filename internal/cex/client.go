package cex

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const maxResponseBytes = 512 * 1024

// Client is an SSRF-hardened TLS 1.2+ HTTP client scoped exclusively to sandbox/testnet
// CEX origins while CEXActivationEnabled is false.
type Client struct {
	http          *http.Client
	krakenNonceMu sync.Mutex
	krakenNonces  map[string]int64
}

func (c *Client) nextKrakenNonce(apiKey string) string {
	nowMs := time.Now().UTC().UnixMilli()
	c.krakenNonceMu.Lock()
	defer c.krakenNonceMu.Unlock()
	if c.krakenNonces == nil {
		c.krakenNonces = make(map[string]int64)
	}
	k := strings.TrimSpace(apiKey)
	last := c.krakenNonces[k]
	next := nowMs
	if next <= last {
		next = last + 1
	}
	c.krakenNonces[k] = next
	return strconv.FormatInt(next, 10)
}

// NewClient constructs a hardened TLS 1.2+ client with SSRF private-IP filtering and disabled redirects.
func NewClient() *Client {
	return &Client{
		http: netguard.NewSafeClient(8*time.Second, netguard.Options{
			DialTimeout:           4 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
			MaxIdleConns:          8,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       30 * time.Second,
		}),
	}
}

// CloseIdleConnections releases idle HTTP connections held by the CEX client.
func (c *Client) CloseIdleConnections() {
	if c != nil && c.http != nil {
		c.http.CloseIdleConnections()
	}
}

// ValidateTestnetURL ensures requests stay pinned to the configured venue testnet/sandbox origin.
func ValidateTestnetURL(venue, rawURL string) error {
	return ValidateOriginURL(venue, "testnet", rawURL)
}

// ValidateOriginURL ensures requests stay strictly pinned to the venue's official testnet or mainnet HTTPS origin.
func ValidateOriginURL(venue, env, rawURL string) error {
	spec, ok := LookupVenueSpec(venue)
	if !ok {
		return errors.New("unsupported cex venue")
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return errors.New("invalid cex url")
	}
	origin := "https://" + strings.ToLower(u.Host)
	normEnv := strings.ToLower(strings.TrimSpace(env))
	if normEnv == "mainnet" {
		if origin != spec.MainnetOrigin {
			return errors.New("untrusted cex mainnet origin denied")
		}
		return nil
	}
	if origin != spec.TestnetOrigin {
		return errors.New("untrusted or non-testnet cex origin denied")
	}
	return nil
}

// NewClientWithHTTP builds a Client using an injected *http.Client (used by deterministic unit tests).
func NewClientWithHTTP(hc *http.Client) *Client {
	if hc == nil {
		return NewClient()
	}
	return &Client{http: hc}
}

// OriginForVenue returns the pinned official HTTPS origin for a venue and environment.
func OriginForVenue(venue, env string) (string, error) {
	spec, ok := LookupVenueSpec(venue)
	if !ok {
		return "", errors.New("unsupported cex venue")
	}
	if strings.EqualFold(strings.TrimSpace(env), "mainnet") {
		return spec.MainnetOrigin, nil
	}
	return spec.TestnetOrigin, nil
}

// ReadBoundedBody reads at most maxResponseBytes from an HTTP response body.
func ReadBoundedBody(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, maxResponseBytes))
}
