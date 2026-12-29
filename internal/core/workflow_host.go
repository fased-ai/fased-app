package core

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/workflows"
)

func (s *Store) workflows() workflows.Runtime {
	accounts := s.tradeAccounts()
	return workflows.Runtime{
		CheckTestnetEntry: func(ctx context.Context, q trade.OrderRequest) error {
			binding, err := accounts.Bind(ctx, q)
			if err != nil {
				return err
			}
			return tradeexec.CheckTestnetEntry(ctx, &s.hl, &s.lt, binding.Account, q)
		},
		Wrap:        agents.WrapUntrustedContextBlock,
		Tasks:       s.tasksEngine,
		LoadedTasks: s.loadedTasksEngine,
		Market:      s.marketDataService,
		Lab:         s.quantLabService,
		Intel:       s.worldIntelService, ScheduledIntel: s.scheduledIntel,
		Trade:         s.tradeService,
		Notifications: s.automationService,
		Mining:        s.wenMiningEngine,
		MiningTask:    s.runMiningTask,
		Now:           s.now,
		Killed:        s.isGlobalKillActive,
		Drawdown:      s.EvaluatePortfolioDrawdown,
		PlanSweep:     s.funds.PlanTaskSweep,
		SubmitSweep:   s.funds.RunSweep,
		Review:        accounts.Review, Queue: s.queueTaskReview,
		RetireReview: func(ctx context.Context, id string) error {
			_, err := s.History.DecideApproval(ctx, id, "rejected", "Superseded Testnet review")
			return err
		},
		AlertApproval: func(ctx context.Context, ap workflows.Approval) {
			s.notifyApprovalRequired(ctx, ap.ID, ap.Title, ap.Summary, agents.AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, ap.Tainted))
		},
		Lookup: func(ctx context.Context, id string) (workflows.Approval, error) {
			ap, err := s.History.GetApproval(ctx, id)
			return workflowApproval(ap), err
		},
		Book: func(ctx context.Context, id, slug string) (predictions.MarketBook, error) {
			rt, err := s.predictionsService()
			if err != nil {
				return predictions.MarketBook{}, err
			}
			return rt.Client.FetchMarketBook(ctx, id, slug)
		},
		Predict: s.predictionExecution().Execute,
		Ask: func(ctx context.Context, task tasks.Task, instructions, rawUserData string, schema map[string]any) (workflows.Answer, error) {
			var r providers.AITaskResult
			var err error
			ref, model := task.Attachments.AIProvider, task.Attachments.AIModel
			if task.ResearchGraph() {
				r, err = s.AI.EvaluateResearch(ctx, ref, model, instructions, rawUserData, schema)
			} else {
				r, err = s.AI.EvaluateWorkflow(ctx, ref, model, instructions, rawUserData)
			}
			return workflows.Answer{IncludedAccount: r.IncludedAccount, CostMicroUSD: r.CostMicroUSD, Text: r.Text, Provider: r.Provider, Model: r.Model, InputTokens: int64(r.InputTokens), OutputTokens: int64(r.OutputTokens)}, err
		},
		Classify: s.AI.ClassifyForProfile,
	}
}
func workflowApproval(ap AgentApproval) workflows.Approval {
	return workflows.Approval{ID: ap.ID, Title: ap.Title, Summary: ap.Summary, Tainted: ap.Tainted, ToolName: ap.ToolName, PayloadJSON: ap.PayloadJSON, Status: ap.Status, CreatedAt: ap.CreatedAt}
}
func (s *Store) queueTaskReview(ctx context.Context, task tasks.Task, title, summary string, rawArgs json.RawMessage) (string, error) {
	profileID := s.Profiles.DefaultProfileID(ctx)
	th, err := s.History.SourceThread(ctx, profileID, "task", nonEmpty(task.ID, "workflow-orders"), nonEmpty(task.Name, "Task Approvals"))
	if err != nil {
		return "", err
	}
	draft := agents.Draft{Title: title, Summary: summary, PayloadJSON: string(rawArgs)}
	ap, err := s.History.QueueReview(ctx, th, "workflow_trade_order", string(rawArgs), draft, task.Tainted)
	if err != nil {
		return "", err
	}
	return ap.ID, nil
}

func taskDraftTainted(ctx context.Context, s *Store, fallback string) bool {
	id := nonEmpty(agents.AgentThreadIDFromCtx(ctx), strings.TrimSpace(fallback))
	if agents.IsContextTainted(ctx) {
		return true
	}
	if id == "" {
		return false
	}
	ts, _ := s.History.GetThreadTaint(ctx, id)
	return ts > 0
}
