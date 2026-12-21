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
