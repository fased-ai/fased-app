// Package tradeexec routes verified accounts and owns venue execution.
// Trade persists economic effects. Custody owns signing keys.
package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

// Order is a single dispatch, never a transferable authorization.
type Order struct {
	Request trade.OrderRequest
	Binding tradeaccounts.Binding
	Price   float64
}
type Adapter func(context.Context, Order) (trade.LiveExecReceipt, error)
type Router struct {
	Accounts                     tradeaccounts.Service
	Guard                        func(context.Context) error
	CheckRisk                    func(context.Context, tradeaccounts.VenueAccountPublic, trade.OrderRequest, float64) error
	Hyperliquid, Lighter, Solana Adapter
}

func (r Router) Execute(ctx context.Context, req trade.OrderRequest, ref float64) (trade.LiveExecReceipt, error) {
	var zero trade.LiveExecReceipt
	if req.ExecutionMode != trade.ExecutionModeLive {
		return zero, errors.New("live route requires a live account")
	}
	if r.Guard == nil {
		return zero, errors.New("execution guard unavailable")
	}
	if err := r.Guard(ctx); err != nil {
		return zero, err
	}
	req.Venue = strings.ToLower(strings.TrimSpace(req.Venue))
	binding, err := r.Accounts.Bind(ctx, req)
	if err != nil {
		return zero, err
	}
	req.ExpectedNetwork = binding.Network()
	var send Adapter
	switch req.Venue {
	case marketdata.VenueHyperliquid:
		send = r.Hyperliquid
	case marketdata.VenueLighter:
		send = r.Lighter
	case marketdata.VenueSolana, "onchain":
		send = r.Solana
	}
	if send == nil {
		return zero, errors.New("live execution adapter unavailable")
	}
	price := req.EntryPrice
	if price <= 0 || (req.Strategy == trade.StrategyMarket && ref > 0) {
		price = ref
	}
	if binding.Account.ID != "" {
		if r.CheckRisk == nil {
			return zero, errors.New("execution risk check unavailable")
		}
		if err := r.CheckRisk(ctx, binding.Account, req, req.Quantity*trade.ExecutionRiskPrice(req, price)); err != nil {
			return zero, fmt.Errorf("%w: %v", trade.ErrRiskRejected, err)
		}
	}
	if err := r.Guard(ctx); err != nil {
		return zero, err
	}
	if err := r.Accounts.Recheck(ctx, req, binding); err != nil {
		return zero, err
	}
	return send(ctx, Order{Request: req, Binding: binding, Price: price})
}
