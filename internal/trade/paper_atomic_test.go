package trade

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPaperSubmissionAtomic(t *testing.T) {
	for _, fault := range []string{"ABORT,'synthetic failure'", "IGNORE"} {
		for _, failure := range []string{"UPDATE ON paper_account", "INSERT ON trade_plans", "UPDATE ON trade_policy", "INSERT ON story_risk_allocations", "INSERT ON paper_positions", "INSERT ON paper_fills WHEN (SELECT count(*) FROM paper_fills)>0", "INSERT ON paper_spot_balances"} {
			t.Run(fault+"/"+failure, func(t *testing.T) {
				ctx := t.Context()
				cfg := reservationConfig(t)
				s, err := NewService(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.GetSnapshot(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err = s.store.db.ExecContext(ctx, "CREATE TRIGGER reject_write BEFORE "+failure+" BEGIN SELECT RAISE("+fault+"); END"); err != nil {
					t.Fatal(err)
				}
				q := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: 1, StoryID: "story"}
				if strings.Contains(failure, "paper_fills") {
					q.Strategy, q.GridLower, q.GridUpper, q.GridLevels = StrategyScaled, 110, 120, 3
				}
				if strings.Contains(failure, "spot") {
					q.Symbol = "ETH/USDC"
				}
				if _, err = s.SubmitOrder(ctx, q); err == nil || fault != "IGNORE" && !strings.Contains(err.Error(), "synthetic failure") {
					t.Errorf("failure not propagated %v", err)
				}
				if err = s.Close(); err != nil {
					t.Fatal(err)
				}
				s, err = NewService(cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				for _, table := range []string{"paper_fills", "paper_positions", "trade_plans", "story_risk_allocations", "paper_spot_balances"} {
					var n int
					if err = s.store.db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != 0 {
						t.Errorf("orphan %s rows %d %v", table, n, err)
					}
				}
				a, err := s.store.getPaperAccount(ctx)
				if err != nil || a.CashUSD != a.InitialCapitalUSD || a.TotalFeesUSD != 0 {
					t.Errorf("cash/fee drift %v %v %v", a.CashUSD, a.TotalFeesUSD, err)
				}
			})
		}
	}

}
func TestPaperDeferredFillAndLossAtomic(t *testing.T) {
	for _, failure := range []string{"trade_plans", "trade_policy"} {
		t.Run(failure, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			q := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyLimit, EntryPrice: 95, Side: SideBuy, Quantity: 1}
			if failure == "trade_policy" {
				q.Strategy = StrategyMarket
				q.EntryPrice = 0
			}
			plan, err := s.SubmitOrder(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			before, err := s.store.getPaperAccount(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.store.db.ExecContext(ctx, "CREATE TRIGGER reject_write BEFORE UPDATE ON "+failure+" BEGIN SELECT RAISE(ABORT,'synthetic failure'); END"); err != nil {
				t.Fatal(err)
			}
			action := func() error {
				if failure == "trade_plans" {
					_, err := s.ProcessTick(ctx, q.Venue, q.Symbol, 94, plan.CreatedAt)
					return err
				}
				_, err := s.ClosePaperPosition(ctx, "BTC", 0)
				return err
			}
			if err = action(); err == nil || !strings.Contains(err.Error(), "synthetic failure") {
				t.Errorf("missing write error %v", err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			a, err := s.store.getPaperAccount(ctx)
			if err != nil || a.CashUSD != before.CashUSD || a.TotalFeesUSD != before.TotalFeesUSD {
				t.Errorf("partial account after restart %v %v %v", a.CashUSD, a.TotalFeesUSD, err)
			}
			if _, err = s.store.db.ExecContext(ctx, "DROP TRIGGER reject_write"); err != nil {
				t.Fatal(err)
			}
			if err = action(); err != nil {
				t.Fatal(err)
			}
			fills, err := s.store.listPaperFills(ctx, 10)
			if err != nil {
				t.Fatal(err)
			}
			if failure == "trade_plans" {
				if err = action(); err != nil {
					t.Fatal(err)
				}
				fills, err = s.store.listPaperFills(ctx, 10)
				if err != nil || len(fills) != 1 {
					t.Fatalf("deferred fill count %d %v", len(fills), err)
				}
			} else {
				pol, err := s.store.getPolicy(ctx)
				if err != nil || len(fills) != 2 || pol.Simulation.Paper.DailyLossUSD <= 0 {
					t.Fatalf("loss %.6f fills %d %v", pol.Simulation.Paper.DailyLossUSD, len(fills), err)
				}
			}
		})
	}
}

func TestPaperFailedTakeProfitStaysArmed(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.SubmitOrder(ctx, OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: 1, StopPrice: 95, TakeProfitLegs: []TakeProfitLeg{{Price: 110, SizePct: 50}, {Price: 120, SizePct: 50}}, BreakevenOnTP1: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.db.ExecContext(ctx, "CREATE TRIGGER reject_fill BEFORE INSERT ON paper_fills BEGIN SELECT RAISE(ABORT,'no fill'); END"); err != nil {
		t.Fatal(err)
	}
	tick := func() error { _, err := s.ProcessTick(ctx, p.Venue, p.Symbol, 110, p.CreatedAt); return err }
	if err = tick(); err == nil {
		t.Error("missing TP fill failure")
	}
	check := func(filled bool, qty float64) {
		positions, err := s.store.openPaperPositions(ctx)
		if err != nil || len(positions) != 1 {
			t.Fatalf("positions %d %v", len(positions), err)
		}
		pos := positions[0]
		if pos.Quantity != qty || pos.TakeProfitLegs[0].Triggered != filled || pos.BreakevenMoved != filled || filled && pos.StopPrice != pos.EntryPrice {
			t.Errorf("quantity %v TP %v breakeven %v", pos.Quantity, pos.TakeProfitLegs[0].Triggered, pos.BreakevenMoved)
		}
	}
	check(false, 1)
	if _, err = s.store.db.ExecContext(ctx, "DROP TRIGGER reject_fill"); err != nil {
		t.Fatal(err)
	}
	if err = tick(); err != nil {
		t.Fatal(err)
	}
	check(true, .5)
}

func TestPaperMicroLossPostedOnce(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.SubmitOrder(ctx, OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: .01})
	if err != nil {
		t.Fatal(err)
	}
	before, err := s.store.getPaperAccount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClosePaperPosition(ctx, "BTC", 0); err != nil {
		t.Fatal(err)
	}
	after, err := s.store.getPaperAccount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	loss := roundUSD6(before.CashUSD - after.CashUSD)
	pol, err := s.store.getPolicy(ctx)
	if err != nil || loss <= 0 || loss >= .01 || pol.Simulation.Paper.DailyLossUSD != loss {
		t.Fatalf("loss %v counter %v %v", loss, pol.Simulation.Paper.DailyLossUSD, err)
	}
}

func TestPaperRebuildFromScaledReceipts(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.SubmitOrder(ctx, OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyScaled, GridLower: 110, GridUpper: 120, GridLevels: 3, Side: SideBuy, Quantity: 3, StoryID: "story"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClosePaperPosition(ctx, "BTC", 1); err != nil {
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
	fills, err := s.store.listPaperFills(ctx, 10)
	if err != nil || len(fills) != 4 {
		t.Fatalf("receipt count %d %v", len(fills), err)
	}
	var qty, fees, gross, loss, reserved float64
	for _, f := range fills {
		if f.Side == SideBuy {
			if f.PlanID != plan.ID {
				t.Fatal("scaled receipt belongs to a different plan")
			}
			qty += f.Quantity
			reserved += f.NotionalUSD
		} else {
			qty -= f.Quantity
			loss += max(0, f.FeeUSD-f.RealizedPnLUSD)
		}
		fees += f.FeeUSD
		gross += f.RealizedPnLUSD
	}
	a, err := s.store.getPaperAccount(ctx)
	if err != nil || a.CashUSD != roundUSD6(a.InitialCapitalUSD+gross-fees) || a.TotalFeesUSD != roundUSD6(fees) || a.RealizedPnLUSD != roundUSD6(gross) {
		t.Fatalf("account %v fees %v gross %v error %v", a, fees, gross, err)
	}
	pos, err := s.store.openPaperPositions(ctx)
	if err != nil || len(pos) != 1 || pos[0].Quantity != qty || qty != 2 {
		t.Fatalf("position does not match fills %v %v", qty, err)
	}
	pol, err := s.store.getPolicy(ctx)
	if err != nil || pol.Simulation.Paper.DailyLossUSD != roundUSD6(loss) {
		t.Fatalf("loss counter %v receipts %v %v", pol.Simulation.Paper.DailyLossUSD, loss, err)
	}
	var count int
	var allocated float64
	if err = s.store.db.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(notional_usd),0) FROM story_risk_allocations WHERE plan_id=?", plan.ID).Scan(&count, &allocated); err != nil || count != 1 || allocated != reserved || pol.Simulation.Paper.DailyNotionalUSD != reserved {
		t.Fatalf("allocations %d amount %v daily %v receipts %v %v", count, allocated, pol.Simulation.Paper.DailyNotionalUSD, reserved, err)
	}
}

func TestScaledPaperRiskAndLadderEdits(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.PaperInstrument = func(_ context.Context, venue, symbol string) marketdata.Instrument {
		return marketdata.Instrument{Venue: venue, Symbol: symbol, LotSize: .1, TickSize: .5, UpdatedAt: time.Now().Unix()}
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyScaled, GridLower: 110, GridUpper: 120, GridLevels: 3, Side: SideBuy, Quantity: 3, StoryID: "s"}
	policy, err := s.store.getPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	policy.MaxNotionalPerStoryUSD = 344.99
	if _, err = s.UpdatePolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SubmitOrder(ctx, base); !errors.Is(err, ErrStoryRiskRejected) {
		t.Errorf("charged quote $300 instead of ladder $345: %v", err)
	}
	for _, kind := range []string{"lot", "tick", "collapsed"} {
		q := base
		q.StoryID = ""
		switch kind {
		case "lot":
			q.Quantity = 1
		case "tick":
			q.GridUpper = 120.5
		case "collapsed":
			q.GridUpper = math.Nextafter(q.GridLower, math.Inf(1))
		}
		if _, err = s.SubmitOrder(ctx, q); err == nil {
			t.Errorf("accepted invalid %s", kind)
		}
	}
	q := base
	q.StoryID = ""
	q.GridLower = 90
	q.GridUpper = 110
	p, err := s.SubmitOrder(ctx, q)
	if err != nil || p.GridFills != 2 {
		t.Fatalf("partial ladder %d %v", p.GridFills, err)
	}
	lower := 85.
	if _, err = s.UpdatePlanPrices(ctx, p.ID, PlanPriceUpdate{GridLower: &lower}); err == nil {
		t.Error("rearmed executed levels")
	}
	q.GridLower, q.GridUpper = 80, 90
	p, err = s.SubmitOrder(ctx, q)
	if err != nil || p.GridFills != 0 {
		t.Fatalf("pending ladder %d %v", p.GridFills, err)
	}
	for _, upper := range []float64{96, 89.5} {
		if _, err = s.UpdatePlanPrices(ctx, p.ID, PlanPriceUpdate{GridUpper: &upper}); err == nil {
			t.Errorf("permitted increased or off-tick ladder %v", upper)
		}
	}
	upper := 89.
	if _, err = s.UpdatePlanPrices(ctx, p.ID, PlanPriceUpdate{GridUpper: &upper}); err != nil {
		t.Errorf("valid tighter ladder %v", err)
	}
}

func TestScaledPaperIncompleteHistory(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.SubmitOrder(ctx, OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyScaled, GridLower: 90, GridUpper: 110, GridLevels: 3, Side: SideBuy, Quantity: 3})
	if err != nil || p.GridFills != 2 {
		t.Fatal(err, p.GridFills)
	}
	clear(p.GridLevelFilled)
	if err = s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ProcessTick(ctx, p.Venue, p.Symbol, 89, p.CreatedAt); err == nil {
		t.Error("silently rebuilt a partial ladder")
	}
	fills, err := s.store.listPaperFills(ctx, 10)
	if err != nil || len(fills) != 2 {
		t.Fatalf("receipt count %d %v", len(fills), err)
	}
}

func TestPaperFundingReceiptRetention(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.store.db.ExecContext(ctx, `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM seq WHERE i<2000)
 INSERT INTO paper_funding(id,position_id,venue,symbol,side,rate_8h_bps,notional_usd,payment_usd,elapsed_sec,created_at)
 SELECT 'fund-'||i,'p','v','BTC','buy',1,100,0.01,28800,i FROM seq`); err != nil {
		t.Fatal(err)
	}
	w := paperWriter{s.store.db}
	if err = w.appendPaperFunding(ctx, PaperFundingPayment{ID: "next", CreatedAt: 2001}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.store.db.QueryRowContext(ctx, "SELECT count(*) FROM paper_funding").Scan(&n); err != nil || n != 2001 {
		t.Error("missing funding receipt", n, err)
	}
	if _, err = s.store.db.ExecContext(ctx, "CREATE TRIGGER skip_payment BEFORE INSERT ON paper_funding BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	if err = w.appendPaperFunding(ctx, PaperFundingPayment{ID: "lost"}); err == nil {
		t.Error("ignored funding receipt")
	}
}
