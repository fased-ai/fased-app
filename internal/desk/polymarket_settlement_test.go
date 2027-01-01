package desk

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func TestA5JournalVerifiedFees(t *testing.T) {
	ctx := t.Context()
	svc, e := NewService(Config{DataDir: t.TempDir(), Now: time.Now})
	if e != nil {
		t.Fatal(e)
	}
	defer svc.Close()
	h := []predictions.PolymarketTradeFill{{Side: "BUY", TokenID: "42", TransactionHash: "a", Timestamp: 1, Size: 2, Price: .5}, {Side: "SELL", TokenID: "42", TransactionHash: "b", Timestamp: 2, Size: 1, Price: .501}, {Side: "SELL", TokenID: "42", TransactionHash: "c", Timestamp: 3, Size: 1, Price: .51}}
	src := Sources{CustodyBackend: func() (custody.Backend, error) { return &interruptedHistory{}, nil }, PredictionTargets: func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error) {
		return []tradeaccounts.PredictionTarget{{QueryAddress: "test"}}, nil
	}, Predictions: func() (tradeexec.PredictionHistory, error) {
		return func(context.Context, string, int) ([]predictions.PolymarketTradeFill, error) { return h, nil }, nil
	}}
	collect := func() []JournalEntry {
		r, e := src.collectPolymarketJournalEntries(ctx)
		if e != nil || len(r) != 2 {
			t.Fatal(r, e)
		}
		return r
	}
	gross := collect()
	if _, _, e = svc.ingest(ctx, gross); e != nil {
		t.Fatal(e)
	}
	entry, exit, zero := int64(2000), int64(234), int64(0)
	h[0].FeeMicros = &entry
	h[1].FeeMicros = &exit
	r := collect()
	if r[0].FeeUSD != .001234 || r[0].PnLUSD != -.000234 || r[0].Outcome != "CLOSED_LOSS" || r[1].CycleID != polymarketRoundTrip {
		t.Fatal(r)
	}
	h[2].FeeMicros = &zero
	r = collect()
	if r[1].PnLUSD != .009 || r[1].FeeUSD != .001 {
		t.Fatal(r)
	}
	db := svc.store.db
	savedNote := "preserved"
	if _, e = svc.AnnotateJournalEntry(ctx, r[0].ID, JournalAnnotateInput{Notes: &savedNote}); e != nil {
		t.Fatal(e)
	}
	if _, e = db.ExecContext(ctx, "CREATE TRIGGER fail_revision BEFORE INSERT ON desk_journal_revisions BEGIN SELECT RAISE(ABORT,'disk full'); END"); e != nil {
		t.Fatal(e)
	}
	if _, _, e = svc.ingest(ctx, r); e == nil {
		t.Fatal("failed history accepted")
	}
	var count int
	if e = db.QueryRowContext(ctx, "SELECT count(*) FROM desk_journal WHERE cycle_id=?", polymarketRoundTrip).Scan(&count); e != nil || count != 2 {
		t.Fatal(e, count)
	}
	if _, e = db.ExecContext(ctx, "DROP TRIGGER fail_revision"); e != nil {
		t.Fatal(e)
	}
	if n, _, e := svc.ingest(ctx, r); n != 0 || e != nil {
		t.Fatal(n, e)
	}
	if _, _, e = svc.ingest(ctx, r); e != nil {
		t.Fatal(e)
	}
	if e = db.QueryRowContext(ctx, "SELECT count(*) FROM desk_journal_revisions").Scan(&count); e != nil || count != 2 {
		t.Fatal(e, count)
	}
	var note string
	if e = db.QueryRowContext(ctx, "SELECT notes FROM desk_journal WHERE id=?", r[0].ID).Scan(&note); e != nil || note != "preserved" {
		t.Fatal(e, note)
	}
	r[0].FeeUSD = 0
	if _, _, e = svc.ingest(ctx, r); e == nil {
		t.Fatal("changed fee accepted")
	}
	if _, _, e = svc.ingest(ctx, gross); e == nil {
		t.Fatal("downgraded verified net")
	}
}

func TestA5JournalConflictingFills(t *testing.T) {
	zero, fee, same := int64(0), int64(123), int64(123)
	buy := predictions.PolymarketTradeFill{Side: "BUY", TokenID: "42", TransactionHash: "a", Timestamp: 1, Size: 2, Price: .5, FeeMicros: &zero}
	sell := predictions.PolymarketTradeFill{Side: "SELL", TokenID: "42", TransactionHash: "b", Timestamp: 2, Size: 1, Price: .51, FeeMicros: &fee}
	var history []predictions.PolymarketTradeFill
	src := Sources{CustodyBackend: func() (custody.Backend, error) { return &interruptedHistory{}, nil }, PredictionTargets: func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error) {
		return []tradeaccounts.PredictionTarget{{QueryAddress: "test"}}, nil
	}, Predictions: func() (tradeexec.PredictionHistory, error) {
		return func(context.Context, string, int) ([]predictions.PolymarketTradeFill, error) { return history, nil }, nil
	}}
	other := sell
	other.FeeMicros = &same
	history = []predictions.PolymarketTradeFill{buy, sell, other}
	if rows, err := src.collectPolymarketJournalEntries(t.Context()); err != nil || len(rows) != 1 || rows[0].FeeUSD != .000123 {
		t.Fatal(rows, err)
	}
	for name, change := range map[string]func(*predictions.PolymarketTradeFill){
		"unknown":   func(f *predictions.PolymarketTradeFill) { f.FeeMicros = nil },
		"zero":      func(f *predictions.PolymarketTradeFill) { f.FeeMicros = &zero },
		"price":     func(f *predictions.PolymarketTradeFill) { f.Price += .000001 },
		"size":      func(f *predictions.PolymarketTradeFill) { f.Size -= .000001 },
		"condition": func(f *predictions.PolymarketTradeFill) { f.ConditionID = "different" },
	} {
		t.Run(name, func(t *testing.T) {
			other := sell
			change(&other)
			history = []predictions.PolymarketTradeFill{buy, sell, other}
			for i := 0; i < 2; i++ {
				if rows, err := src.collectPolymarketJournalEntries(t.Context()); err == nil || len(rows) != 0 {
					t.Errorf("order %d accepted conflicting history", i)
				}
				history[1], history[2] = history[2], history[1]
			}
		})
	}
}

type cursorTransport struct{ http.HandlerFunc }

func (c cursorTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	c.ServeHTTP(w, r)
	return w.Result(), nil
}

func TestA5JournalCursorConflict(t *testing.T) {
	const addr = "0x86c100000000000000000000000000000000fa50"
	hash := "0x" + strings.Repeat("ab", 32)
	for _, conflict := range []bool{false, true} {
		second, price := hash, "0.51"
		if conflict {
			second, price = "0x"+strings.ToUpper(hash[2:]), "0.510001"
		}
		transport := cursorTransport{func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("cursor") {
			case "":
				fmt.Fprintf(w, `{"data":[{"proxy_wallet":%q,"transaction_hash":"entry","side":"BUY","token_id":"42","size":2,"price":0.5,"timestamp":1},{"proxy_wallet":%q,"transaction_hash":%q,"side":"SELL","token_id":"42","size":1,"price":0.51,"timestamp":2}],"pagination":{"next_cursor":"next"}}`, addr, addr, hash)
			case "next":
				fmt.Fprintf(w, `{"data":[{"proxy_wallet":%q,"transaction_hash":%q,"side":"SELL","token_id":"42","size":1,"price":%s,"timestamp":2}],"pagination":{"next_cursor":null}}`, addr, second, price)
			default:
				t.Error("unexpected cursor")
			}
		}}
		client := predictions.NewPolymarketClient(predictions.ClientConfig{HTTPClient: &http.Client{Transport: transport}, DataBase: "https://fixture.invalid"})
		src := Sources{CustodyBackend: func() (custody.Backend, error) { return &interruptedHistory{}, nil }, PredictionTargets: func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error) {
			return []tradeaccounts.PredictionTarget{{QueryAddress: addr}}, nil
		}, Predictions: func() (tradeexec.PredictionHistory, error) { return client.FetchUserTrades, nil }}
		rows, err := src.collectPolymarketJournalEntries(t.Context())
		if conflict {
			if err == nil || err.Error() != "conflicting Polymarket fill history" || len(rows) != 0 {
				t.Fatalf("conflicting cursor produced %d closes, err=%v", len(rows), err)
			}
		} else if err != nil || len(rows) != 1 || rows[0].CycleID != polymarketRoundTrip {
			t.Fatal(rows, err)
		}
	}
}

func TestA5JournalFeeReplayGrossConflict(t *testing.T) {
	ctx := t.Context()
	cfg := Config{DataDir: t.TempDir(), Now: time.Now}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	buy := predictions.PolymarketTradeFill{Side: "BUY", TokenID: "42", Timestamp: 1, TransactionHash: "entry", Size: 1000, Price: .50}
	sell := predictions.PolymarketTradeFill{Side: "SELL", TokenID: "42", Timestamp: 2, TransactionHash: "exit", Size: 1000, Price: .51}
	history := []predictions.PolymarketTradeFill{buy, sell, sell}
	src := Sources{CustodyBackend: func() (custody.Backend, error) { return &interruptedHistory{}, nil }, PredictionTargets: func(context.Context, custody.Backend, string) ([]tradeaccounts.PredictionTarget, error) {
		return []tradeaccounts.PredictionTarget{{QueryAddress: "test"}}, nil
	}, Predictions: func() (tradeexec.PredictionHistory, error) {
		return func(context.Context, string, int) ([]predictions.PolymarketTradeFill, error) { return history, nil }, nil
	}}
	collect := func() JournalEntry {
		rows, e := src.collectPolymarketJournalEntries(ctx)
		if e != nil || len(rows) != 1 {
			t.Fatal(rows, e)
		}
		return rows[0]
	}
	old := collect()
	if ok, e := svc.UpsertExternalJournalEntry(ctx, old); !ok || e != nil || old.PnLUSD != 10 {
		t.Fatal(old, e)
	}
	svc.Close()
	svc, err = NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	// Four decimal display prices collide, but the gross result differs by four cents.
	history = history[:2]
	history[0].Price = .50004
	fee := int64(1000)
	for _, verified := range []bool{false, true} {
		if verified {
			history[0].FeeMicros, history[1].FeeMicros = &fee, &fee
		}
		next := collect()
		if next.ID != old.ID || next.EntryPrice != old.EntryPrice || next.PnLUSD == old.PnLUSD {
			t.Fatal(next)
		}
		if _, e := svc.UpsertExternalJournalEntry(ctx, next); e == nil {
			t.Errorf("accepted conflicting gross on verified=%t", verified)
		}
	}
	history[0].Price = buy.Price
	net := collect()
	if net.PnLUSD != 9.998 {
		t.Fatal(net)
	}
	for range 2 {
		if ok, e := svc.UpsertExternalJournalEntry(ctx, net); ok || e != nil {
			t.Fatal(ok, e)
		}
	}
}

func TestA5JournalSubcentGrossDirection(t *testing.T) {
	ctx := t.Context()
	svc, err := NewService(Config{DataDir: t.TempDir(), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	// An entry at .49996 or .50004 displays as .50. A 100-share exit at
	// .50 has gross +/-4000 micros. Both round to zero in legacy receipts.
	for _, gross := range []int{4000, -4000, 5000, -5000, 100, -100, 0} {
		old := JournalEntry{ID: fmt.Sprintf("poly_%d", gross), Source: "polymarket", Venue: "polymarket", Seat: "polymarket", ScriptID: "polymarket-clob", Mode: "live", Side: "BUY", CycleID: polymarketRoundTrip, Symbol: "TEST", Quantity: 100, EntryPrice: .5, ExitPrice: .5, CreatedAt: 1000, ClosedAt: 2000, UpdatedAt: 2000, Outcome: classifyClosedOutcome(float64(gross) / 1e6)}
		if ok, e := svc.UpsertExternalJournalEntry(ctx, old); !ok || e != nil {
			t.Fatal(ok, e)
		}
		if ok, e := svc.UpsertExternalJournalEntry(ctx, old); ok || e != nil {
			t.Fatal(ok, e)
		}
		net := old
		net.CycleID, net.FeeUSD, net.Outcome = polymarketNet, .006, OutcomeClosedLoss
		if gross != 0 {
			net.PnLUSD = float64(-gross-6000) / 1e6
			if gross == 100 || gross == -100 {
				net.PnLUSD = -.002
			}
			if _, e := svc.UpsertExternalJournalEntry(ctx, net); e == nil {
				t.Errorf("accepted conflicting gross for %d micros", gross)
				continue
			}
		}
		net.PnLUSD = float64(gross-6000) / 1e6
		for range 2 {
			if ok, e := svc.UpsertExternalJournalEntry(ctx, net); ok || e != nil {
				t.Fatalf("gross %d: %v %v", gross, ok, e)
			}
		}
	}
}
