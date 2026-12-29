package core

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/portfolio"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func TestAmendNativeExposure(t *testing.T) {
	s, _, _, _, _, id := setupPhase1CHyperliquidHTTPTest(t, "manual_review")
	svc, err := s.tradeService()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	pol := trade.DefaultRiskPolicy()
	pol.MaxDailyNotionalUSD = 110
	if _, err = svc.UpdatePolicy(ctx, pol); err != nil {
		t.Fatal(err)
	}
	q := trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", AccountID: "venue:" + id, ExpectedNetwork: "testnet", Side: trade.SideBuy, Quantity: .001, EntryPrice: 100000}
	err = svc.ExecuteNativeOrders(ctx, trade.AccountScope{Network: "testnet"}, []trade.NativeOrder{{Request: q, RiskPrice: 100000}}, func(context.Context) ([]trade.LiveExecReceipt, error) {
		return []trade.LiveExecReceipt{{VenueOrderID: "11"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	oid := uint64(11)
	modify := func(px int) error {
		p := &tradeexec.HyperliquidAction{Kind: tradeexec.HLPrepKindModify, AccountID: id, IsFixture: true, Policy: venuecrypto.HyperliquidPolicy{Network: "testnet"}, ModifyIntent: venuecrypto.HyperliquidModifyIntent{OrderID: oid, Order: venuecrypto.HyperliquidOrderIntent{Network: "testnet", Asset: "BTC", Size: "0.001", LimitPrice: strconv.Itoa(px), IsBuy: true, Leverage: 1}}}
		replacement, e := s.hl.ExecutePreparedHLModify(ctx, p)
		if e == nil {
			if replacement.OrderID == 0 || replacement.OrderID == oid {
				t.Fatal("missing replacement order ID")
			}
			oid = replacement.OrderID
		}
		return e
	}
	// A lower displayed limit must not hide a higher risk reference.
	p := &tradeexec.HyperliquidAction{Kind: tradeexec.HLPrepKindModify, AccountID: id, IsFixture: true, Policy: venuecrypto.HyperliquidPolicy{Network: "testnet"}, ModifyIntent: venuecrypto.HyperliquidModifyIntent{OrderID: 11, Order: venuecrypto.HyperliquidOrderIntent{Network: "testnet", Asset: "BTC", Size: "0.001", LimitPrice: "101000", ReferenceMarkPrice: "111000", IsBuy: true, Leverage: 1}}}
	if _, e := s.hl.ExecutePreparedHLModify(ctx, p); !errors.Is(e, trade.ErrRiskRejected) {
		t.Errorf("reference exceeds limit: %v", e)
	}
	if err = modify(109000); err != nil {
		t.Fatal(err)
	}
	if vol, _, e := svc.VenueUsage(ctx, q.AccountID, "testnet"); e != nil || vol != 109 {
		t.Errorf("usage after +9 = %v %v", vol, e)
	}
	if err = modify(111000); !errors.Is(err, trade.ErrRiskRejected) {
		t.Errorf("exceeded global limit %v", err)
	}
}

func TestWalletAccountingEvidence(t *testing.T) {
	e := custody.LedgerEntry{ID: "id", WalletID: "w", Cluster: "devnet", Operation: "jupiter.swap", State: custody.LedgerConfirmed, TxSignature: "sig", OutputMint: "AbC", QuotedOutRaw: 999, EstimatedUSD: 9, CreatedAt: 1700000000}
	tx := custody.OnchainTxRecord{Signature: "sig", Cluster: "devnet", Status: "confirmed", Direction: "swap", TokenDeltas: []custody.OnchainTokenDelta{{Mint: "AbC", DeltaHuman: "2", Decimals: 6}, {Mint: onchain.USDC, DeltaHuman: "-4", Decimals: 6}}}
	calc := func(ledger []custody.LedgerEntry, cache []custody.OnchainTxRecord) portfolio.SolanaSwapMarkersResponse {
		return computeConfirmedSolanaMarkers("AbC", "w", 6, ledger, cache, 0)
	}
	if got := calc([]custody.LedgerEntry{e, e}, []custody.OnchainTxRecord{tx, tx}); got.Count != 1 || got.TotalBought != 2 || got.CostBasisUSD != 2 {
		t.Errorf("wallet count=%d qty=%v basis=%v", got.Count, got.TotalBought, got.CostBasisUSD)
	}
	if got := calc([]custody.LedgerEntry{e}, nil); got.Count != 0 {
		t.Error("quote became confirmed output")
	}
	e.WalletID = "wrong"
	if calc([]custody.LedgerEntry{e}, nil).Count != 0 {
		t.Error("foreign wallet")
	}
	tx.TokenDeltas[0].Mint = "abc"
	if calc(nil, []custody.OnchainTxRecord{tx}).Count != 0 {
		t.Error("case-folded Solana mint")
	}
}

func TestFillJournalStableIdentity(t *testing.T) {
	a := lighter.AccountTrade{TradeID: 7, MarketID: 1, Symbol: "BTC", BidAccountID: 5, Price: 10, Size: 1, TimestampMs: 1700000000000}
	b := a
	b.TradeID++
	b.BidAccountID = 0
	b.AskAccountID = 5
	b.Price = 20
	b.TimestampMs++
	other := a
	other.Symbol = "ETH"
	other.MarketID = 2
	other.TimestampMs--
	match := func(network string, tr ...lighter.AccountTrade) string {
		out := desk.MatchLighterRoundTrips("w", network, 5, tradeexec.LighterJournal(tr, 5, nil, 0))
		if len(out) != 1 {
			t.Errorf("round trips %d", len(out))
			return ""
		}
		return out[0].ID
	}
	base := match("testnet", a, b)
	if base != match("testnet", other, a, b) {
		t.Error("page offset changed journal identity")
	}
	if base == match("mainnet", a, b) {
		t.Error("cross-network collision")
	}
	match("testnet", a, a, b, b)
}

func TestFillStreamReconciliation(t *testing.T) {
	ctx := t.Context()
	s := fixtureStore(t)
	svc, err := trade.NewService(trade.Config{DataDir: t.TempDir(), LiveExecutor: func(context.Context, trade.OrderRequest, float64) (trade.LiveExecReceipt, error) {
		return trade.LiveExecReceipt{VenueOrderID: "23", ExecutionNetwork: "testnet"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.tradeSlot.current.Store(svc)
	p, err := svc.SubmitOrder(ctx, trade.OrderRequest{AccountID: "venue:w", Venue: "hyperliquid", Side: trade.SideBuy, Symbol: "BTC", ExecutionMode: "live", Strategy: trade.StrategyLimit, Quantity: 1, EntryPrice: 100})
	if err != nil {
		t.Fatal(err)
	}
	ref := p.VenueOrderRef("23")
	evt := hyperliquid.UserStreamEvent{Channel: "userEvents", Network: "testnet", User: "0x1111111111111111111111111111111111111111", Data: []byte(`{"fills":[{"oid":23,"tid":1,"coin":"BTC","side":"B","px":"90","sz":"0.4","time":` + strconv.FormatInt(p.CreatedAt*1000, 10) + `}]}`)}
	for range 2 {
		if e := s.hl.HandleBoundHLNotifications(evt, ref); e != nil {
			t.Fatal(e)
		}
	}
	snap, e := svc.GetSnapshot(ctx)
	if e != nil || len(snap.Plans) != 1 {
		t.Fatal(e)
	}
	if got := snap.Plans[0]; got.FilledQty != .4 || got.AvgFillPrice != 90 {
		t.Errorf("expected .4 @90, got %v @%v", got.FilledQty, got.AvgFillPrice)
	}
}

func TestWalletAccountingDoesNotAllocateOneDebitTwice(t *testing.T) {
	tx := custody.OnchainTxRecord{Status: "confirmed", Direction: "swap", Signature: "sig", Cluster: "devnet", BlockTime: 1700000000, TokenDeltas: []custody.OnchainTokenDelta{{Mint: "AbC", DeltaHuman: "1"}, {Mint: "DeF", DeltaHuman: "2"}, {Mint: onchain.USDC, DeltaHuman: "-13"}}}
	for _, mint := range []string{"AbC", "DeF"} {
		r := computeConfirmedSolanaMarkers(mint, "w", 6, nil, []custody.OnchainTxRecord{tx}, 0)
		if r.Count != 1 || r.CostBasisUSD != 0 {
			t.Errorf("one debit with ambiguous distribution %s: %+v", mint, r)
		}
	}
}

func TestWalletAccountingSeparatePositions(t *testing.T) {
	makeEffect := func(wallet, net, sig, qty, usd string, at int64) trade.Effect {
		tx := custody.OnchainTxRecord{Status: "confirmed", Direction: "swap", Signature: sig, Cluster: net, BlockTime: at, TokenDeltas: []custody.OnchainTokenDelta{{Mint: "AbC", DeltaHuman: qty}, {Mint: onchain.USDC, DeltaHuman: usd}}}
		return accounting.WalletEffects(wallet, net, nil, []custody.OnchainTxRecord{tx})[0]
	}
	a := makeEffect("a", "devnet", "1", "1", "-10", 1700000000)
	b := makeEffect("b", "devnet", "2", "-1", "50", 1700000001)
	c := makeEffect("a", "mainnet-beta", "3", "-1", "50", 1700000002)
	out := portfolio.PositionMarkers("AbC", "all", accounting.WalletBasis("AbC", "all", []trade.Effect{a, b}), 0)
	if mixed := portfolio.PositionMarkers("AbC", "all", accounting.WalletBasis("AbC", "all", []trade.Effect{a, b, c}), 0); mixed.NetPosition != 0 || mixed.RealizedPnLUSD != 0 {
		t.Fatal("mixed network portfolio", mixed)
	}
	if out.RealizedPnLUSD != 0 || out.NetPosition != 1 || out.CostBasisUSD != 10 {
		t.Fatal("cross-wallet or network matching", out)
	}
}

// computeConfirmedSolanaMarkers reconciles confirmed Custody V2 ledger entries with cached on-chain tx_cache
// records (and external cached swaps) for one mint using zero live RPC calls.
func computeConfirmedSolanaMarkers(
	canonMint, walletID string,
	decimals uint8,
	ledger []custody.LedgerEntry,
	cachedTxs []custody.OnchainTxRecord,
	limit int,
) portfolio.SolanaSwapMarkersResponse {
	return portfolio.PositionMarkers(canonMint, walletID, accounting.WalletBasis(canonMint, walletID, accounting.WalletEffects(walletID, "", ledger, cachedTxs)), limit)
}
