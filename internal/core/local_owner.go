package core

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/custody"
)

const localBootstrapNonceFile = "local-nonce"

var localOwnerSalt = []byte("fased-local-os-owner-v1")

func isLoopbackRemoteAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (h *HTTPHandler) initLocalBootstrapNonce(dir string) error {
	if dir == "" {
		return nil
	}
	nonce, err := auth.RandomToken()
	if err != nil {
		return err
	}
	if err := WritePrivateJSON(filepath.Join(dir, localBootstrapNonceFile), map[string]string{"nonce": nonce}); err != nil {
		return err
	}
	h.localNonce = nonce
	return nil
}

func (h *HTTPHandler) localPeerVerifiable() bool {
	return runtime.GOOS == "linux" || h.loopbackPeerUID != nil
}

func (h *HTTPHandler) validLocalNonce(r *http.Request) bool {
	got := strings.TrimSpace(r.Header.Get("X-Fased-Local-Nonce"))
	return h.localNonce != "" && auth.ConstantTimeEqual([]byte(got), []byte(h.localNonce))
}

// Private IPC only. Protected native launch accepts an action and no credentials.
func (h *HTTPHandler) localSetupAPI(w http.ResponseWriter, r *http.Request, native bool) {
	if native {
		var req struct {
			Action string `json:"action"`
		}
		if decodeJSON(w, r, &req) {
			h.privateLocalOwner(w, r, req.Action, true)
		}
		return
	}
	setupLock, lockErr := LockOwnerSetup(h.store.dir)
	if lockErr != nil {
		writeError(w, 409, "Reopen Fased to finish setup.")
		return
	}
	defer setupLock.Close()
	code, err := h.store.IssueClaimCode(r.Context())
	if errors.Is(err, ErrClaimed) {
		writeError(w, 409, "workspace is already claimed or unavailable")
	} else if err != nil {
		writeError(w, 409, "Reopen Fased to finish setup.")
	} else {
		writeJSON(w, 200, code)
	}
}

func (s *Store) issueLocalLaunch(ctx context.Context) (string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	return s.localLaunch.Issue(ctx, s.now())
}

func (s *Store) exchangeLocalLaunch(ctx context.Context, code string) (string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	pending := s.localLaunch
	if !s.localLaunch.Take(code, s.now()) {
		return "", ErrUnauthorized
	}
	token, err := s.localOwnerSessionLocked(ctx)
	if err != nil {
		s.localLaunch = pending
	}
	return token, err
}

func (s *Store) localOwnerSession(ctx context.Context) (string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	return s.localOwnerSessionLocked(ctx)
}

func (s *Store) hasPassword(ctx context.Context) (bool, error) {
	var salt, hash []byte
	if err := s.db.QueryRowContext(ctx, "SELECT password_salt, password_hash FROM instance WHERE id=1").Scan(&salt, &hash); err != nil {
		return false, err
	}
	return len(hash) > 0 && !passwordDisabled(salt), nil
}

func (s *Store) localOwnerSessionLocked(ctx context.Context) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	claimed, err := claimPasswordlessOwner(ctx, tx, localOwnerSalt)
	if err != nil {
		return "", err
	}
	if claimed {
		if _, err = tx.ExecContext(ctx, "PRAGMA user_version=37"); err != nil {
			return "", err
		}
	}
	return s.commitSession(ctx, tx, "")
}

func (h *HTTPHandler) localOwnerAllowed() bool {
	return h.instanceLocation == "local" && h.instanceOwnerUID == 0 && h.publicHost == ""
}

func (h *HTTPHandler) protectedLocalOwnerAllowed() bool {
	return h.instanceLocation == "local" && h.publicHost == "" && h.instanceOwnerUID > 0 && h.instanceOwnerUID == h.store.protectedOwnerUID
}

func (h *HTTPHandler) localCredential(ctx context.Context) (auth.LocalCredential, error) {
	password, err := h.store.hasPassword(ctx)
	if err != nil {
		return 0, err
	}
	return auth.LocalAccess(password, !password && h.store.hasNativeSigningWallet(ctx)), nil
}

func (h *HTTPHandler) localOwnerAPI(w http.ResponseWriter, r *http.Request) {
	if !h.mutation(w, r) {
		return
	}
	ctx := r.Context()
	ordinary := h.localOwnerAllowed()
	if ctx.Value(remoteIdentityKey{}) != nil || !h.checkLoopbackPeerUID(r, false) || (!ordinary && !h.protectedLocalOwnerAllowed()) {
		writeError(w, 403, "Local OS owner access required")
		return
	}
	var req struct {
		Action   string `json:"action"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	private := ctx.Value(privateIPCKey{}) == true
	var token string
	var err error
	switch req.Action {
	case "browser", "unlock-password":
		if req.Action == "browser" && h.requirePassword {
			writeError(w, 403, "Local OS owner access required")
			return
		}
		if r.Header.Get("X-Fased-Local") != "1" {
			writeError(w, 403, "Local browser confirmation required")
			return
		}
		if !private && !h.localPeerVerifiable() && !h.validLocalNonce(r) {
			writeError(w, 403, "Local OS owner launch proof required")
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			writeError(w, 403, "same-origin request required")
			return
		}
		if req.Action == "unlock-password" {
			h.unlockLocalWallet(w, r, req.Password)
			return
		}
		status, reason := 0, ""
		h.store.authMu.Lock()
		access, e := h.localCredential(ctx)
		switch {
		case e != nil:
			status, reason = 500, "state unavailable"
		case access == auth.LocalPassword:
			status, reason = 403, "Owner password required"
		case access == auth.LocalWalletUnlock:
			status, reason = 403, "Owner password required when native signing wallets exist"
		case !h.allowRate(r, "auth-local", 20):
			status, reason = 429, ErrRateLimited.Error()
		default:
			token, err = h.store.localOwnerSessionLocked(ctx)
		}
		h.store.authMu.Unlock()
		if status != 0 {
			writeError(w, status, reason)
			return
		}
	case "exchange":
		if !h.allowRate(r, "auth-local", 20) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		token, err = h.store.exchangeLocalLaunch(ctx, req.Code)
	default:
		if !ordinary || !private {
			writeError(w, 403, "Local OS owner access required")
			return
		}
		h.privateLocalOwner(w, r, req.Action, false)
		return
	}
	if err != nil {
		writeError(w, 401, "Reopen Fased to connect.")
		return
	}
	h.writeSessionResponse(w, r, token)
}

func (h *HTTPHandler) privateLocalOwner(w http.ResponseWriter, r *http.Request, action string, native bool) {
	switch action {
	case "launch":
		code, err := h.store.issueLocalLaunch(r.Context())
		if err == nil {
			writeJSON(w, 200, map[string]string{"code": code})
			return
		}
	case "session":
		token, err := h.store.localOwnerSession(r.Context())
		if err == nil {
			if native {
				writeJSON(w, 200, map[string]string{"sessionToken": token, "csrfToken": h.store.CSRFToken(token)})
			} else {
				h.writeSessionResponse(w, r, token)
			}
			return
		}
	default:
		writeError(w, 400, "unsupported Local access request")
		return
	}
	if native {
		writeError(w, 409, "Local owner "+action+" unavailable")
	} else {
		writeError(w, 401, "Reopen Fased to connect.")
	}
}

func (h *HTTPHandler) unlockLocalWallet(w http.ResponseWriter, r *http.Request, password string) {
	ctx := r.Context()
	key := "local:" + h.ratePeerKey(r)
	if !h.admitPassword(w, r, key) {
		return
	}
	defer func() { <-h.authSlots }()
	access, err := h.localCredential(ctx)
	switch {
	case err != nil:
		writeError(w, 500, "state unavailable")
		return
	case access == auth.LocalPassword:
		writeError(w, 409, "Owner password already configured; sign in normally.")
		return
	case access != auth.LocalWalletUnlock:
		writeError(w, 403, "Local wallet unlock not required.")
		return
	case auth.CheckPassword(password, false) != nil:
		writeError(w, 400, auth.ErrLocalPassword.Error())
		return
	}
	cs, cErr := h.store.custodyBackend()
	if cErr != nil || cs == nil {
		writeError(w, 503, "Custody signer unavailable")
		return
	}
	hasSignerAuth, hErr := cs.HasOwnerAuth(ctx)
	if hErr != nil {
		writeError(w, 503, "Custody signer unavailable")
		return
	}
	if hasSignerAuth {
		if _, _, authErr := cs.AuthorizeOwnerAction(ctx, password, "unlock", "local"); authErr != nil {
			h.loginBackoff.RecordFailureKey(h.store.now(), key)
			h.store.RecordSecurityAudit(ctx, "auth.local_unlock.failed", h.ratePeerKey(r), r.URL.Path, "denied", "")
			writeError(w, 401, "Incorrect owner password.")
			return
		}
	} else if err = h.enrollSignerOwnerAuth(ctx, cs, password); err != nil &&
		!errors.Is(err, custody.ErrOwnerAuthRequired) && !strings.HasPrefix(err.Error(), "owner password must be at least ") {
		writeError(w, 500, "failed to enroll signer owner authorization")
		return
	}
	if err = h.store.setLocalOwnerPasswordKeeping(ctx, password, ""); errors.Is(err, ErrClaimed) {
		writeError(w, 409, "Owner password already configured; sign in normally.")
		return
	} else if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	token, err := h.store.NewSession(ctx)
	if err != nil {
		writeError(w, 500, "session unavailable")
		return
	}
	h.loginBackoff.ResetKey(key)
	h.store.RecordSecurityAudit(ctx, "auth.local_unlock.succeeded", h.ratePeerKey(r), r.URL.Path, "ok", "")
	h.writeSessionResponse(w, r, token)
}

func localPasswordDisabled(salt []byte) bool { return bytes.Equal(salt, localOwnerSalt) }

func passwordDisabled(salt []byte) bool {
	return localPasswordDisabled(salt) || bytes.Equal(salt, remoteOwnerSalt) || bytes.Equal(salt, pairedOwnerSalt)
}

// Existing app-password sessions remain valid; an OS-authorized Local command
// can also obtain a session without a separate login or stored credential.
func (c *Client) LocalOwner(ctx context.Context) error {
	return c.authenticate(ctx, "/api/v1/auth/local", map[string]string{"action": "session"})
}

func (c *Client) NativeLocalOwner(ctx context.Context) error {
	return c.authenticate(ctx, "/api/v1/auth/native-local", map[string]string{"action": "session"})
}
func (c *Client) LocalLaunch(ctx context.Context) (string, error) {
	return c.localLaunch(ctx, "/api/v1/auth/local")
}

// NativeLocalLaunch uses the same one-use browser handoff over the protected
// app-identity channel, without granting wallet or financial authority.
func (c *Client) NativeLocalLaunch(ctx context.Context) (string, error) {
	return c.localLaunch(ctx, "/api/v1/auth/native-local")
}

func (c *Client) localLaunch(ctx context.Context, route string) (string, error) {
	var grant struct {
		Code string `json:"code"`
	}
	if err := c.Do(ctx, http.MethodPost, route, map[string]string{"action": "launch"}, &grant); err != nil {
		return "", err
	}
	if len(grant.Code) != 43 {
		return "", ErrUnauthorized
	}
	return grant.Code, nil
}
