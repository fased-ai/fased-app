package hub

import (
	"encoding/json"
	"fmt"

	"github.com/fased-ai/fased-app/internal/tasks"
)

// paperExamples returns unsigned local templates for the existing seed signer.
func paperExamples() []Package {
	const amount = 25
	example := func(id, venue, symbol, side string) Package {
		name := fmt.Sprintf("Paper training · Always %s $%d of %s", side, amount, symbol)
		description := fmt.Sprintf("Training only. After each successful 5-minute candle read, simulate a market %s of $%d of %s on %s regardless of price.", side, amount, symbol, venue)
		flow := TaskFlowPayload{
			SchemaVersion: 2, Name: name, GoalDomain: "trading", GoalObjective: description,
			ScheduleKind: "interval", IntervalSec: 300, ExecMode: "standalone", Venue: venue, Symbol: symbol,
			Constraints: &tasks.TaskConstraints{MaxSpendUSD: amount},
			WorkflowGraph: &tasks.WorkflowGraph{
				Version: 1, Viewport: tasks.WorkflowViewport{Zoom: 1},
				Nodes: []tasks.WorkflowNode{
					{ID: "trigger", Kind: tasks.NodeKindTrigger, Subtype: "interval", Label: "Every 5 minutes", X: 40, Y: 60},
					{ID: "data", Kind: tasks.NodeKindData, Subtype: "market_candle", Label: symbol + " 5m", X: 360, Y: 60, Config: map[string]any{
						"venue": venue, "symbol": symbol, "interval": "5m",
					}},
					{ID: "action", Kind: tasks.NodeKindAction, Subtype: "trade_order", Label: fmt.Sprintf("Paper %s $%d", side, amount), X: 680, Y: 60, Config: map[string]any{
						"venue": venue, "symbol": symbol, "interval": "5m", "executionMode": "paper",
						"side": side, "notionalUsd": amount, "orderType": "market",
					}},
				},
				Edges: []tasks.WorkflowEdge{
					{ID: "e1", Source: "trigger", Target: "data", Condition: "on_success"},
					{ID: "e2", Source: "data", Target: "action", Condition: "on_success"},
				},
			},
		}
		payload, err := json.Marshal(flow)
		if err != nil {
			return Package{} // The seed verifier rejects an invalid template.
		}
		return Package{ID: id, Name: name, Description: description, AuthorName: "Fased", Kind: KindTaskFlow, Category: "trading", Version: "1.0.0", Payload: string(payload)}
	}
	return []Package{
		example("hub-paper-btc-buy", "hyperliquid", "BTC", "buy"),
		example("hub-paper-eth-sell", "lighter", "ETH", "sell"),
	}
}
