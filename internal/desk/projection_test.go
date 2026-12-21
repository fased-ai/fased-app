package desk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/portfolio"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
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
	projection := portfolio.ConfirmedWalletMarkers("mint", "a", events, 0)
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
	if n, skipped := svc.ingest(ctx, rows); n != 0 || skipped != 1 {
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
	if got := MatchLighterRoundTrips("a", "mainnet", 5, []lighter.AccountTrade{a, b}, nil, 0); len(got) != 0 {
		t.Error("closed a different market with the same label")
	}
	b.MarketID = 1
	b.Symbol = "BTC-PERP"
	if got := MatchLighterRoundTrips("a", "mainnet", 5, []lighter.AccountTrade{b, a, a}, nil, 0); len(got) != 1 || got[0].PnLUSD != 10 {
		t.Errorf("lost market on rename: %+v", got)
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
	overview := portfolio.ConfirmedWalletMarkers("mint", "a", rows, 1)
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
	s := Sources{Now: time.Now, Accounts: tradeaccounts.OpenBook(dir), TradeService: func() (*trade.Service, error) { return ts, nil }, CustodyBackend: func() (custody.Backend, error) { return h, nil }, Predictions: func() (*predictions.PolymarketClient, error) { return nil, nil }}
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
