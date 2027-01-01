package tasks

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Use the same shortest decimal as JSON. Floating-point multiplication can
// lose a whole micro (0.000249 * 1e6), or round up past the reviewed cap.
func spendMicros(usd float64) (int64, error) {
	if usd == 0 {
		return 0, nil
	}
	whole, frac, _ := strings.Cut(strconv.FormatFloat(usd, 'f', -1, 64), ".")
	micro, err := strconv.ParseInt(whole+(frac + "000000")[:6], 10, 64)
	if err != nil || micro <= 0 {
		return 0, errors.New("task USD cap outside supported micro-USD range")
	}
	return micro, nil
}

// Exclude only valid zero-cost telemetry. Invalid values must remain
// visible to the aggregate and fail the integer scan instead of creating credit.
const spendReceipt = `NOT (typeof(cost_microusd)='integer' AND cost_microusd=0)`

const validTaskCost = `typeof(cost_microusd)='integer' AND cost_microusd>=0`

const taskCostSQL = `SELECT CASE WHEN COUNT(*)=COUNT(CASE WHEN ` + validTaskCost + ` THEN 1 END)
 THEN COALESCE(SUM(cost_microusd),0) END FROM task_runs WHERE task_id=?1 AND ` + spendReceipt

// Per-task totals and pauses cannot protect evidence with no usable identity.
// Check the sparse receipt sets before scheduling, without guessing an owner.
const brokenReceiptIdentity = `(typeof(id)!='text' OR trim(id)='' OR
 typeof(task_id)!='text' OR trim(task_id)='' OR
 NOT EXISTS(SELECT 1 FROM tasks WHERE tasks.id=task_runs.task_id))`

const brokenCharge = `EXISTS(SELECT 1 FROM task_runs WHERE ` + spendReceipt + ` AND ` + brokenReceiptIdentity + `)`

const brokenRecoverySQL = `SELECT ` + brokenCharge + `
 OR EXISTS(SELECT 1 FROM task_runs WHERE status='uncertain' AND ` + brokenReceiptIdentity + `)
 OR EXISTS(SELECT 1 FROM task_runs WHERE status='running' AND ` + brokenReceiptIdentity + `)`

var errSpendUnknown = errors.New("task spend uncertain, reconcile before retrying")

// Only scheduled read-only research has a separate, zero-spend daily
// reservation. A new owner grant may supersede it without releasing the
// original receipt. A missing action, policy or daily claim proves nothing.
const researchClaimMatch = `d.task_id='@research' AND d.node_id='daily'
 AND d.bar_time=started_at-started_at%86400 AND d.claimed_at=started_at
 AND instr(d.signal_kind,'schedule:'||deployment_policy||':')=1`

// The global daily reservation does not name its task. Require one matching
// task-local source and one interruption for the same policy and claim time.
const researchSourceMatch = `d.task_id=task_runs.task_id AND d.node_id='@source:schedule:'||deployment_policy
 AND d.signal_kind='event' AND d.claimed_at=started_at`

// A failed charge write can leave a zero balance alongside a diagnostic.
// Neither that text nor token counts establish a price or a settled outcome.
const bareAdmissionUsage = `error='' AND tokens_in=0 AND tokens_out=0`

const researchInterruption = `(trigger_source='scheduler' AND action_taken='schedule_admitted'
 AND exec_mode IN ('ai','hybrid') AND deployment_policy<>'' AND cost_microusd=0
 AND ` + bareAdmissionUsage + `
 AND (SELECT CASE WHEN COUNT(*)=1 THEN MAX(d.signal_kind) END
      FROM task_signal_dedupe d WHERE ` + researchClaimMatch + `)
   = (SELECT CASE WHEN COUNT(*)=1 AND typeof(MAX(d.bar_time))='integer'
                 AND MAX(d.bar_time) BETWEEN 1 AND task_runs.started_at
            THEN 'schedule:'||deployment_policy||':'||strftime('%Y-%m-%dT%H:%M:%SZ',MAX(d.bar_time),'unixepoch') END
      FROM task_signal_dedupe d WHERE ` + researchSourceMatch + `)
 AND NOT EXISTS(SELECT 1 FROM task_runs other WHERE other.status='uncertain'
   AND other.deployment_policy=task_runs.deployment_policy AND other.started_at=task_runs.started_at
   AND other.id<>task_runs.id))`

// A zero amount cannot establish a known outcome for an interrupted run.
// Use the original receipts, even after a grant change or cap removal.
const pendingCharge = `SELECT CASE WHEN EXISTS(
 SELECT 1 FROM task_runs INDEXED BY idx_task_runs_uncertain
 WHERE task_id=?1 AND status='uncertain'`
const remainingCharge = `)
 OR EXISTS(SELECT 1 FROM task_runs WHERE task_id=?1 AND status='running')
 THEN 1 ELSE (` + taskCostSQL + `) IS NULL END`

// Ordinary runs must reject every interruption. Avoid compiling the
// research reservation joins unless an owner is reviewing that exception.
const unresolvedPaidSQL = pendingCharge + remainingCharge
const reviewedResearchSQL = pendingCharge + " AND " + researchInterruption + " IS NOT TRUE" + remainingCharge

func (s *Store) checkPaidHold(ctx context.Context, id string, reviewedResearch bool) error {
	query := unresolvedPaidSQL
	if reviewedResearch {
		query = reviewedResearchSQL
	}
	var held bool
	if err := s.db.QueryRowContext(ctx, query, id).Scan(&held); err != nil {
		return errors.Join(errSpendUnknown, err)
	}
	if held {
		return errSpendUnknown
	}
	return nil
}

// The admitted row is the durable total of settled usage and outstanding
// bounds. No second ledger. Serialize callbacks against final receipt creation.
type runBudget struct {
	mu                sync.Mutex
	engine            *Engine
	task              Task
	runID             string
	limit, total      int64
	unwrittenExcess   int64
	pending           int
	closed, uncertain bool
	runCtx            context.Context
	cancel            context.CancelFunc
}

func (b *runBudget) reserve(ctx context.Context, bound int64) (func(int64, bool) error, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || b.uncertain || bound <= 0 || bound > b.limit-b.total {
		return nil, errors.New("task cannot cover maximum request cost")
	}
	if err := b.runCtx.Err(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.task.Status == StatusActive {
		if _, err := b.engine.ActiveGrant(ctx, b.task.ID, ComputeTaskPolicyHash(b.task)); err != nil {
			return nil, err
		}
	} else if b.engine.killBlocked(ctx) {
		return nil, errors.New("task stopped")
	}
	if err := b.move(ctx, b.total+bound, true); err != nil {
		return nil, err
	}
	b.pending++
	var once sync.Once
	var result error
	return func(actual int64, confirmed bool) error {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.closed {
				result = errSpendUnknown
				return
			}
			b.pending--
			// After dispatch even a cancelled caller must account for confirmed usage.
			if confirmed && actual >= 0 && b.settle(bound, actual) {
				return
			}
			b.uncertain = true
			b.cancel()
			result = errSpendUnknown
		})
		return result
	}, nil
}

func (b *runBudget) settle(bound, actual int64) bool {
	remaining := b.total - bound
	if actual <= math.MaxInt64-remaining {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := b.move(ctx, remaining+actual, false); err == nil {
			return actual <= bound
		}
	}
	// A failed write leaves the full bound in SQLite. Carry only confirmed
	// excess into the final receipt so concurrent settlements still compare
	// against the durable amount. Never refund on a failed settlement.
	if actual > bound {
		b.unwrittenExcess += min(actual-bound, math.MaxInt64-b.unwrittenExcess)
	}
	return false
}

// Use the same identity and amount check for the admission and its final
// receipt. RowsAffected alone cannot detect a subsequent trigger write.
func verifyChargeReceipt(ctx context.Context, tx *sql.Tx, run TaskRun, policy string) error {
	var intact bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_runs
 WHERE id=? AND task_id=? AND status=? AND typeof(cost_microusd)='integer' AND cost_microusd=?
 AND deployment_policy=? AND revision_version=? AND action_taken=? AND trigger_source=?)`,
		run.ID, run.TaskID, run.Status, run.CostMicroUSD, policy, run.RevisionVersion, run.ActionTaken, run.TriggerSource).Scan(&intact); err != nil {
		return err
	}
	if !intact {
		return errors.New("task charge receipt changed during write")
	}
	return nil
}

// Recheck the deployment and the complete spend history inside the write
// transaction. Settlement still applies to the original receipt after revoke.
func (b *runBudget) move(ctx context.Context, next int64, reserve bool) error {
	s := b.engine.store
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if reserve {
		row, err := scanTaskRow(tx.QueryRowContext(ctx, taskByID, b.task.ID))
		if err != nil {
			return err
		}
		if row.Status != b.task.Status || row.ActiveRevision != b.task.ActiveRevision ||
			row.Attachments.GrantID != b.task.Attachments.GrantID || row.expired(s.now().Unix()) ||
			ComputeTaskPolicyHash(row) != ComputeTaskPolicyHash(b.task) {
			return errors.New("task changed before paid attempt")
		}
		var spent int64
		if err := tx.QueryRowContext(ctx, taskCostSQL, b.task.ID).Scan(&spent); err != nil {
			return err
		}
		if spent > b.limit-(next-b.total) {
			return errors.New("task cannot cover maximum request cost")
		}
	}
	// RETURNING describes the row before AFTER triggers run. Verify that the
	// same admission and amount still exist inside the transaction.
	var action, source string
	err = tx.QueryRowContext(ctx, `UPDATE task_runs SET cost_microusd=?
 WHERE id=? AND task_id=? AND status='uncertain' AND cost_microusd=? AND deployment_policy=? AND revision_version=?
 AND action_taken IN ('run_admitted','fill_admitted','schedule_admitted','paper_admitted','paper_routing')
 RETURNING action_taken,trigger_source`, next, b.runID, b.task.ID, b.total, b.task.PolicyHash, b.task.ActiveRevision).Scan(&action, &source)
	if err != nil {
		return err
	}
	if err = verifyChargeReceipt(ctx, tx, TaskRun{
		ID: b.runID, TaskID: b.task.ID, Status: "uncertain", CostMicroUSD: next,
		RevisionVersion: b.task.ActiveRevision, ActionTaken: action, TriggerSource: source,
	}, b.task.PolicyHash); err != nil {
		return err
	}
	// A provider can detach its request context. Recheck the original
	// run after the grant read and database waits, only for new holds.
	if reserve && (b.runCtx.Err() != nil || b.engine.killed.Load()) {
		return errors.New("task stopped before paid attempt")
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	b.total = next
	return nil
}

func (b *runBudget) reconcile(out *RunOutput, runErr *error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	// Answer already includes successful attempts. Failed fallback attempts
	// can make the durable total larger. Never add the two representations.
	if out.CostMicroUSD < 0 || out.CostMicroUSD > b.limit || b.pending != 0 || b.uncertain {
		*runErr = errSpendUnknown
		*out = RunOutput{Status: "uncertain", TokensIn: out.TokensIn, TokensOut: out.TokensOut, CostMicroUSD: out.CostMicroUSD}
	}
	out.CostMicroUSD = max(out.CostMicroUSD, b.held())
}

func (b *runBudget) held() int64 {
	return b.total + min(b.unwrittenExcess, math.MaxInt64-b.total)
}

// Recovery writes have no legitimate side effects on other rows. Pin the
// SQLite connection with a transaction. RowsAffected excludes trigger writes,
// while total_changes includes them. Check both before publishing a pause or
// accepting a diagnostic. countExpr is a fixed SQL expression, never task data.
func (s *Store) writeRecovery(ctx context.Context, countExpr, query string, args ...any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before, want, after int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes(), "+countExpr).Scan(&before, &want); err != nil {
		return err
	}
	if want == 0 {
		return nil
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return err
	}
	if n != want || after-before != want {
		return errors.New("task recovery write was skipped or changed other rows")
	}
	return tx.Commit()
}

// Leave a human-readable diagnostic on the original admission only. This
// message is never parsed for accounting, settlement or dispatch authority.
func (b *runBudget) noteUnwrittenCharge(ctx context.Context, reported int64) error {
	s := b.engine.store
	s.mu.Lock()
	defer s.mu.Unlock()
	note := fmt.Sprintf("Charge requires reconciliation. Recorded %d micro-USD. Reported total including holds %d micro-USD.", b.total, reported)
	return s.writeRecovery(ctx, "1", `UPDATE task_runs SET error=? WHERE id=? AND task_id=? AND status='uncertain'
 AND cost_microusd=? AND deployment_policy=? AND revision_version=? AND error=''
 AND action_taken IN ('run_admitted','fill_admitted','schedule_admitted','paper_admitted','paper_routing')`,
		note, b.runID, b.task.ID, b.total, b.task.PolicyHash, b.task.ActiveRevision)
}

// After finalization fails, only the original admission remains. Retry a
// confirmed increase against that exact row, never a refund or a dispatch.
// A failed repair still leaves the existing reservation in quarantine.
func (b *runBudget) recoverReceipt(reported int64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Reported usage may include attempts outside the paid hook. The two
	// totals overlap, so carry forward the greater amount, never their sum.
	held := max(b.held(), reported)
	if held == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var err error
	if held > b.total {
		err = b.move(ctx, held, false)
		if err == nil {
			b.unwrittenExcess = 0
		} else {
			err = errors.Join(errors.New("task charge increase could not be saved, reconcile the original hold"), err)
			if noteErr := b.noteUnwrittenCharge(ctx, held); noteErr != nil {
				err = errors.Join(err, fmt.Errorf("charge diagnostic not saved: %w", noteErr))
			}
		}
	}
	if b.task.Status == StatusActive {
		_, pauseErr := b.engine.transition(context.Background(), b.task.ID, StatusPaused, errSpendUnknown.Error(), &Control{Status: StatusActive, Policy: ComputeTaskPolicyHash(b.task)})
		if pauseErr != nil {
			err = errors.Join(err, fmt.Errorf("task recovery pause failed: %w", pauseErr))
		}
	}
	return err
}
