package custody

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type multiEndpointMockTransport struct{}

func (multiEndpointMockTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
	}
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &body)

	isBeta := strings.Contains(r.URL.String(), "beta-rpc.example.com") || strings.Contains(r.URL.String(), "mainnet-beta.solana.com")
	var result any
	switch body.Method {
	case "getGenesisHash":
		if isBeta {
			result = SolanaMainnetGenesis
		} else {
			result = SolanaDevnetGenesis
		}
	case "getSlot":
		result = uint64(300_000_000)
	case "getHealth":
		result = "ok"
	case "getBalance":
		lamports := uint64(1_000_000_000)
		if isBeta {
			lamports = 9_000_000_000
		}
		result = map[string]any{
			"context": map[string]any{"slot": 300_000_000},
			"value":   lamports,
		}
	case "getTokenAccountsByOwner":
		result = map[string]any{
			"context": map[string]any{"slot": 300_000_000},
			"value":   []any{},
		}
	case "getSignaturesForAddress":
		sig := "5AlphaSig111111111111111111111111111111111111111111111111111111111111111111111111111111"
		// Return the same signature on both networks. The transaction cache
		// must still re-read the observation from the newly bound cluster.
		result = []map[string]any{{
			"signature": sig,
			"slot":      300_000_000,
			"err":       nil,
			"blockTime": time.Now().Unix(),
		}}
	case "getTransaction":
		result = map[string]any{
			"slot":      300_000_000,
			"blockTime": time.Now().Unix(),
			"meta":      map[string]any{"err": nil, "fee": 5000},
		}
	default:
		result = nil
	}
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": body.ID, "result": result})
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(payload)),
	}, nil
}

func TestRPCCacheInvalidationOnRPCSwitchLockAndClose(t *testing.T) {
	t.Parallel()
	svc, err := NewService(Config{
		DataDir:      t.TempDir(),
		FastKDF:      true,
		RPCTransport: multiEndpointMockTransport{},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	if _, err := svc.SetDefaultRPC(ctx, "https://alpha-rpc.example.com", "", "owner"); err != nil {
		t.Fatal(err)
	}
	w, err := svc.CreateNativeWallet(ctx, "Cache Audit Wallet", RoleTrading, "")
	if err != nil {
		t.Fatal(err)
	}

	// Prime balance and history caches on alpha endpoint (devnet / 1 SOL).
	bal1, err := svc.FetchBalance(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bal1.Lamports != 1_000_000_000 || bal1.Cluster != "devnet" {
		t.Fatalf("unexpected alpha balance: %+v", bal1)
	}
	hist1, err := svc.FetchWalletHistory(ctx, w.ID, 5)
	if err != nil || len(hist1) != 1 || hist1[0].Cluster != "devnet" {
		t.Fatalf("unexpected alpha history: %+v err=%v", hist1, err)
	}

	// Switching wallet RPC to beta endpoint must immediately purge cached balance & history.
	if _, err := svc.SetWalletRPC(ctx, w.ID, "https://beta-rpc.example.com", "", "owner"); err != nil {
		t.Fatal(err)
	}
	bal2, err := svc.FetchBalance(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bal2.Lamports != 9_000_000_000 || bal2.Cluster != "mainnet-beta" {
		t.Fatalf("expected immediate beta balance after SetWalletRPC, got stale: %+v", bal2)
	}
	hist2, err := svc.FetchWalletHistory(ctx, w.ID, 5)
	if err != nil || len(hist2) != 1 || hist2[0].Cluster != "mainnet-beta" {
		t.Fatalf("expected immediate beta history after SetWalletRPC, got stale: %+v err=%v", hist2, err)
	}

	// Stale generation write must be dropped when purgeWallet bumps cacheGen.
	staleGen := svc.rpcRT.gen()
	svc.rpcRT.purgeWallet(w.ID)
	if _, err := svc.fetchBalanceUncached(ctx, WalletPublic{ID: w.ID, PublicKey: w.PublicKey, RPC: bal2.ClusterAndRPC()}, sealedRPCPayload{PrimaryURL: "https://beta-rpc.example.com"}, staleGen); err != nil {
		t.Fatal(err)
	}
	svc.rpcRT.mu.Lock()
	_, populatedByStaleGen := svc.rpcRT.balanceCache[w.ID]
	svc.rpcRT.mu.Unlock()
	if populatedByStaleGen {
		t.Fatal("expected stale-gen fetchBalanceUncached not to repopulate balanceCache after purgeWallet")
	}

	// Warm cache, then SetDefaultRPC must clear caches cleanly.
	if _, err := svc.SetWalletRPC(ctx, w.ID, "", "", "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FetchBalance(ctx, w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDefaultRPC(ctx, "https://beta-rpc.example.com", "", "owner"); err != nil {
		t.Fatal(err)
	}
	bal3, err := svc.FetchBalance(ctx, w.ID)
	if err != nil || bal3.Lamports != 9_000_000_000 {
		t.Fatalf("expected immediate updated default RPC balance after SetDefaultRPC, got %+v err=%v", bal3, err)
	}

	// LockVault must clear rpcRT and block cached pre-lock hits.
	if _, err := svc.LockVault(ctx, "manual", "owner"); err != nil {
		t.Fatal(err)
	}
	svc.rpcRT.mu.Lock()
	lockedCacheLen := len(svc.rpcRT.balanceCache) + len(svc.rpcRT.historyCache)
	svc.rpcRT.mu.Unlock()
	if lockedCacheLen != 0 || !svc.rpcCacheBlocked.Load() {
		t.Fatalf("expected LockVault to clear rpcRT and block cache hits (len=%d blocked=%v)", lockedCacheLen, svc.rpcCacheBlocked.Load())
	}
	if _, err := svc.FetchBalance(ctx, w.ID); err == nil {
		t.Fatal("expected FetchBalance to fail when vault is locked")
	}

	// Close must keep caches cleared and reject reads.
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FetchBalance(ctx, w.ID); err == nil {
		t.Fatal("expected FetchBalance to fail after Service.Close")
	}
}

func (b BalanceResult) ClusterAndRPC() WalletRPCStatus {
	return WalletRPCStatus{Configured: true, Cluster: b.Cluster, Host: b.RPCHost}
}

func TestRPCRuntimeRentExemptionCacheAndCoalescing(t *testing.T) {
	t.Parallel()
	rt := newRPCRuntime(nil, nil)
	var calls atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			val, err := rt.getOrFetchRentExemption(t.Context(), "https://alpha-rpc.example.com", 165, func(context.Context) (uint64, error) {
				calls.Add(1)
				time.Sleep(15 * time.Millisecond)
				return 2_039_280, nil
			})
			if err != nil || val != 2_039_280 {
				t.Errorf("unexpected rent exemption: val=%d err=%v", val, err)
			}
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected concurrent callers to coalesce to 1 RPC fetch, got %d", got)
	}
	// Second immediate read must serve from 300s cache with 0 additional fetches.
	val2, err := rt.getOrFetchRentExemption(t.Context(), "https://alpha-rpc.example.com", 165, func(context.Context) (uint64, error) {
		calls.Add(1)
		return 1, nil
	})
	if err != nil || val2 != 2_039_280 || calls.Load() != 1 {
		t.Fatalf("expected cached rent exemption hit: val=%d calls=%d err=%v", val2, calls.Load(), err)
	}
	// clearAll must drop rentCache cleanly.
	rt.clearAll()
	val3, err := rt.getOrFetchRentExemption(t.Context(), "https://alpha-rpc.example.com", 165, func(context.Context) (uint64, error) {
		calls.Add(1)
		return 2_040_000, nil
	})
	if err != nil || val3 != 2_040_000 || calls.Load() != 2 {
		t.Fatalf("expected fresh rent exemption after clearAll: val=%d calls=%d err=%v", val3, calls.Load(), err)
	}
}
