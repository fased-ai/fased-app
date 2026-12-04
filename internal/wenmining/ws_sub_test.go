package wenmining

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestDeriveSolanaWSURLAndQuotaGuard(t *testing.T) {
	t.Parallel()

	wsURL, err := deriveSolanaWSURL("https://devnet.helius-rpc.com/?api-key=secret-token-123")
	if err != nil {
		t.Fatal(err)
	}
	if wsURL != "wss://devnet.helius-rpc.com/?api-key=secret-token-123" {
		t.Fatalf("unexpected wsURL: %s", wsURL)
	}

	var rpcReached atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rpcReached.Store(true)
		http.Error(w, "should not reach RPC", http.StatusInternalServerError)
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: srv.URL + "/?api-key=secret-abc",
		HTTPClient:   srv.Client(),
		CheckRPCQuota: func(host, method string) error {
			if strings.Contains(host, "secret-abc") {
				t.Fatalf("CheckRPCQuota received un-sanitized secret URL: %q", host)
			}
			return errors.New("daily rpc quota exceeded")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	if _, err := eng.callSolanaRPC(context.Background(), "getBalance", []any{}); err == nil || !strings.Contains(err.Error(), "quota") {
		t.Fatalf("expected quota guard error before RPC call, got %v", err)
	}
	if rpcReached.Load() {
		t.Fatalf("callSolanaRPC touched upstream RPC despite CheckRPCQuota denial")
	}
}

func TestAccountSubscribeInvalidatesRPCCache(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var subCount atomic.Int32
	notifyReady := make(chan struct{}, 1)
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()

		// Read the accountSubscribe requests (Runtime + Staking PDAs).
		for range 2 {
			_, msg, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(msg, &req) == nil && req.Method == "accountSubscribe" {
				subCount.Add(1)
				ack, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": req.ID})
				_ = c.Write(r.Context(), websocket.MessageText, ack)
			}
		}
		// Push an accountNotification frame immediately.
		notif, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"method":  "accountNotification",
			"params": map[string]any{
				"subscription": 1,
				"result":       map[string]any{"context": map[string]any{"slot": 123}, "value": map[string]any{}},
			},
		})
		_ = c.Write(r.Context(), websocket.MessageText, notif)
		select {
		case notifyReady <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer wsSrv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: wsSrv.URL,
		HTTPClient:   wsSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// Seed globalCache entry for devnet; expect WS accountNotification to evict it.
	eng.cacheMu.Lock()
	eng.globalCache["devnet:test"] = cachedGlobalSnapshot{cluster: "devnet", fetchedAt: eng.now().UTC().Unix()}
	eng.cacheMu.Unlock()

	eng.startWSWatcher(ctx, "devnet")

	select {
	case <-notifyReady:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for WS accountSubscribe + notification")
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		eng.cacheMu.RLock()
		_, stillCached := eng.globalCache["devnet:test"]
		eng.cacheMu.RUnlock()
		if !stillCached {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	eng.cacheMu.RLock()
	_, stillCached := eng.globalCache["devnet:test"]
	eng.cacheMu.RUnlock()
	if stillCached {
		t.Fatalf("expected accountNotification to invalidate devnet globalCache")
	}
	if subCount.Load() != 2 {
		t.Fatalf("expected 2 accountSubscribe calls, got %d", subCount.Load())
	}

	eng.stopWSWatcher()
}
