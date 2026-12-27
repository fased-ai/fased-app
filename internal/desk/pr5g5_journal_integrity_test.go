package desk

import (
	"math"
	"testing"
	"time"
)

func TestPR5G5JournalTrueRiskPartialPatchAndNoSLAnalytics(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Entry without stop must have InitialRiskUSD=0 and PnLR=0 (never fabricated 2%).
	noSL, err := svc.CreateJournalEntry(t.Context(), JournalCreateInput{
		ID:         "pr5g5-no-sl",
		Source:     "manual",
		Venue:      "hyperliquid",
		Symbol:     "BTC",
		Side:       "long",
		EntryPrice: 50000,
		ExitPrice:  51000,
		Quantity:   0.5,
		PnLUSD:     500,
		SetupTag:   "momentum",
		Tags:       []string{"btc", "trend"},
		Notes:      "Original note",
		CreatedAt:  now.Add(-2 * time.Hour).UnixMilli(),
		ClosedAt:   now.Add(-90 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if noSL.InitialRiskUSD != 0 || noSL.RiskUSD != 0 || noSL.PnLR != 0 || HasDefinedRisk(noSL) {
		t.Fatalf("expected zero risk/R when no SL provided, got %+v", noSL)
	}

	// 2. Partial PATCH updating only StopPrice must preserve SetupTag/Tags/Notes AND compute InitialRiskUSD/PnLR.
	stopPx := 49500.0
	patched, err := svc.AnnotateJournalEntry(t.Context(), noSL.ID, JournalAnnotateInput{
		StopPrice: &stopPx,
	})
	if err != nil {
		t.Fatal(err)
	}
	if patched.SetupTag != "momentum" || len(patched.Tags) != 2 || patched.Notes != "Original note" {
		t.Fatalf("partial PATCH clobbered setup/tags/notes: %+v", patched)
	}
	if math.Abs(patched.InitialRiskUSD-250) > 1e-6 || math.Abs(patched.PnLR-2.0) > 1e-6 {
		t.Fatalf("expected initialRiskUsd=250 pnlR=2.0 after StopPrice patch, got risk=%v r=%v", patched.InitialRiskUSD, patched.PnLR)
	}

	// 3. Clearing StopPrice to 0 clears risk & PnLR.
	zeroStop := 0.0
	cleared, err := svc.AnnotateJournalEntry(t.Context(), noSL.ID, JournalAnnotateInput{
		StopPrice: &zeroStop,
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.InitialRiskUSD != 0 || cleared.PnLR != 0 || HasDefinedRisk(cleared) {
		t.Fatalf("expected clearing StopPrice to zero risk/R, got %+v", cleared)
	}

	// 4. Add a breakeven 0R trade WITH a real stop + a +3R trade WITH a real stop.
	// AnalyzeJournal must average ONLY the 2 stopped trades: (0 + 3) / 2 = 1.5R (excluding noSL).
	if _, err := svc.CreateJournalEntry(t.Context(), JournalCreateInput{
		ID:         "pr5g5-be-sl",
		Source:     "paper",
		Venue:      "hyperliquid",
		Symbol:     "ETH",
		Side:       "long",
		EntryPrice: 3000,
		ExitPrice:  3000,
		StopPrice:  2900,
		Quantity:   1,
		PnLUSD:     0,
		CreatedAt:  now.Add(-1 * time.Hour).UnixMilli(),
		ClosedAt:   now.Add(-45 * time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateJournalEntry(t.Context(), JournalCreateInput{
		ID:         "pr5g5-win-3r",
		Source:     "paper",
		Venue:      "hyperliquid",
		Symbol:     "SOL",
		Side:       "short",
		EntryPrice: 200,
		ExitPrice:  170,
		StopPrice:  210,
		Quantity:   10,
		PnLUSD:     300,
		CreatedAt:  now.Add(-30 * time.Minute).UnixMilli(),
		ClosedAt:   now.UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	analysis, err := svc.AnalyzeJournal(t.Context(), JournalFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if analysis.TotalTrades != 3 || analysis.RTradeCount != 2 {
		t.Fatalf("expected 3 total trades and 2 R-defined trades, got total=%d rCount=%d", analysis.TotalTrades, analysis.RTradeCount)
	}
	if math.Abs(analysis.AvgR-1.5) > 1e-6 {
		t.Fatalf("expected AvgR=1.5 across 0R and +3R stopped trades (excluding No SL), got %v", analysis.AvgR)
	}

	// 5. UpsertExternalJournalEntry must NOT overwrite non-zero MAE/MFE with 0.
	baseEntry := JournalEntry{
		ID:         "pr5g5-ext-1",
		CycleID:    "hl_roundtrip",
		Seat:       SeatID("hyperliquid"),
		Source:     "hyperliquid",
		Venue:      "hyperliquid",
		Symbol:     "BTC",
		Side:       "BUY",
		Mode:       "mainnet",
		Outcome:    OutcomeClosedWin,
		EntryPrice: 50000,
		ExitPrice:  51000,
		Quantity:   1,
		PnLUSD:     1000,
		MAEUSD:     180,
		MFEUSD:     1250,
		CreatedAt:  now.Add(-10 * time.Minute).UnixMilli(),
		ClosedAt:   now.UnixMilli(),
		UpdatedAt:  now.UnixMilli(),
	}
	if _, err := svc.UpsertExternalJournalEntry(t.Context(), baseEntry); err != nil {
		t.Fatal(err)
	}
	baseEntry.MAEUSD = 0
	baseEntry.MFEUSD = 0
	if _, err := svc.UpsertExternalJournalEntry(t.Context(), baseEntry); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.ListJournalFiltered(t.Context(), JournalFilter{Source: "hyperliquid", Limit: 50})
	if err != nil || len(rows) != 1 || rows[0].MAEUSD != 180 || rows[0].MFEUSD != 1250 {
		t.Fatalf("expected non-zero MAE/MFE preserved on zero-value re-upsert, got %+v err=%v", rows, err)
	}
}

func TestPR5G5CSVLosslessAccountingNegativesSolanaMintAndFIFOFills(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
	svc, err := NewService(Config{
		DataDir: t.TempDir(),
		Now:     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Lossless CSV with accounting negative, stop/target/MAE/MFE, and case-sensitive Solana Base58 mint.
	mint := "So11111111111111111111111111111111111111112"
	losslessCSV := "id,time,closedAt,source,venue,symbol,side,outcome,mode,entryPrice,exitPrice,stopPrice,targetPrice,quantity,initialRiskUsd,pnlUsd,pnlR,feeUsd,maeUsd,mfeUsd,setupTag,tags,notes,lesson\n" +
		"lossless-sol-1,2026-12-09T10:00:00Z,2026-12-09T11:30:00Z,solana,solana," + mint + ",BUY,CLOSED_LOSS,live,150,145,145,165,2,10,\"($12.50)\",-1.25,2.50,14.20,6.80,pullback,\"sol,swing\",Tight stop,Wait for bid\n"
	res, err := svc.ImportJournalCSV(t.Context(), JournalImportInput{CSV: losslessCSV})
	if err != nil || res.Imported != 1 || len(res.Entries) != 1 {
		t.Fatalf("lossless import failed: %+v err=%v", res, err)
	}
	got := res.Entries[0]
	if got.Symbol != mint {
		t.Fatalf("expected Solana Base58 mint preserved verbatim, got %q", got.Symbol)
	}
	if math.Abs(got.PnLUSD-(-12.50)) > 1e-6 || got.StopPrice != 145 || got.TargetPrice != 165 || got.MAEUSD != 14.20 || got.MFEUSD != 6.80 || got.Lesson != "Wait for bid" {
		t.Fatalf("lossless fields mismatch: %+v", got)
	}

	// 2. Raw open+close broker fill CSV -> FIFO matched round-trip with true entry/exit/openTime/fees.
	rawFillsCSV := `time,coin,dir,px,sz,closedPnl,fee
2026-12-08 10:00:00,ETH,Open Long,3000,1.0,0,1.50
2026-12-08 11:00:00,ETH,Open Long,3100,1.0,0,1.50
2026-12-08 12:00:00,ETH,Close Long,3200,1.5,250,2.25`
	fifoRes, err := svc.ImportJournalCSV(t.Context(), JournalImportInput{CSV: rawFillsCSV, Venue: "hyperliquid"})
	if err != nil || fifoRes.Imported != 1 || len(fifoRes.Entries) != 1 {
		t.Fatalf("raw fill FIFO import failed: %+v err=%v", fifoRes, err)
	}
	rt := fifoRes.Entries[0]
	// FIFO matched 1.0 @ 3000 + 0.5 @ 3100 => avg entry = 4550/1.5 = 3033.333333...
	if rt.Side != "BUY" || math.Abs(rt.EntryPrice-3033.333333) > 1e-3 || rt.ExitPrice != 3200 || rt.Quantity != 1.5 {
		t.Fatalf("unexpected FIFO entry/exit/qty: %+v", rt)
	}
	// Fee: 1.50 (lot1) + 0.75 (half of lot2) + 2.25 (close) = 4.50. ClosedPnl=250 => net = 245.50.
	if math.Abs(rt.FeeUSD-4.50) > 1e-4 || math.Abs(rt.PnLUSD-245.50) > 1e-2 || rt.InitialRiskUSD != 0 || rt.PnLR != 0 {
		t.Fatalf("unexpected FIFO fee/pnl/risk: %+v", rt)
	}
	if rt.CreatedAt >= rt.ClosedAt {
		t.Fatalf("expected CreatedAt < ClosedAt on FIFO round-trip, got created=%d closed=%d", rt.CreatedAt, rt.ClosedAt)
	}
}

func TestJournalGrossPolymarketHistory(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := t.Context()
	rows, err := svc.ImportJournalCSV(ctx, JournalImportInput{CSV: "id,time,source,venue,symbol,side,outcome,mode,pnlUsd,feeUsd,pnlBasis\n" +
		"poly_a,2026-12-10T10:00:00Z,polymarket,polymarket,EVENT,BUY,CLOSED_WIN,live,50,unknown,\n" +
		"csv_b,2026-12-10T11:00:00Z,polymarket,polymarket,OTHER,BUY,CLOSED_LOSS,live,-3,0,net\n" +
		"poly_d,2026-12-10T12:00:00Z,polymarket,polymarket,EVENT,BUY,CLOSED_WIN,live,10,0,gross\n" +
		"poly_e,2026-12-10T13:00:00Z,polymarket,polymarket,EVENT,BUY,CLOSED_WIN,live,12,,\n"})
	if err != nil || rows.Imported != 4 {
		t.Fatalf("import %v %+v", err, rows)
	}
	if _, err := svc.UpsertExternalJournalEntry(ctx, JournalEntry{ID: "poly_c", CycleID: "polymarket_roundtrip", Source: "polymarket", Venue: "polymarket", Symbol: "OTHER", Mode: "live", Outcome: "CLOSED_WIN", PnLUSD: 7}); err != nil {
		t.Fatal(err)
	}
	// A repeated ID cannot replace a known net result with a gross-only amount.
	if _, err := svc.UpsertExternalJournalEntry(ctx, JournalEntry{ID: "csv_b", CycleID: "polymarket_roundtrip", Source: "polymarket", Venue: "polymarket", Symbol: "OTHER", Mode: "live", Outcome: "CLOSED_WIN", PnLUSD: 15}); err == nil {
		t.Error("conflicting basis overwrote the known net result")
	}
	all, err := svc.ListJournalFiltered(ctx, JournalFilter{Limit: 10})
	if err != nil || len(all) != 5 {
		t.Fatalf("missing raw history: %d %v", len(all), err)
	}
	a, err := svc.AnalyzeJournal(ctx, JournalFilter{Limit: 10})
	if err != nil || a.ExcludedGrossOnly != 4 || a.TotalTrades != 1 || a.NetPnLUSD != -3 || a.Wins != 0 || a.Losses != 1 {
		t.Fatalf("gross included in net: %v trades=%d pnl=%v", err, a.TotalTrades, a.NetPnLUSD)
	}
}
