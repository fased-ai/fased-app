package agents

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
)

const (
	agentV2CompactMsgLimit  = 24
	agentV2CompactCharLimit = 48000
	KeepRecentMsgs          = 12
	agentV2SummaryMaxChars  = 4000
)

type History struct {
	Open          func(context.Context) (*Database, error)
	Loaded        func() *Database
	Dir           string
	Now           func() time.Time
	Profiles      *Profiles
	ValidateRoute func(string, string) error
	CharLimit     func(string, int) int
	Conflict      error
	sourceMu      sync.Mutex
}

// PruneAgentHistoryByProfile enforces profiles.history_days retention by removing
// expired non-archived threads (with zero pending approvals) and their cascaded rows.
func (s *History) PruneAgentHistoryByProfile(ctx context.Context) (int64, error) {
	v2 := s.Loaded()
	if v2 == nil || v2.DB == nil {
		return 0, nil
	}
	rows, err := v2.Reader().QueryContext(ctx, `SELECT id, history_days FROM profiles WHERE history_days > 0`)
	if err != nil {
		return 0, err
	}
	type profRet struct {
		id   string
		days int
	}
	var retentions []profRet
	for rows.Next() {
		var p profRet
		if rows.Scan(&p.id, &p.days) == nil && p.days > 0 {
			retentions = append(retentions, p)
		}
	}
	_ = rows.Close()
	if len(retentions) == 0 {
		return 0, nil
	}
	nowUnix := s.Now().Unix()
	var total int64
	for _, p := range retentions {
		cutoff := nowUnix - int64(p.days)*86400
		res, dErr := v2.DB.ExecContext(ctx, `
DELETE FROM threads
WHERE profile_id = ?
  AND archived = 0
  AND updated_at < ?
  AND NOT EXISTS (
    SELECT 1 FROM approvals a WHERE a.thread_id = threads.id AND a.status = 'pending'
  )`, p.id, cutoff)
		if dErr != nil {
			return total, dErr
		}
		if n, _ := res.RowsAffected(); n > 0 {
			total += n
		}
	}
	return total, nil
}

// MarkThreadTainted persistently records that untrusted external content entered threadID.
func (s *History) MarkThreadTainted(ctx context.Context, threadID, reason string) {
	v2, err := s.Open(ctx)
	if err != nil || strings.TrimSpace(threadID) == "" {
		return
	}
	cleanReason := strings.TrimSpace(reason)
	if len(cleanReason) > 160 {
		cleanReason = cleanReason[:160]
	}
	_, _ = v2.DB.ExecContext(ctx, `
INSERT INTO thread_taint(thread_id, tainted_at, taint_reason)
VALUES(?, ?, ?)
ON CONFLICT(thread_id) DO UPDATE SET
	tainted_at = CASE WHEN thread_taint.tainted_at > 0 THEN thread_taint.tainted_at ELSE excluded.tainted_at END,
	taint_reason = CASE WHEN thread_taint.taint_reason != '' THEN thread_taint.taint_reason ELSE excluded.taint_reason END
`, threadID, s.Now().UTC().Unix(), cleanReason)
}

// GetThreadTaint returns persisted taint timestamp and reason for threadID.
func (s *History) GetThreadTaint(ctx context.Context, threadID string) (int64, string) {
	v2, err := s.Open(ctx)
	if err != nil || strings.TrimSpace(threadID) == "" {
		return 0, ""
	}
	var ts int64
	var reason string
	if err := v2.DB.QueryRowContext(ctx, `SELECT tainted_at, taint_reason FROM thread_taint WHERE thread_id = ?`, threadID).Scan(&ts, &reason); err != nil {
		return 0, ""
	}
	return ts, reason
}

// IsApprovalTainted reports whether approvalID or its parent thread is tainted.
func (s *History) IsApprovalTainted(ctx context.Context, approvalID string) bool {
	v2, err := s.Open(ctx)
	if err != nil || strings.TrimSpace(approvalID) == "" {
		return false
	}
	var tainted int
	if err := v2.DB.QueryRowContext(ctx, `SELECT tainted FROM approval_taint WHERE approval_id = ?`, approvalID).Scan(&tainted); err == nil && tainted == 1 {
		return true
	}
	var threadTainted int64
	if err := v2.DB.QueryRowContext(ctx, `
SELECT COALESCE(tt.tainted_at, 0)
FROM approvals a
LEFT JOIN thread_taint tt ON tt.thread_id = a.thread_id
WHERE a.id = ?`, approvalID).Scan(&threadTainted); err == nil && threadTainted > 0 {
		return true
	}
	return false
}

func (s *History) validProfileOrDefault(ctx context.Context, profileID string) string {
	profileID = strings.TrimSpace(profileID)
	profiles, err := s.Profiles.ListAgentProfiles(ctx)
	if err == nil && len(profiles) > 0 {
		for _, p := range profiles {
			if p.ID == profileID {
				return p.ID
			}
		}
		if profileID == "" {
			return profiles[0].ID
		}
	}
	if profileID != "" && ValidID(profileID) {
		return profileID
	}
	return "wen-operator"
}

func (s *History) CreateThread(ctx context.Context, profileID, title, connectionRef, model string) (AgentThread, error) {
	return s.create(ctx, s.validProfileOrDefault(ctx, profileID), title, connectionRef, model, "", "")
}

// SourceThread serializes discovery with creation. Bind the source in the
// INSERT so a failed assignment cannot leave a detached conversation.
func (s *History) SourceThread(ctx context.Context, profileID, kind, ref, title string) (AgentThread, error) {
	s.sourceMu.Lock()
	defer s.sourceMu.Unlock()
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentThread{}, err
	}
	profileID = s.validProfileOrDefault(ctx, profileID)
	var id string
	if kind == "automation" {
		err = v2.DB.QueryRowContext(ctx, "SELECT id FROM threads WHERE source_kind='automation' AND title=? AND archived=0 ORDER BY updated_at DESC LIMIT 1", title).Scan(&id)
	} else {
		err = v2.DB.QueryRowContext(ctx, "SELECT id FROM threads WHERE profile_id=? AND source_kind=? AND source_ref=? AND archived=0 ORDER BY updated_at DESC LIMIT 1", profileID, kind, ref).Scan(&id)
	}
	if err == nil {
		return s.getThreadRow(ctx, v2, id)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return AgentThread{}, err
	}
	return s.create(ctx, profileID, title, "", "", kind, ref)
}

func (s *History) create(ctx context.Context, profileID, title, connectionRef, model, kind, ref string) (AgentThread, error) {

	v2, err := s.Open(ctx)
	if err != nil {
		return AgentThread{}, err
	}
	title = SanitizeTitle(title, "New chat")
	if err := s.ValidateRoute(connectionRef, model); err != nil {
		return AgentThread{}, err
	}
	id, err := auth.RandomToken()
	if err != nil {
		return AgentThread{}, err
	}
	now := s.Now().Unix()
	t := AgentThread{
		ID: id, SourceKind: kind, SourceRef: ref,
		ProfileID:     profileID,
		Title:         title,
		ConnectionRef: connectionRef,
		Model:         model,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	_, err = v2.DB.ExecContext(ctx,
		`INSERT INTO threads(id,profile_id,title,connection_ref,model,summary,archived,created_at,updated_at,source_kind,source_ref) VALUES(?,?,?,?,?,'',0,?,?,?,?)`,
		t.ID, t.ProfileID, t.Title, t.ConnectionRef, t.Model, t.CreatedAt, t.UpdatedAt, kind, ref,
	)
	if err != nil {
		return AgentThread{}, err
	}
	return t, nil
}

func (s *History) ListThreads(ctx context.Context, profileID string, includeArchived bool) ([]AgentThread, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return nil, err
	}
	profileID = strings.TrimSpace(profileID)
	query := `
SELECT t.id, t.profile_id, t.title, t.connection_ref, t.model, t.summary, t.source_kind, t.source_ref, t.archived, t.created_at, t.updated_at,
	(SELECT COUNT(*) FROM messages m WHERE m.thread_id = t.id),
	(SELECT COUNT(*) FROM approvals a WHERE a.thread_id = t.id AND a.status = 'pending')
FROM threads t
WHERE (? = '' OR t.profile_id = ?)
  AND (? = 1 OR t.archived = 0)
ORDER BY t.updated_at DESC, t.created_at DESC
LIMIT 200`
	archivedFlag := 0
	if includeArchived {
		archivedFlag = 1
	}
	rows, err := v2.Reader().QueryContext(ctx, query, profileID, profileID, archivedFlag)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentThread{}
	for rows.Next() {
		var t AgentThread
		var arch int
		if err := rows.Scan(&t.ID, &t.ProfileID, &t.Title, &t.ConnectionRef, &t.Model, &t.Summary, &t.SourceKind, &t.SourceRef, &arch, &t.CreatedAt, &t.UpdatedAt, &t.MessageCount, &t.PendingApprovals); err != nil {
			return nil, err
		}
		t.Archived = arch != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *History) ListTaskThreadLinks(ctx context.Context, profileID string) (TaskThreadLinks, error) {
	out := TaskThreadLinks{
		ByTask: map[string]string{},
		ByRun:  map[string]string{},
	}
	if s == nil {
		return out, nil
	}
	v2 := s.Loaded()
	if v2 == nil {
		if s.Dir == "" {
			return out, nil
		}
		if _, err := os.Stat(filepath.Join(s.Dir, "agents.sqlite")); errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		var err error
		v2, err = s.Open(ctx)
		if err != nil {
			return out, err
		}
	}
	profileID = strings.TrimSpace(profileID)
	rows, err := v2.Reader().QueryContext(ctx, `
SELECT r.run_id, r.task_id, r.thread_id
FROM task_run_threads r
JOIN threads t ON t.id = r.thread_id
WHERE (? = '' OR t.profile_id = ?)
  AND t.archived = 0
ORDER BY r.created_at DESC, r.run_id DESC
LIMIT 500`, profileID, profileID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var runID, taskID, threadID string
		if err := rows.Scan(&runID, &taskID, &threadID); err != nil {
			return out, err
		}
		out.ByRun[runID] = threadID
		if _, exists := out.ByTask[taskID]; !exists {
			out.ByTask[taskID] = threadID
		}
	}
	return out, rows.Err()
}

func (s *History) getThreadRow(ctx context.Context, v2 *Database, id string) (AgentThread, error) {
	if !ValidID(id) {
		return AgentThread{}, ErrThreadNotFound
	}
	var t AgentThread
	var arch int
	err := v2.Reader().QueryRowContext(ctx,
		`SELECT id,profile_id,title,connection_ref,model,summary,source_kind,source_ref,archived,created_at,updated_at FROM threads WHERE id=?`,
		id,
	).Scan(&t.ID, &t.ProfileID, &t.Title, &t.ConnectionRef, &t.Model, &t.Summary, &t.SourceKind, &t.SourceRef, &arch, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentThread{}, ErrThreadNotFound
	}
	if err != nil {
		return AgentThread{}, err
	}
	t.Archived = arch != 0
	var taintedAt int64
	if err := v2.Reader().QueryRowContext(ctx, `SELECT COALESCE(tainted_at, 0) FROM thread_taint WHERE thread_id=?`, id).Scan(&taintedAt); err == nil && taintedAt > 0 {
		t.TaintedAt = taintedAt
	}
	return t, nil
}

var (
	ErrThreadNotFound   = errors.New("thread not found")
	ErrApprovalNotFound = errors.New("approval not found")
)

func (s *History) GetThread(ctx context.Context, id string) (AgentThreadDetail, error) {
	return s.GetThreadPage(ctx, id, 0, 0)
}

func (s *History) GetThreadPage(ctx context.Context, id string, limit, beforeSeq int) (AgentThreadDetail, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentThreadDetail{}, err
	}
	thread, err := s.getThreadRow(ctx, v2, id)
	if err != nil {
		return AgentThreadDetail{}, err
	}
	if limit < 0 {
		limit = 0
	}
	if limit > 500 {
		limit = 500
	}
	var totalMsgs int
	if err := v2.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE thread_id=?`, id).Scan(&totalMsgs); err != nil {
		return AgentThreadDetail{}, err
	}
	var msgRows *sql.Rows
	if limit > 0 {
		if beforeSeq > 0 {
			msgRows, err = v2.Reader().QueryContext(ctx,
				`SELECT id,thread_id,seq,role,content,reasoning,status,model,provider,call_id,tool_name,input_tokens,output_tokens,cached_tokens,error_text,created_at
				 FROM messages WHERE thread_id=? AND seq<? ORDER BY seq DESC LIMIT ?`,
				id, beforeSeq, limit+1,
			)
		} else {
			msgRows, err = v2.Reader().QueryContext(ctx,
				`SELECT id,thread_id,seq,role,content,reasoning,status,model,provider,call_id,tool_name,input_tokens,output_tokens,cached_tokens,error_text,created_at
				 FROM messages WHERE thread_id=? ORDER BY seq DESC LIMIT ?`,
				id, limit+1,
			)
		}
	} else {
		msgRows, err = v2.Reader().QueryContext(ctx,
			`SELECT id,thread_id,seq,role,content,reasoning,status,model,provider,call_id,tool_name,input_tokens,output_tokens,cached_tokens,error_text,created_at
			 FROM messages WHERE thread_id=? ORDER BY seq ASC`,
			id,
		)
	}
	if err != nil {
		return AgentThreadDetail{}, err
	}
	msgs := []AgentV2Message{}
	for msgRows.Next() {
		var m AgentV2Message
		if err := msgRows.Scan(&m.ID, &m.ThreadID, &m.Seq, &m.Role, &m.Content, &m.Reasoning, &m.Status, &m.Model, &m.Provider, &m.CallID, &m.ToolName, &m.InputTokens, &m.OutputTokens, &m.CachedTokens, &m.ErrorText, &m.CreatedAt); err != nil {
			msgRows.Close()
			return AgentThreadDetail{}, err
		}
		msgs = append(msgs, safeMessage(m))
	}
	if err := msgRows.Err(); err != nil {
		msgRows.Close()
		return AgentThreadDetail{}, err
	}
	msgRows.Close()

	hasMore := false
	nextBeforeSeq := 0
	if limit > 0 {
		if len(msgs) > limit {
			hasMore = true
			msgs = msgs[:limit]
		}
		// Reverse DESC page back into chronological ASC order.
		for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
			msgs[i], msgs[j] = msgs[j], msgs[i]
		}
		if hasMore && len(msgs) > 0 {
			nextBeforeSeq = msgs[0].Seq
		}
	}
	msgIdx := make(map[string]int, len(msgs))
	for i, m := range msgs {
		msgIdx[m.ID] = i
	}

	tcRows, err := v2.Reader().QueryContext(ctx,
		`SELECT id,thread_id,message_id,call_id,tool_name,tier,args_json,status,result_json,error_text,created_at,completed_at
		 FROM tool_calls WHERE thread_id=? ORDER BY created_at ASC, id ASC`,
		id,
	)
	if err != nil {
		return AgentThreadDetail{}, err
	}
	for tcRows.Next() {
		var tc AgentToolCall
		if err := tcRows.Scan(&tc.ID, &tc.ThreadID, &tc.MessageID, &tc.CallID, &tc.ToolName, &tc.Tier, &tc.ArgsJSON, &tc.Status, &tc.ResultJSON, &tc.ErrorText, &tc.CreatedAt, &tc.CompletedAt); err != nil {
			tcRows.Close()
			return AgentThreadDetail{}, err
		}
		if idx, ok := msgIdx[tc.MessageID]; ok {
			msgs[idx].ToolCalls = append(msgs[idx].ToolCalls, tc)
		}
	}
	if err := tcRows.Err(); err != nil {
		tcRows.Close()
		return AgentThreadDetail{}, err
	}
	tcRows.Close()

	apRows, err := v2.Reader().QueryContext(ctx,
		`SELECT a.id,a.thread_id,a.message_id,a.tool_call_id,a.tool_name,a.title,a.summary,a.payload_json,a.status,a.decision_note,a.created_at,a.decided_at,COALESCE(at.tainted,0)
		 FROM approvals a
		 LEFT JOIN approval_taint at ON at.approval_id = a.id
		 WHERE a.thread_id=? ORDER BY a.created_at ASC, a.id ASC`,
		id,
	)
	if err != nil {
		return AgentThreadDetail{}, err
	}
	pending := []AgentApproval{}
	for apRows.Next() {
		var ap AgentApproval
		var apTainted int
		if err := apRows.Scan(&ap.ID, &ap.ThreadID, &ap.MessageID, &ap.ToolCallID, &ap.ToolName, &ap.Title, &ap.Summary, &ap.PayloadJSON, &ap.Status, &ap.DecisionNote, &ap.CreatedAt, &ap.DecidedAt, &apTainted); err != nil {
			apRows.Close()
			return AgentThreadDetail{}, err
		}
		ap.Tainted = apTainted != 0 || thread.TaintedAt > 0
		if idx, ok := msgIdx[ap.MessageID]; ok {
			msgs[idx].Approvals = append(msgs[idx].Approvals, ap)
		}
		if ap.Status == "pending" {
			pending = append(pending, ap)
		}
	}
	if err := apRows.Err(); err != nil {
		apRows.Close()
		return AgentThreadDetail{}, err
	}
	apRows.Close()

	thread.MessageCount = totalMsgs
	thread.PendingApprovals = len(pending)
	return AgentThreadDetail{
		Thread:           thread,
		Messages:         msgs,
		PendingApprovals: pending,
		HasMore:          hasMore,
		NextBeforeSeq:    nextBeforeSeq,
	}, nil
}

type ThreadUpdateInput struct {
	Title         *string `json:"title,omitempty"`
	Archived      *bool   `json:"archived,omitempty"`
	ConnectionRef *string `json:"connectionRef,omitempty"`
	Model         *string `json:"model,omitempty"`
}

func (s *History) UpdateThread(ctx context.Context, id string, patch ThreadUpdateInput) (AgentThread, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentThread{}, err
	}
	t, err := s.getThreadRow(ctx, v2, id)
	if err != nil {
		return AgentThread{}, err
	}
	if patch.Title != nil {
		title := SanitizeTitle(*patch.Title, "")
		if title == "" {
			return AgentThread{}, errors.New("thread title cannot be empty")
		}
		t.Title = title
	}
	if patch.Archived != nil {
		t.Archived = *patch.Archived
	}
	if patch.ConnectionRef != nil {
		t.ConnectionRef = *patch.ConnectionRef
	}
	if patch.Model != nil {
		t.Model = *patch.Model
	}
	if patch.ConnectionRef != nil || patch.Model != nil {
		if err := s.ValidateRoute(t.ConnectionRef, t.Model); err != nil {
			return AgentThread{}, err
		}
	}
	t.UpdatedAt = s.Now().Unix()
	arch := 0
	if t.Archived {
		arch = 1
	}
	res, err := v2.DB.ExecContext(ctx,
		`UPDATE threads SET title=?, archived=?, connection_ref=?, model=?, updated_at=? WHERE id=?`,
		t.Title, arch, t.ConnectionRef, t.Model, t.UpdatedAt, t.ID,
	)
	if err != nil {
		return AgentThread{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return AgentThread{}, ErrThreadNotFound
	}
	return t, nil
}

func (s *History) DeleteThread(ctx context.Context, id string) error {
	if !ValidID(id) {
		return ErrThreadNotFound
	}
	v2, err := s.Open(ctx)
	if err != nil {
		return err
	}
	res, err := v2.DB.ExecContext(ctx, `DELETE FROM threads WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return ErrThreadNotFound
	}
	return nil
}

func (s *History) AppendMessage(ctx context.Context, m AgentV2Message) (AgentV2Message, error) {
	v2, err := s.Open(ctx)
	if err != nil {
		return AgentV2Message{}, err
	}
	return historyWrite(ctx, v2, func(tx *sql.Tx) (AgentV2Message, error) { return s.appendMessage(ctx, tx, m) })
}

func (s *History) appendMessage(ctx context.Context, tx *sql.Tx, m AgentV2Message) (AgentV2Message, error) {
	m = safeMessage(m)
	if m.ID == "" {
		id, err := auth.RandomToken()
		if err != nil {
			return AgentV2Message{}, err
		}
		m.ID = id
	}
	if m.Status == "" {
		m.Status = "completed"
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = s.Now().Unix()
	}
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM threads WHERE id=?`, m.ThreadID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AgentV2Message{}, ErrThreadNotFound
		}
		return AgentV2Message{}, err
	}
	var maxSeq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM messages WHERE thread_id=?`, m.ThreadID).Scan(&maxSeq); err != nil {
		return AgentV2Message{}, err
	}
	m.Seq = maxSeq + 1
	_, err := tx.ExecContext(ctx,
		`INSERT INTO messages(id,thread_id,seq,role,content,reasoning,status,model,provider,call_id,tool_name,input_tokens,output_tokens,cached_tokens,error_text,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.ThreadID, m.Seq, m.Role, m.Content, m.Reasoning, m.Status, m.Model, m.Provider, m.CallID, m.ToolName, m.InputTokens, m.OutputTokens, m.CachedTokens, m.ErrorText, m.CreatedAt,
	)
	if err != nil {
		return AgentV2Message{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE threads SET updated_at=? WHERE id=?`, m.CreatedAt, m.ThreadID); err != nil {
		return AgentV2Message{}, err
	}
	return m, nil
}

func (s *History) UpdateMessage(ctx context.Context, m AgentV2Message) error {
	m = safeMessage(m)
	v2, err := s.Open(ctx)
	if err != nil {
		return err
	}
	res, err := v2.DB.ExecContext(ctx,
		`UPDATE messages SET content=?, reasoning=?, status=?, model=?, provider=?, input_tokens=?, output_tokens=?, cached_tokens=?, error_text=? WHERE id=?`,
		m.Content, m.Reasoning, m.Status, m.Model, m.Provider, m.InputTokens, m.OutputTokens, m.CachedTokens, m.ErrorText, m.ID,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("message not found")
	}
	_, err = v2.DB.ExecContext(ctx, `UPDATE threads SET updated_at=? WHERE id=?`, s.Now().Unix(), m.ThreadID)
	return err
}

type AgentCompactResult struct {
	Thread        AgentThread `json:"thread"`
	Compacted     bool        `json:"compacted"`
	CompactedMsgs int         `json:"compactedMessages"`
	RemainingMsgs int         `json:"remainingMessages"`
	SummaryChars  int         `json:"summaryChars"`
}

func summarizeV2Messages(existingSummary string, older []AgentV2Message, maxChars int) string {
	if maxChars <= 0 {
		maxChars = agentV2SummaryMaxChars
	}
	var olderSB strings.Builder
	for _, m := range older {
		if m.Role == "user" || m.Role == "assistant" {
			line := SanitizeTitle(m.Content, "")
			if line == "" && len(m.ToolCalls) > 0 {
				var names []string
				for _, tc := range m.ToolCalls {
					names = append(names, tc.ToolName+"("+tc.Status+")")
				}
				line = "tools: " + strings.Join(names, ", ")
			}
			if line != "" {
				olderSB.WriteString(m.Role)
				olderSB.WriteString(": ")
				olderSB.WriteString(line)
				olderSB.WriteByte('\n')
			}
		}
	}
	olderBlock := strings.TrimSpace(olderSB.String())
	trimmedExisting := strings.TrimSpace(existingSummary)
	if olderBlock == "" {
		return trimmedExisting
	}
	if trimmedExisting != "" {
		existingTail := strings.TrimPrefix(trimmedExisting, "...")
		if trimmedExisting == olderBlock || strings.Contains(trimmedExisting, olderBlock) || (existingTail != "" && strings.HasSuffix(olderBlock, existingTail)) {
			return trimmedExisting
		}
	}
	var newSummary string
	if trimmedExisting != "" && (strings.HasPrefix(olderBlock, trimmedExisting) || (strings.TrimPrefix(trimmedExisting, "...") != "" && strings.Contains(olderBlock, strings.TrimPrefix(trimmedExisting, "...")))) {
		newSummary = olderBlock
	} else {
		var sb strings.Builder
		if trimmedExisting != "" {
			sb.WriteString(trimmedExisting)
			sb.WriteString("\n---\n")
		}
		sb.WriteString(olderBlock)
		newSummary = strings.TrimSpace(sb.String())
	}
	runes := []rune(newSummary)
	if len(runes) > maxChars {
		if maxChars > 3 {
			// Keep the newest tail of the summary when bounding.
			newSummary = "..." + string(runes[len(runes)-maxChars+3:])
		} else {
			newSummary = string(runes[len(runes)-maxChars:])
		}
	}
	return newSummary
}

// CompactThread explicitly rolls completed conversation turns into the persistent
// thread summary without deleting historical rows from `messages`.
func (s *History) CompactThread(ctx context.Context, threadID string, keepRecent int) (AgentCompactResult, error) {
	if keepRecent < 0 || keepRecent > 200 {
		return AgentCompactResult{}, errors.New("keepRecent must be between 0 and 200")
	}
	detail, err := s.GetThread(ctx, threadID)
	if err != nil {
		return AgentCompactResult{}, err
	}
	msgs := detail.Messages
	existing := strings.TrimSpace(detail.Thread.Summary)
	if len(msgs) == 0 {
		return AgentCompactResult{
			Thread:       detail.Thread,
			SummaryChars: len([]rune(existing)),
		}, nil
	}

	var cut int
	if keepRecent > 0 {
		if len(msgs) <= keepRecent {
			return AgentCompactResult{
				Thread:        detail.Thread,
				RemainingMsgs: len(msgs),
				SummaryChars:  len([]rune(existing)),
			}, nil
		}
		cut = len(msgs) - keepRecent
		// Never split an assistant tool-call message from its immediately following tool messages.
		for cut > 0 && msgs[cut].Role == "tool" {
			cut--
		}
		if cut <= 0 {
			return AgentCompactResult{
				Thread:        detail.Thread,
				RemainingMsgs: len(msgs),
				SummaryChars:  len([]rune(existing)),
			}, nil
		}
	} else if len(msgs) > 8 {
		cut = len(msgs) - 6
		for cut > 0 && msgs[cut].Role == "tool" {
			cut--
		}
		if cut <= 0 {
			cut = len(msgs)
		}
	} else {
		cut = len(msgs)
	}

	older := msgs[:cut]
	recent := msgs[cut:]
	newSummary := summarizeV2Messages(existing, older, agentV2SummaryMaxChars)
	if newSummary == "" || newSummary == existing {
		return AgentCompactResult{
			Thread:        detail.Thread,
			RemainingMsgs: len(msgs),
			SummaryChars:  len([]rune(existing)),
		}, nil
	}

	v2, err := s.Open(ctx)
	if err != nil {
		return AgentCompactResult{}, err
	}
	if _, err := v2.DB.ExecContext(ctx, `UPDATE threads SET summary=? WHERE id=?`, newSummary, detail.Thread.ID); err != nil {
		return AgentCompactResult{}, err
	}
	detail.Thread.Summary = newSummary
	return AgentCompactResult{
		Thread:        detail.Thread,
		Compacted:     true,
		CompactedMsgs: len(older),
		RemainingMsgs: len(recent),
		SummaryChars:  len([]rune(newSummary)),
	}, nil
}

func (s *History) ContextWindowForModel(ctx context.Context, detail AgentThreadDetail, modelID string, persist bool) (string, []AgentV2Message, error) {
	msgs := detail.Messages
	totalChars := 0
	for _, m := range msgs {
		totalChars += len(m.Content) + len(m.Reasoning)
		for _, tc := range m.ToolCalls {
			totalChars += len(tc.ArgsJSON) + len(tc.ResultJSON)
		}
	}
	charLimit := s.CharLimit(modelID, agentV2CompactCharLimit)
	summary := detail.Thread.Summary
	if len(msgs) <= agentV2CompactMsgLimit && totalChars <= charLimit {
		return summary, msgs, nil
	}
	if len(msgs) <= KeepRecentMsgs {
		return summary, msgs, nil
	}
	cut := len(msgs) - KeepRecentMsgs
	// Never split an assistant tool-call message from its immediately following tool messages.
	for cut > 0 && msgs[cut].Role == "tool" {
		cut--
	}
	if cut <= 0 {
		return summary, msgs, nil
	}
	older := msgs[:cut]
	recent := msgs[cut:]

	newSummary := summarizeV2Messages(summary, older, agentV2SummaryMaxChars)
	if persist && newSummary != summary {
		if v2, err := s.Open(ctx); err == nil {
			_, _ = v2.DB.ExecContext(ctx, `UPDATE threads SET summary=? WHERE id=?`, newSummary, detail.Thread.ID)
		}
	}
	return newSummary, recent, nil
}

// buildToolResultJSON encodes a tool response within the bounded output limit.

// ProviderChats returns titles only, including archived and inherited profile routes.
func (s *History) ProviderChats(ctx context.Context, ref, model, defaultModel string, profiles map[string]string) ([]string, error) {
	db, err := s.Open(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.Reader().QueryContext(ctx, "SELECT title,connection_ref,profile_id,model FROM threads WHERE connection_ref=? OR connection_ref='' ORDER BY updated_at DESC", ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var titles []string
	for rows.Next() {
		var title, account, profile, selected string
		if err := rows.Scan(&title, &account, &profile, &selected); err != nil {
			return nil, err
		}
		inherited, bound := profiles[profile]
		if account != ref && !bound {
			continue
		}
		if selected == "" {
			selected = inherited
		}
		if selected == "" {
			selected = defaultModel
		}
		if model == "" || selected == model {
			titles = append(titles, title)
		}
	}
	return titles, rows.Err()
}
