package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/providers"
)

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

func validateAgentV2Images(raw []AgentV2ImageAttachment) ([]AgentV2ImageAttachment, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > 2 {
		return nil, errors.New("at most 2 chart images may be attached per turn")
	}
	const maxImageBytes = 1572864 // 1.5 MiB decoded
	out := make([]AgentV2ImageAttachment, 0, len(raw))
	for _, img := range raw {
		mimeType := strings.ToLower(strings.TrimSpace(img.MediaType))
		data := strings.TrimSpace(img.Data)
		if strings.HasPrefix(data, "data:") {
			if semi := strings.Index(data, ";base64,"); semi > 5 {
				if mimeType == "" {
					mimeType = strings.ToLower(strings.TrimSpace(data[5:semi]))
				}
				data = strings.TrimSpace(data[semi+len(";base64,"):])
			}
		}
		switch mimeType {
		case "image/png", "image/jpeg", "image/webp":
		default:
			return nil, fmt.Errorf("unsupported image mediaType %q (allowed: image/png, image/jpeg, image/webp)", img.MediaType)
		}
		if data == "" {
			return nil, errors.New("image data cannot be empty")
		}
		decoded, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, errors.New("image data must be valid base64")
		}
		if len(decoded) == 0 || len(decoded) > maxImageBytes {
			return nil, errors.New("image size must be between 1 byte and 1.5 MiB")
		}
		out = append(out, AgentV2ImageAttachment{
			MediaType: mimeType,
			Data:      base64.StdEncoding.EncodeToString(decoded),
			Label:     strings.TrimSpace(img.Label),
		})
	}
	return out, nil
}

type AgentV2PromptInput struct {
	Content       string                   `json:"content"`
	HiddenContext string                   `json:"hiddenContext,omitempty"`
	ConnectionRef string                   `json:"connectionRef,omitempty"`
	Model         string                   `json:"model,omitempty"`
	ToolsEnabled  *bool                    `json:"toolsEnabled,omitempty"`
	Images        []AgentV2ImageAttachment `json:"images,omitempty"`
}

const agentV2MaxHiddenContextBytes = 12 * 1024

func sanitizeAgentV2HiddenContext(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), agentV2MaxHiddenContextBytes))
	for _, r := range trimmed {
		if r == 0 || (r < 0x20 && r != '\n' && r != '\t') {
			continue
		}
		if b.Len()+len(string(r)) > agentV2MaxHiddenContextBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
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

func (s *Store) RunAgentV2Turn(ctx context.Context, threadID string, input AgentV2PromptInput, emit func(AgentStreamEvent)) (AgentV2RunResult, error) {
	content, err := agents.PromptContent(input.Content)
	if err != nil {
		return AgentV2RunResult{}, err
	}
	if err := providers.ValidateChatRoute(input.ConnectionRef, input.Model); err != nil {
		return AgentV2RunResult{}, err
	}
	turnImages, err := validateAgentV2Images(input.Images)
	if err != nil {
		return AgentV2RunResult{}, err
	}
	if len(turnImages) > 0 {
		ctx = withAgentV2TurnImages(ctx, turnImages)
	}
	detail, err := s.GetThread(ctx, threadID)
	if err != nil {
		return AgentV2RunResult{}, err
	}

	target, err := providers.Resolve(ctx, s.AI, input.ConnectionRef, detail.Thread.ConnectionRef, input.Model, detail.Thread.Model, detail.Thread.ProfileID)
	if err != nil {
		return AgentV2RunResult{}, err
	}

	prevProvider, prevModel, switched := agents.DetectModelSwitch(detail.Messages, target.Provider, target.Model)
	var handoffNote string
	if switched {
		handoffNote = agents.ModelHandoffNote(detail, prevProvider, prevModel, target.Provider, target.Model)
	}

	// Update thread title on first message or update sticky provider/model preferences when explicitly supplied.
	var patch ThreadUpdateInput
	needPatch := false
	if (detail.Thread.Title == "" || detail.Thread.Title == "New chat") && len(detail.Messages) == 0 {
		title := agents.SanitizeTitle(content, "New chat")
		patch.Title = &title
		needPatch = true
	}
	if strings.TrimSpace(input.ConnectionRef) != "" && target.Ref != "" && target.Ref != detail.Thread.ConnectionRef {
		patch.ConnectionRef = &target.Ref
		patch.Model = &target.Model
		needPatch = true
	} else if strings.TrimSpace(input.Model) != "" && target.Model != detail.Thread.Model {
		patch.Model = &target.Model
		needPatch = true
	}
	if needPatch {
		if _, err := s.UpdateThread(ctx, threadID, patch); err != nil {
			return AgentV2RunResult{}, err
		}
	}
	if _, err := s.AppendMessage(ctx, AgentV2Message{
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
	hiddenCtx := sanitizeAgentV2HiddenContext(input.HiddenContext)

	lastMsg, awaiting, err := s.runAgentV2Loop(ctx, threadID, content, handoffNote, hiddenCtx, &AgentStreamEvent{Type: "run_started", ThreadID: threadID, Provider: target.Provider, Model: target.Model, HandoffFromProvider: prevProvider, HandoffFromModel: prevModel}, target, toolsEnabled, agentV2MaxToolRounds, emit)
	if err != nil {
		return AgentV2RunResult{}, err
	}

	finalDetail, err := s.GetThread(ctx, threadID)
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
func (s *Store) RunAgentV2SideQuestion(ctx context.Context, threadID string, input AgentV2SideInput, emit func(AgentStreamEvent)) (AgentV2SideResult, error) {
	content, err := agents.PromptContent(input.Content)
	if err != nil {
		return AgentV2SideResult{}, err
	}
	if err := providers.ValidateChatRoute(input.ConnectionRef, input.Model); err != nil {
		return AgentV2SideResult{}, err
	}
	detail, err := s.GetThread(ctx, threadID)
	if err != nil {
		return AgentV2SideResult{}, err
	}
	target, err := providers.Resolve(ctx, s.AI, input.ConnectionRef, detail.Thread.ConnectionRef, input.Model, detail.Thread.Model, detail.Thread.ProfileID)
	if err != nil {
		return AgentV2SideResult{}, err
	}

	prevProvider, prevModel, switched := agents.DetectModelSwitch(detail.Messages, target.Provider, target.Model)
	summary, windowMsgs, err := s.contextWindowForModel(ctx, detail, target.Model, false)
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

	instructions, _ := s.Profiles.Instructions(ctx, detail.Thread.ProfileID, summary, content)
	if switched {
		handoff := agents.ModelHandoffNote(detail, prevProvider, prevModel, target.Provider, target.Model)
		if handoff != "" {
			instructions += "\n\n" + agents.WrapUntrustedContextBlock("workspace_context_data", handoff)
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

	turn, streamErr := providers.Stream(ctx, s.AI, target, agents.Prompt{
		Instructions: instructions,
		Messages:     ephemeralMsgs,
		Tools:        nil,
	}, agents.Callbacks{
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

func (s *Store) runAgentV2Loop(ctx context.Context, threadID, latestQuery, handoffNote, hiddenCtx string, started *AgentStreamEvent, target providers.Route, toolsEnabled bool, maxRounds int, emit func(AgentStreamEvent)) (*AgentV2Message, bool, error) {
	if maxRounds <= 0 {
		maxRounds = 1
	}
	var specs []AgentToolSpec
	if toolsEnabled {
		specs = agentV2ToolSpecs()
	}

	var lastAssistant *AgentV2Message
	turnTainted := agents.IsContextTainted(ctx)
	if ts, _ := s.GetThreadTaint(ctx, threadID); ts > 0 {
		turnTainted = true
	}
	var totalToolCalls int
	var totalDrafts int
	for round := 0; round < maxRounds; round++ {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		detail, err := s.GetThread(ctx, threadID)
		if err != nil {
			return nil, false, err
		}
		// Permanently force toolsEnabled=false on untrusted feed & MCP approval threads.
		if detail.Thread.SourceKind == "automation" || detail.Thread.SourceKind == "mcp" ||
			detail.Thread.Title == "Event Automation Feed" || detail.Thread.Title == "MCP Approvals" {
			toolsEnabled = false
			specs = nil
		}
		if latestQuery == "" {
			for i := len(detail.Messages) - 1; i >= 0; i-- {
				if detail.Messages[i].Role == "user" {
					latestQuery = detail.Messages[i].Content
					break
				}
			}
		}

		summary, windowMsgs, err := s.contextWindowForModel(ctx, detail, target.Model, true)
		if err != nil {
			return nil, false, err
		}
		instructions, titles := s.Profiles.Instructions(ctx, detail.Thread.ProfileID, summary, latestQuery)
		if round == 0 && started != nil {
			started.RecalledMemoryTitles = titles
			started.RecalledMemories = len(titles)
			emitEvent(emit, *started)
		}
		if round == 0 && strings.TrimSpace(handoffNote) != "" {
			instructions += "\n\n" + agents.WrapUntrustedContextBlock("workspace_context_data", handoffNote)
		}
		if strings.TrimSpace(hiddenCtx) != "" {
			instructions += "\n\n" + agents.WrapUntrustedContextBlock("active_chart_telemetry", hiddenCtx)
		}

		assistantMsgID, err := auth.RandomToken()
		if err != nil {
			return nil, false, err
		}

		preInsertedCLI := target.AuthMethod == "cli" && len(specs) > 0
		var preInsertedMsg AgentV2Message
		if preInsertedCLI {
			preInsertedMsg, err = s.AppendMessage(ctx, AgentV2Message{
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
		turn, streamErr := providers.Stream(ctx, s.AI, target, agents.Prompt{
			Instructions:      instructions,
			Messages:          windowMsgs,
			Tools:             specs,
			ThreadID:          threadID,
			ProfileID:         detail.Thread.ProfileID,
			MessageID:         assistantMsgID,
			TurnTainted:       turnTainted,
			CurrentTurnImages: roundImages,
		}, agents.Callbacks{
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
		})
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
				_ = s.UpdateMessage(errCtx, preInsertedMsg)
			} else {
				_, _ = s.AppendMessage(errCtx, AgentV2Message{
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
			if err := s.UpdateMessage(ctx, preInsertedMsg); err != nil {
				return nil, false, err
			}
			assistantMsg = preInsertedMsg
		} else {
			assistantMsg, err = s.AppendMessage(ctx, AgentV2Message{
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
			if idx >= agents.AgentV2MaxToolCallsPerRound || totalToolCalls >= agents.AgentV2MaxToolCallsPerTurn {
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
			entry, known := lookupAgentV2Tool(call.Name)
			known = known && agents.Granted(specs, entry.spec)
			tier := agents.ToolTierRead
			if known {
				tier = entry.spec.Tier
			}

			tc, err := s.CreateToolCall(ctx, AgentToolCall{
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

			if !known {
				tc.Status = "error"
				tc.ErrorText = fmt.Sprintf("unknown tool %q", call.Name)
				tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{"status": "error", "error": tc.ErrorText})
				tc.CompletedAt = s.now().Unix()
				_ = s.UpdateToolCall(ctx, tc)
				_, _ = s.AppendMessage(ctx, AgentV2Message{
					ThreadID: threadID,
					Role:     "tool",
					Content:  tc.ResultJSON,
					CallID:   tc.CallID,
					ToolName: tc.ToolName,
					Status:   "error",
				})
				emitEvent(emit, AgentStreamEvent{Type: "tool_call", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
				emitEvent(emit, AgentStreamEvent{Type: "tool_result", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
				assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, tc)
				continue
			}

			if entry.spec.Tier == agents.ToolTierRead {
				if turnTainted && agents.IsEgressToolBlockedWhenTainted(call.Name) {
					tc.Status = "error"
					tc.ErrorText = fmt.Sprintf("tool %q blocked after untrusted external content entered this turn; ask the owner to start a fresh turn", call.Name)
					tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{"status": "blocked", "error": tc.ErrorText})
					tc.CompletedAt = s.now().Unix()
					_ = s.UpdateToolCall(ctx, tc)
					_, _ = s.AppendMessage(ctx, AgentV2Message{
						ThreadID: threadID,
						Role:     "tool",
						Content:  tc.ResultJSON,
						CallID:   tc.CallID,
						ToolName: tc.ToolName,
						Status:   "error",
					})
					emitEvent(emit, AgentStreamEvent{Type: "tool_call", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
					emitEvent(emit, AgentStreamEvent{Type: "tool_result", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
					assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, tc)
					continue
				}
				tc.Status = "running"
				_ = s.UpdateToolCall(ctx, tc)
				emitEvent(emit, AgentStreamEvent{Type: "tool_call", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})

				toolCtx, toolCancel := context.WithTimeout(agents.WithTaintState(ctx, turnTainted), agents.AgentV2PerToolTimeout)
				res, execErr := entry.execute(toolCtx, s, detail.Thread.ProfileID, json.RawMessage(argsJSON))
				toolCancel()
				if agents.IsUntrustedExternalTool(call.Name) {
					turnTainted = true
					s.MarkThreadTainted(ctx, threadID, "tool:"+call.Name)
				}
				if execErr != nil {
					tc.Status = "error"
					tc.ErrorText = execErr.Error()
					tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{"status": "error", "error": execErr.Error()})
				} else {
					tc.Status = "completed"
					tc.ResultJSON = agents.EncodeToolResultJSON(res)
				}
				toolMsgContent := tc.ResultJSON
				if agents.IsUntrustedExternalTool(call.Name) && tc.Status == "completed" {
					toolMsgContent = agents.WrapUntrustedContextBlock("untrusted_tool_output", tc.ResultJSON)
				}
				tc.CompletedAt = s.now().Unix()
				if err := s.UpdateToolCall(ctx, tc); err != nil {
					return nil, false, err
				}
				if _, err := s.AppendMessage(ctx, AgentV2Message{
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
			if totalDrafts >= agents.AgentV2MaxDraftsPerTurn {
				tc.Status = "error"
				tc.ErrorText = fmt.Sprintf("maximum %d action approval proposals per turn reached", agents.AgentV2MaxDraftsPerTurn)
				tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{"status": "error", "error": tc.ErrorText})
				tc.CompletedAt = s.now().Unix()
				_ = s.UpdateToolCall(ctx, tc)
				_, _ = s.AppendMessage(ctx, AgentV2Message{
					ThreadID: threadID,
					Role:     "tool",
					Content:  tc.ResultJSON,
					CallID:   tc.CallID,
					ToolName: tc.ToolName,
					Status:   "error",
				})
				emitEvent(emit, AgentStreamEvent{Type: "tool_call", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
				emitEvent(emit, AgentStreamEvent{Type: "tool_result", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
				assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, tc)
				continue
			}
			draft, prevErr := entry.preview(ctx, s, detail.Thread.ProfileID, json.RawMessage(argsJSON))
			if prevErr != nil {
				tc.Status = "error"
				tc.ErrorText = prevErr.Error()
				tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{"status": "error", "error": prevErr.Error()})
				tc.CompletedAt = s.now().Unix()
				_ = s.UpdateToolCall(ctx, tc)
				_, _ = s.AppendMessage(ctx, AgentV2Message{
					ThreadID: threadID,
					Role:     "tool",
					Content:  tc.ResultJSON,
					CallID:   tc.CallID,
					ToolName: tc.ToolName,
					Status:   "error",
				})
				emitEvent(emit, AgentStreamEvent{Type: "tool_call", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
				emitEvent(emit, AgentStreamEvent{Type: "tool_result", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
				assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, tc)
				continue
			}

			tc.Status = "awaiting_approval"
			if err := s.UpdateToolCall(ctx, tc); err != nil {
				return nil, false, err
			}
			ap, err := s.CreateApproval(ctx, AgentApproval{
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
			s.notifyApprovalRequired(ctx, ap.ID, "Approval required: "+ap.Title, ap.Summary, agents.AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, turnTainted))
			awaitingApproval = true
			emitEvent(emit, AgentStreamEvent{Type: "tool_call", ThreadID: threadID, MessageID: assistantMsg.ID, ToolCall: &tc})
			emitEvent(emit, AgentStreamEvent{Type: "approval_required", ThreadID: threadID, MessageID: assistantMsg.ID, Approval: &ap})
			assistantMsg.ToolCalls = append(assistantMsg.ToolCalls, tc)
			assistantMsg.Approvals = append(assistantMsg.Approvals, ap)
		}

		if awaitingApproval {
			assistantMsg.Status = "awaiting_approval"
			if err := s.UpdateMessage(ctx, assistantMsg); err != nil {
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

func (s *Store) ResolveAgentV2ApprovalWithSecret(ctx context.Context, approvalID, decision, note string, secret *AgentV2SecretSubmission, resume bool, emit func(AgentStreamEvent)) (AgentV2ApprovalResult, error) {
	var newStatus string
	switch decision {
	case "approve":
		newStatus = "approved"
	case "reject":
		newStatus = "rejected"
	default:
		return AgentV2ApprovalResult{}, errors.New("decision must be approve or reject")
	}

	ap, err := s.GetApproval(ctx, approvalID)
	if err != nil {
		return AgentV2ApprovalResult{}, err
	}
	if ap.Status != "pending" {
		return AgentV2ApprovalResult{}, ErrConflict
	}
	v2, err := s.ensureAgentV2(ctx)
	if err != nil {
		return AgentV2ApprovalResult{}, err
	}
	tc, err := s.getToolCall(ctx, v2, ap.ToolCallID)
	if err != nil {
		return AgentV2ApprovalResult{}, err
	}
	thread, err := s.getThreadRow(ctx, v2, ap.ThreadID)
	if err != nil {
		return AgentV2ApprovalResult{}, err
	}

	hasSecret := secret != nil && (strings.TrimSpace(secret.Value) != "" || strings.TrimSpace(secret.Passphrase) != "")
	if ap.ToolName != "request_secret" && hasSecret {
		return AgentV2ApprovalResult{}, errors.New("secret input only allowed for request_secret approvals")
	}

	if newStatus == "approved" {
		// A retired or mismatched tool cannot consume a saved approval. Owners may still reject it.
		if tc.ToolName != ap.ToolName {
			return AgentV2ApprovalResult{}, ErrConflict
		}
		if ap.ToolName != "workflow_trade_order" {
			entry, ok := lookupAgentV2Tool(ap.ToolName)
			if !ok || entry.spec.Tier != agents.ToolTierAction || tc.Tier != agents.ToolTierAction || entry.preview == nil || entry.execute == nil {
				return AgentV2ApprovalResult{}, errors.New("tool no longer available")
			}
			switch ap.ToolName {
			case "draft_task_control", "draft_live_trade_order", "draft_trade_order":
				draft, err := entry.preview(ctx, s, thread.ProfileID, json.RawMessage(tc.ArgsJSON))
				if err != nil || draft.PayloadJSON != ap.PayloadJSON {
					return AgentV2ApprovalResult{}, errors.New("review changed, request fresh approval")
				}
			}
		}
		if ap.ToolName == "request_secret" {
			if secret == nil || strings.TrimSpace(secret.Value) == "" {
				return AgentV2ApprovalResult{}, errors.New("enter a secret value before saving")
			}
			if strings.TrimSpace(note) != "" && strings.Contains(note, strings.TrimSpace(secret.Value)) {
				return AgentV2ApprovalResult{}, errors.New("do not include secrets in approval notes")
			}
			res, execErr := executeRequestSecretWithInput(ctx, s, ap, secret)
			if execErr != nil {
				return AgentV2ApprovalResult{}, execErr
			}
			ap, err = s.DecideApproval(ctx, approvalID, newStatus, note)
			if err != nil {
				return AgentV2ApprovalResult{}, err
			}
			tc.Status = "completed"
			tc.ResultJSON = agents.EncodeToolResultJSON(res)
		} else if ap.ToolName == "workflow_trade_order" {
			apTainted := ap.Tainted || s.IsApprovalTainted(ctx, ap.ID)
			execCtx := agents.WithAgentThreadID(agents.WithTaintState(ctx, apTainted), thread.ID)
			if _, _, err = s.workflows().ReviewOrder(execCtx, workflowApproval(ap), json.RawMessage(tc.ArgsJSON)); err != nil {
				return AgentV2ApprovalResult{}, err
			}
			// DecideApproval atomically claims only pending requests. Never execute on a lost race.
			ap, err = s.DecideApproval(ctx, approvalID, newStatus, note)
			if err != nil {
				return AgentV2ApprovalResult{}, err
			}
			res, execErr := s.workflows().ExecuteApproval(execCtx, ap.ID, json.RawMessage(tc.ArgsJSON))
			if execErr != nil {
				tc.Status = "error"
				tc.ErrorText = execErr.Error()
				tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{"status": "error", "error": execErr.Error()})
			} else {
				tc.Status = "completed"
				tc.ResultJSON = agents.EncodeToolResultJSON(res)
			}
		} else {
			apTainted := ap.Tainted || s.IsApprovalTainted(ctx, ap.ID)
			ap, err = s.DecideApproval(ctx, approvalID, newStatus, note)
			if err != nil {
				return AgentV2ApprovalResult{}, err
			}
			entry, ok := lookupAgentV2Tool(ap.ToolName)
			if !ok {
				tc.Status = "error"
				tc.ErrorText = "tool no longer registered"
				tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{"status": "error", "error": tc.ErrorText})
			} else {
				execCtx := agents.WithAgentThreadID(agents.WithTaintState(ctx, apTainted), thread.ID)
				args := tc.ArgsJSON
				if ap.ToolName == "draft_task_control" {
					args = ap.PayloadJSON
				}
				res, execErr := entry.execute(execCtx, s, thread.ProfileID, json.RawMessage(args))
				if execErr != nil {
					tc.Status = "error"
					tc.ErrorText = execErr.Error()
					tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{"status": "error", "error": execErr.Error()})
				} else {
					tc.Status = "completed"
					tc.ResultJSON = agents.EncodeToolResultJSON(res)
				}
			}
		}
	} else {
		ap, err = s.DecideApproval(ctx, approvalID, newStatus, note)
		if err != nil {
			return AgentV2ApprovalResult{}, err
		}
		if ap.ToolName == "workflow_trade_order" {
			s.workflows().RejectApproval(ctx, ap.ID, json.RawMessage(tc.ArgsJSON), note)
		}
		reason := strings.TrimSpace(note)
		if reason == "" {
			reason = "Rejected by owner"
		}
		tc.Status = "rejected"
		tc.ErrorText = reason
		tc.ResultJSON = agents.EncodeToolResultJSON(map[string]any{
			"status": "rejected",
			"reason": reason,
		})
	}
	tc.CompletedAt = s.now().Unix()
	if err := s.UpdateToolCall(ctx, tc); err != nil {
		return AgentV2ApprovalResult{}, err
	}
	if _, err := s.AppendMessage(ctx, AgentV2Message{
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

	pendingRem, _ := s.PendingApprovalsCountForMessage(ctx, ap.MessageID)
	if pendingRem == 0 {
		_, _ = v2.db.ExecContext(ctx, `UPDATE messages SET status='completed' WHERE id=?`, ap.MessageID)
	}

	result := AgentV2ApprovalResult{
		Approval:         ap,
		ToolCall:         tc,
		AwaitingApproval: pendingRem > 0,
	}

	if resume && pendingRem == 0 && ap.ToolName != "workflow_trade_order" {
		target, err := providers.Resolve(ctx, s.AI, "", thread.ConnectionRef, "", thread.Model, thread.ProfileID)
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
		msg, awaiting, loopErr := s.runAgentV2Loop(ctx, thread.ID, "", "", "", nil, target, true, agentV2MaxToolRounds-2, emit)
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
