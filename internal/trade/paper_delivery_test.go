package trade

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPairedPaperDeliveryCrash(t *testing.T) {
	for _, tc := range []struct{ name, fault string }{
		{"complete", ""},
		{"lost callback", ""},
		{"stale", ""},
		{"changed type", "UPDATE paper_fills SET note=CAST(note AS BLOB) WHERE side='sell'"},
		{"fee", "UPDATE paper_fills SET fee_usd=fee_usd+1 WHERE side='sell'"},
		{"changed leg", "UPDATE paper_fills SET pending_close='{}' WHERE side='sell'"},
		{"missing proof", "UPDATE paper_fills SET delivery_proof='' WHERE side='sell'"},
		{"ignored acknowledgement", "CREATE TRIGGER skip BEFORE UPDATE OF task_pending ON paper_fills BEGIN SELECT RAISE(IGNORE); END"},
		{"mixed batch", "UPDATE paper_fills SET task_pending=1 WHERE side='buy'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg := reservationConfig(t)
			cfg.PaperGeneration = 7
			closes, fills := 0, 0
			cfg.OnPaperPositionClosed = func(context.Context, PaperPosition, float64, string) error { closes++; return nil }
			cfg.OnPaperFill = func(context.Context, PaperFill) error {
				fills++
				if tc.name == "lost callback" && fills == 2 {
					return errors.New("blocked")
				}
				return nil
			}
			s, err := NewService(cfg)
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			must(err)
			defer func() {
				if s != nil {
					s.Close()
				}
			}()
			_, err = s.SubmitOrder(ctx, OrderRequest{Venue: "hyperliquid", Symbol: "BTC", ExecutionMode: "paper", Strategy: StrategyMarket, Side: SideBuy, Quantity: 2})
			must(err)
			exec := func(q string) { t.Helper(); _, e := s.store.db.Exec(q); must(e) }
			exec("CREATE TRIGGER interrupt BEFORE UPDATE OF task_pending ON paper_fills BEGIN SELECT RAISE(ABORT,'lost ack'); END")
			_, err = s.ClosePaperPosition(ctx, "BTC", 0.5)
			must(err)
			exec("DROP TRIGGER interrupt")
			if tc.fault != "" {
				exec(tc.fault)
			}
			var id string
			must(s.store.db.QueryRow("SELECT id FROM paper_fills WHERE side='sell' AND task_pending=1").Scan(&id))
			must(s.Close())
			gen := uint64(8)
			if tc.name == "stale" {
				gen++
			}
			err = ReconcilePaperDelivery(ctx, cfg.DataDir, gen, nil)
			if tc.name != "complete" {
				if err == nil {
					t.Fatal("unproven delivery cleared")
				}
				db, e := openStore(cfg.DataDir, time.Now)
				must(e)
				defer db.close()
				var pending int
				must(db.db.QueryRow("SELECT task_pending FROM paper_fills WHERE id=?", id).Scan(&pending))
				if pending != 1 {
					t.Fatal("partial acknowledgement")
				}
				return
			}
			must(err)
			must(ReconcilePaperDelivery(ctx, cfg.DataDir, gen, nil))
			cfg.PaperGeneration = 8
			s, err = NewService(cfg)
			must(err)
			var qty float64
			must(s.store.db.QueryRow("SELECT quantity FROM paper_positions").Scan(&qty))
			var count int
			must(s.store.db.QueryRow("SELECT count(*) FROM paper_fills WHERE task_pending=0 AND delivery_proof='' AND pending_close=''").Scan(&count))
			if closes != 1 || fills != 2 || count != 2 || qty != 1.5 {
				t.Fatalf("close=%d fills=%d rows=%d qty=%f", closes, fills, count, qty)
			}
		})
	}
}
