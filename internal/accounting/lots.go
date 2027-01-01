package accounting

import (
	"math"
	"math/big"
	"strconv"
)

// Combine the decimal quantities from fills. A fixed epsilon loses small
// lots, while binary subtraction alone can invent a reversal at zero.
func lotSum(a, b float64) float64 {
	if a == 0 {
		return b
	}
	if b == 0 || a == -b {
		return a + b
	}
	x, _ := new(big.Rat).SetString(strconv.FormatFloat(a, 'g', -1, 64))
	y, _ := new(big.Rat).SetString(strconv.FormatFloat(b, 'g', -1, 64))
	v, _ := x.Add(x, y).Float64()
	return v
}

// Anchor on the larger lot. This avoids overflowing price*quantity
// and preserves the contribution of a small, high-priced lot.
func lotBasis(base, qty, price, add, total float64) float64 {
	if qty == 0 {
		return price
	}
	if add > qty {
		base, price, add = price, base, qty
	}
	return base + (price-base)*(add/total)
}

// Lots belongs to one account, environment and instrument. Trade direction
// determines whether a fill closes inventory or starts a new lot.
type Lots []lot
type lot struct {
	side            string
	qty, price, fee float64
	at              int64
}
type Match struct {
	Touched                          int
	Side                             string
	Quantity, Entry, Fees, Remaining float64
	OpenedMS                         int64
}

// Gross uses the actual inventory side. Importers may keep separate long
// and short queues even when both store positive quantities.
func (m Match) Gross(exit float64) float64 {
	if m.Side == "SELL" {
		return (m.Entry - exit) * m.Quantity
	}
	return (exit - m.Entry) * m.Quantity
}

func validFill(side string, qty, price, fee float64) bool {
	return !((side != "BUY" && side != "SELL") || qty <= 0 || price <= 0 || math.IsNaN(qty) || math.IsInf(qty, 0) || math.IsNaN(price) || math.IsInf(price, 0) || math.IsNaN(fee) || math.IsInf(fee, 0))
}

// Apply consumes FIFO inventory and allocates signed fees once. Perpetual
// trades may reverse. Cash sales cannot open a speculative short.
func (book *Lots) Apply(side string, qty, price, fee float64, at int64, shortable bool) Match {
	m := Match{Remaining: qty}
	if !validFill(side, qty, price, fee) {
		return m
	}
	for m.Remaining > 0 && len(*book) > 0 && (*book)[0].side != side {
		m.Touched++
		l := &(*book)[0]
		take := math.Min(l.qty, m.Remaining)
		if m.Quantity == 0 {
			m.OpenedMS = l.at
			m.Side = l.side
		}
		share := l.fee * (take / l.qty)
		total := lotSum(m.Quantity, take)
		m.Entry = lotBasis(m.Entry, m.Quantity, l.price, take, total)
		m.Quantity = total
		m.Fees += share
		m.Remaining = lotSum(m.Remaining, -take)
		l.qty = lotSum(l.qty, -take)
		l.fee -= share
		if l.qty <= 0 {
			*book = (*book)[1:]
		}
	}
	if m.Quantity > 0 {
		m.Fees += fee * (m.Quantity / qty)
	}
	if m.Remaining > 0 && (side == "BUY" || shortable) {
		*book = append(*book, lot{side, m.Remaining, price, fee * (m.Remaining / qty), at})
	}
	return m
}

// AverageLot keeps a venue's net position at its weighted entry price.
// Realized gross P&L remains the venue's observation.
type AverageLot struct{ position lot }

func (a *AverageLot) Open(side string, qty, price, fee float64, at int64) {
	if !validFill(side, qty, price, fee) {
		return
	}
	l := &a.position
	if l.side != side || l.qty == 0 {
		*l = lot{side, qty, price, fee, at}
		return
	}
	total := lotSum(l.qty, qty)
	if math.IsInf(total, 0) || math.IsInf(l.fee+fee, 0) {
		return
	}
	l.price = lotBasis(l.price, l.qty, price, qty, total)
	l.qty = total
	l.fee += fee
}

func (a *AverageLot) Close(side string, qty, price, fee float64, at int64, flip bool) Match {
	if !validFill(side, qty, price, fee) {
		return Match{}
	}
	l := &a.position
	if l.side != side || l.qty == 0 {
		return Match{Remaining: qty}
	}
	take := math.Min(qty, l.qty)
	entryFee := l.fee * (take / l.qty)
	m := Match{Side: side, Quantity: take, Entry: l.price, OpenedMS: l.at, Fees: entryFee + fee*(take/qty), Remaining: lotSum(qty, -take)}
	l.qty = lotSum(l.qty, -take)
	l.fee -= entryFee
	if l.qty <= 0 {
		*l = lot{}
	}
	if flip && m.Remaining > 0 {
		next := "SELL"
		if side == "SELL" {
			next = "BUY"
		}
		a.Open(next, m.Remaining, price, fee*(m.Remaining/qty), at)
	}
	return m
}
