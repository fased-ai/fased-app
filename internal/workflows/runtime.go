package workflows

import (
	"context"
	"encoding/json"
	"github.com/fased-ai/fased-app/internal/custody"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/wenmining"
	"github.com/fased-ai/fased-app/internal/worldintel"
)

// Runtime interprets one task at a time on the caller's context. The Tasks
// engine owns scheduling, grants, run persistence and restart recovery.
type Runtime struct {
	CheckTestnetEntry func(context.Context, trade.OrderRequest) error
	Wrap              func(string, string) string
	Tasks             func() (*tasks.Engine, error)
	LoadedTasks       func() *tasks.Engine
	Market            func() (*marketdata.Service, error)
	Lab               func() (*quantlab.Service, error)
	ScheduledIntel    func(context.Context, tasks.RunInput) ([]worldintel.IntelEvent, error)
	Intel             func() (*worldintel.Service, error)
	Trade             func() (*trade.Service, error)
	Notifications     func() (*automation.Service, error)
	Mining            func() (*wenmining.Engine, error)
	MiningTask        tasks.DomainRunner
	Now               func() time.Time
	Killed            func(context.Context) bool
	Drawdown          func(context.Context) (trade.PortfolioDrawdownStatus, error)
	PlanSweep         func(context.Context, string) (custody.SweepPlan, error)
	SubmitSweep       func(context.Context, custody.SweepPlan, string, func(context.Context) error) ([]string, error)
	Review            func(context.Context, trade.OrderRequest) (string, error)
	Queue             func(context.Context, tasks.Task, string, string, json.RawMessage) (string, error)
	RetireReview      func(context.Context, string) error
	AlertApproval     func(context.Context, Approval)
	Lookup            func(context.Context, string) (Approval, error)
	Book              func(context.Context, string, string) (predictions.MarketBook, error)
	Predict           func(context.Context, predictions.OrderRequest) (predictions.OrderRecord, error)

	Ask      func(context.Context, tasks.Task, string, string, map[string]any) (Answer, error)
	Classify func(context.Context, string, decision.EvaluateRequest) (decision.EvaluateResponse, error)
}

type Approval struct {
	ID, Title, Summary            string
	Tainted                       bool
	ToolName, PayloadJSON, Status string
	CreatedAt                     int64
}
type Answer struct {
	IncludedAccount           string
	Provider, Model, Text     string
	CostMicroUSD              int64
	InputTokens, OutputTokens int64
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}
