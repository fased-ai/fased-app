package desktop

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fased-ai/fased-app/internal/core"
)

func TestPRS3bDesktopProxySingleflightUnifiedSSEAndStreaming(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "fd-s3b-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	server, err := core.Start(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve() }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Close(ctx)
	}()

	h := NewHandler(dir, fstest.MapFS{"index.html": {Data: []byte("desktop UI")}})

	// 1. Verify concurrent acquireClient calls coalesce cleanly and pool clients for 5m TTL.
	var wg sync.WaitGroup
	clients := make([]*core.Client, 8)
	errs := make([]error, 8)
	for i := range clients {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, _, _, pooled, aErr := h.acquireClient(t.Context())
			if aErr == nil && !pooled && c != nil {
				defer c.Close()
			}
			clients[idx] = c
			errs[idx] = aErr
		}(i)
	}
	wg.Wait()
	for i, aErr := range errs {
		if aErr != nil || clients[i] == nil {
			t.Fatalf("acquireClient[%d] failed: err=%v client=%v", i, aErr, clients[i])
		}
		if clients[i] != clients[0] {
			t.Fatalf("expected all concurrent acquireClient calls to coalesce onto one pooled client")
		}
	}

	// Claim session through desktop handler.
	claim, err := server.Store.IssueClaimCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	claimReq := httptest.NewRequest(http.MethodPost, "http://wails.localhost/api/v1/auth/claim", strings.NewReader(`{"code":"`+claim.Code+`","password":"desktop-s3b-password"}`))
	claimReq.Header.Set("Origin", "http://wails.localhost")
	claimReq.Header.Set("Content-Type", "application/json")
	claimRec := httptest.NewRecorder()
	h.ServeHTTP(claimRec, claimReq)
	if claimRec.Code != http.StatusOK {
		t.Fatalf("claim failed: %d %s", claimRec.Code, claimRec.Body.String())
	}
	var session struct {
		Token string `json:"sessionToken"`
	}
	if err := json.Unmarshal(claimRec.Body.Bytes(), &session); err != nil || session.Token == "" {
		t.Fatalf("decode session failed: %v (%s)", err, claimRec.Body.String())
	}

	// 2. Verify unified /api/v1/stream/sse?topics=allmids:hyperliquid,tasks passes allowlist and streams live SSE.
	proxySrv := httptest.NewServer(h)
	defer proxySrv.Close()

	sseCtx, sseCancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, proxySrv.URL+"/api/v1/stream/sse?topics=allmids:hyperliquid,tasks", nil)
	sseReq.Host = "wails.localhost"
	sseReq.Header.Set("Authorization", "Bearer "+session.Token)
	sseResp, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(sseReq)
	if err != nil {
		t.Fatalf("desktop unified SSE request failed: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.HasPrefix(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected 200 text/event-stream through desktop proxy, got %d %q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}

	br := bufio.NewReader(sseResp.Body)
	gotReady := false
	for range 10 {
		line, rErr := br.ReadString('\n')
		if rErr != nil {
			t.Fatalf("reading desktop SSE failed: %v", rErr)
		}
		if strings.Contains(line, `"type":"ready"`) {
			gotReady = true
			break
		}
	}
	if !gotReady {
		t.Fatal("expected initial ready frame from proxied /api/v1/stream/sse")
	}
	sseCancel()

	// 3. Verify normal JSON API endpoint streams cleanly via pooled buffer copy.
	healthReq := httptest.NewRequest(http.MethodGet, "http://wails.localhost/api/v1/health", nil)
	healthRec := httptest.NewRecorder()
	h.ServeHTTP(healthRec, healthReq)
	if healthRec.Code != http.StatusOK || !strings.Contains(healthRec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expected 200 JSON from streamed desktop proxy, got %d %q", healthRec.Code, healthRec.Header().Get("Content-Type"))
	}
	var payload map[string]any
	if err := json.Unmarshal(healthRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("streamed JSON invalid: %v (%q)", err, healthRec.Body.String())
	}
}
