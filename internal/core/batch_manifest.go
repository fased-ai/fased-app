package core

import (
	"context"
	"errors"
	"net/http"

	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// Only the host has the current authenticated session and can answer the
// step-up challenge. Trade execution owns the single-use review.
func (h *HTTPHandler) confirmSigner(w http.ResponseWriter, r *http.Request, base context.Context, token, action, wallet, route string, payload any, prepare tradeexec.PrepareSigner, report func(http.ResponseWriter, error)) (any, bool) {
	res, ok, err := h.store.reviews.RunSigner(h.store.now, tokenHash(token), action, wallet, route, payload, prepare, func(digest string) (context.Context, bool) {
		auth, ok := h.requireStepUpCtxBound(w, r, token, action, wallet, digest)
		return attachOwnerProofFromCtx(base, auth), ok
	})
	if err != nil {
		report(w, err)
	}
	return res, ok
}

func (h *HTTPHandler) executeManifestBoundBatch(w http.ResponseWriter, r *http.Request, token, route string, payload any, prepare tradeexec.ManifestPreparation) {
	ctx := r.Context()
	res, ok := h.confirmSigner(w, r, ctx, token, "execute-batch", "*", route, payload, h.store.execution.ManifestReview(ctx, prepare), func(w http.ResponseWriter, err error) {
		switch {
		case errors.Is(err, tradeexec.ErrManifestPreparation):
			writeError(w, 400, err.Error())
		case errors.Is(err, tradeexec.ErrSignerUnavailable):
			writeError(w, 503, err.Error())
		default:
			writeCustodyError(w, err)
		}
	})
	if ok {
		writeJSON(w, 200, res)
	}
}

func (h *HTTPHandler) executeBoundEVMSign(w http.ResponseWriter, r *http.Request, ctx context.Context, token, route, wallet string, payload any, prepare tradeexec.EVMPreparation, report func(http.ResponseWriter, error)) (any, bool) {
	return h.confirmSigner(w, r, ctx, token, "evm-sign", wallet, route, payload, tradeexec.EVMReview(ctx, wallet, prepare), report)
}
