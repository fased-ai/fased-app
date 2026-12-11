package core

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/tailnet"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	sessionCookie     = "fased_session"
	hostSessionCookie = "__Host-fased_session"
)

type privateIPCKey struct{}

func privateIPCHandler(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), privateIPCKey{}, true)))
	})
}

type HTTPHandler struct {
	agentFixture         bool
	store                *Store
	origins              map[string]bool
	hosts                map[string]bool
	publicHost           string
	remoteIngress        bool
	remoteProxyTrust     bool
	proxySharedSecret    string
	remoteTransport      string
	instanceLocation     string
	instanceOwnerUID     int
	instanceOwnerKind    string
	requirePassword      bool
	assets               fs.FS
	authSlots            chan struct{}
	aiSlots              chan struct{}
	desktopRelease       desktopReleaseCache
	selfUpdate           atomic.Pointer[SelfUpdateController]
	limiter              auth.RateLimiter
	unauthLimiter        auth.RateLimiter
	authLimiter          auth.RateLimiter
	loginBackoff         auth.GlobalBackoff
	loopbackPeerUID      func(client, server *net.TCPAddr) (int, bool, error)
	localNonce           string
	streamTicketMu       sync.Mutex
	streamTickets        map[string]streamTicketEntry
	streamRegMu          sync.Mutex
	streamRegNext        uint64
	activeStreams        map[uint64]activeStreamEntry
	streamFanout         *streamFanoutBroker
	stepUpMu             sync.Mutex
	stepUpTokens         map[string]stepUpEntry
	passkeyRegMu         sync.Mutex
	passkeyRegChallenges map[string]passkeyRegEntry
	activeWSConns        atomic.Int32
	activeSSEConns       atomic.Int32
	startedAt            time.Time
}

func NewHTTPHandler(store *Store, baseURL, publicOrigin string, assets fs.FS) (*HTTPHandler, error) {
	h := &HTTPHandler{
		store:            store,
		origins:          map[string]bool{},
		hosts:            map[string]bool{},
		assets:           assets,
		authSlots:        make(chan struct{}, 2),
		aiSlots:          make(chan struct{}, 2),
		instanceLocation: "local",
		startedAt:        time.Now().UTC(),
		streamFanout:     newStreamFanoutBroker(),
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme != "http" || !isLoopbackHost(base.Hostname()) {
		return nil, errors.New("core listener must use an explicit loopback address")
	}
	h.origins[baseURL] = true
	h.hosts[base.Host] = true
	if base.Hostname() == "127.0.0.1" || base.Hostname() == "::1" {
		local := "http://" + net.JoinHostPort("localhost", base.Port())
		h.origins[local] = true
		h.hosts[net.JoinHostPort("localhost", base.Port())] = true
	}
	if publicOrigin != "" {
		canonOrigin, host, err := httpapi.ValidatePublicOrigin(publicOrigin)
		if err != nil {
			return nil, err
		}
		h.origins[canonOrigin] = true
		h.hosts[host] = true
		h.publicHost = host
	}
	return h, nil
}
func (h *HTTPHandler) SetRequirePassword(v bool) {
	h.requirePassword = v
}
func (h *HTTPHandler) SetProxySharedSecret(secret string) {
	h.proxySharedSecret = strings.TrimSpace(secret)
}
func isLoopbackHost(host string) bool { return httpapi.IsLoopbackHost(host) }
func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	httpapi.SetSecurityHeaders(w)
	if h.remoteIngress && !h.legacyRemoteAccess(r.Context()) && r.Context().Value(remoteIdentityKey{}) == nil {
		if r.Host == h.publicHost || (r.Context().Value(privateIPCKey{}) != true && (!h.hosts[r.Host] || r.Method != http.MethodGet || r.URL.Path != "/api/v1/health" || !h.checkLoopbackPeerUID(r, true))) {
			writeError(w, 403, "Private Tailscale access required")
			return
		}
	}
	if h.remoteProxyTrust && r.Host == h.publicHost && r.Context().Value(privateIPCKey{}) != true {
		if _, hasLocal := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); hasLocal {
			if !isLoopbackRemoteAddr(r.RemoteAddr) {
				writeError(w, 403, "loopback reverse proxy peer required")
				return
			}
			if h.proxySharedSecret != "" {
				if !auth.ConstantTimeEqual([]byte(r.Header.Get("X-Fased-Proxy-Secret")), []byte(h.proxySharedSecret)) {
					writeError(w, 403, "reverse proxy authentication required")
					return
				}
			} else if !h.checkLoopbackPeerUID(r, true) {
				writeError(w, 403, "verified loopback reverse proxy peer required")
				return
			}
		}
		protos := r.Header.Values("X-Forwarded-Proto")
		if r.TLS == nil && (len(protos) != 1 || !strings.EqualFold(strings.TrimSpace(protos[0]), "https")) {
			writeError(w, 403, "HTTPS proxy required")
			return
		}
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
	} else if r.TLS != nil || r.Context().Value(remoteIdentityKey{}) != nil {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
	}
	if !h.hosts[r.Host] {
		writeError(w, http.StatusForbidden, "unexpected request host")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/mcp" {
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Origin") != "" && !h.origins[r.Header.Get("Origin")] {
			writeError(w, http.StatusForbidden, "cross-origin request refused")
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			writeError(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		httpapi.WrapGzip(w, r, h.api)
		return
	}
	if r.URL.Path == "/llms.txt" {
		httpapi.WrapGzip(w, r, h.llmsTxtAPI)
		return
	}
	h.static(w, r)
}

func needsExtendedWriteDeadline(path string) bool {
	return strings.HasPrefix(path, "/api/v1/lab/") ||
		strings.HasPrefix(path, "/api/v1/intel/") ||
		strings.HasPrefix(path, "/api/v1/wallets/osint/") ||
		strings.HasPrefix(path, "/api/v1/wallets/batch/") ||
		strings.HasPrefix(path, "/api/v1/wallets/watch") ||
		path == "/api/v1/wallets/balances/summary" ||
		path == "/api/v1/wallets/panic-evacuate" ||
		path == "/api/v1/wallets/export/tax-csv" ||
		strings.HasPrefix(path, "/api/v1/system/") ||
		strings.HasPrefix(path, "/api/v1/tasks/") ||
		strings.HasPrefix(path, "/api/v1/predictions/") ||
		strings.HasPrefix(path, "/api/v1/desk/") ||
		path == "/api/v1/market/backfill" ||
		path == "/api/v1/hub/sync" ||
		path == "/api/v1/mcp" ||
		path == "/api/v1/ai/connection" ||
		path == "/api/v1/mining/pipeline/backtest" ||
		path == "/api/v1/mining/claim-all" ||
		path == "/api/v1/mining/wallet-ledger"
}

func (h *HTTPHandler) api(w http.ResponseWriter, r *http.Request) {
	if expected := r.Header.Get("X-Fased-Instance"); expected != "" && expected != h.store.instanceID {
		writeError(w, 409, "Remote instance changed")
		return
	}
	if needsExtendedWriteDeadline(r.URL.Path) {
		rc := http.NewResponseController(w)
		deadline := time.Now().Add(2 * time.Minute)
		if r.URL.Path == "/api/v1/system/backup" || r.URL.Path == "/api/v1/system/restore" || r.URL.Path == "/api/v1/system/restore/verify" {
			deadline = time.Now().Add(5 * time.Minute)
			_ = rc.SetReadDeadline(deadline)
		}
		_ = rc.SetWriteDeadline(deadline)
	}
	switch r.URL.Path {
	case "/api/v1/auth/devices":
		h.remoteDevicesAPI(w, r)
		return
	case "/api/v1/auth/remote":
		h.remoteOwnerAPI(w, r)
		return
	case "/api/v1/auth/pair/issue":
		h.pairIssueAPI(w, r)
		return
	case "/api/v1/auth/pair/manage":
		h.pairManageAPI(w, r)
		return
	case "/api/v1/auth/pair":
		h.pairExchangeAPI(w, r)
		return
	case "/api/v1/swarm/relay":
		if swarmRelayHook != nil {
			swarmRelayHook(h, w, r)
			return
		}
	case "/api/v1/cloud/runner/wakeup":
		if cloudWakeupHook != nil {
			cloudWakeupHook(h, w, r)
			return
		}
	case "/api/v1/webhooks/tradingview":
		h.handleTradingViewWebhook(w, r)
		return
	case "/api/v1/auth/remote-setup":
		h.remotePackageSetupAPI(w, r)
		return
	case "/api/v1/auth/local":
		h.localOwnerAPI(w, r)
		return
	case "/api/v1/health":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		health := h.store.Health()
		if ctrl := h.selfUpdate.Load(); ctrl != nil && ctrl.CanApply() {
			health.Capabilities["updater"] = true
		}
		location, transport := h.instanceLocation, "loopback"
		if h.publicHost != "" && r.Host == h.publicHost {
			location, transport = "remote", "private-https"
		}
		owner, _ := h.store.remoteOwner(r.Context())
		health.Connection = &ConnectionInfo{RemoteReady: owner.UserID != 0, Location: location, Transport: transport, RemoteTransport: h.effectiveRemoteTransport(), OwnerUID: h.instanceOwnerUID, OwnerKind: h.instanceOwnerKind}
		writeJSON(w, 200, health)
		return
	case "/api/v1/auth/state":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		claimed, err := h.store.Claimed(r.Context())
		if err != nil {
			writeError(w, 500, "state unavailable")
			return
		}
		token := h.session(r)
		valid := h.ownerSession(r, token)
		result := map[string]any{"claimed": claimed, "authenticated": valid}
		if id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity); ok {
			result["remoteAccess"] = true
			owner, e := h.store.remoteOwner(r.Context())
			if e != nil {
				writeError(w, 500, "Remote owner recovery required")
				return
			}
			result["remoteEnrolled"] = owner.UserID != 0
			result["legacyAuthenticated"] = h.store.Session(r.Context(), token)
			if result["legacyAuthenticated"] == true {
				result["csrfToken"] = h.store.CSRFToken(token)
			}
			if !valid && id.NodeID != "" && h.store.isRemoteSignedOut(id.NodeID) {
				result["remoteSignedOut"] = true
			}
		}
		if h.localOwnerAllowed() || h.protectedLocalOwnerAllowed() {
			result["localAccess"] = true
			var salt []byte
			if err := h.store.db.QueryRowContext(r.Context(), "SELECT password_salt FROM instance WHERE id=1").Scan(&salt); err != nil {
				writeError(w, 500, "state unavailable")
				return
			}
			passwordAvailable := claimed && !passwordDisabled(salt)
			hasNativeWallet := h.store.hasNativeSigningWallet(r.Context())
			result["passwordAvailable"] = passwordAvailable
			result["localAutoEnter"] = !h.requirePassword && !passwordAvailable && !hasNativeWallet && (h.localPeerVerifiable() || r.Context().Value(privateIPCKey{}) == true)
			if !passwordAvailable && hasNativeWallet {
				result["localPasswordRequired"] = true
				hasSignerAuth := false
				if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
					hasSignerAuth, _ = cs.HasOwnerAuth(r.Context())
				}
				result["signerPasswordConfigured"] = hasSignerAuth
			}
		}
		if h.instanceLocation == "remote" || h.publicHost != "" || h.remoteIngress {
			hasPW, pwErr := h.store.hasPassword(r.Context())
			if pwErr != nil {
				writeError(w, 500, "state unavailable")
				return
			}
			result["pairingAvailable"] = true
			result["passwordAvailable"] = hasPW
			if transport := h.effectiveRemoteTransport(); transport != "" {
				result["remoteTransport"] = transport
			}
		}
		if valid {
			result["csrfToken"] = h.store.CSRFToken(token)
			idleMin, remSec := h.store.SessionLockInfo(r.Context(), token)
			result["sessionAutoLockMinutes"] = idleMin
			result["sessionIdleRemainingSec"] = remSec
		}
		if claimed {
			if hasPW, pwErr := h.store.hasPassword(r.Context()); pwErr == nil && hasPW {
				if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
					if hasPK, pkErr := cs.HasOwnerPasskeys(r.Context()); pkErr == nil && hasPK {
						result["passkeyLoginAvailable"] = true
					}
				}
			}
		}
		writeJSON(w, 200, result)
		return
	case "/api/v1/auth/native-local":
		h.nativeLocalOwnerAPI(w, r)
		return
	case "/api/v1/auth/claim-code":
		h.localClaimCodeAPI(w, r)
		return
	case "/api/v1/auth/password":
		h.ownerPasswordAPI(w, r)
		return
	case "/api/v1/auth/password/change":
		h.ownerPasswordChangeAPI(w, r)
		return
	case "/api/v1/auth/passkey/login/begin", "/api/v1/auth/passkey/login/finish":
		h.passkeyLoginAPI(w, r)
		return
	case "/api/v1/auth/step-up":
		h.stepUpAPI(w, r)
		return
	case "/api/v1/auth/step-up/passkey/begin", "/api/v1/auth/step-up/passkey/finish":
		h.stepUpPasskeyAPI(w, r)
		return
	case "/api/v1/auth/passkeys":
		h.passkeysAPI(w, r)
		return
	case "/api/v1/auth/session-lock":
		h.sessionLockAPI(w, r)
		return
	case "/api/v1/security/mainnet-live":
		h.securityMainnetLiveAPI(w, r)
		return
	case "/api/v1/system/restore/verify":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		h.handleSystemRestoreVerify(w, r, h.resolveStreamSession(r))
		return
	case "/api/v1/system/restore":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		h.handleSystemRestore(w, r, h.resolveStreamSession(r))
		return
	case "/api/v1/auth/claim", "/api/v1/auth/login":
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
		if okRate, wait := h.allowRateWait(r, "auth-login", 8); !okRate {
			h.store.RecordSecurityAudit(r.Context(), "auth.login.rate_limited", h.ratePeerKey(r), r.URL.Path, "denied", "")
			h.writeRateLimitError(w, wait)
			return
		}
		backoffKey := "pw:" + h.ratePeerKey(r)
		if r.Context().Value(privateIPCKey{}) != true {
			if okBackoff, wait := h.loginBackoff.AllowKeyWait(h.store.now(), backoffKey); !okBackoff {
				h.store.RecordSecurityAudit(r.Context(), "auth.login.backoff", h.ratePeerKey(r), r.URL.Path, "denied", "")
				h.writeRateLimitError(w, wait)
				return
			}
		}
		select {
		case h.authSlots <- struct{}{}:
			defer func() { <-h.authSlots }()
		default:
			writeError(w, 429, "authentication is busy; retry shortly")
			return
		}
		var request struct {
			Code     string `json:"code"`
			Password string `json:"password"`
		}
		if !decodeJSON(w, r, &request) {
			return
		}
		var token string
		var err error
		if r.URL.Path == "/api/v1/auth/claim" {
			token, err = h.store.Claim(r.Context(), request.Code, request.Password)
			if err == nil {
				if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
					if has, hErr := cs.HasOwnerAuth(r.Context()); hErr == nil && !has {
						_ = h.enrollSignerOwnerAuth(r.Context(), cs, request.Password)
					} else if hErr == nil && has {
						h.store.clearCustodyBootstrapToken()
					}
				}
			}
		} else {
			token, err = h.store.Login(r.Context(), request.Password)
		}
		if err != nil {
			h.loginBackoff.RecordFailureKey(h.store.now(), backoffKey)
			h.store.RecordSecurityAudit(r.Context(), "auth.login.failed", h.ratePeerKey(r), r.URL.Path, "denied", "")
			writeError(w, 401, "authentication failed; check credentials and claim-code expiry")
			return
		}
		h.loginBackoff.ResetKey(backoffKey)
		h.store.RecordSecurityAudit(r.Context(), "auth.login.succeeded", h.ratePeerKey(r), r.URL.Path, "ok", "")
		if id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity); ok && id.NodeID != "" {
			h.store.clearRemoteSignedOut(id.NodeID)
		}
		h.writeSessionResponse(w, r, token)
		return
	}
	if r.URL.Path == "/api/v1/stream" && r.Header.Get("Origin") == "" && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		writeError(w, 403, "origin or bearer auth required")
		return
	}
	if r.URL.Path == "/api/v1/mcp" || r.URL.Path == "/mcp" || isScopedMarketReadPath(r.Method, r.URL.Path) {
		if rawAuth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(rawAuth, "Bearer "+mcpTokenPrefix) {
			mcpTok := strings.TrimSpace(strings.TrimPrefix(rawAuth, "Bearer "))
			ok, scopes, qErr := h.store.ValidateAndMeterMCPToken(r.Context(), mcpTok)
			if errors.Is(qErr, ErrMCPQuotaExceeded) {
				writeError(w, 429, qErr.Error())
				return
			}
			if ok {
				if r.URL.Path == "/api/v1/mcp" || r.URL.Path == "/mcp" {
					h.mcpAPIWithScopedToken(w, r.WithContext(context.WithValue(r.Context(), mcpTokenScopesKey{}, scopes)))
					return
				}
				if scopes != nil && !scopes["read"] {
					writeError(w, 403, "MCP token lacks required 'read' scope")
					return
				}
				h.marketDataAPI(w, r.WithContext(context.WithValue(r.Context(), mcpTokenScopesKey{}, scopes)), mcpScopedSessionSentinel)
				return
			}
			writeError(w, 401, "invalid or expired MCP token")
			return
		}
	}
	token := h.resolveStreamSession(r)
	if !h.ownerSession(r, token) {
		writeError(w, 401, "owner authentication required")
		return
	}
	switch r.URL.Path {
	case "/api/v1/ai/connection":
		h.aiConnectionAPI(w, r, token)
		return
	case "/api/v1/updates/preferences":
		h.updatePreferencesAPI(w, r, token)
		return
	case "/api/v1/updates/status":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, h.store.ReadUpdateStatus(r.Context()))
		return
	case "/api/v1/updates/desktop-release":
		h.desktopReleaseAPI(w, r)
		return
	case "/api/v1/updates/summary":
		h.updateSummaryAPI(w, r)
		return
	case "/api/v1/updates/apply":
		h.selfUpdateAPI(w, r, token)
		return
	case "/api/v1/setup":
		if r.Method == http.MethodGet {
			record, err := h.store.Setup(r.Context())
			if err != nil {
				writeError(w, 500, "setup unavailable")
				return
			}
			writeJSON(w, 200, record)
			return
		}
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		var request SetupRecord
		if !decodeJSON(w, r, &request) {
			return
		}
		if request.Revision < 0 {
			writeError(w, 400, "invalid revision")
			return
		}
		if err := request.Settings.Validate(); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		record, err := h.store.UpdateSetup(r.Context(), request.Revision, request.Settings)
		if errors.Is(err, ErrConflict) || errors.Is(err, ErrCorePaused) {
			writeError(w, 409, err.Error())
			return
		}
		if err != nil {
			writeError(w, 500, "setup update failed")
			return
		}
		writeJSON(w, 200, record)
		return
	case "/api/v1/auth/pair/devices":
		h.pairDevicesAPI(w, r, token)
		return
	case "/api/v1/auth/lock":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		if err := h.store.LockSession(r.Context(), token); err != nil {
			writeError(w, 500, "lock failed")
			return
		}
		h.clearStepUpForSession(token)
		h.closeStreamsForSessionHash(tokenHash(token))
		h.setCookie(w, r, "", -1)
		writeJSON(w, 200, map[string]bool{"authenticated": false, "locked": true})
		return
	case "/api/v1/auth/sessions":
		h.activeSessionsAPI(w, r, token)
		return
	case "/api/v1/auth/logout":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		if err := h.store.Logout(r.Context(), token); err != nil {
			writeError(w, 500, "logout failed")
			return
		}
		h.clearStepUpForSession(token)
		h.closeStreamsForSessionHash(tokenHash(token))
		if id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity); ok && id.NodeID != "" {
			h.store.markRemoteSignedOut(id.NodeID)
		}
		h.setCookie(w, r, "", -1)
		writeJSON(w, 200, map[string]bool{"authenticated": false})
		return
	case "/api/v1/signer/status":
		h.signerStatusAPI(w, r)
		return
	default:
		if strings.HasPrefix(r.URL.Path, "/api/v1/auth/sessions/") {
			h.activeSessionsAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/auth/passkeys/") {
			h.passkeysAPI(w, r)
			return
		}
		if r.URL.Path == "/api/v1/stream/ticket" {
			h.streamTicketAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/stream/sse" {
			h.streamSSEAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/stream" {
			h.streamWSAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/mcp" || r.URL.Path == "/mcp" {
			h.mcpAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/mcp/tokens" || strings.HasPrefix(r.URL.Path, "/api/v1/mcp/tokens/") {
			h.mcpTokensAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/agents/v2" || strings.HasPrefix(r.URL.Path, "/api/v1/agents/v2/") {
			h.agentsV2API(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/market/") {
			h.marketDataAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/decision/") {
			h.decisionAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/mcp/clients" || strings.HasPrefix(r.URL.Path, "/api/v1/mcp/clients/") {
			h.mcpClientsAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/intel/") {
			h.worldIntelAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/predictions/") {
			h.predictionsAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/automation/") {
			h.automationAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/lab/") {
			h.quantLabAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/desk/") {
			h.deskAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/trade/") {
			h.tradeAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/data-plugins" || strings.HasPrefix(r.URL.Path, "/api/v1/data-plugins/") {
			h.dataPluginsAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/settings/service-quotas" {
			h.handleServiceQuotasAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/cloud/") {
			h.handleCloudAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/wallets" || strings.HasPrefix(r.URL.Path, "/api/v1/wallets/") {
			h.walletsAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/evm" || strings.HasPrefix(r.URL.Path, "/api/v1/evm/") {
			h.evmWalletsAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/solana/") {
			h.solanaTokensAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/system/") {
			h.systemAdminAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/tasks" || strings.HasPrefix(r.URL.Path, "/api/v1/tasks/") {
			h.tasksAPI(w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/mining" || strings.HasPrefix(r.URL.Path, "/api/v1/mining/") {
			h.wenMiningAPI(w, r, token)
			return
		}
		if stage5RouteHook != nil && stage5RouteHook(h, w, r, token) {
			return
		}
		if stage6RouteHook != nil && stage6RouteHook(h, w, r, token) {
			return
		}
		switch r.URL.Path {
		case "/api/v1/execution/status":
			h.executionStatusAPI(w, r)
			return
		case "/api/v1/execution/solana-devnet/rehearse":
			h.solanaDevnetRehearseAPI(w, r, token)
			return
		case "/api/v1/execution/solana-mainnet/execute":
			h.solanaMainnetExecuteAPI(w, r, token)
			return
		case "/api/v1/vaults":
			h.agentVaultsAPI(w, r)
			return
		}
		writeError(w, 404, "unknown API operation")
	}
}

var (
	stage5RouteHook func(*HTTPHandler, http.ResponseWriter, *http.Request, string) bool
	stage6RouteHook func(*HTTPHandler, http.ResponseWriter, *http.Request, string) bool
	swarmRelayHook  func(*HTTPHandler, http.ResponseWriter, *http.Request)
	cloudWakeupHook func(*HTTPHandler, http.ResponseWriter, *http.Request)
)

func normalizeRateIP(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return strings.TrimSpace(raw)
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	// Bucket IPv6 addresses by /64 prefix to prevent trivial per-IP bucket exhaustion.
	ip16 := ip.To16()
	if ip16 != nil {
		masked := make(net.IP, net.IPv6len)
		copy(masked[:8], ip16[:8])
		return masked.String() + "/64"
	}
	return ip.String()
}

func (h *HTTPHandler) ratePeerKey(r *http.Request) string {
	if id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity); ok && id.NodeID != "" {
		return "node:" + id.NodeID
	}
	if r.Context().Value(privateIPCKey{}) == true {
		return "ipc"
	}
	if h.remoteProxyTrust && r.Host == h.publicHost {
		if _, hasLocal := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); !hasLocal || isLoopbackRemoteAddr(r.RemoteAddr) {
			if h.remoteTransport == "cloudflare" {
				if cfIP := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfIP != "" {
					if parsed := net.ParseIP(cfIP); parsed != nil {
						return "proxy:" + normalizeRateIP(parsed.String())
					}
				}
				return "proxy:cloudflare-unknown"
			}
			if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
				for i := len(xff) - 1; i >= 0; i-- {
					parts := strings.Split(xff[i], ",")
					for j := len(parts) - 1; j >= 0; j-- {
						if parsed := net.ParseIP(strings.TrimSpace(parts[j])); parsed != nil {
							return "proxy:" + normalizeRateIP(parsed.String())
						}
					}
				}
			}
			return "proxy:loopback"
		}
	}
	host := r.RemoteAddr
	if parsed, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && parsed != "" {
		host = parsed
	}
	return "ip:" + normalizeRateIP(host)
}

func (h *HTTPHandler) allowRate(r *http.Request, bucket string, limit int) bool {
	ok, _ := h.allowRateWait(r, bucket, limit)
	return ok
}

func (h *HTTPHandler) allowRateWait(r *http.Request, bucket string, limit int) (bool, time.Duration) {
	switch bucket {
	case "auth-login", "auth-claim", "auth-pair", "auth-local":
		return h.unauthLimiter.AllowWait(h.store.now(), bucket+"|"+h.ratePeerKey(r), limit)
	}
	if strings.HasPrefix(bucket, "auth-") || strings.HasPrefix(bucket, "wallets-sensitive") || strings.HasPrefix(bucket, "mcp-tokens") {
		return h.authLimiter.AllowWait(h.store.now(), bucket+"|"+h.ratePeerKey(r), limit)
	}
	return h.limiter.AllowWait(h.store.now(), bucket+"|"+h.ratePeerKey(r), limit)
}

func (h *HTTPHandler) writeRateLimitError(w http.ResponseWriter, wait time.Duration) {
	secs := int((wait + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	if secs >= 60 {
		mins := (secs + 59) / 60
		writeError(w, 429, fmt.Sprintf("too many attempts; retry in about %d minute(s)", mins))
		return
	}
	writeError(w, 429, fmt.Sprintf("too many attempts; retry in %d second(s)", secs))
}

func (h *HTTPHandler) allowAuthRate(r *http.Request, bucket string, limit int) bool {
	return h.authLimiter.Allow(h.store.now(), bucket+"|"+h.ratePeerKey(r), limit)
}

func (h *HTTPHandler) writeSessionResponse(w http.ResponseWriter, r *http.Request, token string) {
	mode := h.sessionMode(r)
	h.setCookie(w, r, token, int(h.store.effectiveSessionLifetime(r.Context()).Seconds()))
	resp := map[string]any{
		"authenticated": true,
		"csrfToken":     h.store.CSRFToken(token),
		"sessionMode":   mode,
	}
	if mode != "cookie" {
		resp["sessionToken"] = token
	}
	writeJSON(w, 200, resp)
}

func (h *HTTPHandler) sessionLockAPI(w http.ResponseWriter, r *http.Request) {
	token := h.session(r)
	if !h.ownerSession(r, token) {
		writeError(w, 401, "session authentication required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		idleMin, remSec := h.store.SessionLockInfo(r.Context(), token)
		writeJSON(w, 200, map[string]any{
			"idleMinutes":  idleMin,
			"remainingSec": remSec,
		})
	case http.MethodPut:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			IdleMinutes int `json:"idleMinutes"`
		}
		if !decodeJSON(w, r, &in) {
			return
		}
		saved, err := h.store.SetSessionAutoLockMinutes(r.Context(), in.IdleMinutes)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		h.setCookie(w, r, token, int(h.store.effectiveSessionLifetime(r.Context()).Seconds()))
		_, remSec := h.store.SessionLockInfo(r.Context(), token)
		writeJSON(w, 200, map[string]any{
			"idleMinutes":  saved,
			"remainingSec": remSec,
		})
	default:
		writeError(w, 405, "method not allowed")
	}
}

func (h *HTTPHandler) checkLoopbackPeerUID(r *http.Request, allowRoot bool) bool {
	if r.Context().Value(privateIPCKey{}) == true || r.Context().Value(remoteIdentityKey{}) != nil {
		return true
	}
	lookup := h.loopbackPeerUID
	localAddr, hasLocal := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !hasLocal && lookup == nil {
		return true
	}
	var remoteAddr *net.TCPAddr
	if host, portStr, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			if port, convErr := strconv.Atoi(portStr); convErr == nil {
				remoteAddr = &net.TCPAddr{IP: ip, Port: port}
			}
		}
	}
	if lookup == nil {
		if remoteAddr == nil || !remoteAddr.IP.IsLoopback() {
			return false
		}
		if runtime.GOOS != "linux" {
			return true
		}
		lookup = linuxLoopbackPeerUID
	}
	uid, found, err := lookup(remoteAddr, localAddr)
	if err != nil || !found {
		return false
	}
	if uid == os.Getuid() || (h.instanceOwnerUID > 0 && uid == h.instanceOwnerUID) || (h.store != nil && h.store.custodyOwnerUID > 0 && uid == h.store.custodyOwnerUID) || (allowRoot && uid == 0) {
		return true
	}
	return false
}

func linuxLoopbackPeerUID(clientAddr, serverAddr *net.TCPAddr) (int, bool, error) {
	if runtime.GOOS != "linux" {
		return 0, true, nil
	}
	if clientAddr == nil || serverAddr == nil || clientAddr.Port <= 0 || clientAddr.Port > 65535 || serverAddr.Port <= 0 || serverAddr.Port > 65535 {
		return 0, false, errors.New("invalid loopback TCP endpoint")
	}
	scanProc := func(procPath, wantClient, wantServer string) (int, bool, error) {
		f, err := os.Open(procPath)
		if err != nil {
			return 0, false, err
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		first := true
		for scanner.Scan() {
			if first {
				first = false
				continue
			}
			fields := strings.Fields(scanner.Text())
			if len(fields) < 8 || fields[1] != wantClient || fields[2] != wantServer {
				continue
			}
			if fields[3] != "01" && fields[3] != "04" && fields[3] != "05" && fields[3] != "08" {
				continue
			}
			uid, convErr := strconv.Atoi(fields[7])
			if convErr != nil || uid < 0 {
				return 0, false, errors.New("invalid loopback peer UID")
			}
			return uid, true, nil
		}
		return 0, false, scanner.Err()
	}
	format4 := func(ip4 net.IP, port int) string {
		return fmt.Sprintf("%08X:%04X", binary.NativeEndian.Uint32(ip4.To4()), port)
	}
	format6 := func(ip16 net.IP, port int) string {
		ip := ip16.To16()
		return fmt.Sprintf("%08X%08X%08X%08X:%04X",
			binary.NativeEndian.Uint32(ip[0:4]),
			binary.NativeEndian.Uint32(ip[4:8]),
			binary.NativeEndian.Uint32(ip[8:12]),
			binary.NativeEndian.Uint32(ip[12:16]),
			port)
	}
	if c4, s4 := clientAddr.IP.To4(), serverAddr.IP.To4(); c4 != nil && s4 != nil {
		uid, found, err := scanProc("/proc/net/tcp", format4(c4, clientAddr.Port), format4(s4, serverAddr.Port))
		if found || err != nil && !errors.Is(err, os.ErrNotExist) {
			return uid, found, err
		}
		return scanProc("/proc/net/tcp6", format6(c4.To16(), clientAddr.Port), format6(s4.To16(), serverAddr.Port))
	}
	return scanProc("/proc/net/tcp6", format6(clientAddr.IP.To16(), clientAddr.Port), format6(serverAddr.IP.To16(), serverAddr.Port))
}
func (h *HTTPHandler) mutation(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		writeError(w, 405, "method not allowed")
		return false
	}
	if !h.origins[r.Header.Get("Origin")] {
		writeError(w, 403, "same-origin request required")
		return false
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, 415, "JSON content type required")
		return false
	}
	return true
}
func (h *HTTPHandler) binaryMutation(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return false
	}
	if !h.origins[r.Header.Get("Origin")] {
		writeError(w, 403, "same-origin request required")
		return false
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/octet-stream" {
		writeError(w, 415, "application/octet-stream content type required")
		return false
	}
	return true
}
func (h *HTTPHandler) csrf(w http.ResponseWriter, r *http.Request, token string) bool {
	if !h.store.VerifyCSRF(r.Header.Get("X-CSRF-Token"), token) {
		writeError(w, 403, "CSRF token required")
		return false
	}
	return true
}
func (h *HTTPHandler) session(r *http.Request) string {
	if h.sessionMode(r) == "cookie" {
		if cookie, err := r.Cookie(hostSessionCookie); err == nil && cookie.Value != "" {
			return cookie.Value
		}
		if cookie, err := r.Cookie(sessionCookie); err == nil && cookie.Value != "" {
			return cookie.Value
		}
		return ""
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}
func (h *HTTPHandler) setCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	if r.TLS == nil && !(h.publicHost != "" && r.Host == h.publicHost) {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     hostSessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	})
	if maxAge < 0 {
		// Also clear legacy cookie name on logout.
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookie,
			Value:    "",
			Path:     "/api/",
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
		})
	}
}
func (h *HTTPHandler) sessionMode(r *http.Request) string {
	if r.TLS != nil || (h.publicHost != "" && r.Host == h.publicHost) {
		return "cookie"
	}
	return "bearer"
}
func decodeJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	return httpapi.DecodeStrictJSON(w, r, 16*1024, value)
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	httpapi.WriteJSON(w, status, value)
}
func writeError(w http.ResponseWriter, status int, message string) {
	httpapi.WriteError(w, status, message)
}
func (h *HTTPHandler) static(w http.ResponseWriter, r *http.Request) {
	httpapi.ServeStaticAsset(w, r, h.assets)
}
