package workflows

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestTaskSourceOrdering(t *testing.T) {
	clocks := bridgeClock{}
	if !clocks.ordered("a", 100) || clocks.ordered("a", 99) || !clocks.ordered("b", 99) {
		t.Fatal("source ordering crossed feeds")
	}
	var seq uint64
	if acceptTaskObservation(&seq, 3, false, 100, 99, 101) || acceptTaskObservation(&seq, 4, true, 100, 99, 101) || acceptTaskObservation(&seq, 5, false, 96, 99, 101) || !acceptTaskObservation(&seq, 6, false, 100, 99, 101) || acceptTaskObservation(&seq, 6, false, 100, 99, 101) {
		t.Fatal("accepted stale or incomplete event or rejected fresh observation")
	}
}

func TestStep6WalletMonitorScope(t *testing.T) {
	ctx := t.Context()
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for _, id := range []string{"a", "b"} {
		if _, err = svc.CreateSolanaTrigger(ctx, trade.CreateSolanaTriggerRequest{WalletID: id, Kind: trade.TriggerKindLimit, InputMint: "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v", OutputMint: "So11111111111111111111111111111111111111112", AmountHuman: "50", TargetPriceUSD: 150, Direction: "below"}); err != nil {
			t.Fatal(err)
		}
	}
	rt := Runtime{Trade: func() (*trade.Service, error) { return svc, nil }}
	res, err := rt.Run(ctx, tasks.Task{GoalDomain: tasks.GoalTrading, ExecutionBinding: tasks.ExecutionBinding{WalletHandle: "@wallet:a"}}, tasks.RunInput{})
	var view struct {
		WalletID         string
		TriggersObserved int
	}
	if err != nil || res.SignalEmitted || json.Unmarshal([]byte(res.ResultJSON), &view) != nil || view.WalletID != "a" || view.TriggersObserved != 1 {
		t.Fatalf("wrong monitor result %s %v", res.ResultJSON, err)
	}
}

func TestWorkflowRevokedWhileReviewingAccount(t *testing.T) {
	ctx := t.Context()
	e, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	a, err := e.CreateTask(ctx, tasks.Task{Name: "manual", GoalDomain: tasks.GoalTrading, Status: tasks.StatusActive, ApprovalPolicy: tasks.ApprovalManual, ExecutionBinding: tasks.ExecutionBinding{Venue: "lighter", AccountID: "venue:a"}})
	if err != nil {
		t.Fatal(err)
	}
	queued := false
	s := Runtime{Tasks: func() (*tasks.Engine, error) { return e, nil }, Review: func(context.Context, trade.OrderRequest) (string, error) {
		_, err := e.Pause(ctx, a.ID, "revoked")
		return "policy", err
	}, Queue: func(context.Context, tasks.Task, string, string, json.RawMessage) (string, error) {
		queued = true
		return "id", nil
	}}
	if _, err = s.QueueOrder(ctx, a, "run", "node", trade.OrderRequest{AccountID: "venue:a", Venue: "lighter", Symbol: "BTC", Quantity: 1}); err == nil || queued {
		t.Errorf("review queued after revoke: %v %v", queued, err)
	}
}
