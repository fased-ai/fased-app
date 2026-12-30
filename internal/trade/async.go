package trade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"slices"
	"strings"
	"time"
)

// LiveExecReceipt is adapter evidence. Acknowledgement alone does not prove a fill.
type LiveExecReceipt struct {
	Swap              *SwapBounds
	Rejected          bool // explicit refusal of one leg in a native batch
	ExecutionNetwork  string
	VaultAddress      string
	VenueAccountIndex int64

	VenueOrderID    string
	ExtraOrderIDs   []string
	StopOrderID     string
	TPOrderIDs      []string
	TxSignature     string
	PartialQty      float64 `json:",omitempty"`
	FilledPrice     float64
	Immediate       bool
	ExchangeManaged bool
	ExecTransport   string
	ExecLatencyMs   int64
}

func (r LiveExecReceipt) hasEffect() bool {
	return r.VenueOrderID != "" || r.TxSignature != "" || r.PartialQty != 0 || r.Immediate || r.FilledPrice != 0 || r.StopOrderID != "" || len(r.TPOrderIDs)+len(r.ExtraOrderIDs) > 0 || r.Swap != nil || r.ExchangeManaged
}

func interruptedDispatch(err error) bool {
	var timeout net.Error
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &timeout)
}

// Native orders and modifications share positional replies. Only an unambiguous
// refusal can release a hold. Do not let one bad leg settle its siblings.
func batchResults(count int, replies []LiveExecReceipt, err error) (map[string]int, error) {
	if err != nil {
		if interruptedDispatch(err) {
			return nil, errors.Join(ErrExecutionUncertain, err)
		}
		for _, r := range replies {
			if r.hasEffect() {
				return nil, errors.Join(ErrExecutionUncertain, err)
			}
		}
		return nil, err
	}
	if len(replies) != count {
		return nil, ErrExecutionUncertain
	}
	seen := make(map[string]int, count)
	for _, r := range replies {
		seen[strings.TrimSpace(r.VenueOrderID)]++
	}
	return seen, nil
}

func (r *LiveExecReceipt) checkLeg(ref VenueOrderRef, quantity float64, seen map[string]int) error {
	if r.ExecutionNetwork != "" && r.ExecutionNetwork != ref.Network || r.VenueAccountIndex != 0 && r.VenueAccountIndex != ref.AccountIndex || r.VaultAddress != "" && !strings.EqualFold(ref.VaultAddress, r.VaultAddress) {
		return ErrExecutionUncertain
	}
	if r.Rejected {
		if r.hasEffect() {
			return ErrExecutionUncertain
		}
		return nil
	}
	if r.VenueOrderID == "" || seen != nil && seen[strings.TrimSpace(r.VenueOrderID)] != 1 {
		return ErrExecutionUncertain
	}
	if r.ExecutionNetwork == "" {
		r.ExecutionNetwork, r.VenueAccountIndex, r.VaultAddress = ref.Network, ref.AccountIndex, ref.VaultAddress
	}
	if r.VenueAccountIndex != ref.AccountIndex {
		return ErrExecutionUncertain
	}
	return validateReceipt(OrderPlan{Quantity: quantity, ExecutionNetwork: ref.Network, VaultAddress: ref.VaultAddress}, *r)
}

func validateReceipt(p OrderPlan, r LiveExecReceipt) error {
	id := strings.TrimSpace(r.VenueOrderID)
	if id != r.VenueOrderID || strings.TrimSpace(r.TxSignature) != r.TxSignature || (id == "" && r.TxSignature == "") || id == "0" || r.Rejected ||
		(r.ExecutionNetwork != "" && p.ExecutionNetwork != "" && r.ExecutionNetwork != p.ExecutionNetwork) ||
		(p.VaultAddress != "" && !strings.EqualFold(p.VaultAddress, r.VaultAddress)) ||
		(r.PartialQty != 0 && (!isFinitePositive(r.PartialQty) || r.PartialQty > p.Quantity || r.Immediate)) || (r.FilledPrice != 0 && !isFinitePositive(r.FilledPrice)) {
		return fmt.Errorf("%w: invalid execution receipt", ErrExecutionUncertain)
	}
	return nil
}

func bindExecution(plan *OrderPlan, receipt LiveExecReceipt) {
	if receipt.ExecutionNetwork != "" {
		plan.ExecutionNetwork = receipt.ExecutionNetwork
		plan.VaultAddress = receipt.VaultAddress
		plan.VenueAccountIndex = receipt.VenueAccountIndex
	}
}

// Single orders retain the provider order ID after an immediate response.
// Use individual executions as their one event source when available.
func (p OrderPlan) tracksIndividualFills() bool {
	if !p.VenueOrderRef(p.VenueOrderID).normalized().valid() {
		return false
	}
	switch p.Strategy {
	case StrategyMarket, StrategyLimit, StrategyChaseLimit:
		return true
	}
	return false
}

func applyLiveSubmitReceipt(plan *OrderPlan, pre submitOrderPreflight, receipt LiveExecReceipt) {
	req := pre.req
	plan.SubmittedAt = plan.UpdatedAt
	refPrice := pre.refPrice
	bindExecution(plan, receipt)
	recordVenueOrderID(plan, receipt.VenueOrderID)
	for _, extraID := range receipt.ExtraOrderIDs {
		rememberOrderID(plan, strings.TrimSpace(extraID))
	}
	if strings.TrimSpace(receipt.StopOrderID) != "" {
		plan.StopOrderID = strings.TrimSpace(receipt.StopOrderID)
		rememberOrderID(plan, plan.StopOrderID)
	}
	if len(receipt.TPOrderIDs) == 1 && len(plan.TakeProfitLegs) == 0 && plan.TargetPrice > 0 {
		plan.TakeProfitLegs = []TakeProfitLeg{{Price: plan.TargetPrice, SizePct: 100}}
	}
	for i, tpOID := range receipt.TPOrderIDs {
		if i < len(plan.TakeProfitLegs) && strings.TrimSpace(tpOID) != "" {
			plan.TakeProfitLegs[i].VenueOrderID = strings.TrimSpace(tpOID)
			rememberOrderID(plan, plan.TakeProfitLegs[i].VenueOrderID)
		}
	}
	if strings.TrimSpace(receipt.ExecTransport) != "" {
		plan.ExecTransport = strings.TrimSpace(receipt.ExecTransport)
		plan.ExecLatencyMs = receipt.ExecLatencyMs
	}
	plan.TxSignature = receipt.TxSignature
	plan.Swap = receipt.Swap
	qty := plan.Quantity
	switch plan.Strategy {
	case StrategyTWAP, StrategyDCA:
		qty /= float64(plan.Slices)
	case StrategyIceberg:
		qty = plan.ActiveClipQty
	}
	switch {
	case !receipt.Immediate:
		plan.beginPending(receipt, qty, plan.Side, false)
	case plan.tracksIndividualFills():
		plan.PendingQty, plan.PendingFilled, plan.PendingSide = qty, qty, plan.Side
	default:
		plan.settleLeg(receipt.VenueOrderID, plan.Side, qty)
	}
	if receipt.FilledPrice > 0 {
		refPrice = receipt.FilledPrice
	}
	if receipt.PartialQty > 0 {
		plan.FilledQty = receipt.PartialQty
		plan.AvgFillPrice = refPrice
		plan.Status = StatusActive
		plan.ExchangeManaged = true
		return
	}
	if !receipt.Immediate && req.Strategy != StrategyLimit && req.Strategy != StrategyIceberg && req.Strategy != StrategyChaseLimit {
		plan.Status = StatusActive
		plan.EntryPrice = refPrice
		plan.ExchangeManaged = true
		return
	}
	nowSec := plan.UpdatedAt
	hasLiveBreakevenWatch := plan.BreakevenOnTP1 && plan.StopOrderID != "" && len(plan.TakeProfitLegs) > 0 && plan.TakeProfitLegs[0].VenueOrderID != ""
	switch req.Strategy {
	case StrategyMarket:
		plan.EntryPrice = refPrice
		plan.FilledQty = req.Quantity
		plan.AvgFillPrice = refPrice
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
		if hasLiveBreakevenWatch {
			plan.ExchangeManaged = true
			plan.Status = StatusActive
		} else {
			plan.Status = StatusFilled
		}
	case StrategyLimit:
		plan.EntryPrice = refPrice
		if receipt.Immediate {
			plan.FilledQty = req.Quantity
			plan.AvgFillPrice = refPrice
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
			if hasLiveBreakevenWatch {
				plan.ExchangeManaged = true
				plan.Status = StatusActive
			} else {
				plan.Status = StatusFilled
			}
		} else {
			plan.Status = StatusActive
		}
	case StrategyChaseLimit:
		if receipt.Immediate {
			plan.Status = StatusFilled
			plan.FilledQty = req.Quantity
			plan.AvgFillPrice = refPrice
			plan.EntryPrice = refPrice
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
		} else {
			plan.Status = StatusActive
			plan.LastEvaluatedAt = nowSec
		}
	case StrategyIceberg:
		clipQty := plan.ActiveClipQty
		if clipQty <= 0 {
			clipQty = math.Min(req.ClipSize, req.Quantity)
		}
		if receipt.Immediate {
			plan.ClipsFilled = 1
			plan.FilledQty = clipQty
			plan.AvgFillPrice = refPrice
			plan.VenueOrderID = ""
			rem := math.Max(0, req.Quantity-plan.FilledQty)
			plan.ActiveClipQty = math.Min(req.ClipSize, rem)
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, clipQty, refPrice, pre.markPrice)
			if rem <= 1e-9 {
				plan.Status = StatusCompleted
			} else {
				plan.Status = StatusActive
			}
		} else {
			plan.ActiveClipQty = clipQty
			plan.Status = StatusActive
		}
	case StrategyBracket:
		plan.EntryPrice = refPrice
		if receipt.ExchangeManaged {
			// Native exchange TP/SL batch (e.g. Hyperliquid normalTpsl) manages exit legs on L1;
			// mark ExchangeManaged so local EvaluateActive never fires a duplicate close order.
			plan.ExchangeManaged = true
			if receipt.Immediate {
				plan.FilledQty = req.Quantity
				plan.AvgFillPrice = refPrice
				plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
				if hasLiveBreakevenWatch {
					plan.Status = StatusActive
				} else {
					plan.Status = StatusFilled
				}
			} else {
				plan.Status = StatusActive
			}
		} else {
			plan.FilledQty = req.Quantity
			plan.AvgFillPrice = refPrice
			plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
			plan.Status = StatusActive
		}
	case StrategyTrailingATR:
		plan.EntryPrice = refPrice
		plan.FilledQty = req.Quantity
		plan.AvgFillPrice = refPrice
		offset := pre.atr * req.ATRMultiplier
		if req.Side == SideBuy {
			plan.TrailingStopPrice = math.Max(refPrice*0.1, refPrice-offset)
		} else {
			plan.TrailingStopPrice = refPrice + offset
		}
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, req.Quantity, refPrice, pre.markPrice)
		plan.Status = StatusActive
	case StrategyDCA, StrategyTWAP:
		sliceQty := req.Quantity / float64(req.Slices)
		plan.EntryPrice = refPrice
		plan.SlicesFilled = 1
		plan.FilledQty = sliceQty
		plan.AvgFillPrice = refPrice
		plan.LastEvaluatedAt = nowSec
		plan.UnrealizedPnLUSD = calcUnrealizedPnL(req.Side, sliceQty, refPrice, pre.markPrice)
		if req.Slices <= 1 {
			plan.Status = StatusCompleted
		} else {
			plan.Status = StatusActive
		}
	}
}

func (s *Service) commitSubmittedOrder(ctx context.Context, plan OrderPlan) (OrderPlan, error) {
	s.opMu.Lock()
	var targets []string
	if halted, ks, e := s.isKillHalted(ctx); e != nil {
		s.opMu.Unlock()
		return OrderPlan{}, e
	} else if halted && (plan.Status == StatusActive || plan.Status == StatusFilled) {
		targets = plan.prepareStop(ks)
	}
	err := s.store.commitReceipt(ctx, plan)
	s.opMu.Unlock()
	if err != nil {
		return OrderPlan{}, errors.Join(ErrExecutionUncertain, err)
	}
	s.store.notifyMutated()

	if len(targets) > 0 {
		if err := s.cancelStopped(ctx, stopWork{plan.ID, targets}); err != nil {
			return plan, err
		}
		cur, e := s.store.getPlan(ctx, plan.ID)
		if e != nil {
			return plan, e
		}
		for _, oid := range targets {
			if cur.stopPending(oid) {
				return cur, errors.New("mid-flight cancellation unresolved")
			}
		}
		return cur, nil
	}
	if (plan.Status == StatusActive || plan.Status == StatusFilled && plan.tracksIndividualFills()) && plan.VenueOrderID != "" {
		if changed, e := s.replayBoundFills(ctx, plan.VenueOrderRef(plan.VenueOrderID)); e != nil {
			return plan, errors.Join(ErrExecutionUncertain, e)
		} else if changed {
			return s.store.getPlan(ctx, plan.ID)
		}
	}
	return plan, nil
}

// VenueReceipt is a cumulative provider observation, never an incremental
// trade delta. History, snapshots and stream updates may overlap.
type VenueReceipt struct {
	ExitKind               string
	TriggerPrice           float64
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

// Recover the signed leg identity after the entry has already filled.
// History identifies the order. Only an actual fill can settle it.
func (s *Service) linkExit(ctx context.Context, v VenueReceipt) bool {
	ref, id := v.Ref, v.Ref.OrderID
	if ref.Venue == "lighter" {
		id = v.ClientID
	}
	if !ref.valid() || id == "" || id == "0" || v.ReduceOnly == nil || !*v.ReduceOnly || !isFinitePositive(v.TriggerPrice) {
		return false
	}
	p, err := s.store.uniqueVenuePlan(ctx, ref, func(OrderPlan) int { return 1 }, `SELECT payload_json FROM trade_plans WHERE venue=? AND status=? AND EXISTS(SELECT 1 FROM json_each(payload_json,'$.venueOrderIds') WHERE value=?)`, ref.Venue, StatusFilled, id)
	if err != nil || p.VenueOrderID == id || p.ClientOrderID == id || p.FilledQty != v.Quantity || v.Side != oppositeSide(p.Side) || v.CreatedAt < p.CreatedAt-lighterClockSkew || p.ReplacedOrderIDs[id] != "" {
		return false
	}
	if v.ExitKind == "tp" && v.TriggerPrice == p.TargetPrice && len(p.TakeProfitLegs) == 0 && id != p.StopOrderID && isSingleLegVenueStrategy(p.Strategy) {
		p.TakeProfitLegs = []TakeProfitLeg{{Price: p.TargetPrice, SizePct: 100, VenueOrderID: id}}
	} else if id == ref.OrderID || !(v.ExitKind == "sl" && id == p.StopOrderID && p.StopPrice == v.TriggerPrice || v.ExitKind == "tp" && len(p.TakeProfitLegs) == 1 && p.TakeProfitLegs[0].VenueOrderID == id && p.TakeProfitLegs[0].Price == v.TriggerPrice) {
		return false
	}
	if ref.OrderID != id {
		if slices.Contains(p.VenueOrderIDs, ref.OrderID) {
			return false
		}
		p.replaceOrderID(id, ref.OrderID)
	}
	return s.store.savePlan(ctx, p) == nil
}

func (s *Service) ReconcileVenueReceipt(ctx context.Context, v VenueReceipt) int {
	if s == nil || (v.Status != StatusActive && v.Status != StatusFilled && v.Status != StatusCancelled) ||
		!isFiniteNonNeg(v.Price) || !isFiniteNonNeg(v.Quantity) || !isFiniteNonNeg(v.Filled) ||
		v.Quantity > 0 && v.Filled > v.Quantity+1e-9 {
		return 0
	}
	v.Ref = v.Ref.normalized()
	s.opMu.Lock()
	if v.ExitKind != "" && s.linkExit(ctx, v) {
		s.opMu.Unlock()
		_, _ = s.replayBoundFills(ctx, v.Ref)
		return 1
	}
	if err := s.reconcileChange(ctx, v); err != nil {
		s.opMu.Unlock()
		return 0
	}
	p, held, err := s.receiptPlan(ctx, &v)
	if err != nil {
		s.opMu.Unlock()
		return 0
	}
	// A delayed venue block can predate local persistence. Require an
	// exact client binding and independent terminal evidence in that case.
	early := v.CreatedAt > 0 && v.CreatedAt < p.CreatedAt || v.At > 0 && v.At < p.CreatedAt
	if early && !s.confirmEarlyLighterReceipt(ctx, p, v) || v.ReduceOnly != nil && p.VenueOrderID == v.Ref.OrderID && p.StopOrderID != v.Ref.OrderID && len(p.TakeProfitLegs) == 0 && *v.ReduceOnly != (p.ReduceOnly || p.PendingExit) {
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
	if held && v.heldLeg == "" {
		err = s.store.commitReceipt(ctx, p)
	} else if v.newBinding {
		a := legAttempt{id: v.heldLeg, receipt: LiveExecReceipt{VenueOrderID: v.Ref.OrderID}}
		err = a.save(ctx, s.store, p)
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
	if v.At > 0 && v.At < p.CreatedAt && !v.newBinding {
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
	if p.protectiveLeg(id) {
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
	if p.Strategy == StrategyGrid && (v.Status == StatusFilled || v.Filled > p.PendingFilled) {
		idx := p.PendingGrid - 1
		if idx < 0 || idx >= len(p.GridLevelFilled) || len(p.GridLevelSides) != len(p.GridLevelFilled) || p.GridLevelFilled[idx] || p.GridLevelSides[idx] != side || (side != SideBuy && side != SideSell) {
			return false, false
		}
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
		p.advanceGrid(p.PendingGrid-1, side)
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
