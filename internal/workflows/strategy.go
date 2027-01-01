package workflows

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/fased-ai/fased-app/internal/decision"
	"github.com/fased-ai/fased-app/internal/fasedscript"
	"github.com/fased-ai/fased-app/internal/marketdata"
	"github.com/fased-ai/fased-app/internal/quantlab"
	"github.com/fased-ai/fased-app/internal/tasks"
	"github.com/fased-ai/fased-app/internal/trade"
)

func strategyWindow(cfg map[string]any) int {
	limit := int(math.Round(configFloat(cfg, "limit", 200)))
	if limit < 60 {
		limit = 200
	} else if limit > 5000 {
		limit = 5000
	}
	return limit
}

// A reviewed override must reach the same bounded VM used by QuantLab.
// Reject inputs the VM would clamp, ignore or replace with script defaults.
func evaluateStrategy(ctx context.Context, rec quantlab.ScriptRecord, bars []marketdata.Candle, cfg map[string]any) (fasedscript.EvalResult, error) {
	raw, provided := cfg["params"]
	values, ok := raw.(map[string]any)
	if (provided && !ok) || len(values) > fasedscript.MaxInputs {
		return fasedscript.EvalResult{}, fmt.Errorf("invalid strategy parameters")
	}
	params := make(map[string]float64, len(values))
	for name, value := range values {
		n, ok := value.(float64)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			return fasedscript.EvalResult{}, fmt.Errorf("invalid strategy parameter %q", name)
		}
		params[name] = n
	}
	if err := ctx.Err(); err != nil {
		return fasedscript.EvalResult{}, err
	}
	prog, err := fasedscript.CompileCached(rec.ID, rec.Source)
	if err != nil {
		return fasedscript.EvalResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, fasedscript.DefaultEvalTimeout)
	defer cancel()
	result, err := prog.EvalContext(ctx, bars, params)
	if err != nil {
		return fasedscript.EvalResult{}, err
	}
	if err := quantlab.ValidateStrategyResult(result, params); err != nil {
		return fasedscript.EvalResult{}, err
	}
	return result, nil
}

func (s Runtime) evalWorkflowFasedScriptCondition(ctx context.Context, task tasks.Task, nodeID string, cfg map[string]any, scriptID string, dedupeSignals bool, graphContext map[string]any) (string, bool, string, error) {
	frame := workspaceFrame(ctx)
	rec, err := s.script(ctx, scriptID)
	if err != nil {
		return "", false, "", err
	}
	if err = task.CheckSource(scriptID, rec.Source); err != nil {
		return "", false, "", err
	}
	md, err := s.Market()
	if err != nil || md == nil {
		return "", false, "Market service unavailable for script eval", nil
	}
	venue := nonEmpty(configString(cfg, "venue"), nonEmpty(task.ExecutionBinding.Venue, "hyperliquid"))
	sym := nonEmpty(configString(cfg, "symbol"), nonEmpty(task.ExecutionBinding.Symbol, "BTC"))
	iv := nonEmpty(configString(cfg, "interval"), "15m")
	limit := strategyWindow(cfg)
	asOf := s.Now().Unix()
	evalMode := strings.ToLower(nonEmpty(configString(cfg, "evalMode"), "bar_close"))
	var candles []marketdata.Candle
	if frame != nil {
		candles = frame.bars[max(0, len(frame.bars)-limit):]
	} else if evalMode == "live_tick" {
		cs, readErr := md.GetCandles(ctx, venue, sym, iv, marketdata.TransformOptions{Style: marketdata.StyleStandard}, limit)
		if readErr != nil {
			return "", false, "", readErr
		}
		candles, err = marketdata.DecisionCandles(cs.Candles, iv, 0, asOf, limit, false)
	} else {
		candles, err = md.ClosedWindow(ctx, venue, sym, iv, asOf, limit)
	}
	if err != nil {
		return "", false, "", err
	}
	if len(candles) == 0 {
		return "", false, "No eligible candles", nil
	}
	res, err := evaluateStrategy(ctx, rec, candles, cfg)
	if err != nil {
		return "", false, "", err
	}
	last := len(candles) - 1
	barTime := candles[last].Time
	graphContext["strategyParams"] = res.Params
	graphContext["lastPrice"] = candles[last].Close
	graphContext["candleCount"] = len(candles)
	graphContext["barTime"] = barTime
	graphContext["evalMode"] = evalMode
	graphContext["scriptDigest"] = fasedscript.SourceDigest(rec.Source)

	sigKind := res.Strategy.SignalAt(last)
	graphContext["strategySignal"] = sigKind
	sigSide, sigSummary := "", ""
	switch sigKind {
	case "long", "short", "exit_long", "exit_short":
		sigSide = trade.SideBuy
		if sigKind == "short" || sigKind == "exit_long" {
			sigSide = trade.SideSell
		}
		sigSummary = fmt.Sprintf("%s triggered %s on %s %s (bar %d)", rec.Name, strings.ToUpper(sigKind), sym, iv, barTime)
	default:
		for _, sig := range res.Signals {
			if last >= len(sig.Bars) || !sig.Bars[last] {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(sig.Kind))
			sigKind = k
			if k == "short" || k == "sell" || k == "bear" || k == "exit_long" {
				sigSide = trade.SideSell
			} else {
				sigSide = trade.SideBuy
			}
			sigSummary = fmt.Sprintf("%s signal %q triggered on %s (bar %d)", rec.Name, sig.Kind, sym, barTime)
			break
		}
	}
	if sigKind == "" {
		return "", false, fmt.Sprintf("%s evaluated %d closed bars (hold)", rec.Name, len(candles)), nil
	}
	if dedupeSignals {
		eng, eErr := s.Tasks()
		if eErr != nil {
			return "", false, "", eErr
		}
		claimed, dErr := eng.Store().ClaimTaskSignal(ctx, task.ID, nonEmpty(nodeID, "fasedscript"), barTime, sigKind)
		if dErr != nil {
			return "", false, "", dErr
		}
		if !claimed {
			return "", false, fmt.Sprintf("%s bar-close %s @ %d already executed (deduped)", rec.Name, sigKind, barTime), nil
		}
	}
	return sigSide, true, sigSummary, nil
}

// A reviewed frame is immutable. Never fill a missing replay script from the current workspace.
func (s Runtime) script(ctx context.Context, id string) (quantlab.ScriptRecord, error) {
	var rec quantlab.ScriptRecord
	var ok bool
	if frame := workspaceFrame(ctx); frame != nil {
		rec, ok = frame.scripts[id]
	} else {
		lab, err := s.Lab()
		if err != nil {
			return rec, err
		}
		rec, ok, err = lab.GetScript(ctx, id)
		if err != nil {
			return rec, err
		}
	}
	if !ok {
		return rec, fmt.Errorf("fasedscript %q not found", id)
	}
	return rec, nil
}

func (s Runtime) ScriptSource(ctx context.Context, id string) (string, error) {
	rec, err := s.script(ctx, id)
	return rec.Source, err
}

func (s Runtime) ScriptBot(ctx context.Context, bot trade.TradeBot, candles []marketdata.Candle) (string, string, string, error) {
	rec, err := s.script(ctx, bot.ScriptID)
	if err != nil {
		return "", "", "", err
	}
	if bot.ScriptDigest != fasedscript.SourceDigest(rec.Source) {
		return "", "", "", fmt.Errorf("script changed, review and restart bot")
	}
	res, err := evaluateStrategy(ctx, rec, candles, nil)
	if err != nil {
		return "", "", "", err
	}
	kind := res.Strategy.SignalAt(len(candles) - 1)
	side := trade.SideBuy
	if kind == "short" {
		side = trade.SideSell
	} else if kind != "long" {
		return "hold", "", "", nil
	}
	return "enter_" + kind, side, "FasedScript bot " + bot.Name + " " + kind + " signal", nil
}

func (s Runtime) AgentBot(ctx context.Context, bot trade.TradeBot, candles []marketdata.Candle) (string, string, string, error) {
	if len(candles) < 3 {
		return "hold", "", "", nil
	}
	first := candles[0].Close
	last := candles[len(candles)-1].Close
	pctMove := 0.0
	if first > 0 {
		pctMove = ((last - first) / first) * 100
	}
	req := decision.EvaluateRequest{
		State: fmt.Sprintf("bot=%s agent=%s venue=%s symbol=%s interval=%s close=%.4f pctMove=%.2f",
			bot.Name, bot.AgentID, bot.Venue, bot.Symbol, bot.Interval, last, pctMove),
		Questions: map[string]decision.QuestionSpec{
			"bullish": {
				Type:         decision.TypeNoul,
				Instructions: "Probability that price continues upward with disciplined risk/reward.",
			},
		},
	}
	resp, err := s.Classify(ctx, bot.AgentID, req)
	if err != nil {
		return "hold", "", "", err
	}
	ans, ok := resp.Answers["bullish"]
	// Heuristic fallback is informational. Require bounded model output
	// even when classification comes from a custom callback.
	if !resp.Fallback && ok && ans.Noul != nil && *ans.Noul >= 0 && *ans.Noul <= 1 &&
		ans.Confidence >= 0.70 && ans.Confidence <= 1 {
		if *ans.Noul >= 0.72 {
			return "ai_long", trade.SideBuy, fmt.Sprintf("AI bot %s long (p=%.2f)", bot.Name, *ans.Noul), nil
		}
		if *ans.Noul <= 0.28 {
			return "ai_short", trade.SideSell, fmt.Sprintf("AI bot %s short (p=%.2f)", bot.Name, *ans.Noul), nil
		}
	}
	return "hold", "", "", nil
}
