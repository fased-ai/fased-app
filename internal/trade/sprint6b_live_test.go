package trade

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func makeFlatCandles(now time.Time, n int, price, low, high float64) []marketdata.Candle {
	out := make([]marketdata.Candle, 0, n)
	base := now.Unix() - int64(n-1)*3600
	for i := 0; i < n; i++ {
		out = append(out, marketdata.Candle{
			Time:   base + int64(i)*3600,
			Open:   price,
			High:   high,
			Low:    low,
			Close:  price,
			Volume: 100,
		})
	}
	return out
}

func TestSprint6BLiveStrategiesExitsAndCancel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Unix(1_750_000_000, 0).UTC()
	curCandles := makeFlatCandles(now, 20, 100, 99, 101)
	var execCalls []OrderRequest
	var cancelCalls []OrderPlan
	var execErr error
	var cancelErr error

	svc, err := NewService(Config{
		DataDir:     t.TempDir(),
		FixtureMode: true,
		Now:         func() time.Time { return now },
		MarketReader: func(_ context.Context, _, _, _ string, _ int) ([]marketdata.Candle, error) {
			return curCandles, nil
		},
		ExecutionProfile: func() string { return "testnet" },
		LiveExecutor: func(_ context.Context, req OrderRequest, refPrice float64) (LiveExecReceipt, error) {
			execCalls = append(execCalls, req)
			if execErr != nil {
				return LiveExecReceipt{}, execErr
			}
			return LiveExecReceipt{
				VenueOrderID: "ord-live-1",
				FilledPrice:  refPrice,
				Immediate:    true,
			}, nil
		},
		LiveCanceler: func(_ context.Context, plan OrderPlan) error {
			cancelCalls = append(cancelCalls, plan)
			return cancelErr
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	// Snapshot reports Simulated=false when ExecutionProfile != "off".
	snap, err := svc.GetSnapshot(ctx)
	if err != nil || snap.Simulated || snap.ExecutionProfile != "testnet" {
		t.Fatalf("unexpected snapshot: %+v err=%v", snap, err)
	}

	// 1. Live Bracket: stays StatusActive after entry fill, fires live ReduceOnly exit on stop loss.
	br, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:         marketdata.VenueHyperliquid,
		Symbol:        "SOL-PERP",
		Strategy:      StrategyBracket,
		Side:          SideBuy,
		Quantity:      2,
		StopPrice:     95,
		TargetPrice:   115,
		AccountID:     "venue:hl1",
		ExecutionMode: ExecutionModeLive,
	})
	if err != nil {
		t.Fatalf("SubmitOrder(live bracket): %v", err)
	}
	if br.Status != StatusActive || br.FilledQty != 2 || len(execCalls) != 1 {
		t.Fatalf("expected live bracket active with entry filled, got %+v calls=%d", br, len(execCalls))
	}

	// Trigger stop loss -> if LiveExecutor fails, plan MUST stay active with LastError (never fake exit).
	curCandles = makeFlatCandles(now, 20, 94, 93, 96)
	execErr = errors.New("exchange unavailable")
	if _, err := svc.EvaluateActive(ctx); err != nil {
		t.Fatalf("EvaluateActive(fail): %v", err)
	}
	afterFail, _ := svc.GetSnapshot(ctx)
	if afterFail.ActiveCount != 1 || afterFail.Plans[0].LastError == "" {
		t.Fatalf("expected live bracket to remain active with LastError on exit failure, got %+v", afterFail.Plans[0])
	}

	// Now allow LiveExecutor to succeed -> must submit ReduceOnly SELL exit and mark StatusTriggered.
	execErr = nil
	sum, err := svc.EvaluateActive(ctx)
	if err != nil || sum.Triggered != 1 {
		t.Fatalf("expected live bracket stop triggered, got sum=%+v err=%v", sum, err)
	}
	lastCall := execCalls[len(execCalls)-1]
	if lastCall.Side != SideSell || !lastCall.ReduceOnly || lastCall.Quantity != 2 {
		t.Fatalf("expected live bracket ReduceOnly SELL exit qty=2, got %+v", lastCall)
	}

	// 2. Live DCA: SubmitOrder executes ONLY first slice (1/4), EvaluateActive executes slice 2.
	curCandles = makeFlatCandles(now, 20, 100, 99, 101)
	execCalls = nil
	dca, err := svc.SubmitOrder(ctx, OrderRequest{
		Venue:           marketdata.VenueBinance,
		Symbol:          "SOL-USD",
		Strategy:        StrategyDCA,
		Side:            SideBuy,
		Quantity:        4,
		Slices:          4,
		IntervalSeconds: 60,
		AccountID:       "venue:bin1",
		ExecutionMode:   ExecutionModeLive,
	})
	if err != nil {
		t.Fatalf("SubmitOrder(live DCA): %v", err)
	}
	if dca.Status != StatusActive || dca.SlicesFilled != 1 || dca.FilledQty != 1 || len(execCalls) != 1 || execCalls[0].Quantity != 1 {
		t.Fatalf("expected live DCA first slice=1 active, got plan=%+v calls=%+v", dca, execCalls)
	}
	now = now.Add(65 * time.Second)
	if _, err := svc.EvaluateActive(ctx); err != nil {
		t.Fatalf("EvaluateActive(DCA slice 2): %v", err)
	}
	if len(execCalls) != 2 || execCalls[1].Quantity != 1 {
		t.Fatalf("expected second live DCA slice qty=1, got calls=%+v", execCalls)
	}

	// 3. CancelPlan invokes LiveCanceler (and fails closed if cancel returns error).
	cancelErr = errors.New("venue cancel rejected")
	if _, err := svc.CancelPlan(ctx, dca.ID); err == nil {
		t.Fatal("expected CancelPlan to fail closed when LiveCanceler errors")
	}
	cancelErr = nil
	cancelled, err := svc.CancelPlan(ctx, dca.ID)
	if err != nil || cancelled.Status != StatusCancelled || len(cancelCalls) != 2 {
		t.Fatalf("expected live CancelPlan success after LiveCanceler, got %+v calls=%d err=%v", cancelled, len(cancelCalls), err)
	}
}
