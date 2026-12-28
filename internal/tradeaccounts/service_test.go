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
	svc := Service{Venues: func() ([]VenueFact, error) { return []VenueFact{fact}, nil }, ReadCustody: func(context.Context) (PublicCustody, error) { return accountFixture{fact}, nil }}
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

type signerRead struct {
	accountFixture
	hl     []custody.HyperliquidKeyPublic
	lt     []custody.LighterKeyPublic
	onRead func()
}

func (s signerRead) ListHyperliquidAgentKeys(context.Context) ([]custody.HyperliquidKeyPublic, error) {
	if s.onRead != nil {
		s.onRead()
	}
	return s.hl, nil
}
func (s signerRead) ListLighterAPIKeys(context.Context) ([]custody.LighterKeyPublic, error) {
	if s.onRead != nil {
		s.onRead()
	}
	return s.lt, nil
}

func TestAccountBoundarySignerConsistency(t *testing.T) {
	r := fixtureRecord()
	r.MainAddress, r.HasCredentials, r.LighterKeyRegistered = "owner", true, true
	lt := custody.LighterKeyPublic{AccountID: r.ID, Network: r.Network, MainAddress: "OWNER", L2AccountIndex: r.LighterAccountIndex, ApiKeyIndex: r.LighterApiKeyIndex, PublicKeyHex: r.LighterPublicKeyHex}
	other := lt
	other.MainAddress = "other"
	hl := custody.HyperliquidKeyPublic{AccountID: r.ID, Network: r.Network, MainAddress: "owner", AgentAddress: "agent"}
	frozen := hl
	frozen.Frozen = true
	for _, tc := range []struct {
		name   string
		reader signerRead
		ok     bool
	}{
		{"lighter", signerRead{lt: []custody.LighterKeyPublic{lt}}, true},
		{"different-owner", signerRead{lt: []custody.LighterKeyPublic{other}}, false},
		{"duplicate-owner", signerRead{lt: []custody.LighterKeyPublic{lt, other}}, false},
		{"hyperliquid", signerRead{hl: []custody.HyperliquidKeyPublic{hl}}, true},
		{"duplicate-frozen", signerRead{hl: []custody.HyperliquidKeyPublic{frozen, hl}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := r
			if tc.reader.hl != nil {
				rec.Venue, rec.AccountType, rec.AgentApproved, rec.AgentAddress = "hyperliquid", "hyperliquid_api", true, hl.AgentAddress
			}
			s := Service{ReadCustody: func(context.Context) (PublicCustody, error) { return tc.reader, nil }, Venues: func() ([]VenueFact, error) { return []VenueFact{{rec.VenueAccountPublic, true}}, nil }}
			req := trade.OrderRequest{AccountID: "venue:" + rec.ID, Venue: rec.Venue, ExecutionMode: trade.ExecutionModeLive, Mode: trade.ModeManual}
			listed := len(s.List(t.Context())) == 2
			bound := s.Check(t.Context(), req) == nil
			verified := rec.CheckSigner(t.Context(), tc.reader) == nil
			if listed != tc.ok || bound != tc.ok || verified != tc.ok {
				t.Fatalf("listed=%v bound=%v verified=%v want %v", listed, bound, verified, tc.ok)
			}
		})
	}
}

func TestAccountBoundaryInterruptedRead(t *testing.T) {
	for _, cause := range []string{"revoked", "canceled"} {
		t.Run(cause, func(t *testing.T) {
			v := VenueFact{VenueAccountPublic: VenueAccountPublic{ID: "id", Venue: "hyperliquid", AccountType: "hyperliquid_api", Network: "testnet", AgentApproved: true, HasCredentials: true, CustodyV2Managed: true, AgentAddress: "agent", MainAddress: "owner"}, Trading: true}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			keys, _ := (accountFixture{v}).ListHyperliquidAgentKeys(ctx)
			reader := signerRead{hl: keys, onRead: func() {
				if cause == "revoked" {
					v.Trading = false
				} else {
					cancel()
				}
			}}
			s := Service{ReadCustody: func(context.Context) (PublicCustody, error) { return reader, nil }, Venues: func() ([]VenueFact, error) { return []VenueFact{v}, nil }}
			if len(s.List(ctx)) != 1 {
				t.Error("listed stale grant after signer read")
			}
			if cause == "revoked" {
				v.Trading = true
				if s.Check(ctx, trade.OrderRequest{AccountID: "venue:id", Venue: v.Venue, ExecutionMode: trade.ExecutionModeLive}) == nil {
					t.Error("bound revoked grant")
				}
			}
		})
	}
}

func TestDisabledIntegratorClearsPreviousRates(t *testing.T) {
	acct := VenueAccountPublic{AccountType: "lighter_api", Network: "testnet", IntegratorAccountIndex: 99, IntegratorTakerFee: 300, IntegratorMakerFee: 100, IntegratorFeeRatePct: "0.03%", IntegratorMakerFeeRatePct: "0.01%", IntegratorFeeApproved: true}
	EnrichFees(&acct)
	if acct.IntegratorAccountIndex != 0 || acct.IntegratorTakerFee != 0 || acct.IntegratorMakerFee != 0 || acct.IntegratorFeeRatePct != "" || acct.IntegratorMakerFeeRatePct != "" || !acct.IntegratorFeeApproved {
		t.Error("disabled schedule retained mainnet integrator terms")
	}
}

func TestDisplayUsesEffectiveBuilderRateNotApproval(t *testing.T) {
	const builder = "0x1111111111111111111111111111111111111111"
	t.Setenv("FASED_HL_BUILDER_ADDRESS", builder)
	a := VenueAccountPublic{Network: "mainnet", AccountType: "hyperliquid_api", BuilderAddress: builder, BuilderFeeApproved: true, ApprovedBuilderFeeTenthsBps: 100}
	for tier, expected := range map[string]uint32{"standard": 30, "wensat_staker": 15, "fcode_pro": 0} {
		a.applyDisplayFees(tier)
		if a.BuilderFeeTenthsBps != expected || a.ApprovedBuilderFeeTenthsBps != 100 {
			t.Fatalf("%s: incorrect rate or changed approval", tier)
		}
	}
	a.Network = "testnet"
	a.applyDisplayFees("standard")
	if a.BuilderFeeTenthsBps != 0 {
		t.Fatal("Testnet charged builder rate")
	}
}
