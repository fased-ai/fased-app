package core

import (
	"fmt"
	"testing"
	"time"
)

func TestSessionCacheHitExpiryAndInvalidation(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	now := time.Unix(1_760_000_000, 0).UTC()
	s.now = func() time.Time { return now }

	token, err := s.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Session(t.Context(), token) {
		t.Fatal("expected newly minted session to hit cache and validate")
	}

	// Delete the underlying SQLite row directly to prove valid requests within 60s
	// are served from the in-memory session cache without hitting SQLite.
	th := tokenHash(token)
	if _, err := s.db.ExecContext(t.Context(), `DELETE FROM sessions WHERE token_hash=?`, th); err != nil {
		t.Fatal(err)
	}
	if !s.Session(t.Context(), token) {
		t.Fatal("expected cached session hit without SQLite roundtrip")
	}

	// Advancing past idle timeout must fail-closed on cache hit immediately.
	now = now.Add(SessionIdleTimeout + time.Second)
	if s.Session(t.Context(), token) {
		t.Fatal("expected idle-expired cached session to be rejected")
	}

	// Mint a second session and verify Logout invalidates the cache immediately.
	tok2, err := s.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Session(t.Context(), tok2) {
		t.Fatal("expected second session valid")
	}
	if err := s.endSession(t.Context(), tok2, signOut); err != nil {
		t.Fatal(err)
	}
	if s.Session(t.Context(), tok2) {
		t.Fatal("expected logged-out session cache entry to be invalidated")
	}
}

func TestSessionCacheCapEvictionGenBarrierAndClose(t *testing.T) {
	t.Parallel()
	dir := fixtureDir(t)
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1_760_000_000, 0).UTC()
	s.now = func() time.Time { return now }

	// Mint maxLocalSessions+2 sessions so the earliest sessions are pruned from SQLite
	// AND evicted from the in-memory sessionCache immediately.
	tokens := make([]string, 0, maxLocalSessions+2)
	for i := 0; i < maxLocalSessions+2; i++ {
		now = now.Add(time.Second)
		tok, err := s.NewSession(t.Context())
		if err != nil {
			t.Fatalf("NewSession %d: %v", i, err)
		}
		tokens = append(tokens, tok)
	}
	if s.Session(t.Context(), tokens[0]) {
		t.Fatal("expected oldest pruned session to be evicted from sessionCache")
	}
	if !s.Session(t.Context(), tokens[len(tokens)-1]) {
		t.Fatal("expected newest session to remain valid")
	}

	// Capture cache generation before Logout and ensure Remember refuses
	// to resurrect the invalidated session afterward.
	tokLive := tokens[len(tokens)-1]
	thLive := tokenHash(tokLive)
	staleGen := s.sessions.Revision()
	if err := s.endSession(t.Context(), tokLive, signOut); err != nil {
		t.Fatal(err)
	}
	s.sessions.Remember(thLive, 120, now.Unix(), staleGen)
	if s.Session(t.Context(), tokLive) {
		t.Fatal("expected stale-generation cache write after Logout to be dropped")
	}

	// Store.Close must clear all cached sessions.
	tok3, err := s.NewSession(t.Context())
	if err != nil {
		t.Fatal(fmt.Errorf("NewSession before Close: %w", err))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s.Session(t.Context(), tok3) {
		t.Fatal("closed store retained a session")
	}
}

func TestD5ClaimActivityRollback(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	code, err := s.IssueClaimCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("CREATE TRIGGER fail_activity BEFORE INSERT ON session_activity BEGIN SELECT RAISE(ABORT,'fixture'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Claim(ctx, code.Code, testPassword); err == nil {
		t.Fatal("claim committed without activity")
	}
	if claimed, err := s.Claimed(ctx); err != nil || claimed {
		t.Error("partial owner claim", err)
	}
	if _, err = s.db.Exec("DROP TRIGGER fail_activity"); err != nil {
		t.Fatal(err)
	}
	tok, err := s.Claim(ctx, code.Code, testPassword)
	if err != nil || !s.Session(ctx, tok) {
		t.Fatal("claim could not retry", err)
	}
}

func TestD5IdlePolicyRollback(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	tok, err := s.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("CREATE TRIGGER fail_idle BEFORE UPDATE ON session_activity BEGIN SELECT RAISE(ABORT,'fixture'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetSessionAutoLockMinutes(ctx, 0); err == nil {
		t.Error("policy published despite failed activity write")
	}
	if s.SessionAutoLockMinutes(ctx) != 120 || !s.Session(ctx, tok) {
		t.Error("failed update changed cached policy")
	}
	var n int
	if err = s.db.QueryRow("SELECT count(*) FROM instance_security_meta WHERE k='session_idle_minutes'").Scan(&n); err != nil || n != 0 {
		t.Error("failed update changed durable policy", err)
	}
	if _, err = s.db.Exec("DROP TRIGGER fail_idle"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SetSessionAutoLockMinutes(ctx, 5); err != nil {
		t.Fatal(err)
	}
}

func TestD5ExpiredSessionNotRenewed(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	tok, err := s.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(3 * time.Hour)
	if list, err := s.ListActiveSessions(ctx, tok); err != nil || len(list) != 0 {
		t.Error("idle session listed as active", err)
	}
	if _, err = s.SetSessionAutoLockMinutes(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if s.Session(ctx, tok) {
		t.Fatal("policy change revived expired session")
	}
}

func TestD5ConcurrentInvalidation(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	for range 5 {
		tok, err := s.NewSession(ctx)
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		done := make(chan bool, 8)
		for range cap(done) {
			go func() { <-start; s.Session(ctx, tok); done <- true }()
		}
		close(start)
		if err = s.endSession(ctx, tok, lockSession); err != nil {
			t.Fatal(err)
		}
		for range cap(done) {
			<-done
		}
		if s.Session(ctx, tok) {
			t.Fatal("late cache write after invalidation")
		}
	}
}

func TestD5RefreshRollback(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	tok, err := s.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("CREATE TRIGGER hold_touch BEFORE INSERT ON session_activity BEGIN SELECT RAISE(ABORT,'fixture'); END"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if s.Session(ctx, tok) {
		t.Fatal("failed renewal was cached")
	}
	var expires int64
	if err = s.db.QueryRow("SELECT expires FROM sessions WHERE token_hash=?", tokenHash(tok)).Scan(&expires); err != nil || expires != now.Add(SessionLifetime-time.Minute).Unix() {
		t.Fatal("failed renewal changed deadline", err)
	}
	if _, err = s.db.Exec("DROP TRIGGER hold_touch"); err != nil || !s.Session(ctx, tok) {
		t.Fatal("renewal retry failed", err)
	}
}

func TestSessionConcurrentRefreshWritesOneDeadline(t *testing.T) {
	s := fixtureStore(t)
	ctx := t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	token, err := s.NewSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`CREATE TABLE renewals(expires INTEGER);
CREATE TRIGGER count_renewal AFTER UPDATE OF expires ON sessions
BEGIN INSERT INTO renewals VALUES(NEW.expires); END`); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	// Hold the single connection until every concurrent request has missed
	// the same cache entry. No timing assumptions about SQLite writes.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	start := s.db.Stats().WaitCount
	done := make(chan bool, 5)
	for range cap(done) {
		go func() { done <- s.Session(ctx, token) }()
	}
	deadline := time.Now().Add(3 * time.Second)
	for s.db.Stats().WaitCount-start < int64(cap(done)) {
		if time.Now().After(deadline) {
			t.Fatal("requests did not queue for refresh")
		}
		time.Sleep(time.Millisecond)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	for range cap(done) {
		if !<-done {
			t.Fatal("refresh denied")
		}
	}
	var n int
	var expires, seen int64
	if err = s.db.QueryRow("SELECT (SELECT COUNT(*) FROM renewals),expires,last_seen_at FROM sessions JOIN session_activity USING(token_hash) WHERE token_hash=?", tokenHash(token)).Scan(&n, &expires, &seen); err != nil {
		t.Fatal(err)
	}
	if n != 1 || expires != now.Add(SessionLifetime).Unix() || seen != now.Unix() {
		t.Fatalf("refresh committed %d deadlines, expires=%d seen=%d", n, expires, seen)
	}
	if err = s.endSession(ctx, token, signOut); err != nil || s.Session(ctx, token) {
		t.Fatal("session survived revocation", err)
	}
}
