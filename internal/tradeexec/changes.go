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
	"github.com/fased-ai/fased-app/internal/venuecrypto"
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
	bits := 64
	switch t.Venue {
	case marketdata.VenueHyperliquid:
		if t.AccountIndex != 0 {
			return Target{}, errors.New("unexpected Hyperliquid account index")
		}
	case marketdata.VenueLighter:
		if t.AccountIndex <= 0 || t.Vault != "" {
			return Target{}, errors.New("invalid Lighter account binding")
		}
		bits = 63
	default:
		return Target{}, errors.New("unsupported live order change venue")
	}
	if t.Venue == marketdata.VenueLighter && plan.ClientOrderID != "" && plan.ClientOrderID == plan.VenueOrderID {
		return Target{}, ErrCancelPending
	}
	oid, err := strconv.ParseUint(strings.TrimSpace(plan.VenueOrderID), 10, bits)
	if err != nil || oid == 0 {
		return Target{}, errors.New("positive numeric venue order ID required")
	}
	t.OrderID = oid
	return t, nil
}

func (t Target) VerifyAccount(a tradeaccounts.VenueAccountPublic, vault string) error {
	if !a.Supported() || !a.CustodyV2Managed || a.ID != t.AccountID || a.Venue != t.Venue || a.Network != t.Network || a.LighterAccountIndex != t.AccountIndex || !strings.EqualFold(t.Vault, vault) {
		return errors.New("venue order binding changed")
	}
	return nil
}

var ErrCancelPending = errors.New("Lighter cancellation awaiting venue confirmation")

func (c Changes) Cancel(ctx context.Context, p trade.OrderPlan) error {
	if p.Simulated || (strings.TrimSpace(p.VenueOrderID) == "" && len(p.VenueOrderIDs) == 0 && !p.ExchangeManaged) {
		return nil
	}
	twap := p.Venue == marketdata.VenueHyperliquid && p.Source == "native" && strings.HasPrefix(p.VenueOrderID, "twap:")
	if twap {
		p.VenueOrderID = strings.TrimPrefix(p.VenueOrderID, "twap:")
	}
	t, err := OrderTarget(p)
	t.NativeTWAP = twap
	if err != nil {
		return err
	}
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
	if err := send(ctx, t); err != nil {
		return err
	}
	if t.Venue == marketdata.VenueLighter {
		return ErrCancelPending
	}
	return nil
}

type Modification struct {
	Target
	Account tradeaccounts.VenueAccountPublic
	Terms   OrderTerms
	Price   float64
	recheck func(context.Context) error
}

func (m Modification) LighterTerms() ModifyTerms {
	q := m.Terms
	return ModifyTerms{Symbol: q.Symbol, Side: q.Side, Size: q.Quantity, Price: m.Price, Leverage: q.Leverage, ReduceOnly: q.ReduceOnly, TimeInForce: q.TimeInForce, TriggerPrice: q.TriggerPrice, TriggerIsMarket: q.TriggerIsMarket, TPSL: q.TPSL}
}

// Verify the actual prepared intent after all blocking lookups, before signing.
func (m Modification) VerifyHyperliquid(ctx context.Context, id string, p venuecrypto.HyperliquidPolicy, i venuecrypto.HyperliquidModifyIntent) error {
	if m.Venue != marketdata.VenueHyperliquid || id != m.AccountID || p.Network != m.Network || i.Order.Network != m.Network || !strings.EqualFold(m.Vault, p.VaultAddress) || i.OrderID != m.OrderID {
		return errors.New("Hyperliquid modify binding changed")
	}
	return m.recheck(ctx)
}

func (m Modification) VerifyLighter(ctx context.Context, id string, p venuecrypto.LighterPolicy, i *venuecrypto.LighterModifyIntent) error {
	if m.Venue != marketdata.VenueLighter || id != m.AccountID || p.Network != m.Network || i == nil || i.Network != m.Network || i.AccountIndex != m.AccountIndex || i.ApiKeyIndex != m.Account.LighterApiKeyIndex || i.OrderIndex != int64(m.OrderID) {
		return errors.New("Lighter modify binding changed")
	}
	return m.recheck(ctx)
}

func (c Changes) Modify(ctx context.Context, plan trade.OrderPlan, newPrice, newQty float64) (trade.LiveExecReceipt, error) {
	var zero trade.LiveExecReceipt
	t, err := OrderTarget(plan)
	if err != nil {
		return zero, err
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
	ordType := "limit"
	tif := strings.TrimSpace(plan.TimeInForce)
	if tif == "" {
		tif = "Alo"
	}
	if plan.TriggerPrice > 0 && plan.TPSL != "" {
		ordType = "trigger"
		tif = "Gtc"
	}
	modReq := OrderTerms{
		Symbol:          plan.Symbol,
		Side:            plan.Side,
		Quantity:        newQty,
		Price:           newPrice,
		OrderType:       ordType,
		Leverage:        plan.Leverage,
		MarginMode:      plan.MarginMode,
		ReduceOnly:      plan.ReduceOnly,
		TimeInForce:     tif,
		TriggerPrice:    plan.TriggerPrice,
		TriggerIsMarket: plan.TriggerIsMarket,
		TPSL:            plan.TPSL,
		VaultAddress:    plan.VaultAddress,
	}
	if t.Venue == marketdata.VenueHyperliquid && ordType == "trigger" && plan.TriggerIsMarket {
		modReq.Price = 0
	}

	return send(ctx, Modification{Target: t, Account: binding.Account, Terms: modReq, Price: newPrice, recheck: func(ctx context.Context) error {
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
	if err := c.Cancel(ctx, order); err != nil {
		return err
	}
	if ts, tErr := hl.TradeService(); tErr == nil && ts != nil {
		ts.MarkVenueOrderTerminal(ctx, order.VenueOrderRef(order.VenueOrderID), trade.StatusCancelled)
	}
	return nil
}
