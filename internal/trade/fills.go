package trade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fased-ai/fased-app/internal/fillevent"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// Posting transfers one exact quantity between two accounts in one asset.
// The two sides always balance. Valuations never create wallet movements.
type Posting struct {
	Asset, From, To, Units string
}
type BalanceProof struct {
	Asset, Opening, Closing string
}
type Effect struct {
	PlanUnresolved bool `json:"-"` // Read projection only. No delivery evidence for this observation.
	// Slot orders same-second chain observations without changing persisted fill identity.
	Slot                      uint64         `json:"-"`
	Recovered                 bool           `json:"-"`
	Balances                  []BalanceProof `json:"balances,omitempty"`
	Kind                      string         `json:"kind,omitempty"`
	Ref                       VenueOrderRef
	ID, Side, Quantity, Price string
	AtMS                      int64
	Postings                  []Posting
}

func (e Effect) identity() fillevent.Verified {
	r := e.Ref.normalized()
	return fillevent.Verified{Venue: r.Venue, Network: r.Network, AccountID: r.AccountID, AccountIndex: r.AccountIndex, VaultAddress: r.VaultAddress, Symbol: r.Symbol, FillID: e.ID, AtMS: e.AtMS}
}

func (e Effect) Key() string { return e.identity().Key() }

func orderKey(ref VenueOrderRef) string {
	raw, _ := json.Marshal(ref.normalized())
	return string(raw)
}

func Decimal(s string) (*big.Rat, bool) {
	s = strings.TrimSpace(s)
	if len(s) == 0 || len(s) > 96 || strings.Trim(s, "0123456789+-.") != "" {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

// Keep all significant digits when history and private streams differ
// only in display scale. Do not route the evidence through a float.
func canonicalDecimal(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 96 || strings.Trim(s, "0123456789+.") != "" || strings.Count(s, ".") > 1 || strings.Count(s, "+") > 1 || strings.Contains(strings.TrimPrefix(s, "+"), "+") {
		return s
	}
	left, right, _ := strings.Cut(strings.TrimPrefix(s, "+"), ".")
	left = strings.TrimLeft(left, "0")
	right = strings.TrimRight(right, "0")
	if left == "" {
		left = "0"
	}
	if right != "" {
		return left + "." + right
	}
	return left
}

func (e Effect) valid() bool {
	if e.ID == "" || e.ID != strings.TrimSpace(e.ID) || e.ID == "0" || e.AtMS <= 0 || e.Ref.Network == "" {
		return false
	}
	if e.Ref.Venue == "solana" {
		if !strings.HasPrefix(e.Ref.AccountID, "wallet:") || len(e.Postings) == 0 {
			return false
		}
	} else {
		if !e.Ref.valid() || e.Side != SideBuy && e.Side != SideSell {
			return false
		}
		for _, s := range []string{e.Quantity, e.Price} {
			if n, ok := Decimal(s); !ok || n.Sign() <= 0 {
				return false
			}
		}
	}
	for _, p := range e.Postings {
		v, ok := Decimal(p.Units)
		if p.Asset == "" || p.From == "" || p.To == "" || p.From == p.To || !ok || v.Sign() <= 0 {
			return false
		}
	}
	return true
}

// RecordEffects persists an overlapping page as a single transaction. A
// contradictory observation cannot replace financial evidence in place.
func (s *Service) RecordEffects(ctx context.Context, events []Effect) error {
	if len(events) == 0 {
		return nil
	}
	hasWallet := false
	err := s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		insert, err := tx.PrepareContext(ctx, `INSERT INTO trade_effects(effect_id,order_key,payload_json,occurred_ms) VALUES (?,?,?,?) ON CONFLICT(effect_id) DO NOTHING`)
		if err != nil {
			return err
		}
		defer insert.Close()
		read, err := tx.PrepareContext(ctx, "SELECT payload_json FROM trade_effects WHERE effect_id=?")
		if err != nil {
			return err
		}
		defer read.Close()
		for _, e := range events {
			if e.Ref.Venue == "solana" {
				hasWallet = true
			} else {
				e.Ref = e.Ref.normalized()
				e.Quantity = canonicalDecimal(e.Quantity)
				e.Price = canonicalDecimal(e.Price)
			}
			if len(e.Postings) > 0 {
				e.Postings = append([]Posting(nil), e.Postings...)
				for i := range e.Postings {
					e.Postings[i].Units = canonicalDecimal(e.Postings[i].Units)
				}
			}
			if !e.valid() {
				return ErrExecutionUncertain
			}
			raw, err := json.Marshal(e)
			if err != nil {
				return err
			}
			key := e.Key()
			r, err := insert.ExecContext(ctx, key, orderKey(e.Ref), string(raw), e.AtMS)
			if err != nil {
				return err
			}
			n, err := r.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				var saved string
				if err := read.QueryRowContext(ctx, key).Scan(&saved); err != nil {
					return err
				}
				if saved != string(raw) {
					return fmt.Errorf("%w: conflicting execution evidence", ErrExecutionUncertain)
				}
			}
		}
		return nil
	})
	if err == nil && hasWallet {
		return s.recoverLinkedReceipts(ctx)
	}
	return err
}

// SettledLeg binds later provider fills to an already applied leg. No
// price, PnL or accounting event is copied into this receipt index.
type SettledLeg struct {
	Side     string  `json:"side"`
	Quantity float64 `json:"quantity"`
}

func (p *OrderPlan) settleLeg(id, side string, qty float64) {
	if !p.VenueOrderRef(id).normalized().valid() || !isFinitePositive(qty) {
		return
	}
	if p.SettledLegs == nil {
		p.SettledLegs = make(map[string]SettledLeg)
	}
	p.SettledLegs[id] = SettledLeg{Side: side, Quantity: qty}
}

func (s *Service) ReconcileFills(ctx context.Context, events []Effect) error {
	if err := s.RecordEffects(ctx, events); err != nil {
		return err
	}
	return s.replayPage(ctx, events, false)
}

func (s *Service) replayPage(ctx context.Context, events []Effect, recovered bool) error {
	// One prefilter per history page. Recheck the full identity under
	// opMu below. Unknown orders stay durable for a later acknowledgement.
	candidates, err := s.store.fillCandidates(ctx, events)
	if err != nil {
		return err
	}
	seen := map[VenueOrderRef]bool{}
	for _, e := range events {
		ref := e.Ref.normalized()
		if seen[ref] || !ref.valid() || candidates != nil && !candidates[ref.OrderID] {
			continue
		}
		seen[ref] = true
		if err := s.replayOrderFills(ctx, ref, recovered); err != nil && !(recovered && errors.Is(err, ErrExecutionUncertain)) {
			return err
		}
	}
	return nil
}

// A private execution may arrive before the submit response (or before
// promotion of a client ID). Recheck once the real order ID is durable.
const lighterClockSkew = 15 // seconds, for a corroborating execution only

func (s *Service) confirmEarlyLighterReceipt(ctx context.Context, p OrderPlan, v VenueReceipt) bool {
	// An authenticated open snapshot may already have bound the client index.
	boundCancel := v.Status == StatusCancelled && p.CancelRequestedAt > 0 && p.timedLimit() &&
		p.ClientOrderID != p.VenueOrderID && p.VenueOrderID == v.Ref.OrderID &&
		p.ReplacedOrderIDs[p.ClientOrderID] == p.VenueOrderID
	if (!v.newBinding && !boundCancel) || v.Ref.Venue != "lighter" || v.ClientID == "" || v.ClientID != p.ClientOrderID ||
		v.CreatedAt < p.CreatedAt-90 || v.Price <= 0 || v.Price != p.EntryPrice || v.Quantity != p.Quantity ||
		v.Side != p.Side || v.ReduceOnly == nil || *v.ReduceOnly != p.ReduceOnly || p.PendingExit ||
		p.FilledQty != 0 || p.PendingFilled != 0 {
		return false
	}
	if v.Status == StatusCancelled {
		return v.At >= p.CreatedAt && v.Filled == 0
	}
	if v.Status != StatusFilled || v.Filled != p.Quantity || v.At < p.CreatedAt-lighterClockSkew || v.At < v.CreatedAt {
		return false
	}
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return false
	}
	// Resting triggers can be created before local persistence but execute later.
	from := max(p.CreatedAt, v.At) - lighterClockSkew
	var raw string
	if err := st.readerDB().QueryRowContext(ctx, `SELECT payload_json FROM trade_effects WHERE order_key=? AND delivered=0 AND occurred_ms>=? AND occurred_ms<?`, orderKey(v.Ref), from*1000, (v.At+lighterClockSkew+1)*1000).Scan(&raw); err != nil {
		return false
	}
	var e Effect
	if json.Unmarshal([]byte(raw), &e) != nil || !e.valid() || e.Ref.normalized() != v.Ref || e.Side != v.Side {
		return false
	}
	size, _ := e.FillValues()
	return size == p.Quantity && p.matchesEntryPrice(e)
}

func (s *Service) replayBoundFills(ctx context.Context, ref VenueOrderRef) (bool, error) {
	ref = ref.normalized()
	if !ref.valid() {
		return false, nil
	}
	st := s.store
	st.mu.RLock()
	if st.closed {
		st.mu.RUnlock()
		return false, ErrExecutionUncertain
	}
	var pending bool
	err := st.readerDB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM trade_effects WHERE order_key=? AND delivered=0)`, orderKey(ref)).Scan(&pending)
	st.mu.RUnlock()
	if err != nil || !pending {
		return false, err
	}
	return true, s.replayOrderFills(ctx, ref, false)
}

func (s *Service) replayOrderFills(ctx context.Context, ref VenueOrderRef, recovered bool) error {
	// A later binding must never convert a reviewed observation into a delivery.
	if ref.Venue == "hyperliquid" && ref.Network == "testnet" && s.cfg.ReviewedHistory.orders[ref.OrderID] {
		return ErrExecutionUncertain
	}
	s.opMu.Lock()
	p, err := s.store.activeVenuePlan(ctx, ref)
	if errors.Is(err, ErrPlanNotFound) {
		// A status update can precede the individual fill messages.
		p, err = s.store.terminalReceiptPlan(ctx, ref)
	}
	if errors.Is(err, ErrPlanNotFound) {
		s.opMu.Unlock()
		return nil
	}
	if err != nil {
		s.opMu.Unlock()
		return err
	}
	child := p.StopOrderID == ref.OrderID
	childLimit := p.FilledQty
	for _, leg := range p.TakeProfitLegs {
		if leg.VenueOrderID == ref.OrderID {
			if child {
				s.opMu.Unlock()
				return ErrExecutionUncertain
			}
			child = true
			childLimit = math.Min(p.FilledQty, p.Quantity*leg.SizePct/100)
		}
	}
	leg, settled := p.SettledLegs[ref.OrderID]
	// Older single-target receipts cleared the fully filled entry ID.
	recoverEntry := p.Status == StatusActive && p.VenueOrderID == "" && ref.Venue == "lighter" && p.ClientOrderID != "" && p.ReplacedOrderIDs[p.ClientOrderID] == ref.OrderID &&
		!settled && !child && !p.PendingExit && !p.ReduceOnly && p.PendingSide == p.Side && isSingleLegVenueStrategy(p.Strategy) && len(p.TakeProfitLegs) == 1 && !p.watchesTargets() &&
		p.Quantity == p.PendingQty && p.PendingFilled == p.Quantity && p.FilledQty == p.Quantity
	if !recoverEntry && !settled && !child && p.VenueOrderID != ref.OrderID || p.Venue == "lighter" && p.ClientOrderID == ref.OrderID {
		s.opMu.Unlock()
		return nil
	}
	side := p.PendingSide
	if settled {
		side = leg.Side
	}
	if side == "" {
		side = p.Side
	}
	if child {
		if !isFinitePositive(childLimit) {
			s.opMu.Unlock()
			return nil
		}
		if p.Side != SideBuy && p.Side != SideSell {
			s.opMu.Unlock()
			return ErrExecutionUncertain
		}
		side = oppositeSide(p.Side)
	}
	var send []Effect
	var changed bool
	err = s.store.riskWrite(ctx, func(tx *sql.Tx) error {
		since := p.CreatedAt
		if recoverEntry || ref.Venue == "lighter" && p.ClientOrderID != "" && (child || p.ReplacedOrderIDs[p.ClientOrderID] == ref.OrderID) && p.Status == StatusFilled {
			since -= lighterClockSkew
		}
		rows, err := tx.QueryContext(ctx, `SELECT payload_json,delivered FROM trade_effects WHERE order_key=? AND occurred_ms>=? ORDER BY occurred_ms,effect_id`, orderKey(ref), since*1000)
		if err != nil {
			return err
		}
		defer rows.Close()
		var quantity, notional big.Rat
		var at int64
		for rows.Next() {
			var raw string
			var delivered bool
			var e Effect
			if err := rows.Scan(&raw, &delivered); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(raw), &e); err != nil {
				return err
			}
			if !e.valid() || e.Side != side || e.Ref.normalized() != ref || recoverEntry && (at != 0 || !p.matchesEntryPrice(e)) {
				return ErrExecutionUncertain
			}
			q, _ := Decimal(e.Quantity)
			px, _ := Decimal(e.Price)
			quantity.Add(&quantity, q)
			notional.Add(&notional, q.Mul(q, px))
			at = e.AtMS
			if !delivered {
				send = append(send, e)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if quantity.Sign() == 0 || len(send) == 0 {
			return nil
		}
		before, err := json.Marshal(p)
		if err != nil {
			return err
		}
		filled, _ := quantity.Float64()
		limit := p.PendingQty
		if limit <= 0 {
			limit = p.Quantity
		}
		if child {
			limit = childLimit
		}
		if settled {
			limit = leg.Quantity
		}
		if filled > limit+1e-9 || recoverEntry && filled != limit {
			return ErrExecutionUncertain
		}
		if settled {
			return nil
		}
		if recoverEntry {
			p.VenueOrderID, p.Status = ref.OrderID, StatusFilled
		}
		if child {
			if p.ChildFills == nil {
				p.ChildFills = make(map[string]float64)
			}
			p.ChildFills[ref.OrderID] = filled
			// Only complete matched executions close a linked leg. Replaying
			// evidence must never dispatch a breakeven modification.
			if p.Status == StatusActive && math.Abs(filled-limit) <= 1e-9 {
				applyTerminalLeg(&p, ref.OrderID, StatusFilled)
			}
		} else if (p.Status == StatusActive || p.Status == StatusCancelled) && filled > p.PendingFilled {
			status := StatusActive
			if filled >= limit-1e-9 {
				status = StatusFilled
			}
			if p.Status == StatusCancelled {
				status = StatusCancelled
			}
			_, ok := p.applyObservation(VenueReceipt{Ref: ref, Side: side, Status: status, Filled: filled, At: at / 1000}, s.now().Unix())
			if !ok {
				return ErrExecutionUncertain
			}
		}
		if !child && !p.PendingExit && math.Abs(p.FilledQty-filled) < 1e-12 {
			p.AvgFillPrice, _ = notional.Quo(&notional, &quantity).Float64()
		}
		after, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if bytes.Equal(before, after) {
			return nil
		}
		changed = true
		p.UpdatedAt = s.now().Unix()
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		err = writeEncodedPlan(ctx, tx, p, raw)
		return err
	})
	s.opMu.Unlock()
	if err != nil || len(send) == 0 {
		return err
	}
	if changed {
		s.store.notifyMutated()
	}
	if s.cfg.OnVerifiedFill == nil {
		return nil
	}
	for _, e := range send {
		e.Recovered = recovered
		if !s.cfg.OnVerifiedFill(ctx, e) {
			continue
		}
		if err := s.store.riskWrite(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE trade_effects SET delivered=1 WHERE effect_id=?", e.Key())
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

func (st *store) terminalReceiptPlan(ctx context.Context, ref VenueOrderRef) (OrderPlan, error) {
	return st.uniqueVenuePlan(ctx, ref, func(p OrderPlan) int {
		if p.VenueOrderID == ref.OrderID && p.PendingQty <= 0 && !isSingleLegVenueStrategy(p.Strategy) && !p.protectiveLeg(ref.OrderID) {
			if _, settled := p.SettledLegs[ref.OrderID]; !settled {
				return 0
			}
		}
		return 1
	}, `SELECT payload_json FROM trade_plans WHERE venue=? AND status IN (?,?,?,?,?) AND (
 (status='active' AND venue='lighter' AND json_extract(payload_json,'$.venueOrderId') IS NULL AND EXISTS(SELECT 1 FROM json_each(payload_json,'$.replacedOrderIds') r WHERE r.key=json_extract(payload_json,'$.clientOrderId') AND r.value=?)) OR
 EXISTS(SELECT 1 FROM json_each(payload_json,'$.settledLegs') settled WHERE settled.key=?) OR
 (json_extract(payload_json,'$.venueOrderId')=? AND (json_extract(payload_json,'$.pendingQty')>0 OR status=?) AND status<>?)
 OR json_extract(payload_json,'$.stopOrderId')=? OR EXISTS(SELECT 1 FROM json_each(payload_json,'$.takeProfitLegs') leg WHERE json_extract(leg.value,'$.venueOrderId')=?))`, ref.Venue, StatusFilled, StatusCancelled, StatusTriggered, StatusActive, StatusCompleted, ref.OrderID, ref.OrderID, ref.OrderID, StatusCancelled, StatusActive, ref.OrderID, ref.OrderID)
}

func (p OrderPlan) matchesEntryPrice(e Effect) bool {
	_, px := e.FillValues()
	return p.EntryPrice > 0 && (p.Side == SideBuy && px <= p.EntryPrice || p.Side == SideSell && px >= p.EntryPrice)
}

func (e Effect) FillValues() (float64, float64) {
	qty, _ := strconv.ParseFloat(e.Quantity, 64)
	px, _ := strconv.ParseFloat(e.Price, 64)
	return qty, px
}

func (st *store) fillCandidates(ctx context.Context, events []Effect) (map[string]bool, error) {
	if len(events) <= 1 {
		return nil, nil
	}
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, strings.TrimSpace(e.Ref.OrderID))
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return nil, ErrExecutionUncertain
	}
	rows, err := st.readerDB().QueryContext(ctx, `WITH plans AS (SELECT payload_json p FROM trade_plans WHERE status IN (?,?,?,?,?)), ids(id) AS (
 SELECT r.value FROM plans,json_each(p,'$.replacedOrderIds') r WHERE r.key=json_extract(p,'$.clientOrderId') AND json_extract(p,'$.venueOrderId') IS NULL UNION ALL
 SELECT leg.key FROM plans,json_each(p,'$.settledLegs') leg UNION ALL
 SELECT json_extract(p,'$.venueOrderId') FROM plans UNION ALL
 SELECT json_extract(p,'$.stopOrderId') FROM plans WHERE json_extract(p,'$.stopOrderId') IS NOT NULL UNION ALL
 SELECT json_extract(leg.value,'$.venueOrderId') FROM plans,json_each(p,'$.takeProfitLegs') leg)
 SELECT DISTINCT id FROM ids WHERE id IN (SELECT value FROM json_each(?))`, StatusActive, StatusCancelled, StatusFilled, StatusTriggered, StatusCompleted, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}
	return result, rows.Err()
}

// RecoverPendingFills pages through local evidence. A cursor advances even for
// an unbound observation. Future binding or engine attachment can retry it.
func (s *Service) RecoverPendingFills(ctx context.Context) error {
	var cursor string
	for {
		refs, err := s.store.pendingFillPage(ctx, cursor)
		if err != nil {
			return err
		}
		events := make([]Effect, len(refs))
		for i, ref := range refs {
			events[i].Ref = ref
		}
		if err := s.replayPage(ctx, events, true); err != nil {
			return err
		}
		if len(refs) < 100 {
			break
		}
		cursor = orderKey(refs[len(refs)-1])
	}

	// A receiver may be unavailable during partial startup. Visit each
	// identity once, with no cursor or store lock held across modules.
	cursor = ""
	var pending error
	for s.cfg.OnPaperFill != nil || s.cfg.OnPaperPositionClosed != nil {
		f, leg, err := s.store.nextPendingPaper(ctx, cursor)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		cursor = f.ID
		if err = s.deliverPaperFill(ctx, f, leg); err != nil {
			if !errors.Is(err, ErrExecutionUncertain) {
				return err
			}
			pending = err
		}
	}
	return pending
}

func (st *store) nextPendingPaper(ctx context.Context, after string) (PaperFill, *paperCloseEvent, error) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return PaperFill{}, nil, ErrExecutionUncertain
	}
	f := PaperFill{Recovered: true}
	var raw string
	err := st.readerDB().QueryRowContext(ctx, "SELECT id,created_at,pending_close FROM paper_fills WHERE task_pending=1 AND id>? ORDER BY id LIMIT 1", after).Scan(&f.ID, &f.CreatedAt, &raw)
	if err != nil || raw == "" {
		return f, nil, err
	}
	var leg paperCloseEvent
	if err = json.Unmarshal([]byte(raw), &leg); err != nil || leg.Pos.ID == "" || leg.Pos.ClosedAt != f.CreatedAt {
		return f, nil, ErrExecutionUncertain
	}
	return f, &leg, nil
}

func (s *Service) deliverPaperFill(ctx context.Context, f PaperFill, leg *paperCloseEvent) error {
	if s.cfg.PaperGeneration != 0 && (f.Recovered || s.cfg.OnPaperFill == nil) {
		return ErrExecutionUncertain
	}
	if s.cfg.PaperGeneration != 0 {
		// The FULL commit precedes its independent delivery receipt. Keep
		// the matching WAL index durable before entering either callback.
		if err := sqliteutil.PersistWALIndex(filepath.Join(s.store.dir, tradeDBName)); err != nil {
			return errors.Join(ErrExecutionUncertain, err)
		}
	}
	if leg != nil {
		if s.cfg.OnPaperPositionClosed == nil {
			return ErrExecutionUncertain
		}
		if err := s.cfg.OnPaperPositionClosed(ctx, leg.Pos, leg.ExitPrice, leg.Reason); err != nil {
			return errors.Join(ErrExecutionUncertain, err)
		}
	}
	if s.cfg.OnPaperFill != nil {
		if err := s.cfg.OnPaperFill(ctx, f); err != nil {
			return errors.Join(ErrExecutionUncertain, err)
		}
	} else if leg == nil {
		return ErrExecutionUncertain
	}
	if s.cfg.PaperGeneration != 0 {
		return s.store.acknowledgePairedFill(ctx, s.cfg.PaperGeneration, f, leg)
	}
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return ErrExecutionUncertain
	}
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	_, err := st.db.ExecContext(ctx, "UPDATE paper_fills SET task_pending=0,pending_close='' WHERE id=? AND task_pending=1", f.ID)
	return err
}

func (st *store) pendingFillPage(ctx context.Context, cursor string) ([]VenueOrderRef, error) {
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed {
		return nil, ErrExecutionUncertain
	}
	rows, err := st.readerDB().QueryContext(ctx, `SELECT DISTINCT order_key FROM trade_effects WHERE delivered=0 AND order_key>? AND json_extract(order_key,'$.Venue') IN ('hyperliquid','lighter') ORDER BY order_key LIMIT 100`, cursor)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VenueOrderRef
	for rows.Next() {
		var key string
		var ref VenueOrderRef
		if err = rows.Scan(&key); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(key), &ref) != nil || !ref.valid() || key != orderKey(ref) {
			return nil, ErrExecutionUncertain
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}

// Deliver keeps the public task payload and the durable Paper identity
// together. Paper and verified venue executions use disjoint identities.
func (f PaperFill) Deliver(ctx context.Context, receiver fillevent.Receiver) error {
	if receiver == nil || strings.TrimSpace(f.ID) == "" || f.CreatedAt <= 0 {
		return errors.New("invalid paper fill")
	}
	_, err := receiver.AcceptFill(ctx, fillevent.PaperFill(f))
	return err
}

// Deliver records a single disposition per effect, even when a task service
// restarts between acceptance and the delivery marker.
func (e Effect) Deliver(ctx context.Context, eng fillevent.Receiver) bool {
	if eng == nil || !e.valid() {
		return false
	}
	if e.Recovered {
		_, err := eng.AcceptFill(ctx, fillevent.Recovered{Key: e.Key(), AtMS: e.AtMS})
		return err == nil
	}
	v := e.identity()
	v.Side, v.VenueOrderID = e.Side, e.Ref.OrderID
	v.Quantity, v.FilledPrice = e.FillValues()
	v.NotionalUSD = v.Quantity * v.FilledPrice
	_, err := eng.AcceptFill(ctx, v)
	return err == nil
}

// VisitFills streams recorded executions in statement order. This path never
// refreshes a plan, rolls risk policy or delivers pending events.
func (s *Service) VisitFills(ctx context.Context, network string, visit func(Effect)) error {
	return s.visitFills(ctx, network, visit, `SELECT payload_json,delivered FROM trade_effects WHERE json_extract(order_key,'$.Network')=? AND json_extract(order_key,'$.Venue') IN ('hyperliquid','lighter') ORDER BY occurred_ms,effect_id`, network)
}

// VisitAccountExecutions includes opening fees carried across UTC midnight.
func (s *Service) VisitAccountExecutions(ctx context.Context, ref VenueOrderRef, visit func(Effect)) error {
	ref = ref.normalized()
	return s.visitFills(ctx, ref.Network, visit, `SELECT payload_json,delivered FROM trade_effects
 WHERE json_extract(order_key,'$.AccountID')=? AND json_extract(order_key,'$.Network')=?
 AND json_extract(order_key,'$.Venue')=? AND json_extract(order_key,'$.VaultAddress')=?
 AND json_extract(order_key,'$.AccountIndex')=?
 ORDER BY occurred_ms, CAST(json_extract(payload_json,'$.ID') AS INTEGER), effect_id`,
		ref.AccountID, ref.Network, ref.Venue, ref.VaultAddress, ref.AccountIndex)
}

func (s *Service) visitFills(ctx context.Context, network string, visit func(Effect), query string, args ...any) error {
	st := s.store
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.closed || st.readerDB() == nil {
		return errors.New("trade store closed")
	}
	rows, err := st.readerDB().QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var delivered bool
		if err = rows.Scan(&raw, &delivered); err != nil {
			return err
		}
		var e Effect
		if err = json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if e.Ref.Network == network && e.valid() {
			e.PlanUnresolved = e.Ref.Venue == "hyperliquid" && !delivered
			visit(e)
		}
	}
	return rows.Err()
}
