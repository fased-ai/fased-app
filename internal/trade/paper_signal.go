package trade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// PaperExitRule is the complete input accepted from an owner. The server
// supplies the observation, account, side, quote and exact reducible quantity.
type PaperExitRule struct {
	RunID         string  `json:"runId"`
	PositionID    string  `json:"positionId"`
	MaxUSD        float64 `json:"maxUsd"`
	MinConfidence float64 `json:"minConfidence"`
	Review        string  `json:"review,omitempty"`
}

type PaperCitation struct {
	Source   string `json:"source"`
	ID       string `json:"id"`
	Observed int64  `json:"observedAt"`
}
type PaperSignal struct {
	Policy     string          `json:"policy"`
	ResultHash string          `json:"resultHash"`
	Node       string          `json:"node"`
	Account    string          `json:"account"`
	Model      string          `json:"model"`
	Venue      string          `json:"venue,omitempty"`
	Symbol     string          `json:"symbol,omitempty"`
	Direction  string          `json:"direction"`
	Confidence float64         `json:"confidence"`
	Expires    int64           `json:"expiresAt"`
	Citations  []PaperCitation `json:"citations"`
}
type PaperExitReceipt struct {
	PaperExitRule
	TaskID   string      `json:"taskId"`
	Signal   PaperSignal `json:"signal"`
	Venue    string      `json:"venue"`
	Symbol   string      `json:"symbol"`
	Side     string      `json:"side"`
	Quantity float64     `json:"quantity"`
	Entry    float64     `json:"entry"`
	Opened   int64       `json:"openedAt"`
	Market   PaperReview `json:"market"`
	TotalUSD float64     `json:"totalUsd"`
	FillID   string      `json:"fillId,omitempty"`
	Pending  bool        `json:"pending,omitempty"`
}

func (st *store) paperExitReceipt(ctx context.Context, id string, rule PaperExitRule) (r PaperExitReceipt, err error) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return r, errors.New("trade store closed")
	}
	var raw string
	var pending bool
	err = st.readerDB().QueryRowContext(ctx, `SELECT e.receipt,coalesce(f.task_pending,0) FROM paper_signal_exits e LEFT JOIN paper_fills f ON f.id=e.fill_id WHERE e.run_id=?`, rule.RunID).Scan(&raw, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if json.Unmarshal([]byte(raw), &r) != nil || r.TaskID != id || (rule.PositionID != "" && (rule.PositionID != r.PositionID || rule.MaxUSD != r.MaxUSD || rule.MinConfidence != r.MinConfidence)) || rule.Review != "" && rule.Review != r.Review {
		return PaperExitReceipt{}, errors.New("review does not match the recorded Paper exit")
	}
	r.Pending = pending
	return r, nil
}

// ReviewSignalExit never dispatches a venue order. A missing review is a
// preview. A missing position is a read of an earlier committed receipt.
func (s *Service) ReviewSignalExit(ctx context.Context, id string, rule PaperExitRule, pin func(func(context.Context, PaperSignal) error) error) (PaperExitReceipt, error) {
	var r PaperExitReceipt
	if id == "" || rule.RunID == "" {
		return r, errors.New("select a scheduled run")
	}
	prior, err := s.store.paperExitReceipt(ctx, id, rule)
	if err != nil || prior.FillID != "" || rule.PositionID == "" {
		return prior, err
	}
	if pin == nil || !isFinitePositive(rule.MaxUSD) || !isFinitePositive(rule.MinConfidence) || rule.MinConfidence < 0.5 || rule.MinConfidence > 1 || s.cfg.OnPaperPositionClosed == nil {
		return r, errors.New("review the Paper cap, confidence and Journal")
	}
	pos, ok, err := s.store.getPaperPosition(ctx, rule.PositionID)
	if err != nil {
		return r, err
	}
	if !ok || pos.Status != "open" || pos.TaskID != "" || isSpotPaperMarket(pos.Venue, pos.Symbol) || !isFinitePositive(pos.Quantity) {
		return r, errors.New("select an open manual Paper perpetual")
	}
	req := OrderRequest{AccountID: "paper", ExecutionMode: ExecutionModePaper, Strategy: StrategyMarket, ReduceOnly: true, Side: oppositeSide(pos.Side), Venue: pos.Venue, Symbol: pos.Symbol, Interval: "1m", Quantity: pos.Quantity}
	bars, err := s.readCandles(ctx, req.Venue, req.Symbol, req.Interval, 64)
	if err != nil {
		return r, err
	}

	var filled paperFillResult
	s.opMu.Lock()
	err = func() error {
		defer s.opMu.Unlock()
		s.flushDirtyPaperMarksLocked(ctx)
		open, err := s.store.openPaperPositions(ctx)
		if err != nil {
			return err
		}
		matches := 0
		for _, p := range open {
			if p.Venue == pos.Venue && s.paperSymbolMatches(pos.Venue, p.Symbol, pos.Symbol) {
				if p.ID != pos.ID || p.TaskID != "" || p.Side != pos.Side || p.Quantity != pos.Quantity || p.EntryPrice != pos.EntryPrice {
					return errors.New("Paper position changed")
				}
				matches++
			}
		}
		if matches != 1 {
			return errors.New("review the open Paper position again")
		}
		plans, err := s.store.activePlans(ctx)
		if err != nil {
			return err
		}
		for _, p := range plans {
			if p.ExecutionMode == ExecutionModePaper && p.Venue == pos.Venue && s.paperSymbolMatches(pos.Venue, p.Symbol, pos.Symbol) {
				return errors.New("resolve pending Paper plans first")
			}
		}
		market, err := s.paperSnapshot(ctx, req, bars)
		if err != nil {
			return err
		}
		pol, _, err := s.orderRiskLocked(ctx, submitOrderPreflight{req: req, notional: pos.Quantity * market.Quote}, false)
		if err != nil {
			return err
		}
		acc, err := s.store.getPaperAccount(ctx)
		if err != nil {
			return err
		}
		return pin(func(ctx context.Context, sig PaperSignal) error {
			against := sig.Direction == "negative" && pos.Side == SideBuy || sig.Direction == "positive" && pos.Side == SideSell
			sameMarket := sig.Symbol == "" || strings.EqualFold(sig.Symbol, pos.Symbol) && strings.EqualFold(sig.Venue, pos.Venue)
			if !against || !sameMarket || sig.Expires <= s.now().Unix() || len(sig.Citations) == 0 ||
				!isFinitePositive(sig.Confidence) || sig.Confidence > 1 || sig.Confidence < rule.MinConfidence {
				return errors.New("signal does not qualify for this Paper exit")
			}
			r = PaperExitReceipt{PaperExitRule: rule, TaskID: id, Signal: sig, Venue: pos.Venue, Symbol: pos.Symbol, Side: req.Side, Quantity: pos.Quantity, Entry: pos.EntryPrice, Opened: pos.OpenedAt, Market: market}
			return s.persistSignalExit(ctx, &r, acc, open, pol, &filled)
		})
	}()
	if err != nil {
		return PaperExitReceipt{}, err
	}
	if r.FillID != "" {
		s.store.notifyMutated()
		s.dispatchPaperSideEffects(ctx, filled.ClosedPositions, filled.Alerts, filled.Fills)
		return s.store.paperExitReceipt(ctx, id, rule)
	}
	return r, nil
}

// Use the same simulated fill calculation for preview and commit. Preview
// rolls back. The receipt, cash, daily loss, position and durable Journal
// handoff become visible in one transaction, even after an interrupted reply.
func (s *Service) persistSignalExit(ctx context.Context, r *PaperExitReceipt, acc PaperAccount, open []PaperPosition, pol RiskPolicy, filled *paperFillResult) error {
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return errors.New("trade store closed")
	}
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	citations, err := json.Marshal(r.Signal.Citations)
	if err != nil {
		return err
	}
	key := fmt.Sprintf("%x", sha256.Sum256(citations))
	var used bool
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM paper_signal_exits WHERE evidence=? OR run_id=? OR position_id=?)", key, r.RunID, r.PositionID).Scan(&used); err != nil {
		return err
	}
	if used {
		return errors.New("Paper evidence already used")
	}
	f, err := s.applyPaperFill(ctx, paperWriter{tx}, paperFillSpec{Venue: r.Venue, Symbol: r.Symbol, Quantity: r.Quantity, Side: r.Side, Strategy: StrategyMarket, RefPrice: r.Market.Quote, ReduceOnly: true, Note: "Paper signal " + r.RunID}, acc, open, s.now().Unix())
	if err != nil {
		return err
	}
	if len(f.Fills) != 1 || len(f.ClosedPositions) != 1 || f.PositionID != r.PositionID || f.FilledQty != r.Quantity || f.ClosedPositions[0].Pos.Status != "closed" {
		return errors.New("expected a single full reduction")
	}
	r.TotalUSD = max(r.Quantity*r.Market.Quote, f.Fills[0].NotionalUSD) + f.FeeUSD
	if !isFinitePositive(r.TotalUSD) || r.TotalUSD > min(r.MaxUSD, r.Market.MaxOrder) {
		return errors.New("Paper reduction exceeds the USD cap")
	}
	confirm := r.Review
	r.Review = ""
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	r.Review = fmt.Sprintf("%x", sha256.Sum256(raw))
	if confirm == "" {
		return nil
	}
	if confirm != r.Review {
		return errors.New("Paper review changed, preview again")
	}
	r.FillID = f.Fills[0].ID
	raw, err = json.Marshal(r)
	if err != nil {
		return err
	}
	if err = requireTradeWrite(tx.ExecContext(ctx, "INSERT INTO paper_signal_exits(run_id,evidence,position_id,fill_id,receipt) VALUES(?,?,?,?,?)", r.RunID, key, r.PositionID, r.FillID, string(raw))); err != nil {
		return err
	}
	if f.LossDelta > 0 {
		pol.Simulation.Paper.DailyLossUSD = roundUSD6(pol.Simulation.Paper.DailyLossUSD + f.LossDelta)
		if err = writePolicy(ctx, tx, pol, s.now()); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if now := s.now().Unix(); now >= r.Signal.Expires || now-r.Market.Bar > 120 {
		return errors.New("expired Paper review")
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	*filled = f
	return nil
}
