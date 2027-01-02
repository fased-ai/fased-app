package trade

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fased-ai/fased-app/internal/marketdata"
)

func TestPaperAuthorityTakeover(t *testing.T) {
	for _, venue := range []string{"hyperliquid", "lighter"} {
		t.Run(venue, func(t *testing.T) {
			ctx := t.Context()
			a, err := NewPaperAuthority(ctx, t.TempDir(), fixedPaperBars())
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			req := paperCheckRequest(venue)
			var old PaperSeat
			var ticket PaperTicket
			var last string
			lost := ErrPaperExecutorLost
			err = a.Supervise(ctx, func(ctx context.Context, s PaperSeat) error {
				old = s
				ticket, err = a.Approve(ctx, s, "order-1", req)
				if err != nil {
					return err
				}
				plan, e := s.Execute(ctx, ticket)
				if e != nil {
					return e
				}
				last = plan.ID
				return lost
			}, func(ctx context.Context, s PaperSeat) error {
				if s.Generation() != old.Generation()+1 || s.LastPlan() != last || last == "" {
					t.Fatal("reconciliation", last, s)
				}
				if _, e := old.Execute(ctx, ticket); e == nil {
					t.Fatal("old holder resumed")
				}
				if _, e := s.Execute(ctx, ticket); e == nil {
					t.Fatal("inherited approval")
				}
				if _, e := a.Approve(ctx, s, "order-1", req); e == nil {
					t.Fatal("duplicate granted")
				}
				if _, e := a.Approve(ctx, old, "order-2", req); e == nil {
					t.Fatal("stale review")
				}
				req.Side = SideSell
				req.ReduceOnly = true
				next, e := a.Approve(ctx, s, "order-2", req)
				if e != nil {
					return e
				}
				_, e = s.Execute(ctx, next)
				return e
			})
			if err != nil {
				t.Fatal(err)
			}
			again, err := a.Reconnect(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer again.Close()
			check := func(ctx context.Context, s PaperSeat) error {
				if s.Generation() != 3 || s.LastPlan() == "" || s.LastPlan() == last {
					t.Fatal("rollback restored an old seat or plan")
				}
				if _, e := again.Approve(ctx, s, "order-2", req); e == nil {
					t.Fatal("cold duplicate")
				}
				if _, e := old.Execute(ctx, ticket); e == nil {
					t.Fatal("old seat after cold open")
				}
				return nil
			}
			if err = again.Supervise(ctx, check, check); err != nil {
				t.Fatal(err)
			}
			st, err := again.Statement(ctx)
			if err != nil || len(st.Rows) != 2 || len(st.Issues) != 0 || st.Closing != st.Calculated {
				t.Fatal(st, err)
			}
		})
	}
}

func TestPaperAuthorityCommitFence(t *testing.T) {
	ctx := t.Context()
	var block atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	bars := fixedPaperBars()
	a, err := NewPaperAuthority(ctx, t.TempDir(), func(ctx context.Context, v, s, i string, n int) ([]marketdata.Candle, error) {
		if block.CompareAndSwap(true, false) {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return bars(ctx, v, s, i, n)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	first, e := a.promote(ctx, PaperSeat{})
	if e != nil {
		t.Fatal(e)
	}
	ticket, e := a.Approve(ctx, first, "delayed", paperCheckRequest("hyperliquid"))
	if e != nil {
		t.Fatal(e)
	}
	block.Store(true)
	done := make(chan error, 1)
	go func() { _, e := first.Execute(ctx, ticket); done <- e }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("worker never started")
	}
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := a.promote(ctx, first); err == nil {
				winners.Add(1)
			}
		})
	}
	wg.Wait()
	close(release)
	if winners.Load() != 1 || <-done == nil {
		t.Fatal("promotion race or stale commit", winners.Load())
	}
	st, err := a.Statement(ctx)
	if err != nil || len(st.Rows) != 0 {
		t.Fatal(st, err)
	}
}

func fixedPaperBars() PaperBars {
	stamp := time.Now().Unix() - 60
	return func(context.Context, string, string, string, int) ([]marketdata.Candle, error) {
		return []marketdata.Candle{{Time: stamp, Open: 100, High: 101, Low: 99, Close: 100, Volume: 100}}, nil
	}
}

func paperCheckRequest(venue string) OrderRequest {
	return OrderRequest{AccountID: "paper", ExecutionMode: "paper", Mode: ModeAIAgent, Source: SourceAIAgent, Venue: venue, Symbol: "BTC", Strategy: "market", Interval: "1m", Side: "buy", Quantity: 2}
}

func TestPaperAuthorityOutage(t *testing.T) {
	ctx := t.Context()
	a, err := NewPaperAuthority(ctx, t.TempDir(), fixedPaperBars())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var prior PaperSeat
	var delayed PaperTicket
	fail := func(context.Context, PaperSeat) error { t.Fatal("unexpected promotion"); return nil }
	fault := func(sql string) {
		t.Helper()
		if _, err := a.svc.store.db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	req := paperCheckRequest("lighter")
	err = a.Supervise(ctx, func(ctx context.Context, s PaperSeat) error {
		prior = s
		for _, kind := range []string{"testnet", "live", ""} {
			bad := req
			bad.ExecutionMode = kind
			if _, e := a.Approve(ctx, s, "forbidden", bad); e == nil {
				t.Fatal(kind)
			}
		}
		delayed, err = a.Approve(ctx, s, "held", req)
		if err != nil {
			t.Fatal(err)
		}
		fault("ALTER TABLE paper_authority RENAME TO unavailable")
		if _, e := s.Execute(ctx, delayed); e == nil {
			t.Fatal("unfenced commit")
		}
		return ErrPaperExecutorLost
	}, fail)
	if err == nil {
		t.Fatal("authority loss accepted")
	}
	fault("ALTER TABLE unavailable RENAME TO paper_authority")
	if _, e := prior.Execute(ctx, delayed); e == nil {
		t.Fatal("replayed on reconnect")
	}
	err = a.Supervise(ctx, func(ctx context.Context, s PaperSeat) error {
		if s.Generation() != 2 || s.LastPlan() != "" {
			t.Fatal("unexpected rejoin")
		}
		next, e := a.Approve(ctx, s, "fresh", req)
		if e != nil {
			t.Fatal(e)
		}
		fault("CREATE TRIGGER damage AFTER INSERT ON paper_execution BEGIN DELETE FROM paper_execution; END")
		if _, e = s.Execute(ctx, next); e == nil {
			t.Fatal("receipt loss")
		}
		return ErrRiskRejected
	}, fail)
	if !errors.Is(err, ErrRiskRejected) {
		t.Fatal(err)
	}
	st, e := a.Statement(ctx)
	if e != nil || len(st.Rows) != 0 {
		t.Fatal(st, e)
	}
	fault("UPDATE trade_kill SET active=1")
	if err = a.Supervise(ctx, fail, fail); err == nil {
		t.Fatal("stop ignored")
	}
}

func TestPaperAuthorityReconciliation(t *testing.T) {
	ctx := t.Context()
	a, err := NewPaperAuthority(ctx, t.TempDir(), fixedPaperBars())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	first, err := a.promote(ctx, PaperSeat{})
	if err != nil {
		t.Fatal(err)
	}
	req := paperCheckRequest("hyperliquid")
	ticket, err := a.Approve(ctx, first, "only-once", req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = first.Execute(ctx, ticket); err != nil {
		t.Fatal(err)
	}
	if _, err = first.Execute(ctx, ticket); err == nil {
		t.Fatal("ticket replayed")
	}
	for _, tc := range []struct{ name, damage, repair string }{
		{"pending delivery", "UPDATE paper_fills SET task_pending=1", "UPDATE paper_fills SET task_pending=0"},
		{"cash discrepancy", "UPDATE paper_account SET cash_usd=cash_usd+1", "UPDATE paper_account SET cash_usd=cash_usd-1"},
		{"uncertain plan", "UPDATE trade_plans SET status='active'", "UPDATE trade_plans SET status='filled'"},
		{"missing plan link", "UPDATE paper_execution SET plan='missing'", "UPDATE paper_execution SET plan=(SELECT id FROM trade_plans)"},
		{"unverified promotion", "CREATE TRIGGER refuse AFTER UPDATE ON paper_authority BEGIN UPDATE paper_authority SET holder='other'; END", "DROP TRIGGER refuse"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, e := a.svc.store.db.Exec(tc.damage); e != nil {
				t.Fatal(e)
			}
			if _, e := a.promote(ctx, first); e == nil {
				t.Fatal("promoted with incomplete evidence")
			}
			if _, e := a.svc.store.db.Exec(tc.repair); e != nil {
				t.Fatal(e)
			}
		})
	}
	next, err := a.promote(ctx, first)
	if err != nil || next.Generation() != 2 {
		t.Fatal(err)
	}
	st, err := a.Statement(ctx)
	if err != nil || len(st.Rows) != 1 || len(st.Issues) != 0 {
		t.Fatal(st, err)
	}
}
