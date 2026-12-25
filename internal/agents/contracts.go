package agents

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

func PromptContent(raw string) (string, error) {
	if UnsafeAIText(raw) {
		return "", errors.New("remove credentials, recovery material and private URLs before sending")
	}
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
	Purpose           string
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

func ValidateImages(raw []AgentV2ImageAttachment) ([]AgentV2ImageAttachment, error) {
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
			Label:     strings.TrimSpace(SafeAIText(img.Label)),
		})
	}
	return out, nil
}

const MaxHiddenContextBytes = 12 * 1024

func SanitizeHiddenContext(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), MaxHiddenContextBytes))
	for _, r := range trimmed {
		if r == 0 || (r < 0x20 && r != '\n' && r != '\t') {
			continue
		}
		if b.Len()+len(string(r)) > MaxHiddenContextBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}
