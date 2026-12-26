package tradeaccounts

import (
	"context"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
	"testing"
)

func TestWalletAccessBoundActor(t *testing.T) {
	w := custody.WalletPublic{ID: "a", Handle: "@wallet:a", Role: custody.RoleAgent, Custody: custody.CustodyNativeSigner, PublicKey: "public"}
	w.RPC.Cluster = "devnet"
	w.Policy.ApprovalMode = custody.ApprovalBoundedAuto
	w.Policy.Operations = []string{"jupiter.swap"}
	w.Policy.AutoApproveMaxUSD = 10
	w.Connections.AllowTradeBots = true
	w.Connections.AllowedVenues = []string{"solana"}
	w.Connections.AgentIDs = []string{"agent"}
	w.Connections.SkillGrants = []custody.SkillGrant{{SkillID: "task", Actions: []string{"jupiter.swap"}, ScheduledAllowed: true, MaxPerTxUSD: 5}}
	s := Service{ReadCustody: func(context.Context) (PublicCustody, error) { return walletFacts{wallet: w, resolved: w}, nil }}
	q := trade.OrderRequest{AccountID: w.Handle, Venue: "solana", Symbol: "SOL/USDC", ExecutionMode: "live", ExpectedNetwork: "devnet", Mode: trade.ModeBot, BotID: "task", Quantity: 1, EntryPrice: 5}
	check := func(q trade.OrderRequest, want bool) {
		t.Helper()
		if (s.Check(t.Context(), q) == nil) != want {
			t.Errorf("unexpected access mode %s task %q agent %q price %v", q.Mode, q.BotID, q.AgentID, q.EntryPrice)
		}
	}
	check(q, true)
	for _, change := range []func(*trade.OrderRequest){
		func(r *trade.OrderRequest) { r.BotID = "other" }, func(r *trade.OrderRequest) { r.AgentID = "agent" }, func(r *trade.OrderRequest) { r.BotID = "" }, func(r *trade.OrderRequest) { r.EntryPrice = 5.01 }, func(r *trade.OrderRequest) { r.ExpectedNetwork = "mainnet-beta" },
	} {
		r := q
		change(&r)
		check(r, false)
	}
	q.Mode, q.AgentID, q.BotID = trade.ModeAIAgent, "agent", ""
	check(q, true)
	w.Connections.AgentIDs = append(w.Connections.AgentIDs, "second")
	reviewed, err := s.Review(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	changed := q
	changed.ExpectedPolicy = reviewed
	changed.AgentID = "second"
	check(changed, false)
	changed = q
	changed.ExpectedPolicy = reviewed
	changed.Symbol = "SOL/OTHER"
	check(changed, false)
	q.AgentID = "other"
	check(q, false)
	q.AgentID = "agent"
	q.EntryPrice = 11
	check(q, false)
	q.EntryPrice = 5
	w.Policy.ApprovalMode = custody.ApprovalSemiAuto
	check(q, false)
}
