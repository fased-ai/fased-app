package trade

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"math/big"
	"time"
)

// PaperPrediction carries millionths of shares and collateral. The receipt
// is the original projection, never a source of authority to spend again.
type PaperPrediction struct {
	ID, Terms, Market, Scope, Token, Outcome, Side, Story, Cluster, Task, Receipt string
	Shares, Cost, Fee                                                             int64
}

func (s *Service) PaperPredictionReceipt(ctx context.Context, id, terms string) (string, error) {
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return "", errors.New("trade store closed")
	}
	var raw, key string
	var retired bool
	err := st.readerDB().QueryRowContext(ctx, "SELECT receipt,terms,retired FROM paper_predictions WHERE id=?", id).Scan(&raw, &key, &retired)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if key != terms || retired {
		return "", errors.New("changed or retired Paper prediction intent")
	}
	return raw, nil
}

func (s *Service) PostPaperPrediction(ctx context.Context, p PaperPrediction) (string, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if raw, e := s.PaperPredictionReceipt(ctx, p.ID, p.Terms); e != nil || raw != "" {
		return raw, e
	}
	if p.ID == "" || p.Terms == "" || p.Market == "" || p.Token == "" || p.Receipt == "" || (p.Outcome != "YES" && p.Outcome != "NO") || (p.Side != "buy" && p.Side != "sell") || p.Shares <= 0 || p.Shares > 1<<53 || p.Cost <= 0 || p.Cost > 250000000000 || p.Fee < 0 || p.Fee > p.Cost {
		return "", ErrRiskRejected
	}
	if stop, _, e := s.isKillHalted(ctx); e != nil || stop {
		return "", ErrRiskRejected
	}
	pol, e := s.refreshPolicyDay(ctx)
	if e != nil {
		return "", e
	}
	buy := p.Side == "buy"
	amount := float64(p.Cost+p.Fee) / 1e6
	if buy {
		u := pol.Simulation.Paper
		ok := !(pol.DrawdownBreakerEnabled && pol.DrawdownTripped) && u.DailyLossUSD < pol.MaxDailyLossUSD && (pol.MaxDailyNotionalUSD == 0 || !exceedsRiskUSD(pol.MaxDailyNotionalUSD, u.DailyNotionalUSD, amount))
		if !permitsExposure(ctx, amount, ok, pol.MaxOrderNotionalUSD) {
			return "", ErrRiskRejected
		}
		if e = s.checkStoryRiskLocked(ctx, pol, "paper", p.Story, p.Cluster, false, amount); e != nil {
			return "", e
		}
	}
	if e = s.store.postPrediction(ctx, p); e != nil {
		return "", e
	}
	s.notifyPaperStateChanged()
	return p.Receipt, nil
}

func (st *store) postPrediction(ctx context.Context, p PaperPrediction) error {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return errors.New("trade store closed")
	}
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	tx, e := st.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	a, e := readPaperAccount(ctx, tx, st.now)
	if e != nil {
		return e
	}
	now := st.now().UTC()
	cost, gross := p.Cost, int64(0)
	if p.Side == "buy" {
		positions, e := readPaperPositions(ctx, tx, "open", -1)
		if e != nil {
			return e
		}
		computePaperAccountSummary(&a, positions)
		if float64(p.Cost+p.Fee)/1e6 > math.Min(a.CashUSD, a.FreeMarginUSD) {
			return ErrRiskRejected
		}
	} else {
		var held, basis int64
		if e = tx.QueryRowContext(ctx, `SELECT coalesce(sum(CASE side WHEN 'buy' THEN shares ELSE -shares END),0),coalesce(sum(basis_delta),0) FROM paper_predictions WHERE retired=0 AND market=? AND scope=? AND token=? AND outcome=?`, p.Market, p.Scope, p.Token, p.Outcome).Scan(&held, &basis); e != nil {
			return e
		}
		if held < p.Shares || basis < 0 {
			return ErrRiskRejected
		}
		// Leave fractional micro-units in inventory until the last sale.
		cost = -new(big.Int).Quo(new(big.Int).Mul(big.NewInt(basis), big.NewInt(p.Shares)), big.NewInt(held)).Int64()
		gross = p.Cost + cost
	}
	if e = requireTradeWrite(tx.ExecContext(ctx, `INSERT INTO paper_predictions(id,terms,receipt,market,scope,token,outcome,side,shares,cost,fee,gross,basis_delta,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.ID, p.Terms, p.Receipt, p.Market, p.Scope, p.Token, p.Outcome, p.Side, p.Shares, p.Cost, p.Fee, gross, cost, now.Unix())); e != nil {
		return e
	}
	a.CashUSD = roundUSD6(a.CashUSD + float64(gross-cost-p.Fee)/1e6)
	a.RealizedPnLUSD = roundUSD6(a.RealizedPnLUSD + float64(gross)/1e6)
	a.TotalFeesUSD = roundUSD6(a.TotalFeesUSD + float64(p.Fee)/1e6)
	a.UpdatedAt = now.Unix()
	if e = (paperWriter{tx}).savePaperAccount(ctx, a); e != nil {
		return e
	}
	plan := OrderPlan{ID: p.ID, Simulated: true, Venue: "polymarket", Symbol: p.Market, Side: p.Side, BotID: p.Task, UpdatedAt: now.Unix()}
	if e = st.commitRiskTx(ctx, tx, plan, nil, p.ID, "prediction", p.Story, p.Cluster, float64(p.Cost+p.Fee)/1e6); e != nil {
		return e
	}
	if p.Fee > gross {
		pol, e := readPolicy(ctx, tx)
		if e != nil {
			return e
		}
		rollPolicyDay(&pol, now.Format(time.DateOnly))
		pol.Simulation.Paper.DailyLossUSD = roundUSD6(pol.Simulation.Paper.DailyLossUSD + float64(p.Fee-gross)/1e6)
		if e = writePolicy(ctx, tx, pol, now); e != nil {
			return e
		}
	}
	// RowsAffected cannot detect a later trigger rewriting the receipt or cash.
	// Verify both after all writes, before acknowledging this intent.
	var intact bool
	e = tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM paper_predictions p JOIN paper_account a ON a.id=1
		WHERE p.id=? AND p.terms=? AND p.receipt=? AND p.retired=0
		  AND p.market=? AND p.scope=? AND p.token=? AND p.outcome=? AND p.side=?
		  AND p.shares=? AND p.cost=? AND p.fee=? AND p.gross=? AND p.basis_delta=? AND p.created_at=?
		  AND a.cash_usd=? AND a.realized_pnl_usd=? AND a.total_fees_usd=?
	)`, p.ID, p.Terms, p.Receipt, p.Market, p.Scope, p.Token, p.Outcome, p.Side,
		p.Shares, p.Cost, p.Fee, gross, cost, now.Unix(), a.CashUSD, a.RealizedPnLUSD, a.TotalFeesUSD).Scan(&intact)
	if e != nil {
		return e
	}
	if !intact {
		return errors.New("inconsistent Paper prediction posting")
	}
	return tx.Commit()
}
