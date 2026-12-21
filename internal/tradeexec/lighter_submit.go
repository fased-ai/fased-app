package tradeexec

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

type LighterSigner interface {
	SignLighterOrder(ctx context.Context, accountID string, intent venuecrypto.LighterOrderIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error)
	SignLighterModify(ctx context.Context, accountID string, intent venuecrypto.LighterModifyIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error)
	SignLighterCancel(ctx context.Context, accountID string, intent venuecrypto.LighterCancelIntent) (venuecrypto.LighterSignedTx, error)
	SignLighterCancelAll(ctx context.Context, accountID string, intent venuecrypto.LighterCancelAllIntent) (venuecrypto.LighterSignedTx, error)
	SignLighterUpdateLeverage(ctx context.Context, accountID string, intent venuecrypto.LighterUpdateLeverageIntent) (venuecrypto.LighterSignedTx, error)
	SignLighterUpdateMargin(ctx context.Context, accountID string, intent venuecrypto.LighterUpdateMarginIntent) (venuecrypto.LighterSignedTx, error)
	SignLighterGroupedOrders(ctx context.Context, accountID string, intent venuecrypto.LighterGroupedOrdersIntent, policy venuecrypto.LighterPolicy) (venuecrypto.LighterSignedTx, error)
}
type LighterTransport interface {
	SendTx(context.Context, uint8, string, bool) (lighter.SendTxResult, error)
	SendTxBatch(context.Context, []uint8, []string) (lighter.SendTxBatchResult, error)
	RecordSubmittedNonce(int64, uint8, int64)
	ResetNonce(int64, uint8)
}

type LighterDispatch struct {
	Signer    LighterSigner
	Client    LighterTransport
	AccountID string
}

type nonceScope struct {
	account int64
	key     uint8
	nonce   int64
}

func (d LighterDispatch) submissionError(n nonceScope, code int32, err error) error {
	if lighter.IsInvalidNonceError(err) {
		d.Client.ResetNonce(n.account, n.key)
		return err
	}
	if code != 0 && code != 200 {
		return err
	}
	return errors.Join(trade.ErrExecutionUncertain, err)
}

func (d LighterDispatch) send(ctx context.Context, n nonceScope, signed venuecrypto.LighterSignedTx, protect bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	result, err := d.Client.SendTx(ctx, signed.TxType, signed.TxInfoJSON, protect)
	if err != nil {
		return "", d.submissionError(n, result.Code, err)
	}
	hash := strings.TrimSpace(result.TxHash)
	if hash == "" {
		return "", trade.ErrExecutionUncertain
	}
	d.Client.RecordSubmittedNonce(n.account, n.key, n.nonce)
	return hash, nil
}

// A transaction hash confirms submission only. Keep the client IDs for
// matching later venue updates, including each attached protection order.
func LighterReceipt(orders []venuecrypto.LighterOrderIntent, hash string, fixture bool) (trade.LiveExecReceipt, error) {
	if len(orders) == 0 || hash == "" {
		return trade.LiveExecReceipt{}, trade.ErrExecutionUncertain
	}
	first := orders[0]
	px, _ := strconv.ParseFloat(first.LimitPriceDecimal, 64)
	r := trade.LiveExecReceipt{VenueOrderID: strconv.FormatInt(first.ClientOrderIndex, 10), FilledPrice: px, TxSignature: hash, ExchangeManaged: len(orders) > 1,
		Immediate: fixture && (first.OrderType == venuecrypto.LighterOrderTypeMarket || first.OrderType == venuecrypto.LighterOrderTypeLimit && first.TimeInForce == venuecrypto.LighterTIFImmediateOrCancel)}
	for _, o := range orders[1:] {
		id := strconv.FormatInt(o.ClientOrderIndex, 10)
		r.ExtraOrderIDs = append(r.ExtraOrderIDs, id)
		switch o.OrderType {
		case venuecrypto.LighterOrderTypeTakeProfit, venuecrypto.LighterOrderTypeTakeProfitLimit:
			r.TPOrderIDs = append(r.TPOrderIDs, id)
		case venuecrypto.LighterOrderTypeStopLoss, venuecrypto.LighterOrderTypeStopLossLimit:
			if r.StopOrderID == "" {
				r.StopOrderID = id
			}
		}
	}
	return r, nil
}
func LighterGroupedReceipt(intent venuecrypto.LighterGroupedOrdersIntent, hash string, fixture bool) (trade.LiveExecReceipt, error) {
	orders := make([]venuecrypto.LighterOrderIntent, len(intent.Orders))
	for i, o := range intent.Orders {
		orders[i] = venuecrypto.LighterOrderIntent{ClientOrderIndex: o.ClientOrderIndex, OrderType: o.OrderType, TimeInForce: o.TimeInForce}
	}
	return LighterReceipt(orders, hash, fixture)
}

func (d LighterDispatch) Order(ctx context.Context, i venuecrypto.LighterOrderIntent, policy venuecrypto.LighterPolicy) (string, error) {
	signed, err := d.Signer.SignLighterOrder(ctx, d.AccountID, i, policy)
	if err != nil {
		return "", err
	}
	return d.send(ctx, nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}, signed, true)
}

func (d LighterDispatch) Modify(ctx context.Context, i venuecrypto.LighterModifyIntent, policy venuecrypto.LighterPolicy) (string, error) {
	signed, err := d.Signer.SignLighterModify(ctx, d.AccountID, i, policy)
	if err != nil {
		return "", err
	}
	return d.send(ctx, nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}, signed, true)
}

func (d LighterDispatch) Cancel(ctx context.Context, i venuecrypto.LighterCancelIntent) (string, error) {
	signed, err := d.Signer.SignLighterCancel(ctx, d.AccountID, i)
	if err != nil {
		return "", err
	}
	return d.send(ctx, nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}, signed, false)
}

func (d LighterDispatch) CancelAll(ctx context.Context, i venuecrypto.LighterCancelAllIntent) (string, error) {
	signed, err := d.Signer.SignLighterCancelAll(ctx, d.AccountID, i)
	if err != nil {
		return "", err
	}
	return d.send(ctx, nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}, signed, true)
}

func (d LighterDispatch) UpdateLeverage(ctx context.Context, i venuecrypto.LighterUpdateLeverageIntent) (string, error) {
	signed, err := d.Signer.SignLighterUpdateLeverage(ctx, d.AccountID, i)
	if err != nil {
		return "", err
	}
	return d.send(ctx, nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}, signed, true)
}

func (d LighterDispatch) UpdateMargin(ctx context.Context, i venuecrypto.LighterUpdateMarginIntent) (string, error) {
	signed, err := d.Signer.SignLighterUpdateMargin(ctx, d.AccountID, i)
	if err != nil {
		return "", err
	}
	return d.send(ctx, nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}, signed, true)
}

func (d LighterDispatch) GroupedOrders(ctx context.Context, i venuecrypto.LighterGroupedOrdersIntent, policy venuecrypto.LighterPolicy) (string, error) {
	signed, err := d.Signer.SignLighterGroupedOrders(ctx, d.AccountID, i, policy)
	if err != nil {
		return "", err
	}
	return d.send(ctx, nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}, signed, true)
}

func (d LighterDispatch) batch(ctx context.Context, scope []nonceScope, sign func(int) (venuecrypto.LighterSignedTx, error)) ([]string, error) {
	if len(scope) == 0 {
		return nil, errors.New("empty Lighter batch")
	}
	n := scope[0]
	for k, item := range scope {
		if n.account != item.account || n.key != item.key || item.nonce != n.nonce+int64(k) {
			return nil, errors.New("inconsistent Lighter nonce range")
		}
	}
	types := make([]uint8, len(scope))
	infos := make([]string, len(scope))
	for k := range scope {
		signed, err := sign(k)
		if err != nil {
			return nil, err
		}
		types[k], infos[k] = signed.TxType, signed.TxInfoJSON
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res, err := d.Client.SendTxBatch(ctx, types, infos)
	if err != nil {
		return nil, d.submissionError(n, res.Code, err)
	}
	if len(res.TxHashes) != len(scope) {
		return nil, trade.ErrExecutionUncertain
	}
	seen := map[string]bool{}
	for _, hash := range res.TxHashes {
		hash = strings.TrimSpace(hash)
		if hash == "" || seen[hash] {
			return nil, trade.ErrExecutionUncertain
		}
		seen[hash] = true
	}
	d.Client.RecordSubmittedNonce(n.account, n.key, scope[len(scope)-1].nonce)
	return res.TxHashes, nil
}

func (d LighterDispatch) BatchOrder(ctx context.Context, intents []venuecrypto.LighterOrderIntent, policy venuecrypto.LighterPolicy) ([]string, error) {
	scope := make([]nonceScope, len(intents))
	for k, i := range intents {
		scope[k] = nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}
	}
	return d.batch(ctx, scope, func(k int) (venuecrypto.LighterSignedTx, error) {
		return d.Signer.SignLighterOrder(ctx, d.AccountID, intents[k], policy)
	})
}

func (d LighterDispatch) BatchCancel(ctx context.Context, intents []venuecrypto.LighterCancelIntent) ([]string, error) {
	scope := make([]nonceScope, len(intents))
	for k, i := range intents {
		scope[k] = nonceScope{i.AccountIndex, i.ApiKeyIndex, i.Nonce}
	}
	return d.batch(ctx, scope, func(k int) (venuecrypto.LighterSignedTx, error) {
		return d.Signer.SignLighterCancel(ctx, d.AccountID, intents[k])
	})
}

// ConfirmLighter checks the authenticated account history once. Missing,
// stale, partial or ambiguous evidence must never unlock a reversal.
func ConfirmLighter(ctx context.Context, r trade.LiveExecReceipt, i venuecrypto.LighterOrderIntent, token string,
	fetch func(context.Context, int64, string, int) ([]lighter.ActiveOrder, error)) trade.LiveExecReceipt {
	if r.VenueOrderID != strconv.FormatInt(i.ClientOrderIndex, 10) || r.TxSignature == "" || token == "" || i.AccountIndex <= 0 || i.ClientOrderIndex <= 0 || i.BaseAmount <= 0 {
		return r
	}
	read, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	orders, err := fetch(read, i.AccountIndex, token, 100)
	if err != nil {
		return r
	}
	var found *lighter.ActiveOrder
	for k := range orders {
		o := &orders[k]
		if o.ClientOrderIndex != i.ClientOrderIndex {
			continue
		}
		if found != nil {
			return r
		}
		found = o
	}
	qty := float64(i.BaseAmount) / math.Pow10(int(i.SizeDecimals))
	if found == nil || found.OrderIndex <= 0 || found.MarketID != i.MarketIndex || found.IsAsk != (i.IsAsk == 1) || found.ReduceOnly != (i.ReduceOnly == 1) ||
		found.Status != "filled" || found.InitialBaseAmount != qty || found.RemainingBaseAmount != 0 || found.FilledBaseAmount != qty {
		return r
	}
	r.Immediate = true
	r.VenueOrderID = strconv.FormatInt(found.OrderIndex, 10)
	return r
}
