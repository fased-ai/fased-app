package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
)

func (s *Store) quantLabService() (*quantlab.Service, error) {
	if s == nil {
		return nil, errors.New("workspace store unavailable")
	}
	return s.quantLabSvc.get(s, func(in serviceInputs) (*quantlab.Service, error) {
		history := marketdata.HistoryReader(s.marketDataService)
		return quantlab.NewService(quantlab.Config{
			DataDir:      in.dir,
			FixtureMode:  in.fixture,
			Now:          in.now,
			MarketReader: history.Standard,
			CandleReader: history.Read,
		})
	})
}

func (h *HTTPHandler) quantLabAPI(w http.ResponseWriter, r *http.Request, token string) {
	if !h.allowRate(r, "quantlab", 120) {
		writeError(w, 429, ErrRateLimited.Error())
		return
	}
	svc, err := h.store.quantLabService()
	if err != nil {
		writeError(w, 500, "quantlab service unavailable")
		return
	}

	rel := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/lab/"), "/")
	q := r.URL.Query()
	opTimeout := 30 * time.Second
	if rel == "historical" || rel == "validate" || rel == "walk-forward" || rel == "monte-carlo" {
		opTimeout = 110 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), opTimeout)
	defer cancel()

	switch {
	case rel == "scripts":
		switch r.Method {
		case http.MethodGet:
			items, err := svc.ListScripts(ctx)
			if err != nil {
				writeError(w, 500, "scripts unavailable")
				return
			}
			writeJSON(w, 200, map[string]any{"scripts": items, "count": len(items)})
		case http.MethodPut:
			var in quantlab.ScriptInput
			if !h.decodeMutation(w, r, token, true, 64*1024, &in) {
				return
			}
			saved, err := svc.SaveScript(ctx, in)
			writeInputResult(w, 200, saved, err)
		default:
			writeError(w, 405, "method not allowed")
		}

	case strings.HasPrefix(rel, "scripts/") && strings.HasSuffix(rel, "/versions"):
		id := strings.TrimSuffix(strings.TrimPrefix(rel, "scripts/"), "/versions")
		if strings.Contains(id, "/") || id == "" {
			writeError(w, 404, "unknown quantlab operation")
			return
		}
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 20, 50)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		versions, err := svc.ListScriptVersions(ctx, id, limit)
		writeInputResult(w, 200, map[string]any{"versions": versions, "count": len(versions)}, err)

	case strings.HasPrefix(rel, "scripts/") && strings.Contains(rel, "/versions/") && strings.HasSuffix(rel, "/restore"):
		parts := strings.Split(strings.TrimPrefix(rel, "scripts/"), "/")
		if len(parts) != 4 || parts[1] != "versions" || parts[3] != "restore" {
			writeError(w, 404, "unknown quantlab operation")
			return
		}
		if !httpapi.RequireMethod(w, r, http.MethodPost) || !h.v2Mutation(w, r, token, false) {
			return
		}
		verNum, pErr := strconv.Atoi(parts[2])
		if pErr != nil || verNum <= 0 {
			writeError(w, 400, "invalid version number")
			return
		}
		expected, ok := scriptMutationRevision(w, r)
		if !ok {
			return
		}
		restored, err := svc.RestoreScriptVersionAtRevision(ctx, parts[0], verNum, expected)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writeError(w, 404, "script version not found")
				return
			}
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, restored)

	case strings.HasPrefix(rel, "scripts/") && !strings.Contains(strings.TrimPrefix(rel, "scripts/"), "/"):
		if !httpapi.RequireMethod(w, r, http.MethodDelete) || !h.v2Mutation(w, r, token, false) {
			return
		}
		id := strings.TrimPrefix(rel, "scripts/")
		expected, ok := scriptMutationRevision(w, r)
		if !ok {
			return
		}
		deleted, err := svc.DeleteScriptAtRevision(ctx, id, expected)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !deleted {
			writeError(w, 404, "script not found")
			return
		}
		writeJSON(w, 200, map[string]any{"deleted": true, "id": id})

	case rel == "evaluate":
		quantLabPost(ctx, h, w, r, token, svc.EvaluateIndicator)
	case rel == "historical":
		quantLabPost(ctx, h, w, r, token, svc.RunHistorical)
	case rel == "backtest":
		quantLabPost(ctx, h, w, r, token, svc.RunBacktest)
	case rel == "validate":
		quantLabPost(ctx, h, w, r, token, svc.RunValidation)
	case rel == "walk-forward":
		quantLabPost(ctx, h, w, r, token, svc.RunWalkForward)
	case rel == "monte-carlo":
		quantLabPost(ctx, h, w, r, token, svc.RunMonteCarlo)

	case rel == "news-event-study":
		if !httpapi.RequireMethod(w, r, http.MethodPost) {
			return
		}
		var req quantlab.NewsStudyQuery
		if !httpapi.DecodeStrictJSON(w, r, 128*1024, &req) {
			return
		}
		rep, err := h.store.newsStudy(ctx, req)
		writeInputResult(w, 200, rep, err)

	case rel == "runs":
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		limit, err := queryPositiveInt(q.Get("limit"), 25, 100)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		runs, err := svc.ListRuns(ctx, limit)
		if err != nil {
			writeError(w, 500, "validation runs unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"runs": runs, "count": len(runs)})

	case strings.HasPrefix(rel, "runs/") && !strings.Contains(strings.TrimPrefix(rel, "runs/"), "/"):
		if !httpapi.RequireMethod(w, r, http.MethodGet) {
			return
		}
		id := strings.TrimPrefix(rel, "runs/")
		rec, found, err := svc.GetRun(ctx, id)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if !found {
			writeError(w, 404, "validation run not found")
			return
		}
		writeJSON(w, 200, rec)

	default:
		writeError(w, 404, "unknown quantlab operation")
	}
}

// quantLabPost preserves each research method's request type and route deadline.
func quantLabPost[Input, Output any](
	ctx context.Context, h *HTTPHandler, w http.ResponseWriter, r *http.Request, token string,
	run func(context.Context, Input) (Output, error),
) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req Input
	if !h.v2Mutation(w, r, token, true) || !httpapi.DecodeStrictJSON(w, r, 64*1024, &req) {
		return
	}
	result, err := run(ctx, req)
	switch {
	case errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, "script not found")
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSON(w, http.StatusOK, result)
	}
}

func recentResearchTrades(trades []quantlab.TradeFill) []quantlab.TradeFill {
	return trades[max(0, len(trades)-10):]
}

func toolListLabScripts(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	svc, _, err := openToolService[struct{}](s.quantLabService, rawArgs)
	if err != nil {
		return nil, err
	}
	scripts, err := svc.ListScripts(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"scripts": scripts, "count": len(scripts)}, nil
}

func toolRunFasedScriptBacktest(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	svc, args, err := openToolService[quantlab.ResearchInput](s.quantLabService, rawArgs)
	if err != nil {
		return nil, err
	}
	res, err := svc.RunBacktest(ctx, quantlab.BacktestRequest{
		ScriptID: args.ScriptID,
		Source:   args.Source,
		Config:   args.Config(),
	})
	if err != nil {
		return nil, err
	}
	plotNames := make([]map[string]string, 0, len(res.Plots))
	for _, p := range res.Plots {
		plotNames = append(plotNames, map[string]string{
			"name": p.Name,
			"tone": p.Tone,
			"pane": p.Pane,
		})
	}
	return map[string]any{
		"scriptId":          res.ScriptID,
		"config":            res.Config,
		"metrics":           res.Metrics,
		"params":            res.Params,
		"barCount":          res.BarCount,
		"plotNames":         plotNames,
		"equityPointsCount": len(res.Equity),
		"recentTrades":      recentResearchTrades(res.Trades),
	}, nil
}

func toolRunFourGateValidation(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	type input struct {
		quantlab.ResearchInput
		Seed           uint64 `json:"seed"`
		Permutations   int    `json:"permutations"`
		WFPermutations int    `json:"wfPermutations"`
	}
	svc, args, err := openToolService[input](s.quantLabService, rawArgs)
	if err != nil {
		return nil, err
	}
	req := quantlab.ValidateRequest{
		ScriptID: args.ScriptID,
		Source:   args.Source,
		Config:   args.Config(),
	}
	req.Config.Seed = args.Seed
	req.Config.Permutations = args.Permutations
	req.Config.WFPermutations = args.WFPermutations
	rec, err := svc.EvaluateValidation(ctx, req)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"scriptId":        rec.ScriptID,
		"scriptName":      rec.ScriptName,
		"config":          rec.Config,
		"durationMs":      rec.DurationMs,
		"grade":           rec.Report.Grade,
		"gatesPassed":     rec.Report.GatesPassed,
		"promotionReady":  rec.Report.PromotionReady,
		"executionPolicy": rec.Report.ExecutionPolicy,
		"warnings":        rec.Report.Warnings,
		"baselineMetrics": rec.Report.BaselineMetrics,
		"gate1": map[string]any{
			"passed":       rec.Report.Gate1.Passed,
			"testedCells":  rec.Report.Gate1.TestedCells,
			"passingCells": rec.Report.Gate1.PassingCells,
			"plateauRatio": rec.Report.Gate1.PlateauRatio,
			"bestSharpe":   rec.Report.Gate1.BestSharpe,
			"bestParams":   rec.Report.Gate1.BestParams,
		},
		"gate2": map[string]any{
			"passed":     rec.Report.Gate2.Passed,
			"iterations": rec.Report.Gate2.Iterations,
			"realSharpe": rec.Report.Gate2.RealSharpe,
			"meanPerm":   rec.Report.Gate2.MeanPerm,
			"p95Perm":    rec.Report.Gate2.P95Perm,
			"pValue":     rec.Report.Gate2.PValue,
			"beatCount":  rec.Report.Gate2.BeatCount,
		},
		"gate3": rec.Report.Gate3,
		"gate4": map[string]any{
			"passed":     rec.Report.Gate4.Passed,
			"iterations": rec.Report.Gate4.Iterations,
			"realSharpe": rec.Report.Gate4.RealSharpe,
			"meanPerm":   rec.Report.Gate4.MeanPerm,
			"p90Perm":    rec.Report.Gate4.P90Perm,
			"pValue":     rec.Report.Gate4.PValue,
			"beatCount":  rec.Report.Gate4.BeatCount,
		},
		"recentTrades": recentResearchTrades(rec.Report.Trades),
	}, nil
}

func toolRunWalkForward(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	type input struct {
		quantlab.ResearchInput
		Folds      int     `json:"folds"`
		TrainRatio float64 `json:"trainRatio"`
		Mode       string  `json:"mode"`
		Objective  string  `json:"objective"`
	}
	svc, args, err := openToolService[input](s.quantLabService, rawArgs)
	if err != nil {
		return nil, err
	}
	return svc.RunWalkForward(ctx, quantlab.WalkForwardRequest{
		ScriptID:   args.ScriptID,
		Source:     args.Source,
		Folds:      args.Folds,
		TrainRatio: args.TrainRatio,
		Mode:       args.Mode,
		Objective:  args.Objective,
		Config:     args.Config(),
	})
}

func toolRunMonteCarlo(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	type input struct {
		quantlab.ResearchInput
		Iterations       int     `json:"iterations"`
		Method           string  `json:"method"`
		BlockSize        int     `json:"blockSize"`
		RuinThresholdPct float64 `json:"ruinThresholdPct"`
		Seed             uint64  `json:"seed"`
	}
	svc, args, err := openToolService[input](s.quantLabService, rawArgs)
	if err != nil {
		return nil, err
	}
	return svc.RunMonteCarlo(ctx, quantlab.MonteCarloRequest{
		ScriptID:         args.ScriptID,
		Source:           args.Source,
		Iterations:       args.Iterations,
		Method:           args.Method,
		BlockSize:        args.BlockSize,
		RuinThresholdPct: args.RuinThresholdPct,
		Seed:             args.Seed,
		Config:           args.Config(),
	})
}

// Script mutations accept the precondition only in the query. Legacy callers
// send no query and either an empty body or {}. Never treat a malformed
// precondition as permission to use the unconditional legacy path.
func scriptMutationRevision(w http.ResponseWriter, r *http.Request) (*string, bool) {
	if r.ContentLength != 0 {
		var body map[string]json.RawMessage
		if !httpapi.DecodeStrictJSON(w, r, 1024, &body) {
			return nil, false
		}
		if body == nil || len(body) != 0 {
			writeError(w, 400, "unexpected script mutation body")
			return nil, false
		}
	}
	if r.URL.RawQuery == "" {
		return nil, true
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	values := query["expectedRevision"]
	if err != nil || len(query) != 1 || len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		writeError(w, 400, "invalid script revision")
		return nil, false
	}
	return &values[0], true
}
