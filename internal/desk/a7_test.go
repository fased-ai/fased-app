package desk

import (
	"context"
	"encoding/csv"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestA7Observations(t *testing.T) {
	ctx := t.Context()
	cfg := trade.Config{DataDir: t.TempDir(), OnVerifiedFill: func(context.Context, trade.Effect) bool { t.Error("invented delivery"); return false }}
	var batch []hyperliquid.UserFill
	for i := int64(1); i <= 11; i++ {
		batch = append(batch, hyperliquid.UserFill{Coin: "BTC", Oid: uint64(i), Tid: i, Time: 1700000000123 + i, Side: "A", Px: "22000", Sz: "2", Fee: "1", FeeToken: "USDC"})
	}
	for pass := 0; pass < 2; pass++ {
		ts, e := trade.NewService(cfg)
		if e != nil {
			t.Fatal(e)
		}
		ref := trade.VenueOrderRef{Venue: "hyperliquid", Network: "testnet", AccountID: "venue:one"}
		if e = tradeexec.ReconcileHLFills(ctx, ts, ref, batch, nil); e != nil {
			t.Fatal(e)
		}
		s := Sources{CustodyBackend: func() (custody.Backend, error) { return transferHistory{}, nil }, TradeService: func() (*trade.Service, error) { return ts, nil }, Now: time.Now}
		data, _, e := s.BuildTaxExportCSV(ctx, "standard", "testnet")
		ts.Close()
		rows, readErr := csv.NewReader(strings.NewReader(string(data))).ReadAll()
		if readErr != nil || len(rows) < 12 || len(rows[0]) != 18 || rows[0][16] != "Cluster" || rows[0][17] != "PlanLink" {
			t.Fatal(readErr, len(rows))
		}
		if e != nil || strings.Count(string(data), "plan_unresolved") != 11 {
			t.Errorf("pass %d: unresolved rows %d %v", pass, strings.Count(string(data), "plan_unresolved"), e)
		}
	}
}

func TestA7HistoricalJournal(t *testing.T) {
	ctx := t.Context()
	svc, e := NewService(Config{DataDir: t.TempDir(), Now: time.Now})
	if e != nil {
		t.Fatal(e)
	}
	defer svc.Close()
	var batch []hyperliquid.UserFill
	for i, x := range [][4]string{{"49002", ".00030", ".006615", "0"}, {"48959", ".00025", ".005507", "-.01075"}, {"48956", ".00004", ".000881", "-.00184"}, {"48939", ".00001", ".000220", "-.00063"}} {
		id := int64(i + 1)
		f := hyperliquid.UserFill{Coin: "BTC", Time: 1798500551023 + id, Oid: uint64(id), Tid: id, Dir: "Close Long", Side: "A", Px: x[0], Sz: x[1], Fee: x[2], FeeToken: "USDC", ClosedPnl: x[3]}
		if i == 0 {
			f.Dir = "Open Long"
			f.Side = "B"
		}
		batch = append(batch, f)
	}
	match := func(b []hyperliquid.UserFill) []JournalEntry {
		return MatchHyperliquidRoundTrips("one", "testnet", tradeexec.HyperliquidJournal(b, nil, 0))
	}
	r := match(batch)
	if len(r) != 3 {
		t.Fatal(r)
	}
	for _, b := range [][]hyperliquid.UserFill{batch[1:], append([]hyperliquid.UserFill(nil), batch...)} {
		if len(b) == 4 {
			b[0].Fee = ""
		}
		if u := match(b); len(u) != 3 || u[0].CycleID != "hl_unresolved" {
			t.Error("unverified close classified as net")
		}
	}
	for _, mutate := range []func(*hyperliquid.UserFill){
		func(x *hyperliquid.UserFill) { x.FeeToken = "BTC" },
		func(x *hyperliquid.UserFill) { x.Fee = "NaN" },
		func(x *hyperliquid.UserFill) { x.FeeToken = "" },
	} {
		b := append([]hyperliquid.UserFill(nil), batch...)
		mutate(&b[1])
		if u := match(b); len(u) != 3 || u[0].CycleID != "hl_unresolved" {
			t.Fatal("missing closing fee accepted", u)
		}
	}
	conflict := append([]hyperliquid.UserFill(nil), batch...)
	conflict = append(conflict, batch[0])
	conflict[4].Fee = "0"
	if u := match(conflict); len(u) != 3 || u[0].CycleID != "hl_unresolved" {
		t.Fatal("conflicting duplicate accepted")
	}
	partial, err := NewService(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer partial.Close()
	if _, _, err = partial.ingest(ctx, match(batch[1:])); err != nil {
		t.Fatal(err)
	}
	if a, err := partial.AnalyzeJournal(ctx, JournalFilter{}); err != nil || a.ExcludedGrossOnly != 3 || a.TotalTrades != 0 {
		t.Fatal(a.TotalTrades, a.ExcludedGrossOnly, err)
	}
	if _, _, err = partial.ingest(ctx, r); err != nil {
		t.Fatal(err)
	}
	if a, err := partial.AnalyzeJournal(ctx, JournalFilter{}); err != nil || a.TotalTrades != 3 || a.ExcludedGrossOnly != 0 {
		t.Fatal(a.TotalTrades, a.ExcludedGrossOnly, err)
	}
	old := append([]JournalEntry(nil), r...)
	for i := range old {
		j := &old[i]
		j.CycleID = "hl_roundtrip"
		j.PnLUSD += j.FeeUSD
		j.FeeUSD = 0
		j.Notes = "keep"
	}
	if n, _, e := svc.ingest(ctx, old); e != nil || n != 3 {
		t.Fatal(n, e)
	}
	db := svc.store.db
	bad := r[0]
	bad.PnLUSD -= .01
	if _, _, e := svc.ingest(ctx, []JournalEntry{bad}); e == nil {
		t.Fatal("changed gross accepted")
	}
	if _, e = db.Exec("CREATE TRIGGER fail_a7 BEFORE INSERT ON desk_journal_revisions BEGIN SELECT RAISE(ABORT,'disk full'); END"); e != nil {
		t.Fatal(e)
	}
	if _, _, e := svc.ingest(ctx, r); e == nil {
		t.Fatal("lost revision")
	}
	if _, e = db.Exec("DROP TRIGGER fail_a7"); e != nil {
		t.Fatal(e)
	}
	for range 2 {
		if n, _, e := svc.ingest(ctx, r); e != nil || n != 0 {
			t.Fatal(n, e)
		}
	}
	var n int
	var fees, pnl float64
	if e = db.QueryRow("SELECT count(*),sum(fee_usd),sum(pnl_usd) FROM desk_journal WHERE notes='keep' AND cycle_id='hl_verified_net'").Scan(&n, &fees, &pnl); e != nil || n != 3 || math.Round(fees*1e8) != 1322300 || math.Round(pnl*1e8) != -2644300 {
		t.Fatal(e, n, fees, pnl)
	}
	if e = db.QueryRow("SELECT count(*),sum(pnl_usd) FROM desk_journal_revisions").Scan(&n, &pnl); e != nil || n != 3 || math.Round(pnl*1e8) != -1322000 {
		t.Fatal(n, e, pnl)
	}
	if _, _, e := svc.ingest(ctx, old); e == nil {
		t.Fatal("downgrade")
	}
}
