package core

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/tailnet"
)

func writeAuthCodeError(w http.ResponseWriter, status int, message, code string) {
	writeJSON(w, status, map[string]string{
		"error": message,
		"code":  code,
	})
}

func (h *HTTPHandler) ownerSessionToken(w http.ResponseWriter, r *http.Request) (string, bool) {
	token := h.session(r)
	if !h.ownerSession(r, token) {
		writeError(w, 401, "owner authentication required")
		return "", false
	}
	return token, true
}

func (h *HTTPHandler) revokeSessionAccess(hash string) {
	if h == nil || hash == "" {
		return
	}
	h.stepUpMu.Lock()
	for k := range h.swapReviews {
		if k.sessionHash == hash {
			delete(h.swapReviews, k)
		}
	}
	h.confirmations.Revoke(hash)
	h.stepUpMu.Unlock()
	h.closeSessionStreams(func(session string) bool { return session == hash })
}

// A password change keeps the caller connected, but invalidates even its
// existing confirmations. An empty keepHash disconnects every session.
func (h *HTTPHandler) revokeWorkspaceAccess(keepHash string) {
	if h == nil {
		return
	}
	h.stepUpMu.Lock()
	h.confirmations.Revoke("")
	clear(h.swapReviews)
	h.stepUpMu.Unlock()
	h.closeSessionStreams(func(session string) bool { return keepHash == "" || session != keepHash })
}

func (h *HTTPHandler) issueStepUpTokenBound(sessionToken, action, walletID, bindingDigest, signerProof string) (string, time.Time, error) {
	act, wid := custody.NormalizeOwnerScope(action, walletID)
	if sessionToken == "" || (wid == "*" && isWalletScopedStepUpAction(act)) {
		return "", time.Time{}, custody.ErrOwnerAuthRequired
	}
	return h.confirmations.Issue(h.store.now(), tokenHash(sessionToken), act, wid, bindingDigest, signerProof)
}

// requireStepUpCtx validates and atomically consumes a single-use, action-and-wallet-scoped
// step-up token, returning a context carrying the paired in-signer owner proof.
func (h *HTTPHandler) requireStepUpCtx(w http.ResponseWriter, r *http.Request, sessionToken, action, walletID string) (context.Context, bool) {
	return h.requireStepUpCtxBound(w, r, sessionToken, action, walletID, "")
}

func (h *HTTPHandler) ownerAuthConfigured(ctx context.Context) (bool, error) {
	if has, err := h.store.hasPassword(ctx); err != nil || has {
		return has, err
	}
	return h.signerAuthConfigured(ctx, false)
}

func (h *HTTPHandler) signerAuthConfigured(ctx context.Context, includePassword bool) (bool, error) {
	cs, err := h.store.custodyBackend()
	if err != nil {
		return false, err
	}
	if cs == nil {
		return false, errors.New("signer unavailable")
	}
	keys, err := cs.ListOwnerPasskeys(ctx)
	if err != nil || len(keys) > 0 || !includePassword {
		return len(keys) > 0, err
	}
	return cs.HasOwnerAuth(ctx)
}

const stepUpHeaderName = "X-Fased-Step-Up"

func (h *HTTPHandler) presentedStepUpDigest(r *http.Request, sessionToken, action, walletID string) string {
	presented := strings.TrimSpace(r.Header.Get(stepUpHeaderName))
	if presented == "" {
		return ""
	}
	act, wid := custody.NormalizeOwnerScope(action, walletID)
	return h.confirmations.Digest(h.store.now(), presented, tokenHash(sessionToken), act, wid)
}

func (h *HTTPHandler) requireStepUpIfOwnerAuthConfigured(w http.ResponseWriter, r *http.Request, sessionToken, action, walletID string) (context.Context, bool) {
	configured, err := h.ownerAuthConfigured(r.Context())
	if err != nil {
		writeError(w, 500, "auth state unavailable")
		return nil, false
	}
	if !configured {
		return r.Context(), true
	}
	return h.consumeStepUp(w, r, sessionToken, action, walletID, "", true)
}

// requireStepUpCtxBound validates and atomically consumes a single-use step-up token,
// verifying cryptographic digest binding (txDigest or nextPolicyHash) whenever present.
func (h *HTTPHandler) requireStepUpCtxBound(w http.ResponseWriter, r *http.Request, sessionToken, action, walletID, expectedBindingDigest string) (context.Context, bool) {
	return h.consumeStepUp(w, r, sessionToken, action, walletID, expectedBindingDigest, false)
}

func (h *HTTPHandler) consumeStepUp(w http.ResponseWriter, r *http.Request, sessionToken, action, walletID, expectedBindingDigest string, ownerChecked bool) (context.Context, bool) {
	if sessionToken == "" {
		writeError(w, 401, "owner authentication required")
		return nil, false
	}
	act, wid := custody.NormalizeOwnerScope(action, walletID)
	wantDigest := strings.ToLower(strings.TrimSpace(expectedBindingDigest))
	actLimit := 5
	switch act {
	case "policy":
		actLimit = 8
	case "create":
		actLimit = 10
	case "rpc", "hyperliquid-key", "hyperliquid-sign", "lighter-key", "lighter-sign":
		actLimit = 12
	}
	// Enforce global sensitive ceiling first using isolated authLimiter, and key per-action
	// (never on unvalidated URL walletIDs) so fake wallet paths cannot exhaust rate buckets.
	if !h.allowAuthRate(r, "wallets-sensitive-total", 40) || !h.allowAuthRate(r, "wallets-sensitive:"+act, actLimit) {
		writeError(w, 429, ErrRateLimited.Error())
		return nil, false
	}
	if !ownerChecked {
		configured, err := h.ownerAuthConfigured(r.Context())
		if err != nil {
			writeError(w, 500, "auth state unavailable")
			return nil, false
		}
		if !configured {
			writeAuthCodeError(w, 403, "Set an owner password or register a passkey before authorizing sensitive wallet actions", "owner_password_required")
			return nil, false
		}
	}
	presented := strings.TrimSpace(r.Header.Get(stepUpHeaderName))
	proof, valid := h.confirmations.Consume(h.store.now(), presented, tokenHash(sessionToken), act, wid, wantDigest, !isWalletScopedStepUpAction(act))
	if !valid {
		msg := "Owner confirmation required"
		if presented != "" {
			msg = "Step-up confirmation expired, already used, or invalid for this action; confirm again"
		}
		resp := map[string]string{"error": msg, "code": "step_up_required", "action": act, "walletId": wid}
		if wantDigest != "" {
			resp["bindingDigest"] = wantDigest
		}
		writeJSON(w, 403, resp)
		return nil, false
	}
	return custody.WithOwnerProof(r.Context(), proof), true
}

// attachOwnerProofFromCtx copies any verified signer owner proof from authCtx onto baseCtx
// without losing baseCtx's deadline or cancellation chain.
func attachOwnerProofFromCtx(baseCtx, authCtx context.Context) context.Context {
	return custody.WithOwnerProof(baseCtx, custody.OwnerProofFromContext(authCtx))
}

func (h *HTTPHandler) hasAnyOwnerAuth(ctx context.Context) bool {
	if h == nil || h.store == nil {
		return false
	}
	if has, err := h.store.hasPassword(ctx); has || err != nil {
		return true
	}
	has, err := h.signerAuthConfigured(ctx, true)
	return has || err != nil
}

// These password confirmations bind to a cancellation account or task ID in Core.
func hostTargetAction(act string) bool {
	return act == "polymarket-order" || act == "task-activate"
}

func isWalletScopedStepUpAction(act string) bool {
	return hostTargetAction(act) || custody.WalletScopedOwnerAction(act)
}

func (h *HTTPHandler) localSignerOwnerEnrollAllowed() bool {
	return h != nil && h.instanceLocation == "local" && h.publicHost == "" && !h.remoteIngress
}

// An interrupted enrollment can verify the original password but cannot rotate it.
func (h *HTTPHandler) enrollSignerOwnerAuth(ctx context.Context, cs custody.Backend, password string) error {
	if cs == nil {
		return custody.ErrProtectedKEKUnavailable
	}
	has, err := cs.HasOwnerAuth(ctx)
	if err != nil {
		return err
	}
	if has {
		_, _, err = cs.AuthorizeOwnerAction(ctx, password, "unlock", "owner-enrollment")
	} else {
		var owner custody.Backend
		if h.localSignerOwnerEnrollAllowed() {
			owner, err = h.store.signerBackend(true)
			if err != nil {
				return err
			}
		}
		if owner == nil {
			owner = cs
			h.store.custodyMu.Lock()
			path := h.store.custodyBootstrapTokenFile
			h.store.custodyMu.Unlock()
			if path != "" {
				raw, _ := ReadPrivateFile(path)
				token := strings.TrimSpace(string(raw))
				clear(raw)
				if len(token) >= 32 {
					ctx = custody.WithOwnerBootstrapToken(ctx, token)
				}
			}
		}
		err = owner.ConfigureOwnerAuth(ctx, password)
	}
	if err == nil {
		h.store.clearCustodyBootstrapToken()
	}
	return err
}

func (h *HTTPHandler) ownerPost(w http.ResponseWriter, r *http.Request, bucket string, limit int) (string, bool) {
	if !httpapi.RequireMethod(w, r, http.MethodPost) {
		return "", false
	}
	token, ok := h.ownerSessionToken(w, r)
	if !ok || !h.mutation(w, r) || !h.csrf(w, r, token) {
		return "", false
	}
	if allowed, wait := h.allowRateWait(r, bucket, limit); !allowed {
		h.writeRateLimitError(w, wait)
		return "", false
	}
	return token, true
}

func (h *HTTPHandler) ownerPasswordAPI(w http.ResponseWriter, r *http.Request) {
	token, ok := h.ownerPost(w, r, "auth-password", 5)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
		return
	}
	hasPW, err := h.store.hasPassword(r.Context())
	switch {
	case err != nil:
		writeError(w, 500, "auth state unavailable")
		return
	case hasPW:
		writeError(w, 409, "owner password is already configured")
		return
	}
	remote := h.instanceLocation == "remote"
	if err := auth.CheckPassword(req.Password, remote); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	cs, err := h.store.custodyBackend()
	if err != nil && remote {
		writeError(w, 500, "custody signer unavailable for owner password enrollment")
		return
	}
	if cs != nil {
		if err := h.enrollSignerOwnerAuth(r.Context(), cs, req.Password); err != nil {
			unenrolled, tooShort := errors.Is(err, custody.ErrOwnerAuthRequired), strings.Contains(err.Error(), "at least")
			switch {
			case !remote && (unenrolled || tooShort):
			// Local app passwords can precede owner socket enrollment.
			case unenrolled:
				writeAuthCodeError(w, 409, "Signer owner password is not enrolled yet. Check server bootstrap setup.", "signer_owner_auth_unenrolled")
				return
			case tooShort:
				writeError(w, 400, err.Error())
				return
			default:
				h.signerPasswordError(w, err, "failed to enroll signer owner authorization")
				return
			}
		}
	}
	if err := h.store.setLocalOwnerPasswordKeeping(r.Context(), req.Password, tokenHash(token)); err != nil {
		if errors.Is(err, ErrClaimed) {
			writeError(w, 409, "owner password is already configured")
			return
		}
		if remote {
			writeAuthCodeError(w, http.StatusServiceUnavailable, "Owner setup incomplete. Retry with the same password.", "owner_setup_incomplete")
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	h.revokeWorkspaceAccess(tokenHash(token))
	writeJSON(w, 200, map[string]any{"ok": true, "hasPassword": true})
}

func (h *HTTPHandler) signerPasswordError(w http.ResponseWriter, err error, fallback string) {
	switch {
	case errors.Is(err, custody.ErrOwnerUnavailable):
		writeError(w, 503, "custody signer unavailable")
	case errors.Is(err, custody.ErrRateLimited):
		h.writeRateLimitError(w, 60*time.Second)
	case errors.Is(err, custody.ErrWrongPassword):
		writeAuthCodeError(w, 403, "incorrect signer owner password", "wrong_password")
	default:
		writeError(w, 500, fallback)
	}
}

func (h *HTTPHandler) ownerPasswordChangeAPI(w http.ResponseWriter, r *http.Request) {
	token, ok := h.ownerPost(w, r, "auth-password-change", 5)
	if !ok {
		return
	}
	pwChangeBackoffKey := "pwchange:" + h.ratePeerKey(r)
	if r.Context().Value(privateIPCKey{}) != true {
		if okBackoff, wait := h.loginBackoff.AllowKeyWait(h.store.now(), pwChangeBackoffKey); !okBackoff {
			h.writeRateLimitError(w, wait)
			return
		}
	}
	hasPW, err := h.store.hasPassword(r.Context())
	switch {
	case err != nil:
		writeError(w, 500, "auth state unavailable")
		return
	case !hasPW:
		writeError(w, 409, "owner password is not configured yet")
		return
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
		return
	}
	select {
	case h.authSlots <- struct{}{}:
		defer func() { <-h.authSlots }()
	default:
		h.writeRateLimitError(w, 5*time.Second)
		return
	}
	revoked, err := h.store.ChangeOwnerPasswordKeeping(r.Context(), req.CurrentPassword, req.NewPassword, tokenHash(token), h.instanceLocation == "remote")
	if err != nil {
		switch {
		case errors.Is(err, ErrUnauthorized):
			h.loginBackoff.RecordFailureKey(h.store.now(), pwChangeBackoffKey)
			h.store.RecordSecurityAudit(r.Context(), "auth.password_change.failed", h.ratePeerKey(r), r.URL.Path, "denied", "")
			writeAuthCodeError(w, 403, "incorrect current owner password", "wrong_password")
		case errors.Is(err, auth.ErrLocalPassword), errors.Is(err, auth.ErrRemotePassword):
			writeError(w, 400, err.Error())
		default:
			h.signerPasswordError(w, err, "failed to change owner password")
		}
		return
	}
	h.loginBackoff.ResetKey(pwChangeBackoffKey)
	h.revokeWorkspaceAccess(tokenHash(token))
	h.store.RecordSecurityAudit(r.Context(), "auth.password.changed", h.ratePeerKey(r), r.URL.Path, "ok", "")
	writeJSON(w, 200, map[string]any{"ok": true, "revokedOtherSessions": revoked})
}

func (h *HTTPHandler) activeSessionsAPI(w http.ResponseWriter, r *http.Request, token string) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/auth/sessions"), "/")
	switch {
	case rel == "":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		list, err := h.store.ListActiveSessions(r.Context(), token)
		if err != nil {
			writeError(w, 500, "sessions unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"sessions": list, "count": len(list)})
	case rel == "revoke-all":
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		var req struct {
			KeepCurrent bool `json:"keepCurrent"`
		}
		if r.ContentLength != 0 && !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
			return
		}
		keepHash := ""
		if req.KeepCurrent {
			keepHash = tokenHash(token)
		}
		revoked, err := h.store.RevokeAllSessions(r.Context(), keepHash)
		if err != nil {
			writeError(w, 500, "failed to revoke sessions")
			return
		}
		h.revokeWorkspaceAccess(keepHash)
		if !req.KeepCurrent {
			h.setCookie(w, r, "", -1)
		}
		h.store.RecordSecurityAudit(r.Context(), "auth.sessions.revoked_all", h.ratePeerKey(r), r.URL.Path, "ok", "")
		writeJSON(w, 200, map[string]any{"revoked": revoked, "keepCurrent": req.KeepCurrent})
	case !strings.Contains(rel, "/"):
		if !httpapi.RequireMethod(w, r, http.MethodDelete) || !h.v2Mutation(w, r, token, false) {
			return
		}
		deleted, fullHash, err := h.store.RevokeSessionByID(r.Context(), rel)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "session not found")
			return
		}
		h.revokeSessionAccess(fullHash)
		if fullHash == tokenHash(token) {
			h.setCookie(w, r, "", -1)
		}
		h.store.RecordSecurityAudit(r.Context(), "auth.session.revoked", h.ratePeerKey(r), rel, "ok", "")
		writeJSON(w, 200, map[string]any{"revoked": true, "id": rel})
	default:
		writeError(w, 404, "unknown session route")
	}
}

func (h *HTTPHandler) passkeyLoginAPI(w http.ResponseWriter, r *http.Request) {
	if !httpapi.RequireMethod(w, r, http.MethodPost) {
		return
	}
	if h.instanceLocation == "local" && r.Context().Value(remoteIdentityKey{}) == nil && !h.checkLoopbackPeerUID(r, false) {
		writeError(w, 403, "Local OS owner access required")
		return
	}
	if !h.mutation(w, r) {
		return
	}
	if okRate, wait := h.allowRateWait(r, "auth-login", 10); !okRate {
		h.store.RecordSecurityAudit(r.Context(), "auth.passkey_login.rate_limited", h.ratePeerKey(r), r.URL.Path, "denied", "")
		h.writeRateLimitError(w, wait)
		return
	}
	passkeyBackoffKey := "passkey:" + h.ratePeerKey(r)
	if r.Context().Value(privateIPCKey{}) != true {
		if okBackoff, wait := h.loginBackoff.AllowKeyWait(h.store.now(), passkeyBackoffKey); !okBackoff {
			h.store.RecordSecurityAudit(r.Context(), "auth.passkey_login.backoff", h.ratePeerKey(r), r.URL.Path, "denied", "")
			h.writeRateLimitError(w, wait)
			return
		}
	}
	claimed, err := h.store.Claimed(r.Context())
	if err != nil || !claimed {
		writeError(w, 403, "workspace must be claimed before passkey sign-in")
		return
	}
	h.passkeyAssertion(w, r, "", passkeyBackoffKey)
}

func (h *HTTPHandler) stepUpAPI(w http.ResponseWriter, r *http.Request) {
	passkey := r.URL.Path != "/api/v1/auth/step-up"
	bucket, limit := "auth-step-up", 10
	if passkey {
		bucket, limit = "auth-step-up-passkey", 12
	}
	token, ok := h.ownerPost(w, r, bucket, limit)
	if !ok {
		return
	}
	if passkey {
		h.passkeyAssertion(w, r, token, "")
		return
	}
	hasPW, err := h.store.hasPassword(r.Context())
	switch {
	case err != nil:
		writeError(w, 500, "auth state unavailable")
		return
	case !hasPW:
		writeAuthCodeError(w, 403, "Set an owner password before authorizing sensitive wallet actions", "owner_password_required")
		return
	}
	var req struct {
		Password      string `json:"password"`
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
		return
	}
	act, wid := custody.NormalizeOwnerScope(req.Action, req.WalletID)
	if act == "" {
		writeError(w, 400, "step-up action scope required")
		return
	}
	if isWalletScopedStepUpAction(act) && wid == "*" {
		writeError(w, 400, "explicit walletId required for "+act+" step-up")
		return
	}
	cleanBinding := strings.ToLower(strings.TrimSpace(req.BindingDigest))
	select {
	case h.authSlots <- struct{}{}:
		defer func() { <-h.authSlots }()
	default:
		writeError(w, 429, "authentication is busy; retry shortly")
		return
	}
	if err := h.store.VerifyOwnerPassword(r.Context(), req.Password); err != nil {
		h.loginBackoff.RecordFailureKey(h.store.now(), "stepup:"+h.ratePeerKey(r))
		h.store.RecordSecurityAudit(r.Context(), "auth.step_up.failed", h.ratePeerKey(r), act, "denied", "")
		writeAuthCodeError(w, 403, "incorrect owner password", "wrong_password")
		return
	}
	var signerProof string
	if !hostTargetAction(act) {
		cs, _ := h.store.custodyBackend()
		if cs != nil {
			signerProof, err = custody.PasswordProof(r.Context(), cs, req.Password, act, wid, cleanBinding, func() error {
				return h.enrollSignerOwnerAuth(r.Context(), cs, req.Password)
			})
		} else if custody.RequiresOwnerProof(act) {
			err = custody.ErrOwnerUnavailable
		}
		if err != nil {
			switch {
			case errors.Is(err, custody.ErrOwnerUnenrolled):
				msg := "Custody signer owner authorization is enforced but not enrolled yet. Configure signer owner auth (or restart local fased-signer with --owner-socket)."
				if strings.Contains(err.Error(), "at least") {
					msg = "Custody signer rejected owner password length. Use at least 8 characters or restart local fased-signer with --min-owner-password 6."
				}
				writeAuthCodeError(w, 409, msg, "signer_owner_auth_unenrolled")
			case errors.Is(err, custody.ErrOwnerAuthRequired):
				writeAuthCodeError(w, 403, err.Error(), "step_up_required")
			default:
				h.signerPasswordError(w, err, "failed to obtain signer owner authorization")
			}
			return
		}
	}
	h.writeConfirmation(w, token, act, wid, cleanBinding, signerProof, "")
}

func (h *HTTPHandler) writeConfirmation(w http.ResponseWriter, token, act, wid, digest, proof, method string) {
	step, exp, err := h.issueStepUpTokenBound(token, act, wid, digest, proof)
	if err != nil {
		writeError(w, 500, "failed to issue step-up confirmation")
		return
	}
	out := map[string]any{"stepUpToken": step, "action": act, "walletId": wid, "bindingDigest": digest, "expiresAt": exp.UTC().Unix()}
	if method != "" {
		out["method"] = method
	}
	writeJSON(w, 200, out)
}

// The signer owns passkey credentials and verifies attestations.
func (h *HTTPHandler) passkeysAPI(w http.ResponseWriter, r *http.Request) {
	token, ok := h.ownerSessionToken(w, r)
	if !ok {
		return
	}
	cs, err := h.store.custodyBackend()
	if err != nil || cs == nil {
		writeError(w, 503, "custody signer unavailable")
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/auth/passkeys"), "/")
	switch {
	case rel == "":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		list, err := cs.ListOwnerPasskeys(r.Context())
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"passkeys": list, "count": len(list)})

	case rel == "register/begin" || rel == "register/finish":
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		if !h.allowAuthRate(r, "auth-passkey-reg", 8) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		ctx := r.Context()
		begin := rel == "register/begin"
		var label struct {
			Label string `json:"label"`
		}
		var req custody.PasskeyRegisterFinishRequest
		body, limit := any(&req), int64(64*1024)
		if begin {
			body, limit = &label, 4*1024
		}
		if !httpapi.DecodeStrictJSON(w, r, limit, body) {
			return
		}
		rp, origin, err := httpapi.WebAuthnOrigin(r, h.origins)
		if err != nil {
			writeError(w, 403, err.Error())
			return
		}
		has, err := h.store.hasPassword(ctx)
		if err != nil {
			writeError(w, 500, "auth state unavailable")
			return
		}
		keys, err := cs.ListOwnerPasskeys(ctx)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if !begin && !h.confirmations.FinishPasskey(h.store.now(), auth.Registration, req.Challenge, tokenHash(token)) {
			writeError(w, 403, "passkey registration expired or session changed")
			return
		}
		if (has || len(keys) > 0) && (begin || strings.TrimSpace(r.Header.Get(stepUpHeaderName)) != "") {
			ctx, ok = h.requireStepUpCtx(w, r, token, "passkey-register", "*")
			if !ok {
				return
			}
		}
		if begin {
			opts, err := cs.BeginPasskeyRegistration(ctx, rp, origin, label.Label)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			h.confirmations.BeginPasskey(h.store.now(), auth.Registration, opts.Challenge, tokenHash(token))
			writeJSON(w, 200, opts)
			return
		}
		pk, err := cs.FinishPasskeyRegistration(ctx, req)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"passkey": pk})

	case !strings.Contains(rel, "/"):
		if !httpapi.RequireMethod(w, r, http.MethodDelete) || !h.v2Mutation(w, r, token, false) {
			return
		}
		authCtx, stepOK := h.requireStepUpCtx(w, r, token, "passkey-delete", "*")
		if !stepOK {
			return
		}
		credID, err := url.PathUnescape(rel)
		if err != nil {
			writeError(w, 400, "invalid credential id")
			return
		}
		deleted, err := cs.DeleteOwnerPasskey(authCtx, credID)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if !deleted {
			writeError(w, 404, "passkey not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "credentialId": credID})

	default:
		writeError(w, 404, "unknown passkey operation")
	}
}

// Admission and rate limits are distinct for sign-in and owner confirmation.
// Only the signer verifies the assertion and supplies the authorized scope.
func (h *HTTPHandler) passkeyAssertion(w http.ResponseWriter, r *http.Request, token, backoff string) {
	ctx := r.Context()
	login := token == ""
	cs, err := h.store.custodyBackend()
	if err != nil || cs == nil {
		writeError(w, 503, "custody signer unavailable")
		return
	}
	rp, origin, err := httpapi.WebAuthnOrigin(r, h.origins)
	if err != nil {
		writeError(w, 403, err.Error())
		return
	}
	if strings.HasSuffix(r.URL.Path, "/begin") {
		var in struct {
			Action        string `json:"action"`
			WalletID      string `json:"walletId"`
			BindingDigest string `json:"bindingDigest"`
		}
		if login {
			in.Action, in.WalletID = "auth-login", "*"
		} else {
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				return
			}
			if act, _ := custody.NormalizeOwnerScope(in.Action, in.WalletID); act == "auth-login" {
				writeError(w, 400, "use passkey login")
				return
			}
		}
		opts, err := cs.BeginPasskeyAssertion(ctx, rp, origin, in.Action, in.WalletID, in.BindingDigest)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if !login {
			h.confirmations.BeginPasskey(h.store.now(), auth.Assertion, opts.Challenge, tokenHash(token))
		}
		writeJSON(w, 200, opts)
		return
	}
	var in struct {
		custody.PasskeyAssertFinishRequest
		Action   string `json:"action"`
		WalletID string `json:"walletId"`
	}
	var body any = &in
	if login {
		body = &in.PasskeyAssertFinishRequest
	}
	if !httpapi.DecodeStrictJSON(w, r, 32*1024, body) {
		return
	}
	if !login && !h.confirmations.FinishPasskey(h.store.now(), auth.Assertion, in.Challenge, tokenHash(token)) {
		writeError(w, 403, "passkey confirmation expired or session changed")
		return
	}
	proof, _, act, wid, digest, err := cs.FinishPasskeyAssertion(ctx, in.PasskeyAssertFinishRequest)
	if err != nil {
		if login {
			h.loginBackoff.RecordFailureKey(h.store.now(), backoff)
			h.store.RecordSecurityAudit(ctx, "auth.passkey_login.failed", h.ratePeerKey(r), r.URL.Path, "denied", "")
		}
		writeCustodyError(w, err)
		return
	}
	if !login {
		want, target := custody.NormalizeOwnerScope(in.Action, in.WalletID)
		if act == "auth-login" || (in.Action != "" && act != want) || (in.WalletID != "" && wid != target) {
			writeError(w, 403, "passkey assertion scope mismatch")
			return
		}
		h.writeConfirmation(w, token, act, wid, digest, proof, "passkey")
		return
	}
	if act != "auth-login" || wid != "*" {
		h.loginBackoff.RecordFailureKey(h.store.now(), backoff)
		writeError(w, 403, "passkey assertion scope mismatch")
		return
	}
	session, err := h.store.NewSession(ctx)
	if err != nil {
		writeError(w, 500, "failed to create owner session")
		return
	}
	h.loginBackoff.ResetKey(backoff)
	h.store.RecordSecurityAudit(ctx, "auth.passkey_login.succeeded", h.ratePeerKey(r), r.URL.Path, "ok", "")
	if id, ok := ctx.Value(remoteIdentityKey{}).(tailnet.Identity); ok && id.NodeID != "" {
		h.store.setRemoteSignedOut(id.NodeID, false)
	}
	h.writeSessionResponse(w, r, session)
}
