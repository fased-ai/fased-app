package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/vault"
)

const SessionLifetime = auth.SessionLifetime
const SessionIdleTimeout = auth.IdleTimeout
const ClaimLifetime = 15 * time.Minute
const maxLocalSessions = auth.MaxLocalSessions
const maxRemoteSessionsPerNode = auth.MaxRemoteSessions

const (
	prodKDFTime    uint32 = vault.ProdKDFTime
	prodKDFMemory  uint32 = vault.ProdKDFMemory
	prodKDFThreads uint8  = vault.ProdKDFThreads
)

var (
	kdfTime    = prodKDFTime
	kdfMemory  = prodKDFMemory
	kdfThreads = prodKDFThreads
)

func passwordHash(password string, salt []byte) []byte {
	return vault.DerivePasswordKey(password, salt, kdfTime, kdfMemory, kdfThreads)
}

func resolveRowKDFParams(tParam, mParam uint32, pParam uint8) (uint32, uint32, uint8, error) {
	if tParam == 0 && mParam == 0 && pParam == 0 {
		// Pre-PR-S1b legacy row without stored params: use active build KDF defaults.
		return kdfTime, kdfMemory, kdfThreads, nil
	}
	if tParam < 1 || tParam > 16 || pParam < 1 || pParam > 8 || mParam < 64 || mParam > 512*1024 {
		return 0, 0, 0, errors.New("stored Argon2id parameters out of safe bounds")
	}
	if onchain.IsReleaseBuild() && mParam < 16*1024 {
		return 0, 0, 0, errors.New("stored Argon2id memory parameter below release minimum")
	}
	return tParam, mParam, pParam, nil
}

func ensureInstanceKDFColumns(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(instance)`)
	if err != nil {
		return err
	}
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			cols[strings.ToLower(name)] = true
		}
	}
	_ = rows.Close()
	for _, col := range []string{"password_kdf_time", "password_kdf_memory", "password_kdf_threads"} {
		if !cols[col] {
			if _, err := db.ExecContext(ctx, `ALTER TABLE instance ADD COLUMN `+col+` INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c ClaimCode) compareAndSet(ctx context.Context, db *sql.DB, previous, scope string) (bool, error) {
	result, err := db.ExecContext(ctx, "UPDATE instance SET claim_hash=?,claim_expires=? WHERE id=1 AND password_hash IS NULL AND COALESCE(claim_hash,'')=?", scope+tokenHash(c.Code), c.ExpiresAt.Unix(), previous)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) IssueClaimCode(ctx context.Context) (ClaimCode, error) {
	return s.issueClaimCode(ctx, "")
}

// Local rotation preserves a pending device. A scoped request may only
// renew that binding, and must not replace a concurrent claim.
func (s *Store) issueClaimCode(ctx context.Context, scope string) (ClaimCode, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	code, err := auth.RandomToken()
	if err != nil {
		return ClaimCode{}, err
	}
	result := ClaimCode{Code: code, ExpiresAt: s.now().Add(ClaimLifetime)}
	updated := false
	for attempt := 0; attempt < 3; attempt++ {
		var previous string
		var claimed bool
		if err = s.db.QueryRowContext(ctx, "SELECT COALESCE(claim_hash,''),password_hash IS NOT NULL FROM instance WHERE id=1").Scan(&previous, &claimed); err != nil {
			return ClaimCode{}, err
		}
		if claimed {
			return ClaimCode{}, ErrClaimed
		}
		prefix := scope
		if strings.HasPrefix(previous, "remote-v1:") {
			pending, e := parseRemoteClaim(previous)
			if e != nil {
				return ClaimCode{}, e
			}
			prefix = remoteClaimScope(pending)
			if scope != "" && scope != prefix {
				return ClaimCode{}, ErrUnauthorized
			}
		}
		updated, err = result.compareAndSet(ctx, s.db, previous, prefix)
		if err != nil {
			return ClaimCode{}, err
		}
		if updated {
			break
		}
		if scope != "" {
			return ClaimCode{}, ErrClaimed
		}
	}
	if !updated {
		return ClaimCode{}, ErrConflict
	}
	if err = WritePrivateJSON(filepath.Join(s.dir, "claim-code.json"), result); err != nil {
		return ClaimCode{}, err
	}
	return result, nil
}
func (s *Store) Claim(ctx context.Context, code, password string) (string, error) {
	if err := validateOwnerPassword(password); err != nil {
		return "", err
	}
	s.authMu.Lock()
	var hash string
	var expires int64
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(claim_hash,''),COALESCE(claim_expires,0) FROM instance WHERE id=1 AND password_hash IS NULL").Scan(&hash, &expires)
	s.authMu.Unlock()
	if err != nil || expires <= s.now().Unix() || subtle.ConstantTimeCompare([]byte(hash), []byte(tokenHash(code))) != 1 {
		return "", ErrUnauthorized
	}
	salt := make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return "", err
	}
	derived := passwordHash(password, salt)
	defer clear(derived)
	s.authMu.Lock()
	defer s.authMu.Unlock()
	// Recheck the claim inside the conditional write; another process may claim first.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE instance SET password_salt=?,password_hash=?,password_kdf_time=?,password_kdf_memory=?,password_kdf_threads=?,claim_hash=NULL,claim_expires=NULL WHERE id=1 AND password_hash IS NULL AND claim_hash=? AND claim_expires>?", salt, derived, kdfTime, kdfMemory, kdfThreads, hash, s.now().Unix())
	if err != nil {
		return "", metadataWriteError(err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if count != 1 {
		return "", ErrUnauthorized
	}
	token, err := s.commitSession(ctx, tx, "")
	if err == nil {
		_ = os.Remove(filepath.Join(s.dir, "claim-code.json"))
	}
	return token, err
}
func (s *Store) Login(ctx context.Context, password string) (string, error) {
	if err := s.VerifyOwnerPassword(ctx, password); err != nil {
		return "", err
	}
	return s.NewSession(ctx)
}

// VerifyOwnerPassword verifies the instance owner password without creating a new session.
func (s *Store) VerifyOwnerPassword(ctx context.Context, password string) error {
	if len(password) == 0 || len(password) > 1024 {
		return ErrUnauthorized
	}
	var salt, expected []byte
	var tParam, mParam uint32
	var pParam uint8
	if err := s.db.QueryRowContext(ctx, "SELECT password_salt,password_hash,COALESCE(password_kdf_time,0),COALESCE(password_kdf_memory,0),COALESCE(password_kdf_threads,0) FROM instance WHERE id=1 AND password_hash IS NOT NULL").Scan(&salt, &expected, &tParam, &mParam, &pParam); err != nil {
		return ErrUnauthorized
	}
	if len(expected) == 0 || passwordDisabled(salt) {
		return ErrUnauthorized
	}
	rt, rm, rp, kErr := resolveRowKDFParams(tParam, mParam, pParam)
	if kErr != nil {
		return ErrUnauthorized
	}
	derived := vault.DerivePasswordKey(password, salt, rt, rm, rp)
	defer clear(derived)
	if subtle.ConstantTimeCompare(derived, expected) != 1 {
		return ErrUnauthorized
	}
	return nil
}

func (s *Store) setLocalOwnerPasswordKeeping(ctx context.Context, password, keepTokenHash string) error {
	if err := auth.CheckPassword(password, false); err != nil {
		return err
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	var salt, existing []byte
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(password_salt,X''),COALESCE(password_hash,X'') FROM instance WHERE id=1").Scan(&salt, &existing); err != nil {
		return err
	}
	if len(existing) > 0 && !passwordDisabled(salt) {
		return ErrClaimed
	}
	_, err := s.commitOwnerPasswordLocked(ctx, password, keepTokenHash, bytes.Equal(salt, pairedOwnerSalt))
	return err
}

// ChangeOwnerPasswordKeeping verifies currentPassword, replaces the Argon2id verifier with
// newPassword, and revokes all other active sessions except keepTokenHash.
func (s *Store) ChangeOwnerPasswordKeeping(ctx context.Context, currentPassword, newPassword, keepTokenHash string, remote bool) (int64, error) {
	if err := auth.CheckPassword(newPassword, remote); err != nil {
		return 0, err
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if err := s.VerifyOwnerPassword(ctx, currentPassword); err != nil {
		return 0, err
	}
	cs, err := s.custodyBackend()
	if err != nil {
		return 0, custody.ErrOwnerUnavailable
	}
	if err = custody.RotateEnrolledOwner(ctx, cs, currentPassword, newPassword); err != nil {
		return 0, err
	}
	return s.commitOwnerPasswordLocked(ctx, newPassword, keepTokenHash, false)
}

// Keep the verifier, paired-owner handoff and session revocation in one Core transaction.
func (s *Store) commitOwnerPasswordLocked(ctx context.Context, newPassword, keepTokenHash string, paired bool) (int64, error) {
	newSalt := make([]byte, 16)
	if _, err := rand.Read(newSalt); err != nil {
		return 0, err
	}
	derived := passwordHash(newPassword, newSalt)
	defer clear(derived)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "UPDATE instance SET password_salt=?,password_hash=?,password_kdf_time=?,password_kdf_memory=?,password_kdf_threads=?,claim_hash=NULL,claim_expires=NULL WHERE id=1", newSalt, derived, kdfTime, kdfMemory, kdfThreads); err != nil {
		return 0, metadataWriteError(err)
	}
	if paired {
		if err := s.enrollPairedOwnerLocked(ctx, tx, keepTokenHash); err != nil {
			return 0, err
		}
	}
	keep := strings.TrimSpace(keepTokenHash)
	revoked, err := revokeSessionsExcept(ctx, tx, keep)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.sessions.InvalidateExcept(keep)
	return revoked, nil
}

func (s *Store) NewSession(ctx context.Context) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	return s.commitSession(ctx, tx, "")
}

// The salt identifies the admission path. Never overwrite an existing owner.
func claimPasswordlessOwner(ctx context.Context, tx *sql.Tx, salt []byte) (bool, error) {
	marker, err := auth.RandomToken()
	if err != nil {
		return false, err
	}
	result, err := tx.ExecContext(ctx, "UPDATE instance SET password_salt=?,password_hash=?,claim_hash=NULL,claim_expires=NULL WHERE id=1 AND password_hash IS NULL", salt, []byte(tokenHash(marker)))
	if err != nil {
		return false, metadataWriteError(err)
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// Commit admission, optional remote binding and the idle clock together.
// Concurrent invalidation wins over a late cache insertion.
func (s *Store) commitSession(ctx context.Context, tx *sql.Tx, nodeID string) (string, error) {
	token, err := auth.RandomToken()
	if err != nil {
		return "", err
	}
	gen := s.sessions.Revision()
	nowUnix := s.now().Unix()
	minutes, pruned, err := auth.Prune(ctx, tx, nowUnix, nodeID, RemoteOwnerStateSchema)
	if err != nil {
		return "", err
	}
	expiresAt := nowUnix + int64(auth.Lifetime(minutes)/time.Second)
	th := tokenHash(token)
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(token_hash,expires) VALUES(?,?)", th, expiresAt); err != nil {
		return "", err
	}
	if nodeID != "" {
		if _, err = tx.ExecContext(ctx, "INSERT INTO remote_sessions(token_hash,node_id) VALUES(?,?)", th, nodeID); err != nil {
			return "", err
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO session_activity(token_hash,last_seen_at) VALUES(?,?)", th, nowUnix); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if pruned {
		s.sessions.InvalidateExcept(th)
		gen++
	}
	s.sessions.Remember(th, minutes, nowUnix, gen)
	s.recordTestCSRFSecret(token)
	s.AI.RestoreOSProtectedConnections(ctx)
	return token, nil
}

func (s *Store) SessionAutoLockMinutes(ctx context.Context) int {
	if s == nil {
		return int(SessionIdleTimeout / time.Minute)
	}
	return s.sessions.Minutes(ctx, s.db)
}

func (s *Store) SetSessionAutoLockMinutes(ctx context.Context, minutes int) (int, error) {
	if s == nil || s.db == nil {
		return int(SessionIdleTimeout / time.Minute), errors.New("core db unavailable")
	}
	return s.sessions.SetMinutes(ctx, s.db, minutes, s.now().Unix())
}

func (s *Store) SessionLockInfo(ctx context.Context, token string) (int, int64) {
	minutes := s.SessionAutoLockMinutes(ctx)
	if s == nil || s.db == nil || len(token) != 43 {
		return minutes, 0
	}
	return minutes, s.sessions.Remaining(ctx, s.db, tokenHash(token), s.now().Unix(), minutes)
}

func (s *Store) Session(ctx context.Context, token string) bool {
	return s != nil && s.db != nil && len(token) == 43 && s.sessions.Valid(ctx, s.db, tokenHash(token), s.now().Unix())
}

type sessionEnd string

const (
	lockSession sessionEnd = "lock"
	signOut     sessionEnd = "logout"
)

// Both operations revoke the session. Only logout disconnects AI and unpairs the device.
func (s *Store) endSession(ctx context.Context, token string, action sessionEnd) error {
	if action == signOut {
		s.AI.LogoutAIConnections()
	}
	th := tokenHash(token)
	_, err := s.sessions.Revoke(ctx, s.db, th)
	if action == signOut && err == nil && len(token) == 43 {
		s.removePairedDeviceByTokenHash(th)
	}
	return err
}

// ActiveSessionView is a non-secret summary of an active owner session in core.sqlite.
type ActiveSessionView struct {
	ID         string `json:"id"`
	ExpiresAt  int64  `json:"expiresAt"`
	LastSeenAt int64  `json:"lastSeenAt"`
	Kind       string `json:"kind"` // "browser" | "remote"
	Current    bool   `json:"current"`
}

func sessionPublicID(th string) string {
	return auth.TokenHash("fased-session-id:v1:" + th)[:16]
}

func (s *Store) ListActiveSessions(ctx context.Context, currentToken string) ([]ActiveSessionView, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("core db unavailable")
	}
	nowUnix := s.now().Unix()
	minutes := s.SessionAutoLockMinutes(ctx)
	curHash := ""
	if currentToken != "" {
		curHash = tokenHash(currentToken)
	}
	// Check whether remote_sessions exists (schema >= 38).
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	node, join := "''", ""
	if version >= RemoteOwnerStateSchema {
		node = "COALESCE(r.node_id,'')"
		join = " LEFT JOIN remote_sessions r ON r.token_hash=s.token_hash"
	}
	query := `SELECT s.token_hash, s.expires, COALESCE(a.last_seen_at,0), ` + node +
		` FROM sessions s LEFT JOIN session_activity a ON a.token_hash=s.token_hash` + join +
		` WHERE s.expires > ? ORDER BY COALESCE(a.last_seen_at,0) DESC, s.expires DESC`
	rows, err := s.db.QueryContext(ctx, query, nowUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ActiveSessionView, 0, 8)
	for rows.Next() {
		var th, nodeID string
		var expiresAt, lastSeenAt int64
		if err := rows.Scan(&th, &expiresAt, &lastSeenAt, &nodeID); err != nil {
			return nil, err
		}
		if th == "" || !s.sessions.Active(th, expiresAt, lastSeenAt, nowUnix, minutes) {
			continue
		}
		kind := "browser"
		if nodeID != "" {
			kind = "remote"
		}
		out = append(out, ActiveSessionView{
			ID:         sessionPublicID(th),
			ExpiresAt:  expiresAt,
			LastSeenAt: lastSeenAt,
			Kind:       kind,
			Current:    curHash != "" && th == curHash,
		})
	}
	return out, rows.Err()
}

func (s *Store) RevokeSessionByID(ctx context.Context, sessionID string) (bool, string, error) {
	clean := strings.ToLower(strings.TrimSpace(sessionID))
	if len(clean) != 16 {
		return false, "", errors.New("invalid session id")
	}
	if _, err := hex.DecodeString(clean); err != nil {
		return false, "", errors.New("invalid session id")
	}
	rows, err := s.db.QueryContext(ctx, "SELECT token_hash FROM sessions")
	if err != nil {
		return false, "", err
	}
	var fullHash string
	for rows.Next() {
		var th string
		if err := rows.Scan(&th); err != nil {
			_ = rows.Close()
			return false, "", err
		}
		if sessionPublicID(th) == clean {
			fullHash = th
			break
		}
	}
	_ = rows.Close()
	if fullHash == "" {
		return false, "", nil
	}
	n, err := s.sessions.Revoke(ctx, s.db, fullHash)
	return n > 0, fullHash, err
}

func revokeSessionsExcept(ctx context.Context, tx *sql.Tx, keep string) (int64, error) {
	res, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE ?='' OR token_hash != ?", keep, keep)
	if err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM session_activity WHERE ?='' OR token_hash != ?", keep, keep); err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) RevokeAllSessions(ctx context.Context, keepTokenHash string) (int64, error) {
	keep := strings.TrimSpace(keepTokenHash)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n, err := revokeSessionsExcept(ctx, tx, keep)
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	s.sessions.InvalidateExcept(keep)
	return n, nil
}

func (s *Store) initCSRFSecret(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("core db unavailable")
	}
	if _, err := s.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS instance_security_meta (
	k TEXT PRIMARY KEY,
	v BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS session_activity (
	token_hash TEXT PRIMARY KEY,
	last_seen_at INTEGER NOT NULL
);
`); err != nil {
		return err
	}
	var secret []byte
	err := s.db.QueryRowContext(ctx, `SELECT v FROM instance_security_meta WHERE k = 'csrf_secret'`).Scan(&secret)
	if err == nil && len(secret) == 32 {
		s.csrfSecret = secret
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	secret = make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO instance_security_meta(k, v) VALUES('csrf_secret', ?)`, secret); err != nil {
		return err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT v FROM instance_security_meta WHERE k = 'csrf_secret'`).Scan(&secret); err != nil || len(secret) != 32 {
		return errors.New("failed to persist instance CSRF secret")
	}
	s.csrfSecret = secret
	return nil
}

func (s *Store) hardenSQLiteFilePermissions() {
	if s == nil || s.dir == "" {
		return
	}
	candidates := append([]string{"core.sqlite", "agents.sqlite"}, DiscoverOptionalStateSQLitePaths(s.dir)...)
	for _, rel := range candidates {
		base := filepath.Join(s.dir, filepath.FromSlash(rel))
		for _, suffix := range []string{"", "-wal", "-shm"} {
			p := base + suffix
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				_ = os.Chmod(p, 0o600)
			}
		}
	}
}

func (s *Store) CSRFToken(token string) string {
	if s == nil {
		return auth.CSRFToken(token)
	}
	return auth.CSRFTokenWithSecret(s.csrfSecret, token)
}

func (s *Store) VerifyCSRF(provided, token string) bool {
	if s == nil {
		return false
	}
	return auth.VerifyCSRFWithSecret(s.csrfSecret, provided, token)
}

var testCSRFSecrets sync.Map // test-binary only: tokenHash -> []byte

func isGoTestBinary() bool {
	if onchain.IsReleaseBuild() || len(os.Args) == 0 {
		return false
	}
	return strings.HasSuffix(os.Args[0], ".test") || strings.HasSuffix(os.Args[0], ".test.exe")
}

func (s *Store) recordTestCSRFSecret(token string) {
	if !isGoTestBinary() || s == nil || len(s.csrfSecret) == 0 || token == "" {
		return
	}
	cp := append([]byte(nil), s.csrfSecret...)
	testCSRFSecrets.Store(tokenHash(token), cp)
}

func csrfToken(token string) string {
	if isGoTestBinary() {
		if v, ok := testCSRFSecrets.Load(tokenHash(token)); ok {
			if sec, ok2 := v.([]byte); ok2 && len(sec) == 32 {
				return auth.CSRFTokenWithSecret(sec, token)
			}
		}
	}
	return auth.CSRFToken(token)
}

func validateOwnerPassword(password string) error {
	if !auth.ValidPassword(password) {
		return errors.New("use a password of at least 8 characters and at most 1024 bytes")
	}
	return nil
}
