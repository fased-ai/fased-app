package hyperliquid

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type mockHLFallbackRT struct {
	restCalls atomic.Int32
}

func (m *mockHLFallbackRT) ControlledFixture() bool { return true }
func (m *mockHLFallbackRT) RoundTrip(req *http.Request) (*http.Response, error) {
	m.restCalls.Add(1)
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"status":"ok","response":{"type":"cancel","data":{"statuses":["success"]}}}`)),
		Request:    req,
	}, nil
}

func TestWSPostActionPrimaryAndTransparentRESTFallback(t *testing.T) {
	var wsCalls atomic.Int32
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				Method string `json:"method"`
				ID     uint64 `json:"id"`
			}
			if json.Unmarshal(raw, &req) != nil || req.Method != "post" {
				continue
			}
			wsCalls.Add(1)
			resp := map[string]any{
				"channel": "post",
				"data": map[string]any{
					"id": req.ID,
					"response": map[string]any{
						"type": "action",
						"payload": map[string]any{
							"status": "ok",
							"response": map[string]any{
								"type": "cancel",
								"data": map[string]any{
									"statuses": []any{"success"},
								},
							},
						},
					},
				},
			}
			out, _ := json.Marshal(resp)
			_ = conn.Write(r.Context(), websocket.MessageText, out)
		}
	}))

	rt := &mockHLFallbackRT{}
	cli, err := NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatalf("NewControlledClient: %v", err)
	}
	cli.wsPost = newWSPostTransport("testnet")
	cli.wsPost.wsURLOverride = "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	cli.wsPost.idleTimeout = 2 * time.Second
	defer cli.Close()

	intent := venuecrypto.HyperliquidCancelIntent{
		Network:    "testnet",
		Asset:      "BTC",
		AssetIndex: 0,
		OrderID:    42,
		Nonce:      1001,
	}
	signed := &venuecrypto.HyperliquidSignedAction{
		Nonce:      1001,
		SignatureR: "0x1",
		SignatureS: "0x2",
		SignatureV: 27,
	}

	// 1. Primary path hits WS post (0 REST calls).
	res, err := cli.SubmitSignedCancel(context.Background(), intent, signed, "")
	if err != nil || res.State != "cancelled" {
		t.Fatalf("expected WS post cancel success, got res=%+v err=%v", res, err)
	}
	if wsCalls.Load() != 1 || rt.restCalls.Load() != 0 {
		t.Fatalf("expected wsCalls=1 restCalls=0, got ws=%d rest=%d", wsCalls.Load(), rt.restCalls.Load())
	}
	st := cli.TransportStats()
	if !st.Enabled || !st.Connected || st.LastTransport != "ws" || st.WSRequests != 1 || st.RESTFallbacks != 0 {
		t.Fatalf("unexpected WS TransportStats: %+v", st)
	}

	// 2. Shut down WS server -> transparent fallback to REST /exchange.
	wsSrv.Close()
	cli.wsPost.Close()
	res2, err := cli.SubmitSignedCancel(context.Background(), intent, signed, "")
	if err != nil || res2.State != "cancelled" {
		t.Fatalf("expected transparent REST fallback cancel success, got res=%+v err=%v", res2, err)
	}
	if rt.restCalls.Load() != 1 {
		t.Fatalf("expected restCalls=1 on WS outage fallback, got %d", rt.restCalls.Load())
	}
	st2 := cli.TransportStats()
	if st2.LastTransport != "rest" || st2.RESTFallbacks != 1 {
		t.Fatalf("unexpected fallback TransportStats: %+v", st2)
	}
}

func TestWSPostLostReplyDoesNotReplayAction(t *testing.T) {
	var received atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if _, _, err = conn.Read(r.Context()); err == nil {
			received.Add(1)
		}
	}))
	defer srv.Close()
	rt := &mockHLFallbackRT{}
	cli, err := NewControlledClient("testnet", rt)
	if err != nil {
		t.Fatal(err)
	}
	cli.wsPost = newWSPostTransport("testnet")
	cli.wsPost.wsURLOverride = "ws" + strings.TrimPrefix(srv.URL, "http")
	defer cli.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, err = cli.postExchange(ctx, map[string]string{"action": "fixture"})
	if err == nil || ctx.Err() != nil || received.Load() != 1 || rt.restCalls.Load() != 0 || cli.TransportStats().RESTFallbacks != 0 {
		t.Fatalf("lost reply: ws=%d REST=%d err=%v", received.Load(), rt.restCalls.Load(), err)
	}
}

func TestAdapterBoundaryCancelResponse(t *testing.T) {
	for _, tc := range []struct{ name, kind, statuses, state string }{
		{"success", "cancel", `"success"`, "cancelled"},
		{"rejected", "cancel", `{"error":"not open"}`, "rejected"},
		{"other operation", "order", `"success"`, "unknown"},
		{"unexpected fill", "cancel", `{"filled":{"oid":42}}`, "unknown"},
		{"empty object", "cancel", `{}`, "unknown"},
		{"unknown object", "cancel", `{"future":true}`, "unknown"},
		{"ambiguous", "cancel", `"success",{"error":"not open"}`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			cli, err := NewControlledClient("testnet", roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				body := `{"status":"ok","response":{"type":"` + tc.kind + `","data":{"statuses":[` + tc.statuses + `]}}}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			defer cli.Close()
			intent := venuecrypto.HyperliquidCancelIntent{Network: "testnet", Asset: "BTC", OrderID: 42, Nonce: 1001}
			signed := &venuecrypto.HyperliquidSignedAction{Nonce: 1001, SignatureR: "0x1", SignatureS: "0x2", SignatureV: 27}
			got, err := cli.SubmitSignedCancel(t.Context(), intent, signed, "")
			if calls != 1 || got.State != tc.state || tc.state == "cancelled" && err != nil {
				t.Errorf("state=%q calls=%d err=%v", got.State, calls, err)
			}
		})
	}
}
