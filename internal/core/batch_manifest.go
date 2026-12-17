package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
)

const (
	preparedCustodyTTL        = 110 * time.Second
	preparedCustodyMaxEntries = 64
)

type preparedCustodyPlan struct {
	action    string
	walletID  string
	actor     string
	digest    string
	expiresAt time.Time
	exec      func(ctx context.Context) (any, error)
}

func preparedPlanCacheKey(sessionToken, route string, payload any) string {
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(append([]byte(tokenHash(sessionToken)+"|"+route+"|"), raw...))
	return hex.EncodeToString(sum[:])
}

func (s *Store) lookupPreparedCustodyPlan(key string) (*preparedCustodyPlan, bool) {
	if s == nil || key == "" {
		return nil, false
	}
	now := s.now()
	s.batchPreparedMu.Lock()
	defer s.batchPreparedMu.Unlock()
	for k, v := range s.batchPrepared {
		if !now.Before(v.expiresAt) {
			delete(s.batchPrepared, k)
		}
	}
	plan, ok := s.batchPrepared[key]
	if !ok || plan == nil || !now.Before(plan.expiresAt) {
		return nil, false
	}
	return plan, true
}

func (s *Store) storePreparedCustodyPlan(key string, plan *preparedCustodyPlan) {
	if s == nil || key == "" || plan == nil {
		return
	}
	now := s.now()
	plan.expiresAt = now.Add(preparedCustodyTTL)
	s.batchPreparedMu.Lock()
	defer s.batchPreparedMu.Unlock()
	if s.batchPrepared == nil {
		s.batchPrepared = make(map[string]*preparedCustodyPlan)
	}
	for k, v := range s.batchPrepared {
		if !now.Before(v.expiresAt) {
			delete(s.batchPrepared, k)
		}
	}
	if len(s.batchPrepared) >= preparedCustodyMaxEntries {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range s.batchPrepared {
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(s.batchPrepared, oldestKey)
		}
	}
	s.batchPrepared[key] = plan
}

func (s *Store) deletePreparedCustodyPlan(key string) {
	if s == nil || key == "" {
		return
	}
	s.batchPreparedMu.Lock()
	delete(s.batchPrepared, key)
	s.batchPreparedMu.Unlock()
}

// executeManifestBoundBatch orchestrates prepare -> RegisterBatchManifest -> digest-bound step-up -> execute
// with a short-lived cache so the retry after owner confirmation executes the exact prepared reviews.
func (h *HTTPHandler) executeManifestBoundBatch(
	w http.ResponseWriter,
	r *http.Request,
	token, route string,
	reqPayload any,
	prepareFn func(ctx context.Context) (actor string, items []custody.BatchManifestItem, execFn func(context.Context) (any, error), immediate any, err error),
) {
	ctx := r.Context()
	cacheKey := preparedPlanCacheKey(token, route, reqPayload)
	if cached, ok := h.store.lookupPreparedCustodyPlan(cacheKey); ok {
		authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "execute-batch", "*", cached.digest)
		if !stepOK {
			return
		}
		h.store.deletePreparedCustodyPlan(cacheKey)
		res, err := cached.exec(authCtx)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, res)
		return
	}

	actor, items, execFn, immediate, err := prepareFn(ctx)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if len(items) == 0 || execFn == nil {
		writeJSON(w, 200, immediate)
		return
	}
	svc, csErr := h.store.custodyBackend()
	if csErr != nil || svc == nil {
		writeError(w, 503, "custody signer unavailable")
		return
	}
	digest, mErr := svc.RegisterBatchManifest(ctx, actor, items)
	if mErr != nil {
		writeCustodyError(w, mErr)
		return
	}
	plan := &preparedCustodyPlan{
		action:   "execute-batch",
		walletID: "*",
		actor:    actor,
		digest:   digest,
		exec:     execFn,
	}
	h.store.storePreparedCustodyPlan(cacheKey, plan)

	authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "execute-batch", "*", digest)
	if !stepOK {
		return
	}
	h.store.deletePreparedCustodyPlan(cacheKey)
	res, err := plan.exec(authCtx)
	if err != nil {
		writeCustodyError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

// executeBoundTriggerOrder orchestrates prepare -> optional bounded-auto 1-click OR txDigest-bound
// "trigger-order" step-up -> execute so interactive owner orders within caps execute in 1 click
// while manual/over-cap orders enforce digest-bound owner confirmation on the exact prepared tx.
func (h *HTTPHandler) executeBoundTriggerOrder(
	w http.ResponseWriter,
	r *http.Request,
	token, route, walletID string,
	reqPayload any,
	prepareFn func(ctx context.Context) (txDigest string, autoAllowed bool, execFn func(context.Context) (any, error), err error),
) (any, bool) {
	ctx := r.Context()
	cacheKey := preparedPlanCacheKey(token, route, reqPayload)
	if cached, ok := h.store.lookupPreparedCustodyPlan(cacheKey); ok && cached.walletID == strings.TrimSpace(walletID) {
		authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "trigger-order", walletID, cached.digest)
		if !stepOK {
			return nil, false
		}
		h.store.deletePreparedCustodyPlan(cacheKey)
		res, err := cached.exec(authCtx)
		if err != nil {
			writeError(w, 502, err.Error())
			return nil, false
		}
		return res, true
	}

	txDigest, autoAllowed, execFn, err := prepareFn(ctx)
	if err != nil {
		writeError(w, 502, err.Error())
		return nil, false
	}
	if execFn == nil {
		return nil, true
	}
	if strings.TrimSpace(txDigest) == "" || autoAllowed {
		res, eErr := execFn(ctx)
		if eErr != nil {
			writeError(w, 502, eErr.Error())
			return nil, false
		}
		return res, true
	}
	plan := &preparedCustodyPlan{
		action:   "trigger-order",
		walletID: strings.TrimSpace(walletID),
		digest:   strings.ToLower(strings.TrimSpace(txDigest)),
		exec:     execFn,
	}
	h.store.storePreparedCustodyPlan(cacheKey, plan)

	authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "trigger-order", walletID, plan.digest)
	if !stepOK {
		return nil, false
	}
	h.store.deletePreparedCustodyPlan(cacheKey)
	res, err := plan.exec(authCtx)
	if err != nil {
		writeError(w, 502, err.Error())
		return nil, false
	}
	return res, true
}

// executeBoundEVMSign prepares an EIP-712 signing payload once (fixing timestamps/nonces/salts),
// enforces a digest-bound "evm-sign" step-up on evmWalletID, and caches the exact prepared payload
// across the step-up retry so the signer proof digest matches the exact signed structHash.
func (h *HTTPHandler) executeBoundEVMSign(
	w http.ResponseWriter,
	r *http.Request,
	baseCtx context.Context,
	token, route, evmWalletID string,
	reqPayload any,
	prepareFn func(ctx context.Context) (signReq custody.EVMSignTypedDataRequest, execFn func(context.Context) (any, error), err error),
	onErr func(http.ResponseWriter, error),
) (any, bool) {
	cacheKey := preparedPlanCacheKey(token, route, reqPayload)
	if cached, ok := h.store.lookupPreparedCustodyPlan(cacheKey); ok && cached.walletID == strings.TrimSpace(evmWalletID) {
		authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "evm-sign", evmWalletID, cached.digest)
		if !stepOK {
			return nil, false
		}
		h.store.deletePreparedCustodyPlan(cacheKey)
		res, err := cached.exec(attachOwnerProofFromCtx(baseCtx, authCtx))
		if err != nil {
			onErr(w, err)
			return nil, false
		}
		return res, true
	}

	signReq, execFn, err := prepareFn(baseCtx)
	if err != nil {
		onErr(w, err)
		return nil, false
	}
	if execFn == nil {
		return nil, true
	}
	digest := custody.EVMSignTypedDataProofDigest(evmWalletID, signReq)
	plan := &preparedCustodyPlan{
		action:   "evm-sign",
		walletID: strings.TrimSpace(evmWalletID),
		digest:   digest,
		exec:     execFn,
	}
	h.store.storePreparedCustodyPlan(cacheKey, plan)

	authCtx, stepOK := h.requireStepUpCtxBound(w, r, token, "evm-sign", evmWalletID, digest)
	if !stepOK {
		return nil, false
	}
	h.store.deletePreparedCustodyPlan(cacheKey)
	res, err := plan.exec(attachOwnerProofFromCtx(baseCtx, authCtx))
	if err != nil {
		onErr(w, err)
		return nil, false
	}
	return res, true
}
