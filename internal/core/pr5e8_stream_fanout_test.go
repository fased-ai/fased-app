package core

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

func TestPR5E8AllMidsEndpointAndSharedStreamFanout(t *testing.T) {
	// Asserts < 2s Server.Close SLA alongside multi-client WS fanout.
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
	csrf := csrfToken(token)

	// 1. GET /api/v1/market/mids returns 200 JSON snapshot.
	midsResp := doV2JSONRequest(t, http.MethodGet, server.URL+"/api/v1/market/mids?venue=hyperliquid", server.URL, token, "", "", "")
	var midsBody marketdata.AllMidsPayload
	if midsResp.StatusCode != http.StatusOK || json.NewDecoder(midsResp.Body).Decode(&midsBody) != nil {
		midsResp.Body.Close()
		t.Fatalf("expected 200 /api/v1/market/mids, got %d (%+v)", midsResp.StatusCode, midsBody)
	}
	midsResp.Body.Close()
	if !midsBody.Full || len(midsBody.Mids) == 0 {
		t.Fatalf("expected non-empty full fixture mids snapshot, got %+v", midsBody)
	}

	dialClient := func() (*websocket.Conn, func() streamOutboundFrame) {
		t.Helper()
		ticketResp := doV2JSONRequest(t, http.MethodPost, server.URL+"/api/v1/stream/ticket", server.URL, token, csrf, `{}`, "application/json")
		var tp struct {
			Ticket string `json:"ticket"`
		}
		if ticketResp.StatusCode != http.StatusOK || json.NewDecoder(ticketResp.Body).Decode(&tp) != nil || tp.Ticket == "" {
			ticketResp.Body.Close()
			t.Fatalf("ticket request failed: status=%d", ticketResp.StatusCode)
		}
		ticketResp.Body.Close()

		conn, _, dialErr := websocket.Dial(t.Context(), httpToWSURL(server.URL)+"/api/v1/stream", &websocket.DialOptions{
			Subprotocols: []string{"fased.stream.v1", "fased.ticket." + tp.Ticket},
			HTTPHeader:   http.Header{"Origin": []string{server.URL}},
		})
		if dialErr != nil {
			t.Fatalf("WS dial failed: %v", dialErr)
		}
		readFrame := func() streamOutboundFrame {
			t.Helper()
			rCtx, rCancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer rCancel()
			_, raw, rErr := conn.Read(rCtx)
			if rErr != nil {
				t.Fatalf("WS read failed: %v", rErr)
			}
			var out streamOutboundFrame
			if jErr := json.Unmarshal(raw, &out); jErr != nil {
				t.Fatalf("decode WS frame: %v", jErr)
			}
			return out
		}
		ready := readFrame()
		if ready.Type != "ready" {
			t.Fatalf("expected ready frame, got %+v", ready)
		}
		return conn, readFrame
	}

	c1, read1 := dialClient()
	c2, read2 := dialClient()

	subMsg := []byte(`{"op":"sub","topics":["allmids:hyperliquid","candle:hyperliquid:BTC:1m:standard"]}`)
	if err := c1.Write(t.Context(), websocket.MessageText, subMsg); err != nil {
		t.Fatalf("c1 write sub: %v", err)
	}
	if err := c2.Write(t.Context(), websocket.MessageText, subMsg); err != nil {
		t.Fatalf("c2 write sub: %v", err)
	}

	drainAckAndInitial := func(readFn func() streamOutboundFrame) {
		t.Helper()
		gotAck := false
		for !gotAck {
			f := readFn()
			if f.Type == "ack" {
				gotAck = true
			}
		}
	}
	drainAckAndInitial(read1)
	drainAckAndInitial(read2)

	// Publish one allmids update and one candle update directly onto the marketdata bus;
	// both clients must receive both via the shared single-marshal fanout broker.
	mdSvc, err := server.Store.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService: %v", err)
	}
	mdSvc.Publish(marketdata.Event{
		Type:      "allmids",
		Venue:     marketdata.VenueHyperliquid,
		Timestamp: time.Now().UnixMilli(),
		Payload: marketdata.AllMidsPayload{
			Venue:     marketdata.VenueHyperliquid,
			Mids:      map[string]float64{"BTC": 99123.5, "ETH": 3456.25},
			Full:      false,
			Timestamp: time.Now().UnixMilli(),
		},
	})
	mdSvc.Publish(marketdata.Event{
		Type:      "candle",
		Venue:     marketdata.VenueHyperliquid,
		Symbol:    "BTC",
		Interval:  "1m",
		Style:     "standard",
		Timestamp: time.Now().UnixMilli(),
		Payload: marketdata.Candle{
			Time:   1700000000,
			Open:   99000,
			High:   99200,
			Low:    98950,
			Close:  99123.5,
			Volume: 12.5,
		},
	})

	waitForBoth := func(label string, readFn func() streamOutboundFrame) {
		t.Helper()
		gotMids := false
		gotCandle := false
		for i := 0; i < 12 && (!gotMids || !gotCandle); i++ {
			f := readFn()
			if f.Type != "event" {
				continue
			}
			if f.Topic == "allmids:hyperliquid" {
				b, _ := json.Marshal(f.Payload)
				var p marketdata.AllMidsPayload
				if json.Unmarshal(b, &p) == nil && p.Mids["BTC"] == 99123.5 {
					gotMids = true
				}
			}
			if f.Topic == "candle:hyperliquid:BTC:1m:standard" {
				gotCandle = true
			}
		}
		if !gotMids || !gotCandle {
			t.Fatalf("%s missing fanout events: gotMids=%v gotCandle=%v", label, gotMids, gotCandle)
		}
	}
	waitForBoth("client1", read1)
	waitForBoth("client2", read2)

	// Unsubscribe both clients and close them; verify fast < 2s server shutdown.
	unsubMsg := []byte(`{"op":"unsub","topics":["allmids:hyperliquid","candle:hyperliquid:BTC:1m:standard"]}`)
	_ = c1.Write(t.Context(), websocket.MessageText, unsubMsg)
	_ = c2.Write(t.Context(), websocket.MessageText, unsubMsg)
	_ = c1.Close(websocket.StatusNormalClosure, "done")
	_ = c2.Close(websocket.StatusNormalClosure, "done")

	startClose := time.Now()
	closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := server.Close(closeCtx); err != nil {
		t.Fatalf("server.Close failed: %v", err)
	}
	closed = true
	<-serveDone
	if elapsed := time.Since(startClose); elapsed > 2*time.Second {
		t.Fatalf("server.Close exceeded 2s SLA: %v", elapsed)
	}
}

func TestRecoveryFanoutSourceAndDrain(t *testing.T) {
	one, two := fixtureStore(t), fixtureStore(t)
	a, err := one.marketDataService()
	if err != nil {
		t.Fatal(err)
	}
	b, err := two.marketDataService()
	if err != nil {
		t.Fatal(err)
	}
	const raw = "allmids:hyperliquid"
	topic, err := marketdata.ParseTopic(raw)
	if err != nil {
		t.Fatal(err)
	}
	ev := marketdata.Event{Type: "allmids", Venue: marketdata.VenueHyperliquid, Payload: "probe"}
	subA, err := a.SubscribeTopic(t.Context(), raw, topic, encodeMarketEvent, func([]byte) {})
	if err != nil {
		t.Fatal(err)
	}
	defer subA()
	got := make(chan struct{}, 1)
	subB, err := b.SubscribeTopic(t.Context(), raw, topic, encodeMarketEvent, func([]byte) {
		select {
		case got <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer subB()
	deadline := time.Now().Add(time.Second)
	for !b.BusHasSubscribers(ev) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !b.BusHasSubscribers(ev) {
		t.Fatal("second service incorrectly attached to old topic")
	}
	subA()
	subA()
	if a.BusHasSubscribers(ev) {
		t.Error("last unsubscribe did not join old feed")
	}
	b.Publish(ev)
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("replacement service lost")
	}
	subB()
	if b.BusHasSubscribers(ev) {
		t.Error("second feed leaked")
	}
}

func checkRecoveryGap[T any](t *testing.T, ch <-chan T, publish func(int)) {
	t.Helper()
	for i := 1; i <= cap(ch)*3; i++ {
		publish(i)
	}
	saw := false
	for len(ch) > 0 {
		raw, err := json.Marshal(<-ch)
		if err != nil {
			t.Fatal(err)
		}
		var event struct {
			Gap       bool  `json:"gap"`
			Timestamp int64 `json:"ts"`
		}
		if err = json.Unmarshal(raw, &event); err != nil {
			t.Fatal(err)
		}
		saw = saw || event.Gap
	}
	if !saw {
		t.Error("saturated subscriber never learned of a gap")
	}
}

func TestRecoveryStreamGaps(t *testing.T) {
	t.Run("market", func(t *testing.T) {
		b := marketdata.NewBus()
		defer b.Close()
		ch, off := b.Subscribe(marketdata.Filter{})
		defer off()
		checkRecoveryGap(t, ch, func(i int) { b.Publish(marketdata.Event{Type: "trade", Timestamp: int64(i)}) })
	})
	t.Run("intel", func(t *testing.T) {
		b := worldintel.NewBus()
		defer b.Close()
		ch, off := b.Subscribe(worldintel.StreamFilter{})
		defer off()
		checkRecoveryGap(t, ch, func(i int) { b.Publish(worldintel.StreamEvent{Type: "event", Timestamp: int64(i)}) })
	})
	t.Run("automation", func(t *testing.T) {
		b := automation.NewBus()
		defer b.Close()
		ch, off := b.Subscribe()
		defer off()
		checkRecoveryGap(t, ch, func(i int) { b.Publish(automation.StreamEvent{Type: "notification", Timestamp: int64(i)}) })
	})
}
