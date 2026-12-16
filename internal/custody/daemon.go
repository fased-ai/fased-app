package custody

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/fased-ai/fased-app/internal/miningcompat"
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

	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

// SocketServer exposes ONLY typed custody operations over <dataDir>/signer-vault/app.sock
// (or an explicit runtime socket path) guarded by OS SO_PEERCRED UID verification.
// Raw private keys are NEVER exposed across IPC.
type SocketServer struct {
	svc            *Service
	sockPath       string
	allowedPeerUID int
	isOwnerSocket  bool
	listener       net.Listener
	httpSrv        *http.Server
	mu             sync.Mutex
	bootstrapMu    sync.Mutex
	bootstrapFails int
	closed         bool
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
	mux.HandleFunc("/v1/status", ss.handleStatus)
	mux.HandleFunc("/v1/global-freeze", ss.handleGlobalFreeze)
	mux.HandleFunc("/v1/vault/lock", ss.handleVaultLock)
	mux.HandleFunc("/v1/vault/unlock", ss.handleVaultUnlock)
	mux.HandleFunc("/v1/vault/idle-lock", ss.handleVaultIdleLock)
	mux.HandleFunc("/v1/vault/mainnet-live", ss.handleVaultMainnetLive)
	mux.HandleFunc("/v1/audit/verify", ss.handleVerifyAudit)
	mux.HandleFunc("/v1/owner/status", ss.handleOwnerStatus)
	mux.HandleFunc("/v1/owner/configure", ss.handleOwnerConfigure)
	mux.HandleFunc("/v1/owner/password/rotate", ss.handleOwnerRotatePassword)
	mux.HandleFunc("/v1/owner/authorize", ss.handleOwnerAuthorize)
	mux.HandleFunc("/v1/owner/batch-manifest", ss.handleOwnerBatchManifest)
	mux.HandleFunc("/v1/owner/passkeys", ss.handleOwnerPasskeys)
	mux.HandleFunc("/v1/owner/passkeys/", ss.handleOwnerPasskeySubroute)
	mux.HandleFunc("/v1/owner/custody-backup", ss.handleOwnerCustodyBackup)
	mux.HandleFunc("/v1/owner/custody-restore", ss.handleOwnerCustodyRestore)
	if isOwnerSocket {
		mux.HandleFunc("/v1/owner/import-raw", ss.handleOwnerImportRaw)
		mux.HandleFunc("/v1/owner/export-raw", ss.handleOwnerExportRaw)
		mux.HandleFunc("/v1/owner/export-raw-key", ss.handleOwnerExportRawKey)
		mux.HandleFunc("/v1/owner/evm-export-raw-key", ss.handleOwnerEVMExportRawKey)
	}
	mux.HandleFunc("/v1/wallets", ss.handleWallets)
	mux.HandleFunc("/v1/rpc/default", ss.handleDefaultRPC)
	mux.HandleFunc("/v1/rpc/default/accounts", ss.handleDefaultRPCAccounts)
	mux.HandleFunc("/v1/rpc/signatures", ss.handleRPCSignatures)
	mux.HandleFunc("/v1/rpc/tx-deltas", ss.handleRPCTxDeltas)
	mux.HandleFunc("/v1/wallets/create", ss.handleCreateWallet)
	mux.HandleFunc("/v1/wallets/cluster", ss.handleCreateWalletCluster)
	mux.HandleFunc("/v1/wallets/clusters/", ss.handleWalletClusterSubroute)
	mux.HandleFunc("/v1/wallets/attach", ss.handleAttachWallet)
	mux.HandleFunc("/v1/wallets/resolve", ss.handleResolveWallet)
	mux.HandleFunc("/v1/wallets/restore", ss.handleRestoreWallet)
	mux.HandleFunc("/v1/wallets/", ss.handleWalletSubroute)
	mux.HandleFunc("/v1/hyperliquid/keys", ss.handleHyperliquidKeys)
	mux.HandleFunc("/v1/hyperliquid/keys/", ss.handleHyperliquidKeySubroute)
	mux.HandleFunc("/v1/lighter/keys", ss.handleLighterKeys)
	mux.HandleFunc("/v1/lighter/keys/", ss.handleLighterKeySubroute)
	mux.HandleFunc("/v1/evm/rpc/default", ss.handleEVMDefaultRPC)
	mux.HandleFunc("/v1/evm/wallets", ss.handleEVMWallets)
	mux.HandleFunc("/v1/evm/wallets/create", ss.handleEVMCreateWallet)
	mux.HandleFunc("/v1/evm/wallets/attach", ss.handleEVMAttachWatch)
	mux.HandleFunc("/v1/evm/wallets/restore", ss.handleEVMRestoreWallet)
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

func decodeSockBody(r *http.Request, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		return err
	}
	defer clear(raw)
	return json.Unmarshal(raw, dst)
}

func (s *SocketServer) handleGlobalFreeze(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st, err := s.svc.GetGlobalFreeze(r.Context())
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, st)
	case http.MethodPost:
		var req struct {
			Active bool   `json:"active"`
			Reason string `json:"reason"`
			Actor  string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		// Activating emergency freeze works immediately without step-up; clearing it MUST require owner proof.
		if !req.Active {
			if !s.requireOwnerProof(w, r, "unfreeze", "global") {
				return
			}
		}
		st, err := s.svc.SetGlobalFreeze(r.Context(), req.Active, req.Reason, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, st)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleVaultLock(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		st, err := s.svc.GetVaultLockStatus(r.Context())
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, st)
	case http.MethodPost:
		var req struct {
			Reason string `json:"reason"`
			Actor  string `json:"actor"`
		}
		if r.Body != nil {
			_ = decodeSockBody(r, &req)
		}
		st, err := s.svc.LockVault(r.Context(), req.Reason, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, st)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleVaultUnlock(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	ctx := r.Context()
	if proof := strings.TrimSpace(r.Header.Get(ownerProofHeader)); proof != "" {
		ctx = WithOwnerProof(ctx, proof)
	}
	st, err := s.svc.UnlockVault(ctx, req.Password)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, st)
}

func (s *SocketServer) handleVaultIdleLock(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.requireOwnerProof(w, r, "vault-policy", "*") {
		return
	}
	var req struct {
		IdleLockMinutes int    `json:"idleLockMinutes"`
		Actor           string `json:"actor"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	st, err := s.svc.SetIdleLockMinutes(r.Context(), req.IdleLockMinutes, req.Actor)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, st)
}

func (s *SocketServer) handleVaultMainnetLive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.requireOwnerProof(w, r, "custody-mainnet-toggle", "*") {
		return
	}
	var req struct {
		Enabled bool   `json:"enabled"`
		Actor   string `json:"actor"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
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
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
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
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	list, err := s.svc.ListOwnerPasskeys(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{"passkeys": list})
}

func (s *SocketServer) handleOwnerPasskeySubroute(w http.ResponseWriter, r *http.Request) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/owner/passkeys/"), "/")
	switch rel {
	case "register/begin":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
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
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req PasskeyRegisterFinishRequest
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if strings.TrimSpace(r.Header.Get(ownerProofHeader)) != "" || !s.svc.hasAuthorizedPasskeyRegisterChallenge(req.Challenge) {
			if !s.requireOwnerProof(w, r, "passkey-register", "*") {
				return
			}
		}
		pk, err := s.svc.FinishPasskeyRegistration(r.Context(), req)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, pk)
	case "assert/begin":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			RPID          string `json:"rpId"`
			Origin        string `json:"origin"`
			Action        string `json:"action"`
			WalletID      string `json:"walletId"`
			BindingDigest string `json:"bindingDigest"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		opts, err := s.svc.BeginPasskeyAssertion(r.Context(), req.RPID, req.Origin, req.Action, req.WalletID, req.BindingDigest)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, opts)
	case "assert/finish":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req PasskeyAssertFinishRequest
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]bool{"deleted": deleted})
	}
}

func (s *SocketServer) handleOwnerStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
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
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	if err := s.svc.RotateOwnerPassword(r.Context(), req.CurrentPassword, req.NewPassword); err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]bool{"ok": true, "rotated": true})
}

func (s *SocketServer) handleOwnerConfigure(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Password       string `json:"password"`
		BootstrapToken string `json:"bootstrapToken,omitempty"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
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
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Password      string `json:"password"`
		Action        string `json:"action"`
		WalletID      string `json:"walletId"`
		BindingDigest string `json:"bindingDigest"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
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
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Actor string              `json:"actor"`
		Items []BatchManifestItem `json:"items"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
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
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		FilePath      string `json:"filePath"`
		Name          string `json:"name"`
		Role          string `json:"role"`
		PrimaryRPCURL string `json:"primaryRpcUrl"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	wallet, err := s.svc.ImportSolanaKeypairFile(r.Context(), req.FilePath, req.Name, req.Role, req.PrimaryRPCURL)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, wallet)
}

func (s *SocketServer) handleOwnerExportRaw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.isOwnerSocket {
		writeSockErr(w, fmt.Errorf("%w: raw keypair file export requires Local owner socket", ErrOwnerAuthRequired))
		return
	}
	var req struct {
		WalletID                    string `json:"walletId"`
		OutputPath                  string `json:"outputPath"`
		AcknowledgeCustodyReduction bool   `json:"acknowledgeCustodyReduction"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	proof := strings.TrimSpace(r.Header.Get(ownerProofHeader))
	if err := s.svc.ConsumeOwnerProofBound("export-raw-key", req.WalletID, "", proof); err != nil {
		writeSockErr(w, err)
		return
	}
	if err := s.svc.ExportRawKeypairFile(r.Context(), req.WalletID, req.OutputPath, req.AcknowledgeCustodyReduction); err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{"output": req.OutputPath, "custodyReduced": true})
}

func (s *SocketServer) handleOwnerExportRawKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.isOwnerSocket {
		writeSockErr(w, fmt.Errorf("%w: raw key export requires Local owner socket", ErrOwnerAuthRequired))
		return
	}
	var req struct {
		WalletID                    string `json:"walletId"`
		AcknowledgeCustodyReduction bool   `json:"acknowledgeCustodyReduction"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	// ALWAYS verify an interactive single-use owner proof for raw key reveal even over owner.sock,
	// so a compromised local core process cannot silently export private keys without owner step-up.
	proof := strings.TrimSpace(r.Header.Get(ownerProofHeader))
	if err := s.svc.ConsumeOwnerProofBound("export-raw-key", req.WalletID, "", proof); err != nil {
		writeSockErr(w, err)
		return
	}
	out, err := s.svc.ExportRawKeyMaterial(r.Context(), req.WalletID, req.AcknowledgeCustodyReduction)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	defer clear(out.SolanaCLIJSON)
	w.Header().Set("Cache-Control", "no-store")
	writeSockJSON(w, http.StatusOK, out)
}

func (s *SocketServer) handleOwnerEVMExportRawKey(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.isOwnerSocket {
		writeSockErr(w, fmt.Errorf("%w: raw key export requires Local owner socket", ErrOwnerAuthRequired))
		return
	}
	var req struct {
		WalletID                    string `json:"walletId"`
		AcknowledgeCustodyReduction bool   `json:"acknowledgeCustodyReduction"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	proof := strings.TrimSpace(r.Header.Get(ownerProofHeader))
	if err := s.svc.ConsumeOwnerProofBound("export-raw-key", req.WalletID, "", proof); err != nil {
		writeSockErr(w, err)
		return
	}
	out, err := s.svc.ExportEVMRawPrivateKey(r.Context(), req.WalletID, req.AcknowledgeCustodyReduction)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeSockJSON(w, http.StatusOK, out)
}

func (s *SocketServer) handleVerifyAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	count, err := s.svc.VerifyAuditChain(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{"count": count, "verified": true})
}

func (s *SocketServer) handleWallets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	list, err := s.svc.ListWallets(r.Context())
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, list)
}

func (s *SocketServer) handleCreateWallet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req NativeWalletCreateOptions
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	wallet, err := s.svc.CreateNativeWalletWithOptions(r.Context(), req)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{"wallet": wallet})
}

func (s *SocketServer) handleCreateWalletCluster(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		NamePrefix    string                 `json:"namePrefix"`
		Count         int                    `json:"count"`
		Role          string                 `json:"role"`
		PrimaryRPCURL string                 `json:"primaryRpcUrl"`
		Policy        *ClusterPolicyTemplate `json:"policy,omitempty"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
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
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{"rootId": rootID, "wallets": wallets})
}

func (s *SocketServer) handleWalletClusterSubroute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/wallets/clusters/"), "/")
	if rel == "import-recovery" {
		if !s.requireOwnerProof(w, r, "restore", "*") {
			return
		}
		var req struct {
			Archive       json.RawMessage `json:"archive"`
			Passphrase    string          `json:"passphrase"`
			NamePrefix    string          `json:"namePrefix"`
			Count         int             `json:"count"`
			Role          string          `json:"role"`
			PrimaryRPCURL string          `json:"primaryRpcUrl"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		rootID, wallets, err := s.svc.ImportEncryptedHDRootRecovery(r.Context(), req.Archive, req.Passphrase, req.NamePrefix, req.Count, req.Role, req.PrimaryRPCURL)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"rootId": rootID, "wallets": wallets})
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
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, wp)
	case "export-recovery":
		var req struct {
			Passphrase string `json:"passphrase"`
			Actor      string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "backup", hdRootID) {
			return
		}
		archive, fp, err := s.svc.ExportEncryptedHDRootRecovery(r.Context(), hdRootID, req.Passphrase, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"archive": json.RawMessage(archive), "fingerprint": fp})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *SocketServer) handleHyperliquidKeys(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		keys, err := s.svc.ListHyperliquidAgentKeys(r.Context())
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"keys": keys})
	case http.MethodPost:
		var req HyperliquidKeyRegisterRequest
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireHyperliquidKeyRegisterProof(w, r, req) {
			return
		}
		pub, err := s.svc.RegisterHyperliquidAgentKey(r.Context(), req)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, pub)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleHyperliquidKeySubroute(w http.ResponseWriter, r *http.Request) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/hyperliquid/keys/"), "/")
	parts := strings.Split(rel, "/")
	if len(parts) == 0 || parts[0] == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if len(parts) == 1 && parts[0] == "generate" {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req HyperliquidKeyRegisterRequest
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireHyperliquidKeyRegisterProof(w, r, req) {
			return
		}
		pub, err := s.svc.GenerateHyperliquidAgentKey(r.Context(), req)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, pub)
		return
	}
	accountID, err := url.PathUnescape(parts[0])
	if err != nil {
		writeSockErr(w, err)
		return
	}
	if len(parts) == 1 {
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !s.requireOwnerProof(w, r, "hyperliquid-key", accountID) {
			return
		}
		deleted, err := s.svc.DeleteHyperliquidAgentKey(r.Context(), accountID)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"deleted": deleted})
		return
	}
	if len(parts) == 2 && parts[1] == "policy" && r.Method == http.MethodPatch {
		var req HyperliquidKeyPolicyUpdateRequest
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "hyperliquid-key", accountID) {
			return
		}
		pub, err := s.svc.UpdateHyperliquidAgentKeyPolicy(r.Context(), accountID, req)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, pub)
		return
	}
	if len(parts) != 2 || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch parts[1] {
	case "sign-order":
		var req struct {
			Intent       venuecrypto.HyperliquidOrderIntent           `json:"intent"`
			Policy       venuecrypto.HyperliquidPolicy                `json:"policy"`
			SyncLeverage *venuecrypto.HyperliquidUpdateLeverageIntent `json:"syncLeverage,omitempty"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		needStepUp, err := s.svc.RequiresHyperliquidOrderStepUp(r.Context(), accountID, req.Intent)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp {
			if req.Intent.Nonce == 0 {
				writeSockErr(w, fmt.Errorf("%w: explicit nonce required for step-up bound Hyperliquid order signing", ErrPolicyDenied))
				return
			}
			digest := HyperliquidOrderProofDigestWithLeverageSync(accountID, req.Intent, req.Policy, req.SyncLeverage)
			if !s.requireOwnerProofBound(w, r, "hyperliquid-sign", accountID, digest) {
				return
			}
		}
		callCtx := r.Context()
		var levSync *HyperliquidLeverageSync
		if req.SyncLeverage != nil {
			levSync = &HyperliquidLeverageSync{Intent: *req.SyncLeverage}
			callCtx = WithHyperliquidLeverageSync(callCtx, levSync)
		}
		out, err := s.svc.SignHyperliquidOrder(callCtx, accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, hlSignedWithLeverageResp{
			HyperliquidSignedAction: out,
			SignedLeverage:          hlSignedLeverageOrNil(levSync),
		})
	case "sign-modify":
		var req struct {
			Intent venuecrypto.HyperliquidModifyIntent `json:"intent"`
			Policy venuecrypto.HyperliquidPolicy       `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		needStepUp, err := s.svc.RequiresHyperliquidOrderStepUp(r.Context(), accountID, req.Intent.Order)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		if needStepUp {
			if req.Intent.Order.Nonce == 0 {
				writeSockErr(w, fmt.Errorf("%w: explicit nonce required for step-up bound Hyperliquid modify signing", ErrPolicyDenied))
				return
			}
			digest := HyperliquidModifyProofDigest(accountID, req.Intent, req.Policy)
			if !s.requireOwnerProofBound(w, r, "hyperliquid-sign", accountID, digest) {
				return
			}
		}
		out, err := s.svc.SignHyperliquidModify(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "sign-cancel":
		var req struct {
			Intent venuecrypto.HyperliquidCancelIntent `json:"intent"`
			Policy venuecrypto.HyperliquidPolicy       `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		out, err := s.svc.SignHyperliquidCancel(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "sign-leverage":
		var req struct {
			Intent venuecrypto.HyperliquidUpdateLeverageIntent `json:"intent"`
			Policy venuecrypto.HyperliquidPolicy               `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "sign-batch-order":
		var req struct {
			Intent       venuecrypto.HyperliquidBatchOrderIntent      `json:"intent"`
			Policy       venuecrypto.HyperliquidPolicy                `json:"policy"`
			SyncLeverage *venuecrypto.HyperliquidUpdateLeverageIntent `json:"syncLeverage,omitempty"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if needStepUp {
			if req.Intent.Nonce == 0 {
				writeSockErr(w, fmt.Errorf("%w: explicit nonce required for step-up bound Hyperliquid batch order signing", ErrPolicyDenied))
				return
			}
			digest := HyperliquidBatchOrderProofDigestWithLeverageSync(accountID, req.Intent, req.Policy, req.SyncLeverage)
			if !s.requireOwnerProofBound(w, r, "hyperliquid-sign", accountID, digest) {
				return
			}
		}
		callCtx := r.Context()
		var levSync *HyperliquidLeverageSync
		if req.SyncLeverage != nil {
			levSync = &HyperliquidLeverageSync{Intent: *req.SyncLeverage}
			callCtx = WithHyperliquidLeverageSync(callCtx, levSync)
		}
		out, err := s.svc.SignHyperliquidBatchOrder(callCtx, accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, hlSignedWithLeverageResp{
			HyperliquidSignedAction: out,
			SignedLeverage:          hlSignedLeverageOrNil(levSync),
		})
	case "sign-batch-modify":
		var req struct {
			Intent venuecrypto.HyperliquidBatchModifyIntent `json:"intent"`
			Policy venuecrypto.HyperliquidPolicy            `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if needStepUp {
			if req.Intent.Nonce == 0 {
				writeSockErr(w, fmt.Errorf("%w: explicit nonce required for step-up bound Hyperliquid batch modify signing", ErrPolicyDenied))
				return
			}
			digest := HyperliquidBatchModifyProofDigest(accountID, req.Intent, req.Policy)
			if !s.requireOwnerProofBound(w, r, "hyperliquid-sign", accountID, digest) {
				return
			}
		}
		out, err := s.svc.SignHyperliquidBatchModify(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "sign-batch-cancel":
		var req struct {
			Intent venuecrypto.HyperliquidBatchCancelIntent `json:"intent"`
			Policy venuecrypto.HyperliquidPolicy            `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		out, err := s.svc.SignHyperliquidBatchCancel(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "sign-isolated-margin":
		var req struct {
			Intent venuecrypto.HyperliquidUpdateIsolatedMarginIntent `json:"intent"`
			Policy venuecrypto.HyperliquidPolicy                     `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "sign-twap-order":
		var req struct {
			Intent       venuecrypto.HyperliquidTwapOrderIntent       `json:"intent"`
			Policy       venuecrypto.HyperliquidPolicy                `json:"policy"`
			SyncLeverage *venuecrypto.HyperliquidUpdateLeverageIntent `json:"syncLeverage,omitempty"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if needStepUp {
			if req.Intent.Nonce == 0 {
				writeSockErr(w, fmt.Errorf("%w: explicit nonce required for step-up bound Hyperliquid twap signing", ErrPolicyDenied))
				return
			}
			digest := HyperliquidTwapOrderProofDigestWithLeverageSync(accountID, req.Intent, req.Policy, req.SyncLeverage)
			if !s.requireOwnerProofBound(w, r, "hyperliquid-sign", accountID, digest) {
				return
			}
		}
		callCtx := r.Context()
		var levSync *HyperliquidLeverageSync
		if req.SyncLeverage != nil {
			levSync = &HyperliquidLeverageSync{Intent: *req.SyncLeverage}
			callCtx = WithHyperliquidLeverageSync(callCtx, levSync)
		}
		out, err := s.svc.SignHyperliquidTwapOrder(callCtx, accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, hlSignedWithLeverageResp{
			HyperliquidSignedAction: out,
			SignedLeverage:          hlSignedLeverageOrNil(levSync),
		})
	case "sign-twap-cancel":
		var req struct {
			Intent venuecrypto.HyperliquidTwapCancelIntent `json:"intent"`
			Policy venuecrypto.HyperliquidPolicy           `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		out, err := s.svc.SignHyperliquidTwapCancel(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "sign-schedule-cancel":
		var req struct {
			Intent venuecrypto.HyperliquidScheduleCancelIntent `json:"intent"`
			Policy venuecrypto.HyperliquidPolicy               `json:"policy"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		out, err := s.svc.SignHyperliquidScheduleCancel(r.Context(), accountID, req.Intent, req.Policy)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *SocketServer) handleAttachWallet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Custody       string `json:"custody"`
		Name          string `json:"name"`
		Role          string `json:"role"`
		PublicKey     string `json:"publicKey"`
		PrimaryRPCURL string `json:"primaryRpcUrl"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	wallet, err := s.svc.AttachExternalWallet(r.Context(), req.Custody, req.Name, req.Role, req.PublicKey, req.PrimaryRPCURL)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, wallet)
}

func (s *SocketServer) handleResolveWallet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var sel WalletSelector
	if err := decodeSockBody(r, &sel); err != nil {
		writeSockErr(w, err)
		return
	}
	wallet, err := s.svc.ResolveWallet(r.Context(), sel)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, wallet)
}

func (s *SocketServer) handleRestoreWallet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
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
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	wallet, err := s.svc.ImportEncryptedRecovery(r.Context(), req.Archive, req.Passphrase, req.Name, req.Role, req.PrimaryRPCURL)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, wallet)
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
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, wp)
		case http.MethodPatch:
			var req struct {
				Name  string `json:"name"`
				Actor string `json:"actor"`
			}
			if err := decodeSockBody(r, &req); err != nil {
				writeSockErr(w, err)
				return
			}
			wp, err := s.svc.RenameWallet(r.Context(), walletID, req.Name, req.Actor)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, wp)
		case http.MethodDelete:
			if !s.requireOwnerProof(w, r, "delete", walletID) {
				return
			}
			deleted, err := s.svc.DeleteWallet(r.Context(), walletID)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, map[string]bool{"deleted": deleted})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	switch parts[1] {
	case "policy":
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Policy             WalletPolicy       `json:"policy"`
			Connections        *WalletConnections `json:"connections,omitempty"`
			ConfirmLoosen      bool               `json:"confirmLoosen"`
			PolicyAcknowledged bool               `json:"policyAcknowledged"`
			ExpectedPolicyHash string             `json:"expectedPolicyHash"`
			Actor              string             `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		loosen := req.ConfirmLoosen || req.PolicyAcknowledged
		cur, gErr := s.svc.GetWallet(r.Context(), walletID)
		if gErr != nil {
			writeSockErr(w, gErr)
			return
		}
		if req.Connections != nil {
			nextPolicy := req.Policy
			nextPolicy.Role = cur.Role
			nextPolicy.Version = cur.Policy.Version + 1
			if !s.requireOwnerProofBound(w, r, "policy", walletID, ComputePolicyAndConnectionsDigest(nextPolicy, *req.Connections)) {
				return
			}
			wp, err := s.svc.UpdatePolicyAndConnections(r.Context(), walletID, req.Policy, *req.Connections, loosen, req.ExpectedPolicyHash, req.Actor)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, wp)
			return
		}
		if !IsPolicyTighterOrEqual(cur.Policy, req.Policy) {
			nextPolicy := req.Policy
			nextPolicy.Role = cur.Role
			nextPolicy.Version = cur.Policy.Version + 1
			if !s.requireOwnerProofBound(w, r, "policy", walletID, ComputePolicyHash(nextPolicy)) {
				return
			}
		}
		wp, err := s.svc.UpdatePolicy(r.Context(), walletID, req.Policy, loosen, req.ExpectedPolicyHash, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, wp)
	case "freeze":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Frozen bool   `json:"frozen"`
			Reason string `json:"reason"`
			Actor  string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, wp)
	case "connections":
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Connections WalletConnections `json:"connections"`
			Actor       string            `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "connections", walletID) {
			return
		}
		wp, err := s.svc.UpdateConnections(r.Context(), walletID, req.Connections, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, wp)
	case "rpc":
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			PrimaryURL  string `json:"primaryUrl"`
			FallbackURL string `json:"fallbackUrl"`
			Actor       string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "rpc", walletID) {
			return
		}
		wp, err := s.svc.SetWalletRPC(r.Context(), walletID, req.PrimaryURL, req.FallbackURL, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, wp)
	case "balance":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		ctx := r.Context()
		if r.URL.Query().Get("removal") == "1" {
			ctx = ForRemovalBalance(ctx)
		}
		bal, err := s.svc.FetchBalance(ctx, walletID)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, bal)
	case "closable-tokens":
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		toks, err := s.svc.FetchClosableTokenAccounts(r.Context(), walletID)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"tokens": toks})
	case "rpc-accounts":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Addrs     []string `json:"addrs"`
			DataSlice *struct {
				Offset int `json:"offset"`
				Length int `json:"length"`
			} `json:"dataSlice,omitempty"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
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
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, out)
	case "rpc-blockhash":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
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
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		revs, led, aud, err := s.svc.ListActivity(r.Context(), walletID)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"reviews": revs, "ledger": led, "audit": aud})
	case "history":
		if r.Method == http.MethodPost {
			var req struct {
				Limit     int      `json:"limit"`
				BeforeSig string   `json:"before"`
				SkipSigs  []string `json:"skipSigs"`
			}
			if err := decodeSockBody(r, &req); err != nil {
				writeSockErr(w, err)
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
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, map[string]any{"transactions": txs})
			return
		}
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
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
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, map[string]any{"transactions": txs})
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
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, map[string]any{"transactions": txs})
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
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"transactions": txs})
	case "sweep":
		if len(parts) == 3 && parts[2] == "plan" && r.Method == http.MethodPost {
			plan, err := s.svc.PlanWalletSweep(r.Context(), walletID)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, plan)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	case "backup":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Passphrase string `json:"passphrase"`
			Actor      string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "backup", walletID) {
			return
		}
		archive, fp, err := s.svc.ExportEncryptedRecovery(r.Context(), walletID, req.Passphrase, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, map[string]any{"archive": json.RawMessage(archive), "fingerprint": fp})
	case "ownership-proof":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Tier   string `json:"tier"`
			Nonce  string `json:"nonce"`
			Issuer string `json:"issuer"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		proof, err := s.svc.SignOwnershipProof(r.Context(), walletID, req.Tier, req.Nonce, req.Issuer)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, proof)
	case "reviews":
		if len(parts) == 3 && parts[2] == "prepare" && r.Method == http.MethodPost {
			var req PrepareReviewRequest
			if err := decodeSockBody(r, &req); err != nil {
				writeSockErr(w, err)
				return
			}
			if normalizeMiningOp(req.Operation) == MiningOpCommit && r.Header.Get(miningcompat.Header) != strconv.Itoa(miningcompat.Protocol) {
				writeSockErr(w, fmt.Errorf("%w: incompatible mining client, update Fased before committing", ErrPolicyDenied))
				return
			}
			req.WalletID = walletID
			rev, err := s.svc.PrepareReview(r.Context(), req)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, rev)
			return
		}
		if len(parts) == 3 && r.Method == http.MethodGet {
			revID, err := url.PathUnescape(parts[2])
			if err != nil {
				writeSockErr(w, err)
				return
			}
			rev, err := s.svc.GetReview(r.Context(), walletID, revID)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, rev)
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
							actorClean := strings.TrimSpace(req.Actor)
							actorAllowed := false
							var matchedGrant *SkillGrant
							if rev.SkillGrantID != "" {
								for i := range wPub.Connections.SkillGrants {
									if strings.TrimSpace(wPub.Connections.SkillGrants[i].SkillID) == rev.SkillGrantID {
										g := wPub.Connections.SkillGrants[i]
										matchedGrant = &g
										break
									}
								}
							}
							if rev.AgentID != "" {
								actorAllowed = actorClean == "agent:"+rev.AgentID && slices.Contains(wPub.Connections.AgentIDs, rev.AgentID)
							} else if rev.SkillGrantID != "" && matchedGrant != nil && matchedGrant.ScheduledAllowed {
								actorAllowed = actorClean == "skill:"+rev.SkillGrantID ||
									actorClean == "trade-bot" ||
									(strings.HasPrefix(actorClean, "sovereign-trigger:") && len(actorClean) > len("sovereign-trigger:") && rev.Operation == "jupiter.swap")
							}
							connMatch := rev.ConnectionsHash != "" && rev.ConnectionsHash == ComputeConnectionsHash(wPub.Connections)
							usdAllowed := wPub.Policy.AutoApproveMaxUSD > 0 && rev.EstimatedUSD > 0 && rev.EstimatedUSD <= wPub.Policy.AutoApproveMaxUSD
							if matchedGrant != nil && matchedGrant.MaxPerTxUSD > 0 && rev.EstimatedUSD > matchedGrant.MaxPerTxUSD {
								usdAllowed = false
							}
							if wPub.Policy.DailyLossCapUSD > 0 && rev.EstimatedUSD > wPub.Policy.DailyLossCapUSD {
								usdAllowed = false
							}
							if actorAllowed && connMatch && usdAllowed && wPub.Role != RoleVault && wPub.Role != RoleMining && wPub.Policy.ApprovalMode == ApprovalBoundedAuto && wPub.Connections.AllowTradeBots {
								needOwnerProof = false
							}
							if allowMiningAutonomousExecution(wPub, rev, req.Actor) || s.svc.AllowAutoSweepExecution(r.Context(), wPub, rev, req.Actor) {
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
						case loadedRev.PanicEvacuate && actorClean == "owner-panic-evacuate":
							altProofOK = s.svc.VerifyReusableOwnerProof("panic-evacuate", "*", proof) == nil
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
				if err != nil {
					writeSockErr(w, err)
					return
				}
				writeSockJSON(w, http.StatusOK, entry)
				return
			case "submit-signed":
				var req struct {
					SignedTxBase64 string `json:"signedTxBase64"`
					Actor          string `json:"actor"`
				}
				if err := decodeSockBody(r, &req); err != nil {
					writeSockErr(w, err)
					return
				}
				entry, err := s.svc.SubmitHardwareSignedReview(r.Context(), walletID, revID, req.SignedTxBase64, req.Actor)
				if err != nil {
					writeSockErr(w, err)
					return
				}
				writeSockJSON(w, http.StatusOK, entry)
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
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, map[string]any{"entries": entries})
			return
		}
		if len(parts) == 3 && parts[2] == "reconcile-pending" && r.Method == http.MethodPost {
			entries, err := s.svc.ReconcileWalletPending(r.Context(), walletID)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, map[string]any{"entries": entries})
			return
		}
		if len(parts) == 4 && parts[3] == "reconcile" && r.Method == http.MethodPost {
			entryID, err := url.PathUnescape(parts[2])
			if err != nil {
				writeSockErr(w, err)
				return
			}
			entry, err := s.svc.ReconcileLedgerEntry(r.Context(), walletID, entryID)
			if err != nil {
				writeSockErr(w, err)
				return
			}
			writeSockJSON(w, http.StatusOK, entry)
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
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, st)
	case http.MethodPut:
		var req struct {
			PrimaryURL  string `json:"primaryUrl"`
			FallbackURL string `json:"fallbackUrl"`
			Actor       string `json:"actor"`
		}
		if err := decodeSockBody(r, &req); err != nil {
			writeSockErr(w, err)
			return
		}
		if !s.requireOwnerProof(w, r, "rpc", "default") {
			return
		}
		st, err := s.svc.SetDefaultRPC(r.Context(), req.PrimaryURL, req.FallbackURL, req.Actor)
		if err != nil {
			writeSockErr(w, err)
			return
		}
		writeSockJSON(w, http.StatusOK, st)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *SocketServer) handleDefaultRPCAccounts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Addrs     []string `json:"addrs"`
		DataSlice *struct {
			Offset int `json:"offset"`
			Length int `json:"length"`
		} `json:"dataSlice,omitempty"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	off, length := -1, 0
	if req.DataSlice != nil && req.DataSlice.Offset >= 0 && req.DataSlice.Length > 0 {
		off = req.DataSlice.Offset
		length = req.DataSlice.Length
	}
	out, err := s.svc.ReadDefaultSolanaAccountsSlicedRPC(r.Context(), req.Addrs, off, length)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, out)
}

func (s *SocketServer) handleRPCSignatures(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		WalletID string `json:"walletId"`
		Cluster  string `json:"cluster"`
		Addr     string `json:"addr"`
		Limit    int    `json:"limit"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	out, err := s.svc.ReadWalletAddressSignaturesRPC(r.Context(), req.WalletID, req.Cluster, req.Addr, req.Limit)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{"signatures": out})
}

func (s *SocketServer) handleRPCTxDeltas(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		WalletID    string `json:"walletId"`
		Cluster     string `json:"cluster"`
		TxSignature string `json:"txSignature"`
		OwnerPubkey string `json:"ownerPubkey"`
	}
	if err := decodeSockBody(r, &req); err != nil {
		writeSockErr(w, err)
		return
	}
	out, err := s.svc.ReadWalletTxBalanceDeltasRPC(r.Context(), req.WalletID, req.Cluster, req.TxSignature, req.OwnerPubkey)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, out)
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
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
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
		if bundle.MasterKey != nil {
			clear(bundle.MasterKey)
		}
		writeSockErr(w, err)
		return
	}
	defer clear(bundle.MasterKey)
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
		MasterKey: bundle.MasterKey,
		Meta:      bundle.Meta,
	}); err != nil {
		return
	}
	buf := make([]byte, 32*1024)
	_, _ = io.CopyBuffer(w, f, buf)
}

func (s *SocketServer) handleOwnerCustodyRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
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
	defer clear(hdr.MasterKey)
	meta, err := s.svc.RestoreCustodyBackup(r.Context(), r.Body, hdr.MasterKey, hdr.Actor)
	if err != nil {
		writeSockErr(w, err)
		return
	}
	writeSockJSON(w, http.StatusOK, map[string]any{"ok": true, "meta": meta})
}

func (rw *rpcMeterResponseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

func (rw *rpcMeterResponseWriter) Write(p []byte) (int, error) {
	rw.stampHeaders()
	return rw.ResponseWriter.Write(p)
}
