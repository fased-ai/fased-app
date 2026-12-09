package desk

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
)

var (
	// ErrNotFound indicates a missing journal or lesson record.
	ErrNotFound = errors.New("journal record not found")

	safeSlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// SeatID identifies the source/attribution column on persisted JournalEntry rows.
type SeatID string

const (
	OutcomeClosedWin  = "CLOSED_WIN"
	OutcomeClosedLoss = "CLOSED_LOSS"
	OutcomeClosedFlat = "CLOSED_FLAT"
)

// JournalEntry captures every closed/filled trade execution, synced fill, or imported broker record.
type JournalEntry struct {
	ID             string   `json:"id"`
	CycleID        string   `json:"cycleId"`
	TicketID       string   `json:"ticketId,omitempty"`
	Seat           SeatID   `json:"seat"`
	Source         string   `json:"source,omitempty"`
	Venue          string   `json:"venue"`
	Symbol         string   `json:"symbol"`
	ScriptID       string   `json:"scriptId"`
	Side           string   `json:"side"`
	Mode           string   `json:"mode"`
	Outcome        string   `json:"outcome"`
	Score          float64  `json:"score"`
	EntryPrice     float64  `json:"entryPrice"`
	StopPrice      float64  `json:"stopPrice"`
	TargetPrice    float64  `json:"targetPrice"`
	ExitPrice      float64  `json:"exitPrice,omitempty"`
	Quantity       float64  `json:"quantity"`
	RiskUSD        float64  `json:"riskUsd"`
	FeeUSD         float64  `json:"feeUsd,omitempty"`
	PnLUSD         float64  `json:"pnlUsd"`
	PnLR           float64  `json:"pnlR"`
	ExpectedAvgR   float64  `json:"expectedAvgR"`
	RiskCheck      string   `json:"riskCheck"`
	SkepticVerdict string   `json:"skepticVerdict"`
	SetupTag       string   `json:"setupTag,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	Notes          string   `json:"notes,omitempty"`
	Lesson         string   `json:"lesson,omitempty"`
	CreatedAt      int64    `json:"createdAt"`
	UpdatedAt      int64    `json:"updatedAt"`
}

// JournalFilter constrains Trade Journal ledger queries cleanly.
type JournalFilter struct {
	Symbol  string `json:"symbol,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	Source  string `json:"source,omitempty"`
	Tag     string `json:"tag,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

// JournalAnnotateInput updates user setup classification, strategy tags, and review notes.
type JournalAnnotateInput struct {
	SetupTag string   `json:"setupTag,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Notes    string   `json:"notes,omitempty"`
}

// JournalCreateInput persists a manual or Bar Replay trade entry directly into the Trade Journal ledger.
type JournalCreateInput struct {
	ID          string   `json:"id,omitempty"`
	Source      string   `json:"source,omitempty"`
	Venue       string   `json:"venue,omitempty"`
	Symbol      string   `json:"symbol"`
	Side        string   `json:"side"`
	EntryPrice  float64  `json:"entryPrice"`
	ExitPrice   float64  `json:"exitPrice,omitempty"`
	StopPrice   float64  `json:"stopPrice,omitempty"`
	TargetPrice float64  `json:"targetPrice,omitempty"`
	Quantity    float64  `json:"quantity"`
	FeeUSD      float64  `json:"feeUsd,omitempty"`
	PnLUSD      float64  `json:"pnlUsd"`
	PnLR        float64  `json:"pnlR,omitempty"`
	Outcome     string   `json:"outcome,omitempty"`
	SetupTag    string   `json:"setupTag,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	Notes       string   `json:"notes,omitempty"`
	Lesson      string   `json:"lesson,omitempty"`
}

// JournalImportInput submits Hyperliquid or generic broker CSV trade history into the unified ledger.
type JournalImportInput struct {
	CSV      string   `json:"csv"`
	Venue    string   `json:"venue,omitempty"`
	SetupTag string   `json:"setupTag,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

// JournalImportResult summarizes rows imported or deduplicated from a CSV batch.
type JournalImportResult struct {
	Imported int            `json:"imported"`
	Skipped  int            `json:"skipped"`
	Warnings []string       `json:"warnings,omitempty"`
	Entries  []JournalEntry `json:"entries"`
}

// LessonRecord persists a durable trading rule/lesson reviewed across strategies and execution.
type LessonRecord struct {
	ID            string `json:"id"`
	Category      string `json:"category"`
	Symbol        string `json:"symbol,omitempty"`
	Rule          string `json:"rule"`
	SourceTradeID string `json:"sourceTradeId,omitempty"`
	Active        bool   `json:"active"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// LessonInput creates or updates a LessonRecord cleanly.
type LessonInput struct {
	ID            string `json:"id,omitempty"`
	Category      string `json:"category,omitempty"`
	Symbol        string `json:"symbol,omitempty"`
	Rule          string `json:"rule"`
	SourceTradeID string `json:"sourceTradeId,omitempty"`
	Active        *bool  `json:"active,omitempty"`
}

// Validate normalizes and validates a LessonInput cleanly.
func (in *LessonInput) Validate() error {
	if in == nil {
		return errors.New("lesson input required")
	}
	in.ID = strings.TrimSpace(in.ID)
	if in.ID != "" && !safeSlugPattern.MatchString(in.ID) {
		return fmt.Errorf("invalid lesson id %q", in.ID)
	}
	in.Category = strings.ToLower(strings.TrimSpace(in.Category))
	if in.Category == "" {
		in.Category = "risk"
	}
	switch in.Category {
	case "risk", "entry", "exit", "skeptic", "quant", "macro":
	default:
		return fmt.Errorf("invalid lesson category %q", in.Category)
	}
	in.Symbol = strings.ToUpper(strings.TrimSpace(in.Symbol))
	if len(in.Symbol) > 32 {
		return errors.New("lesson symbol exceeds 32 characters")
	}
	in.Rule = strings.TrimSpace(in.Rule)
	if in.Rule == "" || len(in.Rule) > 512 {
		return errors.New("lesson rule must be 1-512 characters")
	}
	in.SourceTradeID = strings.TrimSpace(in.SourceTradeID)
	if len(in.SourceTradeID) > 64 {
		return errors.New("sourceTradeId exceeds 64 characters")
	}
	return nil
}

func finiteFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func roundPrice(v float64) float64 {
	v = finiteFloat(v)
	if v == 0 {
		return 0
	}
	av := math.Abs(v)
	if av >= 1 {
		return math.Round(v*10000) / 10000
	}
	exp := int(math.Floor(math.Log10(av)))
	scale := math.Pow10(5 - exp)
	return math.Round(v*scale) / scale
}
