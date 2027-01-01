package hub

import (
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/tasks"
)

// WorkflowBindingSlots declares portable, zero-secret dependencies that a user maps on install.
type WorkflowBindingSlots struct {
	Venues  []string `json:"venues,omitempty"`
	Feeds   []string `json:"feeds,omitempty"`
	Scripts []string `json:"scripts,omitempty"`
	AI      string   `json:"ai"` // none | optional | required
}

// WorkflowCapabilities summarizes deterministic safety & execution traits for Hub UI capability badges.
type WorkflowCapabilities struct {
	UsesAI            bool     `json:"usesAi"`
	DeterministicOnly bool     `json:"deterministicOnly"`
	Venues            []string `json:"venues,omitempty"`
	Subtypes          []string `json:"subtypes,omitempty"`
	NodeCount         int      `json:"nodeCount"`
	RequiresRuleAudit bool     `json:"requiresRuleAudit,omitempty"`
	HasStoryRiskCap   bool     `json:"hasStoryRiskCap,omitempty"`
}

// ForkOrigin records immutable upstream lineage when a user forks a Community Hub workflow.
type ForkOrigin struct {
	PackageID string `json:"packageId"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	Author    string `json:"author,omitempty"`
}

// QuantLab4GateProof records anonymized 4-Gate validation summary metrics attached to a signed package.
type QuantLab4GateProof struct {
	Passed         bool    `json:"passed"`
	Sharpe         float64 `json:"sharpe,omitempty"`
	MaxDrawdownPct float64 `json:"maxDrawdownPct,omitempty"`
	WinRatePct     float64 `json:"winRatePct,omitempty"`
	GeneratedAt    int64   `json:"generatedAt"`
}

// PaperJournalProof records an anonymized 7–30 day Paper trading track record attached to a signed package.
type PaperJournalProof struct {
	WindowDays   int     `json:"windowDays"`
	TradeCount   int     `json:"tradeCount"`
	WinRatePct   float64 `json:"winRatePct"`
	NetPnLUSD    float64 `json:"netPnlUsd"`
	ProfitFactor float64 `json:"profitFactor,omitempty"`
	Anonymized   bool    `json:"anonymized"`
	GeneratedAt  int64   `json:"generatedAt"`
}

// ProofReceipts bundles optional verifiable QuantLab 4-Gate and anonymized Paper Journal receipts.
type ProofReceipts struct {
	QuantLab4Gate *QuantLab4GateProof `json:"quantlab4Gate,omitempty"`
	PaperJournal  *PaperJournalProof  `json:"paperJournal,omitempty"`
}

// InstallBindings supplies user-chosen non-custodial overrides during Hub workflow "Bind & Review".
// Installed workflows ALWAYS start in Paper + Draft + Manual + Tainted mode regardless of bindings.
type InstallBindings struct {
	Venue           string  `json:"venue,omitempty"`
	Symbol          string  `json:"symbol,omitempty"`
	MaxSpendUSD     float64 `json:"maxSpendUsd,omitempty"`
	DailyLossCapUSD float64 `json:"dailyLossCapUsd,omitempty"`
}

// ExtractWorkflowMetadata deterministically derives portable Binding Slots and Capability Badges from a Task DAG.
func ExtractWorkflowMetadata(execMode, defaultVenue, attachedScriptID string, g *tasks.WorkflowGraph) (WorkflowBindingSlots, WorkflowCapabilities) {
	venueSet := map[string]struct{}{}
	feedSet := map[string]struct{}{}
	scriptSet := map[string]struct{}{}
	subtypeSet := map[string]struct{}{}

	if v := strings.ToLower(strings.TrimSpace(defaultVenue)); v != "" {
		venueSet[v] = struct{}{}
	}
	if sid := strings.TrimSpace(attachedScriptID); sid != "" {
		scriptSet[sid] = struct{}{}
	}

	usesAI := strings.EqualFold(strings.TrimSpace(execMode), string(tasks.ExecAI)) ||
		strings.EqualFold(strings.TrimSpace(execMode), string(tasks.ExecHybrid))
	requiresRuleAudit := false
	hasStoryRiskCap := false
	nodeCount := 0

	if g != nil {
		nodeCount = len(g.Nodes)
		for _, n := range g.Nodes {
			sub := strings.ToLower(strings.TrimSpace(n.Subtype))
			if sub != "" {
				subtypeSet[sub] = struct{}{}
			}
			if n.Kind == tasks.NodeKindAIGovernor {
				if !strings.EqualFold(strings.TrimSpace(execMode), string(tasks.ExecStandalone)) {
					usesAI = true
				}
			}
			if n.Config != nil {
				if vRaw, ok := n.Config["venue"].(string); ok && strings.TrimSpace(vRaw) != "" {
					venueSet[strings.ToLower(strings.TrimSpace(vRaw))] = struct{}{}
				}
				if sRaw, ok := n.Config["scriptId"].(string); ok && strings.TrimSpace(sRaw) != "" {
					scriptSet[strings.TrimSpace(sRaw)] = struct{}{}
				}
			}
			switch sub {
			case tasks.SubtypeNewsEvent, tasks.SubtypeStoryCluster, "world_intel", tasks.SubtypeNewsGate:
				feedSet["news_wire"] = struct{}{}
				hasStoryRiskCap = true
			case tasks.SubtypePredictionShift, tasks.SubtypePredictionBook:
				feedSet["prediction_odds"] = struct{}{}
			case tasks.SubtypePolymarketOrder:
				venueSet["polymarket"] = struct{}{}
				feedSet["prediction_odds"] = struct{}{}
				requiresRuleAudit = true
				hasStoryRiskCap = true
			case tasks.SubtypeRiskAction:
				hasStoryRiskCap = true
			case tasks.SubtypeOrderflowConfirm, "orderflow_composite", "liquidation_feed":
				feedSet["orderflow"] = struct{}{}
			case "market_candle", "tpo_profile":
				feedSet["market_candles"] = struct{}{}
			case "wen_round", "wen_mine":
				feedSet["wen_round"] = struct{}{}
				venueSet["solana"] = struct{}{}
			}
		}
	}

	venues := sortedKeys(venueSet)
	feeds := sortedKeys(feedSet)
	scripts := sortedKeys(scriptSet)
	subtypes := sortedKeys(subtypeSet)

	aiReq := "none"
	if usesAI {
		if strings.EqualFold(strings.TrimSpace(execMode), string(tasks.ExecAI)) {
			aiReq = "required"
		} else {
			aiReq = "optional"
		}
	}

	slots := WorkflowBindingSlots{
		Venues:  venues,
		Feeds:   feeds,
		Scripts: scripts,
		AI:      aiReq,
	}
	caps := WorkflowCapabilities{
		UsesAI:            usesAI,
		DeterministicOnly: !usesAI,
		Venues:            venues,
		Subtypes:          subtypes,
		NodeCount:         nodeCount,
		RequiresRuleAudit: requiresRuleAudit,
		HasStoryRiskCap:   hasStoryRiskCap,
	}
	return slots, caps
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ReplayCompatibility concerns the closed-bar Paper route only. No provider,
// account, script store or market service is opened to classify a catalog.
type ReplayCompatibility struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

func replayCompatibility(pkg Package, bindings *InstallBindings) *ReplayCompatibility {
	if pkg.Kind != KindTaskFlow {
		return nil
	}
	if !pkg.Verified || pkg.PayloadSHA256 != HashPayload(pkg.Payload) {
		return &ReplayCompatibility{"unsupported", "Verify this workflow version before review"}
	}
	draft, err := taskFlowDraft(pkg, bindings)
	if err != nil || tasks.NormalizeAndValidate(&draft) != nil {
		return &ReplayCompatibility{"unsupported", "Workflow draft failed validation"}
	}
	plan, err := draft.PaperReplayPlan()
	switch {
	case err != nil:
		return &ReplayCompatibility{"unsupported", err.Error()}
	case plan.Setup != "":
		return &ReplayCompatibility{"setup_required", plan.Setup}
	case len(plan.ScriptIDs) > 0:
		return &ReplayCompatibility{"setup_required", "Verify the referenced strategy scripts locally"}
	default:
		return &ReplayCompatibility{"ready_for_review", "Replay requires fresh market data and owner review"}
	}
}
