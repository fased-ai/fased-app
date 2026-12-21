package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Every member owns a fixed portion of each scheduled round. Progress never
// depends on retained scheduler runs, wallet balances, rewards or refunds.
type MiningProgress struct {
	First         uint64 `json:"firstRound"`
	Last          uint64 `json:"lastRound"`
	Confirmed     uint64 `json:"confirmedLamports"`
	Pending       uint64 `json:"pendingLamports"`
	Remaining     uint64 `json:"remainingLamports"`
	Expired       uint64 `json:"expiredLamports"`
	Available     uint64 `json:"availableLamports"`
	MemberPending uint64 `json:"pendingRound,omitempty"`
	Failed        uint64 `json:"failedRound,omitempty"`
	Skipped       uint64 `json:"skippedRounds"`
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
}

type MiningWindow struct {
	First, Step, Count uint64
	Awaiting           bool
}

func (w MiningWindow) ordinal(slot uint64) uint64 {
	if w.First == 0 || slot < w.First || w.Step == 0 || (slot-w.First)%w.Step != 0 {
		return 0
	}
	return 1 + (slot-w.First)/w.Step
}

var ErrMiningAccounting = errors.New("mining group accounting unavailable or inconsistent")
var ErrMiningExpired = errors.New("scheduled mining rounds have ended")

type miningMemberState struct {
	task                     Task
	elapsed, pending, failed uint64
	reason                   string
}
type miningPlanState struct {
	window  MiningWindow
	plan    MiningGroup
	members map[string]*miningMemberState
}

// Read the immutable approval and all member counters from one snapshot.
// The approved shares partition the budget, so a peer's unused balance can
// never be borrowed, including when tasks are dispatched concurrently.
func loadMiningPlan(ctx context.Context, tx *sql.Tx, id string) (*miningPlanState, error) {
	var raw string
	p := &miningPlanState{members: map[string]*miningMemberState{}}
	if err := tx.QueryRowContext(ctx, "SELECT plan_json,first_slot FROM mining_groups WHERE group_id=?", id).Scan(&raw, &p.window.First); err != nil {
		return nil, errors.Join(ErrMiningAccounting, err)
	}
	if json.Unmarshal([]byte(raw), &p.plan) != nil || id != "mine_"+p.plan.RequestID {
		return nil, ErrMiningAccounting
	}
	approved, err := p.plan.Tasks()
	if err != nil {
		return nil, ErrMiningAccounting
	}
	p.window.Count = approved[0].Constraints.MiningRoundLimit()
	p.window.Step = 1
	if p.plan.Schedule == ScheduleInterval {
		p.window.Step = max(1, uint64(approved[0].ScheduleSpec.IntervalSec/600))
	}
	expected := map[string]string{}
	for _, a := range approved {
		expected[a.ExecutionBinding.WalletHandle] = a.PolicyHash
	}
	rows, err := tx.QueryContext(ctx, `SELECT m.task_id,m.policy_hash,m.elapsed,m.pending_slot,m.failed_slot,m.reason,t.execution_binding_json,t.policy_hash,t.status,t.mining_rounds,t.last_error
 FROM mining_group_members m JOIN tasks t ON t.id=m.task_id AND t.swarm_group_id=m.group_id WHERE m.group_id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var binding, hash string
		m := new(miningMemberState)
		t := &m.task
		if err = rows.Scan(&t.ID, &hash, &m.elapsed, &m.pending, &m.failed, &m.reason, &binding, &t.PolicyHash, &t.Status, &t.MiningRounds, &t.LastError); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(binding), &t.ExecutionBinding) != nil {
			return nil, ErrMiningAccounting
		}
		h := t.ExecutionBinding.WalletHandle
		if hash == "" || hash != t.PolicyHash || hash != expected[h] || m.elapsed > p.window.Count || t.MiningRounds > p.window.Count || m.pending != 0 && m.failed != 0 {
			return nil, ErrMiningAccounting
		}
		delete(expected, h)
		n := t.MiningRounds
		if m.pending != 0 || m.failed != 0 {
			n++
		}
		if n > p.window.Count || n > m.elapsed {
			return nil, ErrMiningAccounting
		}
		if m.pending != 0 && p.window.ordinal(m.pending) != m.elapsed || m.failed != 0 && p.window.ordinal(m.failed) != m.elapsed {
			return nil, ErrMiningAccounting
		}
		p.members[t.ID] = m
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(expected) > 0 {
		return nil, ErrMiningAccounting
	}
	return p, nil
}

func (p *miningPlanState) progress() map[string]MiningProgress {
	a := MiningProgress{First: p.window.First, State: "completed"}
	if a.First != 0 {
		a.Last = a.First + (p.window.Count-1)*p.window.Step
	}
	amounts := map[string]uint64{}
	for _, member := range p.plan.Members {
		amounts["@wallet:"+member.WalletID] = member.Lamports
	}
	var running, paused, stopped bool
	for _, m := range p.members {
		amount := amounts[m.task.ExecutionBinding.WalletHandle]
		used := m.task.MiningRounds
		a.Confirmed += used * amount
		if m.pending != 0 {
			a.Pending += amount
			used++
		}
		switch m.task.Status {
		case StatusActive:
			running = true
		case StatusPaused:
			paused = true
		case StatusStopped, StatusKilled:
			stopped = true
		}
		if (m.task.Status == StatusActive || m.task.Status == StatusPaused) && m.failed == 0 {
			a.Available += (p.window.Count - max(used, m.elapsed)) * amount
		}
	}
	a.Remaining = p.plan.BudgetLamports - a.Confirmed - a.Pending
	a.Expired = a.Remaining - a.Available
	switch {
	case a.Pending > 0:
		a.State = "reconciling"
	case running && paused:
		a.State = "partially paused"
	case running:
		a.State = "active"
	case paused:
		a.State = "paused"
	case stopped:
		a.State = "stopped"
	}
	out := map[string]MiningProgress{}
	for id, m := range p.members {
		item := a
		item.MemberPending = m.pending
		item.Failed = m.failed
		n := m.task.MiningRounds
		if m.pending != 0 || m.failed != 0 {
			n++
		}
		item.Skipped = max(m.elapsed, n) - n
		item.Reason = m.reason
		if m.task.LastError != "" {
			item.Reason = m.task.LastError
		}
		out[id] = item
	}
	return out
}

func (s *Store) MiningGroupProgress(ctx context.Context, id string) (map[string]MiningProgress, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	p, err := loadMiningPlan(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return p.progress(), nil
}

// A group created by HTTP is pinned at approval. Internal scheduler fixtures
// can anchor on the first eligible round. A closed window is never backfilled.
func (s *Store) reserveGroup(ctx context.Context, t Task, slot uint64) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	p, err := loadMiningPlan(ctx, tx, t.SwarmGroupID)
	if err != nil {
		return false, err
	}
	m := p.members[t.ID]
	if m == nil || m.task.Status != StatusActive || m.task.PolicyHash != t.PolicyHash || t.PolicyHash != ComputeTaskPolicyHash(t) || m.failed != 0 {
		return false, ErrMiningAccounting
	}
	if p.window.First == 0 {
		if _, err = tx.ExecContext(ctx, "UPDATE mining_groups SET first_slot=? WHERE group_id=? AND first_slot=0", slot, t.SwarmGroupID); err != nil {
			return false, err
		}
		p.window.First = slot
	}
	if m.pending != 0 {
		return false, nil
	}
	if slot > p.window.First+(p.window.Count-1)*p.window.Step {
		if err := s.expireMember(ctx, tx, p.window, t); err != nil {
			return false, err
		}
		return false, ErrMiningExpired
	}
	n := p.window.ordinal(slot)
	if n == 0 || n <= max(m.elapsed, m.task.MiningRounds) {
		return false, nil
	}
	if n > p.window.Count || p.progress()[t.ID].Available < t.Constraints.MaxSpendLamports {
		return false, ErrMiningAccounting
	}
	_, err = tx.ExecContext(ctx, "UPDATE mining_group_members SET elapsed=?,pending_slot=?,dispatch_ready=0 WHERE task_id=?", n, slot, t.ID)
	if err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Store) expireMember(ctx context.Context, tx *sql.Tx, w MiningWindow, t Task) error {
	if _, err := tx.ExecContext(ctx, "UPDATE mining_group_members SET elapsed=?,reason='Round window expired' WHERE task_id=?", w.Count, t.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE tasks SET status='completed',next_run_at=0,updated_at=? WHERE id=? AND status='active'", s.now().Unix(), t.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// Expiry never needs a fresh price or a new signing reservation.
func (s *Store) ExpireMiningWindow(ctx context.Context, t Task, slot uint64) error {
	s.mu.Lock()
	changed := false
	defer func() { s.finishMutation(changed, "") }()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := loadMiningPlan(ctx, tx, t.SwarmGroupID)
	if err != nil {
		return err
	}
	m := p.members[t.ID]
	w := p.window
	if m == nil || m.task.Status != StatusActive || m.pending != 0 || m.failed != 0 || w.First == 0 || slot <= w.First+(w.Count-1)*w.Step {
		return ErrMiningAccounting
	}
	err = s.expireMember(ctx, tx, w, t)
	changed = err == nil
	return err
}

// A known shortfall consumes the opportunity, never principal. Other
// definitively unsent preflights may retry only inside this same window.
func (s *Store) FinishUnsentMining(ctx context.Context, id, cluster string, slot uint64, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.getTaskLocked(ctx, id)
	if err != nil {
		return err
	}
	if !t.Constraints.HasMiningLimits() {
		return s.releaseMiningSlotLocked(ctx, id, cluster, slot)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := loadMiningPlan(ctx, tx, t.SwarmGroupID)
	if err != nil {
		return err
	}
	m := p.members[id]
	if m == nil || m.pending != slot || slot == 0 || m.elapsed == 0 || cluster != "devnet" {
		return ErrMiningAccounting
	}
	if reason == "" {
		m.elapsed--
		reason = m.reason
	}
	if _, err = tx.ExecContext(ctx, "UPDATE mining_group_members SET elapsed=?,pending_slot=0,dispatch_ready=0,reason=? WHERE task_id=?", m.elapsed, reason, id); err != nil {
		return err
	}
	if m.elapsed == p.window.Count && t.Status == StatusActive {
		if _, err = tx.ExecContext(ctx, "UPDATE tasks SET status='completed',next_run_at=0,updated_at=? WHERE id=?", s.now().Unix(), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Reconcile the task projection only from authenticated, complete batches.
// Never clear a signed reservation because RPC timed out or a row vanished.
func (s *Store) ReconcileMining(ctx context.Context, t Task, confirmed []uint64, pending, failed uint64) (MiningWindow, bool, error) {
	s.mu.Lock()
	changed := false
	defer func() { s.finishMutation(changed, "") }()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MiningWindow{}, false, err
	}
	defer tx.Rollback()
	p, err := loadMiningPlan(ctx, tx, t.SwarmGroupID)
	if err != nil {
		return MiningWindow{}, false, err
	}
	m := p.members[t.ID]
	w := p.window
	count := uint64(len(confirmed))
	if m == nil || t.PolicyHash != ComputeTaskPolicyHash(t) || m.task.PolicyHash != t.PolicyHash || count < m.task.MiningRounds || count > w.Count || m.failed != 0 && m.failed != failed || pending != 0 && failed != 0 {
		return w, false, ErrMiningAccounting
	}
	last := uint64(0)
	for _, slot := range append(append([]uint64{}, confirmed...), max(pending, failed)) {
		if slot == 0 {
			continue
		}
		if w.First == 0 {
			w.First = slot
		}
		n := w.ordinal(slot)
		if n == 0 || n > w.Count || slot <= last {
			return w, false, ErrMiningAccounting
		}
		last = slot
	}
	if m.pending != 0 && last < m.pending {
		if pending != 0 || failed != 0 {
			return w, false, ErrMiningAccounting
		}
		// Another call may still be between preflight and durable intent.
		w.Awaiting = true
		return w, false, nil
	}
	if m.pending != 0 && last != m.pending {
		return w, false, ErrMiningAccounting
	}
	if w.First != p.window.First {
		if _, err = tx.ExecContext(ctx, "UPDATE mining_groups SET first_slot=? WHERE group_id=?", w.First, t.SwarmGroupID); err != nil {
			return w, false, err
		}
	}
	elapsed := max(m.elapsed, w.ordinal(last))
	done := elapsed == w.Count && pending == 0 && failed == 0
	status, reason := m.task.Status, m.task.LastError
	if failed != 0 && status == StatusActive {
		status = StatusPaused
		reason = "Commit failed on chain. Review the receipt."
	}
	if done && (status == StatusActive || status == StatusPaused) {
		status = StatusCompleted
	}
	if count == m.task.MiningRounds && status == m.task.Status && m.pending == pending && m.failed == failed && elapsed == m.elapsed {
		return w, done, nil
	}
	if _, err = tx.ExecContext(ctx, "UPDATE mining_group_members SET elapsed=?,pending_slot=?,failed_slot=?,dispatch_ready=1 WHERE task_id=?", elapsed, pending, failed, t.ID); err != nil {
		return w, false, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE tasks SET mining_rounds=?,status=?,last_error=?,next_run_at=CASE WHEN ?='active' THEN next_run_at ELSE 0 END WHERE id=?`, count, status, reason, status, t.ID)
	if err != nil {
		return w, false, err
	}
	err = tx.Commit()
	changed = err == nil
	return w, done, err
}

func (s *Store) AttachMiningProgress(ctx context.Context, list []Task) {
	seen := map[string]map[string]MiningProgress{}
	for i, t := range list {
		if !strings.HasPrefix(t.SwarmGroupID, "mine_") || !t.Constraints.HasMiningLimits() {
			continue
		}
		g, ok := seen[t.SwarmGroupID]
		if !ok {
			g, _ = s.MiningGroupProgress(ctx, t.SwarmGroupID)
			seen[t.SwarmGroupID] = g
		}
		if progress, ok := g[t.ID]; ok {
			list[i].MiningProgress = &progress
		}
	}
}

// Only the final pre-sign check crosses this boundary. After it a missing
// receipt is ambiguous and must never automatically release principal.
func (s *Store) MarkMiningDispatch(ctx context.Context, t Task, slot uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.getTaskLocked(ctx, t.ID)
	if err != nil {
		return err
	}
	if current.Status != StatusActive || current.PolicyHash != t.PolicyHash || current.UpdatedAt != t.UpdatedAt || current.PolicyHash != ComputeTaskPolicyHash(current) {
		return errors.New("mining task changed before dispatch")
	}
	res, err := s.db.ExecContext(ctx, `UPDATE mining_group_members SET dispatch_ready=1 WHERE task_id=? AND group_id=? AND policy_hash=? AND pending_slot=? AND failed_slot=0`, t.ID, t.SwarmGroupID, t.PolicyHash, slot)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrMiningAccounting
	}
	return nil
}

// Before the scheduler starts, interrupted preflights can be skipped. Once
// dispatch was authorized, recovery below requires the mining ledger instead.
func (s *Store) RecoverMiningPreflights(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.ExecContext(ctx, `UPDATE mining_group_members SET pending_slot=0,reason='Interrupted before signing' WHERE pending_slot>0 AND dispatch_ready=0`)
	return err
}

func (s *Store) MiningRecoveryTasks(ctx context.Context, pendingOnly bool) ([]Task, error) {
	query := "SELECT " + taskSelectCols + " FROM tasks WHERE goal_domain='mining' AND (id IN (SELECT task_id FROM mining_group_members WHERE pending_slot>0 AND dispatch_ready=1)"
	if !pendingOnly {
		query += " OR status='active'"
	}
	rows, err := s.db.QueryContext(ctx, query+")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Task
	for rows.Next() {
		t, err := scanTaskRow(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}
