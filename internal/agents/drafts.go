package agents

import (
	"encoding/json"
	"errors"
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
	if a.IntervalSeconds == 0 {
		a.IntervalSeconds = 300
	}
	if a.IntervalSeconds < 60 || a.IntervalSeconds > 86400 {
		return a, errors.New("intervalSeconds must be between 60 and 86400")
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
