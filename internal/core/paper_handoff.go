package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/providers"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

// A routine restart can resume work. A new paired generation must instead
// start disarmed. Run under the instance lock before opening background
// services. Only complete profiles with verifiable ledgers are eligible.
func checkPaperHandoff(ctx context.Context, dir string) error {
	return checkReviewedHandoff(ctx, dir, "", &trade.PaperHistory{})
}

func checkReviewedHandoff(ctx context.Context, dir, review string, history *trade.PaperHistory) error {
	return checkGenerationHandoff(ctx, dir, review, history, 0)
}

func checkGenerationHandoff(ctx context.Context, dir, review string, history *trade.PaperHistory, generation uint64) error {
	if !(*trade.Service)(nil).RestartReady(ctx, dir) || !(*tasks.Engine)(nil).RestartReady(ctx, dir) {
		return errors.New("Paper handoff requires settled trade and task receipts")
	}
	if e := providers.CheckPaperHolds(dir); e != nil {
		return e
	}
	var pending bool
	for _, item := range []struct{ name, blocked string }{
		{"trade/trade.sqlite", `SELECT EXISTS(SELECT 1 FROM trade_kill WHERE resume_pending IS NOT 0)`},
		{"tasks/tasks.sqlite", `SELECT EXISTS(SELECT 1 FROM tasks WHERE next_run_at>0)`},
		{"automation/automation.sqlite", `SELECT EXISTS(SELECT 1 FROM triggers WHERE enabled IS NOT 0)`},
		// A rejected approval can outlive the waiting projection. Only an exact
		// single terminal refusal can account for that projection without replay.
		{"agents.sqlite", `SELECT EXISTS(SELECT 1 FROM approvals WHERE status='pending')
 OR EXISTS(SELECT 1 FROM tool_calls t WHERE t.status IN ('running','pending') OR
 (t.status='awaiting_approval' AND (
 t.tier='action' AND t.completed_at=0 AND
 (SELECT count(*) FROM approvals a WHERE a.tool_call_id=t.id)=1 AND
 EXISTS(SELECT 1 FROM approvals a WHERE a.tool_call_id=t.id
 AND a.thread_id=t.thread_id AND a.message_id=t.message_id AND a.tool_name=t.tool_name
 AND a.status='rejected' AND typeof(a.decided_at)='integer' AND a.decided_at>=a.created_at AND a.created_at>0)
 ) IS NOT TRUE))`},
		// Historical venue settlement requires independent review. Never infer
		// clearance from a terminal order status or newly created hold tables.
		{"predictions/polymarket.sqlite", `SELECT EXISTS(SELECT 1 FROM polygon_holds)
 OR EXISTS(SELECT 1 FROM polygon_fills) OR EXISTS(SELECT 1 FROM polymarket_redemptions)
 OR EXISTS(SELECT 1 FROM polymarket_orders WHERE execution_mode IS NOT 'paper')`},
	} {
		if e := paperLedger(ctx, dir, item.name, item.blocked, review, history, &pending); e != nil {
			return fmt.Errorf("Paper handoff paused for %s: %w", item.name, e)
		}
	}
	// Enrollment remains read-only and cannot consume a previous receipt.
	// Only an authenticated successor reaches reconciliation, and only after
	// every module, including the historical venue review, passed admission.
	if pending {
		if generation < 2 {
			return errors.New("Paper handoff requires acknowledged fills")
		}
		if err := trade.ReconcilePaperDelivery(ctx, dir, generation); err != nil {
			return fmt.Errorf("Paper fill acknowledgement requires review: %w", err)
		}
	}
	return ctx.Err()
}

func paperLedger(ctx context.Context, dir, name, query, review string, history *trade.PaperHistory, pending *bool) error {
	path := filepath.Join(dir, name)
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return errors.New("missing or invalid evidence")
	}
	db, e := sqliteutil.Open(path, sqliteutil.OpenOptions{ReadOnly: true, MaxOpenConns: 1})
	if e != nil {
		return e
	}
	defer db.Close()
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var blocked bool
	switch name {
	case "trade/trade.sqlite":
		if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM paper_fills WHERE task_pending IS NOT 0)").Scan(pending); e != nil {
			return e
		}
		if review == "" {
			query += " OR EXISTS(SELECT 1 FROM trade_effects WHERE delivered IS NOT 1)"
		} else {
			*history, e = trade.VerifyPaperHistory(ctx, tx, review)
			if e != nil {
				return e
			}
		}
	case "tasks/tasks.sqlite":
		if review != "" {
			// Creation times use whole seconds. Refuse equality, invalid stamps, and
			// any recipient that might have existed when an observation occurred.
			if e = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM tasks) OR EXISTS(
 SELECT 1 FROM tasks WHERE typeof(created_at)!='integer' OR created_at<=? OR created_at>9223372036854775)`, history.LatestMS()/1000).Scan(&blocked); e != nil {
				return e
			}
			if blocked || history.LatestMS() <= 0 {
				return errors.New("historical fill subscription requires review")
			}
		}
	}
	if e = tx.QueryRowContext(ctx, query).Scan(&blocked); e != nil {
		return e
	}
	if blocked {
		return errors.New("outstanding work or unreviewed history")
	}
	if name != "predictions/polymarket.sqlite" && name != "agents.sqlite" {
		return verifyRestoredAuthority(ctx, tx, name)
	}
	return nil
}
