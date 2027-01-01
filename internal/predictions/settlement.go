package predictions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strings"

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

var errFunds = errors.New("Polymarket balance unavailable or reserved")
var errSettlement = errors.New("Polymarket settlement evidence incomplete")

func micros(v float64) int64 {
	x := v * 1e6
	if x < 0 || x > 1<<53 || math.IsNaN(x) || math.Abs(x-math.Round(x)) > 1e-6 {
		return -1
	}
	return int64(math.Round(x))
}

// Match a recovered order to the exact principal and fee budget held before signing.
func heldTerms(r OrderRecord) (string, int64, error) {
	net, _, err := NetworkChainID(r.Network)
	if err != nil || r.Network == "" || net != "polygon" || r.ExecutionMode != "live" || r.TokenID == "" || r.WalletID == "" || r.ConditionID == "" || r.ID == "" || r.OrderHash == "" {
		return "", 0, errFunds
	}
	token, ok := new(big.Int).SetString(r.TokenID, 10)
	if !ok || token.Sign() <= 0 || token.BitLen() > 256 || token.String() != r.TokenID || !validWord(r.OrderHash) || r.ID != "poly_"+r.OrderHash[2:] || micros(r.Shares) <= 0 {
		return "", 0, errFunds
	}
	asset, amount := r.TokenID, micros(r.Shares)
	if r.Side == "buy" {
		cash, fee := micros(r.NotionalUSD), micros(r.FeeEstimateUSD)
		if cash <= 0 || fee < 0 {
			return "", 0, errFunds
		}
		asset, amount = "cash", cash+fee
	} else if r.Side != "sell" {
		return "", 0, errFunds
	}
	if amount <= 0 {
		return "", 0, errFunds
	}
	return asset, amount, nil
}

// ReserveVenue holds Polygon maker funds independently of Trade's risk budget.
// If settlement raced the fresh balance read, reject that snapshot. No network
// call runs inside a write transaction. An orphan after dispatch stays held.
func (s *Store) ReserveVenue(ctx context.Context, r OrderRecord, maker, exchange string, read func(context.Context) (int64, uint64, error)) error {
	maker, e := venuecrypto.ValidateEthereumAddress(maker)
	asset, amount, err := heldTerms(r)
	if e != nil || err != nil {
		return errFunds
	}
	const generation = "SELECT count(*) FROM polygon_holds WHERE maker=? AND asset=? AND settled=1"
	var before int64
	if err = s.db.QueryRowContext(ctx, generation, maker, asset).Scan(&before); err != nil {
		return err
	}
	available, block, err := read(ctx)
	if err != nil {
		return err
	}
	if available < amount || block == 0 {
		return errFunds
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// A same-ID insert must not conceal a missing historical hold.
	if err = checkReleased(ctx, tx, r.SignerAddress, maker, r.WalletID); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO polygon_holds(id,maker,asset,exchange,amount,first_block)
 SELECT ?,?,?,?,?,? WHERE (`+generation+`)=?
 AND NOT EXISTS (SELECT 1 FROM polymarket_orders WHERE id=?)
 AND (SELECT coalesce(sum(amount),0) FROM polygon_holds WHERE maker=? AND asset=? AND settled=0)<=?
 AND NOT EXISTS (SELECT 1 FROM polymarket_orders o LEFT JOIN polygon_holds h ON h.id=o.id
 WHERE o.execution_mode='live' AND o.status IN ('dispatch_pending','submitted_live','cancel_pending') AND h.id IS NULL
 AND json_extract(o.payload_json,'$.walletId')=?)`, r.ID, maker, asset, exchange, amount, block, maker, asset, before, r.ID, maker, asset, available-amount, r.WalletID)
	if err != nil {
		return err
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return errFunds
	}
	return tx.Commit()
}

// Only the invocation that inserted this hold may release it before dispatch.
func (s *Store) ReleaseUnsent(ctx context.Context, id string) error {
	_, e := s.db.ExecContext(ctx, `DELETE FROM polygon_holds WHERE id=? AND settled=0 AND NOT EXISTS(SELECT 1 FROM polymarket_orders WHERE id=?)`, id, id)
	return e
}

type venueFill struct {
	Tx                       string
	Index, Shares, Cash, Fee int64
}

// MatchedMicros accepts venue display padding but never rounds away an
// unsettled fraction. Sync and recovery must agree before leaving pending.
func MatchedMicros(raw string) (int64, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 96 || strings.Trim(raw, "0123456789+.") != "" {
		return 0, false
	}
	n, ok := new(big.Rat).SetString(raw)
	if !ok || n.Sign() < 0 {
		return 0, false
	}
	n.Mul(n, big.NewRat(1000000, 1))
	if !n.IsInt() || !n.Num().IsInt64() {
		return 0, false
	}
	return n.Num().Int64(), true
}

func terminalMatch(status string, matched, size int64) bool {
	switch status {
	case "cancelled":
		return matched == 0 && size > 0
	case "filled_live":
		return matched > 0 && matched == size
	case "partially_filled_cancelled":
		return matched > 0 && matched < size
	}
	return false
}

func validPendingQuantity(r OrderRecord) bool {
	if r.MatchedShares == "" {
		return true
	} // No observation yet.
	n, ok := MatchedMicros(r.MatchedShares)
	return ok && n < micros(r.Shares)
}

// A restored receipt may retain actual execution values even when its
// cumulative quantity is missing. Estimates are not evidence of a fill.
func (r OrderRecord) hasFillEvidence() bool {
	return r.FeeUSD != 0 || r.FillPrice != 0
}

func validProgress(r OrderRecord, status, raw string) bool {
	if status == "cancelled" && r.hasFillEvidence() {
		return false
	}
	if (r.Status != "submitted_live" && r.Status != "cancel_pending") || !validPendingQuantity(r) {
		return false
	}
	// A cancellation claim preserves even a legacy unknown quantity.
	if status == "cancel_pending" && r.MatchedShares == raw {
		return true
	}
	if r.OrderHash == "" && raw == "" && r.MatchedShares == "" {
		return true
	}
	matched, ok := MatchedMicros(raw)
	if !ok {
		return false
	}
	if r.MatchedShares != "" {
		prior, ok := MatchedMicros(r.MatchedShares)
		if !ok || matched < prior {
			return false
		}
	}
	size := micros(r.Shares)
	return (status == r.Status || status == "cancel_pending") && matched < size || terminalMatch(status, matched, size)
}

// A live hash is unique on Polygon. A second projection under another ID
// or a fill already written against an unsettled hold needs manual review.
const uncontestedHold = `NOT EXISTS (SELECT 1 FROM polygon_fills f WHERE f.id=h.id)
 AND ` + uniqueProjection

const uniqueProjection = `NOT EXISTS (SELECT 1 FROM polymarket_orders other
 WHERE other.execution_mode='live' AND other.id<>h.id
 AND coalesce(lower(trim(json_extract(other.payload_json,'$.network'))),'') NOT IN ('amoy','testnet')
 AND ('0x'||substr(h.id,6)) IN (lower(trim(json_extract(other.payload_json,'$.orderHash'))),
 lower(trim(json_extract(other.payload_json,'$.venueOrderId')))))`

var errHoldReview = errors.New("Polygon funds remain reserved: missing or conflicting order evidence")

// CheckVenueHolds runs before a wallet sync can accept a venue receipt.
// Pre-staging holds lack wallet and reviewed terms. A hash match alone
// cannot reconstruct them. Scope those rows by signer or configured maker.
func (s *Store) CheckVenueHolds(ctx context.Context, wallet, signer, funder string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.db == nil {
		return errHoldReview
	}
	if err := checkReleased(ctx, s.db, signer, funder, wallet); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT h.id,h.maker,h.asset,h.amount,h.exchange,h.first_block,
 coalesce(o.payload_json,''),coalesce(o.status,''),coalesce(o.execution_mode,''),`+uncontestedHold+`
 FROM polygon_holds h LEFT JOIN polymarket_orders o ON o.id=h.id
 WHERE h.settled=0 AND (h.maker=? OR h.maker=? OR json_extract(o.payload_json,'$.walletId')=?)`, signer, funder, wallet)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, maker, asset, exchange, raw, status, mode string
		var amount, first int64
		var unique bool
		if err = rows.Scan(&id, &maker, &asset, &amount, &exchange, &first, &raw, &status, &mode, &unique); err != nil {
			return err
		}
		var r OrderRecord
		if !unique || first <= 0 || !validHoldExchange(exchange) ||
			json.Unmarshal([]byte(raw), &r) != nil || r.ID != id || r.Status != status || r.ExecutionMode != mode ||
			r.WalletID != wallet || !strings.EqualFold(r.SignerAddress, signer) || (!strings.EqualFold(maker, signer) && !strings.EqualFold(maker, funder)) {
			return errHoldReview
		}
		a, n, e := heldTerms(r)
		if e != nil || a != asset || n != amount {
			return errHoldReview
		}
		if status == "dispatch_pending" {
			if r.VenueOrderID != "" || r.SignatureHex != "" || r.MatchedShares != "" {
				return errHoldReview
			}
			continue
		}
		if !strings.EqualFold(r.OrderHash, r.VenueOrderID) {
			return errHoldReview
		}
		switch status {
		case "submitted_live", "cancel_pending":
			if !validPendingQuantity(r) {
				return errHoldReview
			}
		case "cancelled", "filled_live", "partially_filled_cancelled":
			matched, ok := MatchedMicros(r.MatchedShares)
			if !ok || !terminalMatch(status, matched, micros(r.Shares)) || (matched == 0 && r.hasFillEvidence()) {
				return errHoldReview
			}
		default:
			return errHoldReview
		}
	}
	return rows.Err()
}

func (s *Store) settle(ctx context.Context, h venueHold, fills []venueFill) error {
	r := h.r
	matched, ok := MatchedMicros(r.MatchedShares)
	asset, amount, err := heldTerms(r)
	if err != nil || !ok || !terminalMatch(r.Status, matched, micros(r.Shares)) || !strings.EqualFold(r.OrderHash, r.VenueOrderID) {
		return errSettlement
	}
	left := matched
	original, e := json.Marshal(r)
	if e != nil {
		return e
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	// Claim inside the same transaction as all fill inserts and the receipt.
	res, e := tx.ExecContext(ctx, `UPDATE polygon_holds AS h SET settled=1 WHERE id=? AND settled=0 AND asset=? AND amount=?
 AND maker=? AND exchange=? AND first_block=? AND `+uncontestedHold, r.ID, asset, amount, h.maker, h.exchange, h.first)
	if e != nil {
		return e
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return errSettlement
	}
	var fee, cash int64
	for _, f := range fills {
		if f.Shares <= 0 || f.Shares > left || f.Cash <= 0 || f.Cash > f.Shares || f.Fee < 0 || f.Fee > f.Cash {
			return errSettlement
		}
		left -= f.Shares
		fee += f.Fee
		cash += f.Cash
		result, err := tx.ExecContext(ctx, "INSERT INTO polygon_fills(tx,idx,id,shares,cash,fee) VALUES(?,?,?,?,?,?)", f.Tx, f.Index, r.ID, f.Shares, f.Cash, f.Fee)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errSettlement
		}
	}
	if left != 0 {
		return errSettlement
	}
	if r.Side == "buy" && cash+fee > amount {
		return errSettlement
	}
	finalFee := float64(fee) / 1e6
	var finalPrice float64
	if matched > 0 {
		finalPrice = float64(cash) / float64(matched)
	}
	// Never replace contradictory surviving values with a new observation.
	if (r.FeeUSD != 0 && r.FeeUSD != finalFee) || (r.FillPrice != 0 && r.FillPrice != finalPrice) {
		return errSettlement
	}
	r.FeeUSD, r.FillPrice = finalFee, finalPrice
	updated, e := json.Marshal(r)
	if e != nil {
		return e
	}
	res, e = tx.ExecContext(ctx, "UPDATE polymarket_orders SET payload_json=? WHERE id=? AND payload_json=? AND status=?", string(updated), r.ID, string(original), r.Status)
	if e != nil {
		return e
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return errSettlement
	}
	if err := verifySettlement(ctx, tx, h, asset, amount, string(updated), fills); err != nil {
		return err
	}
	return tx.Commit()
}

// RowsAffected excludes trigger side effects. Check the final state after
// every write, including the individual fee assigned to each log.
func verifySettlement(ctx context.Context, tx *sql.Tx, hold venueHold, asset string, amount int64, payload string, fills []venueFill) error {
	r := hold.r
	var present bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM polygon_holds h JOIN polymarket_orders o ON o.id=h.id
 WHERE h.id=? AND h.settled=1 AND h.asset=? AND h.amount=? AND h.maker=? AND h.exchange=? AND h.first_block=?
 AND o.execution_mode='live' AND o.status=? AND o.payload_json=? AND o.market_id=? AND o.story_id=? AND o.task_id=? AND o.created_at=?
 AND `+uniqueProjection+`)`, r.ID, asset, amount, hold.maker, hold.exchange, hold.first, r.Status, payload, r.MarketID, r.StoryID, r.TaskID, r.CreatedAt).Scan(&present)
	if err != nil || !present {
		return errors.Join(errSettlement, err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT tx,idx,shares,cash,fee FROM polygon_fills WHERE id=?", r.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	expected := make(map[venueFill]bool, len(fills))
	for _, f := range fills {
		expected[f] = true
	}
	for rows.Next() {
		var f venueFill
		if err := rows.Scan(&f.Tx, &f.Index, &f.Shares, &f.Cash, &f.Fee); err != nil {
			return err
		}
		if !expected[f] {
			return errSettlement
		}
		delete(expected, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(expected) != 0 {
		return errSettlement
	}
	return nil
}

// Only an unambiguous one-to-one history match can carry an actual fee.
// Unknown and verified zero have different accounting meanings.
func (s *Store) AttachFees(ctx context.Context, maker string, h []PolymarketTradeFill) error {
	type key struct {
		hash, token, condition, side string
		shares, cash                 int64
	}
	index := map[key]*PolymarketTradeFill{}
	for i := range h {
		f := &h[i]
		f.FeeMicros = nil
		if !strings.EqualFold(f.ProxyWallet, maker) {
			continue
		}
		k := key{strings.ToLower(f.TransactionHash), f.TokenID, strings.ToLower(f.ConditionID), strings.ToLower(f.Side), micros(f.Size), micros(f.Price * f.Size)}
		if _, seen := index[k]; seen {
			index[k] = nil
		} else {
			index[k] = f
		}
	}
	if len(index) == 0 {
		return nil
	}
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = checkSettlementRows(ctx, tx, "", maker, ""); e != nil {
		return e
	}
	verified := make(map[*PolymarketTradeFill]int64)
	rows, e := tx.QueryContext(ctx, `SELECT lower(f.tx),json_extract(o.payload_json,'$.tokenId'),lower(json_extract(o.payload_json,'$.conditionId')),json_extract(o.payload_json,'$.side'),f.shares,f.cash,f.fee
 FROM polygon_fills f JOIN polygon_holds h ON h.id=f.id JOIN polymarket_orders o ON o.id=f.id WHERE h.maker=? AND h.settled=1`, maker)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var k key
		var fee int64
		if e = rows.Scan(&k.hash, &k.token, &k.condition, &k.side, &k.shares, &k.cash, &fee); e != nil {
			return e
		}
		if f := index[k]; f != nil {
			if _, duplicate := verified[f]; duplicate {
				delete(verified, f)
				delete(index, k)
			} else {
				verified[f] = fee
			}
		}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	for f, fee := range verified {
		f.FeeMicros = &fee
	}
	return nil
}

// ConfirmDispatch binds a direct acknowledgement or a verified venue observation
// to the unsigned pre-dispatch record. Only settlement can release the hold.
func (s *Store) ConfirmDispatch(ctx context.Context, pending OrderRecord, id, status, matched, signature string) (OrderRecord, error) {
	asset, amount, err := heldTerms(pending)
	if err != nil || pending.Status != "dispatch_pending" || pending.SignerAddress == "" || pending.VenueOrderID != "" || pending.SignatureHex != "" || pending.MatchedShares != "" || !strings.EqualFold(id, pending.OrderHash) {
		return OrderRecord{}, errSettlement
	}
	next := pending
	next.Status = "submitted_live"
	if signature != "" {
		if status != "submitted_live" || matched != "" {
			return OrderRecord{}, errSettlement
		}
	} else if status == "cancel_pending" || !validProgress(next, status, matched) {
		return OrderRecord{}, errSettlement
	}
	next.VenueOrderID, next.Status, next.MatchedShares, next.SignatureHex = id, status, matched, signature
	before, err := json.Marshal(pending)
	if err != nil {
		return OrderRecord{}, err
	}
	after, err := json.Marshal(next)
	if err != nil {
		return OrderRecord{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return OrderRecord{}, errSettlement
	}
	return s.commitProgress(ctx, next, string(after), `UPDATE polymarket_orders SET status=?,payload_json=?
 WHERE id=? AND status='dispatch_pending' AND execution_mode='live' AND payload_json=?
 AND EXISTS(SELECT 1 FROM polygon_holds AS h WHERE id=? AND asset=? AND amount=? AND settled=0 AND `+uncontestedHold+`)
 AND NOT EXISTS(SELECT 1 FROM polymarket_orders WHERE execution_mode='live'
 AND json_extract(payload_json,'$.walletId')=? AND lower(json_extract(payload_json,'$.venueOrderId'))=lower(?)
 AND lower(trim(json_extract(payload_json,'$.network'))) IN ('polygon',?))`, status, string(after), pending.ID, string(before), pending.ID, asset, amount, pending.WalletID, id, networkAlias("polygon"))
}
