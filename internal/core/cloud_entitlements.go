package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/automation"
	"github.com/fased-ai/fased-app/internal/cloud"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tasks"
)

type persistedCloudState struct {
	Entitlement     *cloud.EntitlementClaims    `json:"entitlement,omitempty"`
	Config          cloud.ServiceConfig         `json:"config"`
	LastSync        *cloud.RunnerSyncReceipt    `json:"lastSync,omitempty"`
	AlertTargets    []cloud.RunnerAlertTarget   `json:"alertTargets,omitempty"`
	AlertDeliveries []cloud.RunnerAlertDelivery `json:"alertDeliveries,omitempty"`
}

// CloudStatusView is the complete non-secret Cloud, Entitlements, Fee-Tier & Developer API view.
type CloudStatusView struct {
	Entitlement             cloud.EntitlementClaims  `json:"entitlement"`
	FeeTier                 string                   `json:"feeTier"`
	SolanaFeeBps            uint16                   `json:"solanaFeeBps"`
	HyperliquidFeeTenthsBps uint32                   `json:"hyperliquidFeeTenthsBps"`
	WENMiningFeeBps         uint16                   `json:"wenMiningFeeBps"`
	Config                  cloud.ServiceConfig      `json:"config"`
	LastSync                *cloud.RunnerSyncReceipt `json:"lastSync,omitempty"`
	APIKeys                 []MCPTokenView           `json:"apiKeys"`
	VerifierConfigured      bool                     `json:"verifierConfigured"`
	ReleaseBuild            bool                     `json:"releaseBuild"`
	PaymentRails            []string                 `json:"paymentRails"`
}

var (
	cloudStateMu              sync.Mutex
	cloudVerifierPubKeys      = map[*Store]string{}
	cloudAllowLoopbackForTest = map[*Store]bool{}
	cloudWakeupSeen           = map[*Store]map[string]int64{}
)

func init() {
	registerStoreCloseHook(func(s *Store) {
		cloudStateMu.Lock()
		delete(cloudVerifierPubKeys, s)
		delete(cloudAllowLoopbackForTest, s)
		delete(cloudWakeupSeen, s)
		cloudStateMu.Unlock()
	})
	cloudWakeupHook = func(h *HTTPHandler, w http.ResponseWriter, r *http.Request) {
		h.handleCloudRunnerWakeup(w, r)
	}
}

func (s *Store) cloudStatePath() string {
	return filepath.Join(s.dir, "cloud-state.json")
}

// SetCloudAllowLoopbackForTest permits loopback cloud URLs in tests only (ignored in release builds).
func (s *Store) SetCloudAllowLoopbackForTest(allow bool) {
	if onchain.IsReleaseBuild() {
		return
	}
	cloudStateMu.Lock()
	defer cloudStateMu.Unlock()
	if allow {
		cloudAllowLoopbackForTest[s] = true
	} else {
		delete(cloudAllowLoopbackForTest, s)
	}
}

// SetCloudEntitlementVerifierKey configures an explicit Ed25519 verifier pubkey (dev/test only;
// ignored in official release builds or when compile-time pinned).
func (s *Store) SetCloudEntitlementVerifierKey(pubKeyHex string) {
	cloudStateMu.Lock()
	defer cloudStateMu.Unlock()
	cloudVerifierPubKeys[s] = strings.ToLower(strings.TrimSpace(pubKeyHex))
}

func (s *Store) cloudVerifierKeyLocked() string {
	return cloud.ResolveVerifierPubKeyHex(cloudVerifierPubKeys[s])
}

func (s *Store) loadCloudStateLocked() persistedCloudState {
	def := persistedCloudState{
		Config: cloud.DefaultServiceConfig(),
	}
	if s == nil || s.dir == "" {
		return def
	}
	raw, err := os.ReadFile(s.cloudStatePath())
	if err != nil {
		return def
	}
	var st persistedCloudState
	if err := json.Unmarshal(raw, &st); err != nil {
		return def
	}
	if strings.TrimSpace(st.Config.APIBaseURL) == "" {
		st.Config.APIBaseURL = cloud.DefaultAPIBaseURL
	}
	if strings.TrimSpace(st.Config.RPCBaseURL) == "" {
		st.Config.RPCBaseURL = cloud.DefaultRPCBaseURL
	}
	if strings.TrimSpace(st.Config.MEVRelayMode) == "" {
		st.Config.MEVRelayMode = cloud.MEVModeStandard
	}
	if strings.TrimSpace(st.Config.CloudRunnerRegion) == "" {
		st.Config.CloudRunnerRegion = cloud.RegionUSEast
	}
	return st
}

func (s *Store) saveCloudStateLocked(st persistedCloudState) error {
	if s == nil || s.dir == "" {
		return nil
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.cloudStatePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.cloudStatePath())
}

// ActiveEntitlement returns the cryptographically verified active entitlement or Free Self-Hosted default.
func (s *Store) ActiveEntitlement(_ context.Context) cloud.EntitlementClaims {
	cloudStateMu.Lock()
	defer cloudStateMu.Unlock()
	st := s.loadCloudStateLocked()
	if st.Entitlement == nil {
		return cloud.FreeEntitlement()
	}
	ent := *st.Entitlement
	now := time.Now().UTC()
	if s != nil && s.now != nil {
		now = s.now().UTC()
	}
	pub := s.cloudVerifierKeyLocked()
	if err := cloud.VerifyEntitlement(&ent, pub, now); err != nil {
		return cloud.FreeEntitlement()
	}
	return ent
}

// ActiveFeeTier resolves the verified fee tier (`standard` | `wensat_staker` | `fcode_pro`).
func (s *Store) ActiveFeeTier(ctx context.Context) string {
	return cloud.ResolveFeeTier(s.ActiveEntitlement(ctx))
}

// GetCloudStatus returns current verified tier, resolved fee schedule, cloud config, sync receipt & metered API keys.
func (s *Store) GetCloudStatus(ctx context.Context) (CloudStatusView, error) {
	ent := s.ActiveEntitlement(ctx)
	feeTier := cloud.ResolveFeeTier(ent)
	solBps, _ := onchain.ComputeDiscountedFeeBps(onchain.DefaultSolanaPlatformFeeBps, feeTier)
	hlTenths, _ := onchain.ComputeDiscountedFeeBps(uint16(onchain.DefaultHyperliquidBuilderFeeTenthsBps), feeTier)

	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	verifierConfigured := s.cloudVerifierKeyLocked() != ""
	cloudStateMu.Unlock()

	keys, err := s.ListMCPTokens(ctx)
	if err != nil {
		keys = []MCPTokenView{}
	}

	return CloudStatusView{
		Entitlement:             ent,
		FeeTier:                 feeTier,
		SolanaFeeBps:            solBps,
		HyperliquidFeeTenthsBps: uint32(hlTenths),
		WENMiningFeeBps:         0,
		Config:                  st.Config,
		LastSync:                st.LastSync,
		APIKeys:                 keys,
		VerifierConfigured:      verifierConfigured,
		ReleaseBuild:            onchain.IsReleaseBuild(),
		PaymentRails: []string{
			cloud.RailStripeCard,
			cloud.RailUSDCSolana,
			cloud.RailUSDCBase,
			cloud.RailFCOD,
			cloud.RailXFCODStake,
		},
	}, nil
}

// UpdateCloudConfig validates and persists managed service configuration.
func (s *Store) UpdateCloudConfig(_ context.Context, in cloud.ServiceConfig) (cloud.ServiceConfig, error) {
	cloudStateMu.Lock()
	allowLoopback := !onchain.IsReleaseBuild() && (s.providerFixture || cloudAllowLoopbackForTest[s])
	cloudStateMu.Unlock()
	norm, err := cloud.NormalizeServiceConfig(in, allowLoopback)
	if err != nil {
		return cloud.ServiceConfig{}, err
	}
	now := time.Now().UTC()
	if s != nil && s.now != nil {
		now = s.now().UTC()
	}
	norm.UpdatedAt = now.Unix()

	cloudStateMu.Lock()
	defer cloudStateMu.Unlock()
	st := s.loadCloudStateLocked()
	st.Config = norm
	if err := s.saveCloudStateLocked(st); err != nil {
		return cloud.ServiceConfig{}, err
	}
	return norm, nil
}

// ActivateEntitlement verifies an Ed25519-signed entitlement token before saving it.
func (s *Store) ActivateEntitlement(_ context.Context, claims cloud.EntitlementClaims) (cloud.EntitlementClaims, error) {
	now := time.Now().UTC()
	if s != nil && s.now != nil {
		now = s.now().UTC()
	}
	cloudStateMu.Lock()
	defer cloudStateMu.Unlock()
	pub := s.cloudVerifierKeyLocked()
	if err := cloud.VerifyEntitlement(&claims, pub, now); err != nil {
		return cloud.EntitlementClaims{}, err
	}
	st := s.loadCloudStateLocked()
	copyClaims := claims
	st.Entitlement = &copyClaims
	if err := s.saveCloudStateLocked(st); err != nil {
		return cloud.EntitlementClaims{}, err
	}
	return copyClaims, nil
}

// ClearEntitlement removes any stored entitlement and reverts to Free Self-Hosted.
func (s *Store) ClearEntitlement(_ context.Context) error {
	cloudStateMu.Lock()
	defer cloudStateMu.Unlock()
	st := s.loadCloudStateLocked()
	st.Entitlement = nil
	return s.saveCloudStateLocked(st)
}

// SyncCloudRunner builds a strictly zero-secret non-custodial snapshot of selected/active tasks
// and stages or relays it to Cloud Runner. Private keys, API secrets, and passphrases are never exported.
func (s *Store) SyncCloudRunner(ctx context.Context, taskIDs []string, pushRemote bool) (cloud.RunnerSyncReceipt, error) {
	ent := s.ActiveEntitlement(ctx)
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	cfg := st.Config
	cloudStateMu.Unlock()

	eng, err := s.tasksEngine()
	if err != nil {
		return cloud.RunnerSyncReceipt{}, err
	}
	allTasks, err := eng.Store().ListTasks(ctx, tasks.TaskFilter{Limit: 200})
	if err != nil {
		return cloud.RunnerSyncReceipt{}, err
	}
	wanted := map[string]bool{}
	for _, id := range taskIDs {
		if clean := strings.TrimSpace(id); clean != "" {
			wanted[clean] = true
		}
	}
	snapshots := make([]cloud.RunnerTaskSnapshot, 0, len(allTasks))
	for _, t := range allTasks {
		if len(wanted) > 0 && !wanted[t.ID] {
			continue
		}
		if len(wanted) == 0 && t.Status != "active" && t.Status != "draft" {
			continue
		}
		nodes, edges := 0, 0
		if t.WorkflowGraph != nil {
			nodes = len(t.WorkflowGraph.Nodes)
			edges = len(t.WorkflowGraph.Edges)
		}
		snapshots = append(snapshots, cloud.RunnerTaskSnapshot{
			TaskID:         t.ID,
			Name:           t.Name,
			GoalDomain:     string(t.GoalDomain),
			ScheduleKind:   string(t.ScheduleKind),
			IntervalSec:    t.ScheduleSpec.IntervalSec,
			CronExpr:       t.ScheduleSpec.CronExpr,
			ExecMode:       string(t.ExecMode),
			ApprovalPolicy: string(t.ApprovalPolicy),
			Venue:          t.ExecutionBinding.Venue,
			Symbol:         t.ExecutionBinding.Symbol,
			Cluster:        t.ExecutionBinding.Cluster,
			PolicyHash:     t.PolicyHash,
			ActiveRevision: max(1, t.ActiveRevision),
			GraphNodes:     nodes,
			GraphEdges:     edges,
			UpdatedAt:      t.UpdatedAt,
		})
	}

	now := time.Now().UTC()
	if s != nil && s.now != nil {
		now = s.now().UTC()
	}
	receipt := cloud.RunnerSyncReceipt{
		SyncedAt:        now.Unix(),
		Region:          cfg.CloudRunnerRegion,
		Endpoint:        cfg.APIBaseURL,
		Mode:            "local_staged",
		TaskCount:       len(snapshots),
		ZeroSecretsOnly: true,
		Tasks:           snapshots,
	}

	if pushRemote && cfg.CloudRunnerEnabled {
		if !ent.Features.CloudRunner {
			return cloud.RunnerSyncReceipt{}, errors.New("cloud runner remote relay requires a verified Pro or Business entitlement")
		}
		status, pErr := cloud.PushRunnerSync(ctx, s.cloudHTTPClient(), cfg.APIBaseURL, ent.TokenID, cfg.CloudRunnerRegion, snapshots)
		if pErr != nil {
			return cloud.RunnerSyncReceipt{}, pErr
		}
		receipt.Mode = "remote_synced"
		receipt.RemoteStatus = status
	}

	cloudStateMu.Lock()
	st = s.loadCloudStateLocked()
	recCopy := receipt
	st.LastSync = &recCopy
	if err := s.saveCloudStateLocked(st); err != nil {
		cloudStateMu.Unlock()
		return cloud.RunnerSyncReceipt{}, err
	}
	cloudStateMu.Unlock()
	return receipt, nil
}

func (h *HTTPHandler) handleCloudAPI(w http.ResponseWriter, r *http.Request, token string) {
	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/cloud"), "/")
	switch {
	case rel == "status" && r.Method == http.MethodGet:
		view, err := h.store.GetCloudStatus(r.Context())
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, view)

	case rel == "config" && r.Method == http.MethodPut:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in cloud.ServiceConfig
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		cfg, err := h.store.UpdateCloudConfig(r.Context(), in)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"config": cfg})

	case rel == "entitlement" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var in cloud.EntitlementClaims
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &in) {
			return
		}
		ent, err := h.store.ActivateEntitlement(r.Context(), in)
		if err != nil {
			code := 403
			if errors.Is(err, cloud.ErrVerifierUnconfigured) {
				code = 503
			}
			writeError(w, code, err.Error())
			return
		}
		view, _ := h.store.GetCloudStatus(r.Context())
		writeJSON(w, 200, map[string]any{"entitlement": ent, "status": view})

	case rel == "entitlement" && r.Method == http.MethodDelete:
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		if err := h.store.ClearEntitlement(r.Context()); err != nil {
			writeError(w, 500, err.Error())
			return
		}
		view, _ := h.store.GetCloudStatus(r.Context())
		writeJSON(w, 200, view)

	case rel == "runner/sync" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			TaskIDs    []string `json:"taskIds"`
			PushRemote bool     `json:"pushRemote"`
		}
		if r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
				return
			}
		}
		rec, err := h.store.SyncCloudRunner(r.Context(), req.TaskIDs, req.PushRemote)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"receipt": rec})

	case rel == "runner/alerts" && r.Method == http.MethodGet:
		view, err := h.store.GetCloudRunnerAlerts(r.Context())
		if err != nil {
			writeError(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, view)

	case rel == "runner/alerts" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req cloud.RunnerAlertUpsertRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		res, err := h.store.SaveCloudRunnerAlert(r.Context(), req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "runner/alerts/test" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			TargetID string `json:"targetId"`
		}
		if r.ContentLength != 0 {
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
				return
			}
		}
		res, err := h.store.TestCloudRunnerAlert(r.Context(), req.TargetID)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "runner/status" && r.Method == http.MethodGet:
		st, err := h.store.GetCloudRunnerStatus(r.Context())
		if err != nil {
			writeError(w, 502, err.Error())
			return
		}
		writeJSON(w, 200, st)

	case rel == "remote-status" && r.Method == http.MethodGet:
		bundle := h.store.GetCloudRemoteStatus(r.Context())
		writeJSON(w, 200, bundle)

	case rel == "checkout/stripe" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req cloud.StripeCheckoutPayload
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		res, code, err := h.store.StartCloudStripeCheckout(r.Context(), req)
		if err != nil {
			if code < 400 {
				code = 502
			}
			writeError(w, code, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "claim/crypto" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req cloud.CryptoClaimPayload
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		res, code, err := h.store.ClaimCloudCryptoPayment(r.Context(), req)
		if err != nil {
			if code < 400 {
				code = 400
			}
			writeError(w, code, err.Error())
			return
		}
		view, _ := h.store.GetCloudStatus(r.Context())
		writeJSON(w, 200, map[string]any{"claim": res, "status": view})

	case rel == "claim/wallet" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req struct {
			WalletID string `json:"walletId"`
			Tier     string `json:"tier"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 4*1024, &req) {
			return
		}
		res, code, err := h.store.ClaimCloudWalletTier(r.Context(), req.WalletID, req.Tier)
		if err != nil {
			if code < 400 {
				code = 400
			}
			writeError(w, code, err.Error())
			return
		}
		view, _ := h.store.GetCloudStatus(r.Context())
		writeJSON(w, 200, map[string]any{"claim": res, "status": view})

	case rel == "api-keys" && r.Method == http.MethodGet:
		list, err := h.store.ListMCPTokens(r.Context())
		if err != nil {
			writeError(w, 500, "API keys unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"apiKeys": list, "count": len(list)})

	case rel == "api-keys" && r.Method == http.MethodPost:
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		if !h.allowAuthRate(r, "cloud-api-keys", 10) {
			writeError(w, 429, ErrRateLimited.Error())
			return
		}
		var req struct {
			Label        string   `json:"label"`
			Scopes       []string `json:"scopes"`
			TTLSeconds   int64    `json:"ttlSeconds"`
			MonthlyLimit int64    `json:"monthlyLimit"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 8*1024, &req) {
			return
		}
		ent := h.store.ActiveEntitlement(r.Context())
		limit := req.MonthlyLimit
		tierCap := ent.APICallsPerMonth
		if tierCap <= 0 {
			tierCap = cloud.DefaultMonthlyAPILimitForTier(ent.Tier)
		}
		if limit <= 0 || limit > tierCap {
			limit = tierCap
		}
		var ttl time.Duration
		if req.TTLSeconds > 0 {
			ttl = time.Duration(req.TTLSeconds) * time.Second
		}
		scopes := req.Scopes
		if len(scopes) == 0 {
			scopes = []string{"read", "draft"}
		}
		fullTok, view, err := h.store.CreateMCPTokenWithPlan(r.Context(), req.Label, ttl, scopes, ent.Tier, limit)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"token": fullTok, "apiKey": view})

	case strings.HasPrefix(rel, "api-keys/") && r.Method == http.MethodDelete:
		if !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "api-keys/")
		if id == "" || strings.Contains(id, "/") {
			writeError(w, 400, "invalid api key id")
			return
		}
		revoked, err := h.store.RevokeMCPToken(r.Context(), id)
		if err != nil {
			writeError(w, 500, err.Error())
			return
		}
		if !revoked {
			writeError(w, 404, "API key not found")
			return
		}
		writeJSON(w, 200, map[string]any{"revoked": true, "id": id})

	default:
		writeError(w, 404, "unknown cloud route")
	}
}

func toolCloudStatus(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	return s.GetCloudStatus(ctx)
}

func (s *Store) cloudUseRemoteLocked() bool {
	if s == nil {
		return false
	}
	return !s.providerFixture || cloudAllowLoopbackForTest[s]
}

// GetCloudRunnerAlerts returns configured wake-up alert targets and recent deliveries.
func (s *Store) GetCloudRunnerAlerts(ctx context.Context) (cloud.RunnerAlertsView, error) {
	ent := s.ActiveEntitlement(ctx)
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	pub := s.cloudVerifierKeyLocked()
	cloudStateMu.Unlock()

	if useRemote {
		if view, err := cloud.FetchRunnerAlerts(ctx, s.cloudHTTPClient(), st.Config.APIBaseURL, ent.TokenID); err == nil {
			return view, nil
		}
	}
	targets := st.AlertTargets
	if targets == nil {
		targets = []cloud.RunnerAlertTarget{}
	}
	deliveries := st.AlertDeliveries
	if deliveries == nil {
		deliveries = []cloud.RunnerAlertDelivery{}
	}
	return cloud.RunnerAlertsView{
		SubjectKey:      ent.TokenID,
		IssuerPubKeyHex: pub,
		TelegramReady:   false,
		Mode:            "local_cached",
		Targets:         targets,
		Deliveries:      deliveries,
	}, nil
}

// SaveCloudRunnerAlert persists a wake-up alert target locally and (when live) syncs it to api.fased.ai.
func (s *Store) SaveCloudRunnerAlert(ctx context.Context, req cloud.RunnerAlertUpsertRequest) (map[string]any, error) {
	ent := s.ActiveEntitlement(ctx)
	req.EntitlementTokenID = ent.TokenID
	ch := strings.ToLower(strings.TrimSpace(req.Channel))
	if ch != "telegram" {
		ch = "webhook"
	}
	req.Channel = ch
	targetID := strings.TrimSpace(req.TargetID)
	if targetID == "" {
		targetID = ent.TokenID + ":" + ch
	}
	req.TargetID = targetID
	if !req.Delete {
		if ch == "webhook" {
			cloudStateMu.Lock()
			allowLoopback := !onchain.IsReleaseBuild() && (s.providerFixture || cloudAllowLoopbackForTest[s])
			cloudStateMu.Unlock()
			cleanURL, err := cloud.ValidateCloudURL(req.WebhookURL, allowLoopback)
			if err != nil {
				return nil, fmt.Errorf("webhookUrl: %w", err)
			}
			req.WebhookURL = cleanURL
		} else {
			chat := strings.TrimSpace(req.TelegramChatID)
			if len(chat) < 5 || len(chat) > 24 {
				return nil, errors.New("valid numeric Telegram chat ID required")
			}
			req.TelegramChatID = chat
		}
		if req.MinNewsUrgency < 0.5 || req.MinNewsUrgency > 0.99 {
			req.MinNewsUrgency = 0.85
		}
	}

	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	pub := s.cloudVerifierKeyLocked()
	cloudStateMu.Unlock()

	var remoteRes map[string]any
	if useRemote {
		res, err := cloud.SaveRunnerAlert(ctx, s.cloudHTTPClient(), st.Config.APIBaseURL, req)
		if err != nil {
			return nil, err
		}
		remoteRes = res
	}

	nowSec := time.Now().UTC().Unix()
	if s != nil && s.now != nil {
		nowSec = s.now().UTC().Unix()
	}
	cloudStateMu.Lock()
	st = s.loadCloudStateLocked()
	nextTargets := make([]cloud.RunnerAlertTarget, 0, len(st.AlertTargets)+1)
	for _, existing := range st.AlertTargets {
		if existing.TargetID != targetID {
			nextTargets = append(nextTargets, existing)
		}
	}
	if !req.Delete {
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		nextTargets = append(nextTargets, cloud.RunnerAlertTarget{
			TargetID:       targetID,
			SubjectKey:     ent.TokenID,
			Channel:        ch,
			WebhookURL:     req.WebhookURL,
			TelegramChatID: req.TelegramChatID,
			MinNewsUrgency: req.MinNewsUrgency,
			Enabled:        enabled,
			CreatedAt:      nowSec,
			UpdatedAt:      nowSec,
		})
	}
	st.AlertTargets = nextTargets
	_ = s.saveCloudStateLocked(st)
	cloudStateMu.Unlock()

	if remoteRes != nil {
		return remoteRes, nil
	}
	return map[string]any{
		"saved":           !req.Delete,
		"deleted":         req.Delete,
		"targetId":        targetID,
		"subjectKey":      ent.TokenID,
		"channel":         ch,
		"minNewsUrgency":  req.MinNewsUrgency,
		"issuerPubKeyHex": pub,
		"mode":            "local_cached",
	}, nil
}

// TestCloudRunnerAlert dispatches a signed wake-up test alert from api.fased.ai (or local rehearsal in fixture mode).
func (s *Store) TestCloudRunnerAlert(ctx context.Context, targetID string) (cloud.RunnerAlertTestResult, error) {
	ent := s.ActiveEntitlement(ctx)
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	cloudStateMu.Unlock()

	if useRemote {
		return cloud.SendTestRunnerAlert(ctx, s.cloudHTTPClient(), st.Config.APIBaseURL, ent.TokenID, targetID)
	}
	if len(st.AlertTargets) == 0 {
		return cloud.RunnerAlertTestResult{}, errors.New("configure a wake-up alert target first")
	}
	nowSec := time.Now().UTC().Unix()
	if s != nil && s.now != nil {
		nowSec = s.now().UTC().Unix()
	}
	dlv := cloud.RunnerAlertDelivery{
		DeliveryID: fmt.Sprintf("dlv_local_%d", nowSec),
		TargetID:   nonEmpty(strings.TrimSpace(targetID), st.AlertTargets[0].TargetID),
		Kind:       "test",
		TaskID:     "test-ping",
		StatusCode: 200,
		Delivered:  true,
		Summary:    "local_fixture_verified",
		CreatedAt:  nowSec,
	}
	cloudStateMu.Lock()
	st = s.loadCloudStateLocked()
	st.AlertDeliveries = append([]cloud.RunnerAlertDelivery{dlv}, st.AlertDeliveries...)
	if len(st.AlertDeliveries) > 25 {
		st.AlertDeliveries = st.AlertDeliveries[:25]
	}
	_ = s.saveCloudStateLocked(st)
	cloudStateMu.Unlock()
	return cloud.RunnerAlertTestResult{
		Delivered:  true,
		StatusCode: 200,
		DeliveryID: dlv.DeliveryID,
		Summary:    dlv.Summary,
	}, nil
}

// GetCloudRunnerStatus queries live Cloud Runner metrics & recent Cron tick logs.
func (s *Store) GetCloudRunnerStatus(ctx context.Context) (cloud.RunnerRemoteStatus, error) {
	ent := s.ActiveEntitlement(ctx)
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	cloudStateMu.Unlock()

	if useRemote {
		return cloud.FetchRunnerStatus(ctx, s.cloudHTTPClient(), st.Config.APIBaseURL, ent.TokenID)
	}
	synced := 0
	if st.LastSync != nil {
		synced = st.LastSync.TaskCount
	}
	return cloud.RunnerRemoteStatus{
		Status:           "local_fixture",
		TotalSyncedTasks: synced,
		ActiveWorkspaces: 1,
		Regions:          []string{cloud.RegionUSEast, cloud.RegionEUCentral, cloud.RegionAPNortheast},
		RecentTicks:      []cloud.RunnerTickRecord{},
	}, nil
}

// GetCloudRemoteStatus checks live api.fased.ai connectivity, pricing catalog, and runner status.
func (s *Store) GetCloudRemoteStatus(ctx context.Context) cloud.RemoteStatusBundle {
	ent := s.ActiveEntitlement(ctx)
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	cloudStateMu.Unlock()

	bundle := cloud.RemoteStatusBundle{
		Reachable: false,
		Endpoint:  st.Config.APIBaseURL,
	}
	if !useRemote {
		bundle.Pricing = &cloud.PricingCatalogView{
			Issuer:          st.Config.APIBaseURL,
			Currency:        "USD",
			FCODDiscountPct: 25,
			PaymentRails:    []string{cloud.RailStripeCard, cloud.RailUSDCSolana, cloud.RailUSDCBase, cloud.RailFCOD, cloud.RailXFCODStake},
			Tiers: []cloud.PricingTierView{
				{Tier: cloud.TierFree, Name: "Free Self-Hosted", MonthlyUSD: 0, SolanaSwapFeeBps: 50, HyperliquidFeeTenthsBps: 30, WENMiningFeeBps: 0, APICallsPerMonth: 5000, CloudRunnerSlots: 0},
				{Tier: cloud.TierWensatStaker, Name: "WENSAT Staker", MonthlyUSD: 0, SolanaSwapFeeBps: 25, HyperliquidFeeTenthsBps: 15, WENMiningFeeBps: 0, APICallsPerMonth: 10000, CloudRunnerSlots: 0},
				{Tier: cloud.TierPro, Name: "Fased Pro", MonthlyUSD: 39, MonthlyFCODUSDEquivalent: 29.25, SolanaSwapFeeBps: 0, HyperliquidFeeTenthsBps: 0, WENMiningFeeBps: 0, APICallsPerMonth: 100000, CloudRunnerSlots: 15},
				{Tier: cloud.TierBusiness, Name: "Fased Business & API", MonthlyUSD: 199, MonthlyFCODUSDEquivalent: 149.25, SolanaSwapFeeBps: 0, HyperliquidFeeTenthsBps: 0, WENMiningFeeBps: 0, APICallsPerMonth: 500000, CloudRunnerSlots: 100},
			},
		}
		return bundle
	}
	httpClient := s.cloudHTTPClient()
	health, err := cloud.FetchRemoteHealth(ctx, httpClient, st.Config.APIBaseURL)
	if err != nil {
		bundle.Error = err.Error()
		return bundle
	}
	bundle.Reachable = true
	bundle.Health = &health
	if pricing, pErr := cloud.FetchRemotePricing(ctx, httpClient, st.Config.APIBaseURL); pErr == nil {
		bundle.Pricing = &pricing
	}
	if runner, rErr := cloud.FetchRunnerStatus(ctx, httpClient, st.Config.APIBaseURL, ent.TokenID); rErr == nil {
		bundle.Runner = &runner
	}
	return bundle
}

func (s *Store) cloudHTTPClient() *http.Client {
	cloudStateMu.Lock()
	allowLoopback := !onchain.IsReleaseBuild() && (s.providerFixture || cloudAllowLoopbackForTest[s])
	cloudStateMu.Unlock()
	return cloud.NewHTTPClient(allowLoopback)
}

// StartCloudStripeCheckout proxies a Stripe checkout creation request to api.fased.ai.
func (s *Store) StartCloudStripeCheckout(ctx context.Context, req cloud.StripeCheckoutPayload) (map[string]any, int, error) {
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	cloudStateMu.Unlock()
	if !useRemote {
		return nil, http.StatusServiceUnavailable, errors.New("Stripe checkout is unavailable in offline fixture mode")
	}
	if strings.TrimSpace(req.Subject) == "" {
		req.Subject = nonEmpty(s.instanceID, "fased-owner")
	}
	return cloud.RequestStripeCheckout(ctx, s.cloudHTTPClient(), st.Config.APIBaseURL, req)
}

// ClaimCloudCryptoPayment verifies an on-chain USDC/FCOD payment on api.fased.ai and activates the signed entitlement.
func (s *Store) ClaimCloudCryptoPayment(ctx context.Context, req cloud.CryptoClaimPayload) (cloud.WalletClaimResponse, int, error) {
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	cloudStateMu.Unlock()
	if !useRemote {
		return cloud.WalletClaimResponse{}, http.StatusServiceUnavailable, errors.New("crypto payment verification requires live api.fased.ai connectivity")
	}
	res, code, err := cloud.VerifyCryptoPayment(ctx, s.cloudHTTPClient(), st.Config.APIBaseURL, req)
	if err != nil {
		return res, code, err
	}
	if res.Entitlement != nil {
		if _, actErr := s.ActivateEntitlement(ctx, *res.Entitlement); actErr != nil {
			return res, http.StatusForbidden, fmt.Errorf("entitlement verification failed: %w", actErr)
		}
	}
	return res, http.StatusOK, nil
}

// ClaimCloudWalletTier signs a domain-separated Ed25519 wallet ownership proof inside fased-signer,
// submits it to api.fased.ai/v1/billing/wallet/claim, and automatically activates the signed entitlement.
func (s *Store) ClaimCloudWalletTier(ctx context.Context, walletID, tier string) (cloud.WalletClaimResponse, int, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return cloud.WalletClaimResponse{}, http.StatusServiceUnavailable, errors.New("custody signer unavailable")
	}
	w, err := svc.GetWallet(ctx, strings.TrimSpace(walletID))
	if err != nil {
		return cloud.WalletClaimResponse{}, http.StatusNotFound, err
	}
	cloudStateMu.Lock()
	st := s.loadCloudStateLocked()
	useRemote := s.cloudUseRemoteLocked()
	cloudStateMu.Unlock()

	issuerHost := "api.fased.ai"
	if u, uErr := url.Parse(st.Config.APIBaseURL); uErr == nil && u.Hostname() != "" && !strings.EqualFold(u.Hostname(), "127.0.0.1") && !strings.EqualFold(u.Hostname(), "localhost") {
		issuerHost = strings.ToLower(u.Hostname())
	}
	proof, err := svc.SignOwnershipProof(ctx, w.ID, tier, "", issuerHost)
	if err != nil {
		return cloud.WalletClaimResponse{}, http.StatusForbidden, err
	}
	if !useRemote {
		return cloud.WalletClaimResponse{
			Verified:       false,
			WalletVerified: true,
			WalletPubkey:   proof.WalletPubkey,
			Tier:           proof.Tier,
			Message:        "Ownership proof signed locally; connect to live api.fased.ai to claim on-chain tier.",
		}, http.StatusOK, nil
	}
	res, code, err := cloud.SubmitWalletClaim(ctx, s.cloudHTTPClient(), st.Config.APIBaseURL, cloud.WalletClaimPayload{
		WalletPubkey: proof.WalletPubkey,
		Tier:         proof.Tier,
		Nonce:        proof.Nonce,
		IssuedAt:     proof.IssuedAt,
		SignatureHex: proof.SignatureHex,
		Cluster:      w.RPC.Cluster,
	})
	if err != nil {
		return res, code, err
	}
	if res.Entitlement != nil {
		if _, actErr := s.ActivateEntitlement(ctx, *res.Entitlement); actErr != nil {
			return res, http.StatusForbidden, fmt.Errorf("entitlement verification failed: %w", actErr)
		}
	}
	return res, http.StatusOK, nil
}

// handleCloudRunnerWakeup accepts inbound Ed25519-signed wake-up webhooks from api.fased.ai's
// Cron Runner, enforces replay + timestamp guards, and records a local automation notification.
func (h *HTTPHandler) handleCloudRunnerWakeup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.allowRate(r, "cloud-runner-wakeup", 30) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	if ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))); !strings.HasPrefix(ct, "application/json") {
		writeError(w, 415, "JSON content type required")
		return
	}
	cloudStateMu.Lock()
	st := h.store.loadCloudStateLocked()
	pub := h.store.cloudVerifierKeyLocked()
	cloudStateMu.Unlock()
	if !st.Config.CloudRunnerEnabled {
		writeError(w, 403, "cloud runner wake-up receiver is disabled")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil || len(rawBody) == 0 {
		writeError(w, 400, "wake-up payload required")
		return
	}
	deliveryID := strings.TrimSpace(r.Header.Get("X-Fased-Cloud-Delivery-Id"))
	timestampHdr := strings.TrimSpace(r.Header.Get("X-Fased-Cloud-Timestamp"))
	sigHex := strings.TrimSpace(r.Header.Get("X-Fased-Cloud-Signature-Ed25519"))
	now := time.Now().UTC()
	if h.store != nil && h.store.now != nil {
		now = h.store.now().UTC()
	}
	if err := cloud.VerifyRunnerWakeupSignature(pub, deliveryID, timestampHdr, rawBody, sigHex, now); err != nil {
		writeError(w, 403, err.Error())
		return
	}
	// Replay protection for seen delivery IDs within the 300s window.
	cloudStateMu.Lock()
	seen := cloudWakeupSeen[h.store]
	if seen == nil {
		seen = map[string]int64{}
		cloudWakeupSeen[h.store] = seen
	}
	nowUnix := now.Unix()
	for id, seenAt := range seen {
		if nowUnix-seenAt > 600 {
			delete(seen, id)
		}
	}
	if _, dup := seen[deliveryID]; dup {
		cloudStateMu.Unlock()
		writeError(w, 409, "duplicate wake-up delivery id")
		return
	}
	seen[deliveryID] = nowUnix
	cloudStateMu.Unlock()

	var env cloud.RunnerWakeupEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		writeError(w, 400, "invalid wake-up envelope JSON")
		return
	}
	title := nonEmpty(strings.TrimSpace(env.Title), "Cloud Runner wake-up alert")
	body := nonEmpty(strings.TrimSpace(env.Detail), fmt.Sprintf("Cloud Runner signal (%s)", nonEmpty(env.Kind, "task_due")))
	sev := automation.SeverityInfo
	if env.Kind == "news_urgent" {
		sev = automation.SeverityWarn
	}
	if autoSvc, aErr := h.store.automationService(); aErr == nil && autoSvc != nil {
		_, _ = autoSvc.RecordNotification(r.Context(), automation.Notification{
			TriggerID:    nonEmpty(env.TaskID, "cloud-runner"),
			TriggerName:  "Cloud Runner",
			Kind:         "cloud_runner",
			Severity:     sev,
			Title:        title,
			Body:         body,
			Untrusted:    false,
			MetadataJSON: string(rawBody),
			CreatedAt:    nowUnix,
		})
	}
	writeJSON(w, 200, map[string]any{
		"accepted":   true,
		"deliveryId": deliveryID,
		"kind":       env.Kind,
		"verified":   true,
	})
}
