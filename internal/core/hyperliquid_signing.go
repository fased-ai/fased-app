package core

import (
	"context"
	"errors"
	"net/http"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/trade"
	"github.com/fased-ai/fased-app/internal/tradeexec"
)

func writeVenueStepUpRequired(w http.ResponseWriter, action, accountID, bindingDigest, prepareID string, expiresAt int64) {
	resp := map[string]any{
		"error":          "Owner confirmation required",
		"code":           "step_up_required",
		"action":         action,
		"walletId":       accountID,
		"bindingDigest":  bindingDigest,
		"prepareId":      prepareID,
		"requiresStepUp": true,
	}
	if expiresAt > 0 {
		resp["expiresAt"] = expiresAt
	}
	writeJSON(w, 403, resp)
}

func writeHyperliquidExecError(w http.ResponseWriter, err error) {
	if errors.Is(err, custody.ErrOwnerAuthRequired) || errors.Is(err, custody.ErrVaultLocked) || errors.Is(err, custody.ErrProtectedKEKUnavailable) || errors.Is(err, custody.ErrWrongPassword) {
		writeCustodyError(w, err)
		return
	}
	if errors.Is(err, trade.ErrKillSwitchActive) || errors.Is(err, errGlobalKillSwitchActive) || errors.Is(err, trade.ErrRiskRejected) || errors.Is(err, custody.ErrPolicyDenied) {
		writeError(w, 403, err.Error())
		return
	}
	writeError(w, 400, err.Error())
}

// HTTP owns the owner proof. Consume the same cached review once, after
// verification, even if two requests presented it concurrently.
func (h *HTTPHandler) confirmVenueReview(w http.ResponseWriter, r *http.Request, ctx context.Context, token, action, id, presented string, force bool, review tradeexec.OrderReview) (context.Context, bool) {
	if review.RequiresStepUp || force {
		if presented == "" {
			writeVenueStepUpRequired(w, action, id, review.Digest, review.ID, review.Expires.Unix())
			return ctx, false
		}
		auth, ok := h.requireStepUpCtxBound(w, r, token, action, id, review.Digest)
		if !ok {
			return ctx, false
		}
		ctx = auth
	}
	bound, err := h.store.reviews.BindOrder(ctx, h.store.now(), review)
	if err != nil {
		writeError(w, 400, err.Error())
		return ctx, false
	}
	return bound, true
}
