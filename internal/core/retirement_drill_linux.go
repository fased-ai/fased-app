package core

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// A temporary supervisor setting arms one generation only. Neither the request
// nor the caller can select a ledger, symbol, quantity or execution adapter.
func (s *Store) configurePaperDrill(review string) {
	if !s.pairedPaper || s.paperGeneration == 0 {
		return
	}
	n, err := strconv.ParseUint(os.Getenv("FASED_PAPER_DRILL_GENERATION"), 10, 64)
	if err != nil || n == 0 {
		return
	}
	dir := filepath.Join(s.dir, ".paper-drill-"+strconv.FormatUint(n, 10))
	switch s.paperGeneration {
	case n:
		s.paperDrill = func(ctx context.Context, pending func()) error {
			if err := checkReviewedHandoff(ctx, s.dir, review, &trade.PaperHistory{}); err != nil {
				return err
			}
			return runPaperDrill(ctx, dir, n, pending)
		}
	case n + 1:
		// The rehearsal must never gate real owner startup. Failure leaves the
		// isolated evidence pending for inspection. No second attempt or dispatch.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = recoverPaperDrill(ctx, dir, s.paperGeneration)
	}
}

func runPaperDrill(ctx context.Context, dir string, n uint64, pending func()) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	ts, err := tasks.NewStore(dir, time.Now)
	if err != nil {
		return err
	}
	ts.Close()
	svc, err := trade.NewService(trade.Config{DataDir: dir, PaperGeneration: n,
		OnPaperFill: func(context.Context, trade.PaperFill) error { return nil },
		OnPaperPositionClosed: func(context.Context, trade.PaperPosition, float64, string) error {
			if err := os.Mkdir(filepath.Join(dir, "pending"), 0700); err != nil {
				return err
			}
			if err := syncDrillDir(dir); err != nil {
				return err
			}
			pending()
			return trade.ErrExecutionUncertain
		}})
	if err != nil {
		return err
	}
	defer svc.Close()
	if _, err = svc.SubmitOrder(ctx, trade.OrderRequest{Venue: "hyperliquid", Symbol: "BTC", Side: "buy", Strategy: "market", EntryPrice: 100, Quantity: 2, ExecutionMode: "paper"}); err != nil {
		return err
	}
	if _, err = svc.SetKillSwitch(ctx, true, "Paper drill", "operator"); err != nil {
		return err
	}
	_, err = svc.ClosePaperPosition(ctx, "BTC", 0.5)
	return err
}

func recoverPaperDrill(ctx context.Context, dir string, generation uint64) error {
	// Never follow links or reuse an existing Journal. The only writable
	// input is the private rehearsal directory, separate from all owner DBs.
	for _, name := range []string{"", "pending", "trade", "tasks", "trade/trade.sqlite", "tasks/tasks.sqlite"} {
		st, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if st.IsDir() == (filepath.Ext(name) == ".sqlite") {
			return trade.ErrExecutionUncertain
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "desk")); !os.IsNotExist(err) {
		return trade.ErrExecutionUncertain
	}
	err := filepath.Walk(dir, func(_ string, st os.FileInfo, e error) error {
		if e != nil {
			return e
		}
		stat := st.Sys().(*syscall.Stat_t)
		if stat.Uid != uint32(os.Geteuid()) || (!st.IsDir() && (!st.Mode().IsRegular() || stat.Nlink != 1)) || (st.IsDir() && st.Mode().Perm()&0077 != 0) {
			return trade.ErrExecutionUncertain
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := checkColdFinancialWAL(ctx, dir); err != nil {
		return err
	}
	repaired := false
	err = trade.ReconcilePaperDelivery(ctx, dir, generation, func(ctx context.Context, f trade.PaperFill, p trade.PaperPosition) error {
		if err := recoverManualClose(dir)(ctx, f, p); err != nil {
			return err
		}
		repaired = true
		return nil
	})
	if err != nil {
		return err
	}
	if !repaired {
		return trade.ErrExecutionUncertain
	}
	if err := os.Rename(filepath.Join(dir, "pending"), filepath.Join(dir, "reconciled")); err != nil {
		return err
	}
	return syncDrillDir(dir)
}

func syncDrillDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
