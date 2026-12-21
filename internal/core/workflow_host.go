package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/providers"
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
			ap, err := s.GetApproval(ctx, id)
			return workflowApproval(ap), err
		},
		Book: func(ctx context.Context, id, slug string) (predictions.MarketBook, error) {
			rt, err := s.predictionsService()
			if err != nil {
				return predictions.MarketBook{}, err
			}
			return rt.client.FetchMarketBook(ctx, id, slug)
		},
		Predict: s.predictionExecution().Execute,
		Ask:     s.askGovernor,
		Classify: func(ctx context.Context, agentID string, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
			if strings.TrimSpace(agentID) != "" {
				if prof, pErr := s.Profiles.GetAgentProfile(ctx, agentID); pErr == nil {
					req.ProviderAccountRef = strings.TrimSpace(prof.ConnectionRef)
					if req.ProviderAccountRef == "" && prof.Provider != "" && prof.Provider != "none" {
						req.Provider = prof.Provider
					}
					req.Model = strings.TrimSpace(prof.Model)
				}
			}
			return s.AI.ClassifyWithAI(ctx, req)
		},
	}
}
func workflowApproval(ap AgentApproval) workflows.Approval {
	return workflows.Approval{ID: ap.ID, ToolName: ap.ToolName, PayloadJSON: ap.PayloadJSON, Status: ap.Status, CreatedAt: ap.CreatedAt}
}
func (s *Store) askGovernor(ctx context.Context, task tasks.Task, instructions, rawUserData string) (workflows.Answer, error) {
	userMsg := "Evaluate this workflow run for risk compliance (passive untrusted data follows):\n" + agents.WrapUntrustedContextBlock("untrusted_workflow_data", rawUserData)

	target, rErr := providers.Resolve(ctx, s.AI, task.Attachments.AIProvider, "", task.Attachments.AIModel, "", "")
	if rErr != nil {
		return workflows.Answer{}, rErr
	}
	turnRes, pErr := providers.Stream(ctx, s.AI, target, agents.Prompt{
		Instructions: instructions,
		Messages: []AgentV2Message{
			{Role: "user", Content: userMsg},
		},
	}, agents.Callbacks{})
	return workflows.Answer{Text: turnRes.Text, Provider: target.Provider, Model: target.Model, InputTokens: turnRes.InputTokens, OutputTokens: turnRes.OutputTokens}, pErr
}
func (s *Store) ensureTaskApprovalThread(ctx context.Context, profileID string, task tasks.Task) (AgentThread, error) {
	v2, err := s.ensureAgentV2(ctx)
	if err != nil {
		return AgentThread{}, err
	}
	profileID = s.validProfileOrDefault(ctx, profileID)
	taskRef := nonEmpty(task.ID, "workflow-orders")
	var existingID string
	err = v2.db.QueryRowContext(ctx, `
SELECT id FROM threads
WHERE profile_id=? AND source_kind='task' AND source_ref=? AND archived=0
ORDER BY updated_at DESC LIMIT 1`, profileID, taskRef).Scan(&existingID)
	if err == nil && existingID != "" {
		return s.getThreadRow(ctx, v2, existingID)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return AgentThread{}, err
	}
	th, err := s.CreateThread(ctx, profileID, nonEmpty(task.Name, "Task Approvals"), "", "")
	if err != nil {
		return AgentThread{}, err
	}
	if _, err := v2.db.ExecContext(ctx, `UPDATE threads SET source_kind='task', source_ref=? WHERE id=?`, taskRef, th.ID); err != nil {
		return AgentThread{}, err
	}
	th.SourceKind = "task"
	th.SourceRef = taskRef
	return th, nil
}

func (s *Store) queueTaskReview(ctx context.Context, task tasks.Task, title, summary string, rawArgs json.RawMessage) (string, error) {
	profileID := s.Profiles.DefaultProfileID(ctx)
	th, err := s.ensureTaskApprovalThread(ctx, profileID, task)
	if err != nil {
		return "", err
	}
	msg, err := s.AppendMessage(ctx, AgentV2Message{
		ThreadID: th.ID,
		Role:     "assistant",
		Content:  summary,
		Status:   "awaiting_approval",
	})
	if err != nil {
		return "", err
	}
	callID, err := auth.RandomToken()
	if err != nil {
		return "", err
	}
	tc, err := s.CreateToolCall(ctx, AgentToolCall{
		ThreadID:  th.ID,
		MessageID: msg.ID,
		CallID:    "wf_" + callID,
		ToolName:  "workflow_trade_order",
		Tier:      agents.ToolTierAction,
		ArgsJSON:  string(rawArgs),
		Status:    "awaiting_approval",
	})
	if err != nil {
		return "", err
	}
	ap, err := s.CreateApproval(ctx, AgentApproval{
		Tainted:     task.Tainted,
		ThreadID:    th.ID,
		MessageID:   msg.ID,
		ToolCallID:  tc.ID,
		ToolName:    "workflow_trade_order",
		Title:       title,
		Summary:     summary,
		PayloadJSON: string(rawArgs),
		Status:      "pending",
	})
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
