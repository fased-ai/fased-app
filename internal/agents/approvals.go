package agents

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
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
	return s.insertToolCall(ctx, v2.DB, tc)
}

func (s *History) insertToolCall(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, tc AgentToolCall) (AgentToolCall, error) {
	tc = safeToolRecord(tc)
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
	_, err := db.ExecContext(ctx,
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
	tc = safeToolRecord(tc)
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
	return historyWrite(ctx, v2, func(tx *sql.Tx) (AgentApproval, error) { return s.insertApproval(ctx, tx, ap) })
}

func historyWrite[T any](ctx context.Context, db *Database, write func(*sql.Tx) (T, error)) (T, error) {
	var zero T
	tx, err := db.DB.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback()
	value, err := write(tx)
	if err != nil {
		return zero, err
	}
	if err = tx.Commit(); err != nil {
		return zero, err
	}
	return value, nil
}

func workflowBinding(payload string) string {
	b, _ := json.Marshal(sha256.Sum256([]byte(payload)))
	return string(b)
}

// QueueReview creates one standalone review. A failed call, approval or
// provenance write must never leave an apparent pending action in the inbox.
func (s *History) QueueReview(ctx context.Context, thread AgentThread, tool, args string, draft Draft, tainted bool) (AgentApproval, error) {
	db, err := s.Open(ctx)
	if err != nil {
		return AgentApproval{}, err
	}
	callID, err := auth.RandomToken()
	if err != nil {
		return AgentApproval{}, err
	}
	return historyWrite(ctx, db, func(tx *sql.Tx) (AgentApproval, error) {
		threadID := thread.ID
		prefix := "wf_"
		switch thread.SourceKind {
		case "task":
			if tool != "workflow_trade_order" {
				return AgentApproval{}, errors.New("invalid workflow review")
			}
			// Bind the owner-only payload without duplicating account IDs in tool history.
			if args != draft.PayloadJSON {
				return AgentApproval{}, s.Conflict
			}
			args = workflowBinding(args)
		case "mcp":
			prefix = "mcp_"
			var n int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM approvals WHERE thread_id=? AND status='pending'", threadID).Scan(&n); err != nil {
				return AgentApproval{}, err
			}
			if n >= 5 {
				return AgentApproval{}, errors.New("pending MCP approval queue full (max 5); resolve existing items in Fased UI first")
			}
			tainted = true
		default:
			return AgentApproval{}, errors.New("invalid approval source")
		}
		msg, err := s.appendMessage(ctx, tx, AgentV2Message{ThreadID: threadID, Role: "assistant", Content: draft.Summary, Status: "awaiting_approval"})
		if err != nil {
			return AgentApproval{}, err
		}
		tc, err := s.insertToolCall(ctx, tx, AgentToolCall{ThreadID: threadID, MessageID: msg.ID, CallID: prefix + callID, ToolName: tool, Tier: ToolTierAction, ArgsJSON: args, Status: "awaiting_approval"})
		if err != nil {
			return AgentApproval{}, err
		}
		return s.insertApproval(ctx, tx, AgentApproval{ThreadID: threadID, MessageID: msg.ID, ToolCallID: tc.ID, ToolName: tool, Title: draft.Title, Summary: draft.Summary, PayloadJSON: draft.PayloadJSON, Tainted: tainted})
	})
}

func (s *History) insertApproval(ctx context.Context, tx *sql.Tx, ap AgentApproval) (AgentApproval, error) {
	ap.Title, ap.Summary = SafeAIText(ap.Title), SafeAIText(ap.Summary)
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
	_, err := tx.ExecContext(ctx,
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
	return ap, nil
}

// Read the decision and both taint sources in the same snapshot. A failed
// join must never produce an apparently clean approval.
const approvalRead = `SELECT a.id,a.thread_id,a.message_id,a.tool_call_id,a.tool_name,a.title,a.summary,a.payload_json,a.status,a.decision_note,a.created_at,a.decided_at,
 COALESCE(at.tainted,0)=1 OR COALESCE(tt.tainted_at,0)>0
 FROM approvals a LEFT JOIN approval_taint at ON at.approval_id=a.id
 LEFT JOIN thread_taint tt ON tt.thread_id=a.thread_id `

func scanApproval(row interface{ Scan(...any) error }) (AgentApproval, error) {
	var ap AgentApproval
	err := row.Scan(&ap.ID, &ap.ThreadID, &ap.MessageID, &ap.ToolCallID, &ap.ToolName, &ap.Title, &ap.Summary, &ap.PayloadJSON, &ap.Status, &ap.DecisionNote, &ap.CreatedAt, &ap.DecidedAt, &ap.Tainted)
	return ap, err
}

func (s *History) GetApproval(ctx context.Context, id string) (AgentApproval, error) {
	if !ValidID(id) {
		return AgentApproval{}, ErrApprovalNotFound
	}
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentApproval{}, err
	}
	ap, err := scanApproval(v2.DB.QueryRowContext(ctx, approvalRead+"WHERE a.id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return AgentApproval{}, ErrApprovalNotFound
	}
	return ap, err
}

func (s *History) DecideApproval(ctx context.Context, id, newStatus, note string) (AgentApproval, error) {
	note = SafeAIText(note)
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

const MaxPendingApprovals = 200

// ListPendingApprovals returns bounded pending Agent V2 approval requests.
func (s *History) ListPendingApprovals(ctx context.Context, limit int) ([]AgentApproval, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > MaxPendingApprovals {
		limit = 25
	}
	rows, err := v2.DB.QueryContext(ctx, approvalRead+"WHERE a.status='pending' ORDER BY a.created_at DESC, a.id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AgentApproval
	for rows.Next() {
		ap, err := scanApproval(rows)
		if err != nil {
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
	if tool.ThreadID != ap.ThreadID || tool.MessageID != ap.MessageID {
		return AgentToolCall{}, AgentThread{}, s.Conflict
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

// PendingApprovalBrief summarizes a queued Agent V2 approval without sensitive payload fields.
type PendingApprovalBrief struct {
	ID           string `json:"id"`
	ToolName     string `json:"toolName"`
	Title        string `json:"title"`
	Summary      string `json:"summary"`
	AllowButtons bool   `json:"allowButtons"`
}

func (s *History) TelegramApprovals(ctx context.Context, limit int) ([]PendingApprovalBrief, error) {
	items, err := s.ListPendingApprovals(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]PendingApprovalBrief, len(items))
	for i, ap := range items {
		out[i] = PendingApprovalBrief{ID: ap.ID, ToolName: ap.ToolName, Title: deliveryText(ap.Title), Summary: deliveryText(ap.Summary), AllowButtons: AllowTelegramButtonsForApproval(ap.ToolName, ap.PayloadJSON, ap.Tainted)}
	}
	return out, nil
}
