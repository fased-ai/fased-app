package tradeexec

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func orderPlan() trade.OrderPlan {
	return trade.OrderPlan{AccountID: "venue:one", ExecutionMode: "live", ExecutionNetwork: "testnet", Venue: "hyperliquid", VenueOrderID: "42", Symbol: "ETH", Side: "sell", Mode: trade.ModeManual}
}

func TestOrderBoundaryCancellation(t *testing.T) {
	ctx := t.Context()
	calls := 0
	c := Changes{Guard: func(context.Context) error { t.Fatal("new order gate in stop path"); return nil },
		CheckFreeze: func(context.Context) error { return nil },
		CancelHyperliquid: func(_ context.Context, target Target) error {
			i, p := target.HyperliquidCancel(hyperliquid.MarketMeta{Symbol: "ETH", AssetIndex: 4}, 120)
			if target.AccountID != "one" || p.VaultAddress != "vault" || i.Network != "testnet" || i.AssetIndex != 4 || i.OrderID != 42 || i.ExpiresAt != 180 {
				t.Fatal(i, p)
			}
			calls++
			return nil
		},
		CancelLighter: func(_ context.Context, target Target) error {
			a := tradeaccounts.VenueAccountPublic{ID: "one", Venue: "lighter", AccountType: "lighter_api", CustodyV2Managed: true, Network: "testnet", LighterAccountIndex: 7, LighterApiKeyIndex: 9}
			i, err := target.LighterCancel(a, lighter.MarketMeta{Symbol: "ETH", MarketID: 5}, "operation", 72, time.Unix(120, 0))
			if err != nil || i.OrderIndex != 42 || i.AccountIndex != 7 || i.ApiKeyIndex != 9 || i.Nonce != 72 || i.MarketIndex != 5 {
				t.Fatal(i, err)
			}
			a.LighterAccountIndex++
			if target.VerifyAccount(a, "") == nil {
				t.Fatal("stale account")
			}
			calls++
			return ErrCancelPending
		}}
	p := orderPlan()
	p.VaultAddress = "vault"
	if err := c.Cancel(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Venue, p.VaultAddress, p.VenueAccountIndex = "lighter", "", 7
	if !errors.Is(c.Cancel(ctx, p), ErrCancelPending) {
		t.Fatal("submission treated as terminal")
	}
	for _, change := range []func(*trade.OrderPlan){
		func(q *trade.OrderPlan) { q.VenueAccountIndex = 0 }, func(q *trade.OrderPlan) { q.ExecutionNetwork = "" }, func(q *trade.OrderPlan) { q.ExecutionMode = "paper" }, func(q *trade.OrderPlan) { q.VenueOrderID = "9223372036854775808" }, func(q *trade.OrderPlan) { q.AccountID = "venue:" }, func(q *trade.OrderPlan) { q.Venue = "solana" }, func(q *trade.OrderPlan) { q.VaultAddress = "unexpected" },
	} {
		q := p
		change(&q)
		if c.Cancel(ctx, q) == nil {
			t.Errorf("invalid plan accepted: %v", q)
		}
	}
	c.CheckFreeze = func(context.Context) error { return errors.New("frozen") }
	if c.Cancel(ctx, p) == nil || calls != 2 {
		t.Fatal("unverified cancellation reached adapter")
	}
}

type bothKeys struct{ reader }

func (bothKeys) ListLighterAPIKeys(context.Context) ([]custody.LighterKeyPublic, error) {
	return []custody.LighterKeyPublic{{AccountID: "one", Network: "testnet", MainAddress: "owner", PublicKeyHex: "key", L2AccountIndex: 7, ApiKeyIndex: 9}}, nil
}
func TestOrderBoundaryModify(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		t.Run(venue, func(t *testing.T) {
			p := orderPlan()
			p.Venue = venue
			p.TriggerPrice, p.TriggerIsMarket, p.TPSL, p.ReduceOnly = 12, true, "sl", true
			f := tradeaccounts.VenueFact{Trading: true, VenueAccountPublic: tradeaccounts.VenueAccountPublic{ID: "one", Venue: venue, Network: "testnet", AccountType: venue + "_api", AgentAddress: "agent", MainAddress: "owner", AgentApproved: true, CustodyV2Managed: true, HasCredentials: true}}
			if venue == "lighter" {
				p.VenueAccountIndex = 7
				f.LighterAccountIndex = 7
				f.LighterApiKeyIndex = 9
				f.LighterPublicKeyHex = "key"
				f.LighterKeyRegistered = true
			}
			c := Changes{Accounts: tradeaccounts.Service{ReadCustody: func(context.Context) (tradeaccounts.PublicCustody, error) { return bothKeys{}, nil }, Venues: func() ([]tradeaccounts.VenueFact, error) { return []tradeaccounts.VenueFact{f}, nil }},
				Guard: func(context.Context) error { return nil }, CheckRisk: func(_ context.Context, _ tradeaccounts.VenueAccountPublic, q trade.OrderRequest, value float64) error {
					if value != 24 || !q.ReduceOnly || q.Side != "sell" {
						t.Fatalf("risk lost terms %v", q)
					}
					return nil
				}}
			calls := 0
			revoke := false
			send := func(ctx context.Context, m Modification) (trade.LiveExecReceipt, error) {
				calls++
				if m.OrderID != 42 || m.Terms.Size != 2 || m.Terms.TPSL != "sl" {
					t.Fatal("lost terms")
				}
				if revoke {
					f.Trading = false
				}
				if venue == "hyperliquid" {
					if terms := m.hyperliquidTerms(); terms.Price != 0 || terms.TimeInForce != "Gtc" {
						t.Fatal("market trigger was priced like a limit")
					}
					pol := venuecrypto.HyperliquidPolicy{Network: "testnet"}
					i := venuecrypto.HyperliquidModifyIntent{OrderID: 41, Order: venuecrypto.HyperliquidOrderIntent{Network: "testnet"}}
					if m.VerifyHyperliquid(ctx, "one", pol, i) == nil {
						t.Fatal("wrong order")
					}
					i.OrderID = 42
					return trade.LiveExecReceipt{}, m.VerifyHyperliquid(ctx, "one", pol, i)
				}
				if m.Terms.Price != 12 || m.Terms.Size != 2 {
					t.Fatal("wrong Lighter limit")
				}
				i := &venuecrypto.LighterModifyIntent{Network: "testnet", AccountIndex: 7, ApiKeyIndex: 8, OrderIndex: 42}
				pol := venuecrypto.LighterPolicy{Network: "testnet"}
				if m.VerifyLighter(ctx, "one", pol, i) == nil {
					t.Fatal("wrong key")
				}
				i.ApiKeyIndex = 9
				return trade.LiveExecReceipt{}, m.VerifyLighter(ctx, "one", pol, i)
			}
			if venue == "hyperliquid" {
				c.ModifyHyperliquid = send
			} else {
				c.ModifyLighter = send
			}
			if _, err := c.Modify(t.Context(), p, 12, 2); err != nil {
				t.Fatal(err)
			}
			bad := p
			bad.ExecutionMode = "paper"
			if _, err := c.Modify(t.Context(), bad, 12, 2); err == nil {
				t.Fatal("paper modification")
			}
			if _, err := c.Modify(t.Context(), p, math.NaN(), 2); err == nil {
				t.Fatal("NaN price")
			}
			revoke = true
			if _, err := c.Modify(t.Context(), p, 12, 2); err == nil || calls != 2 {
				t.Fatalf("revoked during preparation calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestFinancialBoundaryStrategyReview(t *testing.T) {
	svc := VenueServices{}
	acct := tradeaccounts.VenueAccountPublic{Network: "testnet"}
	acct.Policy.MaxOrderUSD = 100
	q := trade.OrderRequest{Strategy: trade.StrategyGrid, Quantity: 2, GridLower: 40, GridUpper: 60}
	if review, err := svc.ReviewStrategy(t.Context(), acct, q, ManualOrder{}, nil, nil); err != nil || review != nil {
		t.Fatalf("scheduled review: %v %v", review, err)
	}
	q.GridUpper = 61
	if _, err := svc.ReviewStrategy(t.Context(), acct, q, ManualOrder{}, nil, nil); !errors.Is(err, trade.ErrRiskRejected) {
		t.Fatalf("over-limit grid: %v", err)
	}
	q.Strategy, q.Slices = trade.StrategyTWAP, 2
	r, err := svc.ReviewStrategy(t.Context(), acct, q, ManualOrder{Key: "review"}, func(_ context.Context, req ManualOrder) (OrderReview, error) {
		if req.Key != "review" || req.Terms.Quantity != 1 {
			t.Fatal("incorrect reviewed leg", req)
		}
		return OrderReview{ID: "first"}, nil
	}, nil)
	if err != nil || r == nil || r.ID != "first" {
		t.Fatal(r, err)
	}
}

func TestOrderBoundaryPreparation(t *testing.T) {
	q := trade.OrderRequest{Venue: "hyperliquid", Symbol: "ETH", Strategy: trade.StrategyTWAP, Quantity: 12, Slices: 3, Side: trade.SideBuy, EntryPrice: 16, VaultAddress: "vault", StopPrice: 11, TakeProfitLegs: []trade.TakeProfitLeg{{Price: 20, SizePct: 25}, {Price: 22, SizePct: 75}}}
	leg, b := FirstLeg(q, nil)
	if b == nil || len(b.Orders) != 4 || leg.Quantity != 4 || leg.Price != 0 || leg.Strategy != "market" || b.Grouping != "na" || b.Orders[1].Quantity != 1 || b.Orders[2].Quantity != 3 || !b.Orders[3].ReduceOnly || b.Orders[3].TPSL != "sl" || b.VaultAddress != "vault" {
		t.Fatal(leg, b)
	}
	q.Venue = "lighter"
	q.Strategy = trade.StrategyStopMarket
	leg, b = FirstLeg(q, nil)
	if b != nil || leg.TriggerPrice != 11 || !leg.TriggerIsMarket || leg.TPSL != "sl" || leg.VaultAddress != "" || leg.Price != 0 {
		t.Fatal("stop became attached leg")
	}
	q = trade.OrderRequest{Symbol: "USDC", Side: "buy", Quantity: 10}
	pair, err := SolanaPair(q, func(string) string { return onchain.USDC })
	if err != nil || pair.Input != onchain.SOL || pair.Output != onchain.USDC {
		t.Fatal(pair, err)
	}
	if got, e := pair.Amount(q, 1, func() float64 { return 100 }); e != nil || got != "0.100000" {
		t.Fatal(got, e)
	}
	if _, e := PrepareTriggerCancel(trade.SolanaTrigger{WalletID: "one", OnchainOrderPubkey: "o"}, custody.WalletPublic{ID: "other", PublicKey: "p"}); e == nil {
		t.Fatal("substituted wallet")
	}
}

func TestOrderBoundaryReviewKey(t *testing.T) {
	q := trade.OrderRequest{Venue: "lighter", Strategy: trade.StrategyIceberg, Quantity: 12, ClipSize: 2, PrepareID: "review1"}
	first, err := ReviewKey(q, "policy")
	if err != nil {
		t.Fatal(err)
	}
	q.PrepareID = "review2"
	if next, _ := ReviewKey(q, "policy"); next != first {
		t.Fatal("handle changed terms")
	}
	if next, _ := ReviewKey(q, "revoked"); next == first {
		t.Fatal("policy not bound")
	}
	q.Quantity = 13
	if next, _ := ReviewKey(q, "policy"); next == first {
		t.Fatal("later slices not bound")
	}
}

func TestOrderBoundaryBatch(t *testing.T) {
	var batch CancelBatch
	if err := json.Unmarshal([]byte(`{"cancels":[{"symbol":"ETH","orderId":22},{"symbol":"OTHER","orderId":23}]}`), &batch); err != nil {
		t.Fatal(err)
	}
	snap := lighter.NewMarketSnapshot("testnet", []lighter.MarketMeta{{Symbol: "ETH", MarketID: 1}})
	if _, err := batch.LighterMarkets(snap); err == nil {
		t.Fatal("partial batch for unknown market")
	}
	batch.Cancels[1].Symbol = "ETH"
	if got, err := batch.LighterMarkets(snap); err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	batch.Cancels[1].OrderID = math.MaxUint64
	if batch.Validate("lighter") == nil || batch.Validate("hyperliquid") != nil {
		t.Fatal("wrong order ID width")
	}
	if (CancelBatch{}).Validate("lighter") != nil || (CancelBatch{}).Validate("hyperliquid") == nil {
		t.Fatal("cancel all scope")
	}
	var changes ModifyBatch
	if err := json.Unmarshal([]byte(`{"modifies":[{"orderId":22,"order":{"symbol":"ETH","price":50,"size":2,"side":"buy"}}]}`), &changes); err != nil {
		t.Fatal(err)
	}
	hl := hyperliquid.MarketSnapshot{Network: "testnet", Markets: []hyperliquid.MarketMeta{{Symbol: "ETH", MarkPrice: "50", SzDecimals: 3}}}
	checked := 0
	guard := func(q trade.OrderRequest, value float64) error {
		checked++
		if value != 100 || q.Symbol != "ETH" {
			t.Fatal(q, value)
		}
		return nil
	}
	b, err := changes.PrepareHyperliquid(hl, "testnet", 1, 100, guard)
	if err != nil || len(b.Changes.Modifies) != 1 || b.Notional != 100000000 || checked != 1 {
		t.Fatal(b, err)
	}
	key := changes.ReviewKey()
	changes.PrepareID = "id"
	if changes.ReviewKey() != key {
		t.Fatal("changed key on retry")
	}
	changes.Modifies[0].Order.Side = "sell"
	if changes.ReviewKey() == key {
		t.Fatal("substituted batch accepted")
	}
	changes.Modifies = append(changes.Modifies, changes.Modifies[0])
	if _, err := changes.PrepareHyperliquid(hl, "testnet", 1, 100, guard); err == nil {
		t.Fatal("duplicate modification")
	}
}

func TestOrderBoundaryNativeOrders(t *testing.T) {
	a := tradeaccounts.VenueAccountPublic{Venue: "lighter", Network: "testnet", AccountType: "lighter_api", LighterAccountIndex: 7, LighterApiKeyIndex: 10}
	zero, later := uint64(0), uint64(90000)
	for _, tc := range []struct {
		at   *uint64
		want uint8
	}{{nil, venuecrypto.LighterCancelAllImmediate}, {&zero, venuecrypto.LighterCancelAllAbortScheduled}, {&later, venuecrypto.LighterCancelAllScheduled}} {
		got, err := LighterCancelAll(a, tc.at)
		if err != nil || got.TimeInForce != tc.want || got.AccountIndex != 7 || got.ApiKeyIndex != 10 {
			t.Fatal(got, err)
		}
	}
	q := TWAPTerms{Side: "buy", Symbol: "ETH", DurationMinutes: 10, Quantity: 2}
	d, err := q.PrepareHyperliquid(hyperliquid.MarketMeta{Symbol: "ETH", SzDecimals: 3, MarkPrice: "20"})
	if err != nil || d.Notional != 40000000 || d.Intent.Size != "2" || d.Intent.DurationMinutes != 10 {
		t.Fatal(d, err)
	}
	legs := OrderBatch{Grouping: "oco", Orders: []OrderTerms{{Symbol: "ETH", Price: 20, Quantity: 1, Side: "buy"}, {Symbol: "ETH", Price: 25, Quantity: 1, Side: "sell"}}}
	snap := lighter.NewMarketSnapshot("testnet", []lighter.MarketMeta{{MarketID: 1, Symbol: "ETH", MarkPrice: 20, SizeDecimals: 3, PriceDecimals: 2}, {MarketID: 2, Symbol: "BTC", MarkPrice: 20, SizeDecimals: 3, PriceDecimals: 2}})
	check := func(trade.OrderRequest, float64) error { return nil }
	var id int64
	next := func() int64 { id++; return id }
	b, err := legs.PrepareLighter(100, snap.FindBySymbol, next, check)
	if err != nil || len(b.Group) != 2 || b.GroupType != venuecrypto.LighterGroupingOCO || b.Notional != 45000000 {
		t.Fatal(b, err)
	}
	legs.Orders[1].Symbol = "BTC"
	if _, err := legs.PrepareLighter(100, snap.FindBySymbol, next, check); err == nil {
		t.Fatal("mixed-market OCO accepted")
	}
	legs.Grouping = "na"
	b, err = legs.PrepareLighter(100, snap.FindBySymbol, next, check)
	if err != nil || len(b.Group) != 0 || len(b.Params) != 2 {
		t.Fatal(b, err)
	}
}

func TestOrderBoundaryModifyReviewTerms(t *testing.T) {
	req := ModifyTerms{Symbol: "ETH", Side: "buy", Price: 20, Size: 1, Leverage: 2}
	key := LighterModifyKey("one", 42, req)
	for name, mutate := range map[string]func(*ModifyTerms){
		"reduce":   func(q *ModifyTerms) { q.ReduceOnly = true },
		"side":     func(q *ModifyTerms) { q.Side = "sell" },
		"trigger":  func(q *ModifyTerms) { q.TriggerIsMarket = true },
		"leverage": func(q *ModifyTerms) { q.Leverage++ },
		"vault":    func(q *ModifyTerms) { q.VaultAddress = "foreign" },
	} {
		other := req
		mutate(&other)
		if key == LighterModifyKey("one", 42, other) {
			t.Errorf("Lighter review reused after changing %s", name)
		}
	}
	req.Prepare = true
	req.PrepareID = "retry"
	if key != LighterModifyKey("one", 42, req) {
		t.Error("transport changed order binding")
	}
	m := lighter.MarketMeta{Symbol: "ETH", MarketID: 1, MarkPrice: 20, SizeDecimals: 3, PriceDecimals: 2}
	if _, err := ResolveLighterModify(m, req); err != nil {
		t.Fatal(err)
	}
	req.VaultAddress = "foreign"
	if _, err := ResolveLighterModify(m, req); err == nil {
		t.Error("Lighter modify silently dropped a Hyperliquid vault")
	}
	o := OrderTerms{Symbol: "ETH", Side: "buy", Price: 20, Quantity: 1, OrderType: "limit", ClientOrderID: "first"}
	first := HLOrderRequestFingerprint("one", HLPrepKindModify, 42, o)
	o.ClientOrderID = "second"
	if first == HLOrderRequestFingerprint("one", HLPrepKindModify, 42, o) {
		t.Error("Hyperliquid review reused across client IDs")
	}
	o.VaultAddress = "foreign"
	if _, err := ResolveLighterOrder(m, o, time.Now().UnixMilli(), 0); err == nil {
		t.Error("Lighter order silently dropped a Hyperliquid vault")
	}
}

func TestOrderBoundaryLighterVaultBatch(t *testing.T) {
	q := OrderBatch{VaultAddress: "other", Orders: []OrderTerms{{Symbol: "ETH", Side: "buy", OrderType: "limit", Price: 20, Quantity: 1}}}
	_, err := q.PrepareLighter(1, func(string) (lighter.MarketMeta, bool) {
		t.Error("foreign vault reached market lookup")
		return lighter.MarketMeta{}, false
	}, func() int64 { return 1 }, func(trade.OrderRequest, float64) error { return nil })
	if err == nil {
		t.Fatal("accepted vault")
	}
}

func TestOrderBoundaryLighterNoWildcardReview(t *testing.T) {
	now := time.Now()
	var p Preparations
	p.KeepLighter(now, &LighterAction{ID: "one", SessionHash: "s", AccountID: "a", Kind: LTPrepKindModify, ExpiresAt: now.Add(time.Minute), BindingDigest: "digest"})
	if _, ok := p.Lighter(now, "s", "a", "", "one", "digest", ""); ok {
		t.Fatal("missing operation matched a modify review")
	}
	if _, ok := p.Lighter(now, "s", "a", LTPrepKindModify, "one", "digest", ""); !ok {
		t.Fatal("specific operation missing")
	}
}

func TestOrderBoundaryLighterBatchReview(t *testing.T) {
	now := time.Now()
	a := LighterAdapter{VenueServices: &VenueServices{Now: func() time.Time { return now }, Reviews: &Preparations{}}}
	for _, kind := range []string{LTPrepKindBatchOrder, LTPrepKindGrouped, LTPrepKindModify} {
		q := OrderBatch{PrepareID: kind, Orders: []OrderTerms{{Symbol: "ETH", Price: 20}}}
		a.Reviews.KeepLighter(now, &LighterAction{ID: kind, SessionHash: "s", AccountID: "a", Kind: kind, BindingDigest: "digest", RequestFingerprint: Fingerprint("a", q.ReviewKey()), ExpiresAt: now.Add(time.Minute)})
		if _, ok := a.BatchReview("s", "a", q, "digest"); ok != (kind != LTPrepKindModify) {
			t.Fatalf("wrong operation %s", kind)
		}
		q.Orders[0].Price++
		if _, ok := a.BatchReview("s", "a", q, "digest"); ok {
			t.Fatal("stale batch price accepted")
		}
	}
}

type fundingWalletStub struct {
	custody.Backend
	w custody.EVMWalletPublic
}

func (b fundingWalletStub) GetEVMWallet(context.Context, string) (custody.EVMWalletPublic, error) {
	return b.w, nil
}
func (b fundingWalletStub) ListEVMWallets(context.Context) ([]custody.EVMWalletPublic, error) {
	return []custody.EVMWalletPublic{b.w}, nil
}
func TestWalletFundingDiscovery(t *testing.T) {
	b := fundingWalletStub{w: custody.EVMWalletPublic{ID: "id", Address: "0xabc", Role: custody.EVMRoleTrading, Custody: custody.EVMCustodyNativeSigner}}
	a := HyperliquidAdapter{VenueServices: &VenueServices{CustodyBackend: func() (custody.Backend, error) { return b, nil }}}
	for _, id := range []string{"", "id"} {
		b.w.Policy.Frozen = false
		if got, ok := a.findMatchingCustodyEVMWallet(t.Context(), id, b.w.Address); !ok || got != b.w.ID {
			t.Fatal("eligible wallet unavailable")
		}
		b.w.Policy.Frozen = true
		if _, ok := a.findMatchingCustodyEVMWallet(t.Context(), id, b.w.Address); ok {
			t.Error("frozen wallet selected for funding")
		}
	}
}

func TestVenueStreamReplacement(t *testing.T) {
	book := tradeaccounts.OpenBook(t.TempDir())
	svc := &VenueServices{Accounts: book, Closing: func() bool { return false }, ProviderFixture: func() bool { return true }, CustodyBackend: func() (custody.Backend, error) { return nil, errors.New("no signer") }}
	hl := HyperliquidAdapter{VenueServices: svc, Stage4HyperliquidClient: func(string) *hyperliquid.Client { return nil }}
	lt := LighterAdapter{VenueServices: svc}
	for _, venue := range []string{"lighter", "hyperliquid"} {
		r := tradeaccounts.Record{VenueAccountPublic: tradeaccounts.VenueAccountPublic{ID: venue, Venue: venue, AccountType: venue + "_api", Network: "testnet", MainAddress: "0x1111111111111111111111111111111111111111", LighterAccountIndex: 5, LighterApiKeyIndex: 2, LighterPublicKeyHex: "old", AgentAddress: "0x2222222222222222222222222222222222222222"}}
		if err := book.Add(r); err != nil {
			t.Fatal(err)
		}
		for pass := range 2 {
			if venue == "lighter" {
				_, stop, e := lt.SubscribeLighterUserStream(t.Context(), r.ID)
				if e != nil {
					t.Fatal(e)
				}
				defer stop()
				if pass == 0 {
					if _, e = book.RotateLighter(r, "new"); e != nil {
						t.Fatal(e)
					}
				}
			} else {
				_, stop, e := hl.SubscribeHyperliquidUserStream(t.Context(), r.ID, "")
				if e != nil {
					t.Fatal(e)
				}
				defer stop()
				if pass == 0 {
					if _, e = book.SetAgent(r, "0x3333333333333333333333333333333333333333"); e != nil {
						t.Fatal(e)
					}
				}
			}
		}
	}
	if len(lt.lighterUserStreams) != 2 || len(hl.hlUserStreams) != 2 {
		t.Fatalf("runner identity ignores key replacement: lighter=%d hl=%d", len(lt.lighterUserStreams), len(hl.hlUserStreams))
	}
}

func TestVenueRouteBinding(t *testing.T) {
	book := tradeaccounts.OpenBook(t.TempDir())
	off := func(context.Context) bool { return false }
	svc := &VenueServices{Accounts: book, IsGlobalKillActive: off, LoadedOrExistingTradeService: func() *trade.Service { return nil }, LiveCustodyEnabled: func() bool { return true }}
	hl := HyperliquidAdapter{VenueServices: svc, IsCustodyGlobalFrozen: off}
	lt := LighterAdapter{VenueServices: svc, IsExternalKillActiveForTrade: off}
	for _, venue := range []string{"hyperliquid", "lighter"} {
		for _, net := range []string{"testnet", "mainnet"} {
			id := venue + "-" + net
			r := tradeaccounts.Record{VenueAccountPublic: tradeaccounts.VenueAccountPublic{ID: id, Venue: venue, AccountType: venue + "_api", Network: net, CustodyV2Managed: true, LighterAccountIndex: 7, Policy: tradeaccounts.VenueAccountPolicy{LiveTradingEnabled: new(true)}}}
			if err := book.Add(r); err != nil {
				t.Fatal(err)
			}
			q := trade.OrderRequest{AccountID: "@venue:" + id, Venue: venue, ExpectedNetwork: net}
			q.ExpectedPolicy = "current"
			route, err := ResolveOrderRoute(t.Context(), &hl, &lt, q)
			if want, e := ReviewKey(q, q.ExpectedPolicy); e != nil || route.ReviewKey != want {
				t.Fatal("review detached from policy")
			}
			market := venue
			if net == "testnet" {
				market += "_testnet"
			}
			if err != nil || route.Action != venue+"-sign" || route.Account.ID != id || route.Market != market || route.Prepare == nil {
				t.Fatalf("wrong %s route %v", id, err)
			}
			_, action, e := KeysFor(&hl, &lt, r)
			if e != nil || action != venue+"-key" {
				t.Fatal("key scope", e)
			}
			for _, bad := range []trade.OrderRequest{{AccountID: q.AccountID, Venue: venue, ExpectedNetwork: "paper"}, {AccountID: "venue:missing", Venue: venue}, {AccountID: q.AccountID, Venue: "other"}, {AccountID: q.AccountID, Venue: map[string]string{"lighter": "hyperliquid", "hyperliquid": "lighter"}[venue]}} {
				if got, e := ResolveOrderRoute(t.Context(), &hl, &lt, bad); e == nil || got.Prepare != nil {
					t.Fatal("unbound review accepted", bad)
				}
			}
		}
	}
}

func TestVenueHTTPExpiredReview(t *testing.T) {
	book := tradeaccounts.OpenBook(t.TempDir())
	svc := &VenueServices{Accounts: book, Reviews: &Preparations{}, Now: time.Now}
	h := VenueRoutes{HL: &HyperliquidAdapter{VenueServices: svc}, LT: &LighterAdapter{VenueServices: svc}, Session: "session", Mutation: func(http.ResponseWriter, *http.Request, string, bool) bool { return true }, Owner: func(context.Context) bool { return true }}
	for _, v := range []string{"hyperliquid", "lighter"} {
		if err := book.Add(tradeaccounts.Record{VenueAccountPublic: tradeaccounts.VenueAccountPublic{ID: v, Venue: v, AccountType: v + "_api", Network: "testnet"}}); err != nil {
			t.Fatal(err)
		}
		paths := []string{"orders/batch", "isolated-margin", "twap"}
		if v == "hyperliquid" {
			paths = append(paths, "orders/batch-modify")
		}
		for _, path := range paths {
			rel := "venues/" + v + "/" + path
			t.Run(rel, func(t *testing.T) {
				proof := false
				h.Presented = func(_ *http.Request, token, action, id string) string {
					proof = token == "session-token" && action == v+"-sign" && id == v
					return ""
				}
				w := httptest.NewRecorder()
				req := httptest.NewRequest("POST", "/"+rel, strings.NewReader(`{"prepareId":"expired"}`))
				req.Header.Set("Content-Type", "application/json")
				if !h.Handle(w, req, "session-token", rel) || !proof || w.Code != 400 || !strings.Contains(w.Body.String(), "missing or expired") {
					t.Fatalf("wrong denial %d %q", w.Code, w.Body.String())
				}
			})
		}
	}
}

type accountReply func(*http.Request) (*http.Response, error)

func (f accountReply) ControlledFixture() bool                           { return true }
func (f accountReply) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAdapterBoundaryAccountReply(t *testing.T) {
	for _, tc := range []struct {
		name, reply   string
		ok, uncertain bool
	}{
		{"ack", `{"code":200,"tx_hash":"accepted"}`, true, false},
		{"empty", `{"code":200}`, false, true},
		{"malformed", `{"code":`, false, true},
		{"refusal", `{"code":400,"message":"denied"}`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clients := new(Clients)
			defer clients.Close()
			calls := 0
			err := clients.UseControlledLighter("testnet", accountReply(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Path != "/api/v1/sendTx" || r.FormValue("tx_type") != "8" || r.FormValue("tx_info") != "{}" || r.FormValue("price_protection") != "" {
					t.Fatal("wrong account transport")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.reply)), Request: r}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			hash, err := clients.SendLighterAccountTx(t.Context(), "testnet", 8, "{}")
			if calls != 1 || (err == nil) != tc.ok || (hash == "accepted") != tc.ok || errors.Is(err, trade.ErrExecutionUncertain) != tc.uncertain {
				t.Fatalf("calls=%d hash=%q err=%v", calls, hash, err)
			}
		})
	}
}

func TestAdapterBoundaryLighterDispatch(t *testing.T) {
	v := tradeaccounts.VenueFact{Trading: true, VenueAccountPublic: tradeaccounts.VenueAccountPublic{ID: "one", Venue: "lighter", Network: "testnet", AccountType: "lighter_api", HasCredentials: true, CustodyV2Managed: true, MainAddress: "owner", LighterKeyRegistered: true, LighterAccountIndex: 7, LighterApiKeyIndex: 9, LighterPublicKeyHex: "key"}}
	accounts := tradeaccounts.Service{ReadCustody: func(context.Context) (tradeaccounts.PublicCustody, error) { return bothKeys{}, nil }, Venues: func() ([]tradeaccounts.VenueFact, error) { return []tradeaccounts.VenueFact{v}, nil }}
	adapter := LighterAdapter{VenueServices: &VenueServices{TradeAccounts: func() tradeaccounts.Service { return accounts }}}
	q := trade.OrderRequest{AccountID: "venue:one", Venue: "lighter", ExecutionMode: "live", ExpectedNetwork: "testnet"}
	binding, err := accounts.Bind(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	prep := &LighterAction{ID: "prepared", AccountID: v.ID, Network: v.Network, IsFixture: true, Kind: LTPrepKindOrder, Policy: venuecrypto.LighterPolicy{Network: "testnet"}, OrderIntent: &venuecrypto.LighterOrderIntent{AccountIndex: 7, ApiKeyIndex: 9, Network: "testnet", ClientOrderIndex: 5}}
	ctx := WithPreparedLighterOrder(t.Context(), prep)
	send := func() error { _, err := adapter.Dispatch(ctx, Order{Request: q, Binding: binding}); return err }
	if err := send(); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*venuecrypto.LighterOrderIntent){func(i *venuecrypto.LighterOrderIntent) { i.AccountIndex++ }, func(i *venuecrypto.LighterOrderIntent) { i.ApiKeyIndex++ }, func(i *venuecrypto.LighterOrderIntent) { i.Network = "mainnet" }} {
		orig := *prep.OrderIntent
		mutate(prep.OrderIntent)
		if send() == nil {
			t.Error("dispatched mismatched prepared Lighter scope")
		}
		*prep.OrderIntent = orig
	}
	v.Trading = false
	if send() == nil {
		t.Error("dispatched after grant revocation")
	}
}

func TestAdapterBoundaryPreviewOwnership(t *testing.T) {
	// Native and autonomous orders must share profile selection and fee injection.
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, selector := range []string{"hyperliquid.PreviewOrderForCustodyV2(", "hyperliquid.PreviewOrderForProfile("} {
		calls := 0
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			calls += strings.Count(string(raw), selector)
		}
		if calls != 1 {
			t.Errorf("%s has %d owners", selector, calls)
		}
	}
}

func TestAdapterBoundaryAccountReview(t *testing.T) {
	now := time.Unix(500, 0)
	reviews := new(Preparations)
	lt := &LighterAdapter{VenueServices: &VenueServices{Reviews: reviews, Now: func() time.Time { return now }}}
	h := VenueRoutes{LT: lt, Session: "s", Owner: func(context.Context) bool { return true }}
	var preps, sends int
	prepare := func(_ context.Context) (string, func(context.Context) (any, error), error) {
		preps++
		return "digest", func(context.Context) (any, error) { sends++; return "ok", nil }, nil
	}
	invoke := func(approved, clear bool) int {
		w := httptest.NewRecorder()
		h.AuthorizeBound = func(w http.ResponseWriter, r *http.Request, token, kind, id, digest string) (context.Context, bool) {
			if id != "id" || kind != "lighter-sign" || digest != "digest" {
				t.Fatal("wrong approval scope")
			}
			if clear {
				reviews.Clear()
			}
			if !approved {
				w.WriteHeader(403)
			}
			return r.Context(), approved
		}
		h.signLighterAccount(w, httptest.NewRequest("POST", "/", nil), "token", "register", "id", struct{}{}, prepare)
		return w.Code
	}
	if invoke(false, false) != 403 || invoke(true, false) != 200 || preps != 1 || sends != 1 {
		t.Fatal("did not reuse challenged intent", preps, sends)
	}
	if invoke(false, false) != 403 || preps != 2 || invoke(true, true) != 409 || sends != 1 {
		t.Fatal("consumed stale review", preps, sends)
	}
	if invoke(false, false) != 403 {
		t.Fatal("missing owner challenge")
	}
	now = now.Add(111 * time.Second)
	if invoke(false, false) != 403 || preps != 4 || sends != 1 {
		t.Fatal("expired review reused", preps, sends)
	}
}

func TestAdapterBoundaryLighterAccountUncertain(t *testing.T) {
	b := tradeaccounts.OpenBook(t.TempDir())
	r := tradeaccounts.Record{VenueAccountPublic: tradeaccounts.VenueAccountPublic{ID: "one", Venue: "lighter", AccountType: "lighter_api", Network: "testnet", LighterAccountIndex: 7, LighterApiKeyIndex: 9}}
	if err := b.Add(r); err != nil {
		t.Fatal(err)
	}
	clients := new(Clients)
	defer clients.Close()
	if err := clients.UseControlledLighter("testnet", accountReply(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"code":200}`)), Request: r}, nil
	})); err != nil {
		t.Fatal(err)
	}
	a := LighterAdapter{VenueServices: &VenueServices{VenueClients: clients, Accounts: b, Now: time.Now, ProviderFixture: func() bool { return false }}}
	_, err := a.submitAccount(t.Context(), r, LighterL1{AccountID: r.ID, Network: r.Network, ExpiredAt: time.Now().Add(time.Minute).UnixMilli(), Kind: "change_pubkey", TxInfoJSON: "{}", TxHash: "local"})
	if !errors.Is(err, trade.ErrExecutionUncertain) {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	new(VenueRoutes).lighterAccountResult(w, nil, err, false)
	got, e := b.Lookup(r.ID)
	if w.Code != 409 || e != nil || got.LighterKeyRegistered {
		t.Error("missing hash persisted or acknowledged", w.Code, e)
	}
}

func TestAdapterBoundaryOrderIDs(t *testing.T) {
	p := orderPlan()
	p.Venue = "lighter"
	p.VenueAccountIndex = 7
	for _, id := range []string{"42", " 42 ", "00042"} {
		p.ClientOrderID = id
		if _, err := OrderTarget(p); !errors.Is(err, ErrCancelPending) {
			t.Errorf("unconfirmed Lighter order %q became amendable", id)
		}
	}
	p.ClientOrderID = "41"
	if _, err := OrderTarget(p); err != nil {
		t.Fatal(err)
	}
	p.VenueOrderID = "9223372036854775808"
	if _, err := OrderTarget(p); err == nil {
		t.Fatal("Lighter signed index overflow")
	}
	p.Venue, p.VenueAccountIndex = "hyperliquid", 0
	if _, err := OrderTarget(p); err != nil {
		t.Fatal("valid unsigned Hyperliquid order", err)
	}
}

func TestAdapterBoundaryHyperliquidDispatch(t *testing.T) {
	s := HyperliquidAdapter{VenueServices: &VenueServices{Now: time.Now}}
	req := trade.OrderRequest{AccountID: "venue:one", ExpectedNetwork: "testnet", Quantity: 1}
	leg := venuecrypto.HyperliquidOrderIntent{Network: "testnet", Size: "1"}
	p := &HyperliquidAction{Kind: HLPrepKindOrder, IsFixture: true, AccountID: "one", Policy: venuecrypto.HyperliquidPolicy{Network: "testnet"}, OrderIntent: leg}
	send := func(check func() error) error {
		_, err := s.executeLiveHyperliquidOrder(WithPreparedHLOrder(t.Context(), p), req, 10, check)
		return err
	}
	allow := func() error { return nil }
	if err := send(allow); err != nil {
		t.Fatal(err)
	}
	p.OrderIntent.Network = "mainnet"
	if send(allow) == nil {
		t.Error("accepted a mismatched order network")
	}
	p.OrderIntent = leg
	p.OrderIntent.Size = "NaN"
	if send(allow) == nil {
		t.Error("accepted a non-finite order size")
	}
	p.Kind = HLPrepKindBatchOrder
	p.OrderIntent = venuecrypto.HyperliquidOrderIntent{}
	p.BatchOrderIntent = venuecrypto.HyperliquidBatchOrderIntent{Network: "testnet", Orders: []venuecrypto.HyperliquidOrderIntent{leg, leg}}
	stop := errors.New("stop before submission")
	check := func() error { return stop }
	if !errors.Is(send(check), stop) {
		t.Fatal("valid batch did not reach the final account check")
	}
	p.BatchOrderIntent.Orders[1].Network = "mainnet"
	if err := send(check); err == nil || errors.Is(err, stop) {
		t.Error("mixed-network batch reached dispatch")
	}
}

func TestOrderBoundaryDraftTargets(t *testing.T) {
	decode := func(raw json.RawMessage, v any) error { return json.Unmarshal(raw, v) }
	for _, raw := range []string{
		`{"accountId":"venue:venue:a","symbol":"BTC","orderId":"7"}`, `{"accountId":"venue: paper","symbol":"BTC","orderId":"7"}`,
		`{"planId":"p","triggerId":"t"}`, `{"planId":"p","accountId":"a","symbol":"BTC","orderId":"7"}`,
		`{"triggerId":"t","orderId":"7"}`, `{"planId":"p","symbol":"ETH"}`, `{"accountId":"a","symbol":"BTC"}`,
	} {
		if _, err := ParseTradeCancelDraft([]byte(raw), decode); err == nil {
			t.Errorf("accepted ambiguous cancellation %s", raw)
		}
	}
	for _, raw := range []string{`{"planId":"p"}`, `{"triggerId":"t"}`, `{"accountId":"venue:a","symbol":"BTC","orderId":"7"}`} {
		if _, err := ParseTradeCancelDraft([]byte(raw), decode); err != nil {
			t.Error(raw, err)
		}
	}
	for _, raw := range []string{
		`{"accountId":"venue:venue:a","symbol":"BTC"}`, `{"accountId":"venue: paper","symbol":"BTC"}`,
		`{"mode":"unknown","symbol":"BTC"}`, `{"mode":"paper","accountId":"venue:a","symbol":"BTC"}`,
		`{"mode":"live","accountId":"paper","symbol":"BTC"}`, `{"positionId":"p","symbol":"BTC"}`,
		`{"accountId":"venue:a","positionId":"p","symbol":"BTC"}`, `{"accountId":"venue:","symbol":"BTC"}`,
	} {
		if _, err := ParsePositionCloseDraft([]byte(raw), decode); err == nil {
			t.Errorf("accepted ambiguous close %s", raw)
		}
	}
	for raw, mode := range map[string]string{`{"positionId":"p"}`: "paper", `{"symbol":"BTC"}`: "paper", `{"accountId":"venue:a","symbol":"BTC"}`: "live"} {
		if a, err := ParsePositionCloseDraft([]byte(raw), decode); err != nil || a.Mode != mode {
			t.Error(raw, a, err)
		}
	}
}

func TestD4ManualOrderPreparation(t *testing.T) {
	raw := trade.OrderRequest{Venue: "hyperliquid", Symbol: " BTC ", Side: " BUY ", Quantity: 1, AccountID: "paper", ExecutionMode: "paper"}
	want, err := trade.NormalizeOrderRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, wallet, err := PrepareManualOrder(t.Context(), tradeaccounts.Service{}, raw)
	if err != nil || wallet != "" || got.Symbol != want.Symbol || got.Strategy != want.Strategy || got.Side != want.Side || got.Interval != want.Interval {
		t.Fatal("manual review did not use canonical terms", err)
	}
	raw.Quantity = 0
	if _, _, err = PrepareManualOrder(t.Context(), tradeaccounts.Service{}, raw); err == nil {
		t.Fatal("invalid order reached account binding")
	}
}

func TestBuilderTermsRejectStaleTestnetMetadata(t *testing.T) {
	h := HyperliquidAdapter{VenueServices: &VenueServices{Now: time.Now, ActiveFeeTier: func(context.Context) string { return "standard" }}}
	acct := tradeaccounts.VenueAccountPublic{AccountType: "hyperliquid_api", Network: "testnet", BuilderAddress: "0x1111111111111111111111111111111111111111", BuilderFeeRatePct: "0.03%"}
	if b, _, f := h.builderTerms(t.Context(), acct); b != "" || f != 0 {
		t.Errorf("testnet got builder %q rate %d", b, f)
	}
	if h.BuilderPayload(acct) != nil {
		t.Error("testnet offered builder approval")
	}
}

func TestJupiterOrderReadContract(t *testing.T) {
	for _, recurring := range []bool{false, true} {
		for _, key := range []string{"", "fixture"} {
			j := JupiterOrders{APIKey: key, Client: &http.Client{Transport: accountReply(func(r *http.Request) (*http.Response, error) {
				q := r.URL.Query()
				if r.Method != "GET" || r.Header.Get("x-api-key") != key || q.Get("user") != "maker" || q.Get("orderStatus") != "active" {
					t.Fatal("scope changed")
				}
				body := `{"orders":[]}`
				if recurring {
					if r.URL.Path != "/recurring/v1/getRecurringOrders" || q.Get("recurringType") != "time" || q.Get("includeFailedTx") != "false" {
						t.Errorf("missing recurring filters: %v", q)
					}
					body = `{"time":[]}`
				} else if r.URL.Path != "/trigger/v1/getTriggerOrders" || q.Has("recurringType") || q.Has("includeFailedTx") {
					t.Error("trigger filters changed")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}}
			if got, err := j.Orders(t.Context(), "maker", "active", recurring); err != nil || got == nil || len(got) != 0 {
				t.Fatal(got, err)
			}
		}
	}
}

func TestJupiterOrderPages(t *testing.T) {
	for _, recurring := range []bool{false, true} {
		for _, bad := range []string{"", "repeat", "wallet", "failed", "drift"} {
			calls := 0
			j := JupiterOrders{Client: &http.Client{Transport: accountReply(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > 2 {
					t.Fatal("unbounded reads")
				}
				q := r.URL.Query()
				if q.Get("user") != "maker" || q.Get("orderStatus") != "history" || calls == 2 && q.Get("page") != "2" {
					t.Fatal(q)
				}
				k := "orders"
				if recurring {
					k = "time"
				}
				o := map[string]any{"page": calls, "totalPages": 2, k: []any{}}
				if calls == 2 {
					row := map[string]any{"userPubkey": "maker", "orderKey": "second", "closeTx": "sig", "status": "Cancelled"}
					switch bad {
					case "repeat":
						o["page"] = 1
					case "wallet":
						row["userPubkey"] = "another"
					case "failed":
						return nil, errors.New("interrupted")
					case "drift":
						o["totalPages"] = 3
					}
					o[k] = []any{row}
				}
				b, _ := json.Marshal(o)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
			})}}
			rows, err := j.Orders(t.Context(), "maker", "history", recurring)
			if bad == "" && (err != nil || len(rows) != 1 || rows[0].CloseTx != "sig") || bad != "" && (err == nil || len(rows) > 0) {
				t.Errorf("recurring=%v failure=%q rows=%v err=%v", recurring, bad, rows, err)
			}
		}
	}
}

func TestJupiterContinuationFlag(t *testing.T) {
	for _, mode := range []string{"flag", "conflict", "missing", "unbounded"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			j := JupiterOrders{Client: &http.Client{Transport: accountReply(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > 32 || calls == 2 && r.URL.Query().Get("page") != "2" {
					t.Fatal("bad continuation", calls)
				}
				body := `{"hasMoreData":true,"orders":[{"orderKey":"first"}]}`
				if mode == "conflict" {
					body = `{"page":1,"totalPages":1,"hasMoreData":true,"orders":[]}`
				} else if calls == 2 && mode == "flag" {
					body = `{"hasMoreData":false,"orders":[{"orderKey":"second"}]}`
				} else if calls == 2 && mode == "missing" {
					body = `{"orders":[]}`
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}}
			rows, err := j.Orders(t.Context(), "maker", "history", false)
			if mode == "flag" {
				if err != nil || len(rows) != 2 || rows[1].OrderKey != "second" {
					t.Fatal("lost the next page", err)
				}
			} else if err == nil || len(rows) != 0 {
				t.Fatal("accepted incomplete history")
			}
		})
	}
}

func TestCancelledReplacementPairs(t *testing.T) {
	a := hyperliquid.HistoricalOrder{OrderID: 1, Timestamp: 100, StatusTimestamp: 200, Coin: "BTC", Side: "B", Status: "canceled", Sz: "1", OrigSz: "1"}
	b := a
	b.OrderID, b.Timestamp, b.StatusTimestamp = 2, 200, 300
	count := func(os ...hyperliquid.HistoricalOrder) int {
		n := 0
		cancelledReplacements(os, func(old, next hyperliquid.HistoricalOrder) { n++ })
		return n
	}
	if count(b, a) != 1 || count(a, b, b) != 0 || count(a, a, b) != 0 {
		t.Fatal("ambiguous pair")
	}
	for _, change := range []func(*hyperliquid.HistoricalOrder){
		func(o *hyperliquid.HistoricalOrder) { o.Timestamp++ },
		func(o *hyperliquid.HistoricalOrder) { o.Status = "open" },
		func(o *hyperliquid.HistoricalOrder) { o.Sz = "0.5" },
		func(o *hyperliquid.HistoricalOrder) { o.Coin = "ETH" },
		func(o *hyperliquid.HistoricalOrder) { o.ReduceOnly = true },
	} {
		c := b
		change(&c)
		if count(a, c) != 0 {
			t.Fatal(c)
		}
	}
}

func TestTimedLighterOrderIdentity(t *testing.T) {
	p := trade.OrderPlan{ClientOrderID: "123", Venue: "lighter", Symbol: "BTC", Side: "buy", EntryPrice: 45500, Quantity: 0.0003, SubmittedAt: 1000}
	o := tradeaccounts.VenueOpenOrder{ClientOrderID: "123", OrderID: "456", Venue: "lighter", Symbol: "BTC", Side: "buy", OrderType: "limit", Price: 45500, Quantity: p.Quantity, OrigSize: p.Quantity, CreatedAt: 999000}
	other := o
	other.ClientOrderID = "321"
	if got, err := timedLighterOrder(p, []tradeaccounts.VenueOpenOrder{other, o}); err != nil || got == nil || got.OrderID != "456" {
		t.Fatal(got, err)
	}
	if got, err := timedLighterOrder(p, []tradeaccounts.VenueOpenOrder{other}); err != nil || got != nil {
		t.Fatal("missing order inferred")
	}
	if _, err := timedLighterOrder(p, []tradeaccounts.VenueOpenOrder{o, o}); err == nil {
		t.Fatal("ambiguous client")
	}
	for i, change := range []func(*tradeaccounts.VenueOpenOrder){
		func(x *tradeaccounts.VenueOpenOrder) { x.OrderID = "123" },
		func(x *tradeaccounts.VenueOpenOrder) { x.CreatedAt = 0 },
		func(x *tradeaccounts.VenueOpenOrder) { x.Symbol = "ETH" },
		func(x *tradeaccounts.VenueOpenOrder) { x.Price++ },
		func(x *tradeaccounts.VenueOpenOrder) { x.Side = "sell" },
		func(x *tradeaccounts.VenueOpenOrder) { x.ReduceOnly = true },
		func(x *tradeaccounts.VenueOpenOrder) { x.OrigSize *= 2 },
	} {
		bad := o
		change(&bad)
		if _, err := timedLighterOrder(p, []tradeaccounts.VenueOpenOrder{bad}); err == nil {
			t.Fatal("accepted mismatched order", i)
		}
	}
}

func TestChaseReviewRequiresBook(t *testing.T) {
	for _, quote := range [][2]float64{{0, 0}, {101, 100}, {100, 101}} {
		called := false
		_, err := (&VenueServices{}).ReviewStrategy(t.Context(), tradeaccounts.VenueAccountPublic{}, trade.OrderRequest{Strategy: trade.StrategyChaseLimit, Side: trade.SideBuy, EntryPrice: 99}, ManualOrder{}, func(_ context.Context, m ManualOrder) (OrderReview, error) {
			called = true
			if m.Terms.Price != 100 {
				t.Errorf("price %v", m.Terms.Price)
			}
			return OrderReview{}, nil
		}, func() (float64, float64, bool) { return quote[0], quote[1], quote[0] != 0 })
		if valid := quote[0] == 100; called != valid || (err == nil) != valid {
			t.Errorf("quote %v called %v error %v", quote, called, err)
		}
	}
}

func TestBlock3LotsAndLimit(t *testing.T) {
	m := hyperliquid.MarketMeta{Symbol: "BTC", SzDecimals: 5, MarkPrice: "45500"}
	for _, q := range []float64{0.000296, 0.000304} {
		req := OrderTerms{Symbol: "BTC", Side: "buy", Quantity: q, Price: 45500}
		if _, e := PrepareHyperliquid(m, req, false); e == nil {
			t.Error("accepted changed Hyperliquid quantity", q)
		}
		if _, e := ResolveLighterOrder(lighter.MarketMeta{SizeDecimals: 5, PriceDecimals: 1, MarkPrice: 45500}, req, 1000, 0); e == nil {
			t.Error("accepted changed Lighter quantity", q)
		}
	}
	for side, want := range map[string]string{"buy": "45500", "sell": "45501"} {
		d, e := PrepareHyperliquid(m, OrderTerms{Symbol: "BTC", Side: side, Quantity: 0.00030, Price: 45500.61}, false)
		if e != nil || d.Draft.LimitPrice != want || d.Draft.Size != "0.0003" {
			t.Errorf("limit %s got %v: %v", side, d.Draft.LimitPrice, e)
		}
	}
}

func TestBlock3ModifyGrid(t *testing.T) {
	for _, q := range []ModifyTerms{{Size: .0011, Price: 100}, {Size: .001, Price: 100.09}, {Size: .001, Price: 100, TriggerPrice: 99.99}} {
		if _, e := ResolveLighterModify(lighter.MarketMeta{SizeDecimals: 3, PriceDecimals: 1}, q); e == nil {
			t.Error("silently changed amendment", q.Size, q.Price, q.TriggerPrice)
		}
	}
}

func TestBlock3TriggerPrice(t *testing.T) {
	for _, modify := range []bool{false, true} {
		_, err := PrepareHyperliquid(hyperliquid.MarketMeta{Symbol: "BTC", SzDecimals: 5, MarkPrice: "45500"}, OrderTerms{Symbol: "BTC", Side: "buy", Quantity: .0003, Price: 45500, TPSL: "sl", TriggerPrice: 45499.99}, modify)
		if err == nil {
			t.Errorf("trigger silently rounded, modify=%v", modify)
		}
	}
}

func TestScaledBatchApprovedLots(t *testing.T) {
	snap := hyperliquid.MarketSnapshot{Markets: []hyperliquid.MarketMeta{{Symbol: "BTC", SzDecimals: 2, MarkPrice: "1000"}}}
	lookup := func(symbol string) (lighter.MarketMeta, bool) {
		return lighter.MarketMeta{Symbol: symbol, SizeDecimals: 2, PriceDecimals: 1, MarkPrice: 1000}, true
	}
	check := func(trade.OrderRequest, float64) error { return nil }
	for _, kind := range []string{"exact", "over", "under", "wrong leg", "fractional", "collapse", "mixed", "overflow", "legacy"} {
		t.Run(kind, func(t *testing.T) {
			var b OrderBatch
			total := "1"
			switch kind {
			case "fractional":
				total = "1.001"
			case "overflow":
				total = "999999999999999999999999"
			}
			if kind != "legacy" {
				if err := json.Unmarshal([]byte(`{"grouping":"na","scaledQuantity":"`+total+`"}`), &b); err != nil {
					t.Fatal(err)
				}
			}
			for i, q := range []float64{.17, .17, .17, .17, .16, .16} {
				b.Orders = append(b.Orders, OrderTerms{Symbol: "BTC", Side: "buy", OrderType: "limit", Price: 1000 + float64(i), Quantity: q})
			}
			switch kind {
			case "over", "legacy":
				b.Orders[4].Quantity = .17
				b.Orders[5].Quantity = .17
			case "under":
				b.Orders[0].Quantity = .16
			case "wrong leg":
				b.Orders[0].Quantity = .16
				b.Orders[5].Quantity = .17
			case "collapse":
				b.Orders[1].Price = 1000.001
			case "mixed":
				b.Orders[2].Side = "sell"
			}
			if kind == "exact" {
				alt := b
				alt.ScaledQuantity = nil
				if err := json.Unmarshal([]byte(`{"scaledQuantity":"1.01"}`), &alt); err != nil || alt.ReviewKey() == b.ReviewKey() {
					t.Error("review key did not bind the entered total")
				}
			}
			h, e := b.PrepareHyperliquid(snap, "testnet", 1, 10, check)
			l, f := b.PrepareLighter(1000, lookup, func() int64 { return 1 }, check)
			want := kind == "exact" || kind == "legacy"
			if (e == nil) != want || (f == nil) != want {
				t.Errorf("approved=%v HL=%v LT=%v", want, e, f)
			}
			if !want && (len(h.Orders.Orders) > 0 || len(l.Params) > 0) {
				t.Error("partial batch escaped")
			}
		})
	}
}

func TestLighterReviewUnits(t *testing.T) {
	for _, tc := range []struct {
		qty, price float64
		decimals   int
	}{{1e9, 1e9, 0}, {.0001, .0001, 4}} {
		m := lighter.MarketMeta{SizeDecimals: tc.decimals, PriceDecimals: tc.decimals}
		if _, err := ResolveLighterOrder(m, OrderTerms{Side: "buy", Price: tc.price, Quantity: tc.qty}, 1000, 0); err == nil {
			t.Errorf("unrepresentable order accepted %v", tc)
		}
		if _, err := ResolveLighterModify(m, ModifyTerms{Price: tc.price, Size: tc.qty}); err == nil {
			t.Errorf("unrepresentable modification accepted %v", tc)
		}
	}
	for side, want := range map[string]uint64{"buy": 123000, "sell": 124000} {
		p, err := ResolveLighterOrder(lighter.MarketMeta{SizeDecimals: 2, PriceDecimals: 1}, OrderTerms{Side: side, Price: 12.34, Quantity: .01}, 1000, 0)
		if err != nil || p.EstimatedMicroUSD != want || p.BaseAmount != 1 || uint64(p.Price)*1000 != want {
			t.Errorf("review mismatch %s %+v %v", side, p, err)
		}
	}
}

func TestLighterBatchReviewChangedTotal(t *testing.T) {
	now := time.Now()
	a := LighterAdapter{VenueServices: &VenueServices{Now: func() time.Time { return now }, Reviews: &Preparations{}}}
	q := OrderBatch{PrepareID: "batch", ScaledQuantity: new("1"), Orders: []OrderTerms{{Symbol: "ETH", Price: 20}, {Symbol: "ETH", Price: 21}}}
	a.Reviews.KeepLighter(now, &LighterAction{ID: q.PrepareID, SessionHash: "s", AccountID: "a", Kind: LTPrepKindBatchOrder, BindingDigest: "digest", RequestFingerprint: Fingerprint("a", q.ReviewKey()), ExpiresAt: now.Add(time.Minute)})
	if _, ok := a.BatchReview("s", "a", OrderBatch{PrepareID: q.PrepareID, ScaledQuantity: new("2")}, "digest"); ok {
		t.Fatal("changed total bypassed review")
	}
}

type reviewLimit struct {
	custody.Backend
	limit uint64
}

func (p *reviewLimit) ListLighterAPIKeys(context.Context) ([]custody.LighterKeyPublic, error) {
	return []custody.LighterKeyPublic{{AccountID: "one", AutoApproveMaxMicroUSD: p.limit}}, nil
}
func TestLighterBatchTotalApproval(t *testing.T) {
	book := tradeaccounts.OpenBook(t.TempDir())
	if err := book.Add(tradeaccounts.Record{VenueAccountPublic: tradeaccounts.VenueAccountPublic{ID: "one", Venue: "lighter", AccountType: "lighter_api", Network: "testnet", LighterAccountIndex: 7, LighterApiKeyIndex: 2, LighterPublicKeyHex: "test", CustodyV2Managed: true}}); err != nil {
		t.Fatal(err)
	}
	key := &reviewLimit{limit: 20_000_000}
	a := LighterAdapter{VenueServices: &VenueServices{Accounts: book, Now: time.Now, ProviderFixture: func() bool { return true }, VenueClients: &Clients{}, ActiveFeeTier: func(context.Context) string { return "" }, CustodyBackend: func() (custody.Backend, error) { return key, nil }}, IsExternalKillActiveForTrade: func(context.Context) bool { return false }}
	b := OrderBatch{Grouping: "na", ScaledQuantity: new("0.2")}
	for _, price := range []float64{100, 100.01} {
		b.Orders = append(b.Orders, OrderTerms{Symbol: "ETH", OrderType: "limit", Quantity: .1, Side: "buy", Price: price, Leverage: 1})
	}
	prepare := func() (*LighterAction, error) {
		return a.PrepareLighterBatchOrderAction(t.Context(), "s", "one", b, true)
	}
	if r, err := prepare(); !errors.Is(err, custody.ErrPolicyDenied) || r != nil {
		t.Fatalf("over-limit batch approved: %v", err)
	}
	key.limit = 20_001_000
	if r, err := prepare(); err != nil || len(r.BatchIntents) != 2 {
		t.Fatalf("exact limit rejected: %v", err)
	}
	b.Orders = b.Orders[:1]
	if _, err := prepare(); err == nil {
		t.Fatal("single leg bypassed scaled validation")
	}
}
