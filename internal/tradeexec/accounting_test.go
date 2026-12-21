package tradeexec

import (
	"testing"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestAccountingWalletFeeAndNetwork(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "sig", Status: "confirmed", BlockTime: 1700000000, Direction: "swap", Cluster: "devnet", OwnerPaidFee: true, FeeLamports: 5000, SOLDeltaLamports: -1000005000, TokenDeltas: []custody.OnchainTokenDelta{{Mint: "AbC", DeltaHuman: "2"}}}
	unbound := tx
	unbound.Cluster = ""
	if len(accounting.WalletEffects("w", "mainnet-beta", nil, []custody.OnchainTxRecord{unbound})) != 0 {
		t.Error("unscoped transaction inherited wallet's current network")
	}
	wrong := tx
	wrong.Cluster = "mainnet-beta"
	got := accounting.WalletEffects("w", "devnet", nil, []custody.OnchainTxRecord{wrong, tx, tx})
	if len(got) != 1 || len(got[0].Postings) != 3 {
		t.Fatal(got)
	}
	want := map[trade.Posting]bool{
		{Asset: onchain.SOL, From: "wallet:w", To: "fee", Units: "0.000005"}: true,
		{Asset: onchain.SOL, From: "wallet:w", To: "chain", Units: "1"}:      true,
		{Asset: "AbC", From: "chain", To: "wallet:w", Units: "2"}:            true,
	}
	for _, leg := range got[0].Postings {
		if !want[leg] {
			t.Fatal(leg)
		}
		delete(want, leg)
	}
	tx.OwnerPaidFee = false
	got = accounting.WalletEffects("w", "devnet", nil, []custody.OnchainTxRecord{tx})
	if len(got) != 1 || len(got[0].Postings) != 2 {
		t.Fatal(got)
	}
	for _, leg := range got[0].Postings {
		if leg.To == "fee" {
			t.Fatal(leg)
		}
	}
}

func TestAccountingSpotDecimalReplay(t *testing.T) {
	ref := trade.VenueOrderRef{Venue: "hyperliquid", Network: "testnet", AccountID: "venue:one"}
	fill := hyperliquid.UserFill{Coin: "BTC/USDC", Oid: 3, Tid: 12, Time: 1700000000123, Side: "B", Px: "101.25", Sz: "0.10", FeeToken: "USDC", Fee: "0.01"}
	a, ok := HyperliquidFill(ref, fill)
	if !ok || len(a.Postings) != 3 {
		t.Fatal(a)
	}
	fill.Px = "101.250"
	fill.Sz = "0.1"
	fill.Fee = "0.010"
	b, _ := HyperliquidFill(ref, fill)
	s, err := trade.NewService(trade.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.RecordEffects(t.Context(), []trade.Effect{a, b}); err != nil {
		t.Fatal(err)
	}
}

func TestLighterSpotPostingRestart(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	snap := lighter.NewMarketSnapshot("testnet", []lighter.MarketMeta{{MarketID: 7, Symbol: "ETH/USDC", MarketType: "spot"}})
	ev, ok := lighter.ParseUserWSFrame([]byte(`{"type":"update/account_all_trades","channel":"account_all_trades:14","trades":{"7":[{"trade_id":23,"market_id":7,"price":"2.5","size":0.123456789012345678,"bid_account_id":14,"ask_account_id":15,"ask_id":95,"bid_id":94,"timestamp":1700000000}]}}`), *snap)
	if !ok || len(ev.Trades) != 1 {
		t.Fatal("missing trade")
	}
	for _, index := range []int64{14, 15} {
		e, ok := LighterFill("one", "testnet", index, ev.Trades[0])
		if !ok || e.Quantity != "0.123456789012345678" || len(e.Postings) != 2 {
			t.Errorf("spot inventory missing or rounded: %+v", e)
			continue
		}
		base, quote := e.Postings[0], e.Postings[1]
		if base.Asset != "ETH" || base.Units != e.Quantity || quote.Asset != "USDC" || quote.Units != "0.308641972530864195" || base.From != quote.To || base.To != quote.From || (base.To == "venue:one") != (index == 14) {
			t.Fatal(e.Postings)
		}
	}
	for range 2 {
		s, err := trade.NewService(trade.Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		if err = ReconcileLighterFills(ctx, s, "one", "testnet", 14, ev.Trades, nil); err != nil {
			t.Fatal(err)
		}
		count := 0
		if err = s.VisitFills(ctx, "testnet", func(e trade.Effect) {
			count++
			if len(e.Postings) != 2 {
				t.Error("missing persisted spot legs")
			}
		}); err != nil || count != 1 {
			t.Fatal(count, err)
		}
		if err = s.VisitFills(ctx, "mainnet", func(trade.Effect) { t.Error("testnet crossed networks") }); err != nil {
			t.Fatal(err)
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVenueFeeAndSpotEvidence(t *testing.T) {
	ref := trade.VenueOrderRef{Venue: "hyperliquid", Network: "mainnet", AccountID: "venue:one"}
	for _, f := range []hyperliquid.UserFill{
		{Tid: 1, Oid: 2, Time: 12, Coin: "ETH", Sz: "1", Px: "100", Side: "B", Fee: "0.1"},
		{Tid: 1, Oid: 2, Time: 12, Coin: "ETH", Sz: "1", Px: "100", Side: "B", Fee: "bad", FeeToken: "USDC"},
		{Tid: 1, Oid: 2, Time: 12, Coin: "ETH/", Sz: "1", Px: "100", Side: "B"},
	} {
		if _, ok := HyperliquidFill(ref, f); ok {
			t.Error("incomplete fee or asset accepted", f.Coin)
		}
	}
}

func TestUnresolvedSpotFillWaitsForInstrument(t *testing.T) {
	ctx := t.Context()
	s, err := trade.NewService(trade.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ref := trade.VenueOrderRef{Venue: "hyperliquid", Network: "mainnet", AccountID: "venue:one"}
	hl := []hyperliquid.UserFill{{Tid: 11, Oid: 1, Coin: "@42", Time: 1000, Side: "B", Sz: "2", Px: "1.25", Fee: "0.01", FeeToken: "USDC"}}
	lt := []lighter.AccountTrade{{TradeID: 12, MarketID: 7, Symbol: "MARKET_7", Size: 2, Price: 1.25, TimestampMs: 1000, AskAccountID: 3, AskOrderID: 8, IsMakerAsk: true, MakerFee: -2}}
	hlErr := ReconcileHLFills(ctx, s, ref, hl, nil)
	ltErr := ReconcileLighterFills(ctx, s, "two", "mainnet", 3, lt, nil)
	if hlErr == nil || ltErr == nil {
		t.Error("unresolved stream instrument accepted")
	}
	for range 2 {
		if err := ReconcileHLFills(ctx, s, ref, hl, map[string]string{"@42": "ETH/USDC"}); err != nil {
			t.Fatal(err)
		}
		if err := ReconcileLighterFills(ctx, s, "two", "mainnet", 3, lt, map[int64]string{7: "ETH/USDC"}); err != nil {
			t.Fatal(err)
		}
	}
	count := 0
	if err := s.VisitFills(ctx, "mainnet", func(e trade.Effect) {
		count++
		if e.Ref.Symbol != "ETH/USDC" || len(e.Postings) != 3 {
			t.Errorf("unresolved or incomplete posting: %+v", e)
			return
		}
		if e.Ref.Venue == "lighter" && (e.Postings[0].Units != "0.000005" || e.Postings[0].From != "fee") {
			t.Error("maker rebate", e.Postings)
		}
	}); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	hl[0].FeeToken = ""
	if ReconcileHLFills(ctx, s, ref, hl, map[string]string{"@42": "ETH/USDC"}) == nil {
		t.Error("malformed fee silently dropped")
	}
}
