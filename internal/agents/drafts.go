package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

type MemoryDraft struct {
	Title   string `json:"title"`
	Content string `json:"content"`
	Tags    string `json:"tags"`
	Pinned  bool   `json:"pinned"`
}

func ParseMemoryDraft(raw json.RawMessage, decode func(json.RawMessage, any) error) (MemoryDraft, error) {
	var a MemoryDraft
	if err := decode(raw, &a); err != nil {
		return a, err
	}
	a.Title = strings.TrimSpace(a.Title)
	a.Content = strings.TrimSpace(a.Content)
	a.Tags = strings.TrimSpace(a.Tags)
	if ContainsCredential(a.Title, a.Content, a.Tags) {
		return a, errors.New("credentials cannot be saved as memory")
	}
	if a.Title == "" || a.Content == "" {
		return a, errors.New("save_memory requires non-empty title and content")
	}
	if len(a.Title) > 120 || len(a.Content) > 8192 {
		return a, errors.New("memory title or content too long")
	}
	return a, nil
}

type TaskDraft struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	IntervalSeconds int64  `json:"intervalSeconds"`
	ProfileID       string `json:"profileId"`
}

func ParseTaskDraft(raw json.RawMessage, decode func(json.RawMessage, any) error) (TaskDraft, error) {
	var a TaskDraft
	if err := decode(raw, &a); err != nil {
		return a, err
	}
	a.Name = strings.TrimSpace(a.Name)
	a.Description = strings.TrimSpace(a.Description)
	if a.Name == "" || a.Description == "" {
		return a, errors.New("draft_task requires non-empty name and description")
	}
	if len(a.Name) > 100 || len(a.Description) > 2000 {
		return a, errors.New("task draft fields exceed size limit")
	}
	if a.IntervalSeconds < 60 || a.IntervalSeconds > 86400 {
		return a, errors.New("intervalSeconds must be between 60 and 86400. Ask the owner if timing is unclear")
	}
	return a, nil
}

type draftSwapRaw struct {
	FromToken      string          `json:"fromToken"`
	ToToken        string          `json:"toToken"`
	Amount         json.RawMessage `json:"amount"`
	Network        string          `json:"network"`
	MaxSlippageBps int             `json:"maxSlippageBps"`
	Venue          string          `json:"venue"`
	Rationale      string          `json:"rationale"`
}

type SwapDraft struct {
	FromToken      string `json:"fromToken"`
	ToToken        string `json:"toToken"`
	Amount         string `json:"amount"`
	Network        string `json:"network"`
	MaxSlippageBps int    `json:"maxSlippageBps"`
	Venue          string `json:"venue,omitempty"`
	Rationale      string `json:"rationale"`
}

func ParseSwapDraft(raw json.RawMessage, decode func(json.RawMessage, any) error) (SwapDraft, error) {
	var in draftSwapRaw
	if err := decode(raw, &in); err != nil {
		return SwapDraft{}, err
	}
	amount, err := PositiveDecimal(in.Amount)
	if err != nil {
		return SwapDraft{}, err
	}
	out := SwapDraft{
		FromToken:      strings.TrimSpace(in.FromToken),
		ToToken:        strings.TrimSpace(in.ToToken),
		Amount:         amount,
		Network:        strings.TrimSpace(in.Network),
		MaxSlippageBps: in.MaxSlippageBps,
		Venue:          strings.TrimSpace(in.Venue),
		Rationale:      strings.TrimSpace(in.Rationale),
	}
	if out.FromToken == "" || out.ToToken == "" || out.Network == "" || out.Rationale == "" {
		return SwapDraft{}, errors.New("draft_swap requires fromToken, toToken, amount, network, and rationale")
	}
	if strings.EqualFold(out.FromToken, out.ToToken) {
		return SwapDraft{}, errors.New("fromToken and toToken must differ")
	}
	if len(out.FromToken) > 64 || len(out.ToToken) > 64 || len(out.Network) > 64 || len(out.Venue) > 64 || len(out.Rationale) > 2000 {
		return SwapDraft{}, errors.New("swap draft field exceeds size limit")
	}
	if out.MaxSlippageBps == 0 {
		out.MaxSlippageBps = 50
	}
	if out.MaxSlippageBps < 1 || out.MaxSlippageBps > 5000 {
		return SwapDraft{}, errors.New("maxSlippageBps must be between 1 and 5000")
	}
	return out, nil
}

type StrategyDraft struct {
	Name           string  `json:"name"`
	AssetPair      string  `json:"assetPair"`
	Side           string  `json:"side"`
	Thesis         string  `json:"thesis"`
	EntryRule      string  `json:"entryRule"`
	ExitRule       string  `json:"exitRule"`
	MaxPositionUsd float64 `json:"maxPositionUsd"`
}

func ParseStrategyDraft(raw json.RawMessage, decode func(json.RawMessage, any) error) (StrategyDraft, error) {
	var a StrategyDraft
	if err := decode(raw, &a); err != nil {
		return a, err
	}
	a.Name = strings.TrimSpace(a.Name)
	a.AssetPair = strings.TrimSpace(a.AssetPair)
	a.Side = strings.TrimSpace(a.Side)
	a.Thesis = strings.TrimSpace(a.Thesis)
	a.EntryRule = strings.TrimSpace(a.EntryRule)
	a.ExitRule = strings.TrimSpace(a.ExitRule)
	if a.Side == "" {
		a.Side = "buy"
	}
	if a.Name == "" || a.AssetPair == "" || a.Thesis == "" || a.EntryRule == "" || a.ExitRule == "" {
		return a, errors.New("draft_strategy requires name, assetPair, thesis, entryRule, and exitRule")
	}
	if math.IsNaN(a.MaxPositionUsd) || math.IsInf(a.MaxPositionUsd, 0) || a.MaxPositionUsd < 0 {
		return a, errors.New("maxPositionUsd must be non-negative")
	}
	return a, nil
}

const maxToolArgs = 32 * 1024

// Reviewed arguments must fit the same limit when submitted for execution.
func NewDraft(title, summary string, args any) (Draft, error) {
	payload, err := json.Marshal(args)
	if err != nil {
		return Draft{}, err
	}
	if len(payload) > maxToolArgs {
		return Draft{}, errors.New("tool arguments exceed size limit")
	}
	return Draft{Title: title, Summary: summary, PayloadJSON: string(payload)}, nil
}

// DraftForm keeps stateless preview and approved execution on the same input contract.
type DraftForm[T any] struct {
	Validate func(*T) error
	Describe func(T) (string, string)
}

func (f DraftForm[T]) Parse(raw json.RawMessage) (T, error) {
	var in T
	if err := DecodeToolArgs(raw, &in); err != nil {
		return in, err
	}
	err := f.Validate(&in)
	return in, err
}

func (f DraftForm[T]) Preview(raw json.RawMessage) (Draft, error) {
	in, err := f.Parse(raw)
	if err != nil {
		return Draft{}, err
	}
	title, summary := f.Describe(in)
	return NewDraft(title, summary, in)
}

func DecodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	if len(trimmed) > maxToolArgs {
		return errors.New("tool arguments exceed size limit")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("expected single JSON object for tool arguments")
	}
	return nil
}

func (a SwapDraft) record() map[string]any {
	return map[string]any{
		"fromToken":      a.FromToken,
		"toToken":        a.ToToken,
		"amount":         a.Amount,
		"network":        a.Network,
		"maxSlippageBps": a.MaxSlippageBps,
		"venue":          a.Venue,
		"rationale":      a.Rationale,
		"liveExecution":  false,
		"signed":         false,
	}
}

func (s *Memory) SearchTool(ctx context.Context, profileID string, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := DecodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	limit := args.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 20 {
		limit = 20
	}
	return s.memoryResult(ctx, profileID, args.Query, limit)
}

// SharedResource never inherits a default or CLI profile.
func (s *Memory) SharedResource(ctx context.Context) (any, error) {
	return s.memoryResult(ctx, "", "", 50)
}

func (s *Memory) memoryResult(ctx context.Context, profileID, query string, limit int) (any, error) {
	rows, err := s.SharedSearch(ctx, profileID, query, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"memories": rows,
		"count":    len(rows),
	}, nil
}

func PreviewSaveMemory(rawArgs json.RawMessage) (Draft, error) {
	a, err := ParseMemoryDraft(rawArgs, DecodeToolArgs)
	if err != nil {
		return Draft{}, err
	}
	preview := MemorySnippet(a.Content, 240)
	pinLabel := "unpinned"
	if a.Pinned {
		pinLabel = "PINNED (injected into future prompts)"
	}
	title := "Save memory: " + SanitizeTitle(a.Title, "Memory")
	summary := fmt.Sprintf("[%s] %s", pinLabel, preview)
	return NewDraft(title, summary, a)
}

func (s *Memory) SaveMemory(ctx context.Context, profileID string, rawArgs json.RawMessage) (any, error) {
	a, err := ParseMemoryDraft(rawArgs, DecodeToolArgs)
	if err != nil {
		return nil, err
	}
	source := "agent"
	if IsContextTainted(ctx) {
		source = "agent_untrusted"
	}
	mem, err := s.CreateMemory(ctx, MemoryInput{
		ProfileID: profileID,
		Scope:     "workspace",
		Title:     a.Title,
		Content:   a.Content,
		Tags:      a.Tags,
		Pinned:    a.Pinned,
		Source:    source,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status": "saved",
		"memory": mem,
	}, nil
}

func PreviewDraftTask(rawArgs json.RawMessage) (Draft, error) {
	a, err := ParseTaskDraft(rawArgs, DecodeToolArgs)
	if err != nil {
		return Draft{}, err
	}
	title := "Draft task: " + SanitizeTitle(a.Name, "Task draft")
	summary := fmt.Sprintf("%s (every %ds, non-custodial draft)", SanitizeTitle(a.Description, a.Name), a.IntervalSeconds)
	return NewDraft(title, summary, a)
}

func (s *Memory) DraftTask(ctx context.Context, profileID string, rawArgs json.RawMessage) (any, error) {
	a, err := ParseTaskDraft(rawArgs, DecodeToolArgs)
	if err != nil {
		return nil, err
	}
	targetProfile := profileID
	if a.ProfileID != "" && ValidID(a.ProfileID) {
		targetProfile = a.ProfileID
	}
	payload, _ := json.Marshal(map[string]any{
		"name":            a.Name,
		"description":     a.Description,
		"intervalSeconds": a.IntervalSeconds,
		"profileId":       targetProfile,
		"liveExecution":   false,
	})
	mem, err := s.CreateMemory(ctx, MemoryInput{
		ProfileID: targetProfile,
		Scope:     "task_draft",
		Title:     "Task draft: " + a.Name,
		Content:   string(payload),
		Tags:      "task,draft",
		Source:    "agent",
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":          "draft_saved",
		"id":              mem.ID,
		"name":            a.Name,
		"description":     a.Description,
		"intervalSeconds": a.IntervalSeconds,
		"liveExecution":   false,
	}, nil
}

func PreviewDraftSwap(rawArgs json.RawMessage) (Draft, error) {
	a, err := ParseSwapDraft(rawArgs, DecodeToolArgs)
	if err != nil {
		return Draft{}, err
	}
	title := fmt.Sprintf("Swap draft: %s %s -> %s", a.Amount, a.FromToken, a.ToToken)
	summary := fmt.Sprintf("%s | max slippage %d bps | review-only (no signing)", a.Network, a.MaxSlippageBps)
	return NewDraft(title, summary, a.record())
}

func (s *Memory) DraftSwap(ctx context.Context, profileID string, rawArgs json.RawMessage) (any, error) {
	a, err := ParseSwapDraft(rawArgs, DecodeToolArgs)
	if err != nil {
		return nil, err
	}
	record := a.record()
	record["status"] = "draft_recorded"
	payload, _ := json.Marshal(record)
	mem, err := s.CreateMemory(ctx, MemoryInput{
		ProfileID: profileID,
		Scope:     "swap_draft",
		Title:     fmt.Sprintf("Swap draft: %s %s -> %s", a.Amount, a.FromToken, a.ToToken),
		Content:   string(payload),
		Tags:      strings.ToLower(a.FromToken + "," + a.ToToken + "," + a.Network),
		Source:    "agent",
	})
	if err != nil {
		return nil, err
	}
	record["id"] = mem.ID
	return record, nil
}

func PreviewDraftStrategy(rawArgs json.RawMessage) (Draft, error) {
	a, err := ParseStrategyDraft(rawArgs, DecodeToolArgs)
	if err != nil {
		return Draft{}, err
	}
	title := fmt.Sprintf("Strategy draft: %s (%s)", SanitizeTitle(a.Name, "Strategy"), a.AssetPair)
	summary := SanitizeTitle(a.Thesis, a.EntryRule)
	return NewDraft(title, summary, a)
}

func (s *Memory) DraftStrategy(ctx context.Context, profileID string, rawArgs json.RawMessage) (any, error) {
	a, err := ParseStrategyDraft(rawArgs, DecodeToolArgs)
	if err != nil {
		return nil, err
	}
	record := map[string]any{
		"status":         "draft_recorded",
		"name":           a.Name,
		"assetPair":      a.AssetPair,
		"side":           a.Side,
		"thesis":         a.Thesis,
		"entryRule":      a.EntryRule,
		"exitRule":       a.ExitRule,
		"maxPositionUsd": a.MaxPositionUsd,
		"liveExecution":  false,
	}
	payload, _ := json.Marshal(record)
	mem, err := s.CreateMemory(ctx, MemoryInput{
		ProfileID: profileID,
		Scope:     "strategy_draft",
		Title:     fmt.Sprintf("Strategy draft: %s (%s)", a.Name, a.AssetPair),
		Content:   string(payload),
		Tags:      strings.ToLower(a.AssetPair + ",strategy"),
		Source:    "agent",
	})
	if err != nil {
		return nil, err
	}
	record["id"] = mem.ID
	return record, nil
}

// ParseEmergencyStop is used at proposal and again at execution.
func ParseEmergencyStop(raw json.RawMessage) (string, error) {
	var a struct {
		Engaged bool   `json:"engaged"`
		Reason  string `json:"reason"`
	}
	if err := DecodeToolArgs(raw, &a); err != nil {
		return "", err
	}
	if !a.Engaged {
		return "", errors.New("resume requires owner step-up in the local UI")
	}
	return strings.TrimSpace(a.Reason), nil
}

func PreviewEmergencyStop(raw json.RawMessage) (Draft, error) {
	reason, err := ParseEmergencyStop(raw)
	if err != nil {
		return Draft{}, err
	}
	summary := "Halt trading orders, tasks, and automated strategies immediately"
	if reason != "" {
		summary += " — " + reason
	}
	return NewDraft("Engage Emergency Stop", summary, map[string]any{"engaged": true, "reason": reason})
}
