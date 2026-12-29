package tradeexec

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/accounting"
	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeaccounts"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

func HyperliquidFill(ref trade.VenueOrderRef, f hyperliquid.UserFill) (trade.Effect, bool) {
	if f.Tid <= 0 || f.Oid == 0 || f.Time <= 0 || f.Coin == "" {
		return trade.Effect{}, false
	}
	ref.OrderID = strconv.FormatUint(f.Oid, 10)
	ref.Symbol = f.Coin
	e := trade.Effect{Ref: ref, ID: strconv.FormatInt(f.Tid, 10), Price: f.Px, Quantity: f.Sz, AtMS: f.Time}
	switch strings.ToLower(f.Side) {
	case "b", "buy":
		e.Side = trade.SideBuy
	case "a", "sell":
		e.Side = trade.SideSell
	default:
		return trade.Effect{}, false
	}
	if f.Fee != "" {
		fee, ok := trade.Decimal(f.Fee)
		if !ok || fee.Sign() != 0 && strings.TrimSpace(f.FeeToken) == "" {
			return trade.Effect{}, false
		}
		accounting.Post(&e, f.FeeToken, f.Fee, "fee")
	}
	return postVenueFill(e)
}

// Perpetuals change exposure. Only spot pairs exchange inventory.
func postVenueFill(e trade.Effect) (trade.Effect, bool) {
	if !strings.Contains(e.Ref.Symbol, "/") {
		return e, true
	}
	base, quote, pair := tradeaccounts.SpotPair(e.Ref.Symbol)
	q, ok := trade.Decimal(e.Quantity)
	px, valid := trade.Decimal(e.Price)
	if !pair || !ok || !valid || q.Sign() <= 0 || px.Sign() <= 0 {
		return trade.Effect{}, false
	}
	size := strings.TrimPrefix(e.Quantity, "+")
	value := exactUnits(q.Mul(q, px), len(e.Quantity)+len(e.Price))
	if e.Side == trade.SideBuy {
		size = "-" + size
	} else {
		value = "-" + value
	}
	accounting.Post(&e, base, size, "venue")
	accounting.Post(&e, quote, value, "venue")
	return e, true
}

func exactUnits(n *big.Rat, scale int) string {
	return strings.TrimRight(strings.TrimRight(n.FloatString(scale), "0"), ".")
}

func LighterFill(account, network string, index int64, t lighter.AccountTrade) (trade.Effect, bool) {
	buy, sell := t.BidAccountID == index, t.AskAccountID == index
	if index <= 0 || buy == sell || t.TradeID <= 0 || t.TimestampMs <= 0 || t.Symbol == "" {
		return trade.Effect{}, false
	}
	id, side := t.AskOrderID, trade.SideSell
	if buy {
		id, side = t.BidOrderID, trade.SideBuy
	}
	if id <= 0 {
		return trade.Effect{}, false
	}
	decimal := func(raw string, n float64) string {
		if raw != "" {
			return raw
		}
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	ref := trade.VenueOrderRef{Venue: "lighter", Network: network, AccountID: "venue:" + account, AccountIndex: index, Symbol: t.Symbol, OrderID: strconv.FormatInt(id, 10)}
	e := trade.Effect{Ref: ref, ID: strconv.FormatInt(t.TradeID, 10), Price: decimal(t.PriceText, t.Price), Quantity: decimal(t.SizeText, t.Size), AtMS: t.TimestampMs, Side: side}
	rawRate := t.TakerFeeText
	if sell == t.IsMakerAsk {
		rawRate = t.MakerFeeText
	}
	rate := decimal(rawRate, lighterFeeRate(t, sell))
	fee, ok := trade.Decimal(rate)
	if !ok {
		return trade.Effect{}, false
	}
	if fee.Sign() != 0 {
		amount := decimal(t.USDText, t.USDAmount)
		usd, ok := trade.Decimal(amount)
		if t.USDText == "" && (t.USDAmount == 0 || t.SizeText != "") {
			// A missing provider notional may have been estimated for display.
			// Compute it directly from the exact execution units.
			q, qOK := trade.Decimal(e.Quantity)
			px, pxOK := trade.Decimal(e.Price)
			if !qOK || !pxOK {
				return trade.Effect{}, false
			}
			usd = q.Mul(q, px)
			amount = e.Quantity + e.Price
			ok = true
		}
		if !ok || usd.Sign() <= 0 {
			return trade.Effect{}, false
		}
		fee.Mul(fee, usd).Quo(fee, big.NewRat(int64(venuecrypto.LighterFeeTick), 1))
		accounting.Post(&e, "USD", exactUnits(fee, len(amount)+len(rate)+6), "fee")
	}
	return postVenueFill(e)
}

// Stream and scoped history use identical fill identities. An order status
// can advance progress, but never creates an individual execution.
func ReconcileHLFills(ctx context.Context, ts *trade.Service, ref trade.VenueOrderRef, fills []hyperliquid.UserFill, names map[string]string) error {
	var events []trade.Effect
	var gap error
	for _, f := range fills {
		_, f.Coin = hyperliquidInstrument(f.Coin, names)
		// A stream alias and its resolved pair would produce different effect
		// keys. Wait for the scoped history lookup before posting this fill.
		if strings.HasPrefix(f.Coin, "@") {
			gap = trade.ErrExecutionUncertain
			continue
		}
		if e, ok := HyperliquidFill(ref, f); ok {
			events = append(events, e)
		} else if f.Oid > 0 && f.Tid > 0 {
			gap = trade.ErrExecutionUncertain
		}
	}
	return errors.Join(gap, ts.ReconcileFills(ctx, events))
}

func ReconcileLighterFills(ctx context.Context, ts *trade.Service, id, network string, index int64, fills []lighter.AccountTrade, names map[int64]string) error {
	var events []trade.Effect
	var gap error
	var results []fillResult
	for _, f := range fills {
		if (f.BidAccountID == index) == (f.AskAccountID == index) {
			continue
		}
		name := names[f.MarketID]
		f.Symbol = lighterInstrument(f.Symbol, name)
		if name != "" && !strings.EqualFold(name, f.Symbol) {
			gap = trade.ErrExecutionUncertain
			continue
		}
		if e, ok := LighterFill(id, network, index, f); ok && f.MarketID >= 0 {
			pnl := f.AskAccountPnL
			if f.BidAccountID == index {
				pnl = f.BidAccountPnL
			}
			results = append(results, fillResult{f.TradeID, f.TimestampMs, strconv.FormatInt(f.MarketID, 10), strings.ToUpper(f.Symbol), pnl, false})
			events = append(events, e)
		} else if f.TradeID > 0 {
			gap = trade.ErrExecutionUncertain
		}
	}
	if err := ts.ReconcileFills(ctx, events); err != nil {
		return errors.Join(gap, err)
	}
	if len(events) == 0 {
		return gap
	}
	return errors.Join(gap, recordFillLosses(ctx, ts, events[0].Ref, strconv.FormatInt(index, 10), results))
}

// ParseDecimalToAtomic parses a positive decimal string into an exact atomic integer string.
func ParseDecimalToAtomic(amountStr string, decimals int) (string, error) {
	trimmed := strings.TrimSpace(amountStr)
	if trimmed == "" || decimals < 0 || decimals > 18 {
		return "", errors.New("invalid token amount or decimals")
	}
	if strings.ContainsAny(trimmed, "+-eE \t\r\n") {
		return "", errors.New("amount must be a plain positive decimal string")
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) > 2 {
		return "", errors.New("invalid decimal format")
	}
	intPart := parts[0]
	fracPart := ""
	if len(parts) == 2 {
		fracPart = parts[1]
	}
	if intPart == "" && fracPart == "" {
		return "", errors.New("amount is required")
	}
	for _, r := range intPart {
		if r < '0' || r > '9' {
			return "", errors.New("invalid integer digits in amount")
		}
	}
	for _, r := range fracPart {
		if r < '0' || r > '9' {
			return "", errors.New("invalid fractional digits in amount")
		}
	}
	if len(intPart) > 18 {
		return "", errors.New("amount integer part is too large")
	}
	if len(fracPart) > decimals {
		return "", fmt.Errorf("amount exceeds token precision (%d decimals)", decimals)
	}
	if intPart == "" {
		intPart = "0"
	}
	fracPadded := fracPart + strings.Repeat("0", decimals-len(fracPart))
	combined := strings.TrimLeft(intPart+fracPadded, "0")
	if combined == "" {
		return "", errors.New("amount must be greater than zero")
	}
	return combined, nil
}

func lighterFeeRate(t lighter.AccountTrade, sell bool) float64 {
	if sell == t.IsMakerAsk {
		return t.MakerFee
	}
	return t.TakerFee
}

// lighterJournalSide returns no side for an unrelated fill or self-trade.
func lighterJournalSide(t lighter.AccountTrade, account int64) (string, float64) {
	buy, sell := t.BidAccountID == account, t.AskAccountID == account
	if buy == sell || account <= 0 {
		return "", 0
	}
	side := "BUY"
	if sell {
		side = "SELL"
	}
	notional := t.USDAmount
	if notional <= 0 {
		notional = t.Price * t.Size
	}
	fee := 0.0
	if rate := lighterFeeRate(t, sell); rate != 0 && notional > 0 {
		fee = notional * (rate / float64(venuecrypto.LighterFeeTick))
	}
	return side, fee
}

func hyperliquidInstrument(coin string, names map[string]string) (string, string) {
	code := strings.ToUpper(strings.TrimSpace(coin))
	if name := names[code]; name != "" {
		return code, name
	}
	return code, code
}

func lighterInstrument(symbol, name string) string {
	if symbol == "" || strings.HasPrefix(symbol, "MARKET_") {
		return name
	}
	return symbol
}
