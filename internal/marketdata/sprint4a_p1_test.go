package marketdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestSprint4ABTCUSDFeedCloseWaitsForKrakenReconnectBackfill(t *testing.T) {
	t.Parallel()
	backfillStarted := make(chan struct{}, 1)
	releaseBackfill := make(chan struct{})
	var closedFlag atomic.Bool
	var postCloseUpserts atomic.Int32

	krakenREST := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case backfillStarted <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			return
		case <-releaseBackfill:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":[],"result":{"XXBTZUSD":[[1700000000,"95000","95100","94900","95050","95020","10",5]]}}`))
	}))
	defer krakenREST.Close()

	krakenWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		_, _, _ = c.Read(r.Context()) // read subscribe
		<-r.Context().Done()
	}))
	defer krakenWS.Close()

	feed := NewBTCUSDFeed(BTCUSDFeedConfig{
		Transport:           krakenREST.Client().Transport,
		WSHTTP:              krakenWS.Client(),
		KrakenWSURL:         strings.Replace(krakenWS.URL, "http://", "ws://", 1),
		KrakenRESTBaseURL:   krakenREST.URL,
		CoinbaseRESTBaseURL: krakenREST.URL,
		BitstampRESTBaseURL: krakenREST.URL,
		GeminiRESTBaseURL:   krakenREST.URL,
		UpsertBars: func(_ context.Context, _ string, _ []Candle, _ string) error {
			if closedFlag.Load() {
				postCloseUpserts.Add(1)
			}
			return nil
		},
	})
	feed.EnsureStarted()

	select {
	case <-backfillStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("expected Kraken reconnect backfill to start")
	}

	closeDone := make(chan struct{})
	go func() {
		feed.Close()
		closedFlag.Store(true)
		close(closeDone)
	}()

	close(releaseBackfill)
	select {
	case <-closeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("BTCUSDFeed.Close() hung waiting for reconnect backfill")
	}
	if postCloseUpserts.Load() != 0 {
		t.Fatalf("expected 0 UpsertBars after Close(), got %d", postCloseUpserts.Load())
	}
}
