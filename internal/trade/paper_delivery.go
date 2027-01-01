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

// The callbacks have committed before this receipt is written. A crash before
// that point is ambiguous. Never infer delivery from a fill or a position alone.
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
	// Keep proof and consumption in separate FULL commits. After an interrupted
	// second commit a successor can finish without calling either receiver.
	err = st.riskWrite(ctx, func(tx *sql.Tx) error {
		if e := requireTradeWrite(tx.ExecContext(ctx, "UPDATE paper_fills SET delivery_proof=? WHERE id=? AND task_pending=1 AND delivery_proof=''", proof, f.ID)); e != nil {
			return e
		}
		return verifyDelivery(ctx, tx, generation, f.ID)
	})
	if err != nil {
		return err
	}
	return st.riskWrite(ctx, func(tx *sql.Tx) error { return finishDelivery(ctx, tx, generation, f.ID) })
}

func verifyDelivery(ctx context.Context, tx *sql.Tx, generation uint64, id string) error {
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
	if err != nil || id == "" || f.ID != id || reduce < 0 || reduce > 1 || proof != want {
		return ErrExecutionUncertain
	}
	return nil
}

func finishDelivery(ctx context.Context, tx *sql.Tx, generation uint64, id string) error {
	if err := verifyDelivery(ctx, tx, generation, id); err != nil {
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
func ReconcilePaperDelivery(ctx context.Context, dir string, generation uint64) error {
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
	for ; remaining > 0; remaining-- {
		var id string
		err = tx.QueryRowContext(ctx, "SELECT id FROM paper_fills WHERE task_pending IS NOT 0 LIMIT 1").Scan(&id)

		if err != nil {
			return err
		}
		if err = finishDelivery(ctx, tx, generation-1, id); err != nil {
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
