package tradeexec

import (
	"github.com/fased-ai/fased-app/internal/trade"
	"testing"
)

func TestWalletActorExclusive(t *testing.T) {
	for _, q := range []trade.OrderRequest{{Mode: trade.ModeBot, BotID: "b", AgentID: "a"}, {Mode: trade.ModeBot, AgentID: "a"}, {Mode: trade.ModeAIAgent, AgentID: "a", BotID: "b"}} {
		if _, _, err := swapAuthority(t.Context(), q); err == nil {
			t.Error("ambiguous swap actor")
		}
	}
}
