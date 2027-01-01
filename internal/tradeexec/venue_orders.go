package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func (s *HyperliquidAdapter) ExecuteNativeHLOrder(ctx context.Context, p *HyperliquidAction) (r trade.LiveExecReceipt, err error) {
	o := NativeHyperliquid(p.AccountID, p.Policy.VaultAddress, p.OrderIntent)
	err = s.reserveNative(ctx, s.CheckHyperliquidAccountTradingGuard, p.AccountID, []trade.NativeOrder{o}, func(ctx context.Context) ([]trade.LiveExecReceipt, error) {
		var e error
		r, e = s.ExecutePreparedHLOrder(ctx, p)
		return []trade.LiveExecReceipt{r}, e
	})
	return
}

func (s *HyperliquidAdapter) ExecuteNativeHLBatchOrder(ctx context.Context, p *HyperliquidAction) (r hyperliquid.BatchOrderSubmissionResult, err error) {
	var orders []trade.NativeOrder
	for _, i := range p.BatchOrderIntent.Orders {
		orders = append(orders, NativeHyperliquid(p.AccountID, p.Policy.VaultAddress, i))
	}
	err = s.reserveNative(ctx, s.CheckHyperliquidAccountTradingGuard, p.AccountID, orders, func(ctx context.Context) ([]trade.LiveExecReceipt, error) {
		var e error
		r, e = s.ExecutePreparedHLBatchOrder(ctx, p)
		return NativeHyperliquidBatch(p.BatchOrderIntent, r), e
	})
	return
}

func (s *HyperliquidAdapter) ExecuteNativeHLTwapOrder(ctx context.Context, p *HyperliquidAction) (r hyperliquid.ExchangeSubmissionResult, err error) {
	i := p.TwapOrderIntent
	o := NativeHyperliquid(p.AccountID, p.Policy.VaultAddress, venuecrypto.HyperliquidOrderIntent{Network: i.Network, Asset: i.Asset, IsBuy: i.IsBuy, Size: i.Size, ReferenceMarkPrice: i.ReferenceMarkPrice, ReduceOnly: i.ReduceOnly, Leverage: i.Leverage})
	err = s.reserveNative(ctx, s.CheckHyperliquidAccountTradingGuard, p.AccountID, []trade.NativeOrder{o}, func(ctx context.Context) ([]trade.LiveExecReceipt, error) {
		var e error
		r, e = s.ExecutePreparedHLTwapOrder(ctx, p)
		if e != nil {
			return nil, e
		}
		if r.TwapID == 0 || r.State != "running" {
			return nil, trade.ErrExecutionUncertain
		}
		return []trade.LiveExecReceipt{{VenueOrderID: "twap:" + strconv.FormatUint(r.TwapID, 10)}}, nil
	})
	return
}

func (s *LighterAdapter) nativeLighter(ctx context.Context, p *LighterAction, send func(context.Context, []venuecrypto.LighterOrderIntent) ([]trade.LiveExecReceipt, error)) error {
	intents := p.BatchIntents
	if p.OrderIntent != nil {
		intents = []venuecrypto.LighterOrderIntent{*p.OrderIntent}
	}
	if p.GroupedIntent != nil {
		intents = NativeGroupedLegs(*p.GroupedIntent, p.GroupMarket)
	}
	rec, err := s.Accounts.Lookup(p.AccountID)
	if err != nil {
		return err
	}
	var orders []trade.NativeOrder
	for _, i := range intents {
		if i.ApiKeyIndex != rec.LighterApiKeyIndex || i.ClientOrderIndex <= 0 || i.Network != p.Network {
			return trade.ErrRiskRejected
		}
		orders = append(orders, NativeLighter(p.AccountID, i))
	}
	return s.reserveNative(ctx, s.CheckLighterAccountTradingGuard, p.AccountID, orders, func(ctx context.Context) ([]trade.LiveExecReceipt, error) { return send(ctx, intents) })
}

func (s *LighterAdapter) ExecuteNativeLighterOrder(ctx context.Context, p *LighterAction) (r trade.LiveExecReceipt, err error) {
	err = s.nativeLighter(ctx, p, func(ctx context.Context, intents []venuecrypto.LighterOrderIntent) ([]trade.LiveExecReceipt, error) {
		if len(intents) != 1 {
			return nil, trade.ErrRiskRejected
		}
		var e error
		r, e = s.ExecutePreparedLighterOrder(ctx, p)
		return []trade.LiveExecReceipt{r}, e
	})
	return
}

func (s *LighterAdapter) ExecuteNativeLighterBatch(ctx context.Context, p *LighterAction) (res map[string]any, err error) {
	err = s.nativeLighter(ctx, p, func(ctx context.Context, intents []venuecrypto.LighterOrderIntent) ([]trade.LiveExecReceipt, error) {
		var e error
		res, e = s.ExecutePreparedLighterBatch(ctx, p)
		if e != nil {
			return nil, e
		}
		hashes, _ := res["txHashes"].([]string)
		if p.GroupedIntent != nil || p.OrderIntent != nil {
			hash, _ := res["txHash"].(string)
			for range intents {
				hashes = append(hashes, hash)
			}
		}
		if len(hashes) != len(intents) {
			return nil, trade.ErrExecutionUncertain
		}
		out := make([]trade.LiveExecReceipt, len(intents))
		for k, i := range intents {
			receipt, err := LighterReceipt([]venuecrypto.LighterOrderIntent{i}, hashes[k], p.IsFixture)
			if err != nil {
				return nil, trade.ErrExecutionUncertain
			}
			out[k] = receipt
		}
		return out, nil
	})
	return
}

func (s *HyperliquidAdapter) amendHL(ctx context.Context, p *HyperliquidAction, intents []venuecrypto.HyperliquidModifyIntent, send func(context.Context) ([]hyperliquid.ExchangeSubmissionResult, error)) error {
	rec, err := s.CheckHyperliquidAccountTradingGuard(ctx, p.AccountID)
	if err != nil {
		return err
	}
	if p.Policy.Network != rec.Network {
		return trade.ErrRiskRejected
	}
	var changes []trade.Amendment
	for _, i := range intents {
		n := NativeHyperliquid(rec.ID, p.Policy.VaultAddress, i.Order)
		q := n.Request
		if q.ExpectedNetwork != rec.Network {
			return trade.ErrRiskRejected
		}
		if err := rec.ValidateOrder(q, q.Quantity*n.RiskPrice); err != nil {
			return err
		}
		changes = append(changes, trade.Amendment{Ref: trade.VenueOrderRef{Venue: q.Venue, AccountID: q.AccountID, Network: rec.Network, VaultAddress: q.VaultAddress, Symbol: q.Symbol, OrderID: strconv.FormatUint(i.OrderID, 10)}, Side: q.Side, Quantity: q.Quantity, Price: q.EntryPrice, RiskPrice: n.RiskPrice, ReduceOnly: q.ReduceOnly})
	}
	svc, err := s.TradeService()
	if err != nil {
		return err
	}
	return svc.ExecuteAmendments(ctx, accountScope(rec), changes, func(ctx context.Context) ([]trade.LiveExecReceipt, error) {
		statuses, err := send(ctx)
		if err != nil {
			return nil, err
		}
		if len(statuses) != len(intents) {
			return nil, trade.ErrExecutionUncertain
		}
		receipts := make([]trade.LiveExecReceipt, len(statuses))
		for i, r := range statuses {
			if r.State == "rejected" {
				receipts[i].Rejected = true
				continue
			}
			receipts[i], err = HyperliquidReceipt(r, intents[i].Order.Size, changes[i].Price, nil)
			if err != nil {
				return nil, trade.ErrExecutionUncertain
			}
		}
		return receipts, nil
	})
}

func accountScope(rec tradeaccounts.Record) trade.AccountScope {
	return trade.AccountScope{Network: rec.Network, MaxDailyVolumeUSD: rec.Policy.MaxDailyVolumeUSD, MaxDailyLossUSD: rec.Policy.MaxDailyLossUSD}
}

func (s *HyperliquidAdapter) ExecutePreparedHLModify(ctx context.Context, p *HyperliquidAction) (r hyperliquid.ExchangeSubmissionResult, err error) {
	err = s.amendHL(ctx, p, []venuecrypto.HyperliquidModifyIntent{p.ModifyIntent}, func(ctx context.Context) ([]hyperliquid.ExchangeSubmissionResult, error) {
		var e error
		r, e = s.DispatchPreparedHLModify(ctx, p)
		return []hyperliquid.ExchangeSubmissionResult{r}, e
	})
	return
}

func (s *HyperliquidAdapter) ExecutePreparedHLBatchModify(ctx context.Context, p *HyperliquidAction) (r hyperliquid.BatchOrderSubmissionResult, err error) {
	err = s.amendHL(ctx, p, p.BatchModifyIntent.Modifies, func(ctx context.Context) ([]hyperliquid.ExchangeSubmissionResult, error) {
		var e error
		r, e = s.DispatchPreparedHLBatchModify(ctx, p)
		return r.Statuses, e
	})
	return
}

func (s *LighterAdapter) ExecutePreparedLighterModify(ctx context.Context, p *LighterAction) (out map[string]any, err error) {
	if p == nil || p.ModifyIntent == nil {
		return nil, trade.ErrRiskRejected
	}
	i := p.ModifyIntent
	rec, err := s.CheckLighterAccountTradingGuard(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}
	m := p.ModifyMarket
	if i.Network != rec.Network || p.Network != rec.Network || rec.LighterAccountIndex != i.AccountIndex || rec.LighterApiKeyIndex != i.ApiKeyIndex || i.MarketIndex != m.MarketID || i.Asset != m.Symbol || i.OrderIndex <= 0 {
		return nil, trade.ErrRiskRejected
	}
	n := NativeLighter(rec.ID, venuecrypto.LighterOrderIntent{Network: i.Network, Asset: i.Asset, BaseAmount: i.BaseAmount, SizeDecimals: uint8(m.SizeDecimals), Price: i.Price, PriceDecimals: uint8(m.PriceDecimals), EstimatedMicroUSD: i.EstimatedMicroUSD})
	q := n.Request
	if err = rec.ValidateOrder(q, q.Quantity*n.RiskPrice); err != nil {
		return nil, err
	}
	change := trade.Amendment{Ref: trade.VenueOrderRef{AccountID: q.AccountID, Network: rec.Network, Venue: q.Venue, Symbol: q.Symbol, AccountIndex: i.AccountIndex, OrderID: strconv.FormatInt(i.OrderIndex, 10)}, Price: q.EntryPrice, Quantity: q.Quantity, RiskPrice: n.RiskPrice}
	svc, err := s.TradeService()
	if err != nil {
		return nil, err
	}
	err = svc.ExecuteAmendments(ctx, accountScope(rec), []trade.Amendment{change}, func(ctx context.Context) ([]trade.LiveExecReceipt, error) {
		var e error
		out, e = s.DispatchPreparedLighterModify(ctx, p)
		if e != nil {
			return nil, e
		}
		hash, _ := out["txHash"].(string)
		if hash == "" {
			return nil, trade.ErrExecutionUncertain
		}
		return []trade.LiveExecReceipt{{TxSignature: hash, VenueOrderID: change.Ref.OrderID}}, nil
	})
	return
}

func (s *VenueServices) GuardLiveOrder(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.Closing() || s.IsGlobalKillActive(ctx) {
		return ErrGlobalKillSwitchActive
	}
	return nil
}

func (s *VenueServices) CheckCancelFreeze(ctx context.Context) error {
	if s.ProviderFixture() {
		return errors.New("live cancellation unavailable on fixtures")
	}
	cs, err := s.CustodyBackend()
	if err != nil || cs == nil {
		return errors.New("signer unavailable for cancellation")
	}
	freeze, err := cs.GetGlobalFreeze(ctx)
	if err != nil || freeze.Active {
		return errors.New("signer freeze active or unverified")
	}
	return nil
}

// ReviewStrategy returns a signer review only for a strategy with an
// immediate leg. A scheduled strategy still needs risk and owner approval.
func (s *VenueServices) ReviewStrategy(ctx context.Context, account tradeaccounts.VenueAccountPublic, q trade.OrderRequest, r ManualOrder, prepare func(context.Context, ManualOrder) (OrderReview, error), book func() (float64, float64, bool)) (*OrderReview, error) {
	switch q.Strategy {
	case trade.StrategyMarket, trade.StrategyLimit, trade.StrategyStopMarket, trade.StrategyStopLimit,
		trade.StrategyTrailingATR, trade.StrategyDCA, trade.StrategyTWAP, trade.StrategyBracket,
		trade.StrategyChaseLimit, trade.StrategyIceberg:
		r.Terms, r.Batch = FirstLeg(q, book)
		if q.Strategy == trade.StrategyChaseLimit && !(r.Terms.Price > 0 && r.Terms.Price <= math.MaxFloat64) {
			return nil, errors.New("Chase Limit requires a current, valid order book")
		}
		review, err := prepare(ctx, r)
		return &review, err
	}
	price := q.EntryPrice
	if price <= 0 && q.GridUpper > 0 && q.GridLower > 0 {
		price = (q.GridLower + q.GridUpper) / 2
	}
	if err := s.CheckVenueRisk(ctx, account, q, q.Quantity*price); err != nil {
		return nil, fmt.Errorf("%w: %v", trade.ErrRiskRejected, err)
	}
	return nil, nil
}

func (s *VenueServices) CheckVenueRisk(ctx context.Context, rec tradeaccounts.VenueAccountPublic, req trade.OrderRequest, estUSD float64) error {
	if err := rec.ValidateOrder(req, estUSD); err != nil {
		return err
	}
	if req.ReduceOnly || (rec.Policy.MaxDailyVolumeUSD <= 0 && rec.Policy.MaxDailyLossUSD <= 0) {
		return nil
	}
	ts, err := s.TradeService()
	if err != nil {
		return err
	}
	volume, loss, err := ts.VenueUsage(ctx, "venue:"+rec.ID, rec.Network)
	if err != nil {
		return err
	}
	return rec.CheckDailyLimits(estUSD, volume, loss)
}

// Errors reach the stream consumer. The durable trade transaction, never the
// notification cache, decides whether this fill has already affected risk.
func (s *VenueServices) RecordExternalFillLossOnce(ctx context.Context, event trade.ExternalLoss) error {
	ts, err := s.TradeService()
	if err != nil {
		return fmt.Errorf("open trade service for loss: %w", err)
	}
	return ts.RecordExternalDailyLoss(ctx, event)
}

// Only direct account commands enter here. The unified router already has
// a reservation and calls the same prepared dispatch functions directly.
func (s *VenueServices) reserveNative(ctx context.Context, lookup func(context.Context, string) (tradeaccounts.Record, error), id string, orders []trade.NativeOrder, send func(context.Context) ([]trade.LiveExecReceipt, error)) error {
	if err := s.GuardLiveOrder(ctx); err != nil {
		return err
	}
	if len(orders) == 0 {
		return trade.ErrRiskRejected
	}
	rec, err := lookup(ctx, id)
	if err != nil {
		return err
	}
	for _, o := range orders {
		q := o.Request
		if rec.AccountType != q.Venue+"_api" || rec.Network != q.ExpectedNetwork || q.AccountID != "venue:"+rec.ID || q.Venue == "lighter" && (rec.LighterAccountIndex <= 0 || rec.LighterAccountIndex != o.AccountIndex) {
			return trade.ErrRiskRejected
		}
		if err := rec.ValidateOrder(q, o.RiskPrice*q.Quantity); err != nil {
			return err
		}
	}
	ts, err := s.TradeService()
	if err != nil {
		return err
	}
	return ts.ExecuteNativeOrders(ctx, accountScope(rec), orders, send)
}

// CheckTestnetEntry reads actual venue state. A Task's saved leverage or
// account preference is not proof of the current exchange setting.
func CheckTestnetEntry(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, v tradeaccounts.VenueAccountPublic, q trade.OrderRequest) error {
	if v.Network != "testnet" || q.ExpectedNetwork != v.Network || q.Venue != v.Venue || q.AccountID != "venue:"+v.ID || q.MarginMode != "isolated" || q.Leverage != 1 || v.VaultAddress != "" || q.VaultAddress != "" {
		return trade.ErrRiskRejected
	}
	switch v.Venue {
	case "hyperliquid":
		cli, err := hl.HyperliquidInfoClient(v.Network)
		if err != nil {
			return err
		}
		if cli.Network() != "testnet" {
			return trade.ErrRiskRejected
		}
		state, err := cli.FetchAccountState(ctx, v.MainAddress)
		if err != nil {
			return err
		}
		if len(state.Positions) > 0 || len(state.OpenOrders) > 0 {
			return trade.ErrRiskRejected
		}
		return cli.CheckTestnetMargin(ctx, v.MainAddress, q.Symbol)
	case "lighter":
		cli, err := lt.VenueClients.Lighter(v.Network)
		if err != nil {
			return err
		}
		return cli.CheckTestnetMargin(ctx, v.LighterAccountIndex, q.Symbol)
	}
	return trade.ErrRiskRejected
}
