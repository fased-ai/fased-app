package core

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/auth"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/tailnet"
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
	agentFixture      bool
	store             *Store
	origins           map[string]bool
	hosts             map[string]bool
	publicHost        string
	remoteIngress     bool
	remoteProxyTrust  bool
	proxySharedSecret string
	remoteTransport   string
	instanceLocation  string
	instanceOwnerUID  int
	instanceOwnerKind string
	requirePassword   bool
	assets            fs.FS
	authSlots         chan struct{}
	aiSlots           chan struct{}
	desktopRelease    desktopReleaseCache
	selfUpdate        atomic.Pointer[SelfUpdateController]
	limiter           auth.RateLimiter
	unauthLimiter     auth.RateLimiter
	authLimiter       auth.RateLimiter
	loginBackoff      auth.GlobalBackoff
	loopbackPeerUID   func(client, server *net.TCPAddr) (int, bool, error)
	localNonce        string
	streamTicketMu    sync.Mutex
	streamTickets     map[string]streamTicketEntry
	streamRegMu       sync.Mutex
	streamRegNext     uint64
	activeStreams     map[uint64]activeStreamEntry

	stepUpMu       sync.Mutex
	confirmations  auth.Confirmations
	clusterReviews map[string]clusterReview
	swapReviews    map[swapReviewKey]pendingSwap
	activeWSConns  atomic.Int32
	activeSSEConns atomic.Int32
	startedAt      time.Time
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
	}
	base, err := url.Parse(baseURL)
	if err != nil || base.Scheme != "http" || !httpapi.IsLoopbackHost(base.Hostname()) {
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

type restoreReaderKey struct{}

func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	httpapi.SetSecurityHeaders(w)
	if h.store != nil && !(h.store.updateHeld.Load() && r.Method == http.MethodGet && r.URL.Path == "/api/v1/updates/apply") {
		if h.holdRestart(w, r) {
			return
		}
		if h.store.restorePending.Load() || !h.store.maintenance.TryRLock() {
			writeError(w, http.StatusServiceUnavailable, "restore maintenance")
			return
		}
		if r.URL.Path == "/api/v1/system/restore" && r.Method == http.MethodPost {
			release := sync.OnceFunc(h.store.maintenance.RUnlock)
			defer release()
			r = r.WithContext(context.WithValue(r.Context(), restoreReaderKey{}, release))
		} else {
			defer h.store.maintenance.RUnlock()
		}
	}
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
	httpapi.ServeStaticAsset(w, r, h.assets)
}

func needsExtendedWriteDeadline(path string) bool {
	return strings.HasPrefix(path, "/api/v1/lab/") ||
		strings.HasPrefix(path, "/api/v1/intel/") ||
		strings.HasPrefix(path, "/api/v1/wallets/batch/") ||
		strings.HasPrefix(path, "/api/v1/wallets/watch") ||
		path == "/api/v1/wallets/balances/summary" ||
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
	case "/api/v1/auth/remote":
		h.remoteOwnerAPI(w, r)
	case "/api/v1/auth/pair/issue", "/api/v1/auth/pair/manage":
		h.pairManageAPI(w, r)
	case "/api/v1/auth/pair":
		h.pairExchangeAPI(w, r)
	case "/api/v1/webhooks/tradingview":
		h.handleTradingViewWebhook(w, r)
	case "/api/v1/auth/remote-setup":
		h.remotePackageSetupAPI(w, r)
	case "/api/v1/auth/local":
		h.localOwnerAPI(w, r)
	case "/api/v1/health":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		health := h.store.Health()
		if r.Context().Value(privateIPCKey{}) == true && r.URL.Query().Get("partitions") == "check" {
			health.MarketPartitions = h.store.inspectMarketPartitions(r.Context())
		}
		if r.Context().Value(privateIPCKey{}) == true && (r.URL.Query().Get("workers") == "check" || r.URL.Query().Get("restart") == "check") {
			health.Capabilities["workersHealthy"] = h.store.workersHealthy()
		}
		if r.URL.Query().Get("restart") == "check" && r.Context().Value(remoteIdentityKey{}) == nil && (r.Context().Value(privateIPCKey{}) == true || r.Host != h.publicHost && h.checkLoopbackPeerUID(r, true)) {
			health.Capabilities["restartReady"], health.Capabilities["protectedSigner"] = h.store.restartReadiness(r.Context())
			if r.Context().Value(privateIPCKey{}) == true {
				if values := r.Header.Values("X-Fased-Archive-SHA256"); len(values) == 1 {
					health.Capabilities["recoveryVerified"] = h.store.matchesRecoveryArchive(r.Context(), values[0])
				}
			}
		}
		health.Capabilities["updater"] = h.selfUpdate.Load().CanApply()
		location, transport := h.instanceLocation, "loopback"
		if h.publicHost != "" && r.Host == h.publicHost {
			location, transport = "remote", "private-https"
		}
		owner, _ := readRemoteOwner(r.Context(), h.store.db)
		health.Connection = &ConnectionInfo{RemoteReady: owner.UserID != 0, Location: location, Transport: transport, RemoteTransport: h.effectiveRemoteTransport(), OwnerUID: h.instanceOwnerUID, OwnerKind: h.instanceOwnerKind}
		writeJSON(w, 200, health)
	case "/api/v1/auth/state":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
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
			owner, e := readRemoteOwner(r.Context(), h.store.db)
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
			access, err := h.localCredential(r.Context())
			if err != nil {
				writeError(w, 500, "state unavailable")
				return
			}
			result["passwordAvailable"] = access == auth.LocalPassword
			result["localAutoEnter"] = !h.requirePassword && access == auth.LocalAutomatic && (h.localPeerVerifiable() || r.Context().Value(privateIPCKey{}) == true)
			if access == auth.LocalWalletUnlock {
				result["localPasswordRequired"] = true
				hasSignerAuth := false
				if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
					hasSignerAuth, _ = cs.HasOwnerAuth(r.Context())
				}
				result["signerPasswordConfigured"] = hasSignerAuth
			}
		}
		pairing := h.instanceLocation == "remote" || h.publicHost != "" || h.remoteIngress
		var hasPW bool
		if pairing || claimed {
			hasPW, err = h.store.hasPassword(r.Context())
			if pairing && err != nil {
				writeError(w, 500, "state unavailable")
				return
			}
		}
		if pairing {
			result["pairingAvailable"] = true
			result["passwordAvailable"] = hasPW
			if transport := h.effectiveRemoteTransport(); transport != "" {
				result["remoteTransport"] = transport
			}
		}
		if valid {
			result["sessionId"] = sessionPublicID(tokenHash(token))
			result["csrfToken"] = h.store.CSRFToken(token)
			idleMin, remSec := h.store.SessionLockInfo(r.Context(), token)
			result["sessionAutoLockMinutes"] = idleMin
			result["sessionIdleRemainingSec"] = remSec
		}
		if claimed && err == nil && hasPW {
			if cs, cErr := h.store.custodyBackend(); cErr == nil && cs != nil {
				if hasPK, pkErr := cs.HasOwnerPasskeys(r.Context()); pkErr == nil && hasPK {
					result["passkeyLoginAvailable"] = true
				}
			}
		}
		writeJSON(w, 200, result)
	case "/api/v1/auth/native-local", "/api/v1/auth/claim-code":
		if !httpapi.RequireMethod(w, r, http.MethodPost) {
			return
		}
		native := r.URL.Path == "/api/v1/auth/native-local"
		if r.Context().Value(privateIPCKey{}) != true || r.Context().Value(remoteIdentityKey{}) != nil || native && !h.protectedLocalOwnerAllowed() {
			writeError(w, 403, "Local OS owner access required")
			return
		}
		if h.mutation(w, r) {
			h.localSetupAPI(w, r, native)
		}
	case "/api/v1/auth/password":
		h.ownerPasswordAPI(w, r)
	case "/api/v1/auth/password/change":
		h.ownerPasswordChangeAPI(w, r)
	case "/api/v1/auth/passkey/login/begin", "/api/v1/auth/passkey/login/finish":
		h.passkeyLoginAPI(w, r)
	case "/api/v1/auth/step-up", "/api/v1/auth/step-up/passkey/begin", "/api/v1/auth/step-up/passkey/finish":
		h.stepUpAPI(w, r)
	case "/api/v1/auth/passkeys":
		h.passkeysAPI(w, r)
	case "/api/v1/auth/session-lock":
		h.sessionLockAPI(w, r)
	case "/api/v1/security/mainnet-live":
		h.securityMainnetLiveAPI(w, r)
	case "/api/v1/system/restore/verify", "/api/v1/system/restore":
		if httpapi.RequireMethod(w, r, http.MethodPost) {
			h.handleSystemRestore(w, r, h.resolveStreamSession(r))
		}
	case "/api/v1/auth/claim", "/api/v1/auth/login":
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.requireOwnerPeer(w, r) || !h.mutation(w, r) {
			return
		}
		backoffKey := "pw:" + h.ratePeerKey(r)
		if !h.admitPassword(w, r, backoffKey) {
			return
		}
		defer func() { <-h.authSlots }()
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
			h.store.setRemoteSignedOut(id.NodeID, false)
		}
		h.writeSessionResponse(w, r, token)
		return
	default:
		h.sessionAPI(w, r)
	}
}

// sessionAPI admits scoped reads before requiring an owner session.
func (h *HTTPHandler) sessionAPI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v1/stream" && r.Header.Get("Origin") == "" && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		writeError(w, 403, "origin or bearer auth required")
		return
	}
	mcp := r.URL.Path == "/api/v1/mcp" || r.URL.Path == "/mcp"
	if mcp || isScopedMarketReadPath(r.Method, r.URL.Path) {
		if rawAuth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(rawAuth, "Bearer "+agents.MCPTokenPrefix) {
			mcpTok := strings.TrimSpace(strings.TrimPrefix(rawAuth, "Bearer "))
			ok, scopes, qErr := h.store.Tokens.ValidateAndMeterMCPToken(r.Context(), mcpTok)
			switch {
			case errors.Is(qErr, agents.ErrMCPQuotaExceeded):
				writeError(w, 429, qErr.Error())
				return
			case !ok:
				writeError(w, 401, "invalid or expired MCP token")
				return
			case !mcp && scopes != nil && !scopes["read"]:
				writeError(w, 403, "MCP token lacks required 'read' scope")
				return
			}
			scoped := r.WithContext(h.store.Tokens.BindGrant(r.Context(), mcpTok, scopes))
			if mcp {
				h.mcpAPIWithScopedToken(w, scoped)
			} else {
				h.marketDataAPI(w, scoped, mcpScopedSessionSentinel)
			}
			return
		}
	}
	token := h.resolveStreamSession(r)
	if !httpapi.OwnerAccess(r, h.ownerSession(r, token)) {
		writeError(w, 401, "owner authentication required")
		return
	}
	switch r.URL.Path {
	case "/api/v1/ai/connection":
		h.aiConnectionAPI(w, r, token)
	case "/api/v1/updates/preferences":
		h.updatePreferencesAPI(w, r, token)
	case "/api/v1/updates/status":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, 200, h.store.ReadUpdateStatus(r.Context()))
	case "/api/v1/updates/desktop-release", "/api/v1/updates/summary":
		h.desktopReleaseAPI(w, r)
	case "/api/v1/updates/apply":
		h.selfUpdateAPI(w, r, token)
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
		if !httpapi.RequireMethod(w, r, http.MethodPut) {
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
	case "/api/v1/auth/pair/devices":
		h.pairDevicesAPI(w, r, token, false)
	case "/api/v1/auth/sessions":
		h.activeSessionsAPI(w, r, token)
	case "/api/v1/auth/lock", "/api/v1/auth/logout":
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.mutation(w, r) || !h.csrf(w, r, token) {
			return
		}
		action := sessionEnd(strings.TrimPrefix(r.URL.Path, "/api/v1/auth/"))
		if err := h.store.endSession(r.Context(), token, action); err != nil {
			writeError(w, 500, string(action)+" failed")
			return
		}
		h.revokeSessionAccess(tokenHash(token))
		h.setCookie(w, r, "", -1)
		result := map[string]bool{"authenticated": false}
		if action == lockSession {
			result["locked"] = true
		} else if id, ok := r.Context().Value(remoteIdentityKey{}).(tailnet.Identity); ok {
			h.store.setRemoteSignedOut(id.NodeID, true)
		}
		writeJSON(w, 200, result)
	case "/api/v1/stream/ticket":
		h.streamTicketAPI(w, r, token)
	case "/api/v1/stream/sse":
		h.streamSSEAPI(w, r, token)
	case "/api/v1/stream":
		h.streamWSAPI(w, r, token)
	case "/api/v1/mcp", "/mcp":
		h.mcpAPI(w, r, token)
	case "/api/v1/signer/status":
		h.signerStatusAPI(w, r)
	case "/api/v1/execution/status":
		h.executionStatusAPI(w, r)
	case "/api/v1/execution/solana-devnet/rehearse":
		h.solanaDevnetRehearseAPI(w, r, token)
	case "/api/v1/execution/solana-mainnet/execute":
		h.solanaMainnetExecuteAPI(w, r, token)
	case "/api/v1/vaults":
		h.agentVaultsAPI(w, r)
	default:
		if strings.HasPrefix(r.URL.Path, "/api/v1/auth/sessions/") {
			h.activeSessionsAPI(w, r, token)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/auth/passkeys/") {
			h.passkeysAPI(w, r)
			return
		}
		if route := workspaceRoute(r.URL.Path); route != nil {
			route(h, w, r, token)
			return
		}
		if r.URL.Path == "/api/v1/mining" || strings.HasPrefix(r.URL.Path, "/api/v1/mining/") {
			h.wenMiningAPI(w, r, token)
			return
		}
		if !h.handleHubRoute(w, r, token) {
			writeError(w, 404, "unknown API operation")
		}
	}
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
			return httpapi.ProxyRateKey(r.Header, h.remoteTransport == "cloudflare")
		}
	}
	host := r.RemoteAddr
	if parsed, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && parsed != "" {
		host = parsed
	}
	return "ip:" + httpapi.RateIP(host)
}

// The caller holds one authentication slot until session publication.
func (h *HTTPHandler) admitPassword(w http.ResponseWriter, r *http.Request, backoffKey string) bool {
	if okRate, wait := h.allowRateWait(r, "auth-login", 8); !okRate {
		h.store.RecordSecurityAudit(r.Context(), "auth.login.rate_limited", h.ratePeerKey(r), r.URL.Path, "denied", "")
		h.writeRateLimitError(w, wait)
		return false
	}
	if r.Context().Value(privateIPCKey{}) != true {
		if okBackoff, wait := h.loginBackoff.AllowKeyWait(h.store.now(), backoffKey); !okBackoff {
			h.store.RecordSecurityAudit(r.Context(), "auth.login.backoff", h.ratePeerKey(r), r.URL.Path, "denied", "")
			h.writeRateLimitError(w, wait)
			return false
		}
	}
	return h.acquireAuthSlot(w)
}

func (h *HTTPHandler) acquireAuthSlot(w http.ResponseWriter) bool {
	select {
	case h.authSlots <- struct{}{}:
		return true
	default:
		writeError(w, 429, "authentication is busy; retry shortly")
		return false
	}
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
	h.setCookie(w, r, token, int(auth.Lifetime(h.store.SessionAutoLockMinutes(r.Context())).Seconds()))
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
	case http.MethodPut:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			IdleMinutes  *int `json:"idleMinutes"`
			Expected     *int `json:"expectedIdleMinutes"`
			ConfirmNever bool `json:"confirmNever"`
		}
		const limit = 1024
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil || httpapi.StrictJSONBounded(body, &in, limit) != nil || in.IdleMinutes == nil || in.Expected == nil || (*in.IdleMinutes == 0) != in.ConfirmNever {
			writeError(w, 400, "Review the session auto-lock duration and confirm before disabling it")
			return
		}
		saved, err := h.store.sessions.SetReviewedMinutes(r.Context(), h.store.db, *in.IdleMinutes, h.store.now().Unix(), in.Expected)
		if errors.Is(err, auth.ErrLockChanged) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		h.setCookie(w, r, token, int(auth.Lifetime(saved).Seconds()))
	default:
		writeError(w, 405, "method not allowed")
		return
	}
	idle, remaining := h.store.SessionLockInfo(r.Context(), token)
	writeJSON(w, 200, map[string]any{"idleMinutes": idle, "remainingSec": remaining})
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
	return uid == os.Getuid() || (allowRoot && uid == 0) ||
		(h.instanceOwnerUID > 0 && uid == h.instanceOwnerUID) ||
		(h.store != nil && h.store.custodyOwnerUID > 0 && uid == h.store.custodyOwnerUID)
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
		scanner.Scan() // Skip the /proc/net/tcp{,6} header.
		for scanner.Scan() {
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
	return httpapi.RequireMutation(w, r, h.origins, false)
}
func (h *HTTPHandler) binaryMutation(w http.ResponseWriter, r *http.Request) bool {
	return httpapi.RequireMutation(w, r, h.origins, true)
}

func (h *HTTPHandler) csrf(w http.ResponseWriter, r *http.Request, token string) bool {
	if !h.store.VerifyCSRF(r.Header.Get("X-CSRF-Token"), token) {
		writeError(w, 403, "CSRF token required")
		return false
	}
	return true
}

// Password, passkey and unclaimed restore use the same local peer gate.
func (h *HTTPHandler) requireOwnerPeer(w http.ResponseWriter, r *http.Request) bool {
	if h.instanceLocation != "local" || h.checkLoopbackPeerUID(r, false) {
		return true
	}
	writeError(w, http.StatusForbidden, "Local OS owner access required")
	return false
}

func (h *HTTPHandler) session(r *http.Request) string {
	if h.sessionMode(r) == "cookie" {
		for _, name := range []string{hostSessionCookie, sessionCookie} {
			if cookie, err := r.Cookie(name); err == nil && cookie.Value != "" {
				return cookie.Value
			}
		}
		return ""
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}
func (h *HTTPHandler) setCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	if h.sessionMode(r) != "cookie" {
		return
	}
	cookie := http.Cookie{Name: hostSessionCookie, Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode}
	http.SetCookie(w, &cookie)
	if maxAge < 0 {
		// Also expire the old API-scoped cookie, with the same transport policy.
		cookie.Name, cookie.Value, cookie.Path, cookie.MaxAge = sessionCookie, "", "/api/", -1
		http.SetCookie(w, &cookie)
	}
}
func (h *HTTPHandler) sessionMode(r *http.Request) string {
	if r.TLS != nil || (h.publicHost != "" && r.Host == h.publicHost) {
		return "cookie"
	}
	return "bearer"
}

// Preserve the route's media policy and reject unauthorized writes before reading a body.
func (h *HTTPHandler) decodeMutation(w http.ResponseWriter, r *http.Request, token string, requireJSON bool, limit int64, dst any) bool {
	return h.v2Mutation(w, r, token, requireJSON) && httpapi.DecodeStrictJSON(w, r, limit, dst)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	return httpapi.DecodeStrictJSON(w, r, 16*1024, value)
}

// writeInputResult is for validated commands whose domain errors are safe to return.
func writeInputResult(w http.ResponseWriter, status int, value any, err error) {
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, status, value)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	httpapi.WriteJSON(w, status, value)
}
func writeError(w http.ResponseWriter, status int, message string) {
	httpapi.WriteError(w, status, message)
}
