package wenmining

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWenminingSlotFloorAndBehindNodeRetries(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	owner := "7SZLdV14N5dru4A5YkVzx6szpfScfgMZT99T6G7ydFzp"

	t.Run("backup_without_slot_cannot_clear_post_write_floor", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"value":[null]}}`))
		}))
		defer srv.Close()
		eng, err := NewEngine(Config{DataDir: t.TempDir(), DevnetRPCURL: srv.URL, HTTPClient: srv.Client()})
		if err != nil {
			t.Fatal(err)
		}
		defer eng.Close()
		eng.advanceClusterSlotFloor("devnet", 60000)
		_, _, _, _, err = eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0)
		if err == nil || !strings.Contains(err.Error(), "RECOVERY_WINDOW_EXCEEDED") || eng.clusterSlotFloorValue("devnet") != 60000 {
			t.Fatalf("missing slot accepted or floor discarded: %v", err)
		}
	})

	t.Run("slot_floor_recovers_after_three_32016_errors", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n <= 3 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      1,
					"error":   map[string]any{"code": -32016, "message": "Minimum context slot has not been reached"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"context": map[string]any{"slot": 60100},
					"value":   []any{nil},
				},
			})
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

		eng.advanceClusterSlotFloor("devnet", 60000)
		_, _, _, _, fErr := eng.fetchAccountsSlicedWithOwners(ctx, "devnet", "", []string{owner}, -1, 0)
		if fErr != nil {
			t.Fatalf("expected recovery on 4th attempt, got err=%v (calls=%d)", fErr, calls.Load())
		}
		if calls.Load() != 4 {
			t.Fatalf("expected 4 total attempts (1 + 3 retries), got %d", calls.Load())
		}
		if eng.clusterSlotFloorValue("devnet") != 0 {
			t.Fatalf("expected cluster slot floor cleared after recovery, got %d", eng.clusterSlotFloorValue("devnet"))
		}
	})

	t.Run("callSolanaRPCForCluster_retries_32005_behind_node", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n < 3 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      1,
					"error":   map[string]any{"code": -32005, "message": "Node is behind by 5 slots"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result":  60123,
			})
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

		raw, err := eng.callSolanaRPCForCluster(ctx, "devnet", "getSlot", []any{})
		if err != nil || !strings.Contains(string(raw), "60123") {
			t.Fatalf("expected getSlot recovery from -32005, got raw=%s err=%v", string(raw), err)
		}
		if calls.Load() != 3 {
			t.Fatalf("expected 3 calls, got %d", calls.Load())
		}
	})
}
