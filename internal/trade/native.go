package trade

import (
	"context"
	"errors"
	"strings"
	"time"
)

// NativeOrder is a risk projection of an already reviewed provider intent.
// It contains neither a signing request nor authorization to edit the order.
type NativeOrder struct {
	Request      OrderRequest
	ClientID     string
	AccountIndex int64
	RiskPrice    float64
}

func (s *Service) reserveNative(ctx context.Context, scope AccountScope, orders []NativeOrder) ([]reservation, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	batch := make([]reservation, 0, len(orders))
	clients := make(map[string]bool, len(orders))
	var total float64
	for _, n := range orders {
		q := n.Request
		if id := strings.TrimSpace(n.ClientID); id != "" {
			if clients[id] || id != n.ClientID {
				return nil, ErrRiskRejected
			}
			clients[id] = true
		} else if n.ClientID != "" {
			return nil, ErrRiskRejected
		}
		amount := q.Quantity * n.RiskPrice
		validScope := (q.Venue == "hyperliquid" && n.AccountIndex == 0) || (q.Venue == "lighter" && n.AccountIndex > 0 && q.VaultAddress == "" && n.ClientID != "" && n.ClientID != "0")
		if !validScope || !strings.HasPrefix(q.AccountID, "venue:") || len(q.AccountID) <= len("venue:") || strings.TrimSpace(q.Symbol) == "" ||
			(scope.Network != "mainnet" && scope.Network != "testnet") {
			return nil, ErrRiskRejected
		}
		if !isFinitePositive(amount) || !isFinitePositive(q.EntryPrice) || !isFinitePositive(q.Quantity) || n.RiskPrice < q.EntryPrice ||
			(q.Side != SideBuy && q.Side != SideSell) ||
			q.AccountID != orders[0].Request.AccountID || q.Venue != orders[0].Request.Venue || q.ExpectedNetwork != scope.Network {
			return nil, ErrRiskRejected
		}
		q.Mode = ModeManual
		q.ExecutionMode = ExecutionModeLive
		q.Strategy = StrategyLimit
		q.Source = "native"
		q.StoryID, q.ClusterKey = "", ""
		pre := submitOrderPreflight{req: q, scope: scope, markPrice: q.EntryPrice, refPrice: q.EntryPrice, riskPrice: n.RiskPrice, notional: amount, batchSlots: len(batch), batchUSD: total}
		p, _, _, live, err := s.prepareSubmitOrderLocked(ctx, pre)
		if err != nil {
			return nil, err
		}
		// A drawdown scale requires a fresh review and a new signed intent.
		if !live || p.Quantity != q.Quantity {
			return nil, ErrRiskRejected
		}
		p.VenueAccountIndex = n.AccountIndex
		p.ClientOrderID = n.ClientID
		p.ReservedPrice = n.RiskPrice
		total, err = riskSumUSD(total, amount)
		if err != nil {
			return nil, err
		}
		if err := s.checkAccountUsage(ctx, p, scope, total); err != nil {
			return nil, err
		}
		kind := "plan"
		if p.ReduceOnly {
			kind = "reduce"
		}
		batch = append(batch, reservation{p, amount, kind})
	}
	if err := s.store.reserveAll(ctx, batch); err != nil {
		return nil, err
	}
	s.liveInFlight.Add(1)
	return batch, nil
}

// ExecuteNativeOrders surrounds exactly one provider dispatch. Independent
// successes in a mixed response still settle. Missing responses stay held.
func (s *Service) ExecuteNativeOrders(ctx context.Context, scope AccountScope, orders []NativeOrder, send func(context.Context) ([]LiveExecReceipt, error)) error {
	if len(orders) == 0 || send == nil {
		return ErrRiskRejected
	}
	batch, err := s.reserveNative(ctx, scope, orders)
	if err != nil {
		return err
	}
	defer s.liveInFlight.Add(-1)
	receipts, err := send(ctx)
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	seen, err := batchResults(len(batch), receipts, err)
	if err != nil {
		if !errors.Is(err, ErrExecutionUncertain) {
			for _, h := range batch {
				err = errors.Join(err, s.store.release(commit, h.plan.ID))
			}
		}
		return err
	}
	var result error
	for i, r := range receipts {
		p := batch[i].plan
		if e := r.checkLeg(p.VenueOrderRef(""), p.Quantity, seen); e != nil {
			result = errors.Join(result, e)
			continue
		}
		if r.Rejected {
			result = errors.Join(result, s.store.release(commit, p.ID))
			continue
		}
		p.UpdatedAt = s.now().Unix()
		pre := submitOrderPreflight{req: OrderRequest{Strategy: p.Strategy, Quantity: p.Quantity, Side: p.Side}, refPrice: p.EntryPrice, markPrice: p.EntryPrice}
		applyLiveSubmitReceipt(&p, pre, r)
		if _, e := s.commitSubmittedOrder(commit, p); e != nil {
			result = errors.Join(result, e)
		}
	}
	return result
}
