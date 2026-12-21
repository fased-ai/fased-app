package core

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/fased-ai/fased-app/internal/tradeexec"
)

// executeBoundLighterSign caches the prepared intent (fixing nonce/expiredAt/approvalExpiry)
// across the 403 step_up_required challenge -> retry flow so digest-bound "lighter-sign" proofs
// always match the exact transaction passed to fased-signer.
func (h *HTTPHandler) executeBoundLighterSign(
	w http.ResponseWriter,
	r *http.Request,
	token, route, accountID string,
	reqPayload any,
	prepareFn func(ctx context.Context) (digest string, execFn func(context.Context) (any, error), err error),
) {
	ctx := r.Context()
	writeExecErr := func(err error) {
		if errors.Is(err, tradeexec.ErrLighterSubmitted) {
			writeError(w, 409, tradeexec.ErrLighterSubmitted.Error())
			return
		}
		var up tradeexec.LighterUpstreamError
		if errors.As(err, &up) {
			writeError(w, 502, up.Error())
			return
		}
		writeCustodyError(w, err)
	}

	if !h.hasAnyOwnerAuth(ctx) {
		_, execFn, err := prepareFn(ctx)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		res, err := execFn(ctx)
		if err != nil {
			writeExecErr(err)
			return
		}
		writeJSON(w, 200, res)
		return
	}

	cacheKey := preparedPlanCacheKey(token, route, reqPayload)
	if cached, ok := h.store.lookupPreparedCustodyPlan(cacheKey); ok && cached.walletID == strings.TrimSpace(accountID) {
		authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "lighter-sign", accountID, cached.digest)
		if !stepOK {
			return
		}
		h.store.deletePreparedCustodyPlan(cacheKey)
		res, err := cached.exec(attachOwnerProofFromCtx(ctx, authCtx))
		if err != nil {
			writeExecErr(err)
			return
		}
		writeJSON(w, 200, res)
		return
	}

	digest, execFn, err := prepareFn(ctx)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	plan := &preparedCustodyPlan{
		action:   "lighter-sign",
		walletID: strings.TrimSpace(accountID),
		digest:   digest,
		exec:     execFn,
	}
	h.store.storePreparedCustodyPlan(cacheKey, plan)

	authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "lighter-sign", accountID, digest)
	if !stepOK {
		return
	}
	h.store.deletePreparedCustodyPlan(cacheKey)
	res, err := plan.exec(attachOwnerProofFromCtx(ctx, authCtx))
	if err != nil {
		writeExecErr(err)
		return
	}
	writeJSON(w, 200, res)
}
