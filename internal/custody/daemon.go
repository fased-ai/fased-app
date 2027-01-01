package custody

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/miningcompat"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// SocketServer exposes ONLY typed custody operations over <dataDir>/signer-vault/app.sock
// (or an explicit runtime socket path) guarded by OS SO_PEERCRED UID verification.
// Raw private keys are NEVER exposed across IPC.
type SocketServer struct {
	svc             *Service
	sockPath        string
	allowedPeerUID  int
	isOwnerSocket   bool
	listener        net.Listener
	httpSrv         *http.Server
	mu              sync.Mutex
	bootstrapMu     sync.Mutex
	restoreMu       sync.Mutex
	lastRestoreID   string
	lastRestoreMeta CustodyBackupMeta
	bootstrapFails  int
	closed          bool
}

// StartSocketServer starts the isolated Unix socket custody server inside signer-vault/ for the current UID.
func StartSocketServer(svc *Service) (*SocketServer, error) {
	return StartSocketServerAt(svc, "", os.Getuid(), 0o600)
}

// StartSocketServerAt starts the isolated app-facing Unix socket custody server at sockPath, enforcing
// OS peer UID verification (SO_PEERCRED on Linux), socket file permissions, and in-signer owner proofs
// for privileged operations.
func StartSocketServerAt(svc *Service, sockPath string, allowedPeerUID int, mode os.FileMode) (*SocketServer, error) {
	return startSocketServer(svc, sockPath, allowedPeerUID, mode, -1, false)
}

// StartSocketServerAtWithGroup starts the isolated app-facing Unix socket custody server and,
// when socketGID >= 0, assigns group ownership on the runtime parent dir (when owned by the
// signer process) and socket file before setting permissions and serving.
func StartSocketServerAtWithGroup(svc *Service, sockPath string, allowedPeerUID int, mode os.FileMode, socketGID int) (*SocketServer, error) {
	return startSocketServer(svc, sockPath, allowedPeerUID, mode, socketGID, false)
}

// StartOwnerSocketServerAt starts a dedicated owner-only (0600) Unix socket for local/admin CLI operations
// including raw keypair import/export without direct SQLite file access.
func StartOwnerSocketServerAt(svc *Service, sockPath string, allowedPeerUID int, mode os.FileMode) (*SocketServer, error) {
	if mode == 0 {
		mode = 0o600
	}
	return startSocketServer(svc, sockPath, allowedPeerUID, mode, -1, true)
}

func startSocketServer(svc *Service, sockPath string, allowedPeerUID int, mode os.FileMode, socketGID int, isOwnerSocket bool) (*SocketServer, error) {
	if svc == nil {
		return nil, errors.New("custody service required")
	}
	targetSock := strings.TrimSpace(sockPath)
	if targetSock == "" {
		targetSock = defaultCustodyEndpoint(svc.dir, isOwnerSocket)
	}
	ln, actualEndpoint, err := listenCustodyTransportWithRole(targetSock, allowedPeerUID, mode, socketGID, isOwnerSocket)
	if err != nil {
		return nil, err
	}
	targetSock = actualEndpoint

	ss := &SocketServer{
		svc:            svc,
		sockPath:       targetSock,
		allowedPeerUID: allowedPeerUID,
		isOwnerSocket:  isOwnerSocket,
		listener:       ln,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/status", socketMethod(http.MethodGet, ss.handleStatus))
	mux.HandleFunc("/v1/global-freeze", ss.handleGlobalFreeze)
	mux.HandleFunc("/v1/vault/lock", ss.handleVaultLock)
	mux.HandleFunc("/v1/vault/unlock", socketMethod(http.MethodPost, ss.handleVaultUnlock))
	mux.HandleFunc("/v1/vault/idle-lock", socketMethod(http.MethodPut, ss.handleVaultIdleLock))
	mux.HandleFunc("/v1/vault/mainnet-live", socketMethod(http.MethodPut, ss.handleVaultMainnetLive))
	mux.HandleFunc("/v1/audit/verify", socketMethod(http.MethodPost, ss.handleVerifyAudit))
	mux.HandleFunc("/v1/owner/status", socketMethod(http.MethodGet, ss.handleOwnerStatus))
	mux.HandleFunc("/v1/owner/configure", socketMethod(http.MethodPost, ss.handleOwnerConfigure))
	mux.HandleFunc("/v1/owner/password/rotate", socketMethod(http.MethodPost, ss.handleOwnerRotatePassword))
	mux.HandleFunc("/v1/owner/authorize", socketMethod(http.MethodPost, ss.handleOwnerAuthorize))
	mux.HandleFunc("/v1/owner/batch-manifest", socketMethod(http.MethodPost, ss.handleOwnerBatchManifest))
	mux.HandleFunc("/v1/owner/passkeys", socketMethod(http.MethodGet, ss.handleOwnerPasskeys))
	mux.HandleFunc("/v1/owner/passkeys/", ss.handleOwnerPasskeySubroute)
	mux.HandleFunc("/v1/owner/protected-verify", ss.handleBundleCheck)
	mux.HandleFunc("/v1/owner/protected-backup", socketMethod(http.MethodPost, ss.handleOwnerCustodyBackup))
	mux.HandleFunc("/v1/owner/protected-restore", ss.handleOwnerCustodyRestore)
	if isOwnerSocket {
		mux.HandleFunc("/v1/owner/import-raw", socketMethod(http.MethodPost, ss.handleOwnerImportRaw))
	}
	mux.HandleFunc("/v1/wallets", socketMethod(http.MethodGet, ss.handleWallets))
	mux.HandleFunc("/v1/rpc/default", ss.handleDefaultRPC)
	mux.HandleFunc("/v1/rpc/default/accounts", socketMethod(http.MethodPost, ss.handleDefaultRPCAccounts))
	mux.HandleFunc("/v1/rpc/signatures", socketMethod(http.MethodPost, ss.handleRPCSignatures))
	mux.HandleFunc("/v1/rpc/tx-deltas", socketMethod(http.MethodPost, ss.handleRPCTxDeltas))
	mux.HandleFunc("/v1/wallets/create", socketMethod(http.MethodPost, ss.handleCreateWallet))
	mux.HandleFunc("/v1/wallets/cluster", socketMethod(http.MethodPost, ss.handleCreateWalletCluster))
	mux.HandleFunc("/v1/wallets/clusters/", socketMethod(http.MethodPost, ss.handleWalletClusterSubroute))
	mux.HandleFunc("/v1/wallets/attach", socketMethod(http.MethodPost, ss.handleAttachWallet))
	mux.HandleFunc("/v1/wallets/resolve", socketMethod(http.MethodPost, ss.handleResolveWallet))
	mux.HandleFunc("/v1/wallets/restore", socketMethod(http.MethodPost, ss.handleRestoreWallet))
	mux.HandleFunc("/v1/wallets/", ss.handleWalletSubroute)
	registerVenueKeys(mux, ss, "hyperliquid", ss.svc.ListHyperliquidAgentKeys, ss.svc.RegisterHyperliquidAgentKey, ss.svc.GenerateHyperliquidAgentKey,
		ss.requireHyperliquidKeyRegisterProof, ss.svc.DeleteHyperliquidAgentKey, ss.svc.UpdateHyperliquidAgentKeyPolicy, ss.handleHyperliquidSigning)
	registerVenueKeys(mux, ss, "lighter", ss.svc.ListLighterAPIKeys, ss.svc.RegisterLighterAPIKey, ss.svc.GenerateLighterAPIKey,
		ss.requireLighterKeyRegisterProof, ss.svc.DeleteLighterAPIKey, ss.svc.UpdateLighterAPIKeyPolicy, ss.handleLighterSigning)
	mux.HandleFunc("/v1/evm/rpc/default", ss.handleEVMDefaultRPC)
	mux.HandleFunc("/v1/evm/wallets", socketMethod(http.MethodGet, ss.handleEVMWallets))
	mux.HandleFunc("/v1/evm/wallets/create", socketMethod(http.MethodPost, ss.handleEVMCreateWallet))
	mux.HandleFunc("/v1/evm/wallets/attach", socketMethod(http.MethodPost, ss.handleEVMAttachWatch))
	mux.HandleFunc("/v1/evm/wallets/restore", socketMethod(http.MethodPost, ss.handleEVMRestoreWallet))
	mux.HandleFunc("/v1/evm/wallets/", ss.handleEVMWalletSubroute)
	mux.HandleFunc("/v1/mining/manifest", ss.handleMiningManifest)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mCtx, scope := withRPCRuntime(r.Context(), ss.svc.rpcRT)
		if raw := r.Header.Get("X-Fased-Mining-Credit-Limit"); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				http.Error(w, "invalid mining credit limit", http.StatusBadRequest)
				return
			}
			scope.limit = n
		}
		if raw := r.Header.Get("X-Fased-Mining-Request-Limit"); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || n <= 0 {
				http.Error(w, "invalid mining request limit", http.StatusBadRequest)
				return
			}
			scope.attemptLimit = n
		}
		mw := &rpcMeterResponseWriter{ResponseWriter: w, scope: scope}
		mux.ServeHTTP(mw, r.WithContext(mCtx))
	})

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      35 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}
	if pair := svc.cfg.paperPair; pair != nil {
		mux.HandleFunc("/v1/paper-authority", socketMethod(http.MethodGet, func(w http.ResponseWriter, r *http.Request) {
			sec, err := svc.SecurityStatus(r.Context())
			if err != nil {
				writeSockErr(w, err)
				return
			}
			sec.ProcessIsolated = true
			writeSockJSON(w, http.StatusOK, pairStatus{PID: os.Getpid(), Owner: isOwnerSocket, Generation: pair.epoch(), Security: sec})
		}))
	}
	guardPair(srv, svc.cfg.paperPair, allowedPeerUID)
	ss.httpSrv = srv
	go func() {
		_ = srv.Serve(ln)
	}()
	return ss, nil
}

func (s *SocketServer) SocketPath() string {
	if s == nil {
		return ""
	}
	return s.sockPath
}

func (s *SocketServer) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	var err error
	if s.httpSrv != nil {
		err = s.httpSrv.Shutdown(ctx)
	}
	if s.sockPath != "" {
		cleanupCustodyTransport(s.sockPath)
	}
	return err
}

// ProbeSocket verifies socket responsiveness using typed status IPC in dataDir.
func ProbeSocket(ctx context.Context, dataDir string) bool {
	ok, _ := ProbeSocketAt(ctx, DefaultAppEndpoint(dataDir))
	return ok
}

// ProbeSocketAt verifies socket responsiveness at an explicit custody transport endpoint.
func ProbeSocketAt(ctx context.Context, sockPath string) (bool, int) {
	tr := &http.Transport{
		DialContext: func(dCtx context.Context, _, _ string) (net.Conn, error) {
			cCtx, cancel := context.WithTimeout(dCtx, 2*time.Second)
			defer cancel()
			return dialCustodyTransport(cCtx, sockPath)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://fased-signer/v1/status", nil)
	if err != nil {
		return false, 0
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, 0
	}
	defer resp.Body.Close()
	var body struct {
		OK      bool `json:"ok"`
		Wallets int  `json:"wallets"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode == 200 && body.OK, body.Wallets
}

func socketErrCodeAndStatus(err error) (string, int) {
	switch {
	case errors.Is(err, ErrWalletNotFound):
		return "wallet_not_found", http.StatusNotFound
	case errors.Is(err, ErrReviewNotFound):
		return "review_not_found", http.StatusNotFound
	case errors.Is(err, ErrLedgerNotFound):
		return "ledger_not_found", http.StatusNotFound
	case errors.Is(err, ErrPolicyConflict):
		return "policy_conflict", http.StatusConflict
	case errors.Is(err, ErrAmbiguousState):
		return "ambiguous_state", http.StatusConflict
	case errors.Is(err, ErrWrongPassword):
		return "wrong_password", http.StatusForbidden
	case errors.Is(err, ErrRateLimited):
		return "rate_limited", http.StatusTooManyRequests
	case errors.Is(err, ErrOwnerAuthRequired):
		return "owner_auth_required", http.StatusForbidden
	case errors.Is(err, ErrTxTampered):
		return "tx_tampered", http.StatusForbidden
	case errors.Is(err, ErrRoleDenied):
		return "role_denied", http.StatusForbidden
	case errors.Is(err, ErrPolicyDenied):
		return "policy_denied", http.StatusForbidden
	case errors.Is(err, ErrVaultKeysIncomplete):
		return "vault_keys_incomplete", http.StatusConflict
	case errors.Is(err, ErrVaultRootIncluded):
		return "vault_root_included", http.StatusConflict
	case errors.Is(err, ErrVaultLocked):
		return "vault_locked", http.StatusLocked
	case errors.Is(err, ErrProtectedKEKUnavailable):
		return "protected_kek_unavailable", http.StatusServiceUnavailable
	default:
		return "bad_request", http.StatusBadRequest
	}
}

func writeSockJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeSockErr(w http.ResponseWriter, err error) {
	code, status := socketErrCodeAndStatus(err)
	writeSockJSON(w, status, map[string]string{
		"error": err.Error(),
		"code":  code,
	})
}

func socketVerb(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
	return false
}

func socketMethod(method string, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !socketVerb(w, r, method) {
			return
		}
		handler(w, r)
	}
}

func writeSockResult(w http.ResponseWriter, result any, err error) {
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, result)
}

func readSockBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := decodeSockBody(r, dst); err != nil {
		writeSockErr(w, err)
		return false
	}
	return true
}

func decodeSockBody(r *http.Request, dst any) error {
	const maxBody = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	defer clear(raw)
	if len(raw) > maxBody {
		return errors.New("signer request exceeds size limit")
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func (s *SocketServer) handleGlobalFreeze(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st, err := s.svc.GetGlobalFreeze(r.Context())
		writeSockResult(w, st, err)
	case http.MethodPost:
		var req struct {
			Active bool   `json:"active"`
			Reason string `json:"reason"`
			Actor  string `json:"actor"`
		}
		if !readSockBody(w, r, &req) {
			return
		}
		// Activating emergency freeze works immediately without step-up; clearing it MUST require owner proof.
		if !req.Active {
			if !s.requireOwnerProof(w, r, "unfreeze", "global") {
				return
			}
		}
		st, err := s.svc.SetGlobalFreeze(r.Context(), req.Active, req.Reason, req.Actor)
		writeSockResult(w, st, err)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleVaultLock(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st, err := s.svc.GetVaultLockStatus(r.Context())
		writeSockResult(w, st, err)
	case http.MethodPost:
		var req struct {
			Reason string `json:"reason"`
			Actor  string `json:"actor"`
		}
		if r.Body != nil {
			_ = decodeSockBody(r, &req)
		}
		st, err := s.svc.LockVault(r.Context(), req.Reason, req.Actor)
		writeSockResult(w, st, err)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleVaultUnlock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	ctx := r.Context()
	if proof := strings.TrimSpace(r.Header.Get(ownerProofHeader)); proof != "" {
		ctx = WithOwnerProof(ctx, proof)
	}
	st, err := s.svc.UnlockVault(ctx, req.Password)
	writeSockResult(w, st, err)
}

func (s *SocketServer) handleVaultIdleLock(w http.ResponseWriter, r *http.Request) {
	if !s.requireOwnerProof(w, r, "vault-policy", "*") {
		return
	}
	var req struct {
		IdleLockMinutes int    `json:"idleLockMinutes"`
		Actor           string `json:"actor"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	st, err := s.svc.SetIdleLockMinutes(r.Context(), req.IdleLockMinutes, req.Actor)
	writeSockResult(w, st, err)
}

func (s *SocketServer) handleVaultMainnetLive(w http.ResponseWriter, r *http.Request) {
	if !s.requireOwnerProof(w, r, "custody-mainnet-toggle", "*") {
		return
	}
	var req struct {
		Enabled bool   `json:"enabled"`
		Actor   string `json:"actor"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	sec, err := s.svc.SetMainnetLiveEnabled(r.Context(), req.Enabled, req.Actor)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	sec.ProcessIsolated = true
	sec.SocketPath = s.sockPath
	sec.AllowedPeerUID = s.allowedPeerUID
	writeSockJSON(w, http.StatusOK, sec)
}

func (s *SocketServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	sec, err := s.svc.SecurityStatus(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return
	}
	sec.ProcessIsolated = true
	sec.SocketPath = s.sockPath
	sec.AllowedPeerUID = s.allowedPeerUID
	writeSockJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"security":           sec,
		"auditChainCount":    sec.AuditCount,
		"auditChainVerified": sec.AuditAnchorValid,
	})
}

func (s *SocketServer) ownerAuthEnforced(ctx context.Context) (bool, error) {
	enrolled, err := s.svc.HasOwnerAuth(ctx)
	if err != nil {
		return false, err
	}
	hasPasskeys, pErr := s.svc.HasOwnerPasskeys(ctx)
	if pErr != nil {
		return false, pErr
	}
	return enrolled || hasPasskeys || s.svc.cfg.RequireOwnerAuth, nil
}

func (s *SocketServer) requireOwnerProof(w http.ResponseWriter, r *http.Request, action, walletID string) bool {
	return s.requireOwnerProofBound(w, r, action, walletID, "")
}

func (s *SocketServer) requireOwnerProofBound(w http.ResponseWriter, r *http.Request, action, walletID, bindingDigest string) bool {
	enforced, err := s.ownerAuthEnforced(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return false
	}
	if !enforced {
		return true
	}
	proof := strings.TrimSpace(r.Header.Get(ownerProofHeader))
	if err := s.svc.ConsumeOwnerProofBound(action, walletID, bindingDigest, proof); err != nil {
		writeSockErr(w, err)
		return false
	}
	return true
}

func (s *SocketServer) requireOwnerProofAnyWallet(w http.ResponseWriter, r *http.Request, action string, allowedWalletIDs ...string) bool {
	enforced, err := s.ownerAuthEnforced(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return false
	}
	if !enforced {
		return true
	}
	proof := strings.TrimSpace(r.Header.Get(ownerProofHeader))
	if err := s.svc.ConsumeOwnerProofAnyWallet(action, allowedWalletIDs, proof); err != nil {
		writeSockErr(w, err)
		return false
	}
	return true
}

func (s *SocketServer) requireHyperliquidKeyRegisterProof(w http.ResponseWriter, r *http.Request, req HyperliquidKeyRegisterRequest) bool {
	acctID, err := validateHyperliquidAccountID(req.AccountID)
	if err != nil {
		writeSockErr(w, err)
		return false
	}
	netName := strings.ToLower(strings.TrimSpace(req.Network))
	if netName != "mainnet" && netName != "testnet" {
		writeSockErr(w, fmt.Errorf("%w: hyperliquid network must be testnet or mainnet", ErrPolicyDenied))
		return false
	}
	exists, err := s.svc.HasHyperliquidAgentKey(r.Context(), acctID)
	if err != nil {
		writeSockErr(w, err)
		return false
	}
	if exists {
		return s.requireOwnerProof(w, r, "hyperliquid-key", acctID)
	}
	return s.requireOwnerProofAnyWallet(w, r, "hyperliquid-key", acctID, "register:"+netName)
}

func (s *SocketServer) handleOwnerPasskeys(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.ListOwnerPasskeys(r.Context())
	writeSockResult(w, map[string]any{"passkeys": list}, err)
}

func (s *SocketServer) handleOwnerPasskeySubroute(w http.ResponseWriter, r *http.Request) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/owner/passkeys/"), "/")
	switch rel {
	case "register/begin":
		if !socketVerb(w, r, http.MethodPost) {
			return
		}
		if !s.requireOwnerProof(w, r, "passkey-register", "*") {
			return
		}
		var req struct {
			RPID   string `json:"rpId"`
			Origin string `json:"origin"`
			Label  string `json:"label"`
		}
		if !readSockBody(w, r, &req) {
			return
		}
		opts, err := s.svc.BeginPasskeyRegistration(r.Context(), req.RPID, req.Origin, req.Label)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		s.svc.MarkPasskeyRegisterChallengeAuthorized(opts.Challenge)
		writeSockJSON(w, http.StatusOK, opts)
	case "register/finish":
		var req PasskeyRegisterFinishRequest
		if !socketVerb(w, r, http.MethodPost) || !readSockBody(w, r, &req) {
			return
		}
		if strings.TrimSpace(r.Header.Get(ownerProofHeader)) != "" || !s.svc.hasAuthorizedPasskeyRegisterChallenge(req.Challenge) {
			if !s.requireOwnerProof(w, r, "passkey-register", "*") {
				return
			}
		}
		pk, err := s.svc.FinishPasskeyRegistration(r.Context(), req)
		writeSockResult(w, pk, err)
	case "assert/begin":
		var req struct {
			RPID          string `json:"rpId"`
			Origin        string `json:"origin"`
			Action        string `json:"action"`
			WalletID      string `json:"walletId"`
			BindingDigest string `json:"bindingDigest"`
		}
		if !socketVerb(w, r, http.MethodPost) || !readSockBody(w, r, &req) {
			return
		}
		opts, err := s.svc.BeginPasskeyAssertion(r.Context(), req.RPID, req.Origin, req.Action, req.WalletID, req.BindingDigest)
		writeSockResult(w, opts, err)
	case "assert/finish":
		var req PasskeyAssertFinishRequest
		if !socketVerb(w, r, http.MethodPost) || !readSockBody(w, r, &req) {
			return
		}
		proof, exp, act, wid, bindingDigest, err := s.svc.FinishPasskeyAssertion(r.Context(), req)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{
			"proof":         proof,
			"expiresAt":     exp.UTC().Unix(),
			"action":        act,
			"walletId":      wid,
			"bindingDigest": bindingDigest,
		})
	default:
		if r.Method != http.MethodDelete || strings.Contains(rel, "/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		credID, err := url.PathUnescape(rel)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "passkey-delete", "*") {
			return
		}
		deleted, err := s.svc.DeleteOwnerPasskey(r.Context(), credID)
		writeSockResult(w, map[string]bool{"deleted": deleted}, err)
	}
}

func (s *SocketServer) handleOwnerStatus(w http.ResponseWriter, r *http.Request) {
	has, err := s.svc.HasOwnerAuth(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return
	}
	hasPasskeys, err := s.svc.HasOwnerPasskeys(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]bool{
		"hasOwnerAuth": has,
		"hasPasskeys":  hasPasskeys,
		"enforced":     has || hasPasskeys || s.svc.cfg.RequireOwnerAuth,
	})
}

func (s *SocketServer) handleOwnerRotatePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	if err := s.svc.RotateOwnerPassword(r.Context(), req.CurrentPassword, req.NewPassword); err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]bool{"ok": true, "rotated": true})
}

func (s *SocketServer) handleOwnerConfigure(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password       string `json:"password"`
		BootstrapToken string `json:"bootstrapToken,omitempty"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	tokenFile := ""
	consumeBootstrap := false
	if !s.isOwnerSocket && s.svc.cfg.RequireOwnerAuth {
		tokenFile = strings.TrimSpace(s.svc.cfg.OwnerBootstrapTokenFile)
		provided := strings.TrimSpace(req.BootstrapToken)
		if tokenFile == "" || provided == "" {
			writeSockErr(w, fmt.Errorf("%w: owner enrollment must use owner socket when --require-owner-auth is enforced", ErrOwnerAuthRequired))
			return
		}
		s.bootstrapMu.Lock()
		defer s.bootstrapMu.Unlock()

		has, hErr := s.svc.HasOwnerAuth(r.Context())
		if hErr != nil {
			writeSockErr(w, hErr)
			return
		}
		if has {
			_ = os.Remove(tokenFile)
			writeSockErr(w, fmt.Errorf("%w: signer owner authorization already configured", ErrOwnerAuthRequired))
			return
		}
		raw, rErr := readPrivateRegularFile(tokenFile, 256)
		if rErr != nil {
			writeSockErr(w, fmt.Errorf("%w: owner bootstrap token unavailable", ErrOwnerAuthRequired))
			return
		}
		expected := strings.TrimSpace(string(raw))
		clear(raw)
		if len(expected) < 32 {
			_ = os.Remove(tokenFile)
			writeSockErr(w, fmt.Errorf("%w: invalid owner bootstrap token", ErrOwnerAuthRequired))
			return
		}
		if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			s.bootstrapFails++
			if s.bootstrapFails >= 5 {
				_ = os.Remove(tokenFile)
			}
			writeSockErr(w, fmt.Errorf("%w: invalid owner bootstrap token", ErrOwnerAuthRequired))
			return
		}
		consumeBootstrap = true
	}
	if err := s.svc.ConfigureOwnerAuth(r.Context(), req.Password); err != nil {
		if consumeBootstrap && errors.Is(err, ErrOwnerAuthRequired) {
			_ = os.Remove(tokenFile)
		}
		writeSockErr(w, err)
		return
	}
	if consumeBootstrap {
		_ = os.Remove(tokenFile)
	}
	writeSockJSON(w, http.StatusOK, map[string]bool{"ok": true, "hasOwnerAuth": true})
}

func (s *SocketServer) handleOwnerAuthorize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password      string `json:"password"`
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	proof, exp, err := s.svc.AuthorizeOwnerActionBound(r.Context(), req.Password, req.Action, req.WalletID, req.BindingDigest)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{
		"proof":         proof,
		"bindingDigest": req.BindingDigest,
		"expiresAt":     exp.UTC().Unix(),
	})
}

func (s *SocketServer) handleOwnerBatchManifest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Actor string              `json:"actor"`
		Items []BatchManifestItem `json:"items"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	digest, err := s.svc.RegisterBatchManifest(r.Context(), req.Actor, req.Items)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]string{
		"bindingDigest": digest,
	})
}

func (s *SocketServer) handleOwnerImportRaw(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FilePath      string `json:"filePath"`
		Name          string `json:"name"`
		Role          string `json:"role"`
		PrimaryRPCURL string `json:"primaryRpcUrl"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	wallet, err := s.svc.ImportSolanaKeypairFile(r.Context(), req.FilePath, req.Name, req.Role, req.PrimaryRPCURL)
	writeSockResult(w, wallet, err)
}

func (s *SocketServer) handleVerifyAudit(w http.ResponseWriter, r *http.Request) {
	count, err := s.svc.VerifyAuditChain(r.Context())
	writeSockResult(w, map[string]any{"count": count, "verified": true}, err)
}

func (s *SocketServer) handleWallets(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("page") {
		s.handleWalletPage(w, r)
		return
	}
	list, err := s.svc.ListWallets(r.Context())
	writeSockResult(w, list, err)
}

func (s *SocketServer) handleCreateWallet(w http.ResponseWriter, r *http.Request) {
	var req NativeWalletCreateOptions
	if !readSockBody(w, r, &req) {
		return
	}
	wallet, err := s.svc.CreateNativeWalletWithOptions(r.Context(), req)
	writeSockResult(w, map[string]any{"wallet": wallet}, err)
}

func (s *SocketServer) handleCreateWalletCluster(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NamePrefix    string                 `json:"namePrefix"`
		Count         int                    `json:"count"`
		Role          string                 `json:"role"`
		PrimaryRPCURL string                 `json:"primaryRpcUrl"`
		Policy        *ClusterPolicyTemplate `json:"policy,omitempty"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	var tmpl []ClusterPolicyTemplate
	if req.Policy != nil && (req.Policy.MaxPerTxLamports > 0 || req.Policy.MaxDailyLamports > 0 || strings.TrimSpace(req.Policy.ApprovalMode) != "") {
		cleanRole := strings.ToLower(strings.TrimSpace(req.Role))
		if !ValidRole(cleanRole) || cleanRole == RoleWatch {
			writeSockErr(w, errors.New("wallet role must be agent, trading, vault, or mining"))
			return
		}
		baseline := DefaultBaselinePolicy(cleanRole)
		cand, pErr := ApplyClusterPolicyTemplate(cleanRole, *req.Policy)
		if pErr != nil {
			writeSockErr(w, pErr)
			return
		}
		if !IsPolicyTighterOrEqual(baseline, cand) {
			if !s.requireOwnerProof(w, r, "wallet-create", "*") {
				return
			}
		}
		tmpl = []ClusterPolicyTemplate{*req.Policy}
	}
	rootID, wallets, err := s.svc.CreateNativeWalletCluster(r.Context(), req.NamePrefix, req.Count, req.Role, req.PrimaryRPCURL, tmpl...)
	writeSockResult(w, map[string]any{"rootId": rootID, "wallets": wallets}, err)
}

func (s *SocketServer) handleWalletClusterSubroute(w http.ResponseWriter, r *http.Request) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/wallets/clusters/"), "/")
	if rel == "import-recovery" || rel == "preview-recovery" {
		action := "restore"
		if rel == "preview-recovery" {
			action = "restore-preview"
		}
		if !s.requireOwnerProof(w, r, action, "*") {
			return
		}
		var req struct {
			Operation     string          `json:"operation"`
			Archive       json.RawMessage `json:"archive"`
			Passphrase    string          `json:"passphrase"`
			NamePrefix    string          `json:"namePrefix"`
			Count         int             `json:"count"`
			Role          string          `json:"role"`
			PrimaryRPCURL string          `json:"primaryRpcUrl"`
		}
		if !readSockBody(w, r, &req) {
			return
		}
		if rel == "preview-recovery" {
			rows, err := s.svc.PreviewEncryptedHDRootRecovery(r.Context(), req.Archive, req.Passphrase)
			writeSockResult(w, rows, err)
			return
		}
		var receipt *recoveryReceipt
		if r.URL.Query().Get("pages") == "1" {
			receipt = &recoveryReceipt{}
		}
		rootID, wallets, err := s.svc.importHDRoot(WithHDOperation(r.Context(), req.Operation), req.Archive, req.Passphrase, req.NamePrefix, req.PrimaryRPCURL, receipt != nil, receipt)
		if receipt != nil {
			writeSockResult(w, receipt, err)
		} else {
			writeSockResult(w, map[string]any{"rootId": rootID, "wallets": wallets}, err)
		}
		return
	}
	parts := strings.Split(rel, "/")
	if len(parts) != 2 || parts[0] == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	hdRootID, err := url.PathUnescape(parts[0])
	if err != nil {
		writeSockErr(w, err)
		return
	}
	switch parts[1] {
	case "derive":
		var req struct {
			Name          string                 `json:"name"`
			Role          string                 `json:"role"`
			PrimaryRPCURL string                 `json:"primaryRpcUrl"`
			Policy        *ClusterPolicyTemplate `json:"policy,omitempty"`
		}
		if !readSockBody(w, r, &req) {
			return
		}
		var tmpl []ClusterPolicyTemplate
		if req.Policy != nil && (req.Policy.MaxPerTxLamports > 0 || req.Policy.MaxDailyLamports > 0 || strings.TrimSpace(req.Policy.ApprovalMode) != "") {
			cleanRole := strings.ToLower(strings.TrimSpace(req.Role))
			if !ValidRole(cleanRole) || cleanRole == RoleWatch {
				writeSockErr(w, errors.New("wallet role must be agent, trading, vault, or mining"))
				return
			}
			baseline := DefaultBaselinePolicy(cleanRole)
			cand, pErr := ApplyClusterPolicyTemplate(cleanRole, *req.Policy)
			if pErr != nil {
				writeSockErr(w, pErr)
				return
			}
			if !IsPolicyTighterOrEqual(baseline, cand) {
				if !s.requireOwnerProof(w, r, "wallet-create", "*") {
					return
				}
			}
			tmpl = []ClusterPolicyTemplate{*req.Policy}
		}
		wp, err := s.svc.DeriveNextClusterWallet(r.Context(), hdRootID, req.Name, req.Role, req.PrimaryRPCURL, tmpl...)
		writeSockResult(w, wp, err)
	case "export-recovery":
		var req struct {
			Passphrase string `json:"passphrase"`
			Actor      string `json:"actor"`
		}
		if !readSockBody(w, r, &req) || !s.requireOwnerProof(w, r, "backup", hdRootID) {
			return
		}
		archive, fp, err := s.svc.ExportEncryptedHDRootRecovery(r.Context(), hdRootID, req.Passphrase, req.Actor)
		writeSockResult(w, map[string]any{"archive": json.RawMessage(archive), "fingerprint": fp}, err)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// Both venues use the same key lifecycle. Keep registration checks and
// signature policies typed and specific to the venue.
func registerVenueKeys[K, R, P any](mux *http.ServeMux, s *SocketServer, venue string,
	list func(context.Context) ([]K, error), register, generate func(context.Context, R) (K, error),
	check func(http.ResponseWriter, *http.Request, R) bool, remove func(context.Context, string) (bool, error),
	change func(context.Context, string, P) (K, error), sign func(http.ResponseWriter, *http.Request, string, string)) {
	path, action := "/v1/"+venue+"/keys", venue+"-key"
	create := func(w http.ResponseWriter, r *http.Request, apply func(context.Context, R) (K, error)) {
		var req R
		if readSockBody(w, r, &req) && check(w, r, req) {
			pub, err := apply(r.Context(), req)
			writeSockResult(w, pub, err)
		}
	}
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			keys, err := list(r.Context())
			writeSockResult(w, map[string]any{"keys": keys}, err)
		case http.MethodPost:
			create(w, r, register)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc(path+"/", func(w http.ResponseWriter, r *http.Request) {
		rel := strings.Trim(strings.TrimPrefix(r.URL.Path, path+"/"), "/")
		if rel == "generate" {
			if socketVerb(w, r, http.MethodPost) {
				create(w, r, generate)
			}
			return
		}
		id, op, sub := strings.Cut(rel, "/")
		if id == "" || strings.Contains(op, "/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		account, err := url.PathUnescape(id)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		switch {
		case !sub:
			if socketVerb(w, r, http.MethodDelete) && s.requireOwnerProof(w, r, action, account) {
				deleted, err := remove(r.Context(), account)
				writeSockResult(w, map[string]bool{"deleted": deleted}, err)
			}
		case op == "policy" && r.Method == http.MethodPatch:
			var req P
			if readSockBody(w, r, &req) && s.requireOwnerProof(w, r, action, account) {
				pub, err := change(r.Context(), account, req)
				writeSockResult(w, pub, err)
			}
		case r.Method == http.MethodPost:
			sign(w, r, account, op)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

type hlIntent[T any] struct {
	Intent T                             `json:"intent"`
	Policy venuecrypto.HyperliquidPolicy `json:"policy"`
}
type hlOrder[T any] struct {
	hlIntent[T]
	SyncLeverage *venuecrypto.HyperliquidUpdateLeverageIntent `json:"syncLeverage,omitempty"`
}

func signHLOrder[T any](w http.ResponseWriter, ctx context.Context, id string, req hlOrder[T], sign func(context.Context, string, T, venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error)) {
	var sync *HyperliquidLeverageSync
	if req.SyncLeverage != nil {
		sync = &HyperliquidLeverageSync{Intent: *req.SyncLeverage}
		ctx = WithHyperliquidLeverageSync(ctx, sync)
	}
	out, err := sign(ctx, id, req.Intent, req.Policy)
	writeSockResult(w, hlSignedWithLeverageResp{HyperliquidSignedAction: out, SignedLeverage: hlSignedLeverageOrNil(sync)}, err)
}

func serveHLCancel[T any](w http.ResponseWriter, r *http.Request, id string, sign func(context.Context, string, T, venuecrypto.HyperliquidPolicy) (venuecrypto.HyperliquidSignedAction, error)) {
	var req hlIntent[T]
	if readSockBody(w, r, &req) {
		out, err := sign(r.Context(), id, req.Intent, req.Policy)
		writeSockResult(w, out, err)
	}
}

func (s *SocketServer) checkHLProof(w http.ResponseWriter, r *http.Request, id, action string, nonce uint64, digest string) bool {
	if nonce == 0 {
		writeSockErr(w, fmt.Errorf("%w: explicit nonce required for step-up bound Hyperliquid %s signing", ErrPolicyDenied, action))
		return false
	}
	return s.requireOwnerProofBound(w, r, "hyperliquid-sign", id, digest)
}

func (s *SocketServer) handleHyperliquidSigning(w http.ResponseWriter, r *http.Request, accountID, op string) {
	switch op {
	case "sign-order":
		var req hlOrder[venuecrypto.HyperliquidOrderIntent]
		if !readSockBody(w, r, &req) {
			return
		}
		needStepUp, err := s.svc.RequiresHyperliquidOrderStepUp(r.Context(), accountID, req.Intent)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp && !s.checkHLProof(w, r, accountID, "order", req.Intent.Nonce,
			HyperliquidOrderProofDigestWithLeverageSync(accountID, req.Intent, req.Policy, req.SyncLeverage)) {
			return
		}
		signHLOrder(w, r.Context(), accountID, req, s.svc.SignHyperliquidOrder)
	case "sign-modify":
		var req hlIntent[venuecrypto.HyperliquidModifyIntent]
		if !readSockBody(w, r, &req) {
			return
		}
		needStepUp, err := s.svc.RequiresHyperliquidOrderStepUp(r.Context(), accountID, req.Intent.Order)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp && !s.checkHLProof(w, r, accountID, "modify", req.Intent.Order.Nonce,
			HyperliquidModifyProofDigest(accountID, req.Intent, req.Policy)) {
			return
		}
		out, err := s.svc.SignHyperliquidModify(r.Context(), accountID, req.Intent, req.Policy)
		writeSockResult(w, out, err)
	case "sign-cancel":
		serveHLCancel(w, r, accountID, s.svc.SignHyperliquidCancel)
	case "sign-leverage":
		var req hlIntent[venuecrypto.HyperliquidUpdateLeverageIntent]
		if !readSockBody(w, r, &req) {
			return
		}
		if enforced, eErr := s.ownerAuthEnforced(r.Context()); eErr != nil {
			writeSockErr(w, eErr)
			return
		} else if enforced && req.Intent.Nonce == 0 {
			writeSockErr(w, fmt.Errorf("%w: explicit nonce required for step-up bound Hyperliquid leverage signing", ErrPolicyDenied))
			return
		}
		levDigest := HyperliquidLeverageProofDigest(accountID, req.Intent, req.Policy)
		if !s.requireOwnerProofBound(w, r, "hyperliquid-sign", accountID, levDigest) {
			return
		}
		out, err := s.svc.SignHyperliquidUpdateLeverage(r.Context(), accountID, req.Intent, req.Policy)
		writeSockResult(w, out, err)
	case "sign-batch-order":
		var req hlOrder[venuecrypto.HyperliquidBatchOrderIntent]
		if !readSockBody(w, r, &req) {
			return
		}
		totalNotional, _, sumErr := EffectiveHyperliquidBatchOrderNotional(req.Intent.Grouping, req.Intent.Orders)
		if sumErr != nil {
			writeSockErr(w, sumErr)
			return
		}
		needStepUp, err := s.svc.RequiresHyperliquidNotionalStepUp(r.Context(), accountID, totalNotional)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp && !s.checkHLProof(w, r, accountID, "batch order", req.Intent.Nonce,
			HyperliquidBatchOrderProofDigestWithLeverageSync(accountID, req.Intent, req.Policy, req.SyncLeverage)) {
			return
		}
		signHLOrder(w, r.Context(), accountID, req, s.svc.SignHyperliquidBatchOrder)
	case "sign-batch-modify":
		var req hlIntent[venuecrypto.HyperliquidBatchModifyIntent]
		if !readSockBody(w, r, &req) {
			return
		}
		totalNotional, sumErr := SumHyperliquidBatchModifyNotional(req.Intent.Modifies)
		if sumErr != nil {
			writeSockErr(w, sumErr)
			return
		}
		needStepUp, err := s.svc.RequiresHyperliquidNotionalStepUp(r.Context(), accountID, totalNotional)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp && !s.checkHLProof(w, r, accountID, "batch modify", req.Intent.Nonce,
			HyperliquidBatchModifyProofDigest(accountID, req.Intent, req.Policy)) {
			return
		}
		out, err := s.svc.SignHyperliquidBatchModify(r.Context(), accountID, req.Intent, req.Policy)
		writeSockResult(w, out, err)
	case "sign-batch-cancel":
		serveHLCancel(w, r, accountID, s.svc.SignHyperliquidBatchCancel)
	case "sign-isolated-margin":
		var req hlIntent[venuecrypto.HyperliquidUpdateIsolatedMarginIntent]
		if !readSockBody(w, r, &req) {
			return
		}
		if enforced, eErr := s.ownerAuthEnforced(r.Context()); eErr != nil {
			writeSockErr(w, eErr)
			return
		} else if enforced && req.Intent.Nonce == 0 {
			writeSockErr(w, fmt.Errorf("%w: explicit nonce required for step-up bound Hyperliquid isolated margin signing", ErrPolicyDenied))
			return
		}
		isoDigest := HyperliquidIsolatedMarginProofDigest(accountID, req.Intent, req.Policy)
		if !s.requireOwnerProofBound(w, r, "hyperliquid-sign", accountID, isoDigest) {
			return
		}
		out, err := s.svc.SignHyperliquidUpdateIsolatedMargin(r.Context(), accountID, req.Intent, req.Policy)
		writeSockResult(w, out, err)
	case "sign-twap-order":
		var req hlOrder[venuecrypto.HyperliquidTwapOrderIntent]
		if !readSockBody(w, r, &req) {
			return
		}
		verifiedMid, mErr := s.svc.ResolveHyperliquidVerifiedMid(r.Context(), accountID, firstStr(req.Intent.Network, req.Policy.Network), req.Intent.Asset, req.Intent.AssetIndex, req.Intent.ReferenceMarkPrice)
		if mErr != nil {
			writeSockErr(w, mErr)
			return
		}
		notional, nErr := venuecrypto.ComputeNotionalMicroUSD(req.Intent.ReferenceMarkPrice, req.Intent.Size)
		if nErr != nil {
			writeSockErr(w, fmt.Errorf("%w: invalid twap notional: %v", ErrPolicyDenied, nErr))
			return
		}
		if vm := strings.TrimSpace(verifiedMid); vm != "" {
			vmNotional, vmErr := venuecrypto.ComputeNotionalMicroUSD(vm, req.Intent.Size)
			if vmErr != nil {
				writeSockErr(w, fmt.Errorf("%w: invalid twap mid notional: %v", ErrPolicyDenied, vmErr))
				return
			}
			if vmNotional > notional {
				notional = vmNotional
			}
		}
		needStepUp, err := s.svc.RequiresHyperliquidNotionalStepUp(r.Context(), accountID, notional)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp && !s.checkHLProof(w, r, accountID, "twap", req.Intent.Nonce,
			HyperliquidTwapOrderProofDigestWithLeverageSync(accountID, req.Intent, req.Policy, req.SyncLeverage)) {
			return
		}
		signHLOrder(w, r.Context(), accountID, req, s.svc.SignHyperliquidTwapOrder)
	case "sign-twap-cancel":
		serveHLCancel(w, r, accountID, s.svc.SignHyperliquidTwapCancel)
	case "sign-schedule-cancel":
		serveHLCancel(w, r, accountID, s.svc.SignHyperliquidScheduleCancel)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *SocketServer) handleAttachWallet(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Custody       string `json:"custody"`
		Name          string `json:"name"`
		Role          string `json:"role"`
		PublicKey     string `json:"publicKey"`
		PrimaryRPCURL string `json:"primaryRpcUrl"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	wallet, err := s.svc.AttachExternalWallet(r.Context(), req.Custody, req.Name, req.Role, req.PublicKey, req.PrimaryRPCURL)
	writeSockResult(w, wallet, err)
}

func (s *SocketServer) handleResolveWallet(w http.ResponseWriter, r *http.Request) {
	var sel WalletSelector
	if !readSockBody(w, r, &sel) {
		return
	}
	wallet, err := s.svc.ResolveWallet(r.Context(), sel)
	writeSockResult(w, wallet, err)
}

func (s *SocketServer) handleRestoreWallet(w http.ResponseWriter, r *http.Request) {
	if !s.requireOwnerProof(w, r, "restore", "*") {
		return
	}
	var req struct {
		Archive       json.RawMessage `json:"archive"`
		Passphrase    string          `json:"passphrase"`
		Name          string          `json:"name"`
		Role          string          `json:"role"`
		PrimaryRPCURL string          `json:"primaryRpcUrl"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	wallet, err := s.svc.ImportEncryptedRecovery(r.Context(), req.Archive, req.Passphrase, req.Name, req.Role, req.PrimaryRPCURL)
	writeSockResult(w, wallet, err)
}

func (s *SocketServer) handleWalletSubroute(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/v1/wallets/")
	parts := strings.Split(rel, "/")
	if len(parts) == 0 || parts[0] == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	walletID, err := url.PathUnescape(parts[0])
	if err != nil {
		writeSockErr(w, err)
		return
	}

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			wp, err := s.svc.GetWallet(r.Context(), walletID)
			writeSockResult(w, wp, err)
		case http.MethodPatch:
			var req struct {
				Name  string `json:"name"`
				Actor string `json:"actor"`
			}
			if !readSockBody(w, r, &req) {
				return
			}
			wp, err := s.svc.RenameWallet(r.Context(), walletID, req.Name, req.Actor)
			writeSockResult(w, wp, err)
		case http.MethodDelete:
			digest := r.URL.Query().Get("removalDigest")
			if !s.requireOwnerProofBound(w, r, "delete", walletID, digest) {
				return
			}
			deleted, err := s.svc.DeleteWallet(WithRemovalDigest(r.Context(), digest), walletID)
			writeSockResult(w, map[string]bool{"deleted": deleted}, err)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	switch parts[1] {
	case "policy":
		var req struct {
			Policy             WalletPolicy       `json:"policy"`
			Connections        *WalletConnections `json:"connections,omitempty"`
			ConfirmLoosen      bool               `json:"confirmLoosen"`
			PolicyAcknowledged bool               `json:"policyAcknowledged"`
			ExpectedPolicyHash string             `json:"expectedPolicyHash"`
			Actor              string             `json:"actor"`
		}
		if !socketVerb(w, r, http.MethodPut) || !readSockBody(w, r, &req) {
			return
		}
		loosen := req.ConfirmLoosen || req.PolicyAcknowledged
		cur, gErr := s.svc.GetWallet(r.Context(), walletID)
		if gErr != nil {
			writeSockErr(w, gErr)
			return
		}
		if digest := PolicyProof(cur, req.Policy, req.Connections); digest != "" && !s.requireOwnerProofBound(w, r, "policy", walletID, digest) {
			return
		}
		if req.Connections != nil {
			wp, err := s.svc.UpdatePolicyAndConnections(r.Context(), walletID, req.Policy, *req.Connections, loosen, req.ExpectedPolicyHash, req.Actor)
			writeSockResult(w, wp, err)
			return
		}
		wp, err := s.svc.UpdatePolicy(r.Context(), walletID, req.Policy, loosen, req.ExpectedPolicyHash, req.Actor)
		writeSockResult(w, wp, err)
	case "freeze":
		var req struct {
			Frozen bool   `json:"frozen"`
			Reason string `json:"reason"`
			Actor  string `json:"actor"`
		}
		if !socketVerb(w, r, http.MethodPost) || !readSockBody(w, r, &req) {
			return
		}
		if !req.Frozen {
			proof := strings.TrimSpace(r.Header.Get(ownerProofHeader))
			clusterUnfreezeOK := strings.TrimSpace(req.Actor) == "owner-cluster" &&
				s.svc.VerifyReusableOwnerProof("unfreeze-cluster", "*", proof) == nil
			if !clusterUnfreezeOK && !s.requireOwnerProof(w, r, "unfreeze", walletID) {
				return
			}
		}
		wp, err := s.svc.SetFreeze(r.Context(), walletID, req.Frozen, req.Reason, req.Actor)
		writeSockResult(w, wp, err)
	case "connections":
		var req struct {
			Connections WalletConnections `json:"connections"`
			Actor       string            `json:"actor"`
		}
		if !socketVerb(w, r, http.MethodPut) || !readSockBody(w, r, &req) {
			return
		}
		if !s.requireOwnerProof(w, r, "connections", walletID) {
			return
		}
		wp, err := s.svc.UpdateConnections(r.Context(), walletID, req.Connections, req.Actor)
		writeSockResult(w, wp, err)
	case "rpc":
		var req struct {
			PrimaryURL  string `json:"primaryUrl"`
			FallbackURL string `json:"fallbackUrl"`
			Actor       string `json:"actor"`
		}
		if !socketVerb(w, r, http.MethodPut) || !readSockBody(w, r, &req) {
			return
		}
		if !s.requireOwnerProof(w, r, "rpc", walletID) {
			return
		}
		wp, err := s.svc.SetWalletRPC(r.Context(), walletID, req.PrimaryURL, req.FallbackURL, req.Actor)
		writeSockResult(w, wp, err)
	case "balance":
		if !socketVerb(w, r, http.MethodGet) {
			return
		}
		ctx := r.Context()
		if r.URL.Query().Get("removal") == "1" {
			ctx = ForRemovalBalance(ctx)
		}
		bal, err := s.svc.FetchBalance(ctx, walletID)
		writeSockResult(w, bal, err)
	case "closable-tokens":
		if !socketVerb(w, r, http.MethodGet) {
			return
		}
		toks, err := s.svc.FetchClosableTokenAccounts(r.Context(), walletID)
		writeSockResult(w, map[string]any{"tokens": toks}, err)
	case "rpc-accounts":
		if !socketVerb(w, r, http.MethodPost) {
			return
		}
		var req struct {
			Addrs     []string `json:"addrs"`
			DataSlice *struct {
				Offset int `json:"offset"`
				Length int `json:"length"`
			} `json:"dataSlice,omitempty"`
		}
		if !readSockBody(w, r, &req) {
			return
		}
		var (
			out WalletAccountsRPCResult
			err error
		)
		if req.DataSlice != nil && req.DataSlice.Offset >= 0 && req.DataSlice.Length > 0 {
			out, err = s.svc.ReadWalletAccountsSlicedRPC(r.Context(), walletID, req.Addrs, req.DataSlice.Offset, req.DataSlice.Length)
		} else {
			out, err = s.svc.ReadWalletAccountsRPC(r.Context(), walletID, req.Addrs)
		}
		writeSockResult(w, out, err)
	case "rpc-blockhash":
		if !socketVerb(w, r, http.MethodPost) {
			return
		}
		bh, lvh, err := s.svc.ReadWalletRecentBlockhashRPC(r.Context(), walletID)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{
			"blockhash":            Base58Encode(bh[:]),
			"lastValidBlockHeight": lvh,
		})
	case "activity":
		if !socketVerb(w, r, http.MethodGet) {
			return
		}
		revs, led, aud, err := s.svc.ListActivity(r.Context(), walletID)
		writeSockResult(w, map[string]any{"reviews": revs, "ledger": led, "audit": aud}, err)
	case "history":
		if r.Method == http.MethodPost {
			var req struct {
				Limit     int      `json:"limit"`
				BeforeSig string   `json:"before"`
				SkipSigs  []string `json:"skipSigs"`
			}
			if !readSockBody(w, r, &req) {
				return
			}
			limit := req.Limit
			if limit <= 0 {
				limit = 50
			}
			if limit > 100 {
				limit = 100
			}
			if len(req.SkipSigs) > 10_000 {
				req.SkipSigs = req.SkipSigs[:10_000]
			}
			txs, err := s.svc.FetchWalletHistoryPageFiltered(r.Context(), walletID, limit, req.BeforeSig, req.SkipSigs)
			writeSockResult(w, map[string]any{"transactions": txs}, err)
			return
		}
		if !socketVerb(w, r, http.MethodGet) {
			return
		}
		beforeSig := strings.TrimSpace(r.URL.Query().Get("before"))
		rawLim := strings.TrimSpace(r.URL.Query().Get("limit"))
		if strings.TrimSpace(r.URL.Query().Get("cached")) == "1" {
			lim := 200
			if rawLim != "" {
				if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 500 {
					lim = n
				}
			}
			txs, err := s.svc.ListCachedWalletHistory(r.Context(), walletID, lim)
			writeSockResult(w, map[string]any{"transactions": txs}, err)
			return
		}
		if beforeSig != "" {
			limit := 50
			if rawLim != "" {
				if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 100 {
					limit = n
				}
			}
			txs, err := s.svc.FetchWalletHistoryPage(r.Context(), walletID, limit, beforeSig)
			writeSockResult(w, map[string]any{"transactions": txs}, err)
			return
		}
		limit := 15
		if rawLim != "" {
			if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 100 {
				limit = n
			}
		}
		var (
			txs []OnchainTxRecord
			err error
		)
		if limit > 20 || strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("page")), "1") {
			txs, err = s.svc.FetchWalletHistoryPage(r.Context(), walletID, limit, "")
		} else {
			txs, err = s.svc.FetchWalletHistory(r.Context(), walletID, limit)
		}
		writeSockResult(w, map[string]any{"transactions": txs}, err)
	case "sweep":
		if len(parts) == 3 && parts[2] == "plan" && r.Method == http.MethodPost {
			plan, err := s.svc.PlanWalletSweep(r.Context(), walletID)
			writeSockResult(w, plan, err)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	case "backup":
		var req struct {
			Passphrase string `json:"passphrase"`
			Actor      string `json:"actor"`
		}
		if !socketVerb(w, r, http.MethodPost) || !readSockBody(w, r, &req) {
			return
		}
		if !s.requireOwnerProof(w, r, "backup", walletID) {
			return
		}
		archive, fp, err := s.svc.ExportEncryptedRecovery(r.Context(), walletID, req.Passphrase, req.Actor)
		writeSockResult(w, map[string]any{"archive": json.RawMessage(archive), "fingerprint": fp}, err)
	case "reviews":
		if len(parts) == 3 && parts[2] == "prepare" && r.Method == http.MethodPost {
			var req PrepareReviewRequest
			if !readSockBody(w, r, &req) {
				return
			}
			if normalizeMiningOp(req.Operation) == MiningOpCommit && r.Header.Get(miningcompat.Header) != strconv.Itoa(miningcompat.Protocol) {
				writeSockErr(w, fmt.Errorf("%w: incompatible mining client, update Fased before committing", ErrPolicyDenied))
				return
			}
			req.WalletID = walletID
			rev, err := s.svc.PrepareReview(r.Context(), req)
			writeSockResult(w, rev, err)
			return
		}
		if len(parts) == 3 && r.Method == http.MethodGet {
			revID, err := url.PathUnescape(parts[2])
			if err != nil {
				writeSockErr(w, err)
				return
			}
			rev, err := s.svc.GetReview(r.Context(), walletID, revID)
			writeSockResult(w, rev, err)
			return
		}
		if len(parts) == 4 && r.Method == http.MethodPost {
			revID, err := url.PathUnescape(parts[2])
			if err != nil {
				writeSockErr(w, err)
				return
			}
			switch parts[3] {
			case "execute":
				var req struct {
					Actor string `json:"actor"`
				}
				_ = decodeSockBody(r, &req)
				// Manual reviews, vault wallets, and owner/manual-trade executions MUST carry
				// an in-signer owner proof. Only reviews immutably prepared as bounded-auto bot/agent
				// transactions whose actor, connections hash, skill grant, and signer-computed USD
				// ceilings all verify proceed without interactive owner proof.
				needOwnerProof := true
				txDigest := ""
				var loadedRev *WalletReview
				var loadedWallet *WalletPublic
				if rev, rErr := s.svc.GetReview(r.Context(), walletID, revID); rErr == nil {
					if rev.Operation == MiningOpCommit && r.Header.Get(miningcompat.Header) != strconv.Itoa(miningcompat.Protocol) {
						writeSockErr(w, fmt.Errorf("%w: incompatible mining client, update Fased before committing", ErrPolicyDenied))
						return
					}
					revCopy := rev
					loadedRev = &revCopy
					txDigest = rev.TxDigest
					if wPub, wErr := s.svc.GetWallet(r.Context(), walletID); wErr == nil {
						wCopy := wPub
						loadedWallet = &wCopy
						if rev.IsBotOrAuto {
							if allowTradeAutoExecution(wPub, rev, req.Actor) || allowMiningAutonomousExecution(wPub, rev, req.Actor) || s.svc.AllowAutoSweepExecution(r.Context(), wPub, rev, req.Actor) {
								needOwnerProof = false
							}
						} else if AllowInteractiveAutoExecution(wPub, rev, req.Actor) {
							needOwnerProof = false
						}
					}
				}
				if needOwnerProof {
					proof := strings.TrimSpace(r.Header.Get(ownerProofHeader))
					actorClean := strings.TrimSpace(req.Actor)
					altProofOK := false
					if loadedRev != nil && proof != "" {
						batchDestSafe := func() bool {
							if loadedRev.AllowBridgeDeposit || loadedRev.PanicEvacuate {
								return false
							}
							dest := strings.TrimSpace(loadedRev.Destination)
							if dest == "" {
								return false
							}
							return s.svc.IsOwnedWalletAddress(r.Context(), dest) ||
								(loadedWallet != nil && slices.Contains(loadedWallet.Policy.Destinations, dest))
						}
						switch {
						case actorClean == "batch-disperse" && loadedRev.Operation == "solana.batchNativeTransfer":
							altProofOK = !loadedRev.AllowBridgeDeposit && !loadedRev.PanicEvacuate &&
								s.svc.ConsumeBatchManifestOwnerProof(proof, actorClean, walletID, revID, loadedRev.Operation, txDigest) == nil
						case actorClean == "batch-disperse" && loadedRev.Operation == "solana.nativeTransfer":
							altProofOK = batchDestSafe() &&
								s.svc.ConsumeBatchManifestOwnerProof(proof, actorClean, walletID, revID, loadedRev.Operation, txDigest) == nil
						case actorClean == "batch-consolidate" && (loadedRev.Operation == "solana.nativeTransfer" || loadedRev.Operation == "solana.splTransferChecked"):
							altProofOK = batchDestSafe() &&
								s.svc.ConsumeBatchManifestOwnerProof(proof, actorClean, walletID, revID, loadedRev.Operation, txDigest) == nil
						case actorClean == "rent-reclaim" && (loadedRev.Operation == "solana.closeTokenAccount" || loadedRev.Operation == "solana.batchCloseTokenAccount"):
							altProofOK = batchDestSafe() &&
								s.svc.ConsumeBatchManifestOwnerProof(proof, actorClean, walletID, revID, loadedRev.Operation, txDigest) == nil
						case actorClean == "rent-reclaim" && loadedRev.Operation == "solana.burnAndCloseTokenAccount":
							// Vault wallets NEVER allow burnAndCloseTokenAccount under execute-batch;
							// they require a per-tx digest-bound "execute" owner proof.
							altProofOK = loadedWallet != nil && loadedWallet.Role != RoleVault && batchDestSafe() &&
								s.svc.ConsumeBatchManifestOwnerProof(proof, actorClean, walletID, revID, loadedRev.Operation, txDigest) == nil
						case actorClean == "batch-swap" && loadedRev.Operation == "jupiter.swap":
							altProofOK = !loadedRev.AllowBridgeDeposit && !loadedRev.PanicEvacuate &&
								s.svc.ConsumeBatchManifestOwnerProof(proof, actorClean, walletID, revID, loadedRev.Operation, txDigest) == nil
						case loadedRev.Operation == "jupiter.triggerV1" && (actorClean == "owner:jupiter-trigger-v1-create" || actorClean == "owner:jupiter-trigger-v1-cancel"):
							altProofOK = txDigest != "" && s.svc.ConsumeOwnerProofBound("trigger-order", walletID, txDigest, proof) == nil
						case loadedRev.Operation == "jupiter.recurringV1" && (actorClean == "owner:jupiter-recurring-v1-create" || actorClean == "owner:jupiter-recurring-v1-cancel"):
							altProofOK = txDigest != "" && s.svc.ConsumeOwnerProofBound("trigger-order", walletID, txDigest, proof) == nil
						case actorClean == "owner" && (loadedRev.Operation == MiningOpClaim || loadedRev.Operation == MiningOpClaimSat || loadedRev.Operation == MiningOpClaimBtc || loadedRev.Operation == MiningOpClaimSatBatch || loadedRev.Operation == MiningOpClaimBtcBatch || loadedRev.Operation == MiningOpReclaimLp || loadedRev.Operation == MiningOpCloseNonce):
							altProofOK = s.svc.VerifyReusableOwnerProof("mining-claim-all", walletID, proof) == nil
						}
					}
					if !altProofOK && !s.requireOwnerProofBound(w, r, "execute", walletID, txDigest) {
						return
					}
				}
				entry, err := s.svc.ExecuteNativeReview(r.Context(), walletID, revID, req.Actor)
				writeSockResult(w, entry, err)
				return
			case "submit-signed":
				var req struct {
					SignedTxBase64 string `json:"signedTxBase64"`
					Actor          string `json:"actor"`
				}
				if !readSockBody(w, r, &req) {
					return
				}
				entry, err := s.svc.SubmitHardwareSignedReview(r.Context(), walletID, revID, req.SignedTxBase64, req.Actor)
				writeSockResult(w, entry, err)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	case "ledger":
		if len(parts) == 2 && r.Method == http.MethodGet {
			limit := 200
			if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
				if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 1000 {
					limit = n
				}
			}
			var beforeCreatedAt int64
			if rawTS := strings.TrimSpace(r.URL.Query().Get("beforeCreatedAt")); rawTS != "" {
				if ts, pErr := strconv.ParseInt(rawTS, 10, 64); pErr == nil && ts > 0 {
					beforeCreatedAt = ts
				}
			}
			beforeID := strings.TrimSpace(r.URL.Query().Get("beforeId"))
			entries, err := s.svc.ListLedgerEntries(r.Context(), walletID, limit, beforeCreatedAt, beforeID)
			writeSockResult(w, map[string]any{"entries": entries}, err)
			return
		}
		if len(parts) == 3 && parts[2] == "reconcile-pending" && r.Method == http.MethodPost {
			entries, err := s.svc.ReconcileWalletPending(r.Context(), walletID)
			writeSockResult(w, map[string]any{"entries": entries}, err)
			return
		}
		if len(parts) == 4 && parts[3] == "reconcile" && r.Method == http.MethodPost {
			entryID, err := url.PathUnescape(parts[2])
			if err != nil {
				writeSockErr(w, err)
				return
			}
			entry, err := s.svc.ReconcileLedgerEntry(r.Context(), walletID, entryID)
			writeSockResult(w, entry, err)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *SocketServer) handleDefaultRPC(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st, err := s.svc.GetDefaultRPC(r.Context())
		writeSockResult(w, st, err)
	case http.MethodPut:
		var req struct {
			PrimaryURL  string `json:"primaryUrl"`
			FallbackURL string `json:"fallbackUrl"`
			Actor       string `json:"actor"`
		}
		if !readSockBody(w, r, &req) || !s.requireOwnerProof(w, r, "rpc", "default") {
			return
		}
		st, err := s.svc.SetDefaultRPC(r.Context(), req.PrimaryURL, req.FallbackURL, req.Actor)
		writeSockResult(w, st, err)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleDefaultRPCAccounts(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Addrs     []string `json:"addrs"`
		DataSlice *struct {
			Offset int `json:"offset"`
			Length int `json:"length"`
		} `json:"dataSlice,omitempty"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	off, length := -1, 0
	if req.DataSlice != nil && req.DataSlice.Offset >= 0 && req.DataSlice.Length > 0 {
		off = req.DataSlice.Offset
		length = req.DataSlice.Length
	}
	out, err := s.svc.ReadDefaultSolanaAccountsSlicedRPC(r.Context(), req.Addrs, off, length)
	writeSockResult(w, out, err)
}

func (s *SocketServer) handleRPCSignatures(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WalletID string `json:"walletId"`
		Cluster  string `json:"cluster"`
		Addr     string `json:"addr"`
		Limit    int    `json:"limit"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	out, err := s.svc.ReadWalletAddressSignaturesRPC(r.Context(), req.WalletID, req.Cluster, req.Addr, req.Limit)
	writeSockResult(w, map[string]any{"signatures": out}, err)
}

func (s *SocketServer) handleRPCTxDeltas(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WalletID    string `json:"walletId"`
		Cluster     string `json:"cluster"`
		TxSignature string `json:"txSignature"`
		OwnerPubkey string `json:"ownerPubkey"`
	}
	if !readSockBody(w, r, &req) {
		return
	}
	out, err := s.svc.ReadWalletTxBalanceDeltasRPC(r.Context(), req.WalletID, req.Cluster, req.TxSignature, req.OwnerPubkey)
	writeSockResult(w, out, err)
}

func (s *SocketServer) handleMiningManifest(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if q := r.URL.Query(); q.Has("walletId") {
			writeSockJSON(w, http.StatusOK, map[string]bool{"verified": s.svc.VerifyMiningWallet(r.Context(), q.Get("walletId"), q.Get("digest"))})
			return
		}
		vm, err := s.svc.GetVerifiedMiningManifest(r.Context())
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"manifest": vm})
	case http.MethodPost:
		var req struct {
			RawEnvelope json.RawMessage `json:"rawEnvelope"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		vm, err := s.svc.SetVerifiedMiningManifest(r.Context(), req.RawEnvelope)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, vm)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

type rpcMeterResponseWriter struct {
	http.ResponseWriter
	scope       *rpcMeterScope
	wroteHeader bool
}

func (rw *rpcMeterResponseWriter) stampHeaders() {
	if rw.wroteHeader || rw.scope == nil {
		return
	}
	rw.wroteHeader = true
	if c := rw.scope.credits.Load(); c > 0 {
		rw.Header().Set("X-Fased-RPC-Credits", strconv.FormatInt(c, 10))
		rw.Header().Set("X-Fased-RPC-Attempts", strconv.FormatInt(rw.scope.attempts.Load(), 10))
		rw.Header().Set("X-Fased-RPC-Helius-Attempts", strconv.FormatInt(rw.scope.heliusAttempts.Load(), 10))
		rw.Header().Set("X-Fased-RPC-Retries", strconv.FormatInt(rw.scope.retries.Load(), 10))
		helius := rw.scope.helius.Load()
		rw.Header().Set("X-Fased-RPC-Helius-Credits", strconv.FormatInt(helius, 10))
		if helius > 0 {
			rw.Header().Set("X-Fased-RPC-Helius", "1")
		}
	}
}

func (rw *rpcMeterResponseWriter) WriteHeader(code int) {
	rw.stampHeaders()
	rw.ResponseWriter.WriteHeader(code)
}

func (s *SocketServer) handleOwnerCustodyBackup(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))
	var req struct {
		ExcludeVaultKeys bool   `json:"excludeVaultKeys,omitempty"`
		Actor            string `json:"actor,omitempty"`
	}
	if err := decodeSockBody(r, &req); err != nil && !errors.Is(err, io.EOF) {
		writeSockErr(w, err)
		return
	}
	if !s.requireOwnerProof(w, r, "system-backup", "*") {
		return
	}
	// Stage snapshot into a 0600 temp file so we can return any vault-locked/error status cleanly before headers flush.
	tmp, err := os.CreateTemp(s.svc.dir, ".sock-backup-*.sqlite")
	if err != nil {
		writeSockErr(w, err)
		return
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	_ = tmp.Chmod(0o600)

	bundle, err := s.svc.ExportCustodyBackup(r.Context(), tmp, CustodyBackupOptions{ExcludeVaultKeys: req.ExcludeVaultKeys}, req.Actor)
	closeErr := tmp.Close()
	if err != nil {
		if bundle.SealedKey != nil {
			clear(bundle.SealedKey)
		}
		writeSockErr(w, err)
		return
	}
	defer clear(bundle.SealedKey)
	if closeErr != nil {
		writeSockErr(w, closeErr)
		return
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := writeCustodyWireHeader(w, custodyWireHeader{
		SealedKey: bundle.SealedKey,
		Meta:      bundle.Meta,
	}); err != nil {
		return
	}
	buf := make([]byte, 32*1024)
	_, _ = io.CopyBuffer(w, f, buf)
}

func (s *SocketServer) handleOwnerCustodyRestore(w http.ResponseWriter, r *http.Request) {
	id := r.Header.Get(restoreIDHeader)
	if len(id) > 64 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Serialize the read-only receipt lookup with commit, including a client
	// disconnect while the signer is still completing the restore.
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	if r.Method == http.MethodGet {
		if id == "" || id != s.lastRestoreID {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": s.lastRestoreMeta})
		return
	}
	if !socketVerb(w, r, http.MethodPost) {
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Minute))

	// Allow unauthenticated restore ONLY on a brand-new empty signer with zero owner auth & zero keys (first-run onboarding).
	if !s.svc.isFreshEmptyCustody(r.Context()) {
		if !s.requireOwnerProof(w, r, "system-restore", "*") {
			return
		}
	}

	hdr, err := readCustodyWireHeader(r.Body)
	if err != nil {
		writeSockErr(w, fmt.Errorf("invalid custody restore header: %w", err))
		return
	}
	defer clear(hdr.SealedKey)
	meta, err := s.svc.RestoreCustodyBackup(r.Context(), r.Body, hdr.SealedKey, hdr.Actor)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	s.lastRestoreID, s.lastRestoreMeta = id, meta
	writeSockJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": meta})
}

func (rw *rpcMeterResponseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

func (rw *rpcMeterResponseWriter) Write(p []byte) (int, error) {
	rw.stampHeaders()
	return rw.ResponseWriter.Write(p)
}
