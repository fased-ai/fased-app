package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// PaperReview validates the reviewed trade history, then its possible
// subscribers, inside the same read transactions as the disarm checks.
// A nil review requires every effect to have already been delivered.
type PaperReview struct {
	Trade, Subscribers func(context.Context, *sql.Tx) error
}

// CheckPaperLedgers never changes evidence. Only Core may decide whether
// a pending acknowledgement can be reconciled by a verified successor.
func CheckPaperLedgers(ctx context.Context, dir string, review *PaperReview) (bool, error) {
	if review != nil && (review.Trade == nil || review.Subscribers == nil) {
		return false, errors.New("incomplete Paper review")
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
		if e := paperLedger(ctx, dir, item.name, item.blocked, review, &pending); e != nil {
			return false, fmt.Errorf("Paper handoff paused for %s: %w", item.name, e)
		}
	}

	return pending, ctx.Err()
}

func paperLedger(ctx context.Context, dir, name, query string, review *PaperReview, pending *bool) error {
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
		if review == nil {
			query += " OR EXISTS(SELECT 1 FROM trade_effects WHERE delivered IS NOT 1)"
		} else if e = review.Trade(ctx, tx); e != nil {
			return e
		}
	case "tasks/tasks.sqlite":
		if review != nil {
			if e = review.Subscribers(ctx, tx); e != nil {
				return e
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
		if err := VerifyDisarmed(ctx, tx, name); err != nil {
			return err
		}
	}
	return sqliteutil.PersistWALIndex(path)
}
