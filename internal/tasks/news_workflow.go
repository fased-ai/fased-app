package tasks

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// Canonical News-to-Trade Workflow DAG node subtypes (PR 6A.3).
const (
	SubtypeNewsEvent         = "news_event"
	SubtypePredictionShift   = "prediction_shift"
	SubtypeStoryCluster      = "story_cluster"
	SubtypePredictionBook    = "prediction_book"
	SubtypePortfolioExposure = "portfolio_exposure"
	SubtypeNewsGate          = "news_gate"
	SubtypePricedInGuard     = "priced_in_guard"
	SubtypeOrderflowConfirm  = "orderflow_confirm"
	SubtypeNewsThesis        = "news_thesis"
	SubtypeRiskAction        = "risk_action"
	SubtypePolymarketOrder   = "polymarket_order"
	SubtypeNewsOutcomeEval   = "news_outcome_eval"
)

// Deterministic 1-line workflow rejection codes persisted on skipped TaskRuns & TaskLogs.
const (
	RejectNewsNoStory         = "news_no_story"
	RejectNewsGateCredibility = "news_gate_credibility"
	RejectNewsGatePublishers  = "news_gate_publishers"
	RejectNewsGateAge         = "news_gate_age"
	RejectNewsGateNoise       = "news_gate_noise"
	RejectPricedInOdds        = "priced_in_odds"
	RejectPricedInATR         = "priced_in_atr"
	RejectOrderflowDivergent  = "orderflow_divergent"
	RejectAIThesisVeto        = "ai_thesis_veto"
	RejectStoryRiskCap        = "story_risk_cap"
	RejectNoExposure          = "no_exposure"
	RejectRuleAudit           = "rule_audit"
)

// WorkflowRejection captures a deterministic, single-line rejection reason emitted by a DAG gate or risk lock.
type WorkflowRejection struct {
	Code      string `json:"code"`
	NodeID    string `json:"nodeId,omitempty"`
	NodeLabel string `json:"nodeLabel,omitempty"`
	Reason    string `json:"reason"`
}

// FormatRejection formats a canonical 1-line deterministic rejection string: "Blocked [<code>]: <detail>".
func FormatRejection(code, detail string) string {
	c := strings.TrimSpace(code)
	if c == "" {
		c = "workflow_gate"
	}
	d := strings.TrimSpace(detail)
	if d == "" {
		return fmt.Sprintf("Blocked [%s]", c)
	}
	return fmt.Sprintf("Blocked [%s]: %s", c, d)
}

// ParseRunRejection extracts a structured WorkflowRejection from a TaskRun's ResultJSON if present.
func ParseRunRejection(resultJSON string) *WorkflowRejection {
	raw := strings.TrimSpace(resultJSON)
	if raw == "" {
		return nil
	}
	var env struct {
		Rejection *WorkflowRejection `json:"rejection,omitempty"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err != nil || env.Rejection == nil {
		return nil
	}
	if strings.TrimSpace(env.Rejection.Code) == "" && strings.TrimSpace(env.Rejection.Reason) == "" {
		return nil
	}
	return env.Rejection
}

// NewsGateInput holds story attributes evaluated by the zero-token deterministic news_gate node.
type NewsGateInput struct {
	StoryID          string
	Credibility      int
	Importance       int
	UniquePublishers int
	AgeSec           int64
	IsOpinion        bool
	IsHistorical     bool
}

// NewsGateRule defines deterministic thresholds for the news_gate node.
type NewsGateRule struct {
	MinCredibility int
	MinImportance  int
	MinPublishers  int
	MaxAgeSec      int64
	RejectOpinion  bool
	RejectHistoric bool
}

// EvalNewsGate deterministically approves or rejects a story before AI or execution nodes run.
func EvalNewsGate(in NewsGateInput, rule NewsGateRule) (passed bool, rejectCode string, summary string) {
	if strings.TrimSpace(in.StoryID) == "" {
		return false, RejectNewsNoStory, FormatRejection(RejectNewsNoStory, "no matching canonical story in trigger window")
	}
	if rule.RejectOpinion && in.IsOpinion {
		return false, RejectNewsGateNoise, FormatRejection(RejectNewsGateNoise, "story flagged as opinion/editorial")
	}
	if rule.RejectHistoric && in.IsHistorical {
		return false, RejectNewsGateNoise, FormatRejection(RejectNewsGateNoise, "story flagged as historical/recap")
	}
	if rule.MinCredibility > 0 && in.Credibility < rule.MinCredibility {
		return false, RejectNewsGateCredibility, FormatRejection(RejectNewsGateCredibility, fmt.Sprintf("credibility %d < %d", in.Credibility, rule.MinCredibility))
	}
	if rule.MinImportance > 0 && in.Importance < rule.MinImportance {
		return false, RejectNewsGateCredibility, FormatRejection(RejectNewsGateCredibility, fmt.Sprintf("importance %d < %d", in.Importance, rule.MinImportance))
	}
	if rule.MinPublishers > 0 && in.UniquePublishers < rule.MinPublishers {
		return false, RejectNewsGatePublishers, FormatRejection(RejectNewsGatePublishers, fmt.Sprintf("publishers %d < %d", in.UniquePublishers, rule.MinPublishers))
	}
	if rule.MaxAgeSec > 0 && in.AgeSec > rule.MaxAgeSec {
		return false, RejectNewsGateAge, FormatRejection(RejectNewsGateAge, fmt.Sprintf("story age %ds > %ds", in.AgeSec, rule.MaxAgeSec))
	}
	return true, "", fmt.Sprintf("News gate passed (cred=%d, imp=%d, pubs=%d, age=%ds)", in.Credibility, in.Importance, in.UniquePublishers, in.AgeSec)
}

// PricedInInput holds live odds and price-extension metrics for the priced_in_guard node.
type PricedInInput struct {
	YesProb       float64 // 0..1 (optional, <= 0 if no prediction contract)
	PriceMoveAbs  float64 // absolute price move in recent window
	ATR           float64 // reference ATR in same price units
	HasPrediction bool
	HasATR        bool
}

// PricedInRule defines caps preventing late entries after odds or price have already repriced.
type PricedInRule struct {
	MaxYesProb float64 // default 0.90 (reject if YesProb >= MaxYesProb)
	MinYesProb float64 // optional lower bound (default 0)
	MaxATRMult float64 // default 2.5 (reject if PriceMoveAbs/ATR > MaxATRMult)
}

// EvalPricedInGuard rejects trades when crowd odds or recent candle extension indicate the catalyst is priced in.
func EvalPricedInGuard(in PricedInInput, rule PricedInRule) (passed bool, rejectCode string, summary string) {
	if rule.MaxYesProb <= 0 {
		rule.MaxYesProb = 0.90
	}
	if rule.MaxATRMult <= 0 {
		rule.MaxATRMult = 2.5
	}
	if in.HasPrediction && in.YesProb > 0 {
		if in.YesProb >= rule.MaxYesProb {
			return false, RejectPricedInOdds, FormatRejection(RejectPricedInOdds, fmt.Sprintf("crowd odds %.1f%% >= %.1f%% cap", in.YesProb*100, rule.MaxYesProb*100))
		}
		if rule.MinYesProb > 0 && in.YesProb < rule.MinYesProb {
			return false, RejectPricedInOdds, FormatRejection(RejectPricedInOdds, fmt.Sprintf("crowd odds %.1f%% < %.1f%% floor", in.YesProb*100, rule.MinYesProb*100))
		}
	}
	if in.HasATR && in.ATR > 0 {
		mult := math.Abs(in.PriceMoveAbs) / in.ATR
		if mult > rule.MaxATRMult {
			return false, RejectPricedInATR, FormatRejection(RejectPricedInATR, fmt.Sprintf("move %.2fx ATR > %.2fx cap", mult, rule.MaxATRMult))
		}
	}
	return true, "", fmt.Sprintf("Priced-in guard passed (odds=%.0f%%, maxATR=%.1fx)", in.YesProb*100, rule.MaxATRMult)
}

// EvalOrderflowConfirm verifies cross-exchange CVD agrees with the intended news trade direction.
func EvalOrderflowConfirm(desiredSide string, compositeCVDUSD float64, minAbsCVDUSD float64) (passed bool, rejectCode string, summary string) {
	side := strings.ToLower(strings.TrimSpace(desiredSide))
	if side == "" {
		side = "buy"
	}
	if minAbsCVDUSD < 0 {
		minAbsCVDUSD = 0
	}
	switch side {
	case "sell", "short", "bearish":
		if compositeCVDUSD > -minAbsCVDUSD {
			return false, RejectOrderflowDivergent, FormatRejection(RejectOrderflowDivergent, fmt.Sprintf("short requires CVD <= -$%.0f (got $%.0f)", minAbsCVDUSD, compositeCVDUSD))
		}
	default:
		if compositeCVDUSD < minAbsCVDUSD {
			return false, RejectOrderflowDivergent, FormatRejection(RejectOrderflowDivergent, fmt.Sprintf("long requires CVD >= $%.0f (got $%.0f)", minAbsCVDUSD, compositeCVDUSD))
		}
	}
	return true, "", fmt.Sprintf("Orderflow confirmed %s (CVD $%.0f)", strings.ToUpper(side), compositeCVDUSD)
}

// ClampSeverityUpgrade enforces the +2 severity upgrade cap (0..100 scale mapped to +20 pts max)
// so an AI thesis node cannot wildly inflate a low-materiality story into a critical alert.
func ClampSeverityUpgrade(baseImportance, proposedMateriality int) int {
	if proposedMateriality < 0 {
		return 0
	}
	if proposedMateriality > 100 {
		proposedMateriality = 100
	}
	if baseImportance <= 0 {
		return proposedMateriality
	}
	// +2 severity tiers (on a 5-tier 0..100 scale) == +20 materiality points ceiling above base.
	ceiling := baseImportance + 20
	if ceiling > 100 {
		ceiling = 100
	}
	if proposedMateriality > ceiling {
		return ceiling
	}
	return proposedMateriality
}

// Check the approved market at admission and again after payload mapping.
// Headlines, tickers and graph defaults cannot supply an order target.
func (t Task) validateNewsMarket(action WorkflowNode, config map[string]any) error {
	if t.WorkflowGraph == nil {
		return nil
	}
	for _, node := range t.WorkflowGraph.Nodes {
		switch strings.ToLower(strings.TrimSpace(node.Subtype)) {
		case SubtypeNewsEvent, SubtypeStoryCluster, SubtypeNewsGate, SubtypeNewsThesis:
		default:
			continue
		}
		for key, bound := range map[string]string{"venue": t.ExecutionBinding.Venue, "symbol": t.ExecutionBinding.Symbol} {
			resolve := func(m map[string]any) string {
				if m[key] == nil {
					return strings.TrimSpace(bound)
				}
				v, _ := m[key].(string)
				return strings.TrimSpace(v)
			}
			saved := resolve(action.Config)
			if saved == "" || strings.ContainsAny(saved, "{}$") || !strings.EqualFold(saved, resolve(config)) || bound != "" && !strings.EqualFold(bound, saved) {
				return fmt.Errorf("news order requires a reviewed %s", key)
			}
		}
		break
	}
	return nil
}
