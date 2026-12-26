package predictions

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCheckPolygonReadinessBatchedRPCAndNegRisk(t *testing.T) {
	t.Parallel()
	var batchCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		batchCalls++
		var reqs []struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqs); err != nil {
			w.WriteHeader(400)
			return
		}
		resps := make([]map[string]any, 0, len(reqs))
		for _, q := range reqs {
			var res string
			switch q.ID {
			case 10:
				res = "0x89"
			case 1: // 1.5 POL
				res = "0x14d1120d7b160000"
			case 2: // 125.501904 pUSD (125_501_904 = 0x77b01d0)
				res = "0x00000000000000000000000000000000000000000000000000000000077b01d0"
			case 3: // 50.00 Native USDC (50_000_000 = 0x2faf080)
				res = "0x0000000000000000000000000000000000000000000000000000000002faf080"
			case 4: // CTFExchange pUSD allowance = MaxUint256
				res = "0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
			case 5: // NegRiskExchange pUSD allowance = 0
				res = "0x0"
			case 6: // NegRiskAdapter pUSD allowance = 0
				res = "0x0"
			case 7: // CTF isApprovedForAll(CTFExchange) = true
				res = "0x0000000000000000000000000000000000000000000000000000000000000001"
			case 8: // CTF isApprovedForAll(NegRiskExchange) = false
				res = "0x0"
			case 9: // CTF isApprovedForAll(NegRiskAdapter) = false
				res = "0x0"
			}
			resps = append(resps, map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": res})
		}
		_ = json.NewEncoder(w).Encode(resps)
	}))
	defer srv.Close()

	cli := NewPolymarketClient(ClientConfig{
		HTTPClient: srv.Client(),
		Now:        func() time.Time { return time.Unix(1796950000, 0).UTC() },
	})
	addr := "0x1111111111111111111111111111111111111111"

	// Standard market (negRisk=false): CTFExchange USDC + CTF both approved -> Ready!
	r1, err := cli.CheckPolygonReadiness(t.Context(), "evm-1", addr, "polygon", srv.URL, false, false)
	if err != nil {
		t.Fatalf("CheckPolygonReadiness(std): %v", err)
	}
	if !r1.Ready || !r1.HasGas || !r1.USDCApproved || !r1.CTFApproved || r1.NegRiskReady {
		t.Fatalf("unexpected std readiness: %+v", r1)
	}
	if r1.POLBalance != 1.5 || r1.CollateralBalance != 125.501904 || r1.NativeUSDCBalance != 50 || r1.MissingApprovals != 4 {
		t.Fatalf("unexpected balances/missing: %+v", r1)
	}

	// Second call hits 15s cache (still 1 RPC batch call).
	if _, err := cli.CheckPolygonReadiness(t.Context(), "evm-1", addr, "polygon", srv.URL, false, false); err != nil {
		t.Fatalf("cached CheckPolygonReadiness: %v", err)
	}
	if batchCalls != 1 {
		t.Fatalf("expected 1 cached batch call, got %d", batchCalls)
	}

	// NegRisk market (negRisk=true): NegRisk allowances are 0 -> Ready=false!
	r2, err := cli.CheckPolygonReadiness(t.Context(), "evm-1", addr, "polygon", srv.URL, true, false)
	if err != nil {
		t.Fatalf("CheckPolygonReadiness(negRisk): %v", err)
	}
	if r2.Ready || r2.USDCApproved || r2.CTFApproved || r2.MissingApprovals != 4 {
		t.Fatalf("expected negRisk readiness=false, got %+v", r2)
	}

	// InvalidateReadinessCache forces fresh RPC read.
	cli.InvalidateReadinessCache(addr)
	if _, err := cli.CheckPolygonReadiness(t.Context(), "evm-1", addr, "polygon", srv.URL, false, false); err != nil {
		t.Fatalf("post-invalidate CheckPolygonReadiness: %v", err)
	}
	if batchCalls != 3 {
		t.Fatalf("expected 3 total batch calls after invalidate, got %d", batchCalls)
	}
	if _, err := cli.CheckPolygonReadiness(t.Context(), "evm-1", addr, "amoy", srv.URL, false, true); err == nil {
		t.Fatal("Polygon RPC accepted for Amoy")
	}
}
