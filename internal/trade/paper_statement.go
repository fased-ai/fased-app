package trade

import (
	"context"
	"database/sql"
	"errors"
	"math"
)

// PaperStatement is a read-only projection of this simulation since reset.
// Cash uses microdollars. A discrepancy is evidence, never a balance change.
type PaperStatement struct {
	Opening    float64         `json:"openingUsd"`
	Closing    float64         `json:"closingUsd"`
	Calculated float64         `json:"calculatedUsd"`
	Rows       []PaperMovement `json:"rows"`
	Issues     []string        `json:"issues,omitempty"`
}

type PaperMovement struct {
	ID         string  `json:"id"`
	Time       int64   `json:"time"`
	Kind       string  `json:"kind"`
	Position   string  `json:"position,omitempty"`
	Venue      string  `json:"venue,omitempty"`
	Symbol     string  `json:"symbol,omitempty"`
	Side       string  `json:"side,omitempty"`
	Quantity   float64 `json:"quantity,omitempty"`
	Price      float64 `json:"price,omitempty"`
	Remaining  float64 `json:"remaining"`
	Basis      float64 `json:"basis,omitempty"`
	Gross      float64 `json:"grossUsd"`
	Fee        float64 `json:"feeUsd"`
	Cash       float64 `json:"cashChangeUsd"`
	Difference float64 `json:"unpostedDifferenceUsd,omitempty"`
	Issue      string  `json:"issue,omitempty"`
}

func (s *Service) PaperStatement(ctx context.Context) (PaperStatement, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.paperStatementLocked(ctx)
}

func (s *Service) paperStatementLocked(ctx context.Context) (PaperStatement, error) {
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	var a PaperStatement
	if st.closed {
		return a, errors.New("trade store closed")
	}
	tx, err := st.readerDB().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return a, err
	}
	defer tx.Rollback()
	var gross, fees, funding float64
	err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT previous FROM paper_capital_changes ORDER BY id LIMIT 1),initial_capital_usd),
 cash_usd,realized_pnl_usd,total_fees_usd,total_funding_usd FROM paper_account WHERE id=1`).Scan(&a.Opening, &a.Closing, &gross, &fees, &funding)
	if err != nil {
		return a, err
	}
	// Source insertion order breaks same-second ties. Random fill IDs cannot.
	rows, err := tx.QueryContext(ctx, `SELECT * FROM (
 SELECT created_at,rowid AS seq,id,position_id,venue,symbol,side,quantity,price,realized_pnl_usd,fee_usd,0 AS movement,'fill' AS kind,liquidity,reduce_only FROM paper_fills
 UNION ALL SELECT created_at,rowid,id,token,'polymarket',market,side,shares/1e6,1.0*cost/shares,gross/1e6,fee/1e6,-basis_delta/1e6,'prediction','',0 FROM paper_predictions WHERE retired=0
 UNION ALL SELECT created_at,rowid,id,position_id,venue,symbol,side,0,0,0,0,payment_usd,'funding','',0 FROM paper_funding
 UNION ALL SELECT created_at,id,'capital-'||id,'','','','',0,0,0,0,capital-previous,'capital','',0 FROM paper_capital_changes
 ) ORDER BY created_at,kind,seq LIMIT 10001`)
	if err != nil {
		return a, err
	}
	defer rows.Close()
	type lot struct {
		side       string
		qty, basis float64
	}
	lots := map[string]lot{}
	var g, f, h, flows, count int64
	micros := func(v float64) int64 { return int64(math.Round(v * 1e6)) }
	for rows.Next() {
		if len(a.Rows) >= 10000 {
			return PaperStatement{}, errors.New("Paper statement exceeds the export limit")
		}
		var r PaperMovement
		var seq int64
		var liquidity string
		var reduceOnly bool
		if err = rows.Scan(&r.Time, &seq, &r.ID, &r.Position, &r.Venue, &r.Symbol, &r.Side, &r.Quantity, &r.Price, &r.Gross, &r.Fee, &r.Cash, &r.Kind, &liquidity, &reduceOnly); err != nil {
			return a, err
		}
		l := lots[r.Position]
		switch r.Kind {
		case "prediction":
			flows += micros(r.Cash)
			g += micros(r.Gross)
			f += micros(r.Fee)
			r.Cash = roundUSD6(r.Cash + r.Gross - r.Fee)
		case "capital":
			r.Cash = roundUSD6(r.Cash)
			flows += micros(r.Cash)
		case "funding":
			h += micros(r.Cash)
		case "fill":
			count++
			g += micros(r.Gross)
			f += micros(r.Fee)
			r.Cash = roundUSD6(r.Gross - r.Fee)
			if l.side == "" && (reduceOnly || r.Gross != 0) {
				r.Issue = "Missing basis"
				r.Kind = "reduce"
			} else if l.side == "" || l.side == r.Side {
				r.Kind = "open"
				if l.qty > 0 {
					r.Kind = "add"
					l.basis = (l.basis*l.qty + r.Price*r.Quantity) / (l.qty + r.Quantity)
				} else {
					l.basis = r.Price
				}
				l.side = r.Side
				l.qty += r.Quantity
			} else {
				r.Kind = "reduce"
				if r.Quantity > l.qty+1e-12 {
					r.Issue = "Missing basis"
				} else if liquidity != "liquidation" {
					r.Difference = roundUSD6(pricePnL(l.side, r.Quantity, l.basis, r.Price) - r.Gross)
					if r.Difference != 0 {
						r.Issue = "Check recorded P&L"
					}
				}
				l.qty -= r.Quantity
				if math.Abs(l.qty) < 1e-12 {
					r.Kind = "close"
					l.qty = 0
				}
			}
			lots[r.Position] = l
		}
		r.Basis, r.Remaining = l.basis, l.qty
		a.Rows = append(a.Rows, r)
	}
	if err = rows.Err(); err != nil {
		return a, err
	}
	a.Calculated = float64(micros(a.Opening)+flows+g-f+h) / 1e6
	if count >= 2000 || g != micros(gross) || f != micros(fees) || h != micros(funding) || a.Calculated != a.Closing {
		a.Issues = append(a.Issues, "Check retained history and cash totals")
	}
	positions, err := tx.QueryContext(ctx, `SELECT id,side,quantity FROM paper_positions WHERE status='open'`)
	if err != nil {
		return a, err
	}
	defer positions.Close()
	for positions.Next() {
		var id, side string
		var qty float64
		if err = positions.Scan(&id, &side, &qty); err != nil {
			return a, err
		}
		l := lots[id]
		if l.side != side || math.Abs(l.qty-qty) > 1e-12 {
			a.Issues = append(a.Issues, "Missing lot history for "+id)
		}
		delete(lots, id)
	}
	for id, l := range lots {
		if l.qty != 0 {
			a.Issues = append(a.Issues, "Unmatched lot "+id)
		}
	}
	return a, positions.Err()
}
