package auth

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	SessionLifetime   = 12 * time.Hour
	IdleTimeout       = 2 * time.Hour
	MaxLocalSessions  = 32
	MaxRemoteSessions = 16
	idleKey           = "session_idle_minutes"
	defaultIdle       = int(IdleTimeout / time.Minute)
)

func Lifetime(minutes int) time.Duration {
	if minutes == 0 {
		return 365 * 24 * time.Hour
	}
	return max(SessionLifetime, 2*time.Minute*time.Duration(minutes))
}

func validMinutes(n int) bool { return n == 0 || n >= 5 && n <= 1440 }

type sessionReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readMinutes(ctx context.Context, q sessionReader) (int, error) {
	var raw []byte
	err := q.QueryRowContext(ctx, "SELECT v FROM instance_security_meta WHERE k=?", idleKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultIdle, nil
	}
	if err != nil {
		return defaultIdle, err
	}
	minutes, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || !validMinutes(minutes) {
		return defaultIdle, nil
	}
	return minutes, nil
}

type activity struct{ expires, seen, written int64 }

func (a activity) active(now int64, minutes int) bool {
	return a.expires > now && (minutes == 0 || a.seen == 0 || now-a.seen <= int64(minutes)*60)
}

// Sessions belongs to one workspace. Never hold mu across database I/O.
// Revision changes fence readers that started before a committed revocation.
type Sessions struct {
	mu       sync.Mutex
	revision uint64
	entries  map[string]activity
	minutes  int
	policy   sync.RWMutex
}

func (s *Sessions) Revision() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision
}

func (s *Sessions) Remember(hash string, minutes int, now int64, revision uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revision != revision || hash == "" {
		return false
	}
	if s.entries == nil || len(s.entries) >= 256 {
		s.entries = make(map[string]activity)
	}
	s.minutes = minutes
	s.entries[hash] = activity{now + int64(Lifetime(minutes)/time.Second), now, now}
	return true
}

func (s *Sessions) Forget(hashes ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	for _, h := range hashes {
		delete(s.entries, h)
	}
}

func (s *Sessions) InvalidateExcept(keep string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision++
	a, ok := s.entries[keep]
	clear(s.entries)
	if ok && keep != "" {
		s.entries[keep] = a
	}
}

// Minutes reads the setting once per cold start. Entries are cleared on policy change.
func (s *Sessions) Minutes(ctx context.Context, db *sql.DB) int {
	s.mu.Lock()
	minutes, loaded := s.minutes, len(s.entries) > 0
	s.mu.Unlock()
	if loaded {
		return minutes
	}
	if db == nil {
		return defaultIdle
	}
	n, _ := readMinutes(ctx, db)
	return n
}

// Current checks a durable binding without extending its lifetime.
func (s *Sessions) Current(ctx context.Context, q sessionReader, hash string, now int64) bool {
	minutes, err := readMinutes(ctx, q)
	if err != nil {
		return false
	}
	active, err := s.activeBinding(ctx, q, hash, now, minutes)
	return err == nil && active
}

func (s *Sessions) activeBinding(ctx context.Context, q sessionReader, hash string, now int64, minutes int) (bool, error) {
	var a activity
	err := readActivity(ctx, q, hash, &a)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.Active(hash, a.expires, a.seen, now, minutes), nil
}

// Active includes recent in-memory requests that have not reached the minute write interval.
func (s *Sessions) Active(hash string, expires, seen, now int64, minutes int) bool {
	s.mu.Lock()
	seen = max(seen, s.entries[hash].seen)
	s.mu.Unlock()
	return (activity{expires: expires, seen: seen}).active(now, minutes)
}

func (s *Sessions) Remaining(ctx context.Context, db *sql.DB, hash string, now int64, minutes int) int64 {
	if minutes == 0 {
		return 0
	}
	s.mu.Lock()
	a, ok := s.entries[hash]
	s.mu.Unlock()
	if !ok && readActivity(ctx, db, hash, &a) != nil {
		return 0
	}
	return max(0, min(a.expires, a.seen+int64(minutes)*60)-now)
}

func readActivity(ctx context.Context, db sessionReader, hash string, a *activity) error {
	return db.QueryRowContext(ctx, `SELECT s.expires,COALESCE(a.last_seen_at,0) FROM sessions s
 LEFT JOIN session_activity a USING(token_hash) WHERE s.token_hash=?`, hash).Scan(&a.expires, &a.seen)
}

// Valid refreshes the durable deadline and activity together. A failed read
// or refresh denies this request without destroying a retryable session.
func (s *Sessions) Valid(ctx context.Context, db *sql.DB, hash string, now int64) bool {
	s.policy.RLock()
	defer s.policy.RUnlock()
	s.mu.Lock()
	a, hit := s.entries[hash]
	rev := s.revision
	if hit && a.active(now, s.minutes) && now-a.written < 60 {
		a.seen = max(now, a.seen)
		s.entries[hash] = a
		s.mu.Unlock()
		return true
	}
	s.mu.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false
	}
	defer tx.Rollback()
	if readActivity(ctx, tx, hash, &a) != nil {
		return false
	}
	minutes, err := readMinutes(ctx, tx)
	if err != nil {
		return false
	}
	if !s.Active(hash, a.expires, a.seen, now, minutes) {
		if _, err = Delete(ctx, tx, hash); err == nil && tx.Commit() == nil {
			s.Forget(hash)
		}
		return false
	}
	// Concurrent cache misses queue on the same SQLite writer. Reuse only
	// the exact deadline and activity already committed by an earlier request.
	deadline := now + int64(Lifetime(minutes)/time.Second)
	if a.expires != deadline || a.seen != now {
		if _, err = tx.ExecContext(ctx, "UPDATE sessions SET expires=? WHERE token_hash=?", deadline, hash); err != nil {
			return false
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO session_activity(token_hash,last_seen_at) VALUES(?,?)
 ON CONFLICT(token_hash) DO UPDATE SET last_seen_at=excluded.last_seen_at`, hash, now); err != nil {
			return false
		}
	}
	if tx.Commit() != nil {
		return false
	}
	return s.Remember(hash, minutes, now, rev)
}

func Delete(ctx context.Context, tx *sql.Tx, hash string) (int64, error) {
	res, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", hash)
	if err != nil {
		return 0, err
	}
	activity, err := tx.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash=?", hash)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	m, err := activity.RowsAffected()
	if err != nil {
		return 0, err
	}
	// Already absent rows are valid on retry. A silently skipped DELETE is not.
	if n == 0 || m == 0 {
		var remains bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sessions WHERE token_hash=?) OR EXISTS(SELECT 1 FROM session_activity WHERE token_hash=?)", hash, hash).Scan(&remains); err != nil {
			return 0, err
		}
		if remains {
			return 0, errors.New("session revocation incomplete")
		}
	}
	return n, nil
}

func (s *Sessions) Revoke(ctx context.Context, db *sql.DB, hashes ...string) (int64, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var count int64
	for _, h := range hashes {
		n, err := Delete(ctx, tx, h)
		if err != nil {
			return 0, err
		}
		count += n
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	s.Forget(hashes...)
	return count, nil
}

// Prune within the caller's admission transaction. Keep capacity independent
// for each remote node and the local browser pool, including pre-remote databases.
func Prune(ctx context.Context, tx *sql.Tx, now int64, node string, remoteSchema int) (int, bool, error) {
	minutes, err := readMinutes(ctx, tx)
	if err != nil {
		return 0, false, err
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE expires<=?", now)
	if err != nil {
		return 0, false, err
	}
	expired, err := result.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	var version int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return 0, false, err
	}
	where := ""
	args := []any{MaxLocalSessions - 1}
	if node != "" {
		where = " WHERE token_hash IN (SELECT token_hash FROM remote_sessions WHERE node_id=?)"
		args = []any{node, MaxRemoteSessions - 1}
	} else if version >= remoteSchema {
		where = " WHERE token_hash NOT IN (SELECT token_hash FROM remote_sessions)"
	}
	result, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE rowid IN (SELECT rowid FROM sessions"+where+" ORDER BY expires DESC,rowid DESC LIMIT -1 OFFSET ?)", args...)
	if err != nil {
		return 0, false, err
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash NOT IN (SELECT token_hash FROM sessions)")
	return minutes, expired+removed > 0, err
}

var ErrLockChanged = errors.New("Session auto-lock changed. Review the current setting and try again.")

// SetMinutes never revives sessions that expired under the previous policy.
func (s *Sessions) SetMinutes(ctx context.Context, db *sql.DB, minutes int, now int64) (int, error) {
	return s.SetReviewedMinutes(ctx, db, minutes, now, nil)
}

// SetReviewedMinutes compares the displayed setting before changing any session.
func (s *Sessions) SetReviewedMinutes(ctx context.Context, db *sql.DB, minutes int, now int64, expected *int) (int, error) {
	if !validMinutes(minutes) {
		return 0, errors.New("session auto-lock must be 0 (never) or between 5 and 1440 minutes")
	}
	s.policy.Lock()
	defer s.policy.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	prior, err := readMinutes(ctx, tx)
	if err != nil {
		return 0, err
	}
	if expected != nil && prior != *expected {
		return prior, ErrLockChanged
	}
	rows, err := tx.QueryContext(ctx, "SELECT token_hash,expires,COALESCE(last_seen_at,0) FROM sessions LEFT JOIN session_activity USING(token_hash)")
	if err != nil {
		return 0, err
	}
	var expired []string
	for rows.Next() {
		var hash string
		var expires, seen int64
		if err = rows.Scan(&hash, &expires, &seen); err != nil {
			rows.Close()
			return 0, err
		}
		if !s.Active(hash, expires, seen, now, prior) {
			expired = append(expired, hash)
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	for _, hash := range expired {
		if _, err = Delete(ctx, tx, hash); err != nil {
			return 0, err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO instance_security_meta(k,v) VALUES(?,?)", idleKey, []byte(strconv.Itoa(minutes))); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE sessions SET expires=?", now+int64(Lifetime(minutes)/time.Second)); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE session_activity SET last_seen_at=? WHERE token_hash IN (SELECT token_hash FROM sessions)", now); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	s.InvalidateExcept("")
	return minutes, nil
}

// RevokeNode covers direct logins and paired browsers. A password enrollment
// may bind the same session both ways. Forget the returned hashes after commit.
func (st *PairingState) RevokeNode(ctx context.Context, tx *sql.Tx, node string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT token_hash FROM remote_sessions WHERE node_id=?", node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hashes := make(map[string]bool)
	for rows.Next() {
		var hash string
		if err = rows.Scan(&hash); err != nil {
			return nil, err
		}
		hashes[hash] = true
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, d := range st.Devices {
		if d.NodeID == node && d.TokenHash != "" {
			hashes[d.TokenHash] = true
		}
	}
	revoked := make([]string, 0, len(hashes))
	for hash := range hashes {
		if _, err = Delete(ctx, tx, hash); err != nil {
			return nil, err
		}
		revoked = append(revoked, hash)
	}
	return revoked, nil
}
