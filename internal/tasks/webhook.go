package tasks

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrWebhookDuplicate also covers a retry that changes the request or tries
// to extend its original audience. Never expose the stored binding to callers.
var ErrWebhookDuplicate = errors.New("webhook already claimed or changed")

// ErrWebhookAdmissionIncomplete signals that the same request may be retried.
var ErrWebhookAdmissionIncomplete = errors.New("webhook admission incomplete")

const webhookBindingSQL = `SELECT COUNT(*),COALESCE(MIN(signal_kind),'') FROM task_signal_dedupe WHERE task_id='' AND node_id=? AND bar_time=0`

// An old claim or admission log can disprove a first delivery, even for
// a task outside today's audience. Neither can recreate the original grant.
const priorWebhookSQL = `SELECT EXISTS(SELECT 1 FROM task_signal_dedupe
 WHERE node_id GLOB '@source:webhook:*' AND node_id=?1)
 OR EXISTS(SELECT 1 FROM task_logs WHERE ` + webhookLog + ` AND ` + webhookLogSource + `=?2)`

type webhookAudience struct {
	Request string
	Grants  map[string]bool
}

func webhookGrant(t Task) string {
	return digest([]byte(t.ID + "\x00" + ComputeTaskPolicyHash(t)))
}

// Pin the request and eligible grants before the first subscriber can act.
// The empty task ID is reserved for this source-wide binding. Actual delivery
// is still decided only by the individual tasks' transactional event claims.
func (s *Store) webhookTargets(ctx context.Context, source, target, payload string, candidates []Task) ([]Task, string, error) {
	request := digest([]byte(target + "\x00" + payload))
	binding := webhookAudience{Request: request, Grants: make(map[string]bool)}
	var eligible []Task
	for _, t := range candidates {
		if t.GoalDomain != GoalMining && t.subscribesTo("webhook.tradingview") {
			eligible = append(eligible, t)
			binding.Grants[webhookGrant(t)] = true
		}
	}
	if len(binding.Grants) == 0 {
		return nil, "", ErrWebhookInactive
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	node := "@source:" + source
	var count int
	var stored string
	if err = tx.QueryRowContext(ctx, webhookBindingSQL, node).Scan(&count, &stored); err != nil {
		return nil, "", err
	}
	if count == 0 {
		var seen bool
		if err = tx.QueryRowContext(ctx, priorWebhookSQL, node, source).Scan(&seen); err != nil {
			return nil, "", err
		}
		if seen {
			return nil, "", ErrWebhookDuplicate
		}
		data, err := json.Marshal(binding)
		if err != nil {
			return nil, "", err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_signal_dedupe(task_id,node_id,bar_time,signal_kind,claimed_at) VALUES('',?,0,?,?)`, node, string(data), s.now().Unix()); err != nil {
			return nil, "", err
		}
		if err = tx.QueryRowContext(ctx, webhookBindingSQL, node).Scan(&count, &stored); err != nil {
			return nil, "", err
		}
		if count != 1 || stored != string(data) {
			return nil, "", errors.New("webhook binding unavailable")
		}
		return eligible, stored, tx.Commit()
	}
	var prior webhookAudience
	if count != 1 || json.Unmarshal([]byte(stored), &prior) != nil || prior.Request != request {
		return nil, "", ErrWebhookDuplicate
	}
	selected := eligible[:0]
	for _, t := range eligible {
		if prior.Grants[webhookGrant(t)] {
			selected = append(selected, t)
		}
	}
	if len(selected) == 0 {
		return nil, "", ErrWebhookDuplicate
	}
	return selected, stored, nil
}
