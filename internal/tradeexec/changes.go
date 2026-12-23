package tradeexec

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
)

// Changes runs against the saved execution identity. Only a replacement
// increases exposure. A stop must still be able to request cancellation.
type Changes struct {
	Accounts                         tradeaccounts.Service
	Guard                            func(context.Context) error
	CheckRisk                        func(context.Context, tradeaccounts.VenueAccountPublic, trade.OrderRequest, float64) error
	CheckFreeze                      func(context.Context) error
	ModifyHyperliquid, ModifyLighter func(context.Context, Modification) (trade.LiveExecReceipt, error)
	CancelHyperliquid, CancelLighter func(context.Context, Target) error
}

type Target struct {
	Venue, AccountID, Network, Symbol, Vault string
	AccountIndex                             int64
	OrderID                                  uint64
	NativeTWAP                               bool
}

func OrderTarget(plan trade.OrderPlan) (Target, error) {
	t := Target{Venue: strings.ToLower(strings.TrimSpace(plan.Venue)), AccountID: strings.TrimPrefix(plan.AccountID, "venue:"), Network: plan.ExecutionNetwork, Symbol: strings.TrimSpace(plan.Symbol), Vault: strings.TrimSpace(plan.VaultAddress), AccountIndex: plan.VenueAccountIndex}
	if plan.Simulated || plan.ExecutionMode != trade.ExecutionModeLive || t.Symbol == "" || t.AccountID == plan.AccountID || strings.TrimSpace(t.AccountID) == "" || strings.TrimSpace(t.AccountID) != t.AccountID || strings.Contains(t.AccountID, ":") || (t.Network != "mainnet" && t.Network != "testnet") {
		return Target{}, errors.New("live order change requires a bound venue, account, market and network")
	}
	switch t.Venue {
	case marketdata.VenueHyperliquid:
		return t.hyperliquidTarget(plan)
	case marketdata.VenueLighter:
		return t.lighterTarget(plan)
	default:
		return Target{}, errors.New("unsupported live order change venue")
	}
}

func (t Target) VerifyAccount(a tradeaccounts.VenueAccountPublic, vault string) error {
	if !a.Supported() || !a.CustodyV2Managed || a.ID != t.AccountID || a.Venue != t.Venue || a.Network != t.Network || a.LighterAccountIndex != t.AccountIndex || !strings.EqualFold(t.Vault, vault) {
		return errors.New("venue order binding changed")
	}
	return nil
}

func (c Changes) Cancel(ctx context.Context, p trade.OrderPlan) error {
	if p.Simulated || (strings.TrimSpace(p.VenueOrderID) == "" && len(p.VenueOrderIDs) == 0 && !p.ExchangeManaged) {
		return nil
	}
	t, err := OrderTarget(p)
	if err != nil {
		return err
	}
	return c.cancelTarget(ctx, t)
}

func (c Changes) cancelTarget(ctx context.Context, t Target) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	send := c.CancelHyperliquid
	if t.Venue == marketdata.VenueLighter {
		send = c.CancelLighter
	}
	if send == nil || c.CheckFreeze == nil {
		return errors.New("live cancellation unavailable")
	}
	if err := c.CheckFreeze(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return send(ctx, t)
}

type Modification struct {
	Target
	Account tradeaccounts.VenueAccountPublic
	Terms   ModifyTerms
	recheck func(context.Context) error
}

func (c Changes) Modify(ctx context.Context, plan trade.OrderPlan, newPrice, newQty float64) (trade.LiveExecReceipt, error) {
	var zero trade.LiveExecReceipt
	t, err := OrderTarget(plan)
	if err != nil {
		return zero, err
	}
	if t.NativeTWAP {
		return zero, errors.New("native TWAP cannot be modified as a resting order")
	}
	if !(newPrice > 0 && newQty > 0) || math.IsInf(newPrice*newQty, 0) {
		return zero, errors.New("positive finite modify price and quantity required")
	}
	send := c.ModifyHyperliquid
	if t.Venue == marketdata.VenueLighter {
		send = c.ModifyLighter
	}
	if send == nil || c.Guard == nil || c.CheckRisk == nil {
		return zero, errors.New("live modify unavailable")
	}
	if err := c.Guard(ctx); err != nil {
		return zero, err
	}
	req := trade.OrderRequest{AccountID: plan.AccountID, ExpectedNetwork: t.Network, ExecutionMode: plan.ExecutionMode, Mode: plan.Mode, Venue: t.Venue, Symbol: t.Symbol, Side: plan.Side, AgentID: plan.AgentID, BotID: plan.BotID, Source: plan.Source, Quantity: newQty, EntryPrice: newPrice, Leverage: plan.Leverage, ReduceOnly: plan.ReduceOnly, VaultAddress: t.Vault}
	binding, err := c.Accounts.Bind(ctx, req)
	if err != nil {
		return zero, err
	}
	if err := t.VerifyAccount(binding.Account, t.Vault); err != nil {
		return zero, err
	}
	if err := c.CheckRisk(ctx, binding.Account, req, newPrice*newQty); err != nil {
		return zero, errors.Join(trade.ErrRiskRejected, err)
	}
	terms := ModifyTerms{
		Symbol: t.Symbol, Side: plan.Side, Size: newQty, Price: newPrice, Leverage: plan.Leverage, ReduceOnly: plan.ReduceOnly,
		TimeInForce: plan.TimeInForce, TriggerPrice: plan.TriggerPrice, TriggerIsMarket: plan.TriggerIsMarket, TPSL: plan.TPSL, VaultAddress: t.Vault,
	}
	return send(ctx, Modification{Target: t, Account: binding.Account, Terms: terms, recheck: func(ctx context.Context) error {
		if err := c.Accounts.Recheck(ctx, req, binding); err != nil {
			return err
		}
		return c.Guard(ctx)
	}})
}

// Preparation checks the complete proposed order. Trade computes incremental
// daily exposure from its current plan only at dispatch.
func ValidateChangeTerms(_ context.Context, rec tradeaccounts.VenueAccountPublic, q trade.OrderRequest, amount float64) error {
	return rec.ValidateOrder(q, amount)
}

// CancelAccount cancels one resting live exchange order optionally scoped to a Hyperliquid subaccount/vault.
func (c Changes) CancelAccount(ctx context.Context, hl *HyperliquidAdapter, lt *LighterAdapter, id, symbol, orderID, vaultAddr string) error {
	rec, err := hl.Accounts.Lookup(id)
	if err != nil {
		return err
	}
	order := trade.OrderPlan{ExecutionMode: trade.ExecutionModeLive, Venue: rec.Venue, ExecutionNetwork: rec.Network, VenueAccountIndex: rec.LighterAccountIndex, AccountID: "venue:" + rec.ID, Symbol: strings.TrimSpace(symbol), VenueOrderID: strings.TrimSpace(orderID), VaultAddress: strings.TrimSpace(vaultAddr)}
	target, err := OrderTarget(order)
	if err != nil {
		return err
	}
	// A fixture has no signer key. The order identity above is still required.
	if hl.ProviderFixture() && rec.Venue == marketdata.VenueHyperliquid {
		return nil
	}
	if err := target.VerifyAccount(rec.VenueAccountPublic, order.VaultAddress); err != nil {
		return err
	}
	if hl.ProviderFixture() {
		_, err := lt.CheckLighterAccountTradingGuard(ctx, rec.ID)
		return err
	}
	if rec.Venue == marketdata.VenueHyperliquid {
		cs, err := hl.CustodyBackend()
		if err != nil || cs == nil {
			return errors.New("Hyperliquid cancellation requires a verified account")
		}
		order.VaultAddress, err = hl.ResolveHyperliquidExecVault(ctx, cs, rec, order.VaultAddress)
		if err != nil {
			return err
		}
	}
	order.VenueOrderID = strconv.FormatUint(target.OrderID, 10)
	target.Vault = order.VaultAddress
	if err := c.cancelTarget(ctx, target); err != nil {
		return err
	}
	if ts, tErr := hl.TradeService(); tErr == nil && ts != nil {
		ts.MarkVenueOrderTerminal(ctx, order.VenueOrderRef(order.VenueOrderID), trade.StatusCancelled)
	}
	return nil
}
