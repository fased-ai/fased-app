package core

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/tailnet"
)

const (
	stepUpTTL     = 90 * time.Second
	passkeyRegTTL = 125 * time.Second
)

type passkeyRegEntry struct {
	sessionHash string
	expiresAt   time.Time
}

type stepUpEntry struct {
	sessionHash   string
	action        string
	walletID      string
	bindingDigest string
	signerProof   string
	expiresAt     time.Time
}

func normalizeStepUpScope(action, walletID string) (string, string) {
	act := strings.ToLower(strings.TrimSpace(action))
	wid := strings.TrimPrefix(strings.TrimSpace(walletID), "@wallet:")
	if wid == "" {
		wid = "*"
	}
	return act, wid
}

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

func (h *HTTPHandler) pruneStepUpLocked(now time.Time) {
	for k, v := range h.stepUpTokens {
		if !now.Before(v.expiresAt) {
			delete(h.stepUpTokens, k)
		}
	}
}

func (h *HTTPHandler) clearStepUpForSession(sessionToken string) {
	if h == nil || sessionToken == "" {
		return
	}
	h.clearStepUpForSessionHash(tokenHash(sessionToken))
}

func (h *HTTPHandler) clearStepUpForSessionHash(sessHash string) {
	if h == nil || sessHash == "" {
		return
	}
	h.stepUpMu.Lock()
	defer h.stepUpMu.Unlock()
	for k := range h.swapReviews {
		if k.sessionHash == sessHash {
			delete(h.swapReviews, k)
		}
	}
	for k, v := range h.stepUpTokens {
		if v.sessionHash == sessHash {
			delete(h.stepUpTokens, k)
		}
	}
}

func (h *HTTPHandler) clearAllStepUp() {
	if h == nil {
		return
	}
	h.stepUpMu.Lock()
	clear(h.stepUpTokens)
	clear(h.swapReviews)
	h.stepUpMu.Unlock()
}

func (h *HTTPHandler) issueStepUpToken(sessionToken, action, walletID, signerProof string) (string, time.Time, error) {
	return h.issueStepUpTokenBound(sessionToken, action, walletID, "", signerProof)
}

func (h *HTTPHandler) issueStepUpTokenBound(sessionToken, action, walletID, bindingDigest, signerProof string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw)
	clear(raw)
	now := time.Now()
	if h.store != nil && h.store.now != nil {
		now = h.store.now()
	}
	exp := now.Add(stepUpTTL)
	act, wid := normalizeStepUpScope(action, walletID)
	h.stepUpMu.Lock()
	if h.stepUpTokens == nil {
		h.stepUpTokens = make(map[string]stepUpEntry)
	}
	h.pruneStepUpLocked(now)
	h.stepUpTokens[tokenHash(tok)] = stepUpEntry{
		sessionHash:   tokenHash(sessionToken),
		action:        act,
		walletID:      wid,
		bindingDigest: strings.ToLower(strings.TrimSpace(bindingDigest)),
		signerProof:   strings.TrimSpace(signerProof),
		expiresAt:     exp,
	}
	h.stepUpMu.Unlock()
	return tok, exp, nil
}

// requireStepUpCtx validates and atomically consumes a single-use, action-and-wallet-scoped
// step-up token, returning a context carrying the paired in-signer owner proof.
func (h *HTTPHandler) requireStepUpCtx(w http.ResponseWriter, r *http.Request, sessionToken, action, walletID string) (context.Context, bool) {
	return h.requireStepUpCtxBound(w, r, sessionToken, action, walletID, "")
}

func (h *HTTPHandler) ownerAuthConfigured(ctx context.Context) (bool, error) {
	hasPW, err := h.store.hasPassword(ctx)
	if err != nil {
		return false, err
	}
	if hasPW {
		return true, nil
	}
	if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
		if pks, pErr := cs.ListOwnerPasskeys(ctx); pErr == nil && len(pks) > 0 {
			return true, nil
		}
	}
	return false, nil
}

const stepUpHeaderName = "X-Fased-Step-Up"

func (h *HTTPHandler) presentedStepUpDigest(r *http.Request, sessionToken, action, walletID string) string {
	presented := strings.TrimSpace(r.Header.Get(stepUpHeaderName))
	if presented == "" {
		return ""
	}
	now := time.Now()
	if h.store != nil && h.store.now != nil {
		now = h.store.now()
	}
	act, wid := normalizeStepUpScope(action, walletID)
	sessHash := tokenHash(sessionToken)
	h.stepUpMu.Lock()
	defer h.stepUpMu.Unlock()
	entry, ok := h.stepUpTokens[tokenHash(presented)]
	if !ok || !now.Before(entry.expiresAt) || subtle.ConstantTimeCompare([]byte(entry.sessionHash), []byte(sessHash)) != 1 {
		return ""
	}
	if entry.action != act || entry.walletID != wid {
		return ""
	}
	return entry.bindingDigest
}

// requireStepUpIfOwnerAuthConfigured enforces owner step-up whenever an owner password
// or passkey is configured (or always when forceRequire is true).
func (h *HTTPHandler) requireStepUpIfOwnerAuthConfigured(w http.ResponseWriter, r *http.Request, sessionToken, action, walletID string, forceRequire bool) (context.Context, bool) {
	if forceRequire {
		return h.requireStepUpCtx(w, r, sessionToken, action, walletID)
	}
	configured, err := h.ownerAuthConfigured(r.Context())
	if err != nil {
		writeError(w, 500, "auth state unavailable")
		return nil, false
	}
	if !configured {
		return r.Context(), true
	}
	return h.requireStepUpCtx(w, r, sessionToken, action, walletID)
}

// requireStepUpCtxBound validates and atomically consumes a single-use step-up token,
// verifying cryptographic digest binding (txDigest or nextPolicyHash) whenever present.
func (h *HTTPHandler) requireStepUpCtxBound(w http.ResponseWriter, r *http.Request, sessionToken, action, walletID, expectedBindingDigest string) (context.Context, bool) {
	if sessionToken == "" {
		writeError(w, 401, "owner authentication required")
		return nil, false
	}
	act, wid := normalizeStepUpScope(action, walletID)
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
	hasPW, err := h.store.hasPassword(r.Context())
	if err != nil {
		writeError(w, 500, "auth state unavailable")
		return nil, false
	}
	hasPasskey := false
	if !hasPW {
		if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
			if pks, pErr := cs.ListOwnerPasskeys(r.Context()); pErr == nil && len(pks) > 0 {
				hasPasskey = true
			}
		}
	}
	if !hasPW && !hasPasskey {
		writeAuthCodeError(w, 403, "Set an owner password or register a passkey before authorizing sensitive wallet actions", "owner_password_required")
		return nil, false
	}
	presented := strings.TrimSpace(r.Header.Get(stepUpHeaderName))
	if presented == "" {
		resp := map[string]string{
			"error":    "Owner confirmation required",
			"code":     "step_up_required",
			"action":   act,
			"walletId": wid,
		}
		if wantDigest != "" {
			resp["bindingDigest"] = wantDigest
		}
		writeJSON(w, 403, resp)
		return nil, false
	}
	now := time.Now()
	if h.store != nil && h.store.now != nil {
		now = h.store.now()
	}
	key := tokenHash(presented)
	sessHash := tokenHash(sessionToken)
	h.stepUpMu.Lock()
	h.pruneStepUpLocked(now)
	entry, ok := h.stepUpTokens[key]
	digestOK := true
	if wantDigest != "" {
		digestOK = entry.bindingDigest != "" && subtle.ConstantTimeCompare([]byte(entry.bindingDigest), []byte(wantDigest)) == 1
	} else if entry.bindingDigest != "" {
		digestOK = false
	}
	walletScoped := isWalletScopedStepUpAction(act)
	walletOK := entry.walletID == wid || (!walletScoped && entry.walletID == "*")
	valid := ok && subtle.ConstantTimeCompare([]byte(entry.sessionHash), []byte(sessHash)) == 1 && now.Before(entry.expiresAt) &&
		entry.action == act && walletOK && digestOK
	if valid {
		// Single-use: consume immediately upon matching scope.
		delete(h.stepUpTokens, key)
	}
	h.stepUpMu.Unlock()
	if !valid {
		resp := map[string]string{
			"error":    "Step-up confirmation expired, already used, or invalid for this action; confirm again",
			"code":     "step_up_required",
			"action":   act,
			"walletId": wid,
		}
		if wantDigest != "" {
			resp["bindingDigest"] = wantDigest
		}
		writeJSON(w, 403, resp)
		return nil, false
	}
	ctx := r.Context()
	if entry.signerProof != "" {
		ctx = custody.WithOwnerProof(ctx, entry.signerProof)
	}
	return ctx, true
}

// attachOwnerProofFromCtx copies any verified signer owner proof from authCtx onto baseCtx
// without losing baseCtx's deadline or cancellation chain.
func attachOwnerProofFromCtx(baseCtx, authCtx context.Context) context.Context {
	if authCtx == nil {
		return baseCtx
	}
	if proof := custody.OwnerProofFromContext(authCtx); proof != "" {
		return custody.WithOwnerProof(baseCtx, proof)
	}
	return baseCtx
}

func (h *HTTPHandler) hasAnyOwnerAuth(ctx context.Context) bool {
	if h == nil || h.store == nil {
		return false
	}
	if hasPW, _ := h.store.hasPassword(ctx); hasPW {
		return true
	}
	if cs, err := h.store.custodyBackend(); err == nil && cs != nil {
		if pks, pErr := cs.ListOwnerPasskeys(ctx); pErr == nil && len(pks) > 0 {
			return true
		}
		if hasSign, sErr := cs.HasOwnerAuth(ctx); sErr == nil && hasSign {
			return true
		}
	}
	return false
}

func isWalletScopedStepUpAction(act string) bool {
	switch act {
	case "execute", "policy", "unfreeze", "connections", "rpc", "backup", "delete", "bot", "export-raw-key", "trigger-order", "mining-claim-all", "hyperliquid-key", "hyperliquid-sign", "lighter-key", "lighter-sign", "evm-send", "evm-sign", "polymarket-order", "polymarket-approve", "polymarket-redeem":
		return true
	default:
		return false
	}
}

func signerActionRequiresOwnerProof(act string) bool {
	switch act {
	case "execute", "execute-batch", "panic-evacuate", "unfreeze-cluster", "wallet-create", "trigger-order", "mining-claim-all", "export-raw-key", "policy", "unfreeze", "connections", "rpc", "backup", "delete", "restore", "passkey-register", "passkey-delete", "vault-unlock", "vault-policy", "hyperliquid-key", "hyperliquid-sign", "lighter-key", "lighter-sign", "evm-send", "evm-sign", "default-rpc", "polymarket-approve", "polymarket-redeem", "custody-mainnet-toggle", "system-backup", "system-restore":
		return true
	default:
		return false
	}
}

func (h *HTTPHandler) localSignerOwnerEnrollAllowed() bool {
	return h != nil && h.instanceLocation == "local" && h.publicHost == "" && !h.remoteIngress
}

// enrollSignerOwnerAuth mirrors a verified owner password into fased-signer when no
// independent signer owner credential is enrolled yet. On Local workstations with
// --custody-owner-socket configured, enrollment uses that 0600 owner socket; otherwise
// it falls back to the primary custody backend (which fail-closes on remote app.sock).
func (h *HTTPHandler) enrollSignerOwnerAuth(ctx context.Context, cs custody.Backend, password string) error {
	if cs == nil {
		return nil
	}
	has, err := cs.HasOwnerAuth(ctx)
	if err != nil {
		return err
	}
	if has {
		h.store.clearCustodyBootstrapToken()
		return nil
	}
	if h.localSignerOwnerEnrollAllowed() {
		if ownerClient, oErr := h.store.custodyOwnerBackend(); oErr == nil && ownerClient != nil {
			if err := ownerClient.ConfigureOwnerAuth(ctx, password); err != nil {
				return err
			}
			h.store.clearCustodyBootstrapToken()
			return nil
		}
	}
	enrollCtx := ctx
	if tok := h.store.custodyBootstrapToken(); tok != "" {
		enrollCtx = custody.WithOwnerBootstrapToken(ctx, tok)
	}
	if err := cs.ConfigureOwnerAuth(enrollCtx, password); err != nil {
		return err
	}
	h.store.clearCustodyBootstrapToken()
	return nil
}

func (h *HTTPHandler) ownerPasswordAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	token, ok := h.ownerSessionToken(w, r)
	if !ok {
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	if !h.allowRate(r, "auth-password", 5) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
		return
	}
	hasPW, err := h.store.hasPassword(r.Context())
	if err != nil {
		writeError(w, 500, "auth state unavailable")
		return
	}
	if hasPW {
		writeError(w, 409, "owner password is already configured")
		return
	}
	if h.instanceLocation == "remote" {
		if !validPassword(req.Password) {
			writeError(w, 400, "use a password of at least 8 characters and at most 1024 bytes")
			return
		}
	} else if !validLocalPassword(req.Password) {
		writeError(w, 400, "use a password of at least 6 characters and at most 1024 bytes")
		return
	}
	// Mirror independent Argon2id owner verifier into fased-signer before committing Core password.
	if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
		if cfgErr := h.enrollSignerOwnerAuth(r.Context(), cs, req.Password); cfgErr != nil {
			if h.instanceLocation == "remote" {
				if errors.Is(cfgErr, custody.ErrOwnerAuthRequired) {
					writeAuthCodeError(w, 409, "Signer owner password is not enrolled yet; check server bootstrap setup.", "signer_owner_auth_unenrolled")
					return
				}
				if strings.Contains(cfgErr.Error(), "at least") {
					writeError(w, 400, cfgErr.Error())
					return
				}
				writeError(w, 500, "failed to enroll signer owner authorization")
				return
			}
			if !errors.Is(cfgErr, custody.ErrOwnerAuthRequired) && !strings.Contains(cfgErr.Error(), "at least") {
				writeError(w, 500, "failed to enroll signer owner authorization")
				return
			}
		}
	} else if cErr != nil && h.instanceLocation == "remote" {
		writeError(w, 500, "custody signer unavailable for owner password enrollment")
		return
	}
	if err := h.store.setLocalOwnerPasswordKeeping(r.Context(), req.Password, tokenHash(token)); err != nil {
		if errors.Is(err, ErrClaimed) {
			writeError(w, 409, "owner password is already configured")
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	h.clearStepUpForSession(token)
	h.closeStreamsExceptSessionHash(tokenHash(token))
	writeJSON(w, 200, map[string]any{"ok": true, "hasPassword": true})
}

func (h *HTTPHandler) ownerPasswordChangeAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	token, ok := h.ownerSessionToken(w, r)
	if !ok {
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	if okRate, wait := h.allowRateWait(r, "auth-password-change", 5); !okRate {
		h.writeRateLimitError(w, wait)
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
	if err != nil {
		writeError(w, 500, "auth state unavailable")
		return
	}
	if !hasPW {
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
	if h.instanceLocation == "remote" {
		if !validPassword(req.NewPassword) {
			writeError(w, 400, "use a password of at least 8 characters and at most 1024 bytes")
			return
		}
	} else if !validLocalPassword(req.NewPassword) {
		writeError(w, 400, "use a password of at least 6 characters and at most 1024 bytes")
		return
	}
	select {
	case h.authSlots <- struct{}{}:
		defer func() { <-h.authSlots }()
	default:
		h.writeRateLimitError(w, 5*time.Second)
		return
	}
	if err := h.store.VerifyOwnerPassword(r.Context(), req.CurrentPassword); err != nil {
		h.loginBackoff.RecordFailureKey(h.store.now(), pwChangeBackoffKey)
		h.store.RecordSecurityAudit(r.Context(), "auth.password_change.failed", h.ratePeerKey(r), r.URL.Path, "denied", "")
		writeAuthCodeError(w, 403, "incorrect current owner password", "wrong_password")
		return
	}
	// Atomically rotate fased-signer's Argon2id verifier FIRST so Core and Signer never desync.
	if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
		hasSignerAuth, hErr := cs.HasOwnerAuth(r.Context())
		if hErr != nil {
			writeError(w, 503, "custody signer unavailable for password change")
			return
		}
		if hasSignerAuth {
			if rErr := cs.RotateOwnerPassword(r.Context(), req.CurrentPassword, req.NewPassword); rErr != nil {
				switch {
				case errors.Is(rErr, custody.ErrRateLimited):
					h.writeRateLimitError(w, 60*time.Second)
				case errors.Is(rErr, custody.ErrWrongPassword):
					writeAuthCodeError(w, 403, "incorrect signer owner password", "wrong_password")
				default:
					writeError(w, 500, "failed to rotate signer owner password")
				}
				return
			}
		}
	} else if cErr != nil && h.instanceLocation == "remote" {
		writeError(w, 503, "custody signer unavailable for password change")
		return
	}
	revoked, err := h.store.ChangeOwnerPasswordKeeping(r.Context(), req.CurrentPassword, req.NewPassword, tokenHash(token), h.instanceLocation == "remote")
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	h.loginBackoff.ResetKey(pwChangeBackoffKey)
	h.clearStepUpForSession(token)
	h.closeStreamsExceptSessionHash(tokenHash(token))
	h.store.RecordSecurityAudit(r.Context(), "auth.password.changed", h.ratePeerKey(r), r.URL.Path, "ok", "")
	writeJSON(w, 200, map[string]any{
		"ok":                   true,
		"revokedOtherSessions": revoked,
	})
}

func (h *HTTPHandler) recordPasskeyRegChallenge(challenge, sessionHash string) {
	clean := strings.TrimSpace(challenge)
	if clean == "" || sessionHash == "" {
		return
	}
	now := h.store.now()
	h.passkeyRegMu.Lock()
	defer h.passkeyRegMu.Unlock()
	if h.passkeyRegChallenges == nil {
		h.passkeyRegChallenges = make(map[string]passkeyRegEntry)
	}
	for k, v := range h.passkeyRegChallenges {
		if !now.Before(v.expiresAt) {
			delete(h.passkeyRegChallenges, k)
		}
	}
	h.passkeyRegChallenges[clean] = passkeyRegEntry{
		sessionHash: sessionHash,
		expiresAt:   now.Add(passkeyRegTTL),
	}
}

func (h *HTTPHandler) consumePasskeyRegChallenge(challenge, sessionHash string) bool {
	clean := strings.TrimSpace(challenge)
	if clean == "" || sessionHash == "" {
		return false
	}
	now := h.store.now()
	h.passkeyRegMu.Lock()
	defer h.passkeyRegMu.Unlock()
	entry, ok := h.passkeyRegChallenges[clean]
	if ok {
		delete(h.passkeyRegChallenges, clean)
	}
	return ok && entry.sessionHash == sessionHash && now.Before(entry.expiresAt)
}

func (h *HTTPHandler) activeSessionsAPI(w http.ResponseWriter, r *http.Request, token string) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/auth/sessions"), "/")
	switch {
	case rel == "":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		list, err := h.store.ListActiveSessions(r.Context(), token)
		if err != nil {
			writeError(w, 500, "sessions unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"sessions": list, "count": len(list)})
	case rel == "revoke-all":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		var req struct {
			KeepCurrent bool `json:"keepCurrent"`
		}
		if r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
				return
			}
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
		if req.KeepCurrent {
			h.closeStreamsExceptSessionHash(keepHash)
		} else {
			h.clearStepUpForSession(token)
			h.closeStreamsExceptSessionHash("")
			h.setCookie(w, r, "", -1)
		}
		h.store.RecordSecurityAudit(r.Context(), "auth.sessions.revoked_all", h.ratePeerKey(r), r.URL.Path, "ok", "")
		writeJSON(w, 200, map[string]any{"revoked": revoked, "keepCurrent": req.KeepCurrent})
	case !strings.Contains(rel, "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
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
		h.closeStreamsForSessionHash(fullHash)
		if fullHash == tokenHash(token) {
			h.clearStepUpForSession(token)
			h.setCookie(w, r, "", -1)
		}
		h.store.RecordSecurityAudit(r.Context(), "auth.session.revoked", h.ratePeerKey(r), rel, "ok", "")
		writeJSON(w, 200, map[string]any{"revoked": true, "id": rel})
	default:
		writeError(w, 404, "unknown session route")
	}
}

func (h *HTTPHandler) passkeyLoginAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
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
	cs, err := h.store.custodyBackend()
	if err != nil || cs == nil {
		writeError(w, 503, "custody signer unavailable")
		return
	}
	switch r.URL.Path {
	case "/api/v1/auth/passkey/login/begin":
		rpID, origin, err := h.webAuthnRPIDAndOrigin(r)
		if err != nil {
			writeError(w, 403, err.Error())
			return
		}
		opts, err := cs.BeginPasskeyAssertion(r.Context(), rpID, origin, "auth-login", "*", "")
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, opts)
	case "/api/v1/auth/passkey/login/finish":
		var req custody.PasskeyAssertFinishRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		_, _, signerAct, signerWID, _, err := cs.FinishPasskeyAssertion(r.Context(), req)
		if err != nil {
			h.loginBackoff.RecordFailureKey(h.store.now(), passkeyBackoffKey)
			h.store.RecordSecurityAudit(r.Context(), "auth.passkey_login.failed", h.ratePeerKey(r), r.URL.Path, "denied", "")
			writeCustodyError(w, err)
			return
		}
		if signerAct != "auth-login" || signerWID != "*" {
			h.loginBackoff.RecordFailureKey(h.store.now(), passkeyBackoffKey)
			writeError(w, 403, "passkey assertion scope mismatch")
			return
		}
		token, err := h.store.NewSession(r.Context())
		if err != nil {
			writeError(w, 500, "failed to create owner session")
			return
		}
		h.loginBackoff.ResetKey(passkeyBackoffKey)
		h.store.RecordSecurityAudit(r.Context(), "auth.passkey_login.succeeded", h.ratePeerKey(r), r.URL.Path, "ok", "")
		if id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity); ok && id.NodeID != "" {
			h.store.clearRemoteSignedOut(id.NodeID)
		}
		h.writeSessionResponse(w, r, token)
	default:
		writeError(w, 404, "unknown passkey login route")
	}
}

func (h *HTTPHandler) stepUpAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	token, ok := h.ownerSessionToken(w, r)
	if !ok {
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	if okRate, wait := h.allowRateWait(r, "auth-step-up", 10); !okRate {
		h.writeRateLimitError(w, wait)
		return
	}
	hasPW, err := h.store.hasPassword(r.Context())
	if err != nil {
		writeError(w, 500, "auth state unavailable")
		return
	}
	if !hasPW {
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
	act, wid := normalizeStepUpScope(req.Action, req.WalletID)
	if act == "" {
		writeError(w, 400, "step-up action scope required")
		return
	}
	walletScoped := isWalletScopedStepUpAction(act)
	if walletScoped && wid == "*" {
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
	if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
		hasSignerAuth, hErr := cs.HasOwnerAuth(r.Context())
		var enrollErr error
		if hErr == nil && !hasSignerAuth {
			// Self-heal Local workstations where Core already holds the owner password
			// but fased-signer has not enrolled its verifier yet (via the Local owner socket).
			enrollErr = h.enrollSignerOwnerAuth(r.Context(), cs, req.Password)
			hasSignerAuth, hErr = cs.HasOwnerAuth(r.Context())
		}
		if hErr != nil {
			writeError(w, 503, "Custody signer unavailable")
			return
		}
		if hasSignerAuth {
			if signerActionRequiresOwnerProof(act) {
				proof, _, aErr := cs.AuthorizeOwnerActionBound(r.Context(), req.Password, act, wid, cleanBinding)
				if aErr != nil {
					if errors.Is(aErr, custody.ErrRateLimited) {
						h.writeRateLimitError(w, 60*time.Second)
						return
					}
					if errors.Is(aErr, custody.ErrWrongPassword) {
						writeAuthCodeError(w, 403, "incorrect signer owner password", "wrong_password")
						return
					}
					if errors.Is(aErr, custody.ErrOwnerAuthRequired) {
						writeAuthCodeError(w, 403, aErr.Error(), "step_up_required")
						return
					}
					writeError(w, 500, "failed to obtain signer owner authorization")
					return
				} else {
					signerProof = proof
				}
			}
		} else if signerActionRequiresOwnerProof(act) {
			if sec, sErr := cs.SecurityStatus(r.Context()); sErr == nil && sec.OwnerAuthEnforced {
				msg := "Custody signer owner authorization is enforced but not enrolled yet. Configure signer owner auth (or restart local fased-signer with --owner-socket)."
				if enrollErr != nil && strings.Contains(enrollErr.Error(), "at least") {
					msg = "Custody signer rejected owner password length. Use at least 8 characters or restart local fased-signer with --min-owner-password 6."
				}
				writeAuthCodeError(w, 409, msg, "signer_owner_auth_unenrolled")
				return
			}
		}
	}
	stepTok, exp, err := h.issueStepUpTokenBound(token, act, wid, cleanBinding, signerProof)
	if err != nil {
		writeError(w, 500, "failed to issue step-up confirmation")
		return
	}
	writeJSON(w, 200, map[string]any{
		"stepUpToken":   stepTok,
		"action":        act,
		"walletId":      wid,
		"bindingDigest": cleanBinding,
		"expiresAt":     exp.UTC().Unix(),
	})
}

func (h *HTTPHandler) webAuthnRPIDAndOrigin(r *http.Request) (string, string, error) {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		if pub := h.publicOriginURL(); pub != "" && strings.EqualFold(r.Host, h.publicHost) {
			origin = pub
		} else {
			scheme := "http"
			if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
				scheme = "https"
			}
			origin = scheme + "://" + r.Host
		}
	}
	if !h.origins[origin] {
		return "", "", errors.New("origin not permitted for WebAuthn")
	}
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return "", "", errors.New("invalid WebAuthn origin")
	}
	return strings.ToLower(u.Hostname()), origin, nil
}

// passkeysAPI manages FIDO2/WebAuthn passkeys stored directly inside fased-signer.
// fased-app acts solely as an authenticated relay; attestation verification and public keys
// live exclusively inside fased-signer.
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
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		list, err := cs.ListOwnerPasskeys(r.Context())
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"passkeys": list, "count": len(list)})

	case rel == "register/begin":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		if !h.allowAuthRate(r, "auth-passkey-reg", 8) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		var req struct {
			Label string `json:"label"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
			return
		}
		rpID, origin, err := h.webAuthnRPIDAndOrigin(r)
		if err != nil {
			writeError(w, 403, err.Error())
			return
		}
		callCtx := r.Context()
		hasPW, pwErr := h.store.hasPassword(r.Context())
		if pwErr != nil {
			writeError(w, 500, "auth state unavailable")
			return
		}
		existingPKs, pkErr := cs.ListOwnerPasskeys(r.Context())
		if pkErr != nil {
			writeCustodyError(w, pkErr)
			return
		}
		if hasPW || len(existingPKs) > 0 {
			var stepOK bool
			callCtx, stepOK = h.requireStepUpCtx(w, r, token, "passkey-register", "*")
			if !stepOK {
				return
			}
		}
		opts, err := cs.BeginPasskeyRegistration(callCtx, rpID, origin, req.Label)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		h.recordPasskeyRegChallenge(opts.Challenge, tokenHash(token))
		writeJSON(w, 200, opts)

	case rel == "register/finish":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		if !h.allowAuthRate(r, "auth-passkey-reg", 8) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		var req custody.PasskeyRegisterFinishRequest
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &req) {
			return
		}
		callCtx := r.Context()
		hasPW, pwErr := h.store.hasPassword(r.Context())
		if pwErr != nil {
			writeError(w, 500, "auth state unavailable")
			return
		}
		existingPKs, pkErr := cs.ListOwnerPasskeys(r.Context())
		if pkErr != nil {
			writeCustodyError(w, pkErr)
			return
		}
		sessionAuthorized := h.consumePasskeyRegChallenge(req.Challenge, tokenHash(token))
		if (hasPW || len(existingPKs) > 0) && (strings.TrimSpace(r.Header.Get("X-Fased-Step-Up")) != "" || !sessionAuthorized) {
			var stepOK bool
			callCtx, stepOK = h.requireStepUpCtx(w, r, token, "passkey-register", "*")
			if !stepOK {
				return
			}
		}
		pk, err := cs.FinishPasskeyRegistration(callCtx, req)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"passkey": pk})

	case !strings.Contains(rel, "/"):
		if r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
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

// stepUpPasskeyAPI relays WebAuthn/FIDO2 assertion challenges and signed assertions between the
// browser and fased-signer, binding every proof to exact (action, walletId, bindingDigest) so
// zero plaintext passwords ever transit fased-app.
func (h *HTTPHandler) stepUpPasskeyAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	token, ok := h.ownerSessionToken(w, r)
	if !ok {
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	if !h.allowAuthRate(r, "auth-step-up-passkey", 12) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	cs, err := h.store.custodyBackend()
	if err != nil || cs == nil {
		writeError(w, 503, "custody signer unavailable")
		return
	}

	switch r.URL.Path {
	case "/api/v1/auth/step-up/passkey/begin":
		var req struct {
			Action        string `json:"action"`
			WalletID      string `json:"walletId"`
			BindingDigest string `json:"bindingDigest"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
			return
		}
		rpID, origin, err := h.webAuthnRPIDAndOrigin(r)
		if err != nil {
			writeError(w, 403, err.Error())
			return
		}
		opts, err := cs.BeginPasskeyAssertion(r.Context(), rpID, origin, req.Action, req.WalletID, req.BindingDigest)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, opts)

	case "/api/v1/auth/step-up/passkey/finish":
		var req struct {
			Action            string `json:"action"`
			WalletID          string `json:"walletId"`
			Challenge         string `json:"challenge"`
			CredentialID      string `json:"credentialId"`
			ClientDataJSON    string `json:"clientDataJSON"`
			AuthenticatorData string `json:"authenticatorData"`
			Signature         string `json:"signature"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		proof, _, signerAct, signerWID, bindingDigest, err := cs.FinishPasskeyAssertion(r.Context(), custody.PasskeyAssertFinishRequest{
			Challenge:         req.Challenge,
			CredentialID:      req.CredentialID,
			ClientDataJSON:    req.ClientDataJSON,
			AuthenticatorData: req.AuthenticatorData,
			Signature:         req.Signature,
		})
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		// Never trust caller-supplied action/walletId on /finish; enforce exact match against
		// the signer-verified challenge scope so passkey assertions cannot be scope-escalated.
		reqAct, reqWID := normalizeStepUpScope(req.Action, req.WalletID)
		if reqAct != "" && reqAct != signerAct {
			writeError(w, 403, "passkey assertion action scope mismatch")
			return
		}
		if req.WalletID != "" && reqWID != signerWID {
			writeError(w, 403, "passkey assertion wallet scope mismatch")
			return
		}
		stepTok, exp, err := h.issueStepUpTokenBound(token, signerAct, signerWID, bindingDigest, proof)
		if err != nil {
			writeError(w, 500, "failed to issue step-up confirmation")
			return
		}
		writeJSON(w, 200, map[string]any{
			"stepUpToken":   stepTok,
			"action":        signerAct,
			"walletId":      signerWID,
			"bindingDigest": bindingDigest,
			"method":        "passkey",
			"expiresAt":     exp.UTC().Unix(),
		})

	default:
		writeError(w, 404, "unknown passkey step-up route")
	}
}
