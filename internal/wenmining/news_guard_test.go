package wenmining

import (
	"context"
	"testing"
	"time"
)

func TestNewsShockGuardPauseWideAndExpiry(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0).UTC()
	eng, err := NewEngine(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()

	// 1. Low-urgency or unrelated news must be ignored.
	if st := eng.ObserveNewsEvent("Local tech startup raises seed round", "RSS", "tech", 0.95, nil); st != nil {
		t.Fatalf("unrelated news unexpectedly triggered shock guard: %+v", st)
	}
	if st := eng.ObserveNewsEvent("Bitcoin steady ahead of open", "Wire", "macro", 0.50, []string{"BTC"}); st != nil {
		t.Fatalf("low-urgency BTC news unexpectedly triggered shock guard: %+v", st)
	}
	if eng.ActiveNewsShock() != nil {
		t.Fatalf("expected nil ActiveNewsShock initially")
	}

	// 2. High-urgency macro catalyst triggers defensive wide override.
	stWide := eng.ObserveNewsEvent("Bitcoin volatility rises before FOMC rate decision", "Reuters", "macro", 0.82, []string{"BTC"})
	if stWide == nil || stWide.Action != "wide" {
		t.Fatalf("expected wide action for 0.82 FOMC BTC event, got %+v", stWide)
	}
	if got := eng.ActiveNewsShock(); got == nil || got.Action != "wide" {
		t.Fatalf("expected ActiveNewsShock wide, got %+v", got)
	}

	// 3. Critical shock triggers pause action and broadcasts Cluster="all" instead of hardcoded devnet.
	ch, unsub := eng.Subscribe()
	defer unsub()
	stPause := eng.ObserveNewsEvent("Bitcoin flash crash amid exchange exploit", "DeskWire", "security", 0.94, []string{"BTC"})
	if stPause == nil || stPause.Action != "pause" || stPause.Severity != "critical" {
		t.Fatalf("expected critical pause action, got %+v", stPause)
	}
	select {
	case ev := <-ch:
		if ev.Event != "news.shock" || ev.Cluster != "all" {
			t.Fatalf("expected news.shock event with Cluster=all, got %+v", ev)
		}
	default:
		t.Fatalf("expected news.shock broadcast event")
	}

	// Verify session auto-commit pass pauses safely while shock is active.
	ctx := context.Background()
	st, _ := eng.StatusForWallet(ctx, "devnet", "")
	if st.NewsShock == nil || !st.NewsShock.Active || st.NewsShock.Action != "pause" {
		t.Fatalf("expected MiningStatus.NewsShock pause active, got %+v", st.NewsShock)
	}

	// 4. Advance clock past TTL -> shock auto-expires.
	now = now.Add(25 * time.Minute)
	if got := eng.ActiveNewsShock(); got != nil {
		t.Fatalf("expected ActiveNewsShock to expire after TTL, got %+v", got)
	}
}
