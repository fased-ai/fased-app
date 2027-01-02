package trade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/permissions"
)

// Uncertain means the provider may have accepted the request. Do not retry it.
var ErrExecutionUncertain = errors.New("execution needs reconciliation")

type reservationContext struct{}

// dispatchBinding is local to one outbound request. It holds no credentials.
type dispatchBinding struct {
	store     *store
	plan      OrderPlan
	key, side string
	quantity  float64
	reduce    bool
}

func (s *Service) dispatchContext(ctx context.Context, p OrderPlan, key, side string, qty float64, reduce bool) context.Context {
	return context.WithValue(ctx, reservationContext{}, dispatchBinding{s.store, p, key, side, qty, reduce})
}

// BindSubmission saves the final client reference before signer I/O. Native
// commands have already stored this identity in their batch reservation.
func BindSubmission(ctx context.Context, n NativeOrder) error {
	b, ok := ctx.Value(reservationContext{}).(dispatchBinding)
	if !ok {
		return nil
	}
	p, q := b.plan, n.Request
	expected := p.VenueOrderRef("").normalized()
	prepared := VenueOrderRef{Venue: q.Venue, Symbol: q.Symbol, VaultAddress: q.VaultAddress}.normalized()
	if p.AccountID != q.AccountID || p.ExecutionNetwork != q.ExpectedNetwork || p.Venue != q.Venue || expected.Symbol != prepared.Symbol ||
		expected.VaultAddress != "" && expected.VaultAddress != prepared.VaultAddress || p.VenueAccountIndex > 0 && n.AccountIndex != p.VenueAccountIndex ||
		q.Side != b.side || q.Quantity != b.quantity || q.ReduceOnly != b.reduce {
		return ErrRiskRejected
	}
	if !q.ReduceOnly && p.ReservedPrice > 0 && (!isFiniteNonNeg(n.RiskPrice) || max(q.EntryPrice, n.RiskPrice) > p.ReservedPrice) {
		return fmt.Errorf("%w: prepared price exceeds reservation", ErrRiskRejected)
	}
	if n.ClientID == "" || n.ClientID == "0" {
		return nil
	}
	p.ClientOrderID = n.ClientID
	p.VenueAccountIndex = n.AccountIndex
	p.VaultAddress = q.VaultAddress
	p.PendingQty, p.PendingSide = q.Quantity, q.Side
	p.PendingExit = b.key != p.ID && q.ReduceOnly
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return b.store.riskWrite(ctx, func(tx *sql.Tx) error {
		// No send has occurred for this new reservation. Release only this
		// hold on a collision, leaving the earlier attempt untouched.
		if strings.TrimSpace(n.ClientID) != n.ClientID {
			return ErrRiskRejected
		}
		if err := claimClientID(ctx, tx, p); err != nil {
			if errors.Is(err, ErrExecutionUncertain) {
				return ErrRiskRejected
			}
			return err
		}
		r, err := tx.ExecContext(ctx, "UPDATE trade_reservations SET attempt=? WHERE id=? AND account=? AND network=? AND receipt=''", string(raw), b.key, p.AccountID, p.ExecutionNetwork)
		if err != nil {
			return err
		}
		if count, e := r.RowsAffected(); e != nil || count != 1 {
			return errors.Join(ErrExecutionUncertain, e)
		}
		return nil
	})
}

func (st *store) riskWrite(ctx context.Context, fn func(*sql.Tx) error) error {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed || st.db == nil {
		return errors.New("trade store closed")
	}
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Use the same environment for unacknowledged attempts, including edits.
// Unknown pre-binding evidence conservatively remains in the live budget.
const reservationEnvironmentSQL = `CASE network
 WHEN 'testnet' THEN CASE WHEN json_valid(attempt) THEN coalesce(json_extract(attempt,'$.venue'),json_extract(attempt,'$.Ref.Venue'),'')||'-testnet' ELSE '' END
 WHEN 'devnet' THEN 'solana-devnet' WHEN '80002' THEN 'amoy' ELSE 'live' END`

// Use the same hundred-millionths as trade_daily. Never round a positive
// remainder down or turn an invalid amount into available capacity.
func riskSumUSD(amounts ...float64) (float64, error) {
	const maxExact = 1<<53 - 1
	var total int64
	for _, amount := range amounts {
		if !isFiniteNonNeg(amount) || amount*1e8 > maxExact {
			return 0, ErrRiskRejected
		}
		units := int64(math.Round(amount * 1e8))
		if float64(units)/1e8 < amount {
			units++
		}
		if units > maxExact-total {
			return 0, ErrRiskRejected
		}
		total += units
	}
	result := float64(total) / 1e8
	if int64(math.Round(result*1e8)) != total {
		return 0, ErrRiskRejected
	}
	return result, nil
}

func exceedsRiskUSD(limit float64, amounts ...float64) bool {
	total, err := riskSumUSD(amounts...)
	return err != nil || !isFiniteNonNeg(limit) || limit > 0 && total > limit
}

func (s *Service) budgetCurrent(pol RiskPolicy) bool {
	return pol.DailyLossDay == s.now().UTC().Format(time.DateOnly)
}

// Sum held and recorded amounts in integer units before projecting once.
// Older holds may have more decimals, so retain their last fractional unit.
const riskSumSQL = "coalesce(sum(cast(round(amount*1e8) as integer)+(amount>round(amount*1e8)/1e8)),0)/1e8"

func (st *store) scopedCapacity(ctx context.Context, venue, network string, paper bool) (int, float64, error) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return 0, 0, errors.New("trade store closed")
	}
	var slots int
	var amount float64
	err := st.readerDB().QueryRowContext(ctx, `SELECT COUNT(CASE WHEN kind IN ('plan','reduce') THEN 1 END),`+riskSumSQL+`
 FROM trade_reservations WHERE kind IN ('plan','reduce','amend','prediction') AND (`+reservationEnvironmentSQL+`) IN (?,'','-testnet')`, riskEnvironment(venue, network, paper)).Scan(&slots, &amount)
	return slots, amount, err
}

func (st *store) activeCount(ctx context.Context, environment string) (int, error) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return 0, errors.New("trade store closed")
	}
	var n int
	err := st.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM trade_plans WHERE status=? AND
 CASE WHEN json_extract(payload_json,'$.simulated') THEN 'paper'
 ELSE CASE json_extract(payload_json,'$.executionNetwork') WHEN 'testnet' THEN venue||'-testnet' WHEN 'devnet' THEN 'solana-devnet' WHEN '80002' THEN 'amoy' ELSE 'live' END END=?`, StatusActive, environment).Scan(&n)
	return n, err
}

func (st *store) reserve(ctx context.Context, p OrderPlan, amount float64, kind string) error {
	return st.reserveAll(ctx, []reservation{{p, amount, kind}})
}

type reservation struct {
	plan   OrderPlan
	amount float64
	kind   string
}

// Each client ID is single-use, including after a leg rotates or its hold
// is released. Check pre-existing plans and holds from before the ID index.
// A failed reservation rolls the claim back with the rest of the batch.
func claimClientID(ctx context.Context, tx *sql.Tx, p OrderPlan) error {
	var used bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM trade_plans WHERE venue=? AND json_valid(payload_json)
 AND json_extract(payload_json,'$.clientOrderId') IS NOT NULL
 AND json_extract(payload_json,'$.accountId')=? AND json_extract(payload_json,'$.executionNetwork')=?
 AND json_extract(payload_json,'$.clientOrderId')=?
 UNION ALL SELECT 1 FROM trade_reservations WHERE account=? AND network=? AND kind IN ('plan','reduce','leg')
 AND json_extract(NULLIF(attempt,''),'$.clientOrderId')=?)`, p.Venue, p.AccountID, p.ExecutionNetwork, p.ClientOrderID, p.AccountID, p.ExecutionNetwork, p.ClientOrderID).Scan(&used)
	if err != nil {
		return err
	}
	if used {
		return ErrExecutionUncertain
	}
	return claimIdentity(ctx, tx, p, p.ClientOrderID)
}

func claimIdentity(ctx context.Context, tx *sql.Tx, p OrderPlan, key string) error {
	result, err := tx.ExecContext(ctx, "INSERT INTO trade_client_ids(account,network,client) VALUES(?,?,?) ON CONFLICT DO NOTHING", p.AccountID, p.ExecutionNetwork, key)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrExecutionUncertain, err)
	}
	return nil
}

// Claim provider identities in the same transaction as their first durable
// receipt. Client indices, provider order IDs and chain signatures are distinct.
func claimOrderID(ctx context.Context, tx *sql.Tx, p OrderPlan, id string) error {
	ref := p.VenueOrderRef(id).normalized()
	if !ref.valid() {
		return nil
	}
	return claimIdentity(ctx, tx, p, "order:"+orderKey(ref))
}

// Check the entire batch against earlier attempts before inserting siblings.
// Several signed legs in the same batch can share an instrument.
func (st *store) reserveAll(ctx context.Context, batch []reservation) error {
	return st.riskWrite(ctx, func(tx *sql.Tx) error {
		for _, r := range batch {
			p := r.plan
			if p.IntentID != "" && (r.kind == "plan" || r.kind == "reduce") {
				if err := claimIdentity(ctx, tx, p, "manual:"+p.IntentID); err != nil {
					return err
				}
			}
			if p.ClientOrderID != "" && (r.kind == "plan" || r.kind == "reduce") {
				if err := claimClientID(ctx, tx, p); err != nil {
					return err
				}
			}
			var exists bool
			if r.kind == "prediction" {
				// Check before dispatch. Only a durable receipt consumes the intent,
				// so a definite provider rejection can still be retried.
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM trade_client_ids WHERE account=? AND network=? AND client=?)", p.AccountID, p.ExecutionNetwork, "prediction:intent:"+p.ID).Scan(&exists); err != nil {
					return err
				}
				if exists {
					return ErrExecutionUncertain
				}
			}
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM trade_reservations WHERE account=? AND network=? AND symbol=? AND kind=?)", p.AccountID, p.ExecutionNetwork, p.Symbol, r.kind).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return ErrExecutionUncertain
			}
		}
		for _, r := range batch {
			p := r.plan
			amount, err := riskSumUSD(r.amount)
			if err != nil || amount == 0 {
				return ErrRiskRejected
			}
			story, cluster := strings.TrimSpace(p.StoryID), strings.TrimSpace(p.ClusterKey)
			if p.ReduceOnly {
				story, cluster = "", ""
			}
			raw, err := json.Marshal(p)
			if err != nil {
				return err
			}
			if err = requireTradeWrite(tx.ExecContext(ctx, `INSERT INTO trade_reservations(id,account,network,symbol,story,cluster,amount,kind,created_at,attempt) VALUES(?,?,?,?,?,?,?,?,?,?)`, p.ID, p.AccountID, p.ExecutionNetwork, p.Symbol, story, cluster, amount, r.kind, p.CreatedAt, string(raw))); err != nil {
				return err
			}
		}
		return nil
	})
}

func (st *store) release(ctx context.Context, id string) error {
	return st.riskWrite(ctx, func(tx *sql.Tx) error {
		// Only a definite refusal releases the manual intent for another review.
		if _, err := tx.ExecContext(ctx, "DELETE FROM trade_client_ids WHERE (account,network,client) IN (SELECT account,network,'manual:'||json_extract(NULLIF(attempt,''),'$.intentId') FROM trade_reservations WHERE id=? AND receipt='' AND kind IN ('plan','reduce'))", id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM trade_reservations WHERE id=? AND receipt=''", id)
		return err
	})
}

func (st *store) commitReceipt(ctx context.Context, p OrderPlan) error {
	if err := st.retainReceipt(ctx, p); err != nil {
		return err
	}
	return st.settle(ctx, p)
}

// Save evidence independently of the final accounting transaction. A failed
// charge can then be completed on reopen without another external request.
func (st *store) retainReceipt(ctx context.Context, p OrderPlan) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return st.riskWrite(ctx, func(tx *sql.Tx) error {
		// An executor without a pre-bound network can supply it once. A
		// pre-bound hold must match, including during restart settlement.
		r, err := tx.ExecContext(ctx, `UPDATE trade_reservations SET receipt=?, network=?
 WHERE id=? AND account=? AND (network=? OR network='') AND symbol=? AND receipt=''`,
			string(b), p.ExecutionNetwork, p.ID, p.AccountID, p.ExecutionNetwork, p.Symbol)
		if err != nil {
			return err
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return errors.Join(ErrExecutionUncertain, e)
		}
		// A successful UPDATE can still be followed by a trigger rewriting
		// the proof. Keep the original hold if recovery would see other bytes.
		var stored int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM trade_reservations
 WHERE id=? AND account=? AND network=? AND symbol=? AND receipt=?`,
			p.ID, p.AccountID, p.ExecutionNetwork, p.Symbol, string(b)).Scan(&stored); err != nil {
			return errors.Join(ErrExecutionUncertain, err)
		}
		if p.Venue == "polymarket" {
			if err := claimIdentity(ctx, tx, p, "prediction:intent:"+p.ID); err != nil {
				return err
			}
			return claimIdentity(ctx, tx, p, "prediction:receipt:"+p.VenueOrderID)
		}
		if p.Venue == "solana" || p.Venue == "onchain" {
			if p.TxSignature != "" {
				return claimIdentity(ctx, tx, p, "swap:"+p.TxSignature)
			}
		}
		for _, id := range uniquePlanVenueOrderIDs(p) {
			if e := claimOrderID(ctx, tx, p, id); e != nil {
				return e
			}
		}
		return nil
	})
}

func (st *store) settle(ctx context.Context, p OrderPlan) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return st.riskWrite(ctx, func(tx *sql.Tx) error {
		var amount float64
		var kind, story, cluster string
		if err := tx.QueryRowContext(ctx, `DELETE FROM trade_reservations WHERE id=? AND account=? AND network=? AND symbol=? AND receipt<>'' RETURNING amount,kind,story,cluster`, p.ID, p.AccountID, p.ExecutionNetwork, p.Symbol).Scan(&amount, &kind, &story, &cluster); err != nil {
			return err
		}
		return st.commitRiskTx(ctx, tx, p, raw, p.ID, kind, story, cluster, amount)
	})
}

func (st *store) commitRiskTx(ctx context.Context, tx *sql.Tx, p OrderPlan, raw []byte, allocationID, kind, story, cluster string, amount float64) error {
	if kind == "plan" || kind == "reduce" || kind == "amend" {
		if err := writeEncodedPlan(ctx, tx, p, raw); err != nil {
			return err
		}
	}
	if kind == "plan" || kind == "reduce" || kind == "amend" || kind == "prediction" {
		pol, err := readPolicy(ctx, tx)
		if err != nil {
			return err
		}
		now := st.now().UTC()
		rollPolicyDay(&pol, now.Format(time.DateOnly))
		if time.Unix(p.UpdatedAt, 0).UTC().Format(time.DateOnly) == pol.DailyLossDay {
			total := &pol.DailyNotionalUSD
			if u := pol.sandbox(p.Venue, p.ExecutionNetwork, p.Simulated); u != nil {
				total = &u.DailyNotionalUSD
			}
			*total, err = riskSumUSD(*total, amount)
			if err != nil {
				return err
			}
		}
		if err := writePolicy(ctx, tx, pol, now); err != nil {
			return err
		}
	}
	if story != "" || cluster != "" {
		charge, err := riskSumUSD(amount)
		if err != nil {
			return err
		}
		if err := requireTradeWrite(tx.ExecContext(ctx, addAllocationSQL, "sra_"+allocationID, story, cluster, p.BotID, p.ID, p.Venue, p.Symbol, p.Side, charge, p.UpdatedAt, riskEnvironment(p.Venue, p.ExecutionNetwork, p.Simulated))); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM story_risk_allocations WHERE created_at < ?", st.now().Unix()-7*24*3600); err != nil {
			return err
		}
	}
	return nil
}

// Only locally recorded receipts can be settled automatically. A missing
// receipt is ambiguous and continues to reserve capacity across restart.
func (s *Service) recoverReservations(ctx context.Context) error {
	rows, err := s.store.db.QueryContext(ctx, "SELECT id,receipt FROM trade_reservations WHERE receipt<>'' AND kind NOT IN ('amend','trigger')")
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []OrderPlan
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		var p OrderPlan
		if err := json.Unmarshal([]byte(raw), &p); err != nil || p.ID != id {
			return errors.Join(ErrExecutionUncertain, err)
		}
		pending = append(pending, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range pending {
		if err := s.store.settle(ctx, p); err != nil {
			return err
		}
	}
	if err := s.recoverChanges(ctx); err != nil {
		return err
	}
	return s.recoverLinkedReceipts(ctx)
}

// Admission and commit re-evaluate the original request. Never scale a previously
// scaled quantity again or commit a plan after its authorized size has changed.
// Exposure can only narrow a reviewed limit. An unset optional cap is zero.
func permitsExposure(ctx context.Context, amount float64, policy bool, limits ...float64) bool {
	within := isFinitePositive(amount)
	for _, limit := range limits {
		within = within && isFiniteNonNeg(limit) && (limit == 0 || amount <= limit)
	}
	return permissions.Evaluate(permissions.Exposure, permissions.Evidence{
		permissions.Activity: permissions.Check(ctx.Err() == nil),
		permissions.Policy:   permissions.Check(policy),
		permissions.Risk:     permissions.Check(within),
	}).Effect == permissions.Allow
}

func (s *Service) orderRiskLocked(ctx context.Context, pre submitOrderPreflight, needsSlot bool) (RiskPolicy, OrderRequest, error) {

	halted, ks, err := s.isKillHalted(ctx)
	if err != nil {
		return RiskPolicy{}, OrderRequest{}, err
	}
	if halted {
		return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: %s", ErrKillSwitchActive, ks.Reason)
	}

	req := pre.req
	pol, err := s.refreshPolicyDay(ctx)
	if err != nil {
		return RiskPolicy{}, OrderRequest{}, err
	}
	paper := req.ExecutionMode == ExecutionModePaper
	env := riskEnvironment(req.Venue, pre.scope.Network, paper)
	usage := pol.usage(req.Venue, pre.scope.Network, paper)
	if !req.ReduceOnly {
		if !s.budgetCurrent(pol) {
			return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: check the system clock before increasing exposure", ErrRiskRejected)
		}
		if !paper {
			if s.staleMargin(pol, req.Venue, pre.scope.Network) {
				return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: fresh portfolio valuation required", ErrRiskRejected)
			}
			// Check the original exposure at the risk price before any sizing adjustment.
			if !permitsExposure(ctx, pre.notional, !halted, req.TaskMaxUSD, pre.scope.MaxOrderUSD) {
				return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: order exceeds reviewed wallet or task limit", ErrRiskRejected)
			}
			if !isFiniteNonNeg(req.TaskLossUSD) || req.TaskLossUSD > 0 && usage.DailyLossUSD >= req.TaskLossUSD {
				return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: task daily loss limit", ErrRiskRejected)
			}
		}
		if pol.DrawdownBreakerEnabled && pol.DrawdownTripped {
			if paper && strings.EqualFold(pol.DrawdownAction, DrawdownActionHalveSizing) {
				scale := pol.DrawdownSizingScale
				if scale <= 0 || scale >= 1 {
					scale = 0.5
				}
				req.Quantity = math.Round(req.Quantity*scale*1e8) / 1e8
				pre.notional = req.Quantity * pre.riskPrice
			} else {
				reason := strings.TrimSpace(pol.DrawdownTrippedReason)
				if reason == "" {
					reason = "portfolio daily drawdown circuit breaker tripped"
				}
				return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: %s (reduceOnly closes still allowed)", ErrRiskRejected, reason)
			}
		}
		if usage.DailyLossUSD >= pol.MaxDailyLossUSD {
			return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: daily loss limit ($%.8f / $%.8f) reached", ErrRiskRejected, usage.DailyLossUSD, pol.MaxDailyLossUSD)
		}
		slots, pending, err := s.store.scopedCapacity(ctx, req.Venue, pre.scope.Network, paper)
		if err != nil {
			return RiskPolicy{}, OrderRequest{}, err
		}
		activePlans, err := s.store.activeCount(ctx, env)
		if err != nil {
			return RiskPolicy{}, OrderRequest{}, err
		}
		if needsSlot && activePlans+slots+pre.batchSlots >= pol.MaxOpenPlans {
			return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: max open plans (%d) reached", ErrRiskRejected, pol.MaxOpenPlans)
		}
		if pre.notional > pol.MaxOrderNotionalUSD {
			return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: order notional $%.2f exceeds max $%.2f", ErrRiskRejected, pre.notional, pol.MaxOrderNotionalUSD)
		}
		if exceedsRiskUSD(pol.MaxDailyNotionalUSD, usage.DailyNotionalUSD, pending, pre.batchUSD, pre.notional) {
			return RiskPolicy{}, OrderRequest{}, fmt.Errorf("%w: cumulative daily notional $%.2f + $%.2f exceeds max $%.2f", ErrRiskRejected, usage.DailyNotionalUSD, pre.notional, pol.MaxDailyNotionalUSD)
		}
	}
	if err := s.checkStoryRiskLocked(ctx, pol, env, req.StoryID, req.ClusterKey, req.ReduceOnly, pre.notional); err != nil {
		return RiskPolicy{}, OrderRequest{}, err
	}

	return pol, req, nil
}

// Only task-owned, long-running strategies are reusable. Bind the original
// request, including server-only limits, before fills mutate the plan.
func strategyTerms(q OrderRequest) (string, error) {
	if q.Mode != ModeBot || q.BotID == "" || (q.Strategy != StrategyGrid && q.Strategy != StrategyDCA && q.Strategy != StrategyTWAP) {
		return "", nil
	}
	q.IntentID, q.AgentNote = "", ""
	raw, err := json.Marshal(struct {
		OrderRequest
		Network, Policy string
		Spend, Loss     float64
	}{q, q.ExpectedNetwork, q.ExpectedPolicy, q.TaskMaxUSD, q.TaskLossUSD})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

// Called under opMu both before reservation and at the Paper/Grid commit.
// A reservation is not a successful order and must never be returned as one.
func (s *Service) activeStrategy(ctx context.Context, q OrderRequest, terms string) (OrderPlan, error) {
	var current OrderPlan
	if terms == "" {
		return current, nil
	}
	if halted, _, err := s.isKillHalted(ctx); err != nil {
		return current, err
	} else if halted {
		return current, ErrKillSwitchActive
	}
	plans, err := s.store.activePlans(ctx)
	if err != nil {
		return current, err
	}
	for _, p := range plans {
		if p.BotID == q.BotID && p.Strategy == q.Strategy && strings.EqualFold(p.Symbol, q.Symbol) {
			if current.ID != "" || p.StrategyTerms != terms || p.CancelRequestedAt != 0 {
				return OrderPlan{}, ErrExecutionUncertain
			}
			current = p
			current.Reused = true
		}
	}
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return OrderPlan{}, errors.New("trade store closed")
	}
	var pending bool
	err = st.readerDB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM trade_reservations
	WHERE symbol=? AND kind IN ('plan','reduce') AND json_extract(attempt,'$.botId')=? AND json_extract(attempt,'$.strategy')=?)`, q.Symbol, q.BotID, q.Strategy).Scan(&pending)
	if pending {
		return OrderPlan{}, ErrExecutionUncertain
	}
	return current, err
}

func (s *Service) prepareSubmitOrder(ctx context.Context, pre submitOrderPreflight) (OrderPlan, OrderRequest, float64, bool, error) {
	terms, err := strategyTerms(pre.req)
	if err != nil {
		return OrderPlan{}, OrderRequest{}, 0, false, err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if current, err := s.activeStrategy(ctx, pre.req, terms); err != nil || current.ID != "" {
		return current, OrderRequest{}, 0, false, err
	}
	p, r, ref, live, err := s.prepareSubmitOrderLocked(ctx, pre)
	p.StrategyTerms = terms
	if err != nil || !live {
		return p, r, ref, live, err
	}
	p.IntentID = pre.req.IntentID
	if p.IntentID != "" && (len(p.IntentID) < 8 || len(p.IntentID) > 96 || strings.TrimSpace(p.IntentID) != p.IntentID) {
		return OrderPlan{}, r, ref, false, ErrRiskRejected
	}
	p.ReservedPrice = pre.riskPrice
	amount := p.Quantity * p.ReservedPrice
	if err := s.checkAccountUsage(ctx, p, pre.scope, amount); err != nil {
		return OrderPlan{}, r, ref, false, err
	}
	kind := "plan"
	if p.ReduceOnly {
		kind = "reduce"
	}
	if err := s.store.reserve(ctx, p, amount, kind); err != nil {
		return OrderPlan{}, r, ref, false, err
	}
	s.liveInFlight.Add(1)
	return p, r, ref, true, nil
}

// ExecutionRiskPrice bounds the USD reservation and the router check
// before either venue applies its marketable buy allowance.
func ExecutionRiskPrice(q OrderRequest, ref float64) float64 {
	if q.Venue != "hyperliquid" && q.Venue != "lighter" {
		return ref
	}
	if q.Strategy == StrategyStopMarket || q.TriggerIsMarket {
		ref = max(ref, q.StopPrice, q.TriggerPrice)
	} else {
		switch q.Strategy {
		case StrategyMarket, StrategyDCA, StrategyTWAP, StrategyTrailingATR:
		case StrategyBracket:
			if q.EntryPrice > 0 {
				return ref
			}
		default:
			return ref
		}
	}
	if q.Side == SideBuy {
		return MarketLimit(ref, q.Side, MarketSlippageBPS)
	}
	return ref
}

const MarketSlippageBPS = 150

func MarketLimit(price float64, side string, bps int) float64 {
	if side == SideSell {
		bps = -bps
	}
	return price * float64(10000+bps) / 10000
}

// VenueUsage reads the complete day, independent of display pagination.
func (s *Service) VenueUsage(ctx context.Context, account, network string) (float64, float64, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.venueUsageLocked(ctx, account, network)
}

func (s *Service) venueUsageLocked(ctx context.Context, account, network string) (float64, float64, error) {
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return 0, 0, errors.New("trade store closed")
	}
	since := s.now().UTC().Truncate(24 * time.Hour).Unix()
	binding, _ := ctx.Value(reservationContext{}).(dispatchBinding)
	var volume, loss float64
	err := st.readerDB().QueryRowContext(ctx, venueUsageSQL, account, network, since, binding.key).Scan(&volume, &loss)
	return volume / 1e8, loss / 1e8, err
}

// An error accompanied by evidence of an effect is never a clean refusal.
func (st *store) failedDispatch(ctx context.Context, id string, err error, effect bool) error {
	if errors.Is(err, ErrExecutionUncertain) {
		return err
	}
	if effect || interruptedDispatch(err) {
		return errors.Join(ErrExecutionUncertain, err)
	}
	if release := st.release(ctx, id); release != nil {
		return errors.Join(ErrExecutionUncertain, err, release)
	}
	return err
}

// PredictionRisk carries correlation and exposure only. Predictions owns the
// signed order and its provider receipt. No wallet secrets enter Trade.
type PredictionRisk struct {
	ID, Account, Network, Market, Side, Story, Cluster, Task string
	Amount                                                   float64
}

func validPredictionID(id string) bool { return id != "" && id != "0" && strings.TrimSpace(id) == id }

func (s *Service) ExecutePrediction(ctx context.Context, r PredictionRisk, send func(context.Context) (string, error)) error {
	if !validPredictionID(r.ID) || !validPredictionID(r.Account) || (r.Network != "137" && r.Network != "80002") || r.Market == "" || send == nil {
		return ErrRiskRejected
	}
	p := OrderPlan{ID: r.ID, AccountID: r.Account, ExecutionNetwork: r.Network, Venue: "polymarket", Symbol: r.Market, Side: r.Side, StoryID: r.Story, ClusterKey: r.Cluster, BotID: r.Task, CreatedAt: s.now().Unix()}
	s.opMu.Lock()
	err := s.reservePredictionLocked(ctx, p, r.Amount)
	s.opMu.Unlock()
	if err != nil {
		return err
	}
	defer s.liveInFlight.Add(-1)
	id, err := send(ctx)
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err != nil {
		return s.store.failedDispatch(commit, p.ID, err, id != "")
	}
	if !validPredictionID(id) {
		return ErrExecutionUncertain
	}
	p.VenueOrderID = id
	p.UpdatedAt = s.now().Unix()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	err = s.store.commitReceipt(commit, p)
	if err != nil {
		return errors.Join(ErrExecutionUncertain, err)
	}
	return nil
}

func (s *Service) reservePredictionLocked(ctx context.Context, p OrderPlan, amount float64) error {
	halted, _, err := s.isKillHalted(ctx)
	if err != nil {
		return err
	}
	if halted {
		return ErrKillSwitchActive
	}
	pol, err := s.refreshPolicyDay(ctx)
	if err != nil {
		return err
	}
	usage := pol.usage(p.Venue, p.ExecutionNetwork, false)
	_, pending, err := s.store.scopedCapacity(ctx, p.Venue, p.ExecutionNetwork, false)
	if err != nil {
		return err
	}
	policyOK := !(pol.DrawdownBreakerEnabled && pol.DrawdownTripped) && usage.DailyLossUSD < pol.MaxDailyLossUSD && isFinitePositive(pol.MaxOrderNotionalUSD) && isFiniteNonNeg(pol.MaxDailyNotionalUSD) && (pol.MaxDailyNotionalUSD == 0 || usage.DailyNotionalUSD+pending+amount <= pol.MaxDailyNotionalUSD)
	if !permitsExposure(ctx, amount, policyOK, pol.MaxOrderNotionalUSD) {
		return ErrRiskRejected
	}
	if err = s.checkStoryRiskLocked(ctx, pol, riskEnvironment(p.Venue, p.ExecutionNetwork, false), p.StoryID, p.ClusterKey, false, amount); err != nil {
		return err
	}
	if err = s.store.reserve(ctx, p, amount, "prediction"); err != nil {
		return err
	}
	s.liveInFlight.Add(1)
	return nil
}

// Later legs already have a budget in their parent plan. Claim one durable
// dispatch slot, with zero extra notional, only when a leg is about to send.
type legAttempt struct {
	id         string
	receipt    LiveExecReceipt
	unresolved error
}

func (a *legAttempt) dispatch(ctx context.Context, s *Service, p OrderPlan, reduce bool, send func() (LiveExecReceipt, error)) (LiveExecReceipt, error) {
	var zero LiveExecReceipt
	id := "leg:" + p.ID
	s.opMu.Lock()
	halted, _, err := s.isKillHalted(ctx)
	if err == nil && halted {
		err = ErrKillSwitchActive
	}
	if err == nil && !reduce {
		err = s.checkLossCoverage(ctx, p)
	}
	if err == nil && !reduce {
		var pol RiskPolicy
		pol, err = s.refreshPolicyDay(ctx)
		if err == nil && (!s.budgetCurrent(pol) || s.staleMargin(pol, p.Venue, p.ExecutionNetwork) || pol.DrawdownBreakerEnabled && pol.DrawdownTripped || pol.usage(p.Venue, p.ExecutionNetwork, false).DailyLossUSD >= pol.MaxDailyLossUSD) {
			err = ErrRiskRejected
		}
	}
	if err == nil {
		err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
			var raw string
			if err := tx.QueryRowContext(ctx, "SELECT payload_json FROM trade_plans WHERE id=? AND status=?", p.ID, StatusActive).Scan(&raw); err != nil {
				return err
			}
			var latest OrderPlan
			if err := json.Unmarshal([]byte(raw), &latest); err != nil {
				return err
			}
			if latest.FilledQty != p.FilledQty || latest.PendingFilled != p.PendingFilled || latest.UpdatedAt != p.UpdatedAt || latest.VenueOrderID != p.VenueOrderID || latest.SlicesFilled != p.SlicesFilled || latest.GridFills != p.GridFills || latest.ClipsFilled != p.ClipsFilled {
				return ErrExecutionUncertain
			}
			return claimAttempt(ctx, tx, id, p.AccountID, p.ExecutionNetwork, p.Symbol, "leg", s.now().Unix())
		})
	}
	s.opMu.Unlock()
	if err != nil {
		a.unresolved = err
		return zero, err
	}
	a.id = id
	r, err := send()
	if err == nil {
		err = validateReceipt(p, r)
	}
	if err != nil {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		err = s.store.failedDispatch(finish, id, err, r.hasEffect())
		if errors.Is(err, ErrExecutionUncertain) {
			a.unresolved = err
		} else {
			a.id = ""
		}
		return zero, err
	}
	a.receipt = r
	return r, nil
}
func claimAttempt(ctx context.Context, tx *sql.Tx, id, account, network, symbol, kind string, now int64) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO trade_reservations(id,account,network,symbol,story,cluster,amount,kind,created_at)
 VALUES (?,?,?,?,'','',0,?,?) ON CONFLICT(id) DO NOTHING`, id, account, network, symbol, kind, now)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(ErrExecutionUncertain, err)
	}
	return nil
}

func (a *legAttempt) save(ctx context.Context, st *store, p OrderPlan) error {
	if a.id == "" && a.receipt.VenueOrderID == "" {
		return st.savePlan(ctx, p)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	err = st.riskWrite(ctx, func(tx *sql.Tx) error {
		if a.id != "" {
			r, err := tx.ExecContext(ctx, "DELETE FROM trade_reservations WHERE id=? AND kind='leg'", a.id)
			if err != nil {
				return err
			}
			if n, e := r.RowsAffected(); e != nil || n != 1 {
				return errors.Join(ErrExecutionUncertain, e)
			}
		}
		if err := claimOrderID(ctx, tx, p, a.receipt.VenueOrderID); err != nil {
			return err
		}
		err = writeEncodedPlan(ctx, tx, p, raw)
		return err
	})
	if err == nil {
		st.notifyMutated()
	}
	return err
}

func (st *store) outstanding(ctx context.Context) (int64, error) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return 0, errors.New("trade store closed")
	}
	var n int64
	err := st.readerDB().QueryRowContext(ctx, "SELECT COUNT(*) FROM trade_reservations").Scan(&n)
	return n, err
}

// Provisional close fees cannot authorize another increase. Only a complete
// receipt for the exact same fill resolves its pending entry.
func (s *Service) checkLossCoverage(ctx context.Context, p OrderPlan) error {
	if p.ReduceOnly || (p.Venue != "hyperliquid" && p.Venue != "lighter") {
		return nil
	}
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return errors.New("trade store closed")
	}
	var pending bool
	err := st.readerDB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM trade_loss_accounts a JOIN trade_daily r USING(venue,network,account)
 WHERE r.source='loss_receipts' AND a.local_account=? AND a.network=? AND a.venue=? AND r.pending>0 AND r.day=?)`, p.AccountID, p.ExecutionNetwork, p.Venue, s.now().UTC().Truncate(24*time.Hour).Unix()).Scan(&pending)
	if pending {
		return ErrLossReconciliation
	}
	return err
}

func (s *Service) checkAccountUsage(ctx context.Context, p OrderPlan, scope AccountScope, amount float64) error {
	if err := s.checkLossCoverage(ctx, p); err != nil {
		return err
	}
	if !p.ReduceOnly && (scope.MaxDailyVolumeUSD > 0 || scope.MaxDailyLossUSD > 0) {
		vol, loss, err := s.venueUsageLocked(ctx, p.AccountID, p.ExecutionNetwork)
		if err != nil {
			return err
		}
		if (scope.MaxDailyVolumeUSD > 0 && vol+amount > scope.MaxDailyVolumeUSD) || (scope.MaxDailyLossUSD > 0 && loss >= scope.MaxDailyLossUSD) {
			return fmt.Errorf("%w: venue daily limit reached", ErrRiskRejected)
		}
	}
	return nil
}

// RecoverPredictions reads by exact order digest, independent of history
// pagination. Only the original reserved risk projection enters Trade.
func (s *Service) RecoverPredictions(ctx context.Context, lookup func(context.Context, string) (PredictionRisk, string, bool, error)) error {
	st := s.store
	st.mu.RLock()
	if st.closed {
		st.mu.RUnlock()
		return errors.New("trade store closed")
	}
	var ids []string
	rows, err := st.readerDB().QueryContext(ctx, "SELECT id FROM trade_reservations WHERE kind='prediction' AND receipt=''")
	if err == nil {
		for rows.Next() {
			var id string
			if err = rows.Scan(&id); err != nil {
				break
			}
			ids = append(ids, id)
		}
		err = errors.Join(err, rows.Err(), rows.Close())
	}
	st.mu.RUnlock()
	if err != nil {
		return err
	}
	for _, id := range ids {
		r, venue, ok, err := lookup(ctx, id)
		if err != nil {
			return err
		}
		if !ok || r.ID != id {
			continue
		}
		if err = s.ReconcilePrediction(ctx, r, venue); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ReconcilePrediction(ctx context.Context, r PredictionRisk, venue string) error {
	if !validPredictionID(venue) {
		return ErrExecutionUncertain
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.liveInFlight.Load() != 0 {
		return nil
	}
	var p OrderPlan
	err := s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT attempt FROM trade_reservations WHERE id=? AND account=? AND network=? AND symbol=? AND story=? AND cluster=? AND amount=? AND kind='prediction' AND receipt=''`, r.ID, r.Account, r.Network, r.Market, r.Story, r.Cluster, r.Amount).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) || err == nil && raw == "" {
			return nil
		}
		if err != nil {
			return err
		}
		if err = json.Unmarshal([]byte(raw), &p); err != nil {
			return err
		}
		if p.ID != r.ID || p.AccountID != r.Account || p.ExecutionNetwork != r.Network || p.Symbol != r.Market || p.Side != r.Side || p.BotID != r.Task || p.Venue != "polymarket" {
			p = OrderPlan{}
		}
		return nil
	})
	if err != nil || p.ID == "" {
		return err
	}
	p.VenueOrderID = venue
	p.UpdatedAt = p.CreatedAt
	return s.store.commitReceipt(ctx, p)
}

// A reduction cannot refund amendment capacity already consumed that UTC day.
// Use the larger of measured usage and the committed floor, never their sum.
func (p OrderPlan) accountVolume(since int64) float64 {
	v := p.submissionVolume(since)
	if p.AmendmentDay == since && p.AmendmentVolume > v {
		return p.AmendmentVolume
	}
	return v
}
func (p OrderPlan) submissionVolume(since int64) float64 {
	submitted := p.SubmittedAt
	if submitted == 0 {
		submitted = p.CreatedAt
	}
	if submitted < since {
		if p.ReceiptDay == since {
			return p.ReceiptVolume
		}
		return 0
	}
	px, qty := p.AvgFillPrice, p.FilledQty
	if px <= 0 {
		px = p.EntryPrice
	}
	if p.Status == StatusActive && p.Quantity > qty {
		qty = p.Quantity
		if p.ReservedPrice > px {
			px = p.ReservedPrice
		}
	}
	if qty > 0 && px > 0 {
		return qty * px
	}
	return 0
}
