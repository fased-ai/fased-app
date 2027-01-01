package tasks

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/fillevent"
	"github.com/fased-ai/fased-app/internal/sqliteutil"
)

// AcceptFill returns only after every eligible subscriber has a durable
// disposition. A replay resolves existing claims without rerunning them.
func (e *Engine) AcceptFill(ctx context.Context, event fillevent.Receipt) (int, error) {
	var key string
	var stamp int64
	var raw []byte
	var err error
	paper, recovered := false, false
	switch v := event.(type) {
	case fillevent.Verified:
		if v.FillID == "" || v.FillID != strings.TrimSpace(v.FillID) || v.FillID == "0" || v.AccountID == "" || v.Venue == "" || v.Network == "" {
			return 0, errors.New("incomplete execution identity")
		}
		key, stamp = v.Key(), v.AtMS
		raw, err = json.Marshal(v)
	case fillevent.PaperFill:
		paper, recovered = true, v.Recovered
		if v.ID == "" || v.ID != strings.TrimSpace(v.ID) || v.CreatedAt > math.MaxInt64/1000 || v.CreatedAt <= 0 {
			return 0, errors.New("invalid paper fill")
		}
		key, stamp = "paper:"+v.ID, v.CreatedAt*1000
		raw, err = json.Marshal(struct {
			fillevent.PaperFill
			FillID        string `json:"fillId"`
			Simulated     bool   `json:"simulated"`
			ExecutionMode string `json:"executionMode"`
		}{v, v.ID, true, "paper"})
	case fillevent.Recovered:
		recovered = true
		key, stamp = v.Key, v.AtMS
		if strings.HasPrefix(key, "paper:") {
			return 0, errors.New("invalid recovery identity")
		}
	default:
		return 0, errors.New("invalid fill event")
	}
	if err != nil {
		return 0, err
	}
	if e == nil || key == "" || strings.TrimSpace(key) != key || stamp <= 0 {
		return 0, errors.New("invalid fill identity")
	}
	source, payload := "trade.fill:"+key, string(raw)
	ctx, done, err := e.workContext(ctx)
	if err != nil {
		return 0, err
	}
	defer done()
	e.ensureActiveCounts(ctx)
	tasks, err := e.eventTasks(ctx, "trade.fill")
	if err != nil {
		return 0, err
	}
	now := e.now()
	attached := e.attachedMS.Load()
	if paper {
		attached = attached / 1000 * 1000
	} // Paper receipts have second precision.
	dispatched := 0
	for _, t := range tasks {
		if paper && t.HasLiveWalletBinding() || t.GoalDomain == GoalMining || !t.subscribesTo("trade.fill") || stamp < t.CreatedAt*1000 {
			continue
		}
		reason := ""
		switch {
		case recovered || stamp < attached || stamp < t.UpdatedAt*1000 || stamp > now.UnixMilli():
			reason = "Fill outside the current subscription window. Review before taking action."
		case t.Constraints.MaxRuns > 0 && t.RunCount >= t.Constraints.MaxRuns || t.Constraints.ExpiresAt > 0 && now.Unix() >= t.Constraints.ExpiresAt:
			reason = "Fill arrived outside task limits."
		case e.killBlocked(ctx):
			reason = "Fill received while execution was halted."
		}
		e.runMu.Lock()
		cd := t.Constraints.CooldownSec
		if reason == "" && (e.hasInFlightLocked(t.ID) || cd > 0 && (now.Sub(e.lastEmit[t.ID]) < time.Duration(cd)*time.Second || t.LastRunAt > 0 && now.Unix()-t.LastRunAt < cd)) {
			reason = "Fill received during another run or cooldown."
		}
		e.runMu.Unlock()
		id, err := e.store.admitTrigger(ctx, t, source, stamp, reason, "event:trade.fill")
		if err != nil {
			return dispatched, err
		}
		if id == "" {
			continue
		}
		e.runMu.Lock()
		e.lastEmit[t.ID] = now
		e.runMu.Unlock()
		input := RunInput{queuedPolicy: ComputeTaskPolicyHash(t), admittedRunID: id, admittedRevision: t.ActiveRevision, TriggerSource: "event:trade.fill", EventTopic: "trade.fill", EventPayloadJSON: payload}
		if e.dispatchEvent(t.ID, input) {
			dispatched++
		}
	}
	return dispatched, ctx.Err()
}

func requiresEventReceipt(t Task, topic string) bool {
	return topic == "trade.fill" || topic == "webhook.tradingview" || topic == "wallet.watch.activity" || t.FinancialDeployment()
}

// Use the existing receipt for manual AI drafts too. Research and imported
// Paper reviews use their own admission rules.
func (t Task) manualAIDraft(trigger string) bool {
	return trigger == "manual" && t.Status == StatusDraft && t.GoalDomain != GoalMining &&
		!t.Imported() && !t.ResearchGraph() && (t.ExecMode == ExecAI || t.ExecMode == ExecHybrid && (t.Constraints.MaxSpendUSD > 0 || !t.manualObservation(trigger)))
}

// A blocked observation is visible without spending a run. A crash after
// admission leaves an uncertain run with the original ID and revision.
func (s *Store) admitTrigger(ctx context.Context, t Task, source string, stamp int64, reason, trigger string) (string, error) {
	return s.admitRun(ctx, t, source, stamp, reason, RunInput{TriggerSource: trigger})
}

// A retained admission log can disprove a new delivery if the primary
// marker was lost. It never grants authority or supplies an alert payload.
const webhookLogSource = `CASE WHEN json_valid(meta_json) THEN json_extract(meta_json,'$.source') END`
const webhookLog = `stage='trigger' AND seq=0 AND ` + webhookLogSource + ` GLOB 'webhook:tradingview:*'`
const webhookEvidenceSQL = `SELECT COUNT(*), COALESCE(MAX(run_id=?3 AND meta_json=?4),0)
 FROM task_logs WHERE task_id=?1 AND ` + webhookLog + ` AND ` + webhookLogSource + `=?2`

func (s *Store) admitRun(ctx context.Context, t Task, source string, stamp int64, reason string, input RunInput) (string, error) {
	trigger := input.TriggerSource
	var blockedID string
	defer func() {
		if blockedID != "" && s.onBlocked != nil {
			s.onBlocked(t.ID, blockedID)
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	cur, err := scanTaskRow(tx.QueryRowContext(ctx, taskByID, t.ID))
	if err != nil {
		return "", err
	}
	reviewedPolicy := ComputeTaskPolicyHash(t)
	if cur.Status != t.Status || (cur.Status != StatusActive && !cur.manualAIDraft(trigger)) || cur.PolicyHash != t.PolicyHash || cur.Attachments.GrantID != t.Attachments.GrantID || cur.ActiveRevision != t.ActiveRevision || cur.UpdatedAt != t.UpdatedAt || ComputeTaskPolicyHash(cur) != reviewedPolicy {
		return "", errors.New("trigger subscription changed")
	}
	// UpdatedAt is second-resolution. A run can settle after a risk check
	// without changing the timestamp. Events check risk after their claim.
	if cur.RunCount != t.RunCount && (cur.Constraints.MaxSpendUSD > 0 || cur.Constraints.DailyLossCapUSD > 0) && !strings.HasPrefix(trigger, "event:") {
		return "", errors.New("task history changed during risk check")
	}
	now := s.now().Unix()
	var parentRunID string
	if parentID, linked := strings.CutPrefix(trigger, "dag:"); linked {
		// Risk readers can block between the queued review and admission.
		// Bind this claim to the same link, live parent grant and committed
		// outcome. A changed payload mapping is a different instruction.
		edge := input.link
		if edge == nil || input.ParentRunID == "" || input.parentPolicy == "" || input.queuedPolicy != cur.PolicyHash {
			return "", errors.New("missing linked task authority")
		}
		var parent TaskRun
		err = tx.QueryRowContext(ctx, `SELECT r.status,r.signal_emitted,r.threshold_hit,r.finished_at
			FROM task_runs r JOIN tasks p ON p.id=r.task_id JOIN task_edges e ON e.parent_task_id=p.id
			WHERE r.id=? AND p.id=? AND p.status='active' AND p.policy_hash=? AND r.deployment_policy=p.policy_hash
			AND r.revision_version=p.active_revision AND e.id=? AND e.child_task_id=?
			AND e.condition=? AND e.payload_map_json=? AND e.created_at=?`,
			input.ParentRunID, parentID, input.parentPolicy, edge.ID, t.ID, edge.Condition, edge.PayloadMapJSON, edge.CreatedAt).
			Scan(&parent.Status, &parent.SignalEmitted, &parent.ThresholdHit, &parent.FinishedAt)
		if err != nil || !edge.matchesRun(parent) {
			return "", errors.New("linked task receipt or authorization changed")
		}
		parentRunID = input.ParentRunID
		source, stamp = "dag:"+parentRunID, parent.FinishedAt
	}
	scheduled := trigger == "scheduler"
	if scheduled && (stamp <= 0 || cur.NextRunAt != stamp || stamp > now) {
		return "", errors.New("scheduled interval no longer due")
	}
	// The uncertain receipt reserves the allowance until recordRun replaces
	// it and advances the counter in one commit. Never retry an unknown effect.
	if reason == "" {
		var pending bool
		// Interrupted read-only research requires a new owner grant. Preserve the
		// old evidence and its daily charge without consuming the fresh grant.
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_runs WHERE task_id=?1 AND status='uncertain'
			AND (?2 AND deployment_policy<>?3 AND `+researchInterruption+`) IS NOT TRUE)
			OR EXISTS(SELECT 1 FROM task_runs WHERE task_id=?1 AND status='running')`, t.ID, t.ResearchGraph() && t.GoalDomain == GoalResearch && t.Constraints.MaxSpendUSD == 0, t.PolicyHash).Scan(&pending); err != nil {
			return "", err
		}
		if pending || cur.runLimitReached() || cur.expired(now) {
			if !strings.HasPrefix(trigger, "event:") || !requiresEventReceipt(t, strings.TrimPrefix(trigger, "event:")) {
				return "", errors.New("task expired, at its run limit or awaiting reconciliation")
			}
			reason = "Event received outside run limits or while awaiting reconciliation."
		}
	}
	var id string
	webhook := strings.HasPrefix(source, "webhook:tradingview:")
	if webhook {
		// Keep the run_ + 96-bit format. The original random grant binds
		// this receipt to one subscriber even if its claim and log vanish.
		// Existing random receipts still rely on those earlier safeguards.
		id = "run_" + digest([]byte(source + "\x00" + webhookGrant(t)))[:24]
		var matches bool
		err := tx.QueryRowContext(ctx, `SELECT task_id=? AND trigger_source=? AND deployment_policy=? AND revision_version=?
 FROM task_runs WHERE id=?`, t.ID, trigger, t.PolicyHash, t.ActiveRevision, id).Scan(&matches)
		if err == nil {
			if !matches {
				return "", ErrWebhookAdmissionIncomplete
			}
			return "", nil
		}
		if !errors.Is(err, ErrTaskNotFound) {
			return "", err
		}
	} else {
		id = randomHexID("run_")
	}
	if source != "" {
		// Fills and authenticated alert IDs stay unique even if their timestamp
		// changes. A repeating observation also includes the source clock.
		observation := observationSource(source)
		if observation {
			// A failed lookup withheld this delivery across all topic aliases.
			var withheld bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_signal_dedupe
 WHERE task_id='@observation' AND node_id=? AND bar_time=? AND signal_kind='withheld')`,
				digest([]byte(source)), stamp).Scan(&withheld); err != nil || withheld {
				return "", err
			}
		}
		repeats := scheduled || observation
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at)
	SELECT ?1,?2,?3,'event',?4 WHERE ?5 OR NOT EXISTS (
		SELECT 1 FROM task_signal_dedupe WHERE task_id=?1 AND node_id=?2 AND signal_kind='event'
	)`, t.ID, "@source:"+source, stamp, now, repeats)
		if err != nil {
			return "", err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return "", err
		}
		// A skipped insert is a duplicate only if the source claim exists.
		if n == 0 {
			var claimed bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_signal_dedupe
 WHERE task_id=? AND node_id=? AND signal_kind='event' AND (NOT ? OR bar_time=?))`, t.ID, "@source:"+source, repeats, stamp).Scan(&claimed); err != nil {
				return "", err
			}
			if !claimed {
				return "", errors.New("task source claim was not recorded")
			}
			return "", nil
		}
	}
	status, action, summary := "uncertain", "fill_admitted", "Fill admitted. Reconcile the outcome before any retry."
	occurred := stamp
	stage, message := "fill", "Verified fill receipt"
	if trigger != "event:trade.fill" && !scheduled {
		action, summary = "run_admitted", "Run admitted. Reconcile the outcome before any retry."
		stage, message = "trigger", "Task trigger admitted"
		if occurred < 1e12 {
			occurred *= 1000
		}
	}
	if scheduled && t.ResearchGraph() {
		// Reserve a full attempt even if usage is never returned after a crash.
		var used int
		day := now - now%86400
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM task_signal_dedupe WHERE task_id='@research' AND node_id='daily' AND bar_time=?", day).Scan(&used); err != nil {
			return "", err
		}
		if used >= 24 {
			return "", errResearchQuota
		}
		daily, err := tx.ExecContext(ctx, "INSERT INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at) VALUES('@research','daily',?,?,?)", day, source+":"+time.Unix(stamp, 0).UTC().Format(time.RFC3339), now)
		if err != nil {
			return "", err
		}
		if n, err := daily.RowsAffected(); err != nil || n != 1 {
			return "", errors.New("research reservation was not recorded")
		}
	}
	if scheduled {
		occurred = stamp * 1000
		stage, message = "schedule", "Scheduled interval admitted"
		action, summary = "schedule_admitted", "Scheduled run admitted. Reconcile the outcome before any retry."
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET next_run_at=0 WHERE id=?`, t.ID); err != nil {
			return "", err
		}
	}
	if reason != "" {
		status, action, summary = "blocked", "fill_review", reason
		if trigger != "event:trade.fill" {
			action, message = "trigger_blocked", "Task trigger blocked"
		}
	}
	receipt, err := tx.ExecContext(ctx, `INSERT INTO task_runs(id,task_id,parent_run_id,trigger_source,exec_mode,status,started_at,finished_at,action_taken,decision_summary,revision_version,tainted,deployment_policy)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, t.ID, parentRunID, trigger, string(t.ExecMode), status, now, now, action, summary, t.ActiveRevision, t.Tainted, t.PolicyHash)
	if err != nil {
		return "", err
	}
	if n, err := receipt.RowsAffected(); err != nil || n != 1 {
		return "", errors.New("task admission was not recorded")
	}
	if source == "" {
		// A manual run has no source claim. Its uncertain receipt alone
		// reserves the allowance, even across a restart. RowsAffected
		// cannot detect a trigger replacing the receipt or its authority.
		// Manual AI drafts have no later active-grant check.
		if reason == "" && (cur.Constraints.MaxRuns > 0 || cur.ScheduleKind == ScheduleOnce) {
			saved, err := scanTaskRow(tx.QueryRowContext(ctx, taskByID+`
 AND run_count=? AND status=? AND policy_hash=? AND active_revision=? AND updated_at=?
 AND EXISTS(SELECT 1 FROM task_runs
 WHERE id=? AND task_id=tasks.id AND status='uncertain' AND action_taken=? AND trigger_source=?
 AND revision_version=? AND deployment_policy=? AND cost_microusd=0 AND `+bareAdmissionUsage+`
 AND parent_run_id=? AND exec_mode=? AND tainted=? AND started_at=? AND finished_at=? AND decision_summary=?
 AND duration_ms=0 AND pnl_microusd=0 AND sat_earned_atoms=0 AND slippage_bps=0
 AND signal_emitted=0 AND threshold_hit=0 AND outcome_kind='' AND result_json='')`,
				cur.ID, cur.RunCount, cur.Status, cur.PolicyHash, cur.ActiveRevision, cur.UpdatedAt,
				id, action, trigger, t.ActiveRevision, t.PolicyHash,
				parentRunID, string(t.ExecMode), t.Tainted, now, now, summary))
			if err != nil && !errors.Is(err, ErrTaskNotFound) {
				return "", err
			}
			if err != nil || saved.Attachments.GrantID != cur.Attachments.GrantID || ComputeTaskPolicyHash(saved) != reviewedPolicy {
				return "", errors.New("task admission changed during write")
			}
		}
		return id, tx.Commit()
	}
	meta := triggerMetadata(source, occurred)
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_logs(task_id,run_id,seq,ts,level,stage,message,meta_json) VALUES(?,?,0,?,'info',?,?,?)`, t.ID, id, now, stage, message, meta); err != nil {
		return "", err
	}
	if reason != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at) VALUES(?,?,1,?,?)`, t.ID, inboxNode, id, now); err != nil {
			return "", err
		}
	}
	if scheduled && t.ResearchGraph() && reason == "" {
		// Recheck the original interruptions as well as the new reservation.
		// A write that removes an older claim must roll back with this retry.
		var reserved bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM task_runs
 WHERE id=?1 AND task_id=?2 AND deployment_policy=?3 AND started_at=?4 AND status='uncertain')
 AND NOT EXISTS(SELECT 1 FROM task_runs WHERE task_id=?2 AND status='uncertain'
 AND ((id=?1 OR deployment_policy<>?3) AND `+researchInterruption+`) IS NOT TRUE)`, id, t.ID, t.PolicyHash, now).Scan(&reserved); err != nil {
			return "", err
		}
		if !reserved {
			return "", errors.New("research admission evidence missing or conflicting")
		}
	}
	if webhook {
		// The payload and grant set were checked before this transaction.
		// Commit only if those exact bytes survived every admission write.
		var count int
		var binding string
		if err = tx.QueryRowContext(ctx, webhookBindingSQL, "@source:"+source).Scan(&count, &binding); err != nil {
			return "", err
		}
		if count != 1 || input.webhookBinding == "" || binding != input.webhookBinding {
			return "", ErrWebhookAdmissionIncomplete
		}
		var matches int
		var current bool
		if err = tx.QueryRowContext(ctx, webhookEvidenceSQL, t.ID, source, id, meta).Scan(&matches, &current); err != nil {
			return "", err
		}
		if !current {
			return "", errors.New("webhook admission log missing")
		}
		if matches > 1 {
			return "", nil // Roll back this duplicate, including its temporary claim.
		}
	}
	if trigger == "event:trade.fill" || webhook {
		// Check the claim and its disposition after all writes. A missing
		// receipt must roll back the claim so the source can deliver again.
		var intact bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM task_runs WHERE id=?1 AND task_id=?2 AND trigger_source=?10
 AND status=?3 AND action_taken=?4 AND deployment_policy=?5 AND revision_version=?6)
 AND EXISTS(SELECT 1 FROM task_signal_dedupe WHERE task_id=?2 AND node_id=?7 AND bar_time=?8 AND signal_kind='event')
 AND (?3<>'blocked' OR EXISTS(SELECT 1 FROM task_signal_dedupe WHERE task_id=?2 AND node_id=?9 AND bar_time=1 AND signal_kind=?1))`,
			id, t.ID, status, action, t.PolicyHash, t.ActiveRevision, "@source:"+source, stamp, inboxNode, trigger).Scan(&intact); err != nil {
			return "", err
		}
		if !intact {
			return "", errors.New("trigger admission evidence missing")
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if reason != "" {
		// A blocked receipt is durable evidence, never a dispatch permit.
		blockedID = id
		return "", nil
	}
	return id, nil
}

// A failure before the runner starts returns no run ID. Only then can we
// release the allowance. A missing or failed receipt after dispatch keeps
// its original uncertain reservation even if the worker was cancelled.
func (e *Engine) dispatchEvent(taskID string, input RunInput) bool {
	if e.spawnTracked(func(ctx context.Context) {
		run, err := e.RunTaskNow(ctx, taskID, input)
		if err != nil && run.ID == "" && input.admittedRunID != "" {
			e.blockUnsent(taskID, input.admittedRunID)
		}
	}) {
		return true
	}
	if input.admittedRunID != "" {
		e.blockUnsent(taskID, input.admittedRunID)
	}
	return false
}

// Publish only the committed identity. DeliverNotices reloads the receipt.
func (e *Engine) publishBlocked(taskID, id string) {
	e.publish(TaskEvent{Event: RunCompleted, TaskID: taskID, Run: &TaskRun{TaskID: taskID, ID: id, Status: "blocked"}})
}

func (e *Engine) blockUnsent(taskID, id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	changed, err := e.store.blockUnsent(ctx, taskID, id)
	if err != nil {
		e.publish(TaskEvent{Gap: true, Event: "tasks.resync", TaskID: taskID, Reason: "Event receipt unavailable. Reconcile before retrying."})
	} else if changed {
		e.publishBlocked(taskID, id)
	}
}

func (s *Store) blockUnsent(ctx context.Context, taskID, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	result, err := tx.ExecContext(ctx, `UPDATE task_runs SET status='blocked',finished_at=?,action_taken='trigger_blocked',
        decision_summary='Event stopped before dispatch. Check task permissions, risk limits and service availability.'
        WHERE id=? AND task_id=? AND status='uncertain' AND cost_microusd=0
        AND `+bareAdmissionUsage+` AND action_taken IN ('run_admitted','fill_admitted')`, now, id, taskID)
	if err != nil {
		return false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at)
        VALUES(?,?,1,?,?)`, taskID, inboxNode, id, now); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func triggerMetadata(source string, stamp int64) string {
	raw, _ := json.Marshal(map[string]any{"source": source, "occurredMs": stamp})
	return string(raw)
}

// CheckHistoricalSubscribers excludes tasks eligible for historical venue observations.
func CheckHistoricalSubscribers(ctx context.Context, tx *sql.Tx, latestMS int64) error {
	var blocked bool
	// Creation times use whole seconds. Refuse equality, invalid stamps, and
	// any recipient that might have existed when an observation occurred.
	if e := tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM tasks) OR EXISTS(
 SELECT 1 FROM tasks WHERE typeof(created_at)!='integer' OR created_at<=? OR created_at>9223372036854775)`, latestMS/1000).Scan(&blocked); e != nil {
		return e
	}
	if blocked || latestMS <= 0 {
		return errors.New("historical fill subscription requires review")
	}
	return nil
}

// CheckManualCloseSubscribers requires a disarmed catalog predating the Paper
// close and no durable subscriber claim, even for a since-removed task.
func CheckManualCloseSubscribers(ctx context.Context, dir, id string, createdAt int64) error {
	db, err := sqliteutil.Open(filepath.Join(dir, "tasks", "tasks.sqlite"), sqliteutil.OpenOptions{ReadOnly: true, MaxOpenConns: 1})
	if err != nil {
		return err
	}
	defer db.Close()
	var blocked bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE
 status IS NULL OR status NOT IN ('draft','paused','completed','stopped','killed','error')
 OR typeof(created_at)!='integer' OR typeof(updated_at)!='integer'
 OR created_at<=0 OR updated_at<created_at OR updated_at>=?)
 OR EXISTS(SELECT 1 FROM task_signal_dedupe WHERE CAST(node_id AS TEXT)=?)`,
		createdAt, "@source:trade.fill:paper:"+id).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return errors.New("Paper fill subscription requires review")
	}
	return nil
}
