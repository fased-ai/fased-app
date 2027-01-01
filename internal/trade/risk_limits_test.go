package trade

import (
	"errors"
	"math"
	"strconv"
	"testing"
	"time"
)

func TestRiskClockRollbackPreservesBudgetAndExit(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Date(2026, 10, 2, 0, 0, 1, 0, time.UTC)
	reservationClock(&cfg, func() time.Time { return now })
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	q := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: 1}
	if _, err = s.SubmitOrder(ctx, q); err != nil {
		t.Fatal(err)
	}
	day := now.Format(time.DateOnly)
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(-2 * time.Second)
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pol, err := s.refreshPolicyDay(ctx)
	if err != nil || pol.DailyLossDay != day || pol.Simulation.Paper.DailyNotionalUSD != 100 {
		t.Errorf("rewound day %v volume %v %v", pol.DailyLossDay, pol.Simulation.Paper.DailyNotionalUSD, err)
	}
	if _, err = s.SubmitOrder(ctx, q); !errors.Is(err, ErrRiskRejected) {
		t.Errorf("new exposure allowed during clock rollback %v", err)
	}
	if _, err = s.ClosePaperPosition(ctx, "BTC", 0); err != nil {
		t.Fatalf("exit unavailable %v", err)
	}
	now = now.Add(3 * time.Second)
	pol, err = s.refreshPolicyDay(ctx)
	if err != nil || pol.DailyLossDay != day || pol.Simulation.Paper.DailyLossUSD <= 0 || pol.Simulation.Paper.DailyNotionalUSD != 100 {
		t.Errorf("budget lost on clock recovery %v %v", pol.Simulation.Paper, err)
	}
	now = now.Add(24 * time.Hour)
	pol, err = s.refreshPolicyDay(ctx)
	if err != nil || pol.Simulation.Paper.DailyLossUSD != 0 || pol.Simulation.Paper.DailyNotionalUSD != 0 {
		t.Errorf("new UTC day %v %v", pol.Simulation.Paper, err)
	}
}

func TestRiskSubcentNotionalAcrossRestart(t *testing.T) {
	for _, kind := range []string{"story", "cluster", "daily"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			pol, err := s.store.getPolicy(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := ErrStoryRiskRejected
			const limit = 2.00199999
			switch kind {
			case "daily":
				pol.MaxDailyNotionalUSD = limit
				want = ErrRiskRejected
			case "story":
				pol.MaxNotionalPerStoryUSD = limit
			case "cluster":
				pol.MaxCorrelatedClusterExposureUSD = limit
			}
			if _, err = s.UpdatePolicy(ctx, pol); err != nil {
				t.Fatal(err)
			}
			q := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: .01001, StoryID: "s", ClusterKey: "c"}
			if _, err = s.SubmitOrder(ctx, q); err != nil {
				t.Fatal(err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			pol, err = s.store.getPolicy(ctx)
			if err != nil || pol.Simulation.Paper.DailyNotionalUSD != 1.001 {
				t.Errorf("notional %v %v", pol.Simulation.Paper.DailyNotionalUSD, err)
			}
			if _, err = s.SubmitOrder(ctx, q); !errors.Is(err, want) {
				t.Errorf("accepted order over cap by 1e-8 %v", err)
			}
		})
	}
}

func TestRiskUnitBoundaries(t *testing.T) {
	for _, bad := range []float64{math.Inf(1), math.NaN(), math.MaxFloat64, -1, 1e8} {
		if !exceedsRiskUSD(0, bad) {
			t.Fatalf("invalid amount allowed %v", bad)
		}
	}
	if exceedsRiskUSD(.3, .1, .2) || !exceedsRiskUSD(.3, .1, .2, 1e-12) {
		t.Fatal("risk capacity must permit exact caps but reject sub-unit excess")
	}
	if _, err := riskSumUSD(50_000_000, 50_000_000); err == nil {
		t.Fatal("unrepresentable total accepted")
	}
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, cost := range []float64{.1, .2} {
		if _, err := s.store.db.ExecContext(ctx, addAllocationSQL, strconv.Itoa(i), "s", "c", "", "p", "hyperliquid", "BTC", "buy", cost, s.now().Unix(), "paper"); err != nil {
			t.Fatal(err)
		}
	}
	pol := RiskPolicy{MaxNotionalPerStoryUSD: .4, MaxCorrelatedClusterExposureUSD: .4}
	if err := s.checkStoryRiskLocked(ctx, pol, "paper", "s", "c", false, .1); err != nil {
		t.Fatalf("exact cap denied %v", err)
	}
}
