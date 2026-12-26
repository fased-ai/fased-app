package trade

import (
	"context"
	"errors"
	"math"
	"testing"
)

func TestWalletCapsAtReservation(t *testing.T) {
	for _, c := range []struct {
		wallet, task float64
		deny         bool
	}{{99, 200, true}, {200, 99, true}, {100, 100, false}, {100, math.NaN(), true}} {
		cfg := reservationConfig(t)
		cfg.BindAccount = func(context.Context, OrderRequest) (AccountScope, error) {
			return AccountScope{Network: "testnet", PolicyID: "current", MaxOrderUSD: c.wallet}, nil
		}
		calls := 0
		cfg.LiveExecutor = func(context.Context, OrderRequest, float64) (LiveExecReceipt, error) {
			calls++
			return LiveExecReceipt{VenueOrderID: "ok", ExecutionNetwork: "testnet"}, nil
		}
		s, err := NewService(cfg)
		if err != nil {
			t.Fatal(err)
		}
		q := reservationOrder()
		q.Mode = ModeBot
		q.BotID = "task"
		q.TaskMaxUSD = c.task
		q.EntryPrice = 90
		_, err = s.SubmitOrder(t.Context(), q)
		s.Close()
		if c.deny && (!errors.Is(err, ErrRiskRejected) || calls != 0) || !c.deny && (err != nil || calls != 1) {
			t.Errorf("caps %+v calls %d error %v", c, calls, err)
		}
	}
}

func TestExposureIntersection(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	if !permitsExposure(ctx, 1, true, 0, 1) || permitsExposure(ctx, 1, false, 1) || permitsExposure(ctx, 1, true, 0.95, 1) || permitsExposure(ctx, 1, true, math.NaN()) {
		t.Fatal("invalid exposure decision")
	}
	cancel()
	if permitsExposure(ctx, 1, true, 2) {
		t.Fatal("cancelled operation admitted")
	}
}
