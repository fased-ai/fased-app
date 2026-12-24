package auth

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestValidPasswordAndTokens(t *testing.T) {
	t.Parallel()
	if ValidPassword("short12") {
		t.Fatal("admitted short password")
	}
	if !ValidPassword("eight123") {
		t.Fatal("rejected 8-rune ASCII password")
	}
	if !ValidPassword(strings.Repeat("é", 8)) {
		t.Fatal("rejected 8-rune UTF-8 password")
	}
	if ValidPassword(strings.Repeat("a", 1025)) {
		t.Fatal("admitted oversized password")
	}

	t1, err := RandomToken()
	if err != nil || len(t1) != 43 {
		t.Fatalf("unexpected token len=%d err=%v", len(t1), err)
	}
	t2, err := RandomToken()
	if err != nil || t1 == t2 {
		t.Fatal("expected distinct tokens")
	}
	if len(TokenHash(t1)) != 64 || TokenHash(t1) == TokenHash(t2) {
		t.Fatal("unexpected token hash")
	}

	csrf := CSRFToken(t1)
	if !VerifyCSRF(csrf, t1) {
		t.Fatal("VerifyCSRF failed for matching token")
	}
	if VerifyCSRF(csrf, t2) || VerifyCSRF("wrong", t1) || VerifyCSRF("", "") {
		t.Fatal("VerifyCSRF accepted mismatched or empty token")
	}
}

func TestRateLimiterWindowEvictionAndConcurrency(t *testing.T) {
	t.Parallel()
	var limiter RateLimiter
	now := time.Unix(1795400000, 0)

	if !limiter.Allow(now, "auth|1.2.3.4", 2) || !limiter.Allow(now, "auth|1.2.3.4", 2) {
		t.Fatal("expected initial attempts within limit to pass")
	}
	if limiter.Allow(now, "auth|1.2.3.4", 2) {
		t.Fatal("expected third attempt in same minute to be denied")
	}
	if !limiter.Allow(now.Add(time.Minute), "auth|1.2.3.4", 2) {
		t.Fatal("expected reset after one minute")
	}

	// Verify 1024-bucket cap eviction under concurrent access.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				key := fmt.Sprintf("bucket|%d", base*200+i)
				_ = limiter.Allow(now, key, 5)
			}
		}(g)
	}
	wg.Wait()
	if len(limiter.buckets) > 1024 {
		t.Fatalf("limiter exceeded max capacity 1024: %d", len(limiter.buckets))
	}
}

func TestHost7Confirmations(t *testing.T) {
	var c Confirmations
	now := time.Unix(100, 0)
	issue := func() string {
		token, expiry, err := c.Issue(now, "session", "policy", "wallet", "DIGEST", "proof")
		if err != nil || !expiry.Equal(now.Add(90*time.Second)) {
			t.Fatal(expiry, err)
		}
		return token
	}
	token := issue()
	for _, other := range []struct{ session, action, wallet, digest string }{
		{"other", "policy", "wallet", "digest"}, {"session", "other", "wallet", "digest"}, {"session", "policy", "other", "digest"}, {"session", "policy", "wallet", ""},
	} {
		if _, ok := c.Consume(now, token, other.session, other.action, other.wallet, other.digest, false); ok {
			t.Fatal("accepted changed scope")
		}
	}
	if c.Digest(now, token, "session", "policy", "wallet") != "digest" {
		t.Fatal("scope mismatch consumed confirmation")
	}
	var wg sync.WaitGroup
	wins := make(chan bool, 16)
	for range 16 {
		wg.Go(func() {
			proof, ok := c.Consume(now, token, "session", "policy", "wallet", "digest", false)
			if ok {
				wins <- proof == "proof"
			}
		})
	}
	wg.Wait()
	if len(wins) != 1 || !<-wins {
		t.Fatal("confirmation did not have a unique consumer")
	}
	if _, ok := c.Consume(now.Add(90*time.Second), issue(), "session", "policy", "wallet", "digest", false); ok {
		t.Fatal("accepted expired confirmation")
	}
	c.BeginPasskey(now, Registration, "challenge", "session")
	if c.FinishPasskey(now.Add(125*time.Second), Registration, "challenge", "session") {
		t.Fatal("accepted expired registration")
	}
}

func TestC7ConfirmationScope(t *testing.T) {
	var c Confirmations
	now := time.Unix(1, 0)
	for _, fields := range [][3]string{{"", "policy", "a"}, {"s", "", "a"}, {"s", "policy", ""}} {
		if _, _, err := c.Issue(now, fields[0], fields[1], fields[2], "", ""); err == nil {
			t.Error("accepted incomplete confirmation", fields)
		}
	}
	issue := func(s string) string {
		token, _, err := c.Issue(now, s, "execute", "a", "DEAD", "proof")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	a, b := issue("a"), issue("b")
	c.Revoke("a")
	if c.Digest(now, a, "a", "execute", "a") != "" || c.Digest(now, b, "b", "execute", "a") != "dead" {
		t.Error("session revocation")
	}
	c.Revoke("")
	if _, ok := c.Consume(now, b, "b", "execute", "a", "dead", false); ok {
		t.Error("global revocation")
	}
}

func TestC8RegistrationSession(t *testing.T) {
	var c Confirmations
	now := time.Unix(100, 0)
	c.BeginPasskey(now, Registration, "registration", "first")
	if c.FinishPasskey(now, Registration, "registration", "other") || !c.FinishPasskey(now, Registration, "registration", "first") || c.FinishPasskey(now, Registration, "registration", "first") {
		t.Fatal("registration must be single-use in the originating session")
	}
}
