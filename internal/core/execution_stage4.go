package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/tradeexec"
	"github.com/fased-ai/fased-app/internal/venuecrypto"
)

const hyperliquidActivationEnabled = false

// TestnetExecutionConfig configures opt-in Stage 4 non-WEN Devnet/Testnet/Mainnet-capped execution
// backed by unified Custody V2 (internal/custody) and stateless internal/venuecrypto.
type TestnetExecutionConfig struct {
	Profile            string
	MainnetPolicy      venuecrypto.MainnetCappedPolicy
	AgentVaultID       string
	SolanaDevnetRPC    string
	SolanaMainnetRPC   string
	SolanaRoundTripper http.RoundTripper
	HyperliquidClient  *hyperliquid.Client
}

// ExecutionStatusView describes live Stage 4 execution readiness without leaking credentials.
type ExecutionStatusView struct {
	Profile                 string `json:"profile"`
	Available               bool   `json:"available"`
	WalletSigner            bool   `json:"walletSigner"`
	FinancialExecution      bool   `json:"financialExecution"`
	MainnetLocked           bool   `json:"mainnetLocked"`
	MainnetCapped           bool   `json:"mainnetCapped,omitempty"`
	MainnetMaxOrderMicroUSD uint64 `json:"mainnetMaxOrderMicroUsd,omitempty"`
	MainnetMaxDailyMicroUSD uint64 `json:"mainnetMaxDailyMicroUsd,omitempty"`
	WENHeld                 bool   `json:"wenHeld"`
	SolanaDevnetReady       bool   `json:"solanaDevnetReady"`
	SolanaDevnetHost        string `json:"solanaDevnetHost,omitempty"`
	SolanaMainnetReady      bool   `json:"solanaMainnetReady,omitempty"`
	SolanaMainnetHost       string `json:"solanaMainnetHost,omitempty"`
	HyperliquidTestnet      bool   `json:"hyperliquidTestnet"`
	HyperliquidMainnet      bool   `json:"hyperliquidMainnet,omitempty"`
	AgentVaultID            string `json:"agentVaultId,omitempty"`
	SignerTestnetActive     bool   `json:"signerTestnetActive"`
	SignerPublicKey         string `json:"signerPublicKey,omitempty"`
	SignerNetwork           string `json:"signerNetwork,omitempty"`
}

// SolanaDevnetRehearseRequest parameterizes an instruction-constrained Solana Devnet intent.
type SolanaDevnetRehearseRequest struct {
	AgentVaultID      string `json:"agentVaultId,omitempty"`
	Asset             string `json:"asset,omitempty"`
	Memo              string `json:"memo,omitempty"`
	EstimatedMicroUSD uint64 `json:"estimatedMicroUsd,omitempty"`
	SimulateOnly      bool   `json:"simulateOnly,omitempty"`
}

// SolanaDevnetRehearseResult summarizes a Devnet/Mainnet execution receipt.
type SolanaDevnetRehearseResult struct {
	Network                  string `json:"network"`
	GenesisHash              string `json:"genesisHash"`
	RPCHost                  string `json:"rpcHost"`
	AgentVaultID             string `json:"agentVaultId"`
	OperationID              string `json:"operationId"`
	Signature                string `json:"signature"`
	MessageSHA256            string `json:"messageSha256"`
	SignerPublicKey          string `json:"signerPublicKey"`
	PriorityFeeMicroLamports uint64 `json:"priorityFeeMicroLamports"`
	SimulateOnly             bool   `json:"simulateOnly"`
	SimulatedOK              bool   `json:"simulatedOk"`
	SimulatedSlot            uint64 `json:"simulatedSlot"`
	SimulationError          string `json:"simulationError,omitempty"`
	Broadcasted              bool   `json:"broadcasted"`
	Confirmed                bool   `json:"confirmed"`
	Attempts                 int    `json:"attempts,omitempty"`
}

// SolanaMainnetExecuteRequest parameterizes a bounded non-WEN Solana Mainnet-Beta transaction.
type SolanaMainnetExecuteRequest struct {
	AgentVaultID      string `json:"agentVaultId,omitempty"`
	Asset             string `json:"asset,omitempty"`
	Memo              string `json:"memo,omitempty"`
	MessageBase64     string `json:"messageBase64,omitempty"`
	EstimatedMicroUSD uint64 `json:"estimatedMicroUsd"`
	SimulateOnly      bool   `json:"simulateOnly,omitempty"`
}

type stage4Runtime struct {
	profile           string
	mainnetPolicy     venuecrypto.MainnetCappedPolicy
	agentVaultID      string
	devnetExecutor    *onchain.DevnetExecutor
	devnetHost        string
	mainnetExecutor   *onchain.DevnetExecutor
	mainnetHost       string
	hyperliquidClient *hyperliquid.Client
}

func (s *Store) executionEnabled() bool {
	rt := s.stage4Runtime()
	return s.liveCustodyEnabled() || rt != nil && (rt.profile == venuecrypto.ExecutionProfileTestnet || rt.profile == venuecrypto.ExecutionProfileMainnetCapped)
}

func (s *Store) stage4MainnetCapped() (bool, uint64) {
	if rt := s.stage4Runtime(); rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
		return true, rt.mainnetPolicy.MaxOrderMicroUSD
	}
	return false, 0
}

func (s *Store) stage4Runtime() *stage4Runtime {
	if s == nil || s.closing.Load() {
		return nil
	}
	s.stage4Mu.RLock()
	defer s.stage4Mu.RUnlock()
	return s.stage4
}

func (s *Store) stage4HyperliquidClient(netName string) *hyperliquid.Client {
	rt := s.stage4Runtime()
	if rt != nil && rt.hyperliquidClient != nil && strings.EqualFold(rt.hyperliquidClient.Network(), netName) {
		return rt.hyperliquidClient
	}
	return nil
}

// Publish immutable configuration only while this instance accepts work.
// A replacement retires the previous client's idle connections outside the lock.
func (s *Store) setStage4Runtime(ctx context.Context, next *stage4Runtime) error {
	s.stage4Mu.Lock()
	if next != nil && (s.closing.Load() || ctx.Err() != nil) {
		s.stage4Mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		return venuecrypto.ErrUnavailable
	}
	old := s.stage4
	s.stage4 = next
	s.stage4Mu.Unlock()
	if old != nil && old.hyperliquidClient != nil && (next == nil || next.hyperliquidClient != old.hyperliquidClient) {
		old.hyperliquidClient.CloseIdleConnections()
	}
	return nil
}

func (s *Store) clearStage4Runtime() {
	if s != nil {
		_ = s.setStage4Runtime(context.Background(), nil)
	}
}

// ConfigureTestnetExecution enables opt-in Stage 4 non-WEN Devnet/Testnet/Mainnet-capped execution
// backed by Custody V2 (internal/custody).
func (s *Store) ConfigureTestnetExecution(ctx context.Context, cfg TestnetExecutionConfig) error {
	if s == nil {
		return venuecrypto.ErrUnavailable
	}
	if cfg.Profile == "" || cfg.Profile == venuecrypto.ExecutionProfileOff {
		s.clearStage4Runtime()
		return nil
	}
	if s.closing.Load() {
		return venuecrypto.ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if cfg.Profile == venuecrypto.ExecutionProfileMainnetCapped {
		return s.configureMainnetCappedExecution(ctx, cfg)
	}
	if cfg.Profile != venuecrypto.ExecutionProfileTestnet {
		return errors.New("stage 4 execution profile must be off, testnet, or mainnet-capped")
	}

	var (
		devnetExec *onchain.DevnetExecutor
		devnetHost string
		err        error
	)
	if rpcURL := strings.TrimSpace(cfg.SolanaDevnetRPC); rpcURL != "" {
		devnetExec, err = onchain.NewDevnetExecutor(rpcURL, cfg.SolanaRoundTripper)
		if err != nil {
			return err
		}
		devnetHost = devnetExec.SanitizedHost()
	}

	hlClient, err := tradeexec.ProfileClient(venuecrypto.ExecutionProfileTestnet, cfg.HyperliquidClient)
	if err != nil {
		return err
	}
	return s.setStage4Runtime(ctx, &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileTestnet,
		agentVaultID:      strings.TrimSpace(cfg.AgentVaultID),
		devnetExecutor:    devnetExec,
		devnetHost:        devnetHost,
		hyperliquidClient: hlClient,
	})
}

func (s *Store) configureMainnetCappedExecution(ctx context.Context, cfg TestnetExecutionConfig) error {
	if err := cfg.MainnetPolicy.Validate(); err != nil {
		return err
	}
	var (
		mainnetExec *onchain.DevnetExecutor
		mainnetHost string
		err         error
	)
	if rpcURL := strings.TrimSpace(cfg.SolanaMainnetRPC); rpcURL != "" {
		mainnetExec, err = onchain.NewMainnetExecutor(rpcURL, cfg.SolanaRoundTripper)
		if err != nil {
			return err
		}
		mainnetHost = mainnetExec.SanitizedHost()
	}

	hlClient, err := tradeexec.ProfileClient(venuecrypto.ExecutionProfileMainnetCapped, cfg.HyperliquidClient)
	if err != nil {
		return err
	}
	return s.setStage4Runtime(ctx, &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileMainnetCapped,
		mainnetPolicy:     cfg.MainnetPolicy,
		agentVaultID:      strings.TrimSpace(cfg.AgentVaultID),
		mainnetExecutor:   mainnetExec,
		mainnetHost:       mainnetHost,
		hyperliquidClient: hlClient,
	})
}

// ConfigureTestnetExecution enables opt-in Stage 4 execution on Server.
func (server *Server) ConfigureTestnetExecution(ctx context.Context, cfg TestnetExecutionConfig) error {
	if server == nil || server.Store == nil {
		return venuecrypto.ErrUnavailable
	}
	return server.Store.ConfigureTestnetExecution(ctx, cfg)
}

func (s *Store) executionStatus(ctx context.Context) ExecutionStatusView {
	view := ExecutionStatusView{
		Profile:       venuecrypto.ExecutionProfileOff,
		MainnetLocked: !hyperliquidActivationEnabled && !venuecrypto.HyperliquidActivationEnabled,
		WENHeld:       !miningActivationEnabled,
	}
	rt := s.stage4Runtime()
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	testReady, liveReady := s.tradeAccounts().Readiness(probeCtx)
	if rt == nil || (rt.profile != venuecrypto.ExecutionProfileTestnet && rt.profile != venuecrypto.ExecutionProfileMainnetCapped) {
		view.HyperliquidTestnet = testReady.Hyperliquid
		if s.liveCustodyEnabled() {
			ready := liveReady
			view.Available = true
			view.HyperliquidMainnet = ready.Hyperliquid
			view.WalletSigner = ready.Solana.ID != "" || ready.Hyperliquid || ready.Lighter
			view.FinancialExecution = view.WalletSigner
			view.MainnetLocked = !view.FinancialExecution
		}
		return view
	}
	view.Profile = rt.profile
	view.Available = true
	mainnet := rt.profile == venuecrypto.ExecutionProfileMainnetCapped
	ready := testReady
	if mainnet {
		ready = liveReady
	}
	view.SignerPublicKey = ready.Solana.Address
	view.SignerNetwork = ready.Solana.Cluster
	hasCustody := ready.Solana.ID != ""
	hlReady := ready.Hyperliquid
	hasLiveStage4Venue := hasCustody || rt.devnetExecutor != nil || rt.mainnetExecutor != nil || hlReady || ready.Lighter
	view.WalletSigner = hasLiveStage4Venue
	view.FinancialExecution = hasLiveStage4Venue
	view.SignerTestnetActive = hasCustody && !mainnet
	if rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
		view.MainnetLocked = !hasLiveStage4Venue
		view.MainnetCapped = true
		view.MainnetMaxOrderMicroUSD = rt.mainnetPolicy.MaxOrderMicroUSD
		view.MainnetMaxDailyMicroUSD = rt.mainnetPolicy.MaxDailyMicroUSD
	}
	view.SolanaDevnetReady = rt.devnetExecutor != nil || (hasCustody && rt.profile == venuecrypto.ExecutionProfileTestnet)
	view.SolanaDevnetHost = rt.devnetHost
	view.SolanaMainnetReady = rt.mainnetExecutor != nil || (hasCustody && rt.profile == venuecrypto.ExecutionProfileMainnetCapped)
	view.SolanaMainnetHost = rt.mainnetHost
	view.HyperliquidTestnet = hlReady && rt.profile == venuecrypto.ExecutionProfileTestnet
	view.HyperliquidMainnet = hlReady && rt.profile == venuecrypto.ExecutionProfileMainnetCapped
	view.AgentVaultID = rt.agentVaultID
	return view
}

func (s *Store) listAgentVaults(_ context.Context) ([]venuecrypto.AgentVaultUsage, string, error) {
	rt := s.stage4Runtime()
	if rt == nil {
		return []venuecrypto.AgentVaultUsage{}, "", nil
	}
	return []venuecrypto.AgentVaultUsage{}, rt.agentVaultID, nil
}

func (s *Store) rehearseSolanaDevnet(ctx context.Context, _ SolanaDevnetRehearseRequest) (*SolanaDevnetRehearseResult, error) {
	if s.isGlobalKillActive(ctx) {
		return nil, errGlobalKillSwitchActive
	}
	return nil, errors.New("solana devnet execution requires a Custody V2 @wallet:<id> account")
}

func (s *Store) executeSolanaMainnet(ctx context.Context, _ SolanaMainnetExecuteRequest) (*SolanaDevnetRehearseResult, error) {
	if s.isGlobalKillActive(ctx) {
		return nil, errGlobalKillSwitchActive
	}
	return nil, errors.New("live Mainnet Solana execution requires a Custody V2 @wallet:<id> account")
}

func (h *HTTPHandler) signerStatusAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	view := h.store.executionStatus(r.Context())
	if !view.Available {
		writeJSON(w, 200, map[string]any{
			"available":        false,
			"executionEnabled": false,
			"reason":           "live execution disabled (--execution-profile=off); manage wallets in Custody V2",
		})
		return
	}
	writeJSON(w, 200, map[string]any{
		"available":          true,
		"executionEnabled":   view.FinancialExecution,
		"profile":            view.Profile,
		"mainnetLocked":      view.MainnetLocked,
		"mainnetCapped":      view.MainnetCapped,
		"wenHeld":            view.WENHeld,
		"solanaDevnetReady":  view.SolanaDevnetReady,
		"solanaMainnetReady": view.SolanaMainnetReady,
		"hyperliquidTestnet": view.HyperliquidTestnet,
		"hyperliquidMainnet": view.HyperliquidMainnet,
	})
}

func (h *HTTPHandler) executionStatusAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	writeJSON(w, 200, h.store.executionStatus(r.Context()))
}

func (h *HTTPHandler) agentVaultsAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, 405, "method not allowed")
		return
	}
	vaults, activeID, err := h.store.listAgentVaults(r.Context())
	if err != nil {
		writeError(w, 502, err.Error())
		return
	}
	profile := venuecrypto.ExecutionProfileOff
	if rt := h.store.stage4Runtime(); rt != nil {
		profile = rt.profile
	}
	writeJSON(w, 200, map[string]any{
		"vaults":        vaults,
		"profile":       profile,
		"activeVaultId": activeID,
		"mainnetLocked": !hyperliquidActivationEnabled && !venuecrypto.HyperliquidActivationEnabled,
		"wenHeld":       !miningActivationEnabled,
	})
}

func (h *HTTPHandler) solanaDevnetRehearseAPI(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	var req SolanaDevnetRehearseRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	authCtx, ok := h.requireStepUpIfOwnerAuthConfigured(w, r, token, "execute", "solana-devnet", false)
	if !ok {
		return
	}
	res, err := h.store.rehearseSolanaDevnet(authCtx, req)
	if err != nil {
		code := 400
		if errors.Is(err, venuecrypto.ErrUnavailable) || errors.Is(err, errGlobalKillSwitchActive) {
			code = 403
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, 200, res)
}

func (h *HTTPHandler) solanaMainnetExecuteAPI(w http.ResponseWriter, r *http.Request, token string) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	if !h.mutation(w, r) || !h.csrf(w, r, token) {
		return
	}
	var req SolanaMainnetExecuteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	authCtx, ok := h.requireStepUpCtx(w, r, token, "execute", "solana-mainnet")
	if !ok {
		return
	}
	res, err := h.store.executeSolanaMainnet(authCtx, req)
	if err != nil {
		code := 400
		if errors.Is(err, venuecrypto.ErrUnavailable) || errors.Is(err, errGlobalKillSwitchActive) {
			code = 403
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, 200, res)
}

func toolGetExecutionStatus(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	return s.executionStatus(ctx), nil
}

func toolListAgentVaults(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var empty struct{}
	if err := decodeToolArgs(rawArgs, &empty); err != nil {
		return nil, err
	}
	vaults, activeID, err := s.listAgentVaults(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"vaults":        vaults,
		"count":         len(vaults),
		"activeVaultId": activeID,
		"mainnetLocked": !hyperliquidActivationEnabled && !venuecrypto.HyperliquidActivationEnabled,
		"wenHeld":       !miningActivationEnabled,
	}, nil
}
