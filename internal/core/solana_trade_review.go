package core

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// Owner confirmation spans two HTTP requests. Keep only the signer review
// reference and display amounts. Never re-quote an approved transaction.
type swapReviewKey struct{ sessionHash, wallet, digest string }
type pendingSwap struct {
	orderHash string
	expires   time.Time
	review    tradeexec.ManualSwap
}

func swapOrderHash(order trade.OrderRequest) string {
	raw, err := json.Marshal(order)
	if err != nil {
		return ""
	}
	return tokenHash(string(raw))
}

func (h *HTTPHandler) manualSwapContext(w http.ResponseWriter, r *http.Request, token, wallet string, order trade.OrderRequest) (context.Context, bool) {
	m := &tradeexec.ManualSwap{}
	ctx := r.Context()
	if r.Header.Get(stepUpHeaderName) != "" {
		digest := h.presentedStepUpDigest(r, token, "execute", wallet)
		if digest == "" {
			writeError(w, 403, "a wallet-bound swap approval is required")
			return nil, false
		}
		var ok bool
		ctx, ok = h.requireStepUpCtxBound(w, r, token, "execute", wallet, digest)
		if !ok {
			return nil, false
		}
		key := swapReviewKey{tokenHash(token), wallet, digest}
		h.stepUpMu.Lock()
		p, found := h.swapReviews[key]
		delete(h.swapReviews, key)
		h.stepUpMu.Unlock()
		if !found || !h.store.now().Before(p.expires) || p.orderHash != swapOrderHash(order) {
			writeError(w, 409, "swap changed or expired; request a new review")
			return nil, false
		}
		*m = p.review
		m.Retry = true
	}
	return tradeexec.WithManualSwap(ctx, m), true
}

func (h *HTTPHandler) requestSwapApproval(w http.ResponseWriter, r *http.Request, token string, order trade.OrderRequest, m *tradeexec.ManualSwap) {
	if m == nil || m.Retry || m.Quote.Review == nil {
		writeError(w, 409, "missing swap review")
		return
	}
	p := pendingSwap{review: *m}
	rev := m.Quote.Review
	p.orderHash = swapOrderHash(order)
	if rev == nil || rev.TxDigest == "" || p.orderHash == "" || rev.WalletID == "" {
		writeError(w, 409, "invalid swap review")
		return
	}
	key := swapReviewKey{tokenHash(token), rev.WalletID, rev.TxDigest}
	now := h.store.now()
	p.expires = now.Add(90 * time.Second)
	h.stepUpMu.Lock()
	if h.swapReviews == nil {
		h.swapReviews = make(map[swapReviewKey]pendingSwap)
	}
	for k, prev := range h.swapReviews {
		if !now.Before(prev.expires) {
			delete(h.swapReviews, k)
		}
	}
	prev, exists := h.swapReviews[key]
	if (exists && prev.orderHash != p.orderHash) || (!exists && len(h.swapReviews) >= 64) {
		h.stepUpMu.Unlock()
		writeError(w, 409, "finish an outstanding swap review before continuing")
		return
	}
	h.swapReviews[key] = p
	h.stepUpMu.Unlock()
	h.requireStepUpCtxBound(w, r, token, "execute", rev.WalletID, rev.TxDigest)
}
