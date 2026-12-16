package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
)

// Owner confirmation spans two HTTP requests. Keep only the signer review
// reference and display amounts. Never re-quote an approved transaction.
type swapReviewKey struct{ sessionHash, wallet, digest string }
type pendingSwap struct {
	orderHash string
	expires   time.Time
	quantity  float64
	quote     JupiterSwapQuoteResponse
}
type manualSwapKey struct{}
type manualSwap struct {
	pending *pendingSwap
	retry   bool
}

func swapOrderHash(order trade.OrderRequest) string {
	raw, err := json.Marshal(order)
	if err != nil {
		return ""
	}
	return tokenHash(string(raw))
}

func (h *HTTPHandler) manualSwapContext(w http.ResponseWriter, r *http.Request, token, wallet string, order trade.OrderRequest) (context.Context, bool) {
	m := &manualSwap{}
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
		m.pending = &p
		m.retry = true
	}
	return context.WithValue(ctx, manualSwapKey{}, m), true
}

func (h *HTTPHandler) requestSwapApproval(w http.ResponseWriter, r *http.Request, token string, order trade.OrderRequest, m *manualSwap) {
	if m == nil || m.retry || m.pending == nil {
		writeError(w, 409, "missing swap review")
		return
	}
	p := *m.pending
	rev := p.quote.Review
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

// Resolve identity from the authenticated manual route or an internal
// scheduler assignment. The signer separately checks the wallet grant.
func swapAuthority(ctx context.Context, req trade.OrderRequest) (string, string, error) {
	if req.Mode == trade.ModeBot || req.Mode == trade.ModeAIAgent {
		if id := strings.TrimSpace(req.AgentID); id != "" {
			return "agent:" + id, "", nil
		}
		if id := strings.TrimSpace(req.BotID); req.Mode == trade.ModeBot && id != "" {
			return "skill:" + id, id, nil
		}
	} else if req.Mode == trade.ModeManual && ctx.Value(manualSwapKey{}) != nil && req.AgentID == "" && req.BotID == "" {
		return "owner", "", nil
	}
	return "", "", custody.ErrRoleDenied
}

func (m *manualSwap) review(w custody.WalletPublic, quantity float64, q JupiterSwapQuoteResponse) error {
	rev := q.Review
	if rev == nil || rev.ID == "" || rev.TxDigest == "" || rev.WalletID != w.ID || rev.Operation != "jupiter.swap" || rev.IsBotOrAuto || !rev.SimulationOK {
		return errors.New("invalid manual swap review")
	}
	if custody.AllowInteractiveAutoExecution(w, *rev, "owner") {
		return nil
	}
	m.pending = &pendingSwap{quantity: quantity, quote: JupiterSwapQuoteResponse{
		WalletID: w.ID, InputMint: q.InputMint, OutputMint: q.OutputMint, AmountHuman: q.AmountHuman, OutAmountHuman: q.OutAmountHuman, InputValueUSD: q.InputValueUSD, OutputValueUSD: q.OutputValueUSD,
		Review: &custody.WalletReview{ID: rev.ID, WalletID: w.ID, TxDigest: rev.TxDigest, SimulationOK: true},
	}}
	return trade.ErrReviewRequired
}
