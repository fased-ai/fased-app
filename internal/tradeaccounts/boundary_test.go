package tradeaccounts

import (
	"context"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestAccountBoundaryAmbiguity(t *testing.T) {
	v := VenueFact{VenueAccountPublic: VenueAccountPublic{ID: "id", AccountType: "hyperliquid_api", Venue: "hyperliquid", Network: "testnet", HasCredentials: true, CustodyV2Managed: true, AgentApproved: true, AgentAddress: "agent", MainAddress: "owner"}, Trading: true}
	facts := []VenueFact{v, v}
	svc := Service{ReadCustody: func(context.Context) (PublicCustody, error) { return accountFixture{v}, nil }, Venues: func() ([]VenueFact, error) { return facts, nil }}
	req := trade.OrderRequest{AccountID: "venue:id", Venue: "hyperliquid", ExecutionMode: "live", Mode: trade.ModeManual}
	if len(svc.List(t.Context())) != 1 || svc.Check(t.Context(), req) == nil {
		t.Error("ambiguous wallet appears or executes")
	}
	facts = facts[:1]
	req.Mode = "unknown"
	if svc.Check(t.Context(), req) == nil {
		t.Error("unknown actor treated as manual")
	}
}

type walletFacts struct {
	accountFixture
	wallet   custody.WalletPublic
	resolved custody.WalletPublic
}

func (f walletFacts) ListWallets(context.Context) ([]custody.WalletPublic, error) {
	return []custody.WalletPublic{f.wallet}, nil
}
func (f walletFacts) ResolveWallet(context.Context, custody.WalletSelector) (custody.WalletPublic, error) {
	return f.resolved, nil
}

func TestAccountBoundarySolana(t *testing.T) {
	w := custody.WalletPublic{ID: "id", Handle: "@wallet:id", Role: custody.RoleTrading, Custody: custody.CustodyNativeSigner, PublicKey: "original"}
	w.RPC.Cluster = "mainnet-beta"
	w.Connections.AllowTradeManual = true
	f := walletFacts{wallet: w, resolved: w}
	allowed := false
	svc := Service{ReadCustody: func(context.Context) (PublicCustody, error) { return f, nil }, LiveCustody: func() bool { return allowed }}
	req := trade.OrderRequest{AccountID: w.Handle, Venue: "solana", Mode: trade.ModeManual, ExecutionMode: "live", ExpectedNetwork: w.RPC.Cluster}
	if len(svc.List(t.Context())) != 1 || svc.Check(t.Context(), req) == nil {
		t.Error("locked Mainnet available")
	}
	allowed = true
	if len(svc.List(t.Context())) != 2 || svc.Check(t.Context(), req) != nil {
		t.Fatal("authorized wallet missing")
	}
	for _, role := range []string{custody.RoleWatch, custody.RoleVault, custody.RoleMining} {
		f.wallet.Role = role
		f.resolved = f.wallet
		if svc.Check(t.Context(), req) == nil || len(svc.List(t.Context())) != 1 {
			t.Errorf("selected %s wallet authorized trade", role)
		}
	}
	f.wallet = w
	f.resolved = w
	f.resolved.RPC.GenesisHash = "substituted"
	if svc.Check(t.Context(), req) == nil {
		t.Error("resolver substituted genesis")
	}
	f.resolved = w
	f.resolved.RPC.Cluster = "devnet"
	if svc.Check(t.Context(), req) == nil {
		t.Error("resolver substituted cluster")
	}
	f.resolved = w
	f.resolved.PublicKey = "changed"
	if svc.Check(t.Context(), req) == nil {
		t.Error("resolver substituted public key")
	}
}

func BenchmarkAccountDiscovery(b *testing.B) {
	v := VenueFact{VenueAccountPublic: VenueAccountPublic{ID: "id", AccountType: "hyperliquid_api", Venue: "hyperliquid", Network: "testnet", HasCredentials: true, CustodyV2Managed: true, AgentApproved: true, AgentAddress: "agent", MainAddress: "owner"}, Trading: true}
	svc := Service{ReadCustody: func(context.Context) (PublicCustody, error) { return accountFixture{v}, nil }, Venues: func() ([]VenueFact, error) { return []VenueFact{v}, nil }}
	b.ReportAllocs()
	for b.Loop() {
		if len(svc.List(b.Context())) != 2 {
			b.Fatal("missing account")
		}
	}
}

func TestVenueActivationRequiresGrant(t *testing.T) {
	for _, network := range []string{"mainnet", "", "other"} {
		v := VenueAccountPublic{Network: network}
		if v.CheckLiveEnabled() == nil || v.ValidateOrder(trade.OrderRequest{Mode: trade.ModeManual}, 1) == nil {
			t.Errorf("network %q eligible without explicit activation", network)
		}
	}
}

func TestSpotOnlyEligibility(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		rec := VenueAccountPublic{Venue: venue, Network: "testnet", Policy: VenueAccountPolicy{SpotOnly: true}}
		check := func(symbol string) error {
			return rec.ValidateOrder(trade.OrderRequest{Mode: trade.ModeManual, Symbol: symbol, Leverage: 1}, 100)
		}
		if check("ETH/USDC") != nil || check("ETH") == nil || check("ETH/") == nil || check("ETH/ETH") == nil {
			t.Errorf("%s spot classification", venue)
		}
	}
}

func TestPaperBindingRequiresReviewedPolicy(t *testing.T) {
	for _, policy := range []string{"", "paper", "previous-live-policy"} {
		b, err := (Service{}).Bind(t.Context(), trade.OrderRequest{AccountID: "paper", ExecutionMode: trade.ExecutionModePaper, ExpectedPolicy: policy})
		if policy == "previous-live-policy" {
			if err == nil || b.PolicyID != "" {
				t.Fatal("paper accepted a mismatched prior policy")
			}
		} else if err != nil || b.PolicyID != "paper" {
			t.Fatal(policy, b, err)
		}
	}
}

func TestPermissionActorAtVenue(t *testing.T) {
	v := VenueAccountPublic{Network: "testnet", Policy: VenueAccountPolicy{AllowTasks: true, ApprovalMode: custody.ApprovalBoundedAuto, MaxOrderUSD: 10, MaxDailyVolumeUSD: 15}}
	q := trade.OrderRequest{Mode: trade.ModeBot, BotID: "approved"}
	if err := v.ValidateOrder(q, 1); err != nil {
		t.Fatal(err)
	}
	q.AgentID = "another"
	if v.ValidateOrder(q, 1) == nil {
		t.Fatal("ambiguous actor admitted")
	}
}
