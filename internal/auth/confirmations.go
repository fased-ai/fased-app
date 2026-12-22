package auth

import (
	"strings"
	"sync"
	"time"
)

// Confirmations holds only short-lived authorizations for one HTTP host.
// Core supplies its existing session hash and the signer-normalized scope.
type Confirmations struct {
	mu      sync.Mutex
	pending map[string]confirmation
}

type confirmation struct {
	session, action, wallet, digest, proof string
	expires                                time.Time
}

func (c *Confirmations) put(now time.Time, key string, v confirmation) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		c.pending = make(map[string]confirmation)
	}
	for k, entry := range c.pending {
		if !now.Before(entry.expires) {
			delete(c.pending, k)
		}
	}
	c.pending[key] = v
}

func (c *Confirmations) Issue(now time.Time, session, action, wallet, digest, proof string) (string, time.Time, error) {
	token, err := RandomToken()
	if err != nil {
		return "", time.Time{}, err
	}
	expires := now.Add(90 * time.Second)
	c.put(now, TokenHash(token), confirmation{session, action, wallet, strings.ToLower(strings.TrimSpace(digest)), strings.TrimSpace(proof), expires})
	return token, expires, nil
}

func (c *Confirmations) Digest(now time.Time, token, session, action, wallet string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.pending[TokenHash(token)]
	if v.matches(now, session, action, wallet, false) {
		return v.digest
	}
	return ""
}

func (v confirmation) matches(now time.Time, session, action, wallet string, allowWildcard bool) bool {
	return now.Before(v.expires) && ConstantTimeEqual([]byte(v.session), []byte(session)) &&
		v.action == action && (v.wallet == wallet || allowWildcard && v.wallet == "*")
}

func (c *Confirmations) Consume(now time.Time, token, session, action, wallet, digest string, allowWildcard bool) (string, bool) {
	key := TokenHash(token)
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.pending[key]
	if !ok || !v.matches(now, session, action, wallet, allowWildcard) || !ConstantTimeEqual([]byte(v.digest), []byte(digest)) {
		return "", false
	}
	delete(c.pending, key)
	return v.proof, true
}

func (c *Confirmations) Register(now time.Time, challenge, session string) {
	if challenge = strings.TrimSpace(challenge); challenge != "" && session != "" {
		c.put(now, "register:"+challenge, confirmation{session: session, expires: now.Add(125 * time.Second)})
	}
}

func (c *Confirmations) FinishRegistration(now time.Time, challenge, session string) bool {
	key := "register:" + strings.TrimSpace(challenge)
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.pending[key]
	delete(c.pending, key)
	return ok && session != "" && session == v.session && now.Before(v.expires)
}

// Revoke removes both pending registrations and step-ups. An empty session
// invalidates the whole host, including after a restore.
func (c *Confirmations) Revoke(session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range c.pending {
		if session == "" || v.session == session {
			delete(c.pending, k)
		}
	}
}
