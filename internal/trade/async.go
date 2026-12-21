package trade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"
)

// VenueReceipt is a cumulative provider observation, never an incremental
// trade delta. History, snapshots and stream updates may overlap.
type VenueReceipt struct {
	Price                  float64
	Ref                    VenueOrderRef
	ClientID, Side, Status string
	Quantity, Filled       float64
	At                     int64
	CreatedAt              int64
	ReduceOnly             *bool
	newBinding             bool
	heldLeg                string
}

func (p *OrderPlan) beginPending(r LiveExecReceipt, qty float64, side string, exit bool) {
	p.PendingQty, p.PendingSide, p.PendingExit = qty, side, exit
	p.PendingFilled = r.PartialQty
	if p.Venue == "lighter" && r.TxSignature != "" {
		p.ClientOrderID = r.VenueOrderID
	}
}

func (s *Service) receiptPlan(ctx context.Context, v *VenueReceipt) (OrderPlan, bool, error) {
	ref := v.Ref
	p, err := s.store.venuePlan(ctx, ref, true)
	if err != nil && !errors.Is(err, ErrPlanNotFound) {
		return OrderPlan{}, false, err
	}
	if v.ClientID != "" && ref.Venue == "lighter" && v.ClientID != ref.OrderID {
		client := ref
		client.OrderID = v.ClientID
		c, e := s.store.venuePlan(ctx, client, true)
		if e == nil && c.ClientOrderID == v.ClientID && c.VenueOrderID == v.ClientID {
			if err == nil || v.Quantity <= 0 || v.Side == "" {
				return OrderPlan{}, false, ErrExecutionUncertain
			}
			if c.Status == StatusKilled {
				if !c.stopPending(v.ClientID) || v.Status == StatusActive {
					return OrderPlan{}, false, ErrExecutionUncertain
				}
				c.StopLegs[v.ClientID] = "replaced"
				c.StopLegs[ref.OrderID] = "pending"
			}
			v.newBinding = true
			c.replaceOrderID(v.ClientID, ref.OrderID)
			return c, false, nil
		}
		if e != nil && !errors.Is(e, ErrPlanNotFound) {
			return OrderPlan{}, false, e
		}
	}
	if err == nil {
		if p.ClientOrderID != "" && p.VenueOrderID == ref.OrderID && ((v.ClientID != "" && p.ClientOrderID != v.ClientID) || (ref.Venue == "lighter" && p.ClientOrderID == ref.OrderID && v.ClientID == "")) {
			return OrderPlan{}, false, ErrExecutionUncertain
		}
		return p, false, nil
	}
	// Without the original client identifier, a wallet, symbol and price
	// cannot prove which submission succeeded. Never guess or resubmit.
	if v.ClientID == "" || v.Side == "" || v.Quantity <= 0 || !ref.valid() || s.liveInFlight.Load() != 0 {
		return OrderPlan{}, false, err
	}
	var found OrderPlan
	err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT id,attempt FROM trade_reservations WHERE account=? AND network=? AND kind IN ('plan','reduce','leg') AND receipt='' AND attempt<>''`, ref.AccountID, ref.Network)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id, raw string
			var a OrderPlan
			if e := rows.Scan(&id, &raw); e != nil {
				return e
			}
			if e := json.Unmarshal([]byte(raw), &a); e != nil {
				return e
			}
			if (a.ID != id && "leg:"+a.ID != id) || a.ClientOrderID != v.ClientID || a.VenueOrderRef(ref.OrderID).normalized() != ref {
				continue
			}
			if found.ID != "" {
				return ErrExecutionUncertain
			}
			found = a
			if id != a.ID {
				v.heldLeg = id
			}
		}
		return rows.Err()
	})
	if err != nil || found.ID == "" {
		return OrderPlan{}, false, ErrExecutionUncertain
	}
	if v.heldLeg != "" {
		current, e := s.store.getPlan(ctx, found.ID)
		if e != nil || current.Status != StatusActive || current.UpdatedAt != found.UpdatedAt || current.VenueOrderID != found.VenueOrderID || current.FilledQty != found.FilledQty {
			return OrderPlan{}, false, ErrExecutionUncertain
		}
	} else {
		found.SubmittedAt = found.CreatedAt
	}
	found.ExchangeManaged = true
	recordVenueOrderID(&found, ref.OrderID)
	return found, true, nil
}

func (s *Service) ReconcileVenueReceipt(ctx context.Context, v VenueReceipt) int {
	if s == nil || (v.Status != StatusActive && v.Status != StatusFilled && v.Status != StatusCancelled) ||
		!isFiniteNonNeg(v.Price) || !isFiniteNonNeg(v.Quantity) || !isFiniteNonNeg(v.Filled) ||
		v.Quantity > 0 && v.Filled > v.Quantity+1e-9 {
		return 0
	}
	v.Ref = v.Ref.normalized()
	s.opMu.Lock()
	if err := s.reconcileChange(ctx, v); err != nil {
		s.opMu.Unlock()
		return 0
	}
	p, held, err := s.receiptPlan(ctx, &v)
	if err != nil {
		s.opMu.Unlock()
		return 0
	}
	if v.CreatedAt > 0 && v.CreatedAt < p.CreatedAt || v.ReduceOnly != nil && p.VenueOrderID == v.Ref.OrderID && p.StopOrderID != v.Ref.OrderID && len(p.TakeProfitLegs) == 0 && *v.ReduceOnly != (p.ReduceOnly || p.PendingExit) {
		s.opMu.Unlock()
		return 0
	}
	now := s.now().Unix()
	v.newBinding = held || v.newBinding
	move, changed := p.applyObservation(v, now)
	if !changed {
		s.opMu.Unlock()
		return 0
	}
	p.UpdatedAt = now
	if held && p.Status == StatusActive {
		if halted, ks, e := s.isKillHalted(ctx); e != nil {
			s.opMu.Unlock()
			return 0
		} else if halted {
			p.prepareStop(ks)
		}
	}
	if v.heldLeg != "" {
		a := legAttempt{id: v.heldLeg}
		err = a.save(ctx, s.store, p)
	} else if held {
		err = s.store.commitReceipt(ctx, p)
	} else {
		err = s.store.savePlan(ctx, p)
	}
	s.opMu.Unlock()
	if err != nil {
		return 0
	}
	if held && v.heldLeg == "" {
		s.store.notifyMutated()
	}
	if v.newBinding {
		_, _ = s.replayBoundFills(ctx, v.Ref)
	}
	if move && s.cfg.LiveModifier != nil {
		s.moveBreakevenStop(ctx, p)
	}
	return 1
}

func (p *OrderPlan) applyObservation(v VenueReceipt, now int64) (bool, bool) {
	if v.At > 0 && v.At < p.CreatedAt {
		return false, false
	}
	id := v.Ref.OrderID
	terminal := v.Status != StatusActive
	if p.Status == StatusKilled {
		if !terminal || !p.stopPending(id) {
			return false, false
		}
		p.StopLegs[id] = v.Status
		return false, true
	}
	child := p.StopOrderID == id
	for _, leg := range p.TakeProfitLegs {
		child = child || leg.VenueOrderID == id
	}
	if child {
		if !terminal {
			return false, false
		}
		return applyTerminalLeg(p, id, v.Status)
	}
	qty, side := p.PendingQty, p.PendingSide
	if qty <= 0 {
		qty = p.Quantity
		switch p.Strategy {
		case StrategyIceberg:
			qty = p.ActiveClipQty
		case StrategyTWAP, StrategyDCA:
			if p.Slices <= 0 || !p.ExchangeManaged {
				return false, false
			}
			qty = p.Quantity / float64(p.Slices)
		}
	}
	if side == "" {
		side = p.Side
	}
	if !isFinitePositive(qty) && v.Quantity != 0 || v.Side != "" && v.Side != side || v.Quantity != 0 && math.Abs(v.Quantity-qty) > 1e-9 || v.Filled > qty+1e-9 {
		return false, false
	}
	if v.Status == StatusActive && v.Filled > 0 && v.Filled >= qty {
		return false, false
	}
	if v.Status == StatusFilled {
		if v.Filled > 0 && math.Abs(v.Filled-qty) > 1e-9 {
			return false, false
		}
		v.Filled = qty
	}
	if v.Filled < p.PendingFilled {
		if v.Status != StatusCancelled {
			return false, false
		}
		v.Filled = p.PendingFilled
	}
	delta := v.Filled - p.PendingFilled
	if delta > 0 {
		if p.PendingExit {
			p.FilledQty = math.Max(0, p.FilledQty-delta)
		} else {
			p.FilledQty = math.Min(p.Quantity, p.FilledQty+delta)
		}
		p.PendingFilled = v.Filled
		at := v.At
		if at == 0 {
			at = now
		}
		day := time.Unix(at, 0).UTC().Truncate(24 * time.Hour).Unix()
		if day > p.ReceiptDay {
			p.ReceiptDay = day
			p.ReceiptVolume = 0
		}
		if day == p.ReceiptDay {
			p.ReceiptVolume += delta * p.EntryPrice
		}
	}
	if !terminal {
		return false, delta > 0 || v.newBinding
	}
	if v.Status == StatusCancelled {
		p.Status = StatusCancelled
		return false, true
	}
	p.LastError = ""
	switch p.Strategy {
	case StrategyDCA, StrategyTWAP:
		p.SlicesFilled++
		if p.SlicesFilled >= p.Slices {
			p.Status = StatusCompleted
		}
	case StrategyIceberg:
		p.ClipsFilled++
		p.ActiveClipQty = math.Min(p.ClipSize, math.Max(0, p.Quantity-p.FilledQty))
		if p.ActiveClipQty <= 1e-9 {
			p.Status = StatusCompleted
		}
	case StrategyGrid:
		idx := p.PendingGrid - 1
		if idx < 0 || idx >= len(p.GridLevelFilled) || len(p.GridLevelSides) != len(p.GridLevelFilled) {
			return false, false
		}
		p.GridLevelFilled[idx] = true
		p.GridFills++
		next, other := idx+1, SideSell
		if side == SideSell {
			next, other = idx-1, SideBuy
		}
		if next >= 0 && next < len(p.GridLevelSides) {
			p.GridLevelSides[next] = other
			p.GridLevelFilled[next] = false
		}
		if p.GridFills >= p.GridLevels {
			p.Status = StatusCompleted
		}
	default:
		if p.PendingExit {
			p.Status = StatusTriggered
			return false, true
		}
		move, changed := applyTerminalLeg(p, id, v.Status)
		if !changed && delta > 0 {
			p.VenueOrderID = ""
			return false, true
		}
		return move, changed
	}
	p.settleLeg(id, side, qty)
	p.ExchangeManaged = false
	p.VenueOrderID, p.ClientOrderID, p.PendingSide = "", "", ""
	p.PendingQty, p.PendingFilled, p.PendingExit, p.PendingGrid = 0, 0, false, 0
	p.LastEvaluatedAt = now
	return false, true
}
