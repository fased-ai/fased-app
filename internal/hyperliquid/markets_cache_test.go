package hyperliquid

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type cacheTestTransport struct {
	mu          sync.Mutex
	metaCalls   atomic.Int32
	spotCalls   atomic.Int32
	dexsCalls   atomic.Int32
	hip3Calls   atomic.Int32
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
	extraHip3   atomic.Bool
	delay       time.Duration
}

func (t *cacheTestTransport) ControlledFixture() bool { return true }

func (t *cacheTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	bodyBytes, _ := io.ReadAll(req.Body)
	var payload map[string]any
	_ = json.Unmarshal(bodyBytes, &payload)
	reqType, _ := payload["type"].(string)
	dex, _ := payload["dex"].(string)

	if t.delay > 0 {
		cur := t.inFlight.Add(1)
		for {
			prev := t.maxInFlight.Load()
			if cur <= prev || t.maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(t.delay)
		t.inFlight.Add(-1)
	}

	var respBody string
	switch reqType {
	case "metaAndAssetCtxs":
		if dex == "" {
			t.metaCalls.Add(1)
			respBody = `[{"universe":[{"name":"BTC","szDecimals":5,"maxLeverage":50}]},[{"markPx":"50000","oraclePx":"50000","funding":"0.0001","openInterest":"100"}]]`
		} else {
			t.hip3Calls.Add(1)
			if dex == "xyz" && t.extraHip3.Load() {
				respBody = `[{"universe":[{"name":"XYZ100","szDecimals":2,"maxLeverage":20},{"name":"NEWCOIN","szDecimals":2,"maxLeverage":10}]},[{"markPx":"25000","oraclePx":"25000","funding":"0.0001","openInterest":"10"},{"markPx":"12.5","oraclePx":"12.5","funding":"0.0001","openInterest":"5"}]]`
			} else {
				respBody = `[{"universe":[{"name":"` + dex + `IDX","szDecimals":2,"maxLeverage":20}]},[{"markPx":"100","oraclePx":"100","funding":"0.0001","openInterest":"10"}]]`
			}
		}
	case "spotMetaAndAssetCtxs":
		t.spotCalls.Add(1)
		respBody = `[{"tokens":[{"name":"USDC","index":0,"szDecimals":2},{"name":"HYPE","index":1,"szDecimals":2}],"universe":[{"name":"HYPE/USDC","tokens":[1,0],"index":0}]},[{"markPx":"25","midPx":"25","prevDayPx":"24","dayNtlVlm":"1000"}]]`
	case "perpDexs":
		t.dexsCalls.Add(1)
		respBody = `[null,{"name":"xyz"},{"name":"dex2"},{"name":"dex3"},{"name":"dex4"},{"name":"dex5"}]`
	default:
		respBody = `{}`
	}
	return &http.Response{
		StatusCode: 200,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewBufferString(respBody)),
		Request:    req,
	}, nil
}

func TestFetchAllMarketsSingleflightParallelHip3AndSelfHealing(t *testing.T) {
	tr := &cacheTestTransport{delay: 15 * time.Millisecond}
	cli, err := NewControlledClient("mainnet", tr)
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cli.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	cli.SetMarketsCacheTTL(5*time.Minute, 15*time.Minute)

	// 1. 12 concurrent callers coalesce into 1 upstream FetchAllMarkets fan-out.
	var wg sync.WaitGroup
	snaps := make([]MarketSnapshot, 12)
	errs := make([]error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			snaps[idx], errs[idx] = cli.FetchAllMarkets(context.Background())
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("caller %d err: %v", i, e)
		}
		if len(snaps[i].Markets) != 7 {
			t.Fatalf("caller %d expected 7 markets (1 perp + 1 spot + 5 hip3), got %d", i, len(snaps[i].Markets))
		}
	}
	if tr.metaCalls.Load() != 1 || tr.spotCalls.Load() != 1 || tr.dexsCalls.Load() != 1 || tr.hip3Calls.Load() != 5 {
		t.Fatalf("expected singleflight 1x fan-out, got meta=%d spot=%d dexs=%d hip3=%d",
			tr.metaCalls.Load(), tr.spotCalls.Load(), tr.dexsCalls.Load(), tr.hip3Calls.Load())
	}
	if tr.maxInFlight.Load() < 2 {
		t.Fatalf("expected parallel fan-out across markets/HIP-3 DEXes, maxInFlight=%d", tr.maxInFlight.Load())
	}
	// Deterministic HIP-3 order preserved (xyz, dex2, dex3, dex4, dex5).
	if snaps[0].Markets[2].Dex != "xyz" || snaps[0].Markets[6].Dex != "dex5" {
		t.Fatalf("HIP-3 order not preserved: %+v", snaps[0].Markets[2:])
	}

	// 2. Subsequent hot-path call hits RAM with zero HTTP calls & O(1) lookup.
	snap2, err := cli.FetchAllMarkets(context.Background())
	if err != nil {
		t.Fatalf("cached FetchAllMarkets: %v", err)
	}
	if tr.metaCalls.Load() != 1 {
		t.Fatalf("expected cache hit with metaCalls=1, got %d", tr.metaCalls.Load())
	}
	if m, ok := snap2.LookupMarket("BTC-USDC"); !ok || m.Symbol != "BTC" {
		t.Fatalf("O(1) LookupMarket BTC-USDC failed: ok=%v m=%+v", ok, m)
	}
	if m, ok := snap2.LookupByAssetIndex(10000); !ok || !m.IsSpot {
		t.Fatalf("O(1) LookupByAssetIndex spot failed: ok=%v m=%+v", ok, m)
	}

	// 3. Self-healing cache miss refreshes once when cache age >= 10s.
	tr.extraHip3.Store(true)
	clockMu.Lock()
	curTime = curTime.Add(15 * time.Second)
	clockMu.Unlock()

	m, _, found, err := cli.LookupMarket(context.Background(), "xyz:NEWCOIN")
	if err != nil || !found || m.Symbol != "xyz:NEWCOIN" {
		t.Fatalf("expected self-healing miss to find xyz:NEWCOIN, got found=%v m=%+v err=%v", found, m, err)
	}
	if tr.metaCalls.Load() != 2 {
		t.Fatalf("expected 1 self-healing refresh (metaCalls=2), got %d", tr.metaCalls.Load())
	}

	// 4. Stale-while-revalidate window (between 5m and 15m) returns immediately and refreshes asynchronously.
	clockMu.Lock()
	curTime = curTime.Add(6 * time.Minute)
	clockMu.Unlock()
	if _, err := cli.FetchAllMarkets(context.Background()); err != nil {
		t.Fatalf("SWR FetchAllMarkets: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for tr.metaCalls.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if tr.metaCalls.Load() < 3 {
		t.Fatalf("expected SWR background refresh to increment metaCalls to 3, got %d", tr.metaCalls.Load())
	}
}
