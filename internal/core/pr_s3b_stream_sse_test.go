package core

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPRS3bUnifiedStreamSSETopicsAndTeardown(t *testing.T) {
	// Do not run in parallel: asserts a strict < 2s Server.Close SLA.
	dir := fixtureDir(t)
	server, err := StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatalf("StartAgentFixture failed: %v", err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve() }()
	closed := false
	t.Cleanup(func() {
		if !closed {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = server.Close(ctx)
			<-serveDone
		}
	})

	token := claimFixture(t, server.Store)

	// 1. Unauthenticated unified SSE request is rejected with 401.
	unauthReq, _ := http.NewRequest(http.MethodGet, server.URL+"/api/v1/stream/sse?topics=allmids:hyperliquid", nil)
	unauthResp, err := http.DefaultClient.Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth SSE request failed: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/v1/stream/sse, got %d", unauthResp.StatusCode)
	}

	// 2. Authenticated unified SSE supports allmids:*, tasks, automation and bypasses gzip.
	sseCtx, sseCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer sseCancel()
	req, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, server.URL+"/api/v1/stream/sse?topics=allmids:hyperliquid,tasks,automation", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept-Encoding", "gzip")
	noAutoGzip := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	resp, err := noAutoGzip.Do(req)
	if err != nil {
		t.Fatalf("SSE request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /api/v1/stream/sse, got %d", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", resp.Header.Get("Content-Type"))
	}
	if ce := resp.Header.Get("Content-Encoding"); ce != "" {
		t.Fatalf("SSE must bypass gzip, got Content-Encoding=%q", ce)
	}

	reader := bufio.NewReader(resp.Body)
	readSSEData := func() (string, streamOutboundFrame) {
		t.Helper()
		var evName, dataLine string
		for {
			line, rErr := reader.ReadString('\n')
			if rErr != nil {
				t.Fatalf("read SSE line failed: %v", rErr)
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if dataLine != "" {
					var frame streamOutboundFrame
					if uErr := json.Unmarshal([]byte(dataLine), &frame); uErr != nil {
						t.Fatalf("decode SSE JSON %q: %v", dataLine, uErr)
					}
					return evName, frame
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if strings.HasPrefix(line, "event:") {
				evName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				dataLine = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}

	// First frame must be ready.
	ev1, ready := readSSEData()
	if ev1 != "ready" || ready.Type != "ready" {
		t.Fatalf("expected initial ready SSE frame, got event=%q frame=%+v", ev1, ready)
	}

	// Initial allmids snapshot or published tick arrives on event: frame with Type == "event".
	mdSvc, err := server.Store.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService: %v", err)
	}
	mdSvc.Publish(marketdata.Event{
		Type:    "allmids",
		Venue:   "hyperliquid",
		Payload: map[string]float64{"BTC": 95123.5, "SOL": 182.25},
	})

	ev2, frame := readSSEData()
	if ev2 != "frame" || frame.Type != "event" || frame.Topic != "allmids:hyperliquid" {
		t.Fatalf("expected allmids:hyperliquid SSE event frame, got event=%q frame=%+v", ev2, frame)
	}

	// 3. Server.Close tears down active SSE connections promptly (< 2s).
	startClose := time.Now()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer closeCancel()
	if err := server.Close(closeCtx); err != nil {
		t.Fatalf("Server.Close with active unified SSE failed: %v", err)
	}
	closed = true
	<-serveDone
	if elapsed := time.Since(startClose); elapsed > 2*time.Second {
		t.Fatalf("Server.Close took too long (%v) with active unified SSE stream", elapsed)
	}
}
