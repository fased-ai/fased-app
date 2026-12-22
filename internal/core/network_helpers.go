package core

import (
	"context"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/agents"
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
	agents.ClosePublicIdleConnections()
}
