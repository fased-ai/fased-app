package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// SecurityAuditEntry is an immutable, hash-chained security audit event persisted in core.sqlite.
type SecurityAuditEntry struct {
	ID        int64  `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	EventType string `json:"eventType"`
	Actor     string `json:"actor"`
	Subject   string `json:"subject,omitempty"`
	Outcome   string `json:"outcome"`
	Detail    string `json:"detail,omitempty"`
	PrevHash  string `json:"prevHash"`
	EntryHash string `json:"entryHash"`
}

var securityAuditGate = make(chan struct{}, 1)

func beginSecurityAudit(ctx context.Context, db *sql.DB) (release func(), err error) {
	select {
	case <-ctx.Done():
		return func() {}, ctx.Err()
	case securityAuditGate <- struct{}{}:
	}
	_, err = db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS security_audit_log (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at INTEGER NOT NULL,
	event_type TEXT NOT NULL,
	actor TEXT NOT NULL,
	subject TEXT NOT NULL DEFAULT '',
	outcome TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	prev_hash TEXT NOT NULL,
	entry_hash TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_security_audit_created ON security_audit_log(created_at DESC);
`)
	return func() { <-securityAuditGate }, err
}

func (e *SecurityAuditEntry) hash() string {
	sum := sha256.Sum256(fmt.Appendf(nil, "fased-core-audit:v1|%s|%d|%s|%s|%s|%s|%s",
		e.PrevHash, e.CreatedAt, e.EventType, e.Actor, e.Subject, e.Outcome, e.Detail))
	return hex.EncodeToString(sum[:])
}

func (s *Store) auditEntry(eventType, actor, subject, outcome, detail string) SecurityAuditEntry {
	return SecurityAuditEntry{
		CreatedAt: s.now().UTC().Unix(),
		EventType: cmp.Or(redactLogString(eventType), "security.event"),
		Actor:     cmp.Or(redactLogString(actor), "system"),
		Subject:   redactLogString(subject),
		Outcome:   cmp.Or(redactLogString(outcome), "recorded"),
		Detail:    redactLogString(detail),
	}
}

// RecordSecurityAudit logs a redacted event and reports any failure to persist it.
func (s *Store) RecordSecurityAudit(ctx context.Context, eventType, actor, subject, outcome, detail string) {
	stage := "setup"
	if s != nil && s.db != nil {
		e := s.auditEntry(eventType, actor, subject, outcome, detail)
		coreLogger.Info("security audit", "event", e.EventType, "actor", e.Actor,
			"subject", e.Subject, "outcome", e.Outcome, "detail", e.Detail)
		stage = appendSecurityAudit(ctx, s.db, e)
	}
	if stage != "" {
		coreLogger.Warn("security audit persistence failed", "stage", stage)
	}
}

func appendSecurityAudit(ctx context.Context, db *sql.DB, e SecurityAuditEntry) string {
	release, err := beginSecurityAudit(ctx, db)
	defer release()
	if err != nil {
		return "setup"
	}
	return insertSecurityAudit(ctx, db, e)
}

// The caller holds the audit gate through insertion and any transaction commit.
func insertSecurityAudit(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, e SecurityAuditEntry) string {
	err := db.QueryRowContext(ctx, `SELECT entry_hash FROM security_audit_log ORDER BY id DESC LIMIT 1`).Scan(&e.PrevHash)
	if err == sql.ErrNoRows {
		e.PrevHash = strings.Repeat("0", 64)
	} else if err != nil {
		return "previous"
	}
	e.EntryHash = e.hash()
	err = db.QueryRowContext(ctx, `
INSERT INTO security_audit_log(created_at, event_type, actor, subject, outcome, detail, prev_hash, entry_hash)
VALUES(?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, e.CreatedAt, e.EventType, e.Actor, e.Subject, e.Outcome, e.Detail, e.PrevHash, e.EntryHash).Scan(&e.ID)
	if err != nil {
		return "insert"
	}
	return ""
}

// readSecurityAudit returns the verified prefix count and newest page from one snapshot.
func (s *Store) readSecurityAudit(ctx context.Context, limit int) (verified int, recent []SecurityAuditEntry, chainErr, readErr error) {
	if s == nil || s.db == nil {
		return 0, nil, nil, sql.ErrConnDone
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	release, err := beginSecurityAudit(ctx, s.db)
	defer release()
	if err != nil {
		return 0, nil, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, created_at, event_type, actor, subject, outcome, detail, prev_hash, entry_hash
FROM security_audit_log ORDER BY id ASC`)
	if err != nil {
		return 0, nil, nil, err
	}
	defer rows.Close()
	expectedPrev := strings.Repeat("0", 64)
	recent = make([]SecurityAuditEntry, limit)
	seen := 0
	for rows.Next() {
		e := &recent[seen%limit]
		if err := rows.Scan(&e.ID, &e.CreatedAt, &e.EventType, &e.Actor, &e.Subject, &e.Outcome, &e.Detail, &e.PrevHash, &e.EntryHash); err != nil {
			return verified, nil, chainErr, err
		}
		seen++
		switch {
		case chainErr != nil:
			continue
		case e.PrevHash != expectedPrev:
			chainErr = fmt.Errorf("security audit chain break at id=%d", e.ID)
		case e.EntryHash != e.hash():
			chainErr = fmt.Errorf("security audit hash mismatch at id=%d", e.ID)
		default:
			verified++
			expectedPrev = e.EntryHash
		}
	}
	// The next write position splits the circular page into two ascending runs.
	recent = recent[:min(seen, limit)]
	slices.Reverse(recent[:seen%limit])
	slices.Reverse(recent[seen%limit:])
	return verified, recent, chainErr, rows.Err()
}
