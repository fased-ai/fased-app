package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ValidPassword checks UTF-8 validity, trimmed minimum rune count, and maximum byte bound for owner passwords.
func ValidPassword(password string) bool {
	return CheckPassword(password, true) == nil
}

var (
	ErrLocalPassword  = errors.New("use a password of at least 6 characters and at most 1024 bytes")
	ErrRemotePassword = errors.New("use a password of at least 8 characters and at most 1024 bytes")
)

// CheckPassword applies the existing local or remote owner password limits.
func CheckPassword(password string, remote bool) error {
	minimum, invalid := 6, ErrLocalPassword
	if remote {
		minimum, invalid = 8, ErrRemotePassword
	}
	if len(password) > 1024 || !utf8.ValidString(password) || utf8.RuneCountInString(strings.TrimSpace(password)) < minimum {
		return invalid
	}
	return nil
}

// RandomToken returns a 43-character base64url encoding of 32 random bytes.
func RandomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// TokenHash returns the canonical lowercase SHA-256 hex digest of a bearer token or claim code.
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CSRFToken derives the domain-separated HMAC-SHA256 CSRF token bound to a session token.
func CSRFToken(token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte("fased-core-csrf-v1"))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyCSRF performs constant-time validation of a provided CSRF header against the session token.
func VerifyCSRF(provided, token string) bool {
	if token == "" || provided == "" {
		return false
	}
	return ConstantTimeEqual([]byte(provided), []byte(CSRFToken(token)))
}

// CSRFTokenWithSecret derives a server-keyed HMAC-SHA256 CSRF token bound to both
// a persistent per-instance secret and the active session token.
func CSRFTokenWithSecret(secret []byte, token string) string {
	if len(secret) == 0 {
		return CSRFToken(token)
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("fased-core-csrf-v2:"))
	_, _ = mac.Write([]byte(token))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyCSRFWithSecret validates a CSRF header using the persistent per-instance secret.
func VerifyCSRFWithSecret(secret []byte, provided, token string) bool {
	if token == "" || provided == "" {
		return false
	}
	if len(secret) == 0 {
		return VerifyCSRF(provided, token)
	}
	return ConstantTimeEqual([]byte(provided), []byte(CSRFTokenWithSecret(secret, token)))
}

// ConstantTimeEqual reports whether a and b contain identical bytes in constant time.
func ConstantTimeEqual(a, b []byte) bool {
	return subtle.ConstantTimeCompare(a, b) == 1
}

type rateWindow struct {
	start    time.Time
	lastSeen time.Time
	attempts int
	locked   bool
}

// RateLimiter enforces per-key rate limits with bounded memory (1,024 active buckets).
// Expired buckets are purged first; unlocked idle buckets are evicted LRU so IP spray
// cannot DoS ordinary traffic, while actively locked-out buckets are never evicted.
type RateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateWindow
}

// Allow consumes one attempt for key at now and returns false when limit attempts in the current minute are exhausted.
func (l *RateLimiter) Allow(now time.Time, key string, limit int) bool {
	ok, _ := l.AllowWait(now, key, limit)
	return ok
}

// AllowWait consumes one attempt for key at now and returns whether it is permitted
// alongside the remaining wait duration when denied.
func (l *RateLimiter) AllowWait(now time.Time, key string, limit int) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = map[string]*rateWindow{}
	}
	w := l.buckets[key]
	if w == nil {
		if len(l.buckets) >= 1024 {
			for k, existing := range l.buckets {
				if now.Sub(existing.start) >= time.Minute {
					delete(l.buckets, k)
				}
			}
		}
		if len(l.buckets) >= 1024 {
			// First prefer evicting the oldest idle UNLOCKED bucket (LRU) so ordinary flooding
			// cannot clear active lockouts. If ALL 1,024 buckets are actively locked (distributed
			// spray), evict the oldest locked bucket rather than triggering a global fail-closed DoS.
			var evictKey string
			var oldest time.Time
			for k, existing := range l.buckets {
				if existing.locked {
					continue
				}
				if evictKey == "" || existing.lastSeen.Before(oldest) {
					evictKey = k
					oldest = existing.lastSeen
				}
			}
			if evictKey == "" {
				for k, existing := range l.buckets {
					if evictKey == "" || existing.lastSeen.Before(oldest) {
						evictKey = k
						oldest = existing.lastSeen
					}
				}
			}
			if evictKey != "" {
				delete(l.buckets, evictKey)
			}
		}
		w = &rateWindow{start: now, lastSeen: now}
		l.buckets[key] = w
	}
	if now.Sub(w.start) >= time.Minute {
		w.start = now
		w.attempts = 0
		w.locked = false
	}
	w.lastSeen = now
	if w.attempts >= limit {
		w.locked = true
		wait := time.Minute - now.Sub(w.start)
		if wait < time.Second {
			wait = time.Second
		}
		return false, wait
	}
	w.attempts++
	if w.attempts >= limit {
		w.locked = true
	}
	return true, 0
}

type backoffEntry struct {
	windowStart time.Time
	lastSeen    time.Time
	failures    int
	blockedTill time.Time
}

const (
	maxBackoffKeys    = 1024
	defaultBackoffKey = "_global"
)

// GlobalBackoff enforces bounded-memory per-key (per-IP / per-scope) progressive backoff
// against credential stuffing without allowing remote failure sprays to lock out other IPs.
type GlobalBackoff struct {
	mu      sync.Mutex
	entries map[string]*backoffEntry
}

func normalizeBackoffKey(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return defaultBackoffKey
	}
	return k
}

func (g *GlobalBackoff) evictLocked(now time.Time) {
	if len(g.entries) < maxBackoffKeys {
		return
	}
	for k, e := range g.entries {
		expiredWindow := !e.windowStart.IsZero() && now.Sub(e.windowStart) >= 5*time.Minute
		expiredBlock := e.blockedTill.IsZero() || !now.Before(e.blockedTill)
		if expiredWindow && expiredBlock {
			delete(g.entries, k)
		}
	}
	if len(g.entries) < maxBackoffKeys {
		return
	}
	var evictKey string
	var oldest time.Time
	for k, e := range g.entries {
		if evictKey == "" || e.lastSeen.Before(oldest) {
			evictKey = k
			oldest = e.lastSeen
		}
	}
	if evictKey != "" {
		delete(g.entries, evictKey)
	}
}

// Allow reports whether an unauthenticated login/claim attempt on the default key is permitted at now.
func (g *GlobalBackoff) Allow(now time.Time) bool {
	ok, _ := g.AllowKeyWait(now, defaultBackoffKey)
	return ok
}

// AllowWait reports whether an attempt on the default key is permitted at now and remaining wait if denied.
func (g *GlobalBackoff) AllowWait(now time.Time) (bool, time.Duration) {
	return g.AllowKeyWait(now, defaultBackoffKey)
}

// AllowKey reports whether an attempt for key is permitted at now.
func (g *GlobalBackoff) AllowKey(now time.Time, key string) bool {
	ok, _ := g.AllowKeyWait(now, key)
	return ok
}

// AllowKeyWait reports whether an attempt for key (e.g., per-IP or per-scope) is permitted at now
// and returns the remaining lockout wait duration when denied.
func (g *GlobalBackoff) AllowKeyWait(now time.Time, key string) (bool, time.Duration) {
	k := normalizeBackoffKey(key)
	g.mu.Lock()
	defer g.mu.Unlock()
	e := g.entries[k]
	if e == nil {
		return true, 0
	}
	e.lastSeen = now
	if !e.blockedTill.IsZero() && now.Before(e.blockedTill) {
		wait := e.blockedTill.Sub(now)
		if wait < time.Second {
			wait = time.Second
		}
		return false, wait
	}
	if !e.windowStart.IsZero() && now.Sub(e.windowStart) >= 5*time.Minute {
		delete(g.entries, k)
	}
	return true, 0
}

// RecordFailure increments the default key's failure counter.
func (g *GlobalBackoff) RecordFailure(now time.Time) {
	g.RecordFailureKey(now, defaultBackoffKey)
}

// RecordFailureKey increments key's failure counter and applies progressive cooldowns
// (30+ in 5m -> 15s, 60+ -> 60s, 100+ -> 5m) isolated strictly to that key.
func (g *GlobalBackoff) RecordFailureKey(now time.Time, key string) {
	k := normalizeBackoffKey(key)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.entries == nil {
		g.entries = make(map[string]*backoffEntry)
	}
	e := g.entries[k]
	if e == nil {
		g.evictLocked(now)
		e = &backoffEntry{windowStart: now, lastSeen: now}
		g.entries[k] = e
	}
	e.lastSeen = now
	if e.windowStart.IsZero() || now.Sub(e.windowStart) >= 5*time.Minute {
		e.windowStart = now
		e.failures = 0
	}
	e.failures++
	switch {
	case e.failures >= 100:
		e.blockedTill = now.Add(5 * time.Minute)
	case e.failures >= 60:
		e.blockedTill = now.Add(60 * time.Second)
	case e.failures >= 30:
		e.blockedTill = now.Add(15 * time.Second)
	}
}

// Reset clears the default key's failure counter.
func (g *GlobalBackoff) Reset() {
	g.ResetKey(defaultBackoffKey)
}

// ResetKey clears key's failure counter upon a successful owner authentication.
func (g *GlobalBackoff) ResetKey(key string) {
	k := normalizeBackoffKey(key)
	g.mu.Lock()
	delete(g.entries, k)
	g.mu.Unlock()
}

// LocalLaunch is a process-only handoff. Core serializes replacement and
// redemption with the same lock as the session transaction.
type LocalLaunch struct {
	digest  string
	expires time.Time
}

func (l *LocalLaunch) Issue(ctx context.Context, now time.Time) (string, error) {
	code, err := RandomToken()
	if err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	*l = LocalLaunch{digest: TokenHash(code), expires: now.Add(2 * time.Minute)}
	return code, nil
}

func (l *LocalLaunch) Take(code string, now time.Time) bool {
	if len(code) != 43 || !now.Before(l.expires) || !ConstantTimeEqual([]byte(l.digest), []byte(TokenHash(code))) {
		return false
	}
	*l = LocalLaunch{}
	return true
}

// LocalCredential gives an existing Core password precedence over first
// signer unlock. Peer verification and password-required mode stay in Core.
type LocalCredential uint8

const (
	LocalAutomatic LocalCredential = iota
	LocalPassword
	LocalWalletUnlock
)

func LocalAccess(password, signer bool) LocalCredential {
	if password {
		return LocalPassword
	}
	if signer {
		return LocalWalletUnlock
	}
	return LocalAutomatic
}
