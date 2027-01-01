package tradeexec

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/portfolio/margin"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

func TestPortfolioScope(t *testing.T) {
	accounts, hl, lt, ev := marginProfile()
	const now = marginTestTime
	const addr = marginTestAddress
	eq, up, rows, err := margin.Live(accounts, now, hl, lt)
	if err != nil {
		t.Fatal(err)
	}
	if eq != 95 || up != -4 || len(rows) != 2 {
		t.Errorf("live equity %v, uPnL %v rows %+v", eq, up, rows)
	}
	alias := hl.hlUserStreams["alias|mainnet|"+addr].lastWebData2
	original := alias.Data
	alias.Data = []byte(`{"clearinghouseState":{"marginSummary":{"accountValue":"101"},"assetPositions":[]}}`)
	if _, _, _, err := margin.Live(accounts, now, hl, lt); err == nil {
		t.Error("conflicting account aliases accepted")
	}
	alias.Data = original

	// A replacement payload can arrive at the very same millisecond.
	ev.Raw[len(ev.Raw)-5] = '9'
	if _, pnl, _, err := margin.Live(accounts, now, hl, lt); err != nil || pnl != -5 {
		t.Fatal("stale margin", pnl, err)
	}
	ev.Raw[len(ev.Raw)-5] = '8'

	bad := append([]tradeaccounts.VenueAccountPublic(nil), accounts...)
	bad[len(bad)-1].Venue = "hyperliquid"
	if _, _, _, err := margin.Live(bad, now, hl, lt); err == nil {
		t.Error("wrong venue identity valued")
	}
	ev.AccountIndex = 8
	if _, _, _, err := margin.Live(accounts, now, hl, lt); err == nil {
		t.Error("wrong Lighter account accepted")
	}
	ev.AccountIndex = 7
	ev.Timestamp -= 600000
	if _, _, _, err := margin.Live(accounts, now, hl, lt); err == nil {
		t.Error("stale account allowed a valuation")
	}
}

func TestExternalLossPositionDoesNotPostponeReconciliation(t *testing.T) {
	s := &LighterAdapter{VenueServices: &VenueServices{Closing: func() bool { return false }, NotifyLossGap: func(context.Context, string, string, error) {}}}
	s.JournalDelay = time.Hour
	defer s.stop()
	// Frequent position updates must not keep resetting the trade history timer.
	s.ScheduleLighterJournalAutoSync("A")
	pending := func() *time.Timer {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.timers["A"]
	}
	before := pending()
	ev := lighter.UserWSEvent{Network: "testnet", AccountIndex: 5, Kind: "account", Positions: []lighter.AccountPosition{{MarketID: 1, RealizedPnL: -4}}}
	if err := s.HandleLighterUserStreamNotifications("A", ev); !errors.Is(err, trade.ErrLossReconciliation) {
		t.Fatalf("position: %v", err)
	}
	if before == nil || pending() != before {
		t.Error("position postponed an existing trade history reconciliation")
	}
}

const marginTestTime = int64(1800000000000)
const marginTestAddress = "0x1111111111111111111111111111111111111111"

func marginProfile() ([]tradeaccounts.VenueAccountPublic, *HyperliquidAdapter, *LighterAdapter, *lighter.UserWSEvent) {
	hl, lt := new(HyperliquidAdapter), new(LighterAdapter)
	const now = marginTestTime
	const addr = marginTestAddress
	const watch = "0x2222222222222222222222222222222222222222"
	accounts := []tradeaccounts.VenueAccountPublic{}
	hl.hlUserStreams = map[string]*hlUserStreamRunner{}
	add := func(id, net, target string) {
		accounts = append(accounts, tradeaccounts.VenueAccountPublic{ID: id, AccountType: "hyperliquid_api", Venue: "hyperliquid", Network: net, MainAddress: addr, HasCredentials: true})
		key := id + "|" + net + "|" + target
		hl.hlUserStreams[key] = &hlUserStreamRunner{key: key, network: net, address: target, lastWebData2: &hyperliquid.UserStreamEvent{Network: net, User: target, Timestamp: now, Data: []byte(`{"clearinghouseState":{"marginSummary":{"accountValue":"100"},"assetPositions":[{"position":{"unrealizedPnl":"4"}}]}}`)}}
	}
	add("a", "mainnet", addr)
	add("alias", "mainnet", addr)
	add("other", "testnet", addr)
	add("override", "mainnet", watch)
	accounts = append(accounts, tradeaccounts.VenueAccountPublic{ID: "b", AccountType: "lighter_api", Venue: "lighter", Network: "mainnet", LighterAccountIndex: 7, HasCredentials: true})
	key := "b|mainnet|7"
	collateral := 3.0
	ev := &lighter.UserWSEvent{Channel: "account_all/7", Kind: "account", AccountIndex: 7, Network: "mainnet", Timestamp: now, Collateral: &collateral, Positions: []lighter.AccountPosition{{UnrealizedPnL: -8}}, Raw: []byte(`{"collateral":"3","positions":{"1":{"position":"1","unrealized_pnl":"-8"}}}`)}
	lt.lighterUserStreams = map[string]*lighterUserStreamRunner{key: {accountID: "b", accountIndex: 7, network: "mainnet", lastAccountAll: ev}}

	return accounts, hl, lt, ev
}

func BenchmarkPortfolioRead(b *testing.B) {
	a, hl, lt, _ := marginProfile()
	b.ReportAllocs()
	for b.Loop() {
		eq, pnl, rows, err := margin.Live(a, marginTestTime, hl, lt)
		if err != nil || eq != 95 || pnl != -4 || len(rows) != 2 {
			b.Fatal("portfolio changed", err)
		}
	}
}

func TestLighterSnapshotJournalRecovery(t *testing.T) {
	s := &LighterAdapter{VenueServices: &VenueServices{Closing: func() bool { return false }, LoadedOrExistingTradeService: func() *trade.Service { return nil }}}
	s.SyncJournal = func(context.Context, tradeaccounts.Record) {}
	s.JournalDelay = time.Hour
	defer s.stop()
	if err := s.HandleLighterUserStreamNotifications("snapshot", lighter.UserWSEvent{Kind: "account", IsSnapshot: true, Network: "testnet", AccountIndex: 530}); err != nil || s.timers["snapshot"] == nil {
		t.Fatal("reconnect without a trades snapshot missed Journal recovery", err)
	}
	e := lighter.UserWSEvent{Kind: "trades", IsSnapshot: true, Network: "testnet", AccountIndex: 530, Trades: []lighter.AccountTrade{{TradeID: 1, BidAccountID: 530}}}
	if err := s.HandleLighterUserStreamNotifications("LT", e); err != nil {
		t.Fatal(err)
	}
	if s.timers["LT"] == nil {
		t.Fatal("missed snapshot recovery")
	}
}
