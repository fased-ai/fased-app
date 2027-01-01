package custody

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type sqlExecQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func computeAuditEntryHashV1(prevHash string, entry AuditEntry) string {
	canon := AuditEntry{
		ID:         entry.ID,
		WalletID:   entry.WalletID,
		Action:     entry.Action,
		Actor:      entry.Actor,
		Summary:    entry.Summary,
		PolicyHash: entry.PolicyHash,
		Timestamp:  entry.Timestamp,
		PrevHash:   prevHash,
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(append([]byte("fased-audit-chain:v1:"+prevHash+"\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

func computeAuditEntryHashV2(hmacKey []byte, prevHash string, entry AuditEntry) string {
	canon := AuditEntry{
		ID:         entry.ID,
		WalletID:   entry.WalletID,
		Action:     entry.Action,
		Actor:      entry.Actor,
		Summary:    entry.Summary,
		PolicyHash: entry.PolicyHash,
		Timestamp:  entry.Timestamp,
		PrevHash:   prevHash,
	}
	raw, _ := json.Marshal(canon)
	mac := hmac.New(sha256.New, hmacKey)
	_, _ = mac.Write([]byte("fased-audit-chain:v2:" + prevHash + "\x00"))
	_, _ = mac.Write(raw)
	return "v2:" + hex.EncodeToString(mac.Sum(nil))
}

func computeAuditAnchorMAC(hmacKey []byte, count int, headHash string) string {
	mac := hmac.New(sha256.New, hmacKey)
	_, _ = mac.Write([]byte(fmt.Sprintf("fased-audit-anchor:v1:%d:%s", count, headHash)))
	return hex.EncodeToString(mac.Sum(nil))
}

const insertAuditSQL = `INSERT INTO audit_log(id, wallet_id, payload_json, timestamp) VALUES (?, ?, ?, ?)`

func (s *Service) makeAuditEntry(prevHash, walletID, action, actor, summary, policyHash string) (AuditEntry, string, error) {
	id, err := randomHexID("aud", 8)
	if err != nil {
		return AuditEntry{}, "", err
	}
	entry := AuditEntry{
		ID:         id,
		WalletID:   walletID,
		Action:     action,
		Actor:      actor,
		Summary:    summary,
		PolicyHash: policyHash,
		Timestamp:  s.now().UTC().Unix(),
		PrevHash:   prevHash,
	}
	if len(s.auditHMACKey) == 32 {
		entry.EntryHash = computeAuditEntryHashV2(s.auditHMACKey, prevHash, entry)
	} else {
		entry.EntryHash = computeAuditEntryHashV1(prevHash, entry)
	}
	raw, err := json.Marshal(entry)
	return entry, string(raw), err
}

func (s *Service) writeAuditAnchor(ctx context.Context, q sqlExecQuerier, nextCount int, head string) error {
	anchorMAC := ""
	if len(s.auditHMACKey) == 32 {
		anchorMAC = computeAuditAnchorMAC(s.auditHMACKey, nextCount, head)
	}
	result, err := q.ExecContext(ctx,
		`UPDATE signer_meta SET audit_head_hash = ?, audit_count = ?, audit_anchor_mac = ? WHERE id = 1`,
		head, nextCount, anchorMAC,
	)
	return requireSignerRow(result, err)
}

func requireSignerRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("expected one signer row to be written")
	}
	return nil
}

func (s *Service) appendAuditExecLocked(ctx context.Context, q sqlExecQuerier, walletID, action, actor, summary, policyHash string) error {
	var prevHash string
	var prevRaw string
	if err := q.QueryRowContext(ctx, `SELECT payload_json FROM audit_log ORDER BY rowid DESC LIMIT 1`).Scan(&prevRaw); err == nil && prevRaw != "" {
		var prev AuditEntry
		if json.Unmarshal([]byte(prevRaw), &prev) == nil && prev.EntryHash != "" {
			prevHash = prev.EntryHash
		}
	}
	entry, raw, err := s.makeAuditEntry(prevHash, walletID, action, actor, summary, policyHash)
	if err != nil {
		return err
	}
	if err := requireSignerRow(q.ExecContext(ctx, insertAuditSQL, entry.ID, entry.WalletID, raw, entry.Timestamp)); err != nil {
		return err
	}
	var curCount int
	if err := q.QueryRowContext(ctx, `SELECT audit_count FROM signer_meta WHERE id = 1`).Scan(&curCount); err != nil {
		return fmt.Errorf("read signer audit count: %w", err)
	}
	return s.writeAuditAnchor(ctx, q, curCount+1, entry.EntryHash)
}

func (s *Service) appendAuditLocked(ctx context.Context, walletID, action, actor, summary, policyHash string) error {
	return s.appendAuditExecLocked(ctx, s.db, walletID, action, actor, summary, policyHash)
}

// VerifyAuditChain walks the tamper-evident audit log in insertion order, verifies every link
// (HMAC-SHA256 v2 keyed by signer-sealed audit key, forbidding v1 downgrade after v2), and
// verifies the final head hash, row count, and keyed HMAC anchor against signer_meta to detect truncation.
func (s *Service) VerifyAuditChain(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return 0, errors.New("custody store closed")
	}
	return s.verifyAuditChainLocked(ctx)
}

func (s *Service) verifyAuditChainLocked(ctx context.Context) (int, error) {
	var expectedHead string
	var expectedCount int
	var anchorMAC string
	if err := s.db.QueryRowContext(ctx, `SELECT audit_head_hash, audit_count, audit_anchor_mac FROM signer_meta WHERE id = 1`).Scan(&expectedHead, &expectedCount, &anchorMAC); err != nil {
		return 0, fmt.Errorf("read audit anchor: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT payload_json FROM audit_log ORDER BY rowid ASC`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	prevHash := ""
	count := 0
	seenV2 := false
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return count, err
		}
		var e AuditEntry
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			return count, fmt.Errorf("corrupt audit entry at index %d: %w", count, err)
		}
		if e.PrevHash != prevHash {
			return count, fmt.Errorf("audit chain broken at %s: prevHash mismatch", e.ID)
		}
		var expected string
		if strings.HasPrefix(e.EntryHash, "v2:") {
			if len(s.auditHMACKey) != 32 {
				return count, fmt.Errorf("audit entry %s requires HMAC key", e.ID)
			}
			expected = computeAuditEntryHashV2(s.auditHMACKey, prevHash, e)
			seenV2 = true
		} else {
			if seenV2 {
				return count, fmt.Errorf("audit entry %s downgraded to unkeyed v1 hash", e.ID)
			}
			expected = computeAuditEntryHashV1(prevHash, e)
		}
		if !hmac.Equal([]byte(e.EntryHash), []byte(expected)) {
			return count, fmt.Errorf("audit entry %s hash tampered", e.ID)
		}
		prevHash = e.EntryHash
		count++
	}
	if err := rows.Err(); err != nil {
		return count, err
	}
	if count != expectedCount || !hmac.Equal([]byte(prevHash), []byte(expectedHead)) {
		return count, fmt.Errorf("audit chain truncated or head mismatch (got count=%d, want count=%d)", count, expectedCount)
	}
	if expectedCount > 0 && len(s.auditHMACKey) == 32 {
		if anchorMAC == "" {
			return count, errors.New("audit anchor HMAC missing")
		}
		wantAnchor := computeAuditAnchorMAC(s.auditHMACKey, expectedCount, expectedHead)
		if !hmac.Equal([]byte(anchorMAC), []byte(wantAnchor)) {
			return count, errors.New("audit anchor HMAC tampered")
		}
	}
	return count, nil
}

// ListActivity returns recent prepared reviews, durable ledger entries, and signer audit logs.
func (s *Service) ListActivity(ctx context.Context, walletID string) (reviews []WalletReview, ledger []LedgerEntry, audit []AuditEntry, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return nil, nil, nil, err
	}
	reviews = []WalletReview{}
	if rows, qErr := s.db.QueryContext(ctx, `SELECT payload_json FROM reviews WHERE wallet_id = ? ORDER BY created_at DESC LIMIT 30`, w.ID); qErr == nil {
		for rows.Next() {
			var r string
			var item WalletReview
			if rows.Scan(&r) == nil && json.Unmarshal([]byte(r), &item) == nil {
				reviews = append(reviews, item)
			}
		}
		_ = rows.Close()
	}
	ledger = []LedgerEntry{}
	if rows, qErr := s.db.QueryContext(ctx, `SELECT payload_json FROM ledger WHERE wallet_id = ? ORDER BY created_at DESC LIMIT 50`, w.ID); qErr == nil {
		for rows.Next() {
			var r string
			var item LedgerEntry
			if rows.Scan(&r) == nil && json.Unmarshal([]byte(r), &item) == nil {
				ledger = append(ledger, item)
			}
		}
		_ = rows.Close()
	}
	audit = []AuditEntry{}
	if rows, qErr := s.db.QueryContext(ctx, `SELECT payload_json FROM audit_log WHERE wallet_id = ? ORDER BY timestamp DESC LIMIT 50`, w.ID); qErr == nil {
		for rows.Next() {
			var r string
			var item AuditEntry
			if rows.Scan(&r) == nil && json.Unmarshal([]byte(r), &item) == nil {
				audit = append(audit, item)
			}
		}
		_ = rows.Close()
	}
	return reviews, ledger, audit, nil
}

// ListLedgerEntries returns a cursor-paginated page of durable ledger entries (up to 1000/page)
// ordered newest-first by (created_at DESC, id DESC), eliminating silent 50-row tax export truncation.
func (s *Service) ListLedgerEntries(ctx context.Context, walletID string, limit int, beforeCreatedAt int64, beforeID string) ([]LedgerEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil, errors.New("custody store closed")
	}
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	var (
		rows *sql.Rows
		qErr error
	)
	cleanBeforeID := strings.TrimSpace(beforeID)
	if beforeCreatedAt > 0 {
		if cleanBeforeID != "" {
			rows, qErr = s.db.QueryContext(ctx,
				`SELECT payload_json FROM ledger WHERE wallet_id = ? AND (created_at < ? OR (created_at = ? AND id < ?)) ORDER BY created_at DESC, id DESC LIMIT ?`,
				w.ID, beforeCreatedAt, beforeCreatedAt, cleanBeforeID, limit,
			)
		} else {
			rows, qErr = s.db.QueryContext(ctx,
				`SELECT payload_json FROM ledger WHERE wallet_id = ? AND created_at < ? ORDER BY created_at DESC, id DESC LIMIT ?`,
				w.ID, beforeCreatedAt, limit,
			)
		}
	} else {
		rows, qErr = s.db.QueryContext(ctx,
			`SELECT payload_json FROM ledger WHERE wallet_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`,
			w.ID, limit,
		)
	}
	if qErr != nil {
		return nil, qErr
	}
	defer rows.Close()
	out := make([]LedgerEntry, 0, min(limit, 64))
	for rows.Next() {
		var r string
		var item LedgerEntry
		if err := rows.Scan(&r); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(r), &item) != nil || item.ID == "" || item.WalletID != w.ID {
			return nil, errors.New("invalid wallet ledger record")
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
