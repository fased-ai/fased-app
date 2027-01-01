package trade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

// Amendment is the reviewed replacement, scoped to the original venue leg.
// The caller cannot supply the old notional or choose the credit it receives.
type Amendment struct {
	Ref                        VenueOrderRef
	Price, Quantity, RiskPrice float64
	Side                       string
	ReduceOnly                 bool
}
type amendmentHold struct {
	Amendment
	PlanID, Attempt string
	Delta           float64
	External        bool
}

func amendmentKey(ref VenueOrderRef) string {
	return "amend:" + orderKey(ref)
}

func (s *Service) reserveChanges(ctx context.Context, scope AccountScope, changes []Amendment) ([]amendmentHold, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if halted, _, err := s.isKillHalted(ctx); err != nil {
		return nil, err
	} else if halted {
		return nil, ErrKillSwitchActive
	}
	pol, err := s.refreshPolicyDay(ctx)
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return nil, ErrRiskRejected
	}
	venue := changes[0].Ref.normalized().Venue
	usage := pol.usage(venue, scope.Network, false)
	_, pending, err := s.store.scopedCapacity(ctx, venue, scope.Network, false)
	if err != nil {
		return nil, err
	}
	var holds []amendmentHold
	var total float64
	stories, clusters := map[string]float64{}, map[string]float64{}
	type exposure struct {
		amount         float64
		story, cluster string
	}
	var charges []exposure
	for _, a := range changes {
		a.Ref = a.Ref.normalized()
		ref := a.Ref
		if !ref.valid() || ref.Network != scope.Network || ref.AccountID != changes[0].Ref.AccountID || ref.Venue != changes[0].Ref.Venue || !isFinitePositive(a.Price) || !isFinitePositive(a.Quantity) || !isFinitePositive(a.Price*a.Quantity) {
			return nil, ErrRiskRejected
		}
		if (ref.Venue == "lighter" && (ref.AccountIndex <= 0 || ref.VaultAddress != "")) || ref.Venue == "hyperliquid" && ref.AccountIndex != 0 {
			return nil, ErrRiskRejected
		}
		if a.RiskPrice == 0 {
			a.RiskPrice = a.Price
		}
		if a.RiskPrice < a.Price || !isFinitePositive(a.RiskPrice*a.Quantity) {
			return nil, ErrRiskRejected
		}
		id, e := newPlanID()
		if e != nil {
			return nil, e
		}
		h := amendmentHold{Amendment: a, Attempt: id}
		p, e := s.store.activeVenuePlan(ctx, ref)
		if e != nil && !errors.Is(e, ErrPlanNotFound) {
			return nil, e
		}
		h.External = errors.Is(e, ErrPlanNotFound)
		h.PlanID = p.ID
		next := a.RiskPrice * a.Quantity
		old := 0.0
		protective := p.StopOrderID == ref.OrderID
		for _, leg := range p.TakeProfitLegs {
			protective = protective || leg.VenueOrderID == ref.OrderID
		}
		if !h.External {
			// The Task approved one order. A replacement can change its size
			// or leave the one-minute timer bound to a retired venue ID.
			if p.CancelAfterMinute {
				return nil, fmt.Errorf("%w: cancel the timed Task order before placing a replacement", ErrRiskRejected)
			}
			if ref.Venue == "lighter" && p.ClientOrderID == ref.OrderID {
				return nil, ErrExecutionUncertain
			}
			if protective || p.ReduceOnly {
				if ref.Venue == "hyperliquid" && !a.ReduceOnly {
					return nil, ErrRiskRejected
				}
				h.ReduceOnly = true
			} else {
				if a.Side != "" && a.Side != p.Side || a.ReduceOnly {
					return nil, ErrRiskRejected
				}
				h.Side = p.Side
				qty := p.Quantity - p.FilledQty
				if p.PendingQty > 0 {
					qty = p.PendingQty - p.PendingFilled
				}
				old = math.Max(0, qty) * math.Max(p.EntryPrice, p.ReservedPrice)
			}
		} else if ref.Venue == "lighter" {
			h.ReduceOnly = false
		}
		delta := math.Max(0, next-old)
		if h.ReduceOnly {
			delta = 0
		}
		delta, e = riskSumUSD(delta)
		if e != nil {
			return nil, e
		}
		h.Delta = delta
		charge := exposure{amount: delta}
		if delta > 0 {
			total, e = riskSumUSD(total, delta)
			if e != nil {
				return nil, e
			}
			if !s.budgetCurrent(pol) || s.staleMargin(pol, venue, scope.Network) || pol.DrawdownBreakerEnabled && pol.DrawdownTripped || usage.DailyLossUSD >= pol.MaxDailyLossUSD || next > pol.MaxOrderNotionalUSD || exceedsRiskUSD(pol.MaxDailyNotionalUSD, usage.DailyNotionalUSD, pending, total) {
				return nil, fmt.Errorf("%w: amendment exceeds risk budget", ErrRiskRejected)
			}
			p.AccountID, p.ExecutionNetwork = ref.AccountID, ref.Network
			if e = s.checkAccountUsage(ctx, p, scope, total); e != nil {
				return nil, e
			}
			charge.story, charge.cluster = p.StoryID, p.ClusterKey
			if stories[p.StoryID], e = riskSumUSD(stories[p.StoryID], delta); e != nil {
				return nil, e
			}
			if clusters[p.ClusterKey], e = riskSumUSD(clusters[p.ClusterKey], delta); e != nil {
				return nil, e
			}
			if e = s.checkStoryRiskLocked(ctx, pol, riskEnvironment(venue, scope.Network, false), p.StoryID, "", false, stories[p.StoryID]); e != nil {
				return nil, e
			}
			if e = s.checkStoryRiskLocked(ctx, pol, riskEnvironment(venue, scope.Network, false), "", p.ClusterKey, false, clusters[p.ClusterKey]); e != nil {
				return nil, e
			}
		}
		holds = append(holds, h)
		charges = append(charges, charge)
	}
	err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		for i, h := range holds {
			data, e := json.Marshal(h)
			if e != nil {
				return e
			}
			c := charges[i]
			r, e := tx.ExecContext(ctx, `INSERT INTO trade_reservations(id,account,network,symbol,story,cluster,amount,kind,created_at,attempt)
 VALUES(?,?,?,?,?,?,?,'amend',?,?) ON CONFLICT(id) DO NOTHING`, amendmentKey(h.Ref), h.Ref.AccountID, h.Ref.Network, h.Ref.Symbol, c.story, c.cluster, c.amount, s.now().Unix(), string(data))
			if e != nil {
				return e
			}
			if n, e := r.RowsAffected(); e != nil || n != 1 {
				return errors.Join(ErrExecutionUncertain, e)
			}
		}
		return nil
	})
	if err == nil {
		s.liveInFlight.Add(1)
	}
	return holds, err
}

// ExecuteAmendments reserves every increase before a single or batch dispatch.
// No database transaction or risk lock spans the provider call.
func (s *Service) ExecuteAmendments(ctx context.Context, scope AccountScope, changes []Amendment, send func(context.Context) ([]LiveExecReceipt, error)) error {
	if len(changes) == 0 || send == nil {
		return ErrRiskRejected
	}
	holds, err := s.reserveChanges(ctx, scope, changes)
	if err != nil {
		return err
	}
	defer s.liveInFlight.Add(-1)
	results, err := send(ctx)
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	seen, err := batchResults(len(holds), results, err)
	if errors.Is(err, ErrExecutionUncertain) {
		return err
	}
	var bound []VenueOrderRef
	s.opMu.Lock()
	var failures error
	for i, h := range holds {
		if err == nil {
			if e := results[i].checkLeg(h.Ref, h.Quantity, seen); e != nil {
				failures = errors.Join(failures, e)
				continue
			}
		}
		if err != nil || results[i].Rejected {
			failures = errors.Join(failures, s.store.release(finish, amendmentKey(h.Ref)))
			continue
		}
		r := results[i]
		// Lighter transaction acceptance does not prove an order replacement.
		if h.Ref.Venue == "lighter" {
			continue
		}
		if e := s.retainAndCommitChange(finish, h, r); e != nil {
			failures = errors.Join(failures, ErrExecutionUncertain, e)
		} else {
			ref := h.Ref
			ref.OrderID = r.VenueOrderID
			bound = append(bound, ref)
		}
	}
	s.opMu.Unlock()
	for _, ref := range bound {
		if _, e := s.replayBoundFills(finish, ref); e != nil {
			failures = errors.Join(failures, ErrExecutionUncertain, e)
		}
	}
	return errors.Join(err, failures)
}

func (s *Service) commitChange(ctx context.Context, h amendmentHold, r LiveExecReceipt) error {
	id := r.VenueOrderID
	// A default Hyperliquid acknowledgement echoes the original ID. It is
	// not evidence that the replacement kept that ID.
	if h.Ref.Venue == "hyperliquid" && id == h.Ref.OrderID && !r.Immediate && r.PartialQty == 0 {
		return ErrExecutionUncertain
	}
	p, err := s.store.activeVenuePlan(ctx, h.Ref)
	if h.External {
		if !errors.Is(err, ErrPlanNotFound) {
			return ErrExecutionUncertain
		}
		p = OrderPlan{ID: h.Attempt, AccountID: h.Ref.AccountID, ExecutionNetwork: h.Ref.Network, VenueAccountIndex: h.Ref.AccountIndex, VaultAddress: h.Ref.VaultAddress, Venue: h.Ref.Venue, Symbol: h.Ref.Symbol, Side: h.Side, ReduceOnly: h.ReduceOnly, Status: StatusActive, Source: "native", Mode: ModeManual, ExecutionMode: ExecutionModeLive, Strategy: StrategyLimit, CreatedAt: s.now().Unix(), SubmittedAt: s.now().Unix()}
		recordVenueOrderID(&p, h.Ref.OrderID)
	} else if err != nil || p.ID != h.PlanID {
		return ErrExecutionUncertain
	}
	if id != h.Ref.OrderID {
		next := h.Ref
		next.OrderID = id
		if _, e := s.store.activeVenuePlan(ctx, next); !errors.Is(e, ErrPlanNotFound) {
			return ErrExecutionUncertain
		}
		for _, old := range p.VenueOrderIDs {
			if old == id {
				return ErrExecutionUncertain
			}
		}
	}
	return s.saveChange(ctx, p, h, r, s.now().Unix())
}

func (s *Service) saveChange(ctx context.Context, p OrderPlan, h amendmentHold, r LiveExecReceipt, at int64) error {
	id := r.VenueOrderID
	parent := p.VenueOrderID == h.Ref.OrderID && p.StopOrderID != h.Ref.OrderID
	for _, leg := range p.TakeProfitLegs {
		if leg.VenueOrderID == h.Ref.OrderID {
			parent = false
		}
	}
	if parent && h.Delta > 0 {
		day := time.Unix(at, 0).UTC().Truncate(24 * time.Hour).Unix()
		p.AmendmentVolume = p.accountVolume(day) + h.Delta
		p.AmendmentDay = day
	}
	applyAmendment(&p, h.Ref, id, h.Price, h.Quantity)
	if parent {
		p.ReservedPrice = h.RiskPrice
		if p.Strategy != StrategyIceberg {
			p.Quantity = h.Quantity + p.FilledQty
		}
		if id != h.Ref.OrderID {
			p.PendingFilled = 0
		} else {
			p.PendingQty += p.PendingFilled
		}
		if r.Immediate || r.PartialQty != 0 {
			status := StatusActive
			if r.Immediate {
				status = StatusFilled
			}
			_, ok := p.applyObservation(VenueReceipt{Ref: p.VenueOrderRef(id), Status: status, Filled: r.PartialQty, Quantity: h.Quantity}, s.now().Unix())
			if !ok {
				return ErrExecutionUncertain
			}
			if r.FilledPrice > 0 && p.FilledQty == p.PendingFilled {
				p.AvgFillPrice = r.FilledPrice
			}
		}
	}
	p.UpdatedAt = at
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		if id != h.Ref.OrderID || h.External {
			if err := claimOrderID(ctx, tx, p, id); err != nil {
				return err
			}
		}
		var amount float64
		var story, cluster string
		if err := tx.QueryRowContext(ctx, `DELETE FROM trade_reservations WHERE id=? AND kind='amend' AND json_extract(attempt,'$.Attempt')=? RETURNING amount,story,cluster`, amendmentKey(h.Ref), h.Attempt).Scan(&amount, &story, &cluster); err != nil {
			return err
		}
		return s.store.commitRiskTx(ctx, tx, p, raw, h.Attempt, "amend", story, cluster, amount)
	})
	if err == nil {
		s.store.notifyMutated()
	}
	return err
}

// Settle a Lighter change only from matching scoped order terms. Partial
// evidence and stale snapshots leave the reservation intact.
func (s *Service) reconcileChange(ctx context.Context, v VenueReceipt) error {
	if v.Ref.Venue != "lighter" || v.Price <= 0 || v.Quantity <= 0 {
		return nil
	}
	st := s.store
	st.mu.RLock()
	if st.closed {
		st.mu.RUnlock()
		return ErrExecutionUncertain
	}
	var raw string
	var created int64
	err := st.readerDB().QueryRowContext(ctx, "SELECT attempt,created_at FROM trade_reservations WHERE id=? AND kind='amend'", amendmentKey(v.Ref)).Scan(&raw, &created)
	st.mu.RUnlock()
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var h amendmentHold
	if err = json.Unmarshal([]byte(raw), &h); err != nil {
		return err
	}
	if h.Ref != v.Ref || h.Price != v.Price || h.Quantity != v.Quantity || h.Side != "" && h.Side != v.Side || v.At > 0 && v.At < created {
		return nil
	}
	if v.ReduceOnly != nil && !h.External && *v.ReduceOnly != h.ReduceOnly {
		return nil
	}
	if h.External {
		if v.Side != SideBuy && v.Side != SideSell {
			return nil
		}
		h.Side = v.Side
	}
	if !h.External {
		p, err := s.store.getPlan(ctx, h.PlanID)
		if err != nil || v.CreatedAt > 0 && v.CreatedAt < p.CreatedAt || p.ClientOrderID != "" && v.ClientID != "" && p.ClientOrderID != v.ClientID {
			return ErrExecutionUncertain
		}
	}
	return s.retainAndCommitChange(ctx, h, LiveExecReceipt{VenueOrderID: v.Ref.OrderID})
}

var ErrAmendmentPending = errors.New("order amendment awaiting confirmation")

// Keep the provider acknowledgement independently of the policy transaction.
// A restart may apply the saved result, never dispatch it again.
func (s *Service) retainAndCommitChange(ctx context.Context, h amendmentHold, r LiveExecReceipt) error {

	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE trade_reservations SET attempt=?,receipt=? WHERE id=? AND kind='amend' AND json_extract(attempt,'$.Attempt')=? AND (receipt='' OR receipt=?)`, string(data), string(raw), amendmentKey(h.Ref), h.Attempt, string(raw))
		if e != nil {
			return e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return errors.Join(ErrExecutionUncertain, e)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.commitChange(ctx, h, r)
}

func (s *Service) recoverChanges(ctx context.Context) error {
	rows, err := s.store.db.QueryContext(ctx, `SELECT id,attempt,receipt FROM trade_reservations WHERE kind='amend' AND receipt<>''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type saved struct {
		h amendmentHold
		r LiveExecReceipt
	}
	var pending []saved
	for rows.Next() {
		var id, a, r string
		if e := rows.Scan(&id, &a, &r); e != nil {
			return e
		}
		var x saved
		if json.Unmarshal([]byte(a), &x.h) != nil || json.Unmarshal([]byte(r), &x.r) != nil || x.h.Attempt == "" || amendmentKey(x.h.Ref) != id || x.r.Rejected || x.r.checkLeg(x.h.Ref, x.h.Quantity, nil) != nil {
			return ErrExecutionUncertain
		}
		pending = append(pending, x)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, x := range pending {
		if err := s.commitChange(ctx, x.h, x.r); err != nil && !errors.Is(err, ErrExecutionUncertain) {
			return err
		}
	}
	return nil
}

// ReconcileCancelledAmendment settles only an unfilled terminal pair from
// the same venue transition. Neither an old cancellation nor an ACK alone
// proves that the replacement stopped resting.
func (s *Service) ReconcileCancelledAmendment(ctx context.Context, a Amendment, next string, at int64) bool {
	ref := a.Ref.normalized()
	if !ref.valid() || ref.Venue != "hyperliquid" || next == "" || next == "0" || next == ref.OrderID {
		return false
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	var data, raw string
	var created int64
	if s.store.db.QueryRowContext(ctx, `SELECT attempt,receipt,created_at FROM trade_reservations WHERE id=? AND kind='amend' AND receipt<>''`, amendmentKey(ref)).Scan(&data, &raw, &created) != nil || at < created || at-created > 30 {
		return false
	}
	var h amendmentHold
	var r LiveExecReceipt
	if json.Unmarshal([]byte(data), &h) != nil || h.Attempt == "" || h.External || h.Ref != ref || h.Price != a.Price || h.Quantity != a.Quantity || h.Side != a.Side || h.ReduceOnly != a.ReduceOnly ||
		json.Unmarshal([]byte(raw), &r) != nil || r.checkLeg(ref, h.Quantity, nil) != nil || r.Rejected || r.Immediate || r.PartialQty != 0 || r.VenueOrderID != ref.OrderID {
		return false
	}
	p, err := s.store.getPlan(ctx, h.PlanID)
	if err != nil || p.VenueOrderRef(p.VenueOrderID).normalized() != ref || p.Status != StatusCancelled || p.Strategy != StrategyLimit || p.FilledQty != 0 || p.Side != a.Side || p.ReduceOnly != a.ReduceOnly || at < p.CreatedAt {
		return false
	}
	for _, id := range p.VenueOrderIDs {
		if id == next {
			return false
		}
	}
	r.VenueOrderID = next
	return s.saveChange(ctx, p, h, r, at) == nil
}
