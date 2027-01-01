package trade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// Store a domain-separated intent alongside a manual close, in the fill
// transaction. It binds the leg but never certifies callback completion.
func closeIntent(generation uint64, f PaperFill, leg *paperCloseEvent, raw string) (string, error) {
	if generation == 0 || leg == nil || leg.Pos.TaskID != "" || leg.Reason != "manual_close" || f.Note != "manual_close" || !f.ReduceOnly || f.PlanID != "" {
		return "", nil
	}
	proof, err := deliveryProof(generation, f, raw)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("close:%x", sha256.Sum256([]byte("paper-intent-v1/"+proof))), nil
}

// A plain digest is only written after successful delivery.
func deliveryProof(generation uint64, f PaperFill, closeJSON string) (string, error) {
	// SQLite normalizes negative zero on disk.
	if f.RealizedPnLUSD == 0 {
		f.RealizedPnLUSD = 0
	}
	b, err := json.Marshal(f)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	fmt.Fprintf(sum, "paper-delivery-v1/%d/%d/", generation, len(b))
	sum.Write(b)
	sum.Write([]byte(closeJSON))
	return fmt.Sprintf("%x", sum.Sum(nil)), nil
}

func (st *store) acknowledgePairedFill(ctx context.Context, generation uint64, f PaperFill, leg *paperCloseEvent) error {
	var raw []byte
	var err error
	if leg != nil {
		raw, err = json.Marshal(leg)
		if err != nil {
			return err
		}
	}
	proof, err := deliveryProof(generation, f, string(raw))
	if err != nil {
		return err
	}
	intent, err := closeIntent(generation, f, leg, string(raw))
	if err != nil {
		return err
	}
	// Keep proof and consumption in separate FULL commits. After an interrupted
	// second commit a successor can finish without calling either receiver.
	err = st.riskWrite(ctx, func(tx *sql.Tx) error {
		if e := requireTradeWrite(tx.ExecContext(ctx, "UPDATE paper_fills SET delivery_proof=? WHERE id=? AND task_pending=1 AND delivery_proof=?", proof, f.ID, intent)); e != nil {
			return e
		}
		return verifyDelivery(ctx, tx, generation, f.ID, nil)
	})
	if err != nil {
		return err
	}
	return st.riskWrite(ctx, func(tx *sql.Tx) error { return finishDelivery(ctx, tx, generation, f.ID, nil) })
}

// ManualCloseRecovery can only verify or complete a local Journal projection.
type ManualCloseRecovery func(context.Context, PaperFill, PaperPosition) error

func verifyDelivery(ctx context.Context, tx *sql.Tx, generation uint64, id string, repair ManualCloseRecovery) error {
	var f PaperFill
	var raw, proof string
	var reduce int
	err := tx.QueryRowContext(ctx, `SELECT id,plan_id,position_id,venue,symbol,side,strategy,liquidity,
 quantity,price,notional_usd,fee_usd,realized_pnl_usd,reduce_only,note,created_at,pending_close,delivery_proof
 FROM paper_fills WHERE id=? AND task_pending=1 AND typeof(id)='text'
 AND typeof(plan_id)='text' AND typeof(position_id)='text' AND typeof(venue)='text'
 AND typeof(symbol)='text' AND typeof(side)='text' AND typeof(strategy)='text'
 AND typeof(liquidity)='text' AND typeof(note)='text' AND typeof(created_at)='integer'
 AND typeof(reduce_only)='integer' AND typeof(task_pending)='integer'
 AND typeof(quantity)='real' AND typeof(price)='real' AND typeof(notional_usd)='real'
 AND typeof(fee_usd)='real' AND typeof(realized_pnl_usd)='real'
 AND typeof(pending_close)='text' AND typeof(delivery_proof)='text'`, id).Scan(
		&f.ID, &f.PlanID, &f.PositionID, &f.Venue, &f.Symbol, &f.Side, &f.Strategy, &f.Liquidity, &f.Quantity, &f.Price, &f.NotionalUSD, &f.FeeUSD, &f.RealizedPnLUSD, &reduce, &f.Note, &f.CreatedAt, &raw, &proof)
	if err != nil {
		return err
	}
	f.ReduceOnly = reduce == 1
	want, err := deliveryProof(generation, f, raw)
	if err != nil || id == "" || f.ID != id || reduce < 0 || reduce > 1 || proof == "" {
		return ErrExecutionUncertain
	}
	if proof == want {
		return nil
	}
	var leg paperCloseEvent
	if repair == nil || json.Unmarshal([]byte(raw), &leg) != nil {
		return ErrExecutionUncertain
	}
	intent, err := closeIntent(generation, f, &leg, raw)
	if err != nil || intent != proof {
		return ErrExecutionUncertain
	}
	pos := leg.Pos
	key := f.PositionID
	if pos.Status == "partial" {
		key += "-p-" + f.ID
	} else if pos.Status != "closed" {
		return ErrExecutionUncertain
	}
	if f.PositionID == "" || pos.ID != key || pos.Venue != f.Venue || pos.Symbol != f.Symbol || pos.Quantity != f.Quantity || pos.ClosedAt != f.CreatedAt || pos.OpenedAt <= 0 || pos.OpenedAt > pos.ClosedAt || leg.ExitPrice != f.Price || oppositeSide(pos.Side) != f.Side {
		return ErrExecutionUncertain
	}
	var matched bool
	err = tx.QueryRowContext(ctx, `SELECT count(*)=1 FROM paper_positions WHERE id=? AND task_id=''
 AND venue=? AND symbol=? AND side=? AND opened_at=? AND entry_price=?
 AND ((?='partial' AND status='open' AND quantity>0)
 OR (?='closed' AND status='closed' AND closed_at=? AND quantity=?))`,
		f.PositionID, f.Venue, f.Symbol, pos.Side, pos.OpenedAt, pos.EntryPrice, pos.Status, pos.Status, pos.ClosedAt, pos.Quantity).Scan(&matched)
	if err != nil {
		return err
	}
	if !matched {
		return ErrExecutionUncertain
	}
	return repair(ctx, f, pos)
}

func finishDelivery(ctx context.Context, tx *sql.Tx, generation uint64, id string, repair ManualCloseRecovery) error {
	if err := verifyDelivery(ctx, tx, generation, id, repair); err != nil {
		return err
	}
	if err := requireTradeWrite(tx.ExecContext(ctx, "UPDATE paper_fills SET task_pending=0,pending_close='',delivery_proof='' WHERE id=? AND task_pending=1", id)); err != nil {
		return err
	}
	var ok bool
	if err := tx.QueryRowContext(ctx, "SELECT task_pending=0 AND pending_close='' AND delivery_proof='' FROM paper_fills WHERE id=?", id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrExecutionUncertain
	}
	return nil
}

// ReconcilePaperDelivery is only for a locked, verified paired startup after
// every other handoff gate. Never call the order path or replay a callback.
func ReconcilePaperDelivery(ctx context.Context, dir string, generation uint64, repair ManualCloseRecovery) error {
	if generation < 2 {
		return ErrExecutionUncertain
	}
	db, err := sqliteutil.Open(filepath.Join(dir, tradeDirName, tradeDBName), sqliteutil.OpenOptions{Durability: sqliteutil.SynchronousFull, MaxOpenConns: 1})
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var remaining int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM paper_fills WHERE task_pending IS NOT 0").Scan(&remaining); err != nil {
		return err
	}
	// Do not write a cross-store projection for an ambiguous batch.
	if remaining != 1 {
		repair = nil
	}
	for ; remaining > 0; remaining-- {
		var id string
		err = tx.QueryRowContext(ctx, "SELECT id FROM paper_fills WHERE task_pending IS NOT 0 LIMIT 1").Scan(&id)

		if err != nil {
			return err
		}
		if err = finishDelivery(ctx, tx, generation-1, id, repair); err != nil {
			return err
		}
	}
	var pending bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM paper_fills WHERE task_pending IS NOT 0)").Scan(&pending); err != nil {
		return err
	}
	if pending {
		return ErrExecutionUncertain
	}
	return tx.Commit()
}
