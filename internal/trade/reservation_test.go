package trade

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func reservationConfig(t *testing.T) Config {
	return Config{DataDir: t.TempDir(), BindAccount: func(context.Context, OrderRequest) (AccountScope, error) {
		return AccountScope{Network: "testnet", PolicyID: "permitted"}, nil
	},
		MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
			return makeFlatCandles(time.Now(), 20, 100, 99, 101), nil
		}}
}
func reservationClock(cfg *Config, now func() time.Time) {
	cfg.Now = now
	cfg.MarketReader = func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return []marketdata.Candle{{Time: now().Unix(), Open: 100, High: 101, Low: 99, Close: 100}}, nil
	}
}
func reservationOrder() OrderRequest {
	return OrderRequest{Venue: "hyperliquid", Symbol: "BTC", AccountID: "venue:one", ExecutionMode: "live", Mode: ModeManual, Side: SideBuy, Quantity: 1, Strategy: StrategyLimit, EntryPrice: 100, StoryID: "news", ClusterKey: "cluster"}
}
func TestReservationBeforeDispatch(t *testing.T) {
	for _, limit := range []string{"daily", "slots", "story", "cluster", "account"} {
		t.Run(limit, func(t *testing.T) {
			cfg := reservationConfig(t)
			if limit == "account" {
				cfg.BindAccount = func(context.Context, OrderRequest) (AccountScope, error) {
					return AccountScope{Network: "testnet", PolicyID: "permitted", MaxDailyVolumeUSD: 150}, nil
				}
			}
			var calls atomic.Int32
			entered, release := make(chan struct{}), make(chan struct{})
			cfg.LiveExecutor = func(ctx context.Context, req OrderRequest, _ float64) (LiveExecReceipt, error) {
				if calls.Add(1) == 1 {
					close(entered)
					select {
					case <-release:
					case <-time.After(4 * time.Second):
						return LiveExecReceipt{}, errors.New("store lock held across provider call")
					}
				}
				return LiveExecReceipt{VenueOrderID: "42", ExecutionNetwork: "testnet"}, nil
			}
			svc, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			pol := DefaultRiskPolicy()
			switch limit {
			case "daily":
				pol.MaxDailyNotionalUSD = 150
			case "slots":
				pol.MaxOpenPlans = 1
			case "story":
				pol.MaxNotionalPerStoryUSD = 150
			case "cluster":
				pol.MaxCorrelatedClusterExposureUSD = 150
			}
			if _, err := svc.UpdatePolicy(t.Context(), pol); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, err := svc.SubmitOrder(t.Context(), reservationOrder()); done <- err }()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("first order: %v", err)
			}
			other := reservationOrder()
			if limit == "account" {
				other.Symbol = "ETH"
			} else {
				other.AccountID = "venue:two"
			}
			_, err = svc.SubmitOrder(t.Context(), other)
			close(release)
			if first := <-done; first != nil {
				t.Fatal(first)
			}
			if (!errors.Is(err, ErrRiskRejected) && !errors.Is(err, ErrStoryRiskRejected)) || calls.Load() != 1 {
				t.Fatalf("second dispatch crossed %s limit: calls=%d err=%v", limit, calls.Load(), err)
			}
		})
	}
}

func TestReservationAtomicReceipt(t *testing.T) {
	for _, reject := range []string{"ABORT,'write failed'", "IGNORE"} {
		t.Run(reject, func(t *testing.T) { checkReservationAtomicReceipt(t, reject) })
	}
}

func checkReservationAtomicReceipt(t *testing.T, reject string) {
	cfg := reservationConfig(t)
	fills := 0
	cfg.OnVerifiedFill = func(context.Context, Effect) bool { fills++; return true }
	calls := 0
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		calls++
		return LiveExecReceipt{Immediate: true, FilledPrice: 100, VenueOrderID: "42", ExecutionNetwork: "testnet"}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	pol := DefaultRiskPolicy()
	pol.MaxDailyNotionalUSD = 150
	if _, err = s.UpdatePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.db.Exec(`CREATE TRIGGER fail_charge BEFORE UPDATE ON trade_policy BEGIN SELECT RAISE(` + reject + `); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SubmitOrder(ctx, reservationOrder()); err == nil {
		t.Error("policy write failure reported success")
	}
	plans, err := s.store.listPlans(ctx, "", 10)
	if err != nil || len(plans) != 0 || fills != 0 {
		t.Errorf("partial plan commit %d %v", len(plans), err)
	}
	if _, err = s.store.db.Exec("DROP TRIGGER fail_charge"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	plans, err = next.store.listPlans(ctx, "", 10)
	pol, polErr := next.store.getPolicy(ctx)
	used, allocationErr := next.store.storyAllocatedUSD(ctx, "news", 0, "hyperliquid-testnet")
	if err != nil || polErr != nil || allocationErr != nil || len(plans) != 1 || plans[0].VenueOrderID != "42" || pol.Simulation.Hyperliquid.DailyNotionalUSD != 100 || used != 100 {
		t.Fatalf("recovery mismatch %d plans usage %v/%v: %v %v %v", len(plans), pol.Simulation.Hyperliquid.DailyNotionalUSD, used, err, polErr, allocationErr)
	}
	if err := next.recoverReservations(ctx); err != nil {
		t.Fatal(err)
	}
	if slots, amt, err := next.store.scopedCapacity(ctx, "hyperliquid", "testnet", false); err != nil || slots != 0 || amt != 0 {
		t.Fatalf("leaked reservation %d %v %v", slots, amt, err)
	}
	if _, err = next.SubmitOrder(ctx, reservationOrder()); err == nil || calls != 1 {
		t.Fatalf("lost exposure on restart, calls=%d err=%v", calls, err)
	}
}

func TestReservationReceiptEvidence(t *testing.T) {
	for _, test := range []string{"empty", "wrong-network", "accepted"} {
		t.Run(test, func(t *testing.T) {
			cfg := reservationConfig(t)
			cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
				r := LiveExecReceipt{ExecutionNetwork: "testnet", VenueOrderID: "42"}
				switch test {
				case "empty":
					r.VenueOrderID = ""
				case "wrong-network":
					r.ExecutionNetwork = "mainnet"
				}
				return r, nil
			}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			q := reservationOrder()
			q.Strategy = StrategyMarket
			p, err := s.SubmitOrder(t.Context(), q)
			if test == "accepted" {
				if err != nil || p.Status == StatusFilled || p.FilledQty != 0 {
					t.Fatalf("acknowledgement treated as fill: %s %v %v", p.Status, p.FilledQty, err)
				}
			} else if err == nil {
				t.Fatal("invalid receipt committed")
			}
		})
	}
}

func TestReservationDisposition(t *testing.T) {
	for _, attempt := range []error{ErrReviewRequired, ErrExecutionUncertain, ErrRiskRejected} {
		t.Run(attempt.Error(), func(t *testing.T) {
			cfg := reservationConfig(t)
			calls := 0
			cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
				calls++
				if calls == 1 {
					return LiveExecReceipt{}, attempt
				}
				return LiveExecReceipt{VenueOrderID: "23", ExecutionNetwork: "testnet"}, nil
			}
			ctx := t.Context()
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.SubmitOrder(ctx, reservationOrder()); !errors.Is(err, attempt) {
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
			_, err = s.SubmitOrder(ctx, reservationOrder())
			if attempt == ErrExecutionUncertain {
				if !errors.Is(err, ErrExecutionUncertain) || calls != 1 {
					t.Fatalf("uncertain replay: %d %v", calls, err)
				}
			} else if err != nil || calls != 2 {
				t.Fatalf("definite refusal held: %d %v", calls, err)
			}
		})
	}
}

func TestReservationPredictionShared(t *testing.T) {
	cfg := reservationConfig(t)
	// Both fixture requests must be in the same environment to share risk.
	cfg.BindAccount = func(context.Context, OrderRequest) (AccountScope, error) {
		return AccountScope{Network: "mainnet", PolicyID: "permitted"}, nil
	}
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		t.Fatal("venue crossed shared story limit")
		return LiveExecReceipt{}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pol := DefaultRiskPolicy()
	pol.MaxNotionalPerStoryUSD = 150
	ctx := t.Context()
	if _, err = s.UpdatePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
	r := PredictionRisk{ID: "prediction1", Account: "a", Market: "x", Network: "137", Story: "news", Amount: 100}
	err = s.ExecutePrediction(ctx, r, func(ctx context.Context) (string, error) {
		if _, err := s.SubmitOrder(ctx, reservationOrder()); !errors.Is(err, ErrStoryRiskRejected) {
			t.Fatalf("pending: %v", err)
		}
		return "venue1", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SubmitOrder(ctx, reservationOrder()); !errors.Is(err, ErrStoryRiskRejected) {
		t.Fatalf("committed: %v", err)
	}
	plans, err := s.store.listPlans(ctx, "", 10)
	if err != nil || len(plans) != 0 {
		t.Fatalf("duplicate prediction in Trade %v %v", plans, err)
	}
}

func TestReservationLegNoBlindReplay(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		cfg := reservationConfig(t)
		now := time.Unix(1750000000, 0)
		reservationClock(&cfg, func() time.Time { return now })
		calls := 0
		cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
			calls++
			if calls == 1 {
				return LiveExecReceipt{VenueOrderID: "10", ExecutionNetwork: "testnet", Immediate: true, FilledPrice: 100}, nil
			}
			if unknown {
				return LiveExecReceipt{}, ErrExecutionUncertain
			}
			return LiveExecReceipt{VenueOrderID: "20", ExecutionNetwork: "testnet"}, nil
		}
		ctx := t.Context()
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		q := reservationOrder()
		q.Strategy = StrategyTWAP
		q.Slices = 3
		q.IntervalSeconds = 60
		p, err := s.SubmitOrder(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Minute)
		_, _ = s.EvaluateActive(ctx)
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
		s, err = NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Minute)
		_, _ = s.EvaluateActive(ctx)
		saved, err := s.store.getPlan(ctx, p.ID)
		s.Close()
		if err != nil || calls != 2 || saved.SlicesFilled != 1 || saved.FilledQty != p.FilledQty || (!unknown && saved.VenueOrderID != "20") {
			t.Errorf("unknown=%v calls=%d slices=%d qty=%v id=%q err=%v", unknown, calls, saved.SlicesFilled, saved.FilledQty, saved.VenueOrderID, err)
		}
	}
}

func TestReservationSolanaTrigger(t *testing.T) {
	cfg := reservationConfig(t)
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const mint = "So11111111111111111111111111111111111111112"
	tr, err := s.CreateSolanaTrigger(ctx, CreateSolanaTriggerRequest{WalletID: "w1", Kind: TriggerKindLimit, InputMint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", OutputMint: mint, TrackMint: mint, AmountHuman: "10", Direction: "below", TargetPriceUSD: 110})
	if err != nil {
		t.Fatal(err)
	}
	prices := func(context.Context, []string) map[string]SolanaPricePoint {
		return map[string]SolanaPricePoint{mint: {PriceUSD: 100}}
	}
	calls := 0
	swap := func(context.Context, SolanaTrigger, string, string, string, string) (string, error) {
		calls++
		return "tx", ErrExecutionUncertain
	}
	if _, err = s.EvaluateSolanaTriggers(ctx, prices, swap); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.EvaluateSolanaTriggers(ctx, prices, swap); err != nil {
		t.Fatal(err)
	}
	saved, err := s.store.getSolanaTrigger(ctx, tr.ID)
	if err != nil || saved.Status != TriggerStatusPaused || saved.LastTxSignature != "tx" || calls != 1 {
		t.Fatalf("trigger %s %q calls=%d %v", saved.Status, saved.LastTxSignature, calls, err)
	}
}

func TestReservationUnknownAllowsDefensiveClose(t *testing.T) {
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(_ context.Context, r OrderRequest, _ float64) (LiveExecReceipt, error) {
		if !r.ReduceOnly {
			return LiveExecReceipt{}, ErrExecutionUncertain
		}
		return LiveExecReceipt{ExecutionNetwork: "testnet", VenueOrderID: "123", Immediate: true, FilledPrice: 100}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := reservationOrder()
	if _, err = s.SubmitOrder(t.Context(), q); !errors.Is(err, ErrExecutionUncertain) {
		t.Fatal(err)
	}
	q.ReduceOnly = true
	q.Side = SideSell
	if _, err = s.SubmitOrder(t.Context(), q); err != nil {
		t.Fatalf("blocked reduce-only: %v", err)
	}
	if n, err := s.store.outstanding(t.Context()); n != 1 || err != nil {
		t.Fatalf("unresolved entry count %d %v", n, err)
	}
}

func TestReservationAccountUsageBeyondSnapshot(t *testing.T) {
	cfg := reservationConfig(t)
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	now := s.now().Unix()
	for k := 0; k < 206; k++ {
		p := OrderPlan{ID: strconv.Itoa(k), AccountID: "venue:one", ExecutionNetwork: "testnet", CreatedAt: now, UpdatedAt: now, Status: StatusFilled, FilledQty: 1, AvgFillPrice: 2, RealizedPnLUSD: -1}
		switch k {
		case 0:
			p.Simulated = true
		case 1:
			p.ExecutionNetwork = "mainnet"
		case 2:
			p.AccountID = "venue:two"
		case 3:
			p.CreatedAt = now - 86400
		case 4:
			p.Status = StatusCancelled
		}
		if err = s.store.savePlan(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	vol, loss, err := s.VenueUsage(ctx, "venue:one", "testnet")
	if err != nil || vol != 404 || loss != 202 {
		t.Fatalf("volume %v loss %v err %v", vol, loss, err)
	}
}
func TestReservationCorruptPolicy(t *testing.T) {
	cfg := reservationConfig(t)
	called := false
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		called = true
		return LiveExecReceipt{}, ErrExecutionUncertain
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.store.db.Exec("UPDATE trade_policy SET payload_json='broken'"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SubmitOrder(t.Context(), reservationOrder()); err == nil || called {
		t.Fatalf("corrupt policy dispatched %v err=%v", called, err)
	}
}

func TestPredictionEffectIdentity(t *testing.T) {
	cfg := reservationConfig(t)
	ctx := t.Context()
	r := PredictionRisk{ID: "p1", Account: "a", Market: "m", Network: "137", Amount: 10}
	for _, sameIntent := range []bool{true, false} {
		cfg.DataDir = t.TempDir()
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		reject := errors.New("definite rejection")
		if err = s.ExecutePrediction(ctx, r, func(context.Context) (string, error) { return "", reject }); !errors.Is(err, reject) {
			t.Fatal(err)
		}
		send := func(context.Context) (string, error) { return "order1", nil }
		if err = s.ExecutePrediction(ctx, r, send); err != nil {
			t.Fatal(err)
		}
		s.Close()
		s, err = NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		replay := r
		if !sameIntent {
			replay.ID = "p2"
		}
		called := false
		err = s.ExecutePrediction(ctx, replay, func(ctx context.Context) (string, error) { called = true; return send(ctx) })
		if !errors.Is(err, ErrExecutionUncertain) || called == sameIntent {
			t.Errorf("same intent %v, sent %v, err %v", sameIntent, called, err)
		}
		s.Close()
	}
}

func TestStoppedReceiptChronology(t *testing.T) {
	p := OrderPlan{Status: StatusKilled, CreatedAt: 100, StopLegs: map[string]string{"42": "pending"}}
	v := VenueReceipt{Ref: VenueOrderRef{OrderID: "42"}, At: 99, Status: StatusCancelled}
	if _, changed := p.applyObservation(v, 101); changed || p.StopLegs["42"] != "pending" {
		t.Error("stale stop accepted")
	}
	if validateReceipt(OrderPlan{Quantity: 1}, LiveExecReceipt{VenueOrderID: " 42"}) == nil {
		t.Error("ambiguous receipt identity accepted")
	}
}

func TestFinancialBoundaryReceiptIdentityRestart(t *testing.T) {
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{ExecutionNetwork: "testnet", VenueOrderID: "771"}, nil
	}
	ctx := t.Context()
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	q := reservationOrder()
	if _, e = s.SubmitOrder(ctx, q); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if _, e = s.SubmitOrder(ctx, q); !errors.Is(e, ErrExecutionUncertain) {
		t.Errorf("receipt already owned by another plan: %v", e)
	}
	if n, e := s.store.outstanding(ctx); n != 1 || e != nil {
		t.Errorf("lost disputed attempt: %d %v", n, e)
	}
	if pol, e := s.store.getPolicy(ctx); e != nil || pol.Simulation.Hyperliquid.DailyNotionalUSD != 100 {
		t.Fatal(pol.Simulation.Hyperliquid.DailyNotionalUSD, e)
	}
	q.AccountID = "venue:two"
	if _, e = s.SubmitOrder(ctx, q); e != nil {
		t.Fatal("other account:", e)
	}
}
