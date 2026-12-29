package tradeexec

import (
	"context"
	"errors"
	"math/big"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/trade"
)

type fillResult struct {
	id, at              int64
	market, symbol, pnl string
	close               bool
}

func recordHLLosses(ctx context.Context, ts *trade.Service, ref trade.VenueOrderRef, user string, batch []hyperliquid.UserFill, names map[string]string) error {
	var results []fillResult
	for _, f := range batch {
		_, _, close, _ := resolveHyperliquidFillAction(f)
		if !close && !isHyperliquidSpotFill(f, f.Coin) && (f.ClosedPnl == "" || strings.Trim(f.ClosedPnl, "0.") == "") {
			continue
		}
		_, symbol := hyperliquidInstrument(f.Coin, names)
		results = append(results, fillResult{f.Tid, f.Time, f.Coin, strings.TrimSuffix(strings.ToUpper(symbol), "-PERP"), f.ClosedPnl, close})
	}
	return recordFillLosses(ctx, ts, ref, user, results)
}

// Match only signed fee postings. The venue remains authoritative for
// realized price P&L. Keep quantity fractions exact through partial closes.
type feeLot struct {
	side     string
	qty, fee *big.Rat
}

func (l *feeLot) take(qty *big.Rat) *big.Rat {
	share := new(big.Rat).Mul(l.fee, qty)
	share.Quo(share, l.qty)
	l.qty.Sub(l.qty, qty)
	l.fee.Sub(l.fee, share)
	return share
}

func executionFee(e trade.Effect) *big.Rat {
	sum := new(big.Rat)
	for _, p := range e.Postings {
		if p.To != "fee" && p.From != "fee" {
			continue
		}
		n, _ := trade.Decimal(p.Units)
		if !isUSDQuoteToken(p.Asset) {
			base, _, _ := strings.Cut(e.Ref.Symbol, "/")
			if !strings.EqualFold(base, p.Asset) {
				return nil
			}
			px, _ := trade.Decimal(e.Price)
			n.Mul(n, px)
		}
		if p.From == "fee" {
			n.Neg(n)
		}
		sum.Add(sum, n)
	}
	return sum
}

// One ledger pass per account batch, including earlier opening fills, even
// when the private stream reconnects and delivers just the closing execution.
func recordFillLosses(ctx context.Context, ts *trade.Service, ref trade.VenueOrderRef, account string, results []fillResult) error {
	if len(results) == 0 {
		return nil
	}
	type key struct {
		id, at int64
		symbol string
	}
	type feeMatch struct {
		amount   *big.Rat
		complete bool
	}
	fees := map[key]feeMatch{}
	symbols := map[string]bool{}
	for _, r := range results {
		fees[key{r.id, r.at, r.symbol}] = feeMatch{}
		symbols[r.symbol] = true
	}
	books := map[string][]feeLot{}
	var gap error
	err := ts.VisitAccountExecutions(ctx, ref, func(e trade.Effect) {
		sym := e.Ref.Symbol
		if !symbols[sym] {
			return
		}
		book := books[sym]
		qty, _ := trade.Decimal(e.Quantity)
		fee := executionFee(e)
		if fee == nil {
			gap = trade.ErrLossReconciliation
			return
		}
		cur := feeLot{e.Side, qty, fee}
		allocated := new(big.Rat)
		closed := false
		for qty.Sign() > 0 && len(book) > 0 && book[0].side != cur.side {
			n := new(big.Rat).Set(qty)
			if book[0].qty.Cmp(n) < 0 {
				n.Set(book[0].qty)
			}
			allocated.Add(allocated, book[0].take(n))
			allocated.Add(allocated, cur.take(n))
			closed = true
			if book[0].qty.Sign() == 0 {
				book = book[1:]
			}
		}
		id, _ := strconv.ParseInt(e.ID, 10, 64)
		k := key{id, e.AtMS, sym}
		if _, wanted := fees[k]; wanted {
			if closed {
				fees[k] = feeMatch{allocated, true}
			} else {
				fees[k] = feeMatch{new(big.Rat).Set(fee), false}
			}
		}
		if qty.Sign() > 0 {
			// Hyperliquid perpetuals use average entry. Lighter and
			// spot allocate opening fees FIFO, matching Journal.
			if len(book) > 0 && ref.Venue == "hyperliquid" && !strings.Contains(sym, "/") {
				book[0].qty.Add(book[0].qty, qty)
				book[0].fee.Add(book[0].fee, fee)
			} else {
				book = append(book, cur)
			}
		}
		books[sym] = book
	})
	if err != nil {
		return err
	}
	for _, r := range results {
		pnl, valid := trade.Decimal(r.pnl)
		if !valid {
			if strings.TrimSpace(r.pnl) != "" {
				gap = trade.ErrLossReconciliation
			}
			continue
		}
		match := fees[key{r.id, r.at, r.symbol}]
		fee := match.amount
		if !match.complete && !r.close && pnl.Sign() == 0 {
			continue
		}
		if fee == nil {
			fee = new(big.Rat)
		}
		netLoss := new(big.Rat).Sub(fee, pnl)
		// A late opening rebate can erase this fill's provisional loss.
		// Never use a gain to offset losses from other fills.
		if netLoss.Sign() < 0 {
			netLoss.SetInt64(0)
		}
		loss, ok := lossUnits(netLoss)
		gross, valid := lossUnits(new(big.Rat).Neg(pnl))
		if !ok || !valid {
			gap = trade.ErrLossReconciliation
			continue
		}
		if loss == 0 && !match.complete {
			continue
		}
		event := trade.ExternalLoss{Venue: ref.Venue, Network: ref.Network, LocalAccount: ref.AccountID, Account: account, Market: r.market, FillID: r.id, OccurredMS: r.at, LossE8: loss, GrossLossE8: gross, PendingEntry: !match.complete}
		if err := ts.ReconcileDailyLoss(ctx, event); err != nil {
			gap = errors.Join(gap, err)
		}
	}
	return gap
}

func lossUnits(value *big.Rat) (int64, bool) {
	scaled := new(big.Rat).Mul(value, big.NewRat(100000000, 1))
	units, err := strconv.ParseInt(scaled.FloatString(0), 10, 64)
	return units, err == nil
}
