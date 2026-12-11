package core

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/vault"
)

const SessionLifetime = 12 * time.Hour
const SessionIdleTimeout = 2 * time.Hour
const SessionNeverLifetime = 365 * 24 * time.Hour
const defaultSessionAutoLockMinutes = int(SessionIdleTimeout / time.Minute)
const sessionAutoLockMetaKey = "session_idle_minutes"
const ClaimLifetime = 15 * time.Minute
const (
	maxRemoteSessionsPerNode = 16
	maxLocalSessions         = 32
)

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
	return vault.DeriveKey(password, salt, kdfTime, kdfMemory, kdfThreads)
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

func validPassword(password string) bool {
	return auth.ValidPassword(password)
}

func validLocalPassword(password string) bool {
	return utf8.ValidString(password) && utf8.RuneCountInString(strings.TrimSpace(password)) >= 6 && len(password) <= 1024
}

func (s *Store) compareAndSetUnclaimedCode(ctx context.Context, previous, next string, expires int64) (bool, error) {
	result, err := s.db.ExecContext(ctx, "UPDATE instance SET claim_hash=?,claim_expires=? WHERE id=1 AND password_hash IS NULL AND COALESCE(claim_hash,'')=?", next, expires, previous)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *Store) IssueClaimCode(ctx context.Context) (ClaimCode, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	code, err := randomToken()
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
		prefix := ""
		if strings.HasPrefix(previous, "remote-v1:") {
			parts := strings.Split(previous, ":")
			if len(parts) != 4 {
				return ClaimCode{}, ErrUnauthorized
			}
			prefix = strings.Join(parts[:3], ":") + ":"
		}
		updated, err = s.compareAndSetUnclaimedCode(ctx, previous, prefix+tokenHash(code), result.ExpiresAt.Unix())
		if err != nil {
			return ClaimCode{}, err
		}
		if updated {
			break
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
	if !validPassword(password) {
		return "", errors.New("use a password of at least 8 characters and at most 1024 bytes")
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
	result, err := s.db.ExecContext(ctx, "UPDATE instance SET password_salt=?,password_hash=?,password_kdf_time=?,password_kdf_memory=?,password_kdf_threads=?,claim_hash=NULL,claim_expires=NULL WHERE id=1 AND password_hash IS NULL AND claim_hash=? AND claim_expires>?", salt, derived, kdfTime, kdfMemory, kdfThreads, hash, s.now().Unix())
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
	_ = os.Remove(filepath.Join(s.dir, "claim-code.json"))
	return s.NewSession(ctx)
}
func (s *Store) Login(ctx context.Context, password string) (string, error) {
	if len(password) > 1024 {
		return "", ErrUnauthorized
	}
	var salt, expected []byte
	var tParam, mParam uint32
	var pParam uint8
	if err := s.db.QueryRowContext(ctx, "SELECT password_salt,password_hash,COALESCE(password_kdf_time,0),COALESCE(password_kdf_memory,0),COALESCE(password_kdf_threads,0) FROM instance WHERE id=1 AND password_hash IS NOT NULL").Scan(&salt, &expected, &tParam, &mParam, &pParam); err != nil {
		return "", ErrUnauthorized
	}
	if passwordDisabled(salt) {
		return "", ErrUnauthorized
	}
	rt, rm, rp, kErr := resolveRowKDFParams(tParam, mParam, pParam)
	if kErr != nil {
		return "", ErrUnauthorized
	}
	derived := vault.DeriveKey(password, salt, rt, rm, rp)
	defer clear(derived)
	if subtle.ConstantTimeCompare(derived, expected) != 1 {
		return "", ErrUnauthorized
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
	derived := vault.DeriveKey(password, salt, rt, rm, rp)
	defer clear(derived)
	if subtle.ConstantTimeCompare(derived, expected) != 1 {
		return ErrUnauthorized
	}
	return nil
}

// SetLocalOwnerPassword upgrades a passwordless Local instance to an Argon2id owner password,
// disabling future passwordless local browser auto-entry and revoking prior sessions.
func (s *Store) SetLocalOwnerPassword(ctx context.Context, password string) error {
	return s.setLocalOwnerPasswordKeeping(ctx, password, "")
}

func (s *Store) setLocalOwnerPasswordKeeping(ctx context.Context, password, keepTokenHash string) error {
	if !validLocalPassword(password) {
		return errors.New("use a password of at least 6 characters and at most 1024 bytes")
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
	newSalt := make([]byte, 16)
	if _, err := rand.Read(newSalt); err != nil {
		return err
	}
	derived := passwordHash(password, newSalt)
	defer clear(derived)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "UPDATE instance SET password_salt=?,password_hash=?,password_kdf_time=?,password_kdf_memory=?,password_kdf_threads=?,claim_hash=NULL,claim_expires=NULL WHERE id=1", newSalt, derived, kdfTime, kdfMemory, kdfThreads); err != nil {
		return metadataWriteError(err)
	}
	// Revoke all other pre-existing passwordless sessions immediately upon setting owner password.
	if strings.TrimSpace(keepTokenHash) != "" {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash != ?", keepTokenHash); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions"); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateAllCachedSessions(keepTokenHash)
	return nil
}

// ChangeOwnerPasswordKeeping verifies currentPassword, replaces the Argon2id verifier with
// newPassword, and revokes all other active sessions except keepTokenHash.
func (s *Store) ChangeOwnerPasswordKeeping(ctx context.Context, currentPassword, newPassword, keepTokenHash string, remote bool) (int64, error) {
	if remote {
		if !validPassword(newPassword) {
			return 0, errors.New("use a password of at least 8 characters and at most 1024 bytes")
		}
	} else if !validLocalPassword(newPassword) {
		return 0, errors.New("use a password of at least 6 characters and at most 1024 bytes")
	}
	if err := s.VerifyOwnerPassword(ctx, currentPassword); err != nil {
		return 0, err
	}
	newSalt := make([]byte, 16)
	if _, err := rand.Read(newSalt); err != nil {
		return 0, err
	}
	derived := passwordHash(newPassword, newSalt)
	defer clear(derived)

	s.authMu.Lock()
	defer s.authMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "UPDATE instance SET password_salt=?,password_hash=?,password_kdf_time=?,password_kdf_memory=?,password_kdf_threads=?,claim_hash=NULL,claim_expires=NULL WHERE id=1", newSalt, derived, kdfTime, kdfMemory, kdfThreads); err != nil {
		return 0, metadataWriteError(err)
	}
	var res sql.Result
	keep := strings.TrimSpace(keepTokenHash)
	if keep != "" {
		res, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash != ?", keep)
		if err == nil {
			_, _ = tx.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash != ?", keep)
		}
	} else {
		res, err = tx.ExecContext(ctx, "DELETE FROM sessions")
		if err == nil {
			_, _ = tx.ExecContext(ctx, "DELETE FROM session_activity")
		}
	}
	if err != nil {
		return 0, err
	}
	revoked, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.invalidateAllCachedSessions(keep)
	return revoked, nil
}
func pruneSessionsLocked(ctx context.Context, tx *sql.Tx, now int64, nodeID string) (bool, error) {
	var pruned bool
	res, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE expires<=?", now)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		pruned = true
	}
	var pruneRes sql.Result
	var pruneErr error
	if nodeID != "" {
		pruneRes, pruneErr = tx.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash IN (
			SELECT s.token_hash FROM sessions s
			JOIN remote_sessions r ON r.token_hash=s.token_hash
			WHERE r.node_id=?
			ORDER BY s.expires DESC, s.rowid DESC
			LIMIT -1 OFFSET ?
		)`, nodeID, maxRemoteSessionsPerNode-1)
	} else {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return false, err
		}
		if version >= RemoteOwnerStateSchema {
			pruneRes, pruneErr = tx.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash NOT IN (SELECT token_hash FROM remote_sessions) AND rowid NOT IN (
				SELECT rowid FROM sessions WHERE token_hash NOT IN (SELECT token_hash FROM remote_sessions)
				ORDER BY expires DESC, rowid DESC LIMIT ?
			)`, maxLocalSessions-1)
		} else {
			pruneRes, pruneErr = tx.ExecContext(ctx, `DELETE FROM sessions WHERE rowid NOT IN (
				SELECT rowid FROM sessions ORDER BY expires DESC, rowid DESC LIMIT ?
			)`, maxLocalSessions-1)
		}
	}
	if pruneErr != nil {
		return false, pruneErr
	}
	if n, _ := pruneRes.RowsAffected(); n > 0 {
		pruned = true
	}
	// Best-effort prune of orphaned session_activity rows so the table cannot grow unbounded.
	_, _ = tx.ExecContext(ctx, `DELETE FROM session_activity WHERE token_hash NOT IN (SELECT token_hash FROM sessions)`)
	return pruned, nil
}

func (s *Store) cacheSession(th string, expiresAt, nowUnix, dbTouchedAt int64) {
	if s == nil || th == "" {
		return
	}
	s.sessionCacheMu.Lock()
	if s.sessionCache == nil {
		s.sessionCache = make(map[string]sessionCacheEntry)
	} else if len(s.sessionCache) >= 256 {
		clear(s.sessionCache)
	}
	s.sessionCache[th] = sessionCacheEntry{
		expiresAt:   expiresAt,
		lastSeen:    nowUnix,
		dbTouchedAt: dbTouchedAt,
	}
	s.sessionCacheMu.Unlock()
}

func (s *Store) cacheSessionIfGen(th string, expiresAt, nowUnix, dbTouchedAt int64, gen uint64) {
	if s == nil || th == "" {
		return
	}
	s.sessionCacheMu.Lock()
	if s.sessionCacheGen == gen {
		if s.sessionCache == nil {
			s.sessionCache = make(map[string]sessionCacheEntry)
		} else if len(s.sessionCache) >= 256 {
			clear(s.sessionCache)
		}
		s.sessionCache[th] = sessionCacheEntry{
			expiresAt:   expiresAt,
			lastSeen:    nowUnix,
			dbTouchedAt: dbTouchedAt,
		}
	}
	s.sessionCacheMu.Unlock()
}

func (s *Store) invalidateCachedSession(hashes ...string) {
	if s == nil || len(hashes) == 0 {
		return
	}
	s.sessionCacheMu.Lock()
	s.sessionCacheGen++
	for _, th := range hashes {
		if th != "" {
			delete(s.sessionCache, th)
		}
	}
	s.sessionCacheMu.Unlock()
}

func (s *Store) invalidateAllCachedSessions(keepHash string) {
	if s == nil {
		return
	}
	keep := strings.TrimSpace(keepHash)
	s.sessionCacheMu.Lock()
	s.sessionCacheGen++
	if keep == "" {
		clear(s.sessionCache)
	} else {
		for k := range s.sessionCache {
			if k != keep {
				delete(s.sessionCache, k)
			}
		}
	}
	s.sessionCacheMu.Unlock()
}

func (s *Store) NewSession(ctx context.Context) (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	lifetime := s.effectiveSessionLifetime(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := s.now()
	nowUnix := now.Unix()
	expiresAt := now.Add(lifetime).Unix()
	pruned, err := pruneSessionsLocked(ctx, tx, nowUnix, "")
	if err != nil {
		return "", err
	}
	th := tokenHash(token)
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(token_hash,expires) VALUES(?,?)", th, expiresAt); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if pruned {
		s.invalidateAllCachedSessions(th)
	}
	s.recordSessionActivity(ctx, th, nowUnix)
	s.cacheSession(th, expiresAt, nowUnix, nowUnix)
	s.recordTestCSRFSecret(token)
	s.restoreOSProtectedConnections(ctx)
	return token, nil
}
func (s *Store) SessionAutoLockMinutes(ctx context.Context) int {
	if s == nil {
		return defaultSessionAutoLockMinutes
	}
	s.sessionCacheMu.Lock()
	if s.sessionAutoLockLoaded {
		min := s.sessionAutoLockMin
		s.sessionCacheMu.Unlock()
		return min
	}
	s.sessionCacheMu.Unlock()

	idleMin := defaultSessionAutoLockMinutes
	if s.db != nil {
		var raw []byte
		err := s.db.QueryRowContext(ctx, `SELECT v FROM instance_security_meta WHERE k = ?`, sessionAutoLockMetaKey).Scan(&raw)
		if err == nil {
			if parsed, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && (parsed == 0 || (parsed >= 5 && parsed <= 1440)) {
				idleMin = parsed
			}
		}
	}
	s.sessionCacheMu.Lock()
	if !s.sessionAutoLockLoaded {
		s.sessionAutoLockMin = idleMin
		s.sessionAutoLockLoaded = true
	} else {
		idleMin = s.sessionAutoLockMin
	}
	s.sessionCacheMu.Unlock()
	return idleMin
}

func (s *Store) effectiveSessionLifetime(ctx context.Context) time.Duration {
	idleMin := s.SessionAutoLockMinutes(ctx)
	if idleMin == 0 {
		return SessionNeverLifetime
	}
	idleDur := time.Duration(idleMin) * time.Minute * 2
	if idleDur > SessionLifetime {
		return idleDur
	}
	return SessionLifetime
}

func (s *Store) SetSessionAutoLockMinutes(ctx context.Context, minutes int) (int, error) {
	if s == nil || s.db == nil {
		return defaultSessionAutoLockMinutes, errors.New("core db unavailable")
	}
	if minutes != 0 && (minutes < 5 || minutes > 1440) {
		return 0, errors.New("session auto-lock must be 0 (never) or between 5 and 1440 minutes")
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO instance_security_meta(k, v) VALUES(?, ?)`, sessionAutoLockMetaKey, []byte(strconv.Itoa(minutes))); err != nil {
		return 0, err
	}
	now := s.now()
	nowUnix := now.Unix()
	s.sessionCacheMu.Lock()
	s.sessionAutoLockMin = minutes
	s.sessionAutoLockLoaded = true
	var lifetime time.Duration
	if minutes == 0 {
		lifetime = SessionNeverLifetime
	} else {
		lifetime = time.Duration(minutes) * time.Minute * 2
		if lifetime < SessionLifetime {
			lifetime = SessionLifetime
		}
	}
	newExp := now.Add(lifetime).Unix()
	for th, entry := range s.sessionCache {
		entry.lastSeen = nowUnix
		entry.dbTouchedAt = nowUnix
		entry.expiresAt = newExp
		s.sessionCache[th] = entry
	}
	s.sessionCacheMu.Unlock()

	_, _ = s.db.ExecContext(ctx, `UPDATE sessions SET expires = ? WHERE expires > ?`, newExp, nowUnix)
	_, _ = s.db.ExecContext(ctx, `UPDATE session_activity SET last_seen_at = ? WHERE token_hash IN (SELECT token_hash FROM sessions)`, nowUnix)
	return minutes, nil
}

func (s *Store) SessionLockInfo(ctx context.Context, token string) (int, int64) {
	idleMin := s.SessionAutoLockMinutes(ctx)
	if idleMin == 0 || s == nil || len(token) != 43 {
		return idleMin, 0
	}
	nowUnix := s.now().Unix()
	th := tokenHash(token)
	lastSeen := nowUnix

	s.sessionCacheMu.Lock()
	if entry, ok := s.sessionCache[th]; ok {
		lastSeen = entry.lastSeen
		s.sessionCacheMu.Unlock()
	} else {
		s.sessionCacheMu.Unlock()
		if s.db != nil {
			var dbLastSeen int64
			if err := s.db.QueryRowContext(ctx, `SELECT last_seen_at FROM session_activity WHERE token_hash = ?`, th).Scan(&dbLastSeen); err == nil {
				lastSeen = dbLastSeen
			}
		}
	}
	rem := lastSeen + int64(idleMin)*60 - nowUnix
	if rem < 0 {
		rem = 0
	}
	return idleMin, rem
}

func (s *Store) Session(ctx context.Context, token string) bool {
	if len(token) != 43 {
		return false
	}
	now := s.now()
	nowUnix := now.Unix()
	th := tokenHash(token)
	idleMin := s.SessionAutoLockMinutes(ctx)
	idleSec := int64(idleMin) * 60
	var slideLifetime time.Duration
	if idleMin == 0 {
		slideLifetime = SessionNeverLifetime
	} else {
		slideLifetime = time.Duration(idleMin) * time.Minute * 2
		if slideLifetime < SessionLifetime {
			slideLifetime = SessionLifetime
		}
	}

	s.sessionCacheMu.Lock()
	if entry, ok := s.sessionCache[th]; ok {
		idleExpired := idleMin > 0 && nowUnix-entry.lastSeen > idleSec
		absExpired := idleMin > 0 && entry.expiresAt <= nowUnix
		if absExpired || idleExpired {
			delete(s.sessionCache, th)
			s.sessionCacheGen++
			s.sessionCacheMu.Unlock()
			_, _ = s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", th)
			_, _ = s.db.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash=?", th)
			return false
		}
		entry.lastSeen = nowUnix
		touchDB := nowUnix-entry.dbTouchedAt >= 60
		if touchDB {
			entry.dbTouchedAt = nowUnix
			entry.expiresAt = now.Add(slideLifetime).Unix()
		}
		s.sessionCache[th] = entry
		s.sessionCacheMu.Unlock()
		if touchDB {
			s.recordSessionActivity(ctx, th, nowUnix)
			_, _ = s.db.ExecContext(ctx, "UPDATE sessions SET expires=? WHERE token_hash=?", now.Add(slideLifetime).Unix(), th)
		}
		return true
	}
	gen := s.sessionCacheGen
	s.sessionCacheMu.Unlock()

	var expiresAt int64
	err := s.db.QueryRowContext(ctx, "SELECT expires FROM sessions WHERE token_hash=?", th).Scan(&expiresAt)
	if err != nil || (idleMin > 0 && expiresAt <= nowUnix) {
		return false
	}
	if !s.touchSessionIdle(ctx, th, nowUnix) {
		_, _ = s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", th)
		_, _ = s.db.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash=?", th)
		return false
	}
	newExp := expiresAt
	if idleMin == 0 || newExp < now.Add(slideLifetime).Unix() {
		newExp = now.Add(slideLifetime).Unix()
	}
	s.cacheSessionIfGen(th, newExp, nowUnix, nowUnix, gen)
	return true
}
func (s *Store) Logout(ctx context.Context, token string) error {
	s.logoutAIConnections()
	th := tokenHash(token)
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", th)
	_, _ = s.db.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash=?", th)
	s.invalidateCachedSession(th)
	if err == nil && len(token) == 43 {
		s.removePairedDeviceByTokenHash(th)
	}
	return err
}

// LockSession revokes the caller's active session token without unpairing a Remote browser device.
func (s *Store) LockSession(ctx context.Context, token string) error {
	th := tokenHash(token)
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", th)
	_, _ = s.db.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash=?", th)
	s.invalidateCachedSession(th)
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
	curHash := ""
	if currentToken != "" {
		curHash = tokenHash(currentToken)
	}
	// Check whether remote_sessions exists (schema >= 38).
	hasRemoteSessions := false
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err == nil && version >= RemoteOwnerStateSchema {
		hasRemoteSessions = true
	}
	query := `
SELECT s.token_hash, s.expires, COALESCE(a.last_seen_at, 0), ''
FROM sessions s
LEFT JOIN session_activity a ON a.token_hash = s.token_hash
WHERE s.expires > ?
ORDER BY COALESCE(a.last_seen_at, 0) DESC, s.expires DESC`
	if hasRemoteSessions {
		query = `
SELECT s.token_hash, s.expires, COALESCE(a.last_seen_at, 0), COALESCE(r.node_id, '')
FROM sessions s
LEFT JOIN session_activity a ON a.token_hash = s.token_hash
LEFT JOIN remote_sessions r ON r.token_hash = s.token_hash
WHERE s.expires > ?
ORDER BY COALESCE(a.last_seen_at, 0) DESC, s.expires DESC`
	}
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
		if th == "" {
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
	res, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash = ?", fullHash)
	if err != nil {
		return false, "", err
	}
	_, _ = s.db.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash = ?", fullHash)
	s.invalidateCachedSession(fullHash)
	n, _ := res.RowsAffected()
	return n > 0, fullHash, nil
}

func (s *Store) RevokeAllSessions(ctx context.Context, keepTokenHash string) (int64, error) {
	keep := strings.TrimSpace(keepTokenHash)
	var (
		res sql.Result
		err error
	)
	if keep != "" {
		res, err = s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash != ?", keep)
		if err == nil {
			_, _ = s.db.ExecContext(ctx, "DELETE FROM session_activity WHERE token_hash != ?", keep)
		}
	} else {
		res, err = s.db.ExecContext(ctx, "DELETE FROM sessions")
		if err == nil {
			_, _ = s.db.ExecContext(ctx, "DELETE FROM session_activity")
		}
	}
	if err != nil {
		return 0, err
	}
	s.invalidateAllCachedSessions(keep)
	n, _ := res.RowsAffected()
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

func (s *Store) recordSessionActivity(ctx context.Context, th string, nowUnix int64) {
	if s == nil || s.db == nil || th == "" {
		return
	}
	_, _ = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO session_activity(token_hash, last_seen_at) VALUES(?, ?)`, th, nowUnix)
}

func (s *Store) touchSessionIdle(ctx context.Context, th string, nowUnix int64) bool {
	if s == nil || s.db == nil || th == "" {
		return false
	}
	var lastSeen int64
	err := s.db.QueryRowContext(ctx, `SELECT last_seen_at FROM session_activity WHERE token_hash = ?`, th).Scan(&lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		s.recordSessionActivity(ctx, th, nowUnix)
		return true
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return true
		}
		return false
	}
	idleMin := s.SessionAutoLockMinutes(ctx)
	if idleMin > 0 && nowUnix-lastSeen > int64(idleMin)*60 {
		return false
	}
	if nowUnix-lastSeen >= 60 {
		s.recordSessionActivity(ctx, th, nowUnix)
		_, _ = s.db.ExecContext(ctx, "UPDATE sessions SET expires=? WHERE token_hash=?", s.now().Add(s.effectiveSessionLifetime(ctx)).Unix(), th)
	}
	return true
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
