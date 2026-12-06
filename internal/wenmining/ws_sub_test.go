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

	deadline := time.Now().Add(4500 * time.Millisecond)
	for time.Now().Before(deadline) {
		eng.cacheMu.RLock()
		cur, stillCached := eng.globalCache["devnet:test"]
		eng.cacheMu.RUnlock()
		if !stillCached || cur.fetchedAt == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	eng.cacheMu.RLock()
	cur, stillCached := eng.globalCache["devnet:test"]
	eng.cacheMu.RUnlock()
	if !stillCached || cur.fetchedAt != 0 {
		t.Fatalf("expected accountNotification to expire devnet globalCache in-place (exists=%v fetchedAt=%d)", stillCached, cur.fetchedAt)
	}
	if subCount.Load() != 2 {
		t.Fatalf("expected 2 accountSubscribe calls, got %d", subCount.Load())
	}

	eng.stopWSWatcher()
}

func TestClusterRPCResolutionAndWSWatcherIdempotency(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var mainnetCalled, devnetCalled atomic.Int32
	mainnetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mainnetCalled.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []any{}})
	}))
	defer mainnetSrv.Close()

	devnetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		devnetCalled.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": []any{}})
	}))
	defer devnetSrv.Close()

	engNoMainnet, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: devnetSrv.URL,
		HTTPClient:   devnetSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer engNoMainnet.Close()

	if _, _, ok := engNoMainnet.resolveClusterDirectRPC("mainnet-beta"); ok {
		t.Fatalf("mainnet-beta must never fall back to devnetRPC")
	}
	engNoMainnet.readFcodBuybacksOnChain(ctx, "mainnet-beta", "", "BbA19M4wUoxGN14bzoYPeeoRmA6EucVfZNEcBbVLYjDG", "VaultState111111111111111111111111111111111", 0)
	if devnetCalled.Load() != 0 {
		t.Fatalf("mainnet buyback read must never hit devnetRPC, got %d calls", devnetCalled.Load())
	}

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: devnetSrv.URL,
		HTTPClient:   mainnetSrv.Client(),
		ResolveSolanaRPC: func(cluster string) (string, string, bool) {
			if cluster == "mainnet-beta" {
				return mainnetSrv.URL + "/?api-key=mn-secret", "https://mainnet.helius-rpc.com", true
			}
			return "", "", false
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	eng.readFcodBuybacksOnChain(ctx, "mainnet-beta", "", "BbA19M4wUoxGN14bzoYPeeoRmA6EucVfZNEcBbVLYjDG", "VaultState111111111111111111111111111111111", 0)
	if mainnetCalled.Load() != 1 || devnetCalled.Load() != 0 {
		t.Fatalf("expected mainnet resolver hit (mainnet=%d devnet=%d)", mainnetCalled.Load(), devnetCalled.Load())
	}

	// Idempotent per-cluster WS watcher start & clean shutdown.
	eng.StartWSWatcher(ctx, "devnet")
	eng.StartWSWatcher(ctx, "devnet")
	eng.wsMu.Lock()
	activeCount := len(eng.wsCancels)
	eng.wsMu.Unlock()
	if activeCount != 1 {
		t.Fatalf("expected 1 active watcher map entry after idempotent StartWSWatcher, got %d", activeCount)
	}
	eng.stopWSWatcher()

	if !isNonKeyedCustodyRPCHost("https://rpc.example.com") || isNonKeyedCustodyRPCHost("https://mainnet.helius-rpc.com") || isNonKeyedCustodyRPCHost("https://solana-mainnet.g.alchemy.com") {
		t.Fatalf("isNonKeyedCustodyRPCHost misclassified RPC host")
	}
}

func TestRestartWSWatcherReplacesActiveWatcher(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var urlSwitch atomic.Int32
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "ws a", http.StatusServiceUnavailable)
	}))
	defer srvA.Close()

	srvBConnected := make(chan struct{}, 1)
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case srvBConnected <- struct{}{}:
		default:
		}
		http.Error(w, "ws b", http.StatusServiceUnavailable)
	}))
	defer srvB.Close()

	eng, err := NewEngine(Config{
		DataDir:           t.TempDir(),
		RequireActivation: true,
		DevnetRPCURL:      srvA.URL,
		HTTPClient:        srvA.Client(),
		ResolveSolanaRPC: func(cluster string) (string, string, bool) {
			if urlSwitch.Load() == 0 {
				return srvA.URL, srvA.URL, true
			}
			return srvB.URL, srvB.URL, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	if err := eng.writeSetting(ctx, settingMiningEnabled, "true"); err != nil {
		t.Fatal(err)
	}
	eng.SetKeeperBaseContext(ctx)
	eng.StartWSWatcherIfEnabled("devnet")

	eng.wsMu.Lock()
	genBefore := eng.wsGen
	eng.wsMu.Unlock()

	urlSwitch.Store(1)
	eng.RestartWSWatcherIfEnabled("devnet")

	select {
	case <-srvBConnected:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for restarted WS watcher to dial updated RPC URL")
	}

	eng.wsMu.Lock()
	cur, ok := eng.wsCancels["devnet"]
	genAfter := eng.wsGen
	eng.wsMu.Unlock()
	if !ok || genAfter <= genBefore || cur.gen != genAfter {
		t.Fatalf("expected active replacement watcher (before=%d after=%d cur=%+v ok=%v)", genBefore, genAfter, cur, ok)
	}
	eng.stopWSWatcher()
}
