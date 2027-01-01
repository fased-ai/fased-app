package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// SyncLeverage binds an optional second signature to the same signer call.
// A zero nonce requests atomic allocation by custody for an autonomous order.
func SyncLeverage(network, asset string, index, leverage uint32, mode string, nonce uint64, now int64) *custody.HyperliquidLeverageSync {
	if leverage == 0 || venuecrypto.IsHyperliquidSpotAssetIndex(index) {
		return nil
	}
	return &custody.HyperliquidLeverageSync{Intent: venuecrypto.HyperliquidUpdateLeverageIntent{
		Network: network, Asset: asset, AssetIndex: index, Leverage: leverage, IsCross: strings.EqualFold(strings.TrimSpace(mode), "cross"), Nonce: nonce, ExpiresAt: now + 60,
	}}
}

type LeverageSync struct {
	Request *custody.HyperliquidLeverageSync
	Client  *hyperliquid.Client
	Synced  func(string, string, string, uint32, bool)
}

// DispatchHyperliquid accepts only the signer and provider methods for this
// intent. Each hop gets its own deadline. Never retry a lost submission.
func DispatchHyperliquid[I, R any](ctx context.Context, id string, intent I, policy venuecrypto.HyperliquidPolicy,
	sign func(context.Context, string, I, venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error),
	submit func(context.Context, I, *venuecrypto.HyperliquidSignedAction, string) (R, error), sync *LeverageSync) (R, error) {
	var zero R
	signCtx, finish := context.WithTimeout(ctx, 5*time.Second)
	if sync != nil && sync.Request != nil {
		signCtx = custody.WithHyperliquidLeverageSync(signCtx, sync.Request)
	}
	signed, err := sign(signCtx, id, intent, policy)
	finish()
	if err != nil {
		return zero, err
	}
	if sync != nil && sync.Request != nil {
		req := sync.Request
		if req.Signed == nil {
			return zero, errors.New("missing leverage signature")
		}
		levCtx, done := context.WithTimeout(ctx, 5*time.Second)
		result, err := sync.Client.SubmitSignedUpdateLeverage(levCtx, req.Intent, req.Signed, policy.VaultAddress)
		done()
		if err != nil {
			return zero, fmt.Errorf("sync Hyperliquid leverage: %w", err)
		}
		if result.State != "ok" {
			return zero, fmt.Errorf("unconfirmed leverage sync (%s)", result.State)
		}
		sync.Synced(id, policy.VaultAddress, req.Intent.Asset, req.Intent.Leverage, req.Intent.IsCross)
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	subCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := submit(subCtx, intent, &signed, policy.VaultAddress)
	if err != nil {
		if r, ok := any(res).(hyperliquid.ExchangeSubmissionResult); ok && r.State == "rejected" {
			return res, err
		}
		return res, errors.Join(trade.ErrExecutionUncertain, err)
	}
	return res, nil
}

func HyperliquidReceipt(res hyperliquid.ExchangeSubmissionResult, size string, price float64, client *hyperliquid.Client) (trade.LiveExecReceipt, error) {
	if res.State == "rejected" {
		return trade.LiveExecReceipt{}, fmt.Errorf("hyperliquid rejected order (%s): %s", res.State, res.Message)
	}
	if res.OrderID == 0 || (res.State != "ok" && res.State != "filled" && res.State != "resting") {
		return trade.LiveExecReceipt{}, trade.ErrExecutionUncertain
	}
	if px, err := strconv.ParseFloat(res.AvgPrice, 64); err == nil && px > 0 {
		price = px
	}
	r := trade.LiveExecReceipt{VenueOrderID: strconv.FormatUint(res.OrderID, 10), FilledPrice: price, Immediate: res.State == "filled"}
	if r.Immediate {
		qty, e := strconv.ParseFloat(res.FilledSize, 64)
		requested, reqErr := strconv.ParseFloat(size, 64)
		px, pxErr := strconv.ParseFloat(res.AvgPrice, 64)
		if e != nil || reqErr != nil || pxErr != nil || !(px > 0 && qty > 0 && qty <= requested) || math.IsInf(px, 0) || math.IsInf(requested, 0) {
			return trade.LiveExecReceipt{}, trade.ErrExecutionUncertain
		}
		r.Immediate = qty == requested
		if !r.Immediate {
			r.PartialQty = qty
		}
	}
	if client != nil {
		st := client.TransportStats()
		r.ExecTransport = st.LastTransport
		r.ExecLatencyMs = st.LastLatencyMs
	}
	return r, nil
}

// A pending trigger has no numeric ID. Accept only a unique open order
// matching the signed client ID and protection terms. Never replay a batch.
func resolveHLTriggers(intent venuecrypto.HyperliquidBatchOrderIntent, res hyperliquid.BatchOrderSubmissionResult, rows []hyperliquid.OpenOrder) {
	decimal := func(s string) string {
		if strings.Contains(s, ".") {
			return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
		}
		return s
	}
	for i, leg := range intent.Orders {
		st := &res.Statuses[i]
		if i == 0 || st.OrderID != 0 || (st.State != "pending" && st.State != "ok") || leg.Trigger == nil || !leg.Trigger.IsMarket || !leg.ReduceOnly || leg.ClientOrderID == "" {
			continue
		}
		side := "A"
		if leg.IsBuy {
			side = "B"
		}
		kind := map[string]string{"tp": "Take Profit Market", "sl": "Stop Market"}[leg.Trigger.TPSL]
		var match *hyperliquid.OpenOrder
		for j, o := range rows {
			if !strings.EqualFold(o.ClientOrderID, leg.ClientOrderID) {
				continue
			}
			if match != nil {
				match = nil
				break
			}
			match = &rows[j]
		}
		if o := match; o != nil && o.OrderID != 0 && o.Symbol == leg.Asset && o.Side == side && o.ReduceOnly && o.IsTrigger && kind != "" && o.OrderType == kind && decimal(o.Size) == decimal(leg.Size) && decimal(o.TriggerPrice) == decimal(leg.Trigger.TriggerPrice) {
			st.OrderID, st.State = o.OrderID, "resting"
		}
	}
}

func HyperliquidBatchReceipt(intent venuecrypto.HyperliquidBatchOrderIntent, res hyperliquid.BatchOrderSubmissionResult, fallbackPx float64, client *hyperliquid.Client) (trade.LiveExecReceipt, error) {

	if len(intent.Orders) == 0 || len(res.Statuses) != len(intent.Orders) {
		return trade.LiveExecReceipt{}, trade.ErrExecutionUncertain
	}
	r, err := HyperliquidReceipt(res.Statuses[0], intent.Orders[0].Size, fallbackPx, client)
	if err != nil {
		return trade.LiveExecReceipt{}, errors.Join(trade.ErrExecutionUncertain, err)
	}
	r.ExchangeManaged = true
	seen := map[string]bool{r.VenueOrderID: true}
	for i := 1; i < len(res.Statuses); i++ {
		leg, status := intent.Orders[i], res.Statuses[i]
		id := strconv.FormatUint(status.OrderID, 10)
		if status.OrderID == 0 || seen[id] || status.State == "rejected" || status.State == "unknown" {
			return trade.LiveExecReceipt{}, trade.ErrExecutionUncertain
		}
		seen[id] = true
		r.ExtraOrderIDs = append(r.ExtraOrderIDs, id)
		if leg.Trigger != nil {
			switch strings.ToLower(leg.Trigger.TPSL) {
			case "tp":
				r.TPOrderIDs = append(r.TPOrderIDs, id)
			case "sl":
				r.StopOrderID = id
			}
		}
	}
	return r, nil
}
