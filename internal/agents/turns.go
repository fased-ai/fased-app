package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
)

type Route struct {
	Ref        string
	Provider   string
	Name       string
	AuthMethod string
	Model      string
	Fixture    bool
}

type ProviderToolCall struct {
	ItemID   string `json:"itemId,omitempty"`
	CallID   string `json:"callId"`
	Name     string `json:"name"`
	ArgsJSON string `json:"argsJson"`
}

type Result struct {
	ReportedModel    string `json:"-"`
	CostMicroUSD     int64
	ResponseID       string
	Text             string
	Reasoning        string
	ToolCalls        []ProviderToolCall
	CLIToolCalls     []AgentToolCall
	CLIApprovals     []AgentApproval
	AwaitingApproval bool
	InputTokens      int64
	OutputTokens     int64
	CachedTokens     int64
	FinishReason     string
}

// AgentV2SecretSubmission carries an owner-entered secret only across the HTTP approval request
// to the encrypted vault layer. It must never be persisted to agents.sqlite or logged.
type AgentV2SecretSubmission struct {
	Value      string `json:"value"`
	Passphrase string `json:"passphrase,omitempty"`
	Name       string `json:"name,omitempty"`
}

func (s *AgentV2SecretSubmission) containsInput(text string) bool {
	return strings.Contains(text, strings.TrimSpace(s.Value)) || s.Passphrase != "" && strings.Contains(text, s.Passphrase)
}

// Turns owns the conversation loop and approval state machine. It only receives
// the tools and workflow capabilities bound to the current workspace.
type Turns struct {
	TriggerPrompt func(context.Context, string) (string, error)
	History       *History
	Specs         func() []AgentToolSpec
	Lookup        func(string) (ToolBinding, bool)
	Resolve       func(context.Context, string, string, string, string, string) (Route, error)
	Stream        func(context.Context, Route, Prompt, Callbacks) (Result, error)
	Notify        func(context.Context, string, string, string, bool)
	Secret        func(context.Context, AgentApproval, *AgentV2SecretSubmission, func() error) (map[string]any, error)
	ReviewOrder   func(context.Context, AgentApproval, json.RawMessage) error
	ExecuteOrder  func(context.Context, string, json.RawMessage) (any, error)
	RejectOrder   func(context.Context, string, json.RawMessage, string)
}
type ToolBinding struct {
	Spec    AgentToolSpec
	Preview func(context.Context, string, json.RawMessage) (Draft, error)
	Execute func(context.Context, string, json.RawMessage) (any, error)
}

const (
	agentV2MaxToolRounds = 8
)

type AgentStreamEvent struct {
	Type                 string             `json:"type"`
	ThreadID             string             `json:"threadId,omitempty"`
	MessageID            string             `json:"messageId,omitempty"`
	Provider             string             `json:"provider,omitempty"`
	Model                string             `json:"model,omitempty"`
	HandoffFromProvider  string             `json:"handoffFromProvider,omitempty"`
	HandoffFromModel     string             `json:"handoffFromModel,omitempty"`
	Delta                string             `json:"delta,omitempty"`
	ToolCall             *AgentToolCall     `json:"toolCall,omitempty"`
	Approval             *AgentApproval     `json:"approval,omitempty"`
	Message              *AgentV2Message    `json:"message,omitempty"`
	SideResult           *AgentV2SideResult `json:"sideResult,omitempty"`
	AwaitingApproval     bool               `json:"awaitingApproval,omitempty"`
	RecalledMemories     int                `json:"recalledMemories,omitempty"`
	RecalledMemoryTitles []string           `json:"recalledMemoryTitles,omitempty"`
	Error                string             `json:"error,omitempty"`
}

type AgentV2SideInput struct {
	Content       string `json:"content"`
	ConnectionRef string `json:"connectionRef,omitempty"`
	Model         string `json:"model,omitempty"`
}

type AgentV2SideResult struct {
	ThreadID     string `json:"threadId"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Content      string `json:"content"`
	Reasoning    string `json:"reasoning,omitempty"`
	InputTokens  int64  `json:"inputTokens,omitempty"`
	OutputTokens int64  `json:"outputTokens,omitempty"`
	CachedTokens int64  `json:"cachedTokens,omitempty"`
}

type agentV2TurnImagesCtxKey struct{}

func withAgentV2TurnImages(ctx context.Context, imgs []AgentV2ImageAttachment) context.Context {
	if len(imgs) == 0 {
		return ctx
	}
	return context.WithValue(ctx, agentV2TurnImagesCtxKey{}, imgs)
}

func agentV2TurnImagesFromCtx(ctx context.Context) []AgentV2ImageAttachment {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(agentV2TurnImagesCtxKey{}).([]AgentV2ImageAttachment)
	return v
}

type AgentV2PromptInput struct {
	Content       string                   `json:"content"`
	HiddenContext string                   `json:"hiddenContext,omitempty"`
	ConnectionRef string                   `json:"connectionRef,omitempty"`
	Model         string                   `json:"model,omitempty"`
	ToolsEnabled  *bool                    `json:"toolsEnabled,omitempty"`
	Images        []AgentV2ImageAttachment `json:"images,omitempty"`
}

type AgentV2RunResult struct {
	Thread           AgentThread       `json:"thread"`
	Messages         []AgentV2Message  `json:"messages"`
	PendingApprovals []AgentApproval   `json:"pendingApprovals"`
	AwaitingApproval bool              `json:"awaitingApproval"`
	LastMessage      *AgentV2Message   `json:"lastMessage,omitempty"`
	Detail           AgentThreadDetail `json:"detail"`
}

type AgentV2ApprovalResult struct {
	Approval         AgentApproval   `json:"approval"`
	ToolCall         AgentToolCall   `json:"toolCall"`
	AwaitingApproval bool            `json:"awaitingApproval"`
	ResumedMessage   *AgentV2Message `json:"resumedMessage,omitempty"`
}

func emitEvent(emit func(AgentStreamEvent), ev AgentStreamEvent) {
	if emit != nil {
		emit(ev)
	}
}

func (s *Turns) Run(ctx context.Context, threadID string, input AgentV2PromptInput, emit func(AgentStreamEvent)) (AgentV2RunResult, error) {
	content, detail, target, err := s.prepare(ctx, threadID, input.Content, input.ConnectionRef, input.Model)
	if err != nil {
		return AgentV2RunResult{}, err
	}
	return s.runResolved(ctx, detail, content, target, input, emit)
}

var ErrThreadUnavailable = errors.New("thread unavailable")

func (s *Turns) prepare(ctx context.Context, id, raw, ref, model string) (string, AgentThreadDetail, Route, error) {
	content, err := PromptContent(raw)
	if err == nil {
		err = s.History.ValidateRoute(ref, model)
	}
	if err != nil {
		return "", AgentThreadDetail{}, Route{}, err
	}
	d, err := s.History.GetThread(ctx, id)
	if err != nil {
		if !errors.Is(err, ErrThreadNotFound) && ctx.Err() == nil {
			err = ErrThreadUnavailable
		}
		return "", AgentThreadDetail{}, Route{}, err
	}
	r, err := s.Resolve(ctx, ref, d.Thread.ConnectionRef, model, d.Thread.Model, d.Thread.ProfileID)
	return content, d, r, err
}

func (s *Turns) runResolved(ctx context.Context, detail AgentThreadDetail, content string, target Route, input AgentV2PromptInput, emit func(AgentStreamEvent)) (AgentV2RunResult, error) {
	threadID := detail.Thread.ID
	turnImages, err := ValidateImages(input.Images)
	if err != nil {
		return AgentV2RunResult{}, err
	}
	if len(turnImages) > 0 {
		ctx = withAgentV2TurnImages(ctx, turnImages)
	}
	prevProvider, prevModel, switched := DetectModelSwitch(detail.Messages, target.Provider, target.Model)
	var handoffNote string
	if switched {
		handoffNote = ModelHandoffNote(detail, prevProvider, prevModel, target.Provider, target.Model)
	}

	// Bind an implicit first selection too. Later profile edits must not redirect thread history.
	var patch ThreadUpdateInput
	needPatch := false
	if (detail.Thread.Title == "" || detail.Thread.Title == "New chat") && len(detail.Messages) == 0 {
		title := SanitizeTitle(content, "New chat")
		patch.Title = &title
		needPatch = true
	}
	if target.Ref != "" && target.Ref != detail.Thread.ConnectionRef {
		patch.ConnectionRef = &target.Ref
		patch.Model = &target.Model
		needPatch = true
	} else if strings.TrimSpace(input.Model) != "" && target.Model != detail.Thread.Model {
		patch.Model = &target.Model
		needPatch = true
	}
	if needPatch {
		if _, err := s.History.UpdateThread(ctx, threadID, patch); err != nil {
			return AgentV2RunResult{}, err
		}
	}
	if _, err := s.History.AppendMessage(ctx, AgentV2Message{
		ThreadID: threadID,
		Role:     "user",
		Content:  content,
		Status:   "completed",
	}); err != nil {
		return AgentV2RunResult{}, err
	}

	toolsEnabled := true
	if input.ToolsEnabled != nil {
		toolsEnabled = *input.ToolsEnabled
	}
	hiddenCtx := SanitizeHiddenContext(input.HiddenContext)

	lastMsg, awaiting, err := s.loop(ctx, threadID, content, handoffNote, hiddenCtx, &AgentStreamEvent{Type: "run_started", ThreadID: threadID, Provider: target.Provider, Model: target.Model, HandoffFromProvider: prevProvider, HandoffFromModel: prevModel}, target, toolsEnabled, agentV2MaxToolRounds, emit)
	if err != nil {
		return AgentV2RunResult{}, err
	}

	finalDetail, err := s.History.GetThread(ctx, threadID)
	if err != nil {
		return AgentV2RunResult{}, err
	}
	return AgentV2RunResult{
		Thread:           finalDetail.Thread,
		Messages:         finalDetail.Messages,
		PendingApprovals: finalDetail.PendingApprovals,
		AwaitingApproval: awaiting,
		LastMessage:      lastMsg,
		Detail:           finalDetail,
	}, nil
}

// RunAgentV2SideQuestion answers an ephemeral side question against the current
// thread window without mutating `messages` or `threads.summary`.
func (s *Turns) SideQuestion(ctx context.Context, threadID string, input AgentV2SideInput, emit func(AgentStreamEvent)) (AgentV2SideResult, error) {
	content, detail, target, err := s.prepare(ctx, threadID, input.Content, input.ConnectionRef, input.Model)
	if err != nil {
		return AgentV2SideResult{}, err
	}
	prevProvider, prevModel, switched := DetectModelSwitch(detail.Messages, target.Provider, target.Model)
	summary, windowMsgs, err := s.History.ContextWindowForModel(ctx, detail, target.Model, false)
	if err != nil {
		return AgentV2SideResult{}, err
	}
	ephemeralMsgs := make([]AgentV2Message, len(windowMsgs), len(windowMsgs)+1)
	copy(ephemeralMsgs, windowMsgs)
	ephemeralMsgs = append(ephemeralMsgs, AgentV2Message{
		ThreadID: threadID,
		Role:     "user",
		Content:  content,
		Status:   "completed",
	})

	instructions, _ := s.History.Profiles.Instructions(ctx, detail.Thread.ProfileID, summary, content)
	if switched {
		handoff := ModelHandoffNote(detail, prevProvider, prevModel, target.Provider, target.Model)
		if handoff != "" {
			instructions += "\n\n" + WrapUntrustedContextBlock("workspace_context_data", handoff)
		}
	}
	instructions += "\n\nSide question mode: answer this ephemeral side question using the current thread context without running tools or modifying thread history."

	sideMsgID, err := auth.RandomToken()
	if err != nil {
		return AgentV2SideResult{}, err
	}

	emitEvent(emit, AgentStreamEvent{
		Type:                "run_started",
		ThreadID:            threadID,
		MessageID:           sideMsgID,
		Provider:            target.Provider,
		Model:               target.Model,
		HandoffFromProvider: prevProvider,
		HandoffFromModel:    prevModel,
	})

	turn, streamErr := s.Stream(ctx, target, Prompt{
		Instructions: instructions,
		Messages:     ephemeralMsgs,
		Tools:        nil,
	}, Callbacks{
		OnTextDelta: func(delta string) {
			emitEvent(emit, AgentStreamEvent{
				Type:      "text_delta",
				ThreadID:  threadID,
				MessageID: sideMsgID,
				Delta:     delta,
			})
		},
		OnThinkingDelta: func(delta string) {
			emitEvent(emit, AgentStreamEvent{
				Type:      "thinking_delta",
				ThreadID:  threadID,
				MessageID: sideMsgID,
				Delta:     delta,
			})
		},
	})
	if streamErr != nil {
		return AgentV2SideResult{}, streamErr
	}

	res := AgentV2SideResult{
		ThreadID:     threadID,
		Provider:     target.Provider,
		Model:        target.Model,
		Content:      turn.Text,
		Reasoning:    turn.Reasoning,
		InputTokens:  turn.InputTokens,
		OutputTokens: turn.OutputTokens,
		CachedTokens: turn.CachedTokens,
	}
	emitEvent(emit, AgentStreamEvent{
		Type:       "side_done",
		ThreadID:   threadID,
		MessageID:  sideMsgID,
		Provider:   target.Provider,
		Model:      target.Model,
		SideResult: &res,
	})
	return res, nil
}

func (s *Turns) currentTool(name string) (ToolBinding, bool) {
	e, ok := s.Lookup(name)
	return e, ok && e.valid(name, s.Specs())
}

func (e ToolBinding) valid(name string, specs []AgentToolSpec) bool {
	return e.Spec.Name == name && e.Execute != nil && (e.Spec.Tier != ToolTierAction || e.Preview != nil) && Granted(specs, e.Spec)
}

func (s *Turns) loop(ctx context.Context, threadID, latestQuery, handoffNote, hiddenCtx string, started *AgentStreamEvent, target Route, toolsEnabled bool, maxRounds int, emit func(AgentStreamEvent)) (*AgentV2Message, bool, error) {
	if maxRounds <= 0 {
		maxRounds = 1
	}
	var specs []AgentToolSpec
	if toolsEnabled {
		specs = slices.Clone(s.Specs())
	}

	var lastAssistant *AgentV2Message
	turnTainted := IsContextTainted(ctx)
	if ts, _ := s.History.GetThreadTaint(ctx, threadID); ts > 0 {
		turnTainted = true
	}
	var totalToolCalls int
	var totalDrafts int
	for round := 0; round < maxRounds; round++ {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		detail, err := s.History.GetThread(ctx, threadID)
		if err != nil {
			return nil, false, err
		}
		// Permanently force toolsEnabled=false on untrusted feed & MCP approval threads.
		if detail.Thread.SourceKind == "automation" || detail.Thread.SourceKind == "mcp" ||
			detail.Thread.Title == "Event Automation Feed" || detail.Thread.Title == "MCP Approvals" {
			toolsEnabled = false
			specs = nil
		}
		if round > 0 && len(specs) > 0 {
			live := s.Specs()
			specs = slices.DeleteFunc(specs, func(e AgentToolSpec) bool { return !Granted(live, e) })
		}
		if latestQuery == "" {
			for i := len(detail.Messages) - 1; i >= 0; i-- {
				if detail.Messages[i].Role == "user" {
					latestQuery = detail.Messages[i].Content
					break
				}
			}
		}

		summary, windowMsgs, err := s.History.ContextWindowForModel(ctx, detail, target.Model, true)
		if err != nil {
			return nil, false, err
		}
		instructions, titles := s.History.Profiles.Instructions(ctx, detail.Thread.ProfileID, summary, latestQuery)
		if round == 0 && started != nil {
			started.RecalledMemoryTitles = titles
			started.RecalledMemories = len(titles)
			emitEvent(emit, *started)
		}
		if round == 0 && strings.TrimSpace(handoffNote) != "" {
			instructions += "\n\n" + WrapUntrustedContextBlock("workspace_context_data", handoffNote)
		}
		if strings.TrimSpace(hiddenCtx) != "" {
			instructions += "\n\n" + WrapUntrustedContextBlock("active_chart_telemetry", hiddenCtx)
		}

		assistantMsgID, err := auth.RandomToken()
		if err != nil {
			return nil, false, err
		}

		preInsertedCLI := target.AuthMethod == "cli" && len(specs) > 0
		var preInsertedMsg AgentV2Message
		if preInsertedCLI {
			preInsertedMsg, err = s.History.AppendMessage(ctx, AgentV2Message{
				ID:       assistantMsgID,
				ThreadID: threadID,
				Role:     "assistant",
				Content:  "",
				Status:   "streaming",
				Model:    target.Model,
				Provider: target.Provider,
			})
			if err != nil {
				return nil, false, err
			}
		}

		var roundImages []AgentV2ImageAttachment
		if round == 0 {
			roundImages = agentV2TurnImagesFromCtx(ctx)
		}
		cliAwaitingApproval := false
		prompt := Prompt{
			Instructions:      instructions,
			Messages:          windowMsgs,
			Tools:             specs,
			ThreadID:          threadID,
			ProfileID:         detail.Thread.ProfileID,
			MessageID:         assistantMsgID,
			TurnTainted:       turnTainted,
			CurrentTurnImages: roundImages,
		}
		callbacks := Callbacks{
			OnTextDelta: func(delta string) {
				emitEvent(emit, AgentStreamEvent{
					Type:      "text_delta",
					ThreadID:  threadID,
					MessageID: assistantMsgID,
					Delta:     delta,
				})
			},
			OnThinkingDelta: func(delta string) {
				emitEvent(emit, AgentStreamEvent{
					Type:      "thinking_delta",
					ThreadID:  threadID,
					MessageID: assistantMsgID,
					Delta:     delta,
				})
			},
			OnToolCall: func(tc *AgentToolCall) {
				emitEvent(emit, AgentStreamEvent{
					Type:      "tool_call",
					ThreadID:  threadID,
					MessageID: assistantMsgID,
					ToolCall:  tc,
				})
			},
			OnToolResult: func(tc *AgentToolCall) {
				emitEvent(emit, AgentStreamEvent{
					Type:      "tool_result",
					ThreadID:  threadID,
					MessageID: assistantMsgID,
					ToolCall:  tc,
				})
			},
			OnApproval: func(ap *AgentApproval) {
				cliAwaitingApproval = true
				emitEvent(emit, AgentStreamEvent{
					Type:      "approval_required",
					ThreadID:  threadID,
					MessageID: assistantMsgID,
					Approval:  ap,
				})
			},
			OnTainted: func(_ string) {
				turnTainted = true
			},
		}
		turn, streamErr := s.Stream(ctx, target, prompt, callbacks)
		// Only an explicit pre-stream context rejection can retry. Narrow both
		// the schemas on the wire and the dispatch grant for the rest of the turn.
		if target.Provider == "local" && errors.Is(streamErr, ErrChatContextLimit) && len(specs) > 1 && ctx.Err() == nil {
			if spec, ok := focusedTool(latestQuery, specs); ok && Granted(s.Specs(), spec) {
				specs = []AgentToolSpec{spec}
				prompt.Tools = specs
				turn, streamErr = s.Stream(ctx, target, prompt, callbacks)
			}
		}
		if streamErr != nil {
			errCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if preInsertedCLI {
				preInsertedMsg.Content = turn.Text
				preInsertedMsg.Reasoning = turn.Reasoning
				preInsertedMsg.Status = "error"
				preInsertedMsg.ErrorText = streamErr.Error()
				preInsertedMsg.InputTokens = turn.InputTokens
				preInsertedMsg.OutputTokens = turn.OutputTokens
				preInsertedMsg.CachedTokens = turn.CachedTokens
				_ = s.History.UpdateMessage(errCtx, preInsertedMsg)
			} else {
				_, _ = s.History.AppendMessage(errCtx, AgentV2Message{
					ID:        assistantMsgID,
					ThreadID:  threadID,
					Role:      "assistant",
					Content:   turn.Text,
					Reasoning: turn.Reasoning,
					Status:    "error",
					Model:     target.Model,
					Provider:  target.Provider,
					ErrorText: streamErr.Error(),
				})
			}
			return nil, false, streamErr
		}

		finalStatus := "completed"
		if (turn.AwaitingApproval || cliAwaitingApproval) && len(turn.ToolCalls) == 0 {
			finalStatus = "awaiting_approval"
		}
		var assistantMsg AgentV2Message
		if preInsertedCLI {
			preInsertedMsg.Content = turn.Text
			preInsertedMsg.Reasoning = turn.Reasoning
			preInsertedMsg.Status = finalStatus
			preInsertedMsg.InputTokens = turn.InputTokens
			preInsertedMsg.OutputTokens = turn.OutputTokens
			preInsertedMsg.CachedTokens = turn.CachedTokens
			if err := s.History.UpdateMessage(ctx, preInsertedMsg); err != nil {
				return nil, false, err
			}
			assistantMsg = preInsertedMsg
		} else {
			assistantMsg, err = s.History.AppendMessage(ctx, AgentV2Message{
				ID:           assistantMsgID,
				ThreadID:     threadID,
				Role:         "assistant",
				Content:      turn.Text,
				Reasoning:    turn.Reasoning,
				Status:       finalStatus,
				Model:        target.Model,
				Provider:     target.Provider,
				InputTokens:  turn.InputTokens,
				OutputTokens: turn.OutputTokens,
				CachedTokens: turn.CachedTokens,
			})
			if err != nil {
				return nil, false, err
			}
		}
		if len(turn.CLIToolCalls) > 0 {
			assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, turn.CLIToolCalls...)
		}
		if len(turn.CLIApprovals) > 0 {
			assistantMsg.Approvals = append(assistantMsg.Approvals, turn.CLIApprovals...)
		}
		lastAssistant = &assistantMsg

		if finalStatus == "awaiting_approval" {
			emitEvent(emit, AgentStreamEvent{
				Type:             "message_done",
				ThreadID:         threadID,
				MessageID:        assistantMsg.ID,
				Message:          &assistantMsg,
				AwaitingApproval: true,
			})
			return &assistantMsg, true, nil
		}

		if len(turn.ToolCalls) == 0 {
			emitEvent(emit, AgentStreamEvent{
				Type:             "message_done",
				ThreadID:         threadID,
				MessageID:        assistantMsg.ID,
				Message:          &assistantMsg,
				AwaitingApproval: false,
			})
			return &assistantMsg, false, nil
		}

		awaitingApproval := false
		for idx, call := range turn.ToolCalls {
			if idx >= AgentV2MaxToolCallsPerRound || totalToolCalls >= AgentV2MaxToolCallsPerTurn {
				break
			}
			totalToolCalls++
			callID := strings.TrimSpace(call.CallID)
			if callID == "" {
				callID = fmt.Sprintf("call_%d_%d", round+1, idx+1)
			}
			argsJSON := strings.TrimSpace(call.ArgsJSON)
			if argsJSON == "" {
				argsJSON = "{}"
			}
			if !SafeArguments(argsJSON) {
				return nil, false, errors.New("unsafe tool arguments blocked")
			}
			entry, known := s.currentTool(call.Name)
			known = known && Granted(specs, entry.Spec)
			tier := ToolTierRead
			if known {
				tier = entry.Spec.Tier
			}

			tc, err := s.History.CreateToolCall(ctx, AgentToolCall{
				ThreadID:  threadID,
				MessageID: assistantMsg.ID,
				CallID:    callID,
				ToolName:  call.Name,
				Tier:      tier,
				ArgsJSON:  argsJSON,
				Status:    "pending",
			})
			if err != nil {
				return nil, false, err
			}

			failCall := func(status, reason string) error {
				tc.Status = "error"
				tc.ErrorText = reason
				tc.ResultJSON = EncodeToolResultJSON(map[string]any{"status": status, "error": reason})
				tc.CompletedAt = s.History.Now().Unix()
				if err := s.History.UpdateToolCall(ctx, tc); err != nil {
					return err
				}
				if _, err := s.History.AppendMessage(ctx, AgentV2Message{ThreadID: threadID, Role: "tool", Content: tc.ResultJSON, CallID: tc.CallID, ToolName: tc.ToolName, Status: "error"}); err != nil {
					return err
				}
				for _, kind := range []string{"tool_call", "tool_result"} {
					emitEvent(emit, AgentStreamEvent{Type: kind, ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
				}
				assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, tc)
				return nil
			}
			if !known {
				if err := failCall("error", fmt.Sprintf("unknown tool %q", call.Name)); err != nil {
					return nil, false, err
				}
				continue
			}

			if entry.Spec.Tier == ToolTierRead {
				if turnTainted && IsEgressToolBlockedWhenTainted(call.Name) {
					if err := failCall("blocked", fmt.Sprintf("tool %q blocked after untrusted external content entered this turn; ask the owner to start a fresh turn", call.Name)); err != nil {
						return nil, false, err
					}
					continue
				}
				tc.Status = "running"
				_ = s.History.UpdateToolCall(ctx, tc)
				emitEvent(emit, AgentStreamEvent{Type: "tool_call", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})

				toolCtx, toolCancel := context.WithTimeout(WithTaintState(ctx, turnTainted), AgentV2PerToolTimeout)
				res, execErr := entry.Execute(toolCtx, detail.Thread.ProfileID, json.RawMessage(argsJSON))
				if toolCtx.Err() != nil {
					execErr = toolCtx.Err()
				} else if !Granted(s.Specs(), entry.Spec) {
					execErr = errors.New("tool no longer available")
				}
				toolCancel()
				if IsUntrustedExternalTool(call.Name) {
					turnTainted = true
					s.History.MarkThreadTainted(ctx, threadID, "tool:"+call.Name)
				}
				if execErr != nil {
					tc.Status = "error"
					tc.ErrorText = SafeAIText(execErr.Error())
					tc.ResultJSON = EncodeToolResultJSON(map[string]any{"status": "error", "error": execErr.Error()})
				} else {
					tc.Status = "completed"
					tc.ResultJSON = EncodeToolResultJSON(res)
				}
				toolMsgContent := tc.ResultJSON
				if IsUntrustedExternalTool(call.Name) && tc.Status == "completed" {
					toolMsgContent = WrapUntrustedContextBlock("untrusted_tool_output", tc.ResultJSON)
				}
				tc.CompletedAt = s.History.Now().Unix()
				if err := s.History.UpdateToolCall(ctx, tc); err != nil {
					return nil, false, err
				}
				if _, err := s.History.AppendMessage(ctx, AgentV2Message{
					ThreadID: threadID,
					Role:     "tool",
					Content:  toolMsgContent,
					CallID:   tc.CallID,
					ToolName: tc.ToolName,
					Status:   tc.Status,
				}); err != nil {
					return nil, false, err
				}
				emitEvent(emit, AgentStreamEvent{Type: "tool_result", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
				assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, tc)
				continue
			}

			// Tier 2 action tool: validate & generate approval card without executing.
			if totalDrafts >= AgentV2MaxDraftsPerTurn {
				if err := failCall("error", fmt.Sprintf("maximum %d action approval proposals per turn reached", AgentV2MaxDraftsPerTurn)); err != nil {
					return nil, false, err
				}
				continue
			}
			draft, prevErr := entry.Preview(WithTaintState(ctx, turnTainted), detail.Thread.ProfileID, json.RawMessage(argsJSON))
			if !Granted(s.Specs(), entry.Spec) {
				prevErr = errors.New("tool no longer available")
			}
			if prevErr != nil {
				if err := failCall("error", prevErr.Error()); err != nil {
					return nil, false, err
				}
				continue
			}

			tc.Status = "awaiting_approval"
			if err := s.History.UpdateToolCall(ctx, tc); err != nil {
				return nil, false, err
			}
			ap, err := s.History.CreateApproval(ctx, AgentApproval{
				Tainted:     turnTainted,
				ThreadID:    threadID,
				MessageID:   assistantMsg.ID,
				ToolCallID:  tc.ID,
				ToolName:    tc.ToolName,
				Title:       draft.Title,
				Summary:     draft.Summary,
				PayloadJSON: draft.PayloadJSON,
				Status:      "pending",
			})
			if err != nil {
				return nil, false, err
			}
			totalDrafts++
			s.Notify(ctx, ap.ID, "Approval required: "+deliveryText(ap.Title), deliveryText(ap.Summary), AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, turnTainted))
			awaitingApproval = true
			emitEvent(emit, AgentStreamEvent{Type: "tool_call", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
			emitEvent(emit, AgentStreamEvent{Type: "approval_required", ThreadID: threadID, MessageID: assistantMsg.ID, Approval: &ap})
			assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, tc)
			assistantMsg.Approvals = append(assistantMsg.Approvals, ap)
		}

		if awaitingApproval {
			assistantMsg.Status = "awaiting_approval"
			if err := s.History.UpdateMessage(ctx, assistantMsg); err != nil {
				return nil, false, err
			}
			emitEvent(emit, AgentStreamEvent{
				Type:             "message_done",
				ThreadID:         threadID,
				MessageID:        assistantMsg.ID,
				Message:          &assistantMsg,
				AwaitingApproval: true,
			})
			return &assistantMsg, true, nil
		}
	}

	if lastAssistant != nil {
		emitEvent(emit, AgentStreamEvent{
			Type:             "message_done",
			ThreadID:         threadID,
			MessageID:        lastAssistant.ID,
			Message:          lastAssistant,
			AwaitingApproval: false,
		})
	}
	return lastAssistant, false, nil
}

func (s *Turns) ResolveApproval(ctx context.Context, approvalID, decision, note string, secret *AgentV2SecretSubmission, resume bool, emit func(AgentStreamEvent)) (AgentV2ApprovalResult, error) {
	return s.resolveApproval(ctx, approvalID, decision, note, secret, resume, emit, false)
}

// ResolveTelegramApproval checks the current approval at dispatch, even if
// the user clicked a button rendered before a thread became tainted.
func (s *Turns) ResolveTelegramApproval(ctx context.Context, id, decision, note string) (status, tool string, err error) {
	res, err := s.resolveApproval(ctx, id, decision, note, nil, false, nil, true)
	return res.Approval.Status, res.Approval.ToolName, err
}

var ErrApprovalUnavailable = errors.New("approval lookup failed")

func (s *Turns) resolveApproval(ctx context.Context, approvalID, decision, note string, secret *AgentV2SecretSubmission, resume bool, emit func(AgentStreamEvent), telegram bool) (AgentV2ApprovalResult, error) {
	var newStatus string
	switch decision {
	case "approve":
		newStatus = "approved"
	case "reject":
		newStatus = "rejected"
	default:
		return AgentV2ApprovalResult{}, errors.New("decision must be approve or reject")
	}

	ap, err := s.History.GetApproval(ctx, approvalID)
	if err != nil && !errors.Is(err, ErrApprovalNotFound) {
		return AgentV2ApprovalResult{}, ErrApprovalUnavailable
	}
	if err != nil {
		return AgentV2ApprovalResult{}, err
	}
	if telegram {
		if ap.ToolName == "request_secret" {
			return AgentV2ApprovalResult{}, errors.New("request_secret approvals cannot be submitted over Telegram; enter secrets only in local Fased UI")
		}
		if decision == "approve" && !AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, ap.Tainted) {
			return AgentV2ApprovalResult{}, errors.New("high-risk or tainted approvals cannot be approved over Telegram; review and confirm inside Fased UI")
		}
	}
	if ap.Status != "pending" {
		return AgentV2ApprovalResult{}, s.History.Conflict
	}
	tc, thread, err := s.History.ApprovalContext(ctx, ap)
	if err != nil {
		return AgentV2ApprovalResult{}, err
	}

	hasSecret := secret != nil && (strings.TrimSpace(secret.Value) != "" || strings.TrimSpace(secret.Passphrase) != "")
	if ap.ToolName != "request_secret" && hasSecret {
		return AgentV2ApprovalResult{}, errors.New("secret input only allowed for request_secret approvals")
	}

	claim := func() error {
		decided, err := s.History.DecideApproval(ctx, approvalID, newStatus, note)
		if err == nil {
			ap = decided
		}
		return err
	}
	var saveErr error
	if ap.ToolName == "workflow_trade_order" && tc.ToolName == ap.ToolName && tc.ArgsJSON == workflowBinding(ap.PayloadJSON) {
		tc.ArgsJSON = ap.PayloadJSON
	}
	if newStatus == "approved" {
		if ap.ToolName == "draft_trade_order" {
			age := s.History.Now().Unix() - ap.CreatedAt
			if age < 0 || age >= 300 {
				return AgentV2ApprovalResult{}, errors.New("Paper review expired, request fresh approval")
			}
		}
		// A retired or mismatched tool cannot consume a saved approval. Owners may still reject it.
		if tc.ToolName != ap.ToolName {
			return AgentV2ApprovalResult{}, s.History.Conflict
		}
		args := tc.ArgsJSON
		if ap.ToolName != "workflow_trade_order" {
			entry, ok := s.currentTool(ap.ToolName)
			if !ok || entry.Spec.Tier != ToolTierAction || tc.Tier != ToolTierAction {
				return AgentV2ApprovalResult{}, errors.New("tool no longer available")
			}
			switch ap.ToolName {
			case "draft_lab_script", "edit_workflow_graph", "draft_task", "draft_task_control", "draft_event_trigger", "draft_live_trade_order", "draft_trade_order", "draft_hub_install":
				draft, err := entry.Preview(ctx, thread.ProfileID, json.RawMessage(tc.ArgsJSON))
				if err != nil || draft.PayloadJSON != ap.PayloadJSON {
					return AgentV2ApprovalResult{}, errors.New("review changed, request fresh approval")
				}
				args = ap.PayloadJSON
			}
		}
		var res any
		var execErr error
		if ap.ToolName == "request_secret" {
			if secret == nil || strings.TrimSpace(secret.Value) == "" {
				return AgentV2ApprovalResult{}, errors.New("enter a secret value before saving")
			}
			if secret.containsInput(note) || secret.containsInput(secret.Name) {
				return AgentV2ApprovalResult{}, errors.New("do not include secrets in approval notes or connection names")
			}
			// Validate the provider input first, then claim the decision before
			// the first durable write. Never replay an uncertain vault save.
			res, execErr = s.Secret(ctx, ap, secret, claim)
			if execErr != nil {
				if ap.Status == "pending" {
					return AgentV2ApprovalResult{}, execErr
				}
				saveErr = errors.New("Could not confirm the connection. Check Settings before requesting another approval.")
				execErr = saveErr
			}
		} else {
			tainted := ap.Tainted || s.History.IsApprovalTainted(ctx, ap.ID)
			execCtx := WithAgentThreadID(WithTaintState(ctx, tainted), thread.ID)
			if ap.ToolName == "workflow_trade_order" {
				if err := s.ReviewOrder(execCtx, ap, json.RawMessage(tc.ArgsJSON)); err != nil {
					return AgentV2ApprovalResult{}, err
				}
			}
			if err := claim(); err != nil {
				return AgentV2ApprovalResult{}, err
			}
			if ap.ToolName == "workflow_trade_order" {
				res, execErr = s.ExecuteOrder(execCtx, ap.ID, json.RawMessage(tc.ArgsJSON))
			} else if entry, ok := s.currentTool(ap.ToolName); !ok || entry.Spec.Tier != ToolTierAction {
				execErr = errors.New("tool no longer registered")
			} else {
				res, execErr = entry.Execute(execCtx, thread.ProfileID, json.RawMessage(args))
			}
		}
		if execErr != nil {
			tc.Status = "error"
			tc.ErrorText = SafeAIText(execErr.Error())
			tc.ResultJSON = EncodeToolResultJSON(map[string]any{"status": "error", "error": tc.ErrorText})
		} else {
			tc.Status = "completed"
			tc.ResultJSON = EncodeToolResultJSON(res)
		}
	} else {
		if err := claim(); err != nil {
			return AgentV2ApprovalResult{}, err
		}
		if ap.ToolName == "workflow_trade_order" {
			s.RejectOrder(ctx, ap.ID, json.RawMessage(tc.ArgsJSON), note)
		}
		reason := strings.TrimSpace(note)
		if reason == "" {
			reason = "Rejected by owner"
		}
		tc.Status = "rejected"
		tc.ErrorText = reason
		tc.ResultJSON = EncodeToolResultJSON(map[string]any{
			"status": "rejected",
			"reason": reason,
		})
	}
	tc.CompletedAt = s.History.Now().Unix()
	if err := s.History.UpdateToolCall(ctx, tc); err != nil {
		return AgentV2ApprovalResult{}, err
	}
	if _, err := s.History.AppendMessage(ctx, AgentV2Message{
		ThreadID: thread.ID,
		Role:     "tool",
		Content:  tc.ResultJSON,
		CallID:   tc.CallID,
		ToolName: tc.ToolName,
		Status:   tc.Status,
	}); err != nil {
		return AgentV2ApprovalResult{}, err
	}

	emitEvent(emit, AgentStreamEvent{
		Type:      "tool_result",
		ThreadID:  thread.ID,
		MessageID: ap.MessageID,
		ToolCall:  &tc,
		Approval:  &ap,
	})

	pendingRem, err := s.History.PendingApprovalsCountForMessage(ctx, ap.MessageID)
	if err != nil {
		return AgentV2ApprovalResult{}, err
	}
	if pendingRem == 0 {
		if err := s.History.CompleteMessage(ctx, ap.MessageID); err != nil {
			return AgentV2ApprovalResult{}, err
		}
	}

	result := AgentV2ApprovalResult{
		Approval:         ap,
		ToolCall:         tc,
		AwaitingApproval: pendingRem > 0,
	}

	if saveErr != nil {
		return result, saveErr
	}
	if resume && pendingRem == 0 && ap.ToolName != "workflow_trade_order" {
		target, err := s.Resolve(ctx, "", thread.ConnectionRef, "", thread.Model, thread.ProfileID)
		if err != nil {
			if emit == nil {
				return result, err
			}
			emitEvent(emit, AgentStreamEvent{
				Type:      "error",
				ThreadID:  thread.ID,
				MessageID: ap.MessageID,
				Error:     err.Error(),
			})
			return result, nil
		}
		msg, awaiting, loopErr := s.loop(ctx, thread.ID, "", "", "", nil, target, true, agentV2MaxToolRounds-2, emit)
		if loopErr != nil {
			if emit == nil {
				return result, loopErr
			}
			emitEvent(emit, AgentStreamEvent{
				Type:      "error",
				ThreadID:  thread.ID,
				MessageID: ap.MessageID,
				Error:     loopErr.Error(),
			})
			return result, nil
		}
		result.ResumedMessage = msg
		result.AwaitingApproval = awaiting
	}

	return result, nil
}

// RunTrigger never offers tools. Record an offline event once even without a route.
func (s *Turns) RunTrigger(ctx context.Context, id, prompt string, untrusted bool) error {
	target, err := s.History.SourceThread(ctx, "", "automation", id, "Event Automation Feed")
	if err != nil {
		return err
	}
	if untrusted {
		prompt = WrapUntrustedContextBlock("untrusted_trigger_event", prompt)
	}
	turnCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	content, err := PromptContent(prompt)
	if err != nil {
		return err
	}
	if _, err = s.History.AppendMessage(ctx, AgentV2Message{ThreadID: target.ID, Role: "user", Content: content, Status: "completed"}); err != nil {
		return err
	}
	// Send this event alone. Never inherit a conversation, its tools or its Chat login.
	var reply string
	if s.TriggerPrompt != nil {
		reply, err = s.TriggerPrompt(turnCtx, content)
	}
	status := "completed"
	if err != nil || strings.TrimSpace(reply) == "" || UnsafeAIText(reply) {
		if err == nil {
			err = errors.New("background response unavailable")
		}
		status = "error"
		reply = "Event saved. Background analysis unavailable. Check the Fast model and permissions."
	}
	_, saveErr := s.History.AppendMessage(ctx, AgentV2Message{ThreadID: target.ID, Role: "assistant", Content: reply, Status: status})
	return errors.Join(err, saveErr)
}
