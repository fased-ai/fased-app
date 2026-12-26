package custody

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

// Keep this local to the signer. An estimate can be nonzero even when no
// USD cap applied. A nil reservation identifies reviews from older versions.
type executedReview struct {
	WalletReview
	ReservedUSDMicro *uint64 `json:"reservedUsdMicro,string,omitempty"`
}

func (s *Service) finalizeLedgerEntryState(ctx context.Context, w WalletPublic, entry LedgerEntry, nextState, statusErr string) (LedgerEntry, error) {
	return s.storeLedgerOutcome(ctx, w, entry, nextState, statusErr, "tx_reconciled", "owner", fmt.Sprintf("Reconciled %s -> %s", entry.ID, nextState))
}

// The immediate sender and the recovery worker race after dispatch. Only the
// transaction that wins the terminal transition may settle the reservation.
func (s *Service) storeLedgerOutcome(ctx context.Context, w WalletPublic, entry LedgerEntry, nextState, statusErr, event, actor, summary string) (LedgerEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return entry, errors.New("custody store closed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return entry, err
	}
	defer tx.Rollback()
	updated := entry
	updated.State = nextState
	updated.Error = statusErr
	updated.UpdatedAt = s.now().UTC().Unix()
	raw, err := json.Marshal(updated)
	if err != nil {
		return entry, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE ledger SET state=?,payload_json=?,updated_at=?
 WHERE id=? AND wallet_id=? AND review_id=? AND state IN (?,?,?)`, nextState, string(raw), updated.UpdatedAt, entry.ID, w.ID, entry.ReviewID, LedgerReserved, LedgerBroadcast, LedgerUnknown)
	if err != nil {
		return entry, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return entry, err
	}
	if n == 0 {
		var persisted string
		if err := tx.QueryRowContext(ctx, `SELECT payload_json FROM ledger WHERE id=? AND wallet_id=? AND review_id=? AND state IN (?,?)`, entry.ID, w.ID, entry.ReviewID, LedgerConfirmed, LedgerFailed).Scan(&persisted); err != nil {
			return entry, err
		}
		var winner LedgerEntry
		if err := json.Unmarshal([]byte(persisted), &winner); err != nil {
			return entry, err
		}
		return winner, nil
	}
	if nextState == LedgerConfirmed || nextState == LedgerFailed {
		if err := s.settleReviewTxLocked(ctx, tx, updated, firstStr(entry.Cluster, firstStr(w.RPC.Cluster, "mainnet-beta"))); err != nil {
			return entry, err
		}
	}
	if err := s.appendAuditExecLocked(ctx, tx, w.ID, event, actor, summary, entry.PolicyHash); err != nil {
		return entry, err
	}
	if err := tx.Commit(); err != nil {
		return entry, err
	}
	if s.rpcRT != nil {
		s.rpcRT.invalidateWallet(w.ID)
	}
	return updated, nil
}

func (s *Service) settleReviewTxLocked(ctx context.Context, tx *sql.Tx, entry LedgerEntry, cluster string) error {
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT payload_json FROM reviews WHERE id=? AND wallet_id=? AND status=?`, entry.ReviewID, entry.WalletID, ReviewStatusExecuted).Scan(&raw); err != nil {
		return fmt.Errorf("load executed review: %w", err)
	}
	var rev executedReview
	if err := json.Unmarshal([]byte(raw), &rev); err != nil {
		return err
	}
	if rev.ID != entry.ReviewID || rev.WalletID != entry.WalletID || rev.Status != ReviewStatusExecuted ||
		rev.Operation != entry.Operation || rev.AmountRaw != entry.AmountRaw || rev.PolicyHash != entry.PolicyHash ||
		rev.EstimatedFeeLamports != entry.FeeLamports || rev.Mint != entry.Mint {
		return errors.New("ledger does not match executed review")
	}
	sol, err := reviewSOLDebit(rev.WalletReview)
	if err != nil {
		return err
	}
	mint, spl := reviewSPLDebit(rev.WalletReview)
	day := time.Unix(entry.CreatedAt, 0).UTC().Format("2006-01-02")
	var usd uint64
	if rev.ReservedUSDMicro != nil {
		usd = *rev.ReservedUSDMicro
	} else if rev.EstimatedUSD > 0 {
		// Older signers allowed one outstanding dispatch per wallet. An
		// estimate by itself is not evidence of a USD reservation.
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_raw),0) FROM daily_asset_usage
 WHERE wallet_id=? AND cluster=? AND day_utc=? AND asset_key='usd:daily'`, entry.WalletID, cluster, day).Scan(&usd); err != nil {
			return err
		}
		if scaled := math.Round(rev.EstimatedUSD * 1_000_000); usd != 0 && (scaled >= 1<<63 || usd != uint64(scaled)) {
			return errors.New("ambiguous legacy USD reservation")
		}
	}
	confirmed := entry.State == LedgerConfirmed
	settle := func(asset string, amount uint64) error {
		if amount == 0 {
			return nil
		}
		var spend uint64
		if confirmed {
			spend = amount
		}
		var res sql.Result
		var err error
		if asset == "" {
			res, err = tx.ExecContext(ctx, `UPDATE daily_usage SET reserved_raw=reserved_raw-?,spent_raw=spent_raw+? WHERE wallet_id=? AND cluster=? AND day_utc=? AND reserved_raw>=?`, amount, spend, entry.WalletID, cluster, day, amount)
		} else {
			res, err = tx.ExecContext(ctx, `UPDATE daily_asset_usage SET reserved_raw=reserved_raw-?,spent_raw=spent_raw+? WHERE wallet_id=? AND cluster=? AND day_utc=? AND asset_key=? AND reserved_raw>=?`, amount, spend, entry.WalletID, cluster, day, asset, amount)
		}
		return requireReservation(res, err)
	}
	if err := settle("", sol); err != nil {
		return err
	}
	if mint != "" {
		if err := settle("spl:"+mint, spl); err != nil {
			return err
		}
	}
	if err := settle("usd:daily", usd); err != nil {
		return err
	}
	if rev.Operation == MiningOpCommit && rev.AmountRaw > 0 {
		return s.settleMiningRoundTxLocked(ctx, tx, entry.WalletID, firstStr(rev.MiningCluster, cluster), rev.MiningRoundSlot, rev.AmountRaw, confirmed)
	}
	if isMiningKeeperGasOp(rev.Operation) {
		gas := rev.EstimatedFeeLamports
		if gas == 0 {
			gas = 10_000
		}
		return s.settleFallbackGasTxLocked(ctx, tx, entry.WalletID, day, gas, confirmed)
	}
	return nil
}

func requireReservation(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("missing or insufficient reservation")
	}
	return nil
}
