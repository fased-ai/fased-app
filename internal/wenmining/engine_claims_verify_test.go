package wenmining

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseClaimTxBalanceDeltasAndBatchRequiredFloor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	owner := "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"
	satMint := "9GYRUQfTjz68Fuab7Mt1r9F8NT7YpV7qKyARw66RRwUE"

	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch body.Method {
		case "getTransaction":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"slot": 55500,
					"transaction": map[string]any{
						"message": map[string]any{
							"accountKeys": []any{
								map[string]any{"pubkey": owner},
								map[string]any{"pubkey": "11111111111111111111111111111111"},
							},
						},
					},
					"meta": map[string]any{
						"err":          nil,
						"fee":          5000,
						"preBalances":  []uint64{1_000_000_000, 1},
						"postBalances": []uint64{1_249_995_000, 1},
						"preTokenBalances": []any{
							map[string]any{
								"accountIndex":  1,
								"mint":          satMint,
								"owner":         owner,
								"uiTokenAmount": map[string]any{"amount": "1000000000"},
							},
						},
						"postTokenBalances": []any{
							map[string]any{
								"accountIndex":  1,
								"mint":          satMint,
								"owner":         owner,
								"uiTokenAmount": map[string]any{"amount": "3500000000"},
							},
						},
					},
				},
			})
		case "getMultipleAccounts":
			if mode == "minContextError" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      1,
					"error": map[string]any{
						"code":    -32016,
						"message": "min context slot not reached",
					},
				})
				return
			}
			slot := uint64(55600)
			if mode == "staleSlot" {
				slot = 55400
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"context": map[string]any{"slot": slot},
					"value":   []any{nil},
				},
			})
		}
	}))
	defer srv.Close()

	eng, err := NewEngine(Config{
		DataDir:      t.TempDir(),
		DevnetRPCURL: srv.URL,
		HTTPClient:   srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	deltas, err := eng.readTxBalanceDeltas(ctx, "devnet", "", "sigTestDelta1111111111111111111111111111111111", owner)
	if err != nil {
		t.Fatalf("readTxBalanceDeltas failed: %v", err)
	}
	if !deltas.Confirmed || deltas.Slot != 55500 || deltas.FeeLamports != 5000 {
		t.Fatalf("unexpected tx delta header: %+v", deltas)
	}
	if deltas.SolDeltaLamports+int64(deltas.FeeLamports) != 250_000_000 {
		t.Fatalf("expected 0.25 SOL gross delta, got %d", deltas.SolDeltaLamports+int64(deltas.FeeLamports))
	}
	if deltas.TokenDeltasByMint[satMint] != 2_500_000_000 {
		t.Fatalf("expected +2.5 SAT atom delta, got %d", deltas.TokenDeltasByMint[satMint])
	}

	eng.advanceClusterSlotFloor("devnet", deltas.Slot)
	mode = "staleSlot"
	if _, _, _, _, sErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0); sErr == nil || !strings.Contains(sErr.Error(), "RECOVERY_WINDOW_EXCEEDED") {
		t.Fatalf("expected RECOVERY_WINDOW_EXCEEDED on stale context slot below floor, got %v", sErr)
	}

	mode = "minContextError"
	if _, _, _, _, rErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0); rErr == nil || !strings.Contains(rErr.Error(), "RECOVERY_WINDOW_EXCEEDED") {
		t.Fatalf("expected RECOVERY_WINDOW_EXCEEDED on -32016 minContextSlot error, got %v", rErr)
	}

	mode = "ok"
	if _, _, _, _, okErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0); okErr != nil {
		t.Fatalf("expected fresh slot >= floor to succeed, got %v", okErr)
	}
	if eng.clusterSlotFloorValue("devnet") != 55600 {
		t.Fatalf("expected monotonic slot floor advance to 55600, got %d", eng.clusterSlotFloorValue("devnet"))
	}
}
