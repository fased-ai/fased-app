package agents

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

const (
	AgentV2MaxToolCallsPerRound = 8
	AgentV2MaxToolCallsPerTurn  = 16
	AgentV2MaxDraftsPerTurn     = 3
	AgentV2PerToolTimeout       = 20 * time.Second
)

type taintContextKey struct{}

// WithTaintState propagates prompt-injection taint across contexts.
func WithTaintState(ctx context.Context, tainted bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if !tainted {
		return ctx
	}
	return context.WithValue(ctx, taintContextKey{}, true)
}

// IsContextTainted reports whether untrusted external content has tainted ctx.
func IsContextTainted(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(taintContextKey{}).(bool)
	return v
}

func WrapUntrustedContextBlock(tag, body string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	nonce := hex.EncodeToString(b[:])
	clean := strings.TrimSpace(body)
	// Neutralize any attempted delimiter breakout matching this tag prefix.
	neutral := strings.NewReplacer(
		"</"+tag+"_", "</"+tag+"[neutralized]_",
		"<"+tag+"_", "<"+tag+"[neutralized]_",
		"</"+tag+">", "</"+tag+"[neutralized]>",
	).Replace(clean)
	return fmt.Sprintf("<%s_%s>\n%s\n</%s_%s>", tag, nonce, neutral, tag, nonce)
}

type agentThreadIDCtxKey struct{}

func WithAgentThreadID(ctx context.Context, threadID string) context.Context {
	id := strings.TrimSpace(threadID)
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, agentThreadIDCtxKey{}, id)
}

func AgentThreadIDFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(agentThreadIDCtxKey{}).(string)
	return strings.TrimSpace(v)
}

func IsUntrustedExternalTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "fetch_web_page", "web_search", "search_news", "get_world_intel",
		"get_prediction_markets", "list_hub_packages",
		"call_external_mcp_tool",
		"list_notifications", "get_macro_or_sec",
		"list_desk_journal", "list_desk_lessons",
		"analyze_journal", "list_lab_scripts", "list_strategies",
		"list_tasks", "tasks_list", "tasks_runs", "tasks_lessons", "tasks_reflections",
		"list_watchlists", "list_event_triggers",
		"search_memories", "get_token_price", "get_swap_quote", "get_sol_token_safety":
		return true
	default:
		return false
	}
}

func IsEgressToolBlockedWhenTainted(name string) bool {
	switch strings.TrimSpace(name) {
	case "fetch_web_page", "web_search", "call_external_mcp_tool":
		return true
	default:
		return false
	}
}

func AllowTelegramButtonsForApproval(toolName, payloadJSON string, turnTainted bool) bool {
	if turnTainted {
		return false
	}
	switch strings.TrimSpace(toolName) {
	case "request_secret", "draft_trade_order", "draft_hub_install",
		"draft_live_trade_order", "draft_trade_modify", "draft_trade_cancel",
		"draft_position_close", "draft_hl_leverage", "edit_workflow_graph",
		"draft_task_control", "draft_kill_switch", "workflow_trade_order":
		return false
	case "save_memory":
		var m struct {
			Pinned bool `json:"pinned"`
		}
		if json.Unmarshal([]byte(payloadJSON), &m) == nil && m.Pinned {
			return false
		}
	case "draft_event_trigger":
		var tr struct {
			Action struct {
				Type        string `json:"type"`
				SendWebhook bool   `json:"sendWebhook"`
			} `json:"action"`
		}
		// Only non-agent actions may use Telegram approval. Older drafts
		// can contain unsupported actions or lack a usable payload.
		return json.Unmarshal([]byte(payloadJSON), &tr) == nil && !tr.Action.SendWebhook &&
			(tr.Action.Type == "notify" || tr.Action.Type == "ai_triage")
	}
	return true
}

func EncodeToolResultJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"error":"result encoding failed"}`
	}
	b = []byte((&FieldPolicy{Remote: true}).JSON(string(b)))
	const maxBytes = 12 * 1024
	if len(b) <= maxBytes {
		return string(b)
	}
	truncated, _ := json.Marshal(map[string]any{
		"truncated": true,
		"preview":   string(b[:maxBytes-256]),
	})
	return string(truncated)
}

var ErrChatContextLimit = errors.New("model context full: shorten the conversation, specify one tool or use a larger context")

// On small local models prefer an exact tool name, otherwise require a
// unique best match in the offered catalog. Never rank history or tool output.
func focusedTool(query string, offered []AgentToolSpec) (AgentToolSpec, bool) {
	words := func(s string) []string {
		return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
		})
	}
	terms := make(map[string]bool)
	for _, word := range words(query) {
		if len(word) >= 4 {
			terms[word] = true
		}
	}
	var best AgentToolSpec
	high, ties := 0, 0
	for _, spec := range offered {
		score := 0
		if terms[spec.Name] {
			score = len(terms) + 1
		} else {
			seen := make(map[string]bool)
			for _, word := range words(strings.ReplaceAll(spec.Name, "_", " ") + " " + spec.Description) {
				if terms[word] && !seen[word] {
					seen[word] = true
					score++
				}
			}
		}
		if score > high {
			best, high, ties = spec, score, 1
		} else if score == high {
			ties++
		}
	}
	// A single generic word must not select a tool.
	return best, high >= 2 && ties == 1
}

// Granted requires both the tool name and its current authority tier to match
// the exact set offered to this turn. A model response cannot add a grant.
func Granted(offered []AgentToolSpec, current AgentToolSpec) bool {
	for _, spec := range offered {
		if spec.Name == current.Name && spec.Tier == current.Tier && (spec.Tier == ToolTierRead || spec.Tier == ToolTierAction) {
			return true
		}
	}
	return false
}
