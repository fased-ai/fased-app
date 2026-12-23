package accounting

import "math"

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
	var cost float64
	for m.Remaining > 1e-12 && len(*book) > 0 && (*book)[0].side != side {
		m.Touched++
		l := &(*book)[0]
		take := math.Min(l.qty, m.Remaining)
		if m.Quantity == 0 {
			m.OpenedMS = l.at
			m.Side = l.side
		}
		share := l.fee * (take / l.qty)
		m.Quantity += take
		cost += take * l.price
		m.Fees += share
		m.Remaining -= take
		l.qty -= take
		l.fee -= share
		if l.qty <= 1e-12 {
			*book = (*book)[1:]
		}
	}
	if m.Quantity > 0 {
		m.Entry = cost / m.Quantity
		m.Fees += fee * (m.Quantity / qty)
	}
	if m.Remaining > 1e-12 && (side == "BUY" || shortable) {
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
	l.price = (l.price*l.qty + price*qty) / (l.qty + qty)
	l.qty += qty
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
	m := Match{Side: side, Quantity: take, Entry: l.price, OpenedMS: l.at, Fees: entryFee + fee*(take/qty), Remaining: qty - take}
	l.qty -= take
	l.fee -= entryFee
	if l.qty <= 1e-12 {
		*l = lot{}
	}
	if flip && m.Remaining > 1e-12 {
		next := "SELL"
		if side == "SELL" {
			next = "BUY"
		}
		a.Open(next, m.Remaining, price, fee*(m.Remaining/qty), at)
	}
	return m
}
