package trade

import (
	"context"
	"database/sql"
	"errors"
	"github.com/fased-ai/fased-app/internal/onchain"
	"strconv"
	"testing"
	"time"
)

func TestAsyncSliceAcrossRestart(t *testing.T) {
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "23", ExecutionNetwork: "testnet"}, nil
	}
	ctx := t.Context()
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	q := reservationOrder()
	q.Strategy = StrategyTWAP
	q.Slices = 2
	q.IntervalSeconds = 60
	p, err := s.SubmitOrder(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ref := p.VenueOrderRef("23")
	first := s.MarkVenueOrderTerminal(ctx, ref, StatusFilled)
	second := s.MarkVenueOrderTerminal(ctx, ref, StatusFilled)
	saved, err := s.store.getPlan(ctx, p.ID)
	if first != 1 || second != 0 || err != nil || saved.FilledQty != .5 || saved.SlicesFilled != 1 || saved.ExchangeManaged || saved.Status != StatusActive {
		t.Fatalf("updates %d/%d, slices %d qty %g managed %v %v", first, second, saved.SlicesFilled, saved.FilledQty, saved.ExchangeManaged, err)
	}
}
func TestAsyncOvernightVenueUsage(t *testing.T) {
	cfg := reservationConfig(t)
	now := time.Date(2026, 12, 17, 23, 59, 59, 0, time.UTC)
	reservationClock(&cfg, func() time.Time { return now })
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		now = now.Add(2 * time.Second)
		return LiveExecReceipt{VenueOrderID: "24", ExecutionNetwork: "testnet", Immediate: true, FilledPrice: 100}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.SubmitOrder(t.Context(), reservationOrder()); err != nil {
		t.Fatal(err)
	}
	vol, _, err := s.VenueUsage(t.Context(), "venue:one", "testnet")
	if err != nil || vol != 100 {
		t.Fatalf("new day volume %v %v", vol, err)
	}
}

func TestNativeAtomicBatchAndRecovery(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{}, errors.New("unexpected unified dispatch")
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	q := reservationOrder()
	q.ExpectedNetwork = "testnet"
	q.StoryID = ""
	q.ClusterKey = ""
	scope := AccountScope{Network: q.ExpectedNetwork, MaxDailyVolumeUSD: 150}
	orders := []NativeOrder{{Request: q, ClientID: "first", RiskPrice: 100}, {Request: q, ClientID: "second", RiskPrice: 100}}
	calls := 0
	send := func(ctx context.Context) ([]LiveExecReceipt, error) { calls++; return nil, ErrExecutionUncertain }
	if err = s.ExecuteNativeOrders(ctx, scope, orders, send); !errors.Is(err, ErrRiskRejected) || calls != 0 {
		t.Fatal(err, calls)
	}
	if n, e := s.store.outstanding(ctx); n != 0 || e != nil {
		t.Fatal(n, e)
	}
	scope.MaxDailyVolumeUSD = 200
	if err = s.ExecuteNativeOrders(ctx, scope, orders, send); !errors.Is(err, ErrExecutionUncertain) || calls != 1 {
		t.Fatal(err, calls)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v := VenueReceipt{Ref: VenueOrderRef{Venue: q.Venue, Symbol: q.Symbol, AccountID: q.AccountID, Network: scope.Network, OrderID: "93"}, Side: q.Side, Quantity: 1, ClientID: "other", Status: StatusFilled}
	if s.ReconcileVenueReceipt(ctx, v) != 0 {
		t.Fatal("unbound client settled")
	}
	v.ClientID = "first"
	if s.ReconcileVenueReceipt(ctx, v) != 1 || s.ReconcileVenueReceipt(ctx, v) != 0 {
		t.Fatal("reconciliation not exactly once")
	}
	if n, e := s.store.outstanding(ctx); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	if vol, _, e := s.VenueUsage(ctx, q.AccountID, scope.Network); e != nil || vol != 200 {
		t.Fatal(vol, e)
	}
}

func TestAsyncCustodyTerminal(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := OrderPlan{ID: "swap", Side: SideBuy, Swap: &SwapBounds{Input: onchain.USDC, Output: "T", Amount: "100", Minimum: "1.8"}, Venue: "solana", VenueOrderID: "entry", Status: StatusActive, AccountID: "@wallet:w", ExecutionNetwork: "devnet", TxSignature: "tx", ExecutionMode: "live", Strategy: StrategyMarket, Quantity: 2, EntryPrice: 50, ExchangeManaged: true}
	if err = s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	c := CustodyReceipt{Wallet: "w", Cluster: "devnet", Entry: "entry", Signature: "tx", Status: StatusFilled}
	for _, field := range []*string{&c.Wallet, &c.Cluster, &c.Entry, &c.Signature} {
		orig := *field
		*field = "other"
		if err = s.ReconcileCustody(ctx, c); err != nil {
			t.Fatal(err)
		}
		*field = orig
		if got, e := s.store.getPlan(ctx, p.ID); e != nil || got.Status != StatusActive {
			t.Fatal(got.Status, e)
		}
	}
	if err = s.ReconcileCustody(ctx, c); !errors.Is(err, ErrExecutionUncertain) {
		t.Fatalf("signature was treated as quantity proof: %v", err)
	}
	ev := Effect{ID: "tx", Ref: VenueOrderRef{Venue: "solana", Network: "devnet", AccountID: "wallet:w", OrderID: "tx"}, AtMS: 1700000000000, Postings: []Posting{{Asset: onchain.USDC, From: "wallet:w", To: "chain", Units: "100"}, {Asset: "T", From: "chain", To: "wallet:w", Units: "1.9"}}}
	if err = s.RecordEffects(ctx, []Effect{ev, ev}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for range 2 {
		if err = s.ReconcileCustody(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if got, e := s.store.getPlan(ctx, p.ID); e != nil || got.Status != StatusFilled || got.FilledQty != 1.9 || got.AvgFillPrice != 100.0/1.9 {
		t.Fatal(got.Status, got.FilledQty, e)
	}
}
func TestAsyncPendingTriggerGuard(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tr := SolanaTrigger{ID: "trigger1", Kind: TriggerKindLimit, Engine: TriggerEngineLocal, WalletID: "w", Cluster: "devnet", LastTxSignature: "tx", Status: TriggerStatusPaused}
	if err = s.store.saveSolanaTrigger(ctx, tr); err != nil {
		t.Fatal(err)
	}
	if err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		return claimAttempt(ctx, tx, "trigger:"+tr.ID, "w", "solana", "mint", "trigger", 1)
	}); err != nil {
		t.Fatal(err)
	}
	active := TriggerStatusActive
	if _, err = s.UpdateSolanaTrigger(ctx, tr.ID, UpdateSolanaTriggerRequest{Status: &active}); !errors.Is(err, ErrExecutionUncertain) {
		t.Errorf("rearm %v", err)
	}
	if _, err = s.CancelSolanaTrigger(ctx, tr.ID); !errors.Is(err, ErrExecutionUncertain) {
		t.Errorf("cancel %v", err)
	}
	if err = s.DeleteSolanaTrigger(ctx, tr.ID); !errors.Is(err, ErrExecutionUncertain) {
		t.Errorf("delete %v", err)
	}
	c := CustodyReceipt{Wallet: "w", Cluster: "devnet", Entry: "entry", Signature: "tx", Status: StatusFilled}
	for range 2 {
		if err = s.ReconcileCustody(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if got, e := s.GetSolanaTrigger(ctx, tr.ID); e != nil || got.Status != TriggerStatusFilled {
		t.Fatal(got.Status, e)
	}
	if n, e := s.store.outstanding(ctx); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
func TestAsyncPartialAcrossMidnight(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Date(2026, 12, 17, 23, 59, 59, 0, time.UTC)
	reservationClock(&cfg, func() time.Time { return now })
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "77", ExecutionNetwork: "testnet", PartialQty: .25, FilledPrice: 100}, nil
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
	now = now.Add(3 * time.Second)
	v := VenueReceipt{Ref: p.VenueOrderRef("77"), Quantity: 1, Filled: .5, Status: StatusActive}
	if s.ReconcileVenueReceipt(ctx, v) != 1 || s.ReconcileVenueReceipt(ctx, v) != 0 {
		t.Fatal("partial replay")
	}
	v.Filled = .4
	if s.ReconcileVenueReceipt(ctx, v) != 0 {
		t.Fatal("stale update")
	}
	v.Filled = .5
	v.Status = StatusCancelled
	if s.ReconcileVenueReceipt(ctx, v) != 1 {
		t.Fatal("partial cancel")
	}
	if got, e := s.store.getPlan(ctx, p.ID); e != nil || got.FilledQty != .5 || got.Status != StatusCancelled {
		t.Fatal(got.FilledQty, e)
	}
	if vol, _, e := s.VenueUsage(ctx, p.AccountID, "testnet"); e != nil || vol != 25 {
		t.Fatal(vol, e)
	}
}

func TestAsyncRecoverDispatchedSlice(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Unix(1750000000, 0)
	reservationClock(&cfg, func() time.Time { return now })
	calls := 0
	cfg.LiveExecutor = func(ctx context.Context, q OrderRequest, _ float64) (LiveExecReceipt, error) {
		calls++
		if calls == 1 {
			return LiveExecReceipt{VenueOrderID: "10", ExecutionNetwork: "testnet", Immediate: true, FilledPrice: 100}, nil
		}
		if err := BindSubmission(ctx, NativeOrder{Request: q, ClientID: "unique"}); err != nil {
			t.Fatal(err)
		}
		return LiveExecReceipt{}, ErrExecutionUncertain
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	q := reservationOrder()
	q.Strategy = StrategyTWAP
	q.Slices = 2
	q.IntervalSeconds = 60
	p, err := s.SubmitOrder(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	_, _ = s.EvaluateActive(ctx)
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v := VenueReceipt{Ref: p.VenueOrderRef("22"), ClientID: "unique", Quantity: .5, Side: q.Side, Status: StatusFilled}
	if s.ReconcileVenueReceipt(ctx, v) != 1 || s.ReconcileVenueReceipt(ctx, v) != 0 {
		t.Fatal("lost or duplicate leg")
	}
	if n, e := s.store.outstanding(ctx); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	if got, e := s.store.getPlan(ctx, p.ID); e != nil || got.Status != StatusCompleted || got.SlicesFilled != 2 || got.FilledQty != 1 || calls != 2 {
		t.Fatal(got.Status, got.SlicesFilled, got.FilledQty, calls, e)
	}
}
func TestNativeMixedBatch(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{}, errors.New("duplicate route")
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := reservationOrder()
	q.ExpectedNetwork = "testnet"
	n := NativeOrder{Request: q, RiskPrice: 100}
	scope := AccountScope{Network: "testnet"}
	err = s.ExecuteNativeOrders(ctx, scope, []NativeOrder{n, n, n}, func(ctx context.Context) ([]LiveExecReceipt, error) {
		if vol, _, e := s.VenueUsage(ctx, q.AccountID, "testnet"); e != nil || vol != 300 {
			t.Fatalf("held %v %v", vol, e)
		}
		return []LiveExecReceipt{{VenueOrderID: "1"}, {Rejected: true}, {}}, nil
	})
	if !errors.Is(err, ErrExecutionUncertain) {
		t.Fatal(err)
	}
	if vol, _, e := s.VenueUsage(ctx, q.AccountID, "testnet"); e != nil || vol != 200 {
		t.Fatal(vol, e)
	}
	if n, e := s.store.outstanding(ctx); e != nil || n != 1 {
		t.Fatal(n, e)
	}
}

func BenchmarkAsyncReceiptReplay(b *testing.B) {
	ctx := b.Context()
	s, err := NewService(Config{DataDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	p := OrderPlan{AccountID: "venue:a", Venue: "lighter", Symbol: "BTC", ExecutionNetwork: "testnet", VenueAccountIndex: 5, ExecutionMode: ExecutionModeLive, Status: StatusActive, Quantity: 1, FilledQty: .5, PendingFilled: .5, PendingQty: 1, Side: SideBuy, Strategy: StrategyLimit}
	for i := 1; i <= 100; i++ {
		p.ID = strconv.Itoa(i)
		p.VenueOrderID = p.ID
		p.ClientOrderID = strconv.Itoa(1000 + i)
		if err = s.store.savePlan(ctx, p); err != nil {
			b.Fatal(err)
		}
	}
	v := VenueReceipt{Ref: p.VenueOrderRef(p.ID), ClientID: p.ClientOrderID, Quantity: 1, Filled: .5, Status: StatusActive, Side: SideBuy}
	b.ReportAllocs()
	for b.Loop() {
		if s.ReconcileVenueReceipt(ctx, v) != 0 {
			b.Fatal("duplicate saved")
		}
	}
}

func TestNativeConcurrentBudget(t *testing.T) {
	cfg := reservationConfig(t)
	ctx := t.Context()
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		t.Error("second route dispatched")
		return LiveExecReceipt{}, ErrExecutionUncertain
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pol := DefaultRiskPolicy()
	pol.MaxDailyNotionalUSD = 180
	if _, err = s.UpdatePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
	q := reservationOrder()
	q.ExpectedNetwork = "testnet"
	q.EntryPrice = 90
	n := NativeOrder{Request: q, RiskPrice: 100}
	done := make(chan error, 1)
	entered := make(chan struct{})
	release := make(chan struct{})
	go func() {
		done <- s.ExecuteNativeOrders(ctx, AccountScope{Network: q.ExpectedNetwork}, []NativeOrder{n}, func(ctx context.Context) ([]LiveExecReceipt, error) {
			close(entered)
			<-release
			return []LiveExecReceipt{{VenueOrderID: "12"}}, nil
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal("no dispatch", err)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("timeout")
	}
	q.Symbol = "ETH"
	_, err = s.SubmitOrder(ctx, q)
	close(release)
	if e := <-done; e != nil || !errors.Is(err, ErrRiskRejected) {
		t.Fatal(e, err)
	}
	if vol, _, e := s.VenueUsage(ctx, q.AccountID, "testnet"); e != nil || vol != 100 {
		t.Fatal(vol, e)
	}
}

func TestFinancialBoundaryRoutedClientAfterReceipt(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(ctx context.Context, q OrderRequest, _ float64) (LiveExecReceipt, error) {
		if err := BindSubmission(ctx, NativeOrder{Request: q, ClientID: "intent-18"}); err != nil {
			return LiveExecReceipt{}, err
		}
		return LiveExecReceipt{ExecutionNetwork: "testnet", VenueOrderID: "124", Immediate: true, FilledPrice: 100}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	q := reservationOrder()
	q.ExpectedNetwork = "testnet"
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
	err = s.ExecuteNativeOrders(ctx, AccountScope{Network: q.ExpectedNetwork}, []NativeOrder{{Request: q, ClientID: "intent-18", RiskPrice: 100}}, func(context.Context) ([]LiveExecReceipt, error) {
		t.Fatal("settled routed identity resent through native entry")
		return nil, nil
	})
	if !errors.Is(err, ErrExecutionUncertain) {
		t.Fatal(err)
	}
}

func TestFinancialBoundaryClientAcrossRoutes(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	calls := 0
	cfg.LiveExecutor = func(ctx context.Context, q OrderRequest, _ float64) (LiveExecReceipt, error) {
		if err := BindSubmission(ctx, NativeOrder{Request: q, ClientID: "intent-77"}); err != nil {
			return LiveExecReceipt{}, err
		}
		calls++
		return LiveExecReceipt{}, ErrExecutionUncertain
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	q := reservationOrder()
	q.ExpectedNetwork = "testnet"
	err = s.ExecuteNativeOrders(ctx, AccountScope{Network: q.ExpectedNetwork}, []NativeOrder{{Request: q, ClientID: "intent-77", RiskPrice: 100}}, func(context.Context) ([]LiveExecReceipt, error) {
		return []LiveExecReceipt{{ExecutionNetwork: q.ExpectedNetwork, VenueOrderID: "123", Immediate: true, FilledPrice: 100}}, nil
	})
	if err != nil {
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
	if _, err = s.SubmitOrder(ctx, q); !errors.Is(err, ErrRiskRejected) || calls != 0 {
		t.Errorf("native identity reused on routed order: sends=%d err=%v", calls, err)
	}
	if count, e := s.store.outstanding(ctx); e != nil || count != 0 {
		t.Errorf("unexpected additional hold %d %v", count, e)
	}
}

func TestFinancialBoundaryNativeIdentity(t *testing.T) {
	ctx := t.Context()
	for _, test := range []string{"duplicate client", "settled client", "replayed client", "wrong network refusal", "contradictory refusal"} {
		t.Run(test, func(t *testing.T) {
			cfg := reservationConfig(t)
			cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
				t.Fatal("unexpected route")
				return LiveExecReceipt{}, nil
			}
			s, err := NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { s.Close() }()
			q := reservationOrder()
			q.ExpectedNetwork = "testnet"
			n := NativeOrder{Request: q, ClientID: "intent-77", RiskPrice: 100}
			scope := AccountScope{Network: q.ExpectedNetwork}
			calls := 0
			send := func(context.Context) ([]LiveExecReceipt, error) {
				calls++
				switch test {
				case "settled client":
					return []LiveExecReceipt{{ExecutionNetwork: scope.Network, VenueOrderID: "123", Immediate: true, FilledPrice: 100}}, nil
				case "wrong network refusal":
					return []LiveExecReceipt{{Rejected: true, ExecutionNetwork: "mainnet"}}, nil
				case "contradictory refusal":
					return []LiveExecReceipt{{Rejected: true, StopOrderID: "77"}}, nil
				}
				return nil, ErrExecutionUncertain
			}
			run := func(orders ...NativeOrder) error { return s.ExecuteNativeOrders(ctx, scope, orders, send) }
			switch test {
			case "duplicate client":
				if err := run(n, n); !errors.Is(err, ErrRiskRejected) || calls != 0 {
					t.Fatalf("duplicate client reached dispatch %d: %v", calls, err)
				}
			case "replayed client", "settled client":
				first := run(n)
				if test == "settled client" && first != nil {
					t.Fatal(first)
				}
				if test == "replayed client" && !errors.Is(first, ErrExecutionUncertain) {
					t.Fatal("missing hold")
				}
				if err = s.Close(); err != nil {
					t.Fatal(err)
				}
				s, err = NewService(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if e := run(n); e == nil || calls != 1 {
					t.Fatalf("client ID resent %d: %v", calls, e)
				}
			default:
				if e := run(n); !errors.Is(e, ErrExecutionUncertain) {
					t.Errorf("accepted unrelated refusal: %v", e)
				}
				if count, e := s.store.outstanding(ctx); e != nil || count != 1 {
					t.Errorf("missing reservation: %d %v", count, e)
				}
			}
		})
	}
}

func TestFinancialBoundarySliceFill(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Unix(1750000000, 0)
	reservationClock(&cfg, func() time.Time { return now })
	calls, verified := 0, 0
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		calls++
		return LiveExecReceipt{VenueOrderID: strconv.Itoa(calls), ExecutionNetwork: "testnet", Immediate: true, FilledPrice: 100}, nil
	}

	cfg.OnVerifiedFill = func(context.Context, Effect) bool { verified++; return true }
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	q := reservationOrder()
	q.Strategy = StrategyTWAP
	q.Slices = 2
	q.IntervalSeconds = 60
	p, err := s.SubmitOrder(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if i == 2 {
			now = now.Add(2 * time.Minute)
			if _, err = s.EvaluateActive(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if verified != i-1 {
			t.Fatal("acknowledgement emitted fill")
		}
		f := Effect{Ref: p.VenueOrderRef(strconv.Itoa(i)), Side: SideBuy, Quantity: "0.5", Price: "100", AtMS: now.UnixMilli(), ID: strconv.Itoa(20 + i)}
		bad := f
		bad.ID += " "
		if err = s.RecordEffects(ctx, []Effect{f, bad}); !errors.Is(err, ErrExecutionUncertain) {
			t.Fatal("ambiguous fill ID admitted as a second economic effect", err)
		}
		for range 2 {
			if err = s.ReconcileFills(ctx, []Effect{f}); err != nil {
				t.Fatal(err)
			}
		}
	}
	saved, err := s.store.getPlan(ctx, p.ID)
	if err != nil || calls != 2 || verified != 2 || saved.FilledQty != 1 || saved.SlicesFilled != 2 {
		t.Fatalf("dispatch=%d verified=%d filled=%g slices=%d err=%v", calls, verified, saved.FilledQty, saved.SlicesFilled, err)
	}
}

func TestFinancialBoundaryLinkedIdentity(t *testing.T) {
	q := reservationOrder()
	plan := OrderPlan{Venue: q.Venue, Strategy: q.Strategy, AccountID: q.AccountID, ExecutionNetwork: "testnet", Symbol: q.Symbol, Side: q.Side, Quantity: q.Quantity, TakeProfitLegs: make([]TakeProfitLeg, 1)}
	applyLiveSubmitReceipt(&plan, submitOrderPreflight{req: q, refPrice: 100}, LiveExecReceipt{ExecutionNetwork: "testnet", VenueOrderID: "11", ExtraOrderIDs: []string{"12"}, StopOrderID: "13", TPOrderIDs: []string{"14"}, Immediate: true, FilledPrice: 100})
	if plan.VenueOrderID != "11" || plan.StopOrderID != "13" || plan.TakeProfitLegs[0].VenueOrderID != "14" || len(plan.VenueOrderIDs) != 4 {
		t.Fatalf("linked leg replaced entry %q %v", plan.VenueOrderID, plan.VenueOrderIDs)
	}
}

func TestFinancialBoundaryLateSlicesAfterRestart(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	now := time.Unix(1750000000, 0)
	reservationClock(&cfg, func() time.Time { return now })
	calls := 0
	cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
		calls++
		return LiveExecReceipt{VenueOrderID: strconv.Itoa(calls), ExecutionNetwork: "testnet", Immediate: true, FilledPrice: 100}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	q := reservationOrder()
	q.Strategy = StrategyDCA
	q.Slices = 2
	q.IntervalSeconds = 60
	p, err := s.SubmitOrder(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	first := Effect{Ref: p.VenueOrderRef("1"), Side: SideBuy, Quantity: "0.5", Price: "100", AtMS: now.UnixMilli(), ID: "61"}
	now = now.Add(2 * time.Minute)
	if _, err = s.EvaluateActive(ctx); err != nil {
		t.Fatal(err)
	}
	second := first
	second.Ref.OrderID = "2"
	second.ID = "62"
	second.AtMS = now.UnixMilli()
	if err = s.ReconcileFills(ctx, []Effect{second, first, first}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	cfg.OnVerifiedFill = func(_ context.Context, e Effect) bool {
		if !e.Recovered {
			t.Error("late fill admitted as live")
		}
		seen[e.ID]++
		return true
	}
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RecoverPendingFills(ctx); err != nil {
		t.Fatal(err)
	}
	saved, e := s.store.getPlan(ctx, p.ID)
	if e != nil || seen["61"] != 1 || seen["62"] != 1 || saved.FilledQty != 1 || saved.Status != StatusCompleted || calls != 2 {
		t.Fatalf("fills=%v saved=%v qty=%v calls=%d err=%v", seen, saved.Status, saved.FilledQty, calls, e)
	}
}

func TestLighterDelayedCancellation(t *testing.T) {
	ctx := t.Context()
	s, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p := OrderPlan{ID: "lt", AccountID: "venue:a", Venue: "lighter", Symbol: "BTC", ExecutionNetwork: "testnet", VenueAccountIndex: 530, ExecutionMode: ExecutionModeLive, Status: StatusActive, Quantity: .0003, PendingQty: .0003, Side: SideBuy, Strategy: StrategyLimit, EntryPrice: 45500, CreatedAt: 1000, ClientOrderID: "123", VenueOrderID: "123"}
	if err := s.store.savePlan(ctx, p); err != nil {
		t.Fatal(err)
	}
	reduce := false
	v := VenueReceipt{Ref: p.VenueOrderRef("9001"), ClientID: "123", Quantity: .0003, Price: 45500, Status: StatusCancelled, Side: SideBuy, CreatedAt: 980, At: 1010, ReduceOnly: &reduce}
	for _, edit := range []func(*VenueReceipt){
		func(x *VenueReceipt) { x.At = 990 }, func(x *VenueReceipt) { x.Price++ }, func(x *VenueReceipt) { x.ClientID = "124" }, func(x *VenueReceipt) { x.Status = StatusFilled; x.Filled = x.Quantity }, func(x *VenueReceipt) { x.Ref.AccountIndex++ },
	} {
		bad := v
		edit(&bad)
		if s.ReconcileVenueReceipt(ctx, bad) != 0 {
			t.Fatal("unmatched receipt accepted")
		}
	}
	if s.ReconcileVenueReceipt(ctx, v) != 1 || s.ReconcileVenueReceipt(ctx, v) != 0 {
		t.Fatal("cancel did not reconcile exactly once")
	}
	got, err := s.store.getPlan(ctx, p.ID)
	if err != nil || got.Status != StatusCancelled || got.FilledQty != 0 || got.VenueOrderID != "9001" {
		t.Fatal(got.Status, err)
	}
}

func TestLighterEarlyMatchedFill(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   int64
		ms   int64
	}{{"immediate", 990, 990735}, {"resting", 1033, 1033096}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, err := NewService(Config{DataDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			p := OrderPlan{ID: "early", AccountID: "venue:a", Venue: "lighter", Symbol: "BTC", ExecutionNetwork: "testnet", VenueAccountIndex: 530, ExecutionMode: ExecutionModeLive, Status: StatusActive, Quantity: .0003, PendingQty: .0003, Side: SideBuy, Strategy: StrategyLimit, EntryPrice: 48900, CreatedAt: 1000, ClientOrderID: "123", VenueOrderID: "123"}
			if err := s.store.savePlan(ctx, p); err != nil {
				t.Fatal(err)
			}
			reduce := false
			v := VenueReceipt{Ref: p.VenueOrderRef("9001"), ClientID: "123", Quantity: .0003, Filled: .0003, Price: 48900, Status: StatusFilled, Side: SideBuy, CreatedAt: 990, At: tc.at, ReduceOnly: &reduce}
			if s.ReconcileVenueReceipt(ctx, v) != 0 {
				t.Fatal("no corroborating fill")
			}
			if err := s.ReconcileFills(ctx, []Effect{{Ref: v.Ref, ID: "55", Side: SideBuy, Quantity: "0.0003", Price: "48708.5", AtMS: tc.ms}}); err != nil {
				t.Fatal(err)
			}
			stale := v
			stale.CreatedAt, stale.At = 984, 984
			if s.ReconcileVenueReceipt(ctx, stale) != 0 {
				t.Fatal("accepted stale receipt")
			}
			if s.ReconcileVenueReceipt(ctx, v) != 1 || s.ReconcileVenueReceipt(ctx, v) != 0 {
				t.Fatal("fill did not reconcile exactly once")
			}
			got, err := s.store.getPlan(ctx, p.ID)
			if err != nil || got.Status != StatusFilled || got.FilledQty != .0003 || got.AvgFillPrice != 48708.5 {
				t.Fatal(got.Status, got.AvgFillPrice, err)
			}
		})
	}
}
