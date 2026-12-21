package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/fased-ai/fased-app/internal/agents"
	"github.com/fased-ai/fased-app/internal/wenmining"
)

func wenMiningAgentToolEntries() []agentToolEntry {
	return []agentToolEntry{
		{
			spec: AgentToolSpec{
				Name:        "wen_mining_status",
				Tier:        agents.ToolTierRead,
				Description: "Inspect native WEN/SAT mining lifecycle stage, cluster profile, active mining wallet, sanitized RPC host, and Self-Keeper state.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"cluster":  map[string]any{"type": "string", "description": "Cluster: devnet (default) or mainnet-beta."},
						"walletId": map[string]any{"type": "string", "description": "Optional specific RoleMining wallet ID."},
					},
				},
			},
			execute: toolWENMiningStatus,
		},
		{
			spec: AgentToolSpec{
				Name:        "wen_mining_round",
				Tier:        agents.ToolTierRead,
				Description: "Inspect current 10-minute WEN mining round slot, phase countdown, pool SOL, A-E bounds, and oracle quorum votes.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"cluster": map[string]any{"type": "string", "description": "Cluster: devnet (default) or mainnet-beta."},
					},
				},
			},
			execute: toolWENMiningRound,
		},
		{
			spec: AgentToolSpec{
				Name:        "wen_mining_oracle_status",
				Tier:        agents.ToolTierRead,
				Description: "Inspect standalone WEN oracle verifier cluster health, agreeing endpoints (oracle0..2), latency, and latest verified window slots.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"cluster": map[string]any{"type": "string", "description": "Cluster: devnet (default) or mainnet-beta."},
					},
				},
			},
			execute: toolWENMiningOracleStatus,
		},
		{
			spec: AgentToolSpec{
				Name:        "wen_mining_portfolio",
				Tier:        agents.ToolTierRead,
				Description: "Inspect WEN mining portfolio balances, claimable rounds, active sessions, and WENSAT/BTC staking overview.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"cluster":  map[string]any{"type": "string", "description": "Cluster: devnet (default) or mainnet-beta."},
						"walletId": map[string]any{"type": "string", "description": "Optional specific RoleMining wallet ID."},
					},
				},
			},
			execute: toolWENMiningPortfolio,
		},
		{
			spec: AgentToolSpec{
				Name:        "wen_mining_preview",
				Tier:        agents.ToolTierRead,
				Description: "Dry-run preview of a WEN mining commit distribution across buckets A-E and expected WENSAT/SOL exposure without signing or submitting.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"cluster":          map[string]any{"type": "string", "description": "Cluster: devnet (default) or mainnet-beta."},
						"walletId":         map[string]any{"type": "string", "description": "Optional specific RoleMining wallet ID."},
						"amountSol":        map[string]any{"type": "number", "description": "SOL commit amount (positive finite number)."},
						"bucketWeightsBps": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Optional 5 bucket weights in bps summing to 10000."},
						"presetId":         map[string]any{"type": "string", "description": "Optional preset strategy ID (wide, center, trendUp, trendDown, tails)."},
						"selection":        map[string]any{"type": "integer", "description": "Optional single bucket index 0..4."},
					},
					"required": []string{"amountSol"},
				},
			},
			execute: toolWENMiningPreview,
		},
		{
			spec: AgentToolSpec{
				Name:        "wen_mining_simulate",
				Tier:        agents.ToolTierRead,
				Description: "Simulate a WEN curve allocation strategy with zero lookahead against recent settled rounds.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"bucketsBps":  map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "Optional 5 bucket weights in bps summing to 10000 (defaults to wide 2000 each)."},
						"presetId":    map[string]any{"type": "string", "description": "Optional preset strategy ID (wide, center, trendUp, trendDown, tails)."},
						"perRoundSol": map[string]any{"type": "number", "description": "Simulated SOL per round (default 0.05)."},
						"limit":       map[string]any{"type": "integer", "description": "Max settled rounds to simulate (1-200, default 48)."},
					},
				},
			},
			execute: toolWENMiningSimulate,
		},
	}
}

type wenMiningClusterWalletArgs struct {
	Cluster  string `json:"cluster"`
	WalletID string `json:"walletId"`
}

func resolveMiningPresetBuckets(presetID string) ([5]uint16, bool) {
	switch strings.ToLower(strings.TrimSpace(presetID)) {
	case "", "wide":
		return [5]uint16{2000, 2000, 2000, 2000, 2000}, true
	case "center":
		return [5]uint16{500, 2500, 4000, 2500, 500}, true
	case "trendup", "trend_up":
		return [5]uint16{500, 1000, 2000, 3500, 3000}, true
	case "trenddown", "trend_down":
		return [5]uint16{3000, 3500, 2000, 1000, 500}, true
	case "tails":
		return [5]uint16{3500, 1000, 1000, 1000, 3500}, true
	default:
		return [5]uint16{}, false
	}
}

func toolWENMiningStatus(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var a wenMiningClusterWalletArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return nil, err
	}
	eng, err := s.wenMiningEngine()
	if err != nil {
		return nil, err
	}
	st, err := eng.StatusForWallet(ctx, a.Cluster, a.WalletID)
	if err != nil {
		return nil, err
	}
	lc := eng.GetLifecycleStatus(ctx, a.Cluster, a.WalletID)
	return map[string]any{
		"status":    st,
		"lifecycle": lc,
	}, nil
}

func toolWENMiningRound(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var a wenMiningClusterWalletArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return nil, err
	}
	eng, err := s.wenMiningEngine()
	if err != nil {
		return nil, err
	}
	return eng.CurrentRound(ctx, a.Cluster), nil
}

func toolWENMiningOracleStatus(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var a wenMiningClusterWalletArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return nil, err
	}
	eng, err := s.wenMiningEngine()
	if err != nil {
		return nil, err
	}
	return eng.OracleStatus(ctx, a.Cluster), nil
}

func toolWENMiningPortfolio(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var a wenMiningClusterWalletArgs
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return nil, err
	}
	eng, err := s.wenMiningEngine()
	if err != nil {
		return nil, err
	}
	pf, err := eng.Portfolio(ctx, a.Cluster, a.WalletID)
	if err != nil {
		return nil, err
	}
	stk, sErr := eng.StakingOverview(ctx, a.Cluster, a.WalletID)
	if sErr != nil {
		return map[string]any{"portfolio": pf}, nil
	}
	return map[string]any{
		"portfolio": pf,
		"staking":   stk,
	}, nil
}

func toolWENMiningPreview(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var a struct {
		Cluster          string   `json:"cluster"`
		WalletID         string   `json:"walletId"`
		AmountSOL        float64  `json:"amountSol"`
		BucketWeightsBps []uint16 `json:"bucketWeightsBps"`
		PresetID         string   `json:"presetId"`
		Selection        *uint8   `json:"selection"`
	}
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return nil, err
	}
	if a.AmountSOL <= 0 {
		return nil, errors.New("amountSol must be > 0")
	}
	eng, err := s.wenMiningEngine()
	if err != nil {
		return nil, err
	}
	req := wenmining.CommitRequest{
		WalletID:   a.WalletID,
		Cluster:    a.Cluster,
		AmountSOL:  a.AmountSOL,
		Selection:  a.Selection,
		StrategyID: strings.TrimSpace(a.PresetID),
	}
	if len(a.BucketWeightsBps) == 5 {
		var w [5]uint16
		copy(w[:], a.BucketWeightsBps)
		req.BucketWeights = &w
	} else if a.PresetID != "" {
		if b, ok := resolveMiningPresetBuckets(a.PresetID); ok {
			req.BucketWeights = &b
		}
	}
	return eng.PreviewCommit(ctx, req), nil
}

func toolWENMiningSimulate(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var a struct {
		BucketsBps  []uint16 `json:"bucketsBps"`
		PresetID    string   `json:"presetId"`
		PerRoundSOL float64  `json:"perRoundSol"`
		Limit       int      `json:"limit"`
	}
	if err := decodeToolArgs(rawArgs, &a); err != nil {
		return nil, err
	}
	buckets, _ := resolveMiningPresetBuckets("wide")
	if len(a.BucketsBps) == 5 {
		copy(buckets[:], a.BucketsBps)
	} else if a.PresetID != "" {
		if b, ok := resolveMiningPresetBuckets(a.PresetID); ok {
			buckets = b
		}
	}
	perRound := a.PerRoundSOL
	if perRound <= 0 {
		perRound = 0.05
	}
	limit := a.Limit
	if limit <= 0 || limit > 200 {
		limit = 48
	}
	eng, err := s.wenMiningEngine()
	if err != nil {
		return nil, err
	}
	return eng.SimulateStrategy(ctx, wenmining.SimulateRequest{
		BucketsBps:  buckets,
		PerRoundSOL: perRound,
		Limit:       limit,
	})
}
