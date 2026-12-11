package hyperliquid

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func (f roundTripFunc) ControlledFixture() bool                           { return true }

func TestSelectTrackedHip3DexsBoundsTestnet295DexStormAndPreservesIndex(t *testing.T) {
	t.Parallel()
	all := make([]hip3DexItem, 0, 295)
	for i := uint32(1); i <= 295; i++ {
		name := fmt.Sprintf("spam%d", i)
		if i == 173 {
			name = "xyz"
		}
		all = append(all, hip3DexItem{index: i, name: name})
	}
	testnetPicked := selectTrackedHip3Dexs(all, true)
	if len(testnetPicked) != 1 || testnetPicked[0].name != "xyz" || testnetPicked[0].index != 173 {
		t.Fatalf("expected Testnet to track only canonical xyz at exact L1 dexIndex=173, got %+v", testnetPicked)
	}
	mainnetPicked := selectTrackedHip3Dexs(all, false)
	if len(mainnetPicked) != maxTrackedHip3Dexs || mainnetPicked[0].name != "xyz" || mainnetPicked[0].index != 173 {
		t.Fatalf("expected Mainnet to cap at %d with canonical xyz first (index 173), got len=%d first=%+v", maxTrackedHip3Dexs, len(mainnetPicked), mainnetPicked[0])
	}
}

func TestFetchAccountStateTestnet295DexesDedupeAndExtraAgents(t *testing.T) {
	t.Parallel()
	var clearinghouseCalls atomic.Int32
	var perpDexsCalls atomic.Int32

	// Build a realistic 295-dex Testnet perpDexs list with "xyz" at index 173.
	rawDexs := make([]any, 296)
	for i := 1; i <= 295; i++ {
		name := fmt.Sprintf("junk%d", i)
		if i == 173 {
			name = "xyz"
		}
		rawDexs[i] = map[string]any{"name": name}
	}
	perpDexsBytes, _ := json.Marshal(rawDexs)

	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(req.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		reqType, _ := payload["type"].(string)
		dex, _ := payload["dex"].(string)

		var respBody string
		switch reqType {
		case "perpDexs":
			perpDexsCalls.Add(1)
			respBody = string(perpDexsBytes)
		case "clearinghouseState":
			clearinghouseCalls.Add(1)
			if dex == "" {
				respBody = `{"marginSummary":{"accountValue":"999.0","totalNtlPos":"0.0","totalRawUsd":"999.0","totalMarginUsed":"0.0"},"crossMaintenanceMarginUsed":"0.0","withdrawable":"999.0","assetPositions":[]}`
			} else if dex == "xyz" {
				respBody = `{"marginSummary":{"accountValue":"0.0","totalNtlPos":"0.0","totalRawUsd":"0.0","totalMarginUsed":"0.0"},"crossMaintenanceMarginUsed":"0.0","withdrawable":"0.0","assetPositions":[]}`
			} else {
				t.Errorf("unexpected Testnet junk dex clearinghouseState call: %q", dex)
				respBody = `{"marginSummary":{"accountValue":"0.0"},"withdrawable":"0.0","assetPositions":[]}`
			}
		case "frontendOpenOrders", "openOrders":
			respBody = `[]`
		case "spotClearinghouseState":
			respBody = `{"balances":[]}`
		case "extraAgents":
			respBody = `[{"name":"FasedTest","address":"0x5f3f000000000000000000000000000000002b50","validUntil":4102444800000}]`
		default:
			respBody = `{}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	})

	cli, err := NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	userAddr := "0xE963c638959E8d15269ED65Ac101da08b536Fafa"

	// Fire 4 concurrent FetchAccountState calls (simulating #wallets/api opening).
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, sErr := cli.FetchAccountState(context.Background(), userAddr)
			if sErr != nil {
				t.Errorf("FetchAccountState failed: %v", sErr)
				return
			}
			if !strings.HasPrefix(st.AccountValue, "999") {
				t.Errorf("expected AccountValue 999, got %q", st.AccountValue)
			}
		}()
	}
	wg.Wait()

	// Must have queried ONLY core ("") + "xyz" (2 total, NOT 296*4 = 1184!).
	if got := clearinghouseCalls.Load(); got > 4 {
		t.Fatalf("expected <= 4 clearinghouseState calls across 4 concurrent requests, got %d", got)
	}
	if got := perpDexsCalls.Load(); got != 1 {
		t.Fatalf("expected 1 cached perpDexs call, got %d", got)
	}

	agents, err := cli.FetchExtraAgents(context.Background(), userAddr)
	if err != nil || len(agents) != 1 || agents[0].Name != "FasedTest" {
		t.Fatalf("unexpected FetchExtraAgents result: agents=%+v err=%v", agents, err)
	}
}
