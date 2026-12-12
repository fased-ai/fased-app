package quantlab

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
)

// WalkForwardRequest runs a standalone expanding or rolling Walk-Forward Analysis (WFA)
// with per-fold parameter optimization and strictly causal out-of-sample equity stitching.
type WalkForwardRequest struct {
	ScriptID   string         `json:"scriptId,omitempty"`
	Source     string         `json:"source,omitempty"`
	Config     BacktestConfig `json:"config"`
	Folds      int            `json:"folds,omitempty"`      // 2..12 (default 5)
	TrainRatio float64        `json:"trainRatio,omitempty"` // 0.40..0.85 (default 0.70)
	Mode       string         `json:"mode,omitempty"`       // expanding | rolling (default expanding)
	Objective  string         `json:"objective,omitempty"`  // sharpe | return | profit_factor | calmar (default sharpe)
}

// WalkForwardStudyFold captures one chronological train -> OOS fold in standalone WFA.
type WalkForwardStudyFold struct {
	Fold              int                `json:"fold"`
	TrainStartSec     int64              `json:"trainStartSec"`
	TrainEndSec       int64              `json:"trainEndSec"`
	TestStartSec      int64              `json:"testStartSec"`
	TestEndSec        int64              `json:"testEndSec"`
	TrainBars         int                `json:"trainBars"`
	TestBars          int                `json:"testBars"`
	BestParams        map[string]float64 `json:"bestParams"`
	TrainMetrics      BacktestMetrics    `json:"trainMetrics"`
	TestMetrics       BacktestMetrics    `json:"testMetrics"`
	OOSReturnPct      float64            `json:"oosReturnPct"`
	OOSSharpe         float64            `json:"oosSharpe"`
	OOSMaxDrawdownPct float64            `json:"oosMaxDrawdownPct"`
	OOSTrades         int                `json:"oosTrades"`
}

// WalkForwardResult summarizes standalone Walk-Forward Analysis with stitched OOS equity & stability metrics.
type WalkForwardResult struct {
	ScriptID           string                 `json:"scriptId,omitempty"`
	ScriptName         string                 `json:"scriptName,omitempty"`
	Venue              string                 `json:"venue"`
	Symbol             string                 `json:"symbol"`
	Interval           string                 `json:"interval"`
	Mode               string                 `json:"mode"`
	Objective          string                 `json:"objective"`
	FoldsCount         int                    `json:"foldsCount"`
	TrainRatio         float64                `json:"trainRatio"`
	Folds              []WalkForwardStudyFold `json:"folds"`
	StitchedEquity     []EquityPoint          `json:"stitchedEquity"`
	StitchedMetrics    BacktestMetrics        `json:"stitchedMetrics"`
	AvgISSharpe        float64                `json:"avgIsSharpe"`
	AvgOOSSharpe       float64                `json:"avgOosSharpe"`
	OOSEfficiencyRatio float64                `json:"oosEfficiencyRatio"`
	PositiveFoldsPct   float64                `json:"positiveFoldsPct"`
	StabilityScore     float64                `json:"stabilityScore"` // 0..100
	RecommendedParams  map[string]float64     `json:"recommendedParams"`
	Verdict            string                 `json:"verdict"` // ROBUST | MODERATE | OVERFIT
	Warnings           []string               `json:"warnings,omitempty"`
	BarCount           int                    `json:"barCount"`
	DurationMs         int64                  `json:"durationMs"`
	GeneratedAt        int64                  `json:"generatedAt"`
}

// RunWalkForward executes chronological expanding or rolling walk-forward analysis,
// optimizing parameters strictly on each train slice and stitching out-of-sample equity causally.
func (s *Service) RunWalkForward(ctx context.Context, req WalkForwardRequest) (WalkForwardResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case validationSem <- struct{}{}:
		defer func() { <-validationSem }()
	case <-ctx.Done():
		return WalkForwardResult{}, ctx.Err()
	}

	wfCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()

	foldsCount := req.Folds
	if foldsCount == 0 {
		foldsCount = 5
	}
	if foldsCount < 2 || foldsCount > 12 {
		return WalkForwardResult{}, errors.New("folds must be between 2 and 12")
	}

	trainRatio := req.TrainRatio
	if trainRatio == 0 {
		trainRatio = 0.70
	}
	if math.IsNaN(trainRatio) || math.IsInf(trainRatio, 0) || trainRatio < 0.40 || trainRatio > 0.85 {
		return WalkForwardResult{}, errors.New("trainRatio must be between 0.40 and 0.85")
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "", "expanding":
		mode = "expanding"
	case "rolling":
	default:
		return WalkForwardResult{}, errors.New("mode must be expanding or rolling")
	}

	objective := strings.ToLower(strings.TrimSpace(req.Objective))
	switch objective {
	case "", "sharpe":
		objective = "sharpe"
	case "return", "profit_factor", "calmar":
	default:
		return WalkForwardResult{}, errors.New("objective must be sharpe, return, profit_factor, or calmar")
	}

	cfg, err := NormalizeBacktestConfig(req.Config)
	if err != nil {
		return WalkForwardResult{}, err
	}
	scriptID, scriptName, prog, err := s.resolveProgram(wfCtx, req.ScriptID, req.Source)
	if err != nil {
		return WalkForwardResult{}, err
	}
	candles, err := s.fetchCandles(wfCtx, cfg.Venue, cfg.Symbol, cfg.Interval, cfg.Limit, cfg.FromSec, cfg.ToSec)
	if err != nil {
		return WalkForwardResult{}, err
	}
	n := len(candles)
	minRequired := foldsCount*15 + 30
	if n < minRequired {
		return WalkForwardResult{}, fmt.Errorf("walk-forward needs at least %d candles for %d folds (have %d)", minRequired, foldsCount, n)
	}

	start := time.Now()
	spec := buildParamGridWithAxes(prog.Inputs, cfg.Params)
	grid := spec.grid
	if len(grid) == 0 {
		grid = []map[string]float64{cfg.Params}
	}

	// Partition [0, n) into an initial train window + `foldsCount` equal non-overlapping OOS test blocks.
	// When mode == "expanding", train = [0, testStart); when mode == "rolling", train has fixed width rollingTrainBars.
	initialTrain := int(math.Round(float64(n) * trainRatio))
	minTestTotal := foldsCount * 10
	if n-initialTrain < minTestTotal {
		initialTrain = n - minTestTotal
	}
	if initialTrain < 20 {
		initialTrain = 20
	}
	oosTotal := n - initialTrain
	testStep := oosTotal / foldsCount
	if testStep < 8 {
		return WalkForwardResult{}, fmt.Errorf("insufficient out-of-sample bars per fold (%d)", testStep)
	}
	rollingTrainBars := initialTrain

	folds := make([]WalkForwardStudyFold, 0, foldsCount)
	stitchedEquity := make([]EquityPoint, 0, oosTotal+1)
	var stitchedTrades []TradeFill
	var stitchedBarReturns []float64
	stitchedEq := cfg.InitialCapital
	stitchedPeak := stitchedEq
	stitchedMaxDD := 0.0
	stitchedFees := 0.0
	stitchedFunding := 0.0

	var sumISSharpe, sumOOSSharpe float64
	positiveFolds := 0
	var warnings []string

	for fIdx := 0; fIdx < foldsCount; fIdx++ {
		if err := wfCtx.Err(); err != nil {
			return WalkForwardResult{}, err
		}
		testStart := initialTrain + fIdx*testStep
		testEnd := testStart + testStep
		if fIdx == foldsCount-1 || testEnd > n {
			testEnd = n
		}
		trainStart := 0
		if mode == "rolling" {
			trainStart = testStart - rollingTrainBars
			if trainStart < 0 {
				trainStart = 0
			}
		}
		trainSlice := candles[trainStart:testStart]
		if len(trainSlice) < 15 || testEnd-testStart < 5 {
			continue
		}

		// Optimize parameters strictly on trainSlice.
		bestEligibleScore := math.Inf(-1)
		bestActiveScore := math.Inf(-1)
		var bestEligibleParams, bestActiveParams map[string]float64
		var bestEligibleMetrics, bestActiveMetrics BacktestMetrics

		for _, params := range grid {
			if err := wfCtx.Err(); err != nil {
				return WalkForwardResult{}, err
			}
			cellCtx, cancelCell := context.WithTimeout(wfCtx, fasedscript.DefaultEvalTimeout)
			ev, eErr := prog.EvalContext(cellCtx, trainSlice, params)
			cancelCell()
			if eErr != nil {
				continue
			}
			m, _, _ := Simulate(trainSlice, ev.Strategy, cfg)
			sc := scoreOptimizeObjective(objective, m)
			if m.TradeCount >= 3 && sc > bestEligibleScore {
				bestEligibleScore = sc
				bestEligibleParams = ev.Params
				bestEligibleMetrics = m
			}
			if m.TradeCount > 0 && sc > bestActiveScore {
				bestActiveScore = sc
				bestActiveParams = ev.Params
				bestActiveMetrics = m
			}
		}

		chosen := grid[0]
		trainMetrics := BacktestMetrics{FinalEquity: cfg.InitialCapital}
		if !math.IsInf(bestEligibleScore, -1) {
			chosen = bestEligibleParams
			trainMetrics = bestEligibleMetrics
		} else if !math.IsInf(bestActiveScore, -1) {
			chosen = bestActiveParams
			trainMetrics = bestActiveMetrics
		} else {
			evalCtx, cancelEval := context.WithTimeout(wfCtx, fasedscript.DefaultEvalTimeout)
			ev, eErr := prog.EvalContext(evalCtx, trainSlice, chosen)
			cancelEval()
			if eErr == nil {
				trainMetrics, _, _ = Simulate(trainSlice, ev.Strategy, cfg)
				chosen = ev.Params
			}
		}

		// Evaluate OOS causally: compute indicators on candles[trainStart:testEnd] for warmup,
		// then slice signals starting at (testStart - trainStart) so trades execute strictly in [testStart, testEnd).
		prefixWithTest := candles[trainStart:testEnd]
		oosOffset := testStart - trainStart
		oosCtx, cancelOOS := context.WithTimeout(wfCtx, fasedscript.DefaultEvalTimeout)
		evOOS, oErr := prog.EvalContext(oosCtx, prefixWithTest, chosen)
		cancelOOS()
		var oosMetrics BacktestMetrics
		var oosTrades []TradeFill
		var oosCurve []EquityPoint
		if oErr == nil {
			slicedStrat := sliceStrategy(evOOS.Strategy, oosOffset)
			oosMetrics, oosTrades, oosCurve, _ = simulateRaw(candles[testStart:testEnd], slicedStrat, cfg)
		} else {
			oosMetrics = BacktestMetrics{FinalEquity: cfg.InitialCapital}
		}

		// Stitch OOS fold equity multiplicatively onto the running portfolio equity.
		foldBase := cfg.InitialCapital
		if foldBase <= 0 {
			foldBase = defaultInitialCapital
		}
		foldScale := stitchedEq / foldBase
		prevStitchedEq := stitchedEq
		for _, pt := range oosCurve {
			curEq := pt.Equity * foldScale
			if curEq > stitchedPeak {
				stitchedPeak = curEq
			}
			dd := 0.0
			if stitchedPeak > 0 {
				dd = ((stitchedPeak - curEq) / stitchedPeak) * 100.0
			}
			if dd > stitchedMaxDD {
				stitchedMaxDD = dd
			}
			if prevStitchedEq > 0 {
				stitchedBarReturns = append(stitchedBarReturns, (curEq-prevStitchedEq)/prevStitchedEq)
			}
			prevStitchedEq = curEq
			stitchedEquity = append(stitchedEquity, EquityPoint{
				Time:        pt.Time,
				Equity:      round4(curEq),
				DrawdownPct: round4(dd),
			})
		}
		if len(oosCurve) > 0 {
			stitchedEq = prevStitchedEq
		} else if oosMetrics.FinalEquity > 0 {
			stitchedEq = oosMetrics.FinalEquity * foldScale
		}
		for _, tr := range oosTrades {
			scaled := tr
			scaled.PnLUSD = round4(tr.PnLUSD * foldScale)
			scaled.FeeUSD = round4(tr.FeeUSD * foldScale)
			scaled.FundingUSD = round4(tr.FundingUSD * foldScale)
			scaled.NotionalUSD = round4(tr.NotionalUSD * foldScale)
			stitchedTrades = append(stitchedTrades, scaled)
		}
		stitchedFees += oosMetrics.TotalFeesUSD * foldScale
		stitchedFunding += oosMetrics.TotalFundingUSD * foldScale

		sumISSharpe += trainMetrics.AnnualizedSharpe
		sumOOSSharpe += oosMetrics.AnnualizedSharpe
		if oosMetrics.TotalReturnPct > 0 {
			positiveFolds++
		}

		folds = append(folds, WalkForwardStudyFold{
			Fold:              len(folds) + 1,
			TrainStartSec:     normalizeSimTimestampSec(candles[trainStart].Time),
			TrainEndSec:       normalizeSimTimestampSec(candles[testStart-1].Time),
			TestStartSec:      normalizeSimTimestampSec(candles[testStart].Time),
			TestEndSec:        normalizeSimTimestampSec(candles[testEnd-1].Time),
			TrainBars:         len(trainSlice),
			TestBars:          testEnd - testStart,
			BestParams:        cloneFloatMap(chosen),
			TrainMetrics:      trainMetrics,
			TestMetrics:       oosMetrics,
			OOSReturnPct:      oosMetrics.TotalReturnPct,
			OOSSharpe:         oosMetrics.AnnualizedSharpe,
			OOSMaxDrawdownPct: oosMetrics.MaxDrawdownPct,
			OOSTrades:         oosMetrics.TradeCount,
		})
	}

	if len(folds) == 0 {
		return WalkForwardResult{}, errors.New("no valid walk-forward folds produced")
	}

	avgIS := sumISSharpe / float64(len(folds))
	avgOOS := sumOOSSharpe / float64(len(folds))
	efficiency := 0.0
	if avgIS > 1e-6 {
		efficiency = avgOOS / avgIS
	} else if avgOOS > 0 {
		efficiency = 1.0
	}
	posPct := (float64(positiveFolds) / float64(len(folds))) * 100.0

	stitchedMetrics := computeMetrics(cfg, stitchedEq, stitchedFees, stitchedFunding, stitchedMaxDD, stitchedTrades, stitchedBarReturns)

	// Stability score (0..100): blends OOS efficiency (40 pts), positive-fold consistency (35 pts),
	// and stitched risk-adjusted return (25 pts).
	effPts := math.Max(0, math.Min(1.0, efficiency)) * 40.0
	posPts := (posPct / 100.0) * 35.0
	sharpePts := math.Max(0, math.Min(1.0, stitchedMetrics.AnnualizedSharpe/1.5)) * 25.0
	stability := round4(math.Max(0, math.Min(100, effPts+posPts+sharpePts)))

	verdict := "OVERFIT"
	switch {
	case stability >= 65 && stitchedMetrics.AnnualizedSharpe >= 0.5 && efficiency >= 0.5 && stitchedMetrics.TradeCount >= foldsCount:
		verdict = "ROBUST"
	case stability >= 40 && stitchedMetrics.TotalReturnPct > 0:
		verdict = "MODERATE"
	}

	if stitchedMetrics.TradeCount < foldsCount*2 {
		warnings = append(warnings, fmt.Sprintf("Low out-of-sample trade sample (%d trades across %d folds).", stitchedMetrics.TradeCount, len(folds)))
	}
	if avgIS > 0.5 && efficiency < 0.4 {
		warnings = append(warnings, "Sharp in-sample to out-of-sample degradation suggests parameter overfitting.")
	}

	recommended := cloneFloatMap(folds[len(folds)-1].BestParams)
	return WalkForwardResult{
		ScriptID:           scriptID,
		ScriptName:         scriptName,
		Venue:              cfg.Venue,
		Symbol:             cfg.Symbol,
		Interval:           cfg.Interval,
		Mode:               mode,
		Objective:          objective,
		FoldsCount:         len(folds),
		TrainRatio:         round4(trainRatio),
		Folds:              folds,
		StitchedEquity:     downsampleEquity(stitchedEquity, maxSerializedPoints),
		StitchedMetrics:    stitchedMetrics,
		AvgISSharpe:        round4(avgIS),
		AvgOOSSharpe:       round4(avgOOS),
		OOSEfficiencyRatio: round4(efficiency),
		PositiveFoldsPct:   round4(posPct),
		StabilityScore:     stability,
		RecommendedParams:  recommended,
		Verdict:            verdict,
		Warnings:           warnings,
		BarCount:           n,
		DurationMs:         time.Since(start).Milliseconds(),
		GeneratedAt:        s.now().UnixMilli(),
	}, nil
}

func cloneFloatMap(in map[string]float64) map[string]float64 {
	if len(in) == 0 {
		return map[string]float64{}
	}
	out := make(map[string]float64, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
