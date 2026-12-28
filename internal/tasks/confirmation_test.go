package tasks

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestConfirmationOwnerStart(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	dest := "local\x00http://127.0.0.1:11434/v1"
	cfg := Config{Now: func() time.Time { return now }, DataDir: t.TempDir(), ResearchTarget: func(string, string) (string, error) { return dest, nil }, CheckAI: func(context.Context, string, string) error { return nil }}
	e, err := NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { e.Close() }()
	review := func(job Task) Control {
		a, _, err := e.ReviewControl(ctx, Control{Action: "activate", TaskID: job.ID})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	requireReview := func(a Control, owner string) {
		t.Helper()
		if _, err := e.QuickStart(ctx, a, owner); !errors.Is(err, ErrReviewRequired) {
			t.Fatalf("wanted review, got %v", err)
		}
	}
	j := grantDraft(t, e)
	a := review(j)
	dest = "local\x00https://external.invalid"
	requireReview(a, "owner")
	dest = "local\x00http://127.0.0.1:11434/v1"
	if _, err = e.ApplyControl(ctx, a, false); err == nil {
		t.Fatal("agent started research without owner")
	}
	live, err := e.QuickStart(ctx, a, "owner")
	if err != nil || live.Status != StatusActive || live.Attachments.GrantID == "" {
		t.Fatal(live.Status, err)
	}
	if _, err = e.Pause(ctx, j.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	draft := Task{Name: "Paper", GoalDomain: GoalTrading, ExecMode: ExecStandalone, Status: StatusDraft, ApprovalPolicy: ApprovalAuto, ScheduleKind: ScheduleInterval, ScheduleSpec: ScheduleSpec{IntervalSec: 300}}
	paper, err := e.CreateTask(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.QuickStart(ctx, review(paper), "owner"); err != nil {
		t.Fatal(err)
	}
	draft.ExecutionBinding = ExecutionBinding{AccountID: "venue:test", Venue: "hyperliquid", Symbol: "ETH"}
	draft.Constraints = TaskConstraints{MaxRuns: 4, ExpiresAt: now.Add(3 * time.Hour).Unix(), MaxSpendUSD: 12}
	bot, err := e.CreateTask(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	b := review(bot)
	requireReview(b, "owner")
	if err = e.PreapproveBot(ctx, b, "owner"); err != nil {
		t.Fatal(err)
	}
	requireReview(b, "other")
	now = now.Add(time.Hour)
	requireReview(b, "owner")
	if err = e.PreapproveBot(ctx, b, "owner"); err != nil {
		t.Fatal(err)
	}
	bot.Constraints.MaxSpendUSD = 16
	bot, err = e.Store().UpdateTask(ctx, bot)
	if err != nil {
		t.Fatal(err)
	}
	b = review(bot)
	requireReview(b, "owner")
	if err = e.PreapproveBot(ctx, b, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.QuickStart(ctx, b, "owner"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Pause(ctx, bot.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	requireReview(review(bot), "owner")
	if err = e.SetConfirmation(ctx, "strict"); err != nil {
		t.Fatal(err)
	}
	e.Close()
	e, err = NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strict, err := e.StrictConfirmation(ctx); err != nil || !strict {
		t.Fatal("strict mode lost", err)
	}
	j = grantDraft(t, e)
	requireReview(review(j), "owner")
	if _, err = e.ActivateReviewed(ctx, review(j)); err != nil {
		t.Fatal(err)
	}
}

func TestCompletion2ActivationReview(t *testing.T) {
	task := Task{PolicyHash: "saved"}
	for _, tc := range []struct {
		policy                        string
		pinned, quick, preapprove, ok bool
	}{
		{"saved", true, true, false, true}, {"saved", true, false, true, true},
		{"saved", true, true, true, false}, {"saved", false, true, false, false},
		{"stale", true, false, true, false}, {"stale", true, true, false, false},
	} {
		if err := task.CheckActivationReview(Control{Policy: tc.policy}, tc.pinned, tc.quick, tc.preapprove); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
