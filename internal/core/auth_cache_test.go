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
	if err := s.Logout(t.Context(), tok2); err != nil {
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

	// Capture cache generation before Logout and ensure cacheSessionIfGen refuses
	// to resurrect the invalidated session afterward.
	tokLive := tokens[len(tokens)-1]
	thLive := tokenHash(tokLive)
	s.sessionCacheMu.Lock()
	staleGen := s.sessionCacheGen
	s.sessionCacheMu.Unlock()
	if err := s.Logout(t.Context(), tokLive); err != nil {
		t.Fatal(err)
	}
	s.cacheSessionIfGen(thLive, now.Add(time.Hour).Unix(), now.Unix(), now.Unix(), staleGen)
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
	s.sessionCacheMu.Lock()
	remaining := len(s.sessionCache)
	s.sessionCacheMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected Store.Close to clear sessionCache, found %d entries for %s", remaining, tok3[:6])
	}
}
