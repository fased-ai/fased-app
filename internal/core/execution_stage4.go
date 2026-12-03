package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/hyperliquid"
	"github.com/fased-ai/fased-app/internal/kalshi"
	"github.com/fased-ai/fased-app/internal/lighter"
	"github.com/fased-ai/fased-app/internal/onchain"
	"github.com/fased-ai/fased-app/internal/polymarket"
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
	PolymarketClient   *polymarket.Client
	KalshiClient       *kalshi.Client
	LighterClient      *lighter.Client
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
	PolymarketTestnetReady  bool   `json:"polymarketTestnetReady"`
	PolymarketSignerAddress string `json:"polymarketSignerAddress,omitempty"`
	KalshiDemoReady         bool   `json:"kalshiDemoReady"`
	KalshiKeyConfigured     bool   `json:"kalshiKeyConfigured"`
	KalshiKeyID             string `json:"kalshiKeyId,omitempty"`
	LighterTestnetReady     bool   `json:"lighterTestnetReady"`
	LighterPublicKey        string `json:"lighterPublicKey,omitempty"`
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
	mu                sync.Mutex
	profile           string
	mainnetPolicy     venuecrypto.MainnetCappedPolicy
	agentVaultID      string
	devnetExecutor    *onchain.DevnetExecutor
	devnetHost        string
	mainnetExecutor   *onchain.DevnetExecutor
	mainnetHost       string
	hyperliquidClient *hyperliquid.Client
	polymarketClient  *polymarket.Client
	kalshiClient      *kalshi.Client
	lighterClient     *lighter.Client
}

var (
	stage4RuntimeMu sync.RWMutex
	stage4Runtimes  = map[*Store]*stage4Runtime{}
)

func init() {
	stage4CapabilitiesHook = func(s *Store) (bool, bool, bool) {
		if s != nil && s.liveCustodyEnabled() {
			return true, true, false
		}
		rt := s.stage4Runtime()
		if rt != nil && (rt.profile == venuecrypto.ExecutionProfileTestnet || rt.profile == venuecrypto.ExecutionProfileMainnetCapped) {
			return true, true, false
		}
		return false, false, false
	}
	stage4LiveExecutionHook = func(s *Store) bool {
		rt := s.stage4Runtime()
		return rt != nil && (rt.profile == venuecrypto.ExecutionProfileTestnet || rt.profile == venuecrypto.ExecutionProfileMainnetCapped) && !hyperliquidActivationEnabled && !venuecrypto.HyperliquidActivationEnabled
	}
	stage4MainnetCappedHook = func(s *Store) (bool, uint64) {
		rt := s.stage4Runtime()
		if rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
			return true, rt.mainnetPolicy.MaxOrderMicroUSD
		}
		return false, 0
	}
	stage4ClearHook = func(s *Store) {
		s.clearStage4Runtime()
	}
}

func (s *Store) stage4MainnetCapped() (bool, uint64) {
	if stage4MainnetCappedHook != nil {
		return stage4MainnetCappedHook(s)
	}
	return false, 0
}

func (s *Store) stage4Runtime() *stage4Runtime {
	if s == nil {
		return nil
	}
	stage4RuntimeMu.RLock()
	defer stage4RuntimeMu.RUnlock()
	return stage4Runtimes[s]
}

func (s *Store) stage4HyperliquidClient(netName string) *hyperliquid.Client {
	rt := s.stage4Runtime()
	if rt != nil && rt.hyperliquidClient != nil && strings.EqualFold(rt.hyperliquidClient.Network(), netName) {
		return rt.hyperliquidClient
	}
	return nil
}

func (s *Store) clearStage4Runtime() {
	if s == nil {
		return
	}
	stage4RuntimeMu.Lock()
	rt := stage4Runtimes[s]
	delete(stage4Runtimes, s)
	stage4RuntimeMu.Unlock()
	if rt != nil {
		rt.mu.Lock()
		hl := rt.hyperliquidClient
		pm := rt.polymarketClient
		kl := rt.kalshiClient
		lt := rt.lighterClient
		rt.mu.Unlock()
		if hl != nil {
			hl.CloseIdleConnections()
		}
		if pm != nil {
			pm.CloseIdleConnections()
		}
		if kl != nil {
			kl.CloseIdleConnections()
		}
		if lt != nil {
			lt.CloseIdleConnections()
		}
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

	hlClient := cfg.HyperliquidClient
	if hlClient == nil {
		hlClient, err = hyperliquid.NewTestnetExecutionClient()
		if err != nil {
			return err
		}
	}
	pmClient := cfg.PolymarketClient
	if pmClient == nil {
		pmClient = polymarket.NewTestnetExecutionClient()
	}
	kClient := cfg.KalshiClient
	if kClient == nil {
		kClient = kalshi.NewDemoClient()
	}
	lClient := cfg.LighterClient
	if lClient == nil {
		lClient = lighter.NewTestnetClient()
	}

	stage4RuntimeMu.Lock()
	stage4Runtimes[s] = &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileTestnet,
		agentVaultID:      strings.TrimSpace(cfg.AgentVaultID),
		devnetExecutor:    devnetExec,
		devnetHost:        devnetHost,
		hyperliquidClient: hlClient,
		polymarketClient:  pmClient,
		kalshiClient:      kClient,
		lighterClient:     lClient,
	}
	stage4RuntimeMu.Unlock()
	return nil
}

func (s *Store) configureMainnetCappedExecution(_ context.Context, cfg TestnetExecutionConfig) error {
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

	hlClient := cfg.HyperliquidClient
	if hlClient != nil {
		if !hlClient.Controlled() || !hlClient.MainnetCapped() || hlClient.Network() != "mainnet" {
			return venuecrypto.ErrUnavailable
		}
	} else {
		hlClient, err = hyperliquid.NewMainnetCappedExecutionClient()
		if err != nil {
			return err
		}
	}

	if err := s.configureStage5MainnetCapped(cfg.MainnetPolicy.MaxOrderMicroUSD); err != nil {
		return err
	}
	if err := s.configureStage6MainnetCapped(cfg.MainnetPolicy.MaxOrderMicroUSD); err != nil {
		return err
	}
	stage4RuntimeMu.Lock()
	stage4Runtimes[s] = &stage4Runtime{
		profile:           venuecrypto.ExecutionProfileMainnetCapped,
		mainnetPolicy:     cfg.MainnetPolicy,
		agentVaultID:      strings.TrimSpace(cfg.AgentVaultID),
		mainnetExecutor:   mainnetExec,
		mainnetHost:       mainnetHost,
		hyperliquidClient: hlClient,
	}
	stage4RuntimeMu.Unlock()
	return nil
}

// ConfigureTestnetExecution enables opt-in Stage 4 execution on Server.
func (server *Server) ConfigureTestnetExecution(ctx context.Context, cfg TestnetExecutionConfig) error {
	if server == nil || server.Store == nil {
		return venuecrypto.ErrUnavailable
	}
	return server.Store.ConfigureTestnetExecution(ctx, cfg)
}

func (s *Store) hyperliquidRequiresStepUp() bool {
	if hyperliquidActivationEnabled || venuecrypto.HyperliquidActivationEnabled {
		return true
	}
	rt := s.stage4Runtime()
	return rt != nil && rt.profile == venuecrypto.ExecutionProfileMainnetCapped
}

func (s *Store) custodyHyperliquidReady(ctx context.Context, network string) bool {
	cs, err := s.custodyBackend()
	if err != nil || cs == nil {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	keys, err := cs.ListHyperliquidAgentKeys(probeCtx)
	if err != nil {
		return false
	}
	for _, k := range keys {
		if network == "" || strings.EqualFold(k.Network, network) {
			return true
		}
	}
	return false
}

func (s *Store) executionStatus(ctx context.Context) ExecutionStatusView {
	view := ExecutionStatusView{
		Profile:       venuecrypto.ExecutionProfileOff,
		MainnetLocked: !hyperliquidActivationEnabled && !venuecrypto.HyperliquidActivationEnabled && !venuecrypto.PolymarketActivationEnabled && !venuecrypto.KalshiActivationEnabled && !venuecrypto.LighterActivationEnabled,
		WENHeld:       !miningActivationEnabled,
	}
	rt := s.stage4Runtime()
	if rt == nil || (rt.profile != venuecrypto.ExecutionProfileTestnet && rt.profile != venuecrypto.ExecutionProfileMainnetCapped) {
		if s.liveCustodyEnabled() {
			view.Available = true
			view.WalletSigner = true
			view.FinancialExecution = true
			view.MainnetLocked = false
		}
		return view
	}
	view.Profile = rt.profile
	view.Available = true
	wantHLNet := "testnet"
	if rt.profile == venuecrypto.ExecutionProfileMainnetCapped {
		wantHLNet = "mainnet"
	}
	hlReady := s.custodyHyperliquidReady(ctx, wantHLNet)
	hasCustody := false
	if cs, err := s.custodyBackend(); err == nil && cs != nil {
		hasCustody = true
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if ws, wErr := cs.ListWallets(probeCtx); wErr == nil && len(ws) > 0 {
			view.SignerPublicKey = ws[0].PublicKey
			view.SignerNetwork = ws[0].RPC.Cluster
		}
		cancel()
	}
	hasLiveStage4Venue := hasCustody || rt.devnetExecutor != nil || rt.mainnetExecutor != nil || hlReady
	view.WalletSigner = hasLiveStage4Venue
	view.FinancialExecution = hasLiveStage4Venue
	view.SignerTestnetActive = hasCustody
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
		"available":              true,
		"executionEnabled":       view.FinancialExecution,
		"profile":                view.Profile,
		"mainnetLocked":          view.MainnetLocked,
		"mainnetCapped":          view.MainnetCapped,
		"wenHeld":                view.WENHeld,
		"solanaDevnetReady":      view.SolanaDevnetReady,
		"solanaMainnetReady":     view.SolanaMainnetReady,
		"hyperliquidTestnet":     view.HyperliquidTestnet,
		"hyperliquidMainnet":     view.HyperliquidMainnet,
		"polymarketTestnetReady": view.PolymarketTestnetReady,
		"kalshiDemoReady":        view.KalshiDemoReady,
		"lighterTestnetReady":    view.LighterTestnetReady,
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
