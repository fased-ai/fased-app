package automation

import (
	"context"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestEvaluateTickCrossingOneShotAndConditionReset(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	var changedCount int
	svc.SetTriggersChangedHook(func() { changedCount++ })

	ch, unsub := svc.Subscribe()
	defer unsub()

	enabled := true
	saved, err := svc.SaveTrigger(ctx, TriggerInput{
		ID:              "alert-draw-1",
		Name:            "BTC Cross 50000",
		Kind:            KindPrice,
		Enabled:         &enabled,
		OneShot:         true,
		CooldownSeconds: 60,
		Condition: TriggerCondition{
			Venue:      marketdata.VenueHyperliquid,
			Symbol:     "BTC",
			Interval:   "1m",
			Comparator: CompCrossAbove,
			Threshold:  50000,
			DrawingID:  "draw-1",
		},
		Action: TriggerAction{
			Type:     ActionNotify,
			Severity: SeverityInfo,
		},
	})
	if err != nil {
		t.Fatalf("SaveTrigger: %v", err)
	}
	if saved.Condition.DrawingID != "draw-1" {
		t.Fatalf("expected DrawingID preserved on KindPrice trigger, got %q", saved.Condition.DrawingID)
	}
	if !saved.OneShot {
		t.Fatalf("expected OneShot=true persisted")
	}
	if changedCount < 1 {
		t.Fatalf("expected OnTriggersChanged fired on SaveTrigger")
	}

	// First tick seeds LastValue below threshold without firing.
	fired, err := svc.EvaluateTick(ctx, marketdata.VenueHyperliquid, "BTC", 49900, now)
	if err != nil || fired != 0 {
		t.Fatalf("seed tick: fired=%d err=%v", fired, err)
	}

	// Second tick crosses above 50000 -> must fire immediately and auto-disable (OneShot).
	now = now.Add(2 * time.Second)
	fired, err = svc.EvaluateTick(ctx, marketdata.VenueHyperliquid, "BTC", 50050, now)
	if err != nil || fired != 1 {
		t.Fatalf("cross tick: expected fired=1, got fired=%d err=%v", fired, err)
	}

	// Verify persisted notification has non-empty default sound "reveal".
	list, err := svc.ListNotifications(ctx, NotificationFilter{Limit: 10})
	if err != nil || len(list.Notifications) == 0 {
		t.Fatalf("ListNotifications: len=%d err=%v", len(list.Notifications), err)
	}
	if list.Notifications[0].Sound != "reveal" {
		t.Fatalf("expected trigger notification sound=reveal, got %q", list.Notifications[0].Sound)
	}

	// Verify trigger auto-disabled by OneShot.
	trigs, err := svc.ListTriggers(ctx)
	if err != nil || len(trigs) != 1 {
		t.Fatalf("ListTriggers: %v", err)
	}
	if trigs[0].Enabled {
		t.Fatalf("expected OneShot trigger to auto-disable after firing")
	}
	if trigs[0].FireCount != 1 {
		t.Fatalf("expected FireCount=1, got %d", trigs[0].FireCount)
	}

	// Re-arming and moving threshold resets stale LastValue/LastFiredAt cleanly.
	updated, err := svc.SaveTrigger(ctx, TriggerInput{
		ID:              "alert-draw-1",
		Name:            "BTC Cross 51000",
		Kind:            KindPrice,
		Enabled:         &enabled,
		OneShot:         false,
		CooldownSeconds: 60,
		Condition: TriggerCondition{
			Venue:      marketdata.VenueHyperliquid,
			Symbol:     "BTC",
			Interval:   "1m",
			Comparator: CompCrossAbove,
			Threshold:  51000,
			DrawingID:  "draw-1",
		},
		Action: TriggerAction{Type: ActionNotify, Severity: SeverityInfo},
	})
	if err != nil {
		t.Fatalf("SaveTrigger update: %v", err)
	}
	if updated.LastValue != 0 || updated.LastFiredAt != 0 {
		t.Fatalf("expected stale crossing/cooldown state reset on condition change, got lastVal=%v lastFired=%d", updated.LastValue, updated.LastFiredAt)
	}

	// Drain stream events to verify trigger_updated & notification & trigger_fired arrived.
	seen := map[string]bool{}
	for len(ch) > 0 {
		ev := <-ch
		seen[ev.Type] = true
	}
	if !seen["trigger_updated"] || !seen["notification"] || !seen["trigger_fired"] {
		t.Fatalf("missing expected stream events: %+v", seen)
	}
}

func TestCandleWickTriggerAndRecordTestNotificationBypassDND(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	candles := []marketdata.Candle{
		{Time: now.Add(-time.Hour).Unix(), Open: 49500, High: 49800, Low: 49400, Close: 49700, Volume: 10},
		{Time: now.Unix(), Open: 49700, High: 50200, Low: 49600, Close: 49850, Volume: 12}, // Wick spiked above 50000 then closed below!
	}
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
		MarketReader: func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error) {
			return candles, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	enabled := true
	_, err = svc.SaveTrigger(ctx, TriggerInput{
		ID:              "wick-btc",
		Name:            "BTC Wick 50k",
		Kind:            KindPrice,
		Enabled:         &enabled,
		CooldownSeconds: 60,
		Condition: TriggerCondition{
			Venue:      marketdata.VenueHyperliquid,
			Symbol:     "BTC",
			Interval:   "1h",
			Comparator: CompCrossAbove,
			Threshold:  50000,
		},
		Action: TriggerAction{Type: ActionNotify, Severity: SeverityInfo},
	})
	if err != nil {
		t.Fatalf("SaveTrigger: %v", err)
	}
	res, err := svc.EvaluateTrigger(ctx, "wick-btc", false, true)
	if err != nil || !res.Fired {
		t.Fatalf("expected wick cross_above to fire, got fired=%v err=%v", res.Fired, err)
	}

	// Enable DND and disable trade engine, then verify RecordTestNotification still records & broadcasts.
	prefs := DefaultNotificationPreferences()
	prefs.DND = true
	tradePref := prefs.Engines[SourceTrade]
	tradePref.Enabled = false
	prefs.Engines[SourceTrade] = tradePref
	if _, err := svc.SaveNotificationPreferences(ctx, prefs); err != nil {
		t.Fatalf("SaveNotificationPreferences: %v", err)
	}
	testNtf, err := svc.RecordTestNotification(ctx, Notification{
		Source: SourceTrade,
		Title:  "Test alert",
		Body:   "End-to-end check",
	})
	if err != nil || testNtf.ID == "" {
		t.Fatalf("RecordTestNotification failed under DND: %+v err=%v", testNtf, err)
	}
	if testNtf.Sound == "" {
		t.Fatalf("expected non-empty inferred sound on test notification")
	}
}
