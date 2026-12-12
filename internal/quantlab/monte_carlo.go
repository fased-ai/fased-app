package quantlab

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
)

// MonteCarloRequest executes trade-level bootstrap or sequence-shuffle Monte Carlo stress testing.
type MonteCarloRequest struct {
	ScriptID         string         `json:"scriptId,omitempty"`
	Source           string         `json:"source,omitempty"`
	Config           BacktestConfig `json:"config"`
	Iterations       int            `json:"iterations,omitempty"`       // 100..5000 (default 1000)
	Method           string         `json:"method,omitempty"`           // iid_bootstrap | block_bootstrap | shuffle (default iid_bootstrap)
	BlockSize        int            `json:"blockSize,omitempty"`        // 2..20 (default 4, used by block_bootstrap)
	RuinThresholdPct float64        `json:"ruinThresholdPct,omitempty"` // 10..95 (default 50)
	Seed             uint64         `json:"seed,omitempty"`             // deterministic seed (default 42)
}

// PercentileBand summarizes a Monte Carlo distribution alongside mean and observed backtest value.
type PercentileBand struct {
	P5     float64 `json:"p5"`
	P25    float64 `json:"p25"`
	P50    float64 `json:"p50"`
	P75    float64 `json:"p75"`
	P95    float64 `json:"p95"`
	Mean   float64 `json:"mean"`
	Actual float64 `json:"actual"`
}

// MonteCarloFanPoint represents one trade-step checkpoint for the SVG fan chart.
type MonteCarloFanPoint struct {
	TradeStep int     `json:"tradeStep"`
	P5        float64 `json:"p5"`
	P25       float64 `json:"p25"`
	P50       float64 `json:"p50"`
	P75       float64 `json:"p75"`
	P95       float64 `json:"p95"`
	Actual    float64 `json:"actual"`
}

// DrawdownBreachStat reports the empirical probability of breaching a given max drawdown threshold.
type DrawdownBreachStat struct {
	ThresholdPct   float64 `json:"thresholdPct"`
	ProbabilityPct float64 `json:"probabilityPct"`
}

// MonteCarloResult captures complete trade-resampling stress-test distributions & fan chart series.
type MonteCarloResult struct {
	ScriptID             string               `json:"scriptId,omitempty"`
	ScriptName           string               `json:"scriptName,omitempty"`
	Venue                string               `json:"venue"`
	Symbol               string               `json:"symbol"`
	Interval             string               `json:"interval"`
	Method               string               `json:"method"`
	Iterations           int                  `json:"iterations"`
	BlockSize            int                  `json:"blockSize,omitempty"`
	TradeCount           int                  `json:"tradeCount"`
	InitialCapital       float64              `json:"initialCapital"`
	Seed                 uint64               `json:"seed"`
	RuinThresholdPct     float64              `json:"ruinThresholdPct"`
	FinalEquity          PercentileBand       `json:"finalEquity"`
	TotalReturnPct       PercentileBand       `json:"totalReturnPct"`
	MaxDrawdownPct       PercentileBand       `json:"maxDrawdownPct"`
	ProfitablePathsPct   float64              `json:"profitablePathsPct"`
	ProbabilityOfRuinPct float64              `json:"probabilityOfRuinPct"`
	DrawdownBreaches     []DrawdownBreachStat `json:"drawdownBreaches"`
	EquityBands          []MonteCarloFanPoint `json:"equityBands"`
	ReturnHistogram      []HistogramBucket    `json:"returnHistogram"`
	Verdict              string               `json:"verdict"` // RESILIENT | MODERATE | FRAGILE
	Warnings             []string             `json:"warnings,omitempty"`
	DurationMs           int64                `json:"durationMs"`
	GeneratedAt          int64                `json:"generatedAt"`
}

// RunMonteCarlo runs deterministic trade-level Monte Carlo stress testing (IID bootstrap, circular
// block bootstrap, or trade-order shuffle) to estimate drawdown tails, ruin risk, and equity fan bands.
func (s *Service) RunMonteCarlo(ctx context.Context, req MonteCarloRequest) (MonteCarloResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case validationSem <- struct{}{}:
		defer func() { <-validationSem }()
	case <-ctx.Done():
		return MonteCarloResult{}, ctx.Err()
	}

	mcCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	iters := req.Iterations
	if iters == 0 {
		iters = 1000
	}
	if iters < 100 || iters > 5000 {
		return MonteCarloResult{}, errors.New("iterations must be between 100 and 5000")
	}

	method := strings.ToLower(strings.TrimSpace(req.Method))
	switch method {
	case "", "iid_bootstrap":
		method = "iid_bootstrap"
	case "block_bootstrap", "shuffle":
	default:
		return MonteCarloResult{}, errors.New("method must be iid_bootstrap, block_bootstrap, or shuffle")
	}

	blockSize := req.BlockSize
	if blockSize == 0 {
		blockSize = 4
	}
	if blockSize < 2 || blockSize > 20 {
		return MonteCarloResult{}, errors.New("blockSize must be between 2 and 20")
	}

	ruinThresholdPct := req.RuinThresholdPct
	if ruinThresholdPct == 0 {
		ruinThresholdPct = 50.0
	}
	if math.IsNaN(ruinThresholdPct) || math.IsInf(ruinThresholdPct, 0) || ruinThresholdPct < 10 || ruinThresholdPct > 95 {
		return MonteCarloResult{}, errors.New("ruinThresholdPct must be between 10 and 95")
	}

	seed := req.Seed
	if seed == 0 {
		seed = 42
	}

	cfg, err := NormalizeBacktestConfig(req.Config)
	if err != nil {
		return MonteCarloResult{}, err
	}
	scriptID, scriptName, prog, err := s.resolveProgram(mcCtx, req.ScriptID, req.Source)
	if err != nil {
		return MonteCarloResult{}, err
	}
	candles, err := s.fetchCandles(mcCtx, cfg.Venue, cfg.Symbol, cfg.Interval, cfg.Limit, cfg.FromSec, cfg.ToSec)
	if err != nil {
		return MonteCarloResult{}, err
	}

	start := time.Now()
	evalCtx, cancelEval := context.WithTimeout(mcCtx, fasedscript.DefaultEvalTimeout)
	ev, err := prog.EvalContext(evalCtx, candles, cfg.Params)
	cancelEval()
	if err != nil {
		return MonteCarloResult{}, err
	}

	metrics, _, _, tradeRets := simulateRaw(candles, ev.Strategy, cfg)
	nTrades := len(tradeRets)
	if nTrades < 3 {
		return MonteCarloResult{}, fmt.Errorf("monte carlo requires at least 3 closed trades (got %d)", nTrades)
	}

	initCap := cfg.InitialCapital
	if initCap <= 0 {
		initCap = defaultInitialCapital
	}
	ruinFloor := initCap * (1.0 - ruinThresholdPct/100.0)

	// Build trade-step checkpoint indices (<= 60 points for smooth fan chart rendering).
	checkpoints := buildCheckpoints(nTrades, 60)
	numCP := len(checkpoints)
	cpIndexByStep := make(map[int]int, numCP)
	for ci, step := range checkpoints {
		cpIndexByStep[step] = ci
	}

	// Compute actual path checkpoints using exact compounding trade equity returns.
	actualCP := make([]float64, numCP)
	actualEq := initCap
	actualPeak := initCap
	actualMaxDD := 0.0
	actualCP[0] = initCap
	for i := 0; i < nTrades; i++ {
		actualEq *= (1.0 + tradeRets[i])
		if actualEq < 0 {
			actualEq = 0
		}
		if actualEq > actualPeak {
			actualPeak = actualEq
		}
		if actualPeak > 0 {
			dd := ((actualPeak - actualEq) / actualPeak) * 100.0
			if dd > actualMaxDD {
				actualMaxDD = dd
			}
		}
		if ci, ok := cpIndexByStep[i+1]; ok {
			actualCP[ci] = actualEq
		}
	}
	actualRetPct := ((actualEq - initCap) / initCap) * 100.0
	// Keep metrics.MaxDrawdownPct if intrabar DD exceeded trade-close DD.
	if metrics.MaxDrawdownPct > actualMaxDD {
		actualMaxDD = metrics.MaxDrawdownPct
	}

	finalEquities := make([]float64, iters)
	finalReturns := make([]float64, iters)
	maxDrawdowns := make([]float64, iters)
	ruinHits := make([]bool, iters)
	// Matrix [checkpoint][iter] for fast percentile computation per checkpoint.
	cpMatrix := make([][]float64, numCP)
	for ci := range cpMatrix {
		cpMatrix[ci] = make([]float64, iters)
	}

	workers := runtime.NumCPU()
	if workers > 4 {
		workers = 4
	}
	if workers < 1 {
		workers = 1
	}

	var nextIter int
	var mu sync.Mutex
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			order := make([]int, nTrades)
			for {
				if mcCtx.Err() != nil {
					return
				}
				mu.Lock()
				iter := nextIter
				nextIter++
				mu.Unlock()
				if iter >= iters {
					return
				}

				rng := permRNG(seed ^ uint64(iter+1)*0x9e3779b97f4a7c15)
				if rng == 0 {
					rng = 1
				}

				switch method {
				case "shuffle":
					for i := 0; i < nTrades; i++ {
						order[i] = i
					}
					for i := nTrades - 1; i > 0; i-- {
						j := rng.intn(i + 1)
						order[i], order[j] = order[j], order[i]
					}
				case "block_bootstrap":
					pos := 0
					for pos < nTrades {
						startIdx := rng.intn(nTrades)
						for b := 0; b < blockSize && pos < nTrades; b++ {
							order[pos] = (startIdx + b) % nTrades
							pos++
						}
					}
				default: // iid_bootstrap
					for i := 0; i < nTrades; i++ {
						order[i] = rng.intn(nTrades)
					}
				}

				eq := initCap
				peak := initCap
				maxDD := 0.0
				ruined := false
				cpMatrix[0][iter] = initCap

				for step := 0; step < nTrades; step++ {
					r := tradeRets[order[step]]
					eq *= (1.0 + r)
					if eq < 0 {
						eq = 0
					}
					if eq <= ruinFloor {
						ruined = true
					}
					if eq > peak {
						peak = eq
					}
					if peak > 0 {
						dd := ((peak - eq) / peak) * 100.0
						if dd > maxDD {
							maxDD = dd
						}
					}
					if ci, ok := cpIndexByStep[step+1]; ok {
						cpMatrix[ci][iter] = eq
					}
				}

				finalEquities[iter] = eq
				finalReturns[iter] = ((eq - initCap) / initCap) * 100.0
				maxDrawdowns[iter] = maxDD
				ruinHits[iter] = ruined
			}
		}()
	}
	wg.Wait()
	if err := mcCtx.Err(); err != nil {
		return MonteCarloResult{}, err
	}

	profitable := 0
	ruinedCount := 0
	ddThresholds := []float64{10, 20, 30, 40, 50}
	ddCounts := make([]int, len(ddThresholds))
	for i := 0; i < iters; i++ {
		if finalReturns[i] > 0 {
			profitable++
		}
		if ruinHits[i] {
			ruinedCount++
		}
		for ti, th := range ddThresholds {
			if maxDrawdowns[i] >= th {
				ddCounts[ti]++
			}
		}
	}

	breaches := make([]DrawdownBreachStat, len(ddThresholds))
	for ti, th := range ddThresholds {
		breaches[ti] = DrawdownBreachStat{
			ThresholdPct:   th,
			ProbabilityPct: round4((float64(ddCounts[ti]) / float64(iters)) * 100.0),
		}
	}

	equityBands := make([]MonteCarloFanPoint, numCP)
	for ci, step := range checkpoints {
		col := cpMatrix[ci]
		sort.Float64s(col)
		equityBands[ci] = MonteCarloFanPoint{
			TradeStep: step,
			P5:        sortedPercentile(col, 0.05),
			P25:       sortedPercentile(col, 0.25),
			P50:       sortedPercentile(col, 0.50),
			P75:       sortedPercentile(col, 0.75),
			P95:       sortedPercentile(col, 0.95),
			Actual:    round4(actualCP[ci]),
		}
	}

	eqBand := buildPercentileBand(finalEquities, actualEq)
	retBand := buildPercentileBand(finalReturns, actualRetPct)
	ddBand := buildPercentileBand(maxDrawdowns, actualMaxDD)
	profPct := round4((float64(profitable) / float64(iters)) * 100.0)
	ruinPct := round4((float64(ruinedCount) / float64(iters)) * 100.0)

	verdict := "FRAGILE"
	switch {
	case ruinPct <= 5.0 && retBand.P50 > 0 && ddBand.P95 <= 35.0:
		verdict = "RESILIENT"
	case ruinPct <= 15.0 && (retBand.P50 > 0 || profPct >= 50.0):
		verdict = "MODERATE"
	}

	var warnings []string
	if nTrades < 20 {
		warnings = append(warnings, fmt.Sprintf("Small trade sample (%d trades): tail confidence intervals are wide.", nTrades))
	}
	if ruinPct > 10.0 {
		warnings = append(warnings, fmt.Sprintf("%.1f%% of simulated paths breached the %.0f%% ruin threshold.", ruinPct, ruinThresholdPct))
	}

	return MonteCarloResult{
		ScriptID:             scriptID,
		ScriptName:           scriptName,
		Venue:                cfg.Venue,
		Symbol:               cfg.Symbol,
		Interval:             cfg.Interval,
		Method:               method,
		Iterations:           iters,
		BlockSize:            blockSize,
		TradeCount:           nTrades,
		InitialCapital:       round4(initCap),
		Seed:                 seed,
		RuinThresholdPct:     round4(ruinThresholdPct),
		FinalEquity:          eqBand,
		TotalReturnPct:       retBand,
		MaxDrawdownPct:       ddBand,
		ProfitablePathsPct:   profPct,
		ProbabilityOfRuinPct: ruinPct,
		DrawdownBreaches:     breaches,
		EquityBands:          equityBands,
		ReturnHistogram:      buildHistogram(finalReturns, 14),
		Verdict:              verdict,
		Warnings:             warnings,
		DurationMs:           time.Since(start).Milliseconds(),
		GeneratedAt:          s.now().UnixMilli(),
	}, nil
}

func buildCheckpoints(nTrades, maxPoints int) []int {
	if nTrades <= maxPoints {
		out := make([]int, nTrades+1)
		for i := 0; i <= nTrades; i++ {
			out[i] = i
		}
		return out
	}
	out := make([]int, 0, maxPoints+1)
	seen := make(map[int]bool, maxPoints+1)
	out = append(out, 0)
	seen[0] = true
	step := float64(nTrades) / float64(maxPoints)
	for i := 1; i < maxPoints; i++ {
		idx := int(math.Round(float64(i) * step))
		if idx < 1 {
			idx = 1
		}
		if idx >= nTrades {
			idx = nTrades - 1
		}
		if !seen[idx] {
			seen[idx] = true
			out = append(out, idx)
		}
	}
	if !seen[nTrades] {
		out = append(out, nTrades)
	}
	return out
}

func sortedPercentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Floor(p * float64(len(sorted)-1)))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return round4(sorted[idx])
}

func buildPercentileBand(vals []float64, actual float64) PercentileBand {
	if len(vals) == 0 {
		return PercentileBand{Actual: round4(actual)}
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	var sum float64
	for _, v := range cp {
		sum += v
	}
	return PercentileBand{
		P5:     sortedPercentile(cp, 0.05),
		P25:    sortedPercentile(cp, 0.25),
		P50:    sortedPercentile(cp, 0.50),
		P75:    sortedPercentile(cp, 0.75),
		P95:    sortedPercentile(cp, 0.95),
		Mean:   round4(sum / float64(len(cp))),
		Actual: round4(actual),
	}
}
