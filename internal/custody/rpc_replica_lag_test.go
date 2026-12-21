package custody

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestRPCJSONCallReplicaLagRetries(t *testing.T) {
	t.Run("read_32016_retries_and_recovers", func(t *testing.T) {
		var calls atomic.Int32
		rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
			n := calls.Add(1)
			if n < 3 {
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32016,"message":"Minimum context slot has not been reached"}}`), nil
			}
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"context":{"slot":500},"value":5000}}`), nil
		})
		var res struct {
			Value uint64 `json:"value"`
		}
		ctx, scope := withRPCRuntime(t.Context(), nil)
		_, err := rpcJSONCall(ctx, rt, "https://primary.rpc.example", "getFeeForMessage", []any{"msg", map[string]any{"commitment": "finalized", "minContextSlot": 500}}, &res)
		if err != nil {
			t.Fatalf("expected -32016 retry to recover, got err=%v", err)
		}
		if scope.retries.Load() != 2 || res.Value != 5000 || calls.Load() != 3 {
			t.Fatalf("expected value=5000 after 3 calls, got value=%d calls=%d", res.Value, calls.Load())
		}
	})

	t.Run("exhausted_32016_does_not_trip_host_rate_limit_cooldown", func(t *testing.T) {
		var calls atomic.Int32
		rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32016,"message":"Minimum context slot has not been reached"}}`), nil
		})
		svc := newRPCRuntime(nil, nil)
		ctx, _ := withRPCRuntime(t.Context(), svc)
		var slot uint64
		_, err := rpcJSONCall(ctx, rt, "https://primary.rpc.example", "getSlot", []any{map[string]any{"minContextSlot": 999}}, &slot)
		if err == nil {
			t.Fatal("expected error after exhausting -32016 retries")
		}
		var callErr *rpcCallError
		if !errors.As(err, &callErr) || callErr.Code != -32016 {
			t.Fatalf("expected *rpcCallError(-32016), got %T (%v)", err, err)
		}
		var rlErr *rpcRateLimitError
		if errors.As(err, &rlErr) {
			t.Fatalf("did not expect -32016 to classify as *rpcRateLimitError: %v", err)
		}
		if _, cooling := svc.checkHostCooldown("https://primary.rpc.example"); cooling {
			t.Fatal("expected -32016 exhaustion NOT to trip host rate-limit cooldown")
		}
		if calls.Load() != 4 {
			t.Fatalf("expected 4 total attempts (1 + 3 retries), got %d", calls.Load())
		}
	})

	t.Run("sendTransaction_retries_only_32016_never_429_or_32005", func(t *testing.T) {
		var okCalls atomic.Int32
		rtOK := sprint4BRT(func(r *http.Request) (*http.Response, error) {
			n := okCalls.Add(1)
			if n < 3 {
				return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32016,"message":"Minimum context slot has not been reached"}}`), nil
			}
			return jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":"SigAccepted111"}`), nil
		})
		var sig string
		_, err := rpcJSONCall(t.Context(), rtOK, "https://primary.rpc.example", "sendTransaction", []any{"wire"}, &sig)
		if err != nil || sig != "SigAccepted111" || okCalls.Load() != 3 {
			t.Fatalf("expected sendTransaction -32016 recovery after 3 calls, got sig=%q calls=%d err=%v", sig, okCalls.Load(), err)
		}

		for _, tc := range []struct {
			name string
			resp *http.Response
		}{
			{
				name: "http_429",
				resp: &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(jsonReader(`{"error":"rate limited"}`)),
				},
			},
			{
				name: "rpc_minus_32005",
				resp: jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32005,"message":"Node is behind by 10 slots"}}`),
			},
			{
				name: "rpc_minus_32002",
				resp: jsonRPCResp(http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32002,"message":"Transaction simulation failed"}}`),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var calls atomic.Int32
				rt := sprint4BRT(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					return tc.resp, nil
				})
				var out string
				_, err := rpcJSONCall(t.Context(), rt, "https://primary.rpc.example", "sendTransaction", []any{"wire"}, &out)
				if err == nil {
					t.Fatalf("expected error on %s", tc.name)
				}
				if calls.Load() != 1 {
					t.Fatalf("sendTransaction on %s MUST execute once only, got %d", tc.name, calls.Load())
				}
			})
		}
	})
}

func jsonReader(s string) io.Reader {
	b, _ := json.Marshal(json.RawMessage(s))
	return io.NopCloser(bytesReader(b))
}

type bytesReaderT []byte

func bytesReader(b []byte) *bytesRdr { return &bytesRdr{b: b} }

type bytesRdr struct {
	b []byte
	i int
}

func (r *bytesRdr) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}
