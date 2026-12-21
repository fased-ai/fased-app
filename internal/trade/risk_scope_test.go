package trade

import (
	"context"
	"strconv"
	"testing"
)

func TestRiskEnvironmentIsolation(t *testing.T) {
	ctx := t.Context()
	cfg := reservationConfig(t)
	cfg.LiveExecutor = func(_ context.Context, r OrderRequest, _ float64) (LiveExecReceipt, error) {
		return LiveExecReceipt{VenueOrderID: "42", ExecutionNetwork: r.ExpectedNetwork, Immediate: true, FilledPrice: 100}, nil
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultRiskPolicy()
	p.MaxDailyNotionalUSD = 150
	p.MaxNotionalPerStoryUSD = 150
	p.MaxCorrelatedClusterExposureUSD = 150
	if _, err = s.UpdatePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	req := reservationOrder()
	req.ExecutionMode = "paper"
	req.AccountID = "paper"
	if _, err = s.SubmitOrder(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SubmitOrder(ctx, reservationOrder()); err != nil {
		t.Errorf("paper consumed Testnet allowance: %v", err)
	}
	if err = s.RecordExternalDailyLoss(ctx, ExternalLoss{Venue: "hyperliquid", Network: "testnet", Account: "one", Market: "BTC", OccurredMS: s.now().UnixMilli(), FillID: 1, LossE8: 600000000}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err = s.store.getPolicy(ctx)
	if err != nil || p.DailyNotionalUSD != 0 || p.DailyLossUSD != 0 {
		t.Errorf("non-live activity changed production counters: %+v %v", p, err)
	}
	if _, err = s.SubmitOrder(ctx, req); err == nil {
		t.Error("lost Paper limit on restart")
	}
	if _, err = s.SubmitOrder(ctx, reservationOrder()); err == nil {
		t.Error("lost Testnet limit on restart")
	}
}
func TestRiskDrawdownPersistence(t *testing.T) {
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if _, _, err = s.EvaluateDrawdown(ctx, 100, 0, nil); err != nil {
		t.Fatal(err)
	}
	status, _, err := s.EvaluateDrawdown(ctx, -5, 0, nil)
	if err != nil || status.DrawdownUSD != 105 || status.TotalEquityUSD != -5 {
		t.Errorf("liability lost: %+v %v", status, err)
	}
	if _, err = s.store.db.Exec(`CREATE TRIGGER deny_peak BEFORE UPDATE ON trade_policy BEGIN SELECT RAISE(ABORT,'injected'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReadDrawdown(ctx, 120, 0, nil); err != nil {
		t.Fatalf("read attempted policy write: %v", err)
	}
	if _, _, err = s.EvaluateDrawdown(ctx, 110, 0, nil); err == nil {
		t.Error("failed peak write reported success")
	}
}

func TestRiskPredictionPolicyAndRecovery(t *testing.T) {
	cfg := reservationConfig(t)
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	p := DefaultRiskPolicy()
	p.MaxOrderNotionalUSD = 110
	p.MaxDailyNotionalUSD = 150
	if _, err = s.UpdatePolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	r := PredictionRisk{ID: "poly1", Account: "owner", Market: "x", Network: "137", Amount: 120}
	if err = s.ExecutePrediction(ctx, r, func(context.Context) (string, error) { t.Error("oversized prediction dispatched"); return "bad", nil }); err == nil {
		t.Error("missing per-order limit")
	}
	r.ID = "poly2"
	r.Amount = 100
	if err = s.ExecutePrediction(ctx, r, func(context.Context) (string, error) { return "", ErrExecutionUncertain }); err != ErrExecutionUncertain {
		t.Fatal(err)
	}
	s.Close()
	s, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for range 2 {
		if err = s.ReconcilePrediction(ctx, r, "provider-id"); err != nil {
			t.Fatal(err)
		}
	}
	p, err = s.store.getPolicy(ctx)
	if err != nil || p.DailyNotionalUSD != 100 {
		t.Errorf("expected exactly one charge after recovery, got %v %v", p.DailyNotionalUSD, err)
	}
	r.ID = "poly3"
	if err = s.ExecutePrediction(ctx, r, func(context.Context) (string, error) { t.Error("daily limit ignored"); return "bad", nil }); err == nil {
		t.Error("missing daily limit")
	}
}

func BenchmarkTaskExposure(b *testing.B) {
	svc, err := NewService(Config{DataDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer svc.Close()
	ctx := b.Context()
	for i := range 101 {
		if err := svc.store.savePaperPosition(ctx, PaperPosition{ID: strconv.Itoa(i), TaskID: "task", Venue: "hyperliquid", Symbol: "BTC", Status: "open", UnrealizedPnLUSD: -1}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, _, err := svc.TaskExposure(ctx, "task"); err != nil {
			b.Fatal(err)
		}
	}
}

func TestStep312ExposureMarks(t *testing.T) {
	s, err := NewService(reservationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	pos := PaperPosition{ID: "one", TaskID: "A", Status: "open", UnrealizedPnLUSD: -1}
	for _, p := range []PaperPosition{pos, {ID: "two", TaskID: "B", Status: "open", UnrealizedPnLUSD: -75}, {ID: "three", TaskID: "A", Status: "closed", UnrealizedPnLUSD: -500}, {ID: "four", TaskID: "A", Status: "open", UnrealizedPnLUSD: 9}} {
		if err := s.store.savePaperPosition(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	pos.UnrealizedPnLUSD = -4
	s.watch = &paperWatchIndex{loaded: true, dirtyCount: 1, positions: []cachedPaperPos{{pos: pos, dirty: true}}}
	loss, capital, err := s.TaskExposure(ctx, "A")
	if err != nil || loss != 4 || capital <= 0 || s.watch.dirtyCount != 1 {
		t.Fatalf("filtered read %v %v %v", loss, capital, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.TaskExposure(canceled, "A"); err == nil {
		t.Error("canceled risk read succeeded")
	}
}
