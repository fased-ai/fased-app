package core

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	agentDocumentLimit      = 512 * 1024
	rpcActivationEnabled    = true
	miningActivationEnabled = false
	maxPublicRPCDialTargets = 6
)

func hexValue(s string, n int) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == n && hex.EncodeToString(b) == s
}

func validName(s string) bool {
	if !utf8.ValidString(s) || len(s) < 1 || len(s) > 80 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func solanaGenesis(network string) string {
	switch network {
	case "mainnet-beta":
		return "5eykt4UsFv8P8NJdTREpY1vzqKqZKvdpKuc147dw2N9d"
	case "devnet":
		return "EtWTRABZaYq6iMfeYKouRu166VU2xqa1wcaWoxPkrZBG"
	default:
		return ""
	}
}

func publicRPCURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || strings.ContainsAny(raw, "?#") || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.Host == "" || u.Host != u.Hostname() || u.Port() != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") || u.String() != raw {
		return nil, errors.New("RPC endpoint refused")
	}
	host := u.Hostname()
	if host != strings.ToLower(host) || len(host) > 253 || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return nil, errors.New("RPC host refused")
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".invalid", ".test", ".example", ".onion"} {
		if strings.HasSuffix(host, suffix) {
			return nil, errors.New("RPC host refused")
		}
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return nil, errors.New("RPC host refused")
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return nil, errors.New("RPC host refused")
			}
		}
	}
	return u, nil
}

type rpcLookup func(context.Context, string, string) ([]netip.Addr, error)
type rpcDial func(context.Context, string, string) (net.Conn, error)

func orderPublicRPCTargets(ips []netip.Addr) []netip.Addr {
	var v4, v6 []netip.Addr
	seen := make(map[netip.Addr]struct{}, len(ips))
	for _, raw := range ips {
		ip := raw.Unmap()
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}
		if ip.Is4() {
			v4 = append(v4, ip)
		} else if ip.Is6() {
			v6 = append(v6, ip)
		}
	}
	first, second := v4, v6
	if len(ips) > 0 && ips[0].Unmap().Is6() {
		first, second = v6, v4
	}
	targets := make([]netip.Addr, 0, min(len(first)+len(second), maxPublicRPCDialTargets))
	for i := 0; len(targets) < maxPublicRPCDialTargets && (i < len(first) || i < len(second)); i++ {
		if i < len(first) {
			targets = append(targets, first[i])
		}
		if len(targets) < maxPublicRPCDialTargets && i < len(second) {
			targets = append(targets, second[i])
		}
	}
	return targets
}

// Resolve once per connection, reject the entire answer set if any IP is not
// public, then dial checked numeric addresses across IPv4/IPv6. TLS still verifies the DNS name.
func dialPublicRPC(ctx context.Context, network, address string, lookup rpcLookup, dial rpcDial) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || network != "tcp" {
		return nil, errors.New("RPC destination refused")
	}
	if _, err = publicRPCURL("https://" + host); err != nil {
		return nil, err
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil || len(ips) == 0 || len(ips) > 32 {
		return nil, errors.New("RPC DNS unavailable")
	}
	for _, ip := range ips {
		if !newsPublicIP(ip) {
			return nil, errors.New("RPC destination refused")
		}
	}
	targets := orderPublicRPCTargets(ips)
	for _, ip := range targets {
		if ctx.Err() != nil {
			break
		}
		attemptCtx := ctx
		var cancel context.CancelFunc
		if len(targets) > 1 {
			attemptCtx, cancel = context.WithTimeout(ctx, 2*time.Second)
		}
		conn, dialErr := dial(attemptCtx, network, net.JoinHostPort(ip.String(), port))
		if cancel != nil {
			cancel()
		}
		if dialErr == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errors.New("RPC connection failed")
}

var (
	sharedSafeTransportOnce         sync.Once
	sharedSafeTransport             atomic.Pointer[http.Transport]
	sharedSafeLoopbackTransportOnce sync.Once
	sharedSafeLoopbackTransport     atomic.Pointer[http.Transport]
)

// getSharedSafeTransport returns the process-wide pooled SSRF-safe transport
// so repeated Core REST calls reuse keep-alive connections without leaking pools.
func getSharedSafeTransport(allowLocalhost bool) *http.Transport {
	if allowLocalhost {
		sharedSafeLoopbackTransportOnce.Do(func() {
			sharedSafeLoopbackTransport.Store(netguard.NewSafeTransport(netguard.Options{AllowLoopback: true}))
		})
		return sharedSafeLoopbackTransport.Load()
	}
	sharedSafeTransportOnce.Do(func() {
		sharedSafeTransport.Store(netguard.NewSafeTransport(netguard.Options{}))
	})
	return sharedSafeTransport.Load()
}

func (s *Store) sharedPublicHTTPClient(timeout time.Duration, checkRedirect func(*http.Request, []*http.Request) error) *http.Client {
	var rt http.RoundTripper = getSharedSafeTransport(false)
	if s != nil && s.marketDataTransport != nil {
		rt = s.marketDataTransport
	}
	return &http.Client{
		Transport:     rt,
		Timeout:       timeout,
		CheckRedirect: checkRedirect,
	}
}

func closeSharedCoreIdleConnections() {
	if t := sharedSafeTransport.Load(); t != nil {
		t.CloseIdleConnections()
	}
	if t := sharedSafeLoopbackTransport.Load(); t != nil {
		t.CloseIdleConnections()
	}
	if t := publicMarketLiveTransport.Load(); t != nil {
		t.CloseIdleConnections()
	}
}

func newPublicHTTPSClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     getSharedSafeTransport(false),
		CheckRedirect: netguard.RefuseRedirects,
	}
}
