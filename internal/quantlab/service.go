package quantlab

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
)

// Config parameterizes the deterministic QuantLab Service.
type Config struct {
	DataDir      string
	FixtureMode  bool
	Now          func() time.Time
	MarketReader func(ctx context.Context, venue, symbol, interval string, limit int) ([]marketdata.Candle, error)
	CandleReader func(ctx context.Context, q marketdata.CandleQuery) ([]marketdata.Candle, error)
}

// Service manages FasedScript storage, deterministic causal backtests,
// 4-Gate statistical validation runs, and paper/shadow promotion eligibility.
type Service struct {
	historyBusy atomic.Bool
	store       *store
	now         func() time.Time
	cfg         Config
}

// NewService opens isolated <dataDir>/quantlab/lab.sqlite storage and seeds built-in templates.
func NewService(cfg Config) (*Service, error) {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	st, err := openStore(cfg.DataDir, nowFn)
	if err != nil {
		return nil, err
	}
	return &Service{
		store: st,
		now:   nowFn,
		cfg:   cfg,
	}, nil
}

// Close closes the isolated SQLite store deterministically.
func (s *Service) Close() error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.close()
}

// ListScripts returns all built-in and custom FasedScript records.
func (s *Service) ListScripts(ctx context.Context) ([]ScriptRecord, error) {
	return s.store.listScripts(ctx)
}

// StrategyIndex is the source-free view of the script catalog for agents.
func (s *Service) StrategyIndex(ctx context.Context) ([]map[string]any, error) {
	scripts, err := s.ListScripts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(scripts))
	for _, sc := range scripts {
		out = append(out, map[string]any{"id": sc.ID, "name": sc.Name, "category": sc.Category, "updatedAt": sc.UpdatedAt})
	}
	return out, nil
}

// GetScript returns one stored script by ID.
func (s *Service) GetScript(ctx context.Context, id string) (ScriptRecord, bool, error) {
	return s.store.getScript(ctx, id)
}

// Drafts only accept owner-reviewable script fields. Hub trust and revision notes
// cannot be supplied by a tool.
type draftLabScriptArgs struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Source      string `json:"source"`
}

func ParseScriptDraft(raw json.RawMessage, decode func(json.RawMessage, any) error) (ScriptInput, error) {
	var a draftLabScriptArgs
	if err := decode(raw, &a); err != nil {
		return ScriptInput{}, err
	}
	id, err := ValidateSafeID(a.ID)
	if err != nil {
		return ScriptInput{}, err
	}
	name := strings.TrimSpace(a.Name)
	if name == "" || len(name) > 80 {
		return ScriptInput{}, errors.New("script name must be 1-80 characters")
	}
	if strings.TrimSpace(a.Source) == "" {
		return ScriptInput{}, errors.New("script source is required")
	}
	if _, err := fasedscript.Compile(a.Source); err != nil {
		return ScriptInput{}, fmt.Errorf("invalid FasedScript source: %w", err)
	}
	return ScriptInput{
		ID:          id,
		Name:        name,
		Category:    strings.TrimSpace(a.Category),
		Description: strings.TrimSpace(a.Description),
		Source:      a.Source,
	}, nil
}

// SaveScript compiles and persists a custom FasedScript definition cleanly.
func (s *Service) SaveScript(ctx context.Context, in ScriptInput) (ScriptRecord, error) {
	return s.store.saveScript(ctx, in)
}

// DeleteScript deletes a custom non-built-in script by ID.
func (s *Service) DeleteScript(ctx context.Context, id string) (bool, error) {
	return s.DeleteScriptAtRevision(ctx, id, nil)
}

// DeleteScriptAtRevision removes only the reviewed revision when supplied.
func (s *Service) DeleteScriptAtRevision(ctx context.Context, id string, expected *string) (bool, error) {
	return s.store.deleteScript(ctx, id, expected)
}

// ListScriptVersions returns historical versions recorded for a custom script.
func (s *Service) ListScriptVersions(ctx context.Context, scriptID string, limit int) ([]ScriptVersion, error) {
	return s.store.listScriptVersions(ctx, scriptID, limit)
}

// RestoreScriptVersion restores a prior saved script snapshot as a new latest version.
func (s *Service) RestoreScriptVersion(ctx context.Context, scriptID string, version int) (ScriptRecord, error) {
	return s.RestoreScriptVersionAtRevision(ctx, scriptID, version, nil)
}

// RestoreScriptVersionAtRevision guards restoration against concurrent edits.
func (s *Service) RestoreScriptVersionAtRevision(ctx context.Context, scriptID string, version int, expected *string) (ScriptRecord, error) {
	return s.store.restoreScriptVersion(ctx, scriptID, version, expected)
}

// ListRuns returns compact summaries of recent persisted 4-Gate validation runs.
func (s *Service) ListRuns(ctx context.Context, limit int) ([]ValidationRunSummary, error) {
	return s.store.listRuns(ctx, limit)
}

// GetRun retrieves a complete persisted 4-Gate validation record by ID.
func (s *Service) GetRun(ctx context.Context, id string) (ValidationRunRecord, bool, error) {
	return s.store.getRun(ctx, id)
}

func (s *Service) resolveProgram(ctx context.Context, scriptID, inlineSource string) (id string, name string, prog *fasedscript.Program, err error) {
	if trimmedSrc := strings.TrimSpace(inlineSource); trimmedSrc != "" {
		resolvedID := strings.TrimSpace(scriptID)
		if resolvedID == "" {
			resolvedID = "inline"
		}
		compiled, cErr := fasedscript.CompileCached(resolvedID, inlineSource)
		if cErr != nil {
			return "", "", nil, cErr
		}
		return resolvedID, resolvedID, compiled, nil
	}
	safeID, err := ValidateSafeID(scriptID)
	if err != nil {
		return "", "", nil, err
	}
	rec, found, err := s.store.getScript(ctx, safeID)
	if err != nil {
		return "", "", nil, err
	}
	if !found {
		return "", "", nil, os.ErrNotExist
	}
	compiled, cErr := fasedscript.CompileCached(rec.ID, rec.Source)
	if cErr != nil {
		return "", "", nil, cErr
	}
	return rec.ID, rec.Name, compiled, nil
}

// StrategyDecision is a signal at bar close, before any simulated fill.
type StrategyDecision struct {
	At     int64  `json:"at"`
	Signal string `json:"signal"`
}

func decisions(candles []marketdata.Candle, strategy fasedscript.StrategySpec, interval string, asOf int64) []StrategyDecision {
	step, err := marketdata.IntervalSeconds(interval)
	if err != nil {
		return nil
	}
	var out []StrategyDecision
	for i, b := range candles {
		closeAt := b.Time + step
		if closeAt > asOf || b.AvailableAt > closeAt {
			break
		}
		if signal := strategy.SignalAt(i); signal != "" {
			out = append(out, StrategyDecision{closeAt, signal})
		}
	}
	return out
}

func (s *Service) fetchCandles(ctx context.Context, venue, symbol, interval string, limit int, fromSec, toSec int64) ([]marketdata.Candle, error) {
	asOf := s.now().Unix()
	if toSec > 0 && toSec < asOf {
		asOf = toSec
	}
	// History pages include the bar opening at the cutoff. Reserve a slot
	// for it even with an explicit start, then trim to closed bars below.
	pageSize := limit + 1
	var candles []marketdata.Candle
	var err error
	if s.cfg.CandleReader != nil {
		candles, err = s.cfg.CandleReader(ctx, marketdata.CandleQuery{
			Venue:    venue,
			Symbol:   symbol,
			Interval: interval,
			Limit:    pageSize,
			FromSec:  fromSec,
			ToSec:    asOf,
			Options:  marketdata.TransformOptions{Style: marketdata.StyleStandard},
		})
	} else if s.cfg.MarketReader != nil {
		candles, err = s.cfg.MarketReader(ctx, venue, symbol, interval, pageSize)
	} else {
		return nil, errors.New("market data reader unavailable")
	}
	if err != nil {
		return nil, err
	}
	candles, err = marketdata.DecisionCandles(candles, interval, fromSec, asOf, limit, true)
	if err != nil {
		return nil, err
	}
	if len(candles) < 30 {
		return nil, errors.New("at least 30 candles required for QuantLab evaluation")
	}
	return candles, nil
}

// ValidateStrategyResult keeps the chart, simulation and workflow on the
// same decision. Defaults are valid only for inputs the caller did not set.
func ValidateStrategyResult(ev fasedscript.EvalResult, params map[string]float64) error {
	for name, want := range params {
		if got, ok := ev.Params[name]; !ok || got != want {
			return fmt.Errorf("strategy parameter %q is missing or outside its range", name)
		}
	}
	// SignalAt prioritizes long while the simulator skips opposing entries.
	// Reject that ambiguity before either consumer chooses a direction.
	for i := range min(len(ev.Strategy.Long), len(ev.Strategy.Short)) {
		if ev.Strategy.Long[i] && ev.Strategy.Short[i] {
			return fmt.Errorf("conflicting long and short entries at bar %d", i+1)
		}
	}
	return nil
}

// EvaluateIndicator evaluates a compiled script over market candles and emits JSON-safe plots.
func (s *Service) EvaluateIndicator(ctx context.Context, req EvalIndicatorRequest) (EvalIndicatorResult, error) {
	normCfg, err := NormalizeBacktestConfig(BacktestConfig{
		Venue:    req.Venue,
		Symbol:   req.Symbol,
		Interval: req.Interval,
		Limit:    req.Limit,
		FromSec:  req.FromSec,
		ToSec:    req.ToSec,
		Params:   req.Params,
	})
	if err != nil {
		return EvalIndicatorResult{}, err
	}

	scriptID, _, prog, err := s.resolveProgram(ctx, req.ScriptID, req.Source)
	if err != nil {
		return EvalIndicatorResult{}, err
	}
	asOf := s.now().Unix()
	candles := req.ChartBars
	if candles == nil {
		candles, err = s.fetchCandles(ctx, normCfg.Venue, normCfg.Symbol, normCfg.Interval, normCfg.Limit, normCfg.FromSec, normCfg.ToSec)
		if err != nil {
			return EvalIndicatorResult{}, err
		}
	} else {
		if len(candles) < 30 || len(candles) > 320 || req.FromSec != 0 || req.ToSec != 0 {
			return EvalIndicatorResult{}, errors.New("chart evaluation requires 30 to 320 displayed bars")
		}
		now := asOf
		var prev int64
		for _, b := range candles {
			if b.Time > now || b.AvailableAt > now || b.AvailableAt != 0 && b.AvailableAt < b.Time {
				return EvalIndicatorResult{}, errors.New("invalid chart observation time")
			}
			if b.Time <= prev || b.Low <= 0 || b.High < max(b.Open, b.Close) || b.Low > min(b.Open, b.Close) || b.Volume < 0 || math.IsNaN(b.Open+b.High+b.Low+b.Close+b.Volume) || math.IsInf(b.Open+b.High+b.Low+b.Close+b.Volume, 0) || b.BuyVolume != 0 || b.SellVolume != 0 || b.Trades != 0 {
				return EvalIndicatorResult{}, errors.New("invalid chart candle")
			}
			prev = b.Time
		}
		normCfg.Venue = "chart"
	}

	evalCtx, cancelEval := context.WithTimeout(ctx, fasedscript.DefaultEvalTimeout)
	ev, err := prog.EvalContext(evalCtx, candles, normCfg.Params)
	cancelEval()
	if err == nil {
		err = ValidateStrategyResult(ev, normCfg.Params)
	}
	if err != nil {
		return EvalIndicatorResult{}, err
	}
	times := make([]int64, len(candles))
	for i, c := range candles {
		times[i] = c.Time
	}

	return EvalIndicatorResult{
		ScriptID:  scriptID,
		Venue:     normCfg.Venue,
		Symbol:    normCfg.Symbol,
		Interval:  normCfg.Interval,
		Times:     times,
		Decisions: decisions(candles, ev.Strategy, normCfg.Interval, asOf),
		Inputs:    ev.Inputs,
		Params:    ev.Params,
		Plots:     ev.Plots,
		Signals:   ev.Signals,
		BarCount:  ev.BarCount,
	}, nil
}

// RunBacktest executes a deterministic next-bar-open backtest without look-ahead.
func (s *Service) RunBacktest(ctx context.Context, req BacktestRequest) (BacktestResult, error) {
	cfg, err := NormalizeBacktestConfig(req.Config)
	if err != nil {
		return BacktestResult{}, err
	}
	scriptID, _, prog, err := s.resolveProgram(ctx, req.ScriptID, req.Source)
	if err != nil {
		return BacktestResult{}, err
	}
	candles, err := s.fetchCandles(ctx, cfg.Venue, cfg.Symbol, cfg.Interval, cfg.Limit, cfg.FromSec, cfg.ToSec)
	if err != nil {
		return BacktestResult{}, err
	}
	evalCtx, cancelEval := context.WithTimeout(ctx, fasedscript.DefaultEvalTimeout)
	ev, err := prog.EvalContext(evalCtx, candles, cfg.Params)
	cancelEval()
	if err == nil {
		err = ValidateStrategyResult(ev, cfg.Params)
	}
	if err != nil {
		return BacktestResult{}, err
	}
	metrics, trades, equity := Simulate(candles, ev.Strategy, cfg)
	input := sha256.New()
	if err := json.NewEncoder(input).Encode([]string{cfg.Venue, cfg.Symbol, cfg.Interval}); err != nil {
		return BacktestResult{}, err
	}
	if err := json.NewEncoder(input).Encode(candles); err != nil {
		return BacktestResult{}, err
	}
	step, _ := marketdata.IntervalSeconds(cfg.Interval)
	return BacktestResult{
		DatasetID: fmt.Sprintf("%x", input.Sum(nil)), StrategyID: fasedscript.SourceDigest(prog.Source),
		DecisionTime: candles[len(candles)-1].Time + step,
		Decisions:    decisions(candles, ev.Strategy, cfg.Interval, candles[len(candles)-1].Time+step),
		Assumptions:  "Closed bars, next open, stop before target on ambiguous bars. Funding uses the prior close at UTC hour boundaries on Hyperliquid and Lighter, elapsed time for other perpetuals and zero for recognized spot markets. Configured fees and slippage. No depth or queue model.",
		ScriptID:     scriptID,
		Config:       cfg,
		Metrics:      metrics,
		Trades:       trades,
		Equity:       equity,
		Plots:        ev.Plots,
		Params:       ev.Params,
		BarCount:     len(candles),
	}, nil
}

// EvaluateValidation runs deterministic Gates 1-4 without persisting to lab.sqlite (read-only tool use).
func (s *Service) EvaluateValidation(ctx context.Context, req ValidateRequest) (ValidationRunRecord, error) {
	cfg, err := NormalizeBacktestConfig(req.Config)
	if err != nil {
		return ValidationRunRecord{}, err
	}
	scriptID, scriptName, prog, err := s.resolveProgram(ctx, req.ScriptID, req.Source)
	if err != nil {
		return ValidationRunRecord{}, err
	}
	candles, err := s.fetchCandles(ctx, cfg.Venue, cfg.Symbol, cfg.Interval, cfg.Limit, cfg.FromSec, cfg.ToSec)
	if err != nil {
		return ValidationRunRecord{}, err
	}

	start := time.Now()
	report, err := RunFourGateValidation(ctx, candles, prog, cfg)
	if err != nil {
		return ValidationRunRecord{}, err
	}
	durMs := time.Since(start).Milliseconds()
	return ValidationRunRecord{
		ScriptID:   scriptID,
		ScriptName: scriptName,
		Config:     cfg,
		Report:     report,
		DurationMs: durMs,
		CreatedAt:  s.now().UnixMilli(),
	}, nil
}

// RunValidation executes Gates 1-4 (plateau, bar permutations, walk-forward + holdout,
// WF permutations) and persists the resulting ValidationRunRecord into lab.sqlite.
func (s *Service) RunValidation(ctx context.Context, req ValidateRequest) (ValidationRunRecord, error) {
	rec, err := s.EvaluateValidation(ctx, req)
	if err != nil {
		return ValidationRunRecord{}, err
	}
	return s.store.insertRun(ctx, ValidationRunRecord{
		ScriptID:   rec.ScriptID,
		ScriptName: rec.ScriptName,
		Config:     rec.Config,
		Report:     rec.Report,
		DurationMs: rec.DurationMs,
	})
}

func scoreOptimizeObjective(objective string, m BacktestMetrics) float64 {
	var raw float64
	switch objective {
	case "return":
		raw = m.TotalReturnPct
	case "profit_factor":
		raw = m.ProfitFactor
	case "calmar":
		dd := m.MaxDrawdownPct
		if dd < 1 {
			dd = 1
		}
		raw = m.TotalReturnPct / dd
	default:
		raw = m.AnnualizedSharpe
	}
	if math.IsNaN(raw) || math.IsInf(raw, 0) {
		return -1e9
	}
	return raw
}

// OptimizeParameters runs a bounded parameter grid sweep across script inputs and ranks candidates by objective.
func (s *Service) OptimizeParameters(ctx context.Context, req OptimizeRequest) (OptimizeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	optCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	objective := strings.ToLower(strings.TrimSpace(req.Objective))
	switch objective {
	case "", "sharpe":
		objective = "sharpe"
	case "return", "profit_factor", "calmar":
	default:
		return OptimizeResult{}, errors.New("objective must be sharpe, return, profit_factor, or calmar")
	}

	cfg, err := NormalizeBacktestConfig(req.Config)
	if err != nil {
		return OptimizeResult{}, err
	}
	scriptID, scriptName, prog, err := s.resolveProgram(optCtx, req.ScriptID, req.Source)
	if err != nil {
		return OptimizeResult{}, err
	}
	candles, err := s.fetchCandles(optCtx, cfg.Venue, cfg.Symbol, cfg.Interval, cfg.Limit, cfg.FromSec, cfg.ToSec)
	if err != nil {
		return OptimizeResult{}, err
	}

	start := time.Now()
	spec := buildParamGridWithAxes(prog.Inputs, cfg.Params)
	cells := make([]OptimizeCell, 0, len(spec.grid))
	var (
		hasBest     bool
		bestScore   float64
		bestParams  map[string]float64
		bestMetrics BacktestMetrics
	)
	for _, params := range spec.grid {
		if err := optCtx.Err(); err != nil {
			return OptimizeResult{}, err
		}
		cellCtx, cancelCell := context.WithTimeout(optCtx, fasedscript.DefaultEvalTimeout)
		ev, eErr := prog.EvalContext(cellCtx, candles, params)
		cancelCell()
		if eErr != nil {
			continue
		}
		metrics, _, _ := Simulate(candles, ev.Strategy, cfg)
		score := scoreOptimizeObjective(objective, metrics)
		cells = append(cells, OptimizeCell{
			Params:       params,
			Score:        score,
			Sharpe:       metrics.AnnualizedSharpe,
			ReturnPct:    metrics.TotalReturnPct,
			ProfitFactor: metrics.ProfitFactor,
			DrawdownPct:  metrics.MaxDrawdownPct,
			WinRatePct:   metrics.WinRatePct,
			Trades:       metrics.TradeCount,
		})
		if !hasBest || score > bestScore {
			hasBest = true
			bestScore = score
			bestParams = params
			bestMetrics = metrics
		}
	}
	if !hasBest {
		return OptimizeResult{}, errors.New("no valid parameter combinations evaluated")
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].Score != cells[j].Score {
			return cells[i].Score > cells[j].Score
		}
		return cells[i].ReturnPct > cells[j].ReturnPct
	})
	top := cells
	if len(top) > 10 {
		top = top[:10]
	}
	return OptimizeResult{
		ScriptID:    scriptID,
		ScriptName:  scriptName,
		Objective:   objective,
		Config:      cfg,
		TestedCells: len(cells),
		AxisX:       spec.axisX,
		AxisY:       spec.axisY,
		XValues:     spec.xValues,
		YValues:     spec.yValues,
		BestParams:  bestParams,
		BestMetrics: bestMetrics,
		BestScore:   bestScore,
		TopCells:    top,
		BarCount:    len(candles),
		DurationMs:  time.Since(start).Milliseconds(),
	}, nil
}
