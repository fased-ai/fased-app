package tradeexec

import (
	"context"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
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

func TestLighterHistoryMatchesAccounting(t *testing.T) {
	row := lighter.AccountTrade{BidAccountPnL: "-0.008700", AskAccountPnL: "0.125", TradeID: 12, Symbol: "ETH", Size: 2, Price: 1.25, TimestampMs: 1700000000000, AskAccountID: 3, AskOrderID: 8, BidAccountID: 4, BidOrderID: 9, IsMakerAsk: true, MakerFee: -2, TakerFee: 3, PriceText: "1.250000000000000001", SizeText: "2"}
	for index, want := range map[int64]string{3: "-0.000005000000000000000004", 4: "0.000007500000000000000006", 5: ""} {
		var rec tradeaccounts.Record
		rec.LighterAccountIndex = index
		fills, err := lighterFillHistory(rec, nil, []lighter.AccountTrade{row})
		if want == "" {
			if err == nil || len(fills) != 0 {
				t.Error("foreign trade accepted")
			}
			continue
		}
		if err != nil || len(fills) != 1 || fills[0].ClosedPnl != map[int64]string{3: "0.125", 4: "-0.008700"}[index] || fills[0].Fee != want || fills[0].Px != row.PriceText {
			t.Errorf("account %d: %+v %v", index, fills, err)
		}
	}
}

func TestLighterUnavailableReadsAreNotEmptyBalancesOrOrders(t *testing.T) {
	var rec tradeaccounts.Record
	rec.Network = "unavailable"
	rec.LighterAccountIndex = 3
	s := new(LighterAdapter)
	_, balances := s.FetchLighterAccountSpotBalances(t.Context(), rec)
	_, positions := s.FetchLighterAccountPositions(t.Context(), rec)
	_, open := s.FetchLighterAccountOpenOrders(t.Context(), rec)
	_, history := s.FetchLighterAccountOrderHistory(t.Context(), rec)
	_, fills := s.FetchLighterAccountFills(t.Context(), rec)
	_, funding := s.FetchLighterAccountFunding(t.Context(), rec)
	for name, err := range map[string]error{"balances": balances, "positions": positions, "open": open, "history": history, "fills": fills, "funding": funding} {
		if err == nil {
			t.Errorf("%s reported success without a venue", name)
		}
	}
}

func TestLighterNetLossPartialFees(t *testing.T) {
	now := time.UnixMilli(1798554600000)
	s, err := trade.NewService(trade.Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	open := lighter.AccountTrade{TradeID: 11, MarketID: 4096, Symbol: "BTC", AskAccountID: 530, AskOrderID: 1, Price: 10, Size: 2, USDAmount: 20, IsMakerAsk: true, MakerFee: 100, TimestampMs: now.UnixMilli() - 1000}
	close1 := lighter.AccountTrade{TradeID: 12, MarketID: 4096, Symbol: "BTC", BidAccountID: 530, BidOrderID: 2, Price: 10, Size: 1, USDAmount: 10, IsMakerAsk: true, TakerFee: 20, BidAccountPnL: "0.00000199", TimestampMs: now.UnixMilli() - 500}
	close2 := close1
	close2.TradeID++
	close2.TimestampMs++
	close2.IsMakerAsk = false
	close2.MakerFee = -10
	close2.BidAccountPnL = "-0.003"
	for range 2 {
		if err := ReconcileLighterFills(t.Context(), s, "lt", "testnet", 530, []lighter.AccountTrade{close2, close1, open, close1}, nil); err != nil {
			t.Fatal(err)
		}
	}
	// 0.001 opening fee each, plus 0.0002 taker or minus 0.0001 maker rebate.
	if _, loss, err := s.VenueUsage(t.Context(), "venue:lt", "testnet"); err != nil || loss != .00509801 {
		t.Fatalf("partial fees %.8f %v", loss, err)
	}
}

func TestNetLossLateEntryFee(t *testing.T) {
	now := time.UnixMilli(1798554600000)
	s, err := trade.NewService(trade.Config{DataDir: t.TempDir(), Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	open := lighter.AccountTrade{TradeID: 11, MarketID: 4096, Symbol: "BTC", AskAccountID: 530, AskOrderID: 1, Price: 10, Size: 1, USDAmount: 10, IsMakerAsk: true, MakerFee: 100, TimestampMs: now.Add(-24 * time.Hour).UnixMilli()}
	closeFill := lighter.AccountTrade{TradeID: 12, MarketID: 4096, Symbol: "BTC", BidAccountID: 530, BidOrderID: 2, Price: 10, Size: 1, USDAmount: 10, IsMakerAsk: true, TakerFee: 20, BidAccountPnL: "-0.001", TimestampMs: now.UnixMilli()}
	for i, rows := range [][]lighter.AccountTrade{{closeFill}, {open, closeFill}, {open, closeFill}} {
		if err := ReconcileLighterFills(t.Context(), s, "lt", "testnet", 530, rows, nil); err != nil {
			t.Fatal(err)
		}
		if _, loss, err := s.VenueUsage(t.Context(), "venue:lt", "testnet"); err != nil || loss != []float64{.0012, .0022, .0022}[i] {
			t.Errorf("page %d loss %.8f %v", i, loss, err)
		}
	}
}

func TestNetLossLateRebate(t *testing.T) {
	now := time.UnixMilli(1798554600000)
	cfg := trade.Config{DataDir: t.TempDir(), Now: func() time.Time { return now }}
	s, err := trade.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	open := lighter.AccountTrade{TradeID: 11, MarketID: 4096, Symbol: "BTC", AskAccountID: 530, AskOrderID: 1, Price: 10, Size: 1, USDAmount: 10, IsMakerAsk: true, MakerFee: -100, TimestampMs: now.Add(-24 * time.Hour).UnixMilli()}
	closeFill := lighter.AccountTrade{TradeID: 12, MarketID: 4096, Symbol: "BTC", BidAccountID: 530, BidOrderID: 2, Price: 10, Size: 1, USDAmount: 10, IsMakerAsk: true, TakerFee: 20, BidAccountPnL: "-0.0005", TimestampMs: now.UnixMilli()}
	for i, rows := range [][]lighter.AccountTrade{{closeFill}, {open, closeFill}, {closeFill}} {
		if i == 2 {
			s.Close()
			s, err = trade.NewService(cfg)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := ReconcileLighterFills(t.Context(), s, "lt", "testnet", 530, rows, nil); err != nil {
			t.Fatal(err)
		}
		// The previously unseen opening rebate exceeds the provisional loss.
		if _, loss, err := s.VenueUsage(t.Context(), "venue:lt", "testnet"); err != nil || loss != []float64{.0007, 0, 0}[i] {
			t.Errorf("page %d loss %.8f %v", i, loss, err)
		}
	}
}

func TestHLRiskSyncRejectsPreviousConnection(t *testing.T) {
	ch := make(chan hyperliquid.UserStreamEvent, 8)
	r := &hlUserStreamRunner{network: "testnet", address: "owner", subs: map[uint64]chan hyperliquid.UserStreamEvent{1: ch}}
	old := r.beginRiskSync()
	ctx, cancel := context.WithCancel(t.Context())
	r.riskCancel = cancel
	current := r.beginRiskSync()
	if ctx.Err() == nil {
		t.Fatal("previous history request was not cancelled")
	}
	for _, channel := range []string{"connected", "disconnected", "riskSync"} {
		if _, ok := hyperliquid.ParseUserWSMessage("testnet", "owner", []byte(`{"channel":"`+channel+`","data":"ready"}`), 1); ok {
			t.Fatalf("upstream forged internal %s", channel)
		}
	}
	r.finishRiskSync(old, nil)
	r.finishRiskSync(current, context.DeadlineExceeded)
	r.finishRiskSync(r.beginRiskSync(), nil)
	for _, want := range []string{`"pending"`, `"pending"`, `"failed"`, `"pending"`, `"ready"`} {
		select {
		case e := <-ch:
			if e.Channel != "riskSync" || e.Network != "testnet" || e.User != "owner" || string(e.Data) != want {
				t.Fatalf("risk sync got %+v %s want %s", e, e.Data, want)
			}
		default:
			t.Fatalf("missing %s", want)
		}
	}
	if len(ch) != 0 || string(r.lastRisk.Data) != `"ready"` {
		t.Fatal("late completion or stale replay")
	}
}

func TestPrivateOverflowInvalidatesRisk(t *testing.T) {
	ch := make(chan hyperliquid.UserStreamEvent, 2)
	r := &hlUserStreamRunner{network: "testnet", address: "owner", subs: map[uint64]chan hyperliquid.UserStreamEvent{1: ch}}
	epoch := r.beginRiskSync()
	r.finishRiskSync(epoch, nil)
	r.publishLocked(hyperliquid.UserStreamEvent{Channel: "orderUpdates"})
	r.finishRiskSync(epoch, nil)
	if r.lastRisk == nil || string(r.lastRisk.Data) != `"pending"` {
		t.Fatal("stale ready available to replacement subscription")
	}
	if len(ch) != 1 {
		t.Fatalf("stale queue of %d", len(ch))
	}
	e := <-ch
	if e.Channel != "riskSync" || string(e.Data) != `"pending"` {
		t.Fatalf("missing pending: %+v", e)
	}
	r.finishRiskSync(r.beginRiskSync(), nil)
	if string(r.lastRisk.Data) != `"ready"` {
		t.Fatal("fresh verification blocked")
	}
}

func TestLighterRiskEpochAndCoverage(t *testing.T) {
	ch := make(chan lighter.UserWSEvent, 2)
	r := &lighterUserStreamRunner{network: "testnet", accountIndex: 530, subs: map[uint64]chan lighter.UserWSEvent{1: ch}}
	r.invalidateLocked()
	old := r.riskEpoch
	r.finishRiskSync(old, nil)
	r.lastOrders = &lighter.UserWSEvent{Kind: "orders"}
	r.publishLocked(*r.lastOrders)
	r.publishLocked(*r.lastOrders)
	r.finishRiskSync(old, nil)
	if len(ch) != 1 || r.lastOrders != nil || !r.needsRisk || r.lastRisk.Data != "pending" || r.lastRisk.Gap {
		t.Fatal("unsafe cached ready after overflow")
	}
	if ev := <-ch; !ev.Gap || ev.Channel != "riskSync" || ev.Data != "pending" {
		t.Fatalf("gap: %+v", ev)
	}
	r.invalidateLocked()
	r.finishRiskSync(r.riskEpoch, context.DeadlineExceeded)
	if ev := <-ch; ev.Gap || ev.Data != "failed" {
		t.Fatal("failed reconciliation reported as ready or gap")
	}
	r.invalidateLocked()
	r.finishRiskSync(r.riskEpoch, nil)
	if ev := <-ch; ev.Gap || ev.Data != "ready" {
		t.Fatal("fresh recovery missing")
	}

	now := time.Date(2026, 12, 30, 3, 0, 0, 0, time.UTC)
	rows := make([]lighter.AccountTrade, lighterHistoryLimit)
	for i := range rows {
		rows[i] = lighter.AccountTrade{TradeID: int64(i + 1), TimestampMs: now.UnixMilli(), BidAccountID: 530, AskAccountID: 240}
	}
	check := func(v []lighter.AccountTrade, want bool) {
		t.Helper()
		if lighterHistoryComplete(v, 530, now) != want {
			t.Fatalf("history size %d want %v", len(v), want)
		}
	}
	check(nil, false)
	check(rows[:0], true)
	check(rows, false)
	rows[len(rows)-1].TimestampMs = now.Add(-4 * time.Hour).UnixMilli()
	check(rows, true)
	rows[0].BidAccountID = 10
	check(rows, false)
}
