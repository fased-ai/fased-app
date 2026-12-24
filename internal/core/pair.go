package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/tailnet"
)

const (
	DefaultPairingLifetime = auth.DefaultPairingLifetime
	MaxPairingLifetime     = auth.MaxPairingLifetime
	pairingStateFile       = "pairing.json"
)

var pairedOwnerSalt = []byte("fased-paired-owner-v1")

type PairingCode = auth.PairingCode
type PairedDevice = auth.PairedDevice

func randomHexID(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func pairDeviceLabelFromUA(ua string) string {
	lower := strings.ToLower(ua)
	browser := "Browser"
	switch {
	case strings.Contains(lower, "edg/") || strings.Contains(lower, "edge/"):
		browser = "Edge"
	case strings.Contains(lower, "firefox/") && !strings.Contains(lower, "seamonkey"):
		browser = "Firefox"
	case strings.Contains(lower, "chrome/") && !strings.Contains(lower, "chromium"):
		browser = "Chrome"
	case strings.Contains(lower, "chromium/"):
		browser = "Chromium"
	case strings.Contains(lower, "safari/") && !strings.Contains(lower, "chrome"):
		browser = "Safari"
	case strings.Contains(lower, "playwright"):
		browser = "Playwright"
	case strings.Contains(lower, "curl/"):
		browser = "CLI"
	}
	osName := ""
	switch {
	case strings.Contains(lower, "iphone"):
		osName = "iPhone"
	case strings.Contains(lower, "ipad"):
		osName = "iPad"
	case strings.Contains(lower, "android"):
		osName = "Android"
	case strings.Contains(lower, "mac os x") || strings.Contains(lower, "macintosh"):
		osName = "macOS"
	case strings.Contains(lower, "windows"):
		osName = "Windows"
	case strings.Contains(lower, "linux"):
		osName = "Linux"
	}
	if osName == "" {
		return browser
	}
	return browser + " on " + osName
}

// pairingFile binds a private snapshot to its source under authMu.
type pairingFile struct {
	auth.PairingState
	path string
}

func (s *Store) loadPairingStateLocked() (pairingFile, error) {
	st := pairingFile{path: filepath.Join(s.dir, pairingStateFile)}
	data, err := ReadPrivateFile(st.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	err = json.Unmarshal(data, &st.PairingState)
	return st, err
}

func (st *pairingFile) save(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	st.Version = 1
	return WritePrivateJSON(st.path, st.PairingState)
}

// IssuePairingCode generates a single-use, time-bounded pairing code whose SHA-256
// digest is stored in pairing.json without exposing plaintext credentials at rest.
func (s *Store) IssuePairingCode(ctx context.Context, label string, ttl time.Duration) (PairingCode, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	if err := ctx.Err(); err != nil {
		return PairingCode{}, err
	}
	code, err := auth.RandomToken()
	if err != nil {
		return PairingCode{}, err
	}
	id, err := randomHexID(8)
	if err != nil {
		return PairingCode{}, err
	}
	st, err := s.loadPairingStateLocked()
	if err != nil {
		return PairingCode{}, err
	}
	grant := st.Issue(id, code, tokenHash(code), label, s.now(), ttl)
	if err = st.save(ctx); err != nil {
		return PairingCode{}, err
	}
	return grant, nil
}

// ExchangePairingCode persists consumption before committing a session.
// Publication is a separate write and must be compensated on failure.
func (s *Store) ExchangePairingCode(ctx context.Context, code, deviceLabel, fallbackLabel, transport, nodeID string) (string, PairedDevice, error) {
	if len(code) != 43 {
		return "", PairedDevice{}, ErrUnauthorized
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()

	now := s.now()
	nowUnix := now.Unix()
	st, err := s.loadPairingStateLocked()
	if err != nil {
		return "", PairedDevice{}, err
	}

	before := len(st.Codes)
	label, matched := st.Consume(tokenHash(code), nowUnix)
	if !matched {
		if before != len(st.Codes) {
			_ = st.save(ctx)
		}
		return "", PairedDevice{}, ErrUnauthorized
	}
	if err = st.save(ctx); err != nil {
		return "", PairedDevice{}, err
	}

	deviceID, err := randomHexID(8)
	if err != nil {
		return "", PairedDevice{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", PairedDevice{}, err
	}
	defer tx.Rollback()

	claimed, err := claimPasswordlessOwner(ctx, tx, pairedOwnerSalt)
	if err != nil {
		return "", PairedDevice{}, err
	}
	token, err := s.commitSession(ctx, tx, "")
	if err != nil {
		return "", PairedDevice{}, err
	}
	if claimed {
		_ = os.Remove(filepath.Join(s.dir, "claim-code.json"))
	}
	var device PairedDevice
	if err = s.sessions.RefreshPairing(ctx, s.db, &st.PairingState, nowUnix); err == nil {
		var evicted []string
		device, evicted = st.Add(deviceID, tokenHash(token), transport, nodeID, now, deviceLabel, label, fallbackLabel)
		if len(evicted) > 0 {
			_, err = s.sessions.Revoke(ctx, s.db, evicted...)
		}
	}
	if err == nil {
		err = st.save(ctx)
	}
	if err != nil {
		return "", PairedDevice{}, errors.Join(err, s.endSession(context.WithoutCancel(ctx), token, lockSession))
	}
	return token, device, nil
}

// ListPairedDevices returns all active paired device sessions after pruning expired sessions.
func (s *Store) ListPairedDevices(ctx context.Context, currentToken string) ([]PairedDevice, string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()

	nowUnix := s.now().Unix()
	st, err := s.loadPairingStateLocked()
	if err != nil {
		return nil, "", err
	}
	before := len(st.Codes) + len(st.Devices)
	if err = s.sessions.RefreshPairing(ctx, s.db, &st.PairingState, nowUnix); err != nil {
		return nil, "", err
	}
	if before != len(st.Codes)+len(st.Devices) {
		if err = st.save(ctx); err != nil {
			return nil, "", err
		}
	}
	var currentHash string
	if len(currentToken) == 43 {
		currentHash = tokenHash(currentToken)
	}
	devices, current := st.DevicesFor(currentHash)
	return devices, current, nil
}

func (s *Store) RevokePairedDevice(ctx context.Context, deviceID string) error {
	_, err := s.revokePairedDevices(ctx, deviceID, false, "")
	return err
}

func (s *Store) RevokeAllPairedDevices(ctx context.Context) (int, error) {
	hashes, err := s.revokePairedDevices(ctx, "", true, "")
	return len(hashes), err
}

func (s *Store) revokePairedDevices(ctx context.Context, id string, all bool, currentHash string) ([]string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	st, err := s.loadPairingStateLocked()
	if err != nil {
		return nil, err
	}
	hashes, err := st.Remove(id, all, currentHash)
	if err != nil {
		return nil, err
	}
	if _, err = s.sessions.Revoke(ctx, s.db, hashes...); err != nil {
		return nil, err
	}
	// SQLite has committed. Invalidate streams even if metadata needs a retry.
	return hashes, st.save(context.WithoutCancel(ctx))
}

func (s *Store) matchPairedSessionNode(tokenHashValue, nodeID string) bool {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	return s.matchPairedSessionNodeLocked(tokenHashValue, nodeID)
}

func (s *Store) matchPairedSessionNodeLocked(tokenHashValue, nodeID string) bool {
	st, err := s.loadPairingStateLocked()
	return err == nil && st.MatchesNode(tokenHashValue, nodeID)
}

func (s *Store) removePairedDeviceByTokenHash(tokenHashValue string) {
	if tokenHashValue == "" || s.dir == "" {
		return
	}
	s.authMu.Lock()
	defer s.authMu.Unlock()

	st, err := s.loadPairingStateLocked()
	if err == nil && st.Forget(tokenHashValue) {
		_ = st.save(context.Background())
	}
}

func (h *HTTPHandler) effectiveRemoteTransport() string {
	if h.instanceLocation != "remote" {
		return ""
	}
	if h.remoteTransport != "" {
		return h.remoteTransport
	}
	if h.publicHost != "" {
		return "tailscale"
	}
	return "ssh"
}

func (h *HTTPHandler) publicOriginURL() string {
	if h.publicHost == "" {
		return ""
	}
	return "https://" + h.publicHost
}

type pairGrantRequest struct {
	Label      string `json:"label"`
	TTLSeconds int    `json:"ttlSeconds"`
}

type pairAction struct {
	Action   string `json:"action"`
	DeviceID string `json:"deviceId"`
}

func (h *HTTPHandler) pairManageAPI(w http.ResponseWriter, r *http.Request) {
	issue := r.URL.Path == "/api/v1/auth/pair/issue"
	if issue && r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if r.Context().Value(privateIPCKey{}) != true || r.Context().Value(remoteIdentityKey{}) != nil {
		writeError(w, 403, "owner IPC access required")
		return
	}
	if !issue {
		h.pairDevicesAPI(w, r, "", true)
		return
	}
	var req pairGrantRequest
	if h.mutation(w, r) && decodeJSON(w, r, &req) {
		h.issuePair(w, r, req, true)
	}
}

func (h *HTTPHandler) issuePair(w http.ResponseWriter, r *http.Request, req pairGrantRequest, private bool) {
	if !private && h.instanceLocation != "remote" && h.publicHost == "" {
		writeError(w, 403, "Remote pairing is unavailable on this instance")
		return
	}
	issued, err := h.store.IssuePairingCode(r.Context(), req.Label, pairingTTL(req.TTLSeconds))
	if err != nil {
		writeError(w, 500, "cannot issue pairing code")
		return
	}
	out := map[string]any{
		"id":        issued.ID,
		"code":      issued.Code,
		"label":     issued.Label,
		"expiresAt": issued.ExpiresAt,
	}
	origin := h.publicOriginURL()
	if private {
		out["instanceId"] = h.store.instanceID
		out["publicOrigin"] = origin
		out["remoteTransport"] = h.effectiveRemoteTransport()
	} else {
		// mutation has already checked this origin against the instance allowlist.
		if origin == "" {
			origin = r.Header.Get("Origin")
		}
		out["url"] = strings.TrimSuffix(origin, "/") + "/?instance=" + h.store.instanceID + "#pair=" + issued.Code
	}
	writeJSON(w, 200, out)
}

func (h *HTTPHandler) pairExchangeAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if h.instanceLocation != "remote" && h.publicHost == "" {
		writeError(w, 403, "Remote pairing is unavailable on this instance")
		return
	}
	if !h.mutation(w, r) {
		return
	}
	if r.Header.Get("X-Fased-Pair") != "1" {
		writeError(w, 403, "pairing header confirmation required")
		return
	}
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
		writeError(w, 403, "same-origin request required")
		return
	}
	if !h.allowRate(r, "auth-pair", 8) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	if !h.acquireAuthSlot(w) {
		return
	}
	defer func() { <-h.authSlots }()
	var req struct {
		Code  string `json:"code"`
		Label string `json:"label"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	nodeID := ""
	transport := h.effectiveRemoteTransport()
	if id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity); ok && id.NodeID != "" {
		owner, err := readRemoteOwner(r.Context(), h.store.db)
		if err != nil {
			writeError(w, 409, "Remote owner recovery required")
			return
		}
		if !owner.AcceptsUser(id) {
			writeError(w, 403, "This device is not approved.")
			return
		}
		nodeID = id.NodeID
		transport = "tailscale"
	}
	fallbackLabel := pairDeviceLabelFromUA(r.Header.Get("User-Agent"))
	token, _, err := h.store.ExchangePairingCode(r.Context(), strings.TrimSpace(req.Code), req.Label, fallbackLabel, transport, nodeID)
	if err != nil {
		writeError(w, 401, "Invalid, expired, or already used pairing code.")
		return
	}
	if nodeID != "" {
		h.store.setRemoteSignedOut(nodeID, false)
	}
	h.writeSessionResponse(w, r, token)
}

func (h *HTTPHandler) pairDevicesAPI(w http.ResponseWriter, r *http.Request, token string, private bool) {
	if !private && token == "" {
		writeError(w, 401, "session authentication required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		devices, current, err := h.store.ListPairedDevices(r.Context(), token)
		if err != nil {
			writeError(w, 500, "device list unavailable")
			return
		}
		out := map[string]any{"devices": devices}
		if !private {
			out["current"] = current
			out["transport"] = h.effectiveRemoteTransport()
			out["publicOrigin"] = h.publicOriginURL()
		}
		writeJSON(w, 200, out)
	case http.MethodPost:
		if !h.mutation(w, r) || !private && !h.csrf(w, r, token) {
			return
		}
		var req struct {
			pairAction
			pairGrantRequest
		}
		// Private management accepts only revocation fields.
		if private {
			if !decodeJSON(w, r, &req.pairAction) {
				return
			}
		} else if !decodeJSON(w, r, &req) {
			return
		}
		switch {
		case !private && req.Action == "issue":
			h.issuePair(w, r, req.pairGrantRequest, false)
		case req.Action == "revoke", private && req.Action == "revoke-all":
			h.revokePair(w, r, req.DeviceID, req.Action == "revoke-all", token)
		default:
			writeError(w, 400, "unsupported device action")
		}
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (h *HTTPHandler) revokePair(w http.ResponseWriter, r *http.Request, id string, all bool, token string) {
	var currentHash string
	if token != "" {
		currentHash = tokenHash(token)
	}
	hashes, err := h.store.revokePairedDevices(r.Context(), id, all, currentHash)
	for _, hash := range hashes {
		h.revokeSessionAccess(hash)
	}
	if err != nil {
		if all {
			writeError(w, 500, "revocation failed")
		} else {
			writeError(w, 400, err.Error())
		}
		return
	}
	if token != "" {
		writeJSON(w, 200, map[string]bool{"revoked": true})
	} else {
		writeJSON(w, 200, map[string]int{"revoked": len(hashes)})
	}
}

func pairingTTL(seconds int) time.Duration {
	return time.Duration(min(max(seconds, 0), int(MaxPairingLifetime/time.Second))) * time.Second
}
