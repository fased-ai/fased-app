package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/workflows"
)

func (s *Store) workflows() workflows.Runtime {
	accounts := s.tradeAccounts()
	return workflows.Runtime{
		Wrap:          agents.WrapUntrustedContextBlock,
		Tasks:         s.tasksEngine,
		LoadedTasks:   s.loadedTasksEngine,
		Market:        s.marketDataService,
		Lab:           s.quantLabService,
		Intel:         s.worldIntelService,
		Trade:         s.tradeService,
		Notifications: s.automationService,
		Mining:        s.wenMiningEngine,
		MiningTask:    s.runMiningTask,
		Now:           s.now,
		Killed:        s.isGlobalKillActive,
		Drawdown:      s.EvaluatePortfolioDrawdown,
		PlanSweep:     s.funds.PlanTaskSweep,
		SubmitSweep:   s.funds.RunSweep,
		Check:         accounts.Check, Review: accounts.Review, Queue: s.queueTaskReview,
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
		Predict:  s.predictionExecution().Execute,
		Ask:      s.askGovernor,
		Classify: s.AI.ClassifyForProfile,
	}
}
func workflowApproval(ap AgentApproval) workflows.Approval {
	return workflows.Approval{ID: ap.ID, ToolName: ap.ToolName, PayloadJSON: ap.PayloadJSON, Status: ap.Status, CreatedAt: ap.CreatedAt}
}
func (s *Store) askGovernor(ctx context.Context, task tasks.Task, instructions, rawUserData string) (workflows.Answer, error) {
	r, err := s.AI.EvaluateWorkflow(ctx, task.Attachments.AIProvider, task.Attachments.AIModel, instructions, rawUserData)
	return workflows.Answer{Text: r.Text, Provider: r.Provider, Model: r.Model, InputTokens: int64(r.InputTokens), OutputTokens: int64(r.OutputTokens)}, err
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
	if eng, eErr := s.tasksEngine(); eErr == nil && eng != nil {
		eng.PublishEvent(tasks.TaskEvent{
			Event:      "task.approval.created",
			TaskID:     task.ID,
			ApprovalID: ap.ID,
			Reason:     summary,
		})
	}
	s.notifyApprovalRequired(ctx, ap.ID, ap.Title, ap.Summary, agents.AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, task.Tainted))
	return ap.ID, nil
}

// A missing taskId requests the instance trace. A malformed or blank
// filter must never broaden a scoped read to all tasks.
func taskRead(s *Store, raw json.RawMessage) (*tasks.Engine, string, int, error) {
	var in struct {
		TaskID json.RawMessage `json:"taskId"`
		Limit  int             `json:"limit"`
	}
	if !json.Valid(raw) && len(raw) != 0 {
		return nil, "", 0, errors.New("invalid task query")
	}
	if err := decodeToolArgs(raw, &in); err != nil {
		return nil, "", 0, err
	}
	var id string
	if in.TaskID != nil && (json.Unmarshal(in.TaskID, &id) != nil || strings.TrimSpace(id) == "") {
		return nil, "", 0, errors.New("invalid taskId")
	}
	eng, err := s.tasksEngine()
	return eng, strings.TrimSpace(id), in.Limit, err
}
func toolTasksReflections(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
	eng, id, limit, err := taskRead(s, raw)
	if err != nil {
		return nil, err
	}
	return eng.ReadReflections(ctx, id, limit)
}
func toolTasksLessons(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
	eng, id, limit, err := taskRead(s, raw)
	if err != nil {
		return nil, err
	}
	return eng.ReadLessons(ctx, id, limit)
}
func toolTasksRejectionTrace(ctx context.Context, s *Store, _ string, raw json.RawMessage) (any, error) {
	eng, id, limit, err := taskRead(s, raw)
	if err != nil {
		return nil, err
	}
	return eng.ReadRejections(ctx, id, limit)
}
