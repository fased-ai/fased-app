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
	if req.Kind == aiTaskGovernor && !s.ProviderFixture() {
		if err := s.CheckPin(ctx, RolePin{Ref: explicitRef, Model: req.Model}, true); err != nil {
			return AITaskResult{}, fmt.Errorf("unattended AI: %w", err)
		}
	}
	if req.Kind != aiTaskGovernor && req.Kind != aiTaskProbe && explicitRef == "" && req.Model == "" {
		roles, err := s.Roles()
		if err != nil {
			return AITaskResult{}, err
		}
		if pin, ok := roles["fast"]; ok {
			if err := s.CheckPin(ctx, pin, true); err != nil {
				return AITaskResult{}, err
			}
			// A preference alone cannot authorize remote background disclosure.
			v, err := s.AIConnection(pin.Ref)
			if err != nil || v.AuthMethod != "local" {
				return AITaskResult{}, errors.New("remote background inference requires an explicit account and model")
			}
			explicitRef, req.Model = pin.Ref, pin.Model
		}
	}
	target, err := resolve(ctx, s, explicitRef, "", strings.TrimSpace(req.Model), "", "", false)
	if err != nil {
		return AITaskResult{}, err
	}
	if _, research := ctx.Value(researchEndpointKey{}).(string); research && (target.Provider != "local" || target.Ref != explicitRef || target.Model != req.Model) {
		return AITaskResult{}, errors.New("research route changed")
	}
	// A chat login or CLI session is not a grant for background inference.
	if req.Kind != aiTaskProbe && target.AuthMethod != "fixture" && !taskModelAllowed(target.Provider, target.AuthMethod, target.Model) {
		return AITaskResult{}, errors.New("unattended AI requires a local model or an authorized API key")
	}
	if req.Kind == aiTaskGovernor && target.AuthMethod == "api-key" {
		// Never resolve a scheduled remote job by brand or substitute a default model.
		if target.Ref != explicitRef || req.Model == "" || s.ValidateProfileRoute(agents.AgentProfile{Provider: target.Provider, ConnectionRef: target.Ref, Model: req.Model}) != nil {
			return AITaskResult{}, errors.New("select an available account and model for unattended AI")
		}
	}
	if target.Fixture && s.AgentV2TransportOverride() == nil && req.Kind != aiTaskGovernor {
		if req.Kind == aiTaskProbe {
			return AITaskResult{Provider: target.Provider, Model: target.Model, Text: "ready (fixture)"}, nil
		}
		return AITaskResult{}, errors.New("fixture mode uses offline deterministic fallback")
	}
	turn, err := Stream(ctx, s, target, agents.Prompt{
		Purpose:      string(req.Kind),
		Instructions: req.SystemPrompt,
		Messages: []agents.AgentV2Message{
			{Role: "user", Content: req.UserPrompt},
		},
		TurnTainted: req.Untrusted,
	}, agents.Callbacks{})
	if err != nil {
		return AITaskResult{}, err
	}
	if _, research := ctx.Value(researchEndpointKey{}).(string); research {
		if err := ctx.Err(); err != nil {
			return AITaskResult{}, err
		}
		if turn.ReportedModel != target.Model || (turn.FinishReason != "completed" && turn.FinishReason != "stop") || turn.CostMicroUSD != 0 || turn.InputTokens < 0 || turn.InputTokens > 16384 || turn.OutputTokens < 0 || turn.OutputTokens > 16384-turn.InputTokens || len(turn.Text) > 4096 || agents.UnsafeAIText(turn.Text) {
			return AITaskResult{}, errors.New("unverified or out-of-budget research result")
		}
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

// CloudTriagePin is only used after explicit News escalation. Disclosure
// for this account, model and news purpose is still required by Stream.
func (s *Connections) CloudTriagePin(ctx context.Context) (RolePin, error) {
	roles, err := s.Roles()
	if err != nil {
		return RolePin{}, err
	}
	pin := roles["fast"]
	if err = s.CheckPin(ctx, pin, true); err != nil {
		return RolePin{}, err
	}
	v, err := s.AIConnection(pin.Ref)
	if err != nil || v.AuthMethod != "api-key" {
		return RolePin{}, errors.New("cloud escalation requires an eligible Fast API model")
	}
	return pin, nil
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

type researchEndpointKey struct{}
type researchSchemaKey struct{}

// ResearchTarget keeps the existing local grant encoding. The reviewed policy
// already pins each connection and model. A role default cannot retarget it.
func (s *Connections) ResearchTarget(ref, model string) (string, error) {
	endpoint, err := s.researchEndpoint(ref, model)
	if err != nil {
		return "", err
	}
	if s.InstanceID == nil || s.InstanceID() == "" {
		return "", errors.New("missing research instance")
	}
	return s.InstanceID() + "\x00" + endpoint, nil
}

func (s *Connections) researchEndpoint(ref, model string) (string, error) {
	v, err := s.AIConnection(ref)
	if err != nil || v.Endpoint == "" || v.Provider != "local" || v.AuthMethod != "local" || !s.pinAvailable(v, RolePin{Ref: ref, Model: model}, true) {
		return "", errors.New("choose an available local model for research")
	}
	return v.Endpoint, nil
}
func (s *Connections) EvaluateResearch(ctx context.Context, ref, model, instructions, data string, schema map[string]any) (AITaskResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return AITaskResult{}, err
	}
	if s.CheckQuota == nil || s.RecordServiceUsage == nil {
		return AITaskResult{}, errors.New("research quota unavailable")
	}
	endpoint, err := s.researchEndpoint(ref, model)
	if err != nil {
		return AITaskResult{}, err
	}
	if agents.UnsafeAIText(data) || agents.UnsafeAIText(instructions) {
		return AITaskResult{}, errors.New("sensitive research input blocked")
	}
	ctx = context.WithValue(ctx, researchEndpointKey{}, endpoint)
	if schema != nil {
		ctx = context.WithValue(ctx, researchSchemaKey{}, schema)
	}
	return s.RunAITask(ctx, AITaskRequest{Kind: aiTaskGovernor, AccountRef: ref, Model: model, SystemPrompt: instructions, Untrusted: true, UserPrompt: agents.WrapUntrustedContextBlock("untrusted_workflow_data", data)})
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
