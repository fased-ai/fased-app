package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/cloud"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tasks"
)

type persistedCloudState struct {
	Entitlement *cloud.EntitlementClaims `json:"entitlement,omitempty"`
	Config      cloud.ServiceConfig      `json:"config"`
	LastSync    *cloud.RunnerSyncReceipt `json:"lastSync,omitempty"`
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
)

func init() {
	registerStoreCloseHook(func(s *Store) {
		cloudStateMu.Lock()
		delete(cloudVerifierPubKeys, s)
		delete(cloudAllowLoopbackForTest, s)
		cloudStateMu.Unlock()
	})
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
		status, pErr := cloud.PushRunnerSync(ctx, nil, cfg.APIBaseURL, ent.TokenID, cfg.CloudRunnerRegion, snapshots)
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
