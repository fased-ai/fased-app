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
	"github.com/fased-ai/fased-app/internal/venuecrypto"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

const (
	walletBalanceCacheTTL = 30 * time.Second
	walletSummaryCacheTTL = 20 * time.Second
)

type walletBalanceCacheEntry struct {
	bal       custody.BalanceResult
	fetchedAt time.Time
}

func (s *Store) getCachedWalletBalance(id string) (custody.BalanceResult, bool) {
	if s == nil || strings.TrimSpace(id) == "" {
		return custody.BalanceResult{}, false
	}
	now := time.Now()
	s.walletBalanceCacheMu.Lock()
	defer s.walletBalanceCacheMu.Unlock()
	ent, ok := s.walletBalanceCache[id]
	if !ok || now.Sub(ent.fetchedAt) >= walletBalanceCacheTTL {
		return custody.BalanceResult{}, false
	}
	return ent.bal, true
}

func (s *Store) setCachedWalletBalance(id string, bal custody.BalanceResult) {
	if s == nil || strings.TrimSpace(id) == "" {
		return
	}
	s.walletBalanceCacheMu.Lock()
	if s.walletBalanceCache == nil {
		s.walletBalanceCache = make(map[string]walletBalanceCacheEntry)
	}
	s.walletBalanceCache[id] = walletBalanceCacheEntry{bal: bal, fetchedAt: time.Now()}
	s.walletBalanceCacheMu.Unlock()
}

func (s *Store) getCachedWalletSummary(id string) (custody.BalanceResult, bool) {
	if s == nil || strings.TrimSpace(id) == "" {
		return custody.BalanceResult{}, false
	}
	now := time.Now()
	s.walletBalanceCacheMu.Lock()
	defer s.walletBalanceCacheMu.Unlock()
	ent, ok := s.walletSummaryCache[id]
	if !ok || now.Sub(ent.fetchedAt) >= walletSummaryCacheTTL {
		return custody.BalanceResult{}, false
	}
	return ent.bal, true
}

func (s *Store) setCachedWalletSummary(id string, bal custody.BalanceResult) {
	if s == nil || strings.TrimSpace(id) == "" {
		return
	}
	s.walletBalanceCacheMu.Lock()
	if s.walletSummaryCache == nil {
		s.walletSummaryCache = make(map[string]walletBalanceCacheEntry)
	}
	s.walletSummaryCache[id] = walletBalanceCacheEntry{bal: bal, fetchedAt: time.Now()}
	s.walletBalanceCacheMu.Unlock()
}

func (s *Store) invalidateWalletBalanceCache(id string) {
	if s == nil {
		return
	}
	s.walletBalanceCacheMu.Lock()
	if strings.TrimSpace(id) == "" {
		s.walletBalanceCache = nil
		s.walletSummaryCache = nil
	} else {
		if s.walletBalanceCache != nil {
			delete(s.walletBalanceCache, id)
		}
		if s.walletSummaryCache != nil {
			delete(s.walletSummaryCache, id)
		}
	}
	s.walletBalanceCacheMu.Unlock()
}

// ConfigureCustodySocket sets the external isolated signer Unix socket or Windows Named Pipe
// endpoint so core never initializes an in-process signer-vault directory inside s.dir.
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

func (s *Store) checkMainnetCustodyAllowed(ctx context.Context, svc custody.Backend, walletID string) error {
	if s == nil || s.providerFixture || s.liveCustodyEnabled() {
		return nil
	}
	w, err := svc.GetWallet(ctx, walletID)
	if err != nil {
		return nil
	}
	cl := strings.ToLower(strings.TrimSpace(w.RPC.Cluster))
	if (w.Custody == custody.CustodyNativeSigner || w.Custody == custody.CustodyHardware) && cl != "devnet" && cl != "testnet" {
		return fmt.Errorf("%w: mainnet/custom-cluster custody execution is locked (enable Live Trading on this wallet in Wallets or start with --allow-live-custody)", custody.ErrPolicyDenied)
	}
	return nil
}

func (s *Store) custodyBackend() (custody.Backend, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.custodyMu.Lock()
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
	return s.custodyService()
}

func (s *Store) custodyOwnerBackend() (custody.Backend, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	s.custodyMu.Lock()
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

func (s *Store) loadedCustodyService() *custody.Service {
	if s == nil {
		return nil
	}
	s.custodyMu.Lock()
	defer s.custodyMu.Unlock()
	return s.custodySvc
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
	wallets, err := cs.ListWallets(ctx)
	if err != nil {
		return true
	}
	for _, w := range wallets {
		if w.Custody == custody.CustodyNativeSigner {
			return true
		}
	}
	evmWallets, eErr := cs.ListEVMWallets(ctx)
	if eErr != nil {
		return true
	}
	for _, ew := range evmWallets {
		if ew.Custody == custody.EVMCustodyNativeSigner {
			return true
		}
	}
	venues, vErr := s.ListVenueAccounts(ctx)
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
	case errors.Is(err, custody.ErrRateLimited) || strings.Contains(strings.ToLower(err.Error()), "quota exceeded") || strings.Contains(strings.ToLower(err.Error()), "rate limit"):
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
	if cur.Custody == custody.CustodyNativeSigner && cur.RPC.Configured && svc != nil {
		if bal, err := svc.FetchBalance(custody.ForRemovalBalance(ctx), cur.ID); err == nil && bal.RemovalVerified && bal.WalletID == cur.ID && bal.PublicKey != "" && bal.PublicKey == cur.PublicKey && bal.Cluster == cur.RPC.Cluster {
			pf.BalanceVerified = true
			pf.RecoveryExported = bal.RecoveryExported
			pf.RemovalDigest = bal.RemovalDigest
			if !pf.RecoveryExported || pf.RemovalDigest == "" {
				pf.DeleteBlockingReasons = append(pf.DeleteBlockingReasons, "Export an encrypted wallet backup before removing this key.")
			}
			pf.SolLamports = bal.Lamports
			for _, tk := range bal.Tokens {
				if tk.AmountRaw > 0 {
					pf.TokenCount++
				}
			}
			if pf.SolLamports > 50_000 || pf.TokenCount > 0 {
				pf.DeleteBlockingReasons = append(pf.DeleteBlockingReasons, "wallet holds on-chain SOL or token balance (sweep to vault or archive instead)")
			}
		}
	}
	if cur.Custody == custody.CustodyNativeSigner && !pf.BalanceVerified {
		pf.DeleteBlockingReasons = append(pf.DeleteBlockingReasons, "Unable to verify current SOL and token balances. Restore RPC access and refresh before removing this wallet.")
	}
	pf.CanDelete = len(pf.DeleteBlockingReasons) == 0
	return pf
}

// walletsAPI exposes hardened custody lifecycle, fail-closed policy management, per-wallet
// genesis-pinned RPC, hardware/Wallet-Standard verification, and Argon2id encrypted backup.
// Plaintext private keys and mnemonics NEVER cross HTTP JSON in either direction.
type rawKeyExporter interface {
	ExportRawKeyMaterial(ctx context.Context, walletID string, ack bool) (custody.RawKeyExport, error)
}

func (h *HTTPHandler) localRawKeyExportAllowed(r *http.Request) bool {
	if h == nil || h.instanceLocation != "local" || h.remoteIngress || h.publicHost != "" {
		return false
	}
	if r != nil && r.Context().Value(remoteIdentityKey{}) != nil {
		return false
	}
	if h.store != nil {
		h.store.custodyMu.Lock()
		hasAppSock := strings.TrimSpace(h.store.custodySocketPath) != ""
		hasOwnerSock := strings.TrimSpace(h.store.custodyOwnerSocketPath) != ""
		h.store.custodyMu.Unlock()
		if hasAppSock && !hasOwnerSock {
			return false
		}
	}
	return true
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
		list, err := svc.ListWallets(ctx)
		if err != nil {
			writeError(w, 500, "wallets unavailable")
			return
		}
		sec, secErr := svc.SecurityStatus(ctx)
		defRPC, _ := svc.GetDefaultRPC(ctx)
		ownerPasswordSet, _ := h.store.hasPassword(ctx)
		sockReady := secErr == nil && (sec.ProcessIsolated || sec.SocketPath != "")
		auditCount := 0
		auditVerified := false
		if secErr == nil {
			auditCount = sec.AuditCount
			auditVerified = sec.AuditAnchorValid
		}
		writeJSON(w, 200, map[string]any{
			"wallets":                list,
			"count":                  len(list),
			"defaultRpc":             defRPC,
			"socketReady":            sockReady,
			"signerPresent":          true,
			"miningSignerCompatible": secErr == nil && sec.MiningCompatibility.Check() == nil,
			"security":               sec,
			"auditChainCount":        auditCount,
			"auditChainVerified":     auditVerified,
			"ownerPasswordSet":       ownerPasswordSet,
			"rawKeyExportAllowed":    h.localRawKeyExportAllowed(r),
		})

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

	case rel == "bridge/quote" || rel == "bridge/prepare" || rel == "private-send/quote" || rel == "private-send/prepare" || rel == "private-send/config" || rel == "private-deposit/quote" || rel == "private-deposit/status":
		h.handleWalletBridgeAndPrivacyAPI(w, r, token, rel)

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

	case strings.HasPrefix(rel, "osint/"):
		h.handleWalletOSINTAPI(w, r, token, rel)

	case rel == "export/tax-csv" || rel == "panic-evacuate":
		h.handleTaxAndPanicAPI(w, r, token, rel)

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
		wallets, err := svc.ListWallets(ctx)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		out := make(map[string]custody.BalanceResult, len(wallets))
		batchedCalls := 0

		// Resolve SOL USD price & 24h delta from universal token engine cache (0 RPC credits).
		var solPriceUSD float64
		var solChgPct *float64
		if eng, eErr := h.store.solTokens(); eErr == nil && eng != nil {
			if p, ok := eng.FetchPrices(ctx, []string{onchain.SOL})[onchain.SOL]; ok && p.USDPrice > 0 {
				solPriceUSD = p.USDPrice
				solChgPct = p.Change24hPct
			}
		}

		type groupBatch struct {
			repID   string
			host    string
			cluster string
			items   []custody.WalletPublic
		}
		groups := map[string]*groupBatch{}
		var groupOrder []string
		for _, wal := range wallets {
			if !wal.RPC.Configured {
				continue
			}
			if !force {
				if cached, ok := h.store.getCachedWalletBalance(wal.ID); ok {
					out[wal.ID] = cached
					continue
				}
				if cached, ok := h.store.getCachedWalletSummary(wal.ID); ok {
					out[wal.ID] = cached
					continue
				}
			}
			if h.store.providerFixture {
				if bal, bErr := svc.FetchBalance(ctx, wal.ID); bErr == nil {
					if eng, eErr := h.store.solTokens(); eErr == nil && eng != nil {
						bal = eng.EnrichBalance(ctx, bal, h.store.walletAccountReader(svc, wal.ID))
					}
					out[wal.ID] = bal
					continue
				}
			}
			gKey := wal.RPC.Cluster + "|" + wal.RPC.Host
			g, exists := groups[gKey]
			if !exists {
				g = &groupBatch{repID: wal.ID, host: wal.RPC.Host, cluster: wal.RPC.Cluster}
				groups[gKey] = g
				groupOrder = append(groupOrder, gKey)
			}
			g.items = append(g.items, wal)
		}

		for _, gKey := range groupOrder {
			g := groups[gKey]
			for i := 0; i < len(g.items); i += 100 {
				end := i + 100
				if end > len(g.items) {
					end = len(g.items)
				}
				chunk := g.items[i:end]
				if strings.Contains(strings.ToLower(g.host), "helius") {
					if qDec, qErr := h.store.CheckServiceQuotaForSource(ctx, "helius", "balance"); qErr == nil && !qDec.Allowed && (qDec.FailClosed || strings.Contains(strings.ToLower(qDec.Reason), "engine")) {
						continue
					}
				}
				addrs := make([]string, len(chunk))
				for idx, wal := range chunk {
					addrs[idx] = wal.PublicKey
				}
				tStart := time.Now()
				res, rErr := svc.ReadWalletAccountsSlicedRPC(ctx, chunk[0].ID, addrs, 0, 1)
				if rErr != nil || len(res.Lamports) != len(chunk) {
					continue
				}
				batchedCalls++
				latMs := time.Since(tStart).Milliseconds()
				for idx, wal := range chunk {
					lamps := res.Lamports[idx]
					solVal := (float64(lamps) / 1e9) * solPriceUSD
					totalUSD := solVal
					var prevTokens []custody.TokenBalance
					h.store.walletBalanceCacheMu.Lock()
					if h.store.walletBalanceCache != nil {
						if prevEnt, ok := h.store.walletBalanceCache[wal.ID]; ok && len(prevEnt.bal.Tokens) > 0 {
							prevTokens = prevEnt.bal.Tokens
							for _, tok := range prevTokens {
								totalUSD += tok.ValueUSD
							}
						}
					}
					h.store.walletBalanceCacheMu.Unlock()
					summaryEnt := custody.BalanceResult{
						WalletID:        wal.ID,
						PublicKey:       wal.PublicKey,
						Cluster:         nonEmpty(res.Cluster, g.cluster),
						RPCHost:         nonEmpty(res.RPCHost, g.host),
						Lamports:        lamps,
						SOL:             custody.FormatLamportsToSOL(lamps),
						SOLPriceUSD:     solPriceUSD,
						SOLValueUSD:     solVal,
						SOLChange24hPct: solChgPct,
						TotalUSD:        totalUSD,
						DASUsed:         false,
						Tokens:          prevTokens,
						LatencyMs:       latMs,
					}
					h.store.setCachedWalletSummary(wal.ID, summaryEnt)
					out[wal.ID] = summaryEnt
				}
			}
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
			h.store.invalidateWalletBalanceCache("")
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
			if in.Connections != nil {
				nextPolicy := in.Policy
				nextPolicy.Role = cur.Role
				nextPolicy.Version = cur.Policy.Version + 1
				var ok bool
				callCtx, ok = h.requireStepUpCtxBound(w, r, token, "policy", id, custody.ComputePolicyAndConnectionsDigest(nextPolicy, *in.Connections))
				if !ok {
					return
				}
				rec, err := svc.UpdatePolicyAndConnections(callCtx, id, in.Policy, *in.Connections, in.ConfirmLoosen, in.ExpectedPolicyHash, "owner")
				if err != nil {
					writeCustodyError(w, err)
					return
				}
				writeJSON(w, 200, map[string]any{"wallet": rec})
				return
			}
			if !custody.IsPolicyTighterOrEqual(cur.Policy, in.Policy) {
				nextPolicy := in.Policy
				nextPolicy.Role = cur.Role
				nextPolicy.Version = cur.Policy.Version + 1
				var ok bool
				callCtx, ok = h.requireStepUpCtxBound(w, r, token, "policy", id, custody.ComputePolicyHash(nextPolicy))
				if !ok {
					return
				}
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
			boundPol := nextPol
			boundPol.Role = cur.Role
			boundPol.Version = cur.Policy.Version + 1
			var ok bool
			callCtx, ok = h.requireStepUpCtxBound(w, r, token, "policy", id, custody.ComputePolicyHash(boundPol))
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
		h.store.invalidateWalletBalanceCache(id)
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
		if !force {
			if cached, ok := h.store.getCachedWalletBalance(id); ok {
				writeJSON(w, 200, cached)
				return
			}
		}
		if wal, wErr := svc.GetWallet(ctx, id); wErr == nil && strings.Contains(strings.ToLower(wal.RPC.Host), "helius") {
			if qDec, qErr := h.store.CheckServiceQuotaForSource(ctx, "helius", "balance"); qErr == nil && !qDec.Allowed && (qDec.FailClosed || strings.Contains(strings.ToLower(qDec.Reason), "engine")) {
				writeError(w, 429, "Helius RPC quota exceeded: "+qDec.Reason)
				return
			}
		}
		bal, err := svc.FetchBalance(ctx, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if eng, eErr := h.store.solTokens(); eErr == nil && eng != nil {
			bal = eng.EnrichBalance(ctx, bal, h.store.walletAccountReader(svc, id))
		}
		h.store.setCachedWalletBalance(id, bal)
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

	case strings.HasSuffix(rel, "/export-key"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.localRawKeyExportAllowed(r) {
			writeError(w, 403, "Raw private key export is disabled on Remote instances; use Encrypted Backup or the owner CLI")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(rel, "/export-key")
		var in struct {
			AcknowledgeRisk bool `json:"acknowledgeRisk"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		if !in.AcknowledgeRisk {
			writeError(w, 400, "Explicit risk acknowledgment is required")
			return
		}
		authCtx, ok := h.requireStepUpCtx(w, r, token, "export-raw-key", id)
		if !ok {
			return
		}
		var exporter rawKeyExporter
		if ownerSvc, oErr := h.store.custodyOwnerBackend(); oErr == nil && ownerSvc != nil {
			if ex, okEx := ownerSvc.(rawKeyExporter); okEx {
				exporter = ex
			}
		} else if h.store != nil {
			h.store.custodyMu.Lock()
			hasAppSock := strings.TrimSpace(h.store.custodySocketPath) != ""
			h.store.custodyMu.Unlock()
			if !hasAppSock {
				if ex, okEx := svc.(rawKeyExporter); okEx {
					exporter = ex
				}
			}
		}
		if exporter == nil {
			writeError(w, 403, "Local owner signer socket is required for raw private key export")
			return
		}
		exported, err := exporter.ExportRawKeyMaterial(authCtx, id, true)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		writeJSON(w, 200, exported)

	case strings.HasSuffix(rel, "/sweep/plan"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimSuffix(rel, "/sweep/plan")
		plan, err := svc.PlanWalletSweep(ctx, id)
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
		if err := h.store.checkMainnetCustodyAllowed(ctx, svc, id); err != nil {
			writeCustodyError(w, err)
			return
		}
		plan, err := svc.PlanWalletSweep(ctx, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		if !plan.Eligible {
			msg := strings.TrimSpace(plan.Reason)
			if msg == "" {
				msg = "Wallet is not eligible for sweep"
			}
			writeError(w, 400, msg)
			return
		}
		var reviews []custody.WalletReview
		if plan.SweepLamports > 0 {
			rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:    id,
				Operation:   "solana.nativeTransfer",
				Destination: plan.Destination,
				AmountRaw:   plan.SweepLamports,
			})
			if rErr != nil {
				writeCustodyError(w, rErr)
				return
			}
			reviews = append(reviews, rev)
		}
		for _, tok := range plan.TokenSweeps {
			rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:      id,
				Operation:     "solana.splTransferChecked",
				Destination:   plan.Destination,
				Mint:          tok.Mint,
				TokenProgram:  tok.TokenProgram,
				Decimals:      tok.Decimals,
				AmountRaw:     tok.AmountRaw,
				CreateDestATA: true,
			})
			if rErr == nil {
				reviews = append(reviews, rev)
			}
		}
		if len(reviews) == 0 {
			writeError(w, 400, "No sweep transactions could be prepared under current wallet policy")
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
		pnl, pErr := h.store.BuildWalletSolanaPnL(ctx, id)
		if pErr != nil {
			writeCustodyError(w, pErr)
			return
		}
		writeJSON(w, 200, pnl)

	case strings.HasSuffix(rel, "/defi/positions"):
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		id := strings.TrimSuffix(rel, "/defi/positions")
		pos, err := h.store.ListWalletDeFiPositions(ctx, id)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"positions": pos, "count": len(pos)})

	case strings.HasSuffix(rel, "/ownership-proof"):
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		id := strings.TrimSuffix(rel, "/ownership-proof")
		var in struct {
			Tier   string `json:"tier"`
			Nonce  string `json:"nonce,omitempty"`
			Issuer string `json:"issuer,omitempty"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
			return
		}
		proof, err := svc.SignOwnershipProof(ctx, id, in.Tier, in.Nonce, in.Issuer)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 200, proof)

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
		if err := h.store.checkMainnetCustodyAllowed(ctx, svc, id); err != nil {
			writeCustodyError(w, err)
			return
		}
		var in custody.PrepareReviewRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		if in.IsBotOrAuto || in.AgentID != "" || in.SkillGrantID != "" {
			writeError(w, 403, "manual wallet reviews cannot request automation grants")
			return
		}
		in.WalletID = id
		in.PanicEvacuate = false
		in.AllowBridgeDeposit = false
		in.RawUnsignedTxBase64 = ""
		if in.EstimatedUSD <= 0 {
			op := strings.TrimSpace(in.Operation)
			if op == "" || op == "solana.nativeTransfer" {
				if in.AmountRaw > 0 {
					if px := h.store.liveSOLPriceUSD(ctx); px > 0 {
						in.EstimatedUSD = (float64(in.AmountRaw) / 1e9) * px
					}
				}
			} else if op == "solana.batchNativeTransfer" && len(in.BatchTransfers) > 0 {
				var sumLam uint64
				for _, leg := range in.BatchTransfers {
					sumLam += leg.AmountRaw
				}
				if sumLam > 0 {
					if px := h.store.liveSOLPriceUSD(ctx); px > 0 {
						in.EstimatedUSD = (float64(sumLam) / 1e9) * px
					}
				}
			}
		}
		rev, err := svc.PrepareReview(ctx, in)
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
			if err := h.store.checkMainnetCustodyAllowed(ctx, svc, walletID); err != nil {
				writeCustodyError(w, err)
				return
			}
			rev, rErr := svc.GetReview(ctx, walletID, reviewID)
			if rErr != nil {
				writeCustodyError(w, rErr)
				return
			}
			authCtx := ctx
			autoAllowed := false
			if wPub, wErr := svc.GetWallet(ctx, walletID); wErr == nil {
				autoAllowed = custody.AllowInteractiveAutoExecution(wPub, rev, "owner")
			}
			if !autoAllowed {
				var ok bool
				authCtx, ok = h.requireStepUpCtxBound(w, r, token, "execute", walletID, rev.TxDigest)
				if !ok {
					return
				}
			}
			entry, err := svc.ExecuteNativeReview(authCtx, walletID, reviewID, "owner")
			if err != nil {
				if entry.ID != "" {
					writeJSON(w, 202, map[string]any{"entry": entry, "error": err.Error()})
					return
				}
				writeCustodyError(w, err)
				return
			}
			h.store.invalidateWalletBalanceCache(walletID)
			writeJSON(w, 200, map[string]any{"entry": entry})
		case "submit-signed":
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			if err := h.store.checkMainnetCustodyAllowed(ctx, svc, walletID); err != nil {
				writeCustodyError(w, err)
				return
			}
			var in struct {
				SignedTxBase64 string `json:"signedTxBase64"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 32*1024, &in) {
				return
			}
			entry, err := svc.SubmitHardwareSignedReview(ctx, walletID, reviewID, in.SignedTxBase64, "hardware-device")
			if err != nil {
				if entry.ID != "" {
					writeJSON(w, 202, map[string]any{"entry": entry, "error": err.Error()})
					return
				}
				writeCustodyError(w, err)
				return
			}
			h.store.invalidateWalletBalanceCache(walletID)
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
		writeJSON(w, 200, map[string]any{"entry": entry})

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
			if cur.Custody == custody.CustodyNativeSigner && (pf.SolLamports > 50_000 || pf.TokenCount > 0) && !ackFunded {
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
