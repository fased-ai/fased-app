package core

import (
	"context"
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
	"github.com/fased-ai/fased-app/internal/wallets"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func (s *Store) ConfigureCustodySocket(path string) {
	s.configureSigner(strings.TrimSpace(path), "")
}

func (s *Store) ConfigureCustodyUnavailable(reason string) {
	s.configureSigner("", nonEmpty(strings.TrimSpace(reason), "isolated custody signer unavailable"))
}

// Serialize replacement with owner changes. A failed attachment must never
// resurrect an old client or fall back to an in-process signer.
func (s *Store) configureSigner(path, reason string) {
	if s == nil {
		return
	}
	s.mainnetMu.Lock()
	defer s.mainnetMu.Unlock()
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	if s.custodyClient != nil {
		_ = s.custodyClient.Close()
	}
	s.custodySocketPath, s.custodyClient = path, nil
	if path != "" || reason != "" {
		s.custodyUnavailableReason = reason
	}
	s.invalidateMainnetLocked()
}

func (s *Store) invalidateMainnetLocked() {
	s.signerRevision++
	s.signerMainnetCheckedAt = time.Time{}
	s.signerMainnetLive = false
}

func (s *Store) ConfigureCustodyOwnerSocket(path string) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	if s.custodyOwnerClient != nil {
		_ = s.custodyOwnerClient.Close()
	}
	s.custodyOwnerSocketPath, s.custodyOwnerClient = strings.TrimSpace(path), nil
}

func (s *Store) ConfigureCustodyBootstrapTokenFile(path string) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	s.custodyBootstrapTokenFile = strings.TrimSpace(path)
	s.custodyMu.Unlock()
}

func (s *Store) clearCustodyBootstrapToken() {
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	if path := s.custodyBootstrapTokenFile; path != "" {
		_ = os.Remove(path)
	}
}

func (s *Store) ConfigureLiveCustody(enabled bool) {
	if s == nil {
		return
	}
	s.custodyMu.Lock()
	s.allowLiveCustody = enabled
	s.invalidateMainnetLocked()
	s.custodyMu.Unlock()
}

func (s *Store) ConfigureForbidLiveCustody(forbid bool) {
	if s == nil {
		return
	}
	s.mainnetMu.Lock()
	defer s.mainnetMu.Unlock()
	s.custodyMu.Lock()
	s.forbidLiveCustody = forbid
	s.invalidateMainnetLocked()
	s.custodyMu.Unlock()
}

func (s *Store) liveCustodyEnabled() bool {
	if s == nil || s.closing.Load() {
		return false
	}
	capped, _ := s.stage4MainnetCapped()
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	if s.forbidLiveCustody || s.custodyUnavailableReason != "" {
		return false
	}
	if s.custodySocketPath == "" && s.custodySvc == nil {
		return s.allowLiveCustody || capped
	}
	if age := s.now().Sub(s.signerMainnetCheckedAt); age >= 0 && age < 5*time.Second && !s.signerMainnetCheckedAt.IsZero() {
		return s.signerMainnetLive
	}
	// Never hold custodyMu over IPC or publish a read older than a toggle.
	version := s.signerRevision
	s.custodyMu.Unlock()
	svc, err := s.custodyBackend()
	var sec custody.SecurityStatus
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		sec, err = svc.SecurityStatus(ctx)
		cancel()
	}
	s.custodyMu.Lock()
	if version == s.signerRevision {
		s.cacheMainnetLocked(sec, capped, err)
	}
	return s.signerMainnetLive && !s.closing.Load()
}

func (s *Store) custodyBackend() (custody.Backend, error) { return s.signerBackend(false) }

// An absent owner socket is optional. Only the application path can initialize local custody.
func (s *Store) signerBackend(owner bool) (custody.Backend, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	capped, _ := s.stage4MainnetCapped()
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	if s.closing.Load() {
		return nil, errors.New("workspace store closed")
	}
	if reason := s.custodyUnavailableReason; reason != "" {
		return nil, fmt.Errorf("%w: %s", custody.ErrProtectedKEKUnavailable, reason)
	}
	path, slot := s.custodySocketPath, &s.custodyClient
	if owner {
		path, slot = s.custodyOwnerSocketPath, &s.custodyOwnerClient
		if path == "" {
			return nil, nil
		}
	}
	if path != "" {
		if *slot == nil {
			client, err := custody.NewSocketClient(path)
			if err != nil {
				return nil, err
			}
			client.SetRPCUsageObserver(s.recordSolanaRPCUsage)
			client.SetRPCQuotaChecker(s.checkSolanaRPCQuota)
			*slot = client
		}
		return *slot, nil
	}
	if s.dir == "" {
		return nil, errors.New("workspace store unavailable")
	}
	if s.custodySvc != nil {
		return s.custodySvc, nil
	}
	svc, err := custody.NewService(custody.Config{
		DataDir: s.dir, FixtureMode: s.providerFixture, FastKDF: s.providerFixture,
		AllowMainnetCustody:  !s.forbidLiveCustody && (s.allowLiveCustody || capped),
		ForbidMainnetCustody: s.forbidLiveCustody,
		MinOwnerPassChars:    6,
		RPCTransport:         s.marketDataTransport, OnRPCUsage: s.recordSolanaRPCUsage,
		CheckRPCQuota: s.checkSolanaRPCQuota, SOLPriceUSD: s.funds.SOLPriceUSD, Now: s.now,
	})
	if err != nil {
		return nil, err
	}
	if !s.providerFixture {
		s.custodySock, _ = custody.StartSocketServer(svc)
	}
	s.custodySvc = svc
	return svc, nil
}

// The host supplies attachment state. Wallets decides whether auto-entry must be blocked.
func (s *Store) hasNativeSigningWallet(ctx context.Context) bool {
	if s == nil {
		return false
	}
	s.custodyMu.Lock()
	configured := s.custodySvc != nil || s.custodyClient != nil || s.custodySocketPath != "" || s.custodyUnavailableReason != ""
	s.custodyMu.Unlock()
	return s.funds.HasSigner(ctx, configured)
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

// Retain the existing wire fields. The server-side decision and signer
// never come from a submitted preflight or appear in the response.
type walletRemovalPreflight struct {
	wenmining.WalletRemovalPreflight
	decision wallets.Removal
}

func (h *HTTPHandler) buildWalletRemovalPreflight(ctx context.Context, svc custody.Backend, cur custody.WalletPublic) walletRemovalPreflight {
	var pf wenmining.WalletRemovalPreflight
	var evidence wallets.Obligations
	if cur.Role == custody.RoleMining {
		if h != nil && h.store != nil {
			if eng, err := h.store.wenMiningEngine(); err == nil && eng != nil {
				if exit, err := eng.PreflightWalletRemoval(ctx, cur.ID); err == nil && exit.WalletID == cur.ID {
					pf = exit
					evidence.WalletID, evidence.BlockingReasons, evidence.CanArchive = exit.WalletID, exit.BlockingReasons, exit.CanArchive
				}
			}
		}
		active, err := h.listActiveMiningTasks(ctx, cur.ID)
		evidence.ActiveTasks, evidence.TasksVerified = len(active), err == nil
	}
	r := wallets.CheckRemoval(ctx, svc, cur, evidence)
	pf.WalletID, pf.Draining, pf.Archived = cur.ID, cur.Policy.Draining, cur.Policy.Archived
	pf.ActiveTasks = evidence.ActiveTasks
	pf.BlockingReasons, pf.DeleteBlockingReasons = r.BlockingReasons, r.DeleteBlockingReasons
	pf.CanArchive, pf.CanDelete = r.CanArchive(), r.CanDelete()
	pf.BalanceVerified, pf.RecoveryExported, pf.RemovalDigest = r.BalanceVerified, r.RecoveryExported, r.RemovalDigest
	pf.SolLamports, pf.TokenCount = r.Lamports, r.TokenCount
	return walletRemovalPreflight{pf, r}
}

func (pf walletRemovalPreflight) writeError(w http.ResponseWriter, err error) {
	var conflict *wallets.RemovalConflict
	if !errors.As(err, &conflict) {
		writeCustodyError(w, err)
		return
	}
	writeJSON(w, http.StatusConflict, struct {
		*wallets.RemovalConflict
		Preflight wenmining.WalletRemovalPreflight `json:"preflight"`
	}{conflict, pf.WalletRemovalPreflight})
}

// walletBackend keeps both wallet APIs on the same signer availability contract.
func (h *HTTPHandler) walletBackend(w http.ResponseWriter) custody.Backend {
	svc, err := h.store.custodyBackend()
	if err == nil && svc != nil {
		return svc
	}
	if errors.Is(err, custody.ErrProtectedKEKUnavailable) {
		writeCustodyError(w, err)
	} else {
		writeError(w, 500, "custody signer unavailable")
	}
	return nil
}

func (h *HTTPHandler) walletMethod(w http.ResponseWriter, r *http.Request, token, want string, sensitive bool) bool {
	return httpapi.RequireMethod(w, r, want) && (want == http.MethodGet || h.v2Mutation(w, r, token, sensitive))
}

// A first inventory read on a fresh Paper profile must not bootstrap custody
// while holding custodyMu. Stop checks on concurrent workflows need that lock.
func (s *Store) freshWalletProfile() bool {
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	if s.dir == "" || s.closing.Load() || s.custodySvc != nil || s.custodyClient != nil ||
		s.custodySocketPath != "" || s.custodyOwnerSocketPath != "" || s.custodyUnavailableReason != "" ||
		s.unconfiguredProtectedSigner || s.custodyNetwork != "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(s.dir, "signer-vault"))
	return errors.Is(err, os.ErrNotExist)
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
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/wallets"), "/")
	if rel == "" && r.Method == http.MethodGet && h.store.freshWalletProfile() {
		password, err := h.store.hasPassword(r.Context())
		if err != nil {
			writeError(w, 500, "wallets unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"wallets": []any{}, "count": 0, "signerPresent": false, "ownerPasswordSet": password})
		return
	}
	svc := h.walletBackend(w)
	if svc == nil {
		return
	}
	ctx := r.Context()
	method := func(want string, sensitive bool) bool {
		return h.walletMethod(w, r, token, want, sensitive)
	}
	result := walletReply(w, "")
	switch {
	case rel == "":
		if !method(http.MethodGet, false) {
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
		if !method(http.MethodGet, false) {
			return
		}
		auditCount, auditErr := svc.VerifyAuditChain(ctx)
		if auditErr != nil && strings.Contains(auditErr.Error(), "custody store closed") {
			writeError(w, 500, "custody signer unavailable")
			return
		}
		var message string
		if auditErr != nil {
			message = auditErr.Error()
		}
		writeJSON(w, 200, map[string]any{"auditChainCount": auditCount, "auditChainVerified": auditErr == nil, "error": message})
	case rel == "address-book" || strings.HasPrefix(rel, "address-book/"):
		h.handleAddressBookAPI(w, r, token, rel)

	case rel == "venues" || strings.HasPrefix(rel, "venues/") || rel == "bridge/hyperliquid/quote" || rel == "bridge/hyperliquid/prepare":
		h.handleVenueAccountsAPI(w, r, token, rel)

	case rel == "jupiter/config" || rel == "rpc/helius-usage":
		h.walletProviderSettings(w, r, token, rel)

	case rel == "watch" || strings.HasPrefix(rel, "watch/"):
		h.handleWalletWatchAPI(w, r, token, rel)

	case rel == "export/tax-csv":
		h.handleTaxExport(w, r)

	case rel == "vault/lock" || rel == "vault/unlock" || rel == "vault/idle-lock":
		reply := walletReply(w, "vaultLock")
		switch {
		case rel == "vault/lock" && r.Method == http.MethodGet:
			reply(svc.GetVaultLockStatus(ctx))
		case rel == "vault/idle-lock":
			if !method(http.MethodPut, true) {
				return
			}
			auth, ok := h.requireStepUpCtx(w, r, token, "vault-policy", "*")
			var in struct {
				IdleLockMinutes int `json:"idleLockMinutes"`
			}
			if ok && httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				reply(svc.SetIdleLockMinutes(auth, in.IdleLockMinutes, "owner"))
			}
		case !method(http.MethodPost, true):
			return
		case rel == "vault/lock":
			var in struct {
				Reason string `json:"reason"`
			}
			if r.Body == nil || r.ContentLength == 0 || httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				reply(svc.LockVault(ctx, in.Reason, "owner"))
			}
		default:
			var in struct {
				Password string `json:"password"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			if strings.TrimSpace(in.Password) == "" && strings.TrimSpace(r.Header.Get(stepUpHeaderName)) != "" {
				var ok bool
				ctx, ok = h.requireStepUpCtx(w, r, token, "vault-unlock", "*")
				if !ok {
					return
				}
			}
			reply(svc.UnlockVault(ctx, in.Password))
		}

	case rel == "clusters" || strings.HasPrefix(rel, "clusters/") || strings.HasPrefix(rel, "batch/"):
		h.handleWalletClustersAndBatchAPI(w, r, token, rel)

	case rel == "balances/summary":
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		out, calls, err := h.store.funds.Summary(ctx, svc, walletForce(r))
		result(map[string]any{"balances": out, "batchedCalls": calls}, err)
	case rel == "rpc/default":
		reply := walletReply(w, "defaultRpc")
		if r.Method == http.MethodGet {
			reply(svc.GetDefaultRPC(ctx))
			return
		}
		auth, in, ok := h.walletRPCInput(w, r, token, "default")
		if !ok {
			return
		}
		st, err := svc.SetDefaultRPC(auth, in.PrimaryRPCURL, in.FallbackRPCURL, "owner")
		if err == nil {
			h.store.syncSolanaRPCPluginFromCustody(auth, st.Cluster, in.PrimaryRPCURL)
			h.store.funds.Invalidate("")
		}
		reply(st, err)
	case rel == "create" || rel == "attach" || rel == "restore":
		if !method(http.MethodPost, true) {
			return
		}
		var in wallets.Enrollment
		limit := int64(16 * 1024)
		switch rel {
		case "create":
			in = &wallets.NativeEnrollment{}
		case "attach":
			in = &wallets.ExternalEnrollment{}
		case "restore":
			in = &wallets.Recovery{}
			limit = 64 * 1024
		}
		if !httpapi.DecodeStrictJSON(w, r, limit, in) {
			return
		}
		if rel == "restore" {
			var ok bool
			ctx, ok = h.requireStepUpCtx(w, r, token, "restore", "*")
			if !ok {
				return
			}
		}
		result(h.store.funds.Enroll(ctx, svc, in, h.store.syncSolanaRPCPluginFromCustody))
	case rel == "panic-evacuate":
		writeError(w, 404, "unknown wallets operation")
	default:
		id, op, _ := strings.Cut(rel, "/")
		h.walletItem(w, r, token, svc, id, op)
	}
}

func walletForce(r *http.Request) bool { return strings.TrimSpace(r.URL.Query().Get("force")) == "1" }

func walletReply(w http.ResponseWriter, key string) func(any, error) {
	return func(data any, err error) {
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if key != "" {
			data = map[string]any{key: data}
		}
		writeJSON(w, 200, data)
	}
}

func (h *HTTPHandler) walletItem(w http.ResponseWriter, r *http.Request, token string, svc custody.Backend, id, op string) {
	ctx := r.Context()
	method := func(want string, sensitive bool) bool { return h.walletMethod(w, r, token, want, sensitive) }
	transferAllowed := func() bool {
		if h.store.isGlobalKillActive(ctx) {
			writeError(w, 403, errGlobalKillSwitchActive.Error())
			return false
		}
		return true
	}
	result := walletReply(w, "")
	switch op {
	case "policy":
		if r.Method == http.MethodGet {
			rec, err := wallets.Lookup(ctx, svc, id)
			result(map[string]any{"policy": rec.Policy, "wallet": rec}, err)
			return
		}
		walletPolicy(h, w, r, token, svc, id, &wallets.PolicyChange{})
	case "removal-preflight", "drain", "archive", "unarchive":
		if op == "removal-preflight" {
			if !method(http.MethodGet, false) {
				return
			}
		} else if !method(http.MethodPost, true) {
			return
		}
		cur, err := wallets.Lookup(ctx, svc, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		switch op {
		case "removal-preflight":
			writeJSON(w, 200, map[string]any{"preflight": h.buildWalletRemovalPreflight(ctx, svc, cur)})
		case "archive":
			pf := h.buildWalletRemovalPreflight(ctx, svc, cur)
			archived, err := pf.decision.Archive(ctx)
			if err != nil {
				pf.writeError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"wallet": archived, "preflight": pf})
		case "unarchive":
			if change, digest, needed := wallets.Reactivation(cur); needed {
				authCtx, ok := h.requireStepUpCtxBound(w, r, token, "policy", id, digest)
				if !ok {
					return
				}
				updated, err := change.Apply(authCtx, svc, cur.ID)
				if err != nil {
					writeCustodyError(w, err)
					return
				}
				cur, ctx = updated, authCtx
			}
			if cur.Role == custody.RoleMining {
				if eng, eErr := h.store.wenMiningEngine(); eErr == nil && eng != nil {
					eng.EnsureSelfKeeperActive(ctx)
				}
			}
			pf := h.buildWalletRemovalPreflight(r.Context(), svc, cur)
			writeJSON(w, 200, map[string]any{"wallet": cur, "preflight": pf})
		case "drain":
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
			upW, err := wallets.SetLifecycle(ctx, svc, cur, wallets.Drain)
			if err != nil {
				writeCustodyError(w, err)
				return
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
		}

	case "freeze":
		walletFreeze(h, w, r, token, id, svc.SetFreeze)
	case "connections":
		var in custody.WalletConnections
		if !method(http.MethodPut, true) || !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
			return
		}
		if auth, ok := h.requireStepUpCtx(w, r, token, "connections", id); ok {
			walletReply(w, "wallet")(svc.UpdateConnections(auth, id, in, "owner"))
		}
	case "rpc":
		walletRPC(h, w, r, token, id, svc.SetWalletRPC)
	case "balance":
		if method(http.MethodPost, false) {
			result(h.store.funds.Balance(ctx, svc, id, walletForce(r)))
		}
	case "history":
		if method(http.MethodGet, false) {
			walletReply(w, "transactions")(h.store.funds.History(ctx, svc, id, walletLimit(r, 15, 20)))
		}
	case "backup":
		h.walletBackup(w, r, token, id, ".fased-recovery.json", svc.ExportEncryptedRecovery)
	case "sweep/plan":
		if method(http.MethodPost, false) {
			result(h.store.funds.SweepPlan(ctx, svc, id))
		}
	case "sweep/prepare":
		if method(http.MethodPost, false) && transferAllowed() {
			plan, reviews, err := h.store.funds.PrepareSweep(ctx, svc, id)
			result(map[string]any{"plan": plan, "reviews": reviews}, err)
		}
	case "activity":
		if method(http.MethodGet, false) {
			reviews, ledger, audit, err := svc.ListActivity(ctx, id)
			result(map[string]any{"reviews": reviews, "ledger": ledger, "audit": audit}, err)
		}
	case "jupiter/quote":
		h.handleJupiterQuoteAPI(w, r, token, id)
	case "pnl":
		if method(http.MethodGet, false) {
			result(h.store.portfolioSource().BuildWalletSolanaPnL(ctx, id))
		}
	case "reviews":
		var in custody.PrepareReviewRequest
		if method(http.MethodPost, false) && transferAllowed() && httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			walletReply(w, "review")(h.store.funds.ManualReview(ctx, svc, id, in))
		}
	case "":
		if r.Method != http.MethodPatch && r.Method != http.MethodDelete {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		if r.Method == http.MethodPatch {
			var in struct {
				Name string `json:"name"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				return
			}
			walletReply(w, "wallet")(svc.RenameWallet(ctx, id, in.Name, "owner"))
			return
		}
		digest := h.presentedStepUpDigest(r, token, "delete", id)
		authCtx, ok := h.requireStepUpCtxBound(w, r, token, "delete", id, digest)
		if !ok {
			return
		}
		cur, err := wallets.Lookup(authCtx, svc, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		pf := h.buildWalletRemovalPreflight(authCtx, svc, cur)
		ackFunded := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("ackFundedDelete")), "true")
		deleted, err := pf.decision.Delete(authCtx, digest, ackFunded)
		if err != nil {
			pf.writeError(w, err)
			return
		}
		if !deleted {
			writeError(w, 404, "wallet not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	default:
		kind, rest, _ := strings.Cut(op, "/")
		ref, action, found := strings.Cut(rest, "/")
		if !found || ref == "" || strings.Contains(action, "/") {
			writeError(w, 404, "unknown wallets operation")
			return
		}
		switch {
		case kind == "ledger" && action == "reconcile":
			if method(http.MethodPost, false) {
				walletReply(w, "entry")(h.store.funds.Reconcile(ctx, svc, id, ref, h.store.loadedOrExistingTradeService))
			}
		case kind == "reviews" && (action == "execute" || action == "submit-signed"):
			if !httpapi.RequireMethod(w, r, http.MethodPost) {
				return
			}
			if !transferAllowed() || !h.v2Mutation(w, r, token, true) {
				return
			}
			var signed *string
			if action == "submit-signed" {
				var in struct {
					SignedTxBase64 string `json:"signedTxBase64"`
				}
				if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
					return
				}
				signed = &in.SignedTxBase64
			}
			digest, err := h.store.funds.ManualProof(ctx, svc, id, ref, signed != nil)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			if digest != "" {
				var ok bool
				ctx, ok = h.requireStepUpCtxBound(w, r, token, "execute", id, digest)
				if !ok {
					return
				}
			}
			entry, err := h.store.funds.SubmitManual(ctx, svc, id, ref, signed)
			if err != nil && entry.ID != "" {
				writeJSON(w, 202, map[string]any{"entry": entry, "error": err.Error()})
				return
			}
			result(map[string]any{"entry": entry}, err)
		default:
			writeError(w, 404, "unknown wallets operation")
		}
	}
}

func walletLimit(r *http.Request, fallback, max int) int {
	n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if err != nil || n <= 0 || n > max {
		return fallback
	}
	return n
}

func walletPolicy[T any](h *HTTPHandler, w http.ResponseWriter, r *http.Request, token string, svc custody.Backend, id string, in interface {
	Prepare(context.Context, custody.Backend, string) (string, string, func(context.Context) (T, error), error)
}) {
	if !h.walletMethod(w, r, token, http.MethodPut, true) || !httpapi.DecodeStrictJSON(w, r, 32*1024, in) {
		return
	}
	ctx := r.Context()
	wid, digest, apply, err := in.Prepare(ctx, svc, id)
	if err != nil {
		writeCustodyError(w, err)
		return
	}
	if digest != "" {
		var ok bool
		ctx, ok = h.requireStepUpCtxBound(w, r, token, "policy", wid, digest)
		if !ok {
			return
		}
	}
	walletReply(w, "wallet")(apply(ctx))
}

func (s *Store) mainnetStatus(ctx context.Context, svc custody.Backend, change *bool) (custody.SecurityStatus, wallets.MainnetAccess, error) {
	var sec custody.SecurityStatus
	var err error
	if change == nil {
		sec, err = svc.SecurityStatus(ctx)
	} else {
		sec, err = svc.SetMainnetLiveEnabled(ctx, *change, "owner")
	}
	capped, _ := s.stage4MainnetCapped()
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	// A late signer reply cannot authorize an account or populate a live cache.
	if err == nil {
		err = ctx.Err()
	}
	return sec, s.cacheMainnetLocked(sec, capped, err), err
}

func (s *Store) cacheMainnetLocked(sec custody.SecurityStatus, capped bool, err error) wallets.MainnetAccess {
	access := wallets.Mainnet(sec, s.allowLiveCustody || capped, s.forbidLiveCustody)
	s.signerRevision++
	s.signerMainnetLive = err == nil && access.Enabled
	s.signerMainnetCheckedAt = s.now()
	return access
}

func (h *HTTPHandler) mainnetProof(w http.ResponseWriter, r *http.Request, token string, enable bool) (context.Context, bool) {
	if enable && h.store.forbidLiveCustody {
		writeError(w, 403, "mainnet custody execution is locked by --forbid-live-custody")
		return nil, false
	}
	return h.requireStepUpCtx(w, r, token, "custody-mainnet-toggle", "*")
}

func (h *HTTPHandler) securityMainnetLiveAPI(w http.ResponseWriter, r *http.Request) {
	token, ok := h.ownerSessionToken(w, r)
	if !ok {
		return
	}
	ctx, s := r.Context(), h.store
	var change *bool
	if r.Method != http.MethodGet {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		if !h.walletMethod(w, r, token, http.MethodPut, true) || !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		change = &in.Enabled
	}
	s.mainnetMu.Lock()
	defer s.mainnetMu.Unlock()
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		writeError(w, 503, "custody signer unavailable")
		return
	}
	if change != nil {
		ctx, ok = h.mainnetProof(w, r, token, *change)
		if !ok {
			return
		}
	}
	sec, access, err := s.mainnetStatus(ctx, svc, change)
	if err != nil {
		writeCustodyError(w, err)
		return
	}
	var execution *ExecutionStatusView
	if change != nil {
		s.RecordSecurityAudit(ctx, "security.mainnet_live.updated", h.ratePeerKey(r), r.URL.Path, "ok", fmt.Sprintf("enabled=%t source=%s", sec.MainnetLiveEnabled, sec.MainnetLiveSource))
		execution = new(s.executionStatus(ctx))
	}
	writeJSON(w, 200, struct {
		wallets.MainnetAccess
		Security  custody.SecurityStatus `json:"security"`
		Execution *ExecutionStatusView   `json:"execution,omitempty"`
	}{access, sec, execution})
}

func (h *HTTPHandler) walletBackup(w http.ResponseWriter, r *http.Request, token, id, suffix string, export func(context.Context, string, string, string) ([]byte, string, error)) {
	if !h.walletMethod(w, r, token, http.MethodPost, true) {
		return
	}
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
	archiveBytes, fp, err := export(authCtx, id, in.Passphrase, "owner")
	if err != nil {
		writeCustodyError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{
		"archive":     json.RawMessage(archiveBytes),
		"fingerprint": fp,
		"filename":    id + suffix,
	})
}

func walletFreeze[T any](h *HTTPHandler, w http.ResponseWriter, r *http.Request, token, id string, set func(context.Context, string, bool, string, string) (T, error)) {
	if !h.walletMethod(w, r, token, http.MethodPost, false) {
		return
	}

	var in struct {
		Frozen bool   `json:"frozen"`
		Reason string `json:"reason"`
	}
	if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
		return
	}
	callCtx := r.Context()
	if !in.Frozen {
		var ok bool
		callCtx, ok = h.requireStepUpCtx(w, r, token, "unfreeze", id)
		if !ok {
			return
		}
	}
	walletReply(w, "wallet")(set(callCtx, id, in.Frozen, in.Reason, "owner"))
}

type walletRPCChange struct {
	PrimaryRPCURL  string `json:"primaryRpcUrl"`
	FallbackRPCURL string `json:"fallbackRpcUrl"`
}

func (h *HTTPHandler) walletRPCInput(w http.ResponseWriter, r *http.Request, token, id string) (context.Context, walletRPCChange, bool) {
	var in walletRPCChange
	if !h.walletMethod(w, r, token, http.MethodPut, true) || !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
		return nil, in, false
	}
	ctx, ok := h.requireStepUpCtx(w, r, token, "rpc", id)
	return ctx, in, ok
}

func walletRPC[T any](h *HTTPHandler, w http.ResponseWriter, r *http.Request, token, id string, set func(context.Context, string, string, string, string) (T, error)) {
	authCtx, in, ok := h.walletRPCInput(w, r, token, id)
	if !ok {
		return
	}
	rec, err := set(authCtx, id, in.PrimaryRPCURL, in.FallbackRPCURL, "owner")
	if err != nil {
		writeCustodyError(w, err)
		return
	}
	if sol, ok := any(rec).(custody.WalletPublic); ok && in.PrimaryRPCURL != custody.KeepWalletPrimary {
		h.store.syncSolanaRPCPluginFromCustody(authCtx, sol.RPC.Cluster, in.PrimaryRPCURL)
	}
	h.store.funds.Invalidate(id)
	writeJSON(w, 200, map[string]any{"wallet": rec})
}
