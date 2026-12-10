package trade

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPaperTradeNotificationsLifecycle(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	price := 100.0
	var mu sync.Mutex
	var got []TradeNotification

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
		MarketReader: func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error) {
			out := make([]marketdata.Candle, 20)
			for i := range out {
				out[i] = marketdata.Candle{
					Time:   now.Add(time.Duration(i-19) * time.Minute).Unix(),
					Open:   price,
					High:   price * 1.001,
					Low:    price * 0.999,
					Close:  price,
					Volume: 100,
				}
			}
			return out, nil
		},
		OnTradeNotification: func(ctx context.Context, n TradeNotification) {
			mu.Lock()
			got = append(got, n)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// 1. Paper market fill with attached SL/TP -> emits fill alert.
	plan, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "SOL",
		Interval:      "1m",
		Strategy:      StrategyMarket,
		Side:          SideBuy,
		Quantity:      1,
		Leverage:      5,
		MarginMode:    "isolated",
		StopPrice:     95,
		TargetPrice:   110,
		ExecutionMode: ExecutionModePaper,
		AccountID:     ExecutionModePaper,
	})
	if err != nil || plan.Status != StatusFilled {
		t.Fatalf("SubmitOrder market: status=%s err=%v", plan.Status, err)
	}

	// 2. Resting limit plan then cancel -> emits cancel alert.
	lim, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "SOL",
		Interval:      "1m",
		Strategy:      StrategyLimit,
		Side:          SideBuy,
		Quantity:      1,
		EntryPrice:    80,
		TimeInForce:   "gtc",
		ExecutionMode: ExecutionModePaper,
		AccountID:     ExecutionModePaper,
	})
	if err != nil {
		t.Fatalf("SubmitOrder limit: %v", err)
	}
	if _, err := svc.CancelPlan(ctx, lim.ID); err != nil {
		t.Fatalf("CancelPlan: %v", err)
	}

	// 3. Tick hits Take Profit (110) -> emits stop alert with EventKey="stops" & Sound="win".
	now = now.Add(time.Minute)
	price = 111
	if _, err := svc.ProcessTick(ctx, marketdata.VenueHyperliquid, "SOL", 111, now.Unix()); err != nil {
		t.Fatalf("ProcessTick TP: %v", err)
	}

	// 4. Open high-leverage isolated long then crash price -> emits critical liquidation alert.
	price = 100
	if _, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "ETH",
		Interval:      "1m",
		Strategy:      StrategyMarket,
		Side:          SideBuy,
		Quantity:      10,
		Leverage:      20,
		MarginMode:    "isolated",
		ExecutionMode: ExecutionModePaper,
		AccountID:     ExecutionModePaper,
	}); err != nil {
		t.Fatalf("SubmitOrder isolated: %v", err)
	}
	now = now.Add(time.Minute)
	price = 90
	if _, err := svc.ProcessTick(ctx, marketdata.VenueHyperliquid, "ETH", 90, now.Unix()); err != nil {
		t.Fatalf("ProcessTick liq: %v", err)
	}

	// 5. Activate kill switch -> emits critical kill_switch alert; subsequent order emits rejection alert.
	if _, err := svc.SetKillSwitch(ctx, true, "test halt", "owner"); err != nil {
		t.Fatalf("SetKillSwitch: %v", err)
	}
	if _, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "SOL",
		Interval:      "1m",
		Strategy:      StrategyMarket,
		Side:          SideBuy,
		Quantity:      1,
		ExecutionMode: ExecutionModePaper,
		AccountID:     ExecutionModePaper,
	}); err == nil {
		t.Fatalf("expected kill switch rejection")
	}

	mu.Lock()
	defer mu.Unlock()
	hasFill := false
	hasCancel := false
	hasStop := false
	hasCritLiq := false
	hasKill := false
	hasReject := false
	for _, n := range got {
		switch {
		case n.EventKey == "fills" && n.Category == "fill":
			hasFill = true
		case n.EventKey == "cancels":
			hasCancel = true
		case n.EventKey == "stops":
			hasStop = true
		case n.EventKey == "liquidations" && n.Severity == "critical" && n.Sound == "error":
			hasCritLiq = true
		case n.Category == "kill_switch" && n.Severity == "critical":
			hasKill = true
		case n.EventKey == "rejections" && n.Sound == "error":
			hasReject = true
		}
	}
	if !hasFill || !hasCancel || !hasStop || !hasCritLiq || !hasKill || !hasReject {
		t.Fatalf("missing expected trade notifications: fill=%v cancel=%v stop=%v critLiq=%v kill=%v reject=%v (total=%d)",
			hasFill, hasCancel, hasStop, hasCritLiq, hasKill, hasReject, len(got))
	}
}
