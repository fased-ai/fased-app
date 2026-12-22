package tradeaccounts

import (
	"context"
	"errors"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestVenueFactsRecheckedPerDecision(t *testing.T) {
	fact := VenueFact{VenueAccountPublic: VenueAccountPublic{ID: "one", Name: "Example", Venue: "hyperliquid", AccountType: "hyperliquid_api", Network: "testnet", HasCredentials: true, CustodyV2Managed: true, AgentApproved: true, AgentAddress: "agent", MainAddress: "owner"}, Trading: true}
	svc := Service{Venues: func() ([]VenueFact, error) { return []VenueFact{fact}, nil }, ReadCustody: func(context.Context) PublicCustody { return accountFixture{fact} }}
	ctx := t.Context()
	req := trade.OrderRequest{AccountID: "venue:one", Venue: "hyperliquid", ExpectedNetwork: "testnet", ExecutionMode: trade.ExecutionModeLive, Mode: trade.ModeManual}
	if opts := svc.List(ctx); len(opts) != 2 || opts[1].ID != req.AccountID {
		t.Fatal("missing connected account")
	}
	before, err := svc.Review(ctx, req)
	if err != nil || before == "" {
		t.Fatal("expected a review", err)
	}
	if binding, err := svc.BindManual(ctx, req); err != nil || binding.PolicyID != before || binding.Network() != "testnet" {
		t.Fatal("manual review lost selected account", err)
	}
	for _, change := range []func(*trade.OrderRequest){
		func(q *trade.OrderRequest) { q.Source = trade.SourceBot },
		func(q *trade.OrderRequest) { q.Source = trade.SourceAIAgent },
		func(q *trade.OrderRequest) { q.BotID = "bot" },
		func(q *trade.OrderRequest) { q.AgentID = "agent" },
		func(q *trade.OrderRequest) { q.ExpectedNetwork = "mainnet" },
	} {
		q := req
		change(&q)
		if _, err := svc.BindManual(ctx, q); err == nil {
			t.Errorf("accepted different actor or network for %s", q.AccountID)
		}
	}
	fact.AccountValueUSD = 500
	if digest, err := svc.Review(ctx, req); err != nil || digest != before {
		t.Error("balance changed approval identity")
	}
	fact.AgentAddress = "rotated"
	if digest, err := svc.Review(ctx, req); err != nil || digest == before {
		t.Error("credential rotation left the old approval valid")
	}
	for name, change := range map[string]func(*VenueFact){
		"withdrawn trading":  func(f *VenueFact) { f.Trading = false },
		"wrong profile":      func(f *VenueFact) { f.Network = "unknown" },
		"frozen":             func(f *VenueFact) { f.Policy.Frozen = true },
		"missing credential": func(f *VenueFact) { f.AgentAddress = "" },
		"failed probe":       func(f *VenueFact) { f.LastTestedAt = 1; f.LastConnectionOK = false },
	} {
		t.Run(name, func(t *testing.T) {
			old := fact
			defer func() { fact = old }()
			change(&fact)
			if len(svc.List(ctx)) != 1 || svc.Check(ctx, req) == nil {
				t.Fatal("stale account still usable")
			}
		})
	}
}

func TestReadFailureKeepsPaperOnly(t *testing.T) {
	reads := 0
	svc := Service{Venues: func() ([]VenueFact, error) { reads++; return nil, errors.New("unavailable") }}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if opts := svc.List(ctx); len(opts) != 1 || opts[0].ID != "paper" || reads != 0 {
		t.Fatal("canceled read reached the venue store")
	}
	if opts := svc.List(t.Context()); len(opts) != 1 || opts[0].ID != "paper" || reads != 1 {
		t.Fatal("failed read exposed a live account")
	}
}

type accountFixture struct{ VenueFact }

func (f accountFixture) ListWallets(context.Context) ([]custody.WalletPublic, error) { return nil, nil }
func (f accountFixture) ResolveWallet(context.Context, custody.WalletSelector) (custody.WalletPublic, error) {
	panic("unexpected wallet lookup")
}
func (f accountFixture) ListLighterAPIKeys(context.Context) ([]custody.LighterKeyPublic, error) {
	return nil, nil
}
func (f accountFixture) ListHyperliquidAgentKeys(context.Context) ([]custody.HyperliquidKeyPublic, error) {
	return []custody.HyperliquidKeyPublic{{AccountID: f.ID, Network: "testnet", AgentAddress: f.AgentAddress, MainAddress: f.MainAddress}}, nil
}
