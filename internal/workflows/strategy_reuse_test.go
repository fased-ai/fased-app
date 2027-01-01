package workflows

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestRouteStrategyReuse(t *testing.T) {
	ctx := t.Context()
	now := time.Now().UTC()
	s, err := trade.NewService(trade.Config{DataDir: t.TempDir(), Now: func() time.Time { return now }, MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return []marketdata.Candle{{Time: now.Unix(), Open: 100, High: 101, Low: 99, Close: 100}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	denied := errors.New("grant revoked")
	var reviews atomic.Int32
	r := Runtime{Now: func() time.Time { return now }, Trade: func() (*trade.Service, error) { return s, nil }, Tasks: func() (*tasks.Engine, error) { return nil, denied }, Review: func(context.Context, trade.OrderRequest) (string, error) { reviews.Add(1); return "", nil }}
	task := tasks.Task{ID: "bot-reuse", Name: "Paper slices", ExecutionBinding: tasks.ExecutionBinding{AccountID: "paper"}}
	q := trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Side: trade.SideBuy, Strategy: trade.StrategyDCA, Quantity: 3, Slices: 3, IntervalSeconds: 60}
	type result struct {
		plan   *trade.OrderPlan
		reused bool
		err    error
	}
	out := make(chan result, 5)
	start := make(chan struct{})
	for range cap(out) {
		go func() {
			<-start
			p, _, reused, err := r.RouteOrder(ctx, task, "run", "node", q)
			out <- result{p, reused, err}
		}()
	}
	close(start)
	var id string
	newPlans := 0
	for range cap(out) {
		got := <-out
		if got.err != nil || got.plan == nil {
			t.Fatalf("route failed %v", got.err)
		}
		if !got.reused {
			newPlans++
		}
		if id != "" && id != got.plan.ID {
			t.Fatal("duplicate strategy")
		}
		id = got.plan.ID
	}
	if newPlans != 1 || int(reviews.Load()) != cap(out) {
		t.Fatalf("%d new plans in %d reviews", newPlans, reviews.Load())
	}
	now = now.Add(61 * time.Second)
	p, _, reused, err := r.RouteOrder(ctx, task, "next", "node", q)
	if err != nil || !reused || p == nil || p.ID != id || p.SlicesFilled != 1 {
		t.Fatalf("reuse triggered a sweep: %+v %v", p, err)
	}
	changed := q
	changed.Quantity++
	if _, _, _, err = r.RouteOrder(ctx, task, "changed", "node", changed); err == nil {
		t.Error("changed terms reused")
	}
	task.CreatedVia = "trade"
	if _, _, _, err = r.RouteOrder(ctx, task, "revoked", "node", q); !errors.Is(err, denied) {
		t.Errorf("reused before grant check: %v", err)
	}
	if _, err = s.EvaluateActive(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err := s.GetSnapshot(ctx)
	if err != nil || len(snap.Plans) != 1 || snap.Plans[0].SlicesFilled != 2 {
		t.Fatalf("regular evaluator did not progress: %+v %v", snap.Plans, err)
	}
}
