package trade

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"
)

func TestAmendmentConcurrentAndRestart(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "12", ExecutionNetwork: "testnet", VenueAccountIndex: 5}, nil
	}
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	q := reservationOrder()
	q.Venue = "lighter"
	p, e := s.SubmitOrder(ctx, q)
	if e != nil {
		t.Fatal(e)
	}
	pol := DefaultRiskPolicy()
	pol.MaxDailyNotionalUSD = 220
	if _, e = s.UpdatePolicy(ctx, pol); e != nil {
		t.Fatal(e)
	}
	scope := AccountScope{Network: "testnet", MaxDailyVolumeUSD: 130}
	a := Amendment{Ref: p.VenueOrderRef("12"), Quantity: 1, Price: 125}
	calls := 0
	send := func(context.Context) ([]LiveExecReceipt, error) {
		calls++
		return []LiveExecReceipt{{TxSignature: "tx", VenueOrderID: "12"}}, nil
	}
	e = s.ExecuteAmendments(ctx, scope, []Amendment{a}, func(ctx context.Context) ([]LiveExecReceipt, error) {
		if _, e := s.SubmitOrder(ctx, q); !errors.Is(e, ErrRiskRejected) {
			t.Errorf("concurrent order %v", e)
		}
		return send(ctx)
	})
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e = s.ExecuteAmendments(ctx, scope, []Amendment{a}, send); e == nil || calls != 1 {
		t.Fatal("resubmitted pending amendment", calls, e)
	}
	v := VenueReceipt{Ref: a.Ref, Quantity: 1, Price: 120, Status: StatusActive, Side: SideBuy}
	s.ReconcileVenueReceipt(ctx, v)
	if n, _ := s.store.outstanding(ctx); n != 1 {
		t.Fatal("wrong price settled")
	}
	v.Price = 125
	v.ClientID = "foreign"
	v.CreatedAt = p.CreatedAt - 1
	s.ReconcileVenueReceipt(ctx, v)
	if n, _ := s.store.outstanding(ctx); n != 1 {
		t.Fatal("older receipt settled")
	}
	v.CreatedAt = p.CreatedAt
	v.ClientID = ""
	s.ReconcileVenueReceipt(ctx, v)
	s.ReconcileVenueReceipt(ctx, v)
	if n, _ := s.store.outstanding(ctx); n != 0 {
		t.Fatal("not settled", n)
	}
	if vol, _, e := s.VenueUsage(ctx, q.AccountID, "testnet"); e != nil || vol != 125 {
		t.Fatal(vol, e)
	}
	if pol, e := s.store.getPolicy(ctx); e != nil || pol.Simulation.Lighter.DailyNotionalUSD != 125 {
		t.Fatal(pol.Simulation.Lighter.DailyNotionalUSD, e)
	}
}

func TestAmendmentBatches(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	seq := 0
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		seq++
		return LiveExecReceipt{VenueOrderID: []string{"11", "12"}[seq-1], ExecutionNetwork: "testnet"}, nil
	}
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	var a []Amendment
	for _, id := range []string{"11", "12"} {
		p, e := s.SubmitOrder(ctx, reservationOrder())
		if e != nil {
			t.Fatal(e)
		}
		a = append(a, Amendment{Ref: p.VenueOrderRef(id), Quantity: 1, Price: 115})
	}
	calls := 0
	send := func(context.Context) ([]LiveExecReceipt, error) {
		calls++
		return []LiveExecReceipt{{VenueOrderID: "21"}, {Rejected: true}}, nil
	}
	scope := AccountScope{Network: "testnet", MaxDailyVolumeUSD: 225}
	if err := s.ExecuteAmendments(ctx, scope, a, send); !errors.Is(err, ErrRiskRejected) || calls != 0 {
		t.Fatal(err, calls)
	}
	scope.MaxDailyVolumeUSD = 230
	if e = s.ExecuteAmendments(ctx, scope, a, send); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
	if v, _, e := s.VenueUsage(ctx, "venue:one", "testnet"); e != nil || v != 215 {
		t.Fatal(v, e)
	}
	if n, _ := s.store.outstanding(ctx); n != 0 {
		t.Fatal(n)
	}
	if v, e := s.store.storyAllocatedUSD(ctx, "news", 0, "hyperliquid-testnet"); e != nil || v != 215 {
		t.Fatal(v, e)
	}
}

func TestFillReplayAcrossRestart(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Now().Truncate(time.Second)
	reservationClock(&cfg, func() time.Time { return now })
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "22", ExecutionNetwork: "testnet"}, nil
	}
	var delivered []string
	cfg.OnVerifiedFill = func(_ context.Context, e Effect) bool { delivered = append(delivered, e.ID); return true }
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.SubmitOrder(ctx, reservationOrder())
	if err != nil {
		t.Fatal(err)
	}
	a := Effect{ID: "1", Ref: p.VenueOrderRef("22"), AtMS: now.UnixMilli(), Side: SideBuy, Quantity: "0.25", Price: "80"}
	b := a
	b.ID = "2"
	b.Quantity = "0.75"
	b.Price = "100"
	b.AtMS++
	s.ReconcileVenueReceipt(ctx, VenueReceipt{Ref: a.Ref, Status: StatusActive, Filled: .25, Quantity: 1})
	if err = s.ReconcileFills(ctx, []Effect{a, a}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.MarkVenueOrderTerminal(ctx, a.Ref, StatusFilled)
	for range 2 {
		if err = s.ReconcileFills(ctx, []Effect{b, a}); err != nil {
			t.Fatal(err)
		}
	}
	got, e := s.store.getPlan(ctx, p.ID)
	if e != nil || got.FilledQty != 1 || got.AvgFillPrice != 95 || len(delivered) != 2 {
		t.Fatal(got.FilledQty, got.AvgFillPrice, delivered, e)
	}
	for network, want := range map[string]int{"mainnet": 0, "testnet": 2} {
		var count int
		if err := s.VisitFills(ctx, network, func(Effect) { count++ }); err != nil || count != want {
			t.Fatalf("replayed %s fills %d, expected %d: %v", network, count, want, err)
		}
	}
	a.Price = "110"
	if err = s.ReconcileFills(ctx, []Effect{a}); !errors.Is(err, ErrExecutionUncertain) {
		t.Fatal("conflict", err)
	}
}

func TestFillBeforeAcknowledgement(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	var s *Service
	var err error
	cfg.LiveExecutor = func(ctx context.Context, q OrderRequest, px float64) (LiveExecReceipt, error) {
		ref := VenueOrderRef{Venue: q.Venue, Network: q.ExpectedNetwork, AccountID: q.AccountID, Symbol: q.Symbol, OrderID: "1"}
		e := Effect{ID: "1", Ref: ref, Price: "99", Quantity: "1", Side: SideBuy, AtMS: s.now().UnixMilli()}
		if err := s.ReconcileFills(ctx, []Effect{e}); err != nil {
			t.Fatal(err)
		}
		return LiveExecReceipt{ExecutionNetwork: q.ExpectedNetwork, VenueOrderID: "1"}, nil
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.SubmitOrder(ctx, reservationOrder())
	if err != nil {
		t.Fatal(err)
	}
	gotten, err := s.store.getPlan(ctx, p.ID)
	if err != nil || gotten.Status != StatusFilled || gotten.AvgFillPrice != 99 {
		t.Fatal(gotten.Status, gotten.AvgFillPrice, err)
	}
}

func TestAmendmentFailedCommitRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "15", ExecutionNetwork: "testnet"}, nil
	}
	s, e := NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	p, e := s.SubmitOrder(ctx, reservationOrder())
	if e != nil {
		t.Fatal(e)
	}
	a := Amendment{Ref: p.VenueOrderRef("15"), Price: 112, Quantity: 1}
	_, e = s.store.db.Exec(`CREATE TRIGGER fail_charge BEFORE UPDATE ON trade_policy BEGIN SELECT RAISE(FAIL,'fault'); END`)
	if e != nil {
		t.Fatal(e)
	}
	err := s.ExecuteAmendments(ctx, AccountScope{Network: "testnet"}, []Amendment{a}, func(context.Context) ([]LiveExecReceipt, error) { return []LiveExecReceipt{{VenueOrderID: "16"}}, nil })
	if !errors.Is(err, ErrExecutionUncertain) {
		t.Fatal(err)
	}
	if _, e = s.store.db.Exec("DROP TRIGGER fail_charge"); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = NewService(cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	got, e := s.store.getPlan(ctx, p.ID)
	if e != nil || got.VenueOrderID != "16" || got.EntryPrice != 112 {
		t.Fatal(got.VenueOrderID, got.EntryPrice, e)
	}
	if pol, e := s.store.getPolicy(ctx); e != nil || pol.Simulation.Hyperliquid.DailyNotionalUSD != 112 {
		t.Fatal(pol.Simulation.Hyperliquid.DailyNotionalUSD, e)
	}
}

func BenchmarkFillPageReplay(b *testing.B) {
	s, e := NewService(Config{DataDir: b.TempDir()})
	if e != nil {
		b.Fatal(e)
	}
	defer s.Close()
	rows := make([]Effect, 100)
	for i := range rows {
		id := strconv.Itoa(1 + i)
		rows[i] = Effect{ID: id, Side: SideBuy, Price: "88.50", Quantity: "0.01", AtMS: 1700000000000, Ref: VenueOrderRef{Venue: "hyperliquid", Network: "testnet", Symbol: "BTC", AccountID: "venue:a", OrderID: id}}
	}
	if e := s.ReconcileFills(b.Context(), rows); e != nil {
		b.Fatal(e)
	}
	b.ReportAllocs()
	for b.Loop() {
		if e := s.ReconcileFills(b.Context(), rows); e != nil {
			b.Fatal(e)
		}
	}
}

func TestAmendmentAccountDayAndFillDuringReplacement(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Now().UTC().Truncate(24 * time.Hour)
	reservationClock(&cfg, func() time.Time { return now })
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "11", ExecutionNetwork: "testnet"}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.SubmitOrder(ctx, reservationOrder())
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(25 * time.Hour)
	a := Amendment{Ref: p.VenueOrderRef("11"), Price: 110, Quantity: 1}
	f := Effect{Ref: p.VenueOrderRef("12"), ID: "34", Price: "101", Quantity: "0.01", Side: SideBuy, AtMS: now.UnixMilli()}
	err = s.ExecuteAmendments(ctx, AccountScope{Network: "testnet"}, []Amendment{a}, func(context.Context) ([]LiveExecReceipt, error) {
		if e := s.ReconcileFills(ctx, []Effect{f}); e != nil {
			t.Fatal(e)
		}
		return []LiveExecReceipt{{VenueOrderID: "12"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if v, _, e := s.VenueUsage(ctx, p.AccountID, "testnet"); e != nil || v < 10 {
		t.Error("missing incremental account risk", v, e)
	}
	got, e := s.store.getPlan(ctx, p.ID)
	if e != nil || got.FilledQty != .01 {
		t.Error("early replacement fill", got.FilledQty, e)
	}
	s.MarkVenueOrderTerminal(ctx, f.Ref, StatusCancelled)
	f.ID = "35"
	f.Quantity = "0.2"
	if e = s.ReconcileFills(ctx, []Effect{f}); e != nil {
		t.Fatal(e)
	}
	got, e = s.store.getPlan(ctx, p.ID)
	if e != nil || got.Status != StatusCancelled || got.FilledQty != .21 {
		t.Error("late partial on cancelled", got.Status, got.FilledQty, e)
	}
	f.Quantity = "0.2000"
	if e = s.ReconcileFills(ctx, []Effect{f}); e != nil {
		t.Error("same decimal", e)
	}
}

func TestFillImmediateHasOneSource(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{Immediate: true, VenueOrderID: "144", ExecutionNetwork: "testnet", FilledPrice: 99}, nil
	}

	var fills []string
	cfg.OnVerifiedFill = func(_ context.Context, e Effect) bool { fills = append(fills, e.ID); return true }
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.SubmitOrder(ctx, reservationOrder())
	if err != nil {
		t.Fatal(err)
	}
	if len(fills) != 0 {
		t.Fatal("acknowledgement emitted a fill")
	}
	f := Effect{Ref: p.VenueOrderRef("144"), Side: SideBuy, Quantity: "1", Price: "99", AtMS: s.now().UnixMilli(), ID: "15"}
	for range 2 {
		if err = s.ReconcileFills(ctx, []Effect{f}); err != nil {
			t.Fatal(err)
		}
	}
	if len(fills) != 1 || fills[0] != "15" {
		t.Fatal("verified fills", fills)
	}
}

func TestAmendmentIncompleteBatchHeld(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ref := VenueOrderRef{Venue: "hyperliquid", AccountID: "venue:one", Network: "testnet", Symbol: "ETH", OrderID: "401"}
	a := Amendment{Ref: ref, Price: 100, Quantity: 1, Side: SideBuy}
	b := a
	b.Ref.OrderID = "402"
	calls := 0
	send := func(context.Context) ([]LiveExecReceipt, error) { calls++; return nil, nil }
	for range 2 {
		err = s.ExecuteAmendments(ctx, AccountScope{Network: "testnet"}, []Amendment{a, b}, send)
		if !errors.Is(err, ErrExecutionUncertain) {
			t.Fatal(err)
		}
	}
	if n, amount, err := s.store.scopedCapacity(ctx, "hyperliquid", "testnet", false); err != nil || n != 0 || amount != 200 || calls != 1 {
		t.Fatal(n, amount, err, calls)
	}
}

func TestFinancialBoundaryContradictoryReceipts(t *testing.T) {
	for name, receipt := range map[string]LiveExecReceipt{
		"rejection and effect": {Rejected: true, VenueOrderID: "43"},
		"wrong scope refusal":  {Rejected: true, ExecutionNetwork: "mainnet"},
		"foreign vault":        {VenueOrderID: "43", VaultAddress: "foreign"},
		"wrong index":          {VenueOrderID: "43", VenueAccountIndex: 8},
		"padded":               {VenueOrderID: " 43"},
		"excess fill":          {VenueOrderID: "43", PartialQty: 5},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
				return LiveExecReceipt{VenueOrderID: "42", ExecutionNetwork: "testnet"}, nil
			}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			p, err := s.SubmitOrder(ctx, reservationOrder())
			if err != nil {
				t.Fatal(err)
			}
			a := Amendment{Ref: p.VenueOrderRef("42"), Quantity: 1, Price: 120}
			err = s.ExecuteAmendments(ctx, AccountScope{Network: "testnet"}, []Amendment{a}, func(context.Context) ([]LiveExecReceipt, error) { return []LiveExecReceipt{receipt}, nil })
			if !errors.Is(err, ErrExecutionUncertain) {
				t.Errorf("conflict treated as final: %v", err)
			}
			if n, e := s.store.outstanding(ctx); e != nil || n != 1 {
				t.Fatalf("lost hold: %d %v", n, e)
			}
			s.Close()
			next, e := NewService(cfg)
			if e != nil {
				t.Fatal(e)
			}
			defer next.Close()
			if n, e := next.store.outstanding(ctx); e != nil || n != 1 {
				t.Fatalf("lost hold after reopen: %d %v", n, e)
			}
		})
	}
}

func TestFinancialBoundaryReceiptAndTransportError(t *testing.T) {
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "42"}, errors.New("reply interrupted")
	}
	ctx := t.Context()
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, e := s.SubmitOrder(ctx, reservationOrder()); !errors.Is(e, ErrExecutionUncertain) {
		t.Errorf("ambiguous reply: %v", e)
	}
	if n, e := s.store.outstanding(ctx); e != nil || n != 1 {
		t.Fatalf("lost hold: %d %v", n, e)
	}
}

func TestAmendmentCancelledBeforeDefaultAck(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	reservationClock(&cfg, func() time.Time { return now })
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "15", ExecutionNetwork: "testnet"}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.SubmitOrder(ctx, reservationOrder())
	if err != nil {
		t.Fatal(err)
	}
	// The amendment can be reserved in a later second than its parent.
	now = now.Add(2 * time.Second)
	ref := p.VenueOrderRef("15")
	a := Amendment{Ref: ref, Side: SideBuy, Quantity: 1, Price: 112}
	err = s.ExecuteAmendments(ctx, AccountScope{Network: "testnet"}, []Amendment{a}, func(context.Context) ([]LiveExecReceipt, error) {
		if s.MarkVenueOrderTerminal(ctx, ref, StatusCancelled) != 1 {
			t.Fatal("missing cancel")
		}
		return []LiveExecReceipt{{VenueOrderID: "15", FilledPrice: 112}}, nil
	})
	if !errors.Is(err, ErrExecutionUncertain) {
		t.Fatal(err)
	}
	var n int
	if err := s.store.db.QueryRow("SELECT count(*) FROM trade_reservations").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	// Replaying terminal evidence must account for the amendment exactly once.
	bad := a
	bad.Price++
	if s.ReconcileCancelledAmendment(ctx, bad, "16", now.Unix()) ||
		s.ReconcileCancelledAmendment(ctx, a, "16", p.CreatedAt) ||
		s.ReconcileCancelledAmendment(ctx, a, "16", now.Unix()+60) {
		t.Fatal("unrelated evidence")
	}
	if !s.ReconcileCancelledAmendment(ctx, a, "16", now.Unix()) ||
		s.ReconcileCancelledAmendment(ctx, a, "16", now.Unix()) {
		t.Fatal("expected one settlement for the replacement")
	}
	got, err := s.store.getPlan(ctx, p.ID)
	if err != nil || got.Status != StatusCancelled || got.ReplacedOrderIDs["15"] != "16" || got.EntryPrice != 112 {
		t.Fatal(got.Status, got.ReplacedOrderIDs, got.EntryPrice, err)
	}
	if err := s.store.db.QueryRow("SELECT count(*) FROM trade_reservations").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if pol, e := s.store.getPolicy(ctx); e != nil || pol.Simulation.Hyperliquid.DailyNotionalUSD != 112 {
		t.Fatal(pol.Simulation.Hyperliquid.DailyNotionalUSD, e)
	}
}

func TestTimedTaskAmendment(t *testing.T) {
	ctx := t.Context()
	for _, venue := range []string{"hyperliquid", "lighter"} {
		t.Run(venue, func(t *testing.T) {
			now := int64(1000)
			cfg := Config{DataDir: t.TempDir()}
			reservationClock(&cfg, func() time.Time { return time.Unix(now, 0) })
			cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
				r := LiveExecReceipt{VenueOrderID: "123", ExecutionNetwork: "testnet"}
				if venue == "lighter" {
					r.VenueAccountIndex, r.TxSignature = 530, "submitted"
				}
				return r, nil
			}
			var cancelled []string
			cfg.LiveCanceler = func(_ context.Context, p OrderPlan) error {
				cancelled = append(cancelled, p.VenueOrderID)
				return nil
			}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			q := OrderRequest{Venue: venue, Symbol: "BTC", Mode: ModeBot, Source: SourceBot, BotID: "task", ExecutionMode: ExecutionModeLive, AccountID: "venue:a", Strategy: StrategyLimit, Side: SideBuy, Quantity: 0.0003, EntryPrice: 45500, CancelAfterMinute: true}
			p, err := s.SubmitOrder(ctx, q)
			if err != nil || !p.timedLimit() {
				t.Fatal("timed order", err)
			}
			oid := "123"
			if venue == "lighter" {
				oid = "234"
				reduce := false
				v := VenueReceipt{Ref: p.VenueOrderRef(oid), ClientID: "123", Price: p.EntryPrice, Quantity: p.Quantity, Side: p.Side, Status: StatusActive, At: 1001, CreatedAt: 1000, ReduceOnly: &reduce}
				if s.ReconcileVenueReceipt(ctx, v) != 1 {
					t.Fatal("missing Lighter order binding")
				}
			}
			a := Amendment{Ref: p.VenueOrderRef(oid), Side: p.Side, Price: p.EntryPrice, Quantity: p.Quantity * 2}
			sent := false
			err = s.ExecuteAmendments(ctx, AccountScope{Network: "testnet"}, []Amendment{a}, func(context.Context) ([]LiveExecReceipt, error) {
				sent = true
				return []LiveExecReceipt{{VenueOrderID: "456", TxSignature: "modified"}}, nil
			})
			if !errors.Is(err, ErrRiskRejected) || sent {
				t.Errorf("timed replacement sent=%t err=%v", sent, err)
			}
			if n, err := s.store.outstanding(ctx); err != nil || n != 0 {
				t.Errorf("pending reservations: %d %v", n, err)
			}
			now += 60
			if _, err = s.EvaluateActive(ctx); err != nil || len(cancelled) != 1 || cancelled[0] != oid {
				t.Fatalf("original cancellation %v %v", cancelled, err)
			}
		})
	}
}
