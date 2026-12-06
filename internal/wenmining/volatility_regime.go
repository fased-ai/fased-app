package wenmining

import (
	"math"
	"sort"
)

// VolatilityTier mirrors WEN's 4-tier BTC realized-volatility range selector.
type VolatilityTier string

const (
	VolatilityCalm     VolatilityTier = "calm"
	VolatilityStandard VolatilityTier = "standard"
	VolatilityElevated VolatilityTier = "elevated"
	VolatilityHighVol  VolatilityTier = "high_vol"

	volatilityMinSamples  = 6
	volatilityCooldownSec = int64(21600) // 6h cooldown between tier shifts
)

// VolatilityParams defines (innerBps, outerBps) settlement boundaries for a tier.
type VolatilityParams struct {
	Tier     VolatilityTier `json:"tier"`
	InnerBps uint16         `json:"innerBps"`
	OuterBps uint16         `json:"outerBps"`
}

var volatilityTierSpecs = map[VolatilityTier]VolatilityParams{
	VolatilityCalm:     {Tier: VolatilityCalm, InnerBps: 4, OuterBps: 15},
	VolatilityStandard: {Tier: VolatilityStandard, InnerBps: 5, OuterBps: 20},
	VolatilityElevated: {Tier: VolatilityElevated, InnerBps: 8, OuterBps: 30},
	VolatilityHighVol:  {Tier: VolatilityHighVol, InnerBps: 12, OuterBps: 45},
}

// VolatilityRegimeState tracks hysteresis state across round ticks.
type VolatilityRegimeState struct {
	Tier      VolatilityTier `json:"tier"`
	ChangedAt int64          `json:"changedAt"`
}

// VolatilityRegimeDecision captures the selected regime and next state.
type VolatilityRegimeDecision struct {
	Params    VolatilityParams      `json:"params"`
	NextState VolatilityRegimeState `json:"nextState"`
	Changed   bool                  `json:"changed"`
	Reason    string                `json:"reason"`
}

// ParamsForVolatilityTier returns canonical (innerBps, outerBps) for a tier, defaulting to standard.
func ParamsForVolatilityTier(tier VolatilityTier) VolatilityParams {
	if p, ok := volatilityTierSpecs[tier]; ok {
		return p
	}
	return volatilityTierSpecs[VolatilityStandard]
}

// ComputeRealizedVolBps computes WEN-canonical median(|returnBps|) over closed 10m bars
// (matching keeper-lean-v1-daemon.mjs selectVolatilityRegimeTier).
func ComputeRealizedVolBps(bars []CandleBar) (float64, int) {
	if len(bars) < 2 {
		return 0, 0
	}
	absMoves := make([]float64, 0, len(bars))
	for _, b := range bars {
		if b.Open <= 0 || b.Close <= 0 {
			continue
		}
		absMoves = append(absMoves, math.Abs(((b.Close-b.Open)/b.Open)*10_000.0))
	}
	samples := len(absMoves)
	if samples == 0 {
		return 0, 0
	}
	sort.Float64s(absMoves)
	mid := samples / 2
	if samples%2 == 1 {
		return absMoves[mid], samples
	}
	return (absMoves[mid-1] + absMoves[mid]) / 2.0, samples
}

// SelectVolatilityRegime applies WEN's 4-tier volatility selector with cold-start default,
// deadband hysteresis, and 6h cooldown between regime transitions.
func SelectVolatilityRegime(
	state VolatilityRegimeState,
	realizedVolBps float64,
	sampleCount int,
	nowSec int64,
) VolatilityRegimeDecision {
	if sampleCount < volatilityMinSamples || math.IsNaN(realizedVolBps) || math.IsInf(realizedVolBps, 0) {
		cur := state.Tier
		if cur == "" {
			cur = VolatilityStandard
		}
		if cur != VolatilityStandard && state.ChangedAt > 0 && nowSec-state.ChangedAt < volatilityCooldownSec {
			return VolatilityRegimeDecision{
				Params:    ParamsForVolatilityTier(cur),
				NextState: state,
				Reason:    "cold_start_cooldown_hold",
			}
		}
		return VolatilityRegimeDecision{
			Params: ParamsForVolatilityTier(VolatilityStandard),
			NextState: VolatilityRegimeState{
				Tier:      VolatilityStandard,
				ChangedAt: state.ChangedAt,
			},
			Reason: "cold_start_standard",
		}
	}

	// Uninitialized state jumps straight to matching midpoint bucket once minSamples is met.
	if state.Tier == "" {
		var initial VolatilityTier
		switch {
		case realizedVolBps < 6.0:
			initial = VolatilityCalm
		case realizedVolBps < 12.0:
			initial = VolatilityStandard
		case realizedVolBps < 22.0:
			initial = VolatilityElevated
		default:
			initial = VolatilityHighVol
		}
		return VolatilityRegimeDecision{
			Params: ParamsForVolatilityTier(initial),
			NextState: VolatilityRegimeState{
				Tier:      initial,
				ChangedAt: nowSec,
			},
			Changed: true,
			Reason:  "initial_selection",
		}
	}

	if state.ChangedAt > 0 && nowSec-state.ChangedAt < volatilityCooldownSec {
		return VolatilityRegimeDecision{
			Params:    ParamsForVolatilityTier(state.Tier),
			NextState: state,
			Reason:    "cooldown_active",
		}
	}

	next := state.Tier
	switch state.Tier {
	case VolatilityCalm:
		switch {
		case realizedVolBps >= 24.0:
			next = VolatilityHighVol
		case realizedVolBps >= 13.2:
			next = VolatilityElevated
		case realizedVolBps >= 6.8:
			next = VolatilityStandard
		}
	case VolatilityStandard:
		switch {
		case realizedVolBps >= 24.0:
			next = VolatilityHighVol
		case realizedVolBps >= 13.2:
			next = VolatilityElevated
		case realizedVolBps <= 5.2:
			next = VolatilityCalm
		}
	case VolatilityElevated:
		switch {
		case realizedVolBps >= 24.0:
			next = VolatilityHighVol
		case realizedVolBps <= 5.2:
			next = VolatilityCalm
		case realizedVolBps <= 10.8:
			next = VolatilityStandard
		}
	case VolatilityHighVol:
		switch {
		case realizedVolBps <= 5.2:
			next = VolatilityCalm
		case realizedVolBps <= 10.8:
			next = VolatilityStandard
		case realizedVolBps <= 20.0:
			next = VolatilityElevated
		}
	default:
		next = VolatilityStandard
	}

	if next == state.Tier {
		return VolatilityRegimeDecision{
			Params:    ParamsForVolatilityTier(state.Tier),
			NextState: state,
			Reason:    "hysteresis_hold",
		}
	}
	return VolatilityRegimeDecision{
		Params: ParamsForVolatilityTier(next),
		NextState: VolatilityRegimeState{
			Tier:      next,
			ChangedAt: nowSec,
		},
		Changed: true,
		Reason:  "threshold_crossed",
	}
}
