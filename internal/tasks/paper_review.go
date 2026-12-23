package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// PaperReview is an expiring receipt for the exact draft shown to the owner.
// Task history owns its lifecycle, including after restart.
type PaperReview struct {
	ID       string          `json:"reviewId"`
	Policy   string          `json:"policyHash"`
	Sources  string          `json:"sources"`
	Mode     string          `json:"mode"`
	Bars     int             `json:"bars"`
	AsOf     int64           `json:"asOf"`
	Revision int             `json:"revision"`
	Summary  string          `json:"summary"`
	Evidence json.RawMessage `json:"evidence"`
}

func (s *Store) RecordPaperReview(ctx context.Context, t Task, r PaperReview) (PaperReview, error) {
	r.ID = randomHexID("review_")
	r.Mode = "replay"
	r.Revision = t.ActiveRevision
	r.Policy = ComputeTaskPolicyHash(t)
	data, err := json.Marshal(r)
	if err != nil {
		return PaperReview{}, err
	}
	_, err = s.AppendLog(ctx, TaskLog{TaskID: t.ID, RunID: r.ID, Stage: "paper_review", Message: r.Summary, MetaJSON: string(data)})
	return r, err
}

func (e *Engine) RunReviewedPaper(ctx context.Context, t Task, id, sources string) (TaskRun, error) {
	if !t.Imported() || t.Status != StatusDraft || t.GoalDomain != GoalTrading || t.ExecMode != ExecStandalone || t.HasLiveWalletBinding() || t.ApprovalPolicy != ApprovalManual || id == "" {
		return TaskRun{}, errors.New("expected an unbound manual Paper draft")
	}
	policy := ComputeTaskPolicyHash(t)
	if policy == "" {
		return TaskRun{}, errors.New("invalid draft")
	}
	// Claim once before dispatch. A crash after this point requires another review,
	// never automatic resubmission. A newer review supersedes the previous one.
	s := e.store
	s.mu.Lock()
	now := s.now().Unix()
	result, err := s.db.ExecContext(ctx, `UPDATE task_logs SET stage='paper_claimed'
 WHERE task_id=? AND run_id=? AND stage='paper_review' AND ts<=? AND ts>?
 AND json_extract(meta_json,'$.asOf')<=ts AND json_extract(meta_json,'$.asOf')>?
 AND json_extract(meta_json,'$.policyHash')=? AND json_extract(meta_json,'$.sources')=?
 AND id=(SELECT max(id) FROM task_logs WHERE task_id=? AND stage IN ('paper_review','paper_claimed'))`, t.ID, id, now, now-300, now-300, policy, sources, t.ID)
	s.mu.Unlock()
	if err != nil {
		return TaskRun{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return TaskRun{}, fmt.Errorf("replay expired, consumed or changed, review the draft again")
	}
	return e.RunTaskNow(ctx, t.ID, RunInput{TriggerSource: "paper_review", reviewedPolicy: policy, ParentRunID: id})
}

// The newest review wins, even if a risk or account check blocked after the
// first claim. Call with the store lock held through the admission or order.
func (s *Store) currentPaperLocked(ctx context.Context, t Task) (string, error) {
	current, err := s.getTaskLocked(ctx, t.ID)
	if err != nil {
		return "", err
	}
	now := s.now().Unix()
	if !current.Imported() || current.Status != StatusDraft || current.runLimitReached() || current.expired(now) || ComputeTaskPolicyHash(current) != ComputeTaskPolicyHash(t) {
		return "", errors.New("Paper draft changed, expired or reached its run limit")
	}
	var id, stage string
	var created, asOf int64
	err = s.db.QueryRowContext(ctx, `SELECT run_id,stage,ts,json_extract(meta_json,'$.asOf') FROM task_logs
 WHERE task_id=? AND stage IN ('paper_review','paper_claimed') ORDER BY id DESC LIMIT 1`, t.ID).Scan(&id, &stage, &created, &asOf)
	if err != nil {
		return "", err
	}
	if stage != "paper_claimed" || !OrderReviewCurrent(created, now) || !OrderReviewCurrent(asOf, now) {
		return "", errors.New("Paper review expired or superseded")
	}
	return id, nil
}

// Keep the original run visible after interruption. A fresh review alone
// cannot establish whether an earlier Paper order took effect.
func (s *Store) admitPaper(ctx context.Context, t Task, runID, review string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.currentPaperLocked(ctx, t)
	if err != nil {
		return err
	}
	if id != review {
		return errors.New("Paper review replaced")
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO task_runs
 (id,task_id,parent_run_id,trigger_source,exec_mode,status,started_at,action_taken,decision_summary,revision_version,tainted,deployment_policy)
 SELECT ?,?,?,'paper_review',?,'uncertain',?,'paper_admitted','Reconcile this Paper run before retrying.',?,?,?
 WHERE NOT EXISTS(SELECT 1 FROM task_runs WHERE task_id=? AND trigger_source='paper_review' AND status='uncertain')`,
		runID, t.ID, id, t.ExecMode, s.now().Unix(), t.ActiveRevision, t.Tainted, t.PolicyHash, t.ID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("unresolved Paper run, reconcile before retrying")
	}
	return nil
}

// ClaimPaperOrder permits one submission by the current, in-flight Hub run.
func (e *Engine) ClaimPaperOrder(ctx context.Context, t Task, runID string) error {
	e.runMu.Lock()
	active := e.inFlight[t.ID+":"+runID] != nil
	e.runMu.Unlock()
	if !active || e.killBlocked(ctx) {
		return errors.New("Paper run no longer active")
	}
	s := e.store
	s.mu.Lock()
	defer s.mu.Unlock()
	id, err := s.currentPaperLocked(ctx, t)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `UPDATE task_runs SET action_taken='paper_routing'
 WHERE id=? AND task_id=? AND parent_run_id=? AND trigger_source='paper_review' AND status='uncertain' AND action_taken='paper_admitted'`, runID, t.ID, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("Paper order already claimed or review replaced")
	}
	return nil
}
