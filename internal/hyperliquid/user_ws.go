package hyperliquid

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/netguard"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const (
	// MainnetWSOrigin is the pinned official Hyperliquid mainnet WebSocket endpoint.
	MainnetWSOrigin = "wss://api.hyperliquid.xyz/ws"

	// TestnetWSOrigin is the pinned official Hyperliquid testnet WebSocket endpoint.
	TestnetWSOrigin = "wss://api.hyperliquid-testnet.xyz/ws"
)

// UserStreamEvent is a normalized Hyperliquid user WS frame (webData2, orderUpdates, or userEvents).
type UserStreamEvent struct {
	Gap       bool            `json:"-"`
	Channel   string          `json:"channel"`
	Network   string          `json:"network"`
	User      string          `json:"user"`
	Timestamp int64           `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

// StreamMetadata identifies the event without exposing provider fields to the transport.
func (e UserStreamEvent) StreamMetadata() (string, int64, bool) { return e.Channel, e.Timestamp, e.Gap }

// WSOriginForNetwork returns the pinned mainnet or testnet WebSocket URL.
func WSOriginForNetwork(network string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(network)) {
	case "", "mainnet":
		return MainnetWSOrigin, nil
	case "testnet":
		return TestnetWSOrigin, nil
	default:
		return "", errors.New("Hyperliquid network must be mainnet or testnet")
	}
}

// ParseUserWSMessage parses an inbound Hyperliquid user WebSocket JSON frame and ignores non-user/pong frames cleanly.
func ParseUserWSMessage(network, user string, raw []byte, nowMs int64) (UserStreamEvent, bool) {
	var wire struct {
		Channel string          `json:"channel"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &wire) != nil {
		return UserStreamEvent{}, false
	}
	switch wire.Channel {
	case "webData2", "orderUpdates", "userEvents", "user", "twapStates":
		ch := wire.Channel
		if ch == "user" {
			ch = "userEvents"
		}
		return UserStreamEvent{
			Channel:   ch,
			Network:   network,
			User:      user,
			Timestamp: nowMs,
			Data:      wire.Data,
		}, true
	default:
		return UserStreamEvent{}, false
	}
}

// UserStreamClient maintains a pinned TLS 1.3 Hyperliquid WebSocket subscription for webData2,
// orderUpdates, and userEvents for one L1 user address (master or subaccount).
type UserStreamClient struct {
	network string
	wsURL   string
	user    string
	emit    func(UserStreamEvent)

	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// StartUserStream dials Hyperliquid's user WS feed and streams normalized events until ctx cancels or Close is called.
func StartUserStream(ctx context.Context, network, userAddress string, emit func(UserStreamEvent)) (*UserStreamClient, error) {
	canonUser, err := venuecrypto.ValidateEthereumAddress(userAddress)
	if err != nil {
		return nil, err
	}
	normNet := strings.ToLower(strings.TrimSpace(network))
	if normNet == "" {
		normNet = "mainnet"
	}
	wsURL, err := WSOriginForNetwork(normNet)
	if err != nil {
		return nil, err
	}
	if emit == nil {
		return nil, errors.New("user stream emit callback required")
	}
	runCtx, cancel := context.WithCancel(ctx)
	uc := &UserStreamClient{
		network: normNet,
		wsURL:   wsURL,
		user:    canonUser,
		emit:    emit,
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	go uc.loop(runCtx)
	return uc, nil
}

// Close stops the user WS loop and waits briefly for goroutine exit.
func (u *UserStreamClient) Close() {
	if u == nil {
		return
	}
	u.once.Do(func() {
		if u.cancel != nil {
			u.cancel()
		}
		select {
		case <-u.done:
		case <-time.After(2 * time.Second):
		}
	})
}

func (u *UserStreamClient) loop(ctx context.Context) {
	defer close(u.done)
	backoff := 1 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		_ = u.runSession(ctx)
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (u *UserStreamClient) runSession(ctx context.Context) error {
	tr := netguard.NewSafeTransport(netguard.Options{
		DialTimeout:           4 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS13,
		},
	})
	httpCli := &http.Client{Transport: tr}
	defer httpCli.CloseIdleConnections()

	dialCtx, dialCancel := context.WithTimeout(ctx, 8*time.Second)
	conn, _, err := websocket.Dial(dialCtx, u.wsURL, &websocket.DialOptions{
		HTTPClient: httpCli,
	})
	dialCancel()
	if err != nil {
		return err
	}
	defer func() {
		_ = conn.CloseNow()
	}()
	conn.SetReadLimit(2 * 1024 * 1024)

	subs := []map[string]any{
		{"method": "subscribe", "subscription": map[string]any{"type": "webData2", "user": u.user}},
		{"method": "subscribe", "subscription": map[string]any{"type": "orderUpdates", "user": u.user}},
		{"method": "subscribe", "subscription": map[string]any{"type": "userEvents", "user": u.user}},
		{"method": "subscribe", "subscription": map[string]any{"type": "twapStates", "user": u.user}},
	}
	for _, sub := range subs {
		raw, _ := json.Marshal(sub)
		wCtx, wCancel := context.WithTimeout(ctx, 5*time.Second)
		wErr := conn.Write(wCtx, websocket.MessageText, raw)
		wCancel()
		if wErr != nil {
			return wErr
		}
	}

	// Local lifecycle signals are excluded from ParseUserWSMessage's allowlist.
	u.emit(UserStreamEvent{Channel: "connected", Network: u.network, User: u.user})
	defer u.emit(UserStreamEvent{Channel: "disconnected", Network: u.network, User: u.user})
	pingDone := make(chan struct{})
	defer close(pingDone)
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-pingDone:
				return
			case <-ticker.C:
				wCtx, wCancel := context.WithTimeout(ctx, 4*time.Second)
				pErr := conn.Write(wCtx, websocket.MessageText, []byte(`{"method":"ping"}`))
				wCancel()
				if pErr != nil {
					_ = conn.CloseNow()
					return
				}
			}
		}
	}()

	for {
		_, msg, rErr := conn.Read(ctx)
		if rErr != nil {
			return rErr
		}
		if ev, ok := ParseUserWSMessage(u.network, u.user, msg, time.Now().UTC().UnixMilli()); ok {
			u.emit(ev)
		}
	}
}
