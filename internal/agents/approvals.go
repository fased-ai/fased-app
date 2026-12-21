package agents

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/auth"
)

func (s *History) CreateToolCall(ctx context.Context, tc AgentToolCall) (AgentToolCall, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentToolCall{}, err
	}
	if tc.ID == "" {
		id, err := auth.RandomToken()
		if err != nil {
			return AgentToolCall{}, err
		}
		tc.ID = id
	}
	if tc.CreatedAt == 0 {
		tc.CreatedAt = s.Now().Unix()
	}
	_, err = v2.DB.ExecContext(ctx,
		`INSERT INTO tool_calls(id,thread_id,message_id,call_id,tool_name,tier,args_json,status,result_json,error_text,created_at,completed_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		tc.ID, tc.ThreadID, tc.MessageID, tc.CallID, tc.ToolName, tc.Tier, tc.ArgsJSON, tc.Status, tc.ResultJSON, tc.ErrorText, tc.CreatedAt, tc.CompletedAt,
	)
	if err != nil {
		return AgentToolCall{}, err
	}
	return tc, nil
}

func (s *History) UpdateToolCall(ctx context.Context, tc AgentToolCall) error {
	v2, err := s.Open(ctx)
	if err != nil {
		return err
	}
	_, err = v2.DB.ExecContext(ctx,
		`UPDATE tool_calls SET status=?, result_json=?, error_text=?, completed_at=? WHERE id=?`,
		tc.Status, tc.ResultJSON, tc.ErrorText, tc.CompletedAt, tc.ID,
	)
	return err
}

func (s *History) getToolCall(ctx context.Context, v2 *Database, id string) (AgentToolCall, error) {
	var tc AgentToolCall
	err := v2.DB.QueryRowContext(ctx,
		`SELECT id,thread_id,message_id,call_id,tool_name,tier,args_json,status,result_json,error_text,created_at,completed_at
		 FROM tool_calls WHERE id=?`, id,
	).Scan(&tc.ID, &tc.ThreadID, &tc.MessageID, &tc.CallID, &tc.ToolName, &tc.Tier, &tc.ArgsJSON, &tc.Status, &tc.ResultJSON, &tc.ErrorText, &tc.CreatedAt, &tc.CompletedAt)
	return tc, err
}

func (s *History) CreateApproval(ctx context.Context, ap AgentApproval) (AgentApproval, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentApproval{}, err
	}
	if ap.ID == "" {
		id, err := auth.RandomToken()
		if err != nil {
			return AgentApproval{}, err
		}
		ap.ID = id
	}
	if ap.Status == "" {
		ap.Status = "pending"
	}
	if ap.CreatedAt == 0 {
		ap.CreatedAt = s.Now().Unix()
	}
	tx, err := v2.DB.BeginTx(ctx, nil)
	if err != nil {
		return AgentApproval{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO approvals(id,thread_id,message_id,tool_call_id,tool_name,title,summary,payload_json,status,decision_note,created_at,decided_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		ap.ID, ap.ThreadID, ap.MessageID, ap.ToolCallID, ap.ToolName, ap.Title, ap.Summary, ap.PayloadJSON, ap.Status, ap.DecisionNote, ap.CreatedAt, ap.DecidedAt,
	)
	if err != nil {
		return AgentApproval{}, err
	}
	if ap.Tainted {
		if _, err = tx.ExecContext(ctx, `INSERT INTO approval_taint(approval_id, tainted) VALUES(?, 1)`, ap.ID); err != nil {
			return AgentApproval{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return AgentApproval{}, err
	}
	return ap, nil
}

func (s *History) GetApproval(ctx context.Context, id string) (AgentApproval, error) {
	if !ValidID(id) {
		return AgentApproval{}, ErrApprovalNotFound
	}
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentApproval{}, err
	}
	var ap AgentApproval
	err = v2.DB.QueryRowContext(ctx,
		`SELECT id,thread_id,message_id,tool_call_id,tool_name,title,summary,payload_json,status,decision_note,created_at,decided_at
		 FROM approvals WHERE id=?`, id,
	).Scan(&ap.ID, &ap.ThreadID, &ap.MessageID, &ap.ToolCallID, &ap.ToolName, &ap.Title, &ap.Summary, &ap.PayloadJSON, &ap.Status, &ap.DecisionNote, &ap.CreatedAt, &ap.DecidedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentApproval{}, ErrApprovalNotFound
	}
	if err == nil {
		ap.Tainted = s.IsApprovalTainted(ctx, ap.ID)
	}
	return ap, err
}

func (s *History) DecideApproval(ctx context.Context, id, newStatus, note string) (AgentApproval, error) {
	if newStatus != "approved" && newStatus != "rejected" {
		return AgentApproval{}, errors.New("invalid approval status")
	}
	if !ValidID(id) {
		return AgentApproval{}, ErrApprovalNotFound
	}
	if len(note) > 1000 || !utf8.ValidString(note) {
		return AgentApproval{}, errors.New("invalid approval note")
	}
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentApproval{}, err
	}
	now := s.Now().Unix()
	res, err := v2.DB.ExecContext(ctx,
		`UPDATE approvals SET status=?, decision_note=?, decided_at=? WHERE id=? AND status='pending'`,
		newStatus, strings.TrimSpace(note), now, id,
	)
	if err != nil {
		return AgentApproval{}, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		if _, gerr := s.GetApproval(ctx, id); errors.Is(gerr, ErrApprovalNotFound) {
			return AgentApproval{}, ErrApprovalNotFound
		}
		return AgentApproval{}, s.Conflict
	}
	return s.GetApproval(ctx, id)
}

func (s *History) PendingApprovalsCountForMessage(ctx context.Context, messageID string) (int, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return 0, err
	}
	var n int
	err = v2.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM approvals WHERE message_id=? AND status='pending'`, messageID,
	).Scan(&n)
	return n, err
}

// ListPendingApprovals returns bounded pending Agent V2 approval requests.
func (s *History) ListPendingApprovals(ctx context.Context, limit int) ([]AgentApproval, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := v2.DB.QueryContext(ctx,
		`SELECT id,thread_id,message_id,tool_call_id,tool_name,title,summary,payload_json,status,decision_note,created_at,decided_at
		 FROM approvals WHERE status='pending' ORDER BY created_at DESC, id DESC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AgentApproval
	for rows.Next() {
		var ap AgentApproval
		if err := rows.Scan(&ap.ID, &ap.ThreadID, &ap.MessageID, &ap.ToolCallID, &ap.ToolName, &ap.Title, &ap.Summary, &ap.PayloadJSON, &ap.Status, &ap.DecisionNote, &ap.CreatedAt, &ap.DecidedAt); err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

func (s *History) ApprovalContext(ctx context.Context, ap AgentApproval) (AgentToolCall, AgentThread, error) {
	db, err := s.Open(ctx)
	if err != nil {
		return AgentToolCall{}, AgentThread{}, err
	}
	tool, err := s.getToolCall(ctx, db, ap.ToolCallID)
	if err != nil {
		return AgentToolCall{}, AgentThread{}, err
	}
	thread, err := s.getThreadRow(ctx, db, ap.ThreadID)
	return tool, thread, err
}
func (s *History) Pending(ctx context.Context, threadID string) (int, error) {
	db := s.Loaded()
	if db == nil {
		return 0, errors.New("agent history unavailable")
	}
	var n int
	err := db.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM approvals WHERE status='pending' AND (?='' OR thread_id=?)", threadID, threadID).Scan(&n)
	return n, err
}
func (s *History) CompleteMessage(ctx context.Context, id string) error {
	db, err := s.Open(ctx)
	if err != nil {
		return err
	}
	_, err = db.DB.ExecContext(ctx, "UPDATE messages SET status='completed' WHERE id=? AND NOT EXISTS(SELECT 1 FROM approvals WHERE message_id=? AND status='pending')", id, id)
	return err
}
