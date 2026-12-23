package trade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/onchain"
	"strings"
)

// SwapBounds stores the reviewed mints and exact input and minimum output.
type SwapBounds struct {
	Input   string `json:"input"`
	Output  string `json:"output"`
	Amount  string `json:"amount"`
	Minimum string `json:"minimum"`
}

func (b SwapBounds) Valid() bool {
	n, ok := Decimal(b.Amount)
	min, valid := Decimal(b.Minimum)
	return b.Input != "" && b.Output != "" && b.Input != b.Output && ok && valid && n.Sign() > 0 && min.Sign() > 0
}

// CustodyReceipt is a projection of a terminal signer ledger entry.
// A broadcast signature alone is never evidence of execution.
type CustodyReceipt struct {
	Wallet, Cluster, Entry, Signature, Status string
}

func (s *Service) ReconcileCustody(ctx context.Context, c CustodyReceipt) error {
	if c.Wallet == "" || c.Cluster == "" || c.Entry == "" || c.Signature == "" || (c.Status != StatusFilled && c.Status != StatusCancelled) {
		return ErrExecutionUncertain
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	changed := false
	held := false
	err := s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT payload_json FROM trade_plans WHERE status=? AND venue IN ('solana','onchain') AND json_extract(payload_json,'$.txSignature')=?
 UNION ALL SELECT t.payload_json FROM solana_triggers t JOIN trade_reservations r ON r.id='trigger:'||t.id AND r.kind='trigger' AND r.account=t.wallet_id WHERE t.wallet_id=? AND t.status=? AND json_extract(t.payload_json,'$.lastTxSignature')=?`, StatusActive, c.Signature, c.Wallet, TriggerStatusPaused, c.Signature)
		if err != nil {
			return err
		}
		defer rows.Close()
		var plan OrderPlan
		var trigger SolanaTrigger
		for rows.Next() {
			var data string
			if err := rows.Scan(&data); err != nil {
				return err
			}
			var p OrderPlan
			if err := json.Unmarshal([]byte(data), &p); err != nil {
				return err
			}
			if p.AccountID != "" {
				if p.Simulated || p.ExecutionMode != ExecutionModeLive || strings.TrimPrefix(p.AccountID, "@") != "wallet:"+c.Wallet || p.ExecutionNetwork != c.Cluster || p.VenueOrderID != c.Entry || p.TxSignature != c.Signature {
					continue
				}
				if plan.ID != "" || trigger.ID != "" {
					return ErrExecutionUncertain
				}
				plan = p
			} else {
				var tr SolanaTrigger
				if err := json.Unmarshal([]byte(data), &tr); err != nil {
					return err
				}
				if tr.WalletID != c.Wallet || tr.Cluster != c.Cluster || tr.LastTxSignature != c.Signature {
					continue
				}
				if plan.ID != "" || trigger.ID != "" {
					return ErrExecutionUncertain
				}
				trigger = tr
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		now := s.now().Unix()
		if plan.ID != "" {
			if c.Status == StatusFilled {
				if plan.Swap == nil || !plan.Swap.Valid() || plan.Strategy != StrategyMarket || (plan.Side != SideBuy && plan.Side != SideSell) {
					return ErrExecutionUncertain
				}
				ev, err := swapEvidence(ctx, tx, c, plan.CreatedAt)
				if err != nil {
					return err
				}
				b := plan.Swap
				credit, err := ev.SwapCredit(b.Input, b.Output, b.Amount)
				if err != nil {
					return err
				}
				received, _ := Decimal(credit)
				minimum, _ := Decimal(b.Minimum)
				if received.Cmp(minimum) < 0 {
					return ErrExecutionUncertain
				}
				spent, _ := Decimal(b.Amount)
				base, quote, quoteMint := received, spent, b.Input
				if plan.Side == SideSell {
					base, quote, quoteMint = spent, received, b.Output
				}
				qty, _ := base.Float64()
				if !isFinitePositive(qty) {
					return ErrExecutionUncertain
				}
				plan.Status = StatusFilled
				plan.FilledQty = qty
				plan.AvgFillPrice = 0
				if quoteMint == onchain.USDC || quoteMint == onchain.USDT {
					plan.AvgFillPrice, _ = quote.Quo(quote, base).Float64()
					if !isFinitePositive(plan.AvgFillPrice) {
						return ErrExecutionUncertain
					}
				}
				plan.PendingQty, plan.PendingFilled, plan.PendingSide = 0, 0, ""
			} else {
				_, ok := plan.applyObservation(VenueReceipt{Ref: plan.VenueOrderRef(c.Entry), Status: c.Status}, now)
				if !ok {
					return ErrExecutionUncertain
				}
			}
			plan.UpdatedAt = now
			raw, err := json.Marshal(plan)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, savePlanSQL, plan.ID, plan.Venue, plan.Symbol, plan.Interval, plan.Side, plan.Mode, plan.Strategy, plan.Status, string(raw), plan.CreatedAt, plan.UpdatedAt)
			changed = true
			return err
		}
		if trigger.ID == "" {
			return nil
		}
		// Finality alone cannot determine the output amount for a linked exit.
		// Do not rearm or guess a follow-up order.
		proof, err := json.Marshal(c)
		if err != nil {
			return err
		}
		var saved string
		if err = tx.QueryRowContext(ctx, "SELECT receipt FROM trade_reservations WHERE id=? AND kind='trigger'", "trigger:"+trigger.ID).Scan(&saved); err != nil {
			return err
		}
		if saved != "" && saved != string(proof) {
			return ErrExecutionUncertain
		}
		if c.Status == StatusFilled {
			switch trigger.Kind {
			case TriggerKindDCA, TriggerKindTWAP:
				trigger.ExecutedSlices++
				if trigger.ExecutedSlices >= trigger.TotalSlices {
					trigger.Status = TriggerStatusFilled
				}
			case TriggerKindGrid, TriggerKindLadder, TriggerKindOTOCO:
				if err := recoverLinkedTrigger(ctx, tx, &trigger, c); err != nil {
					if errors.Is(err, ErrExecutionUncertain) {
						held = true
						if saved != "" {
							return nil
						}
						_, err = tx.ExecContext(ctx, "UPDATE trade_reservations SET receipt=? WHERE id=? AND kind='trigger' AND receipt=''", string(proof), "trigger:"+trigger.ID)
					}
					return err
				}
			default:
				trigger.Status = TriggerStatusFilled
			}
			trigger.LastError = ""
		} else {
			trigger.LastError = "custody confirmed transaction failure"
			// A failed entry has no position. A failed exit retains the measured entry.
			if trigger.Kind == TriggerKindOTOCO {
				if trigger.TriggeredLeg == "entry" {
					trigger.TriggeredLeg = ""
					trigger.FilledOutputAmountHuman = ""
				} else {
					trigger.TriggeredLeg = "entry"
				}
			}
		}
		trigger.UpdatedAt = now
		raw, err := json.Marshal(trigger)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE solana_triggers SET payload_json=?,status=?,updated_at=? WHERE id=?", string(raw), trigger.Status, now, trigger.ID); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, "DELETE FROM trade_reservations WHERE id=? AND kind='trigger'", "trigger:"+trigger.ID)
		if err != nil {
			return err
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return errors.Join(ErrExecutionUncertain, e)
		}
		changed = true
		return nil
	})
	if held && err == nil {
		return ErrExecutionUncertain
	}
	if err == nil && changed {
		s.store.notifyMutated()
	}
	return err
}

// A terminal signature and independent owner balance changes must agree.
// Recovery records progress only. Re-enabling a paused strategy is separate.
func recoverLinkedTrigger(ctx context.Context, tx *sql.Tx, tr *SolanaTrigger, c CustodyReceipt) error {
	if tr.Engine != TriggerEngineLocal {
		return ErrExecutionUncertain
	}
	ev, err := swapEvidence(ctx, tx, c, tr.CreatedAt)
	if err != nil {
		return err
	}
	leg := tr.TriggeredLeg
	in, out, amount := tr.InputMint, tr.OutputMint, tr.AmountHuman
	reverse := false
	idx := -1
	switch tr.Kind {
	case TriggerKindOTOCO:
		switch leg {
		case "entry":
		case "take_profit", "stop_loss":
			reverse = true
		default:
			return ErrExecutionUncertain
		}
	case TriggerKindGrid:
		for i := 0; i < tr.GridLevels && i < 10000; i++ {
			if leg == fmt.Sprintf("grid_buy_L%d", i) && i < tr.LastGridIndex {
				idx = i
				break
			}
			if leg == fmt.Sprintf("grid_sell_L%d", i) && i > tr.LastGridIndex {
				idx = i
				reverse = true
				break
			}
		}
		if idx < 0 || tr.LastGridIndex < 0 || tr.LastGridIndex >= tr.GridLevels {
			return ErrExecutionUncertain
		}
	case TriggerKindLadder:
		var pct float64
		for i, rg := range tr.LadderRungs {
			if rg.Filled {
				continue
			}
			if leg == "ladder_stop_loss" {
				pct += rg.AllocationPct
				continue
			}
			if leg == fmt.Sprintf("ladder_rung_%d_of_%d", i+1, len(tr.LadderRungs)) {
				idx = i
				pct = rg.AllocationPct
				break
			}
		}
		if pct <= 0 || pct > 100 {
			return ErrExecutionUncertain
		}
		amount = scaleHumanAmountForDecimals(amount, pct/100, tr.InputDecimals)
	}
	if reverse {
		in, out, amount = out, in, tr.FilledOutputAmountHuman
	}
	credit, err := ev.SwapCredit(in, out, amount)
	if err != nil {
		return err
	}
	switch tr.Kind {
	case TriggerKindOTOCO:
		if reverse {
			tr.Status = TriggerStatusFilled
		} else {
			tr.FilledOutputAmountHuman = credit
		}
	case TriggerKindGrid:
		tr.LastGridIndex = idx
		tr.ExecutedSlices++
		if reverse {
			tr.FilledOutputAmountHuman = ""
		} else {
			tr.FilledOutputAmountHuman = credit
		}
		if tr.TotalSlices > 0 && tr.ExecutedSlices >= tr.TotalSlices {
			tr.Status = TriggerStatusFilled
		}
	case TriggerKindLadder:
		if idx < 0 {
			tr.Status = TriggerStatusFilled
		} else {
			tr.fillRung(idx, c.Signature)
		}
	}
	return nil
}

func (s *Service) recoverLinkedReceipts(ctx context.Context) error {
	pending, err := s.store.linkedReceipts(ctx)
	if err != nil {
		return err
	}
	for _, proof := range pending {
		if err := s.ReconcileCustody(ctx, proof); err != nil && !errors.Is(err, ErrExecutionUncertain) {
			return err
		}
	}
	return nil
}

func (st *store) linkedReceipts(ctx context.Context) ([]CustodyReceipt, error) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return nil, ErrExecutionUncertain
	}
	rows, err := st.readerDB().QueryContext(ctx, `SELECT r.receipt FROM trade_reservations r JOIN solana_triggers t ON r.id='trigger:'||t.id AND r.account=t.wallet_id
 WHERE r.kind='trigger' AND r.receipt<>'' AND t.status=? AND json_extract(r.receipt,'$.Signature')=json_extract(t.payload_json,'$.lastTxSignature')`, TriggerStatusPaused)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []CustodyReceipt
	for rows.Next() {
		var raw string
		var c CustodyReceipt
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &c); err != nil {
			return nil, err
		}
		pending = append(pending, c)
	}
	return pending, rows.Err()
}

func swapEvidence(ctx context.Context, tx *sql.Tx, c CustodyReceipt, createdAt int64) (Effect, error) {
	ref := VenueOrderRef{Venue: "solana", AccountID: "wallet:" + c.Wallet, Network: c.Cluster, OrderID: c.Signature}
	ev := Effect{Ref: ref, ID: c.Signature}
	var raw string
	if err := tx.QueryRowContext(ctx, "SELECT payload_json FROM trade_effects WHERE effect_id=?", ev.Key()).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Effect{}, ErrExecutionUncertain
		}
		return Effect{}, err
	}
	if json.Unmarshal([]byte(raw), &ev) != nil || !ev.valid() || ev.Ref != ref || ev.ID != c.Signature || ev.Kind != "" && ev.Kind != "swap" || ev.AtMS/1000 < createdAt {
		return Effect{}, ErrExecutionUncertain
	}
	return ev, nil
}

// SwapCredit returns the exact measured output for a matching input debit.
// Extra legs or an unexpected asset leave the result unresolved.
func (ev Effect) SwapCredit(in, out, amount string) (string, error) {
	want, ok := Decimal(amount)
	if !ok || want.Sign() <= 0 || in == out || ev.Ref.Venue != "solana" || !ev.valid() {
		return "", ErrExecutionUncertain
	}
	debit, credit := false, ""
	for _, leg := range ev.Postings {
		switch {
		case leg.From == ev.Ref.AccountID && leg.To == "fee":
			continue
		case !debit && leg.Asset == in && leg.From == ev.Ref.AccountID && leg.To == "chain":
			q, valid := Decimal(leg.Units)
			if !valid || q.Cmp(want) != 0 {
				return "", ErrExecutionUncertain
			}
			debit = true
		case credit == "" && leg.Asset == out && leg.From == "chain" && leg.To == ev.Ref.AccountID:
			credit = leg.Units
		default:
			return "", ErrExecutionUncertain
		}
	}
	if !debit || credit == "" {
		return "", ErrExecutionUncertain
	}
	return credit, nil
}
