package workflows

import (
	"context"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"strings"
	"testing"
	"time"
)

func TestStrategyTaskRestoreAndLateDecision(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	legacy, err := trade.NewService(trade.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	bot, err := legacy.CreateBot(ctx, trade.CreateBotRequest{Name: "Saved agent", Kind: trade.BotKindAIAgent, AgentID: "profile", Venue: "lighter", Symbol: "BTC", MaxNotionalUSD: 15})
	if err != nil {
		t.Fatal(err)
	}
	if err = legacy.Close(); err != nil {
		t.Fatal(err)
	}
	var svc *trade.Service
	var eng *tasks.Engine
	wf := Runtime{Tasks: func() (*tasks.Engine, error) { return eng, nil }, Trade: func() (*trade.Service, error) { return svc, nil }}
	eng, err = tasks.NewEngine(tasks.Config{DataDir: dir, DomainRunner: wf.Run})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	calls := 0
	svc, err = trade.NewService(trade.Config{DataDir: dir, StrategyTask: wf.StrategyTask, Now: func() time.Time { return time.Unix(1764000000+3600, 0) },
		MarketReader: func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
			return []marketdata.Candle{{Time: 1764000000, Open: 100, High: 101, Low: 99, Close: 100}}, nil
		},
		AgentEvaluator: func(_ context.Context, b trade.TradeBot, _ []marketdata.Candle) (string, string, string, error) {
			calls++
			if b.AgentID != "profile" {
				t.Fatal("lost agent")
			}
			_, err := eng.Pause(ctx, b.ID, "owner paused")
			return "long", trade.SideBuy, "", err
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for range 2 {
		if err := svc.RestoreStrategies(ctx); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{})
	if err != nil || len(rows) != 1 || rows[0].ID != bot.ID || rows[0].Status != tasks.StatusDraft || rows[0].Attachments.GrantID != "" {
		t.Fatalf("unexpected migration: %+v %v", rows, err)
	}
	if err = eng.SetConfirmation(ctx, "strict"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetBotStatus(ctx, bot.ID, "start", nil); err == nil {
		t.Fatal("strict start bypassed owner review")
	}
	if err = eng.SetConfirmation(ctx, "standard"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetBotStatus(ctx, bot.ID, "start", nil); err != nil {
		t.Fatal(err)
	}
	active, err := eng.GetTask(ctx, bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = wf.Run(ctx, active, tasks.RunInput{}); err == nil || calls != 1 {
		t.Fatal("late decision was not rejected", calls, err)
	}
	bots, err := svc.ListBots(ctx)
	if err != nil || len(bots) != 1 || bots[0].Status != trade.BotStatusPaused || bots[0].LastBarTime != 0 {
		t.Fatal("paused agent consumed bar", bots, err)
	}
}

func TestStrategyTaskLiveDraftNeedsReview(t *testing.T) {
	ctx := t.Context()
	eng, err := tasks.NewEngine(tasks.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	wf := Runtime{Tasks: func() (*tasks.Engine, error) { return eng, nil }}
	b := trade.TradeBot{ID: "bot-live", Name: "Legacy", AccountID: "venue:fixture", ExecutionMode: trade.ExecutionModeLive, Kind: trade.BotKindAIAgent, AgentID: "profile", Venue: "lighter", Symbol: "BTC", Interval: "1h", MaxNotionalUSD: 15, Status: trade.BotStatusRunning, DeploymentID: "old"}
	if _, err = wf.StrategyTask(ctx, b, "start", "testnet"); err == nil {
		t.Fatal("legacy live start bypassed Task review")
	}
	d, err := eng.GetTask(ctx, b.ID)
	if err != nil || d.Status != tasks.StatusDraft || d.ExecutionBinding.Cluster != "testnet" || d.Attachments.GrantID != "" || d.Constraints.MaxRuns != 1 {
		t.Fatal("live grant inherited", d, err)
	}
	review, _, err := eng.ReviewControl(ctx, tasks.Control{Action: "activate", TaskID: d.ID})
	if err == nil {
		_, err = eng.ActivateReviewed(ctx, review)
	}
	if err == nil || !strings.Contains(err.Error(), "reviewed evidence") {
		t.Fatalf("legacy AI strategy must require reviewed evidence, got %v", err)
	}
	// An existing deployment must also be refused after an upgrade.
	d.Status = tasks.StatusActive
	d.Attachments.GrantID = "old-grant"
	d.PolicyHash = tasks.ComputeTaskPolicyHash(d)
	if err = eng.CheckDeployment(ctx, d); err == nil || !strings.Contains(err.Error(), "reviewed evidence") {
		t.Fatalf("existing deployment escaped review: %v", err)
	}
}
