package core

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestPR5E6NotificationTestEndpointAndHLUserStreamBridge(t *testing.T) {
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
	csrf := csrfToken(token)

	// 1. POST /api/v1/automation/notifications/test works end-to-end.
	resp := doV2JSONRequest(t, http.MethodPost, server.URL+"/api/v1/automation/notifications/test", server.URL, token, csrf, `{"source":"trade","title":"Trade alert test","body":"Live delivery check","sound":"reveal"}`, "application/json")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /notifications/test status=%d", resp.StatusCode)
	}
	var saved automation.Notification
	if err := json.NewDecoder(resp.Body).Decode(&saved); err != nil {
		t.Fatalf("decode test notification: %v", err)
	}
	if saved.Source != automation.SourceTrade || saved.Sound != "reveal" || saved.ID == "" {
		t.Fatalf("unexpected test notification: %+v", saved)
	}

	// 2. HL User WS orderUpdates + userEvents (fill + liquidation, skipping snapshots).
	if err := server.Store.hl.HandleBoundHLNotifications(hyperliquid.UserStreamEvent{
		Channel: "userEvents",
		Network: "mainnet",
		Data:    json.RawMessage(`{"isSnapshot":true,"fills":[{"coin":"BTC","px":"50000","sz":"0.1","side":"B","oid":1,"tid":1}]}`),
	}, trade.VenueOrderRef{}); err != nil {
		t.Fatal(err)
	}
	if err := server.Store.hl.HandleBoundHLNotifications(hyperliquid.UserStreamEvent{
		Channel: "userEvents",
		Network: "mainnet",
		Data:    json.RawMessage(`{"fills":[{"coin":"ETH","px":"2500","sz":"1.5","side":"B","closedPnl":"42.5","oid":101,"tid":202}],"liquidation":{"lid":9,"liquidated_ntl_pos":"12000","liquidated_account_value":"150"}}`),
	}, trade.VenueOrderRef{}); err != nil {
		t.Fatal(err)
	}
	if err := server.Store.hl.HandleBoundHLNotifications(hyperliquid.UserStreamEvent{
		Channel: "orderUpdates",
		Network: "testnet",
		Data:    json.RawMessage(`[{"order":{"coin":"SOL","side":"A","limitPx":"150","sz":"2","oid":303},"status":"rejected"}]`),
	}, trade.VenueOrderRef{}); err != nil {
		t.Fatal(err)
	}

	autoSvc, err := server.Store.automationService()
	if err != nil {
		t.Fatalf("automationService: %v", err)
	}
	list, err := autoSvc.ListNotifications(t.Context(), automation.NotificationFilter{Source: automation.SourceTrade, Limit: 20})
	if err != nil {
		t.Fatalf("ListNotifications: %v", err)
	}
	seenSnapshot := false
	seenFill := false
	seenCritLiq := false
	seenReject := false
	for _, n := range list.Notifications {
		if n.Ticker == "BTC" {
			seenSnapshot = true
		}
		if n.Ticker == "ETH" && n.Category == "fill" && n.Sound == "fill" {
			seenFill = true
		}
		if n.Category == "liquidation" && n.Severity == automation.SeverityCritical && n.Sound == "error" {
			seenCritLiq = true
		}
		if n.Ticker == "SOL" && n.Category == "reject" && n.Sound == "error" {
			seenReject = true
		}
	}
	if seenSnapshot {
		t.Fatalf("expected isSnapshot userEvents to be ignored")
	}
	if !seenFill || !seenCritLiq || !seenReject {
		t.Fatalf("missing HL WS notifications: fill=%v critLiq=%v reject=%v", seenFill, seenCritLiq, seenReject)
	}
}
