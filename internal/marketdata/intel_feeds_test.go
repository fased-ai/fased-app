package marketdata

import (
	"context"
	"testing"
	"time"
)

func TestAllowedUpstreamHostsIncludesDeFiLlama(t *testing.T) {
	if !allowedUpstreamHosts["api.llama.fi"] || !allowedUpstreamHosts["stablecoins.llama.fi"] {
		t.Fatalf("expected DeFiLlama hosts to be explicitly allowlisted")
	}
	if !allowedUpstreamHosts["api.hyperliquid.xyz"] || !allowedUpstreamHosts["stats-data.hyperliquid.xyz"] {
		t.Fatalf("expected Hyperliquid hosts to remain allowlisted")
	}
}

func TestMarketIntelFeedsFixtureMode(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 6, 10, 9, 30, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := context.Background()

	hl, err := svc.GetHyperliquidIntel(ctx, "week")
	if err != nil || len(hl.Vaults) == 0 || hl.TotalTVL <= 0 {
		t.Fatalf("GetHyperliquidIntel failed: %+v err=%v", hl, err)
	}

	defi, err := svc.GetDeFiLlamaIntel(ctx)
	if err != nil || len(defi.Chains) == 0 || len(defi.Protocols) == 0 || len(defi.Stablecoins) == 0 {
		t.Fatalf("GetDeFiLlamaIntel failed: %+v err=%v", defi, err)
	}

	cal, err := svc.GetEconomicCalendar(ctx, 14)
	if err != nil || len(cal.Events) == 0 {
		t.Fatalf("GetEconomicCalendar failed: %+v err=%v", cal, err)
	}

	perps, err := svc.GetPerpsMatrix(ctx, 15)
	if err != nil || len(perps.Rows) == 0 || perps.TotalVolumeUSD <= 0 {
		t.Fatalf("GetPerpsMatrix failed: %+v err=%v", perps, err)
	}

	scr, err := svc.GetScreenerHeatmap(ctx)
	if err != nil || len(scr.Sectors) == 0 || len(scr.Assets) == 0 {
		t.Fatalf("GetScreenerHeatmap failed: %+v err=%v", scr, err)
	}

	liq, err := svc.GetEstimatedLiqMap(ctx, VenueHyperliquid, "BTC")
	if err != nil || len(liq.Buckets) != 40 || liq.MarkPrice <= 0 {
		t.Fatalf("GetEstimatedLiqMap failed: %+v err=%v", liq, err)
	}

	seas, err := svc.GetSeasonality(ctx, VenueHyperliquid, "BTC")
	if err != nil || len(seas.Hourly) != 42 || len(seas.Monthly) != 12 {
		t.Fatalf("GetSeasonality failed: hourly=%d monthly=%d err=%v", len(seas.Hourly), len(seas.Monthly), err)
	}
}

func TestActiveMacroBlackoutBoundary(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 10, 9, 30, 0, 0, time.UTC)
	events := buildEconomicCalendarEvents(now, 14)
	var highEv EconomicCalendarEvent
	for _, ev := range events {
		if ev.Impact == "high" {
			highEv = ev
			break
		}
	}
	if highEv.Time == 0 {
		t.Fatal("expected at least one high-impact event")
	}

	evTime := time.Unix(highEv.Time, 0).UTC()
	// Inside 30m blackout window (20m before event) using real event list helper.
	if blocked, got := ActiveMacroBlackoutFromEvents(evTime.Add(-20*time.Minute), events, 30); !blocked || got.ID == "" {
		t.Fatalf("expected active macro blackout 20m before %s, got blocked=%v", highEv.ShortLabel, blocked)
	}
	// Static standalone helper never trips fake CPI blackouts.
	if blocked, _ := ActiveMacroBlackout(evTime.Add(-20*time.Minute), 30); blocked {
		t.Fatal("expected static ActiveMacroBlackout without live calendar service to fail open (no fake events)")
	}
	// Disabled window.
	if blocked, _ := ActiveMacroBlackoutFromEvents(evTime, events, 0); blocked {
		t.Fatal("expected zero window to never trigger blackout")
	}
}
