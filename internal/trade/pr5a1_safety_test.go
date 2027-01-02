package trade

import (
	"context"

	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPR5A1LiveLimitNotFilledByCandleOHLC(t *testing.T) {
	candle := marketdata.Candle{Time: time.Now().Unix(), Open: 100, High: 105, Low: 90, Close: 99, Volume: 10}
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{candle}, nil
		},
		LiveExecutor: func(_ context.Context, _ OrderRequest, _ float64) (LiveExecReceipt, error) {
			return LiveExecReceipt{VenueOrderID: "hl-lmt-1", Immediate: false}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	plan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "BTC",
		Mode:          ModeManual,
		ExecutionMode: ExecutionModeLive,
		AccountID:     "venue:ven_test",
		Strategy:      StrategyLimit,
		Side:          SideBuy,
		Quantity:      0.5,
		EntryPrice:    95,
	})
	if err != nil || plan.Status != StatusActive || plan.Simulated {
		t.Fatalf("expected active live limit plan, got %+v err=%v", plan, err)
	}
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.store.getPlan(t.Context(), plan.ID)
	if got.Status != StatusActive || got.FilledQty != 0 {
		t.Fatalf("live StrategyLimit must never self-fill from candle OHLC, got %+v", got)
	}
}

func TestPR5A1StrategyGridAlternatingLevelsNoFlatDump(t *testing.T) {
	curCandle := marketdata.Candle{Time: 1000, Open: 100, High: 101, Low: 99, Close: 100, Volume: 10}
	svc, err := NewService(Config{
		Now:     func() time.Time { return time.Unix(curCandle.Time, 0) },
		DataDir: t.TempDir(),
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{curCandle}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	grid, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:      marketdata.VenueHyperliquid,
		Symbol:     "SOL",
		Mode:       ModeBot,
		Strategy:   StrategyGrid,
		Side:       SideBuy,
		Quantity:   3,
		GridLower:  90,
		GridUpper:  110,
		GridLevels: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Three evaluations at flat price 100 [99, 101] must fill rung 100 ONCE only.
	for i := 0; i < 3; i++ {
		if _, err := svc.EvaluateActive(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	afterFlat, _ := svc.store.getPlan(t.Context(), grid.ID)
	if afterFlat.GridFills != 1 || afterFlat.FilledQty != 1 {
		t.Fatalf("expected 1 grid fill at flat price across 3 evals, got %+v", afterFlat)
	}

	// Dip touches lower rung 90 -> second buy fill.
	curCandle = marketdata.Candle{Time: 1060, Open: 99, High: 100, Low: 89, Close: 91, Volume: 15}
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatal(err)
	}
	afterDip, _ := svc.store.getPlan(t.Context(), grid.ID)
	if afterDip.GridFills != 2 || afterDip.FilledQty != 2 {
		t.Fatalf("expected 2 grid buys after dip to 90, got %+v", afterDip)
	}

	// Rally back across rung 100 (re-armed as Sell after rung 90 filled) or 110 -> sells reduce-only with profit and completes 3/3.
	curCandle = marketdata.Candle{Time: 1120, Open: 91, High: 112, Low: 91, Close: 111, Volume: 20}
	if _, err := svc.EvaluateActive(t.Context()); err != nil {
		t.Fatal(err)
	}
	doneGrid, _ := svc.store.getPlan(t.Context(), grid.ID)
	if doneGrid.GridFills != 3 || doneGrid.Status != StatusCompleted || doneGrid.RealizedPnLUSD <= 0 {
		t.Fatalf("expected completed grid with positive realized PnL on alternating sell rung, got %+v", doneGrid)
	}
}

func TestPR5A1MidFlightKillAndMultiLegCancel(t *testing.T) {
	var (
		mu        sync.Mutex
		cancelled []string
		svc       *Service
	)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return time.Unix(1796000000, 0) },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return makeTestCandlesAt(time.Unix(1796000000, 0), 100, []float64{100, 100}), nil
		},
		LiveExecutor: func(ctx context.Context, req OrderRequest, _ float64) (LiveExecReceipt, error) {
			if req.AgentNote == "flip-kill" {
				_, _ = svc.SetKillSwitch(ctx, true, "panic mid-flight", "owner")
			}
			return LiveExecReceipt{VenueOrderID: "oid-" + req.Symbol, Immediate: false}, nil
		},
		LiveCanceler: func(_ context.Context, plan OrderPlan) error {
			mu.Lock()
			cancelled = append(cancelled, plan.VenueOrderID)
			mu.Unlock()
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	// 1. Mid-flight kill switch flips during LiveExecutor -> commitSubmittedOrder cancels orphan order.
	killedPlan, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "BTC",
		Mode:          ModeManual,
		ExecutionMode: ExecutionModeLive,
		AccountID:     "venue:ven_test",
		Strategy:      StrategyLimit,
		Side:          SideBuy,
		Quantity:      0.1,
		EntryPrice:    95,
		AgentNote:     "flip-kill",
	})
	if err != nil || killedPlan.Status != StatusKilled {
		t.Fatalf("expected StatusKilled on mid-flight kill switch, got %+v err=%v", killedPlan, err)
	}
	mu.Lock()
	gotMid := append([]string(nil), cancelled...)
	cancelled = nil
	mu.Unlock()
	if len(gotMid) != 1 || gotMid[0] != "oid-BTC" {
		t.Fatalf("expected LiveCanceler invoked for mid-flight orphan oid-BTC, got %+v", gotMid)
	}

	// 2. Unkill, create multi-leg plan with 2 distinct VenueOrderIDs, then kill -> cancels BOTH.
	if _, err := svc.SetKillSwitch(t.Context(), false, "reset", "owner"); err != nil {
		t.Fatal(err)
	}
	multi, err := svc.SubmitOrder(t.Context(), OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "ETH",
		Mode:          ModeManual,
		ExecutionMode: ExecutionModeLive,
		AccountID:     "venue:ven_test",
		Strategy:      StrategyLimit,
		Side:          SideBuy,
		Quantity:      1,
		EntryPrice:    95,
	})
	if err != nil {
		t.Fatal(err)
	}
	recordVenueOrderID(&multi, "oid-ETH-leg2")
	if err := svc.store.savePlan(t.Context(), multi); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetKillSwitch(t.Context(), true, "kill all legs", "owner"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotMulti := append([]string(nil), cancelled...)
	mu.Unlock()
	if len(gotMulti) != 2 {
		t.Fatalf("expected 2 legs cancelled by SetKillSwitch, got %+v", gotMulti)
	}
}

func TestStopBoundaries(t *testing.T) {
	for _, n := range []int{0, 1, 200, 201} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			ctx := t.Context()
			s, err := NewService(Config{DataDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for i := range n {
				id := fmt.Sprint(i)
				if err := s.store.savePlan(ctx, OrderPlan{ID: id, Status: StatusActive, Simulated: true}); err != nil {
					t.Fatal(err)
				}
				if err := s.store.saveBot(ctx, TradeBot{ID: id, Status: BotStatusRunning}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := s.SetKillSwitch(ctx, true, "stop", "owner"); err != nil {
				t.Fatal(err)
			}
			for i := range n {
				id := fmt.Sprint(i)
				p, err := s.store.getPlan(ctx, id)
				if err != nil || p.Status != StatusKilled {
					t.Errorf("plan %s: %s %v", id, p.Status, err)
				}
				b, err := s.store.getBot(ctx, id)
				if err != nil || b.Status != BotStatusPaused {
					t.Errorf("bot %s: %s %v", id, b.Status, err)
				}
			}
			if err := s.store.saveBot(ctx, TradeBot{ID: "stale", Status: BotStatusRunning}); err == nil {
				t.Error("stale running bot write accepted during stop")
			}
		})
	}
}

func stopTestPlan() OrderPlan {
	return OrderPlan{ID: "stop-p", Venue: "hyperliquid", ExecutionNetwork: "testnet", AccountID: "venue:a", Symbol: "BTC", Status: StatusActive, ExecutionMode: ExecutionModeLive, VenueOrderID: "1", VenueOrderIDs: []string{"1", "2", "1"}}
}

func TestStopPartialRestart(t *testing.T) {
	ctx := t.Context()
	for _, outcome := range []string{StatusFilled, StatusCancelled} {
		t.Run(outcome, func(t *testing.T) {
			var s *Service
			calls := []string{}
			cfg := Config{DataDir: t.TempDir(), LiveCanceler: func(ctx context.Context, p OrderPlan) error {
				if !s.IsKillSwitchActive(ctx) {
					t.Error("remote call before local block")
				}
				if !s.opMu.TryLock() {
					t.Fatal("venue I/O under operation lock")
				}
				s.opMu.Unlock()
				calls = append(calls, p.VenueOrderID)
				if p.VenueOrderID == "2" {
					return context.DeadlineExceeded
				}
				return nil
			}}
			var err error
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			p := stopTestPlan()
			if err = s.store.savePlan(ctx, p); err != nil {
				t.Fatal(err)
			}
			if k, err := s.SetKillSwitch(ctx, true, "stop", "owner"); err == nil || !k.Active {
				t.Errorf("partial result lost: %+v %v", k, err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err = s.SetKillSwitch(ctx, true, "again", "owner"); err == nil {
				t.Error("restart forgot pending leg")
			}
			if fmt.Sprint(calls) != "[1 2]" {
				t.Errorf("cancel calls %v", calls)
			}
			wrong := p.VenueOrderRef("2")
			wrong.Network = "mainnet"
			if s.MarkVenueOrderTerminal(ctx, wrong, outcome) != 0 {
				t.Error("wrong network settled")
			}
			if _, err = s.SetKillSwitch(ctx, false, "resume", "owner"); err == nil || !s.IsKillSwitchActive(ctx) {
				t.Error("premature resume")
			}
			ref := p.VenueOrderRef("2")
			if s.MarkVenueOrderTerminal(ctx, ref, outcome) != 1 || s.MarkVenueOrderTerminal(ctx, ref, outcome) != 0 {
				t.Error("delayed receipt must settle exactly once")
			}
			got, err := s.store.getPlan(ctx, p.ID)
			if err != nil || got.Status != StatusKilled {
				t.Errorf("plan reactivated: %s %v", got.Status, err)
			}
			if _, err = s.SetKillSwitch(ctx, false, "resume", "owner"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStopMissingCanceler(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.store.savePlan(t.Context(), stopTestPlan()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetKillSwitch(t.Context(), true, "stop", "owner"); err == nil {
		t.Error("missing canceler reported success")
	}
}

func TestStopPreservesProtectionAndLateFill(t *testing.T) {
	ctx := t.Context()
	var s *Service
	var calls []string
	var err error
	s, err = NewService(Config{DataDir: t.TempDir(), LiveCanceler: func(ctx context.Context, p OrderPlan) error {
		calls = append(calls, p.VenueOrderID)
		if p.VenueOrderID == "1" && s.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("1"), StatusFilled) != 1 {
			t.Error("lost receipt during cancel")
		}
		return context.DeadlineExceeded
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := stopTestPlan()
	p.VenueOrderIDs = []string{"1", "2", "3", "4"}
	p.StopOrderID = "2"
	p.TakeProfitLegs = []TakeProfitLeg{{VenueOrderID: "3"}}
	p.ReplacedOrderIDs = map[string]string{"4": "1"}
	if err := s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetKillSwitch(ctx, true, "stop", "owner"); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(calls) != "[1]" {
		t.Errorf("unexpected cancel targets %v", calls)
	}
}

func TestStopManualMissingCanceler(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := stopTestPlan()
	if err := s.store.savePlan(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelPlan(t.Context(), p.ID); err == nil {
		t.Error("manual cancel reported success without a venue")
	}
}

func TestStopMidFlightResume(t *testing.T) {
	var s *Service
	var err error
	var attempted bool
	s, err = NewService(Config{DataDir: t.TempDir(), LiveExecutor: func(ctx context.Context, _ OrderRequest, _ float64) (LiveExecReceipt, error) {
		attempted = true
		k, e := s.SetKillSwitch(ctx, true, "stop", "owner")
		if !k.Active || e == nil {
			t.Error("unsettled submission omitted from stop result")
		}
		if _, e := s.SetKillSwitch(ctx, false, "resume", "owner"); e == nil {
			t.Error("resumed before venue returned")
		}
		return LiveExecReceipt{VenueOrderID: "52", ExecutionNetwork: "testnet"}, nil
	}, LiveCanceler: func(context.Context, OrderPlan) error { return context.DeadlineExceeded }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, err = s.SubmitOrder(t.Context(), OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Mode: ModeManual, ExecutionMode: ExecutionModeLive, AccountID: "venue:a", Strategy: StrategyLimit, Side: SideBuy, Quantity: 0.1, EntryPrice: 95})
	if !attempted || err == nil {
		t.Errorf("missing partial submission error: %v", err)
	}
	snap, err := s.GetSnapshot(t.Context())
	if err != nil || snap.Stop == nil || len(snap.Stop.Pending) != 1 || snap.Stop.Pending[0].OrderID != "52" {
		t.Errorf("missing late leg: %+v %v", snap.Stop, err)
	}
}

func TestStopDuringIcebergDispatch(t *testing.T) {
	var s *Service
	var err error
	s, err = NewService(Config{DataDir: t.TempDir(), MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return makeTestCandles(100, []float64{100, 100}), nil
	}, LiveExecutor: func(ctx context.Context, _ OrderRequest, _ float64) (LiveExecReceipt, error) {
		_, _ = s.SetKillSwitch(ctx, true, "stop", "owner")
		return LiveExecReceipt{VenueOrderID: "53", ExecutionNetwork: "testnet"}, nil
	}, LiveCanceler: func(context.Context, OrderPlan) error { return context.DeadlineExceeded }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := stopTestPlan()
	p.Strategy, p.Quantity, p.ClipSize, p.VenueOrderID, p.VenueOrderIDs = StrategyIceberg, 5, 1, "", nil
	p.Side, p.EntryPrice = SideBuy, 100
	if err := s.store.savePlan(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EvaluateActive(t.Context()); err == nil {
		t.Error("missing late cancellation error")
	}
	got, err := s.store.getPlan(t.Context(), p.ID)
	if err != nil || got.Status != StatusKilled || !got.stopPending("53") {
		t.Errorf("missing clip after stop: %s %+v %v", got.Status, got.StopLegs, err)
	}
}

func TestStopRestartEvidence(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), LiveCanceler: func(_ context.Context, p OrderPlan) error {
		if p.VenueOrderID == "2" {
			return context.DeadlineExceeded
		}
		return nil
	}}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := stopTestPlan()
	if err := s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	_, _ = s.SetKillSwitch(ctx, true, "stop", "owner")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	snap, err := s.GetSnapshot(ctx)
	if err != nil || snap.Stop == nil || fmt.Sprint(snap.Stop.PlanIDs) != "[stop-p]" || fmt.Sprint(snap.Stop.Pending) != "[{stop-p 2 timeout}]" {
		t.Fatalf("stop state after restart: %+v %v", snap.Stop, err)
	}
	if s.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("2"), StatusFilled) != 1 {
		t.Fatal("missing receipt")
	}
	if _, err := s.SetKillSwitch(ctx, false, "resume", "owner"); err != nil {
		t.Fatal(err)
	}
	got, err := s.store.getPlan(ctx, p.ID)
	if err != nil || got.StopOpen || got.StopLegs["1"] != StatusCancelled || got.StopLegs["2"] != StatusFilled {
		t.Errorf("lost leg evidence: %+v %v", got.StopLegs, err)
	}
}

func TestStopUnboundManagedOrder(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := stopTestPlan()
	p.VenueOrderID, p.VenueOrderIDs, p.ExchangeManaged = "", nil, true
	if err := s.store.savePlan(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if k, err := s.SetKillSwitch(t.Context(), true, "stop", "owner"); err == nil || len(k.Pending) != 1 {
		t.Errorf("missing venue ID silently cleared: %+v %v", k, err)
	}
}

func TestCancelExcludesReplacedPrimary(t *testing.T) {
	p := OrderPlan{VenueOrderID: "old", VenueOrderIDs: []string{"old", "next", "next"}, ReplacedOrderIDs: map[string]string{"old": "next"}}
	if got := uniquePlanVenueOrderIDs(p); len(got) != 1 || got[0] != "next" {
		t.Fatalf("cancel targets %v", got)
	}
}

func TestGridReceiptBoundToArmedLevel(t *testing.T) {
	for _, side := range []string{SideBuy, SideSell} {
		next := SideBuy
		if side == SideBuy {
			next = SideSell
		}
		for _, mode := range []string{"normal", "wrong-side", "already-filled", "missing"} {
			p := OrderPlan{Strategy: StrategyGrid, Status: StatusActive, Quantity: 3, Side: side, PendingQty: 1, PendingGrid: 2, PendingSide: side, GridLevels: 3, GridLevelSides: []string{"", side, ""}, GridLevelFilled: []bool{true, false, true}}
			switch mode {
			case "wrong-side":
				p.GridLevelSides[1] = next
			case "already-filled":
				p.GridLevelFilled[1] = true
			case "missing":
				p.PendingGrid = 0
			}
			r := VenueReceipt{Ref: VenueOrderRef{OrderID: "12"}, Side: side, Quantity: 1, Filled: 1, Status: StatusFilled}
			_, ok := p.applyObservation(r, 10)
			if mode != "normal" {
				if ok || p.GridFills != 0 || p.FilledQty != 0 {
					t.Errorf("%s %s changed invalid grid", side, mode)
				}
				continue
			}
			idx := 2
			if side == SideSell {
				idx = 0
			}
			if !ok || p.GridFills != 1 || p.GridLevelFilled[idx] || p.GridLevelSides[idx] != next || !p.GridLevelFilled[1] {
				t.Fatal("grid transition", side, p)
			}
		}
	}
}

func TestCompletion2StopPeers(t *testing.T) {
	var calls string
	bad := func() error { return fmt.Errorf("unavailable") }
	peers := []StopControl{
		{Name: "tasks", Apply: func(context.Context, bool, string) error { calls += "T"; return bad() }},
		{Name: "signer", Apply: func(context.Context, bool, string) error { calls += "S"; return nil }},
		{Name: "automation", CheckResume: bad, Apply: func(context.Context, bool, string) error { calls += "A"; return bad() }},
	}
	if _, failed, err := applyStopControls(t.Context(), false, "resume", peers); err == nil || calls != "" || fmt.Sprint(failed) != "[automation]" {
		t.Fatalf("invalid resume preflight: %s %v %v", calls, failed, err)
	}
	peers[2].CheckResume = nil
	if _, failed, err := applyStopControls(t.Context(), false, "resume", peers); err == nil || calls != "T" || fmt.Sprint(failed) != "[tasks]" {
		t.Fatalf("resume continued after failed peer: %s %v %v", calls, failed, err)
	}
	calls = ""
	if _, failed, err := applyStopControls(t.Context(), true, "stop", peers); err == nil || calls != "TSA" || fmt.Sprint(failed) != "[tasks automation]" {
		t.Fatalf("incomplete stop: %s %v %v", calls, failed, err)
	}
}

func TestTimedTaskCancel(t *testing.T) {
	ctx := t.Context()
	for _, venue := range []string{"lighter", "hyperliquid"} {
		t.Run(venue, func(t *testing.T) {
			now := int64(1000)
			calls := 0
			cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) }, LiveCanceler: func(_ context.Context, p OrderPlan) error {
				calls++
				if p.VenueOrderID != "123" || p.ExecutionNetwork != "testnet" || p.Venue != venue {
					t.Fatal("wrong order")
				}
				if venue == "lighter" {
					return fmt.Errorf("confirmation pending")
				}
				return nil
			}}
			cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
				return LiveExecReceipt{VenueOrderID: "123", ExecutionNetwork: "testnet"}, nil
			}
			svc, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			p, err := svc.SubmitOrder(ctx, OrderRequest{Venue: venue, Symbol: "BTC", Mode: ModeBot, Source: SourceBot, BotID: "task", ExecutionMode: ExecutionModeLive, AccountID: "venue:a", Strategy: StrategyLimit, Side: SideBuy, Quantity: 0.0003, EntryPrice: 45500, CancelAfterMinute: true})
			if err != nil || !p.CancelAfterMinute {
				t.Fatal("timed plan", err)
			}
			now += 59
			if _, err = svc.EvaluateActive(ctx); err != nil || calls != 0 {
				t.Fatal("early", err)
			}
			svc.Close()
			svc, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			now++
			for _, id := range []string{"filled", "unbound", "other", "amended"} {
				x := p
				x.ID = id
				switch id {
				case "filled":
					x.Status = StatusFilled
				case "unbound":
					x.VenueOrderID = ""
				case "other":
					x.ExecutionNetwork = ""
				case "amended":
					x.ReplacedOrderIDs = map[string]string{"122": "123"}
				}
				if err = svc.store.savePlan(ctx, x); err != nil {
					t.Fatal(err)
				}
			}
			_, err = svc.EvaluateActive(ctx)
			if calls != 1 || (err != nil) != (venue == "lighter") {
				t.Fatalf("dispatches %d err %v", calls, err)
			}
			now += 75
			svc.EvaluateActive(ctx)
			got, err := svc.store.getPlan(ctx, p.ID)
			if err != nil || calls != 1 || venue == "lighter" && got.Status != StatusActive || venue == "hyperliquid" && got.Status != StatusCancelled {
				t.Fatal(calls, got.Status, err)
			}
		})
	}
}

func TestTimedLighterClientBinding(t *testing.T) {
	ctx := t.Context()
	now := int64(1000)
	var sent []string
	svc, err := NewService(Config{DataDir: t.TempDir(), Now: func() time.Time { return time.Unix(now, 0) },
		LiveExecutor: func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
			return LiveExecReceipt{VenueOrderID: "123", VenueAccountIndex: 530, TxSignature: "submitted", ExecutionNetwork: "testnet"}, nil
		},
		LiveCanceler: func(_ context.Context, p OrderPlan) error {
			sent = append(sent, p.VenueOrderID)
			return fmt.Errorf("pending")
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	p, err := svc.SubmitOrder(ctx, OrderRequest{Venue: "lighter", Symbol: "BTC", Mode: ModeBot, Source: SourceBot, BotID: "task", ExecutionMode: ExecutionModeLive, AccountID: "venue:a", Strategy: StrategyLimit, Side: SideBuy, Quantity: 0.0003, EntryPrice: 45500, CancelAfterMinute: true})
	if err != nil || p.ClientOrderID != "123" {
		t.Fatal("missing provisional index", err, p.ClientOrderID)
	}
	now += 61
	svc.EvaluateActive(ctx)
	got, _ := svc.store.getPlan(ctx, p.ID)
	if len(sent) != 0 || got.CancelRequestedAt != 0 {
		t.Errorf("provisional ID consumed timer: %v %d", sent, got.CancelRequestedAt)
	}
	reduce := false
	v := VenueReceipt{Ref: p.VenueOrderRef("456"), ClientID: "123", Price: 45500, Quantity: p.Quantity, Side: p.Side, Status: StatusActive, At: 1001, CreatedAt: 1000, ReduceOnly: &reduce}
	if svc.ReconcileVenueReceipt(ctx, v) != 1 {
		t.Fatal("active order did not bind")
	}
	svc.EvaluateActive(ctx)
	svc.EvaluateActive(ctx)
	if len(sent) != 1 || sent[0] != "456" {
		t.Errorf("expected one verified cancellation, got %v", sent)
	}
	v.Status = StatusCancelled
	v.CreatedAt = 980
	v.At = now + 1
	for _, edit := range []func(*VenueReceipt){
		func(x *VenueReceipt) { x.ClientID = "999" }, func(x *VenueReceipt) { x.Ref.OrderID = "999" },
		func(x *VenueReceipt) { x.At = 999 }, func(x *VenueReceipt) { x.Price++ },
	} {
		bad := v
		edit(&bad)
		if svc.ReconcileVenueReceipt(ctx, bad) != 0 {
			t.Fatal("accepted unrelated late cancellation")
		}
	}
	if svc.ReconcileVenueReceipt(ctx, v) != 1 || svc.ReconcileVenueReceipt(ctx, v) != 0 {
		t.Fatal("bound order with earlier venue creation did not settle exactly once")
	}
	got, _ = svc.store.getPlan(ctx, p.ID)
	if got.Status != StatusCancelled {
		t.Error(got.Status)
	}
}

func TestSnapshotObligationsBeyondHistory(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.savePlan(ctx, OrderPlan{ID: "0", Strategy: StrategyLimit, EntryPrice: 100, Status: StatusActive, UpdatedAt: 1, Simulated: true}); err != nil {
		t.Fatal(err)
	}
	// Seed the history in bulk so this regression costs two durable writes.
	for _, query := range []string{
		`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<500)
		INSERT INTO trade_plans(id, venue, symbol, interval, side, mode, strategy, status, payload_json, created_at, updated_at)
		SELECT printf('p%d',i),'','','','','','','cancelled',json_object('id',printf('p%d',i),'status','cancelled'),i,i+1 FROM n`,
		`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<101)
		INSERT INTO trade_bots(id, kind, status, payload_json, created_at, updated_at)
		SELECT printf('b%d',i),'','paused',json_object('id',printf('b%d',i),'status','paused'),i,i+1 FROM n`,
	} {
		if _, err := s.store.db.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	snap, err := s.GetSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.ActiveCount != 1 || len(snap.Plans) != 101 {
		t.Errorf("active=%d visible=%d", snap.ActiveCount, len(snap.Plans))
	}
	bots, err := s.ListBots(ctx)
	if err != nil || len(bots) != 101 {
		t.Errorf("available strategies=%d err=%v", len(bots), err)
	}
	revision := func(view Snapshot) string {
		t.Helper()
		for _, plan := range view.Plans {
			if plan.ID == "0" && plan.CancelRevision != "" {
				return plan.CancelRevision
			}
		}
		t.Fatal("active order has no cancellation revision")
		return ""
	}
	stale := revision(snap)
	replacement, err := s.store.getPlan(ctx, "0")
	if err != nil {
		t.Fatal(err)
	}
	replacement.EntryPrice = 101
	if err := s.store.savePlan(ctx, replacement); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelPlanAtRevision(ctx, "0", stale); err == nil {
		t.Fatal("stale cancellation accepted")
	}
	snap, err = s.GetSnapshot(ctx)
	if err != nil || snap.ActiveCount != 1 {
		t.Fatal("replacement lost", err)
	}
	if _, err := s.CancelPlanAtRevision(ctx, "0", revision(snap)); err != nil {
		t.Fatal(err)
	}
	snap, err = s.GetSnapshot(ctx)
	if err != nil || snap.ActiveCount != 0 || len(snap.Plans) != 100 {
		t.Fatalf("after cancel active=%d visible=%d err=%v", snap.ActiveCount, len(snap.Plans), err)
	}
}

func TestStopInterruptedDispatchAndResume(t *testing.T) {
	ctx := t.Context()
	var calls []string
	interrupted, disconnect := context.WithCancel(ctx)
	defer disconnect()
	cfg := Config{DataDir: t.TempDir(), LiveCanceler: func(_ context.Context, leg OrderPlan) error {
		calls = append(calls, leg.VenueOrderID)
		if len(calls) == 1 {
			disconnect()
			return context.Canceled
		}
		return nil
	}}
	open := func() *Service {
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	p := stopTestPlan()
	p.VenueOrderIDs = append(p.VenueOrderIDs, "3", "4")
	p.StopOrderID = "3"
	p.TakeProfitLegs = []TakeProfitLeg{{VenueOrderID: "4"}}
	if err := s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	if k, err := s.SetKillSwitch(interrupted, true, "stop", "owner"); err == nil || !k.Active || len(k.Pending) != 2 {
		t.Fatalf("interruption: %+v %v", k, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer func() { s.Close() }()
	for range 2 {
		k, err := s.SetKillSwitch(ctx, true, "recover", "owner")
		if err == nil || len(k.Pending) != 1 || k.Pending[0].OrderID != "1" || fmt.Sprint(calls) != "[1 2]" {
			t.Fatalf("unsafe recovery: %+v %v calls %v", k, err, calls)
		}
	}
	if _, err := s.SetKillSwitch(ctx, false, "resume", "owner"); err == nil {
		t.Fatal("uncertain leg allowed resume")
	}
	if s.MarkVenueOrderTerminal(ctx, p.VenueOrderRef("1"), StatusFilled) != 1 {
		t.Fatal("lost receipt")
	}
	if _, err := s.store.db.ExecContext(ctx, "CREATE TRIGGER fail_resume BEFORE UPDATE ON trade_kill WHEN NEW.active=0 BEGIN SELECT RAISE(ABORT, 'resume failed'); END"); err != nil {
		t.Fatal(err)
	}
	if k, err := s.SetKillSwitch(ctx, false, "resume", "owner"); err == nil || !k.Active {
		t.Fatalf("failed resume: %+v %v", k, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	got, err := s.store.getPlan(ctx, p.ID)
	if err != nil || !s.IsKillSwitchActive(ctx) || !got.StopOpen || got.StopLegs["1"] != StatusFilled || got.StopLegs["2"] != StatusCancelled || len(got.StopLegs) != 2 {
		t.Fatalf("lost latch or receipts: %+v %v", got.StopLegs, err)
	}
	if _, err := s.store.db.ExecContext(ctx, "DROP TRIGGER fail_resume"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.db.Exec("CREATE TRIGGER skip_stop_clear BEFORE UPDATE ON trade_plans WHEN json_extract(OLD.payload_json,'$.stopOpen')=1 BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetKillSwitch(ctx, false, "resume", "owner"); err == nil {
		t.Fatal("resumed with stale stop evidence")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	if !s.IsKillSwitchActive(ctx) || fmt.Sprint(calls) != "[1 2]" {
		t.Fatal("lost stop or repeated cancellation", calls)
	}
	if _, err := s.store.db.Exec("DROP TRIGGER skip_stop_clear"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetKillSwitch(ctx, false, "resume", "owner"); err != nil {
		t.Fatal(err)
	}
}

func TestStopDisconnectedBeforeLatch(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if k, err := s.SetKillSwitch(ctx, true, "stop", "owner"); !k.Active || !s.IsKillSwitchActive(t.Context()) {
		t.Fatalf("lost stop on disconnect: %+v %v", k, err)
	}
}

func TestStopRollbackPartialPeerResume(t *testing.T) {
	for _, fault := range []string{"apply", "cancel", "relatch"} {
		t.Run(fault, func(t *testing.T) {
			s, err := NewService(Config{DataDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err = s.SetKillSwitch(t.Context(), true, "retain me", "owner"); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := ""
			peer := func(name string) StopControl {
				return StopControl{Name: name, Apply: func(work context.Context, active bool, reason string) error {
					if active {
						calls += "+" + name
						if work.Err() != nil || reason != "retain me" {
							t.Error("unsafe rollback context")
						}
						if name == "B" && fault == "relatch" {
							return fmt.Errorf("unreachable")
						}
					} else {
						calls += "-" + name
						if name == "B" {
							cancel()
							if fault != "cancel" {
								return fmt.Errorf("ambiguous release")
							}
						}
					}
					return nil
				}}
			}
			k, err := s.ChangeStop(ctx, false, "resume", "owner", peer("A"), peer("B"), peer("C"))
			if err == nil || !k.Active || !s.IsKillSwitchActive(t.Context()) {
				t.Fatal("unexpected release", err)
			}
			if fault == "cancel" {
				if calls != "-A-B+B+A" {
					t.Fatal(calls)
				}
			} else if calls != "-A-B+B+A" || fmt.Sprint(k.FailedControls) != "[B]" {
				t.Fatal(calls, k.FailedControls)
			}
			if fault == "relatch" {
				if _, e := s.SetKillSwitch(t.Context(), false, "local-only retry", "owner"); e == nil {
					t.Fatal("local resume bypassed unresolved peers")
				}
			}
			if fault == "relatch" && !strings.Contains(err.Error(), "unreachable") {
				t.Error("hidden recovery failure")
			}
		})
	}
}

func TestPaperStopBatchRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir()}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := OrderPlan{ID: "paper", Simulated: true, ExecutionMode: ExecutionModePaper, Status: StatusActive}
	b := TradeBot{ID: "worker", Status: BotStatusRunning, ExecutionMode: ExecutionModePaper, TotalOrders: 7}
	if err := s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.store.saveBot(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.db.ExecContext(ctx, "CREATE TRIGGER refuse_pause BEFORE UPDATE ON trade_bots BEGIN SELECT RAISE(IGNORE); END"); err != nil {
		t.Fatal(err)
	}
	k, err := s.SetKillSwitch(ctx, true, "test stop", "owner")
	if err == nil || !k.Active {
		t.Fatalf("incomplete stop: %+v %v", k, err)
	}
	if got, err := s.store.getPlan(ctx, p.ID); err != nil || !got.StopOpen || got.Status != StatusKilled {
		t.Fatalf("best effort plan: %+v %v", got, err)
	}
	if _, err := s.SetKillSwitch(ctx, false, "resume", "owner"); err == nil {
		t.Fatal("resumed with an unpaused bot")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if !reopened.IsKillSwitchActive(ctx) {
		t.Fatal("stop latch lost on reopen")
	}
	if _, err := reopened.store.db.ExecContext(ctx, "DROP TRIGGER refuse_pause"); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.SetKillSwitch(ctx, true, "retry", "owner"); err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.store.getBot(ctx, b.ID); err != nil || got.Status != BotStatusPaused || got.TotalOrders != 7 {
		t.Fatalf("bot: %+v %v", got, err)
	}
}
