package tradeexec

import (
	"context"
	"math"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// Risk projections use reviewed quantities and prices, with no new quote
// lookup or reassembly of the signable message.
func NativeHyperliquid(id, vault string, i venuecrypto.HyperliquidOrderIntent) trade.NativeOrder {
	qty, _ := strconv.ParseFloat(i.Size, 64)
	price, _ := strconv.ParseFloat(i.LimitPrice, 64)
	mark, _ := strconv.ParseFloat(i.ReferenceMarkPrice, 64)
	if price == 0 {
		price = mark
	}
	side := trade.SideSell
	if i.IsBuy {
		side = trade.SideBuy
	}
	return trade.NativeOrder{Request: trade.OrderRequest{Venue: "hyperliquid", AccountID: "venue:" + id, ExpectedNetwork: i.Network, Symbol: i.Asset, Side: side, Quantity: qty, EntryPrice: price, ReduceOnly: i.ReduceOnly, Leverage: i.Leverage, VaultAddress: vault, TimeInForce: i.TimeInForce}, ClientID: i.ClientOrderID, RiskPrice: math.Max(mark, price)}
}

func NativeHyperliquidBatch(i venuecrypto.HyperliquidBatchOrderIntent, res hyperliquid.BatchOrderSubmissionResult) []trade.LiveExecReceipt {
	if len(res.Statuses) != len(i.Orders) {
		return nil
	}
	out := make([]trade.LiveExecReceipt, len(i.Orders))
	for j, status := range res.Statuses {
		if status.State == "rejected" {
			out[j].Rejected = true
			continue
		}
		if r, err := HyperliquidReceipt(status, i.Orders[j].Size, 0, nil); err == nil {
			out[j] = r
		}
	}
	return out
}

func NativeLighter(id string, i venuecrypto.LighterOrderIntent) trade.NativeOrder {
	qty := float64(i.BaseAmount) / math.Pow10(int(i.SizeDecimals))
	price := float64(i.Price) / math.Pow10(int(i.PriceDecimals))
	mark, _ := strconv.ParseFloat(i.ReferenceMarkPrice, 64)
	estimate := float64(i.EstimatedMicroUSD) / 1e6 / qty
	if price == 0 {
		price = math.Max(mark, estimate)
	}
	side := trade.SideBuy
	if i.IsAsk == 1 {
		side = trade.SideSell
	}
	return trade.NativeOrder{Request: trade.OrderRequest{Venue: "lighter", AccountID: "venue:" + id, ExpectedNetwork: i.Network, Symbol: i.Asset, Side: side, Quantity: qty, EntryPrice: price, ReduceOnly: i.ReduceOnly == 1, Leverage: i.Leverage}, AccountIndex: i.AccountIndex, ClientID: strconv.FormatInt(i.ClientOrderIndex, 10), RiskPrice: math.Max(math.Max(mark, price), estimate)}
}

func NativeGroupedLegs(g venuecrypto.LighterGroupedOrdersIntent, m lighter.MarketMeta) []venuecrypto.LighterOrderIntent {
	out := make([]venuecrypto.LighterOrderIntent, len(g.Orders))
	for k, o := range g.Orders {
		if k > 0 && o.BaseAmount == 0 && o.ReduceOnly == 1 && (g.GroupingType == venuecrypto.LighterGroupingOTO || g.GroupingType == venuecrypto.LighterGroupingOTOCO) {
			o.BaseAmount = g.Orders[0].BaseAmount
		}
		out[k] = venuecrypto.LighterOrderIntent{Network: g.Network, Asset: g.Asset, AccountIndex: g.AccountIndex, ApiKeyIndex: g.ApiKeyIndex, MarketIndex: o.MarketIndex, ClientOrderIndex: o.ClientOrderIndex, BaseAmount: o.BaseAmount, Price: o.Price, SizeDecimals: uint8(m.SizeDecimals), PriceDecimals: uint8(m.PriceDecimals), ReferenceMarkPrice: strconv.FormatFloat(m.MarkPrice, 'f', -1, 64), IsAsk: o.IsAsk, ReduceOnly: o.ReduceOnly, OrderType: o.OrderType, TimeInForce: o.TimeInForce}
	}
	return out
}

func ReconcileLighter(ctx context.Context, ts *trade.Service, id, network string, index int64, o lighter.ActiveOrder) int {
	if index <= 0 || o.OrderIndex <= 0 {
		return 0
	}
	v := trade.VenueReceipt{Ref: trade.VenueOrderRef{Venue: "lighter", AccountID: "venue:" + id, Network: network, AccountIndex: index, Symbol: o.Symbol, OrderID: strconv.FormatInt(o.OrderIndex, 10)}, Side: trade.SideBuy, Quantity: o.InitialBaseAmount, Filled: o.FilledBaseAmount}
	if o.Status == "filled" {
		v.TriggerPrice = o.TriggerPrice
		v.ExitKind = map[string]string{"stop-loss": "sl", "take-profit": "tp"}[o.OrderType]
	}
	v.Price = o.Price
	v.CreatedAt = o.CreatedAtMs / 1000
	v.At = o.UpdatedAtMs / 1000
	v.ReduceOnly = &o.ReduceOnly
	if o.ClientOrderIndex > 0 {
		v.ClientID = strconv.FormatInt(o.ClientOrderIndex, 10)
	}
	if o.IsAsk {
		v.Side = trade.SideSell
	}
	switch strings.ToLower(strings.TrimSpace(o.Status)) {
	case "filled":
		v.Status = trade.StatusFilled
	case "canceled", "cancelled", "rejected", "canceled-post-only", "canceled-reduce-only",
		"canceled-position-not-allowed", "canceled-margin-not-allowed", "canceled-too-much-slippage",
		"canceled-not-enough-liquidity", "canceled-self-trade", "canceled-expired", "canceled-oco",
		"canceled-child", "canceled-liquidation", "canceled-invalid-balance":
		v.Status = trade.StatusCancelled
	case "open", "active", "partially-filled", "partially_filled":
		v.Status = trade.StatusActive
	default:
		return 0
	}
	if v.Quantity > 0 && (o.RemainingBaseAmount < 0 || v.Status == trade.StatusFilled && math.Abs(v.Quantity-v.Filled) > 1e-9 || v.Status == trade.StatusFilled && o.RemainingBaseAmount != 0 || v.Status == trade.StatusActive && math.Abs(v.Quantity-o.RemainingBaseAmount-v.Filled) > 1e-9) {
		return 0
	}
	return ts.ReconcileVenueReceipt(ctx, v)
}

func ReconcileHyperliquid(ctx context.Context, ts *trade.Service, ref trade.VenueOrderRef, o hyperliquid.HistoricalOrder) int {
	ref.OrderID = strconv.FormatUint(o.OrderID, 10)
	ref.Symbol = o.Coin
	v := trade.VenueReceipt{Ref: ref, ClientID: o.ClientOrderID, At: o.StatusTimestamp / 1000, CreatedAt: o.Timestamp / 1000}
	switch strings.ToLower(o.Side) {
	case "a", "sell":
		v.Side = trade.SideSell
	case "b", "buy":
		v.Side = trade.SideBuy
	}
	st := strings.ToLower(strings.TrimSpace(o.Status))
	switch {
	case st == "filled":
		v.Status = trade.StatusFilled
	case strings.HasSuffix(st, "canceled") || strings.HasSuffix(st, "rejected") || st == "cancelled":
		v.Status = trade.StatusCancelled
	case st == "open" || st == "triggered":
		v.Status = trade.StatusActive
	default:
		return 0
	}
	if st == "triggered" && o.IsTrigger && o.ReduceOnly {
		v.ReduceOnly = &o.ReduceOnly
		v.TriggerPrice, _ = strconv.ParseFloat(o.TriggerPx, 64)
		v.ExitKind = map[string]string{"Stop Market": "sl", "Take Profit Market": "tp"}[o.OrderType]
	}
	if o.OrigSz != "" {
		qty, e := strconv.ParseFloat(o.OrigSz, 64)
		if e != nil || qty <= 0 {
			return 0
		}
		v.Quantity = qty
		if o.Sz != "" && v.Status != trade.StatusFilled {
			rem, e := strconv.ParseFloat(o.Sz, 64)
			if e != nil || rem < 0 || rem > qty {
				return 0
			}
			v.Filled = qty - rem
		}
	}
	return ts.ReconcileVenueReceipt(ctx, v)
}

func ReconcileTWAP(ctx context.Context, ts *trade.Service, ref trade.VenueOrderRef, tw hyperliquid.TwapState) int {
	q, e := strconv.ParseFloat(tw.Size, 64)
	f, err := strconv.ParseFloat(tw.ExecutedSize, 64)
	if tw.TwapID == 0 || e != nil || err != nil || q <= 0 || f <= 0 || f > q {
		return 0
	}
	ref.Symbol = tw.Coin
	ref.OrderID = "twap:" + strconv.FormatUint(tw.TwapID, 10)
	v := trade.VenueReceipt{Ref: ref, Quantity: q, Filled: f, Status: trade.StatusActive}
	if f == q {
		v.Status = trade.StatusFilled
	}
	return ts.ReconcileVenueReceipt(ctx, v)
}

// Only pair a unique cancellation and replacement at the exact venue
// millisecond. Never associate an active order by price or size.
func cancelledReplacements(orders []hyperliquid.HistoricalOrder, visit func(hyperliquid.HistoricalOrder, hyperliquid.HistoricalOrder)) {
	starts, ends := map[int64]int{}, map[int64]int{}
	for i, o := range orders {
		if _, ok := starts[o.Timestamp]; ok {
			starts[o.Timestamp] = -1
		} else {
			starts[o.Timestamp] = i
		}
		ends[o.StatusTimestamp]++
	}
	for _, o := range orders {
		j, ok := starts[o.StatusTimestamp]
		if !ok || j < 0 || ends[o.StatusTimestamp] != 1 || o.StatusTimestamp <= o.Timestamp {
			continue
		}
		n := orders[j]
		if o.OrderID == 0 || n.OrderID == 0 || o.OrderID == n.OrderID || o.Coin != n.Coin || o.Side != n.Side || o.ReduceOnly != n.ReduceOnly || o.IsTrigger || n.IsTrigger || o.Status != "canceled" || n.Status != "canceled" || n.StatusTimestamp <= n.Timestamp || o.Sz == "" || o.Sz != o.OrigSz || n.Sz == "" || n.Sz != n.OrigSz {
			continue
		}
		visit(o, n)
	}
}

func reconcileCancelledReplacements(ctx context.Context, ts *trade.Service, ref trade.VenueOrderRef, orders []hyperliquid.HistoricalOrder) {
	cancelledReplacements(orders, func(o, n hyperliquid.HistoricalOrder) {
		ref.OrderID = strconv.FormatUint(o.OrderID, 10)
		ref.Symbol = o.Coin
		price, e := strconv.ParseFloat(n.LimitPx, 64)
		qty, qerr := strconv.ParseFloat(n.OrigSz, 64)
		side := map[string]string{"B": trade.SideBuy, "A": trade.SideSell}[n.Side]
		if e != nil || qerr != nil || side == "" {
			return
		}
		ts.ReconcileCancelledAmendment(ctx, trade.Amendment{Ref: ref, Price: price, Quantity: qty, Side: side, ReduceOnly: n.ReduceOnly}, strconv.FormatUint(n.OrderID, 10), n.Timestamp/1000)
	})
}
