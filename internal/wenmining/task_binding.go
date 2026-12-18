package wenmining

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

// ErrTaskWindowClosed is only returned before any broadcast. The scheduler
// rechecks the next window without treating the missed slot as a signing error.
var ErrTaskWindowClosed = errors.New("recurring mining entry window closed")

func (r RoundTelemetry) TaskWindowClosed() bool {
	return r.RoundSlot > 0 && r.EndsAt > 0 && r.RemainingSec <= sessionEntryCutoffSec
}

// The signer applies the lower configured daily limit. Zero is unset,
// and a wallet without either limit cannot mine autonomously.
func taskDailyLimit(wallet, mining uint64) uint64 {
	if mining > 0 && (wallet == 0 || mining < wallet) {
		return mining
	}
	return wallet
}

// CheckTaskBinding validates a recurring plan against the live signer wallet.
// The bool reports whether this wallet already permits a bounded schedule.
// The caller must validate the task limits and require every member to opt in.
func (e *Engine) CheckTaskBinding(ctx context.Context, id, key, hash, strategy string, amount uint64) (bool, error) {
	if !e.IsMiningEnabled() || e.IsMiningStopping() || !e.IsSelfKeeperEnabled() {
		return false, errors.New("enable mining and the self-keeper first")
	}
	if err := e.CheckAutomation(ctx); err != nil {
		return false, err
	}
	w := e.resolveMiningWallet(ctx, "devnet", id)
	if id == "" || key == "" || hash == "" || w == nil || w.ID != id || w.PublicKey != key || w.Policy.PolicyHash != hash {
		return false, errors.New("mining wallet or policy changed; review the plan")
	}
	p := w.Policy
	m := p.Mining
	if p.Frozen || p.Draining || p.Archived || p.ExpiresAt > 0 && p.ExpiresAt <= e.now().Unix() || p.ApprovalMode != custody.ApprovalBoundedAuto || m == nil || m.Cluster != "devnet" || !slices.Contains(p.Operations, custody.MiningOpCommit) {
		return false, fmt.Errorf("%w: automatic Devnet mining unavailable", custody.ErrPolicyDenied)
	}
	b := e.resolveClusterBinding(ctx, "devnet")
	if !b.Enabled || b.ProgramID != m.ProgramID || b.LedgerID != m.LedgerID || !slices.Contains(p.Programs, b.ProgramID) {
		return false, errors.New("mining deployment changed")
	}
	if len(m.AllowedStrategies) > 0 && !slices.Contains(m.AllowedStrategies, strategy) {
		return false, errors.New("strategy outside mining policy")
	}
	if amount < 10_000_000 || amount > 1<<53-1 || amount < p.MinPerTxLamports || amount > m.MaxSOLPerRoundLamport || amount+custody.MiningFeeEstimateLamports > p.SOLCap.MaxPerTxRaw || amount+custody.MiningFeeEstimateLamports > taskDailyLimit(p.SOLCap.MaxDailyRaw, m.MaxDailySOLLamports) {
		return false, errors.New("task exceeds wallet mining limits")
	}
	// Scheduled sessions have priority over recurring tasks.
	var reserved bool
	if err := e.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mining_sessions WHERE wallet_id=? AND cluster='devnet' AND status IN ('active','paused'))`, id).Scan(&reserved); err != nil {
		return false, err
	}
	if reserved {
		return false, errors.New("wallet has a scheduled mining session")
	}
	if !m.AllowPasswordlessSessions {
		return false, nil
	}
	daily := taskDailyLimit(p.SOLCap.MaxDailyRaw, m.MaxDailySOLLamports)
	if w.DailySpentLamports > daily || w.DailyReservedLamports > daily-w.DailySpentLamports || amount+custody.MiningFeeEstimateLamports > daily-w.DailySpentLamports-w.DailyReservedLamports {
		return false, errors.New("task exceeds remaining daily mining allowance")
	}
	return true, nil
}

// SubmitTaskCommit pins the reviewed policy through the last signer review.
// The callback is internal only and cannot be supplied over JSON.
func (e *Engine) SubmitTaskCommit(ctx context.Context, req CommitRequest, hash string, limit *TaskLimit, active func() error) (custody.WalletReview, *custody.LedgerEntry, error) {
	if limit != nil {
		if hash == "" || limit.ID == "" || limit.ID != req.TaskID || limit.Rounds == 0 || limit.Amount == 0 || req.ReviewID != "" || req.DryRunPreview {
			return custody.WalletReview{}, nil, errors.New("invalid task principal limit")
		}
		req.taskLimit = limit
	}
	if hash != "" {
		if req.Cluster != "devnet" || !req.Autonomous || req.TaskID == "" || req.ExpectedRound == 0 || active == nil {
			return custody.WalletReview{}, nil, errors.New("invalid recurring mining task")
		}
		req.sessionPolicyHash = hash
		req.taskActive = active
	}
	if limit != nil && hash != "" && !e.fixture && mixedTaskEnabled(req.Cluster) {
		// Wait before the fresh snapshot, reservation of a shard and signing.
		// SubmitCommit must still check the expected round, live task and cutoff.
		delay := mixedCommitDelay(req.WalletID, req.ExpectedRound)
		round := e.CurrentRound(ctx, req.Cluster)
		if round.RoundSlot != req.ExpectedRound || round.RemainingSec <= sessionEntryCutoffSec+int64(delay/time.Second)+1 {
			return custody.WalletReview{}, nil, ErrTaskWindowClosed
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return custody.WalletReview{}, nil, ctx.Err()
		case <-timer.C:
		}
	}
	return e.SubmitCommit(ctx, req)
}

// TaskLimit is supplied by the internal scheduler only. The public TaskID
// field alone must never attribute a transaction to another owner's allowance.
type TaskLimit struct {
	ID                  string
	Amount              uint64
	Rounds              uint64
	First, Step         uint64
	FeeLimit, RentLimit uint64
}

func (l TaskLimit) permits(slot uint64) bool {
	if l.First == 0 {
		return true
	}
	return slot >= l.First && l.Step != 0 && (slot-l.First)%l.Step == 0 && (slot-l.First)/l.Step < l.Rounds
}

type TaskEvidence struct {
	Confirmed       []uint64
	Pending, Failed uint64
}

func (e *Engine) TaskCommitEvidence(ctx context.Context, wallet string, limit TaskLimit) (TaskEvidence, error) {
	var evidence TaskEvidence
	_, _, err := taskCommitUsage(ctx, e.db, wallet, limit, &evidence)
	return evidence, err
}

// A finalized failed commit must not silently fund a later round.
var ErrTaskCommitFailed = errors.New("mining commit failed on chain")

func (e *Engine) TaskCommitUsage(ctx context.Context, wallet string, limit TaskLimit) (uint64, bool, error) {
	return taskCommitUsage(ctx, e.db, wallet, limit)
}

// Count a complete signed allocation once, regardless of its number of legs.
// A pending or ambiguous write blocks another entry, including after a crash.
// Checking again inside persistCommitBatch serializes competing final slots.
func taskCommitUsage(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, wallet string, limit TaskLimit, result ...*TaskEvidence) (uint64, bool, error) {
	var evidence TaskEvidence
	if len(result) > 0 {
		defer func() { *result[0] = evidence }()
	}
	if limit.ID == "" || wallet == "" || limit.Amount == 0 || limit.Rounds == 0 {
		return 0, false, errors.New("missing mining task limit")
	}
	rows, err := db.QueryContext(ctx, `SELECT round_slot, sum(CAST(round(amount_sol*1000000000) AS INTEGER)),count(DISTINCT review_id),count(DISTINCT tx_signature),
 min(status='confirmed' AND tx_signature!='' AND review_id!=''),min(wallet_id=? AND cluster='devnet' AND kind='commit'),min(status='failed' AND tx_signature!='' AND review_id!='')
 FROM mining_entries WHERE mining_task_id<>'' AND mining_task_id=? GROUP BY round_slot ORDER BY round_slot`, wallet, limit.ID)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()
	var count uint64
	pending := false
	for rows.Next() {
		var slot, amount, reviews, sigs uint64
		var confirmed, valid, failed bool
		if err = rows.Scan(&slot, &amount, &reviews, &sigs, &confirmed, &valid, &failed); err != nil {
			return 0, false, err
		}
		if !valid || slot == 0 || amount != limit.Amount || reviews != 1 || sigs > 1 || pending || evidence.Failed != 0 || count >= limit.Rounds || !limit.permits(slot) {
			return 0, false, errors.New("inconsistent mining task receipt")
		}
		if failed {
			evidence.Failed = slot
			continue
		}
		if confirmed {
			count++
			evidence.Confirmed = append(evidence.Confirmed, slot)
		} else {
			evidence.Pending = slot
			pending = true
		}
	}
	if err = rows.Err(); err != nil {
		return 0, false, err
	}
	if evidence.Failed != 0 {
		return count, false, fmt.Errorf("%w in round #%d. Review the receipt before starting a new task", ErrTaskCommitFailed, evidence.Failed)
	}
	return count, pending, nil
}
