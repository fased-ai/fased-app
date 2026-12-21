package tradeexec

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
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
			return nil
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
	return []custody.LighterKeyPublic{{AccountID: "one", Network: "testnet", PublicKeyHex: "key", L2AccountIndex: 7, ApiKeyIndex: 9}}, nil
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
			c := Changes{Accounts: tradeaccounts.Service{ReadCustody: func(context.Context) tradeaccounts.PublicCustody { return bothKeys{} }, Venues: func() ([]tradeaccounts.VenueFact, error) { return []tradeaccounts.VenueFact{f}, nil }},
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
				if m.OrderID != 42 || m.Terms.TimeInForce != "Gtc" || m.Terms.Quantity != 2 || m.Terms.TPSL != "sl" {
					t.Fatal("lost terms")
				}
				if revoke {
					f.Trading = false
				}
				if venue == "hyperliquid" {
					if m.Terms.Price != 0 {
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
				if m.LighterTerms().Price != 12 || m.LighterTerms().Size != 2 {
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
			route, err := ResolveOrderRoute(t.Context(), &hl, &lt, q)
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
