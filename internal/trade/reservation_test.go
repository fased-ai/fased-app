package trade

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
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
	for _, attempt := range []error{ErrReviewRequired, ErrExecutionUncertain, ErrRiskRejected, context.DeadlineExceeded} {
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
			if attempt == ErrExecutionUncertain || attempt == context.DeadlineExceeded {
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

func TestBlock3ReserveWorstPrice(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		t.Run(venue, func(t *testing.T) {
			cfg := reservationConfig(t)
			calls := 0
			cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
				calls++
				return LiveExecReceipt{}, ErrReviewRequired
			}
			s, e := NewService(cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer s.Close()
			p := DefaultRiskPolicy()
			p.MaxOrderNotionalUSD = 100
			if _, e = s.UpdatePolicy(t.Context(), p); e != nil {
				t.Fatal(e)
			}
			q := reservationOrder()
			q.Venue = venue
			q.Strategy = StrategyMarket
			q.EntryPrice = 0
			if _, e = s.SubmitOrder(t.Context(), q); !errors.Is(e, ErrRiskRejected) || calls != 0 {
				t.Errorf("unreserved buy reached dispatch: %d %v", calls, e)
			}
		})
	}
}

func TestBlock3StopOrder(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		for _, independent := range []bool{false, true} {
			ctx := t.Context()
			frozen, calls := independent, 0
			cfg := reservationConfig(t)
			cfg.LiveCanceler = func(context.Context, OrderPlan) error {
				if frozen {
					return errors.New("hard freeze")
				}
				calls++
				return nil
			}
			s, e := NewService(cfg)
			if e != nil {
				t.Fatal(e)
			}
			p := stopTestPlan()
			p.Venue = venue
			p.VenueOrderIDs = nil
			if e = s.store.savePlan(ctx, p); e != nil {
				t.Fatal(e)
			}
			state, e := s.ChangeStop(ctx, true, "halt", "owner", StopControl{Name: "signer", AfterCancel: true, Apply: func(context.Context, bool, string) error { frozen = true; return nil }})
			if !state.Active || !frozen || independent && (calls != 0 || len(state.Pending) != 1 || e == nil) || !independent && (calls != 1 || len(state.Pending) != 0 || e != nil) {
				t.Errorf("%s hard=%v sent=%d pending=%d err=%v", venue, independent, calls, len(state.Pending), e)
			}
			s.Close()
		}
	}
}

func TestBlock3PreparedRiskAndCommittedFloor(t *testing.T) {
	for _, strategy := range []string{StrategyMarket, StrategyBracket, StrategyTWAP, StrategyDCA} {
		t.Run(strategy, func(t *testing.T) {
			cfg := reservationConfig(t)
			cfg.LiveExecutor = func(ctx context.Context, q OrderRequest, _ float64) (LiveExecReceipt, error) {
				q.ExpectedNetwork = "testnet"
				if err := BindSubmission(ctx, NativeOrder{ClientID: "expensive", Request: q, RiskPrice: 102}); !errors.Is(err, ErrRiskRejected) {
					t.Errorf("higher quote admitted: %v", err)
				}
				return LiveExecReceipt{ExecutionNetwork: "testnet", VenueOrderID: "31"}, nil
			}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			q := reservationOrder()
			q.EntryPrice, q.Strategy = 0, strategy
			if strategy == StrategyBracket {
				q.TargetPrice, q.StopPrice = 110, 90
			}
			if strategy == StrategyDCA || strategy == StrategyTWAP {
				q.Slices, q.IntervalSeconds = 2, 60
			}
			p, err := s.SubmitOrder(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			if p.ReservedPrice != 101.5 {
				t.Errorf("%v reserved price", p.ReservedPrice)
			}
		})
	}
}

func TestBlock3StaleValuation(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Unix(1800000000, 0)
	reservationClock(&cfg, func() time.Time { return now })
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pol := DefaultRiskPolicy()
	pol.DrawdownBreakerEnabled = true
	if _, err = s.UpdatePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
	req := reservationOrder()
	req.ExpectedNetwork = "mainnet"
	check := func(want bool) {
		t.Helper()
		s.opMu.Lock()
		_, _, err := s.orderRiskLocked(ctx, submitOrderPreflight{req: req, scope: AccountScope{Network: "mainnet"}, riskPrice: 100, notional: 100}, true)
		s.opMu.Unlock()
		if want && !errors.Is(err, ErrRiskRejected) || !want && err != nil {
			t.Errorf("want restricted=%t got %v", want, err)
		}
	}
	check(true)
	rows := []DrawdownVenueBreakdown{{Identity: "a", AsOfMS: now.Add(-55 * time.Second).UnixMilli(), Mode: "live"}}
	if _, _, err = s.EvaluateDrawdown(ctx, 1000, 0, rows); err != nil {
		t.Fatal(err)
	}
	check(false)
	now = now.Add(6 * time.Second)
	check(true)
	req.ReduceOnly = true
	check(false)
	req.ReduceOnly = false
	rows[0].AsOfMS = now.UnixMilli()
	if _, _, err = s.EvaluateDrawdown(ctx, 1000, 0, rows); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, _, err = s.EvaluateDrawdown(ctx, 1000, 0, []DrawdownVenueBreakdown{{Identity: "different"}}); err == nil {
		t.Fatal("membership")
	}
	check(true)
}
func TestBlock3UsageIndex(t *testing.T) {
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, e := s.store.db.Query("EXPLAIN QUERY PLAN "+venueUsageSQL, "venue:one", "testnet", 1, "")
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var indexed int
	for rows.Next() {
		var detail string
		if e = rows.Scan(new(int), new(int), new(int), &detail); e != nil {
			t.Fatal(e)
		}
		if strings.Contains(detail, "trade_plans") || strings.Contains(detail, "trade_loss_receipts") || strings.HasPrefix(detail, "SCAN trade_") {
			t.Fatal(detail)
		}
		if strings.Contains(detail, "SEARCH trade_daily") {
			indexed++
		}
	}
	if rows.Err() != nil || indexed < 3 {
		t.Fatal(indexed, rows.Err())
	}
	ctx, now := t.Context(), s.now().Unix()
	for i := range 500 {
		if err = s.store.savePlan(ctx, OrderPlan{ID: strconv.Itoa(i), AccountID: "venue:sample", ExecutionNetwork: "testnet", Status: StatusFilled, FilledQty: 1, AvgFillPrice: 2, RealizedPnLUSD: -1, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	for account, want := range map[string]float64{"venue:SAMPLE": 500, "venue:other": 0} {
		var elapsed []time.Duration
		for range 17 {
			start := time.Now()
			vol, loss, err := s.VenueUsage(ctx, account, "testnet")
			elapsed = append(elapsed, time.Since(start))
			if err != nil || vol != 2*want || loss != want {
				t.Fatal(vol, loss, err)
			}
		}
		slices.Sort(elapsed)
		t.Logf("500 plans, %s median %s", account, elapsed[8])
	}
}

func TestBlock3StopDuringBookRead(t *testing.T) {
	cfg := reservationConfig(t)
	entered, release := make(chan struct{}), make(chan struct{})
	cfg.BookReader = func(context.Context, string, string) (float64, float64, bool) {
		close(entered)
		<-release
		return 99, 101, true
	}
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		t.Error("stopped order dispatched")
		return LiveExecReceipt{}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := reservationOrder()
	q.Strategy = StrategyChaseLimit
	done := make(chan error, 1)
	go func() { _, e := s.SubmitOrder(t.Context(), q); done <- e }()
	select {
	case <-entered:
	case e := <-done:
		t.Fatal(e)
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("book never reached")
	}
	stopped := make(chan error, 1)
	go func() { _, e := s.SetKillSwitch(t.Context(), true, "test", "owner"); stopped <- e }()
	select {
	case e := <-stopped:
		if e != nil {
			t.Error(e)
		}
	case <-time.After(2 * time.Second):
		t.Error("stop waited for the book")
	}
	close(release)
	if e := <-done; !errors.Is(e, ErrKillSwitchActive) {
		t.Fatal(e)
	}
}

func TestBlock3RetryIdentity(t *testing.T) {
	for _, lost := range []bool{false, true} {
		cfg := reservationConfig(t)
		n := 0
		cfg.LiveExecutor = func(_ context.Context, _ OrderRequest, _ float64) (LiveExecReceipt, error) {
			n++
			if lost {
				return LiveExecReceipt{}, io.ErrUnexpectedEOF
			}
			return LiveExecReceipt{VenueOrderID: strconv.Itoa(n), ExecutionNetwork: "testnet"}, nil
		}
		q := reservationOrder()
		if err := json.Unmarshal([]byte("{\"intentId\":\"manual-test-1234\"}"), &q); err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.SubmitOrder(t.Context(), q)
			if i == 0 && !lost && err != nil || (i == 1 || lost) && !errors.Is(err, ErrExecutionUncertain) {
				t.Errorf("lost=%v step %d err=%v", lost, i, err)
			}
			s.Close()
		}
		if n != 1 {
			t.Errorf("dispatched %d times", n)
		}
	}
}

func TestBlock3BoundTerms(t *testing.T) {
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(ctx context.Context, q OrderRequest, _ float64) (LiveExecReceipt, error) {
		q.ExpectedNetwork = "testnet"
		canonical := q
		canonical.Symbol = "BTC-PERP"
		if err := BindSubmission(ctx, NativeOrder{Request: canonical, RiskPrice: 100}); err != nil {
			t.Errorf("rejected matching perp: %v", err)
		}
		for _, change := range []func(*OrderRequest){
			func(r *OrderRequest) { r.Quantity *= 2 }, func(r *OrderRequest) { r.Side = SideSell }, func(r *OrderRequest) { r.ReduceOnly = true }, func(r *OrderRequest) { r.Symbol = "ETH" },
			func(r *OrderRequest) { r.VaultAddress = "other" }} {
			bad := q
			change(&bad)
			if err := BindSubmission(ctx, NativeOrder{Request: bad, RiskPrice: 100}); !errors.Is(err, ErrRiskRejected) {
				t.Error("changed order reached binding", err)
			}
		}
		return LiveExecReceipt{VenueOrderID: "34", ExecutionNetwork: "testnet", VaultAddress: q.VaultAddress}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := reservationOrder()
	q.VaultAddress = "0x1111111111111111111111111111111111111111"
	if _, err = s.SubmitOrder(t.Context(), q); err != nil {
		t.Fatal(err)
	}
}

func TestBlock3PendingLossGate(t *testing.T) {
	cfg := reservationConfig(t)
	ctx := t.Context()
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	a := ExternalLoss{Venue: "hyperliquid", Network: "testnet", Account: "user", LocalAccount: "venue:one", Market: "BTC", FillID: 1, OccurredMS: s.now().UnixMilli(), LossE8: 1, PendingEntry: true}
	if e = s.ReconcileDailyLoss(ctx, a); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	p := OrderPlan{AccountID: a.LocalAccount, ExecutionNetwork: a.Network, Venue: a.Venue}
	check := func(held bool) {
		t.Helper()
		err := s.checkAccountUsage(ctx, p, AccountScope{}, 1)
		if held && !errors.Is(err, ErrLossReconciliation) || !held && err != nil {
			t.Errorf("held=%v err=%v", held, err)
		}
	}
	check(true)
	p.ReduceOnly = true
	check(false)
	p.ReduceOnly = false
	p.ExecutionNetwork = "mainnet"
	check(false)
	p.ExecutionNetwork = a.Network
	a.PendingEntry = false
	a.LossE8 = 2
	if e = s.ReconcileDailyLoss(ctx, a); e != nil {
		t.Fatal(e)
	}
	check(false)
}

func TestBlock3DirectionalExits(t *testing.T) {
	cfg := reservationConfig(t)
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	for _, strategy := range []string{StrategyBracket, StrategyTrailingATR} {
		for _, side := range []string{SideBuy, SideSell} {
			p := OrderPlan{Strategy: strategy, Simulated: true, Side: side, FilledQty: 1, Quantity: 1, AvgFillPrice: 100, EntryPrice: 100, ATRMultiplier: 2, StopPrice: 95, TargetPrice: 110, TrailingStopPrice: 95}
			if side == SideSell {
				p.StopPrice, p.TrailingStopPrice, p.TargetPrice = 105, 105, 90
			}
			got, changed, loss, _, triggered, a := s.stepPlanUnlocked(t.Context(), p, makeFlatCandles(time.Now(), 20, 100, 94, 106), time.Now().Unix(), &legAttempt{})
			if !triggered || !changed || loss != 5 || got.Status != StatusTriggered || a == nil || a.EventKey != "stops" || a.Tone != "warn" {
				t.Errorf("%s %s: %s loss %v trigger %v alert %v", strategy, side, got.Status, loss, triggered, a)
			}
		}
	}
}

func TestBlock3UsageRecovery(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	cfg := reservationConfig(t)
	reservationClock(&cfg, func() time.Time { return now })
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	day := now.Truncate(24 * time.Hour).Unix()
	p := OrderPlan{ID: "legacy", AccountID: "venue:one", Venue: "lighter", ExecutionNetwork: "testnet", Quantity: 3, EntryPrice: 100, ReservedPrice: 105, Status: StatusActive, CreatedAt: day, UpdatedAt: day}
	check := func(want, loss float64) {
		t.Helper()
		v, l, e := s.VenueUsage(ctx, p.AccountID, "testnet")
		if e != nil || v != want || l != loss {
			t.Fatalf("volume %v want %v loss %v want %v err %v", v, want, l, loss, e)
		}
	}
	for _, network := range []string{"testnet", "mainnet"} {
		for _, sim := range []bool{false, true} {
			q := p
			q.ID += network + strconv.FormatBool(sim)
			q.ExecutionNetwork, q.Simulated = network, sim
			if sim || network != "testnet" {
				if e := s.store.savePlan(ctx, q); e != nil {
					t.Fatal(e)
				}
			}
		}
	}
	if e := s.store.savePlan(ctx, p); e != nil {
		t.Fatal(e)
	}
	check(315, 0)
	p.Status, p.FilledQty, p.AvgFillPrice, p.RealizedPnLUSD = StatusCancelled, 1, 101, -2
	p.AmendmentDay, p.AmendmentVolume = day, 120
	if e := s.store.savePlan(ctx, p); e != nil {
		t.Fatal(e)
	}
	check(120, 2)
	now = now.Add(24 * time.Hour)
	check(0, 0)
	p.ReceiptDay, p.UpdatedAt, p.ReceiptVolume = day+86400, now.Unix(), 15
	if e := s.store.savePlan(ctx, p); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.db.Exec("DROP TABLE trade_daily"); err != nil {
		t.Fatal(err)
	}
	if err = initDaily(ctx, s.store.db); err != nil {
		t.Fatal(err)
	}
	check(15, 0)
}

func TestBlock3IncrementalLedger(t *testing.T) {
	cfg := reservationConfig(t)
	ctx := t.Context()
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	now := s.now().Unix()
	p := OrderPlan{ID: "inc", Venue: "lighter", AccountID: "venue:one", ExecutionNetwork: "testnet", CreatedAt: now, UpdatedAt: now, Quantity: 2, EntryPrice: 10, Status: StatusActive}
	if e = s.store.savePlan(ctx, p); e != nil {
		t.Fatal(e)
	}
	check := func(n int64) {
		t.Helper()
		var got int64
		if e := s.store.db.QueryRow("select coalesce(sum(volume_e8),0) from trade_daily where account='venue:one' and venue='lighter' and network='testnet'").Scan(&got); e != nil || got != n {
			t.Fatalf("daily %d want %d: %v", got, n, e)
		}
	}
	check(2000000000)
	tx, e := s.store.db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tx.Exec("DELETE FROM trade_plans WHERE id='inc'"); e != nil {
		tx.Rollback()
		t.Fatal(e)
	}
	if e = tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	check(2000000000)
	p.Status = StatusCancelled
	p.FilledQty = .5
	p.AvgFillPrice = 10.12345678
	if e = s.store.savePlan(ctx, p); e != nil {
		t.Fatal(e)
	}
	check(506172839)
	if _, e = s.store.db.Exec("DELETE FROM trade_plans WHERE id='inc'"); e != nil {
		t.Fatal(e)
	}
	check(0)
}

// Crash a subprocess with an unfinished write after concurrent reads and commits.
// The directory is always a disposable child of the parent test's TempDir.
func TestBlock3LoadRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	when := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	reservationClock(&cfg, func() time.Time { return when })
	const key = "FASED_BLOCK3_CHILD_DIR"
	const account = "venue:load"
	const batch = 500
	if os.Getenv(key) != "" {
		cfg.DataDir = os.Getenv(key) + "/fixture"
		if err := os.Mkdir(cfg.DataDir, 0700); err != nil {
			t.Fatal(err)
		}
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		soak := os.Getenv("FASED_TRADE_SOAK") == "1"
		for w := 0; w < 4; w++ {
			start := time.Now()
			var timings []time.Duration
			done := make(chan error, 1)
			go func() {
				for i := 0; i < batch; i++ {
					if soak {
						time.Sleep(time.Until(start.Add(time.Duration(i+1) * 30 * time.Millisecond)))
						if i%10 == 0 {
							begin := time.Now()
							q := OrderRequest{Venue: []string{"lighter", "hyperliquid"}[w%2], Symbol: "BTC", Side: SideBuy, Strategy: StrategyMarket, Quantity: .1, Leverage: 2, MarginMode: "isolated"}
							plan, e := s.SubmitOrder(ctx, q)
							if e != nil || !plan.Simulated || plan.FilledQty != q.Quantity {
								t.Errorf("Paper submit %v %v", e, plan.FilledQty)
								done <- errors.New("Paper entry")
								return
							}
							timings = append(timings, time.Since(begin))
							if _, e = s.ClosePaperPosition(ctx, "BTC", 0); e != nil {
								done <- e
								return
							}
						}
					}
					p := OrderPlan{ID: strconv.Itoa(w*batch + i), AccountID: account, Venue: []string{"lighter", "hyperliquid"}[w%2], Symbol: "BTC", ExecutionNetwork: "testnet", CreatedAt: when.Unix(), UpdatedAt: when.Unix(), Status: StatusCancelled, Quantity: 1, FilledQty: 1, AvgFillPrice: 2, RealizedPnLUSD: -1}
					if e := s.store.savePlan(ctx, p); e != nil {
						done <- e
						return
					}
				}
				done <- nil
			}()
			samples := make([]time.Duration, 0, batch)
			for {
				before := time.Now()
				vol, loss, e := s.VenueUsage(ctx, account, "testnet")
				samples = append(samples, time.Since(before))
				if e != nil || vol != 2*loss || loss < float64(w*batch) || loss > float64((w+1)*batch) {
					t.Fatalf("inconsistent read %v %v %v", vol, loss, e)
				}
				select {
				case err = <-done:
					if err != nil {
						t.Fatal(err)
					}
				default:
					time.Sleep(time.Millisecond)
					continue
				}
				break
			}
			if soak {
				slices.Sort(timings)
				t.Logf("%d Paper submits p50 %v p95 %v", len(timings), timings[len(timings)/2], timings[len(timings)*95/100])
			}
			slices.Sort(samples)
			t.Logf("window %d: %d commits in %v, %d reads p50 %v p95 %v", w+1, batch, time.Since(start), len(samples), samples[len(samples)/2], samples[len(samples)*95/100])
		}
		tx, err := s.store.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec("DELETE FROM trade_plans"); err != nil {
			t.Fatal(err)
		}
		os.Exit(17)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBlock3LoadRecovery$", "-test.v")
	cmd.Env = append(os.Environ(), key+"="+cfg.DataDir)
	out, e := cmd.CombinedOutput()
	t.Log(string(out))
	if e == nil || cmd.ProcessState.ExitCode() != 17 {
		t.Fatal(e)
	}
	cfg.DataDir += "/fixture"
	before := time.Now()
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	vol, loss, e := s.VenueUsage(ctx, account, "testnet")
	if e != nil || vol != 8*batch || loss != 4*batch {
		t.Fatalf("recovery %v %v %v", vol, loss, e)
	}
	t.Logf("reopened and verified after %v", time.Since(before))
	var count int
	if err := s.store.db.QueryRow("SELECT count(*) FROM trade_plans where json_extract(payload_json,'$.accountId')= ?", account).Scan(&count); err != nil || count != 4*batch {
		t.Fatal(count, err)
	}
}

func TestConcurrentStrategyReuse(t *testing.T) {
	for _, kind := range []string{StrategyDCA, StrategyTWAP, StrategyGrid} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { s.Close() }()
			q := OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Mode: ModeBot, Source: SourceBot, BotID: "task-1", Strategy: kind, Side: SideBuy, Quantity: 3, AccountID: "paper", ExecutionMode: "paper"}
			if kind == StrategyGrid {
				q.GridLower, q.GridUpper, q.GridLevels = 90, 110, 4
			} else {
				q.Slices, q.IntervalSeconds = 3, 60
			}
			results := make(chan OrderPlan, 6)
			start := make(chan struct{})
			for range cap(results) {
				go func() {
					<-start
					p, err := s.SubmitOrder(ctx, q)
					if err != nil {
						t.Error(err)
					}
					results <- p
				}()
			}
			close(start)
			ids := map[string]bool{}
			for range cap(results) {
				ids[(<-results).ID] = true
			}
			if len(ids) != 1 || ids[""] {
				t.Fatalf("duplicate active strategy: %v", ids)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			p, err := s.SubmitOrder(ctx, q)
			if err != nil || !ids[p.ID] {
				t.Fatalf("reuse after restart: %s %v", p.ID, err)
			}
			q.Quantity++
			if _, err = s.SubmitOrder(ctx, q); err == nil {
				t.Fatal("changed terms silently reused")
			}
			q.BotID = "task-2"
			if other, err := s.SubmitOrder(ctx, q); err != nil || ids[other.ID] {
				t.Fatalf("independent task: %s %v", other.ID, err)
			}
		})
	}
}

func TestCancelReplacementSurvives(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	var s *Service
	p := stopTestPlan()
	p.VenueOrderIDs = nil
	cfg.LiveCanceler = func(ctx context.Context, leg OrderPlan) error {
		cur, err := s.store.getPlan(ctx, leg.ID)
		if err != nil {
			return err
		}
		cur.VenueOrderID = "replacement"
		return s.store.savePlan(ctx, cur)
	}
	var err error
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CancelPlan(ctx, p.ID); err == nil {
		t.Error("confirmed replacement cancellation")
	}
	cur, err := s.store.getPlan(ctx, p.ID)
	if err != nil || cur.VenueOrderID != "replacement" || cur.Status != StatusActive {
		t.Fatalf("lost replacement %s %v", cur.Status, err)
	}
}

func TestStrategyDispatchHeldAcrossAccounts(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	cfg.LiveExecutor = func(_ context.Context, q OrderRequest, _ float64) (LiveExecReceipt, error) {
		if calls.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-time.After(4 * time.Second):
				return LiveExecReceipt{}, errors.New("operation lock across dispatch")
			}
		}
		return LiveExecReceipt{VenueOrderID: "55", ExecutionNetwork: "testnet", Immediate: true, FilledPrice: 100}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := reservationOrder()
	q.Mode, q.BotID, q.Source, q.Strategy, q.Slices, q.IntervalSeconds = ModeBot, "task", SourceBot, StrategyTWAP, 3, 60
	done := make(chan error, 1)
	go func() { _, err := s.SubmitOrder(ctx, q); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("first submit %v", err)
	}
	other := q
	other.AccountID = "venue:two"
	_, err = s.SubmitOrder(ctx, other)
	close(release)
	if first := <-done; first != nil {
		t.Fatal(first)
	}
	if !errors.Is(err, ErrExecutionUncertain) {
		t.Fatalf("racing account change %v", err)
	}
	if _, err = s.SubmitOrder(ctx, q); err != nil || calls.Load() != 1 {
		t.Fatalf("duplicate dispatch %d %v", calls.Load(), err)
	}
	if _, err = s.SubmitOrder(ctx, other); err == nil || calls.Load() != 1 {
		t.Fatal("changed account reused")
	}
}

func TestCancelRevisionPreservesProtection(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range []OrderPlan{{TriggerPrice: 1}, {ReduceOnly: true}, {TakeProfitLegs: []TakeProfitLeg{{VenueOrderID: "tp"}}}, {FilledQty: 0.1}, {StopOrderID: "sl"}} {
		p.ID, p.Strategy, p.Status, p.Simulated = "guard", StrategyLimit, StatusActive, true
		if err := s.store.savePlan(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CancelPlanAtRevision(ctx, p.ID, p.cancelRevision()); err == nil {
			t.Error("cancelled protected order")
		}
		cur, err := s.store.getPlan(ctx, p.ID)
		if err != nil || cur.Status != StatusActive {
			t.Fatalf("protection changed %v", err)
		}
	}
}

func TestReservationWriteBeforeUncertainDispatch(t *testing.T) {
	for _, fault := range []string{"IGNORE", "ABORT,'failed'"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			calls := 0
			cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
				calls++
				return LiveExecReceipt{}, ErrExecutionUncertain
			}
			open := func() *Service {
				s, e := NewService(cfg)
				if e != nil {
					t.Fatal(e)
				}
				return s
			}
			s := open()
			defer func() { s.Close() }()
			q := reservationOrder()
			q.IntentID = "synthetic-reserve"
			if _, e := s.store.db.Exec("CREATE TRIGGER miss_hold BEFORE INSERT ON trade_reservations BEGIN SELECT RAISE(" + fault + "); END"); e != nil {
				t.Fatal(e)
			}
			if _, e := s.SubmitOrder(ctx, q); e == nil || calls != 0 {
				t.Fatalf("dispatch without durable hold: calls=%d err=%v", calls, e)
			}
			if _, e := s.store.db.Exec("DROP TRIGGER miss_hold"); e != nil {
				t.Fatal(e)
			}
			if e := s.Close(); e != nil {
				t.Fatal(e)
			}
			s = open()
			if _, e := s.SubmitOrder(ctx, q); !errors.Is(e, ErrExecutionUncertain) || calls != 1 {
				t.Fatalf("retry after local refusal: calls=%d err=%v", calls, e)
			}
			if e := s.Close(); e != nil {
				t.Fatal(e)
			}
			s = open()
			if _, e := s.SubmitOrder(ctx, q); e == nil || calls != 1 {
				t.Fatalf("replayed uncertain submission: calls=%d err=%v", calls, e)
			}
			var n int
			if e := s.store.db.QueryRow("SELECT count(*) FROM trade_reservations WHERE receipt=''").Scan(&n); e != nil || n != 1 {
				t.Fatal(n, e)
			}
		})
	}
}

func TestReservationAlteredReceipt(t *testing.T) {
	cfg := reservationConfig(t)
	calls, fills := 0, 0
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		calls++
		return LiveExecReceipt{Immediate: true, FilledPrice: 100, VenueOrderID: "42", ExecutionNetwork: "testnet"}, nil
	}
	cfg.OnVerifiedFill = func(context.Context, Effect) bool { fills++; return true }
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if _, err = s.store.db.Exec(`CREATE TRIGGER alter_proof AFTER UPDATE OF receipt ON trade_reservations
 WHEN NEW.receipt<>'' AND NEW.receipt<>'{}' BEGIN
 UPDATE trade_reservations SET receipt='{}' WHERE id=NEW.id; END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SubmitOrder(ctx, reservationOrder()); !errors.Is(err, ErrExecutionUncertain) {
		t.Fatalf("expected uncertain execution for overwritten receipt, got %v", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	var held int
	if err = next.store.db.QueryRow("SELECT count(*) FROM trade_reservations WHERE receipt='' AND amount=100").Scan(&held); err != nil {
		t.Fatal(err)
	}
	plans, err := next.store.listPlans(ctx, "", 10)
	if err != nil || len(plans) != 0 || held != 1 || calls != 1 || fills != 0 {
		t.Fatalf("plans=%d held=%d calls=%d fills=%d err=%v", len(plans), held, calls, fills, err)
	}
}
