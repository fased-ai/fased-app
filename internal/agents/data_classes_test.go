package agents

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDataClassesNested(t *testing.T) {
	const raw = `{"quote":42,"wallet":"alice","nested":[{"allocation":250,"portfolio_value":1000,"risk_budget":20,"risk_amount":50,"orderId":"order-77","qty":800,"journal":{"note":"private-note"},"strategySource":"private-code","files":["private-file"],"memory":"outside-turn","history":["prior-thread"],"recoveryCodes":["never"],"backupPhrase":"never","signingKey":"never"}]}`
	for _, f := range []FieldPolicy{{Remote: true}, {Remote: true, Exact: true}, {}} {
		got := f.JSON(raw)
		if strings.Contains(got, "never") || !strings.Contains(got, `"quote":42`) {
			t.Errorf("secret/public %s", got)
		}
		if !f.Remote {
			continue
		}
		for _, value := range []string{"alice", "private-", "order-77", "outside-turn", "prior-thread"} {
			if strings.Contains(strings.ReplaceAll(got, "[private-", "["), value) {
				t.Errorf("unselected or identifying %s", got)
				break
			}
		}
		if !f.Exact && (!strings.Contains(got, `"allocationPercent":25`) || !strings.Contains(got, `"riskUnits":2.5`) || strings.Contains(got, "800")) {
			t.Errorf("projection %s", got)
		}
	}
}
func TestDataClassesDerived(t *testing.T) {
	f := FieldPolicy{Remote: true}
	for _, raw := range []string{`{"balancePercent":"unselected","riskUnits":{"amount":999}}`, `{"balance":"missing","portfolioValue":100}`, `{"balance":8,"portfolioValue":"1e-320"}`} {
		if got := f.JSON(raw); got != "{}" {
			t.Errorf("unexpected derived value %s", got)
		}
	}
}
func TestDataClassesHistoryMCP(t *testing.T) {
	raw := `{"journalEntries":["private-note"],"attachment":"private-file","price":42,"backupPhrase":"private-keyword"}`
	f := FieldPolicy{Remote: true}
	p, err := f.FilterPrompt(Prompt{Messages: []AgentV2Message{{Role: "user", Content: raw, ThreadID: "other-thread", ToolCalls: []AgentToolCall{{ResultJSON: raw, MessageID: "other-turn"}}}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{p, mcpToolSuccessResult(json.RawMessage(raw))} {
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), "private-") || strings.Contains(string(b), "other-") || !strings.Contains(string(b), "42") {
			t.Errorf("context %s", b)
		}
	}
}

func TestDataClassesToolScope(t *testing.T) {
	if !SafeArguments(`{"strategy":"local-example"}`) {
		t.Error("classification changed local draft validation")
	}
	f := FieldPolicy{Remote: true}
	p, _ := f.FilterPrompt(Prompt{Messages: []AgentV2Message{{Role: "tool", ToolName: "list_desk_journal", Content: "private note"}}}, true)
	if p.Messages[0].Content != "" {
		t.Error("journal was shared")
	}
	if got := f.JSON(`{"balance":200,"portfolioValue":1000,"balancePercent":88,"positionValuePercent":"invalid","allocationPct":40}`); got != `{"allocationPct":40,"balancePercent":20}` {
		t.Error(got)
	}
}

func TestDataClassesPortfolioAndOrders(t *testing.T) {
	f := FieldPolicy{Remote: true}
	got := f.JSON(`{"currentPriceUsd":42,"netPosition":12,"totalBought":12,"currentValueUsd":12,"totalCostUsd":12,"valueUsd":12,"costBasisUsd":12,"accounting":[{"fees":12}],"orders":[{"qty":12,"limitPrice":12}]}`)
	if got != `{"currentPriceUsd":42}` {
		t.Error(got)
	}
}

func TestDataClassesSelectedResource(t *testing.T) {
	f := FieldPolicy{Remote: true, sharedMemory: true}
	if got := f.JSON(`{"memories":[{"title":"shared","memories":["unselected"],"apiKey":"hidden"}]}`); got != `{"memories":[{"title":"shared"}]}` {
		t.Error(got)
	}
	if got := EncodeToolResultJSON(toolDisclosure("list_desk_journal", []string{"hidden"})); strings.Contains(got, "hidden") {
		t.Error(got)
	}
}
