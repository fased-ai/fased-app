package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
	"github.com/fased-ai/fased-app/internal/wallets"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func (s *Store) ConfigureCustodySocket(sockPath string) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	s.custodySocketPath = strings.TrimSpace(sockPath)
	if s.custodySocketPath != "" {
		s.custodyUnavailableReason = ""
	}
}

// ConfigureCustodyUnavailable latches custody fail-closed (no in-process plaintext fallback)
// when an isolated local signer cannot acquire an OS-protected KEK.
func (s *Store) ConfigureCustodyUnavailable(reason string) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	s.custodyUnavailableReason = strings.TrimSpace(reason)
	if s.custodyUnavailableReason == "" {
		s.custodyUnavailableReason = "isolated custody signer unavailable"
	}
}

// ConfigureCustodyOwnerSocket sets an optional Local-only owner Unix domain socket
// (0600, same-UID) used exclusively for initial local owner credential enrollment
// when fased-signer enforces --require-owner-auth on a single-user workstation.
func (s *Store) ConfigureCustodyOwnerSocket(sockPath string) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	s.custodyOwnerSocketPath = strings.TrimSpace(sockPath)
}

// ConfigureCustodyBootstrapTokenFile sets an optional 0600 one-time root-minted
// bootstrap token file consumed once on initial remote signer owner enrollment.
func (s *Store) ConfigureCustodyBootstrapTokenFile(path string) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	s.custodyBootstrapTokenFile = strings.TrimSpace(path)
}

func (s *Store) custodyBootstrapToken() string {
	if s == nil {
		return ""
	}
	s.custodyMu.Lock()
	tokenFile := strings.TrimSpace(s.custodyBootstrapTokenFile)
	s.custodyMu.Unlock()
	if tokenFile == "" {
		return ""
	}
	raw, err := readPrivateFile(tokenFile)
	if err != nil {
		return ""
	}
	tok := strings.TrimSpace(string(raw))
	clear(raw)
	if len(tok) < 32 {
		return ""
	}
	return tok
}

func (s *Store) clearCustodyBootstrapToken() {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	tokenFile := strings.TrimSpace(s.custodyBootstrapTokenFile)
	s.custodyMu.Unlock()
	if tokenFile != "" {
		_ = os.Remove(tokenFile)
	}
}

// ConfigureLiveCustody enables explicit mainnet native custody signing & broadcast
// when --allow-live-custody or --execution-profile=mainnet-capped is configured.
func (s *Store) ConfigureLiveCustody(enabled bool) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	s.allowLiveCustody = enabled
}

// ConfigureForbidLiveCustody hard-locks Mainnet live custody off at the Core process level,
// overriding both --allow-live-custody and the signer vault toggle.
func (s *Store) ConfigureForbidLiveCustody(forbid bool) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	s.forbidLiveCustody = forbid
}

func (s *Store) setCachedSignerMainnetLive(enabled bool) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	s.signerMainnetLive = enabled
	s.signerMainnetCheckedAt = s.now()
	s.custodyMu.Unlock()
}

func (s *Store) readSignerMainnetLiveCached() bool {
	if s == nil {
		return false
	}
	now := s.now()
	s.custodyMu.Lock()
	if !s.signerMainnetCheckedAt.IsZero() && now.Sub(s.signerMainnetCheckedAt) < 5*time.Second {
		val := s.signerMainnetLive
		s.custodyMu.Unlock()
		return val
	}
	var existing custody.Backend
	if s.custodyClient != nil {
		existing = s.custodyClient
	} else if s.custodySvc != nil {
		existing = s.custodySvc
	}
	sockPath := strings.TrimSpace(s.custodySocketPath)
	s.custodyMu.Unlock()
	if existing == nil && sockPath != "" {
		if cli, err := custody.NewSocketClient(sockPath); err == nil {
			s.custodyMu.Lock()
			if s.custodyClient == nil {
				s.custodyClient = cli
			}
			existing = s.custodyClient
			s.custodyMu.Unlock()
		}
	}
	if existing == nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	sec, sErr := existing.SecurityStatus(probeCtx)
	cancel()
	if sErr != nil {
		return false
	}
	s.setCachedSignerMainnetLive(sec.MainnetLiveEnabled && !sec.MainnetLiveForbidden)
	return sec.MainnetLiveEnabled && !sec.MainnetLiveForbidden
}

func (s *Store) liveCustodyEnabled() bool {
	if s == nil {
		return false
	}
	s.custodyMu.Lock()
	forbid := s.forbidLiveCustody
	enabled := s.allowLiveCustody
	s.custodyMu.Unlock()
	if forbid {
		return false
	}
	if enabled {
		return true
	}
	if rt := s.stage4Runtime(); rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
		return true
	}
	return s.readSignerMainnetLiveCached()
}

func (s *Store) custodyBackend() (custody.Backend, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.custodyMu.Lock()
	if s.closing.Load() {
		s.custodyMu.Unlock()
		return nil, errors.New("workspace store closed")
	}
	unavailReason := strings.TrimSpace(s.custodyUnavailableReason)
	sockPath := strings.TrimSpace(s.custodySocketPath)
	if sockPath == "" && unavailReason != "" {
		s.custodyMu.Unlock()
		return nil, fmt.Errorf("%w: %s", custody.ErrProtectedKEKUnavailable, unavailReason)
	}
	if sockPath != "" {
		if s.custodyClient != nil {
			c := s.custodyClient
			s.custodyMu.Unlock()
			return c, nil
		}
		client, err := custody.NewSocketClient(sockPath)
		if err != nil {
			s.custodyMu.Unlock()
			return nil, err
		}
		client.SetRPCUsageObserver(s.recordSolanaRPCUsage)
		client.SetRPCQuotaChecker(s.checkSolanaRPCQuota)
		s.custodyClient = client
		s.custodyMu.Unlock()
		return client, nil
	}
	s.custodyMu.Unlock()
	svc, err := s.custodyService()
	if err != nil {
		return nil, err
	}
	return svc, nil
}

func (s *Store) custodyOwnerBackend() (custody.Backend, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.custodyMu.Lock()
	if s.closing.Load() {
		s.custodyMu.Unlock()
		return nil, errors.New("workspace store closed")
	}
	sockPath := strings.TrimSpace(s.custodyOwnerSocketPath)
	if sockPath == "" {
		s.custodyMu.Unlock()
		return nil, nil
	}
	if s.custodyOwnerClient != nil {
		c := s.custodyOwnerClient
		s.custodyMu.Unlock()
		return c, nil
	}
	client, err := custody.NewSocketClient(sockPath)
	if err != nil {
		s.custodyMu.Unlock()
		return nil, err
	}
	client.SetRPCUsageObserver(s.recordSolanaRPCUsage)
	client.SetRPCQuotaChecker(s.checkSolanaRPCQuota)
	s.custodyOwnerClient = client
	s.custodyMu.Unlock()
	return client, nil
}

func (s *Store) liveSOLPriceUSD(ctx context.Context) float64 {
	if s == nil {
		return 0
	}
	eng, err := s.solTokens()
	if err != nil || eng == nil {
		return 0
	}
	pCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	prices := eng.FetchPrices(pCtx, []string{onchain.SOL})
	if p, ok := prices[onchain.SOL]; ok && p.USDPrice > 0 {
		return p.USDPrice
	}
	return 0
}

func (s *Store) custodyService() (*custody.Service, error) {
	if s == nil || s.dir == "" {
		return nil, errors.New("workspace store unavailable")
	}
	rt := s.stage4Runtime()
	s.custodyMu.Lock()
	if s.closing.Load() {
		s.custodyMu.Unlock()
		return nil, errors.New("workspace store closed")
	}
	defer s.custodyMu.Unlock()
	if s.custodySvc != nil {
		return s.custodySvc, nil
	}
	forbidMainnet := s.forbidLiveCustody
	allowMainnet := !forbidMainnet && (s.allowLiveCustody || (rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped))
	svc, err := custody.NewService(custody.Config{
		DataDir:              s.dir,
		FixtureMode:          s.providerFixture,
		FastKDF:              s.providerFixture,
		AllowMainnetCustody:  allowMainnet,
		ForbidMainnetCustody: forbidMainnet,
		MinOwnerPassChars:    6,
		RPCTransport:         s.marketDataTransport,
		OnRPCUsage:           s.recordSolanaRPCUsage,
		CheckRPCQuota:        s.checkSolanaRPCQuota,
		SOLPriceUSD:          s.liveSOLPriceUSD,
		Now:                  s.now,
	})
	if err != nil {
		return nil, err
	}
	if !s.providerFixture {
		if sock, sErr := custody.StartSocketServer(svc); sErr == nil {
			s.custodySock = sock
		}
	}
	s.custodySvc = svc
	return svc, nil
}

// hasNativeSigningWallet reports whether any non-watch native signing wallet exists in custody
// without lazily initializing a new signer-vault directory when none exists yet.
func (s *Store) hasNativeSigningWallet(ctx context.Context) bool {
	if s == nil {
		return false
	}
	s.custodyMu.Lock()
	sockPath := strings.TrimSpace(s.custodySocketPath)
	loaded := s.custodySvc != nil || s.custodyClient != nil
	s.custodyMu.Unlock()
	if !loaded && sockPath == "" {
		if s.dir == "" {
			return false
		}
		if _, err := os.Stat(filepath.Join(s.dir, "signer-vault", "custody.sqlite")); err != nil {
			return false
		}
	}
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		// Fail closed: if custody is configured or signer-vault exists on disk but is temporarily
		// unreachable, assume a native signing wallet exists so passwordless auto-enter stays off.
		return true
	}
	if s.funds.HasSigner(ctx, cs) {
		return true
	}
	venues, vErr := s.accounts.List()
	if vErr != nil {
		return true
	}
	for _, v := range venues {
		if v.HasCredentials || v.CustodyV2Managed {
			return true
		}
	}
	return false
}

func writeCustodyError(w http.ResponseWriter, err error) {
	var quota wallets.QuotaError
	switch {
	case errors.Is(err, custody.ErrWalletNotFound), errors.Is(err, custody.ErrReviewNotFound), errors.Is(err, custody.ErrLedgerNotFound):
		writeError(w, 404, err.Error())
	case errors.Is(err, custody.ErrVaultLocked):
		writeAuthCodeError(w, 423, err.Error(), "vault_locked")
	case errors.Is(err, custody.ErrProtectedKEKUnavailable):
		writeAuthCodeError(w, 503, err.Error(), "protected_kek_unavailable")
	case errors.Is(err, custody.ErrOwnerAuthRequired):
		writeAuthCodeError(w, 403, err.Error(), "step_up_required")
	case errors.Is(err, custody.ErrWrongPassword), errors.Is(err, custody.ErrPolicyDenied), errors.Is(err, custody.ErrRoleDenied), errors.Is(err, custody.ErrTxTampered):
		writeError(w, 403, err.Error())
	case errors.Is(err, custody.ErrPolicyConflict), errors.Is(err, custody.ErrAmbiguousState):
		writeError(w, 409, err.Error())
	case errors.As(err, &quota), errors.Is(err, custody.ErrRateLimited) || strings.Contains(strings.ToLower(err.Error()), "quota exceeded") || strings.Contains(strings.ToLower(err.Error()), "rate limit"):
		writeError(w, 429, err.Error())
	default:
		writeError(w, 400, err.Error())
	}
}

func (h *HTTPHandler) buildWalletRemovalPreflight(ctx context.Context, svc custody.Backend, cur custody.WalletPublic) wenmining.WalletRemovalPreflight {
	pf := wenmining.WalletRemovalPreflight{
		WalletID:              cur.ID,
		Draining:              cur.Policy.Draining,
		Archived:              cur.Policy.Archived,
		BlockingReasons:       []string{},
		DeleteBlockingReasons: []string{},
	}
	if cur.Role == custody.RoleMining {
		pf.BlockingReasons = []string{"Mining exit check unavailable. Refresh before archiving."}
		if h != nil && h.store != nil {
			if eng, err := h.store.wenMiningEngine(); err == nil && eng != nil {
				if mpf, mErr := eng.PreflightWalletRemoval(ctx, cur.ID); mErr == nil && mpf.WalletID == cur.ID {
					pf = mpf
				}
			}
		}
		active, err := h.listActiveMiningTasks(ctx, cur.ID)
		if err != nil {
			pf.BlockingReasons = append(pf.BlockingReasons, "Mining task check unavailable. Refresh before archiving.")
		} else {
			pf.ActiveTasks = len(active)
		}
	}
	pf.Draining = cur.Policy.Draining
	pf.Archived = cur.Policy.Archived
	if pf.ActiveTasks > 0 {
		pf.BlockingReasons = append(pf.BlockingReasons, fmt.Sprintf("%d active scheduled mining task(s)", pf.ActiveTasks))
	}
	pf.CanArchive = len(pf.BlockingReasons) == 0
	pf.DeleteBlockingReasons = append([]string(nil), pf.BlockingReasons...)
	bal, tokens, reasons := wallets.RemovalBalance(ctx, svc, cur)
	pf.BalanceVerified, pf.RecoveryExported, pf.RemovalDigest = bal.RemovalVerified, bal.RecoveryExported, bal.RemovalDigest
	pf.SolLamports, pf.TokenCount = bal.Lamports, tokens
	pf.DeleteBlockingReasons = append(pf.DeleteBlockingReasons, reasons...)
	pf.CanDelete = len(pf.DeleteBlockingReasons) == 0
	return pf
}

func (h *HTTPHandler) walletsAPI(w http.ResponseWriter, r *http.Request, token string) {
	rateKey := "wallets"
	rateLimit := 240
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		rateKey = "wallets_read"
		rateLimit = 600
	}
	if !h.allowRate(r, rateKey, rateLimit) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.custodyBackend()
	if err != nil {
		if errors.Is(err, custody.ErrProtectedKEKUnavailable) {
			writeCustodyError(w, err)
			return
		}
		writeError(w, 500, "custody signer unavailable")
		return
	}
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/wallets"), "/")
	ctx := r.Context()

	switch {
	case rel == "":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		out, err := wallets.Discovery(ctx, svc)
		if err != nil {
			writeError(w, 500, "wallets unavailable")
			return
		}
		out["ownerPasswordSet"], _ = h.store.hasPassword(ctx)
		writeJSON(w, 200, out)
	case rel == "audit/verify":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		auditCount, auditErr := svc.VerifyAuditChain(ctx)
		if auditErr != nil && strings.Contains(auditErr.Error(), "custody store closed") {
			writeError(w, 500, "custody signer unavailable")
			return
		}
		errMsg := ""
		if auditErr != nil {
			errMsg = auditErr.Error()
		}
		writeJSON(w, 200, map[string]any{
			"auditChainCount":    auditCount,
			"auditChainVerified": auditErr == nil,
			"error":              errMsg,
		})

	case rel == "address-book" || strings.HasPrefix(rel, "address-book/"):
		h.handleAddressBookAPI(w, r, token, rel)

	case rel == "venues" || strings.HasPrefix(rel, "venues/") || rel == "bridge/hyperliquid/quote" || rel == "bridge/hyperliquid/prepare":
		h.handleVenueAccountsAPI(w, r, token, rel)

	case rel == "jupiter/config":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, h.store.GetJupiterConfig())
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				APIKey string `json:"apiKey"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				return
			}
			cfg, err := h.store.SaveJupiterConfig(in.APIKey)
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, cfg)
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "watch" || strings.HasPrefix(rel, "watch/"):
		h.handleWalletWatchAPI(w, r, token, rel)

	case rel == "export/tax-csv":
		h.handleTaxExport(w, r)

	case rel == "vault/lock" || rel == "vault/unlock" || rel == "vault/idle-lock":
		h.handleVaultLockAPI(w, r, token, svc, rel)

	case rel == "clusters" || strings.HasPrefix(rel, "clusters/") || strings.HasPrefix(rel, "batch/"):
		h.handleWalletClustersAndBatchAPI(w, r, token, rel)

	case rel == "rpc/helius-usage":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, h.store.FetchHeliusAdminUsage(ctx))
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Action       string `json:"action"`
				ID           string `json:"id"`
				Label        string `json:"label"`
				ProjectID    string `json:"projectId"`
				APIKey       string `json:"apiKey"`
				LowCreditPct int    `json:"lowCreditPct"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, "rpc", "helius-usage")
			if !ok {
				return
			}
			var err error
			switch strings.TrimSpace(in.Action) {
			case "delete":
				err = h.store.DeleteHeliusProject(in.ID)
			case "clear":
				err = h.store.ClearHeliusProjects()
			default:
				if strings.TrimSpace(in.ProjectID) == "" && strings.TrimSpace(in.Action) == "" {
					err = h.store.ClearHeliusProjects()
				} else {
					err = h.store.UpsertHeliusProject(in.ID, in.Label, in.ProjectID, in.APIKey, in.LowCreditPct)
				}
			}
			if err != nil {
				writeError(w, 400, err.Error())
				return
			}
			writeJSON(w, 200, h.store.FetchHeliusAdminUsage(authCtx))
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "balances/summary":
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		force := strings.TrimSpace(r.URL.Query().Get("force")) == "1"
		out, batchedCalls, err := h.store.funds.Summary(ctx, svc, force)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"balances": out, "batchedCalls": batchedCalls})

	case rel == "rpc/default":
		switch r.Method {
		case http.MethodGet:
			st, err := svc.GetDefaultRPC(ctx)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"defaultRpc": st})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				PrimaryRPCURL  string `json:"primaryRpcUrl"`
				FallbackRPCURL string `json:"fallbackRpcUrl"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
				return
			}
			authCtx, ok := h.requireStepUpCtx(w, r, token, "rpc", "default")
			if !ok {
				return
			}
			st, err := svc.SetDefaultRPC(authCtx, in.PrimaryRPCURL, in.FallbackRPCURL, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			h.store.syncSolanaRPCPluginFromCustody(authCtx, st.Cluster, in.PrimaryRPCURL)
			h.store.funds.Invalidate("")
			writeJSON(w, 200, map[string]any{"defaultRpc": st})
		default:
			writeError(w, 405, "method not allowed")
		}

	case rel == "create":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			Name             string `json:"name"`
			Role             string `json:"role"`
			RPCURL           string `json:"rpcUrl"`
			ReadyDefaults    bool   `json:"readyDefaults"`
			MaxPerTxLamports uint64 `json:"maxPerTxLamports"`
			MaxDailyLamports uint64 `json:"maxDailyLamports"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		rec, err := svc.CreateNativeWalletWithOptions(ctx, custody.NativeWalletCreateOptions{
			Name:             in.Name,
			Role:             in.Role,
			PrimaryRPCURL:    in.RPCURL,
			ReadyDefaults:    in.ReadyDefaults,
			MaxPerTxLamports: in.MaxPerTxLamports,
			MaxDailyLamports: in.MaxDailyLamports,
		})
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		h.store.syncSolanaRPCPluginFromCustody(ctx, rec.RPC.Cluster, in.RPCURL)
		resp := map[string]any{"wallet": rec}
		if rec.Role == custody.RoleMining && !rec.MiningConfigured() {
			resp["miningActivationPending"] = true
		}
		writeJSON(w, 200, resp)

	case rel == "attach":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			Custody   string `json:"custody"` // hardware_standard | watch_only
			Name      string `json:"name"`
			Role      string `json:"role"`
			PublicKey string `json:"publicKey"`
			RPCURL    string `json:"rpcUrl"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		rec, err := svc.AttachExternalWallet(ctx, in.Custody, in.Name, in.Role, in.PublicKey, in.RPCURL)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		h.store.syncSolanaRPCPluginFromCustody(ctx, rec.RPC.Cluster, in.RPCURL)
		resp := map[string]any{"wallet": rec}
		if rec.Role == custody.RoleMining {
			resp["miningActivationPending"] = true
		}
		writeJSON(w, 200, resp)

	case rel == "restore":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			Archive    json.RawMessage `json:"archive"`
			Passphrase string          `json:"passphrase"`
			Name       string          `json:"name"`
			Role       string          `json:"role"`
			RPCURL     string          `json:"rpcUrl"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		authCtx, ok := h.requireStepUpCtx(w, r, token, "restore", "*")
		if !ok {
			return
		}
		rec, err := svc.ImportEncryptedRecovery(authCtx, in.Archive, in.Passphrase, in.Name, in.Role, in.RPCURL)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"wallet": rec})

	case strings.HasSuffix(rel, "/policy"):
		id := strings.TrimSuffix(rel, "/policy")
		switch r.Method {
		case http.MethodGet:
			rec, err := svc.GetWallet(ctx, id)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"policy": rec.Policy, "wallet": rec})
		case http.MethodPut:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Policy             custody.WalletPolicy       `json:"policy"`
				Connections        *custody.WalletConnections `json:"connections,omitempty"`
				ConfirmLoosen      bool                       `json:"confirmLoosen"`
				ExpectedPolicyHash string                     `json:"expectedPolicyHash"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
			cur, gErr := svc.GetWallet(ctx, id)
			if gErr != nil {
				writeCustodyError(w, gErr)
				return
			}
			callCtx := ctx
			if digest := custody.PolicyProof(cur, in.Policy, in.Connections); digest != "" {
				var ok bool
				callCtx, ok = h.requireStepUpCtxBound(w, r, token, "policy", id, digest)
				if !ok {
					return
				}
			}
			if in.Connections != nil {
				rec, err := svc.UpdatePolicyAndConnections(callCtx, id, in.Policy, *in.Connections, in.ConfirmLoosen, in.ExpectedPolicyHash, "owner")
				if err != nil {
					writeCustodyError(w, err)
					return
				}
				writeJSON(w, 200, map[string]any{"wallet": rec})
				return
			}
			rec, err := svc.UpdatePolicy(callCtx, id, in.Policy, in.ConfirmLoosen, in.ExpectedPolicyHash, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": rec})
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasSuffix(rel, "/removal-preflight"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(rel, "/removal-preflight")
		cur, err := svc.GetWallet(ctx, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"preflight": h.buildWalletRemovalPreflight(ctx, svc, cur)})

	case strings.HasSuffix(rel, "/drain"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(rel, "/drain")
		cur, err := svc.GetWallet(ctx, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if cur.Role != custody.RoleMining {
			writeError(w, 400, "only mining wallets support retire/drain")
			return
		}
		eng, engineErr := h.store.wenMiningEngine()
		if engineErr != nil || eng == nil {
			writeError(w, 503, "mining engine unavailable")
			return
		}
		if _, err := h.listActiveMiningTasks(ctx, cur.ID); err != nil {
			writeError(w, 503, "mining task check unavailable")
			return
		}
		upW := cur
		if !cur.Policy.Draining && !cur.Policy.Archived {
			nextPol := cur.Policy
			nextPol.Draining = true
			var uErr error
			upW, uErr = svc.UpdatePolicy(ctx, cur.ID, nextPol, false, cur.Policy.PolicyHash, "owner")
			if uErr != nil {
				writeCustodyError(w, uErr)
				return
			}
		}
		// Stop admission before retiring this wallet's work. A rejected
		// policy change must leave all sessions and tasks intact.
		stoppedSessions := eng.StopSessionsForWallet(ctx, cur.ID)
		pausedTasks := h.pauseMiningTasks(ctx, cur.ID, "wallet retiring from mining")
		eng.EnsureSelfKeeperActive(ctx)
		pf := h.buildWalletRemovalPreflight(ctx, svc, upW)
		writeJSON(w, 200, map[string]any{
			"wallet":          upW,
			"stoppedSessions": stoppedSessions,
			"pausedTasks":     pausedTasks,
			"preflight":       pf,
		})

	case strings.HasSuffix(rel, "/archive"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(rel, "/archive")
		cur, err := svc.GetWallet(ctx, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		pf := h.buildWalletRemovalPreflight(ctx, svc, cur)
		if !pf.CanArchive {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":     strings.Join(pf.BlockingReasons, "; "),
				"code":      "wallet_removal_blocked",
				"blockers":  pf.BlockingReasons,
				"preflight": pf,
			})
			return
		}
		upW := cur
		if !cur.Policy.Archived {
			nextPol := cur.Policy
			nextPol.Archived = true
			nextPol.Draining = false
			var uErr error
			upW, uErr = svc.UpdatePolicy(ctx, cur.ID, nextPol, false, cur.Policy.PolicyHash, "owner")
			if uErr != nil {
				writeCustodyError(w, uErr)
				return
			}
		}
		writeJSON(w, 200, map[string]any{"wallet": upW, "preflight": pf})

	case strings.HasSuffix(rel, "/unarchive"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(rel, "/unarchive")
		cur, err := svc.GetWallet(r.Context(), id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		upW := cur
		callCtx := r.Context()
		if cur.Policy.Archived || cur.Policy.Draining {
			nextPol := cur.Policy
			nextPol.Archived = false
			nextPol.Draining = false
			var ok bool
			callCtx, ok = h.requireStepUpCtxBound(w, r, token, "policy", id, custody.PolicyProof(cur, nextPol, nil))
			if !ok {
				return
			}
			var uErr error
			upW, uErr = svc.UpdatePolicy(callCtx, cur.ID, nextPol, true, cur.Policy.PolicyHash, "owner")
			if uErr != nil {
				writeCustodyError(w, uErr)
				return
			}
		}
		if upW.Role == custody.RoleMining {
			if eng, eErr := h.store.wenMiningEngine(); eErr == nil && eng != nil {
				eng.EnsureSelfKeeperActive(callCtx)
			}
		}
		pf := h.buildWalletRemovalPreflight(r.Context(), svc, upW)
		writeJSON(w, 200, map[string]any{"wallet": upW, "preflight": pf})

	case strings.HasSuffix(rel, "/freeze"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(rel, "/freeze")
		var in struct {
			Frozen bool   `json:"frozen"`
			Reason string `json:"reason"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
			return
		}
		callCtx := ctx
		if !in.Frozen {
			var ok bool
			callCtx, ok = h.requireStepUpCtx(w, r, token, "unfreeze", id)
			if !ok {
				return
			}
		}
		rec, err := svc.SetFreeze(callCtx, id, in.Frozen, in.Reason, "owner")
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"wallet": rec})

	case strings.HasSuffix(rel, "/connections"):
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(rel, "/connections")
		var in custody.WalletConnections
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
			return
		}
		authCtx, ok := h.requireStepUpCtx(w, r, token, "connections", id)
		if !ok {
			return
		}
		rec, err := svc.UpdateConnections(authCtx, id, in, "owner")
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"wallet": rec})

	case strings.HasSuffix(rel, "/rpc"):
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(rel, "/rpc")
		var in struct {
			PrimaryRPCURL  string `json:"primaryRpcUrl"`
			FallbackRPCURL string `json:"fallbackRpcUrl"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		authCtx, ok := h.requireStepUpCtx(w, r, token, "rpc", id)
		if !ok {
			return
		}
		rec, err := svc.SetWalletRPC(authCtx, id, in.PrimaryRPCURL, in.FallbackRPCURL, "owner")
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if in.PrimaryRPCURL != custody.KeepWalletPrimary {
			h.store.syncSolanaRPCPluginFromCustody(authCtx, rec.RPC.Cluster, in.PrimaryRPCURL)
		}
		h.store.funds.Invalidate(id)
		writeJSON(w, 200, map[string]any{"wallet": rec})

	case strings.HasSuffix(rel, "/balance"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(rel, "/balance")
		force := strings.TrimSpace(r.URL.Query().Get("force")) == "1"
		bal, err := h.store.funds.Balance(ctx, svc, id, force)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, bal)

	case strings.HasSuffix(rel, "/history"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(rel, "/history")
		limit := 15
		if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
			if n, pErr := strconv.Atoi(rawLim); pErr == nil && n > 0 && n <= 20 {
				limit = n
			}
		}
		txs, err := svc.FetchWalletHistory(ctx, id, limit)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if eng, eErr := h.store.solTokens(); eErr == nil && eng != nil {
			txs = eng.EnrichHistory(ctx, txs, h.store.walletAccountReader(svc, id))
		}
		writeJSON(w, 200, map[string]any{"transactions": txs})

	case strings.HasSuffix(rel, "/backup"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(rel, "/backup")
		var in struct {
			Passphrase string `json:"passphrase"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
			return
		}
		authCtx, ok := h.requireStepUpCtx(w, r, token, "backup", id)
		if !ok {
			return
		}
		archiveBytes, fp, err := svc.ExportEncryptedRecovery(authCtx, id, in.Passphrase, "owner")
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		sum := sha256.Sum256(archiveBytes)
		_ = hex.EncodeToString(sum[:])
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{
			"archive":     json.RawMessage(archiveBytes),
			"fingerprint": fp,
			"filename":    id + ".fased-recovery.json",
		})

	case strings.HasSuffix(rel, "/sweep/plan"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(rel, "/sweep/plan")
		plan, err := h.store.funds.SweepPlan(ctx, svc, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, plan)

	case strings.HasSuffix(rel, "/sweep/prepare"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		if h.store.isGlobalKillActive(ctx) {
			writeError(w, 403, errGlobalKillSwitchActive.Error())
			return
		}
		id := strings.TrimSuffix(rel, "/sweep/prepare")

		plan, reviews, err := h.store.funds.PrepareSweep(ctx, svc, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"plan": plan, "reviews": reviews})

	case strings.HasSuffix(rel, "/activity"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(rel, "/activity")
		reviews, ledger, audit, err := svc.ListActivity(ctx, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{
			"reviews": reviews,
			"ledger":  ledger,
			"audit":   audit,
		})

	case strings.HasSuffix(rel, "/jupiter/quote"):
		id := strings.TrimSuffix(rel, "/jupiter/quote")
		h.handleJupiterQuoteAPI(w, r, token, id)

	case strings.HasSuffix(rel, "/pnl"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(rel, "/pnl")
		pnl, pErr := h.store.portfolioSource().BuildWalletSolanaPnL(ctx, id)
		if pErr != nil {
			writeCustodyError(w, pErr)
			return
		}
		writeJSON(w, 200, pnl)

	case strings.HasSuffix(rel, "/reviews"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		if h.store.isGlobalKillActive(ctx) {
			writeError(w, 403, errGlobalKillSwitchActive.Error())
			return
		}
		id := strings.TrimSuffix(rel, "/reviews")

		var in custody.PrepareReviewRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		rev, err := h.store.funds.ManualReview(ctx, svc, id, in, h.store.liveSOLPriceUSD)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"review": rev})

	case strings.Contains(rel, "/reviews/"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		parts := strings.Split(rel, "/")
		if len(parts) != 4 || parts[1] != "reviews" {
			writeError(w, 404, "unknown review route")
			return
		}
		walletID, reviewID, action := parts[0], parts[2], parts[3]
		if h.store.isGlobalKillActive(ctx) {
			writeError(w, 403, errGlobalKillSwitchActive.Error())
			return
		}
		switch action {
		case "execute":
			if !h.v2Mutation(w, r, token, true) {
				return
			}

			rev, autoAllowed, rErr := h.store.funds.ExecutionReview(ctx, svc, walletID, reviewID)
			if rErr != nil {
				writeCustodyError(w, rErr)
				return
			}
			authCtx := ctx
			if !autoAllowed {
				var ok bool
				authCtx, ok = h.requireStepUpCtxBound(w, r, token, "execute", walletID, rev.TxDigest)
				if !ok {
					return
				}
			}
			entry, err := h.store.funds.Execute(authCtx, svc, walletID, reviewID, "owner")
			if err != nil {
				if entry.ID != "" {
					writeJSON(w, 202, map[string]any{"entry": entry, "error": err.Error()})
					return
				}
				writeCustodyError(w, err)
				return
			}

			writeJSON(w, 200, map[string]any{"entry": entry})
		case "submit-signed":
			if !h.v2Mutation(w, r, token, true) {
				return
			}

			var in struct {
				SignedTxBase64 string `json:"signedTxBase64"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
			entry, err := h.store.funds.Hardware(ctx, svc, walletID, reviewID, in.SignedTxBase64)
			if err != nil {
				if entry.ID != "" {
					writeJSON(w, 202, map[string]any{"entry": entry, "error": err.Error()})
					return
				}
				writeCustodyError(w, err)
				return
			}

			writeJSON(w, 200, map[string]any{"entry": entry})
		default:
			writeError(w, 404, "unknown review action")
		}

	case strings.Contains(rel, "/ledger/") && strings.HasSuffix(rel, "/reconcile"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		parts := strings.Split(rel, "/")
		if len(parts) != 4 || parts[1] != "ledger" || parts[3] != "reconcile" {
			writeError(w, 404, "unknown ledger route")
			return
		}
		entry, err := svc.ReconcileLedgerEntry(ctx, parts[0], parts[2])
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if entry.ID == parts[2] && entry.WalletID == parts[0] {
			if ts := h.store.loadedOrExistingTradeService(); ts != nil {
				if err := tradeexec.ReconcileWalletEntry(ctx, ts, entry, svc.ListCachedWalletHistory); err != nil {
					writeCustodyError(w, err)
					return
				}
			}
		}
		writeJSON(w, 200, map[string]any{"entry": entry})

	case rel == "panic-evacuate":
		writeError(w, 404, "unknown wallets operation")
	case !strings.Contains(rel, "/"):
		switch r.Method {
		case http.MethodPatch:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Name string `json:"name"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				return
			}
			rec, err := svc.RenameWallet(ctx, rel, in.Name, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": rec})
			return
		case http.MethodDelete:
		default:
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		digest := h.presentedStepUpDigest(r, token, "delete", rel)
		authCtx, ok := h.requireStepUpCtxBound(w, r, token, "delete", rel, digest)
		if !ok {
			return
		}
		if cur, gErr := svc.GetWallet(authCtx, rel); gErr == nil {
			pf := h.buildWalletRemovalPreflight(authCtx, svc, cur)
			if len(pf.BlockingReasons) > 0 {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":     strings.Join(pf.BlockingReasons, "; "),
					"code":      "wallet_removal_blocked",
					"blockers":  pf.BlockingReasons,
					"preflight": pf,
				})
				return
			}
			if cur.Custody == custody.CustodyNativeSigner && !pf.BalanceVerified {
				writeJSON(w, http.StatusConflict, map[string]any{"error": strings.Join(pf.DeleteBlockingReasons, ". "), "code": "wallet_balance_unverified", "preflight": pf})
				return
			}
			if cur.Custody == custody.CustodyNativeSigner {
				if !pf.RecoveryExported || pf.RemovalDigest == "" || digest != pf.RemovalDigest {
					writeJSON(w, http.StatusConflict, map[string]any{"error": "Export an encrypted backup and refresh the wallet removal check.", "code": "wallet_removal_stale", "preflight": pf})
					return
				}
				authCtx = custody.WithRemovalDigest(authCtx, digest)
			}
			ackFunded := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("ackFundedDelete")), "true")
			if cur.Custody == custody.CustodyNativeSigner && wallets.Funded(pf.SolLamports, pf.TokenCount) && !ackFunded {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":     strings.Join(pf.DeleteBlockingReasons, "; "),
					"code":      "wallet_funded_blocked",
					"blockers":  pf.DeleteBlockingReasons,
					"preflight": pf,
				})
				return
			}
		} else {
			writeCustodyError(w, gErr)
			return
		}
		deleted, err := svc.DeleteWallet(authCtx, rel)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if !deleted {
			writeError(w, 404, "wallet not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": rel})

	default:
		writeError(w, 404, "unknown wallets operation")
	}
}

func (h *HTTPHandler) handleVaultLockAPI(w http.ResponseWriter, r *http.Request, token string, svc custody.Backend, rel string) {
	ctx := r.Context()
	switch rel {
	case "vault/lock":
		switch r.Method {
		case http.MethodGet:
			st, err := svc.GetVaultLockStatus(ctx)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"vaultLock": st})
		case http.MethodPost:
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Reason string `json:"reason"`
			}
			if r.Body != nil && r.ContentLength != 0 {
				if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
					return
				}
			}
			st, err := svc.LockVault(ctx, in.Reason, "owner")
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"vaultLock": st})
		default:
			writeError(w, 405, "method not allowed")
		}
	case "vault/unlock":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in struct {
			Password string `json:"password"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
			return
		}
		unlockCtx := ctx
		if strings.TrimSpace(in.Password) == "" && strings.TrimSpace(r.Header.Get(stepUpHeaderName)) != "" {
			authCtx, ok := h.requireStepUpCtx(w, r, token, "vault-unlock", "*")
			if !ok {
				return
			}
			unlockCtx = authCtx
		}
		st, err := svc.UnlockVault(unlockCtx, in.Password)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"vaultLock": st})
	case "vault/idle-lock":
		if r.Method != http.MethodPut {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		authCtx, ok := h.requireStepUpCtx(w, r, token, "vault-policy", "*")
		if !ok {
			return
		}
		var in struct {
			IdleLockMinutes int `json:"idleLockMinutes"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		st, err := svc.SetIdleLockMinutes(authCtx, in.IdleLockMinutes, "owner")
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"vaultLock": st})
	}
}

func (h *HTTPHandler) securityMainnetLiveAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := h.session(r)
	if !h.ownerSession(r, token) {
		writeError(w, 401, "owner authentication required")
		return
	}
	svc, err := h.store.custodyBackend()
	if err != nil || svc == nil {
		writeError(w, 503, "custody signer unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		sec, sErr := svc.SecurityStatus(ctx)
		if sErr != nil {
			writeCustodyError(w, sErr)
			return
		}
		h.store.setCachedSignerMainnetLive(sec.MainnetLiveEnabled && !sec.MainnetLiveForbidden)
		h.store.custodyMu.Lock()
		forbidCore := h.store.forbidLiveCustody
		h.store.custodyMu.Unlock()
		forbidden := forbidCore || sec.MainnetLiveForbidden
		enabled := !forbidden && h.store.liveCustodyEnabled()
		source := sec.MainnetLiveSource
		if forbidden {
			source = "forbidden"
		} else if enabled && source == "disabled" {
			source = "cli"
		}
		writeJSON(w, 200, map[string]any{
			"mainnetLiveEnabled":   enabled,
			"mainnetLiveSource":    source,
			"mainnetLiveForbidden": forbidden,
			"security":             sec,
		})
	case http.MethodPut:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		h.store.custodyMu.Lock()
		forbidCore := h.store.forbidLiveCustody
		h.store.custodyMu.Unlock()
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		if forbidCore && in.Enabled {
			writeError(w, 403, "mainnet custody execution is locked by --forbid-live-custody")
			return
		}
		authCtx, stepOK := h.requireStepUpCtx(w, r, token, "custody-mainnet-toggle", "*")
		if !stepOK {
			return
		}
		sec, sErr := svc.SetMainnetLiveEnabled(authCtx, in.Enabled, "owner")
		if sErr != nil {
			writeCustodyError(w, sErr)
			return
		}
		h.store.setCachedSignerMainnetLive(sec.MainnetLiveEnabled && !sec.MainnetLiveForbidden)
		h.store.RecordSecurityAudit(ctx, "security.mainnet_live.updated", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("enabled=%t source=%s", sec.MainnetLiveEnabled, sec.MainnetLiveSource))
		execStatus := h.store.executionStatus(ctx)
		writeJSON(w, 200, map[string]any{
			"mainnetLiveEnabled":   !forbidCore && h.store.liveCustodyEnabled(),
			"mainnetLiveSource":    sec.MainnetLiveSource,
			"mainnetLiveForbidden": forbidCore || sec.MainnetLiveForbidden,
			"security":             sec,
			"execution":            execStatus,
		})
	default:
		writeError(w, 405, "method not allowed")
	}
}
