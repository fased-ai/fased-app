package tasks

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// MiningMember binds exactly one independently scheduled wallet. Amounts are
// integer principal caps; the signer separately enforces fees and daily limits.
type MiningMember struct {
	WalletID   string `json:"walletId"`
	PublicKey  string `json:"publicKey"`
	PolicyHash string `json:"policyHash"`
	Lamports   uint64 `json:"lamports"`
}

type MiningGroup struct {
	RequestID      string         `json:"requestId"`
	Name           string         `json:"name"`
	StrategyID     string         `json:"strategyId"`
	Version        int64          `json:"version,omitempty"`
	Weights        []uint16       `json:"weightsBps"`
	Schedule       ScheduleKind   `json:"scheduleKind"`
	Interval       int64          `json:"intervalSec,omitempty"`
	Total          uint64         `json:"totalLamports"`
	MaxRounds      uint64         `json:"maxRounds"`
	BudgetLamports uint64         `json:"budgetLamports"`
	Members        []MiningMember `json:"members"`
}

func (g MiningGroup) Tasks() ([]Task, error) {
	if len(g.RequestID) != 32 || strings.Trim(g.RequestID, "0123456789abcdef") != "" ||
		len(g.Members) < 2 || len(g.Members) > 32 || g.Total == 0 || g.Total > 1<<53-1 || len(g.Weights) != 5 ||
		strings.TrimSpace(g.Name) == "" || strings.TrimSpace(g.StrategyID) == "" || g.Version < 0 {
		return nil, errors.New("review mining group, amount and wallet selection")
	}
	if g.MaxRounds == 0 || g.MaxRounds > 1<<53-1 || g.BudgetLamports < g.Total || g.BudgetLamports > 1<<53-1 {
		return nil, errors.New("set a maximum round count and a principal budget covering at least one full group round")
	}
	sum := 0
	for _, n := range g.Weights {
		sum += int(n)
	}
	if sum != 10000 {
		return nil, errors.New("allocation must total 100%")
	}
	mode := "fixed"
	if g.Version > 0 {
		mode = "saved"
	}
	spec := ScheduleSpec{}
	switch g.Schedule {
	case ScheduleInterval:
		if g.Interval < 15 || g.Interval > 86400 {
			return nil, errors.New("interval must be 15 to 86400 seconds")
		}
		spec.IntervalSec = g.Interval
	case ScheduleContinuous, ScheduleEvent:
		spec.EventFilter = "mining.round.opened"
		if g.Schedule == ScheduleContinuous {
			spec.IntervalSec = 60
		}
	default:
		return nil, errors.New("unsupported mining schedule")
	}
	ids, keys := map[string]bool{}, map[string]bool{}
	left := g.Total
	result := make([]Task, 0, len(g.Members))
	for i, m := range g.Members {
		if m.WalletID == "" || strings.TrimSpace(m.WalletID) != m.WalletID || strings.HasPrefix(m.WalletID, "@wallet:") || m.PublicKey == "" || m.PolicyHash == "" || ids[m.WalletID] || keys[m.PublicKey] || m.Lamports < 10_000_000 || m.Lamports > left {
			return nil, fmt.Errorf("invalid or repeated mining wallet %d", i+1)
		}
		ids[m.WalletID], keys[m.PublicKey] = true, true
		left -= m.Lamports
		task := Task{Name: g.Name, GoalDomain: GoalMining, GoalObjective: "Recurring Devnet mining · " + g.StrategyID,
			ScheduleKind: g.Schedule, ScheduleSpec: spec, ExecMode: ExecStandalone, ApprovalPolicy: ApprovalAuto,
			ExecutionBinding: ExecutionBinding{WalletHandle: "@wallet:" + m.WalletID, Cluster: "devnet", Venue: "wen_mining"},
			Attachments:      TaskAttachments{StrategyID: g.StrategyID, MiningMode: mode, MiningVersion: g.Version, MiningWeights: append([]uint16(nil), g.Weights...), MiningPolicyHash: m.PolicyHash, MiningPublicKey: m.PublicKey},
			Constraints:      TaskConstraints{MaxSpendLamports: m.Lamports, MiningMaxRounds: g.MaxRounds, MiningBudgetLamports: g.BudgetLamports, MiningGroupLamports: g.Total, CooldownSec: 30},
			Status:           StatusActive, SwarmGroupID: "mine_" + g.RequestID, CreatedVia: "ui"}
		if err := NormalizeAndValidate(&task); err != nil {
			return nil, err
		}
		result = append(result, task)
	}
	if left != 0 {
		return nil, errors.New("combined amount does not match wallet amounts")
	}
	return result, nil
}

// CreateMiningGroup publishes only after all members commit. The ordinary
// scheduler, pause/kill, exit checks and run history still operate per wallet.
func (e *Engine) CreateMiningGroup(ctx context.Context, g MiningGroup) ([]Task, error) {
	if e.killBlocked(ctx) {
		return nil, errors.New("kill switch active")
	}
	members, err := g.Tasks()
	if err != nil {
		return nil, err
	}
	rows, created, err := e.store.insertMiningGroup(ctx, members)
	if err != nil {
		return nil, err
	}
	if created {
		for i := range rows {
			e.publish(TaskEvent{Event: "task.updated", TaskID: rows[i].ID, Task: &rows[i]})
		}
	}
	return rows, nil
}

func (s *Store) insertMiningGroup(ctx context.Context, members []Task) ([]Task, bool, error) {
	s.mu.Lock()
	mutated := false
	defer func() { s.finishMutation(mutated, "") }()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	group := members[0].SwarmGroupID
	rows, err := tx.QueryContext(ctx, "SELECT "+taskSelectCols+" FROM tasks WHERE swarm_group_id=? OR (goal_domain='mining' AND status='active' AND approval_policy='auto')", group)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	existing := map[string]Task{}
	busy := map[string]bool{}
	for rows.Next() {
		t, err := scanTaskRow(rows)
		if err != nil {
			return nil, false, err
		}
		wallet := strings.TrimPrefix(strings.TrimSpace(t.ExecutionBinding.WalletHandle), "@wallet:")
		if t.SwarmGroupID == group {
			if _, seen := existing[wallet]; seen {
				return nil, false, errors.New("duplicate group member")
			}
			existing[wallet] = t
		} else if id := automaticMinerWallet(t); id != "" {
			busy[id] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(existing) > 0 {
		if len(existing) != len(members) {
			return nil, false, errors.New("group membership changed; review existing tasks")
		}
		for i, m := range members {
			old, ok := existing[strings.TrimPrefix(m.ExecutionBinding.WalletHandle, "@wallet:")]
			if !ok || old.PolicyHash != m.PolicyHash || old.Name != m.Name {
				return nil, false, errors.New("group already exists with a different plan")
			}
			members[i] = old
		}
		return members, false, nil
	}
	now := s.now().Unix()
	for i := range members {
		t := &members[i]
		if busy[strings.TrimPrefix(t.ExecutionBinding.WalletHandle, "@wallet:")] {
			return nil, false, fmt.Errorf("wallet %d already has an active mining task", i+1)
		}
		t.ID = randomHexID("tsk_")
		t.CreatedAt, t.UpdatedAt = now, now
		t.NextRunAt = computeNextRunAt(*t, now, true)
		if err := insertTask(ctx, tx, *t); err != nil {
			return nil, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	mutated = true
	return members, true, nil
}

// CheckMiningRun fences a queued or slow simulation from a later pause, edit or kill.
func (e *Engine) CheckMiningRun(ctx context.Context, t Task) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.killBlocked(ctx) {
		return errors.New("kill switch active")
	}
	current, err := e.store.GetTask(ctx, t.ID)
	if err != nil {
		return err
	}
	if current.Status != StatusActive || current.PolicyHash != t.PolicyHash || current.UpdatedAt != t.UpdatedAt {
		return errors.New("mining task changed during execution")
	}
	return nil
}

// Preserve the existing scheduler window for unrelated tasks. A group must
// never lose a member when newer tasks push it out of the dashboard window.
func (s *Store) scheduledTasks(ctx context.Context) ([]Task, error) {
	rows, err := s.ListTasks(ctx, TaskFilter{Status: StatusActive, Limit: 200})
	if err != nil || len(rows) < 200 {
		return rows, err
	}
	all, err := s.ActiveMiningTasks(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(rows))
	for _, t := range rows {
		seen[t.ID] = true
	}
	for _, t := range all {
		if !seen[t.ID] && t.Attachments.MiningPolicyHash != "" {
			rows = append(rows, t)
		}
	}
	return rows, nil
}

func automaticMinerWallet(t Task) string {
	if t.GoalDomain != GoalMining || t.Status != StatusActive || t.ApprovalPolicy != ApprovalAuto || t.ExecutionBinding.Cluster != "devnet" {
		return ""
	}
	switch t.Attachments.StrategyID {
	case "auto-claim", "auto-sweep", "yield-sweep":
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(t.ExecutionBinding.WalletHandle), "@wallet:")
}

// Caller holds s.mu. Cover ordinary task creation, edits and reactivation as
// well as the group creation transaction, without changing legacy-only pairs.
func (s *Store) checkMiningOverlapLocked(ctx context.Context, candidate Task) error {
	id := automaticMinerWallet(candidate)
	if id == "" {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+taskSelectCols+" FROM tasks WHERE goal_domain='mining' AND status='active' AND approval_policy='auto' AND id<>?", candidate.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanTaskRow(rows)
		if err != nil {
			return err
		}
		if (candidate.Attachments.MiningPolicyHash != "" || t.Attachments.MiningPolicyHash != "") && automaticMinerWallet(t) == id {
			return errors.New("wallet already has an active mining task")
		}
	}
	return rows.Err()
}

// An incomplete group allocation never becomes a smaller bet or moves to
// another wallet. Each member keeps its own share for the same number of rounds.
func (c TaskConstraints) HasMiningLimits() bool {
	return c.MiningMaxRounds != 0 || c.MiningBudgetLamports != 0 || c.MiningGroupLamports != 0
}

func (c TaskConstraints) MiningRoundLimit() uint64 {
	if c.MiningGroupLamports == 0 || c.MaxSpendLamports == 0 || c.MaxSpendLamports > c.MiningGroupLamports {
		return 0
	}
	return min(c.MiningMaxRounds, c.MiningBudgetLamports/c.MiningGroupLamports)
}

func (t Task) MiningLimitReached() bool {
	return t.Constraints.HasMiningLimits() && t.MiningRounds >= t.Constraints.MiningRoundLimit()
}

// SyncMiningRounds mirrors the mining ledger, independent of retained scheduler
// history. Never reset the count if the databases disagree after a restore.
func (s *Store) SyncMiningRounds(ctx context.Context, t Task, rounds uint64) (bool, error) {
	return s.syncMiningRounds(ctx, t, rounds, "")
}

// PauseFailedMining records funded rounds and cancels the next wake-up in one write.
func (s *Store) PauseFailedMining(ctx context.Context, t Task, rounds uint64, reason string) error {
	_, err := s.syncMiningRounds(ctx, t, rounds, reason)
	return err
}

func (s *Store) syncMiningRounds(ctx context.Context, t Task, rounds uint64, pauseReason string) (bool, error) {
	s.mu.Lock()
	mutated := false
	defer func() { s.finishMutation(mutated, "") }()
	current, err := s.getTaskLocked(ctx, t.ID)
	if err != nil {
		return false, err
	}
	limit := current.Constraints.MiningRoundLimit()
	if limit == 0 || current.Attachments.MiningPolicyHash == "" || current.PolicyHash != t.PolicyHash || current.PolicyHash != ComputeTaskPolicyHash(current) || rounds < current.MiningRounds || rounds > limit {
		return false, errors.New("mining history or approved limits changed; check receipts")
	}
	done := rounds == limit
	if pauseReason != "" && current.Status == StatusActive && !done {
		current.UpdatedAt = s.now().Unix()
		current.Status = StatusPaused
		current.NextRunAt = 0
		current.LastError = pauseReason
	} else if current.MiningRounds == rounds && (!done || current.Status != StatusActive) {
		return done, nil
	}
	if done && (current.Status == StatusActive || current.Status == StatusPaused) {
		current.UpdatedAt = s.now().Unix()
		current.Status = StatusCompleted
		current.NextRunAt = 0
		current.LastError = ""
	}
	_, err = s.db.ExecContext(ctx, `UPDATE tasks SET mining_rounds=?,status=?,next_run_at=?,last_error=?,updated_at=? WHERE id=?`, rounds, current.Status, current.NextRunAt, current.LastError, current.UpdatedAt, current.ID)
	mutated = err == nil
	return done, err
}
