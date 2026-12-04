package core

import (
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
