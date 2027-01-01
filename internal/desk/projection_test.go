package desk

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/portfolio"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestJournalProjectionReplayAndScope(t *testing.T) {
	// Two purchases at different prices distinguish average cost from FIFO.
	event := func(id, qty, cash string, at int64) trade.Effect {
		e := trade.Effect{ID: id, Kind: "swap", AtMS: at, Ref: trade.VenueOrderRef{AccountID: "wallet:a", Network: "mainnet-beta", Venue: "solana"}}
		accounting.Post(&e, "mint", qty, "swap")
		accounting.Post(&e, onchain.USDC, cash, "swap")
		return e
	}
	now := time.Now()
	at := now.UnixMilli() - 1000
	a, b, c := event("a", "-2", "20", at), event("b", "-2", "60", at+1), event("c", "1", "-25", at+2)
	events := []trade.Effect{c, a, b, a, c}
	rows := solanaCloses("mainnet-beta", "a", "mint", "TOKEN", accounting.WalletBasis("mint", "a", events))
	projection := portfolio.PositionMarkers("mint", "a", accounting.WalletBasis("mint", "a", events), 0)
	if len(rows) != 1 || rows[0].PnLUSD != 5 || rows[0].EntryPrice != 20 || rows[0].PnLUSD != projection.RealizedPnLUSD || projection.NetPosition != 3 {
		t.Fatal(rows, projection)
	}
	if bad := solanaCloses("mainnet-beta", "a", "mint", "TOKEN", accounting.WalletBasis("mint", "a", []trade.Effect{c})); len(bad) > 0 {
		t.Fatal("unmatched close", bad)
	}
	cfg := Config{DataDir: t.TempDir(), Now: func() time.Time { return now }}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.UpsertExternalJournalEntry(ctx, rows[0]); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	note := "reviewed"
	if _, err := svc.AnnotateJournalEntry(ctx, rows[0].ID, JournalAnnotateInput{Notes: &note}); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	svc, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if n, skipped, err := svc.ingest(ctx, rows); err != nil || n != 0 || skipped != 1 {
		t.Fatal("duplicate", n, skipped)
	}
	for _, mode := range []string{"testnet", "paper"} {
		r := rows[0]
		r.Mode = mode
		r.ID = mode
		r.PnLUSD = 100
		if _, err := svc.UpsertExternalJournalEntry(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	live, err := svc.ListJournalFiltered(ctx, JournalFilter{Mode: "live"})
	if err != nil || len(live) != 1 || live[0].Notes != note || live[0].PnLUSD != 5 {
		t.Fatal(live, err)
	}
	if _, err := svc.AnalyzeJournal(ctx, JournalFilter{}); err == nil {
		t.Fatal("mixed-mode total")
	}
	if got, err := svc.AnalyzeJournal(ctx, JournalFilter{Mode: "testnet"}); err != nil || got.TotalTrades != 1 {
		t.Fatal(got, err)
	}
}

type transferHistory struct{ custody.Backend }

func (transferHistory) ListWallets(context.Context) ([]custody.WalletPublic, error) {
	var wallets []custody.WalletPublic
	for _, id := range []string{"receiver", "sender", "alias"} {
		key := id
		if id == "alias" {
			key = "receiver"
		}
		wallets = append(wallets, custody.WalletPublic{ID: id, Name: id, PublicKey: key, RPC: custody.WalletRPCStatus{Cluster: "devnet"}})
	}
	return wallets, nil
}
func (transferHistory) FetchBalance(context.Context, string) (custody.BalanceResult, error) {
	return custody.BalanceResult{}, errors.New("offline")
}
func (transferHistory) ListLedgerEntries(_ context.Context, id string, _ int, _ int64, _ string) ([]custody.LedgerEntry, error) {
	if id != "sender" {
		return nil, nil
	}
	e := custody.LedgerEntry{WalletID: id, Cluster: "devnet", CreatedAt: 1700000000, Operation: "solana.transfer", TxSignature: "internal-tx", Destination: "receiver", State: custody.LedgerConfirmed, AmountHuman: "1", Asset: "SOL"}
	return []custody.LedgerEntry{e, e}, nil
}
func (transferHistory) FetchWalletHistoryPageFiltered(_ context.Context, id string, _ int, _ string, _ []string) ([]custody.OnchainTxRecord, error) {
	if id != "receiver" {
		return nil, nil
	}
	e := custody.OnchainTxRecord{Signature: "internal-tx", Direction: "in", Cluster: "devnet", Status: "confirmed", BlockTime: 1700000000, SOLDeltaLamports: 1e9, FeeLamports: 5000}
	external := e
	external.Signature = "external-tx"
	return []custody.OnchainTxRecord{e, e, external, external}, nil
}
func TestTaxCSVInternalTransferOnce(t *testing.T) {
	source := Sources{CustodyBackend: func() (custody.Backend, error) { return transferHistory{}, nil }, Now: time.Now}
	data, _, err := source.BuildTaxExportCSV(t.Context(), "standard", "devnet")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Count(text, "internal-tx") != 1 || strings.Count(text, "external-tx") != 1 || !strings.Contains(text, ",transfer,") || strings.Contains(text, "0.000005") {
		t.Fatal(text)
	}
}

func TestJournalMarketIdentity(t *testing.T) {
	a := lighter.AccountTrade{TradeID: 7, MarketID: 1, Symbol: "BTC", BidAccountID: 5, Price: 10, Size: 1, TimestampMs: 1700000000000}
	b := a
	b.AskAccountID = 5
	b.BidAccountID = 0
	b.Price = 20
	b.TradeID++
	b.TimestampMs++
	b.MarketID = 2
	if got := MatchLighterRoundTrips("a", "mainnet", 5, tradeexec.LighterJournal([]lighter.AccountTrade{a, b}, 5, nil, 0)); len(got) != 0 {
		t.Error("closed a different market with the same label")
	}
	b.MarketID = 1
	b.Symbol = "BTC-PERP"
	invalid := a
	invalid.Price = 0
	if got := MatchLighterRoundTrips("a", "mainnet", 5, tradeexec.LighterJournal([]lighter.AccountTrade{invalid, a, a, b}, 5, nil, 0)); len(got) != 1 || got[0].PnLUSD != 10 {
		t.Errorf("invalid fill hid the valid replay: %+v", got)
	}
	if got := MatchLighterRoundTrips("a", "mainnet", 5, tradeexec.LighterJournal([]lighter.AccountTrade{b, a, a}, 5, nil, 0)); len(got) != 1 || got[0].PnLUSD != 10 {
		t.Errorf("lost market on rename: %+v", got)
	}
	b.Symbol = "MARKET_1"
	if got := MatchLighterRoundTrips("a", "mainnet", 5, tradeexec.LighterJournal([]lighter.AccountTrade{a, b}, 5, map[int64]string{1: "BTC"}, 0)); len(got) != 1 || got[0].Symbol != "BTC" {
		t.Error("journal symbol diverged from reconciled instrument")
	}
	b.Price = math.Inf(1)
	if got := MatchLighterRoundTrips("a", "mainnet", 5, tradeexec.LighterJournal([]lighter.AccountTrade{a, b}, 5, nil, 0)); len(got) != 0 {
		t.Error("non-finite fill reached journal")
	}
	fill := hyperliquid.UserFill{Coin: "BTC", Tid: 8, Px: "20", Sz: "1", Dir: "Open Long"}
	bad := fill
	bad.Sz = "NaN"
	if got := tradeexec.HyperliquidJournal([]hyperliquid.UserFill{bad, fill, fill}, nil, 0); len(got) != 1 || got[0].Size != 1 {
		t.Errorf("expected one valid Hyperliquid fill: %+v", got)
	}
}
func TestJournalExactInventoryAndScope(t *testing.T) {
	event := func(id, qty, cash string, at int64) trade.Effect {
		e := trade.Effect{ID: id, Kind: "swap", AtMS: at, Ref: trade.VenueOrderRef{Venue: "solana", Network: "devnet", AccountID: "wallet:a"}}
		accounting.Post(&e, "mint", qty, "swap")
		accounting.Post(&e, onchain.USDC, cash, "swap")
		return e
	}
	rows := []trade.Effect{event("buy", "-0.3", "3", 1), event("part", "0.1", "-2", 2), event("last", "0.2", "-4", 3)}
	if got := solanaCloses("mainnet-beta", "a", "mint", "TOKEN", accounting.WalletBasis("mint", "a", rows)); len(got) != 0 {
		t.Error("devnet close labeled live")
	}
	closed := solanaCloses("devnet", "a", "mint", "TOKEN", accounting.WalletBasis("mint", "a", rows))
	overview := portfolio.PositionMarkers("mint", "a", accounting.WalletBasis("mint", "a", rows), 1)
	if len(closed) != 2 || overview.RealizedPnLUSD != 3 || overview.NetPosition != 0 || overview.Count != 1 {
		t.Errorf("split close lost basis: %+v %+v", closed, overview)
	}
	conflict := event("buy", "-0.3", "30", 1)
	for _, r := range [][]trade.Effect{append(rows, conflict), append([]trade.Effect{conflict}, rows...)} {
		if got := solanaCloses("devnet", "a", "mint", "TOKEN", accounting.WalletBasis("mint", "a", r)); len(got) != 0 {
			t.Error("conflicting evidence produced realized profit")
		}
	}
}

func TestJournalCSVScopes(t *testing.T) {
	idx := map[string]int{"symbol": 0, "side": 1, "px": 2, "sz": 3, "mode": 4, "account_id": 5, "time": 6}
	rows := [][]string{{"BTC", "buy", "10", "1", "live", "a", "1700000000"}, {"BTC", "sell", "20", "1", "paper", "a", "1700000001"}, {"BTC", "sell", "30", "1", "live", "b", "1700000002"}, {"BTC", "sell", "40", "1", "live", "a", "1700000003"}}
	entries, _ := parseCSVBatch(idx, rows, "hyperliquid", "", nil, 1700000010000)
	var matches int
	for _, e := range entries {
		if e.Reason == "CSV FIFO round-trip" {
			matches++
			if e.PnLUSD != 30 {
				t.Errorf("wrong close: %v", e.PnLUSD)
			}
		}
	}
	if matches != 1 {
		t.Errorf("matched %d", matches)
	}
}

type multiAssetTransfer struct{ transferHistory }

func (m multiAssetTransfer) FetchWalletHistoryPageFiltered(ctx context.Context, id string, n int, before string, skip []string) ([]custody.OnchainTxRecord, error) {
	rows, err := m.transferHistory.FetchWalletHistoryPageFiltered(ctx, id, n, before, skip)
	for i := range rows {
		if rows[i].Signature == "internal-tx" {
			rows[i].TokenDeltas = []custody.OnchainTokenDelta{{Mint: onchain.USDC, Symbol: "USDC", DeltaHuman: "2"}}
		}
	}
	return rows, err
}
func TestTaxTransferDoesNotHideOtherAssets(t *testing.T) {
	source := Sources{CustodyBackend: func() (custody.Backend, error) { return multiAssetTransfer{}, nil }, Now: time.Now}
	data, _, err := source.BuildTaxExportCSV(t.Context(), "standard", "devnet")
	if err != nil || strings.Count(string(data), "internal-tx") != 2 || !strings.Contains(string(data), "USDC") {
		t.Fatalf("unrelated receipt lost: %s %v", data, err)
	}
}

type combinedReceipt struct{ transferHistory }

func (m combinedReceipt) FetchWalletHistoryPageFiltered(ctx context.Context, id string, n int, before string, skip []string) ([]custody.OnchainTxRecord, error) {
	rows, err := m.transferHistory.FetchWalletHistoryPageFiltered(ctx, id, n, before, skip)
	for i := range rows {
		if rows[i].Signature == "internal-tx" {
			rows[i].SOLDeltaLamports++
		}
	}
	return rows, err
}
func TestTaxTransferResidual(t *testing.T) {
	s := Sources{CustodyBackend: func() (custody.Backend, error) { return combinedReceipt{}, nil }, Now: time.Now}
	for _, format := range []string{"standard", "cointracker", "koinly"} {
		data, _, err := s.BuildTaxExportCSV(t.Context(), format, "devnet")
		if err != nil || !strings.Contains(string(data), "0.000000001") || strings.Count(string(data), "\n") != 4 {
			t.Errorf("%s lost additional lamport or duplicated transfer: %s %v", format, data, err)
		}
	}
}

type interruptedHistory struct {
	transferHistory
	offline bool
}

func (h *interruptedHistory) ListCachedWalletHistory(context.Context, string, int) ([]custody.OnchainTxRecord, error) {
	if h.offline {
		return nil, errors.New("cache unavailable")
	}
	return nil, nil
}

func TestJournalReportsInterruptedWalletSync(t *testing.T) {
	dir := t.TempDir()
	journal, err := NewService(Config{DataDir: dir, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	ts, err := trade.NewService(trade.Config{DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	h := &interruptedHistory{offline: true}
	s := Sources{Now: time.Now, Accounts: tradeaccounts.OpenBook(dir), TradeService: func() (*trade.Service, error) { return ts, nil }, CustodyBackend: func() (custody.Backend, error) { return h, nil }, Predictions: func() (tradeexec.PredictionHistory, error) { return nil, nil }}
	for _, offline := range []bool{true, false, false} {
		h.offline = offline
		report, err := s.Sync(t.Context(), journal)
		if err != nil || report["walletHistoryPartial"] != offline || report["synced"] != 0 {
			t.Errorf("offline=%v got %v %v", offline, report, err)
		}
	}
}

type exportHistory struct {
	transferHistory
	fault string
}

func (h *exportHistory) ListWallets(ctx context.Context) ([]custody.WalletPublic, error) {
	if h.fault == "list" {
		return nil, errors.New("private upstream detail")
	}
	return h.transferHistory.ListWallets(ctx)
}
func (h *exportHistory) ListLedgerEntries(ctx context.Context, id string, n int, ts int64, before string) ([]custody.LedgerEntry, error) {
	if h.fault == "ledger" && id == "sender" {
		return nil, errors.New("private upstream detail")
	}
	if h.fault == "unknown decimals" && id == "sender" {
		rows, err := h.transferHistory.ListLedgerEntries(ctx, id, n, ts, before)
		rows[0].Asset, rows[0].Mint, rows[0].AmountHuman, rows[0].AmountRaw = "XYZ", "unknown", "", 123000
		return rows, err
	}
	if (h.fault == "ledger limit" || h.fault == "ledger overflow") && id == "sender" {
		if ts == 0 {
			ts = 10002
		}
		var rows []custody.LedgerEntry
		for i := ts - 1; i > 0 && len(rows) < n; i-- {
			if i == 1 && h.fault == "ledger limit" {
				break
			}
			rows = append(rows, custody.LedgerEntry{ID: fmt.Sprint(i), CreatedAt: i, WalletID: id, State: custody.LedgerReserved})
		}
		return rows, nil
	}
	if h.fault == "stalled ledger" {
		return make([]custody.LedgerEntry, n), nil
	}
	return h.transferHistory.ListLedgerEntries(ctx, id, n, ts, before)
}
func (h *exportHistory) FetchWalletHistoryPageFiltered(ctx context.Context, id string, n int, before string, skip []string) ([]custody.OnchainTxRecord, error) {
	switch h.fault {
	case "page", "stalled history", "limit", "overflow":
		if before != "" && h.fault == "page" {
			return nil, errors.New("private upstream detail")
		}
		var offset int
		if before != "" && h.fault != "stalled history" {
			fmt.Sscanf(before, "sig%d", &offset)
		}
		count := 500
		if h.fault == "overflow" {
			count++
		}
		var rows []custody.OnchainTxRecord
		for i := offset + 1; i <= min(offset+n, count); i++ {
			rows = append(rows, custody.OnchainTxRecord{Signature: fmt.Sprintf("sig%d", i), Cluster: "devnet", Status: "confirmed", BlockTime: 1700000000, Direction: "in", SOLDeltaLamports: 1})
		}
		return rows, nil
	}
	return h.transferHistory.FetchWalletHistoryPageFiltered(ctx, id, n, before, skip)
}
func TestStep6ExportCoverage(t *testing.T) {
	h := &exportHistory{}
	s := Sources{Now: time.Now, CustodyBackend: func() (custody.Backend, error) {
		if h.fault == "backend" {
			return nil, errors.New("private upstream detail")
		}
		return h, nil
	}}
	for _, fault := range []string{"backend", "list", "ledger", "unknown decimals", "page", "stalled history", "stalled ledger", "cancelled", "limit", "overflow", "ledger limit", "ledger overflow"} {
		t.Run(fault, func(t *testing.T) {
			h.fault = fault
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if fault == "cancelled" {
				cancel()
			}
			data, meta, err := s.BuildTaxExportCSV(ctx, "standard", "devnet")
			if strings.HasSuffix(fault, "limit") || strings.HasSuffix(fault, "overflow") {
				if err != nil || meta.Partial != strings.HasSuffix(fault, "overflow") || strings.Contains(meta.Filename, "partial") != meta.Partial {
					t.Fatalf("wrong boundary metadata: %v %v", meta, err)
				}
				if !strings.HasPrefix(fault, "ledger") && strings.Count(string(data), "onchain.receive") != 1000 {
					t.Fatalf("wrong boundary coverage: %v %v", meta, err)
				}
			} else if err == nil || len(data) != 0 || strings.Contains(err.Error(), "private upstream detail") {
				t.Fatalf("export returned %d bytes, err=%v", len(data), err)
			}
			h.fault = ""
			data, _, err = s.BuildTaxExportCSV(t.Context(), "standard", "devnet")
			if err != nil || strings.Count(string(data), "external-tx") != 1 {
				t.Fatalf("retry failed: %v", err)
			}
		})
	}
}

func TestJournalModePersistence(t *testing.T) {
	ctx := t.Context()
	idx := map[string]int{"symbol": 0, "side": 1, "px": 2, "sz": 3, "mode": 4, "account_id": 5, "time": 6, "network": 7}
	rows := [][]string{}
	for _, m := range []string{"live", "testnet", "paper"} {
		rows = append(rows, []string{"BTC", "buy", "10", "1", m, "a", "1700000000", ""}, []string{"BTC", "sell", "15", "1", m, "a", "1700000001", ""})
	}
	entries, _ := parseCSVBatch(idx, rows, "hyperliquid", "", nil, 1700000010000)
	if len(entries) != 3 {
		t.Fatal(entries)
	}
	cfg := Config{DataDir: t.TempDir(), Now: time.Now}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if n, _, err := svc.ingest(ctx, entries); err != nil || n != 3 {
		t.Fatal("imports", n)
	}
	svc.Close()
	svc, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if _, err := svc.AnalyzeJournal(ctx, JournalFilter{}); err == nil {
		t.Error("mixed imported environments included in one analysis")
	}
	for _, m := range []string{"live", "testnet", "paper"} {
		scope := m
		if m == "live" {
			scope = "observed"
		}
		v, err := svc.ListJournalFiltered(ctx, JournalFilter{Mode: scope})
		if err != nil || len(v) != 1 || v[0].Mode != m || v[0].PnLUSD != 5 {
			t.Errorf("lost %s FIFO scope: %+v %v", m, v, err)
		}
	}
}
func TestJournalConflictingReplay(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	e := JournalEntry{ID: "id", Mode: "live", Source: "solana", Venue: "solana", TicketID: "tx", Symbol: "ABC", PnLUSD: 2}
	if _, err = s.UpsertExternalJournalEntry(ctx, e); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"environment", "source", "receipt"} {
		conflict := e
		conflict.PnLUSD = 100
		switch field {
		case "environment":
			conflict.Mode = "paper"
		case "source":
			conflict.Source = "csv"
		case "receipt":
			conflict.TicketID = "other"
		}
		if _, err = s.UpsertExternalJournalEntry(ctx, conflict); err == nil {
			t.Errorf("replaced %s", field)
		}
	}
	v, err := s.ListJournalFiltered(ctx, JournalFilter{Mode: "live"})
	if err != nil || len(v) != 1 || v[0].PnLUSD != 2 {
		t.Error("original changed", v, err)
	}
}
func TestJournalScopedClose(t *testing.T) {
	pos := accounting.WalletPosition{Movements: []accounting.WalletMovement{{Network: "mainnet-beta", Wallet: "other", Signature: "tx", Side: "sell", Quantity: 1, ValueUSD: 10, CostUSD: 1, BasisKnown: true}}}
	if len(solanaCloses("mainnet-beta", "a", "mint", "A", pos)) != 0 {
		t.Error("other wallet produced a journal close")
	}
}

type repeatedAsset struct{ multiAssetTransfer }

func (m repeatedAsset) FetchWalletHistoryPageFiltered(ctx context.Context, id string, n int, before string, skip []string) ([]custody.OnchainTxRecord, error) {
	rows, err := m.multiAssetTransfer.FetchWalletHistoryPageFiltered(ctx, id, n, before, skip)
	for i := range rows {
		rows[i].TokenDeltas = append(rows[i].TokenDeltas, rows[i].TokenDeltas...)
	}
	return rows, err
}
func TestTaxTransferDuplicateAsset(t *testing.T) {
	s := Sources{CustodyBackend: func() (custody.Backend, error) { return repeatedAsset{}, nil }, Now: time.Now}
	if data, _, err := s.BuildTaxExportCSV(t.Context(), "standard", "devnet"); err == nil || len(data) > 0 {
		t.Error("duplicate receipt asset exported")
	}
}

func TestJournalPaperAttribution(t *testing.T) {
	ctx := t.Context()
	svc, err := NewService(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	src := Sources{DeskService: func() (*Service, error) { return svc, nil }, Now: time.Now}
	pos := trade.PaperPosition{ID: "p", TaskID: "task", Symbol: "BTC", Quantity: 2, FeesUSD: 1, RealizedPnLUSD: 10, FundingUSD: -2}
	var amount int64
	err = src.RecordPaperClose(ctx, pos, 10, "closed", func(_ context.Context, id string, n int64, note string) error {
		amount = n
		return context.DeadlineExceeded
	})
	if !errors.Is(err, context.DeadlineExceeded) || amount != 7000000 {
		t.Fatal(err, amount)
	}
	if ok, err := svc.UpsertExternalJournalEntry(ctx, PaperEntry(pos, 10, "", time.Now().UnixMilli())); err != nil || ok {
		t.Fatal("duplicated close", ok, err)
	}
	rows, err := svc.ListJournalFiltered(ctx, JournalFilter{Mode: "paper"})
	if err != nil || len(rows) != 1 || rows[0].PnLUSD != 7 {
		t.Fatal(rows, err)
	}
}

func TestJournalLiveScopeBeforeLimit(t *testing.T) {
	s, err := NewService(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	for i, source := range []string{"solana", "manual", "csv", "replay", "watch"} {
		if _, err = s.UpsertExternalJournalEntry(ctx, JournalEntry{ID: source, Mode: "live", Source: source, Venue: "solana", CreatedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	live, err := s.ListJournalFiltered(ctx, JournalFilter{Mode: "live", Limit: 1})
	if err != nil || len(live) != 1 || live[0].Source != "solana" {
		t.Error("observations displaced live receipt", live, err)
	}
	for _, mode := range []string{"", "  "} {
		if _, err := s.AnalyzeJournal(ctx, JournalFilter{Mode: mode}); err == nil {
			t.Errorf("analytics mixed observations with live for %q", mode)
		}
	}
}

type receiptHistory struct {
	transferHistory
	rows  []custody.OnchainTxRecord
	watch bool
}

func (h receiptHistory) ListWallets(context.Context) ([]custody.WalletPublic, error) {
	w := custody.WalletPublic{ID: "receiver", PublicKey: "receiver", Name: "receiver", Role: custody.RoleTrading, RPC: custody.WalletRPCStatus{Cluster: "devnet"}}
	if h.watch {
		w.Custody = custody.CustodyWatch
	}
	return []custody.WalletPublic{w}, nil
}

func (h receiptHistory) FetchWalletHistoryPageFiltered(context.Context, string, int, string, []string) ([]custody.OnchainTxRecord, error) {
	return h.rows, nil
}

func TestWalletReceiptExportParity(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "external", Direction: "in", Status: "confirmed", Cluster: "devnet", BlockTime: 1700000000, OwnerPaidFee: true, FeeLamports: 5000, SOLDeltaLamports: 999995000, OpeningSOL: "1", ClosingSOL: "1.999995"}
	h := receiptHistory{rows: []custody.OnchainTxRecord{tx, tx}}
	s := Sources{CustodyBackend: func() (custody.Backend, error) { return h, nil }, Now: time.Now}
	stmt := accounting.WalletStatement(accounting.WalletEffects("receiver", "devnet", nil, h.rows))
	if len(stmt) != 1 || !stmt[0].Reconciled || stmt[0].TransferIn != "1" || stmt[0].Fees != "0.000005" {
		t.Fatal(stmt)
	}
	for _, format := range []string{"standard", "cointracker", "koinly"} {
		data, _, err := s.BuildTaxExportCSV(t.Context(), format, "devnet")
		if err != nil || strings.Count(string(data), "\n") != 2 || strings.Contains(string(data), "0.999995") || !strings.Contains(string(data), ",1,") || !strings.Contains(string(data), ",0.000005,") {
			t.Errorf("%s amount or fee disagrees with statement: %s %v", format, data, err)
		}
	}
	h.watch = true
	if data, _, err := s.BuildTaxExportCSV(t.Context(), "standard", "devnet"); err != nil || strings.Contains(string(data), "external") {
		t.Errorf("watch-only custody entered owned history: %v", err)
	}
	h.watch = false
	h.rows[1].SOLDeltaLamports++
	if data, _, err := s.BuildTaxExportCSV(t.Context(), "standard", "devnet"); err == nil || len(data) > 0 {
		t.Error("contradictory receipt exported using first copy")
	}
}

func TestWalletReceiptFeeOnlyAndSmallDeposit(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "one-lamport", Direction: "in", Status: "confirmed", Cluster: "devnet", BlockTime: 1700000000, OwnerPaidFee: true, FeeLamports: 5000, SOLDeltaLamports: -4999}
	failed := tx
	failed.Signature = "failed"
	failed.Status = "failed"
	failed.SOLDeltaLamports = -5000
	h := receiptHistory{rows: []custody.OnchainTxRecord{tx, failed, failed}}
	s := Sources{CustodyBackend: func() (custody.Backend, error) { return h, nil }, Now: time.Now}
	data, _, err := s.BuildTaxExportCSV(t.Context(), "koinly", "devnet")
	if err != nil || strings.Count(string(data), "0.000005,") != 2 || strings.Count(string(data), "0.000000001,") != 1 || strings.Count(string(data), "deposit,") != 1 || strings.Count(string(data), "failed") != 1 {
		t.Fatalf("expected one measured deposit and two distinct payer fees: %s %v", data, err)
	}
}

type conflictingLedger struct{ transferHistory }

func (h conflictingLedger) ListLedgerEntries(ctx context.Context, id string, n int, ts int64, before string) ([]custody.LedgerEntry, error) {
	rows, err := h.transferHistory.ListLedgerEntries(ctx, id, n, ts, before)
	if len(rows) > 1 {
		rows[1].AmountHuman = "2"
	}
	return rows, err
}
func TestWalletExportConflictingTransfer(t *testing.T) {
	s := Sources{CustodyBackend: func() (custody.Backend, error) { return conflictingLedger{}, nil }, Now: time.Now}
	if data, _, err := s.BuildTaxExportCSV(t.Context(), "standard", "devnet"); err == nil || len(data) > 0 {
		t.Error("conflicting amounts for one confirmed signature must not produce an export")
	}
}

func TestVenueExportUsesStoredPostingsAfterRestart(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	open := func() *trade.Service {
		s, err := trade.NewService(trade.Config{DataDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	ts := open()
	ref := trade.VenueOrderRef{Venue: "hyperliquid", Network: "testnet", AccountID: "venue:one"}
	spot := hyperliquid.UserFill{Coin: "ETH/BTC", Oid: 3, Tid: 12, Time: 1700000000123, Side: "B", Px: "0.010000009", Sz: "0.1", Fee: "-0.00001", FeeToken: "ETH"}
	perp := hyperliquid.UserFill{Coin: "BTC", Oid: 4, Tid: 13, Time: 1700000000124, Side: "A", Px: "22000", Sz: "2", Fee: "1", FeeToken: "USDC"}
	if err := tradeexec.ReconcileHLFills(ctx, ts, ref, []hyperliquid.UserFill{spot, perp, spot}, nil); err != nil {
		t.Fatal(err)
	}
	if err := ts.Close(); err != nil {
		t.Fatal(err)
	}
	ts = open()
	defer ts.Close()
	s := Sources{CustodyBackend: func() (custody.Backend, error) { return transferHistory{}, nil }, TradeService: func() (*trade.Service, error) { return ts, nil }, Now: time.Now}
	for _, format := range []string{"standard", "koinly", "cointracker"} {
		data, meta, err := s.BuildTaxExportCSV(ctx, format, "testnet")
		got := string(data)
		sent, received, rebate := ",0.0010000009,BTC,", ",0.1,ETH,", ",0.00001,ETH,"
		if format == "standard" {
			sent, received, rebate = ",BTC,0.0010000009,", ",ETH,0.1,", ",ETH,0.00001,"
			if !strings.Contains(got, ",sell,BTC,2,,filled,13,exposure,") || meta == nil || meta.Partial {
				t.Errorf("standard missing exposure detail: %s", got)
			}
		}
		if err != nil || strings.Count(got, "\n") != 4 || !strings.Contains(got, sent) || !strings.Contains(got, received) || !strings.Contains(got, rebate) || !strings.Contains(got, ",1,USDC,") || strings.Contains(got, "44000") || strings.Contains(got, "ETH/BTC") {
			t.Errorf("%s expected exact spot legs, one rebate and perp fee without notional transfer: %s %v", format, got, err)
		}
		if format != "standard" && (meta == nil || !meta.Partial) {
			t.Errorf("%s cannot represent perp exposure", format)
		}
	}
}

type swapHistory struct{ receiptHistory }

func (h swapHistory) ListLedgerEntries(context.Context, string, int, int64, string) ([]custody.LedgerEntry, error) {
	return []custody.LedgerEntry{{WalletID: "receiver", Cluster: "devnet", State: custody.LedgerConfirmed, CreatedAt: 1700000000, TxSignature: "swap-sig", Operation: "jupiter.swap", Asset: "SOL", Mint: onchain.SOL, AmountHuman: "1", OutputMint: onchain.USDC, QuotedOutRaw: 999000000}}, nil
}

// The filtered history endpoint omits signatures already in the signer ledger.
func (h swapHistory) FetchWalletHistoryPageFiltered(context.Context, string, int, string, []string) ([]custody.OnchainTxRecord, error) {
	return nil, nil
}

func (h swapHistory) ListCachedWalletHistory(context.Context, string, int) ([]custody.OnchainTxRecord, error) {
	return h.rows, nil
}

func TestWalletExportMeasuredSwapOnly(t *testing.T) {
	tx := custody.OnchainTxRecord{Signature: "swap-sig", Direction: "swap", Status: "confirmed", Cluster: "devnet", BlockTime: 1700000001, OwnerPaidFee: true, FeeLamports: 5000, SOLDeltaLamports: -1000005000, TokenDeltas: []custody.OnchainTokenDelta{{Mint: onchain.USDC, DeltaHuman: "+120.000001", Decimals: 6}}}
	h := swapHistory{}
	s := Sources{CustodyBackend: func() (custody.Backend, error) { return h, nil }, Now: time.Now}
	check := func(measured bool) {
		t.Helper()
		data, meta, err := s.BuildTaxExportCSV(t.Context(), "standard", "devnet")
		got := string(data)
		if err != nil || meta == nil || meta.Partial == measured || strings.Count(got, "swap-sig") != 1 || strings.Contains(got, "999") || strings.Contains(got, ",USDC,120.000001,0.000005,") != measured {
			t.Errorf("measured=%v, metadata=%+v: %s %v", measured, meta, got, err)
		}
	}
	check(false)
	h.rows = []custody.OnchainTxRecord{tx}
	check(true)
	h.rows[0].Cluster = "mainnet-beta"
	check(false)
	h.rows[0] = tx
	h.rows[0].SOLDeltaLamports--
	check(false)
	h.rows[0] = tx
	h.rows[0].BlockTime -= 2
	check(false)
}

func TestJournalPredictionHistoryOnly(t *testing.T) {
	calls := 0
	src := Sources{
		CustodyBackend: func() (custody.Backend, error) { return &interruptedHistory{}, nil },
		PredictionTargets: func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error) {
			return []tradeaccounts.PredictionTarget{{QueryAddress: "test"}}, nil
		},
		Predictions: tradeexec.PredictionExecution{Runtime: func() (*tradeexec.PredictionRuntime, error) {
			calls++
			return &tradeexec.PredictionRuntime{}, nil
		}}.OpenHistory,
	}
	if _, err := src.collectPolymarketJournalEntries(t.Context()); err == nil || calls != 1 {
		t.Fatal("missing read client masked", calls, err)
	}
}

func TestLighterTestnetSmallRoundTrip(t *testing.T) {
	rows := MatchLighterRoundTrips("lt", "testnet", 530, []tradeexec.JournalFill{
		{TradeID: 1, MarketID: 4096, Symbol: "BTC", AtMS: 1798495791083, Size: .0003, Price: 48708.5, Side: "BUY"},
		{TradeID: 2, MarketID: 4096, Symbol: "BTC", AtMS: 1798495871083, Size: .0003, Price: 48718.9, Side: "SELL"},
	})
	if len(rows) != 1 || rows[0].PnLUSD != .003120 || rows[0].FeeUSD != 0 || rows[0].Mode != "testnet" {
		t.Fatalf("testnet projection %+v", rows)
	}
}

func TestBlock3SplitFeePrecision(t *testing.T) {
	var total int64
	for _, x := range []struct {
		amount, fee, net float64
		feeE8, lossE8    int64
	}{
		{.00025, .01101950, -.02176950, 1101950, 2176950},
		{.00004, .001763, -.003603, 176300, 360300},
		{.00001, .00044050, -.00107050, 44050, 107050},
	} {
		row := closedVenueEntry(JournalEntry{Seat: "hyperliquid"}, tradeexec.JournalFill{Symbol: "BTC", AtMS: 1798500601835}, "testnet", 49002, x.amount, x.fee, 1798500551023, x.net)
		got := int64(math.Round(row.FeeUSD * 1e8))
		if got != x.feeE8 || int64(math.Round(-row.PnLUSD*1e8)) != x.lossE8 {
			t.Errorf("qty %g fee %.8f net %.8f", x.amount, row.FeeUSD, row.PnLUSD)
		}
		total += got
	}
	if total != 1322300 {
		t.Fatalf("fees %d", total)
	}
}
