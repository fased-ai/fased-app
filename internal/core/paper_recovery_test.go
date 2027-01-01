package core

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/desk"
	"github.com/fased-ai/fased-app/internal/predictions"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func TestHandoffBeforeDeliveryProof(t *testing.T) {
	for _, tc := range []string{"before journal", "existing", "reassigned", "missing position", "full", "conflict", "changed fill", "changed leg", "prior claim", "stale", "journal refused", "interrupted clear", "legacy"} {
		t.Run(tc, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			db := func(path string) *sql.DB { d, e := sql.Open("sqlite", filepath.Join(dir, path)); must(e); return d }
			exec := func(path, q string) { d := db(path); _, e := d.Exec(q); must(e); must(d.Close()) }
			const ledger = "trade/trade.sqlite"
			const log = "desk/desk.sqlite"
			const jobs = "tasks/tasks.sqlite"
			ts, e := tasks.NewStore(dir, time.Now)
			must(e)
			ts.Close()
			a, e := automation.NewService(automation.Config{DataDir: dir})
			must(e)
			must(a.Close())
			exec("automation/automation.sqlite", "UPDATE control_state SET paused=1")
			pr, e := predictions.OpenStore(dir)
			must(e)
			must(pr.Close())
			exec("agents.sqlite", "CREATE TABLE approvals(status,tool_call_id,thread_id,message_id,tool_name,decided_at,created_at);CREATE TABLE tool_calls(status,tier,completed_at,id,thread_id,message_id,tool_name)")
			must(os.WriteFile(filepath.Join(dir, "service-quotas.json"), []byte(`[{"serviceId":"demo"}]`), 0600))
			j, e := desk.NewService(desk.Config{DataDir: dir})
			must(e)
			calls := 0
			s, e := trade.NewService(trade.Config{DataDir: dir, PaperGeneration: 3,
				OnPaperFill: func(context.Context, trade.PaperFill) error { return nil },
				OnPaperPositionClosed: func(ctx context.Context, p trade.PaperPosition, price float64, reason string) error {
					calls++
					if tc == "before journal" || tc == "journal refused" {
						return errors.New("interrupted")
					}
					_, err := j.UpsertExternalJournalEntry(ctx, desk.PaperEntry(p, price, reason, time.Now().UnixMilli()))
					return err
				}})
			must(e)
			_, e = s.SubmitOrder(ctx, trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Side: "buy", Strategy: "market", EntryPrice: 100, Quantity: 2, ExecutionMode: "paper"})
			must(e)
			_, e = s.SetKillSwitch(ctx, true, "test", "operator")
			must(e)
			exec(ledger, "CREATE TRIGGER interrupt BEFORE UPDATE OF delivery_proof ON paper_fills BEGIN SELECT RAISE(ABORT,'lost proof'); END")
			qty := 0.5
			if tc == "full" {
				qty = 2
			}
			_, e = s.ClosePaperPosition(ctx, "BTC", qty)
			must(e)
			must(s.Close())
			must(j.Close())
			exec(ledger, "DROP TRIGGER interrupt")
			gen := uint64(4)
			switch tc {
			case "existing":
				exec(log, "UPDATE desk_journal SET notes='keep my note'")
			case "reassigned":
				exec(ledger, "UPDATE paper_positions SET task_id='other'")
			case "missing position":
				exec(ledger, "DELETE FROM paper_positions")
			case "changed fill":
				exec(ledger, "UPDATE paper_fills SET quantity=1 WHERE side='sell'")
			case "changed leg":
				exec(ledger, "UPDATE paper_fills SET pending_close='{}' WHERE side='sell'")
			case "legacy":
				exec(ledger, "UPDATE paper_fills SET delivery_proof=''")
			case "prior claim":
				exec(jobs, "ATTACH DATABASE '"+filepath.Join(dir, ledger)+"' AS tr; INSERT INTO task_signal_dedupe SELECT 'removed','@source:trade.fill:paper:'||id,created_at*1000,'event',created_at FROM tr.paper_fills WHERE side='sell'")
			case "stale":
				gen++
			case "conflict":
				exec(log, "UPDATE desk_journal SET fee_usd=fee_usd+1")
			case "journal refused":
				exec(log, "CREATE TRIGGER refused BEFORE INSERT ON desk_journal BEGIN SELECT RAISE(IGNORE); END")
			case "interrupted clear":
				exec(ledger, "CREATE TRIGGER refused BEFORE UPDATE OF task_pending ON paper_fills BEGIN SELECT RAISE(IGNORE); END")
			}
			handoff := func() error { return checkGenerationHandoff(ctx, dir, "", &trade.PaperHistory{}, gen) }
			if checkReviewedHandoff(ctx, dir, "", &trade.PaperHistory{}) == nil {
				t.Fatal("enrollment consumed pending work")
			}
			err := handoff()
			if tc == "interrupted clear" {
				if err == nil {
					t.Fatal("ignored write")
				}
				exec(ledger, "DROP TRIGGER refused")
				err = handoff()
			}
			ok := tc == "existing" || tc == "before journal" || tc == "full" || tc == "interrupted clear"
			if ok {
				must(err)
				must(handoff())
			} else if err == nil {
				t.Fatal("invalid recovery accepted")
			}
			d := db(ledger)
			defer d.Close()
			var sells, pending int
			must(d.QueryRow("SELECT count(*),sum(task_pending) FROM paper_fills WHERE side='sell'").Scan(&sells, &pending))
			if sells != 1 || calls != 1 || ok != (pending == 0) {
				t.Fatal(sells, pending, calls)
			}
			if ok {
				jd := db(log)
				defer jd.Close()
				if tc == "existing" {
					var note string
					must(jd.QueryRow("SELECT notes FROM desk_journal").Scan(&note))
					if note != "keep my note" {
						t.Fatal("annotation lost")
					}
				}
				var entries, revisions int
				must(jd.QueryRow("SELECT count(*),(SELECT count(*) FROM desk_journal_revisions) FROM desk_journal WHERE quantity=?", qty).Scan(&entries, &revisions))
				if entries != 1 || revisions != 0 {
					t.Fatal(entries, revisions)
				}
			}
		})
	}
}
