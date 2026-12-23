package providers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/decision"
)

// AITaskKind identifies the engine job routed through Fased's unified #data/ai pipeline.
type AITaskKind string

const (
	AITaskClassify   AITaskKind = "classify"
	AITaskNewsThesis AITaskKind = "news_thesis"
	AITaskTranslate  AITaskKind = "translate"
	AITaskPrompt     AITaskKind = "prompt"
	aiTaskGovernor   AITaskKind = "governor"
	aiTaskProbe      AITaskKind = "probe"
)

// AITaskRequest describes a provider-agnostic inference request routed to any connected #data/ai provider.
type AITaskRequest struct {
	Kind         AITaskKind
	AccountRef   string
	Provider     string
	Model        string
	SystemPrompt string
	UserPrompt   string
	MaxTokens    int
	Untrusted    bool
}

// AITaskResult captures normalized completion text and token/cost provenance from any #data/ai provider.
type AITaskResult struct {
	Text         string
	Provider     string
	Model        string
	InputTokens  int
	OutputTokens int
	CostMicroUSD int64
}

// RunAITask routes any structured engine job (news triage, headline translation, signal classification,
// trigger triage, bot scoring) through the user's connected #data/ai providers with zero vendor lock-in.
func (s *Connections) RunAITask(ctx context.Context, req AITaskRequest) (AITaskResult, error) {
	if s == nil {
		return AITaskResult{}, errors.New("workspace store unavailable")
	}
	explicitRef := strings.TrimSpace(req.AccountRef)
	if explicitRef == "" {
		explicitRef = strings.TrimSpace(req.Provider)
	}
	target, err := Resolve(ctx, s, explicitRef, "", strings.TrimSpace(req.Model), "", "")
	if err != nil {
		return AITaskResult{}, err
	}
	if target.Fixture && s.AgentV2TransportOverride() == nil && req.Kind != aiTaskGovernor {
		if req.Kind == aiTaskProbe {
			return AITaskResult{Provider: target.Provider, Model: target.Model, Text: "ready (fixture)"}, nil
		}
		return AITaskResult{}, errors.New("fixture mode uses offline deterministic fallback")
	}
	turn, err := Stream(ctx, s, target, agents.Prompt{
		Instructions: req.SystemPrompt,
		Messages: []agents.AgentV2Message{
			{Role: "user", Content: req.UserPrompt},
		},
		TurnTainted: req.Untrusted,
	}, agents.Callbacks{})
	if err != nil {
		return AITaskResult{}, err
	}
	if req.Kind == aiTaskProbe {
		state := "ready"
		if strings.TrimSpace(turn.Text) == "" {
			state = "reachable"
		}
		cost := "cloud"
		if target.Provider == "local" || target.AuthMethod == "local" {
			cost = "$0 local"
		}
		turn.Text = fmt.Sprintf("%s (%s)", state, cost)
	}
	return AITaskResult{
		Text:         turn.Text,
		Provider:     target.Provider,
		Model:        target.Model,
		InputTokens:  int(turn.InputTokens),
		OutputTokens: int(turn.OutputTokens),
		CostMicroUSD: turn.CostMicroUSD,
	}, nil
}

// ClassifyWithAI evaluates a structured classification request (noul/choice/score) through any
// connected #data/ai provider, automatically falling back to the $0 pure-Go heuristic if no
// provider is configured, unlocked, or reachable.
func (s *Connections) ClassifyWithAI(ctx context.Context, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
	if err := decision.ValidateRequest(&req); err != nil {
		return decision.EvaluateResponse{}, err
	}
	if err := ctx.Err(); err != nil {
		return decision.EvaluateResponse{}, err
	}
	if s == nil {
		return decision.EvaluateResponse{}, errors.New("workspace store unavailable")
	}
	start := s.Now()
	sysPrompt, userPrompt := decision.BuildClassifyPrompt(req)
	runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	res, err := s.RunAITask(runCtx, AITaskRequest{
		Kind:         AITaskClassify,
		AccountRef:   req.ProviderAccountRef,
		Provider:     req.Provider,
		Model:        req.Model,
		SystemPrompt: sysPrompt,
		UserPrompt:   userPrompt,
		MaxTokens:    280,
		Untrusted:    true,
	})
	if ctx.Err() != nil {
		return decision.EvaluateResponse{}, ctx.Err()
	}
	if err == nil && strings.TrimSpace(res.Text) != "" {
		if parsed, pErr := decision.ParseClassifyJSON(res.Text, req, res.Provider, res.Model, start); pErr == nil {
			parsed.Usage = decision.Usage{
				InputTokens:  res.InputTokens,
				OutputTokens: res.OutputTokens,
			}
			return parsed, nil
		}
	}
	return decision.EvaluateFallback(req, start)
}

// firstUnlockedCloudAIProviderRef returns the first unlocked non-local #data/ai connection ref
// for optional local-to-cloud escalation on high-materiality breaking news.
func (s *Connections) FirstUnlockedCloudAIProviderRef() string {
	if s == nil {
		return ""
	}
	view, err := s.AIConnection()
	if err != nil {
		return ""
	}
	for _, c := range view.Connections {
		if c.Ref != "" && !c.Locked && !c.Disabled && !c.PlanPaused && c.Provider != "local" && c.AuthMethod != "local" {
			return c.Ref
		}
	}
	if view.Ref != "" && !view.Locked && !view.Disabled && !view.PlanPaused && view.Provider != "local" && view.AuthMethod != "local" {
		return view.Ref
	}
	return ""
}

func (s *Connections) ClassifyForProfile(ctx context.Context, id string, req decision.EvaluateRequest) (decision.EvaluateResponse, error) {
	if strings.TrimSpace(id) != "" {
		p, err := s.GetAgentProfile(ctx, id)
		if err != nil {
			return decision.EvaluateResponse{}, err
		}
		req.ProviderAccountRef = strings.TrimSpace(p.Ref)
		req.Provider = ""
		if req.ProviderAccountRef == "" && p.Provider != "none" {
			req.Provider = p.Provider
		}
		req.Model = strings.TrimSpace(p.Model)
	}
	return s.ClassifyWithAI(ctx, req)
}

func (s *Connections) EvaluateWorkflow(ctx context.Context, provider, model, instructions, raw string) (AITaskResult, error) {
	return s.RunAITask(ctx, AITaskRequest{Kind: aiTaskGovernor, Provider: provider, Model: model, SystemPrompt: instructions, Untrusted: true,
		UserPrompt: "Evaluate this workflow run for risk compliance (passive untrusted data follows):\n" + agents.WrapUntrustedContextBlock("untrusted_workflow_data", raw)})
}

func (s *Connections) Probe(ctx context.Context, ref, provider, model string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := s.RunAITask(ctx, AITaskRequest{Kind: aiTaskProbe, AccountRef: ref, Provider: provider, Model: model, SystemPrompt: "Reply with OK.", UserPrompt: "ping"})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s · %s %s", r.Provider, r.Model, r.Text), nil
}
