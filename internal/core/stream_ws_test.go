package core

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func httpToWSURL(raw string) string {
	return "ws" + strings.TrimPrefix(raw, "http")
}

func TestStreamWSTicketSecurityTopicsAndShutdown(t *testing.T) {
	// Do not run in parallel: asserts a strict < 2s wall-clock Server.Close SLA.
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

	// 1. /api/v1/stream/ticket enforces auth & CSRF.
	unauthTicket := doV2JSONRequest(t, http.MethodPost, server.URL+"/api/v1/stream/ticket", server.URL, "", "", `{}`, "application/json")
	unauthTicket.Body.Close()
	if unauthTicket.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated stream/ticket, got %d", unauthTicket.StatusCode)
	}

	noCSRF := doV2JSONRequest(t, http.MethodPost, server.URL+"/api/v1/stream/ticket", server.URL, token, "", `{}`, "application/json")
	noCSRF.Body.Close()
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF on stream/ticket, got %d", noCSRF.StatusCode)
	}

	ticketResp := doV2JSONRequest(t, http.MethodPost, server.URL+"/api/v1/stream/ticket", server.URL, token, csrf, `{}`, "application/json")
	var ticketPayload struct {
		Ticket   string `json:"ticket"`
		Protocol string `json:"protocol"`
	}
	if ticketResp.StatusCode != http.StatusOK || json.NewDecoder(ticketResp.Body).Decode(&ticketPayload) != nil || ticketPayload.Ticket == "" {
		ticketResp.Body.Close()
		t.Fatalf("expected 200 valid ticket response, got %d (%+v)", ticketResp.StatusCode, ticketPayload)
	}
	ticketResp.Body.Close()

	// 2. Reject cross-origin WS upgrade cleanly with 403 (disable keep-alives so no idle HTTP socket lingers into Shutdown).
	noKeepAliveClient := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	defer noKeepAliveClient.CloseIdleConnections()
	if _, resp, dialErr := websocket.Dial(t.Context(), httpToWSURL(server.URL)+"/api/v1/stream", &websocket.DialOptions{
		HTTPClient:   noKeepAliveClient,
		Subprotocols: []string{"fased.stream.v1", "fased.ticket." + ticketPayload.Ticket},
		HTTPHeader:   http.Header{"Origin": []string{"https://evil.example"}},
	}); dialErr == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 cross-origin WS rejection, got resp=%v err=%v", resp, dialErr)
	}

	// 3. Reject missing Origin without Bearer header.
	if _, resp, dialErr := websocket.Dial(t.Context(), httpToWSURL(server.URL)+"/api/v1/stream", &websocket.DialOptions{
		HTTPClient:   noKeepAliveClient,
		Subprotocols: []string{"fased.stream.v1", "fased.ticket." + ticketPayload.Ticket},
	}); dialErr == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 missing-Origin without Bearer WS rejection, got resp=%v err=%v", resp, dialErr)
	}

	// 4. Reject unauthenticated WS upgrade cleanly with 401.
	if _, resp, dialErr := websocket.Dial(t.Context(), httpToWSURL(server.URL)+"/api/v1/stream", &websocket.DialOptions{
		HTTPClient:   noKeepAliveClient,
		Subprotocols: []string{"fased.stream.v1"},
		HTTPHeader:   http.Header{"Origin": []string{server.URL}},
	}); dialErr == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated WS rejection, got resp=%v err=%v", resp, dialErr)
	}

	// 5. Connect with valid single-use ticket + same Origin, verify handshake & topic multiplexing.
	conn, resp, err := websocket.Dial(t.Context(), httpToWSURL(server.URL)+"/api/v1/stream", &websocket.DialOptions{
		Subprotocols: []string{"fased.stream.v1", "fased.ticket." + ticketPayload.Ticket},
		HTTPHeader:   http.Header{"Origin": []string{server.URL}},
	})
	if err != nil {
		t.Fatalf("WS Dial failed: %v (resp=%v)", err, resp)
	}
	if conn.Subprotocol() != "fased.stream.v1" {
		t.Fatalf("expected negotiated subprotocol fased.stream.v1, got %q", conn.Subprotocol())
	}

	// Ticket must be strictly single-use (replay must fail 401).
	if _, replayResp, replayErr := websocket.Dial(t.Context(), httpToWSURL(server.URL)+"/api/v1/stream", &websocket.DialOptions{
		HTTPClient:   noKeepAliveClient,
		Subprotocols: []string{"fased.stream.v1", "fased.ticket." + ticketPayload.Ticket},
		HTTPHeader:   http.Header{"Origin": []string{server.URL}},
	}); replayErr == nil || replayResp == nil || replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected replayed ticket to fail 401, got resp=%v err=%v", replayResp, replayErr)
	}

	readFrame := func() streamOutboundFrame {
		t.Helper()
		rCtx, rCancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer rCancel()
		_, raw, rErr := conn.Read(rCtx)
		if rErr != nil {
			t.Fatalf("WS Read failed: %v", rErr)
		}
		var out streamOutboundFrame
		if jErr := json.Unmarshal(raw, &out); jErr != nil {
			t.Fatalf("decode WS frame %q: %v", raw, jErr)
		}
		return out
	}

	ready := readFrame()
	if ready.Type != "ready" || ready.Protocol != "fased.stream.v1" {
		t.Fatalf("expected initial ready frame, got %+v", ready)
	}

	// Ping -> pong check.
	if err := conn.Write(t.Context(), websocket.MessageText, []byte(`{"op":"ping"}`)); err != nil {
		t.Fatalf("write ping failed: %v", err)
	}
	pong := readFrame()
	if pong.Type != "pong" {
		t.Fatalf("expected pong, got %+v", pong)
	}

	// Seed standard candle into fixture cache before subscribing Heikin Ashi + standard + orderbook topics.
	mdSvc, err := server.Store.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService failed: %v", err)
	}
	if _, err := mdSvc.GetCandles(t.Context(), marketdata.VenueHyperliquid, "SOL", "15m", marketdata.TransformOptions{Style: marketdata.StyleStandard}, 20); err != nil {
		t.Fatalf("seed GetCandles failed: %v", err)
	}

	subReq := `{"op":"sub","topics":["candle:hyperliquid:BTC:1h:standard","candle:hyperliquid:SOL:15m:heikin_ashi","orderbook:hyperliquid:BTC"]}`
	if err := conn.Write(t.Context(), websocket.MessageText, []byte(subReq)); err != nil {
		t.Fatalf("write sub failed: %v", err)
	}
	ack := readFrame()
	if ack.Type != "ack" || ack.Event != "sub" || len(ack.Topics) != 3 {
		t.Fatalf("expected 3-topic sub ack, got %+v", ack)
	}

	// Verify optional SQLite DBs were NOT initialized when only market topics were subscribed.
	for _, relDB := range []string{"worldintel/intel.sqlite", "automation/automation.sqlite", "desk/desk.sqlite"} {
		if _, statErr := os.Stat(filepath.Join(dir, relDB)); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected %s to remain absent on market-only WS subscription, statErr=%v", relDB, statErr)
		}
	}

	// Publish filtered + matching events.
	mdSvc.Publish(marketdata.Event{
		Type: "candle", Venue: "hyperliquid", Symbol: "BTC", Interval: "5m", Style: "standard",
		Payload: marketdata.Candle{Time: 1760000000, Open: 1, High: 2, Low: 1, Close: 1.5, Volume: 10},
	})
	mdSvc.Publish(marketdata.Event{
		Type: "candle", Venue: "hyperliquid", Symbol: "BTC", Interval: "1h", Style: "standard",
		Payload: marketdata.Candle{Time: 1760003600, Open: 94000, High: 94200, Low: 93900, Close: 94123, Volume: 55},
	})
	mdSvc.Publish(marketdata.Event{
		Type: "orderbook", Venue: "hyperliquid", Symbol: "BTC",
		Payload: marketdata.OrderBookSnapshot{Venue: "hyperliquid", Symbol: "BTC", Spread: 5, MidPrice: 94123},
	})

	got := make(map[string]streamOutboundFrame, 2)
	for i := 0; i < 2; i++ {
		evt := readFrame()
		if evt.Type != "event" {
			t.Fatalf("unexpected non-event WS frame: %+v", evt)
		}
		got[evt.Topic] = evt
	}
	if evt, ok := got["candle:hyperliquid:BTC:1h:standard"]; !ok || evt.Event != "candle" {
		t.Fatalf("missing or unexpected candle WS event: got=%+v", got)
	}
	if evt, ok := got["orderbook:hyperliquid:BTC"]; !ok || evt.Event != "orderbook" {
		t.Fatalf("missing or unexpected orderbook WS event: got=%+v", got)
	}

	// Unsub from candle topic.
	if err := conn.Write(t.Context(), websocket.MessageText, []byte(`{"op":"unsub","topics":["candle:hyperliquid:BTC:1h:standard"]}`)); err != nil {
		t.Fatalf("write unsub failed: %v", err)
	}
	unsubAck := readFrame()
	if unsubAck.Type != "ack" || unsubAck.Event != "unsub" || len(unsubAck.Topics) != 1 {
		t.Fatalf("expected unsub ack, got %+v", unsubAck)
	}

	// Verify Server.Close terminates cleanly even while WS connection remains open!
	http.DefaultClient.CloseIdleConnections()
	closeStart := time.Now()
	closeCtx, closeCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer closeCancel()
	if err := server.Close(closeCtx); err != nil {
		t.Fatalf("Server.Close with open WS failed: %v", err)
	}
	closed = true
	if elapsed := time.Since(closeStart); elapsed >= 2*time.Second {
		t.Fatalf("Server.Close with open WS stalled (%s)", elapsed)
	}
	if err := <-serveDone; err != nil {
		t.Fatalf("server.Serve returned error after Close: %v", err)
	}
}

func TestMarketDataSSEDerivedHeikinAshiStyleTransform(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	server, err := StartAgentFixture(t.Context(), dir, "127.0.0.1:0", "", nil)
	if err != nil {
		t.Fatalf("StartAgentFixture failed: %v", err)
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve() }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Close(ctx)
		<-serveDone
	})

	token := claimFixture(t, server.Store)
	mdSvc, err := server.Store.marketDataService()
	if err != nil {
		t.Fatalf("marketDataService failed: %v", err)
	}
	if _, err := mdSvc.GetCandles(t.Context(), "hyperliquid", "BTC", "15m", marketdata.TransformOptions{Style: marketdata.StyleStandard}, 20); err != nil {
		t.Fatalf("warm GetCandles failed: %v", err)
	}

	sseCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, server.URL+"/api/v1/market/stream?noSnapshot=1&subs=hyperliquid:BTC:15m:heikin_ashi", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{}
	httpResp, err := client.Do(req)
	if err != nil {
		t.Fatalf("SSE GET failed: %v", err)
	}
	defer httpResp.Body.Close()

	sc := bufio.NewScanner(httpResp.Body)
	sawReady := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: ready") {
			sawReady = true
			break
		}
	}
	if !sawReady {
		t.Fatalf("expected SSE ready event")
	}

	mdSvc.Publish(marketdata.Event{
		Type:     "candle",
		Venue:    "hyperliquid",
		Symbol:   "BTC",
		Interval: "15m",
		Style:    marketdata.StyleStandard,
		Payload:  marketdata.Candle{Time: 1760003600, Open: 94000, High: 94200, Low: 93900, Close: 94150, Volume: 10},
	})

	sawHA := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"style":"heikin_ashi"`) {
			sawHA = true
			break
		}
	}
	if !sawHA {
		t.Fatalf("expected SSE heikin_ashi transformed candle event")
	}
}

func TestRecoveryTasksWakeAndCatchup(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	wait := s.busNotifyChannel()
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-wait:
	default:
		t.Error("tasks loaded without waking listeners")
	}
	tk, err := e.CreateTask(ctx, tasks.Task{Name: "observe", GoalDomain: tasks.GoalTrading, GoalObjective: "observe", ScheduleKind: tasks.ScheduleEvent, ScheduleSpec: tasks.ScheduleSpec{EventFilter: "market.tick"}, ExecMode: tasks.ExecStandalone, ApprovalPolicy: tasks.ApprovalSemiAuto, Status: tasks.StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	run := tasks.TaskRun{ID: "offline-failure", TaskID: tk.ID, StartedAt: now, FinishedAt: now, Status: "failed", Error: "offline", RevisionVersion: 1}
	if _, err = e.Store().RecordRun(ctx, run, 0); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		s = reopenFixtureStore(t, s.dir)
		s.providerFixture = true
		e, err = s.tasksEngine()
		if err != nil {
			t.Fatal(err)
		}
		auto, err := s.automationService()
		if err != nil {
			t.Fatal(err)
		}
		sub, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); s.runNotificationsBridge(sub) }()
		deadline := time.Now().Add(2 * time.Second)
		var list automation.NotificationList
		for time.Now().Before(deadline) {
			list, err = auto.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceTasks})
			if err != nil || list.Total > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if err != nil || list.Total != 1 || len(list.Notifications) != 1 || list.Notifications[0].DedupeKey != "task-run:"+run.ID {
			t.Errorf("missed durable task after reconnect: %d %v", list.Total, err)
		}
		for n := 0; n < 150; n++ {
			e.PublishEvent(tasks.TaskEvent{Event: "task.run.completed", TaskID: tk.ID, Task: &tk, Run: &run})
		}
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("bridge did not drain")
		}
		runs, err := e.Store().ListRuns(ctx, tk.ID, 5)
		if err != nil || len(runs) != 1 {
			t.Fatal("recovery reran task")
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecoveryTaskNotificationDelayedReplay(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	auto, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	ev := tasks.TaskEvent{Event: "task.run.completed", Task: &tasks.Task{ID: "t", Name: "A"}, Run: &tasks.TaskRun{ID: "real", TaskID: "t", Status: "failed"}}
	if err := s.workflows().ProjectRunNotice(ctx, ev, false); err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Minute)
	if err := s.workflows().ProjectRunNotice(ctx, ev, false); err != nil {
		t.Fatal(err)
	}
	ev.Run.ID = "second"
	if err := s.workflows().ProjectRunNotice(ctx, ev, false); err != nil {
		t.Fatal(err)
	}
	list, err := auto.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceTasks})
	if err != nil || list.Total != 2 {
		t.Fatalf("want two distinct failure notices, got %d %v", list.Total, err)
	}
}

func TestRecoveryAttachRebuildsReceipts(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	plan := pairedPlan()
	members, err := e.CreateMiningGroup(ctx, plan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.wenMiningEngine(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(s.dir, "mining", "mining.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, tk := range members {
		for slot := 1; slot <= 2; slot++ {
			for leg := 0; leg < 5; leg++ {
				status := "confirmed"
				if i == 1 && slot == 2 {
					status = "failed"
				}
				id := fmt.Sprintf("%d-%d-%d", i, slot, leg)
				_, err = db.Exec(`INSERT INTO mining_entries(id,wallet_id,cluster,round_slot,kind,amount_sol,status,tx_signature,review_id,mining_task_id,created_at)
VALUES(?,?,'devnet',?,'commit',0.012,?,?,?,?,1)`, id, plan.Members[i].WalletID, slot, status, fmt.Sprintf("sig%d-%d", i, slot), fmt.Sprintf("review%d-%d", i, slot), tk.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s = reopenFixtureStore(t, s.dir)
	s.providerFixture = true
	e, err = s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	sub, cancel := context.WithCancel(ctx)
	defer cancel()
	s.startTaskEventBridge(sub, e)
	s.startTaskEventBridge(sub, e)
	s.busNotifyMu.Lock()
	handle := s.taskBridge
	s.busNotifyMu.Unlock()
	if _, err = s.wenMiningEngine(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a, _ := e.Store().GetTask(ctx, members[0].ID)
		b, _ := e.Store().GetTask(ctx, members[1].ID)
		if a.MiningRounds == 2 && b.Status == tasks.StatusPaused {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-handle.done:
	case <-time.After(3 * time.Second):
		t.Fatal("bridge did not stop")
	}
	for i, tk := range members {
		got, err := e.Store().GetTask(ctx, tk.ID)
		if err != nil || got.RunCount != 0 || (i == 0 && (got.MiningRounds != 2 || got.Status != tasks.StatusCompleted)) || (i == 1 && (got.MiningRounds != 1 || got.Status != tasks.StatusPaused)) {
			t.Errorf("incorrect durable member %d rounds=%d status=%s runs=%d err=%v", i, got.MiningRounds, got.Status, got.RunCount, err)
		}
	}
}

func TestRecoveryOutboundAndTriggerGuards(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	q := make(chan []byte, streamOutboundBufferSize)
	put := streamWriterQueue(ctx, q)
	for i := 0; i < cap(q); i++ {
		put([]byte("old"))
	}
	put([]byte("latest"))
	var last string
	gap := false
	for len(q) > 0 {
		last = string(<-q)
		gap = gap || strings.Contains(last, `"gap":true`)
	}
	if !gap || last != "latest" {
		t.Fatal("last frame or gap missing")
	}
	cancel()
	put([]byte("after"))
	if len(q) != 0 {
		t.Fatal("enqueued after close")
	}
	ev := wenmining.MiningEvent{Event: "round.opened", Cluster: "devnet", RoundSlot: 23}
	round := wenmining.RoundTelemetry{Cluster: "devnet", ProgramID: "program", LedgerID: "ledger", RoundSlot: 23, Phase: "commit", RemainingSec: 200, Source: "devnet-rpc"}
	if !validTaskOpening(ev, round, false) {
		t.Fatal("verified round not admitted")
	}
	for _, change := range []func(*wenmining.MiningEvent, *wenmining.RoundTelemetry){
		func(e *wenmining.MiningEvent, r *wenmining.RoundTelemetry) { e.Event = "round.updated" },
		func(e *wenmining.MiningEvent, r *wenmining.RoundTelemetry) { r.Phase = "reveal" },
		func(e *wenmining.MiningEvent, r *wenmining.RoundTelemetry) { e.RoundSlot++ },
		func(e *wenmining.MiningEvent, r *wenmining.RoundTelemetry) { r.Source = "simulation" },
		func(e *wenmining.MiningEvent, r *wenmining.RoundTelemetry) { e.Gap = true },
	} {
		copyEv, copyRound := ev, round
		change(&copyEv, &copyRound)
		if validTaskOpening(copyEv, copyRound, false) {
			t.Fatal("unproven opening admitted")
		}
	}
}

func TestRecoveryRejectsUncommittedNotice(t *testing.T) {
	s := fixtureStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	e, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	auto, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.runNotificationsBridge(ctx) }()
	defer func() { cancel(); <-done }()
	// Establish attachment before checking the ordered hints, then use a
	// second committed stop as the barrier. Synthetic stops have no authority.
	if _, err = e.KillAll(ctx, "attached", "owner"); err != nil {
		t.Fatal(err)
	}
	fake := tasks.TaskEvent{Event: "task.run.completed", TaskID: "missing", Task: &tasks.Task{ID: "missing", Name: "unknown"}, Run: &tasks.TaskRun{TaskID: "missing", ID: "uncommitted", Status: "failed"}}
	deadline := time.Now().Add(2 * time.Second)
	sent := false
	for time.Now().Before(deadline) {
		list, err := auto.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceTasks})
		if err != nil {
			t.Fatal(err)
		}
		ready := false
		for _, n := range list.Notifications {
			if n.DedupeKey == "task-run:uncommitted" {
				t.Fatal("published an uncommitted task notification")
			}
			if n.Kind == "kill_switch" {
				switch n.Body {
				case "attached":
					if !sent {
						sent = true
						e.PublishEvent(fake)
						e.PublishEvent(tasks.TaskEvent{Event: tasks.TasksKilled, Reason: "forged"})
						if _, err = e.KillAll(ctx, "barrier", "owner"); err != nil {
							t.Fatal(err)
						}
					}
				case "barrier":
					ready = true
				default:
					t.Fatal("uncommitted task stop alert")
				}
			}
		}
		if ready {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("bridge did not consume barrier")
}

func TestStreamControllerCancelledSession(t *testing.T) {
	s := fixtureStore(t)
	h := &HTTPHandler{store: s}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mux, _ := h.streamSession(ctx)
	defer mux.stopAll()
	if err := mux.subscribe("tasks"); err != nil {
		t.Fatal(err)
	}
	if err := mux.subscribe("tasks"); err != nil {
		t.Fatal(err)
	}
	cancel()
	mux.wait()
	if got := mux.unsubscribe([]string{"tasks"}); len(got) != 0 {
		t.Error("cancelled topic retained after reader exit")
	}
	if err := mux.subscribe("tasks"); !errors.Is(err, context.Canceled) {
		t.Errorf("closed session accepted subscription: %v", err)
	}
	mux.wait()
}

func TestStreamControllerReplacement(t *testing.T) {
	h := &HTTPHandler{store: fixtureStore(t)}
	mux, _ := h.streamSession(t.Context())
	defer func() { mux.stopAll(); mux.wait() }()
	if err := mux.subscribe("tasks"); err != nil {
		t.Fatal(err)
	}
	mux.topicMu.Lock()
	old := mux.activeTopics["tasks"]
	mux.topicMu.Unlock()
	if got := mux.unsubscribe([]string{"tasks", "tasks"}); len(got) != 1 {
		t.Fatalf("removed %v", got)
	}
	if err := mux.subscribe("tasks"); err != nil {
		t.Fatal(err)
	}
	mux.finish("tasks", old)
	released := false
	if mux.attachRelease("tasks", old, t.Context(), func() { released = true }) || !released {
		t.Error("late provider acquisition kept the old listener")
	}
	if got := mux.unsubscribe([]string{"tasks"}); len(got) != 1 {
		t.Fatal("old reader removed the replacement")
	}
}

func TestStreamControllerReplayCutoff(t *testing.T) {
	s := fixtureStore(t)
	s.providerFixture = true
	ts, token, _ := startV2HTTPTestServer(t, s)
	for _, path := range []string{"stream/sse?topics=candle:hyperliquid:BTC:1m&to=1700000000", "stream?to=", "market/stream?venue=hyperliquid&symbol=BTC&interval=1m&to=1700000000"} {
		resp := doV2JSONRequest(t, http.MethodGet, ts.URL+"/api/v1/"+path, "", token, "", "", "text/event-stream")
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s returned %d", path, resp.StatusCode)
		}
	}
}

func TestStopNoticeCommittedIdentity(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	engine, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	auto, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	hint := tasks.TaskEvent{Event: tasks.TasksKilled, Reason: "forged"}
	project := s.workflows().ProjectRunNotice
	if err = engine.DeliverNotices(ctx, &hint, project); err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"one", "two"} {
		if _, err = engine.KillAll(ctx, reason, "owner"); err != nil {
			t.Fatal(err)
		}
	}
	err = engine.DeliverNotices(ctx, &hint, func(ctx context.Context, ev tasks.TaskEvent, recovered bool) error {
		if err := project(ctx, ev, recovered); err != nil {
			return err
		}
		return context.DeadlineExceeded
	})
	if err != context.DeadlineExceeded {
		t.Fatal("did not interrupt acknowledgement", err)
	}
	now = now.Add(5 * time.Minute)
	if err = engine.DeliverNotices(ctx, nil, project); err != nil {
		t.Fatal(err)
	}
	list, err := auto.ListNotifications(ctx, automation.NotificationFilter{Source: automation.SourceTasks})
	if err != nil || list.Total != 2 {
		t.Fatalf("want exactly two stops: %d %v", list.Total, err)
	}
	bodies := map[string]bool{}
	for _, n := range list.Notifications {
		if n.Severity != automation.SeverityCritical || n.Kind != "kill_switch" {
			t.Fatal("lost critical stop")
		}
		bodies[n.Body] = true
	}
	if !bodies["one"] || !bodies["two"] {
		t.Fatal("did not use committed stop reasons")
	}
}

func TestD6UnsubscribeDuringFraming(t *testing.T) {
	h := &HTTPHandler{store: fixtureStore(t)}
	mux, out := h.streamSession(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	lease := &streamLease{cancel: cancel, release: cancel}
	mux.activeTopics["tasks"] = lease
	ch := make(chan int, 1)
	ch <- 1
	close(ch)
	forwardTopic(mux, ctx, "tasks", lease, ch, func() {}, func(int) streamOutboundFrame {
		mux.unsubscribe([]string{"tasks"})
		return streamOutboundFrame{Event: "task.updated"}
	})
	mux.wait()
	if len(out) != 0 {
		t.Fatal("detached reader delivered a late frame")
	}
}

func TestD6TicketExpiryAndIsolation(t *testing.T) {
	now := time.Unix(123, 0)
	h := &HTTPHandler{store: &Store{now: func() time.Time { return now }}}
	issue := func(session string) string {
		key, _, err := h.issueStreamTicket(session)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	a, b, c := issue("a"), issue("b"), issue("c")
	h.closeSessionStreams(func(hash string) bool { return hash == tokenHash("a") })
	if h.consumeStreamTicket(a) != "" || h.consumeStreamTicket(b) != "b" {
		t.Fatal("ticket isolation")
	}
	now = now.Add(streamTicketTTL)
	if h.consumeStreamTicket(c) != "" {
		t.Fatal("accepted at expiry")
	}
}

func TestD6TaskScopeAndResync(t *testing.T) {
	e := tasks.TaskEvent{TaskID: "other", Event: tasks.RunCompleted}
	if kind, payload := e.ForSubscriber("mine"); kind != "" || payload != nil {
		t.Fatal("unrelated task forwarded")
	}
	e.Gap = true
	if kind, payload := e.ForSubscriber("mine"); kind != "tasks.resync" || payload != nil {
		t.Fatal("missed event did not request a private rescan")
	}
	e.Event = tasks.TasksKilled
	if kind, payload := e.ForSubscriber("mine"); kind != tasks.TasksKilled || payload == nil {
		t.Fatal("global stop filtered")
	}
}

func TestD6TicketCapacity(t *testing.T) {
	now := time.Unix(456, 0)
	h := &HTTPHandler{store: &Store{now: func() time.Time { return now }}}
	var oldest, newest string
	for i := 0; i <= maxStreamTickets; i++ {
		key, _, err := h.issueStreamTicket("session")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			oldest = key
		}
		newest = key
		now = now.Add(time.Millisecond)
	}
	if len(h.streamTickets) != maxStreamTickets || h.consumeStreamTicket(oldest) != "" || h.consumeStreamTicket(newest) != "session" {
		t.Fatal("wrong ticket eviction")
	}
}

func TestD6TaskResyncWire(t *testing.T) {
	h := &HTTPHandler{store: fixtureStore(t)}
	mux, out := h.streamSession(t.Context())
	defer mux.wait()
	defer mux.stopAll()
	if err := mux.subscribe("task:visible"); err != nil {
		t.Fatal(err)
	}
	eng, err := h.store.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	eng.PublishEvent(tasks.TaskEvent{TaskID: "other", Event: tasks.RunCompleted, Gap: true})
	eng.PublishEvent(tasks.TaskEvent{TaskID: "visible", Event: tasks.RunCompleted})
	for _, want := range []string{"tasks.resync", string(tasks.RunCompleted)} {
		select {
		case raw := <-out:
			var f streamOutboundFrame
			if json.Unmarshal(raw, &f) != nil || f.Topic != "task:visible" || f.Event != want || strings.Contains(string(raw), "other") {
				t.Fatalf("unexpected frame %s", raw)
			}
			if f.Gap != (want == "tasks.resync") || f.Gap != (f.Payload == nil) {
				t.Fatalf("invalid resync %s", raw)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing task frame")
		}
	}
}

func TestDraftRunNoticePreference(t *testing.T) {
	s, ctx := fixtureStore(t), t.Context()
	auto, err := s.automationService()
	if err != nil {
		t.Fatal(err)
	}
	eng, err := s.tasksEngine()
	if err != nil {
		t.Fatal(err)
	}
	task, err := eng.InstantiateTemplate(ctx, "orderflow-liquidation-sentinel", tasks.Task{Status: tasks.StatusDraft, ExecMode: tasks.ExecStandalone})
	if err != nil {
		t.Fatal(err)
	}
	prefs, err := auto.GetNotificationPreferences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true, false} {
		prefs.Engines[automation.SourceTasks].Events["runs"] = enabled
		if _, err = auto.SaveNotificationPreferences(ctx, prefs); err != nil {
			t.Fatal(err)
		}
		run, err := eng.RunTaskNow(ctx, task.ID, tasks.RunInput{TriggerSource: "manual"})
		if err != nil || run.Status != "completed" {
			t.Fatalf("observation %s: %v", run.Status, err)
		}
		count := 0
		if err = eng.DeliverNotices(ctx, nil, func(_ context.Context, ev tasks.TaskEvent, _ bool) error {
			if ev.Run != nil && ev.Run.ID == run.ID {
				count++
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if (count == 1) != enabled || count > 1 {
			t.Fatalf("routine notices enabled=%v, queued=%d", enabled, count)
		}
	}
}
