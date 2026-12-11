package trade

import (
	"context"
	"testing"
)

func TestReconcileLiveVenueOrderTerminalAndModify(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		LiveExecutor: func(_ context.Context, _ OrderRequest, refPrice float64) (LiveExecReceipt, error) {
			return LiveExecReceipt{VenueOrderID: "99001122", FilledPrice: refPrice, Immediate: false}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	plan, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:         "hyperliquid",
		Symbol:        "BTC",
		Side:          SideBuy,
		Strategy:      StrategyLimit,
		Quantity:      0.001,
		EntryPrice:    45000,
		ExecutionMode: ExecutionModeLive,
		AccountID:     "venue:ven_test",
	})
	if err != nil {
		t.Fatalf("SubmitOrder: %v", err)
	}
	if plan.Status != StatusActive || plan.VenueOrderID != "99001122" {
		t.Fatalf("unexpected initial plan: %+v", plan)
	}

	if n := svc.SyncVenueOrderModified(ctx, "99001122", "99001199", 45500, 0.0012); n != 1 {
		t.Fatalf("expected 1 modified plan, got %d", n)
	}
	snap, err := svc.GetSnapshot(ctx)
	if err != nil || len(snap.Plans) != 1 || snap.Plans[0].VenueOrderID != "99001199" || snap.Plans[0].EntryPrice != 45500 {
		t.Fatalf("unexpected plan after SyncVenueOrderModified: %+v err=%v", snap.Plans, err)
	}

	if n := svc.MarkVenueOrderTerminal(ctx, "99001199", StatusCancelled); n != 1 {
		t.Fatalf("expected 1 cancelled plan, got %d", n)
	}
	snap, _ = svc.GetSnapshot(ctx)
	if snap.Plans[0].Status != StatusCancelled {
		t.Fatalf("expected plan status cancelled, got %q", snap.Plans[0].Status)
	}
}
