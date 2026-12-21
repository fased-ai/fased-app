package hyperliquid

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/netguard"
)

const (
	hlWSPostDialTimeout  = 2500 * time.Millisecond
	hlWSPostWriteTimeout = 2500 * time.Millisecond
	hlWSPostPingInterval = 25 * time.Second
	hlWSPostIdleTimeout  = 90 * time.Second
)

type wsPostResp struct {
	payload []byte
	isError bool
	errMsg  string
}

// wsPostTransport maintains a lazy persistent Hyperliquid WebSocket connection
// for low-latency POST /exchange actions with automatic REST fallback.
type wsPostTransport struct {
	network       string
	wsURLOverride string // Tests only.
	idleTimeout   time.Duration

	mu        sync.Mutex
	conn      *websocket.Conn
	connCtx   context.Context
	connClose context.CancelFunc
	writeMu   sync.Mutex
	pending   map[uint64]chan wsPostResp
	idleTimer *time.Timer
	nextID    atomic.Uint64
	wg        sync.WaitGroup
}

func newWSPostTransport(network string) *wsPostTransport {
	return &wsPostTransport{
		network:     network,
		idleTimeout: hlWSPostIdleTimeout,
		pending:     make(map[uint64]chan wsPostResp),
	}
}

func (t *wsPostTransport) dialURL() (string, bool, error) {
	if t.wsURLOverride != "" {
		return t.wsURLOverride, true, nil
	}
	origin, err := WSOriginForNetwork(t.network)
	if err != nil {
		return "", false, err
	}
	return origin, false, nil
}

func (t *wsPostTransport) ensureConn(ctx context.Context) (*websocket.Conn, error) {
	t.mu.Lock()
	if t.conn != nil {
		c := t.conn
		t.resetIdleTimerLocked()
		t.mu.Unlock()
		return c, nil
	}
	t.mu.Unlock()

	wsURL, isOverride, err := t.dialURL()
	if err != nil {
		return nil, err
	}
	dialOpts := &websocket.DialOptions{}
	if !isOverride {
		tr := netguard.NewSafeTransport(netguard.Options{
			DialTimeout:           hlWSPostDialTimeout,
			TLSHandshakeTimeout:   4 * time.Second,
			ResponseHeaderTimeout: 4 * time.Second,
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS13,
				CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384},
			},
		})
		dialOpts.HTTPClient = &http.Client{
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("Hyperliquid WS redirects denied") },
		}
	}
	dCtx, dCancel := context.WithTimeout(ctx, hlWSPostDialTimeout)
	conn, _, err := websocket.Dial(dCtx, wsURL, dialOpts)
	dCancel()
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(maxResponseBytes)

	t.mu.Lock()
	if t.conn != nil {
		existing := t.conn
		t.resetIdleTimerLocked()
		t.mu.Unlock()
		_ = conn.CloseNow()
		return existing, nil
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	t.conn = conn
	t.connCtx = cCtx
	t.connClose = cCancel
	t.resetIdleTimerLocked()
	t.wg.Add(2)
	go t.readLoop(cCtx, conn)
	go t.pingLoop(cCtx, conn)
	t.mu.Unlock()
	return conn, nil
}

func (t *wsPostTransport) resetIdleTimerLocked() {
	if t.idleTimer != nil {
		t.idleTimer.Stop()
		t.idleTimer = nil
	}
	if t.idleTimeout <= 0 {
		return
	}
	t.idleTimer = time.AfterFunc(t.idleTimeout, func() {
		t.Close()
	})
}

func (t *wsPostTransport) pingLoop(ctx context.Context, conn *websocket.Conn) {
	defer t.wg.Done()
	ticker := time.NewTicker(hlWSPostPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			t.writeMu.Lock()
			wCtx, cancel := context.WithTimeout(ctx, hlWSPostWriteTimeout)
			err := conn.Write(wCtx, websocket.MessageText, []byte(`{"method":"ping"}`))
			cancel()
			t.writeMu.Unlock()
			if err != nil {
				t.dropConn(conn)
				return
			}
		}
	}
}

func (t *wsPostTransport) readLoop(ctx context.Context, conn *websocket.Conn) {
	defer t.wg.Done()
	defer t.dropConn(conn)
	for {
		msgType, raw, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}
		var env struct {
			Channel string `json:"channel"`
			Data    struct {
				ID       uint64 `json:"id"`
				Response struct {
					Type    string          `json:"type"`
					Payload json.RawMessage `json:"payload"`
				} `json:"response"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &env) != nil || env.Channel != "post" || env.Data.ID == 0 {
			continue
		}
		resp := wsPostResp{}
		if env.Data.Response.Type == "action" {
			resp.payload = append([]byte(nil), env.Data.Response.Payload...)
		} else {
			resp.isError = true
			var msg string
			if json.Unmarshal(env.Data.Response.Payload, &msg) == nil && msg != "" {
				resp.errMsg = msg
			} else {
				resp.errMsg = string(env.Data.Response.Payload)
			}
		}
		t.mu.Lock()
		ch := t.pending[env.Data.ID]
		delete(t.pending, env.Data.ID)
		t.mu.Unlock()
		if ch != nil {
			select {
			case ch <- resp:
			default:
			}
		}
	}
}

func (t *wsPostTransport) dropConn(target *websocket.Conn) {
	t.mu.Lock()
	if t.conn != target || target == nil {
		t.mu.Unlock()
		return
	}
	cancel := t.connClose
	t.conn = nil
	t.connCtx = nil
	t.connClose = nil
	if t.idleTimer != nil {
		t.idleTimer.Stop()
		t.idleTimer = nil
	}
	pending := t.pending
	t.pending = make(map[uint64]chan wsPostResp)
	t.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	_ = target.CloseNow()
	for _, ch := range pending {
		close(ch)
	}
}

// Connected reports whether the persistent WS post socket currently has an active connection.
func (t *wsPostTransport) Connected() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	ok := t.conn != nil
	t.mu.Unlock()
	return ok
}

// Close deterministically closes the persistent WS post connection and waits for background loops.
func (t *wsPostTransport) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	conn := t.conn
	t.mu.Unlock()
	if conn != nil {
		t.dropConn(conn)
	}
	t.wg.Wait()
}

// PostAction sends a signed /exchange action over Hyperliquid WebSocket post.
// The second result means a write was attempted. A missing acknowledgement
// after that point is uncertain and must never trigger a second submission.
func (t *wsPostTransport) PostAction(ctx context.Context, body any) ([]byte, bool, error) {
	conn, err := t.ensureConn(ctx)
	if err != nil {
		return nil, false, err
	}
	id := t.nextID.Add(1)
	reqFrame, err := json.Marshal(map[string]any{
		"method": "post",
		"id":     id,
		"request": map[string]any{
			"type":    "action",
			"payload": body,
		},
	})
	if err != nil {
		return nil, false, err
	}

	respCh := make(chan wsPostResp, 1)
	t.mu.Lock()
	if t.conn != conn {
		t.mu.Unlock()
		return nil, false, errors.New("hyperliquid ws post connection closed")
	}
	t.pending[id] = respCh
	t.resetIdleTimerLocked()
	t.mu.Unlock()

	t.writeMu.Lock()
	wCtx, wCancel := context.WithTimeout(ctx, hlWSPostWriteTimeout)
	wErr := conn.Write(wCtx, websocket.MessageText, reqFrame)
	wCancel()
	t.writeMu.Unlock()
	if wErr != nil {
		t.mu.Lock()
		delete(t.pending, id)
		t.mu.Unlock()
		t.dropConn(conn)
		return nil, true, wErr
	}

	select {
	case resp, ok := <-respCh:
		if !ok {
			return nil, true, errors.New("hyperliquid ws post disconnected before response")
		}
		if resp.isError {
			return nil, true, fmt.Errorf("hyperliquid ws post rejected: %s", resp.errMsg)
		}
		if len(resp.payload) == 0 {
			return nil, true, errors.New("hyperliquid ws post empty payload")
		}
		return resp.payload, true, nil
	case <-ctx.Done():
		t.mu.Lock()
		delete(t.pending, id)
		t.mu.Unlock()
		return nil, true, ctx.Err()
	}
}
