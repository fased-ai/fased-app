package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/core"
)

func TestSprint4ADesktopClientPoolingAndReconnect(t *testing.T) {
	t.Parallel()
	var healthHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/health" {
			healthHits.Add(1)
			_, _ = w.Write([]byte(`{"status":"ok","apiVersion":"1","instanceId":"pool-inst"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	var dials atomic.Int32
	h := NewHandler(t.TempDir(), nil)
	defer h.Close()
	h.newClient = func(_ context.Context, _ string) (*core.Client, bool, json.RawMessage, error) {
		dials.Add(1)
		return &core.Client{
			Endpoint: core.Endpoint{URL: srv.URL, InstanceID: "pool-inst"},
			HTTP:     srv.Client(),
		}, false, nil, nil
	}

	for i := 0; i < 4; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/health", nil)
		req.Host = "wails.localhost"
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("req %d: expected 200, got %d (%s)", i, rec.Code, rec.Body.String())
		}
	}
	if dials.Load() != 1 {
		t.Fatalf("expected 1 pooled client dial for 4 requests, got %d", dials.Load())
	}
	if healthHits.Load() != 4 {
		t.Fatalf("expected 4 health forwards, got %d", healthHits.Load())
	}
}

func TestSprint4ALongLivedSSEUnboundedAndAgentSSECapped(t *testing.T) {
	t.Parallel()
	// Confirm streamSSEResponse with limit=0 streams past sseStreamResponseLimit without truncation.
	const overLimit = sseStreamResponseLimit + 64*1024
	payload := bytes.Repeat([]byte("a"), overLimit)
	rec := httptest.NewRecorder()
	streamSSEResponse(t.Context(), rec, bytes.NewReader(payload), 0)
	if rec.Body.Len() != overLimit {
		t.Fatalf("long-lived SSE truncated at %d, want %d", rec.Body.Len(), overLimit)
	}
	// Bounded Agent V2 SSE remains capped at sseStreamResponseLimit.
	recBounded := httptest.NewRecorder()
	streamSSEResponse(t.Context(), recBounded, bytes.NewReader(payload), sseStreamResponseLimit)
	if recBounded.Body.Len() != sseStreamResponseLimit {
		t.Fatalf("bounded SSE expected cap %d, got %d", sseStreamResponseLimit, recBounded.Body.Len())
	}
	if !isLongLivedSSERoute("/api/v1/market/stream") || !isLongLivedSSERoute("/api/v1/mining/stream") {
		t.Fatal("expected market/mining streams to be classified as long-lived SSE routes")
	}
	if isLongLivedSSERoute("/api/v1/agents/v2/threads/t1/messages") {
		t.Fatal("agent turn stream should remain bounded")
	}
}

func TestSprint4AWebSocketProxyAndNonHijacker501(t *testing.T) {
	t.Parallel()
	// 1. Upstream echo WebSocket server pretending to be Core /api/v1/stream.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/stream" {
			http.NotFound(w, r)
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			Subprotocols:       []string{"fased.stream.v1"},
			InsecureSkipVerify: true,
		})
		if err != nil {
			return
		}
		defer c.CloseNow()
		mt, data, err := c.Read(r.Context())
		if err != nil {
			return
		}
		_ = c.Write(r.Context(), mt, append([]byte("echo:"), data...))
		_ = c.Close(websocket.StatusNormalClosure, "done")
	}))
	defer upstream.Close()

	h := NewHandler(t.TempDir(), nil)
	defer h.Close()
	h.newClient = func(_ context.Context, _ string) (*core.Client, bool, json.RawMessage, error) {
		return &core.Client{
			Endpoint: core.Endpoint{URL: upstream.URL, InstanceID: "ws-inst"},
			HTTP:     upstream.Client(),
		}, false, nil, nil
	}

	// Non-hijacker ResponseWriter returns 501 cleanly.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/stream", nil)
	req.Host = "wails.localhost"
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 without http.Hijacker, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Real HTTP server with hijacker proxies WebSocket frames bidirectionally.
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "wails.localhost"
		h.ServeHTTP(w, r)
	}))
	defer proxySrv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	wsURL := strings.Replace(proxySrv.URL, "http://", "ws://", 1) + "/api/v1/stream"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Origin": []string{"http://wails.localhost"}},
		Subprotocols: []string{"fased.stream.v1"},
	})
	if err != nil {
		t.Fatalf("ws dial via desktop proxy failed: %v", err)
	}
	defer conn.CloseNow()
	if err := conn.Write(ctx, websocket.MessageText, []byte("ping-stream")); err != nil {
		t.Fatalf("ws write failed: %v", err)
	}
	_, reply, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("ws read failed: %v", err)
	}
	if string(reply) != "echo:ping-stream" {
		t.Fatalf("unexpected ws reply: %q", string(reply))
	}
}
