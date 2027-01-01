package tradeexec

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
	"math"
	"slices"
	"strconv"
	"strings"
)

type CancelBatch struct {
	VaultAddress string `json:"vaultAddress,omitempty"`
	Cancels      []struct {
		Symbol  string `json:"symbol"`
		OrderID uint64 `json:"orderId"`
	} `json:"cancels"`
}

type ModifyBatch struct {
	VaultAddress string `json:"vaultAddress,omitempty"`
	Modifies     []struct {
		OrderID uint64      `json:"orderId"`
		Order   ModifyTerms `json:"order"`
	} `json:"modifies"`
	Prepare   bool   `json:"prepare,omitempty"`
	PrepareID string `json:"prepareId,omitempty"`
}

// An empty Lighter list is the existing cancel-all command. It must never
// result from dropping malformed individual orders.
func (b CancelBatch) Validate(venue string) error {
	if venue != "lighter" && venue != "hyperliquid" {
		return errors.New("unsupported cancellation venue")
	}
	if len(b.Cancels) > 50 || (len(b.Cancels) == 0 && venue != "lighter") {
		return errors.New("cancels must contain 1..50 items")
	}
	if venue == "lighter" && b.VaultAddress != "" {
		return errLighterVault
	}
	seen := make(map[uint64]bool, len(b.Cancels))
	for _, item := range b.Cancels {
		if strings.TrimSpace(item.Symbol) == "" || item.OrderID == 0 || (venue == "lighter" && item.OrderID > math.MaxInt64) {
			return errors.New("valid market and positive orderId required")
		}
		if seen[item.OrderID] {
			return errors.New("duplicate cancel orderId")
		}
		seen[item.OrderID] = true
	}
	return nil
}

func (b CancelBatch) HyperliquidItems(lookup func(string) (hyperliquid.MarketMeta, bool)) ([]venuecrypto.HyperliquidBatchCancelItem, error) {
	if err := b.Validate("hyperliquid"); err != nil {
		return nil, err
	}
	items := make([]venuecrypto.HyperliquidBatchCancelItem, 0, len(b.Cancels))
	for _, c := range b.Cancels {
		m, ok := lookup(c.Symbol)
		if !ok {
			return nil, fmt.Errorf("unknown Hyperliquid market %q", c.Symbol)
		}
		items = append(items, venuecrypto.HyperliquidBatchCancelItem{Asset: m.Symbol, AssetIndex: m.AssetIndex, OrderID: c.OrderID})
	}
	return items, nil
}

func (b CancelBatch) LighterMarkets(snap *lighter.MarketSnapshot) ([]lighter.MarketMeta, error) {
	if err := b.Validate("lighter"); err != nil {
		return nil, err
	}
	if len(b.Cancels) > 0 && snap == nil {
		return nil, errors.New("Lighter markets unavailable")
	}
	markets := make([]lighter.MarketMeta, len(b.Cancels))
	for i, c := range b.Cancels {
		m, ok := snap.FindBySymbol(c.Symbol)
		if !ok {
			return nil, fmt.Errorf("unknown Lighter market %q", c.Symbol)
		}
		markets[i] = m
	}
	return markets, nil
}

type HyperliquidBatch struct {
	Orders        venuecrypto.HyperliquidBatchOrderIntent
	Changes       venuecrypto.HyperliquidBatchModifyIntent
	AllowedAssets []string
	Notional      uint64
}

func (b *HyperliquidBatch) add(i venuecrypto.HyperliquidOrderIntent) error {
	amount, err := venuecrypto.ComputeNotionalMicroUSD(i.LimitPrice, i.Size)
	if err != nil {
		return err
	}
	if b.Notional > math.MaxUint64-amount {
		return errors.New("batch notional overflows uint64")
	}
	b.Notional += amount
	if !slices.Contains(b.AllowedAssets, i.Asset) {
		b.AllowedAssets = append(b.AllowedAssets, i.Asset)
	}
	return nil
}

func batchLeg(snap hyperliquid.MarketSnapshot, leg OrderTerms, network string, nonce uint64, now int64, modify bool, check func(trade.OrderRequest, float64) error) (venuecrypto.HyperliquidOrderIntent, error) {
	var zero venuecrypto.HyperliquidOrderIntent
	m, ok := snap.LookupMarket(leg.Symbol)
	if !ok {
		return zero, fmt.Errorf("unknown Hyperliquid market %q", leg.Symbol)
	}
	if !modify && leg.TriggerIsMarket && leg.TriggerPrice > 0 && math.Abs(leg.Price-leg.TriggerPrice) <= 1e-12 {
		leg.Price = 0
	}
	if modify && !(leg.Price > 0) {
		return zero, errors.New("modify price must be positive")
	}
	prep, err := PrepareHyperliquid(m, leg, modify)
	if err != nil {
		return zero, err
	}
	d := prep.Draft
	if !modify && d.ClientOrderID == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return zero, err
		}
		d.ClientOrderID = "0x" + hex.EncodeToString(id[:])
	}
	q := trade.OrderRequest{Venue: "hyperliquid", Symbol: m.Symbol, Side: strings.ToLower(strings.TrimSpace(leg.Side)), Quantity: leg.Quantity, Leverage: d.Leverage, ReduceOnly: d.ReduceOnly, Mode: trade.ModeManual}
	if err := check(q, leg.Quantity*prep.Price); err != nil {
		return zero, fmt.Errorf("%w: %v", trade.ErrRiskRejected, err)
	}
	return venuecrypto.HyperliquidOrderIntent{
		Network: network, Asset: m.Symbol, AssetIndex: m.AssetIndex, IsBuy: d.IsBuy, IsCross: d.IsCross != nil && *d.IsCross,
		LimitPrice: d.LimitPrice, Size: d.Size, ReferenceMarkPrice: strings.TrimSpace(m.MarkPrice), ReduceOnly: d.ReduceOnly,
		TimeInForce: d.TimeInForce, Trigger: d.Trigger, ClientOrderID: d.ClientOrderID, Leverage: d.Leverage, Nonce: nonce, ExpiresAt: now + 60,
	}, nil
}

// Scaled ladders allocate the remainder to the first (lowest price) levels.
// Compare venue units, not an approximate sum of the requested floats.
type scaledLadder struct {
	lots      int64
	decimals  int
	lastPrice float64
}

func (a *scaledLadder) check(req OrderBatch, i, decimals int, amount int64, price float64) error {
	leg, first := req.Orders[i], req.Orders[0]
	n := int64(len(req.Orders))
	if i == 0 {
		raw, err := ParseDecimalToAtomic(*req.ScaledQuantity, decimals)
		if err != nil {
			return err
		}
		a.lots, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || a.lots < n || a.lots > 1<<53-1 {
			return errors.New("invalid scaled order lot count")
		}
		a.decimals = decimals
	}
	if n < 2 || req.Grouping != "na" || leg.OrderType != "limit" || leg.TriggerPrice != 0 || leg.TPSL != "" ||
		leg.Symbol != first.Symbol || leg.Side != first.Side || leg.ReduceOnly != first.ReduceOnly || leg.Leverage != first.Leverage || leg.MarginMode != first.MarginMode || leg.TimeInForce != first.TimeInForce ||
		decimals != a.decimals || !isFinitePos(leg.Price) || !isFinitePos(price) || price <= a.lastPrice {
		return errors.New("scaled orders require distinct ascending limit prices on one market and side")
	}
	want := a.lots / n
	if int64(i) < a.lots%n {
		want++
	}
	if amount != want {
		return errors.New("scaled order leg does not match the approved total and venue lot")
	}
	a.lastPrice = price
	return nil
}

func (req OrderBatch) PrepareHyperliquid(snap hyperliquid.MarketSnapshot, network string, nonce uint64, now int64, check func(trade.OrderRequest, float64) error) (HyperliquidBatch, error) {
	var b HyperliquidBatch
	grouping := strings.TrimSpace(req.Grouping)
	if grouping == "" {
		grouping = "na"
	}
	if grouping != "na" && grouping != "normalTpsl" && grouping != "positionTpsl" {
		return b, fmt.Errorf("invalid grouping %q", req.Grouping)
	}
	if len(req.Orders) == 0 || len(req.Orders) > 20 {
		return b, errors.New("orders must contain 1..20 items")
	}
	b.Orders = venuecrypto.HyperliquidBatchOrderIntent{Network: network, Grouping: grouping, Nonce: nonce, ExpiresAt: now + 60}
	var ladder scaledLadder
	for index, leg := range req.Orders {
		i, err := batchLeg(snap, leg, network, nonce, now, false, check)
		if err != nil {
			return HyperliquidBatch{}, err
		}
		if req.ScaledQuantity != nil {
			market, _ := snap.LookupMarket(leg.Symbol) // already resolved by batchLeg
			units, err := ParseDecimalToAtomic(i.Size, market.SzDecimals)
			if err != nil {
				return HyperliquidBatch{}, err
			}
			amount, err := strconv.ParseInt(units, 10, 64)
			if err != nil {
				return HyperliquidBatch{}, err
			}
			price, _ := strconv.ParseFloat(i.LimitPrice, 64)
			if err := ladder.check(req, index, market.SzDecimals, amount, price); err != nil {
				return HyperliquidBatch{}, err
			}
		}
		if err := b.add(i); err != nil {
			return HyperliquidBatch{}, err
		}
		b.Orders.Orders = append(b.Orders.Orders, i)
	}
	if eff, _, err := custody.EffectiveHyperliquidBatchOrderNotional(grouping, b.Orders.Orders); err == nil {
		b.Notional = eff
	}
	return b, nil
}

func (req ModifyBatch) PrepareHyperliquid(snap hyperliquid.MarketSnapshot, network string, nonce uint64, now int64, check func(trade.OrderRequest, float64) error) (HyperliquidBatch, error) {
	var b HyperliquidBatch
	if len(req.Modifies) == 0 || len(req.Modifies) > 20 {
		return b, errors.New("modifies must contain 1..20 items")
	}
	b.Changes = venuecrypto.HyperliquidBatchModifyIntent{Network: network, Nonce: nonce, ExpiresAt: now + 60}
	seen := map[uint64]bool{}
	for _, m := range req.Modifies {
		if m.OrderID == 0 || seen[m.OrderID] {
			return HyperliquidBatch{}, errors.New("distinct positive order IDs required")
		}
		seen[m.OrderID] = true
		q := m.Order
		if q.VaultAddress != "" && !strings.EqualFold(q.VaultAddress, req.VaultAddress) {
			return HyperliquidBatch{}, errors.New("batch vault mismatch")
		}
		leg := q.HyperliquidTerms()
		i, err := batchLeg(snap, leg, network, nonce, now, true, check)
		if err != nil {
			return HyperliquidBatch{}, err
		}
		if err := b.add(i); err != nil {
			return HyperliquidBatch{}, err
		}
		b.Changes.Modifies = append(b.Changes.Modifies, venuecrypto.HyperliquidModifyIntent{OrderID: m.OrderID, Order: i})
	}
	return b, nil
}

// Compare the request bodies independently of the one-use preparation handle.
func (b OrderBatch) ReviewKey() string {
	b.Prepare = false
	b.PrepareID = ""
	data, err := json.Marshal(b)
	if err != nil {
		return ""
	}
	return string(data)
}
func (b ModifyBatch) ReviewKey() string {
	b.Prepare = false
	b.PrepareID = ""
	data, err := json.Marshal(b)
	if err != nil {
		return ""
	}
	return string(data)
}

type LighterBatch struct {
	Markets   []lighter.MarketMeta
	Params    []LighterParams
	Group     []venuecrypto.LighterGroupedOrderLeg
	GroupType uint8
	Notional  uint64
}

// PrepareLighter checks every leg before any nonce range is allocated.
func (req OrderBatch) PrepareLighter(nowMs int64, lookup func(string) (lighter.MarketMeta, bool), nextIndex func() int64, check func(trade.OrderRequest, float64) error) (LighterBatch, error) {
	if req.VaultAddress != "" {
		return LighterBatch{}, errLighterVault
	}
	// Check if all legs share one market and fit Lighter's native L2CreateGroupedOrders (Tx 28, 1..3 legs).
	groupingLower := strings.ToLower(strings.TrimSpace(req.Grouping))
	useGrouped := len(req.Orders) <= venuecrypto.LighterMaxGroupedOrders &&
		(groupingLower == "normaltpsl" || groupingLower == "positiontpsl" || groupingLower == "oto" || groupingLower == "oco" || groupingLower == "otoco")

	var b LighterBatch
	if len(req.Orders) == 0 || len(req.Orders) > 20 {
		return b, errors.New("orders must contain 1..20 items")
	}
	var ladder scaledLadder
	for index, leg := range req.Orders {
		mkt, ok := lookup(leg.Symbol)
		if !ok {
			return LighterBatch{}, fmt.Errorf("unknown Lighter market %q", leg.Symbol)
		}
		if useGrouped && len(b.Markets) > 0 && b.Markets[0].MarketID != mkt.MarketID {
			return LighterBatch{}, errors.New("all Lighter grouped order legs must share the same market")
		}
		params, pErr := ResolveLighterOrder(mkt, leg, nowMs, 0)
		if pErr != nil {
			return LighterBatch{}, pErr
		}
		if req.ScaledQuantity != nil {
			if err := ladder.check(req, index, mkt.SizeDecimals, params.BaseAmount, params.HumanPrice); err != nil {
				return LighterBatch{}, err
			}
		}
		modeReq := trade.OrderRequest{
			Venue:      "lighter",
			Symbol:     mkt.Symbol,
			Side:       strings.ToLower(strings.TrimSpace(leg.Side)),
			Quantity:   leg.Quantity,
			Leverage:   leg.Leverage,
			ReduceOnly: leg.ReduceOnly,
			Mode:       trade.ModeManual,
		}
		if pErr := check(modeReq, leg.Quantity*params.HumanPrice); pErr != nil {
			return LighterBatch{}, fmt.Errorf("%w: %v", trade.ErrRiskRejected, pErr)
		}
		if b.Notional > math.MaxUint64-params.EstimatedMicroUSD {
			return LighterBatch{}, errors.New("batch notional overflow")
		}
		b.Notional += params.EstimatedMicroUSD

		b.Markets = append(b.Markets, mkt)
		b.Params = append(b.Params, params)
		if useGrouped {
			b.Group = append(b.Group, venuecrypto.LighterGroupedOrderLeg{
				MarketIndex:      mkt.MarketID,
				ClientOrderIndex: nextIndex(),
				BaseAmount:       params.BaseAmount,
				Price:            params.Price,
				IsAsk:            params.IsAsk,
				OrderType:        params.OrderType,
				TimeInForce:      params.TimeInForce,
				ReduceOnly:       params.ReduceOnly,
				TriggerPrice:     params.TriggerPrice,
				OrderExpiry:      params.OrderExpiry,
			})

		}
	}
	if useGrouped {
		groupType := uint8(venuecrypto.LighterGroupingOTO)
		switch {
		case groupingLower == "positiontpsl" || groupingLower == "oco":
			groupType = venuecrypto.LighterGroupingOCO
		case groupingLower == "otoco" || (groupingLower == "normaltpsl" && len(b.Group) == 3):
			groupType = venuecrypto.LighterGroupingOTOCO
		}
		// Attached exits inherit the actual fill. Keep the reviewed size in
		// Params and risk checks, and encode only the wire amount as zero.
		if groupType != venuecrypto.LighterGroupingOCO {
			parent := b.Group[0]
			for i := 1; i < len(b.Group); i++ {
				child := &b.Group[i]
				if child.BaseAmount != parent.BaseAmount || child.IsAsk == parent.IsAsk || child.ReduceOnly != 1 || child.TriggerPrice == 0 {
					return LighterBatch{}, errors.New("attached exit must protect the entry size")
				}
				child.BaseAmount = 0
			}
		}
		b.GroupType = groupType
	}
	return b, nil
}
