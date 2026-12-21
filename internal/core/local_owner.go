package core

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/custody"
)

// Local authorization comes only from the existing owner-only OS socket, never
// from a loopback address or a caller-supplied header. Launch proofs live in
// memory, expire quickly, are single-use and cannot survive a core restart.
const localLaunchLifetime = 2 * time.Minute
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
	if h.localNonce == "" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get("X-Fased-Local-Nonce"))
	return len(got) == len(h.localNonce) && subtle.ConstantTimeCompare([]byte(got), []byte(h.localNonce)) == 1
}

// localClaimCodeAPI issues a fresh setup claim code strictly over the private
// OS IPC socket while the workspace is unclaimed so the desktop UI never opens
// core.sqlite directly.
func (h *HTTPHandler) localClaimCodeAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if r.Context().Value(privateIPCKey{}) != true {
		writeError(w, 403, "Local OS owner access required")
		return
	}
	if !h.mutation(w, r) {
		return
	}
	claimed, err := h.store.Claimed(r.Context())
	if err != nil || claimed {
		writeError(w, 409, "workspace is already claimed or unavailable")
		return
	}
	setupLock, lockErr := LockOwnerSetup(h.store.dir)
	if lockErr != nil {
		writeError(w, 409, "Reopen Fased to finish setup.")
		return
	}
	defer setupLock.Close()
	code, err := h.store.IssueClaimCode(r.Context())
	if err != nil {
		writeError(w, 409, "Reopen Fased to finish setup.")
		return
	}
	writeJSON(w, 200, code)
}

func (s *Store) issueLocalLaunch(_ context.Context) (string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	code, err := auth.RandomToken()
	if err != nil {
		return "", err
	}
	s.localLaunchHash, s.localLaunchExpires = tokenHash(code), s.now().Add(localLaunchLifetime)
	return code, nil
}

func (s *Store) exchangeLocalLaunch(ctx context.Context, code string) (string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if len(code) != 43 || s.localLaunchHash == "" || !s.now().Before(s.localLaunchExpires) || subtle.ConstantTimeCompare([]byte(s.localLaunchHash), []byte(tokenHash(code))) != 1 {
		return "", ErrUnauthorized
	}
	token, err := s.localOwnerSessionLocked(ctx)
	if err == nil {
		s.localLaunchHash = ""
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
	token, err := auth.RandomToken()
	if err != nil {
		return "", err
	}
	marker, err := auth.RandomToken()
	if err != nil {
		return "", err
	}
	lifetime := s.effectiveSessionLifetime(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// Preserve existing password identities byte-for-byte. On first Local setup,
	// mark the owner as claimed without creating a customer password. The random
	// hash has no usable password, including for older password-only readers.
	claimed, err := tx.ExecContext(ctx, "UPDATE instance SET password_salt=?,password_hash=?,claim_hash=NULL,claim_expires=NULL WHERE id=1 AND password_hash IS NULL", localOwnerSalt, []byte(tokenHash(marker)))
	if err != nil {
		return "", metadataWriteError(err)
	}
	count, err := claimed.RowsAffected()
	if err != nil {
		return "", err
	}
	if count == 1 {
		if _, err = tx.ExecContext(ctx, "PRAGMA user_version=37"); err != nil {
			return "", err
		}
	}
	pruned, err := pruneSessionsLocked(ctx, tx, s.now().Unix(), "")
	if err != nil {
		return "", err
	}
	th := tokenHash(token)
	expiresAt := s.now().Add(lifetime).Unix()
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(token_hash,expires) VALUES(?,?)", th, expiresAt); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if pruned {
		s.invalidateAllCachedSessions(th)
	}
	nowUnix := s.now().Unix()
	s.recordSessionActivity(ctx, th, nowUnix)
	s.cacheSession(th, expiresAt, nowUnix, nowUnix)
	s.recordTestCSRFSecret(token)
	s.AI.RestoreOSProtectedConnections(ctx)
	return token, nil
}

func (h *HTTPHandler) localOwnerAllowed() bool {
	return h.instanceLocation == "local" && h.instanceOwnerUID == 0 && h.publicHost == ""
}

func (h *HTTPHandler) protectedLocalOwnerAllowed() bool {
	return h.instanceLocation == "local" && h.publicHost == "" && h.instanceOwnerUID > 0 && h.instanceOwnerUID == h.store.protectedOwnerUID
}

func (h *HTTPHandler) localOwnerAPI(w http.ResponseWriter, r *http.Request) {
	if !h.mutation(w, r) {
		return
	}
	if !h.checkLoopbackPeerUID(r, false) {
		writeError(w, 403, "Local OS owner access required")
		return
	}
	ordinary := h.localOwnerAllowed()
	if !ordinary && !h.protectedLocalOwnerAllowed() {
		writeError(w, 403, "Local OS owner access required")
		return
	}
	var request struct {
		Action   string `json:"action"`
		Code     string `json:"code"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if !ordinary && request.Action != "exchange" && request.Action != "browser" && request.Action != "unlock-password" {
		writeError(w, 403, "protected Local owner access required")
		return
	}
	if request.Action != "exchange" && request.Action != "browser" && request.Action != "unlock-password" && r.Context().Value(privateIPCKey{}) != true {
		writeError(w, 403, "Local OS owner access required")
		return
	}
	var token string
	var err error
	switch request.Action {
	case "launch":
		var code string
		code, err = h.store.issueLocalLaunch(r.Context())
		if err == nil {
			writeJSON(w, 200, map[string]string{"code": code})
			return
		}
	case "session":
		token, err = h.store.localOwnerSession(r.Context())
	case "exchange":
		if !h.allowRate(r, "auth-local", 20) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		token, err = h.store.exchangeLocalLaunch(r.Context(), request.Code)
	case "browser":
		if !(ordinary || h.protectedLocalOwnerAllowed()) || h.requirePassword {
			writeError(w, 403, "Local OS owner access required")
			return
		}
		if r.Header.Get("X-Fased-Local") != "1" {
			writeError(w, 403, "Local browser confirmation required")
			return
		}
		if r.Context().Value(privateIPCKey{}) != true && !h.localPeerVerifiable() && !h.validLocalNonce(r) {
			writeError(w, 403, "Local OS owner launch proof required")
			return
		}
		if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" {
			writeError(w, 403, "same-origin request required")
			return
		}
		hasPW, pwErr := h.store.hasPassword(r.Context())
		if pwErr != nil {
			writeError(w, 500, "state unavailable")
			return
		}
		if hasPW {
			writeError(w, 403, "Owner password required")
			return
		}
		if h.store.hasNativeSigningWallet(r.Context()) {
			writeError(w, 403, "Owner password required when native signing wallets exist")
			return
		}
		if !h.allowRate(r, "auth-local", 20) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		token, err = h.store.localOwnerSession(r.Context())
	case "unlock-password":
		if !(ordinary || h.protectedLocalOwnerAllowed()) {
			writeError(w, 403, "Local OS owner access required")
			return
		}
		if r.Header.Get("X-Fased-Local") != "1" {
			writeError(w, 403, "Local browser confirmation required")
			return
		}
		if r.Context().Value(privateIPCKey{}) != true && !h.localPeerVerifiable() && !h.validLocalNonce(r) {
			writeError(w, 403, "Local OS owner launch proof required")
			return
		}
		if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" {
			writeError(w, 403, "same-origin request required")
			return
		}
		if !h.allowRate(r, "auth-login", 8) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		localBackoffKey := "local:" + h.ratePeerKey(r)
		if r.Context().Value(privateIPCKey{}) != true && !h.loginBackoff.AllowKey(h.store.now(), localBackoffKey) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		select {
		case h.authSlots <- struct{}{}:
			defer func() { <-h.authSlots }()
		default:
			writeError(w, 429, "authentication is busy; retry shortly")
			return
		}
		hasPW, pwErr := h.store.hasPassword(r.Context())
		if pwErr != nil {
			writeError(w, 500, "state unavailable")
			return
		}
		if hasPW {
			writeError(w, 409, "Owner password already configured; sign in normally.")
			return
		}
		if !h.store.hasNativeSigningWallet(r.Context()) {
			writeError(w, 403, "Local wallet unlock not required.")
			return
		}
		if !validLocalPassword(request.Password) {
			writeError(w, 400, "use a password of at least 6 characters and at most 1024 bytes")
			return
		}
		cs, cErr := h.store.custodyBackend()
		if cErr != nil || cs == nil {
			writeError(w, 503, "Custody signer unavailable")
			return
		}
		hasSignerAuth, hErr := cs.HasOwnerAuth(r.Context())
		if hErr != nil {
			writeError(w, 503, "Custody signer unavailable")
			return
		}
		if hasSignerAuth {
			if _, _, authErr := cs.AuthorizeOwnerAction(r.Context(), request.Password, "unlock", "local"); authErr != nil {
				h.loginBackoff.RecordFailureKey(h.store.now(), localBackoffKey)
				h.store.RecordSecurityAudit(r.Context(), "auth.local_unlock.failed", h.ratePeerKey(r), r.URL.Path, "denied", "")
				writeError(w, 401, "Incorrect owner password.")
				return
			}
		} else if validLocalPassword(request.Password) {
			if cfgErr := h.enrollSignerOwnerAuth(r.Context(), cs, request.Password); cfgErr != nil &&
				!errors.Is(cfgErr, custody.ErrOwnerAuthRequired) &&
				!strings.Contains(cfgErr.Error(), "at least") {
				writeError(w, 500, "failed to enroll signer owner authorization")
				return
			}
		}
		if setErr := h.store.setLocalOwnerPasswordKeeping(r.Context(), request.Password, ""); setErr != nil {
			if errors.Is(setErr, ErrClaimed) {
				writeError(w, 409, "Owner password already configured; sign in normally.")
				return
			}
			writeError(w, 400, setErr.Error())
			return
		}
		token, err = h.store.NewSession(r.Context())
		if err != nil {
			writeError(w, 500, "session unavailable")
			return
		}
		h.loginBackoff.ResetKey(localBackoffKey)
		h.store.RecordSecurityAudit(r.Context(), "auth.local_unlock.succeeded", h.ratePeerKey(r), r.URL.Path, "ok", "")
	default:
		writeError(w, 400, "unsupported Local access request")
		return
	}
	if err != nil {
		writeError(w, 401, "Reopen Fased to connect.")
		return
	}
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

// This route is not ordinary LocalOwner and cannot be called over HTTP. Only
// the fixed OS-owner-approved app-identity helper reaches the private IPC entry.
func (h *HTTPHandler) nativeLocalOwnerAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	if r.Context().Value(privateIPCKey{}) != true || !h.protectedLocalOwnerAllowed() {
		writeError(w, 403, "protected native owner access required")
		return
	}
	if !h.mutation(w, r) {
		return
	}
	var request struct {
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.Action == "launch" {
		code, err := h.store.issueLocalLaunch(r.Context())
		if err != nil {
			writeError(w, 409, "Local owner launch unavailable")
			return
		}
		writeJSON(w, 200, map[string]string{"code": code})
		return
	}
	if request.Action != "session" {
		writeError(w, 400, "one Local owner action required")
		return
	}
	token, err := h.store.localOwnerSession(r.Context())
	if err != nil {
		writeError(w, 409, "native owner session unavailable")
		return
	}
	writeJSON(w, 200, map[string]string{"sessionToken": token, "csrfToken": csrfToken(token)})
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
