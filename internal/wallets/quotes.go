package wallets

import (
	"strings"
	"sync"
	"time"
)

// Quotes are workspace-local, single-use and never restored across restarts.
// Preserve case for non-EVM recipients (including Solana and Zcash).
type quoteKey struct{ kind, source, terms, recipient, deposit string }
type quoteBook struct {
	mu     sync.Mutex
	expiry map[quoteKey]time.Time
}

func (q *quoteBook) record(k quoteKey) {
	if strings.TrimSpace(k.source) == "" || strings.TrimSpace(k.deposit) == "" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	if q.expiry == nil {
		q.expiry = make(map[quoteKey]time.Time)
	}
	for key, end := range q.expiry {
		if !now.Before(end) {
			delete(q.expiry, key)
		}
	}
	q.expiry[k] = now.Add(5 * time.Minute)
}

func (q *quoteBook) check(k quoteKey, consume bool) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	ok := time.Now().Before(q.expiry[k])
	if consume || !ok {
		delete(q.expiry, k)
	}
	return ok
}
