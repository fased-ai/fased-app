package agents

import (
	"errors"
	"strings"
	"unicode/utf8"
)

func PromptContent(raw string) (string, error) {
	content := strings.TrimSpace(raw)
	if content == "" || len(content) > 32*1024 || !utf8.ValidString(content) {
		return "", errors.New("prompt content must be non-empty UTF-8 within 32 KiB")
	}
	return content, nil
}

type AgentThread struct {
	ID               string `json:"id"`
	ProfileID        string `json:"profileId"`
	Title            string `json:"title"`
	ConnectionRef    string `json:"connectionRef,omitempty"`
	Model            string `json:"model,omitempty"`
	Summary          string `json:"summary,omitempty"`
	SourceKind       string `json:"sourceKind,omitempty"`
	SourceRef        string `json:"sourceRef,omitempty"`
	Archived         bool   `json:"archived"`
	TaintedAt        int64  `json:"taintedAt,omitempty"`
	TaintReason      string `json:"taintReason,omitempty"`
	CreatedAt        int64  `json:"createdAt"`
	UpdatedAt        int64  `json:"updatedAt"`
	MessageCount     int    `json:"messageCount,omitempty"`
	PendingApprovals int    `json:"pendingApprovals,omitempty"`
}

type TaskThreadLinks struct {
	ByTask map[string]string `json:"byTask"`
	ByRun  map[string]string `json:"byRun"`
}

type AgentV2Message struct {
	ID           string          `json:"id"`
	ThreadID     string          `json:"threadId"`
	Seq          int             `json:"seq"`
	Role         string          `json:"role"`
	Content      string          `json:"content"`
	Reasoning    string          `json:"reasoning,omitempty"`
	Status       string          `json:"status"`
	Model        string          `json:"model,omitempty"`
	Provider     string          `json:"provider,omitempty"`
	CallID       string          `json:"callId,omitempty"`
	ToolName     string          `json:"toolName,omitempty"`
	InputTokens  int64           `json:"inputTokens,omitempty"`
	OutputTokens int64           `json:"outputTokens,omitempty"`
	CachedTokens int64           `json:"cachedTokens,omitempty"`
	ErrorText    string          `json:"errorText,omitempty"`
	CreatedAt    int64           `json:"createdAt"`
	ToolCalls    []AgentToolCall `json:"toolCalls,omitempty"`
	Approvals    []AgentApproval `json:"approvals,omitempty"`
}

type AgentToolCall struct {
	ID          string `json:"id"`
	ThreadID    string `json:"threadId"`
	MessageID   string `json:"messageId"`
	CallID      string `json:"callId"`
	ToolName    string `json:"toolName"`
	Tier        string `json:"tier"`
	ArgsJSON    string `json:"argsJson"`
	Status      string `json:"status"`
	ResultJSON  string `json:"resultJson,omitempty"`
	ErrorText   string `json:"errorText,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	CompletedAt int64  `json:"completedAt,omitempty"`
}

type AgentApproval struct {
	ID           string `json:"id"`
	ThreadID     string `json:"threadId"`
	MessageID    string `json:"messageId"`
	ToolCallID   string `json:"toolCallId"`
	ToolName     string `json:"toolName"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	PayloadJSON  string `json:"payloadJson"`
	Status       string `json:"status"`
	Tainted      bool   `json:"tainted,omitempty"`
	DecisionNote string `json:"decisionNote,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	DecidedAt    int64  `json:"decidedAt,omitempty"`
}

type AgentV2Memory struct {
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	ID        string `json:"id"`
	ProfileID string `json:"profileId,omitempty"`
	Scope     string `json:"scope"`
	Title     string `json:"title,omitempty"`
	Content   string `json:"content"`
	Tags      string `json:"tags,omitempty"`
	Pinned    bool   `json:"pinned"`
	Source    string `json:"source"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type AgentThreadDetail struct {
	Thread           AgentThread      `json:"thread"`
	Messages         []AgentV2Message `json:"messages"`
	PendingApprovals []AgentApproval  `json:"pendingApprovals"`
	HasMore          bool             `json:"hasMore,omitempty"`
	NextBeforeSeq    int              `json:"nextBeforeSeq,omitempty"`
}

const (
	ToolTierRead   = "read"
	ToolTierAction = "action"
)

type AgentToolSpec struct {
	Name        string         `json:"name"`
	Tier        string         `json:"tier"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type Draft struct {
	Title       string
	Summary     string
	PayloadJSON string
}

type AgentV2ImageAttachment struct {
	MediaType string `json:"mediaType"`
	Data      string `json:"data"`
	Label     string `json:"label,omitempty"`
}

type Prompt struct {
	Instructions      string
	Messages          []AgentV2Message
	Tools             []AgentToolSpec
	ThreadID          string
	ProfileID         string
	MessageID         string
	TurnTainted       bool
	CurrentTurnImages []AgentV2ImageAttachment
}

type Callbacks struct {
	OnTextDelta     func(string)
	OnThinkingDelta func(string)
	OnToolCall      func(*AgentToolCall)
	OnToolResult    func(*AgentToolCall)
	OnApproval      func(*AgentApproval)
	OnTainted       func(string)
}
