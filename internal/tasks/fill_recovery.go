package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/fillevent"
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
	tasks, err := e.store.listMatchingTasks(ctx, TaskFilter{Status: StatusActive})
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
		id, err := e.store.admitTrigger(ctx, t, source, stamp, reason, false)
		if err != nil {
			return dispatched, err
		}
		if id == "" || reason != "" {
			continue
		}
		e.runMu.Lock()
		e.lastEmit[t.ID] = now
		e.runMu.Unlock()
		input := RunInput{queuedPolicy: ComputeTaskPolicyHash(t), fillRunID: id, fillRevision: t.ActiveRevision, TriggerSource: "event:trade.fill", EventTopic: "trade.fill", EventPayloadJSON: payload}
		if e.spawnTracked(func(runCtx context.Context) { _, _ = e.RunTaskNow(runCtx, t.ID, input) }) {
			dispatched++
		}
	}
	return dispatched, ctx.Err()
}

// A blocked observation is visible without spending a run. A crash after
// admission leaves an uncertain run with the original ID and revision.
func (s *Store) admitTrigger(ctx context.Context, t Task, source string, stamp int64, reason string, scheduled bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.getTaskLocked(ctx, t.ID)
	if err != nil {
		return "", err
	}
	if cur.Status != StatusActive || ComputeTaskPolicyHash(cur) != ComputeTaskPolicyHash(t) || cur.UpdatedAt != t.UpdatedAt {
		return "", errors.New("trigger subscription changed")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := s.now().Unix()
	if scheduled && (stamp <= 0 || cur.NextRunAt != stamp || stamp > now) {
		return "", errors.New("scheduled interval no longer due")
	}
	// Schedules repeat by interval. A fill key identifies one execution even
	// if a later statement corrects its timestamp. Match old claims in place.
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at)
	SELECT ?1,?2,?3,'event',?4 WHERE ?5 OR NOT EXISTS (
		SELECT 1 FROM task_signal_dedupe WHERE task_id=?1 AND node_id=?2 AND signal_kind='event'
	)`, t.ID, "@source:"+source, stamp, now, scheduled)
	if err != nil {
		return "", err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return "", err
	}
	status, action, summary := "uncertain", "fill_admitted", "Fill admitted. Reconcile the outcome before any retry."
	occurred := stamp
	trigger, stage, message := "event:trade.fill", "fill", "Verified fill receipt"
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
		if _, err = tx.ExecContext(ctx, "INSERT INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at) VALUES('@research','daily',?,?,?)", day, source+":"+time.Unix(stamp, 0).UTC().Format(time.RFC3339), now); err != nil {
			return "", err
		}
	}
	if scheduled {
		occurred = stamp * 1000
		trigger, stage, message = "scheduler", "schedule", "Scheduled interval admitted"
		action, summary = "schedule_admitted", "Scheduled run admitted. Reconcile the outcome before any retry."
		if _, err = tx.ExecContext(ctx, `UPDATE tasks SET next_run_at=0 WHERE id=?`, t.ID); err != nil {
			return "", err
		}
	}
	if reason != "" {
		status, action, summary = "blocked", "fill_review", reason
	}
	id := randomHexID("run_")
	_, err = tx.ExecContext(ctx, `INSERT INTO task_runs(id,task_id,trigger_source,exec_mode,status,started_at,finished_at,action_taken,decision_summary,revision_version,tainted)
 VALUES(?,?,?,?,?,?,?,?,?,?,?)`, id, t.ID, trigger, string(t.ExecMode), status, now, now, action, summary, t.ActiveRevision, t.Tainted)
	if err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_logs(task_id,run_id,seq,ts,level,stage,message,meta_json) VALUES(?,?,0,?,'info',?,?,?)`, t.ID, id, now, stage, message, triggerMetadata(source, occurred)); err != nil {
		return "", err
	}
	if reason != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at) VALUES(?,?,1,?,?)`, t.ID, inboxNode, id, now); err != nil {
			return "", err
		}
	}
	return id, tx.Commit()
}

func triggerMetadata(source string, stamp int64) string {
	raw, _ := json.Marshal(map[string]any{"source": source, "occurredMs": stamp})
	return string(raw)
}
