package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// Clients belongs to one application instance. Check the requested scope
// before cache lookup so a previously enabled transport cannot grant access.
type Clients struct {
	mu     sync.Mutex
	closed bool
	hl     map[string]*hyperliquid.Client
	lt     map[string]*lighter.Client
}

// ProfileClient selects only the explicitly configured execution environment.
func ProfileClient(profile string, override *hyperliquid.Client) (*hyperliquid.Client, error) {
	switch profile {
	case venuecrypto.ExecutionProfileTestnet:
		if override == nil {
			return hyperliquid.NewTestnetExecutionClient()
		}
		if override.Controlled() && override.Network() == "testnet" && !override.MainnetCapped() {
			return override, nil
		}
	case venuecrypto.ExecutionProfileMainnetCapped:
		if override == nil {
			return hyperliquid.NewMainnetCappedExecutionClient()
		}
		if override.Controlled() && override.MainnetCapped() && override.Network() == "mainnet" {
			return override, nil
		}
	}
	return nil, venuecrypto.ErrUnavailable
}

func (p *Clients) Hyperliquid(network string, execute, capped, live bool, override *hyperliquid.Client) (*hyperliquid.Client, error) {
	net := strings.ToLower(strings.TrimSpace(network))
	if net != "mainnet" && net != "testnet" {
		return nil, errors.New("Hyperliquid network must be mainnet or testnet")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, venuecrypto.ErrUnavailable
	}
	if override != nil {
		if override.Network() != net {
			return nil, errors.New("Hyperliquid client network mismatch")
		}
		if execute {
			allowed := net == "testnet" || capped && override.MainnetCapped() || !capped && live && override.CustodyMainnet()
			if !override.Controlled() || !allowed {
				return nil, fmt.Errorf("%w: incompatible Hyperliquid execution profile", custody.ErrPolicyDenied)
			}
		}
		return override, nil
	}
	key := net
	makeClient := func() (*hyperliquid.Client, error) { return hyperliquid.NewClient(net) }
	if execute {
		switch {
		case net == "testnet":
			key = "testnet-exec"
			makeClient = hyperliquid.NewTestnetExecutionClient
		case capped:
			key = "mainnet-capped"
			makeClient = hyperliquid.NewMainnetCappedExecutionClient
		case live:
			key = "mainnet-custody"
			makeClient = hyperliquid.NewCustodyMainnetExecutionClient
		default:
			return nil, fmt.Errorf("%w: mainnet Hyperliquid execution is locked; enable Live Trading on this wallet in Wallets -> API Wallets or switch to Paper / Testnet", custody.ErrPolicyDenied)
		}
	}
	if client := p.hl[key]; client != nil {
		return client, nil
	}
	client, err := makeClient()
	if err != nil {
		return nil, err
	}
	if p.hl == nil {
		p.hl = make(map[string]*hyperliquid.Client)
	}
	p.hl[key] = client
	return client, nil
}

func (p *Clients) Lighter(network string) (*lighter.Client, error) {
	net := strings.ToLower(strings.TrimSpace(network))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, venuecrypto.ErrUnavailable
	}
	if client := p.lt[net]; client != nil {
		return client, nil
	}
	client, err := lighter.NewClient(net)
	if err != nil {
		return nil, err
	}
	if p.lt == nil {
		p.lt = make(map[string]*lighter.Client)
	}
	p.lt[net] = client
	return client, nil
}

func (p *Clients) UseControlledLighter(network string, transport lighter.ControlledTransport) error {
	client, err := lighter.NewControlledClient(network, transport)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.lt[client.Network()] != nil {
		return errors.New("Lighter client already bound or closed")
	}
	if p.lt == nil {
		p.lt = make(map[string]*lighter.Client)
	}
	p.lt[client.Network()] = client
	return nil
}
func (p *Clients) ControlledLighter(network string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	client := p.lt[strings.ToLower(strings.TrimSpace(network))]
	return client != nil && client.Controlled()
}

func (p *Clients) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, client := range p.hl {
		client.Close()
	}
	for _, client := range p.lt {
		client.CloseIdleConnections()
	}
	p.hl, p.lt = nil, nil
}

// SendLighterAccountTx uses the same network-bound transport as the
// trading adapter. L1 account changes have no order price protection.
func (p *Clients) SendLighterAccountTx(ctx context.Context, network string, kind uint8, payload string) (string, error) {
	client, err := p.Lighter(network)
	if err != nil {
		return "", err
	}
	result, err := client.SendTx(ctx, kind, payload, false)
	if err != nil && result.Code != 0 && result.Code != 200 {
		return "", err
	}
	if err != nil || strings.TrimSpace(result.TxHash) == "" {
		return "", errors.Join(trade.ErrExecutionUncertain, err)
	}
	return result.TxHash, nil
}

func (p *Clients) HyperliquidTelemetry(mainnet, testnet *hyperliquid.Client) *trade.FastLaneTelemetry {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *hyperliquid.Client
	candidates := []*hyperliquid.Client{
		mainnet,
		testnet,
		p.hl["mainnet-custody"],
		p.hl["mainnet-capped"],
		p.hl["testnet-exec"],
	}
	for _, c := range candidates {
		if c == nil {
			continue
		}
		st := c.TransportStats()
		if st.Enabled && (best == nil || st.Connected || st.WSRequests > 0) {
			best = c
			if st.Connected && st.WSRequests > 0 {
				break
			}
		}
	}
	if best == nil {
		return &trade.FastLaneTelemetry{Enabled: true, Connected: false}
	}
	st := best.TransportStats()
	return &trade.FastLaneTelemetry{
		Enabled:       st.Enabled,
		Connected:     st.Connected,
		LastTransport: st.LastTransport,
		LastLatencyMs: st.LastLatencyMs,
		WSRequests:    st.WSRequests,
		RESTFallbacks: st.RESTFallbacks,
	}
}
